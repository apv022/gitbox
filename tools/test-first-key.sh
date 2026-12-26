#!/bin/bash
# After building the pinned tools and candidate. Only generated identities.
set -euo pipefail
umask 077
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
root=$PWD
cp sol publisher-id check-offer gitbox-linux-amd64.sol-app.tar "$work/"
cd "$work"
fingerprint(){ ./sol channel new "$1" --out "$work/$1.key" | awk '/^Channel /{print $3}'; }
PIN=$(fingerprint fixture)
SOL_CHANNEL_KEY_B64=$(base64 -w0 fixture.key)
export PIN SOL_CHANNEL_KEY_B64
other=$(fingerprint other)
if PIN="$other" bash "$root/tools/sign-first.sh" || [[ -e sol-channel.bin ]]; then exit 1; fi
bash "$root/tools/sign-first.sh"
if bash "$root/tools/sign-first.sh"; then exit 1; fi
unset SOL_CHANNEL_KEY_B64
cd "$root"
bash tools/rehearse.sh "$RUNNER_TEMP/sdk" old.tar gitbox-linux-amd64.sol-app.tar ./sol "$work/sol-channel.bin" "$PIN"
