<script setup lang="ts">
import { computed } from "vue";
import BoardShell from "./components/BoardShell.vue";
import Search from "./pages/Search.vue";
import Issue from "./pages/Issue.vue";
import type { Bootstrap } from "./api/bootstrap";
import type { IssueDTO } from "./api/decoders";
import {
  decodeExpectedIssue,
  issueResourcePath,
  useLiveResource,
} from "./composables/useLiveResource";

const props = defineProps<{ seed: Bootstrap }>();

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

const shellConnection = computed(() => {
  if (!issueLive) return undefined;
  return issueLive.status.value === "unavailable"
    ? "stale"
    : issueLive.status.value;
});

const formattedLastSuccess = computed(() => {
  const value = issueLive?.lastSuccess.value;
  if (!value) return undefined;
  return `${value.toISOString().replace("T", " ").slice(0, 19)} UTC`;
});
</script>

<template>
  <BoardShell
    :page="seed.page"
    :connection="shellConnection"
    :last-success="formattedLastSuccess"
  >
    <Search v-if="seed.page === 'search'" :seed="seed.data" />
    <Issue
      v-else-if="seed.page === 'issue' && issueLive"
      :data="issueLive.data.value"
      :status="issueLive.status.value"
      :last-success="issueLive.lastSuccess.value"
    />
  </BoardShell>
</template>
