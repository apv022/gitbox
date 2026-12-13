package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/apv022/sol/sdk/go/sol"
)

// helperName is the program name git runs for sol:// remotes (gitremote-helpers(7)).
const helperName = "git-remote-sol"

var solID = regexp.MustCompile("^[a-z2-7]{52}$")

// target is a parsed remote: sol://<person>/<repo> or sol://<person>/<device>/<repo>.
type target struct{ person, device, repo string }

func parseRemote(raw string) (target, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "sol" || u.User != nil || u.Port() != "" || u.RawQuery != "" || u.Fragment != "" {
		return target{}, fmt.Errorf("want sol://<person>[/<device>]/<repo>, got %q", raw)
	}
	var t target
	parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	switch len(parts) {
	case 1:
		t = target{person: u.Host, repo: parts[0]}
	case 2:
		t = target{person: u.Host, device: parts[0], repo: parts[1]}
	default:
		return target{}, fmt.Errorf("want sol://<person>[/<device>]/<repo>, got %q", raw)
	}
	t.repo = strings.TrimSuffix(t.repo, ".git")
	if !solID.MatchString(t.person) || (t.device != "" && !solID.MatchString(t.device)) || !valid.MatchString(t.repo) || strings.HasSuffix(t.repo, ".git") {
		return target{}, fmt.Errorf("bad person, device or repository in %q", raw)
	}
	return t, nil
}

// remoteHelper speaks git's remote-helper protocol with the "connect" capability: git sends
// "connect git-upload-pack" (or receive-pack), the helper dials the peer's ritbox over Sol and
// then only copies bytes. Pack negotiation stays between the two system Gits. args are the
// remote name and URL git passes.
func remoteHelper(ctx context.Context, api sol.API, args []string, in io.Reader, out io.Writer) error {
	if len(args) != 2 {
		return fmt.Errorf("usage: %s <remote> sol://<person>[/<device>]/<repo>", helperName)
	}
	t, err := parseRemote(args[1])
	if err != nil {
		return err
	}
	r := bufio.NewReader(in)
	for {
		line, err := r.ReadString('\n')
		if err != nil && line == "" {
			if err == io.EOF {
				return nil
			}
			return err
		}
		line = strings.TrimSuffix(line, "\n")
		switch {
		case line == "":
			return nil
		case line == "capabilities":
			if _, err := io.WriteString(out, "connect\n\n"); err != nil {
				return err
			}
		case strings.HasPrefix(line, "connect "):
			service, ok := strings.CutPrefix(strings.TrimPrefix(line, "connect "), "git-")
			if !ok || (service != "upload-pack" && service != "receive-pack") {
				return fmt.Errorf("unsupported service %q", line)
			}
			conn, err := api.Dial(ctx, sol.DialRequest{Person: t.person, Device: t.device, App: appID, Path: "/git/" + service + "/" + t.repo})
			if err != nil {
				return err
			}
			defer conn.Close()
			if _, err := io.WriteString(out, "\n"); err != nil {
				return err
			}
			// Sol streams have no half-close: when git stops writing, keep reading until the
			// far side's service exits and closes the stream.
			go func() { _, _ = io.Copy(conn, r) }()
			_, err = io.Copy(out, conn)
			return err
		default:
			return fmt.Errorf("unsupported command %q", line)
		}
	}
}

// helperMain runs the remote helper with the Sol API from the environment.
func helperMain(args []string) int {
	api, err := sol.FromEnv()
	if err == nil {
		err = remoteHelper(context.Background(), api, args, os.Stdin, os.Stdout)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", helperName, err)
		return 1
	}
	return 0
}
