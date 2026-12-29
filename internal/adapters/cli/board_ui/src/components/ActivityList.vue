<script lang="ts">
export const ACTIVITY_FILTERS = [
  { value: "all", label: "All" },
  { value: "comment", label: "Comments" },
  { value: "attempt_note", label: "Notes" },
  { value: "decision", label: "Decisions" },
  { value: "attempt", label: "Attempts" },
  { value: "review", label: "Reviews" },
  { value: "gate_evidence", label: "Gates" },
  { value: "event", label: "Events" },
] as const;

export function formatActivityTimestamp(occurredAt: string): string {
  const trimmed = occurredAt.trim();
  if (!trimmed) return "";
  const utcMatch = trimmed.match(/^(\d{4}-\d{2}-\d{2})\s+(\d{2}:\d{2})(?::\d{2})?\s+UTC$/);
  if (utcMatch) {
    return `${utcMatch[1]} ${utcMatch[2]} UTC`;
  }
  const date = new Date(trimmed);
  if (!Number.isNaN(date.getTime())) {
    return `${date.toISOString().replace("T", " ").slice(0, 16)} UTC`;
  }
  return trimmed;
}
</script>

<script setup lang="ts">
import {
  formatActivityEntityType,
  type NormalizedActivityItem,
} from "../api/issue";
import EmptyState from "./EmptyState.vue";
import MarkdownProse from "./MarkdownProse.vue";

withDefaults(
  defineProps<{
    items: NormalizedActivityItem[];
    hasMore: boolean;
    canLoadMore?: boolean;
    loading?: boolean;
    loadingMore?: boolean;
    loadMoreError?: string | null;
    showFilters?: boolean;
    activeFilter?: string;
  }>(),
  {
    canLoadMore: false,
    loading: false,
    loadingMore: false,
    loadMoreError: null,
    showFilters: false,
    activeFilter: "all",
  },
);

const emit = defineEmits<{
  (event: "load-more"): void;
  (event: "filter-change", entityType: string): void;
  (event: "retry"): void;
}>();

function isMarkdownActivity(entityType: string): boolean {
  return entityType === "comment" || entityType === "attempt_note";
}
</script>

<template>
  <div class="activity-list">
    <div
      v-if="showFilters"
      class="activity-filter-bar"
      role="group"
      aria-label="Filter activity by type"
      data-activity-filter-bar
    >
      <button
        v-for="filter in ACTIVITY_FILTERS"
        :key="filter.value"
        type="button"
        class="activity-filter-pill"
        :aria-pressed="activeFilter === filter.value"
        :data-activity-filter="filter.value"
        @click="emit('filter-change', filter.value)"
      >
        {{ filter.label }}
      </button>
    </div>

    <p v-if="loading && !items.length" class="activity-loading" role="status">
      Loading activity…
    </p>
    <EmptyState
      v-else-if="!items.length && !loadMoreError"
      class="activity-empty"
      :message="
        activeFilter !== 'all'
          ? 'No matching activity for this filter.'
          : 'No activity recorded yet.'
      "
    />
    <ul v-else-if="items.length" class="activity-items">
      <li
        v-for="item in items"
        :key="item.key"
        class="activity-row"
        :data-activity-type="item.entityType"
      >
        <div class="activity-head">
          <div class="activity-badges">
            <span class="activity-kind">{{
              formatActivityEntityType(item.entityType)
            }}</span>
            <span
              v-for="(detail, idx) in item.meta ?? []"
              :key="idx"
              class="activity-meta-chip"
              >{{ detail }}</span
            >
          </div>
          <time
            v-if="item.occurredAt"
            class="activity-time"
            :title="item.occurredAt"
            :aria-label="item.occurredAt"
            >{{ formatActivityTimestamp(item.occurredAt) }}</time
          >
        </div>
        <div v-if="item.summary" class="activity-body">
          <MarkdownProse
            v-if="isMarkdownActivity(item.entityType)"
            :content="item.summary"
            compact
          />
          <span v-else class="activity-summary">{{ item.summary }}</span>
        </div>
      </li>
    </ul>
    <p v-if="hasMore && !canLoadMore" class="activity-more">
      More activity exists beyond this view.
    </p>
    <div
      v-if="(hasMore && canLoadMore) || loadMoreError"
      class="activity-footer"
    >
      <p v-if="loadMoreError" class="history-error" role="alert" data-activity-error>
        {{ loadMoreError }}
      </p>
      <button
        v-if="hasMore && canLoadMore"
        type="button"
        class="history-btn"
        :disabled="loadingMore"
        data-load-older-activity
        @click="emit('load-more')"
      >
        {{
          loadingMore
            ? "Loading…"
            : loadMoreError
              ? "Retry loading activity"
              : "Load older activity"
        }}
      </button>
      <button
        v-else-if="loadMoreError"
        type="button"
        class="history-btn"
        :disabled="loading"
        data-retry-activity
        @click="emit('retry')"
      >
        Retry loading activity
      </button>
    </div>
    <slot name="footer-actions" />
  </div>
</template>

<style scoped>
.activity-list {
  display: grid;
  overflow-wrap: anywhere;
  min-width: 0;
}
.activity-filter-bar {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s1) var(--s2);
  padding: var(--s3) var(--s5);
  border-bottom: 1px solid var(--line);
  background: var(--subtle);
}
.activity-filter-pill {
  min-height: 28px;
  padding: 2px 10px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--panel);
  color: var(--muted);
  font: var(--small);
  font-weight: 500;
  cursor: pointer;
  white-space: nowrap;
}
.activity-filter-pill:hover {
  border-color: var(--accent);
  color: var(--ink);
}
.activity-filter-pill[aria-pressed="true"] {
  border-color: var(--accent);
  background: color-mix(in srgb, var(--accent) 12%, var(--panel));
  color: var(--accent);
  font-weight: 600;
}
.activity-filter-pill:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: 2px;
}
.activity-items {
  margin: 0;
  padding: 0;
  list-style: none;
  min-width: 0;
}
.activity-row {
  padding: var(--s3) var(--s5);
  border-top: 1px solid var(--line);
  display: grid;
  gap: var(--s2);
  min-width: 0;
}
.activity-row:first-child {
  border-top: 0;
}
.activity-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--s1) var(--s3);
  min-width: 0;
}
.activity-badges {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s1) var(--s2);
  min-width: 0;
}
.activity-time {
  flex: none;
  color: var(--muted);
  font: var(--small);
  white-space: nowrap;
}
.activity-kind {
  flex: none;
  padding: 1px 7px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--subtle);
  color: var(--ink);
  font: var(--small);
  font-weight: 500;
  white-space: nowrap;
}
.activity-meta-chip {
  flex: none;
  padding: 1px 6px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--panel);
  color: var(--muted);
  font: var(--code);
  font-size: 11px;
  white-space: nowrap;
}
.activity-body {
  min-width: 0;
  max-width: 100%;
}
.activity-summary {
  color: var(--ink);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  min-width: 0;
}
.activity-loading,
.activity-empty,
.activity-more {
  margin: 0;
  padding: var(--s4) var(--s5);
}
.activity-loading,
.activity-more {
  font: var(--small);
  color: var(--muted);
}
.activity-footer {
  display: grid;
  justify-items: start;
  gap: var(--s2);
  padding: var(--s3) var(--s5);
  border-top: 1px solid var(--line);
}
.history-error {
  margin: 0;
  font: var(--small);
  color: var(--blocked);
}
.history-btn {
  min-height: 32px;
  padding: 4px 12px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  color: var(--ink);
  font: var(--small);
  font-weight: 500;
  cursor: pointer;
}
.history-btn:disabled {
  opacity: 0.6;
  cursor: not-allowed;
}
</style>
