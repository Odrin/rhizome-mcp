<script setup lang="ts">
import { ref } from "vue";
import StatusCounts from "../../src/components/StatusCounts.vue";
import AttemptRow from "../../src/components/AttemptRow.vue";
import BlockerRow from "../../src/components/BlockerRow.vue";
import ReviewRow from "../../src/components/ReviewRow.vue";
import Overview from "../../src/pages/Overview.vue";
import SectionPanel from "../../src/components/SectionPanel.vue";
import {
  attemptFixtures,
  blockerFixtures,
  makeOverviewListFixture,
  PLAYGROUND_PROJECT_ID,
  reviewFixtures,
  statusCountsFixtures,
} from "../fixtures/overview";
import { buildPrompt } from "../../src/prompts/buildPrompt";
import type { PromptDescriptor } from "../../src/prompts/types";

defineProps<{
  section:
    | "status-counts"
    | "attempt-row"
    | "blocker-row"
    | "review-row"
    | "overview";
  variant: string;
}>();

const expanded = ref(false);

function sampleGatePrompt(variant: string): PromptDescriptor | null {
  const fixture = attemptFixtures[variant] ?? attemptFixtures.active!;
  if (!fixture.gate?.unmet?.length) return null;
  return buildPrompt({
    kind: "analysis",
    mode: "gates",
    projectId: PLAYGROUND_PROJECT_ID,
    issueId: "01ARZ3NDEKTSV4RRFFQ69G5FAW",
    displayId: fixture.attempt.issue_display_id,
  });
}
</script>

<template>
  <StatusCounts
    v-if="section === 'status-counts'"
    :counts="(statusCountsFixtures[variant] ?? statusCountsFixtures.all!).counts"
    :valid="(statusCountsFixtures[variant] ?? statusCountsFixtures.all!).valid"
  />

  <SectionPanel v-else-if="section === 'attempt-row'" title="Active attempts">
    <ul class="example-ul">
      <AttemptRow
        :attempt="(attemptFixtures[variant] ?? attemptFixtures.active!).attempt"
        :gate="(attemptFixtures[variant] ?? attemptFixtures.active!).gate"
        :reservations="(attemptFixtures[variant] ?? attemptFixtures.active!).reservations"
        snapshot-at="2026-12-24T09:15:00Z"
        :gate-prompt-action="sampleGatePrompt(variant)"
        :expanded="expanded"
        @toggle="expanded = !expanded"
      />
    </ul>
  </SectionPanel>

  <SectionPanel v-else-if="section === 'blocker-row'" title="Blocked issues">
    <ul class="example-ul">
      <BlockerRow
        v-bind="blockerFixtures[variant] ?? blockerFixtures.manual!"
      />
    </ul>
  </SectionPanel>

  <SectionPanel v-else-if="section === 'review-row'" title="Open review requests">
    <ul class="example-ul">
      <ReviewRow
        :review="reviewFixtures[variant] ?? reviewFixtures.normal!"
        :expanded="expanded"
        @toggle="expanded = !expanded"
      />
    </ul>
  </SectionPanel>

  <Overview
    v-else
    active="overview"
    :data="makeOverviewListFixture(variant === 'list-101')"
    status="live"
    :last-success="new Date('2026-12-24T09:15:00Z')"
  />
</template>

<style scoped>
.example-ul {
  margin: calc(-1 * var(--s4)) calc(-1 * var(--s5));
  padding: 0;
}
</style>
