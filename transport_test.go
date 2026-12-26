package main

import (
	"bufio"
	"errors"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

// TestMain lets the test binary act as git-remote-sol, so git runs the real helper code
// against the in-memory Sol network served over HTTP.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == helperName {
		os.Exit(helperMain(os.Args[1:]))
	}
	if len(os.Args) > 1 && os.Args[1] == hookArg {
		os.Exit(preReceive(os.Getenv("RITBOX_POLICY"), os.Stdin, os.Stderr))
	}
	os.Exit(m.Run())
}

// world is two synthetic Sol nodes of one person (home serves ritbox, laptop clones), a paired
// contact and a stranger, all fake identities on a memsol network.
type world struct {
	t                   *testing.T
	n                   *memsol.Network
	api                 string
	apv, eve, mallory   *memsol.Person
	home, laptop        *memsol.Device
	repos, bin, homeDir string
	h                   http.Handler
	f                   *Forge
	// cutWrite and cutRead, when positive, drop a stream after that many bytes from the
	// server (fetch) or to the server (push).
	cutWrite, cutRead atomic.Int64
}

func newWorld(t *testing.T) *world {
	w := &world{t: t, n: memsol.New(), repos: t.TempDir(), bin: t.TempDir(), homeDir: t.TempDir()}
	w.apv = w.n.AddPerson("apv")
	w.home = w.apv.Devices[0]
	w.laptop = w.apv.AddDevice("laptop", false)
	w.eve = w.n.AddPerson("eve")
	w.n.Pair(w.apv, w.eve)
	w.mallory = w.n.AddPerson("mallory")
	s := testForge(t)
	w.f, w.repos = s, s.repos
	w.h = s.solHandler()
	ctx := t.Context()
	w.apv.OnDial(appID, func(c net.Conn, who sol.Caller, path string) {
		if n := w.cutWrite.Load(); n > 0 {
			c = &cutConn{Conn: c, write: n}
		}
		if n := w.cutRead.Load(); n > 0 {
			c = &cutConn{Conn: c, read: n}
		}
		s.serveStream(ctx, c, who, path)
	})
	srv := httptest.NewServer(memsol.NewServer(w.n))
	t.Cleanup(srv.Close)
	w.api = srv.URL
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(exe, filepath.Join(w.bin, helperName)); err != nil {
		t.Fatal(err)
	}
	return w
}

// cutConn fails the stream after a byte budget, like a dropped link mid-transfer.
type cutConn struct {
	net.Conn
	write, read int64
}

func (c *cutConn) Write(p []byte) (int, error) {
	if c.write > 0 {
		if int64(len(p)) >= c.write {
			c.Conn.Close()
			return 0, errors.New("cut")
		}
		c.write -= int64(len(p))
	}
	return c.Conn.Write(p)
}

func (c *cutConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if c.read > 0 {
		if int64(n) >= c.read {
			c.Conn.Close()
			return 0, errors.New("cut")
		}
		c.read -= int64(n)
	}
	return n, err
}

// url is the remote of a repository on apv's home device.
func (w *world) url(name string) string {
	return "sol://" + w.apv.ID + "/" + w.home.ID + "/" + name
}

// git runs system git in dir as the given Sol client (nil: no Sol access at all).
func (w *world) git(as *memsol.Client, dir string, args ...string) (string, error) {
	w.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + w.bin + string(os.PathListSeparator) + os.Getenv("PATH"), "HOME=" + w.homeDir,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.invalid",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.invalid"}
	if as != nil {
		cmd.Env = append(cmd.Env, "SOL_API="+w.api, "SOL_APP_TOKEN="+as.Token())
	}
	b, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(b)), err
}

func (w *world) must(as *memsol.Client, dir string, args ...string) string {
	w.t.Helper()
	out, err := w.git(as, dir, args...)
	if err != nil {
		w.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return out
}

// create makes an empty repository through the owner-only action.
func (w *world) create(name string) string {
	w.t.Helper()
	req := httptest.NewRequest("POST", "/_sol/actions/git.create", strings.NewReader(`{"name":"`+name+`"}`))
	req.Header.Set("Sol-Self", "1")
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		w.t.Fatalf("create %d %s", rec.Code, rec.Body)
	}
	return filepath.Join(w.repos, name+".git")
}

// seed is a local working repo pushed straight into the bare repo (setup, not over Sol).
func (w *world) seed(bare string) string {
	work := w.t.TempDir()
	w.must(nil, work, "init", "-q", "-b", "main")
	w.commit(work, "a.txt", "one\n")
	w.must(nil, work, "push", "-q", bare, "main")
	return work
}

func (w *world) commit(dir, file, body string) string {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o600); err != nil {
		w.t.Fatal(err)
	}
	w.must(nil, dir, "add", file)
	w.must(nil, dir, "commit", "-q", "-m", "change "+file)
	return w.must(nil, dir, "rev-parse", "HEAD")
}

// noise is incompressible synthetic data, big enough that a pack spans many writes.
func noise(n int) string {
	r := rand.New(rand.NewChaCha8([32]byte{1}))
	b := make([]byte, n)
	for i := range b {
		b[i] = byte('a' + r.IntN(26))
	}
	return string(b)
}

func TestCloneFetchOverSol(t *testing.T) {
	w := newWorld(t)
	bare := w.create("demo")
	work := w.seed(bare)
	first := w.must(nil, work, "rev-parse", "HEAD")
	laptop := w.laptop.Client(appID)

	top := t.TempDir()
	w.must(laptop, top, "clone", "-q", w.url("demo"), "clone")
	clone := filepath.Join(top, "clone")
	if got := w.must(nil, clone, "rev-parse", "HEAD"); got != first {
		t.Fatalf("cloned HEAD %s, want %s", got, first)
	}
	if b, _ := os.ReadFile(filepath.Join(clone, "a.txt")); string(b) != "one\n" {
		t.Fatalf("cloned file %q", b)
	}
	if out := w.must(laptop, clone, "ls-remote", "origin"); !strings.Contains(out, first+"\trefs/heads/main") {
		t.Fatalf("ls-remote: %s", out)
	}

	second := w.commit(work, "b.txt", "two\n")
	w.must(nil, work, "tag", "v1")
	w.must(nil, work, "push", "-q", bare, "main", "v1")
	w.must(laptop, clone, "fetch", "-q", "--tags", "origin")
	if got := w.must(nil, clone, "rev-parse", "origin/main"); got != second {
		t.Fatalf("fetched %s, want %s", got, second)
	}
	if got := w.must(nil, clone, "rev-parse", "v1^{commit}"); got != second {
		t.Fatalf("fetched tag at %s", got)
	}
	if got := w.must(nil, clone, "rev-parse", "origin/main^"); got != first {
		t.Fatalf("history lost: parent %s", got)
	}
	w.must(nil, clone, "fsck", "--strict", "--no-progress")
	if got := w.must(nil, bare, "rev-parse", "main"); got != second {
		t.Fatalf("server main moved to %s", got)
	}
}

func TestStreamAccessDenied(t *testing.T) {
	w := newWorld(t)
	bare := w.create("demo")
	w.seed(bare)
	before := w.must(nil, bare, "for-each-ref")

	for _, c := range []struct {
		name string
		as   *memsol.Client
		repo string
		want string
	}{
		{"contact", w.eve.Client(appID), "demo", "owner only"},
		{"stranger", w.mallory.Client(appID), "demo", "unknown person"},
		{"missing repo", w.laptop.Client(appID), "missing", "unknown repository"},
		{"no token", nil, "demo", "SOL_API is not set"},
	} {
		top := t.TempDir()
		out, err := w.git(c.as, top, "clone", "-q", w.url(c.repo), "clone")
		if err == nil || !strings.Contains(out, c.want) {
			t.Errorf("%s: err %v, output %q, want %q", c.name, err, out, c.want)
		}
		if _, err := os.Stat(filepath.Join(top, "clone")); !os.IsNotExist(err) {
			t.Errorf("%s: failed clone left a directory", c.name)
		}
	}
	if after := w.must(nil, bare, "for-each-ref"); after != before {
		t.Fatalf("refs changed:\n%s\n%s", before, after)
	}
}

func TestStreamPaths(t *testing.T) {
	s := testForge(t)
	dir := s.repos
	if err := os.Mkdir(filepath.Join(dir, "demo.git"), 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "link.git")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "file.git"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	self := sol.Caller{Person: "p", Device: "d", Self: true}
	if _, got, svc, _, _, err := s.open(self, "/git/upload-pack/demo"); err != nil || got != filepath.Join(dir, "demo.git") || svc != "upload-pack" {
		t.Fatalf("open demo: %q %q %v", got, svc, err)
	}
	for path, code := range map[string]string{
		"/git/upload-pack/../demo":   "bad_request",
		"/git/upload-pack/demo.git":  "bad_request",
		"/git/upload-pack/a/b":       "bad_request",
		"/git/upload-pack/":          "bad_request",
		"/git/upload-pack/link":      "not_found",
		"/git/upload-pack/file":      "not_found",
		"/git/upload-archive/demo":   "not_found",
		"/git/--upload-pack=sh/demo": "not_found",
		"/git/upload-pack":           "not_found",
		"/other/upload-pack/demo":    "not_found",
	} {
		if _, _, _, _, _, err := s.open(self, path); err == nil || err.Code != code {
			t.Errorf("%s: %v, want %s", path, err, code)
		}
	}
	if _, _, svc, _, _, err := s.open(self, "/git/receive-pack/demo"); err != nil || svc != "receive-pack" {
		t.Fatalf("owner push: %q %v", svc, err)
	}
	for _, path := range []string{"/git/upload-pack/demo", "/git/receive-pack/demo"} {
		if _, _, _, _, _, err := s.open(sol.Caller{Person: "p", Device: "d"}, path); err == nil || err.Code != "forbidden" {
			t.Fatalf("contact %s: %v", path, err)
		}
	}
	agent := sol.Caller{Person: "p", Device: "d", Agent: "k1", Self: true}
	if _, _, _, _, _, err := s.open(agent, "/git/upload-pack/demo"); err != nil {
		t.Fatalf("agent fetch: %v", err)
	}
	if _, _, _, _, _, err := s.open(agent, "/git/receive-pack/demo"); err == nil || err.Code != "forbidden" {
		t.Fatalf("agent push: %v", err)
	}
}

// TestStreamUpgrade drives the production path: the daemon's "Upgrade: sol-stream" request on
// the app socket, with caller headers.
func TestStreamUpgrade(t *testing.T) {
	w := newWorld(t)
	bare := w.create("demo")
	work := w.seed(bare)
	head := w.must(nil, work, "rev-parse", "HEAD")
	srv := httptest.NewServer(w.h)
	t.Cleanup(srv.Close)

	dial := func(self bool, upgrade bool) (*bufio.Reader, net.Conn, string) {
		conn, err := net.Dial("tcp", srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		req := "GET /git/upload-pack/demo HTTP/1.1\r\nHost: app\r\nSol-Person: p\r\nSol-Device: d\r\n"
		if upgrade {
			req += "Connection: Upgrade\r\nUpgrade: sol-stream\r\n"
		}
		if self {
			req += "Sol-Self: 1\r\n"
		}
		if _, err := conn.Write([]byte(req + "\r\n")); err != nil {
			t.Fatal(err)
		}
		br := bufio.NewReader(conn)
		status, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		return br, conn, status
	}
	if _, _, status := dial(false, true); !strings.Contains(status, " 403 ") {
		t.Fatalf("contact got %q", status)
	}
	if _, _, status := dial(true, false); !strings.Contains(status, " 400 ") {
		t.Fatalf("plain request got %q", status)
	}
	br, conn, status := dial(true, true)
	if !strings.Contains(status, " 101 ") {
		t.Fatalf("owner got %q", status)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil || line == "\r\n" {
			break
		}
	}
	first, err := br.ReadString('\n')
	if err != nil || !strings.HasPrefix(first[4:], head+" ") {
		t.Fatalf("advertisement %q %v", first, err)
	}
	if _, err := conn.Write([]byte("0000")); err != nil {
		t.Fatal(err)
	}
	if _, err := br.ReadString(0); err == nil {
		t.Fatal("stream stayed open after flush")
	}
}

func TestInterruptedFetchKeepsRefs(t *testing.T) {
	w := newWorld(t)
	bare := w.create("demo")
	work := w.seed(bare)
	first := w.must(nil, work, "rev-parse", "HEAD")
	laptop := w.laptop.Client(appID)
	top := t.TempDir()
	w.must(laptop, top, "clone", "-q", w.url("demo"), "clone")
	clone := filepath.Join(top, "clone")

	big := w.commit(work, "big.txt", noise(512<<10))
	w.must(nil, work, "push", "-q", bare, "main")
	w.cutWrite.Store(32 << 10)
	if out, err := w.git(laptop, clone, "fetch", "-q", "origin"); err == nil {
		t.Fatalf("interrupted fetch succeeded: %s", out)
	}
	if got := w.must(nil, clone, "rev-parse", "origin/main"); got != first {
		t.Fatalf("interrupted fetch moved origin/main to %s", got)
	}
	w.must(nil, clone, "fsck", "--strict", "--no-progress")
	if got := w.must(nil, bare, "rev-parse", "main"); got != big {
		t.Fatalf("server main %s", got)
	}
	w.must(nil, bare, "fsck", "--strict", "--no-progress")

	w.cutWrite.Store(0)
	w.must(laptop, clone, "fetch", "-q", "origin")
	if got := w.must(nil, clone, "rev-parse", "origin/main"); got != big {
		t.Fatalf("retry fetched %s", got)
	}
	w.must(nil, clone, "fsck", "--strict", "--no-progress")
}

func TestParseRemote(t *testing.T) {
	id := strings.Repeat("a", 52)
	dev := strings.Repeat("b", 52)
	for raw, want := range map[string]target{
		"sol://" + id + "/demo":            {person: id, repo: "demo"},
		"sol://" + id + "/demo.git":        {person: id, repo: "demo"},
		"sol://" + id + "/" + dev + "/x.y": {person: id, device: dev, repo: "x.y"},
	} {
		if got, err := parseRemote(raw); err != nil || got != want {
			t.Errorf("%s: %+v %v", raw, got, err)
		}
	}
	for _, raw := range []string{
		"sol://" + id + "/../demo", "sol://" + id, "sol://" + id + "/a/b/c", "sol://short/demo",
		"sol://u@" + id + "/demo", "sol://" + id + ":1/demo", "sol://" + id + "/demo?x=1",
		"https://" + id + "/demo", "sol://" + id + "/-demo", "sol://" + id + "/demo.git.git",
	} {
		if _, err := parseRemote(raw); err == nil {
			t.Errorf("%s accepted", raw)
		}
	}
}

// branches reads the server's branches through the owner-only action.
func (w *world) branches(name string) string {
	w.t.Helper()
	req := httptest.NewRequest("POST", "/_sol/actions/git.branches", strings.NewReader(`{"name":"`+name+`"}`))
	req.Header.Set("Sol-Self", "1")
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		w.t.Fatalf("branches %d %s", rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func (w *world) cloneDemo() (bare, clone, first string) {
	w.t.Helper()
	bare = w.create("demo")
	work := w.seed(bare)
	first = w.must(nil, work, "rev-parse", "HEAD")
	top := w.t.TempDir()
	w.must(w.laptop.Client(appID), top, "clone", "-q", w.url("demo"), "clone")
	return bare, filepath.Join(top, "clone"), first
}

func TestPushOverSol(t *testing.T) {
	w := newWorld(t)
	bare, clone, first := w.cloneDemo()
	laptop := w.laptop.Client(appID)

	pushed := w.commit(clone, "c.txt", "three\n")
	w.must(laptop, clone, "push", "-q", "origin", "main")
	if got := w.must(nil, bare, "rev-parse", "main"); got != pushed {
		t.Fatalf("server main %s, want %s", got, pushed)
	}
	if got := w.must(nil, bare, "rev-parse", "main^"); got != first {
		t.Fatalf("history lost: parent %s", got)
	}
	if !strings.Contains(w.branches("demo"), pushed) {
		t.Fatalf("branches action: %s", w.branches("demo"))
	}

	w.commit(clone, "d.txt", "four\n")
	w.must(laptop, clone, "push", "-q", "--dry-run", "origin", "main")
	if got := w.must(nil, bare, "rev-parse", "main"); got != pushed {
		t.Fatalf("dry-run push moved main to %s", got)
	}

	w.must(nil, clone, "switch", "-q", "-c", "topic")
	topic := w.commit(clone, "e.txt", "five\n")
	w.must(laptop, clone, "push", "-q", "origin", "topic", "main")
	if b := w.branches("demo"); !strings.Contains(b, `"topic":"`+topic) {
		t.Fatalf("new branch missing: %s", b)
	}
	main := w.must(nil, bare, "rev-parse", "main")

	w.must(nil, clone, "switch", "-q", "main")
	w.must(nil, clone, "reset", "-q", "--hard", first)
	w.commit(clone, "f.txt", "rewrite\n")
	if out, err := w.git(laptop, clone, "push", "-q", "--force", "origin", "main"); err == nil {
		t.Fatalf("force push accepted: %s", out)
	}
	if out, err := w.git(laptop, clone, "push", "-q", "origin", ":topic"); err == nil {
		t.Fatalf("branch delete accepted: %s", out)
	}
	if got := w.must(nil, bare, "rev-parse", "main"); got != main {
		t.Fatalf("force push rewrote main to %s", got)
	}
	if got := w.must(nil, bare, "rev-parse", "topic"); got != topic {
		t.Fatalf("topic is %s", got)
	}
	w.must(nil, bare, "fsck", "--strict", "--no-progress")
}

func TestPushDenied(t *testing.T) {
	w := newWorld(t)
	bare, clone, _ := w.cloneDemo()
	w.commit(clone, "c.txt", "three\n")
	before := w.must(nil, bare, "for-each-ref")
	for name, c := range map[string]struct {
		as   *memsol.Client
		want string
	}{
		"contact":  {w.eve.Client(appID), "owner only"},
		"stranger": {w.mallory.Client(appID), "unknown person"},
		"agent":    {w.laptop.Client(appID).AsAgent("k1"), "agents may not push"},
	} {
		out, err := w.git(c.as, clone, "push", "-q", "origin", "main")
		if err == nil || !strings.Contains(out, c.want) {
			t.Errorf("%s: err %v, output %q, want %q", name, err, out, c.want)
		}
	}
	if after := w.must(nil, bare, "for-each-ref"); after != before {
		t.Fatalf("refs changed:\n%s\n%s", before, after)
	}
	// An agent of mine may still read.
	w.must(w.laptop.Client(appID).AsAgent("k1"), clone, "fetch", "-q", "origin")
}

func TestInterruptedPushKeepsRefs(t *testing.T) {
	w := newWorld(t)
	bare, clone, first := w.cloneDemo()
	laptop := w.laptop.Client(appID)
	big := w.commit(clone, "big.txt", noise(512<<10))

	w.cutRead.Store(32 << 10)
	if out, err := w.git(laptop, clone, "push", "-q", "origin", "main"); err == nil {
		t.Fatalf("interrupted push succeeded: %s", out)
	}
	// A client sees the disconnect before the server finishes consuming EOF.
	// Wait for receive-pack and its quarantine cleanup before inspecting disk.
	w.f.writes.Lock()
	w.f.writes.Unlock()
	if got := w.must(nil, bare, "rev-parse", "main"); got != first {
		t.Fatalf("interrupted push moved main to %s", got)
	}
	if out, err := w.git(nil, bare, "cat-file", "-e", big); err == nil {
		t.Fatalf("partial push left the commit: %s", out)
	}
	w.must(nil, bare, "fsck", "--strict", "--no-progress")
	objects, err := os.ReadDir(filepath.Join(bare, "objects"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range objects {
		if strings.Contains(e.Name(), "incoming") {
			t.Fatalf("quarantine left behind: %s", e.Name())
		}
	}

	w.cutRead.Store(0)
	w.must(laptop, clone, "push", "-q", "origin", "main")
	if got := w.must(nil, bare, "rev-parse", "main"); got != big {
		t.Fatalf("retry pushed %s", got)
	}
	w.must(nil, bare, "fsck", "--strict", "--no-progress")
}
