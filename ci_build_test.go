package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func compileSpec(src string) string {
	return `{"version":2,"steps":[{"kind":"go-compile","path":"package.go","sha256":"` + ciDigest(src) + `"}]}`
}

func TestCompileRecipe(t *testing.T) {
	spec := compileSpec("package demo")
	if _, err := parseCIWorkflow([]byte(spec)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		strings.Replace(spec, "version\":2", "version\":1", 1),
		strings.Replace(spec, "package.go", "../package.go", 1),
		strings.Replace(spec, "go-compile", "shell", 1),
		strings.Replace(spec, "sha256", "secret", 1),
		strings.Replace(spec, "steps", "network\":true,\"steps", 1),
	} {
		if _, err := parseCIWorkflow([]byte(bad)); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

// Continue on the verified backup copy only. This adapter is never linked into the forge.
func rehearseBuild(t *testing.T, s *site, admin *browser, image, base string, project bool) {
	ctx := t.Context()
	f := s.f
	adapter := filepath.Join(t.TempDir(), "gitbox-compile")
	if !project {
		if out, err := exec.CommandContext(ctx, "go", "build", "-o", adapter, "./cmd/gitbox-compile").CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	actions := f.solHandler()
	action := func(name string, data map[string]any) string {
		t.Helper()
		data["name"] = "imp"
		b, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "/_sol/actions/git."+name, bytes.NewReader(b))
		req.Header.Set("Sol-Self", "1")
		w := httptest.NewRecorder()
		actions.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	action("repo.set", map[string]any{"detach_mirror": true})
	action("ci.require", map[string]any{"enabled": true, "require_compile": true, "require_tests": project})
	grant, err := f.adminCommand("ci-enroll", []string{"-name", "imp"})
	if err != nil {
		t.Fatal(err)
	}
	token := grant.(map[string]string)["runner_token"]
	writer := invitee(t, f, "imp", RoleWrite, "dev")
	reader := invitee(t, f, "imp", RoleRead, "builder")
	work := s.clone(writer, "imp")
	if err := os.Mkdir(filepath.Join(work, ".gitbox"), 0700); err != nil {
		t.Fatal(err)
	}
	author := s.browser()
	author.login(writer)
	const pull = "/imp/pulls/3"
	good := "package demo\nfunc Answer() int { return 42 }\n"
	bad := "package demo\nconst Answer =\n"
	recipe, version := compileSpec, 2
	if project {
		good = projectGood
		bad = strings.Replace(good, "42", "41", 1)
		recipe, version = projectRecipe, 3
		commitFile(t, s, work, "helper.go", projectHelper, "standard library helper")
		commitFile(t, s, work, "package_test.go", projectTest, "test answer")
	}
	var head string
	runs := []struct{ id, src, want string }{
		{"cancel", strings.Replace(good, "42", "cancel", 1), "canceled"},
		{"timeout", strings.Replace(good, "42", "timeout", 1), "failure"},
		{"broken", bad, "failure"}, {"fixed", good, "success"},
	}
	if !project {
		runs = runs[2:]
	}
	for i, run := range runs {
		id, src := run.id, run.src
		commitFile(t, s, work, "package.go", src, "source")
		head = commitFile(t, s, work, ciSpecPath, recipe(src), "pin source")
		s.mustFail(writer, work, "branch is protected", "push", "origin", "HEAD:main")
		s.must(writer, work, "push", "origin", "HEAD:refs/heads/build")
		if i == 0 {
			code, loc, _ := author.post("/imp/pulls/new", "/imp/pulls/new", url.Values{"base": {"main"}, "head": {"build"}, "title": {"Build"}})
			if code != 303 || loc != pull {
				t.Fatalf("open: %d %s", code, loc)
			}
		}
		if code, _, body := admin.post(pull, pull+"/review", url.Values{"verdict": {"approve"}}); code != 303 {
			t.Fatalf("review %d %s", code, body)
		}

		action("ci.enqueue", map[string]any{"id": id, "commit": head})
		post := func(status, digest string) ciJob {
			b, _ := json.Marshal(map[string]string{"repo": "imp", "id": id, "status": status, "commit": head, "workflow": digest})
			req := httptest.NewRequest(http.MethodPost, "/runner/v1/job", bytes.NewReader(b))
			req.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			f.ciRunnerHandler().ServeHTTP(w, req)
			var j ciJob
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &j) != nil || j.Commit != head {
				t.Fatalf("runner %s: %d", status, w.Code)
			}
			return j
		}
		job := post("claim", "")
		if code, page := author.get(pull); code != 200 || !strings.Contains(page, "<strong>Required CI</strong> · running</p>") {
			t.Fatal("missing active check on pull request")
		}
		checkout := t.TempDir()
		s.must(reader, checkout, "clone", "--bare", s.url+"/imp.git", ".")
		spec, digest, err := loadCIWorkflow(ctx, checkout, job.Commit)
		if err != nil || digest != job.Workflow || spec.Version != version {
			t.Fatal("workflow mismatch", err)
		}
		step := spec.Steps[0]
		status := "success"
		if project {
			data, err := projectSource(ctx, checkout, job.Commit, step.SHA256)
			if err != nil {
				t.Fatal(err)
			}
			var stop func()
			if id == "cancel" {
				stop = func() { action("ci.cancel", map[string]any{"id": id}) }
			}
			code := runProject(t, image, step.SHA256, data, stop)
			if code != map[string]int{"cancel": 123, "timeout": 124, "broken": 2, "fixed": 0}[id] {
				t.Fatalf("%s: unexpected test worker exit %d", id, code)
			}
			switch code {
			case 123:
				status = "canceled"
				if _, err := f.ciWorker("imp", id, token, "success", "", head, digest); errCode(err) != "conflict" {
					t.Fatal("late result accepted", err)
				}
			case 124, 2:
				status = "failure"
			}
		} else {
			data, err := compileSource(ctx, checkout, job.Commit, step)
			if err != nil {
				t.Fatal("source unavailable", err)
			}
			cmd := exec.CommandContext(ctx, adapter, image, step.SHA256)
			cmd.Stdin = bytes.NewReader(data)

			if err := cmd.Run(); err != nil {
				var e *exec.ExitError
				if !errors.As(err, &e) || e.ExitCode() != 2 {
					t.Fatalf("isolation or input failed: %v", err)
				}
				status = "failure"
			}
		}
		if status != "canceled" {
			if got := post(status, digest); got.Status != run.want || got.Log != "" {
				t.Fatalf("build %s: %s", id, got.Status)
			}
		}
		report := action("ci.status", map[string]any{"id": id})
		if !strings.Contains(report, head) || !strings.Contains(report, status) || strings.Contains(report, token) || strings.Contains(report, ciDigest(token)) {
			t.Fatal("incorrect or sensitive status report")
		}
		if !project && status == "success" {
			action("ci.require", map[string]any{"enabled": true, "require_tests": true})
			if code, _, _ := admin.post(pull, pull+"/merge", url.Values{"method": {"fast-forward"}}); code != 409 || refsOf(t, f, "imp")["refs/heads/main"] != base {
				t.Fatal("compile-only job bypassed tests")
			}
			action("ci.require", map[string]any{"enabled": true, "require_tests": false})
		}
		code, _, body := admin.post(pull, pull+"/merge", url.Values{"method": {"fast-forward"}})
		main := refsOf(t, f, "imp")["refs/heads/main"]
		if run.want != "success" && (code != 409 || main != base || !strings.Contains(body, "trusted CI")) || run.want == "success" && (code != 303 || main != head) {
			t.Fatalf("merge %s: %d %s", id, code, body)
		}
		t.Logf("%s %s %s=%s merge=%d", id, head, step.Kind, status, code)
	}
	raw := "/imp/raw?ref=" + head + "&path=package.go"
	if code, _ := s.browser().get(raw); code != 404 {
		t.Fatal("private raw accessible")
	}
	action("repo.set", map[string]any{"public": true})
	if code, body := s.browser().get(raw); code != 200 || body != good {
		t.Fatal("wrong merged source")
	}
}

func TestCompileInput(t *testing.T) {
	s := newSite(t, nil)
	dir := t.TempDir()
	s.must(cred{}, dir, "init", "--quiet")
	const src = "package demo"
	head := commitFile(t, s, dir, "package.go", src, "input")
	step := ciStep{Kind: "go-compile", Path: "package.go", SHA256: ciDigest(src)}
	if _, err := compileSource(t.Context(), dir, head, step); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"", "changed", strings.Repeat("a", 65537)} {
		head = commitFile(t, s, dir, "package.go", body, "invalid input")
		if body != "changed" {
			step.SHA256 = ciDigest(body)
		} else {
			step.SHA256 = ciDigest(src)
		}
		if _, err := compileSource(t.Context(), dir, head, step); err == nil {
			t.Fatal("accepted invalid input")
		}
	}
	if err := os.Symlink("package.go", filepath.Join(dir, "link.go")); err != nil {
		t.Fatal(err)
	}
	s.must(cred{}, dir, "add", "link.go")
	s.must(cred{}, dir, "commit", "-qm", "link")
	step.Path = "link.go"
	step.SHA256 = ciDigest("package.go")
	if _, err := compileSource(t.Context(), dir, "HEAD", step); err == nil {
		t.Fatal("accepted symlink")
	}
}
