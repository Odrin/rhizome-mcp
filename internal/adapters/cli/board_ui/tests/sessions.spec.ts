import { BoardFixture, expect, test } from "./fixtures.js";

test("groups by session_id only, keeps equal labels on distinct IDs and anonymous attempts separate, and switches back to default view", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  try {
    const sessA = await fixture.call("create_agent_session", {
      client_name: "test-agent",
      agent_label: "shared-label",
    });
    const sessB = await fixture.call("create_agent_session", {
      client_name: "test-agent",
      agent_label: "shared-label",
    });
    const sessAId: string = sessA.session?.id ?? sessA.id;
    const sessAHandle: string =
      sessA.agent_session_handle ?? sessA.handle ?? "";
    const sessBId: string = sessB.session?.id ?? sessB.id;
    const sessBHandle: string =
      sessB.agent_session_handle ?? sessB.handle ?? "";
    expect(sessAId).toBeTruthy();
    expect(sessBId).toBeTruthy();
    expect(sessAId).not.toBe(sessBId);

    const tA1 = await fixture.call("create_issue", {
      type: "task",
      title: "Session A task 1",
      status: "ready",
    });
    const tA2 = await fixture.call("create_issue", {
      type: "task",
      title: "Session A task 2",
      status: "ready",
    });
    const tB1 = await fixture.call("create_issue", {
      type: "task",
      title: "Session B task 1",
      status: "ready",
    });

    const idA1 = tA1.display_id ?? tA1.issue?.display_id ?? tA1.id;
    const idA2 = tA2.display_id ?? tA2.issue?.display_id ?? tA2.id;
    const idB1 = tB1.display_id ?? tB1.issue?.display_id ?? tB1.id;

    await fixture.call("claim_issue", {
      issue_id: idA1,
      agent_session_handle: sessAHandle,
      lease_seconds: 900,
      resources: [{ kind: "file", path: "internal/a.go" }],
    });
    await fixture.call("claim_issue", {
      issue_id: idA2,
      agent_session_handle: sessAHandle,
      lease_seconds: 900,
    });
    await fixture.call("claim_issue", {
      issue_id: idB1,
      agent_session_handle: sessBHandle,
      lease_seconds: 900,
      resources: [{ kind: "file", path: "internal/b.go" }],
    });

    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");

    // Default view shows individual attempt rows (5 total: ISSUE-2, ISSUE-6, A1, A2, B1).
    await expect(app.locator(".attempt-row")).toHaveCount(5);

    // Switch to By session.
    await app.getByRole("button", { name: "By session" }).click();
    await expect(app.locator("[data-session-summary]")).toBeVisible();

    // Session A groups BOTH of its tasks and held path together.
    const cardA = app.locator(`[data-session-id="${sessAId}"]`);
    await expect(cardA).toHaveCount(1);
    await expect(cardA).toContainText("shared-label");
    await expect(cardA).toContainText("2 attempts");
    await expect(cardA).toContainText("Session A task 1");
    await expect(cardA).toContainText("Session A task 2");
    await expect(cardA).toContainText("internal/a.go");
    await expect(cardA).not.toContainText("internal/b.go");

    // Session B stays SEPARATE despite identical agent_label.
    const cardB = app.locator(`[data-session-id="${sessBId}"]`);
    await expect(cardB).toHaveCount(1);
    await expect(cardB).toContainText("shared-label");
    await expect(cardB).toContainText("1 attempt");
    await expect(cardB).toContainText("Session B task 1");
    await expect(cardB).toContainText("internal/b.go");
    await expect(cardB).not.toContainText("internal/a.go");

    // Anonymous attempts (ISSUE-2, ISSUE-6) never share ownership.
    const anonCards = app.locator('[data-anonymous="true"]');
    await expect(anonCards).toHaveCount(2);
    await expect(anonCards.nth(0)).toContainText("No session ID");
    await expect(anonCards.nth(1)).toContainText("No session ID");

    // Switch back to default By attempt view.
    await app.getByRole("button", { name: "By attempt" }).click();
    await expect(app.locator(".attempt-row")).toHaveCount(5);
    await expect(app.locator("[data-session-summary]")).toHaveCount(0);
  } finally {
    await fixture.close();
  }
});

test("shows renewal, expiry, partially available reservations, and truncation notices in session view across themes", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  const pageErrors: string[] = [];
  page.on("pageerror", (error) =>
    pageErrors.push(error.message || String(error)),
  );
  let phase: "warn" | "renew" | "expire" = "warn";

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
      const baseMs = Date.parse(body.generated_at);
      body.truncation.active_attempts = true;
      body.truncation.active_reservations = true;
      body.active_reservations.push({
        id: "01UNLISTED000000000000001",
        issue_id: "01ISS-UNLISTED",
        attempt_id: "01ATT-UNLISTED",
        issue_display_id: "ISSUE-99",
        kind: "file",
        display_value: "internal/unlisted.go",
      });

      if (phase === "warn") {
        body.active_attempts = body.active_attempts.map((a: any) =>
          a.issue_display_id === "ISSUE-2"
            ? {
                ...a,
                session_id: "01SES-WARN",
                session_label: "worker-warn",
                lease_expires_at: new Date(baseMs + 90_000).toISOString(),
              }
            : a,
        );
      } else if (phase === "renew") {
        body.active_attempts = body.active_attempts.map((a: any) =>
          a.issue_display_id === "ISSUE-2"
            ? {
                ...a,
                session_id: "01SES-WARN",
                session_label: "worker-warn",
                lease_expires_at: new Date(baseMs + 600_000).toISOString(),
              }
            : a,
        );
      } else {
        body.active_attempts = body.active_attempts.filter(
          (a: any) => a.issue_display_id !== "ISSUE-2",
        );
      }

      await route.fulfill({
        status: 200,
        contentType: "application/json; charset=utf-8",
        headers: {
          ETag: `"synthetic-session-${phase}"`,
          "cache-control": "no-store",
        },
        body: JSON.stringify(body),
      });
    });

    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");

    await fixture.call("update_issue", {
      issue_id: "ISSUE-4",
      expected_version: 1,
      changes: { title: "Trigger warn session view" },
    });

    await app.getByRole("button", { name: "By session" }).click();
    const warnCard = app.locator('[data-session-id="01SES-WARN"]');
    await expect(warnCard).toHaveAttribute("data-lease-state", "warning");
    await expect(warnCard).toContainText("Expiring");
    await expect(app.getByText("Showing the first 100 active attempts.")).toBeVisible();
    await expect(app.getByText("Showing the first 100 active reservations.")).toBeVisible();
    await expect(app.getByText("Unlisted reservation holders")).toBeVisible();
    await expect(app.getByText("internal/unlisted.go")).toBeVisible();

    // Renewal returns card to normal.
    phase = "renew";
    await fixture.call("update_issue", {
      issue_id: "ISSUE-4",
      expected_version: 2,
      changes: { title: "Trigger renew session view" },
    });
    await expect(warnCard).toHaveAttribute("data-lease-state", "normal", {
      timeout: 10_000,
    });

    // Server expiry removes session group cleanly.
    phase = "expire";
    await fixture.call("update_issue", {
      issue_id: "ISSUE-4",
      expected_version: 3,
      changes: { title: "Trigger expire session view" },
    });
    await expect(warnCard).toHaveCount(0, { timeout: 10_000 });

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
