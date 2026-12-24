<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import type { IssueDTO } from "../api/decoders";
import {
  consumeSearchReturnMarker,
  normalizeIssueDetail,
} from "../api/issue";
import type { LiveResourceStatus } from "../composables/useLiveResource";
import SectionPanel from "../components/SectionPanel.vue";
import StatusLabel from "../components/StatusLabel.vue";
import IssueLink from "../components/IssueLink.vue";
import GateProgress from "../components/GateProgress.vue";
import ActivityList from "../components/ActivityList.vue";
import ReservationList from "../components/ReservationList.vue";

const props = defineProps<{
  data: IssueDTO;
  status: LiveResourceStatus;
  lastSuccess: Date | null;
}>();

const detail = computed(() => normalizeIssueDetail(props.data));
const searchReturnPath = ref<string | null>(null);
const expandedSections = ref<Record<string, boolean>>({});

onMounted(() => {
  searchReturnPath.value = consumeSearchReturnMarker([
    detail.value.id,
    detail.value.displayId,
  ]);
});

function handleBackToSearch(event: MouseEvent) {
  if (!searchReturnPath.value) return;
  if (window.history.length > 1) {
    event.preventDefault();
    window.history.back();
  }
}

function isExpanded(key: string): boolean {
  return expandedSections.value[key] ?? true;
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
      <a href="/" class="back-link">Return to board</a>
    </nav>

    <div
      v-if="status === 'unavailable'"
      class="unavailable-banner"
      role="alert"
    >
      <strong>Issue unavailable.</strong>
      This issue could not be found (404). It may have been removed.
      <a href="/">Return to board</a>
    </div>

    <header class="issue-header">
      <h1>{{ detail.identifier }} — {{ detail.title }}</h1>
      <div class="issue-status-row">
        <StatusLabel :status="detail.effectiveStatus" />
        <span v-if="detail.archivedAt" class="archived-badge">
          Archived · {{ detail.archivedAt }}
        </span>
      </div>
    </header>

    <div class="board-columns">
      <div class="issue-main-col">
        <SectionPanel v-if="detail.description" title="Description">
          <p class="pre-text">{{ detail.description }}</p>
        </SectionPanel>

        <SectionPanel
          v-if="detail.acceptanceCriteria"
          title="Acceptance criteria"
        >
          <p class="pre-text">{{ detail.acceptanceCriteria }}</p>
        </SectionPanel>

        <SectionPanel v-if="detail.blockedReason" title="Blocked reason">
          <p class="pre-text blocked-text">{{ detail.blockedReason }}</p>
        </SectionPanel>

        <SectionPanel title="Workflow gates">
          <GateProgress :gates="detail.gates" />
        </SectionPanel>

        <SectionPanel
          title="Activity"
          :count="detail.activity.length"
        >
          <ActivityList
            :items="detail.activity"
            :has-more="detail.hasMoreActivity"
          />
        </SectionPanel>
      </div>

      <div class="issue-side-col">
        <SectionPanel title="Details">
          <dl class="detail-meta">
            <dt>Effective status</dt>
            <dd><StatusLabel :status="detail.effectiveStatus" /></dd>
            <dt>Stored status</dt>
            <dd>{{ detail.storedStatus }}</dd>
            <dt>Type</dt>
            <dd>{{ detail.type }}</dd>
            <dt>Priority</dt>
            <dd>{{ detail.priority }}</dd>
            <dt>Version</dt>
            <dd>{{ detail.version }}</dd>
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
            <template v-if="detail.rootIssue">
              <dt>Root issue</dt>
              <dd>
                <IssueLink
                  :display-id="detail.rootIssue.displayId"
                  :id="detail.rootIssue.id"
                />
              </dd>
            </template>
          </dl>
          <div v-if="detail.labels.length" class="issue-labels">
            <span v-for="label in detail.labels" :key="label" class="label-chip">
              {{ label }}
            </span>
          </div>
        </SectionPanel>

        <SectionPanel v-if="detail.latestAttempt" title="Latest attempt">
          <dl class="detail-meta">
            <dt>ID</dt>
            <dd><code>{{ detail.latestAttempt.id }}</code></dd>
            <dt>Kind</dt>
            <dd>{{ detail.latestAttempt.kind }}</dd>
            <dt>Status</dt>
            <dd>{{ detail.latestAttempt.status }}</dd>
            <template v-if="detail.latestAttempt.agentLabel">
              <dt>Agent</dt>
              <dd>{{ detail.latestAttempt.agentLabel }}</dd>
            </template>
            <dt>Started</dt>
            <dd>{{ detail.latestAttempt.startedAt }}</dd>
            <dt>Lease expires</dt>
            <dd>{{ detail.latestAttempt.leaseExpiresAt }}</dd>
            <template v-if="detail.latestAttempt.finishedAt">
              <dt>Finished</dt>
              <dd>{{ detail.latestAttempt.finishedAt }}</dd>
            </template>
          </dl>
          <p v-if="detail.latestAttempt.resultSummary" class="pre-text attempt-summary">
            {{ detail.latestAttempt.resultSummary }}
          </p>
        </SectionPanel>

        <SectionPanel v-if="detail.openReview" title="Open review">
          <dl class="detail-meta">
            <dt>ID</dt>
            <dd><code>{{ detail.openReview.id }}</code></dd>
            <dt>Status</dt>
            <dd>{{ detail.openReview.status }}</dd>
            <dt>Target version</dt>
            <dd>{{ detail.openReview.targetIssueVersion }}</dd>
            <dt>Created</dt>
            <dd>{{ detail.openReview.createdAt }}</dd>
          </dl>
        </SectionPanel>

        <SectionPanel v-if="detail.latestDecision" title="Latest decision">
          <p class="decision-title"><strong>{{ detail.latestDecision.title }}</strong></p>
          <p v-if="detail.latestDecision.summary" class="pre-text">
            {{ detail.latestDecision.summary }}
          </p>
        </SectionPanel>

        <SectionPanel
          title="Reservations"
          :count="detail.reservations.length"
        >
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
              {{ detail.graph.nodes.length }} node(s), {{ detail.graph.edges.length }} relation(s)
            </summary>
            <ul class="graph-list">
              <li v-for="node in detail.graph.nodes" :key="node.id" class="graph-node-item">
                <IssueLink :display-id="node.displayId" :id="node.id" />
                <span class="graph-node-title">{{ node.title }}</span>
              </li>
            </ul>
            <ul v-if="detail.graph.edges.length" class="graph-list graph-edges">
              <li
                v-for="(edge, idx) in detail.graph.edges"
                :key="`${edge.sourceId}::${edge.type}::${edge.targetId}::${idx}`"
              >
                <IssueLink :display-id="edge.sourceLabel" :id="edge.sourceId" />
                <span class="edge-type"> {{ edge.type }} </span>
                <IssueLink :display-id="edge.targetLabel" :id="edge.targetId" />
              </li>
            </ul>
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
.issue-header h1 {
  margin: 0;
  font: var(--title);
  color: var(--ink);
  overflow-wrap: anywhere;
}
.issue-status-row {
  margin-top: var(--s2);
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s3);
}
.archived-badge {
  font: var(--small);
  color: var(--muted);
  background: var(--subtle);
  border: 1px solid var(--line);
  border-radius: var(--control);
  padding: 2px 8px;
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
.graph-list {
  margin: var(--s2) 0 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: var(--s1);
  font: var(--small);
}
.graph-node-item {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s2);
}
.graph-node-title {
  color: var(--muted);
}
.graph-edges {
  padding-top: var(--s2);
  border-top: 1px solid var(--line);
}
.edge-type {
  color: var(--muted);
}
</style>
