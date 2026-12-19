#!/bin/sh
set -eu

if [ "${RHIZOME_REPO+x}" = "x" ]; then
  REPO="$RHIZOME_REPO"
else
  REPO="Odrin/rhizome-mcp"
fi
BIN_NAME="rhizome-mcp"
INSTALL_DIR="${RHIZOME_INSTALL_DIR:-$HOME/.local/bin}"
if [ "${RHIZOME_VERSION+x}" = "x" ]; then
  VERSION="$RHIZOME_VERSION"
else
  VERSION="latest"
fi

validate_repository() {
  repo="$1"
  case "$repo" in
    ""|*[[:space:]]*|*'?'*|*'#'*|*'%'* ) return 1 ;;
  esac
  owner="${repo%%/*}"
  repository="${repo#*/}"
  if [ "$owner" = "$repo" ] || [ -z "$repository" ] || [ "${repository%%/*}" != "$repository" ]; then
    return 1
  fi
  case "$owner" in
    ""|-*|*[!A-Za-z0-9-]*|*'-' ) return 1 ;;
  esac
  case "$repository" in
    ""|-*|*..*|*[!A-Za-z0-9._-]* ) return 1 ;;
  esac
  printf '%s\n' "$owner" | awk 'length($0) > 39 { exit 1 }'
}

validate_tag() {
  tag="$1"
  case "$tag" in
    latest) return 0 ;;
  esac
  validate_release_tag "$tag"
}

validate_release_tag() {
  tag="$1"
  if [ "$tag" = "latest" ]; then
    return 1
  fi
  case "$tag" in
    ""|-*|*[[:cntrl:]]*|*[!A-Za-z0-9._-]*|*..*) return 1 ;;
  esac
  case "$tag" in
    [A-Za-z0-9]*) ;;
    *) return 1 ;;
  esac
  printf '%s\n' "$tag" | LC_ALL=C awk '
    /^[A-Za-z0-9][A-Za-z0-9._-]*$/ {
      if (index($0, "..") == 0) exit 0
      exit 1
    }
    { exit 1 }
  '
}

compute_sha256() {
  target_path="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256_output="$(sha256sum "$target_path")" || return 1
  elif command -v shasum >/dev/null 2>&1; then
    sha256_output="$(shasum -a 256 "$target_path")" || return 1
  else
    echo "Neither sha256sum nor shasum is installed; cannot verify checksum." >&2
    return 1
  fi

  sha256_digest="$(printf '%s\n' "$sha256_output" | tr -d '\r' | awk '{print $1}')"
  if [ -z "$sha256_digest" ]; then
    echo "Failed to compute SHA-256 checksum for ${target_path}." >&2
    return 1
  fi
  printf '%s\n' "$sha256_digest"
}

parse_checksum() {
  checksum_path="$1"
  if [ ! -f "$checksum_path" ]; then
    return 1
  fi
  expected="$(awk '
    NR == 1 { line=$0 }
    NR > 1 { extra=1 }
    END {
      if (extra) exit 2
      sub(/^\r/, "", line)
      sub(/\r$/, "", line)
      gsub(/^[ \t]+|[ \t]+$/, "", line)
      if (length(line) < 64) exit 3
      digest=substr(line,1,64)
      if (digest !~ /^[0-9A-Fa-f]+$/) exit 4
      rest=substr(line,65)
      if (rest != "" && rest !~ /^[ \t]+\*?[^[:space:]].*$/ && rest !~ /^[*][^[:space:]].*$/) exit 5
      print tolower(digest)
    }
  ' "$checksum_path")" || return 1
  case "$expected" in
    [0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]*)
      if [ "${#expected}" -eq 64 ]; then printf '%s\n' "$expected"; else return 1; fi
      ;;
    *) return 1 ;;
  esac
}

if ! validate_repository "$REPO"; then
  echo "Invalid RHIZOME_REPO: expected <safe-owner>/<safe-repository>, got '${REPO}'." >&2
  exit 1
fi
if ! validate_tag "$VERSION"; then
  echo "Invalid RHIZOME_VERSION: expected latest or a safe one-segment ASCII release tag, got '${VERSION}'." >&2
  exit 1
fi

os="$(uname -s | tr '[:upper:]' '[:lower:]')"
arch="$(uname -m)"
case "$arch" in
  x86_64) arch="amd64" ;;
  aarch64|arm64) arch="arm64" ;;
  *)
    echo "Unsupported architecture: $arch" >&2
    exit 1
    ;;
esac

case "$os" in
  linux|darwin) ;;
  *)
    echo "Unsupported OS: $os" >&2
    exit 1
    ;;
esac

if [ "$VERSION" = "latest" ]; then
  release_json="$(curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 "https://api.github.com/repos/${REPO}/releases/latest")"
else
  release_json="$(curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 "https://api.github.com/repos/${REPO}/releases/tags/${VERSION}")"
fi
tag="$(printf '%s' "$release_json" | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1)"
if [ -z "$tag" ]; then
  echo "Failed to resolve release tag from GitHub API." >&2
  exit 1
fi
if ! validate_release_tag "$tag"; then
  echo "Invalid release tag resolved from GitHub API: '${tag}'." >&2
  exit 1
fi
version="${tag#v}"
asset="${BIN_NAME}_${version}_${os}_${arch}.tar.gz"
base_url="https://github.com/${REPO}/releases/download/${tag}"
archive_url="${base_url}/${asset}"
checksum_url="${archive_url}.sha256"

tmp_dir="$(mktemp -d)"
trap 'rm -rf "$tmp_dir"' EXIT INT TERM

archive_path="${tmp_dir}/${asset}"
checksum_path="${archive_path}.sha256"
curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 "$archive_url" -o "$archive_path"
curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 "$checksum_url" -o "$checksum_path"

if [ ! -f "$checksum_path" ]; then
  echo "Checksum verification failed for ${asset}: missing checksum file" >&2
  exit 1
fi

expected="$(parse_checksum "$checksum_path")" || {
  echo "Checksum verification failed for ${asset}: missing, empty, or malformed checksum" >&2
  exit 1
}

actual="$(compute_sha256 "$archive_path")"
if [ -z "$actual" ] || [ "$expected" != "$actual" ]; then
  echo "Checksum verification failed for ${asset}" >&2
  exit 1
fi

mkdir -p "$INSTALL_DIR"
tar -xzf "$archive_path" -C "$tmp_dir"
install -m 0755 "${tmp_dir}/${BIN_NAME}" "${INSTALL_DIR}/${BIN_NAME}"

echo "Installed ${BIN_NAME} ${tag} to ${INSTALL_DIR}/${BIN_NAME}"
case ":$PATH:" in
  *":$INSTALL_DIR:"*) echo "PATH already includes ${INSTALL_DIR}" ;;
  *)
    echo "${INSTALL_DIR} is not in PATH."
    echo "Add it manually, for example:"
    echo "  echo 'export PATH=\"${INSTALL_DIR}:\$PATH\"' >> ~/.profile"
    ;;
esac

