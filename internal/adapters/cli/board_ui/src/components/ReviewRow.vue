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
const freshness = computed<"fresh" | "stale" | "unknown">(() => {
  const value = props.review.target_freshness;
  if (value === "fresh" || value === "stale" || value === "unknown") {
    return value;
  }
  return "unknown";
});
const freshnessLabel = computed(() => {
  if (freshness.value === "fresh") return "Fresh";
  if (freshness.value === "stale") return "Stale target";
  return "Freshness unknown";
});
const freshnessDetail = computed(() => {
  if (freshness.value === "fresh") {
    return "Fresh — frozen target matches current issue state";
  }
  if (freshness.value === "stale") {
    return "Stale — issue changed after frozen target";
  }
  return "Unknown — server did not report target freshness";
});
const hasTargetEvent = computed(
  () =>
    typeof props.review.target_event_id === "number" &&
    Number.isFinite(props.review.target_event_id) &&
    props.review.target_event_id > 0,
);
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
  <li
    class="review-row"
    :data-review-id="review.id"
    :data-freshness="freshness"
  >
    <div class="review-main">
      <div class="review-issue">
        <IssueLink :display-id="displayId" :id="review.issue_id" />
        <span class="review-title">{{ issueTitle }}</span>
      </div>
      <div class="review-meta">
        <span
          class="freshness-badge"
          :class="`freshness-${freshness}`"
          :data-review-freshness="freshness"
        >
          {{ freshnessLabel }}
        </span>
        <span>v{{ review.target_issue_version }}</span>
        <span aria-hidden="true">·</span>
        <span :title="createdUTC">{{ age }}</span>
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
        <dt>Target freshness</dt>
        <dd>{{ freshnessDetail }}</dd>
        <dt>Target version</dt>
        <dd>v{{ review.target_issue_version }}</dd>
        <template v-if="hasTargetEvent">
          <dt>Target event</dt>
          <dd class="mono">#{{ review.target_event_id }}</dd>
        </template>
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
.review-row[data-freshness="stale"] {
  background: color-mix(in srgb, var(--blocked) 5%, transparent);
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
  align-items: center;
  gap: var(--s1) var(--s2);
  font: var(--small);
  color: var(--muted);
}
.freshness-badge {
  display: inline-flex;
  align-items: center;
  padding: 1px 7px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--subtle);
  color: var(--muted);
  font: var(--small);
  font-weight: 500;
  white-space: nowrap;
}
.freshness-badge.freshness-fresh {
  border-color: color-mix(in srgb, var(--done) 45%, var(--line));
  background: color-mix(in srgb, var(--done) 10%, var(--panel));
  color: var(--done);
}
.freshness-badge.freshness-stale {
  border-color: color-mix(in srgb, var(--blocked) 55%, var(--line));
  background: color-mix(in srgb, var(--blocked) 12%, var(--panel));
  color: var(--blocked);
}
.freshness-badge.freshness-unknown {
  border-color: var(--line);
  background: var(--subtle);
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
@media (max-width: 720px) {
  .review-row {
    position: relative;
  }
  .review-issue {
    padding-right: 40px;
  }
  .row-toggle {
    position: absolute;
    top: var(--s3);
    right: var(--s4);
  }
}
</style>
