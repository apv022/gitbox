package main

import (
	"context"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
)

const checkStateKey = "gitbox.checks.v1"
const maxRepoChecks = 512

var fullCommit = regexp.MustCompile("^(?:[0-9a-f]{40}|[0-9a-f]{64})$")

type commitCheck struct {
	Commit  string `json:"commit"`
	Name    string `json:"name"`
	Attempt int    `json:"attempt"`
	State   string `json:"state"`
	Summary string `json:"summary,omitempty"`
}

type storedChecks map[string]map[string]commitCheck

func getChecks(st *state) (storedChecks, error) {
	c := make(storedChecks)
	if b := st.Extra[checkStateKey]; len(b) != 0 {
		if err := json.Unmarshal(b, &c); err != nil {
			return nil, err
		}
		if c == nil {
			c = make(storedChecks)
		}
	}
	return c, nil
}

func terminalCheck(s string) bool {
	return s == "success" || s == "failure" || s == "canceled"
}

func validateCheck(old commitCheck, exists bool, next commitCheck) error {
	switch {
	case !exists:
		if next.Attempt == 1 && next.State == "pending" {
			return nil
		}
	case old == next:
		return nil
	case terminalCheck(old.State):
		if next.Attempt > 0 && next.Attempt-1 == old.Attempt && next.State == "pending" {
			return nil
		}
	case next.Attempt == old.Attempt:
		if old.State == "pending" && next.State == "running" || terminalCheck(next.State) {
			return nil
		}
	}
	return fail("conflict", "stale or invalid check transition")
}

// reportCheck records owner-attested status only; it cannot run anything or grant merge.
func (f *Forge) reportCheck(ctx context.Context, p principal, repo string, next commitCheck, dry bool) error {
	if p.Agent || p.Via != "sol-action" {
		return fail("forbidden", "owner Sol action required")
	}
	if err := f.needOwner(p); err != nil {
		return err
	}
	dir, _, err := f.need(p, repo, RoleAdmin)
	if err != nil {
		return err
	}
	if !fullCommit.MatchString(next.Commit) || !valid.MatchString(next.Name) || next.Attempt < 1 || len(next.Summary) > 512 || strings.ContainsAny(next.Summary, "\r\n\x00") {
		return fail("bad_request", "require a full commit, check name, positive attempt and short single-line summary")
	}
	resolved, err := resolve(ctx, dir, next.Commit)
	if err != nil || resolved != next.Commit {
		return fail("not_found", "commit not found")
	}
	key := next.Commit + ":" + next.Name
	fn := func(st *state) error {
		c, err := getChecks(st)
		if err != nil {
			return err
		}
		if c[repo] == nil {
			c[repo] = make(map[string]commitCheck)
		}
		old, exists := c[repo][key]
		if !exists && len(c[repo]) >= maxRepoChecks {
			return fail("conflict", "repository check limit reached")
		}
		if err := validateCheck(old, exists, next); err != nil {
			return err
		}
		if dry || exists && old == next {
			return nil
		}
		c[repo][key] = next
		b, err := json.Marshal(c)
		if err != nil {
			return err
		}
		if st.Extra == nil {
			st.Extra = make(map[string]json.RawMessage)
		}
		st.Extra[checkStateKey] = b
		return nil
	}
	if dry {
		f.lock()
		defer f.mu.Unlock()
		return fn(f.st)
	}
	f.writes.RLock()
	defer f.writes.RUnlock()
	return f.update(fn)
}

func (f *Forge) checksFor(p principal, repo, commit string) ([]commitCheck, error) {
	if _, _, err := f.need(p, repo, RoleRead); err != nil {
		return nil, err
	}
	if !fullCommit.MatchString(commit) {
		return nil, fail("bad_request", "require a full commit")
	}
	f.lock()
	defer f.mu.Unlock()
	c, err := getChecks(f.st)
	if err != nil {
		return nil, err
	}
	out := []commitCheck{}
	for _, check := range c[repo] {
		if check.Commit == commit {
			out = append(out, check)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
