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
import { issueListHrefForStatus } from "../api/issues";
import StatusLabel from "./StatusLabel.vue";

const KNOWN_STATUS_SET = new Set<string>(KNOWN_STATUS_ORDER);

const props = withDefaults(
  defineProps<{
    counts: readonly StatusCountItem[];
    valid?: boolean;
    interactive?: boolean;
  }>(),
  { valid: true, interactive: true },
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
  <section class="status-counts metrics panel" aria-label="Status counts">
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
        <slot name="item" :item="item" :interactive="interactive">
          <a
            v-if="interactive && KNOWN_STATUS_SET.has(item.effective_status)"
            class="status-count-link"
            :href="issueListHrefForStatus(item.effective_status)"
            :aria-label="`${item.effective_status.replace('_', ' ')}: ${item.count} issues`"
          >
            <StatusLabel :status="item.effective_status" />
            <strong class="status-count-value">{{ item.count }}</strong>
          </a>
          <template v-else>
            <StatusLabel :status="item.effective_status" />
            <strong class="status-count-value">{{ item.count }}</strong>
          </template>
        </slot>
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
  padding: var(--s4) 0;
  list-style: none;
  display: grid;
  grid-template-columns: repeat(7, minmax(0, 1fr));
  background: var(--panel);
  border: 1px solid var(--line);
  border-radius: var(--card);
  box-shadow: var(--shadow);
}
.status-count-card {
  min-width: 0;
  padding: 0 var(--s6);
  border-left: 1px solid var(--line);
}
.status-count-link {
  display: block;
  text-decoration: none;
  color: inherit;
  border-radius: var(--control);
  margin: -4px;
  padding: 4px;
}
.status-count-link:hover {
  background: var(--subtle);
}
.status-count-link:hover .status-count-value {
  color: var(--accent);
}
.status-count-link:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: 2px;
}
.status-count-card:first-child {
  border: 0;
}
.status-count-card :deep(.status-label) {
  color: var(--muted);
}
.status-count-card :deep(.status-label.ready .icon) {
  color: var(--ready);
}
.status-count-card :deep(.status-label.running .icon) {
  color: var(--running);
}
.status-count-card :deep(.status-label.blocked .icon) {
  color: var(--blocked);
}
.status-count-card :deep(.status-label.review .icon) {
  color: var(--review);
}
.status-count-card :deep(.status-label.done .icon) {
  color: var(--done);
}
.status-count-value {
  display: block;
  margin-top: var(--s1);
  font-size: 26px;
  line-height: 30px;
  font-weight: 650;
  font-variant-numeric: tabular-nums;
  color: var(--ink);
}
@media (max-width: 1150px) {
  .status-count-card {
    padding-inline: var(--s3);
  }
}
@media (max-width: 940px) {
  .status-counts-grid {
    grid-template-columns: repeat(4, 1fr);
    row-gap: var(--s5);
  }
  .status-count-card:nth-child(5) {
    border: 0;
  }
}
@media (max-width: 720px) {
  .status-counts-grid {
    grid-template-columns: repeat(3, 1fr);
    gap: var(--s3) 0;
  }
  .status-count-card {
    padding-inline: var(--s2);
  }
  .status-count-card:nth-child(5) {
    border-left: 1px solid var(--line);
  }
  .status-count-card:nth-child(3n + 1) {
    border: 0;
  }
  .status-count-card :deep(.status-label) {
    color: var(--muted);
  }
  .status-count-card :deep(.status-label.ready .icon) {
    color: var(--ready);
  }
  .status-count-card :deep(.status-label.running .icon) {
    color: var(--running);
  }
  .status-count-card :deep(.status-label.blocked .icon) {
    color: var(--blocked);
  }
  .status-count-card :deep(.status-label.review .icon) {
    color: var(--review);
  }
  .status-count-card :deep(.status-label.done .icon) {
    color: var(--done);
  }
  .status-count-value {
    font-size: 21px;
    line-height: 24px;
  }
}
@media (max-width: 380px) {
  .status-counts-grid {
    grid-template-columns: repeat(2, 1fr);
  }
  .status-count-card:nth-child(n) {
    border: 0;
  }
}
</style>
