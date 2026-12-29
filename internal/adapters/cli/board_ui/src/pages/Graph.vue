<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, useId, watch } from "vue";
import type { BoardDTO } from "../api/decoders";
import {
  buildGraphQueryParams,
  fetchScopedGraph,
  GraphAPIError,
  normalizeBoardGraphAPI,
  type BoardGraphAPIDTO,
  type GraphScopeParams,
} from "../api/graph";
import { saveBoardReturnContext } from "../api/issue";
import type { IssueListItemDTO } from "../api/issues";
import type { LiveResourceStatus } from "../composables/useLiveResource";
import { normalizeBoardGraph, type NormalizedGraph } from "../graph/layout";
import { computeBlockerImpact } from "../graph/impact";
import {
  buildGraphHash,
  computeGraphFocus,
  defaultGraphHashState,
  GRAPH_RELATION_TYPES,
  isDefaultGraphScope,
  normalizeIssueLookupId,
  parseGraphHash,
  resolveGraphNode,
  suggestGraphNodes,
  type GraphHashState,
  type GraphRelationType,
} from "../graph/focus";
import { renderMermaid } from "../graph/mermaid";
import {
  selectRegistryIssuePromptActions,
  type RegistryIssuePromptSelection,
} from "../prompts/selectPromptActions";
import CopyButton from "../components/CopyButton.vue";
import CopyPromptButton from "../components/CopyPromptButton.vue";
import GraphCanvas from "../components/GraphCanvas.vue";
import IssueLink from "../components/IssueLink.vue";
import StatusLabel from "../components/StatusLabel.vue";

export interface KnownEpicOption {
  id: string;
  displayId: string;
  title: string;
}

type ScopeMode = "all" | "epic" | "root";

const props = withDefaults(
  defineProps<{
    data: BoardDTO;
    status: LiveResourceStatus;
    lastSuccess: Date | null;
    projectId?: string;
    boardRevision?: string;
    knownEpics?: KnownEpicOption[];
  }>(),
  {
    projectId: undefined,
    boardRevision: "",
    knownEpics: () => [],
  },
);

const scopeSelectId = useId();
const targetInputId = useId();
const epicSelectId = useId();
const depthSelectId = useId();
const terminalCheckboxId = useId();
const targetDatalistId = useId();

const draftInput = ref("");
const targetDraft = ref("");
const scopeMode = ref<ScopeMode>("all");
const activeState = ref<GraphHashState>(defaultGraphHashState());
const hideAllNonHierarchy = ref(false);
const resetToken = ref(0);

const scopedData = ref<BoardGraphAPIDTO | null>(null);
const scopeLoading = ref(false);
const scopeError = ref<{
  status: number | null;
  message: string;
  missingDetailHref: string | null;
  missingLabel: string | null;
} | null>(null);

const scopeCache = new Map<
  string,
  { etag: string | null; data: BoardGraphAPIDTO }
>();
let activeAbort: AbortController | null = null;
let fetchSeq = 0;

const effectiveProjectId = computed(() => props.projectId ?? props.data.project_id);

const epicOptions = computed<KnownEpicOption[]>(() => {
  if (props.knownEpics.length > 0) return props.knownEpics;
  const list: KnownEpicOption[] = [];
  for (const node of props.data.planning_graph.nodes) {
    if (String(node.type ?? "").toLowerCase() !== "epic") continue;
    const id = typeof node.id === "string" ? node.id.trim() : "";
    const displayId =
      typeof node.display_id === "string" && node.display_id.trim()
        ? node.display_id.trim()
        : id;
    if (!id) continue;
    list.push({
      id,
      displayId,
      title: typeof node.title === "string" ? node.title : displayId,
    });
  }
  return list.sort((a, b) =>
    a.displayId.localeCompare(b.displayId, undefined, { numeric: true }),
  );
});

const datalistNodes = computed(() => {
  if (scopeMode.value === "epic") {
    return epicOptions.value.map((epic) => ({
      value: epic.displayId,
      label: `${epic.displayId} — ${epic.title}`,
    }));
  }
  return props.data.planning_graph.nodes
    .map((node) => {
      const id = typeof node.id === "string" ? node.id.trim() : "";
      const displayId =
        typeof node.display_id === "string" && node.display_id.trim()
          ? node.display_id.trim()
          : id;
      const title = typeof node.title === "string" ? node.title : displayId;
      return { value: displayId, label: `${displayId} — ${title}` };
    })
    .filter((entry) => Boolean(entry.value));
});

const selectedKnownEpic = computed(() => {
  const current = targetDraft.value.trim().toUpperCase();
  if (!current) return "";
  const match = epicOptions.value.find(
    (epic) =>
      epic.displayId.toUpperCase() === current ||
      epic.id.toUpperCase() === current,
  );
  return match ? match.displayId : "__custom__";
});

const usesDefaultSnapshot = computed(() =>
  isDefaultGraphScope(activeState.value),
);

const scopeParams = computed<GraphScopeParams>(() => {
  const params: GraphScopeParams = {};
  if (activeState.value.epic) {
    params.epic = activeState.value.epic;
  } else if (activeState.value.root) {
    params.root = activeState.value.root;
    if (activeState.value.depth !== null) {
      params.depth = activeState.value.depth;
    }
  } else if (activeState.value.depth !== null) {
    params.depth = activeState.value.depth;
  }
  if (activeState.value.includeTerminal) {
    params.includeTerminal = true;
  }
  if (!activeState.value.includeHierarchy) {
    params.includeHierarchy = false;
  }
  if (activeState.value.relationTypes.length > 0) {
    params.relationTypes = [...activeState.value.relationTypes];
  }
  return params;
});

const activeScopeKey = computed(() => {
  if (usesDefaultSnapshot.value) return "";
  return buildGraphQueryParams(scopeParams.value).toString();
});

function abortScopedFetch(): void {
  if (activeAbort) {
    activeAbort.abort();
    activeAbort = null;
  }
}

async function loadScopedGraph(options: { revalidate?: boolean } = {}): Promise<void> {
  if (usesDefaultSnapshot.value) {
    abortScopedFetch();
    scopeLoading.value = false;
    scopeError.value = null;
    scopedData.value = null;
    return;
  }

  const key = activeScopeKey.value;
  const cached = scopeCache.get(key) ?? null;
  if (cached) {
    scopedData.value = cached.data;
    scopeError.value = null;
  } else if (!options.revalidate) {
    scopedData.value = null;
    scopeError.value = null;
  }

  abortScopedFetch();
  const seq = ++fetchSeq;
  const controller = new AbortController();
  activeAbort = controller;
  scopeLoading.value = true;

  try {
    const result = await fetchScopedGraph(
      scopeParams.value,
      cached?.etag ?? null,
      controller.signal,
    );
    if (seq !== fetchSeq) return;
    if (result.notModified) {
      if (cached) {
        scopeCache.set(key, {
          etag: result.etag ?? cached.etag,
          data: cached.data,
        });
        scopedData.value = cached.data;
      }
      scopeError.value = null;
    } else {
      scopeCache.set(key, { etag: result.etag, data: result.data });
      scopedData.value = result.data;
      scopeError.value = null;
    }
  } catch (err) {
    if (seq !== fetchSeq) return;
    if (err instanceof DOMException && err.name === "AbortError") return;
    const status = err instanceof GraphAPIError ? err.status : null;
    const message =
      err instanceof Error && err.message.trim()
        ? err.message.trim()
        : "Failed to load scoped graph.";
    const rawTarget = activeState.value.epic ?? activeState.value.root ?? "";
    const lookupId = rawTarget ? normalizeIssueLookupId(rawTarget) : null;
    scopeError.value = {
      status,
      message,
      missingLabel: status === 404 ? lookupId ?? rawTarget : null,
      missingDetailHref:
        status === 404 && lookupId
          ? `/issues/${encodeURIComponent(lookupId)}`
          : null,
    };
    scopedData.value = null;
  } finally {
    if (seq === fetchSeq) {
      scopeLoading.value = false;
      if (activeAbort === controller) {
        activeAbort = null;
      }
    }
  }
}

function syncFromHash() {
  const next =
    typeof window !== "undefined"
      ? parseGraphHash(window.location.hash)
      : defaultGraphHashState();
  const prevFocus = activeState.value.focus;
  const prevScopeKey = activeScopeKey.value;
  const prevUsesDefault = usesDefaultSnapshot.value;

  if (next.relationTypes.length > 0) {
    hideAllNonHierarchy.value = false;
  }
  activeState.value = next;
  draftInput.value = next.focus ?? "";

  if (next.epic) {
    scopeMode.value = "epic";
    targetDraft.value = next.epic;
  } else if (next.root) {
    scopeMode.value = "root";
    targetDraft.value = next.root;
  } else {
    scopeMode.value = "all";
    targetDraft.value = "";
  }

  if (prevFocus !== null && next.focus === null) {
    resetToken.value += 1;
  }

  const nextUsesDefault = isDefaultGraphScope(next);
  const nextScopeKey = nextUsesDefault
    ? ""
    : buildGraphQueryParams({
        ...(next.epic ? { epic: next.epic } : {}),
        ...(next.root ? { root: next.root } : {}),
        ...(!next.epic && next.depth !== null ? { depth: next.depth } : {}),
        ...(next.includeTerminal ? { includeTerminal: true } : {}),
        ...(!next.includeHierarchy ? { includeHierarchy: false } : {}),
        ...(next.relationTypes.length > 0
          ? { relationTypes: next.relationTypes }
          : {}),
      }).toString();

  if (nextUsesDefault !== prevUsesDefault || nextScopeKey !== prevScopeKey) {
    void loadScopedGraph();
  }
}

function navigateToState(next: GraphHashState): void {
  const nextHash = buildGraphHash(next);
  if (typeof window === "undefined") return;
  if (window.location.hash === nextHash || (window.location.hash === "" && nextHash === "#graph")) {
    syncFromHash();
    return;
  }
  window.location.hash = nextHash;
}

onMounted(() => {
  syncFromHash();
  window.addEventListener("hashchange", syncFromHash);
});

onUnmounted(() => {
  window.removeEventListener("hashchange", syncFromHash);
  abortScopedFetch();
});

watch(
  () => props.boardRevision,
  (nextRev, prevRev) => {
    if (!nextRev || nextRev === prevRev) return;
    if (usesDefaultSnapshot.value) return;
    void loadScopedGraph({ revalidate: true });
  },
);

const relationToggleChecked = computed(() => {
  const rt = activeState.value.relationTypes;
  return {
    contains: activeState.value.includeHierarchy,
    blocks: !hideAllNonHierarchy.value && (rt.length === 0 || rt.includes("blocks")),
    related_to:
      !hideAllNonHierarchy.value &&
      (rt.length === 0 || rt.includes("related_to")),
    duplicates:
      !hideAllNonHierarchy.value &&
      (rt.length === 0 || rt.includes("duplicates")),
  };
});

const rawActiveGraph = computed<NormalizedGraph>(() => {
  if (usesDefaultSnapshot.value) {
    return normalizeBoardGraph(props.data.planning_graph);
  }
  if (scopedData.value) {
    return normalizeBoardGraphAPI(scopedData.value);
  }
  return {
    nodes: [],
    edges: [],
    entryPoints: [],
    blockingNodes: [],
    summary: {
      nodeCount: 0,
      edgeCount: 0,
      entryPointCount: 0,
      blockingNodeCount: 0,
    },
    truncated: false,
    truncationReason: null,
    retainedNodeCount: 0,
  };
});

const normalized = computed<NormalizedGraph>(() => {
  const base = rawActiveGraph.value;
  if (!hideAllNonHierarchy.value) return base;
  const edges = base.edges.filter(
    (edge) => edge.type === "contains" && activeState.value.includeHierarchy,
  );
  return {
    ...base,
    edges,
    summary: {
      ...base.summary,
      edgeCount: edges.length,
    },
  };
});

const impactGraphInput = computed<BoardDTO["planning_graph"]>(() => {
  if (usesDefaultSnapshot.value) {
    return props.data.planning_graph;
  }
  if (!scopedData.value) {
    return {
      nodes: [],
      edges: [],
      entry_points: [],
      blocking_nodes: [],
      summary: {
        node_count: 0,
        edge_count: 0,
        entry_point_count: 0,
        blocking_node_count: 0,
      },
      truncated: false,
      retained_node_count: 0,
    };
  }
  const edges = hideAllNonHierarchy.value
    ? scopedData.value.edges.filter(
        (edge) => edge.type === "contains" && activeState.value.includeHierarchy,
      )
    : scopedData.value.edges;
  return {
    nodes: scopedData.value.nodes as unknown as BoardDTO["planning_graph"]["nodes"],
    edges,
    entry_points: scopedData.value.entry_points,
    blocking_nodes: scopedData.value.blocking_nodes,
    summary: scopedData.value.summary,
    truncated: scopedData.value.truncated,
    retained_node_count: scopedData.value.retained_node_count,
  };
});

function toIssueListItem(raw: Record<string, unknown>): IssueListItemDTO | null {
  const id = typeof raw.id === "string" ? raw.id.trim() : "";
  if (!id) return null;
  const displayId =
    typeof raw.display_id === "string" && raw.display_id.trim()
      ? raw.display_id.trim()
      : id;
  return {
    id,
    display_id: displayId,
    sequence_no:
      typeof raw.sequence_no === "number" && Number.isFinite(raw.sequence_no)
        ? raw.sequence_no
        : 0,
    type: typeof raw.type === "string" ? raw.type : "",
    title: typeof raw.title === "string" ? raw.title : displayId,
    status: typeof raw.status === "string" ? raw.status : "",
    effective_status:
      typeof raw.effective_status === "string"
        ? raw.effective_status
        : typeof raw.status === "string"
          ? raw.status
          : "",
    priority: typeof raw.priority === "string" ? raw.priority : "",
    parent_issue_id:
      typeof raw.parent_issue_id === "string" ? raw.parent_issue_id : null,
    blocked_reason:
      typeof raw.blocked_reason === "string" ? raw.blocked_reason : null,
    version:
      typeof raw.version === "number" && Number.isFinite(raw.version)
        ? raw.version
        : 0,
    created_at: typeof raw.created_at === "string" ? raw.created_at : "",
    updated_at: typeof raw.updated_at === "string" ? raw.updated_at : "",
    closed_at: typeof raw.closed_at === "string" ? raw.closed_at : null,
    archived_at: typeof raw.archived_at === "string" ? raw.archived_at : null,
    labels: Array.isArray(raw.labels)
      ? raw.labels.filter((l): l is string => typeof l === "string")
      : [],
    unresolved_blocker_count:
      typeof raw.unresolved_blocker_count === "number" &&
      Number.isFinite(raw.unresolved_blocker_count)
        ? raw.unresolved_blocker_count
        : 0,
    is_blocked: Boolean(raw.is_blocked),
    is_claimable: Boolean(raw.is_claimable),
    active_attempt_id:
      typeof raw.active_attempt_id === "string" ? raw.active_attempt_id : null,
  };
}

const nodeRecordById = computed(() => {
  const map = new Map<string, IssueListItemDTO>();
  if (usesDefaultSnapshot.value) {
    for (const raw of props.data.planning_graph.nodes) {
      const item = toIssueListItem(raw);
      if (item) map.set(item.id, item);
    }
  } else if (scopedData.value) {
    for (const item of scopedData.value.nodes) {
      map.set(item.id, item);
    }
  }
  return map;
});

function clearFocus() {
  draftInput.value = "";
  resetToken.value += 1;
  navigateToState({
    ...activeState.value,
    focus: null,
  });
}

function resetScope() {
  hideAllNonHierarchy.value = false;
  targetDraft.value = "";
  scopeMode.value = "all";
  draftInput.value = "";
  resetToken.value += 1;
  navigateToState(defaultGraphHashState());
}

function commitFocus(raw: string) {
  const trimmed = raw.trim();
  if (!trimmed) {
    clearFocus();
    return;
  }
  const resolved = resolveGraphNode(normalized.value, trimmed);
  const canonical = resolved ? resolved.displayId || resolved.id : trimmed;
  draftInput.value = canonical;
  navigateToState({
    ...activeState.value,
    focus: canonical,
  });
}

function onSelectNode(node: { id: string; displayId: string }) {
  commitFocus(node.displayId || node.id);
}

function onScopeModeChange(event: Event): void {
  const next = (event.target as HTMLSelectElement).value as ScopeMode;
  scopeMode.value = next;
  if (next === "all") {
    targetDraft.value = "";
    navigateToState({
      ...activeState.value,
      epic: null,
      root: null,
      depth: null,
    });
  } else if (next === "epic") {
    const existing = activeState.value.epic ?? "";
    targetDraft.value = existing;
  } else {
    const existing = activeState.value.root ?? "";
    targetDraft.value = existing;
  }
}

function onKnownEpicSelect(event: Event): void {
  const value = (event.target as HTMLSelectElement).value;
  if (value === "__custom__") return;
  targetDraft.value = value;
  if (!value) {
    navigateToState({
      ...activeState.value,
      epic: null,
      root: null,
      depth: null,
    });
    return;
  }
  navigateToState({
    ...activeState.value,
    epic: value,
    root: null,
    depth: null,
  });
}

function applyScopeTarget(): void {
  const trimmed = targetDraft.value.trim();
  if (scopeMode.value === "all" || !trimmed) {
    navigateToState({
      ...activeState.value,
      epic: null,
      root: null,
      depth: null,
    });
    return;
  }
  if (scopeMode.value === "epic") {
    navigateToState({
      ...activeState.value,
      epic: trimmed,
      root: null,
      depth: null,
    });
  } else {
    navigateToState({
      ...activeState.value,
      epic: null,
      root: trimmed,
    });
  }
}

function onDepthChange(event: Event): void {
  const raw = (event.target as HTMLSelectElement).value;
  const parsed = /^\d+$/.test(raw) ? Number.parseInt(raw, 10) : null;
  const depth = parsed && parsed >= 1 && parsed <= 5 ? parsed : null;
  const nextRoot =
    scopeMode.value === "root" && targetDraft.value.trim()
      ? targetDraft.value.trim()
      : activeState.value.root;
  navigateToState({
    ...activeState.value,
    epic: null,
    root: nextRoot,
    depth,
  });
}

function onIncludeTerminalChange(event: Event): void {
  navigateToState({
    ...activeState.value,
    includeTerminal: (event.target as HTMLInputElement).checked,
  });
}

function onIncludeHierarchyChange(event: Event): void {
  navigateToState({
    ...activeState.value,
    includeHierarchy: (event.target as HTMLInputElement).checked,
  });
}

function onRelationToggle(type: GraphRelationType, event: Event): void {
  const checked = (event.target as HTMLInputElement).checked;
  const current = new Set<GraphRelationType>(
    GRAPH_RELATION_TYPES.filter((rt) => relationToggleChecked.value[rt]),
  );
  if (checked) {
    current.add(type);
  } else {
    current.delete(type);
  }
  if (current.size === 0) {
    hideAllNonHierarchy.value = true;
    navigateToState({
      ...activeState.value,
      relationTypes: [],
    });
    return;
  }
  hideAllNonHierarchy.value = false;
  if (current.size === GRAPH_RELATION_TYPES.length) {
    navigateToState({
      ...activeState.value,
      relationTypes: [],
    });
    return;
  }
  navigateToState({
    ...activeState.value,
    relationTypes: GRAPH_RELATION_TYPES.filter((rt) => current.has(rt)),
  });
}

const focusResult = computed(() =>
  computeGraphFocus(normalized.value, activeState.value.focus),
);

const focusPromptSelection = computed<RegistryIssuePromptSelection | null>(() => {
  const node = focusResult.value?.node;
  if (!node) return null;
  const item = nodeRecordById.value.get(node.id);
  if (!item) return null;
  return selectRegistryIssuePromptActions(
    effectiveProjectId.value,
    item,
    props.status,
  );
});

const blockerImpact = computed(() =>
  computeBlockerImpact(impactGraphInput.value),
);

const mermaidSource = computed(() =>
  renderMermaid(normalized.value.nodes, normalized.value.edges),
);

const suggestions = computed(() => {
  const q = draftInput.value.trim();
  if (
    !q ||
    (activeState.value.focus &&
      q.toUpperCase() === activeState.value.focus.toUpperCase())
  ) {
    return [];
  }
  return suggestGraphNodes(normalized.value, q, 6);
});

const showResetScope = computed(
  () =>
    !usesDefaultSnapshot.value ||
    scopeMode.value !== "all" ||
    hideAllNonHierarchy.value,
);

const crossBoundary = computed(() => scopedData.value?.scope ?? null);

function formatUTC(value: string | Date): string {
  const date = value instanceof Date ? value : new Date(value);
  if (Number.isNaN(date.getTime())) return String(value);
  return `${date.toISOString().replace("T", " ").slice(0, 19)} UTC`;
}

const lastSyncUTC = computed(() =>
  props.lastSuccess ? formatUTC(props.lastSuccess) : null,
);

function saveReturnForHref(hrefRaw: string): void {
  const hrefId = decodeURIComponent(hrefRaw.split(/[?#]/)[0] ?? "");
  const ids = [hrefId];
  const resolved = resolveGraphNode(normalized.value, hrefId);
  if (resolved) {
    ids.push(resolved.id, resolved.displayId);
  }
  saveBoardReturnContext(
    ids,
    `${window.location.pathname}${window.location.search}${window.location.hash}`,
  );
}

function onGraphPageClick(event: MouseEvent): void {
  if (
    event.defaultPrevented ||
    event.button !== 0 ||
    event.metaKey ||
    event.ctrlKey ||
    event.shiftKey ||
    event.altKey
  ) {
    return;
  }
  const anchor = (event.target as Element | null)?.closest?.(
    'a[href^="/issues/"]',
  ) as HTMLAnchorElement | null;
  if (!anchor) return;
  const hrefRaw = anchor.getAttribute("href")?.slice("/issues/".length) ?? "";
  saveReturnForHref(hrefRaw);
}

function onGraphPageDblClickCapture(event: MouseEvent): void {
  const anchor = (event.target as Element | null)?.closest?.(
    'a.graph-node-row[href^="/issues/"]',
  ) as HTMLAnchorElement | null;
  if (!anchor) return;
  const hrefRaw = anchor.getAttribute("href")?.slice("/issues/".length) ?? "";
  saveReturnForHref(hrefRaw);
}
</script>

<template>
  <div
    class="graph-page"
    @click="onGraphPageClick"
    @dblclick.capture="onGraphPageDblClickCapture"
    @keydown.escape="if (activeState.focus) clearFocus();"
  >
    <header class="graph-header">
      <h1>Planning graph</h1>
      <div class="graph-header-meta">
        <p class="graph-timestamps">
          {{ normalized.summary.nodeCount }} nodes ·
          {{ normalized.summary.edgeCount }} edges ·
          {{ normalized.summary.entryPointCount }} entry points
        </p>
        <span
          v-if="crossBoundary"
          class="cross-boundary-badge"
          data-graph-cross-boundary
        >
          Incoming: {{ crossBoundary.cross_boundary_incoming }} · Outgoing:
          {{ crossBoundary.cross_boundary_outgoing }}
        </span>
        <span
          v-if="scopeLoading"
          class="scope-loading-pill"
          role="status"
          aria-live="polite"
        >
          Loading scope…
        </span>
      </div>
      <p v-if="status === 'stale'" class="stale-banner" role="status">
        Data may be stale. Showing last good snapshot<template
          v-if="lastSyncUTC"
        >
          from {{ lastSyncUTC }} </template
        >.
      </p>
    </header>

    <section class="board-panel">
      <div class="graph-scope-bar" data-graph-scope-bar>
        <form class="scope-row" @submit.prevent="applyScopeTarget">
          <div class="scope-field">
            <label :for="scopeSelectId">Scope</label>
            <select
              :id="scopeSelectId"
              :value="scopeMode"
              @change="onScopeModeChange"
            >
              <option value="all">All active</option>
              <option value="epic">Epic</option>
              <option value="root">Root issue</option>
            </select>
          </div>

          <div v-if="scopeMode === 'epic' && epicOptions.length" class="scope-field">
            <label :for="epicSelectId">Known epic</label>
            <select
              :id="epicSelectId"
              :value="selectedKnownEpic"
              @change="onKnownEpicSelect"
            >
              <option value="">Select epic…</option>
              <option
                v-for="epic in epicOptions"
                :key="epic.id"
                :value="epic.displayId"
              >
                {{ epic.displayId }} — {{ epic.title }}
              </option>
              <option v-if="selectedKnownEpic === '__custom__'" value="__custom__">
                Custom ({{ targetDraft.trim() }})
              </option>
            </select>
          </div>

          <div v-if="scopeMode !== 'all'" class="scope-field scope-target-field">
            <label :for="targetInputId">{{
              scopeMode === "epic" ? "Epic ID" : "Root issue ID"
            }}</label>
            <div class="scope-target-row">
              <input
                :id="targetInputId"
                v-model="targetDraft"
                type="text"
                :list="targetDatalistId"
                placeholder="ISSUE-N or ULID"
                autocomplete="off"
              />
              <datalist :id="targetDatalistId">
                <option
                  v-for="opt in datalistNodes"
                  :key="opt.value"
                  :value="opt.value"
                >
                  {{ opt.label }}
                </option>
              </datalist>
              <button type="submit" class="focus-btn primary">Apply</button>
            </div>
          </div>

          <div v-if="scopeMode === 'root'" class="scope-field scope-depth-field">
            <label :for="depthSelectId">Depth</label>
            <select
              :id="depthSelectId"
              :value="activeState.depth ?? ''"
              @change="onDepthChange"
            >
              <option value="">Default</option>
              <option v-for="d in [1, 2, 3, 4, 5]" :key="d" :value="String(d)">
                {{ d }}
              </option>
            </select>
          </div>

          <button
            v-if="showResetScope"
            type="button"
            class="focus-btn scope-reset-btn"
            @click="resetScope"
          >
            Reset scope
          </button>
        </form>

        <div class="scope-filters-row">
          <label class="scope-check" :for="terminalCheckboxId">
            <input
              :id="terminalCheckboxId"
              type="checkbox"
              :checked="activeState.includeTerminal"
              @change="onIncludeTerminalChange"
            />
            Include done/cancelled
          </label>

          <fieldset class="relation-toggles">
            <legend class="visually-hidden">Relation types</legend>
            <span class="relation-toggles-label">Edges:</span>
            <label class="rel-chip">
              <input
                type="checkbox"
                :checked="relationToggleChecked.contains"
                @change="onIncludeHierarchyChange"
              />
              contains
            </label>
            <label class="rel-chip">
              <input
                type="checkbox"
                :checked="relationToggleChecked.blocks"
                @change="onRelationToggle('blocks', $event)"
              />
              blocks
            </label>
            <label class="rel-chip">
              <input
                type="checkbox"
                :checked="relationToggleChecked.related_to"
                @change="onRelationToggle('related_to', $event)"
              />
              related_to
            </label>
            <label class="rel-chip">
              <input
                type="checkbox"
                :checked="relationToggleChecked.duplicates"
                @change="onRelationToggle('duplicates', $event)"
              />
              duplicates
            </label>
          </fieldset>
        </div>

        <div
          v-if="scopeError"
          class="graph-scope-error"
          role="alert"
          data-graph-scope-error
        >
          <p>{{ scopeError.message }}</p>
          <div class="missing-actions">
            <button
              type="button"
              class="focus-btn"
              @click="loadScopedGraph()"
            >
              Retry
            </button>
            <button
              type="button"
              class="focus-btn"
              @click="resetScope"
            >
              Reset scope
            </button>
            <a
              v-if="scopeError.missingDetailHref"
              :href="scopeError.missingDetailHref"
              class="missing-detail-link"
            >
              Open {{ scopeError.missingLabel }} →
            </a>
          </div>
        </div>
      </div>

      <div class="graph-focus-panel">
        <form
          class="graph-focus-form"
          @submit.prevent="commitFocus(draftInput)"
        >
          <label for="graph-focus-input" class="visually-hidden"
            >Focus issue in graph</label
          >
          <input
            id="graph-focus-input"
            v-model="draftInput"
            type="search"
            placeholder="Focus ISSUE-N or ULID in loaded graph…"
            autocomplete="off"
          />
          <button type="submit" class="focus-btn primary">Focus</button>
          <button
            v-if="activeState.focus"
            type="button"
            class="focus-btn"
            @click="clearFocus"
          >
            Clear
          </button>
        </form>

        <ul v-if="suggestions.length" class="focus-suggestions">
          <li v-for="node in suggestions" :key="node.id">
            <button
              type="button"
              class="suggestion-btn"
              @click="commitFocus(node.displayId || node.id)"
            >
              <span class="mono">{{ node.displayId }}</span>
              <span class="suggestion-title">{{ node.title }}</span>
            </button>
          </li>
        </ul>

        <div
          v-if="focusResult?.node"
          class="graph-focus-summary"
          data-graph-focus-summary
        >
          <div class="focus-summary-head">
            <IssueLink
              :display-id="focusResult.node.displayId"
              :id="focusResult.node.id"
            />
            <strong class="focus-summary-title">{{
              focusResult.node.title
            }}</strong>
            <StatusLabel :status="focusResult.node.effectiveStatus" />
            <span
              v-if="focusResult.node.type"
              class="meta-chip capitalize"
            >
              {{ focusResult.node.type }}
            </span>
            <span
              v-if="focusResult.node.priority"
              class="meta-chip capitalize"
              :class="`prio-${focusResult.node.priority}`"
            >
              {{ focusResult.node.priority }}
            </span>
            <div class="focus-head-actions">
              <CopyPromptButton
                v-if="
                  focusPromptSelection &&
                  (focusPromptSelection.descriptors.length > 0 ||
                    focusPromptSelection.unavailableReason)
                "
                :descriptors="focusPromptSelection.descriptors"
                :disabled-reason="
                  focusPromptSelection.unavailableReason ?? undefined
                "
              />
              <a
                :href="`/issues/${encodeURIComponent(focusResult.node.displayId || focusResult.node.id)}`"
                class="focus-open-link"
              >
                Open {{ focusResult.node.displayId }} →
              </a>
            </div>
          </div>
          <div class="focus-relations">
            <div class="focus-rel-col">
              <h2>Incoming ({{ focusResult.incoming.length }})</h2>
              <p v-if="!focusResult.incoming.length" class="focus-empty">
                None in loaded graph.
              </p>
              <ul v-else>
                <li v-for="item in focusResult.incoming" :key="item.edgeSig">
                  <span class="rel-type">{{ item.type }}</span>
                  <button
                    type="button"
                    class="rel-focus-btn"
                    @click="commitFocus(item.peerDisplayId)"
                  >
                    Focus {{ item.peerDisplayId }}
                  </button>
                  <IssueLink
                    :display-id="item.peerDisplayId"
                    :id="item.peerId"
                  />
                </li>
              </ul>
            </div>
            <div class="focus-rel-col">
              <h2>Outgoing ({{ focusResult.outgoing.length }})</h2>
              <p v-if="!focusResult.outgoing.length" class="focus-empty">
                None in loaded graph.
              </p>
              <ul v-else>
                <li v-for="item in focusResult.outgoing" :key="item.edgeSig">
                  <span class="rel-type">{{ item.type }}</span>
                  <button
                    type="button"
                    class="rel-focus-btn"
                    @click="commitFocus(item.peerDisplayId)"
                  >
                    Focus {{ item.peerDisplayId }}
                  </button>
                  <IssueLink
                    :display-id="item.peerDisplayId"
                    :id="item.peerId"
                  />
                </li>
              </ul>
            </div>
            <div v-if="focusResult.related.length" class="focus-rel-col">
              <h2>Related ({{ focusResult.related.length }})</h2>
              <ul>
                <li v-for="item in focusResult.related" :key="item.edgeSig">
                  <span class="rel-type">{{ item.type }}</span>
                  <button
                    type="button"
                    class="rel-focus-btn"
                    @click="commitFocus(item.peerDisplayId)"
                  >
                    Focus {{ item.peerDisplayId }}
                  </button>
                  <IssueLink
                    :display-id="item.peerDisplayId"
                    :id="item.peerId"
                  />
                </li>
              </ul>
            </div>
          </div>
        </div>

        <div
          v-else-if="focusResult && !focusResult.node"
          class="graph-focus-missing"
          role="status"
          data-graph-focus-missing
        >
          <p>{{ focusResult.missingScopeNote }}</p>
          <div class="missing-actions">
            <a
              v-if="focusResult.missingDetailHref"
              :href="focusResult.missingDetailHref"
              class="missing-detail-link"
            >
              Open {{ focusResult.missingLabel }} detail →
            </a>
          </div>
        </div>
      </div>

      <div class="graph-body">
        <GraphCanvas
          mode="full"
          :graph="normalized"
          show-legend
          :focus-node-id="focusResult?.node?.id ?? null"
          :highlighted-node-ids="
            focusResult?.node ? focusResult.highlightedNodeIds : null
          "
          :highlighted-edge-sigs="
            focusResult?.node ? focusResult.highlightedEdgeSigs : null
          "
          :reset-token="resetToken"
          :project-id="effectiveProjectId"
          :scope-key="activeScopeKey"
          @select-node="onSelectNode"
          @clear-focus="clearFocus"
        />
      </div>
    </section>

    <section class="board-panel impact-panel" data-blocker-impact>
      <h2 tabindex="-1">
        <svg class="icon" viewBox="0 0 24 24" aria-hidden="true">
          <path d="M4 19h16M7 15v-5m5 5V6m5 9v-3" />
        </svg>
        Blocker impact ranking
        <small>{{ blockerImpact.entries.length }}</small>
      </h2>
      <div class="board-panel-body impact-body">
        <p
          v-if="blockerImpact.isIncomplete"
          class="impact-partial-banner"
          role="status"
          data-impact-partial-banner
        >
          Incomplete graph snapshot — counts below are lower bounds for retained
          nodes only and do not represent full project impact.
        </p>
        <p v-if="!blockerImpact.entries.length" class="impact-empty">
          No active blocking relationships in the loaded graph.
        </p>
        <ol v-else class="impact-list">
          <li
            v-for="entry in blockerImpact.entries"
            :key="entry.sourceId"
            class="impact-row"
            :data-impact-source="entry.sourceDisplayId"
          >
            <div class="impact-head">
              <div class="impact-source">
                <IssueLink
                  :display-id="entry.sourceDisplayId"
                  :id="entry.sourceId"
                />
                <strong class="impact-title">{{ entry.sourceTitle }}</strong>
                <button
                  type="button"
                  class="rel-focus-btn"
                  @click="commitFocus(entry.sourceDisplayId)"
                >
                  Focus
                </button>
              </div>
              <div class="impact-counts">
                <span class="impact-badge confirmed">
                  {{ entry.isLowerBound ? "≥" : "" }}{{ entry.confirmedReleaseCount }}
                  {{
                    entry.confirmedReleaseCount === 1
                      ? "confirmed release"
                      : "confirmed releases"
                  }}
                </span>
                <span class="impact-badge direct">
                  {{ entry.isLowerBound ? "≥" : "" }}{{ entry.directTargetCount }}
                  {{
                    entry.directTargetCount === 1
                      ? "direct target"
                      : "direct targets"
                  }}
                </span>
                <span v-if="entry.unknownCount > 0" class="impact-badge unknown">
                  {{ entry.unknownCount }} unknown
                </span>
              </div>
            </div>
            <ul class="impact-targets">
              <li
                v-for="target in entry.targets"
                :key="target.id"
                class="impact-target"
                :data-impact-classification="target.classification"
              >
                <IssueLink
                  :display-id="target.displayId"
                  :id="target.id"
                />
                <span class="impact-target-badge" :class="target.classification">
                  {{ target.reason }}
                </span>
              </li>
            </ul>
          </li>
        </ol>
      </div>
    </section>

    <div class="board-panel mermaid-panel">
      <div class="mermaid-header">
        <details class="mermaid-card">
          <summary>
            Mermaid source <span aria-hidden="true">&lt;/&gt;</span>
          </summary>
          <pre><code>{{ mermaidSource }}</code></pre>
        </details>
        <div class="mermaid-copy-action">
          <CopyButton :text="mermaidSource" label="Copy Mermaid" />
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.mermaid-header {
  position: relative;
}
.mermaid-card summary {
  display: flex;
  align-items: center;
  gap: var(--s2);
  padding: var(--s4) 152px var(--s4) var(--s5);
  cursor: pointer;
  font-weight: 600;
  color: var(--ink);
  min-height: 54px;
}
.mermaid-card summary:hover {
  color: var(--accent);
}
.mermaid-card pre {
  margin: 0;
  padding: var(--s4) var(--s5);
  overflow: auto;
  border-top: 1px solid var(--line);
}
.mermaid-copy-action {
  position: absolute;
  top: 11px;
  right: var(--s4);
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
.graph-header-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2) var(--s3);
}
.graph-timestamps {
  margin: 0;
  font: var(--small);
  color: var(--muted);
}
.cross-boundary-badge {
  display: inline-block;
  padding: 2px 8px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--subtle);
  color: var(--ink);
  font: var(--small);
}
.scope-loading-pill {
  font: var(--small);
  color: var(--muted);
}
.graph-scope-bar {
  display: grid;
  gap: var(--s3);
  padding: var(--s3) var(--s4);
  border-bottom: 1px solid var(--line);
  background: color-mix(in srgb, var(--subtle) 55%, var(--panel));
  min-width: 0;
}
.scope-row {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-end;
  gap: var(--s3);
}
.scope-field {
  display: grid;
  gap: var(--s1);
  min-width: 0;
  flex: 0 1 160px;
}
.scope-target-field {
  flex: 1 1 220px;
}
.scope-depth-field {
  flex: 0 1 110px;
}
.scope-field label {
  font: var(--small);
  font-weight: 500;
  color: var(--muted);
}
.scope-field select,
.scope-field input[type="text"] {
  min-height: 34px;
  padding: 4px 10px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background-color: var(--canvas);
  color: var(--ink);
  font: var(--small);
  width: 100%;
  min-width: 0;
  box-sizing: border-box;
}
.scope-field select {
  padding-right: 28px;
}
.scope-target-row {
  display: flex;
  gap: var(--s2);
  min-width: 0;
}
.scope-reset-btn {
  margin-left: auto;
}
.scope-filters-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2) var(--s4);
}
.scope-check {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font: var(--small);
  color: var(--ink);
  cursor: pointer;
}
.relation-toggles {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2);
  margin: 0;
  padding: 0;
  border: 0;
}
.relation-toggles-label {
  font: var(--small);
  color: var(--muted);
}
.rel-chip {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 2px 8px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--panel);
  color: var(--ink);
  font: var(--code);
  font-size: 11px;
  cursor: pointer;
}
.graph-scope-error {
  display: grid;
  gap: var(--s2);
  padding: var(--s3);
  border: 1px solid var(--blocked);
  border-radius: var(--control);
  background: color-mix(in srgb, var(--blocked) 8%, var(--panel));
  font: var(--small);
  color: var(--ink);
}
.graph-scope-error p {
  margin: 0;
  color: var(--blocked);
}
.mono {
  font: var(--code);
}
.visually-hidden {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  overflow: hidden;
  clip-path: inset(50%);
  white-space: nowrap;
}
.graph-focus-panel {
  display: grid;
  gap: var(--s3);
  padding: var(--s3) var(--s4);
  border-bottom: 1px solid var(--line);
  min-width: 0;
}
.graph-focus-form {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2);
}
.graph-focus-form input {
  flex: 1 1 220px;
  min-width: 0;
  min-height: 34px;
  padding: 6px 10px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--canvas);
  color: var(--ink);
  font: var(--body);
}
.focus-btn {
  min-height: 34px;
  padding: 4px 12px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  color: var(--ink);
  font: var(--small);
  font-weight: 500;
  cursor: pointer;
  white-space: nowrap;
}
.focus-btn.primary {
  background: var(--accent);
  border-color: var(--accent);
  color: var(--canvas);
}
.focus-btn:hover {
  border-color: var(--accent);
}
.focus-suggestions {
  margin: 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: var(--s1);
}
.suggestion-btn {
  width: 100%;
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--s2);
  text-align: left;
  padding: var(--s1) var(--s2);
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  color: var(--ink);
  font: var(--small);
  cursor: pointer;
}
.suggestion-btn:hover {
  border-color: var(--focus);
}
.suggestion-title {
  color: var(--muted);
  overflow-wrap: anywhere;
}
.graph-focus-summary,
.graph-focus-missing {
  display: grid;
  gap: var(--s2);
  padding: var(--s3);
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  font: var(--small);
  overflow-wrap: anywhere;
}
.focus-summary-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2) var(--s3);
}
.focus-summary-title {
  color: var(--ink);
}
.focus-head-actions {
  display: inline-flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2);
  margin-left: auto;
}
.focus-open-link {
  font-weight: 600;
  white-space: nowrap;
}
.meta-chip {
  padding: 1px 7px;
  border-radius: var(--control);
  background: var(--panel);
  border: 1px solid var(--line);
  color: var(--muted);
  white-space: nowrap;
}
.prio-critical {
  color: var(--blocked);
}
.prio-high {
  color: var(--running);
}
.prio-medium {
  color: var(--ready);
}
.capitalize {
  text-transform: capitalize;
}
.focus-relations {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
  gap: var(--s3);
}
.focus-rel-col h2 {
  margin: 0 0 var(--s1);
  padding: 0;
  font: var(--small);
  font-weight: 600;
  color: var(--muted);
}
.focus-rel-col ul {
  margin: 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: var(--s1);
}
.focus-rel-col li {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s1) var(--s2);
}
.rel-type {
  color: var(--muted);
  font: var(--code);
}
.rel-focus-btn {
  padding: 2px 6px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--panel);
  color: var(--ink);
  font: var(--small);
  cursor: pointer;
}
.rel-focus-btn:hover {
  border-color: var(--focus);
  color: var(--focus);
}
.focus-empty {
  margin: 0;
  color: var(--muted);
}
.graph-focus-missing p {
  margin: 0;
  color: var(--ink);
}
.missing-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s3);
}
.missing-detail-link {
  font-weight: 600;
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
.impact-body {
  display: grid;
  gap: var(--s3);
}
.impact-partial-banner {
  margin: 0;
  padding: var(--s2) var(--s3);
  border: 1px solid var(--running);
  border-radius: var(--control);
  background: color-mix(in srgb, var(--running) 10%, var(--panel));
  font: var(--small);
  color: var(--ink);
}
.impact-empty {
  margin: 0;
  font: var(--small);
  color: var(--muted);
}
.impact-list {
  margin: 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: var(--s2);
}
.impact-row {
  display: grid;
  gap: var(--s2);
  padding: var(--s3);
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  overflow-wrap: anywhere;
}
.impact-head {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: center;
  gap: var(--s2);
}
.impact-source {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2);
  min-width: 0;
}
.impact-title {
  color: var(--ink);
  font: var(--small);
  font-weight: 600;
}
.impact-counts {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s2);
}
.impact-badge,
.impact-target-badge {
  display: inline-block;
  padding: 1px 7px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--panel);
  color: var(--muted);
  font: var(--small);
}
.impact-badge.confirmed,
.impact-target-badge.confirmed_release {
  border-color: color-mix(in srgb, var(--done) 45%, var(--line));
  color: var(--done);
}
.impact-badge.unknown,
.impact-target-badge.unknown {
  border-color: color-mix(in srgb, var(--running) 45%, var(--line));
  color: var(--running);
}
.impact-targets {
  margin: 0;
  padding: var(--s2) 0 0;
  border-top: 1px solid var(--line);
  list-style: none;
  display: grid;
  gap: var(--s1);
  font: var(--small);
}
.impact-target {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2);
}
@media (max-width: 640px) {
  .focus-head-actions {
    margin-left: 0;
  }
  .scope-reset-btn {
    margin-left: 0;
  }
  .mermaid-card summary {
    padding: var(--s3) 136px var(--s3) var(--s3);
  }
  .mermaid-copy-action {
    top: 10px;
    right: var(--s3);
  }
}
</style>
