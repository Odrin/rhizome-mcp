<script setup lang="ts">
import { computed, nextTick, ref, watch } from "vue";
import type { BoardDTO } from "../api/decoders";
import type { LiveResourceStatus } from "../composables/useLiveResource";
import { useLeaseClock } from "../composables/useLeaseClock";
import { normalizeBoardGraph, selectPreviewGraph } from "../graph/layout";
import {
  selectActiveAttemptGatePromptAction,
  selectOverviewBlockerPromptAction,
  selectOverviewReviewPromptAction,
  type ActiveAttemptGatePromptSelection,
  type OverviewBlockerPromptSelection,
  type OverviewReviewPromptSelection,
} from "../prompts/selectPromptActions";
import GraphCanvas from "../components/GraphCanvas.vue";
import StatusCounts from "../components/StatusCounts.vue";
import AttemptRow from "../components/AttemptRow.vue";
import ResourceLookup from "../components/ResourceLookup.vue";
import SessionSummary from "../components/SessionSummary.vue";
import BlockerRow, { type IncomingBlocker } from "../components/BlockerRow.vue";
import ReviewRow from "../components/ReviewRow.vue";
import EntryPoints from "../components/EntryPoints.vue";
import EmptyState from "../components/EmptyState.vue";
import IssueLink from "../components/IssueLink.vue";
import StatusLabel from "../components/StatusLabel.vue";
import TruncationNotice from "../components/TruncationNotice.vue";

const props = defineProps<{
  active: string;
  data: BoardDTO;
  status: LiveResourceStatus;
  lastSuccess: Date | null;
}>();

const emit = defineEmits<{
  (event: "revalidate"): void;
}>();

const sortedAttempts = computed(() =>
  [...props.data.active_attempts].sort((a, b) => {
    const aMs = Date.parse(a.lease_expires_at);
    const bMs = Date.parse(b.lease_expires_at);
    const aKey = Number.isFinite(aMs) ? aMs : Number.POSITIVE_INFINITY;
    const bKey = Number.isFinite(bMs) ? bMs : Number.POSITIVE_INFINITY;
    if (aKey !== bKey) return aKey - bKey;
    return a.attempt_id.localeCompare(b.attempt_id);
  }),
);

const leaseClock = useLeaseClock({
  snapshotAt: () => props.data.generated_at,
  attempts: () => sortedAttempts.value,
  connectionStatus: () => props.status,
  onRevalidate: () => emit("revalidate"),
});

const attemptsView = ref<"attempt" | "session">("attempt");
const reviewsSort = ref<"oldest" | "newest">("oldest");
const expandedAttempts = ref<Record<string, boolean>>({});
const expandedReviews = ref<Record<string, boolean>>({});
const resourceLookupOpen = ref(props.data.active_reservations.length > 0);
const focusedAttemptId = ref<string | null>(null);
const focusedReviewId = ref<string | null>(null);

watch(
  () => props.data.active_reservations.length,
  (nextLen, prevLen) => {
    if (prevLen === 0 && nextLen > 0) {
      resourceLookupOpen.value = true;
    }
  },
);

function onResourceLookupToggle(event: Event): void {
  const target = event.target as HTMLDetailsElement | null;
  if (target) {
    resourceLookupOpen.value = target.open;
  }
}

const attemptsHeading = ref<HTMLElement | null>(null);
const reviewsHeading = ref<HTMLElement | null>(null);

function formatUTC(value: string | Date): string {
  const date = value instanceof Date ? value : new Date(value);
  if (Number.isNaN(date.getTime())) return String(value);
  return `${date.toISOString().replace("T", " ").slice(0, 19)} UTC`;
}

const generatedUTC = computed(() => formatUTC(props.data.generated_at));
const lastSyncUTC = computed(() =>
  props.lastSuccess ? formatUTC(props.lastSuccess) : null,
);
const normalizedGraph = computed(() =>
  normalizeBoardGraph(props.data.planning_graph),
);

// Compute all lookup maps once per snapshot update.
const indexed = computed(() => {
  const gatesByAttempt = new Map<string, BoardDTO["attempt_gates"][number]>();
  for (const row of props.data.attempt_gates) {
    gatesByAttempt.set(row.attempt_id, row);
  }

  const visibleAttemptIds = new Set(
    props.data.active_attempts.map((a) => a.attempt_id),
  );
  const reservationsByAttempt = new Map<
    string,
    BoardDTO["active_reservations"]
  >();
  const unlistedGroups: {
    attemptId: string;
    issueId: string;
    issueDisplayId: string;
    items: BoardDTO["active_reservations"];
  }[] = [];
  const unlistedIndex = new Map<string, number>();

  for (const res of props.data.active_reservations) {
    if (visibleAttemptIds.has(res.attempt_id)) {
      let bucket = reservationsByAttempt.get(res.attempt_id);
      if (!bucket) {
        bucket = [];
        reservationsByAttempt.set(res.attempt_id, bucket);
      }
      bucket.push(res);
    } else {
      let idx = unlistedIndex.get(res.attempt_id);
      if (idx === undefined) {
        idx = unlistedGroups.length;
        unlistedIndex.set(res.attempt_id, idx);
        unlistedGroups.push({
          attemptId: res.attempt_id,
          issueId: res.issue_id,
          issueDisplayId: res.issue_display_id,
          items: [],
        });
      }
      unlistedGroups[idx]!.items.push(res);
    }
  }

  const nodeMetaById = new Map<
    string,
    {
      displayId: string;
      title: string;
      sequenceNo: number;
      isResolved: boolean;
    }
  >();
  for (const node of props.data.planning_graph.nodes) {
    const id = String(node.id ?? "");
    if (!id) continue;
    const displayId =
      typeof node.display_id === "string" && node.display_id.trim()
        ? node.display_id.trim()
        : id;
    const title = typeof node.title === "string" ? node.title : "";
    const sequenceNo =
      typeof node.sequence_no === "number" && Number.isFinite(node.sequence_no)
        ? node.sequence_no
        : Number.POSITIVE_INFINITY;
    const isResolved =
      node.status === "done" ||
      node.status === "cancelled" ||
      node.effective_status === "done" ||
      node.effective_status === "cancelled" ||
      (node.archived_at !== null && node.archived_at !== undefined);
    nodeMetaById.set(id, { displayId, title, sequenceNo, isResolved });
  }

  const incomingBlockersByIssue = new Map<string, IncomingBlocker[]>();
  const seenSourcesByIssue = new Map<string, Set<string>>();
  for (const edge of props.data.planning_graph.edges) {
    if (edge.type !== "blocks") continue;
    if (edge.source_issue_id === edge.target_issue_id) continue;
    const meta = nodeMetaById.get(edge.source_issue_id);
    if (meta?.isResolved) continue;
    let seen = seenSourcesByIssue.get(edge.target_issue_id);
    if (!seen) {
      seen = new Set<string>();
      seenSourcesByIssue.set(edge.target_issue_id, seen);
    }
    if (seen.has(edge.source_issue_id)) continue;
    seen.add(edge.source_issue_id);

    let list = incomingBlockersByIssue.get(edge.target_issue_id);
    if (!list) {
      list = [];
      incomingBlockersByIssue.set(edge.target_issue_id, list);
    }
    list.push({
      id: edge.source_issue_id,
      displayId: meta?.displayId ?? edge.source_issue_id,
      title: meta?.title || undefined,
    });
  }
  for (const list of incomingBlockersByIssue.values()) {
    list.sort((a, b) => {
      const seqA = nodeMetaById.get(a.id)?.sequenceNo ?? Number.POSITIVE_INFINITY;
      const seqB = nodeMetaById.get(b.id)?.sequenceNo ?? Number.POSITIVE_INFINITY;
      if (seqA !== seqB) return seqA - seqB;
      const byDisplay = a.displayId.localeCompare(b.displayId);
      if (byDisplay !== 0) return byDisplay;
      return a.id.localeCompare(b.id);
    });
  }

  return {
    gatesByAttempt,
    reservationsByAttempt,
    unlistedGroups,
    incomingBlockersByIssue,
  };
});

const sortedReviews = computed(() =>
  [...props.data.review_requests].sort((a, b) => {
    const aMs = Date.parse(a.created_at);
    const bMs = Date.parse(b.created_at);
    const aKey = Number.isFinite(aMs) ? aMs : Number.POSITIVE_INFINITY;
    const bKey = Number.isFinite(bMs) ? bMs : Number.POSITIVE_INFINITY;
    if (aKey !== bKey) {
      return reviewsSort.value === "oldest" ? aKey - bKey : bKey - aKey;
    }
    return reviewsSort.value === "oldest"
      ? a.id.localeCompare(b.id)
      : b.id.localeCompare(a.id);
  }),
);

const blockerPromptsById = computed(() => {
  const map = new Map<string, OverviewBlockerPromptSelection>();
  for (const issue of props.data.blocked_issues) {
    map.set(
      String(issue.id),
      selectOverviewBlockerPromptAction(props.data, issue, props.status),
    );
  }
  return map;
});

const reviewPromptsById = computed(() => {
  const map = new Map<string, OverviewReviewPromptSelection>();
  for (const review of props.data.review_requests) {
    map.set(
      review.id,
      selectOverviewReviewPromptAction(props.data, review, props.status),
    );
  }
  return map;
});

const attemptGatePromptsById = computed(() => {
  const map = new Map<string, ActiveAttemptGatePromptSelection>();
  for (const attempt of props.data.active_attempts) {
    const gate = indexed.value.gatesByAttempt.get(attempt.attempt_id) ?? null;
    map.set(
      attempt.attempt_id,
      selectActiveAttemptGatePromptAction(
        props.data,
        attempt,
        gate,
        props.status,
      ),
    );
  }
  return map;
});

function countLabel(count: number, truncated: boolean): string {
  return truncated ? `${count}+` : String(count);
}

function toggleAttempt(attemptId: string) {
  expandedAttempts.value[attemptId] = !expandedAttempts.value[attemptId];
}

function toggleReview(reviewId: string) {
  expandedReviews.value[reviewId] = !expandedReviews.value[reviewId];
}

function onAttemptsFocusIn(event: FocusEvent) {
  const row = (event.target as Element | null)?.closest?.("[data-attempt-id]");
  focusedAttemptId.value = row?.getAttribute("data-attempt-id") ?? null;
}

function onReviewsFocusIn(event: FocusEvent) {
  const row = (event.target as Element | null)?.closest?.("[data-review-id]");
  focusedReviewId.value = row?.getAttribute("data-review-id") ?? null;
}

watch(
  () => props.data,
  async (next) => {
    const attemptIds = new Set(next.active_attempts.map((a) => a.attempt_id));
    for (const key of Object.keys(expandedAttempts.value)) {
      if (!attemptIds.has(key)) {
        delete expandedAttempts.value[key];
      }
    }
    const reviewIds = new Set(next.review_requests.map((r) => r.id));
    for (const key of Object.keys(expandedReviews.value)) {
      if (!reviewIds.has(key)) {
        delete expandedReviews.value[key];
      }
    }

    const lostAttemptFocus =
      focusedAttemptId.value !== null &&
      !attemptIds.has(focusedAttemptId.value);
    const lostReviewFocus =
      focusedReviewId.value !== null && !reviewIds.has(focusedReviewId.value);

    if (lostAttemptFocus || lostReviewFocus) {
      await nextTick();
      if (document.activeElement === document.body) {
        if (lostAttemptFocus) {
          attemptsHeading.value?.focus();
          focusedAttemptId.value = null;
        } else if (lostReviewFocus) {
          reviewsHeading.value?.focus();
          focusedReviewId.value = null;
        }
      }
    }
  },
);
</script>

<template>
  <div class="overview-page">
    <header class="overview-header">
      <div>
        <h1>Status board</h1>
        <p class="overview-timestamps">
          <svg class="icon" viewBox="0 0 24 24" aria-hidden="true">
            <circle cx="12" cy="12" r="9" />
            <path d="M12 7v5l3 2" />
          </svg>
          Updated <span>{{ generatedUTC.slice(11) }}</span>
        </p>
      </div>
      <p v-if="status === 'stale'" class="stale-banner" role="status">
        Data may be stale. Showing last good snapshot<template
          v-if="lastSyncUTC"
        >
          from {{ lastSyncUTC }} </template
        >.
      </p>
    </header>

    <StatusCounts :counts="data.status_counts" />
    <div class="board-columns overview-columns">
      <div class="overview-stack">
        <slot name="before-attempts" />

        <section class="board-panel" @focusin="onAttemptsFocusIn">
          <h2 ref="attemptsHeading" tabindex="-1">
            <svg
              class="icon running-icon"
              viewBox="0 0 24 24"
              aria-hidden="true"
            >
              <circle cx="12" cy="12" r="9" />
              <path d="M12 5v14" />
            </svg>
            Active attempts
            <small>{{
              countLabel(
                data.active_attempts.length,
                data.truncation.active_attempts,
              )
            }}</small
            ><div
              v-if="data.active_attempts.length"
              class="view-toggle"
              role="group"
              aria-label="Active attempts view"
            >
              <button
                type="button"
                class="view-toggle-btn"
                :aria-pressed="attemptsView === 'attempt'"
                @click="attemptsView = 'attempt'"
              >
                By attempt
              </button>
              <button
                type="button"
                class="view-toggle-btn"
                :aria-pressed="attemptsView === 'session'"
                @click="attemptsView = 'session'"
              >
                By session
              </button>
            </div>
            <slot name="header-actions" panel="attempts" />
          </h2>
          <div class="board-panel-body panel-flush">
            <div v-if="!data.active_attempts.length" class="panel-pad">
              <EmptyState message="No active attempts." />
            </div>
            <SessionSummary
              v-else-if="attemptsView === 'session'"
              :attempts="sortedAttempts"
              :reservations-by-attempt="indexed.reservationsByAttempt"
              :now-ms="leaseClock.calibratedNowMs.value"
              :connection-status="status"
              :reservations-truncated="data.truncation.active_reservations"
            />
            <template v-else>
              <div class="attempt-col-headers" aria-hidden="true">
                <span>Issue</span>
                <span>Session</span>
                <span>Gates</span>
                <span>Lease left</span>
                <span></span>
              </div>
              <ul class="row-list">
                <AttemptRow
                  v-for="attempt in sortedAttempts"
                  :key="attempt.attempt_id"
                  :attempt="attempt"
                  :snapshot-at="data.generated_at"
                  :now-ms="leaseClock.calibratedNowMs.value"
                  :connection-status="status"
                  :gate="indexed.gatesByAttempt.get(attempt.attempt_id) ?? null"
                  :reservations="
                    indexed.reservationsByAttempt.get(attempt.attempt_id) ?? []
                  "
                  :gate-prompt-action="
                    attemptGatePromptsById.get(attempt.attempt_id)?.descriptor ??
                    null
                  "
                  :expanded="Boolean(expandedAttempts[attempt.attempt_id])"
                  @toggle="toggleAttempt(attempt.attempt_id)"
                />
              </ul>
            </template>
            <div
              v-if="
                data.truncation.active_attempts ||
                data.truncation.active_reservations
              "
              class="panel-pad notices"
            >
              <TruncationNotice
                :truncated="data.truncation.active_attempts"
                :limit="100"
                noun="active attempts"
              />
              <TruncationNotice
                :truncated="data.truncation.active_reservations"
                :limit="100"
                noun="active reservations"
              />
            </div>
          </div>
        </section>

        <EntryPoints :board="data" :status="status" />

        <section class="board-panel">
          <h2 tabindex="-1">
            <svg
              class="icon blocked-icon"
              viewBox="0 0 24 24"
              aria-hidden="true"
            >
              <circle cx="12" cy="12" r="9" />
              <path d="m6 18 12-12" />
            </svg>
            Blocked issues
            <small>{{
              countLabel(
                data.blocked_issues.length,
                data.truncation.blocked_issues,
              )
            }}</small
            ><slot name="header-actions" panel="blockers" />
          </h2>
          <div class="board-panel-body panel-flush">
            <div v-if="!data.blocked_issues.length" class="panel-pad">
              <EmptyState message="No blocked issues." />
            </div>
            <ul v-else class="row-list">
              <BlockerRow
                v-for="issue in data.blocked_issues"
                :key="String(issue.id)"
                :id="String(issue.id)"
                :display-id="
                  typeof issue.display_id === 'string' ? issue.display_id : null
                "
                :title="String(issue.title ?? '')"
                :effective-status="
                  String(issue.effective_status ?? issue.status ?? '')
                "
                :blocked-reason="
                  typeof issue.blocked_reason === 'string'
                    ? issue.blocked_reason
                    : null
                "
                :unresolved-blocker-count="
                  Number(issue.unresolved_blocker_count ?? 0)
                "
                :incoming-blockers="
                  indexed.incomingBlockersByIssue.get(String(issue.id)) ?? []
                "
                :graph-truncated="data.planning_graph.truncated"
                :prompt-action="
                  blockerPromptsById.get(String(issue.id))?.descriptor ?? null
                "
                :prompt-unavailable-reason="
                  blockerPromptsById.get(String(issue.id))?.unavailableReason ??
                  null
                "
              />
            </ul>
            <div
              v-if="data.truncation.blocked_issues"
              class="panel-pad notices"
            >
              <TruncationNotice
                :truncated="data.truncation.blocked_issues"
                :limit="100"
                noun="blocked issues"
              />
            </div>
          </div>
        </section>

        <section class="board-panel" @focusin="onReviewsFocusIn">
          <h2 ref="reviewsHeading" tabindex="-1">
            <svg
              class="icon review-icon"
              viewBox="0 0 24 24"
              aria-hidden="true"
            >
              <path d="M2 12s3-7 10-7 10 7 10 7-3 7-10 7S2 12 2 12Z" />
              <circle cx="12" cy="12" r="3" />
            </svg>
            Review requests
            <small>{{
              countLabel(
                data.review_requests.length,
                data.truncation.review_requests,
              )
            }}</small
            ><div
              v-if="data.review_requests.length"
              class="view-toggle"
              role="group"
              aria-label="Review requests order"
            >
              <button
                type="button"
                class="view-toggle-btn"
                :aria-pressed="reviewsSort === 'oldest'"
                @click="reviewsSort = 'oldest'"
              >
                Oldest first
              </button>
              <button
                type="button"
                class="view-toggle-btn"
                :aria-pressed="reviewsSort === 'newest'"
                @click="reviewsSort = 'newest'"
              >
                Newest first
              </button>
            </div>
            <slot name="header-actions" panel="reviews" />
          </h2>
          <div class="board-panel-body panel-flush">
            <div v-if="!data.review_requests.length" class="panel-pad">
              <EmptyState message="No open review requests." />
            </div>
            <ul v-else class="row-list">
              <ReviewRow
                v-for="review in sortedReviews"
                :key="review.id"
                :review="review"
                :snapshot-at="data.generated_at"
                :expanded="Boolean(expandedReviews[review.id])"
                :prompt-action="
                  reviewPromptsById.get(review.id)?.descriptor ?? null
                "
                :prompt-unavailable-reason="
                  reviewPromptsById.get(review.id)?.unavailableReason ?? null
                "
                @toggle="toggleReview(review.id)"
              />
            </ul>
            <div
              v-if="data.truncation.review_requests"
              class="panel-pad notices"
            >
              <TruncationNotice
                :truncated="data.truncation.review_requests"
                :limit="100"
                noun="review requests"
              />
              <p v-if="reviewsSort === 'oldest'">
                Oldest-first ordering applies to the displayed bounded window.
              </p>
            </div>
          </div>
        </section>

        <details
          class="board-panel resource-lookup-details"
          :open="resourceLookupOpen"
          data-resource-lookup-details
          @toggle="onResourceLookupToggle"
        >
          <summary class="resource-lookup-summary">
            <svg class="icon" viewBox="0 0 24 24" aria-hidden="true">
              <path d="M3 6h7l2 2h9v10H3z" />
            </svg>
            <template v-if="data.active_reservations.length === 0">
              Resource lookup — No active reservations
            </template>
            <template v-else>
              Resource lookup
              <small>{{
                countLabel(
                  data.active_reservations.length,
                  data.truncation.active_reservations,
                )
              }}</small>
            </template>
            <slot name="header-actions" panel="resources" />
          </summary>
          <div class="board-panel-body">
            <ResourceLookup
              :reservations="data.active_reservations"
              :attempts="data.active_attempts"
              :now-ms="leaseClock.calibratedNowMs.value"
              :connection-status="status"
              :reservations-truncated="data.truncation.active_reservations"
              :attempts-truncated="data.truncation.active_attempts"
            />
          </div>
        </details>

        <section v-if="indexed.unlistedGroups.length" class="board-panel">
          <h2 tabindex="-1">
            Unlisted reservation holders
            <small>{{ indexed.unlistedGroups.length }}</small
            ><slot name="header-actions" panel="unlisted" />
          </h2>
          <div class="board-panel-body">
            <ul class="unlisted-list">
              <li
                v-for="group in indexed.unlistedGroups"
                :key="group.attemptId"
                class="unlisted-group"
              >
                <div class="unlisted-head">
                  <IssueLink
                    :display-id="group.issueDisplayId"
                    :id="group.issueId"
                  />
                  <code class="mono break-all">{{ group.attemptId }}</code>
                </div>
                <ul class="unlisted-res">
                  <li v-for="res in group.items" :key="res.id">
                    <span class="res-kind">{{ res.kind }}</span>
                    <code class="mono break-all">{{ res.display_value }}</code>
                  </li>
                </ul>
              </li>
            </ul>
          </div>
        </section>
      </div>
      <section class="board-panel overview-preview">
        <h2 tabindex="-1">
          <svg class="icon" viewBox="0 0 24 24" aria-hidden="true">
            <rect x="9" y="2" width="6" height="6" rx="1" />
            <rect x="2" y="16" width="6" height="6" rx="1" />
            <rect x="16" y="16" width="6" height="6" rx="1" />
            <path d="M12 8v4m-7 4v-4h14v4" />
          </svg>
          Planning graph <slot name="header-actions" panel="graph" />
        </h2>
        <div class="board-panel-body preview-body">
          <GraphCanvas mode="preview" :graph="normalizedGraph" />
          <div class="preview-numbers">
            <span
              >Nodes shown:
              <b
                >{{ selectPreviewGraph(normalizedGraph).nodes.length }} of
                {{ normalizedGraph.summary.nodeCount }}</b
              ></span
            ><span
              >Entry points:
              <b>{{ normalizedGraph.summary.entryPointCount }}</b></span
            ><span
              >Blocking issues:
              <b>{{ normalizedGraph.summary.blockingNodeCount }}</b></span
            >
          </div>
          <a href="/#graph" class="open-full-graph">Open graph →</a>
        </div>
      </section>
    </div>
  </div>
</template>

<style scoped>
.overview-page {
  display: grid;
  gap: var(--s5);
  padding-bottom: var(--s8);
}
.running-icon {
  color: var(--running);
}
.blocked-icon {
  color: var(--blocked);
}
.review-icon {
  color: var(--review);
}
.overview-stack {
  display: grid;
  gap: var(--s4);
  align-content: start;
  min-width: 0;
}
.overview-preview {
  align-self: start;
}
.preview-body {
  padding: 0;
}
.preview-body .open-full-graph {
  margin: 0 var(--s5) var(--s5);
}
.preview-body :deep(.graph-svg) {
  margin: auto;
  max-width: 100%;
  height: auto;
}
.preview-numbers {
  display: flex;
  justify-content: space-around;
  gap: var(--s2);
  padding: var(--s4) 0;
  font: var(--small);
  color: var(--muted);
}
.preview-numbers b {
  display: block;
  color: var(--ink);
}
.open-full-graph {
  display: block;
  text-align: center;
  border: 1px solid var(--line);
  border-radius: var(--control);
  padding: var(--s2);
}
.overview-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: var(--s2);
}
.overview-header > div {
  display: contents;
}
@media (max-width: 720px) {
  .overview-header {
    flex-direction: column;
    align-items: flex-start;
  }
}
.overview-header h1 {
  margin: 0;
  font: var(--title);
  color: var(--ink);
}
.overview-timestamps {
  display: flex;
  align-items: center;
  gap: 6px;
  margin: var(--s1) 0 0;
  font: var(--small);
  color: var(--muted);
}
.stale-banner {
  margin: 0;
  padding: var(--s2) var(--s3);
  border: 1px solid var(--blocked);
  border-radius: var(--control);
  background: color-mix(in srgb, var(--blocked) 10%, var(--panel));
  font: var(--small);
  color: var(--ink);
}
.mono {
  font: var(--code);
}
.break-all {
  word-break: break-all;
}
.panel-flush {
  padding: 0;
}
.panel-pad {
  padding: var(--s4) var(--s5);
}
.notices {
  border-top: 1px solid var(--line);
  display: grid;
  gap: var(--s1);
  font: var(--small);
  color: var(--muted);
}
.notices :deep(p) {
  margin: 0;
}
.row-list {
  margin: 0;
  padding: 0;
}
.resource-lookup-details {
  overflow: hidden;
}
.resource-lookup-summary {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2);
  padding: var(--s3) var(--s4);
  font: var(--section);
  font-weight: 620;
  color: var(--ink);
  cursor: pointer;
  list-style: none;
}
.resource-lookup-summary::-webkit-details-marker {
  display: none;
}
.resource-lookup-summary::after {
  content: "▾";
  margin-left: auto;
  color: var(--muted);
  font-size: 13px;
}
.resource-lookup-details[open] > .resource-lookup-summary {
  border-bottom: 1px solid var(--line);
}
.resource-lookup-details[open] > .resource-lookup-summary::after {
  content: "▴";
}
.resource-lookup-summary small {
  font: var(--small);
  color: var(--muted);
  font-weight: 500;
}
.resource-lookup-summary:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: -2px;
}
.view-toggle {
  margin-left: auto;
  display: inline-flex;
  gap: 2px;
  padding: 2px;
  background: var(--subtle);
  border: 1px solid var(--line);
  border-radius: var(--control);
}
.view-toggle-btn {
  padding: 3px 8px;
  border: 0;
  border-radius: calc(var(--control) - 2px);
  background: transparent;
  color: var(--muted);
  font: var(--small);
  font-weight: 500;
  cursor: pointer;
  white-space: nowrap;
}
.view-toggle-btn[aria-pressed="true"] {
  background: var(--panel);
  color: var(--ink);
  box-shadow: var(--shadow);
}
.attempt-col-headers {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 128px 104px 96px 32px;
  gap: var(--s3);
  padding: var(--s2) var(--s4);
  font: var(--small);
  color: var(--muted);
  border-bottom: 1px solid var(--line);
  background: var(--subtle);
}
.unlisted-list {
  margin: 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: var(--s3);
}
.unlisted-group {
  display: grid;
  gap: var(--s1);
}
.unlisted-head {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s2);
  font: var(--small);
}
.unlisted-res {
  margin: 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: 2px;
  font: var(--small);
}
.res-kind {
  color: var(--muted);
  margin-right: var(--s2);
}
.graph-summary {
  margin: 0 0 var(--s3);
  font: var(--small);
  color: var(--muted);
}
.preview-header-row {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: baseline;
  gap: var(--s2);
  margin-bottom: var(--s3);
}
.preview-header-row .graph-summary {
  margin: 0;
}
.open-full-graph {
  font: var(--small);
  font-weight: 500;
}
.graph-node-list {
  margin: 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: var(--s2);
}
.graph-node-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2) var(--s3);
  overflow-wrap: anywhere;
}
.graph-node-title {
  color: var(--ink);
}
@media (max-width: 720px) {
  .attempt-col-headers {
    display: none;
  }
}
@media (max-width: 480px) {
  .view-toggle {
    margin-left: 0;
  }
}
</style>
