#!/usr/bin/env bash
set -euo pipefail

ruby <<'RUBY'
require "json"
require "yaml"

workflow_names = %w[
  ci.yml
  docs.yml
  race.yml
  release.yml
  release_test.yml
  vscode-ci.yml
]

workflow_names.each do |name|
  path = ".github/workflows/#{name}"
  workflow = YAML.load_file(path)
  concurrency = workflow.fetch("concurrency")
  raise "#{name}: missing concurrency" unless concurrency.is_a?(Hash)
  raise "#{name}: missing concurrency group" if concurrency["group"].to_s.empty?
  jobs = workflow.fetch("jobs")
  jobs.each do |job_name, job|
    timeout = job["timeout-minutes"]
    raise "#{name}: #{job_name} missing timeout-minutes" unless timeout.is_a?(Integer) && timeout > 0
  end
end

ci_path = ".github/workflows/ci.yml"
ci = File.read(ci_path)

targets = {
  "FuzzCodecDecode" => "./internal/pagination/",
  "FuzzCanonicalizer" => "./internal/normalization/",
  "FuzzParseLogicalProjectImportPlan" => "./internal/domain/",
  "FuzzNormalizePathIdempotent" => "./internal/domain/",
  "FuzzNormalizeLogicalIdempotent" => "./internal/domain/",
  "FuzzPreparedOverlap" => "./internal/domain/",
  "FuzzOverlapsSymmetric" => "./internal/domain/",
  "FuzzWorkflowPolicyInputValidateNoPanic" => "./internal/domain/",
  "FuzzGateSnapshotFingerprintOrderIndependent" => "./internal/domain/",
  "FuzzEvaluateGateNoPanicAndPartitionsRequirements" => "./internal/domain/",
}

targets.each do |target, package|
  raise "ci.yml: missing exact anchored #{target}" unless ci.include?("go test #{package} -run='^$' -fuzz='^#{target}$'")
end
raise "ci.yml: fuzz target count changed" unless ci.scan(/-fuzz='\^Fuzz/).length == 10
raise "ci.yml: pull_request fuzz budget is not 10s" unless ci.include?('FUZZTIME=10s')
raise "ci.yml: push fuzz budget is not 30s" unless ci.include?('FUZZTIME=30s')

required_ci_steps = [
  'CGO_ENABLED=0 go build -o "$RUNNER_TEMP/rhizome-mcp" .',
  "npm ci",
  "npm run build",
  "git status --porcelain --untracked-files=all -- dist",
  "npx --no-install playwright install --with-deps chromium",
  "npm run test:playground",
  "npm run test:e2e",
  "node --test packages/npm/scripts/publish.test.mjs",
  "bash scripts/install_test.sh",
  "bash demo/demo_state_test.sh",
  "bash scripts/ci_workflow_test.sh",
  "shell: powershell",
  "./scripts/install_windows_test.ps1",
  "golangci/golangci-lint-action@",
  "version: v2.16.0",
  "--enable-only=govet,ineffassign",
]
required_ci_steps.each { |needle| raise "ci.yml: missing #{needle}" unless ci.include?(needle) }
%w[board_live_refresh_test.js board_search_test.js BOARD_TEST_RENDERER].each do |retired|
  raise "ci.yml: stale retired reference #{retired}" if ci.include?(retired)
end
raise "ci.yml: hosted lint step must not override GOOS/GOARCH" if ci.include?("GOOS: linux\n          GOARCH: arm64")
raise "ci.yml: missing pinned govulncheck" unless ci.include?("golang.org/x/vuln/cmd/govulncheck@v1.11.0")

shellcheck_needles = [
  "shellcheck-v0.12.0.linux.x86_64.tar.xz",
  "28827970d4166f58329182a0593f506ea54b40e34f18414ff43392baff9dc754",
  "-x -P demo --severity=warning",
]
shellcheck_needles.each { |needle| raise "ci.yml: missing #{needle}" unless ci.include?(needle) }
%w[
  bash\ scripts/release_archive_test.sh
  bash\ scripts/release_status_test.sh
  node\ --test\ editors/vscode/scripts/package-platforms.test.mjs
  scripts/release-archive.sh
  scripts/release_status.sh
].each { |needle| raise "ci.yml: missing offline release check #{needle}" unless ci.include?(needle) }

vscode_path = ".github/workflows/vscode-ci.yml"
vscode = File.read(vscode_path)
vscode_workflow = YAML.load_file(vscode_path)
predicate = "(github.event_name == 'push' && github.actor != 'dependabot[bot]') || (github.event_name == 'pull_request' && github.event.pull_request.head.repo.full_name == github.repository && github.actor != 'dependabot[bot]' && github.event.pull_request.user.login != 'dependabot[bot]')"
parsed_predicate = vscode_workflow.fetch("jobs").fetch("verify-marketplace-pat").fetch("if")
raise "vscode-ci.yml: marketplace PAT predicate is not parsed from verify-marketplace-pat.if" unless parsed_predicate == predicate
predicate_cases = {
  ["Dependabot PR rerun by human", "pull_request", "human", "dependabot[bot]", true] => false,
  ["Dependabot PR actor", "pull_request", "dependabot[bot]", "human", true] => false,
  ["Dependabot-triggered push", "push", "dependabot[bot]", nil, false] => false,
  ["fork PR", "pull_request", "human", "human", false] => false,
  ["same-repository human PR", "pull_request", "human", "human", true] => true,
  ["trusted push", "push", "human", nil, false] => true,
}
predicate_cases.each do |(label, event, actor, pr_author, same_repo), expected|
  actual = (event == "push" && actor != "dependabot[bot]") ||
    (event == "pull_request" && same_repo &&
      actor != "dependabot[bot]" && pr_author != "dependabot[bot]")
  raise "vscode-ci.yml: #{label} marketplace PAT predicate case failed" unless actual == expected
end

docs_path = ".github/workflows/docs.yml"
docs = File.read(docs_path)
docs_workflow = YAML.load_file(docs_path)
docs_concurrency = docs_workflow.fetch("concurrency")
raise "docs.yml: PR and non-PR docs deployments must share structural group logic" unless docs_concurrency["group"] == "${{ github.event_name == 'pull_request' && format('pages-pr-{0}', github.event.pull_request.number) || 'pages' }}"
raise "docs.yml: PRs must cancel, non-PR deployments must not" unless docs_concurrency["cancel-in-progress"] == "${{ github.event_name == 'pull_request' }}"
raise "docs.yml: shared pages fallback missing" unless docs_concurrency["group"].include?("|| 'pages'")
raise "docs.yml: per-PR pages group missing" unless docs_concurrency["group"].include?("pages-pr-{0}")

release_path = ".github/workflows/release.yml"
release = File.read(release_path)
release_workflow = YAML.load_file(release_path)
release_concurrency = release_workflow.fetch("concurrency")
raise "release.yml: missing fixed release-publication concurrency group" unless release_concurrency["group"] == "release-publication"
raise "release.yml: release concurrency must queue" unless release_concurrency["queue"] == "max"
raise "release.yml: release concurrency must not cancel" unless release_concurrency["cancel-in-progress"] == false
raise "release.yml: publication grep pipeline remains" if release.include?('echo "$OUTPUT" | grep -q "$VERSION"')
raise "release.yml: required fixed grep missing" unless release.include?('grep -Fq -- "$VERSION" <<< "$OUTPUT"')

%w[publish-npm publish-mcp-registry publish-vscode-extension publish-open-vsx].each do |job|
  timeout = release_workflow.fetch("jobs").fetch(job).fetch("timeout-minutes")
  raise "release.yml: #{job} timeout is not generous" unless timeout >= 120
end

jobs = release_workflow.fetch("jobs")
raise "release.yml: resolve-release-source job missing" unless jobs.key?("resolve-release-source")
resolver = jobs.fetch("resolve-release-source")
raise "release.yml: resolve-release-source must be contents read only" unless resolver.fetch("permissions") == {"contents"=>"read"}
raise "release.yml: resolve-release-source outputs changed" unless resolver.fetch("outputs") == {
  "tag" => "${{ steps.resolve-tag.outputs.tag }}",
  "source_sha" => "${{ steps.resolve-source.outputs.source_sha }}",
}
resolver_steps = resolver.fetch("steps")
resolver_workflow_checkout = resolver_steps.find do |step|
  step.fetch("uses", "").match?(/\Aactions\/checkout@[0-9a-f]{40}\z/) &&
    step.fetch("with", {})["path"] == "workflow-source"
end
raise "release.yml: resolve-release-source missing workflow helper checkout" unless resolver_workflow_checkout
raise "release.yml: resolve-release-source workflow helper checkout must use github.sha" unless resolver_workflow_checkout.fetch("with").fetch("ref") == "${{ github.sha }}"
resolver_tag_step = resolver_steps.find { |step| step.fetch("name", "") == "Resolve release tag" }
raise "release.yml: resolve-release-source missing Resolve release tag step" unless resolver_tag_step && resolver_tag_step.fetch("id") == "resolve-tag"
resolver_tag_run = resolver_tag_step.fetch("run")
raise "release.yml: resolve-release-source must validate tags with release_status.sh before GITHUB_OUTPUT" unless resolver_tag_run.include?('validate-npm-tag "$TAG"') && resolver_tag_run.include?('validate-tag "$TAG"') &&
  resolver_tag_run.index('validate-npm-tag "$TAG"') < resolver_tag_run.index('echo "tag=$TAG" >> "$GITHUB_OUTPUT"')
resolver_tag_checkout = resolver_steps.find do |step|
  step.fetch("uses", "").match?(/\Aactions\/checkout@[0-9a-f]{40}\z/) &&
    step.fetch("with", {})["path"] == "release-source"
end
raise "release.yml: resolve-release-source missing workflow_dispatch tag checkout" unless resolver_tag_checkout
raise "release.yml: resolve-release-source tag checkout must only run on workflow_dispatch" unless resolver_tag_checkout.fetch("if").delete(" \t\r\n") == "github.event_name=='workflow_dispatch'"
raise "release.yml: resolve-release-source tag checkout must use qualified refs/tags" unless resolver_tag_checkout.fetch("with").fetch("ref") == "refs/tags/${{ steps.resolve-tag.outputs.tag }}"
resolver_source_step = resolver_steps.find { |step| step.fetch("name", "") == "Resolve immutable source commit" }
raise "release.yml: resolve-release-source missing source commit step" unless resolver_source_step && resolver_source_step.fetch("id") == "resolve-source"
resolver_source_run = resolver_source_step.fetch("run")
raise "release.yml: resolve-release-source must bind release events to github.sha via verify-head-commit" unless resolver_source_step.fetch("env").fetch("EVENT_SHA") == "${{ github.sha }}" &&
  resolver_source_run.include?('verify-head-commit "$GITHUB_WORKSPACE/workflow-source" "$EVENT_SHA"')
raise "release.yml: resolve-release-source must peel dispatch tag via peel-head-commit" unless resolver_source_run.include?('peel-head-commit "$GITHUB_WORKSPACE/release-source"')

resolved_sha_ref = "${{ needs.resolve-release-source.outputs.source_sha }}"
%w[build-release-assets verify upload-release-assets npm-launcher publish-npm].each do |job_name|
  job = jobs.fetch(job_name)
  raise "release.yml: #{job_name} must depend on resolve-release-source" unless Array(job.fetch("needs")).include?("resolve-release-source")
  checkouts = job.fetch("steps").select { |step| step.fetch("uses", "").match?(/\Aactions\/checkout@[0-9a-f]{40}\z/) }
  raise "release.yml: #{job_name} missing checkout" unless checkouts.length == 1
  raise "release.yml: #{job_name} must check out resolved immutable source_sha" unless checkouts.first.fetch("with", {})["ref"] == resolved_sha_ref
end
build_step = jobs.fetch("build-release-assets").fetch("steps").find { |step| step.fetch("name", "") == "Build archive" }
raise "release.yml: build-release-assets must bind main.commit to resolved source_sha" unless build_step &&
  build_step.fetch("env").fetch("SOURCE_SHA") == resolved_sha_ref &&
  build_step.fetch("run").include?('verify-head-commit . "$SOURCE_SHA"') &&
  build_step.fetch("run").include?('-X main.commit=${SOURCE_SHA}')

raise "release.yml: package-vsix job missing" unless jobs.key?("package-vsix")
package = jobs.fetch("package-vsix")
raise "release.yml: package-vsix must depend on resolve-release-source and upload-release-assets" unless Array(package.fetch("needs")).sort == %w[resolve-release-source upload-release-assets].sort
raise "release.yml: package-vsix must be contents read only" unless package.fetch("permissions") == {"contents"=>"read"}

publish_npm = jobs.fetch("publish-npm")
raise "release.yml: publish-npm must depend on resolve-release-source, build, launcher, and verify" unless Array(publish_npm.fetch("needs")).sort == %w[resolve-release-source build-release-assets npm-launcher verify].sort
upload = jobs.fetch("upload-release-assets")
raise "release.yml: upload-release-assets must depend on resolve-release-source and verify" unless Array(upload.fetch("needs")).sort == %w[resolve-release-source verify].sort
registry = jobs.fetch("publish-mcp-registry")
raise "release.yml: registry must depend on resolve-release-source and publish-npm" unless Array(registry.fetch("needs")).sort == %w[resolve-release-source publish-npm].sort
raise "release.yml: registry condition must require resolve-release-source success" unless registry.fetch("if").include?("needs.resolve-release-source.result == 'success'") &&
  registry.fetch("if").include?("needs.publish-npm.result == 'skipped'")
registry_steps = registry.fetch("steps")
registry_workflow_checkout = registry_steps.find do |step|
  step.fetch("uses", "").match?(/\Aactions\/checkout@[0-9a-f]{40}\z/) &&
    step.fetch("with", {})["path"] == "workflow-source"
end
raise "release.yml: registry missing workflow revision helper checkout" unless registry_workflow_checkout
raise "release.yml: registry workflow helper checkout must use github.sha" unless registry_workflow_checkout.fetch("with").fetch("ref") == "${{ github.sha }}"
registry_tag_step = registry_steps.find { |step| step.fetch("name", "") == "Validate release tag" }
raise "release.yml: registry missing fixed npm tag validator" unless registry_tag_step
registry_tag_run = registry_tag_step.fetch("run")
raise "release.yml: registry must invoke validate-npm-tag" unless registry_tag_run.include?("validate-npm-tag \"$TAG\"")
raise "release.yml: registry retains Marketplace numeric caps" if registry_tag_run.include?("decimal_le") || registry_tag_run.include?("BASH_REMATCH")
raise "release.yml: registry release tag step must write a tag output" unless registry_tag_run.include?('echo "tag=$TAG" >> "$GITHUB_OUTPUT"') && registry_tag_step.fetch("id") == "resolve-tag"
registry_release_checkouts = registry_steps.select do |step|
  step.fetch("uses", "").match?(/\Aactions\/checkout@[0-9a-f]{40}\z/) &&
    step.fetch("with", {})["path"] == "release-source"
end
raise "release.yml: registry missing dedicated immutable-commit release-source checkout" unless registry_release_checkouts.length == 1
raise "release.yml: registry release checkout must use resolved immutable source_sha" unless registry_release_checkouts.first.fetch("with").fetch("ref") == resolved_sha_ref

%w[publish-vscode-extension publish-open-vsx].each do |job|
  publisher = jobs.fetch(job)
  raise "release.yml: #{job} must depend on resolve-release-source and package-vsix" unless Array(publisher.fetch("needs")).sort == %w[resolve-release-source package-vsix].sort
end
raise "release.yml: package-vsix condition does not allow successful real upload or targeted dispatch recovery" unless package.fetch("if").include?("needs.resolve-release-source.result == 'success'") && package.fetch("if").include?("needs.upload-release-assets.result == 'success'") && package.fetch("if").include?("inputs.target == 'vscode'") && package.fetch("if").include?("needs.upload-release-assets.result == 'skipped'")
%w[publish-vscode-extension publish-open-vsx].each do |job|
  publisher = jobs.fetch(job)
  raise "release.yml: #{job} does not require resolve-release-source and package-vsix success" unless publisher.fetch("if").include?("needs.resolve-release-source.result == 'success'") && publisher.fetch("if").include?("needs.package-vsix.result == 'success'")
end
raise "release.yml: npm launcher missing resolve-release-source and build-release-assets dependencies" unless Array(jobs.fetch("npm-launcher").fetch("needs")).sort == %w[resolve-release-source build-release-assets].sort
raise "release.yml: shared VSIX artifact name changed" unless release.include?("name: vsix-packages")
raise "release.yml: binary artifact pattern may match shared VSIX artifact" unless release.include?("pattern: release-*") && !release.include?("pattern: vsix-packages")
raise "release.yml: preexisting archive step must not claim verified source provenance" if release.include?("Download verified release archives")

# Only resolve-release-source may check out refs/tags/..., and only on workflow_dispatch.
jobs.each do |job_name, job|
  next if job_name == "resolve-release-source"
  job.fetch("steps").each do |step|
    next unless step.fetch("uses", "").match?(/\Aactions\/checkout@[0-9a-f]{40}\z/)
    ref = step.fetch("with", {})["ref"].to_s
    raise "release.yml: downstream job #{job_name} must not check out mutable tag ref #{ref}" if ref.include?("refs/tags/")
  end
end

raise "release.yml: npm fixed CLI missing" unless release.include?("npm install -g npm@11.21.3")
raise "release.yml: duplicate Go build remains in npm launcher" if release.include?("CGO_ENABLED=0 go build")
raise "release.yml: release archive unsafe deletion remains" if release.include?("rm -rf")

status_job = jobs.fetch("release-status")
status_checkout = status_job.fetch("steps").first
raise "release.yml: status job missing workflow revision checkout" unless status_checkout.fetch("uses").match?(/\Aactions\/checkout@[0-9a-f]{40}\z/) && status_checkout.fetch("with").fetch("ref") == "${{ github.sha }}"
raise "release.yml: status job must invoke fixed script" unless status_job.fetch("steps").any? { |step| step.fetch("run", "").include?("bash scripts/release_status.sh") }
raise "release.yml: status script is dynamic" if status_job.fetch("steps").any? { |step| step.fetch("run", "").include?("job_result()") }
required_status_needs = %w[resolve-release-source build-release-assets verify upload-release-assets npm-launcher package-vsix publish-npm publish-mcp-registry publish-vscode-extension publish-open-vsx]
raise "release.yml: release-status needs set changed" unless status_job.fetch("needs").sort == required_status_needs.sort
raise "release.yml: release-status is not always()" unless status_job.fetch("if").delete(" \t\r\n") == "always()"
status_step = status_job.fetch("steps").find { |step| step.fetch("name", "") == "Check publish job results" }
required_status_env = {
 "EVENT_NAME" => "${{ github.event_name }}",
 "TARGET" => "${{ inputs.target }}",
 "RESOLVE_RELEASE_SOURCE_RESULT" => "${{ needs.resolve-release-source.result }}",
 "BUILD_RELEASE_ASSETS_RESULT" => "${{ needs.build-release-assets.result }}",
 "VERIFY_RESULT" => "${{ needs.verify.result }}",
 "UPLOAD_RELEASE_ASSETS_RESULT" => "${{ needs.upload-release-assets.result }}",
 "NPM_LAUNCHER_RESULT" => "${{ needs.npm-launcher.result }}",
 "PACKAGE_VSIX_RESULT" => "${{ needs.package-vsix.result }}",
 "PUBLISH_NPM_RESULT" => "${{ needs.publish-npm.result }}",
 "PUBLISH_MCP_REGISTRY_RESULT" => "${{ needs.publish-mcp-registry.result }}",
 "PUBLISH_VSCODE_EXTENSION_RESULT" => "${{ needs.publish-vscode-extension.result }}",
 "PUBLISH_OPEN_VSX_RESULT" => "${{ needs.publish-open-vsx.result }}"
}
raise "release.yml: release-status env set changed" unless status_step.fetch("env") == required_status_env

stamp = jobs.fetch("stamp-plugin-manifest")
raise "release.yml: stamp must require release-status" unless Array(stamp.fetch("needs")) == ["release-status"]
raise "release.yml: stamp must require real release event" unless stamp.fetch("if").delete(" \t\r\n") == "github.event_name=='release'"

%w[Linux/X64 Linux/ARM64 macOS/X64 macOS/ARM64 Windows/X64 Windows/ARM64].each do |mapping|
  raise "release.yml: missing runner mapping #{mapping}" unless release.include?(mapping)
end
raise "release.yml: unknown runner mapping fails explicitly" unless release.include?("Unsupported runner OS/arch:")
raise "release.yml: npm launcher does not chmod extracted POSIX binary" unless release.include?('chmod 0755 "$destination"')
raise "release.yml: VSIX publisher manual sidecar parsing remains" if release.include?("tr -d '[:space:]'")

%w[package-vsix publish-vscode-extension publish-open-vsx].each do |job_name|
  job = jobs.fetch(job_name)
  steps = job.fetch("steps")
  workflow_checkouts = steps.select do |step|
    step.fetch("uses", "").match?(/\Aactions\/checkout@[0-9a-f]{40}\z/) &&
      step.fetch("with", {})["path"] == "workflow-source"
  end
  release_checkouts = steps.select do |step|
    step.fetch("uses", "").match?(/\Aactions\/checkout@[0-9a-f]{40}\z/) &&
      step.fetch("with", {})["path"] == "release-source"
  end
  raise "release.yml: #{job_name} missing dedicated workflow-source checkout" unless workflow_checkouts.length == 1
  raise "release.yml: #{job_name} workflow checkout must use github.sha" unless workflow_checkouts.first.fetch("with").fetch("ref") == "${{ github.sha }}"
  raise "release.yml: #{job_name} missing dedicated release-source checkout" unless release_checkouts.length == 1
  raise "release.yml: #{job_name} release checkout must use resolved immutable source_sha" unless release_checkouts.first.fetch("with").fetch("ref") == resolved_sha_ref

  resolve = steps.find { |step| step.fetch("name", "") == "Resolve release tag" }
  raise "release.yml: #{job_name} missing Resolve release tag step" unless resolve
  resolve_run = resolve.fetch("run")
  validate_pos = resolve_run.index("bash workflow-source/scripts/release_status.sh validate-tag \"$TAG\"")
  output_pos = resolve_run.index('echo "tag=$TAG" >> "$GITHUB_OUTPUT"')
  raise "release.yml: #{job_name} must validate tag with workflow revision helper" unless validate_pos
  raise "release.yml: #{job_name} writes GITHUB_OUTPUT before validation" unless output_pos && validate_pos < output_pos
  raise "release.yml: #{job_name} retains inline tag syntax validation" if resolve_run.include?("BASH_REMATCH") || resolve_run.include?("newline characters")

  setup_node = steps.find { |step| step.fetch("uses", "").start_with?("actions/setup-node@") }
  raise "release.yml: #{job_name} missing setup-node" unless setup_node
  raise "release.yml: #{job_name} setup-node cache is not release-source lockfile" unless setup_node.fetch("with").fetch("cache-dependency-path") == "release-source/editors/vscode/package-lock.json"
  raise "release.yml: #{job_name} editor dependencies not from release-source" unless steps.any? { |step| step.fetch("working-directory", "") == "release-source/editors/vscode" && step.fetch("run", "").include?("npm ci") }

  workflow_checkout_pos = steps.index { |step| step.fetch("with", {})["path"] == "workflow-source" }
  resolve_tag_pos = steps.index { |step| step.fetch("name", "") == "Resolve release tag" }
  validate_source_pos = steps.index { |step| step.fetch("name", "") == "Validate immutable source commit" }
  release_checkout_pos = steps.index { |step| step.fetch("with", {})["path"] == "release-source" }
  setup_node_pos = steps.index { |step| step.fetch("uses", "").start_with?("actions/setup-node@") }
  raise "release.yml: #{job_name} immutable source checkout order changed" unless workflow_checkout_pos && resolve_tag_pos && validate_source_pos && release_checkout_pos && setup_node_pos &&
    workflow_checkout_pos < resolve_tag_pos && resolve_tag_pos < validate_source_pos &&
    validate_source_pos < release_checkout_pos && release_checkout_pos < setup_node_pos
  source_validator = steps.fetch(validate_source_pos)
  raise "release.yml: #{job_name} source SHA must come from resolve-release-source" unless source_validator.fetch("env").fetch("SOURCE_SHA") == resolved_sha_ref
  raise "release.yml: #{job_name} must validate source SHA with release_status.sh" unless source_validator.fetch("run").include?('validate-sha "$SOURCE_SHA"')
  if job_name != "package-vsix"
    raise "release.yml: #{job_name} must also cross-check package-vsix source_sha" unless source_validator.fetch("env").fetch("PACKAGE_SOURCE_SHA") == "${{ needs.package-vsix.outputs.source_sha }}" &&
      source_validator.fetch("run").include?('"$SOURCE_SHA" != "$PACKAGE_SOURCE_SHA"')
  end
end

package_job = jobs.fetch("package-vsix")
raise "release.yml: package-vsix missing source_sha job output" unless package_job.fetch("outputs") == {"source_sha"=>"${{ steps.resolve-source.outputs.source_sha }}"}
package_steps = package_job.fetch("steps")
resolve_source = package_steps.find { |step| step.fetch("name", "") == "Resolve immutable source commit" }
raise "release.yml: package-vsix missing immutable source commit verification" unless resolve_source
raise "release.yml: package-vsix source verifier missing fixed step id" unless resolve_source.fetch("id") == "resolve-source"
resolve_source_run = resolve_source.fetch("run")
raise "release.yml: package-vsix source verifier does not verify checked-out commit" unless resolve_source_run.include?('verify-head-commit "$GITHUB_WORKSPACE/release-source" "$EXPECTED_SHA"')
raise "release.yml: package-vsix source verifier does not write step output" unless resolve_source_run.include?('echo "source_sha=$SOURCE_SHA" >> "$GITHUB_OUTPUT"')
workflow_checkout_pos = package_steps.index { |step| step.fetch("with", {})["path"] == "workflow-source" }
resolve_tag_pos = package_steps.index { |step| step.fetch("name", "") == "Resolve release tag" }
release_checkout_pos = package_steps.index { |step| step.fetch("with", {})["path"] == "release-source" }
resolve_source_pos = package_steps.index { |step| step.fetch("name", "") == "Resolve immutable source commit" }
setup_node_pos = package_steps.index { |step| step.fetch("uses", "").start_with?("actions/setup-node@") }
raise "release.yml: package-vsix source resolution order changed" unless workflow_checkout_pos && resolve_tag_pos && release_checkout_pos && resolve_source_pos && setup_node_pos &&
  workflow_checkout_pos < resolve_tag_pos && resolve_tag_pos < release_checkout_pos &&
  release_checkout_pos < resolve_source_pos && resolve_source_pos < setup_node_pos
raise "release.yml: package-vsix packaging script is not release-source" unless package_job.fetch("steps").any? { |step| step.fetch("run", "").to_s.include?("$GITHUB_WORKSPACE/release-source/editors/vscode/scripts/package-platforms.mjs") }
raise "release.yml: package-vsix archives are not from release-source" unless package_job.fetch("steps").any? { |step| step.fetch("run", "").to_s.include?("$GITHUB_WORKSPACE/release-source/dist") }
raise "release.yml: package-vsix helper is not workflow-source" unless package_job.fetch("steps").any? { |step| step.fetch("run", "").to_s.include?("$GITHUB_WORKSPACE/workflow-source/scripts/release-archive.sh") }

%w[publish-vscode-extension publish-open-vsx].each do |job_name|
  publisher = jobs.fetch(job_name)
  raise "release.yml: #{job_name} VSIX verification is not workflow-source helper" unless publisher.fetch("steps").any? { |step| step.fetch("run", "").to_s.include?("$GITHUB_WORKSPACE/workflow-source/scripts/release-archive.sh") && step.fetch("run", "").to_s.include?('verify "$f"') }
end

workflow_files = %w[ci.yml docs.yml race.yml release.yml release_test.yml vscode-ci.yml]
expected_actions = %w[
  actions/checkout
  actions/setup-go
  actions/setup-node
  actions/upload-artifact
  actions/download-artifact
  actions/github-script
  actions/configure-pages
  actions/upload-pages-artifact
  actions/deploy-pages
  vladopajic/go-test-coverage
  golangci/golangci-lint-action
]
seen_actions = []
workflow_files.each do |name|
  text = File.read(".github/workflows/#{name}")
  text.scan(/uses:\s*([A-Za-z0-9_.\/-]+)@([^\s#]+)/).each do |action, ref|
    raise "#{name}: unrecognized external action #{action}" unless expected_actions.include?(action)
    raise "#{name}: #{action} is not pinned to 40 lowercase hex" unless ref =~ /\A[0-9a-f]{40}\z/
    seen_actions << action
  end
  text.each_line do |line|
    next unless line.include?("uses:")
    next unless line =~ /uses:\s*[A-Za-z0-9_.\/-]+@/
    raise "#{name}: external action lacks same-line version comment" unless line =~ /@[0-9a-f]{40}\s+#\s*v/
  end
end
missing_actions = expected_actions - seen_actions.uniq
raise "workflow action set missing expected refs: #{missing_actions.join(', ')}" unless missing_actions.empty?

dependabot_path = ".github/dependabot.yml"
raise "missing Dependabot configuration" unless File.exist?(dependabot_path)
dependabot = YAML.load_file(dependabot_path)
updates = dependabot.fetch("updates")
pairs = updates.map { |entry| [entry.fetch("package-ecosystem"), entry.fetch("directory")] }
raise "Dependabot directory entries overlap" unless pairs.uniq.length == pairs.length
expected_pairs = [
  ["github-actions", "/"],
  ["gomod", "/"],
  ["npm", "/site"],
  ["npm", "/editors/vscode"],
]
raise "Dependabot ecosystem/directory set changed" unless pairs.sort == expected_pairs.sort
expected_manifests = [
  "go.mod",
  "site/package.json",
  "editors/vscode/package.json",
  "packages/npm/rhizome-mcp/package.json",
  "packages/npm/darwin-x64/package.json",
  "packages/npm/darwin-arm64/package.json",
  "packages/npm/linux-x64/package.json",
  "packages/npm/linux-arm64/package.json",
  "packages/npm/win32-x64/package.json",
  "packages/npm/win32-arm64/package.json",
]
expected_manifests.each { |path| raise "Dependabot expected manifest missing: #{path}" unless File.exist?(path) }
raise "Dependabot must weekly" unless updates.all? { |entry| entry.dig("schedule", "interval") == "weekly" }
dependency_fields = %w[dependencies devDependencies optionalDependencies peerDependencies]
expected_manifests.grep(%r{\Apackages/npm/}).each do |manifest_path|
  manifest = JSON.parse(File.read(manifest_path))
  dependency_fields.each do |field|
    dependencies = manifest.fetch(field, {})
    raise "#{manifest_path}: #{field} must be an object" unless dependencies.is_a?(Hash)
    dependencies.each_key do |name|
      next if manifest_path == "packages/npm/rhizome-mcp/package.json" &&
        field == "optionalDependencies" && name.start_with?("@rhizome-mcp/")
      raise "#{manifest_path}: add Dependabot coverage for #{field} dependency #{name}"
    end
  end
end

ci_workflow = YAML.load_file(ci_path)
ci_workflow.fetch("concurrency")
raise "ci.yml: coverage queue:max changed" unless ci.include?("group: coverage-badges\n      queue: max")

puts "CI workflow offline assertions passed"
RUBY
