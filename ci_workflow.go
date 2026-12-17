package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"path"
	"regexp"
	"strings"
)

const ciSpecPath = ".gitbox/workflow.json"
const ciSpecMax = 8192

var ciSHA256 = regexp.MustCompile("^[0-9a-f]{64}$")

type ciStep struct {
	Kind   string `json:"kind"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}
type ciWorkflow struct {
	Version int      `json:"version"`
	Steps   []ciStep `json:"steps"`
}

func parseCIWorkflow(b []byte) (ciWorkflow, error) {
	var spec ciWorkflow
	if len(b) > ciSpecMax {
		return spec, fail("bad_request", "workflow exceeds configured limit")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(&spec) != nil || d.Decode(new(any)) != io.EOF || len(spec.Steps) == 0 || len(spec.Steps) > 8 {
		return ciWorkflow{}, fail("bad_request", "invalid workflow version, format or step count")
	}
	if spec.Version == 3 && len(spec.Steps) == 1 {
		step := spec.Steps[0]
		if step.Kind == "go-test" && step.Path == "." && ciSHA256.MatchString(step.SHA256) {
			return spec, nil
		}
	}
	if spec.Version == 2 && len(spec.Steps) == 1 {
		step := spec.Steps[0]
		if step.Kind == "go-compile" && step.Path == "package.go" && ciSHA256.MatchString(step.SHA256) {
			return spec, nil
		}
	}
	if spec.Version != 1 {
		return ciWorkflow{}, fail("bad_request", "unsupported workflow version or build step")
	}
	seen := map[string]bool{}
	for _, s := range spec.Steps {
		cp, ok := cleanPath(s.Path)
		if s.Kind != "verify-sha256" || !ok || cp == "" || cp != s.Path ||
			len(cp) > 512 || strings.ContainsAny(cp, "\\\t") || seen[cp] || !ciSHA256.MatchString(s.SHA256) {
			return ciWorkflow{}, fail("bad_request", "unsupported or unsafe workflow step")
		}
		seen[cp] = true
	}
	return spec, nil
}

func loadCIWorkflow(ctx context.Context, dir, commit string) (ciWorkflow, string, error) {
	parent := path.Dir(ciSpecPath)
	es, err := tree(ctx, dir, commit, parent)
	if err != nil {
		return ciWorkflow{}, "", fail("not_found", "missing workflow file at commit")
	}
	for _, e := range es {
		if e.Path == ciSpecPath && (e.Mode == "100644" || e.Mode == "100755") && e.Size >= 0 && e.Size <= ciSpecMax {
			b, cut, err := blob(ctx, dir, commit, ciSpecPath, ciSpecMax)
			if err != nil || cut || int64(len(b)) != e.Size {
				break
			}
			spec, err := parseCIWorkflow(b)
			if err == nil && spec.Version == 2 {
				_, err = compileSource(ctx, dir, commit, spec.Steps[0])
			}
			if err == nil && spec.Version == 3 {
				_, err = projectSource(ctx, dir, commit, spec.Steps[0].SHA256)
			}
			return spec, ciDigest(string(b)), err
		}
	}
	return ciWorkflow{}, "", fail("bad_request", "workflow must be a bounded regular file")
}

// Read an object from a fixed tree, never follow a checkout symlink or a filter.
func compileSource(ctx context.Context, dir, commit string, step ciStep) ([]byte, error) {
	return sourceFile(ctx, dir, commit, step.Path, step.SHA256)
}

func sourceFile(ctx context.Context, dir, commit, name, digest string) ([]byte, error) {
	const limit = 64 << 10
	entries, err := tree(ctx, dir, commit, "")
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.Path == name && (e.Mode == "100644" || e.Mode == "100755") && e.Size > 0 && e.Size <= limit {
			b, cut, err := blob(ctx, dir, commit, name, limit)
			if err == nil && !cut && int64(len(b)) == e.Size && (digest == "" || ciDigest(string(b)) == digest) {
				return b, nil
			}
			break
		}
	}
	return nil, fail("bad_request", "compile input must be a matching regular file of 1 to 65536 bytes")
}

// Version 3 binds the ordered bytes of the entire fixed project. No checkout,
// module metadata, hooks, credentials or paths supplied by a workflow.
func projectSource(ctx context.Context, dir, commit, digest string) ([]byte, error) {
	var files [][]byte
	for _, name := range []string{"package.go", "helper.go", "package_test.go"} {
		b, err := sourceFile(ctx, dir, commit, name, "")
		if err != nil {
			return nil, err
		}
		files = append(files, b)
	}
	data, err := json.Marshal(files)
	if err != nil || len(data) > 64<<10 || ciDigest(string(data)) != digest {
		return nil, fail("bad_request", "project exceeds 64 KiB or does not match its digest")
	}
	return data, nil
}
