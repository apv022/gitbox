# TASKS.md

Open work for this repo. Canonical with AGENTS.md: read both first. Work on the default branch,
keep this list current in the same commit as the work, and delete a task when it is done.
Report on finishing: final SHA, checks run with counts, remaining risks, manual phone steps,
and anything Sol (Codex) must pin or provide.

## Ritbox to Forgejo parity

Authenticated Git transport between Sol nodes (clone, fetch, push), access control, branch and
diff UI, mirror import, backup and restore rehearsal, then a reversible cutover. Keep Forgejo
running until every gate passes. Mirror import and cutover stay gated on verified transport,
authorization and a successful restore.

### Transport: where it stands (2026-12-13)

- Done: clone, fetch and push over Sol streams. Server: `transport.go` accepts
  `/git/upload-pack/<name>` and `/git/receive-pack/<name>` from the owner's own devices only
  (`Sol-Self`); the owner's agents may fetch but not push. It runs `git upload-pack --strict .`
  or `git receive-pack .` with hooks off and the user/system Git config ignored; pushes run with
  `receive.fsckObjects`, `receive.denyNonFastForwards` and `receive.denyDeletes`. A dropped
  stream no longer kills Git with SIGPIPE (that left a push quarantine behind). Client: the
  binary run as `git-remote-sol` (`helper.go`) implements the remote-helper `connect`
  capability for `sol://<person>[/<device>]/<repo>` and only copies bytes.
- Tests (`transport_test.go`): two synthetic devices of one person on memsol served over real
  HTTP, real system Git and the real helper process.
  - Clone, ls-remote, fetch with a new commit and tag, history kept, `fsck --strict` clean.
  - Push: fast-forward lands and the `git.branches` action shows it; `push --dry-run` changes
    nothing; a new branch lands; force push and branch delete are refused with refs unchanged.
  - Denied: a paired contact (`owner only`), an unpaired person, a missing repo, no token, and
    an agent pushing (`agents may not push`, its fetch still works); refs unchanged each time.
  - Path checks: traversal, `.git` suffix, nested names, symlinked or non-directory repos,
    unknown services; the production upgrade path (403 contact, 400 without the upgrade, 101
    and a ref advertisement for the owner).
  - Interrupted: a fetch cut after 32 KiB of a 512 KiB pack, and a push cut after 32 KiB, each
    leave refs and both repos intact and fsck-clean (no quarantine left, partial commit absent);
    each retry succeeds.
- Results: `make check` passes (gofmt, go vet, `go test -race`: 10 tests); `go test -race
  -count=3` passes all 10 three times. Mutation checks: dropping the owner check, the agent
  push check or the non-fast-forward rule each makes the tests fail. No browser or phone tests
  apply. No CI is configured.
- Not tested: two real Sol daemons (needs the Sol item below).
- Next: once Sol provides item 1, a two-daemon smoke test (clone, fetch, push, contact denied);
  meanwhile a contained repo-local step: read-only branch/history views or a backup and restore
  rehearsal script on disposable repos.

### What Sol must provide (contract)

1. A credential for a desktop command-line program to dial as the person. `git-remote-sol` runs
   under the user's git, not under the daemon, so it has no `SOL_APP_TOKEN`; external-app
   registration is Android-only (package and certificate binding). Either of these is enough:
   `sol dial --person P [--device D] --app git --path /git/upload-pack/NAME` that joins
   stdin/stdout to the stream (the helper then execs it), or a desktop form of `sol app connect`
   that issues a token with the `dial` scope. Repro on a real node: install ritbox, `ln -s
   ritbox git-remote-sol` on `PATH`, `git clone sol://<my person>/<home device>/demo` → fails
   with `git-remote-sol: sol: SOL_API is not set`. The same token would carry pushes.
2. Keep stream semantics as in v0.2.0-beta.6: no half-close; a stream ends when either side
   closes it. The helper never closes its side first.
3. Nothing new to pin: ritbox stays on `github.com/apv022/sol v0.2.0-beta.6`.

### Self-hosted web forge (in progress, 2026-12-15)

Built in this pass (owner assigned it outside Codex): a public HTTPS listener (`cfg.HTTPAddr`)
next to the Sol app UI, smart-HTTP clone/fetch/push through system Git, private-by-default
repositories, owner/admin/writer/reader roles kept apart from visibility, invitations,
revocable scoped tokens, sessions with CSRF, activity log, issues, pull requests (same repo and
forks) with review and merge (merge-tree, CAS ref update), protected branches enforced by a
pre-receive hook, immutable tags, releases with files and an ML-DSA-87 signed manifest kept
apart from Git, mirror import/sync, GitHub/Forgejo metadata import, backup/restore/verify, and
29 Sol actions with dry runs. `forge_test.go` runs the end-to-end acceptance with real Git over
HTTP. Browser check (headless Chromium + axe-core, light and dark, desktop and phone width,
43 page loads incl. sign-in, new issue, comment, pull request, draft release): no serious or
critical findings after fixing landmarks, duplicate search labels and the release target
default; first Tab reaches the skip link. Still to do in this pass: two real Sol daemons, a real
mirror and restore rehearsal, README/operations docs, final report here.

### Later

Per-repository reader and writer access for contacts (an access list with owner-only actions
and dry-run), read-only branch/history/diff views, backup and restore rehearsal on another
machine, mirror import with ref, tag and object comparison.

## Housekeeping

The default branch is still `feature/repositories`; rename it to `main` (APV's call: a repo
setting).
