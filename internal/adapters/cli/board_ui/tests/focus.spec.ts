import { BoardFixture, expect, test } from "./fixtures.js";

test("focuses ISSUE-N and ULID locally without API calls per keystroke, highlights relations, restores via Back, and clears view and camera", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  const requestsAfterLive: string[] = [];
  let tracking = false;

  page.on("request", (req) => {
    if (!tracking) return;
    const pathname = new URL(req.url()).pathname;
    if (pathname === "/api/board" || pathname === "/api/search") {
      requestsAfterLive.push(pathname);
    }
  });

  try {
    const listed = await fixture.call("list_issues", {});
    const issue2 = listed.items.find((i: any) => i.display_id === "ISSUE-2");
    expect(issue2?.id).toBeTruthy();

    await page.goto(`${fixture.url}/#graph`);
    await expect(app.locator(".connection")).toHaveText("Live");
    tracking = true;

    const input = app.getByLabel("Focus issue in graph");
    await input.click();
    await input.pressSequentially("ISSUE-3");
    // Purely local filtering: zero /api/board or /api/search calls per keystroke.
    expect(requestsAfterLive).toEqual([]);

    await input.press("Enter");
    await expect(page).toHaveURL(`${fixture.url}/#graph?focus=ISSUE-3`);
    expect(requestsAfterLive).toEqual([]);

    const node3 = app.locator('.graph-node-group:has(a[href="/issues/ISSUE-3"])');
    const node1 = app.locator('.graph-node-group:has(a[href="/issues/ISSUE-1"])');
    const node2 = app.locator('.graph-node-group:has(a[href="/issues/ISSUE-2"])');
    const node4 = app.locator('.graph-node-group:has(a[href="/issues/ISSUE-4"])');
    const node5 = app.locator('.graph-node-group:has(a[href="/issues/ISSUE-5"])');
    const node6 = app.locator('.graph-node-group:has(a[href="/issues/ISSUE-6"])');

    await expect(node3).toHaveAttribute("data-focus-state", "focused");
    await expect(node1).toHaveAttribute("data-focus-state", "connected");
    await expect(node2).toHaveAttribute("data-focus-state", "connected");
    await expect(node4).toHaveAttribute("data-focus-state", "dimmed");
    await expect(node5).toHaveAttribute("data-focus-state", "dimmed");
    await expect(node6).toHaveAttribute("data-focus-state", "dimmed");

    // Hovering another node does NOT hijack the pinned focus summary.
    await node4.locator(".graph-node-row").hover();
    await expect(app.locator("[data-graph-focus-summary]")).toContainText("ISSUE-3");
    await expect(node3).toHaveAttribute("data-focus-state", "focused");

    // Clicking ISSUE-2 pins it in the inspector without navigating away.
    await node2.locator(".graph-node-row").click();
    await expect(page).toHaveURL(`${fixture.url}/#graph?focus=ISSUE-2`);
    await expect(app.locator("[data-graph-focus-summary]")).toContainText("ISSUE-2");

    // Navigate back to ISSUE-3 for the rest of the checks.
    await page.goBack();
    await expect(page).toHaveURL(`${fixture.url}/#graph?focus=ISSUE-3`);
    await expect(node3).toHaveAttribute("data-focus-state", "focused");

    await expect(app.locator('path[data-edge-focused="true"]')).toHaveCount(2);
    expect(
      await app.locator('path[data-edge-dimmed="true"]').count(),
    ).toBeGreaterThan(0);

    const summary = app.locator("[data-graph-focus-summary]");
    await expect(summary).toContainText("Incoming (2)");
    await expect(summary).toContainText("ISSUE-1");
    await expect(summary).toContainText("ISSUE-2");
    await expect(app.getByRole("button", { name: "Clear", exact: true })).toHaveCount(1);

    // Focus ISSUE-2 by ULID -> canonicalizes fragment to ISSUE-2.
    await input.fill(issue2.id);
    await input.press("Enter");
    await expect(page).toHaveURL(`${fixture.url}/#graph?focus=ISSUE-2`);
    await expect(node2).toHaveAttribute("data-focus-state", "focused");
    await expect(summary).toContainText("Incoming (1)");
    await expect(summary).toContainText("Outgoing (1)");
    expect(requestsAfterLive).toEqual([]);

    // Zoom in and navigate Back -> restores focus on ISSUE-3.
    await app.getByRole("button", { name: "Zoom in" }).click();
    await app.getByRole("button", { name: "Zoom in" }).click();
    await expect(app.locator(".zoom-readout")).toHaveText("150%");

    await page.goBack();
    await expect(page).toHaveURL(`${fixture.url}/#graph?focus=ISSUE-3`);
    await expect(node3).toHaveAttribute("data-focus-state", "focused");

    // Clear restores full view and resets camera zoom to 100%.
    await app.locator(".graph-focus-form").getByRole("button", { name: "Clear" }).click();
    await expect(page).toHaveURL(`${fixture.url}/#graph`);
    await expect(app.locator('[data-focus-state="dimmed"]')).toHaveCount(0);
    await expect(summary).toHaveCount(0);
    await expect(app.locator(".zoom-readout")).toHaveText("100%");
  } finally {
    await fixture.close();
  }
});

test("direct focus link renders Graph, retains selection across live SSE updates, supports Space focus and Escape clear", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  try {
    await page.goto(`${fixture.url}/#graph?focus=ISSUE-2`);
    await expect(
      app.getByRole("heading", { name: "Planning graph", exact: true }),
    ).toBeVisible();
    await expect(app.locator(".connection")).toHaveText("Live");

    const node2 = app.locator('.graph-node-group:has(a[href="/issues/ISSUE-2"])');
    await expect(node2).toHaveAttribute("data-focus-state", "focused");

    // Live SSE update preserves focused node and updates summary title.
    await fixture.call("update_issue", {
      issue_id: "ISSUE-2",
      expected_version: 1,
      changes: { title: "Updated title while focused" },
    });
    await expect(app.locator("[data-graph-focus-summary]")).toContainText(
      "Updated title while focused",
      { timeout: 10_000 },
    );
    await expect(node2).toHaveAttribute("data-focus-state", "focused");

    // Escape clears active focus when keyboard focus is inside the graph view.
    await app.getByLabel("Focus issue in graph").focus();
    await page.keyboard.press("Escape");
    await expect(page).toHaveURL(`${fixture.url}/#graph`);
    await expect(app.locator('[data-focus-state="dimmed"]')).toHaveCount(0);

    // Space on a graph node focuses it in the graph without leaving the page.
    const node3Link = app.locator('.graph-node-row[href="/issues/ISSUE-3"]');
    await node3Link.focus();
    await page.keyboard.press("Space");
    await expect(page).toHaveURL(`${fixture.url}/#graph?focus=ISSUE-3`);
    await expect(
      app.locator('.graph-node-group:has(a[href="/issues/ISSUE-3"])'),
    ).toHaveAttribute("data-focus-state", "focused");
  } finally {
    await fixture.close();
  }
});

test("missing and truncated nodes explain scope with detail link, and focused graph fits responsive themes", async ({
  binary,
  page,
}) => {
  const pageErrors: string[] = [];
  page.on("pageerror", (error) =>
    pageErrors.push(error.message || String(error)),
  );

  // Missing node in non-truncated seeded graph.
  const seeded = await BoardFixture.create(binary, "seeded");
  try {
    const app = page.locator("#board-app");
    await page.goto(`${seeded.url}/#graph?focus=ISSUE-999`);
    await expect(app.locator(".connection")).toHaveText("Live");
    const missing = app.locator("[data-graph-focus-missing]");
    await expect(missing).toContainText("excludes done, cancelled, and archived");
    await expect(missing.locator('a[href="/issues/ISSUE-999"]')).toBeVisible();

    // Responsive check with focused view active.
    await page.goto(`${seeded.url}/#graph?focus=ISSUE-3`);
    await expect(app.locator("[data-graph-focus-summary]")).toBeVisible();
    for (const width of [390, 1440]) {
      await page.setViewportSize({ width, height: 900 });
      for (const theme of ["Light", "Dark"] as const) {
        await page.getByLabel(theme).check();
        const overflow = await page.evaluate(
          () => document.documentElement.scrollWidth - window.innerWidth,
        );
        expect(overflow, `overflow at ${width}px (${theme})`).toBeLessThanOrEqual(0);
      }
    }
  } finally {
    await seeded.close();
  }

  // Truncated node on real 101-issue project.
  const truncated = await BoardFixture.create(binary, "101");
  try {
    const app = page.locator("#board-app");
    await page.goto(`${truncated.url}/#graph?focus=ISSUE-101`);
    await expect(app.locator(".connection")).toHaveText("Live");
    const missing = app.locator("[data-graph-focus-missing]");
    await expect(missing).toContainText("truncated to the first 100 nodes");
    const detailLink = missing.locator('a[href="/issues/ISSUE-101"]');
    await expect(detailLink).toBeVisible();
    await detailLink.click();
    await expect(page).toHaveURL(`${truncated.url}/issues/ISSUE-101`);
  } finally {
    await truncated.close();
  }

  expect(pageErrors).toEqual([]);
});
