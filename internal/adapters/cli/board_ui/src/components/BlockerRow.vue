<script setup lang="ts">
import { computed } from "vue";
import IssueLink from "./IssueLink.vue";
import StatusLabel from "./StatusLabel.vue";

export interface IncomingBlocker {
  id: string;
  displayId: string;
}

const props = defineProps<{
  id: string;
  displayId?: string | null;
  title: string;
  effectiveStatus: string;
  blockedReason?: string | null;
  unresolvedBlockerCount: number;
  incomingBlockers?: readonly IncomingBlocker[];
}>();

const manualReason = computed(() => {
  const value = typeof props.blockedReason === "string" ? props.blockedReason.trim() : "";
  return value || null;
});
</script>

<template>
  <li class="blocker-row" :data-issue-id="id">
    <div class="blocker-header">
      <IssueLink :display-id="displayId" :id="id" />
      <StatusLabel :status="effectiveStatus" />
      <span class="blocker-title">{{ title }}</span>
    </div>
    <div class="blocker-reasons">
      <p v-if="manualReason" class="reason-manual">
        <strong>Blocked reason:</strong> {{ manualReason }}
      </p>
      <p v-if="unresolvedBlockerCount > 0" class="reason-dep">
        <strong>Unresolved dependencies:</strong>
        {{ unresolvedBlockerCount }}
        <template v-if="incomingBlockers?.length">
          (<template v-for="(src, idx) in incomingBlockers" :key="src.id">
            <template v-if="idx > 0">, </template>
            <IssueLink :display-id="src.displayId" :id="src.id" />
          </template>)
        </template>
      </p>
      <p v-if="!manualReason && unresolvedBlockerCount === 0" class="reason-none">
        Marked blocked without an explicit reason or visible dependency count.
      </p>
    </div>
  </li>
</template>

<style scoped>
.blocker-row {
  border-top: 1px solid var(--line);
  padding: var(--s3) var(--s4);
  list-style: none;
  display: grid;
  gap: var(--s2);
  overflow-wrap: anywhere;
}
.blocker-row:first-child {
  border-top: 0;
}
.blocker-header {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2) var(--s3);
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
.reason-none {
  color: var(--muted);
}
</style>
