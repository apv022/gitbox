package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestPullLineComments(t *testing.T) {
	ctx := context.Background()
	s := newSite(t, nil)
	f := s.f
	own := ownerCred(t, f)
	if err := f.createRepo(ctx, owner(), "sample", "", false, false); err != nil {
		t.Fatal(err)
	}
	member := invitee(t, f, "sample", RoleRead, "reviewer")
	p, ok := f.checkToken(member.user, member.token)
	if !ok {
		t.Fatal("reader token unavailable")
	}
	w := s.clone(own, "sample")
	base := commitFile(t, s, w, "example.go", "unchanged\nold\nlast\n", "base")
	s.must(own, w, "push", "origin", "HEAD:main")
	head := commitFile(t, s, w, "example.go", "unchanged\nnew\nlast\n", "topic")
	s.must(own, w, "push", "origin", "HEAD:topic")
	n, err := f.createPull(ctx, owner(), "sample", "main", "sample", "topic", "Change one line", "", false)
	if err != nil {
		t.Fatal(err)
	}
	a := LineComment{BaseSHA: base, HeadSHA: head, Path: "example.go", Side: "new", Line: 2, Body: "Review <script>unsafe</script>", Author: "spoofed"}
	if err := f.lineComment(ctx, p, "sample", n, a, true); err != nil {
		t.Fatal(err)
	}
	if i, _ := f.issue("sample", n); len(i.Pull.LineComments) != 0 {
		t.Fatal("dry-run persisted a comment")
	}
	if err := f.lineComment(ctx, principal{Via: "anonymous"}, "sample", n, a, false); err == nil {
		t.Fatal("anonymous comment accepted")
	}
	wrong := a
	wrong.Line = 1
	if err := f.lineComment(ctx, p, "sample", n, wrong, false); errCode(err) != "bad_request" {
		t.Fatalf("unchanged line: %v", err)
	}
	wrong = a
	wrong.Path = "../example.go"
	if err := f.lineComment(ctx, p, "sample", n, wrong, false); errCode(err) != "bad_request" {
		t.Fatalf("traversal: %v", err)
	}
	browser := s.browser()
	browser.login(member)
	web := fmt.Sprintf("/sample/pulls/%d", n)
	form := url.Values{"base": {base}, "head": {head}, "path": {a.Path}, "side": {"new"}, "line": {"2"}, "body": {a.Body}}
	if code, loc, b := browser.post(web, web+"/line-comment", form); code != http.StatusSeeOther || loc != web {
		t.Fatalf("browser comment %d %s %s", code, loc, b)
	}
	older := a
	older.Side = "old"
	older.Body = "Removed line"
	if err := f.lineComment(ctx, p, "sample", n, older, false); err != nil {
		t.Fatal(err)
	}
	if i, _ := f.issue("sample", n); len(i.Pull.LineComments) != 2 || i.Pull.LineComments[0].Author != member.user || len(i.Pull.Reviews) != 0 {
		t.Fatalf("comment changed review authority: %+v", i.Pull)
	}
	if code, body := browser.get(web); code != 200 || !strings.Contains(body, "current diff") || !strings.Contains(body, "&lt;script&gt;") || strings.Contains(body, "<script>unsafe") {
		t.Fatalf("unsafe/unlabelled comments: %d %s", code, body)
	}
	commitFile(t, s, w, "example.go", "unchanged\nnewer\nlast\n", "new head")
	s.must(own, w, "push", "origin", "HEAD:topic")
	if err := f.lineComment(ctx, p, "sample", n, a, false); errCode(err) != "conflict" {
		t.Fatalf("stale head: %v", err)
	}
	if code, body := browser.get(web); code != 200 || !strings.Contains(body, "earlier diff") {
		t.Fatalf("old comments lost or unmarked: %d", code)
	}
}
