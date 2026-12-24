<script setup lang="ts">
import GateProgress from "../../src/components/GateProgress.vue";
import ActivityList from "../../src/components/ActivityList.vue";
import ReservationList from "../../src/components/ReservationList.vue";
import SectionPanel from "../../src/components/SectionPanel.vue";
import {
  activityFixtures,
  gateFixtures,
  reservationFixtures,
} from "../fixtures/issue";

defineProps<{
  section: "gate-progress" | "activity-list" | "reservation-list";
  variant: string;
}>();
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
      :items="(activityFixtures[variant] ?? activityFixtures.empty!).items"
      :has-more="(activityFixtures[variant] ?? activityFixtures.empty!).hasMore"
    />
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
