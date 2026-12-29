<script setup lang="ts">
import { computed } from "vue";
import SearchHit from "../../src/components/SearchHit.vue";
import { searchHitFixtures } from "../fixtures/search";

const props = defineProps<{ variant: string }>();
const hit = computed(
  () => searchHitFixtures[props.variant] ?? searchHitFixtures.display!,
);
</script>

<template>
  <ul class="example-list">
    <SearchHit :hit="hit" />
  </ul>
</template>

<style scoped>
.example-list {
  margin: 0;
  padding: 0;
  background: var(--panel);
  border: 1px solid var(--line);
  border-radius: var(--card);
}
</style>
