<script setup lang="ts">
import StatusLabel from "../../src/components/StatusLabel.vue";
defineProps<{ variant: string }>();
</script>
<template>
  <div class="status-list">
    <StatusLabel
      v-for="status in variant === 'all'
        ? [
            'open',
            'ready',
            'in_progress',
            'blocked',
            'review',
            'done',
            'cancelled',
          ]
        : ['future']"
      :key="status"
      :status="status"
    />
  </div>
</template>
<style scoped>
.status-list {
  display: flex;
  flex-wrap: wrap;
  gap: 16px;
}
</style>
