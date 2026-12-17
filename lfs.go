package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	lfsMedia              = "application/vnd.git-lfs+json"
	lfsTicketHeader       = "X-Gitbox-LFS-Ticket"
	lfsMaxObject    int64 = 32 << 20
	lfsMaxRepo      int64 = 512 << 20
	lfsMaxObjects         = 4096
	lfsMaxBatch           = 100
	lfsLifetime           = 300
)

var lfsRoute = regexp.MustCompile(`^/([A-Za-z0-9][A-Za-z0-9._-]{0,79})\.git/info/lfs/objects/(batch|[a-f0-9]{64})$`)
var lfsOID = regexp.MustCompile(`^[a-f0-9]{64}$`)

type lfsObject struct {
	OID  string `json:"oid"`
	Size int64  `json:"size"`
}
type lfsBatch struct {
	Operation string   `json:"operation"`
	Transfers []string `json:"transfers"`
	HashAlgo  string   `json:"hash_algo"`
	Ref       struct {
		Name string `json:"name"`
	} `json:"ref"`
	Objects []struct {
		OID  string `json:"oid"`
		Size *int64 `json:"size"`
	} `json:"objects"`
}
type lfsError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}
type lfsAction struct {
	Href      string            `json:"href"`
	Header    map[string]string `json:"header"`
	ExpiresIn int               `json:"expires_in"`
}
type lfsResult struct {
	lfsObject
	Authenticated bool                 `json:"authenticated"`
	Actions       map[string]lfsAction `json:"actions,omitempty"`
	Error         *lfsError            `json:"error,omitempty"`
}

func lfsJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", lfsMedia)
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
func lfsFail(w http.ResponseWriter, code int, msg string) {
	lfsJSON(w, code, map[string]string{"message": msg})
}

// The authenticated transfer header is bound to repository, intent, size and
// digest. It never contains a user's original token secret or goes in a URL.
func (f *Forge) lfsTicket(repo, op string, o lfsObject, token, ref string) string {
	prefix := fmt.Sprintf("%s:%d:%d:%s", token, o.Size, f.now().Unix()+lfsLifetime, ref)
	return prefix + ":" + f.mac("lfs:"+repo+":"+op+":"+o.OID+":"+prefix)
}

func (f *Forge) lfsToken(repo, op, oid, ticket string) (principal, int64, string, bool) {
	bits := strings.Split(ticket, ":")
	if len(bits) != 5 {
		return principal{}, 0, "", false
	}
	size, e := strconv.ParseInt(bits[1], 10, 64)
	expires, ee := strconv.ParseInt(bits[2], 10, 64)
	if e != nil || ee != nil || size < 0 || size > lfsMaxObject || expires <= f.now().Unix() || subtle.ConstantTimeCompare([]byte(bits[4]), []byte(f.mac("lfs:"+repo+":"+op+":"+oid+":"+strings.Join(bits[:4], ":")))) != 1 {
		return principal{}, 0, "", false
	}
	if bits[0] == "" {
		return principal{Via: "anonymous"}, size, bits[3], op == "download"
	}
	f.lock()
	defer f.mu.Unlock()
	t, ok := f.st.Tokens[bits[0]]
	if !ok || t.Revoked || !f.now().Before(t.Expires) {
		return principal{}, 0, "", false
	}
	u, ok := f.st.Users[t.User]
	if !ok || u.Disabled {
		return principal{}, 0, "", false
	}
	return principal{User: u.Name, Via: "token", Token: t.ID, Write: t.Write, Repos: t.Repos}, size, bits[3], true
}

func (f *Forge) serveLFS(w http.ResponseWriter, r *http.Request) bool {
	m := lfsRoute.FindStringSubmatch(r.URL.Path)
	if m == nil {
		return false
	}
	setHeaders(w.Header())
	w.Header().Set("Cache-Control", "private, no-store")
	if r.URL.RawPath != "" || r.URL.RawQuery != "" {
		lfsFail(w, 400, "noncanonical LFS path")
		return true
	}
	base, err := url.Parse(f.cfg.PublicURL)
	if err != nil || (base.Scheme != "https" && base.Scheme != "http") || base.Host == "" || base.User != nil || (base.Path != "" && base.Path != "/") || base.RawQuery != "" || base.Fragment != "" {
		lfsFail(w, 404, "LFS unavailable")
		return true
	}
	if m[2] == "batch" {
		f.lfsBatch(w, r, m[1], strings.TrimSuffix(base.String(), "/"))
		return true
	}
	f.lfsTransfer(w, r, m[1], m[2])
	return true
}

func (f *Forge) lfsMirror(repo string) bool {
	var mirror bool
	f.view(func(st *state) { mirror = st.meta(repo).Mirror != "" })
	return mirror
}

func (f *Forge) lfsBatch(w http.ResponseWriter, r *http.Request, repo, base string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		lfsFail(w, 405, "method not allowed")
		return
	}
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != lfsMedia {
		lfsFail(w, 415, "expected Git LFS JSON")
		return
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	var batch lfsBatch
	if dec.Decode(&batch) != nil || dec.Decode(new(any)) != io.EOF || len(batch.Objects) == 0 || len(batch.Objects) > lfsMaxBatch || (batch.Operation != "upload" && batch.Operation != "download") || (batch.HashAlgo != "" && batch.HashAlgo != "sha256") {
		lfsFail(w, 400, "invalid LFS batch")
		return
	}
	basic := len(batch.Transfers) == 0
	for _, adapter := range batch.Transfers {
		basic = basic || adapter == "basic"
	}
	if !basic {
		lfsFail(w, 422, "only the basic transfer adapter is supported")
		return
	}
	p := principal{Via: "anonymous"}
	if u, pwd, has := r.BasicAuth(); has {
		var ok bool
		p, ok = f.checkToken(u, pwd)
		if !ok {
			challenge(w, f.cfg.SiteName)
			return
		}
	}
	need := RoleRead
	if batch.Operation == "upload" {
		need = RoleWrite
		if p.anonymous() {
			challenge(w, f.cfg.SiteName)
			return
		}
	}
	dir, _, err := f.need(p, repo, need)
	if err != nil {
		if p.anonymous() {
			challenge(w, f.cfg.SiteName)
			return
		}
		lfsFail(w, httpStatus(err), "LFS repository unavailable")
		return
	}
	if need == RoleWrite && f.lfsMirror(repo) {
		lfsFail(w, 403, "read-only mirror")
		return
	}
	ref := ""
	var visible map[string]int64
	restricted := need == RoleRead && !f.lfsPrivateReader(p, repo)
	if restricted {
		ref = publicLFSRef(r.Context(), dir, batch.Ref.Name)
		var ids []string
		for _, o := range batch.Objects {
			if lfsOID.MatchString(o.OID) {
				ids = append(ids, o.OID)
			}
		}
		visible = publishedLFS(r.Context(), dir, ref, ids)
	}
	results := make([]lfsResult, 0, len(batch.Objects))
	for _, o := range batch.Objects {
		out := lfsResult{lfsObject: lfsObject{OID: o.OID}, Authenticated: true}
		if o.Size != nil {
			out.Size = *o.Size
		}
		switch {
		case !lfsOID.MatchString(o.OID) || o.Size == nil || out.Size < 0:
			out.Error = &lfsError{422, "invalid object declaration"}
		case out.Size > lfsMaxObject:
			out.Error = &lfsError{413, "object exceeds size limit"}
		case restricted && !visibleLFS(visible, out.lfsObject):
			out.Error = &lfsError{404, "object missing"}
		default:
			info, err := os.Lstat(filepath.Join(dir, "lfs-objects", o.OID))
			switch {
			case err == nil && (!info.Mode().IsRegular() || info.Size() != out.Size):
				out.Error = &lfsError{422, "object size does not match"}
			case err != nil && !errors.Is(err, os.ErrNotExist):
				out.Error = &lfsError{500, "object unavailable"}
			case errors.Is(err, os.ErrNotExist) && need == RoleRead:
				out.Error = &lfsError{404, "object missing"}
			case (err == nil && need == RoleRead) || (err != nil && need == RoleWrite):
				out.Actions = map[string]lfsAction{batch.Operation: {
					Href:      base + "/" + repo + ".git/info/lfs/objects/" + o.OID,
					Header:    map[string]string{lfsTicketHeader: f.lfsTicket(repo, batch.Operation, out.lfsObject, p.Token, ref)},
					ExpiresIn: lfsLifetime,
				}}
			}
		}
		results = append(results, out)
	}
	lfsJSON(w, 200, map[string]any{"transfer": "basic", "hash_algo": "sha256", "objects": results})
}

func (f *Forge) lfsTransfer(w http.ResponseWriter, r *http.Request, repo, oid string) {
	op := "download"
	need := RoleRead
	switch r.Method {
	case http.MethodPut:
		op, need = "upload", RoleWrite
	case http.MethodGet, http.MethodHead:
	default:
		w.Header().Set("Allow", "GET, HEAD, PUT")
		lfsFail(w, 405, "method not allowed")
		return
	}
	p, size, ref, ok := f.lfsToken(repo, op, oid, r.Header.Get(lfsTicketHeader))
	if !ok {
		lfsFail(w, 404, "object unavailable")
		return
	}
	dir, _, err := f.need(p, repo, need)
	if err != nil {
		lfsFail(w, 404, "object unavailable")
		return
	}
	store := filepath.Join(dir, "lfs-objects")
	path := filepath.Join(store, oid)
	if op == "download" {
		if !f.lfsPrivateReader(p, repo) && (!visibleLFS(publishedLFS(r.Context(), dir, ref, []string{oid}), lfsObject{OID: oid, Size: size}) || !f.repoMeta(repo).Public) {
			lfsFail(w, 404, "object unavailable")
			return
		}
		st, e := os.Lstat(path)
		if e != nil || !st.Mode().IsRegular() || st.Size() != size {
			lfsFail(w, 404, "object unavailable")
			return
		}
		file, e := os.Open(path)
		if e != nil {
			lfsFail(w, 404, "object unavailable")
			return
		}
		defer file.Close()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", "attachment")
		http.ServeContent(w, r, oid, time.Time{}, file)
		return
	}
	if f.lfsMirror(repo) {
		lfsFail(w, 403, "read-only mirror")
		return
	}
	if r.ContentLength != size || r.Header.Get("Content-Encoding") != "" {
		lfsFail(w, 422, "object length does not match declaration")
		return
	}
	if !f.lfsUploads.TryLock() {
		w.Header().Set("Retry-After", "1")
		lfsFail(w, 503, "another upload is in progress")
		return
	}
	defer f.lfsUploads.Unlock()
	f.writes.RLock()
	defer f.writes.RUnlock()
	if err := os.MkdirAll(store, 0700); err != nil {
		lfsFail(w, 500, "cannot store object")
		return
	}
	if st, err := os.Lstat(path); err == nil {
		if st.Mode().IsRegular() && st.Size() == size {
			w.WriteHeader(200)
		} else {
			lfsFail(w, 422, "object already exists with incompatible size")
		}
		return
	}
	files, err := os.ReadDir(store)
	if err != nil {
		lfsFail(w, 500, "cannot inspect LFS capacity")
		return
	}
	if len(files) >= lfsMaxObjects {
		lfsFail(w, 507, "LFS object limit reached")
		return
	}
	total := size
	for _, e := range files {
		st, err := e.Info()
		if err != nil || !st.Mode().IsRegular() {
			lfsFail(w, 500, "cannot inspect LFS capacity")
			return
		}
		if st.Size() > lfsMaxRepo-total {
			lfsFail(w, 507, "LFS repository quota exhausted")
			return
		}
		total += st.Size()
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(2 * time.Minute))
	defer rc.SetReadDeadline(time.Time{})
	dest, err := os.CreateTemp(store, ".upload-")
	if err != nil {
		lfsFail(w, 500, "cannot store object")
		return
	}
	defer os.Remove(dest.Name())
	defer dest.Close()
	digest := sha256.New()
	n, err := io.Copy(io.MultiWriter(dest, digest), http.MaxBytesReader(w, r.Body, size))
	if err != nil || n != size || hex.EncodeToString(digest.Sum(nil)) != oid {
		lfsFail(w, 422, "object digest or length does not match")
		return
	}
	// Recheck current grant before committing: revocation or expiry while a
	// body was in flight must not authorize storage.
	p, _, _, ok = f.lfsToken(repo, op, oid, r.Header.Get(lfsTicketHeader))
	actual, _, authErr := f.need(p, repo, RoleWrite)
	if !ok || authErr != nil || actual != dir || f.lfsMirror(repo) {
		lfsFail(w, 404, "object unavailable")
		return
	}
	if dest.Sync() != nil || dest.Close() != nil || os.Link(dest.Name(), path) != nil {
		lfsFail(w, 500, "could not commit immutable object")
		return
	}
	w.WriteHeader(200)
}

// Public fallback access is not membership. A signed-in stranger or an owner
// token restricted to another repo must not bypass public pointer validation.
func (f *Forge) lfsPrivateReader(p principal, repo string) bool {
	var allowed bool
	f.view(func(st *state) {
		if p.Repos != nil && !slices.Contains(p.Repos, repo) {
			return
		}
		u, ok := st.Users[p.User]
		allowed = ok && !u.Disabled && (u.Owner || st.meta(repo).Members[p.User] >= RoleRead)
	})
	return allowed
}

func publicLFSRef(ctx context.Context, dir, ref string) string {
	if ref == "" {
		x, err := runGit(ctx, dir, 512, nil, "symbolic-ref", "--quiet", "HEAD")
		if err != nil || x.truncated {
			return ""
		}
		ref = strings.TrimSuffix(string(x.out), "\n")
	}
	if len(ref) > 240 || !validRev(ref) || !(strings.HasPrefix(ref, "refs/heads/") || strings.HasPrefix(ref, "refs/tags/")) {
		return ""
	}
	return ref
}

func visibleLFS(known map[string]int64, o lfsObject) bool {
	n, ok := known[o.OID]
	return ok && n == o.Size
}

// Discovery and transfer each prove the pointer in the selected current
// published ref (the default branch if omitted). No walk over all history,
// internal PR refs, arbitrary revisions, textconv, or repository hooks.
func publishedLFS(ctx context.Context, dir, ref string, ids []string) map[string]int64 {
	if ref == "" || len(ids) == 0 || len(ids) > lfsMaxBatch {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	ref = publicLFSRef(ctx, dir, ref)
	if ref == "" {
		return nil
	}
	commit, err := resolve(ctx, dir, ref)
	if err != nil {
		return nil
	}
	args := []string{"grep", "-l", "-z", "-I", "-F", "--no-textconv", "--threads=1"}
	wanted := map[string]bool{}
	for _, oid := range ids {
		if !lfsOID.MatchString(oid) {
			return nil
		}
		if !wanted[oid] {
			args = append(args, "-e", "oid sha256:"+oid)
			wanted[oid] = true
		}
	}
	x, err := runGit(ctx, dir, 64<<10, nil, append(args, commit, "--")...)
	if err != nil || x.truncated {
		return nil
	}
	paths := strings.Split(strings.TrimSuffix(string(x.out), "\x00"), "\x00")
	if len(paths) > 64 {
		return nil
	}
	found := map[string]int64{}
	for _, loc := range paths {
		file, ok := strings.CutPrefix(loc, commit+":")
		clean, valid := cleanPath(file)
		if !ok || !valid || clean != file || file == "" {
			continue
		}
		entry, e := runGit(ctx, dir, 8<<10, nil, "--literal-pathspecs", "ls-tree", "-l", "-z", commit, "--", file)
		if e != nil || entry.truncated {
			continue
		}
		meta, name, ok := strings.Cut(strings.TrimSuffix(string(entry.out), "\x00"), "\t")
		fields := strings.Fields(meta)
		if !ok || name != file || len(fields) != 4 || fields[1] != "blob" || (fields[0] != "100644" && fields[0] != "100755") {
			continue
		}
		size, e := strconv.Atoi(fields[3])
		if e != nil || size < 0 || size > 1024 {
			continue
		}
		b, cut, e := blob(ctx, dir, commit, file, 1024)
		if e != nil || cut || len(b) != size {
			continue
		}
		lines := strings.Split(string(b), "\n")
		if len(lines) != 4 || lines[0] != "version https://git-lfs.github.com/spec/v1" || lines[3] != "" {
			continue
		}
		oid, ok := strings.CutPrefix(lines[1], "oid sha256:")
		rawSize, okSize := strings.CutPrefix(lines[2], "size ")
		n, e := strconv.ParseInt(rawSize, 10, 64)
		if ok && okSize && wanted[oid] && e == nil && n >= 0 && n <= lfsMaxObject && strconv.FormatInt(n, 10) == rawSize {
			found[oid] = n
		}
	}
	// Fail closed if the selected ref changed while scanning.
	current, err := resolve(ctx, dir, ref)
	if err != nil || current != commit {
		return nil
	}
	return found
}
