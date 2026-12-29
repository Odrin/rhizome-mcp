<script setup lang="ts">
import { computed, ref } from "vue";
import CopyPromptButton from "../../src/components/CopyPromptButton.vue";
import type { PromptDescriptor } from "../../src/prompts/types";
import {
  ALTERNATE_DESCRIPTOR,
  BLOCKER_ANALYSIS_DESCRIPTOR,
  CONTEXT_DESCRIPTOR_A,
  CONTEXT_DESCRIPTOR_B,
  DISABLED_PROMPT_DESCRIPTOR,
  GATE_ANALYSIS_DESCRIPTOR,
  IMPLEMENTATION_DESCRIPTOR,
  LONG_PROMPT_DESCRIPTOR,
  ORCHESTRATION_DESCRIPTOR,
  RESUME_DESCRIPTOR,
  REVIEW_DESCRIPTOR,
} from "../fixtures/prompts";

const props = defineProps<{
  variant: string;
}>();

const activeTarget = ref<"a" | "b">("a");
const copiedCount = ref(0);
const lastCopiedKey = ref("");

const descriptors = computed<readonly PromptDescriptor[]>(() => {
  switch (props.variant) {
    case "implementation":
      return [IMPLEMENTATION_DESCRIPTOR, CONTEXT_DESCRIPTOR_A];
    case "review":
      return [REVIEW_DESCRIPTOR, CONTEXT_DESCRIPTOR_A];
    case "resume":
      return [RESUME_DESCRIPTOR, IMPLEMENTATION_DESCRIPTOR, CONTEXT_DESCRIPTOR_A];
    case "analysis":
      return [
        BLOCKER_ANALYSIS_DESCRIPTOR,
        GATE_ANALYSIS_DESCRIPTOR,
        CONTEXT_DESCRIPTOR_A,
      ];
    case "gate-analysis":
      return [GATE_ANALYSIS_DESCRIPTOR, CONTEXT_DESCRIPTOR_A];
    case "orchestration":
      return [ORCHESTRATION_DESCRIPTOR, CONTEXT_DESCRIPTOR_A];
    case "alternatives":
    case "narrow":
      return [CONTEXT_DESCRIPTOR_A, ALTERNATE_DESCRIPTOR];
    case "long":
      return [LONG_PROMPT_DESCRIPTOR, CONTEXT_DESCRIPTOR_A];
    case "changing":
      return [
        activeTarget.value === "a" ? CONTEXT_DESCRIPTOR_A : CONTEXT_DESCRIPTOR_B,
        ALTERNATE_DESCRIPTOR,
      ];
    case "disabled":
      return [DISABLED_PROMPT_DESCRIPTOR];
    default:
      return [CONTEXT_DESCRIPTOR_A];
  }
});

function onCopied(descriptor: PromptDescriptor): void {
  copiedCount.value += 1;
  lastCopiedKey.value = descriptor.key;
}

function switchTarget(): void {
  activeTarget.value = activeTarget.value === "a" ? "b" : "a";
}
</script>

<template>
  <div class="prompt-example" :class="{ narrow: variant === 'narrow' }">
    <div v-if="variant === 'changing'" class="prompt-harness">
      <span class="prompt-meta" data-active-target>{{ activeTarget }}</span>
      <button type="button" class="harness-btn" @click="switchTarget">
        Switch target
      </button>
    </div>

    <div class="prompt-row">
      <CopyPromptButton
        :descriptors="descriptors"
        :disabled-reason="variant === 'disabled' ? 'Project identity is unavailable in this snapshot.' : undefined"
        @copied="onCopied"
      />
      <span class="prompt-meta" data-copied-count>{{ copiedCount }}</span>
      <span class="prompt-meta" data-copied-key>{{ lastCopiedKey }}</span>
    </div>

    <p v-if="variant === 'disabled'" class="prompt-note">
      Disabled when project or issue identity is missing or invalid.
    </p>
  </div>
</template>

<style scoped>
.prompt-example {
  display: grid;
  gap: var(--s3);
}
.prompt-example.narrow {
  max-width: 280px;
}
.prompt-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s3);
  min-width: 0;
}
.prompt-harness {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2);
}
.prompt-meta,
.prompt-note {
  margin: 0;
  font: var(--small);
  color: var(--muted);
  overflow-wrap: anywhere;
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
