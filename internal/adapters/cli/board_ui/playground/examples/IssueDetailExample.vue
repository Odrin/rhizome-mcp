<script setup lang="ts">
import { computed, ref, watch } from "vue";
import GateProgress from "../../src/components/GateProgress.vue";
import ActivityList from "../../src/components/ActivityList.vue";
import ReservationList from "../../src/components/ReservationList.vue";
import MarkdownProse from "../../src/components/MarkdownProse.vue";
import SectionPanel from "../../src/components/SectionPanel.vue";
import {
  activityFixtures,
  gateFixtures,
  markdownFixtures,
  reservationFixtures,
} from "../fixtures/issue";

const props = defineProps<{
  section: "gate-progress" | "activity-list" | "reservation-list" | "markdown-prose";
  variant: string;
}>();

const activityFilter = ref("all");
watch(
  () => [props.section, props.variant] as const,
  () => {
    activityFilter.value = "all";
  },
);

const filteredActivityItems = computed(() => {
  const fixture = activityFixtures[props.variant] ?? activityFixtures.empty!;
  if (activityFilter.value === "all") return fixture.items;
  return fixture.items.filter((item) => item.entityType === activityFilter.value);
});
</script>

<template>
  <SectionPanel
    v-if="section === 'gate-progress'"
    title="Workflow gates"
  >
    <GateProgress :gates="gateFixtures[variant] ?? gateFixtures.none!" />
  </SectionPanel>

  <SectionPanel
    v-else-if="section === 'activity-list'"
    title="Activity"
  >
    <ActivityList
      :items="filteredActivityItems"
      :has-more="(activityFixtures[variant] ?? activityFixtures.empty!).hasMore"
      :show-filters="true"
      :active-filter="activityFilter"
      @filter-change="activityFilter = $event"
    />
  </SectionPanel>

  <SectionPanel
    v-else-if="section === 'markdown-prose'"
    title="Markdown prose"
  >
    <MarkdownProse :content="markdownFixtures[variant] ?? markdownFixtures.rich!" />
  </SectionPanel>

  <SectionPanel
    v-else
    title="Reservations"
  >
    <ReservationList
      :reservations="(reservationFixtures[variant] ?? reservationFixtures.active!).reservations"
      :has-more="(reservationFixtures[variant] ?? reservationFixtures.active!).hasMore"
    />
  </SectionPanel>
</template>
