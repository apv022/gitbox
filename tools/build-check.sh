#!/bin/bash
set -euo pipefail
tree=${1:?path to Sol checkout}
mkdir -p build
build=$(mktemp -d)
trap 'rm -rf "$build"' EXIT
git -C "$tree" archive b43c3b95e4664198ef3bd154842953b7fa28aba3 | tar -x -C "$build"
mkdir "$build/cmd/check-offer"
cp tools/check-offer.go.txt "$build/cmd/check-offer/main.go"
GOWORK=off go -C "$build" build -buildvcs=false -trimpath -o "$PWD/build/check-offer" ./cmd/check-offer
