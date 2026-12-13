# Ritbox

A small Git client and repository host for a Sol node. This first slice manages bare repositories on the node using system Git, Go and the public Sol SDK. No database, JavaScript toolchain or separate HTTP server.

## Try it

Install Git and Go 1.27.4 on the host. With Sol running, run these from the checkout.

```sh
make check
make package
sol app install "$PWD/build"
sol do git.create --name demo --dry-run --json
sol do git.create --name demo --json
sol do git.list --json
sol do git.branches --name demo --json
```

Repositories live under `$SOL_APP_DATA/repos/<name>.git` on the host. Only self callers may use these actions. Back up this directory before removing the app. A dry run never creates a directory. The integration test pushes a real commit locally and reads it back through the action API.

Ritbox uses the existing Sol app ID `git` so upgrades keep the same actions and repository storage.

## Git over Sol (clone, fetch and push)

Ritbox accepts Sol streams at `/git/upload-pack/<name>` and `/git/receive-pack/<name>` and runs that Git service on that one repository, with hooks off. Only the owner's own devices may open a stream; contacts get `owner only` and nothing is exposed to them. The owner's agents may fetch but not push. A push is checked with fsck and may not force-update a branch or delete any ref, so history on the node is kept. System Git does all protocol and pack work on both ends.

The client side is the same binary run as `git-remote-sol` (a symlink on `PATH`), which git starts for `sol://<person>/<device>/<repo>` remotes (`sol://<person>/<repo>` reaches whichever device Sol picks). It dials the repository over Sol and only copies bytes.

The helper needs `SOL_API` and an app token with the `dial` scope. Sol does not yet give a desktop command-line program such a token, so this works in the tests (two synthetic devices on Sol's in-memory network) but not yet from a shell on a real node. TASKS.md has the contract Sol needs to provide.

## Before moving off Forgejo

- Clone, fetch and push over Sol streams are done and tested (owner's devices only). Still to do: a real-node credential for the helper, a test between two real Sol daemons, and per-repository reader and writer access for contacts.
- Add history, diff and branch views using the Sol UI kit and matching actions.
- Import a mirror into a fresh repo and compare all refs, tags and object integrity. Inventory LFS, issues, PRs, hooks and CI separately.
- Test backup and restore on another machine. Keep the original forge available until clients can clone, push and recover successfully.

No Forgejo migration is implemented yet.
