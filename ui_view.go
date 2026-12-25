package main

import (
	"net/url"
	"strings"
	"time"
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
			if link, ok := data["GitHub"].(githubView); ok && data["CanGitHub"] == true {
				data["PushInfo"] = lastPushInfo(link.LastPush)
				if dir, err := q.f.repoDir(repo.Name); err == nil {
					if heads, err := refs(q.ctx(), dir, "heads"); err == nil {
						var branches []ref
						for _, head := range heads {
							if validBranch(head.Name) && hexID.MatchString(head.Commit) {
								branches = append(branches, head)
							}
						}
						data["PushBranches"] = branches
						data["BranchesLoaded"] = true
					}
				}
			}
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

// The connection view records a branch, full object ID and RFC3339 time.
// Leave other formats intact for mixed-version installations.
type pushInfo struct{ Branch, Commit, Timestamp, Date string }

func lastPushInfo(value string) *pushInfo {
	fields := strings.Fields(value)
	if len(fields) != 3 || !hexID.MatchString(fields[1]) {
		return nil
	}
	when, err := time.Parse(time.RFC3339, fields[2])
	if err != nil {
		return nil
	}
	return &pushInfo{fields[0], fields[1], fields[2], when.UTC().Format("2 Jan 2006 · 15:04 UTC")}
}
