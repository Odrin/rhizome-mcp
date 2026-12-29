# Status board contract

This document is the canonical contract for the shipped status board in Rhizome MCP.

## 1. Scope

The status board is a loopback-only, read-only, single-user local status display. It surfaces live project state including active work attempts (leases), blocked issues and their reasons, pending review requests, and a bounded planning graph for dependency inspection.

The board is not a hosted service, does not support authentication, multi-user access, or remote deployment, and does not accept writes from the browser or any client. It is designed for a single developer running locally to inspect project state during concurrent agent work.

## 2. Output surfaces

The status board data is surfaced through four independent rendering paths, each with its own compatibility guarantee:

- **CLI table** (`rhizome-mcp board`): ASCII table with status counts, active leases, blocked issues, and the review queue. Format is human-friendly and intentionally compact. Future CLI improvements do not break existing consumption of this output.
- **CLI JSON** (`rhizome-mcp board --format json`): Complete board data as structured JSON. The JSON schema is authoritative; table rendering applies domain-specific summarization and does not carry the full scope of the JSON shape. Future schema evolution is additive; clients must tolerate unknown fields.
- **Static HTML snapshot** (`rhizome-mcp board --output PATH`): A self-contained, embeddable HTML file with inline CSS and all data needed for rendering. The snapshot is a discrete artifact; snapshots from different times are independent and do not communicate with any server. The snapshot is suitable for archival, diff, sharing, or embedding in CI reports. Optional scoping flags narrow the export without affecting the default unscoped output:
  - `--epic <ID>` — unarchived epic and its non-archived descendants (up to 500 nodes).
  - `--root <ID>` with optional `--depth <N>` (`0..5`) and `--max-nodes <N>` (`1..500`) — graph fragment rooted at an unarchived issue.
  - `--preview` (requires `--epic` or `--root`) — prints scope summary, truncation flag, omitted cross-boundary edge counts, and included issues in `table` or `json` format.
  - Omit both selectors for a full export. An explicit `--epic` or `--root` requires a nonblank `ISSUE-N` or ULID. Empty, malformed, unknown or archived targets, a non-epic `--epic` target and out-of-range limits fail with a usage error (exit code `2`) without creating or overwriting the output file.
  - Invalid combinations (`--epic` + `--root`, `--serve` with scope/preview flags, `--depth`/`--max-nodes` without `--root`, `--preview` without scope, `--preview` + `--output`) also exit with code `2`.
  - Scoped exports recompute aggregate counts strictly over included issues, redact all side collections to in-scope IDs, and omit cross-boundary edges from SVG/Mermaid while reporting only their incoming/outgoing counts.
- **Served board** (`rhizome-mcp board --serve`): An independent HTTP process listening at a loopback endpoint, with JSON API routes and an interactive HTML page. The served process lives outside any MCP session or command context and terminates on interrupt.

Each surface independently renders the same board result. None carry backwards compatibility burden for the others; a change to the table format is independent of the JSON schema, which is independent of the HTML rendering.

## 3. Routes and response shapes

All routes are GET/HEAD only. Any other HTTP method returns 405 Method Not Allowed with `Allow: GET, HEAD` header.

- **`GET /`** — HTML board page (interactive, conditional `ETag` / `If-None-Match` refresh)
- **`GET /search`** — HTML search page (safe plain-text token quoting preserving `"quoted phrases"`, implicit multi-term AND matching, and direct `ISSUE-N`/ULID issue matching alongside FTS5 snippet results). Accepts the same filter allowlist as `GET /api/search` (allowing blank `q` and blank `entity_type=` for HTML form compatibility while still validating all other filter parameters).
- **`GET /issues/{id}`** — HTML issue-detail page (including attempts, activities, notes, and related issues)
- **`GET /api/board`** — JSON board data (supports ETag / If-None-Match for conditional refresh)
- **`GET /api/events`** — Server-Sent Events (`text/event-stream; charset=utf-8`) live-update stream (`HEAD /api/events` returns headers with `200 OK` and no body)
- **`GET /api/search`** — JSON search results. Query allowlist: single-valued `q` (required; omitting it or passing blank returns `400`), `limit` (`0..100`), `cursor`, `snippet_length` (`0..1000`), `include_archived` (`true`, `false`, `1`, or `0`, case-insensitive), `epic_id` (non-empty `ISSUE-N` or canonical ULID), `issue_id` (non-empty `ISSUE-N` or canonical ULID); repeatable `entity_type` (`issue`, `comment`, `decision`, `review`, `attempt_note`, `workflow_policy`, `gate_evidence`, `reservation`; blank values are ignored for HTML form compatibility), `status` (valid issue status), and `label` (non-empty trimmed, case-insensitively duplicate-checked). Malformed query strings, unknown parameters, duplicate single-valued or repeatable parameters, or invalid enum/identifier values return `400` with JSON `{"error": "..."}` containing an actionable message without leaking SQLite internals; `domain.CodeIssueNotFound` (for example an unknown `epic_id` or `issue_id`) returns `404` with JSON `{"error": "issue not found"}`. Plain-text queries are safely token-quoted (preserving explicit `"quoted phrases"`) and multi-word queries match all terms in any order. Exact `ISSUE-N` (case-insensitive) or canonical issue ULID queries surface the matching issue directly alongside FTS5 matches while enforcing `entity_type`, `include_archived`, `issue_id`, `epic_id`, `status`, and `label` filters and avoiding duplicates.
- **`GET /api/issue-list`** — Bounded, read-only paginated issue registry backed by `IssueService.ListIssues` (including `done` and `cancelled`, independent of the planning graph's 100-node limit). Supports `GET`/`HEAD` (`405 Allow: GET, HEAD` otherwise) and inherits all Host/Origin/CSP/no-store protections. Separate route preserving bare `/api/issues` returning `404`. Query allowlist: repeatable `effective_status`, `priority`, `type`, `label`; single-valued `parent_issue_id` (non-empty `ISSUE-N`, case-insensitive, or canonical ULID), `is_claimable`, `is_blocked`, `include_archived` (default `false`; each accepts `true`, `false`, `1`, or `0`, case-insensitive), `sort` (`priority` | `created_desc` | `updated_desc` | `sequence_desc`, default `priority`), `limit` (`1..100`, default `20`; `0` uses default), and `cursor` (opaque keyset cursor). Malformed query strings (such as invalid percent-encoding or `;` separators), unknown, duplicate single-valued, or invalid parameters return `400` with JSON `{"error": "..."}` without SQLite internals. Returns `{items, next_cursor, has_more}`; each item omits body fields (`description`, `acceptance_criteria`), session IDs (`created_by_session_id`, `archived_by_session_id`), lease tokens, and comparison values. The browser opens `/#issues?effective_status=<status>` from status count cards and main navigation (`/#issues`), keeping deep links, Back/Forward history, and a single SSE stream.
- **`GET /api/graph`** — Bounded, read-only JSON graph projection backed by `GraphService` (`GET`/`HEAD`, `405 Allow: GET, HEAD` otherwise, `503` JSON `{"error": "graph unavailable"}` when unavailable, same Host/Origin/CSP/no-store posture). Query allowlist: single-valued `epic` (non-empty `ISSUE-N` or canonical ULID), `root` (non-empty `ISSUE-N` or canonical ULID; mutually exclusive with `epic`), `depth` (`0..5`), `max_nodes` (`1..500`, default `100`), `include_terminal` (`true`/`false`/`1`/`0`, case-insensitive, default `false`), `include_hierarchy` (`true`/`false`/`1`/`0`, case-insensitive, default `true`); repeatable `relation_type` (`blocks`, `related_to`, `duplicates`; duplicate values rejected). Malformed query strings, unknown/duplicate/invalid parameters, `epic`+`root` together, archived roots, or non-epic targets for `epic` return `400` JSON `{"error": "..."}`; unknown roots return `404` JSON `{"error": "issue not found"}`. In unscoped mode (neither `epic` nor `root`), calls `GetPlanningGraph` (defaulting to `blocks` and derived `contains` hierarchy edges, adding `related_to` when requested) and omits `scope`. In `epic` and `root` modes, shares the same scoped graph assembly as CLI `board --epic`/`--root` (node deduplication, intra-scope vs cross-boundary edge splitting, derived `contains` edges governed strictly by `include_hierarchy`, non-hierarchy edges filtered by `relation_type` when supplied, and `node_limit`/graph truncation reporting). Returns `{scope?, root_issue_id?, nodes, edges, entry_points, blocking_nodes, summary, truncated, truncation_reason?, retained_node_count}` where `nodes` uses the redacted issue-list projection (omitting `description`, `acceptance_criteria`, session IDs, lease tokens, and comparison values) and collection fields are always non-nil arrays. Emits a strong semantic `ETag` computed over the response payload and returns `304 Not Modified` on matching `If-None-Match` (`HEAD` omits the body while preserving `ETag` and `Content-Length`).
- **`GET /api/changes`** — Bounded, read-only redacted project change feed backed by `SearchService.GetChanges` (supports `GET`/`HEAD`, `405 Allow: GET, HEAD` otherwise, `503` if unavailable, same Host/Origin/CSP/no-store posture). Query allowlist: single-valued `since_event_id` (>= 0, default `0`), `limit` (`1..100`, default `50`; `0` uses default), `category` (`all` | `highlights` | `attempt` | `blocker` | `review`, default `all`), repeatable `event_type`. Malformed, unknown, duplicate single-valued, or invalid parameters return `400` JSON `{"error": "..."}`. Returns `{events, latest_event_id, next_event_id, has_more, cursor_reset}`; each event contains only `{id, category, event_type, issue_id?, issue_display_id?, issue_title?, attempt_id?, summary, created_at}` (no raw payload, session IDs, lease tokens, checkpoints, descriptions, comments, or comparison values). `issue_display_id` and `issue_title` are resolved in one batched snapshot lookup with no status or archive filter so `done`, `cancelled`, and archived issues still resolve. When `since_event_id > latest_event_id`, returns `cursor_reset: true` with empty `events`. The browser stores the visit cursor locally per `project_id` under `rhizome.board.changes.v1.<project_id>` (zero project writes, port-independent), anchors at `latest_event_id` on first visit, never auto-advances on SSE invalidation, advances strictly to loaded events on explicit `Mark all read`, and degrades to in-memory state when browser storage is unavailable.
- **`GET /api/issues/{id}`** — JSON issue detail (supports ETag / If-None-Match). The bare `/api/issues` path reaches the same handler but has no issue to resolve and returns 404.
- **`GET /api/issues/{id}/activity`** — Independent cursor-paginated issue activity feed backed by `ActivityService.GetIssueActivity` (`GET`/`HEAD`, `405 Allow: GET, HEAD`, `503` if unavailable, `404` for missing issues, works on archived issues). Query allowlist: `cursor`, `limit` (`1..100`, default `20`), `order` (`newest_first`), and repeatable `entity_type` (`comment` | `decision` | `review` | `attempt` | `attempt_note` | `event` | `artifact` | `gate_evidence` | `reservation`, mapped to the corresponding activity category). Malformed, unknown, empty, duplicate (including duplicate `entity_type`), or invalid parameters return `400` JSON `{"error": "..."}`. Returns redacted `{items, next_cursor, has_more}` omitting comparison values, lease tokens, and session IDs. Summaries include decision title and summary (`<title> — <summary>` when both are non-empty and distinct), attempt kind/status/optional `agent_label` (never `session_id`) plus optional result summary or failure/interruption reason code, and review status/target issue version/purposes.
- **`GET /api/issues/{id}/reservations`** — Independent cursor-paginated issue reservation history backed by `ReservationService.ListReservations` (`created_at DESC, id DESC`, `GET`/`HEAD`, `405 Allow: GET, HEAD`, `503` if unavailable, `404` for missing issues, works on archived issues). Query allowlist: `cursor`, `limit` (`1..100`, default `20`), `status` (`all` | `active` | `released`, default `all`). Returns `{items, next_cursor, has_more}` omitting `comparison_value`, lease tokens, and session IDs. Both pagination cursors are independent of the `/api/issues/{id}` ETag.
- Anything else — 404 Not Found

Board CLI JSON and `/api/board` share a response shape. Both responses and `/api/issues/{id}` (along with their inline `<template id="board-bootstrap">` seeds) add a top-level `"project_id"` containing the canonical project ULID and optional `"project_name"` containing the configured project display name, both read directly from the `projects` table inside the same SQLite read snapshot; they are never derived from paths, URLs, browser storage, or session references. The `/search` bootstrap payload also includes `"project_name"` when non-empty, plus non-nil `statuses` and `labels` arrays and optional `epic_id` / `issue_id` fields when those filters are supplied.

On `active_attempts[]`, existing fields are extended with:

- **`checkpoint_count`** — count of `attempt_notes` rows recorded for that active attempt, queried in one batched `GROUP BY attempt_id` read (zero note bodies, zero per-attempt queries).
- **`last_checkpoint_at`** — optional UTC timestamp of the newest `attempt_notes` row for that active attempt (`MAX(created_at)`).

On `review_requests[]`, existing fields (`id`, `issue_id`, `issue_display_id`, `issue_title`, `status`, `target_issue_version`, `created_at`) are preserved and extended with:

- **`target_event_id`** — the frozen review request's target event position (never the latest project event).
- **`target_freshness`** — `"fresh"`, `"stale"`, or `"unknown"`, computed with the same event-aware SQLite staleness rules as `ListReviewRequests` (batched over retained requests with zero per-row reads; never inferred from version equality).
- **`review_claimable`** — `true` only when the request is `open`, `target_freshness` is `"fresh"`, and the owning issue is claimable for review (unarchived `task`/`bug`, `status = 'review'`, no active lease, and zero unresolved blockers). Missing or unknown state degrades to `"unknown"` and `false`.
- **`purposes`** — optional sorted list of review purposes covered by the request (omitted when empty).

Board CLI JSON and `/api/board` also include **`entry_point_prompts`** (always an array, empty when there are no entry points), preserving the exact order of `planning_graph.entry_points`. Each element `{issue_id, display_id, issue_type, is_claimable, is_blocked, resume_attempt_id?, review?}` is computed in the same single SQLite read snapshot using constant batched queries (zero N+1 reads), reusing the same review freshness/claimability and resumable interrupted work-attempt (requiring at least one `checkpoint` note) rules as `prompt_context`, with zero checkpoint bodies, lease tokens, or token hashes.

The browser overview orders open review requests oldest-first by default (with a newest-first toggle, scoped to the displayed bounded window when truncated) and renders explicit `Fresh`, `Stale target`, and `Freshness unknown` indicators alongside target version, frozen target event (when expanded), and age using zero client version heuristics and zero per-review requests. Replaced (`superseded`) and closed requests leave the open `review_requests[]` projection.

`planning_graph.truncation_reason` is optional and, when known, is `"node_limit"` or `"entry_point_limit"`. Unknown values are omitted. `/api/search` results may include `"issue_display_id":"ISSUE-42"` alongside the existing `issue_id`; results without an owner, including stale indexed references to a missing issue, omit both. CLI, MCP, and served HTML search retain the indexed `issue_id` for stale references.

The issue-detail API preserves its existing capitalized domain keys (such as `Issue`, `Graph`, `OpenReview`, and `Gates`), populates `LatestAttempt`, `OpenReview`, `LatestDecision`, and `Decisions` authoritatively inside the same SQLite read snapshot (independent of the bounded 20-item activity slice: latest `work_attempts` row, active decisions up to 20 with `LatestDecision` falling back to the newest decision of any status when no active decision exists), and adds:

- **`project_name`** — optional configured project display name from `projects`.
- **`OpenReviewState`** — optional `{target_freshness, review_claimable}` matching `prompt_context.review` when an open review exists (omitted when none).
- **`Decisions`** — non-nil array of up to 20 newest active decisions for the issue (empty array when none).
- **`effective_status`** — computed by the server (e.g. `"ready"`).
- **`prompt_context`** — a read-only eligibility object `{is_claimable, is_blocked, review, resume_attempt_id}` computed inside the same SQLite read snapshot:
  - `is_claimable` and `is_blocked` reflect the current issue projection with active leases and unresolved blockers at the snapshot clock.
  - `review` is `null` or the owning issue's current open review request in the same snake_case shape as `review_requests[]`, loaded independently of the bounded 20-item activity slice.
  - `resume_attempt_id` is non-null only when the issue is claimable `ready` work with no active lease, the latest ended attempt (treating un-swept expired active attempts as ended at `lease_expires_at`) has `kind = 'work'` and `status = 'interrupted'`, and at least one checkpoint note belongs to that exact attempt (checked by existence only).

**Redaction and client decoding:** `prompt_context`, `entry_point_prompts`, `active_attempts` checkpoint progress, `OpenReviewState`, `Decisions`, and board review additions never include lease tokens, token hashes, comparison values, or checkpoint/attempt note bodies. All additive fields participate in both the board's semantic ETag and the issue-detail ETag bytes, so changes to project identity or display name, checkpoint progress, review purposes, entry-point prompt eligibility, freshness, claimability, frozen target event, resumable attempt, or authoritative issue-detail summaries yield a new validator. Browser decoders validate canonical ULIDs, require non-negative safe integers for `checkpoint_count` and positive safe integers for prompt target version/event fields, and filter `purposes` to non-empty strings; missing, older, malformed, or hostile metadata degrades safely without breaking page rendering or enabling unsupported actions. The standalone offline HTML snapshot (`board --output`) is unchanged. Internal lookup maps and live status bookkeeping are not serialized.

If the underlying board service is unavailable, all routes return 503 Service Unavailable with body `service unavailable` (omitting the body for `HEAD` requests).

## 4. Live updates (SSE), ETag semantics, and polling fallback

### Server-Sent Events (`GET /api/events`)

- **Security and transport headers**: Inherits all board HTTP security headers (`Content-Security-Policy` including `connect-src 'self'`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, `Cache-Control: no-store`), runtime loopback/Host/Origin checks, `405 Method Not Allowed` (`Allow: GET, HEAD`) for non-GET/HEAD methods, and `503 Service Unavailable` when the board service is nil. SSE responses additionally set `Content-Type: text/event-stream; charset=utf-8` and `X-Accel-Buffering: no`.
- **Deadline handling**: `GET /api/events` clears the per-request write deadline via `http.ResponseController.SetWriteDeadline(time.Time{})` (ignoring `http.ErrNotSupported`) so the server's `30s` `WriteTimeout` does not close idle streams.
- **Events**:
  - Initial flush on stream open: `retry: 2000` followed by `event: ready` with JSON payload `{"watermark":"<digest>"}`.
  - Change notifications: a shared lazy-started SSE poller polls a lightweight single-snapshot SQLite watermark (combining the `DB` write generation counter, connection-local `PRAGMA data_version`, and an indexed active-lease query over `work_attempts`) at a default `500ms` cadence—falling back to a semantic `GetBoard` ETag digest if the service does not implement `BoardWatermarkProvider`—and emits `event: board_changed` with `{"watermark":"<digest>"}` whenever the watermark changes.
  - Polling failure: emits `event: board_error` with `{}` once per failure period, without exposing error details. On recovery it emits `event: ready` with the current watermark.
  - Keepalive: emits `: keepalive` comment lines every `15s` of stream inactivity and exits promptly when the request context finishes.
- **Browser client behavior & fallback**: SSE watermarks are change-detection hints only and are never treated as data payloads or HTTP `ETag` validators. Served routes (`/`, `/search`, `/issues/{id}`) ship the Vue 3 client hydrated from the inline `<template id="board-bootstrap">` JSON seed while preserving the server-rendered Go HTML fallback for disabled JavaScript or mount failure:
  - **Vue JSON refresh client (`useLiveResource`)**: Seeds initial validated data and strong `ETag` from the inline bootstrap payload and starts in `connecting`. Board overview (`/`) and hash graph (`/#graph`) share one `/api/board` controller; each issue-detail route creates its own `/api/issues/{encoded id}` controller; search (`/search`, `/api/search`) has no live controller. While visible, the controller opens one `/api/events` stream and coalesces the first `open` or `ready` per connection generation (including recovery after `error` or `board_error`) into one catch-up conditional GET while suppressing the paired signal. It refreshes on `board_changed` and on a changed `ready` watermark after handshake. Requests use `cache: "no-store"` and `If-None-Match` with only the resource's own strong `ETag`. At most one GET is active with one queued dirty bit; changes arriving while a request is in flight coalesce into one follow-up after success, while failures retain dirty demand for delayed retry. A `304` response is accepted only with a prior strong `ETag` and matching returned validators when present; a `200` response requires a quoted strong `ETag`, a matching `X-Board-ETag` when present, valid JSON, and decoder success including expected issue identity. Data and `ETag` commit atomically and `lastSuccess` updates on success only; the client never refreshes via `DOMParser`. A `404` on a vanished issue transitions to `unavailable` (with a back link to `/`) with no retry loop. On failure, the last good view is preserved and marked `stale`, retrying with `1s` base backoff doubled up to `30s` with a `0.75–1.25` jitter factor and final delay capped at `30s`, including failed reads while SSE is healthy. The controller allows native reconnect and reopens a `CLOSED` stream on retry; when `EventSource` is unavailable or fails to construct, it syncs immediately and polls every `15s` on success. Status shows `live` only after a successful sync with a healthy stream, otherwise `polling` after successful recovery, and retry delays reset on success. On `hidden`/`pagehide` it closes the stream, aborts any active GET, clears timers, and invalidates the generation; on `visible`/`pageshow` it restarts once. Disposal removes listeners and ignores late responses.
  - **Themes & offline snapshot**: Both the served board and the standalone `board --output` HTML snapshot default to the system color scheme with explicit `System` / `Light` / `Dark` controls (`localStorage` persistence on the served board, pure CSS radios with zero JavaScript on the offline snapshot). Print styles on `--output` force legible light output regardless of the selected theme.

### ETag and If-None-Match semantics

ETags on `/`, `/api/board`, and `/api/issues/{id}` are semantic, derived from the response content itself, not from timestamps or version counters. An unchanged board therefore yields byte-identical ETags and content.

`GET` and `HEAD /` emit both `ETag` and `X-Board-ETag` equal to the `/api/board` semantic validator derived from the exact `BoardResult` snapshot used to render that HTML (keeping `Cache-Control: no-store`). When `If-None-Match` matches on `/`, the server returns `304 Not Modified` with no body and both validator headers before rendering HTML/SVG. The served HTML embeds the same validator in both `<main data-board-etag="...">` and `<template id="board-bootstrap">`, so the Vue client seeds its initial validator without an extra `/api/board` roundtrip and refreshes via conditional `GET /api/board` (`If-None-Match`).

The served board search page (`/search`) continues to carry `X-Board-ETag` and embed `data-board-etag` derived from the rendered `BoardResult` snapshot, without returning HTML `304` (because search results depend on query parameters). The JSON contracts evolve additively. The semantic board digest includes the projected review-request display ID and title, known graph truncation reason, and active-reservation display ID.

`/api/board` and `/api/issues/{id}` maintain independent semantic strong `ETag` validators derived from their respective JSON representations. Validators are never shared across different issues or conflated with SSE watermarks.

A conditional request with an `If-None-Match` header matching the current ETag returns `304 Not Modified` with no body. This makes both SSE-triggered refreshes and fallback polling safe: if content has not changed, the response carries no data and the client's parse/render burden is zero.
Repeated `If-None-Match` header fields on `/`, `/api/board`, and `/api/issues/{id}` are combined as one comma-separated list before matching, preserving weak ETag and wildcard behavior.

## 5. HTTP method, Host, Origin and CSP posture

### Method enforcement

All routes accept GET and HEAD only. HEAD requests follow HTTP semantics: successful representations generated by a GET route have the same `Content-Length` as the GET representation, but no body is sent. Error responses also use the same status, content type, and representation length where a body is generated. Streaming and `304 Not Modified` responses retain their streaming/no-content semantics. POST, PUT, DELETE, and all other methods return 405 with the `Allow: GET, HEAD` header.

### Host and Origin validation

The server enforces the local trust boundary as described in [docs/08-local-http-transport.md](docs/08-local-http-transport.md), using the same validation rules as the MCP HTTP transport:

- A missing or unparseable `Host` header returns 400 Bad Request. A bare hostname with no port is unparseable in this sense, so `Host: example.com` returns 400.
- A well-formed `Host` authority that does not match the bound loopback authority returns 421 Misdirected Request — both a wrong port (`127.0.0.1:1`) and a wrong host (`example.com:<bound port>`).
- If an `Origin` header is present and does not exactly equal `scheme://<bound authority>`, the request is rejected with 403 Forbidden.
- If no `Origin` header is present (typical for browser navigation and non-browser MCP clients), the request is allowed.

Forwarded headers (`Forwarded`, `X-Forwarded-*`) are not trusted.

### Content Security Policy

Every response carries:

```
Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; script-src 'unsafe-inline'; font-src 'self' data:; connect-src 'self'; base-uri 'none'; form-action 'none'
```

This policy prevents all external loads and blocks form submission from the page. Inline styles and scripts are permitted for the interactive board and search page. Images and fonts must be served by the same origin or inlined as data URIs.

### Other security headers

Every response also sets:

- `X-Content-Type-Options: nosniff` — Prevents MIME type sniffing.
- `Referrer-Policy: no-referrer` — Omits referrer information on all requests.
- `Cache-Control: no-store` — Prevents caching by browsers and intermediaries.

## 6. Bounded collections and truncation reporting

The board bounds four collections so responses stay predictable in size:

- **Blocked issues** — at most 100 entries.
- **Active attempts** — at most 100 entries.
- **Active reservations** — at most 100 entries.
- **Review requests** — at most 100 entries.

Each carries a boolean flag in the response's `truncation` object, surfaced in
the JSON response, the CLI table (as a `truncated` marker row), both HTML views
(as a text note below the table), and the semantic ETag. Each flag means "first
`MaxBoardCollectionLimit` shown; more exist", not a total. The flag is set when
the query that loaded the collection returned more results than the limit.

`attempt_gates` is one row per active attempt, so it shares `active_attempts`'s
flag.

**Active reservations:** only reservations held by active, unexpired attempts
are counted against the limit. The `truncation.active_reservations` flag
indicates that additional live reservations exist; overdue rows awaiting an
expiry sweep cannot displace them. Reservations whose holders fall outside
the separately bounded attempt list are shown in their own grouped section.

The planning graph is bounded separately, by a node budget (default 100 nodes,
maximum 500), and it *does* report its cut: the response carries `truncated`
and, when available, a single-valued `truncation_reason` whenever a *budget* dropped something a
larger budget would have kept — `"node_limit"` for the node budget,
`"entry_point_limit"` for the entry-point cap, with `node_limit` taking
precedence when both apply (which in practice it always does, since every entry
point is also a traversal root). Deterministic selection outcomes are not
truncation and set neither field: a terminal issue dropped because no relation
edge attaches it to retained work, or excluded outright by
`include_terminal: false`.

Two properties of the graph's node selection matter to a board consumer:

- Non-terminal work — anything not `done` or `cancelled` — claims the node
  budget first. Terminal work is admitted afterwards, and only where a relation
  edge attaches it to a retained node. The board additionally requests the graph
  with terminal issues excluded outright, so finished work cannot consume the
  budget at all.
- `summary.entry_point_count` is computed over every claimable issue in the
  snapshot, not over the returned `nodes`, so truncation can never shrink how
  much claimable work a client is told exists. The consequence is that
  `entry_points` may name an issue that does not appear in `nodes` — under the
  node budget, and equally when an issue lies outside the traversal depth.
- The serialized `entry_points` list is capped at the same node budget, keeping
  the board's JSON, table and ETag payloads bounded on a project with thousands
  of claimable issues. `entry_point_count` greater than `len(entry_points)`,
  together with the truncation reason, is how a consumer sees that the list was
  capped; the kept prefix follows the deterministic snapshot order, so a live
  board poll does not see the window shuffle.

## 7. Workflow gate visibility

The board surfaces workflow-gate state (docs/02 §17) read-only, reusing the
same compact summary `get_work_context` reports so a human reading the board
and an agent reading context see identical state (ISSUE-175).

- **Board pages and JSON** carry one gate-progress row per active attempt
  (`attempt_gates`, joined to `active_attempts` by `attempt_id`): the
  enforcement point the attempt holder will hit, the frozen snapshot
  fingerprint when one supplied the requirements, requirement/satisfied
  counts, and each unmet requirement's key and reason. The collection shares
  the active-attempts bound. The HTML attempt table renders this as a
  `Gates` column — progress as text (`1/2 satisfied`, or `none apply`), with
  unmet requirement keys listed beneath. Issues without an active attempt
  are not evaluated on the board; their summary is on their issue-detail
  page.
- **Issue-detail pages and JSON** always carry the issue's full summary
  (`Gates`): the evaluated enforcement point (an active attempt evaluates
  its frozen snapshot at `complete_work_to_done`, otherwise live policies at
  `claim_work`), progress counts, and one row per unmet requirement with its
  reason and the imperative next action that clears it. A project with no
  matching policies reports `requirement_count` 0 and the page states that
  no gate requirements apply — the no-policy compatibility case.

Gate state participates in the semantic ETags of §4, so a polling client
refreshes when a requirement is satisfied even if nothing else changed. The
served board remains read-only: gate state is displayed, never mutated, from
the browser.

### Contextual agent prompts

The served Vue board offers deterministic English prompts built strictly from validated IDs and live server eligibility:

- **Available actions**: `Copy implementation prompt` (claimable `ready` task/bug), `Copy review prompt` (fresh open review targeting exact `target_issue_version` and `target_event_id`), `Copy resume prompt` (primary ahead of implementation only when the server provides a validated `resume_attempt_id`), `Copy analysis prompt` (read-only blocker analysis on blocked detail and overview blocker rows), `Copy gate analysis prompt` (read-only gate analysis when unmet requirements exist, including active work without granting takeover), `Copy orchestration prompt` (live unarchived/unblocked `open` or `ready` epic — never embeds child lists or titles), and `Copy context prompt` (read-only fallback). Standalone `Copy issue ID` and `Copy issue link` remain available on issue detail.
- **Preview and copy**: Hovering or focusing a prompt button shows the exact text that will be copied. Activating the button writes that exact text to the clipboard; when clipboard access is denied, a manual copy dialog opens with the same text pre-selected. Alternative actions live in the `More actions` menu.
- **Read-only limits and verification**: Prompts never trigger browser-side MCP mutations, never include lease tokens, token hashes, checkpoint contents, blocked reasons, gate text, or child titles, and are suppressed when the board snapshot is stale, unavailable, archived, or missing a canonical `project_id`. Always verify the returned `project_id`, `issue_id`, `display_id`, and live state inside MCP before acting.

## 8. Process lifetime and stdout contract

The served board is an independent process started by `rhizome-mcp board --serve` and is unrelated to any MCP session context. It holds no session state and terminates cleanly on interrupt (SIGINT/SIGTERM).

On successful listen, exactly one line is written to stdout:

```
http://HOST:PORT/
```

(with trailing slash). The VS Code extension parses this line to extract the server endpoint. Treat it as a stable contract: the format must not change.

## 9. Rollback

No database or schema migration accompanies the Vue board cutover. To roll back, redeploy a complete earlier `rhizome-mcp` binary or rebuild the verified pre-migration revision (`8a7380c`) or immediate pre-cutover revision (`d219f73`) from a temporary checkout without mixing old scripts and new templates:

```sh
ROLLBACK_DIR="$(mktemp -d)"
git archive 8a7380c | tar -x -C "$ROLLBACK_DIR"
(cd "$ROLLBACK_DIR" && CGO_ENABLED=0 go build -trimpath -o "$ROLLBACK_DIR/rhizome-mcp" .)
```

The project SQLite database works identically with both binaries.

## 10. Scope exclusions

The status board explicitly does not include:

- Write operations from the browser or any remote client. The board is read-only.
- Authentication or user accounts. It is local-only and has no credential or permission model.
- Remote or multi-user hosting. It is not designed for deployment on the internet or behind a reverse proxy.
- Cross-origin requests. CORS is not implemented; only same-origin requests (or requests with no Origin header) are accepted.
