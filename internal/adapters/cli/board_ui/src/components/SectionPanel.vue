<script setup lang="ts">
defineProps<{ title: string; count?: number }>();
</script>
<template>
  <section class="board-panel">
    <h2>
      {{ title }} <small v-if="count !== undefined">{{ count }}</small>
    </h2>
    <div class="board-panel-body"><slot /></div>
  </section>
</template>
