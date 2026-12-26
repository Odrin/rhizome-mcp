<p align="center">
  <img src="site/assets/rhizome-mcp-logo.png" alt="rhizome-mcp logo" width="420">
</p>

<p align="center">
  <a href="https://github.com/Odrin/rhizome-mcp/actions/workflows/ci.yml"><img src="https://github.com/Odrin/rhizome-mcp/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/Odrin/rhizome-mcp/actions/workflows/ci.yml"><img src="https://img.shields.io/endpoint?url=https%3A%2F%2Fraw.githubusercontent.com%2FOdrin%2Frhizome-mcp%2Fbadges%2Funit-coverage.json" alt="Unit test coverage"></a>
  <a href="https://github.com/Odrin/rhizome-mcp/actions/workflows/ci.yml"><img src="https://img.shields.io/endpoint?url=https%3A%2F%2Fraw.githubusercontent.com%2FOdrin%2Frhizome-mcp%2Fbadges%2Fintegration-coverage.json" alt="Integration test coverage"></a>
  <a href="https://github.com/Odrin/rhizome-mcp/releases"><img src="https://img.shields.io/github/v/release/Odrin/rhizome-mcp?sort=semver" alt="Latest release"></a>
  <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/Odrin/rhizome-mcp" alt="Go version"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/Odrin/rhizome-mcp" alt="License"></a>
  <a href="https://www.npmjs.com/package/rhizome-mcp"><img src="https://img.shields.io/npm/v/rhizome-mcp" alt="npm"></a>
  <a href="https://www.npmjs.com/package/rhizome-mcp"><img src="https://img.shields.io/npm/dm/rhizome-mcp" alt="npm downloads"></a>
  <a href="https://registry.modelcontextprotocol.io"><img src="https://img.shields.io/badge/dynamic/json?url=https%3A%2F%2Fregistry.modelcontextprotocol.io%2Fv0%2Fservers%3Fsearch%3Dio.github.Odrin%252Frhizome-mcp%26version%3Dlatest&query=%24.servers%5B0%5D.server.version&label=MCP%20Registry&prefix=v&color=8A2BE2" alt="MCP Registry"></a>
</p>

**When a coding agent dies mid-task, the task frees itself.**

**rhizome-mcp** gives autonomous coding agents crash-safe task coordination over MCP: claims are renewable expiring leases, `in_progress` is derived — never stored — and an interrupted attempt hands its checkpoint to whichever session picks the work up next. One static Go binary, one SQLite database per project. No daemon, no accounts, no cloud.

It works with agents from different products at once — Claude Code, Codex, GitHub Copilot, VS Code, and any other MCP-compatible client — giving them one shared, durable view of project work.

<p align="center">
  <img src="site/assets/demo/lease-expiry.gif" alt="Two agent sessions on one issue: the second claim is denied with ACTIVE_ATTEMPT_EXISTS, the first agent dies, its lease expires, and the second session claims the issue and resumes from the checkpoint" width="820">
</p>
<p align="center"><em>Recorded from real server output by <a href="demo/README.md"><code>demo/record.sh</code></a> — nothing staged.</em></p>

**[Why](#why)** · **[How it compares](#how-it-compares)** · **[Quick start](#quick-start)** · **[Monitor your project](#monitor-your-project)** · **[MCP surface](#mcp-surface)** · **[Documentation](#documentation)**

## Why

AI coding agents are concurrent, context-limited, and interruptible. A `TODO.md` or a single chat context doesn't survive that. rhizome-mcp is built around those failure modes:

- **Crash-safe claiming.** Issues are claimed atomically with renewable leases. `in_progress` is never a stored status — it is derived from an active lease, so a vanished agent can't lock an issue forever. When the lease expires, the issue becomes claimable again. A partial unique index guarantees at most one active attempt per issue at the database level.
- **Token-efficient by contract.** Compact list projections (a 100-issue page stays under 64 KB — enforced by an integration test), graph nodes that exclude free-text bodies at the SQL layer, snippet-only search, delta sync via event IDs, and a bounded single-call work-context package.
- **Durable project memory.** Checkpoints with next steps, supersedable decision records, append-only event history, and FTS5 full-text search across issues, comments, decisions, and notes. A fresh session resumes from the last checkpoint instead of re-deriving state.
- **Planning and dependency graphs.** Cycle-checked `blocks` relations, epics, claimable entry-point highlighting, and atomic batch planning (up to 50 issues, 100 relations, and 20 decisions in one all-or-nothing transaction).
- **Review workflow.** Review requests pin an exact issue version and event position; approving changed code is structurally impossible — a stale request can only be superseded and re-pinned.

  <details>
  <summary>Watch a stale approval get refused</summary>
  <p align="center"><img src="site/assets/demo/review-superseded.gif" alt="A review request pinned to version 2 refuses approval after the issue moves to version 3; replace_review_request supersedes it into a successor pinned to the new version" width="820"></p>
  </details>
- **Resource reservations.** A claim can atomically reserve files, directories, globs, or logical resources (a port, a migration window, a deploy slot); an overlapping claim fails fast with the holder and its lease expiry named, instead of two agents colliding later.

  <details>
  <summary>Watch a reservation conflict fail a claim atomically</summary>
  <p align="center"><img src="site/assets/demo/reservation-conflict.gif" alt="An overlapping resource reservation fails the whole claim with RESOURCE_RESERVATION_CONFLICT, naming the holding attempt and its lease expiry" width="820"></p>
  </details>
- **Concurrency discipline throughout.** Optimistic versioning on mutations, replay-safe idempotency keys, stable machine-actionable error codes.
- **Human observability without a server.** `rhizome-mcp board` prints live leases, blockers, and the review queue, or writes a self-contained HTML snapshot; the CLI reads everything as tables, JSON, or Mermaid.

This repository tracks its own backlog through the server it ships — work is selected, claimed, checkpointed, and reviewed via rhizome-mcp itself ([AGENTS.md](AGENTS.md)).

**Use it when** several agent sessions (or several agent products) work the same repository over time and you need handoffs, parallel work, and recovery after crashes or context limits.

**Skip it if** you need a hosted multi-user tracker with auth, permissions, and a web UI — this is a local single-developer tool by design.

## How it compares

Compare agent task trackers on guarantees under failure, not on feature lists — local-first SQLite storage and MCP support are table stakes in this category.

| When things go wrong | rhizome-mcp | beads | Kata | Guild |
| --- | --- | --- | --- | --- |
| Task frees itself after a crash | **Yes** — expiring lease, derived status | Via external `bd reclaim` | Opt-in (`--ttl`) | No |
| Double-claim prevented at the storage layer | **Yes** | Atomic claim | Atomic claim | Atomic claim |
| Stale review approval impossible | **Yes** — version-pinned | No | No | No |
| Response sizes bounded by a tested contract | **Yes** — ≤ 64 KiB / 100 issues | No | No | No |
| Interrupted attempt resumable by another session | **Yes** — checkpoints | Notes only | Issue metadata | Note only |

Full comparison with sources, pinned versions, and honest "choose X if" guidance: **[How rhizome-mcp compares](https://odrin.github.io/rhizome-mcp/compare/)**.

## Quick start

### Install and run

Choose the approach that matches your workflow:

#### Zero-install trial via npm

Try `rhizome-mcp` immediately with no separate binary install, no Go toolchain:

```bash
npx rhizome-mcp serve
```

Works with any MCP client. See [packages/npm/README.md](packages/npm/README.md) for platform coverage. Great for quick evaluation.

#### Claude Code plugin

```
/plugin marketplace add Odrin/rhizome-mcp
/plugin install rhizome-mcp@rhizome
```

Registers the MCP server (via `npx`, no binary install) and adds the `rhizome-task-workflow` and `rhizome-execution-plan` skills. Each repository you track still needs a one-time `npx rhizome-mcp init` in its root.

#### VS Code

Install [Rhizome MCP](https://marketplace.visualstudio.com/items?itemName=odrin.rhizome-mcp) (`odrin.rhizome-mcp`) from the Marketplace or [Open VSX](https://open-vsx.org/extension/odrin/rhizome-mcp). The extension bundles the platform binary, registers the MCP server automatically, and adds `Rhizome: Initialize Project` to the Command Palette. No terminal, no `mcp.json` editing. Details: [docs/10-vscode-extension.md](docs/10-vscode-extension.md).

Prefer a standalone binary with a plain `mcp.json` entry instead? Install the binary below and use this one-click link: [Add to VS Code](vscode:mcp/install?%7B%22name%22%3A%22rhizome-mcp%22%2C%22type%22%3A%22stdio%22%2C%22command%22%3A%22rhizome-mcp%22%2C%22args%22%3A%5B%22serve%22%5D%7D).

#### Native binary installer

Download and install a release binary for your platform. Verifies checksums, installs to `~/.local/bin` by default:

```bash
curl -fsSL https://raw.githubusercontent.com/Odrin/rhizome-mcp/main/scripts/install.sh | sh
```

```powershell
irm https://raw.githubusercontent.com/Odrin/rhizome-mcp/main/scripts/install.ps1 | iex
```

#### Official MCP Registry

Use `rhizome-mcp` via the official MCP Registry, available in the [Model Context Protocol registry](https://registry.modelcontextprotocol.io) as `io.github.Odrin/rhizome-mcp` for clients that consume the registry.

### Initialize and connect

Initialize tracking inside your repository:

```bash
rhizome-mcp init
```

Then register the server with your MCP client. Automated setup for common clients:

```bash
rhizome-mcp connect claude    # Claude Code
rhizome-mcp connect codex     # Codex
rhizome-mcp connect vscode    # VS Code (if using standalone binary instead of extension)
rhizome-mcp connect cursor    # Cursor
rhizome-mcp connect windsurf  # Windsurf (~/.codeium/windsurf/mcp_config.json)
rhizome-mcp connect zed       # Zed
rhizome-mcp connect gemini    # Gemini CLI
rhizome-mcp connect json      # Template for any other client
```

Use `--print` for a dry run, `--global` for a user-wide projectless
registration (omitting `--project-root` and skipping project discovery;
`vscode --global` requires `--print` since VS Code MCP config is
workspace-scoped), `--project-root PATH` to target a repository explicitly,
and `--profile` or `--toolsets` to bake an exposure filter into the generated
`serve` arguments. By default, `connect` discovers your project's actual root
(walking up from the current directory the same way `serve` does) and pins
it with `--project-root`, so the written config works regardless of which
subdirectory an MCP client later launches the server from. All eight targets
(`claude`, `codex`, `vscode`, `cursor`, `windsurf`, `zed`, `gemini`, `json`)
agree on this. The manual equivalent for any MCP client, matching `connect`'s
own server key:

```json
{
  "mcpServers": {
    "rhizome-mcp": {
      "command": "/absolute/path/to/rhizome-mcp",
      "args": ["serve", "--project-root", "/absolute/path/to/your/repository"]
    }
  }
}
```

or, via `npx`, without installing a binary at all:

```json
{
  "mcpServers": {
    "rhizome-mcp": {
      "command": "npx",
      "args": ["-y", "rhizome-mcp", "serve", "--project-root", "/absolute/path/to/your/repository"]
    }
  }
}
```

`connect` detects when it is itself running through the `npx rhizome-mcp`
wrapper and automatically emits this `npx` form instead of the wrapper's
resolved binary path, which lives in the npx cache and goes stale on
eviction or a version bump. A config written with a resolved absolute path
(the default otherwise) is machine-specific and not meant to be checked in
and shared across machines; pass `connect TARGET --command` to instead emit
a bare `rhizome-mcp` command name that relies on `PATH`, for a portable
config you do intend to share, provided every machine that uses it has
`rhizome-mcp` on `PATH`.

Stdio is the default transport; protocol output goes to stdout, logs to
stderr.

That's it — connected agents start with `open_project` using `project_root` (the absolute repository root when sharing a filesystem with the server) or `project_id` (from `.agent-tracker.json` when the server runs on another host, e.g. stdio over SSH) — or `get_project(project_ref)` equivalently — retain its `project_ref`, and pass that reference to later project-scoped calls. See [the agent workflow guide](.github/skills/rhizome-task-workflow/references/agent-workflow.md) for the complete workflow. The returned metadata links the `rhizome://guides/agent-workflow`, `rhizome://guides/issue-lifecycle`, and `rhizome://guides/multi-agent-handoff` resources, and repository agents can load the `rhizome-task-workflow` skill from `.github/skills/`.

#### Install the agent workflow skill

For agents that support the open [Agent Skills](https://agentskills.io/) format, install `rhizome-task-workflow` with the npm-distributed [`skills`](https://skills.sh/) CLI:

```bash
npx skills add Odrin/rhizome-mcp --skill rhizome-task-workflow
```

Run the command in a project for a project-scoped installation, or add `--global` to make the skill available across projects. The skill teaches compatible agents how to select, claim, checkpoint, hand off, and finish Rhizome work. It complements the MCP server; it does not install the `rhizome-mcp` binary or configure an MCP connection.

#### MCP server-provided skills

Compatible MCP hosts on protocol `2026-07-28` can discover and retrieve two
public skills directly from the Rhizome server. See the
[Skills extension overview](https://modelcontextprotocol.io/extensions/skills/overview)
and [Rhizome's wire contract](docs/03-mcp-tools.md#15-skills-extension).
Discovery advertises `io.modelcontextprotocol/skills`, then a host may call
`skills/list`, `skills/get`, and `resources/read` using the exact entry URIs:

- `skill://rhizome-task-workflow/SKILL.md`
- `skill://rhizome-execution-plan/SKILL.md`

These entries are embedded in the server; they are separate from skills copied
into the Claude Code plugin or installed locally by the `skills` CLI. If two
sources use the same name, the host decides which source to select, approve,
and activate. Activation and execution are host decisions, not server
guarantees, and no particular third-party host or version is claimed
compatible. Resource digests verify byte consistency; they do not establish
trust or provenance.

Skills are available under restricted tool profiles as content, but they do
not grant disabled tools. The server enforces its configured tool
profiles/toolsets; hosts govern their own source approval and
activation/execution permissions.
Legacy protocol clients retain the old resources and tools and do not discover
the Skills extension. Details and abbreviated stdio/HTTP examples are in
[docs/03-mcp-tools.md](docs/03-mcp-tools.md#15-skills-extension); protocol-level
stdio/HTTP conformance is asserted by
[`integration/skills_test.go`](integration/skills_test.go).

The execution-plan skill's planning script is optional. It requires an approved
local checkout, compatible local prerequisites (including `python3`), and
host-side permission; the MCP server never executes it. If local files or script
execution are unavailable, use the skill's MCP-only planning fallback: page
live issues and graph/work-context responses, report restricted or missing tools
and capped data instead of assuming completeness.

### Monitor your project

```bash
rhizome-mcp board                        # status counts, active leases, blockers, review queue
rhizome-mcp board --serve                # interactive local board UI at a loopback URL
rhizome-mcp board --output board.html    # self-contained HTML snapshot with the planning graph
rhizome-mcp issue list --status ready
rhizome-mcp graph ISSUE-42 --format mermaid
rhizome-mcp doctor --full
```

<p align="center">
  <img src="site/assets/demo/board.png" alt="rhizome-mcp board on a seeded project: status counts, two live leased attempts, an active directory reservation, and blocked issues with reasons" width="820">
</p>

The status board reports live lease counts, blocked issues and their reasons, open review requests, and the project-wide planning graph. `board --serve` serves a loopback-only, read-only Vue interface hydrated from one validated inline snapshot with live JSON/SSE updates, system/light/dark themes, and a no-JS Go HTML fallback; `board --output` writes a self-contained offline HTML snapshot with CSS-only theme controls and print styles. A clean checkout still builds the single Go binary without Node; frontend build and Playground instructions live in [CONTRIBUTING.md](CONTRIBUTING.md#board-ui-and-playground). The planning graph excludes finished work (done, cancelled) from the node budget, so the entry-point count always reflects claimable work. When the graph is truncated due to the 100-node budget, the board marks it as truncated and reports the retained node count in both table and JSON formats.

### Optional: local HTTP transport

```bash
rhizome-mcp serve --http-address 127.0.0.1:0
```

The bound endpoint is logged to stderr; the Streamable HTTP endpoint is `http://127.0.0.1:<port>/mcp`. The transport is loopback-only, unauthenticated, and enforces strict Host/Origin validation plus a 60 MiB + 64 KiB outer request body limit. This accommodates JSON escaping around a 10 MiB logical document. Bodies are buffered before dispatch, so concurrent requests increase memory use. Modern MCP `2026-07-28` clients call `server/discover` and then send direct requests with protocol metadata; legacy `2025-11-25` clients can still use `initialize` and `notifications/initialized` without relying on a persistent transport session. If you want durable audit attribution, create an explicit `agent_session_handle` with `create_agent_session`, pass it to the relevant mutating tools, and end it later with `end_agent_session`; transport closure never ends it.

## How it works

`init` writes exactly one file into the repository:

```json
{
  "version": 1,
  "project_id": "01J..."
}
```

stored as `.agent-tracker.json`. The SQLite database lives outside the repository in the platform application-data directory, resolved through `project_id`:

```text
<application-data>/rhizome-mcp/projects/<project-id>/tasks.db
```

Use `--data-root PATH` to select an explicit data root for any command. Nothing else touches your repository, and the database is never committed to Git.

**Design principle:** an issue must never remain permanently stuck in `in_progress`. Effective status is computed from stored status plus the presence of an active leased attempt; if the agent disappears and the lease expires, the attempt becomes `expired` and the issue is available again when its stored state permits it.

**Core constraints (by design):** Go, SQLite (`modernc.org/sqlite`, pure Go, CGO-free), stdio as the primary transport, one database per project, no hosted or authenticated web UI (a loopback-only local status board is included), no authentication, minimal CLI. Deferred features are listed in [docs/06](docs/06-deferred-and-open.md).

## CLI reference

| Command | Purpose |
| --- | --- |
| `init` | Create `.agent-tracker.json` and the project database |
| `serve [--http-address ADDR] [--profile full\|agent\|read-only\|migration] [--toolsets GROUP[,GROUP...]] [--content-mode auto\|structured\|text] [--project-root PATH]` | Run the MCP server (stdio; `--http-address` for local HTTP; `--profile` to narrow the advertised tool catalog to a named profile, or `--toolsets` to compose one from capability groups; `--content-mode` to select how tool results populate `content` and `structuredContent`; `--project-root` to serve a project other than the working directory) |
| `connect TARGET [--print] [--command] [--global] [--project-root PATH] [--profile PROFILE] [--toolsets GROUP[,GROUP...]]` | Register the server with an MCP client (`claude`, `codex`, `vscode`, `cursor`, `windsurf`, `zed`, `gemini`, `json`) |
| `board [--output PATH] [--serve [--http-address ADDR]]` | Status board: counts, leases, blockers, review queue; optional HTML snapshot; `--serve` runs a temporary HTTP server |
| `issue list [--sort priority\|created_desc\|updated_desc\|sequence_desc]` / `issue show ISSUE-ID` | Inspect issues with filters and sort modes |
| `projects list [--format table\|json]` / `projects migrate --project-id ID` | List known projects; migrate a project's data to its marker `project_id` |
| `search QUERY` | Full-text search across issues, comments, decisions, notes |
| `graph ISSUE-ID` | Dependency graph as table, JSON, or Mermaid |
| `project info` / `project export` / `project import` | Project metadata; logical JSON export and import (10 MiB maximum per document; `--input PATH|-` with `--dry-run` or `--apply` for imports) |
| `backup --output PATH` | WAL-safe online backup |
| `doctor [--full]` | Integrity, schema, and invariant checks |
| `maintenance release-attempt` / `rebuild-search-index` / `normalize-issue-timestamps --backup PATH` | Administrative recovery; timestamp normalization requires a new validated backup |

Run `rhizome-mcp` without arguments for complete usage, `rhizome-mcp version` for build information.

## MCP surface

The server exposes 44 tools covering the full lifecycle: project discovery, issue CRUD with labels and relations, archive/unarchive visibility transitions, planning and dependency graphs, batch plan validation/apply, comments and decisions, claim/renew/checkpoint/finish work attempts with optional atomic resource reservations, work-context assembly, review requests, full-text search, delta changes, logical project export/import, and workflow-policy administration with gate evidence and diagnostics. The complete contract, including the MCP tool annotation matrix and the `full`/`agent`/`read-only`/`migration` exposure profile matrix, is in [docs/03-mcp-tools.md](docs/03-mcp-tools.md).

By default `serve` advertises the complete `full` catalog. Pass `--profile agent|read-only|migration` (or set `RHIZOME_TOOL_PROFILE`) to narrow it — for example `serve --profile read-only` for a client that should never see a mutating tool. When no named profile fits, pass `--toolsets` (or set `RHIZOME_TOOLSETS`) with a comma-separated list of capability groups instead — for example `serve --toolsets issues,planning` — to advertise exactly those groups plus the always-on `core` pair (`open_project`, `get_project`); the two flags are mutually exclusive. Profiles and toolsets are an exposure and prompt-size control, not an authorization boundary: every tool still enforces its own server-side validation regardless of what a client can see in `tools/list`. Tool result delivery defaults to `--content-mode auto` (`RHIZOME_CONTENT_MODE`), which populates `structuredContent` alongside compact serialized JSON in `content[0].text` (up to 256 KiB, falling back to an identifier-enriched summary for oversized opt-in payloads) so both `structuredContent`-native and `content`-only MCP hosts work out of the box; pass `--content-mode structured` to omit JSON from `content[0].text` on hosts that read both channels, or `--content-mode text` to omit `structuredContent` and `outputSchema` on `content`-only hosts. See [docs/04-storage-runtime.md](docs/04-storage-runtime.md) §17.1 for the full environment-variable set and precedence, including the deprecated unprefixed fallback names.

## Documentation

The modular files under `docs/` are the canonical specification; [SPEC.md](SPEC.md) is the index. Agents should load only the sections relevant to their current task ([AGENT_BRIEF.md](AGENT_BRIEF.md) explains how).

1. [Product goals and scope](docs/01-product-scope.md)
2. [Domain model](docs/02-domain-model.md)
3. [MCP tools](docs/03-mcp-tools.md)
4. [Storage and runtime](docs/04-storage-runtime.md)
5. [Implementation requirements](docs/05-implementation-requirements.md)
6. [Deferred features and non-goals](docs/06-deferred-and-open.md)
7. [Logical interchange format](docs/07-logical-interchange.md)
8. [Local HTTP transport contract](docs/08-local-http-transport.md)
9. [Review workflow contract](docs/09-review-workflow.md)
10. [VS Code extension](docs/10-vscode-extension.md)
11. [Project routing contract](docs/11-project-routing.md)
12. [Resource reservations](docs/12-resource-reservations.md)
13. [Status board](docs/13-status-board.md)

Guides for humans (quick start, workflow, project routing, architecture, comparison, CLI) live in [site/](site/) and are published as static HTML via GitHub Pages at <https://odrin.github.io/rhizome-mcp/>. Release history is in the [CHANGELOG](CHANGELOG.md).

## Development

Build and test (no CGO, no external services):

```bash
CGO_ENABLED=0 go build -o rhizome-mcp .
go test ./...
go test -tags=integration ./...
```

The integration tag runs real-process MCP smoke and workflow tests: they build a temporary server binary, initialize a fresh repository and SQLite data root per test, and speak to `serve` over stdio or HTTP. Beyond single-process smoke coverage, the suite also exercises cross-process scenarios on one shared SQLite data root — concurrent claim and update-version races, an ungraceful process kill and restart, and a backup taken while a server is writing — to catch defects a single-process test structurally cannot see. Most live in the dedicated `integration` package; tests that need unexported package-main internals stay at the repository root.

CI runs `go vet`, all non-race unit and integration tests, and npm launcher tests on Ubuntu, macOS, and Windows for every push and pull request targeting `main`. Linux also runs the existing fuzzing budgets, while a separate coverage job enforces unit and integration coverage thresholds. A parallel Linux **Race smoke** job runs an explicit selection of claim, reservation, transaction-admission, project-router, and HTTP-lifecycle tests with the race detector; its selection is maintained in [.github/workflows/ci.yml](.github/workflows/ci.yml).

[Full race checks](.github/workflows/race.yml) runs the complete unit and integration race suites against the latest `main` daily at **02:17 UTC** when `main` has advanced since the last successful run. GitHub may delay scheduled runs. It can also be started from the Actions tab using **Run workflow** and selecting a branch, including a feature branch before merging. The workflow records the tested commit, retains JSON test logs for 14 days, and uses a cache separate from ordinary CI and race smoke. Nightly and smoke tests use `-count=1` so successful cached test results cannot bypass execution.

Full race checks are not a PR gate: a green PR confirms the selected race checks, not the full race suite. Race regressions outside that selection may be discovered after merge, at the next scheduled run; monitor nightly failures and fix or revert them promptly. For local full-race verification (requires CGO and a C compiler):

```bash
go test -race -count=1 ./...
go test -race -count=1 -tags=integration -run '^TestIntegration' ./...
```

The integration harness builds the real server subprocess with `-race` whenever the harness is race-instrumented.

Releases (`.github/workflows/release.yml`) publish CGO-free binaries with SHA-256 checksums for linux/amd64, linux/arm64, darwin/amd64, darwin/arm64, windows/amd64, and windows/arm64; release binaries embed the version, commit, and build timestamp (local builds report git VCS info or `dev`, and the `VERSION` environment variable overrides both).

Release verification steps are documented in [CONTRIBUTING.md](CONTRIBUTING.md#release-verification).

This repository tracks its own backlog in rhizome-mcp: work is selected, claimed, and finished through the MCP server, and durable choices are recorded as decisions. Markdown holds specification only, not task status. See [AGENTS.md](AGENTS.md) and [CONTRIBUTING.md](CONTRIBUTING.md).

## License

[Apache-2.0](LICENSE). Security policy: [SECURITY.md](SECURITY.md).
