#!/bin/bash
# Read-only GitHub checks. No app code runs with credentials.
set -euo pipefail
repo=apv022/gitbox
source_sha=ea56ac7e1a0ded5e283a28875e4cf3cd4ce94b49
name=gitbox-linux-amd64.sol-app.tar
[[ $GITHUB_REPOSITORY == "$repo" && $GITHUB_REF == refs/heads/feature/repositories ]]
[[ $GITHUB_ACTOR == apv022 && $GITHUB_TRIGGERING_ACTOR == apv022 && $GITHUB_EVENT_NAME == workflow_dispatch ]]
[[ $GITHUB_SHA == "$REVIEWED_SHA" && $PIN =~ ^[a-z2-7]{51}[aq]$ && $PIN == "$REVIEWED_PIN" ]]
[[ $ACK == 'git 0.3.0 to 0.4.0 no data change empty ledger' ]]
api(){ gh api "repos/$repo/$1"; }
[[ $(api git/ref/heads/feature/repositories | jq -r .object.sha) == "$GITHUB_SHA" ]]
# Refuse a prior release, record, pending draft or reserved tag.
api 'releases?per_page=100' | jq -e 'length==1 and .[0].tag_name=="v0.3.0" and
  (.[0].draft|not) and (.[0].prerelease|not) and all(.[0].assets[];.name!="sol-channel.bin")'
api git/matching-refs/tags/v0.4.0 | jq -e 'length==0'
api git/ref/tags/v0.3.0 | jq -e '.object.sha=="e8eb5cf1ae246ee4b7dd496fa258e78577020bd6"'
api actions/runs/51912105299 | jq -e --arg sha "$source_sha" '
 .head_sha==$sha and .conclusion=="success" and .path==".github/workflows/sol-bundle.yml" and
 .head_branch=="feature/repositories" and .head_repository.full_name=="apv022/gitbox"'
if [[ ${1:-} == fetch ]]; then
 download=$(mktemp -d)
 trap 'rm -rf "$download"' EXIT
 gh run download 51912105299 -R "$repo" -n gitbox-linux-amd64 -D "$download"
 for asset in "$name" "$name.sigstore.json"; do
   [[ ! -L $download/$asset && -f $download/$asset && ! -e $asset && ! -L $asset ]]
   cp "$download/$asset" "$asset"
 done
 echo "4651a744ed5671a57632466bbf45899a02a4ab6c75170abfb0d8c5be9b217379  $name" | sha256sum -c -
 gh attestation verify "$name" --bundle "$name.sigstore.json" --repo "$repo" \
   --deny-self-hosted-runners --source-digest "$source_sha" --source-ref refs/heads/feature/repositories \
   --signer-workflow apv022/gitbox/.github/workflows/sol-bundle.yml
fi
