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
    await expect(app.getByRole("heading", { name: "Status board" })).toBeVisible();
    await expect(app.locator(".connection")).toHaveText("Live");

    // Seeded fixture has 1 issue with effective_status=blocked (ISSUE-4),
    // and 2 blocked rows if both ISSUE-3 (dep) and ISSUE-4 (manual) appear in blocked_issues.
    await expect(app.locator('[data-status="blocked"] .status-count-value')).toHaveText("1");
    await expect(app.locator(".attempt-row")).toHaveCount(2);

    // No per-row fetches; only /api/board and eager /api/changes badge check!
    expect(apiRequests.every((p) => p === "/api/board" || p === "/api/changes")).toBe(true);
    expect(sseRequests).toHaveLength(1);

    // Entry points sit immediately below Active attempts, above Blocked issues and Review requests.
    const panelOrder = await app.locator(".overview-stack > *").evaluateAll((els) =>
      els.map((el) => {
        if (el.hasAttribute("data-entry-points-panel")) return "entry-points";
        if (el.hasAttribute("data-resource-lookup-details")) return "resource-lookup";
        return el.querySelector("h2")?.textContent?.trim() ?? "";
      }),
    );
    const attemptsIdx = panelOrder.findIndex((label) => label.startsWith("Active attempts"));
    const entryIdx = panelOrder.indexOf("entry-points");
    const blockedIdx = panelOrder.findIndex((label) => label.startsWith("Blocked issues"));
    const reviewsIdx = panelOrder.findIndex((label) => label.startsWith("Review requests"));
    expect(attemptsIdx).toBeGreaterThanOrEqual(0);
    expect(entryIdx).toBe(attemptsIdx + 1);
    expect(blockedIdx).toBeGreaterThan(entryIdx);
    expect(reviewsIdx).toBeGreaterThan(entryIdx);

    // Header project identity fallback shows short project_id when project_name is unset.
    await expect(app.locator("[data-project-identity]")).toHaveText(
      fixture.projectId.slice(0, 8),
    );
    await expect(page).toHaveTitle("Overview — Rhizome");

    // Expand ISSUE-2 disclosure and verify grouped reservation path.
    await app.getByRole("button", { name: "Expand ISSUE-2" }).click();
    await expect(app.locator(".res-path")).toContainText("internal/payments");

    // Hash toggle to #graph keeps single /api/events SSE stream mounted and updates title.
    await app.getByRole("link", { name: "Graph", exact: true }).click();
    await expect(
      app.getByRole("heading", { name: "Planning graph", exact: true }),
    ).toBeVisible();
    await expect(page).toHaveTitle("Graph — Rhizome");
    await expect(app.locator(".graph-node-row")).toHaveCount(6);
    expect(sseRequests).toHaveLength(1);

    // Hash toggle to #issues updates title too.
    await app.getByRole("link", { name: "Issues", exact: true }).click();
    await expect(page).toHaveTitle("Issues — Rhizome");

    // Pure hash change back to Overview (note: BoardShell's href="/" triggers a document reload).
    await page.goBack();
    await page.goBack();
    await expect(app.getByRole("heading", { name: "Status board" })).toBeVisible();
    await expect(page).toHaveTitle("Overview — Rhizome");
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

test("header displays project_name and syncs document.title across all views with overflow protection", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  const longName = "Rhizome Extremely Long Workspace Name For Truncation Check";
  try {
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
      body.project_name = longName;
      await route.fulfill({
        status: 200,
        contentType: "application/json; charset=utf-8",
        headers: { ETag: '"synthetic-project-name"', "cache-control": "no-store" },
        body: JSON.stringify(body),
      });
    });
    await page.route("**/api/issues/ISSUE-2", async (route) => {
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
      body.project_name = longName;
      await route.fulfill({
        status: 200,
        contentType: "application/json; charset=utf-8",
        headers: { ETag: '"synthetic-issue-project-name"', "cache-control": "no-store" },
        body: JSON.stringify(body),
      });
    });

    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");
    const identity = app.locator("[data-project-identity]");
    await expect(identity).toHaveText(longName);
    await expect(identity).toHaveAttribute("title", `${longName} (${fixture.projectId})`);
    await expect(page).toHaveTitle(`${longName} · Overview — Rhizome`);

    await app.getByRole("link", { name: "Issues", exact: true }).click();
    await expect(page).toHaveTitle(`${longName} · Issues — Rhizome`);

    await app.getByRole("link", { name: "Graph", exact: true }).click();
    await expect(page).toHaveTitle(`${longName} · Graph — Rhizome`);

    await page.goto(`${fixture.url}/issues/ISSUE-2`);
    await expect(app.locator(".connection")).toHaveText("Live");
    await expect(page).toHaveTitle(`ISSUE-2 · ${longName} — Rhizome`);

    await page.setViewportSize({ width: 320, height: 900 });
    await page.goto(fixture.url);
    await expect(identity).toHaveText(longName);
    expect(
      await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
    ).toBe(true);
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
      app.getByRole("heading", { name: /Active attempts/ }),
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
      await app.getByRole("link", { name: "Graph", exact: true }).click();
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
