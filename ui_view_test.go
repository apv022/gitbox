package main

import (
	"context"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestWorkspaceNavigation(t *testing.T) {
	s := newSite(t, nil)
	f := s.f
	if err := f.createRepo(context.Background(), owner(), "sample", "", true, false); err != nil {
		t.Fatal(err)
	}
	b := s.browser()
	status, public := b.get("/sample")
	if status != 200 || !strings.Contains(public, "git clone") || strings.Contains(public, "git push") || strings.Contains(public, "settings") {
		t.Fatal("incorrect public actions")
	}
	own := ownerCred(t, f)
	b.login(own)
	for path, want := range map[string][]string{
		"/sample":          {"Repository settings", "Instance settings", "git push origin master", s.url + "/sample.git", "No default branch"},
		"/sample/branches": {`href="/sample/branches" aria-current="page"`},
		"/sample/settings": {"repos/sample.git", "Repository settings"},
		"/-/admin":         {s.url, "GitHub and other mirrors"},
		"/-/tokens":        {"Access tokens", "New token"},
		"/?q=unmatched":    {"No matching repositories"},
	} {
		code, body := b.get(path)
		for _, part := range want {
			if code != 200 || !strings.Contains(body, part) || strings.Contains(body, own.token) || strings.Contains(body, f.root) {
				t.Fatalf("%s: expected %q and no secrets or absolute paths, got HTTP %d", path, part, code)
			}
		}
	}
}

func TestSolWorkspaceRemotes(t *testing.T) {
	f := testForge(t)
	if err := f.createRepo(context.Background(), owner(), "sample", "", false, false); err != nil {
		t.Fatal(err)
	}
	f.cfg.PublicURL = "https://user:mock-secret@example.invalid"
	h := f.solHandler()
	get := func() string {
		r := httptest.NewRequest("GET", "/sample", nil)
		r.Header.Set("Sol-Self", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 || strings.Contains(w.Body.String(), "mock-secret") {
			t.Fatal("unexpected Sol page or exposed credentials")
		}
		return w.Body.String()
	}
	if body := get(); !strings.Contains(body, "No usable clone URL") || strings.Contains(body, "git push") {
		t.Fatal("offered unconfigured remote")
	}
	f.cfg.SolRemote = "sol://person/device"
	if body := get(); !strings.Contains(body, "sol://person/device/sample") || !strings.Contains(body, "git push origin master") {
		t.Fatal("missing device remote")
	}
}

func TestWorkspaceMirrorActions(t *testing.T) {
	s := newSite(t, nil)
	b := s.browser()
	b.login(ownerCred(t, s.f))
	src := t.TempDir()
	s.must(cred{}, src, "init", "--quiet")
	commitFile(t, s, src, "x", "test", "first")
	if err := s.f.importMirror(context.Background(), owner(), "mirror", src, false); err != nil {
		t.Fatal(err)
	}
	if _, body := b.get("/mirror"); strings.Contains(body, "git push") || !strings.Contains(body, "read-only") {
		t.Fatal("unexpected mirror commands")
	}
	if _, body := b.get("/mirror/settings"); !strings.Contains(body, "Sync mirror") {
		t.Fatal("missing mirror controls")
	}
	if status, location, _ := b.post("/mirror/settings", "/-/admin", url.Values{"op": {"sync"}, "name": {"mirror"}}); status != 303 || location != "/-/admin" {
		t.Fatalf("sync returned %d %s", status, location)
	}
}

func TestDisplayRemote(t *testing.T) {
	for _, raw := range []string{"https://<your host>/sample.git", "https://user:mock@example.invalid", "https://example.invalid/x?token=mock", "https://example.invalid/'", "file:///example", "https://example.invalid/#mock"} {
		if displayRemote(raw, false) != "" {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestGitHubWorkspaceForms(t *testing.T) {
	s := newSite(t, nil)
	if err := s.f.createRepo(context.Background(), owner(), "demo", "", false, false); err != nil {
		t.Fatal(err)
	}
	b := s.browser()
	b.login(ownerCred(t, s.f))
	_, body := b.get("/demo/settings")
	if strings.Contains(body, "github-connect") || !strings.Contains(body, "direct HTTPS") {
		t.Fatal("exposed GitHub credentials over HTTP")
	}
	h := s.f.solHandler()
	page := func() string {
		r := httptest.NewRequest("GET", "/demo/settings", nil)
		r.Header.Set("Sol-Self", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 || strings.Contains(w.Body.String(), "mock-secret") {
			t.Fatal("invalid settings page")
		}
		return w.Body.String()
	}
	if html := page(); !strings.Contains(html, `action="/demo/settings/github-connect"`) || !strings.Contains(html, `name="token" type="password" autocomplete="off"`) || strings.Contains(html, "github-push") {
		t.Fatal("invalid disconnected form")
	}
	s.f.github.replace("demo", nil, &githubLink{token: "mock-secret", view: githubView{Destination: "fixture/demo", URL: "https://example.invalid/fixture/demo", Visibility: "public", LastPush: "sample-push"}})
	body = page()
	if !strings.Contains(body, "No eligible branch") || strings.Contains(body, "github-push") || !strings.Contains(body, "sample-push") {
		t.Fatal("empty repository must retain the push record without a push action")
	}
	credential := ownerCred(t, s.f)
	wc := s.clone(credential, "demo")
	commit := commitFile(t, s, wc, "test", "one", "first")
	s.must(credential, wc, "push", "origin", "HEAD:main", "HEAD:feature/notes")
	old := s.f.github.get("demo")
	connected := *old
	connected.view.LastPush = "feature/notes " + commit + " 2026-12-25T12:03:12Z"
	s.f.github.replace("demo", old, &connected)
	body = page()
	for _, want := range []string{"Anyone can read", "25 Dec 2026 · 12:03 UTC", "<code>" + commit[:10] + "</code>", "Full commit ID <code>" + commit + "</code>", `<option value="feature/notes:` + commit + `">`, `<option value="main:` + commit + `">`, `name="reviewed" value="yes" required`, "Disconnect fixture/demo", `name="destination" value="fixture/demo"`, `name="visibility" value="public"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, op := range []string{"push", "disconnect"} {
		_, rest, ok := strings.Cut(body, `action="/demo/settings/github-`+op+`"`)
		form, _, _ := strings.Cut(rest, "</form>")
		if !ok || !csrfField.MatchString(form) {
			t.Errorf("%s missing csrf", op)
		}
	}
}
