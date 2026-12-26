package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Every Git command ritbox runs goes through runGit: a fixed program, an explicit repository
// directory, arguments that were validated first, the user's and system Git config ignored,
// hooks off unless a write sets them, a time limit and an output limit.

var errTooLarge = errors.New("output too large")

type gitResult struct {
	out       []byte
	truncated bool
}

func runGit(ctx context.Context, dir string, limit int, env []string, args ...string) (gitResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=" + os.DevNull, "-c", "core.quotePath=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(gitEnv(), env...)
	var out boundedBuffer
	out.limit = limit
	var stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &limitWriter{w: &stderr, n: 4 << 10}
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return gitResult{out: out.b.Bytes(), truncated: out.over}, &gitError{code: ee.ExitCode(), msg: strings.TrimSpace(stderr.String())}
		}
		return gitResult{}, err
	}
	return gitResult{out: out.b.Bytes(), truncated: out.over}, nil
}

type gitError struct {
	code int
	msg  string
}

func (e *gitError) Error() string { return fmt.Sprintf("git exited %d: %s", e.code, e.msg) }

// boundedBuffer keeps up to limit bytes and then discards the rest, remembering that it did.
type boundedBuffer struct {
	b     bytes.Buffer
	limit int
	over  bool
}

func (w *boundedBuffer) Write(p []byte) (int, error) {
	if room := w.limit - w.b.Len(); room > 0 {
		if len(p) > room {
			w.b.Write(p[:room])
			w.over = true
		} else {
			w.b.Write(p)
		}
	} else if len(p) > 0 {
		w.over = true
	}
	return len(p), nil
}

func gitLines(ctx context.Context, dir string, args ...string) ([]string, error) {
	r, err := runGit(ctx, dir, 8<<20, nil, args...)
	if err != nil {
		return nil, err
	}
	if r.truncated {
		return nil, fmt.Errorf("Git listing exceeds size limit")
	}
	s := strings.TrimRight(string(r.out), "\n")
	if s == "" {
		return nil, nil
	}
	return strings.Split(s, "\n"), nil
}

var (
	hexID    = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	shortHex = regexp.MustCompile(`^[0-9a-f]{7,64}$`)
	refChars = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/+-]{0,199}$`)
)

// validRev accepts branch and tag names and hex object IDs; nothing that git could read as an
// option, a range or a revision expression.
func validRev(rev string) bool {
	if shortHex.MatchString(rev) {
		return true
	}
	return refChars.MatchString(rev) && !strings.Contains(rev, "..") && !strings.Contains(rev, "//") &&
		!strings.HasSuffix(rev, "/") && !strings.HasSuffix(rev, ".lock") && !strings.HasSuffix(rev, ".")
}

// validBranch is a branch name ritbox will create or name in a rule.
func validBranch(b string) bool {
	return validRev(b) && !shortHex.MatchString(b) && !strings.HasPrefix(b, "refs/")
}

// cleanPath accepts a path inside a tree: no leading slash, no "." or ".." segments.
func cleanPath(p string) (string, bool) {
	if p == "" || p == "/" {
		return "", true
	}
	p = strings.Trim(p, "/")
	if strings.ContainsAny(p, "\x00\n\r") || len(p) > 4096 {
		return "", false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", false
		}
	}
	return path.Clean(p), true
}

// resolve returns the commit a revision names, or errNotFound.
func resolve(ctx context.Context, dir, rev string) (string, error) {
	if !validRev(rev) {
		return "", errNotFound
	}
	r, err := runGit(ctx, dir, 256, nil, "rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}")
	if err != nil {
		return "", errNotFound
	}
	id := strings.TrimSpace(string(r.out))
	if !hexID.MatchString(id) {
		return "", errNotFound
	}
	return id, nil
}

type ref struct {
	Name    string // short name
	Full    string
	Commit  string
	Time    time.Time
	Subject string
}

// refs lists branches or tags ("heads" or "tags"), newest first.
func refs(ctx context.Context, dir, kind string) ([]ref, error) {
	lines, err := gitLines(ctx, dir, "for-each-ref", "--sort=-creatordate",
		"--format=%(refname)%00%(objectname)%00%(*objectname)%00%(creatordate:unix)%00%(contents:subject)", "refs/"+kind+"/")
	if err != nil {
		return nil, err
	}
	var out []ref
	for _, l := range lines {
		f := strings.Split(l, "\x00")
		if len(f) != 5 {
			continue
		}
		r := ref{Full: f[0], Name: strings.TrimPrefix(f[0], "refs/"+kind+"/"), Commit: f[1], Subject: f[4]}
		if f[2] != "" {
			r.Commit = f[2]
		}
		if n, err := strconv.ParseInt(f[3], 10, 64); err == nil {
			r.Time = time.Unix(n, 0).UTC()
		}
		out = append(out, r)
	}
	return out, nil
}

// allRefs is every ref and its object, for comparisons and activity.
func allRefs(ctx context.Context, dir string) (map[string]string, error) {
	lines, err := gitLines(ctx, dir, "for-each-ref", "--format=%(refname) %(objectname)")
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	for _, l := range lines {
		if name, id, ok := strings.Cut(l, " "); ok {
			m[name] = id
		}
	}
	return m, nil
}

// headBranch is the branch HEAD points to, if that branch exists, else the first branch.
func headBranch(ctx context.Context, dir string) string {
	if r, err := runGit(ctx, dir, 512, nil, "symbolic-ref", "--short", "HEAD"); err == nil {
		b := strings.TrimSpace(string(r.out))
		if _, err := resolve(ctx, dir, b); err == nil {
			return b
		}
	}
	if bs, _ := refs(ctx, dir, "heads"); len(bs) > 0 {
		return bs[0].Name
	}
	return ""
}

type commit struct {
	ID, Short, Author, Email, Subject, Body string
	Parents                                 []string
	Time                                    time.Time
}

const commitFormat = "%H%x00%P%x00%an%x00%ae%x00%at%x00%s%x00%b%x1e"

func parseCommits(b []byte) []commit {
	var out []commit
	for _, rec := range strings.Split(string(b), "\x1e") {
		rec = strings.TrimLeft(rec, "\n")
		f := strings.SplitN(rec, "\x00", 7)
		if len(f) != 7 {
			continue
		}
		c := commit{ID: f[0], Author: f[2], Email: f[3], Subject: f[5], Body: strings.TrimSpace(f[6])}
		if len(c.ID) >= 10 {
			c.Short = c.ID[:10]
		}
		if f[1] != "" {
			c.Parents = strings.Fields(f[1])
		}
		if n, err := strconv.ParseInt(f[4], 10, 64); err == nil {
			c.Time = time.Unix(n, 0).UTC()
		}
		out = append(out, c)
	}
	return out
}

// history lists up to n commits reachable from id (and not from not, if given), newest first.
func history(ctx context.Context, dir, id, not, file string, skip, n int) ([]commit, error) {
	args := []string{"--literal-pathspecs", "log", "--no-color", "--format=" + commitFormat, "-n", strconv.Itoa(n), "--skip", strconv.Itoa(skip), "--end-of-options", id}
	if not != "" {
		args = append(args, "^"+not)
	}
	args = append(args, "--")
	if file != "" {
		args = append(args, file)
	}
	r, err := runGit(ctx, dir, 4<<20, nil, args...)
	if err != nil {
		return nil, err
	}
	return parseCommits(r.out), nil
}

func showCommit(ctx context.Context, dir, id string) (commit, error) {
	r, err := runGit(ctx, dir, 1<<20, nil, "show", "-s", "--no-color", "--format="+commitFormat, "--end-of-options", id)
	if err != nil {
		return commit{}, err
	}
	cs := parseCommits(r.out)
	if len(cs) != 1 {
		return commit{}, errNotFound
	}
	return cs[0], nil
}

type entry struct {
	Mode, Type, ID, Name, Path string
	Size                       int64
}

// tree lists a directory of a commit. It returns errNotFound if p is not a directory.
func tree(ctx context.Context, dir, id, p string) ([]entry, error) {
	spec := id + "^{tree}"
	if p != "" {
		spec = id + ":" + p
	}
	if t, err := objType(ctx, dir, spec); err != nil || t != "tree" {
		return nil, errNotFound
	}
	r, err := runGit(ctx, dir, 8<<20, nil, "ls-tree", "-z", "-l", "--end-of-options", spec)
	if err != nil {
		return nil, err
	}
	var out []entry
	for _, rec := range strings.Split(string(r.out), "\x00") {
		meta, name, ok := strings.Cut(rec, "\t")
		if !ok {
			continue
		}
		f := strings.Fields(meta)
		if len(f) != 4 {
			continue
		}
		e := entry{Mode: f[0], Type: f[1], ID: f[2], Name: name, Path: path.Join(p, name)}
		e.Size, _ = strconv.ParseInt(f[3], 10, 64)
		out = append(out, e)
	}
	// Directories first, like most forges.
	sortEntries(out)
	return out, nil
}

func sortEntries(es []entry) {
	for i := 1; i < len(es); i++ {
		for j := i; j > 0 && less(es[j], es[j-1]); j-- {
			es[j], es[j-1] = es[j-1], es[j]
		}
	}
}

func less(a, b entry) bool {
	if (a.Type == "tree") != (b.Type == "tree") {
		return a.Type == "tree"
	}
	return a.Name < b.Name
}

func objType(ctx context.Context, dir, spec string) (string, error) {
	r, err := runGit(ctx, dir, 64, nil, "cat-file", "-t", "--end-of-options", spec)
	if err != nil {
		return "", errNotFound
	}
	return strings.TrimSpace(string(r.out)), nil
}

// blob reads a file of a commit, at most limit bytes.
func blob(ctx context.Context, dir, id, p string, limit int) ([]byte, bool, error) {
	if p == "" {
		return nil, false, errNotFound
	}
	spec := id + ":" + p
	if t, err := objType(ctx, dir, spec); err != nil || t != "blob" {
		return nil, false, errNotFound
	}
	r, err := runGit(ctx, dir, limit, nil, "cat-file", "blob", "--end-of-options", spec)
	if err != nil {
		return nil, false, err
	}
	return r.out, r.truncated, nil
}

// diff is the patch between two commits (from "" means the first parent, or an empty tree for
// a root commit). Large diffs are cut at limit and say so.
func diff(ctx context.Context, dir, from, to string, limit int) (string, bool, error) {
	var args []string
	if from == "" {
		args = []string{"diff-tree", "-p", "-M", "--root", "--no-color", "--no-ext-diff", "--no-textconv", "--first-parent", "--end-of-options", to}
	} else {
		args = []string{"diff", "-M", "--no-color", "--no-ext-diff", "--no-textconv", "--end-of-options", from, to, "--"}
	}
	r, err := runGit(ctx, dir, limit, nil, args...)
	if err != nil {
		return "", false, err
	}
	s := string(r.out)
	if from == "" {
		// diff-tree prints the commit ID first.
		if _, rest, ok := strings.Cut(s, "\n"); ok && hexID.MatchString(strings.TrimSpace(strings.SplitN(s, "\n", 2)[0])) {
			s = rest
		}
	}
	return s, r.truncated, nil
}

func mergeBase(ctx context.Context, dir, a, b string) (string, error) {
	r, err := runGit(ctx, dir, 256, nil, "merge-base", "--end-of-options", a, b)
	if err != nil {
		return "", errNotFound
	}
	return strings.TrimSpace(string(r.out)), nil
}

func isAncestor(ctx context.Context, dir, a, b string) bool {
	_, err := runGit(ctx, dir, 64, nil, "merge-base", "--is-ancestor", "--end-of-options", a, b)
	return err == nil
}

// mergeTree computes the merged tree of two commits without a work tree. conflicts lists the
// conflicted paths when the merge is not clean.
func mergeTree(ctx context.Context, dir, base, head string) (treeID string, conflicts []string, err error) {
	r, err := runGit(ctx, dir, 1<<20, nil, "merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", "--end-of-options", base, head)
	var ge *gitError
	if err != nil && !(errors.As(err, &ge) && ge.code == 1) {
		return "", nil, err
	}
	parts := strings.Split(strings.TrimRight(string(r.out), "\x00"), "\x00")
	if len(parts) == 0 || !hexID.MatchString(parts[0]) {
		return "", nil, fmt.Errorf("merge-tree: unexpected output")
	}
	if err != nil {
		return "", parts[1:], nil
	}
	return parts[0], nil, nil
}

// commitTree writes a commit object for a merge.
func commitTree(ctx context.Context, dir, treeID string, parents []string, msg, name, email string) (string, error) {
	args := []string{"commit-tree", "-m", msg}
	for _, p := range parents {
		args = append(args, "-p", p)
	}
	args = append(args, "--end-of-options", treeID)
	env := []string{"GIT_AUTHOR_NAME=" + name, "GIT_AUTHOR_EMAIL=" + email, "GIT_COMMITTER_NAME=" + name, "GIT_COMMITTER_EMAIL=" + email}
	r, err := runGit(ctx, dir, 256, env, args...)
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(r.out))
	if !hexID.MatchString(id) {
		return "", fmt.Errorf("commit-tree: unexpected output")
	}
	return id, nil
}

// updateRef moves ref from old to new atomically; it fails if ref is no longer at old.
func updateRef(ctx context.Context, dir, refname, newID, oldID, msg string) error {
	_, err := runGit(ctx, dir, 256, nil, "update-ref", "-m", msg, "--end-of-options", refname, newID, oldID)
	return err
}

// archive streams a tar.gz or zip of a commit.
func archive(ctx context.Context, dir, id, prefix, format string, w io.Writer) error {
	cmd := exec.CommandContext(ctx, "git", "-c", "core.hooksPath="+os.DevNull, "archive", "--format="+format, "--prefix="+prefix+"/", "--end-of-options", id)
	cmd.Dir = dir
	cmd.Env = gitEnv()
	cmd.Stdout = w
	cmd.WaitDelay = 5 * time.Second
	return cmd.Run()
}

func onBranchOrTag(ctx context.Context, dir, id string) bool {
	refs, err := runGit(ctx, dir, 256, nil, "for-each-ref", "--count=1", "--format=%(objectname)", "--contains="+id, "refs/heads/", "refs/tags/")
	return err == nil && !refs.truncated && len(refs.out) > 0
}
