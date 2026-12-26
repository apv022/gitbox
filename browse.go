package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// A successful rev-parse alone also resolves dangling objects and internal
// refs. Bind browser reads to history a reader is allowed to navigate.
func (q *rq) browseCommit(ctx context.Context, dir, repo, rev string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	id, err := resolve(ctx, dir, rev)
	if err != nil {
		return "", errNotFound
	}
	refs, err := runGit(ctx, dir, 256, nil, "for-each-ref", "--count=1", "--format=%(objectname)", "--contains="+id, "refs/heads/", "refs/tags/")
	if err != nil || refs.truncated {
		return "", errNotFound
	}
	if len(refs.out) > 0 {
		return id, nil
	}
	// A copied fork commit may appear only in a pull request. A ref alone
	// does not authorize viewing a private fork or a stale review.
	if q.p.anonymous() || !shortHex.MatchString(rev) {
		return "", errNotFound
	}
	pulls, err := runGit(ctx, dir, 8192, nil, "for-each-ref", "--count=32", "--format=%(refname) %(objectname)", "--contains="+id, "refs/pull/")
	if err != nil || pulls.truncated {
		return "", errNotFound
	}
	for line := range strings.Lines(string(pulls.out)) {
		name, head, _ := strings.Cut(strings.TrimSpace(line), " ")
		n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(name, "refs/pull/"), "/head"))
		if err != nil || n <= 0 || name != pullRef(n) {
			continue
		}
		var source string
		q.f.view(func(st *state) {
			if i := findIssue(st, repo, n); i != nil && i.Pull != nil && i.Pull.HeadSHA == head {
				source = i.Pull.HeadRepo
			}
		})
		if source != "" {
			if _, _, err := q.f.need(q.p, source, RoleRead); err == nil {
				return id, nil
			}
		}
	}
	return "", errNotFound
}

const (
	finderLimit = 100
	blameBytes  = 512 << 10
	blamePage   = 200
)

// Recursive trees and blame may walk substantial history. Limit both
// concurrent walks and the duration of each, including revision resolution.
var fileWalks = make(chan struct{}, 4)

func (q *rq) inspectFiles(dir string, rv *repoView, kind, refName string, data map[string]any) {
	if q.r.Method != http.MethodGet && q.r.Method != http.MethodHead {
		q.w.Header().Set("Allow", "GET, HEAD")
		http.Error(q.w, "Use GET or HEAD", http.StatusMethodNotAllowed)
		return
	}
	values, err := url.ParseQuery(q.r.URL.RawQuery)
	if err != nil || len(values["ref"]) > 1 || len(values["path"]) > 1 || len(values["q"]) > 1 || len(values["start"]) > 1 {
		q.fail(fail("bad_request", "Invalid search parameters."))
		return
	}
	select {
	case fileWalks <- struct{}{}:
		defer func() { <-fileWalks }()
	default:
		q.w.Header().Set("Retry-After", "3")
		q.render(503, "error", map[string]any{"Title": "Busy", "Message": "Too many file requests. Please try again in a few seconds."})
		return
	}
	ctx, cancel := context.WithTimeout(q.ctx(), 10*time.Second)
	defer cancel()
	if kind == "find" && refName == "" {
		data["Title"] = "Find file"
		q.render(200, kind, data)
		return
	}
	id, err := q.browseCommit(ctx, dir, rv.Name, refName)
	if err != nil {
		q.fail(notFound)
		return
	}
	data["Ref"], data["Commit"] = id, id
	if kind == "find" {
		err = findFiles(ctx, dir, id, values.Get("q"), data)
	} else {
		err = blameFile(ctx, dir, id, values.Get("path"), values.Get("start"), data)
	}
	if err != nil {
		q.fail(err)
		return
	}
	if q.f.role(q.p, rv.Name) < RoleRead {
		q.fail(notFound)
		return
	}
	q.render(200, kind, data)
}

func findFiles(ctx context.Context, dir, id, query string, data map[string]any) error {
	if !utf8.ValidString(query) || len(query) > 256 || strings.ContainsAny(query, "\x00\r\n") {
		return fail("bad_request", "Search with up to 256 bytes of text.")
	}
	// Match the literal query in memory, never as a pathspec or regular expression.
	r, err := runGit(ctx, dir, 4<<20, nil, "ls-tree", "-r", "-z", "--full-tree", id)
	if err != nil {
		return fail("conflict", "Could not read the file list. Try browsing folders.")
	}
	var paths []string
	needle := strings.ToLower(query)
	for len(r.out) > 0 {
		record, rest, ok := bytes.Cut(r.out, []byte{0})
		if !ok {
			break
		}
		r.out = rest
		meta, name, ok := bytes.Cut(record, []byte{'\t'})
		if !ok || !bytes.Contains(meta, []byte(" blob ")) || len(name) > 4096 || !utf8.Valid(name) {
			continue
		}
		file := string(name)
		if cp, ok := cleanPath(file); !ok || cp != file || !strings.Contains(strings.ToLower(file), needle) {
			continue
		}
		if len(paths) == finderLimit {
			data["More"] = true
			break
		}
		paths = append(paths, file)
	}
	data["Paths"], data["Partial"], data["Query"], data["Title"] = paths, r.truncated, query, "Find file"
	return nil
}

type blameRow struct {
	Number               int
	Commit, Author, Text string
	Date                 time.Time
	First                bool
}

func blameFile(ctx context.Context, dir, id, file, start string, data map[string]any) error {
	cp, ok := cleanPath(file)
	if !ok || file == "" || cp != file || !utf8.ValidString(file) || strings.ContainsRune(file, '\\') {
		return fail("bad_request", "Invalid file path.")
	}
	first := 1
	if start != "" {
		n, err := strconv.Atoi(start)
		if err != nil || n < 1 || n > blameBytes {
			return fail("bad_request", "Invalid line number.")
		}
		first = n
	}
	// Verify an exact regular file and its declared size before decompressing.
	rec, err := runGit(ctx, dir, 8192, nil, "--literal-pathspecs", "ls-tree", "-z", "-l", id, "--", file)
	meta, name, _ := strings.Cut(string(rec.out), "\t")
	fields := strings.Fields(meta)
	if err != nil || rec.truncated || name != file+"\x00" || len(fields) != 4 || (fields[0] != "100644" && fields[0] != "100755") || fields[1] != "blob" {
		return notFound
	}
	size, err := strconv.Atoi(fields[3])
	if err != nil || size < 0 || size > blameBytes {
		return fail("too_large", "Blame is available for text files up to 512 KiB.")
	}
	b, cut, err := blob(ctx, dir, id, file, blameBytes)
	if err != nil || cut || len(b) != size {
		return notFound
	}
	if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return fail("bad_request", "Blame is available for text files only.")
	}
	data["Title"], data["Path"] = "Blame · "+file, file
	if len(b) == 0 {
		return nil
	}
	total := bytes.Count(b, []byte{'\n'})
	if b[len(b)-1] != '\n' {
		total++
	}
	if first > total {
		return notFound
	}
	last := min(first+blamePage-1, total)
	r, err := runGit(ctx, dir, 2<<20, nil, "--literal-pathspecs", "blame", "--no-textconv", "--line-porcelain", "-L", fmt.Sprintf("%d,%d", first, last), id, "--", file)
	if err != nil || r.truncated {
		return fail("conflict", "Could not load blame. Try the file history instead.")
	}
	rows := parseBlame(r.out, first)
	if len(rows) != last-first+1 {
		return fail("conflict", "Incomplete blame result. Try the file history instead.")
	}
	data["Rows"], data["First"], data["Last"], data["Total"] = rows, first, last, total
	if first > 1 {
		data["Prev"] = max(1, first-blamePage)
	}
	if last < total {
		data["Next"] = last + 1
	}
	return nil
}

// --line-porcelain repeats attribution on each line. Content begins with
// a tab, even for an empty line. Omit raw mail addresses and metadata.
func parseBlame(out []byte, first int) []blameRow {
	var rows []blameRow
	var row blameRow
	for record := range strings.Lines(string(out)) {
		line := strings.TrimSuffix(record, "\n")
		field, value, _ := strings.Cut(line, " ")
		switch {
		case row.Commit == "":
			parts := strings.Fields(line)
			if len(parts) < 3 || !hexID.MatchString(parts[0]) || parts[2] != strconv.Itoa(first+len(rows)) {
				return nil
			}
			row = blameRow{Number: first + len(rows), Commit: parts[0], First: len(rows) == 0 || rows[len(rows)-1].Commit != parts[0]}
		case field == "author":
			row.Author = value
		case field == "author-time":
			if n, err := strconv.ParseInt(value, 10, 64); err == nil {
				row.Date = time.Unix(n, 0).UTC()
			}
		case strings.HasPrefix(line, "\t"):
			row.Text = line[1:]
			rows = append(rows, row)
			row = blameRow{}
		}
	}
	return rows
}

// A pull request can refer to a private fork. Its title, comments, refs and
// diff are visible only if both the base and the source are readable.
func (f *Forge) visibleIssue(p principal, repo string, n int) (Issue, bool) {
	if _, _, err := f.need(p, repo, RoleRead); err != nil {
		return Issue{}, false
	}
	i, ok := f.issue(repo, n)
	if ok && i.Pull != nil && i.Pull.HeadRepo != repo {
		if _, _, err := f.need(p, i.Pull.HeadRepo, RoleRead); err != nil {
			return Issue{}, false
		}
	}
	return i, ok
}

func (f *Forge) visibleIssues(p principal, repo string, pulls bool, open *bool, q string) []Issue {
	if _, _, err := f.need(p, repo, RoleRead); err != nil {
		return nil
	}
	items := f.issues(repo, pulls, open, q)
	if !pulls {
		return items
	}
	allowed := map[string]bool{repo: true}
	var visible []Issue
	for _, i := range items {
		src := i.Pull.HeadRepo
		if _, known := allowed[src]; !known {
			_, _, err := f.need(p, src, RoleRead)
			allowed[src] = err == nil
		}
		if allowed[src] {
			visible = append(visible, i)
		}
	}
	return visible
}
