<script setup lang="ts">
import { computed } from "vue";
import type { BoardDTO } from "../api/decoders";
import {
  evaluateLease,
  type LeaseEvaluation,
} from "../composables/useLeaseClock";
import type { LiveResourceStatus } from "../composables/useLiveResource";
import IssueLink from "./IssueLink.vue";

type AttemptItem = BoardDTO["active_attempts"][number];
type ReservationItem = BoardDTO["active_reservations"][number];

interface SessionReservationItem {
  id: string;
  kind: string;
  displayValue: string;
  issueDisplayId: string;
}

interface SessionAttemptEntry {
  attempt: AttemptItem;
  leaseEval: LeaseEvaluation;
  expiresUTC: string;
}

interface SessionGroup {
  key: string;
  sessionId: string | null;
  label: string;
  isAnonymous: boolean;
  attempts: SessionAttemptEntry[];
  reservations: SessionReservationItem[];
  nextExpiryIso: string | null;
  nextExpiryMs: number;
  nextExpiryUTC: string;
  nextExpiryEval: LeaseEvaluation;
  totalCheckpoints: number;
  lastCheckpointUTC: string | null;
}

const props = defineProps<{
  attempts: readonly AttemptItem[];
  reservationsByAttempt: ReadonlyMap<string, ReservationItem[]>;
  nowMs: number;
  connectionStatus: LiveResourceStatus;
  reservationsTruncated?: boolean;
}>();

function formatUTC(value: string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return `${date.toISOString().replace("T", " ").slice(0, 19)} UTC`;
}

function leaseNote(state: LeaseEvaluation["state"]): string | null {
  if (state === "warning") return "Expiring";
  if (state === "expired") return "Checking…";
  if (state === "stale") return "Uncertain";
  return null;
}

const groups = computed<SessionGroup[]>(() => {
  const buckets = new Map<
    string,
    {
      key: string;
      sessionId: string | null;
      label: string;
      isAnonymous: boolean;
      attempts: AttemptItem[];
    }
  >();

  for (const attempt of props.attempts) {
    const rawSessionId =
      typeof attempt.session_id === "string" ? attempt.session_id.trim() : "";
    const rawLabel =
      typeof attempt.session_label === "string"
        ? attempt.session_label.trim()
        : "";
    const isAnonymous = !rawSessionId;
    const key = isAnonymous
      ? `anon:${attempt.attempt_id}`
      : `session:${rawSessionId}`;

    let bucket = buckets.get(key);
    if (!bucket) {
      bucket = {
        key,
        sessionId: isAnonymous ? null : rawSessionId,
        label: rawLabel,
        isAnonymous,
        attempts: [],
      };
      buckets.set(key, bucket);
    } else if (!bucket.label && rawLabel) {
      bucket.label = rawLabel;
    }
    bucket.attempts.push(attempt);
  }

  const result: SessionGroup[] = [];
  for (const bucket of buckets.values()) {
    const sortedAttempts = [...bucket.attempts].sort((a, b) => {
      const aMs = Date.parse(a.lease_expires_at);
      const bMs = Date.parse(b.lease_expires_at);
      const aKey = Number.isFinite(aMs) ? aMs : Number.POSITIVE_INFINITY;
      const bKey = Number.isFinite(bMs) ? bMs : Number.POSITIVE_INFINITY;
      if (aKey !== bKey) return aKey - bKey;
      return a.attempt_id.localeCompare(b.attempt_id);
    });

    const attemptEntries: SessionAttemptEntry[] = sortedAttempts.map(
      (attempt) => ({
        attempt,
        leaseEval: evaluateLease(
          attempt.lease_expires_at,
          props.nowMs,
          props.connectionStatus,
        ),
        expiresUTC: formatUTC(attempt.lease_expires_at),
      }),
    );

    const seenRes = new Set<string>();
    const reservations: SessionReservationItem[] = [];
    for (const attempt of sortedAttempts) {
      for (const res of props.reservationsByAttempt.get(attempt.attempt_id) ??
        []) {
        if (seenRes.has(res.id)) continue;
        seenRes.add(res.id);
        reservations.push({
          id: res.id,
          kind: res.kind,
          displayValue: res.display_value,
          issueDisplayId: res.issue_display_id,
        });
      }
    }

    let nextExpiryIso: string | null = null;
    let nextExpiryMs = Number.POSITIVE_INFINITY;
    let totalCheckpoints = 0;
    let latestCheckpointMs = Number.NEGATIVE_INFINITY;
    let latestCheckpointIso: string | null = null;
    for (const attempt of sortedAttempts) {
      const ms = Date.parse(attempt.lease_expires_at);
      if (Number.isFinite(ms) && ms < nextExpiryMs) {
        nextExpiryMs = ms;
        nextExpiryIso = attempt.lease_expires_at;
      }
      const rawCp = attempt.checkpoint_count;
      if (typeof rawCp === "number" && Number.isSafeInteger(rawCp) && rawCp > 0) {
        totalCheckpoints += rawCp;
      }
      if (typeof attempt.last_checkpoint_at === "string" && attempt.last_checkpoint_at.trim()) {
        const cpMs = Date.parse(attempt.last_checkpoint_at);
        if (Number.isFinite(cpMs) && cpMs > latestCheckpointMs) {
          latestCheckpointMs = cpMs;
          latestCheckpointIso = attempt.last_checkpoint_at.trim();
        }
      }
    }

    const nextExpiryEval = nextExpiryIso
      ? evaluateLease(nextExpiryIso, props.nowMs, props.connectionStatus)
      : evaluateLease("", props.nowMs, props.connectionStatus);

    result.push({
      key: bucket.key,
      sessionId: bucket.sessionId,
      label: bucket.label || "Unnamed session",
      isAnonymous: bucket.isAnonymous,
      attempts: attemptEntries,
      reservations,
      nextExpiryIso,
      nextExpiryMs,
      nextExpiryUTC: nextExpiryIso ? formatUTC(nextExpiryIso) : "Unavailable",
      nextExpiryEval,
      totalCheckpoints,
      lastCheckpointUTC: latestCheckpointIso ? formatUTC(latestCheckpointIso) : null,
    });
  }

  result.sort((a, b) => {
    if (a.nextExpiryMs !== b.nextExpiryMs) {
      return a.nextExpiryMs - b.nextExpiryMs;
    }
    if (a.isAnonymous !== b.isAnonymous) {
      return a.isAnonymous ? 1 : -1;
    }
    return a.key.localeCompare(b.key);
  });

  return result;
});
</script>

<template>
  <ul class="session-list" data-session-summary>
    <li
      v-for="group in groups"
      :key="group.key"
      class="session-card"
      :data-session-key="group.key"
      :data-session-id="group.sessionId ?? undefined"
      :data-anonymous="group.isAnonymous ? 'true' : 'false'"
      :data-lease-state="group.nextExpiryEval.state"
    >
      <div class="session-head">
        <div class="session-identity">
          <div class="session-title-row">
            <strong class="session-label">{{ group.label }}</strong>
            <span class="session-count">
              {{ group.attempts.length }}
              {{ group.attempts.length === 1 ? "attempt" : "attempts" }}
            </span>
            <span
              class="session-count"
              data-session-checkpoints
              :title="
                group.totalCheckpoints > 0 && group.lastCheckpointUTC
                  ? `Last checkpoint ${group.lastCheckpointUTC}`
                  : undefined
              "
            >
              {{ group.totalCheckpoints }}
              {{ group.totalCheckpoints === 1 ? "checkpoint" : "checkpoints" }}
            </span>
          </div>
          <div class="session-id-row">
            <template v-if="group.sessionId">
              <code class="session-code">{{ group.sessionId }}</code>
            </template>
            <template v-else>
              <span class="anon-badge">No session ID</span>
              <code class="session-code">{{
                group.attempts[0]?.attempt.attempt_id
              }}</code>
            </template>
          </div>
        </div>

        <div class="session-expiry">
          <span class="expiry-caption">Next expiry</span>
          <time
            v-if="group.nextExpiryIso"
            class="expiry-value mono"
            :class="{
              warning: group.nextExpiryEval.state === 'warning',
              expired: group.nextExpiryEval.state === 'expired',
              'stale-lease': group.nextExpiryEval.state === 'stale',
            }"
            :datetime="group.nextExpiryIso"
            :title="`Expires ${group.nextExpiryUTC}`"
            >{{ group.nextExpiryEval.formatted }}</time
          >
          <span v-else class="expiry-value mono">Unavailable</span>
          <span
            v-if="leaseNote(group.nextExpiryEval.state)"
            class="expiry-note"
            :class="{
              warning: group.nextExpiryEval.state === 'warning',
              expired: group.nextExpiryEval.state === 'expired',
              'stale-lease': group.nextExpiryEval.state === 'stale',
            }"
            >{{ leaseNote(group.nextExpiryEval.state) }}</span
          >
        </div>
      </div>

      <ul class="session-tasks">
        <li
          v-for="entry in group.attempts"
          :key="entry.attempt.attempt_id"
          class="session-task"
          :data-attempt-id="entry.attempt.attempt_id"
        >
          <div class="task-main">
            <IssueLink
              :display-id="entry.attempt.issue_display_id"
              :id="entry.attempt.issue_id"
            />
            <span class="task-title">{{ entry.attempt.issue_title }}</span>
            <span class="kind-badge">{{ entry.attempt.kind }}</span>
          </div>
          <time
            v-if="entry.leaseEval.state !== 'unavailable'"
            class="task-lease mono"
            :class="{
              warning: entry.leaseEval.state === 'warning',
              expired: entry.leaseEval.state === 'expired',
              'stale-lease': entry.leaseEval.state === 'stale',
            }"
            :datetime="entry.attempt.lease_expires_at"
            :title="`Expires ${entry.expiresUTC}`"
            >{{ entry.leaseEval.formatted }}</time
          >
          <span v-else class="task-lease mono">Unavailable</span>
        </li>
      </ul>

      <div class="session-res">
        <h3 class="session-res-heading">
          Held paths ({{ group.reservations.length }})
        </h3>
        <p v-if="!group.reservations.length" class="res-empty">
          No active reservations.
        </p>
        <ul v-else class="res-list">
          <li v-for="res in group.reservations" :key="res.id" class="res-item">
            <span class="res-kind">{{ res.kind }}</span>
            <code class="res-path">{{ res.displayValue }}</code>
            <span class="res-owner">{{ res.issueDisplayId }}</span>
          </li>
        </ul>
        <p v-if="reservationsTruncated" class="res-partial">
          Reservation list is truncated to the first 100 entries; additional
          held paths may exist.
        </p>
      </div>
    </li>
  </ul>
</template>

<style scoped>
.session-list {
  margin: 0;
  padding: 0;
  list-style: none;
}
.session-card {
  display: grid;
  gap: var(--s3);
  padding: var(--s4);
  border-top: 1px solid var(--line);
  min-width: 0;
  overflow-wrap: anywhere;
}
.session-card:first-child {
  border-top: 0;
}
.session-head {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: flex-start;
  gap: var(--s2) var(--s4);
}
.session-identity {
  display: grid;
  gap: 2px;
  min-width: 0;
}
.session-title-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2);
}
.session-label {
  color: var(--ink);
  font-weight: 600;
}
.session-count {
  font: var(--small);
  color: var(--muted);
  background: var(--subtle);
  border: 1px solid var(--line);
  border-radius: var(--control);
  padding: 1px 6px;
}
.session-id-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2);
  font: var(--small);
}
.anon-badge {
  color: var(--muted);
  font-weight: 500;
}
.session-code {
  font: var(--code);
  color: var(--muted);
  word-break: break-all;
}
.session-expiry {
  display: grid;
  justify-items: end;
  gap: 1px;
  font: var(--small);
}
.expiry-caption {
  color: var(--muted);
}
.expiry-value,
.task-lease {
  color: var(--ink);
  font: var(--code);
}
.expiry-note {
  font: var(--small);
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
.session-tasks {
  margin: 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: var(--s2);
}
.session-task {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  align-items: baseline;
  gap: var(--s1) var(--s3);
  padding: var(--s2) var(--s3);
  background: var(--subtle);
  border: 1px solid var(--line);
  border-radius: var(--control);
}
.task-main {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--s1) var(--s2);
  min-width: 0;
}
.task-main :deep(a) {
  font: var(--code);
}
.task-title {
  color: var(--ink);
  font-weight: 500;
}
.kind-badge {
  font: var(--small);
  color: var(--muted);
  border: 1px solid var(--line);
  background: var(--panel);
  border-radius: var(--control);
  padding: 0 6px;
}
.session-res {
  display: grid;
  gap: var(--s1);
  font: var(--small);
}
.session-res-heading {
  margin: 0;
  font: var(--small);
  font-weight: 600;
  color: var(--muted);
}
.res-empty,
.res-partial {
  margin: 0;
  color: var(--muted);
}
.res-list {
  margin: 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: 2px;
}
.res-item {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--s2);
  min-width: 0;
}
.res-kind,
.res-owner {
  color: var(--muted);
}
.res-path {
  font: var(--code);
  color: var(--ink);
  word-break: break-all;
}
@media (max-width: 600px) {
  .session-expiry {
    justify-items: start;
  }
  .session-task {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
