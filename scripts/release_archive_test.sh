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
    "$tmp/corrupt.zip" "$tmp/corrupt.zip.sha256" \
    "$tmp/wrong.zip" "$tmp/wrong.zip.sha256" \
    "$tmp/multi.zip" "$tmp/multi.zip.sha256" \
    "$tmp/other-member.zip" "$tmp/other-member.zip.sha256" \
    "$tmp/traversal.zip" "$tmp/traversal.zip.sha256" \
    "$tmp/nested.zip" "$tmp/nested.zip.sha256" \
    "$tmp/preserve" "$tmp/preserve-zip" "$tmp/never-created" \
    "$tmp/extracted/rhizome-mcp" "$tmp/extracted/rhizome-mcp.exe" \
    "$tmp/extracted/win-rhizome-mcp.exe" "$tmp/extracted/bsdtar-rhizome-mcp.exe" \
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
  local subdir
  for subdir in "$tmp/no-unzip-bin" "$tmp/bsdtar-only-bin" "$tmp/winroot"; do
    if [ -d "$subdir" ]; then
      if ! rm -rf -- "$subdir"; then
        echo "Cleanup failed for $subdir" >&2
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

write_sidecar() {
  local archive=$1
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$archive" > "${archive}.sha256"
  else
    shasum -a 256 "$archive" > "${archive}.sha256"
  fi
}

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
printf 'MZ\000\001\r\nzip fixture executable\000\n' > "$tmp/zip-src/rhizome-mcp.exe"
(cd "$tmp/zip-src" && zip -q "$tmp/release.zip" rhizome-mcp.exe)
write_sidecar "$tmp/release.zip"
"$helper" verify "$tmp/release.zip"
"$helper" extract "$tmp/release.zip" "$tmp/extracted/rhizome-mcp.exe" rhizome-mcp.exe
cmp -s "$tmp/zip-src/rhizome-mcp.exe" "$tmp/extracted/rhizome-mcp.exe" || fail "zip extraction mismatch"

# Build negative ZIP fixtures using Python zipfile so traversal/nested entries are exact.
python3 - "$tmp" "$tmp/zip-src/rhizome-mcp.exe" <<'PY'
import os, sys, zipfile
tmp, payload_path = sys.argv[1], sys.argv[2]
payload = open(payload_path, "rb").read()
with zipfile.ZipFile(os.path.join(tmp, "multi.zip"), "w") as zf:
    zf.writestr("extra.txt", b"extra")
    zf.writestr("rhizome-mcp.exe", payload)
with zipfile.ZipFile(os.path.join(tmp, "other-member.zip"), "w") as zf:
    zf.writestr("other.exe", payload)
with zipfile.ZipFile(os.path.join(tmp, "traversal.zip"), "w") as zf:
    zf.writestr("../rhizome-mcp.exe", payload)
with zipfile.ZipFile(os.path.join(tmp, "nested.zip"), "w") as zf:
    zf.writestr("sub/rhizome-mcp.exe", payload)
PY
printf 'not a valid zip archive\n' > "$tmp/corrupt.zip"
for zf in "$tmp/corrupt.zip" "$tmp/multi.zip" "$tmp/other-member.zip" "$tmp/traversal.zip" "$tmp/nested.zip"; do
  write_sidecar "$zf"
done
cp "$tmp/release.zip" "$tmp/wrong.zip"
printf '0000000000000000000000000000000000000000000000000000000000000000\n' > "$tmp/wrong.zip.sha256"

# Prepare restricted PATH with NO unzip and NO tar/bsdtar.
mkdir -p "$tmp/no-unzip-bin" "$tmp/winroot/System32"
for tool in bash awk basename dirname mkdir mv rm rmdir mktemp tr grep sha256sum shasum; do
  if tool_path=$(command -v "$tool" 2>/dev/null); then
    ln -sf "$tool_path" "$tmp/no-unzip-bin/$tool"
  fi
done
cat > "$tmp/no-unzip-bin/cygpath" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
case "${1:-}" in
  -u|-w)
    printf '%s\n' "$2"
    ;;
  *)
    exit 1
    ;;
esac
EOF
chmod 0755 "$tmp/no-unzip-bin/cygpath"

real_bsdtar=
if command -v bsdtar >/dev/null 2>&1; then
  real_bsdtar=$(command -v bsdtar)
elif command -v tar >/dev/null 2>&1; then
  tar_version=$(tar --version 2>/dev/null || true)
  if grep -qi 'bsdtar' <<< "$tar_version"; then
    real_bsdtar=$(command -v tar)
  fi
fi

if [ -n "$real_bsdtar" ]; then
  cat > "$tmp/winroot/System32/tar.exe" <<EOF
#!/usr/bin/env bash
set -euo pipefail
if [ "\${1:-}" = "-tf" ]; then
  "$real_bsdtar" -tf "\$2" | awk '{printf "%s\r\n", \$0}'
  exit 0
fi
exec "$real_bsdtar" "\$@"
EOF
else
  python3_bin=$(command -v python3) || fail "python3 is required for non-bsdtar zip fixture"
  printf '#!/usr/bin/env bash\nset -euo pipefail\nPYTHON3_BIN=%q\n' "$python3_bin" > "$tmp/winroot/System32/tar.exe"
  cat >> "$tmp/winroot/System32/tar.exe" <<'EOF'
if [ "${1:-}" = "-tf" ]; then
  "$PYTHON3_BIN" - "$2" <<'PY'
import sys, zipfile
with zipfile.ZipFile(sys.argv[1], "r") as zf:
    for name in zf.namelist():
        sys.stdout.write(name + "\r\n")
PY
  exit 0
fi
if [ "${1:-}" = "-xf" ] && [ "${3:-}" = "-C" ] && [ "${5:-}" = "--" ]; then
  "$PYTHON3_BIN" - "$2" "$4" "$6" <<'PY'
import os, sys, zipfile
archive, dest, member = sys.argv[1], sys.argv[2], sys.argv[3]
with zipfile.ZipFile(archive, "r") as zf:
    data = zf.read(member)
out = os.path.join(dest, member)
with open(out, "wb") as f:
    f.write(data)
PY
  exit 0
fi
exit 1
EOF
fi
chmod 0755 "$tmp/winroot/System32/tar.exe"

# No-unzip Windows System32/tar.exe staging fixture (including CRLF list output).
PATH="$tmp/no-unzip-bin" SYSTEMROOT="$tmp/winroot" "$helper" extract "$tmp/release.zip" "$tmp/extracted/win-rhizome-mcp.exe" rhizome-mcp.exe
cmp -s "$tmp/zip-src/rhizome-mcp.exe" "$tmp/extracted/win-rhizome-mcp.exe" || fail "Windows tar.exe zip extraction mismatch"
expect_fail "Windows tar.exe corrupt zip" env PATH="$tmp/no-unzip-bin" SYSTEMROOT="$tmp/winroot" "$helper" extract "$tmp/corrupt.zip" "$tmp/should-not-exist" rhizome-mcp.exe
[ ! -e "$tmp/should-not-exist" ] || fail "Windows tar.exe corrupt zip created destination"
expect_fail "Windows tar.exe multi-member zip" env PATH="$tmp/no-unzip-bin" SYSTEMROOT="$tmp/winroot" "$helper" extract "$tmp/multi.zip" "$tmp/should-not-exist" rhizome-mcp.exe
[ ! -e "$tmp/should-not-exist" ] || fail "Windows tar.exe multi-member zip created destination"
expect_fail "Windows tar.exe wrong-member zip" env PATH="$tmp/no-unzip-bin" SYSTEMROOT="$tmp/winroot" "$helper" extract "$tmp/other-member.zip" "$tmp/should-not-exist" rhizome-mcp.exe
[ ! -e "$tmp/should-not-exist" ] || fail "Windows tar.exe wrong-member zip created destination"
expect_fail "Windows tar.exe traversal zip" env PATH="$tmp/no-unzip-bin" SYSTEMROOT="$tmp/winroot" "$helper" extract "$tmp/traversal.zip" "$tmp/should-not-exist" rhizome-mcp.exe
[ ! -e "$tmp/should-not-exist" ] || fail "Windows tar.exe traversal zip created destination"
expect_fail "Windows tar.exe nested zip" env PATH="$tmp/no-unzip-bin" SYSTEMROOT="$tmp/winroot" "$helper" extract "$tmp/nested.zip" "$tmp/should-not-exist" rhizome-mcp.exe
[ ! -e "$tmp/should-not-exist" ] || fail "Windows tar.exe nested zip created destination"
printf 'preserve-zip-me\n' > "$tmp/preserve-zip"
expect_fail "Windows tar.exe wrong digest zip" env PATH="$tmp/no-unzip-bin" SYSTEMROOT="$tmp/winroot" "$helper" extract "$tmp/wrong.zip" "$tmp/preserve-zip" rhizome-mcp.exe
[ "$(cat "$tmp/preserve-zip")" = "preserve-zip-me" ] || fail "Windows tar.exe wrong digest replaced destination"

# Neither unzip nor bsdtar nor System32/tar.exe available must fail cleanly.
expect_fail "no zip extractor available" env PATH="$tmp/no-unzip-bin" SYSTEMROOT="" "$helper" extract "$tmp/release.zip" "$tmp/should-not-exist" rhizome-mcp.exe
[ ! -e "$tmp/should-not-exist" ] || fail "missing zip extractor created destination"

# Direct bsdtar fallback (no unzip, no SYSTEMROOT) when host provides bsdtar.
if [ -n "$real_bsdtar" ]; then
  mkdir -p "$tmp/bsdtar-only-bin"
  for tool_entry in "$tmp/no-unzip-bin"/*; do
    ln -sf "$tool_entry" "$tmp/bsdtar-only-bin/$(basename "$tool_entry")"
  done
  ln -sf "$real_bsdtar" "$tmp/bsdtar-only-bin/bsdtar"
  PATH="$tmp/bsdtar-only-bin" SYSTEMROOT="" "$helper" extract "$tmp/release.zip" "$tmp/extracted/bsdtar-rhizome-mcp.exe" rhizome-mcp.exe
  cmp -s "$tmp/zip-src/rhizome-mcp.exe" "$tmp/extracted/bsdtar-rhizome-mcp.exe" || fail "bsdtar zip extraction mismatch"
  expect_fail "bsdtar corrupt zip" env PATH="$tmp/bsdtar-only-bin" SYSTEMROOT="" "$helper" extract "$tmp/corrupt.zip" "$tmp/should-not-exist" rhizome-mcp.exe
  expect_fail "bsdtar multi-member zip" env PATH="$tmp/bsdtar-only-bin" SYSTEMROOT="" "$helper" extract "$tmp/multi.zip" "$tmp/should-not-exist" rhizome-mcp.exe
  expect_fail "bsdtar wrong-member zip" env PATH="$tmp/bsdtar-only-bin" SYSTEMROOT="" "$helper" extract "$tmp/other-member.zip" "$tmp/should-not-exist" rhizome-mcp.exe
  [ ! -e "$tmp/should-not-exist" ] || fail "bsdtar invalid zip created destination"
fi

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
