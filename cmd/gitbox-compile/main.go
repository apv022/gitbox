// gitbox-compile is a worker-side adapter. Never invoke it from the forge.
// Its only input from a repository is a bounded, digest-pinned Go source file.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"time"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: gitbox-compile sha256:IMAGE_ID SOURCE_SHA256 < package.go")
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	code := compile(ctx, os.Args[1], os.Args[2], os.Stdin)
	cancel()
	os.Exit(code)
}

// 0 built, 2 compiler rejection, 1 invalid input or unavailable isolation.
// Neither compiler diagnostics nor daemon errors enter the runner protocol.
func compile(ctx context.Context, image, digest string, r io.Reader) int {
	src := validatedInput(image, digest, r)
	if src == nil {
		return 1
	}
	info, err := exec.CommandContext(ctx, "docker", "info", "--format", "{{json .SecurityOptions}}").Output()
	var security []string
	if err != nil || json.Unmarshal(info, &security) != nil || !slices.Contains(security, "name=rootless") || !slices.Contains(security, "name=seccomp,profile=builtin") {
		return 1
	}
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm", "-i", "--pull=never", "--network=none", "--read-only",
		"--tmpfs", "/tmp:rw,nosuid,nodev,noexec,size=16m", "--user", "65534:65534", "--cap-drop", "ALL",
		"--security-opt", "no-new-privileges", "--ulimit", "cpu=5:5", "--ulimit", "data=536870912:536870912",
		"--ulimit", "nproc=64:64", "--ulimit", "fsize=8388608:8388608", "--log-driver", "none",
		"--entrypoint", "/compile", image, "-o", "/tmp/pkg.o", "/dev/stdin")
	cmd.Stdin = bytes.NewReader(src)
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 2 && ctx.Err() == nil {
			return 2
		}
		return 1
	}
	return 0
}

func validatedInput(image, digest string, r io.Reader) []byte {
	if !regexp.MustCompile("^sha256:[a-f0-9]{64}$").MatchString(image) {
		return nil
	}
	const limit = 64 << 10
	src, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || len(src) == 0 || len(src) > limit || fmt.Sprintf("%x", sha256.Sum256(src)) != digest {
		return nil
	}
	return src
}
