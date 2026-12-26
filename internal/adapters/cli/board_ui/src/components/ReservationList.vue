<script setup lang="ts">
import type { NormalizedReservation } from "../api/issue";
import EmptyState from "./EmptyState.vue";

withDefaults(
  defineProps<{
    reservations: NormalizedReservation[];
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
  <div class="reservation-list">
    <EmptyState
      v-if="!reservations.length"
      message="No reservations recorded."
    />
    <ul v-else class="reservation-items">
      <li v-for="item in reservations" :key="item.id" class="reservation-row">
        <div class="reservation-head">
          <span class="reservation-kind">{{ item.kind }}</span>
          <span class="reservation-status" :class="item.status">{{
            item.status
          }}</span>
        </div>
        <code class="reservation-path">{{ item.displayValue }}</code>
        <div class="reservation-times">
          <span>Created: {{ item.createdAt }}</span>
          <span v-if="item.releasedAt"> · Released: {{ item.releasedAt }}</span>
          <span v-if="item.releaseReason"> ({{ item.releaseReason }})</span>
        </div>
      </li>
    </ul>
    <p v-if="hasMore && !canLoadMore" class="reservation-more">
      More reservations exist beyond this view.
    </p>
    <div
      v-if="(hasMore && canLoadMore) || loadMoreError"
      class="reservation-footer"
    >
      <p
        v-if="loadMoreError"
        class="history-error"
        role="alert"
        data-reservations-error
      >
        {{ loadMoreError }}
      </p>
      <button
        v-if="hasMore && canLoadMore"
        type="button"
        class="history-btn"
        :disabled="loadingMore"
        data-load-older-reservations
        @click="emit('load-more')"
      >
        {{
          loadingMore
            ? "Loading…"
            : loadMoreError
              ? "Retry loading reservations"
              : "Load older reservations"
        }}
      </button>
    </div>
    <slot name="footer-actions" />
  </div>
</template>

<style scoped>
.reservation-list {
  display: grid;
  gap: var(--s3);
  overflow-wrap: anywhere;
}
.reservation-items {
  margin: 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: var(--s2);
}
.reservation-row {
  padding: var(--s2) var(--s3);
  border: 1px solid var(--line);
  border-radius: var(--control);
  display: grid;
  gap: var(--s1);
  min-width: 0;
}
.reservation-head {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s2);
  font: var(--small);
  color: var(--muted);
}
.reservation-kind {
  font-weight: 600;
  color: var(--ink);
}
.reservation-status.active {
  color: var(--accent);
}
.reservation-path {
  font: var(--code);
  color: var(--ink);
  overflow-wrap: anywhere;
  word-break: break-word;
}
.reservation-times {
  font: var(--small);
  color: var(--muted);
}
.reservation-more {
  margin: 0;
  font: var(--small);
  color: var(--muted);
}
.reservation-footer {
  display: grid;
  justify-items: start;
  gap: var(--s2);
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
