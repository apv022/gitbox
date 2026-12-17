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
	if d.Decode(&spec) != nil || d.Decode(new(any)) != io.EOF || spec.Version != 1 || len(spec.Steps) == 0 || len(spec.Steps) > 8 {
		return ciWorkflow{}, fail("bad_request", "invalid workflow version, format or step count")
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
			return spec, ciDigest(string(b)), err
		}
	}
	return ciWorkflow{}, "", fail("bad_request", "workflow must be a bounded regular file")
}
