import {
  computed,
  getCurrentInstance,
  onMounted,
  onUnmounted,
  ref,
  watch,
  type ComputedRef,
  type Ref,
} from "vue";
import {
  fetchChanges,
  readVisitCursor,
  writeVisitCursor,
} from "../api/changes";

export interface UseChangesSummaryOptions {
  projectId: () => string | undefined;
  boardRevision: () => string;
  enabled?: () => boolean;
  suspended?: () => boolean;
}

export interface UseChangesSummaryReturn {
  unreadCount: Ref<number>;
  hasMore: Ref<boolean>;
  anchoredFirstVisit: Ref<boolean>;
  badgeLabel: ComputedRef<string>;
  refresh: () => Promise<void>;
  syncFromFeed: (count: number, hasMore?: boolean) => void;
}

export function useChangesSummary(
  options: UseChangesSummaryOptions,
): UseChangesSummaryReturn {
  const unreadCount = ref(0);
  const hasMore = ref(false);
  const anchoredFirstVisit = ref(false);
  const initialized = ref(false);

  let activeController: AbortController | null = null;
  let requestSeq = 0;

  const badgeLabel = computed(() => {
    if (unreadCount.value <= 0) return "";
    if (hasMore.value) return "50+";
    return String(unreadCount.value);
  });

  function cancelActive(): void {
    requestSeq += 1;
    if (activeController) {
      activeController.abort();
      activeController = null;
    }
  }

  async function refresh(): Promise<void> {
    if (options.enabled?.() === false) {
      cancelActive();
      return;
    }
    const projectId = options.projectId()?.trim();
    if (!projectId) {
      cancelActive();
      unreadCount.value = 0;
      hasMore.value = false;
      anchoredFirstVisit.value = false;
      initialized.value = false;
      return;
    }

    cancelActive();
    const seq = requestSeq;
    const controller = new AbortController();
    activeController = controller;

    const stored = readVisitCursor(projectId);

    try {
      if (stored.value === null) {
        const page = await fetchChanges(
          { sinceEventId: 0, limit: 1 },
          controller.signal,
        );
        if (seq !== requestSeq) return;
        if (stored.storageAvailable) {
          writeVisitCursor(projectId, page.latest_event_id);
        }
        unreadCount.value = 0;
        hasMore.value = false;
        anchoredFirstVisit.value = true;
        initialized.value = true;
        return;
      }

      const page = await fetchChanges(
        { sinceEventId: stored.value, limit: 50, category: "all" },
        controller.signal,
      );
      if (seq !== requestSeq) return;

      if (page.cursor_reset) {
        if (stored.storageAvailable) {
          writeVisitCursor(projectId, page.latest_event_id);
        }
        unreadCount.value = 0;
        hasMore.value = false;
        anchoredFirstVisit.value = false;
      } else {
        // Never auto-advance stored cursor on returning visits.
        unreadCount.value = page.events.length;
        hasMore.value = page.has_more;
        if (page.events.length > 0) {
          anchoredFirstVisit.value = false;
        }
      }
      initialized.value = true;
    } catch {
      // Preserve last good unread count on transient failures or aborts.
    } finally {
      if (activeController === controller) {
        activeController = null;
      }
    }
  }

  function syncFromFeed(count: number, more = false): void {
    cancelActive();
    const safeCount = Number.isFinite(count) ? Math.max(0, Math.floor(count)) : 0;
    unreadCount.value = safeCount;
    hasMore.value = Boolean(more && safeCount > 0);
    if (safeCount > 0) {
      anchoredFirstVisit.value = false;
    }
  }

  watch(
    () => [options.projectId()?.trim() ?? "", options.enabled?.() !== false] as const,
    ([nextProject, nextEnabled], [prevProject, prevEnabled]) => {
      if (nextProject !== prevProject || nextEnabled !== prevEnabled) {
        anchoredFirstVisit.value = false;
        initialized.value = false;
        void refresh();
      }
    },
  );

  watch(
    () => options.boardRevision(),
    (next, prev) => {
      if (!next || next === prev || options.suspended?.()) return;
      if (!prev && !initialized.value) return;
      void refresh();
    },
  );

  if (getCurrentInstance()) {
    onMounted(() => {
      void refresh();
    });
    onUnmounted(() => {
      cancelActive();
    });
  } else {
    void refresh();
  }

  return {
    unreadCount,
    hasMore,
    anchoredFirstVisit,
    badgeLabel,
    refresh,
    syncFromFeed,
  };
}
