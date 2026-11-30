#!/bin/sh
# Builds the wall's tools bundle for each release platform: the Node.js and
# srt that wall/tools.lock names, in build/tools/<os>_<arch>/agentbus-tools,
# which goreleaser puts in each tarball as libexec/agentbus-tools and the
# Homebrew formula installs. Each bundle is checked against its line in the
# lock, by the same function agentbus checks it with (go run ./tools/toolsum).
#
#   tools/pack-tools.sh          build the four bundles and check them (a release: goreleaser runs this)
#   tools/pack-tools.sh -print   build them and print their lock lines, to put in wall/tools.lock
#   tools/pack-tools.sh [-print] darwin_arm64 ...   only the platforms named
#
# Node.js is the official build from nodejs.org, checked by the sha256 in the
# lock, and only bin/node and LICENSE are taken, unchanged. srt is npm ci of
# packaging/srt, run with the downloaded Node.js of this machine, with no
# install scripts and no bin links. Downloads are kept in build/tools-cache
# (AGENTBUS_TOOLS_CACHE). It needs curl, tar, go, and shasum or sha256sum.
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
lock="$root/wall/tools.lock"
out="$root/build/tools"
cache=${AGENTBUS_TOOLS_CACHE:-$root/build/tools-cache}
platforms="darwin_arm64 darwin_amd64 linux_arm64 linux_amd64"

print=no
if [ "${1:-}" = -print ]; then
	print=yes
	shift
fi
if [ $# -gt 0 ]; then
	for p in "$@"; do
		case " $platforms " in
		*" $p "*) ;;
		*)
			echo "usage: tools/pack-tools.sh [-print] [$platforms]" >&2
			exit 2
			;;
		esac
	done
	platforms="$*"
fi

fail() {
	echo "pack-tools: $*" >&2
	exit 1
}

sha256() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{ print $1 }'
	else
		shasum -a 256 "$1" | awk '{ print $1 }'
	fi
}

node_version=$(awk '$1 == "node" { print $2 }' "$lock")
[ -n "$node_version" ] || fail "no node line in $lock"

# node_name is nodejs.org's folder name for platform $1.
node_name() {
	os=${1%_*}
	arch=${1#*_}
	[ "$arch" = amd64 ] && arch=x64
	echo "node-v$node_version-$os-$arch"
}

# fetch downloads platform $1's Node.js into the cache, checked, and prints
# its path.
fetch() {
	file="$(node_name "$1").tar.gz"
	want=$(awk -v f="$file" '$1 == "source" && $2 == f { print $3 }' "$lock")
	[ -n "$want" ] || fail "$file has no source line in $lock"
	if [ ! -f "$cache/$file" ]; then
		mkdir -p "$cache"
		curl -fsSL -o "$cache/$file.part" "https://nodejs.org/dist/v$node_version/$file" ||
			fail "could not download https://nodejs.org/dist/v$node_version/$file"
		mv "$cache/$file.part" "$cache/$file"
	fi
	[ "$(sha256 "$cache/$file")" = "$want" ] || fail "$cache/$file does not match its sha256 in $lock"
	echo "$cache/$file"
}

umask 022
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

case "$(uname -s)_$(uname -m)" in
Darwin_arm64) host=darwin_arm64 ;;
Darwin_x86_64) host=darwin_amd64 ;;
Linux_aarch64 | Linux_arm64) host=linux_arm64 ;;
Linux_x86_64) host=linux_amd64 ;;
*) fail "cannot build on $(uname -s) $(uname -m)" ;;
esac

# srt, once: its packages are the same on every platform (its seccomp helper
# ships for both Linux arches inside the package).
echo "pack-tools: srt from packaging/srt, with Node.js $node_version"
tar -xzf "$(fetch "$host")" -C "$tmp"
hostnode="$tmp/$(node_name "$host")"
mkdir "$tmp/srt"
cp "$root/packaging/srt/package.json" "$root/packaging/srt/package-lock.json" "$tmp/srt/"
(cd "$tmp/srt" && PATH="$hostnode/bin:$PATH" "$hostnode/bin/node" "$hostnode/lib/node_modules/npm/bin/npm-cli.js" \
	ci --no-audit --no-fund --no-update-notifier --ignore-scripts --no-bin-links --omit=dev --cache "$tmp/npm-cache" >/dev/null) ||
	fail "npm ci in packaging/srt failed"

for p in $platforms; do
	d="$out/$p/agentbus-tools"
	rm -rf "$out/$p"
	mkdir -p "$d/node/bin" "$tmp/$p"
	name=$(node_name "$p")
	tar -xzf "$(fetch "$p")" -C "$tmp/$p" "$name/bin/node" "$name/LICENSE"
	cp "$tmp/$p/$name/bin/node" "$d/node/bin/node"
	cp "$tmp/$p/$name/LICENSE" "$d/node/LICENSE"
	cp -R "$tmp/srt" "$d/srt"
	sum=$(cd "$root" && go run ./tools/toolsum "$d")
	if [ "$print" = yes ]; then
		echo "$p $sum"
		continue
	fi
	want=$(awk -v p="$p" '$1 == p { print $2 }' "$lock")
	[ -n "$want" ] || fail "$p has no line in $lock; run tools/pack-tools.sh -print"
	[ "$sum" = "$want" ] || fail "the $p bundle is $sum, but $lock says $want"
	echo "pack-tools: $p bundle $sum, as the lock says"
done
