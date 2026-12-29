# Implementation requirements

## 1. Architecture

Required dependency direction:

```text
MCP adapter      CLI adapter      future HTTP/UI
      \              |              /
             application services
                     |
                   domain
                     |
              repository ports
                     |
               SQLite adapters
```

MCP handlers must not contain domain logic.

Suggested package structure:

```text
main.go
skills_embed.go

internal/
  command/
  connect/

  domain/
    project.go
    issue.go
    relation.go
    label.go
    comment.go
    decision.go
    attempt.go
    artifact.go
    event.go
    errors.go

  application/
    bundle.go
    project_service.go
    issue_service.go
    relation_service.go
    graph_service.go
    planning_service.go
    attempt_service.go
    context_service.go
    search_service.go
    change_service.go

  projectrouting/
    routing.go

  compose/
    router.go
    compose.go

  adapters/
    mcp/
    cli/
    sqlite/

  config/
  migrations/
  clock/
  logging/
```

## 2. Domain services

At minimum, services should separate:

- issue mutations and queries;
- relation validation and cycle detection;
- graph traversal;
- plan validation and batch application;
- attempt lifecycle;
- context assembly;
- search;
- change feed;
- project lifecycle.

## 3. Determinism

Never rely on SQLite's implicit row order.

All lists, graph nodes, graph edges and validation errors must have explicit ordering.

Examples:

Issues:

```text
priority DESC
is_claimable DESC
sequence_no ASC
```

Graph nodes:

```text
depth ASC
sequence_no ASC
```

Validation errors:

```text
entity index
field path
error code
```

Stable ordering reduces context churn and improves reproducibility.

## 4. Graph traversal

Use breadth-first traversal for bounded graph queries.

Rules:

- enforce depth before expanding;
- enforce node limit;
- track visited nodes;
- permit cycles for `related_to`;
- prevent cycles in stored `blocks`;
- normalize edge direction;
- include epic hierarchy as derived `contains` edges;
- report truncation explicitly.

The planning graph is a specialized projection over the same graph service, not a separate implementation.

## 5. Cycle detection

Adding `A blocks B` must reject the relation if a path already exists from `B` to `A`.

Cycle validation must occur inside the same transaction as relation insertion.

Batch plans must validate cycles using:

- existing database relations;
- all relations proposed in the batch.

## 6. Idempotency

Mutation handlers that support idempotency must:

1. Normalize the request.
2. Compute a stable request hash.
3. Look up `(operation, idempotency_key)`.
4. Return saved response for the same hash.
5. Return `IDEMPOTENCY_CONFLICT` for a different hash.
6. Execute mutation and store response atomically.

Batch application requires an idempotency key.

## 7. Optimistic concurrency

Issue patch operations use:

```text
issue_id
expected_version
changes
```

The update must be implemented as a conditional write:

```sql
UPDATE issues
SET ..., version = version + 1
WHERE id = ? AND version = ?;
```

Zero affected rows require distinguishing:

- missing issue;
- archived issue;
- version conflict.

## 8. Claiming and leases

`claim_issue` must be atomic.

Within one short transaction:

1. Resolve and lock the issue for mutation.
2. Expire stale attempts if needed.
3. Validate type and stored status.
4. Validate blockers.
5. Validate no active attempt.
6. Create attempt.
7. Store token hash.
8. Append event.
9. Commit.
10. Return raw token once.

Lease tokens must be generated using a cryptographically secure random source.

Token comparison should avoid trivial timing leakage where practical.

## 9. Completion consistency

When finishing an attempt:

1. Verify token and active status.
2. Verify lease has not expired.
3. Load current issue version.
4. Determine changes since `context_event_id_at_start`.
5. Classify changes as warnings or acknowledgment-required.
6. Validate blockers and archive/cancel state.
7. Validate requested target transition.
8. Save result, verification and artifacts.
9. Finish attempt.
10. Update issue status.
11. Append events.
12. Commit atomically.

A failed completion request must not destroy the active attempt or result data supplied by the caller.

The agent can save a checkpoint and retry after refreshing context.

## 10. Work context assembly

Default context must remain small.

Include by default:

- issue identity;
- title and description;
- acceptance criteria;
- priority and effective status;
- unresolved blockers;
- summaries of active decisions;
- last previous result summary;
- previous next steps;
- latest checkpoint;
- repeated-failure warnings.

Do not include by default:

- all comments;
- all decisions;
- full decision content;
- all notes;
- complete attempt history;
- complete event history;
- full graph.

Support explicit `include` sections and section-specific limits.

## 11. MCP schema quality

Tool descriptions must be short and clearly distinguish tools.

Descriptions should state:

- when to use the tool;
- when a nearby tool is more appropriate.

JSON Schema must contain:

- enums;
- required fields;
- maximum lengths;
- array limits;
- `additionalProperties: false` where practical.

Keep tool registration order stable.

Do not generate schemas dynamically from project state.

## 12. Token and response limits

Baseline input limits:

```text
title: 300 characters
description: 100,000 characters
acceptance criteria: 50,000 characters
comment: 50,000 characters
decision title: 300 characters
decision summary: 2,000 characters
decision content: 100,000 characters
attempt note/checkpoint: 50,000 characters
label name: 64 characters
labels per issue: 50
relations in one operation: 100
batch issues: 50
graph depth: 5
graph nodes: 500
search results: 100
search snippet: 1,000 characters
```

Also enforce:

- valid UTF-8;
- no NUL characters;
- maximum request body size;
- bounded JSON nesting;
- safe artifact URI length.

## 13. Error handling

Define stable domain error types.

Do not expose:

- raw SQL;
- SQLite error text;
- stack traces;
- internal filesystem paths unless relevant and safe.

Every error response includes:

```text
code
message
details
retryable
```

Retryable examples:

- transient storage contention after internal retry exhaustion;
- version conflict;
- issue changed during attempt.

Non-retryable examples:

- invalid transition;
- cycle;
- invalid parent;
- limit exceeded.

## 14. CLI

The first CLI is not a full task management UI.

Minimum useful commands:

```text
rhizome-mcp init
rhizome-mcp serve
rhizome-mcp project info
rhizome-mcp issue list
rhizome-mcp issue show ISSUE-42
rhizome-mcp search <query>
rhizome-mcp graph ISSUE-42
rhizome-mcp doctor
rhizome-mcp backup
```

Useful output formats:

```text
table
json
mermaid
```

### Exit codes

The CLI distinguishes failure modes by exit code so CI and scripts can respond
to each appropriately:

- `0` — success.
- `1` — runtime or domain failure: the command was well-formed but could not be
  completed (a write failed, an integrity check found a problem, a domain
  constraint was violated).
- `2` — usage error: the invocation itself was wrong (unknown command, missing
  argument, unsupported flag value).
- `3` — `doctor` ran successfully and reported failed checks. Distinct from `1`
  so CI can tell "the data is unhealthy" from "the health check could not run".

The mapping lives in `cli.ExitCodeFor` and is the single place that decides it.
Normal SIGINT or SIGTERM shutdown exits successfully; a separate cleanup
failure remains an error. Option values may begin with `-`, and `--` ends
option processing.

`connect` resolves a trusted parent directory without following symlinks or
reparse points, except for root-owned macOS system aliases, and pins that
directory for the entire update. The parent must not grant untrusted users
write authority. Only supported local filesystems with verifiable security
semantics are accepted; use `--print` otherwise. Config destinations must
be regular files without symlinks or additional hard links.

Staging is private from creation through publication. Existing ownership,
permissions and access-control lists are preserved, and new files are
private. Observed source identity, content and security changes abort the
update. Publication is atomic and refuses to replace a newly appearing
destination. Replacing an already existing file is not an expected-inode
compare-and-swap: concurrent writers must coordinate. If the parent is
renamed during the transaction, publication remains in the pinned
directory.

On Windows, new configs must be owned by the current user and have a
protected DACL granting full access only to that user. Updates to existing
files require an enabled security privilege
to inspect audit ACLs; encrypted files, files with audit entries, and
encrypted staging for an unencrypted source are rejected. Files with named
data streams are rejected. Existing files must be owned by the current user
and have a protected DACL whose supported allow entries grant access only to
that user or owner rights; unprotected, shared and unsupported ACLs are
rejected to keep crash remnants private. This excludes many ordinary Windows
ACLs; use `--print` when an update is rejected. Privileged principals that
can bypass access checks are outside this privacy boundary. Windows ancestor
directories must also have trusted owners and must not grant untrusted
security or deletion rights.
Windows CI must provide `SeSecurityPrivilege` to the privileged test process
so both successful updates and fail-closed behavior are exercised.
On macOS, updates are rejected when extended
attributes cannot be preserved. Windows directory durability is not
guaranteed by a directory flush, and readers may briefly receive a sharing
violation while publication closes. Config writes on other platforms are
unsupported. A post-publication close or sync failure reports that
publication occurred; failed pre-publication work leaves the original
unchanged. A crash can leave private staging artifacts.
Project import reads at most the logical-document limit plus one detection
byte from files or stdin.

### Error output

Errors are written to stderr as plain text (`error: MESSAGE`) for every command
and every value of `--format`. `--format` selects the shape of *successful*
output only; there is deliberately no JSON error envelope on stdout, so a
consumer parsing stdout as JSON never has to distinguish a result from an error.
Scripts should branch on the exit code and read stderr for the message.

### JSON output

The CLI JSON projection differs from the MCP tool output in one intentional way:
issue labels are emitted as an array of label names (`["alpha", "beta"]`) rather
than as objects carrying id and name, because the CLI is inspection tooling and
the ids are not actionable there. Field names otherwise match the MCP contract,
including `parent_issue_id`.

## 15. Testing requirements

### Unit tests

- status transitions;
- claimability;
- parent constraints;
- relation canonicalization;
- cycle detection;
- repeated failure calculation;
- change classification;
- token hashing;
- plan normalization;
- cursor encoding and decoding.

### SQLite integration tests

- migrations from empty database;
- migrations from a populated database: every data-rewriting migration is
  tested against a seed that fills each table it touches, including
  append-only tables guarded by triggers (`issue_events`, `review_events`);
- foreign key enforcement;
- active attempt unique index;
- idempotency atomicity;
- optimistic update conflict;
- relation cycle race;
- FTS update and rebuild;
- WAL mode and concurrent readers;
- backup correctness.

### Concurrency tests

Concurrency tests run under the race detector in CI.

- two agents claim the same issue;
- claim races with blocker creation;
- completion races with issue update;
- lease expiry races with renewal;
- duplicate idempotent requests;
- batch application races with ordinary creation.

### Clock-driven tests

- attempt expiry;
- stale session detection;
- repeated failures;
- cleanup loop;
- lease renewal boundaries.

### Fuzz testing

CI runs three fuzz targets with a fixed `-fuzztime`:

- `FuzzCodecDecode` in internal/pagination tests the cursor codec's robustness to malformed and adversarial input;
- `FuzzCanonicalizer` in internal/normalization tests the JSON canonicalizer's resilience to deeply nested structures and boundary-condition payloads;
- `FuzzParseLogicalProjectImportPlan` in internal/domain tests the logical project parser for panics and unbounded behavior on malformed documents.

### Integration catalog walk

The integration suite walks the advertised tool catalog over both stdio and HTTP transports, calling every tool with minimal schema-conformant input and verifying each result is a well-formed call outcome (success or structured domain error, never a protocol-level error).

### MCP contract tests

- tool list stability;
- valid input schema;
- valid output schema;
- compact default responses;
- truncation metadata;
- domain error serialization.

## 16. Versioning

Minimum version set:

```text
application version: SemVer
database schema version: migration integer
project config version: integer
MCP protocol version: negotiated by MCP
```

Do not introduce custom per-tool version numbers in the first version.

Breaking tool-contract changes require a major application version.

## 17. Definition of first-version completeness

The first version is complete when:

- a repository can be initialized;
- an MCP client can start the server through stdio;
- issues can be created, updated, listed and archived;
- epics and parent membership work;
- labels and relations work;
- blocker cycles are rejected;
- graphs and planning graphs are bounded;
- an issue can be claimed atomically;
- lease renewal and expiry work;
- a second agent can continue after expiry;
- checkpoints and decisions survive interruption;
- completion detects issue changes;
- batch plans validate and apply atomically;
- search returns ranked snippets;
- changes can be fetched after an event ID;
- backup and doctor commands work;
- all critical concurrency invariants are tested.
