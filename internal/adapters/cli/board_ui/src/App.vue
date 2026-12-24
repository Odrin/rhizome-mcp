<script setup lang="ts">
import BoardShell from "./components/BoardShell.vue";
import Search from "./pages/Search.vue";
import type { Bootstrap } from "./api/bootstrap";
defineProps<{ seed: Bootstrap }>();
</script>
<template>
  <BoardShell :page="seed.page">
    <Search v-if="seed.page === 'search'" :seed="seed.data" />
  </BoardShell>
</template>
