package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Role is what a principal may do in one repository. Roles are ordered: each includes the ones
// below it. Visibility is separate: a public repository gives everyone RoleRead and nothing more.
type Role int

const (
	RoleNone Role = iota
	RoleRead
	RoleWrite
	RoleAdmin
)

func (r Role) String() string {
	switch r {
	case RoleRead:
		return "reader"
	case RoleWrite:
		return "writer"
	case RoleAdmin:
		return "admin"
	}
	return "none"
}

func parseRole(s string) (Role, bool) {
	switch s {
	case "reader", "read":
		return RoleRead, true
	case "writer", "write":
		return RoleWrite, true
	case "admin":
		return RoleAdmin, true
	}
	return RoleNone, false
}

func (r Role) MarshalText() ([]byte, error) { return []byte(r.String()), nil }

func (r *Role) UnmarshalText(b []byte) error {
	v, ok := parseRole(string(b))
	if !ok {
		return fmt.Errorf("unknown role %q", b)
	}
	*r = v
	return nil
}

// User is a forge account. The owner is the person who runs the node; everyone else is invited.
// SolPerson links an account to a Sol contact, so that contact's Sol streams get the account's
// repository roles.
type User struct {
	Name      string    `json:"name"`
	Email     string    `json:"email,omitempty"`
	Owner     bool      `json:"owner,omitempty"`
	SolPerson string    `json:"sol_person,omitempty"`
	Disabled  bool      `json:"disabled,omitempty"`
	Created   time.Time `json:"created"`
}

// Token is a personal access token: the password for HTTPS Git and the way to sign in to the
// web UI. Only a hash of the secret is stored. A read-only token caps every role at reader, and
// a token limited to repositories acts as anonymous everywhere else.
type Token struct {
	ID      string    `json:"id"`
	User    string    `json:"user"`
	Name    string    `json:"name"`
	Hash    string    `json:"hash"`
	Write   bool      `json:"write"`
	Repos   []string  `json:"repos,omitempty"`
	Created time.Time `json:"created"`
	Expires time.Time `json:"expires"`
	Revoked bool      `json:"revoked,omitempty"`
}

// Invite grants a role on one repository to whoever redeems its code, once.
type Invite struct {
	ID         string    `json:"id"`
	Hash       string    `json:"hash"`
	Repo       string    `json:"repo"`
	Role       Role      `json:"role"`
	User       string    `json:"user,omitempty"`
	By         string    `json:"by"`
	Created    time.Time `json:"created"`
	Expires    time.Time `json:"expires"`
	AcceptedBy string    `json:"accepted_by,omitempty"`
	Revoked    bool      `json:"revoked,omitempty"`
}

// Protection guards branches whose names match Pattern (path.Match syntax). Push is who may
// push to them directly: "admins" or "nobody". Everyone else goes through a pull request.
type Protection struct {
	Pattern string `json:"pattern"`
	Push    string `json:"push"`
}

// RepoMeta is the forge's record of a repository. Git itself (refs and objects) stays in the
// bare repository; this is visibility, roles and rules.
type RepoMeta struct {
	Description    string          `json:"description,omitempty"`
	Public         bool            `json:"public,omitempty"`
	Members        map[string]Role `json:"members,omitempty"`
	Protected      []Protection    `json:"protected,omitempty"`
	Approvals      int             `json:"approvals"`
	RequireTests   bool            `json:"require_tests,omitempty"`
	RequireCompile bool            `json:"require_compile,omitempty"`
	RequireCI      bool            `json:"require_ci,omitempty"`
	Forks          bool            `json:"forks,omitempty"`
	ForkOf         string          `json:"fork_of,omitempty"`
	Mirror         string          `json:"mirror,omitempty"`
	Created        time.Time       `json:"created"`
}

func defaultMeta() *RepoMeta {
	return &RepoMeta{Members: map[string]Role{}, Protected: []Protection{{Pattern: "main", Push: "admins"}}, Approvals: 1}
}

type Comment struct {
	Author  string    `json:"author"`
	Body    string    `json:"body"`
	Created time.Time `json:"created"`
}

type Review struct {
	User    string    `json:"user"`
	State   string    `json:"state"` // approve, changes, comment
	Body    string    `json:"body,omitempty"`
	Commit  string    `json:"commit"`
	Created time.Time `json:"created"`
}

// HistoricalReview is source provenance, never a Gitbox merge approval.
type HistoricalReview struct {
	ID      int64     `json:"id"`
	Author  string    `json:"author"`
	State   string    `json:"state"`
	Body    string    `json:"body,omitempty"`
	Commit  string    `json:"commit,omitempty"`
	Created time.Time `json:"created"`
}

// Pull is the pull-request part of an issue. Head is a branch of HeadRepo (the same repository
// or a fork); ritbox copies it to refs/pull/<n>/head in the base repository.
type Pull struct {
	Base              string             `json:"base"`
	HeadRepo          string             `json:"head_repo"`
	Head              string             `json:"head"`
	HeadSHA           string             `json:"head_sha"`
	Merged            bool               `json:"merged,omitempty"`
	MergeSHA          string             `json:"merge_sha,omitempty"`
	MergedBy          string             `json:"merged_by,omitempty"`
	MergedAt          time.Time          `json:"merged_at,omitzero"`
	Reviews           []Review           `json:"reviews,omitempty"`
	HistoricalReviews []HistoricalReview `json:"historical_reviews,omitempty"`
	LineComments      []LineComment      `json:"line_comments,omitempty"`
}

type Issue struct {
	Number   int       `json:"number"`
	Title    string    `json:"title"`
	Body     string    `json:"body,omitempty"`
	Author   string    `json:"author"`
	Open     bool      `json:"open"`
	Created  time.Time `json:"created"`
	Updated  time.Time `json:"updated"`
	Comments []Comment `json:"comments,omitempty"`
	Pull     *Pull     `json:"pull,omitempty"`
	// Imported names where an issue came from when a mirror import carried it over.
	Imported string `json:"imported,omitempty"`
}

type Asset struct {
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	SHA256   string    `json:"sha256"`
	By       string    `json:"by"`
	Uploaded time.Time `json:"uploaded"`
}

// Release pins a tag's commit at publication. Its assets are stored outside Git and are
// immutable once the release is published.
type Release struct {
	Tag       string    `json:"tag"`
	Title     string    `json:"title"`
	Notes     string    `json:"notes,omitempty"`
	Commit    string    `json:"commit"`
	Draft     bool      `json:"draft"`
	Author    string    `json:"author"`
	Created   time.Time `json:"created"`
	Published time.Time `json:"published,omitzero"`
	Assets    []Asset   `json:"assets,omitempty"`
}

type state struct {
	Version  int                        `json:"version"`
	Users    map[string]*User           `json:"users"`
	Tokens   map[string]*Token          `json:"tokens"`
	Invites  map[string]*Invite         `json:"invites"`
	Repos    map[string]*RepoMeta       `json:"repos"`
	Issues   map[string][]*Issue        `json:"issues"`
	Releases map[string][]*Release      `json:"releases"`
	Next     map[string]int             `json:"next"`
	Extra    map[string]json.RawMessage `json:"extra,omitempty"`
}

// Config is the node operator's settings (forge/config.json in the data folder).
type Config struct {
	// HTTPAddr, when set, is where the forge's own web and HTTPS Git listener binds, for a
	// reverse proxy or a private network. Empty means the forge is only reachable through Sol.
	HTTPAddr string `json:"http_addr,omitempty"`
	// An optional, independent loopback listener for anonymous read-only hosting.
	PublicReadOnlyAddr string `json:"public_read_only_addr,omitempty"`
	PublicReadOnlyURL  string `json:"public_read_only_url,omitempty"`
	// PublicURL is the address people use, for example https://git.example.com.
	PublicURL string `json:"public_url,omitempty"`
	SiteName  string `json:"site_name,omitempty"`
	TLSCert   string `json:"tls_cert,omitempty"`
	TLSKey    string `json:"tls_key,omitempty"`
	// SolRemote is shown as the private clone prefix, for example sol://<person>/<device>.
	SolRemote string `json:"sol_remote,omitempty"`
	// MaxPush and MaxAsset bound request bodies in bytes.
	MaxPush  int64 `json:"max_push,omitempty"`
	MaxAsset int64 `json:"max_asset,omitempty"`
}

// Forge holds a data folder: repos/ (bare repositories, owned by system Git), forge/ (state,
// config and activity), releases/ (asset files) and hooks/ (the policy hook).
type Forge struct {
	mainBound, publicBound atomic.Bool
	hostDevice             string // Runtime Sol identity, never persisted or exposed to visitors.
	github                 githubStore
	root, repos            string
	cfg                    Config
	exe                    string

	mu sync.Mutex
	st *state
	// stMod and stSize identify the state file this process last read or wrote, so a change
	// made by another ritbox process (an admin command) is picked up before the next use.
	stMod  time.Time
	stSize int64

	// writes is held for reading by every Git write and for writing by a backup, so a backup
	// sees a consistent set of repositories.
	writes     sync.RWMutex
	lfsUploads sync.Mutex

	smu      sync.Mutex
	sessions map[string]*session
	secret   []byte
	now      func() time.Time
}

var errNotFound = errors.New("not found")

// openForge opens (and on first use creates) a data folder.
func openForge(root string) (*Forge, error) {
	if !filepath.IsAbs(root) {
		return nil, errors.New("the data folder must be an absolute path")
	}
	f := &Forge{root: root, repos: filepath.Join(root, "repos"), sessions: map[string]*session{}, now: time.Now}
	for _, d := range []string{f.repos, filepath.Join(root, "forge"), filepath.Join(root, "releases"), filepath.Join(root, "hooks")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	if b, err := os.ReadFile(filepath.Join(root, "forge", "config.json")); err == nil {
		if err := json.Unmarshal(b, &f.cfg); err != nil {
			return nil, fmt.Errorf("forge/config.json: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if f.cfg.MaxPush == 0 {
		f.cfg.MaxPush = 2 << 30
	}
	if f.cfg.MaxAsset == 0 {
		f.cfg.MaxAsset = 512 << 20
	}
	if f.cfg.SiteName == "" {
		f.cfg.SiteName = "Gitbox"
	}
	st := &state{}
	if b, err := os.ReadFile(f.statePath()); err == nil {
		if err := json.Unmarshal(b, st); err != nil {
			return nil, fmt.Errorf("forge/state.json: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if st.Version > stateVersion {
		return nil, fmt.Errorf("forge/state.json was written by a newer Ritbox (format %d, this build reads %d): install that version again, or restore the backup taken before the upgrade", st.Version, stateVersion)
	}
	st.init()
	f.st = st
	f.seen()
	secret, err := f.loadSecret()
	if err != nil {
		return nil, err
	}
	f.secret = secret
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	f.exe = exe
	if err := f.writeHook(); err != nil {
		return nil, err
	}
	return f, nil
}

// stateVersion is the format of forge/state.json this build writes. A build refuses a newer
// format rather than silently dropping fields it does not know, so a rollback is safe.
const stateVersion = 1

func (st *state) init() {
	if st.Version == 0 {
		st.Version = stateVersion
	}
	if st.Users == nil {
		st.Users = map[string]*User{}
	}
	if st.Tokens == nil {
		st.Tokens = map[string]*Token{}
	}
	if st.Invites == nil {
		st.Invites = map[string]*Invite{}
	}
	if st.Repos == nil {
		st.Repos = map[string]*RepoMeta{}
	}
	if st.Issues == nil {
		st.Issues = map[string][]*Issue{}
	}
	if st.Releases == nil {
		st.Releases = map[string][]*Release{}
	}
	if st.Next == nil {
		st.Next = map[string]int{}
	}
	for _, m := range st.Repos {
		if m.Members == nil {
			m.Members = map[string]Role{}
		}
	}
}

func (f *Forge) statePath() string { return filepath.Join(f.root, "forge", "state.json") }

func (f *Forge) loadSecret() ([]byte, error) {
	p := filepath.Join(f.root, "forge", "secret")
	if b, err := os.ReadFile(p); err == nil && len(b) == 32 {
		return b, nil
	}
	b := make([]byte, 32)
	rand.Read(b)
	return b, writeFileAtomic(p, b, 0o600)
}

// save writes the state; call it with f.mu held.
func (f *Forge) save() error {
	b, err := json.MarshalIndent(f.st, "", " ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(f.statePath(), b, 0o600); err != nil {
		return err
	}
	f.seen()
	return nil
}

// lock takes the state lock and reloads the state if another process replaced the file.
func (f *Forge) lock() {
	f.mu.Lock()
	fi, err := os.Stat(f.statePath())
	if err != nil || fi.ModTime().Equal(f.stMod) && fi.Size() == f.stSize {
		return
	}
	b, err := os.ReadFile(f.statePath())
	if err != nil {
		return
	}
	st := &state{}
	if json.Unmarshal(b, st) != nil {
		log.Printf("forge/state.json changed but does not parse; keeping the loaded state")
		return
	}
	st.init()
	f.st = st
	f.stMod, f.stSize = fi.ModTime(), fi.Size()
}

func (f *Forge) seen() {
	if fi, err := os.Stat(f.statePath()); err == nil {
		f.stMod, f.stSize = fi.ModTime(), fi.Size()
	}
}

// writeFileAtomic replaces a file so that a crash leaves either the old or the new contents.
func writeFileAtomic(p string, b []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(p), "."+filepath.Base(p)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), mode)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), p)
	}
	if err == nil {
		if d, derr := os.Open(filepath.Dir(p)); derr == nil {
			d.Sync()
			d.Close()
		}
	}
	return err
}

// update runs fn on the state with the lock held and saves it if fn succeeds. A failed save
// restores the previous state.
func (f *Forge) update(fn func(st *state) error) error {
	f.lock()
	defer f.mu.Unlock()
	before, err := json.Marshal(f.st)
	if err != nil {
		return err
	}
	if err := fn(f.st); err != nil {
		f.restore(before)
		return err
	}
	if err := f.save(); err != nil {
		f.restore(before)
		return err
	}
	return nil
}

func (f *Forge) restore(b []byte) {
	st := &state{}
	if json.Unmarshal(b, st) == nil {
		st.init()
		f.st = st
	}
}

// view runs fn with the lock held and the state read-only.
func (f *Forge) view(fn func(st *state)) {
	f.lock()
	defer f.mu.Unlock()
	fn(f.st)
}

// repoDir is the bare repository of a valid name, or an error if there is none.
func (f *Forge) repoDir(name string) (string, error) {
	if !validRepo(name) {
		return "", errNotFound
	}
	dir := filepath.Join(f.repos, name+".git")
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return "", errNotFound
	}
	return dir, nil
}

func validRepo(name string) bool { return valid.MatchString(name) && !strings.HasSuffix(name, ".git") }

var validUser = func(s string) bool {
	if len(s) < 1 || len(s) > 39 {
		return false
	}
	for i, c := range s {
		ok := c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || (i > 0 && (c == '-' || c == '_'))
		if !ok {
			return false
		}
	}
	return true
}

// repoNames lists the bare repositories on disk.
func (f *Forge) repoNames() []string {
	dirs, _ := os.ReadDir(f.repos)
	names := []string{}
	for _, d := range dirs {
		if name, ok := strings.CutSuffix(d.Name(), ".git"); ok && d.IsDir() && validRepo(name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// meta returns a repository's record; one without a record (made before the forge existed) is
// private with the default rules. Call with f.mu held.
func (st *state) meta(name string) *RepoMeta {
	if m, ok := st.Repos[name]; ok {
		return m
	}
	return defaultMeta()
}

// principal is who is asking. Owner is the node's person (their own Sol devices, or a token of
// the owner account). Agent marks the owner's agents, which may read but never write.
type principal struct {
	User   string
	Owner  bool
	Agent  bool
	Via    string // sol, session, token, anonymous
	Token  string // token ID behind a session or a Git request
	Write  bool   // the token allows writes (always true for Sol devices)
	Repos  []string
	Person string // a Sol contact's person ID with no linked account
}

func (p principal) anonymous() bool { return p.User == "" && !p.Owner }

// name is how activity records name the principal.
func (p principal) name() string {
	switch {
	case p.Owner && p.Agent:
		return "owner-agent"
	case p.User != "":
		return p.User
	case p.Owner:
		return "owner"
	case p.Person != "":
		return "sol:" + p.Person
	}
	return "anonymous"
}

// role is the principal's role in a repository: the owner is admin everywhere, members have
// their role, a public repository gives everyone reader, agents never get more than reader,
// and a token's limits cap the rest. Call with f.mu held.
func (st *state) role(p principal, repo string) Role {
	m := st.meta(repo)
	r := RoleNone
	limited := p.Repos != nil && !slices.Contains(p.Repos, repo)
	if !limited {
		switch {
		case p.Owner:
			r = RoleAdmin
		case p.User != "":
			if u, ok := st.Users[p.User]; ok && !u.Disabled {
				if u.Owner {
					r = RoleAdmin
				} else {
					r = m.Members[p.User]
				}
			}
		}
	}
	if p.Via == "runner" && r > RoleWrite {
		r = RoleWrite
	}
	if r > RoleRead && (p.Agent || !p.Write) {
		r = RoleRead
	}
	if m.Public && r < RoleRead {
		r = RoleRead
	}
	return r
}

func (f *Forge) role(p principal, repo string) Role {
	f.lock()
	defer f.mu.Unlock()
	return f.st.role(p, repo)
}

// isOwner reports whether p may administer the whole node.
func (f *Forge) isOwner(p principal) bool {
	if p.Agent || !p.Write || p.Repos != nil {
		return false
	}
	if p.Owner {
		return true
	}
	f.lock()
	defer f.mu.Unlock()
	u, ok := f.st.Users[p.User]
	return ok && u.Owner && !u.Disabled
}

// --- secrets ---

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func newSecret(prefix string) (id, secret, full string) {
	b := make([]byte, 6)
	rand.Read(b)
	id = hex.EncodeToString(b)
	s := make([]byte, 24)
	rand.Read(s)
	secret = strings.ToLower(b32.EncodeToString(s))
	return id, secret, prefix + "_" + id + "_" + secret
}

func hashSecret(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// splitSecret parses <prefix>_<id>_<secret>.
func splitSecret(prefix, full string) (id, secret string, ok bool) {
	rest, ok := strings.CutPrefix(full, prefix+"_")
	if !ok {
		return "", "", false
	}
	id, secret, ok = strings.Cut(rest, "_")
	return id, secret, ok && len(id) == 12 && len(secret) > 20
}

func secretMatches(hash, secret string) bool {
	return subtle.ConstantTimeCompare([]byte(hash), []byte(hashSecret(secret))) == 1
}

// createToken issues a token for an existing user and returns its secret once.
func (f *Forge) createToken(by principal, user, name string, write bool, repos []string, days int) (string, error) {
	if days <= 0 || days > 366 {
		days = 90
	}
	if len(name) > 80 {
		name = name[:80]
	}
	for _, r := range repos {
		if !validRepo(r) {
			return "", fmt.Errorf("invalid repository %q", r)
		}
	}
	id, secret, full := newSecret("rbx")
	err := f.update(func(st *state) error {
		u, ok := st.Users[user]
		if !ok || u.Disabled {
			return errNotFound
		}
		now := f.now()
		var rs []string
		if len(repos) > 0 {
			rs = slices.Clone(repos)
		}
		st.Tokens[id] = &Token{ID: id, User: user, Name: name, Hash: hashSecret(secret), Write: write, Repos: rs, Created: now, Expires: now.AddDate(0, 0, days)}
		return nil
	})
	if err != nil {
		return "", err
	}
	f.audit(by, "token.create", "", fmt.Sprintf("user=%s token=%s write=%t repos=%s", user, id, write, strings.Join(repos, ",")))
	return full, nil
}

// checkToken returns the principal of a valid token secret, optionally bound to a user name.
func (f *Forge) checkToken(user, full string) (principal, bool) {
	id, secret, ok := splitSecret("rbx", full)
	if !ok {
		return principal{}, false
	}
	f.lock()
	defer f.mu.Unlock()
	t, ok := f.st.Tokens[id]
	if !ok || t.Revoked || !f.now().Before(t.Expires) || !secretMatches(t.Hash, secret) {
		return principal{}, false
	}
	if user != "" && user != t.User {
		return principal{}, false
	}
	u, ok := f.st.Users[t.User]
	if !ok || u.Disabled {
		return principal{}, false
	}
	return principal{User: u.Name, Via: "token", Token: t.ID, Write: t.Write, Repos: t.Repos}, true
}

// --- activity ---

type event struct {
	Time   time.Time `json:"time"`
	Actor  string    `json:"actor"`
	Action string    `json:"action"`
	Repo   string    `json:"repo,omitempty"`
	Detail string    `json:"detail,omitempty"`
}

var auditMu sync.Mutex

// audit appends one activity record. Records are never rewritten.
func (f *Forge) audit(p principal, action, repo, detail string) {
	b, _ := json.Marshal(event{Time: f.now().UTC(), Actor: p.name(), Action: action, Repo: repo, Detail: detail})
	auditMu.Lock()
	defer auditMu.Unlock()
	fh, err := os.OpenFile(filepath.Join(f.root, "forge", "activity.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	fh.Write(append(b, '\n'))
	fh.Close()
}

// activity returns the newest records, for one repository or (repo "") all of them.
func (f *Forge) activity(repo string, n int) []event {
	b, _ := os.ReadFile(filepath.Join(f.root, "forge", "activity.jsonl"))
	var out []event
	lines := bytes.Split(b, []byte("\n"))
	for i := len(lines) - 1; i >= 0 && len(out) < n; i-- {
		var e event
		if json.Unmarshal(lines[i], &e) == nil && (repo == "" || e.Repo == repo) {
			if e.Action == "repo.import" && strings.HasPrefix(e.Detail, "mirror of /") {
				e.Detail = "Local mirror"
			}
			out = append(out, e)
		}
	}
	return out
}

// protected returns the rule for a branch, if any.
func (m *RepoMeta) protected(branch string) (Protection, bool) {
	for _, p := range m.Protected {
		if ok, _ := path.Match(p.Pattern, branch); ok {
			return p, true
		}
	}
	return Protection{}, false
}
