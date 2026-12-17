package main

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestActions(t *testing.T) {
	f := testForge(t)
	dir := f.repos
	h := f.solHandler()
	call := func(action, body string, self, dry bool, want int) string {
		t.Helper()
		req := httptest.NewRequest("POST", "/_sol/actions/git."+action, strings.NewReader(body))
		if self {
			req.Header.Set("Sol-Self", "1")
		}
		if dry {
			req.Header.Set("Sol-Dry-Run", "1")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s status %d: %s", action, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	const arg = `{"name":"demo"}`
	call("list", "{}", false, false, 403)
	call("create", `{"name":"../escape"}`, true, false, 400)
	call("create", arg, true, true, 200)
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatal("dry run wrote files")
	}
	call("create", arg, true, false, 200)
	call("create", arg, true, false, 409)
	if !strings.Contains(call("list", "{}", true, false, 200), "demo") {
		t.Fatal("missing repo")
	}
	const gate = `{"name":"demo","enabled":true,"require_compile":true,"require_tests":true}`
	call("ci.require", gate, false, false, 403)
	call("ci.require", `{"name":"demo","enabled":false,"require_compile":true}`, true, false, 400)
	call("ci.require", gate, true, true, 200)
	if m := f.repoMeta("demo"); m.RequireCI || m.RequireCompile || m.RequireTests {
		t.Fatal("dry run changed CI policy")
	}
	call("ci.require", gate, true, false, 200)
	call("ci.require", `{"name":"demo","enabled":true}`, true, false, 200)
	restored, err := openForge(f.root)
	if err != nil {
		t.Fatal(err)
	}
	if m := restored.repoMeta("demo"); !m.RequireCI || !m.RequireCompile || !m.RequireTests {
		t.Fatal("compile requirement lost")
	}
	work := t.TempDir()
	for _, args := range [][]string{{"init", "-b", "main"}, {"-c", "user.name=test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", "first"}, {"push", filepath.Join(dir, "demo.git"), "main"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = work
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v", b, err)
		}
	}
	if !strings.Contains(call("branches", arg, true, false, 200), "main") {
		t.Fatal("missing pushed branch")
	}
}

// testForge opens a fresh data folder.
func testForge(t *testing.T) *Forge {
	t.Helper()
	f, err := openForge(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return f
}
