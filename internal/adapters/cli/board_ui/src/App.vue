<script setup lang="ts">
import BoardShell from "./components/BoardShell.vue";
import type { Bootstrap } from "./api/bootstrap";
defineProps<{ seed: Bootstrap }>();
</script>
<template><BoardShell :page="seed.page" /></template>
