<script setup lang="ts">
import { computed } from "vue";
import type { BoardDTO } from "../api/decoders";
import {
  evaluateLease,
  type LeaseState,
} from "../composables/useLeaseClock";
import type { LiveResourceStatus } from "../composables/useLiveResource";
import type { PromptDescriptor } from "../prompts/types";
import CopyPromptButton from "./CopyPromptButton.vue";
import IssueLink from "./IssueLink.vue";
import { buildGateHref } from "./GateProgress.vue";

type AttemptItem = BoardDTO["active_attempts"][number];
type GateItem = BoardDTO["attempt_gates"][number];
type ReservationItem = BoardDTO["active_reservations"][number];

const props = defineProps<{
  attempt: AttemptItem;
  gate?: GateItem | null;
  reservations: readonly ReservationItem[];
  expanded: boolean;
  snapshotAt?: string;
  leaseWarning?: boolean;
  nowMs?: number;
  connectionStatus?: LiveResourceStatus;
  gatePromptAction?: PromptDescriptor | null;
}>();

const emit = defineEmits<{
  (event: "toggle"): void;
}>();

function formatUTC(value: string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return `${date.toISOString().replace("T", " ").slice(0, 19)} UTC`;
}

const sessionText = computed(() => {
  const label =
    typeof props.attempt.session_label === "string"
      ? props.attempt.session_label.trim()
      : "";
  return label || "Unnamed session";
});

const gateSummary = computed(() => {
  if (!props.gate) return "Unavailable";
  if (props.gate.requirement_count === 0) return "None apply";
  return `${props.gate.satisfied_count}/${props.gate.requirement_count}`;
});

const unmetItems = computed(() => {
  if (!props.gate?.unmet?.length) return [];
  return props.gate.unmet.map((row) => ({
    policyId: String(row.policy_id ?? ""),
    requirementKey: String(row.requirement_key ?? ""),
    reason: String(row.reason ?? ""),
  }));
});

const gateState = computed<"unavailable" | "none" | "unmet" | "complete">(
  () => {
    if (!props.gate) return "unavailable";
    if (props.gate.requirement_count === 0) return "none";
    if (
      unmetItems.value.length > 0 ||
      props.gate.satisfied_count < props.gate.requirement_count
    ) {
      return "unmet";
    }
    return "complete";
  },
);

const issueTargetId = computed(
  () => props.attempt.issue_display_id || props.attempt.issue_id,
);

const primaryGateHref = computed<string | null>(() => {
  if (gateState.value !== "unmet") return null;
  if (unmetItems.value.length > 0) {
    const first = unmetItems.value[0]!;
    return buildGateHref(issueTargetId.value, {
      policyId: first.policyId,
      requirementKey: first.requirementKey,
    });
  }
  return buildGateHref(issueTargetId.value, null);
});

const startedUTC = computed(() => formatUTC(props.attempt.started_at));
const expiresUTC = computed(() => formatUTC(props.attempt.lease_expires_at));
const refNowMs = computed(() =>
  typeof props.nowMs === "number" && Number.isFinite(props.nowMs)
    ? props.nowMs
    : Date.parse(props.snapshotAt ?? props.attempt.started_at),
);

const leaseEval = computed(() =>
  evaluateLease(
    props.attempt.lease_expires_at,
    refNowMs.value,
    props.connectionStatus,
  ),
);

const leaseState = computed<LeaseState>(() => {
  if (props.leaseWarning && leaseEval.value.state === "normal") {
    return "warning";
  }
  return leaseEval.value.state;
});

const leaseNote = computed<string | null>(() => {
  if (leaseState.value === "warning") return "Expiring";
  if (leaseState.value === "expired") return "Checking…";
  if (leaseState.value === "stale") return "Uncertain";
  return null;
});

const checkpointCount = computed(() => {
  const raw = props.attempt.checkpoint_count;
  return typeof raw === "number" && Number.isSafeInteger(raw) && raw > 0
    ? raw
    : 0;
});

const checkpointLabel = computed(
  () =>
    `${checkpointCount.value} ${checkpointCount.value === 1 ? "checkpoint" : "checkpoints"}`,
);

const lastCheckpointAt = computed(() => {
  const raw = props.attempt.last_checkpoint_at;
  return typeof raw === "string" && raw.trim() ? raw.trim() : null;
});

const lastCheckpointUTC = computed(() =>
  lastCheckpointAt.value ? formatUTC(lastCheckpointAt.value) : null,
);

function formatRelativeAgo(iso: string, nowMs: number): string | null {
  const ts = Date.parse(iso);
  if (!Number.isFinite(ts) || !Number.isFinite(nowMs)) return null;
  const seconds = Math.max(0, Math.floor((nowMs - ts) / 1000));
  if (seconds < 60) return `${seconds}s ago`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m ago`;
  if (seconds < 86400) return `${Math.floor(seconds / 3600)}h ago`;
  return `${Math.floor(seconds / 86400)}d ago`;
}

const lastCheckpointAgo = computed(() =>
  lastCheckpointAt.value
    ? formatRelativeAgo(lastCheckpointAt.value, refNowMs.value)
    : null,
);
</script>

<template>
  <li
    class="attempt-row"
    :data-attempt-id="attempt.attempt_id"
    :data-lease-state="leaseState"
  >
    <div class="attempt-main">
      <div class="attempt-cell attempt-issue">
        <span class="cell-label">Issue</span>
        <div class="issue-stack">
          <div class="issue-name">
            <IssueLink
              :display-id="attempt.issue_display_id"
              :id="attempt.issue_id"
            />
            <span class="issue-title">{{ attempt.issue_title }}</span>
          </div>
          <span v-if="reservations.length" class="resource"
            ><svg class="icon" viewBox="0 0 24 24" aria-hidden="true">
              <path d="M3 6h7l2 2h9v10H3z" />
            </svg>
            {{ reservations[0]?.display_value
            }}<template v-if="reservations.length > 1">
              +{{ reservations.length - 1 }}</template
            ></span
          >
          <span class="checkpoint-meta" data-checkpoint-progress>
            {{ checkpointLabel
            }}<template v-if="checkpointCount > 0 && lastCheckpointAt">
              · last
              <time
                :datetime="lastCheckpointAt"
                :title="`Last checkpoint ${lastCheckpointUTC}`"
                >{{ lastCheckpointAgo ?? lastCheckpointUTC }}</time
              ></template
            >
          </span>
        </div>
      </div>

      <div class="attempt-cell attempt-session">
        <span class="cell-label">Session</span>
        <span class="cell-value">{{ sessionText }}</span>
      </div>

      <div class="attempt-cell attempt-gates" :data-gate-state="gateState">
        <span class="cell-label">Gates</span>
        <div class="gate-stack">
          <a
            v-if="primaryGateHref"
            class="cell-value gate-link"
            :href="primaryGateHref"
            :aria-label="`Inspect unmet gates for ${attempt.issue_display_id}: ${gateSummary}`"
            >◉ {{ gateSummary }}</a
          >
          <span
            v-else
            class="cell-value"
            :class="`gate-state-${gateState}`"
            >◉ {{ gateSummary }}</span
          >
        </div>
      </div>

      <div class="attempt-cell attempt-lease">
        <span class="cell-label">Lease left</span>
        <time
          v-if="leaseState !== 'unavailable'"
          class="cell-value mono"
          :class="{
            warning: leaseState === 'warning',
            expired: leaseState === 'expired',
            'stale-lease': leaseState === 'stale',
          }"
          :datetime="attempt.lease_expires_at"
          :title="`Expires ${expiresUTC}`"
          >{{ leaseEval.formatted }}</time
        >
        <span v-else class="cell-value mono">Unavailable</span>
        <span
          v-if="leaseNote"
          class="lease-note"
          :class="{
            warning: leaseState === 'warning',
            expired: leaseState === 'expired',
            'stale-lease': leaseState === 'stale',
          }"
          >{{ leaseNote }}</span
        >
      </div>

      <div class="attempt-toggle-cell">
        <button
          type="button"
          class="row-toggle"
          :aria-expanded="expanded"
          :aria-label="
            expanded
              ? `Collapse ${attempt.issue_display_id}`
              : `Expand ${attempt.issue_display_id}`
          "
          @click="emit('toggle')"
        >
          {{ expanded ? "▴" : "▾" }}
        </button>
      </div>
    </div>

    <div v-if="gatePromptAction" class="attempt-actions-bar">
      <CopyPromptButton :descriptors="[gatePromptAction]" />
    </div>
    <slot name="actions" />
    <div v-if="expanded" class="attempt-details">
      <dl class="detail-grid">
        <dt>Attempt ID</dt>
        <dd class="mono break-all">{{ attempt.attempt_id }}</dd>
        <dt>Kind</dt>
        <dd>{{ attempt.kind }}</dd>
        <dt v-if="typeof attempt.session_id === 'string' && attempt.session_id">
          Session ID
        </dt>
        <dd
          v-if="typeof attempt.session_id === 'string' && attempt.session_id"
          class="mono break-all"
        >
          {{ attempt.session_id }}
        </dd>
        <dt>Started</dt>
        <dd class="mono">{{ startedUTC }}</dd>
        <dt>Lease expires</dt>
        <dd class="mono">{{ expiresUTC }}</dd>
        <dt>Checkpoints</dt>
        <dd>
          {{ checkpointLabel
          }}<template v-if="checkpointCount > 0 && lastCheckpointUTC">
            · last <span class="mono">{{ lastCheckpointUTC }}</span></template
          >
        </dd>
      </dl>

      <div v-if="reservations.length" class="detail-group">
        <h4>Reservations ({{ reservations.length }})</h4>
        <ul class="res-list">
          <li v-for="res in reservations" :key="res.id" class="res-item">
            <span class="res-kind">{{ res.kind }}</span>
            <code class="res-path">{{ res.display_value }}</code>
          </li>
        </ul>
      </div>

      <div v-if="unmetItems.length" class="detail-group">
        <h4>Unmet gates</h4>
        <ul class="unmet-list">
          <li
            v-for="(item, idx) in unmetItems"
            :key="`${item.policyId}::${item.requirementKey}::${idx}`"
          >
            <a
              class="unmet-link"
              :href="
                buildGateHref(issueTargetId, {
                  policyId: item.policyId,
                  requirementKey: item.requirementKey,
                })
              "
              ><code>{{ item.requirementKey }}</code></a
            ><template v-if="item.policyId">
              <span class="unmet-policy"> ({{ item.policyId }})</span></template
            >: {{ item.reason }}
          </li>
        </ul>
      </div>
    </div>
  </li>
</template>

<style scoped>
.attempt-row {
  border-top: 1px solid var(--line);
  padding: var(--s3) var(--s4);
  list-style: none;
  min-width: 0;
}
.attempt-row:first-child {
  border-top: 0;
}
.attempt-main {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 128px 104px 96px 32px;
  gap: var(--s2) var(--s3);
  align-items: start;
}
.attempt-cell {
  display: grid;
  gap: 2px;
  min-width: 0;
}
.cell-label {
  display: none;
  font: var(--small);
  color: var(--muted);
}
.issue-stack,
.gate-stack {
  display: grid;
  gap: 2px;
  min-width: 0;
}
.issue-name :deep(a) {
  color: var(--accent);
  font: var(--code);
}
.issue-name {
  display: flex;
  align-items: baseline;
  flex-wrap: wrap;
  gap: var(--s2);
}
.issue-title {
  font-weight: 600;
}
.resource {
  display: flex;
  align-items: center;
  gap: 6px;
  color: var(--muted);
  font: var(--small);
  overflow-wrap: anywhere;
}
.checkpoint-meta {
  color: var(--muted);
  font: var(--small);
  overflow-wrap: anywhere;
}
.attempt-actions-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2);
  margin-top: var(--s2);
}
.warning {
  color: var(--running);
  font-weight: 600;
}
.expired {
  color: var(--blocked);
  font-weight: 600;
}
.stale-lease {
  color: var(--muted);
}
.lease-note {
  font: var(--small);
}
.issue-title {
  color: var(--ink);
  overflow-wrap: anywhere;
}
.cell-value {
  color: var(--ink);
  overflow-wrap: normal;
}
.gate-link {
  color: var(--running);
  font-weight: 600;
}
.gate-link:hover {
  text-decoration: underline;
}
.gate-state-complete {
  color: var(--accent);
}
.gate-state-none,
.gate-state-unavailable {
  color: var(--muted);
}
.unmet-policy {
  color: var(--muted);
  font: var(--code);
  word-break: break-all;
}
.unmet-keys {
  font: var(--code);
  color: var(--running);
  word-break: break-word;
}
.mono {
  font: var(--code);
}
.break-all {
  word-break: break-all;
}
.row-toggle {
  min-height: 30px;
  padding: 4px 10px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  color: var(--ink);
  font: var(--small);
  cursor: pointer;
  white-space: nowrap;
}
.attempt-details {
  margin-top: var(--s3);
  padding: var(--s3);
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  display: grid;
  gap: var(--s3);
}
.detail-grid {
  margin: 0;
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  gap: var(--s1) var(--s3);
  font: var(--small);
}
.detail-grid dt {
  color: var(--muted);
}
.detail-grid dd {
  margin: 0;
  color: var(--ink);
  overflow-wrap: anywhere;
}
.detail-group h4 {
  margin: 0 0 var(--s1);
  font: var(--small);
  font-weight: 600;
  color: var(--ink);
}
.res-list,
.unmet-list {
  margin: 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: var(--s1);
  font: var(--small);
}
.res-item {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s2);
  min-width: 0;
}
.res-kind {
  color: var(--muted);
  font-weight: 500;
}
.res-path {
  font: var(--code);
  color: var(--ink);
  overflow-wrap: anywhere;
  word-break: break-all;
}
.unmet-list code {
  font: var(--code);
  word-break: break-all;
}
@media (max-width: 720px) {
  .attempt-row {
    position: relative;
  }
  .attempt-main {
    grid-template-columns: minmax(0, 1fr) auto auto;
    align-items: center;
  }
  .attempt-issue {
    grid-column: 1 / -1;
    padding-right: 30px;
  }
  .attempt-gates .cell-label {
    display: inline;
  }
  .attempt-gates {
    display: flex;
    gap: var(--s1);
    white-space: nowrap;
  }
  .attempt-lease time.cell-value::after {
    content: " left";
  }
  .attempt-toggle-cell {
    position: absolute;
    top: var(--s3);
    right: var(--s4);
  }
}
</style>
