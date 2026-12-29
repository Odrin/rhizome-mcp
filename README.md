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

**Rhizome MCP is a local task tracker for coding agents.** Claude Code, Codex, GitHub Copilot and other MCP clients can share one backlog, see who owns each task and hand work to another session. Rhizome runs as a single Go binary with one SQLite database per project.

**If an agent crashes, its claim expires.** Another session can pick up the issue and continue from the last saved checkpoint.

<p align="center">
  <img src="site/assets/demo/lease-expiry.gif" alt="A second agent cannot claim an active issue. After the first agent's lease expires, the second claims it and reads the checkpoint." width="820">
</p>
<p align="center"><em>Recorded from a live server with <a href="demo/README.md">the demo scripts</a>.</em></p>

**[Quick start](#quick-start)** · **[Status board](#monitor-your-project)** · **[Why Rhizome](#why)** · **[Setup options](#install-and-run)** · **[CLI](#cli-reference)** · **[MCP](#mcp-surface)** · **[Documentation](#documentation)**

## Quick start

With [Node.js 22 or later](packages/npm/rhizome-mcp/package.json) installed, run these commands in your repository root. The first initializes tracking. The second connects Codex.

```bash
npx rhizome-mcp init
npx rhizome-mcp connect codex
```

For another client, replace `codex` with `claude`, `cursor`, `gemini`, `vscode`, `windsurf` or `zed`. Add `--print` to preview the configuration.

Other setup options include the [VS Code extension](#vs-code), [Claude Code plugin](#claude-code-plugin) and [standalone binary](#native-binary-installer).

Once the client loads the server, try this request in your agent chat.

> Use Rhizome MCP to create a ready task called “Document the local setup”. Show me its ID and check whether it can be claimed. Leave it unclaimed.

## Monitor your project

```bash
npx rhizome-mcp board --serve
```

Open the local URL printed in the terminal. With the VS Code extension, you can instead run **Rhizome: Open Status Board**. The board updates live and follows your system theme unless you choose light or dark in the header.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="site/assets/demo/board-ui-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="site/assets/demo/board-ui.png">
  <img src="site/assets/demo/board-ui-dark.png" alt="Rhizome status board showing two agents working on payments, a dependency graph, and actions to copy implementation and review prompts">
</picture>

**Why are two tasks ready but only one available?** In the graph above, ISSUE-3 is waiting on ISSUE-2. Select **Ready** to see both tasks, or look under **Entry points** for work an agent can claim now.

To hand off a review, hover over or focus **Copy review prompt** to preview the instructions. Click to copy, then paste them into your agent chat. The board is read-only. Copying a prompt never claims an issue.

Stop the server with `Ctrl+C`. You can also inspect the [terminal summary](site/assets/demo/board.png) or save a self-contained HTML snapshot without starting a server.

```bash
npx rhizome-mcp board
npx rhizome-mcp board --output board.html
```

To share just one epic, preview the selection first. Substitute your epic's ID for `ISSUE-42`.

```bash
npx rhizome-mcp board --epic ISSUE-42 --preview
npx rhizome-mcp board --epic ISSUE-42 --output epic.html
```

The [board shown here and scoped exports](docs/13-status-board.md) are new in 1.10.0. To try them from a [source build](#development), use `./rhizome-mcp` in place of `npx rhizome-mcp`.

## Why

Rhizome is designed for one developer coordinating several agents. It runs locally without a cloud account or a background daemon. Access depends on your operating system's file permissions.

- **One active claim per issue.** An atomic database operation grants a renewable lease. Rhizome derives `in_progress` from that lease. Once it expires, another agent can claim the issue if its status and dependencies allow.
- **Resumable work.** Agents save checkpoints, next steps and decisions. A fresh session can fetch these together with blockers and recent changes through `get_work_context`.
- **Dependency-aware planning.** Group work into epics, check `blocks` relations for cycles and find claimable entry points. Apply a plan with up to 50 new issues, 100 relations and 20 decisions in one transaction.
- **Bounded context.** A page of 100 compact issues fits within 64 KiB. Agents can search snippets with SQLite FTS5 and fetch changes since an event ID instead of rereading the project.
- **Concurrent edits.** Version checks catch conflicting updates. Idempotency keys let agents retry supported operations after a lost response.
- **Review targets.** Each request pins an issue version and event position. Rhizome rejects approval if the tracked target becomes stale. Reviewers still need to verify the code and artifacts.

  <details>
  <summary>Watch a stale approval get refused</summary>

  ![A stale review request is replaced with one pinned to the updated issue](site/assets/demo/review-superseded.gif)

  </details>

- **Resource reservations.** Agents can reserve files, directories, globs or logical resources as part of a claim. A conflict rejects the entire claim and identifies the holder. Reservations coordinate participating agents without locking files on disk.

  <details>
  <summary>Watch a reservation conflict block a claim</summary>

  ![An overlapping reservation rejects a claim and shows the holder's lease expiry](site/assets/demo/reservation-conflict.gif)

  </details>

## How it compares

See the [versioned comparison with beads, Kata, Guild and Backlog.md](https://odrin.github.io/rhizome-mcp/compare/) for crash recovery, concurrent claims, review freshness and response sizes, with links to each project's documentation.

## Install and run

### Claude Code plugin

```text
/plugin marketplace add Odrin/rhizome-mcp
/plugin install rhizome-mcp@rhizome
```

The plugin registers the server via `npx` and includes both [agent skills](#install-the-agent-workflow-skill). Run `npx rhizome-mcp init` once in each repository.

### VS Code

Install [Rhizome MCP from the Marketplace](https://marketplace.visualstudio.com/items?itemName=odrin.rhizome-mcp) or [Open VSX](https://open-vsx.org/extension/odrin/rhizome-mcp). Run **Rhizome: Initialize Project** from the Command Palette. The [extension](docs/10-vscode-extension.md) bundles the binary and registers the server when it finds the project marker.

### Native binary installer

The installers verify release checksums and install to `$HOME/.local/bin` by default. You can also download a [release binary](https://github.com/Odrin/rhizome-mcp/releases).

**macOS and Linux**

```bash
curl -fsSL https://raw.githubusercontent.com/Odrin/rhizome-mcp/main/scripts/install.sh | sh
```

**Windows PowerShell**

```powershell
irm https://raw.githubusercontent.com/Odrin/rhizome-mcp/main/scripts/install.ps1 | iex
```

Once the binary is on your `PATH`, omit `npx` from the quick start and board commands. The remaining examples use the standalone binary.

### Initialize and connect

```bash
rhizome-mcp init                 # once per repository
rhizome-mcp connect claude       # choose one client
rhizome-mcp connect json         # print a config for other MCP clients
```

By default, `connect` finds the repository root and pins it with `--project-root`. When run through `npx`, it configures the client to launch `npx -y rhizome-mcp` so the configuration survives npm cache eviction.

| Option | Effect |
| --- | --- |
| `--print` | Preview the configuration without writing it. |
| `--project-root PATH` | Target a specific repository. |
| `--global` | Skip project discovery and omit the project path. VS Code requires `--print` in this mode. |
| `--command` | Use `rhizome-mcp` from `PATH` instead of an absolute binary path. The project path is still pinned unless you also pass `--global`. |
| `--profile` or `--toolsets` | Limit the [tools advertised to the client](#mcp-surface). |

<details>
<summary>Manual stdio configuration</summary>

For clients that use `mcpServers`, replace both paths with absolute paths on the server machine.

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

For npm, set `command` to `npx` and prepend `"-y", "rhizome-mcp"` to `args`. Clients that support the [MCP Registry](https://registry.modelcontextprotocol.io) can look up `io.github.Odrin/rhizome-mcp`.

</details>

### Install the agent workflow skill

For clients that support [Agent Skills](https://agentskills.io/), install the workflow skill in the current project. Add the planning skill for work spanning multiple issues.

```bash
npx skills add Odrin/rhizome-mcp --skill rhizome-task-workflow
npx skills add Odrin/rhizome-mcp --skill rhizome-execution-plan
```

Add `--global` to install across projects. These skills teach the workflow. You still need an MCP connection.

### MCP server-provided skills

Compatible MCP hosts using protocol `2026-07-28` can discover both skills directly via the [Skills extension](docs/03-mcp-tools.md#15-skills-extension). The host controls approval and activation. Skills cannot enable disabled tools. The planning skill works through MCP alone when its optional local script is unavailable.

## How it works

`init` creates a `.agent-tracker.json` marker in the repository. Its `project_id` identifies the SQLite database, which lives outside the checkout by default.

```text
<application-data>/rhizome-mcp/projects/<project-id>/tasks.db
```

Use `--data-root PATH` to override the data directory. Copying the marker alone does not transfer the project history. Use [project export and import](docs/07-logical-interchange.md) to move it.

Agents call `open_project` with an absolute `project_root` on a shared filesystem or the marker's `project_id` when the server runs on another host. They pass the returned `project_ref` to every subsequent project-scoped call. An agent that already has a reference can use `get_project`.

This repository uses Rhizome for its own backlog. See [AGENTS.md](AGENTS.md) and the [agent workflow guide](.github/skills/rhizome-task-workflow/references/agent-workflow.md) for the claim, checkpoint, handoff and review process.

## CLI reference

| Command | Purpose |
| --- | --- |
| `init` · `connect TARGET` · `serve` | Initialize a project, register a client and run the MCP server. |
| `board` · `board --serve` · `board --output PATH` | Print a summary, open the local board or export offline HTML. Use `board --format json` for scripts. |
| `issue list --status ready` · `issue show ISSUE-42` | Filter issues or inspect one task. A ready issue may still have blockers. |
| `search QUERY` | Search issues, comments, decisions and notes. |
| `graph ISSUE-42 --format mermaid` | Render a dependency graph as Mermaid, JSON or a table. |
| `project info` · `project export` · `project import` | Inspect metadata or transfer project data as JSON. Preview imports with `--dry-run` before `--apply`. |
| `projects list` · `projects migrate --project-id ID` | List local projects or migrate an existing project to its marker ID. |
| `backup --output PATH` · `doctor --full` | Back up a running database or check its integrity. |
| `maintenance` | Release a stuck attempt, rebuild the search index or normalize issue timestamps with a backup. |

Run `rhizome-mcp version` for build information. See the [CLI guide](https://odrin.github.io/rhizome-mcp/cli/) for flags and examples.

## MCP surface

The server exposes 44 tools in the default `full` profile. Choose a smaller catalog with `--profile agent`, `--profile read-only` or `--profile migration`. For a custom selection, use `--toolsets issues,planning`. The two options are mutually exclusive. Both retain `open_project` and `get_project`.

Profiles control tool exposure and context size. They do not authenticate clients. Use `--content-mode structured` to avoid duplicating JSON for hosts that read both response channels. The default is `auto`. See the [tool catalog](docs/03-mcp-tools.md) and [runtime configuration](docs/04-storage-runtime.md#17-configuration) for delivery modes and environment variables.

### Optional local HTTP transport

The MCP server uses stdio by default, with protocol messages on stdout and logs on stderr. To connect an HTTP client, start a loopback endpoint.

```bash
rhizome-mcp serve --http-address 127.0.0.1:0
```

Use the port logged to stderr for `http://127.0.0.1:<port>/mcp`. This [unauthenticated local endpoint](docs/08-local-http-transport.md) serves MCP requests. Use `board --serve` for the browser UI.

## Documentation

[User guides](https://odrin.github.io/rhizome-mcp/) · [Specification index](SPEC.md) · [Agent brief](AGENT_BRIEF.md) · [Changelog](CHANGELOG.md)

<details>
<summary>Browse the specification by topic</summary>

- **Project model** — [Scope](docs/01-product-scope.md), [domain model](docs/02-domain-model.md), [deferred features](docs/06-deferred-and-open.md).
- **Agents** — [MCP tools](docs/03-mcp-tools.md), [review workflow](docs/09-review-workflow.md), [resource reservations](docs/12-resource-reservations.md).
- **Runtime** — [Storage](docs/04-storage-runtime.md), [implementation requirements](docs/05-implementation-requirements.md), [logical interchange](docs/07-logical-interchange.md), [project routing](docs/11-project-routing.md).
- **Interfaces** — [Local HTTP](docs/08-local-http-transport.md), [VS Code](docs/10-vscode-extension.md), [status board](docs/13-status-board.md).

</details>

## Development

The Go binary embeds the built Vue application. A clean checkout builds without Node.js.

```bash
CGO_ENABLED=0 go build -o rhizome-mcp .
go test ./...
go test -tags=integration ./...
```

For frontend changes, see [Board UI and Playground](CONTRIBUTING.md#board-ui-and-playground) for the pinned toolchain, component examples and Playwright tests.

[CI](.github/workflows/ci.yml) runs unit and integration tests on Linux, macOS and Windows, checks the embedded UI build and runs focused race tests. [Full race checks](.github/workflows/race.yml) run separately on a schedule or by manual dispatch. To run them locally, enable CGO and install a C compiler.

```bash
go test -race -count=1 ./...
go test -race -count=1 -tags=integration -run '^TestIntegration' ./...
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for development guidelines and [release verification](CONTRIBUTING.md#release-verification).

## License

[Apache-2.0](LICENSE) · [Security policy](SECURITY.md)
