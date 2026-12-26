#!/bin/sh
# Tests for scripts/golangci_lint_install.sh. The installer is driven with a
# mock curl and a fixture archive, so these tests never use the network or the
# real golangci-lint release.
#
# Run with: make test-golangci-lint-install

set -eu

scripts_dir=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
installer="$scripts_dir/golangci_lint_install.sh"
work=$(mktemp -d "${TMPDIR:-/tmp}/panemux-golangci-install-test.XXXXXX") || exit 1
trap 'rm -r "$work"' EXIT HUP INT TERM

version=v2.16.0
release=2.16.0
asset=golangci-lint-$release-linux-amd64
dest="$work/repo/.cache/tools/golangci-lint/golangci-lint"
trace="$work/curl-trace"
mkdir -p "$work/repo" "$work/mock" "$work/archive/$asset"
: > "$trace"

cat > "$work/archive/$asset/golangci-lint" <<'MOCK'
#!/bin/sh
printf 'golangci-lint has version %s built with test\n' "${GLCI_TEST_BINARY_VERSION:-2.16.0}"
MOCK
chmod +x "$work/archive/$asset/golangci-lint"
tar -czf "$work/archive.tar.gz" -C "$work/archive" "$asset"

cat > "$work/mock/uname" <<'MOCK'
#!/bin/sh
case "$1" in
-s) printf '%s\n' "${GLCI_TEST_SYSTEM:-Linux}" ;;
-m) printf '%s\n' "${GLCI_TEST_ARCH:-x86_64}" ;;
*) exit 1 ;;
esac
MOCK
cat > "$work/mock/curl" <<'MOCK'
#!/bin/sh
url='' out=''
while [ "$#" -gt 0 ]; do
	case "$1" in
	-o) out=$2; shift 2 ;;
	https:*) url=$1; shift ;;
	*) shift ;;
	esac
done
printf '%s\n' "$url" >> "$GLCI_TEST_TRACE"
[ "${GLCI_TEST_DOWNLOAD_FAIL:-0}" = 0 ] || exit 22
case "$url" in
*/golangci-lint-2.16.0-checksums.txt)
	if [ "${GLCI_TEST_CORRUPT_CHECKSUMS:-0}" = 1 ]; then
		printf '%s\n' 'not a checksum' > "$out"
	else
		if command -v sha256sum >/dev/null 2>&1; then
			hash=$(sha256sum "$GLCI_TEST_ARCHIVE" | awk '{print $1}')
		else
			hash=$(shasum -a 256 "$GLCI_TEST_ARCHIVE" | awk '{print $1}')
		fi
		printf '%s  golangci-lint-2.16.0-linux-amd64.tar.gz\n' "$hash" > "$out"
	fi
	;;
*/golangci-lint-2.16.0-linux-amd64.tar.gz)
	sleep "${GLCI_TEST_DELAY:-0}"
	cp "$GLCI_TEST_ARCHIVE" "$out"
	[ "${GLCI_TEST_TAMPER:-0}" = 0 ] || printf '%s\n' tampered >> "$out"
	;;
*) exit 23 ;;
esac
MOCK
chmod +x "$work/mock/"*

PATH="$work/mock:$PATH"
GLCI_TEST_TRACE=$trace
GLCI_TEST_ARCHIVE="$work/archive.tar.gz"
export PATH GLCI_TEST_TRACE GLCI_TEST_ARCHIVE
unset GLCI_TEST_DOWNLOAD_FAIL GLCI_TEST_CORRUPT_CHECKSUMS GLCI_TEST_TAMPER \
	GLCI_TEST_DELAY GLCI_TEST_BINARY_VERSION GLCI_TEST_SYSTEM GLCI_TEST_ARCH

fail() {
	echo "FAIL: $1" >&2
	exit 1
}

reset_cache() {
	if [ -d "$work/repo/.cache" ]; then
		chmod -R u+w "$work/repo/.cache" 2>/dev/null || true
		rm -r "$work/repo/.cache"
	fi
}

run_install() {
	sh "$installer" "$version" "$dest"
}

installed_version() {
	"$dest" --version | awk 'NR == 1 { print $4 }'
}

if sh "$installer" 2.16.0 "$dest" > "$work/invalid-pin.out" 2>&1; then
	fail "a version without the v prefix passed"
fi
grep -q 'exact vX.Y.Z pin' "$work/invalid-pin.out" || fail "invalid pin failed without its diagnostic"
[ ! -s "$trace" ] || fail "invalid pin used the network"
echo 'ok only exact vX.Y.Z pins are accepted'

run_install > "$work/install.out" 2>&1 || fail "first install failed: $(cat "$work/install.out")"
[ -x "$dest" ] || fail "first install did not publish an executable"
[ "$(installed_version)" = "$release" ] || fail "installed binary does not report $release"
expected_base=https://github.com/golangci/golangci-lint/releases/download/v2.16.0
expected_trace="$expected_base/golangci-lint-2.16.0-checksums.txt
$expected_base/golangci-lint-2.16.0-linux-amd64.tar.gz"
[ "$(cat "$trace")" = "$expected_trace" ] || fail "installer did not fetch exactly the official checksums then archive: $(cat "$trace")"
echo 'ok verified official archive installs in the checkout'

GLCI_TEST_DOWNLOAD_FAIL=1
export GLCI_TEST_DOWNLOAD_FAIL
run_install > "$work/reuse.out" 2>&1 || fail "cached install was not reused offline: $(cat "$work/reuse.out")"
[ "$(wc -l < "$trace" | tr -d ' ')" = 2 ] || fail "cached install used the network"
echo 'ok exact cached binary is reused offline'

reset_cache
mkdir -p "$(dirname -- "$dest")"
cat > "$dest" <<'MOCK'
#!/bin/sh
printf '%s\n' 'golangci-lint has version 2.15.0 built with test'
MOCK
chmod +x "$dest"
unset GLCI_TEST_DOWNLOAD_FAIL
run_install > "$work/replace.out" 2>&1 || fail "valid old binary was not replaced: $(cat "$work/replace.out")"
[ "$(installed_version)" = "$release" ] || fail "replacement did not install $release"
echo 'ok runnable old version is replaced with the pin'

reset_cache
mkdir -p "$(dirname -- "$dest")"
printf '%s\n' '#!/bin/sh' 'echo nonsense' > "$dest"
chmod +x "$dest"
before=$(cat "$dest")
if run_install > "$work/corrupt.out" 2>&1; then
	fail "corrupt installed binary was overwritten instead of failing closed"
fi
[ "$(cat "$dest")" = "$before" ] || fail "corrupt installed binary changed"
grep -q 'does not start with a parseable version' "$work/corrupt.out" || fail "corrupt install failed without its diagnostic"
echo 'ok corrupt installed binary fails closed and is left untouched'

reset_cache
mkdir -p "$(dirname -- "$dest")"
printf '%s\n' target > "$work/symlink-target"
ln -s "$work/symlink-target" "$dest"
if run_install > "$work/symlink.out" 2>&1; then
	fail "a symlink at the destination passed"
fi
[ -L "$dest" ] || fail "the destination symlink was replaced"
grep -q 'refusing symlink' "$work/symlink.out" || fail "symlink failed without its diagnostic"
echo 'ok a symlink at the destination fails closed'

reset_cache
mkdir -p "$work/archive-symlink/$asset"
cat > "$work/archive-symlink/$asset/real-binary" <<'MOCK'
#!/bin/sh
printf '%s\n' 'golangci-lint has version 2.16.0 built with test'
MOCK
chmod +x "$work/archive-symlink/$asset/real-binary"
ln -s real-binary "$work/archive-symlink/$asset/golangci-lint"
tar -czf "$work/archive-symlink.tar.gz" -C "$work/archive-symlink" "$asset"
GLCI_TEST_ARCHIVE="$work/archive-symlink.tar.gz"
export GLCI_TEST_ARCHIVE
if run_install > "$work/archive-symlink.out" 2>&1; then
	fail "an archive whose binary is a symlink passed"
fi
if [ -e "$dest" ] || [ -L "$dest" ]; then
	fail "an archive binary symlink published a destination"
fi
grep -q 'not a regular file' "$work/archive-symlink.out" || fail "archive binary symlink failed without its diagnostic"
GLCI_TEST_ARCHIVE="$work/archive.tar.gz"
export GLCI_TEST_ARCHIVE
echo 'ok an archive binary symlink fails closed without publishing'

reset_cache
mkdir -p "$(dirname -- "$dest")"
ln -s "$work/missing-golangci-lint-target" "$dest"
if run_install > "$work/dangling-symlink.out" 2>&1; then
	fail "a dangling symlink at the destination passed"
fi
[ -L "$dest" ] || fail "the dangling destination symlink was replaced"
grep -q 'refusing symlink' "$work/dangling-symlink.out" || fail "dangling symlink failed without its diagnostic"
echo 'ok a dangling symlink at the destination fails closed'

for mode in corrupt-checksums tampered-archive wrong-archive-version; do
	reset_cache
	: > "$trace"
	unset GLCI_TEST_CORRUPT_CHECKSUMS GLCI_TEST_TAMPER GLCI_TEST_BINARY_VERSION
	case "$mode" in
	corrupt-checksums) GLCI_TEST_CORRUPT_CHECKSUMS=1 ;;
	tampered-archive) GLCI_TEST_TAMPER=1 ;;
	wrong-archive-version) GLCI_TEST_BINARY_VERSION=2.15.0 ;;
	esac
	export GLCI_TEST_CORRUPT_CHECKSUMS GLCI_TEST_TAMPER GLCI_TEST_BINARY_VERSION
	if run_install > "$work/$mode.out" 2>&1; then
		fail "$mode passed"
	fi
	[ ! -e "$dest" ] || fail "$mode published a binary"
	echo "ok $mode fails closed without publishing"
done
unset GLCI_TEST_CORRUPT_CHECKSUMS GLCI_TEST_TAMPER GLCI_TEST_BINARY_VERSION

reset_cache
: > "$trace"
GLCI_TEST_SYSTEM=Windows_NT
export GLCI_TEST_SYSTEM
if run_install > "$work/platform.out" 2>&1; then
	fail "unsupported platform passed"
fi
[ ! -s "$trace" ] || fail "unsupported platform used the network"
GLCI_TEST_SYSTEM=Linux
GLCI_TEST_ARCH=unknown
export GLCI_TEST_SYSTEM GLCI_TEST_ARCH
if run_install > "$work/arch.out" 2>&1; then
	fail "unsupported architecture passed"
fi
[ ! -s "$trace" ] || fail "unsupported architecture used the network"
unset GLCI_TEST_SYSTEM GLCI_TEST_ARCH
echo 'ok only allowlisted OS/architecture pairs download'

reset_cache
: > "$trace"
GLCI_TEST_DELAY=1
export GLCI_TEST_DELAY
run_install > "$work/one.out" 2>&1 & one=$!
run_install > "$work/two.out" 2>&1 & two=$!
wait "$one" || fail "first concurrent installer failed: $(cat "$work/one.out")"
wait "$two" || fail "second concurrent installer failed: $(cat "$work/two.out")"
[ "$(wc -l < "$trace" | tr -d ' ')" = 2 ] || fail "concurrent installers downloaded more than once"
[ "$(installed_version)" = "$release" ] || fail "concurrent installers published the wrong version"
echo 'ok concurrent installers share the lock and publish one complete binary'

echo 'golangci-lint install tests: all checks passed'
