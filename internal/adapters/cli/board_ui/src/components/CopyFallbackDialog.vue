<script setup lang="ts">
import { nextTick, ref, useId, watch } from "vue";
import {
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogOverlay,
  DialogPortal,
  DialogRoot,
  DialogTitle,
} from "reka-ui";

const props = withDefaults(
  defineProps<{
    open: boolean;
    text: string;
    title?: string;
    invoker?: HTMLElement | null;
  }>(),
  {
    title: "Copy manually",
    invoker: null,
  },
);

const emit = defineEmits<{
  (event: "close"): void;
}>();

const textareaId = useId();
const textareaRef = ref<HTMLTextAreaElement | null>(null);

function focusAndSelectText(): void {
  const el = textareaRef.value;
  if (!el) return;
  el.focus();
  el.select();
}

function handleOpenAutoFocus(event: Event): void {
  event.preventDefault();
  void nextTick(() => {
    focusAndSelectText();
  });
}

function handleCloseAutoFocus(event: Event): void {
  event.preventDefault();
  if (props.invoker && props.invoker.isConnected) {
    props.invoker.focus();
  }
}

function handleOpenChange(nextOpen: boolean): void {
  if (!nextOpen) {
    emit("close");
  }
}

watch(
  () => props.open,
  async (isOpen) => {
    if (isOpen) {
      await nextTick();
      focusAndSelectText();
    }
  },
);
</script>

<template>
  <DialogRoot :open="open" @update:open="handleOpenChange">
    <DialogPortal>
      <DialogOverlay class="copy-dialog-overlay" />
      <DialogContent
        class="copy-dialog-content"
        data-copy-fallback-dialog
        @open-auto-focus="handleOpenAutoFocus"
        @close-auto-focus="handleCloseAutoFocus"
      >
        <DialogTitle class="copy-dialog-title">{{ title }}</DialogTitle>
        <DialogDescription class="copy-dialog-desc">
          Clipboard access is unavailable. Press Ctrl+C (or Cmd+C on macOS) to
          copy the exact text below.
        </DialogDescription>

        <div class="copy-dialog-field">
          <label :for="textareaId" class="copy-dialog-label"
            >Text to copy</label
          >
          <textarea
            :id="textareaId"
            ref="textareaRef"
            class="copy-dialog-textarea"
            readonly
            rows="6"
            :value="text"
            @focus="focusAndSelectText"
          />
        </div>

        <div class="copy-dialog-actions">
          <button
            type="button"
            class="copy-dialog-btn"
            @click="focusAndSelectText"
          >
            Select all
          </button>
          <DialogClose as-child>
            <button type="button" class="copy-dialog-btn primary">Close</button>
          </DialogClose>
        </div>
      </DialogContent>
    </DialogPortal>
  </DialogRoot>
</template>

<style scoped>
.copy-dialog-overlay {
  position: fixed;
  inset: 0;
  background: rgba(16, 18, 20, 0.55);
  z-index: 1000;
}
.copy-dialog-content {
  position: fixed;
  top: 50%;
  left: 50%;
  transform: translate(-50%, -50%);
  width: min(560px, calc(100vw - 24px));
  max-height: calc(100vh - 32px);
  overflow: auto;
  display: grid;
  gap: var(--s3);
  padding: var(--s5);
  background: var(--panel);
  color: var(--ink);
  border: 1px solid var(--line);
  border-radius: var(--card);
  box-shadow: 0 12px 32px rgba(0, 0, 0, 0.24);
  z-index: 1001;
  box-sizing: border-box;
}
.copy-dialog-title {
  margin: 0;
  font: var(--heading);
  color: var(--ink);
}
.copy-dialog-desc {
  margin: 0;
  font: var(--small);
  color: var(--muted);
}
.copy-dialog-field {
  display: grid;
  gap: var(--s1);
  min-width: 0;
}
.copy-dialog-label {
  font: var(--small);
  font-weight: 500;
  color: var(--ink);
}
.copy-dialog-textarea {
  width: 100%;
  min-width: 0;
  box-sizing: border-box;
  padding: var(--s2) var(--s3);
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--canvas);
  color: var(--ink);
  font: var(--code);
  resize: vertical;
  white-space: pre;
}
.copy-dialog-textarea:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: 2px;
}
.copy-dialog-actions {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: var(--s2);
}
.copy-dialog-btn {
  min-height: 34px;
  padding: 6px 14px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  color: var(--ink);
  font: var(--small);
  font-weight: 500;
  cursor: pointer;
}
.copy-dialog-btn.primary {
  background: var(--accent);
  border-color: var(--accent);
  color: var(--panel);
}
.copy-dialog-btn:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: 2px;
}
@media (prefers-reduced-motion: reduce) {
  .copy-dialog-overlay,
  .copy-dialog-content {
    animation: none !important;
    transition: none !important;
  }
}
</style>
