package main

import (
	"net/url"
	"strings"
)

// Keep presentation state independent of repository and account records.
func (q *rq) setView(page string, data map[string]any) {
	data["IsBlob"] = page == "blob"
	switch page {
	case "repo", "blob", "tree":
		page = "files"
	case "commit":
		page = "commits"
	case "refs", "issues", "issue", "newissue":
		page, _ = data["Kind"].(string)
	case "release", "newrelease":
		page = "releases"
	case "invited":
		page = "settings"
	case "token":
		page = "tokens"
	}
	data["Section"] = page
	if page == "admin" {
		data["WebBase"] = displayRemote(q.f.cfg.PublicURL, false)
	}
	if repo, ok := data["Repo"].(*repoView); ok {
		if page == "settings" {
			_, data["HasGitHubSettings"] = data["CanGitHub"]
			source := displayRemote(repo.Mirror, false)
			data["SourceURL"] = source
			data["GitHubMirror"] = strings.HasPrefix(strings.ToLower(source), "https://github.com/")
		}
		data["WebRemote"] = displayRemote(repo.Clone, false)
		data["DeviceRemote"] = displayRemote(repo.SolClone, true)
	}
	if clone, ok := data["Clone"].(string); ok {
		data["Clone"] = displayRemote(clone, false)
	}
}

// Only offer shell commands for configured, credential-free remote URLs.
func displayRemote(raw string, device bool) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "'?# \t\r\n") {
		return ""
	}
	if device && u.Scheme == "sol" || !device && (u.Scheme == "https" || u.Scheme == "http") {
		return raw
	}
	return ""
}
