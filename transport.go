package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/apv022/sol/sdk/go/sol"
)

// appID is the Sol app ID that peers dial for Git streams; it is also the manifest id.
const appID = "git"

// services are the only programs a stream may start, by the path segment that names them.
// System Git speaks the protocol and builds and checks packs; ritbox only picks the repository.
var services = map[string]bool{"upload-pack": true, "receive-pack": true}

// open checks a stream request against the caller and returns the repository directory and the
// Git service to run. Paths are /git/<service>/<name>; only the owner's own devices may open
// them, so no repository is reachable by a contact. Agents may fetch but not push: a push is a
// write, and writes by agents go through approvals.
func (s store) open(c sol.Caller, path string) (dir, service string, err *sol.Error) {
	rest, ok := strings.CutPrefix(path, "/git/")
	if !ok {
		return "", "", sol.Errorf("not_found", "no such stream")
	}
	service, name, ok := strings.Cut(rest, "/")
	if !ok || !services[service] {
		return "", "", sol.Errorf("not_found", "no such Git service")
	}
	if !c.Self {
		return "", "", sol.Errorf("forbidden", "owner only")
	}
	if service == "receive-pack" && c.IsAgent() {
		return "", "", sol.Errorf("forbidden", "agents may not push")
	}
	if !valid.MatchString(name) || strings.HasSuffix(name, ".git") {
		return "", "", sol.Errorf("bad_request", "invalid repository name")
	}
	dir = filepath.Join(string(s), name+".git")
	info, lerr := os.Lstat(dir)
	if lerr != nil || !info.IsDir() {
		return "", "", sol.Errorf("not_found", "unknown repository")
	}
	return dir, service, nil
}

// acceptStream answers a dialed stream from the daemon. Refusals are plain API errors, so the
// dialer sees them before any Git traffic.
func (s store) acceptStream(w http.ResponseWriter, r *http.Request) {
	if !sol.IsStream(r) {
		sol.WriteError(w, sol.Errorf("bad_request", "not a sol-stream upgrade"))
		return
	}
	dir, service, err := s.open(sol.CallerOf(r), r.URL.Path)
	if err != nil {
		sol.WriteError(w, err)
		return
	}
	conn, _, aerr := sol.AcceptStream(w, r)
	if aerr != nil {
		return
	}
	if err := serveGit(r.Context(), conn, dir, service); err != nil {
		log.Printf("git %s %s: %v", service, filepath.Base(dir), err)
	}
}

// serveStream serves a stream that is already open (memsol hands dialed streams over this way).
// A refusal is sent as a Git ERR packet, which git prints as "remote error".
func (s store) serveStream(ctx context.Context, conn net.Conn, c sol.Caller, path string) {
	dir, service, err := s.open(c, path)
	if err != nil {
		_ = writeErr(conn, err.Message)
		conn.Close()
		return
	}
	if err := serveGit(ctx, conn, dir, service); err != nil {
		log.Printf("git %s %s: %v", service, filepath.Base(dir), err)
	}
}

// writeErr sends one pkt-line "ERR <msg>".
func writeErr(w io.Writer, msg string) error {
	line := "ERR " + msg + "\n"
	_, err := fmt.Fprintf(w, "%04x%s", len(line)+4, line)
	return err
}

// serveGit runs one Git service on dir with conn as its stdin and stdout, and closes conn when
// the service exits. Sol streams have no half-close, so the service ending is what ends the
// stream. Hooks are off for every service. A push is checked with fsck and may not rewrite or
// delete a ref, so history already on the node is kept.
func serveGit(ctx context.Context, conn net.Conn, dir, service string) error {
	defer conn.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	args := []string{"-c", "core.hooksPath=" + os.DevNull, service}
	switch service {
	case "upload-pack":
		args = append(args, "--strict")
	case "receive-pack":
		args = append(args[:2], "-c", "receive.fsckObjects=true", "-c", "receive.denyNonFastForwards=true",
			"-c", "receive.denyDeletes=true", service)
	}
	cmd := exec.CommandContext(ctx, "git", append(args, ".")...)
	cmd.Dir = dir
	cmd.Env = gitEnv()
	cmd.WaitDelay = 5 * time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	// A dropped stream must not kill Git with SIGPIPE mid-write: it would skip its own cleanup
	// (an interrupted push left its quarantine directory). Git sees EOF on stdin instead.
	cmd.Stdout = &sink{w: conn}
	var stderr bytes.Buffer
	cmd.Stderr = &limitWriter{w: &stderr, n: 4 << 10}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_, _ = io.Copy(stdin, conn)
		stdin.Close()
	}()
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// sink writes to w until a write fails, then drops everything and reports success.
type sink struct {
	w      io.Writer
	failed bool
}

func (s *sink) Write(p []byte) (int, error) {
	if !s.failed {
		if _, err := s.w.Write(p); err != nil {
			s.failed = true
		}
	}
	return len(p), nil
}

// limitWriter keeps the first n bytes and drops the rest.
type limitWriter struct {
	w io.Writer
	n int
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if l.n > 0 {
		k := min(len(p), l.n)
		l.n -= k
		_, _ = l.w.Write(p[:k])
	}
	return len(p), nil
}
