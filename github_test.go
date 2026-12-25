package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestGitHubSettingsAndOrigin(t *testing.T) {
	ctx := context.Background()
	s := newSite(t, nil)
	upstream := newSite(t, nil)
	for _, site := range []*site{s, upstream} {
		if err := site.f.createRepo(ctx, owner(), "demo", "", false, false); err != nil {
			t.Fatal(err)
		}
	}
	f := s.f
	if _, err := f.grantRunner(owner(), "demo", "raygent", true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.grantRunner(principal{Owner: true, Agent: true, Write: true}, "demo", "raygent", false); err == nil {
		t.Fatal("agent issued grant")
	}
	scoped, err := f.grantRunner(owner(), "demo", "raygent", false)
	if err != nil {
		t.Fatal(err)
	}
	runner := cred{"raygent", scoped}
	if _, ok := f.checkToken("raygent", scoped); ok {
		t.Fatal("web credential")
	}
	if err := f.createRepo(ctx, owner(), "other", "", false, false); err != nil {
		t.Fatal(err)
	}
	if err := f.setMember(owner(), "other", "raygent", RoleWrite, false); err != nil {
		t.Fatal(err)
	}
	wc := s.clone(runner, "demo")
	for _, args := range [][]string{{"remote", "get-url", "--all", "origin"}, {"remote", "get-url", "--push", "--all", "origin"}} {
		if got := s.must(cred{}, wc, args...); got != s.url+"/demo.git" {
			t.Fatal("unexpected remote")
		}
	}
	s.must(cred{}, wc, "checkout", "-b", "master")
	first := commitFile(t, s, wc, "one", "1", "one")
	tip := commitFile(t, s, wc, "two", "2", "two")
	s.must(cred{}, wc, "show-ref", "--verify", "refs/heads/master")
	s.mustFail(runner, wc, "branch is protected", "push", "origin", "HEAD:refs/heads/main")
	if _, err := s.git(runner, wc, "push", s.url+"/other.git", "master"); err == nil {
		t.Fatal("cross-repo push")
	}
	// Ordinary push with a credential helper, without tokens in URLs or argv.
	s.must(cred{}, wc, "config", "credential.useHttpPath", "true")
	s.must(cred{}, wc, "config", "credential.helper", `!f() { test "$1" = get || exit 0; grep -qx 'path=demo.git' || exit 1; printf 'username=raygent\npassword=%s\n' "$RUNNER_PASSWORD"; }; f`)
	cmd := exec.Command("git", "push", "origin", "master")
	cmd.Dir = wc
	cmd.Env = append(gitEnv(), "RUNNER_PASSWORD="+scoped, "GIT_TERMINAL_PROMPT=0")
	if err := cmd.Run(); err != nil {
		t.Fatalf("origin: %v", err)
	}
	if refsOf(t, f, "demo")["refs/heads/master"] != tip {
		t.Fatal("wrong origin tip")
	}
	id, _, _ := splitSecret("rbg", scoped)
	if err := f.revokeToken(owner(), id, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.git(runner, wc, "ls-remote", "origin"); err == nil {
		t.Fatal("revoked runner")
	}
	const token = "github_pat_local_fixture_only_never_real"
	var mode atomic.Int32
	var leaked atomic.Bool
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked.Store(true) }))
	defer sink.Close()
	upstreamCred := ownerCred(t, upstream.f)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/apv/demo" {
			if r.Header.Get("Authorization") != "Bearer "+token {
				t.Error("missing API auth")
			}
			visibility := "private"
			switch mode.Load() {
			case 1:
				visibility = "public"
			case 2:
				http.Error(w, token, 401)
				return
			case 3:
				http.Redirect(w, r, sink.URL, 307)
				return
			}
			fmt.Fprintf(w, `{"id":42,"full_name":"apv/demo","visibility":%q,"permissions":{"push":true}}`, visibility)
			return
		}
		user, pw, ok := r.BasicAuth()
		if !ok || user != "x-access-token" || pw != token || !strings.HasPrefix(r.URL.Path, "/apv/demo.git/") {
			t.Error("wrong Git credentials or path")
			w.WriteHeader(403)
			return
		}
		if mode.Load() == 4 {
			http.Redirect(w, r, sink.URL, 307)
			return
		}
		r.URL.Path = strings.TrimPrefix(r.URL.Path, "/apv")
		r.SetBasicAuth(upstreamCred.user, upstreamCred.token)
		upstream.f.publicHandler().ServeHTTP(w, r)
	}))
	defer mock.Close()
	f.github.client = &githubClient{mock.URL, mock.URL}
	h := f.solHandler()
	post := func(op string, v url.Values, want int) {
		t.Helper()
		req := httptest.NewRequest("POST", "/demo/settings/github-"+op, strings.NewReader(v.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Sol-Self", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if strings.Contains(w.Body.String(), token) {
			t.Fatal("token leaked")
		}
		if w.Code != want {
			t.Fatalf("%s: %d %s", op, w.Code, w.Body.String())
		}
	}
	connect := url.Values{"destination": {"apv/demo"}, "token": {token}}
	post("connect", connect, 403)
	req := httptest.NewRequest("GET", "/demo/settings", nil)
	req.Header.Set("Sol-Self", "1")
	page := httptest.NewRecorder()
	h.ServeHTTP(page, req)
	csrf := csrfField.FindStringSubmatch(page.Body.String())[1]
	connect.Set("csrf", csrf)
	post("connect", connect, 303)
	page = httptest.NewRecorder()
	h.ServeHTTP(page, req)
	if page.Code != 200 || !strings.Contains(page.Body.String(), `value="master:`+tip+`"`) || !strings.Contains(page.Body.String(), `name="reviewed" value="yes"`) || strings.Contains(page.Body.String(), token) {
		t.Fatal("incorrect review form")
	}
	push := url.Values{"destination": {"apv/demo"}, "visibility": {"private"}, "branch": {"master:" + tip}, "csrf": {csrf}}
	if len(refsOf(t, upstream.f, "demo")) != 0 {
		t.Fatal("implicit publication")
	}
	post("push", push, 400)
	push.Set("reviewed", "yes")
	in := githubArgs{Name: "demo", Destination: "apv/demo", Visibility: "private", Branch: "master"}
	if _, err := f.githubOp(ctx, principal{Owner: true, Write: true, Agent: true}, "push", in, "", false); err == nil {
		t.Fatal("agent allowed")
	}
	if _, err := f.githubOp(ctx, owner(), "push", in, "", true); err != nil || len(refsOf(t, upstream.f, "demo")) != 0 {
		t.Fatal("dry run")
	}
	mode.Store(3)
	post("push", push, 409)
	mode.Store(4)
	post("push", push, 409)
	if leaked.Load() {
		t.Fatal("followed redirect")
	}
	mode.Store(0)
	dir, _ := f.repoDir("demo")
	s.must(cred{}, dir, "config", "url."+sink.URL+"/.insteadOf", mock.URL+"/")
	post("push", push, 303)
	if refsOf(t, upstream.f, "demo")["refs/heads/master"] != tip {
		t.Fatal("wrong GitHub tip")
	}
	if v, err := f.githubOp(ctx, owner(), "connect", in, "", false); err != nil || !strings.Contains(v.LastPush, tip) {
		t.Fatal("refresh lost publication history")
	}
	remote, _ := upstream.f.repoDir("demo")
	if !s.isAncestor(remote, first, tip) {
		t.Fatal("lost history")
	}
	s.must(cred{}, dir, "update-ref", "refs/heads/master", first)
	post("push", push, 409) // stale selection
	push.Set("branch", "master:"+first)
	post("push", push, 409) // divergent history
	if refsOf(t, upstream.f, "demo")["refs/heads/master"] != tip {
		t.Fatal("forced update")
	}
	mode.Store(1)
	post("push", push, 409)
	if f.github.get("demo") != nil {
		t.Fatal("expected disconnect")
	}
	mode.Store(0)
	post("connect", connect, 303)
	mode.Store(2)
	post("push", push, 403)
	if f.github.get("demo") != nil {
		t.Fatal("revocation ignored")
	}
	mode.Store(0)
	post("connect", connect, 303)
	mode.Store(2)
	if _, err := f.githubOp(ctx, owner(), "connect", in, "", false); errCode(err) != "forbidden" || f.github.get("demo") != nil {
		t.Fatal("refresh retained a denied credential")
	}
	mode.Store(0)
	post("connect", connect, 303)
	post("disconnect", push, 303)
	if f.github.get("demo") != nil {
		t.Fatal("still connected")
	}
	if err := filepath.WalkDir(f.root, func(p string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if strings.Contains(string(b), token) || strings.Contains(string(b), base64.StdEncoding.EncodeToString([]byte("x-access-token:"+token))) {
			t.Fatal("credential persisted")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestGitHubDestination(t *testing.T) {
	for _, dest := range []string{"https://github.com/apv/demo", "apv@host/demo", "apv/..", "apv/.", "apv/demo.git", "apv/demo?", "apv/demo#", "apv/%2F", "a/b/c"} {
		if validDestination(dest) {
			t.Errorf("accepted %q", dest)
		}
	}
}

func TestRunnerGrantEntryPoints(t *testing.T) {
	f := testForge(t)
	if err := f.createRepo(context.Background(), owner(), "box", "", false, false); err != nil {
		t.Fatal(err)
	}
	h := f.solHandler()
	dry := httptest.NewRequest("POST", "/_sol/actions/git.runner.grant", strings.NewReader(`{"name":"box","user":"raygent-box"}`))
	dry.Header.Set("Sol-Self", "1")
	dry.Header.Set("Sol-Dry-Run", "1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, dry)
	if w.Code != 200 || len(f.tokens(owner())) != 0 {
		t.Fatal("runner dry run")
	}
	v, err := f.adminCommand("runner-grant", []string{"-name", "box", "-user", "raygent-box"})
	if err != nil {
		t.Fatal(err)
	}
	pass := v.(map[string]string)["token"]
	if _, ok := f.runnerPrincipal("raygent-box", pass, "box"); !ok {
		t.Fatal("grant unavailable")
	}
	if _, ok := f.runnerPrincipal("raygent-other", pass, "box"); ok {
		t.Fatal("wrong identity")
	}
	if _, ok := f.checkToken("raygent-box", "rbx_"+strings.TrimPrefix(pass, "rbg_")); ok {
		t.Fatal("converted to web token")
	}
	now := f.now()
	f.now = func() time.Time { return now.AddDate(0, 0, 8) }
	if _, ok := f.runnerPrincipal("raygent-box", pass, "box"); ok {
		t.Fatal("expired token")
	}
}
