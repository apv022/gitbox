package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLFSRealClone(t *testing.T) {
	if _, err := exec.LookPath("git-lfs"); err != nil {
		t.Skip("Git LFS client is not installed")
	}
	s := newSite(t, nil)
	for _, name := range []string{"music", "public"} {
		if err := s.f.createRepo(context.Background(), owner(), name, "", name == "public", false); err != nil {
			t.Fatal(err)
		}
	}
	own := ownerCred(t, s.f)
	src := s.clone(own, "music")
	s.must(own, src, "lfs", "install", "--local")
	s.must(own, src, "lfs", "track", "*.bin")
	s.must(own, src, "add", ".gitattributes")
	payload := strings.Repeat("not a Git LFS pointer\x00", 1000)
	commitFile(t, s, src, "record.bin", payload, "binary")
	if got := s.must(own, src, "show", "HEAD:record.bin"); !strings.Contains(got, "oid sha256:") {
		t.Fatal("expected pointer in Git")
	}
	s.must(own, src, "push", "origin", "HEAD:main")
	dst := s.clone(own, "music")
	s.must(own, dst, "lfs", "install", "--local")
	s.must(own, dst, "lfs", "pull")
	got, err := os.ReadFile(filepath.Join(dst, "record.bin"))
	if err != nil || string(got) != payload {
		t.Fatalf("clone did not smudge LFS object: %d bytes, %v", len(got), err)
	}
	s.mustFail(cred{}, t.TempDir(), noUser, "clone", s.url+"/music.git")
	s.must(own, src, "remote", "add", "public", s.url+"/public.git")
	s.must(own, src, "push", "public", "HEAD:main")
	dst = s.clone(cred{}, "public")
	s.must(own, dst, "lfs", "install", "--local")
	s.must(cred{}, dst, "lfs", "pull")
	if got, err = os.ReadFile(filepath.Join(dst, "record.bin")); err != nil || string(got) != payload {
		t.Fatalf("anonymous public LFS clone got %d bytes: %v", len(got), err)
	}
	var snapshot bytes.Buffer
	if _, err := s.f.backup(context.Background(), &snapshot); err != nil {
		t.Fatal(err)
	}
	restored, verified, err := restore(context.Background(), &snapshot, filepath.Join(t.TempDir(), "restored"))
	if err != nil || !verified.OK() {
		t.Fatalf("verify restored LFS storage: %v %+v", err, verified)
	}
	copy := newSite(t, restored)
	dst = copy.clone(own, "music")
	copy.must(own, dst, "lfs", "install", "--local")
	copy.must(own, dst, "lfs", "pull")
	if got, err = os.ReadFile(filepath.Join(dst, "record.bin")); err != nil || string(got) != payload {
		t.Fatalf("restored LFS clone got %d bytes: %v", len(got), err)
	}

}

func TestLFSScopedImmutableObject(t *testing.T) {
	s := newSite(t, nil)
	for _, repo := range []string{"private", "public"} {
		if err := s.f.createRepo(context.Background(), owner(), repo, "", repo == "public", false); err != nil {
			t.Fatal(err)
		}
	}
	own := ownerCred(t, s.f)
	path := "/private.git/info/lfs/objects/"
	raw := []byte("candidate test bytes")
	oid := fmt.Sprintf("%x", sha256.Sum256(raw))
	upload := fmt.Sprintf(`{"operation":"upload","objects":[{"oid":%q,"size":%d}]}`, oid, len(raw))
	do := func(method, path string, c cred, body []byte, ticket string) (int, []byte, http.Header) {
		t.Helper()
		r, err := http.NewRequest(method, s.url+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Content-Type", lfsMedia)
		r.Header.Set(lfsTicketHeader, ticket)
		r.Header.Set("X-Forwarded-Host", "wrong.invalid")
		if c.user != "" {
			r.SetBasicAuth(c.user, c.token)
		}
		w, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer w.Body.Close()
		b, err := io.ReadAll(w.Body)
		if err != nil {
			t.Fatal(err)
		}
		return w.StatusCode, b, w.Header
	}
	getTicket := func(path, op, request string, c cred) string {
		t.Helper()
		status, b, h := do("POST", path+"batch", c, []byte(request), "")
		var response struct{ Objects []lfsResult }
		if err := json.Unmarshal(b, &response); status != 200 || h.Get("Cache-Control") != "private, no-store" || err != nil || len(response.Objects) != 1 {
			t.Fatalf("batch response %d %s (%v)", status, b, err)
		}
		action := response.Objects[0].Actions[op]
		if action.Href != s.url+path+oid || strings.Contains(string(b), own.token) {
			t.Fatalf("unexpected generated LFS action: %v", action)
		}
		return action.Header[lfsTicketHeader]
	}
	for _, repo := range []string{"private", "nonexistent"} {
		p := "/" + repo + ".git/info/lfs/objects/batch"
		if status, _, _ := do("POST", p, cred{}, []byte(strings.Replace(upload, "upload", "download", 1)), ""); status != 401 {
			t.Fatalf("anonymous private/missing distinction: %s = %d", repo, status)
		}
	}
	ticket := getTicket(path, "upload", upload, own)
	wrong := bytes.Repeat([]byte("x"), len(raw))
	for _, test := range []struct {
		method, path, token string
		body                []byte
		want                int
	}{
		{"PUT", path + oid, "", raw, 404},
		{"PUT", "/public.git/info/lfs/objects/" + oid, ticket, raw, 404},
		{"PUT", path + oid, ticket, raw[:1], 422},
		{"PUT", path + oid, ticket, wrong, 422},
		{"GET", path + oid, ticket, nil, 404},
		{"POST", path + oid, ticket, raw, 405},
		{"PUT", path + oid, ticket, raw, 200},
		{"PUT", path + oid, ticket, wrong, 200}, // existing immutable bytes are never overwritten
	} {
		if status, b, _ := do(test.method, test.path, cred{}, test.body, test.token); status != test.want {
			t.Fatalf("%s %s: got %d want %d: %s", test.method, test.path, status, test.want, b)
		}
	}
	read := getTicket(path, "download", strings.Replace(upload, "upload", "download", 1), own)
	if status, b, h := do("GET", path+oid, cred{}, nil, read); status != 200 || !bytes.Equal(b, raw) || h.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("GET object: %d: %s", status, b)
	}
	dir, err := s.f.repoDir("private")
	if err != nil {
		t.Fatal(err)
	}
	reserve, err := os.Create(filepath.Join(dir, "lfs-objects", strings.Repeat("f", 64)))
	if err != nil {
		t.Fatal(err)
	}
	if err := reserve.Truncate(lfsMaxRepo - int64(len(raw))); err != nil {
		t.Fatal(err)
	}
	if err := reserve.Close(); err != nil {
		t.Fatal(err)
	}
	next := []byte("would exceed test quota")
	nextOID := fmt.Sprintf("%x", sha256.Sum256(next))
	nextTicket := s.f.lfsTicket("private", "upload", lfsObject{OID: nextOID, Size: int64(len(next))}, strings.SplitN(read, ":", 2)[0], "")
	if status, _, _ := do("PUT", path+nextOID, cred{}, next, nextTicket); status != 507 {
		t.Fatalf("sparse quota fixture: %d", status)
	}

	id, _, ok := splitSecret("rbx", own.token)
	if !ok {
		t.Fatal("bad test token")
	}
	if err := s.f.revokeToken(owner(), id, false); err != nil {
		t.Fatal(err)
	}
	if status, _, _ := do("GET", path+oid, cred{}, nil, read); status != 404 {
		t.Fatalf("revoked ticket: %d", status)
	}
}

func TestLFSAnonymousRequiresPublishedPointer(t *testing.T) {
	if _, err := exec.LookPath("git-lfs"); err != nil {
		t.Skip("Git LFS client is not installed")
	}
	s := newSite(t, nil)
	own := ownerCred(t, s.f)
	if err := s.f.createRepo(context.Background(), owner(), "files", "", true, false); err != nil {
		t.Fatal(err)
	}
	source := s.clone(own, "files")
	s.must(own, source, "lfs", "install", "--local")
	s.must(own, source, "lfs", "track", "*.bin")
	s.must(own, source, "add", ".gitattributes")
	payload := "private staging sentinel\x00"
	oid := fmt.Sprintf("%x", sha256.Sum256([]byte(payload)))
	commitFile(t, s, source, "thing.bin", payload, "stage only")
	s.must(own, source, "lfs", "push", "--all", "origin")
	call := func(verb, path, input, ticket string) (int, []byte) {
		t.Helper()
		req, err := http.NewRequest(verb, s.url+"/files.git/info/lfs/objects/"+path, strings.NewReader(input))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", lfsMedia)
		req.Header.Set(lfsTicketHeader, ticket)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, body
	}
	batch := func(queryOID, ref string) lfsResult {
		t.Helper()
		request := fmt.Sprintf(`{"operation":"download","ref":{"name":%q},"objects":[{"oid":%q,"size":%d}]}`, ref, queryOID, len(payload))
		status, b := call("POST", "batch", request, "")
		var response struct{ Objects []lfsResult }
		if err := json.Unmarshal(b, &response); status != 200 || err != nil || len(response.Objects) != 1 {
			t.Fatalf("batch: %d %s (%v)", status, b, err)
		}
		return response.Objects[0]
	}
	orphan := batch(oid, "refs/heads/main")
	missing := batch(strings.Repeat("1", 64), "refs/heads/main")
	if orphan.Error == nil || missing.Error == nil || *orphan.Error != *missing.Error || orphan.Error.Code != 404 || orphan.Actions != nil {
		t.Fatalf("orphan disclosed: %+v missing=%+v", orphan, missing)
	}
	s.must(own, source, "push", "origin", "HEAD:main")
	published := batch(oid, "refs/heads/main")
	a := published.Actions["download"]
	if a.Href == "" {
		t.Fatalf("published object unavailable: %+v", published.Error)
	}
	ticket := a.Header[lfsTicketHeader]
	if status, b := call("GET", oid, "", ticket); status != 200 || string(b) != payload {
		t.Fatalf("published transfer: %d %q", status, b)
	}
	if got := batch(oid, "refs/pull/1/head"); got.Error == nil || got.Error.Code != 404 {
		t.Fatalf("unsupported ref granted: %+v", got)
	}
	if err := s.f.setRepo(context.Background(), owner(), "files", repoSettings{Public: new(false)}, false); err != nil {
		t.Fatal(err)
	}
	if status, _ := call("GET", oid, "", ticket); status != 404 {
		t.Fatalf("old ticket after making repo private: %d", status)
	}
	if err := s.f.setRepo(context.Background(), owner(), "files", repoSettings{Public: new(true)}, false); err != nil {
		t.Fatal(err)
	}
	s.must(own, source, "rm", "thing.bin")
	commitFile(t, s, source, "oid.txt", "oid sha256:"+oid+"\n", "remove canonical pointer")
	s.must(own, source, "push", "origin", "HEAD:main")
	if status, _ := call("GET", oid, "", ticket); status != 404 {
		t.Fatalf("stale ticket after ref change: %d", status)
	}
	if got := batch(oid, "refs/heads/main"); got.Error == nil || got.Error.Code != 404 {
		t.Fatalf("plain text masqueraded as pointer: %+v", got)
	}
}
