import {
  computed,
  getCurrentInstance,
  getCurrentScope,
  onMounted,
  onScopeDispose,
  onUnmounted,
  ref,
  watch,
  type ComputedRef,
} from "vue";
import type { LiveResourceStatus } from "./useLiveResource";

export const LEASE_WARNING_THRESHOLD_SECONDS = 120;
export const LEASE_TICK_INTERVAL_MS = 1000;

export type LeaseState =
  | "normal"
  | "warning"
  | "expired"
  | "stale"
  | "unavailable";

export interface LeaseTarget {
  readonly attempt_id: string;
  readonly lease_expires_at: string;
}

export interface LeaseEvaluation {
  readonly remainingSeconds: number | null;
  readonly state: LeaseState;
  readonly formatted: string;
}

export interface UseLeaseClockOptions {
  snapshotAt: () => string;
  attempts: () => readonly LeaseTarget[];
  connectionStatus: () => LiveResourceStatus;
  onRevalidate?: () => void | Promise<void>;
  now?: () => number;
}

export interface UseLeaseClockReturn {
  calibratedNowMs: ComputedRef<number>;
  evaluate: (expiresAt: string) => LeaseEvaluation;
}

export function formatLeaseRemaining(seconds: number | null): string {
  if (seconds === null || !Number.isFinite(seconds)) return "Unavailable";
  const total = Math.max(0, Math.floor(seconds));
  if (total >= 3600) {
    const hours = Math.floor(total / 3600);
    const minutes = Math.floor((total % 3600) / 60);
    const secs = total % 60;
    return `${hours}h ${minutes}m ${secs}s`;
  }
  if (total >= 60) {
    const minutes = Math.floor(total / 60);
    const secs = total % 60;
    return `${minutes}m ${secs}s`;
  }
  return `${total}s`;
}

export function evaluateLease(
  expiresAt: string,
  calibratedNowMs: number,
  connectionStatus?: LiveResourceStatus,
): LeaseEvaluation {
  const expiresMs = Date.parse(expiresAt);
  if (!Number.isFinite(expiresMs) || !Number.isFinite(calibratedNowMs)) {
    return {
      remainingSeconds: null,
      state: "unavailable",
      formatted: "Unavailable",
    };
  }
  const remainingSeconds = Math.max(
    0,
    Math.floor((expiresMs - calibratedNowMs) / 1000),
  );
  let state: LeaseState;
  if (connectionStatus === "stale" || connectionStatus === "unavailable") {
    state = "stale";
  } else if (remainingSeconds === 0) {
    state = "expired";
  } else if (remainingSeconds <= LEASE_WARNING_THRESHOLD_SECONDS) {
    state = "warning";
  } else {
    state = "normal";
  }
  return {
    remainingSeconds,
    state,
    formatted: formatLeaseRemaining(remainingSeconds),
  };
}

function isHidden(): boolean {
  return typeof document !== "undefined" && document.visibilityState === "hidden";
}

function isHealthyStatus(status: LiveResourceStatus): boolean {
  return status === "live" || status === "polling";
}

export function useLeaseClock(
  options: UseLeaseClockOptions,
): UseLeaseClockReturn {
  const readNow = options.now ?? (() => Date.now());
  let offsetMs = 0;
  let lastSnapshotAt: string | null = null;
  let intervalHandle: ReturnType<typeof globalThis.setInterval> | null = null;
  let disposed = false;
  let revalidating = false;
  let pendingRevalidation = false;

  const revalidatedDeadlines = new Map<string, string>();

  const calibrateIfChanged = (snapshotAt: string): void => {
    if (snapshotAt === lastSnapshotAt) return;
    lastSnapshotAt = snapshotAt;
    const parsed = Date.parse(snapshotAt);
    if (Number.isFinite(parsed)) {
      offsetMs = parsed - readNow();
    }
  };

  calibrateIfChanged(options.snapshotAt());
  const calibratedNowMs = ref<number>(readNow() + offsetMs);

  const stopTimer = (): void => {
    if (intervalHandle !== null) {
      globalThis.clearInterval(intervalHandle);
      intervalHandle = null;
    }
  };

  const triggerRevalidation = (): void => {
    if (!options.onRevalidate || disposed || isHidden()) return;
    if (!isHealthyStatus(options.connectionStatus())) return;
    if (revalidating) {
      pendingRevalidation = true;
      return;
    }
    revalidating = true;
    Promise.resolve()
      .then(() => options.onRevalidate?.())
      .finally(() => {
        revalidating = false;
        if (
          pendingRevalidation &&
          !disposed &&
          !isHidden() &&
          isHealthyStatus(options.connectionStatus())
        ) {
          pendingRevalidation = false;
          triggerRevalidation();
        } else {
          pendingRevalidation = false;
        }
      });
  };

  const checkZeroCrossings = (): void => {
    if (disposed || isHidden() || !options.onRevalidate) return;
    if (!isHealthyStatus(options.connectionStatus())) return;

    const currentMs = calibratedNowMs.value;
    const newlyExpired: LeaseTarget[] = [];
    for (const attempt of options.attempts()) {
      const expiresMs = Date.parse(attempt.lease_expires_at);
      if (!Number.isFinite(expiresMs)) continue;
      const remaining = Math.max(0, Math.floor((expiresMs - currentMs) / 1000));
      if (
        remaining === 0 &&
        revalidatedDeadlines.get(attempt.attempt_id) !== attempt.lease_expires_at
      ) {
        newlyExpired.push(attempt);
      }
    }

    if (newlyExpired.length > 0) {
      for (const attempt of newlyExpired) {
        revalidatedDeadlines.set(attempt.attempt_id, attempt.lease_expires_at);
      }
      triggerRevalidation();
    }
  };

  const tick = (): void => {
    if (disposed || isHidden()) {
      stopTimer();
      return;
    }
    calibratedNowMs.value = readNow() + offsetMs;
    checkZeroCrossings();
  };

  const syncTimer = (): void => {
    if (disposed || isHidden() || options.attempts().length === 0) {
      stopTimer();
      return;
    }
    if (intervalHandle === null) {
      intervalHandle = globalThis.setInterval(tick, LEASE_TICK_INTERVAL_MS);
    }
  };

  const syncDeadlines = (
    attempts: readonly LeaseTarget[],
    snapshotAt: string,
  ): void => {
    const current = new Map<string, string>();
    for (const attempt of attempts) {
      current.set(attempt.attempt_id, attempt.lease_expires_at);
    }
    for (const [attemptId, deadline] of revalidatedDeadlines.entries()) {
      if (current.get(attemptId) !== deadline) {
        revalidatedDeadlines.delete(attemptId);
      }
    }

    const snapshotMs = Date.parse(snapshotAt);
    if (Number.isFinite(snapshotMs)) {
      for (const attempt of attempts) {
        const expiresMs = Date.parse(attempt.lease_expires_at);
        if (!Number.isFinite(expiresMs)) continue;
        if (Math.max(0, Math.floor((expiresMs - snapshotMs) / 1000)) === 0) {
          revalidatedDeadlines.set(attempt.attempt_id, attempt.lease_expires_at);
        }
      }
    }
  };

  watch(
    () => [
      options.snapshotAt(),
      options
        .attempts()
        .map((a) => `${a.attempt_id}|${a.lease_expires_at}`)
        .join("\n"),
    ] as const,
    ([snapshotAt]) => {
      calibrateIfChanged(snapshotAt);
      calibratedNowMs.value = readNow() + offsetMs;
      syncDeadlines(options.attempts(), snapshotAt);
      syncTimer();
    },
    { immediate: true },
  );

  const onVisibilityChange = (): void => {
    if (isHidden()) {
      stopTimer();
    } else {
      calibratedNowMs.value = readNow() + offsetMs;
      syncTimer();
    }
  };

  const onPageHide = (): void => {
    stopTimer();
  };

  const onPageShow = (): void => {
    if (!isHidden()) {
      calibratedNowMs.value = readNow() + offsetMs;
      syncTimer();
    }
  };

  const attachListeners = (): void => {
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", onVisibilityChange);
    }
    if (typeof window !== "undefined") {
      window.addEventListener("pagehide", onPageHide);
      window.addEventListener("pageshow", onPageShow);
    }
  };

  const cleanup = (): void => {
    if (disposed) return;
    disposed = true;
    stopTimer();
    if (typeof document !== "undefined") {
      document.removeEventListener("visibilitychange", onVisibilityChange);
    }
    if (typeof window !== "undefined") {
      window.removeEventListener("pagehide", onPageHide);
      window.removeEventListener("pageshow", onPageShow);
    }
  };

  if (getCurrentInstance()) {
    onMounted(() => {
      attachListeners();
      syncTimer();
    });
    onUnmounted(cleanup);
  } else {
    attachListeners();
    if (getCurrentScope()) {
      onScopeDispose(cleanup);
    }
  }

  return {
    calibratedNowMs: computed(() => calibratedNowMs.value),
    evaluate: (expiresAt: string) =>
      evaluateLease(expiresAt, calibratedNowMs.value, options.connectionStatus()),
  };
}
