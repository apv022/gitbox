# GitBox on Homelab

## Confirm the host and storage first

GitBox runs as Sol app `git` on whichever node hosts that instance. Its
executable is normally `<sol-dir>/apps/git/ritbox`. Sol passes the absolute
directory `<sol-dir>/appdata/git` as `SOL_APP_DATA`. GitBox uses
`$SOL_APP_DATA/repos/<name>.git` for bare repositories and
`$SOL_APP_DATA/forge/config.json` for optional listener configuration.
Standalone `ritbox serve -data DIR` uses the specified directory instead.

On Linux the Sol directory comes from `--dir`, then `SOL_DIR`, then an
absolute `XDG_DATA_HOME` plus `/sol`, otherwise `~/.local/share/sol`.
For user apv with normal defaults that means
`/home/apv/.local/share/sol/appdata/git/repos/coder-pilot.git`.
SolDrive is separate. This is app-private data on the hosting node. The
host name, physical disk, bind mounts and actual overrides require inspection.
See Sol's `internal/daemon/{lifecycle,daemon}.go` and
`internal/apphost/host.go`, and GitBox's `main.go` and `forge.go`.

On Homelab, as the Sol service user, open GitBox first if needed. These
read-only checks print only the data variable from each running ritbox,
its resolved location, backing mount and bare repo names.

```sh
for pid in $(pgrep -u "$(id -u)" -x ritbox); do
  data=$(tr '\0' '\n' < "/proc/$pid/environ" | sed -n 's/^SOL_APP_DATA=//p')
  test -n "$data" || continue
  printf 'pid %s SOL_APP_DATA=%s\n' "$pid" "$data"
  realpath -e "$data/repos"
  findmnt -T "$data/repos" -o TARGET,SOURCE,FSTYPE
  find "$data/repos" -mindepth 1 -maxdepth 1 -type d -name '*.git' -print
done
sol service list
ss -ltn | grep ':8082 '
```

No result is inconclusive. Check the service user and standalone `-data`
setting before assuming the default. Avoid opening an unconfirmed path
with admin commands because they can initialize an empty forge.

Use `sol do git.backup --json` on the hosting node for a consistent archive
under `$SOL_APP_DATA/backups/`. Keep completed archives encrypted and
off-host and rehearse restoring to an empty directory per README. They can
include private signing material. Never file-sync a running bare repo or
forge state to SolDrive. A separate read-only clone updated with Git fetch
preserves Git history only. It cannot restore accounts, issues, signing keys,
LFS assets or release files.

## Give one runner access

Use the existing GitBox listener and Solnet service. The previously used
device route was `http://homelab.sol:8082`. Confirm the service maps to
GitBox on loopback, belongs to the intended Anchor and has no contact
shares. This HTTP example requires private Solnet end to end. Outside that
path use verified HTTPS. A browser alias such as
`gitbox-web.homelab.sol` need not work through a SOCKS device proxy.

Only if no Git listener exists, after confirming the port is unused,
use the following on Homelab with the verified data path. Skip any existing
service. Keep Solnet on for both nodes.

```sh
ritbox admin -data "$data" config -http 127.0.0.1:8082 -url http://homelab.sol:8082
sol service add gitbox-web 8082 --http
sol restart
```

### Set up a shell worker without pasting credentials

Install the same reviewed `ritbox` executable on the trusted paired client
and worker. Use a clean checkout and a dedicated Unix account with Git and
git-credential-cache. Ensure that only the intended worker can use its
credential socket. Disable shell tracing, Git tracing, terminal capture
and credential logging. Keep untrusted Git configs, hooks and URL rewrites
out of the checkout. Verify the host-service mapping independently.

The owner can create a private repo first with `sol do git.create --name pilot --json`.
From the paired client, discover its live service and check the setup inside
the worker. The example assumes a preconfigured SSH alias to the owner
host and an existing isolated, rootless container named worker with access
to the paired client's Solnet proxy on its own loopback. Avoid forwarding
SSH agents or mounting admin sockets, Sol files or the owner's home into it.
If the proxy is unavailable, stop and arrange a restricted route first.

```sh
route=$(ritbox discover -peer homelab) || exit 1
docker exec -w /work worker ritbox connect -repo pilot -route "$route" -dry-run
```

Use a full device ID for ambiguous names and `-service NAME` for a different
private service. Verify the printed canonical device ID and port. Only use
a route obtained from your own trusted paired client. A route identifies
a destination and grants no access by itself. The owner runs this pipeline
from the client, directly feeding the grant to the worker. The SSH
transport can be replaced with another private owner-controlled pipe.

```sh
ssh forge-owner sol do git.runner.grant --name pilot --user pilot-worker --json |
  docker exec -i -w /work worker ritbox connect -repo pilot -route "$route"
```

For a new checkout add `-clone /work/pilot -branch master` to both checks
and setup, choosing an existing branch. If origin already points elsewhere,
use `-remote gitbox` in both and push to gitbox explicitly. On the trusted
paired shell itself, `-peer homelab` can replace `-route "$route"`.
Discovery checks the running app and private HTTP service. Setup verifies
the grant over SOCKS, caches it in memory for an hour and configures the
checkout. Keep .sol hosts out of NO_PROXY for every command. Inside the
worker, after committing to your intended branch, use ordinary Git.

```sh
git remote get-url origin
git push -u origin master
git pull --ff-only
```

Only the named repository accepts the seven-day Git-only grant. It cannot
log in, upload LFS, bypass protections or publish to GitHub. Agent streams
through Sol still refuse writes. Anyone controlling the worker can use
its credential, even after the cache expires if copied. Revoke the printed
ID on the host with `sol do git.token.revoke --id ID --json` after use or
failed setup. List IDs with `sol do git.tokens --json`. Revoke before
refreshing the cache through another owner pipe. Remove writer membership
in repository settings when retiring the worker.

## Publish separately from GitBox

Open repository Settings as the owner via Sol or a direct TLS session.
Create an expiring [fine-grained GitHub token](https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/managing-your-personal-access-tokens)
for just the intended existing destination, with Contents read and write
and Metadata read. Review any organization approval requirements. GitBox
validates the token format, repository metadata and reported push permission.
The owner must choose the minimum scope at issuance. GitHub enforces the
actual write permissions, including any separate workflow restriction.

Enter only `owner/repository` and the token in the private form. Confirm
the destination, visibility and selected commit before pushing one
same-named branch. The web form rejects a branch that moved since the
page loaded. Reload and review again if it changed.
A public destination exposes all reachable history, including old files.
Review the history and use a private destination for private work.
Connecting never pushes. No other branches, tags, LFS data or forge
metadata are published. GitBox refuses redirects and non-fast-forwards,
and rechecks GitHub identity and visibility immediately before each push.
Avoid concurrent destination changes. Disconnect forgets the in-memory
connection for future pushes. Restart also forgets it. Revoke the token
at GitHub separately. After denial, check expiry and rights before
reconnecting. After an interrupted push check the GitHub tip before retrying.

Owner-only actions `git.github.connect` (refresh existing destination),
`git.github.push` (name, destination, visibility and branch) and
`git.github.disconnect` support dry runs without sending a PAT via Sol.
The GitHub connection is independent of checkout remotes. No GitHub
credential goes to Raygent.

## Inspect, retire and roll back

Use Instance settings to see which local listeners are bound. A local bind
does not establish end-to-end reachability. Run discovery again after any
service change. In a private checkout check `git remote get-url origin`,
`git config --get remote.origin.proxy` and
`GIT_TERMINAL_PROMPT=0 git ls-remote origin`. If the route changes,
revoke the previous grant and use a new checkout or a reviewed alternate
remote. A successful public fetch alone does not prove push permission.

In Repository settings → Agent access, review dedicated users, grant IDs
and expiry dates. Revoke there or through Access tokens. Membership and
account status can independently block an unexpired grant. Inspect host
records with `sol do git.tokens --json`. Revocation persists after restart.
Before retiring a worker, revoke the server grant, remove its membership
and destroy the disposable checkout under the worker's normal retention
policy. On a retained trusted checkout, after checking that the selected
remote belongs to GitBox, clear its path-specific credentials and remove
only that remote. Replace origin and the user as appropriate. Preserve any
remote-tracking refs you still need before removing a remote.

```sh
url=$(git remote get-url origin) || exit 1
printf 'url=%s\nusername=%s\n\n' "$url" pilot-worker | git credential reject
git remote remove origin
git config --local --remove-section "credential.$url"
git config --local --remove-section "http.$url"
```

For a reviewed source update use the exact approved commit, a pinned
Go toolchain matching go.mod, system Git and the same Sol service account.
On a disposable copy build with `make check && make sol-bundle`, then
`sol app install build/sol/linux-amd64` for that architecture. Check app
ID git, the repository list, expected branch tips, grants, a paired page,
and a test push. Keep the previous reviewed bundle. Before any real update
pause writes, withdraw public routes, take a fresh backup and test restore
to an empty store. Do not replace a signed installation with an unsigned
build. For rollback reinstall the previously trusted bundle, verify tips
and permission boundaries and leave the gateway disconnected. Older builds
may ignore new settings. Restore from backup only into an empty directory,
with separate review of any writes or revocations since the snapshot.
