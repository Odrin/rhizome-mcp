<script setup lang="ts">
import ConnectionStatus from "../../src/components/ConnectionStatus.vue";
defineProps<{ variant: string }>();
</script>
<template>
  <ConnectionStatus
    :state="
      variant === 'stale-unknown'
        ? 'stale'
        : (variant as 'connecting' | 'live' | 'polling' | 'stale')
    "
    :last-success="variant === 'stale' ? '2025-01-02 03:04 UTC' : undefined"
  />
</template>
