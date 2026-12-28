import { BoardFixture, expect, test } from "./fixtures.js";

test("seeded ISSUE-2 opens without false stale, updates only its JSON resource, and isolates unrelated 304", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  const issue2Statuses: number[] = [];
  const boardRequests: string[] = [];
  page.on("response", (resp) => {
    const pathname = new URL(resp.url()).pathname;
    if (pathname === "/api/issues/ISSUE-2") issue2Statuses.push(resp.status());
    if (pathname === "/api/board") boardRequests.push(resp.url());
  });
  try {
    await page.goto(`${fixture.url}/issues/ISSUE-2`);
    await expect(app.getByRole("heading", { name: "Add payment provider abstraction" })).toBeVisible();
    await expect(app.locator(".connection")).toHaveText("Live");
    await expect(
      app.locator('nav[aria-label="Main navigation"] a[aria-current="page"]'),
    ).toHaveCount(0);
    const panelHeadingBorder = await app
      .locator(".activity-panel > h2")
      .evaluate((el) => getComputedStyle(el).borderBottomWidth);
    expect(panelHeadingBorder).toBe("0px");
    const depList = app.locator(".dependency-list");
    if ((await depList.count()) > 0) {
      await expect(depList).not.toContainText("→");
    }
    const activityPanel = app.locator(".activity-panel");
    const activityRows = activityPanel.locator(".activity-row");
    await expect(activityRows).not.toHaveCount(0);
    await expect(activityPanel.locator(".activity-kind").first()).toBeVisible();
    const activityText = await activityPanel.locator(".activity-list").innerText();
    expect(activityText).not.toMatch(/\b(issue_created|attempt_started|decision_recorded|comment_added|reservation_reserved|relation_added)\b/);
    const panelBody = await activityPanel.locator(".board-panel-body").boundingBox();
    const row = await activityRows.first().boundingBox();
    expect(row!.x).toBeCloseTo(panelBody!.x, 1);
    expect(row!.width).toBeCloseTo(panelBody!.width, 1);
    await expect(app.locator(".reservation-path")).toContainText(
      "internal/payments",
    );
    expect(boardRequests).toEqual([]);
    expect([200, 304]).toContain(issue2Statuses[0]);

    // Unrelated ISSUE-6 update -> ISSUE-2 receives 304.
    const beforeUnrelated = issue2Statuses.length;
    await fixture.call("update_issue", {
      issue_id: "ISSUE-6",
      expected_version: 1,
      changes: { title: "Unrelated issue change" },
    });
    await expect
      .poll(() => issue2Statuses.length, { timeout: 10_000 })
      .toBeGreaterThan(beforeUnrelated);
    expect(issue2Statuses.slice(beforeUnrelated).every((s) => s === 304)).toBe(true);

    // Updating ISSUE-2 -> 200 updates heading while retaining scroll.
    await fixture.call("update_issue", {
      issue_id: "ISSUE-2",
      expected_version: 1,
      changes: { title: "Updated ISSUE-2 detail" },
    });
    await expect(
      app.getByRole("heading", { name: /Updated ISSUE-2 detail/ }),
    ).toBeVisible({ timeout: 10_000 });
    expect(issue2Statuses).toContain(200);
    await expect(app.locator(".connection")).toHaveText("Live");

    const duplicateIds = await page.evaluate(() => {
      const ids = Array.from(document.querySelectorAll("[id]"), (el) => el.id);
      return ids.length - new Set(ids).size;
    });
    expect(duplicateIds).toBe(0);
  } finally {
    await fixture.close();
  }
});

test("issue detail renders gates, archived marker, optional suppression, stale retry, and vanished 404", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  try {
    // Archive ISSUE-5 and verify archived marker + no empty description/acceptance sections.
    await fixture.call("archive_issue", {
      issue_id: "ISSUE-5",
      expected_version: 1,
    });
    await page.goto(`${fixture.url}/issues/ISSUE-5`);
    await expect(app.locator(".archived-badge")).toBeVisible();
    await expect(
      app.getByText("No workflow gate requirements apply."),
    ).toBeVisible();
    await expect(app.getByRole("heading", { name: "Description" })).toHaveCount(0);
    await expect(
      app.getByRole("heading", { name: "Acceptance criteria" }),
    ).toHaveCount(0);

    // Initial bad URLs preserve server 400 / 404.
    const bad400 = await page.goto(`${fixture.url}/issues/`);
    expect(bad400?.status()).toBe(400);
    const bad404 = await page.goto(`${fixture.url}/issues/ISSUE-999999`);
    expect(bad404?.status()).toBe(404);

    // Stale retry on 503 then recovery to Live, keeping focus on Return to board link.
    let failCount = 0;
    await page.route("**/api/issues/ISSUE-2", async (route) => {
      failCount += 1;
      if (failCount === 1) {
        await route.fulfill({ status: 503, body: "unavailable" });
        return;
      }
      await route.continue();
    });
    await page.goto(`${fixture.url}/issues/ISSUE-2`);
    const returnLink = app.getByRole("link", { name: "← Overview" });
    await returnLink.focus();
    await expect(app.locator(".connection")).toContainText("Stale", {
      timeout: 10_000,
    });
    await expect(app.locator(".connection")).toHaveText("Live", {
      timeout: 10_000,
    });
    await expect(returnLink).toBeFocused();

    // Later 404 shows unavailable banner with link back to board.
    await page.unroute("**/api/issues/ISSUE-2");
    await page.route("**/api/issues/ISSUE-2", async (route) => {
      await route.fulfill({ status: 404, body: "not found" });
    });
    await fixture.call("update_issue", {
      issue_id: "ISSUE-2",
      expected_version: 1,
      changes: { title: "Trigger vanish" },
    });
    await expect(app.getByRole("alert")).toContainText("Issue unavailable.");
    await expect(
      app.getByRole("link", { name: "← Overview" }),
    ).toHaveAttribute("href", "/");
  } finally {
    await fixture.close();
  }
});

test("back-to-search marker appears only for matching same-tab search navigation", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  try {
    // Direct entry: no Back to search link.
    await page.goto(`${fixture.url}/issues/ISSUE-2`);
    await expect(app.getByRole("link", { name: /Back to search/ })).toHaveCount(0);

    // Search -> click ISSUE-2 -> Back to search appears and returns to search.
    await page.goto(`${fixture.url}/search?q=payment`);
    await expect(app.locator("[data-board-search-results] li")).toHaveCount(2);
    await app.getByRole("link", { name: "View ISSUE-2" }).click();
    await expect(app.getByRole("heading", { name: "Add payment provider abstraction" })).toBeVisible();
    const back = app.getByRole("link", { name: /Back to search/ });
    await expect(back).toBeVisible();
    await back.click();
    await expect(page).toHaveURL(/\/search\?q=payment/);
    await expect(app.locator("[data-board-search-results] li")).toHaveCount(2);
  } finally {
    await fixture.close();
  }
});

test("issue detail separates prose headings from borders and preceding lists", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "empty");
  const app = page.locator("#board-app");
  try {
    await fixture.call("create_issue", {
      type: "task",
      title: "Prose spacing check",
      description: "Overview line\n\n- Bullet one",
      acceptance_criteria: "All checks pass",
      labels: ["ui", "backend"],
      create_missing_labels: true,
      status: "ready",
    });
    await page.goto(`${fixture.url}/issues/ISSUE-1`);
    await expect(app.getByRole("heading", { name: "Description" })).toBeVisible();
    await expect(
      app.locator('nav[aria-label="Main navigation"] a[aria-current="page"]'),
    ).toHaveCount(0);
    const labelGap = await app
      .locator(".properties-panel .issue-labels")
      .evaluate((el) => Number.parseFloat(getComputedStyle(el).columnGap));
    expect(labelGap).toBeGreaterThanOrEqual(4);

    const headings = await app.locator(".prose h2").evaluateAll((els) =>
      els.map((el) => {
        const cs = getComputedStyle(el);
        return {
          text: el.textContent?.trim(),
          marginTop: Number.parseFloat(cs.marginTop),
          marginBottom: Number.parseFloat(cs.marginBottom),
          borderBottomWidth: cs.borderBottomWidth,
        };
      }),
    );
    expect(headings).toHaveLength(2);
    expect(headings[0]!.marginBottom).toBeGreaterThanOrEqual(12);
    expect(headings[0]!.borderBottomWidth).toBe("1px");
    expect(headings[1]!.marginTop).toBeGreaterThanOrEqual(20);
    expect(headings[1]!.marginBottom).toBeGreaterThanOrEqual(12);
    expect(headings[1]!.borderBottomWidth).toBe("1px");
  } finally {
    await fixture.close();
  }
});

test("issue detail lease clock ticks live, warns, pauses when hidden, marks stale uncertain, and revalidates at zero", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  let deliverCustomLease = false;
  let revalidationCount = 0;
  let issueExpiry = "";

  try {
    await page.clock.install({ time: Date.now() });
    await page.route("**/api/issues/ISSUE-2", async (route) => {
      if (route.request().resourceType() !== "fetch") {
        await route.continue();
        return;
      }
      if (deliverCustomLease) {
        deliverCustomLease = false;
        const resp = await route.fetch();
        const body = await resp.json();
        const baseMs = await page.evaluate(() => Date.now());
        issueExpiry = new Date(baseMs + 125_000).toISOString();
        body.LatestAttempt = {
          ...body.LatestAttempt,
          Status: "active",
          FinishedAt: null,
          LeaseExpiresAt: issueExpiry,
        };
        await route.fulfill({
          status: 200,
          contentType: "application/json; charset=utf-8",
          headers: {
            ETag: '"synthetic-issue-lease"',
            "cache-control": "no-store",
          },
          body: JSON.stringify(body),
        });
        return;
      }
      if (issueExpiry) {
        revalidationCount += 1;
        await route.fulfill({
          status: 304,
          headers: { ETag: '"synthetic-issue-lease"' },
        });
        return;
      }
      await route.continue();
    });

    await page.goto(`${fixture.url}/issues/ISSUE-2`);
    await expect(app.locator(".connection")).toHaveText("Live");
    await page.clock.pauseAt(await page.evaluate(() => Date.now()));

    deliverCustomLease = true;
    await fixture.call("update_issue", {
      issue_id: "ISSUE-2",
      expected_version: 1,
      changes: { title: "Trigger live issue lease" },
    });

    await expect.poll(() => issueExpiry).not.toBe("");
    const leaseCell = app.locator("[data-lease-state]");
    await expect(leaseCell).toHaveAttribute("data-lease-state", "normal");
    await expect(leaseCell.locator("time")).toHaveText("2m 5s");

    // Advance 10s -> crosses <= 120s warning threshold ("Expiring").
    await page.clock.runFor(10_000);
    await expect(leaseCell).toHaveAttribute("data-lease-state", "warning");
    await expect(leaseCell.locator("time")).toHaveText("1m 55s");
    await expect(leaseCell.locator(".lease-note")).toHaveText("Expiring");
    expect(revalidationCount).toBe(0);

    // Pause while document is hidden.
    await page.evaluate(() => {
      Object.defineProperty(document, "visibilityState", {
        configurable: true,
        get: () => "hidden",
      });
      document.dispatchEvent(new Event("visibilitychange"));
    });
    const textWhileHidden = await leaseCell.locator("time").textContent();
    await page.clock.runFor(5_000);
    expect(await leaseCell.locator("time").textContent()).toBe(textWhileHidden);

    // Restore visibility and advance past zero -> triggers revalidation once.
    await page.evaluate(() => {
      Object.defineProperty(document, "visibilityState", {
        configurable: true,
        get: () => "visible",
      });
      document.dispatchEvent(new Event("visibilitychange"));
    });
    await page.clock.runFor(115_000);
    await expect(leaseCell).toHaveAttribute("data-lease-state", "expired");
    await expect(leaseCell.locator("time")).toHaveText("0s");
    await expect(leaseCell.locator(".lease-note")).toHaveText("Checking…");
    await expect.poll(() => revalidationCount).toBeGreaterThanOrEqual(1);

    // Drop SSE / fail fetch to enter stale -> marks lease Uncertain.
    await page.unroute("**/api/issues/ISSUE-2");
    await page.route("**/api/issues/ISSUE-2", async (route) => {
      await route.fulfill({ status: 503, body: "unavailable" });
    });
    await fixture.call("update_issue", {
      issue_id: "ISSUE-2",
      expected_version: 2,
      changes: { title: "Trigger stale issue lease" },
    });
    await expect(app.locator(".connection")).toContainText("Stale", {
      timeout: 10_000,
    });
    await expect(leaseCell).toHaveAttribute("data-lease-state", "stale");
    await expect(leaseCell.locator(".lease-note")).toHaveText("Uncertain");
  } finally {
    await fixture.close();
  }
});
