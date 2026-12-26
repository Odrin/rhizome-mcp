<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from "vue";
import { catalog } from "./catalog";
import ThemeSelector from "../src/components/ThemeSelector.vue";
const exampleId = ref("");
const variant = ref("");
const payload = ref("");
const selected = computed(
  () => catalog.find((item) => item.id === exampleId.value) ?? catalog[0],
);
function readUrl() {
  const params = new URLSearchParams(location.search);
  exampleId.value =
    catalog.find((item) => item.id === params.get("example"))?.id ??
    catalog[0].id;
  variant.value = selected.value.variants.includes(params.get("variant") ?? "")
    ? params.get("variant")!
    : selected.value.variants[0];
}
function writeUrl() {
  const params = new URLSearchParams();
  params.set("example", exampleId.value);
  params.set("variant", variant.value);
  history.pushState(null, "", `?${params}`);
}
function selectExample(event: Event) {
  exampleId.value = (event.target as HTMLSelectElement).value;
  variant.value = selected.value.variants[0];
  writeUrl();
}
function selectVariant(event: Event) {
  variant.value = (event.target as HTMLSelectElement).value;
  writeUrl();
}
function intercept(event: MouseEvent) {
  const link = (event.target as Element).closest("a");
  if (link) {
    event.preventDefault();
    payload.value = `Demo link: ${link.getAttribute("href")}`;
  }
}
readUrl();
onMounted(() => window.addEventListener("popstate", readUrl));
onUnmounted(() => window.removeEventListener("popstate", readUrl));
</script>
<template>
  <div class="catalog">
    <h1>Board playground</h1>
    <div class="controls">
      <label
        >Example
        <select :value="exampleId" @change="selectExample">
          <option v-for="item in catalog" :key="item.id" :value="item.id">
            {{ item.title }}
          </option>
        </select></label
      ><label
        >Variant
        <select :value="variant" @change="selectVariant">
          <option v-for="item in selected.variants" :key="item" :value="item">
            {{ item }}
          </option>
        </select></label
      ><ThemeSelector
        v-if="exampleId !== 'shell' && exampleId !== 'theme-selector'"
      />
    </div>
    <h2>{{ selected.title }} · {{ variant }}</h2>
    <div
      data-testid="playground-preview"
      :class="{ 'shell-preview': exampleId === 'shell' }"
      @click="intercept"
    >
      <component
        :is="selected.example"
        :key="`${exampleId}:${variant}`"
        :variant="variant"
      />
    </div>
    <p v-if="payload" role="status">{{ payload }}</p>
  </div>
</template>
<style scoped>
:global(body) {
  margin: 0;
}
.catalog {
  max-width: 1280px;
  margin: auto;
  padding: 20px;
  font: var(--body);
  color: var(--ink);
}
.controls {
  display: flex;
  align-items: end;
  flex-wrap: wrap;
  gap: 16px;
}
.controls label {
  display: grid;
  gap: 4px;
}
h1 {
  font: var(--title);
}
h2 {
  font: var(--heading);
}
[data-testid="playground-preview"] {
  border: 1px solid var(--line);
  padding: 16px;
  overflow-wrap: anywhere;
}
@media (max-width: 720px) {
  .shell-preview {
    margin-inline: -20px;
    padding: 0;
    border: 0;
  }
  .controls {
    align-items: stretch;
    flex-direction: column;
  }
}
</style>
