<script setup lang="ts">
import { computed, onUnmounted, ref, useId, watch } from "vue";
import {
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuPortal,
  DropdownMenuRoot,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "reka-ui";
import { useClipboard } from "../composables/useClipboard";
import type { PromptDescriptor } from "../prompts/types";
import CopyFallbackDialog from "./CopyFallbackDialog.vue";
import PromptPreview from "./PromptPreview.vue";

const HOVER_OPEN_DELAY_MS = 350;
const HOVER_CLOSE_DELAY_MS = 120;

const props = withDefaults(
  defineProps<{
    descriptors: readonly PromptDescriptor[];
    disabledReason?: string;
    emptyLabel?: string;
  }>(),
  {
    disabledReason: undefined,
    emptyLabel: "Prompt unavailable",
  },
);

const emit = defineEmits<{
  (event: "copied", descriptor: PromptDescriptor): void;
}>();

const reasonId = useId();
const primaryBtnRef = ref<HTMLButtonElement | null>(null);
const moreBtnRef = ref<HTMLButtonElement | null>(null);

const hoverOpen = ref(false);
const dialogOpen = ref(false);
const menuOpen = ref(false);
const previewDescriptor = ref<PromptDescriptor | null>(null);
const dialogInvoker = ref<HTMLElement | null>(null);
const fallbackInvoker = ref<HTMLElement | null>(null);

let pointerInCard = false;
let pointerDownOnPrimary = false;
let pressedKey: string | null = null;
let pressedCanceled = false;
let openTimer: ReturnType<typeof globalThis.setTimeout> | null = null;
let closeTimer: ReturnType<typeof globalThis.setTimeout> | null = null;
let activeCopyDescriptor: PromptDescriptor | null = null;

const primary = computed<PromptDescriptor | null>(
  () => props.descriptors[0] ?? null,
);
const alternatives = computed<readonly PromptDescriptor[]>(() =>
  props.descriptors.slice(1),
);
const hasAlternatives = computed(() => alternatives.value.length > 0);
const isPrimaryDisabled = computed(
  () =>
    !primary.value || !!primary.value.disabled || primary.value.text.length === 0,
);
const primaryLabel = computed(() => primary.value?.label ?? props.emptyLabel);
const effectiveDisabledReason = computed(() => {
  if (!isPrimaryDisabled.value) return undefined;
  return (
    primary.value?.disabledReason ??
    props.disabledReason ??
    "Prompt is unavailable for the current state."
  );
});
const activePreview = computed<PromptDescriptor | null>(
  () => previewDescriptor.value ?? primary.value,
);
const allKeysSignature = computed(() =>
  props.descriptors
    .map((d) => `${d.key}\u0000${d.text}\u0000${d.disabled ? 1 : 0}`)
    .join("\u0001"),
);

const clipboard = useClipboard({
  targetKey: () => primary.value?.key,
  onCopied: () => {
    if (activeCopyDescriptor) {
      emit("copied", activeCopyDescriptor);
    }
  },
});

const isCopied = computed(() => clipboard.state.value === "copied");
const statusAnnouncement = computed(() => {
  if (clipboard.state.value === "copied") return "Copied";
  if (clipboard.state.value === "manual") return "Manual copy required";
  return "";
});

function clearOpenTimer(): void {
  if (openTimer !== null) {
    globalThis.clearTimeout(openTimer);
    openTimer = null;
  }
}

function clearCloseTimer(): void {
  if (closeTimer !== null) {
    globalThis.clearTimeout(closeTimer);
    closeTimer = null;
  }
}

function clearHoverTimers(): void {
  clearOpenTimer();
  clearCloseTimer();
}

function closeHover(): void {
  clearHoverTimers();
  pointerInCard = false;
  hoverOpen.value = false;
}

function onHoverOpenUpdate(nextOpen: boolean): void {
  if (!nextOpen) {
    if (
      typeof document !== "undefined" &&
      document.activeElement === primaryBtnRef.value
    ) {
      return;
    }
    hoverOpen.value = false;
    clearHoverTimers();
    return;
  }
  hoverOpen.value = true;
}

function scheduleClose(): void {
  clearCloseTimer();
  closeTimer = globalThis.setTimeout(() => {
    closeTimer = null;
    if (!pointerInCard && document.activeElement !== primaryBtnRef.value) {
      hoverOpen.value = false;
    }
  }, HOVER_CLOSE_DELAY_MS);
}

function onPrimaryPointerEnter(event: PointerEvent): void {
  if (
    event.pointerType === "touch" ||
    isPrimaryDisabled.value ||
    dialogOpen.value ||
    menuOpen.value
  ) {
    return;
  }
  clearCloseTimer();
  if (!hoverOpen.value && openTimer === null) {
    openTimer = globalThis.setTimeout(() => {
      openTimer = null;
      if (
        !isPrimaryDisabled.value &&
        !dialogOpen.value &&
        !menuOpen.value
      ) {
        hoverOpen.value = true;
      }
    }, HOVER_OPEN_DELAY_MS);
  }
}

function onPrimaryPointerLeave(event: PointerEvent): void {
  if (event.pointerType === "touch") return;
  clearOpenTimer();
  if (hoverOpen.value && document.activeElement !== primaryBtnRef.value) {
    scheduleClose();
  }
}

function onCardPointerEnter(): void {
  pointerInCard = true;
  clearCloseTimer();
}

function onCardPointerLeave(): void {
  pointerInCard = false;
  if (document.activeElement !== primaryBtnRef.value) {
    scheduleClose();
  }
}

function onPrimaryFocus(): void {
  if (
    !pointerDownOnPrimary &&
    !isPrimaryDisabled.value &&
    !dialogOpen.value &&
    !menuOpen.value
  ) {
    clearHoverTimers();
    hoverOpen.value = true;
  }
}

function onPrimaryBlur(): void {
  pointerDownOnPrimary = false;
  pressedKey = null;
  clearOpenTimer();
  if (!pointerInCard) {
    clearCloseTimer();
    hoverOpen.value = false;
  }
}

function onPrimaryPointerDown(): void {
  pointerDownOnPrimary = true;
  pressedKey = primary.value?.key ?? null;
  pressedCanceled = false;
}

function onPrimaryPointerCancel(): void {
  pointerDownOnPrimary = false;
  pressedKey = null;
  pressedCanceled = false;
}

function onPrimaryKeyDown(event: KeyboardEvent): void {
  if (event.key === "Escape") {
    closeHover();
    return;
  }
  if (event.key === "Enter" || event.key === " ") {
    pressedKey = primary.value?.key ?? null;
    pressedCanceled = false;
  }
}

function copyDescriptor(
  descriptor: PromptDescriptor,
  invoker: HTMLElement | null,
): void {
  if (descriptor.disabled || descriptor.text.length === 0) return;
  activeCopyDescriptor = descriptor;
  fallbackInvoker.value = invoker;
  void clipboard.copy(descriptor.text).then((ok) => {
    if (!ok && clipboard.state.value === "manual" && dialogOpen.value) {
      dialogOpen.value = false;
    }
  });
}

function onPrimaryClick(): void {
  pointerDownOnPrimary = false;
  closeHover();
  if (pressedCanceled) {
    pressedCanceled = false;
    pressedKey = null;
    return;
  }
  if (pressedKey !== null && pressedKey !== primary.value?.key) {
    pressedKey = null;
    return;
  }
  pressedKey = null;
  if (isPrimaryDisabled.value || !primary.value) return;
  copyDescriptor(primary.value, primaryBtnRef.value);
}

function onSelectAlternative(descriptor: PromptDescriptor): void {
  menuOpen.value = false;
  closeHover();
  if (descriptor.disabled || descriptor.text.length === 0) return;
  copyDescriptor(descriptor, moreBtnRef.value ?? primaryBtnRef.value);
}

function openPreviewDialog(descriptor: PromptDescriptor | null): void {
  if (!descriptor || descriptor.disabled || descriptor.text.length === 0) return;
  menuOpen.value = false;
  closeHover();
  previewDescriptor.value = descriptor;
  dialogInvoker.value = moreBtnRef.value ?? primaryBtnRef.value;
  dialogOpen.value = true;
}

function onDialogCopy(): void {
  const target = activePreview.value;
  if (!target || target.disabled || target.text.length === 0) return;
  copyDescriptor(target, dialogInvoker.value ?? primaryBtnRef.value);
}

function onMenuOpenChange(nextOpen: boolean): void {
  menuOpen.value = nextOpen;
  if (nextOpen) {
    closeHover();
  }
}

function onDocumentKeyDown(event: KeyboardEvent): void {
  if (event.key === "Escape" && hoverOpen.value) {
    closeHover();
  }
}

watch(hoverOpen, (isOpen) => {
  if (typeof document === "undefined") return;
  if (isOpen) {
    document.addEventListener("keydown", onDocumentKeyDown);
  } else {
    document.removeEventListener("keydown", onDocumentKeyDown);
  }
});

watch(allKeysSignature, () => {
  if (pressedKey !== null && pressedKey !== primary.value?.key) {
    pressedCanceled = true;
    pressedKey = null;
  }
  closeHover();
  dialogOpen.value = false;
  menuOpen.value = false;
  previewDescriptor.value = null;
  activeCopyDescriptor = null;
  clipboard.reset();
});

onUnmounted(() => {
  clearHoverTimers();
  if (typeof document !== "undefined") {
    document.removeEventListener("keydown", onDocumentKeyDown);
  }
});
</script>

<template>
  <span class="prompt-control" data-prompt-control>
    <span class="prompt-group">
      <PromptPreview
        :title="activePreview?.label ?? primaryLabel"
        :text="activePreview?.text ?? ''"
        :hover-open="hoverOpen"
        :dialog-open="dialogOpen"
        :disabled="activePreview ? (!!activePreview.disabled || activePreview.text.length === 0) : true"
        :invoker="dialogInvoker"
        :copied="isCopied"
        @update:hover-open="onHoverOpenUpdate"
        @dismiss-hover="closeHover"
        @update:dialog-open="(v) => { dialogOpen = v; if (!v) previewDescriptor = null; }"
        @content-pointer-enter="onCardPointerEnter"
        @content-pointer-leave="onCardPointerLeave"
        @copy="onDialogCopy"
      >
        <button
          ref="primaryBtnRef"
          type="button"
          class="prompt-primary-btn"
          :class="{ copied: isCopied, joined: hasAlternatives }"
          :disabled="isPrimaryDisabled"
          :aria-label="primaryLabel"
          :title="effectiveDisabledReason"
          :aria-describedby="effectiveDisabledReason ? reasonId : undefined"
          :data-copy-state="clipboard.state.value"
          @pointerenter="onPrimaryPointerEnter"
          @pointerleave="onPrimaryPointerLeave"
          @focus="onPrimaryFocus"
          @blur="onPrimaryBlur"
          @pointerdown="onPrimaryPointerDown"
          @pointercancel="onPrimaryPointerCancel"
          @keydown="onPrimaryKeyDown"
          @click="onPrimaryClick"
        >
          <span
            class="prompt-face"
            :class="{ hidden: isCopied }"
            :aria-hidden="isCopied ? 'true' : undefined"
          >
            <svg class="prompt-icon" viewBox="0 0 24 24" aria-hidden="true">
              <rect x="9" y="9" width="11" height="11" rx="2" />
              <path d="M5 15V5a2 2 0 0 1 2-2h10" />
            </svg>
            <span class="prompt-label">{{ primaryLabel }}</span>
          </span>
          <span
            class="prompt-face copied-face"
            :class="{ hidden: !isCopied }"
            aria-hidden="true"
          >
            <svg class="prompt-icon" viewBox="0 0 24 24" aria-hidden="true">
              <path d="m5 12 5 5L20 7" />
            </svg>
            <span class="prompt-label">Copied</span>
          </span>
        </button>
      </PromptPreview>

      <DropdownMenuRoot
        v-if="hasAlternatives"
        :open="menuOpen"
        @update:open="onMenuOpenChange"
      >
        <DropdownMenuTrigger as-child>
          <button
            ref="moreBtnRef"
            type="button"
            class="prompt-more-btn"
            aria-label="More actions"
            data-prompt-more-btn
          >
            <svg class="prompt-chevron" viewBox="0 0 24 24" aria-hidden="true">
              <path d="m6 9 6 6 6-6" />
            </svg>
          </button>
        </DropdownMenuTrigger>
        <DropdownMenuPortal>
          <DropdownMenuContent
            class="prompt-menu-content"
            align="end"
            :side-offset="4"
            :collision-padding="12"
            data-prompt-menu
          >
            <DropdownMenuItem
              v-for="alt in alternatives"
              :key="alt.key"
              class="prompt-menu-item"
              :disabled="!!alt.disabled || alt.text.length === 0"
              @select="onSelectAlternative(alt)"
            >
              {{ alt.label }}
            </DropdownMenuItem>
            <DropdownMenuSeparator class="prompt-menu-sep" />
            <DropdownMenuItem
              class="prompt-menu-item"
              :disabled="isPrimaryDisabled"
              @select="openPreviewDialog(primary)"
            >
              Preview prompt
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenuPortal>
      </DropdownMenuRoot>
    </span>

    <span
      v-if="effectiveDisabledReason"
      :id="reasonId"
      class="visually-hidden"
    >
      {{ effectiveDisabledReason }}
    </span>
    <span class="visually-hidden" role="status" aria-live="polite">{{
      statusAnnouncement
    }}</span>

    <CopyFallbackDialog
      :open="clipboard.state.value === 'manual'"
      :text="clipboard.manualText.value"
      :invoker="fallbackInvoker"
      @close="clipboard.reset()"
    />
  </span>
</template>

<style scoped>
.prompt-control {
  display: inline-flex;
  align-items: center;
  max-width: 100%;
}
.prompt-group {
  display: inline-flex;
  align-items: stretch;
  max-width: 100%;
}
.prompt-primary-btn {
  display: inline-grid;
  place-items: center;
  min-height: 32px;
  max-width: 100%;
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
.prompt-primary-btn.joined {
  border-top-right-radius: 0;
  border-bottom-right-radius: 0;
}
.prompt-primary-btn:hover:not(:disabled),
.prompt-more-btn:hover:not(:disabled) {
  border-color: var(--accent);
  color: var(--accent);
}
.prompt-primary-btn.copied {
  border-color: var(--accent);
  color: var(--accent);
  background: color-mix(in srgb, var(--accent) 10%, var(--panel));
}
.prompt-primary-btn:disabled,
.prompt-more-btn:disabled {
  opacity: 0.55;
  cursor: default;
}
.prompt-primary-btn:focus-visible,
.prompt-more-btn:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: 2px;
  position: relative;
  z-index: 1;
}
.prompt-more-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 30px;
  min-height: 32px;
  padding: 0;
  margin-left: -1px;
  border: 1px solid var(--line);
  border-top-right-radius: var(--control);
  border-bottom-right-radius: var(--control);
  background: var(--panel);
  color: var(--ink);
  cursor: pointer;
  flex: none;
}
.prompt-face {
  grid-area: 1 / 1;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  min-width: 0;
}
.prompt-face.hidden {
  visibility: hidden;
}
.prompt-label {
  overflow: hidden;
  text-overflow: ellipsis;
}
.prompt-icon {
  width: 15px;
  height: 15px;
  fill: none;
  stroke: currentColor;
  stroke-width: 1.9;
  stroke-linecap: round;
  stroke-linejoin: round;
  flex: none;
}
.prompt-chevron {
  width: 14px;
  height: 14px;
  fill: none;
  stroke: currentColor;
  stroke-width: 2;
  stroke-linecap: round;
  stroke-linejoin: round;
}
.prompt-menu-content {
  min-width: 180px;
  max-width: calc(100vw - 24px);
  padding: 4px;
  background: var(--panel);
  color: var(--ink);
  border: 1px solid var(--line);
  border-radius: var(--card);
  box-shadow: 0 10px 28px rgba(0, 0, 0, 0.2);
  z-index: 980;
  display: grid;
  gap: 2px;
  box-sizing: border-box;
}
.prompt-menu-item {
  display: flex;
  align-items: center;
  min-height: 32px;
  padding: 6px 10px;
  border-radius: var(--control);
  font: var(--small);
  color: var(--ink);
  cursor: pointer;
  user-select: none;
  outline: none;
}
.prompt-menu-item[data-highlighted] {
  background: var(--subtle);
  color: var(--accent);
}
.prompt-menu-item[data-disabled] {
  opacity: 0.5;
  cursor: default;
}
.prompt-menu-sep {
  height: 1px;
  margin: 4px 2px;
  background: var(--line);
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
  .prompt-primary-btn,
  .prompt-more-btn,
  .prompt-menu-content,
  .prompt-menu-item {
    animation: none !important;
    transition: none !important;
  }
}
</style>
