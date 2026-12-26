package main

import (
	"context"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Issues, pull requests, reviews, merges and releases. Issue and pull request numbers share one
// sequence per repository, as on other forges.

const maxText = 64 << 10

func checkText(title, body string) error {
	title = strings.TrimSpace(title)
	if title == "" || len(title) > 200 || strings.ContainsAny(title, "\n\r") {
		return fail("bad_request", "a title of 1 to 200 characters is required")
	}
	if len(body) > maxText {
		return fail("bad_request", "text too long")
	}
	return nil
}

// issue returns a copy of an issue or pull request.
func (f *Forge) issue(repo string, n int) (Issue, bool) {
	var out Issue
	var ok bool
	f.view(func(st *state) {
		for _, i := range st.Issues[repo] {
			if i.Number == n {
				out, ok = cloneIssue(i), true
			}
		}
	})
	return out, ok
}

func cloneIssue(i *Issue) Issue {
	c := *i
	c.Comments = slices.Clone(i.Comments)
	if i.Pull != nil {
		pc := *i.Pull
		pc.Reviews = slices.Clone(i.Pull.Reviews)
		pc.HistoricalReviews = slices.Clone(i.Pull.HistoricalReviews)
		pc.LineComments = slices.Clone(i.Pull.LineComments)
		for k := range pc.LineComments {
			pc.LineComments[k].Replies = slices.Clone(pc.LineComments[k].Replies)
		}
		c.Pull = &pc
	}
	return c
}

// issues lists issues (pulls false) or pull requests (pulls true), newest first.
func (f *Forge) issues(repo string, pulls bool, open *bool, q string) []Issue {
	q = strings.ToLower(q)
	var out []Issue
	f.view(func(st *state) {
		for _, i := range st.Issues[repo] {
			if (i.Pull != nil) != pulls || (open != nil && i.Open != *open) {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(i.Title), q) && !strings.Contains(strings.ToLower(i.Body), q) {
				continue
			}
			out = append(out, cloneIssue(i))
		}
	})
	slices.SortFunc(out, func(a, b Issue) int { return b.Number - a.Number })
	return out
}

func (f *Forge) createIssue(p principal, repo, title, body string, dry bool) (int, error) {
	if _, _, err := f.need(p, repo, RoleRead); err != nil {
		return 0, err
	}
	if err := p.contribute(repo); err != nil {
		return 0, err
	}
	if err := checkText(title, body); err != nil {
		return 0, err
	}
	if dry {
		return 0, nil
	}
	var n int
	err := f.update(func(st *state) error {
		n = nextNumber(st, repo)
		now := f.now().UTC()
		st.Issues[repo] = append(st.Issues[repo], &Issue{Number: n, Title: strings.TrimSpace(title), Body: body, Author: p.name(), Open: true, Created: now, Updated: now})
		return nil
	})
	if err == nil {
		f.audit(p, "issue.create", repo, "#"+strconv.Itoa(n))
	}
	return n, err
}

func nextNumber(st *state, repo string) int {
	n := st.Next[repo]
	for _, i := range st.Issues[repo] {
		n = max(n, i.Number)
	}
	st.Next[repo] = n + 1
	return n + 1
}

// comment adds to an issue or pull request; readers who are signed in may comment.
func (f *Forge) comment(p principal, repo string, n int, body string, dry bool) error {
	if _, _, err := f.need(p, repo, RoleRead); err != nil {
		return err
	}
	if err := p.contribute(repo); err != nil {
		return err
	}
	if strings.TrimSpace(body) == "" || len(body) > maxText {
		return fail("bad_request", "a comment of up to 64 KiB is required")
	}
	if _, ok := f.issue(repo, n); !ok {
		return fail("not_found", "no such issue")
	}
	if dry {
		return nil
	}
	err := f.update(func(st *state) error {
		i := findIssue(st, repo, n)
		i.Comments = append(i.Comments, Comment{Author: p.name(), Body: body, Created: f.now().UTC()})
		i.Updated = f.now().UTC()
		return nil
	})
	if err == nil {
		f.audit(p, "issue.comment", repo, "#"+strconv.Itoa(n))
	}
	return err
}

func findIssue(st *state, repo string, n int) *Issue {
	for _, i := range st.Issues[repo] {
		if i.Number == n {
			return i
		}
	}
	return nil
}

// setIssueOpen closes or reopens; the author or a writer may do it. Merged pulls stay closed.
func (f *Forge) setIssueOpen(p principal, repo string, n int, open, dry bool) error {
	_, role, err := f.need(p, repo, RoleRead)
	if err != nil {
		return err
	}
	if err := p.contribute(repo); err != nil {
		return err
	}
	i, ok := f.issue(repo, n)
	if !ok {
		return fail("not_found", "no such issue")
	}
	if role < RoleWrite && i.Author != p.name() {
		return fail("forbidden", "only the author or a writer may do this")
	}
	if i.Pull != nil && i.Pull.Merged {
		return fail("conflict", "merged pull requests stay closed")
	}
	if dry {
		return nil
	}
	err = f.update(func(st *state) error {
		i := findIssue(st, repo, n)
		i.Open, i.Updated = open, f.now().UTC()
		return nil
	})
	if err == nil {
		f.audit(p, map[bool]string{true: "issue.reopen", false: "issue.close"}[open], repo, "#"+strconv.Itoa(n))
	}
	return err
}

// --- pull requests ---

func pullRef(n int) string { return "refs/pull/" + strconv.Itoa(n) + "/head" }

// createPull opens a pull request from head (a branch of headRepo: this repository or a fork
// the author can read) into base. The head commit is copied to refs/pull/<n>/head here.
func (f *Forge) createPull(ctx context.Context, p principal, repo, base, headRepo, head, title, body string, dry bool) (int, error) {
	dir, _, err := f.need(p, repo, RoleRead)
	if err != nil {
		return 0, err
	}
	if err := p.contribute(repo); err != nil {
		return 0, err
	}
	if headRepo == "" {
		headRepo = repo
	}
	headRole := RoleRead
	if headRepo != repo {
		headRole = RoleWrite
	}
	hdir, _, err := f.need(p, headRepo, headRole)
	if err != nil {
		return 0, err
	}
	if headRepo != repo && f.repoMeta(headRepo).ForkOf != repo {
		return 0, fail("bad_request", "the head repository must be this repository or a fork of it")
	}
	if err := checkText(title, body); err != nil {
		return 0, err
	}
	if !validBranch(base) || !validBranch(head) {
		return 0, fail("bad_request", "invalid branch")
	}
	if headRepo == repo && head == base {
		return 0, fail("bad_request", "head and base are the same branch")
	}
	baseID, err := resolve(ctx, dir, "refs/heads/"+base)
	if err != nil {
		return 0, fail("bad_request", "no base branch %s", base)
	}
	headID, err := resolve(ctx, hdir, "refs/heads/"+head)
	if err != nil {
		return 0, fail("bad_request", "no head branch %s", head)
	}
	if headRepo == repo && isAncestor(ctx, dir, headID, baseID) {
		return 0, fail("bad_request", "%s has nothing that %s lacks", head, base)
	}
	if dry {
		return 0, nil
	}
	var n int
	err = f.update(func(st *state) error {
		n = nextNumber(st, repo)
		return nil
	})
	if err != nil {
		return 0, err
	}
	sha, err := f.fetchHead(ctx, dir, hdir, headRepo == repo, head, n)
	if err != nil {
		return 0, err
	}
	err = f.update(func(st *state) error {
		now := f.now().UTC()
		st.Issues[repo] = append(st.Issues[repo], &Issue{Number: n, Title: strings.TrimSpace(title), Body: body, Author: p.name(), Open: true, Created: now, Updated: now,
			Pull: &Pull{Base: base, HeadRepo: headRepo, Head: head, HeadSHA: sha}})
		return nil
	})
	if err == nil {
		f.audit(p, "pull.create", repo, fmt.Sprintf("#%d %s:%s -> %s", n, headRepo, head, base))
	}
	return n, err
}

// fetchHead copies the head branch's commit to refs/pull/<n>/head of the base repository.
func (f *Forge) fetchHead(ctx context.Context, dir, hdir string, same bool, head string, n int) (string, error) {
	f.writes.RLock()
	defer f.writes.RUnlock()
	if same {
		id, err := resolve(ctx, dir, "refs/heads/"+head)
		if err != nil {
			return "", fail("conflict", "the head branch is gone")
		}
		_, err = runGit(ctx, dir, 256, nil, "update-ref", "--end-of-options", pullRef(n), id)
		return id, err
	}
	if _, err := runGit(ctx, dir, 4096, nil, "-c", "protocol.allow=never", "-c", "protocol.file.allow=always",
		"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--", hdir, "+refs/heads/"+head+":"+pullRef(n)); err != nil {
		return "", fail("conflict", "could not copy the head branch: %v", err)
	}
	return resolve(ctx, dir, pullRef(n))
}

// refreshPull brings a pull request's head up to date with its branch, if the branch exists.
func (f *Forge) refreshPull(ctx context.Context, repo string, n int) (Issue, error) {
	i, ok := f.issue(repo, n)
	if !ok || i.Pull == nil {
		return Issue{}, fail("not_found", "no such pull request")
	}
	// A fork submission is a snapshot. Later pushes may contain private work.
	if !i.Open || i.Pull.Merged || i.Pull.HeadRepo != repo {
		return i, nil
	}
	dir, err := f.repoDir(repo)
	if err != nil {
		return Issue{}, notFound
	}
	hdir, err := f.repoDir(i.Pull.HeadRepo)
	if err != nil {
		return i, nil
	}
	sha, err := f.fetchHead(ctx, dir, hdir, i.Pull.HeadRepo == repo, i.Pull.Head, n)
	if err != nil || sha == i.Pull.HeadSHA {
		return i, nil
	}
	f.update(func(st *state) error {
		if x := findIssue(st, repo, n); x != nil && x.Pull != nil {
			x.Pull.HeadSHA = sha
			x.Updated = f.now().UTC()
		}
		return nil
	})
	i.Pull.HeadSHA = sha
	return i, nil
}

// review records approve, changes or comment on the pull request's current head. Only writers'
// approvals count towards a merge, and never the author's.
func (f *Forge) review(ctx context.Context, p principal, repo string, n int, verdict, body string, dry bool) error {
	_, _, err := f.need(p, repo, RoleRead)
	if err != nil {
		return err
	}
	if err := p.contribute(repo); err != nil {
		return err
	}
	if verdict != "comment" && f.role(p, repo) < RoleWrite {
		return fail("forbidden", "a repository writer must submit a verdict")
	}
	if verdict != "approve" && verdict != "changes" && verdict != "comment" {
		return fail("bad_request", "a review is approve, changes or comment")
	}
	if len(body) > maxText {
		return fail("bad_request", "text too long")
	}
	i, visible := f.visibleIssue(p, repo, n)
	if !visible || i.Pull == nil {
		err = notFound
	} else if !dry {
		i, err = f.refreshPull(ctx, repo, n)
	}
	if err != nil {
		return err
	}
	if !i.Open {
		return fail("conflict", "the pull request is closed")
	}
	if verdict != "comment" && i.Author == p.name() {
		return fail("forbidden", "authors cannot approve or reject their own pull request")
	}
	if dry {
		return nil
	}
	err = f.update(func(st *state) error {
		x := findIssue(st, repo, n)
		x.Pull.Reviews = append(x.Pull.Reviews, Review{User: p.name(), State: verdict, Body: body, Commit: i.Pull.HeadSHA, Created: f.now().UTC()})
		x.Updated = f.now().UTC()
		return nil
	})
	if err == nil {
		f.audit(p, "pull.review", repo, fmt.Sprintf("#%d %s at %.10s", n, verdict, i.Pull.HeadSHA))
	}
	return err
}

// mergeState says whether a pull request can merge now and why not.
type mergeState struct {
	RequiredCI        string
	Approvals, Needed int
	Blocked           string
	Conflicts         []string
	FastForward       bool
	BaseSHA           string
}

// approvalsFor counts the distinct writers whose latest verdict on the current head approves.
func (f *Forge) approvalsFor(i Issue, repo string) (int, bool) {
	latest := map[string]Review{}
	for _, r := range i.Pull.Reviews {
		if r.State != "comment" {
			latest[r.User] = r
		}
	}
	n, changes := 0, false
	f.view(func(st *state) {
		for u, r := range latest {
			if u == i.Author || r.Commit != i.Pull.HeadSHA {
				continue
			}
			if st.role(principal{User: u, Write: true}, repo) < RoleWrite {
				continue
			}
			switch r.State {
			case "approve":
				n++
			case "changes":
				changes = true
			}
		}
	})
	return n, changes
}

func (f *Forge) checkMerge(ctx context.Context, repo string, i Issue) mergeState {
	var ms mergeState
	m := f.repoMeta(repo)
	ms.Needed = m.Approvals
	var changes bool
	ms.Approvals, changes = f.approvalsFor(i, repo)
	dir, err := f.repoDir(repo)
	switch {
	case err != nil:
		ms.Blocked = "repository missing"
	case !i.Open || i.Pull.Merged:
		ms.Blocked = "closed"
	case m.Mirror != "":
		ms.Blocked = "this repository is a read-only mirror"
	case changes:
		ms.Blocked = "a reviewer requested changes"
	case ms.Approvals < ms.Needed:
		ms.Blocked = fmt.Sprintf("needs %d approving review(s) from writers on the latest commit", ms.Needed)
	}
	if i.Open && !i.Pull.Merged {
		f.view(func(st *state) {
			if ciRequired(st, repo, i.Pull.Base) {
				ms.RequiredCI = headCheckStatus(st, repo, i.Pull.HeadSHA, f.now())
				if ms.Blocked == "" && ms.RequiredCI != "success" {
					ms.Blocked = "needs trusted CI for the current head"
				}
			}
		})
	}
	if err != nil {
		return ms
	}
	base, err := resolve(ctx, dir, "refs/heads/"+i.Pull.Base)
	if err != nil {
		ms.Blocked = "the base branch is gone"
		return ms
	}
	ms.BaseSHA = base
	ms.FastForward = isAncestor(ctx, dir, base, i.Pull.HeadSHA)
	if isAncestor(ctx, dir, i.Pull.HeadSHA, base) {
		ms.Blocked = "already in " + i.Pull.Base
		return ms
	}
	if !ms.FastForward {
		if _, conflicts, err := mergeTree(ctx, dir, base, i.Pull.HeadSHA); err != nil {
			ms.Blocked = "cannot compute the merge"
		} else if len(conflicts) > 0 {
			ms.Conflicts = conflicts
			if ms.Blocked == "" {
				ms.Blocked = "conflicts with " + i.Pull.Base
			}
		}
	}
	return ms
}

// merge merges a pull request into its base branch: a merge commit, or a fast-forward when
// method is "fast-forward". The base moves with a compare-and-swap, so a concurrent push makes
// the merge fail instead of losing that push.
func (f *Forge) merge(ctx context.Context, p principal, repo string, n int, method string, dry bool) (string, error) {
	dir, _, err := f.need(p, repo, RoleWrite)
	if err != nil {
		return "", err
	}
	if p.Agent {
		return "", fail("forbidden", "agents may not merge")
	}
	if method == "" {
		method = "merge"
	}
	if method != "merge" && method != "fast-forward" {
		return "", fail("bad_request", "method is merge or fast-forward")
	}
	i, visible := f.visibleIssue(p, repo, n)
	if !visible || i.Pull == nil {
		err = notFound
	} else if !dry {
		i, err = f.refreshPull(ctx, repo, n)
	}
	if err != nil {
		return "", err
	}
	ms := f.checkMerge(ctx, repo, i)
	if ms.Blocked != "" {
		return "", fail("conflict", "cannot merge: %s", ms.Blocked)
	}
	var newID string
	if method == "fast-forward" {
		if !ms.FastForward {
			return "", fail("conflict", "cannot fast-forward: %s has moved on", i.Pull.Base)
		}
		newID = i.Pull.HeadSHA
	}
	if dry {
		return "", nil
	}
	f.writes.Lock()
	defer f.writes.Unlock()
	if newID == "" {
		treeID, conflicts, err := mergeTree(ctx, dir, ms.BaseSHA, i.Pull.HeadSHA)
		if err != nil || len(conflicts) > 0 {
			return "", fail("conflict", "cannot merge: conflicts with %s", i.Pull.Base)
		}
		name, email := f.identity(p)
		msg := fmt.Sprintf("Merge pull request #%d from %s:%s\n\n%s\n", n, i.Pull.HeadRepo, i.Pull.Head, i.Title)
		newID, err = commitTree(ctx, dir, treeID, []string{ms.BaseSHA, i.Pull.HeadSHA}, msg, name, email)
		if err != nil {
			return "", err
		}
	}
	// Hold state stable across the final policy check and ref CAS. The exclusive
	// writes lock also keeps a concurrent network push from replacing the head.
	f.view(func(st *state) {
		if ciRequired(st, repo, i.Pull.Base) {
			hdir, e := f.repoDir(i.Pull.HeadRepo)
			if e != nil {
				err = fail("conflict", "pull head no longer exists")
				return
			}
			current, e := resolve(ctx, hdir, "refs/heads/"+i.Pull.Head)
			if e != nil || current != i.Pull.HeadSHA || !trustedHeadCheck(st, repo, current, f.now()) {
				err = fail("conflict", "needs trusted CI for the current head")
				return
			}
		}
		err = updateRef(ctx, dir, "refs/heads/"+i.Pull.Base, newID, ms.BaseSHA, fmt.Sprintf("ritbox: merge #%d by %s", n, p.name()))
		if err != nil {
			err = fail("conflict", "%s moved while merging; try again", i.Pull.Base)
		}
	})
	if err != nil {
		return "", err
	}
	err = f.update(func(st *state) error {
		x := findIssue(st, repo, n)
		x.Open, x.Updated = false, f.now().UTC()
		x.Pull.Merged, x.Pull.MergeSHA, x.Pull.MergedBy, x.Pull.MergedAt = true, newID, p.name(), f.now().UTC()
		return nil
	})
	f.audit(p, "pull.merge", repo, fmt.Sprintf("#%d %s into %s: %.10s..%.10s", n, method, i.Pull.Base, ms.BaseSHA, newID))
	return newID, err
}

// identity is the author of merge commits made by p.
func (f *Forge) identity(p principal) (string, string) {
	name := p.name()
	email := name + "@users.ritbox.invalid"
	f.view(func(st *state) {
		if u, ok := st.Users[p.User]; ok && u.Email != "" {
			email = u.Email
		}
	})
	return name, email
}

// --- releases ---

var assetName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,127}$`)

func (f *Forge) releases(repo string, drafts bool) []Release {
	var out []Release
	f.view(func(st *state) {
		for _, r := range st.Releases[repo] {
			if !r.Draft || drafts {
				c := *r
				c.Assets = slices.Clone(r.Assets)
				out = append(out, c)
			}
		}
	})
	slices.SortFunc(out, func(a, b Release) int { return b.Created.Compare(a.Created) })
	return out
}

func (f *Forge) release(repo, tag string) (Release, bool) {
	for _, r := range f.releases(repo, true) {
		if r.Tag == tag {
			return r, true
		}
	}
	return Release{}, false
}

func findRelease(st *state, repo, tag string) *Release {
	for _, r := range st.Releases[repo] {
		if r.Tag == tag {
			return r
		}
	}
	return nil
}

// createRelease starts a draft release for a tag. If the tag does not exist yet and target
// names a branch or commit, the tag is created there.
func (f *Forge) createRelease(ctx context.Context, p principal, repo, tag, target, title, notes string, dry bool) error {
	dir, _, err := f.need(p, repo, RoleWrite)
	if err != nil {
		return err
	}
	if p.Agent {
		return fail("forbidden", "agents may not publish releases")
	}
	if !validBranch(tag) {
		return fail("bad_request", "invalid tag")
	}
	if title == "" {
		title = tag
	}
	if err := checkText(title, notes); err != nil {
		return err
	}
	if _, ok := f.release(repo, tag); ok {
		return fail("conflict", "a release for %s exists", tag)
	}
	id, err := resolve(ctx, dir, "refs/tags/"+tag)
	newTag := err != nil
	if newTag {
		if target == "" {
			return fail("bad_request", "tag %s does not exist; give a target branch or commit", tag)
		}
		if id, err = resolve(ctx, dir, target); err != nil || !onBranchOrTag(ctx, dir, id) {
			return fail("bad_request", "unknown target %s", target)
		}
	}
	if f.repoMeta(repo).Mirror != "" {
		return fail("forbidden", "this repository is a read-only mirror")
	}
	if dry {
		return nil
	}
	if newTag {
		f.writes.RLock()
		err := updateRef(ctx, dir, "refs/tags/"+tag, id, strings.Repeat("0", len(id)), "ritbox: release by "+p.name())
		f.writes.RUnlock()
		if err != nil {
			return fail("conflict", "could not create tag %s", tag)
		}
	}
	err = f.update(func(st *state) error {
		st.Releases[repo] = append(st.Releases[repo], &Release{Tag: tag, Title: strings.TrimSpace(title), Notes: notes, Commit: id, Draft: true, Author: p.name(), Created: f.now().UTC()})
		return nil
	})
	if err == nil {
		f.audit(p, "release.create", repo, fmt.Sprintf("%s at %.10s", tag, id))
	}
	return err
}

func (f *Forge) assetPath(repo, tag, name string) string {
	return filepath.Join(f.root, "releases", repo, hex.EncodeToString([]byte(tag)), name)
}

// uploadAsset stores a file for a draft release. Assets are kept outside Git; once the release
// is published they never change.
func (f *Forge) uploadAsset(p principal, repo, tag, name string, r io.Reader, dry bool) (Asset, error) {
	if _, _, err := f.need(p, repo, RoleWrite); err != nil {
		return Asset{}, err
	}
	if p.Agent {
		return Asset{}, fail("forbidden", "agents may not publish releases")
	}
	if !assetName.MatchString(name) {
		return Asset{}, fail("bad_request", "invalid asset name")
	}
	rel, ok := f.release(repo, tag)
	if !ok {
		return Asset{}, fail("not_found", "no such release")
	}
	if !rel.Draft {
		return Asset{}, fail("conflict", "published releases cannot change")
	}
	if slices.ContainsFunc(rel.Assets, func(a Asset) bool { return a.Name == name }) {
		return Asset{}, fail("conflict", "asset %s exists", name)
	}
	if dry {
		return Asset{}, nil
	}
	f.writes.RLock()
	defer f.writes.RUnlock()
	dst := f.assetPath(repo, tag, name)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return Asset{}, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".upload-*")
	if err != nil {
		return Asset{}, err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(r, f.cfg.MaxAsset+1))
	if err == nil {
		err = tmp.Sync()
	}
	tmp.Close()
	if err != nil {
		return Asset{}, err
	}
	if n > f.cfg.MaxAsset {
		return Asset{}, fail("too_large", "asset larger than %d bytes", f.cfg.MaxAsset)
	}
	a := Asset{Name: name, Size: n, SHA256: hex.EncodeToString(h.Sum(nil)), By: p.name(), Uploaded: f.now().UTC()}
	err = f.update(func(st *state) error {
		x := findRelease(st, repo, tag)
		if x == nil || !x.Draft {
			return fail("conflict", "published releases cannot change")
		}
		if slices.ContainsFunc(x.Assets, func(o Asset) bool { return o.Name == name }) {
			return fail("conflict", "asset %s exists", name)
		}
		if err := os.Link(tmp.Name(), dst); err != nil {
			return err
		}
		x.Assets = append(x.Assets, a)
		return nil
	})
	if err != nil {
		return Asset{}, err
	}
	f.audit(p, "release.asset", repo, fmt.Sprintf("%s %s sha256:%s", tag, name, a.SHA256))
	return a, nil
}

// publishRelease freezes a draft: its tag must still point at the commit it was made for.
func (f *Forge) publishRelease(ctx context.Context, p principal, repo, tag string, dry bool) error {
	dir, _, err := f.need(p, repo, RoleWrite)
	if err != nil {
		return err
	}
	if p.Agent {
		return fail("forbidden", "agents may not publish releases")
	}
	rel, ok := f.release(repo, tag)
	if !ok {
		return fail("not_found", "no such release")
	}
	if !rel.Draft {
		return fail("conflict", "already published")
	}
	id, err := resolve(ctx, dir, "refs/tags/"+tag)
	if err != nil || id != rel.Commit {
		return fail("conflict", "tag %s no longer points at %.10s", tag, rel.Commit)
	}
	for _, a := range rel.Assets {
		if got, err := fileSHA256(f.assetPath(repo, tag, a.Name)); err != nil || got != a.SHA256 {
			return fail("conflict", "asset %s does not match its checksum", a.Name)
		}
	}
	if dry {
		return nil
	}
	err = f.update(func(st *state) error {
		x := findRelease(st, repo, tag)
		x.Draft, x.Published = false, f.now().UTC()
		return nil
	})
	if err == nil {
		f.audit(p, "release.publish", repo, fmt.Sprintf("%s at %.10s, %d assets", tag, rel.Commit, len(rel.Assets)))
	}
	return err
}

// deleteRelease removes a release and its files (admins only for published ones). The tag
// stays in Git.
func (f *Forge) deleteRelease(p principal, repo, tag string, dry bool) error {
	_, role, err := f.need(p, repo, RoleWrite)
	if err != nil {
		return err
	}
	rel, ok := f.release(repo, tag)
	if !ok {
		return fail("not_found", "no such release")
	}
	if !rel.Draft && role < RoleAdmin {
		return fail("forbidden", "only admins may delete a published release")
	}
	if dry {
		return nil
	}
	err = f.update(func(st *state) error {
		st.Releases[repo] = slices.DeleteFunc(st.Releases[repo], func(r *Release) bool { return r.Tag == tag })
		return nil
	})
	if err == nil {
		os.RemoveAll(filepath.Join(f.root, "releases", repo, hex.EncodeToString([]byte(tag))))
		f.audit(p, "release.delete", repo, tag)
	}
	return err
}

func fileSHA256(p string) (string, error) {
	fh, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer fh.Close()
	h := sha256.New()
	if _, err := io.Copy(h, fh); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// releaseManifest is the signed description of a published release that installers should
// check: the tag, the commit and each asset's size and SHA-256. It never follows a branch.
type releaseManifest struct {
	Repo      string          `json:"repo"`
	Tag       string          `json:"tag"`
	Commit    string          `json:"commit"`
	Published time.Time       `json:"published"`
	Assets    []manifestAsset `json:"assets"`
}

type manifestAsset struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

func (f *Forge) manifest(rel Release, repo string) ([]byte, error) {
	m := releaseManifest{Repo: repo, Tag: rel.Tag, Commit: rel.Commit, Published: rel.Published, Assets: []manifestAsset{}}
	for _, a := range rel.Assets {
		m.Assets = append(m.Assets, manifestAsset{a.Name, a.Size, a.SHA256})
	}
	return json.MarshalIndent(m, "", " ")
}

// signingKey is the node's ML-DSA-87 release key, made on first use and kept in the data
// folder (and so in backups).
func (f *Forge) signingKey() (*mldsa.PrivateKey, error) {
	p := filepath.Join(f.root, "forge", "release-key.seed")
	seed, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		seed = make([]byte, mldsa.PrivateKeySize)
		rand.Read(seed)
		err = writeFileAtomic(p, seed, 0o600)
	}
	if err != nil {
		return nil, err
	}
	return mldsa.NewPrivateKey(mldsa.MLDSA87(), seed)
}

func (f *Forge) signManifest(b []byte) (string, error) {
	k, err := f.signingKey()
	if err != nil {
		return "", err
	}
	sig, err := k.Sign(rand.Reader, b, &mldsa.Options{})
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}

func (f *Forge) publicKey() (string, error) {
	k, err := f.signingKey()
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(k.PublicKey().Bytes()), nil
}

// verifyManifest checks a manifest signature against a base64 public key.
func verifyManifest(pub, sig string, b []byte) error {
	pk, err := base64.StdEncoding.DecodeString(pub)
	if err != nil {
		return err
	}
	s, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sig))
	if err != nil {
		return err
	}
	k, err := mldsa.NewPublicKey(mldsa.MLDSA87(), pk)
	if err != nil {
		return err
	}
	return mldsa.Verify(k, b, s, &mldsa.Options{})
}
