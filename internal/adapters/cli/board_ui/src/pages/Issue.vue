<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from "vue";
import type { IssueDTO } from "../api/decoders";
import {
  fetchIssueActivityPage,
  fetchIssueReservationsPage,
} from "../api/history";
import {
  normalizeIssueDetail,
  readBoardReturnContext,
  type BoardReturnContext,
  type NormalizedActivityItem,
  type NormalizedReservation,
} from "../api/issue";
import { useLeaseClock, type LeaseTarget } from "../composables/useLeaseClock";
import type { LiveResourceStatus } from "../composables/useLiveResource";
import { normalizeIssueGraph } from "../graph/layout";
import { selectIssuePromptActions } from "../prompts/selectPromptActions";
import SectionPanel from "../components/SectionPanel.vue";
import StatusLabel from "../components/StatusLabel.vue";
import IssueLink from "../components/IssueLink.vue";
import CopyButton from "../components/CopyButton.vue";
import CopyPromptButton from "../components/CopyPromptButton.vue";
import GateProgress, {
  parseGateHash,
  type ParsedGateHash,
} from "../components/GateProgress.vue";
import ActivityList from "../components/ActivityList.vue";
import ReservationList from "../components/ReservationList.vue";
import GraphCanvas from "../components/GraphCanvas.vue";
import MarkdownProse from "../components/MarkdownProse.vue";

const props = defineProps<{
  data: IssueDTO;
  status: LiveResourceStatus;
  lastSuccess: Date | null;
}>();

const emit = defineEmits<{
  (event: "revalidate"): void;
}>();

const detail = computed(() => normalizeIssueDetail(props.data));
const promptActions = computed(() =>
  selectIssuePromptActions(props.data, props.status),
);
const normalizedIssueGraph = computed(() =>
  normalizeIssueGraph(props.data.Graph),
);
const parentIssue = computed(() => {
  const edge = detail.value.graph.edges.find(
    (item) => item.type === "contains" && item.targetId === detail.value.id,
  );
  const parent =
    edge && detail.value.graph.nodes.find((item) => item.id === edge.sourceId);
  return parent
    ? { id: parent.id, displayId: parent.displayId, title: parent.title }
    : detail.value.rootIssue;
});
const rawLatestAttempt = computed(() => {
  const raw = props.data.LatestAttempt;
  return raw && typeof raw === "object"
    ? (raw as Record<string, unknown>)
    : null;
});

const activeLeaseTargets = computed<LeaseTarget[]>(() => {
  const latest = rawLatestAttempt.value;
  if (!latest) return [];
  const finishedAt = latest.FinishedAt;
  const status = typeof latest.Status === "string" ? latest.Status : "";
  const id = typeof latest.ID === "string" ? latest.ID : "";
  const expiresAt =
    typeof latest.LeaseExpiresAt === "string"
      ? latest.LeaseExpiresAt.trim()
      : "";
  if (finishedAt || status !== "active" || !id || !expiresAt) {
    return [];
  }
  return [{ attempt_id: id, lease_expires_at: expiresAt }];
});

const leaseSnapshotAt = computed(() =>
  props.lastSuccess ? props.lastSuccess.toISOString() : "",
);

const leaseClock = useLeaseClock({
  snapshotAt: () => leaseSnapshotAt.value,
  attempts: () => activeLeaseTargets.value,
  connectionStatus: () => props.status,
  onRevalidate: () => emit("revalidate"),
});

const activeLeaseEval = computed(() => {
  const target = activeLeaseTargets.value[0];
  if (!target) return null;
  return leaseClock.evaluate(target.lease_expires_at);
});

const activeLeaseNote = computed<string | null>(() => {
  const state = activeLeaseEval.value?.state;
  if (state === "warning") return "Expiring";
  if (state === "expired") return "Checking…";
  if (state === "stale") return "Uncertain";
  return null;
});

const returnContext = ref<BoardReturnContext | null>(null);
function syncReturnContext(): void {
  returnContext.value = readBoardReturnContext([
    detail.value.id,
    detail.value.displayId,
  ]);
}
watch(
  () => [detail.value.id, detail.value.displayId] as const,
  () => {
    syncReturnContext();
  },
);
const expandedSections = ref<Record<string, boolean>>({});
const gateTarget = ref<ParsedGateHash | null>(null);

const openReviewFreshness = computed<"fresh" | "stale" | "unknown">(() => {
  const value = detail.value.openReviewState?.targetFreshness;
  if (value === "fresh" || value === "stale" || value === "unknown") {
    return value;
  }
  return "unknown";
});

const openReviewFreshnessLabel = computed(() => {
  if (openReviewFreshness.value === "fresh") return "Fresh";
  if (openReviewFreshness.value === "stale") return "Stale target";
  return "Freshness unknown";
});

const displayDecisions = computed(() => {
  if (detail.value.decisions.length > 0) return detail.value.decisions;
  return detail.value.latestDecision ? [detail.value.latestDecision] : [];
});

// Independent pagination state for activity and reservations (never mutates /api/issues/{id} ETag).
const olderActivity = ref<NormalizedActivityItem[]>([]);
const activityCursor = ref<string | null>(null);
const activityHasMore = ref<boolean>(false);
const activityLoadedExtra = ref(false);
const loadingActivity = ref(false);
const activityError = ref<string | null>(null);

const selectedActivityFilter = ref<string>("all");
const filteredActivity = ref<NormalizedActivityItem[]>([]);
const filteredActivityCursor = ref<string | null>(null);
const filteredActivityHasMore = ref<boolean>(false);
const loadingFilteredActivity = ref(false);
const loadingMoreFilteredActivity = ref(false);
const filteredActivityError = ref<string | null>(null);

const olderReservations = ref<NormalizedReservation[]>([]);
const reservationsCursor = ref<string | null>(null);
const reservationsHasMore = ref<boolean>(false);
const reservationsLoadedExtra = ref(false);
const loadingReservations = ref(false);
const reservationsError = ref<string | null>(null);

let activitySeq = 0;
let filteredActivitySeq = 0;
let reservationsSeq = 0;
let activityAbort: AbortController | null = null;
let filteredActivityAbort: AbortController | null = null;
let lastActivityHead: NormalizedActivityItem[] = [];
let lastReservationsHead: NormalizedReservation[] = [];

function abortActivityRequests(): void {
  if (activityAbort) {
    activityAbort.abort();
    activityAbort = null;
  }
  if (filteredActivityAbort) {
    filteredActivityAbort.abort();
    filteredActivityAbort = null;
  }
}

function resetHistoryPagination(): void {
  abortActivityRequests();
  activitySeq++;
  filteredActivitySeq++;
  reservationsSeq++;
  olderActivity.value = [];
  activityCursor.value =
    typeof props.data.Activity?.NextCursor === "string"
      ? props.data.Activity.NextCursor
      : null;
  activityHasMore.value = Boolean(props.data.Activity?.HasMore);
  activityLoadedExtra.value = false;
  loadingActivity.value = false;
  activityError.value = null;

  selectedActivityFilter.value = "all";
  filteredActivity.value = [];
  filteredActivityCursor.value = null;
  filteredActivityHasMore.value = false;
  loadingFilteredActivity.value = false;
  loadingMoreFilteredActivity.value = false;
  filteredActivityError.value = null;

  olderReservations.value = [];
  reservationsCursor.value = null;
  reservationsHasMore.value = Boolean(props.data.HasMoreReservations);
  reservationsLoadedExtra.value = false;
  loadingReservations.value = false;
  reservationsError.value = null;
  lastActivityHead = [...detail.value.activity];
  lastReservationsHead = [...detail.value.reservations];
}

resetHistoryPagination();

watch(
  () => props.data.Issue.ID,
  (nextId, prevId) => {
    if (nextId !== prevId) {
      resetHistoryPagination();
    }
  },
);

// Preserve any items displaced out of the live 20-item head window so concurrent
// SSE updates never leave a gap between live head and already-loaded older pages.
watch(
  () => detail.value.activity,
  (nextHead) => {
    if (activityLoadedExtra.value && lastActivityHead.length > 0) {
      const nextKeys = new Set(
        nextHead.map((i) => `${i.entityType}::${i.entityId}`),
      );
      const olderKeys = new Set(
        olderActivity.value.map((i) => `${i.entityType}::${i.entityId}`),
      );
      const displaced = lastActivityHead.filter((item) => {
        const k = `${item.entityType}::${item.entityId}`;
        return !nextKeys.has(k) && !olderKeys.has(k);
      });
      if (displaced.length > 0) {
        olderActivity.value = [...displaced, ...olderActivity.value];
      }
    }
    lastActivityHead = [...nextHead];
  },
);

watch(
  () => detail.value.reservations,
  (nextHead) => {
    if (reservationsLoadedExtra.value && lastReservationsHead.length > 0) {
      const nextKeys = new Set(nextHead.map((i) => i.id));
      const olderKeys = new Set(olderReservations.value.map((i) => i.id));
      const displaced = lastReservationsHead.filter(
        (item) => !nextKeys.has(item.id) && !olderKeys.has(item.id),
      );
      if (displaced.length > 0) {
        olderReservations.value = [...displaced, ...olderReservations.value];
      }
    }
    lastReservationsHead = [...nextHead];
  },
);

const mergedActivity = computed<NormalizedActivityItem[]>(() => {
  const seen = new Set<string>();
  const merged: NormalizedActivityItem[] = [];
  for (const item of detail.value.activity) {
    const idKey = `${item.entityType}::${item.entityId}`;
    if (seen.has(idKey)) continue;
    seen.add(idKey);
    merged.push(item);
  }
  for (const item of olderActivity.value) {
    const idKey = `${item.entityType}::${item.entityId}`;
    if (seen.has(idKey)) continue;
    seen.add(idKey);
    merged.push(item);
  }
  return merged;
});

const displayedActivity = computed<NormalizedActivityItem[]>(() =>
  selectedActivityFilter.value === "all"
    ? mergedActivity.value
    : filteredActivity.value,
);

const effectiveActivityHasMore = computed(() =>
  selectedActivityFilter.value === "all"
    ? activityLoadedExtra.value
      ? activityHasMore.value
      : Boolean(detail.value.hasMoreActivity)
    : filteredActivityHasMore.value,
);

const effectiveActivityLoading = computed(() =>
  selectedActivityFilter.value === "all"
    ? false
    : loadingFilteredActivity.value,
);

const effectiveActivityLoadingMore = computed(() =>
  selectedActivityFilter.value === "all"
    ? loadingActivity.value
    : loadingMoreFilteredActivity.value,
);

const effectiveActivityError = computed(() =>
  selectedActivityFilter.value === "all"
    ? activityError.value
    : filteredActivityError.value,
);

const mergedReservations = computed<NormalizedReservation[]>(() => {
  const seen = new Set<string>();
  const merged: NormalizedReservation[] = [];
  for (const item of detail.value.reservations) {
    if (seen.has(item.id)) continue;
    seen.add(item.id);
    merged.push(item);
  }
  for (const item of olderReservations.value) {
    if (seen.has(item.id)) continue;
    seen.add(item.id);
    merged.push(item);
  }
  return merged;
});

const effectiveReservationsHasMore = computed(() =>
  reservationsLoadedExtra.value
    ? reservationsHasMore.value
    : Boolean(detail.value.hasMoreReservations),
);

async function fetchFilteredActivity(options: { cursor: string | null }): Promise<void> {
  const entityType = selectedActivityFilter.value;
  if (entityType === "all") return;
  if (options.cursor && loadingMoreFilteredActivity.value) return;

  if (filteredActivityAbort) {
    filteredActivityAbort.abort();
  }
  const controller = new AbortController();
  filteredActivityAbort = controller;
  const seq = ++filteredActivitySeq;
  const scrollY = window.scrollY;

  if (options.cursor) {
    loadingMoreFilteredActivity.value = true;
  } else {
    loadingFilteredActivity.value = true;
  }
  filteredActivityError.value = null;

  try {
    const page = await fetchIssueActivityPage(
      detail.value.id,
      {
        cursor: options.cursor,
        limit: 20,
        entityTypes: [entityType],
      },
      controller.signal,
    );
    if (seq !== filteredActivitySeq) return;
    if (!options.cursor) {
      filteredActivity.value = page.items;
    } else {
      const seen = new Set(
        filteredActivity.value.map((i) => `${i.entityType}::${i.entityId}`),
      );
      for (const item of page.items) {
        const k = `${item.entityType}::${item.entityId}`;
        if (!seen.has(k)) {
          seen.add(k);
          filteredActivity.value.push(item);
        }
      }
      requestAnimationFrame(() => window.scrollTo(window.scrollX, scrollY));
    }
    filteredActivityCursor.value = page.nextCursor;
    filteredActivityHasMore.value = page.hasMore;
  } catch (err) {
    if (seq !== filteredActivitySeq) return;
    if (err instanceof DOMException && err.name === "AbortError") return;
    filteredActivityError.value =
      err instanceof Error && err.message.trim()
        ? err.message.trim()
        : "Failed to load activity.";
  } finally {
    if (seq === filteredActivitySeq) {
      loadingFilteredActivity.value = false;
      loadingMoreFilteredActivity.value = false;
      if (filteredActivityAbort === controller) {
        filteredActivityAbort = null;
      }
    }
  }
}

function handleActivityFilterChange(nextFilter: string): void {
  const normalized = nextFilter.trim() || "all";
  if (normalized === selectedActivityFilter.value && normalized === "all") {
    return;
  }
  if (filteredActivityAbort) {
    filteredActivityAbort.abort();
    filteredActivityAbort = null;
  }
  filteredActivitySeq++;
  loadingFilteredActivity.value = false;
  loadingMoreFilteredActivity.value = false;
  filteredActivityError.value = null;
  filteredActivity.value = [];
  filteredActivityCursor.value = null;
  filteredActivityHasMore.value = false;
  selectedActivityFilter.value = normalized;
  if (normalized !== "all") {
    void fetchFilteredActivity({ cursor: null });
  }
}

function retryActivity(): void {
  if (selectedActivityFilter.value === "all") {
    void loadOlderActivity();
    return;
  }
  void fetchFilteredActivity({
    cursor:
      filteredActivity.value.length > 0 ? filteredActivityCursor.value : null,
  });
}

async function loadOlderActivity(): Promise<void> {
  if (selectedActivityFilter.value !== "all") {
    if (!filteredActivityCursor.value) return;
    await fetchFilteredActivity({ cursor: filteredActivityCursor.value });
    return;
  }
  if (loadingActivity.value) return;
  const cursor = activityLoadedExtra.value
    ? activityCursor.value
    : typeof props.data.Activity?.NextCursor === "string"
      ? props.data.Activity.NextCursor
      : null;
  if (!cursor && activityLoadedExtra.value) return;

  if (activityAbort) {
    activityAbort.abort();
  }
  const controller = new AbortController();
  activityAbort = controller;
  const seq = ++activitySeq;
  const scrollY = window.scrollY;
  loadingActivity.value = true;
  activityError.value = null;
  try {
    const page = await fetchIssueActivityPage(
      detail.value.id,
      {
        cursor,
        limit: cursor ? 20 : 40,
      },
      controller.signal,
    );
    if (seq !== activitySeq) return;
    const seen = new Set(
      olderActivity.value.map((i) => `${i.entityType}::${i.entityId}`),
    );
    for (const item of page.items) {
      const k = `${item.entityType}::${item.entityId}`;
      if (!seen.has(k)) {
        seen.add(k);
        olderActivity.value.push(item);
      }
    }
    activityCursor.value = page.nextCursor;
    activityHasMore.value = page.hasMore;
    activityLoadedExtra.value = true;
    requestAnimationFrame(() => window.scrollTo(window.scrollX, scrollY));
  } catch (err) {
    if (seq !== activitySeq) return;
    if (err instanceof DOMException && err.name === "AbortError") return;
    activityError.value =
      err instanceof Error && err.message.trim()
        ? err.message.trim()
        : "Failed to load older activity.";
  } finally {
    if (seq === activitySeq) {
      loadingActivity.value = false;
      if (activityAbort === controller) {
        activityAbort = null;
      }
    }
  }
}

async function loadOlderReservations(): Promise<void> {
  if (loadingReservations.value) return;
  const cursor = reservationsLoadedExtra.value ? reservationsCursor.value : null;
  if (!cursor && reservationsLoadedExtra.value) return;

  const seq = ++reservationsSeq;
  const scrollY = window.scrollY;
  loadingReservations.value = true;
  reservationsError.value = null;
  try {
    const page = await fetchIssueReservationsPage(detail.value.id, {
      cursor,
      limit: cursor ? 20 : 40,
    });
    if (seq !== reservationsSeq) return;
    const seen = new Set(olderReservations.value.map((i) => i.id));
    for (const item of page.items) {
      if (!seen.has(item.id)) {
        seen.add(item.id);
        olderReservations.value.push(item);
      }
    }
    reservationsCursor.value = page.nextCursor;
    reservationsHasMore.value = page.hasMore;
    reservationsLoadedExtra.value = true;
    requestAnimationFrame(() => window.scrollTo(window.scrollX, scrollY));
  } catch (err) {
    if (seq !== reservationsSeq) return;
    reservationsError.value =
      err instanceof Error && err.message.trim()
        ? err.message.trim()
        : "Failed to load older reservations.";
  } finally {
    if (seq === reservationsSeq) {
      loadingReservations.value = false;
    }
  }
}

function syncGateTargetFromHash() {
  gateTarget.value =
    typeof window !== "undefined" ? parseGateHash(window.location.hash) : null;
}

onMounted(() => {
  syncReturnContext();
  syncGateTargetFromHash();
  window.addEventListener("hashchange", syncGateTargetFromHash);
});

onUnmounted(() => {
  abortActivityRequests();
  window.removeEventListener("hashchange", syncGateTargetFromHash);
});

function handleReturnClick(event: MouseEvent) {
  if (!returnContext.value) return;
  if (
    event.button !== 0 ||
    event.metaKey ||
    event.ctrlKey ||
    event.shiftKey ||
    event.altKey
  ) {
    return;
  }
  if (
    returnContext.value.path.startsWith("/search") &&
    window.history.length > 1 &&
    document.referrer
  ) {
    try {
      const ref = new URL(document.referrer);
      if (
        ref.origin === window.location.origin &&
        `${ref.pathname}${ref.search}` === returnContext.value.path
      ) {
        event.preventDefault();
        window.history.back();
      }
    } catch {
      // Fall through to normal href navigation.
    }
  }
}

function isExpanded(key: string): boolean {
  return expandedSections.value[key] ?? false;
}

function setExpanded(key: string, event: Event) {
  expandedSections.value[key] = (event.target as HTMLDetailsElement).open;
}
</script>

<template>
  <div class="issue-page">
    <nav class="issue-nav" aria-label="Issue navigation">
      <a
        v-if="returnContext"
        :href="returnContext.path"
        class="back-link"
        data-return-link
        @click="handleReturnClick"
      >
        ← {{ returnContext.label }}
      </a>
      <a v-else href="/" class="back-link">← Overview</a>
    </nav>

    <div
      v-if="status === 'unavailable'"
      class="unavailable-banner"
      role="alert"
    >
      <strong>Issue unavailable.</strong>
      This issue could not be found (404). It may have been removed.
    </div>

    <div class="crumb">
      <template v-if="parentIssue"
        ><a
          :href="`/issues/${encodeURIComponent(parentIssue.displayId || parentIssue.id)}`"
          >{{ parentIssue.title }}</a
        >
        › </template
      >{{ detail.identifier }}
    </div>
    <header class="issue-header">
      <div class="issue-title-group">
        <h1>{{ detail.title }}</h1>
        <div class="issue-status-row">
          <StatusLabel :status="detail.effectiveStatus" />
          <span v-if="detail.archivedAt" class="archived-badge"> Archived </span>
        </div>
      </div>
      <div class="issue-actions-col">
        <div class="issue-actions">
          <CopyPromptButton
            :descriptors="promptActions.descriptors"
            :disabled-reason="promptActions.unavailableReason ?? undefined"
          />
          <CopyButton
            v-if="promptActions.copyIssueId"
            :text="promptActions.copyIssueId"
            label="Copy issue ID"
            :target-key="detail.id"
          />
          <CopyButton
            v-if="promptActions.copyIssueLink"
            :text="promptActions.copyIssueLink"
            label="Copy issue link"
            :target-key="detail.id"
          />
          <slot name="header-actions" />
        </div>
        <p
          v-if="promptActions.unavailableReason"
          class="issue-action-note"
          data-prompt-unavailable-reason
        >
          {{ promptActions.unavailableReason }}
        </p>
      </div>
    </header>

    <div class="board-columns">
      <div class="issue-main-col">
        <section
          v-if="detail.description || detail.acceptanceCriteria"
          class="board-panel prose"
        >
          <template
            v-for="[heading, value] in [
              ['Description', detail.description],
              ['Acceptance criteria', detail.acceptanceCriteria],
            ]"
            :key="heading"
          >
            <template v-if="value"
              ><h2>{{ heading }}</h2>
              <MarkdownProse :content="value" /></template
            >
          </template>
        </section>

        <SectionPanel v-if="detail.blockedReason" title="Blocked reason">
          <MarkdownProse :content="detail.blockedReason" class="blocked-text" />
        </SectionPanel>

        <SectionPanel
          title="Workflow gates"
          :count="`${detail.gates.satisfiedCount}/${detail.gates.requirementCount}`"
        >
          <GateProgress :gates="detail.gates" :target="gateTarget" />
        </SectionPanel>

        <SectionPanel
          title="Recent activity"
          :count="displayedActivity.length"
          class="activity-panel"
        >
          <ActivityList
            :items="displayedActivity"
            :has-more="effectiveActivityHasMore"
            :can-load-more="true"
            :loading="effectiveActivityLoading"
            :loading-more="effectiveActivityLoadingMore"
            :load-more-error="effectiveActivityError"
            :show-filters="true"
            :active-filter="selectedActivityFilter"
            @load-more="loadOlderActivity"
            @filter-change="handleActivityFilterChange"
            @retry="retryActivity"
          />
        </SectionPanel>
      </div>

      <div class="issue-side-col">
        <SectionPanel title="Properties" class="properties-panel">
          <dl class="detail-meta">
            <dt>Effective status</dt>
            <dd><StatusLabel :status="detail.effectiveStatus" /></dd>
            <dt>Stored status</dt>
            <dd><StatusLabel :status="detail.storedStatus" /></dd>
            <dt>Type</dt>
            <dd class="capitalize">{{ detail.type }}</dd>
            <dt>Priority</dt>
            <dd class="capitalize">{{ detail.priority }}</dd>
            <dt>Version</dt>
            <dd>v{{ detail.version }}</dd>
            <dt>Created</dt>
            <dd>{{ detail.createdAt }}</dd>
            <dt>Updated</dt>
            <dd>{{ detail.updatedAt }}</dd>
            <template v-if="detail.closedAt">
              <dt>Closed</dt>
              <dd>{{ detail.closedAt }}</dd>
            </template>
            <template v-if="detail.archivedAt">
              <dt>Archived</dt>
              <dd>{{ detail.archivedAt }}</dd>
            </template>
            <template v-if="detail.labels.length"
              ><dt>Labels</dt>
              <dd class="issue-labels">
                <span
                  v-for="label in detail.labels"
                  :key="label"
                  class="label-chip"
                  >{{ label }}</span
                >
              </dd></template
            >
          </dl>
        </SectionPanel>

        <SectionPanel
          v-if="detail.latestAttempt"
          :title="
            detail.latestAttempt.finishedAt
              ? 'Latest attempt'
              : 'Active attempt'
          "
        >
          <dl class="detail-meta">
            <dt>Session</dt>
            <dd>{{ detail.latestAttempt.agentLabel || "Unnamed session" }}</dd>
            <template v-if="activeLeaseEval">
              <dt>Lease left</dt>
              <dd :data-lease-state="activeLeaseEval.state">
                <time
                  v-if="activeLeaseEval.state !== 'unavailable'"
                  class="mono"
                  :class="{
                    warning: activeLeaseEval.state === 'warning',
                    expired: activeLeaseEval.state === 'expired',
                    'stale-lease': activeLeaseEval.state === 'stale',
                  }"
                  :datetime="activeLeaseTargets[0]!.lease_expires_at"
                  :title="`Expires ${detail.latestAttempt.leaseExpiresAt}`"
                  >{{ activeLeaseEval.formatted }}</time
                >
                <span v-else class="mono">Unavailable</span>
                <span
                  v-if="activeLeaseNote"
                  class="lease-note"
                  :class="{
                    warning: activeLeaseEval.state === 'warning',
                    expired: activeLeaseEval.state === 'expired',
                    'stale-lease': activeLeaseEval.state === 'stale',
                  }"
                  >{{ activeLeaseNote }}</span
                >
              </dd>
            </template>
            <template
              v-if="
                detail.reservations.some((item) => item.status === 'active')
              "
              ><dt>Reservation</dt>
              <dd>
                <code>{{
                  detail.reservations.find((item) => item.status === "active")
                    ?.displayValue
                }}</code>
              </dd></template
            >
          </dl>
          <details class="technical">
            <summary>Technical details</summary>
            <dl class="detail-meta">
              <dt>ID</dt>
              <dd>
                <code>{{ detail.latestAttempt.id }}</code>
              </dd>
              <dt>Kind</dt>
              <dd>{{ detail.latestAttempt.kind }}</dd>
              <dt>Status</dt>
              <dd>{{ detail.latestAttempt.status }}</dd>
              <dt>Started</dt>
              <dd>{{ detail.latestAttempt.startedAt }}</dd>
              <dt>Lease expires</dt>
              <dd>{{ detail.latestAttempt.leaseExpiresAt }}</dd>
              <template v-if="detail.latestAttempt.finishedAt"
                ><dt>Finished</dt>
                <dd>{{ detail.latestAttempt.finishedAt }}</dd></template
              >
            </dl>
          </details>
          <p
            v-if="detail.latestAttempt.resultSummary"
            class="pre-text attempt-summary"
          >
            {{ detail.latestAttempt.resultSummary }}
          </p>
        </SectionPanel>

        <SectionPanel
          v-if="
            detail.graph.edges.some(
              (edge) =>
                edge.sourceId === detail.id || edge.targetId === detail.id,
            )
          "
          title="Dependencies"
        >
          <ul class="dependency-list">
            <li
              v-for="(edge, index) in detail.graph.edges.filter(
                (edge) =>
                  edge.sourceId === detail.id || edge.targetId === detail.id,
              )"
              :key="index"
            >
              {{
                edge.type === "blocks"
                  ? edge.sourceId === detail.id
                    ? "Blocks"
                    : "Blocked by"
                  : edge.type === "contains"
                    ? edge.targetId === detail.id
                      ? "Parent"
                      : "Child"
                    : edge.type
              }}
              <IssueLink
                :id="
                  edge.sourceId === detail.id ? edge.targetId : edge.sourceId
                "
                :display-id="
                  edge.sourceId === detail.id
                    ? edge.targetLabel
                    : edge.sourceLabel
                "
              />
            </li>
          </ul>
        </SectionPanel>
        <SectionPanel v-if="detail.openReview" title="Open review">
          <div class="open-review-head">
            <span
              class="freshness-badge"
              :class="`freshness-${openReviewFreshness}`"
              :data-open-review-freshness="openReviewFreshness"
              >{{ openReviewFreshnessLabel }}</span
            >
            <span class="review-target-meta"
              >v{{ detail.openReview.targetIssueVersion }}</span
            >
            <code
              v-if="detail.openReview.targetEventId !== null"
              class="review-target-event"
              >#{{ detail.openReview.targetEventId }}</code
            >
          </div>
          <dl class="detail-meta">
            <dt>ID</dt>
            <dd>
              <code>{{ detail.openReview.id }}</code>
            </dd>
            <dt>Status</dt>
            <dd>{{ detail.openReview.status }}</dd>
            <dt>Target version</dt>
            <dd>v{{ detail.openReview.targetIssueVersion }}</dd>
            <template v-if="detail.openReview.targetEventId !== null">
              <dt>Target event</dt>
              <dd>
                <code>#{{ detail.openReview.targetEventId }}</code>
              </dd>
            </template>
            <template v-if="detail.openReview.purposes.length">
              <dt>Purposes</dt>
              <dd class="issue-labels">
                <span
                  v-for="purpose in detail.openReview.purposes"
                  :key="purpose"
                  class="label-chip"
                  >{{ purpose }}</span
                >
              </dd>
            </template>
            <dt>Created</dt>
            <dd>{{ detail.openReview.createdAt }}</dd>
          </dl>
        </SectionPanel>

        <SectionPanel
          v-if="displayDecisions.length"
          :title="detail.decisions.length ? 'Decisions' : 'Latest decision'"
          :count="detail.decisions.length || undefined"
        >
          <ul class="decision-list">
            <li
              v-for="decision in displayDecisions"
              :key="decision.id"
              class="decision-item"
              :data-decision-id="decision.id"
            >
              <div class="decision-head">
                <strong class="decision-title">{{ decision.title }}</strong>
                <span v-if="decision.status" class="decision-status-badge">{{
                  decision.status
                }}</span>
              </div>
              <MarkdownProse
                v-if="decision.summary"
                :content="decision.summary"
                compact
              />
            </li>
          </ul>
        </SectionPanel>

        <SectionPanel title="Reservations" :count="mergedReservations.length">
          <ReservationList
            :reservations="mergedReservations"
            :has-more="effectiveReservationsHasMore"
            :can-load-more="true"
            :loading-more="loadingReservations"
            :load-more-error="reservationsError"
            @load-more="loadOlderReservations"
          />
        </SectionPanel>

        <SectionPanel
          v-if="detail.graph.nodes.length || detail.graph.edges.length"
          title="Related graph"
          :count="detail.graph.nodes.length"
        >
          <details
            :open="isExpanded('graph-edges')"
            @toggle="setExpanded('graph-edges', $event)"
          >
            <summary>
              {{ detail.graph.nodes.length }} node(s),
              {{ detail.graph.edges.length }} relation(s)
            </summary>
            <div class="issue-graph-wrap">
              <GraphCanvas
                mode="full"
                :graph="normalizedIssueGraph"
                :project-id="props.data.project_id"
                :scope-key="`issue=${detail.id}`"
                show-legend
              />
            </div>
          </details>
        </SectionPanel>
      </div>
    </div>
  </div>
</template>

<style scoped>
.issue-page {
  display: grid;
  gap: var(--s4);
  padding-bottom: var(--s8);
}
.issue-nav {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s4);
  font: var(--small);
}
.unavailable-banner {
  padding: var(--s3) var(--s4);
  border: 1px solid var(--blocked);
  border-radius: var(--control);
  background: color-mix(in srgb, var(--blocked) 10%, var(--panel));
  color: var(--ink);
  display: flex;
  flex-wrap: wrap;
  gap: var(--s2);
  align-items: center;
}
.capitalize {
  text-transform: capitalize;
}
.technical {
  margin-top: var(--s3);
  color: var(--muted);
  font: var(--small);
}
.technical summary {
  cursor: pointer;
}
.crumb {
  font: var(--small);
  color: var(--muted);
}
.issue-header {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--s3) var(--s5);
}
.issue-title-group {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2) var(--s3);
  min-width: 0;
  flex: 1 1 320px;
}
.issue-actions-col {
  display: grid;
  justify-items: end;
  gap: var(--s1);
  max-width: 100%;
}
.prose {
  padding: var(--s6);
}
.prose h2 {
  padding: 0 0 var(--s2);
  margin: 0 0 var(--s3);
  border-bottom: 1px solid var(--line);
}
.prose > :not(h2) + h2 {
  margin-top: var(--s6);
}
.prose ul {
  margin: var(--s2) 0 0;
  padding-left: var(--s5);
}
.prose p + p,
.prose ul + p {
  margin-top: var(--s3);
}
.dependency-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: var(--s3);
}
.issue-header h1 {
  margin: 0;
  font: var(--title);
  color: var(--ink);
  overflow-wrap: anywhere;
}
.issue-status-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s3);
}
.issue-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2);
  max-width: 100%;
}
.issue-action-note {
  margin: 0;
  font: var(--small);
  color: var(--muted);
}
@media (max-width: 720px) {
  .issue-actions-col {
    justify-items: start;
  }
}
.archived-badge {
  font: var(--small);
  color: var(--muted);
  background: var(--subtle);
  border: 1px solid var(--line);
  border-radius: var(--control);
  padding: 2px 8px;
}
.activity-panel :deep(.board-panel-body) {
  padding: 0;
}
.issue-main-col,
.issue-side-col {
  display: grid;
  gap: var(--s4);
  align-content: start;
  min-width: 0;
}
.pre-text {
  margin: 0;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.blocked-text {
  color: var(--blocked);
}
.attempt-summary {
  margin-top: var(--s3);
  padding-top: var(--s3);
  border-top: 1px solid var(--line);
}
.decision-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: var(--s3);
}
.decision-item {
  display: grid;
  gap: var(--s1);
  padding-top: var(--s3);
  border-top: 1px solid var(--line);
}
.decision-item:first-child {
  padding-top: 0;
  border-top: 0;
}
.decision-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--s1) var(--s2);
}
.decision-title {
  margin: 0;
  color: var(--ink);
  overflow-wrap: anywhere;
}
.decision-status-badge {
  flex: none;
  padding: 1px 7px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--subtle);
  color: var(--muted);
  font: var(--small);
  text-transform: capitalize;
}
.open-review-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2);
  margin-bottom: var(--s3);
}
.freshness-badge {
  display: inline-flex;
  align-items: center;
  padding: 1px 7px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--subtle);
  color: var(--muted);
  font: var(--small);
  font-weight: 500;
  white-space: nowrap;
}
.freshness-badge.freshness-fresh {
  border-color: color-mix(in srgb, var(--done) 45%, var(--line));
  background: color-mix(in srgb, var(--done) 10%, var(--panel));
  color: var(--done);
}
.freshness-badge.freshness-stale {
  border-color: color-mix(in srgb, var(--blocked) 55%, var(--line));
  background: color-mix(in srgb, var(--blocked) 12%, var(--panel));
  color: var(--blocked);
}
.freshness-badge.freshness-unknown {
  border-color: var(--line);
  background: var(--subtle);
  color: var(--muted);
}
.review-target-meta {
  font: var(--small);
  color: var(--muted);
}
.review-target-event {
  font: var(--code);
  color: var(--ink);
}
.detail-meta {
  margin: 0;
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  gap: var(--s1) var(--s3);
  font: var(--small);
}
.properties-panel :deep(.detail-meta) {
  gap: 0;
}
.properties-panel :deep(.detail-meta dt),
.properties-panel :deep(.detail-meta dd) {
  border-top: 1px solid var(--line);
  padding: var(--s2) 0;
}
.properties-panel :deep(.detail-meta dt) {
  padding-right: var(--s3);
}
.properties-panel :deep(.detail-meta dt:first-child),
.properties-panel :deep(.detail-meta dd:nth-child(2)) {
  border-top: 0;
  padding-top: 0;
}
.properties-panel :deep(.detail-meta dt:nth-last-child(2)),
.properties-panel :deep(.detail-meta dd:last-child) {
  padding-bottom: 0;
}
.detail-meta dt {
  color: var(--muted);
}
.detail-meta dd {
  margin: 0;
  color: var(--ink);
  overflow-wrap: anywhere;
}
.detail-meta code {
  font: var(--code);
  word-break: break-all;
}
.issue-labels {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s1);
}
.label-chip {
  font: var(--small);
  background: var(--subtle);
  border: 1px solid var(--line);
  border-radius: var(--control);
  padding: 1px 8px;
  color: var(--ink);
}
.issue-graph-wrap {
  margin-top: var(--s3);
}
.mono {
  font: var(--code);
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
  margin-left: var(--s2);
  font: var(--small);
}
</style>
