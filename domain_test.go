package main

import (
	"context"
	"encoding/pem"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublicOrigin(t *testing.T) {
	for _, raw := range []string{"", "http://forge.sol:8082", "https://git.example.org", "https://git.example.org:8443/", "http://[::1]:8000", "http://127.0.0.1:8123"} {
		if !validatePublicOrigin(raw) {
			t.Errorf("rejected %q", raw)
		}
	}
	for _, raw := range []string{"https://", "http://host:", "http://host:0", "http://host:080", "http://host:65536", "https://me@example.org", "https://git..invalid", "https://-invalid.org", "https://example.org/foo", "https://example.org/%2F", "https://example.org?", "https://example.org#", "HTTPS://example.org", "https://[host]:1234", "http://host.\n", "ssh://example.org"} {
		if validatePublicOrigin(raw) {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestCustomDomainPolicy(t *testing.T) {
	f := testForge(t)
	f.cfg.PublicURL = "https://git.example.org"
	h := f.publicHandler()
	const gitPath = "/demo.git/info/refs?service=git-upload-pack"
	for _, tc := range []struct {
		method, path, host, client, origin, site string
		want                                     int
	}{
		{"GET", "/", "git.example.org", "127.0.0.1:4321", "", "", 200},
		{"GET", "/", "git.example.org:443", "[::1]:4321", "", "", 200},
		{"GET", "/", "other.example.org", "127.0.0.1:4321", "", "", 421},
		{"GET", "/", "git.example.org", "192.0.2.1:4321", "", "", 403},
		{"GET", "/demo/raw", "other.example.org", "127.0.0.1:4321", "", "", 421},
		{"GET", "/demo.git/info/lfs/objects/batch", "other.example.org", "127.0.0.1:4321", "", "", 421},
		{"GET", gitPath, "other.example.org", "127.0.0.1:4321", "", "", 421},
		{"GET", gitPath, "forge-0123456789abcdef.sol:8082", "127.0.0.1:4321", "", "", 401},
		{"GET", "/-/admin", "forge.sol:8082", "127.0.0.1:4321", "", "", 421},
		{"POST", "/", "git.example.org", "127.0.0.1:4321", "http://git.example.org", "same-origin", 403},
		{"POST", "/", "git.example.org", "127.0.0.1:4321", "https://git.example.org", "same-site", 403},
		{"POST", "/", "git.example.org", "127.0.0.1:4321", "https://other.example.org", "", 403},
		{"POST", "/", "git.example.org", "127.0.0.1:4321", "null", "", 403},
		{"POST", "/-/login", "git.example.org", "127.0.0.1:4321", "https://git.example.org", "same-origin", 403}, // still needs CSRF
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r.RemoteAddr = tc.client
		r.Host = tc.host
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		if tc.site != "" {
			r.Header.Set("Sec-Fetch-Site", tc.site)
		}
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("X-Forwarded-Host", "git.example.org")
		r.Header.Set("X-Forwarded-For", "127.0.0.1")
		r.Header.Set("Forwarded", "host=git.example.org")
		r.Header.Set("Sol-Self", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%+v returned %d", tc, w.Code)
		}
		if r.Header.Get("Sol-Self") != "" || r.Header.Get("Forwarded") != "" || r.Header.Get("X-Forwarded-Host") != "" {
			t.Error("untrusted headers survived")
		}
	}
	r := httptest.NewRequest("POST", "/-/login", nil)
	r.Host = "git.example.org"
	r.RemoteAddr = "127.0.0.1:4321"
	r.ContentLength = 3 << 20
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 413 {
		t.Errorf("oversized form returned %d", w.Code)
	}
}

// A TLS edge passes the external Host through to a loopback HTTP listener.
// Trust only the disposable TLS certificate and use real Git for transfers.
func TestDomainReverseProxy(t *testing.T) {
	f := testForge(t)
	for _, name := range []string{"visible", "hidden"} {
		if err := f.createRepo(context.Background(), owner(), name, "", name == "visible", false); err != nil {
			t.Fatal(err)
		}
	}
	origin := httptest.NewUnstartedServer(f.publicHandler())
	defer origin.Close()
	upstream, err := url.Parse("http://" + origin.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	edge := httptest.NewTLSServer(httputil.NewSingleHostReverseProxy(upstream))
	defer edge.Close()
	f.cfg.PublicURL = edge.URL
	origin.Start()
	// A second edge exposes only public reads from the same backing store.
	roEdge := httptest.NewUnstartedServer(nil)
	roOrigin := httptest.NewServer(f.publicReadOnlyHandler("https://" + roEdge.Listener.Addr().String()))
	defer roOrigin.Close()
	roURL, err := url.Parse(roOrigin.URL)
	if err != nil {
		t.Fatal(err)
	}
	roEdge.Config.Handler = httputil.NewSingleHostReverseProxy(roURL)
	roEdge.StartTLS()
	defer roEdge.Close()
	s := &site{t: t, f: f, srv: edge, url: edge.URL}
	b := s.browser()
	b.hc.Transport = edge.Client().Transport
	if code, body := b.get("/visible"); code != 200 || !strings.Contains(body, edge.URL+"/visible.git") || strings.Contains(body, origin.URL) {
		t.Fatal("wrong public clone URL")
	}
	for _, path := range []string{"/hidden", "/missing", "/-/admin", "/-/tokens", "/hidden/settings"} {
		if code, _ := b.get(path); code == 200 {
			t.Errorf("anonymous access to %s", path)
		}
	}
	own := ownerCred(t, f)
	b.login(own)
	if code, body := b.get("/hidden/settings"); code != 200 || strings.Contains(body, "github-connect") || !strings.Contains(body, "direct HTTPS") {
		t.Fatal("unexpected owner access or TLS elevation from proxy")
	}
	if code, _ := b.get("/hidden.git/info/refs?service=git-receive-pack"); code != 401 {
		t.Fatal("browser cookie authorized a smart Git write")
	}
	if code, _ := b.get("/-/admin"); code != 200 {
		t.Fatal("authenticated owner rejected")
	}
	ca := filepath.Join(t.TempDir(), "test-ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: edge.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	git := func(c cred, dir string, success bool, args ...string) {
		t.Helper()
		_, err := s.git(c, dir, append([]string{"-c", "http.sslCAInfo=" + ca}, args...)...)
		if (err == nil) != success {
			t.Fatalf("git %s success=%t expected %t", args[0], err == nil, success)
		}
	}
	for _, name := range []string{"visible", "hidden"} {
		target := edge.URL + "/" + name + ".git"
		git(own, root, true, "clone", target, name)
		work := filepath.Join(root, name)
		commitFile(t, s, work, "README.md", "sample\n", "initial")
		git(cred{}, work, false, "push", "origin", "HEAD:main")
		git(own, work, true, "push", "origin", "HEAD:main")
		git(cred{}, root, name == "visible", "clone", target, name+"-public")
		git(own, root, true, "clone", target, name+"-owner")
		ro := roEdge.URL + "/" + name + ".git"
		git(cred{}, root, name == "visible", "clone", ro, name+"-readonly")
		git(own, root, false, "clone", ro, name+"-readonly-auth")
		git(cred{}, work, false, "push", ro, "HEAD:main")
		git(own, work, false, "push", ro, "HEAD:main")
	}
}

func TestReadOnlyRoutes(t *testing.T) {
	f := testForge(t)
	f.cfg.PublicURL = "http://internal.sol:8082"
	f.cfg.SolRemote = "sol://internal.sol"
	for _, name := range []string{"visible", "hidden"} {
		if err := f.createRepo(context.Background(), owner(), name, "", name == "visible", false); err != nil {
			t.Fatal(err)
		}
	}
	h := f.publicReadOnlyHandler("https://public.example.org")
	check := func(method, path, host, header, value string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		r.RemoteAddr = "127.0.0.1:1234"
		r.Host = host
		r.Header.Set("Sol-Self", "1")
		r.Header.Set("X-Forwarded-Host", "public.example.org")
		if header != "" {
			r.Header.Set(header, value)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		body := w.Body.String()
		if w.Code != want || w.Header().Get("Set-Cookie") != "" || w.Header().Get("WWW-Authenticate") != "" {
			t.Errorf("%s %s returned %d, want %d without session or authentication", method, path, w.Code, want)
		}
		for _, needle := range []string{"internal.sol", "/-/login", "/-/tokens", "/-/admin", "/-/appearance\"", "Sign in", "gh-token", "direct HTTPS"} {
			if strings.Contains(body, needle) {
				t.Errorf("%s includes %q", path, needle)
			}
		}
		return body
	}
	const host = "public.example.org"
	for _, path := range []string{"/", "/visible", "/visible/issues", "/visible/pulls", "/visible/releases", "/visible/branches", "/visible/tags", "/-/style.css", "/-/mark.svg", "/-/appearance.css"} {
		body := check("GET", path, host, "Cookie", "edge=unrelated", 200)
		if path == "/" && (strings.Contains(body, "/hidden") || !strings.Contains(body, "/visible")) {
			t.Error("incorrect listing")
		}
		if path == "/visible" && !strings.Contains(body, "https://public.example.org/visible.git") {
			t.Error("wrong clone origin")
		}
	}
	for _, path := range []string{"/-/admin", "/-/account", "/-/appearance", "/-/tokens", "/-/login", "/-/logout", "/-/invite", "/-/new", "/-/release-key", "/hidden", "/hidden/tree", "/hidden/raw", "/hidden.git/info/refs?service=git-upload-pack", "/missing", "/visible/settings", "/visible/activity", "/visible/fork", "/visible/issues/new", "/visible/pulls/new", "/visible/releases/new", "/visible.git/info/refs?service=git-receive-pack", "/visible.git/info/refs?service=git-upload-pack&service=git-receive-pack", "/visible.git/info/lfs/objects/batch", "/visible%2ftree", "/visible//tree", "/visible/../hidden"} {
		check("GET", path, host, "", "", 404)
	}
	for _, path := range []string{"/", "/visible", "/visible.git/git-receive-pack", "/hidden.git/git-upload-pack", "/visible/issues", "/visible/settings", "/-/login", "/visible.git/info/lfs/objects/batch"} {
		check("POST", path, host, "", "", 404)
	}
	check("GET", "/visible", "internal.sol:8082", "", "", 421)
	check("GET", "/visible.git/info/refs?service=git-upload-pack", "internal.sol:8082", "", "", 421)
	check("GET", "/visible", host, "Cookie", sessionCookie+"=fake", 403)
	check("GET", "/visible", host, "Authorization", "Bearer fake", 403)
	check("GET", "/visible", host, "Proxy-Authorization", "Basic fake", 403)
	check("POST", "/visible.git/git-upload-pack", host, "Origin", "https://other.example.org", 403)
}
