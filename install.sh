#!/bin/sh
# Installs or upgrades git-trace and its agent skill.
#   TRACE_VERSION=v1.2.3   install a specific release instead of the latest
#   TRACE_BIN=DIR          install somewhere other than ~/.local/bin
set -eu

repo=https://github.com/keeptrace/trace
bin=${TRACE_BIN:-$HOME/.local/bin}
version=${TRACE_VERSION:-}
if [ -n "$version" ]; then
	url=$repo/releases/download/$version
else
	url=$repo/releases/latest/download
fi
url=${TRACE_URL:-$url}

fail() {
	echo "install: $*" >&2
	exit 1
}

command -v git >/dev/null || fail "git is required"
exe=git-trace
case $(uname -s) in
Darwin) os=darwin ;;
Linux) os=linux ;;
MINGW* | MSYS* | CYGWIN*) os=windows exe=git-trace.exe ;;
*) fail "no build for $(uname -s)" ;;
esac
case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
*) fail "no build for $(uname -m)" ;;
esac

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
file=git-trace_${os}_$arch.tar.gz
for f in "$file" checksums.txt; do
	if command -v curl >/dev/null; then
		curl -fsSL "$url/$f" -o "$tmp/$f"
	else
		wget -q "$url/$f" -O "$tmp/$f"
	fi || fail "could not download $url/$f"
done

want=$(awk -v f="$file" '$2 == f || $2 == "*" f { print $1 }' "$tmp/checksums.txt")
if command -v sha256sum >/dev/null; then
	got=$(sha256sum "$tmp/$file")
else
	got=$(shasum -a 256 "$tmp/$file")
fi
[ -n "$want" ] && [ "$want" = "${got%% *}" ] || fail "the checksum of $file does not match"

tar -xzf "$tmp/$file" -C "$tmp"
mkdir -p "$bin"
# Replacing the file in one step also works while the old version is running.
mv "$tmp/$exe" "$bin/$exe.new"
chmod 755 "$bin/$exe.new"
mv -f "$bin/$exe.new" "$bin/$exe"
"$bin/$exe" version
"$bin/$exe" install
