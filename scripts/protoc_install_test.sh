#!/bin/sh
# Tests for scripts/protoc_install.sh. The installer is driven with a mock
# curl, uname and SHA256 helper plus a fixture zip, so these tests never use
# the network or the real protoc release.
#
# Run with: make test-protoc-install

set -eu

scripts_dir=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
installer="$scripts_dir/protoc_install.sh"
work=$(mktemp -d "${TMPDIR:-/tmp}/panemux-protoc-install-test.XXXXXX") || exit 1
trap 'rm -r "$work"' EXIT HUP INT TERM

version=37.1
pinned_hash=46f17ec11a31c78aee697c1e588924b8a3c85d72ffbd10690f6b617a331e4bd8
asset=protoc-$version-linux-x86_64.zip
dest="$work/repo/.cache/tools/protoc/$version"
trace="$work/curl-trace"
served_hash_file="$work/served-archive-hash"
mkdir -p "$work/repo" "$work/mock"
: > "$trace"

cat > "$work/makezip.go" <<'GO'
package main

import (
	"archive/zip"
	"fmt"
	"os"
)

func add(zw *zip.Writer, name string, mode os.FileMode, body string) error {
	header := &zip.FileHeader{Name: name, Method: zip.Deflate}
	header.SetMode(mode)
	writer, err := zw.CreateHeader(header)
	if err != nil {
		return err
	}
	_, err = writer.Write([]byte(body))
	return err
}

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: makezip <output> <complete|missing-include|symlink-compiler>")
		os.Exit(2)
	}
	out, err := os.Create(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	zw := zip.NewWriter(out)
	compiler := "#!/bin/sh\nprintf 'libprotoc %s\\n' \"${PROTOC_TEST_BINARY_VERSION:-37.1}\"\n"
	if os.Args[2] == "symlink-compiler" {
		err = add(zw, "bin/protoc", os.ModeSymlink|0777, "real-protoc")
	} else {
		err = add(zw, "bin/protoc", 0755, compiler)
	}
	if err == nil && os.Args[2] != "missing-include" {
		err = add(zw, "include/google/protobuf/timestamp.proto", 0644, "syntax = \"proto3\";\n")
	}
	if closeErr := zw.Close(); err == nil {
		err = closeErr
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
GO
go build -o "$work/makezip" "$work/makezip.go"
"$work/makezip" "$work/archive.zip" complete

if command -v sha256sum >/dev/null 2>&1; then
	real_sha256=$(command -v sha256sum)
	real_is_shasum=0
else
	real_sha256=$(command -v shasum) || {
		echo 'protoc install tests: neither sha256sum nor shasum is available' >&2
		exit 1
	}
	real_is_shasum=1
fi

cat > "$work/mock/real-sha256" <<'MOCK'
#!/bin/sh
if [ "$PROTOC_TEST_REAL_IS_SHASUM" = 1 ]; then
	exec "$PROTOC_TEST_REAL_SHA256" -a 256 "$@"
fi
exec "$PROTOC_TEST_REAL_SHA256" "$@"
MOCK
cat > "$work/mock/sha256sum" <<'MOCK'
#!/bin/sh
for file do
	:
done
actual=$("$PROTOC_TEST_MOCK_DIR/real-sha256" "$file" | awk '{print $1}')
served=$(cat "$PROTOC_TEST_SERVED_HASH_FILE" 2>/dev/null || printf '%s\n' missing)
if [ "$actual" = "$served" ]; then
	printf '%s  %s\n' "$PROTOC_TEST_PINNED_HASH" "$file"
else
	printf '%s  %s\n' "$actual" "$file"
fi
MOCK
cat > "$work/mock/uname" <<'MOCK'
#!/bin/sh
case "$1" in
-s) printf '%s\n' "${PROTOC_TEST_SYSTEM:-Linux}" ;;
-m) printf '%s\n' "${PROTOC_TEST_ARCH:-x86_64}" ;;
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
printf '%s\n' "$url" >> "$PROTOC_TEST_TRACE"
[ "${PROTOC_TEST_DOWNLOAD_FAIL:-0}" = 0 ] || exit 22
case "$url" in
*/protoc-37.1-linux-x86_64.zip) ;;
*) exit 23 ;;
esac
sleep "${PROTOC_TEST_DELAY:-0}"
cp "$PROTOC_TEST_ARCHIVE" "$out"
"$PROTOC_TEST_MOCK_DIR/real-sha256" "$out" | awk '{print $1}' > "$PROTOC_TEST_SERVED_HASH_FILE"
[ "${PROTOC_TEST_TAMPER:-0}" = 0 ] || printf '%s\n' tampered >> "$out"
MOCK
chmod +x "$work/mock/"*

PATH="$work/mock:$PATH"
PROTOC_TEST_TRACE=$trace
PROTOC_TEST_ARCHIVE="$work/archive.zip"
PROTOC_TEST_SERVED_HASH_FILE=$served_hash_file
PROTOC_TEST_PINNED_HASH=$pinned_hash
PROTOC_TEST_MOCK_DIR="$work/mock"
PROTOC_TEST_REAL_SHA256=$real_sha256
PROTOC_TEST_REAL_IS_SHASUM=$real_is_shasum
export PATH PROTOC_TEST_TRACE PROTOC_TEST_ARCHIVE PROTOC_TEST_SERVED_HASH_FILE \
	PROTOC_TEST_PINNED_HASH PROTOC_TEST_MOCK_DIR PROTOC_TEST_REAL_SHA256 PROTOC_TEST_REAL_IS_SHASUM
unset PROTOC_TEST_DOWNLOAD_FAIL PROTOC_TEST_TAMPER PROTOC_TEST_DELAY \
	PROTOC_TEST_BINARY_VERSION PROTOC_TEST_SYSTEM PROTOC_TEST_ARCH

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
	"$dest/bin/protoc" --version | awk 'NR == 1 { print $2 }'
}

if sh "$installer" v37.1 "$dest" > "$work/invalid-pin.out" 2>&1; then
	fail "a version with a v prefix passed"
fi
grep -q 'exact X.Y\[.Z\] pin' "$work/invalid-pin.out" || fail "invalid pin failed without its diagnostic"
[ ! -s "$trace" ] || fail "invalid pin used the network"
echo 'ok only exact X.Y[.Z] pins are accepted'

run_install > "$work/install.out" 2>&1 || fail "first install failed: $(cat "$work/install.out")"
[ -x "$dest/bin/protoc" ] || fail "first install did not publish an executable compiler"
[ -f "$dest/include/google/protobuf/timestamp.proto" ] || fail "first install did not publish the well-known-type includes"
[ "$(installed_version)" = "$version" ] || fail "installed compiler does not report $version"
expected=https://github.com/protocolbuffers/protobuf/releases/download/v37.1/protoc-37.1-linux-x86_64.zip
[ "$(cat "$trace")" = "$expected" ] || fail "installer did not fetch exactly the official archive: $(cat "$trace")"
echo 'ok verified official archive installs in the checkout'

PROTOC_TEST_DOWNLOAD_FAIL=1
export PROTOC_TEST_DOWNLOAD_FAIL
run_install > "$work/reuse.out" 2>&1 || fail "cached install was not reused offline: $(cat "$work/reuse.out")"
[ "$(wc -l < "$trace" | tr -d ' ')" = 1 ] || fail "cached install used the network"
unset PROTOC_TEST_DOWNLOAD_FAIL
echo 'ok exact cached compiler is reused offline'

reset_cache
mkdir -p "$dest/bin"
printf '%s\n' '#!/bin/sh' 'echo nonsense' > "$dest/bin/protoc"
chmod +x "$dest/bin/protoc"
before=$(cat "$dest/bin/protoc")
if run_install > "$work/corrupt.out" 2>&1; then
	fail "a partial or corrupt destination was overwritten instead of failing closed"
fi
[ "$(cat "$dest/bin/protoc")" = "$before" ] || fail "partial or corrupt destination changed"
grep -q 'partial or corrupt destination' "$work/corrupt.out" || fail "corrupt destination failed without its diagnostic"
echo 'ok a partial or corrupt destination fails closed and is left untouched'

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
"$work/makezip" "$work/archive-symlink.zip" symlink-compiler
PROTOC_TEST_ARCHIVE="$work/archive-symlink.zip"
export PROTOC_TEST_ARCHIVE
if run_install > "$work/archive-symlink.out" 2>&1; then
	fail "an archive whose compiler is a symlink passed"
fi
if [ -e "$dest" ] || [ -L "$dest" ]; then
	fail "an archive compiler symlink published a destination"
fi
grep -q 'contains a symlink' "$work/archive-symlink.out" || fail "archive compiler symlink failed without its diagnostic"
PROTOC_TEST_ARCHIVE="$work/archive.zip"
export PROTOC_TEST_ARCHIVE
echo 'ok an archive compiler symlink fails closed without publishing'

reset_cache
"$work/makezip" "$work/archive-missing-include.zip" missing-include
PROTOC_TEST_ARCHIVE="$work/archive-missing-include.zip"
export PROTOC_TEST_ARCHIVE
if run_install > "$work/missing-include.out" 2>&1; then
	fail "an archive without the well-known-type includes passed"
fi
[ ! -e "$dest" ] || fail "an archive without includes published a destination"
grep -q 'lacks the well-known-type includes' "$work/missing-include.out" || fail "missing includes failed without its diagnostic"
PROTOC_TEST_ARCHIVE="$work/archive.zip"
export PROTOC_TEST_ARCHIVE
echo 'ok an archive without the well-known-type includes fails closed without publishing'

for mode in tampered-archive wrong-compiler-version; do
	reset_cache
	: > "$trace"
	unset PROTOC_TEST_TAMPER PROTOC_TEST_BINARY_VERSION
	case "$mode" in
	tampered-archive) PROTOC_TEST_TAMPER=1 ;;
	wrong-compiler-version) PROTOC_TEST_BINARY_VERSION=37.0 ;;
	esac
	export PROTOC_TEST_TAMPER PROTOC_TEST_BINARY_VERSION
	if run_install > "$work/$mode.out" 2>&1; then
		fail "$mode passed"
	fi
	[ ! -e "$dest" ] || fail "$mode published a compiler"
	echo "ok $mode fails closed without publishing"
done
unset PROTOC_TEST_TAMPER PROTOC_TEST_BINARY_VERSION

reset_cache
: > "$trace"
PROTOC_TEST_SYSTEM=Windows_NT
export PROTOC_TEST_SYSTEM
if run_install > "$work/platform.out" 2>&1; then
	fail "unsupported platform passed"
fi
[ ! -s "$trace" ] || fail "unsupported platform used the network"
PROTOC_TEST_SYSTEM=Linux
PROTOC_TEST_ARCH=unknown
export PROTOC_TEST_SYSTEM PROTOC_TEST_ARCH
if run_install > "$work/arch.out" 2>&1; then
	fail "unsupported architecture passed"
fi
[ ! -s "$trace" ] || fail "unsupported architecture used the network"
unset PROTOC_TEST_SYSTEM PROTOC_TEST_ARCH
echo 'ok only allowlisted OS/architecture pairs download'

reset_cache
: > "$trace"
PROTOC_TEST_DELAY=1
export PROTOC_TEST_DELAY
run_install > "$work/one.out" 2>&1 & one=$!
run_install > "$work/two.out" 2>&1 & two=$!
wait "$one" || fail "first concurrent installer failed: $(cat "$work/one.out")"
wait "$two" || fail "second concurrent installer failed: $(cat "$work/two.out")"
[ "$(wc -l < "$trace" | tr -d ' ')" = 1 ] || fail "concurrent installers downloaded more than once"
[ "$(installed_version)" = "$version" ] || fail "concurrent installers published the wrong version"
unset PROTOC_TEST_DELAY
echo 'ok concurrent installers share the lock and publish one complete compiler'

echo 'protoc install tests: all checks passed'
