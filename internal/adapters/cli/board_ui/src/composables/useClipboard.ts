import {
  getCurrentInstance,
  getCurrentScope,
  onScopeDispose,
  onUnmounted,
  readonly,
  ref,
  watch,
  type DeepReadonly,
  type Ref,
} from "vue";

export const COPIED_FEEDBACK_MS = 2000;

export type ClipboardState = "idle" | "pending" | "copied" | "manual";

export interface UseClipboardOptions {
  targetKey?: () => string | number | undefined;
  feedbackMs?: number;
  onCopied?: () => void;
}

export interface UseClipboardReturn {
  state: DeepReadonly<Ref<ClipboardState>>;
  manualText: DeepReadonly<Ref<string>>;
  copy: (text: string) => Promise<boolean>;
  reset: () => void;
}

export function useClipboard(
  options: UseClipboardOptions = {},
): UseClipboardReturn {
  const feedbackMs = options.feedbackMs ?? COPIED_FEEDBACK_MS;
  const stateRef = ref<ClipboardState>("idle");
  const manualTextRef = ref<string>("");

  let generation = 0;
  let timerHandle: ReturnType<typeof globalThis.setTimeout> | null = null;
  let disposed = false;

  const clearTimer = (): void => {
    if (timerHandle !== null) {
      globalThis.clearTimeout(timerHandle);
      timerHandle = null;
    }
  };

  const reset = (): void => {
    generation += 1;
    clearTimer();
    stateRef.value = "idle";
    manualTextRef.value = "";
  };

  const enterManual = (text: string): void => {
    clearTimer();
    manualTextRef.value = text;
    stateRef.value = "manual";
  };

  const enterCopied = (opGen: number): void => {
    if (disposed || opGen !== generation) return;
    clearTimer();
    manualTextRef.value = "";
    stateRef.value = "copied";
    options.onCopied?.();
    timerHandle = globalThis.setTimeout(() => {
      timerHandle = null;
      if (!disposed && opGen === generation && stateRef.value === "copied") {
        stateRef.value = "idle";
      }
    }, feedbackMs);
  };

  const copy = (text: string): Promise<boolean> => {
    if (disposed) return Promise.resolve(false);
    if (typeof text !== "string" || text.length === 0) {
      return Promise.resolve(false);
    }
    if (stateRef.value === "pending") {
      return Promise.resolve(false);
    }

    const opGen = ++generation;
    clearTimer();

    if (
      typeof navigator === "undefined" ||
      !navigator.clipboard ||
      typeof navigator.clipboard.writeText !== "function"
    ) {
      enterManual(text);
      return Promise.resolve(false);
    }

    let writePromise: Promise<void>;
    try {
      // Call writeText synchronously within the user gesture handler before any await.
      writePromise = navigator.clipboard.writeText(text);
    } catch {
      enterManual(text);
      return Promise.resolve(false);
    }

    stateRef.value = "pending";
    return Promise.resolve(writePromise).then(
      () => {
        if (disposed || opGen !== generation) return false;
        enterCopied(opGen);
        return true;
      },
      () => {
        if (disposed || opGen !== generation) return false;
        enterManual(text);
        return false;
      },
    );
  };

  if (options.targetKey) {
    watch(options.targetKey, () => {
      reset();
    });
  }

  const cleanup = (): void => {
    disposed = true;
    generation += 1;
    clearTimer();
  };

  if (getCurrentInstance()) {
    onUnmounted(cleanup);
  } else if (getCurrentScope()) {
    onScopeDispose(cleanup);
  }

  return {
    state: readonly(stateRef),
    manualText: readonly(manualTextRef),
    copy,
    reset,
  };
}
