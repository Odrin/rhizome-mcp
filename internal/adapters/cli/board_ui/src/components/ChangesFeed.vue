<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, useId, watch } from "vue";
import {
  fetchChanges,
  readVisitCursor,
  writeVisitCursor,
  type BoardChangeEventDTO,
  type ChangesCategory,
} from "../api/changes";
import EmptyState from "./EmptyState.vue";
import IssueLink from "./IssueLink.vue";

const props = withDefaults(
  defineProps<{
    projectId?: string;
    boardRevision?: string;
    issueDisplayById?: ReadonlyMap<string, string>;
    initialFirstVisit?: boolean;
  }>(),
  {
    projectId: undefined,
    boardRevision: "",
    issueDisplayById: undefined,
    initialFirstVisit: false,
  },
);

const emit = defineEmits<{
  (event: "unread-count", count: number): void;
  (event: "unread-state", payload: { count: number; hasMore: boolean }): void;
  (event: "close"): void;
}>();

const categorySelectId = useId();

const category = ref<ChangesCategory>("highlights");
const events = ref<BoardChangeEventDTO[]>([]);
const lastSeenEventId = ref<number | null>(null);
const latestEventId = ref<number>(0);
const nextEventId = ref<number>(0);
const hasMore = ref(false);
const cursorReset = ref(false);
const firstVisit = ref(false);
const showingHistory = ref(false);
const storageAvailable = ref(true);
const loading = ref(false);
const loadingMore = ref(false);
const errorMessage = ref<string | null>(null);
const initialized = ref(false);

let activeController: AbortController | null = null;
let requestSeq = 0;

function formatUTC(value: string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return `${date.toISOString().replace("T", " ").slice(0, 19)} UTC`;
}

const highestLoadedEventId = computed<number>(() => {
  let max = lastSeenEventId.value ?? 0;
  for (const item of events.value) {
    if (item.id > max) max = item.id;
  }
  return max;
});

const displayedEvents = computed(() =>
  [...events.value].sort((a, b) => b.id - a.id),
);

const unreadCount = computed(() => events.value.length);

watch([unreadCount, hasMore, initialized], ([count, more, ready]) => {
  if (!ready || errorMessage.value) return;
  emit("unread-count", count);
  emit("unread-state", { count, hasMore: more });
});

function cancelActive(): void {
  if (activeController) {
    activeController.abort();
    activeController = null;
  }
}

function mergeEvents(incoming: BoardChangeEventDTO[]): void {
  const byId = new Map<number, BoardChangeEventDTO>();
  for (const item of events.value) {
    byId.set(item.id, item);
  }
  for (const item of incoming) {
    byId.set(item.id, item);
  }
  events.value = [...byId.values()].sort((a, b) => a.id - b.id);
}

function issueLabel(item: BoardChangeEventDTO): string | null {
  if (item.issue_display_id && item.issue_display_id.trim()) {
    return item.issue_display_id.trim();
  }
  if (!item.issue_id) return null;
  return props.issueDisplayById?.get(item.issue_id) ?? item.issue_id;
}

async function initialize(): Promise<void> {
  cancelActive();
  const seq = ++requestSeq;
  const controller = new AbortController();
  activeController = controller;

  loading.value = true;
  errorMessage.value = null;
  cursorReset.value = false;
  firstVisit.value = false;
  showingHistory.value = false;
  events.value = [];
  hasMore.value = false;

  const stored = readVisitCursor(props.projectId);
  storageAvailable.value = stored.storageAvailable;

  try {
    if (stored.value === null) {
      const head = await fetchChanges(
        { sinceEventId: 0, limit: 1, category: "all" },
        controller.signal,
      );
      if (seq !== requestSeq) return;
      latestEventId.value = head.latest_event_id;
      lastSeenEventId.value = head.latest_event_id;
      nextEventId.value = head.latest_event_id;
      hasMore.value = false;
      firstVisit.value = true;
      if (stored.storageAvailable) {
        storageAvailable.value = writeVisitCursor(
          props.projectId,
          head.latest_event_id,
        );
      }
      initialized.value = true;
      return;
    }

    lastSeenEventId.value = stored.value;
    const page = await fetchChanges(
      { sinceEventId: stored.value, limit: 50, category: category.value },
      controller.signal,
    );
    if (seq !== requestSeq) return;
    latestEventId.value = page.latest_event_id;
    if (page.cursor_reset) {
      cursorReset.value = true;
      events.value = [];
      hasMore.value = false;
      nextEventId.value = page.latest_event_id;
    } else {
      events.value = page.events;
      hasMore.value = page.has_more;
      nextEventId.value = page.next_event_id;
      if (props.initialFirstVisit && page.events.length === 0) {
        firstVisit.value = true;
      }
    }
    initialized.value = true;
  } catch (err) {
    if (seq !== requestSeq) return;
    if (err instanceof DOMException && err.name === "AbortError") return;
    errorMessage.value =
      err instanceof Error && err.message.trim()
        ? err.message.trim()
        : "Failed to load changes.";
    initialized.value = true;
  } finally {
    if (seq === requestSeq) {
      loading.value = false;
      if (activeController === controller) activeController = null;
    }
  }
}

async function loadFrom(
  sinceEventId: number,
  options: { append: boolean; isHistory?: boolean },
): Promise<void> {
  if (options.append) {
    if (loading.value || loadingMore.value || !hasMore.value) return;
  } else {
    cancelActive();
  }
  const seq = ++requestSeq;
  const controller = new AbortController();
  activeController = controller;

  if (options.append) {
    loadingMore.value = true;
  } else {
    loading.value = true;
  }
  errorMessage.value = null;

  try {
    const page = await fetchChanges(
      { sinceEventId, limit: 50, category: category.value },
      controller.signal,
    );
    if (seq !== requestSeq) return;
    latestEventId.value = page.latest_event_id;
    if (page.cursor_reset) {
      cursorReset.value = true;
      if (!options.append) {
        events.value = [];
      }
      hasMore.value = false;
      nextEventId.value = page.latest_event_id;
      return;
    }
    cursorReset.value = false;
    if (options.isHistory) {
      firstVisit.value = false;
      showingHistory.value = true;
    }
    if (options.append) {
      mergeEvents(page.events);
    } else {
      events.value = page.events;
    }
    hasMore.value = page.has_more;
    nextEventId.value = page.next_event_id;
  } catch (err) {
    if (seq !== requestSeq) return;
    if (err instanceof DOMException && err.name === "AbortError") return;
    errorMessage.value =
      err instanceof Error && err.message.trim()
        ? err.message.trim()
        : "Failed to load changes.";
  } finally {
    if (seq === requestSeq) {
      loading.value = false;
      loadingMore.value = false;
      if (activeController === controller) activeController = null;
    }
  }
}

async function refreshTail(): Promise<void> {
  if (!initialized.value || loading.value || loadingMore.value) return;
  if (cursorReset.value || lastSeenEventId.value === null) return;
  if (hasMore.value) {
    // Do not skip unloaded intermediate pages on SSE invalidation.
    return;
  }
  const since =
    events.value.length > 0 ? highestLoadedEventId.value : lastSeenEventId.value;
  try {
    const page = await fetchChanges({
      sinceEventId: since,
      limit: 50,
      category: category.value,
    });
    latestEventId.value = page.latest_event_id;
    if (page.cursor_reset) {
      cursorReset.value = true;
      hasMore.value = false;
      return;
    }
    if (page.events.length > 0) {
      firstVisit.value = false;
      mergeEvents(page.events);
      nextEventId.value = page.next_event_id;
      hasMore.value = page.has_more;
    }
  } catch {
    // Preserve loaded state and unread anchor on transient invalidation failures.
  }
}

function loadRecentHistory(): void {
  void loadFrom(0, { append: false, isHistory: true });
}

function loadMore(): void {
  void loadFrom(nextEventId.value, { append: true });
}

function markAllRead(): void {
  const target = highestLoadedEventId.value;
  if (target <= (lastSeenEventId.value ?? 0) && events.value.length === 0) {
    return;
  }
  const hadMore = hasMore.value;
  lastSeenEventId.value = target;
  firstVisit.value = false;
  showingHistory.value = false;
  cursorReset.value = false;
  if (storageAvailable.value) {
    storageAvailable.value = writeVisitCursor(props.projectId, target);
  }
  events.value = [];
  nextEventId.value = target;
  hasMore.value = false;
  if (hadMore) {
    void loadFrom(target, { append: false });
  }
}

function resetCursorToHead(): void {
  const target = latestEventId.value;
  lastSeenEventId.value = target;
  cursorReset.value = false;
  firstVisit.value = false;
  showingHistory.value = false;
  events.value = [];
  nextEventId.value = target;
  hasMore.value = false;
  if (storageAvailable.value) {
    storageAvailable.value = writeVisitCursor(props.projectId, target);
  }
}

function onCategoryChange(event: Event): void {
  category.value = (event.target as HTMLSelectElement).value as ChangesCategory;
  if (!initialized.value || lastSeenEventId.value === null) return;
  const start = showingHistory.value ? 0 : lastSeenEventId.value;
  void loadFrom(start, { append: false });
}

watch(
  () => props.projectId,
  (next, prev) => {
    if (next !== prev) {
      void initialize();
    }
  },
);

watch(
  () => props.boardRevision,
  (next, prev) => {
    if (!next || next === prev) return;
    if (!prev && !initialized.value) return;
    void refreshTail();
  },
);

onMounted(() => {
  void initialize();
});

onUnmounted(() => {
  cancelActive();
});
</script>

<template>
  <section
    class="board-panel changes-feed"
    aria-label="Project changes"
    data-changes-feed
  >
    <div class="changes-header">
      <div class="changes-title-group">
        <h2>
          Changes since last visit
          <small v-if="unreadCount" data-changes-unread-count>{{
            hasMore ? `${unreadCount}+` : unreadCount
          }}</small>
        </h2>
        <p v-if="lastSeenEventId !== null" class="changes-anchor">
          Cursor: event #{{ lastSeenEventId }} · Head: #{{ latestEventId }}
        </p>
      </div>

      <div class="changes-controls">
        <label class="sr-only" :for="categorySelectId">Event filter</label>
        <select
          :id="categorySelectId"
          :value="category"
          class="changes-select"
          @change="onCategoryChange"
        >
          <option value="highlights">Highlights</option>
          <option value="all">All events</option>
          <option value="attempt">Attempts</option>
          <option value="blocker">Blockers</option>
          <option value="review">Reviews</option>
        </select>
        <button
          type="button"
          class="changes-btn secondary"
          :disabled="loading || events.length === 0"
          @click="markAllRead"
        >
          Mark all read
        </button>
        <button
          type="button"
          class="changes-btn secondary"
          aria-label="Close changes"
          @click="emit('close')"
        >
          Close
        </button>
      </div>
    </div>

    <div class="board-panel-body">
      <p
        v-if="!storageAvailable"
        class="changes-warning"
        role="status"
        data-changes-storage-warning
      >
        Browser storage is unavailable; your visit cursor is kept only for this
        tab.
      </p>

      <div
        v-if="errorMessage"
        class="changes-error"
        role="alert"
        data-changes-error
      >
        <p>{{ errorMessage }}</p>
        <button
          type="button"
          class="changes-btn"
          @click="initialize"
        >
          Retry
        </button>
      </div>

      <div
        v-else-if="cursorReset"
        class="changes-warning-box"
        role="status"
        data-changes-cursor-reset
      >
        <p>
          Saved visit cursor is ahead of the project's latest event
          (#{{ latestEventId }}). Reset it to resume tracking changes.
        </p>
        <button
          type="button"
          class="changes-btn"
          @click="resetCursorToHead"
        >
          Reset cursor to current head
        </button>
      </div>

      <p v-else-if="loading && events.length === 0" class="changes-muted">
        Loading changes…
      </p>

      <div
        v-else-if="firstVisit && events.length === 0"
        class="changes-empty"
        data-changes-first-visit
      >
        <EmptyState
          :message="`First visit recorded at event #${lastSeenEventId ?? 0}. New changes will appear here.`"
        />
        <button
          v-if="latestEventId > 0"
          type="button"
          class="changes-btn secondary"
          @click="loadRecentHistory"
        >
          Load recent history
        </button>
      </div>

      <div v-else-if="events.length === 0" class="changes-empty">
        <EmptyState message="No new changes since your last visit." />
        <button
          v-if="latestEventId > 0 && !showingHistory"
          type="button"
          class="changes-btn secondary"
          @click="loadRecentHistory"
        >
          Load recent history
        </button>
      </div>

      <template v-else>
        <ul class="changes-list" data-changes-list>
          <li
            v-for="item in displayedEvents"
            :key="item.id"
            class="change-row"
            :data-event-id="item.id"
            :data-category="item.category"
          >
            <div class="change-main">
              <span class="change-badge" :class="`cat-${item.category}`">
                {{ item.category }}
              </span>
              <span class="change-summary">{{ item.summary }}</span>
              <IssueLink
                v-if="item.issue_id || item.issue_display_id"
                :id="item.issue_id"
                :display-id="issueLabel(item)"
              />
              <span
                v-if="item.issue_title"
                class="change-issue-title"
                :title="item.issue_title"
                >{{ item.issue_title }}</span
              >
            </div>
            <div class="change-meta mono">
              <span>#{{ item.id }}</span>
              <span aria-hidden="true">·</span>
              <time>{{ formatUTC(item.created_at) }}</time>
            </div>
          </li>
        </ul>
        <div v-if="hasMore" class="changes-more">
          <button
            type="button"
            class="changes-btn"
            :disabled="loadingMore"
            @click="loadMore"
          >
            {{ loadingMore ? "Loading…" : "Load more" }}
          </button>
        </div>
      </template>
    </div>
  </section>
</template>

<style scoped>
.changes-feed {
  margin-bottom: var(--s5);
}
.changes-header {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: center;
  gap: var(--s2) var(--s4);
  padding: var(--s3) var(--s5);
}
.changes-header h2 {
  padding: 0;
  margin: 0;
}
.changes-title-group {
  display: grid;
  gap: 2px;
}
.changes-anchor {
  margin: 0;
  font: var(--small);
  color: var(--muted);
}
.changes-controls {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2);
}
.changes-select,
.changes-btn {
  min-height: 32px;
  padding: 4px 10px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background-color: var(--panel);
  color: var(--ink);
  font: var(--small);
  font-weight: 500;
}
.changes-select {
  padding-right: 30px;
}
.changes-btn {
  cursor: pointer;
  background: var(--accent);
  border-color: var(--accent);
  color: var(--panel);
}
.changes-btn.secondary {
  background: var(--subtle);
  border-color: var(--line);
  color: var(--ink);
}
.changes-btn:disabled {
  opacity: 0.6;
  cursor: not-allowed;
}
.changes-warning,
.changes-warning-box,
.changes-error {
  margin: 0 0 var(--s3);
  padding: var(--s2) var(--s3);
  border: 1px solid var(--running);
  border-radius: var(--control);
  background: color-mix(in srgb, var(--running) 10%, var(--panel));
  font: var(--small);
  color: var(--ink);
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--s2);
}
.changes-error {
  border-color: var(--blocked);
  background: color-mix(in srgb, var(--blocked) 10%, var(--panel));
}
.changes-warning-box p,
.changes-error p {
  margin: 0;
}
.changes-empty {
  display: grid;
  justify-items: start;
  gap: var(--s2);
}
.changes-muted {
  margin: 0;
  font: var(--small);
  color: var(--muted);
}
.changes-list {
  margin: 0;
  padding: 0;
  list-style: none;
}
.change-row {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: baseline;
  gap: var(--s1) var(--s3);
  padding: var(--s2) 0;
  border-top: 1px solid var(--line);
  overflow-wrap: anywhere;
}
.change-row:first-child {
  border-top: 0;
}
.change-main {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--s2);
  min-width: 0;
}
.change-badge {
  display: inline-block;
  padding: 0 6px;
  border: 1px solid var(--line);
  border-radius: 999px;
  font: var(--small);
  color: var(--muted);
  text-transform: capitalize;
}
.change-badge.cat-attempt {
  color: var(--done);
  border-color: color-mix(in srgb, var(--done) 45%, var(--line));
}
.change-badge.cat-blocker {
  color: var(--blocked);
  border-color: color-mix(in srgb, var(--blocked) 45%, var(--line));
}
.change-badge.cat-review {
  color: var(--review);
  border-color: color-mix(in srgb, var(--review) 45%, var(--line));
}
.change-summary {
  color: var(--ink);
  font: var(--small);
  font-weight: 500;
}
.change-issue-title {
  max-width: 28ch;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--muted);
  font: var(--small);
}
.change-meta {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s1);
  font: var(--small);
  color: var(--muted);
}
.mono {
  font: var(--code);
}
.changes-more {
  margin-top: var(--s3);
}
.sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  margin: -1px;
  overflow: hidden;
  clip-path: inset(50%);
  white-space: nowrap;
  border: 0;
}
</style>
