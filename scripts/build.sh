#!/bin/sh
# Builds release archives and their checksums into dist/. Usage: scripts/build.sh v1.2.3
set -eu
version=${1:?usage: scripts/build.sh VERSION}
cd "$(dirname "$0")/.."
rm -rf dist
mkdir dist
# The npm package holds every build, so that installing it runs and downloads nothing else.
mkdir -p dist/npm/bin
sed "s/\"version\": \".*\"/\"version\": \"${version#v}\"/" npm/package.json >dist/npm/package.json
cp npm/git-trace.js npm/setup.js README.md LICENSE dist/npm/
for target in darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 windows/amd64 windows/arm64; do
	os=${target%/*} arch=${target#*/}
	name=git-trace
	[ "$os" = windows ] && name=git-trace.exe
	dir=dist/$os-$arch
	mkdir "$dir"
	CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$dir/$name" ./cmd/git-trace
	tar -czf "dist/git-trace_${os}_$arch.tar.gz" -C "$dir" "$name"
	mv "$dir" dist/npm/bin/
done
if command -v npm >/dev/null; then
	(cd dist && npm pack --silent ./npm)
fi
# A released installer fetches its own release, even if a newer one comes out while it runs.
sed "s/^version=\${TRACE_VERSION:-}/version=\${TRACE_VERSION:-$version}/" install.sh >dist/install.sh
# The plugin for directories that take a ZIP.
if command -v zip >/dev/null; then
	zip -qX dist/git-trace-plugin.zip plugin.json README.md LICENSE SECURITY.md skills/trace/SKILL.md assets/icon.svg
fi
cd dist
if command -v sha256sum >/dev/null; then sha256sum ./*.tar.gz; else shasum -a 256 ./*.tar.gz; fi | sed 's# \./# #' >checksums.txt
cat checksums.txt
