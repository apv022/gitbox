package main

import "strings"

// A runner token works only on the smart HTTP route, for one writer and repo.
// The hash marker also makes older servers reject it as a web credential.
func (f *Forge) grantRunner(p principal, repo, user string, dry bool) (string, error) {
	if err := f.needOwner(p); err != nil {
		return "", err
	}
	if _, _, err := f.need(p, repo, RoleAdmin); err != nil {
		return "", err
	}
	if !validUser(user) || user == "owner" {
		return "", fail("bad_request", "choose a dedicated runner account")
	}
	check := func(st *state) error {
		if u := st.Users[user]; u != nil && (u.Owner || u.Disabled || st.meta(repo).Members[user] != RoleWrite) {
			return fail("forbidden", "use a new account or an enabled writer of this repository")
		}
		return nil
	}
	if dry {
		var err error
		f.view(func(st *state) { err = check(st) })
		return "", err
	}
	id, secret, full := newSecret("rbg")
	err := f.update(func(st *state) error {
		if err := check(st); err != nil {
			return err
		}
		now := f.now().UTC()
		if st.Users[user] == nil {
			st.Users[user] = &User{Name: user, Created: now}
			f.ensureMeta(st, repo).Members[user] = RoleWrite
		}
		st.Tokens[id] = &Token{ID: id, User: user, Name: "Git runner", Hash: "git:" + hashSecret(secret), Write: true, Repos: []string{repo}, Created: now, Expires: now.AddDate(0, 0, 7)}
		return nil
	})
	if err != nil {
		return "", err
	}
	f.audit(p, "runner.grant", repo, "user="+user+" token="+id)
	return full, nil
}

func (f *Forge) runnerPrincipal(user, pass, repo string) (principal, bool) {
	id, secret, ok := splitSecret("rbg", pass)
	if !ok {
		return principal{}, false
	}
	f.lock()
	defer f.mu.Unlock()
	t, u := f.st.Tokens[id], f.st.Users[user]
	if t == nil || t.User != user || t.Revoked || !t.Write || !f.now().Before(t.Expires) || len(t.Repos) != 1 || t.Repos[0] != repo ||
		u == nil || u.Owner || u.Disabled || f.st.meta(repo).Members[user] != RoleWrite {
		return principal{}, false
	}
	hash, ok := strings.CutPrefix(t.Hash, "git:")
	if !ok || !secretMatches(hash, secret) {
		return principal{}, false
	}
	return principal{User: user, Token: id, Write: true, Repos: t.Repos, Via: "runner"}, true
}
