# rhizome-mcp Claude Code plugin

Installs the rhizome-mcp MCP server (via `npx`, no binary install needed) and
the two workflow skills (`rhizome-task-workflow`, `rhizome-execution-plan`)
into Claude Code:

```
/plugin marketplace add Odrin/rhizome-mcp
/plugin install rhizome-mcp@rhizome
```

Each repository you want tracked still needs a one-time
`npx rhizome-mcp init` in its root — that writes the single
`.agent-tracker.json` file the server resolves projects through.

The `skills/` directory here is a synchronized copy of the canonical
[`.github/skills/`](../../.github/skills) (kept identical by
`plugin_skills_sync_test.go`; refresh with
`bash scripts/sync-plugin-skills.sh`), except the maintainer-only
`rhizome-release` skill. The canonical location stays where the
[`skills` CLI](https://skills.sh/) expects it, so
`npx skills add Odrin/rhizome-mcp` keeps working for non-plugin agents.

The plugin's `skills/` files are local/plugin skill content. They are distinct
from skills discovered from the MCP server through the
`io.modelcontextprotocol/skills` extension. If a host sees the same skill name
in both locations, the host decides source selection, approval, activation,
and execution. No plugin copy or server discovery by itself guarantees that a
host activates a skill.

Public MCP skill entries and plugin copies do not grant MCP tool permissions.
The server enforces its configured tool profiles/toolsets, while hosts govern
their own source approval and activation/execution permissions. Legacy MCP
clients keep the existing resources and tools and do not discover
server-provided Skills.

Full documentation: <https://odrin.github.io/rhizome-mcp/>
