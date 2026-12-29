import type { Bootstrap } from "../api/bootstrap";
import { decodeBoard, decodeIssue, type BoardDTO, type IssueDTO } from "../api/decoders";

export type LiveResourceStatus =
  | "connecting"
  | "live"
  | "polling"
  | "stale"
  | "unavailable";

export const BOARD_RESOURCE_PATH = "/api/board";
export const EVENTS_RESOURCE_PATH = "/api/events";
export const DEFAULT_POLL_INTERVAL_MS = 15_000;
export const DEFAULT_RETRY_BASE_MS = 1_000;
export const DEFAULT_RETRY_MAX_MS = 30_000;

export type HeadersLike = {
  get(name: string): string | null;
};

export type ResponseLike = {
  status: number;
  ok?: boolean;
  headers?: HeadersLike | null;
  text?: () => Promise<string>;
  json?: () => Promise<unknown>;
};

export type FetchLike = (
  input: string,
  init?: {
    headers?: Record<string, string>;
    cache?: RequestCache;
    signal?: AbortSignal;
  },
) => Promise<ResponseLike>;

export type EventSourceEventLike = {
  data?: unknown;
};

export type EventSourceLike = {
  readonly readyState: number;
  addEventListener(type: string, listener: (event: EventSourceEventLike) => void): void;
  removeEventListener?: (type: string, listener: (event: EventSourceEventLike) => void) => void;
  close(): void;
};

export type EventSourceConstructorLike = new (url: string) => EventSourceLike;

export type TimersLike = {
  setTimeout(fn: () => void, delayMs: number): unknown;
  clearTimeout(handle: unknown): void;
};

export type ClockLike = () => Date | number;

export type DocumentLike = {
  readonly visibilityState: string;
  addEventListener(type: string, listener: () => void): void;
  removeEventListener(type: string, listener: () => void): void;
};

export type WindowLike = {
  addEventListener(type: string, listener: () => void): void;
  removeEventListener(type: string, listener: () => void): void;
  fetch?: typeof globalThis.fetch;
  EventSource?: EventSourceConstructorLike;
  setTimeout?: typeof globalThis.setTimeout;
  clearTimeout?: typeof globalThis.clearTimeout;
  AbortController?: typeof globalThis.AbortController;
};

export interface LiveControllerOptions<T> {
  path: string;
  initial: T;
  etag: string | null;
  decode: (value: unknown) => T;
  eventsPath?: string;
  pollIntervalMs?: number;
  retryBaseMs?: number;
  retryMaxMs?: number;
  unavailableOn404?: boolean;
  autoStart?: boolean;
  fetch?: FetchLike;
  EventSource?: EventSourceConstructorLike | null;
  clock?: ClockLike;
  timers?: TimersLike;
  random?: () => number;
  document?: DocumentLike | null;
  window?: WindowLike | null;
  AbortController?: typeof globalThis.AbortController;
}

export interface LiveResourceSnapshot<T> {
  readonly data: T;
  readonly status: LiveResourceStatus;
  readonly lastSuccess: Date | null;
  readonly etag: string | null;
}

export interface LiveController<T> {
  readonly data: T;
  readonly status: LiveResourceStatus;
  readonly lastSuccess: Date | null;
  readonly etag: string | null;
  snapshot(): LiveResourceSnapshot<T>;
  subscribe(listener: (snapshot: LiveResourceSnapshot<T>) => void): () => void;
  start(): void;
  refresh(): Promise<void>;
  dispose(): void;
}

export function issueResourcePath(id: string): string {
  const trimmed = id.trim();
  if (!trimmed) {
    throw new Error("issue ID must not be empty");
  }
  return `/api/issues/${encodeURIComponent(trimmed)}`;
}

export function isStrongETag(value: unknown): value is string {
  if (typeof value !== "string") {
    return false;
  }
  return /^"[\x21\x23-\x7e\x80-\xff]+"$/.test(value.trim());
}

export function normalizeStrongETag(value: unknown): string | null {
  return isStrongETag(value) ? value.trim() : null;
}

export function decodeExpectedIssue(
  expected: string | { id: string; displayId?: string },
): (value: unknown) => IssueDTO {
  return (value: unknown) => {
    const dto = decodeIssue(value);
    if (typeof expected === "string") {
      const target = expected.trim();
      const matchesID = dto.Issue.ID === target;
      const matchesDisplayID =
        dto.Issue.DisplayID.toUpperCase() === target.toUpperCase();
      if (!matchesID && !matchesDisplayID) {
        throw new Error("unexpected issue identity");
      }
      return dto;
    }
    if (
      dto.Issue.ID !== expected.id ||
      (expected.displayId && dto.Issue.DisplayID !== expected.displayId)
    ) {
      throw new Error("unexpected issue identity");
    }
    return dto;
  };
}

export function resourceConfigFromBootstrap(
  seed: Exclude<Bootstrap, { page: "search" }>,
):
  | { path: string; initial: BoardDTO; etag: string; decode: (value: unknown) => BoardDTO }
  | { path: string; initial: IssueDTO; etag: string; decode: (value: unknown) => IssueDTO } {
  if ((seed as Bootstrap).page === "search") {
    throw new Error("search does not use live resource controller");
  }
  if (seed.page === "board") {
    return {
      path: BOARD_RESOURCE_PATH,
      initial: seed.data,
      etag: seed.etag,
      decode: decodeBoard,
    };
  }
  return {
    path: issueResourcePath(seed.data.Issue.DisplayID),
    initial: seed.data,
    etag: seed.etag,
    decode: decodeExpectedIssue({
      id: seed.data.Issue.ID,
      displayId: seed.data.Issue.DisplayID,
    }),
  };
}

function isSearchPath(path: string): boolean {
  return /^\/(?:api\/)?search(?:$|[/?#])/.test(path.trim());
}

function extractWatermark(event: EventSourceEventLike | undefined): string {
  if (!event || typeof event.data !== "string" || event.data === "") {
    return "";
  }
  try {
    const parsed: unknown = JSON.parse(event.data);
    if (
      parsed &&
      typeof parsed === "object" &&
      "watermark" in parsed &&
      typeof (parsed as { watermark: unknown }).watermark === "string"
    ) {
      return (parsed as { watermark: string }).watermark;
    }
    return "";
  } catch {
    return "";
  }
}

function resolveDefaultWindow(optionsWindow: WindowLike | null | undefined): WindowLike | null {
  if (optionsWindow !== undefined) {
    return optionsWindow;
  }
  return typeof window !== "undefined" ? (window as unknown as WindowLike) : null;
}

function resolveDefaultDocument(optionsDocument: DocumentLike | null | undefined): DocumentLike | null {
  if (optionsDocument !== undefined) {
    return optionsDocument;
  }
  return typeof document !== "undefined" ? (document as unknown as DocumentLike) : null;
}

function resolveDefaultFetch(win: WindowLike | null): FetchLike {
  if (win && typeof win.fetch === "function") {
    return win.fetch.bind(win) as unknown as FetchLike;
  }
  return globalThis.fetch.bind(globalThis) as unknown as FetchLike;
}

function resolveDefaultTimers(win: WindowLike | null): TimersLike {
  if (win && typeof win.setTimeout === "function" && typeof win.clearTimeout === "function") {
    return {
      setTimeout: win.setTimeout.bind(win),
      clearTimeout: win.clearTimeout.bind(win),
    };
  }
  return {
    setTimeout: globalThis.setTimeout.bind(globalThis),
    clearTimeout: globalThis.clearTimeout.bind(globalThis),
  };
}

function resolveDefaultEventSource(
  option: EventSourceConstructorLike | null | undefined,
  win: WindowLike | null,
): EventSourceConstructorLike | null {
  if (option !== undefined) {
    return option;
  }
  if (win && typeof win.EventSource === "function") {
    return win.EventSource;
  }
  if (typeof globalThis.EventSource === "function") {
    return globalThis.EventSource as unknown as EventSourceConstructorLike;
  }
  return null;
}

function resolveAbortController(
  option: typeof globalThis.AbortController | undefined,
  win: WindowLike | null,
): typeof globalThis.AbortController {
  if (option) {
    return option;
  }
  if (win && typeof win.AbortController === "function") {
    return win.AbortController;
  }
  return globalThis.AbortController;
}

function headerValue(headers: HeadersLike | null | undefined, name: string): string | null {
  if (!headers || typeof headers.get !== "function") {
    return null;
  }
  const value = headers.get(name);
  return typeof value === "string" ? value : null;
}

export function createLiveController<T>(
  options: LiveControllerOptions<T>,
): LiveController<T> {
  const path = options.path.trim();
  if (!path) {
    throw new Error("resource path must not be empty");
  }
  if (isSearchPath(path)) {
    throw new Error("search does not use live resource controller");
  }

  const win = resolveDefaultWindow(options.window);
  const doc = resolveDefaultDocument(options.document);
  const fetchImpl = options.fetch ?? resolveDefaultFetch(win);
  const timers = options.timers ?? resolveDefaultTimers(win);
  const eventSourceCtor = resolveDefaultEventSource(options.EventSource, win);
  const AbortControllerCtor = resolveAbortController(options.AbortController, win);
  const clock: ClockLike = options.clock ?? (() => new Date());
  const randomImpl = options.random ?? Math.random;

  const eventsPath = options.eventsPath ?? EVENTS_RESOURCE_PATH;
  const pollIntervalMs = options.pollIntervalMs ?? DEFAULT_POLL_INTERVAL_MS;
  const retryBaseMs = options.retryBaseMs ?? DEFAULT_RETRY_BASE_MS;
  const retryMaxMs = options.retryMaxMs ?? DEFAULT_RETRY_MAX_MS;
  const unavailableOn404 = options.unavailableOn404 ?? path.startsWith("/api/issues/");

  let data: T = options.initial;
  let etag: string | null = normalizeStrongETag(options.etag);
  let status: LiveResourceStatus = "connecting";
  let lastSuccess: Date | null = null;

  let paused = doc ? doc.visibilityState === "hidden" : false;
  let disposed = false;
  let started = false;
  let generation = 0;
  let retryAttempt = 0;

  let sseUnavailable = false;
  let sseClosedForRetry = false;
  let streamHealthy = false;
  let handshakeDone = false;
  let pairedSignalSuppressed: "open" | "ready" | null = null;
  let lastWatermark = "";
  let eventSource: EventSourceLike | null = null;
  let detachStreamListeners: (() => void) | null = null;

  let inFlight: {
    generation: number;
    controller: AbortController;
    promise: Promise<void>;
  } | null = null;
  let queued = false;
  let timerHandle: unknown | null = null;

  const listeners = new Set<(snapshot: LiveResourceSnapshot<T>) => void>();

  const readClock = (): Date => {
    const raw = clock();
    return raw instanceof Date ? new Date(raw.getTime()) : new Date(raw);
  };

  const getSnapshot = (): LiveResourceSnapshot<T> => ({
    data,
    status,
    lastSuccess,
    etag,
  });

  const emit = (): void => {
    if (disposed) {
      return;
    }
    const snap = getSnapshot();
    for (const listener of listeners) {
      listener(snap);
    }
  };

  const clearTimer = (): void => {
    if (timerHandle !== null) {
      timers.clearTimeout(timerHandle);
      timerHandle = null;
    }
  };

  const closeEvents = (): void => {
    const es = eventSource;
    const detach = detachStreamListeners;
    eventSource = null;
    detachStreamListeners = null;
    streamHealthy = false;
    handshakeDone = false;
    pairedSignalSuppressed = null;
    if (detach) {
      detach();
    }
    if (es && typeof es.close === "function") {
      es.close();
    }
  };

  const scheduleRetry = (): void => {
    if (disposed || paused || status === "unavailable") {
      return;
    }
    clearTimer();
    const base = Math.min(retryMaxMs, retryBaseMs * (2 ** retryAttempt));
    const raw = randomImpl();
    const r = Number.isFinite(raw) ? Math.max(0, Math.min(1, raw)) : 0.5;
    const delay = Math.min(retryMaxMs, Math.round(base * (0.75 + r * 0.5)));
    retryAttempt += 1;
    timerHandle = timers.setTimeout(() => {
      timerHandle = null;
      if (disposed || paused || status === "unavailable") {
        return;
      }
      if (sseClosedForRetry && !eventSource && !sseUnavailable) {
        connectEvents();
      }
      void requestRefresh();
    }, delay);
  };

  const schedulePoll = (): void => {
    if (disposed || paused || streamHealthy || status === "unavailable") {
      return;
    }
    clearTimer();
    timerHandle = timers.setTimeout(() => {
      timerHandle = null;
      if (disposed || paused || streamHealthy || status === "unavailable") {
        return;
      }
      if (sseClosedForRetry && !eventSource && !sseUnavailable) {
        connectEvents();
      }
      void requestRefresh();
    }, pollIntervalMs);
  };

  const validateResponseETagsFor304 = (headers: HeadersLike | null | undefined): void => {
    if (etag === null) {
      throw new Error("unexpected 304 without prior strong ETag");
    }
    const rawETag = headerValue(headers, "ETag");
    const rawBoardETag = headerValue(headers, "X-Board-ETag");
    if (rawETag !== null && rawETag !== "") {
      const normalized = normalizeStrongETag(rawETag);
      if (!normalized || normalized !== etag) {
        throw new Error("mismatched 304 ETag");
      }
    }
    if (rawBoardETag !== null && rawBoardETag !== "") {
      const normalized = normalizeStrongETag(rawBoardETag);
      if (!normalized || normalized !== etag) {
        throw new Error("mismatched 304 X-Board-ETag");
      }
    }
  };

  const validateResponseETagFor200 = (headers: HeadersLike | null | undefined): string => {
    const rawETag = headerValue(headers, "ETag");
    const validatedETag = normalizeStrongETag(rawETag);
    if (!validatedETag) {
      throw new Error("missing or invalid strong ETag");
    }
    const rawBoardETag = headerValue(headers, "X-Board-ETag");
    if (rawBoardETag !== null && rawBoardETag !== "") {
      const boardETag = normalizeStrongETag(rawBoardETag);
      if (!boardETag || boardETag !== validatedETag) {
        throw new Error("mismatched X-Board-ETag");
      }
    }
    return validatedETag;
  };

  const executeFetch = async (
    reqGen: number,
    abortController: AbortController,
    wasUnavailable: boolean,
  ): Promise<void> => {
    const headers: Record<string, string> = {};
    if (etag !== null) {
      headers["If-None-Match"] = etag;
    }

    let succeeded = false;
    let becameUnavailable = false;

    try {
      const response = await fetchImpl(path, {
        headers,
        cache: "no-store",
        signal: abortController.signal,
      });

      if (disposed || paused || reqGen !== generation) {
        return;
      }

      if (unavailableOn404 && response.status === 404) {
        becameUnavailable = true;
        queued = false;
        clearTimer();
        closeEvents();
        status = "unavailable";
        emit();
        return;
      }

      if (response.status === 304) {
        validateResponseETagsFor304(response.headers);
        lastSuccess = readClock();
        retryAttempt = 0;
        status = streamHealthy ? "live" : "polling";
        succeeded = true;
        emit();
        return;
      }

      if (response.status !== 200) {
        throw new Error(`HTTP ${response.status}`);
      }

      const validatedETag = validateResponseETagFor200(response.headers);
      let parsed: unknown;
      if (typeof response.text === "function") {
        const text = await response.text();
        if (disposed || paused || reqGen !== generation) {
          return;
        }
        parsed = JSON.parse(text);
      } else if (typeof response.json === "function") {
        parsed = await response.json();
        if (disposed || paused || reqGen !== generation) {
          return;
        }
      } else {
        throw new Error("unreadable response body");
      }

      const nextData = options.decode(parsed);
      data = nextData;
      etag = validatedETag;
      lastSuccess = readClock();
      retryAttempt = 0;
      status = streamHealthy ? "live" : "polling";
      succeeded = true;
      emit();
    } catch {
      if (disposed || paused || reqGen !== generation) {
        return;
      }
      status = "stale";
      emit();
    } finally {
      if (inFlight && inFlight.generation === reqGen && inFlight.controller === abortController) {
        inFlight = null;
      }
      if (!disposed && !paused && reqGen === generation && !becameUnavailable && status !== "unavailable") {
        if (succeeded) {
          if (wasUnavailable && !sseUnavailable && !eventSource) {
            connectEvents();
          }
          if (queued) {
            queued = false;
            void requestRefresh();
          } else if (!streamHealthy) {
            schedulePoll();
          }
        } else {
          queued = false;
          scheduleRetry();
        }
      }
    }
  };

  const requestRefresh = (fromUnavailable = false): Promise<void> => {
    if (disposed || paused) {
      return Promise.resolve();
    }
    if (status === "unavailable" && !fromUnavailable) {
      return Promise.resolve();
    }
    if (inFlight !== null) {
      queued = true;
      return inFlight.promise;
    }
    clearTimer();
    const reqGen = generation;
    const abortController = new AbortControllerCtor();
    const promise = executeFetch(reqGen, abortController, fromUnavailable);
    inFlight = {
      generation: reqGen,
      controller: abortController,
      promise,
    };
    return promise;
  };

  const connectEvents = (): boolean => {
    if (disposed || paused || sseUnavailable || !eventSourceCtor || !eventsPath) {
      return false;
    }
    if (eventSource !== null) {
      return true;
    }
    let es: EventSourceLike;
    try {
      es = new eventSourceCtor(eventsPath);
    } catch {
      eventSource = null;
      streamHealthy = false;
      sseUnavailable = true;
      return false;
    }

    const esGen = generation;
    eventSource = es;
    handshakeDone = false;
    pairedSignalSuppressed = null;
    sseClosedForRetry = false;

    const isCurrentStream = (): boolean =>
      !disposed &&
      !paused &&
      eventSource === es &&
      generation === esGen &&
      status !== "unavailable";

    const onOpen = (): void => {
      if (!isCurrentStream()) {
        return;
      }
      streamHealthy = true;
      if (!handshakeDone) {
        handshakeDone = true;
        pairedSignalSuppressed = "ready";
        void requestRefresh();
      } else if (pairedSignalSuppressed === "open") {
        pairedSignalSuppressed = null;
      }
    };

    const onReady = (event: EventSourceEventLike): void => {
      if (!isCurrentStream()) {
        return;
      }
      streamHealthy = true;
      const wm = extractWatermark(event);
      const wmChanged = Boolean(wm && lastWatermark && wm !== lastWatermark);
      if (wm) {
        lastWatermark = wm;
      }
      if (!handshakeDone) {
        handshakeDone = true;
        pairedSignalSuppressed = "open";
        void requestRefresh();
      } else if (pairedSignalSuppressed === "ready") {
        pairedSignalSuppressed = null;
      } else {
        pairedSignalSuppressed = null;
        if (wmChanged) {
          void requestRefresh();
        }
      }
    };

    const onBoardChanged = (event: EventSourceEventLike): void => {
      if (!isCurrentStream()) {
        return;
      }
      streamHealthy = true;
      pairedSignalSuppressed = null;
      handshakeDone = true;
      const wm = extractWatermark(event);
      if (wm) {
        lastWatermark = wm;
      }
      void requestRefresh();
    };

    const onErrorOrBoardError = (isTransportError: boolean): void => {
      if (!isCurrentStream()) {
        return;
      }
      streamHealthy = false;
      handshakeDone = false;
      pairedSignalSuppressed = null;
      if (isTransportError && es.readyState === 2) {
        closeEvents();
        sseClosedForRetry = true;
      }
      status = "stale";
      emit();
      if (!inFlight && timerHandle === null) {
        scheduleRetry();
      }
    };

    const onBoardError = (): void => onErrorOrBoardError(false);
    const onError = (): void => onErrorOrBoardError(true);

    es.addEventListener("open", onOpen);
    es.addEventListener("ready", onReady);
    es.addEventListener("board_changed", onBoardChanged);
    es.addEventListener("board_error", onBoardError);
    es.addEventListener("error", onError);

    detachStreamListeners = () => {
      if (typeof es.removeEventListener === "function") {
        es.removeEventListener("open", onOpen);
        es.removeEventListener("ready", onReady);
        es.removeEventListener("board_changed", onBoardChanged);
        es.removeEventListener("board_error", onBoardError);
        es.removeEventListener("error", onError);
      }
    };

    return true;
  };

  const beginSession = (): void => {
    generation += 1;
    retryAttempt = 0;
    streamHealthy = false;
    handshakeDone = false;
    pairedSignalSuppressed = null;
    sseClosedForRetry = false;
    status = "connecting";
    emit();
    if (!connectEvents()) {
      void requestRefresh();
    }
  };

  const handlePause = (): void => {
    if (disposed || paused) {
      return;
    }
    paused = true;
    generation += 1;
    queued = false;
    clearTimer();
    if (inFlight) {
      const current = inFlight;
      inFlight = null;
      current.controller.abort();
    }
    closeEvents();
  };

  const handleResume = (): void => {
    if (disposed || !paused) {
      return;
    }
    if (doc && doc.visibilityState === "hidden") {
      return;
    }
    paused = false;
    if (status === "unavailable") {
      return;
    }
    beginSession();
  };

  const onVisibilityChange = (): void => {
    if (!doc) {
      return;
    }
    if (doc.visibilityState === "hidden") {
      handlePause();
    } else {
      handleResume();
    }
  };

  const onPageHide = (): void => {
    handlePause();
  };

  const onPageShow = (): void => {
    handleResume();
  };

  const start = (): void => {
    if (started || disposed) {
      return;
    }
    started = true;
    doc?.addEventListener("visibilitychange", onVisibilityChange);
    win?.addEventListener("pagehide", onPageHide);
    win?.addEventListener("pageshow", onPageShow);
    if (!paused) {
      beginSession();
    }
  };

  const dispose = (): void => {
    if (disposed) {
      return;
    }
    disposed = true;
    generation += 1;
    queued = false;
    clearTimer();
    if (inFlight) {
      const current = inFlight;
      inFlight = null;
      current.controller.abort();
    }
    closeEvents();
    doc?.removeEventListener("visibilitychange", onVisibilityChange);
    win?.removeEventListener("pagehide", onPageHide);
    win?.removeEventListener("pageshow", onPageShow);
    listeners.clear();
  };

  if (options.autoStart !== false) {
    start();
  }

  return {
    get data() {
      return data;
    },
    get status() {
      return status;
    },
    get lastSuccess() {
      return lastSuccess;
    },
    get etag() {
      return etag;
    },
    snapshot: getSnapshot,
    subscribe(listener) {
      if (disposed) {
        return () => {};
      }
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    start,
    refresh() {
      return requestRefresh(status === "unavailable");
    },
    dispose,
  };
}
