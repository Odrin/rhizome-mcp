---
title: "Quick Start — Install and Connect rhizome-mcp"
description: "Install rhizome-mcp via npx, Claude Code plugin, VS Code extension, or native binary, initialize your repo, and connect Claude, Codex, Cursor, Zed, or Gemini."
---

Use the steps below to install, initialize, and connect clients to `rhizome-mcp`.

## Install and run

Choose the approach that matches your workflow:

### Zero-install trial via npm

Try `rhizome-mcp` immediately with no separate binary install and no Go toolchain. The [`rhizome-mcp` npm package](https://www.npmjs.com/package/rhizome-mcp) runs the matching platform binary automatically (requires Node.js >= 22):

```bash
npx rhizome-mcp serve
```

For a workspace-specific MCP registration, pin an absolute project root:

```bash
npx rhizome-mcp serve --project-root /absolute/path/to/workspace
```

```json
{
  "mcpServers": {
    "rhizome-mcp": {
      "command": "npx",
      "args": ["-y", "rhizome-mcp", "serve", "--project-root", "/absolute/path/to/workspace"]
    }
  }
}
```

See [packages/npm/README.md](https://github.com/Odrin/rhizome-mcp/blob/main/packages/npm/README.md) for platform coverage.

### Claude Code plugin

```text
/plugin marketplace add Odrin/rhizome-mcp
/plugin install rhizome-mcp@rhizome
```

This registers the MCP server via `npx` (no binary install required) and installs the `rhizome-task-workflow` and `rhizome-execution-plan` skills. Each repository you track still needs a one-time `npx rhizome-mcp init` in its root.

### VS Code

Install [Rhizome MCP](https://marketplace.visualstudio.com/items?itemName=odrin.rhizome-mcp) (`odrin.rhizome-mcp`) from the Visual Studio Marketplace or [Open VSX](https://open-vsx.org/extension/odrin/rhizome-mcp). The extension bundles the platform binary, registers the MCP server automatically, and adds `Rhizome: Initialize Project` and `Rhizome: Open Status Board` to the Command Palette. No terminal or `mcp.json` editing needed. See [docs/10-vscode-extension.md](https://github.com/Odrin/rhizome-mcp/blob/main/docs/10-vscode-extension.md) for details.

Prefer a standalone binary with a plain `mcp.json` entry instead? Install the native binary below, then use this one-click install link: [Add to VS Code](vscode:mcp/install?%7B%22name%22%3A%22rhizome-mcp%22%2C%22type%22%3A%22stdio%22%2C%22command%22%3A%22rhizome-mcp%22%2C%22args%22%3A%5B%22serve%22%5D%7D).

### Native binary installer

Download and install a release binary for your platform. The installers verify SHA-256 checksums and install to `~/.local/bin` by default:

- [install.sh](https://github.com/Odrin/rhizome-mcp/blob/main/scripts/install.sh) (Linux / macOS)
- [install.ps1](https://github.com/Odrin/rhizome-mcp/blob/main/scripts/install.ps1) (Windows PowerShell)

On Linux or macOS:

```bash
curl -fsSL https://raw.githubusercontent.com/Odrin/rhizome-mcp/main/scripts/install.sh | sh
```

On Windows PowerShell:

```powershell
irm https://raw.githubusercontent.com/Odrin/rhizome-mcp/main/scripts/install.ps1 | iex
```

Set `RHIZOME_VERSION` to install a specific release or `RHIZOME_INSTALL_DIR` to choose a different installation directory before running the installer.

#### Manual installation from release assets

Open [GitHub Releases](https://github.com/Odrin/rhizome-mcp/releases) and download the archive matching your OS and CPU architecture (for example `rhizome-mcp_*_linux_amd64.tar.gz`, `rhizome-mcp_*_darwin_arm64.tar.gz`, or `rhizome-mcp_*_windows_amd64.zip`) along with its adjacent `.sha256` file.

Verify the checksum before extracting:

```bash
shasum -a 256 rhizome-mcp_*.tar.gz
```

On Windows PowerShell:

```powershell
Get-FileHash -Algorithm SHA256 .\rhizome-mcp_*.zip
```

Compare the digest to the `.sha256` file, extract the binary into a directory on your `PATH` (`~/.local/bin` on Linux/macOS or `%USERPROFILE%\bin` on Windows), and verify:

```bash
rhizome-mcp version
```

#### Build from source

Build a static, CGO-free binary from a checkout:

```bash
CGO_ENABLED=0 go build -o rhizome-mcp .
```

### Official MCP Registry

Use `rhizome-mcp` via the official [Model Context Protocol Registry](https://registry.modelcontextprotocol.io) as `io.github.Odrin/rhizome-mcp` for clients that discover servers from the registry.

## Initialize and connect

### Initialize the project

Run `init` inside the repository you want to track. It writes `.agent-tracker.json` into that repository and creates the SQLite database outside the repo in your platform application-data directory:

```bash
rhizome-mcp init
```

### Connect common clients

Register the server with your MCP client. Automated setup supports all 8 targets:

```bash
rhizome-mcp connect claude    # Claude Code (.mcp.json or ~/.claude.json with --global)
rhizome-mcp connect codex     # Codex CLI (codex mcp add / TOML)
rhizome-mcp connect vscode    # VS Code (.vscode/mcp.json; --global requires --print)
rhizome-mcp connect cursor    # Cursor (.cursor/mcp.json or ~/.cursor/mcp.json)
rhizome-mcp connect windsurf  # Windsurf (~/.codeium/windsurf/mcp_config.json)
rhizome-mcp connect zed       # Zed (.zed/settings.json or user settings)
rhizome-mcp connect gemini    # Gemini CLI (.gemini/settings.json or ~/.gemini/settings.json)
rhizome-mcp connect json      # Generic mcpServers JSON snippet
```

Useful `connect` flags:

- `--print` — dry run to stdout without modifying files.
- `--global` — omit `--project-root` and skip project discovery for a projectless user registration.
- `--project-root PATH` — pin an explicit initialized checkout instead of walking up from the current directory.
- `--command` — emit a bare `rhizome-mcp` command name relying on `PATH` instead of the resolved binary path.
- `--profile PROFILE` or `--toolsets GROUP[,GROUP...]` — bake tool catalog narrowing into the generated `serve` arguments.

When invoked via `npx rhizome-mcp connect ...`, `connect` automatically emits an `npx -y rhizome-mcp` configuration rather than pinning a transient npx cache path. The manual equivalent for any MCP client:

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

### Install the agent workflow skills

For agents that support the open [Agent Skills](https://agentskills.io/) format, install `rhizome-task-workflow` (and optionally `rhizome-execution-plan` for multi-wave orchestration) using the [`skills`](https://skills.sh/) CLI:

```bash
npx skills add Odrin/rhizome-mcp --skill rhizome-task-workflow
npx skills add Odrin/rhizome-mcp --skill rhizome-execution-plan
```

Run in a repository for project-scoped installation, or pass `--global` to install across projects. Skills teach compatible agents the claim/checkpoint/finish workflow; they complement the MCP server and do not replace binary installation or MCP registration.

## Verify the setup

```bash
rhizome-mcp doctor
rhizome-mcp project info --format json
```

For a deeper integrity check:

```bash
rhizome-mcp doctor --full
```

## Open the status board

From your initialized repository, start the local board and open the URL printed in the terminal.

```bash
rhizome-mcp board --serve
```

Using npm? Run `npx rhizome-mcp board --serve`. In the VS Code extension, choose **Rhizome: Open Status Board** from the Command Palette.

Start with **Entry points** to see what an agent can claim. The [status board guide](/rhizome-mcp/board/) walks through a blocked task, a review handoff and an offline export. Press `Ctrl+C` to stop the CLI server.

## Optional loopback HTTP transport

The default transport is stdio. For a local HTTP endpoint instead, bind a literal loopback IP address:

```bash
rhizome-mcp serve --http-address 127.0.0.1:0
```

The server logs the bound endpoint to stderr and exposes the Streamable HTTP endpoint at `http://127.0.0.1:<port>/mcp`. Modern MCP `2026-07-28` clients call `server/discover` and send direct requests with protocol metadata; legacy `2025-11-25` clients can still use `initialize` and `notifications/initialized` without relying on a persistent transport session. The HTTP transport is loopback-only, unauthenticated, enforces strict Host/Origin checks, and rejects hostnames. It buffers request bodies up to 60 MiB + 64 KiB to accommodate JSON escaping; logical imports and exports are limited to 10 MiB each. For durable audit attribution, create an explicit `agent_session_handle` with `create_agent_session`, pass it on mutating calls, and end it with `end_agent_session`.
