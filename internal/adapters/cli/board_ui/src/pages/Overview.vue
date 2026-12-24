<script setup lang="ts">
import { computed, nextTick, ref, watch } from "vue";
import type { BoardDTO } from "../api/decoders";
import type { LiveResourceStatus } from "../composables/useLiveResource";
import { normalizeBoardGraph } from "../graph/layout";
import GraphCanvas from "../components/GraphCanvas.vue";
import StatusCounts from "../components/StatusCounts.vue";
import AttemptRow from "../components/AttemptRow.vue";
import BlockerRow, { type IncomingBlocker } from "../components/BlockerRow.vue";
import ReviewRow from "../components/ReviewRow.vue";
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

const expandedAttempts = ref<Record<string, boolean>>({});
const expandedReviews = ref<Record<string, boolean>>({});
const focusedAttemptId = ref<string | null>(null);
const focusedReviewId = ref<string | null>(null);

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
  const reservationsByAttempt = new Map<string, BoardDTO["active_reservations"]>();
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

  const nodeLabelById = new Map<string, string>();
  for (const node of props.data.planning_graph.nodes) {
    const id = String(node.id ?? "");
    const displayId =
      typeof node.display_id === "string" && node.display_id.trim()
        ? node.display_id.trim()
        : id;
    if (id) nodeLabelById.set(id, displayId);
  }

  const incomingBlockersByIssue = new Map<string, IncomingBlocker[]>();
  for (const edge of props.data.planning_graph.edges) {
    if (edge.type !== "blocks") continue;
    let list = incomingBlockersByIssue.get(edge.target_issue_id);
    if (!list) {
      list = [];
      incomingBlockersByIssue.set(edge.target_issue_id, list);
    }
    list.push({
      id: edge.source_issue_id,
      displayId: nodeLabelById.get(edge.source_issue_id) ?? edge.source_issue_id,
    });
  }

  return {
    gatesByAttempt,
    reservationsByAttempt,
    unlistedGroups,
    incomingBlockersByIssue,
  };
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
      focusedAttemptId.value !== null && !attemptIds.has(focusedAttemptId.value);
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
        <h1>{{ active === "graph" ? "Planning graph" : "Rhizome status board" }}</h1>
        <p class="overview-timestamps">
          Snapshot generated: <span class="mono">{{ generatedUTC }}</span>
          <template v-if="lastSyncUTC">
            · Last sync: <span class="mono">{{ lastSyncUTC }}</span>
          </template>
        </p>
      </div>
      <p v-if="status === 'stale'" class="stale-banner" role="status">
        Data may be stale. Showing last good snapshot<template v-if="lastSyncUTC">
          from {{ lastSyncUTC }}
        </template>.
      </p>
    </header>

    <template v-if="active === 'graph'">
      <section class="board-panel">
        <h2 tabindex="-1">
          Planning graph
          <small>{{ data.planning_graph.summary.node_count }}</small>
        </h2>
        <div class="board-panel-body">
          <p class="graph-summary">
            {{ data.planning_graph.summary.node_count }} nodes,
            {{ data.planning_graph.summary.edge_count }} edges,
            {{ data.planning_graph.summary.entry_point_count }} entry points,
            {{ data.planning_graph.summary.blocking_node_count }} blocking nodes.
          </p>
          <EmptyState
            v-if="!data.planning_graph.nodes.length"
            message="No issues yet."
          />
          <ul v-else class="graph-node-list">
            <li
              v-for="node in data.planning_graph.nodes"
              :key="String(node.id)"
              class="graph-node-row"
            >
              <IssueLink
                :display-id="typeof node.display_id === 'string' ? node.display_id : null"
                :id="String(node.id)"
              />
              <StatusLabel :status="String(node.effective_status ?? node.status ?? '')" />
              <span class="graph-node-title">{{ String(node.title ?? "") }}</span>
            </li>
          </ul>
          <TruncationNotice
            :truncated="data.planning_graph.truncated"
            :limit="data.planning_graph.retained_node_count || 100"
            noun="graph nodes"
          />
        </div>
      </section>
    </template>

    <template v-else>
      <StatusCounts :counts="data.status_counts" />

      <section class="board-panel" @focusin="onAttemptsFocusIn">
        <h2 ref="attemptsHeading" tabindex="-1">
          Active (leased) attempts
          <small>{{ countLabel(data.active_attempts.length, data.truncation.active_attempts) }}</small>
        </h2>
        <div class="board-panel-body panel-flush">
          <div v-if="!data.active_attempts.length" class="panel-pad">
            <EmptyState message="No active attempts." />
          </div>
          <template v-else>
            <div class="attempt-col-headers" aria-hidden="true">
              <span>Issue</span>
              <span>Session</span>
              <span>Gates</span>
              <span>Lease expires</span>
              <span></span>
            </div>
            <ul class="row-list">
              <AttemptRow
                v-for="attempt in data.active_attempts"
                :key="attempt.attempt_id"
                :attempt="attempt"
                :gate="indexed.gatesByAttempt.get(attempt.attempt_id) ?? null"
                :reservations="indexed.reservationsByAttempt.get(attempt.attempt_id) ?? []"
                :expanded="Boolean(expandedAttempts[attempt.attempt_id])"
                @toggle="toggleAttempt(attempt.attempt_id)"
              />
            </ul>
          </template>
          <div
            v-if="data.truncation.active_attempts || data.truncation.active_reservations"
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

      <section v-if="indexed.unlistedGroups.length" class="board-panel">
        <h2 tabindex="-1">
          Unlisted reservation holders
          <small>{{ indexed.unlistedGroups.length }}</small>
        </h2>
        <div class="board-panel-body">
          <ul class="unlisted-list">
            <li v-for="group in indexed.unlistedGroups" :key="group.attemptId" class="unlisted-group">
              <div class="unlisted-head">
                <IssueLink :display-id="group.issueDisplayId" :id="group.issueId" />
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

      <section class="board-panel">
        <h2 tabindex="-1">
          Blocked issues
          <small>{{ countLabel(data.blocked_issues.length, data.truncation.blocked_issues) }}</small>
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
              :display-id="typeof issue.display_id === 'string' ? issue.display_id : null"
              :title="String(issue.title ?? '')"
              :effective-status="String(issue.effective_status ?? issue.status ?? '')"
              :blocked-reason="typeof issue.blocked_reason === 'string' ? issue.blocked_reason : null"
              :unresolved-blocker-count="Number(issue.unresolved_blocker_count ?? 0)"
              :incoming-blockers="indexed.incomingBlockersByIssue.get(String(issue.id)) ?? []"
            />
          </ul>
          <div v-if="data.truncation.blocked_issues" class="panel-pad notices">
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
          Open review requests
          <small>{{ countLabel(data.review_requests.length, data.truncation.review_requests) }}</small>
        </h2>
        <div class="board-panel-body panel-flush">
          <div v-if="!data.review_requests.length" class="panel-pad">
            <EmptyState message="No open review requests." />
          </div>
          <ul v-else class="row-list">
            <ReviewRow
              v-for="review in data.review_requests"
              :key="review.id"
              :review="review"
              :expanded="Boolean(expandedReviews[review.id])"
              @toggle="toggleReview(review.id)"
            />
          </ul>
          <div v-if="data.truncation.review_requests" class="panel-pad notices">
            <TruncationNotice
              :truncated="data.truncation.review_requests"
              :limit="100"
              noun="review requests"
            />
          </div>
        </div>
      </section>

      <section class="board-panel">
        <h2 tabindex="-1">
          Graph preview
          <small>{{ normalizedGraph.summary.nodeCount }}</small>
        </h2>
        <div class="board-panel-body">
          <div class="preview-header-row">
            <p class="graph-summary">
              {{ normalizedGraph.summary.nodeCount }} nodes,
              {{ normalizedGraph.summary.edgeCount }} edges,
              {{ normalizedGraph.summary.entryPointCount }} entry points.
            </p>
            <a href="/#graph" class="open-full-graph">View all →</a>
          </div>
          <GraphCanvas mode="preview" :graph="normalizedGraph" />
        </div>
      </section>
    </template>
  </div>
</template>

<style scoped>
.overview-page {
  display: grid;
  gap: var(--s5);
  padding-bottom: var(--s8);
}
.overview-header {
  display: grid;
  gap: var(--s2);
}
.overview-header h1 {
  margin: 0;
  font: var(--title);
  color: var(--ink);
}
.overview-timestamps {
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
.attempt-col-headers {
  display: grid;
  grid-template-columns: minmax(0, 2fr) minmax(0, 1fr) minmax(0, 1fr) minmax(0, 1.3fr) 82px;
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
@media (max-width: 900px) {
  .attempt-col-headers {
    display: none;
  }
}
</style>
