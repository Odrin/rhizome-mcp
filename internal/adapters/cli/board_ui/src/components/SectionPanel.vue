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
          title === 'Dependencies' ||
          title === 'Properties' ||
          title === 'Blocked reason' ||
          title === 'Open review' ||
          title === 'Latest decision' ||
          title === 'Reservations' ||
          title === 'Related graph'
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
        <template v-else-if="title === 'Dependencies' || title === 'Related graph'">
          <rect x="9" y="2" width="6" height="6" rx="1" />
          <rect x="2" y="16" width="6" height="6" rx="1" />
          <rect x="16" y="16" width="6" height="6" rx="1" />
          <path d="M12 8v4m-7 4v-4h14v4" />
        </template>
        <template v-else-if="title === 'Properties'">
          <path d="M4 6h16M4 12h16M4 18h10" />
        </template>
        <template v-else-if="title === 'Blocked reason'">
          <circle cx="12" cy="12" r="9" />
          <path d="m6 18 12-12" />
        </template>
        <template v-else-if="title === 'Open review'">
          <path d="M2 12s3-7 10-7 10 7 10 7-3 7-10 7S2 12 2 12Z" />
          <circle cx="12" cy="12" r="3" />
        </template>
        <template v-else-if="title === 'Latest decision'">
          <path d="m12 2 10 10-10 10L2 12z" />
          <path d="m8 12 3 3 5-6" />
        </template>
        <template v-else-if="title === 'Reservations'">
          <path d="M3 6h7l2 2h9v10H3z" />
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
