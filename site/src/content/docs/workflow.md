---
title: "Agent Workflow Guide"
description: "Safe multi-agent coordination with rhizome-mcp: stateless open_project routing, leased claims, resource reservations, checkpoints, version-pinned reviews, and gates."
---

Use this routine when you want safe, recoverable work across concurrent agent sessions in a shared repository.

By default, MCP clients should use the stdio transport. If you need a local HTTP endpoint for a nearby client, start `rhizome-mcp serve --http-address 127.0.0.1:0` and point that client at `http://127.0.0.1:<port>/mcp`. For a separate human-facing status board UI, start `rhizome-mcp board --serve --http-address 127.0.0.1:0` and open the reported loopback URL instead; board mode is a distinct read-only local UI and API, not the MCP transport. For workspace-specific routing, prefer `rhizome-mcp serve --project-root /absolute/path/to/workspace`; bare `serve` remains the right choice for global registrations. Keep the HTTP transport loopback-only (`127.0.0.1` or `[::1]`; hostnames are rejected), never expose it on a LAN or through a proxy, and do not assume authentication because the server does not provide it.

If you want durable audit attribution across a multi-step workflow, create an explicit `agent_session_handle` with `create_agent_session`, pass it on mutating calls, and close it with `end_agent_session` when finished. Omission remains supported for `NULL` attribution; transport reconnects and HTTP `DELETE` do not end the handle.

## The recommended loop

1. **Resolve the project:** call `open_project` with `project_root` (when client and server share a filesystem) or `project_id` from `.agent-tracker.json` (when the server runs on another host, such as stdio over SSH) — or `get_project(project_ref)` if you already hold a valid `project_ref`. Retain the returned `project_ref` and pass it to every later project-scoped call.
2. **Discover claimable work:** use `get_planning_graph` or `list_issues` (`is_claimable: true`) to pick unblocked ready work.
3. **Load curated context:** call `get_work_context` (or read the bounded `rhizome://projects/{project_ref}/issues/{issue_id}/brief` resource) to inspect blockers, decisions, gate status, and any previous checkpoint.
4. **Claim atomically:** call `claim_issue` (optionally with `resources` to reserve files, directories, globs, or logical locks in the same transaction).
5. **Checkpoint and renew:** save restartable state with `save_attempt_note` (`kind: "checkpoint"` with `next_steps`) and renew long-running leases before expiry with `renew_attempt`.
6. **Finish truthfully:** call `finish_attempt` with `outcome: "completed"` (`target_issue_status: "done"` or `"review"`), `"interrupted"` (for deliberate handoffs, e.g. `context_limit`), or `"failed"`, including verification items and artifacts.

See [the agent workflow reference](https://github.com/Odrin/rhizome-mcp/blob/main/.github/skills/rhizome-task-workflow/references/agent-workflow.md) for the complete protocol loop.

## Resource reservations

When parallel agents work in the same repository, claims can atomically reserve paths or logical resources:

- Pass `resources` on `claim_issue` (or call `reserve_resources` / `release_resources` while an active work attempt lease is held).
- Supported kinds: `file`, `directory`, `glob` (project-relative paths), and `logical` (`namespace` + `name`, such as ports, migrations, or deploy slots).
- Reservation acquisition is all-or-nothing: an overlap fails the entire claim with `RESOURCE_RESERVATION_CONFLICT`, naming the holding attempt and its lease expiry so another agent knows when to retry or pick non-overlapping work.
- Reservations expire automatically alongside the owning attempt lease, so a crashed agent never leaves stale locks behind.

See [docs/12-resource-reservations.md](https://github.com/Odrin/rhizome-mcp/blob/main/docs/12-resource-reservations.md) for matching and conflict rules.

## Workflow policies and quality gates

Projects can define workflow policies (`manage_workflow_policy`) specifying required gate checks (e.g., tests, linters, review checks) before issues close or enter review:

- When an attempt starts or a review request opens, the server freezes the matching policy requirements as an attempt/target snapshot so policy edits mid-flight do not silently change rules underfoot.
- Agents submit evidence via `submit_gate_evidence` and check satisfaction via `evaluate_gates`.
- Under `--profile agent`, policy-mutating tools (`governance`) are withheld while `submit_gate_evidence` and `evaluate_gates` remain available — agents can satisfy and inspect gates, not rewrite them.

See [docs/09-review-workflow.md#relationship-to-workflow-gates](https://github.com/Odrin/rhizome-mcp/blob/main/docs/09-review-workflow.md#relationship-to-workflow-gates).

## Review workflow quick guide

Use the review workflow when implementation is ready for a reviewer to verify it against a frozen snapshot of the target issue:

1. **Request:** call `create_review_request` to freeze the exact target issue version, event position, and artifact IDs you want to preserve. An *open* request whose target went stale is refreshed with `replace_review_request` instead, which supersedes it and opens a successor against the new target in one transaction; a request that has already resolved cannot be replaced, so start a new one with `create_review_request`.
2. **Discover:** use `get_review_request` or `list_review_requests` to find open or claimable review requests. A claimable request stays visible until it is claimed or superseded.
3. **Claim:** start a review attempt with `claim_issue` against the review issue; the claim automatically binds the issue's open review request to the new attempt in the same transaction. If the lease expires before completion, the request returns to `open` and can be claimed again.
4. **Complete:** finish the review attempt with `finish_attempt` using `approved`, `changes_requested`, or `blocked`. `approved` marks the review request approved and the issue `done`; `changes_requested` leaves the issue `ready` and records follow-up work; `blocked` marks the issue `blocked`.
5. **Follow-up and re-request:** after `changes_requested`, create a follow-up implementation task and then open a fresh request for the new target version/event with `create_review_request` — the `changes_requested` request is resolved, so `replace_review_request` rejects it. Re-run the discover/claim/complete loop for the new request.

Recovery examples:

- If the session disappears after claim, the request returns to `open` when the lease expires. Re-discover the request and retry the claim step.
- If the implementation changed while the request was claimed, `finish_attempt` raises `STALE_REVIEW_TARGET` and the request becomes superseded. Open a new request for the new target with `create_review_request` instead of reusing the stale one.
- If two agents race to claim the same review request, one wins and the other receives `VERSION_CONFLICT` or `ACTIVE_ATTEMPT_EXISTS`; re-discover and retry.

## Token-budget and context controls

To minimize prompt bloat and duplicate payload tokens in agent sessions:

- **Bounded brief resources:** read-only JSON templates (`rhizome://projects/{project_ref}/issues/{issue_id}/brief`, `rhizome://issues/{issue_id}/brief`, and `rhizome://projects/{project_ref}/brief`) enforce a strict `16 KiB` ceiling with UTF-8-safe truncation that prioritizes blockers and unmet gates over long prose.
- **Catalog narrowing:** launch with `rhizome-mcp serve --profile agent` (37 tools), `--profile read-only`, or `--toolsets issues,planning` to advertise only the needed tool surface.
- **Content mode selection:** default `--content-mode auto` sends compact JSON in both `structuredContent` and `content[0].text` up to `256 KiB`. On MCP hosts that forward both channels into the model context, pass `--content-mode structured` (or `--content-mode text`) to avoid paying twice for every tool output.

## Logical interchange and recovery

Use `project export` and `project import` when you need to move a Rhizome project between installations without treating the result as a SQLite backup. Start with a dry run:

```bash
rhizome-mcp project export --output /tmp/source.json
rhizome-mcp project import --input /tmp/source.json --dry-run
```

Apply only to an empty destination project. The import is rejected if the destination already has content, so initialize a fresh repository and only then run:

```bash
rhizome-mcp project import --input /tmp/source.json --apply
```

Validation failures leave the destination untouched, so recover by correcting the document or re-exporting from the source repository. Active attempts are intentionally excluded from export, which keeps lease state from being transferred across installations. Terminal attempts, notes, and artifacts are retained where they remain logically meaningful. Version 1 is the only supported format for this workflow; unsupported versions are rejected before any mutation. Keep `backup` for database snapshots and `project export`/`project import` for logical interchange.

## Optional human inspection

These CLI commands are useful for human inspection or debugging, though they are not substitutes for the MCP claim and work-context APIs above:

```bash
rhizome-mcp board
rhizome-mcp project info --format json
rhizome-mcp issue list --format json --limit 20
rhizome-mcp graph ISSUE-42 --format mermaid --depth 2
```

## Status and lease semantics

The workflow uses an effective `in_progress` state rather than a stored `in_progress` flag. An issue becomes effectively `in_progress` only while an active lease exists. When the lease expires, the attempt becomes `expired` and the issue becomes claimable again if its stored state allows it.

This makes recovery deterministic and prevents issues from becoming permanently stuck.

## Durable decisions versus operational notes

Use durable decisions (`record_decision`) for product or technical choices that should survive future work. Use comments (`add_comment`) and attempt notes (`save_attempt_note`) for operational context:

- Record durable decisions when a design choice should remain visible for later agents.
- Use comments for short issue-level collaboration context.
- Use attempt notes and checkpoints for progress, findings, warnings, and restartable handoff details.

## Recovery and handoff

If a session disappears, rely on the lease expiry and the saved checkpoint history instead of guessing. See [the multi-agent handoff guide](https://github.com/Odrin/rhizome-mcp/blob/main/.github/skills/rhizome-task-workflow/references/multi-agent-handoff.md) for interruption, recovery, and durable checkpointing practices.

Never expose lease tokens or `agent_session_handle` credentials in logs, notes, or chat history. Treat them as temporary proof for the current session or attempt only.
