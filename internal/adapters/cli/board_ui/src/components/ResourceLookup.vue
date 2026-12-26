<script setup lang="ts">
import { computed, ref, useId } from "vue";
import type { BoardDTO } from "../api/decoders";
import {
  evaluateLease,
  type LeaseEvaluation,
} from "../composables/useLeaseClock";
import type { LiveResourceStatus } from "../composables/useLiveResource";
import IssueLink from "./IssueLink.vue";

type AttemptItem = BoardDTO["active_attempts"][number];
type ReservationItem = BoardDTO["active_reservations"][number];

interface ResourceGroup {
  key: string;
  attemptId: string;
  issueId: string;
  issueDisplayId: string;
  issueTitle: string | null;
  isOrphan: boolean;
  sessionId: string | null;
  sessionLabel: string;
  isAnonymous: boolean;
  expiresUTC: string;
  expiryMs: number;
  leaseEval: LeaseEvaluation | null;
  items: ReservationItem[];
}

const props = defineProps<{
  reservations: readonly ReservationItem[];
  attempts: readonly AttemptItem[];
  nowMs: number;
  connectionStatus: LiveResourceStatus;
  reservationsTruncated?: boolean;
  attemptsTruncated?: boolean;
}>();

const inputId = useId();
const query = ref("");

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

const normalizedQueries = computed<string[]>(() => {
  const raw = query.value.trim().toLowerCase();
  if (!raw) return [];
  const stripped = raw.replace(/^(?:\.\/)+/, "");
  if (stripped && stripped !== raw) {
    return [raw, stripped];
  }
  return [raw];
});

const hasQuery = computed(() => normalizedQueries.value.length > 0);
const isTruncated = computed(() =>
  Boolean(props.reservationsTruncated || props.attemptsTruncated),
);

const attemptsById = computed(() => {
  const map = new Map<string, AttemptItem>();
  for (const attempt of props.attempts) {
    map.set(attempt.attempt_id, attempt);
  }
  return map;
});

const matchResult = computed<{
  matchedCount: number;
  groups: ResourceGroup[];
}>(() => {
  const needles = normalizedQueries.value;
  if (!needles.length) {
    return { matchedCount: 0, groups: [] };
  }

  const buckets = new Map<string, ResourceGroup>();
  let matchedCount = 0;

  for (const res of props.reservations) {
    const candidate = res.display_value.toLowerCase();
    const matched = needles.some((needle) => candidate.includes(needle));
    if (!matched) continue;
    matchedCount++;

    const key = `${res.attempt_id}::${res.issue_id}`;
    let group = buckets.get(key);
    if (!group) {
      const attempt = attemptsById.value.get(res.attempt_id);
      if (attempt) {
        const rawSessionId =
          typeof attempt.session_id === "string"
            ? attempt.session_id.trim()
            : "";
        const rawSessionLabel =
          typeof attempt.session_label === "string"
            ? attempt.session_label.trim()
            : "";
        const ms = Date.parse(attempt.lease_expires_at);
        group = {
          key,
          attemptId: res.attempt_id,
          issueId: res.issue_id,
          issueDisplayId: res.issue_display_id || attempt.issue_display_id,
          issueTitle: attempt.issue_title?.trim() || null,
          isOrphan: false,
          sessionId: rawSessionId || null,
          sessionLabel: rawSessionLabel || "Unnamed session",
          isAnonymous: !rawSessionId,
          expiresUTC: formatUTC(attempt.lease_expires_at),
          expiryMs: Number.isFinite(ms) ? ms : Number.POSITIVE_INFINITY,
          leaseEval: evaluateLease(
            attempt.lease_expires_at,
            props.nowMs,
            props.connectionStatus,
          ),
          items: [],
        };
      } else {
        group = {
          key,
          attemptId: res.attempt_id,
          issueId: res.issue_id,
          issueDisplayId: res.issue_display_id,
          issueTitle: null,
          isOrphan: true,
          sessionId: null,
          sessionLabel: "Outside visible attempt list",
          isAnonymous: true,
          expiresUTC: "Expiry unavailable",
          expiryMs: Number.POSITIVE_INFINITY,
          leaseEval: null,
          items: [],
        };
      }
      buckets.set(key, group);
    }
    group.items.push(res);
  }

  const groups = [...buckets.values()];
  for (const group of groups) {
    group.items.sort((a, b) => {
      const byPath = a.display_value.localeCompare(b.display_value);
      if (byPath !== 0) return byPath;
      const byKind = a.kind.localeCompare(b.kind);
      if (byKind !== 0) return byKind;
      return a.id.localeCompare(b.id);
    });
  }

  groups.sort((a, b) => {
    if (a.isOrphan !== b.isOrphan) return a.isOrphan ? 1 : -1;
    if (a.expiryMs !== b.expiryMs) return a.expiryMs - b.expiryMs;
    const byAttempt = a.attemptId.localeCompare(b.attemptId);
    if (byAttempt !== 0) return byAttempt;
    return a.issueId.localeCompare(b.issueId);
  });

  return { matchedCount, groups };
});

const statusMessage = computed(() => {
  if (!hasQuery.value) {
    if (props.reservations.length === 0) {
      return "No active reservations are currently displayed.";
    }
    const noun =
      props.reservations.length === 1 ? "reservation" : "reservations";
    return `Searching across ${props.reservations.length} displayed ${noun}.`;
  }
  const { matchedCount, groups } = matchResult.value;
  if (matchedCount === 0) {
    return "No matching displayed reservations.";
  }
  const resNoun = matchedCount === 1 ? "reservation" : "reservations";
  const holderNoun = groups.length === 1 ? "holder" : "holders";
  return `${matchedCount} matching ${resNoun} across ${groups.length} ${holderNoun}.`;
});

function clearQuery(): void {
  query.value = "";
}
</script>

<template>
  <div class="resource-lookup" data-resource-lookup>
    <div class="lookup-controls">
      <label class="lookup-label" :for="inputId">Find resource owner</label>
      <div class="lookup-input-row">
        <input
          :id="inputId"
          v-model="query"
          type="search"
          class="lookup-input"
          autocomplete="off"
          spellcheck="false"
          placeholder="Filter visible paths (e.g. internal/auth or main.go)"
        />
        <button
          v-if="query"
          type="button"
          class="lookup-clear"
          @click="clearQuery"
        >
          Clear
        </button>
      </div>
    </div>

    <p class="lookup-status" role="status" data-resource-lookup-status>
      {{ statusMessage }}
    </p>

    <p v-if="!hasQuery" class="lookup-note">
      Local match over displayed paths only — not a conflict check.
    </p>

    <div
      v-else-if="matchResult.matchedCount === 0"
      class="lookup-miss"
      data-resource-lookup-miss
    >
      <p>
        No visible reservation matches <code>{{ query.trim() }}</code>. This is
        a local lookup over displayed paths only and is not a server conflict
        check.
      </p>
      <p v-if="isTruncated" class="lookup-truncated-miss">
        Displayed data is truncated at 100 entries; additional matching
        reservations or attempt holders may exist outside this snapshot.
      </p>
    </div>

    <ul v-else class="lookup-groups" data-resource-lookup-results>
      <li
        v-for="group in matchResult.groups"
        :key="group.key"
        class="lookup-group"
        :data-orphan="group.isOrphan ? 'true' : 'false'"
        :data-attempt-id="group.attemptId"
      >
        <div class="group-head">
          <div class="group-issue">
            <IssueLink
              :display-id="group.issueDisplayId"
              :id="group.issueId"
            />
            <span v-if="group.issueTitle" class="group-title">
              {{ group.issueTitle }}
            </span>
          </div>
          <div class="group-expiry">
            <span
              class="expiry-text mono"
              :class="{
                'is-warning': group.leaseEval?.state === 'warning',
                'is-expired': group.leaseEval?.state === 'expired',
                'is-stale': group.leaseEval?.state === 'stale',
              }"
            >
              {{ group.expiresUTC }}
            </span>
            <span
              v-if="group.leaseEval && leaseNote(group.leaseEval.state)"
              class="lease-badge"
              :class="`state-${group.leaseEval.state}`"
            >
              {{ leaseNote(group.leaseEval.state) }}
            </span>
          </div>
        </div>

        <div class="group-meta">
          <span v-if="group.isOrphan" class="meta-badge orphan">
            Outside visible attempt list
          </span>
          <template v-else>
            <span class="meta-session">{{ group.sessionLabel }}</span>
            <code v-if="group.sessionId" class="mono break-all">
              {{ group.sessionId }}
            </code>
            <span v-else class="meta-badge">No session ID</span>
          </template>
          <span class="meta-sep" aria-hidden="true">·</span>
          <span class="meta-attempt">
            Attempt
            <code class="mono break-all">{{ group.attemptId }}</code>
          </span>
        </div>

        <ul class="group-items">
          <li v-for="res in group.items" :key="res.id" class="group-item">
            <span class="res-kind">{{ res.kind }}</span>
            <code class="mono break-all">{{ res.display_value }}</code>
          </li>
        </ul>
      </li>
    </ul>

    <p
      v-if="reservationsTruncated || attemptsTruncated"
      class="lookup-truncated-note"
      data-resource-lookup-truncated
    >
      <template v-if="reservationsTruncated && attemptsTruncated">
        Results cover the first 100 active reservations and first 100 active
        attempts; more may exist.
      </template>
      <template v-else-if="reservationsTruncated">
        Results cover the first 100 active reservations; more may exist.
      </template>
      <template v-else>
        Results cover the first 100 active attempts; more may exist.
      </template>
    </p>
  </div>
</template>

<style scoped>
.resource-lookup {
  display: grid;
  gap: var(--s3);
  min-width: 0;
}
.lookup-controls {
  display: grid;
  gap: var(--s1);
}
.lookup-label {
  font: var(--small);
  font-weight: 500;
  color: var(--ink);
}
.lookup-input-row {
  display: flex;
  gap: var(--s2);
  align-items: center;
  min-width: 0;
}
.lookup-input {
  flex: 1 1 auto;
  min-width: 0;
  width: 100%;
  min-height: 36px;
  padding: 6px 10px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--panel);
  color: var(--ink);
  font: var(--body);
}
.lookup-input:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: 2px;
}
.lookup-clear {
  flex: 0 0 auto;
  min-height: 36px;
  padding: 6px 12px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  color: var(--ink);
  font: var(--small);
  font-weight: 500;
  cursor: pointer;
}
.lookup-clear:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: 2px;
}
.lookup-status,
.lookup-note {
  margin: 0;
  font: var(--small);
  color: var(--muted);
}
.lookup-miss {
  padding: var(--s3);
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  font: var(--small);
  color: var(--ink);
  overflow-wrap: anywhere;
}
.lookup-miss p {
  margin: 0;
}
.lookup-miss p + p {
  margin-top: var(--s2);
}
.lookup-truncated-miss {
  color: var(--muted);
}
.lookup-groups {
  margin: 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: var(--s2);
}
.lookup-group {
  display: grid;
  gap: var(--s2);
  padding: var(--s3);
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  min-width: 0;
  overflow-wrap: anywhere;
}
.group-head {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: baseline;
  gap: var(--s1) var(--s3);
  min-width: 0;
}
.group-issue {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--s2);
  min-width: 0;
}
.group-title {
  color: var(--ink);
  font-weight: 500;
}
.group-expiry {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2);
  font: var(--small);
  color: var(--muted);
}
.expiry-text.is-warning,
.expiry-text.is-expired {
  color: var(--running);
}
.expiry-text.is-stale {
  color: var(--blocked);
}
.lease-badge,
.meta-badge {
  display: inline-flex;
  align-items: center;
  padding: 1px 6px;
  border: 1px solid var(--line);
  border-radius: 999px;
  font: var(--small);
  color: var(--muted);
  background: var(--panel);
  white-space: nowrap;
}
.lease-badge.state-warning,
.lease-badge.state-expired {
  border-color: var(--running);
  color: var(--running);
}
.lease-badge.state-stale,
.meta-badge.orphan {
  border-color: var(--blocked);
  color: var(--blocked);
}
.group-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s1) var(--s2);
  font: var(--small);
  color: var(--muted);
  min-width: 0;
}
.meta-session {
  color: var(--ink);
  font-weight: 500;
}
.meta-attempt {
  overflow-wrap: anywhere;
}
.group-items {
  margin: 0;
  padding: var(--s2) 0 0;
  border-top: 1px solid var(--line);
  list-style: none;
  display: grid;
  gap: var(--s1);
  font: var(--small);
  min-width: 0;
}
.group-item {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--s1) var(--s2);
  min-width: 0;
}
.res-kind {
  display: inline-block;
  padding: 0 6px;
  border: 1px solid var(--line);
  border-radius: 4px;
  background: var(--panel);
  color: var(--muted);
  font: var(--small);
  text-transform: lowercase;
}
.mono {
  font: var(--code);
}
.break-all {
  word-break: break-all;
  overflow-wrap: anywhere;
}
.lookup-truncated-note {
  margin: 0;
  font: var(--small);
  color: var(--muted);
}
</style>
