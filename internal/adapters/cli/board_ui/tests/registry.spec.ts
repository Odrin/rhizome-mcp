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
    await expect(app.getByRole("link", { name: "← Overview" })).toHaveCount(0);
    await expect(app.locator("[data-registry-list] .registry-row")).toHaveCount(1);
    const selectStyles = await app.locator(".registry-filters select").evaluateAll((els) =>
      els.map((el) => {
        const cs = getComputedStyle(el);
        return { appearance: cs.appearance, paddingRight: Number.parseFloat(cs.paddingRight) };
      }),
    );
    expect(selectStyles.length).toBeGreaterThan(0);
    for (const style of selectStyles) {
      expect(style.appearance).toBe("none");
      expect(style.paddingRight).toBeGreaterThanOrEqual(24);
    }
    const listPanelBorderTop = await app
      .locator("[data-registry-list]")
      .evaluate((el) => getComputedStyle(el.closest(".board-panel-body")!).borderTopWidth);
    expect(listPanelBorderTop).toBe("0px");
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

    // Redundant Blocked chip is hidden when effective_status is already blocked,
    // but shown on ready issues blocked by unresolved dependencies.
    const manualBlocked = await fixture.call("create_issue", {
      type: "task",
      title: "Manual blocked item",
      status: "blocked",
      blocked_reason: "Waiting on external review",
    });
    const depTarget = await fixture.call("create_issue", {
      type: "task",
      title: "Ready dep-blocked item",
      status: "ready",
    });
    await fixture.call("manage_issue_relation", {
      action: "add",
      source_issue_id: manualBlocked.id,
      target_issue_id: depTarget.id,
      relation_type: "blocks",
    });
    await page.goto(`${fixture.url}/#issues`);
    await expect(
      app.locator(`[data-display-id="${manualBlocked.display_id}"] .meta-chip.blocked`),
    ).toHaveCount(0);
    await expect(
      app.locator(`[data-display-id="${depTarget.display_id}"] .meta-chip.blocked`),
    ).toHaveCount(1);

    // Registry rows expose compact Copy ID + safe prompt actions without per-row fetches.
    const readyRow = app.locator('[data-display-id="ISSUE-1"]');
    await expect(readyRow.getByRole("button", { name: "Copy ID ISSUE-1" })).toBeVisible();
    await expect(readyRow.getByRole("button", { name: "Copy implementation prompt" })).toBeVisible();
    const doneRow = app.locator('[data-display-id="ISSUE-2"]');
    await expect(doneRow.getByRole("button", { name: "Copy ID ISSUE-2" })).toBeVisible();
    await expect(doneRow.getByRole("button", { name: "Copy context prompt" })).toBeVisible();
    await app.getByLabel("Include archived").check();
    const archivedRow = app.locator('[data-display-id="ISSUE-4"]');
    await expect(archivedRow.getByRole("button", { name: "Copy ID ISSUE-4" })).toBeVisible();
    await expect(archivedRow.locator("[data-prompt-control]")).toHaveCount(0);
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

test("filter change clears stale rows and pagination while first page is pending", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "101");
  const app = page.locator("#board-app");
  const cursorRequests: string[] = [];
  let releaseDone!: () => void;
  let markDoneStarted!: () => void;
  const doneGate = new Promise<void>((resolve) => {
    releaseDone = resolve;
  });
  const doneStarted = new Promise<void>((resolve) => {
    markDoneStarted = resolve;
  });

  try {
    await page.route("**/api/issue-list*", async (route) => {
      const reqUrl = new URL(route.request().url());
      if (reqUrl.searchParams.has("cursor")) {
        cursorRequests.push(reqUrl.toString());
      }
      if (reqUrl.searchParams.get("effective_status") === "done") {
        markDoneStarted();
        await doneGate;
      }
      await route.continue();
    });

    await page.goto(`${fixture.url}/#issues?effective_status=ready`);
    await expect(app.locator("[data-registry-list] .registry-row")).toHaveCount(50);
    await expect(app.getByRole("button", { name: "Load more" })).toBeVisible();

    await app.getByLabel("Status").selectOption("done");
    await doneStarted;

    // While the first Done page is pending, stale Ready rows and Load more must be gone.
    await expect(app.getByRole("button", { name: "Load more" })).toHaveCount(0);
    await expect(app.locator("[data-registry-list]")).toHaveCount(0);
    await expect(app.locator("[data-registry-count]")).toHaveText("Loading issues…");

    releaseDone();
    await expect(app.getByText("No issues match the current filters.")).toBeVisible();
    await expect(app.locator("[data-registry-list]")).toHaveCount(0);
    expect(cursorRequests).toEqual([]);
  } finally {
    releaseDone();
    await page.unroute("**/api/issue-list*").catch(() => {});
    await fixture.close();
  }
});

test("boolean spelling and multi-value priority/type deep links survive sort and clear cleanly", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "empty");
  const app = page.locator("#board-app");

  try {
    await fixture.plan(
      [
        { ref: "t1", type: "task", title: "Claimable high task", status: "ready", priority: "high" },
        { ref: "t2", type: "bug", title: "Claimable critical bug", status: "ready", priority: "critical" },
        { ref: "t3", type: "task", title: "Claimable low task", status: "ready", priority: "low" },
        { ref: "t4", type: "task", title: "Done high task", status: "done", priority: "high" },
        { ref: "t5", type: "epic", title: "High epic", status: "open", priority: "high" },
      ],
      [],
    );

    await page.goto(
      `${fixture.url}/#issues?is_claimable=1&priority=high&priority=critical&type=task&type=bug`,
    );

    const claimableSelect = app.getByLabel("Claimability");
    const prioritySelect = app.getByLabel("Priority");
    const typeSelect = app.getByLabel("Type");

    await expect(claimableSelect).toHaveValue("true");
    await expect(prioritySelect).toHaveValue("__multi__");
    await expect(prioritySelect.locator('option[value="__multi__"]')).toHaveText("Multiple (2)");
    await expect(typeSelect).toHaveValue("__multi__");
    await expect(typeSelect.locator('option[value="__multi__"]')).toHaveText("Multiple (2)");
    await expect(app.locator("[data-registry-list] .registry-row")).toHaveCount(2);
    await expect(app.locator("[data-registry-list]")).toContainText("ISSUE-1");
    await expect(app.locator("[data-registry-list]")).toContainText("ISSUE-2");

    // Changing sort preserves normalized boolean and repeated priority/type filters.
    await app.getByLabel("Sort").selectOption("updated_desc");
    await expect
      .poll(() => new URL(page.url()).hash)
      .toContain("sort=updated_desc");
    const afterSortParams = new URLSearchParams(
      new URL(page.url()).hash.split("?")[1] ?? "",
    );
    expect(afterSortParams.get("is_claimable")).toBe("true");
    expect(afterSortParams.getAll("priority")).toEqual(["high", "critical"]);
    expect(afterSortParams.getAll("type")).toEqual(["task", "bug"]);
    await expect(app.locator("[data-registry-list] .registry-row")).toHaveCount(2);

    // Clearing priority removes only priority params and resets select to "".
    await prioritySelect.selectOption("");
    await expect(prioritySelect).toHaveValue("");
    const afterClearPriority = new URLSearchParams(
      new URL(page.url()).hash.split("?")[1] ?? "",
    );
    expect(afterClearPriority.getAll("priority")).toEqual([]);
    expect(afterClearPriority.getAll("type")).toEqual(["task", "bug"]);
    expect(afterClearPriority.get("is_claimable")).toBe("true");
    expect(afterClearPriority.get("sort")).toBe("updated_desc");
    await expect(app.locator("[data-registry-list] .registry-row")).toHaveCount(3);

    // Clearing type removes only type params and resets select to "".
    await typeSelect.selectOption("");
    await expect(typeSelect).toHaveValue("");
    const afterClearType = new URLSearchParams(
      new URL(page.url()).hash.split("?")[1] ?? "",
    );
    expect(afterClearType.getAll("type")).toEqual([]);
    expect(afterClearType.get("is_claimable")).toBe("true");
    expect(afterClearType.get("sort")).toBe("updated_desc");

    // Rejected non-canonical boolean spelling surfaces HTTP 400 error banner.
    await page.goto(`${fixture.url}/#issues?is_claimable=t`);
    await expect(app.locator("[data-registry-error]")).toContainText("invalid is_claimable");
  } finally {
    await fixture.close();
  }
});

test("issues live-update banner preserves draft, focus, and loaded pages until Refresh and ignores initial 304", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "101");
  const app = page.locator("#board-app");
  try {
    await page.goto(`${fixture.url}/#issues?effective_status=ready`);
    await expect(app.locator(".connection")).toHaveText("Live");
    await expect(app.locator("[data-registry-list] .registry-row")).toHaveCount(50);
    // Initial SSE 304 handshake must NOT show a false live-update banner.
    await expect(app.locator("[data-live-updates-banner]")).toHaveCount(0);

    // Load a second page so we verify loaded pages survive until Refresh.
    await app.getByRole("button", { name: "Load more" }).click();
    await expect(app.locator("[data-registry-list] .registry-row")).toHaveCount(100);

    const labelsInput = app.getByLabel("Labels");
    await labelsInput.focus();
    await labelsInput.fill("draft-filter");

    await fixture.call("update_issue", {
      issue_id: "ISSUE-1",
      expected_version: 1,
      changes: { title: "Updated while browsing issues" },
    });

    const banner = app.locator("[data-live-updates-banner]");
    await expect(banner).toBeVisible({ timeout: 10_000 });
    await expect(banner).toContainText("New project updates available");
    await expect(labelsInput).toHaveValue("draft-filter");
    await expect(labelsInput).toBeFocused();
    await expect(app.locator("[data-registry-list] .registry-row")).toHaveCount(100);

    await banner.getByRole("button", { name: "Refresh" }).click();
    await expect(banner).toHaveCount(0);
    await expect(app.locator("[data-registry-list] .registry-row")).toHaveCount(50);
  } finally {
    await fixture.close();
  }
});

test("issues and graph issue navigation preserve exact return context across reloads", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "empty");
  const app = page.locator("#board-app");
  try {
    await fixture.plan(
      [
        { ref: "t1", type: "task", title: "Ready graph source", status: "ready", priority: "high" },
        { ref: "t2", type: "task", title: "Done filtered item", status: "done", priority: "medium" },
      ],
      [],
    );

    // From /#issues?effective_status=done -> /issues/ISSUE-2 -> Back to issues restores exact URL (even after reload).
    await page.goto(`${fixture.url}/#issues?effective_status=done`);
    await expect(app.locator("[data-registry-list] .registry-row")).toHaveCount(1);
    await app.locator("[data-registry-list]").getByRole("link", { name: "ISSUE-2" }).click();
    await expect(page).toHaveURL(`${fixture.url}/issues/ISSUE-2`);
    const backIssues = app.getByRole("link", { name: "← Back to issues" });
    await expect(backIssues).toHaveAttribute("href", "/#issues?effective_status=done");
    await page.reload();
    await expect(app.getByRole("link", { name: "← Back to issues" })).toHaveAttribute(
      "href",
      "/#issues?effective_status=done",
    );
    await app.getByRole("link", { name: "← Back to issues" }).click();
    await expect(page).toHaveURL(/\/#issues\?effective_status=done$/);

    // From /#graph?focus=ISSUE-1 -> /issues/ISSUE-1 -> Back to graph restores exact focus URL.
    await page.goto(`${fixture.url}/#graph?focus=ISSUE-1`);
    await expect(app.locator("[data-graph-focus-summary]")).toContainText("ISSUE-1");
    await app
      .locator("[data-graph-focus-summary]")
      .getByRole("link", { name: "ISSUE-1", exact: true })
      .click();
    await expect(page).toHaveURL(`${fixture.url}/issues/ISSUE-1`);
    const backGraph = app.getByRole("link", { name: "← Back to graph" });
    await expect(backGraph).toHaveAttribute("href", "/#graph?focus=ISSUE-1");
    await backGraph.click();
    await expect(page).toHaveURL(/\/#graph\?focus=ISSUE-1$/);
    await expect(app.locator("[data-graph-focus-summary]")).toContainText("ISSUE-1");
  } finally {
    await fixture.close();
  }
});

test("epic / parent_issue_id filter syncs URL, SavedViews, and clears cleanly", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "empty");
  const app = page.locator("#board-app");
  try {
    await fixture.plan(
      [
        { ref: "e1", type: "epic", title: "Payments epic", status: "open", priority: "high" },
        { ref: "e2", type: "epic", title: "Auth epic", status: "open", priority: "medium" },
        { ref: "t1", type: "task", title: "Payments child", status: "ready", priority: "high", parent_ref: "e1" },
        { ref: "t2", type: "task", title: "Auth child", status: "ready", priority: "medium", parent_ref: "e2" },
      ],
      [],
    );

    await page.goto(`${fixture.url}/#issues`);
    await expect(app.locator(".connection")).toHaveText("Live");
    await expect(app.locator("[data-registry-list] .registry-row")).toHaveCount(4);

    const epicFilter = app.locator("[data-issues-epic-filter]");
    await epicFilter.getByLabel("Known epics").selectOption("ISSUE-1");
    await expect(page).toHaveURL(/\/#issues\?parent_issue_id=ISSUE-1$/);
    await expect(app.locator("[data-registry-list] .registry-row")).toHaveCount(1);
    await expect(app.locator("[data-registry-list]")).toContainText("Payments child");

    // Save filtered epic view in SavedViews and restore after clearing.
    await app.locator("[data-saved-views-toggle]").click();
    const panel = app.locator("[data-saved-views]");
    await panel.getByLabel("View name").fill("Payments issues");
    await panel.locator("[data-save-view-btn]").click();
    await expect(panel.locator('[data-saved-view-name="Payments issues"]')).toContainText(
      "/#issues?parent_issue_id=ISSUE-1",
    );

    // Clear resets parent_issue_id cleanly.
    await epicFilter.getByRole("button", { name: "Clear" }).click();
    await expect(page).toHaveURL(/\/#issues$/);
    await expect(app.locator("[data-registry-list] .registry-row")).toHaveCount(4);

    // Restore from SavedViews brings back ISSUE-1 children.
    await panel
      .locator('[data-saved-view-name="Payments issues"]')
      .getByRole("button", { name: "Open" })
      .click();
    await expect(page).toHaveURL(/\/#issues\?parent_issue_id=ISSUE-1$/);
    await expect(app.locator("[data-registry-list] .registry-row")).toHaveCount(1);
    await expect(app.locator("[data-registry-list]")).toContainText("Payments child");

    // Free text input supports switching to ISSUE-2.
    await epicFilter.getByLabel("Epic / Parent").fill("ISSUE-2");
    await app.getByRole("button", { name: "Apply" }).click();
    await expect(page).toHaveURL(/\/#issues\?parent_issue_id=ISSUE-2$/);
    await expect(app.locator("[data-registry-list]")).toContainText("Auth child");
  } finally {
    await fixture.close();
  }
});
