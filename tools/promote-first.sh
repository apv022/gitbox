#!/bin/bash
# Accept only the exact record and assets exercised by the independent rehearsal.
set -euo pipefail
repo=apv022/gitbox
source_sha=ea56ac7e1a0ded5e283a28875e4cf3cd4ce94b49
name=gitbox-linux-amd64.sol-app.tar
files=("$name" "$name.sigstore.json" sol-channel.bin)
[[ $TESTED =~ ^[0-9a-f]{64}$ && $(sha256sum "${files[@]}" | sha256sum | cut -d' ' -f1) == "$TESTED" ]]
gh release create v0.4.0 "${files[@]}" --draft --target "$source_sha" --repo "$repo" \
 --title 'GitBox 0.4.0' --notes "Linux amd64, app git. Public Sol publisher fingerprint $PIN. Verify independently before following the channel. This download does not activate or import a channel. See UPDATES.md on feature/repositories."
draft=$(gh api "repos/$repo/releases" | jq -er '[.[]|select(.draft and .tag_name=="v0.4.0")]|if length==1 then .[0].id else error("missing draft") end')
gh api "repos/$repo/releases/$draft" >draft.json
jq -e --arg sha "$source_sha" '.target_commitish==$sha and .tag_name=="v0.4.0" and .draft and (.assets|length)==3' draft.json
for file in "${files[@]}"; do
 jq -e --arg name "$file" --arg digest "sha256:$(sha256sum "$file"|cut -d' ' -f1)" \
  'any(.assets[]; .name==$name and .digest==$digest and .state=="uploaded")' draft.json
done
[[ $(gh api "repos/$repo/git/ref/heads/feature/repositories" --jq .object.sha) == "$GITHUB_SHA" ]]
gh api "repos/$repo/git/matching-refs/tags/v0.4.0" | jq -e 'length==0'
gh api --method PATCH "repos/$repo/releases/$draft" -F draft=false | jq -e '.draft==false and .tag_name=="v0.4.0"'
gh api "repos/$repo/git/ref/tags/v0.4.0" | jq -e --arg sha "$source_sha" '.object.sha==$sha'
