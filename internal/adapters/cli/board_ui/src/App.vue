<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watchEffect } from "vue";
import BoardShell from "./components/BoardShell.vue";
import Search from "./pages/Search.vue";
import Issue from "./pages/Issue.vue";
import Overview from "./pages/Overview.vue";
import Graph from "./pages/Graph.vue";
import Issues from "./pages/Issues.vue";
import type { Bootstrap } from "./api/bootstrap";
import { decodeBoard, type BoardDTO, type IssueDTO } from "./api/decoders";
import { isIssuesHash } from "./api/issues";
import { isGraphHash } from "./graph/focus";
import {
  BOARD_RESOURCE_PATH,
  decodeExpectedIssue,
  issueResourcePath,
  useLiveResource,
} from "./composables/useLiveResource";

const props = defineProps<{ seed: Bootstrap }>();

const boardLive =
  props.seed.page === "board"
    ? useLiveResource<BoardDTO>({
        path: BOARD_RESOURCE_PATH,
        initial: props.seed.data,
        etag: props.seed.etag,
        decode: decodeBoard,
      })
    : null;

const issueLive =
  props.seed.page === "issue"
    ? useLiveResource<IssueDTO>({
        path: issueResourcePath(
          props.seed.data.Issue.DisplayID || props.seed.data.Issue.ID,
        ),
        initial: props.seed.data,
        etag: props.seed.etag,
        decode: decodeExpectedIssue({
          id: props.seed.data.Issue.ID,
          displayId: props.seed.data.Issue.DisplayID,
        }),
      })
    : null;

const activeLive = boardLive ?? issueLive;
const searchConnection = ref<"connecting" | "live" | "stale">("connecting");
const searchRevision = ref(0);
let searchReadyWatermark: string | null = null;
let searchEvents: EventSource | undefined;

function extractEventWatermark(event: Event): string | null {
  const data = (event as MessageEvent).data;
  if (typeof data !== "string" || !data.trim()) return null;
  try {
    const parsed = JSON.parse(data) as { watermark?: unknown };
    return typeof parsed?.watermark === "string" && parsed.watermark.trim()
      ? parsed.watermark.trim()
      : null;
  } catch {
    return null;
  }
}

function stopSearchEvents() {
  searchEvents?.close();
  searchEvents = undefined;
}
function startSearchEvents() {
  if (
    props.seed.page !== "search" ||
    searchEvents ||
    document.visibilityState === "hidden"
  )
    return;
  searchConnection.value = "connecting";
  try {
    searchEvents = new EventSource("/api/events");
    searchEvents.addEventListener("open", () => {
      searchConnection.value = "live";
    });
    searchEvents.addEventListener("ready", (event) => {
      searchConnection.value = "live";
      const watermark = extractEventWatermark(event);
      if (watermark) {
        if (searchReadyWatermark === null) {
          searchReadyWatermark = watermark;
        } else if (watermark !== searchReadyWatermark) {
          searchReadyWatermark = watermark;
          searchRevision.value += 1;
        }
      }
    });
    searchEvents.addEventListener("board_changed", (event) => {
      searchConnection.value = "live";
      const watermark = extractEventWatermark(event);
      if (watermark) {
        searchReadyWatermark = watermark;
      }
      searchRevision.value += 1;
    });
    searchEvents.addEventListener("board_error", () => {
      searchConnection.value = "stale";
    });
    searchEvents.addEventListener("error", () => {
      searchConnection.value = "stale";
    });
  } catch {
    searchConnection.value = "stale";
  }
}
function searchVisibility() {
  if (document.visibilityState === "hidden") stopSearchEvents();
  else startSearchEvents();
}
const currentHash = ref(location.hash);
function syncHash() {
  currentHash.value = location.hash;
}
onMounted(() => {
  window.addEventListener("hashchange", syncHash);
  if (props.seed.page !== "search") return;
  startSearchEvents();
  document.addEventListener("visibilitychange", searchVisibility);
  window.addEventListener("pagehide", stopSearchEvents);
  window.addEventListener("pageshow", startSearchEvents);
});
onUnmounted(() => {
  window.removeEventListener("hashchange", syncHash);
  stopSearchEvents();
  document.removeEventListener("visibilitychange", searchVisibility);
  window.removeEventListener("pagehide", stopSearchEvents);
  window.removeEventListener("pageshow", startSearchEvents);
});

const shellConnection = computed(() => {
  if (!activeLive)
    return props.seed.page === "search" ? searchConnection.value : undefined;
  return activeLive.status.value === "unavailable"
    ? "stale"
    : activeLive.status.value;
});

const formattedLastSuccess = computed(() => {
  const value = activeLive?.lastSuccess.value;
  if (!value) return undefined;
  return `${value.toISOString().replace("T", " ").slice(0, 19)} UTC`;
});

const boardRevision = computed(() => {
  if (boardLive) {
    return `${boardLive.data.value.generated_at}|${boardLive.lastSuccess.value?.getTime() ?? 0}`;
  }
  if (issueLive) {
    return `${issueLive.data.value.Issue.Version}|${issueLive.lastSuccess.value?.getTime() ?? 0}`;
  }
  if (props.seed.page === "search") {
    return searchRevision.value > 0 ? `search|${searchRevision.value}` : "";
  }
  return "";
});

const shellProjectId = computed(() => {
  if (boardLive) return boardLive.data.value.project_id;
  if (issueLive) return issueLive.data.value.project_id;
  if (props.seed.page === "search") return props.seed.data.project_id;
  return undefined;
});

const shellProjectName = computed(() => {
  if (boardLive) return boardLive.data.value.project_name;
  if (issueLive) return issueLive.data.value.project_name;
  if (props.seed.page === "search") return props.seed.data.project_name;
  return undefined;
});

const activePageView = computed<
  "overview" | "issues" | "graph" | "search" | "issue"
>(() => {
  if (props.seed.page === "search") return "search";
  if (props.seed.page === "issue") return "issue";
  if (isIssuesHash(currentHash.value)) return "issues";
  if (isGraphHash(currentHash.value)) return "graph";
  return "overview";
});

const documentTitle = computed(() => {
  const project = shellProjectName.value?.trim() || "";
  if (activePageView.value === "issue" && issueLive) {
    const issueId =
      issueLive.data.value.Issue.DisplayID || issueLive.data.value.Issue.ID;
    return project
      ? `${issueId} · ${project} — Rhizome`
      : `${issueId} — Rhizome`;
  }
  const viewLabel =
    activePageView.value === "issues"
      ? "Issues"
      : activePageView.value === "graph"
        ? "Graph"
        : activePageView.value === "search"
          ? "Search"
          : "Overview";
  return project ? `${project} · ${viewLabel} — Rhizome` : `${viewLabel} — Rhizome`;
});

watchEffect(() => {
  document.title = documentTitle.value;
});

const knownEpics = computed(() => {
  if (!boardLive) return [];
  const epics: { id: string; displayId: string; title: string }[] = [];
  for (const node of boardLive.data.value.planning_graph.nodes) {
    if (String(node.type ?? "").toLowerCase() !== "epic") continue;
    const id = typeof node.id === "string" ? node.id.trim() : "";
    if (!id) continue;
    const displayId =
      typeof node.display_id === "string" && node.display_id.trim()
        ? node.display_id.trim()
        : id;
    epics.push({
      id,
      displayId,
      title: typeof node.title === "string" ? node.title : displayId,
    });
  }
  return epics.sort((a, b) =>
    a.displayId.localeCompare(b.displayId, undefined, { numeric: true }),
  );
});

const issueDisplayById = computed<Map<string, string>>(() => {
  const map = new Map<string, string>();
  if (!boardLive) return map;
  const board = boardLive.data.value;
  for (const node of board.planning_graph.nodes) {
    if (typeof node.id === "string" && typeof node.display_id === "string" && node.display_id.trim()) {
      map.set(node.id, node.display_id.trim());
    }
  }
  for (const issue of board.blocked_issues) {
    if (typeof issue.id === "string" && typeof issue.display_id === "string" && issue.display_id.trim()) {
      map.set(issue.id, issue.display_id.trim());
    }
  }
  for (const attempt of board.active_attempts) {
    if (attempt.issue_id && attempt.issue_display_id) {
      map.set(attempt.issue_id, attempt.issue_display_id);
    }
  }
  for (const rev of board.review_requests) {
    if (rev.issue_id && rev.issue_display_id) {
      map.set(rev.issue_id, rev.issue_display_id);
    }
  }
  return map;
});
</script>

<template>
  <BoardShell
    :page="seed.page"
    :connection="shellConnection"
    :last-success="formattedLastSuccess"
    :project-id="shellProjectId"
    :project-name="shellProjectName"
    :board-revision="boardRevision"
    :issue-display-by-id="issueDisplayById"
  >
    <template #default="{ active }">
      <Graph
        v-if="seed.page === 'board' && boardLive && active === 'graph'"
        :data="boardLive.data.value"
        :status="boardLive.status.value"
        :last-success="boardLive.lastSuccess.value"
        :project-id="shellProjectId"
        :board-revision="boardRevision"
        :known-epics="knownEpics"
      />
      <Issues
        v-else-if="seed.page === 'board' && boardLive && active === 'issues'"
        :project-id="shellProjectId"
        :status="boardLive.status.value"
        :last-success="boardLive.lastSuccess.value"
        :board-revision="boardRevision"
        :data-generated-at="boardLive.data.value.generated_at"
        :known-epics="knownEpics"
      />
      <Overview
        v-else-if="seed.page === 'board' && boardLive"
        :active="active"
        :data="boardLive.data.value"
        :status="boardLive.status.value"
        :last-success="boardLive.lastSuccess.value"
        @revalidate="boardLive.refresh()"
      />
      <Search
        v-else-if="seed.page === 'search'"
        :seed="seed.data"
        :live-revision="searchRevision"
      />
      <Issue
        v-else-if="seed.page === 'issue' && issueLive"
        :data="issueLive.data.value"
        :status="issueLive.status.value"
        :last-success="issueLive.lastSuccess.value"
        @revalidate="issueLive.refresh()"
      />
    </template>
  </BoardShell>
</template>
