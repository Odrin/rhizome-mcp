import { BoardFixture, expect, test } from "./fixtures.js";

test("first visit anchors cursor, SSE reveals new changes without auto-advancing, and mark-all-read advances safely", async ({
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
        { ref: "t1", type: "task", title: "Alpha task", status: "ready", priority: "high" },
        { ref: "t2", type: "task", title: "Beta task", status: "ready", priority: "high" },
      ],
      [],
    );

    // First visit records initial cursor eagerly at latest event without showing prior history.
    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");
    const storedKey = `rhizome.board.changes.v1.${fixture.projectId}`;
    await expect
      .poll(() =>
        page.evaluate((k) => window.localStorage.getItem(k), storedKey),
      )
      .not.toBeNull();
    const initialAnchor = await page.evaluate(
      (k) => window.localStorage.getItem(k),
      storedKey,
    );
    expect(Number(initialAnchor)).toBeGreaterThan(0);
    await expect(app.locator("[data-changes-badge]")).toHaveCount(0);

    await app.locator("[data-changes-toggle]").click();
    await expect(app.locator("[data-changes-first-visit]")).toBeVisible();
    await expect(app.getByRole("button", { name: "Load recent history" })).toBeVisible();

    // Create a blocker, complete an attempt, and open a review request -> appear live via SSE invalidation.
    await fixture.call("manage_issue_relation", {
      action: "add",
      source_issue_id: "ISSUE-1",
      target_issue_id: "ISSUE-2",
      relation_type: "blocks",
    });
    const claim = await fixture.call("claim_issue", {
      issue_id: "ISSUE-1",
      lease_seconds: 900,
    });
    const finished = await fixture.call("finish_attempt", {
      attempt_id: claim.attempt.id,
      lease_token: claim.lease_token,
      outcome: "completed",
      target_issue_status: "review",
      result_summary: "PRIVATE SUMMARY",
    });
    await fixture.call("create_review_request", {
      issue_id: "ISSUE-1",
      target_issue_version: finished.issue.version,
      target_event_id: finished.latest_event_id,
    });

    const list = app.locator("[data-changes-list]");
    await expect(list).toContainText("Relation added (blocks)");
    await expect(list).toContainText("Attempt completed");
    await expect(list).toContainText("Review requested");
    await expect(list).not.toContainText("PRIVATE SUMMARY");

    // Reload must NOT auto-advance the saved cursor AND eagerly shows the unread badge before opening the drawer.
    await page.reload();
    await expect(app.locator(".connection")).toHaveText("Live");
    await expect(app.locator("[data-changes-badge]")).toBeVisible();
    expect(
      await page.evaluate((k) => window.localStorage.getItem(k), storedKey),
    ).toBe(initialAnchor);

    // Both Views and Changes toggles appear consistently on /search and /issues/{id} with eager unread badge.
    await page.goto(`${fixture.url}/search?q=Alpha`);
    await expect(app.locator("[data-saved-views-toggle]")).toBeVisible();
    await expect(app.locator("[data-changes-toggle]")).toBeVisible();
    await expect(app.locator("[data-changes-badge]")).toBeVisible();
    const badgeBeforeSearchChange = Number(
      await app.locator("[data-changes-badge]").textContent(),
    );
    await fixture.call("update_issue", {
      issue_id: "ISSUE-2",
      expected_version: 1,
      changes: { title: "Beta task updated from search" },
    });
    await expect
      .poll(async () => Number(await app.locator("[data-changes-badge]").textContent()))
      .toBeGreaterThan(badgeBeforeSearchChange);
    expect(
      await page.evaluate((k) => window.localStorage.getItem(k), storedKey),
    ).toBe(initialAnchor);

    await page.goto(`${fixture.url}/issues/ISSUE-2`);
    await expect(app.locator("[data-saved-views-toggle]")).toBeVisible();
    await expect(app.locator("[data-changes-toggle]")).toBeVisible();
    await expect(app.locator("[data-changes-badge]")).toBeVisible();
    const badgeBeforeIssueChange = Number(
      await app.locator("[data-changes-badge]").textContent(),
    );
    await fixture.call("update_issue", {
      issue_id: "ISSUE-2",
      expected_version: 2,
      changes: { title: "Beta task updated from issue" },
    });
    await expect
      .poll(async () => Number(await app.locator("[data-changes-badge]").textContent()))
      .toBeGreaterThan(badgeBeforeIssueChange);
    expect(
      await page.evaluate((k) => window.localStorage.getItem(k), storedKey),
    ).toBe(initialAnchor);

    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");
    await expect(app.locator("[data-changes-badge]")).toBeVisible();
    await app.locator("[data-changes-toggle]").click();
    await expect(app.locator("[data-changes-list]")).toContainText("Review requested");
    expect(
      await page.evaluate((k) => window.localStorage.getItem(k), storedKey),
    ).toBe(initialAnchor);

    // Explicit Mark all read advances cursor and clears unread badge.
    await app.getByRole("button", { name: "Mark all read" }).click();
    await expect(app.getByText("No new changes since your last visit.")).toBeVisible();
    await expect(app.locator("[data-changes-badge]")).toHaveCount(0);
    const afterRead = await page.evaluate(
      (k) => window.localStorage.getItem(k),
      storedKey,
    );
    expect(Number(afterRead)).toBeGreaterThan(Number(initialAnchor));

    // Strictly GET requests and at most one SSE stream per full page navigation (5 loads total).
    expect(requests.every((r) => r.method === "GET")).toBe(true);
    const sseStarts = requests.filter((r) => r.path === "/api/events").length;
    expect(sseStarts).toBeLessThanOrEqual(5);
  } finally {
    await fixture.close();
  }
});

test("handles cursor expiration, project isolation, unavailable storage, and responsive light/dark themes", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "empty");
  const app = page.locator("#board-app");

  try {
    // 1. Seed a stale future cursor for this project AND an unrelated project cursor.
    await page.addInitScript(
      ({ projectId }) => {
        window.localStorage.setItem(`rhizome.board.changes.v1.${projectId}`, "999999");
        window.localStorage.setItem("rhizome.board.changes.v1.OTHERPROJECT00000000000000", "42");
      },
      { projectId: fixture.projectId },
    );

    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");
    // Eager summary check automatically re-anchors stale future cursor without error badge.
    const storedKey = `rhizome.board.changes.v1.${fixture.projectId}`;
    await expect
      .poll(async () =>
        Number(
          await page.evaluate((k) => window.localStorage.getItem(k), storedKey),
        ),
      )
      .toBeLessThan(999999);
    await expect(app.locator("[data-changes-badge]")).toHaveCount(0);
    // Unrelated project cursor stays untouched.
    expect(
      await page.evaluate(() =>
        window.localStorage.getItem("rhizome.board.changes.v1.OTHERPROJECT00000000000000"),
      ),
    ).toBe("42");

    // Drawer cursor_reset recovery UI still works if cursor_reset occurs when opening the drawer.
    await page.route("**/api/changes?*", async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          events: [],
          latest_event_id: 5,
          next_event_id: 5,
          has_more: false,
          cursor_reset: true,
        }),
      });
    });
    await app.locator("[data-changes-toggle]").click();
    await expect(app.locator("[data-changes-cursor-reset]")).toBeVisible();
    await app.getByRole("button", { name: "Reset cursor to current head" }).click();
    await expect(app.locator("[data-changes-cursor-reset]")).toHaveCount(0);
    await page.unroute("**/api/changes?*");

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

    // 2. Unavailable localStorage degrades cleanly with explicit notice.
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
    await page2.locator("[data-changes-toggle]").click();
    await expect(page2.locator("[data-changes-storage-warning]")).toBeVisible();
    await ctx.close();
  } finally {
    await fixture.close();
  }
});

test("eager badge shows 50+ when has_more and renders issue_display_id and issue_title for terminal issues outside planning_graph", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "empty");
  const app = page.locator("#board-app");
  const storedKey = `rhizome.board.changes.v1.${fixture.projectId}`;

  try {
    await page.addInitScript(
      ({ key }) => {
        window.localStorage.setItem(key, "1");
      },
      { key: storedKey },
    );

    const terminalUlid = "01JZZZZZZZZZZZZZZZZZZZZZZZ";
    const events = Array.from({ length: 50 }, (_, idx) => ({
      id: idx + 2,
      category: "attempt",
      event_type: "attempt_finished",
      issue_id: idx === 49 ? terminalUlid : `01J000000000000000000000${String(idx).padStart(2, "0")}`,
      issue_display_id: idx === 49 ? "ISSUE-999" : `ISSUE-${idx + 1}`,
      issue_title: idx === 49 ? "Completed terminal issue title" : `Task ${idx + 1}`,
      attempt_id: null,
      summary: "Attempt completed",
      created_at: "2026-12-28T12:00:00Z",
    }));

    await page.route("**/api/changes?*", async (route) => {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          events,
          latest_event_id: 60,
          next_event_id: 51,
          has_more: true,
          cursor_reset: false,
        }),
      });
    });

    await page.goto(fixture.url);
    await expect(app.locator("[data-changes-badge]")).toHaveText("50+");
    expect(
      await page.evaluate((k) => window.localStorage.getItem(k), storedKey),
    ).toBe("1");

    await app.locator("[data-changes-toggle]").click();
    const list = app.locator("[data-changes-list]");
    await expect(list).toContainText("ISSUE-999");
    await expect(list).toContainText("Completed terminal issue title");
    await expect(list).not.toContainText(terminalUlid);
    await expect(app.locator("[data-changes-badge]")).toHaveText("50+");
  } finally {
    await fixture.close();
  }
});
