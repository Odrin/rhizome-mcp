#!/usr/bin/env bash
set -euo pipefail

ruby <<'RUBY'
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
  "node --test \\\n            internal/adapters/cli/board_live_refresh_test.js \\\n            internal/adapters/cli/board_search_test.js",
  "node --test packages/npm/scripts/publish.test.mjs",
  "bash scripts/install_test.sh",
  "bash demo/demo_state_test.sh",
  "bash scripts/ci_workflow_test.sh",
  "shell: powershell",
  "./scripts/install_windows_test.ps1",
  "golangci/golangci-lint-action@ba0d7d2ec06a0ea1cb5fa41b2e4a3ab91d21278a # v9",
  "version: v2.16.0",
  "--enable-only=govet,ineffassign",
]
required_ci_steps.each { |needle| raise "ci.yml: missing #{needle}" unless ci.include?(needle) }
raise "ci.yml: hosted lint step must not override GOOS/GOARCH" if ci.include?("GOOS: linux\n          GOARCH: arm64")
raise "ci.yml: missing pinned govulncheck" unless ci.include?("golang.org/x/vuln/cmd/govulncheck@v1.11.0")

shellcheck_needles = [
  "shellcheck-v0.12.0.linux.x86_64.tar.xz",
  "28827970d4166f58329182a0593f506ea54b40e34f18414ff43392baff9dc754",
  "-x -P demo --severity=warning",
]
shellcheck_needles.each { |needle| raise "ci.yml: missing #{needle}" unless ci.include?(needle) }

vscode_path = ".github/workflows/vscode-ci.yml"
vscode = File.read(vscode_path)
vscode_workflow = YAML.load_file(vscode_path)
predicate = "github.event_name == 'push' || (github.event_name == 'pull_request' && github.event.pull_request.head.repo.full_name == github.repository)"
parsed_predicate = vscode_workflow.fetch("jobs").fetch("verify-marketplace-pat").fetch("if")
raise "vscode-ci.yml: marketplace PAT predicate is not parsed from verify-marketplace-pat.if" unless parsed_predicate == predicate
predicate_cases = {
  ["push", false] => true,
  ["push", true] => true,
  ["pull_request", true] => true,
  ["pull_request", false] => false,
}
predicate_cases.each do |(_event, same_repo), expected|
  event = _event
  actual = (event == "push") || (event == "pull_request" && same_repo)
  raise "vscode-ci.yml: marketplace PAT predicate case failed" unless actual == expected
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

ci_workflow = YAML.load_file(ci_path)
ci_workflow.fetch("concurrency")
raise "ci.yml: coverage queue:max changed" unless ci.include?("group: coverage-badges\n      queue: max")

puts "CI workflow offline assertions passed"
RUBY
