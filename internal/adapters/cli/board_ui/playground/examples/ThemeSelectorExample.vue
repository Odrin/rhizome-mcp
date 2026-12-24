<script setup lang="ts">
import ThemeSelector from "../../src/components/ThemeSelector.vue";
import type { Theme } from "../../src/composables/useTheme";
defineProps<{ variant: Theme }>();
</script>
<template><ThemeSelector :initial="variant" /></template>
