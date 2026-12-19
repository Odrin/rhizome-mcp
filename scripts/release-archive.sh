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

extract_archive() {
  local archive=$1
  local destination=$2
  local expected_member=$3
  local parent count

  verify_archive "$archive"
  [ -n "$destination" ] || usage
  [ -n "$expected_member" ] || usage
  [ "${expected_member}" != "." ] && [ "${expected_member}" != ".." ] || {
    echo "Unsafe expected archive member: $expected_member" >&2
    return 1
  }

  parent=$(dirname "$destination")
  mkdir -p "$parent"
  count=0
  case "$archive" in
    *.tar.gz)
      while IFS= read -r member; do
        [ "$member" = "$expected_member" ] || {
          echo "Archive contains unexpected member: $member" >&2
          return 1
        }
        count=$((count + 1))
      done < <(tar -tzf "$archive")
      [ "$count" -eq 1 ] || {
        echo "Archive must contain exactly one member: $expected_member" >&2
        return 1
      }
      tar -xOzf "$archive" "$expected_member" > "${destination}.part"
      ;;
    *.zip)
      if command -v unzip >/dev/null 2>&1; then
        :
      else
        echo "unzip is required for zip archive extraction." >&2
        return 1
      fi
      while IFS= read -r member; do
        [ "$member" = "$expected_member" ] || {
          echo "Archive contains unexpected member: $member" >&2
          return 1
        }
        count=$((count + 1))
      done < <(unzip -Z1 "$archive")
      [ "$count" -eq 1 ] || {
        echo "Archive must contain exactly one member: $expected_member" >&2
        return 1
      }
      unzip -p "$archive" "$expected_member" > "${destination}.part"
      ;;
    *)
      echo "Unsupported archive type: $archive" >&2
      return 1
      ;;
  esac
  mv "${destination}.part" "$destination"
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
