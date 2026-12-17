// This program is PID 1 of the synthetic test image. It is never a forge command.
package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"time"
)

// Build the test entry point from trusted text. A missing test is a compile
// error, not a successful run with zero tests.
const harness = `package main
import ("testing";"regexp";"demo")
func main(){testing.Main(regexp.MatchString, []testing.InternalTest{{Name:"TestAnswer", F:demo.TestAnswer}},nil,nil)}
`

func main() {
	if os.Getpid() != 1 || len(os.Args) != 2 {
		os.Exit(1)
	}
	// Exiting PID 1 terminates the container's remaining processes, even if the
	// client disappears. The clock includes input, compiler, linker and test.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	go func() { <-stop; os.Exit(123) }()
	time.AfterFunc(8*time.Second, func() { os.Exit(124) })
	os.Exit(run(os.Args[1]))
}

func run(digest string) int {
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(os.Stdin, limit+1))
	var files [][]byte
	if err != nil || len(data) > limit || fmt.Sprintf("%x", sha256.Sum256(data)) != digest || json.Unmarshal(data, &files) != nil || len(files) != 3 {
		return 10
	}
	for i, name := range []string{"package.go", "helper.go", "package_test.go"} {
		if len(files[i]) == 0 || os.WriteFile(name, files[i], 0600) != nil {
			return 11
		}
	}
	cfg, err := os.ReadFile("/importcfg")
	if err != nil || os.WriteFile("imports", append(cfg, []byte("packagefile demo=/tmp/demo.a\n")...), 0600) != nil || os.WriteFile("main.go", []byte(harness), 0600) != nil {
		return 12
	}
	for _, args := range [][]string{
		{"/compile", "-p", "demo", "-pack", "-importcfg", "/importcfg", "-o", "demo.a", "package.go", "helper.go", "package_test.go"},
		{"/compile", "-p", "main", "-pack", "-importcfg", "imports", "-o", "main.a", "main.go"},
		{"/link", "-importcfg", "imports", "-o", "/out/test", "main.a"},
	} {
		cmd := exec.Command(args[0], args[1:]...)
		if cmd.Run() != nil {
			return 3
		}
	}
	test := exec.Command("/out/test")
	if test.Start() != nil {
		return 13
	}
	fmt.Println("testing")
	if err := test.Wait(); err != nil {
		if e, ok := err.(*exec.ExitError); ok && e.ExitCode() == 1 {
			return 2
		}
		return 13
	}
	return 0
}
