package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

type reviewInterruptedDownload struct {
	*httptest.ResponseRecorder
	attempted bool
}

func (w *reviewInterruptedDownload) Write([]byte) (int, error) {
	w.attempted = true
	return 0, io.ErrClosedPipe
}

func TestReviewPublicReadOnly(t *testing.T) {
	s := newSite(t, nil)
	if err := s.f.createRepo(context.Background(), owner(), "sample", "", true, false); err != nil {
		t.Fatal(err)
	}
	c := ownerCred(t, s.f)
	work := s.clone(c, "sample")
	id := commitFile(t, s, work, "README.md", "# <em>untrusted</em>\n", "sample")
	s.must(c, work, "push", "origin", "HEAD:main")
	h := s.f.publicReadOnlyHandler("https://public.example.org")
	request := func(path string, w http.ResponseWriter) {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.RemoteAddr = "127.0.0.1:1234"
		r.Host = "public.example.org"
		r.Header.Set("Sol-Self", "1")
		r.Header.Set("X-Forwarded-Host", "other.example.org")
		h.ServeHTTP(w, r)
	}
	page := httptest.NewRecorder()
	request("/sample/blob?ref="+id+"&path=README.md", page)
	if page.Code != 200 || !strings.Contains(page.Body.String(), "&lt;em&gt;untrusted") || strings.Contains(page.Body.String(), "<em>untrusted") || !strings.Contains(page.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatal("untrusted document was not served as escaped text under CSP")
	}
	raw := httptest.NewRecorder()
	request("/sample/raw?ref="+id+"&path=README.md", raw)
	if raw.Code != 200 || raw.Header().Get("Content-Disposition") != "attachment" || raw.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(raw.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatal("raw file lacks download protection")
	}
	before := len(s.f.activity("sample", 100))
	w := &reviewInterruptedDownload{ResponseRecorder: httptest.NewRecorder()}
	request("/sample/archive?ref="+id, w)
	if !w.attempted || w.Header().Get("Content-Type") != "application/gzip" {
		t.Fatal("archive was not streamed")
	}
	if len(s.f.activity("sample", 100)) != before {
		t.Error("interrupted public archive wrote repository activity")
	}
}

func TestReviewPublicSessionIsolation(t *testing.T) {
	s := newSite(t, nil)
	c := ownerCred(t, s.f)
	a, b := s.browser(), s.browser()
	a.login(c)
	b.login(c)
	_, page := a.get("/-/admin")
	m := csrfField.FindStringSubmatch(page)
	if m == nil {
		t.Fatal("missing CSRF field")
	}
	for _, tc := range []struct {
		client  *browser
		origins []string
	}{
		{b, nil}, {a, []string{s.url, "https://other.example.org"}}, {a, []string{"https://other.example.org"}},
	} {
		r, err := http.NewRequest("POST", s.url+"/-/logout", strings.NewReader(url.Values{"csrf": {m[1]}}.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for _, o := range tc.origins {
			r.Header.Add("Origin", o)
		}
		resp, err := tc.client.hc.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 403 {
			t.Errorf("unexpected logout status %d", resp.StatusCode)
		}
		if code, _ := tc.client.get("/-/admin"); code != 200 {
			t.Fatalf("session lost on refused request: %d", code)
		}
	}
}

func TestReviewPublicLimitedAccount(t *testing.T) {
	s := newSite(t, nil)
	for _, repo := range []string{"sample", "other"} {
		if err := s.f.createRepo(context.Background(), owner(), repo, "", false, false); err != nil {
			t.Fatal(err)
		}
	}
	person := invitee(t, s.f, "sample", RoleRead, "reader")
	code, err := s.f.invite(owner(), "other", RoleRead, person.user, 7, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		write bool
		repos []string
	}{{false, nil}, {true, []string{"sample"}}} {
		token, err := s.f.newToken(owner(), person.user, "limited", tc.write, tc.repos, 7, false)
		if err != nil {
			t.Fatal(err)
		}
		p, ok := s.f.checkToken(person.user, token)
		if !ok {
			t.Fatal("invalid fixture token")
		}
		b := s.browser()
		b.login(cred{person.user, token})
		if status, _ := b.get("/-/account"); status != 403 {
			t.Errorf("limited account GET %d", status)
		}
		email := "fixture@example.invalid"
		if err := s.f.setUser(p, p.User, nil, nil, &email, false); err == nil {
			t.Error("limited account changed email")
		}
		if _, _, err := s.f.acceptInvite(p, code, ""); err == nil {
			t.Fatal("limited token consumed account invitation")
		}
		if _, err := s.f.newToken(p, p.User, "broader", true, nil, 7, false); err == nil {
			t.Error("limited token issued new token")
		}
	}
	p, ok := s.f.checkToken(person.user, person.token)
	if !ok {
		t.Fatal("missing original credential")
	}
	if _, _, err := s.f.acceptInvite(p, code, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.f.acceptInvite(p, code, ""); err == nil {
		t.Error("invitation reused")
	}
}

// Simulate a client still receiving a response while another request arrives.
type reviewPendingResponse struct {
	*httptest.ResponseRecorder
	next func()
}

func (w *reviewPendingResponse) Write(b []byte) (int, error) {
	if w.next != nil {
		next := w.next
		w.next = nil
		next()
	}
	return w.ResponseRecorder.Write(b)
}

func TestReviewPublicRequestBudget(t *testing.T) {
	s := newSite(t, nil)
	h := s.f.publicReadOnlyHandler("https://public.example.org")
	var visit func(int)
	visit = func(n int) {
		r := httptest.NewRequest(http.MethodGet, "/-/mark.svg", nil)
		r.Host = "public.example.org"
		r.RemoteAddr = "127.0.0.1:1234"
		w := &reviewPendingResponse{ResponseRecorder: httptest.NewRecorder()}
		if n < 9 {
			w.next = func() { visit(n + 1) }
		}
		h.ServeHTTP(w, r)
		if n == 9 {
			if w.Code != 503 || w.Header().Get("Retry-After") == "" {
				t.Error("public request budget was not enforced")
			}
		} else if w.Code != 200 || w.next != nil {
			t.Errorf("request %d failed to stream", n)
		}
	}
	visit(1)
	visit(1)
}
