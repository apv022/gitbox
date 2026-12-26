# Gitbox

<img src="ui/mark.svg" width="40" height="40" alt="Seal of Jupiter">

The app mark is based on the [Seal of Jupiter in Agrippa’s 1533 edition](https://commons.wikimedia.org/wiki/File:Agrippa-JupiterSeal.png).

A Git forge for a Sol node: repositories, a web browser for them, issues, pull requests with
review and merge, protected branches and signed release downloads. System Git keeps charge of
refs, objects, packs, clone, fetch and push; Gitbox picks the repository, checks who is asking
and applies the policy. Go standard library and the public Sol SDK only: no database, no
JavaScript, no separate web server.

There are two ways in, and they share one set of repositories and permissions:

- **Sol (private).** Installed as the Sol app `git`, Gitbox serves its web pages in the Sol app
  UI and answers the `git.*` actions. The owner's devices are the owner.
- **HTTPS (optional).** `http_addr` turns on a listener for ordinary browsers and Git clients,
  for a reverse proxy on your own domain or for your Solnet. Sol headers mean nothing there;
  people sign in with a user name and token.

The app ID stays `git`, so an upgrade keeps the actions and the stored repositories.

## Git LFS over HTTPS

Set the forge's public URL to its HTTPS origin and use a current Git LFS client.
After `git lfs install`, track large files and push or pull normally using the same
repo-scoped username/token as Git. Private files need read access, and uploads need
write access. Readers without a repository grant can fetch only objects with a canonical
LFS pointer in the current tree of a published branch or tag (the default branch if no
ref is supplied). The gate runs again at transfer time; a staged upload alone grants no access.

Basic transfers verify the object byte count and SHA-256 before storing immutable bytes.
Limits: 32 MiB per object, 512 MiB and 4,096 objects per repository, 100 objects per
batch. Backup and restore include stored objects. Anonymous historical objects outside a current published ref, LFS file locking, automatic
garbage collection, and GitHub LFS import are not supported yet.
This endpoint is separate from Sol's custom Git transport and the public raw-file route.

## CI protocol rehearsal

A local owner can use `ritbox admin -data DIR ci-enroll -name REPO` to issue a
repository-scoped one-hour runner token, and `ci-revoke` to cancel active leases
and revoke it. The enrollment output is secret. A queued commit must contain
`.gitbox/workflow.json` as a regular file, with version 1 supporting one to eight
`verify-sha256` steps. Each step has a canonical relative `path` and a
lowercase hex `sha256`. Shell commands, arbitrary step kinds, network and
secret declarations are not part of this format. A result must match both the
full commit and workflow digest of the claimed job.

Version 1 is an integrity fixture only. The private runner
HTTP handler is not mounted in the forge and no repository code runs on the
forge host. An owner can opt into protected pull-request checks with the
`git.ci.require` action. While enabled, protected branches refuse direct pushes
and the reviewed head must have a successful latest run for its exact commit
from the still-enrolled runner. Manual check metadata cannot satisfy the rule.
The owner can pass `"require_compile": true` alongside `"enabled": true`
to `git.ci.require` to block a downgrade to a version 1 hash-only recipe.
To require the version 3 test instead, pass `"require_tests": true` with
`"enabled": true`. A successful version 2 compile alone cannot clear that
gate. Both flags default to false and keep their previous values when omitted.
The policy trusts the enrolled worker to report results.
Do not enable this on a live repo before an isolated runner and private
transport are available; otherwise protected merges stay blocked.

### Disposable compiler rehearsal

Version 2 accepts exactly one `go-compile` step with `path` set to `package.go`
and `sha256` set to the digest of that regular file (1–65,536 bytes). The
worker compiles an import-free Go file to an object and discards it. There is
no linking, execution of the object, module resolution or repository shell.
The repository cannot select the compiler image or arguments.

On a disposable Linux worker with a trusted static Go compiler and rootless
Docker using its default seccomp profile, run this synthetic test only.

```sh
set -eu
image=$(tar -C "$(go env GOTOOLDIR)" -cf - compile | docker import -)
test -n "$image"
GITBOX_TEST_COMPILER="$image" go test -race -count=1 -v -run '^TestMirrorAndMetadataImport$/^IsolatedBuild$' .
```

The test restores a mirror, detaches the copy, opens a PR and uses the private
handler in memory. A read-only bare clone supplies the pinned source over
stdin to a separate `gitbox-compile` process. It starts a non-root container
with no host mounts, no external network, a read-only root and a 16 MiB
scratch filesystem. Only the exit status returns. A syntax error must block
merge and a reviewed fix must merge and match the pinned raw download.

The adapter limits CPU time, data segment, process count and file size.
Its 30-second timeout bounds the Docker client only. Use the rehearsal on
synthetic input only until a worker supervisor enforces aggregate cgroup
limits, cancellation and cleanup on worker death. There is no live runner
service. Ordinary tests omit this rehearsal unless the image ID is set.

### Disposable multi-file test rehearsal

Use only the synthetic fixture on a disposable Linux worker with rootless
Docker, built-in seccomp, GNU tar and a trusted native Go toolchain.

```sh
set -eu
image=$(sh cmd/gitbox-test-worker/image.sh)
test -n "$image"
GITBOX_TEST_PROJECT="$image" go test -race -count=1 -v -run '^TestMirrorAndMetadataImport$/^IsolatedProject$' .
```

Version 3 takes one `go-test` step with `path` set to `.`. Its lowercase
`sha256` covers a compact JSON array of standard padded base64 strings
for `package.go`, `helper.go`, and `package_test.go`, in that order, with no
trailing newline. Each file must be regular and nonempty. The complete
encoded payload is limited to 64 KiB. Enqueue and the read-only clone
validate the same files at the claimed commit. Only that payload and its
digest enter the worker, which checks the digest again.

The scratch image contains the trusted worker, Go compiler, linker and
standard library archives for testing, regexp, strings and their dependencies.
The worker builds a single package named demo and links a fixed harness for
`TestAnswer`. It does not discover other tests or process module files.
The controller runs only in the opt-in test. It verifies that cancellation,
timeout and a failed assertion each block merge, then checks the reviewed
fix and the pinned raw file.

Each job runs as UID 65534 without external networking, host mounts or Linux
capabilities. The root is read-only. A 16 MiB non-executable tmpfs holds
source and archives. A separate 8 MiB tmpfs allows execution of the linked
test binary. The worker discards child output, signals test start and exits
after eight seconds at most under normal scheduling. The cancellation test
records the owner action and signals the running container. Each run checks
container removal and starts without the previous workspace marker.

This rehearsal uses process limits. Aggregate cgroup limits, recovery from
daemon failure, live cancellation delivery and a private runner service are
still needed before considering untrusted input or production.

## Rehearse a metadata migration

Mirror the Git objects first into a disposable private target. Run
`ritbox import-meta … -n -strict` to compare supported metadata and validate
the transfer sizes without installing records or release files. Strict mode
blocks incomplete imports, including missing PR heads or release assets.
The report lists unsupported metadata separately; for example, imported PR
conversation comments are separate from imported GitHub review history;
imported verdicts never count as local approvals. Workflow files copied by
Git are never executed by import. Re-run without `-n` only after reviewing the
source and scope. Keep a tested backup; copying metadata does not make a mirror
writable, carry GitHub's permissions or change public visibility.

## Pinned raw files

For an intentionally public repository, open a regular file and copy its
**Raw (pinned commit)** link, for example
`/project/raw?ref=<full-commit-id>&path=install.sh`. The commit must be reachable
from a public branch or tag. The URL serves the same bytes on repeat requests
while the repository and commit remain public; releases can instead pin signed
assets. Raw files are capped at 2 MiB and served as downloads with no cache.

The response's SHA-256 `Content-Digest` covers the returned bytes, not publisher
identity. For a bootstrap script, verify a digest from an independently trusted
record or use a signed release before executing it. Raw ignores authentication;
private files are not available through this surface.

## Updating an existing installation

See [managed updates](UPDATES.md) for the generic SDK contract, `sol update --apps`, and the direct-install migration gate.

The 0.4.0 source candidate adds the runner grant and reviewed GitHub pushes.
The published 0.3.0 installer below only installs 0.3.0. For a direct
installation, follow the [local adoption procedure](UPDATES.md) only after
the official signed release becomes available. Keep the installed ID git.
For an existing signed channel installation, check the offer on the
hosting node and review the version, publisher and paired UI access.

```sh
sol do sol.apps.updates --json
```

Only after the trusted channel lists the intended update for app ID
`git`, pause writes, back up as described below and run the following.

```sh
sol do sol.apps.update --id git
sol do git.list --json
```

If Sol requests approval, review it in the Inbox before checking the
installed version and resuming writes. Locally installed bundles do
not automatically subscribe to a channel.

## Install Gitbox 0.3.0 on Linux amd64

Run as the local Sol owner. Requires a running Sol daemon (tested on 0.3.15),
Git 2.38+, curl, tar, sha256sum and a recent GitHub CLI with attestation
verification (tested with gh 2.108.0). No sudo or automatic dependencies.
For existing installations, read the backup instructions below first.

```sh
curl -q -fsSL https://github.com/apv022/gitbox/releases/download/v0.3.0/install.sh | sh
```

This trusts the installer served by GitHub. To inspect it first and compare
its SHA-256 with the release notes, download it separately.

```sh
curl -q -fsSL https://github.com/apv022/gitbox/releases/download/v0.3.0/install.sh -o install.sh
sha256sum install.sh
cat install.sh
# After comparing the digest and reviewing the script
sh install.sh
```

The script checks the bundle digest and GitHub build provenance for
Linux amd64 [source e8eb5cf](https://github.com/apv022/gitbox/commit/e8eb5cf1ae246ee4b7dd496fa258e78577020bd6)
before extraction. It installs the manifest, icon and executable together,
then checks the Gitbox action through Sol. Open with `sol open git`.
This direct installation is independent of any future Sol channel.

For an upgrade, first pause writes, save the old app directory and make a
private verified backup as described below. Install over app ID `git`.
Keep the listener settings and data directory in place. Confirm repository
access and check the listener before resuming writes. The old default
site name Ritbox displays as Gitbox. Custom names remain unchanged.
For rollback while writes are paused, reinstall the saved app directory
with `sol app install`. Restore the pre-upgrade backup in a separate empty
directory if needed. Older binaries may not understand new features or
security policies. Keep the backup private because it contains secrets.

## Install on a Sol host

Gitbox runs on the host where you keep your repositories. That host needs
system Git on its PATH. The phone or laptop opens Gitbox in Sol rather than
running another Git server or installing a Gitbox APK. The existing app ID
is `git`.

Once a trusted publisher provides a signed Gitbox channel, follow that
channel in Sol and install `git` on the host. Verify the publisher link
before trusting it. Sol verifies the signed release record and matching
artifact digest; no GitHub account is needed to use a Sol channel. A
signature identifies the publisher, but does not sandbox host code.
Availability of host selection and shortcuts depends on your Sol version.

For local development, `make sol-bundle` builds a Sol channel artifact
(`build/gitbox-<os>-<arch>.sol-app.tar`); `TARGET_OS` and `TARGET_ARCH`
can select Linux or macOS, amd64 or arm64. The archive has the manifest,
host executable and Seal of Jupiter icon at its root. For an unsigned
local test, use `sol app install build/sol/<os>-<arch>` only on a disposable
host you control. Use Sol's signed channel tools for distribution; this
build does not publish a channel, create keys or make a public release.

## Screenshots

The website is [apv022.github.io/gitbox](https://apv022.github.io/gitbox/), built from
[`site/`](site/) with [muhssg](https://github.com/apv022/muhssg). These pages show a sample
repository, `lantern`, made for the screenshots; they follow your light or dark setting.

<p><picture><source media="(prefers-color-scheme: dark)" srcset="site/assets/screens/repo-dark.png"><img src="site/assets/screens/repo.png" alt="A repository page: files, clone address, last commit and README"></picture></p>
<p><picture><source media="(prefers-color-scheme: dark)" srcset="site/assets/screens/pull-dark.png"><img src="site/assets/screens/pull.png" alt="A pull request with commits, a review and the diff" width="49%"></picture>
<picture><source media="(prefers-color-scheme: dark)" srcset="site/assets/screens/release-dark.png"><img src="site/assets/screens/release.png" alt="A signed release with its files and SHA-256 sums" width="49%"></picture></p>
<p><picture><source media="(prefers-color-scheme: dark)" srcset="site/assets/screens/phone-repo-dark.png"><img src="site/assets/screens/phone-repo.png" alt="The repository page on a phone" width="24%"></picture>
<picture><source media="(prefers-color-scheme: dark)" srcset="site/assets/screens/phone-pull-dark.png"><img src="site/assets/screens/phone-pull.png" alt="A pull request on a phone" width="24%"></picture>
<picture><source media="(prefers-color-scheme: dark)" srcset="site/assets/screens/phone-home-dark.png"><img src="site/assets/screens/phone-home.png" alt="Home on a phone" width="24%"></picture></p>

More: [issues](site/assets/screens/issues.png), [an issue](site/assets/screens/issue.png),
[history](site/assets/screens/commits.png), [home](site/assets/screens/home.png), each with a
`-dark` version.

## Who can do what

Visibility and roles are separate. A **public** repository can be read (browse, search,
archives, clone, fetch) by anyone; a **private** one only by its members. New repositories are
private. Members are **readers**, **writers** or **admins**; the owner is admin everywhere.

- Nobody pushes anonymously. Writers push branches; `main` is protected by default (only
  admins push to it; others go through a pull request that needs one approval). Tags can be
  created but never moved or deleted. Only `refs/heads/*` and `refs/tags/*` take pushes, every
  object is checked with fsck, and no ref is force-updated or deleted unless a rule allows it.
- People join through an **invitation** (a one-time code for one repository and role).
  Accepting one gives an account and a token. Tokens can be limited to some repositories and to
  reading, expire, and can be revoked; removing a member, revoking a token or disabling an
  account takes effect on the next request, sessions included.
- Private names, refs and pages are never shown to people who may not read them: a private
  repository and a missing one give the same answer.
- Sol agents can read, and can run writes only where the manifest asks for the owner's
  approval. Sol agent streams cannot push. A shell worker can use a separate
  owner-issued seven-day grant for one repository over private smart HTTP.
  See [worker setup, inspection and retirement](HOMELAB.md).
- Every change (pushes, merges, members, tokens, releases, imports) goes to an activity log.

## Releases are not Git

Release files live in `releases/`, apart from the repositories. A release is a draft until
published; publishing fixes its tag, commit and files and makes a manifest (names, sizes,
SHA-256) signed with the node's ML-DSA-87 release key (`/-/release-key`, `git.release.key`).
An app updater should trust a published manifest, never whatever is at the tip of a branch.

## Contributions

A credential must allow writes in the repository even for a comment.
Only writers may submit approvals or request changes. Limited tokens cannot
manage the whole account. Review active grants in Repository settings under
Agent access. Only the owner can enable public visibility when the separate
read-only listener is configured.

Submitting a fork change requires write permission on the source. The
submission copies its commit and reachable history into the destination.
Treat those objects as shared with destination readers. The review stays
pinned to the submitted commit. Later pushes require a new request.
The UI checks access to both repositories for cross-repository discussions.
Hidden Git refs are not a confidentiality boundary. Use separate repositories
and stores for material with different audiences.


Issues and comments; pull requests from a branch or from a fork (a repository accepts forks
only when an admin turns them on), with commits, diff, approvals and change requests. A pull
request merges with a merge commit, or fast-forwards when the base has not moved. The merge is
computed with `git merge-tree`, and the branch moves only if it is still where the review saw
it.

**CI boundary.** Gitbox never runs builds or user-supplied hooks; its only hook is its own
policy check. A CI runner on another machine clones with a read-only token limited to the
repositories it builds. Only the rehearsal uses the private claim and result protocol.

## Run it

Go 1.27.5 and Git 2.38 or newer on the host.

```sh
make check
make package
sol app install "$PWD/build"
sol do git.create --name demo --dry-run --json
sol do git.create --name demo --json     # private, main protected
sol open git                             # the web pages, as the owner
```

Data lives in `$SOL_APP_DATA` (`repos/`, `forge/`, `releases/`, `hooks/`). Every write action
takes `--dry-run`. `ritbox help` lists the host commands; `ritbox admin -data DIR ...` changes a
data folder directly (a running Gitbox picks the change up).

### Private anchor and Raygent

See [Homelab setup](HOMELAB.md) for read-only storage checks, the
existing Solnet listener, an owner-issued Git-only grant and ordinary
`git push origin master`. GitHub publication is a separate explicit
owner operation. `sol://` shell remotes still depend on Sol support (TASKS.md).

### Optional public read-only domain

Use the [Sol gateway and reverse proxy guide](DEPLOY.md) for a separate
loopback origin with canonical HTTPS clone links. Keep the authenticated
listener private. The [Cloudflare Tunnel fallback](TUNNEL.md) also needs
no inbound router port. The default install exposes neither route.

## Mirrors and moving from GitHub or Forgejo

```sh
ritbox admin -data DIR import -name app -source https://github.com/you/app   # read-only mirror
ritbox admin -data DIR sync -name app                                        # fetch again
RITBOX_IMPORT_TOKEN=... ritbox import-meta -data DIR -name app -from github -api https://api.github.com -repo you/app
#   Forgejo: -from forgejo -api https://forgejo.example.com/api/v1
```

Import and sync never push back. GitHub can stay a remote for as long as
you like. A mirror refuses pushes until an admin detaches it
(`sol do git.repo.set --name app --detach_mirror true`).

| What | Carried over |
| --- | --- |
| Branches, tags, all commits | Yes, by `git clone --mirror`; checked with fsck |
| Pull request heads (`refs/pull/*`) | Yes, where the source publishes them |
| Issues and their comments | Yes, numbers kept; authors as `github:login` text |
| Pull requests | Yes, with base, head and merged state; conversation comments only |
| Releases and their files | Yes, files downloaded and hashed; published ones are signed here |
| Labels, milestones, assignees, reactions | No |
| Line comments on diffs, review verdicts | GitHub review history only, without approval authority |
| Accounts, permissions, branch protection | No: invite people and set rules here |
| Webhooks, CI configuration and logs, deploy keys, secrets | No: CI stays outside (see above) |
| Git LFS objects | No automatic transfer: pointer files are kept; migrate objects separately |
| Wiki | Mirror it as its own repository |

## Backup, restore, upgrade, rollback

```sh
ritbox backup  -data DIR -out ritbox.tar.gz      # consistent: pushes wait while it runs
ritbox restore -in ritbox.tar.gz -data NEWDIR    # empty folder only; verifies before finishing
ritbox verify  -data DIR [-backup ritbox.tar.gz] # fsck, refs and file hashes
```

Restore only operator-controlled archives with independently authenticated
provenance. Checksums in an archive detect corruption. An attacker able
to replace a backup can replace its inventory too. Verify available space
and extract into an empty, isolated directory before permitting any network
access. Compare visibility, grants, revocations and listener settings before
restarting. A failed extraction can leave partial files. Never serve those.
New snapshots include a checksum for every captured file, including Git and
LFS objects. Older snapshots have reduced file coverage. The inventory is
limited to 64 MiB. Quiesce writes if a file changes during capture. Run
`verify -backup` against the untouched restored copy because even a new
audit entry can change the live instance.

A backup holds the repositories, state (accounts, token hashes, issues, pull requests,
releases), release files and the release signing key, so keep it private. `git.backup` writes
one into the data folder from Sol.

Upgrade: take a backup, then `sol app install` the new build; repositories and state carry
over. Rollback: install the previous build again. A build refuses a data folder written in a
newer state format instead of rewriting it; then restore the backup taken before the upgrade.

## License

Ritbox is licensed under the [GNU Affero General Public License v3.0](LICENSE)
(AGPL-3.0).
