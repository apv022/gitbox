package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// A writer's identity alone must not authorize a vote. The session must also
// hold a write credential scoped to the repository where the vote is counted.
func TestReviewGitApprovalScope(t *testing.T) {
	ctx := context.Background()
	s, own, w := browseSite(t, true)
	f := s.f
	commitFile(t, s, w, "base", "base", "initial")
	s.must(own, w, "push", "origin", "main")
	commitFile(t, s, w, "feature", "feature", "topic")
	s.must(own, w, "push", "origin", "HEAD:refs/heads/topic")
	n, err := f.createPull(ctx, owner(), "demo", "main", "", "topic", "A change", "", false)
	if err != nil || n != 1 {
		t.Fatalf("pull %d: %v", n, err)
	}
	writer := invitee(t, f, "demo", RoleWrite, "reviewer")
	const page = "/demo/pulls/1"
	for _, tc := range []struct {
		name  string
		write bool
		scope string
	}{
		{"read-only", false, "demo"}, {"other repository", true, "other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			token, err := f.newToken(owner(), writer.user, "limited", tc.write, []string{tc.scope}, 1, false)
			if err != nil {
				t.Fatal(err)
			}
			b := s.browser()
			b.login(cred{writer.user, token})
			for action, form := range map[string]url.Values{
				"/review": {"verdict": {"approve"}}, "/comment": {"body": {"unauthorized comment"}},
			} {
				code, _, _ := b.post(page, page+action, form)
				if code != http.StatusForbidden && code != http.StatusNotFound {
					t.Errorf("%s returned %d", action, code)
				}
			}
			i, _ := f.issue("demo", n)
			if count, _ := f.approvalsFor(i, "demo"); count != 0 || len(i.Comments) != 0 {
				t.Error("limited credential changed a review")
			}
		})
	}
	b := s.browser()
	b.login(writer)
	if code, _, _ := b.post(page, page+"/review", url.Values{"verdict": {"approve"}}); code != http.StatusSeeOther {
		t.Fatalf("authorized reviewer: %d", code)
	}
}

func TestReviewGitRunnerLifecycle(t *testing.T) {
	s := newSite(t, nil)
	f := s.f
	for _, name := range []string{"first", "second"} {
		if err := f.createRepo(context.Background(), owner(), name, "", false, false); err != nil {
			t.Fatal(err)
		}
	}
	token, err := f.grantRunner(owner(), "first", "worker", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.setMember(owner(), "second", "worker", RoleWrite, false); err != nil {
		t.Fatal(err)
	}
	check := func(path string, want int) {
		t.Helper()
		req, err := http.NewRequest("GET", s.url+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth("worker", token)
		res, err := s.srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s returned %d, want %d", path, res.StatusCode, want)
		}
	}
	const refs = ".git/info/refs?service=git-receive-pack"
	check("/first"+refs, 200)
	check("/second"+refs, 401)
	check("/first/settings", 401)
	if err := f.setMember(owner(), "first", "worker", RoleRead, false); err != nil {
		t.Fatal(err)
	}
	check("/first"+refs, 401)
	if err := f.setMember(owner(), "first", "worker", RoleWrite, false); err != nil {
		t.Fatal(err)
	}
	id, _, _ := splitSecret("rbg", token)
	if err := f.revokeToken(owner(), id, false); err != nil {
		t.Fatal(err)
	}
	check("/first"+refs, 401)
	token, err = f.grantRunner(owner(), "first", "worker", false)
	if err != nil {
		t.Fatal(err)
	}
	check("/first"+refs, 200)
	now := f.now().Add(8 * 24 * time.Hour)
	f.now = func() time.Time { return now }
	check("/first"+refs, 401)
}

// A release draft creates a real tag. A base writer must not be able to
// publish a copied private fork commit, even if they know its object ID.
func TestReviewGitReleaseBoundary(t *testing.T) {
	ctx := context.Background()
	s, own, w := browseSite(t, true)
	f := s.f
	base := commitFile(t, s, w, "base", "base", "initial")
	s.must(own, w, "push", "origin", "main")
	if err := f.fork(ctx, owner(), "demo", "fork", false); err != nil {
		t.Fatal(err)
	}
	fork := s.clone(own, "fork")
	hidden := commitFile(t, s, fork, "draft", "draft", "private")
	s.must(own, fork, "push", "origin", "HEAD:refs/heads/topic")
	n, err := f.createPull(ctx, owner(), "demo", "main", "fork", "topic", "A change", "", false)
	if err != nil {
		t.Fatal(err)
	}
	refs := s.must(cred{}, w, "ls-remote", s.url+"/demo.git")
	if !strings.Contains(refs, base) || strings.Contains(refs, hidden) || strings.Contains(refs, "refs/pull/") {
		t.Fatal("unexpected public ref inventory")
	}
	commitFile(t, s, fork, "draft", "new work", "private update")
	s.must(own, fork, "push", "origin", "HEAD:refs/heads/topic")
	refreshed, err := f.refreshPull(ctx, "demo", n)
	if err != nil || refreshed.Pull.HeadSHA != hidden {
		t.Fatal("fork submission changed without another explicit submission")
	}
	writer := invitee(t, f, "demo", RoleWrite, "publisher")
	p, ok := f.checkToken(writer.user, writer.token)
	if !ok {
		t.Fatal("fixture token")
	}
	if _, visible := f.visibleIssue(p, "demo", n); visible {
		t.Fatal("private pull visible")
	}
	for _, target := range []string{hidden, pullRef(n)} {
		if err := f.createRelease(ctx, p, "demo", "draft", target, "", "", true); err == nil {
			t.Errorf("accepted non-public release target %s", target)
		}
	}
	if err := f.createRelease(ctx, p, "demo", "v1", base, "", "", true); err != nil {
		t.Fatal(err)
	}
}

func TestReviewGitConcurrentFork(t *testing.T) {
	s, own, w := browseSite(t, true)
	commitFile(t, s, w, "file", "content", "first")
	s.must(own, w, "push", "origin", "main")
	result := make(chan error, 2)
	for range 2 {
		go func() { result <- s.f.fork(t.Context(), owner(), "demo", "copy", false) }()
	}
	first, second := <-result, <-result
	if (first == nil) == (second == nil) {
		t.Fatal("expected a single winner")
	}
	if got := refsOf(t, s.f, "copy")["refs/heads/main"]; got == "" || got != refsOf(t, s.f, "demo")["refs/heads/main"] {
		t.Fatal("lost the winning fork")
	}
}
