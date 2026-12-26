package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// Repack synthetic data so gzip and tar checksums stay valid and the restore
// must actually verify the backup's file inventory.
func reviewStoreRepack(t *testing.T, original []byte, target string, duplicate bool) io.Reader {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(original))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	found := false
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		copies := 1
		if h.Name == target {
			found = true
			if duplicate {
				copies++
			} else if target == "forge/state.json" {
				b = bytes.Replace(b, []byte("private description"), []byte("changed description"), 1)
				if !bytes.Contains(b, []byte("changed description")) {
					t.Fatal("missing fixture description")
				}
			} else {
				b[0] ^= 1
			}
		}
		for range copies {
			if err := tw.WriteHeader(h); err != nil {
				t.Fatal(err)
			}
			if _, err := tw.Write(b); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !found {
		t.Fatalf("missing %q", target)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf
}

func TestReviewStoreRestoreIntegrity(t *testing.T) {
	ctx := context.Background()
	f := newSite(t, nil).f
	if err := f.createRepo(ctx, owner(), "notes", "private description", false, false); err != nil {
		t.Fatal(err)
	}
	payload := []byte("synthetic LFS object")
	rel := fmt.Sprintf("repos/notes.git/lfs-objects/%x", sha256.Sum256(payload))
	file := filepath.Join(f.root, rel)
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, payload, 0600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := f.backup(ctx, &buf); err != nil {
		t.Fatal(err)
	}
	snapshot := buf.Bytes()
	if _, rep, err := restore(ctx, bytes.NewReader(snapshot), t.TempDir()); err != nil || !rep.OK() {
		t.Fatalf("original: %v %+v", err, rep)
	}
	for _, tc := range []struct{ label, path string }{
		{"state", "forge/state.json"}, {"lfs", rel}, {"duplicate", "backup.json"}, {"gzip trailer", ""},
	} {
		t.Run(tc.label, func(t *testing.T) {
			var reader io.Reader
			if tc.path == "" {
				reader = bytes.NewReader(snapshot[:len(snapshot)-8])
			} else {
				reader = reviewStoreRepack(t, snapshot, tc.path, tc.path == "backup.json")
			}
			if _, rep, err := restore(ctx, reader, t.TempDir()); err == nil && rep.OK() {
				t.Fatal("damaged snapshot verified as clean")
			}
		})
	}
}

func TestReviewStoreHistoryLiteral(t *testing.T) {
	s := newSite(t, nil)
	dir := t.TempDir()
	s.must(cred{}, dir, "init", "-q")
	commitFile(t, s, dir, "one.txt", "first", "first")
	commitFile(t, s, dir, "two.txt", "second", "second")
	id := s.must(cred{}, dir, "rev-parse", "HEAD")
	commits, err := history(context.Background(), dir, id, "", "*.txt", 0, 10)
	if err != nil || len(commits) != 0 {
		t.Fatalf("nonexistent literal filename returned %d commits, err=%v", len(commits), err)
	}
}

func TestReviewStoreVerifyStream(t *testing.T) {
	f := newSite(t, nil).f
	var b bytes.Buffer
	if _, err := f.backup(t.Context(), &b); err != nil {
		t.Fatal(err)
	}
	if _, err := scanBackup(t.Context(), bytes.NewReader(b.Bytes()), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := scanBackup(t.Context(), bytes.NewReader(b.Bytes()[:b.Len()-8]), ""); err == nil {
		t.Fatal("truncated archive passed verify")
	}
	for _, name := range []string{"/absolute", "../outside", "forge/../../outside", "forge/..", "repos/.", "forge/a\\b", "tmp/x", "../forge/state.json"} {
		if inventoryPath(name) {
			t.Fatal("invalid manifest path", name)
		}
	}
}
