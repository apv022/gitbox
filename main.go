// Command ritbox manages private bare repositories through owner-only Sol actions and serves
// them to the owner's own devices over Sol streams. Run as git-remote-sol it is the client side.
package main

import (
	"context"
	_ "embed"
	"errors"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/apv022/sol/sdk/go/sol"
)

//go:embed app.json
var manifest []byte
var valid = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._-]{0,79}$")

type store string

func (s store) handler() http.Handler {
	m, err := sol.ParseManifest(manifest)
	if err != nil {
		panic(err)
	}
	a := sol.NewActions(m)
	mux := http.NewServeMux()
	mux.Handle("/_sol/actions/", a)
	mux.HandleFunc("/git/", s.acceptStream)
	for _, op := range []string{"list", "create", "branches"} {
		a.Handle("git."+op, func(ctx context.Context, c sol.Call) (any, error) {
			if !c.Caller.Self {
				return nil, sol.Errorf("forbidden", "owner only")
			}
			return s.run(ctx, op, c)
		})
	}
	return mux
}

func (s store) run(ctx context.Context, op string, c sol.Call) (any, error) {
	if op == "list" {
		dirs, err := os.ReadDir(string(s))
		if err != nil {
			return nil, err
		}
		names := []string{}
		for _, d := range dirs {
			if name, ok := strings.CutSuffix(d.Name(), ".git"); ok && d.IsDir() && valid.MatchString(name) {
				names = append(names, name)
			}
		}
		return names, nil
	}
	var arg struct{ Name string }
	if c.Decode(&arg) != nil || !valid.MatchString(arg.Name) || strings.HasSuffix(arg.Name, ".git") {
		return nil, sol.Errorf("bad_request", "invalid repository name")
	}
	dir := filepath.Join(string(s), arg.Name+".git")
	if op == "create" {
		if c.DryRun {
			return map[string]string{"would_create": arg.Name}, nil
		}
		if err := os.Mkdir(dir, 0700); err != nil {
			if errors.Is(err, os.ErrExist) {
				return nil, sol.Errorf("conflict", "repository exists")
			}
			return nil, err
		}
		if _, err := git(ctx, dir, "init", "--quiet", "--bare", "--initial-branch=main", "--template="); err != nil {
			os.RemoveAll(dir)
			return nil, err
		}
		return map[string]string{"created": arg.Name}, nil
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return nil, sol.Errorf("not_found", "unknown repository")
	}
	b, err := git(ctx, dir, "for-each-ref", "--format=%(refname:strip=2) %(objectname)", "refs/heads/")
	if err != nil {
		return nil, err
	}
	refs := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		if name, id, ok := strings.Cut(line, " "); ok {
			refs[name] = id
		}
	}
	return refs, nil
}

func git(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = gitEnv()
	return cmd.Output()
}

// gitEnv keeps the user's and system Git config away from repository operations.
func gitEnv() []string {
	return []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}
}

func main() {
	if filepath.Base(os.Args[0]) == helperName {
		os.Exit(helperMain(os.Args[1:]))
	}
	api, err := sol.FromEnv()
	if err != nil {
		log.Fatal(err)
	}
	os.Unsetenv("SOL_APP_TOKEN")
	root := os.Getenv("SOL_APP_DATA")
	if !filepath.IsAbs(root) {
		log.Fatal("missing absolute SOL_APP_DATA")
	}
	dir := filepath.Join(root, "repos")
	if err := os.MkdirAll(dir, 0700); err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := sol.Serve(ctx, api, store(dir).handler()); err != nil {
		log.Fatal(err)
	}
}
