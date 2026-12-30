#!/bin/sh
# Installs the pinned protoc release into a versioned checkout-local directory.
#
# Usage: scripts/protoc_install.sh <X.Y[.Z]> <destination-directory>
#
# The destination is versioned by the caller, so publication is a single rename
# into a path that did not exist. The archive comes only from the official
# protocolbuffers/protobuf GitHub release over HTTPS and is checked against the
# release asset's pinned SHA256 before extraction. The extracted compiler and
# well-known-type includes must be regular non-symlink files, the compiler must
# start with the requested version, and a partial or corrupt destination fails
# closed for inspection rather than being overwritten.

set -eu

if [ "$#" -ne 2 ]; then
	echo "usage: $0 <X.Y[.Z]> <destination-directory>" >&2
	exit 2
fi

version=$1
destination=$2
if ! printf '%s\n' "$version" | awk -F. '
	(NF == 2 || NF == 3) {
		for (i = 1; i <= NF; i++) if ($i == "" || $i ~ /[^0-9]/) exit 1
		ok = 1
	}
	END { exit(ok ? 0 : 1) }
'; then
	echo "protoc install: version must be an exact X.Y[.Z] pin" >&2
	exit 1
fi

case "$(uname -s)" in
Darwin) os=osx ;;
Linux) os=linux ;;
*)
	echo "protoc install: unsupported platform; Windows uses WSL2" >&2
	exit 1
	;;
esac
case "$(uname -m):$os" in
x86_64:osx|amd64:osx|arm64:osx|aarch64:osx) asset="protoc-$version-osx-universal_binary.zip" ;;
x86_64:linux|amd64:linux) asset="protoc-$version-linux-x86_64.zip" ;;
arm64:linux|aarch64:linux) asset="protoc-$version-linux-aarch_64.zip" ;;
*)
	echo "protoc install: unsupported architecture" >&2
	exit 1
	;;
esac

# SHA256 digests published by GitHub for the v37.1 release assets. Keeping the
# digest beside the exact pin makes a silent server-side replacement fail closed.
case "$version:$asset" in
37.1:protoc-37.1-osx-universal_binary.zip)
	checksum=0dbf9dd5ff09718aff74085866efacea8b9ae96f529f6be077c5b34d339529f1 ;;
37.1:protoc-37.1-linux-x86_64.zip)
	checksum=46f17ec11a31c78aee697c1e588924b8a3c85d72ffbd10690f6b617a331e4bd8 ;;
37.1:protoc-37.1-linux-aarch_64.zip)
	checksum=9a7af4dd2e1fbfd72d84cf8c98733198d0aae28966871e57dca5e90236cc7462 ;;
*)
	echo "protoc install: no pinned SHA256 for $asset; update the verified digest with the version pin" >&2
	exit 1
	;;
esac

compiler=$destination/bin/protoc
well_known=$destination/include/google/protobuf/timestamp.proto

version_of() {
	out=$("$1" --version 2>/dev/null) || return 1
	printf '%s\n' "$out" | awk '
	NR == 1 && $1 == "libprotoc" && NF == 2 {
		print $2
		found = 1
	}
	END { if (!found) exit 1 }
	'
}

check_complete() {
	[ -d "$destination" ] || return 1
	[ ! -L "$destination" ] || return 1
	[ -f "$compiler" ] && [ ! -L "$compiler" ] && [ -x "$compiler" ] || return 1
	[ -f "$well_known" ] && [ ! -L "$well_known" ] || return 1
	[ "$(version_of "$compiler" 2>/dev/null)" = "$version" ]
}

if [ -L "$destination" ]; then
	echo "protoc install: refusing symlink at $destination" >&2
	exit 1
fi
if [ -e "$destination" ]; then
	if check_complete; then
		exit 0
	fi
	echo "protoc install: partial or corrupt destination at $destination; inspect it before retrying" >&2
	exit 1
fi

parent=$(dirname -- "$destination")
mkdir -p "$parent"
lock="$parent/.protoc-$version.lock"
attempts=0
while ! mkdir "$lock" 2>/dev/null; do
	if check_complete; then
		exit 0
	fi
	attempts=$((attempts + 1))
	if [ "$attempts" -ge 30 ]; then
		echo "protoc install: install lock unavailable; inspect $lock before retrying" >&2
		exit 1
	fi
	sleep 1
done

stage=''
trap '[ -z "$stage" ] || rm -r "$stage"; rmdir "$lock" 2>/dev/null || true' EXIT
trap 'exit 1' HUP INT TERM

stage=$(mktemp -d "$parent/.protoc-install.XXXXXX") || exit 1
# A waiter can acquire the lock only after another installer has finished and
# released it. Re-check inside the critical section: the pre-lock check above
# ran before the wait and is stale by then.
if check_complete; then
	exit 0
fi
if [ -e "$destination" ] || [ -L "$destination" ]; then
	echo "protoc install: partial or corrupt destination at $destination; inspect it before retrying" >&2
	exit 1
fi
base="https://github.com/protocolbuffers/protobuf/releases/download/v$version"
curl --proto '=https' --tlsv1.2 --fail --silent --show-error --location \
	--connect-timeout 15 --max-time 180 "$base/$asset" -o "$stage/protoc.zip"
if command -v sha256sum >/dev/null 2>&1; then
	actual=$(sha256sum "$stage/protoc.zip" | awk '{print $1}')
else
	actual=$(shasum -a 256 "$stage/protoc.zip" | awk '{print $1}')
fi
[ "$actual" = "$checksum" ] || {
	echo "protoc install: archive checksum mismatch" >&2
	exit 1
}

unzip -q "$stage/protoc.zip" -d "$stage/extract"
if [ -n "$(find "$stage/extract" -type l -print -quit)" ]; then
	echo "protoc install: official archive contains a symlink" >&2
	exit 1
fi
if [ ! -f "$stage/extract/bin/protoc" ] || [ ! -x "$stage/extract/bin/protoc" ]; then
	echo "protoc install: official archive compiler is not a regular executable file" >&2
	exit 1
fi
if [ ! -f "$stage/extract/include/google/protobuf/timestamp.proto" ]; then
	echo "protoc install: official archive lacks the well-known-type includes" >&2
	exit 1
fi
if ! downloaded=$(version_of "$stage/extract/bin/protoc"); then
	echo "protoc install: downloaded compiler does not start with a parseable version" >&2
	exit 1
fi
if [ "$downloaded" != "$version" ]; then
	echo "protoc install: downloaded compiler is $downloaded, not $version" >&2
	exit 1
fi

mkdir "$stage/publish"
mv "$stage/extract/bin" "$stage/publish/bin"
mv "$stage/extract/include" "$stage/publish/include"
if [ -e "$destination" ] || [ -L "$destination" ]; then
	echo "protoc install: destination appeared while installing; inspect it before retrying" >&2
	exit 1
fi
mv "$stage/publish" "$destination"
