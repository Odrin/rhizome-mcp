---
title: "Stateless Project Routing"
description: "Route MCP tool calls across repositories with open_project (by project_root or marker project_id) and explicit project_ref propagation."
---

Rhizome MCP supports stateless, project-aware serving for both workspace-specific and global MCP clients while preserving the simple default `serve` experience.

## When to use project routing

Use `serve --project-root /absolute/path/to/workspace` when you want a dedicated server instance pinned to a specific workspace root. That is the recommended pattern for workspace-specific MCP registrations.

If you prefer a single user-wide registration across repositories (for example `rhizome-mcp connect claude --global`), bare `serve` remains the right choice.

## How it works

- On startup, the server resolves its default project from `--project-root` first, then `RHIZOME_PROJECT_ROOT`, then current working directory discovery (entering shared mode when no project exists in the working directory).
- Routed opens are existing-only. They do not create a new project database and they do not run `init` or automatic schema migrations for an uninitialized or stale project.
- If a routed open encounters an older database schema version, the server leaves the database untouched and returns a structured error directing the operator to inspect with [`rhizome-mcp projects list`](/rhizome-mcp/cli/#projects-list) and upgrade explicitly via [`rhizome-mcp projects migrate --project-id ID`](/rhizome-mcp/cli/#projects-migrate).
- Project routing is carried by ordinary tool arguments (`project_ref`); it is not based on MCP `Roots`, `_meta`, HTTP headers, or transport-session state.
- Agents call `open_project` with `project_root` (an absolute repository root when client and server share a filesystem) or `project_id` (from `.agent-tracker.json` when the server runs on another host, such as stdio over SSH) — or `get_project(project_ref)` equivalently — retain its returned `project_ref`, and pass that reference to every later project-scoped tool call.
- Calling `open_project` does not establish an implicit current project. Omitting `project_ref` uses the server's configured default when available and otherwise returns `PROJECT_REQUIRED`.

## Examples

Workspace-specific registration:

```bash
rhizome-mcp serve --project-root /absolute/path/to/workspace
```

Global registration:

```bash
rhizome-mcp serve
```

Stateless tool sequence (`project_root` on a shared filesystem):

```json
{
  "name": "open_project",
  "arguments": {
    "project_root": "/absolute/path/to/workspace"
  }
}
```

Or by marker `project_id` from `.agent-tracker.json` when the server runs on another host (for example stdio over SSH):

```json
{
  "name": "open_project",
  "arguments": {
    "project_id": "01ARZ3NDEKTSV4RRFFQ69G5FAV"
  }
}
```

Retain `project_ref` from that result and pass it in later calls:

```json
{
  "name": "list_issues",
  "arguments": {
    "project_ref": "01J...",
    "is_claimable": true
  }
}
```

For the full routing contract (router LRU capacity, active-lease pinning, and HTTP trust boundaries), see [docs/11-project-routing.md](https://github.com/Odrin/rhizome-mcp/blob/main/docs/11-project-routing.md).
