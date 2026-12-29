import { BoardFixture, expect, test } from "./fixtures.js";

test("orders reviews oldest-first by default and updates server-evaluated freshness across stale, replaced, and closed states", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "empty");
  const app = page.locator("#board-app");
  const requests: { method: string; path: string }[] = [];
  page.on("request", (req) => {
    requests.push({ method: req.method(), path: new URL(req.url()).pathname });
  });

  try {
    await fixture.plan(
      [
        { ref: "r1", type: "task", title: "Older review target", status: "review", priority: "high" },
        { ref: "r2", type: "bug", title: "Newer review target", status: "review", priority: "medium" },
      ],
      [],
    );
    const getIssue = async (id: string) =>
      fixture.call("get_issue", { issue_id: id });
    const getLatestEvent = async () =>
      (await fixture.call("get_project", {})).latest_event_id as number;

    const i1 = await getIssue("ISSUE-1");
    const req1 = await fixture.call("create_review_request", {
      issue_id: "ISSUE-1",
      target_issue_version: i1.version,
      target_event_id: await getLatestEvent(),
    });
    // Ensure distinct created_at ordering for oldest-first vs newest-first.
    await new Promise((resolve) => setTimeout(resolve, 20));
    const i2 = await getIssue("ISSUE-2");
    const req2 = await fixture.call("create_review_request", {
      issue_id: "ISSUE-2",
      target_issue_version: i2.version,
      target_event_id: await getLatestEvent(),
    });

    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");

    const rows = app.locator(".review-row");
    await expect(rows).toHaveCount(2);
    // Default order is Oldest first: ISSUE-1 before ISSUE-2.
    await expect(rows.nth(0)).toContainText("ISSUE-1");
    await expect(rows.nth(1)).toContainText("ISSUE-2");
    await expect(rows.nth(0).locator('[data-review-freshness="fresh"]')).toHaveText("Fresh");
    await expect(rows.nth(1).locator('[data-review-freshness="fresh"]')).toHaveText("Fresh");
    await expect(rows.nth(0).locator(".review-meta")).toContainText(`v${i1.version}`);
    await expect(rows.nth(0).locator(".review-meta")).toContainText(/ago$/);

    // At 390px mobile, ReviewRow expand toggle sits pinned near the top-right corner.
    await page.setViewportSize({ width: 390, height: 844 });
    const rowBox = await rows.nth(0).boundingBox();
    const toggleBox = await rows.nth(0).locator(".row-toggle").boundingBox();
    expect(toggleBox!.y - rowBox!.y).toBeLessThan(28);
    await page.setViewportSize({ width: 1280, height: 900 });

    // Toggle Newest first -> ISSUE-2 before ISSUE-1, then back to Oldest first.
    await app.getByRole("button", { name: "Newest first" }).click();
    await expect(rows.nth(0)).toContainText("ISSUE-2");
    await expect(rows.nth(1)).toContainText("ISSUE-1");
    await app.getByRole("button", { name: "Oldest first" }).click();
    await expect(rows.nth(0)).toContainText("ISSUE-1");

    // Expand details to inspect target freshness, version, and event.
    await app.getByRole("button", { name: `Expand review ${req1.id}` }).click();
    await expect(rows.nth(0)).toContainText("Target freshness");
    await expect(rows.nth(0)).toContainText("frozen target matches current issue state");
    await expect(rows.nth(0)).toContainText("Target event");

    // Adding a comment does not change issue version, yet server marks target stale.
    await fixture.call("add_comment", {
      issue_id: "ISSUE-1",
      content: "Review target drifted without version bump",
    });
    const i1After = await getIssue("ISSUE-1");
    expect(i1After.version).toBe(i1.version);

    const row1 = app.locator(".review-row").filter({ hasText: "ISSUE-1" });
    const row2 = app.locator(".review-row").filter({ hasText: "ISSUE-2" });
    await expect(row1.locator('[data-review-freshness="stale"]')).toHaveText("Stale target");
    await expect(row2.locator('[data-review-freshness="fresh"]')).toHaveText("Fresh");

    // Replace stale request -> superseded request disappears, fresh successor appears.
    const replaced = await fixture.call("replace_review_request", {
      predecessor_request_id: req1.id,
      predecessor_expected_version: req1.version,
      target_issue_version: i1After.version,
      target_event_id: await getLatestEvent(),
      idempotency_key: "e2e-fresh-replace-1",
    });
    const successorId: string = replaced.successor.id;
    await expect(app.locator(`[data-review-id="${req1.id}"]`)).toHaveCount(0);
    await expect(
      app.locator(`[data-review-id="${successorId}"] [data-review-freshness="fresh"]`),
    ).toHaveText("Fresh");

    // Cancel ISSUE-2 request -> closed request disappears from open list.
    await fixture.call("cancel_review_request", {
      review_request_id: req2.id,
      expected_version: req2.version,
    });
    await expect(app.locator(`[data-review-id="${req2.id}"]`)).toHaveCount(0);
    await expect(app.locator(".review-row")).toHaveCount(1);

    // Strictly GET requests and zero per-review /api/issues/* fetches.
    expect(requests.every((r) => r.method === "GET")).toBe(true);
    expect(requests.some((r) => r.path.startsWith("/api/issues/"))).toBe(false);
  } finally {
    await fixture.close();
  }
});

test("degrades missing server freshness to unknown and shows truncation note across light/dark themes", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "empty");
  const app = page.locator("#board-app");

  try {
    await fixture.plan(
      [{ ref: "r1", type: "task", title: "Unknown freshness review", status: "review", priority: "high" }],
      [],
    );
    const i1 = await fixture.call("get_issue", { issue_id: "ISSUE-1" });
    const latestEvent = (await fixture.call("get_project", {})).latest_event_id;
    const req1 = await fixture.call("create_review_request", {
      issue_id: "ISSUE-1",
      target_issue_version: i1.version,
      target_event_id: latestEvent,
    });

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
      body.truncation.review_requests = true;
      for (const review of body.review_requests) {
        delete review.target_freshness;
      }
      const responseHeaders: Record<string, string> = {
        "cache-control": "no-store",
      };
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

    await page.goto(fixture.url);
    const row = app.locator(`[data-review-id="${req1.id}"]`);
    await expect(row.locator('[data-review-freshness="unknown"]')).toHaveText(
      "Freshness unknown",
    );
    await expect(
      app.getByText("Showing the first 100 review requests."),
    ).toBeVisible();
    await expect(
      app.getByText("Oldest-first ordering applies to the displayed bounded window."),
    ).toBeVisible();

    await app.getByRole("button", { name: `Expand review ${req1.id}` }).click();
    await expect(row).toContainText("server did not report target freshness");

    for (const width of [390, 1440]) {
      await page.setViewportSize({ width, height: 900 });
      for (const theme of ["Light", "Dark"] as const) {
        await app.getByRole("radio", { name: theme }).click();
        expect(
          await page.evaluate(
            () => document.documentElement.scrollWidth <= innerWidth,
          ),
          `overflow at ${width}px (${theme})`,
        ).toBe(true);
      }
    }
  } finally {
    await fixture.close();
  }
});
