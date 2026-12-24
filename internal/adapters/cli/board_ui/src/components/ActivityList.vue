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
    <EmptyState v-if="!items.length" message="No activity recorded yet." />
    <ul v-else class="activity-items">
      <li v-for="item in items" :key="item.key" class="activity-row">
        <div class="activity-meta">
          <span class="activity-type">{{ item.entityType.replaceAll("_", " ") }}</span>
          <span v-if="item.occurredAt" class="activity-time">{{ item.occurredAt }}</span>
        </div>
        <div class="activity-summary">{{ item.summary }}</div>
      </li>
    </ul>
    <p v-if="hasMore" class="activity-more">
      More activity exists beyond this view.
    </p>
  </div>
</template>

<style scoped>
.activity-list {
  display: grid;
  gap: var(--s3);
  overflow-wrap: anywhere;
}
.activity-items {
  margin: 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: var(--s2);
}
.activity-row {
  padding: var(--s2) var(--s3);
  border-top: 1px solid var(--line);
  display: grid;
  gap: var(--s1);
}
.activity-row:first-child {
  border-top: 0;
  padding-top: 0;
}
.activity-meta {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  gap: var(--s2);
  font: var(--small);
  color: var(--muted);
}
.activity-type {
  text-transform: capitalize;
  font-weight: 500;
}
.activity-summary {
  color: var(--ink);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.activity-more {
  margin: 0;
  font: var(--small);
  color: var(--muted);
}
</style>
