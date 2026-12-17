#!/bin/sh
# Build a scratch image from trusted Linux Go tools and standard library only.
# Run from the Gitbox root on a disposable worker.
set -eu
export CGO_ENABLED=0 GOTOOLCHAIN=local GOPROXY=off GOWORK=off GOENV=off GOFLAGS=
test "$(go env GOOS)" = linux
stage=$(mktemp -d)
trap 'rm -rf -- "$stage"' EXIT
root=$stage/root
mkdir -p "$root/lib"
go build -buildvcs=false -trimpath -o "$root/worker" ./cmd/gitbox-test-worker
tools=$(go env GOTOOLDIR)
cp "$tools/compile" "$tools/link" "$root/"
go list -export -deps -f '{{if .Export}}{{.ImportPath}} {{.Export}}{{end}}' testing regexp strings > "$stage/stdlib"
while read -r pkg archive; do
    test -n "$pkg" || continue
    path="/lib/$(basename "$archive").a"
    cp "$archive" "$root$path"
    printf 'packagefile %s=%s\n' "$pkg" "$path"
done < "$stage/stdlib" > "$root/importcfg"
tar --mode='a+rX' -C "$root" -cf "$stage/image.tar" .
docker import "$stage/image.tar"
