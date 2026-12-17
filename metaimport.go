package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// importMeta copies what a GitHub or Forgejo (Gitea-compatible) API says about a repository —
// issues, pull requests with their comments, and releases with their files — into a Ritbox
// repository that already holds the Git data (normally a fresh mirror). Numbers are kept, and
// each item records where it came from. The source is only read.

type metaSource struct {
	Kind   string // github or forgejo
	API    string // https://api.github.com, https://codeberg.org/api/v1, ...
	Repo   string // owner/name
	Token  string // optional, for private sources and rate limits; never stored
	Limit  int
	DryRun bool
	Strict bool
}

type metaReport struct {
	DryRun            bool     `json:"dry_run,omitempty"`
	Ready             bool     `json:"ready"`
	Source            string   `json:"source"`
	Issues            int      `json:"issues"`
	Pulls             int      `json:"pull_requests"`
	PullHeads         int      `json:"pull_heads_present"`
	HistoricalReviews int      `json:"historical_reviews"`
	Comments          int      `json:"comments"`
	Releases          int      `json:"releases"`
	Assets            int      `json:"release_files"`
	AssetBytes        int64    `json:"release_bytes"`
	Skipped           []string `json:"skipped,omitempty"`
	NotCarried        []string `json:"not_carried"`
	TruncatedAt       int      `json:"truncated_at,omitempty"`
	CommentsNote      string   `json:"comments_note,omitempty"`
}

// notCarried is what no import here brings over, said once in every report.
var notCarried = []string{
	"labels, milestones, assignees, reactions and projects",
	"line comments on diffs and non-GitHub review records; historical GitHub reviews never count as local approval",
	"accounts: authors are kept as source:login text, with no Ritbox account",
	"webhooks, CI runs and their logs, deploy keys, secrets and branch protection; tracked workflow files remain Git data",
	"Git LFS objects (pointer files stay in Git; fetch the objects from the source separately)",
	"wiki (a separate Git repository: mirror it as its own repository)",
}

var repoSlug = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

type apiUser struct {
	Login string `json:"login"`
}

type apiIssue struct {
	Number      int             `json:"number"`
	Title       string          `json:"title"`
	Body        string          `json:"body"`
	State       string          `json:"state"`
	User        apiUser         `json:"user"`
	Created     time.Time       `json:"created_at"`
	Updated     time.Time       `json:"updated_at"`
	HTMLURL     string          `json:"html_url"`
	Comments    int             `json:"comments"`
	PullRequest json.RawMessage `json:"pull_request"`
}

type apiPull struct {
	Merged      bool       `json:"merged"`
	MergedAt    *time.Time `json:"merged_at"`
	MergedBy    *apiUser   `json:"merged_by"`
	MergeCommit string     `json:"merge_commit_sha"`
	Base        struct {
		Ref string `json:"ref"`
	} `json:"base"`
	Head struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"head"`
}

type apiReview struct {
	ID        int64     `json:"id"`
	State     string    `json:"state"`
	Body      string    `json:"body"`
	Commit    string    `json:"commit_id"`
	User      apiUser   `json:"user"`
	Submitted time.Time `json:"submitted_at"`
}

type apiComment struct {
	Body    string    `json:"body"`
	User    apiUser   `json:"user"`
	Created time.Time `json:"created_at"`
}

type apiRelease struct {
	Tag       string     `json:"tag_name"`
	Name      string     `json:"name"`
	Body      string     `json:"body"`
	Draft     bool       `json:"draft"`
	Published *time.Time `json:"published_at"`
	Created   time.Time  `json:"created_at"`
	Author    apiUser    `json:"author"`
	Assets    []struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

func (f *Forge) importMeta(ctx context.Context, p principal, repo string, src metaSource) (*metaReport, error) {
	if err := f.needOwner(p); err != nil {
		return nil, err
	}
	dir, err := f.repoDir(repo)
	if err != nil {
		return nil, notFound
	}
	if src.Kind != "github" && src.Kind != "forgejo" {
		return nil, fail("bad_request", "the source kind must be github or forgejo")
	}
	if !repoSlug.MatchString(src.Repo) {
		return nil, fail("bad_request", "the source repository must be owner/name")
	}
	base, err := url.Parse(strings.TrimSuffix(src.API, "/"))
	if err != nil || base.User != nil || (base.Scheme != "https" && !(base.Scheme == "http" && isLoopback(base.Hostname()))) {
		return nil, fail("bad_request", "the API must be an https URL without credentials")
	}
	var existing int
	f.view(func(st *state) { existing = len(st.Issues[repo]) + len(st.Releases[repo]) })
	if existing > 0 {
		return nil, fail("conflict", "import metadata only into a repository with no issues, pull requests or releases yet")
	}
	if src.Limit <= 0 {
		src.Limit = 200
	}
	c := &metaClient{base: base.String(), repo: src.Repo, token: src.Token, kind: src.Kind, hc: &http.Client{Timeout: 2 * time.Minute}}
	rep := &metaReport{Source: src.Kind + ":" + base.Host + "/" + src.Repo, NotCarried: notCarried, DryRun: src.DryRun}
	prefix := src.Kind + ":"

	var items []apiIssue
	for page := 1; len(items) < src.Limit; page++ {
		var batch []apiIssue
		q := "state=all&sort=created&direction=asc"
		if src.Kind == "forgejo" {
			q = "state=all&type=all"
		}
		if err := c.get(ctx, fmt.Sprintf("/repos/%s/issues?%s&per_page=50&limit=50&page=%d", src.Repo, q, page), &batch); err != nil {
			return rep, err
		}
		items = append(items, batch...)
		if len(batch) == 50 && len(items) >= src.Limit {
			rep.TruncatedAt = src.Limit
		}
		if len(batch) < 50 {
			break
		}
	}
	if len(items) > src.Limit {
		rep.TruncatedAt = src.Limit
		items = items[:src.Limit]
	}
	var issues []*Issue
	maxNum := 0
	seenIssues := map[int]bool{}
	for _, it := range items {
		if it.Number <= 0 || seenIssues[it.Number] {
			rep.Skipped = append(rep.Skipped, fmt.Sprintf("invalid or duplicate issue number %d", it.Number))
			continue
		}
		seenIssues[it.Number] = true
		maxNum = max(maxNum, it.Number)
		is := &Issue{Number: it.Number, Title: clip(it.Title, 200), Body: clip(it.Body, 60000), Author: prefix + it.User.Login,
			Open: it.State == "open", Created: it.Created.UTC(), Updated: it.Updated.UTC(), Imported: it.HTMLURL}
		if is.Title == "" {
			is.Title = fmt.Sprintf("#%d", it.Number)
		}
		if it.Comments > 0 {
			var cs []apiComment
			if err := c.get(ctx, fmt.Sprintf("/repos/%s/issues/%d/comments?per_page=100&limit=100", src.Repo, it.Number), &cs); err != nil {
				rep.Skipped = append(rep.Skipped, fmt.Sprintf("comments of #%d: %v", it.Number, err))
			}
			for _, cm := range cs {
				is.Comments = append(is.Comments, Comment{Author: prefix + cm.User.Login, Body: clip(cm.Body, 60000), Created: cm.Created.UTC()})
			}
			rep.Comments += len(cs)
			if len(cs) < it.Comments {
				rep.CommentsNote = "some items have more than 100 comments; only the first 100 were copied"
			}
		}
		if len(it.PullRequest) > 0 && string(it.PullRequest) != "null" {
			var pr apiPull
			if err := c.get(ctx, fmt.Sprintf("/repos/%s/pulls/%d", src.Repo, it.Number), &pr); err != nil {
				rep.Skipped = append(rep.Skipped, fmt.Sprintf("pull request #%d: %v", it.Number, err))
				continue
			}
			pl := &Pull{Base: pr.Base.Ref, HeadRepo: repo, Head: pr.Head.Ref, HeadSHA: pr.Head.SHA}
			if pr.Merged || pr.MergedAt != nil {
				pl.Merged, pl.MergeSHA = true, pr.MergeCommit
				if pr.MergedAt != nil {
					pl.MergedAt = pr.MergedAt.UTC()
				}
				if pr.MergedBy != nil {
					pl.MergedBy = prefix + pr.MergedBy.Login
				}
				is.Open = false
			}
			if id, err := resolve(ctx, dir, pullRef(it.Number)); err == nil {
				rep.PullHeads++
				if pl.HeadSHA == "" {
					pl.HeadSHA = id
				} else if id != pl.HeadSHA {
					rep.Skipped = append(rep.Skipped, fmt.Sprintf("pull request #%d: mirrored head differs", it.Number))
				}
			}
			if _, e := resolve(ctx, dir, pullRef(it.Number)); e != nil {
				rep.Skipped = append(rep.Skipped, fmt.Sprintf("pull request #%d: mirrored head missing", it.Number))
			}
			if src.Kind == "github" {
				var warnings []string
				pl.HistoricalReviews, warnings = c.historicalReviews(ctx, it.Number, 500-rep.HistoricalReviews)
				rep.HistoricalReviews += len(pl.HistoricalReviews)
				rep.Skipped = append(rep.Skipped, warnings...)
			}
			is.Pull = pl
			rep.Pulls++
		} else {
			rep.Issues++
		}
		issues = append(issues, is)
	}

	var rels []apiRelease
	if err := c.get(ctx, fmt.Sprintf("/repos/%s/releases?per_page=100&limit=50", src.Repo), &rels); err != nil {
		return rep, err
	}
	releaseLimit := 100
	if src.Kind == "forgejo" {
		releaseLimit = 50
	}
	if len(rels) >= releaseLimit {
		rep.Skipped = append(rep.Skipped, "release listing reached the page limit; completeness is not verified")
	}
	tmpRoot := filepath.Join(f.root, "tmp")
	if err := os.MkdirAll(tmpRoot, 0700); err != nil {
		return rep, err
	}
	stage, err := os.MkdirTemp(tmpRoot, "metadata-")
	if err != nil {
		return rep, err
	}
	defer os.RemoveAll(stage)
	stagedAssets := filepath.Join(stage, "assets")
	seenTags := map[string]bool{}
	var releases []*Release
	for _, r := range rels {
		if !validBranch(r.Tag) || seenTags[r.Tag] {
			rep.Skipped = append(rep.Skipped, fmt.Sprintf("release %q: unusable tag name", r.Tag))
			continue
		}
		seenTags[r.Tag] = true
		commit, err := resolve(ctx, dir, "refs/tags/"+r.Tag)
		if err != nil {
			rep.Skipped = append(rep.Skipped, fmt.Sprintf("release %s: the tag is not in this repository", r.Tag))
			continue
		}
		rel := &Release{Tag: r.Tag, Title: clip(cmp(r.Name, r.Tag), 200), Notes: clip(r.Body, 60000), Commit: commit, Draft: r.Draft, Author: prefix + r.Author.Login, Created: r.Created.UTC()}
		if r.Published != nil && !r.Draft {
			rel.Published = r.Published.UTC()
		}
		seenAssets := map[string]bool{}
		for _, a := range r.Assets {
			if !assetName.MatchString(a.Name) || a.Size < 0 || a.Size > f.cfg.MaxAsset || seenAssets[a.Name] {
				rep.Skipped = append(rep.Skipped, fmt.Sprintf("release %s file %q: unusable name or too large", r.Tag, a.Name))
				continue
			}
			seenAssets[a.Name] = true
			dst := filepath.Join(stagedAssets, hex.EncodeToString([]byte(r.Tag)), a.Name)
			as, err := f.fetchAsset(ctx, c, dst, a.Name, a.URL, a.Size)
			if err != nil {
				rep.Skipped = append(rep.Skipped, fmt.Sprintf("release %s file %s: %v", r.Tag, a.Name, err))
				continue
			}
			rel.Assets = append(rel.Assets, as)
			rep.Assets++
			rep.AssetBytes += as.Size
		}
		releases = append(releases, rel)
		rep.Releases++
	}
	rep.Ready = len(rep.Skipped) == 0 && rep.TruncatedAt == 0 && rep.CommentsNote == ""
	if src.Strict && !rep.Ready {
		return rep, fail("conflict", "metadata import is incomplete; nothing applied")
	}
	if src.DryRun {
		return rep, nil
	}
	f.writes.Lock()
	defer f.writes.Unlock()
	finalAssets := filepath.Join(f.root, "releases", repo)
	moved := false
	err = f.update(func(st *state) error {
		if len(st.Issues[repo])+len(st.Releases[repo]) > 0 {
			return fail("conflict", "the repository gained issues or releases during the import")
		}
		if rep.Assets > 0 {
			if _, err := os.Lstat(finalAssets); err == nil {
				return fail("conflict", "release files already exist")
			} else if !os.IsNotExist(err) {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(finalAssets), 0700); err != nil {
				return err
			}
			if err := os.Rename(stagedAssets, finalAssets); err != nil {
				return err
			}
			moved = true
		}
		st.Issues[repo] = issues
		st.Releases[repo] = releases
		st.Next[repo] = maxNum
		return nil
	})
	if err != nil {
		if moved {
			if rollbackErr := os.Rename(finalAssets, stagedAssets); rollbackErr != nil {
				return rep, fmt.Errorf("metadata save: %w; asset rollback: %v", err, rollbackErr)
			}
		}
		return rep, err
	}
	f.audit(p, "repo.import-meta", repo, fmt.Sprintf("%s: %d issues, %d pull requests, %d releases", rep.Source, rep.Issues, rep.Pulls, rep.Releases))
	return rep, nil
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func isLoopback(host string) bool { return host == "127.0.0.1" || host == "localhost" || host == "::1" }

// fetchAsset downloads one release file to its place, hashing it on the way.
func (f *Forge) fetchAsset(ctx context.Context, c *metaClient, dst, name, raw string, expected int64) (Asset, error) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname()))) {
		return Asset{}, fmt.Errorf("unusable download address")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Asset{}, err
	}
	req.Header.Set("User-Agent", "ritbox-import")
	req.Header.Set("Accept", "application/octet-stream")
	resp, err := c.hc.Do(req)
	if err != nil {
		return Asset{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return Asset{}, fmt.Errorf("download answered %s", resp.Status)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return Asset{}, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".upload-*")
	if err != nil {
		return Asset{}, err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, f.cfg.MaxAsset+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return Asset{}, err
	}
	if n > f.cfg.MaxAsset {
		return Asset{}, fmt.Errorf("larger than the %d-byte limit", f.cfg.MaxAsset)
	}
	if n != expected {
		return Asset{}, fmt.Errorf("expected %d bytes, received %d", expected, n)
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return Asset{}, err
	}
	return Asset{Name: name, Size: n, SHA256: hex.EncodeToString(h.Sum(nil)), By: "import", Uploaded: f.now().UTC()}, nil
}

type metaClient struct {
	base, repo, token, kind string
	hc                      *http.Client
}

func (c *metaClient) get(ctx context.Context, p string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+p, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "ritbox-import")
	req.Header.Set("Accept", "application/json")
	if c.kind == "github" {
		req.Header.Set("Accept", "application/vnd.github+json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "token "+c.token)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("%s answered %s: %s", strings.SplitN(p, "?", 2)[0], resp.Status, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(v)
}

// historicalReviews reads bounded GitHub review pages without transferring authority.
func (c *metaClient) historicalReviews(ctx context.Context, num, budget int) ([]HistoricalReview, []string) {
	var reviews []HistoricalReview
	var warnings []string
	seen := map[int64]bool{}
	warn := func(why string) { warnings = append(warnings, fmt.Sprintf("reviews of #%d: %s", num, why)) }
	if budget <= 0 {
		warn("repository review budget reached")
		return reviews, warnings
	}
	for page := 1; page <= 5; page++ {
		var batch []apiReview
		if err := c.get(ctx, fmt.Sprintf("/repos/%s/pulls/%d/reviews?per_page=100&page=%d", c.repo, num, page), &batch); err != nil {
			warn(err.Error())
			break
		}
		if len(batch) > 100 {
			warn("oversized review page")
			break
		}
		for _, r := range batch {
			state := strings.ToUpper(r.State)
			switch state {
			case "PENDING": // Unsubmitted source drafts are not review history.
				continue
			case "APPROVED", "CHANGES_REQUESTED", "COMMENTED", "DISMISSED":
			default:
				warn("unsupported review state")
				continue
			}
			if r.ID <= 0 || seen[r.ID] || r.Submitted.IsZero() || !fullCommit.MatchString(r.Commit) {
				warn("invalid, duplicate, or unpinned source review")
				continue
			}
			if len(reviews) >= budget {
				warn("repository review budget reached")
				return reviews, warnings
			}
			seen[r.ID] = true
			reviews = append(reviews, HistoricalReview{ID: r.ID, Author: "github:" + clip(cmp(r.User.Login, "deleted"), 80), State: state, Body: clip(r.Body, 2048), Commit: r.Commit, Created: r.Submitted.UTC()})
		}
		if len(batch) < 100 {
			break
		}
		if page == 5 {
			warn("source review pagination limit reached")
		}
	}
	return reviews, warnings
}
