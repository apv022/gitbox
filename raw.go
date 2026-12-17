package main

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"
)

const maxRawBytes = 2 << 20

func (f *Forge) rawFile(w http.ResponseWriter, r *http.Request) bool {
	repo, sub, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if !ok || sub != "raw" {
		return false
	}
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	missing := func() { http.Error(w, "not found", http.StatusNotFound) }
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return true
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q) != 2 || len(q["ref"]) != 1 || len(q["path"]) != 1 || !validRepo(repo) {
		missing()
		return true
	}
	id, file := q.Get("ref"), q.Get("path")
	clean, valid := cleanPath(file)
	if !fullCommit.MatchString(id) || !valid || clean == "" || clean != file || len(file) > 1024 || strings.ContainsAny(file, "\\\r\n\t\x00") {
		missing()
		return true
	}
	if !f.repoMeta(repo).Public {
		missing()
		return true
	}
	dir, err := f.repoDir(repo)
	if err != nil {
		missing()
		return true
	}
	ctx := r.Context()
	resolved, err := resolve(ctx, dir, id)
	if err != nil || resolved != id {
		missing()
		return true
	}
	// Do not expose dangling objects or internal PR objects that were never
	// reachable from a branch or tag in the public repository.
	refs, err := runGit(ctx, dir, 1024, nil, "for-each-ref", "--count=1", "--format=%(refname)", "--contains="+id, "refs/heads/", "refs/tags/")
	if err != nil || len(refs.out) == 0 || refs.truncated {
		missing()
		return true
	}
	parent := path.Dir(file)
	if parent == "." {
		parent = ""
	}
	entries, err := tree(ctx, dir, id, parent)
	if err != nil {
		missing()
		return true
	}
	regular := false
	var size int64
	for _, e := range entries {
		if e.Path == file && (e.Mode == "100644" || e.Mode == "100755") && e.Size >= 0 && e.Size <= maxRawBytes {
			regular = true
			size = e.Size
			break
		}
	}
	if !regular {
		missing()
		return true
	}
	b, cut, err := blob(ctx, dir, id, file, maxRawBytes)
	if err != nil || cut || int64(len(b)) != size || !f.repoMeta(repo).Public {
		missing()
		return true
	}
	typ := "application/octet-stream"
	if utf8.Valid(b) && !strings.ContainsRune(string(b), 0) {
		typ = "text/plain; charset=utf-8"
	}
	h.Set("Content-Type", typ)
	h.Set("Content-Disposition", "attachment")
	h.Set("Content-Length", strconv.Itoa(len(b)))
	sum := sha256.Sum256(b)
	h.Set("Content-Digest", "sha-256=:"+base64.StdEncoding.EncodeToString(sum[:])+":")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(b)
	}
	return true
}
