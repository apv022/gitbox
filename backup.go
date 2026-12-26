package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// A backup is one tar.gz: backup.json first (what was captured, with every ref and every file
// hash), then repos/, forge/ and releases/ as they are in the data folder. It is taken while no
// Git write, import or upload can run, so refs, objects, forge state and release files agree.
// The file holds the release signing key and the session secret, so keep it private.

const backupVersion = 1

type backupManifest struct {
	Complete bool                         `json:"complete,omitempty"`
	Version  int                          `json:"version"`
	Created  time.Time                    `json:"created"`
	Refs     map[string]map[string]string `json:"refs"`  // repo -> ref -> object
	Files    map[string]string            `json:"files"` // relative file path -> sha256
}

// backupDirs are the parts of the data folder a backup carries. hooks/ is rewritten on start
// for the running binary, and tmp/ and backups/ are working space.
var backupDirs = []string{"repos", "forge", "releases"}

// backup writes a snapshot to w.
func (f *Forge) backup(ctx context.Context, w io.Writer) (*backupManifest, error) {
	f.writes.Lock()
	defer f.writes.Unlock()
	// State changes that are not Git writes (an issue comment) still take f.mu; hold it while
	// state.json is read so the copy is whole.
	f.lock()
	state, err := json.MarshalIndent(f.st, "", " ")
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	m := &backupManifest{Complete: true, Version: backupVersion, Created: f.now().UTC(), Refs: map[string]map[string]string{}, Files: map[string]string{}}
	for _, name := range f.repoNames() {
		dir, err := f.repoDir(name)
		if err != nil {
			return nil, err
		}
		rs, err := allRefs(ctx, dir)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		m.Refs[name] = rs
	}
	var files []string
	for _, d := range backupDirs {
		err := filepath.WalkDir(filepath.Join(f.root, d), func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !e.IsDir() && !e.Type().IsRegular() {
				return fmt.Errorf("unsupported snapshot entry %q", p)
			}
			if e.Type().IsRegular() {
				files = append(files, p)
			}
			return nil
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	sort.Strings(files)
	sum := sha256.Sum256(state)
	m.Files["forge/state.json"] = hex.EncodeToString(sum[:])
	for _, p := range files {
		rel := filepath.ToSlash(strings.TrimPrefix(p, f.root+string(filepath.Separator)))
		if rel == "forge/state.json" || (strings.HasPrefix(rel, "forge/") && strings.HasPrefix(path.Base(rel), ".")) {
			continue
		}
		h, err := fileSHA256(p)
		if err != nil {
			return nil, err
		}
		m.Files[rel] = h
	}
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	add := func(name string, mode int64, b []byte) error {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(b)), ModTime: m.Created, Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		_, err := tw.Write(b)
		return err
	}
	mb, _ := json.MarshalIndent(m, "", " ")
	if len(mb) > 64<<20 {
		return nil, errors.New("backup inventory exceeds 64 MiB")
	}
	if err := add("backup.json", 0o600, mb); err != nil {
		return nil, err
	}
	if err := add("forge/state.json", 0o600, state); err != nil {
		return nil, err
	}
	for _, p := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rel := filepath.ToSlash(strings.TrimPrefix(p, f.root+string(filepath.Separator)))
		if rel == "forge/state.json" || strings.HasPrefix(path.Base(rel), ".") && strings.HasPrefix(rel, "forge/") {
			continue
		}
		fi, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		fh, err := os.Open(p)
		if err != nil {
			return nil, err
		}
		err = tw.WriteHeader(&tar.Header{Name: rel, Mode: int64(fi.Mode().Perm()), Size: fi.Size(), ModTime: fi.ModTime(), Typeflag: tar.TypeReg})
		if err == nil {
			digest := sha256.New()
			_, err = io.Copy(io.MultiWriter(tw, digest), fh)
			if err == nil && hex.EncodeToString(digest.Sum(nil)) != m.Files[rel] {
				err = fmt.Errorf("file changed during backup: %s; pause writes and retry", rel)
			}
		}
		fh.Close()
		if err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	f.audit(principal{Owner: true, Via: "backup"}, "backup", "", fmt.Sprintf("%d repositories, %d files", len(m.Refs), len(files)))
	return m, nil
}

// backupToDir writes a snapshot into backups/ in the data folder.
func (f *Forge) backupToDir(ctx context.Context) (string, map[string]any, error) {
	dir := filepath.Join(f.root, "backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	name := filepath.Join(dir, "ritbox-"+f.now().UTC().Format("20060102-150405")+".tar.gz")
	m, err := f.backupFile(ctx, name)
	if err != nil {
		return "", nil, err
	}
	return name, map[string]any{"repositories": len(m.Refs), "files": len(m.Files)}, nil
}

func (f *Forge) backupFile(ctx context.Context, name string) (*backupManifest, error) {
	tmp := name + ".partial"
	fh, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	m, err := f.backup(ctx, fh)
	if err == nil {
		err = fh.Sync()
	}
	if cerr := fh.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, name)
	}
	if err != nil {
		os.Remove(tmp)
		return nil, err
	}
	return m, nil
}

// restore unpacks a backup into an empty data folder and checks it, without touching any
// other folder. It returns the opened forge and the verification report.
func restore(ctx context.Context, r io.Reader, root string) (*Forge, *verifyReport, error) {
	if !filepath.IsAbs(root) {
		return nil, nil, errors.New("the data folder must be an absolute path")
	}
	if fi, e := os.Lstat(filepath.Clean(root)); e == nil && !fi.IsDir() {
		return nil, nil, errors.New("restore requires a real directory")
	}
	if ents, err := os.ReadDir(root); err == nil && len(ents) > 0 {
		return nil, nil, fmt.Errorf("%s is not empty; restore only into a new folder", root)
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, nil, err
	}
	m, err := scanBackup(ctx, r, root)
	if err != nil {
		return nil, nil, err
	}
	// Empty directories that Git needs (refs/heads, refs/tags) are not in the archive.
	ents, _ := os.ReadDir(filepath.Join(root, "repos"))
	for _, e := range ents {
		for _, d := range []string{"refs/heads", "refs/tags", "objects/info", "objects/pack"} {
			os.MkdirAll(filepath.Join(root, "repos", e.Name(), filepath.FromSlash(d)), 0o700)
		}
	}
	f, err := openForge(root)
	if err != nil {
		return nil, nil, err
	}
	rep := f.verify(ctx, m)
	return f, rep, nil
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

type verifyReport struct {
	Repos    int      `json:"repositories"`
	Refs     int      `json:"refs"`
	Files    int      `json:"files"`
	Problems []string `json:"problems,omitempty"`
}

func (r *verifyReport) OK() bool { return len(r.Problems) == 0 }

// verify checks every repository with git fsck, and, given a backup manifest, that refs and
// files match it exactly. It also checks that the forge state and the repositories agree.
func (f *Forge) verify(ctx context.Context, m *backupManifest) *verifyReport {
	rep := &verifyReport{}
	bad := func(format string, a ...any) { rep.Problems = append(rep.Problems, fmt.Sprintf(format, a...)) }
	names := f.repoNames()
	for _, name := range names {
		dir, err := f.repoDir(name)
		if err != nil {
			bad("%s: %v", name, err)
			continue
		}
		rep.Repos++
		if _, err := runGit(ctx, dir, 64<<10, nil, "fsck", "--full", "--strict", "--no-progress", "--no-dangling"); err != nil {
			bad("%s: git fsck: %v", name, err)
		}
		rs, err := allRefs(ctx, dir)
		if err != nil {
			bad("%s: %v", name, err)
			continue
		}
		rep.Refs += len(rs)
		if m != nil {
			want, ok := m.Refs[name]
			if !ok {
				bad("%s: not in the backup", name)
			}
			for ref, id := range want {
				if rs[ref] != id {
					bad("%s: %s is %q, backup says %s", name, ref, rs[ref], id)
				}
			}
			for ref := range rs {
				if _, ok := want[ref]; !ok {
					bad("%s: %s is not in the backup", name, ref)
				}
			}
		}
	}
	if m != nil {
		for name := range m.Refs {
			if !contains(names, name) {
				bad("%s: missing", name)
			}
		}
		for rel, sum := range m.Files {
			if !inventoryPath(rel) {
				bad("invalid inventory path")
				continue
			}
			h, err := fileSHA256(filepath.Join(f.root, filepath.FromSlash(rel)))
			if err != nil {
				bad("%s: %v", rel, err)
				continue
			}
			rep.Files++
			if h != sum {
				bad("%s: checksum differs", rel)
			}
		}
	}
	// Release files the state lists must exist with the recorded hashes.
	f.view(func(st *state) {
		for repo, rels := range st.Releases {
			for _, rel := range rels {
				for _, a := range rel.Assets {
					if !validRepo(repo) || !assetName.MatchString(a.Name) {
						bad("invalid release asset path")
						continue
					}
					h, err := fileSHA256(f.assetPath(repo, rel.Tag, a.Name))
					if err != nil || h != a.SHA256 {
						bad("%s %s %s: release file missing or changed", repo, rel.Tag, a.Name)
					}
				}
			}
		}
		for name := range st.Repos {
			if !contains(names, name) {
				bad("%s: in the forge state but has no repository", name)
			}
		}
	})
	sort.Strings(rep.Problems)
	return rep
}

// Verify and restore share the same stream checks. An empty destination
// discards content, so verify never extracts a second copy onto disk.
func scanBackup(ctx context.Context, r io.Reader, root string) (*backupManifest, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	defer gz.Close()
	seen := map[string]bool{}
	var m *backupManifest
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		name := h.Name
		if h.Typeflag != tar.TypeReg || seen[name] || (name != "backup.json" && !inventoryPath(name)) {
			return nil, fmt.Errorf("unexpected entry %q in the backup", name)
		}
		if name == "backup.json" {
			if m != nil {
				return nil, errors.New("duplicate backup manifest")
			}
			m, err = decodeInventory(tr, h)
			if err != nil {
				return nil, err
			}
			continue
		}
		top, _, _ := strings.Cut(name, "/")
		if m == nil || !contains(backupDirs, top) {
			return nil, fmt.Errorf("unexpected entry %q in the backup", name)
		}
		if _, ok := m.Files[name]; !ok && (m.Complete || top != "repos") {
			return nil, fmt.Errorf("unexpected file %s", name)
		}
		var out io.Writer = io.Discard
		var fh *os.File
		if root != "" {
			dst := filepath.Join(root, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				return nil, err
			}
			fh, err = os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, os.FileMode(h.Mode).Perm()&0o700|0o600)
			if err != nil {
				return nil, err
			}
			out = fh
		}
		sum := sha256.New()
		_, err = io.Copy(io.MultiWriter(out, sum), tr)
		digest := hex.EncodeToString(sum.Sum(nil))
		if expected, ok := m.Files[name]; ok && digest != expected {
			err = fmt.Errorf("checksum differs for %s", name)
		}
		if strings.HasPrefix(name, "repos/") && strings.HasSuffix(path.Dir(name), ".git/lfs-objects") && digest != path.Base(name) {
			err = errors.New("invalid LFS content digest")
		}
		seen[name] = true
		if fh != nil {
			if cerr := fh.Close(); err == nil {
				err = cerr
			}
		}
		if err != nil {
			return nil, err
		}
	}
	if m == nil {
		return nil, errors.New("not a ritbox backup")
	}
	for name := range m.Files {
		if !seen[name] {
			return nil, fmt.Errorf("missing file %s", name)
		}
	}
	if n, err := io.Copy(io.Discard, io.LimitReader(gz, 1)); err != nil || n != 0 {
		return nil, errors.New("incomplete or trailing backup data")
	}
	return m, nil
}
func readBackupManifest(name string) (*backupManifest, error) {
	fh, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	return scanBackup(context.Background(), fh, "")
}

func inventoryPath(name string) bool {
	top, tail, ok := strings.Cut(name, "/")
	return ok && tail != "" && contains(backupDirs, top) && fs.ValidPath(name) && !strings.ContainsAny(name, "\\\x00")
}
func decodeInventory(r io.Reader, h *tar.Header) (*backupManifest, error) {
	if h.Typeflag != tar.TypeReg || h.Size > 64<<20 {
		return nil, errors.New("invalid backup manifest size or type")
	}
	var m backupManifest
	b, err := io.ReadAll(io.LimitReader(r, 64<<20))
	if err != nil || json.Unmarshal(b, &m) != nil || m.Version != backupVersion || m.Refs == nil || m.Files["forge/state.json"] == "" {
		return nil, errors.New("invalid or unsupported backup manifest")
	}
	for key, digest := range m.Files {
		if _, err := hex.DecodeString(digest); !inventoryPath(key) || len(digest) != 64 || err != nil {
			return nil, errors.New("invalid backup file inventory")
		}
	}
	for name := range m.Refs {
		if !validRepo(name) {
			return nil, errors.New("invalid repository in backup")
		}
	}
	return &m, nil
}
