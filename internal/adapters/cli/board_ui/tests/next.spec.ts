import { BoardFixture, expect, test } from "./fixtures.js";

test("empty project shows zero entry points and no claim controls", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "empty");
  const app = page.locator("#board-app");
  try {
    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");

    const panel = app.locator("[data-entry-points-panel]");
    await expect(panel).toBeVisible();
    await expect(panel.locator("[data-entry-point-total]")).toHaveText("0");
    await expect(panel).toContainText("No actionable entry points.");
    await expect(panel.locator(".entry-points-notice")).toHaveCount(0);
    await expect(panel.getByRole("button", { name: /claim/i })).toHaveCount(0);
  } finally {
    await fixture.close();
  }
});

test("mixed work and review entry points order by priority with deterministic ties, stay distinct from Ready count, and remain read-only", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  try {
    await fixture.call("create_issue", {
      type: "task",
      title: "Critical entry point",
      status: "ready",
      priority: "critical",
    });
    const highA = await fixture.call("create_issue", {
      type: "task",
      title: "High entry A",
      status: "ready",
      priority: "high",
    });
    await fixture.call("create_issue", {
      type: "task",
      title: "High entry B",
      status: "ready",
      priority: "high",
    });
    const reviewTask = await fixture.call("create_issue", {
      type: "task",
      title: "Medium review task",
      status: "ready",
      priority: "medium",
    });
    const reviewIssueId =
      reviewTask.display_id ??
      reviewTask.issue?.display_id ??
      reviewTask.id ??
      reviewTask.issue?.id;
    const claimed = await fixture.call("claim_issue", {
      issue_id: reviewIssueId,
      lease_seconds: 900,
    });
    await fixture.call("finish_attempt", {
      attempt_id: claimed.attempt.id,
      lease_token: claimed.lease_token,
      outcome: "completed",
      target_issue_status: "review",
      result_summary: "Ready for review entry point test.",
    });

    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");

    const panel = app.locator("[data-entry-points-panel]");
    const workGroup = panel.locator('[data-entry-group="work"]');
    const reviewGroup = panel.locator('[data-entry-group="review"]');

    // ISSUE-3 is Ready in StatusCounts but blocked by ISSUE-2, so Ready count > Work entry points.
    const readyCount = Number(
      (
        await app
          .locator('[data-status="ready"] .status-count-value')
          .innerText()
      ).trim(),
    );
    const workRows = workGroup.locator(".ep-row");
    const workCount = await workRows.count();
    expect(readyCount).toBeGreaterThan(workCount);

    // Total equals work + review (5: Critical, High A, High B, ISSUE-5, Medium review task).
    await expect(panel.locator("[data-entry-point-total]")).toHaveText("5");
    await expect(workRows).toHaveCount(4);
    await expect(reviewGroup.locator(".ep-row")).toHaveCount(1);

    // Deterministic priority + sequence ordering inside Work group.
    await expect(workRows.nth(0)).toContainText("Critical entry point");
    await expect(workRows.nth(0)).toHaveAttribute("data-priority", "critical");
    await expect(workRows.nth(1)).toContainText("High entry A");
    await expect(workRows.nth(1)).toHaveAttribute("data-priority", "high");
    await expect(workRows.nth(2)).toContainText("High entry B");
    await expect(workRows.nth(2)).toHaveAttribute("data-priority", "high");
    await expect(workRows.nth(3)).toContainText("ISSUE-5");
    await expect(workRows.nth(3)).toHaveAttribute("data-priority", "low");

    // Review group row has work kind review and medium priority.
    await expect(reviewGroup.locator(".ep-row").nth(0)).toContainText(
      "Medium review task",
    );
    await expect(reviewGroup.locator(".ep-row").nth(0)).toHaveAttribute(
      "data-work-kind",
      "review",
    );
    await expect(reviewGroup.locator(".ep-row").nth(0)).toHaveAttribute(
      "data-priority",
      "medium",
    );

    // Strictly read-only: no claim actions anywhere in the panel.
    await expect(panel.getByRole("button", { name: /claim/i })).toHaveCount(0);

    // Clicking an entry point link navigates to its issue page.
    const highADisplayId =
      highA.display_id ?? highA.issue?.display_id ?? highA.id ?? highA.issue?.id;
    await workRows
      .nth(1)
      .locator(`a[href="/issues/${encodeURIComponent(highADisplayId)}"]`)
      .click();
    await expect(page).toHaveURL(
      `${fixture.url}/issues/${encodeURIComponent(highADisplayId)}`,
    );
  } finally {
    await fixture.close();
  }
});

test("flags capped list on 101-issue truncation, keeps missing-node metadata unknown with preserved links, and fits responsive themes", async ({
  binary,
  page,
}) => {
  // Part A: real 101-issue project truncation.
  const truncated = await BoardFixture.create(binary, "101");
  try {
    const app = page.locator("#board-app");
    await page.goto(truncated.url);
    await expect(app.locator(".connection")).toHaveText("Live");

    const panel = app.locator("[data-entry-points-panel]");
    await expect(panel.locator("[data-entry-point-total]")).toHaveText("101");
    await expect(panel.locator(".entry-points-notice")).toContainText("100");
    await expect(panel.locator(".entry-points-notice")).toContainText("101");
    await expect(panel.locator(".ep-row")).toHaveCount(6);
    await panel.getByRole("button", { name: "Show all 100" }).click();
    await expect(panel.locator(".ep-row")).toHaveCount(100);
  } finally {
    await truncated.close();
  }

  // Part B: absent entry point ID keeps link and Unknown metadata; responsive Light/Dark fit.
  const seeded = await BoardFixture.create(binary, "seeded");
  const pageErrors: string[] = [];
  page.on("pageerror", (error) =>
    pageErrors.push(error.message || String(error)),
  );
  const absentId = "01ABSENT00000000000000099";

  try {
    await page.route("**/api/board", async (route) => {
      if (route.request().resourceType() !== "fetch") {
        await route.continue();
        return;
      }
      const resp = await route.fetch();
      if (resp.status() !== 200) {
        await route.fulfill({ response: resp });
        return;
      }
      const body = await resp.json();
      body.planning_graph.truncated = true;
      body.planning_graph.summary.entry_point_count = 5;
      body.planning_graph.entry_points = [
        ...body.planning_graph.entry_points,
        absentId,
      ];
      await route.fulfill({
        status: 200,
        contentType: "application/json; charset=utf-8",
        headers: {
          ETag: '"synthetic-absent-entry-point"',
          "cache-control": "no-store",
        },
        body: JSON.stringify(body),
      });
    });

    await page.goto(seeded.url);
    const app = page.locator("#board-app");
    await expect(app.locator(".connection")).toHaveText("Live");

    await seeded.call("update_issue", {
      issue_id: "ISSUE-4",
      expected_version: 1,
      changes: { title: "Trigger absent entry point snapshot" },
    });

    const panel = app.locator("[data-entry-points-panel]");
    await expect(panel.locator("[data-entry-point-total]")).toHaveText("5");
    await expect(panel.locator(".entry-points-notice")).toBeVisible();

    const absentRow = panel.locator(`[data-entry-id="${absentId}"]`);
    await expect(absentRow).toBeVisible();
    await expect(absentRow).toHaveAttribute("data-work-kind", "unknown");
    await expect(absentRow).toHaveAttribute("data-priority", "unknown");
    await expect(
      absentRow.locator(`a[href="/issues/${absentId}"]`),
    ).toBeVisible();
    await expect(absentRow).toContainText("Unknown");
    await expect(absentRow).toContainText(
      "Metadata outside retained graph snapshot",
    );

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
    expect(pageErrors).toEqual([]);
  } finally {
    await seeded.close();
  }
});
