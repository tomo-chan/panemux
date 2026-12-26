#!/bin/sh
# Installs the pinned golangci-lint release binary into this checkout.
#
# Usage: scripts/golangci_lint_install.sh <vX.Y.Z> <destination>
#
# Only macOS/Linux x64 and arm64 archives are accepted. Both the checksums
# file and archive come from the golangci-lint GitHub release over HTTPS; the
# archive's official SHA256 is verified before extraction, the extracted
# binary must be a regular non-symlink file and start with the requested
# version, and publication is an atomic rename within the destination
# directory. An existing runnable binary at the wrong version is replaced;
# any destination symlink, or an installed file that cannot start with a
# parseable version, is left untouched and fails closed for inspection.

set -eu

if [ "$#" -ne 2 ]; then
	echo "usage: $0 <vX.Y.Z> <destination>" >&2
	exit 2
fi

version=$1
destination=$2
if ! printf '%s\n' "$version" | awk '/^v[0-9]+\.[0-9]+\.[0-9]+$/ { ok=1 } END { exit(ok ? 0 : 1) }'; then
	echo "golangci-lint install: version must be an exact vX.Y.Z pin" >&2
	exit 1
fi
release=${version#v}

case "$(uname -s)" in
Darwin) os=darwin ;;
Linux) os=linux ;;
*)
	echo "golangci-lint install: unsupported platform; Windows uses WSL2" >&2
	exit 1
	;;
esac
case "$(uname -m)" in
x86_64|amd64) arch=amd64 ;;
arm64|aarch64) arch=arm64 ;;
*)
	echo "golangci-lint install: unsupported architecture" >&2
	exit 1
	;;
esac

asset="golangci-lint-$release-$os-$arch"
archive="$asset.tar.gz"
checksums="golangci-lint-$release-checksums.txt"
base="https://github.com/golangci/golangci-lint/releases/download/$version"

version_of() {
	out=$("$1" --version 2>/dev/null) || return 1
	printf '%s\n' "$out" | awk '
	NR == 1 && $1 == "golangci-lint" && $2 == "has" && $3 == "version" && NF >= 4 {
		print $4
		found = 1
	}
	END { if (!found) exit 1 }
	'
}

installed_state() { # destination; 0 prints a replaceable version, 1 absent, 2 unsafe
	if [ -L "$1" ]; then
		echo "golangci-lint install: refusing symlink at $1" >&2
		return 2
	fi
	[ -e "$1" ] || return 1
	if current=$(version_of "$1"); then
		printf '%s\n' "$current"
		return 0
	fi
	echo "golangci-lint install: existing binary at $1 does not start with a parseable version; inspect it before retrying" >&2
	return 2
}

# check_installed exits the script successfully when the exact pin is already
# present; otherwise it returns normally for an absent or runnable older binary
# and stops installation for a corrupt or unsafe one.
check_installed() {
	if current=$(installed_state "$destination"); then
		if [ "$current" = "$release" ]; then
			exit 0
		fi
		return 0
	else
		state=$?
		if [ "$state" -eq 2 ]; then
			exit 1
		fi
	fi
}

check_installed

install_dir=$(dirname -- "$destination")
mkdir -p "$install_dir"
lock="$install_dir.lock"
attempts=0
while ! mkdir "$lock" 2>/dev/null; do
	check_installed
	attempts=$((attempts + 1))
	if [ "$attempts" -ge 30 ]; then
		echo "golangci-lint install: install lock unavailable; inspect $lock before retrying" >&2
		exit 1
	fi
	sleep 1
done

stage=''
trap '[ -z "$stage" ] || rm -r "$stage"; rmdir "$lock"' EXIT
trap 'exit 1' HUP INT TERM

# Another installer may have completed while this one waited for the lock.
check_installed

stage=$(mktemp -d "$install_dir/.golangci-lint-install.XXXXXX") || exit 1
curl --proto '=https' --tlsv1.2 --fail --silent --show-error --location \
	--connect-timeout 15 --max-time 180 "$base/$checksums" -o "$stage/checksums"
checksum=$(awk -v name="$archive" '
$2 == name { if (seen++) exit 1; hash=$1 }
END {
	if (seen != 1 || length(hash) != 64 || hash !~ /^[0-9a-f]+$/) exit 1
	print hash
}
' "$stage/checksums") || {
	echo "golangci-lint install: missing or invalid official archive checksum" >&2
	exit 1
}

curl --proto '=https' --tlsv1.2 --fail --silent --show-error --location \
	--connect-timeout 15 --max-time 180 "$base/$archive" -o "$stage/archive.tar.gz"
if command -v sha256sum >/dev/null 2>&1; then
	actual=$(sha256sum "$stage/archive.tar.gz" | awk '{print $1}')
else
	actual=$(shasum -a 256 "$stage/archive.tar.gz" | awk '{print $1}')
fi
[ "$actual" = "$checksum" ] || {
	echo "golangci-lint install: archive checksum mismatch" >&2
	exit 1
}

tar -xzf "$stage/archive.tar.gz" -C "$stage"
binary="$stage/$asset/golangci-lint"
if [ ! -f "$binary" ] || [ -L "$binary" ]; then
	echo "golangci-lint install: official archive binary is not a regular file" >&2
	exit 1
fi
if [ ! -x "$binary" ]; then
	echo "golangci-lint install: official archive does not contain an executable binary" >&2
	exit 1
fi
if ! downloaded=$(version_of "$binary"); then
	echo "golangci-lint install: downloaded binary does not start with a parseable version" >&2
	exit 1
fi
if [ "$downloaded" != "$release" ]; then
	echo "golangci-lint install: downloaded binary is $downloaded, not $release" >&2
	exit 1
fi

mv "$binary" "$destination"
