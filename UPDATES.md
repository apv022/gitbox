# Managed GitBox updates

GitBox's stable Sol identity is **git**. Its data belongs to that app ID.
The executable stays ritbox. Renaming the ID would create a different app.
Check the running version in Instance settings and the installed version
with `sol apps`.

## Publisher handoff for 0.4.0

Use Sol 0.3.39 or newer on both the host and CLI. The
[SDK publishing guide](https://github.com/apv022/sol/blob/v0.3.39/design/APP_PUBLISH.md)
and [direct adoption procedure](https://github.com/apv022/sol/blob/v0.3.39/design/API.md#moving-a-direct-installation-onto-a-followed-publisher)
describe different ways of establishing trust. This release uses the
followed **Sol-hosted channel** path. Its reviewed manifest intentionally
has no GitHub updater repository. A direct 0.3.0 install cannot adopt a
github-channel manifest on Sol 0.3.39.

* Source is apv022/gitbox at `ea56ac7e1a0ded5e283a28875e4cf3cd4ce94b49`.
  [Build 51912105299](https://github.com/apv022/gitbox/actions/runs/51912105299)
  produced gitbox-linux-amd64.sol-app.tar, SHA-256
  `4651a744ed5671a57632466bbf45899a02a4ab6c75170abfb0d8c5be9b217379`.
  The [staging workflow](.github/workflows/stage-0.4.0.yml) checks the
  digest, provenance, source, workflow, manifest and archive inventory.
  It cannot sign, install or publish.
* The authorized operator must approve this exact bundle and sign the
  compatibility statement on the protected official GitBox publisher.
  Verify the publisher identity independently, check the channel ledger
  for prior versions and sequences, and compare the digest and portable
  attestation with the above run before signing. Never substitute the
  Sol executable's publisher, an arbitrary test identity or a key from
  an untrusted download. Keep key material outside source and all ordinary CI jobs.
* Use the established protected Sol signing and hosting process. For
  this first adoption the exact signed first notes line must be
  `Sol-No-Data-Change-From: 0.3.0`. Confirm this compatibility claim
  before approval. The official `sol channel publish` command supports
  this note. The 0.3.39 SDK's `solpublish sign --first` cannot set it,
  and solpublish expects the concrete publisher in the staged manifest.
  Do not fabricate an earlier release record or rewrite this tar.
  The offline preparation form on the authorized signing machine is

```sh
sol channel publish --app git --version 0.4.0 --key "$PROTECTED_KEY_FILE" \
  --notes 'Sol-No-Data-Change-From: 0.3.0' \
  --artifact linux-amd64=gitbox-linux-amd64.sol-app.tar --out sol-channel.bin
```

Use a new empty output directory. Independently check the record against
the approved fingerprint, ledger, platform and digest before importing it
on the intended publisher via Sol's channel import process. Never upload
the signing workspace. A record alone is insufficient without the artifact
available to the followed channel. Verify using a fresh disposable client
before proposing a production installation.

## Adopt a direct 0.3.0 install once

Back up and restore to an empty test store, pause writes, disconnect public
routes, and verify both the publisher fingerprint and channel address out
of band. Follow that exact channel in Sol Apps. Do not uninstall or rename
the original app. On the local owner host preview the signed offer.

```sh
sol app adopt git 0.3.0 "$FINGERPRINT"
```

Review the exact app, platform, source, sequence, offer digest, scopes,
folders, reads and paired UI permission. Only after local approval set
OFFER to the digest returned by the preview and run

```sh
sol app adopt git 0.3.0 "$FINGERPRINT" "$OFFER" paired-ui
sol do git.list --json
sol update --app git --check
sol update --apps --check
```

This one-time approval changes the binding and grants paired UI access.
Bulk update cannot make this decision. Recheck the old private commit,
visibility, revoked tokens and membership before reopening access.
For a tested rollback with writes paused use
`sol do sol.apps.rollback --id git`. The prior bundle is restored and
Sol holds the rejected sequence. Check application data separately.
To stop trusting that source explicitly after rollback use
`sol app revoke-updates git 0.3.0`.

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
0.3.39 accepts IDs. `--app gitbox` will not select `git` on this version.
A missing trusted offer is a stop condition. Approve permission changes
only after review. Recheck the app ID, publisher, sequence, version,
`sol do git.list --json`, authorized and revoked users, branch tips,
private pushes and paired UI. Verify a denied private read through an
isolated proxy before restoring any route. If checks fail, keep writes
paused and use Sol's supported rollback for the prior trusted release.
Verify revoked credentials remain unusable. Rehearse rollback in isolation.

## One-time protected GitHub signing

The owner can use [First GitBox Sol release](.github/workflows/first-publisher.yml)
instead of signing offline. This workflow publishes v0.4.0 on GitHub. It
does not import a channel, update a host, publish a web service or build
an Android app. Keep only one signing path active.

1. Independently verify GitBox's original Sol publisher, its backup and
   empty channel ledger. Check for unpublished records and drafts too.
   Stop if the signing identity is uncertain, a record was previously
   issued, or 0.3.0 data compatibility has not been reviewed.
2. Restrict the protected GitHub environment `sol-publisher` to reviewed
   `feature/repositories` deployments with required approval. Store the
   base64 Sol channel key only as environment secret `SOL_CHANNEL_KEY_B64`.
   Set the public repository variable `GITBOX_PUBLISHER` to its independently
   verified fingerprint. Never enter a key in a workflow input or log.
3. Only apv022 can dispatch. Enter the full reviewed workflow branch HEAD
   as `reviewed_sha`, that fingerprint as `publisher` and this exact
   `confirmation` text after checking the transition:
   `git 0.3.0 to 0.4.0 no data change empty ledger`.
   Verify the preflight, reviewed diff and unchanged HEAD before approving.
4. The workflow requires green build 51912105299, portable provenance and
   identical local reproduction. A separate read-only job rehearses the
   actual signed record with Sol 0.3.39. Publication targets the attested
   source ea56ac7, after comparing all three draft asset digests against
   the tested set. Verify the tag, record and archive independently before
   the separate channel import described above.

If a run fails after approval, stop. Inspect the signing ledger, run and
any draft before further action. Do not sign again to work around a missing
record, expired build artifact or failed promotion. Reruns are blocked.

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

## Verify the signed record before distribution

On an independent review machine build the verifier from this repository
and a checkout containing Sol b43c3b9. It takes public inputs only.
Run the first command form only after confirming an empty ledger.
Keep the accepted record digest with the release ledger. Later pass the
independently reviewed version, package digest, last accepted record
and its pinned digest. Require an explicit compatibility review for
each transition. This tool deliberately rejects schema changes and
additional targets. It checks the signed record against the approved bytes.
Continue to verify source provenance and the manifest as above.

```sh
bash tools/build-check.sh /path/to/sol
build/check-offer "$FINGERPRINT" sol-channel.bin gitbox-linux-amd64.sol-app.tar first
# Subsequent compatible releases only
build/check-offer "$FINGERPRINT" sol-channel.bin gitbox-linux-amd64.sol-app.tar next \
  "$VERSION" "$REVIEWED_SHA256" previous.bin "$LAST_RECORD_SHA256"
```

For a disposable rehearsal use Linux amd64 and a clean Sol 0.3.39 checkout.
Run `bash tools/rehearse.sh /path/to/sol old.tar reviewed.tar /path/to/sol-cli`.
It pins the two real archive hashes, exercises the offline CLI with temporary
keys, checks a synthetic ledger advance, and substitutes the CLI record for
the upstream test signer. The real daemons test repository continuity,
paired approval, bulk check and apply, and rollback. No production publisher
or external service is required.
