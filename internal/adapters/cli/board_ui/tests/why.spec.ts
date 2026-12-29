import { BoardFixture, expect, test } from "./fixtures.js";

test("seeded overview explains dependency and manual blockers without changing effective status or making per-row fetches", async ({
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
    await expect(app.locator(".connection")).toHaveText("Live");

    // Only ISSUE-4 has effective_status=blocked; ISSUE-3 remains ready.
    await expect(app.locator('[data-status="blocked"] .status-count-value')).toHaveText("1");
    await expect(app.locator(".blocker-row")).toHaveCount(2);

    // ISSUE-3: dependency blocker, effective status stays ready, links to ISSUE-2, no parent ISSUE-1.
    const issue3Row = app
      .locator(".blocker-row")
      .filter({ has: page.locator('a[href="/issues/ISSUE-3"]') });
    await expect(issue3Row).toHaveAttribute("data-effective-status", "ready");
    await expect(issue3Row.locator(".blocker-status")).toHaveText("Ready");
    await expect(issue3Row.locator(".tag")).toHaveText(["Dependency"]);
    const sourceLink = issue3Row.locator('.reason-dep a[href="/issues/ISSUE-2"]');
    await expect(sourceLink).toHaveText("ISSUE-2");
    await expect(issue3Row.locator(".reason-dep")).toContainText("Add payment provider abstraction");
    await expect(issue3Row.locator(".reason-partial")).toHaveCount(0);
    await expect(issue3Row).not.toContainText("ISSUE-1");

    // ISSUE-4: manual blocker reason, no dependency text, no parent ISSUE-1.
    const issue4Row = app
      .locator(".blocker-row")
      .filter({ has: page.locator('a[href="/issues/ISSUE-4"]') });
    await expect(issue4Row).toHaveAttribute("data-effective-status", "blocked");
    await expect(issue4Row.locator(".blocker-status")).toHaveText("Blocked");
    await expect(issue4Row.locator(".reason-manual")).toHaveText(
      "waiting for the agreed maintenance window",
    );
    await expect(issue4Row.locator(".tag")).toHaveText(["Manual"]);
    await expect(issue4Row.locator(".reason-dep")).toHaveCount(0);
    await expect(issue4Row.locator(".reason-partial")).toHaveCount(0);
    await expect(issue4Row).not.toContainText("ISSUE-1");

    // No per-row /api/issues/* fetches on overview load.
    expect(apiRequests.every((p) => p === "/api/board" || p === "/api/changes")).toBe(true);
    expect(sseRequests).toHaveLength(1);

    // Clicking ISSUE-2 inside ISSUE-3's blocker explanation opens the source issue.
    await sourceLink.click();
    await expect(page).toHaveURL(`${fixture.url}/issues/ISSUE-2`);
  } finally {
    await fixture.close();
  }
});

test("combined manual and dependency blockers appear together without inferring blockers from parentage", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  try {
    await fixture.call("update_issue", {
      issue_id: "ISSUE-3",
      expected_version: 1,
      changes: {
        status: "blocked",
        blocked_reason: "Waiting for security sign-off",
      },
    });
    // Create a ready child task under epic ISSUE-1 with no blocks relation.
    await fixture.call("create_issue", {
      type: "task",
      parent_issue_id: "ISSUE-1",
      title: "Unblocked child task",
      status: "ready",
      priority: "medium",
    });

    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");

    const issue3Row = app
      .locator(".blocker-row")
      .filter({ has: page.locator('a[href="/issues/ISSUE-3"]') });
    await expect(issue3Row).toHaveAttribute("data-effective-status", "blocked");
    await expect(issue3Row.locator(".blocker-status")).toHaveText("Blocked");
    await expect(issue3Row.locator(".reason-manual")).toHaveText(
      "Waiting for security sign-off",
    );
    await expect(issue3Row.locator('.reason-dep a[href="/issues/ISSUE-2"]')).toBeVisible();
    await expect(issue3Row.locator(".tag")).toHaveText(["Manual", "Dependency"]);
    await expect(issue3Row).not.toContainText("ISSUE-1");

    // Ready child under ISSUE-1 must never appear in Blocked issues.
    await expect(app.locator(".blocker-row")).toHaveCount(2);
    await expect(app.locator(".blocker-row", { hasText: "Unblocked child task" })).toHaveCount(0);
  } finally {
    await fixture.close();
  }
});

test("missing blocker sources show remaining count and partial-data hint, escape hostile text, and fit responsive viewports", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  const pageErrors: string[] = [];
  page.on("pageerror", (error) => pageErrors.push(error.message || String(error)));

  const hostileReason = "<img src=x onerror=window.__xss=1>";
  try {
    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");

    await page.route("**/api/board", async (route) => {
      if (route.request().resourceType() !== "fetch") {
        await route.continue();
        return;
      }
      const resp = await route.fetch();
      const body = await resp.json();

      const epicNode = body.planning_graph.nodes.find((n: any) => n.display_id === "ISSUE-1");
      const issue3 = body.blocked_issues.find((i: any) => i.display_id === "ISSUE-3");
      const issue4 = body.blocked_issues.find((i: any) => i.display_id === "ISSUE-4");
      const issue5Node = body.planning_graph.nodes.find((n: any) => n.display_id === "ISSUE-5");

      // Mark planning graph truncated and add a non-blocking contains edge to ISSUE-3.
      body.planning_graph.truncated = true;
      if (epicNode && issue3) {
        body.planning_graph.edges.push({
          source_issue_id: epicNode.id,
          target_issue_id: issue3.id,
          type: "contains",
        });
      }

      // ISSUE-3: 1 visible blocks edge (ISSUE-2) + 2 missing sources, remains ready.
      if (issue3) {
        issue3.effective_status = "ready";
        issue3.is_blocked = true;
        issue3.is_claimable = false;
        issue3.unresolved_blocker_count = 3;
      }

      // ISSUE-4: hostile manual blocked_reason must be rendered as literal text.
      if (issue4) {
        issue4.blocked_reason = hostileReason;
      }

      // ISSUE-5: 0 visible blocks edges, 2 unresolved dependencies, remains ready.
      if (issue5Node) {
        body.blocked_issues.push({
          ...issue5Node,
          effective_status: "ready",
          is_blocked: true,
          is_claimable: false,
          unresolved_blocker_count: 2,
          blocked_reason: null,
        });
      }

      await route.fulfill({
        status: 200,
        contentType: "application/json; charset=utf-8",
        headers: { ETag: '"synthetic-partial-blockers"', "cache-control": "no-store" },
        body: JSON.stringify(body),
      });
    });

    // Trigger SSE refresh via an unrelated issue update.
    await fixture.call("update_issue", {
      issue_id: "ISSUE-6",
      expected_version: 1,
      changes: { title: "Trigger partial blocker snapshot" },
    });

    await expect(app.locator(".blocker-row")).toHaveCount(3, { timeout: 10_000 });

    // Partial subset (1 visible + 2 missing) on ISSUE-3.
    const issue3Row = app
      .locator(".blocker-row")
      .filter({ has: page.locator('a[href="/issues/ISSUE-3"]') });
    await expect(issue3Row).toHaveAttribute("data-effective-status", "ready");
    await expect(issue3Row.locator(".blocker-status")).toHaveText("Ready");
    await expect(issue3Row.locator('.reason-dep a[href="/issues/ISSUE-2"]')).toBeVisible();
    await expect(issue3Row.locator(".reason-dep")).toContainText(
      "plus 2 more unresolved dependencies",
    );
    await expect(issue3Row.locator(".reason-partial")).toHaveText(
      "Partial graph snapshot: 2 additional unresolved dependencies are outside the retained planning graph.",
    );
    await expect(issue3Row).not.toContainText("ISSUE-1");

    // Zero visible sources (2 missing) on ISSUE-5, no invented blocker link.
    const issue5Row = app
      .locator(".blocker-row")
      .filter({ has: page.locator('a[href="/issues/ISSUE-5"]') });
    await expect(issue5Row).toHaveAttribute("data-effective-status", "ready");
    await expect(issue5Row.locator(".blocker-status")).toHaveText("Ready");
    await expect(issue5Row.locator(".reason-dep")).toContainText(
      "Blocked by 2 unresolved dependencies",
    );
    await expect(issue5Row.locator(".reason-partial")).toHaveText(
      "Partial graph snapshot: 2 unresolved dependencies are outside the retained planning graph.",
    );
    await expect(issue5Row.locator("a")).toHaveCount(1);

    // Hostile manual reason escaped safely on ISSUE-4.
    const issue4Row = app
      .locator(".blocker-row")
      .filter({ has: page.locator('a[href="/issues/ISSUE-4"]') });
    await expect(issue4Row.locator(".reason-manual")).toHaveText(hostileReason);
    await expect(issue4Row.locator("img")).toHaveCount(0);
    expect(await page.evaluate(() => (window as any).__xss ?? null)).toBeNull();
    expect(pageErrors).toEqual([]);

    // No horizontal overflow at 390px and 1440px in both Light and Dark themes.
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
    await fixture.close();
  }
});
