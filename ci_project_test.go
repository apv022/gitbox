package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const projectHelper = `package demo
import "strings"
func helper(s string) string { return strings.TrimSpace(s) }
`
const projectTest = `package demo
import ("testing";"os";"time")
func TestAnswer(t *testing.T){
 if _,err:=os.Stat("/tmp/marker");!os.IsNotExist(err){t.Fatal("dirty workspace")}
 if err:=os.WriteFile("/tmp/marker",nil,0600);err!=nil{t.Fatal(err)}
 if Answer()=="cancel"||Answer()=="timeout"{time.Sleep(time.Minute)}
 if Answer()!="42"{t.Fatal("incorrect answer")}
}
`
const projectGood = "package demo\nfunc Answer() string { return helper(\" 42 \") }\n"

func projectRecipe(src string) string {
	data, _ := json.Marshal([][]byte{[]byte(src), []byte(projectHelper), []byte(projectTest)})
	return `{"version":3,"steps":[{"kind":"go-test","path":".","sha256":"` + ciDigest(string(data)) + `"}]}`
}

// This controller exists only in the synthetic rehearsal. The image, arguments
// and test name are operator-controlled. Nothing in the project selects them.
func runProject(t *testing.T, image, digest string, data []byte, cancelRun func()) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	id, ok := strings.CutPrefix(image, "sha256:")
	if !ok || !ciSHA256.MatchString(id) || ciDigest(string(data)) != digest {
		t.Fatal("unpinned project or image")
	}
	info, err := exec.CommandContext(ctx, "docker", "info", "--format", "{{json .SecurityOptions}}").Output()
	var security []string
	if err != nil || json.Unmarshal(info, &security) != nil || !slices.Contains(security, "name=rootless") || !slices.Contains(security, "name=seccomp,profile=builtin") {
		t.Fatal("rootless Docker with built-in seccomp required")
	}
	cid := filepath.Join(t.TempDir(), "cid")
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm", "-i", "--cidfile", cid, "--pull=never", "--network=none", "--ipc=none", "--read-only",
		"--tmpfs", "/tmp:rw,mode=1777,nosuid,nodev,noexec,size=16m", "--tmpfs", "/out:rw,mode=1777,nosuid,nodev,exec,size=8m",
		"--user", "65534:65534", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--ulimit", "cpu=5:5",
		"--ulimit", "data=536870912:536870912", "--ulimit", "nproc=64:64", "--ulimit", "fsize=8388608:8388608",
		"--log-driver", "none", "-e", "GOMAXPROCS=2", "-w", "/tmp", "--entrypoint", "/worker", image, digest)
	cmd.Stdin = bytes.NewReader(data)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// Only the trusted PID 1 emits this marker. All child output is discarded.
	marker, err := bufio.NewReader(stdout).ReadString('\n')
	container, readErr := os.ReadFile(cid)
	if cancelRun != nil && err == nil && marker == "testing\n" {
		cancelRun()
		if e := cmd.Process.Signal(os.Interrupt); e != nil {
			t.Error(e)
		}
	}
	waitErr := cmd.Wait()
	if err != nil || marker != "testing\n" || ctx.Err() != nil || readErr != nil || !ciSHA256.Match(container) {
		t.Fatalf("worker did not reach the test: %v %v %v", err, waitErr, readErr)
	}
	for {
		out, e := exec.CommandContext(ctx, "docker", "ps", "-aq", "--filter", "id="+string(container)).Output()
		if e != nil {
			t.Fatalf("could not verify container cleanup: %v", e)
		}
		if len(out) == 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return cmd.ProcessState.ExitCode()
}

func TestPinnedProject(t *testing.T) {
	s := newSite(t, nil)
	dir := t.TempDir()
	s.must(cred{}, dir, "init", "--quiet")
	if err := os.Mkdir(filepath.Join(dir, ".gitbox"), 0700); err != nil {
		t.Fatal(err)
	}
	commitFile(t, s, dir, "package.go", projectGood, "source")
	commitFile(t, s, dir, "helper.go", projectHelper, "helper")
	spec := projectRecipe(projectGood)
	missing := commitFile(t, s, dir, ciSpecPath, spec, "recipe")
	original := commitFile(t, s, dir, "package_test.go", projectTest, "tests")
	changed := commitFile(t, s, dir, "helper.go", projectHelper+"\n", "edit helper")
	for _, id := range []string{missing, changed} {
		if _, _, err := loadCIWorkflow(t.Context(), dir, id); err == nil {
			t.Fatal("accepted missing or modified project file")
		}
	}
	if _, digest, err := loadCIWorkflow(t.Context(), dir, original); err != nil || digest != ciDigest(spec) {
		t.Fatal("did not read original commit", err)
	}
	for _, bad := range []string{strings.Replace(spec, "go-test", "go-compile", 1), strings.Replace(spec, `"."`, `".."`, 1), strings.Replace(spec, "steps", `network":true,"steps`, 1)} {
		if _, err := parseCIWorkflow([]byte(bad)); err == nil {
			t.Fatal("accepted unsupported project configuration")
		}
	}
}
