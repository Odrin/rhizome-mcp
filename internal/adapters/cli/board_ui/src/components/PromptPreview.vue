<script setup lang="ts">
import {
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogOverlay,
  DialogPortal,
  DialogRoot,
  DialogTitle,
  HoverCardContent,
  HoverCardPortal,
  HoverCardRoot,
  HoverCardTrigger,
} from "reka-ui";

const props = withDefaults(
  defineProps<{
    title: string;
    text: string;
    hoverOpen: boolean;
    dialogOpen: boolean;
    disabled?: boolean;
    invoker?: HTMLElement | null;
    copyLabel?: string;
    copied?: boolean;
  }>(),
  {
    disabled: false,
    invoker: null,
    copyLabel: "Copy prompt",
    copied: false,
  },
);

const emit = defineEmits<{
  (event: "update:hoverOpen", open: boolean): void;
  (event: "update:dialogOpen", open: boolean): void;
  (event: "contentPointerEnter"): void;
  (event: "contentPointerLeave"): void;
  (event: "copy"): void;
}>();

function handleHoverUpdate(nextOpen: boolean): void {
  if (!nextOpen) {
    emit("update:hoverOpen", false);
  }
}

function handleDialogCloseAutoFocus(event: Event): void {
  event.preventDefault();
  if (props.invoker && props.invoker.isConnected) {
    props.invoker.focus();
  }
}
</script>

<template>
  <HoverCardRoot
    :open="hoverOpen && !disabled && text.length > 0 && !dialogOpen"
    :open-delay="0"
    :close-delay="0"
    @update:open="handleHoverUpdate"
  >
    <HoverCardTrigger as-child>
      <slot />
    </HoverCardTrigger>
    <HoverCardPortal>
      <HoverCardContent
        class="prompt-hover-card"
        side="bottom"
        align="start"
        :side-offset="6"
        :collision-padding="12"
        data-prompt-hover-card
        @pointerenter="emit('contentPointerEnter')"
        @pointerleave="emit('contentPointerLeave')"
        @escape-key-down="emit('update:hoverOpen', false)"
        @pointer-down-outside="emit('update:hoverOpen', false)"
        @interact-outside="emit('update:hoverOpen', false)"
      >
        <div class="prompt-hover-title">{{ title }}</div>
        <pre class="prompt-preview-pre" data-prompt-hover-text>{{ text }}</pre>
      </HoverCardContent>
    </HoverCardPortal>
  </HoverCardRoot>

  <DialogRoot
    :open="dialogOpen && !disabled && text.length > 0"
    @update:open="(v) => emit('update:dialogOpen', v)"
  >
    <DialogPortal>
      <DialogOverlay class="prompt-dialog-overlay" />
      <DialogContent
        class="prompt-dialog-content"
        data-prompt-preview-dialog
        @close-auto-focus="handleDialogCloseAutoFocus"
      >
        <DialogTitle class="prompt-dialog-title">{{ title }}</DialogTitle>
        <DialogDescription class="prompt-dialog-desc">
          Exact text that will be copied to your clipboard.
        </DialogDescription>
        <div class="prompt-dialog-scroll">
          <pre class="prompt-preview-pre" data-prompt-preview-text>{{ text }}</pre>
        </div>
        <div class="prompt-dialog-actions">
          <button
            type="button"
            class="prompt-dialog-btn primary"
            :class="{ copied }"
            @click="emit('copy')"
          >
            {{ copied ? "Copied" : copyLabel }}
          </button>
          <DialogClose as-child>
            <button type="button" class="prompt-dialog-btn">Close</button>
          </DialogClose>
        </div>
      </DialogContent>
    </DialogPortal>
  </DialogRoot>
</template>

<style scoped>
.prompt-hover-card {
  max-width: min(520px, calc(100vw - 24px));
  max-height: min(360px, calc(100vh - 32px));
  overflow: auto;
  z-index: 950;
  background: var(--panel);
  color: var(--ink);
  border: 1px solid var(--line);
  border-radius: var(--card);
  box-shadow: 0 10px 28px rgba(0, 0, 0, 0.2);
  padding: var(--s3);
  box-sizing: border-box;
  display: grid;
  gap: var(--s2);
}
.prompt-hover-title {
  font: var(--small);
  font-weight: 600;
  color: var(--muted);
}
.prompt-dialog-overlay {
  position: fixed;
  inset: 0;
  background: rgba(16, 18, 20, 0.55);
  z-index: 1000;
}
.prompt-dialog-content {
  position: fixed;
  top: 50%;
  left: 50%;
  transform: translate(-50%, -50%);
  width: min(620px, calc(100vw - 24px));
  max-height: calc(100vh - 32px);
  display: grid;
  grid-template-rows: auto auto minmax(0, 1fr) auto;
  gap: var(--s3);
  padding: var(--s4);
  background: var(--panel);
  color: var(--ink);
  border: 1px solid var(--line);
  border-radius: var(--card);
  box-shadow: 0 12px 32px rgba(0, 0, 0, 0.24);
  z-index: 1001;
  box-sizing: border-box;
}
.prompt-dialog-title {
  margin: 0;
  font: var(--heading);
  color: var(--ink);
}
.prompt-dialog-desc {
  margin: 0;
  font: var(--small);
  color: var(--muted);
}
.prompt-dialog-scroll {
  min-height: 0;
  overflow: auto;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--canvas);
  padding: var(--s3);
}
.prompt-preview-pre {
  margin: 0;
  font: var(--code);
  color: var(--ink);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  word-break: break-word;
}
.prompt-dialog-actions {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: var(--s2);
}
.prompt-dialog-btn {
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
.prompt-dialog-btn.primary {
  background: var(--accent);
  border-color: var(--accent);
  color: var(--panel);
}
.prompt-dialog-btn:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: 2px;
}
@media (prefers-reduced-motion: reduce) {
  .prompt-hover-card,
  .prompt-dialog-overlay,
  .prompt-dialog-content,
  .prompt-dialog-btn {
    animation: none !important;
    transition: none !important;
  }
}
</style>
