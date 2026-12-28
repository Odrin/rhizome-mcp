<script setup lang="ts">
import { computed, nextTick, onUnmounted, ref, useId, watch } from "vue";
import {
  applyNodePositionOverrides,
  collectContainsDescendants,
  FULL_PADDING,
  layoutFullGraph,
  layoutPreviewGraph,
  selectPreviewGraph,
  type NodePositionOffset,
  type NormalizedGraph,
  type PositionedEdge,
  type PositionedNode,
} from "../graph/layout";
import { edgeSignature } from "../graph/focus";
import { renderMermaid } from "../graph/mermaid";
import {
  clearGraphPositions,
  loadGraphPositions,
  saveGraphPositions,
} from "../graph/positions";
import GraphNode from "./GraphNode.vue";
import IssueLink from "./IssueLink.vue";
import StatusLabel from "./StatusLabel.vue";
import EmptyState from "./EmptyState.vue";
import TruncationNotice from "./TruncationNotice.vue";

const PAN_THRESHOLD_PX = 4;

const props = withDefaults(
  defineProps<{
    graph: NormalizedGraph;
    mode: "full" | "preview";
    showMermaid?: boolean;
    showLegend?: boolean;
    focusNodeId?: string | null;
    highlightedNodeIds?: ReadonlySet<string> | null;
    highlightedEdgeSigs?: ReadonlySet<string> | null;
    resetToken?: number;
    projectId?: string;
    scopeKey?: string;
  }>(),
  {
    showMermaid: false,
    showLegend: false,
    focusNodeId: null,
    highlightedNodeIds: null,
    highlightedEdgeSigs: null,
    resetToken: 0,
    projectId: "",
    scopeKey: "",
  },
);

const emit = defineEmits<{
  (event: "select-node", node: PositionedNode): void;
  (event: "clear-focus"): void;
}>();

const instanceId = useId();
const markerContains = `arrow-contains-${instanceId}`;
const markerBlocks = `arrow-blocks-${instanceId}`;
const markerDuplicates = `arrow-duplicates-${instanceId}`;

const viewportRef = ref<HTMLElement | null>(null);
const svgRef = ref<SVGSVGElement | null>(null);
const zoom = ref(100);
const selectedId = ref<string | null>(null);
const hoveredId = ref<string | null>(null);
const isPanning = ref(false);
const positionOverrides = ref<Record<string, NodePositionOffset>>({});
const draggingNodeIds = ref<ReadonlySet<string>>(new Set());
const hasPositionOverrides = computed(() => {
  const current = positionOverrides.value;
  const keys = Object.keys(current);
  if (keys.length === 0) return false;
  const present = new Set(baseLayout.value.nodes.map((n) => n.id));
  return keys.some((id) => present.has(id));
});

interface PanState {
  pointerId: number;
  startX: number;
  startY: number;
  startScrollLeft: number;
  startScrollTop: number;
  dragging: boolean;
}
interface NodeDragItem {
  id: string;
  baseX: number;
  baseY: number;
  initialDx: number;
  initialDy: number;
}
interface NodeDragState {
  pointerId: number;
  startClientX: number;
  startClientY: number;
  nodes: NodeDragItem[];
  dragging: boolean;
}
let activePan: PanState | null = null;
let activeNodeDrag: NodeDragState | null = null;
let suppressNextClick = false;
let suppressTimer: ReturnType<typeof globalThis.setTimeout> | null = null;
let persistTimer: ReturnType<typeof globalThis.setTimeout> | null = null;
let globalDragListenersAttached = false;

const previewSelection = computed(() =>
  props.mode === "preview" ? selectPreviewGraph(props.graph) : null,
);

const displayNodes = computed(() =>
  previewSelection.value ? previewSelection.value.nodes : props.graph.nodes,
);
const displayEdges = computed(() =>
  previewSelection.value ? previewSelection.value.edges : props.graph.edges,
);

const baseLayout = computed(() =>
  props.mode === "preview"
    ? layoutPreviewGraph(displayNodes.value, displayEdges.value)
    : layoutFullGraph(displayNodes.value, displayEdges.value),
);

const layout = computed(() =>
  props.mode === "preview"
    ? baseLayout.value
    : applyNodePositionOverrides(baseLayout.value, positionOverrides.value),
);

const retainedIds = computed(
  () => new Set(props.graph.nodes.map((node) => node.id)),
);
const unretainedEntryPoints = computed(() =>
  props.graph.entryPoints.filter((id) => !retainedIds.value.has(id)),
);

const readoutNode = computed<PositionedNode | null>(() => {
  // Pinned focus or pinned selection never gets hijacked by transient hover.
  if (props.focusNodeId) {
    return layout.value.nodes.find((n) => n.id === props.focusNodeId) ?? null;
  }
  if (selectedId.value) {
    return layout.value.nodes.find((n) => n.id === selectedId.value) ?? null;
  }
  if (hoveredId.value) {
    return layout.value.nodes.find((n) => n.id === hoveredId.value) ?? null;
  }
  return null;
});

const hasFocus = computed(() =>
  Boolean(props.focusNodeId && props.highlightedNodeIds?.size),
);

function isEdgeHighlighted(edge: PositionedEdge): boolean {
  return Boolean(
    hasFocus.value && props.highlightedEdgeSigs?.has(edgeSignature(edge)),
  );
}

function isEdgeDimmed(edge: PositionedEdge): boolean {
  return Boolean(hasFocus.value && !isEdgeHighlighted(edge));
}

function pruneOverridesForCurrentNodes(
  overrides: Readonly<Record<string, NodePositionOffset>>,
): Record<string, NodePositionOffset> {
  const validIds = new Set(baseLayout.value.nodes.map((n) => n.id));
  const next: Record<string, NodePositionOffset> = {};
  for (const [id, offset] of Object.entries(overrides)) {
    if (validIds.has(id)) {
      next[id] = offset;
    }
  }
  return next;
}

function clearPersistTimer() {
  if (persistTimer !== null) {
    globalThis.clearTimeout(persistTimer);
    persistTimer = null;
  }
}

function persistPositionsNow() {
  clearPersistTimer();
  if (props.mode !== "full" || !props.projectId) return;
  const pruned = pruneOverridesForCurrentNodes(positionOverrides.value);
  saveGraphPositions(props.projectId, props.scopeKey, pruned);
}

function schedulePersistPositions() {
  clearPersistTimer();
  persistTimer = globalThis.setTimeout(() => {
    persistTimer = null;
    persistPositionsNow();
  }, 120);
}

function detachGlobalDragEndListeners() {
  if (!globalDragListenersAttached || typeof window === "undefined") return;
  window.removeEventListener("pointerup", endPan);
  window.removeEventListener("pointercancel", endPan);
  globalDragListenersAttached = false;
}

function attachGlobalDragEndListeners() {
  if (globalDragListenersAttached || typeof window === "undefined") return;
  window.addEventListener("pointerup", endPan);
  window.addEventListener("pointercancel", endPan);
  globalDragListenersAttached = true;
}

function hydratePositions() {
  clearPersistTimer();
  if (props.mode !== "full" || !props.projectId) {
    positionOverrides.value = {};
    return;
  }
  positionOverrides.value = loadGraphPositions(props.projectId, props.scopeKey);
}

function resetLayout() {
  clearPersistTimer();
  detachGlobalDragEndListeners();
  positionOverrides.value = {};
  draggingNodeIds.value = new Set();
  activeNodeDrag = null;
  if (props.mode === "full" && props.projectId) {
    clearGraphPositions(props.projectId, props.scopeKey);
  }
}

watch(
  () => baseLayout.value.nodes,
  (nodes) => {
    const validIds = new Set(nodes.map((n) => n.id));
    if (selectedId.value && !validIds.has(selectedId.value)) {
      selectedId.value = null;
    }
    if (hoveredId.value && !validIds.has(hoveredId.value)) {
      hoveredId.value = null;
    }
    if (
      activeNodeDrag &&
      !activeNodeDrag.nodes.every((item) => validIds.has(item.id))
    ) {
      activeNodeDrag = null;
      draggingNodeIds.value = new Set();
    }
  },
);

watch(
  () => props.focusNodeId,
  async (next) => {
    if (!next || props.mode !== "full") return;
    await nextTick();
    const el = viewportRef.value;
    const node = layout.value.nodes.find((n) => n.id === next);
    if (!el || !node) return;
    const scale = zoom.value / 100;
    const centerX = (node.x + node.width / 2) * scale;
    const centerY = (node.y + node.height / 2) * scale;
    el.scrollTo({
      left: Math.max(0, centerX - el.clientWidth / 2),
      top: Math.max(0, centerY - el.clientHeight / 2),
    });
  },
);

watch(
  () => props.resetToken,
  async (next, prev) => {
    if (next === prev) return;
    zoom.value = 100;
    selectedId.value = null;
    hoveredId.value = null;
    await nextTick();
    viewportRef.value?.scrollTo({ left: 0, top: 0 });
  },
);

watch(
  [() => props.projectId, () => props.scopeKey],
  () => {
    activeNodeDrag = null;
    draggingNodeIds.value = new Set();
    hydratePositions();
  },
  { immediate: true },
);

const mermaidText = computed(() =>
  props.showMermaid ? renderMermaid(props.graph.nodes, props.graph.edges) : "",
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
  if (!props.focusNodeId) {
    selectedId.value = node.id;
  }
}

function onHoverNode(node: PositionedNode) {
  hoveredId.value = node.id;
}

function onHoverLeave(node: PositionedNode) {
  if (hoveredId.value === node.id) {
    hoveredId.value = null;
  }
}

function onSelectNode(node: PositionedNode) {
  selectedId.value = node.id;
  emit("select-node", node);
}

function clearSuppressTimer() {
  if (suppressTimer !== null) {
    globalThis.clearTimeout(suppressTimer);
    suppressTimer = null;
  }
}

function onNodePointerDown(payload: {
  node: PositionedNode;
  event: PointerEvent;
}) {
  if (props.mode !== "full" || payload.event.button !== 0) return;
  const baseById = new Map(baseLayout.value.nodes.map((n) => [n.id, n]));
  if (!baseById.has(payload.node.id)) return;
  const groupIds = payload.event.shiftKey
    ? collectContainsDescendants(
        payload.node.id,
        baseLayout.value.nodes,
        displayEdges.value,
      )
    : [payload.node.id];
  const ids = groupIds.length > 0 ? groupIds : [payload.node.id];
  const items: NodeDragItem[] = [];
  for (const id of ids) {
    const baseNode = baseById.get(id);
    if (!baseNode) continue;
    const existing = positionOverrides.value[id];
    items.push({
      id,
      baseX: baseNode.x,
      baseY: baseNode.y,
      initialDx: existing?.dx ?? 0,
      initialDy: existing?.dy ?? 0,
    });
  }
  if (items.length === 0) return;
  activeNodeDrag = {
    pointerId: payload.event.pointerId,
    startClientX: payload.event.clientX,
    startClientY: payload.event.clientY,
    nodes: items,
    dragging: false,
  };
  attachGlobalDragEndListeners();
}

function onPointerDown(event: PointerEvent) {
  if (props.mode !== "full" || event.button !== 0) return;
  const el = viewportRef.value;
  if (!el) return;
  activePan = {
    pointerId: event.pointerId,
    startX: event.clientX,
    startY: event.clientY,
    startScrollLeft: el.scrollLeft,
    startScrollTop: el.scrollTop,
    dragging: false,
  };
}

function onPointerMove(event: PointerEvent) {
  if (activeNodeDrag && event.pointerId === activeNodeDrag.pointerId) {
    const dxPx = event.clientX - activeNodeDrag.startClientX;
    const dyPx = event.clientY - activeNodeDrag.startClientY;
    if (!activeNodeDrag.dragging) {
      if (Math.hypot(dxPx, dyPx) < PAN_THRESHOLD_PX) return;
      activeNodeDrag.dragging = true;
      draggingNodeIds.value = new Set(activeNodeDrag.nodes.map((n) => n.id));
      try {
        viewportRef.value?.setPointerCapture?.(event.pointerId);
      } catch {
        // Ignore synthetic events without active pointer capture.
      }
    }
    const scale = zoom.value / 100;
    let groupDeltaX = dxPx / scale;
    let groupDeltaY = dyPx / scale;
    for (const item of activeNodeDrag.nodes) {
      const minDeltaX = FULL_PADDING - (item.baseX + item.initialDx);
      const minDeltaY = FULL_PADDING - (item.baseY + item.initialDy);
      if (groupDeltaX < minDeltaX) groupDeltaX = minDeltaX;
      if (groupDeltaY < minDeltaY) groupDeltaY = minDeltaY;
    }
    const nextOverrides: Record<string, NodePositionOffset> = {
      ...positionOverrides.value,
    };
    for (const item of activeNodeDrag.nodes) {
      const nextDx = Math.round((item.initialDx + groupDeltaX) * 100) / 100;
      const nextDy = Math.round((item.initialDy + groupDeltaY) * 100) / 100;
      if (nextDx === 0 && nextDy === 0) {
        delete nextOverrides[item.id];
      } else {
        nextOverrides[item.id] = { dx: nextDx, dy: nextDy };
      }
    }
    positionOverrides.value = nextOverrides;
    schedulePersistPositions();
    return;
  }

  if (!activePan || event.pointerId !== activePan.pointerId) return;
  const el = viewportRef.value;
  if (!el) return;
  const dx = event.clientX - activePan.startX;
  const dy = event.clientY - activePan.startY;
  if (!activePan.dragging) {
    if (Math.hypot(dx, dy) < PAN_THRESHOLD_PX) return;
    activePan.dragging = true;
    isPanning.value = true;
    try {
      el.setPointerCapture?.(event.pointerId);
    } catch {
      // Ignore synthetic events without active pointer capture.
    }
  }
  el.scrollLeft = activePan.startScrollLeft - dx;
  el.scrollTop = activePan.startScrollTop - dy;
}

function endPan(event: PointerEvent) {
  if (activeNodeDrag && event.pointerId === activeNodeDrag.pointerId) {
    const el = viewportRef.value;
    const wasDragging = activeNodeDrag.dragging;
    const pointerId = activeNodeDrag.pointerId;
    activeNodeDrag = null;
    draggingNodeIds.value = new Set();
    detachGlobalDragEndListeners();
    if (wasDragging) {
      persistPositionsNow();
      suppressNextClick = true;
      clearSuppressTimer();
      suppressTimer = globalThis.setTimeout(() => {
        suppressNextClick = false;
        suppressTimer = null;
      }, 0);
      try {
        if (el?.hasPointerCapture?.(pointerId)) {
          el.releasePointerCapture(pointerId);
        }
      } catch {
        // Ignore synthetic events.
      }
    }
    return;
  }

  if (!activePan || event.pointerId !== activePan.pointerId) return;
  const el = viewportRef.value;
  const wasDragging = activePan.dragging;
  if (wasDragging) {
    suppressNextClick = true;
    clearSuppressTimer();
    suppressTimer = globalThis.setTimeout(() => {
      suppressNextClick = false;
      suppressTimer = null;
    }, 0);
    try {
      if (el?.hasPointerCapture?.(event.pointerId)) {
        el.releasePointerCapture(event.pointerId);
      }
    } catch {
      // Ignore synthetic events.
    }
  }
  activePan = null;
  isPanning.value = false;
}

function onViewportClickCapture(event: MouseEvent) {
  if (!suppressNextClick) return;
  event.preventDefault();
  event.stopPropagation();
  suppressNextClick = false;
  clearSuppressTimer();
}

async function onViewportWheel(event: WheelEvent) {
  if (props.mode !== "full" || !(event.ctrlKey || event.metaKey)) return;
  const el = viewportRef.value;
  if (!el || event.deltaY === 0) return;
  event.preventDefault();

  const prevZoom = zoom.value;
  const factor = Math.exp(-event.deltaY * 0.002);
  let nextZoom = Math.round(Math.max(25, Math.min(200, prevZoom * factor)));
  if (nextZoom === prevZoom) {
    nextZoom = Math.max(
      25,
      Math.min(200, prevZoom + (event.deltaY < 0 ? 1 : -1)),
    );
  }
  if (nextZoom === prevZoom) return;

  const svgEl = svgRef.value;
  const svgRect = svgEl ? svgEl.getBoundingClientRect() : el.getBoundingClientRect();
  const oldScale = prevZoom / 100;
  const graphX = (event.clientX - svgRect.left) / oldScale;
  const graphY = (event.clientY - svgRect.top) / oldScale;

  zoom.value = nextZoom;
  await nextTick();
  const newScale = nextZoom / 100;
  const newSvgRect = svgRef.value?.getBoundingClientRect();
  if (newSvgRect) {
    el.scrollLeft += newSvgRect.left + graphX * newScale - event.clientX;
    el.scrollTop += newSvgRect.top + graphY * newScale - event.clientY;
  }
}

watch(viewportRef, (el, _prev, onCleanup) => {
  if (!el) return;
  const listener = (event: WheelEvent) => {
    void onViewportWheel(event);
  };
  el.addEventListener("wheel", listener, { passive: false });
  onCleanup(() => {
    el.removeEventListener("wheel", listener);
  });
});

onUnmounted(() => {
  clearSuppressTimer();
  clearPersistTimer();
  detachGlobalDragEndListeners();
});
</script>

<template>
  <div
    class="graph-canvas"
    :data-graph-mode="mode"
    @keydown.escape="if (focusNodeId) emit('clear-focus');"
  >
    <div
      v-if="mode === 'full' && layout.nodes.length"
      class="graph-toolbar"
      role="toolbar"
      aria-label="Graph zoom controls"
    >
      <span class="edge-key" data-graph-edge-legend
        ><span><i class="legend-line contains"></i> Parent → child</span
        ><span><i class="legend-line blocks"></i> Blocks</span
        ><span><i class="legend-line related"></i> Related</span
        ><span><i class="legend-line duplicates"></i> Duplicates</span></span
      ><slot name="toolbar-controls" />
      <button
        type="button"
        class="graph-btn"
        aria-label="Zoom out"
        :disabled="zoom <= 25"
        @click="zoomOut"
      >
        −
      </button>
      <span class="zoom-readout" role="status" aria-live="polite"
        >{{ zoom }}%</span
      >
      <button
        type="button"
        class="graph-btn"
        aria-label="Zoom in"
        :disabled="zoom >= 200"
        @click="zoomIn"
      >
        +
      </button>
      <button type="button" class="graph-btn" aria-label="Fit" @click="fitZoom">
        <svg class="icon" viewBox="0 0 24 24" aria-hidden="true">
          <path d="M4 9V4h5m6 0h5v5M4 15v5h5m6 0h5v-5" />
        </svg>
      </button>
      <button
        type="button"
        class="graph-btn"
        data-graph-reset-layout
        :disabled="!hasPositionOverrides"
        @click="resetLayout"
      >
        Reset layout
      </button>
      <span class="drag-hint" data-graph-drag-hint>Shift+drag moves subtree</span>
    </div>

    <EmptyState
      v-if="!layout.nodes.length"
      message="No planning graph nodes."
    />

    <div
      v-else
      ref="viewportRef"
      class="graph-viewport"
      :class="{
        'is-panning': isPanning,
        'is-dragging-node': draggingNodeIds.size > 0,
      }"
      @pointerdown="onPointerDown"
      @pointermove="onPointerMove"
      @pointerup="endPan"
      @pointercancel="endPan"
      @lostpointercapture="endPan"
      @click.capture="onViewportClickCapture"
    >
      <svg
        ref="svgRef"
        class="graph-svg"
        :viewBox="`0 0 ${layout.width} ${layout.height}`"
        :width="svgWidth"
        :height="svgHeight"
        role="img"
        :aria-label="
          mode === 'preview' ? 'Planning graph preview' : 'Planning graph'
        "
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
              :class="[
                edgeClass(edge.type),
                {
                  'edge-highlighted': isEdgeHighlighted(edge),
                  'edge-dimmed': isEdgeDimmed(edge),
                },
              ]"
              :data-edge-type="edge.type"
              :data-source="edge.source_issue_id"
              :data-target="edge.target_issue_id"
              :data-edge-focused="isEdgeHighlighted(edge) ? 'true' : undefined"
              :data-edge-dimmed="isEdgeDimmed(edge) ? 'true' : undefined"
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
            :mode="mode"
            :selected="selectedId === node.id"
            :hovered="hoveredId === node.id"
            :focused="Boolean(hasFocus && focusNodeId === node.id)"
            :connected="
              Boolean(
                hasFocus &&
                  focusNodeId !== node.id &&
                  highlightedNodeIds?.has(node.id),
              )
            "
            :dimmed="Boolean(hasFocus && !highlightedNodeIds?.has(node.id))"
            :dragging="draggingNodeIds.has(node.id)"
            @focus-node="onFocusNode"
            @hover-node="onHoverNode"
            @hover-leave="onHoverLeave"
            @pointerdown-node="onNodePointerDown"
            @select-node="onSelectNode"
          />
        </g>
      </svg>
    </div>

    <div v-if="readoutNode" class="focused-readout" role="status">
      <IssueLink :display-id="readoutNode.displayId" :id="readoutNode.id" />
      <span> — {{ readoutNode.title }}</span>
      <button
        v-if="mode === 'full' && readoutNode.id !== focusNodeId"
        type="button"
        class="graph-btn readout-focus-btn"
        @click="onSelectNode(readoutNode)"
      >
        Focus in graph
      </button>
    </div>

    <div v-if="mode === 'preview'" class="preview-legend" data-graph-edge-legend>
      <span><i class="legend-line contains"></i> Parent → child</span
      ><span><i class="legend-line blocks"></i> Blocks</span
      ><span><i class="legend-line related"></i> Related</span
      ><span><i class="legend-line duplicates"></i> Duplicates</span>
    </div>
    <div v-if="showLegend" class="graph-legend" aria-label="Status legend">
      <StatusLabel
        v-for="status in ['open', 'ready', 'in_progress', 'blocked', 'review']"
        :key="status"
        :status="status"
      />
    </div>

    <TruncationNotice
      :truncated="graph.truncated"
      :limit="graph.retainedNodeCount || 100"
      noun="graph nodes"
    />

    <div v-if="unretainedEntryPoints.length" class="unretained-entries">
      <strong
        >Additional entry points outside retained graph ({{
          unretainedEntryPoints.length
        }}):</strong
      >
      <ul class="entry-list">
        <li v-for="id in unretainedEntryPoints" :key="id">
          <IssueLink :id="id" />
        </li>
      </ul>
    </div>

    <details
      v-if="mode === 'full' && layout.edges.length"
      class="graph-edge-details"
    >
      <summary>Relations ({{ layout.edges.length }})</summary>
      <ul class="graph-edge-list">
        <li v-for="edge in layout.edges" :key="edge.key">
          <IssueLink
            :display-id="edge.sourceLabel"
            :id="edge.source_issue_id"
          />
          <span class="edge-dir"> {{ edgeDirectionText(edge.type) }} </span>
          <IssueLink
            :display-id="edge.targetLabel"
            :id="edge.target_issue_id"
          />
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
  min-width: 0;
}
.legend-line {
  display: inline-block;
  width: 20px;
  border-top: 2px solid var(--edge);
  vertical-align: middle;
}
.legend-line.blocks {
  border-top: 2px dashed var(--blocked);
}
.legend-line.related {
  border-top: 2px dotted var(--muted);
}
.legend-line.duplicates {
  border-top: 2px solid var(--review);
}
.preview-legend {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: var(--s2) var(--s4);
  text-align: center;
  padding: var(--s3);
  border-bottom: 1px solid var(--line);
  color: var(--muted);
  font: var(--small);
}
.edge-key {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s2) var(--s4);
  margin-right: auto;
  color: var(--muted);
  font: var(--small);
}
.graph-toolbar {
  padding: var(--s3);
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
.drag-hint {
  font: var(--small);
  color: var(--muted);
}
@media (max-width: 720px) {
  .drag-hint {
    display: none;
  }
}
.focused-readout {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2);
  padding: var(--s2) var(--s3);
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  font: var(--small);
  color: var(--ink);
  overflow-wrap: anywhere;
}
.readout-focus-btn {
  margin-left: auto;
}
.graph-viewport {
  overflow: auto;
  max-width: 100%;
  border-block: 1px solid var(--line);
  background:
    radial-gradient(
        color-mix(in srgb, var(--muted) 23%, transparent) 0.8px,
        transparent 1px
      )
      center/16px 16px,
    var(--canvas);
}
.graph-canvas[data-graph-mode="full"] .graph-viewport {
  min-height: 536px;
  display: flex;
  align-items: center;
  cursor: grab;
}
.graph-canvas[data-graph-mode="full"] .graph-viewport.is-panning,
.graph-canvas[data-graph-mode="full"] .graph-viewport.is-dragging-node {
  cursor: grabbing;
  user-select: none;
}
.graph-canvas[data-graph-mode="full"] .graph-svg {
  margin: auto;
  flex: none;
}
.graph-svg {
  display: block;
}
.graph-bg {
  fill: transparent;
}
.graph-edge {
  stroke-width: 1.6;
  stroke-linecap: round;
  stroke-linejoin: round;
}
.graph-edge.edge-dimmed {
  opacity: 0.18;
}
.graph-edge.edge-highlighted {
  stroke-width: 2.5;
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
  gap: var(--s5);
  justify-content: center;
  padding: var(--s5);
  font: var(--small);
  color: var(--muted);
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
.graph-edge-details,
.graph-mermaid {
  padding: var(--s3) var(--s5);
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
