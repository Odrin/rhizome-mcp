import { BoardFixture, expect, test } from "./fixtures.js";

test("ranks blockers by confirmed releases and separates shared targets, manual stops, and unavailable targets", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "empty");
  const app = page.locator("#board-app");

  try {
    await fixture.plan(
      [
        { ref: "a", type: "task", title: "Blocker A", status: "ready", priority: "high" },
        { ref: "b", type: "task", title: "Blocker B", status: "ready", priority: "high" },
        { ref: "t1", type: "task", title: "Only blocked by A", status: "ready", priority: "medium" },
        { ref: "t2", type: "task", title: "Shared target", status: "ready", priority: "medium" },
        { ref: "t3", type: "task", title: "Manually stopped target", status: "blocked", priority: "medium", blocked_reason: "Waiting on vendor" },
        { ref: "t4", type: "task", title: "Open target", status: "open", priority: "low" },
      ],
      [
        { source_ref: "a", target_ref: "t1", type: "blocks" },
        { source_ref: "a", target_ref: "t2", type: "blocks" },
        { source_ref: "a", target_ref: "t3", type: "blocks" },
        { source_ref: "b", target_ref: "t2", type: "blocks" },
        { source_ref: "b", target_ref: "t4", type: "blocks" },
      ],
    );

    await page.goto(`${fixture.url}/#graph`);
    await expect(app.locator(".connection")).toHaveText("Live");

    const rows = app.locator(".impact-row");
    await expect(rows).toHaveCount(2);

    // Blocker A (ISSUE-1) ranks ahead of B (ISSUE-2): 1 confirmed release, 3 direct targets.
    const rowA = rows.nth(0);
    await expect(rowA).toHaveAttribute("data-impact-source", "ISSUE-1");
    await expect(rowA).toContainText("1 confirmed release");
    await expect(rowA).toContainText("3 direct targets");
    await expect(rowA.locator('[data-impact-classification="confirmed_release"]')).toContainText("ISSUE-3");
    await expect(rowA.locator('[data-impact-classification="blocked_otherwise"]')).toHaveCount(2);
    await expect(rowA).toContainText("Manual block remains");
    await expect(rowA).toContainText("1 other blocker remains");

    // Blocker B (ISSUE-2): 0 confirmed releases, 2 direct targets (shared + open).
    const rowB = rows.nth(1);
    await expect(rowB).toHaveAttribute("data-impact-source", "ISSUE-2");
    await expect(rowB).toContainText("0 confirmed releases");
    await expect(rowB).toContainText("2 direct targets");
    await expect(rowB).toContainText("Status is open");

    // Focus button selects node in graph view.
    await rowA.getByRole("button", { name: "Focus" }).click();
    await expect(page).toHaveURL(/#graph\?focus=ISSUE-1$/);
    await expect(app.locator("[data-graph-focus-summary]")).toContainText("ISSUE-1");
  } finally {
    await fixture.close();
  }
});

test("labels truncated graphs as lower bounds, separates unknown targets, and fits 390px/1440px themes", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "empty");
  const app = page.locator("#board-app");
  const missingTargetId = "01ARZ3NDEKTSV4RRFFQ69G5FZZ";

  try {
    await fixture.plan(
      [
        { ref: "a", type: "task", title: "Root blocker", status: "ready", priority: "high" },
        { ref: "t1", type: "task", title: "Retained target", status: "ready", priority: "medium" },
      ],
      [{ source_ref: "a", target_ref: "t1", type: "blocks" }],
    );

    await page.route("**/api/board", async (route) => {
      if (route.request().resourceType() !== "fetch") {
        await route.continue();
        return;
      }
      const headers = { ...route.request().headers() };
      delete headers["if-none-match"];
      const resp = await route.fetch({ headers });
      if (resp.status() !== 200) {
        await route.fulfill({ response: resp });
        return;
      }
      const body = await resp.json();
      body.planning_graph.truncated = true;
      const srcId = body.planning_graph.nodes.find((n: any) => n.display_id === "ISSUE-1")?.id;
      if (srcId) {
        body.planning_graph.edges.push({
          source_issue_id: srcId,
          target_issue_id: missingTargetId,
          type: "blocks",
        });
      }
      const responseHeaders: Record<string, string> = { "cache-control": "no-store" };
      const etag = resp.headers()["etag"];
      if (etag) {
        responseHeaders["etag"] = etag;
        responseHeaders["x-board-etag"] = etag;
      }
      await route.fulfill({
        status: 200,
        contentType: "application/json; charset=utf-8",
        headers: responseHeaders,
        body: JSON.stringify(body),
      });
    });

    await page.goto(`${fixture.url}/#graph`);
    await expect(app.locator("[data-impact-partial-banner]")).toContainText("lower bounds");
    const row = app.locator(".impact-row").first();
    await expect(row).toContainText("≥1 confirmed release");
    await expect(row).toContainText("≥2 direct targets");
    await expect(row).toContainText("1 unknown");
    await expect(row.locator('[data-impact-classification="unknown"]')).toContainText(
      missingTargetId,
    );

    for (const width of [390, 1440]) {
      await page.setViewportSize({ width, height: 900 });
      for (const theme of ["Light", "Dark"] as const) {
        await app.getByRole("radio", { name: theme }).click();
        expect(
          await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
          `overflow at ${width}px (${theme})`,
        ).toBe(true);
      }
    }
  } finally {
    await fixture.close();
  }
});
