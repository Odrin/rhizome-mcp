import path from "node:path";
import { fileURLToPath } from "node:url";
import { build as viteBuild } from "vite";
import { BoardFixture, expect, test } from "./fixtures.js";
import {
  BOARD_RESOURCE_PATH,
  EVENTS_RESOURCE_PATH,
  createLiveController,
  decodeExpectedIssue,
  isStrongETag,
  issueResourcePath,
  resourceConfigFromBootstrap,
  type DocumentLike,
  type EventSourceEventLike,
  type EventSourceLike,
  type FetchLike,
  type ResponseLike,
  type TimersLike,
  type WindowLike,
} from "../src/composables/liveController.ts";
import { decodeBoard, type BoardDTO, type IssueDTO } from "../src/api/decoders.ts";
import {
  RETURN_CONTEXT_KEY,
  normalizeSafeBoardPath,
  readBoardReturnContext,
  returnLabelForBoardPath,
  saveBoardReturnContext,
  saveSearchReturnMarker,
} from "../src/api/issue.ts";

const testsDir = path.dirname(fileURLToPath(import.meta.url));
const uiRoot = path.resolve(testsDir, "..");

function makeBoard(label: string): BoardDTO {
  return {
    generated_at: "2026-12-24T12:00:00Z",
    status_counts: [{ effective_status: "ready", count: label.length }],
    active_attempts: [],
    attempt_gates: [],
    active_reservations: [],
    blocked_issues: [],
    review_requests: [],
    planning_graph: {
      nodes: [],
      edges: [],
      entry_points: [],
      blocking_nodes: [],
      summary: {
        node_count: 0,
        edge_count: 0,
        entry_point_count: 0,
        blocking_node_count: 0,
      },
      truncated: false,
      retained_node_count: 0,
    },
    truncation: {
      blocked_issues: false,
      active_attempts: false,
      active_reservations: false,
      review_requests: false,
    },
    marker: label,
  };
}

function makeIssue(id: string, displayId: string, title: string): IssueDTO {
  return {
    Issue: {
      ID: id,
      DisplayID: displayId,
      Type: "task",
      Title: title,
      Status: "ready",
      Priority: "medium",
      CreatedAt: "2026-12-24T12:00:00Z",
      UpdatedAt: "2026-12-24T12:00:00Z",
      SequenceNo: 2,
      Version: 1,
      Description: null,
      AcceptanceCriteria: null,
      ParentID: null,
      BlockedReason: null,
      CreatedBySessionID: null,
      ClosedAt: null,
      ArchivedAt: null,
      ArchivedBySessionID: null,
      Labels: [],
    },
    RootIssueProjection: null,
    Graph: {
      nodes: [],
      edges: [],
      entry_points: [],
      blocking_nodes: [],
      summary: {
        node_count: 0,
        edge_count: 0,
        entry_point_count: 0,
        blocking_node_count: 0,
      },
      truncated: false,
      warnings: [],
    },
    Activity: { Items: [], NextCursor: null, HasMore: false },
    LatestAttempt: null,
    OpenReview: null,
    LatestDecision: null,
    Reservations: [],
    HasMoreReservations: false,
    Gates: {
      enforcement_point: "claim_work",
      requirement_count: 0,
      satisfied_count: 0,
      unmet: [],
      next_actions: [],
    },
    effective_status: "ready",
  };
}

function makeHeaders(map: Record<string, string | null | undefined>) {
  const lower = new Map<string, string>();
  for (const [key, value] of Object.entries(map)) {
    if (typeof value === "string") {
      lower.set(key.toLowerCase(), value);
    }
  }
  return {
    get(name: string): string | null {
      return lower.get(name.toLowerCase()) ?? null;
    },
  };
}

class FakeEventSource implements EventSourceLike {
  static instances: FakeEventSource[] = [];
  readyState = 0;
  closed = false;
  readonly listeners = new Map<string, Set<(event: EventSourceEventLike) => void>>();

  constructor(readonly url: string) {
    FakeEventSource.instances.push(this);
  }

  addEventListener(type: string, listener: (event: EventSourceEventLike) => void): void {
    let set = this.listeners.get(type);
    if (!set) {
      set = new Set();
      this.listeners.set(type, set);
    }
    set.add(listener);
  }

  removeEventListener(type: string, listener: (event: EventSourceEventLike) => void): void {
    this.listeners.get(type)?.delete(listener);
  }

  dispatch(type: string, event: EventSourceEventLike = {}): void {
    for (const listener of Array.from(this.listeners.get(type) ?? [])) {
      listener(event);
    }
  }

  close(): void {
    this.closed = true;
    this.readyState = 2;
  }

  listenerCount(): number {
    let total = 0;
    for (const set of this.listeners.values()) {
      total += set.size;
    }
    return total;
  }
}

class FakeDocument implements DocumentLike {
  visibilityState = "visible";
  readonly listeners = new Map<string, Set<() => void>>();

  addEventListener(type: string, listener: () => void): void {
    let set = this.listeners.get(type);
    if (!set) {
      set = new Set();
      this.listeners.set(type, set);
    }
    set.add(listener);
  }

  removeEventListener(type: string, listener: () => void): void {
    this.listeners.get(type)?.delete(listener);
  }

  dispatch(type: string): void {
    for (const listener of Array.from(this.listeners.get(type) ?? [])) {
      listener();
    }
  }

  listenerCount(): number {
    let total = 0;
    for (const set of this.listeners.values()) {
      total += set.size;
    }
    return total;
  }
}

class FakeWindow implements WindowLike {
  readonly listeners = new Map<string, Set<() => void>>();
  fetch?: typeof globalThis.fetch;
  setTimeout?: typeof globalThis.setTimeout;
  clearTimeout?: typeof globalThis.clearTimeout;

  addEventListener(type: string, listener: () => void): void {
    let set = this.listeners.get(type);
    if (!set) {
      set = new Set();
      this.listeners.set(type, set);
    }
    set.add(listener);
  }

  removeEventListener(type: string, listener: () => void): void {
    this.listeners.get(type)?.delete(listener);
  }

  dispatch(type: string): void {
    for (const listener of Array.from(this.listeners.get(type) ?? [])) {
      listener();
    }
  }

  listenerCount(): number {
    let total = 0;
    for (const set of this.listeners.values()) {
      total += set.size;
    }
    return total;
  }
}

function createFakeTimers() {
  let nextId = 1;
  let nowMs = 1_700_000_000_000;
  const scheduled: { id: number; delay: number; deadline: number; fn: () => void; active: boolean }[] = [];
  const delays: number[] = [];

  const timers: TimersLike = {
    setTimeout(fn, delayMs) {
      const id = nextId++;
      delays.push(delayMs);
      scheduled.push({ id, delay: delayMs, deadline: nowMs + delayMs, fn, active: true });
      return id;
    },
    clearTimeout(handle) {
      const entry = scheduled.find((item) => item.id === handle);
      if (entry) {
        entry.active = false;
      }
    },
  };

  return {
    timers,
    delays,
    get now() {
      return nowMs;
    },
    set now(value: number) {
      nowMs = value;
    },
    activeTimers() {
      return scheduled.filter((item) => item.active);
    },
    fireNext() {
      const active = scheduled.filter((item) => item.active).sort((a, b) => a.deadline - b.deadline);
      if (active.length === 0) {
        throw new Error("no active timer to fire");
      }
      const next = active[0]!;
      next.active = false;
      nowMs = next.deadline;
      next.fn();
      return next.delay;
    },
  };
}

async function flushMicrotasks(turns = 6): Promise<void> {
  for (let i = 0; i < turns; i += 1) {
    await Promise.resolve();
  }
}

function createHarness(options?: {
  responses?: (ResponseLike | Error | Promise<ResponseLike>)[];
  random?: () => number;
  initialETag?: string | null;
  initialLabel?: string;
  eventSource?: typeof FakeEventSource | null;
}) {
  FakeEventSource.instances = [];
  const doc = new FakeDocument();
  const win = new FakeWindow();
  const clockTimers = createFakeTimers();
  const queue = [...(options?.responses ?? [])];
  const calls: { url: string; headers?: Record<string, string>; cache?: RequestCache; signal?: AbortSignal }[] = [];

  const fetchImpl: FetchLike = async (url, init) => {
    calls.push({ url, headers: init?.headers, cache: init?.cache, signal: init?.signal });
    const next = queue.shift();
    if (next === undefined) {
      return {
        status: 304,
        ok: false,
        headers: makeHeaders({ ETag: options?.initialETag ?? '"etag-1"' }),
      };
    }
    if (next instanceof Error) {
      throw next;
    }
    return next;
  };

  const controller = createLiveController<BoardDTO>({
    path: BOARD_RESOURCE_PATH,
    initial: makeBoard(options?.initialLabel ?? "initial"),
    etag: options?.initialETag === undefined ? '"etag-1"' : options.initialETag,
    decode: decodeBoard,
    fetch: fetchImpl,
    EventSource: options?.eventSource === undefined ? FakeEventSource : options.eventSource,
    clock: () => clockTimers.now,
    timers: clockTimers.timers,
    random: options?.random ?? (() => 0.5),
    document: doc,
    window: win,
  });

  return { controller, doc, win, clockTimers, calls, queue };
}

function json200(body: unknown, headers: Record<string, string | null | undefined>): ResponseLike {
  const text = typeof body === "string" ? body : JSON.stringify(body);
  return {
    status: 200,
    ok: true,
    headers: makeHeaders(headers),
    text: async () => text,
    json: async () => JSON.parse(text),
  };
}

// ---------------------------------------------------------------------------
// Part A — Pure injected controller tests
// ---------------------------------------------------------------------------

for (const order of ["open-ready", "ready-open"] as const) {
  test(`initial SSE handshake (${order}) coalesces into one catch-up GET`, async () => {
    const h = createHarness({
      initialETag: '"ETAG-INIT"',
      responses: [{ status: 304, ok: false, headers: makeHeaders({ ETag: '"ETAG-INIT"' }) }],
    });

    expect(h.controller.status).toBe("connecting");
    expect(h.controller.lastSuccess).toBeNull();
    expect(FakeEventSource.instances).toHaveLength(1);
    const es = FakeEventSource.instances[0]!;
    expect(es.url).toBe(EVENTS_RESOURCE_PATH);

    es.readyState = 1;
    if (order === "open-ready") {
      es.dispatch("open");
      es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-1" }) });
    } else {
      es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-1" }) });
      es.dispatch("open");
    }

    await flushMicrotasks();
    expect(h.calls).toHaveLength(1);
    expect(h.calls[0]!.url).toBe("/api/board");
    expect(h.calls[0]!.cache).toBe("no-store");
    expect(h.calls[0]!.headers?.["If-None-Match"]).toBe('"ETAG-INIT"');
    expect(h.calls[0]!.headers?.["If-None-Match"]).not.toBe("wm-1");
    expect(h.controller.status).toBe("live");
    expect(h.controller.lastSuccess?.getTime()).toBe(h.clockTimers.now);
    expect(h.clockTimers.activeTimers()).toHaveLength(0);
    h.controller.dispose();
  });
}

test("first ready watermark reconciles snapshot race atomically once", async () => {
  const h = createHarness({
    initialETag: '"ETAG-OLD"',
    responses: [json200(makeBoard("from-race"), { ETag: '"ETAG-RACE"' })],
  });
  const es = FakeEventSource.instances[0]!;
  es.readyState = 1;
  es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-after-snapshot" }) });
  es.dispatch("open");
  await flushMicrotasks();

  expect(h.calls).toHaveLength(1);
  expect(h.controller.data.marker).toBe("from-race");
  expect(h.controller.etag).toBe('"ETAG-RACE"');
  expect(h.controller.status).toBe("live");
  expect(h.controller.lastSuccess).not.toBeNull();
  h.controller.dispose();
});

for (const order of ["open-ready", "ready-open"] as const) {
  test(`reconnect (${order}) coalesces catch-up and refreshes on changed ready watermark`, async () => {
    const h = createHarness({
      initialETag: '"ETAG-1"',
      responses: [
        json200(makeBoard("v1"), { ETag: '"ETAG-1"' }),
        json200(makeBoard("v2"), { ETag: '"ETAG-2"' }),
        json200(makeBoard("v3"), { ETag: '"ETAG-3"' }),
      ],
    });
    const es = FakeEventSource.instances[0]!;
    es.readyState = 1;
    es.dispatch("open");
    es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-1" }) });
    await flushMicrotasks();
    expect(h.calls).toHaveLength(1);
    expect(h.controller.data.marker).toBe("v1");

    es.readyState = 0;
    es.dispatch("error");
    expect(h.controller.status).toBe("stale");
    expect(h.controller.data.marker).toBe("v1");

    es.readyState = 1;
    if (order === "open-ready") {
      es.dispatch("open");
      es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-2" }) });
    } else {
      es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-2" }) });
      es.dispatch("open");
    }
    await flushMicrotasks();
    expect(h.calls).toHaveLength(2);
    expect(h.controller.status).toBe("live");
    expect(h.controller.data.marker).toBe("v2");

    // Unchanged ready watermark must not double-fetch.
    es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-2" }) });
    await flushMicrotasks();
    expect(h.calls).toHaveLength(2);

    // Changed ready watermark after handshake triggers a refresh.
    es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-3" }) });
    await flushMicrotasks();
    expect(h.calls).toHaveLength(3);
    expect(h.controller.data.marker).toBe("v3");
    h.controller.dispose();
  });
}

test("repeated changes in flight queue one follow-up on success and back off on failure", async () => {
  let resolveFirst!: (resp: ResponseLike) => void;
  let resolveSecond!: (resp: ResponseLike) => void;
  const firstPromise = new Promise<ResponseLike>((r) => {
    resolveFirst = r;
  });
  const secondPromise = new Promise<ResponseLike>((r) => {
    resolveSecond = r;
  });

  const h = createHarness({
    initialETag: '"ETAG-0"',
    random: () => 0.5,
    responses: [
      firstPromise,
      json200(makeBoard("follow-up"), { ETag: '"ETAG-2"' }),
      secondPromise,
      json200(makeBoard("recovered"), { ETag: '"ETAG-3"' }),
    ],
  });
  const es = FakeEventSource.instances[0]!;
  es.readyState = 1;
  es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-1" }) });
  es.dispatch("board_changed", { data: JSON.stringify({ watermark: "wm-2" }) });
  es.dispatch("board_changed", { data: JSON.stringify({ watermark: "wm-3" }) });
  await flushMicrotasks();
  expect(h.calls).toHaveLength(1);

  resolveFirst(json200(makeBoard("first"), { ETag: '"ETAG-1"' }));
  await flushMicrotasks();
  expect(h.calls).toHaveLength(2);
  expect(h.calls[1]!.headers?.["If-None-Match"]).toBe('"ETAG-1"');
  expect(h.controller.data.marker).toBe("follow-up");
  expect(h.controller.status).toBe("live");

  // Now fail while multiple changes arrive in flight: must schedule delayed retry, no hot loop.
  es.dispatch("board_changed", { data: JSON.stringify({ watermark: "wm-4" }) });
  es.dispatch("board_changed", { data: JSON.stringify({ watermark: "wm-5" }) });
  await flushMicrotasks();
  expect(h.calls).toHaveLength(3);

  resolveSecond({ status: 503, ok: false, headers: makeHeaders({}) });
  await flushMicrotasks();
  expect(h.calls).toHaveLength(3);
  expect(h.controller.status).toBe("stale");
  expect(h.controller.data.marker).toBe("follow-up");
  expect(h.clockTimers.activeTimers()).toHaveLength(1);
  expect(h.clockTimers.delays[0]).toBe(1000);

  h.clockTimers.fireNext();
  await flushMicrotasks();
  expect(h.calls).toHaveLength(4);
  expect(h.controller.status).toBe("live");
  expect(h.controller.data.marker).toBe("recovered");
  h.controller.dispose();
});

test("bad 200 responses preserve data, ETag, and lastSuccess and retry under healthy SSE", async () => {
  const cases: { name: string; response: ResponseLike }[] = [
    { name: "missing ETag", response: json200(makeBoard("bad"), { "X-Board-ETag": '"etag-new"' }) },
    { name: "weak ETag", response: json200(makeBoard("bad"), { ETag: 'W/"etag-new"' }) },
    { name: "unquoted ETag", response: json200(makeBoard("bad"), { ETag: "etag-new" }) },
    { name: "empty ETag", response: json200(makeBoard("bad"), { ETag: '""' }) },
    {
      name: "mismatched X-Board-ETag",
      response: json200(makeBoard("bad"), { ETag: '"etag-a"', "X-Board-ETag": '"etag-b"' }),
    },
    { name: "invalid JSON", response: json200("{not-json", { ETag: '"etag-new"' }) },
    { name: "decoder failure", response: json200({ broken: true }, { ETag: '"etag-new"' }) },
  ];

  for (const tc of cases) {
    const h = createHarness({
      initialETag: '"etag-old"',
      initialLabel: "good-initial",
      responses: [
        json200(makeBoard("good-v1"), { ETag: '"etag-v1"' }),
        tc.response,
        json200(makeBoard("good-v2"), { ETag: '"etag-v2"' }),
      ],
    });
    const es = FakeEventSource.instances[0]!;
    es.readyState = 1;
    es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-1" }) });
    await flushMicrotasks();
    const savedSuccess = h.controller.lastSuccess!.getTime();
    expect(h.controller.data.marker, tc.name).toBe("good-v1");
    expect(h.controller.etag, tc.name).toBe('"etag-v1"');

    h.clockTimers.now += 5000;
    es.dispatch("board_changed", { data: JSON.stringify({ watermark: "wm-2" }) });
    await flushMicrotasks();

    expect(h.controller.data.marker, tc.name).toBe("good-v1");
    expect(h.controller.etag, tc.name).toBe('"etag-v1"');
    expect(h.controller.lastSuccess!.getTime(), tc.name).toBe(savedSuccess);
    expect(h.controller.status, tc.name).toBe("stale");
    expect(h.clockTimers.activeTimers(), tc.name).toHaveLength(1);

    // Duplicate ready with unchanged watermark must not clear stale or duplicate retry timer.
    es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-2" }) });
    await flushMicrotasks();
    expect(h.controller.status, tc.name).toBe("stale");
    expect(h.clockTimers.activeTimers(), tc.name).toHaveLength(1);

    h.clockTimers.fireNext();
    await flushMicrotasks();
    expect(h.controller.data.marker, tc.name).toBe("good-v2");
    expect(h.controller.etag, tc.name).toBe('"etag-v2"');
    expect(h.controller.status, tc.name).toBe("live");
    expect(h.clockTimers.activeTimers(), tc.name).toHaveLength(0);
    h.controller.dispose();
  }
});

test("bad 200 with mismatched issue identity is rejected", async () => {
  FakeEventSource.instances = [];
  const doc = new FakeDocument();
  const win = new FakeWindow();
  const clockTimers = createFakeTimers();
  const initialIssue = makeIssue("01AAAA", "ISSUE-2", "Original");
  const wrongIssue = makeIssue("01BBBB", "ISSUE-9", "Wrong issue");

  const controller = createLiveController<IssueDTO>({
    path: issueResourcePath("ISSUE-2"),
    initial: initialIssue,
    etag: '"issue-etag-1"',
    decode: decodeExpectedIssue({ id: "01AAAA", displayId: "ISSUE-2" }),
    fetch: async () => json200(wrongIssue, { ETag: '"issue-etag-2"' }),
    EventSource: FakeEventSource,
    clock: () => clockTimers.now,
    timers: clockTimers.timers,
    random: () => 0.5,
    document: doc,
    window: win,
  });

  const es = FakeEventSource.instances[0]!;
  es.readyState = 1;
  es.dispatch("open");
  await flushMicrotasks();

  expect(controller.data.Issue.ID).toBe("01AAAA");
  expect(controller.etag).toBe('"issue-etag-1"');
  expect(controller.lastSuccess).toBeNull();
  expect(controller.status).toBe("stale");
  expect(clockTimers.activeTimers()).toHaveLength(1);
  controller.dispose();
});

test("304 validation rejects missing prior validator and mismatched headers", async () => {
  // 304 without prior strong validator
  const hNoETag = createHarness({
    initialETag: null,
    responses: [{ status: 304, ok: false, headers: makeHeaders({}) }],
  });
  FakeEventSource.instances[0]!.dispatch("open");
  await flushMicrotasks();
  expect(hNoETag.controller.status).toBe("stale");
  expect(hNoETag.controller.lastSuccess).toBeNull();
  expect(hNoETag.controller.etag).toBeNull();
  expect(hNoETag.clockTimers.activeTimers()).toHaveLength(1);
  hNoETag.controller.dispose();

  // 304 with mismatched ETag, weak ETag, mismatched X-Board-ETag, then valid omitted-header 304
  const h = createHarness({
    initialETag: '"etag-old"',
    responses: [
      { status: 304, ok: false, headers: makeHeaders({ ETag: '"etag-other"' }) },
      { status: 304, ok: false, headers: makeHeaders({ ETag: 'W/"etag-old"' }) },
      { status: 304, ok: false, headers: makeHeaders({ ETag: '"etag-old"', "X-Board-ETag": '"etag-other"' }) },
      { status: 304, ok: false, headers: makeHeaders({}) },
    ],
  });
  const es = FakeEventSource.instances[0]!;
  es.readyState = 1;
  es.dispatch("open");
  await flushMicrotasks();
  expect(h.controller.status).toBe("stale");
  expect(h.controller.lastSuccess).toBeNull();

  h.clockTimers.fireNext();
  await flushMicrotasks();
  expect(h.controller.status).toBe("stale");
  expect(h.controller.etag).toBe('"etag-old"');

  h.clockTimers.fireNext();
  await flushMicrotasks();
  expect(h.controller.status).toBe("stale");
  expect(h.controller.etag).toBe('"etag-old"');

  h.clockTimers.fireNext();
  await flushMicrotasks();
  expect(h.controller.status).toBe("live");
  expect(h.controller.etag).toBe('"etag-old"');
  expect(h.controller.lastSuccess).not.toBeNull();
  expect(h.clockTimers.activeTimers()).toHaveLength(0);
  h.controller.dispose();
});

test("failed catch-up under healthy SSE retries with backoff and recovers to live", async () => {
  const h = createHarness({
    initialETag: '"etag-1"',
    random: () => 0.5,
    responses: [
      { status: 503, ok: false, headers: makeHeaders({}) },
      json200(makeBoard("ok"), { ETag: '"etag-2"' }),
    ],
  });
  const es = FakeEventSource.instances[0]!;
  es.readyState = 1;
  es.dispatch("open");
  await flushMicrotasks();
  expect(h.controller.status).toBe("stale");
  expect(h.clockTimers.delays).toEqual([1000]);

  h.clockTimers.fireNext();
  await flushMicrotasks();
  expect(h.controller.status).toBe("live");
  expect(h.controller.data.marker).toBe("ok");
  expect(h.clockTimers.activeTimers()).toHaveLength(0);
  h.controller.dispose();
});

test("backoff doubles 1s->30s with 0.75-1.25 jitter capped at 30s and resets on success", async () => {
  const fail = (): ResponseLike => ({ status: 500, ok: false, headers: makeHeaders({}) });
  // r=1.0 -> factor 1.25, capped at 30000 final delay!
  const hHigh = createHarness({
    eventSource: null,
    random: () => 1,
    responses: [fail(), fail(), fail(), fail(), fail(), fail(), fail(), { status: 304, ok: false, headers: makeHeaders({ ETag: '"etag-1"' }) }, fail()],
  });
  await flushMicrotasks();
  for (let i = 0; i < 6; i += 1) {
    hHigh.clockTimers.fireNext();
    await flushMicrotasks();
  }
  expect(hHigh.clockTimers.delays).toEqual([1250, 2500, 5000, 10000, 20000, 30000, 30000]);

  // Success resets delay back to 1s base and schedules 15s poll when SSE is absent.
  hHigh.clockTimers.fireNext();
  await flushMicrotasks();
  expect(hHigh.controller.status).toBe("polling");
  expect(hHigh.clockTimers.delays.at(-1)).toBe(15000);

  // Next failure starts back at base 1s * 1.25 = 1250.
  hHigh.clockTimers.fireNext();
  await flushMicrotasks();
  expect(hHigh.controller.status).toBe("stale");
  expect(hHigh.clockTimers.delays.at(-1)).toBe(1250);
  hHigh.controller.dispose();

  // r=0.0 -> factor 0.75
  const hLow = createHarness({
    eventSource: null,
    random: () => 0,
    responses: [fail(), fail(), fail()],
  });
  await flushMicrotasks();
  hLow.clockTimers.fireNext();
  await flushMicrotasks();
  expect(hLow.clockTimers.delays).toEqual([750, 1500]);
  hLow.controller.dispose();
});

test("board_error falls back to polling and recovery ready catches up to live", async () => {
  const h = createHarness({
    initialETag: '"etag-1"',
    responses: [
      { status: 304, ok: false, headers: makeHeaders({ ETag: '"etag-1"' }) },
      { status: 304, ok: false, headers: makeHeaders({ ETag: '"etag-1"' }) },
      { status: 304, ok: false, headers: makeHeaders({ ETag: '"etag-1"' }) },
    ],
  });
  const es = FakeEventSource.instances[0]!;
  es.readyState = 1;
  es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-1" }) });
  await flushMicrotasks();
  expect(h.controller.status).toBe("live");

  es.dispatch("board_error");
  expect(h.controller.status).toBe("stale");
  expect(h.clockTimers.activeTimers()).toHaveLength(1);

  // Fallback poll succeeds while stream is degraded -> polling (NOT live) at 15s.
  h.clockTimers.fireNext();
  await flushMicrotasks();
  expect(h.controller.status).toBe("polling");
  expect(h.clockTimers.delays.at(-1)).toBe(15000);

  // Recovery ready with same watermark still catches up and restores live.
  es.dispatch("ready", { data: JSON.stringify({ watermark: "wm-1" }) });
  await flushMicrotasks();
  expect(h.calls).toHaveLength(3);
  expect(h.controller.status).toBe("live");
  expect(h.clockTimers.activeTimers()).toHaveLength(0);
  h.controller.dispose();
});

test("native reconnect stays open; CLOSED EventSource reopens on retry", async () => {
  // Native reconnect (readyState = 0)
  const hNative = createHarness({
    initialETag: '"etag-1"',
    responses: [
      { status: 304, ok: false, headers: makeHeaders({ ETag: '"etag-1"' }) },
      { status: 304, ok: false, headers: makeHeaders({ ETag: '"etag-1"' }) },
    ],
  });
  const es1 = FakeEventSource.instances[0]!;
  es1.readyState = 0;
  es1.dispatch("error");
  expect(es1.closed).toBe(false);
  expect(hNative.clockTimers.activeTimers()).toHaveLength(1);
  // Repeated error does not duplicate timer.
  es1.dispatch("error");
  expect(hNative.clockTimers.activeTimers()).toHaveLength(1);
  hNative.clockTimers.fireNext();
  await flushMicrotasks();
  expect(hNative.controller.status).toBe("polling");
  es1.readyState = 1;
  es1.dispatch("open");
  await flushMicrotasks();
  expect(FakeEventSource.instances).toHaveLength(1);
  expect(hNative.controller.status).toBe("live");
  hNative.controller.dispose();

  // CLOSED EventSource (readyState = 2) closes and reopens on retry.
  const hClosed = createHarness({
    initialETag: '"etag-1"',
    responses: [
      { status: 304, ok: false, headers: makeHeaders({ ETag: '"etag-1"' }) },
      { status: 304, ok: false, headers: makeHeaders({ ETag: '"etag-1"' }) },
    ],
  });
  const closedES = FakeEventSource.instances[0]!;
  closedES.readyState = 2;
  closedES.dispatch("error");
  expect(closedES.closed).toBe(true);
  expect(FakeEventSource.instances).toHaveLength(1);

  hClosed.clockTimers.fireNext();
  await flushMicrotasks();
  expect(FakeEventSource.instances).toHaveLength(2);
  const reopenedES = FakeEventSource.instances[1]!;
  expect(reopenedES.closed).toBe(false);
  reopenedES.readyState = 1;
  reopenedES.dispatch("open");
  await flushMicrotasks();
  expect(hClosed.controller.status).toBe("live");
  hClosed.controller.dispose();
});

test("missing or throwing EventSource immediately syncs and polls every 15s", async () => {
  const hMissing = createHarness({
    eventSource: null,
    initialETag: '"etag-1"',
    responses: [
      { status: 304, ok: false, headers: makeHeaders({ ETag: '"etag-1"' }) },
      { status: 304, ok: false, headers: makeHeaders({ ETag: '"etag-1"' }) },
    ],
  });
  await flushMicrotasks();
  expect(hMissing.calls).toHaveLength(1);
  expect(hMissing.controller.status).toBe("polling");
  expect(hMissing.clockTimers.delays).toEqual([15000]);
  hMissing.controller.dispose();

  class ThrowingES implements EventSourceLike {
    readyState = 2;
    constructor() {
      throw new Error("blocked");
    }
    addEventListener(): void {}
    close(): void {}
  }
  const hThrow = createHarness({
    eventSource: ThrowingES as unknown as typeof FakeEventSource,
    initialETag: '"etag-1"',
    responses: [{ status: 304, ok: false, headers: makeHeaders({ ETag: '"etag-1"' }) }],
  });
  await flushMicrotasks();
  expect(hThrow.calls).toHaveLength(1);
  expect(hThrow.controller.status).toBe("polling");
  expect(hThrow.clockTimers.delays).toEqual([15000]);
  hThrow.controller.dispose();
});

test("default window timers and fetch are bound to window", async () => {
  const win = new FakeWindow();
  const doc = new FakeDocument();
  let setTimeoutBound = false;
  let clearTimeoutBound = false;
  let fetchBound = false;
  let handle = 0;

  win.setTimeout = function (this: unknown, _fn: TimerHandler, _delay?: number) {
    if (this !== win) {
      throw new TypeError("Illegal invocation");
    }
    setTimeoutBound = true;
    handle += 1;
    return handle as unknown as ReturnType<typeof setTimeout>;
  } as unknown as typeof globalThis.setTimeout;
  win.clearTimeout = function (this: unknown) {
    if (this !== win) {
      throw new TypeError("Illegal invocation");
    }
    clearTimeoutBound = true;
  } as unknown as typeof globalThis.clearTimeout;
  win.fetch = async function (this: unknown) {
    if (this !== win) {
      throw new TypeError("Illegal invocation");
    }
    fetchBound = true;
    return {
      status: 304,
      ok: false,
      headers: makeHeaders({ ETag: '"etag-1"' }),
    } as unknown as Response;
  } as unknown as typeof globalThis.fetch;

  const controller = createLiveController<BoardDTO>({
    path: BOARD_RESOURCE_PATH,
    initial: makeBoard("bound"),
    etag: '"etag-1"',
    decode: decodeBoard,
    EventSource: null,
    window: win,
    document: doc,
  });

  await flushMicrotasks();
  controller.dispose();
  expect(fetchBound).toBe(true);
  expect(setTimeoutBound).toBe(true);
  expect(clearTimeoutBound).toBe(true);
});

test("hidden/pagehide pause, abort, invalidate generation; visible/pageshow restart once", async () => {
  let resolveStale!: (resp: ResponseLike) => void;
  const stalePromise = new Promise<ResponseLike>((r) => {
    resolveStale = r;
  });

  const h = createHarness({
    initialETag: '"etag-1"',
    responses: [
      stalePromise,
      json200(makeBoard("after-resume"), { ETag: '"etag-2"' }),
    ],
  });
  const firstES = FakeEventSource.instances[0]!;
  firstES.readyState = 1;
  firstES.dispatch("open");
  await flushMicrotasks();
  expect(h.calls).toHaveLength(1);
  const firstSignal = h.calls[0]!.signal!;
  expect(firstSignal.aborted).toBe(false);

  // Initial pageshow while already visible must not restart.
  h.win.dispatch("pageshow");
  expect(FakeEventSource.instances).toHaveLength(1);

  h.doc.visibilityState = "hidden";
  h.doc.dispatch("visibilitychange");
  expect(firstES.closed).toBe(true);
  expect(firstSignal.aborted).toBe(true);
  expect(h.clockTimers.activeTimers()).toHaveLength(0);

  // Late response and late stream events must be ignored.
  resolveStale(json200(makeBoard("stale-late"), { ETag: '"etag-late"' }));
  firstES.dispatch("board_changed", { data: JSON.stringify({ watermark: "wm-late" }) });
  await flushMicrotasks();
  expect(h.controller.data.marker).toBe("initial");
  expect(h.controller.etag).toBe('"etag-1"');

  // Both visibilitychange(visible) and pageshow restart exactly once.
  h.doc.visibilityState = "visible";
  h.doc.dispatch("visibilitychange");
  h.win.dispatch("pageshow");
  expect(FakeEventSource.instances).toHaveLength(2);
  const secondES = FakeEventSource.instances[1]!;
  secondES.readyState = 1;
  secondES.dispatch("open");
  await flushMicrotasks();
  expect(h.calls).toHaveLength(2);
  expect(h.controller.data.marker).toBe("after-resume");
  expect(h.controller.status).toBe("live");

  // pagehide also pauses and closes stream.
  h.win.dispatch("pagehide");
  expect(secondES.closed).toBe(true);
  h.controller.dispose();
});

test("vanished issue 404 enters unavailable without hot loop; dispose ignores late responses and removes listeners", async () => {
  // 404 on issue resource
  FakeEventSource.instances = [];
  const doc = new FakeDocument();
  const win = new FakeWindow();
  const clockTimers = createFakeTimers();
  let fetchCount = 0;

  const issueCtrl = createLiveController<IssueDTO>({
    path: issueResourcePath("ISSUE-404"),
    initial: makeIssue("01XXXX", "ISSUE-404", "Existed"),
    etag: '"issue-etag-1"',
    decode: decodeExpectedIssue("ISSUE-404"),
    fetch: async () => {
      fetchCount += 1;
      return { status: 404, ok: false, headers: makeHeaders({}) };
    },
    EventSource: FakeEventSource,
    clock: () => clockTimers.now,
    timers: clockTimers.timers,
    document: doc,
    window: win,
  });

  const es = FakeEventSource.instances[0]!;
  es.readyState = 1;
  es.dispatch("open");
  await flushMicrotasks();
  expect(issueCtrl.status).toBe("unavailable");
  expect(issueCtrl.data.Issue.Title).toBe("Existed");
  expect(es.closed).toBe(true);
  expect(clockTimers.activeTimers()).toHaveLength(0);
  expect(fetchCount).toBe(1);

  // Visibility cycle must not hot-loop unavailable resource.
  doc.visibilityState = "hidden";
  doc.dispatch("visibilitychange");
  doc.visibilityState = "visible";
  doc.dispatch("visibilitychange");
  await flushMicrotasks();
  expect(fetchCount).toBe(1);
  expect(issueCtrl.status).toBe("unavailable");
  issueCtrl.dispose();

  // Late response after dispose is ignored and all listeners are removed.
  let resolveLate!: (resp: ResponseLike) => void;
  const late = new Promise<ResponseLike>((r) => {
    resolveLate = r;
  });
  const h = createHarness({ initialETag: '"etag-1"', responses: [late] });
  const lateES = FakeEventSource.instances[0]!;
  expect(h.doc.listenerCount()).toBeGreaterThan(0);
  expect(h.win.listenerCount()).toBeGreaterThan(0);
  expect(lateES.listenerCount()).toBeGreaterThan(0);

  lateES.readyState = 1;
  lateES.dispatch("open");
  await flushMicrotasks();
  const signal = h.calls[0]!.signal!;
  h.controller.dispose();

  expect(signal.aborted).toBe(true);
  expect(lateES.closed).toBe(true);
  expect(h.doc.listenerCount()).toBe(0);
  expect(h.win.listenerCount()).toBe(0);
  expect(lateES.listenerCount()).toBe(0);

  resolveLate(json200(makeBoard("after-dispose"), { ETag: '"etag-disposed"' }));
  await flushMicrotasks();
  expect(h.controller.data.marker).toBe("initial");
  expect(h.controller.etag).toBe('"etag-1"');
});

test("rejects search routes and validates strong ETag & bootstrap helpers", () => {
  expect(isStrongETag('"abc"')).toBe(true);
  expect(isStrongETag('""')).toBe(false);
  expect(isStrongETag('W/"abc"')).toBe(false);
  expect(isStrongETag("abc")).toBe(false);
  expect(issueResourcePath("ISSUE-2 / x")).toBe("/api/issues/ISSUE-2%20%2F%20x");

  for (const badPath of ["/search", "/search?q=x", "/api/search", "/api/search?q=x"]) {
    expect(() =>
      createLiveController({
        path: badPath,
        initial: makeBoard("x"),
        etag: null,
        decode: decodeBoard,
        autoStart: false,
      }),
    ).toThrow(/search/i);
  }

  const boardSeed = { v: 1 as const, page: "board" as const, etag: '"etag-b"', data: makeBoard("b") };
  expect(resourceConfigFromBootstrap(boardSeed).path).toBe("/api/board");

  const issueSeed = {
    v: 1 as const,
    page: "issue" as const,
    etag: '"etag-i"',
    data: makeIssue("01ZZZZ", "ISSUE-2", "Title"),
  };
  expect(resourceConfigFromBootstrap(issueSeed).path).toBe("/api/issues/ISSUE-2");
});

// ---------------------------------------------------------------------------
// Part B — Real browser SSE recovery & Vue lifecycle tests
// ---------------------------------------------------------------------------

let cachedBundle: string | null = null;
async function buildLiveTestBundle(): Promise<string> {
  if (cachedBundle) {
    return cachedBundle;
  }
  const virtualId = path.join(uiRoot, "__virtual_live_test_entry__.ts");
  const result = await viteBuild({
    configFile: false,
    root: uiRoot,
    logLevel: "silent",
    define: {
      "process.env.NODE_ENV": JSON.stringify("production"),
    },
    plugins: [
      {
        name: "virtual-live-test-entry",
        resolveId(id) {
          if (id === virtualId) return virtualId;
          return null;
        },
        load(id) {
          if (id === virtualId) {
            return `
              import { createApp, h } from "vue";
              import { decodeBoard, decodeIssue } from "./src/api/decoders.ts";
              import {
                createLiveController,
                decodeExpectedIssue,
                issueResourcePath,
                useLiveResource,
              } from "./src/composables/useLiveResource.ts";
              window.__liveTestAPI = {
                createApp,
                h,
                decodeBoard,
                decodeIssue,
                createLiveController,
                decodeExpectedIssue,
                issueResourcePath,
                useLiveResource,
              };
            `;
          }
          return null;
        },
      },
    ],
    build: {
      write: false,
      target: "es2022",
      sourcemap: false,
      minify: false,
      lib: {
        entry: virtualId,
        name: "LiveTestBundle",
        formats: ["iife"],
        fileName: () => "live-test.js",
      },
      rollupOptions: {
        output: { inlineDynamicImports: true },
      },
    },
  });

  const outputs = Array.isArray(result) ? result : [result];
  const first = outputs[0];
  if (!first || !("output" in first)) {
    throw new Error("vite.build did not return RollupOutput");
  }
  const chunk = first.output.find((item) => item.type === "chunk");
  if (!chunk || chunk.type !== "chunk") {
    throw new Error("vite.build output missing JS chunk");
  }
  cachedBundle = chunk.code;
  return cachedBundle;
}

test("browser SSE recovery via real /api/events, conditional /api/board, and context.setOffline", async ({
  binary,
  browser,
}) => {
  const bundle = await buildLiveTestBundle();
  const fixture = await BoardFixture.create(binary, "seeded");
  const context = await browser.newContext();
  const page = await context.newPage();

  const boardStatuses: number[] = [];
  page.on("response", (resp) => {
    if (new URL(resp.url()).pathname === "/api/board") {
      boardStatuses.push(resp.status());
    }
  });

  try {
    await page.route(`${fixture.url}/__live-test`, async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "text/html; charset=utf-8",
        body: '<!doctype html><html><body><div id="mount"></div></body></html>',
      });
    });
    await page.goto(`${fixture.url}/__live-test`);
    await page.addScriptTag({ content: bundle });

    // Mount Vue component using useLiveResource seeded from real GET /api/board.
    await page.evaluate(async () => {
      const api = (window as any).__liveTestAPI;
      const resp = await fetch("/api/board", { cache: "no-store" });
      const etag = resp.headers.get("ETag");
      const initial = api.decodeBoard(await resp.json());
      const app = api.createApp({
        setup() {
          const live = api.useLiveResource({
            path: "/api/board",
            initial,
            etag,
            decode: api.decodeBoard,
          });
          (window as any).__boardLive = live;
          return () =>
            api.h("div", { id: "board-state" }, [
              api.h("span", { id: "status" }, live.status.value),
              api.h(
                "span",
                { id: "title" },
                live.data.value.active_attempts.find((a: any) => a.issue_display_id === "ISSUE-2")?.issue_title ?? "",
              ),
              api.h("span", { id: "last-success" }, live.lastSuccess.value?.toISOString() ?? ""),
            ]);
        },
      });
      app.mount("#mount");
      (window as any).__boardApp = app;
    });

    await expect(page.locator("#status")).toHaveText("live");
    await expect(page.locator("#last-success")).not.toHaveText("");
    // Initial seed was 200; catch-up should be 304.
    expect(boardStatuses.slice(0, 2)).toEqual([200, 304]);

    // Real mutation triggers board_changed -> conditional GET 200 -> reactive DOM update.
    await fixture.call("update_issue", {
      issue_id: "ISSUE-2",
      expected_version: 1,
      changes: { title: "Live updated title 1" },
    });
    await expect(page.locator("#title")).toHaveText("Live updated title 1", { timeout: 10_000 });
    expect(boardStatuses).toContain(200);

    const lastSuccessBeforeOffline = await page.locator("#last-success").textContent();

    // Simulate stream loss with context.setOffline(true).
    await context.setOffline(true);
    await fixture.call("update_issue", {
      issue_id: "ISSUE-2",
      expected_version: 2,
      changes: { title: "Offline updated title 2" },
    });

    // Wait for EventSource error/stale transition while preserving last good data.
    await expect(page.locator("#status")).toHaveText("stale", { timeout: 15_000 });
    await expect(page.locator("#title")).toHaveText("Live updated title 1");
    await expect(page.locator("#last-success")).toHaveText(lastSuccessBeforeOffline!);

    // Restore network and verify stream recovery + catch-up with offline mutation.
    await context.setOffline(false);
    await expect(page.locator("#title")).toHaveText("Offline updated title 2", { timeout: 20_000 });
    await expect(page.locator("#status")).toHaveText("live", { timeout: 20_000 });
    const lastSuccessAfterRecovery = await page.locator("#last-success").textContent();
    expect(lastSuccessAfterRecovery).not.toBe(lastSuccessBeforeOffline);

    // Unmount disposes cleanly; further mutations trigger no /api/board requests.
    const countBeforeUnmount = boardStatuses.length;
    await page.evaluate(() => (window as any).__boardApp.unmount());
    await fixture.call("update_issue", {
      issue_id: "ISSUE-2",
      expected_version: 3,
      changes: { title: "After unmount title" },
    });
    await page.waitForTimeout(1500);
    expect(boardStatuses.length).toBe(countBeforeUnmount);
  } finally {
    await context.close();
    await fixture.close();
  }
});

test("browser issue-scoped refresh isolates unrelated 304s and handles vanished 404 issue", async ({
  binary,
  browser,
}) => {
  const bundle = await buildLiveTestBundle();
  const fixture = await BoardFixture.create(binary, "seeded");
  const context = await browser.newContext();
  const page = await context.newPage();

  const issue2Statuses: number[] = [];
  const missingStatuses: number[] = [];
  page.on("response", (resp) => {
    const pathname = new URL(resp.url()).pathname;
    if (pathname === "/api/issues/ISSUE-2") {
      issue2Statuses.push(resp.status());
    }
    if (pathname === "/api/issues/ISSUE-999999") {
      missingStatuses.push(resp.status());
    }
  });

  try {
    await page.route(`${fixture.url}/__live-test`, async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "text/html; charset=utf-8",
        body: '<!doctype html><html><body><div id="mount"></div><div id="missing"></div></body></html>',
      });
    });
    await page.goto(`${fixture.url}/__live-test`);
    await page.addScriptTag({ content: bundle });

    await page.evaluate(async () => {
      const api = (window as any).__liveTestAPI;
      const resp = await fetch("/api/issues/ISSUE-2", { cache: "no-store" });
      const etag = resp.headers.get("ETag");
      const initial = api.decodeIssue(await resp.json());
      const app = api.createApp({
        setup() {
          const live = api.useLiveResource({
            path: api.issueResourcePath("ISSUE-2"),
            initial,
            etag,
            decode: api.decodeExpectedIssue({ id: initial.Issue.ID, displayId: "ISSUE-2" }),
          });
          return () =>
            api.h("div", [
              api.h("span", { id: "issue-status" }, live.status.value),
              api.h("span", { id: "issue-title" }, live.data.value.Issue.Title),
            ]);
        },
      });
      app.mount("#mount");
      (window as any).__issueApp = app;
    });

    await expect(page.locator("#issue-status")).toHaveText("live");
    expect(issue2Statuses.slice(0, 2)).toEqual([200, 304]);

    // Unrelated update (ISSUE-6 has no parent or relation to ISSUE-2) triggers SSE board_changed, but /api/issues/ISSUE-2 gets 304.
    const countBeforeUnrelated = issue2Statuses.length;
    await fixture.call("update_issue", {
      issue_id: "ISSUE-6",
      expected_version: 1,
      changes: { title: "Unrelated change" },
    });
    await expect.poll(() => issue2Statuses.length, { timeout: 10_000 }).toBeGreaterThan(countBeforeUnrelated);
    expect(issue2Statuses.slice(countBeforeUnrelated).every((code) => code === 304)).toBe(true);

    // Updating ISSUE-2 yields 200 and updates reactive state.
    await fixture.call("update_issue", {
      issue_id: "ISSUE-2",
      expected_version: 1,
      changes: { title: "ISSUE-2 updated directly" },
    });
    await expect(page.locator("#issue-title")).toHaveText("ISSUE-2 updated directly", { timeout: 10_000 });
    expect(issue2Statuses).toContain(200);

    // Vanished issue 404 enters unavailable without hot loop.
    await page.evaluate(async () => {
      const api = (window as any).__liveTestAPI;
      const app = api.createApp({
        setup() {
          const live = api.useLiveResource({
            path: api.issueResourcePath("ISSUE-999999"),
            initial: {},
            etag: null,
            decode: api.decodeExpectedIssue("ISSUE-999999"),
          });
          return () => api.h("span", { id: "missing-status" }, live.status.value);
        },
      });
      app.mount("#missing");
      (window as any).__missingApp = app;
    });
    await expect(page.locator("#missing-status")).toHaveText("unavailable", { timeout: 10_000 });
    await page.waitForTimeout(1500);
    expect(missingStatuses).toEqual([404]);

    await page.evaluate(() => {
      (window as any).__issueApp.unmount();
      (window as any).__missingApp.unmount();
    });
  } finally {
    await context.close();
    await fixture.close();
  }
});

test("board return context sanitizes paths, persists across reads without 60s expiry, and supports legacy wrapper", () => {
  expect(normalizeSafeBoardPath("/")).toBe("/");
  expect(normalizeSafeBoardPath("/#issues")).toBe("/#issues");
  expect(
    normalizeSafeBoardPath("/#issues?effective_status=done&include_archived=true"),
  ).toBe("/#issues?effective_status=done&include_archived=true");
  expect(normalizeSafeBoardPath("/#graph?focus=ISSUE-2")).toBe(
    "/#graph?focus=ISSUE-2",
  );
  expect(normalizeSafeBoardPath("/search?q=payment&entity_type=issue")).toBe(
    "/search?q=payment&entity_type=issue",
  );

  for (const unsafe of [
    "",
    "//evil.example/search?q=x",
    "https://evil.example/search",
    "javascript:alert(1)",
    "/search/../issues/ISSUE-1",
    "/other/path",
    "/search?q=x#hash",
    "/?unexpected=1#issues",
    "/\nsearch",
  ]) {
    expect(normalizeSafeBoardPath(unsafe), unsafe).toBeNull();
  }

  expect(returnLabelForBoardPath("/search?q=x")).toBe("Back to search");
  expect(returnLabelForBoardPath("/#issues?effective_status=done")).toBe(
    "Back to issues",
  );
  expect(returnLabelForBoardPath("/#graph?focus=ISSUE-1")).toBe("Back to graph");
  expect(returnLabelForBoardPath("/")).toBe("Overview");

  const store = new Map<string, string>();
  const originalWindow = (globalThis as { window?: unknown }).window;
  Object.defineProperty(globalThis, "window", {
    configurable: true,
    value: {
      sessionStorage: {
        getItem: (key: string) => store.get(key) ?? null,
        setItem: (key: string, value: string) => {
          store.set(key, value);
        },
        removeItem: (key: string) => {
          store.delete(key);
        },
      },
    },
  });
  try {
    saveBoardReturnContext(
      ["01J00000000000000000000002", "ISSUE-2"],
      "/#issues?effective_status=done",
    );
    expect(store.has(RETURN_CONTEXT_KEY)).toBe(true);
    expect(readBoardReturnContext(["issue-2"])).toEqual({
      targetIds: ["01J00000000000000000000002", "ISSUE-2"],
      label: "Back to issues",
      path: "/#issues?effective_status=done",
    });
    // Remains readable on reload and does not match unrelated issue.
    expect(readBoardReturnContext(["01J00000000000000000000002"])?.label).toBe(
      "Back to issues",
    );
    expect(readBoardReturnContext(["ISSUE-9"])).toBeNull();

    saveSearchReturnMarker("ISSUE-4", "/search?q=webhook");
    expect(readBoardReturnContext(["ISSUE-4"])).toEqual({
      targetIds: ["ISSUE-4"],
      label: "Back to search",
      path: "/search?q=webhook",
    });
  } finally {
    if (originalWindow === undefined) {
      delete (globalThis as { window?: unknown }).window;
    } else {
      Object.defineProperty(globalThis, "window", {
        configurable: true,
        value: originalWindow,
      });
    }
  }
});
