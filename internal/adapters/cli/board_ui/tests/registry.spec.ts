import { BoardFixture, expect, test } from "./fixtures.js";

test("status counts open filtered issue registry including done/cancelled with deep links and back navigation", async ({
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
        { ref: "t1", type: "task", title: "Ready backend item", status: "ready", priority: "high", labels: ["backend"], create_missing_labels: true },
        { ref: "t2", type: "bug", title: "Done bug item", status: "done", priority: "medium", labels: ["ui"], create_missing_labels: true },
        { ref: "t3", type: "task", title: "Cancelled task item", status: "cancelled", priority: "low" },
        { ref: "t4", type: "task", title: "Archived done item", status: "done", priority: "high" },
      ],
      [],
    );
    const t4 = await fixture.call("get_issue", { issue_id: "ISSUE-4" });
    await fixture.call("archive_issue", {
      issue_id: "ISSUE-4",
      expected_version: t4.version,
    });

    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");

    // Click Done status count -> opens /#issues?effective_status=done without archived ISSUE-4.
    await app.locator('[data-status="done"] a').click();
    await expect(page).toHaveURL(/\/#issues\?effective_status=done$/);
    await expect(app.locator("[data-registry-list] .registry-row")).toHaveCount(1);
    await expect(app.locator("[data-registry-list]")).toContainText("ISSUE-2");
    await expect(app.locator("[data-registry-list]")).not.toContainText("ISSUE-4");

    // Include archived shows ISSUE-4 as well.
    await app.getByLabel("Include archived").check();
    await expect(page).toHaveURL(/include_archived=true/);
    await expect(app.locator("[data-registry-list] .registry-row")).toHaveCount(2);
    await expect(app.locator("[data-registry-list]")).toContainText("ISSUE-4");

    // Click ISSUE-2 -> navigates to detail; Back restores filtered registry; Back returns to Overview.
    await app.locator("[data-registry-list]").getByRole("link", { name: "ISSUE-2" }).click();
    await expect(page).toHaveURL(`${fixture.url}/issues/ISSUE-2`);
    await page.goBack();
    await expect(page).toHaveURL(/\/#issues\?effective_status=done&include_archived=true/);
    await expect(app.locator("[data-registry-list] .registry-row")).toHaveCount(2);

    // Filter to Cancelled via status dropdown.
    await app.getByLabel("Status").selectOption("cancelled");
    await expect(app.locator("[data-registry-list] .registry-row")).toHaveCount(1);
    await expect(app.locator("[data-registry-list]")).toContainText("ISSUE-3");

    // Label filter matching nothing shows consistent empty state.
    await app.getByLabel("Labels").fill("nonexistent");
    await app.getByRole("button", { name: "Apply" }).click();
    await expect(app.getByText("No issues match the current filters.")).toBeVisible();

    // Direct deep link with invalid filter shows 400 error and working Reset filters.
    await page.goto(`${fixture.url}/#issues?effective_status=bogus`);
    await expect(app.locator("[data-registry-error]")).toBeVisible();
    await app.locator("[data-registry-error]").getByRole("button", { name: "Reset filters" }).click();
    await expect(page).toHaveURL(/\/#issues$/);
    await expect(app.locator("[data-registry-list] .registry-row")).toHaveCount(3);

    // Deep link with unknown query param also surfaces error.
    await page.goto(`${fixture.url}/#issues?unknown_filter=1`);
    await expect(app.locator("[data-registry-error]")).toContainText("unsupported parameter");

    // Bare /api/issues remains 404.
    const bareStatus = await page.evaluate(async () => (await fetch("/api/issues")).status);
    expect(bareStatus).toBe(404);

    // Strictly GET requests and zero duplicate IDs.
    expect(requests.every((r) => r.method === "GET")).toBe(true);
    const duplicateIds = await page.evaluate(() => {
      const ids = Array.from(document.querySelectorAll("[id]"), (el) => el.id);
      return ids.length - new Set(ids).size;
    });
    expect(duplicateIds).toBe(0);
  } finally {
    await fixture.close();
  }
});

test("issue registry paginates 101 rows cleanly without duplicates and fits 390px/1440px themes", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "101");
  const app = page.locator("#board-app");
  try {
    await page.goto(`${fixture.url}/#issues?effective_status=ready`);
    await expect(app.locator("[data-registry-list] .registry-row")).toHaveCount(50);
    await expect(app.locator("[data-registry-count]")).toContainText("50+");

    await app.getByRole("button", { name: "Load more" }).click();
    await expect(app.locator("[data-registry-list] .registry-row")).toHaveCount(100);
    await expect(app.locator("[data-registry-count]")).toContainText("100+");

    await app.getByRole("button", { name: "Load more" }).click();
    await expect(app.locator("[data-registry-list] .registry-row")).toHaveCount(101);
    await expect(app.getByRole("button", { name: "Load more" })).toHaveCount(0);

    const uniqueIds = await app.locator("[data-registry-list] .registry-row").evaluateAll((els) => {
      const ids = els.map((el) => el.getAttribute("data-issue-id"));
      return new Set(ids).size;
    });
    expect(uniqueIds).toBe(101);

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
