<script setup lang="ts">
import { computed } from "vue";
import type { BoardDTO } from "../api/decoders";
import type { PromptDescriptor } from "../prompts/types";
import CopyPromptButton from "./CopyPromptButton.vue";
import IssueLink from "./IssueLink.vue";

type ReviewItem = BoardDTO["review_requests"][number];

const props = withDefaults(
  defineProps<{
    review: ReviewItem;
    expanded: boolean;
    snapshotAt?: string;
    promptAction?: PromptDescriptor | null;
    promptUnavailableReason?: string | null;
  }>(),
  {
    snapshotAt: undefined,
    promptAction: null,
    promptUnavailableReason: null,
  },
);

const emit = defineEmits<{
  (event: "toggle"): void;
}>();

function formatUTC(value: string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return `${date.toISOString().replace("T", " ").slice(0, 19)} UTC`;
}

const displayId = computed(() =>
  typeof props.review.issue_display_id === "string" &&
  props.review.issue_display_id.trim()
    ? props.review.issue_display_id.trim()
    : null,
);

const issueTitle = computed(() =>
  typeof props.review.issue_title === "string" &&
  props.review.issue_title.trim()
    ? props.review.issue_title.trim()
    : (displayId.value ?? props.review.issue_id),
);

const createdUTC = computed(() => formatUTC(props.review.created_at));
const age = computed(() => {
  const seconds = Math.max(
    0,
    Math.floor(
      (Date.parse(props.snapshotAt ?? props.review.created_at) -
        Date.parse(props.review.created_at)) /
        1000,
    ),
  );
  if (!Number.isFinite(seconds)) return createdUTC.value;
  if (seconds < 60) return `${seconds} sec ago`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)} min ago`;
  if (seconds < 86400) return `${Math.floor(seconds / 3600)} hr ago`;
  return `${Math.floor(seconds / 86400)} days ago`;
});
</script>

<template>
  <li class="review-row" :data-review-id="review.id">
    <div class="review-main">
      <div class="review-issue">
        <IssueLink :display-id="displayId" :id="review.issue_id" />
        <span class="review-title">{{ issueTitle }}</span>
      </div>
      <div class="review-meta">
        <span>v{{ review.target_issue_version }}</span>
        <span aria-hidden="true">·</span>
        <span>{{ age }}</span>
      </div>
      <div
        v-if="promptAction || promptUnavailableReason"
        class="review-prompt-action"
      >
        <CopyPromptButton
          v-if="promptAction"
          :descriptors="[promptAction]"
        />
        <span
          v-else-if="promptUnavailableReason"
          class="review-prompt-note"
          data-review-prompt-reason
        >
          {{ promptUnavailableReason }}
        </span>
      </div>
      <button
        type="button"
        class="row-toggle"
        :aria-expanded="expanded"
        :aria-label="
          expanded
            ? `Collapse review ${review.id}`
            : `Expand review ${review.id}`
        "
        @click="emit('toggle')"
      >
        {{ expanded ? "▴" : "▾" }}
      </button>
    </div>
    <slot name="actions" />
    <div v-if="expanded" class="review-details">
      <dl class="detail-grid">
        <dt>Request ID</dt>
        <dd class="mono break-all">{{ review.id }}</dd>
        <dt>Issue ID</dt>
        <dd class="mono break-all">{{ review.issue_id }}</dd>
        <dt>Status</dt>
        <dd>{{ review.status }}</dd>
        <dt>Target version</dt>
        <dd>{{ review.target_issue_version }}</dd>
        <dt>Created</dt>
        <dd class="mono">{{ createdUTC }}</dd>
      </dl>
    </div>
  </li>
</template>

<style scoped>
.review-row {
  border-top: 1px solid var(--line);
  padding: var(--s3) var(--s4);
  list-style: none;
  overflow-wrap: anywhere;
}
.review-row:first-child {
  border-top: 0;
}
.review-main {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2) var(--s3);
}
.review-issue {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--s2);
  flex: 1 1 220px;
  min-width: 0;
}
.review-title {
  color: var(--ink);
  font-weight: 500;
}
.review-meta {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s1);
  font: var(--small);
  color: var(--muted);
}
.review-prompt-action {
  display: inline-flex;
  align-items: center;
  max-width: 100%;
}
.review-prompt-note {
  font: var(--small);
  color: var(--muted);
}
.mono {
  font: var(--code);
}
.break-all {
  word-break: break-all;
}
.row-toggle {
  min-height: 30px;
  padding: 4px 10px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  color: var(--ink);
  font: var(--small);
  cursor: pointer;
  white-space: nowrap;
}
.review-details {
  margin-top: var(--s3);
  padding: var(--s3);
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
}
.detail-grid {
  margin: 0;
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  gap: var(--s1) var(--s3);
  font: var(--small);
}
.detail-grid dt {
  color: var(--muted);
}
.detail-grid dd {
  margin: 0;
  color: var(--ink);
  overflow-wrap: anywhere;
}
</style>
