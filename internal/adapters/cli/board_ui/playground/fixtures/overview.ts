import type { BoardDTO } from "../../src/api/decoders";
import type { StatusCountItem } from "../../src/components/StatusCounts.vue";
import type { IncomingBlocker } from "../../src/components/BlockerRow.vue";

type AttemptItem = BoardDTO["active_attempts"][number];
type GateItem = BoardDTO["attempt_gates"][number];
type ReservationItem = BoardDTO["active_reservations"][number];
type ReviewItem = BoardDTO["review_requests"][number];

export const statusCountsFixtures: Record<
  string,
  { counts: StatusCountItem[]; valid: boolean }
> = {
  all: {
    valid: true,
    counts: [
      { effective_status: "open", count: 3 },
      { effective_status: "ready", count: 5 },
      { effective_status: "in_progress", count: 2 },
      { effective_status: "blocked", count: 1 },
      { effective_status: "review", count: 2 },
      { effective_status: "done", count: 12 },
      { effective_status: "cancelled", count: 1 },
    ],
  },
  zero: {
    valid: true,
    counts: [{ effective_status: "ready", count: 2 }],
  },
  unknown: {
    valid: true,
    counts: [
      { effective_status: "ready", count: 1 },
      { effective_status: "paused_external", count: 4 },
    ],
  },
};

export interface AttemptFixtureData {
  attempt: AttemptItem;
  gate: GateItem | null;
  reservations: ReservationItem[];
}

export const attemptFixtures: Record<string, AttemptFixtureData> = {
  active: {
    attempt: {
      attempt_id: "01ATT00000000000000000001",
      issue_id: "01ISS00000000000000000002",
      issue_display_id: "ISSUE-2",
      issue_title: "Add payment provider abstraction",
      kind: "work",
      session_id: "01SES00000000000000000001",
      session_label: "agent-alpha",
      started_at: "2026-12-24T09:00:00Z",
      lease_expires_at: "2026-12-24T09:30:00Z",
      checkpoint_count: 3,
      last_checkpoint_at: "2026-12-24T09:13:00Z",
    },
    gate: {
      attempt_id: "01ATT00000000000000000001",
      issue_id: "01ISS00000000000000000002",
      issue_display_id: "ISSUE-2",
      enforcement_point: "complete_work_to_done",
      requirement_count: 2,
      satisfied_count: 1,
      unmet: [
        {
          policy_id: "pol-1",
          requirement_key: "unit_tests",
          reason: "Missing unit test evidence.",
        },
      ],
    },
    reservations: [
      {
        id: "01RES1",
        issue_id: "01ISS00000000000000000002",
        attempt_id: "01ATT00000000000000000001",
        issue_display_id: "ISSUE-2",
        kind: "directory",
        display_value: "internal/payments",
      },
    ],
  },
  unnamed: {
    attempt: {
      attempt_id: "01ATT00000000000000000002",
      issue_id: "01ISS00000000000000000006",
      issue_display_id: "ISSUE-6",
      issue_title: "Fix rounding error in refunds",
      kind: "work",
      session_id: null,
      session_label: null,
      started_at: "2026-12-24T09:05:00Z",
      lease_expires_at: "2026-12-24T09:35:00Z",
    },
    gate: {
      attempt_id: "01ATT00000000000000000002",
      issue_id: "01ISS00000000000000000006",
      issue_display_id: "ISSUE-6",
      enforcement_point: "complete_work_to_done",
      requirement_count: 0,
      satisfied_count: 0,
      unmet: [],
    },
    reservations: [],
  },
  "missing-gates": {
    attempt: {
      attempt_id: "01ATT00000000000000000003",
      issue_id: "01ISS00000000000000000007",
      issue_display_id: "ISSUE-7",
      issue_title: "Audit invoice exports",
      kind: "review",
      session_id: null,
      session_label: "reviewer-1",
      started_at: "2026-12-24T09:10:00Z",
      lease_expires_at: "2026-12-24T09:40:00Z",
      checkpoint_count: 1,
      last_checkpoint_at: "2026-12-24T09:14:00Z",
    },
    gate: null,
    reservations: [],
  },
  "long-path": {
    attempt: {
      attempt_id: "01ATT00000000000000000004",
      issue_id: "01ISS00000000000000000008",
      issue_display_id: "ISSUE-8",
      issue_title: "Refactor deeply nested adapter package",
      kind: "work",
      session_id: "01SES00000000000000000004",
      session_label: "agent-beta",
      started_at: "2026-12-24T09:15:00Z",
      lease_expires_at: "2026-12-24T09:45:00Z",
    },
    gate: null,
    reservations: [
      {
        id: "01RES-LONG",
        issue_id: "01ISS00000000000000000008",
        attempt_id: "01ATT00000000000000000004",
        issue_display_id: "ISSUE-8",
        kind: "file",
        display_value: `internal/adapters/cli/board_ui/${"nested-segment-name/".repeat(5)}AttemptRow.vue`,
      },
    ],
  },
  "many-reservations": {
    attempt: {
      attempt_id: "01ATT00000000000000000005",
      issue_id: "01ISS00000000000000000009",
      issue_display_id: "ISSUE-9",
      issue_title: "Update cross-package contracts",
      kind: "work",
      session_id: null,
      session_label: "agent-gamma",
      started_at: "2026-12-24T09:20:00Z",
      lease_expires_at: "2026-12-24T09:50:00Z",
    },
    gate: null,
    reservations: Array.from({ length: 6 }, (_, i) => ({
      id: `01RES-M-${i + 1}`,
      issue_id: "01ISS00000000000000000009",
      attempt_id: "01ATT00000000000000000005",
      issue_display_id: "ISSUE-9",
      kind: "file",
      display_value: `internal/module_${i + 1}/handler.go`,
    })),
  },
};

export interface BlockerFixtureData {
  id: string;
  displayId: string;
  title: string;
  effectiveStatus: string;
  blockedReason: string | null;
  unresolvedBlockerCount: number;
  incomingBlockers: IncomingBlocker[];
}

export const blockerFixtures: Record<string, BlockerFixtureData> = {
  manual: {
    id: "01ISS4",
    displayId: "ISSUE-4",
    title: "Migrate invoices table",
    effectiveStatus: "blocked",
    blockedReason: "Waiting for the agreed maintenance window.",
    unresolvedBlockerCount: 0,
    incomingBlockers: [],
  },
  dependency: {
    id: "01ISS3",
    displayId: "ISSUE-3",
    title: "Rate-limit webhook retries",
    effectiveStatus: "ready",
    blockedReason: null,
    unresolvedBlockerCount: 1,
    incomingBlockers: [{ id: "01ISS2", displayId: "ISSUE-2" }],
  },
  combined: {
    id: "01ISS10",
    displayId: "ISSUE-10",
    title: "Cut over webhook worker",
    effectiveStatus: "blocked",
    blockedReason: "Frozen until release sign-off.",
    unresolvedBlockerCount: 2,
    incomingBlockers: [
      { id: "01ISS2", displayId: "ISSUE-2" },
      { id: "01ISS3", displayId: "ISSUE-3" },
    ],
  },
};

export const reviewFixtures: Record<string, ReviewItem> = {
  normal: {
    id: "01REV00000000000000000001",
    issue_id: "01ISS00000000000000000042",
    issue_display_id: "ISSUE-42",
    issue_title: "Add idempotency keys to webhook retries",
    status: "open",
    target_issue_version: 3,
    created_at: "2026-12-24T08:45:00Z",
  },
  "missing-owner": {
    id: "01REV00000000000000000002",
    issue_id: "01ISS00000000000000000099",
    status: "open",
    target_issue_version: 1,
    created_at: "2026-12-24T08:50:00Z",
  },
};

export const PLAYGROUND_PROJECT_ID = "01ARZ3NDEKTSV4RRFFQ69G5FAV";

export function makeOverviewListFixture(truncated: boolean): BoardDTO {
  const attempts: AttemptItem[] = Array.from({ length: 100 }, (_, i) => ({
    attempt_id: `01ATT-${String(i + 1).padStart(3, "0")}`,
    issue_id: `01ISS-${String(i + 1).padStart(3, "0")}`,
    issue_display_id: `ISSUE-${i + 1}`,
    issue_title: `Synthetic task ${String(i + 1).padStart(3, "0")}`,
    kind: "work",
    session_id: null,
    session_label: i % 2 === 0 ? "agent-alpha" : null,
    started_at: "2026-12-24T09:00:00Z",
    lease_expires_at: "2026-12-24T09:30:00Z",
    checkpoint_count: i % 3 === 0 ? 2 : 0,
    ...(i % 3 === 0 ? { last_checkpoint_at: "2026-12-24T09:13:00Z" } : {}),
  }));
  return {
    project_id: PLAYGROUND_PROJECT_ID,
    project_name: "Playground Demo",
    generated_at: "2026-12-24T09:15:00Z",
    status_counts: [{ effective_status: "in_progress", count: truncated ? 101 : 100 }],
    active_attempts: attempts,
    attempt_gates: [],
    active_reservations: [],
    blocked_issues: [],
    review_requests: [],
    planning_graph: {
      nodes: [],
      edges: [],
      entry_points: [],
      blocking_nodes: [],
      summary: {
        node_count: 0,
        edge_count: 0,
        entry_point_count: 0,
        blocking_node_count: 0,
      },
      truncated: false,
      retained_node_count: 0,
    },
    truncation: {
      blocked_issues: false,
      active_attempts: truncated,
      active_reservations: false,
      review_requests: false,
    },
  };
}
