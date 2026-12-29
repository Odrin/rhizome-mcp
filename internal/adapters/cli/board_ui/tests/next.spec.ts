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

test("mixed work and review entry points order by priority with deterministic ties, stay distinct from Ready count, and expose safe prompt + Copy ID actions", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  const apiRequests: string[] = [];
  page.on("request", (req) => {
    const pathname = new URL(req.url()).pathname;
    if (pathname.startsWith("/api/") && pathname !== "/api/events") {
      apiRequests.push(pathname);
    }
  });
  await page.addInitScript(() => {
    (window as any).__writes = [];
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: {
        writeText: async (text: string) => {
          (window as any).__writes.push(text);
        },
      },
    });
  });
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
    const resumedTask = await fixture.call("create_issue", {
      type: "task",
      title: "Resumable entry task",
      status: "ready",
      priority: "high",
    });
    const resumedIssueId =
      resumedTask.display_id ??
      resumedTask.issue?.display_id ??
      resumedTask.id ??
      resumedTask.issue?.id;
    const resumedClaim = await fixture.call("claim_issue", {
      issue_id: resumedIssueId,
      lease_seconds: 900,
    });
    await fixture.call("save_attempt_note", {
      attempt_id: resumedClaim.attempt.id,
      lease_token: resumedClaim.lease_token,
      kind: "checkpoint",
      content: "Checkpoint for entry point resume",
      next_steps: ["Resume step 2"],
    });
    await fixture.call("finish_attempt", {
      attempt_id: resumedClaim.attempt.id,
      lease_token: resumedClaim.lease_token,
      outcome: "interrupted",
      interruption_reason_code: "handoff",
      result_summary: "Handed off",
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
    const finishedReview = await fixture.call("finish_attempt", {
      attempt_id: claimed.attempt.id,
      lease_token: claimed.lease_token,
      outcome: "completed",
      target_issue_status: "review",
      result_summary: "Ready for review entry point test.",
    });
    const projState = await fixture.call("get_project", {});
    await fixture.call("create_review_request", {
      issue_id: reviewIssueId,
      target_issue_version: finishedReview.issue.version,
      target_event_id: projState.latest_event_id,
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

    // Total equals work + review (6: Critical, High A, High B, Resumable, ISSUE-5, Medium review task).
    await expect(panel.locator("[data-entry-point-total]")).toHaveText("6");
    await expect(workRows).toHaveCount(5);
    await expect(reviewGroup.locator(".ep-row")).toHaveCount(1);

    // Deterministic priority + sequence ordering inside Work group.
    await expect(workRows.nth(0)).toContainText("Critical entry point");
    await expect(workRows.nth(0)).toHaveAttribute("data-priority", "critical");
    await expect(workRows.nth(0).getByRole("button", { name: "Copy implementation prompt" })).toBeVisible();
    await expect(workRows.nth(1)).toContainText("High entry A");
    await expect(workRows.nth(1)).toHaveAttribute("data-priority", "high");
    await expect(workRows.nth(2)).toContainText("High entry B");
    await expect(workRows.nth(2)).toHaveAttribute("data-priority", "high");
    await expect(workRows.nth(3)).toContainText("Resumable entry task");
    await expect(workRows.nth(3).getByRole("button", { name: "Copy resume prompt" })).toBeVisible();
    await expect(workRows.nth(4)).toContainText("ISSUE-5");
    await expect(workRows.nth(4)).toHaveAttribute("data-priority", "low");

    // Copy ID and prompt work with zero per-row API fetches.
    const highADisplayId =
      highA.display_id ?? highA.issue?.display_id ?? highA.id ?? highA.issue?.id;
    await workRows.nth(1).getByRole("button", { name: `Copy ID ${highADisplayId}` }).click();
    expect(await page.evaluate(() => (window as any).__writes.at(-1))).toBe(highADisplayId);
    await workRows.nth(3).getByRole("button", { name: "Copy resume prompt" }).click();
    expect(await page.evaluate(() => (window as any).__writes.at(-1))).toContain(
      resumedClaim.attempt.id,
    );
    // No per-row fetches; only /api/board and eager /api/changes badge check.
    expect(apiRequests.every((p) => p === "/api/board" || p === "/api/changes")).toBe(true);

    // Review group row has work kind review, medium priority, and Copy review prompt.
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
    await expect(
      reviewGroup.locator(".ep-row").nth(0).getByRole("button", { name: "Copy review prompt" }),
    ).toBeVisible();

    // Strictly read-only: no claim actions anywhere in the panel.
    await expect(panel.getByRole("button", { name: /claim/i })).toHaveCount(0);

    // Clicking an entry point link navigates to its issue page.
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

test("entry points offer orchestration prompt for unblocked epic and pause actionable prompts when stale or missing project_id", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "empty");
  const app = page.locator("#board-app");
  const epicId = "01ARZ3NDEKTSV4RRFFQ69G5FE0";
  const taskId = "01ARZ3NDEKTSV4RRFFQ69G5FT0";
  let mode: "epic-live" | "missing-project" | "stale" = "epic-live";

  try {
    await page.route("**/api/board", async (route) => {
      if (route.request().resourceType() !== "fetch") {
        await route.continue();
        return;
      }
      if (mode === "stale") {
        await route.fulfill({ status: 503, contentType: "text/plain", body: "unavailable" });
        return;
      }
      const headers = { ...route.request().headers() };
      delete headers["if-none-match"];
      const resp = await route.fetch({ headers });
      const body = await resp.json();
      if (mode === "missing-project") {
        delete body.project_id;
      }
      body.planning_graph.nodes = [
        {
          id: epicId,
          display_id: "ISSUE-50",
          sequence_no: 50,
          type: "epic",
          title: "Eligible unblocked epic",
          status: "open",
          effective_status: "open",
          priority: "high",
          version: 1,
          created_at: body.generated_at,
          updated_at: body.generated_at,
          labels: [],
          unresolved_blocker_count: 0,
          is_blocked: false,
          is_claimable: false,
        },
        {
          id: taskId,
          display_id: "ISSUE-51",
          sequence_no: 51,
          type: "task",
          title: "Claimable ready task",
          status: "ready",
          effective_status: "ready",
          priority: "medium",
          version: 1,
          created_at: body.generated_at,
          updated_at: body.generated_at,
          labels: [],
          unresolved_blocker_count: 0,
          is_blocked: false,
          is_claimable: true,
        },
      ];
      body.planning_graph.entry_points = [epicId, taskId];
      body.planning_graph.summary.node_count = 2;
      body.planning_graph.summary.entry_point_count = 2;
      body.planning_graph.retained_node_count = 2;
      body.entry_point_prompts = [
        {
          issue_id: epicId,
          display_id: "ISSUE-50",
          issue_type: "epic",
          is_claimable: false,
          is_blocked: false,
        },
        {
          issue_id: taskId,
          display_id: "ISSUE-51",
          issue_type: "task",
          is_claimable: true,
          is_blocked: false,
        },
      ];
      await route.fulfill({
        status: 200,
        contentType: "application/json; charset=utf-8",
        headers: { ETag: `"synthetic-ep-${mode}"`, "cache-control": "no-store" },
        body: JSON.stringify(body),
      });
    });

    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");
    const panel = app.locator("[data-entry-points-panel]");
    const epicRow = panel.locator(`[data-entry-id="${epicId}"]`);
    const taskRow = panel.locator(`[data-entry-id="${taskId}"]`);
    await expect(
      epicRow.getByRole("button", { name: "Copy orchestration prompt" }),
    ).toBeEnabled();
    await expect(
      taskRow.getByRole("button", { name: "Copy implementation prompt" }),
    ).toBeEnabled();

    // Missing project_id disables prompts while keeping Copy ID enabled.
    mode = "missing-project";
    await fixture.call("create_issue", {
      type: "task",
      title: "Trigger missing project refresh",
      status: "open",
    });
    await expect(
      taskRow.getByRole("button", { name: "Prompt unavailable" }),
    ).toBeDisabled({ timeout: 10_000 });
    await expect(taskRow.getByRole("button", { name: "Copy ID ISSUE-51" })).toBeEnabled();

    // Restore live epic+task, then go stale -> actionable prompts disabled.
    mode = "epic-live";
    await fixture.call("create_issue", {
      type: "task",
      title: "Trigger restore refresh",
      status: "open",
    });
    await expect(
      taskRow.getByRole("button", { name: "Copy implementation prompt" }),
    ).toBeEnabled({ timeout: 10_000 });

    mode = "stale";
    await fixture.call("create_issue", {
      type: "task",
      title: "Trigger stale refresh",
      status: "open",
    });
    await expect(app.locator(".connection")).toContainText("Stale", {
      timeout: 10_000,
    });
    await expect(
      taskRow.getByRole("button", { name: "Copy implementation prompt" }),
    ).toBeDisabled();
    await expect(
      epicRow.getByRole("button", { name: "Copy orchestration prompt" }),
    ).toBeDisabled();
  } finally {
    await fixture.close();
  }
});
