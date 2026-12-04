#!/bin/sh
set -eu

version=$(tr -d '\r\n' < VERSION)
release_dir=build/release
mkdir -p "$release_dir"
for arch in amd64 arm64; do
	if [ -e "$release_dir/cfpanel-linux-$arch.zip" ]; then
		echo "$release_dir/cfpanel-linux-$arch.zip already exists; move it aside before packaging" >&2
		exit 1
	fi
done
if [ -e "$release_dir/SHA256SUMS" ]; then
	echo "$release_dir/SHA256SUMS already exists; move it aside before packaging" >&2
	exit 1
fi

npm --prefix web ci
npm --prefix web run typecheck
npm --prefix web run build

for arch in amd64 arm64; do
	output="build/cfpanel-linux-$arch"
	CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$output" ./cmd/cfpanel
	go run ./scripts/package -binary "$output" -version "$version" -target "linux-$arch" -output "$release_dir/cfpanel-linux-$arch.zip"
done

cd "$release_dir"
set -C
sha256sum cfpanel-linux-*.zip > SHA256SUMS
