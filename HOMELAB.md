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

On the owner device, after this build is installed, grant a dedicated
writer seven days on the existing repository. The second command returns a
secret once. Run privately with shell tracing and transcript logging off.
Transfer only its token value through a private credential manager.
Use a distinct user per repo. Never give the runner an owner token or a PAT.

```sh
sol do git.runner.grant --name coder-pilot --user raygent-pilot --dry-run --json
sol do git.runner.grant --name coder-pilot --user raygent-pilot --json
```

Alternatively, on the hosting node, use
`ritbox admin -data "$data" runner-grant -name coder-pilot -user raygent-pilot`.
The grant creates a writer if new. Existing users must be enabled writers
on this repo. The token works only with smart HTTP, including clone and
fetch. It cannot log into the UI, upload LFS objects, administer repos,
or override protected refs. Sol agent streams still refuse receive-pack.
List IDs with `sol do git.tokens --json`, revoke via
`sol do git.token.revoke --id ID --json`, and remove the writer membership
in Settings when retiring the runner. Rotation requires revoking the old ID.

## Set origin in the actual Raygent checkout

Test **inside the runner's network and user context**. The example uses a
Solnet SOCKS proxy already available to that context. Where needed on a
paired device use `sol do sol.solnet.set --state on --proxy 1055`.
Loopback in an isolated Workbox may differ from the host's. Stop if no
private route exists. Keep network restrictions in place. The unauthenticated
probe should report Git's advertisement or a Basic challenge for private repos.

```sh
url=http://homelab.sol:8082/coder-pilot.git
proxy=socks5h://127.0.0.1:1055
curl -q --noproxy '' --proxy "$proxy" -sS -D - -o /dev/null "$url/info/refs?service=git-upload-pack"
```

In a trusted checkout, preserve the current single GitHub origin as
`upstream` only if it is the intended upstream, has no embedded credentials
and that name is free. Run `git remote rename origin upstream` once in that
case. Leave an already correct origin alone. The following Bash example
checks both resolved URL lists before accessing the private remote. It
stops on multiple destinations, an existing push override, a mirror, or
missing master. If the branch has another name, use that name deliberately.
Do not rename branches or unprotect them for a runner.

```bash
(
  set -eu
  git show-ref --verify --quiet refs/heads/master
  if ! git remote | grep -qx origin; then git remote add origin "$url"; fi
  test "$(git remote get-url --all origin)" = "$url"
  test "$(git remote get-url --push --all origin)" = "$url"
  ! git config --get-all remote.origin.pushurl >/dev/null || exit 1
  test "$(git config --bool --get remote.origin.mirror || echo false)" = false
  git config --local remote.origin.proxy "$proxy"
  git config --local "http.$url.followRedirects" false
  git config --local credential.useHttpPath true
  git config --local "credential.$url.username" raygent-pilot
  git config --local --replace-all "credential.$url.helper" ''
  git config --local --add "credential.$url.helper" 'cache --timeout=3600'
  git ls-remote origin
  git push origin master
)
```

Enter the GitBox runner token at Git's password prompt in a private
interactive session as the same OS user. The cache is temporary. For
unattended runs replace the cache with a host keyring or a runner-provided
credential helper that checks protocol, host, username and repository path.
Keep secrets out of tracked files, URLs, arguments, chat and logs. Never
use Git's plaintext store. With verified direct system routing or local
loopback on Homelab, omit the proxy configuration and adapt the URL.
Check that NO_PROXY cannot bypass the private route. An empty GitBox
repository initially points HEAD at main. Pushing master preserves both
names. Use `git clone --branch master` when needed. Reconcile divergent
history via fetch and review, without force.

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
