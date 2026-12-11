---
title: "rhizome-mcp — Crash-Safe Task Coordination for AI Coding Agents"
description: "Local-first MCP server for autonomous coding agents: renewable expiring leases, derived in_progress state, resumable checkpoints, and one SQLite DB per project."
---

![rhizome-mcp logo](/rhizome-mcp/assets/rhizome-mcp-logo.png)

**When a coding agent dies mid-task, the task frees itself.**

**rhizome-mcp** gives autonomous coding agents crash-safe task coordination over MCP: claims are renewable expiring leases, `in_progress` is derived — never stored — and an interrupted attempt hands its checkpoint to whichever session picks the work up next. One static Go binary, one SQLite database per project. No daemon, no accounts, no cloud.

It works with agents from different products at once — Claude Code, Codex, GitHub Copilot, VS Code, Cursor, Windsurf, Zed, Gemini CLI, and any other MCP-compatible client — giving them one shared, durable view of project work.

![Two agent sessions on one issue: the second claim is denied with ACTIVE_ATTEMPT_EXISTS, the first agent dies, its lease expires, and the second session claims the issue and resumes from the checkpoint](/rhizome-mcp/assets/demo/lease-expiry.gif)

*Recorded from real server output by [`demo/record.sh`](https://github.com/Odrin/rhizome-mcp/blob/main/demo/README.md) — nothing staged.*

## Why teams and agents adopt it

- **Crash-safe claiming.** Issues are claimed atomically with renewable leases. `in_progress` is never stored — it is derived from an active lease, so a vanished agent cannot lock an issue forever. A partial unique index guarantees at most one active attempt per issue at the database level.
- **Token-efficient by contract.** Compact list projections keep a 100-issue page under 64 KiB (enforced by integration tests), graph nodes exclude free-text bodies at the SQL layer, search returns bounded snippets, `get_changes` provides delta sync, and `get_work_context` plus `rhizome://.../brief` resources deliver curated bounded context.
- **Durable project memory.** Checkpoints with `next_steps`, supersedable decision records, append-only event history, and FTS5 full-text search let a fresh session resume from the last checkpoint instead of re-deriving state.
- **Version-pinned review workflow.** Review requests freeze an exact issue version and event position, making approval of modified work structurally impossible.

  <details>
  <summary>Watch a stale review approval get refused</summary>

  ![A review request pinned to version 2 refuses approval after the issue moves to version 3; replace_review_request supersedes it into a successor pinned to the new version](/rhizome-mcp/assets/demo/review-superseded.gif)

  </details>

- **Atomic resource reservations.** A claim can atomically reserve files, directories, globs, or logical resources (a port, migration window, or deploy slot); an overlapping claim fails fast with `RESOURCE_RESERVATION_CONFLICT` naming the holder and its lease expiry.

  <details>
  <summary>Watch a reservation conflict fail a claim atomically</summary>

  ![An overlapping resource reservation fails the whole claim with RESOURCE_RESERVATION_CONFLICT, naming the holding attempt and its lease expiry](/rhizome-mcp/assets/demo/reservation-conflict.gif)

  </details>

- **Human observability without a hosted server.** `rhizome-mcp board` prints live leases, blockers, and the review queue in the terminal, exports a self-contained HTML snapshot (`--output`), or serves a loopback-only live UI (`--serve` with SSE updates).

![rhizome-mcp board on a seeded project: status counts, two live leased attempts, an active directory reservation, and blocked issues with reasons](/rhizome-mcp/assets/demo/board.png)

## What the runtime looks like

- **One static binary, one SQLite database per project** stored outside the repository in the platform application-data directory (`<application-data>/rhizome-mcp/projects/<project-id>/tasks.db`).
- **Minimal repository footprint:** only `.agent-tracker.json` lives in your repository.
- **44 MCP tools** across capability groups, configurable via `--profile full|agent|read-only|migration` or `--toolsets`, with `--content-mode auto|structured|text` to match your host's token handling.
- **Stdio by default, optional loopback HTTP:** primary transport is stdio; `serve --http-address 127.0.0.1:0` exposes a loopback-only Streamable HTTP endpoint.
- **Single-developer local design:** no hosted service, no accounts, and no multi-user remote web UI by design — only the local read-only status board and CLI.

## Start here

- [Quick start](/rhizome-mcp/quick-start/) — install via `npx`, Claude Code plugin, VS Code extension, or native binary, initialize `.agent-tracker.json`, and connect 8 MCP clients.
- [Workflow guide](/rhizome-mcp/workflow/) — safe `open_project`, claim, checkpoint, resource reservation, review, and gate cycles.
- [Project routing](/rhizome-mcp/project-routing/) — stateless `project_ref` routing across repositories (`project_root` or marker `project_id`).
- [Why coding agents need leases](/rhizome-mcp/why-agents-need-leases/) — architectural deep dive into expiring leases, derived `in_progress`, and SQLite concurrency.
- [How rhizome-mcp compares](/rhizome-mcp/compare/) — mechanism-level comparison with beads, Kata, Guild, and Backlog.md under failure.
- [CLI reference](/rhizome-mcp/cli/) — every supported CLI command, flag, and environment variable.
- [VS Code Marketplace](https://marketplace.visualstudio.com/items?itemName=odrin.rhizome-mcp) / [Open VSX](https://open-vsx.org/extension/odrin.rhizome-mcp) — zero-config VS Code extension bundling the binary.
- [Product scope](https://github.com/Odrin/rhizome-mcp/blob/main/docs/01-product-scope.md) and [MCP tools contract](https://github.com/Odrin/rhizome-mcp/blob/main/docs/03-mcp-tools.md) — canonical specification on GitHub.

This site documents the local CLI and MCP integration. It is not a hosted multi-user tracker.
