<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from "vue";
import ThemeSelector from "./ThemeSelector.vue";
import ConnectionStatus from "./ConnectionStatus.vue";
import ChangesFeed from "./ChangesFeed.vue";
import SavedViews from "./SavedViews.vue";
import CommandPalette from "./CommandPalette.vue";
import { isIssuesHash } from "../api/issues";
import { isGraphHash } from "../graph/focus";
import { useChangesSummary } from "../composables/useChangesSummary";
const props = withDefaults(
  defineProps<{
    page: "board" | "search" | "issue";
    connection?: "connecting" | "live" | "polling" | "stale";
    lastSuccess?: string;
    initialHash?: string;
    projectId?: string;
    projectName?: string;
    boardRevision?: string;
    issueDisplayById?: ReadonlyMap<string, string>;
    changesEnabled?: boolean;
    searchEnabled?: boolean;
  }>(),
  {
    changesEnabled: true,
    searchEnabled: true,
  },
);
const showProjectTools = computed(() => Boolean(props.projectId?.trim()));
const trimmedProjectName = computed(() => props.projectName?.trim() || "");
const trimmedProjectId = computed(() => props.projectId?.trim() || "");
const shortProjectId = computed(() =>
  trimmedProjectId.value ? trimmedProjectId.value.slice(0, 8) : "",
);
const projectTooltip = computed(() => {
  if (trimmedProjectName.value && trimmedProjectId.value) {
    return `${trimmedProjectName.value} (${trimmedProjectId.value})`;
  }
  return trimmedProjectName.value || trimmedProjectId.value || undefined;
});
const changesOpen = ref(false);
const changesMounted = ref(false);
const savedViewsOpen = ref(false);
const paletteOpen = ref(false);
const paletteInvoker = ref<HTMLElement | null>(null);
const paletteTriggerRef = ref<HTMLButtonElement | null>(null);
const changesSummary = useChangesSummary({
  projectId: () => props.projectId,
  boardRevision: () => props.boardRevision ?? "",
  enabled: () => showProjectTools.value && props.changesEnabled !== false,
  suspended: () => changesOpen.value,
});
function toggleChanges() {
  changesOpen.value = !changesOpen.value;
  if (changesOpen.value && props.changesEnabled !== false) {
    changesMounted.value = true;
  }
}
function toggleSavedViews() {
  savedViewsOpen.value = !savedViewsOpen.value;
}
function openPaletteFromTrigger() {
  paletteInvoker.value = paletteTriggerRef.value;
  paletteOpen.value = true;
}
function isEditableElement(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  if (target.isContentEditable) return true;
  const tag = target.tagName;
  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT";
}
function handleGlobalKeydown(event: KeyboardEvent) {
  if (
    (event.metaKey || event.ctrlKey) &&
    !event.altKey &&
    !event.shiftKey &&
    event.key.toLowerCase() === "k"
  ) {
    event.preventDefault();
    if (!paletteOpen.value) {
      paletteInvoker.value =
        document.activeElement instanceof HTMLElement
          ? document.activeElement
          : paletteTriggerRef.value;
    }
    paletteOpen.value = !paletteOpen.value;
    return;
  }
  if (
    event.key === "/" &&
    !event.metaKey &&
    !event.ctrlKey &&
    !event.altKey &&
    !paletteOpen.value
  ) {
    if (
      isEditableElement(document.activeElement) ||
      isEditableElement(event.target)
    ) {
      return;
    }
    event.preventDefault();
    paletteInvoker.value =
      document.activeElement instanceof HTMLElement
        ? document.activeElement
        : paletteTriggerRef.value;
    paletteOpen.value = true;
  }
}
function handleUnreadState(payload: { count: number; hasMore: boolean }) {
  changesSummary.syncFromFeed(payload.count, payload.hasMore);
}
const hash = ref(props.initialHash ?? location.hash);
const sync = () => {
  hash.value = location.hash;
};
onMounted(() => {
  window.addEventListener("hashchange", sync);
  window.addEventListener("keydown", handleGlobalKeydown);
});
onUnmounted(() => {
  window.removeEventListener("hashchange", sync);
  window.removeEventListener("keydown", handleGlobalKeydown);
});
const active = computed(() =>
  props.page === "search"
    ? "search"
    : props.page === "issue"
      ? "issue"
      : props.page === "board" && isIssuesHash(hash.value)
        ? "issues"
        : props.page === "board" && isGraphHash(hash.value)
          ? "graph"
          : "overview",
);
</script>
<template>
  <div class="rhizome-board">
    <header class="board-header">
      <div class="board-wrap board-header-inner">
        <div class="board-brand">
          <a href="/" class="board-logo"
            ><svg
              width="32"
              height="34"
              viewBox="0 0 32 34"
              fill="none"
              stroke="currentColor"
              stroke-width="2.4"
              stroke-linecap="round"
              aria-hidden="true"
            >
              <path
                d="M16 7v8m-11-5 8 7m14-7-8 7M16 22v9m-2-10-9 7m13-7 9 7M13 15H3m16 0h10"
              />
              <circle cx="16" cy="18" r="4" fill="var(--panel)" />
              <g stroke="var(--accent)">
                <circle cx="16" cy="4" r="2.6" />
                <circle cx="4" cy="8" r="2.5" />
                <circle cx="28" cy="8" r="2.5" />
              </g>
            </svg>
            Rhizome</a
          ><span
            v-if="trimmedProjectName"
            class="board-project-name"
            :title="projectTooltip"
            data-project-identity
            >{{ trimmedProjectName }}</span
          ><span
            v-else-if="shortProjectId"
            class="board-project-id"
            :title="projectTooltip"
            data-project-identity
            >{{ shortProjectId }}</span
          >
        </div>
        <nav aria-label="Main navigation">
          <a href="/" :aria-current="active === 'overview' ? 'page' : undefined"
            ><svg class="icon" viewBox="0 0 24 24" aria-hidden="true">
              <rect x="3" y="3" width="7" height="7" rx="1.5" />
              <rect x="14" y="3" width="7" height="7" rx="1.5" />
              <rect x="3" y="14" width="7" height="7" rx="1.5" />
              <rect x="14" y="14" width="7" height="7" rx="1.5" />
            </svg>
            Overview</a
          ><a
            href="/#issues"
            :aria-current="active === 'issues' ? 'page' : undefined"
            ><svg class="icon" viewBox="0 0 24 24" aria-hidden="true">
              <path d="M8 6h13M8 12h13M8 18h13" />
              <circle cx="4" cy="6" r="1" />
              <circle cx="4" cy="12" r="1" />
              <circle cx="4" cy="18" r="1" />
            </svg>
            Issues</a
          ><a
            href="/#graph"
            :aria-current="active === 'graph' ? 'page' : undefined"
            ><svg class="icon" viewBox="0 0 24 24" aria-hidden="true">
              <rect x="9" y="2" width="6" height="6" rx="1.4" />
              <rect x="2" y="16" width="6" height="6" rx="1.4" />
              <rect x="16" y="16" width="6" height="6" rx="1.4" />
              <path d="M12 8v4m-7 4v-4h14v4" />
            </svg>
            Graph</a
          ><a
            href="/search"
            :aria-current="active === 'search' ? 'page' : undefined"
            ><svg class="icon" viewBox="0 0 24 24" aria-hidden="true">
              <circle cx="10" cy="10" r="7" />
              <path d="m15.2 15.2 5.2 5.2" />
            </svg>
            Search</a
          >
        </nav>
        <div class="board-actions">
          <button
            ref="paletteTriggerRef"
            type="button"
            class="changes-toggle-btn palette-trigger-btn"
            :aria-expanded="paletteOpen"
            aria-haspopup="dialog"
            data-command-palette-trigger
            @click="openPaletteFromTrigger"
          >
            <svg class="icon palette-trigger-icon" viewBox="0 0 24 24" aria-hidden="true">
              <circle cx="10" cy="10" r="7" />
              <path d="m15.2 15.2 5.2 5.2" />
            </svg>
            <span>Jump / Search</span>
            <kbd class="palette-kbd">⌘K</kbd>
          </button>
          <button
            v-if="showProjectTools"
            type="button"
            class="changes-toggle-btn"
            :aria-expanded="savedViewsOpen"
            data-saved-views-toggle
            @click="toggleSavedViews"
          >
            Views
          </button>
          <button
            v-if="showProjectTools"
            type="button"
            class="changes-toggle-btn"
            :aria-expanded="changesOpen"
            data-changes-toggle
            @click="toggleChanges"
          >
            Changes<span
              v-if="changesSummary.unreadCount.value > 0"
              class="changes-toggle-badge"
              data-changes-badge
              >{{ changesSummary.badgeLabel.value }}</span
            >
          </button>
          <slot name="actions" /><ConnectionStatus
            v-if="connection"
            :state="connection"
            :last-success="lastSuccess"
          /><ThemeSelector />
        </div>
      </div>
    </header>
    <div class="board-wrap board-content">
      <SavedViews
        v-if="showProjectTools && savedViewsOpen"
        :project-id="projectId"
        @close="savedViewsOpen = false"
      />
      <ChangesFeed
        v-if="showProjectTools && changesEnabled !== false && changesMounted"
        v-show="changesOpen"
        :project-id="projectId"
        :board-revision="boardRevision"
        :issue-display-by-id="issueDisplayById"
        :initial-first-visit="changesSummary.anchoredFirstVisit.value"
        @unread-state="handleUnreadState"
        @close="changesOpen = false"
      />
      <slot :active="active" />
    </div>
    <footer class="board-wrap board-footer">
      Generated locally by <code>rhizome-mcp board --serve</code>.
    </footer>
    <CommandPalette
      :open="paletteOpen"
      :project-id="projectId"
      :search-enabled="searchEnabled"
      :invoker="paletteInvoker"
      @close="paletteOpen = false"
    />
  </div>
</template>

<style scoped>
.board-brand {
  display: flex;
  align-items: center;
  gap: var(--s2);
  min-width: 0;
  max-width: 100%;
  flex: 0 1 auto;
}
.board-brand .board-logo {
  flex: none;
}
.board-project-name {
  min-width: 0;
  max-width: 24ch;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  padding: 2px 8px;
  border-left: 1px solid var(--line);
  color: var(--muted);
  font: var(--small);
  font-weight: 500;
}
.board-project-id {
  flex: none;
  padding: 2px 6px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  color: var(--muted);
  font: var(--code);
  font-size: 11px;
  white-space: nowrap;
}
.board-actions {
  max-width: 100%;
  min-width: 0;
}
@media (max-width: 720px) {
  .board-project-name {
    max-width: 14ch;
  }
  .board-actions {
    gap: var(--s2);
  }
  .palette-kbd {
    display: none;
  }
}
@media (max-width: 380px) {
  .board-project-name {
    max-width: 10ch;
    padding-left: 6px;
  }
  .palette-trigger-btn {
    padding: 4px 8px;
  }
}
.palette-trigger-icon {
  width: 14px;
  height: 14px;
}
.palette-kbd {
  display: inline-flex;
  align-items: center;
  padding: 0 5px;
  border: 1px solid var(--line);
  border-radius: 4px;
  background: var(--panel);
  color: var(--muted);
  font: var(--code);
  font-size: 11px;
  line-height: 16px;
}
.changes-toggle-btn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-height: 30px;
  padding: 4px 10px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  color: var(--ink);
  font: var(--small);
  font-weight: 500;
  cursor: pointer;
  white-space: nowrap;
}
.changes-toggle-btn:hover {
  border-color: var(--accent);
  color: var(--accent);
}
.changes-toggle-btn[aria-expanded="true"] {
  border-color: var(--accent);
  background: color-mix(in srgb, var(--accent) 12%, var(--panel));
  color: var(--accent);
}
.changes-toggle-btn:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: 2px;
}
.changes-toggle-badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 18px;
  height: 18px;
  padding: 0 5px;
  border-radius: 999px;
  background: var(--accent);
  color: var(--panel);
  font-size: 11px;
  font-weight: 600;
}
</style>
