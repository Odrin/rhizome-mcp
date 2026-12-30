---
title: "Five Months of Building a Go and SQLite Task Tracker for AI Agents. Here's What Broke"
published: false
description: "Engineering lessons from Rhizome MCP 1.0 to 1.10, including an expired lease that a retry could bring back to life."
cover_image: "https://odrin.github.io/rhizome-mcp/assets/articles/rhizome-1-0-to-1-10/cover.png"
tags: go, sqlite, mcp, testing
---

A coding agent claims a task for 60 seconds.

SQLite commits the transaction. The response gets lost.

At 61 seconds, the agent retries with the same idempotency key.

**Can a retry bring an expired lease back to life?**

In Rhizome MCP 1.5.1, it could. Unless the cleanup job had run in that one-second window, this query still returned `active`.

```sql
SELECT status
FROM work_attempts
WHERE id = ?;
```

I'd checked the stored status without ever looking at the deadline, `lease_expires_at`.

I built **Rhizome MCP** to coordinate coding agents working in the same repository. It's an open-source Go binary that speaks the Model Context Protocol (MCP) and uses one SQLite database per project.

I use it to track its own development.

## What went wrong along the way?

Between 1.0 and 1.10, these five problems changed how I test Rhizome.

- [A retry could resurrect an expired lease.](#the-61st-second)
- [A timestamp format made SQLite sort time backwards.](#half-a-second-that-sorts-backwards)
- [A migration passed on an empty database and failed on one with history.](#the-migration-that-only-worked-on-empty-event-tables)
- [I removed an essential MCP tool while the review tests stayed green.](#the-review-workflow-with-no-first-step)
- [The MCP catalog took up about 129 KiB before the first tool call.](#measuring-the-mcp-catalog-before-the-first-tool-call)

## One task, two processes, one winner

In 1.0, I gave the **issue** and the **attempt** different lifetimes. The issue holds the task description and status. Each attempt gives one agent a renewable lease on the work.

A task can stay `ready` in SQLite while clients see `in_progress`. Rhizome derives that status from the live lease. Once it expires, another agent can resume from the last checkpoint if the task is still eligible.

![Terminal showing agent B's first claim rejected, then a successful claim after expiry and the checkpoint saved by agent A](https://odrin.github.io/rhizome-mcp/assets/articles/rhizome-1-0-to-1-10/agent-handoff.png)

*In the [recorded demo](https://odrin.github.io/rhizome-mcp/assets/demo/lease-expiry.gif), agent A's checkpoint tells agent B where to pick up. The rate limiter is in place. Configuration and tests are next.*

Two agents can see the same task in the queue. If they connect to separate Go processes, a mutex in either process can't protect both. So I let SQLite enforce **one active attempt per issue**.

```sql
CREATE UNIQUE INDEX idx_one_active_attempt_per_issue
ON work_attempts(issue_id)
WHERE status = 'active';
```

For each new claim, the server opens a [single write transaction](https://github.com/Odrin/rhizome-mcp/blob/v1.10.0/internal/adapters/sqlite/attempt_claim.go#L31-L90) with `BEGIN IMMEDIATE`. It marks overdue attempts for that issue as expired, checks blockers and eligibility, then inserts the new attempt. The partial unique index guards against a second active row.

By 1.3, the rules for who could claim an issue had crept into the SQLite adapter. I moved them into `domain.EvaluateClaim(issue, blockerCount, active)` so I could test them without a database. The adapter still calls that function inside the transaction, where no other writer can change the inputs before the insert.

The [race test](https://github.com/Odrin/rhizome-mcp/blob/v1.10.0/integration/claim_race_test.go) runs five rounds. Two processes, one serving HTTP and one using stdio, try to claim a fresh issue in the same database each round.

I care about the loser's response, too. `ACTIVE_ATTEMPT_EXISTS` tells the client it can move on. A generic `database is locked` leaves it guessing.

There's a catch. **An expired attempt still occupies the index** until a write changes its status.

## The 61st second

That lost response contained a lease token. Rhizome stores only the hash, so it can't send the token again.

For a live attempt, retrying with the same key and input rotates the token and extends the lease. The attempt ID stays the same, and the old token stops working.

With the [one-column query in 1.5.1](https://github.com/Odrin/rhizome-mcp/blob/v1.5.1/internal/adapters/sqlite/attempts.go#L265-L300), that logic also ran after expiry if the row still said `active`.

![In 1.5.1, an expired lease with status active could be revived by a retry. If cleanup had already marked it expired, the retry failed.](https://odrin.github.io/rhizome-mcp/assets/articles/rhizome-1-0-to-1-10/lease-retry.png)

The unique index couldn't catch this because the retry updated the original attempt.

In 1.5.2, I added a check inside the same transaction. A lease is valid only if `expiry.After(now)` is true, so a retry at the exact deadline fails.

Rhizome has to **commit the expiry and reject the retry**. Returning an error from the write callback would undo the change I'd just made.

The [current implementation](https://github.com/Odrin/rhizome-mcp/blob/v1.10.0/internal/adapters/sqlite/attempt_claim.go#L158-L245) uses a flag to defer the error until after commit. Here's a simplified version.

```go
var rejected bool
err := db.Write(ctx, func(ctx context.Context, tx Executor) error {
    rejected = false // SQLite lock contention can rerun this callback.
    // Load the matching attempt and check its status here.
    if !expiry.After(now) {
        rejected = true
        return recordExpiry(ctx, tx, attemptID, now)
    }
    return rotateLease(ctx, tx, attemptID, now)
})
if err != nil {
    return err
}
if rejected {
    return ErrAttemptNotActive
}
return nil
```

A test that checked only the rejection would miss that rollback. That's why the [regression test](https://github.com/Odrin/rhizome-mcp/blob/v1.10.0/internal/adapters/sqlite/attempts_test.go#L195-L237) advances a fake clock by 61 seconds, checks the error, then reads the database. The attempt must be marked expired, with exactly one expiry event and no change to the deadline or token hash.

## Half a second that sorts backwards

An earlier bug made Go and SQLite disagree about when a lease expired. You can reproduce it with a single query.

```sql
SELECT '2026-07-23T12:00:00Z'
    <= '2026-07-23T12:00:00.5Z' AS expired;
-- 0
```

SQLite returns `0`, even though the deadline on the left comes half a second earlier.

Back in 1.0, I stored UTC timestamps as `TEXT` using Go's `time.RFC3339Nano`. It trims trailing zeros and drops the decimal point on whole seconds.

With SQLite's default binary collation, the first differing byte decides the order. The dot in `.5Z` sorts before the `Z` on the left.

In 1.3, I switched to a fixed-width UTC format with exactly nine fractional digits.

```go
const storageTimestampLayout = "2006-01-02T15:04:05.000000000Z"

func FormatStorageTime(t time.Time) string {
    return t.UTC().Format(storageTimestampLayout)
}
```

```sql
SELECT '2026-07-23T12:00:00.000000000Z'
    <= '2026-07-23T12:00:00.500000000Z' AS expired;
-- 1
```

### The migration that only worked on empty event tables

That fixed new writes. Before shipping 1.3, I tried upgrading a database with history.

Migration 007 had to rewrite timestamps in the append-only event tables. With no rows to update, the triggers never fired. As soon as there was an event to protect, they did exactly what I'd asked them to do. They aborted the migration.

The [corrected migration](https://github.com/Odrin/rhizome-mcp/blob/v1.10.0/internal/migrations/sql/007_fixed_width_timestamps.sql) drops each update guard for the duration of the rewrite, then restores it.

My favorite part of the [migration test](https://github.com/Odrin/rhizome-mcp/blob/v1.10.0/internal/migrations/migrations_test.go#L1183-L1246) is the last assertion. After upgrading a populated database from schema 006 and checking the timestamps, the test tries to tamper with an event. That write has to fail.

## The review workflow with no first step

Moving an issue to `review` and opening a review request are separate operations. The request pins the issue version and event position for the reviewer.

In 1.3, I retired two tools in favor of `replace_review_request`. It closes an open request and creates its successor in one transaction. Naturally, that requires a `predecessor_request_id`.

What do you pass for the first review?

My tests never had to answer that question. Their fixtures created the first request directly through the SQLite repository, a shortcut no MCP client could take.

I restored `create_review_request` in 1.4 and added an [integration test that uses only public tools](https://github.com/Odrin/rhizome-mcp/blob/v1.10.0/integration/review_test.go#L551-L729). It starts with the handoff from the implementation agent.

1. Finish the attempt with `target_issue_status: "review"`. Save the returned issue version and event ID.
2. List review requests and verify that the list is empty.
3. Call `create_review_request` with the version and event ID from step one.

The test then discovers, claims, and resolves the review. Remove `create_review_request` again and it fails at step three.

## Measuring the MCP catalog before the first tool call

While working on 1.3, I measured roughly 129 KiB of tool definitions in `tools/list`. Clients that put the whole catalog in the model's context paid that cost before the agent even asked for a task.

I left the input schemas alone and trimmed the output schemas clients see during discovery. For instance, `required` repeats field names already listed in `properties`. Dropping that list saves space, though clients can no longer tell which fields are optional. The conformance tests still check real responses against the full schemas.

The catalog shrank to about 96 KiB. In 1.10, all 44 tools fit in 102,966 bytes, about 11.4 KiB under budget.

![MCP catalog size fell from about 129 KiB to 96 KiB after compaction and reached 100.6 KiB in 1.10. The dashed line marks the 112 KiB limit.](https://odrin.github.io/rhizome-mcp/assets/articles/rhizome-1-0-to-1-10/catalog-size.png)

Run the [budget test](https://github.com/Odrin/rhizome-mcp/blob/v1.10.0/internal/adapters/mcp/catalog_budget_test.go) from the repository root.

```bash
go test ./internal/adapters/mcp -count=1 -v \
  -run '^TestToolCatalogStaysWithinByteBudget$'
```

Token counts vary by client and model, so I use bytes for a repeatable CI check. The test caps the serialized JSON at 112 KiB for the catalog and 16 KiB per tool.

Sometimes a larger response saves a call. Adding `version` to `list_issues` let agents pass `expected_version` on updates without calling `get_issue` first.

## When the clock invalidates your cache

Suppose you're watching the task list when an agent crashes. Its lease expires without anyone writing to SQLite. How does the browser find out?

Since 1.7, Rhizome has used Server-Sent Events (SSE) to notify the browser of changes. The [1.10 change detector](https://github.com/Odrin/rhizome-mcp/blob/v1.10.0/internal/adapters/sqlite/board_snapshot.go#L35-L78) watches for database writes and counts live leases with this query. The `?` stands for the current time.

```sql
SELECT COUNT(*),
       COALESCE(MAX(id), ''),
       COALESCE(MIN(lease_expires_at), '')
FROM work_attempts
WHERE status = 'active' AND lease_expires_at > ?;
```

Once the deadline passes, the count drops even if the row still says `active`. The server sends an SSE notification and the browser makes a conditional GET with its last ETag. If nothing visible has changed, the server can return `304`.

The [regression test](https://github.com/Odrin/rhizome-mcp/blob/v1.10.0/internal/adapters/sqlite/board_snapshot_test.go#L1046-L1105) compares two readings, one second before expiry and one second after. No cleanup job runs in between.

That's the test I'd take to any system with expiring data. **Freeze the database, move the clock, and ask which answers should change.**

## The new board in Rhizome MCP 1.10

In this example from the [new board](https://odrin.github.io/rhizome-mcp/board/), two tasks are marked **Ready**, but only one appears under **Work**. Follow the dashed red arrow. Webhook retries depend on the payment adapter, while an agent can start on the API docs right away.

[![Rhizome MCP 1.10 shows two ready tasks. ISSUE-3 depends on ISSUE-2, leaving ISSUE-5 as the only available implementation task.](https://odrin.github.io/rhizome-mcp/assets/demo/board-ui.png)](https://odrin.github.io/rhizome-mcp/assets/demo/board-ui.png)

You can inspect blockers and copy a prompt for the next agent without claiming the task. The board is read-only.

[Try Rhizome MCP on GitHub](https://github.com/Odrin/rhizome-mcp). To open the board bundled with the Go binary, run `rhizome-mcp board --serve` in an initialized project and follow the URL it prints.
