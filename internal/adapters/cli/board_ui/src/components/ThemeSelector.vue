<script setup lang="ts">
import { RadioGroupRoot, RadioGroupItem } from "reka-ui";
import { useTheme, type Theme } from "../composables/useTheme";
const props = defineProps<{ initial?: Theme }>();
const { theme } = useTheme(props.initial);
const options: Theme[] = ["system", "light", "dark"];
</script>
<template>
  <RadioGroupRoot v-model="theme" aria-label="Theme" class="themes"
    ><RadioGroupItem
      v-for="option in options"
      :key="option"
      :value="option"
      :aria-label="option[0].toUpperCase() + option.slice(1)"
      :title="option"
      ><svg class="icon" viewBox="0 0 24 24" aria-hidden="true">
        <template v-if="option === 'system'">
          <rect x="2.5" y="4" width="19" height="13" rx="2" />
          <path d="M8 21h8m-4-4v4" />
        </template>
        <template v-else-if="option === 'light'">
          <circle cx="12" cy="12" r="4" />
          <path
            d="M12 1v2m0 18v2M1 12h2m18 0h2M4 4l1.6 1.6M20 4l-1.6 1.6M4 20l1.6-1.6m12.8 0L20 20"
          />
        </template>
        <path
          v-else
          d="M21 13A9 9 0 1 1 11 3a7 7 0 0 0 10 10Z"
        /></svg></RadioGroupItem
  ></RadioGroupRoot>
</template>
