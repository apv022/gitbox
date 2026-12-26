package main

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"
)

// repoView is what every repository page shows in its header.
type repoView struct {
	Name, Description, Default, Clone, SolClone, Mirror, ForkOf string
	Public                                                      bool
	Role                                                        Role
	Admin, Writer, Forks                                        bool
}

func (f *Forge) repoPage(q *rq, repo, sub string) {
	dir, role, err := f.need(q.p, repo, RoleRead)
	if err != nil {
		if q.p.anonymous() && !q.sol {
			// Private and missing look the same: ask to sign in.
			q.fail(fail("unauthorized", "sign in"))
			return
		}
		q.fail(err)
		return
	}
	m := f.repoMeta(repo)
	rv := &repoView{Name: repo, Description: m.Description, Public: m.Public, Role: role, Admin: role >= RoleAdmin, Writer: role >= RoleWrite,
		Default: headBranch(q.ctx(), dir), Clone: f.cloneURL(repo), Mirror: m.Mirror, ForkOf: m.ForkOf, Forks: m.Forks || role >= RoleAdmin}
	if rv.ForkOf != "" && f.role(q.p, rv.ForkOf) < RoleRead {
		rv.ForkOf = ""
	}
	if f.cfg.SolRemote != "" {
		rv.SolClone = strings.TrimSuffix(f.cfg.SolRemote, "/") + "/" + repo
	}
	data := map[string]any{"Repo": rv, "Title": repo}
	query := q.r.URL.Query()
	ref := query.Get("ref")
	if ref == "" {
		ref = rv.Default
	}
	head, num, _ := strings.Cut(sub, "/")
	switch head {
	case "":
		f.summary(q, dir, rv, data)
	case "find", "blame":
		if head != sub {
			q.fail(notFound)
			return
		}
		q.inspectFiles(dir, rv, head, ref, data)
	case "tree", "blob":
		f.browse(q, dir, rv, head, ref, query.Get("path"), data)
	case "commits":
		f.commits(q, dir, ref, query.Get("path"), query.Get("page"), data)
	case "commit":
		f.commitPage(q, dir, num, data)
	case "compare":
		f.compare(q, dir, query.Get("base"), query.Get("head"), data)
	case "branches", "tags":
		kind := map[string]string{"branches": "heads", "tags": "tags"}[head]
		rs, err := refs(q.ctx(), dir, kind)
		if err != nil {
			q.fail(err)
			return
		}
		data["Refs"], data["Kind"] = rs, head
		data["Title"] = repo + " " + head
		q.render(200, "refs", data)
	case "archive":
		f.archivePage(q, dir, repo, ref, query.Get("format"))
	case "issues", "pulls":
		f.issuePages(q, dir, rv, head == "pulls", num, data)
	case "release", "releases":
		f.releasePages(q, dir, rv, head, num, data)
	case "settings":
		f.settingsPage(q, rv, num, data)
	case "activity":
		if role < RoleAdmin {
			q.fail(fail("forbidden", "admin access required"))
			return
		}
		data["Activity"], data["Title"] = f.activity(repo, 200), repo+" activity"
		q.render(200, "activity", data)
	case "fork":
		if !q.post() {
			return
		}
		name := q.form("name")
		if err := f.fork(q.ctx(), q.p, repo, name, false); err != nil {
			q.fail(err)
			return
		}
		q.redirect("/" + name)
	default:
		q.fail(notFound)
	}
}

func (f *Forge) summary(q *rq, dir string, rv *repoView, data map[string]any) {
	if rv.Default != "" {
		id, err := q.browseCommit(q.ctx(), dir, rv.Name, rv.Default)
		if err == nil {
			es, _ := tree(q.ctx(), dir, id, "")
			data["Entries"], data["Ref"] = es, rv.Default
			for _, e := range es {
				if e.Type == "blob" && strings.HasPrefix(strings.ToLower(e.Name), "readme") {
					b, trunc, err := blob(q.ctx(), dir, id, e.Name, 256<<10)
					if err == nil && utf8.Valid(b) {
						data["Readme"], data["ReadmeName"], data["ReadmeCut"] = string(b), e.Name, trunc
					}
					break
				}
			}
			if cs, err := history(q.ctx(), dir, id, "", "", 0, 1); err == nil && len(cs) == 1 {
				data["Last"] = cs[0]
			}
		}
	}
	q.render(200, "repo", data)
}

func (f *Forge) browse(q *rq, dir string, rv *repoView, kind, ref, p string, data map[string]any) {
	id, err := q.browseCommit(q.ctx(), dir, rv.Name, ref)
	if err != nil {
		q.fail(fail("not_found", "no such branch, tag or commit"))
		return
	}
	cp, ok := cleanPath(p)
	if !ok {
		q.fail(fail("bad_request", "invalid path"))
		return
	}
	data["Ref"], data["Path"], data["Commit"] = ref, cp, id
	data["Title"] = rv.Name + ": " + cmp(cp, "/")
	if kind == "tree" {
		es, err := tree(q.ctx(), dir, id, cp)
		if err != nil {
			q.fail(fail("not_found", "no such directory"))
			return
		}
		data["Entries"] = es
		q.render(200, "tree", data)
		return
	}
	b, trunc, err := blob(q.ctx(), dir, id, cp, 2<<20)
	if err != nil {
		q.fail(fail("not_found", "no such file"))
		return
	}
	if utf8.Valid(b) && !strings.ContainsRune(string(b), 0) {
		// A byte cap alone still permits millions of table rows for tiny lines.
		const maxLines = 10000
		lines := strings.SplitN(strings.TrimSuffix(string(b), "\n"), "\n", maxLines+1)
		if len(lines) > maxLines {
			lines, trunc = lines[:maxLines], true
		}
		data["Lines"] = lines
	} else {
		data["Binary"] = true
	}
	data["Size"], data["Cut"] = int64(len(b)), trunc
	q.render(200, "blob", data)
}

func (f *Forge) commits(q *rq, dir, ref, p, page string, data map[string]any) {
	id, err := q.browseCommit(q.ctx(), dir, data["Repo"].(*repoView).Name, ref)
	if err != nil {
		q.fail(fail("not_found", "no such branch, tag or commit"))
		return
	}
	cp, ok := cleanPath(p)
	if !ok {
		q.fail(fail("bad_request", "invalid path"))
		return
	}
	n, _ := strconv.Atoi(page)
	n = max(n, 0)
	spec := ""
	if cp != "" {
		spec = ":(literal)" + cp
	}
	cs, err := history(q.ctx(), dir, id, "", spec, n*50, 51)
	if err != nil {
		q.fail(err)
		return
	}
	if len(cs) > 50 {
		data["Next"] = n + 1
		cs = cs[:50]
	}
	if n > 0 {
		data["Prev"] = n - 1
	}
	data["Commits"], data["Ref"], data["Path"] = cs, ref, cp
	data["Title"] = data["Repo"].(*repoView).Name + " history"
	q.render(200, "commits", data)
}

func (f *Forge) commitPage(q *rq, dir, rev string, data map[string]any) {
	id, err := q.browseCommit(q.ctx(), dir, data["Repo"].(*repoView).Name, rev)
	if err != nil || !shortHex.MatchString(rev) {
		q.fail(fail("not_found", "no such commit"))
		return
	}
	c, err := showCommit(q.ctx(), dir, id)
	if err != nil {
		q.fail(err)
		return
	}
	d, cut, err := diff(q.ctx(), dir, "", id, 1<<20)
	if err != nil {
		q.fail(err)
		return
	}
	data["C"], data["Diff"], data["Cut"] = c, d, cut
	data["Title"] = c.Subject
	q.render(200, "commit", data)
}

func (f *Forge) compare(q *rq, dir, base, head string, data map[string]any) {
	data["Base"], data["Head"], data["Title"] = base, head, "Compare"
	if base == "" || head == "" {
		q.render(200, "compare", data)
		return
	}
	repo := data["Repo"].(*repoView).Name
	b, err1 := q.browseCommit(q.ctx(), dir, repo, base)
	h, err2 := q.browseCommit(q.ctx(), dir, repo, head)
	if err1 != nil || err2 != nil {
		q.fail(fail("not_found", "no such branch, tag or commit"))
		return
	}
	mb, err := mergeBase(q.ctx(), dir, b, h)
	if err != nil {
		q.fail(fail("bad_request", "these have no common history"))
		return
	}
	cs, _ := history(q.ctx(), dir, h, mb, "", 0, 250)
	d, cut, err := diff(q.ctx(), dir, mb, h, 1<<20)
	if err != nil {
		q.fail(err)
		return
	}
	data["Commits"], data["Diff"], data["Cut"] = cs, d, cut
	q.render(200, "compare", data)
}

func (f *Forge) archivePage(q *rq, dir, repo, ref, format string) {
	if format != "zip" {
		format = "tar.gz"
	}
	id, err := q.browseCommit(q.ctx(), dir, repo, ref)
	if err != nil {
		q.fail(fail("not_found", "no such branch, tag or commit"))
		return
	}
	name := fmt.Sprintf("%s-%s", repo, id[:10])
	q.w.Header().Set("Content-Type", map[string]string{"zip": "application/zip", "tar.gz": "application/gzip"}[format])
	q.w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name+"."+format))
	if err := archive(q.ctx(), dir, id, name, format, q.w); err != nil {
		q.f.audit(q.p, "archive.error", repo, err.Error())
	}
}

// --- issues and pull requests ---

func (f *Forge) issuePages(q *rq, dir string, rv *repoView, pulls bool, rest string, data map[string]any) {
	kind := map[bool]string{false: "issues", true: "pulls"}[pulls]
	data["Kind"] = kind
	num, action, _ := strings.Cut(rest, "/")
	if num == "" {
		st := q.r.URL.Query().Get("state")
		open := st != "closed"
		var openp *bool
		if st != "all" {
			openp = &open
		}
		data["Issues"], data["State"], data["Query"] = f.visibleIssues(q.p, rv.Name, pulls, openp, q.r.URL.Query().Get("q")), cmp(st, "open"), q.r.URL.Query().Get("q")
		data["Title"] = rv.Name + " " + kind
		q.render(200, "issues", data)
		return
	}
	if num == "new" {
		f.newIssue(q, dir, rv, pulls, data)
		return
	}
	n, err := strconv.Atoi(num)
	if err != nil || n <= 0 {
		q.fail(notFound)
		return
	}
	i, ok := f.visibleIssue(q.p, rv.Name, n)
	if !ok || (i.Pull != nil) != pulls {
		q.fail(fail("not_found", "no such %s", strings.TrimSuffix(kind, "s")))
		return
	}
	if action != "" {
		if !q.post() {
			return
		}
		switch action {
		case "comment":
			err = f.comment(q.p, rv.Name, n, q.r.PostFormValue("body"), false)
		case "state":
			err = f.setIssueOpen(q.p, rv.Name, n, q.form("open") == "true", false)
		case "line-comment":
			if !pulls {
				q.fail(notFound)
				return
			}
			line, _ := strconv.Atoi(q.form("line"))
			err = f.lineComment(q.ctx(), q.p, rv.Name, n, LineComment{BaseSHA: q.form("base"), HeadSHA: q.form("head"), Path: q.form("path"), Side: q.form("side"), Line: line, Body: q.r.PostFormValue("body")}, false)
		case "line-reply":
			if !pulls {
				q.fail(notFound)
				return
			}
			thread, _ := strconv.Atoi(q.form("thread"))
			err = f.replyLineComment(q.p, rv.Name, n, thread, q.r.PostFormValue("body"), false)
		case "review":
			err = f.review(q.ctx(), q.p, rv.Name, n, q.form("verdict"), q.r.PostFormValue("body"), false)
		case "merge":
			_, err = f.merge(q.ctx(), q.p, rv.Name, n, q.form("method"), false)
		default:
			err = notFound
		}
		if err != nil {
			q.fail(err)
			return
		}
		q.redirect(fmt.Sprintf("/%s/%s/%d", rv.Name, kind, n))
		return
	}
	data["Issue"], data["Title"] = i, i.Title
	if i.Pull != nil {
		// Refresh writes a ref and merge simulation can write Git objects.
		// Public visitors see the pinned review. Signed-in same-repository
		// reviewers need the latest head to recognize stale line comments.
		canUpdate := publicReadOnlyOrigin(q.r) == "" && !q.p.anonymous() &&
			(rv.Name == i.Pull.HeadRepo || rv.Writer || (q.p.name() == i.Author && f.role(q.p, i.Pull.HeadRepo) >= RoleWrite))
		if canUpdate {
			i, err = f.refreshPull(q.ctx(), rv.Name, n)
			if err != nil {
				q.fail(err)
				return
			}
			data["Issue"] = i
		}
		threads := make([]struct {
			ID int
			LineComment
		}, len(i.Pull.LineComments))
		for k, c := range i.Pull.LineComments {
			threads[k].ID = k + 1
			threads[k].LineComment = c
		}
		data["LineThreads"] = threads
		var base string
		if canUpdate {
			ms := f.checkMerge(q.ctx(), rv.Name, i)
			data["Merge"], base = ms, ms.BaseSHA
		} else {
			base, _ = resolve(q.ctx(), dir, "refs/heads/"+i.Pull.Base)
		}
		data["ReviewBase"] = base
		checks, err := f.checksFor(q.p, rv.Name, i.Pull.HeadSHA)
		if err == nil {
			data["Checks"] = checks
		}
		if i.Pull.Merged {
			if c, err := showCommit(q.ctx(), dir, i.Pull.MergeSHA); err == nil && len(c.Parents) > 0 {
				base = c.Parents[0]
			}
		}
		if base != "" {
			if mb, err := mergeBase(q.ctx(), dir, base, i.Pull.HeadSHA); err == nil {
				cs, _ := history(q.ctx(), dir, i.Pull.HeadSHA, mb, "", 0, 250)
				patch, _ := runGit(q.ctx(), dir, 1<<20, nil, "diff", "--no-color", "--no-renames", "--no-ext-diff", "--no-textconv", "--end-of-options", mb, i.Pull.HeadSHA, "--")
				data["Commits"], data["Diff"], data["Cut"] = cs, string(patch.out), patch.truncated
			}
		}
	}
	q.render(200, "issue", data)
}

func (f *Forge) newIssue(q *rq, dir string, rv *repoView, pulls bool, data map[string]any) {
	data["Title"] = "New " + map[bool]string{false: "issue", true: "pull request"}[pulls]
	if q.p.anonymous() {
		q.fail(fail("unauthorized", "sign in first"))
		return
	}
	if q.r.Method == http.MethodPost {
		if !q.post() {
			return
		}
		var n int
		var err error
		if pulls {
			n, err = f.createPull(q.ctx(), q.p, rv.Name, q.form("base"), q.form("head_repo"), q.form("head"), q.form("title"), q.r.PostFormValue("body"), false)
		} else {
			n, err = f.createIssue(q.p, rv.Name, q.form("title"), q.r.PostFormValue("body"), false)
		}
		if err != nil {
			data["Error"], data["Form"] = err.Error(), q.r.PostForm
			bs, _ := refs(q.ctx(), dir, "heads")
			data["Branches"] = bs
			q.render(httpStatus(err), "newissue", data)
			return
		}
		q.redirect(fmt.Sprintf("/%s/%s/%d", rv.Name, map[bool]string{false: "issues", true: "pulls"}[pulls], n))
		return
	}
	bs, _ := refs(q.ctx(), dir, "heads")
	data["Branches"], data["Pulls"] = bs, pulls
	data["Base"], data["HeadParam"], data["HeadRepo"] = cmp(q.r.URL.Query().Get("base"), rv.Default), q.r.URL.Query().Get("head"), q.r.URL.Query().Get("head_repo")
	q.render(200, "newissue", data)
}

// --- releases ---

func (f *Forge) releasePages(q *rq, dir string, rv *repoView, head, action string, data map[string]any) {
	tag := q.r.URL.Query().Get("tag")
	if head == "releases" {
		if action == "new" {
			if !rv.Writer {
				q.fail(fail("forbidden", "write access required"))
				return
			}
			if q.r.Method == http.MethodPost {
				if !q.post() {
					return
				}
				tag = q.form("tag")
				if err := f.createRelease(q.ctx(), q.p, rv.Name, tag, q.form("target"), q.form("title"), q.r.PostFormValue("notes"), false); err != nil {
					q.fail(err)
					return
				}
				q.redirect("/" + rv.Name + "/release?tag=" + urlq(tag))
				return
			}
			ts, _ := refs(q.ctx(), dir, "tags")
			data["Tags"], data["Title"] = ts, "New release"
			q.render(200, "newrelease", data)
			return
		}
		data["Releases"], data["Title"] = f.releases(rv.Name, rv.Writer), rv.Name+" releases"
		q.render(200, "releases", data)
		return
	}
	rel, ok := f.release(rv.Name, tag)
	if !ok || (rel.Draft && !rv.Writer) {
		q.fail(fail("not_found", "no such release"))
		return
	}
	switch action {
	case "":
		data["Rel"], data["Title"] = rel, rel.Title
		q.render(200, "release", data)
	case "download":
		name := q.r.URL.Query().Get("name")
		for _, a := range rel.Assets {
			if a.Name == name {
				h := q.w.Header()
				h.Set("Content-Type", "application/octet-stream")
				h.Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", a.Name))
				h.Set("X-Checksum-Sha256", a.SHA256)
				h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
				http.ServeFile(q.w, q.r, f.assetPath(rv.Name, rel.Tag, a.Name))
				return
			}
		}
		q.fail(fail("not_found", "no such asset"))
	case "manifest", "manifest.sig":
		if rel.Draft {
			q.fail(fail("not_found", "drafts have no manifest"))
			return
		}
		b, err := f.manifest(rel, rv.Name)
		if err != nil {
			q.fail(err)
			return
		}
		if action == "manifest.sig" {
			sig, err := f.signManifest(b)
			if err != nil {
				q.fail(err)
				return
			}
			q.w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			fmt.Fprintln(q.w, sig)
			return
		}
		q.w.Header().Set("Content-Type", "application/json")
		q.w.Write(b)
	case "upload", "publish", "delete":
		if !q.post() {
			return
		}
		var err error
		switch action {
		case "upload":
			file, hdr, ferr := q.r.FormFile("file")
			if ferr != nil {
				q.fail(fail("bad_request", "choose a file"))
				return
			}
			defer file.Close()
			name := cmp(q.form("name"), hdr.Filename)
			_, err = f.uploadAsset(q.p, rv.Name, tag, name, file, false)
		case "publish":
			err = f.publishRelease(q.ctx(), q.p, rv.Name, tag, false)
		case "delete":
			err = f.deleteRelease(q.p, rv.Name, tag, false)
			if err == nil {
				q.redirect("/" + rv.Name + "/releases")
				return
			}
		}
		if err != nil {
			q.fail(err)
			return
		}
		q.redirect("/" + rv.Name + "/release?tag=" + urlq(tag))
	default:
		q.fail(notFound)
	}
}

func urlq(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, "%", "%25"), "&", "%26") }

// --- settings ---

func (f *Forge) settingsPage(q *rq, rv *repoView, action string, data map[string]any) {
	if !rv.Admin {
		q.fail(fail("forbidden", "admin access required"))
		return
	}
	canGitHub := f.isOwner(q.p) && ((q.sol && q.p.Owner) || (!q.sol && q.r.TLS != nil && q.p.Via == "session"))
	data["CanGitHub"] = canGitHub
	if canGitHub {
		if link := f.github.get(rv.Name); link != nil {
			data["GitHub"] = link.view
		}
	}
	if strings.HasPrefix(action, "github-") {
		if !canGitHub {
			q.fail(fail("forbidden", "open as owner through Sol or a direct HTTPS session"))
			return
		}
		q.r.Body = http.MaxBytesReader(q.w, q.r.Body, 8192)
		if !q.post() {
			return
		}
		in := githubArgs{Name: rv.Name, Destination: q.form("destination"), Visibility: q.form("visibility")}
		if action == "github-push" {
			in.Branch, in.reviewedCommit, _ = strings.Cut(q.form("branch"), ":")
			if !hexID.MatchString(in.reviewedCommit) || q.form("reviewed") != "yes" {
				q.fail(fail("bad_request", "review the selected branch and destination before pushing"))
				return
			}
		}
		_, err := f.githubOp(q.ctx(), q.p, strings.TrimPrefix(action, "github-"), in, q.form("token"), false)
		if err != nil {
			q.fail(err)
			return
		}
		q.redirect("/" + rv.Name + "/settings")
		return
	}
	if q.r.Method == http.MethodPost {
		if !q.post() {
			return
		}
		var err error
		switch action {
		case "":
			desc := q.form("description")
			public := q.form("visibility") == "public"
			forks := q.form("forks") == "on"
			appr, aerr := strconv.Atoi(q.form("approvals"))
			if aerr != nil {
				err = fail("bad_request", "approvals must be a number")
				break
			}
			err = f.setRepo(q.ctx(), q.p, rv.Name, repoSettings{Description: &desc, Public: &public, Approvals: &appr, Forks: &forks, Detach: q.form("detach") == "on"}, false)
		case "member":
			role, ok := parseRole(q.form("role"))
			if !ok && q.form("role") != "none" {
				err = fail("bad_request", "invalid role")
				break
			}
			err = f.setMember(q.p, rv.Name, q.form("user"), role, false)
		case "invite":
			role, _ := parseRole(q.form("role"))
			days, _ := strconv.Atoi(q.form("days"))
			var code string
			code, err = f.invite(q.p, rv.Name, role, q.form("user"), days, false)
			if err == nil {
				data["Code"], data["Title"] = code, "Invitation"
				data["Link"] = strings.TrimSuffix(displayRemote(f.cfg.PublicURL, false), "/") + "/-/invite?code=" + code
				q.render(200, "invited", data)
				return
			}
		case "revoke":
			err = f.revokeInvite(q.p, q.form("id"), false)
		case "protect":
			err = f.protect(q.p, rv.Name, q.form("pattern"), q.form("push"), false)
		default:
			err = notFound
		}
		if err != nil {
			q.fail(err)
			return
		}
		q.redirect("/" + rv.Name + "/settings")
		return
	}
	m := f.repoMeta(rv.Name)
	members, invites := f.members(rv.Name)
	type mrow struct {
		Name string
		Role Role
	}
	var rows []mrow
	for n, r := range members {
		rows = append(rows, mrow{n, r})
	}
	sortBy(rows, func(r mrow) string { return r.Name })
	data["Meta"], data["Members"], data["Invites"], data["Title"] = m, rows, invites, rv.Name+" settings"
	q.render(200, "settings", data)
}
