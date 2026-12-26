package main

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestConnectGuards(t *testing.T) {
	const route = "forge-0123456789abcdef.sol:8082,11055"
	host, proxy, err := parseRoute(route)
	if err != nil || host != "forge-0123456789abcdef.sol:8082" || proxy != "socks5h://127.0.0.1:11055" {
		t.Fatal("bad route")
	}
	for _, bad := range []string{"forge.sol:8082,11055", "example.org:80,123", "user@" + route, route + "/", strings.Replace(route, "8082", "65536", 1)} {
		if _, _, err := parseRoute(bad); err == nil {
			t.Fatal(bad)
		}
	}
	t.Chdir(t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("no_proxy", "")
	t.Setenv("NO_PROXY", ".sol")
	if !bypassesProxy(host) {
		t.Fatal("ignored proxy bypass")
	}
	t.Setenv("NO_PROXY", "localhost")
	run := func(args ...string) {
		t.Helper()
		if err := exec.Command("git", args...).Run(); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q")
	args := []string{"-repo", "atlas", "-route", route}
	if err := setupRemote("connect", append(args, "-dry-run")); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("git", "remote", "get-url", "origin").Run(); err == nil {
		t.Fatal("dry run wrote origin")
	}
	for _, bad := range []string{"{}", strings.Repeat("x", 4097), `{"Repository":"atlas","User":"owner","Token":"rbg_123456789abc_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`, `{"Repository":"other","User":"writer","Token":"rbg_123456789abc_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`} {
		f, err := os.CreateTemp(t.TempDir(), "grant")
		if err != nil {
			t.Fatal(err)
		}
		f.WriteString(bad)
		f.Seek(0, 0)
		old := os.Stdin
		os.Stdin = f
		err = setupRemote("connect", args)
		os.Stdin = old
		f.Close()
		if err == nil || !strings.Contains(err.Error(), "Git-only") {
			t.Fatal("grant validation")
		}
	}
	run("remote", "add", "origin", "https://example.invalid/upstream")
	if err := setupRemote("connect", append(args, "-dry-run")); err == nil {
		t.Fatal("retargeted existing origin")
	}
	url := "http://" + host + "/atlas.git"
	run("remote", "add", "gitbox", url)
	if err := checkRemote(context.Background(), "gitbox", url); err != nil {
		t.Fatal(err)
	}
	run("remote", "set-url", "--push", "gitbox", "https://example.invalid/upstream")
	if err := checkRemote(context.Background(), "gitbox", url); err == nil {
		t.Fatal("missed push override")
	}
}
func TestPublicConfig(t *testing.T) {
	c := Config{PublicReadOnlyAddr: "127.0.0.1:8091", PublicReadOnlyURL: "https://git.example.org"}
	if err := c.validateReadOnly("127.0.0.1:8080"); err != nil {
		t.Fatal(err)
	}
	for _, addr := range []string{"127.0.0.1:08091", ":8091"} {
		if c.validateReadOnly(addr) == nil {
			t.Fatal("listener conflict")
		}
	}
	for _, addr := range []string{"", ":8091", "0.0.0.0:8091", "127.0.0.1:0", "192.168.1.2:8091"} {
		c.PublicReadOnlyAddr = addr
		if c.validateReadOnly("") == nil {
			t.Fatal(addr)
		}
	}
	f := newSite(t, nil).f
	if _, err := f.adminCommand("config", []string{"-public-http", "127.0.0.1:8091", "-public-url", "http://git.example.org"}); err == nil {
		t.Fatal("accepted cleartext public origin")
	}
}
