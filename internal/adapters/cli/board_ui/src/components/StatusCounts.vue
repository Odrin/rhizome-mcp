<script lang="ts">
export const KNOWN_STATUS_ORDER = [
  "open",
  "ready",
  "in_progress",
  "blocked",
  "review",
  "done",
  "cancelled",
] as const;

export interface StatusCountItem {
  effective_status: string;
  count: number;
}
</script>

<script setup lang="ts">
import { computed } from "vue";
import StatusLabel from "./StatusLabel.vue";

const props = withDefaults(
  defineProps<{
    counts: readonly StatusCountItem[];
    valid?: boolean;
  }>(),
  { valid: true },
);

const items = computed<StatusCountItem[]>(() => {
  if (!props.valid) {
    return [];
  }
  const byStatus = new Map<string, number>();
  for (const row of props.counts) {
    byStatus.set(
      row.effective_status,
      (byStatus.get(row.effective_status) ?? 0) + row.count,
    );
  }
  const ordered: StatusCountItem[] = KNOWN_STATUS_ORDER.map((status) => ({
    effective_status: status,
    count: byStatus.get(status) ?? 0,
  }));
  const knownSet = new Set<string>(KNOWN_STATUS_ORDER);
  for (const [status, count] of byStatus.entries()) {
    if (!knownSet.has(status)) {
      ordered.push({ effective_status: status, count });
    }
  }
  return ordered;
});
</script>

<template>
  <section class="status-counts" aria-label="Status counts">
    <p v-if="!valid" class="status-counts-unavailable">
      Status counts unavailable.
    </p>
    <ul v-else class="status-counts-grid">
      <li
        v-for="item in items"
        :key="item.effective_status"
        class="status-count-card"
        :data-status="item.effective_status"
      >
        <StatusLabel :status="item.effective_status" />
        <strong class="status-count-value">{{ item.count }}</strong>
      </li>
    </ul>
  </section>
</template>

<style scoped>
.status-counts-unavailable {
  margin: 0;
  padding: var(--s3) var(--s4);
  background: var(--panel);
  border: 1px solid var(--line);
  border-radius: var(--card);
  color: var(--muted);
}
.status-counts-grid {
  margin: 0;
  padding: 0;
  list-style: none;
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(132px, 1fr));
  gap: var(--s3);
}
.status-count-card {
  display: grid;
  gap: var(--s2);
  padding: var(--s3) var(--s4);
  background: var(--panel);
  border: 1px solid var(--line);
  border-radius: var(--card);
  box-shadow: var(--shadow);
  min-width: 0;
}
.status-count-value {
  font-size: 26px;
  line-height: 30px;
  font-weight: 650;
  font-variant-numeric: tabular-nums;
  color: var(--ink);
}
@media (max-width: 720px) {
  .status-counts-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
</style>
