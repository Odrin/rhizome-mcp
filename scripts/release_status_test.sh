#!/usr/bin/env bash
set -euo pipefail

root=$(cd -- "$(dirname -- "$0")/.." && pwd)
script="$root/scripts/release_status.sh"

jobs=(
  BUILD_RELEASE_ASSETS_RESULT
  VERIFY_RESULT
  UPLOAD_RELEASE_ASSETS_RESULT
  NPM_LAUNCHER_RESULT
  PACKAGE_VSIX_RESULT
  PUBLISH_NPM_RESULT
  PUBLISH_MCP_REGISTRY_RESULT
  PUBLISH_VSCODE_EXTENSION_RESULT
  PUBLISH_OPEN_VSX_RESULT
)

base_env=()
for name in "${jobs[@]}"; do
  base_env+=("$name=success")
done

for tag in v0.0.0 v1.0.1-beta.0 v2147483645.2147483647.2147482-beta.998 v2147483645.2147483647.2147482; do
  if ! "$script" validate-tag "$tag" >/dev/null 2>&1; then
    echo "safe tag unexpectedly rejected: $tag" >&2
    exit 1
  fi
done
for tag in '' 1.0.0 v01.0.0 v1.00.0 v1.0.00 v1.0.0-beta.01 v1.0.0-alpha.1 v1.0.0-beta.999 v2147483646.0.0 v0.2147483648.0 v0.0.2147483 $'v1.0.0\nmain=evil'; do
  if "$script" validate-tag "$tag" >/dev/null 2>&1; then
    echo "unsafe tag unexpectedly accepted: $tag" >&2
    exit 1
  fi
done

for tag in v1.0.0-beta.999 v2147483646.0.0 v999999999999999999999.42.7-beta.123456789; do
  if ! "$script" validate-npm-tag "$tag" >/dev/null 2>&1; then
    echo "npm-supported tag unexpectedly rejected: $tag" >&2
    exit 1
  fi
done
for tag in '' v1.0.0/main v1.0.0-beta.1?x $'v1.0.0\nmain=evil'; do
  if "$script" validate-npm-tag "$tag" >/dev/null 2>&1; then
    echo "npm-invalid tag unexpectedly accepted: $tag" >&2
    exit 1
  fi
done

fixture=$(mktemp -d)
mkdir -p "$fixture/workflow-source/scripts"
mkdir -p "$fixture/release-source/editors/vscode/scripts"
mkdir -p "$fixture/release-source/editors/vscode"
mkdir -p "$fixture/release-source/vsix-dist"
cp "$root/scripts/release_status.sh" "$fixture/workflow-source/scripts/release_status.sh"
cp "$root/scripts/release-archive.sh" "$fixture/workflow-source/scripts/release-archive.sh"
printf '0.0.1\n' > "$fixture/release-source/editors/vscode/package-lock.json"
printf '// historical packaging implementation\n' > "$fixture/release-source/editors/vscode/scripts/package-platforms.mjs"
printf 'fixture-vsix\n' > "$fixture/release-source/vsix-dist/rhizome-mcp-3.0.2000-linux-x64.vsix"
if [ -e "$fixture/release-source/scripts/release_status.sh" ] || [ -e "$fixture/release-source/scripts/release-archive.sh" ]; then
  echo "historical fixture unexpectedly contains workflow helpers" >&2
  exit 1
fi
if [ ! -x "$fixture/workflow-source/scripts/release_status.sh" ] || [ ! -x "$fixture/workflow-source/scripts/release-archive.sh" ]; then
  echo "workflow fixture helpers are not executable" >&2
  exit 1
fi
if ! "$fixture/workflow-source/scripts/release_status.sh" validate-tag v1.0.1 >/dev/null 2>&1; then
  echo "workflow fixture could not validate selected tag" >&2
  exit 1
fi
[ -f "$fixture/release-source/editors/vscode/package-lock.json" ] || { echo "historical lockfile did not resolve" >&2; exit 1; }
[ -f "$fixture/release-source/editors/vscode/scripts/package-platforms.mjs" ] || { echo "historical packaging script did not resolve" >&2; exit 1; }
rm -f -- \
  "$fixture/workflow-source/scripts/release_status.sh" \
  "$fixture/workflow-source/scripts/release-archive.sh" \
  "$fixture/release-source/editors/vscode/package-lock.json" \
  "$fixture/release-source/editors/vscode/scripts/package-platforms.mjs" \
  "$fixture/release-source/vsix-dist/rhizome-mcp-3.0.2000-linux-x64.vsix"
rmdir -- "$fixture/workflow-source/scripts" "$fixture/workflow-source" \
  "$fixture/release-source/editors/vscode/scripts" "$fixture/release-source/editors/vscode" \
  "$fixture/release-source/editors" "$fixture/release-source/vsix-dist" \
  "$fixture/release-source" "$fixture"

git_fixture=$(mktemp -d)
trap 'rm -r -- "$git_fixture"' EXIT
git_repo="$git_fixture/repository"
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null
git init -q "$git_repo"
git -C "$git_repo" config user.name "Rhizome MCP fixture"
git -C "$git_repo" config user.email "fixture@localhost"
git -C "$git_repo" config commit.gpgsign false
git -C "$git_repo" config tag.gpgSign false

printf 'lightweight-tag commit\n' > "$git_repo/marker.txt"
git -C "$git_repo" add marker.txt
git -C "$git_repo" commit -q -m "lightweight tag commit"
lightweight_commit=$(git -C "$git_repo" rev-parse --verify 'HEAD^{commit}')
git -C "$git_repo" tag v1.0.1

git -C "$git_repo" checkout -q -b v1.0.1
printf 'same-name branch commit\n' > "$git_repo/marker.txt"
git -C "$git_repo" add marker.txt
git -C "$git_repo" commit -q -m "same-name branch commit"
branch_commit=$(git -C "$git_repo" rev-parse --verify 'HEAD^{commit}')
[ "$lightweight_commit" != "$branch_commit" ] || {
  echo "same-name branch and lightweight tag unexpectedly share a commit" >&2
  exit 1
}

lightweight_resolved=$(git -C "$git_repo" rev-parse --verify 'refs/tags/v1.0.1^{commit}')
[ "$lightweight_resolved" = "$lightweight_commit" ] || {
  echo "refs/tags/v1.0.1 did not select the lightweight tag commit" >&2
  exit 1
}
git -C "$git_repo" checkout -q --detach refs/tags/v1.0.1
[ "$(git -C "$git_repo" rev-parse --verify 'HEAD^{commit}')" = "$lightweight_commit" ] || {
  echo "qualified lightweight tag checkout selected the wrong commit" >&2
  exit 1
}

printf 'annotated-tag commit\n' > "$git_repo/marker.txt"
git -C "$git_repo" add marker.txt
git -C "$git_repo" commit -q -m "annotated tag commit"
annotated_commit=$(git -C "$git_repo" rev-parse --verify 'HEAD^{commit}')
git -C "$git_repo" tag -a v1.0.2 -m "annotated fixture tag"

git -C "$git_repo" checkout -q -b v1.0.2
printf 'annotated same-name branch commit\n' > "$git_repo/marker.txt"
git -C "$git_repo" add marker.txt
git -C "$git_repo" commit -q -m "annotated same-name branch commit"
annotated_branch_commit=$(git -C "$git_repo" rev-parse --verify 'HEAD^{commit}')
[ "$annotated_commit" != "$annotated_branch_commit" ] || {
  echo "same-name branch and annotated tag unexpectedly share a commit" >&2
  exit 1
}

annotated_resolved=$(git -C "$git_repo" rev-parse --verify 'refs/tags/v1.0.2^{commit}')
[ "$annotated_resolved" = "$annotated_commit" ] || {
  echo "refs/tags/v1.0.2 did not peel the annotated tag to its commit" >&2
  exit 1
}
git -C "$git_repo" checkout -q --detach refs/tags/v1.0.2
[ "$(git -C "$git_repo" rev-parse --verify 'HEAD^{commit}')" = "$annotated_commit" ] || {
  echo "qualified annotated tag checkout selected the wrong commit" >&2
  exit 1
}

captured_commit="$lightweight_commit"
if [[ ! "$captured_commit" =~ ^[0-9a-f]{40}$ ]]; then
  echo "captured commit is not exactly 40 lowercase hexadecimal characters" >&2
  exit 1
fi
git -C "$git_repo" tag -f v1.0.1 "$branch_commit"
moved_commit=$(git -C "$git_repo" rev-parse --verify 'refs/tags/v1.0.1^{commit}')
[ "$moved_commit" = "$branch_commit" ] || {
  echo "moving lightweight tag fixture failed" >&2
  exit 1
}
[ "$moved_commit" != "$captured_commit" ] || {
  echo "moving lightweight tag did not change resolved commit" >&2
  exit 1
}
git -C "$git_repo" checkout -q --detach "$captured_commit"
[ "$(git -C "$git_repo" rev-parse --verify 'HEAD^{commit}')" = "$captured_commit" ] || {
  echo "captured source SHA did not survive the simulated tag move" >&2
  exit 1
}

rm -r -- "$git_fixture"
trap - EXIT

if ! env -i EVENT_NAME=release TARGET='' "${base_env[@]}" PATH="$PATH" "$script" >/dev/null 2>&1; then
  echo "baseline successful release unexpectedly failed" >&2
  exit 1
fi

for name in "${jobs[@]}"; do
  for bad in failure cancelled skipped unknown; do
    bad_env=(EVENT_NAME=release TARGET='')
    for candidate in "${jobs[@]}"; do
      if [ "$candidate" = "$name" ]; then
        bad_env+=("$candidate=$bad")
      else
        bad_env+=("$candidate=success")
      fi
    done
    if env -i "${bad_env[@]}" PATH="$PATH" "$script" >/dev/null 2>&1; then
      echo "release accepted $name=$bad" >&2
      exit 1
    fi
  done
  env_args=(EVENT_NAME=release TARGET='')
  for candidate in "${jobs[@]}"; do
    if [ "$candidate" != "$name" ]; then
      env_args+=("$candidate=success")
    fi
  done
  if env -i "${env_args[@]}" PATH="$PATH" "$script" >/dev/null 2>&1; then
    echo "release accepted missing $name" >&2
    exit 1
  fi
done

vscode_env=(EVENT_NAME=workflow_dispatch TARGET=vscode)
for name in "${jobs[@]}"; do
  case "$name" in
    PACKAGE_VSIX_RESULT|PUBLISH_VSCODE_EXTENSION_RESULT|PUBLISH_OPEN_VSX_RESULT) vscode_env+=("$name=success") ;;
    *) vscode_env+=("$name=skipped") ;;
  esac
done
if ! env -i "${vscode_env[@]}" PATH="$PATH" "$script" >/dev/null 2>&1; then
  echo "vscode dispatch did not pass" >&2
  exit 1
fi

for bad in failure cancelled skipped unknown; do
  for name in PACKAGE_VSIX_RESULT PUBLISH_VSCODE_EXTENSION_RESULT PUBLISH_OPEN_VSX_RESULT; do
    if env -i "${vscode_env[@]}" "$name=$bad" PATH="$PATH" "$script" >/dev/null 2>&1; then
      echo "vscode dispatch accepted $name=$bad" >&2
      exit 1
    fi
  done
done

mcp_env=(EVENT_NAME=workflow_dispatch TARGET=mcp-registry)
for name in "${jobs[@]}"; do
  if [ "$name" = PUBLISH_MCP_REGISTRY_RESULT ]; then
    mcp_env+=("$name=success")
  else
    mcp_env+=("$name=skipped")
  fi
done
if ! env -i "${mcp_env[@]}" PATH="$PATH" "$script" >/dev/null 2>&1; then
  echo "MCP registry dispatch did not pass" >&2
  exit 1
fi

for bad in failure cancelled skipped unknown; do
  if env -i "${mcp_env[@]}" PUBLISH_MCP_REGISTRY_RESULT="$bad" PATH="$PATH" "$script" >/dev/null 2>&1; then
    echo "MCP registry dispatch accepted $bad" >&2
    exit 1
  fi
done

if env -i "${mcp_env[@]}" PUBLISH_VSCODE_EXTENSION_RESULT=success PATH="$PATH" "$script" >/dev/null 2>&1; then
  echo "MCP registry dispatch accepted VS Code publication" >&2
  exit 1
fi
if env -i "${vscode_env[@]}" PUBLISH_MCP_REGISTRY_RESULT=success PATH="$PATH" "$script" >/dev/null 2>&1; then
  echo "VS Code dispatch accepted MCP Registry publication" >&2
  exit 1
fi

for target in unknown another-target '' ; do
  if env -i EVENT_NAME=workflow_dispatch TARGET="$target" "${base_env[@]}" PATH="$PATH" "$script" >/dev/null 2>&1; then
    echo "unknown target '$target' unexpectedly passed" >&2
    exit 1
  fi
done
if env -i EVENT_NAME=push TARGET='' "${base_env[@]}" PATH="$PATH" "$script" >/dev/null 2>&1; then
  echo "unknown event unexpectedly passed" >&2
  exit 1
fi

echo "Release status fixed-shell fixture tests passed"
