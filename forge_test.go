package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/apv022/sol/sdk/go/sol"
)

// site is one forge behind its public listener, as people without Sol reach it.
type site struct {
	t   *testing.T
	f   *Forge
	srv *httptest.Server
	url string
}

func newSite(t *testing.T, f *Forge) *site {
	t.Helper()
	if f == nil {
		f = testForge(t)
	}
	srv := httptest.NewUnstartedServer(f.publicHandler())
	f.cfg.PublicURL = "http://" + srv.Listener.Addr().String()
	srv.Start()
	t.Cleanup(srv.Close)
	return &site{t: t, f: f, srv: srv, url: srv.URL}
}

// noUser is how Git reports a 401 when it has no credentials to offer.
const noUser = "could not read Username"

// cred is a user name and token; the zero cred is anonymous.
type cred struct{ user, token string }

// git runs the system git client with a clean environment. Credentials travel as an
// Authorization header, as a credential helper would send them.
func (s *site) git(c cred, dir string, args ...string) (string, error) {
	s.t.Helper()
	pre := []string{"-c", "user.name=Tester", "-c", "user.email=tester@example.invalid", "-c", "init.defaultBranch=main", "-c", "protocol.version=2"}
	if c.user != "" {
		auth := base64.StdEncoding.EncodeToString([]byte(c.user + ":" + c.token))
		pre = append(pre, "-c", "http.extraHeader=Authorization: Basic "+auth)
	}
	cmd := exec.Command("git", append(pre, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + s.t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=/bin/false"}
	b, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(b)), err
}

func (s *site) must(c cred, dir string, args ...string) string {
	s.t.Helper()
	out, err := s.git(c, dir, args...)
	if err != nil {
		s.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return out
}

func (s *site) mustFail(c cred, dir, want string, args ...string) {
	s.t.Helper()
	out, err := s.git(c, dir, args...)
	if err == nil || !strings.Contains(out, want) {
		s.t.Fatalf("git %v: want failure with %q, got %v\n%s", args, want, err, out)
	}
}

func (s *site) clone(c cred, repo string) string {
	s.t.Helper()
	top := s.t.TempDir()
	s.must(c, top, "clone", "--quiet", s.url+"/"+repo+".git", "w")
	return filepath.Join(top, "w")
}

func commitFile(t *testing.T, s *site, dir, name, body, msg string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	s.must(cred{}, dir, "add", name)
	s.must(cred{}, dir, "commit", "--quiet", "-m", msg)
	return s.must(cred{}, dir, "rev-parse", "HEAD")
}

// browser is a person using the web UI: a cookie jar and the forms' CSRF tokens.
type browser struct {
	s  *site
	hc *http.Client
}

func (s *site) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{s: s, hc: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

var csrfField = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

func (b *browser) get(path string) (int, string) {
	b.s.t.Helper()
	resp, err := b.hc.Get(b.s.url + path)
	if err != nil {
		b.s.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

// post submits a form found on page, with the CSRF token that page carries.
func (b *browser) post(page, action string, form url.Values) (int, string, string) {
	b.s.t.Helper()
	_, html := b.get(page)
	m := csrfField.FindStringSubmatch(html)
	if m == nil {
		b.s.t.Fatalf("no form on %s:\n%s", page, html)
	}
	form.Set("csrf", m[1])
	resp, err := b.hc.PostForm(b.s.url+action, form)
	if err != nil {
		b.s.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Location"), string(body)
}

func (b *browser) login(c cred) {
	b.s.t.Helper()
	code, loc, body := b.post("/-/login", "/-/login", url.Values{"user": {c.user}, "token": {c.token}, "next": {"/"}})
	if code != http.StatusSeeOther || loc != "/" {
		b.s.t.Fatalf("login %s: %d %s\n%s", c.user, code, loc, body)
	}
}

func ownerCred(t *testing.T, f *Forge) cred {
	t.Helper()
	tok, err := f.newToken(owner(), "", "test", true, nil, 30, false)
	if err != nil {
		t.Fatal(err)
	}
	return cred{f.ownerName(), tok}
}

func invitee(t *testing.T, f *Forge, repo string, role Role, name string) cred {
	t.Helper()
	code, err := f.invite(owner(), repo, role, "", 7, false)
	if err != nil {
		t.Fatal(err)
	}
	u, tok, err := f.acceptInvite(principal{}, code, name)
	if err != nil {
		t.Fatal(err)
	}
	return cred{u, tok}
}

// TestAcceptance is the brief's end-to-end path on disposable services: private repository,
// invited reader and writer, ordinary Git clients, protected branch, review and merge, a signed
// release, revocation, then backup, restore on a second node and a clone that matches.
func TestAcceptance(t *testing.T) {
	ctx := context.Background()
	s := newSite(t, nil)
	f := s.f
	own := ownerCred(t, f)

	// A new repository is private, with main protected.
	if err := f.createRepo(ctx, owner(), "demo", "acceptance", false, false); err != nil {
		t.Fatal(err)
	}
	if m := f.repoMeta("demo"); m.Public || len(m.Protected) == 0 || m.Approvals != 1 {
		t.Fatalf("defaults: %+v", m)
	}
	seed := s.clone(own, "demo")
	first := commitFile(t, s, seed, "README.md", "# Demo\n", "first")
	if err := os.MkdirAll(filepath.Join(seed, ".gitbox"), 0700); err != nil {
		t.Fatal(err)
	}
	recipe := `{"version":1,"steps":[{"kind":"verify-sha256","path":"README.md","sha256":"` + ciDigest("# Demo\n") + `"}]}`
	first = commitFile(t, s, seed, ciSpecPath, recipe, "test workflow")

	s.must(own, seed, "push", "--quiet", "origin", "main")

	// Private means invisible: anonymous and outsiders get the same answer as for nothing.
	anon := s.browser()
	if _, html := anon.get("/"); strings.Contains(html, "demo") {
		t.Fatal("anonymous home page shows a private repository")
	}
	for _, p := range []string{"/demo", "/nothing-here"} {
		if code, _ := anon.get(p); code != http.StatusUnauthorized {
			t.Fatalf("anonymous %s: %d", p, code)
		}
	}
	s.mustFail(cred{}, t.TempDir(), noUser, "clone", s.url+"/demo.git", "x")
	s.mustFail(cred{}, t.TempDir(), noUser, "clone", s.url+"/nothing-here.git", "x")
	reader := invitee(t, f, "demo", RoleRead, "rita")
	writer := invitee(t, f, "demo", RoleWrite, "wes")

	// The reader clones with plain Git and cannot push.
	rc := s.clone(reader, "demo")
	if got := s.must(reader, rc, "rev-parse", "HEAD"); got != first {
		t.Fatalf("reader clone at %s, want %s", got, first)
	}
	commitFile(t, s, rc, "r.txt", "r\n", "reader change")
	s.mustFail(reader, rc, "403", "push", "origin", "HEAD:refs/heads/reader")

	// The writer may push a topic branch but not main, and may not rewrite or delete.
	wc := s.clone(writer, "demo")
	topic := commitFile(t, s, wc, "feature.txt", "feature\n", "add feature")
	s.mustFail(writer, wc, "branch is protected", "push", "origin", "HEAD:main")
	s.must(writer, wc, "push", "--quiet", "origin", "HEAD:refs/heads/feature")
	s.must(writer, wc, "commit", "--quiet", "--amend", "-m", "rewritten")
	s.mustFail(writer, wc, "rejected", "push", "--force", "origin", "HEAD:refs/heads/feature")
	s.mustFail(writer, wc, "deleting refs is not allowed", "push", "origin", ":feature")
	s.must(writer, wc, "reset", "--quiet", "--hard", topic)
	if refsOf(t, f, "demo")["refs/heads/feature"] != topic {
		t.Fatal("feature branch moved")
	}

	// The writer opens a pull request in the web UI; the owner reviews and merges it there.
	wb := s.browser()
	wb.login(writer)
	code, loc, body := wb.post("/demo/pulls/new", "/demo/pulls/new", url.Values{"base": {"main"}, "head": {"feature"}, "title": {"Add feature"}, "body": {"Please merge."}})
	if code != http.StatusSeeOther || loc != "/demo/pulls/1" {
		t.Fatalf("open pull request: %d %s\n%s", code, loc, body)
	}
	if code, _, _ := wb.post("/demo/pulls/1", "/demo/pulls/1/review", url.Values{"verdict": {"approve"}}); code != http.StatusForbidden && code != http.StatusBadRequest {
		t.Fatalf("author approved their own pull request: %d", code)
	}
	if code, _, _ := wb.post("/demo/pulls/1", "/demo/pulls/1/merge", url.Values{"method": {"merge"}}); code < 400 {
		t.Fatalf("merge without approval: %d", code)
	}
	ob := s.browser()
	ob.login(own)
	if _, html := ob.get("/demo/pulls/1"); !strings.Contains(html, "add feature") || !strings.Contains(html, "&#43;feature") {
		t.Fatal("pull request page lacks the commit or the diff")
	}
	check := commitCheck{Commit: topic, Name: "build", Attempt: 1, State: "pending"}
	reporter := principal{Owner: true, Write: true, Via: "sol-action"}
	if err := f.reportCheck(ctx, principal{Owner: true, Agent: true, Via: "sol-action"}, "demo", check, false); errCode(err) != "forbidden" {
		t.Fatalf("agent reported check: %v", err)
	}
	if err := f.reportCheck(ctx, reporter, "demo", check, true); err != nil {
		t.Fatal(err)
	}
	if rows, err := f.checksFor(reporter, "demo", topic); err != nil || len(rows) != 0 {
		t.Fatalf("dry run persisted: %v %v", rows, err)
	}
	postCheck := func(c commitCheck) int {
		b, _ := json.Marshal(map[string]any{"name": "demo", "check": c})
		req := httptest.NewRequest("POST", "/_sol/actions/git.checks.report", bytes.NewReader(b))
		req.Header.Set("Sol-Self", "1")
		w := httptest.NewRecorder()
		f.solHandler().ServeHTTP(w, req)
		return w.Code
	}
	if code := postCheck(check); code != 200 {
		t.Fatalf("pending check: %d", code)
	}
	pending := check
	check.State, check.Summary = "success", "result <b>ready</b>"
	if code := postCheck(check); code != 200 {
		t.Fatalf("successful check: %d", code)
	}
	if code := postCheck(check); code != 200 {
		t.Fatalf("idempotent check: %d", code)
	}
	if code := postCheck(pending); code < 400 {
		t.Fatalf("old result accepted: %d", code)
	}
	if rows, err := f.checksFor(reporter, "demo", first); err != nil || len(rows) != 0 {
		t.Fatalf("status leaked onto another commit: %v %v", rows, err)
	}
	if _, err := f.checksFor(principal{}, "demo", topic); errCode(err) != "not_found" {
		t.Fatalf("private checks visible: %v", err)
	}
	if _, page := ob.get("/demo/pulls/1"); !strings.Contains(page, "Commit checks") || !strings.Contains(page, "result &lt;b&gt;ready&lt;/b&gt;") {
		t.Fatal("PR lacks escaped check result")
	}
	if code, _, body := ob.post("/demo/pulls/1", "/demo/pulls/1/review", url.Values{"verdict": {"approve"}, "body": {"Looks good."}}); code != http.StatusSeeOther {
		t.Fatalf("review: %d\n%s", code, body)
	}
	// An owner opt-in must reject manual check metadata and direct pushes.
	if err := f.setRequiredCI(reporter, "demo", true, ciRequirements{}, true); err != nil || f.repoMeta("demo").RequireCI {
		t.Fatalf("CI rule dry run: %v", err)
	}
	if err := f.setRequiredCI(principal{Owner: true, Agent: true, Via: "sol-action"}, "demo", true, ciRequirements{}, false); errCode(err) != "forbidden" {
		t.Fatalf("agent changed CI rule: %v", err)
	}
	if err := f.setRequiredCI(reporter, "demo", true, ciRequirements{}, false); err != nil {
		t.Fatal(err)
	}
	s.mustFail(own, wc, "branch is protected", "push", "origin", "HEAD:refs/heads/main")
	checkPage := func(want string) {
		t.Helper()
		code, body := wb.get("/demo/pulls/1")
		if code != 200 || !strings.Contains(body, "<strong>Required CI</strong> · "+want+"</p>") || strings.Contains(body, "private runner detail") {
			t.Fatalf("writer view of required CI: expected %s without logs, got HTTP %d", want, code)
		}
	}
	checkPage("missing")
	mergeBlocked := func() {
		t.Helper()
		if _, err := f.merge(ctx, owner(), "demo", 1, "fast-forward", false); errCode(err) != "conflict" {
			t.Fatalf("unchecked merge: %v", err)
		}
		if got := refsOf(t, f, "demo")["refs/heads/main"]; got != first {
			t.Fatalf("unchecked merge moved main: %q", got)
		}
	}
	mergeBlocked()
	token, err := f.ciGrant(owner(), "demo", false)
	if err != nil {
		t.Fatal(err)
	}
	run := func(id, head, result string) {
		t.Helper()
		if err := f.ciEnqueue(ctx, reporter, "demo", id, head, false); err != nil {
			t.Fatal(err)
		}
		job, err := f.ciWorker("demo", id, token, "claim", "", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if head == topic {
			if _, err := f.ciWorker("demo", id, token, "success", "", first, job.Workflow); errCode(err) != "conflict" {
				t.Fatalf("wrong head accepted: %v", err)
			}
		}
		if _, err := f.ciWorker("demo", id, token, result, "private runner detail", head, job.Workflow); err != nil {
			t.Fatal(err)
		}
	}
	run("old", first, "success")
	checkPage("missing")
	run("failed", topic, "failure")
	checkPage("failure")
	mergeBlocked()
	run("passed", topic, "success")
	checkPage("success")
	requireCompile := true
	if err := f.setRequiredCI(reporter, "demo", true, ciRequirements{RequireCompile: &requireCompile}, false); err != nil {
		t.Fatal(err)
	}
	checkPage("compile required")
	mergeBlocked()
	requireCompile = false
	if err := f.setRequiredCI(reporter, "demo", true, ciRequirements{RequireCompile: &requireCompile}, false); err != nil {
		t.Fatal(err)
	}
	checkPage("success")
	if err := f.ciEnqueue(ctx, reporter, "demo", "cancel", topic, false); err != nil {
		t.Fatal(err)
	}
	checkPage("queued")
	if err := f.ciCancel(reporter, "demo", "cancel", false); err != nil {
		t.Fatal(err)
	}
	checkPage("canceled")
	mergeBlocked()
	run("revoked", topic, "success")
	if err := f.ciRevoke(owner(), "demo", false); err != nil {
		t.Fatal(err)
	}
	checkPage("untrusted")
	mergeBlocked()
	token, err = f.ciGrant(owner(), "demo", false)
	if err != nil {
		t.Fatal(err)
	}
	run("current", topic, "success")
	checkPage("success")
	if code, _, body := ob.post("/demo/pulls/1", "/demo/pulls/1/merge", url.Values{"method": {"merge"}}); code != http.StatusSeeOther {
		t.Fatalf("merge: %d\n%s", code, body)
	}
	pr, _ := f.issue("demo", 1)
	if !pr.Pull.Merged || pr.Open {
		t.Fatalf("pull request after merge: %+v", pr.Pull)
	}
	s.must(writer, wc, "pull", "--quiet", "--no-rebase", "origin", "main")
	if !s.isAncestor(wc, topic, "origin/main") {
		t.Fatal("merged main lacks the feature commit")
	}

	// A release: draft, file, publish, signed manifest; then it is fixed.
	if err := f.createRelease(ctx, owner(), "demo", "v0.1.0", "main", "First", "notes", false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.uploadAsset(owner(), "demo", "v0.1.0", "demo-linux-amd64", strings.NewReader("binary"), false); err != nil {
		t.Fatal(err)
	}
	if err := f.publishRelease(ctx, owner(), "demo", "v0.1.0", false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.uploadAsset(owner(), "demo", "v0.1.0", "late", strings.NewReader("x"), false); err == nil {
		t.Fatal("a published release took a new file")
	}
	rb := s.browser()
	rb.login(reader)
	_, man := rb.get("/demo/release/manifest?tag=v0.1.0")
	_, sig := rb.get("/demo/release/manifest.sig?tag=v0.1.0")
	pub, _ := f.publicKey()
	if err := verifyManifest(pub, strings.TrimSpace(sig), []byte(man)); err != nil {
		t.Fatalf("manifest signature: %v", err)
	}
	if !strings.Contains(man, sha256Hex("binary")) {
		t.Fatalf("manifest lacks the file hash:\n%s", man)
	}
	if _, dl := rb.get("/demo/release/download?tag=v0.1.0&name=demo-linux-amd64"); dl != "binary" {
		t.Fatalf("download: %q", dl)
	}
	s.must(writer, wc, "fetch", "--quiet", "--tags", "origin")
	s.must(writer, wc, "tag", "-f", "v0.1.0", first)
	s.mustFail(writer, wc, "tags cannot be moved", "push", "--force", "origin", "refs/tags/v0.1.0")

	// An interrupted push leaves every ref as it was.
	before := refsOf(t, f, "demo")
	s.interruptedPush(writer, "demo")
	if after := refsOf(t, f, "demo"); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("refs changed after an interrupted push:\n%v\n%v", before, after)
	}

	// Revoking takes effect at once, for Git and for the web.
	if err := f.setMember(owner(), "demo", "wes", RoleNone, false); err != nil {
		t.Fatal(err)
	}
	s.mustFail(writer, wc, "not found", "fetch", "origin")
	if code, _ := wb.get("/demo"); code != http.StatusNotFound {
		t.Fatalf("removed member still sees the repository: %d", code)
	}
	id, _, _ := splitSecret("rbx", reader.token)
	if err := f.revokeToken(owner(), id, false); err != nil {
		t.Fatal(err)
	}
	s.mustFail(reader, rc, noUser, "fetch", "origin")
	if code, _ := rb.get("/demo"); code != http.StatusUnauthorized {
		t.Fatalf("revoked token's session still works: %d", code)
	}

	// Backup, restore on a second node, and clone again.
	bk := filepath.Join(t.TempDir(), "backup.tar.gz")
	if _, err := f.backupFile(ctx, bk); err != nil {
		t.Fatal(err)
	}
	fh, err := os.Open(bk)
	if err != nil {
		t.Fatal(err)
	}
	f2, rep, err := restore(ctx, fh, filepath.Join(t.TempDir(), "node2"))
	fh.Close()
	if err != nil || !rep.OK() {
		t.Fatalf("restore: %v %+v", err, rep)
	}
	s2 := newSite(t, f2)
	c2 := s2.clone(own, "demo")
	if a, b := s.must(own, seed, "ls-remote", "origin"), s2.must(own, c2, "ls-remote", "origin"); a != b {
		t.Fatalf("refs differ after restore:\n%s\n---\n%s", a, b)
	}
	s.must(own, seed, "fetch", "--quiet", "origin")
	if a, b := s.must(own, seed, "log", "--format=%H", "origin/main"), s2.must(own, c2, "log", "--format=%H", "origin/main"); a != b {
		t.Fatalf("history differs after restore")
	}
	s2.mustFail(reader, t.TempDir(), noUser, "clone", s2.url+"/demo.git", "x")
	s2.mustFail(writer, t.TempDir(), "not found", "clone", s2.url+"/demo.git", "x")
	if rel, ok := f2.release("demo", "v0.1.0"); !ok || rel.Draft || len(rel.Assets) != 1 {
		t.Fatalf("release after restore: %+v", rel)
	}
	if pub2, _ := f2.publicKey(); pub2 != pub {
		t.Fatal("the release signing key changed in the restore")
	}
	if i, ok := f2.issue("demo", 1); !ok || !i.Pull.Merged || len(i.Pull.Reviews) != 1 {
		t.Fatalf("pull request after restore: %+v", i)
	}
}

func sha256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// solCallerFor is a contact with a well-formed Sol person ID derived from a short label.
func solCallerFor(label string) sol.Caller {
	id := strings.Repeat(strings.ToLower(label)+"a", 52)[:52]
	return sol.Caller{Person: strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' {
			return r
		}
		return 'a'
	}, id), Device: strings.Repeat("d", 52)}
}

func (s *site) isAncestor(dir, a, b string) bool {
	_, err := s.git(cred{}, dir, "merge-base", "--is-ancestor", a, b)
	return err == nil
}

func refsOf(t *testing.T, f *Forge, repo string) map[string]string {
	t.Helper()
	dir, err := f.repoDir(repo)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := allRefs(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

// interruptedPush sends a receive-pack request whose pack stops halfway.
func (s *site) interruptedPush(c cred, repo string) {
	s.t.Helper()
	dir, _ := s.f.repoDir(repo)
	head := refsOf(s.t, s.f, repo)["refs/heads/feature"]
	cmd := exec.Command("git", "pack-objects", "--stdout", "--revs")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(head + "\n")
	pack, err := cmd.Output()
	if err != nil {
		s.t.Fatal(err)
	}
	line := fmt.Sprintf("%s %s refs/heads/cut\x00report-status\n", strings.Repeat("0", 40), head)
	var body bytes.Buffer
	fmt.Fprintf(&body, "%04x%s0000", len(line)+4, line)
	body.Write(pack[:len(pack)/2])
	req, _ := http.NewRequest("POST", s.url+"/"+repo+".git/git-receive-pack", &body)
	req.SetBasicAuth(c.user, c.token)
	req.Header.Set("Content-Type", "application/x-git-receive-pack-request")
	resp, err := http.DefaultClient.Do(req)
	if err == nil {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	if _, ok := refsOf(s.t, s.f, repo)["refs/heads/cut"]; ok {
		s.t.Fatal("a cut push created a ref")
	}
}

// TestPublicRepository: a public repository serves plain HTTPS readers with no account and no
// Sol, and still takes pushes only from members.
func TestPublicRepository(t *testing.T) {
	ctx := context.Background()
	s := newSite(t, nil)
	own := ownerCred(t, s.f)
	if err := s.f.createRepo(ctx, owner(), "pub", "", true, false); err != nil {
		t.Fatal(err)
	}
	if err := s.f.createRepo(ctx, owner(), "secret", "", false, false); err != nil {
		t.Fatal(err)
	}
	w := s.clone(own, "pub")
	id := commitFile(t, s, w, "README.md", "# hello\n\n<img src=unsafe>\n", "hello")
	s.must(own, w, "push", "--quiet", "origin", "main")

	c := s.clone(cred{}, "pub")
	if got := s.must(cred{}, c, "rev-parse", "HEAD"); got != id {
		t.Fatal("anonymous clone differs")
	}
	commitFile(t, s, c, "x", "x", "anon")
	s.mustFail(cred{}, c, noUser, "push", "origin", "HEAD:refs/heads/anon")
	b := s.browser()
	for path, want := range map[string]string{
		"/":                                 "pub",
		"/pub":                              "<h3>hello</h3>",
		"/pub/blob?ref=main&path=README.md": "hello",
		"/pub/commits":                      "hello",
		"/pub/commit/" + id:                 "&#43;# hello",
		"/pub/branches":                     "main",
	} {
		code, html := b.get(path)
		if code != 200 || !strings.Contains(html, want) {
			t.Fatalf("%s: %d, want %q\n%s", path, code, want, html)
		}
	}
	if _, page := b.get("/pub"); strings.Contains(page, "<img src=unsafe>") || !strings.Contains(page, "&lt;img src=unsafe&gt;") {
		t.Fatal("README HTML was not displayed as escaped text")
	}
	if _, html := b.get("/?q=e"); strings.Contains(html, "secret") {
		t.Fatal("search shows a private repository")
	}
	resp, err := http.Get(s.url + "/pub/archive?ref=main")
	if err != nil || resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/gzip" {
		t.Fatalf("archive: %v %v", err, resp)
	}
	resp.Body.Close()
	// Sol caller headers mean nothing on the public listener.
	req, _ := http.NewRequest("GET", s.url+"/secret", nil)
	req.Header.Set("Sol-Self", "1")
	req.Header.Set("Sol-Person", "x")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("Sol-Self on the public listener: %v %v", err, resp.StatusCode)
	}
	resp.Body.Close()
}

// TestForkPullRequest: a signed-in reader forks a public repository, pushes to the fork and
// opens a pull request into the original, which a writer there merges.
func TestForkPullRequest(t *testing.T) {
	ctx := context.Background()
	s := newSite(t, nil)
	f := s.f
	own := ownerCred(t, f)
	if err := f.createRepo(ctx, owner(), "up", "", true, false); err != nil {
		t.Fatal(err)
	}
	yes, zero := true, 0
	if err := f.setRepo(ctx, owner(), "up", repoSettings{Forks: &yes, Approvals: &zero}, false); err != nil {
		t.Fatal(err)
	}
	w := s.clone(own, "up")
	commitFile(t, s, w, "a", "a\n", "base")
	s.must(own, w, "push", "--quiet", "origin", "main")

	// A contributor with an account but no role in "up" (here: invited to another repository).
	if err := f.createRepo(ctx, owner(), "scratch", "", false, false); err != nil {
		t.Fatal(err)
	}
	contrib := invitee(t, f, "scratch", RoleRead, "cora")
	cp := principal{User: "cora", Write: true}
	if err := f.fork(ctx, cp, "up", "cora-up", false); err != nil {
		t.Fatal(err)
	}
	fc := s.clone(contrib, "cora-up")
	fix := commitFile(t, s, fc, "fix", "fix\n", "contributed fix")
	s.must(contrib, fc, "push", "--quiet", "origin", "HEAD:refs/heads/fix")
	s.mustFail(contrib, fc, "403", "push", s.url+"/up.git", "HEAD:refs/heads/direct")
	n, err := f.createPull(ctx, cp, "up", "main", "cora-up", "fix", "A fix", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.merge(ctx, cp, "up", n, "merge", false); err == nil {
		t.Fatal("a reader merged")
	}
	if _, err := f.merge(ctx, owner(), "up", n, "fast-forward", false); err != nil {
		t.Fatal(err)
	}
	if got := refsOf(t, f, "up")["refs/heads/main"]; got != fix {
		t.Fatalf("main after fast-forward is %s, want %s", got, fix)
	}
}

// TestMirrorAndMetadataImport mirrors a repository by path and copies issues, pull requests
// and releases from a GitHub-shaped API served locally.
func TestMirrorAndMetadataImport(t *testing.T) {
	ctx := context.Background()
	s := newSite(t, nil)
	f := s.f
	own := ownerCred(t, f)
	src := t.TempDir()
	s.must(cred{}, src, "init", "--quiet")
	if err := os.MkdirAll(filepath.Join(src, ".github", "workflows"), 0700); err != nil {
		t.Fatal(err)
	}
	base := commitFile(t, s, src, ".github/workflows/fixture.yml", "name: data-only\n", "one")
	s.must(cred{}, src, "tag", "v1")
	s.must(cred{}, src, "checkout", "--quiet", "-b", "topic")
	head := commitFile(t, s, src, "b", "b\n", "two")
	s.must(cred{}, src, "update-ref", "refs/pull/2/head", head)
	s.must(cred{}, src, "checkout", "--quiet", "main")

	sourceRefs, err := allRefs(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.importMirror(ctx, owner(), "imp", src, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repoDir("imp"); err == nil {
		t.Fatal("mirror dry run created repository")
	}
	if err := f.importMirror(ctx, owner(), "imp", src, false); err != nil {
		t.Fatal(err)
	}
	m := refsOf(t, f, "imp")
	if !maps.Equal(m, sourceRefs) {
		t.Fatalf("exact refs mismatch: %v != %v", m, sourceRefs)
	}
	if m["refs/heads/main"] != base || m["refs/tags/v1"] != base || m["refs/pull/2/head"] != head {
		t.Fatalf("mirror refs: %v", m)
	}
	w := s.clone(own, "imp")
	commitFile(t, s, w, "c", "c", "local")
	s.mustFail(own, w, "read-only mirror", "push", "origin", "HEAD:refs/heads/x")

	var broken atomic.Bool
	var reviewBroken atomic.Bool
	var api *httptest.Server
	api = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		j := func(v any) { json.NewEncoder(w).Encode(v) }
		switch {
		case r.URL.Path == "/repos/o/r/issues" && r.URL.Query().Get("page") == "1":
			j([]map[string]any{
				{"number": 1, "title": "Bug", "body": "it breaks", "state": "open", "user": map[string]string{"login": "ann"}, "comments": 1, "html_url": "https://example.invalid/o/r/issues/1", "created_at": "2026-01-01T00:00:00Z", "updated_at": "2026-01-01T00:00:00Z"},
				{"number": 2, "title": "Topic", "state": "closed", "user": map[string]string{"login": "bob"}, "pull_request": map[string]any{}, "html_url": "https://example.invalid/o/r/pull/2", "created_at": "2026-01-02T00:00:00Z", "updated_at": "2026-01-02T00:00:00Z"},
			})
		case r.URL.Path == "/repos/o/r/issues":
			j([]any{})
		case r.URL.Path == "/repos/o/r/issues/1/comments":
			j([]map[string]any{{"body": "same here", "user": map[string]string{"login": "cy"}, "created_at": "2026-01-03T00:00:00Z"}})
		case r.URL.Path == "/repos/o/r/pulls/2":
			j(map[string]any{"merged": false, "base": map[string]string{"ref": "main"}, "head": map[string]string{"ref": "topic", "sha": head}})
		case r.URL.Path == "/repos/o/r/pulls/2/reviews":
			if reviewBroken.Load() {
				http.Error(w, "fixture failure", 503)
				return
			}
			j([]map[string]any{{"id": 10, "state": "APPROVED", "body": "LGTM", "commit_id": head, "submitted_at": "2026-01-03T00:00:00Z", "user": map[string]string{"login": "reviewer"}}, {"id": 11, "state": "PENDING"}})
		case r.URL.Path == "/repos/o/r/releases":
			j([]map[string]any{{"tag_name": "v1", "name": "One", "body": "first", "author": map[string]string{"login": "ann"}, "published_at": "2026-01-04T00:00:00Z", "created_at": "2026-01-04T00:00:00Z",
				"assets": []map[string]any{{"name": "tool.bin", "size": 4, "browser_download_url": api.URL + "/dl/tool.bin"}, {"name": "extra.bin", "size": 4, "browser_download_url": api.URL + "/dl/extra.bin"}}}})
		case r.URL.Path == "/dl/tool.bin":
			w.Write([]byte("tool"))
		case r.URL.Path == "/dl/extra.bin":
			if broken.Load() {
				w.Write([]byte("bad"))
			} else {
				w.Write([]byte("more"))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	srcMeta := metaSource{Kind: "github", API: api.URL, Repo: "o/r", Strict: true, DryRun: true}
	var preImport bytes.Buffer
	if _, err := f.backup(ctx, &preImport); err != nil {
		t.Fatal(err)
	}
	dry, err := f.importMeta(ctx, owner(), "imp", srcMeta)
	if err != nil || !dry.Ready || !dry.DryRun || dry.Assets != 2 || dry.HistoricalReviews != 1 {
		t.Fatalf("dry: %+v %v", dry, err)
	}
	assertClean := func() {
		t.Helper()
		if _, ok := f.issue("imp", 1); ok {
			t.Fatal("metadata changed before successful import")
		}
		if _, err := os.Stat(f.assetPath("imp", "v1", "tool.bin")); !os.IsNotExist(err) {
			t.Fatalf("asset stage leaked: %v", err)
		}
	}
	assertClean()
	srcMeta.DryRun = false
	broken.Store(true)
	bad, err := f.importMeta(ctx, owner(), "imp", srcMeta)
	if errCode(err) != "conflict" || bad.Ready || len(bad.Skipped) == 0 || bad.Assets != 1 {
		t.Fatalf("strict incomplete import: %+v %v", bad, err)
	}
	assertClean()
	prior, beforeVerify, err := restore(ctx, bytes.NewReader(preImport.Bytes()), filepath.Join(t.TempDir(), "before"))
	if err != nil || beforeVerify == nil || !beforeVerify.OK() || !maps.Equal(refsOf(t, prior, "imp"), sourceRefs) {
		t.Fatalf("pre-import restore: %v", err)
	}
	if _, ok := prior.issue("imp", 1); ok {
		t.Fatal("pre-import restore has metadata")
	}
	broken.Store(false)
	reviewBroken.Store(true)
	reviewFailure, err := f.importMeta(ctx, owner(), "imp", srcMeta)
	if errCode(err) != "conflict" || reviewFailure.Ready || len(reviewFailure.Skipped) == 0 {
		t.Fatalf("strict review failure: %+v %v", reviewFailure, err)
	}
	assertClean()
	reviewBroken.Store(false)
	rep, err := f.importMeta(ctx, owner(), "imp", srcMeta)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Issues != 1 || rep.Pulls != 1 || rep.Comments != 1 || rep.Releases != 1 || rep.Assets != 2 || rep.PullHeads != 1 || rep.HistoricalReviews != 1 {
		t.Fatalf("report: %+v", rep)
	}
	i, _ := f.issue("imp", 1)
	if i.Author != "github:ann" || len(i.Comments) != 1 || i.Imported == "" {
		t.Fatalf("issue: %+v", i)
	}
	rel, _ := f.release("imp", "v1")
	if rel.Draft || rel.Commit != base || rel.Assets[0].SHA256 != sha256Hex("tool") {
		t.Fatalf("release: %+v", rel)
	}
	pr, ok := f.issue("imp", 2)
	if !ok || pr.Pull == nil || pr.Pull.HeadSHA != head || len(pr.Pull.Reviews) != 0 || len(pr.Pull.HistoricalReviews) != 1 || pr.Pull.HistoricalReviews[0].Author != "github:reviewer" || pr.Pull.HistoricalReviews[0].Commit != head {
		t.Fatal("PR or explicit review-coverage warning missing")
	}
	if approvals, changes := f.approvalsFor(pr, "imp"); approvals != 0 || changes {
		t.Fatal("source verdict gained local merge authority")
	}
	if f.repoMeta("imp").Public || f.repoMeta("imp").Mirror == "" {
		t.Fatal("import changed default-private/mirror policy")
	}
	if code, _ := s.browser().get("/imp"); code != http.StatusUnauthorized {
		t.Fatalf("private repository exposed: %d", code)
	}
	if _, err := f.uploadAsset(owner(), "imp", "v1", "late.bin", strings.NewReader("x"), false); err == nil {
		t.Fatal("imported published release was mutable")
	}
	var after bytes.Buffer
	if _, err := f.backup(ctx, &after); err != nil {
		t.Fatal(err)
	}
	copy, ver, err := restore(ctx, bytes.NewReader(after.Bytes()), filepath.Join(t.TempDir(), "after"))
	if err != nil || ver == nil || !ver.OK() || !maps.Equal(refsOf(t, copy, "imp"), sourceRefs) {
		t.Fatalf("post-import restore: %v", err)
	}
	if v, ok := copy.issue("imp", 2); !ok || len(v.Pull.HistoricalReviews) != 1 || len(v.Pull.Reviews) != 0 {
		t.Fatal("restored source review lost its provenance or gained local authority")
	}
	restored := newSite(t, copy)
	auth := restored.browser()
	auth.login(ownerCred(t, copy))
	if code, page := auth.get("/imp/pulls/2"); code != 200 || !strings.Contains(page, "Imported review history") || !strings.Contains(page, "github:reviewer") {
		t.Fatalf("historical review not rendered on pull page: %d", code)
	}
	_, man := auth.get("/imp/release/manifest?tag=v1")
	_, sig := auth.get("/imp/release/manifest.sig?tag=v1")
	pub, err := copy.publicKey()
	if err != nil || verifyManifest(pub, strings.TrimSpace(sig), []byte(man)) != nil || !strings.Contains(man, sha256Hex("more")) {
		t.Fatal("restored release manifest missing or invalid")
	}
	if _, body := auth.get("/imp/release/download?tag=v1&name=tool.bin"); body != "tool" {
		t.Fatalf("wrong restored asset: %q", body)
	}
	if image := os.Getenv("GITBOX_TEST_COMPILER"); image != "" {
		t.Run("IsolatedBuild", func(t *testing.T) { rehearseBuild(t, restored, auth, image, base, false) })
	}
	if image := os.Getenv("GITBOX_TEST_PROJECT"); image != "" {
		t.Run("IsolatedProject", func(t *testing.T) {
			fork, v, err := restore(ctx, &after, filepath.Join(t.TempDir(), "project"))
			if err != nil || v == nil || !v.OK() || !maps.Equal(refsOf(t, fork, "imp"), sourceRefs) {
				t.Fatalf("project restore: %v", err)
			}
			instance := newSite(t, fork)
			admin := instance.browser()
			admin.login(ownerCred(t, fork))
			rehearseBuild(t, instance, admin, image, base, true)
		})
	}
	if got, err := allRefs(ctx, src); err != nil || !maps.Equal(got, sourceRefs) {
		t.Fatalf("source refs changed: %v %v", got, err)
	}
	if _, err := f.importMeta(ctx, owner(), "imp", metaSource{Kind: "github", API: api.URL, Repo: "o/r"}); err == nil {
		t.Fatal("a second import was accepted")
	}
	if n, err := f.createIssue(principal{User: f.ownerName(), Write: true}, "imp", "new", "", false); err != nil || n != 3 {
		t.Fatalf("next issue number after import: %d %v", n, err)
	}
}

// TestSolAccessUsesForgeRoles: a Sol contact linked to a forge account gets that account's
// roles over Sol streams; unlinked contacts see only public repositories.
func TestSolAccessUsesForgeRoles(t *testing.T) {
	ctx := context.Background()
	f := testForge(t)
	if err := f.createRepo(ctx, owner(), "priv", "", false, false); err != nil {
		t.Fatal(err)
	}
	if err := f.createRepo(ctx, owner(), "open", "", true, false); err != nil {
		t.Fatal(err)
	}
	invitee(t, f, "priv", RoleWrite, "pat")
	contact := solCallerFor("contactperson")
	if _, _, _, _, _, err := f.open(contact, "/git/upload-pack/open"); err != nil {
		t.Fatalf("unlinked contact on a public repository: %v", err)
	}
	if _, _, _, _, _, err := f.open(contact, "/git/upload-pack/priv"); err == nil {
		t.Fatal("unlinked contact reached a private repository")
	}
	if _, _, _, _, _, err := f.open(contact, "/git/receive-pack/open"); err == nil {
		t.Fatal("unlinked contact may push to a public repository")
	}
	person := contact.Person
	if err := f.setUser(owner(), "pat", nil, &person, nil, false); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, role, err := f.open(contact, "/git/receive-pack/priv"); err != nil || role != RoleWrite {
		t.Fatalf("linked contact: %v %v", role, err)
	}
	off := true
	if err := f.setUser(owner(), "pat", &off, nil, nil, false); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, _, err := f.open(contact, "/git/upload-pack/priv"); err == nil {
		t.Fatal("a disabled account kept Sol access")
	}
}

// TestDryRuns: every write action with Sol-Dry-Run changes nothing in the data folder.
func TestDryRuns(t *testing.T) {
	f := testForge(t)
	h := f.solHandler()
	call := func(action, body string, dry bool) (int, string) {
		req := httptest.NewRequest("POST", "/_sol/actions/"+action, strings.NewReader(body))
		req.Header.Set("Sol-Self", "1")
		if dry {
			req.Header.Set("Sol-Dry-Run", "1")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	if code, body := call("git.create", `{"name":"d"}`, false); code != 200 {
		t.Fatalf("create: %d %s", code, body)
	}
	snapshot := func() string {
		var b strings.Builder
		filepath.WalkDir(f.root, func(p string, e os.DirEntry, err error) error {
			if err == nil && !e.IsDir() && !strings.HasSuffix(p, "activity.jsonl") {
				st, _ := os.Stat(p)
				fmt.Fprintf(&b, "%s %d %s\n", p, st.Size(), st.ModTime())
			}
			return nil
		})
		return b.String()
	}
	before := snapshot()
	for action, body := range map[string]string{
		"git.create":         `{"name":"e"}`,
		"git.repo.set":       `{"name":"d","public":true}`,
		"git.protect":        `{"name":"d","pattern":"rel/*","push":"nobody"}`,
		"git.invite":         `{"name":"d","role":"writer"}`,
		"git.token.create":   `{"name":"t","write":true}`,
		"git.issue.create":   `{"name":"d","title":"x"}`,
		"git.mirror.import":  `{"name":"m","source":"https://example.invalid/x.git"}`,
		"git.backup":         `{}`,
		"git.member.set":     `{"name":"d","user":"nobody","role":"none"}`,
		"git.release.create": `{"name":"d","tag":"v1","target":"main"}`,
	} {
		code, out := call(action, body, true)
		if code >= 500 {
			t.Errorf("%s dry run: %d %s", action, code, out)
		}
	}
	if after := snapshot(); after != before {
		t.Fatalf("a dry run changed the data folder:\n%s\n---\n%s", before, after)
	}
	// Agents may read but not run writes that have no approval step.
	req := httptest.NewRequest("POST", "/_sol/actions/git.repo.set", strings.NewReader(`{"name":"d","public":true}`))
	req.Header.Set("Sol-Self", "1")
	req.Header.Set("Sol-Agent", "k1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("agent write: %d %s", w.Code, w.Body.String())
	}
}

// TestNewerStateRefused: an older build does not open, and so cannot rewrite, a data folder a
// newer build has changed; the files stay as they were.
func TestNewerStateRefused(t *testing.T) {
	root := t.TempDir()
	if _, err := openForge(root); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, "forge", "state.json")
	if err := os.WriteFile(p, []byte(`{"version":99,"future":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openForge(root); err == nil || !strings.Contains(err.Error(), "newer Ritbox") {
		t.Fatalf("opened a newer data folder: %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != `{"version":99,"future":true}` {
		t.Fatal("the newer state was changed")
	}
}

func TestUpgradeBrand(t *testing.T) {
	for _, tc := range []struct{ saved, want string }{{"Ritbox", "Gitbox"}, {"My forge", "My forge"}} {
		f := testForge(t)
		f.cfg.SiteName = tc.saved
		s := newSite(t, f)
		if code, page := s.browser().get("/"); code != 200 || !strings.Contains(page, "<span>"+tc.want+"</span>") || f.cfg.SiteName != tc.saved {
			t.Fatalf("saved site %q expected %q", tc.saved, tc.want)
		}
	}
}
