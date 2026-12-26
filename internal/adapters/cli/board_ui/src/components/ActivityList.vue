<script setup lang="ts">
import {
  formatActivityEntityType,
  type NormalizedActivityItem,
} from "../api/issue";
import EmptyState from "./EmptyState.vue";

withDefaults(
  defineProps<{
    items: NormalizedActivityItem[];
    hasMore: boolean;
    canLoadMore?: boolean;
    loadingMore?: boolean;
    loadMoreError?: string | null;
  }>(),
  {
    canLoadMore: false,
    loadingMore: false,
    loadMoreError: null,
  },
);

const emit = defineEmits<{
  (event: "load-more"): void;
}>();
</script>

<template>
  <div class="activity-list">
    <EmptyState
      v-if="!items.length"
      class="activity-empty"
      message="No activity recorded yet."
    />
    <ul v-else class="activity-items">
      <li v-for="item in items" :key="item.key" class="activity-row">
        <div class="activity-main">
          <span class="activity-kind">{{
            formatActivityEntityType(item.entityType)
          }}</span>
          <span class="activity-summary">{{ item.summary }}</span>
        </div>
        <time
          v-if="item.occurredAt"
          class="activity-time"
          :title="item.occurredAt"
          :aria-label="item.occurredAt"
          >{{ item.occurredAt.match(/\d{2}:\d{2}/)?.[0] }} UTC</time
        >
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
    </div>
    <slot name="footer-actions" />
  </div>
</template>

<style scoped>
.activity-list {
  display: grid;
  overflow-wrap: anywhere;
}
.activity-items {
  margin: 0;
  padding: 0;
  list-style: none;
}
.activity-row {
  padding: var(--s3) var(--s5);
  border-top: 1px solid var(--line);
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--s3);
}
.activity-time {
  flex: none;
  color: var(--muted);
  font: var(--small);
}
.activity-row:first-child {
  border-top: 0;
}
.activity-main {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2);
  min-width: 0;
}
.activity-kind {
  flex: none;
  padding: 1px 7px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--subtle);
  color: var(--muted);
  font: var(--small);
  white-space: nowrap;
}
.activity-summary {
  color: var(--ink);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  min-width: 0;
}
.activity-empty,
.activity-more {
  padding: var(--s4) var(--s5);
}
.activity-more {
  margin: 0;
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
