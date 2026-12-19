package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Exercise the piped shell entry point without a network or real Sol node.
func TestInstallerFailsClosed(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("Linux amd64 installer")
	}
	script, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"missing verifier", "missing offer", "wrong digest"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			tool := func(name, body string) {
				if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range []string{"git", "tar", "sha256sum", "mktemp", "uname", "mkdir", "rm"} {
				path, err := exec.LookPath(name)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(path, filepath.Join(dir, name)); err != nil {
					t.Fatal(err)
				}
			}
			tool("sol", `if [ "$1" != status ]; then echo called > "$HOME/installed"; exit 1; fi`)
			if mode != "missing verifier" {
				tool("gh", `if [ "$3" != --help ]; then echo called > "$HOME/verified"; exit 1; fi`)
			}
			tool("curl", `echo called > "$HOME/download"
 if [ "$MODE" = "missing offer" ]; then exit 22; fi
 while [ "$1" != -o ]; do shift; done
 echo corrupt > "$2"`)
			cmd := exec.Command("/bin/sh")
			cmd.Stdin = bytes.NewReader(script)
			cmd.Env = []string{"HOME=" + dir, "PATH=" + dir, "TMPDIR=" + dir, "MODE=" + mode}
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatal("unsafe install succeeded")
			}
			if mode == "missing verifier" && !strings.Contains(string(out), "needs gh") {
				t.Fatal(string(out))
			}
			for _, name := range []string{"installed", "verified", "download"} {
				_, err := os.Stat(filepath.Join(dir, name))
				if name == "download" && mode != "missing verifier" {
					if err != nil {
						t.Fatal(err)
					}
					continue
				}
				if !os.IsNotExist(err) {
					t.Fatalf("unexpected %s", name)
				}
			}
		})
	}
}
