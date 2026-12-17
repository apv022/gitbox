package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestPublicPinnedRaw(t *testing.T) {
	ctx := context.Background()
	s := newSite(t, nil)
	own := ownerCred(t, s.f)
	const body = "printf '%s\\n' 'fixture only'\n"
	commits := map[string]string{}
	for _, name := range []string{"open", "secret"} {
		if err := s.f.createRepo(ctx, owner(), name, "", name == "open", false); err != nil {
			t.Fatal(err)
		}
		work := s.clone(own, name)
		commits[name] = commitFile(t, s, work, "install.sh", body, "install")
		s.must(own, work, "push", "--quiet", "origin", "main")
		if name == "open" {
			hidden := commitFile(t, s, work, "install.sh", "hidden\n", "hidden")
			s.must(own, work, "push", "--quiet", "origin", "HEAD:refs/heads/scratch")
			dir, err := s.f.repoDir(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := runGit(ctx, dir, 256, nil, "update-ref", "refs/pull/9/head", hidden); err != nil {
				t.Fatal(err)
			}
			if _, err := runGit(ctx, dir, 256, nil, "update-ref", "-d", "refs/heads/scratch"); err != nil {
				t.Fatal(err)
			}
			if _, err := runGit(ctx, dir, 256, nil, "update-ref", "refs/replace/"+commits[name], hidden); err != nil {
				t.Fatal(err)
			}
			commits["hidden"] = hidden
		}
	}
	raw := func(repo, commit, file string) string {
		return "/" + repo + "/raw?" + url.Values{"ref": {commit}, "path": {file}}.Encode()
	}
	call := func(method, p string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, p, nil)
		// Raw ignores credentials rather than challenging or setting session cookies.
		r.Header.Set("Authorization", "Basic invalid")
		r.Header.Set("Cookie", "ritbox_session=invalid")
		w := httptest.NewRecorder()
		s.f.publicHandler().ServeHTTP(w, r)
		if w.Header().Get("Set-Cookie") != "" || w.Header().Get("Location") != "" || w.Header().Get("WWW-Authenticate") != "" {
			t.Fatal("raw changed session or redirected")
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("raw missing no-store")
		}
		return w
	}
	target := raw("open", commits["open"], "install.sh")
	w := call(http.MethodGet, target)
	sum := sha256.Sum256([]byte(body))
	if w.Code != 200 || w.Body.String() != body || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || w.Header().Get("Content-Digest") != "sha-256=:"+base64.StdEncoding.EncodeToString(sum[:])+":" || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Content-Disposition") != "attachment" {
		t.Fatalf("public raw: %d", w.Code)
	}
	head := call(http.MethodHead, target)
	if head.Code != 200 || head.Body.Len() != 0 || head.Header().Get("Content-Length") != strconv.Itoa(len(body)) {
		t.Fatalf("HEAD: %d %q", head.Code, head.Body.String())
	}
	post := call(http.MethodPost, target)
	if post.Code != 405 || post.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST: %d", post.Code)
	}
	for _, p := range []string{
		raw("missing", commits["open"], "install.sh"), raw("secret", commits["secret"], "install.sh"),
		raw("open", "main", "install.sh"), raw("open", strings.Repeat("0", 40), "install.sh"),
		raw("open", commits["hidden"], "install.sh"),
		raw("open", commits["open"], "../install.sh"), raw("open", commits["open"], "/install.sh"),
		raw("open", commits["open"], "missing.sh"), target + "&path=backup",
	} {
		got := call(http.MethodGet, p)
		if got.Code != 404 || got.Body.String() != "not found\n" {
			t.Errorf("raw denial %s: %d %q", p, got.Code, got.Body.String())
		}
	}
	// A visibility change takes effect for an already-issued pinned URL.
	if err := s.f.update(func(st *state) error { st.Repos["open"].Public = false; return nil }); err != nil {
		t.Fatal(err)
	}
	if got := call(http.MethodGet, target); got.Code != 404 {
		t.Fatalf("visibility revoke: %d", got.Code)
	}
}
