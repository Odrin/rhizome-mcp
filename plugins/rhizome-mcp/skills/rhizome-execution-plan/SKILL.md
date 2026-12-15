---
name: rhizome-execution-plan
description: "Generate or refresh a tracker-backed execution plan for a rhizome-mcp project: read live issue state, order the remaining work, route each item between decision-owning orchestration and bounded execution, and encode that order into the tracker (execution-note comments, blocks relations, priorities, ready statuses) so an orchestrator never has to hold a plan in context. Use this whenever someone asks for an execution plan, roadmap, sequencing, wave plan, 'what should the agents do next', or to re-plan after issues were closed, even if they do not say 'plan' explicitly."
argument-hint: "Optional: scope (epic IDs or 'all'), available orchestration/execution capabilities, items to exclude or put on hold."
---

# Rhizome execution plan

The tracker is the plan. The deliverable is (1) tracker state that makes the next unit of work
discoverable with one `list_issues` call and (2) a short printed map for the maintainer. Never
produce a long document an orchestrator is expected to load: a long plan is exactly what overflows
an orchestrator's context window.

## Why this shape

An orchestrator that carries a multi-issue plan re-reads it every turn and can run out of context
mid-wave. rhizome-mcp already has the primitives to hold the plan instead: `blocks`
relations gate work, `priority` orders claimable work, `is_claimable` derives from both, and
`get_work_context` returns an issue's comments. So the plan is encoded as data, and the
orchestrator's whole instruction collapses to "take the highest-priority claimable issue and follow
its Execution notes comment".

## Workflow

1. **Open and snapshot live state** (never plan from memory or from an older plan; issues
   close between runs). A host with MCP is sufficient. Call
   `open_project(project_root=... or project_id=...)` if a project has not already been opened,
   then retain the returned `project_ref` on every subsequent call.

   **MCP-only alternative (complete, no checkout or shell):**
   - Determine the requested epic scope and exclusions. If a named epic was previously tracked,
     inspect that scoped epic and its descendants, including nested epics.
   - Page `list_issues(statuses:["open","ready","blocked","review"], ...)` for every relevant
     scope with `next_cursor`/`has_more` until there are no more pages. `in_progress` is derived,
     not a stored status to list. Include relevant terminal history only when the refresh asks
     what closed since the prior plan.
   - Separately query each scoped epic's children with
     `list_issues(parent_issue_id=<epic>)`; repeat recursively for nested epics. Child membership
     from MCP is authoritative, even if a local snapshot or older hierarchy map says otherwise.
   - Call `get_issue_graph(root_issue_id=<epic>, include_hierarchy:true,
     relation_types:["blocks"], project_ref=...)` for the live hierarchy and `blocks` edges.
     For relevant issues, call `get_work_context(issue_id=..., project_ref=...,
     include:["recent_comments","relations","related_issue_summaries"])` to inspect notes,
     relations, blockers and reviews.
   - Graph nodes and list/work-context responses may be truncated or capped. State the limits,
     and do not treat a partial graph as complete or infer zero entry points from a capped graph.
     Obtain missing details with narrower per-issue calls and paginate
     `get_issue_activity` / `list_review_requests` where applicable. Inspect applicable decisions
     and review targets as needed.
   - If a restricted profile lacks any required tool or result, report exactly what is missing
     and request access. Missing results are unknown, not empty.
   - If there is no local shell/git access, report worktree status as unknown; never assume the
     checkout is clean or that repository files are available. If repository access exists,
     it is supplemental only: read files only as needed to make the note accurate.

   **Optional local snapshot fast path:** if the host has an approved local checkout, a working
   `python3`, and an existing compatible `rhizome-mcp` CLI, the host may ask for approval and
   then run
   `python3 .github/skills/rhizome-execution-plan/scripts/plan_snapshot.py --notes`.
   The script and CLI are conveniences, never prerequisites; do not run or download anything,
   rebuild a server from this repository, or assume a stale CLI is valid. The snapshot is
   advisory: confirm child membership and live edges with scoped MCP calls. The script's
   `--notes` output may summarize existing comments and exclusions; use `get_work_context` or
   paged `get_issue_activity(types:["comments"])` for full note bodies.
2. **Scope.** Honor exclusions the maintainer named (on-hold epics stay out; mark their open
   children `blocked` with a reason that says "on hold"). Epics are containers: plan their
   children, close or decompose the epic at the end. Keep items in `review` out of the
   implementation pick order. Route critical-impact or explicitly human reviews to the
   maintainer (M); leave other required reviews for the orchestrator's independent reviewer.
3. **Classify each remaining item** using `references/routing.md`: route (E / O / O→E / M), the
   pre-decisions the orchestrator must settle before briefing, exact write set, focused check
   command, and finish target (`done`, or `review` for migrations and public contract changes).
   Read the owning code only as far as needed to name symbols; the note must cite real files.
4. **Order.** Respect existing `blocks` edges. Add an edge for every technical dependency the
   notes reveal (a refactor that creates the seam a later feature needs, a conformance harness
   new tools must pass, a spec that must precede its implementation). Keep the graph acyclic.
   Then assign priorities so that, among claimable items, priority order equals the intended
   order: `critical` for the item that unblocks the most, `high` for enabling work, `medium` for
   independent fixes, `low` for fillers (docs, cleanups) the orchestrator picks only when nothing
   else is claimable. Priority only matters among *claimable* items — a blocked `critical` issue
   is harmless because its edges gate it, so there is no need to demote and re-promote.
5. **Encode into the tracker** over MCP (`add_comment`, `manage_issue_relation`, `update_issue`):
   one "Execution notes" comment per item using `references/execution-note.md`; the new edges;
   priorities; and `status: ready` for every planned task — including currently blocked ones,
   because `is_claimable` already accounts for unresolved blockers and a `ready`+blocked issue
   becomes claimable the moment its blockers close with no manual flip. Use idempotency keys
   (`exec-notes-<date>-<ISSUE>`, `plan-edge-<src>-<dst>`) so a rerun is safe.
   For an atomic new plan, use `validate_issue_plan` to validate the complete proposed plan and
   then `apply_issue_plan` to apply it. For refreshes or partial changes, use idempotent
   `add_comment`, `manage_issue_relation`, and `update_issue` operations where appropriate.
   Validation is read-only; apply and relation/comment/status writes are live mutations, not
   a dry-run, and must be reported explicitly.
6. **Verify.** Query live tracker state again. Page
   `list_issues(statuses:["ready"], is_claimable:true, sort:"priority", ...)` until
   `has_more:false`, retaining `project_ref`, and compare the returned ordered IDs to the
   expected first-wave order. Independently compare planned notes, priorities, `ready` statuses,
   and live `blocks` edges to live tracker state (narrower per-issue calls and paged activity or
   review requests when needed). A capped planning graph is not proof of an empty queue or a
   complete graph. If facts cannot be retrieved because tools, scope, paging, or permissions are
   missing, report the plan as incompletely verified: do not claim verification or completeness.
7. **Print the map** using `references/plan-map.md` — one line per item, grouped by wave, with
   route and blockers, plus release checkpoints and guardrails. Keep it under ~80 lines; the
   detail lives in the notes.

## Routing and cost rules (summary; details in `references/routing.md`)

- "Orchestrator" and "executor" are roles, not agent names — notes must not assume a specific
   harness. `references/routing.md` defines the resolution order (dedicated executor → generic
   executor with sufficient capability → orchestrator implements the brief and records the
   deviation).
- The executor gets fully specified briefs: exact files, symbols, acceptance criteria,
  commands. It never authors migrations, transaction boundaries, or public schema decisions.
- The orchestrator does the slice that requires a decision, then hands the bounded implementation
   remainder down (O→E). Decision-only items (record a decision, amend a doc) are O.
- Pair items for parallel execution only when write sets are disjoint and checks are independent;
  say so explicitly in both notes.
- Migrations are serialized through the orchestrator and numbered in plan order; every
  data-rewriting migration needs a populated-database test.
- Each note names one focused check; the full integration suite runs once per wave, not per item.

## Re-planning

When asked to refresh: open/snapshot as above, drop terminal items, keep existing notes that are
still accurate (append a dated correction comment instead of rewriting history), add notes for
new issues, and re-rank. Report what closed since the previous plan before printing the new map.
If the live scope or closure facts are unavailable, say that refresh is incomplete rather than
assuming it is current.
