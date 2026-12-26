# Managed GitBox updates

GitBox's stable Sol identity is **git**. Its data belongs to that app ID.
The executable stays ritbox. Renaming the ID would create a different app.
Check the running version in Instance settings and the installed version
with `sol apps`.

## What the owner must approve

* Verify the existing official publisher fingerprint over a trusted path.
  The publisher operator needs to sign the reviewed platform bundle as a
  Sol release for app **git**, version **0.4.0**, kind **sol-app** with
  the next authorized sequence. No signing key belongs in this repo,
  the app, a worker or a support message.
* Follow and bind the intended signed publisher through Sol's approved
  installation flow. Review paired web UI access locally. The released
  0.3.0 package did not declare this permission. Installation from an
  untrusted offer, a guessed fingerprint or a new test key is unacceptable.
* A direct 0.3.0 installation has **no channel binding**. On Sol fc2f4f4
  a channel install refuses an existing unbound app. Signing alone will
  not migrate that installation. Wait for a supported owner-approved
  migration preserving app identity, data and permissions. Do not remove
  a working installation to force discovery.

## Check and apply a bound update

Use a Sol CLI and daemon with managed updates. Pause writes, take a private
backup and verify it after restoring to a separate empty store. Preserve
the current signed bundle and record refs, visibility and token IDs. Keep
the public gateway disconnected until postflight checks pass.

```sh
sol apps
sol update --apps --check
sol update --app git --check
```

For the verified offer use `sol update --app git` to update only GitBox,
or `sol update --apps` for **all** eligible local apps. The CLI in Sol
fc2f4f4 accepts IDs. `--app gitbox` will not select `git` on this version.
A missing trusted offer is a stop condition. Approve permission changes
only after review. Recheck the app ID, publisher, sequence, version,
`sol do git.list --json`, authorized and revoked users, branch tips,
private pushes and paired UI. Verify a denied private read through an
isolated proxy before restoring any route. If checks fail, keep writes
paused and use Sol's supported rollback for the prior trusted release.
Verify revoked credentials remain unusable. Rehearse rollback in isolation.

## SDK and CI handoff

The host SDK reads the standard `updates` declaration in app.json.
`method=sol-channel`, `format=sol-app`, `publisher=install` means that
the approved signed installation supplies the publisher binding. This
declaration does not select a key or grant a local build update authority.
Keep the same declaration on future releases. The existing
[Linux verification workflow](.github/workflows/sol-bundle.yml) runs checks,
builds the archive, attests its provenance and stores it as a CI artifact
on manifest changes. It has no Sol publisher key.

From the reviewed commit use `make check && make release-linux` and
`sha256sum build/gitbox-linux-amd64.sol-app.tar`. Verify the CI
attestation against the exact source and workflow, match the digest,
platform, manifest and executable, then submit the artifact to the
official Sol release signer. Confirm the channel record and artifact are
available through the trusted distribution path before testing discovery,
upgrade and rollback on a disposable bound installation. GitHub provenance
alone cannot authorize a Sol update.
