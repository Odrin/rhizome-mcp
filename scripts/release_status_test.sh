#!/usr/bin/env bash
set -euo pipefail

root=$(cd -- "$(dirname -- "$0")/.." && pwd)
script="$root/scripts/release_status.sh"

jobs=(
  RESOLVE_RELEASE_SOURCE_RESULT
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

for sha in \
  0000000000000000000000000000000000000000 \
  0123456789abcdef0123456789abcdef01234567; do
  if ! "$script" validate-sha "$sha" >/dev/null 2>&1; then
    echo "valid commit SHA unexpectedly rejected: $sha" >&2
    exit 1
  fi
done
for sha in \
  '' \
  0123456789abcdef \
  0123456789ABCDEF0123456789ABCDEF01234567 \
  refs/tags/v1.0.1 \
  $'0123456789abcdef0123456789abcdef01234567\nextra'; do
  if "$script" validate-sha "$sha" >/dev/null 2>&1; then
    echo "invalid commit SHA unexpectedly accepted: $sha" >&2
    exit 1
  fi
done

git_fixture=$(mktemp -d)
cleanup_git_fixture() {
  chmod -R u+w -- "$git_fixture" 2>/dev/null || true
  rm -rf -- "$git_fixture"
}
trap cleanup_git_fixture EXIT
git_remote="$git_fixture/remote.git"
git_repo="$git_fixture/seed"
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null
git init -q --bare "$git_remote"
git init -q "$git_repo"
git -C "$git_repo" config user.name "Rhizome MCP fixture"
git -C "$git_repo" config user.email "fixture@localhost"
git -C "$git_repo" config commit.gpgsign false
git -C "$git_repo" config tag.gpgSign false
git -C "$git_repo" remote add origin "$git_remote"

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

git -C "$git_repo" checkout -q --detach "$lightweight_commit"
printf 'annotated-tag commit\n' > "$git_repo/marker.txt"
git -C "$git_repo" add marker.txt
git -C "$git_repo" commit -q -m "annotated tag commit"
annotated_commit=$(git -C "$git_repo" rev-parse --verify 'HEAD^{commit}')
git -C "$git_repo" tag -a v1.0.2 -m "annotated fixture tag"
annotated_tag_obj=$(git -C "$git_repo" rev-parse --verify 'refs/tags/v1.0.2')
[ "$annotated_tag_obj" != "$annotated_commit" ] || {
  echo "annotated tag object unexpectedly equals commit SHA" >&2
  exit 1
}

git -C "$git_repo" checkout -q -b v1.0.2
printf 'annotated same-name branch commit\n' > "$git_repo/marker.txt"
git -C "$git_repo" add marker.txt
git -C "$git_repo" commit -q -m "annotated same-name branch commit"
annotated_branch_commit=$(git -C "$git_repo" rev-parse --verify 'HEAD^{commit}')
[ "$annotated_commit" != "$annotated_branch_commit" ] || {
  echo "same-name branch and annotated tag unexpectedly share a commit" >&2
  exit 1
}

git -C "$git_repo" checkout -q -b workflow-main
printf 'workflow-revision commit\n' > "$git_repo/marker.txt"
git -C "$git_repo" add marker.txt
git -C "$git_repo" commit -q -m "workflow revision commit"
workflow_commit=$(git -C "$git_repo" rev-parse --verify 'HEAD^{commit}')

git -C "$git_repo" push -q origin \
  refs/heads/v1.0.1:refs/heads/v1.0.1 \
  refs/heads/v1.0.2:refs/heads/v1.0.2 \
  refs/heads/workflow-main:refs/heads/workflow-main \
  refs/tags/v1.0.1:refs/tags/v1.0.1 \
  refs/tags/v1.0.2:refs/tags/v1.0.2

checkout_ref_from_remote() {
  local dest=$1
  local refspec=$2
  mkdir -p "$dest"
  git init -q "$dest"
  git -C "$dest" remote add origin "$git_remote"
  git -C "$dest" fetch -q --depth=1 origin "$refspec"
  git -C "$dest" checkout -q --detach FETCH_HEAD
}

# Scenario 1: Normal release event — resolve-release-source binds directly to
# github.sha (lightweight_commit), and even if the tag moves on the remote
# before build/registry/VSIX jobs run, every consumer checks out source_sha.
checkout_ref_from_remote "$git_fixture/release-workflow-source" "$lightweight_commit"
resolved_release_sha=$("$script" verify-head-commit "$git_fixture/release-workflow-source" "$lightweight_commit")
[ "$resolved_release_sha" = "$lightweight_commit" ] || {
  echo "release event did not bind to event commit" >&2
  exit 1
}

# Move tag v1.0.1 on the remote between jobs to simulate mid-run tag drift.
git -C "$git_repo" tag -f v1.0.1 "$branch_commit"
git -C "$git_repo" push -q --force origin refs/tags/v1.0.1:refs/tags/v1.0.1

for consumer in build registry package-vsix publish-vscode publish-open-vsx; do
  consumer_dir="$git_fixture/release-consumer-$consumer"
  checkout_ref_from_remote "$consumer_dir" "$resolved_release_sha"
  verified=$("$script" verify-head-commit "$consumer_dir" "$resolved_release_sha")
  [ "$verified" = "$lightweight_commit" ] || {
    echo "release consumer $consumer drifted after tag move: got $verified want $lightweight_commit" >&2
    exit 1
  }
  [ "$(cat "$consumer_dir/marker.txt")" = "lightweight-tag commit" ] || {
    echo "release consumer $consumer checked out wrong tree after tag move" >&2
    exit 1
  }
done

# Fail-closed check: verify-head-commit rejects a mismatched checkout.
if "$script" verify-head-commit "$git_fixture/release-consumer-registry" "$branch_commit" >/dev/null 2>&1; then
  echo "verify-head-commit unexpectedly accepted mismatched commit" >&2
  exit 1
fi

# Restore v1.0.1 to lightweight_commit before dispatch recovery tests.
git -C "$git_repo" tag -f v1.0.1 "$lightweight_commit"
git -C "$git_repo" push -q --force origin refs/tags/v1.0.1:refs/tags/v1.0.1

# Scenario 2: Manual workflow_dispatch recovery for lightweight tag with a
# same-named branch, tag moved between resolver and downstream consumers, while
# workflow helpers stay on workflow_commit.
checkout_ref_from_remote "$git_fixture/dispatch-lw-helpers" "$workflow_commit"
[ "$("$script" verify-head-commit "$git_fixture/dispatch-lw-helpers" "$workflow_commit")" = "$workflow_commit" ] || {
  echo "dispatch helpers did not stay at workflow commit" >&2
  exit 1
}
checkout_ref_from_remote "$git_fixture/dispatch-lw-resolve" "refs/tags/v1.0.1"
dispatch_lw_sha=$("$script" peel-head-commit "$git_fixture/dispatch-lw-resolve")
[ "$dispatch_lw_sha" = "$lightweight_commit" ] || {
  echo "dispatch lightweight tag resolution selected $dispatch_lw_sha instead of $lightweight_commit" >&2
  exit 1
}
git -C "$git_repo" tag -f v1.0.1 "$branch_commit"
git -C "$git_repo" push -q --force origin refs/tags/v1.0.1:refs/tags/v1.0.1
for consumer in registry package-vsix publish-vscode publish-open-vsx; do
  consumer_dir="$git_fixture/dispatch-lw-$consumer"
  checkout_ref_from_remote "$consumer_dir" "$dispatch_lw_sha"
  verified=$("$script" verify-head-commit "$consumer_dir" "$dispatch_lw_sha")
  [ "$verified" = "$lightweight_commit" ] || {
    echo "dispatch lightweight consumer $consumer drifted after tag move" >&2
    exit 1
  }
done

# Scenario 3: Manual workflow_dispatch recovery for annotated tag with a
# same-named branch, tag moved between resolver and downstream consumers.
checkout_ref_from_remote "$git_fixture/dispatch-ann-resolve" "refs/tags/v1.0.2"
dispatch_ann_sha=$("$script" peel-head-commit "$git_fixture/dispatch-ann-resolve")
[ "$dispatch_ann_sha" = "$annotated_commit" ] || {
  echo "dispatch annotated tag resolution did not peel to $annotated_commit (got $dispatch_ann_sha)" >&2
  exit 1
}
[ "$dispatch_ann_sha" != "$annotated_tag_obj" ] && [ "$dispatch_ann_sha" != "$annotated_branch_commit" ] || {
  echo "dispatch annotated tag resolution returned tag object or branch commit" >&2
  exit 1
}
git -C "$git_repo" tag -f v1.0.2 "$annotated_branch_commit"
git -C "$git_repo" push -q --force origin refs/tags/v1.0.2:refs/tags/v1.0.2
for consumer in registry package-vsix publish-vscode publish-open-vsx; do
  consumer_dir="$git_fixture/dispatch-ann-$consumer"
  checkout_ref_from_remote "$consumer_dir" "$dispatch_ann_sha"
  verified=$("$script" verify-head-commit "$consumer_dir" "$dispatch_ann_sha")
  [ "$verified" = "$annotated_commit" ] || {
    echo "dispatch annotated consumer $consumer drifted after tag move" >&2
    exit 1
  }
done

cleanup_git_fixture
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
    RESOLVE_RELEASE_SOURCE_RESULT|PACKAGE_VSIX_RESULT|PUBLISH_VSCODE_EXTENSION_RESULT|PUBLISH_OPEN_VSX_RESULT) vscode_env+=("$name=success") ;;
    *) vscode_env+=("$name=skipped") ;;
  esac
done
if ! env -i "${vscode_env[@]}" PATH="$PATH" "$script" >/dev/null 2>&1; then
  echo "vscode dispatch did not pass" >&2
  exit 1
fi

for bad in failure cancelled skipped unknown; do
  for name in RESOLVE_RELEASE_SOURCE_RESULT PACKAGE_VSIX_RESULT PUBLISH_VSCODE_EXTENSION_RESULT PUBLISH_OPEN_VSX_RESULT; do
    if env -i "${vscode_env[@]}" "$name=$bad" PATH="$PATH" "$script" >/dev/null 2>&1; then
      echo "vscode dispatch accepted $name=$bad" >&2
      exit 1
    fi
  done
done

mcp_env=(EVENT_NAME=workflow_dispatch TARGET=mcp-registry)
for name in "${jobs[@]}"; do
  case "$name" in
    RESOLVE_RELEASE_SOURCE_RESULT|PUBLISH_MCP_REGISTRY_RESULT) mcp_env+=("$name=success") ;;
    *) mcp_env+=("$name=skipped") ;;
  esac
done
if ! env -i "${mcp_env[@]}" PATH="$PATH" "$script" >/dev/null 2>&1; then
  echo "MCP registry dispatch did not pass" >&2
  exit 1
fi

for bad in failure cancelled skipped unknown; do
  for name in RESOLVE_RELEASE_SOURCE_RESULT PUBLISH_MCP_REGISTRY_RESULT; do
    if env -i "${mcp_env[@]}" "$name=$bad" PATH="$PATH" "$script" >/dev/null 2>&1; then
      echo "MCP registry dispatch accepted $name=$bad" >&2
      exit 1
    fi
  done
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
