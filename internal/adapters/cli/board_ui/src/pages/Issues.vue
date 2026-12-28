<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, useId, watch } from "vue";
import { saveBoardReturnContext } from "../api/issue";
import {
  buildIssuesHash,
  buildIssuesQueryParams,
  defaultIssueListFilters,
  fetchIssueList,
  ISSUE_LIST_PRIORITIES,
  ISSUE_LIST_STATUSES,
  ISSUE_LIST_TYPES,
  parseIssuesHash,
  type IssueListFilters,
  type IssueListItemDTO,
  type IssueListSort,
} from "../api/issues";
import type { LiveResourceStatus } from "../composables/useLiveResource";
import {
  selectRegistryIssuePromptActions,
  type RegistryIssuePromptSelection,
} from "../prompts/selectPromptActions";
import CopyButton from "../components/CopyButton.vue";
import CopyPromptButton from "../components/CopyPromptButton.vue";
import EmptyState from "../components/EmptyState.vue";
import IssueLink from "../components/IssueLink.vue";
import StatusLabel from "../components/StatusLabel.vue";

export interface KnownEpicOption {
  id: string;
  displayId: string;
  title: string;
}

const props = withDefaults(
  defineProps<{
    projectId?: string;
    status: LiveResourceStatus;
    lastSuccess: Date | null;
    boardRevision?: string;
    dataGeneratedAt?: string;
    knownEpics?: KnownEpicOption[];
  }>(),
  {
    projectId: undefined,
    boardRevision: "",
    dataGeneratedAt: "",
    knownEpics: () => [],
  },
);

const statusSelectId = useId();
const prioritySelectId = useId();
const typeSelectId = useId();
const labelInputId = useId();
const epicInputId = useId();
const epicSelectId = useId();
const epicDatalistId = useId();
const claimableSelectId = useId();
const sortSelectId = useId();
const archivedCheckboxId = useId();

const filters = ref<IssueListFilters>(defaultIssueListFilters());
const labelDraft = ref("");
const epicDraft = ref("");
const items = ref<IssueListItemDTO[]>([]);
const nextCursor = ref<string | null>(null);
const hasMore = ref(false);
const loading = ref(false);
const loadingMore = ref(false);
const errorMessage = ref<string | null>(null);
const loadMoreError = ref<string | null>(null);
const hasLoadedOnce = ref(false);
const updatesAvailable = ref(false);

let activeQueryParams = new URLSearchParams();
let abortController: AbortController | null = null;
let requestSeq = 0;

function formatUTC(value: string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return `${date.toISOString().replace("T", " ").slice(0, 19)} UTC`;
}

const lastSyncUTC = computed(() =>
  props.lastSuccess ? formatUTC(props.lastSuccess.toISOString()) : null,
);

const countSummary = computed(() => {
  if (loading.value && items.value.length === 0) return "Loading issues…";
  if (errorMessage.value && items.value.length === 0) return "Error loading issues";
  if (items.value.length === 0) return "0 issues";
  const noun = items.value.length === 1 && !hasMore.value ? "issue" : "issues";
  return hasMore.value
    ? `Showing ${items.value.length}+ ${noun}`
    : `Showing ${items.value.length} ${noun}`;
});

const promptsById = computed(() => {
  const map = new Map<string, RegistryIssuePromptSelection>();
  for (const item of items.value) {
    map.set(
      item.id,
      selectRegistryIssuePromptActions(props.projectId, item, props.status),
    );
  }
  return map;
});

function promptFor(item: IssueListItemDTO): RegistryIssuePromptSelection {
  return (
    promptsById.value.get(item.id) ??
    selectRegistryIssuePromptActions(props.projectId, item, props.status)
  );
}

const selectedStatus = computed(() =>
  filters.value.effectiveStatuses.length === 1
    ? filters.value.effectiveStatuses[0]!
    : filters.value.effectiveStatuses.length === 0
      ? ""
      : "__multi__",
);

const selectedPriority = computed(() =>
  filters.value.priorities.length === 1
    ? filters.value.priorities[0]!
    : filters.value.priorities.length === 0
      ? ""
      : "__multi__",
);

const selectedType = computed(() =>
  filters.value.types.length === 1
    ? filters.value.types[0]!
    : filters.value.types.length === 0
      ? ""
      : "__multi__",
);

const selectedEpic = computed(() => {
  const current = (filters.value.parentIssueId ?? "").trim().toUpperCase();
  if (!current) return "";
  const match = props.knownEpics.find(
    (epic) =>
      epic.displayId.toUpperCase() === current ||
      epic.id.toUpperCase() === current,
  );
  return match ? match.displayId : "__custom__";
});

function cancelActive(): void {
  if (abortController) {
    abortController.abort();
    abortController = null;
  }
}

async function loadPage(options: { append: boolean }): Promise<void> {
  if (options.append) {
    if (
      loading.value ||
      loadingMore.value ||
      !hasMore.value ||
      !nextCursor.value
    ) {
      return;
    }
  } else {
    cancelActive();
    updatesAvailable.value = false;
    items.value = [];
    nextCursor.value = null;
    hasMore.value = false;
    loadingMore.value = false;
  }
  const seq = ++requestSeq;
  const controller = new AbortController();
  abortController = controller;

  if (options.append) {
    loadingMore.value = true;
    loadMoreError.value = null;
  } else {
    loading.value = true;
    errorMessage.value = null;
    loadMoreError.value = null;
  }

  const params = new URLSearchParams(activeQueryParams);
  if (options.append && nextCursor.value) {
    params.set("cursor", nextCursor.value);
  } else {
    params.delete("cursor");
  }

  try {
    const page = await fetchIssueList(params, controller.signal);
    if (seq !== requestSeq) return;
    if (options.append) {
      const seen = new Set(items.value.map((item) => item.id));
      for (const item of page.items) {
        if (!seen.has(item.id)) {
          seen.add(item.id);
          items.value.push(item);
        }
      }
    } else {
      items.value = page.items;
    }
    nextCursor.value = page.next_cursor;
    hasMore.value = page.has_more;
    hasLoadedOnce.value = true;
  } catch (err) {
    if (seq !== requestSeq) return;
    if (err instanceof DOMException && err.name === "AbortError") return;
    const message =
      err instanceof Error && err.message.trim()
        ? err.message.trim()
        : "Failed to load issues.";
    if (options.append) {
      loadMoreError.value = message;
    } else {
      items.value = [];
      nextCursor.value = null;
      hasMore.value = false;
      errorMessage.value = message;
    }
  } finally {
    if (seq === requestSeq) {
      loading.value = false;
      loadingMore.value = false;
      if (abortController === controller) {
        abortController = null;
      }
    }
  }
}

function syncFromHash(): void {
  const parsed = parseIssuesHash(window.location.hash);
  filters.value = parsed.filters;
  labelDraft.value = parsed.filters.labels.join(", ");
  epicDraft.value = parsed.filters.parentIssueId ?? "";
  activeQueryParams = parsed.queryParams;
  void loadPage({ append: false });
}

function commitFilters(next: IssueListFilters): void {
  const nextHash = buildIssuesHash(next);
  if (window.location.hash === nextHash) {
    filters.value = next;
    activeQueryParams = buildIssuesQueryParams(next, {
      includeDefaultLimit: true,
    });
    void loadPage({ append: false });
    return;
  }
  window.location.hash = nextHash;
}

function onStatusChange(event: Event): void {
  const value = (event.target as HTMLSelectElement).value;
  if (value === "__multi__") return;
  commitFilters({
    ...filters.value,
    effectiveStatuses: value ? [value] : [],
  });
}

function onPriorityChange(event: Event): void {
  const value = (event.target as HTMLSelectElement).value;
  if (value === "__multi__") return;
  commitFilters({
    ...filters.value,
    priorities: value ? [value] : [],
  });
}

function onTypeChange(event: Event): void {
  const value = (event.target as HTMLSelectElement).value;
  if (value === "__multi__") return;
  commitFilters({
    ...filters.value,
    types: value ? [value] : [],
  });
}

function onClaimableChange(event: Event): void {
  const value = (event.target as HTMLSelectElement).value as
    | "any"
    | "true"
    | "false";
  commitFilters({
    ...filters.value,
    isClaimable: value,
  });
}

function onArchivedChange(event: Event): void {
  commitFilters({
    ...filters.value,
    includeArchived: (event.target as HTMLInputElement).checked,
  });
}

function onSortChange(event: Event): void {
  commitFilters({
    ...filters.value,
    sort: (event.target as HTMLSelectElement).value as IssueListSort,
  });
}

function onEpicSelectChange(event: Event): void {
  const value = (event.target as HTMLSelectElement).value;
  if (value === "__custom__") return;
  epicDraft.value = value;
  commitFilters({
    ...filters.value,
    parentIssueId: value,
  });
}

function clearEpicFilter(): void {
  epicDraft.value = "";
  commitFilters({
    ...filters.value,
    parentIssueId: "",
  });
}

function applyTextFilters(): void {
  const parsedLabels = labelDraft.value
    .split(",")
    .map((entry) => entry.trim())
    .filter(Boolean);
  commitFilters({
    ...filters.value,
    labels: parsedLabels,
    parentIssueId: epicDraft.value.trim(),
  });
}

function resetFilters(): void {
  epicDraft.value = "";
  labelDraft.value = "";
  commitFilters(defaultIssueListFilters());
}

function refreshList(): void {
  updatesAvailable.value = false;
  void loadPage({ append: false });
}

function parseRevisionTimestamp(revision: string): number {
  const idx = revision.lastIndexOf("|");
  if (idx < 0) return 0;
  const parsed = Number.parseInt(revision.slice(idx + 1), 10);
  return Number.isFinite(parsed) ? parsed : 0;
}

watch(
  [() => props.boardRevision, () => props.dataGeneratedAt],
  ([nextRev, nextGen], [prevRev, prevGen]) => {
    if (!hasLoadedOnce.value) return;
    if (!nextRev || nextRev === prevRev) return;
    if (prevRev && prevRev.endsWith("|0") && nextGen === prevGen) {
      return;
    }
    const prevTs = parseRevisionTimestamp(prevRev ?? "");
    if (nextGen !== prevGen || (prevTs > 0 && nextRev !== prevRev)) {
      updatesAvailable.value = true;
    }
  },
);

function onIssueListClick(event: MouseEvent): void {
  if (
    event.button !== 0 ||
    event.metaKey ||
    event.ctrlKey ||
    event.shiftKey ||
    event.altKey
  ) {
    return;
  }
  const anchor = (event.target as Element | null)?.closest?.(
    'a[href^="/issues/"]',
  ) as HTMLAnchorElement | null;
  if (!anchor) return;
  const row = anchor.closest("[data-issue-id]");
  const id = row?.getAttribute("data-issue-id") ?? "";
  const displayId = row?.getAttribute("data-display-id") ?? "";
  const hrefRaw = anchor.getAttribute("href")?.slice("/issues/".length) ?? "";
  const hrefId = decodeURIComponent(hrefRaw.split(/[?#]/)[0] ?? "");
  saveBoardReturnContext(
    [id, displayId, hrefId],
    `${window.location.pathname}${window.location.search}${window.location.hash}`,
  );
}

onMounted(() => {
  syncFromHash();
  window.addEventListener("hashchange", syncFromHash);
});

onUnmounted(() => {
  window.removeEventListener("hashchange", syncFromHash);
  cancelActive();
});
</script>

<template>
  <div class="registry-page" data-registry-page>
    <header class="registry-header">
      <div>
        <h1>Issues</h1>
        <p class="registry-count" role="status" data-registry-count>
          {{ countSummary }}
        </p>
      </div>
      <p v-if="status === 'stale'" class="stale-banner" role="status">
        Board connection may be stale<template v-if="lastSyncUTC">
          (last sync {{ lastSyncUTC }})</template
        >.
      </p>
    </header>

    <div
      v-if="updatesAvailable"
      class="live-updates-banner"
      role="status"
      data-live-updates-banner
    >
      <span>New project updates available</span>
      <button type="button" class="registry-btn" @click="refreshList">
        Refresh
      </button>
    </div>

    <section class="board-panel">
      <form class="registry-filters" @submit.prevent="applyTextFilters">
        <div class="filter-field">
          <label :for="statusSelectId">Status</label>
          <select
            :id="statusSelectId"
            :value="selectedStatus"
            @change="onStatusChange"
          >
            <option value="">All statuses</option>
            <option
              v-for="item in ISSUE_LIST_STATUSES"
              :key="item"
              :value="item"
            >
              {{ item.replace("_", " ") }}
            </option>
            <option v-if="selectedStatus === '__multi__'" value="__multi__">
              Multiple ({{ filters.effectiveStatuses.length }})
            </option>
          </select>
        </div>

        <div class="filter-field">
          <label :for="prioritySelectId">Priority</label>
          <select
            :id="prioritySelectId"
            :value="selectedPriority"
            @change="onPriorityChange"
          >
            <option value="">All priorities</option>
            <option
              v-for="item in ISSUE_LIST_PRIORITIES"
              :key="item"
              :value="item"
            >
              {{ item }}
            </option>
            <option v-if="selectedPriority === '__multi__'" value="__multi__">
              Multiple ({{ filters.priorities.length }})
            </option>
          </select>
        </div>

        <div class="filter-field">
          <label :for="typeSelectId">Type</label>
          <select :id="typeSelectId" :value="selectedType" @change="onTypeChange">
            <option value="">All types</option>
            <option v-for="item in ISSUE_LIST_TYPES" :key="item" :value="item">
              {{ item }}
            </option>
            <option v-if="selectedType === '__multi__'" value="__multi__">
              Multiple ({{ filters.types.length }})
            </option>
          </select>
        </div>

        <div class="filter-field">
          <label :for="claimableSelectId">Claimability</label>
          <select
            :id="claimableSelectId"
            :value="filters.isClaimable"
            @change="onClaimableChange"
          >
            <option value="any">Any</option>
            <option value="true">Claimable only</option>
            <option value="false">Not claimable</option>
          </select>
        </div>

        <div class="filter-field">
          <label :for="sortSelectId">Sort</label>
          <select
            :id="sortSelectId"
            :value="filters.sort"
            @change="onSortChange"
          >
            <option value="priority">Priority</option>
            <option value="created_desc">Newest created</option>
            <option value="updated_desc">Recently updated</option>
            <option value="sequence_desc">Highest ID</option>
          </select>
        </div>

        <div class="filter-field filter-epic" data-issues-epic-filter>
          <label :for="epicInputId">Epic / Parent</label>
          <div class="epic-filter-row">
            <select
              v-if="knownEpics.length"
              :id="epicSelectId"
              aria-label="Known epics"
              :value="selectedEpic"
              @change="onEpicSelectChange"
            >
              <option value="">All epics</option>
              <option
                v-for="epic in knownEpics"
                :key="epic.id"
                :value="epic.displayId"
              >
                {{ epic.displayId }} — {{ epic.title }}
              </option>
              <option v-if="selectedEpic === '__custom__'" value="__custom__">
                Custom ({{ filters.parentIssueId }})
              </option>
            </select>
            <div class="label-input-row">
              <input
                :id="epicInputId"
                v-model="epicDraft"
                type="text"
                :list="epicDatalistId"
                placeholder="ISSUE-N or ULID"
              />
              <datalist :id="epicDatalistId">
                <option
                  v-for="epic in knownEpics"
                  :key="epic.id"
                  :value="epic.displayId"
                >
                  {{ epic.displayId }} — {{ epic.title }}
                </option>
              </datalist>
              <button
                v-if="epicDraft || filters.parentIssueId"
                type="button"
                class="registry-btn secondary"
                @click="clearEpicFilter"
              >
                Clear
              </button>
            </div>
          </div>
        </div>

        <div class="filter-field filter-labels">
          <label :for="labelInputId">Labels</label>
          <div class="label-input-row">
            <input
              :id="labelInputId"
              v-model="labelDraft"
              type="text"
              placeholder="e.g. backend, ui"
            />
            <button type="submit" class="registry-btn">Apply</button>
          </div>
        </div>

        <div class="filter-toggles">
          <label class="archived-toggle" :for="archivedCheckboxId">
            <input
              :id="archivedCheckboxId"
              type="checkbox"
              :checked="filters.includeArchived"
              @change="onArchivedChange"
            />
            Include archived
          </label>
          <button
            type="button"
            class="registry-btn secondary"
            @click="resetFilters"
          >
            Reset filters
          </button>
        </div>
      </form>
    </section>

    <section class="board-panel">
      <div class="board-panel-body panel-flush">
        <div
          v-if="errorMessage"
          class="registry-error"
          role="alert"
          data-registry-error
        >
          <p>{{ errorMessage }}</p>
          <div class="error-actions">
            <button
              type="button"
              class="registry-btn"
              @click="loadPage({ append: false })"
            >
              Retry
            </button>
            <button
              type="button"
              class="registry-btn secondary"
              @click="resetFilters"
            >
              Reset filters
            </button>
          </div>
        </div>

        <div v-else-if="loading && items.length === 0" class="panel-pad">
          <p class="registry-muted">Loading issues…</p>
        </div>

        <div v-else-if="items.length === 0" class="panel-pad">
          <EmptyState message="No issues match the current filters." />
        </div>

        <template v-else>
          <ul
            class="registry-list"
            data-registry-list
            @click="onIssueListClick"
          >
            <li
              v-for="item in items"
              :key="item.id"
              class="registry-row"
              :data-issue-id="item.id"
              :data-display-id="item.display_id"
            >
              <div class="registry-row-main">
                <div class="registry-row-title-wrap">
                  <IssueLink :display-id="item.display_id" :id="item.id" />
                  <span class="registry-title">{{ item.title }}</span>
                </div>
                <div class="registry-row-actions">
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
                      (promptFor(item).unavailableReason && !item.archived_at)
                    "
                    :descriptors="promptFor(item).descriptors"
                    :disabled-reason="promptFor(item).unavailableReason ?? undefined"
                  />
                </div>
              </div>
              <div class="registry-row-meta">
                <StatusLabel :status="item.effective_status" />
                <span class="meta-chip capitalize">{{ item.type }}</span>
                <span class="meta-chip capitalize" :class="`prio-${item.priority}`">
                  {{ item.priority }}
                </span>
                <span v-if="item.is_claimable" class="meta-chip claimable">
                  Claimable
                </span>
                <span
                  v-if="item.is_blocked && item.effective_status !== 'blocked'"
                  class="meta-chip blocked"
                >
                  Blocked
                </span>
                <span v-if="item.archived_at" class="meta-chip">
                  Archived
                </span>
                <span
                  v-for="label in item.labels"
                  :key="label"
                  class="meta-chip label-chip"
                >
                  {{ label }}
                </span>
                <span class="registry-updated mono">
                  {{ formatUTC(item.updated_at) }}
                </span>
              </div>
            </li>
          </ul>

          <div
            v-if="!loading && (hasMore || loadMoreError)"
            class="registry-more"
          >
            <p v-if="loadMoreError" class="load-more-error" role="alert">
              {{ loadMoreError }}
            </p>
            <button
              v-if="hasMore"
              type="button"
              class="registry-btn"
              :disabled="loading || loadingMore"
              @click="loadPage({ append: true })"
            >
              {{ loadingMore ? "Loading…" : "Load more" }}
            </button>
          </div>
        </template>
      </div>
    </section>
  </div>
</template>

<style scoped>
.registry-page {
  display: grid;
  gap: var(--s4);
  padding-bottom: var(--s8);
}
.registry-header {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: baseline;
  gap: var(--s2) var(--s4);
}
.registry-header h1 {
  margin: 0;
  font: var(--title);
  color: var(--ink);
}
.registry-count {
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
.live-updates-banner {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--s2) var(--s3);
  padding: var(--s2) var(--s3);
  border: 1px solid var(--accent);
  border-radius: var(--control);
  background: color-mix(in srgb, var(--accent) 10%, var(--panel));
  font: var(--small);
  color: var(--ink);
}
.registry-filters {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
  gap: var(--s3);
  padding: var(--s4);
}
.filter-field {
  display: grid;
  gap: var(--s1);
  min-width: 0;
}
.filter-field label {
  font: var(--small);
  font-weight: 500;
  color: var(--muted);
}
.filter-field select,
.filter-field input[type="text"] {
  min-height: 32px;
  padding: 4px 10px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background-color: var(--canvas);
  color: var(--ink);
  font: var(--small);
  min-width: 0;
  width: 100%;
  box-sizing: border-box;
}
.filter-field select {
  padding-right: 30px;
}
.filter-labels,
.filter-epic {
  grid-column: span 2;
}
.epic-filter-row {
  display: grid;
  gap: var(--s1);
  min-width: 0;
}
.label-input-row {
  display: flex;
  gap: var(--s2);
  min-width: 0;
}
.filter-toggles {
  grid-column: 1 / -1;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--s3);
  padding-top: var(--s2);
  border-top: 1px solid var(--line);
}
.archived-toggle {
  display: inline-flex;
  align-items: center;
  gap: var(--s2);
  font: var(--small);
  color: var(--ink);
  cursor: pointer;
}
.registry-btn {
  min-height: 32px;
  padding: 5px 12px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--panel);
  color: var(--ink);
  font: var(--small);
  font-weight: 500;
  cursor: pointer;
  white-space: nowrap;
}
.registry-btn.secondary {
  background: var(--subtle);
}
.registry-btn:hover:not(:disabled) {
  border-color: var(--accent);
  color: var(--accent);
}
.registry-btn:disabled {
  opacity: 0.55;
  cursor: default;
}
.registry-btn:focus-visible,
.filter-field select:focus-visible,
.filter-field input:focus-visible,
.archived-toggle input:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: 2px;
}
.panel-flush {
  padding: 0;
}
.panel-pad {
  padding: var(--s4) var(--s5);
}
.registry-muted {
  margin: 0;
  font: var(--small);
  color: var(--muted);
}
.registry-error {
  padding: var(--s4) var(--s5);
  display: grid;
  gap: var(--s3);
  color: var(--blocked);
}
.registry-error p {
  margin: 0;
  font: var(--small);
}
.error-actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s2);
}
.registry-list {
  margin: 0;
  padding: 0;
  list-style: none;
}
.registry-row {
  padding: var(--s3) var(--s4);
  border-top: 1px solid var(--line);
  display: grid;
  gap: var(--s2);
  overflow-wrap: anywhere;
}
.registry-row:first-child {
  border-top: 0;
}
.registry-row-main {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2);
  min-width: 0;
}
.registry-row-title-wrap {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--s2);
  flex: 1 1 220px;
  min-width: 0;
}
.registry-row-title-wrap :deep(a) {
  font: var(--code);
}
.registry-row-actions {
  display: inline-flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s1);
  margin-left: auto;
  max-width: 100%;
}
.registry-title {
  color: var(--ink);
  font-weight: 500;
  min-width: 0;
}
.registry-row-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s1) var(--s2);
  font: var(--small);
}
.meta-chip {
  padding: 1px 7px;
  border-radius: var(--control);
  background: var(--subtle);
  border: 1px solid var(--line);
  color: var(--muted);
  white-space: nowrap;
}
.meta-chip.claimable {
  color: var(--accent);
}
.meta-chip.blocked {
  color: var(--blocked);
}
.prio-critical {
  color: var(--blocked);
}
.prio-high {
  color: var(--running);
}
.prio-medium {
  color: var(--ready);
}
.capitalize {
  text-transform: capitalize;
}
.registry-updated {
  color: var(--muted);
  margin-left: auto;
}
.mono {
  font: var(--code);
}
.registry-more {
  padding: var(--s3) var(--s4);
  border-top: 1px solid var(--line);
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s3);
}
.load-more-error {
  margin: 0;
  font: var(--small);
  color: var(--blocked);
}
@media (max-width: 640px) {
  .filter-labels,
  .filter-epic {
    grid-column: 1 / -1;
  }
  .registry-row-actions {
    margin-left: 0;
  }
  .registry-updated {
    margin-left: 0;
  }
}
</style>
