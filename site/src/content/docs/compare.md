---
title: "How rhizome-mcp Compares"
description: "Mechanism-level comparison of rhizome-mcp with beads, Kata, Guild, and Backlog.md on crash recovery, atomic claims, review staleness, response budgets, and gates."
---

<!--
Editor rules for this page (keep them; they are part of the page contract):
1. Compare on guarantees under failure, never on feature nouns. Local-first,
   SQLite, MCP-native, issue graphs, and full-text search are table stakes
   shared by a dozen tools; they prove nothing.
2. Every cell is a falsifiable mechanism claim. "No documented equivalent"
   means: not present in that project's README/docs at the pinned version —
   it is a statement about their documentation, not their roadmap.
3. Every rhizome-mcp "yes" links to the spec section or the integration test
   that enforces it. Every competitor claim is checked against their docs at
   the pinned release listed under the matrix.
4. Never characterize a competitor's code quality, community, or drama.
   Mechanism statements only.
5. Re-verify the matrix on every rhizome-mcp minor release and update the
   "Last verified" line. A stale date is a bug; file an issue.
-->

This page compares rhizome-mcp with other local task trackers built for AI
coding agents. It deliberately does not compare feature lists — issue graphs,
SQLite storage, and MCP support are common to most tools in this category.
Instead it asks what each tool **guarantees when things go wrong**, because
coding agents crash, lose context, and collide as a matter of routine. All
claims are pinned to specific versions and linked to each project's own
documentation; if anything here is stale or unfair,
[open an issue](https://github.com/Odrin/rhizome-mcp/issues).

## Five questions to ask any agent task tracker

**1. What happens when an agent dies mid-task?**
Agent processes exit, laptops sleep, API calls time out. If possession of a
task is stored as a status, a dead agent holds that task until a human or
external reaper cleans it up. The question is whether possession is temporary
and self-releasing without an external reaper.

**2. Can two sessions claim the same task?**
Parallel sessions independently pick the "next obvious task". If claiming is
not atomic — and enforced below the application layer — both proceed, and the
collision surfaces later as conflicting edits.

**3. Can a review approve code that changed after the review was requested?**
If a review request points at "the task" rather than an exact version of it,
an approval can land on content the reviewer never saw. The question is
whether stale approval is structurally impossible or merely unlikely.

**4. What does a 100-issue board cost in context tokens?**
Every response the tracker returns is paid for out of the agent's context
window. The question is whether response sizes are bounded by a tested
contract or just happen to be small today.

**5. Can an interrupted attempt be resumed by a different session?**
Context limits end sessions mid-task. The question is whether the next
session resumes structured state — what was done, what remains, how to
verify — or re-derives everything from scratch.

## Guarantee matrix

| Guarantee | rhizome-mcp | beads | Kata | Guild | Backlog.md |
| --- | --- | --- | --- | --- | --- |
| Task frees itself after a crash | **Yes** — claims are renewable expiring leases; `in_progress` is [derived, never stored](https://github.com/Odrin/rhizome-mcp/blob/main/docs/02-domain-model.md#33-stored-status-semantics); exercised by [crash_restart_test.go](https://github.com/Odrin/rhizome-mcp/blob/main/integration/crash_restart_test.go) | **Reaper required** — claims take a node-local TTL (`bd heartbeat`), but `in_progress` stays held until an external supervisor runs `bd reclaim` | **Opt-in (`--ttl`)** — `kata claim --if-unowned --ttl` expires for `kata next`; default claims without `--ttl` do not expire | No — claims (`quest_accept`) do not expire | No claim mechanism |
| Double-claim prevented at the storage layer | **Yes** — [one active attempt per issue](https://github.com/Odrin/rhizome-mcp/blob/main/docs/02-domain-model.md#51-ownership) via a partial unique index; raced in [claim_race_test.go](https://github.com/Odrin/rhizome-mcp/blob/main/integration/claim_race_test.go) | Atomic claim | Atomic claim | Atomic claim | No — files merge in git |
| Stale review approval impossible | **Yes** — review requests pin issue version + event position and [supersede automatically on drift](https://github.com/Odrin/rhizome-mcp/blob/main/docs/09-review-workflow.md#staleness-and-concurrency) | No documented equivalent | No documented equivalent | No documented equivalent | Human review checkpoints (convention) |
| Response sizes bounded by a tested contract | **Yes** — [byte budgets per tool](https://github.com/Odrin/rhizome-mcp/blob/main/docs/03-mcp-tools.md#3-response-budgets-and-client-guidance) asserted by [response_budgets_test.go](https://github.com/Odrin/rhizome-mcp/blob/main/integration/response_budgets_test.go) (100 issues <= 64 KiB) | Compaction of old issues (different mechanism; no tested bound) | No documented equivalent | No documented equivalent | No documented equivalent |
| Interrupted attempt resumable by another session | **Yes** — [attempts](https://github.com/Odrin/rhizome-mcp/blob/main/docs/02-domain-model.md#5-workattempt) are first-class, with checkpoints and structured finish states | Issue notes and memories (`bd note`, `bd remember`); no attempt entity | Issue metadata (`work.attention` with `--if-match` revision guard); no attempt entity | Handoff brief / parting scroll (free-form note) | Free-form notes in the task file |
| Mutex over non-issue resources (ports, migrations, deploy slots) | **Yes** — [leased resource reservations](https://github.com/Odrin/rhizome-mcp/blob/main/docs/12-resource-reservations.md), raced in [reservation_race_test.go](https://github.com/Odrin/rhizome-mcp/blob/main/integration/reservation_race_test.go) | Single rig-wide merge-queue slot (`bd merge-slot`); no general path/resource reservation on claims | No documented equivalent | Tracks files a quest touches (informational) | No documented equivalent |
| Quality gates evaluated server-side against submitted evidence | **Yes** — [workflow gates](https://github.com/Odrin/rhizome-mcp/blob/main/docs/09-review-workflow.md#relationship-to-workflow-gates) with per-attempt frozen requirement snapshots | Async wait gates (`bd gate` for human/timer/GitHub/bead blockers), not policy-evaluated evidence | Evidence attached to `kata close`; gated workflows are a convention over blocked child issues | No documented equivalent | Acceptance criteria + DoD checklists (convention) |

**Last verified: 2026-12-11** against
[beads v1.4.0](https://github.com/gastownhall/beads/tree/v1.4.0),
[Kata v0.26.0](https://github.com/kenn-io/kata/tree/v0.26.0),
[Guild v0.4.1](https://github.com/mathomhaus/guild/tree/v0.4.1), and
[Backlog.md v1.57.4](https://github.com/MrLesk/Backlog.md/tree/v1.57.4),
using each project's README and documentation at that version.
"No documented equivalent" is a claim about documentation at that pin, not
about anyone's roadmap.

## rhizome-mcp vs beads

[beads](https://github.com/gastownhall/beads) is the most widely adopted
tracker in this category. It stores issues in a version-controlled database
([Dolt](https://github.com/dolthub/dolt), running embedded by default with an
opt-in `dolt sql-server` mode), which gives it something rhizome-mcp
deliberately does not have: issue state that syncs across machines and clones
the way source code does. It also has a large third-party ecosystem — viewers,
TUIs, IDE setup commands, semantic compaction of old issues, and async wait
gates (`bd gate`) for timers, GitHub checks, and external blockers.

The mechanism difference: beads puts `.beads/` inside the repository and models
claims with stored `in_progress` state plus node-local TTL leases
(`bd heartbeat`) that depend on a periodic supervisor running `bd reclaim` to
revert stale issues back to open. rhizome-mcp puts a single `.agent-tracker.json`
marker in the repository, keeps SQLite outside it, derives `in_progress`
directly from active attempt rows (so expiry frees the task with no external
reaper), and enforces version-pinned review staleness, arbitrary resource
reservations on claims, and policy-evaluated gate evidence.

**Choose beads if** you want issue state distributed across machines through
Dolt/git and a rich ecosystem of companion tools. **Choose rhizome-mcp if** you
want single-machine multi-agent coordination with self-releasing leases,
version-pinned reviews, and nothing requiring a reaper.

## rhizome-mcp vs Kata

[Kata](https://github.com/kenn-io/kata) is the closest technical relative:
a local-first Go binary with SQLite storage and native MCP over stdio and
HTTP. Its packaging and human UX are extensive — Homebrew/deb/rpm packages,
a self-update command, a TUI and a browser UI, scheduled `kata cron` jobs,
issue attachments, semantic search, and a scale-out path (remote daemon,
federation, Postgres) that rhizome-mcp does not attempt. Closing work carries
an explicit completion claim with typed evidence and a commit SHA.

The mechanism difference is in the coordination model: Kata lets callers opt
into timed assignments (`kata claim --if-unowned --ttl`), stores handoff state
in revision-guarded `work.attention` issue metadata rather than first-class
work attempts, models gated workflows as a convention over blocked child
issues rather than server-enforced requirement snapshots, and does not
version-pin review requests or reserve arbitrary paths/ports atomically on
claims. rhizome-mcp has no TUI and no remote team-server story — by design.

**Choose Kata if** you want a polished tracker humans and agents share, with
first-class packaging and a path to a team or federated deployment. **Choose
rhizome-mcp if** agents are the primary users and you need derived
`in_progress` leases, resumable attempts, resource reservations, and enforced
review/gate integrity under concurrency.

## rhizome-mcp vs Guild

[Guild](https://github.com/mathomhaus/guild) is also a single Go binary with
embedded SQLite and a first-class MCP server. Its strengths are knowledge
retrieval and onboarding: hybrid BM25-plus-vector search (via an embedded ONNX
model or Ollama) over a typed knowledge archive with staleness lifecycles,
cross-project queries, Claude/Codex lifecycle hooks, and a one-call session
bootstrap (`guild_session_start`) that returns principles, the last handoff
brief, and the top claimable quest together. rhizome-mcp's search is FTS5 only.

The mechanism difference: Guild's quests are claimed atomically (`quest_accept`)
but held until cleared or forfeited — if the claiming agent vanishes, the quest
stays taken. Its handoff brief (`parting scroll`) is a free-form note rather
than a resumable attempt with structured finish states, and there is no
version-pinned review workflow, no server-evaluated gates, no atomic resource
reservations, and no optimistic versioning on writes.

**Choose Guild if** semantic knowledge retrieval and a lightweight
claim-and-go flow matter most. **Choose rhizome-mcp if** lease expiry,
structured attempt recovery, and review/gate integrity matter most.

## rhizome-mcp vs Backlog.md

[Backlog.md](https://github.com/MrLesk/Backlog.md) takes the opposite
architectural bet: every task is a Markdown file committed to the
repository. That means zero infrastructure, tasks reviewable in pull
requests like any other file, a polished kanban TUI and web board, and a
disciplined human-review model (review the spec, the plan, then the code).
It is the strongest expression of "your tracker is just files in git".

The mechanism difference follows from the storage: files have no atomic
claim, no lease, and no storage-level concurrency control — two parallel
sessions editing task state produce git merge conflicts rather than one
claim succeeding and one failing fast. Attempt state is whatever prose a
session leaves in the file.

**Choose Backlog.md if** you run one agent session at a time and want tasks
to live in git as reviewable files. **Choose rhizome-mcp if** you run
concurrent sessions and need claims, leases, and recovery to be enforced
rather than conventional.

## Other tools

[Taskmaster](https://github.com/eyaltoledano/claude-task-master) solves a
different problem — decomposing a PRD into ordered tasks — rather than
coordinating concurrent agents over time.
[Foremerge](https://github.com/naw103/foremerge) (`v0.7.0`, pre-1.0 MVP)
takes a complementary angle above Git worktrees — publishing intent claims
and provisional changesets to catch semantic conflicts before merge.
[Vibe Kanban](https://github.com/BloopAI/vibe-kanban) has announced it is
sunsetting, and
[Shrimp Task Manager](https://github.com/cjo4m06/mcp-shrimp-task-manager)
has seen no repository updates since August 2025. Beyond these, at least a
dozen projects share the "local-first, SQLite, MCP built in" description —
which is exactly why this page compares guarantees instead.
