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

    // First visit records initial cursor at latest event without showing prior history.
    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");
    await app.locator("[data-changes-toggle]").click();
    await expect(app.locator("[data-changes-first-visit]")).toBeVisible();
    await expect(app.getByRole("button", { name: "Load recent history" })).toBeVisible();

    const storedKey = `rhizome.board.changes.v1.${fixture.projectId}`;
    const initialAnchor = await page.evaluate(
      (k) => window.localStorage.getItem(k),
      storedKey,
    );
    expect(Number(initialAnchor)).toBeGreaterThan(0);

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

    // Reload must NOT auto-advance the saved cursor; same unread items remain when reopened.
    await page.reload();
    await expect(app.locator(".connection")).toHaveText("Live");
    await app.locator("[data-changes-toggle]").click();
    await expect(app.locator("[data-changes-list]")).toContainText("Review requested");
    await expect(app.locator("[data-changes-badge]")).toBeVisible();
    expect(
      await page.evaluate((k) => window.localStorage.getItem(k), storedKey),
    ).toBe(initialAnchor);

    // Explicit Mark all read advances cursor and clears unread state.
    await app.getByRole("button", { name: "Mark all read" }).click();
    await expect(app.getByText("No new changes since your last visit.")).toBeVisible();
    const afterRead = await page.evaluate(
      (k) => window.localStorage.getItem(k),
      storedKey,
    );
    expect(Number(afterRead)).toBeGreaterThan(Number(initialAnchor));

    // Strictly GET requests and only one SSE stream endpoint.
    expect(requests.every((r) => r.method === "GET")).toBe(true);
    const sseStarts = requests.filter((r) => r.path === "/api/events").length;
    expect(sseStarts).toBeLessThanOrEqual(2);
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
    await app.locator("[data-changes-toggle]").click();
    await expect(app.locator("[data-changes-cursor-reset]")).toBeVisible();
    await app.getByRole("button", { name: "Reset cursor to current head" }).click();
    await expect(app.locator("[data-changes-cursor-reset]")).toHaveCount(0);
    // Unrelated project cursor stays untouched.
    expect(
      await page.evaluate(() =>
        window.localStorage.getItem("rhizome.board.changes.v1.OTHERPROJECT00000000000000"),
      ),
    ).toBe("42");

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
