import { readFile } from "node:fs/promises";
import path from "node:path";
import { BoardFixture, expect, root, test } from "./fixtures.js";
import {
  applyNodePositionOverrides,
  collectContainsDescendants,
  computeGraphLayers,
  FULL_BOX_HEIGHT,
  FULL_BOX_WIDTH,
  FULL_PADDING,
  layoutFullGraph,
  routeCoordinateEdge,
  type GraphEdgeInput,
  type GraphNodeInput,
  type PositionedNode,
} from "../src/graph/layout.ts";
import { renderMermaid } from "../src/graph/mermaid.ts";
import { parseGraphHash, buildGraphHash } from "../src/graph/focus.ts";
import { normalizeSafeBoardPath } from "../src/composables/useSavedViews.ts";
import {
  clearGraphPositions,
  graphPositionsStorageKey,
  loadGraphPositions,
  normalizeGraphPositionScopeKey,
  saveGraphPositions,
  type StorageLike,
} from "../src/graph/positions.ts";

function countCrossingsBetweenLayers(
  nodes: { id: string; y: number; layer: number }[],
  edges: GraphEdgeInput[],
  leftLayer: number,
  rightLayer: number,
): number {
  const byId = new Map(nodes.map((n) => [n.id, n]));
  const cross = edges.filter((e) => {
    const s = byId.get(e.source_issue_id);
    const t = byId.get(e.target_issue_id);
    return s && t && s.layer === leftLayer && t.layer === rightLayer;
  });
  let crossings = 0;
  for (let i = 0; i < cross.length; i += 1) {
    for (let j = i + 1; j < cross.length; j += 1) {
      const a = cross[i]!;
      const b = cross[j]!;
      const sy1 = byId.get(a.source_issue_id)!.y;
      const ty1 = byId.get(a.target_issue_id)!.y;
      const sy2 = byId.get(b.source_issue_id)!.y;
      const ty2 = byId.get(b.target_issue_id)!.y;
      if ((sy1 - sy2) * (ty1 - ty2) < 0) crossings += 1;
    }
  }
  return crossings;
}

test("barycenter ordering clusters epic children, reduces crossings deterministically, and stays <16ms for 500 nodes", () => {
  const epicNodes: GraphNodeInput[] = [
    { id: "e1", displayId: "ISSUE-1", title: "Epic 1", effectiveStatus: "open", type: "epic" },
    { id: "e2", displayId: "ISSUE-2", title: "Epic 2", effectiveStatus: "open", type: "epic" },
    { id: "c2a", displayId: "ISSUE-3", title: "E2 child A", effectiveStatus: "ready", type: "task" },
    { id: "c1a", displayId: "ISSUE-4", title: "E1 child A", effectiveStatus: "ready", type: "task" },
    { id: "c2b", displayId: "ISSUE-5", title: "E2 child B", effectiveStatus: "ready", type: "task" },
    { id: "c1b", displayId: "ISSUE-6", title: "E1 child B", effectiveStatus: "ready", type: "task" },
  ];
  const epicEdges: GraphEdgeInput[] = [
    { source_issue_id: "e1", target_issue_id: "c1a", type: "contains" },
    { source_issue_id: "e1", target_issue_id: "c1b", type: "contains" },
    { source_issue_id: "e2", target_issue_id: "c2a", type: "contains" },
    { source_issue_id: "e2", target_issue_id: "c2b", type: "contains" },
  ];
  const laid = layoutFullGraph(epicNodes, epicEdges);
  expect(countCrossingsBetweenLayers(laid.nodes, epicEdges, 0, 1)).toBe(0);

  // Determinism check: repeated layout produces byte-identical coordinates.
  const laidAgain = layoutFullGraph(epicNodes, epicEdges);
  expect(laidAgain).toEqual(laid);

  // Backward + forward pass reduces blocks edge crossings to zero.
  const blockNodes: GraphNodeInput[] = [
    { id: "a", displayId: "ISSUE-1", title: "A", effectiveStatus: "ready" },
    { id: "b", displayId: "ISSUE-2", title: "B", effectiveStatus: "ready" },
    { id: "d", displayId: "ISSUE-4", title: "D", effectiveStatus: "blocked" },
    { id: "c", displayId: "ISSUE-3", title: "C", effectiveStatus: "blocked" },
    { id: "f", displayId: "ISSUE-6", title: "F", effectiveStatus: "blocked" },
    { id: "e", displayId: "ISSUE-5", title: "E", effectiveStatus: "blocked" },
  ];
  const blockEdges: GraphEdgeInput[] = [
    { source_issue_id: "a", target_issue_id: "c", type: "blocks" },
    { source_issue_id: "b", target_issue_id: "d", type: "blocks" },
    { source_issue_id: "c", target_issue_id: "e", type: "blocks" },
    { source_issue_id: "d", target_issue_id: "f", type: "blocks" },
  ];
  const blockLayout = layoutFullGraph(blockNodes, blockEdges);
  expect(countCrossingsBetweenLayers(blockLayout.nodes, blockEdges, 0, 1)).toBe(0);
  expect(countCrossingsBetweenLayers(blockLayout.nodes, blockEdges, 1, 2)).toBe(0);

  // 500-node layout stays under 16ms after JIT warmup.
  const largeNodes: GraphNodeInput[] = Array.from({ length: 500 }, (_, i) => ({
    id: `n-${i}`,
    displayId: `ISSUE-${i + 1}`,
    title: `Node ${i + 1}`,
    effectiveStatus: i % 3 === 0 ? "blocked" : "ready",
    type: i < 20 ? "epic" : "task",
  }));
  const largeEdges: GraphEdgeInput[] = [];
  for (let i = 20; i < 500; i += 1) {
    largeEdges.push({
      source_issue_id: largeNodes[i % 20]!.id,
      target_issue_id: largeNodes[i]!.id,
      type: "contains",
    });
    if (i >= 40 && i % 2 === 0) {
      largeEdges.push({
        source_issue_id: largeNodes[i - 20]!.id,
        target_issue_id: largeNodes[i]!.id,
        type: "blocks",
      });
    }
  }
  layoutFullGraph(largeNodes, largeEdges); // warmup
  const start = performance.now();
  const largeResult = layoutFullGraph(largeNodes, largeEdges);
  const elapsed = performance.now() - start;
  expect(largeResult.nodes).toHaveLength(500);
  expect(elapsed, `500-node layout took ${elapsed.toFixed(2)}ms`).toBeLessThan(16);
});

test("applyNodePositionOverrides preserves parity, re-routes 4 quadrants, clamps/expands bounds, and stays <16ms for 500 nodes", () => {
  const nodes: GraphNodeInput[] = [
    { id: "a", displayId: "ISSUE-1", title: "A", effectiveStatus: "ready" },
    { id: "b", displayId: "ISSUE-2", title: "B", effectiveStatus: "blocked" },
    { id: "c", displayId: "ISSUE-3", title: "C", effectiveStatus: "open" },
    { id: "d", displayId: "ISSUE-4", title: "D", effectiveStatus: "open" },
  ];
  const edges: GraphEdgeInput[] = [
    { source_issue_id: "a", target_issue_id: "b", type: "blocks" },
    { source_issue_id: "c", target_issue_id: "d", type: "related_to" },
  ];
  const base = layoutFullGraph(nodes, edges);
  const snapshot = structuredClone(base);

  // 1. Empty / no-op / unknown / non-finite overrides return base unchanged.
  expect(applyNodePositionOverrides(base, null)).toBe(base);
  expect(applyNodePositionOverrides(base, undefined)).toBe(base);
  expect(applyNodePositionOverrides(base, {})).toBe(base);
  expect(applyNodePositionOverrides(base, { a: { dx: 0, dy: 0 } })).toBe(base);
  expect(applyNodePositionOverrides(base, { unknown: { dx: 50, dy: 50 } })).toBe(base);
  expect(
    applyNodePositionOverrides(base, {
      a: { dx: Number.NaN, dy: Number.POSITIVE_INFINITY },
    }),
  ).toBe(base);
  expect(base).toEqual(snapshot);

  // 2. Pure immutability & selective edge reuse.
  const movedRight = applyNodePositionOverrides(base, { b: { dx: 120, dy: 40 } });
  expect(movedRight).not.toBe(base);
  expect(base).toEqual(snapshot);
  const untouchedEdgeBase = base.edges.find((e) => e.source_issue_id === "c")!;
  const untouchedEdgeNext = movedRight.edges.find((e) => e.source_issue_id === "c")!;
  expect(untouchedEdgeNext).toBe(untouchedEdgeBase);
  const movedEdgeBase = base.edges.find((e) => e.source_issue_id === "a")!;
  const movedEdgeNext = movedRight.edges.find((e) => e.source_issue_id === "a")!;
  expect(movedEdgeNext).not.toBe(movedEdgeBase);
  expect(movedEdgeNext.path).not.toBe(movedEdgeBase.path);

  // 3. 4-quadrant + overlapping routeCoordinateEdge geometry.
  const makeNode = (id: string, x: number, y: number): PositionedNode => ({
    id,
    displayId: id,
    title: id,
    effectiveStatus: "ready",
    x,
    y,
    width: FULL_BOX_WIDTH,
    height: FULL_BOX_HEIGHT,
    layer: 0,
    column: 0,
  });
  const parseEndpoints = (pathStr: string) => {
    const match = /^M (-?\d+(?:\.\d+)?) (-?\d+(?:\.\d+)?) C /.exec(pathStr);
    const endMatch = /, (-?\d+(?:\.\d+)?) (-?\d+(?:\.\d+)?)$/.exec(pathStr);
    expect(match, `invalid path: ${pathStr}`).not.toBeNull();
    expect(endMatch, `invalid path: ${pathStr}`).not.toBeNull();
    expect(pathStr).not.toContain("NaN");
    expect(pathStr).not.toContain("Infinity");
    return {
      sx: Number(match![1]),
      sy: Number(match![2]),
      tx: Number(endMatch![1]),
      ty: Number(endMatch![2]),
    };
  };

  const center = makeNode("src", 300, 200);
  // Right
  const rightGeom = routeCoordinateEdge(center, makeNode("tgt", 600, 200));
  expect(parseEndpoints(rightGeom.path)).toEqual({
    sx: 300 + FULL_BOX_WIDTH,
    sy: 200 + FULL_BOX_HEIGHT / 2,
    tx: 600,
    ty: 200 + FULL_BOX_HEIGHT / 2,
  });
  // Left (no overhead back-edge arc)
  const leftGeom = routeCoordinateEdge(center, makeNode("tgt", 40, 200));
  expect(parseEndpoints(leftGeom.path)).toEqual({
    sx: 300,
    sy: 200 + FULL_BOX_HEIGHT / 2,
    tx: 40 + FULL_BOX_WIDTH,
    ty: 200 + FULL_BOX_HEIGHT / 2,
  });
  // Below
  const belowGeom = routeCoordinateEdge(center, makeNode("tgt", 300, 360));
  expect(parseEndpoints(belowGeom.path)).toEqual({
    sx: 300 + FULL_BOX_WIDTH / 2,
    sy: 200 + FULL_BOX_HEIGHT,
    tx: 300 + FULL_BOX_WIDTH / 2,
    ty: 360,
  });
  // Above
  const aboveGeom = routeCoordinateEdge(center, makeNode("tgt", 300, 40));
  expect(parseEndpoints(aboveGeom.path)).toEqual({
    sx: 300 + FULL_BOX_WIDTH / 2,
    sy: 200,
    tx: 300 + FULL_BOX_WIDTH / 2,
    ty: 40 + FULL_BOX_HEIGHT,
  });
  // Overlapping boxes fallback (horizontal dominant & vertical dominant)
  const overlapH = routeCoordinateEdge(center, makeNode("tgt", 340, 210));
  expect(parseEndpoints(overlapH.path)).toEqual({
    sx: 300 + FULL_BOX_WIDTH,
    sy: 200 + FULL_BOX_HEIGHT / 2,
    tx: 340,
    ty: 210 + FULL_BOX_HEIGHT / 2,
  });
  const overlapV = routeCoordinateEdge(center, makeNode("tgt", 305, 230));
  expect(parseEndpoints(overlapV.path)).toEqual({
    sx: 300 + FULL_BOX_WIDTH / 2,
    sy: 200 + FULL_BOX_HEIGHT,
    tx: 305 + FULL_BOX_WIDTH / 2,
    ty: 230,
  });

  // 4. Minimum padding clamp & dynamic bounds expansion (never shrinks below base).
  const clamped = applyNodePositionOverrides(base, {
    a: { dx: -5000, dy: -5000 },
  });
  const clampedA = clamped.nodes.find((n) => n.id === "a")!;
  expect(clampedA.x).toBe(FULL_PADDING);
  expect(clampedA.y).toBe(FULL_PADDING);
  expect(clamped.width).toBeGreaterThanOrEqual(base.width);
  expect(clamped.height).toBeGreaterThanOrEqual(base.height);

  const expanded = applyNodePositionOverrides(base, {
    b: { dx: 900, dy: 700 },
  });
  const expandedB = expanded.nodes.find((n) => n.id === "b")!;
  expect(expanded.width).toBe(expandedB.x + expandedB.width + FULL_PADDING);
  expect(expanded.height).toBe(expandedB.y + expandedB.height + FULL_PADDING);

  // 5. 500-node frame performance (< 16ms, target < 2ms).
  const largeNodes: GraphNodeInput[] = Array.from({ length: 500 }, (_, i) => ({
    id: `n-${i}`,
    displayId: `ISSUE-${i + 1}`,
    title: `Node ${i + 1}`,
    effectiveStatus: i % 3 === 0 ? "blocked" : "ready",
    type: i < 20 ? "epic" : "task",
  }));
  const largeEdges: GraphEdgeInput[] = [];
  for (let i = 20; i < 500; i += 1) {
    largeEdges.push({
      source_issue_id: largeNodes[i % 20]!.id,
      target_issue_id: largeNodes[i]!.id,
      type: "contains",
    });
    if (i >= 40 && i % 2 === 0) {
      largeEdges.push({
        source_issue_id: largeNodes[i - 20]!.id,
        target_issue_id: largeNodes[i]!.id,
        type: "blocks",
      });
    }
  }
  const largeBase = layoutFullGraph(largeNodes, largeEdges);
  const dragOverrides = { [largeNodes[25]!.id]: { dx: 45, dy: -30 } };
  applyNodePositionOverrides(largeBase, dragOverrides); // warmup
  const start = performance.now();
  const largeMoved = applyNodePositionOverrides(largeBase, dragOverrides);
  const elapsed = performance.now() - start;
  expect(largeMoved.nodes).toHaveLength(500);
  expect(elapsed, `500-node override apply took ${elapsed.toFixed(2)}ms`).toBeLessThan(16);
});

test("graph position persistence normalizes scope keys, isolates projects, prunes unknown nodes, and handles corrupted/denied storage", () => {
  expect(normalizeGraphPositionScopeKey("")).toBe("all");
  expect(normalizeGraphPositionScopeKey(null)).toBe("all");
  expect(normalizeGraphPositionScopeKey("epic=issue-1&include_terminal=true")).toBe(
    "epic:ISSUE-1&terminal=1",
  );
  expect(normalizeGraphPositionScopeKey("issue=01abc")).toBe("issue:01ABC");
  expect(normalizeGraphPositionScopeKey("include_terminal=1&epic=ISSUE-1")).toBe(
    "epic:ISSUE-1&terminal=1",
  );
  expect(
    normalizeGraphPositionScopeKey(
      "root=issue-3&depth=2&relation_type=related_to&relation_type=blocks&include_hierarchy=false",
    ),
  ).toBe("root:ISSUE-3&depth=2&hierarchy=0&rel=blocks,related_to");

  const data = new Map<string, string>();
  const mockStorage: StorageLike = {
    getItem: (k) => data.get(k) ?? null,
    setItem: (k, v) => {
      data.set(k, v);
    },
    removeItem: (k) => {
      data.delete(k);
    },
  };

  expect(
    saveGraphPositions(
      "proj-a",
      "epic=issue-1",
      { n1: { dx: 120.456, dy: -40.2 }, n2: { dx: 0, dy: 0 } },
      mockStorage,
    ),
  ).toBe(true);
  expect(
    saveGraphPositions("proj-b", "epic=ISSUE-1", { n1: { dx: 15, dy: 25 } }, mockStorage),
  ).toBe(true);
  expect(loadGraphPositions("proj-a", "epic=ISSUE-1", undefined, mockStorage)).toEqual({
    n1: { dx: 120.46, dy: -40.2 },
  });
  expect(loadGraphPositions("proj-b", "epic=ISSUE-1", undefined, mockStorage)).toEqual({
    n1: { dx: 15, dy: 25 },
  });
  expect(loadGraphPositions("proj-a", "", undefined, mockStorage)).toEqual({});
  expect(
    loadGraphPositions("proj-a", "epic=ISSUE-1", new Set(["other"]), mockStorage),
  ).toEqual({});

  // Corrupted JSON and prototype pollution payload are safely ignored/sanitized.
  const key = graphPositionsStorageKey("proj-a", "all");
  data.set(key, "{not valid json");
  expect(loadGraphPositions("proj-a", "all", undefined, mockStorage)).toEqual({});
  data.set(
    key,
    '{"v":1,"positions":{"__proto__":{"dx":10,"dy":10},"bad":{"dx":"x","dy":1},"ok":{"dx":20,"dy":30}}}',
  );
  const loaded = loadGraphPositions("proj-a", "all", undefined, mockStorage);
  expect(loaded).toEqual({ ok: { dx: 20, dy: 30 } });
  expect(Object.prototype.hasOwnProperty.call(loaded, "__proto__")).toBe(false);

  // Clearing removes only the targeted entry.
  expect(clearGraphPositions("proj-a", "epic=ISSUE-1", mockStorage)).toBe(true);
  expect(loadGraphPositions("proj-a", "epic=ISSUE-1", undefined, mockStorage)).toEqual({});
  expect(loadGraphPositions("proj-b", "epic=ISSUE-1", undefined, mockStorage)).toEqual({
    n1: { dx: 15, dy: 25 },
  });

  // Throwing storage degrades cleanly without throwing.
  const throwingStorage: StorageLike = {
    getItem: () => {
      throw new Error("SecurityError");
    },
    setItem: () => {
      throw new Error("QuotaExceededError");
    },
    removeItem: () => {
      throw new Error("SecurityError");
    },
  };
  expect(loadGraphPositions("proj-a", "all", undefined, throwingStorage)).toEqual({});
  expect(
    saveGraphPositions("proj-a", "all", { n1: { dx: 10, dy: 10 } }, throwingStorage),
  ).toBe(false);
  expect(clearGraphPositions("proj-a", "all", throwingStorage)).toBe(false);
});

test("collectContainsDescendants traverses multi-level contains hierarchy safely and ignores other relations", () => {
  const nodes = [
    { id: "epic" },
    { id: "child" },
    { id: "grandchild" },
    { id: "other" },
    { id: "cycA" },
    { id: "cycB" },
  ];
  const edges: GraphEdgeInput[] = [
    { source_issue_id: "epic", target_issue_id: "child", type: "contains" },
    { source_issue_id: "child", target_issue_id: "grandchild", type: "contains" },
    { source_issue_id: "epic", target_issue_id: "other", type: "blocks" },
    { source_issue_id: "child", target_issue_id: "other", type: "related_to" },
    { source_issue_id: "cycA", target_issue_id: "cycB", type: "contains" },
    { source_issue_id: "cycB", target_issue_id: "cycA", type: "contains" },
  ];
  expect(collectContainsDescendants("epic", nodes, edges)).toEqual([
    "epic",
    "child",
    "grandchild",
  ]);
  expect(collectContainsDescendants("cycA", nodes, edges)).toEqual([
    "cycA",
    "cycB",
  ]);
  expect(collectContainsDescendants("missing", nodes, edges)).toEqual([]);
});

test("graph hash parsing and saved views normalize scoped graph params cleanly", () => {
  const parsed = parseGraphHash(
    "#graph?epic=ISSUE-1&depth=3&include_terminal=1&include_hierarchy=0&relation_type=blocks&relation_type=related_to&relation_type=bogus&focus=ISSUE-2",
  );
  expect(parsed).toEqual({
    focus: "ISSUE-2",
    epic: "ISSUE-1",
    root: null,
    depth: null, // omitted when epic is set
    includeTerminal: true,
    includeHierarchy: false,
    relationTypes: ["blocks", "related_to"],
  });
  expect(buildGraphHash(parsed)).toBe(
    "#graph?epic=ISSUE-1&include_terminal=true&include_hierarchy=false&relation_type=blocks&relation_type=related_to&focus=ISSUE-2",
  );
  expect(
    normalizeSafeBoardPath(
      "/#graph?root=issue-2&depth=2&include_terminal=1&include_hierarchy=0&relation_type=blocks&unknown=evil",
    ),
  ).toBe(
    "/#graph?root=ISSUE-2&depth=2&include_terminal=true&include_hierarchy=false&relation_type=blocks",
  );
});

test("TS layout and Mermaid match Go golden fixture byte-for-byte", async () => {
  const raw = await readFile(
    path.join(root, "internal/adapters/cli/testdata/board_graph.json"),
    "utf8",
  );
  const cases = JSON.parse(raw) as {
    name: string;
    nodes: { id: string; display_id: string; title: string; effective_status: string }[];
    edges: { source_issue_id: string; target_issue_id: string; type: string }[];
    expected_layers: Record<string, number>;
    expected_mermaid: string;
  }[];

  for (const tc of cases) {
    const normalizedNodes = tc.nodes.map((n) => ({
      id: n.id,
      displayId: n.display_id,
      title: n.title,
      effectiveStatus: n.effective_status,
    }));
    expect(computeGraphLayers(normalizedNodes, tc.edges), tc.name).toEqual(
      tc.expected_layers,
    );
    expect(renderMermaid(normalizedNodes, tc.edges), tc.name).toBe(
      tc.expected_mermaid,
    );
  }
});

test("real board serves preview on overview, full graph on /#graph with single SSE, zoom persistence, and issue graph", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  const sseRequests: string[] = [];
  const graphApiRequests: string[] = [];
  page.on("request", (req) => {
    const pathname = new URL(req.url()).pathname;
    if (pathname === "/api/events") {
      sseRequests.push(req.url());
    }
    if (pathname === "/api/graph") {
      graphApiRequests.push(req.url());
    }
  });
  try {
    // Overview shows up to 4-node preview while retained graph has 6.
    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");
    await expect(app.locator(".preview-numbers")).toContainText("4 of 6");
    await expect(app.locator('.graph-canvas[data-graph-mode="preview"] .graph-node-row')).toHaveCount(4);

    // Pure hash transition to /#graph keeps ONE SSE subscription and makes ZERO /api/graph requests.
    await app.getByRole("link", { name: "Open graph →" }).click();
    await expect(
      app.getByRole("heading", { name: "Planning graph", exact: true }),
    ).toBeVisible();
    await expect(app.locator(".graph-node-row")).toHaveCount(6);
    expect(sseRequests).toHaveLength(1);
    expect(graphApiRequests).toEqual([]);

    // Complete 4-type legend and Copy Mermaid button outside <summary>.
    await expect(app.locator("[data-graph-edge-legend]")).toContainText("Parent → child");
    await expect(app.locator("[data-graph-edge-legend]")).toContainText("Blocks");
    await expect(app.locator("[data-graph-edge-legend]")).toContainText("Related");
    await expect(app.locator("[data-graph-edge-legend]")).toContainText("Duplicates");
    const mermaidCard = app.locator(".mermaid-card");
    const copyMermaidBtn = app.getByRole("button", { name: "Copy Mermaid" });
    await page.evaluate(() => {
      (window as unknown as { __mermaidWrites: string[] }).__mermaidWrites = [];
      Object.defineProperty(navigator, "clipboard", {
        configurable: true,
        value: {
          writeText: async (text: string) => {
            (window as unknown as { __mermaidWrites: string[] }).__mermaidWrites.push(text);
          },
        },
      });
    });
    await expect(copyMermaidBtn).toBeVisible();
    await copyMermaidBtn.click();
    await expect.poll(() =>
      page.evaluate(() => (window as unknown as { __mermaidWrites: string[] }).__mermaidWrites.at(-1) ?? ""),
    ).toContain("graph TD");
    await expect(mermaidCard).not.toHaveAttribute("open", /.*/);

    // Verify arrow direction for A blocks B and contains.
    await expect(app.locator('path[data-edge-type="blocks"]')).toHaveAttribute(
      "marker-end",
      /url\(#arrow-blocks-/,
    );
    await expect(app.locator('path[data-edge-type="contains"]').first()).toHaveAttribute(
      "marker-end",
      /url\(#arrow-contains-/,
    );

    // Zoom, Mermaid disclosure (open and closed), and nonzero scroll persist
    // across confirmed live SSE refreshes.
    await page.setViewportSize({ width: 1280, height: 360 });
    await app.getByRole("button", { name: "Zoom in" }).click();
    await expect(app.locator(".zoom-readout")).toHaveText("125%");

    await mermaidCard.locator("summary").click();
    await expect(mermaidCard).toHaveAttribute("open", "");
    await expect(mermaidCard.locator("pre")).toContainText("graph TD");

    await page.evaluate(() => window.scrollTo(0, 120));
    const scrollBeforeOpen = await page.evaluate(() => window.scrollY);
    expect(scrollBeforeOpen).toBeGreaterThan(0);

    await fixture.call("update_issue", {
      issue_id: "ISSUE-2",
      expected_version: 1,
      changes: { title: "Hostile <script>window.__xss=1</script> title" },
    });
    await expect(
      app.locator('.graph-node-row[aria-label*="Hostile"]'),
    ).toBeAttached({ timeout: 10_000 });
    await expect(mermaidCard.locator("pre")).toContainText("graph TD");
    await expect(mermaidCard.locator("pre")).not.toContainText("window.__xss");
    await expect(app.locator(".zoom-readout")).toHaveText("125%");
    await expect(mermaidCard).toHaveAttribute("open", "");
    expect(await page.evaluate(() => (window as any).__xss ?? null)).toBeNull();
    const scrollAfterOpen = await page.evaluate(() => window.scrollY);
    expect(scrollAfterOpen).toBeGreaterThan(0);
    expect(Math.abs(scrollAfterOpen - scrollBeforeOpen)).toBeLessThanOrEqual(2);

    // Close Mermaid disclosure and confirm closed state + nonzero scroll persist.
    await mermaidCard.locator("summary").click();
    await expect(mermaidCard).not.toHaveAttribute("open", /.*/);
    await page.evaluate(() => window.scrollTo(0, 80));
    const scrollBeforeClosed = await page.evaluate(() => window.scrollY);
    expect(scrollBeforeClosed).toBeGreaterThan(0);

    await fixture.call("update_issue", {
      issue_id: "ISSUE-2",
      expected_version: 2,
      changes: { title: "Retained closed disclosure update" },
    });
    await expect(
      app.locator(
        '.graph-node-row[aria-label*="Retained closed disclosure update"]',
      ),
    ).toBeAttached({ timeout: 10_000 });
    await expect(mermaidCard).not.toHaveAttribute("open", /.*/);
    const scrollAfterClosed = await page.evaluate(() => window.scrollY);
    expect(scrollAfterClosed).toBeGreaterThan(0);
    expect(
      Math.abs(scrollAfterClosed - scrollBeforeClosed),
    ).toBeLessThanOrEqual(2);

    await page.setViewportSize({ width: 1280, height: 720 });
    expect(sseRequests).toHaveLength(1);

    // Back hash navigation keeps single SSE subscription.
    await page.goBack();
    await expect(app.getByRole("heading", { name: "Status board" })).toBeVisible();
    expect(sseRequests).toHaveLength(1);

    // Issue detail page renders typed Vue SVG graph.
    await page.goto(`${fixture.url}/issues/ISSUE-2`);
    await app.locator(".issue-side-col .board-panel-body > details > summary").last().click();
    await expect(app.locator('.graph-canvas[data-graph-mode="full"]')).toBeVisible();
    await app.locator(".graph-edge-details summary").click();
    await expect(app.locator(".graph-edge-list")).toContainText("blocks");
  } finally {
    await fixture.close();
  }
});

test("scoped /api/graph supports epic/root/depth/terminal/relation filters, ETag 304, errors, click-to-inspect, and pan/zoom", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "empty");
  const app = page.locator("#board-app");
  const graphResponses: { url: string; status: number; ifNoneMatch: string | undefined }[] = [];
  page.on("response", (resp) => {
    const reqUrl = new URL(resp.url());
    if (reqUrl.pathname === "/api/graph") {
      graphResponses.push({
        url: `${reqUrl.pathname}${reqUrl.search}`,
        status: resp.status(),
        ifNoneMatch: resp.request().headers()["if-none-match"],
      });
    }
  });

  try {
    await fixture.plan(
      [
        { ref: "e1", type: "epic", title: "Payments epic", status: "open", priority: "high" },
        { ref: "e2", type: "epic", title: "Auth epic", status: "open", priority: "medium" },
        { ref: "t1", type: "task", title: "Stripe client", status: "ready", priority: "critical", parent_ref: "e1" },
        { ref: "t2", type: "task", title: "Webhook handler", status: "ready", priority: "high", parent_ref: "e1" },
        { ref: "t3", type: "task", title: "Done migration", status: "done", priority: "low", parent_ref: "e1" },
        { ref: "t4", type: "task", title: "Token verifier", status: "ready", priority: "medium", parent_ref: "e2" },
      ],
      [
        { source_ref: "t1", target_ref: "t2", type: "blocks" },
        { source_ref: "t2", target_ref: "t4", type: "blocks" },
      ],
    );

    await page.goto(`${fixture.url}/#graph`);
    await expect(app.locator(".connection")).toHaveText("Live");
    await expect(app.locator(".graph-node-row")).toHaveCount(5);
    expect(graphResponses).toEqual([]);

    // Scope bar -> Epic mode hides Depth selector and scopes via GET /api/graph.
    const scopeBar = app.locator("[data-graph-scope-bar]");
    await scopeBar.getByLabel("Scope").selectOption("epic");
    await expect(scopeBar.getByLabel("Depth")).toHaveCount(0);
    await scopeBar.getByLabel("Known epic").selectOption("ISSUE-1");
    await expect(page).toHaveURL(/\/#graph\?epic=ISSUE-1$/);
    await expect(app.locator(".graph-node-row")).toHaveCount(3);
    await expect(app.locator("[data-graph-cross-boundary]")).toContainText("Incoming: 0 · Outgoing: 1");

    // Include done/cancelled brings in ISSUE-5.
    await scopeBar.getByLabel("Include done/cancelled").check();
    await expect(page).toHaveURL(/include_terminal=true/);
    await expect(app.locator(".graph-node-row")).toHaveCount(4);

    // Click-to-inspect pins inspector in #graph URL without navigating away; hover does not hijack.
    await app.locator('.graph-node-row[href="/issues/ISSUE-3"]').click();
    await expect(page).toHaveURL(/\/#graph\?.*epic=ISSUE-1.*include_terminal=true.*focus=ISSUE-3/);
    await expect(page).not.toHaveURL(/\/issues\//);
    const summary = app.locator("[data-graph-focus-summary]");
    await expect(summary).toContainText("Stripe client");
    await expect(summary).toContainText("critical");
    await expect(summary.getByRole("link", { name: "Open ISSUE-3 →" })).toHaveAttribute(
      "href",
      "/issues/ISSUE-3",
    );
    await app.locator('.graph-node-row[href="/issues/ISSUE-4"]').hover();
    await expect(summary).toContainText("Stripe client");

    // Revalidate on live mutation (unrelated auth task) yields conditional 304 for ISSUE-1 scope.
    await fixture.call("update_issue", {
      issue_id: "ISSUE-6",
      expected_version: 1,
      changes: { title: "Updated auth token verifier" },
    });
    await expect
      .poll(() =>
        graphResponses.some(
          (r) =>
            r.url.includes("epic=ISSUE-1") &&
            r.url.includes("include_terminal=true") &&
            Boolean(r.ifNoneMatch) &&
            r.status === 304,
        ),
      )
      .toBe(true);

    // Switch to Root issue mode -> Depth selector is visible & updates URL/graph.
    await scopeBar.getByLabel("Scope").selectOption("root");
    await expect(scopeBar.getByLabel("Depth")).toBeVisible();
    await scopeBar.getByLabel("Root issue ID").fill("ISSUE-3");
    await scopeBar.getByRole("button", { name: "Apply" }).click();
    await scopeBar.getByLabel("Depth").selectOption("1");
    await expect(page).toHaveURL(/\/#graph\?root=ISSUE-3&depth=1/);

    // Invalid scope target surfaces inline error without crashing.
    await page.goto(`${fixture.url}/#graph?epic=ISSUE-999`);
    await expect(app.locator("[data-graph-scope-error]")).toBeVisible();
    await app.locator("[data-graph-scope-error]").getByRole("button", { name: "Reset scope" }).click();
    await expect(page).toHaveURL(/\/#graph$/);
    await expect(app.locator(".graph-node-row")).toHaveCount(5);

    // Double-click on a selected node navigates directly to issue detail.
    const node3 = app.locator('.graph-node-row[href="/issues/ISSUE-3"]');
    await node3.click();
    await expect(page).toHaveURL(/\/#graph\?focus=ISSUE-3$/);
    await node3.dblclick();
    await expect(page).toHaveURL(`${fixture.url}/issues/ISSUE-3`);

    // Ctrl/Meta+click is not intercepted by GraphNode click-to-inspect handler.
    await page.goto(`${fixture.url}/#graph`);
    await page.evaluate(() => {
      (window as unknown as { __modClick?: { defaultPrevented: boolean; href: string | null } }).__modClick = undefined;
      document.addEventListener(
        "click",
        (event) => {
          if (!event.metaKey && !event.ctrlKey) return;
          const anchor = (event.target as Element | null)?.closest?.("a");
          (window as unknown as { __modClick?: { defaultPrevented: boolean; href: string | null } }).__modClick = {
            defaultPrevented: event.defaultPrevented,
            href: anchor?.getAttribute("href") ?? null,
          };
          event.preventDefault();
        },
        false,
      );
    });
    await app.locator('.graph-node-row[href="/issues/ISSUE-3"]').click({
      modifiers: [process.platform === "darwin" ? "Meta" : "Control"],
    });
    const modClick = await page.evaluate(
      () => (window as unknown as { __modClick?: { defaultPrevented: boolean; href: string | null } }).__modClick,
    );
    expect(modClick).toEqual({ defaultPrevented: false, href: "/issues/ISSUE-3" });
    await expect(page).toHaveURL(/\/#graph$/);

    // Drag-to-pan moves viewport scrollLeft without pinning node.
    await page.setViewportSize({ width: 390, height: 700 });
    await app.getByRole("button", { name: "Zoom in" }).click();
    await app.getByRole("button", { name: "Zoom in" }).click();
    const vp = app.locator(".graph-viewport");
    const box = await vp.boundingBox();
    expect(box).not.toBeNull();
    const beforeScroll = await vp.evaluate((el) => el.scrollLeft);
    await page.mouse.move(box!.x + box!.width - 30, box!.y + box!.height / 2);
    await page.mouse.down();
    await page.mouse.move(box!.x + 30, box!.y + box!.height / 2, { steps: 5 });
    await page.mouse.up();
    const afterScroll = await vp.evaluate((el) => el.scrollLeft);
    expect(afterScroll).toBeGreaterThanOrEqual(beforeScroll);
  } finally {
    await fixture.close();
  }
});

test("100-node real graph scrolls inside viewport without page overflow", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "100");
  const app = page.locator("#board-app");
  try {
    await page.setViewportSize({ width: 390, height: 900 });
    await page.goto(`${fixture.url}/#graph`);
    await expect(app.locator(".graph-node-row")).toHaveCount(100);
    expect(
      await page.evaluate(
        () => document.documentElement.scrollWidth <= innerWidth,
      ),
    ).toBe(true);
  } finally {
    await fixture.close();
  }
});

test("dragging graph cards updates edges live, survives SSE updates, prunes removed nodes, coexists with pan, and resets cleanly", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  try {
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto(`${fixture.url}/#graph`);
    await expect(app.locator(".graph-node-row")).toHaveCount(6);

    const resetBtn = app.locator("[data-graph-reset-layout]");
    await expect(resetBtn).toBeDisabled();

    const dragCard = async (href: string, dx: number, dy: number) => {
      const boxEl = app.locator(`.graph-node-row[href="${href}"] .node-box`);
      const bb = await boxEl.boundingBox();
      expect(bb).not.toBeNull();
      const sx = bb!.x + bb!.width / 2;
      const sy = bb!.y + bb!.height / 2;
      await page.mouse.move(sx, sy);
      await page.mouse.down();
      await page.mouse.move(sx + dx, sy + dy, { steps: 6 });
      await page.mouse.up();
    };

    const node2Box = app.locator('.graph-node-row[href="/issues/ISSUE-2"] .node-box');
    const blocksEdge = app.locator('path[data-edge-type="blocks"]').first();
    const initial2X = Number.parseFloat((await node2Box.getAttribute("x")) ?? "0");
    const initial2Y = Number.parseFloat((await node2Box.getAttribute("y")) ?? "0");
    const initialEdgeD = (await blocksEdge.getAttribute("d")) ?? "";

    // Drag ISSUE-2 -> moves card, re-routes blocks edge, keeps URL unchanged, enables Reset layout.
    await dragCard("/issues/ISSUE-2", 110, 70);
    const dragged2X = Number.parseFloat((await node2Box.getAttribute("x")) ?? "0");
    const dragged2Y = Number.parseFloat((await node2Box.getAttribute("y")) ?? "0");
    expect(Math.abs(dragged2X - (initial2X + 110))).toBeLessThanOrEqual(2);
    expect(Math.abs(dragged2Y - (initial2Y + 70))).toBeLessThanOrEqual(2);
    expect((await blocksEdge.getAttribute("d")) ?? "").not.toBe(initialEdgeD);
    await expect(page).toHaveURL(`${fixture.url}/#graph`);
    await expect(resetBtn).toBeEnabled();

    // Live SSE update preserves dragged coordinates for retained node.
    await fixture.call("update_issue", {
      issue_id: "ISSUE-2",
      expected_version: 1,
      changes: { title: "Dragged card after SSE" },
    });
    await expect(
      app.locator('.graph-node-row[aria-label*="Dragged card after SSE"]'),
    ).toBeAttached({ timeout: 10_000 });
    expect(
      Math.abs(
        Number.parseFloat((await node2Box.getAttribute("x")) ?? "0") - dragged2X,
      ),
    ).toBeLessThanOrEqual(1);
    expect(
      Math.abs(
        Number.parseFloat((await node2Box.getAttribute("y")) ?? "0") - dragged2Y,
      ),
    ).toBeLessThanOrEqual(1);

    // Reset layout restores exact initial coordinates and disables button.
    await resetBtn.click();
    expect(Number.parseFloat((await node2Box.getAttribute("x")) ?? "0")).toBe(initial2X);
    expect(Number.parseFloat((await node2Box.getAttribute("y")) ?? "0")).toBe(initial2Y);
    await expect(resetBtn).toBeDisabled();

    // Removed node after live SSE mutation prunes stale override cleanly.
    await dragCard("/issues/ISSUE-5", 80, 40);
    await expect(resetBtn).toBeEnabled();
    const claim5 = await fixture.call("claim_issue", {
      issue_id: "ISSUE-5",
      lease_seconds: 300,
    });
    await fixture.call("finish_attempt", {
      attempt_id: claim5.attempt.id,
      lease_token: claim5.lease_token,
      outcome: "completed",
      target_issue_status: "done",
      result_summary: "Completed to test pruning of removed node override",
    });
    await expect(
      app.locator('.graph-node-row[href="/issues/ISSUE-5"]'),
    ).toHaveCount(0, { timeout: 10_000 });
    await expect(resetBtn).toBeDisabled();

    // Switching scope clears overrides cleanly.
    await dragCard("/issues/ISSUE-2", 60, 30);
    await expect(resetBtn).toBeEnabled();
    const scopeBar = app.locator("[data-graph-scope-bar]");
    await scopeBar.getByLabel("Scope").selectOption("epic");
    await scopeBar.getByLabel("Epic ID").fill("ISSUE-1");
    await scopeBar.getByRole("button", { name: "Apply" }).click();
    await expect(page).toHaveURL(/\/#graph\?epic=ISSUE-1$/);
    await expect(resetBtn).toBeDisabled();

    // Panning empty background on narrow zoomed viewport scrolls without enabling Reset layout.
    await scopeBar.getByLabel("Scope").selectOption("all");
    await expect(page).toHaveURL(/\/#graph$/);
    // Persisted All active override returns on scope switch; clear it before testing pan.
    await expect(resetBtn).toBeEnabled();
    await resetBtn.click();
    await expect(resetBtn).toBeDisabled();
    await page.setViewportSize({ width: 390, height: 700 });
    await app.getByRole("button", { name: "Zoom in" }).click();
    await app.getByRole("button", { name: "Zoom in" }).click();
    const vp = app.locator(".graph-viewport");
    const vpBox = await vp.boundingBox();
    expect(vpBox).not.toBeNull();
    const beforeScroll = await vp.evaluate((el) => el.scrollLeft);
    await page.mouse.move(vpBox!.x + vpBox!.width - 12, vpBox!.y + 12);
    await page.mouse.down();
    await page.mouse.move(vpBox!.x + 12, vpBox!.y + 12, { steps: 5 });
    await page.mouse.up();
    const afterScroll = await vp.evaluate((el) => el.scrollLeft);
    expect(afterScroll).toBeGreaterThanOrEqual(beforeScroll);
    await expect(resetBtn).toBeDisabled();
  } finally {
    await fixture.close();
  }
});

test("manual graph positions persist across reload and detail round-trip, isolate per scope, clean up on reset, and degrade gracefully with denied localStorage", async ({
  binary,
  browser,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  const dragCard = async (href: string, dx: number, dy: number) => {
    const boxEl = app.locator(`.graph-node-row[href="${href}"] .node-box`);
    const bb = await boxEl.boundingBox();
    expect(bb).not.toBeNull();
    const sx = bb!.x + bb!.width / 2;
    const sy = bb!.y + bb!.height / 2;
    await page.mouse.move(sx, sy);
    await page.mouse.down();
    await page.mouse.move(sx + dx, sy + dy, { steps: 6 });
    await page.mouse.up();
  };
  const nodeXY = async (href: string) => {
    const boxEl = app.locator(`.graph-node-row[href="${href}"] .node-box`);
    return {
      x: Number.parseFloat((await boxEl.getAttribute("x")) ?? "0"),
      y: Number.parseFloat((await boxEl.getAttribute("y")) ?? "0"),
    };
  };

  try {
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto(`${fixture.url}/#graph`);
    const resetBtn = app.locator("[data-graph-reset-layout]");
    await expect(resetBtn).toBeDisabled();

    const default2 = await nodeXY("/issues/ISSUE-2");
    await dragCard("/issues/ISSUE-2", 100, 60);
    const dragged2 = await nodeXY("/issues/ISSUE-2");
    expect(Math.abs(dragged2.x - (default2.x + 100))).toBeLessThanOrEqual(2);
    expect(Math.abs(dragged2.y - (default2.y + 60))).toBeLessThanOrEqual(2);

    // Reload preserves dragged coordinates.
    await page.reload();
    await expect(resetBtn).toBeEnabled();
    expect(await nodeXY("/issues/ISSUE-2")).toEqual(dragged2);

    // Round-trip navigation to /issues/ISSUE-2 and back preserves dragged coordinates.
    await app.locator('.graph-node-row[href="/issues/ISSUE-2"]').click();
    await app.getByRole("link", { name: "Open ISSUE-2 →" }).click();
    await expect(page).toHaveURL(`${fixture.url}/issues/ISSUE-2`);
    await app.getByRole("link", { name: "← Back to graph" }).click();
    await expect(page).toHaveURL(/\/#graph\?focus=ISSUE-2$/);
    expect(await nodeXY("/issues/ISSUE-2")).toEqual(dragged2);

    // Scope isolation: Epic=ISSUE-1 has its own saved positions.
    const scopeBar = app.locator("[data-graph-scope-bar]");
    await scopeBar.getByLabel("Scope").selectOption("epic");
    await scopeBar.getByLabel("Epic ID").fill("ISSUE-1");
    await scopeBar.getByRole("button", { name: "Apply" }).click();
    await expect(page).toHaveURL(/\/#graph\?epic=ISSUE-1/);
    await expect(resetBtn).toBeDisabled();

    const default3Epic = await nodeXY("/issues/ISSUE-3");
    await dragCard("/issues/ISSUE-3", 70, 50);
    const dragged3Epic = await nodeXY("/issues/ISSUE-3");
    expect(Math.abs(dragged3Epic.x - (default3Epic.x + 70))).toBeLessThanOrEqual(2);
    await page.reload();
    await expect(resetBtn).toBeEnabled();
    expect(await nodeXY("/issues/ISSUE-3")).toEqual(dragged3Epic);

    // Switch back to All active -> ISSUE-2 restored, ISSUE-3 untouched.
    await scopeBar.getByLabel("Scope").selectOption("all");
    await expect(page).toHaveURL(/\/#graph(?:\?focus=ISSUE-2)?$/);
    await expect(resetBtn).toBeEnabled();
    expect(await nodeXY("/issues/ISSUE-2")).toEqual(dragged2);

    // Reset layout in All active deletes ONLY the All active storage entry.
    await resetBtn.click();
    await expect(resetBtn).toBeDisabled();
    expect(await nodeXY("/issues/ISSUE-2")).toEqual(default2);
    const remainingKeys = await page.evaluate(() =>
      Object.keys(window.localStorage).filter((k) =>
        k.startsWith("rhizome.board.graphPositions.v1."),
      ),
    );
    expect(remainingKeys.some((k) => k.endsWith("::all"))).toBe(false);
    expect(remainingKeys.some((k) => k.includes("::epic:ISSUE-1"))).toBe(true);

    // Dragging and releasing outside .graph-viewport still persists positions.
    const default2Again = await nodeXY("/issues/ISSUE-2");
    const box2Outside = await app
      .locator('.graph-node-row[href="/issues/ISSUE-2"] .node-box')
      .boundingBox();
    expect(box2Outside).not.toBeNull();
    await page.mouse.move(
      box2Outside!.x + box2Outside!.width / 2,
      box2Outside!.y + box2Outside!.height / 2,
    );
    await page.mouse.down();
    await page.mouse.move(5, 5, { steps: 6 });
    await page.mouse.up();
    const afterOutside = await nodeXY("/issues/ISSUE-2");
    expect(afterOutside).not.toEqual(default2Again);
    await page.reload();
    await expect(resetBtn).toBeEnabled();
    expect(await nodeXY("/issues/ISSUE-2")).toEqual(afterOutside);

    // Issue detail Related graph persists dragged positions across reload.
    await page.goto(`${fixture.url}/issues/ISSUE-2`);
    const relatedSummary = app.locator(".issue-side-col .board-panel-body > details > summary").last();
    await relatedSummary.click();
    const relReset = app.locator("[data-graph-reset-layout]");
    const relNodeBox = app.locator('.graph-node-row[href="/issues/ISSUE-2"] .node-box');
    await relNodeBox.scrollIntoViewIfNeeded();
    const relDefault = {
      x: Number.parseFloat((await relNodeBox.getAttribute("x")) ?? "0"),
      y: Number.parseFloat((await relNodeBox.getAttribute("y")) ?? "0"),
    };
    const relBB = await relNodeBox.boundingBox();
    expect(relBB).not.toBeNull();
    await page.mouse.move(relBB!.x + relBB!.width / 2, relBB!.y + relBB!.height / 2);
    await page.mouse.down();
    await page.mouse.move(
      relBB!.x + relBB!.width / 2 + 70,
      relBB!.y + relBB!.height / 2 + 40,
      { steps: 6 },
    );
    await page.mouse.up();
    const relDragged = {
      x: Number.parseFloat((await relNodeBox.getAttribute("x")) ?? "0"),
      y: Number.parseFloat((await relNodeBox.getAttribute("y")) ?? "0"),
    };
    expect(Math.abs(relDragged.x - (relDefault.x + 70))).toBeLessThanOrEqual(2);
    expect(Math.abs(relDragged.y - (relDefault.y + 40))).toBeLessThanOrEqual(2);
    await expect(relReset).toBeEnabled();
    await page.reload();
    await relatedSummary.click();
    await expect(relReset).toBeEnabled();
    expect({
      x: Number.parseFloat((await relNodeBox.getAttribute("x")) ?? "0"),
      y: Number.parseFloat((await relNodeBox.getAttribute("y")) ?? "0"),
    }).toEqual(relDragged);

    // Denied localStorage degrades gracefully to in-memory drag with zero errors.
    const deniedCtx = await browser.newContext({ viewport: { width: 1280, height: 800 } });
    const deniedErrors: string[] = [];
    try {
      await deniedCtx.addInitScript(() => {
        Object.defineProperty(window, "localStorage", {
          configurable: true,
          get() {
            throw new DOMException("Storage denied", "SecurityError");
          },
        });
      });
      const dPage = await deniedCtx.newPage();
      dPage.on("pageerror", (err) => deniedErrors.push(err.message));
      dPage.on("console", (msg) => {
        if (msg.type() === "error") deniedErrors.push(msg.text());
      });
      await dPage.goto(`${fixture.url}/#graph`);
      const dApp = dPage.locator("#board-app");
      const dReset = dApp.locator("[data-graph-reset-layout]");
      const dBox = dApp.locator('.graph-node-row[href="/issues/ISSUE-2"] .node-box');
      const dInitialX = Number.parseFloat((await dBox.getAttribute("x")) ?? "0");
      const bb = await dBox.boundingBox();
      expect(bb).not.toBeNull();
      await dPage.mouse.move(bb!.x + bb!.width / 2, bb!.y + bb!.height / 2);
      await dPage.mouse.down();
      await dPage.mouse.move(bb!.x + bb!.width / 2 + 80, bb!.y + bb!.height / 2 + 40, {
        steps: 5,
      });
      await dPage.mouse.up();
      expect(
        Math.abs(
          Number.parseFloat((await dBox.getAttribute("x")) ?? "0") - (dInitialX + 80),
        ),
      ).toBeLessThanOrEqual(2);
      await expect(dReset).toBeEnabled();
      await dReset.click();
      await expect(dReset).toBeDisabled();
      expect(deniedErrors).toEqual([]);
    } finally {
      await deniedCtx.close();
    }
  } finally {
    await fixture.close();
  }
});

test("Shift+drag moves epic subtree together with persistence, regular drag moves only one node, and Shift+click is not intercepted", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  const nodeXY = async (href: string) => {
    const boxEl = app.locator(`.graph-node-row[href="${href}"] .node-box`);
    return {
      x: Number.parseFloat((await boxEl.getAttribute("x")) ?? "0"),
      y: Number.parseFloat((await boxEl.getAttribute("y")) ?? "0"),
    };
  };
  const dragCard = async (href: string, dx: number, dy: number, shift: boolean) => {
    const boxEl = app.locator(`.graph-node-row[href="${href}"] .node-box`);
    const bb = await boxEl.boundingBox();
    expect(bb).not.toBeNull();
    const sx = bb!.x + bb!.width / 2;
    const sy = bb!.y + bb!.height / 2;
    if (shift) await page.keyboard.down("Shift");
    await page.mouse.move(sx, sy);
    await page.mouse.down();
    await page.mouse.move(sx + dx, sy + dy, { steps: 6 });
    await page.mouse.up();
    if (shift) await page.keyboard.up("Shift");
  };

  try {
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto(`${fixture.url}/#graph`);
    const resetBtn = app.locator("[data-graph-reset-layout]");
    const subtree = [
      "/issues/ISSUE-1",
      "/issues/ISSUE-2",
      "/issues/ISSUE-3",
      "/issues/ISSUE-4",
      "/issues/ISSUE-5",
    ];
    const standalone = "/issues/ISSUE-6";

    const initial: Record<string, { x: number; y: number }> = {};
    for (const href of [...subtree, standalone]) {
      initial[href] = await nodeXY(href);
    }

    // Shift+drag ISSUE-1 moves epic + all 4 contains children, leaving standalone ISSUE-6 untouched.
    await dragCard("/issues/ISSUE-1", 90, 45, true);
    const afterSubtree: Record<string, { x: number; y: number }> = {};
    for (const href of [...subtree, standalone]) {
      afterSubtree[href] = await nodeXY(href);
    }
    for (const href of subtree) {
      expect(Math.abs(afterSubtree[href]!.x - (initial[href]!.x + 90))).toBeLessThanOrEqual(2);
      expect(Math.abs(afterSubtree[href]!.y - (initial[href]!.y + 45))).toBeLessThanOrEqual(2);
    }
    expect(afterSubtree[standalone]).toEqual(initial[standalone]);

    // Reload preserves all 5 persisted subtree offsets.
    await page.reload();
    await expect(resetBtn).toBeEnabled();
    for (const href of subtree) {
      expect(await nodeXY(href)).toEqual(afterSubtree[href]);
    }

    // Reset layout restores all 5 nodes cleanly.
    await resetBtn.click();
    await expect(resetBtn).toBeDisabled();
    for (const href of subtree) {
      expect(await nodeXY(href)).toEqual(initial[href]);
    }

    // Regular drag (without Shift) moves ONLY ISSUE-1.
    await dragCard("/issues/ISSUE-1", 70, 30, false);
    const moved1 = await nodeXY("/issues/ISSUE-1");
    expect(Math.abs(moved1.x - (initial["/issues/ISSUE-1"]!.x + 70))).toBeLessThanOrEqual(2);
    expect(Math.abs(moved1.y - (initial["/issues/ISSUE-1"]!.y + 30))).toBeLessThanOrEqual(2);
    for (const href of subtree.slice(1)) {
      expect(await nodeXY(href)).toEqual(initial[href]);
    }

    // Shift+click (<4px) is not defaultPrevented by GraphNode/GraphCanvas.
    await page.evaluate(() => {
      (window as unknown as { __shiftClick?: { defaultPrevented: boolean; href: string | null } }).__shiftClick = undefined;
      document.addEventListener(
        "click",
        (event) => {
          if (!event.shiftKey) return;
          const anchor = (event.target as Element | null)?.closest?.("a");
          (window as unknown as { __shiftClick?: { defaultPrevented: boolean; href: string | null } }).__shiftClick = {
            defaultPrevented: event.defaultPrevented,
            href: anchor?.getAttribute("href") ?? null,
          };
          event.preventDefault();
        },
        false,
      );
    });
    await app.locator('.graph-node-row[href="/issues/ISSUE-3"]').click({
      modifiers: ["Shift"],
    });
    const shiftClick = await page.evaluate(
      () => (window as unknown as { __shiftClick?: { defaultPrevented: boolean; href: string | null } }).__shiftClick,
    );
    expect(shiftClick).toEqual({ defaultPrevented: false, href: "/issues/ISSUE-3" });
  } finally {
    await fixture.close();
  }
});
