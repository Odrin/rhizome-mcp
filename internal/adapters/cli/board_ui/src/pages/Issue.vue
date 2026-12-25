<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from "vue";
import type { IssueDTO } from "../api/decoders";
import { consumeSearchReturnMarker, normalizeIssueDetail } from "../api/issue";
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

const props = defineProps<{
  data: IssueDTO;
  status: LiveResourceStatus;
  lastSuccess: Date | null;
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
const leaseLeft = computed(() => {
  if (!detail.value.latestAttempt) return "Unavailable";
  const expiry = Date.parse(
    detail.value.latestAttempt.leaseExpiresAt
      .replace(" UTC", "Z")
      .replace(" ", "T"),
  );
  const snapshot = props.lastSuccess?.getTime() ?? Date.now();
  const seconds = Math.max(0, Math.floor((expiry - snapshot) / 1000));
  if (!Number.isFinite(seconds)) return "Unavailable";
  return seconds >= 60
    ? `${Math.floor(seconds / 60)}m ${seconds % 60}s`
    : `${seconds}s`;
});
const searchReturnPath = ref<string | null>(null);
const expandedSections = ref<Record<string, boolean>>({});
const gateTarget = ref<ParsedGateHash | null>(null);

function syncGateTargetFromHash() {
  gateTarget.value =
    typeof window !== "undefined" ? parseGateHash(window.location.hash) : null;
}

onMounted(() => {
  searchReturnPath.value = consumeSearchReturnMarker([
    detail.value.id,
    detail.value.displayId,
  ]);
  syncGateTargetFromHash();
  window.addEventListener("hashchange", syncGateTargetFromHash);
});

onUnmounted(() => {
  window.removeEventListener("hashchange", syncGateTargetFromHash);
});

function handleBackToSearch(event: MouseEvent) {
  if (!searchReturnPath.value) return;
  if (window.history.length > 1) {
    event.preventDefault();
    window.history.back();
  }
}

function proseBlocks(value: string): { list: boolean; lines: string[] }[] {
  const blocks: { list: boolean; lines: string[] }[] = [];
  let separate = false;
  for (const line of value.split(/\r?\n/)) {
    if (!line.trim()) {
      separate = true;
      continue;
    }
    const list = /^[-*]\s+/.test(line.trim());
    const text = list ? line.trim().replace(/^[-*]\s+/, "") : line;
    const previous = blocks[blocks.length - 1];
    if (!separate && previous && previous.list === list)
      previous.lines.push(text);
    else blocks.push({ list, lines: [text] });
    separate = false;
  }
  return blocks;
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
        v-if="searchReturnPath"
        :href="searchReturnPath"
        class="back-link"
        @click="handleBackToSearch"
      >
        ← Back to search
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
      <h1>{{ detail.title }}</h1>
      <div class="issue-status-row">
        <StatusLabel :status="detail.effectiveStatus" />
        <span v-if="detail.archivedAt" class="archived-badge"> Archived </span>
      </div>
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
              <template
                v-for="(block, index) in proseBlocks(value)"
                :key="index"
                ><ul v-if="block.list">
                  <li v-for="(line, i) in block.lines" :key="i">{{ line }}</li>
                </ul>
                <p v-else class="pre-text">
                  {{ block.lines.join("\n") }}
                </p></template
              ></template
            >
          </template>
        </section>

        <SectionPanel v-if="detail.blockedReason" title="Blocked reason">
          <p class="pre-text blocked-text">{{ detail.blockedReason }}</p>
        </SectionPanel>

        <SectionPanel
          title="Workflow gates"
          :count="`${detail.gates.satisfiedCount}/${detail.gates.requirementCount}`"
        >
          <GateProgress :gates="detail.gates" :target="gateTarget" />
        </SectionPanel>

        <SectionPanel
          title="Recent activity"
          :count="detail.activity.length"
          class="activity-panel"
        >
          <ActivityList
            :items="detail.activity"
            :has-more="detail.hasMoreActivity"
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
              <dd>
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
            <dt>Lease left</dt>
            <dd>{{ leaseLeft }}</dd>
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
              →
            </li>
          </ul>
        </SectionPanel>
        <SectionPanel v-if="detail.openReview" title="Open review">
          <dl class="detail-meta">
            <dt>ID</dt>
            <dd>
              <code>{{ detail.openReview.id }}</code>
            </dd>
            <dt>Status</dt>
            <dd>{{ detail.openReview.status }}</dd>
            <dt>Target version</dt>
            <dd>{{ detail.openReview.targetIssueVersion }}</dd>
            <dt>Created</dt>
            <dd>{{ detail.openReview.createdAt }}</dd>
          </dl>
        </SectionPanel>

        <SectionPanel v-if="detail.latestDecision" title="Latest decision">
          <p class="decision-title">
            <strong>{{ detail.latestDecision.title }}</strong>
          </p>
          <p v-if="detail.latestDecision.summary" class="pre-text">
            {{ detail.latestDecision.summary }}
          </p>
        </SectionPanel>

        <SectionPanel title="Reservations" :count="detail.reservations.length">
          <ReservationList
            :reservations="detail.reservations"
            :has-more="detail.hasMoreReservations"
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
  align-items: center;
  justify-content: space-between;
  gap: var(--s3);
}
.prose {
  padding: var(--s6);
}
.prose h2 {
  padding: 0 0 var(--s2);
}
.prose p + h2 {
  margin-top: var(--s6);
}
.prose ul {
  padding-left: var(--s5);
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
  flex-basis: 100%;
  margin: 0;
  font: var(--small);
  color: var(--muted);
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
.decision-title {
  margin: 0 0 var(--s1);
}
.detail-meta {
  margin: 0;
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  gap: var(--s1) var(--s3);
  font: var(--small);
}
.properties-panel :deep(.detail-meta dt),
.properties-panel :deep(.detail-meta dd) {
  border-top: 1px solid var(--line);
  padding-top: var(--s2);
}
.properties-panel :deep(.detail-meta dt:first-child),
.properties-panel :deep(.detail-meta dd:nth-child(2)) {
  border-top: 0;
  padding-top: 0;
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
  margin-top: var(--s3);
  display: flex;
  flex-wrap: wrap;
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
</style>
