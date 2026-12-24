<script setup lang="ts">
import { computed } from "vue";
import type { BoardDTO } from "../api/decoders";
import type { LiveResourceStatus } from "../composables/useLiveResource";
import { normalizeBoardGraph } from "../graph/layout";
import GraphCanvas from "../components/GraphCanvas.vue";
import { renderMermaid } from "../graph/mermaid";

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
        {{ normalized.summary.nodeCount }} nodes ·
        {{ normalized.summary.edgeCount }} edges ·
        {{ normalized.summary.entryPointCount }} entry points
      </p>
      <p v-if="status === 'stale'" class="stale-banner" role="status">
        Data may be stale. Showing last good snapshot<template
          v-if="lastSyncUTC"
        >
          from {{ lastSyncUTC }} </template
        >.
      </p>
    </header>

    <section class="board-panel">
      <div class="graph-body">
        <GraphCanvas mode="full" :graph="normalized" show-legend />
      </div>
    </section>
    <details class="board-panel mermaid-card">
      <summary>
        Mermaid source <span aria-hidden="true">&lt;/&gt;</span>
      </summary>
      <pre><code>{{ renderMermaid(normalized.nodes, normalized.edges) }}</code></pre>
    </details>
  </div>
</template>

<style scoped>
.mermaid-card summary {
  display: flex;
  justify-content: space-between;
  padding: var(--s4) var(--s5);
  cursor: pointer;
  font-weight: 600;
}
.mermaid-card pre {
  margin: 0;
  padding: var(--s4) var(--s5);
  overflow: auto;
  border-top: 1px solid var(--line);
}
.graph-page {
  display: grid;
  gap: var(--s5);
  padding-bottom: var(--s8);
  min-width: 0;
}
.graph-header {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: center;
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
