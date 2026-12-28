<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from "vue";
import type { BoardDTO } from "../api/decoders";
import { saveBoardReturnContext } from "../api/issue";
import type { LiveResourceStatus } from "../composables/useLiveResource";
import { normalizeBoardGraph } from "../graph/layout";
import { computeBlockerImpact } from "../graph/impact";
import {
  buildGraphFocusHash,
  computeGraphFocus,
  parseGraphFocusHash,
  resolveGraphNode,
  suggestGraphNodes,
} from "../graph/focus";
import GraphCanvas from "../components/GraphCanvas.vue";
import IssueLink from "../components/IssueLink.vue";
import StatusLabel from "../components/StatusLabel.vue";
import { renderMermaid } from "../graph/mermaid";

const props = defineProps<{
  data: BoardDTO;
  status: LiveResourceStatus;
  lastSuccess: Date | null;
}>();

const normalized = computed(() =>
  normalizeBoardGraph(props.data.planning_graph),
);

const draftInput = ref("");
const activeFocusQuery = ref<string | null>(null);
const resetToken = ref(0);

function syncFromHash() {
  const next =
    typeof window !== "undefined"
      ? parseGraphFocusHash(window.location.hash)
      : null;
  const wasFocused = activeFocusQuery.value !== null;
  activeFocusQuery.value = next;
  draftInput.value = next ?? "";
  if (wasFocused && next === null) {
    resetToken.value += 1;
  }
}

onMounted(() => {
  syncFromHash();
  window.addEventListener("hashchange", syncFromHash);
});

onUnmounted(() => {
  window.removeEventListener("hashchange", syncFromHash);
});

function clearFocus() {
  activeFocusQuery.value = null;
  draftInput.value = "";
  resetToken.value += 1;
  if (typeof window !== "undefined" && window.location.hash !== "#graph") {
    window.location.hash = "#graph";
  }
}

function commitFocus(raw: string) {
  const trimmed = raw.trim();
  if (!trimmed) {
    clearFocus();
    return;
  }
  const resolved = resolveGraphNode(normalized.value, trimmed);
  const canonical = resolved ? resolved.displayId || resolved.id : trimmed;
  activeFocusQuery.value = canonical;
  draftInput.value = canonical;
  const nextHash = buildGraphFocusHash(canonical);
  if (typeof window !== "undefined" && window.location.hash !== nextHash) {
    window.location.hash = nextHash;
  }
}

function onSelectNode(node: { id: string; displayId: string }) {
  commitFocus(node.displayId || node.id);
}

const focusResult = computed(() =>
  computeGraphFocus(normalized.value, activeFocusQuery.value),
);

const blockerImpact = computed(() =>
  computeBlockerImpact(props.data.planning_graph),
);

const suggestions = computed(() => {
  const q = draftInput.value.trim();
  if (
    !q ||
    (activeFocusQuery.value &&
      q.toUpperCase() === activeFocusQuery.value.toUpperCase())
  ) {
    return [];
  }
  return suggestGraphNodes(normalized.value, q, 6);
});

function formatUTC(value: string | Date): string {
  const date = value instanceof Date ? value : new Date(value);
  if (Number.isNaN(date.getTime())) return String(value);
  return `${date.toISOString().replace("T", " ").slice(0, 19)} UTC`;
}

const lastSyncUTC = computed(() =>
  props.lastSuccess ? formatUTC(props.lastSuccess) : null,
);

function onGraphPageClick(event: MouseEvent): void {
  if (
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
</script>

<template>
  <div
    class="graph-page"
    @click="onGraphPageClick"
    @keydown.escape="if (activeFocusQuery) clearFocus();"
  >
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
            v-if="activeFocusQuery"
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
  color: var(--ink);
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
</style>
