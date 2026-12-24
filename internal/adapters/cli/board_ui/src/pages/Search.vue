<script setup lang="ts">
import { SwitchRoot, SwitchThumb } from "reka-ui";
import type { SearchDTO } from "../api/decoders";
import { saveSearchReturnMarker } from "../api/issue";
import { useSearch } from "../composables/useSearch";
import SearchHit from "../components/SearchHit.vue";
import SectionPanel from "../components/SectionPanel.vue";
import EmptyState from "../components/EmptyState.vue";

const props = defineProps<{
  seed: SearchDTO;
}>();

const search = useSearch(props.seed);

const filters = [
  ["all", "All"],
  ["issue", "Issues"],
  ["comment", "Comments"],
  ["decision", "Decisions"],
  ["review", "Reviews"],
  ["attempt_note", "Attempt notes"],
];
function changeArchived(value: boolean) {
  search.includeArchived.value = value;
  if (search.draftQuery.value.trim()) search.submit();
}

function handleNavigateIssue(target: string) {
  search.saveScrollSnapshot();
  saveSearchReturnMarker(
    target,
    `${window.location.pathname}${window.location.search}`,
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

    <p
      v-if="search.selectedFilter.value === 'multiple'"
      class="search-multi-note"
    >
      Active type filters: {{ search.committedEntityTypes.value.join(", ") }}.
      Change Type to replace.
    </p>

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
        <ul class="search-results-list" data-board-search-results>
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
.filters {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s3);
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
