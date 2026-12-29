<script setup lang="ts">
import { computed } from "vue";
const props = defineProps<{ status: string }>();
const known = [
  "open",
  "ready",
  "in_progress",
  "blocked",
  "review",
  "done",
  "cancelled",
];
const name = computed(() =>
  known.includes(props.status) ? props.status : "unknown",
);
</script>
<template>
  <span class="status-label" :class="name === 'in_progress' ? 'running' : name"
    ><svg class="icon" viewBox="0 0 24 24" aria-hidden="true">
      <template v-if="name === 'review'">
        <path d="M2 12s3-7 10-7 10 7 10 7-3 7-10 7S2 12 2 12Z" />
        <circle cx="12" cy="12" r="3" />
      </template>
      <template v-else>
        <circle
          cx="12"
          cy="12"
          r="9"
          :stroke-dasharray="name === 'open' ? '2 4.28' : undefined"
        />
        <circle
          v-if="name === 'ready'"
          cx="12"
          cy="12"
          r="3"
          fill="currentColor"
          stroke="none"
        />
        <path
          v-if="name === 'in_progress'"
          fill="currentColor"
          stroke="none"
          d="M12 5.5a6.5 6.5 0 0 1 0 13Z"
        />
        <path v-if="name === 'blocked'" d="m6 18 12-12" />
        <path v-if="name === 'done'" d="m8 12 3 3 5-6" />
        <path v-if="name === 'cancelled'" d="m9 9 6 6m-6 0 6-6" />
        <path v-if="name === 'unknown'" d="M12 7v6m0 4h.01" />
      </template></svg
    >{{
      name === "unknown"
        ? status || "Unknown"
        : name === "in_progress"
          ? "In progress"
          : name === "review"
            ? "In review"
            : name[0].toUpperCase() + name.slice(1)
    }}</span
  >
</template>
