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
  approval. Agents never push.
- Every change (pushes, merges, members, tokens, releases, imports) goes to an activity log.

## Releases are not Git

Release files live in `releases/`, apart from the repositories. A release is a draft until
published; publishing fixes its tag, commit and files and makes a manifest (names, sizes,
SHA-256) signed with the node's ML-DSA-87 release key (`/-/release-key`, `git.release.key`).
An app updater should trust a published manifest, never whatever is at the tip of a branch.

## Contributions

Issues and comments; pull requests from a branch or from a fork (a repository accepts forks
only when an admin turns them on), with commits, diff, approvals and change requests. A pull
request merges with a merge commit, or fast-forwards when the base has not moved. The merge is
computed with `git merge-tree`, and the branch moves only if it is still where the review saw
it.

**CI boundary.** Gitbox never runs builds or user-supplied hooks; its only hook is its own
policy check. A CI runner on another machine clones with a read-only token limited to the
repositories it builds. Reporting results back to pull requests is not built yet.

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

### Private anchor: your own devices over Solnet

Clone and push from your other devices without exposing anything:

```sh
# on the anchor
ritbox admin -data "$SOL_APP_DATA" config -http 127.0.0.1:8080 -url http://<anchor>.sol:8080
ritbox admin -data "$SOL_APP_DATA" token -name laptop -write     # prints the token once
sol service add git-http 8080 --http                             # your own devices only
sol restart
# on each device
sol do sol.solnet.set --state on --proxy 1055
git -c http.proxy=socks5h://127.0.0.1:1055 clone http://<anchor>.sol:8080/demo.git
```

Git asks for the user name (`owner`) and the token; a credential helper can keep it.
`sol://` remotes through `git-remote-sol` (a symlink to `ritbox`) work in the tests but not yet
from a shell on a real node: see TASKS.md.

### Optional HTTPS front door on your domain

Put the listener behind a TLS reverse proxy for a name such as `git.example.com`, or give
Gitbox a certificate itself:

```sh
ritbox admin -data "$SOL_APP_DATA" config -http 127.0.0.1:8080 -url https://git.example.com
# or terminate TLS in Gitbox:
ritbox admin -data "$SOL_APP_DATA" config -http :443 -url https://git.example.com -tls-cert cert.pem -tls-key key.pem
```

Then make the repositories you want public (`sol do git.repo.set --name demo --public true`)
and invite people (`sol do git.invite --name demo --role writer`). Opening a port, DNS and
certificates are yours to set up when you decide to go live; nothing here does it.

`ritbox serve -data DIR -http ADDR` runs the same web and HTTPS Git without Sol (for a test
host or a restored copy).

## Mirrors and moving from GitHub or Forgejo

```sh
ritbox admin -data DIR import -name app -source https://github.com/you/app   # read-only mirror
ritbox admin -data DIR sync -name app                                        # fetch again
RITBOX_IMPORT_TOKEN=... ritbox import-meta -data DIR -name app -from github -api https://api.github.com -repo you/app
#   Forgejo: -from forgejo -api https://forgejo.example.com/api/v1
```

The source stays as it is; nothing is pushed back, so GitHub can stay a remote for as long as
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
| Line comments on diffs, review verdicts | No |
| Accounts, permissions, branch protection | No: invite people and set rules here |
| Webhooks, CI configuration and logs, deploy keys, secrets | No: CI stays outside (see above) |
| Git LFS objects | No: pointer files are kept; fetch the objects from the source |
| Wiki | Mirror it as its own repository |

## Backup, restore, upgrade, rollback

```sh
ritbox backup  -data DIR -out ritbox.tar.gz      # consistent: pushes wait while it runs
ritbox restore -in ritbox.tar.gz -data NEWDIR    # empty folder only; verifies before finishing
ritbox verify  -data DIR [-backup ritbox.tar.gz] # fsck, refs and file hashes
```

A backup holds the repositories, state (accounts, token hashes, issues, pull requests,
releases), release files and the release signing key, so keep it private. `git.backup` writes
one into the data folder from Sol.

Upgrade: take a backup, then `sol app install` the new build; repositories and state carry
over. Rollback: install the previous build again. A build refuses a data folder written in a
newer state format instead of rewriting it; then restore the backup taken before the upgrade.
