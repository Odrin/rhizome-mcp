<script setup lang="ts">
import { ref } from "vue";
import SectionPanel from "../../src/components/SectionPanel.vue";
import EmptyState from "../../src/components/EmptyState.vue";
import TruncationNotice from "../../src/components/TruncationNotice.vue";
defineProps<{ variant: string }>();
const retries = ref(0);
</script>
<template>
  <SectionPanel title="Issues" :count="variant === 'empty' ? 0 : undefined"
    ><p v-if="variant === 'loading'">Loading…</p>
    <EmptyState
      v-else-if="variant === 'empty' || variant === 'error'"
      :message="
        variant === 'empty' ? 'No issues yet.' : 'Unable to load issues.'
      "
      ><template #retry
        ><button @click="retries++">Retry</button
        ><span>Retries: {{ retries }}</span></template
      ></EmptyState
    >
    <template v-else-if="variant === 'truncated'"
      ><p>Showing 100 of more than 100 issues</p>
      <ul>
        <li v-for="number in 100" :key="number">Example issue {{ number }}</li>
      </ul></template
    >
    <p v-else>Example issue</p>
    <TruncationNotice
      :truncated="variant === 'truncated'"
      :limit="100"
      noun="issues"
  /></SectionPanel>
</template>
