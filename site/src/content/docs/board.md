---
title: "Status board"
description: "Use the local Rhizome board to find claimable work, trace dependencies, hand a review to an agent and export a single epic as offline HTML."
---

The status board gives you a read-only view of your project. You can see what each agent has claimed, trace a blocker and prepare a handoff without opening another agent session.

## Open the board

Run this command in an [initialized repository](/rhizome-mcp/quick-start/).

```bash
rhizome-mcp board --serve
```

Open the loopback URL printed in the terminal. With npm, use `npx rhizome-mcp board --serve`. In VS Code, choose **Rhizome: Open Status Board** from the Command Palette. The interface is built into the binary.

The board updates as agents work. If the connection goes stale, check the last successful update before relying on lease times or review status. The theme follows your system by default. Use the header controls to choose light or dark.

## Find available work

In the [example on the overview page](/rhizome-mcp/#see-what-your-agents-are-working-on), two tasks are **Ready**. Only one is available for an agent to claim.

- Select **Ready** to open **Issues** with the status filter applied. Both *Retry webhooks* and *Update payment API docs* appear here.
- Check **Entry points** on **Overview**. Only *Update payment API docs* appears under **Work**. The **Review** row is a separate request for a reviewer.
- Open **Blocked issues** to see the reason for a delay. A task can have both a manual hold and unresolved dependencies.

If two agents may need the same files, switch **Active attempts** to **By session**. Use **Resource lookup** to find reservations by path. A missing match only tells you that the displayed reservations contain no matching path.

## Trace a blocker

Open **Graph** and set **Scope** to **Epic**. Choose an epic from **Known epic** or enter its ID and select **Apply**. The example uses `ISSUE-1`, the *Payments v2* epic.

<div class="board-shot">
  <a class="board-shot-light" href="/rhizome-mcp/assets/demo/board-graph.png"><img src="/rhizome-mcp/assets/demo/board-graph.png" width="2440" height="1880" loading="lazy" alt="Payments v2 planning graph. A dashed arrow from ISSUE-2, Add payment adapter, to ISSUE-3, Retry webhooks, marks the blocking dependency."></a>
  <a class="board-shot-dark" href="/rhizome-mcp/assets/demo/board-graph-dark.png"><img src="/rhizome-mcp/assets/demo/board-graph-dark.png" width="2440" height="1880" loading="lazy" alt="Payments v2 planning graph. A dashed arrow from ISSUE-2, Add payment adapter, to ISSUE-3, Retry webhooks, marks the blocking dependency."></a>
</div>

The solid arrows connect the epic to its children. The dashed **Blocks** arrow explains the missing entry point. *Retry webhooks* (ISSUE-3) depends on *Add payment adapter* (ISSUE-2), which another agent is still implementing.

Select a node to inspect its incoming and outgoing links. Drag a node to reposition it, or hold **Shift** while dragging to move a subtree. **Reset layout** restores the automatic arrangement. Moving nodes leaves the project's dependencies unchanged.

For a large project, switch to **Root issue** and choose a depth to explore nearby tasks. If the graph is truncated, use **Issues** to find tasks outside the displayed subset. Enable **Include done/cancelled** to investigate completed work.

## Hand off a review

1. Find an available review under **Entry points**. Hover over **Copy review prompt** or focus it with the keyboard to preview the English instructions.
2. Copy the prompt and paste it into an agent with Rhizome MCP access. If clipboard access is unavailable, select the text in the manual copy dialog.
3. The prompt asks the agent to verify the project, issue, review request, target version and event position before claiming the review. If the target has changed, get a fresh prompt.

Copying text leaves the tracker untouched. The agent [claims the work through MCP](/rhizome-mcp/workflow/). Depending on the issue, you can also copy instructions for implementation, resuming interrupted work, analyzing blockers or coordinating an epic.

## Return to a project

Open **Changes** to catch up on activity and select **Mark all read** when you finish. Use **Search** to find a decision or checkpoint, and enable **Include archived** when looking for older issues. Under **Views**, save a search, issue filter or graph focus in your browser for later.

## Share an offline snapshot

You can export HTML without running the live board. Preview the selection before sharing, especially when the rest of the project contains unrelated work.

```bash
rhizome-mcp board --epic ISSUE-1 --preview
rhizome-mcp board --epic ISSUE-1 --output payments.html
```

Use your own epic ID. Check the included issues, truncation flag and counts of links crossing the selected boundary. Each command reads the project again, so inspect the final file before sending it.

Use `--root ISSUE-2 --depth 1` instead of `--epic ISSUE-1` to export a graph neighborhood. Omit both selectors for the **whole project**. The file includes an SVG graph and Mermaid source, works offline and stays fixed at export time.

See the [board CLI reference](/rhizome-mcp/cli/#board) for all flags and the [status board contract](https://github.com/Odrin/rhizome-mcp/blob/main/docs/13-status-board.md) for API routes, limits and live updates.
