<script setup lang="ts">
import type { NormalizedActivityItem } from "../api/issue";
import EmptyState from "./EmptyState.vue";

defineProps<{
  items: NormalizedActivityItem[];
  hasMore: boolean;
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
        <div class="activity-summary">{{ item.summary }}</div>
        <time
          v-if="item.occurredAt"
          class="activity-time"
          :title="item.occurredAt"
          :aria-label="item.occurredAt"
          >{{ item.occurredAt.match(/\d{2}:\d{2}/)?.[0] }} UTC</time
        >
      </li>
    </ul>
    <p v-if="hasMore" class="activity-more">
      More activity exists beyond this view.
    </p>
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
.activity-summary {
  color: var(--ink);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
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
</style>
