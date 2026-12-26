package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type readOnlyOriginKey struct{}

func publicReadOnlyOrigin(r *http.Request) string {
	origin, _ := r.Context().Value(readOnlyOriginKey{}).(string)
	return origin
}

// This origin has no authentication, session handling or Sol identity.
// Keep a positive route list so new features stay private by default.
func (f *Forge) publicReadOnlyHandler(origin string) http.Handler {
	origin = strings.TrimSuffix(origin, "/")
	slots := make(chan struct{}, 8)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setHeaders(w.Header())
		if !strings.HasPrefix(origin, "https://") {
			http.Error(w, "invalid public origin configuration", http.StatusServiceUnavailable)
			return
		}
		if !acceptDomain(w, r, origin, false) {
			return
		}
		for _, name := range []string{"Authorization", "Proxy-Authorization"} {
			if len(r.Header.Values(name)) > 0 {
				http.Error(w, "public read-only site does not accept credentials", http.StatusForbidden)
				return
			}
		}
		// Discard unrelated edge cookies, never establish a session.
		for _, cookie := range r.Cookies() {
			if cookie.Name == sessionCookie || cookie.Name == preCookie {
				http.Error(w, "public read-only site does not accept credentials", http.StatusForbidden)
				return
			}
		}
		r.Header.Del("Cookie")
		// Bound concurrent Git processes independently of the private service.
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			w.Header().Set("Retry-After", "5")
			http.Error(w, "busy, try again shortly", http.StatusServiceUnavailable)
			return
		}
		path := r.URL.Path
		if path != r.URL.EscapedPath() || !strings.HasPrefix(path, "/") {
			http.NotFound(w, r)
			return
		}
		anon := principal{Via: "anonymous"}
		if m := gitPath.FindStringSubmatch(path); m != nil {
			advertise := r.Method == http.MethodGet && m[2] == "info/refs" && r.URL.RawQuery == "service=git-upload-pack"
			fetch := r.Method == http.MethodPost && m[2] == "git-upload-pack" && r.URL.RawQuery == ""
			if !(advertise || fetch) || !validRepo(m[1]) || !f.repoMeta(m[1]).Public {
				http.NotFound(w, r)
				return
			}
			f.serveGitHTTP(w, r, anon, m)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		// The full listener lazily initializes a release key. Public requests
		// may use an existing key but must never initialize one.
		if path == "/-/release-key" || strings.HasSuffix(path, "/release/manifest.sig") {
			if _, err := os.Stat(filepath.Join(f.root, "forge", "release-key.seed")); err != nil {
				http.NotFound(w, r)
				return
			}
		}
		switch path {
		case "/", "/-/style.css", "/-/appearance.css", "/-/mark.svg", "/-/release-key":
		default:
			repo, sub, _ := strings.Cut(path[1:], "/")
			if !validRepo(repo) || !publicBrowseRoute(sub) || !f.repoMeta(repo).Public {
				http.NotFound(w, r)
				return
			}
			if f.rawFile(w, r) {
				return
			}
		}
		r = r.WithContext(context.WithValue(r.Context(), readOnlyOriginKey{}, origin))
		f.route(&rq{f: f, w: w, r: r, p: anon})
	})
}

func publicBrowseRoute(sub string) bool {
	switch sub {
	case "", "tree", "blob", "raw", "find", "blame", "commits", "compare", "branches", "tags", "archive",
		"issues", "pulls", "releases", "release", "release/download", "release/manifest", "release/manifest.sig":
		return true
	}
	head, id, _ := strings.Cut(sub, "/")
	switch head {
	case "commit":
		return fullCommit.MatchString(id)
	case "issues", "pulls":
		n, err := strconv.Atoi(id)
		return err == nil && n > 0 && strconv.Itoa(n) == id
	}
	return false
}
