<script setup lang="ts">
defineProps<{ title: string; count?: number | string }>();
</script>
<template>
  <section class="board-panel">
    <h2>
      <svg
        v-if="
          title === 'Workflow gates' ||
          title === 'Recent activity' ||
          title === 'Results' ||
          title === 'Active attempt' ||
          title === 'Latest attempt' ||
          title === 'Dependencies'
        "
        class="icon section-icon"
        viewBox="0 0 24 24"
        aria-hidden="true"
      >
        <template v-if="title === 'Results'">
          <circle cx="10" cy="10" r="7" />
          <path d="m15.2 15.2 5.2 5.2" />
        </template>
        <template v-else-if="title === 'Recent activity'">
          <path d="M2 12h4l3-7 4 14 3-7h6" />
        </template>
        <template v-else-if="title === 'Dependencies'">
          <rect x="9" y="2" width="6" height="6" rx="1" />
          <rect x="2" y="16" width="6" height="6" rx="1" />
          <rect x="16" y="16" width="6" height="6" rx="1" />
          <path d="M12 8v4m-7 4v-4h14v4" />
        </template>
        <template v-else>
          <circle cx="12" cy="12" r="9" />
          <path d="M12 5v14" />
        </template>
      </svg>
      {{ title }} <small v-if="count !== undefined">{{ count }}</small
      ><slot name="header-actions" />
    </h2>
    <div class="board-panel-body"><slot /></div>
  </section>
</template>
