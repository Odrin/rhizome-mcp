#!/usr/bin/env bash
set -euo pipefail

usage() {
  echo "usage: scripts/release-archive.sh verify <archive> | extract <archive> <destination> <expected-member>" >&2
  exit 2
}

sha256_file() {
  local file=$1
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$file" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$file" | awk '{print $1}'
  else
    echo "Neither sha256sum nor shasum is available." >&2
    return 1
  fi
}

verify_archive() {
  local archive=$1
  local sidecar="${archive}.sha256"
  local actual expected

  [ -f "$archive" ] || {
    echo "Missing release archive: $archive" >&2
    return 1
  }
  [ -f "$sidecar" ] || {
    echo "Missing SHA-256 sidecar: $sidecar" >&2
    return 1
  }
  [ -s "$sidecar" ] || {
    echo "Empty SHA-256 sidecar: $sidecar" >&2
    return 1
  }

  line_count=0
  line=
  while IFS= read -r candidate || [ -n "$candidate" ]; do
    line_count=$((line_count + 1))
    line=$candidate
  done < "$sidecar"
  [ "$line_count" -eq 1 ] || {
    echo "Malformed SHA-256 sidecar (expected one line): $sidecar" >&2
    return 1
  }
  if [[ "$line" =~ ^([0-9A-Fa-f]{64})([[:space:]]+([^[:space:]]+))?$ ]]; then
    expected=${BASH_REMATCH[1]}
    sidecar_name=${BASH_REMATCH[3]:-}
    if [ -n "$sidecar_name" ]; then
      archive_name=$(basename "$archive")
      sidecar_base=$(basename "$sidecar_name")
      if [ "$sidecar_base" != "$archive_name" ]; then
        echo "Malformed SHA-256 sidecar filename: $sidecar_name" >&2
        return 1
      fi
    fi
  else
    echo "Malformed SHA-256 sidecar: $sidecar" >&2
    return 1
  fi

  actual=$(sha256_file "$archive") || return 1
  actual=$(printf '%s' "$actual" | tr '[:upper:]' '[:lower:]')
  expected=$(printf '%s' "$expected" | tr '[:upper:]' '[:lower:]')
  if [ "$actual" != "$expected" ]; then
    echo "SHA-256 mismatch for $archive" >&2
    echo "expected=$expected actual=$actual" >&2
    return 1
  fi
  echo "Verified SHA-256: $archive"
}

resolve_zip_extractor() {
  local win_root win_tar tar_version
  ZIP_EXTRACTOR_MODE=
  ZIP_EXTRACTOR_BIN=
  if command -v unzip >/dev/null 2>&1; then
    ZIP_EXTRACTOR_MODE=unzip
    ZIP_EXTRACTOR_BIN=unzip
    return 0
  fi
  if [ -n "${SYSTEMROOT:-}" ]; then
    if command -v cygpath >/dev/null 2>&1; then
      win_root=$(cygpath -u "$SYSTEMROOT")
    else
      win_root=$SYSTEMROOT
    fi
    win_tar="${win_root}/System32/tar.exe"
    if [ -x "$win_tar" ]; then
      ZIP_EXTRACTOR_MODE=win-bsdtar
      ZIP_EXTRACTOR_BIN=$win_tar
      return 0
    fi
  fi
  if command -v bsdtar >/dev/null 2>&1; then
    ZIP_EXTRACTOR_MODE=bsdtar
    ZIP_EXTRACTOR_BIN=bsdtar
    return 0
  fi
  if command -v tar >/dev/null 2>&1; then
    tar_version=$(tar --version 2>/dev/null || true)
    if grep -qi 'bsdtar' <<< "$tar_version"; then
      ZIP_EXTRACTOR_MODE=bsdtar
      ZIP_EXTRACTOR_BIN=tar
      return 0
    fi
  fi
  echo "Neither unzip nor bsdtar (or Windows System32 tar.exe) is available for zip archive extraction." >&2
  return 1
}

archive_tool_path() {
  local path=$1
  if [ "${ZIP_EXTRACTOR_MODE:-}" = "win-bsdtar" ] && command -v cygpath >/dev/null 2>&1; then
    cygpath -w "$path"
  else
    printf '%s\n' "$path"
  fi
}

verify_single_member_list() {
  local member_list=$1
  local expected_member=$2
  local strip_cr=${3:-0}
  local count member

  if [ -z "$member_list" ]; then
    echo "Archive must contain exactly one member: $expected_member" >&2
    return 1
  fi
  count=0
  while IFS= read -r member || [ -n "$member" ]; do
    if [ "$strip_cr" -eq 1 ]; then
      member=${member%$'\r'}
    fi
    [ "$member" = "$expected_member" ] || {
      echo "Archive contains unexpected member: $member" >&2
      return 1
    }
    count=$((count + 1))
  done <<< "$member_list"
  [ "$count" -eq 1 ] || {
    echo "Archive must contain exactly one member: $expected_member" >&2
    return 1
  }
}

extract_archive() {
  local archive=$1
  local destination=$2
  local expected_member=$3
  local parent member_list archive_arg stage_dir stage_arg entry entry_count

  verify_archive "$archive"
  [ -n "$destination" ] || usage
  [ -n "$expected_member" ] || usage
  case "$expected_member" in
    ""|"."|".."|-*|*/*|*\\*)
      echo "Unsafe expected archive member: $expected_member" >&2
      return 1
      ;;
  esac

  parent=$(dirname "$destination")
  mkdir -p "$parent"
  case "$archive" in
    *.tar.gz)
      member_list=$(tar -tzf "$archive") || return 1
      verify_single_member_list "$member_list" "$expected_member" 0 || return 1
      if ! tar -xOzf "$archive" "$expected_member" > "${destination}.part"; then
        rm -f -- "${destination}.part"
        return 1
      fi
      ;;
    *.zip)
      resolve_zip_extractor || return 1
      case "$ZIP_EXTRACTOR_MODE" in
        unzip)
          member_list=$(unzip -Z1 "$archive") || return 1
          verify_single_member_list "$member_list" "$expected_member" 0 || return 1
          if ! unzip -p "$archive" "$expected_member" > "${destination}.part"; then
            rm -f -- "${destination}.part"
            return 1
          fi
          ;;
        win-bsdtar|bsdtar)
          archive_arg=$(archive_tool_path "$archive")
          member_list=$("$ZIP_EXTRACTOR_BIN" -tf "$archive_arg") || return 1
          if [ "$ZIP_EXTRACTOR_MODE" = "win-bsdtar" ]; then
            verify_single_member_list "$member_list" "$expected_member" 1 || return 1
          else
            verify_single_member_list "$member_list" "$expected_member" 0 || return 1
          fi
          stage_dir=$(mktemp -d "${parent}/.release-archive-stage.XXXXXX") || return 1
          stage_arg=$(archive_tool_path "$stage_dir")
          if ! "$ZIP_EXTRACTOR_BIN" -xf "$archive_arg" -C "$stage_arg" -- "$expected_member"; then
            rm -rf -- "$stage_dir"
            return 1
          fi
          entry_count=0
          for entry in "$stage_dir"/* "$stage_dir"/.[!.]* "$stage_dir"/..?*; do
            [ -e "$entry" ] || [ -L "$entry" ] || continue
            if [ "$(basename "$entry")" != "$expected_member" ]; then
              echo "Archive extracted unexpected entry: $(basename "$entry")" >&2
              rm -rf -- "$stage_dir"
              return 1
            fi
            entry_count=$((entry_count + 1))
          done
          if [ "$entry_count" -ne 1 ] || [ -L "${stage_dir}/${expected_member}" ] || [ ! -f "${stage_dir}/${expected_member}" ]; then
            echo "Archive must extract exactly one regular file: $expected_member" >&2
            rm -rf -- "$stage_dir"
            return 1
          fi
          if ! mv -- "${stage_dir}/${expected_member}" "${destination}.part"; then
            rm -f -- "${destination}.part"
            rm -rf -- "$stage_dir"
            return 1
          fi
          rm -rf -- "$stage_dir"
          ;;
      esac
      ;;
    *)
      echo "Unsupported archive type: $archive" >&2
      return 1
      ;;
  esac
  mv -- "${destination}.part" "$destination"
  echo "Extracted $expected_member to $destination"
}

[ "$#" -ge 1 ] || usage
case "$1" in
  verify)
    [ "$#" -eq 2 ] || usage
    verify_archive "$2"
    ;;
  extract)
    [ "$#" -eq 4 ] || usage
    extract_archive "$2" "$3" "$4"
    ;;
  *)
    usage
    ;;
esac
