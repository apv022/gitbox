package main

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
)

func TestRejectUnpinnedInputs(t *testing.T) {
	image := "sha256:" + strings.Repeat("a", 64)
	hash := func(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
	large := strings.Repeat("a", 65537)
	t.Setenv("PATH", t.TempDir())
	for _, tc := range []struct{ image, src, digest string }{
		{"latest", "package demo", hash("package demo")},
		{image, "package demo", hash("package other")},
		{image, "", hash("")},
		{image, large, hash(large)},
	} {
		if validatedInput(tc.image, tc.digest, strings.NewReader(tc.src)) != nil {
			t.Fatal("accepted unsafe input")
		}
	}
	if compile(t.Context(), image, hash("package demo"), strings.NewReader("package demo")) != 1 {
		t.Fatal("did not fail closed without Docker")
	}
}
