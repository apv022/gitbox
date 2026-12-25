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
		"/sample":          {"Project settings", "Instance settings", "git push origin master", s.url + "/sample.git", "No default branch"},
		"/sample/branches": {`href="/sample/branches" aria-current="page"`},
		"/sample/settings": {"repos/sample.git", "Project settings"},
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
