# Status board contract

This document is the canonical contract for the shipped status board in Rhizome MCP.

## 1. Scope

The status board is a loopback-only, read-only, single-user local status display. It surfaces live project state including active work attempts (leases), blocked issues and their reasons, pending review requests, and a bounded planning graph for dependency inspection.

The board is not a hosted service, does not support authentication, multi-user access, or remote deployment, and does not accept writes from the browser or any client. It is designed for a single developer running locally to inspect project state during concurrent agent work.

## 2. Output surfaces

The status board data is surfaced through four independent rendering paths, each with its own compatibility guarantee:

- **CLI table** (`rhizome-mcp board`): ASCII table with status counts, active leases, blocked issues, and the review queue. Format is human-friendly and intentionally compact. Future CLI improvements do not break existing consumption of this output.
- **CLI JSON** (`rhizome-mcp board --format json`): Complete board data as structured JSON. The JSON schema is authoritative; table rendering applies domain-specific summarization and does not carry the full scope of the JSON shape. Future schema evolution is additive; clients must tolerate unknown fields.
- **Static HTML snapshot** (`rhizome-mcp board --output PATH`): A self-contained, embeddable HTML file with inline CSS and all data needed for rendering. The snapshot is a discrete artifact; snapshots from different times are independent and do not communicate with any server. The snapshot is suitable for archival, diff, sharing, or embedding in CI reports.
- **Served board** (`rhizome-mcp board --serve`): An independent HTTP process listening at a loopback endpoint, with JSON API routes and an interactive HTML page. The served process lives outside any MCP session or command context and terminates on interrupt.

Each surface independently renders the same board result. None carry backwards compatibility burden for the others; a change to the table format is independent of the JSON schema, which is independent of the HTML rendering.

## 3. Routes and response shapes

All routes are GET/HEAD only. Any other HTTP method returns 405 Method Not Allowed with `Allow: GET, HEAD` header.

- **`GET /`** — HTML board page (interactive, conditional `ETag` / `If-None-Match` refresh)
- **`GET /search`** — HTML search page (safe plain-text token quoting preserving `"quoted phrases"`, implicit multi-term AND matching, and direct `ISSUE-N`/ULID issue matching alongside FTS5 snippet results)
- **`GET /issues/{id}`** — HTML issue-detail page (including attempts, activities, notes, and related issues)
- **`GET /api/board`** — JSON board data (supports ETag / If-None-Match for conditional refresh)
- **`GET /api/events`** — Server-Sent Events (`text/event-stream; charset=utf-8`) live-update stream (`HEAD /api/events` returns headers with `200 OK` and no body)
- **`GET /api/search`** — JSON search results. Query parameters: `q` (required; omitting it returns 400), `entity_type`, `limit`, `cursor`, `snippet_length`, `include_archived`. Any other query parameter is rejected. Plain-text queries are safely token-quoted (preserving explicit `"quoted phrases"`) and multi-word queries match all terms in any order. Exact `ISSUE-N` (case-insensitive) or canonical issue ULID queries surface the matching issue directly alongside FTS5 matches while respecting `entity_type` and `include_archived` filters and avoiding duplicates. Invalid search requests return `400` with JSON `{"error": "..."}` containing an actionable message without leaking SQLite internals.
- **`GET /api/issues/{id}`** — JSON issue detail (supports ETag / If-None-Match). The bare `/api/issues` path reaches the same handler but has no issue to resolve and returns 404.
- Anything else — 404 Not Found

Board CLI JSON and `/api/board` share a response shape. Review requests may include `"issue_display_id":"ISSUE-42"` and `"issue_title":"Example"` when known, including for issues outside the planning graph. `planning_graph.truncation_reason` is optional and, when known, is `"node_limit"` or `"entry_point_limit"`. Unknown values are omitted. `/api/search` results may include `"issue_display_id":"ISSUE-42"` alongside the existing `issue_id`; results without an owner, including stale indexed references to a missing issue, omit both. CLI, MCP, and served HTML search retain the indexed `issue_id` for stale references. The issue-detail API preserves its existing capitalized domain keys (such as `Issue`, `Graph`, and `Gates`) and adds a top-level `"effective_status":"ready"`, computed by the server. Internal lookup maps and live status bookkeeping are not serialized.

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
- **Browser client behavior & fallback**: SSE watermarks are change-detection hints only and are never treated as data payloads or HTTP `ETag` validators. The legacy HTML client and the preview Vue JSON client use separate refresh contracts:
  - **Legacy HTML client (`BoardLiveClient`)**: Subscribes via `EventSource` to `/api/events`, pauses timer-based polling while SSE is healthy, and triggers an immediate conditional `GET /` refresh on `board_changed`. The first successful SSE connection also triggers exactly one conditional catch-up refresh, whether success is observed at `open` or `ready`; the initial HTML snapshot is not assumed to include every change up to the first ready watermark. If `EventSource` is unavailable, encounters `error`, or receives `board_error`, it marks status stale and falls back gracefully to periodic `intervalMs` polling with exponential backoff until SSE reconnects or polling recovers (`open`/`ready`). Reconnect `open` triggers catch-up and its initial `ready` watermark does not duplicate that refresh. Initial `ready`/`open` ordering is coalesced so only one catch-up refresh starts. Refreshes run one at a time; further change notifications queue one follow-up refresh. Failed conditional HTML fetches retain pending/stale state and retry with backoff even while SSE is connected. The client commits the new ETag only after HTML reconciliation succeeds.
  - **Preview Vue JSON client (`useLiveResource`)**: Seeds initial validated data and strong `ETag` from the inline bootstrap payload and starts in `connecting`. Board overview (`/`) and hash graph (`/#graph`) share one `/api/board` controller; each issue-detail route creates its own `/api/issues/{encoded id}` controller; search (`/search`, `/api/search`) has no live controller. While visible, the controller opens one `/api/events` stream and coalesces the first `open` or `ready` per connection generation (including recovery after `error` or `board_error`) into one catch-up conditional GET while suppressing the paired signal. It refreshes on `board_changed` and on a changed `ready` watermark after handshake. Requests use `cache: "no-store"` and `If-None-Match` with only the resource's own strong `ETag`. At most one GET is active with one queued dirty bit; changes arriving while a request is in flight coalesce into one follow-up after success, while failures retain dirty demand for delayed retry. A `304` response is accepted only with a prior strong `ETag` and matching returned validators when present; a `200` response requires a quoted strong `ETag`, a matching `X-Board-ETag` when present, valid JSON, and decoder success including expected issue identity. Data and `ETag` commit atomically and `lastSuccess` updates on success only; the client never refreshes via `DOMParser`. A `404` on a vanished issue transitions to `unavailable` (with a back link to `/`) with no retry loop. On failure, the last good view is preserved and marked `stale`, retrying with `1s` base backoff doubled up to `30s` with a `0.75–1.25` jitter factor and final delay capped at `30s`, including failed reads while SSE is healthy. The controller allows native reconnect and reopens a `CLOSED` stream on retry; when `EventSource` is unavailable or fails to construct, it syncs immediately and polls every `15s` on success. Status shows `live` only after a successful sync with a healthy stream, otherwise `polling` after successful recovery, and retry delays reset on success. On `hidden`/`pagehide` it closes the stream, aborts any active GET, clears timers, and invalidates the generation; on `visible`/`pageshow` it restarts once. Disposal removes listeners and ignores late responses.

### ETag and If-None-Match semantics

ETags on `/`, `/api/board`, and `/api/issues/{id}` are semantic, derived from the response content itself, not from timestamps or version counters. An unchanged board therefore yields byte-identical ETags and content.

`GET` and `HEAD /` emit both `ETag` and `X-Board-ETag` equal to the `/api/board` semantic validator derived from the exact `BoardResult` snapshot used to render that HTML (keeping `Cache-Control: no-store`). When `If-None-Match` matches on `/`, the server returns `304 Not Modified` with no body and both validator headers before rendering HTML/SVG. The served HTML embeds the same validator in `<main data-board-etag="...">` so `BoardLiveClient` seeds its initial validator without an extra `/api/board` roundtrip and refreshes via a single conditional `GET /` request (`If-None-Match`). If `ETag` and `X-Board-ETag` disagree, if the embedded `data-board-etag` disagrees with the response header validator, if a `200` response lacks a valid validator or usable `main[data-board-main]`, or if a `304` response arrives without a client validator or with a mismatched validator, the client leaves the prior DOM and validator unchanged, marks the live refresh stale, and retries with bounded exponential backoff even while SSE is healthy.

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

## 8. Process lifetime and stdout contract

The served board is an independent process started by `rhizome-mcp board --serve` and is unrelated to any MCP session context. It holds no session state and terminates cleanly on interrupt (SIGINT/SIGTERM).

On successful listen, exactly one line is written to stdout:

```
http://HOST:PORT/
```

(with trailing slash). The VS Code extension parses this line to extract the server endpoint. Treat it as a stable contract: the format must not change.

## 9. Scope exclusions

The status board explicitly does not include:

- Write operations from the browser or any remote client. The board is read-only.
- Authentication or user accounts. It is local-only and has no credential or permission model.
- Remote or multi-user hosting. It is not designed for deployment on the internet or behind a reverse proxy.
- Cross-origin requests. CORS is not implemented; only same-origin requests (or requests with no Origin header) are accepted.
