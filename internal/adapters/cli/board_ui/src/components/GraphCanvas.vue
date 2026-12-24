<script setup lang="ts">
import { computed, ref, useId, watch } from "vue";
import {
  layoutFullGraph,
  layoutPreviewGraph,
  selectPreviewGraph,
  type NormalizedGraph,
  type PositionedNode,
} from "../graph/layout";
import { renderMermaid } from "../graph/mermaid";
import GraphNode from "./GraphNode.vue";
import IssueLink from "./IssueLink.vue";
import EmptyState from "./EmptyState.vue";
import TruncationNotice from "./TruncationNotice.vue";

const props = withDefaults(
  defineProps<{
    graph: NormalizedGraph;
    mode: "full" | "preview";
    showMermaid?: boolean;
    showLegend?: boolean;
  }>(),
  { showMermaid: false, showLegend: false },
);

const instanceId = useId();
const markerContains = `arrow-contains-${instanceId}`;
const markerBlocks = `arrow-blocks-${instanceId}`;
const markerDuplicates = `arrow-duplicates-${instanceId}`;

const viewportRef = ref<HTMLElement | null>(null);
const zoom = ref(100);
const selectedId = ref<string | null>(null);

const previewSelection = computed(() =>
  props.mode === "preview" ? selectPreviewGraph(props.graph) : null,
);

const displayNodes = computed(() =>
  previewSelection.value ? previewSelection.value.nodes : props.graph.nodes,
);
const displayEdges = computed(() =>
  previewSelection.value ? previewSelection.value.edges : props.graph.edges,
);

const layout = computed(() =>
  props.mode === "preview"
    ? layoutPreviewGraph(displayNodes.value, displayEdges.value)
    : layoutFullGraph(displayNodes.value, displayEdges.value),
);

const retainedIds = computed(
  () => new Set(props.graph.nodes.map((node) => node.id)),
);
const unretainedEntryPoints = computed(() =>
  props.graph.entryPoints.filter((id) => !retainedIds.value.has(id)),
);

const focusedNode = computed<PositionedNode | null>(() => {
  if (!selectedId.value) return null;
  return layout.value.nodes.find((n) => n.id === selectedId.value) ?? null;
});

watch(
  () => layout.value.nodes,
  (nodes) => {
    if (selectedId.value && !nodes.some((n) => n.id === selectedId.value)) {
      selectedId.value = null;
    }
  },
);

const mermaidText = computed(() =>
  props.showMermaid
    ? renderMermaid(props.graph.nodes, props.graph.edges)
    : "",
);

const svgWidth = computed(() =>
  props.mode === "preview"
    ? layout.value.width
    : Math.round((layout.value.width * zoom.value) / 100),
);
const svgHeight = computed(() =>
  props.mode === "preview"
    ? layout.value.height
    : Math.round((layout.value.height * zoom.value) / 100),
);

function zoomIn() {
  zoom.value = Math.min(200, zoom.value + 25);
}
function zoomOut() {
  zoom.value = Math.max(25, zoom.value - 25);
}
function resetZoom() {
  zoom.value = 100;
}
function fitZoom() {
  const el = viewportRef.value;
  if (!el || layout.value.width <= 0) {
    zoom.value = 100;
    return;
  }
  const available = Math.max(200, el.clientWidth - 16);
  const raw = (available / layout.value.width) * 100;
  const stepped = Math.floor(raw / 25) * 25;
  zoom.value = Math.max(25, Math.min(200, stepped || 25));
}

function edgeMarker(type: string): string | undefined {
  if (type === "related_to") return undefined;
  if (type === "blocks") return `url(#${markerBlocks})`;
  if (type === "duplicates") return `url(#${markerDuplicates})`;
  return `url(#${markerContains})`;
}

function edgeClass(type: string): string {
  if (type === "blocks") return "edge-blocks";
  if (type === "related_to") return "edge-related";
  if (type === "duplicates") return "edge-duplicates";
  return "edge-contains";
}

function edgeDirectionText(type: string): string {
  return type === "related_to" ? "↔ related_to" : `→ ${type}`;
}

function onFocusNode(node: PositionedNode) {
  selectedId.value = node.id;
}
</script>

<template>
  <div class="graph-canvas" :data-graph-mode="mode">
    <div v-if="mode === 'preview' && graph.nodes.length" class="graph-preview-meta">
      <span>
        Showing {{ displayNodes.length }} of {{ graph.retainedNodeCount }} retained
        node(s)
      </span>
      <span v-if="graph.summary.entryPointCount > 0">
        · {{ graph.summary.entryPointCount }} entry point(s)
      </span>
    </div>

    <div v-if="mode === 'full' && layout.nodes.length" class="graph-toolbar" role="toolbar" aria-label="Graph zoom controls">
      <button type="button" class="graph-btn" :disabled="zoom <= 25" @click="zoomOut">
        Zoom out
      </button>
      <span class="zoom-readout" role="status" aria-live="polite">{{ zoom }}%</span>
      <button type="button" class="graph-btn" :disabled="zoom >= 200" @click="zoomIn">
        Zoom in
      </button>
      <button type="button" class="graph-btn" @click="resetZoom">100%</button>
      <button type="button" class="graph-btn" @click="fitZoom">Fit</button>
    </div>

    <div v-if="focusedNode" class="focused-readout" role="status">
      <IssueLink :display-id="focusedNode.displayId" :id="focusedNode.id" />
      <span> — {{ focusedNode.title }}</span>
    </div>

    <EmptyState
      v-if="!layout.nodes.length"
      message="No planning graph nodes."
    />

    <div v-else ref="viewportRef" class="graph-viewport">
      <svg
        class="graph-svg"
        :viewBox="`0 0 ${layout.width} ${layout.height}`"
        :width="svgWidth"
        :height="svgHeight"
        role="img"
        :aria-label="mode === 'preview' ? 'Planning graph preview' : 'Planning graph'"
      >
        <defs>
          <marker
            :id="markerContains"
            viewBox="0 0 10 10"
            refX="9"
            refY="5"
            markerWidth="7"
            markerHeight="7"
            orient="auto"
          >
            <path d="M0,0 L10,5 L0,10 z" class="arrow-contains" />
          </marker>
          <marker
            :id="markerBlocks"
            viewBox="0 0 10 10"
            refX="9"
            refY="5"
            markerWidth="7"
            markerHeight="7"
            orient="auto"
          >
            <path d="M0,0 L10,5 L0,10 z" class="arrow-blocks" />
          </marker>
          <marker
            :id="markerDuplicates"
            viewBox="0 0 10 10"
            refX="9"
            refY="5"
            markerWidth="7"
            markerHeight="7"
            orient="auto"
          >
            <path d="M0,0 L10,5 L0,10 z" class="arrow-duplicates" />
          </marker>
        </defs>

        <rect
          x="0"
          y="0"
          :width="layout.width"
          :height="layout.height"
          class="graph-bg"
        />

        <g class="graph-edges">
          <g v-for="edge in layout.edges" :key="edge.key">
            <path
              :d="edge.path"
              class="graph-edge"
              :class="edgeClass(edge.type)"
              :data-edge-type="edge.type"
              :data-source="edge.source_issue_id"
              :data-target="edge.target_issue_id"
              fill="none"
              :marker-end="edgeMarker(edge.type)"
            />
            <text
              v-if="edge.type === 'duplicates'"
              :x="edge.labelX"
              :y="edge.labelY"
              class="edge-label"
              text-anchor="middle"
              font-size="10"
            >
              duplicates
            </text>
          </g>
        </g>

        <g class="graph-nodes">
          <GraphNode
            v-for="node in layout.nodes"
            :key="node.id"
            :node="node"
            :selected="selectedId === node.id"
            @focus-node="onFocusNode"
          />
        </g>
      </svg>
    </div>

    <div v-if="showLegend" class="graph-legend" aria-label="Edge legend">
      <span class="legend-item"><i class="swatch-contains" aria-hidden="true"></i> contains</span>
      <span class="legend-item"><i class="swatch-blocks" aria-hidden="true"></i> blocks (dashed)</span>
      <span class="legend-item"><i class="swatch-related" aria-hidden="true"></i> related_to (dotted, undirected)</span>
      <span class="legend-item"><i class="swatch-duplicates" aria-hidden="true"></i> duplicates</span>
    </div>

    <TruncationNotice
      :truncated="graph.truncated"
      :limit="graph.retainedNodeCount || 100"
      noun="graph nodes"
    />

    <div v-if="unretainedEntryPoints.length" class="unretained-entries">
      <strong>Additional entry points outside retained graph ({{ unretainedEntryPoints.length }}):</strong>
      <ul class="entry-list">
        <li v-for="id in unretainedEntryPoints" :key="id">
          <IssueLink :id="id" />
        </li>
      </ul>
    </div>

    <details v-if="layout.edges.length" class="graph-edge-details" :open="mode === 'full'">
      <summary>Relations ({{ layout.edges.length }})</summary>
      <ul class="graph-edge-list">
        <li v-for="edge in layout.edges" :key="edge.key">
          <IssueLink :display-id="edge.sourceLabel" :id="edge.source_issue_id" />
          <span class="edge-dir"> {{ edgeDirectionText(edge.type) }} </span>
          <IssueLink :display-id="edge.targetLabel" :id="edge.target_issue_id" />
        </li>
      </ul>
    </details>

    <details v-if="showMermaid" class="graph-mermaid">
      <summary>Mermaid source</summary>
      <pre class="mermaid-pre"><code>{{ mermaidText }}</code></pre>
    </details>
  </div>
</template>

<style scoped>
.graph-canvas {
  display: grid;
  gap: var(--s3);
  min-width: 0;
}
.graph-preview-meta {
  font: var(--small);
  color: var(--muted);
}
.graph-toolbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2);
}
.graph-btn {
  min-height: 30px;
  padding: 4px 10px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  color: var(--ink);
  font: var(--small);
  cursor: pointer;
}
.graph-btn:disabled {
  opacity: 0.55;
  cursor: default;
}
.zoom-readout {
  font: var(--code);
  color: var(--muted);
  min-width: 44px;
  text-align: center;
}
.focused-readout {
  padding: var(--s2) var(--s3);
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  font: var(--small);
  color: var(--ink);
  overflow-wrap: anywhere;
}
.graph-viewport {
  overflow: auto;
  max-width: 100%;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--canvas);
}
.graph-svg {
  display: block;
}
.graph-bg {
  fill: var(--canvas);
}
.graph-edge {
  stroke-width: 1.6;
}
.edge-contains {
  stroke: var(--edge);
}
.edge-blocks {
  stroke: var(--blocked);
  stroke-dasharray: 6 4;
}
.edge-related {
  stroke: var(--muted);
  stroke-dasharray: 2 4;
}
.edge-duplicates {
  stroke: var(--review);
}
.arrow-contains {
  fill: var(--edge);
}
.arrow-blocks {
  fill: var(--blocked);
}
.arrow-duplicates {
  fill: var(--review);
}
.edge-label {
  fill: var(--review);
  font-family: var(--sans);
  font-weight: 500;
}
.graph-legend {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s3);
  font: var(--small);
  color: var(--muted);
}
.legend-item {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.legend-item i {
  display: inline-block;
  width: 18px;
  height: 0;
  border-top-width: 2px;
}
.swatch-contains {
  border-top-style: solid;
  border-top-color: var(--edge);
}
.swatch-blocks {
  border-top-style: dashed;
  border-top-color: var(--blocked);
}
.swatch-related {
  border-top-style: dotted;
  border-top-color: var(--muted);
}
.swatch-duplicates {
  border-top-style: solid;
  border-top-color: var(--review);
}
.unretained-entries {
  font: var(--small);
  color: var(--muted);
}
.entry-list,
.graph-edge-list {
  margin: var(--s2) 0 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: var(--s1);
  font: var(--small);
}
.entry-list {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s2);
}
.edge-dir {
  color: var(--muted);
  font: var(--code);
}
.graph-edge-details summary,
.graph-mermaid summary {
  cursor: pointer;
  color: var(--accent);
  font: var(--small);
  font-weight: 500;
}
.mermaid-pre {
  margin: var(--s2) 0 0;
  padding: var(--s3);
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  overflow: auto;
  max-width: 100%;
  font: var(--code);
  color: var(--ink);
}
</style>
