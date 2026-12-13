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

## Before moving off Forgejo

- Add a Git remote helper over authenticated Sol streams for clone, fetch and push. Keep pack negotiation in system Git. Enforce per-repository reader and writer access.
- Add history, diff and branch views using the Sol UI kit and matching actions.
- Import a mirror into a fresh repo and compare all refs, tags and object integrity. Inventory LFS, issues, PRs, hooks and CI separately.
- Test backup and restore on another machine. Keep the original forge available until clients can clone, push and recover successfully.

No network Git transport or Forgejo migration is implemented yet.
