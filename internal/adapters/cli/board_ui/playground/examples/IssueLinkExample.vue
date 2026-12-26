<script setup lang="ts">
import IssueLink from "../../src/components/IssueLink.vue";
defineProps<{ variant: string }>();
</script>
<template>
  <div>
    <IssueLink
      :display-id="
        variant === 'display' || variant === 'long' ? 'ISSUE-42' : undefined
      "
      :id="variant === 'ulid' ? '01J00000000000000000000000' : undefined"
    />
    <span v-if="variant === 'long'">
      — A very long example issue title that wraps naturally across narrow
      screens while retaining its real identifier and link</span
    >
  </div>
</template>
