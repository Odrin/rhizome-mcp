#!/usr/bin/env bash
set -euo pipefail

validate_tag() {
  local tag=${1:-}
  local major minor patch beta
  if [ -z "$tag" ]; then
    echo "Invalid release tag: empty" >&2
    return 1
  fi
  if [[ "$tag" == *$'\n'* || "$tag" == *$'\r'* ]]; then
    echo "Invalid release tag: newline characters are not allowed." >&2
    return 1
  fi
  if [[ ! "$tag" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-beta\.(0|[1-9][0-9]*))?$ ]]; then
    echo "Invalid release tag: $tag" >&2
    return 1
  fi
  major=${BASH_REMATCH[1]}
  minor=${BASH_REMATCH[2]}
  patch=${BASH_REMATCH[3]}
  beta=${BASH_REMATCH[5]:-}
  decimal_le() {
    if [ "${#1}" -lt "${#2}" ]; then return 0; fi
    if [ "${#1}" -gt "${#2}" ]; then return 1; fi
    [[ "$1" == "$2" || "$1" < "$2" ]]
  }
  decimal_le "$major" "2147483645" || { echo "Invalid release tag component: major" >&2; return 1; }
  decimal_le "$minor" "2147483647" || { echo "Invalid release tag component: minor" >&2; return 1; }
  decimal_le "$patch" "2147482" || { echo "Invalid release tag component: patch" >&2; return 1; }
  if [ -n "$beta" ]; then
    decimal_le "$beta" "998" || { echo "Invalid release tag component: beta" >&2; return 1; }
  fi
}

validate_npm_tag() {
  local tag=${1:-}
  if [ -z "$tag" ]; then
    echo "Invalid release tag: empty" >&2
    return 1
  fi
  if [[ "$tag" == *$'\n'* || "$tag" == *$'\r'* ]]; then
    echo "Invalid release tag: newline characters are not allowed." >&2
    return 1
  fi
  if [[ ! "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-beta\.[0-9]+)?$ ]]; then
    echo "Invalid release tag: $tag" >&2
    return 1
  fi
}

if [ "${1:-}" = "validate-tag" ]; then
  [ "$#" -eq 2 ] || { echo "usage: release_status.sh validate-tag <tag>" >&2; exit 2; }
  validate_tag "$2"
  exit 0
fi

if [ "${1:-}" = "validate-npm-tag" ]; then
  [ "$#" -eq 2 ] || { echo "usage: release_status.sh validate-npm-tag <tag>" >&2; exit 2; }
  validate_npm_tag "$2"
  exit 0
fi

event=${EVENT_NAME:-}
target=${TARGET:-}

get_result() {
  case "$1" in
    build-release-assets) printf '%s' "${BUILD_RELEASE_ASSETS_RESULT:-}" ;;
    verify) printf '%s' "${VERIFY_RESULT:-}" ;;
    upload-release-assets) printf '%s' "${UPLOAD_RELEASE_ASSETS_RESULT:-}" ;;
    npm-launcher) printf '%s' "${NPM_LAUNCHER_RESULT:-}" ;;
    package-vsix) printf '%s' "${PACKAGE_VSIX_RESULT:-}" ;;
    publish-npm) printf '%s' "${PUBLISH_NPM_RESULT:-}" ;;
    publish-mcp-registry) printf '%s' "${PUBLISH_MCP_REGISTRY_RESULT:-}" ;;
    publish-vscode-extension) printf '%s' "${PUBLISH_VSCODE_EXTENSION_RESULT:-}" ;;
    publish-open-vsx) printf '%s' "${PUBLISH_OPEN_VSX_RESULT:-}" ;;
    *) printf '' ;;
  esac
}

jobs=(
  build-release-assets
  verify
  upload-release-assets
  npm-launcher
  package-vsix
  publish-npm
  publish-mcp-registry
  publish-vscode-extension
  publish-open-vsx
)

case "$event" in
  release)
    for job in "${jobs[@]}"; do
      result=$(get_result "$job")
      if [ "$result" != "success" ]; then
        echo "INVALID release result: $job=${result:-"(missing)"}" >&2
        exit 1
      fi
    done
    echo "Release status checks passed."
    ;;
  workflow_dispatch)
    case "$target" in
      vscode)
        for job in "${jobs[@]}"; do
          case "$job" in
            package-vsix|publish-vscode-extension|publish-open-vsx) expected=success ;;
            *) expected=skipped ;;
          esac
          result=$(get_result "$job")
          if [ "$result" != "$expected" ]; then
            echo "INVALID vscode dispatch result: $job=${result:-"(missing)"} (expected $expected)" >&2
            exit 1
          fi
        done
        echo "VS Code dispatch status checks passed."
        ;;
      mcp-registry)
        for job in "${jobs[@]}"; do
          if [ "$job" = "publish-mcp-registry" ]; then
            expected=success
          else
            expected=skipped
          fi
          result=$(get_result "$job")
          if [ "$result" != "$expected" ]; then
            echo "INVALID mcp-registry dispatch result: $job=${result:-"(missing)"} (expected $expected)" >&2
            exit 1
          fi
        done
        echo "MCP Registry dispatch status checks passed."
        ;;
      *)
        echo "INVALID workflow_dispatch target: ${target:-"(missing)"}" >&2
        exit 1
        ;;
    esac
    ;;
  *)
    echo "INVALID event: ${event:-"(missing)"}" >&2
    exit 1
    ;;
esac
