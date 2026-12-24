<script setup lang="ts">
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

function onFilterChange(event: Event) {
  search.changeFilter((event.target as HTMLSelectElement).value);
}

function handleNavigateIssue(target: string) {
  search.saveScrollSnapshot();
  saveSearchReturnMarker(target, `${window.location.pathname}${window.location.search}`);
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
      <div class="search-field">
        <label for="vue-search-query">Search query</label>
        <input
          id="vue-search-query"
          v-model="search.draftQuery.value"
          name="search"
          type="search"
          placeholder="Search issues, comments, decisions, reviews, notes…"
          autocomplete="off"
        />
      </div>

      <div class="search-field search-filter">
        <label for="vue-search-type">Type</label>
        <select
          id="vue-search-type"
          name="entity_type"
          :value="search.selectedFilter.value"
          @change="onFilterChange"
        >
          <option v-if="search.selectedFilter.value === 'multiple'" value="multiple" disabled>
            Multiple ({{ search.committedEntityTypes.value.length }})
          </option>
          <option value="all">All</option>
          <option value="issue">Issues</option>
          <option value="comment">Comments</option>
          <option value="decision">Decisions</option>
          <option value="review">Reviews</option>
          <option value="attempt_note">Attempt notes</option>
        </select>
      </div>

      <button type="submit" class="search-submit">
        Search
      </button>
    </form>

    <p v-if="search.selectedFilter.value === 'multiple'" class="search-multi-note">
      Active type filters: {{ search.committedEntityTypes.value.join(", ") }}. Change Type to replace.
    </p>

    <p
      class="search-status"
      data-board-search-status
      role="status"
      aria-live="polite"
    >
      {{ search.statusMessage.value }}
    </p>

    <SectionPanel
      title="Results"
      :count="search.viewState.value === 'success' ? search.results.value.length : undefined"
    >
      <template v-if="search.viewState.value === 'error' || search.viewState.value === 'invalid'">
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
        <div v-if="search.canLoadMore.value || search.appendError.value || search.viewState.value === 'loading_more'" class="search-footer-actions">
          <button
            v-if="search.appendError.value"
            type="button"
            class="search-action"
            @click="search.retry()"
          >
            Retry load more
          </button>
          <button
            v-else-if="search.canLoadMore.value || search.viewState.value === 'loading_more'"
            type="button"
            class="search-action"
            data-board-search-load-more
            :disabled="search.viewState.value === 'loading_more'"
            @click="search.loadMore()"
          >
            {{ search.viewState.value === "loading_more" ? "Loading…" : "Load more" }}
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
  align-items: end;
  gap: var(--s3);
  padding: var(--s4);
  background: var(--panel);
  border: 1px solid var(--line);
  border-radius: var(--card);
  box-shadow: var(--shadow);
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
