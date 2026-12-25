<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { useClipboard } from "../composables/useClipboard";
import CopyFallbackDialog from "./CopyFallbackDialog.vue";

const props = withDefaults(
  defineProps<{
    text: string;
    label?: string;
    disabled?: boolean;
    compact?: boolean;
    targetKey?: string | number;
  }>(),
  {
    label: "Copy",
    disabled: false,
    compact: false,
    targetKey: undefined,
  },
);

const emit = defineEmits<{
  (event: "copied"): void;
}>();

const triggerRef = ref<HTMLButtonElement | null>(null);

const clipboard = useClipboard({
  targetKey: () => props.targetKey,
  onCopied: () => emit("copied"),
});

watch(
  () => props.text,
  () => {
    clipboard.reset();
  },
);

const isCopied = computed(() => clipboard.state.value === "copied");
const statusAnnouncement = computed(() => {
  if (clipboard.state.value === "copied") return "Copied";
  if (clipboard.state.value === "manual") return "Manual copy required";
  return "";
});

function onActivate(): void {
  if (props.disabled || props.text.length === 0) return;
  void clipboard.copy(props.text);
}

defineExpose({ triggerRef });
</script>

<template>
  <span class="copy-control">
    <button
      ref="triggerRef"
      type="button"
      class="copy-btn"
      :class="{ compact, copied: isCopied }"
      :disabled="disabled"
      :aria-label="label"
      :data-copy-state="clipboard.state.value"
      @click="onActivate"
    >
      <span
        class="copy-face"
        :class="{ hidden: isCopied }"
        :aria-hidden="isCopied ? 'true' : undefined"
      >
        <svg class="copy-icon" viewBox="0 0 24 24" aria-hidden="true">
          <rect x="9" y="9" width="11" height="11" rx="2" />
          <path d="M5 15V5a2 2 0 0 1 2-2h10" />
        </svg>
        <span v-if="!compact" class="copy-text">
          <slot>{{ label }}</slot>
        </span>
      </span>
      <span
        class="copy-face copied-face"
        :class="{ hidden: !isCopied }"
        aria-hidden="true"
      >
        <svg class="copy-icon" viewBox="0 0 24 24" aria-hidden="true">
          <path d="m5 12 5 5L20 7" />
        </svg>
        <span v-if="!compact" class="copy-text">Copied</span>
      </span>
    </button>
    <span class="visually-hidden" role="status" aria-live="polite">{{
      statusAnnouncement
    }}</span>
    <CopyFallbackDialog
      :open="clipboard.state.value === 'manual'"
      :text="clipboard.manualText.value"
      :invoker="triggerRef"
      @close="clipboard.reset()"
    />
  </span>
</template>

<style scoped>
.copy-control {
  display: inline-flex;
  align-items: center;
}
.copy-btn {
  display: inline-grid;
  place-items: center;
  min-height: 32px;
  padding: 5px 10px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--panel);
  color: var(--ink);
  font: var(--small);
  font-weight: 500;
  cursor: pointer;
  white-space: nowrap;
}
.copy-btn.compact {
  width: 32px;
  height: 32px;
  padding: 0;
}
.copy-btn:hover:not(:disabled) {
  border-color: var(--accent);
  color: var(--accent);
}
.copy-btn.copied {
  border-color: var(--accent);
  color: var(--accent);
  background: color-mix(in srgb, var(--accent) 10%, var(--panel));
}
.copy-btn:disabled {
  opacity: 0.55;
  cursor: default;
}
.copy-btn:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: 2px;
}
.copy-face {
  grid-area: 1 / 1;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
}
.copy-face.hidden {
  visibility: hidden;
}
.copy-icon {
  width: 15px;
  height: 15px;
  fill: none;
  stroke: currentColor;
  stroke-width: 1.9;
  stroke-linecap: round;
  stroke-linejoin: round;
  flex: none;
}
.visually-hidden {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  overflow: hidden;
  clip-path: inset(50%);
  white-space: nowrap;
}
@media (prefers-reduced-motion: reduce) {
  .copy-btn {
    animation: none !important;
    transition: none !important;
  }
}
</style>
