import { BoardFixture, expect, test } from "./fixtures.js";

test("loads older activity and reservations independently, retries failures, merges live additions, and works on archived issues", async ({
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
      [{ ref: "t1", type: "task", title: "History issue", status: "ready", priority: "high" }],
      [],
    );
    for (let i = 1; i <= 24; i++) {
      await fixture.call("add_comment", {
        issue_id: "ISSUE-1",
        content: `Historical comment ${String(i).padStart(2, "0")}`,
      });
    }
    const claim = await fixture.call("claim_issue", {
      issue_id: "ISSUE-1",
      lease_seconds: 900,
    });
    const resources = Array.from({ length: 22 }, (_, i) => ({
      kind: "file",
      path: `internal/hist/file_${String(i + 1).padStart(2, "0")}.go`,
    }));
    await fixture.call("reserve_resources", {
      attempt_id: claim.attempt.id,
      lease_token: claim.lease_token,
      resources,
    });

    await page.goto(`${fixture.url}/issues/ISSUE-1`);
    await expect(app.locator(".connection")).toHaveText("Live");

    const activityRows = app.locator(".activity-row");
    const resRows = app.locator(".reservation-row");
    await expect(activityRows).toHaveCount(20);
    await expect(resRows).toHaveCount(20);

    // Activity timestamps always include YYYY-MM-DD HH:MM UTC.
    await expect(app.locator(".activity-time").first()).toHaveText(
      /^\d{4}-\d{2}-\d{2} \d{2}:\d{2} UTC$/,
    );

    // Entity-type filter bar calls GET /api/issues/{id}/activity?entity_type=... with fresh cursor.
    const activityUrls: string[] = [];
    page.on("request", (req) => {
      if (req.url().includes("/api/issues/") && req.url().includes("/activity")) {
        activityUrls.push(req.url());
      }
    });
    const filterBar = app.locator("[data-activity-filter-bar]");
    await expect(filterBar).toBeVisible();
    await filterBar.locator('[data-activity-filter="comment"]').click();
    await expect
      .poll(() =>
        activityUrls.some((u) => new URL(u).searchParams.get("entity_type") === "comment"),
      )
      .toBe(true);
    await expect(activityRows.first()).toHaveAttribute("data-activity-type", "comment");
    await expect(activityRows).toHaveCount(20);
    // Switching back to All restores live head without losing state.
    await filterBar.locator('[data-activity-filter="all"]').click();
    await expect(activityRows).toHaveCount(20);

    // Induce one transient failure on activity endpoint -> existing 20 rows remain, Retry succeeds.
    let failOnce = true;
    await page.route("**/api/issues/*/activity*", async (route) => {
      if (failOnce) {
        failOnce = false;
        await route.fulfill({
          status: 500,
          contentType: "application/json",
          body: JSON.stringify({ error: "temporary activity failure" }),
        });
        return;
      }
      await route.continue();
    });

    await app.locator("[data-load-older-activity]").click();
    await expect(app.locator("[data-activity-error]")).toContainText("temporary activity failure");
    await expect(activityRows).toHaveCount(20);

    // Retry activity succeeds while reservations remain independently untouched.
    await app.locator("[data-load-older-activity]").click();
    await expect.poll(() => activityRows.count()).toBeGreaterThan(20);
    await expect(resRows).toHaveCount(20);

    // Now load older reservations independently beyond initial 20.
    await app.locator("[data-load-older-reservations]").click();
    await expect(resRows).toHaveCount(22);

    // Concurrent addition via MCP merges into live head without duplicating older rows.
    const countBefore = await activityRows.count();
    await fixture.call("add_comment", {
      issue_id: "ISSUE-1",
      content: "Concurrent live comment",
    });
    await expect(app.locator(".activity-list")).toContainText("Concurrent live comment");
    // add_comment records both the comment row and its comment_added event without dropping displaced head rows.
    await expect(activityRows).toHaveCount(countBefore + 2);

    // Verify no duplicate reservation paths.
    const paths = await resRows.locator(".reservation-path").allInnerTexts();
    expect(new Set(paths).size).toBe(paths.length);
    expect(paths.join("\n")).not.toContain("comparison_value");

    // Archive the issue and verify older activity & reservations still load.
    await fixture.call("finish_attempt", {
      attempt_id: claim.attempt.id,
      lease_token: claim.lease_token,
      outcome: "completed",
      target_issue_status: "done",
      result_summary: "Finished before archive",
    });
    const current = await fixture.call("get_issue", { issue_id: "ISSUE-1" });
    await fixture.call("archive_issue", {
      issue_id: "ISSUE-1",
      expected_version: current.version,
    });
    await page.reload();
    await expect(app.locator(".archived-badge")).toBeVisible();
    await app.locator("[data-load-older-reservations]").click();
    await expect(resRows).toHaveCount(22);

    // Strictly GET requests and fits 390px/1440px light/dark without overflow.
    expect(requests.every((r) => r.method === "GET")).toBe(true);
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
