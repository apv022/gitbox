package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Connections live only in this running forge, outside state, backups and Git config.
// Keep credentials separate from the view passed to templates and Sol.
type githubView struct {
	Destination, Visibility, URL, LastPush string
}
type githubLink struct {
	view  githubView
	id    int64
	token string
}
type githubStore struct {
	mu     sync.Mutex
	links  map[string]*githubLink
	client *githubClient
}
type githubClient struct{ api, web string }

func (g *githubStore) get(name string) *githubLink {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.links[name] // immutable snapshots
}
func (g *githubStore) replace(name string, old, next *githubLink) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.links[name] != old {
		return false
	}
	if g.links == nil {
		g.links = make(map[string]*githubLink)
	}
	if next == nil {
		delete(g.links, name)
	} else {
		g.links[name] = next
	}
	return true
}

var githubName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,38}/[a-zA-Z0-9_.-]{1,100}$`)
var fineGrained = regexp.MustCompile(`^github_pat_[a-zA-Z0-9_]{20,255}$`)

func validDestination(dest string) bool {
	return githubName.MatchString(dest) && !strings.Contains(dest, "..") && !strings.HasSuffix(dest, "/.") && !strings.HasSuffix(strings.ToLower(dest), ".git")
}

func (c githubClient) inspect(ctx context.Context, dest, token string) (*githubLink, error) {
	if !fineGrained.MatchString(token) {
		return nil, fail("bad_request", "enter a fine-grained GitHub token")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", c.api+"/repos/"+dest, nil)
	if err != nil {
		return nil, fail("bad_request", "invalid destination")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return nil, fail("conflict", "GitHub unavailable; check connectivity and retry")
	}
	defer res.Body.Close()
	if res.StatusCode == 401 || res.StatusCode == 403 || res.StatusCode == 404 {
		return nil, fail("forbidden", "GitHub denied access; check the repository, token expiry and permissions, then reconnect")
	}
	var meta struct {
		ID                 int64
		Name               string `json:"full_name"`
		Visibility         string
		Archived, Disabled bool
		Permissions        struct{ Push bool }
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&meta) != nil || meta.ID <= 0 || !strings.EqualFold(meta.Name, dest) ||
		(meta.Visibility != "private" && meta.Visibility != "public" && meta.Visibility != "internal") {
		return nil, fail("conflict", "could not verify the GitHub destination; check for a rename or transfer")
	}
	if meta.Archived || meta.Disabled || !meta.Permissions.Push {
		return nil, fail("forbidden", "GitHub repository is read-only or push access is missing")
	}
	return &githubLink{view: githubView{Destination: dest, Visibility: meta.Visibility, URL: c.web + "/" + dest}, id: meta.ID, token: token}, nil
}

// Run in an empty bare repository so local url.insteadOf, hooks, helpers and
// extra push refspecs cannot affect the destination. Only share the object store.
func (c githubClient) push(ctx context.Context, dir string, link *githubLink, oid, branch string) error {
	tmp, err := os.MkdirTemp("", "gitbox-publish-")
	if err != nil {
		return fail("conflict", "cannot prepare GitHub push")
	}
	defer os.RemoveAll(tmp)
	if _, err := runGit(ctx, tmp, 1024, nil, "init", "--bare", "--template=", "--quiet"); err != nil {
		return fail("conflict", "cannot initialize GitHub push")
	}
	auth := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + link.token))
	env := []string{"GIT_OBJECT_DIRECTORY=" + filepath.Join(dir, "objects"), "GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http." + link.view.URL + ".git.extraHeader", "GIT_CONFIG_VALUE_0=Authorization: Basic " + auth}
	// Never return Git or remote output, even on authentication failure.
	if _, err := runGit(ctx, tmp, 1024, env, "-c", "http.followRedirects=false", "-c", "credential.helper=",
		"push", "--no-force", "--no-follow-tags", "--recurse-submodules=no", link.view.URL+".git", oid+":refs/heads/"+branch); err != nil {
		return fail("conflict", "GitHub push failed; check connectivity, Contents write permission, branch rules and divergent history before retrying")
	}
	return nil
}

type githubArgs struct {
	Name, Destination, Visibility, Branch string
	reviewedCommit                        string // web form snapshot, never decoded from Sol action arguments
}

func (f *Forge) githubOp(ctx context.Context, p principal, op string, in githubArgs, token string, dry bool) (githubView, error) {
	var empty githubView
	if err := f.needOwner(p); err != nil {
		return empty, err
	}
	dir, _, err := f.need(p, in.Name, RoleAdmin)
	if err != nil {
		return empty, err
	}
	g := &f.github
	client := githubClient{"https://api.github.com", "https://github.com"}
	if g.client != nil {
		client = *g.client
	}
	old := g.get(in.Name)
	changed := fail("conflict", "GitHub connection changed; reload settings and confirm the destination")
	if op == "connect" {
		if !validDestination(in.Destination) {
			return empty, fail("bad_request", "invalid GitHub owner/repository")
		}
		if dry {
			return githubView{Destination: in.Destination}, nil
		}
		// An action may refresh the current connection, never submit or retarget a secret.
		if token == "" && old != nil && old.view.Destination == in.Destination {
			token = old.token
		} else if old != nil {
			return empty, fail("conflict", "disconnect the existing GitHub destination first")
		}
		if token == "" {
			return empty, fail("bad_request", "enter a token privately in repository settings")
		}
		next, err := client.inspect(ctx, in.Destination, token)
		if err != nil {
			if old != nil && errCode(err) == "forbidden" {
				g.replace(in.Name, old, nil)
			}
			return empty, err
		}
		if old != nil && (old.id != next.id || old.view.Visibility != next.view.Visibility) {
			g.replace(in.Name, old, nil)
			return empty, changed
		}
		if old != nil {
			next.view.LastPush = old.view.LastPush
		}
		if !g.replace(in.Name, old, next) {
			return empty, changed
		}
		f.audit(p, "github.connect", in.Name, in.Destination+" "+next.view.Visibility)
		return next.view, nil
	}
	if old == nil {
		return empty, fail("conflict", "connect GitHub in repository settings first")
	}
	if op == "disconnect" {
		if !dry {
			if !g.replace(in.Name, old, nil) {
				return empty, changed
			}
			f.audit(p, "github.disconnect", in.Name, old.view.Destination)
		}
		return empty, nil
	}
	if op != "push" || in.Destination != old.view.Destination || in.Visibility != old.view.Visibility {
		return empty, changed
	}
	if !validBranch(in.Branch) {
		return empty, fail("bad_request", "choose a local branch")
	}
	ref, err := runGit(ctx, dir, 128, nil, "show-ref", "--verify", "--hash", "refs/heads/"+in.Branch)
	oid := strings.TrimSpace(string(ref.out))
	if err != nil || !hexID.MatchString(oid) {
		return empty, fail("bad_request", "local branch does not exist")
	}
	if in.reviewedCommit != "" && in.reviewedCommit != oid {
		return empty, fail("conflict", "branch changed since review; reload settings and review its new tip")
	}
	if dry {
		return old.view, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	next, err := client.inspect(ctx, in.Destination, old.token)
	if err != nil {
		if errCode(err) == "forbidden" {
			g.replace(in.Name, old, nil)
		}
		return empty, err
	}
	if next.id != old.id || next.view.Visibility != in.Visibility {
		g.replace(in.Name, old, nil)
		return empty, fail("conflict", "GitHub identity or visibility changed; reconnect to review")
	}
	if g.get(in.Name) != old {
		return empty, changed
	}
	detail := in.Destination + " " + in.Visibility + " " + in.Branch + " " + oid
	if err := client.push(ctx, dir, old, oid, in.Branch); err != nil {
		f.audit(p, "github.push.failed", in.Name, detail)
		return empty, err
	}
	next.view.LastPush = in.Branch + " " + oid + " " + f.now().UTC().Format(time.RFC3339)
	g.replace(in.Name, old, next)
	f.audit(p, "github.push", in.Name, detail)
	return next.view, nil
}
