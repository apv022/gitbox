package main

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// LineComment is immutable context, never a review verdict or approval.
type LineComment struct {
	BaseSHA string      `json:"base_sha"`
	HeadSHA string      `json:"head_sha"`
	Path    string      `json:"path"`
	Side    string      `json:"side"`
	Line    int         `json:"line"`
	Body    string      `json:"body"`
	Author  string      `json:"author"`
	Created time.Time   `json:"created"`
	Replies []LineReply `json:"replies,omitempty"`
}

var lineHunk = regexp.MustCompile(`^@@ -([0-9]+)(?:,[0-9]+)? \+([0-9]+)(?:,[0-9]+)? @@(?: .*)?$`)

func changedLine(patch, side string, line int) bool {
	old, newLine := 0, 0
	in := false
	for _, row := range strings.Split(patch, "\n") {
		if m := lineHunk.FindStringSubmatch(row); m != nil {
			var e, e2 error
			old, e = strconv.Atoi(m[1])
			newLine, e2 = strconv.Atoi(m[2])
			in = e == nil && e2 == nil
			continue
		}
		if strings.HasPrefix(row, "diff --git ") {
			in = false
		}
		if !in || row == "" {
			continue
		}
		switch row[0] {
		case ' ':
			old++
			newLine++
		case '-':
			if side == "old" && old == line {
				return true
			}
			old++
		case '+':
			if side == "new" && newLine == line {
				return true
			}
			newLine++
		}
	}
	return false
}

func (f *Forge) lineComment(ctx context.Context, p principal, repo string, n int, c LineComment, dry bool) error {
	dir, _, err := f.need(p, repo, RoleRead)
	if err != nil {
		return err
	}
	if err := p.contribute(repo); err != nil {
		return err
	}
	if p.Agent {
		return fail("forbidden", "an owner or signed-in reader must write the comment")
	}
	clean, ok := cleanPath(c.Path)
	if !fullCommit.MatchString(c.BaseSHA) || !fullCommit.MatchString(c.HeadSHA) || !ok || clean == "" || clean != c.Path || !utf8.ValidString(clean) || len(clean) > 1024 || strings.ContainsAny(clean, "\\\t") || c.Line < 1 || c.Line > 10_000_000 || (c.Side != "old" && c.Side != "new") || len(c.Body) > 4096 || strings.TrimSpace(c.Body) == "" || !utf8.ValidString(c.Body) {
		return fail("bad_request", "provide the exact diff, a changed path and line, and a comment up to 4 KiB")
	}
	i, exists := f.issue(repo, n)
	if !exists || i.Pull == nil {
		return fail("not_found", "no such pull request")
	}
	current := func() bool {
		base, baseErr := resolve(ctx, dir, "refs/heads/"+i.Pull.Base)
		headDir, headDirErr := f.repoDir(i.Pull.HeadRepo)
		if baseErr != nil || headDirErr != nil || base != c.BaseSHA {
			return false
		}
		head, headErr := resolve(ctx, headDir, "refs/heads/"+i.Pull.Head)
		return headErr == nil && head == c.HeadSHA
	}
	if !i.Open || i.Pull.Merged || i.Pull.HeadSHA != c.HeadSHA || !current() {
		return fail("conflict", "the pull request changed; reload the diff")
	}
	mb, err := mergeBase(ctx, dir, c.BaseSHA, c.HeadSHA)
	if err != nil {
		return fail("conflict", "the comparison has no merge base")
	}
	sideCommit := c.HeadSHA
	if c.Side == "old" {
		sideCommit = mb
	}
	entry, e := runGit(ctx, dir, 8<<10, nil, "--literal-pathspecs", "ls-tree", "-z", sideCommit, "--", c.Path)
	meta, name, ok := strings.Cut(strings.TrimSuffix(string(entry.out), "\x00"), "\t")
	if e != nil || entry.truncated || !ok || name != c.Path || !(strings.HasPrefix(meta, "100644 blob ") || strings.HasPrefix(meta, "100755 blob ")) {
		return fail("bad_request", "this is not a regular file on the selected side")
	}
	patch, err := runGit(ctx, dir, 1<<20, nil, "--literal-pathspecs", "diff", "--no-color", "--no-renames", "--no-ext-diff", "--no-textconv", "--unified=0", "--end-of-options", mb, c.HeadSHA, "--", c.Path)
	if err != nil || patch.truncated || !changedLine(string(patch.out), c.Side, c.Line) {
		return fail("bad_request", "this is not an added or removed line in the selected file")
	}
	if len(i.Pull.LineComments) >= 1000 {
		return fail("too_large", "the pull request line comment limit was reached")
	}
	if dry {
		return nil
	}
	if !current() {
		return fail("conflict", "the pull request changed; reload the diff")
	}
	c.Replies = nil
	c.Author = p.name()
	c.Created = f.now().UTC()
	err = f.update(func(st *state) error {
		x := findIssue(st, repo, n)
		if st.role(p, repo) < RoleRead {
			return notFound
		}
		if x == nil || x.Pull == nil || !x.Open || x.Pull.Merged || x.Pull.HeadSHA != c.HeadSHA {
			return fail("conflict", "the pull request changed; reload the diff")
		}
		if len(x.Pull.LineComments) >= 1000 {
			return fail("too_large", "the pull request line comment limit was reached")
		}
		x.Pull.LineComments = append(x.Pull.LineComments, c)
		x.Updated = c.Created
		return nil
	})
	if err == nil {
		f.audit(p, "pull.line-comment", repo, fmt.Sprintf("#%d at %.10s", n, c.HeadSHA))
	}
	return err
}

// A reply inherits its thread's immutable diff; it does not inherit merge
// authority or create a new anchor on the current head. IDs are 1-based
// positions in the append-only root comment list, scoped to this pull request.
type LineReply struct {
	Body    string    `json:"body"`
	Author  string    `json:"author"`
	Created time.Time `json:"created"`
}

func (f *Forge) replyLineComment(p principal, repo string, n, thread int, body string, dry bool) error {
	if _, _, err := f.need(p, repo, RoleRead); err != nil {
		return err
	}
	if err := p.contribute(repo); err != nil {
		return err
	}
	if p.Agent {
		return fail("forbidden", "an owner or signed-in reader must write the reply")
	}
	if thread < 1 || len(body) > 4096 || strings.TrimSpace(body) == "" || !utf8.ValidString(body) {
		return fail("bad_request", "provide a line thread and a reply up to 4 KiB")
	}
	validate := func(i *Issue) error {
		if i == nil || i.Pull == nil || thread > len(i.Pull.LineComments) {
			return fail("not_found", "no such line thread")
		}
		if !i.Open || i.Pull.Merged {
			return fail("conflict", "the pull request is closed")
		}
		if len(i.Pull.LineComments[thread-1].Replies) >= 32 {
			return fail("too_large", "the line thread reply limit was reached")
		}
		count := 0
		for _, c := range i.Pull.LineComments {
			count += len(c.Replies)
		}
		if count >= 1000 {
			return fail("too_large", "the pull request reply limit was reached")
		}
		return nil
	}
	if dry {
		i, _ := f.issue(repo, n)
		return validate(&i)
	}
	err := f.update(func(st *state) error {
		if st.role(p, repo) < RoleRead {
			return notFound
		}
		i := findIssue(st, repo, n)
		if err := validate(i); err != nil {
			return err
		}
		c := &i.Pull.LineComments[thread-1]
		now := f.now().UTC()
		c.Replies = append(c.Replies, LineReply{Body: body, Author: p.name(), Created: now})
		i.Updated = now
		return nil
	})
	if err == nil {
		f.audit(p, "pull.line-reply", repo, fmt.Sprintf("#%d thread %d", n, thread))
	}
	return err
}
