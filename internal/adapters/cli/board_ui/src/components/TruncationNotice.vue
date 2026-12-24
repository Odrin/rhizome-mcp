<script setup lang="ts">
defineProps<{ truncated: boolean; limit: number; noun: string }>();
</script>
<template>
  <p v-if="truncated" class="truncation">
    Showing the first {{ limit }} {{ noun }}.
  </p>
</template>
