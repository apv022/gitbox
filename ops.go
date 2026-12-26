package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// The operations below are the forge. The web UI, HTTPS Git and Sol actions all call them with
// a principal, and each one checks that principal itself. Writes take dry as "check everything,
// change nothing".

type opError struct{ Code, Msg string }

func (e *opError) Error() string { return e.Msg }

func fail(code, format string, args ...any) error {
	return &opError{Code: code, Msg: fmt.Sprintf(format, args...)}
}

func errCode(err error) string {
	var oe *opError
	if errors.As(err, &oe) {
		return oe.Code
	}
	if errors.Is(err, errNotFound) {
		return "not_found"
	}
	return "internal"
}

func httpStatus(err error) int {
	switch errCode(err) {
	case "bad_request":
		return http.StatusBadRequest
	case "unauthorized":
		return http.StatusUnauthorized
	case "forbidden":
		return http.StatusForbidden
	case "not_found":
		return http.StatusNotFound
	case "conflict":
		return http.StatusConflict
	case "too_large":
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusInternalServerError
}

var notFound = &opError{Code: "not_found", Msg: "repository not found"}

// need checks that p has at least min in repo. Without read access the answer is the same as
// for a repository that does not exist.
func (f *Forge) need(p principal, repo string, min Role) (string, Role, error) {
	dir, err := f.repoDir(repo)
	if err != nil {
		return "", 0, notFound
	}
	r := f.role(p, repo)
	if r < RoleRead {
		return "", 0, notFound
	}
	if r < min {
		return "", r, fail("forbidden", "%s access required", min)
	}
	return dir, r, nil
}

func (f *Forge) needOwner(p principal) error {
	if !f.isOwner(p) {
		return fail("forbidden", "only the owner may do this")
	}
	return nil
}

func (p principal) fullAccount() bool {
	return !p.anonymous() && p.Write && !p.Agent && p.Repos == nil
}

func (p principal) contribute(repo string) error {
	if err := needUser(p); err != nil {
		return err
	}
	if p.Agent || !p.Write || (p.Repos != nil && !slices.Contains(p.Repos, repo)) {
		return fail("forbidden", "a write credential for this repository is required")
	}
	return nil
}

func needUser(p principal) error {
	if p.anonymous() {
		return fail("unauthorized", "sign in first")
	}
	return nil
}

// --- repositories ---

type repoInfo struct {
	Name        string
	Description string
	Public      bool
	Role        Role
	Mirror      string
	ForkOf      string
}

// Older imports used the absolute rehearsal source as their description.
// Suppress it even on detached mirrors and forks, including during search.
func visibleDescription(s string) string {
	if strings.HasPrefix(s, "Mirror of /") {
		return "Local mirror"
	}
	return s
}

// visibleRepos lists the repositories p may read, filtered by an optional search query. Names
// of private repositories never appear for anyone without access.
func (f *Forge) visibleRepos(p principal, q string) []repoInfo {
	q = strings.ToLower(strings.TrimSpace(q))
	names := f.repoNames()
	var out []repoInfo
	f.view(func(st *state) {
		for _, n := range names {
			r := st.role(p, n)
			if r < RoleRead {
				continue
			}
			m := st.meta(n)
			if q != "" && !strings.Contains(strings.ToLower(n), q) && !strings.Contains(strings.ToLower(visibleDescription(m.Description)), q) {
				continue
			}
			fork := m.ForkOf
			if fork != "" && st.role(p, fork) < RoleRead {
				fork = ""
			}
			mirror := m.Mirror
			if r < RoleAdmin {
				mirror = ""
			}
			out = append(out, repoInfo{Name: n, Description: visibleDescription(m.Description), Public: m.Public, Role: r, Mirror: mirror, ForkOf: fork})
		}
	})
	return out
}

func (f *Forge) repoMeta(repo string) RepoMeta {
	var m RepoMeta
	f.view(func(st *state) {
		m = *st.meta(repo)
		m.Description = visibleDescription(m.Description)
		m.Members = cloneMap(m.Members)
		m.Protected = slices.Clone(m.Protected)
	})
	return m
}

func cloneMap[K comparable, V any](m map[K]V) map[K]V {
	out := make(map[K]V, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// createRepo makes an empty bare repository. New repositories are private.
func (f *Forge) createRepo(ctx context.Context, p principal, name, desc string, public, dry bool) error {
	if err := f.needOwner(p); err != nil {
		return err
	}
	if !validRepo(name) {
		return fail("bad_request", "invalid repository name")
	}
	if len(desc) > 300 {
		return fail("bad_request", "description too long")
	}
	dir := filepath.Join(f.repos, name+".git")
	if _, err := os.Lstat(dir); err == nil {
		return fail("conflict", "repository exists")
	}
	if dry {
		return nil
	}
	f.writes.RLock()
	defer f.writes.RUnlock()
	if err := os.Mkdir(dir, 0o700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fail("conflict", "repository exists")
		}
		return err
	}
	if _, err := runGit(ctx, dir, 1024, nil, "init", "--quiet", "--bare", "--initial-branch=main", "--template="); err != nil {
		os.RemoveAll(dir)
		return err
	}
	err := f.update(func(st *state) error {
		m := defaultMeta()
		m.Description, m.Public, m.Created = desc, public, f.now().UTC()
		st.Repos[name] = m
		return nil
	})
	if err != nil {
		os.RemoveAll(dir)
		return err
	}
	f.audit(p, "repo.create", name, visibility(public))
	return nil
}

func visibility(public bool) string {
	if public {
		return "public"
	}
	return "private"
}

// repoSettings changes what an admin may change. Nil fields stay as they are.
type repoSettings struct {
	Description *string
	Public      *bool
	Approvals   *int
	Forks       *bool
	Detach      bool // stop mirroring: the repository becomes an ordinary one
}

func (f *Forge) setRepo(ctx context.Context, p principal, repo string, s repoSettings, dry bool) error {
	dir, _, err := f.need(p, repo, RoleAdmin)
	if err != nil {
		return err
	}
	canPublish := f.cfg.PublicReadOnlyURL == "" || f.isOwner(p)
	if s.Public != nil && *s.Public && !canPublish && !f.repoMeta(repo).Public {
		return fail("forbidden", "only the instance owner can publish repositories to the public site")
	}
	if s.Description != nil && len(*s.Description) > 300 {
		return fail("bad_request", "description too long")
	}
	if s.Approvals != nil && (*s.Approvals < 0 || *s.Approvals > 10) {
		return fail("bad_request", "approvals must be 0 to 10")
	}
	if dry {
		return nil
	}
	var changes []string
	err = f.update(func(st *state) error {
		m := f.ensureMeta(st, repo)
		if s.Description != nil {
			m.Description = *s.Description
			changes = append(changes, "description")
		}
		if s.Public != nil && m.Public != *s.Public {
			if *s.Public && !canPublish {
				return fail("forbidden", "only the instance owner can publish repositories to the public site")
			}
			m.Public = *s.Public
			changes = append(changes, "visibility="+visibility(m.Public))
		}
		if s.Approvals != nil {
			m.Approvals = *s.Approvals
			changes = append(changes, fmt.Sprintf("approvals=%d", m.Approvals))
		}
		if s.Forks != nil {
			m.Forks = *s.Forks
			changes = append(changes, fmt.Sprintf("forks=%t", m.Forks))
		}
		if s.Detach && m.Mirror != "" {
			m.Mirror = ""
			changes = append(changes, "mirror detached")
		}
		return nil
	})
	if err != nil {
		return err
	}
	if s.Detach {
		runGit(ctx, dir, 256, nil, "config", "--unset-all", "remote.origin.mirror")
	}
	f.audit(p, "repo.settings", repo, strings.Join(changes, ", "))
	return nil
}

// ensureMeta gives a repository made before the forge a stored record with the defaults.
func (f *Forge) ensureMeta(st *state, repo string) *RepoMeta {
	m, ok := st.Repos[repo]
	if !ok {
		m = defaultMeta()
		m.Created = f.now().UTC()
		st.Repos[repo] = m
	}
	return m
}

// protect adds or changes a branch rule; push "" removes it.
func (f *Forge) protect(p principal, repo, pattern, push string, dry bool) error {
	if _, _, err := f.need(p, repo, RoleAdmin); err != nil {
		return err
	}
	if _, err := filepath.Match(pattern, "x"); err != nil || pattern == "" || len(pattern) > 100 || strings.ContainsAny(pattern, " \\") {
		return fail("bad_request", "invalid branch pattern")
	}
	if push != "" && push != "admins" && push != "nobody" {
		return fail("bad_request", "push must be admins or nobody")
	}
	if dry {
		return nil
	}
	err := f.update(func(st *state) error {
		m := f.ensureMeta(st, repo)
		m.Protected = slices.DeleteFunc(m.Protected, func(x Protection) bool { return x.Pattern == pattern })
		if push != "" {
			m.Protected = append(m.Protected, Protection{Pattern: pattern, Push: push})
		}
		return nil
	})
	if err == nil {
		f.audit(p, "repo.protect", repo, pattern+"="+cmp(push, "removed"))
	}
	return err
}

func cmp(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// --- people ---

// invite makes a one-time code that grants role on repo. A bound user name means only that
// name can be created with it (or an existing account of that name, signed in, can redeem it).
func (f *Forge) invite(p principal, repo string, role Role, user string, days int, dry bool) (string, error) {
	_, my, err := f.need(p, repo, RoleAdmin)
	if err != nil {
		return "", err
	}
	if role < RoleRead || role > RoleAdmin || role > my {
		return "", fail("bad_request", "invalid role")
	}
	if user != "" && !validUser(user) {
		return "", fail("bad_request", "invalid user name")
	}
	if days <= 0 || days > 30 {
		days = 7
	}
	if dry {
		return "", nil
	}
	id, secret, full := newSecret("rbi")
	err = f.update(func(st *state) error {
		now := f.now().UTC()
		st.Invites[id] = &Invite{ID: id, Hash: hashSecret(secret), Repo: repo, Role: role, User: user, By: p.name(), Created: now, Expires: now.AddDate(0, 0, days)}
		return nil
	})
	if err != nil {
		return "", err
	}
	f.audit(p, "invite.create", repo, fmt.Sprintf("invite=%s role=%s user=%s", id, role, user))
	return full, nil
}

// inviteInfo checks a code without using it.
func (f *Forge) inviteInfo(code string) (Invite, error) {
	id, secret, ok := splitSecret("rbi", code)
	if !ok {
		return Invite{}, fail("not_found", "invalid or used invitation")
	}
	var inv Invite
	var found bool
	f.view(func(st *state) {
		if i, ok := st.Invites[id]; ok && !i.Revoked && i.AcceptedBy == "" && f.now().Before(i.Expires) && secretMatches(i.Hash, secret) {
			inv, found = *i, true
		}
	})
	if !found {
		return Invite{}, fail("not_found", "invalid or used invitation")
	}
	return inv, nil
}

// acceptInvite redeems a code. A signed-in user gets the role on their account; otherwise a
// new account is made with the chosen (or bound) name and its first token is returned once.
func (f *Forge) acceptInvite(p principal, code, name string) (user, token string, err error) {
	inv, err := f.inviteInfo(code)
	if err != nil {
		return "", "", err
	}
	if p.Owner || p.Agent {
		return "", "", fail("bad_request", "the owner does not need an invitation")
	}
	if !p.anonymous() && !p.fullAccount() {
		return "", "", fail("forbidden", "sign in with a full account to accept this invitation")
	}
	newUser := p.User == ""
	if newUser {
		name = cmp(inv.User, name)
		if !validUser(name) {
			return "", "", fail("bad_request", "choose a user name: lower-case letters, digits, - and _")
		}
	} else {
		name = p.User
		if inv.User != "" && inv.User != name {
			return "", "", fail("forbidden", "this invitation is for another account")
		}
	}
	err = f.update(func(st *state) error {
		i, ok := st.Invites[inv.ID]
		if !ok || i.AcceptedBy != "" || i.Revoked {
			return fail("not_found", "invalid or used invitation")
		}
		if newUser {
			if _, exists := st.Users[name]; exists {
				return fail("conflict", "that user name is taken; sign in to accept with that account")
			}
			st.Users[name] = &User{Name: name, Created: f.now().UTC()}
		}
		m := f.ensureMeta(st, i.Repo)
		if m.Members[name] < i.Role {
			m.Members[name] = i.Role
		}
		i.AcceptedBy = name
		return nil
	})
	if err != nil {
		return "", "", err
	}
	who := principal{User: name, Via: "invite"}
	f.audit(who, "invite.accept", inv.Repo, fmt.Sprintf("invite=%s role=%s", inv.ID, inv.Role))
	if newUser {
		token, err = f.createToken(who, name, "first token", true, nil, 90)
	}
	return name, token, err
}

func (f *Forge) revokeInvite(p principal, id string, dry bool) error {
	var repo string
	f.view(func(st *state) {
		if i, ok := st.Invites[id]; ok {
			repo = i.Repo
		}
	})
	if repo == "" {
		return fail("not_found", "no such invitation")
	}
	if _, _, err := f.need(p, repo, RoleAdmin); err != nil {
		return err
	}
	if dry {
		return nil
	}
	err := f.update(func(st *state) error { st.Invites[id].Revoked = true; return nil })
	if err == nil {
		f.audit(p, "invite.revoke", repo, "invite="+id)
	}
	return err
}

// setMember gives user role on repo; RoleNone removes them, which takes effect on the next
// request (sessions and tokens are checked against the live roles).
func (f *Forge) setMember(p principal, repo, user string, role Role, dry bool) error {
	_, my, err := f.need(p, repo, RoleAdmin)
	if err != nil {
		return err
	}
	if role > my {
		return fail("forbidden", "cannot grant more than your own role")
	}
	var exists bool
	f.view(func(st *state) { _, exists = st.Users[user] })
	if !exists {
		return fail("not_found", "no such user")
	}
	if dry {
		return nil
	}
	err = f.update(func(st *state) error {
		m := f.ensureMeta(st, repo)
		if role == RoleNone {
			delete(m.Members, user)
		} else {
			m.Members[user] = role
		}
		return nil
	})
	if err == nil {
		f.audit(p, "member.set", repo, user+"="+role.String())
	}
	return err
}

// setUser changes an account: disable (which ends all its sessions and tokens at once),
// enable, link to a Sol person, or set the email used for merge commits.
func (f *Forge) setUser(p principal, user string, disabled *bool, solPerson, email *string, dry bool) error {
	self := p.User == user && p.fullAccount()
	if !f.isOwner(p) && !(self && disabled == nil && solPerson == nil) {
		return fail("forbidden", "only the owner may do this")
	}
	if solPerson != nil && *solPerson != "" && !solID.MatchString(*solPerson) {
		return fail("bad_request", "invalid Sol person ID")
	}
	if email != nil && (len(*email) > 200 || strings.ContainsAny(*email, "<>\n\r\x00")) {
		return fail("bad_request", "invalid email")
	}
	var u *User
	f.view(func(st *state) { u = st.Users[user] })
	if u == nil {
		return fail("not_found", "no such user")
	}
	if u.Owner && disabled != nil && *disabled {
		return fail("bad_request", "the owner account cannot be disabled")
	}
	if dry {
		return nil
	}
	err := f.update(func(st *state) error {
		u := st.Users[user]
		if disabled != nil {
			u.Disabled = *disabled
		}
		if solPerson != nil {
			for _, o := range st.Users {
				if *solPerson != "" && o.SolPerson == *solPerson && o.Name != user {
					return fail("conflict", "that Sol person is linked to %s", o.Name)
				}
			}
			u.SolPerson = *solPerson
		}
		if email != nil {
			u.Email = *email
		}
		return nil
	})
	if err != nil {
		return err
	}
	var d []string
	if disabled != nil {
		d = append(d, fmt.Sprintf("disabled=%t", *disabled))
	}
	if solPerson != nil {
		d = append(d, "sol_person="+cmp(*solPerson, "none"))
	}
	if email != nil {
		d = append(d, "email")
	}
	f.audit(p, "user.set", "", user+": "+strings.Join(d, ", "))
	return nil
}

// ensureOwner makes the owner account (named name) if there is none and returns its name.
func (f *Forge) ensureOwner(name string) (string, error) {
	var owner string
	err := f.update(func(st *state) error {
		for _, u := range st.Users {
			if u.Owner {
				owner = u.Name
				return nil
			}
		}
		if !validUser(name) {
			return fail("bad_request", "invalid user name")
		}
		if _, ok := st.Users[name]; ok {
			return fail("conflict", "user exists")
		}
		st.Users[name] = &User{Name: name, Owner: true, Created: f.now().UTC()}
		owner = name
		return nil
	})
	return owner, err
}

func (f *Forge) ownerName() string {
	var n string
	f.view(func(st *state) {
		for _, u := range st.Users {
			if u.Owner {
				n = u.Name
			}
		}
	})
	return n
}

// newToken issues a token for p's own account, or for any account if p is the owner.
func (f *Forge) newToken(p principal, user, name string, write bool, repos []string, days int, dry bool) (string, error) {
	if p.Agent {
		return "", fail("forbidden", "agents may not make tokens")
	}
	if p.Owner && user == "" {
		if dry {
			return "", nil
		}
		o, err := f.ensureOwner("owner")
		if err != nil {
			return "", err
		}
		user = o
	}
	if user == "" {
		user = p.User
	}
	if !f.isOwner(p) && (p.User != user || p.Repos != nil || !p.Write) {
		return "", fail("forbidden", "you may only make tokens for yourself, from a full-access sign-in")
	}
	if dry {
		var ok bool
		f.view(func(st *state) { _, ok = st.Users[user] })
		if !ok {
			return "", fail("not_found", "no such user")
		}
		return "", nil
	}
	t, err := f.createToken(p, user, name, write, repos, days)
	if errors.Is(err, errNotFound) {
		return "", fail("not_found", "no such user")
	}
	return t, err
}

func (f *Forge) revokeToken(p principal, id string, dry bool) error {
	if (p.Agent || !p.Write || p.Repos != nil) && (id == "" || id != p.Token) {
		return errNotFound
	}
	var owner string
	f.view(func(st *state) {
		if t, ok := st.Tokens[id]; ok {
			owner = t.User
		}
	})
	if owner == "" || (owner != p.User && !f.isOwner(p)) {
		return fail("not_found", "no such token")
	}
	if dry {
		return nil
	}
	err := f.update(func(st *state) error { st.Tokens[id].Revoked = true; return nil })
	if err == nil {
		f.audit(p, "token.revoke", "", "user="+owner+" token="+id)
	}
	return err
}

type tokenInfo struct {
	ID, Name, User   string
	Write            bool
	Repos            []string
	Created, Expires time.Time
	Revoked          bool
	GitOnly, Expired bool
}

func (f *Forge) tokens(p principal) []tokenInfo {
	all := f.isOwner(p)
	var out []tokenInfo
	f.view(func(st *state) {
		for _, t := range st.Tokens {
			if all || (t.User == p.User && ((p.Write && !p.Agent && p.Repos == nil) || t.ID == p.Token)) {
				out = append(out, tokenInfo{t.ID, t.Name, t.User, t.Write, t.Repos, t.Created, t.Expires, t.Revoked, strings.HasPrefix(t.Hash, "git:"), !f.now().Before(t.Expires)})
			}
		}
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out
}

// members lists a repository's people and open invitations, for its admins.
func (f *Forge) members(repo string) (map[string]Role, []Invite) {
	var m map[string]Role
	var invs []Invite
	f.view(func(st *state) {
		m = cloneMap(st.meta(repo).Members)
		for _, i := range st.Invites {
			if i.Repo == repo && i.AcceptedBy == "" && !i.Revoked && f.now().Before(i.Expires) {
				invs = append(invs, *i)
			}
		}
	})
	sort.Slice(invs, func(i, j int) bool { return invs[i].Created.Before(invs[j].Created) })
	return m, invs
}

// --- forks and mirrors ---

// fork copies a repository into a new private one that p administers, for contributions
// through pull requests. The source must allow forks (or p administers it).
func (f *Forge) fork(ctx context.Context, p principal, repo, name string, dry bool) error {
	src, role, err := f.need(p, repo, RoleRead)
	if err != nil {
		return err
	}
	if err := needUser(p); err != nil {
		return err
	}
	if !p.fullAccount() {
		return fail("forbidden", "forking requires full account access")
	}
	m := f.repoMeta(repo)
	if !m.Forks && role < RoleAdmin {
		return fail("forbidden", "this repository does not accept forks")
	}
	if !validRepo(name) {
		return fail("bad_request", "invalid repository name")
	}
	dir := filepath.Join(f.repos, name+".git")
	if _, err := os.Lstat(dir); err == nil {
		return fail("conflict", "repository exists")
	}
	if dry {
		return nil
	}
	// Never clean up another operation's destination after a clone fails.
	tmp, err := os.MkdirTemp(f.root, "fork-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	work := filepath.Join(tmp, "repo.git")
	if _, err := runGit(ctx, tmp, 1024, nil, "clone", "--quiet", "--bare", "--no-local", "--no-hardlinks", "--template=", "--", src, work); err != nil {
		return err
	}
	if _, err := runGit(ctx, work, 256, nil, "remote", "remove", "origin"); err != nil {
		return err
	}
	f.writes.Lock()
	defer f.writes.Unlock()
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		return fail("conflict", "repository exists")
	}
	if err := os.Rename(work, dir); err != nil {
		return err
	}
	err = f.update(func(st *state) error {
		fm := defaultMeta()
		fm.ForkOf, fm.Description, fm.Created = repo, m.Description, f.now().UTC()
		if p.User != "" && !p.Owner {
			fm.Members[p.User] = RoleAdmin
		}
		st.Repos[name] = fm
		return nil
	})
	if err != nil {
		os.RemoveAll(dir)
		return err
	}
	f.audit(p, "repo.fork", name, "from "+repo)
	return nil
}

var allowedImport = regexp.MustCompile(`^https://[A-Za-z0-9.-]+(:[0-9]+)?/[A-Za-z0-9._~/-]+$`)

// importMirror clones every ref of a Git repository into a new private, read-only mirror.
// Sources are https URLs without credentials, or (for rehearsals) a local absolute path.
func (f *Forge) importMirror(ctx context.Context, p principal, name, source string, dry bool) error {
	if err := f.needOwner(p); err != nil {
		return err
	}
	if !validRepo(name) {
		return fail("bad_request", "invalid repository name")
	}
	if !allowedImport.MatchString(source) && !(filepath.IsAbs(source) && !strings.HasPrefix(source, "-")) {
		return fail("bad_request", "the source must be an https URL without credentials, or an absolute path")
	}
	if u, err := url.Parse(source); err == nil && u.User != nil {
		return fail("bad_request", "credentials in the URL are not stored; use a public URL")
	}
	dir := filepath.Join(f.repos, name+".git")
	if _, err := os.Lstat(dir); err == nil {
		return fail("conflict", "repository exists")
	}
	if dry {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	// Clone beside the repositories and move the result into place, so a half-finished
	// import never shows up as a repository.
	tmpRoot := filepath.Join(f.root, "tmp")
	if err := os.MkdirAll(tmpRoot, 0o700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(tmpRoot, "import-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	work := filepath.Join(tmp, "repo.git")
	_, err = runGit(ctx, tmp, 4096, []string{"GIT_TERMINAL_PROMPT=0"}, "-c", "protocol.allow=never", "-c", "protocol.https.allow=always", "-c", "protocol.file.allow=always",
		"clone", "--quiet", "--mirror", "--no-local", "--template=", "--", source, work)
	if err != nil {
		return fail("bad_request", "import failed: %v", err)
	}
	f.writes.Lock()
	defer f.writes.Unlock()
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		return fail("conflict", "repository exists")
	}
	if err := os.Rename(work, dir); err != nil {
		if _, serr := os.Lstat(dir); serr == nil {
			return fail("conflict", "repository exists")
		}
		return err
	}
	err = f.update(func(st *state) error {
		m := defaultMeta()
		m.Mirror, m.Created = source, f.now().UTC()
		m.Description = visibleDescription("Mirror of " + source)
		st.Repos[name] = m
		return nil
	})
	if err != nil {
		os.RemoveAll(dir)
		return err
	}
	f.audit(p, "repo.import", name, visibleDescription("Mirror of "+source))
	return nil
}

// syncMirror fetches the mirror's source again. Refs that vanished upstream are kept unless
// prune is set, so a mistake upstream does not delete history here.
func (f *Forge) syncMirror(ctx context.Context, p principal, name string, prune, dry bool) error {
	if err := f.needOwner(p); err != nil {
		return err
	}
	dir, err := f.repoDir(name)
	if err != nil {
		return notFound
	}
	m := f.repoMeta(name)
	if m.Mirror == "" {
		return fail("bad_request", "not a mirror")
	}
	if dry {
		return nil
	}
	f.writes.RLock()
	defer f.writes.RUnlock()
	before, _ := allRefs(ctx, dir)
	args := []string{"-c", "protocol.allow=never", "-c", "protocol.https.allow=always", "-c", "protocol.file.allow=always", "fetch", "--quiet"}
	if prune {
		args = append(args, "--prune")
	}
	args = append(args, "--", m.Mirror, "+refs/*:refs/*")
	if _, err := runGit(ctx, dir, 4096, []string{"GIT_TERMINAL_PROMPT=0"}, args...); err != nil {
		return fail("bad_request", "sync failed: %v", err)
	}
	f.recordPush(ctx, p, name, dir, before, "mirror sync")
	return nil
}
