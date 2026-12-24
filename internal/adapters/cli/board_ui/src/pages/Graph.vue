<script setup lang="ts">
import { computed } from "vue";
import type { BoardDTO } from "../api/decoders";
import type { LiveResourceStatus } from "../composables/useLiveResource";
import { normalizeBoardGraph } from "../graph/layout";
import GraphCanvas from "../components/GraphCanvas.vue";

const props = defineProps<{
  data: BoardDTO;
  status: LiveResourceStatus;
  lastSuccess: Date | null;
}>();

const normalized = computed(() =>
  normalizeBoardGraph(props.data.planning_graph),
);

function formatUTC(value: string | Date): string {
  const date = value instanceof Date ? value : new Date(value);
  if (Number.isNaN(date.getTime())) return String(value);
  return `${date.toISOString().replace("T", " ").slice(0, 19)} UTC`;
}

const generatedUTC = computed(() => formatUTC(props.data.generated_at));
const lastSyncUTC = computed(() =>
  props.lastSuccess ? formatUTC(props.lastSuccess) : null,
);
</script>

<template>
  <div class="graph-page">
    <header class="graph-header">
      <h1>Planning graph</h1>
      <p class="graph-timestamps">
        Snapshot generated: <span class="mono">{{ generatedUTC }}</span>
        <template v-if="lastSyncUTC">
          · Last sync: <span class="mono">{{ lastSyncUTC }}</span>
        </template>
      </p>
      <p v-if="status === 'stale'" class="stale-banner" role="status">
        Data may be stale. Showing last good snapshot<template v-if="lastSyncUTC">
          from {{ lastSyncUTC }}
        </template>.
      </p>
    </header>

    <section class="board-panel">
      <h2 tabindex="-1">
        Planning graph
        <small>{{ normalized.summary.nodeCount }}</small>
      </h2>
      <div class="board-panel-body">
        <p class="graph-summary">
          {{ normalized.summary.nodeCount }} nodes,
          {{ normalized.summary.edgeCount }} edges,
          {{ normalized.summary.entryPointCount }} entry points,
          {{ normalized.summary.blockingNodeCount }} blocking nodes.
        </p>
        <GraphCanvas
          mode="full"
          :graph="normalized"
          show-mermaid
          show-legend
        />
      </div>
    </section>
  </div>
</template>

<style scoped>
.graph-page {
  display: grid;
  gap: var(--s5);
  padding-bottom: var(--s8);
  min-width: 0;
}
.graph-header {
  display: grid;
  gap: var(--s2);
}
.graph-header h1 {
  margin: 0;
  font: var(--title);
  color: var(--ink);
}
.graph-timestamps {
  margin: 0;
  font: var(--small);
  color: var(--muted);
}
.mono {
  font: var(--code);
}
.stale-banner {
  margin: 0;
  padding: var(--s2) var(--s3);
  border: 1px solid var(--blocked);
  border-radius: var(--control);
  background: color-mix(in srgb, var(--blocked) 10%, var(--panel));
  font: var(--small);
  color: var(--ink);
}
.graph-summary {
  margin: 0 0 var(--s3);
  font: var(--small);
  color: var(--muted);
}
</style>
