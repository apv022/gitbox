#!/bin/bash
# Exercise owner, ledger and draft gates with a local stub. No GitHub access.
set -euo pipefail
root=$PWD
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
cd "$dir"
unset GITHUB_TOKEN GH_TOKEN
export GITHUB_REPOSITORY=apv022/gitbox GITHUB_REF=refs/heads/feature/repositories
export GITHUB_ACTOR=apv022 GITHUB_TRIGGERING_ACTOR=apv022 GITHUB_EVENT_NAME=workflow_dispatch
export PIN=$(printf 'a%.0s' {1..52}) GITHUB_SHA=$(printf '1%.0s' {1..40})
export ACK='git 0.3.0 to 0.4.0 no data change empty ledger' REVIEWED_PIN=$PIN REVIEWED_SHA=$GITHUB_SHA
export target=ea56ac7e1a0ded5e283a28875e4cf3cd4ce94b49 name=gitbox-linux-amd64.sol-app.tar
cat >gh <<'STUB'
#!/bin/bash
set -eu
case "$1 $2" in
 "release create") touch draft;;
 "api --method") test -f draft && touch published; echo '{"draft":false,"tag_name":"v0.4.0"}';;
 "api repos/apv022/gitbox/git/ref/heads/"*)
  if [[ $# == 2 ]]; then jq -n --arg sha "$GITHUB_SHA" '{object:{sha:$sha}}'; else echo "$GITHUB_SHA"; fi;;
 "api repos/apv022/gitbox/releases?per_page=100")
  jq -n --arg asset "${asset:-install.sh}" '[{tag_name:"v0.3.0",draft:false,prerelease:false,assets:[{name:$asset}]}]';;
 "api repos/apv022/gitbox/git/matching-refs/tags/v0.4.0") echo '[]';;
 "api repos/apv022/gitbox/git/ref/tags/v0.3.0") echo '{"object":{"sha":"e8eb5cf1ae246ee4b7dd496fa258e78577020bd6"}}';;
 "api repos/apv022/gitbox/actions/runs/51912105299")
  jq -n --arg sha "$target" --arg ci "${ci:-success}" '{head_sha:$sha,conclusion:$ci,path:".github/workflows/sol-bundle.yml",head_branch:"feature/repositories",head_repository:{full_name:"apv022/gitbox"}}';;
 "api repos/apv022/gitbox/releases") echo '[{"id":1,"draft":true,"tag_name":"v0.4.0"}]';;
 "api repos/apv022/gitbox/releases/1")
  for f in "$name" "$name.sigstore.json" sol-channel.bin; do
   jq -n --arg name "$f" --arg digest "sha256:$(sha256sum "$f"|cut -d' ' -f1)${bad:-}" '{name:$name,state:"uploaded",digest:$digest}'
  done | jq -s --arg sha "$target" '{draft:true,tag_name:"v0.4.0",target_commitish:$sha,assets:.}';;
 "api repos/apv022/gitbox/git/ref/tags/v0.4.0") jq -n --arg sha "$target" '{object:{sha:$sha}}';;
 *) exit 1;;
esac
STUB
chmod 700 gh
export PATH=$dir:$PATH
reject(){ if "$@" >/dev/null 2>&1 || [[ -e published ]]; then exit 1; fi; }
guard=$root/tools/first-inputs.sh
bash "$guard" >/dev/null
reject env GITHUB_TRIGGERING_ACTOR=other bash "$guard"
reject env ACK=unknown bash "$guard"
reject env REVIEWED_SHA=old bash "$guard"
reject env ci=failure bash "$guard"
reject env asset=sol-channel.bin bash "$guard"
touch "$name" "$name.sigstore.json" sol-channel.bin
TESTED=$(sha256sum "$name" "$name.sigstore.json" sol-channel.bin | sha256sum | cut -d' ' -f1)
export TESTED
publish=$root/tools/promote-first.sh
reject env TESTED=stale bash "$publish"
test ! -e draft
reject env bad=yes bash "$publish"
test -e draft
rm draft
bash "$publish" >/dev/null
test -e published
echo 'PASS simulated first-release policy'
