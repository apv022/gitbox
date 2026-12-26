package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Sol's directory supplies the canonical device address and the current
// local proxy. A worker needs only this non-secret route, never Sol admin access.
type peerInfo struct {
	Name, ID, Alias, Host string
	Reachable, This       bool
}

func discoverRoute(ctx context.Context, peer, service string) (string, error) {
	if peer == "" {
		return "", errors.New("choose a paired device with -peer (see sol do sol.solnet.status --json)")
	}
	query := func(dst any, action string, args ...string) error {
		b, err := exec.CommandContext(ctx, "sol", append([]string{"do", action, "--json"}, args...)...).Output()
		if err != nil || json.Unmarshal(b, dst) != nil {
			return fmt.Errorf("cannot read %s from Sol; check pairing and the local daemon", action)
		}
		return nil
	}
	var status struct {
		Enabled bool
		Proxy   string
		Devices []peerInfo
	}
	if err := query(&status, "sol.solnet.status"); err != nil {
		return "", err
	}
	host, port, err := net.SplitHostPort(status.Proxy)
	if !status.Enabled || err != nil || host != "127.0.0.1" {
		return "", errors.New("enable Solnet and its loopback SOCKS proxy on this device")
	}
	var device peerInfo
	for _, d := range status.Devices {
		if !d.This && (peer == d.ID || peer == d.Host || peer == d.Name || peer == d.Alias) {
			if device.ID != "" {
				return "", errors.New("ambiguous device name; use its full device ID")
			}
			device = d
		}
	}
	if !device.Reachable || device.ID == "" {
		return "", errors.New("no reachable paired device matches -peer; check Solnet on both devices")
	}
	var directory struct {
		State    string
		Services []struct {
			Name           string
			HTTP, Contacts bool
			Port           int
		}
	}
	if err := query(&directory, "sol.solnet.services", "--device", device.ID); err != nil {
		return "", err
	}
	var apps []struct {
		ID      string
		Running bool
	}
	if err := query(&apps, "sol.apps.hosted", "--device", device.ID); err != nil {
		return "", err
	}
	running := false
	for _, a := range apps {
		if a.ID == "git" && a.Running {
			running = true
		}
	}
	if !running {
		return "", errors.New("GitBox is not running on the chosen device; open git there and retry")
	}
	for _, s := range directory.Services {
		if directory.State == "ready" && s.Name == service && s.HTTP && !s.Contacts {
			route := fmt.Sprintf("%s:%d,%s", device.Host, s.Port, port)
			if _, _, err := parseRoute(route); err != nil {
				return "", err
			}
			return route, nil
		}
	}
	return "", errors.New("no private HTTP service matches -service; verify the GitBox listener and sol service list on the host")
}

var routePattern = regexp.MustCompile(`^([a-z0-9-]+-[a-f0-9]{16}\.sol):([0-9]{1,5}),([0-9]{1,5})$`)
var runnerGrant = regexp.MustCompile(`^rbg_([a-f0-9]{12})_[a-z2-7]{39}$`)

func parseRoute(route string) (string, string, error) {
	parts := routePattern.FindStringSubmatch(route)
	if parts != nil {
		port, _ := strconv.Atoi(parts[2])
		proxy, _ := strconv.Atoi(parts[3])
		if port > 0 && port <= 65535 && proxy > 0 && proxy <= 65535 {
			return parts[1] + ":" + parts[2], "socks5h://127.0.0.1:" + parts[3], nil
		}
	}
	return "", "", errors.New("invalid route; use ritbox discover on the paired client")
}

func setupRemote(cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	peer := fs.String("peer", "", "paired GitBox device name or ID")
	service := fs.String("service", "gitbox-web", "private HTTP service")
	route := fs.String("route", "", "trusted paired client's discovery result")
	repo := fs.String("repo", "", "repository name")
	clone := fs.String("clone", "", "clone into a new directory instead of configuring this checkout")
	branch := fs.String("branch", "", "branch for clone")
	remote := fs.String("remote", "origin", "origin or gitbox")
	dry := fs.Bool("dry-run", false, "preview without accepting credentials or writing")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || (*peer != "" && *route != "") || (cmd == "discover" && *route != "") {
		return errors.New("use -peer or a previously discovered -route; see ritbox help")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if *route == "" {
		found, err := discoverRoute(ctx, *peer, *service)
		if err != nil {
			return err
		}
		*route = found
	}
	if cmd == "discover" {
		fmt.Println(*route)
		return nil
	}
	host, proxy, err := parseRoute(*route)
	if err != nil {
		return err
	}
	if !validRepo(*repo) || (*remote != "origin" && *remote != "gitbox") || (*branch != "" && (*clone == "" || !validBranch(*branch))) {
		return errors.New("choose a valid -repo and -remote origin or gitbox; -branch requires -clone")
	}
	if bypassesProxy(host) {
		return errors.New("NO_PROXY would bypass the private Solnet route; use a clean worker environment for all Git operations")
	}
	path := *repo + ".git"
	url := "http://" + host + "/" + path
	git := func(in string, args ...string) (string, error) {
		c := exec.CommandContext(ctx, "git", args...)
		c.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		c.Stdin = strings.NewReader(in)
		out, err := c.Output()
		return strings.TrimSuffix(string(out), "\n"), err
	}
	// Never silently retarget a checkout or follow a global URL rewrite.
	if _, err := git("", "config", "--get-regexp", `^url\..*\.(insteadof|pushinsteadof)$`); !noConfig(err) {
		return errors.New("cannot guarantee the Git destination; use a clean Git configuration without URL rewrites")
	}
	if *clone == "" {
		if inside, err := git("", "rev-parse", "--is-inside-work-tree"); err != nil || inside != "true" {
			return errors.New("run in a trusted Git checkout or supply -clone DIR")
		}
		if err := checkRemote(ctx, *remote, url); err != nil {
			return err
		}
	} else if _, err := os.Lstat(*clone); !os.IsNotExist(err) {
		return errors.New("choose a new directory for -clone")
	}
	if *dry {
		fmt.Printf("%s → %s via %s (no changes)\n", *remote, url, proxy)
		return nil
	}
	if fi, _ := os.Stdin.Stat(); fi != nil && fi.Mode()&os.ModeCharDevice != 0 {
		return errors.New("pipe the owner's git.runner.grant JSON on stdin; never type a token here")
	}
	var grant struct{ User, Token, Repository string }
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, 4097))
	if err != nil || len(raw) > 4096 || json.Unmarshal(raw, &grant) != nil || !runnerGrant.MatchString(grant.Token) || !validUser(grant.User) || grant.User == "owner" || grant.Repository != *repo {
		return errors.New("expected a fresh Git-only runner grant for this repository on stdin")
	}
	id := runnerGrant.FindStringSubmatch(grant.Token)[1]
	fmt.Fprintf(os.Stderr, "Runner grant ID %s · revoke on the host with sol do git.token.revoke --id %s --json\n", id, id)
	// Check the grant on the selected route without involving any Git credential helpers.
	if err := verifyRunner(ctx, url, proxy, grant.User, grant.Token); err != nil {
		return err
	}
	key := "credential." + url + "."
	settings := [][2]string{
		{"remote." + *remote + ".proxy", proxy}, {"http." + url + ".followRedirects", "false"},
		{key + "useHttpPath", "true"}, {key + "username", grant.User}, {key + "helper", ""}, {key + "helper", "cache --timeout=3600"},
	}
	cache := fmt.Sprintf("protocol=http\nhost=%s\npath=%s\nusername=%s\n", host, path, grant.User)
	if _, err := git(cache+"password="+grant.Token+"\n\n", "credential-cache", "--timeout=3600", "store"); err != nil {
		return errors.New("Git's memory credential cache is unavailable; check HOME and git-credential-cache")
	}
	ok := false
	defer func() {
		if !ok {
			git(cache+"\n", "credential-cache", "erase")
		}
	}()
	if *clone != "" {
		args := []string{"clone", "--origin", *remote}
		if *branch != "" {
			args = append(args, "--branch", *branch)
		}
		for _, kv := range settings {
			args = append(args, "--config", kv[0]+"="+kv[1])
		}
		args = append(args, "--", url, *clone)
		if _, err := git("", args...); err != nil {
			return errors.New("clone failed; check the branch, proxy and credential cache")
		}
	} else {
		if _, err := git("", "remote", "get-url", *remote); err != nil {
			if _, err := git("", "remote", "add", *remote, url); err != nil {
				return errors.New("cannot add the GitBox remote")
			}
		}
		for i, kv := range settings {
			mode := "--replace-all"
			if i == len(settings)-1 {
				mode = "--add"
			}
			if _, err := git("", "config", "--local", mode, kv[0], kv[1]); err != nil {
				return errors.New("could not configure the checkout; check local Git settings")
			}
		}
		if _, err := git("", "ls-remote", *remote); err != nil {
			return errors.New("Git cannot read the configured remote; check NO_PROXY and your Solnet proxy")
		}
	}
	ok = true
	fmt.Printf("%s → %s · %s · cached in memory for one hour. No push performed.\n", *remote, url, grant.User)
	return nil
}

func noConfig(err error) bool { var e *exec.ExitError; return errors.As(err, &e) && e.ExitCode() == 1 }

func checkRemote(ctx context.Context, name, url string) error {
	conflict := errors.New("existing remote differs or has push overrides; keep it and use -remote gitbox or a clean checkout")
	get := func(args ...string) (string, error) {
		b, err := exec.CommandContext(ctx, "git", args...).Output()
		return string(b), err
	}
	if _, err := get("config", "--get-regexp", "^remote\\."+name+"\\.(push|pushurl|mirror)$"); !noConfig(err) {
		return conflict
	}
	if _, err := get("config", "--get-all", "remote."+name+".url"); noConfig(err) {
		return nil
	}
	for _, args := range [][]string{{"remote", "get-url", "--all", name}, {"remote", "get-url", "--push", "--all", name}} {
		if value, err := get(args...); err != nil || value != url+"\n" {
			return conflict
		}
	}
	return nil
}

func verifyRunner(ctx context.Context, raw, proxy, user, secret string) error {
	p, _ := url.Parse(proxy)
	t := &http.Transport{Proxy: http.ProxyURL(p)}
	defer t.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, "GET", raw+"/info/refs?service=git-receive-pack", nil)
	if err != nil {
		return errors.New("invalid repository URL")
	}
	req.SetBasicAuth(user, secret)
	res, err := t.RoundTrip(req)
	if err != nil {
		return errors.New("GitBox unreachable through the local Solnet proxy; check the route from this shell")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/x-git-receive-pack-advertisement" {
		return errors.New("GitBox refused the grant; check repository, writer membership, expiry and revocation")
	}
	return nil
}

// libcurl can bypass even a remote-specific SOCKS proxy via NO_PROXY.
func bypassesProxy(addr string) bool {
	host, _, _ := net.SplitHostPort(addr)
	for _, key := range []string{"no_proxy", "NO_PROXY"} {
		for _, part := range strings.FieldsFunc(strings.ToLower(os.Getenv(key)), func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
			name := strings.TrimLeft(strings.SplitN(part, ":", 2)[0], "*.")
			if part == "*" || name == host || strings.HasSuffix(host, "."+name) {
				return true
			}
		}
	}
	return false
}
