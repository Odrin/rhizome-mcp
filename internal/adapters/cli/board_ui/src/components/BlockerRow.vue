<script setup lang="ts">
import { computed } from "vue";
import type { PromptDescriptor } from "../prompts/types";
import CopyPromptButton from "./CopyPromptButton.vue";
import IssueLink from "./IssueLink.vue";
import StatusLabel from "./StatusLabel.vue";

export interface IncomingBlocker {
  id: string;
  displayId: string;
  title?: string;
}

const props = withDefaults(
  defineProps<{
    id: string;
    displayId?: string | null;
    title: string;
    effectiveStatus: string;
    blockedReason?: string | null;
    unresolvedBlockerCount: number;
    incomingBlockers?: readonly IncomingBlocker[];
    graphTruncated?: boolean;
    promptAction?: PromptDescriptor | null;
    promptUnavailableReason?: string | null;
  }>(),
  {
    displayId: null,
    blockedReason: null,
    incomingBlockers: undefined,
    graphTruncated: false,
    promptAction: null,
    promptUnavailableReason: null,
  },
);

const manualReason = computed(() => {
  const value =
    typeof props.blockedReason === "string" ? props.blockedReason.trim() : "";
  return value || null;
});

const unresolvedCount = computed(() =>
  Number.isFinite(props.unresolvedBlockerCount) &&
  props.unresolvedBlockerCount > 0
    ? Math.floor(props.unresolvedBlockerCount)
    : 0,
);

const visibleBlockers = computed(() => {
  const seen = new Set<string>();
  const list: IncomingBlocker[] = [];
  for (const src of props.incomingBlockers ?? []) {
    if (!src.id || seen.has(src.id)) continue;
    seen.add(src.id);
    list.push(src);
  }
  return list;
});

const missingBlockerCount = computed(() =>
  Math.max(0, unresolvedCount.value - visibleBlockers.value.length),
);

function dependencyNoun(count: number): string {
  return count === 1 ? "unresolved dependency" : "unresolved dependencies";
}

const partialHint = computed(() => {
  if (missingBlockerCount.value === 0) return null;
  const noun = dependencyNoun(missingBlockerCount.value);
  const verb = missingBlockerCount.value === 1 ? "is" : "are";
  if (visibleBlockers.value.length > 0) {
    return props.graphTruncated
      ? `Partial graph snapshot: ${missingBlockerCount.value} additional ${noun} ${verb} outside the retained planning graph.`
      : `Partial graph data: ${missingBlockerCount.value} additional ${noun} ${verb} not in this snapshot.`;
  }
  return props.graphTruncated
    ? `Partial graph snapshot: ${missingBlockerCount.value} ${noun} ${verb} outside the retained planning graph.`
    : `Partial graph data: ${missingBlockerCount.value} ${noun} ${verb} not in this snapshot.`;
});
</script>

<template>
  <li
    class="blocker-row"
    :data-issue-id="id"
    :data-effective-status="effectiveStatus"
  >
    <div class="blocker-header">
      <IssueLink :display-id="displayId" :id="id" />
      <span class="blocker-title">{{ title }}</span>
      <StatusLabel :status="effectiveStatus" class="blocker-status" />
    </div>
    <div class="blocker-reasons">
      <p v-if="manualReason" class="reason-manual">
        {{ manualReason }}
      </p>
      <p v-if="unresolvedCount > 0" class="reason-dep">
        Blocked by&#32;
        <template v-if="visibleBlockers.length">
          <template v-for="(src, idx) in visibleBlockers" :key="src.id">
            <template v-if="idx > 0">, </template>
            <IssueLink :display-id="src.displayId" :id="src.id" /><template
              v-if="src.title"
            >
              · {{ src.title }}</template
            >
          </template>
          <template v-if="missingBlockerCount > 0"
            >, plus {{ missingBlockerCount }} more
            {{ dependencyNoun(missingBlockerCount) }}</template
          >
        </template>
        <template v-else
          >{{ unresolvedCount }}
          {{ dependencyNoun(unresolvedCount) }}</template
        >
      </p>
      <p v-if="partialHint" class="reason-partial">
        {{ partialHint }}
      </p>
      <p v-if="!manualReason && unresolvedCount === 0" class="reason-none">
        Marked blocked without an explicit reason or visible dependency count.
      </p>
    </div>
    <div class="blocker-tags">
      <span v-if="manualReason" class="tag blocked">Manual</span
      ><span v-if="unresolvedCount > 0" class="tag ready">Dependency</span
      ><CopyPromptButton v-if="promptAction" :descriptors="[promptAction]" /><span
        v-else-if="promptUnavailableReason"
        class="blocker-prompt-note"
        data-blocker-prompt-reason
        >{{ promptUnavailableReason }}</span
      ><slot name="actions" />
    </div>
  </li>
</template>

<style scoped>
.blocker-row {
  border-top: 1px solid var(--line);
  padding: var(--s3) var(--s4);
  list-style: none;
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  gap: var(--s1) var(--s3);
  overflow-wrap: anywhere;
}
.blocker-row:first-child {
  border-top: 0;
}
.blocker-header {
  grid-column: 1 / -1;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2) var(--s3);
}
.blocker-status {
  font: var(--small);
}
.blocker-tags {
  align-self: center;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2);
  justify-content: flex-end;
}
.blocker-prompt-note {
  font: var(--small);
  color: var(--muted);
}
.tag {
  font: var(--small);
  font-weight: 550;
  padding: 2px var(--s2);
  border-radius: var(--control);
  background: color-mix(in srgb, currentColor 9%, transparent);
}
.tag.blocked {
  color: var(--blocked);
}
.tag.ready {
  color: var(--ready);
}
.blocker-title {
  color: var(--ink);
  font-weight: 500;
}
.blocker-reasons {
  display: grid;
  gap: var(--s1);
  font: var(--small);
}
.blocker-reasons p {
  margin: 0;
}
.reason-manual {
  color: var(--blocked);
}
.reason-dep {
  color: var(--ink);
}
.reason-partial {
  color: var(--muted);
}
.reason-none {
  color: var(--muted);
}
@media (max-width: 600px) {
  .blocker-row {
    grid-template-columns: minmax(0, 1fr);
  }
  .blocker-tags {
    justify-content: flex-start;
  }
}
</style>
