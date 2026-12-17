# TASKS.md

Open work for this repo. Canonical with AGENTS.md: read both first. Work on the default branch,
keep this list current in the same commit as the work, and delete a task when it is done.
Report on finishing: final SHA, checks run with counts, remaining risks, manual phone steps,
and anything Sol (Codex) must pin or provide.

## Ritbox forge: where it stands (2026-12-15)

APV assigned this pass outside Codex. Commits on `feature/repositories`: 99b901b (forge, HTTPS
Git, roles, contributions, releases, import, backup and the acceptance tests), d235996 (page
landmarks and release default after the browser check), and the commit that adds this report
(state format guard, README operations guide). README.md describes the design and the
operations steps; this file keeps status and open work.

### Done and tested

- **Git paths.** Sol streams as before (`transport.go`, `helper.go`), now with forge roles: a
  Sol contact linked to a Ritbox account gets that account's role, unlinked contacts read
  public repositories only, agents never push. Smart HTTP for ordinary Git clients
  (`githttp.go`) with Basic user:token or a session. Pushes go through a pre-receive policy
  hook plus `receive.fsckObjects`, `denyNonFastForwards`, `denyDeletes`.
- **Forge.** Private by default; visibility apart from owner/admin, writer, reader; invites,
  scoped and expiring tokens, sessions with CSRF, account disable, Sol person links, activity
  log. Browse, search, archives and Git use one permission check, and private and missing
  repositories look the same. Bounded Git calls only (no shell, no free paths).
- **Contribution loop.** Issues, comments, pull requests (same repository and forks), reviews
  (author cannot approve their own), merge commit or fast-forward with a CAS ref update,
  protected branches, immutable tags, releases with files and an ML-DSA-87 signed manifest.
- **Operations.** Mirror import and sync, GitHub/Forgejo metadata import (issues, comments,
  pull requests, releases with files), backup, restore into an empty folder, verify; a newer
  state format is refused so a rollback cannot rewrite it. 29 Sol actions, all writes with dry
  runs, agent rules from the manifest approvals.
- **Tests** (`make check`: gofmt, vet, `go test -race`, 17 tests; also `-race -count=3`).
  `TestAcceptance` with real Git over HTTP: private repository hidden from anonymous and
  outsiders → reader and writer invited → reader clones, reader push refused → writer pushes a
  topic branch, main/force/delete refused → pull request in the web UI, author self-approval
  and unapproved merge refused, owner reviews and merges → release drafted, file added,
  published, manifest signature verified, later upload and tag move refused → a push cut
  mid-pack changes no ref → member removal and token revocation take effect for Git and web →
  backup, restore on a second data folder, clone again: refs, history, release, signing key,
  pull request and permissions match. Also `TestPublicRepository` (anonymous HTTPS clone,
  browse, archive, search hides private names, anonymous push refused, Sol headers ignored),
  `TestForkPullRequest`, `TestMirrorAndMetadataImport` (GitHub-shaped API fixture),
  `TestSolAccessUsesForgeRoles`, `TestDryRuns`, `TestNewerStateRefused`, and the earlier
  transport tests.
- **Browser check** (headless Chromium + axe-core, script kept outside the repo): light and
  dark, 1280 and 390 px, 43 page loads including sign-in, new issue, comment, pull request and
  draft release; no serious or critical findings; first Tab reaches the skip link.
- **Real Sol (beta.9 built from the published module, three disposable daemons on one host:
  owner's home and laptop, one contact).** `sol app install` of this build as `git` 0.2.0;
  `sol do git.create` (dry run and real), `git.list`, `git.repo.get` through the daemon; the
  daemon's app UI serves the pages to the owner. From the laptop over Solnet (`sol service add
  git-http`, SOCKS proxy): clone, push and clone again with a Ritbox token; anonymous
  `ls-remote` of the private repository refused; the contact's `sol tunnel open` to the
  unshared service refused.
- **Mirror and restore rehearsal** (disposable folders): `import` of github.com/apv022/ritbox
  plus `import-meta` (it has no issues, pull requests or releases) → backup → restore on a
  second folder → `verify` clean → HTTPS mirror clone of the restored copy matches GitHub
  (refs, 11 commits, fsck clean); the private repository stays 401 and its invitation carried
  over. The GitHub source was only read.

### What still depends on Sol

1. **`sol://` remotes from a desktop shell.** Unchanged in beta.9: no `sol dial` and no desktop
   token with the `dial` scope (`sol app connect` registers Android apps only). On a real laptop
   node `git clone sol://<person>/home/demo` stops with `git-remote-sol: sol: SOL_API is not
   set`. Either `sol dial --person P [--device D] --app git --path /git/upload-pack/NAME` joining
   stdin/stdout to the stream, or a desktop form of `sol app connect` issuing a `dial` token,
   is enough; the helper is ready. Meanwhile owner devices use HTTPS over Solnet (README).
2. Keep stream semantics as in beta.6 (no half-close). Ritbox still builds against
   `github.com/apv022/sol v0.2.0-beta.6`; beta.9 runs it unchanged (tested above). Moving the
   pin to beta.9 is a separate small step.

### Next steps

- CI: commit statuses that an outside runner posts with a repository-limited token, shown on
  pull requests and optionally required before merge. Nothing runs builds on the forge host.
- Forgejo metadata import against a live Forgejo (the cloud test host cannot reach Codeberg;
  the Forgejo code path is the GitHub one with Forgejo field names) and a repository with real
  issues and releases.
- Git LFS (not supported: pointers stay in Git), SSH, labels and line comments.
- Rendered Markdown for READMEs and issues (shown as plain text now, which is safe).
- Before going live (APV's call, separately): staging hostname, TLS, then a reversible move of
  one small repository; keep Forgejo and GitHub until restores and write controls hold there.

## Sol-hosted distribution

- [ ] Publish a trusted signed Sol channel after publisher approval and
  verify install/update and launcher pin on a disposable host and phone.
  The local `make sol-bundle` target creates Linux/macOS host artifacts
  with stable app ID `git` and the Seal of Jupiter. No Android APK,
  GitHub account in the Sol install flow, or changes to Gitbox data format.
  Local `make check` passed; the extracted Linux amd64 package passed 10
  Chromium checks at desktop and phone sizes. This is not a signed-channel
  install, a live Sol host registration or a physical Android test.
- [ ] Show the System Git runtime requirement before Sol authorizes install,
  once the Sol package compatibility contract can describe host tools.

## Housekeeping

The default branch is still `feature/repositories`; rename it to `main` (APV's call: a repo
setting).

## Website

`site/` is the project website (muhssg; screenshots in `site/assets/screens/`, also used by
README.md). `.github/workflows/pages.yml` builds it on pushes that touch `site/` and deploys
it to https://apv022.github.io/ritbox/. Open: the owner turns on Settings > Pages > Source:
GitHub Actions (a repo setting), then re-runs the Pages workflow. If the default branch is
renamed to `main`, change the branch in `pages.yml` and the `branch` param in
`site/muhssg.yaml`. Retake the screenshots when the pages change.

- [ ] Carry the Gitbox app’s Seal of Jupiter and wordmark over to the project site when the Pages deployment is approved. Refresh site screenshots then.
