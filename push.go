package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Pushes keep system Git in charge: receive-pack takes the pack, checks every object with fsck,
// refuses non-fast-forward updates and deletions, and runs one hook before it moves any ref:
// pre-receive, which is this binary with the push policy of the person pushing. The hook can
// only say no; it never changes a ref itself.

const hookArg = "__pre-receive"

// pushPolicy is what the pre-receive hook enforces for one push.
type pushPolicy struct {
	Actor     string       `json:"actor"`
	Admin     bool         `json:"admin"`
	Protected []Protection `json:"protected,omitempty"`
	Mirror    bool         `json:"mirror,omitempty"`
}

// writeHook installs hooks/pre-receive, a two-line script that runs this binary.
func (f *Forge) writeHook() error {
	if strings.ContainsAny(f.exe, "'\n") {
		return errors.New("the ritbox binary path must not contain quotes or newlines")
	}
	script := "#!/bin/sh\nexec '" + f.exe + "' " + hookArg + "\n"
	p := filepath.Join(f.hooksDir(), "pre-receive")
	if b, err := os.ReadFile(p); err == nil && string(b) == script {
		return nil
	}
	return writeFileAtomic(p, []byte(script), 0o700)
}

func (f *Forge) hooksDir() string { return filepath.Join(f.root, "hooks") }

// receiveArgs are the Git config and environment for a push by p into repo.
func (f *Forge) receiveArgs(p principal, repo string, role Role) (cfg []string, env []string) {
	var pol pushPolicy
	f.view(func(st *state) {
		m := st.meta(repo)
		pol = pushPolicy{Actor: p.name(), Admin: role >= RoleAdmin, Protected: m.Protected, Mirror: m.Mirror != ""}
		if m.RequireCI {
			pol.Protected = append([]Protection(nil), m.Protected...)
			for i := range pol.Protected {
				pol.Protected[i].Push = "nobody"
			}
		}
	})
	b, _ := json.Marshal(pol)
	cfg = []string{"-c", "core.hooksPath=" + f.hooksDir(), "-c", "receive.fsckObjects=true",
		"-c", "receive.denyNonFastForwards=true", "-c", "receive.denyDeletes=true",
		"-c", "receive.advertisePushOptions=false", "-c", "receive.certNonceSeed="}
	env = []string{"RITBOX_POLICY=" + string(b)}
	return cfg, env
}

// preReceive is the hook: it reads "<old> <new> <ref>" lines and refuses the whole push if any
// update breaks the policy. Its stderr reaches the pusher as "remote:" lines.
func preReceive(policy string, in io.Reader, errw io.Writer) int {
	var pol pushPolicy
	if err := json.Unmarshal([]byte(policy), &pol); err != nil {
		fmt.Fprintln(errw, "ritbox: no push policy; refusing")
		return 1
	}
	meta := RepoMeta{Protected: pol.Protected}
	sc := bufio.NewScanner(in)
	bad := 0
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 3 {
			fmt.Fprintln(errw, "ritbox: malformed update")
			return 1
		}
		old, nw, ref := f[0], f[1], f[2]
		if pol.Mirror {
			fmt.Fprintf(errw, "ritbox: %s: this repository is a read-only mirror\n", ref)
			bad++
			continue
		}
		if why := refRule(meta, pol.Admin, old, nw, ref); why != "" {
			fmt.Fprintf(errw, "ritbox: %s: %s\n", ref, why)
			bad++
		}
	}
	if bad > 0 {
		return 1
	}
	return 0
}

func zeroID(id string) bool { return strings.Trim(id, "0") == "" }

// refRule says why one ref update is refused, or "" if it is allowed.
func refRule(m RepoMeta, admin bool, old, nw, ref string) string {
	if zeroID(nw) {
		return "deleting refs is not allowed"
	}
	if tag, ok := strings.CutPrefix(ref, "refs/tags/"); ok {
		if !validRev(tag) {
			return "invalid tag name"
		}
		if !zeroID(old) {
			return "tags cannot be moved"
		}
		return ""
	}
	branch, ok := strings.CutPrefix(ref, "refs/heads/")
	if !ok {
		return "only branches and tags may be pushed"
	}
	if !validBranch(branch) {
		return "invalid branch name"
	}
	if p, ok := m.protected(branch); ok {
		if p.Push == "nobody" || !admin {
			return "branch is protected: open a pull request"
		}
	}
	return ""
}

// refChanges lists what moved between two ref snapshots, for the activity record.
func refChanges(before, after map[string]string) string {
	var out []string
	for name, id := range after {
		if before[name] != id {
			old := before[name]
			if old == "" {
				old = "new"
			} else {
				old = old[:min(10, len(old))]
			}
			out = append(out, fmt.Sprintf("%s %s..%s", name, old, id[:min(10, len(id))]))
		}
	}
	for name := range before {
		if _, ok := after[name]; !ok {
			out = append(out, name+" deleted")
		}
	}
	sort.Strings(out)
	return strings.Join(out, "; ")
}

// recordPush notes a push that moved refs.
func (f *Forge) recordPush(ctx context.Context, p principal, repo, dir string, before map[string]string, via string) {
	after, err := allRefs(context.WithoutCancel(ctx), dir)
	if err != nil {
		return
	}
	if ch := refChanges(before, after); ch != "" {
		f.audit(p, "push", repo, via+": "+ch)
	}
}
