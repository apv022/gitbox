package main

import (
	"context"
	"errors"

	"github.com/apv022/sol/sdk/go/sol"
)

// Sol actions are the owner's command line for the forge (sol do git.…). Each one is owner-only,
// supports dry runs, and calls the same operation as the web UI with an owner principal.
//
// Agents: the owner's agents may read. They may run a write only where app.json asks the daemon
// for the owner's approval first ("approval": "agents"); every other write refuses them.

type actionFunc func(ctx context.Context, p principal, c sol.Call) (any, error)

// toSol turns a forge error into the API error the daemon passes on.
func toSol(err error) error {
	if err == nil {
		return nil
	}
	var se *sol.Error
	if errors.As(err, &se) {
		return err
	}
	code := errCode(err)
	if code == "internal" {
		return err
	}
	if code == "unauthorized" {
		code = "forbidden"
	}
	return sol.Errorf(code, err.Error())
}

func (f *Forge) registerActions(a *sol.Actions, m *sol.Manifest) {
	reg := func(name string, fn actionFunc) {
		spec, ok := m.Action(name)
		if !ok {
			panic("app.json has no action " + name)
		}
		a.Handle(name, func(ctx context.Context, c sol.Call) (any, error) {
			if !c.Caller.Self {
				return nil, sol.Errorf("forbidden", "owner only")
			}
			p := principal{Owner: true, Write: true, Via: "sol-action"}
			if c.Caller.IsAgent() {
				switch {
				case spec.Effect == sol.EffectRead:
					p.Agent, p.Write = true, false
				case spec.Approval == sol.ApprovalAgents || spec.Approval == sol.ApprovalAlways:
					// The daemon ran this only after the owner approved it.
					p.Via = "sol-agent"
				default:
					return nil, sol.Errorf("forbidden", "agents may not do this")
				}
			}
			v, err := fn(ctx, p, c)
			return v, toSol(err)
		})
	}
	args := func(c sol.Call, v any) error {
		if err := c.Decode(v); err != nil {
			return fail("bad_request", "invalid arguments")
		}
		return nil
	}
	type named struct {
		Name string `json:"name"`
	}
	done := func(dry bool, what string, v any) any {
		if dry {
			return map[string]any{"dry_run": true, "would": what, "target": v}
		}
		return map[string]any{"done": what, "target": v}
	}

	for _, op := range []string{"connect", "push", "disconnect"} {
		reg("git.github."+op, func(ctx context.Context, p principal, c sol.Call) (any, error) {
			var in githubArgs
			if err := args(c, &in); err != nil {
				return nil, err
			}
			view, err := f.githubOp(ctx, p, op, in, "", c.DryRun)
			if err != nil {
				return nil, err
			}
			return done(c.DryRun, "github."+op, view), nil
		})
	}
	reg("git.runner.grant", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct{ Name, User string }
		if err := args(c, &in); err != nil {
			return nil, err
		}
		token, err := f.grantRunner(p, in.Name, in.User, c.DryRun)
		if err != nil {
			return nil, err
		}
		if c.DryRun {
			return done(true, "grant Git runner access", in), nil
		}
		return map[string]string{"user": in.User, "token": token, "repository": in.Name}, nil
	})
	reg("git.list", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		names := []string{}
		for _, r := range f.visibleRepos(p, "") {
			names = append(names, r.Name)
		}
		return names, nil
	})
	reg("git.checks.list", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct {
			Name   string `json:"name"`
			Commit string `json:"commit"`
		}
		if err := args(c, &in); err != nil {
			return nil, err
		}
		return f.checksFor(p, in.Name, in.Commit)
	})
	reg("git.checks.report", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct {
			Name  string      `json:"name"`
			Check commitCheck `json:"check"`
		}
		if err := args(c, &in); err != nil {
			return nil, err
		}
		if err := f.reportCheck(ctx, p, in.Name, in.Check, c.DryRun); err != nil {
			return nil, err
		}
		return done(c.DryRun, "report check", in.Check), nil
	})
	type ciActionArgs struct {
		Name   string `json:"name"`
		ID     string `json:"id"`
		Commit string `json:"commit"`
	}
	reg("git.ci.enqueue", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in ciActionArgs
		if err := args(c, &in); err != nil {
			return nil, err
		}
		if err := f.ciEnqueue(ctx, p, in.Name, in.ID, in.Commit, c.DryRun); err != nil {
			return nil, err
		}
		return done(c.DryRun, "enqueue workflow", in.ID), nil
	})
	reg("git.ci.require", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct {
			Name    string `json:"name"`
			Enabled bool   `json:"enabled"`
			ciRequirements
		}
		if err := args(c, &in); err != nil {
			return nil, err
		}
		if err := f.setRequiredCI(p, in.Name, in.Enabled, in.ciRequirements, c.DryRun); err != nil {
			return nil, err
		}
		return done(c.DryRun, "set protected merge CI", in.Name), nil
	})
	reg("git.ci.cancel", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in ciActionArgs
		if err := args(c, &in); err != nil {
			return nil, err
		}
		if err := f.ciCancel(p, in.Name, in.ID, c.DryRun); err != nil {
			return nil, err
		}
		return done(c.DryRun, "cancel workflow", in.ID), nil
	})
	reg("git.ci.status", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in ciActionArgs
		if err := args(c, &in); err != nil {
			return nil, err
		}
		return f.ciStatus(p, in.Name, in.ID)
	})
	reg("git.create", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Public      bool   `json:"public"`
		}
		if err := args(c, &in); err != nil {
			return nil, err
		}
		if err := f.createRepo(ctx, p, in.Name, in.Description, in.Public, c.DryRun); err != nil {
			return nil, err
		}
		if c.DryRun {
			return map[string]string{"would_create": in.Name, "visibility": visibility(in.Public)}, nil
		}
		return map[string]string{"created": in.Name, "visibility": visibility(in.Public)}, nil
	})
	reg("git.branches", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in named
		if err := args(c, &in); err != nil {
			return nil, err
		}
		if !validRepo(in.Name) {
			return nil, fail("bad_request", "invalid repository name")
		}
		dir, _, err := f.need(p, in.Name, RoleRead)
		if err != nil {
			return nil, err
		}
		rs, err := refs(ctx, dir, "heads")
		if err != nil {
			return nil, err
		}
		out := map[string]string{}
		for _, r := range rs {
			out[r.Name] = r.Commit
		}
		return out, nil
	})
	reg("git.repo.get", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in named
		if err := args(c, &in); err != nil {
			return nil, err
		}
		if _, _, err := f.need(p, in.Name, RoleAdmin); err != nil {
			return nil, err
		}
		members, invites := f.members(in.Name)
		pending := []map[string]any{}
		for _, i := range invites {
			pending = append(pending, map[string]any{"id": i.ID, "role": i.Role, "user": i.User, "expires": i.Expires})
		}
		return map[string]any{"settings": f.repoMeta(in.Name), "members": members, "invites": pending}, nil
	})
	reg("git.repo.set", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct {
			Name        string  `json:"name"`
			Description *string `json:"description"`
			Public      *bool   `json:"public"`
			Approvals   *int    `json:"approvals"`
			Forks       *bool   `json:"forks"`
			Detach      bool    `json:"detach_mirror"`
		}
		if err := args(c, &in); err != nil {
			return nil, err
		}
		err := f.setRepo(ctx, p, in.Name, repoSettings{in.Description, in.Public, in.Approvals, in.Forks, in.Detach}, c.DryRun)
		return done(c.DryRun, "update settings", in.Name), err
	})
	reg("git.protect", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct{ Name, Pattern, Push string }
		if err := args(c, &in); err != nil {
			return nil, err
		}
		err := f.protect(p, in.Name, in.Pattern, in.Push, c.DryRun)
		return done(c.DryRun, "protect "+in.Pattern, in.Name), err
	})
	reg("git.invite", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct {
			Name, Role, User string
			Days             int
		}
		if err := args(c, &in); err != nil {
			return nil, err
		}
		role, ok := parseRole(in.Role)
		if !ok {
			return nil, fail("bad_request", "role must be reader, writer or admin")
		}
		code, err := f.invite(p, in.Name, role, in.User, in.Days, c.DryRun)
		if err != nil || c.DryRun {
			return done(c.DryRun, "invite a "+role.String(), in.Name), err
		}
		out := map[string]string{"code": code, "repo": in.Name, "role": role.String()}
		if base := displayRemote(f.cfg.PublicURL, false); base != "" {
			out["link"] = base + "/-/invite?code=" + code
		}
		return out, nil
	})
	reg("git.invite.revoke", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct{ ID string }
		if err := args(c, &in); err != nil {
			return nil, err
		}
		return done(c.DryRun, "revoke invitation", in.ID), f.revokeInvite(p, in.ID, c.DryRun)
	})
	reg("git.member.set", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct{ Name, User, Role string }
		if err := args(c, &in); err != nil {
			return nil, err
		}
		role, ok := parseRole(in.Role)
		if !ok && in.Role != "none" {
			return nil, fail("bad_request", "role must be none, reader, writer or admin")
		}
		return done(c.DryRun, "set "+in.User+" to "+role.String(), in.Name), f.setMember(p, in.Name, in.User, role, c.DryRun)
	})
	reg("git.user.set", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct {
			User      string  `json:"user"`
			Disabled  *bool   `json:"disabled"`
			SolPerson *string `json:"sol_person"`
			Email     *string `json:"email"`
		}
		if err := args(c, &in); err != nil {
			return nil, err
		}
		return done(c.DryRun, "update account", in.User), f.setUser(p, in.User, in.Disabled, in.SolPerson, in.Email, c.DryRun)
	})
	reg("git.users", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		if err := f.needOwner(p); err != nil && !p.Agent {
			return nil, err
		}
		var out []User
		f.view(func(st *state) {
			for _, u := range st.Users {
				out = append(out, *u)
			}
		})
		sortBy(out, func(u User) string { return u.Name })
		return out, nil
	})
	reg("git.token.create", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct {
			User  string   `json:"user"`
			Name  string   `json:"name"`
			Write bool     `json:"write"`
			Repos []string `json:"repos"`
			Days  int      `json:"days"`
		}
		if err := args(c, &in); err != nil {
			return nil, err
		}
		tok, err := f.newToken(p, in.User, in.Name, in.Write, in.Repos, in.Days, c.DryRun)
		if err != nil || c.DryRun {
			return done(c.DryRun, "create token "+in.Name, in.User), err
		}
		id, _, _ := splitSecret("rbx", tok)
		return map[string]string{"user": cmp(in.User, f.ownerName()), "id": id, "token": tok}, nil
	})
	reg("git.token.revoke", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct{ ID string }
		if err := args(c, &in); err != nil {
			return nil, err
		}
		return done(c.DryRun, "revoke token", in.ID), f.revokeToken(p, in.ID, c.DryRun)
	})
	reg("git.tokens", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		p.Agent, p.Write = false, true // listing shows no secrets
		return f.tokens(p), nil
	})
	reg("git.activity", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct {
			Name  string `json:"name"`
			Limit int    `json:"limit"`
		}
		if err := args(c, &in); err != nil {
			return nil, err
		}
		if in.Name != "" {
			if _, _, err := f.need(p, in.Name, RoleRead); err != nil {
				return nil, err
			}
		}
		return f.activity(in.Name, min(max(in.Limit, 1), 1000)), nil
	})
	reg("git.mirror.import", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct{ Name, Source string }
		if err := args(c, &in); err != nil {
			return nil, err
		}
		return done(c.DryRun, "mirror "+in.Source, in.Name), f.importMirror(ctx, p, in.Name, in.Source, c.DryRun)
	})
	reg("git.mirror.sync", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct {
			Name  string `json:"name"`
			Prune bool   `json:"prune"`
		}
		if err := args(c, &in); err != nil {
			return nil, err
		}
		return done(c.DryRun, "sync mirror", in.Name), f.syncMirror(ctx, p, in.Name, in.Prune, c.DryRun)
	})
	reg("git.issues", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct {
			Name  string `json:"name"`
			Pulls bool   `json:"pulls"`
			State string `json:"state"`
		}
		if err := args(c, &in); err != nil {
			return nil, err
		}
		if _, _, err := f.need(p, in.Name, RoleRead); err != nil {
			return nil, err
		}
		var open *bool
		if in.State != "all" {
			o := in.State != "closed"
			open = &o
		}
		return f.visibleIssues(p, in.Name, in.Pulls, open, ""), nil
	})
	reg("git.issue.create", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct{ Name, Title, Body string }
		if err := args(c, &in); err != nil {
			return nil, err
		}
		n, err := f.createIssue(p, in.Name, in.Title, in.Body, c.DryRun)
		return map[string]any{"dry_run": c.DryRun, "number": n}, err
	})
	reg("git.issue.comment", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct {
			Name   string `json:"name"`
			Number int    `json:"number"`
			Body   string `json:"body"`
		}
		if err := args(c, &in); err != nil {
			return nil, err
		}
		if _, ok := f.visibleIssue(p, in.Name, in.Number); !ok {
			return nil, errNotFound
		}
		return done(c.DryRun, "comment", in.Number), f.comment(p, in.Name, in.Number, in.Body, c.DryRun)
	})
	reg("git.issue.state", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct {
			Name   string `json:"name"`
			Number int    `json:"number"`
			Open   bool   `json:"open"`
		}
		if err := args(c, &in); err != nil {
			return nil, err
		}
		if _, ok := f.visibleIssue(p, in.Name, in.Number); !ok {
			return nil, errNotFound
		}
		return done(c.DryRun, map[bool]string{true: "reopen", false: "close"}[in.Open], in.Number), f.setIssueOpen(p, in.Name, in.Number, in.Open, c.DryRun)
	})
	reg("git.pull.create", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct {
			Name     string `json:"name"`
			Base     string `json:"base"`
			HeadRepo string `json:"head_repo"`
			Head     string `json:"head"`
			Title    string `json:"title"`
			Body     string `json:"body"`
		}
		if err := args(c, &in); err != nil {
			return nil, err
		}
		n, err := f.createPull(ctx, p, in.Name, in.Base, in.HeadRepo, in.Head, in.Title, in.Body, c.DryRun)
		return map[string]any{"dry_run": c.DryRun, "number": n}, err
	})
	reg("git.pull.review", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct {
			Name    string `json:"name"`
			Number  int    `json:"number"`
			Verdict string `json:"verdict"`
			Body    string `json:"body"`
		}
		if err := args(c, &in); err != nil {
			return nil, err
		}
		if _, ok := f.visibleIssue(p, in.Name, in.Number); !ok {
			return nil, errNotFound
		}
		return done(c.DryRun, in.Verdict, in.Number), f.review(ctx, p, in.Name, in.Number, in.Verdict, in.Body, c.DryRun)
	})
	reg("git.pull.line-comment", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct {
			Name   string `json:"name"`
			Number int    `json:"number"`
			LineComment
		}
		if err := args(c, &in); err != nil {
			return nil, err
		}
		if _, ok := f.visibleIssue(p, in.Name, in.Number); !ok {
			return nil, errNotFound
		}
		return done(c.DryRun, "line comment", in.Number), f.lineComment(ctx, p, in.Name, in.Number, in.LineComment, c.DryRun)
	})
	reg("git.pull.line-reply", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct {
			Name   string `json:"name"`
			Number int    `json:"number"`
			Thread int    `json:"thread"`
			Body   string `json:"body"`
		}
		if err := args(c, &in); err != nil {
			return nil, err
		}
		if _, ok := f.visibleIssue(p, in.Name, in.Number); !ok {
			return nil, errNotFound
		}
		return done(c.DryRun, "line reply", in.Number), f.replyLineComment(p, in.Name, in.Number, in.Thread, in.Body, c.DryRun)
	})
	reg("git.pull.merge", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct {
			Name   string `json:"name"`
			Number int    `json:"number"`
			Method string `json:"method"`
		}
		if err := args(c, &in); err != nil {
			return nil, err
		}
		if _, ok := f.visibleIssue(p, in.Name, in.Number); !ok {
			return nil, errNotFound
		}
		sha, err := f.merge(ctx, p, in.Name, in.Number, in.Method, c.DryRun)
		return map[string]any{"dry_run": c.DryRun, "commit": sha}, err
	})
	reg("git.release.create", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct{ Name, Tag, Target, Title, Notes string }
		if err := args(c, &in); err != nil {
			return nil, err
		}
		return done(c.DryRun, "create draft release", in.Tag), f.createRelease(ctx, p, in.Name, in.Tag, in.Target, in.Title, in.Notes, c.DryRun)
	})
	reg("git.release.publish", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in struct{ Name, Tag string }
		if err := args(c, &in); err != nil {
			return nil, err
		}
		return done(c.DryRun, "publish release", in.Tag), f.publishRelease(ctx, p, in.Name, in.Tag, c.DryRun)
	})
	reg("git.releases", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		var in named
		if err := args(c, &in); err != nil {
			return nil, err
		}
		_, role, err := f.need(p, in.Name, RoleRead)
		if err != nil {
			return nil, err
		}
		return f.releases(in.Name, role >= RoleWrite), nil
	})
	reg("git.release.key", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		k, err := f.publicKey()
		return map[string]string{"algorithm": "ML-DSA-87", "public_key": k}, err
	})
	reg("git.backup", func(ctx context.Context, p principal, c sol.Call) (any, error) {
		if err := f.needOwner(p); err != nil {
			return nil, err
		}
		if c.DryRun {
			return map[string]any{"dry_run": true, "would": "write a snapshot to backups/"}, nil
		}
		path, sum, err := f.backupToDir(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"file": path, "manifest": sum}, nil
	})
}
