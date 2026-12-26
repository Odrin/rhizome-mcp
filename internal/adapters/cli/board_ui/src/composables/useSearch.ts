import { computed, nextTick, onMounted, onUnmounted, ref } from "vue";
import type { SearchDTO } from "../api/decoders";
import type { SearchHitItem } from "../components/SearchHit.vue";

export const SEARCH_UI_ENTITY_TYPES = [
  "issue",
  "comment",
  "decision",
  "review",
  "attempt_note",
] as const;

export type SearchViewState =
  | "initial"
  | "loading"
  | "loading_more"
  | "success"
  | "invalid"
  | "error";

interface SearchHistoryMeta {
  pagesLoaded: number;
  scrollY: number;
}

interface SearchHistoryState {
  rhizomeSearch?: SearchHistoryMeta;
  [key: string]: unknown;
}

function asHit(raw: SearchDTO["results"][number]): SearchHitItem {
  return {
    entity_type: raw.entity_type,
    entity_id: raw.entity_id,
    title: raw.title,
    snippet: raw.snippet,
    score: raw.score,
    issue_id: typeof raw.issue_id === "string" ? raw.issue_id : null,
    issue_display_id:
      typeof raw.issue_display_id === "string" ? raw.issue_display_id : null,
  };
}

function hitKey(item: { entity_type: string; entity_id: string }): string {
  return `${item.entity_type}::${item.entity_id}`;
}

function mergeHits(existing: SearchHitItem[], incoming: SearchHitItem[]): SearchHitItem[] {
  const merged = existing.slice();
  const seen = new Set(merged.map(hitKey));
  for (const item of incoming) {
    const key = hitKey(item);
    if (!seen.has(key)) {
      seen.add(key);
      merged.push(item);
    }
  }
  return merged;
}

function normalizeCursor(value: unknown): string | null {
  if (typeof value !== "string") {
    return null;
  }
  const trimmed = value.trim();
  return trimmed ? trimmed : null;
}

function parseNonNegativeInt(raw: string | null): number {
  if (!raw) return 0;
  const parsed = Number.parseInt(raw.trim(), 10);
  return Number.isFinite(parsed) && parsed > 0 ? parsed : 0;
}

function readLocationParams(search: string) {
  const params = new URLSearchParams(search);
  const query = (params.get("q") ?? "").trim();
  const entityTypes = params
    .getAll("entity_type")
    .map((item) => item.trim())
    .filter(Boolean);
  const includeArchivedRaw = (params.get("include_archived") ?? "").trim().toLowerCase();
  const includeArchived =
    includeArchivedRaw === "true" ||
    includeArchivedRaw === "1" ||
    includeArchivedRaw === "t";
  const limit = parseNonNegativeInt(params.get("limit"));
  const snippetLength = parseNonNegativeInt(params.get("snippet_length"));
  const cursor = (params.get("cursor") ?? "").trim();
  return { query, entityTypes, includeArchived, limit, snippetLength, cursor };
}

function buildSearchParams(options: {
  query: string;
  entityTypes: string[];
  includeArchived: boolean;
  limit: number;
  snippetLength: number;
  cursor: string;
}): URLSearchParams {
  const params = new URLSearchParams();
  if (options.query) {
    params.set("q", options.query);
  }
  for (const entityType of options.entityTypes) {
    if (entityType && entityType !== "all") {
      params.append("entity_type", entityType);
    }
  }
  if (options.includeArchived) {
    params.set("include_archived", "true");
  }
  if (options.limit > 0) {
    params.set("limit", String(options.limit));
  }
  if (options.snippetLength > 0) {
    params.set("snippet_length", String(options.snippetLength));
  }
  if (options.cursor) {
    params.set("cursor", options.cursor);
  }
  return params;
}

function currentRelativeURL(): string {
  return `${window.location.pathname}${window.location.search}`;
}

function readHistoryMeta(): SearchHistoryMeta | null {
  try {
    const state = window.history.state as SearchHistoryState | null;
    if (!state || typeof state !== "object" || !state.rhizomeSearch) {
      return null;
    }
    const meta = state.rhizomeSearch;
    return {
      pagesLoaded:
        typeof meta.pagesLoaded === "number" && meta.pagesLoaded >= 1
          ? Math.floor(meta.pagesLoaded)
          : 1,
      scrollY:
        typeof meta.scrollY === "number" && Number.isFinite(meta.scrollY)
          ? Math.max(0, meta.scrollY)
          : 0,
    };
  } catch {
    return null;
  }
}

function writeHistoryState(
  method: "pushState" | "replaceState",
  url: string,
  meta: SearchHistoryMeta,
) {
  try {
    const existing =
      window.history.state && typeof window.history.state === "object"
        ? (window.history.state as SearchHistoryState)
        : {};
    window.history[method]({ ...existing, rhizomeSearch: meta }, "", url);
  } catch {
    // History mutation may be blocked on opaque origins (e.g. about:blank).
  }
}

export function useSearch(seed: SearchDTO) {
  const initialURL = typeof window !== "undefined" ? currentRelativeURL() : "/search";
  const initialSeedSnapshot = {
    url: initialURL,
    query: seed.query,
    entityTypes: [...seed.entity_types],
    includeArchived: seed.include_archived,
    limit: seed.limit,
    snippetLength: seed.snippet_length,
    cursor: seed.cursor,
    state: seed.state as SearchViewState,
    message: seed.message,
    results: seed.results.map(asHit),
    nextCursor: normalizeCursor(seed.next_cursor),
    hasMore: Boolean(seed.has_more && normalizeCursor(seed.next_cursor)),
  };

  const draftQuery = ref(seed.query);
  const committedQuery = ref(seed.query);
  const committedEntityTypes = ref<string[]>([...seed.entity_types]);
  const includeArchived = ref(seed.include_archived);
  const limit = ref(seed.limit);
  const snippetLength = ref(seed.snippet_length);
  const initialCursor = ref(seed.cursor);

  const results = ref<SearchHitItem[]>(seed.results.map(asHit));
  const nextCursor = ref<string | null>(initialSeedSnapshot.nextCursor);
  const hasMore = ref(initialSeedSnapshot.hasMore);
  const viewState = ref<SearchViewState>(seed.state);
  const errorMessage = ref(
    seed.state === "invalid" || seed.state === "error" ? seed.message : "",
  );
  const appendError = ref(false);
  const appendErrorMessage = ref("");
  const pagesLoaded = ref(results.value.length > 0 || seed.state === "success" ? 1 : 0);

  let seq = 0;
  let activeController: AbortController | null = null;

  const selectedFilter = computed<string>(() => {
    if (committedEntityTypes.value.length === 0) {
      return "all";
    }
    if (
      committedEntityTypes.value.length === 1 &&
      (SEARCH_UI_ENTITY_TYPES as readonly string[]).includes(
        committedEntityTypes.value[0]!,
      )
    ) {
      return committedEntityTypes.value[0]!;
    }
    return "multiple";
  });

  const canLoadMore = computed(
    () =>
      Boolean(committedQuery.value) &&
      hasMore.value &&
      Boolean(nextCursor.value) &&
      viewState.value !== "loading" &&
      viewState.value !== "loading_more",
  );

  const isLoading = computed(
    () => viewState.value === "loading" || viewState.value === "loading_more",
  );

  const relativeSearchPath = computed<string>(() => {
    const params = buildSearchParams({
      query: committedQuery.value,
      entityTypes: committedEntityTypes.value,
      includeArchived: includeArchived.value,
      limit: limit.value,
      snippetLength: snippetLength.value,
      cursor: "",
    });
    const qs = params.toString();
    return `/search${qs ? `?${qs}` : ""}`;
  });

  const fullSearchURL = computed<string>(() => {
    const rel = relativeSearchPath.value;
    return typeof window !== "undefined" && window.location?.origin
      ? `${window.location.origin}${rel}`
      : rel;
  });

  const hasShareableLink = computed<boolean>(() =>
    Boolean(
      committedQuery.value ||
        committedEntityTypes.value.length > 0 ||
        includeArchived.value,
    ),
  );

  const statusMessage = computed<string>(() => {
    if (viewState.value === "loading") {
      return `Searching for "${committedQuery.value}"…`;
    }
    if (viewState.value === "loading_more") {
      return `Loading more results for "${committedQuery.value}"… (${results.value.length} shown)`;
    }
    if (appendError.value) {
      return appendErrorMessage.value || `Could not load more results. Showing ${results.value.length} loaded hit(s).`;
    }
    if (viewState.value === "invalid") {
      return errorMessage.value || "Invalid search query.";
    }
    if (viewState.value === "error") {
      return errorMessage.value || "Search temporarily unavailable. Please try again.";
    }
    if (viewState.value === "initial" || !committedQuery.value) {
      return "Enter a query to find issues, comments, decisions, reviews, and attempt notes.";
    }
    if (results.value.length === 0) {
      return `No results found for "${committedQuery.value}".`;
    }
    const suffix = hasMore.value ? " (more available)" : "";
    const noun = results.value.length === 1 ? "result" : "results";
    return `Showing ${results.value.length} ${noun} for "${committedQuery.value}"${suffix}.`;
  });

  function abortActive() {
    seq += 1;
    if (activeController) {
      activeController.abort();
      activeController = null;
    }
  }

  function applySeedSnapshot() {
    committedQuery.value = initialSeedSnapshot.query;
    draftQuery.value = initialSeedSnapshot.query;
    committedEntityTypes.value = [...initialSeedSnapshot.entityTypes];
    includeArchived.value = initialSeedSnapshot.includeArchived;
    limit.value = initialSeedSnapshot.limit;
    snippetLength.value = initialSeedSnapshot.snippetLength;
    initialCursor.value = initialSeedSnapshot.cursor;
    results.value = initialSeedSnapshot.results.map((item) => ({ ...item }));
    nextCursor.value = initialSeedSnapshot.nextCursor;
    hasMore.value = initialSeedSnapshot.hasMore;
    viewState.value = initialSeedSnapshot.state;
    errorMessage.value =
      initialSeedSnapshot.state === "invalid" || initialSeedSnapshot.state === "error"
        ? initialSeedSnapshot.message
        : "";
    appendError.value = false;
    appendErrorMessage.value = "";
    pagesLoaded.value =
      initialSeedSnapshot.results.length > 0 || initialSeedSnapshot.state === "success"
        ? 1
        : 0;
  }

  function resetToInitial(pushURL: boolean) {
    abortActive();
    committedQuery.value = "";
    initialCursor.value = "";
    results.value = [];
    nextCursor.value = null;
    hasMore.value = false;
    viewState.value = "initial";
    errorMessage.value = "";
    appendError.value = false;
    appendErrorMessage.value = "";
    pagesLoaded.value = 0;

    if (pushURL) {
      const nextParams = buildSearchParams({
        query: "",
        entityTypes: committedEntityTypes.value,
        includeArchived: includeArchived.value,
        limit: limit.value,
        snippetLength: snippetLength.value,
        cursor: "",
      });
      const qs = nextParams.toString();
      const targetURL = `/search${qs ? `?${qs}` : ""}`;
      if (targetURL !== currentRelativeURL()) {
        writeHistoryState("pushState", targetURL, { pagesLoaded: 0, scrollY: 0 });
      }
    }
  }

  async function fetchPage(
    requestSeq: number,
    signal: AbortSignal,
    cursor: string,
  ): Promise<
    | { ok: true; results: SearchHitItem[]; nextCursor: string | null; hasMore: boolean }
    | { ok: false; status: number; message: string }
    | null
  > {
    const params = buildSearchParams({
      query: committedQuery.value,
      entityTypes: committedEntityTypes.value,
      includeArchived: includeArchived.value,
      limit: limit.value,
      snippetLength: snippetLength.value,
      cursor,
    });
    const response = await window.fetch(`/api/search?${params.toString()}`, {
      cache: "no-store",
      signal,
    });
    if (requestSeq !== seq) {
      return null;
    }
    if (!response.ok) {
      let message = "";
      if (response.status === 400) {
        try {
          const payload = (await response.json()) as { error?: unknown };
          if (requestSeq !== seq) {
            return null;
          }
          if (typeof payload?.error === "string") {
            message = payload.error.trim();
          }
        } catch {
          if (requestSeq !== seq) {
            return null;
          }
          message = "";
        }
      }
      return { ok: false, status: response.status, message };
    }
    const payload = (await response.json()) as {
      results?: SearchDTO["results"];
      next_cursor?: unknown;
      has_more?: unknown;
    };
    if (requestSeq !== seq) {
      return null;
    }
    const incoming = Array.isArray(payload?.results) ? payload.results.map(asHit) : [];
    const parsedNextCursor = normalizeCursor(payload?.next_cursor);
    const parsedHasMore = Boolean(payload?.has_more && parsedNextCursor);
    return {
      ok: true,
      results: incoming,
      nextCursor: parsedNextCursor,
      hasMore: parsedHasMore,
    };
  }

  async function executeSearch(options: {
    append: boolean;
    targetPages?: number;
    restoreScrollY?: number;
  }) {
    if (!committedQuery.value) {
      resetToInitial(false);
      return;
    }

    abortActive();
    const requestSeq = seq;
    const controller = new AbortController();
    activeController = controller;

    appendError.value = false;
    appendErrorMessage.value = "";
    if (options.append) {
      viewState.value = "loading_more";
    } else {
      errorMessage.value = "";
      results.value = [];
      nextCursor.value = null;
      hasMore.value = false;
      pagesLoaded.value = 0;
      viewState.value = "loading";
    }

    try {
      if (options.append) {
        const cursorToUse = nextCursor.value ?? "";
        if (!cursorToUse) {
          viewState.value = "success";
          return;
        }
        const outcome = await fetchPage(requestSeq, controller.signal, cursorToUse);
        if (!outcome || requestSeq !== seq) {
          return;
        }
        if (!outcome.ok) {
          appendError.value = true;
          appendErrorMessage.value =
            outcome.status === 400
              ? outcome.message || "Invalid search request."
              : "Could not load more results. Please retry.";
          viewState.value = "success";
          return;
        }
        results.value = mergeHits(results.value, outcome.results);
        nextCursor.value = outcome.nextCursor;
        hasMore.value = outcome.hasMore;
        pagesLoaded.value += 1;
        viewState.value = "success";
        writeHistoryState("replaceState", currentRelativeURL(), {
          pagesLoaded: pagesLoaded.value,
          scrollY: window.scrollY,
        });
        return;
      }

      const targetPages = Math.max(1, options.targetPages ?? 1);
      let cursorToUse = initialCursor.value;
      let loaded: SearchHitItem[] = [];
      let currentNextCursor: string | null = null;
      let currentHasMore = false;
      let countPages = 0;

      for (let pageIndex = 0; pageIndex < targetPages; pageIndex += 1) {
        const outcome = await fetchPage(requestSeq, controller.signal, cursorToUse);
        if (!outcome || requestSeq !== seq) {
          return;
        }
        if (!outcome.ok) {
          if (pageIndex === 0) {
            if (outcome.status === 400) {
              viewState.value = "invalid";
              errorMessage.value = outcome.message || "Invalid search query.";
            } else {
              viewState.value = "error";
              errorMessage.value = "Search temporarily unavailable. Please try again.";
            }
            return;
          }
          appendError.value = true;
          appendErrorMessage.value =
            "Could not restore additional results. Please retry.";
          break;
        }
        loaded = pageIndex === 0 ? outcome.results : mergeHits(loaded, outcome.results);
        currentNextCursor = outcome.nextCursor;
        currentHasMore = outcome.hasMore;
        countPages += 1;
        if (!currentHasMore || !currentNextCursor) {
          break;
        }
        cursorToUse = currentNextCursor;
      }

      results.value = loaded;
      nextCursor.value = currentNextCursor;
      hasMore.value = currentHasMore;
      pagesLoaded.value = countPages;
      viewState.value = "success";

      if (options.restoreScrollY && options.restoreScrollY > 0) {
        await nextTick();
        if (requestSeq === seq) {
          window.scrollTo(0, options.restoreScrollY);
        }
      }
    } catch {
      if (requestSeq !== seq) {
        return;
      }
      if (options.append) {
        appendError.value = true;
        appendErrorMessage.value = "Could not load more results. Please retry.";
        viewState.value = "success";
      } else {
        viewState.value = "error";
        errorMessage.value = "Search temporarily unavailable. Please try again.";
      }
    } finally {
      if (activeController === controller) {
        activeController = null;
      }
    }
  }

  function submit() {
    const trimmed = draftQuery.value.trim();
    if (!trimmed) {
      resetToInitial(true);
      return;
    }
    committedQuery.value = trimmed;
    initialCursor.value = "";
    const params = buildSearchParams({
      query: committedQuery.value,
      entityTypes: committedEntityTypes.value,
      includeArchived: includeArchived.value,
      limit: limit.value,
      snippetLength: snippetLength.value,
      cursor: "",
    });
    const qs = params.toString();
    const targetURL = `/search${qs ? `?${qs}` : ""}`;
    if (targetURL !== currentRelativeURL()) {
      writeHistoryState("pushState", targetURL, { pagesLoaded: 1, scrollY: 0 });
    }
    void executeSearch({ append: false });
  }

  function setIncludeArchived(value: boolean) {
    includeArchived.value = Boolean(value);
    initialCursor.value = "";

    const draftTrimmed = draftQuery.value.trim();
    if (!draftTrimmed) {
      resetToInitial(true);
      return;
    }
    committedQuery.value = draftTrimmed;
    const params = buildSearchParams({
      query: committedQuery.value,
      entityTypes: committedEntityTypes.value,
      includeArchived: includeArchived.value,
      limit: limit.value,
      snippetLength: snippetLength.value,
      cursor: "",
    });
    const qs = params.toString();
    const targetURL = `/search${qs ? `?${qs}` : ""}`;
    if (targetURL !== currentRelativeURL()) {
      writeHistoryState("pushState", targetURL, { pagesLoaded: 1, scrollY: 0 });
    }
    void executeSearch({ append: false });
  }

  function changeFilter(value: string) {
    const trimmed = value.trim();
    if (trimmed === "multiple") {
      return;
    }
    const nextTypes =
      !trimmed || trimmed === "all" ? [] : [trimmed];
    committedEntityTypes.value = nextTypes;
    initialCursor.value = "";

    const draftTrimmed = draftQuery.value.trim();
    if (!draftTrimmed) {
      resetToInitial(true);
      return;
    }
    committedQuery.value = draftTrimmed;
    const params = buildSearchParams({
      query: committedQuery.value,
      entityTypes: committedEntityTypes.value,
      includeArchived: includeArchived.value,
      limit: limit.value,
      snippetLength: snippetLength.value,
      cursor: "",
    });
    const qs = params.toString();
    const targetURL = `/search${qs ? `?${qs}` : ""}`;
    if (targetURL !== currentRelativeURL()) {
      writeHistoryState("pushState", targetURL, { pagesLoaded: 1, scrollY: 0 });
    }
    void executeSearch({ append: false });
  }

  function loadMore() {
    if (!canLoadMore.value) {
      return;
    }
    void executeSearch({ append: true });
  }

  function retry() {
    if (appendError.value && results.value.length > 0 && nextCursor.value) {
      void executeSearch({ append: true });
      return;
    }
    if (!committedQuery.value) {
      return;
    }
    void executeSearch({ append: false });
  }

  function saveScrollSnapshot() {
    writeHistoryState("replaceState", currentRelativeURL(), {
      pagesLoaded: Math.max(1, pagesLoaded.value),
      scrollY: window.scrollY,
    });
  }

  function handlePopState() {
    const nextURL = currentRelativeURL();
    const meta = readHistoryMeta();
    const targetPages = meta?.pagesLoaded ?? 1;
    const restoreScrollY = meta?.scrollY ?? 0;

    if (nextURL === initialSeedSnapshot.url && targetPages <= 1) {
      abortActive();
      applySeedSnapshot();
      if (restoreScrollY > 0) {
        void nextTick(() => window.scrollTo(0, restoreScrollY));
      }
      return;
    }

    const parsed = readLocationParams(window.location.search);
    draftQuery.value = parsed.query;
    committedQuery.value = parsed.query;
    committedEntityTypes.value = parsed.entityTypes;
    includeArchived.value = parsed.includeArchived;
    limit.value = parsed.limit;
    snippetLength.value = parsed.snippetLength;
    initialCursor.value = parsed.cursor;

    if (!parsed.query) {
      resetToInitial(false);
      return;
    }
    void executeSearch({ append: false, targetPages, restoreScrollY });
  }

  onMounted(() => {
    const meta = readHistoryMeta();
    if (!meta) {
      writeHistoryState("replaceState", currentRelativeURL(), {
        pagesLoaded: Math.max(0, pagesLoaded.value),
        scrollY: window.scrollY,
      });
    } else if (meta.scrollY > 0) {
      void nextTick(() => window.scrollTo(0, meta.scrollY));
    }
    window.addEventListener("popstate", handlePopState);
  });

  onUnmounted(() => {
    abortActive();
    window.removeEventListener("popstate", handlePopState);
  });

  return {
    draftQuery,
    committedQuery,
    committedEntityTypes,
    selectedFilter,
    includeArchived,
    results,
    viewState,
    isLoading,
    canLoadMore,
    appendError,
    statusMessage,
    relativeSearchPath,
    fullSearchURL,
    hasShareableLink,
    submit,
    setIncludeArchived,
    changeFilter,
    loadMore,
    retry,
    saveScrollSnapshot,
  };
}
