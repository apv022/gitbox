package main

import (
	"context"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestOwnerFormBoundaries(t *testing.T) {
	f := testForge(t)
	if err := f.createRepo(context.Background(), owner(), "demo", "", false, false); err != nil {
		t.Fatal(err)
	}
	h := f.solHandler()
	request := func(method, path, device, agent string, v url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(v.Encode()))
		r.Header.Set("Sol-Self", "1")
		r.Header.Set("Sol-Device", device)
		r.Header.Set("Sol-Agent", agent)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	form := request("GET", "/demo/settings", "a", "", nil)
	if !strings.Contains(form.Header().Get("Cache-Control"), "no-store") {
		t.Fatal("cacheable settings")
	}
	csrf := csrfField.FindStringSubmatch(form.Body.String())[1]
	if w := request("POST", "/demo/settings/github-connect", "b", "", url.Values{"csrf": {csrf}}); w.Code != 403 {
		t.Fatal("form accepted on another device")
	}
	if w := request("GET", "/demo/settings", "a", "agent", nil); w.Code != 403 {
		t.Fatal("agent entered settings")
	}
	for _, op := range []string{"runner.grant", "github.connect", "github.push", "github.disconnect"} {
		r := httptest.NewRequest("POST", "/_sol/actions/git."+op, strings.NewReader(`{"name":"demo","user":"runner","destination":"fixture/demo","visibility":"private","branch":"master"}`))
		r.Header.Set("Sol-Self", "1")
		r.Header.Set("Sol-Agent", "agent")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Errorf("agent %s status %d", op, w.Code)
		}
	}
}

func TestSessionTLSAndRevocation(t *testing.T) {
	f := testForge(t)
	if err := f.createRepo(context.Background(), owner(), "demo", "", false, false); err != nil {
		t.Fatal(err)
	}
	_ = ownerCred(t, f)
	token, err := f.newToken(owner(), "", "limited", true, []string{"demo"}, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := f.checkToken(f.ownerName(), token)
	if !ok {
		t.Fatal("fixture token")
	}
	req := httptest.NewRequest("GET", "https://example.invalid/demo/settings", nil)
	w := httptest.NewRecorder()
	f.startSession(w, req, p)
	cookie := w.Result().Cookies()[0]
	if !cookie.Secure || !cookie.HttpOnly {
		t.Fatal("insecure direct TLS session")
	}
	req.AddCookie(cookie)
	w = httptest.NewRecorder()
	f.publicHandler().ServeHTTP(w, req)
	if w.Code != 200 || strings.Contains(w.Body.String(), "github-connect") {
		t.Fatal("scoped session received GitHub controls")
	}
	if err := f.revokeToken(owner(), p.Token, false); err != nil {
		t.Fatal(err)
	}
	if f.session(req) != nil {
		t.Fatal("session survived revocation")
	}
	req = httptest.NewRequest("GET", "https://example.invalid/-/login", nil)
	w = httptest.NewRecorder()
	f.publicHandler().ServeHTTP(w, req)
	if !w.Result().Cookies()[0].Secure {
		t.Fatal("insecure TLS form cookie")
	}
}

func TestPublicProjectMetadata(t *testing.T) {
	s := newSite(t, nil)
	f := s.f
	ctx := context.Background()
	if err := f.createRepo(ctx, owner(), "privateparent", "", false, false); err != nil {
		t.Fatal(err)
	}
	if err := f.createRepo(ctx, owner(), "demo", "", true, false); err != nil {
		t.Fatal(err)
	}
	// Previously generated descriptions may survive a mirror detach or fork.
	if err := f.update(func(st *state) error {
		m := st.Repos["demo"]
		m.Description = "Mirror of /private/fixture/checkout"
		m.ForkOf = "privateparent"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	b := s.browser()
	for _, path := range []string{"/", "/demo", "/demo/branches"} {
		code, body := b.get(path)
		if code != 200 || strings.Contains(body, "/private/fixture") || strings.Contains(body, "privateparent") {
			t.Errorf("unexpected metadata on %s", path)
		}
	}
	if len(f.visibleRepos(principal{}, "fixture")) != 0 {
		t.Fatal("search leaked local source")
	}
	for _, args := range [][]string{{"-url", "https://user:fixture@example.invalid"}, {"-sol-remote", "sol://example/device?token=fixture"}} {
		if _, err := f.adminCommand("config", args); err == nil || strings.Contains(err.Error(), "fixture") {
			t.Fatal("unsafe config accepted or echoed")
		}
	}
}
