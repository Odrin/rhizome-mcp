<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from "vue";
import BoardShell from "./components/BoardShell.vue";
import Search from "./pages/Search.vue";
import Issue from "./pages/Issue.vue";
import Overview from "./pages/Overview.vue";
import Graph from "./pages/Graph.vue";
import Issues from "./pages/Issues.vue";
import type { Bootstrap } from "./api/bootstrap";
import { decodeBoard, type BoardDTO, type IssueDTO } from "./api/decoders";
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
let searchEvents: EventSource | undefined;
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
    searchEvents.addEventListener("ready", () => {
      searchConnection.value = "live";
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
onMounted(() => {
  if (props.seed.page !== "search") return;
  startSearchEvents();
  document.addEventListener("visibilitychange", searchVisibility);
  window.addEventListener("pagehide", stopSearchEvents);
  window.addEventListener("pageshow", startSearchEvents);
});
onUnmounted(() => {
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
  if (!boardLive) return "";
  return `${boardLive.data.value.generated_at}|${boardLive.lastSuccess.value?.getTime() ?? 0}`;
});

const shellProjectId = computed(() => {
  if (boardLive) return boardLive.data.value.project_id;
  if (issueLive) return issueLive.data.value.project_id;
  if (props.seed.page === "search") return props.seed.data.project_id;
  return undefined;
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
    :board-revision="boardRevision"
    :issue-display-by-id="issueDisplayById"
  >
    <template #default="{ active }">
      <Graph
        v-if="seed.page === 'board' && boardLive && active === 'graph'"
        :data="boardLive.data.value"
        :status="boardLive.status.value"
        :last-success="boardLive.lastSuccess.value"
      />
      <Issues
        v-else-if="seed.page === 'board' && boardLive && active === 'issues'"
        :status="boardLive.status.value"
        :last-success="boardLive.lastSuccess.value"
      />
      <Overview
        v-else-if="seed.page === 'board' && boardLive"
        :active="active"
        :data="boardLive.data.value"
        :status="boardLive.status.value"
        :last-success="boardLive.lastSuccess.value"
        @revalidate="boardLive.refresh()"
      />
      <Search v-else-if="seed.page === 'search'" :seed="seed.data" />
      <Issue
        v-else-if="seed.page === 'issue' && issueLive"
        :data="issueLive.data.value"
        :status="issueLive.status.value"
        :last-success="issueLive.lastSuccess.value"
      />
    </template>
  </BoardShell>
</template>
