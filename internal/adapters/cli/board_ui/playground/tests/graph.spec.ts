import { expect, test } from "@playwright/test";

test.beforeEach(async ({ page }) => {
  page.on("pageerror", (error) => {
    throw error;
  });
  page.on("request", (request) => {
    const url = new URL(request.url());
    if (url.hostname !== "127.0.0.1" || url.pathname.startsWith("/api/")) {
      throw new Error(`Unexpected request: ${url}`);
    }
  });
});

test("graph variants render arrows, keyboard labels, edge list, zoom/fit, and honest truncation", async ({
  page,
}) => {
  await page.goto("/playground/?example=graph&variant=empty");
  await expect(page.getByText("No planning graph nodes.")).toBeVisible();

  await page.goto("/playground/?example=graph&variant=preview");
  await expect(page.locator(".graph-node-row")).toHaveCount(4);
  await expect(page.locator(".preview-legend")).toContainText("Parent → child");
  await expect(page.locator(".preview-legend")).toContainText("Blocks");
  await expect(page.locator(".preview-legend")).toContainText("Related");
  await expect(page.locator(".preview-legend")).toContainText("Duplicates");
  await expect(page.locator(".truncation")).toHaveCount(0);

  await page.goto("/playground/?example=graph&variant=dependency");
  // Complete 4-type legend in full toolbar.
  await expect(page.locator("[data-graph-edge-legend]")).toContainText("Parent → child");
  await expect(page.locator("[data-graph-edge-legend]")).toContainText("Blocks");
  await expect(page.locator("[data-graph-edge-legend]")).toContainText("Related");
  await expect(page.locator("[data-graph-edge-legend]")).toContainText("Duplicates");
  // Compact type and priority badges render on nodes.
  await expect(
    page.locator('[data-node-id="epic"][data-node-type="epic"][data-node-priority="high"]'),
  ).toBeVisible();
  await expect(
    page.locator('[data-node-id="t1"][data-node-type="task"][data-node-priority="critical"]'),
  ).toBeVisible();
  // Directed edges have marker-end; related_to does not.
  await expect(page.locator('path[data-edge-type="blocks"]')).toHaveAttribute(
    "marker-end",
    /url\(#arrow-blocks-/,
  );
  await expect(page.locator('path[data-edge-type="contains"]')).toHaveAttribute(
    "marker-end",
    /url\(#arrow-contains-/,
  );
  await expect(page.locator('path[data-edge-type="duplicates"]')).toHaveAttribute(
    "marker-end",
    /url\(#arrow-duplicates-/,
  );
  await expect(page.locator('path[data-edge-type="related_to"]')).not.toHaveAttribute(
    "marker-end",
    /.+/,
  );

  // Keyboard focus shows full untruncated title readout.
  await page.locator('.graph-node-row').first().focus();
  await expect(page.locator(".focused-readout")).toContainText("Epic root");

  // HTML edge list exposes direction.
  await page.locator(".graph-edge-details summary").click();
  await expect(page.locator(".graph-edge-list")).toContainText("→ blocks");
  await expect(page.locator(".graph-edge-list")).toContainText("↔ related_to");

  // Zoom controls step by 25%.
  await page.getByRole("button", { name: "Zoom in" }).click();
  await expect(page.locator(".zoom-readout")).toHaveText("125%");
  await page.getByRole("button", { name: "Zoom out" }).click();
  await expect(page.locator(".zoom-readout")).toHaveText("100%");
  await page.getByRole("button", { name: "Fit" }).click();
  const fitText = await page.locator(".zoom-readout").innerText();
  expect(Number.parseInt(fitText, 10)).toBeGreaterThanOrEqual(25);
  expect(Number.parseInt(fitText, 10)).toBeLessThanOrEqual(200);

  // Plain click pins readout without navigating; hovering another node does not hijack it.
  const depUrl = page.url();
  await page.locator('[data-node-id="t1"] .graph-node-row').click();
  await expect(page).toHaveURL(depUrl);
  await expect(page.locator(".focused-readout")).toContainText("Blocker issue");
  await page.locator('[data-node-id="t2"] .graph-node-row').hover();
  await expect(page.locator(".focused-readout")).toContainText("Blocker issue");

  // Ctrl+wheel zoom changes percentage within bounds.
  const viewportBox = await page.locator(".graph-viewport").boundingBox();
  expect(viewportBox).not.toBeNull();
  await page.mouse.move(
    viewportBox!.x + viewportBox!.width / 2,
    viewportBox!.y + viewportBox!.height / 2,
  );
  await page.keyboard.down("Control");
  await page.mouse.wheel(0, -120);
  await page.keyboard.up("Control");
  const wheelZoom = Number.parseInt(
    await page.locator(".zoom-readout").innerText(),
    10,
  );
  expect(wheelZoom).toBeGreaterThan(25);
  expect(wheelZoom).toBeLessThanOrEqual(200);

  // Barycenter variant clusters epic children adjacently.
  await page.goto("/playground/?example=graph&variant=barycenter");
  const yOf = async (id: string) =>
    Number.parseFloat(
      (await page.locator(`[data-node-id="${id}"] .node-box`).getAttribute("y")) ?? "0",
    );
  const y1a = await yOf("c1a");
  const y1b = await yOf("c1b");
  const y2a = await yOf("c2a");
  const y2b = await yOf("c2b");
  expect(Math.max(y1a, y1b)).toBeLessThan(Math.min(y2a, y2b));

  // Truncated variant shows honest server truncation AND unretained entry point link.
  await page.goto("/playground/?example=graph&variant=truncated");
  await expect(page.locator(".truncation")).toBeVisible();
  await expect(
    page.getByRole("link", { name: "01ABSENT-ENTRY-999" }),
  ).toHaveAttribute("href", "/issues/01ABSENT-ENTRY-999");

  // Wide variant wraps 9 peers cleanly across two columns.
  await page.goto("/playground/?example=graph&variant=wide");
  await expect(page.locator(".graph-node-row")).toHaveCount(10);

  // Cycle variant places cycle nodes cleanly and renders all nodes.
  await page.goto("/playground/?example=graph&variant=cycle");
  await expect(page.locator(".graph-node-row")).toHaveCount(3);
});

test("large 100-node graph scrolls only inside graph viewport without page overflow in light and dark", async ({
  page,
}) => {
  for (const width of [390, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    for (const theme of ["Light", "Dark"]) {
      await page.goto("/playground/?example=graph&variant=large");
      await page.getByRole("radio", { name: theme }).click();
      await expect(page.locator(".graph-node-row")).toHaveCount(100);
      expect(
        await page.evaluate(
          () => document.documentElement.scrollWidth <= innerWidth,
        ),
      ).toBe(true);
    }
  }
});

test("dragging a node updates coordinates and edges across zoom levels and Reset layout restores defaults", async ({
  page,
}) => {
  await page.goto("/playground/?example=graph&variant=dependency");
  const resetBtn = page.locator("[data-graph-reset-layout]");
  await expect(resetBtn).toBeDisabled();

  const nodeBox = page.locator('[data-node-id="t1"] .node-box');
  const nodeLink = page.locator('[data-node-id="t1"] .graph-node-row');
  const blocksEdge = page.locator('path[data-edge-type="blocks"]');

  const initialX = Number.parseFloat((await nodeBox.getAttribute("x")) ?? "0");
  const initialY = Number.parseFloat((await nodeBox.getAttribute("y")) ?? "0");
  const initialEdgeD = (await blocksEdge.getAttribute("d")) ?? "";
  const initialUrl = page.url();

  // Drag t1 by (+90, +60) at 100% zoom.
  const box = await nodeBox.boundingBox();
  expect(box).not.toBeNull();
  const startX = box!.x + box!.width / 2;
  const startY = box!.y + box!.height / 2;
  await page.mouse.move(startX, startY);
  await page.mouse.down();
  await page.mouse.move(startX + 90, startY + 60, { steps: 6 });
  await page.mouse.up();

  const movedX = Number.parseFloat((await nodeBox.getAttribute("x")) ?? "0");
  const movedY = Number.parseFloat((await nodeBox.getAttribute("y")) ?? "0");
  expect(Math.abs(movedX - (initialX + 90))).toBeLessThanOrEqual(2);
  expect(Math.abs(movedY - (initialY + 60))).toBeLessThanOrEqual(2);
  expect((await blocksEdge.getAttribute("d")) ?? "").not.toBe(initialEdgeD);
  await expect(page).toHaveURL(initialUrl);
  await expect(resetBtn).toBeEnabled();

  // Zoom in to 125% and drag t1 by (+50, 0) in screen pixels -> +40 in graph coords.
  await page.getByRole("button", { name: "Zoom in" }).click();
  await expect(page.locator(".zoom-readout")).toHaveText("125%");
  const zoomedBox = await nodeBox.boundingBox();
  expect(zoomedBox).not.toBeNull();
  const zStartX = zoomedBox!.x + zoomedBox!.width / 2;
  const zStartY = zoomedBox!.y + zoomedBox!.height / 2;
  await page.mouse.move(zStartX, zStartY);
  await page.mouse.down();
  await page.mouse.move(zStartX + 50, zStartY, { steps: 5 });
  await page.mouse.up();

  const zoomedMovedX = Number.parseFloat((await nodeBox.getAttribute("x")) ?? "0");
  expect(Math.abs(zoomedMovedX - (movedX + 40))).toBeLessThanOrEqual(2);

  // Reset layout restores exact default coordinates and edge path.
  await resetBtn.click();
  expect(Number.parseFloat((await nodeBox.getAttribute("x")) ?? "0")).toBe(initialX);
  expect(Number.parseFloat((await nodeBox.getAttribute("y")) ?? "0")).toBe(initialY);
  expect((await blocksEdge.getAttribute("d")) ?? "").toBe(initialEdgeD);
  await expect(resetBtn).toBeDisabled();

  // Keyboard focus + Space still pins readout.
  await nodeLink.focus();
  await page.keyboard.press("Space");
  await expect(page.locator(".focused-readout")).toContainText("Blocker issue");
});

test("Shift+drag moves a node with its contains descendants together and highlights the dragged group", async ({
  page,
}) => {
  await page.goto("/playground/?example=graph&variant=barycenter");
  await expect(page.locator("[data-graph-drag-hint]")).toBeVisible();

  const xyOf = async (id: string) => {
    const box = page.locator(`[data-node-id="${id}"] .node-box`);
    return {
      x: Number.parseFloat((await box.getAttribute("x")) ?? "0"),
      y: Number.parseFloat((await box.getAttribute("y")) ?? "0"),
    };
  };

  const before = {
    e1: await xyOf("e1"),
    c1a: await xyOf("c1a"),
    c1b: await xyOf("c1b"),
    e2: await xyOf("e2"),
    c2a: await xyOf("c2a"),
    c2b: await xyOf("c2b"),
  };

  const e1Box = await page.locator('[data-node-id="e1"] .node-box').boundingBox();
  expect(e1Box).not.toBeNull();
  const sx = e1Box!.x + e1Box!.width / 2;
  const sy = e1Box!.y + e1Box!.height / 2;

  await page.keyboard.down("Shift");
  await page.mouse.move(sx, sy);
  await page.mouse.down();
  await page.mouse.move(sx + 80, sy + 50, { steps: 6 });

  // Group nodes are highlighted while dragging.
  await expect(page.locator('[data-node-id="e1"][data-dragging="true"]')).toHaveCount(1);
  await expect(page.locator('[data-node-id="c1a"][data-dragging="true"]')).toHaveCount(1);
  await expect(page.locator('[data-node-id="c1b"][data-dragging="true"]')).toHaveCount(1);
  await expect(page.locator('[data-node-id="e2"][data-dragging="true"]')).toHaveCount(0);

  await page.mouse.up();
  await page.keyboard.up("Shift");

  const after = {
    e1: await xyOf("e1"),
    c1a: await xyOf("c1a"),
    c1b: await xyOf("c1b"),
    e2: await xyOf("e2"),
    c2a: await xyOf("c2a"),
    c2b: await xyOf("c2b"),
  };

  for (const id of ["e1", "c1a", "c1b"] as const) {
    expect(Math.abs(after[id].x - (before[id].x + 80))).toBeLessThanOrEqual(2);
    expect(Math.abs(after[id].y - (before[id].y + 50))).toBeLessThanOrEqual(2);
  }
  for (const id of ["e2", "c2a", "c2b"] as const) {
    expect(after[id]).toEqual(before[id]);
  }

  // Reset layout restores all 3 nodes.
  await page.locator("[data-graph-reset-layout]").click();
  expect(await xyOf("e1")).toEqual(before.e1);
  expect(await xyOf("c1a")).toEqual(before.c1a);
  expect(await xyOf("c1b")).toEqual(before.c1b);
});
