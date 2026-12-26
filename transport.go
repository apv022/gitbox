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
	"strings"
	"time"

	"github.com/apv022/sol/sdk/go/sol"
)

// appID is the Sol app ID that peers dial for Git streams; it is also the manifest id.
const appID = "git"

// services are the only programs a stream may start, by the path segment that names them.
// System Git speaks the protocol and builds and checks packs; ritbox only picks the repository.
var services = map[string]bool{"upload-pack": true, "receive-pack": true}

// open checks a stream request against the caller and returns the repository, its directory,
// the Git service to run and who is asking. Paths are /git/<service>/<name>. The owner's own
// devices may fetch and push; the owner's agents may only fetch. A contact gets the roles of
// the forge account linked to their Sol person, and otherwise only public repositories.
// Refusals never say whether a private repository exists.
func (f *Forge) open(c sol.Caller, path string) (name, dir, service string, p principal, role Role, err *sol.Error) {
	rest, ok := strings.CutPrefix(path, "/git/")
	if !ok {
		return "", "", "", p, 0, sol.Errorf("not_found", "no such stream")
	}
	service, name, ok = strings.Cut(rest, "/")
	if !ok || !services[service] {
		return "", "", "", p, 0, sol.Errorf("not_found", "no such Git service")
	}
	p = f.solPrincipal(c)
	if service == "receive-pack" && p.Agent {
		return "", "", "", p, 0, sol.Errorf("forbidden", "agents may not push")
	}
	if !validRepo(name) {
		return "", "", "", p, 0, sol.Errorf("bad_request", "invalid repository name")
	}
	d, derr := f.repoDir(name)
	role = f.role(p, name)
	switch {
	case role == RoleNone && !p.Owner && p.User == "":
		return "", "", "", p, 0, sol.Errorf("forbidden", "owner only")
	case derr != nil || role == RoleNone:
		return "", "", "", p, 0, sol.Errorf("not_found", "unknown repository")
	case service == "receive-pack" && role < RoleWrite:
		return "", "", "", p, 0, sol.Errorf("forbidden", "write access required")
	}
	return name, d, service, p, role, nil
}

// solPrincipal maps a Sol caller to a forge principal.
func (f *Forge) solPrincipal(c sol.Caller) principal {
	if c.Self {
		return principal{Owner: true, Agent: c.IsAgent(), Via: "sol", Write: true}
	}
	p := principal{Via: "sol", Person: c.Person}
	if c.Person == "" || c.IsAgent() {
		return p
	}
	f.view(func(st *state) {
		for _, u := range st.Users {
			if u.SolPerson == c.Person && !u.Disabled {
				p = principal{User: u.Name, Via: "sol", Write: true}
				return
			}
		}
	})
	return p
}

// acceptStream answers a dialed stream from the daemon. Refusals are plain API errors, so the
// dialer sees them before any Git traffic.
func (f *Forge) acceptStream(w http.ResponseWriter, r *http.Request) {
	if !sol.IsStream(r) {
		sol.WriteError(w, sol.Errorf("bad_request", "not a sol-stream upgrade"))
		return
	}
	name, dir, service, p, role, err := f.open(sol.CallerOf(r), r.URL.Path)
	if err != nil {
		sol.WriteError(w, err)
		return
	}
	conn, _, aerr := sol.AcceptStream(w, r)
	if aerr != nil {
		return
	}
	f.serveService(r.Context(), conn, name, dir, service, p, role)
}

// serveStream serves a stream that is already open (memsol hands dialed streams over this way).
// A refusal is sent as a Git ERR packet, which git prints as "remote error".
func (f *Forge) serveStream(ctx context.Context, conn net.Conn, c sol.Caller, path string) {
	name, dir, service, p, role, err := f.open(c, path)
	if err != nil {
		_ = writeErr(conn, err.Message)
		conn.Close()
		return
	}
	f.serveService(ctx, conn, name, dir, service, p, role)
}

func (f *Forge) serveService(ctx context.Context, conn net.Conn, name, dir, service string, p principal, role Role) {
	var cfg, env []string
	var before map[string]string
	if service == "receive-pack" {
		f.writes.RLock()
		defer f.writes.RUnlock()
		cfg, env = f.receiveArgs(p, name, role)
		before, _ = allRefs(ctx, dir)
	}
	if err := serveGit(ctx, conn, dir, service, cfg, env); err != nil {
		log.Printf("git %s %s: %v", service, name, err)
	}
	if service == "receive-pack" {
		f.recordPush(ctx, p, name, dir, before, "sol")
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
// stream. Hooks are off unless cfg (the push settings from receiveArgs) installs the policy
// hook; a push is checked with fsck and may not rewrite or delete a ref.
func serveGit(ctx context.Context, conn net.Conn, dir, service string, cfg, env []string) error {
	defer conn.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	args := []string{"-c", "core.hooksPath=" + os.DevNull, "-c", "transfer.hideRefs=refs/pull/"}
	args = append(append(args, cfg...), service)
	if service == "upload-pack" {
		args = append(args, "--strict")
	}
	cmd := exec.CommandContext(ctx, "git", append(args, ".")...)
	cmd.Dir = dir
	cmd.Env = append(gitEnv(), env...)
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
