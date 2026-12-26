# TASKS.md

Open work for this repo. Canonical with AGENTS.md: read both first. Work on the default branch,
keep this list current in the same commit as the work, and delete a task when it is done.
Report on finishing: final SHA, checks run with counts, remaining risks, manual phone steps,
and anything Sol (Codex) must pin or provide.

## Managed updates
- Rehearse the reviewed direct migration with tools/rehearse.sh. Verify
  the owner-signed record with build/check-offer before distribution.

- [0.4.0 handoff](UPDATES.md) targets the exact ea56ac7 build, preserving
  git, ritbox, paired UI and the standard Sol-hosted channel declaration.
  Push CI remains unsigned. First GitBox Sol release requires explicit
  owner dispatch, protected signing and a disposable adoption and rollback
  of the exact public record before publication. See UPDATES.md.
- Sol 0.3.39 b43c3b9 passed TestDirectAdoption on the original 0.3.0 and
  exact 0.4.0 tar with a disposable local publisher. A separate overlay
  checked both bulk commands after adoption, preserved the private commit
  through rollback and observed the rejected sequence hold. The same test
  checked a valid scoped token, revoked and anonymous denials, and the
  unchanged state.json digest before and after each transition. Sol Gateway
  passed on isolated Home, Edge and visitor networks using its released CLI.
- [ ] Official GitBox publisher must authorize, sign and distribute the
  reviewed bundle with the adoption note. Repeat on a disposable official
  channel client, then review paired access before any production migration.

## Independent review of d429f53

- Restricted read-only and out-of-scope credentials across review verdicts,
  contribution writes, account edits and invite acceptance. Anonymous archive
  failures no longer write to the activity log.
- Pinned fork submissions and staged fork creation to avoid parallel cleanup
  conflicts. Restricted release targets and ref advertisement. Added checks
  for literal file history and truncated inventories.
- Verification and restore stream-check the complete archive, including
  state, Git, LFS, duplicate entries, inventory paths and gzip completion.
  Older format-1 archives have a smaller hash inventory. Restore trusted
  backups only, with independent provenance and disk quotas.
- Repeat with `go test -race -run '^TestReview' .` and `make check`.
  Security and workflow checks use synthetic local fixtures. No sustained
  internet traffic or physical phone tested. Existing external CI worker
  and Sol publisher rollout gates still apply.

## GitBox workspace and read-only origin

- New workspace, per-device appearance, file search, blame and history controls.
  GitBox uses UI Kit 1.2 roles with embedded CSS, native controls and no scripts.
- [Worker setup](HOMELAB.md) covers private service discovery, grant piping
  and ordinary Git. Two disposable peers and a rootless worker verified
  push, clone, pull and rejection after revocation. No live credentials.
- Local HTTPS proxy and Git clients exercised the [read-only listener](DEPLOY.md).
  App ID, repository paths and storage format remain unchanged.
- [ ] Review trusted signed publisher and artifact before distribution.
- [ ] Check the approved deployment separately before any public route. No live exposure authorized.

## GitBox 0.4.0 source candidate · origin and optional GitHub publication

- [HOMELAB.md](HOMELAB.md) covers the live data check, Solnet, runner grant,
  credential helper and branch checks. Keep Sol stream agent writes refused.
- Project settings now use the owner-only GitHub view. Connect, confirm a
  branch and destination, then push separately. Disconnect forgets the
  in-memory connection. Reconnect after restart.
- Accepted candidate f1a43e2 on dc54e40 keeps the compact Clone toolbar and drawer.
  The owner selects a branch and displayed tip. GitHub publication requires
  confirmation and rejects a moved tip. Chromium checked 1280, 390 and 320 px
  using only local fixtures, including the push receipt and disconnect.
- An upgrade from 09b6f11 with disposable Sol 692932d devices confirmed paired
  settings GET/POST, ordinary Git via Solnet SOCKS, revocation and matching
  master tips. The 09b6f11 binary still accepts regular credentials, refuses
  Git-only runner grants and preserves them for re-upgrade. GitHub was mocked.
- The 0.4.0 Linux amd64 candidate retains app ID `git`, state format 1
  and declares `paired_ui: true`. On two disposable Sol devices the
  reproducible 0.3.0 release (e8eb5cf, matching the published SHA-256)
  upgraded in place. The original commit, token and listener survived.
  A synthetic runner pushed master over private Solnet and was denied
  after revocation. Rollback to 0.3.0 rejected runner grants and preserved
  them for re-upgrade. No production devices were changed.
- [ ] Check a physical paired phone and the actual Homelab data mount.
- [ ] Verify reachability and the scoped helper inside the deployed Raygent
  Workbox without broadening its network access.
- [ ] With owner approval, test real GitHub permissions and revocation on a
  designated test repository. Keep credentials out of checkouts and action
  inputs. All GitHub publication checks so far used a localhost fixture.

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
- **Git LFS.** Basic HTTPS batch/read/write, scoped transfer tickets, digest-verified immutable storage, and real Git LFS private/public and restored transfer tests. Public fallback
  verifies a canonical pointer in a current published ref at batch and transfer time. No new runtime dependency.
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

- CI: see the GitHub replacement section for remaining runner work.
- Forgejo metadata import against a live Forgejo (the cloud test host cannot reach Codeberg;
  the Forgejo code path is the GitHub one with Forgejo field names) and a repository with real
  issues and releases.
- Extend Git LFS beyond bounded Basic HTTPS storage: support reviewed LFS import, quotas/retention policy, and file locking if needed. SSH and issue labels remain open. Native line comments bind to an exact diff; bounded replies stay with the original anchor when the head moves. Historic line-comment import and resolving/reopening threads remain open.
- Expand the safe Markdown subset only if needed; README Markdown and issue text now render headings, paragraphs, lists, and fenced code without raw HTML or external loads.
- Before going live (APV's call, separately): staging hostname, TLS, then a reversible move of
  one small repository; keep Forgejo and GitHub until restores and write controls hold there.

## Sol-hosted distribution

- Published Linux amd64 0.3.0 keeps app ID git. Tested on disposable Sol 0.3.15 with a fresh install, upgrade from Ritbox 0.2.0 (cbe6aad), authenticated Git, anonymous denial, scoped tokens, listener config, branding and rollback. The bundle workflow builds and attests only. The piped installer pins the bundle digest, source commit and workflow, with tests for missing tools, missing assets and corrupt downloads. Verify exact source and download before reporting publication. Sol channel signing remains separate.
- [ ] Before publication recheck hosted provenance and the 0.4.0 digest,
  then obtain publisher approval. The current installer and staging
  workflow are pinned to v0.3.0. They cannot deliver 0.4.0. Prepare
  a separately reviewed versioned installer and draft if distributing
  via GitHub. Never retarget the old tag or installer.
- The version-specific staging workflow checks the pinned hosted run, installer, attestation and empty draft before adding assets. It cannot release via a workflow input. Publication is a separate verified step.

- [ ] Publish a trusted signed Sol channel after publisher approval and
  verify install/update and launcher pin on a disposable host and phone.
  Sol recognizes old Gitbox manifests by digest. Declare `paired_ui: true`
  and `ui: "/"` in new bundles. Keep checking `sol.CallerOf` on private UI
  requests. An archive attestation alone does not create an update offer.
  Sign the platform digest, app ID, version and increasing sequence with
  the followed channel key. Use the signed first line
  `Sol-No-Data-Change-From: <installed version>` only after proving bundle-only
  rollback. Omit it for migrations until a tested backup and restore path exists.
  On disposable devices, open a private commit, deny an unrelated caller
  and a device without update approval, update from an approved client,
  force a failed health check and verify the same commit after rollback.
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

## GitHub replacement: CI, public links, and migration

- Owner-attested commit status actions and PR rendering are the first slice; reports are metadata only and do not run builds or gate merges.
- The owner may opt into `git.ci.require` with `require_compile` to prevent a version-1 integrity job from clearing the compile gate. The synthetic rehearsal uses the Sol action handler for detachment, policy, enqueue and visibility. No live daemon or public runner endpoint.
- Protected PRs show the current head’s required runner status separately from owner reports. Logs stay owner-only. Superseded or revoked runner successes cannot display as passing.
- [ ] Extend commit checks on the exact repository and commit: pending/running/success/failure/canceled, bounded visible summaries and timestamps, idempotent transitions, stale/replayed result refusal. Start with a repository- and check-scoped credential for an external runner; ordinary repository writers and public readers must not gain the runner's authority. Show checks on the current PR head and require the selected trusted check on protected branches. Test rerun, changed head, canceled run, concurrency, and missing required check. [GitHub status checks](https://docs.github.com/en/pull-requests/reference/status-checks) and [protected branches](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-protected-branches/about-protected-branches).
- Local first workflow slice: repository-bound runner credential and fixed-commit durable queue; owner actions enqueue/status/cancel. Local owner enroll/revoke and version-1 static integrity recipe are checked against exact commit and workflow digests. Runner handler tested separately and not mounted. Opt-in protected merge gate uses the latest active runner’s exact-head result with no direct-push bypass; no production execution.
- Tested the restored synthetic GitHub mirror through authenticated push, web PR, private claim, version-2 rootless Docker compilation, failed merge, corrected build, protected fast-forward and exact raw bytes. See README for the opt-in command. Version 2 covers a single file.
- Version 3 adds a synthetic three-file standard-library Go project and one named test. The owner can require tests to block compile-only downgrades. The opt-in rehearsal verifies cancellation with late-result rejection, timeout, assertion failure, clean containers, a successful retry on a corrected commit and a pinned raw download. See README for both recipes. The controller remains test-only. Live transport, aggregate cgroup quotas, worker/daemon failure recovery and arbitrary projects remain open.
- [ ] Add the workflow subset in slices: push/pull request/manual trigger, explicit workflow version, queued job/DAG, checkout pinned commit, cancel/retry, then bounded logs/artifacts, concurrency and reusable steps. Never execute a build inside the forge process or on the selected Anchor under its account. Use operator-enrolled disposable rootless runners, no default network or host mounts, no secrets on forks/untrusted changes, narrow expiring job credentials and storage/CPU/time/output quotas. Test runner death, unauthorized claim, duplicate delivery, cancel, fork token permissions and stray output redaction. Record unsupported syntax rather than silently approximating it. [GitHub workflows](https://docs.github.com/en/actions/concepts/workflows-and-actions/workflows) and [secure use](https://docs.github.com/en/actions/reference/security/secure-use).
- Synthetic GitHub migration rehearsal now exercises strict metadata dry-run, staged transfer rollback, exact refs, signed release restore and private mirror policy. GitHub review history is preserved as provenance only, never as local approval; Forgejo verdict import and inline reviews remain open.
- [ ] Keep issues, pulls, reviews, roles, protected branches and signed releases as existing migration parity gates. Add a dry-run GitHub import inventory and compare all refs/tags and reachable objects, numbered issues/PRs/reviews, releases and asset hashes, and clone/push permissions after restore. Inventory workflows, webhooks, secrets, URL consumers, branch rules, LFS and SSH separately; credentials are reconfigured, never exported. Test one synthetic mirror and rollback before proposing a live cutover. [GitHub mirror procedure](https://docs.github.com/en/repositories/creating-and-managing-repositories/duplicating-a-repository).
- [ ] Public read-only hosting is opt-in: disposable reverse-proxy test for git.apv.cool HTTPS, and a separate allowlisted public read-only Tor listener. No admin/CI or private repositories on these surfaces by default. Code now has an opt-in-by-repository public raw GET/HEAD route with full reachable commit IDs, exact regular-file paths, complete bounded bytes, digest, no session and no-store; keep the public-hosting and domain test separate. Inventory GitHub/raw URLs before rewriting; prefer a pinned release digest or signed verified installer over blindly trusting a mutable raw branch file. No DNS, Tor, publication or real repository cutover in this task.

### Compatibility gaps to rank before onboarding other repositories

- **Source:** clone/fetch/push, branch/tag protection, browse/diff/history and source archives exist; test Git object/ref/LFS migration, SSH, file-specific Raw and links, code search, webhooks, credential revocation and reachability under restore. No search index or package registry dependency by default.
- **Collaboration:** issues, issues within pulls, comments and commit-bound reviews exist; map issue labels/milestones, code owners, inline review comments, review dismissal, required checks, forking/org/team policies and notifications. Keep advanced board/wiki/discussion UIs optional.
- **Automation:** existing Gitbox releases pin commits and sign manifests, but no general workflow interpreter, deployed runner, webhook trigger execution, secret store, reusable actions, matrices, environments or automated publisher are shipped by the status slice. Do not claim drop-in Actions compatibility until a pinned minimal workflow runs on a disposable worker and preserves all denial paths.
- **Cutover:** audit Pages, packages, webhooks, raw/clone URLs and external automation consumers per repository. Treat packages, release binaries and Page deployments as separate artifact surfaces with their own recovery and credentials, not implicit by enabling public Git. Issues/review timestamps, forks, signed commits, runner logs, secrets/settings, and project metadata may require distinct handling; surface losses before migration.

## Narrow hosted layout

- Separate owner links without relying on flex gap support and scroll the
  Administration tables within the page. Test owner navigation at 320 px,
  enlarged text and landscape. Sol Mobile owns native system bar clearance.

## Project workspace

- Desktop and mobile share the same permission-aware navigation. The private
  Sol and web listener entry points use server templates and local icons.
  Test project settings, tokens, file navigation and diffs at 320 px and
  on a paired handset before rollout. Keep direct HTTP credential-free
  for GitHub, and verify the host data mount before naming a machine.

- The repository toolbar keeps Clone and archive actions beside the branch.
  Verify the native menu and details fallback on older WebViews. Check Close,
  Escape, outside tap, the branch picker and expanded commit ID on a phone.
- The interrupted push test waits for server cleanup under the existing
  write barrier before checking quarantine, refs and retry. An early
  check could race the server after client disconnect.
