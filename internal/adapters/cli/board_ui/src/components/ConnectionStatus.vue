<script setup lang="ts">
defineProps<{
  state: "connecting" | "live" | "polling" | "stale";
  lastSuccess?: string;
}>();
</script>
<template>
  <span class="connection" :class="state" role="status">{{
    state === "stale"
      ? `Stale · last success ${lastSuccess || "unknown"}`
      : state[0].toUpperCase() + state.slice(1)
  }}</span>
</template>
