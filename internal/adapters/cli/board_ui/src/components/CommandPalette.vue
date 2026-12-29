<script setup lang="ts">
import { computed, nextTick, onUnmounted, ref, useId, watch } from "vue";
import {
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogOverlay,
  DialogPortal,
  DialogRoot,
  DialogTitle,
} from "reka-ui";
import { formatEntityType, type SearchHitItem } from "./SearchHit.vue";
import { normalizeSafeBoardPath, useSavedViews } from "../composables/useSavedViews";

type PaletteGroup = "jump" | "search" | "nav" | "views";

interface PaletteItem {
  key: string;
  group: PaletteGroup;
  groupLabel: string;
  label: string;
  meta?: string;
  badge?: string;
  href: string;
  kind: "route" | "issue" | "view";
}

const props = withDefaults(
  defineProps<{
    open: boolean;
    projectId?: string;
    searchEnabled?: boolean;
    invoker?: HTMLElement | null;
  }>(),
  {
    projectId: undefined,
    searchEnabled: true,
    invoker: null,
  },
);

const emit = defineEmits<{
  (event: "close"): void;
}>();

const inputId = useId();
const listboxId = useId();
const inputRef = ref<HTMLInputElement | null>(null);
const listRef = ref<HTMLElement | null>(null);
const query = ref("");
const activeIndex = ref(0);
const searchHits = ref<SearchHitItem[]>([]);
const searchLoading = ref(false);
const searchError = ref<string | null>(null);

const savedViewsApi = useSavedViews(() => props.projectId);

let debounceTimer: ReturnType<typeof globalThis.setTimeout> | null = null;
let searchController: AbortController | null = null;
let searchSeq = 0;

function cancelPendingSearch(): void {
  if (debounceTimer !== null) {
    globalThis.clearTimeout(debounceTimer);
    debounceTimer = null;
  }
  searchSeq += 1;
  if (searchController) {
    searchController.abort();
    searchController = null;
  }
}

const trimmedQuery = computed(() => query.value.trim());

const directIssueToken = computed<string | null>(() => {
  const q = trimmedQuery.value;
  if (!/^ISSUE-[1-9][0-9]*$/i.test(q)) return null;
  return q.toUpperCase();
});

const quickNavRoutes: readonly { label: string; href: string; meta: string }[] = [
  { label: "Overview", href: "/", meta: "Board summary" },
  { label: "Issues", href: "/#issues", meta: "Issue list & filters" },
  { label: "Graph", href: "/#graph", meta: "Dependency graph" },
  { label: "Search", href: "/search", meta: "Full-text search" },
];

const flatItems = computed<PaletteItem[]>(() => {
  const items: PaletteItem[] = [];
  const q = trimmedQuery.value;
  const qLower = q.toLowerCase();

  if (directIssueToken.value) {
    const token = directIssueToken.value;
    items.push({
      key: `jump::${token}`,
      group: "jump",
      groupLabel: "Direct jump",
      label: `Go to ${token}`,
      badge: "Issue",
      meta: `/issues/${token}`,
      href: `/issues/${encodeURIComponent(token)}`,
      kind: "issue",
    });
  }

  if (props.searchEnabled && q.length >= 2 && searchHits.value.length > 0) {
    for (const hit of searchHits.value) {
      const owner =
        (typeof hit.issue_display_id === "string" && hit.issue_display_id.trim()) ||
        (typeof hit.issue_id === "string" && hit.issue_id.trim()) ||
        "";
      const href = owner
        ? `/issues/${encodeURIComponent(owner)}`
        : `/search?q=${encodeURIComponent(q)}`;
      items.push({
        key: `search::${hit.entity_type}::${hit.entity_id}`,
        group: "search",
        groupLabel: "Search results",
        label: hit.title || formatEntityType(hit.entity_type),
        badge: formatEntityType(hit.entity_type),
        meta: hit.issue_display_id || undefined,
        href,
        kind: owner ? "issue" : "route",
      });
    }
  }

  for (const route of quickNavRoutes) {
    if (
      qLower &&
      !route.label.toLowerCase().includes(qLower) &&
      !route.meta.toLowerCase().includes(qLower)
    ) {
      continue;
    }
    items.push({
      key: `nav::${route.href}`,
      group: "nav",
      groupLabel: "Navigation",
      label: route.label,
      meta: route.meta,
      href: route.href,
      kind: "route",
    });
  }

  if (props.projectId && savedViewsApi.views.value.length > 0) {
    for (const view of savedViewsApi.views.value) {
      const safePath = normalizeSafeBoardPath(view.path);
      if (!safePath) continue;
      if (
        qLower &&
        !view.name.toLowerCase().includes(qLower) &&
        !safePath.toLowerCase().includes(qLower)
      ) {
        continue;
      }
      items.push({
        key: `view::${view.id}`,
        group: "views",
        groupLabel: "Saved views",
        label: view.name,
        badge: view.kind,
        meta: safePath,
        href: safePath,
        kind: "view",
      });
    }
  }

  return items;
});

interface GroupedItems {
  group: PaletteGroup;
  label: string;
  entries: { item: PaletteItem; index: number }[];
}

const groupedItems = computed<GroupedItems[]>(() => {
  const groups: GroupedItems[] = [];
  const byGroup = new Map<PaletteGroup, GroupedItems>();
  flatItems.value.forEach((item, index) => {
    let bucket = byGroup.get(item.group);
    if (!bucket) {
      bucket = { group: item.group, label: item.groupLabel, entries: [] };
      byGroup.set(item.group, bucket);
      groups.push(bucket);
    }
    bucket.entries.push({ item, index });
  });
  return groups;
});

function optionId(index: number): string {
  return `${listboxId}-opt-${index}`;
}

const activeItemId = computed(() =>
  flatItems.value.length > 0 && activeIndex.value < flatItems.value.length
    ? optionId(activeIndex.value)
    : undefined,
);

watch(
  () => [flatItems.value.length, directIssueToken.value] as const,
  ([len, direct], [, prevDirect]) => {
    if (direct && direct !== prevDirect) {
      activeIndex.value = 0;
      return;
    }
    if (len === 0) {
      activeIndex.value = 0;
    } else if (activeIndex.value >= len) {
      activeIndex.value = 0;
    }
  },
);

async function runSearch(q: string): Promise<void> {
  const seq = ++searchSeq;
  if (searchController) {
    searchController.abort();
  }
  const controller = new AbortController();
  searchController = controller;
  searchLoading.value = true;
  searchError.value = null;

  try {
    const response = await fetch(
      `/api/search?q=${encodeURIComponent(q)}&limit=8`,
      {
        method: "GET",
        cache: "no-store",
        headers: { Accept: "application/json" },
        signal: controller.signal,
      },
    );
    if (seq !== searchSeq) return;
    if (!response.ok) {
      searchHits.value = [];
      searchError.value = "Search unavailable.";
      return;
    }
    const payload = (await response.json()) as { results?: unknown };
    if (seq !== searchSeq) return;
    if (!Array.isArray(payload?.results)) {
      searchHits.value = [];
      return;
    }
    const mapped: SearchHitItem[] = [];
    for (const raw of payload.results) {
      if (!raw || typeof raw !== "object" || Array.isArray(raw)) continue;
      const row = raw as Record<string, unknown>;
      const entityType = typeof row.entity_type === "string" ? row.entity_type : "";
      const entityId = typeof row.entity_id === "string" ? row.entity_id : "";
      if (!entityType || !entityId) continue;
      mapped.push({
        entity_type: entityType,
        entity_id: entityId,
        title: typeof row.title === "string" ? row.title : "",
        snippet: typeof row.snippet === "string" ? row.snippet : "",
        score: typeof row.score === "number" ? row.score : 0,
        issue_id: typeof row.issue_id === "string" ? row.issue_id : null,
        issue_display_id:
          typeof row.issue_display_id === "string"
            ? row.issue_display_id
            : null,
      });
    }
    searchHits.value = mapped.slice(0, 8);
  } catch (err) {
    if (seq !== searchSeq) return;
    if (err instanceof DOMException && err.name === "AbortError") return;
    searchHits.value = [];
    searchError.value = "Search unavailable.";
  } finally {
    if (seq === searchSeq) {
      searchLoading.value = false;
      if (searchController === controller) {
        searchController = null;
      }
    }
  }
}

watch(
  () => [props.open, query.value, props.searchEnabled] as const,
  ([isOpen, , enabled]) => {
    cancelPendingSearch();
    if (!isOpen) {
      searchLoading.value = false;
      searchError.value = null;
      return;
    }
    const q = query.value.trim();
    if (!enabled || q.length < 2) {
      searchHits.value = [];
      searchLoading.value = false;
      searchError.value = null;
      return;
    }
    searchLoading.value = true;
    searchError.value = null;
    debounceTimer = globalThis.setTimeout(() => {
      debounceTimer = null;
      void runSearch(q);
    }, 180);
  },
);

watch(
  () => props.open,
  async (isOpen) => {
    if (isOpen) {
      query.value = "";
      activeIndex.value = 0;
      searchHits.value = [];
      searchError.value = null;
      searchLoading.value = false;
      savedViewsApi.reload();
      await nextTick();
      inputRef.value?.focus();
    } else {
      cancelPendingSearch();
    }
  },
);

onUnmounted(() => {
  cancelPendingSearch();
});

function scrollActiveIntoView(): void {
  void nextTick(() => {
    const id = activeItemId.value;
    if (!id || !listRef.value) return;
    const el = listRef.value.querySelector(`[id="${id}"]`);
    if (el instanceof HTMLElement && typeof el.scrollIntoView === "function") {
      el.scrollIntoView({ block: "nearest" });
    }
  });
}

function activateItem(item: PaletteItem): void {
  cancelPendingSearch();
  emit("close");
  const href = item.href;
  if (item.kind === "view") {
    const safePath = normalizeSafeBoardPath(href);
    if (!safePath) return;
    if (safePath.startsWith("/#") && window.location.pathname === "/") {
      window.location.hash = safePath.slice(1);
      return;
    }
    window.location.assign(safePath);
    return;
  }
  if (href.startsWith("/#") && window.location.pathname === "/") {
    window.location.hash = href.slice(1);
    return;
  }
  if (
    href.startsWith("/issues/") ||
    href.startsWith("/search") ||
    href === "/" ||
    href.startsWith("/#")
  ) {
    window.location.assign(href);
  }
}

function handleKeydown(event: KeyboardEvent): void {
  const count = flatItems.value.length;
  if (event.key === "ArrowDown") {
    if (count === 0) return;
    event.preventDefault();
    activeIndex.value = (activeIndex.value + 1) % count;
    scrollActiveIntoView();
    return;
  }
  if (event.key === "ArrowUp") {
    if (count === 0) return;
    event.preventDefault();
    activeIndex.value = (activeIndex.value - 1 + count) % count;
    scrollActiveIntoView();
    return;
  }
  if (event.key === "Enter") {
    const selected = flatItems.value[activeIndex.value];
    if (!selected) return;
    event.preventDefault();
    activateItem(selected);
  }
}

function handleOpenAutoFocus(event: Event): void {
  event.preventDefault();
  void nextTick(() => {
    inputRef.value?.focus();
  });
}

function handleCloseAutoFocus(event: Event): void {
  event.preventDefault();
  if (props.invoker && props.invoker.isConnected) {
    props.invoker.focus();
  }
}

function handleOpenChange(nextOpen: boolean): void {
  if (!nextOpen) {
    emit("close");
  }
}
</script>

<template>
  <DialogRoot :open="open" @update:open="handleOpenChange">
    <DialogPortal>
      <DialogOverlay class="palette-overlay" />
      <DialogContent
        class="palette-dialog"
        data-command-palette
        @open-auto-focus="handleOpenAutoFocus"
        @close-auto-focus="handleCloseAutoFocus"
      >
        <div class="palette-head">
          <DialogTitle class="palette-title">Jump or search</DialogTitle>
          <DialogClose as-child>
            <button
              type="button"
              class="palette-close"
              aria-label="Close command palette"
            >
              Esc
            </button>
          </DialogClose>
        </div>
        <DialogDescription class="visually-hidden">
          Type an issue identifier like ISSUE-42, search project records, or pick a navigation route or saved view.
        </DialogDescription>

        <div class="palette-input-wrap">
          <svg class="icon palette-search-icon" viewBox="0 0 24 24" aria-hidden="true">
            <circle cx="10" cy="10" r="7" />
            <path d="m15.2 15.2 5.2 5.2" />
          </svg>
          <label :for="inputId" class="visually-hidden">Jump or search query</label>
          <input
            :id="inputId"
            ref="inputRef"
            v-model="query"
            type="search"
            class="palette-input"
            role="combobox"
            autocomplete="off"
            :aria-expanded="flatItems.length > 0"
            :aria-controls="listboxId"
            :aria-activedescendant="activeItemId"
            placeholder="Type ISSUE-42, search text, or select a route…"
            data-command-palette-input
            @keydown="handleKeydown"
          />
        </div>

        <div
          v-if="searchLoading || searchError"
          class="palette-status"
          role="status"
          aria-live="polite"
        >
          <template v-if="searchLoading">Searching…</template>
          <template v-else>{{ searchError }}</template>
        </div>

        <div
          :id="listboxId"
          ref="listRef"
          class="palette-results"
          role="listbox"
          aria-label="Command palette results"
        >
          <p
            v-if="!flatItems.length && !searchLoading"
            class="palette-empty"
          >
            No matching destinations.
          </p>
          <template v-for="group in groupedItems" :key="group.group">
            <div class="palette-group-label" role="presentation">
              {{ group.label }}
            </div>
            <button
              v-for="entry in group.entries"
              :id="optionId(entry.index)"
              :key="entry.item.key"
              type="button"
              role="option"
              class="palette-option"
              :class="{ active: entry.index === activeIndex }"
              :aria-selected="entry.index === activeIndex"
              :data-palette-group="entry.item.group"
              @mouseenter="activeIndex = entry.index"
              @click="activateItem(entry.item)"
            >
              <span class="palette-option-main">
                <span v-if="entry.item.badge" class="palette-badge">{{
                  entry.item.badge
                }}</span>
                <span class="palette-option-label">{{ entry.item.label }}</span>
              </span>
              <span v-if="entry.item.meta" class="palette-option-meta">{{
                entry.item.meta
              }}</span>
            </button>
          </template>
        </div>

        <div class="palette-footer" aria-hidden="true">
          <span>↑↓ Navigate</span>
          <span>Enter Open</span>
          <span>Esc Close</span>
        </div>
      </DialogContent>
    </DialogPortal>
  </DialogRoot>
</template>

<style scoped>
.palette-overlay {
  position: fixed;
  inset: 0;
  background: rgba(16, 18, 20, 0.55);
  z-index: 1000;
}
.palette-dialog {
  position: fixed;
  top: min(14vh, 110px);
  left: 50%;
  transform: translateX(-50%);
  width: min(600px, calc(100vw - 24px));
  max-height: calc(100vh - 48px);
  display: grid;
  grid-template-rows: auto auto auto minmax(0, 1fr) auto;
  background: var(--panel);
  color: var(--ink);
  border: 1px solid var(--line);
  border-radius: var(--card);
  box-shadow: 0 16px 40px rgba(0, 0, 0, 0.28);
  z-index: 1001;
  overflow: hidden;
  box-sizing: border-box;
}
.palette-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--s2);
  padding: var(--s3) var(--s4);
  border-bottom: 1px solid var(--line);
}
.palette-title {
  margin: 0;
  font: var(--heading);
  color: var(--ink);
}
.palette-close {
  min-height: 28px;
  padding: 2px 8px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  color: var(--muted);
  font: var(--code);
  cursor: pointer;
}
.palette-close:hover {
  color: var(--ink);
  border-color: var(--accent);
}
.palette-close:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: 2px;
}
.palette-input-wrap {
  display: flex;
  align-items: center;
  gap: var(--s2);
  padding: var(--s3) var(--s4);
  border-bottom: 1px solid var(--line);
  background: var(--canvas);
}
.palette-search-icon {
  color: var(--muted);
}
.palette-input {
  flex: 1 1 auto;
  min-width: 0;
  border: 0;
  background: transparent;
  color: var(--ink);
  font: var(--body);
  font-size: 15px;
  outline: none;
}
.palette-input:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: 2px;
  border-radius: 4px;
}
.palette-status {
  padding: var(--s2) var(--s4);
  border-bottom: 1px solid var(--line);
  color: var(--muted);
  font: var(--small);
}
.palette-results {
  overflow-y: auto;
  max-height: min(52vh, 380px);
  padding: var(--s2);
  display: grid;
  gap: 2px;
}
.palette-group-label {
  padding: var(--s2) var(--s2) var(--s1);
  color: var(--muted);
  font: var(--small);
  font-weight: 600;
}
.palette-option {
  width: 100%;
  min-height: 36px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--s3);
  padding: var(--s2) var(--s3);
  border: 1px solid transparent;
  border-radius: var(--control);
  background: transparent;
  color: var(--ink);
  font: var(--body);
  text-align: left;
  cursor: pointer;
}
.palette-option.active,
.palette-option:hover {
  background: color-mix(in srgb, var(--accent) 12%, var(--subtle));
  border-color: color-mix(in srgb, var(--accent) 40%, var(--line));
}
.palette-option:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: -2px;
}
.palette-option-main {
  display: flex;
  align-items: center;
  gap: var(--s2);
  min-width: 0;
}
.palette-badge {
  flex: none;
  padding: 1px 6px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--subtle);
  color: var(--muted);
  font: var(--small);
  text-transform: capitalize;
  white-space: nowrap;
}
.palette-option-label {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.palette-option-meta {
  flex: none;
  color: var(--muted);
  font: var(--code);
  font-size: 11px;
  max-width: 18ch;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.palette-empty {
  margin: 0;
  padding: var(--s4);
  text-align: center;
  color: var(--muted);
  font: var(--small);
}
.palette-footer {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s4);
  padding: var(--s2) var(--s4);
  border-top: 1px solid var(--line);
  background: var(--subtle);
  color: var(--muted);
  font: var(--small);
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
@media (prefers-reduced-motion: reduce) {
  .palette-overlay,
  .palette-dialog {
    animation: none !important;
    transition: none !important;
  }
}
</style>
