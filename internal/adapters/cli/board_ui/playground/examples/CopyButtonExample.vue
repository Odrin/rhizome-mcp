<script setup lang="ts">
import { computed, ref } from "vue";
import CopyButton from "../../src/components/CopyButton.vue";

const props = defineProps<{
  variant: string;
}>();

const targetKey = ref("target-1");
const textOverride = ref<string | null>(null);
const mounted = ref(true);
const copiedCount = ref(0);

const MULTILINE_SAMPLE = [
  "First line — café 日本語",
  "  indented `code` block  ",
  "<script>alert('literal')<" + "/script>",
  "trailing spaces   ",
].join("\n");

const baseText = computed(() => {
  switch (props.variant) {
    case "empty":
      return "";
    case "multiline":
      return MULTILINE_SAMPLE;
    case "manual":
      return "Manual fallback sample text\nLine 2 — exact copy";
    default:
      return `Sample value (${targetKey.value})`;
  }
});

const effectiveText = computed(() => textOverride.value ?? baseText.value);

const label = computed(() => {
  if (props.variant === "compact") return "Copy sample";
  return "Copy";
});

function switchTarget(): void {
  targetKey.value = targetKey.value === "target-1" ? "target-2" : "target-1";
}

function updateText(): void {
  textOverride.value = `Updated value ${Date.now()}`;
}
</script>

<template>
  <div class="copy-example">
    <div v-if="mounted" class="copy-row">
      <CopyButton
        :text="effectiveText"
        :label="label"
        :disabled="variant === 'disabled'"
        :compact="variant === 'compact'"
        :target-key="targetKey"
        @copied="copiedCount += 1"
      />
      <span class="copy-meta" data-copied-count>{{ copiedCount }}</span>
    </div>
    <p v-else class="copy-meta">Unmounted</p>

    <p v-if="variant === 'manual'" class="copy-note">
      When clipboard access is unavailable or rejected, activating Copy opens
      the manual selection dialog.
    </p>

    <div
      v-if="variant === 'normal' || variant === 'multiline'"
      class="copy-harness"
    >
      <button type="button" class="harness-btn" @click="switchTarget">
        Switch target
      </button>
      <button type="button" class="harness-btn" @click="updateText">
        Change text
      </button>
      <button type="button" class="harness-btn" @click="mounted = !mounted">
        {{ mounted ? "Unmount button" : "Mount button" }}
      </button>
    </div>
  </div>
</template>

<style scoped>
.copy-example {
  display: grid;
  gap: var(--s3);
}
.copy-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s3);
}
.copy-meta,
.copy-note {
  margin: 0;
  font: var(--small);
  color: var(--muted);
}
.copy-harness {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s2);
}
.harness-btn {
  min-height: 30px;
  padding: 4px 10px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  color: var(--ink);
  font: var(--small);
  cursor: pointer;
}
</style>
