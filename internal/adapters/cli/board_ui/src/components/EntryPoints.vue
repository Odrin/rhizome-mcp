<script setup lang="ts">
import { computed, ref } from "vue";
import type { BoardDTO } from "../api/decoders";
import type { LiveResourceStatus } from "../composables/useLiveResource";
import {
  selectEntryPointPromptActions,
  type EntryPointPromptSelection,
} from "../prompts/selectPromptActions";
import CopyButton from "./CopyButton.vue";
import CopyPromptButton from "./CopyPromptButton.vue";
import EmptyState from "./EmptyState.vue";
import IssueLink from "./IssueLink.vue";

type EntryPriority = "critical" | "high" | "medium" | "low" | "unknown";
type EntryWorkKind = "work" | "review" | "unknown";

interface EntryPointItem {
  id: string;
  displayId: string | null;
  title: string | null;
  priority: EntryPriority;
  workKind: EntryWorkKind;
  effectiveStatus: string | null;
  issueType: string | null;
  sequenceNo: number;
  missingMetadata: boolean;
}

interface EntryGroup {
  key: EntryWorkKind;
  label: string;
  items: EntryPointItem[];
}

const DEFAULT_GROUP_LIMIT = 6;

const PRIORITY_RANK: Record<EntryPriority, number> = {
  critical: 0,
  high: 1,
  medium: 2,
  low: 3,
  unknown: 4,
};

const PRIORITY_LABEL: Record<EntryPriority, string> = {
  critical: "Critical",
  high: "High",
  medium: "Medium",
  low: "Low",
  unknown: "Unknown",
};

const WORK_KIND_LABEL: Record<EntryWorkKind, string> = {
  work: "Work",
  review: "Review",
  unknown: "Unknown",
};

const props = defineProps<{
  board: BoardDTO;
  status: LiveResourceStatus;
}>();

const graph = computed(() => props.board.planning_graph);

const expandedGroups = ref<Record<string, boolean>>({});

function normalizePriority(value: unknown): EntryPriority {
  if (typeof value !== "string") return "unknown";
  const lower = value.trim().toLowerCase();
  if (
    lower === "critical" ||
    lower === "high" ||
    lower === "medium" ||
    lower === "low"
  ) {
    return lower;
  }
  return "unknown";
}

function normalizeWorkKind(status: unknown): EntryWorkKind {
  if (typeof status !== "string") return "unknown";
  const lower = status.trim().toLowerCase();
  if (lower === "review") return "review";
  if (lower === "ready") return "work";
  return "unknown";
}

const derived = computed(() => {
  const nodeById = new Map<
    string,
    BoardDTO["planning_graph"]["nodes"][number]
  >();
  for (const node of graph.value.nodes) {
    const id = typeof node.id === "string" ? node.id.trim() : "";
    if (id) nodeById.set(id, node);
  }

  const seen = new Set<string>();
  const items: EntryPointItem[] = [];
  for (const rawId of graph.value.entry_points) {
    const id = typeof rawId === "string" ? rawId.trim() : "";
    if (!id || seen.has(id)) continue;
    seen.add(id);

    const node = nodeById.get(id);
    if (!node) {
      items.push({
        id,
        displayId: null,
        title: null,
        priority: "unknown",
        workKind: "unknown",
        effectiveStatus: null,
        issueType: null,
        sequenceNo: Number.POSITIVE_INFINITY,
        missingMetadata: true,
      });
      continue;
    }

    const displayId =
      typeof node.display_id === "string" && node.display_id.trim()
        ? node.display_id.trim()
        : null;
    const title =
      typeof node.title === "string" && node.title.trim()
        ? node.title.trim()
        : null;
    const effectiveStatus =
      typeof (node.effective_status ?? node.status) === "string"
        ? String(node.effective_status ?? node.status).trim().toLowerCase()
        : null;
    const issueType =
      typeof node.type === "string" && node.type.trim()
        ? node.type.trim().toLowerCase()
        : null;
    const sequenceNo =
      typeof node.sequence_no === "number" && Number.isFinite(node.sequence_no)
        ? node.sequence_no
        : Number.POSITIVE_INFINITY;

    items.push({
      id,
      displayId,
      title,
      priority: normalizePriority(node.priority),
      workKind: normalizeWorkKind(node.effective_status ?? node.status),
      effectiveStatus,
      issueType,
      sequenceNo,
      missingMetadata: false,
    });
  }

  items.sort((a, b) => {
    const byPriority = PRIORITY_RANK[a.priority] - PRIORITY_RANK[b.priority];
    if (byPriority !== 0) return byPriority;
    if (a.sequenceNo !== b.sequenceNo) return a.sequenceNo - b.sequenceNo;
    const aLabel = a.displayId ?? a.id;
    const bLabel = b.displayId ?? b.id;
    const byLabel = aLabel.localeCompare(bLabel);
    if (byLabel !== 0) return byLabel;
    return a.id.localeCompare(b.id);
  });

  const workItems = items.filter((item) => item.workKind === "work");
  const reviewItems = items.filter((item) => item.workKind === "review");
  const unknownItems = items.filter((item) => item.workKind === "unknown");

  const groups: EntryGroup[] = [];
  if (workItems.length) {
    groups.push({ key: "work", label: "Work", items: workItems });
  }
  if (reviewItems.length) {
    groups.push({ key: "review", label: "Review", items: reviewItems });
  }
  if (unknownItems.length) {
    groups.push({
      key: "unknown",
      label: "Outside snapshot",
      items: unknownItems,
    });
  }

  const rawTotal = Number(graph.value.summary?.entry_point_count ?? 0);
  const totalCount = Number.isFinite(rawTotal)
    ? Math.max(0, Math.floor(rawTotal))
    : 0;
  const loadedCount = items.length;
  const isCapped = totalCount > loadedCount;
  const hasMissingMetadata = unknownItems.length > 0;

  return {
    groups,
    totalCount,
    loadedCount,
    isCapped,
    hasMissingMetadata,
  };
});

function visibleGroupItems(group: EntryGroup): EntryPointItem[] {
  if (expandedGroups.value[group.key]) return group.items;
  return group.items.slice(0, DEFAULT_GROUP_LIMIT);
}

function toggleGroup(key: string) {
  expandedGroups.value[key] = !expandedGroups.value[key];
}

const promptsById = computed(() => {
  const map = new Map<string, EntryPointPromptSelection>();
  for (const group of derived.value.groups) {
    for (const item of group.items) {
      map.set(
        item.id,
        selectEntryPointPromptActions(props.board, item, props.status),
      );
    }
  }
  return map;
});

function promptFor(item: EntryPointItem): EntryPointPromptSelection {
  return (
    promptsById.value.get(item.id) ??
    selectEntryPointPromptActions(props.board, item, props.status)
  );
}
</script>

<template>
  <section class="board-panel" data-entry-points-panel>
    <h2 tabindex="-1">
      <svg class="icon ep-icon" viewBox="0 0 24 24" aria-hidden="true">
        <circle cx="12" cy="12" r="9" />
        <path d="m10 8 4 4-4 4" />
      </svg>
      Entry points
      <small data-entry-point-total>{{ derived.totalCount }}</small>
    </h2>
    <div class="board-panel-body panel-flush">
      <div
        v-if="derived.totalCount === 0 && derived.loadedCount === 0"
        class="panel-pad"
      >
        <EmptyState message="No actionable entry points." />
      </div>
      <template v-else>
        <div
          v-for="group in derived.groups"
          :key="group.key"
          class="ep-group"
          :data-entry-group="group.key"
        >
          <h3 class="ep-group-heading">
            {{ group.label }} <small>{{ group.items.length }}</small>
          </h3>
          <ul class="ep-list">
            <li
              v-for="item in visibleGroupItems(group)"
              :key="item.id"
              class="ep-row"
              :data-entry-id="item.id"
              :data-work-kind="item.workKind"
              :data-priority="item.priority"
            >
              <div class="ep-main">
                <IssueLink :display-id="item.displayId" :id="item.id" />
                <span
                  class="ep-title"
                  :class="{ muted: item.missingMetadata }"
                >
                  {{ item.title ?? "Metadata outside retained graph snapshot" }}
                </span>
              </div>
              <div class="ep-side">
                <div class="ep-badges">
                  <span class="ep-badge" :class="`priority-${item.priority}`">
                    {{ PRIORITY_LABEL[item.priority] }}
                  </span>
                  <span class="ep-badge" :class="`kind-${item.workKind}`">
                    {{ WORK_KIND_LABEL[item.workKind] }}
                  </span>
                </div>
                <div class="ep-actions">
                  <CopyButton
                    v-if="promptFor(item).copyIssueId"
                    compact
                    :text="promptFor(item).copyIssueId!"
                    :label="`Copy ID ${promptFor(item).copyIssueId}`"
                    :target-key="item.id"
                  />
                  <CopyPromptButton
                    v-if="
                      promptFor(item).descriptors.length > 0 ||
                      promptFor(item).unavailableReason
                    "
                    :descriptors="promptFor(item).descriptors"
                    :disabled-reason="promptFor(item).unavailableReason ?? undefined"
                  />
                </div>
              </div>
            </li>
          </ul>
          <div
            v-if="group.items.length > DEFAULT_GROUP_LIMIT"
            class="ep-expand-wrap"
          >
            <button
              type="button"
              class="ep-expand-btn"
              :aria-expanded="Boolean(expandedGroups[group.key])"
              @click="toggleGroup(group.key)"
            >
              {{
                expandedGroups[group.key]
                  ? "Show fewer"
                  : `Show all ${group.items.length}`
              }}
            </button>
          </div>
        </div>

        <p
          v-if="derived.loadedCount === 0 && derived.totalCount > 0"
          class="entry-points-notice"
        >
          {{ derived.totalCount }} entry points exist on the server, but none
          were retained in this graph snapshot.
        </p>
        <p
          v-else-if="
            derived.isCapped || (graph.truncated && derived.hasMissingMetadata)
          "
          class="entry-points-notice"
        >
          <template v-if="derived.isCapped">
            Showing {{ derived.loadedCount }} loaded of
            {{ derived.totalCount }} total entry points — list is capped by the
            snapshot.
          </template>
          <template v-if="graph.truncated && derived.hasMissingMetadata">
            {{ derived.isCapped ? " " : "" }}Some entry point metadata is
            outside the retained planning graph.
          </template>
        </p>
      </template>
    </div>
  </section>
</template>

<style scoped>
.ep-icon {
  color: var(--ready);
}
.panel-flush {
  padding: 0;
}
.panel-pad {
  padding: var(--s4) var(--s5);
}
.ep-group + .ep-group {
  border-top: 1px solid var(--line);
}
.ep-group-heading {
  display: flex;
  align-items: center;
  gap: var(--s2);
  margin: 0;
  padding: var(--s2) var(--s4);
  font: var(--small);
  font-weight: 600;
  color: var(--muted);
  background: var(--subtle);
  border-bottom: 1px solid var(--line);
}
.ep-group-heading small {
  font: var(--small);
  color: var(--ink);
}
.ep-list {
  margin: 0;
  padding: 0;
  list-style: none;
}
.ep-row {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  align-items: center;
  gap: var(--s2) var(--s3);
  padding: var(--s3) var(--s4);
  border-top: 1px solid var(--line);
  overflow-wrap: anywhere;
}
.ep-row:first-child {
  border-top: 0;
}
.ep-main {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--s2);
  min-width: 0;
}
.ep-main :deep(a) {
  font: var(--code);
  word-break: break-all;
}
.ep-title {
  color: var(--ink);
  font-weight: 500;
  min-width: 0;
}
.ep-title.muted {
  color: var(--muted);
  font-weight: 400;
}
.ep-side {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: flex-end;
  gap: var(--s2);
  min-width: 0;
}
.ep-badges {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: var(--s1);
}
.ep-actions {
  display: inline-flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s1);
  max-width: 100%;
}
.ep-badge {
  font: var(--small);
  font-weight: 550;
  padding: 2px var(--s2);
  border-radius: var(--control);
  background: color-mix(in srgb, currentColor 9%, transparent);
  white-space: nowrap;
}
.priority-critical {
  color: var(--blocked);
}
.priority-high {
  color: var(--running);
}
.priority-medium {
  color: var(--ready);
}
.priority-low,
.priority-unknown,
.kind-unknown {
  color: var(--muted);
}
.kind-work {
  color: var(--accent);
}
.kind-review {
  color: var(--review);
}
.ep-expand-wrap {
  padding: var(--s2) var(--s4) var(--s3);
  border-top: 1px solid var(--line);
}
.ep-expand-btn {
  min-height: 30px;
  padding: 4px 10px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  color: var(--ink);
  font: var(--small);
  font-weight: 500;
  cursor: pointer;
}
.ep-expand-btn:hover {
  border-color: var(--accent);
  color: var(--accent);
}
.entry-points-notice {
  margin: 0;
  padding: var(--s3) var(--s4);
  border-top: 1px solid var(--line);
  font: var(--small);
  color: var(--muted);
}
@media (max-width: 600px) {
  .ep-row {
    grid-template-columns: minmax(0, 1fr);
  }
  .ep-side,
  .ep-badges {
    justify-content: flex-start;
  }
}
</style>
