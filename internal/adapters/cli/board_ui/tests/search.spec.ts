import { BoardFixture, expect, test } from "./fixtures.js";

test("direct search hydrates server seed without extra /api/search or stuck Searching", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  const searchRequests: string[] = [];
  const eventsRequests: string[] = [];
  page.on("request", (req) => {
    const url = new URL(req.url());
    if (url.pathname === "/api/search") searchRequests.push(req.url());
    if (url.pathname === "/api/events") eventsRequests.push(req.url());
  });
  try {
    await page.goto(`${fixture.url}/search?q=payment`);
    await expect(app.locator("[data-board-search-results] li")).toHaveCount(2);
    await expect(app.locator("[data-board-search-status]")).not.toContainText(
      "Searching",
    );
    await expect(app.locator("[data-board-search-status]")).toContainText(
      "2 results",
    );
    expect(searchRequests).toEqual([]);
    expect(eventsRequests).toHaveLength(1);
    const duplicateIds = await page.evaluate(() => {
      const ids = Array.from(document.querySelectorAll("[id]"), (el) => el.id);
      return ids.length - new Set(ids).size;
    });
    expect(duplicateIds).toBe(0);
  } finally {
    await fixture.close();
  }
});

test("empty query resets without API call; direct ISSUE-N and ULID queries work", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  const searchRequests: string[] = [];
  page.on("request", (req) => {
    if (new URL(req.url()).pathname === "/api/search") {
      searchRequests.push(req.url());
    }
  });
  try {
    await page.goto(`${fixture.url}/search`);
    await expect(app.locator("[data-board-search-status]")).toContainText(
      "Enter a query",
    );
    expect(searchRequests).toEqual([]);

    await app.getByLabel("Search query").fill("   ");
    await app.getByLabel("Search query").press("Enter");
    expect(searchRequests).toEqual([]);

    // Direct ISSUE-N match
    await app.getByLabel("Search query").fill("ISSUE-2");
    await app.getByLabel("Search query").press("Enter");
    await expect(app.locator("[data-board-search-results] li").first()).toContainText(
      "ISSUE-2",
    );
    expect(searchRequests).toHaveLength(1);

    // Direct ULID match
    const issues = await fixture.call("list_issues", {});
    const issue2 = issues.items.find((i: any) => i.display_id === "ISSUE-2");
    await app.getByLabel("Search query").fill(issue2.id);
    await app.getByLabel("Search query").press("Enter");
    await expect(app.locator("[data-board-search-results] li").first()).toContainText("ISSUE-2");
    expect(searchRequests).toHaveLength(2);
  } finally {
    await fixture.close();
  }
});

test("multi-type URL preserved, abort races drop stale responses, history restores", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  try {
    await fixture.call("add_comment", {
      issue_id: "ISSUE-2",
      content: "multitype_unique_token",
    });

    await page.goto(
      `${fixture.url}/search?q=multitype_unique_token&entity_type=issue&entity_type=comment`,
    );
    await expect(app.locator(".search-multi-note")).toContainText(
      "issue, comment",
    );
    await expect(app.locator("[data-board-search-results] li")).toHaveCount(1);

    // Abort race: slow first request vs fast second request.
    let releaseSlow!: () => void;
    const slowGate = new Promise<void>((resolve) => {
      releaseSlow = resolve;
    });
    await page.route("**/api/search?*", async (route) => {
      const url = new URL(route.request().url());
      if (url.searchParams.get("q") === "slow_query") {
        await slowGate;
        await route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify({
            results: [
              {
                entity_type: "issue",
                entity_id: "SLOW-1",
                title: "Stale slow result",
                snippet: "should be ignored",
                score: 1,
                issue_id: "ISSUE-1",
              },
            ],
            next_cursor: null,
            has_more: false,
          }),
        });
        return;
      }
      if (url.searchParams.get("q") === "fast_query") {
        await route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify({
            results: [
              {
                entity_type: "issue",
                entity_id: "FAST-1",
                title: "Winning fast result",
                snippet: "fresh",
                score: 1,
                issue_id: "ISSUE-2",
              },
            ],
            next_cursor: null,
            has_more: false,
          }),
        });
        return;
      }
      await route.continue();
    });

    await app.getByLabel("Search query").fill("slow_query");
    await app.getByLabel("Search query").press("Enter");
    await app.getByLabel("Search query").fill("fast_query");
    await app.getByLabel("Search query").press("Enter");
    await expect(app.getByText("Winning fast result")).toBeVisible();
    releaseSlow();
    await page.waitForTimeout(200);
    await expect(app.getByText("Stale slow result")).toHaveCount(0);
    await expect(app.getByText("Winning fast result")).toBeVisible();

    // Back/Forward restores committed query without extra pushState.
    await page.goBack();
    await expect(app.getByLabel("Search query")).toHaveValue("slow_query");
    await page.goBack();
    await expect(app.getByLabel("Search query")).toHaveValue(
      "multitype_unique_token",
    );
    await expect(app.locator(".search-multi-note")).toContainText(
      "issue, comment",
    );
  } finally {
    await fixture.close();
  }
});

test("deduplication, append retry retaining rows, 400 safe error, and hostile/orphan rendering", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  try {
    await page.goto(`${fixture.url}/search`);
    let page2Calls = 0;
    let initialErrorCalls = 0;

    await page.route("**/api/search?*", async (route) => {
      const url = new URL(route.request().url());
      const q = url.searchParams.get("q") ?? "";
      const cursor = url.searchParams.get("cursor") ?? "";
      if (q === "bad_400") {
        await route.fulfill({
          status: 400,
          contentType: "application/json",
          body: JSON.stringify({ error: "invalid entity type filter" }),
        });
        return;
      }
      if (q === "flaky_500") {
        initialErrorCalls += 1;
        if (initialErrorCalls === 1) {
          await route.fulfill({
            status: 500,
            contentType: "application/json",
            body: JSON.stringify({ error: "internal" }),
          });
          return;
        }
        await route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify({
            results: [
              {
                entity_type: "comment",
                entity_id: "RECOVERED-1",
                title: "Recovered result",
                snippet: "ok",
                score: 1,
                issue_id: null,
              },
            ],
            next_cursor: null,
            has_more: false,
          }),
        });
        return;
      }
      if (q === "paged" && !cursor) {
        await route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify({
            results: [
              {
                entity_type: "issue",
                entity_id: "ID-1",
                title: "Row One",
                snippet: "[safe] </mark><script>window.__xss=1</script>",
                score: 1,
                issue_id: "ISSUE-2",
                issue_display_id: "ISSUE-2",
              },
              {
                entity_type: "comment",
                entity_id: "ORPHAN-1",
                title: "Orphan Row",
                snippet: "no link",
                score: 0.9,
              },
            ],
            next_cursor: "cur-2",
            has_more: true,
          }),
        });
        return;
      }
      if (q === "paged" && cursor === "cur-2") {
        page2Calls += 1;
        if (page2Calls === 1) {
          await route.fulfill({ status: 500, body: "boom" });
          return;
        }
        await route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify({
            results: [
              // Duplicate of ID-1 must be deduplicated.
              {
                entity_type: "issue",
                entity_id: "ID-1",
                title: "Duplicate Row One",
                snippet: "dup",
                score: 0.8,
                issue_id: "ISSUE-2",
              },
              {
                entity_type: "decision",
                entity_id: "ID-2",
                title: "Row Two",
                snippet: "second page",
                score: 0.7,
                issue_id: "ISSUE-2",
              },
            ],
            next_cursor: null,
            has_more: false,
          }),
        });
        return;
      }
      await route.continue();
    });

    // 400 safe error
    await app.getByLabel("Search query").fill("bad_400");
    await app.getByLabel("Search query").press("Enter");
    await expect(app.locator("[data-board-search-status]")).toContainText(
      "invalid entity type filter",
    );

    // 500 error + retry
    await app.getByLabel("Search query").fill("flaky_500");
    await app.getByLabel("Search query").press("Enter");
    await expect(app.locator("[data-board-search-status]")).toContainText(
      "Search temporarily unavailable",
    );
    await app.getByRole("button", { name: "Retry" }).click();
    await expect(app.getByText("Recovered result")).toBeVisible();

    // Paged results + hostile snippet + orphan + append failure retains rows + dedupe
    await app.getByLabel("Search query").fill("paged");
    await app.getByLabel("Search query").press("Enter");
    await expect(app.locator("[data-board-search-results] li")).toHaveCount(2);
    expect(await page.evaluate(() => (window as any).__xss ?? null)).toBeNull();
    await expect(
      app.locator("[data-board-search-results] li").nth(1).locator("a"),
    ).toHaveCount(0);

    await app.getByRole("button", { name: "Load more" }).click();
    await expect(app.getByRole("button", { name: "Retry load more" })).toBeVisible();
    await expect(app.locator("[data-board-search-results] li")).toHaveCount(2);

    await app.getByRole("button", { name: "Retry load more" }).click();
    await expect(app.locator("[data-board-search-results] li")).toHaveCount(3);
    await expect(app.locator("[data-board-search-status]")).toContainText(
      "3 results",
    );
  } finally {
    await fixture.close();
  }
});

test("include_archived=true query parameter is preserved on /search", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  const seenParams: string[] = [];
  page.on("request", (req) => {
    const url = new URL(req.url());
    if (url.pathname === "/api/search") {
      seenParams.push(url.searchParams.get("include_archived") ?? "");
    }
  });
  try {
    await page.goto(`${fixture.url}/search?q=payment&include_archived=true`);
    await expect(app.getByText("Including archived records.")).toBeVisible();
    await app.getByLabel("Search query").fill("webhook");
    await app.getByLabel("Search query").press("Enter");
    await expect.poll(() => seenParams.length).toBe(1);
    expect(seenParams[0]).toBe("true");
  } finally {
    await fixture.close();
  }
});

test("archived switch responds to keyboard and clearing resets results", async ({ binary, page }) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  const requests: string[] = [];
  page.on("request", (req) => { if (new URL(req.url()).pathname === "/api/search") requests.push(req.url()); });
  try {
    await page.goto(`${fixture.url}/search?q=payment`);
    const toggle = app.getByRole("switch", { name: "Include archived" });
    await toggle.focus();
    await page.keyboard.press("Space");
    await expect(toggle).toHaveAttribute("data-state", "checked");
    await expect.poll(() => requests.length).toBe(1);
    expect(new URL(requests[0]!).searchParams.get("include_archived")).toBe("true");
    await expect(page).toHaveURL(/include_archived=true/);
    await app.getByLabel("Search query").fill("");
    await expect(app.locator("[data-board-search-results] li")).toHaveCount(0);
    expect(requests).toHaveLength(1);
  } finally { await fixture.close(); }
});

test("search live-update banner ignores initial ready, preserves draft typing and focus, and refreshes committed query", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  const searchQueries: string[] = [];
  page.on("request", (req) => {
    const url = new URL(req.url());
    if (url.pathname === "/api/search") {
      searchQueries.push(url.searchParams.get("q") ?? "");
    }
  });
  try {
    await page.goto(`${fixture.url}/search?q=payment`);
    await expect(app.locator(".connection")).toHaveText("Live");
    await expect(app.locator("[data-board-search-results] li")).toHaveCount(2);
    // Initial SSE ready handshake must NOT show a false live-update banner.
    await expect(app.locator("[data-live-updates-banner]")).toHaveCount(0);

    const input = app.getByLabel("Search query");
    await input.focus();
    await input.fill("unsubmitted draft");

    await fixture.call("update_issue", {
      issue_id: "ISSUE-6",
      expected_version: 1,
      changes: { title: "Updated during active search" },
    });

    const banner = app.locator("[data-live-updates-banner]");
    await expect(banner).toBeVisible({ timeout: 10_000 });
    await expect(banner).toContainText("New project updates available");
    await expect(input).toHaveValue("unsubmitted draft");
    await expect(input).toBeFocused();
    await expect(app.locator("[data-board-search-results] li")).toHaveCount(2);

    await banner.getByRole("button", { name: "Refresh" }).click();
    await expect(banner).toHaveCount(0);
    await expect.poll(() => searchQueries.length).toBe(1);
    expect(searchQueries[0]).toBe("payment");
  } finally {
    await fixture.close();
  }
});
