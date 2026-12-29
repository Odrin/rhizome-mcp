<script setup lang="ts">
import { computed } from "vue";
const props = defineProps<{
  displayId?: string | null;
  id?: string | null;
  text?: string;
}>();
const value = computed(() => props.displayId || props.id);
</script>
<template>
  <a v-if="value" :href="`/issues/${encodeURIComponent(value)}`">{{ value }}</a
  ><span v-else>{{ text || "Unknown issue" }}</span>
</template>
