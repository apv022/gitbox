package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
)

const ciKey = "gitbox.ci.v1"
const ciMaxJobs = 64
const ciMaxLog = 4096
const ciTTL = 15 * time.Minute

type ciJob struct {
	Sequence uint64     `json:"sequence,omitempty"`
	ID       string     `json:"id"`
	Commit   string     `json:"commit"`
	Status   string     `json:"status"`
	Log      string     `json:"log,omitempty"`
	Holder   string     `json:"holder,omitempty"`
	Deadline time.Time  `json:"deadline,omitzero"`
	Workflow string     `json:"workflow_sha256,omitempty"`
	Spec     ciWorkflow `json:"spec,omitzero"`
}
type ciRunner struct {
	Hash    string    `json:"hash"`
	Expires time.Time `json:"expires"`
}
type ciRepo struct {
	Next   uint64           `json:"next,omitempty"`
	Jobs   map[string]ciJob `json:"jobs"`
	Runner ciRunner         `json:"runner"`
}

// Each repository owns one independent credential. CI credentials never become Git principals.
func (f *Forge) ciChange(repo string, action func(*ciRepo) error) error {
	f.writes.RLock()
	defer f.writes.RUnlock()
	return f.update(func(s *state) error {
		all := map[string]ciRepo{}
		if b := s.Extra[ciKey]; len(b) != 0 {
			if err := json.Unmarshal(b, &all); err != nil {
				return err
			}
		}
		if all == nil {
			all = map[string]ciRepo{}
		}
		r := all[repo]
		if r.Jobs == nil {
			r.Jobs = map[string]ciJob{}
		}
		if err := action(&r); err != nil {
			return err
		}
		all[repo] = r
		b, err := json.Marshal(all)
		if err != nil {
			return err
		}
		if s.Extra == nil {
			s.Extra = map[string]json.RawMessage{}
		}
		s.Extra[ciKey] = b
		return nil
	})
}
func (f *Forge) ciOwner(p principal, repo string) (string, error) {
	if p.Agent || (p.Via != "sol-action" && p.Via != "cli") {
		return "", fail("forbidden", "owner Sol action required")
	}
	if err := f.needOwner(p); err != nil {
		return "", err
	}
	dir, _, err := f.need(p, repo, RoleAdmin)
	return dir, err
}
func (f *Forge) ciGrant(p principal, repo string, dry bool) (string, error) {
	if _, err := f.ciOwner(p, repo); err != nil || dry {
		return "", err
	}
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	token := hex.EncodeToString(b[:])
	err := f.ciChange(repo, func(r *ciRepo) error {
		ciRetire(r)
		r.Runner = ciRunner{Hash: ciDigest(token), Expires: f.now().Add(time.Hour)}
		return nil
	})
	if err != nil {
		return "", err
	}
	return token, nil
}
func ciRetire(r *ciRepo) {
	for id, j := range r.Jobs {
		if j.Status == "running" {
			j.Status = "canceled"
			j.Holder = ""
			r.Jobs[id] = j
		}
	}
}
func (f *Forge) ciRevoke(p principal, repo string, dry bool) error {
	if _, err := f.ciOwner(p, repo); err != nil || dry {
		return err
	}
	return f.ciChange(repo, func(r *ciRepo) error { r.Runner = ciRunner{}; ciRetire(r); return nil })
}
func (f *Forge) ciEnqueue(ctx context.Context, p principal, repo, id, commit string, dry bool) error {
	dir, err := f.ciOwner(p, repo)
	if err != nil {
		return err
	}
	if !valid.MatchString(id) || !fullCommit.MatchString(commit) {
		return fail("bad_request", "require request ID and full commit")
	}
	if v, err := resolve(ctx, dir, commit); err != nil || v != commit {
		return fail("not_found", "commit not found")
	}
	spec, digest, err := loadCIWorkflow(ctx, dir, commit)
	if err != nil {
		return err
	}
	if dry {
		return nil
	}
	return f.ciChange(repo, func(r *ciRepo) error {
		if old, ok := r.Jobs[id]; ok {
			if old.Commit == commit {
				return nil
			}
			return fail("conflict", "request ID already used")
		}
		if len(r.Jobs) >= ciMaxJobs {
			return fail("conflict", "repository queue full")
		}
		r.Next++
		r.Jobs[id] = ciJob{Sequence: r.Next, ID: id, Commit: commit, Status: "queued", Workflow: digest, Spec: spec}
		return nil
	})
}
func (f *Forge) ciCancel(p principal, repo, id string, dry bool) error {
	if _, err := f.ciOwner(p, repo); err != nil || dry {
		return err
	}
	return f.ciChange(repo, func(r *ciRepo) error {
		j, ok := r.Jobs[id]
		if !ok {
			return notFound
		}
		if j.Status == "queued" || j.Status == "running" {
			j.Status = "canceled"
			j.Holder = ""
			r.Jobs[id] = j
		}
		return nil
	})
}
func (f *Forge) ciWorker(repo, id, token, status, log, commit, workflow string) (ciJob, error) {
	if !valid.MatchString(repo) || !valid.MatchString(id) || len(token) != 64 {
		return ciJob{}, fail("forbidden", "invalid runner credential")
	}
	if len(log) > ciMaxLog || strings.ContainsRune(log, 0) {
		return ciJob{}, fail("bad_request", "invalid log")
	}
	if _, err := f.repoDir(repo); err != nil {
		return ciJob{}, fail("forbidden", "invalid runner credential")
	}
	var out ciJob
	hash := ciDigest(token)
	err := f.ciChange(repo, func(r *ciRepo) error {
		now := f.now()
		if subtle.ConstantTimeCompare([]byte(r.Runner.Hash), []byte(hash)) != 1 || !now.Before(r.Runner.Expires) {
			return fail("forbidden", "invalid runner credential")
		}
		j, ok := r.Jobs[id]
		if !ok {
			return notFound
		}
		if j.Workflow == "" {
			return fail("conflict", "job was not queued with a validated workflow")
		}
		if status != "claim" && (commit != j.Commit || workflow != j.Workflow) {
			return fail("conflict", "result does not match pinned job")
		}
		switch {
		case status == "claim" && log == "" && j.Status == "queued":
			for _, other := range r.Jobs {
				if other.Status == "running" && now.Before(other.Deadline) {
					return fail("conflict", "runner is busy")
				}
			}
			j.Status = "running"
			j.Holder = hash
			j.Deadline = now.Add(ciTTL)
		case status == "claim" && log == "" && j.Status == "running" && j.Holder == hash && now.Before(j.Deadline):
			// A repeated request observes the same lease without extending it.
		case (status == "success" || status == "failure") && j.Holder == hash && j.Status == "running" && now.Before(j.Deadline):
			j.Status = status
			j.Log = log
		case (status == "success" || status == "failure") && j.Holder == hash && j.Status == status && j.Log == log:
		default:
			return fail("conflict", "stale or invalid runner transition")
		}
		r.Jobs[id] = j
		out = j
		out.Holder = ""
		return nil
	})
	return out, err
}

// ciStatus keeps workflow logs owner-private, even for public repositories.
func (f *Forge) ciStatus(p principal, repo, id string) (ciJob, error) {
	if _, _, err := f.need(p, repo, RoleRead); err != nil {
		return ciJob{}, err
	}
	if _, err := f.ciOwner(p, repo); err != nil {
		return ciJob{}, err
	}
	f.lock()
	defer f.mu.Unlock()
	all := map[string]ciRepo{}
	if b := f.st.Extra[ciKey]; len(b) != 0 {
		if err := json.Unmarshal(b, &all); err != nil {
			return ciJob{}, err
		}
	}
	j, ok := all[repo].Jobs[id]
	if !ok {
		return ciJob{}, notFound
	}
	if j.Status == "running" && !f.now().Before(j.Deadline) {
		j.Status = "expired"
	}
	j.Holder = ""
	return j, nil
}

func ciDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

type ciRequirements struct {
	RequireCompile *bool `json:"require_compile"`
	RequireTests   *bool `json:"require_tests"`
}

// setRequiredCI is explicit, owner-only and never enabled by import or runner enrollment.
func (f *Forge) setRequiredCI(p principal, repo string, enable bool, policy ciRequirements, dry bool) error {
	if _, err := f.ciOwner(p, repo); err != nil {
		return err
	}
	compile, tests := policy.RequireCompile, policy.RequireTests
	if !enable && (compile != nil && *compile || tests != nil && *tests) {
		return fail("bad_request", "build requirements need enabled CI")
	}
	if dry {
		if enable && len(f.repoMeta(repo).Protected) == 0 {
			return fail("conflict", "protect a branch before requiring CI")
		}
		return nil
	}
	f.writes.Lock()
	defer f.writes.Unlock()
	if err := f.update(func(st *state) error {
		m := f.ensureMeta(st, repo)
		if enable && len(m.Protected) == 0 {
			return fail("conflict", "protect a branch before requiring CI")
		}
		m.RequireCI = enable
		if tests != nil {
			m.RequireTests = *tests
		}
		if compile != nil {
			m.RequireCompile = *compile
		}
		return nil
	}); err != nil {
		return err
	}
	event := "off"
	if enable {
		event = "on"
		if m := f.repoMeta(repo); m.RequireTests {
			event = "on go-test"
		} else if m.RequireCompile {
			event = "on go-compile"
		}
	}
	f.audit(p, "ci.require", repo, event)
	return nil
}

func ciRequired(st *state, repo, branch string) bool {
	m := st.meta(repo)
	_, protected := m.protected(branch)
	return m.RequireCI && protected
}

// trustedHeadCheck accepts only the latest job for this exact commit, from the
// still-enrolled runner. Manual status metadata is intentionally not consulted.
func trustedHeadCheck(st *state, repo, head string, now time.Time) bool {
	return headCheckStatus(st, repo, head, now) == "success"
}

// Return only a fixed label to the PR page. Never expose owner logs, request
// IDs, runner identity or workflow details to a repository reader.
func headCheckStatus(st *state, repo, head string, now time.Time) string {
	if len(st.Extra[ciKey]) == 0 {
		return "missing"
	}
	var all map[string]ciRepo
	if json.Unmarshal(st.Extra[ciKey], &all) != nil {
		return "unavailable"
	}
	r := all[repo]
	var latest ciJob
	for _, j := range r.Jobs {
		if j.Commit == head && j.Sequence > latest.Sequence {
			latest = j
		}
	}
	if latest.Sequence == 0 {
		return "missing"
	}
	if latest.Workflow == "" {
		return "unavailable"
	}
	policy := st.meta(repo)
	if policy.RequireTests && latest.Spec.Version != 3 {
		return "tests required"
	}
	if policy.RequireCompile && latest.Spec.Version != 2 && latest.Spec.Version != 3 {
		return "compile required"
	}
	switch latest.Status {
	case "queued", "canceled":
		return latest.Status
	case "running", "success", "failure":
		if r.Runner.Hash == "" || !now.Before(r.Runner.Expires) || latest.Holder != r.Runner.Hash {
			return "untrusted"
		}
		if latest.Status == "running" && !now.Before(latest.Deadline) {
			return "expired"
		}
		return latest.Status
	default:
		return "unavailable"
	}
}
