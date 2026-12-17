package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCIWorkflow(t *testing.T) {
	ctx := context.Background()
	s := newSite(t, nil)
	p := principal{Owner: true, Write: true, Via: "sol-action"}
	for _, repo := range []string{"ci-demo", "other"} {
		if err := s.f.createRepo(ctx, p, repo, "", false, false); err != nil {
			t.Fatal(err)
		}
	}
	own := ownerCred(t, s.f)
	w := s.clone(own, "ci-demo")
	seed := commitFile(t, s, w, "check.txt", "ready\n", "fixture")
	if err := os.MkdirAll(filepath.Join(w, ".gitbox"), 0700); err != nil {
		t.Fatal(err)
	}
	spec := `{"version":1,"steps":[{"kind":"verify-sha256","path":"check.txt","sha256":"` + ciDigest("ready\n") + `"}]}`
	commit := commitFile(t, s, w, ciSpecPath, spec, "workflow")
	s.must(own, w, "push", "--quiet", "origin", "main")
	if err := s.f.ciEnqueue(ctx, p, "ci-demo", "no-workflow", seed, true); err == nil {
		t.Fatal("enqueued commit without workflow")
	}
	if err := s.f.ciEnqueue(ctx, p, "ci-demo", "test1", commit, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.f.ciStatus(p, "ci-demo", "test1"); err == nil {
		t.Fatal("dry run queued job")
	}
	if err := s.f.ciEnqueue(ctx, p, "ci-demo", "test1", commit, false); err != nil {
		t.Fatal(err)
	}
	if err := s.f.ciEnqueue(ctx, p, "ci-demo", "test1", commit, false); err != nil {
		t.Fatal(err)
	}
	enrollment, err := s.f.adminCommand("ci-enroll", []string{"-name", "ci-demo"})
	if err != nil {
		t.Fatal(err)
	}
	secret := enrollment.(map[string]string)["runner_token"]
	newForge, err := openForge(s.f.root)
	if err != nil {
		t.Fatal(err)
	}
	post := func(repo, id, state, log string, refs ...string) (int, ciJob) {
		resultCommit, resultWorkflow := commit, ciDigest(spec)
		if len(refs) == 2 {
			resultCommit, resultWorkflow = refs[0], refs[1]
		}
		b, _ := json.Marshal(map[string]string{"repo": repo, "id": id, "status": state, "log": log, "commit": resultCommit, "workflow": resultWorkflow})
		req := httptest.NewRequest("POST", "/runner/v1/job", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+secret)
		rw := httptest.NewRecorder()
		newForge.ciRunnerHandler().ServeHTTP(rw, req)
		var j ciJob
		json.Unmarshal(rw.Body.Bytes(), &j)
		if strings.Contains(rw.Body.String(), secret) || strings.Contains(rw.Body.String(), ciDigest(secret)) {
			t.Error("credentials leaked in reply")
		}
		return rw.Code, j
	}
	if code, _ := post("other", "test1", "claim", ""); code != http.StatusForbidden {
		t.Fatalf("cross-repo claim: %d", code)
	}
	code, job := post("ci-demo", "test1", "claim", "")
	if code != 200 || job.Commit != commit || job.Workflow != ciDigest(spec) || job.Status != "running" {
		t.Fatalf("claim: %d %+v", code, job)
	}
	if code, replay := post("ci-demo", "test1", "claim", ""); code != 200 || replay.Deadline != job.Deadline {
		t.Fatalf("replay extended lease: %d %+v", code, replay)
	}
	// A deterministic fixture runner reads the pinned object; it does not execute repo code.
	for _, step := range job.Spec.Steps {
		b, cut, err := blob(ctx, w, job.Commit, step.Path, 4096)
		if err != nil || cut || ciDigest(string(b)) != step.SHA256 {
			t.Fatal("pinned workflow hash mismatch")
		}
	}
	if code, _ := post("ci-demo", "test1", "success", "wrong commit", seed, job.Workflow); code != 409 {
		t.Fatalf("accepted wrong commit: %d", code)
	}
	if code, _ := post("ci-demo", "test1", "success", "wrong workflow", commit, ciDigest("wrong")); code != 409 {
		t.Fatalf("accepted wrong workflow: %d", code)
	}
	if code, _ := post("ci-demo", "test1", "success", strings.Repeat("x", ciMaxLog+1)); code != 400 {
		t.Fatalf("large log: %d", code)
	}
	if code, j := post("ci-demo", "test1", "success", "fixture passed"); code != 200 || j.Status != "success" {
		t.Fatalf("result: %d %+v", code, j)
	}
	if code, _ := post("ci-demo", "test1", "failure", "replay"); code != 409 {
		t.Fatalf("conflicting replay: %d", code)
	}
	if err := newForge.ciEnqueue(ctx, p, "ci-demo", "test2", commit, false); err != nil {
		t.Fatal(err)
	}
	if code, _ := post("ci-demo", "test2", "claim", ""); code != 200 {
		t.Fatalf("claim second job: %d", code)
	}
	if err := newForge.ciCancel(p, "ci-demo", "test2", false); err != nil {
		t.Fatal(err)
	}
	if code, _ := post("ci-demo", "test2", "success", "late"); code != 409 {
		t.Fatalf("accepted canceled result: %d", code)
	}
	if err := newForge.ciEnqueue(ctx, p, "ci-demo", "test3", commit, false); err != nil {
		t.Fatal(err)
	}
	if code, _ := post("ci-demo", "test3", "claim", ""); code != 200 {
		t.Fatalf("claim expiring job: %d", code)
	}
	now := newForge.now
	newForge.now = func() time.Time { return now().Add(ciTTL + time.Second) }
	if job, err := newForge.ciStatus(p, "ci-demo", "test3"); err != nil || job.Status != "expired" {
		t.Fatalf("expired job: %+v %v", job, err)
	}
	if code, _ := post("ci-demo", "test3", "success", "late"); code != 409 {
		t.Fatalf("accepted expired result: %d", code)
	}
	newForge.now = now
	if err := newForge.ciCancel(p, "ci-demo", "test3", false); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"race-a", "race-b"} {
		if err := newForge.ciEnqueue(ctx, p, "ci-demo", id, commit, false); err != nil {
			t.Fatal(err)
		}
	}
	out := make(chan int, 2)
	for _, id := range []string{"race-a", "race-b"} {
		go func(id string) { code, _ := post("ci-demo", id, "claim", ""); out <- code }(id)
	}
	x, y := <-out, <-out
	if !(x == 200 && y == 409 || x == 409 && y == 200) {
		t.Fatalf("competing claims: %d %d", x, y)
	}
	if _, err := newForge.adminCommand("ci-revoke", []string{"-name", "ci-demo"}); err != nil {
		t.Fatal(err)
	}
	if code, _ := post("ci-demo", "test1", "success", "fixture passed"); code != 403 {
		t.Fatalf("accepted revoked credential: %d", code)
	}
	if _, err := newForge.ciStatus(principal{}, "ci-demo", "test1"); errCode(err) != "not_found" {
		t.Fatalf("private job visible: %v", err)
	}
	rw := httptest.NewRecorder()
	newForge.publicHandler().ServeHTTP(rw, httptest.NewRequest("POST", "/runner/v1/job", nil))
	if rw.Code == 200 {
		t.Fatal("runner endpoint mounted publicly")
	}
}

func TestCIWorkflowParserDenials(t *testing.T) {
	digest := strings.Repeat("a", 64)
	for _, spec := range []string{
		`{"version":1,"steps":[]}`,
		`{"version":2,"steps":[{"kind":"verify-sha256","path":"a","sha256":"` + digest + `"}]}`,
		`{"version":1,"steps":[{"kind":"shell","path":"a","sha256":"` + digest + `"}]}`,
		`{"version":1,"steps":[{"kind":"verify-sha256","path":"../a","sha256":"` + digest + `"}]}`,
		`{"version":1,"steps":[{"kind":"verify-sha256","path":"a","sha256":"` + digest + `","run":"ignored"}]}`,
		`{"version":1,"steps":[{"kind":"verify-sha256","path":"a","sha256":"bad"}]}`,
		strings.Repeat(" ", ciSpecMax+1),
	} {
		if _, err := parseCIWorkflow([]byte(spec)); err == nil {
			t.Errorf("accepted invalid workflow")
		}
	}
}
