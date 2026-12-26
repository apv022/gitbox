#!/bin/bash
# Run in a clean, private signing directory after validating the candidate.
set +x
set -euo pipefail
umask 077
ulimit -c 0
store=${SOL_CHANNEL_KEY_B64:?missing protected key}
unset SOL_CHANNEL_KEY_B64
[[ ${PIN:?} =~ ^[a-z2-7]{51}[aq]$ ]]
tarfile=gitbox-linux-amd64.sol-app.tar
[[ ! -L $tarfile && -f $tarfile && ! -e sol-channel.bin && ! -L sol-channel.bin ]]
echo "4651a744ed5671a57632466bbf45899a02a4ab6c75170abfb0d8c5be9b217379  $tarfile" | sha256sum -c -
work=$(mktemp -d .sign.XXXXXXXX)
trap 'rm -rf -- "$work"' EXIT
printf %s "$store" | base64 --decode >"$work/key"
unset store
./publisher-id "$work/key" "$PIN"
./sol channel publish --key "$work/key" --app git --version 0.4.0 \
  --notes 'Sol-No-Data-Change-From: 0.3.0' --artifact "linux-amd64=$tarfile" --out "$work/record" >/dev/null
rm -- "$work/key"
./check-offer "$PIN" "$work/record" "$tarfile" first
ln "$work/record" sol-channel.bin
