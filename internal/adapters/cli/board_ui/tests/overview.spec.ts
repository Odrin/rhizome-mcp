import { BoardFixture, expect, test } from "./fixtures.js";

test("seeded overview separates blocked status from blocked rows, groups attempts, and shares controller across #graph", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  const apiRequests: string[] = [];
  const sseRequests: string[] = [];
  page.on("request", (req) => {
    const pathname = new URL(req.url()).pathname;
    if (pathname.startsWith("/api/") && pathname !== "/api/events") {
      apiRequests.push(pathname);
    }
    if (pathname === "/api/events") {
      sseRequests.push(pathname);
    }
  });
  try {
    await page.goto(fixture.url);
    await expect(app.getByRole("heading", { name: "Rhizome status board" })).toBeVisible();
    await expect(app.locator(".connection")).toHaveText("Live");

    // Seeded fixture has 1 issue with effective_status=blocked (ISSUE-4),
    // and 2 blocked rows if both ISSUE-3 (dep) and ISSUE-4 (manual) appear in blocked_issues.
    await expect(app.locator('[data-status="blocked"] .status-count-value')).toHaveText("1");
    await expect(app.locator(".attempt-row")).toHaveCount(2);

    // No per-row fetches; only /api/board!
    expect(apiRequests.every((p) => p === "/api/board")).toBe(true);
    expect(sseRequests).toHaveLength(1);

    // Expand ISSUE-2 disclosure and verify grouped reservation path.
    await app.getByRole("button", { name: "Expand ISSUE-2" }).click();
    await expect(app.locator(".res-path")).toContainText("internal/payments");

    // Hash toggle to #graph keeps single /api/events SSE stream mounted.
    await app.getByRole("link", { name: "Graph" }).click();
    await expect(
      app.getByRole("heading", { name: "Planning graph", exact: true }),
    ).toBeVisible();
    await expect(app.locator(".graph-node-row")).toHaveCount(6);
    expect(sseRequests).toHaveLength(1);

    // Pure hash change back to Overview (note: BoardShell's href="/" triggers a document reload).
    await page.goBack();
    await expect(app.getByRole("heading", { name: "Rhizome status board" })).toBeVisible();
    expect(sseRequests).toHaveLength(1);

    const duplicateIds = await page.evaluate(() => {
      const ids = Array.from(document.querySelectorAll("[id]"), (el) => el.id);
      return ids.length - new Set(ids).size;
    });
    expect(duplicateIds).toBe(0);
  } finally {
    await fixture.close();
  }
});

test("overview preserves open disclosures across live SSE update and restores focus when focused row disappears", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  try {
    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");

    // Expand ISSUE-2 and keep focus on its toggle button.
    const expandToggle = app.getByRole("button", { name: "Expand ISSUE-2" });
    await expandToggle.click();
    await expect(app.locator(".attempt-details")).toHaveCount(1);
    const collapseToggle = app.getByRole("button", { name: "Collapse ISSUE-2" });
    await collapseToggle.focus();
    await expect(collapseToggle).toBeFocused();

    // Update ISSUE-6 title -> ISSUE-2 stays expanded across live SSE refresh.
    await fixture.call("update_issue", {
      issue_id: "ISSUE-6",
      expected_version: 1,
      changes: { title: "SSE inserted title update" },
    });
    await expect(app.getByText("SSE inserted title update")).toBeVisible({
      timeout: 10_000,
    });
    await expect(app.locator(".attempt-details")).toHaveCount(1);

    // Release ISSUE-2 attempt by finishing it -> focused row disappears and focus moves to section heading.
    await page.route("**/api/board", async (route) => {
      const resp = await route.fetch();
      const body = await resp.json();
      body.active_attempts = body.active_attempts.filter(
        (a: any) => a.issue_display_id !== "ISSUE-2",
      );
      body.attempt_gates = body.attempt_gates.filter(
        (g: any) => g.issue_display_id !== "ISSUE-2",
      );
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        headers: { ETag: '"synthetic-removed-issue-2"' },
        body: JSON.stringify(body),
      });
    });

    await fixture.call("update_issue", {
      issue_id: "ISSUE-6",
      expected_version: 2,
      changes: { title: "Trigger removal refresh" },
    });
    await expect(app.locator(".attempt-row")).toHaveCount(1, { timeout: 10_000 });
    await expect(
      app.getByRole("heading", { name: /Active \(leased\) attempts/ }),
    ).toBeFocused();
  } finally {
    await fixture.close();
  }
});

test("overview handles 100 vs 101 boundary and responsive viewports without overflow", async ({
  binary,
  page,
}) => {
  for (const kind of ["100", "101"] as const) {
    const fixture = await BoardFixture.create(binary, kind);
    const app = page.locator("#board-app");
    try {
      await page.goto(fixture.url);
      await expect(app.locator(".connection")).toHaveText("Live");
      await app.getByRole("link", { name: "Graph" }).click();
      await expect(app.locator(".graph-node-row")).toHaveCount(100);
      if (kind === "101") {
        await expect(app.locator(".truncation")).toBeVisible();
      } else {
        await expect(app.locator(".truncation")).toHaveCount(0);
      }
      for (const width of [390, 1440]) {
        await page.setViewportSize({ width, height: 900 });
        expect(
          await page.evaluate(
            () => document.documentElement.scrollWidth <= innerWidth,
          ),
        ).toBe(true);
      }
    } finally {
      await fixture.close();
    }
  }
});
