import { BoardFixture, expect, test } from "./fixtures.js";

test("saves, renames, deletes opt-in views without automatic storage and restores portable paths across ports", async ({
  binary,
  page,
}) => {
  const fixture1 = await BoardFixture.create(binary, "empty");
  const fixture2 = await BoardFixture.create(binary, "empty");
  const app = page.locator("#board-app");

  try {
    for (const fx of [fixture1, fixture2]) {
      await fx.plan(
        [
          { ref: "t1", type: "task", title: "Alpha payments task", status: "ready", priority: "high" },
          { ref: "t2", type: "task", title: "Beta webhook task", status: "ready", priority: "medium" },
        ],
        [{ source_ref: "t1", target_ref: "t2", type: "blocks" }],
      );
    }

    const storageKey = `rhizome.board.savedViews.v1.${fixture1.projectId}`;

    // 1. Navigating to search and graph focus writes NOTHING automatically.
    await page.goto(`${fixture1.url}/#graph?focus=ISSUE-1`);
    await expect(app.locator(".connection")).toHaveText("Live");
    expect(await page.evaluate((k) => window.localStorage.getItem(k), storageKey)).toBeNull();

    // 2. Explicitly save graph focus view, reject duplicate name, rename, and delete.
    await app.locator("[data-saved-views-toggle]").click();
    const panel = app.locator("[data-saved-views]");
    await panel.getByLabel("View name").fill("Alpha focus");
    await panel.locator("[data-save-view-btn]").click();
    await expect(panel.locator('[data-saved-view-name="Alpha focus"]')).toBeVisible();

    // Duplicate name rejected (case-insensitive).
    await panel.getByLabel("View name").fill("alpha focus");
    await panel.locator("[data-save-view-btn]").click();
    await expect(panel.locator("[data-saved-views-error]")).toContainText("already exists");

    // Rename view.
    const row = panel.locator('[data-saved-view-name="Alpha focus"]');
    await row.getByRole("button", { name: "Rename" }).click();
    await panel.getByLabel("New view name").fill("Payments graph");
    await panel.getByRole("button", { name: "Save name" }).click();
    await expect(panel.locator('[data-saved-view-name="Payments graph"]')).toBeVisible();

    // Navigate to /search and confirm it also shares the active project scope.
    await page.goto(`${fixture1.url}/search?q=Alpha`);
    await app.locator("[data-saved-views-toggle]").click();
    await expect(panel.locator('[data-saved-view-name="Payments graph"]')).toBeVisible();
    await panel.getByLabel("View name").fill("Alpha search");
    await panel.locator("[data-save-view-btn]").click();
    await expect(panel.locator('[data-saved-view-name="Alpha search"]')).toBeVisible();

    // Delete view.
    await panel
      .locator('[data-saved-view-name="Alpha search"]')
      .getByRole("button", { name: "Delete" })
      .click();
    await expect(panel.locator('[data-saved-view-name="Alpha search"]')).toHaveCount(0);

    // 3. Restore copied portable path on a DIFFERENT loopback port (fixture2).
    const copiedPath = "/#graph?focus=ISSUE-1";
    await page.goto(fixture2.url);
    await expect(app.locator(".connection")).toHaveText("Live");
    await app.locator("[data-saved-views-toggle]").click();
    await panel.getByLabel("Restore copied path").fill(copiedPath);
    await panel.locator("[data-restore-path-btn]").click();
    await expect(page).toHaveURL(`${fixture2.url}/#graph?focus=ISSUE-1`);
    await expect(app.locator("[data-graph-focus-summary]")).toContainText("ISSUE-1");

    // 4. Restoring a removed/unknown issue lands safely on missing-node notice.
    await panel.getByLabel("Restore copied path").fill("/#graph?focus=ISSUE-999");
    await panel.locator("[data-restore-path-btn]").click();
    await expect(app.locator("[data-graph-focus-missing]")).toContainText("ISSUE-999");

    // 5. Save and restore a scoped graph URL cleanly.
    const scopedPath = "/#graph?root=ISSUE-1&depth=2&include_terminal=true&include_hierarchy=false&relation_type=blocks";
    await panel.getByLabel("Restore copied path").fill(scopedPath);
    await panel.locator("[data-restore-path-btn]").click();
    await expect(page).toHaveURL(`${fixture2.url}${scopedPath}`);
    await panel.getByLabel("View name").fill("Scoped root graph");
    await panel.locator("[data-save-view-btn]").click();
    await expect(panel.locator('[data-saved-view-name="Scoped root graph"]')).toContainText(scopedPath);
  } finally {
    await fixture1.close();
    await fixture2.close();
  }
});

test("rejects unsafe URLs, isolates projects, handles unavailable storage, and fits 390px/1440px themes", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "empty");
  const app = page.locator("#board-app");

  try {
    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");
    await app.locator("[data-saved-views-toggle]").click();
    const panel = app.locator("[data-saved-views]");

    for (const unsafe of [
      "https://evil.example/steal",
      "javascript:alert(1)",
      "//evil.example/path",
      "/etc/passwd",
      "/search/../issues/ISSUE-1",
    ]) {
      await panel.getByLabel("Restore copied path").fill(unsafe);
      await panel.locator("[data-restore-path-btn]").click();
      await expect(panel.locator("[data-saved-views-error]")).toContainText(
        "Unsafe or unsupported path",
      );
      await expect(page).toHaveURL(`${fixture.url}/`);
    }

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

    // Unavailable localStorage shows explicit warning without throwing.
    const ctx = await page.context().browser()!.newContext();
    const page2 = await ctx.newPage();
    await page2.addInitScript(() => {
      Object.defineProperty(window, "localStorage", {
        configurable: true,
        get() {
          throw new DOMException("blocked", "SecurityError");
        },
      });
    });
    await page2.goto(fixture.url);
    await page2.locator("[data-saved-views-toggle]").click();
    await expect(page2.locator("[data-saved-views-storage-warning]")).toBeVisible();
    await ctx.close();
  } finally {
    await fixture.close();
  }
});

test("direct /search visit uses canonical bootstrap project_id and ignores stale sessionStorage project ID", async ({
  binary,
  browser,
}) => {
  const fixture = await BoardFixture.create(binary, "empty");
  try {
    await fixture.plan(
      [
        { ref: "t1", type: "task", title: "Alpha search scope task", status: "ready", priority: "high" },
      ],
      [],
    );

    const storageKey = `rhizome.board.savedViews.v1.${fixture.projectId}`;
    const staleProjectId = "01ARZ3NDEKTSV4RRFFQ69G5FA9";
    const staleKey = `rhizome.board.savedViews.v1.${staleProjectId}`;

    // 1. Direct visit to /search in a brand-new context (no prior visit to /).
    const ctx1 = await browser.newContext();
    const page1 = await ctx1.newPage();
    await page1.goto(`${fixture.url}/search?q=Alpha`);
    await page1.locator("[data-saved-views-toggle]").click();
    const panel1 = page1.locator("[data-saved-views]");
    await panel1.getByLabel("View name").fill("Direct search view");
    await panel1.locator("[data-save-view-btn]").click();
    await expect(panel1.locator('[data-saved-view-name="Direct search view"]')).toBeVisible();

    const stored1 = await page1.evaluate((k) => window.localStorage.getItem(k), storageKey);
    expect(stored1).not.toBeNull();
    expect(
      await page1.evaluate(() => window.localStorage.getItem("rhizome.board.savedViews.v1.session-local")),
    ).toBeNull();

    await page1.goto(`${fixture.url}/`);
    await page1.locator("[data-saved-views-toggle]").click();
    await expect(page1.locator('[data-saved-view-name="Direct search view"]')).toBeVisible();
    await ctx1.close();

    // 2. Direct visit to /search when sessionStorage holds a stale project ID.
    const ctx2 = await browser.newContext();
    const page2 = await ctx2.newPage();
    await page2.addInitScript((staleId) => {
      window.sessionStorage.setItem("rhizome.board.activeProjectId", staleId);
    }, staleProjectId);
    await page2.goto(`${fixture.url}/search?q=Alpha`);
    await page2.locator("[data-saved-views-toggle]").click();
    const panel2 = page2.locator("[data-saved-views]");
    await panel2.getByLabel("View name").fill("Canonical override");
    await panel2.locator("[data-save-view-btn]").click();
    await expect(panel2.locator('[data-saved-view-name="Canonical override"]')).toBeVisible();

    expect(await page2.evaluate((k) => window.localStorage.getItem(k), storageKey)).not.toBeNull();
    expect(await page2.evaluate((k) => window.localStorage.getItem(k), staleKey)).toBeNull();
    expect(
      await page2.evaluate(() => window.sessionStorage.getItem("rhizome.board.activeProjectId")),
    ).toBe(fixture.projectId);
    await ctx2.close();
  } finally {
    await fixture.close();
  }
});
