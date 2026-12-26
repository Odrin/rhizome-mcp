import { readFile } from "node:fs/promises";
import path from "node:path";
import { BoardFixture, expect, root, test } from "./fixtures.js";
import { computeGraphLayers } from "../src/graph/layout.ts";
import { renderMermaid } from "../src/graph/mermaid.ts";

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
  page.on("request", (req) => {
    if (new URL(req.url()).pathname === "/api/events") {
      sseRequests.push(req.url());
    }
  });
  try {
    // Overview shows up to 4-node preview while retained graph has 6.
    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");
    await expect(app.locator(".preview-numbers")).toContainText("4 of 6");
    await expect(app.locator('.graph-canvas[data-graph-mode="preview"] .graph-node-row')).toHaveCount(4);

    // Pure hash transition to /#graph keeps ONE SSE subscription.
    await app.getByRole("link", { name: "Open graph →" }).click();
    await expect(
      app.getByRole("heading", { name: "Planning graph", exact: true }),
    ).toBeVisible();
    await expect(app.locator(".graph-node-row")).toHaveCount(6);
    expect(sseRequests).toHaveLength(1);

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

    const mermaidCard = app.locator(".mermaid-card");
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
