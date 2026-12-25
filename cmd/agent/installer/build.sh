#!/bin/sh
# Builds the files that the control plane offers to game hosts:
# install.sh, one agent program for each processor type, and one bundle for each.
# Usage: ./build.sh <version> <output folder>
set -eu
[ $# = 2 ] || { echo "Usage: $0 <version> <output folder>" >&2; exit 2; }
version=$1
mkdir -p "$2"
out=$(cd "$2" && pwd)
cd "$(dirname "$0")"

script=$(sed "s|@VERSION@|$version|" install.sh.in)
for arch in amd64 arm64; do
	file=$out/craftmatrix-agent-linux-$arch
	CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags "-s -w -X craftmatrix/internal/agent/core.Version=$version" -o "$file" ..
	sum=$(sha256sum "$file" | cut -d ' ' -f 1)
	script=$(printf '%s\n' "$script" | sed "s|@SHA256_$(echo $arch | tr '[:lower:]' '[:upper:]')@|$sum|")
done
printf '%s\n' "$script" >"$out/install.sh"
chmod 755 "$out/install.sh"
for arch in amd64 arm64; do
	tar -C "$out" --sort=name --owner=0 --group=0 --numeric-owner --mtime=@0 -czf "$out/craftmatrix-install-$arch.tar.gz" install.sh "craftmatrix-agent-linux-$arch"
done
