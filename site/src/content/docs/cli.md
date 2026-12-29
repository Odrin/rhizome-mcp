---
title: "CLI Reference"
description: "Complete command and flag reference for the rhizome-mcp CLI: init, serve, connect, board, issue, projects, search, graph, export/import, backup, doctor, and maintenance."
---

The CLI handles human-facing operations such as initialization, client setup, inspection, backup, and maintenance. The MCP server itself runs with `rhizome-mcp serve` over stdio by default. For workspace-specific routing, use `serve --project-root /absolute/path/to/workspace`; for local HTTP testing, `serve --http-address 127.0.0.1:0` starts a loopback-only Streamable HTTP endpoint at `http://127.0.0.1:<port>/mcp`. The canonical routing contract is in [docs/11-project-routing.md](https://github.com/Odrin/rhizome-mcp/blob/main/docs/11-project-routing.md).

## Global option

Every command accepts the global `--data-root PATH` flag before the subcommand:

```bash
rhizome-mcp --data-root /path/to/data-root init
```

## Commands

### `version`

Print build version, commit, and build timestamp (`--version` and `-v` are equivalent). Setting `VERSION` in the environment overrides the embedded build version.

```bash
rhizome-mcp version
rhizome-mcp --version
```

### `init`

Initialize the project tracker in the current repository.

```bash
rhizome-mcp init
```

### `serve`

Start the MCP server over stdio by default.

```bash
rhizome-mcp serve
rhizome-mcp serve --project-root /absolute/path/to/workspace
```

To opt into loopback HTTP instead, bind a literal loopback IP address:

```bash
rhizome-mcp serve --http-address 127.0.0.1:0
```

Supported flags:

- `--http-address ADDR` — serve over loopback Streamable HTTP instead of stdio (or via `RHIZOME_HTTP_ADDRESS`; deprecated `HTTP_ADDRESS` fallback).
- `--profile full|agent|read-only|migration` — narrow the advertised MCP tool catalog (or via `RHIZOME_TOOL_PROFILE`; deprecated `TOOL_PROFILE` fallback). Mutually exclusive with `--toolsets`.
- `--toolsets GROUP[,GROUP...]` — compose a custom catalog from capability groups (`issues`, `planning`, `review`, `knowledge`, `lifecycle`, `governance`, `migration`, `sync`; `core` is always included), or via `RHIZOME_TOOLSETS`. Mutually exclusive with `--profile`.
- `--content-mode auto|structured|text` — control how tool results populate `content[0].text` and `structuredContent` (or via `RHIZOME_CONTENT_MODE`):
  - `auto` (default): populates `structuredContent`, advertises `outputSchema`, and sets `content[0].text` to compact serialized JSON up to `256 KiB` (falling back to an identifier-enriched summary above `256 KiB`).
  - `structured`: keeps JSON in `structuredContent` only and uses a summary string in `content[0].text` (zero JSON duplication; bearer credentials never appear in text).
  - `text`: sends JSON in `content[0].text` only and omits `structuredContent` and `outputSchema` for `content`-only hosts.
- `--project-root PATH` — pin a project root other than the working directory (or via `RHIZOME_PROJECT_ROOT`).

Because an inherited environment variable can change the transport, tool catalog, or content mode silently, `serve` prints a stderr notice whenever any of those settings comes from an environment variable rather than an explicit CLI flag. See [docs/04-storage-runtime.md §17.1](https://github.com/Odrin/rhizome-mcp/blob/main/docs/04-storage-runtime.md#171-environment-variables) for the full environment-variable precedence (`flag > RHIZOME_* > deprecated legacy > default`).

The HTTP server logs the bound endpoint to stderr and serves `http://127.0.0.1:<port>/mcp`. Modern `2026-07-28` clients call `server/discover` and send direct requests with protocol metadata; legacy `2025-11-25` clients can still use `initialize` and `notifications/initialized`. The HTTP transport is loopback-only, unauthenticated, rejects hostnames and mismatched `Host`/`Origin` headers, and enforces a 60 MiB + 64 KiB outer request body limit to accommodate escaped logical imports. Requests are buffered before dispatch, so concurrent calls increase memory use. Durable audit attribution uses explicit `create_agent_session` and `end_agent_session` handles; HTTP `DELETE` or connection shutdown does not end those handles.

Supported `--profile` values:

- `full` (default): every group, all 44 tools.
- `agent` (37 tools): ordinary issue, planning, review, knowledge, and work-lifecycle tools, excluding `migration`, `sync`, and `governance` (agents can inspect and satisfy workflow gates via `evaluate_gates` / `submit_gate_evidence`, but cannot rewrite policy rules).
- `read-only`: strictly tools with `readOnlyHint: true`, guaranteed to perform zero durable writes.
- `migration` (5 tools): `core` + `migration` (`open_project`, `get_project`, `export_project`, `validate_import`, `apply_import`).

**Profiles and toolsets are an exposure and prompt-size control, not an authorization boundary** — every tool still enforces its own server-side validation regardless of what appears in `tools/list`. The complete membership matrix is in [docs/03-mcp-tools.md](https://github.com/Odrin/rhizome-mcp/blob/main/docs/03-mcp-tools.md).

### `connect`

Generate or write MCP client configuration for `rhizome-mcp serve`.

```bash
rhizome-mcp connect claude
rhizome-mcp connect cursor --profile agent
rhizome-mcp connect windsurf
rhizome-mcp connect zed --global
rhizome-mcp connect gemini --project-root /path/to/repo
rhizome-mcp connect json --global --toolsets issues,planning
```

Supported targets:

- `claude`: `<root>/.mcp.json` or `--global` `~/.claude.json` (`mcpServers` -> `"rhizome-mcp"`, `"type": "stdio"`).
- `codex`: runs `codex mcp add rhizome-mcp -- ...` or prints `[mcp_servers.rhizome-mcp]` TOML (`--global` skips project discovery and omits `--project-root`).
- `vscode`: `<root>/.vscode/mcp.json` (`servers` -> `"rhizome-mcp"`, `"type": "stdio"`); `--global` requires `--print` because VS Code MCP configuration is workspace-scoped.
- `cursor`: `<root>/.cursor/mcp.json` or `--global` `~/.cursor/mcp.json` (`mcpServers` -> `"rhizome-mcp"`).
- `windsurf`: global-only `~/.codeium/windsurf/mcp_config.json` (`mcpServers` -> `"rhizome-mcp"`); pins `--project-root` by default, or omits it with `--global`.
- `zed`: `<root>/.zed/settings.json` or `--global` user Zed `settings.json` (`context_servers` -> `"rhizome-mcp"`).
- `gemini`: `<root>/.gemini/settings.json` or `--global` `~/.gemini/settings.json` (`mcpServers` -> `"rhizome-mcp"`).
- `json`: prints a generic `mcpServers` JSON snippet to stdout; supports `--global`.

Supported flags:

- `--print` — print generated configuration to stdout without creating directories or writing files.
- `--command` — emit bare `rhizome-mcp` instead of the resolved binary path; `RHIZOME_MCP_NPX=1` (automatic under `npx rhizome-mcp`) emits `npx -y rhizome-mcp`.
- `--global` — omit `--project-root` and skip project discovery (mutually exclusive with `--project-root`).
- `--project-root PATH` — explicit initialized project root to pin instead of discovering from the current directory (mutually exclusive with `--global`).
- `--profile PROFILE` — bake `--profile` into generated `serve` arguments (mutually exclusive with `--toolsets`).
- `--toolsets GROUP[,GROUP...]` — bake `--toolsets` into generated `serve` arguments (mutually exclusive with `--profile`).

When writing JSON configs, `connect` creates missing parent directories automatically, strips JSONC comments and trailing commas cleanly, preserves unrelated top-level settings and existing server entries, and fails atomically without modifying the file if the existing config is malformed.

### `backup`

Create a validated WAL-safe online backup of the project database.

```bash
rhizome-mcp backup --output /path/to/project-backup.db
```

Supported flags:

- `--output PATH` (required)
- `--format table|json`

### `project info`

Show project metadata.

```bash
rhizome-mcp project info --format json
```

Supported flags:

- `--format table|json`

### `project export`

Export the current project as a logical interchange document (version 2, 3 or 4). If the encoded JSON exceeds 10 MiB (10,485,760 bytes), export fails without writing or replacing the output.

```bash
rhizome-mcp project export --output /path/to/export.json
rhizome-mcp project export --output -
```

Supported flags:

- `--output PATH|-` (required)
- `--overwrite` (allow replacing an existing output file)

Use `project export` for logical JSON interchange with another Rhizome installation, not as a SQLite backup.

### `project import`

Validate or apply a logical interchange document (versions 1–4) of at most 10 MiB, including whitespace.

```bash
rhizome-mcp project import --input /path/to/export.json --dry-run
rhizome-mcp project import --input /path/to/export.json --apply
```

Supported flags:

- `--input PATH|-` (required)
- `--dry-run` (validate without writing)
- `--apply` (apply the validated document into an empty destination)
- `--format table|json`

Run `--dry-run` first to confirm the document is accepted. `--apply` is only allowed for an empty destination project; a non-empty destination returns an overwrite-protection conflict and leaves the destination unchanged. Active attempts are excluded from export and cannot be imported as active history.

### `projects list`

Discover every stored project database under the configured data root without opening, locking, or migrating it.

```bash
rhizome-mcp projects list
rhizome-mcp projects list --format json
```

Supported flags:

- `--format table|json`

`projects list` opens each live database with SQLite `mode=ro` in a single read transaction, reporting directory and stored project IDs, name, originating repository path, issue count, schema version, database size, status (`ok`, `locked`, `unavailable`, `corrupt`, `unsupported`, `mismatched`, etc.), and per-entry diagnostics without modifying `tasks.db` or its `-wal`/`-shm` sidecars.

### `projects migrate`

Apply supported forward migrations to an already stored project database selected by canonical ID.

```bash
rhizome-mcp projects migrate --project-id 01J...
```

Supported flags:

- `--project-id ID` (required)

This command opens the existing project database by canonical ID without repository root discovery or marker creation. It refuses missing databases, newer schemas, corrupt or checksum-invalid histories, and identity mismatches without partial writes. Forward migration is one-way; there is no automatic downgrade path.

### `doctor`

Run a lightweight health check.

```bash
rhizome-mcp doctor
rhizome-mcp doctor --full
```

Supported flags:

- `--full`
- `--format table|json`

Both modes verify the canonical UTC format of issue timestamps, including archived issues. An unhealthy `issue_timestamps` result identifies problematic cells and points to [`maintenance normalize-issue-timestamps`](#maintenance-normalize-issue-timestamps).

### `issue list`

List issues with optional filters and sort order.

```bash
rhizome-mcp issue list --format json --limit 20
rhizome-mcp issue list --sort updated_desc --limit 10
```

Supported flags:

- `--format table|json`
- `--limit N`
- `--cursor CURSOR`
- `--sort priority|created_desc|updated_desc|sequence_desc` (default `priority`)
- `--type TYPE ...`
- `--status STATUS ...`
- `--effective-status STATUS ...`
- `--priority PRIORITY ...`
- `--include-archived`

### `issue show`

Show one issue by ID.

```bash
rhizome-mcp issue show ISSUE-42 --format json
```

Supported flags:

- `ISSUE-ID` (required positional argument)
- `--format table|json`

### `search`

Search indexed content for issues, comments, decisions, and attempt notes.

```bash
rhizome-mcp search "lease" --format json --limit 20
```

Supported flags:

- `QUERY` (required positional argument)
- `--format table|json`
- `--limit N`
- `--cursor CURSOR`
- `--entity-type TYPE ...`
- `--issue ISSUE-ID`
- `--epic EPIC-ID`
- `--status STATUS ...`
- `--label LABEL ...`
- `--include-archived`
- `--snippet-length N`

### `graph`

Render a dependency graph for an issue. The `mermaid` format is useful for documentation and quick inspection.

```bash
rhizome-mcp graph ISSUE-42 --format mermaid --depth 2
```

Supported flags:

- `ISSUE-ID` (required positional argument)
- `--format table|json|mermaid`
- `--depth N`
- `--max-nodes N`
- `--direction outgoing|incoming|both`
- `--relation-type TYPE ...`
- `--include-hierarchy`
- `--include-terminal`

### `board`

Print a [terminal summary](/rhizome-mcp/assets/demo/board.png), serve the [live status board](/rhizome-mcp/board/) or export a self-contained HTML snapshot. All three modes are read-only.

```bash
rhizome-mcp board
rhizome-mcp board --format json
rhizome-mcp board --serve --http-address 127.0.0.1:0
rhizome-mcp board --output board.html
rhizome-mcp board --epic ISSUE-42 --preview --format json
rhizome-mcp board --epic ISSUE-42 --output epic.html
rhizome-mcp board --root ISSUE-7 --depth 2 --max-nodes 50 --output graph.html
```

| Flag | Effect |
| --- | --- |
| `--format table` or `--format json` | Choose terminal output for the summary or preview. The default is `table`. |
| `--serve` | Start the local web interface. Incompatible with export, scope and preview flags. |
| `--http-address HOST:PORT` | Set the loopback listener for `--serve`. Defaults to `127.0.0.1:0`, which selects a free port. |
| `--output PATH` | Write offline HTML with tables, inline SVG and Mermaid source. |
| `--epic ID` | Select an unarchived epic and its non-archived children, up to 500 nodes. |
| `--root ID` | Select a graph fragment around an unarchived issue. |
| `--depth N` | Limit graph traversal to 0–5 hops. Requires `--root`. |
| `--max-nodes N` | Limit the fragment to 1–500 nodes. Requires `--root`. |
| `--preview` | List included issues, truncation and cross-boundary counts. Requires a scope and cannot be combined with `--output`. |

Omit both selectors for a full board. For a subset, provide exactly one of `--epic` or `--root` with an `ISSUE-N` identifier or ULID. Empty, invalid, unknown or archived targets and out-of-range limits exit with code `2` without creating or overwriting the output file.

With `--serve`, the process prints a loopback URL (`http://127.0.0.1:<port>/`) to stdout and runs until Ctrl+C or SIGTERM. The main routes include:

- `GET /` — interactive status board UI using Server-Sent Events (`GET /api/events`) for live updates with automatic polling fallback and semantic `ETag` / `If-None-Match` (`304 Not Modified`) conditional refreshes.
- `GET /search` and `GET /api/search` — FTS5 search interface (`q`, `entity_type`, `limit`, `cursor`, `snippet_length`, `include_archived`).
- `GET /issues/{id}` and `GET /api/issues/{id}` — issue-detail pages and JSON (including archived issues), attempts, activity, and related issues.
- `GET /api/board` — full board JSON with semantic `ETag` support.
- `GET /api/issue-list`, `GET /api/graph` and `GET /api/changes` — filtered issues, scoped graph data and project changes.
- `GET /api/issues/{id}/activity` and `GET /api/issues/{id}/reservations` — independently paginated history for one issue.

The listener is loopback-only and enforces strict Host/Origin validation and `Content-Security-Policy` headers (see [docs/13-status-board.md](https://github.com/Odrin/rhizome-mcp/blob/main/docs/13-status-board.md)).

### `maintenance release-attempt`

Force-release an active attempt for recovery or maintenance.

```bash
rhizome-mcp maintenance release-attempt ATTEMPT-ID --format json
```

Supported flags:

- `ATTEMPT-ID` (required positional argument)
- `--format table|json`

### `maintenance rebuild-search-index`

Rebuild the SQLite FTS search index.

```bash
rhizome-mcp maintenance rebuild-search-index --format json
```

Supported flags:

- `--format table|json`

### `maintenance normalize-issue-timestamps`

Repair recognizable legacy UTC issue timestamps without losing their original values. Stop mutating clients first, then run:

```bash
rhizome-mcp maintenance normalize-issue-timestamps --backup /path/to/new-backup.db --format json
rhizome-mcp doctor --full
```

Supported flags:

- `--backup PATH` (required; a new database file in an existing directory)
- `--format table|json`

The command creates a validated WAL-safe backup before any repair and normalizes `created_at`, `updated_at`, `closed_at`, and `archived_at` on issues (including archived ones) to fixed-width UTC (`2006-01-02T15:04:05.000000000Z`). Recognized inputs are zero-offset RFC3339 forms with at most nanosecond precision and SQLite's whole-second `YYYY-MM-DD HH:MM:SS` UTC form. Malformed values and nonzero offsets fail the entire operation without partial repairs while retaining the backup. No issue versions or audit events are modified. See [docs/04-storage-runtime.md §15.2](https://github.com/Odrin/rhizome-mcp/blob/main/docs/04-storage-runtime.md#152-issue-timestamp-recovery) for details.
