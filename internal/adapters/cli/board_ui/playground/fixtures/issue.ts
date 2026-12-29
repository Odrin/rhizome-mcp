import type {
  NormalizedActivityItem,
  NormalizedGates,
  NormalizedReservation,
} from "../../src/api/issue";

export const gateFixtures: Record<string, NormalizedGates> = {
  none: {
    enforcementPoint: "claim_work",
    snapshotFingerprint: null,
    requirementCount: 0,
    satisfiedCount: 0,
    state: "none",
    unmet: [],
  },
  complete: {
    enforcementPoint: "complete_work_to_done",
    snapshotFingerprint: "sha256:abc123",
    requirementCount: 2,
    satisfiedCount: 2,
    state: "complete",
    unmet: [],
  },
  partial: {
    enforcementPoint: "complete_work_to_done",
    snapshotFingerprint: "sha256:def456",
    requirementCount: 3,
    satisfiedCount: 1,
    state: "unmet",
    unmet: [
      {
        policyId: "pol-1",
        requirementKey: "unit_tests",
        reason: "No passing unit test evidence submitted.",
        nextAction: "Submit passing unit_tests gate evidence.",
      },
      {
        policyId: "pol-1",
        requirementKey: "security_review",
        reason: "Review approval still open.",
        nextAction: "Complete the security review request.",
      },
    ],
  },
  "missing-action": {
    enforcementPoint: "complete_work_to_done",
    snapshotFingerprint: null,
    requirementCount: 2,
    satisfiedCount: 1,
    state: "unmet",
    unmet: [
      {
        policyId: "pol-2",
        requirementKey: "migration_plan",
        reason: "Evidence missing for migration plan.",
        nextAction: null,
      },
    ],
  },
};

export const markdownFixtures: Record<string, string> = {
  rich: [
    "# Section overview",
    "#### Nested heading",
    "",
    "Review **critical** details and *edge cases* for ISSUE-42.",
    "Inline literal `ISSUE-99` must stay code, not a link.",
    "",
    "- Unordered item one",
    "- Unordered item two with ISSUE-7",
    "",
    "1. Ordered step one",
    "2. Ordered step two",
    "",
    "> Quoted note mentioning ISSUE-12.",
    "",
    "```go",
    'func check() string { return "ISSUE-88" }',
    "```",
  ].join("\n"),
  hostile: [
    "Safe reference: ISSUE-42",
    "",
    "<script>window.__mdXss = 1</script>",
    "<img src=x onerror=\"window.__mdXss = 2\">",
    "[click me](javascript:alert(1))",
    "javascript:alert(1)",
    "&lt;b&gt;escaped html&lt;/b&gt;",
    "Inline `<script>window.__mdXss = 3</script>`",
  ].join("\n"),
  "code-only": [
    "```",
    'const sample = "ISSUE-7";',
    "console.log(sample);",
    "```",
  ].join("\n"),
};

export const activityFixtures: Record<
  string,
  { items: NormalizedActivityItem[]; hasMore: boolean }
> = {
  empty: { items: [], hasMore: false },
  mixed: {
    hasMore: false,
    items: [
      {
        key: "comment::1",
        entityType: "comment",
        entityId: "01CMT1",
        summary: "Confirmed **webhook** retry timeout with ISSUE-42.",
        occurredAt: "2026-12-24 10:15:00 UTC",
      },
      {
        key: "decision::2",
        entityType: "decision",
        entityId: "01DEC2",
        summary: "Adopt exponential backoff",
        occurredAt: "2026-12-24 10:10:00 UTC",
        meta: ["Active"],
      },
      {
        key: "attempt_note::3",
        entityType: "attempt_note",
        entityId: "01NOTE3",
        summary: "Checkpoint: `decoder` tests green for ISSUE-42.",
        occurredAt: "2026-12-24 10:05:00 UTC",
      },
      {
        key: "review::4",
        entityType: "review",
        entityId: "01REV4",
        summary: "Open",
        occurredAt: "2026-12-24 10:00:00 UTC",
        meta: ["v2", "#14"],
      },
    ],
  },
  more: {
    hasMore: true,
    items: [
      {
        key: "event::1",
        entityType: "event",
        entityId: "101",
        summary: "issue.updated",
        occurredAt: "2026-12-24 09:50:00 UTC",
      },
    ],
  },
};

export const reservationFixtures: Record<
  string,
  { reservations: NormalizedReservation[]; hasMore: boolean }
> = {
  active: {
    hasMore: false,
    reservations: [
      {
        id: "01RES1",
        issueId: "01ISS2",
        attemptId: "01ATT1",
        kind: "directory",
        displayValue: "internal/payments",
        status: "active",
        createdAt: "2026-12-24 09:00:00 UTC",
        releasedAt: null,
        releaseReason: null,
      },
    ],
  },
  released: {
    hasMore: false,
    reservations: [
      {
        id: "01RES2",
        issueId: "01ISS2",
        attemptId: "01ATT0",
        kind: "file",
        displayValue: "internal/payments/retry.go",
        status: "released",
        createdAt: "2026-12-24 08:00:00 UTC",
        releasedAt: "2026-12-24 08:30:00 UTC",
        releaseReason: "attempt_completed",
      },
    ],
  },
  long: {
    hasMore: false,
    reservations: [
      {
        id: "01RES3",
        issueId: "01ISS2",
        attemptId: "01ATT1",
        kind: "file",
        displayValue: `internal/adapters/cli/board_ui/${"very-long-segment-name/".repeat(5)}component.vue`,
        status: "active",
        createdAt: "2026-12-24 09:10:00 UTC",
        releasedAt: null,
        releaseReason: null,
      },
    ],
  },
  more: {
    hasMore: true,
    reservations: [
      {
        id: "01RES4",
        issueId: "01ISS2",
        attemptId: "01ATT1",
        kind: "logical",
        displayValue: "db:payments",
        status: "active",
        createdAt: "2026-12-24 09:20:00 UTC",
        releasedAt: null,
        releaseReason: null,
      },
    ],
  },
};
