package main

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Smart HTTP Git (gitprotocol-http(5)) for ordinary clients: https://host/<repo>.git. System
// Git does all protocol and pack work with --stateless-rpc; ritbox only authenticates, checks
// the role and starts the one service. Credentials are a user name and a token (HTTP Basic).
// Pushes run the same policy hook as Sol pushes. Anonymous pushes are never accepted.

var gitPath = regexp.MustCompile(`^/([A-Za-z0-9][A-Za-z0-9._-]{0,79})\.git/(info/refs|git-upload-pack|git-receive-pack)$`)
var gitProtocol = regexp.MustCompile(`^[A-Za-z0-9=:,._-]{1,64}$`)

// webPrincipal authenticates an HTTP request on the public listener: Basic credentials (user
// and token) or a session cookie. Sol headers are never trusted here.
func (f *Forge) webPrincipal(r *http.Request) (principal, *session, error) {
	if user, pass, ok := r.BasicAuth(); ok {
		if strings.HasPrefix(pass, "rbg_") {
			if m := gitPath.FindStringSubmatch(r.URL.Path); m != nil {
				if p, ok := f.runnerPrincipal(user, pass, m[1]); ok {
					return p, nil, nil
				}
			}
			return principal{}, nil, fail("unauthorized", "bad credentials")
		}
		p, ok := f.checkToken(user, pass)
		if !ok {
			return principal{}, nil, fail("unauthorized", "bad credentials")
		}
		return p, nil, nil
	}
	if s := f.session(r); s != nil {
		return s.p, s, nil
	}
	return principal{Via: "anonymous"}, nil, nil
}

func (f *Forge) serveGitHTTP(w http.ResponseWriter, r *http.Request, p principal, m []string) {
	repo, op := m[1], m[2]
	service := ""
	switch op {
	case "info/refs":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		service = strings.TrimPrefix(r.URL.Query().Get("service"), "git-")
		if service != "upload-pack" && service != "receive-pack" {
			http.Error(w, "smart HTTP only: use git 1.6.6 or newer", http.StatusForbidden)
			return
		}
	default:
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		service = strings.TrimPrefix(op, "git-")
	}
	need := RoleRead
	if service == "receive-pack" {
		need = RoleWrite
		if p.anonymous() {
			challenge(w, f.cfg.SiteName)
			return
		}
	}
	dir, role, err := f.need(p, repo, need)
	if err != nil {
		if p.anonymous() {
			// The same answer whether the repository is private or missing.
			challenge(w, f.cfg.SiteName)
			return
		}
		http.Error(w, err.Error(), httpStatus(err))
		return
	}
	var cfg, env []string
	// Advertise only branches and tags to non-owner readers. Negotiate
	// classic upload-pack here so hidden object IDs are not v2 fetch targets.
	if service == "upload-pack" && !f.isOwner(p) {
		cfg = append(cfg, "-c", "uploadpack.hideRefs=refs/", "-c", "uploadpack.hideRefs=!refs/heads/", "-c", "uploadpack.hideRefs=!refs/tags/", "-c", "uploadpack.allowAnySHA1InWant=false", "-c", "uploadpack.allowReachableSHA1InWant=false", "-c", "uploadpack.allowTipSHA1InWant=false")
	} else if v := r.Header.Get("Git-Protocol"); v != "" && gitProtocol.MatchString(v) {
		env = append(env, "GIT_PROTOCOL="+v)
	}
	if service == "receive-pack" {
		f.writes.RLock()
		defer f.writes.RUnlock()
		c, e := f.receiveArgs(p, repo, role)
		cfg, env = c, append(env, e...)
	}
	w.Header().Set("Cache-Control", "no-cache, max-age=0, must-revalidate")
	if op == "info/refs" {
		w.Header().Set("Content-Type", "application/x-git-"+service+"-advertisement")
		pkt := "# service=git-" + service + "\n"
		fmt.Fprintf(w, "%04x%s0000", len(pkt)+4, pkt)
		if err := runService(r.Context(), w, nil, dir, service, cfg, env, true); err != nil {
			log.Printf("git http %s %s advertise: %v", service, repo, err)
		}
		return
	}
	var body io.Reader = r.Body
	limit := int64(10 << 20)
	if service == "receive-pack" {
		limit = f.cfg.MaxPush
	}
	body = http.MaxBytesReader(w, r.Body, limit)
	if r.Header.Get("Content-Encoding") == "gzip" {
		zr, err := gzip.NewReader(body)
		if err != nil {
			http.Error(w, "bad gzip body", http.StatusBadRequest)
			return
		}
		defer zr.Close()
		body = io.LimitReader(zr, limit)
	}
	w.Header().Set("Content-Type", "application/x-git-"+service+"-result")
	var before map[string]string
	if service == "receive-pack" {
		before, _ = allRefs(r.Context(), dir)
	}
	if err := runService(r.Context(), w, body, dir, service, cfg, env, false); err != nil {
		log.Printf("git http %s %s: %v", service, repo, err)
	}
	if service == "receive-pack" {
		f.recordPush(r.Context(), p, repo, dir, before, "https")
	}
}

func challenge(w http.ResponseWriter, realm string) {
	w.Header().Set("WWW-Authenticate", fmt.Sprintf("Basic realm=%q", realm))
	http.Error(w, "authentication required", http.StatusUnauthorized)
}

// runService runs one stateless Git service. A client that goes away stops Git; Git's own
// cleanup (and the compare-and-swap of ref updates) keeps the repository intact.
func runService(ctx context.Context, w io.Writer, in io.Reader, dir, service string, cfg, env []string, advertise bool) error {
	ctx, cancel := context.WithTimeout(ctx, time.Hour)
	defer cancel()
	args := append([]string{"-c", "core.hooksPath=" + os.DevNull, "-c", "transfer.hideRefs=refs/pull/"}, cfg...)
	args = append(args, service, "--stateless-rpc")
	if advertise {
		args = append(args, "--advertise-refs")
	} else if service == "upload-pack" {
		args = append(args, "--strict")
	}
	cmd := exec.CommandContext(ctx, "git", append(args, ".")...)
	cmd.Dir = dir
	cmd.Env = append(gitEnv(), env...)
	cmd.Stdin = in
	cmd.Stdout = &sink{w: flushWriter{w}}
	var stderr strings.Builder
	cmd.Stderr = &limitWriter{w: &stderr, n: 4 << 10}
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

type flushWriter struct{ w io.Writer }

func (f flushWriter) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	if fl, ok := f.w.(http.Flusher); ok {
		fl.Flush()
	}
	return n, err
}
