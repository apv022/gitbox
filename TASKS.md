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

- Done: clone and fetch over Sol streams. Server: `transport.go` accepts `/git/upload-pack/<name>`
  from the owner's own devices only (`Sol-Self`), runs `git upload-pack --strict .` with hooks
  off and the user/system Git config ignored. Client: the binary run as `git-remote-sol`
  (`helper.go`) implements the remote-helper `connect` capability for
  `sol://<person>[/<device>]/<repo>` and only copies bytes.
- Tests (`transport_test.go`): two synthetic devices of one person on memsol served over real
  HTTP, real system Git and the real helper process. Clone, ls-remote, fetch with a new commit
  and tag, history kept, `fsck --strict` clean. Denied: a paired contact (`owner only`, refs
  unchanged), an unpaired person, a missing repo, no token. Path checks: traversal, `.git`
  suffix, nested names, symlinked or non-directory repos, unknown services. The production
  upgrade path (403 for a contact, 400 without the upgrade, 101 and a ref advertisement for the
  owner). A fetch cut after 32 KiB of a 512 KiB pack leaves `origin/main` and both repos intact
  and fsck-clean, and the retry succeeds.
- Results: `make check` passes (gofmt, go vet, `go test -race`: 7 tests); `go test -race
  -count=3` passes all 7 three times. No browser or phone tests apply. No CI is configured.
- Not tested: two real Sol daemons (needs the Sol item below).
- Next: push (`receive-pack`) as its own tested commit: owner devices only, agents read-only,
  fsck on receive, no non-fast-forward or delete, interrupted push leaves refs unchanged.

### What Sol must provide (contract)

1. A credential for a desktop command-line program to dial as the person. `git-remote-sol` runs
   under the user's git, not under the daemon, so it has no `SOL_APP_TOKEN`; external-app
   registration is Android-only (package and certificate binding). Either of these is enough:
   `sol dial --person P [--device D] --app git --path /git/upload-pack/NAME` that joins
   stdin/stdout to the stream (the helper then execs it), or a desktop form of `sol app connect`
   that issues a token with the `dial` scope. Repro on a real node: install ritbox, `ln -s
   ritbox git-remote-sol` on `PATH`, `git clone sol://<my person>/<home device>/demo` → fails
   with `git-remote-sol: sol: SOL_API is not set`.
2. Keep stream semantics as in v0.2.0-beta.6: no half-close; a stream ends when either side
   closes it. The helper never closes its side first.
3. Nothing new to pin: ritbox stays on `github.com/apv022/sol v0.2.0-beta.6`.

### Later

Per-repository reader and writer access for contacts (an access list with owner-only actions
and dry-run), read-only branch/history/diff views, backup and restore rehearsal on another
machine, mirror import with ref, tag and object comparison.

## Housekeeping

The default branch is still `feature/repositories`; rename it to `main` (APV's call: a repo
setting).
