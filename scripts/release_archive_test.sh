#!/usr/bin/env bash
set -euo pipefail

root=$(cd -- "$(dirname -- "$0")/.." && pwd)
helper="$root/scripts/release-archive.sh"
tmp=$(mktemp -d)

cleanup_fixture() {
  local cleanup_failed=0
  local file
  for file in \
    "$tmp/release.tar.gz" "$tmp/release.tar.gz.sha256" \
    "$tmp/release.zip" "$tmp/release.zip.sha256" \
    "$tmp/corrupt.tar.gz" "$tmp/corrupt.tar.gz.sha256" \
    "$tmp/missing.tar.gz" "$tmp/missing.tar.gz.sha256" \
    "$tmp/malformed.tar.gz" "$tmp/malformed.tar.gz.sha256" \
    "$tmp/wrong.tar.gz" "$tmp/wrong.tar.gz.sha256" \
    "$tmp/bad-members.tar.gz" "$tmp/bad-members.tar.gz.sha256" \
    "$tmp/preserve" "$tmp/never-created" \
    "$tmp/extracted/rhizome-mcp" "$tmp/extracted/rhizome-mcp.exe" \
    "$tmp/tar-src/rhizome-mcp" "$tmp/zip-src/rhizome-mcp.exe" \
    "$tmp/bad-src/extra.txt" "$tmp/bad-src/rhizome-mcp" \
    "$tmp/vsix-test.vsix" "$tmp/vsix-test.vsix.sha256"; do
    if [ -e "$file" ] || [ -L "$file" ]; then
      if ! rm -f -- "$file"; then
        echo "Cleanup failed for $file" >&2
        cleanup_failed=1
      fi
    fi
  done
  local dir
  for dir in "$tmp/extracted" "$tmp/tar-src" "$tmp/zip-src" "$tmp/bad-src" "$tmp"; do
    if [ -d "$dir" ]; then
      if ! rmdir -- "$dir" 2>/dev/null; then
        echo "Cleanup failed to remove directory $dir" >&2
        cleanup_failed=1
      fi
    fi
  done
  if [ "$cleanup_failed" -ne 0 ]; then
    return 1
  fi
}
trap cleanup_fixture EXIT

fail() {
  echo "release archive test failed: $*" >&2
  exit 1
}

expect_fail() {
  local name=$1
  shift
  if "$@" >/dev/null 2>&1; then
    fail "$name unexpectedly passed"
  fi
}

mkdir -p "$tmp/tar-src"
printf '#!/usr/bin/env bash\nprintf "fixture-ok\\n"\n' > "$tmp/tar-src/rhizome-mcp"
chmod 0755 "$tmp/tar-src/rhizome-mcp"
tar -czf "$tmp/release.tar.gz" -C "$tmp/tar-src" rhizome-mcp
if command -v sha256sum >/dev/null 2>&1; then
  sha256sum "$tmp/release.tar.gz" > "$tmp/release.tar.gz.sha256"
else
  shasum -a 256 "$tmp/release.tar.gz" > "$tmp/release.tar.gz.sha256"
fi
"$helper" verify "$tmp/release.tar.gz"
"$helper" extract "$tmp/release.tar.gz" "$tmp/extracted/rhizome-mcp" rhizome-mcp
cmp -s "$tmp/tar-src/rhizome-mcp" "$tmp/extracted/rhizome-mcp" || fail "tar extraction mismatch"
chmod 0755 "$tmp/extracted/rhizome-mcp"
[ "$("$tmp/extracted/rhizome-mcp")" = "fixture-ok" ] || fail "staged executable fixture did not run"

mkdir -p "$tmp/zip-src"
printf 'zip fixture executable\n' > "$tmp/zip-src/rhizome-mcp.exe"
(cd "$tmp/zip-src" && zip -q "$tmp/release.zip" rhizome-mcp.exe)
if command -v sha256sum >/dev/null 2>&1; then
  sha256sum "$tmp/release.zip" > "$tmp/release.zip.sha256"
else
  shasum -a 256 "$tmp/release.zip" > "$tmp/release.zip.sha256"
fi
"$helper" verify "$tmp/release.zip"
"$helper" extract "$tmp/release.zip" "$tmp/extracted/rhizome-mcp.exe" rhizome-mcp.exe
cmp -s "$tmp/zip-src/rhizome-mcp.exe" "$tmp/extracted/rhizome-mcp.exe" || fail "zip extraction mismatch"

cp "$tmp/release.tar.gz" "$tmp/corrupt.tar.gz"
cp "$tmp/release.tar.gz.sha256" "$tmp/corrupt.tar.gz.sha256"
printf 'corruption' >> "$tmp/corrupt.tar.gz"
expect_fail "corrupt archive" "$helper" verify "$tmp/corrupt.tar.gz"

cp "$tmp/release.tar.gz" "$tmp/missing.tar.gz"
expect_fail "missing sidecar" "$helper" verify "$tmp/missing.tar.gz"

cp "$tmp/release.tar.gz" "$tmp/malformed.tar.gz"
printf 'not-a-digest\n' > "$tmp/malformed.tar.gz.sha256"
expect_fail "malformed sidecar" "$helper" verify "$tmp/malformed.tar.gz"

cp "$tmp/release.tar.gz" "$tmp/wrong.tar.gz"
printf '0000000000000000000000000000000000000000000000000000000000000000\n' > "$tmp/wrong.tar.gz.sha256"
expect_fail "wrong digest" "$helper" verify "$tmp/wrong.tar.gz"
printf 'preserve-me\n' > "$tmp/preserve"
expect_fail "wrong digest extraction" "$helper" extract "$tmp/wrong.tar.gz" "$tmp/preserve" rhizome-mcp
[ "$(cat "$tmp/preserve")" = "preserve-me" ] || fail "failed verification replaced extraction destination"
expect_fail "missing sidecar extraction" "$helper" extract "$tmp/missing.tar.gz" "$tmp/never-created" rhizome-mcp
[ ! -e "$tmp/never-created" ] || fail "failed verification created extraction destination"

mkdir -p "$tmp/bad-src"
printf 'payload\n' > "$tmp/bad-src/extra.txt"
printf 'payload\n' > "$tmp/bad-src/rhizome-mcp"
(cd "$tmp/bad-src" && tar -czf "$tmp/bad-members.tar.gz" extra.txt rhizome-mcp)
if command -v sha256sum >/dev/null 2>&1; then
  sha256sum "$tmp/bad-members.tar.gz" > "$tmp/bad-members.tar.gz.sha256"
else
  shasum -a 256 "$tmp/bad-members.tar.gz" > "$tmp/bad-members.tar.gz.sha256"
fi
expect_fail "unexpected archive member" "$helper" extract "$tmp/bad-members.tar.gz" "$tmp/should-not-exist" rhizome-mcp

printf 'vsix fixture\n' > "$tmp/vsix-test.vsix"
expect_fail "VSIX missing sidecar" "$helper" verify "$tmp/vsix-test.vsix"
printf 'not-a-digest\n' > "$tmp/vsix-test.vsix.sha256"
expect_fail "VSIX malformed sidecar" "$helper" verify "$tmp/vsix-test.vsix"
printf '0000000000000000000000000000000000000000000000000000000000000000\n' > "$tmp/vsix-test.vsix.sha256"
expect_fail "VSIX mismatched digest" "$helper" verify "$tmp/vsix-test.vsix"

echo "Release archive offline fixture tests passed"
