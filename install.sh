#!/bin/sh
# Gitbox 0.3.0 for Sol. Run as the user who owns the local Sol daemon.
install_gitbox() (
  set -eu
  umask 077
  for tool in curl gh git sol tar sha256sum mktemp uname mkdir rm; do
    command -v "$tool" >/dev/null 2>&1 || { echo "Gitbox needs $tool" >&2; exit 1; }
  done
  [ "$(uname -sm)" = "Linux x86_64" ] || { echo "Only Linux amd64 is supported" >&2; exit 1; }
  git_version=$(git version)
  git_version=${git_version#git version }
  major=${git_version%%.*}
  rest=${git_version#*.}
  minor=${rest%%.*}
  if ! { [ "$major" -gt 2 ] || { [ "$major" -eq 2 ] && [ "$minor" -ge 38 ]; }; }; then
    echo "Gitbox needs Git 2.38 or newer" >&2
    exit 1
  fi
  gh attestation verify --help >/dev/null
  sol status >/dev/null
  repo=apv022/gitbox
  source_commit=e8eb5cf1ae246ee4b7dd496fa258e78577020bd6
  bundle=gitbox-linux-amd64.sol-app.tar
  base="https://github.com/$repo/releases/download/v0.3.0"
  work=$(mktemp -d)
  trap 'rm -rf -- "$work"' EXIT
  for file in "$bundle" "$bundle.sigstore.json"; do
    curl -q --proto '=https' --proto-redir '=https' -fsSL "$base/$file" -o "$work/$file"
  done
  (cd "$work" && printf '%s  %s\n' 29c93dbfb9278c846f0a282014c474007b9550e705572af2ce7d49bc6f3fba2b "$bundle" | sha256sum -c -)
  gh attestation verify "$work/$bundle" --bundle "$work/$bundle.sigstore.json" \
    --repo "$repo" --deny-self-hosted-runners --source-digest "$source_commit" \
    --source-ref refs/heads/feature/repositories \
    --signer-workflow "$repo/.github/workflows/sol-bundle.yml"
  mkdir "$work/app"
  tar -xf "$work/$bundle" -C "$work/app"
  sol app install "$work/app"
  sol do git.list --json >/dev/null
  echo "Gitbox 0.3.0 installed. Open it with sol open git."
)
install_gitbox </dev/null
