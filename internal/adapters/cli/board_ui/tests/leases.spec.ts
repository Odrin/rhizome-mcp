import { BoardFixture, expect, test } from "./fixtures.js";

function formatUTC(iso: string): string {
  return `${new Date(iso).toISOString().replace("T", " ").slice(0, 19)} UTC`;
}

test("sorts active attempts by expiry, calibrates skew, warns at 2m, coalesces zero revalidation without removing rows or announcing per second", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  const issueApiRequests: string[] = [];
  let boardFetchCount = 0;
  let deliverCustomSnapshot = false;
  let revalidationCount = 0;
  let issue2Expiry = "";

  page.on("request", (req) => {
    const pathname = new URL(req.url()).pathname;
    if (pathname.startsWith("/api/issues/")) {
      issueApiRequests.push(pathname);
    }
  });

  try {
    // Intentionally skew client clock +5 minutes ahead of real server time.
    await page.clock.install({ time: Date.now() + 5 * 60_000 });

    await page.route("**/api/board", async (route) => {
      if (route.request().resourceType() !== "fetch") {
        await route.continue();
        return;
      }
      boardFetchCount += 1;
      if (deliverCustomSnapshot) {
        deliverCustomSnapshot = false;
        const resp = await route.fetch();
        const body = await resp.json();
        const baseMs = Date.parse(body.generated_at);
        const issue2 = body.active_attempts.find(
          (a: any) => a.issue_display_id === "ISSUE-2",
        );
        const issue6 = body.active_attempts.find(
          (a: any) => a.issue_display_id === "ISSUE-6",
        );
        issue2Expiry = new Date(baseMs + 150_000).toISOString();
        const issue6Expiry = new Date(baseMs + 600_000).toISOString();
        // Deliberately send ISSUE-6 first so UI must sort by expiry.
        body.active_attempts = [
          { ...issue6, lease_expires_at: issue6Expiry, checkpoint_count: 0 },
          {
            ...issue2,
            lease_expires_at: issue2Expiry,
            checkpoint_count: 2,
            last_checkpoint_at: new Date(baseMs - 120_000).toISOString(),
          },
        ];
        await route.fulfill({
          status: 200,
          contentType: "application/json; charset=utf-8",
          headers: {
            ETag: '"synthetic-lease-order"',
            "cache-control": "no-store",
          },
          body: JSON.stringify(body),
        });
        return;
      }

      if (issue2Expiry) {
        revalidationCount += 1;
        await route.fulfill({
          status: 304,
          headers: { ETag: '"synthetic-lease-order"' },
        });
        return;
      }

      await route.continue();
    });

    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");
    await page.clock.pauseAt(await page.evaluate(() => Date.now()));

    // Deliver the custom snapshot via one real SSE-triggered update.
    deliverCustomSnapshot = true;
    await fixture.call("update_issue", {
      issue_id: "ISSUE-4",
      expected_version: 1,
      changes: { title: "Trigger lease ordering snapshot" },
    });

    await expect
      .poll(() => issue2Expiry)
      .not.toBe("");

    // Sorted ascending by lease_expires_at: ISSUE-2 first, ISSUE-6 second.
    const rows = app.locator(".attempt-row");
    await expect(rows).toHaveCount(2);
    await expect(rows.nth(0)).toContainText("ISSUE-2");
    await expect(rows.nth(1)).toContainText("ISSUE-6");

    // Normal state (> 2m) with calibrated time remaining despite +5m client skew.
    const firstRow = rows.nth(0);
    await expect(firstRow).toHaveAttribute("data-lease-state", "normal");
    await expect(firstRow.locator("[data-checkpoint-progress]")).toContainText(
      "2 checkpoints · last 2m ago",
    );
    await expect(rows.nth(1).locator("[data-checkpoint-progress]")).toContainText(
      "0 checkpoints",
    );
    await expect(firstRow.locator(".attempt-lease time")).toHaveText("2m 30s");
    await expect(firstRow.locator(".attempt-lease time")).toHaveAttribute(
      "title",
      `Expires ${formatUTC(issue2Expiry)}`,
    );
    await expect(firstRow.locator(".lease-note")).toHaveCount(0);

    // No aria-live or role="status" on the ticking countdown.
    expect(
      await firstRow.locator(".attempt-lease").getAttribute("aria-live"),
    ).toBeNull();
    await expect(
      firstRow.locator('.attempt-lease [role="status"], .attempt-lease [aria-live]'),
    ).toHaveCount(0);

    // Exact UTC shown on demand when expanded.
    await firstRow.getByRole("button", { name: "Expand ISSUE-2" }).click();
    await expect(firstRow.locator(".attempt-details")).toContainText(
      formatUTC(issue2Expiry),
    );

    // Advance 35s -> ISSUE-2 crosses <= 120s warning threshold (1m 55s), ISSUE-6 stays normal.
    await page.clock.runFor(35_000);
    await expect(firstRow).toHaveAttribute("data-lease-state", "warning");
    await expect(firstRow.locator(".attempt-lease time")).toHaveText("1m 55s");
    await expect(firstRow.locator(".lease-note")).toHaveText("Expiring");
    await expect(rows.nth(1)).toHaveAttribute("data-lease-state", "normal");
    await expect(rows.nth(1).locator(".attempt-lease time")).toHaveText("9m 25s");
    expect(revalidationCount).toBe(0);

    // Advance 115s -> ISSUE-2 hits 0s, triggers 1 coalesced revalidation, row stays visible.
    await page.clock.runFor(115_000);
    await expect(firstRow).toHaveAttribute("data-lease-state", "expired");
    await expect(firstRow.locator(".attempt-lease time")).toHaveText("0s");
    await expect(firstRow.locator(".lease-note")).toHaveText("Checking…");
    await expect(rows).toHaveCount(2);
    await expect.poll(() => revalidationCount).toBe(1);

    // Ticking another 10s at 0s must NOT poll again or remove the row locally.
    await page.clock.runFor(10_000);
    expect(revalidationCount).toBe(1);
    await expect(rows).toHaveCount(2);
    expect(issueApiRequests).toEqual([]);
    expect(boardFetchCount).toBeGreaterThanOrEqual(2);
  } finally {
    await fixture.close();
  }
});

test("coalesces simultaneous zero crossings into one refresh and re-arms on renewal", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  let deliverSimultaneous = false;
  let serveRenewed = false;
  let renewalRequests = 0;

  try {
    await page.clock.install({ time: Date.now() });

    await page.route("**/api/board", async (route) => {
      if (route.request().resourceType() !== "fetch") {
        await route.continue();
        return;
      }
      if (deliverSimultaneous) {
        deliverSimultaneous = false;
        serveRenewed = true;
        const resp = await route.fetch();
        const body = await resp.json();
        const baseMs = Date.parse(body.generated_at);
        const expiresSoon = new Date(baseMs + 15_000).toISOString();
        body.active_attempts = body.active_attempts.map((a: any) => ({
          ...a,
          lease_expires_at: expiresSoon,
        }));
        await route.fulfill({
          status: 200,
          contentType: "application/json; charset=utf-8",
          headers: {
            ETag: '"synthetic-simultaneous-zero"',
            "cache-control": "no-store",
          },
          body: JSON.stringify(body),
        });
        return;
      }

      if (serveRenewed) {
        renewalRequests += 1;
        const resp = await route.fetch();
        const body = await resp.json();
        const baseMs = Date.parse(body.generated_at);
        const issue2 = body.active_attempts.find(
          (a: any) => a.issue_display_id === "ISSUE-2",
        );
        // Server renews ISSUE-2 for 10m and drops ISSUE-6.
        body.active_attempts = [
          {
            ...issue2,
            lease_expires_at: new Date(baseMs + 600_000).toISOString(),
          },
        ];
        await route.fulfill({
          status: 200,
          contentType: "application/json; charset=utf-8",
          headers: {
            ETag: '"synthetic-renewed-issue-2"',
            "cache-control": "no-store",
          },
          body: JSON.stringify(body),
        });
        return;
      }

      await route.continue();
    });

    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");
    await page.clock.pauseAt(await page.evaluate(() => Date.now()));

    deliverSimultaneous = true;
    await fixture.call("update_issue", {
      issue_id: "ISSUE-4",
      expected_version: 1,
      changes: { title: "Trigger simultaneous expiry" },
    });

    await expect(app.locator('.attempt-row[data-lease-state="warning"]')).toHaveCount(2);

    // Both attempts hit zero at the exact same tick -> exactly ONE coalesced refresh.
    await page.clock.runFor(16_000);
    await expect.poll(() => renewalRequests).toBe(1);

    // ISSUE-2 is renewed back to normal; ISSUE-6 is removed only after server response.
    const rows = app.locator(".attempt-row");
    await expect(rows).toHaveCount(1);
    await expect(rows.nth(0)).toContainText("ISSUE-2");
    await expect(rows.nth(0)).toHaveAttribute("data-lease-state", "normal");
    await expect(rows.nth(0).locator(".lease-note")).toHaveCount(0);
    await expect(rows.nth(0).locator(".attempt-lease time")).toContainText("10m");
  } finally {
    await fixture.close();
  }
});

test("pauses timer when hidden, marks stale leases uncertain without removal, and fits responsive themes", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  const pageErrors: string[] = [];
  page.on("pageerror", (error) =>
    pageErrors.push(error.message || String(error)),
  );

  let deliverShortLease = false;
  let force503 = false;
  let fetchesWhileHidden = 0;
  let trackingHidden = false;
  let resumeFetches = 0;
  let trackingResume = false;

  try {
    await page.clock.install({ time: Date.now() });

    await page.route("**/api/board", async (route) => {
      if (route.request().resourceType() !== "fetch") {
        await route.continue();
        return;
      }
      if (trackingHidden) fetchesWhileHidden += 1;
      if (trackingResume) resumeFetches += 1;

      if (force503) {
        await route.fulfill({
          status: 503,
          contentType: "text/plain",
          body: "unavailable",
        });
        return;
      }

      if (deliverShortLease) {
        deliverShortLease = false;
        const resp = await route.fetch();
        const body = await resp.json();
        const baseMs = Date.parse(body.generated_at);
        const expiresSoon = new Date(baseMs + 15_000).toISOString();
        body.active_attempts = body.active_attempts.map((a: any) =>
          a.issue_display_id === "ISSUE-2"
            ? { ...a, lease_expires_at: expiresSoon }
            : a,
        );
        await route.fulfill({
          status: 200,
          contentType: "application/json; charset=utf-8",
          headers: {
            ETag: '"synthetic-short-lease-hidden"',
            "cache-control": "no-store",
          },
          body: JSON.stringify(body),
        });
        return;
      }

      await route.continue();
    });

    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");
    await page.clock.pauseAt(await page.evaluate(() => Date.now()));

    deliverShortLease = true;
    await fixture.call("update_issue", {
      issue_id: "ISSUE-4",
      expected_version: 1,
      changes: { title: "Trigger hidden tab check" },
    });
    await expect(
      app.locator('.attempt-row[data-lease-state="warning"]'),
    ).toHaveCount(1);

    // Hide tab and advance past expiry: zero requests may be sent while hidden.
    trackingHidden = true;
    await page.evaluate(() => {
      Object.defineProperty(document, "visibilityState", {
        configurable: true,
        get: () => "hidden",
      });
      Object.defineProperty(document, "hidden", {
        configurable: true,
        get: () => true,
      });
      document.dispatchEvent(new Event("visibilitychange"));
    });
    await page.clock.runFor(20_000);
    expect(fetchesWhileHidden).toBe(0);
    trackingHidden = false;

    // Restore tab -> single catch-up fetch (no burst) and stale 503 preserves rows as uncertain.
    trackingResume = true;
    force503 = true;
    await page.evaluate(() => {
      Object.defineProperty(document, "visibilityState", {
        configurable: true,
        get: () => "visible",
      });
      Object.defineProperty(document, "hidden", {
        configurable: true,
        get: () => false,
      });
      document.dispatchEvent(new Event("visibilitychange"));
    });
    await expect(app.locator(".connection")).toContainText("Stale");
    expect(resumeFetches).toBe(1);
    trackingResume = false;

    // Rows remain visible with stale/Uncertain state even past expiry.
    await page.clock.runFor(5_000);
    const rows = app.locator(".attempt-row");
    await expect(rows).toHaveCount(2);
    await expect(rows.nth(0)).toHaveAttribute("data-lease-state", "stale");
    await expect(rows.nth(0).locator(".lease-note")).toHaveText("Uncertain");

    // Responsive check at 390px and 1440px in Light and Dark themes.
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
    await fixture.close();
  }
});
