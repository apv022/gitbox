package main

import (
	"context"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func browseSite(t *testing.T, public bool) (*site, cred, string) {
	t.Helper()
	s := newSite(t, nil)
	own := ownerCred(t, s.f)
	if err := s.f.createRepo(context.Background(), owner(), "demo", "", public, false); err != nil {
		t.Fatal(err)
	}
	return s, own, s.clone(own, "demo")
}

func browseCheck(t *testing.T, b *browser, path string, status int, parts ...string) string {
	t.Helper()
	code, body := b.get(path)
	if code != status {
		t.Fatalf("GET %s: want %d, got %d", path, status, code)
	}
	for _, part := range parts {
		if !strings.Contains(body, part) {
			t.Fatalf("GET %s: missing %q", path, part)
		}
	}
	return body
}

func TestBrowseFinderAndBlame(t *testing.T) {
	s, own, w := browseSite(t, true)
	b := s.browser()
	browseCheck(t, b, "/demo/find", 200, "No branch to search")
	if err := os.Mkdir(filepath.Join(w, "src"), 0700); err != nil {
		t.Fatal(err)
	}
	path := "src/<img> & One.Go"
	a := commitFile(t, s, w, path, "first\n", "initial")
	z := commitFile(t, s, w, path, "first\n<script>test()</script>\n\n\ttail", "next")
	s.must(own, w, "push", "origin", "main")
	page := browseCheck(t, b, "/demo/find?q=ONE.go", 200, "src/&lt;img&gt; &amp; One.Go", "/demo/blob?ref="+z, "/demo/commits?ref="+z)
	if strings.Contains(page, "<img>") {
		t.Fatal("unescaped file path")
	}
	page = browseCheck(t, b, "/demo/find?q=%22%3E%3Cscript%3E", 200, "No matching files")
	if strings.Contains(page, "\"><script>") {
		t.Fatal("unescaped query")
	}
	urlPath := "/demo/blame?path=" + url.QueryEscape(path)
	page = browseCheck(t, b, urlPath, 200, "/demo/commit/"+a, "/demo/commit/"+z, "Tester", "&lt;script&gt;test()&lt;/script&gt;", `id="L4"`, "\ttail")
	if strings.Contains(page, "<script>test") || strings.Contains(page, "tester@example.invalid") {
		t.Fatal("unescaped source or exposed author email")
	}
	browseCheck(t, b, urlPath+"&ref="+a, 200, "Lines 1–1 of 1")
}

func TestBrowseBounds(t *testing.T) {
	s, own, w := browseSite(t, true)
	b := s.browser()
	files := map[string]string{"--option": "literal", "a*": "exact", "abc": "other", "empty": "", "binary": "nul\x00", "large": strings.Repeat("x", blameBytes+1)}
	files["many"] = strings.Repeat("\n", 10001)
	for i := 0; i <= finderLimit; i++ {
		files[fmt.Sprintf("result%03d", i)] = "entry"
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(w, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("abc", filepath.Join(w, "link")); err != nil {
		t.Fatal(err)
	}
	s.must(cred{}, w, "add", ".")
	commitFile(t, s, w, "lines", strings.Repeat("a\n", blamePage)+"last", "files")
	id := commitFile(t, s, w, "abc", "another file", "unrelated update")
	s.must(own, w, "push", "origin", "main")
	preview := browseCheck(t, b, "/demo/blob?path=many", 200, ">10000</th>")
	if strings.Contains(preview, ">10001</th>") {
		t.Fatal("too many rows in file preview")
	}
	log := browseCheck(t, b, "/demo/commits?path=a*", 200, "files")
	if strings.Contains(log, "unrelated update") {
		t.Fatal("history treated file name as a wildcard")
	}
	browseCheck(t, b, "/demo/blame?path=empty", 200, "This file is empty")
	browseCheck(t, b, "/demo/blame?path=--option", 200, "literal")
	browseCheck(t, b, "/demo/blame?path=a*", 200, "<pre>exact</pre>")
	browseCheck(t, b, "/demo/blame?path=lines", 200, "Lines 1–200 of 201", "Next lines", "ref="+id+"&amp;path=lines&amp;start=201")
	browseCheck(t, b, "/demo/blame?path=lines&start=201", 200, "Previous lines", "<pre>last</pre>")
	page := browseCheck(t, b, "/demo/find?q=result", 200, "First 100 matches")
	if strings.Contains(page, "result100") {
		t.Fatal("too many results")
	}
	for path, status := range map[string]int{
		"blame?path=binary": 400, "blame?path=large": 413, "blame?path=link": 404, "blame?path=missing": 404,
		"blame?path=../abc": 400, "blame?path=/abc": 400, "blame?path=abc%00": 400, "blame?path=abc&path=abc": 400,
		"blame?path=lines&start=-1": 400, "blame?path=lines&start=202": 404, "blame?path=lines&start=999999999999999999999": 400,
		"find?q=" + strings.Repeat("x", 257): 400, "find?q=%FF": 400, "find?ref=--help": 404, "find?ref=main&ref=main": 400,
	} {
		browseCheck(t, b, "/demo/"+path, status)
	}
	resp, err := b.hc.Post(s.url+"/demo/find", "text/plain", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 405 {
		t.Fatalf("POST returned %d", resp.StatusCode)
	}
}

func TestBrowsePrivate(t *testing.T) {
	s, own, w := browseSite(t, false)
	commitFile(t, s, w, "private-file", "private-line", "initial")
	s.must(own, w, "push", "origin", "main")
	reader := invitee(t, s.f, "demo", RoleRead, "reader")
	b := s.browser()
	check := func(status int) {
		for _, path := range []string{"/demo/find", "/demo/blame?path=private-file"} {
			page := browseCheck(t, b, path, status)
			if status != 200 && (strings.Contains(page, "private-line") || strings.Contains(page, ">private-file<")) {
				t.Fatal("leaked private content")
			}
		}
	}
	check(401)
	b.login(reader)
	check(200)
	p, ok := s.f.checkToken(reader.user, reader.token)
	if !ok {
		t.Fatal("missing reader token")
	}
	if err := s.f.revokeToken(owner(), p.Token, false); err != nil {
		t.Fatal(err)
	}
	check(401)
}

// A pull request brings the private fork's objects into the public repository.
// Its pinned review is available to readers of both repositories. The copied
// objects alone never grant permission to browse or download a snapshot.
func TestBrowseInternalAndExpiredRefs(t *testing.T) {
	ctx := context.Background()
	s, own, w := browseSite(t, true)
	f := s.f
	commitFile(t, s, w, "base", "public", "initial")
	s.must(own, w, "push", "origin", "main")
	if err := f.fork(ctx, owner(), "demo", "fork", false); err != nil {
		t.Fatal(err)
	}
	fork := s.clone(own, "fork")
	hidden := commitFile(t, s, fork, "unlisted", "fork-only line", "private work")
	s.must(own, fork, "push", "origin", "HEAD:refs/heads/topic")
	n, err := f.createPull(ctx, owner(), "demo", "main", "fork", "topic", "A change", "", false)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := f.repoDir("demo")
	if err != nil {
		t.Fatal(err)
	}
	admin, reader, anon := s.browser(), s.browser(), s.browser()
	admin.login(own)
	reader.login(invitee(t, f, "demo", RoleRead, "reader"))
	deny := func(b *browser) {
		for _, route := range []string{"find?ref=", "blame?path=unlisted&ref=", "tree?ref=", "blob?path=unlisted&ref=", "commits?ref=", "commit/", "compare?base=main&head=", "archive?ref="} {
			page := browseCheck(t, b, "/demo/"+route+hidden, 404)
			if strings.Contains(page, "fork-only line") || strings.Contains(page, "private work") {
				t.Fatal("exposed hidden content")
			}
		}
	}
	path := fmt.Sprintf("/demo/pulls/%d", n)
	for _, b := range []*browser{anon, reader} {
		browseCheck(t, b, path, 404)
		list := browseCheck(t, b, "/demo/pulls", 200)
		if strings.Contains(list, "A change") {
			t.Fatal("private pull listed")
		}
	}
	if code, _, _ := reader.post("/demo/pulls/new", path+"/comment", url.Values{"body": {"hidden"}}); code != 404 {
		t.Fatalf("hidden comment status: %d", code)
	}
	browseCheck(t, admin, path, 200, "fork:topic", "fork-only line")
	browsePublic(t, f, path, 404)
	if strings.Contains(browsePublic(t, f, "/demo/pulls", 200), "A change") {
		t.Fatal("private pull listed on public origin")
	}
	deny(anon)
	deny(reader)
	browseCheck(t, admin, "/demo/blame?path=unlisted&ref="+hidden, 200, "fork-only line")
	browseCheck(t, admin, "/demo/commit/"+hidden, 200, "private work")
	// An untracked internal ref and then no ref at all.
	s.must(cred{}, dir, "update-ref", pullRef(n+1), hidden)
	s.must(cred{}, dir, "update-ref", "-d", pullRef(n))
	deny(admin)
	s.must(cred{}, dir, "update-ref", "-d", pullRef(n+1))
	deny(admin)
	// A tag publishes this snapshot. Removing it must end access again.
	s.must(cred{}, dir, "update-ref", "refs/tags/published", hidden)
	browseCheck(t, anon, "/demo/blame?path=unlisted&ref=published", 200, "fork-only line")
	s.must(cred{}, dir, "update-ref", "-d", "refs/tags/published")
	deny(anon)
}

func browsePublic(t *testing.T, f *Forge, path string, status int) string {
	t.Helper()
	const origin = "https://public.example.org"
	r := httptest.NewRequest("GET", origin+path, nil)
	r.RemoteAddr = "127.0.0.1:1234"
	w := httptest.NewRecorder()
	f.publicReadOnlyHandler(origin).ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("GET %s%s: want %d, got %d", origin, path, status, w.Code)
	}
	return w.Body.String()
}

func TestBrowsePublicReviewSnapshot(t *testing.T) {
	s, own, w := browseSite(t, true)
	commitFile(t, s, w, "base", "main", "base")
	s.must(own, w, "push", "origin", "main")
	a := commitFile(t, s, w, "extra", "original diff", "first change")
	s.must(own, w, "push", "origin", "HEAD:refs/heads/topic")
	n, err := s.f.createPull(context.Background(), owner(), "demo", "main", "demo", "topic", "Public review", "", false)
	if err != nil {
		t.Fatal(err)
	}
	z := commitFile(t, s, w, "extra", "updated diff", "second change")
	s.must(own, w, "push", "origin", "HEAD:refs/heads/topic")
	path := fmt.Sprintf("/demo/pulls/%d", n)
	for _, page := range []string{browsePublic(t, s.f, path, 200), browseCheck(t, s.browser(), path, 200)} {
		if !strings.Contains(page, "original diff") || strings.Contains(page, "updated diff") || strings.Contains(page, "<h2>Merge</h2>") {
			t.Fatal("read-only page must show pinned diff without merge simulation")
		}
	}
	if refsOf(t, s.f, "demo")[pullRef(n)] != a {
		t.Fatal("read-only page changed the pull request head")
	}
	admin := s.browser()
	admin.login(own)
	browseCheck(t, admin, path, 200, "updated diff")
	if refsOf(t, s.f, "demo")[pullRef(n)] != z {
		t.Fatal("owner view did not refresh head")
	}
}
