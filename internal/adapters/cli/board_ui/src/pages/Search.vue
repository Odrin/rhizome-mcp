<script setup lang="ts">
import { nextTick, onUnmounted, ref, useId, watch } from "vue";
import { SwitchRoot, SwitchThumb } from "reka-ui";
import type { SearchDTO } from "../api/decoders";
import { saveBoardReturnContext } from "../api/issue";
import { SEARCH_UI_STATUSES, useSearch } from "../composables/useSearch";
import SearchHit from "../components/SearchHit.vue";
import SectionPanel from "../components/SectionPanel.vue";
import EmptyState from "../components/EmptyState.vue";

const props = withDefaults(
  defineProps<{
    seed: SearchDTO;
    liveRevision?: number;
  }>(),
  {
    liveRevision: 0,
  },
);

const search = useSearch(props.seed);
const updatesAvailable = ref(false);
const epicInputId = useId();
const labelInputId = useId();

const filters = [
  ["all", "All"],
  ["issue", "Issues"],
  ["comment", "Comments"],
  ["decision", "Decisions"],
  ["review", "Reviews"],
  ["attempt_note", "Attempt notes"],
  ["workflow_policy", "Policies"],
  ["gate_evidence", "Gate evidence"],
];

function statusLabel(status: string): string {
  return status.charAt(0).toUpperCase() + status.slice(1);
}
const copyFeedback = ref("");
const copiedMode = ref<"url" | "path" | null>(null);
const manualCopyOpen = ref(false);
const fullUrlInputRef = ref<HTMLInputElement | null>(null);
const relativePathInputRef = ref<HTMLInputElement | null>(null);
let copiedTimer: ReturnType<typeof globalThis.setTimeout> | null = null;

function clearCopiedTimer() {
  if (copiedTimer !== null) {
    globalThis.clearTimeout(copiedTimer);
    copiedTimer = null;
  }
}

watch(
  () => search.relativeSearchPath.value,
  () => {
    clearCopiedTimer();
    copiedMode.value = null;
    copyFeedback.value = "";
  },
);

watch(
  () => props.liveRevision,
  (next, prev) => {
    if (next <= prev) return;
    if (
      search.viewState.value === "success" ||
      Boolean(search.committedQuery.value)
    ) {
      updatesAvailable.value = true;
    }
  },
);

watch(
  () => search.viewState.value,
  (state) => {
    if (state === "loading" || state === "initial") {
      updatesAvailable.value = false;
    }
  },
);

function refreshSearch(): void {
  updatesAvailable.value = false;
  search.retry();
}

onUnmounted(() => {
  clearCopiedTimer();
});

function changeArchived(value: boolean) {
  search.setIncludeArchived(value);
}

async function copySearchLink(mode: "url" | "path") {
  const value =
    mode === "path"
      ? search.relativeSearchPath.value
      : search.fullSearchURL.value;
  try {
    if (
      navigator.clipboard &&
      typeof navigator.clipboard.writeText === "function"
    ) {
      await navigator.clipboard.writeText(value);
    } else {
      throw new Error("clipboard unavailable");
    }
    manualCopyOpen.value = false;
    copiedMode.value = mode;
    clearCopiedTimer();
    copiedTimer = globalThis.setTimeout(() => {
      copiedTimer = null;
      copiedMode.value = null;
    }, 2000);
    copyFeedback.value =
      mode === "path"
        ? "Copied relative path (works across server ports)."
        : "Copied search link.";
  } catch {
    clearCopiedTimer();
    copiedMode.value = null;
    manualCopyOpen.value = true;
    copyFeedback.value =
      "Clipboard unavailable. Copy the link or port-independent relative path manually below.";
    await nextTick();
    const target =
      mode === "path" ? relativePathInputRef.value : fullUrlInputRef.value;
    target?.focus();
    target?.select();
  }
}

function selectInput(event: Event) {
  (event.target as HTMLInputElement | null)?.select();
}

function handleNavigateIssue() {
  search.saveScrollSnapshot();
}

function onSearchResultsClick(event: MouseEvent): void {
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
  const hrefRaw = anchor.getAttribute("href")?.slice("/issues/".length) ?? "";
  const hrefId = decodeURIComponent(hrefRaw.split(/[?#]/)[0] ?? "");
  const ids = [hrefId];
  const matchingHit = search.results.value.find(
    (hit) =>
      hit.issue_display_id?.toUpperCase() === hrefId.toUpperCase() ||
      hit.issue_id?.toUpperCase() === hrefId.toUpperCase(),
  );
  if (matchingHit) {
    if (matchingHit.issue_id) ids.push(matchingHit.issue_id);
    if (matchingHit.issue_display_id) ids.push(matchingHit.issue_display_id);
  }
  search.saveScrollSnapshot();
  saveBoardReturnContext(
    ids,
    `${window.location.pathname}${window.location.search}${window.location.hash}`,
  );
}
</script>

<template>
  <div class="search-page">
    <header class="search-header">
      <h1>Search</h1>
      <p v-if="search.includeArchived.value" class="search-note">
        Including archived records.
      </p>
    </header>

    <form
      class="search-form"
      data-board-search-form
      @submit.prevent="search.submit()"
    >
      <svg class="icon" viewBox="0 0 24 24" aria-hidden="true">
        <circle cx="10" cy="10" r="7" />
        <path d="m15.2 15.2 5.2 5.2" />
      </svg>
      <input
        id="vue-search-query"
        v-model="search.draftQuery.value"
        name="search"
        type="search"
        aria-label="Search query"
        @input="!search.draftQuery.value.trim() && search.submit()"
        placeholder="Search issues, comments, decisions, reviews, notes…"
        autocomplete="off"
      />
      <label for="include-archived">Include archived</label>
      <SwitchRoot
        id="include-archived"
        class="archive-switch"
        :model-value="search.includeArchived.value"
        @update:model-value="changeArchived"
      >
        <SwitchThumb class="archive-thumb" />
      </SwitchRoot>
      <slot name="search-actions" />
    </form>

    <div class="search-toolbar">
      <div class="filters" aria-label="Filter results by type">
        <button
          v-for="[value, label] in filters"
          :key="value"
          type="button"
          :aria-pressed="search.selectedFilter.value === value"
          @click="search.changeFilter(value!)"
        >
          {{ label }}
        </button>
      </div>
      <div v-if="search.hasShareableLink.value" class="search-link-actions">
        <button
          type="button"
          class="link-action"
          :class="{ copied: copiedMode === 'url' }"
          @click="copySearchLink('url')"
        >
          <svg class="copy-icon" viewBox="0 0 24 24" aria-hidden="true">
            <path v-if="copiedMode === 'url'" d="m5 12 5 5L20 7" />
            <template v-else>
              <rect x="9" y="9" width="11" height="11" rx="2" />
              <path d="M5 15V5a2 2 0 0 1 2-2h10" />
            </template>
          </svg>
          Copy link
        </button>
        <button
          type="button"
          class="link-action"
          :class="{ copied: copiedMode === 'path' }"
          @click="copySearchLink('path')"
        >
          <svg class="copy-icon" viewBox="0 0 24 24" aria-hidden="true">
            <path v-if="copiedMode === 'path'" d="m5 12 5 5L20 7" />
            <template v-else>
              <rect x="9" y="9" width="11" height="11" rx="2" />
              <path d="M5 15V5a2 2 0 0 1 2-2h10" />
            </template>
          </svg>
          Copy path
        </button>
        <span
          v-if="copyFeedback && !manualCopyOpen"
          class="copy-feedback"
          role="status"
          >{{ copyFeedback }}</span
        >
      </div>
    </div>

    <div class="search-facets" data-search-facets>
      <div class="facet-field">
        <label :for="epicInputId">Epic</label>
        <div class="facet-input-row">
          <input
            :id="epicInputId"
            v-model="search.draftEpicId.value"
            type="text"
            placeholder="ISSUE-1"
            autocomplete="off"
            data-search-epic-input
            @keydown.enter.prevent="search.applyEpic()"
          />
          <button
            type="button"
            class="facet-btn"
            data-search-epic-apply
            @click="search.applyEpic()"
          >
            Apply
          </button>
          <button
            v-if="search.committedEpicId.value || search.draftEpicId.value"
            type="button"
            class="facet-btn secondary"
            aria-label="Clear epic filter"
            data-search-epic-clear
            @click="search.clearEpic()"
          >
            Clear
          </button>
        </div>
      </div>

      <div class="facet-field">
        <label :for="labelInputId">Label</label>
        <div class="facet-input-row">
          <input
            :id="labelInputId"
            v-model="search.draftLabels.value"
            type="text"
            placeholder="backend, api"
            autocomplete="off"
            data-search-label-input
            @keydown.enter.prevent="search.applyLabels()"
          />
          <button
            type="button"
            class="facet-btn"
            data-search-label-apply
            @click="search.applyLabels()"
          >
            Apply
          </button>
          <button
            v-if="search.committedLabels.value.length || search.draftLabels.value"
            type="button"
            class="facet-btn secondary"
            aria-label="Clear label filter"
            data-search-label-clear
            @click="search.clearLabels()"
          >
            Clear
          </button>
        </div>
        <div v-if="search.committedLabels.value.length" class="facet-chips">
          <button
            v-for="label in search.committedLabels.value"
            :key="label"
            type="button"
            class="facet-chip"
            :aria-label="`Remove label ${label}`"
            @click="search.removeLabel(label)"
          >
            {{ label }} ×
          </button>
        </div>
      </div>

      <div class="facet-field facet-status">
        <span class="facet-group-label">Status</span>
        <div
          class="facet-status-pills"
          role="group"
          aria-label="Filter results by status"
          data-search-status-filter
        >
          <button
            v-for="st in SEARCH_UI_STATUSES"
            :key="st"
            type="button"
            class="status-pill"
            :aria-pressed="search.committedStatuses.value.includes(st)"
            :data-search-status="st"
            @click="search.toggleStatus(st)"
          >
            {{ statusLabel(st) }}
          </button>
          <button
            v-if="search.committedStatuses.value.length"
            type="button"
            class="facet-btn secondary"
            data-search-status-clear
            @click="search.clearStatuses()"
          >
            Clear
          </button>
        </div>
      </div>

      <div v-if="search.committedIssueId.value" class="facet-chips">
        <button
          type="button"
          class="facet-chip"
          data-search-issue-chip
          :aria-label="`Remove issue filter ${search.committedIssueId.value}`"
          @click="search.clearIssueId()"
        >
          Issue: {{ search.committedIssueId.value }} ×
        </button>
      </div>
    </div>

    <div
      v-if="manualCopyOpen && search.hasShareableLink.value"
      class="copy-fallback"
    >
      <div class="copy-fallback-head">
        <p class="copy-fallback-hint" role="status">{{ copyFeedback }}</p>
        <button
          type="button"
          class="link-action"
          @click="manualCopyOpen = false"
        >
          Close
        </button>
      </div>
      <div class="copy-fallback-field">
        <label for="search-copy-full-url">Current server link</label>
        <input
          id="search-copy-full-url"
          ref="fullUrlInputRef"
          type="text"
          readonly
          :value="search.fullSearchURL.value"
          @focus="selectInput"
          @click="selectInput"
        />
      </div>
      <div class="copy-fallback-field">
        <label for="search-copy-relative-path"
          >Relative path (across server ports)</label
        >
        <input
          id="search-copy-relative-path"
          ref="relativePathInputRef"
          type="text"
          readonly
          :value="search.relativeSearchPath.value"
          @focus="selectInput"
          @click="selectInput"
        />
      </div>
    </div>

    <p
      v-if="search.selectedFilter.value === 'multiple'"
      class="search-multi-note"
    >
      Active type filters: {{ search.committedEntityTypes.value.join(", ") }}.
      Change Type to replace.
    </p>

    <div
      v-if="updatesAvailable"
      class="live-updates-banner"
      role="status"
      data-live-updates-banner
    >
      <span>New project updates available</span>
      <button type="button" class="search-refresh-btn" @click="refreshSearch">
        Refresh
      </button>
    </div>

    <p
      class="search-status"
      :class="{ 'visually-hidden': search.viewState.value === 'success' }"
      data-board-search-status
      role="status"
      aria-live="polite"
    >
      {{ search.statusMessage.value }}
    </p>

    <SectionPanel
      title="Results"
      :count="
        search.viewState.value === 'success'
          ? search.results.value.length
          : undefined
      "
    >
      <template
        v-if="
          search.viewState.value === 'error' ||
          search.viewState.value === 'invalid'
        "
      >
        <EmptyState :message="search.statusMessage.value">
          <template v-if="search.viewState.value === 'error'" #retry>
            <button type="button" class="search-action" @click="search.retry()">
              Retry
            </button>
          </template>
        </EmptyState>
      </template>

      <template v-else-if="search.viewState.value === 'loading'">
        <p class="search-loading">Loading…</p>
      </template>

      <template v-else-if="search.results.value.length === 0">
        <EmptyState
          :message="
            search.committedQuery.value
              ? 'No matching records.'
              : 'Enter a query above to search project records.'
          "
        />
      </template>

      <template v-else>
        <ul
          class="search-results-list"
          data-board-search-results
          @click="onSearchResultsClick"
        >
          <SearchHit
            v-for="item in search.results.value"
            :key="`${item.entity_type}::${item.entity_id}`"
            :hit="item"
            @navigate-issue="handleNavigateIssue"
          />
        </ul>
        <div
          v-if="
            search.canLoadMore.value ||
            search.appendError.value ||
            search.viewState.value === 'loading_more'
          "
          class="search-footer-actions"
        >
          <button
            v-if="search.appendError.value"
            type="button"
            class="search-action"
            @click="search.retry()"
          >
            Retry load more
          </button>
          <button
            v-else-if="
              search.canLoadMore.value ||
              search.viewState.value === 'loading_more'
            "
            type="button"
            class="search-action"
            data-board-search-load-more
            :disabled="search.viewState.value === 'loading_more'"
            @click="search.loadMore()"
          >
            {{
              search.viewState.value === "loading_more"
                ? "Loading…"
                : "Load more"
            }}
          </button>
        </div>
      </template>
    </SectionPanel>
  </div>
</template>

<style scoped>
.search-page {
  display: grid;
  gap: var(--s4);
  padding-bottom: var(--s8);
  max-width: 860px;
  margin: auto;
}
.search-header h1 {
  margin: 0;
  font: var(--title);
  color: var(--ink);
}
.search-note,
.search-multi-note {
  margin: var(--s1) 0 0;
  font: var(--small);
  color: var(--muted);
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
.search-refresh-btn {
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
.search-refresh-btn:hover {
  border-color: var(--accent);
  color: var(--accent);
}
.search-form {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s3);
  padding: var(--s4);
  background: var(--panel);
  border: 1px solid var(--line);
  border-radius: var(--card);
  box-shadow: var(--shadow);
}
.search-form input {
  flex: 1 1 240px;
  min-width: 0;
  border: 0;
  background: transparent;
  color: var(--ink);
  font: var(--body);
  font-size: 16px;
}
.search-form label {
  font: var(--small);
  color: var(--muted);
}
.archive-switch {
  width: 32px;
  height: 18px;
  padding: 3px;
  border: 0;
  border-radius: 12px;
  background: var(--muted);
  cursor: pointer;
}
.archive-switch[data-state="checked"] {
  background: var(--accent);
}
.archive-thumb {
  display: block;
  width: 12px;
  height: 12px;
  border-radius: 50%;
  background: var(--panel);
}
.archive-thumb[data-state="checked"] {
  transform: translateX(14px);
}
.search-toolbar {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: center;
  gap: var(--s2) var(--s3);
}
.filters {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s3);
}
.search-link-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2);
  min-width: 0;
}
.link-action {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-height: 32px;
  padding: 5px 10px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--panel);
  color: var(--ink);
  font: var(--small);
  font-weight: 500;
  cursor: pointer;
}
.link-action:hover {
  border-color: var(--accent);
  color: var(--accent);
}
.link-action.copied {
  border-color: var(--accent);
  color: var(--accent);
  background: color-mix(in srgb, var(--accent) 10%, var(--panel));
}
.copy-icon {
  width: 15px;
  height: 15px;
  fill: none;
  stroke: currentColor;
  stroke-width: 1.9;
  stroke-linecap: round;
  stroke-linejoin: round;
  flex: none;
}
.copy-feedback {
  font: var(--small);
  color: var(--accent);
}
.copy-fallback {
  display: grid;
  gap: var(--s2);
  padding: var(--s3) var(--s4);
  background: var(--subtle);
  border: 1px solid var(--line);
  border-radius: var(--control);
  min-width: 0;
}
.copy-fallback-head {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: center;
  gap: var(--s2);
}
.copy-fallback-hint {
  margin: 0;
  font: var(--small);
  color: var(--ink);
}
.copy-fallback-field {
  display: grid;
  gap: var(--s1);
  min-width: 0;
}
.copy-fallback-field label {
  font: var(--small);
  color: var(--muted);
}
.copy-fallback-field input {
  width: 100%;
  min-width: 0;
  box-sizing: border-box;
  min-height: 32px;
  padding: 4px 8px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--panel);
  color: var(--ink);
  font: var(--code);
}
.filters button {
  border: 0;
  background: transparent;
  color: var(--muted);
  font: var(--small);
  cursor: pointer;
  padding: var(--s1) var(--s3);
  border-radius: 4px;
}
.filters button[aria-pressed="true"] {
  color: var(--accent);
  background: color-mix(in srgb, var(--accent) 12%, transparent);
  font-weight: 600;
}
.search-facets {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: var(--s3);
  padding: var(--s3) var(--s4);
  background: var(--panel);
  border: 1px solid var(--line);
  border-radius: var(--control);
  min-width: 0;
}
.facet-field {
  display: grid;
  gap: var(--s1);
  min-width: 0;
}
.facet-field label,
.facet-group-label {
  font: var(--small);
  font-weight: 500;
  color: var(--muted);
}
.facet-input-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s1) var(--s2);
  min-width: 0;
}
.facet-input-row input {
  flex: 1 1 120px;
  min-width: 0;
  min-height: 32px;
  padding: 4px 8px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--canvas);
  color: var(--ink);
  font: var(--small);
}
.facet-btn {
  min-height: 30px;
  padding: 3px 10px;
  border: 1px solid var(--accent);
  border-radius: var(--control);
  background: var(--panel);
  color: var(--accent);
  font: var(--small);
  font-weight: 500;
  cursor: pointer;
  white-space: nowrap;
}
.facet-btn.secondary {
  border-color: var(--line);
  background: var(--subtle);
  color: var(--muted);
}
.facet-btn:hover {
  border-color: var(--accent);
  color: var(--ink);
}
.facet-status {
  grid-column: 1 / -1;
}
.facet-status-pills {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s1) var(--s2);
}
.status-pill {
  min-height: 28px;
  padding: 2px 10px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--subtle);
  color: var(--muted);
  font: var(--small);
  font-weight: 500;
  cursor: pointer;
  white-space: nowrap;
}
.status-pill:hover {
  border-color: var(--accent);
  color: var(--ink);
}
.status-pill[aria-pressed="true"] {
  border-color: var(--accent);
  background: color-mix(in srgb, var(--accent) 12%, var(--panel));
  color: var(--accent);
  font-weight: 600;
}
.facet-chips {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s1);
}
.facet-chip {
  min-height: 24px;
  padding: 1px 8px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--subtle);
  color: var(--ink);
  font: var(--small);
  cursor: pointer;
}
.facet-chip:hover {
  border-color: var(--accent);
  color: var(--accent);
}
@media (max-width: 720px) {
  .search-facets {
    grid-template-columns: minmax(0, 1fr);
  }
}
.search-field {
  display: grid;
  gap: var(--s1);
  flex: 1 1 260px;
  min-width: 0;
}
.search-filter {
  flex: 0 1 180px;
}
.search-field label {
  font: var(--small);
  color: var(--muted);
}
.search-field input,
.search-field select {
  width: 100%;
  min-height: 36px;
  padding: 6px 10px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--canvas);
  color: var(--ink);
  font: var(--body);
}
.search-submit,
.search-action {
  min-height: 36px;
  padding: 6px 14px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--panel);
  color: var(--ink);
  font: var(--body);
  font-weight: 500;
  cursor: pointer;
}
.search-submit {
  background: var(--accent);
  border-color: var(--accent);
  color: var(--canvas);
}
.search-submit:disabled,
.search-action:disabled {
  opacity: 0.65;
  cursor: default;
}
.search-status.visually-hidden {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  overflow: hidden;
  clip-path: inset(50%);
  white-space: nowrap;
}
.search-status {
  margin: 0;
  font: var(--small);
  color: var(--muted);
}
.search-loading {
  margin: 0;
  color: var(--muted);
}
.search-results-list {
  margin: calc(-1 * var(--s4)) calc(-1 * var(--s5));
  padding: 0;
}
.search-footer-actions {
  margin-top: var(--s4);
  display: flex;
  gap: var(--s2);
}
@media (max-width: 720px) {
  .search-form {
    align-items: stretch;
  }
  .search-filter {
    flex: 1 1 100%;
  }
  .search-submit {
    width: 100%;
  }
}
</style>
