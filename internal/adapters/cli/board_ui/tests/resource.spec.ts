import { BoardFixture, expect, test } from "./fixtures.js";

test("searches displayed directory/file reservations, long paths, and unnamed sessions without extra requests", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "empty");
  const app = page.locator("#board-app");
  const apiRequests: string[] = [];
  const longPath =
    "internal/very/deeply/nested/subsystem/components/reservations/extremely_long_filename_for_layout_overflow_check.go";

  try {
    const sess = await fixture.call("create_agent_session", {
      client_name: "lookup-test",
      agent_label: "auth-worker",
    });
    const sessionId: string = sess.session?.id ?? sess.id;
    const sessionHandle: string =
      sess.agent_session_handle ?? sess.handle ?? "";

    const t1 = await fixture.call("create_issue", {
      type: "task",
      title: "Refactor auth middleware",
      status: "ready",
    });
    const t2 = await fixture.call("create_issue", {
      type: "task",
      title: "Long path refactor",
      status: "ready",
    });
    const id1 = t1.display_id ?? t1.issue?.display_id ?? t1.id;
    const id2 = t2.display_id ?? t2.issue?.display_id ?? t2.id;

    await fixture.call("claim_issue", {
      issue_id: id1,
      agent_session_handle: sessionHandle,
      lease_seconds: 900,
      resources: [
        { kind: "directory", path: "internal/auth" },
        { kind: "file", path: "internal/auth_login.go" },
      ],
    });
    await fixture.call("claim_issue", {
      issue_id: id2,
      lease_seconds: 900,
      resources: [{ kind: "file", path: longPath }],
    });

    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");
    const details = app.locator("[data-resource-lookup-details]");
    await expect(details).toHaveAttribute("open", /.*/);

    // Verify API payload never exposes comparison_value.
    const apiBody = await page.evaluate(async () =>
      (await fetch("/api/board")).text(),
    );
    expect(apiBody).not.toContain("comparison_value");

    // Record requests strictly during local lookup typing.
    page.on("request", (req) => {
      const path = new URL(req.url()).pathname;
      if (path.startsWith("/api/")) apiRequests.push(path);
    });

    const lookup = app.locator("[data-resource-lookup]");
    const input = lookup.getByLabel("Find resource owner");
    await expect(lookup.locator("[data-resource-lookup-status]")).toContainText(
      "3 displayed reservations",
    );
    await expect(lookup).toContainText("not a conflict check");

    // Directory prefix matches both directory and file under one grouped holder.
    await input.fill("./internal/auth");
    await expect(lookup.locator("[data-resource-lookup-status]")).toContainText(
      "2 matching reservations across 1 holder",
    );
    const group1 = lookup.locator("[data-resource-lookup-results] .lookup-group");
    await expect(group1).toHaveCount(1);
    await expect(group1).toHaveAttribute("data-orphan", "false");
    await expect(group1).toContainText(id1);
    await expect(group1).toContainText("auth-worker");
    await expect(group1).toContainText(sessionId);
    await expect(group1).toContainText("directory");
    await expect(group1).toContainText("file");
    await expect(group1).toContainText("internal/auth_login.go");
    await expect(group1).toContainText("UTC");

    // Long path matches unnamed/anonymous attempt without overflowing 390px viewport.
    await page.setViewportSize({ width: 390, height: 900 });
    await input.fill("extremely_long_filename");
    const group2 = lookup.locator("[data-resource-lookup-results] .lookup-group");
    await expect(group2).toHaveCount(1);
    await expect(group2).toContainText(id2);
    await expect(group2).toContainText("Unnamed session");
    await expect(group2).toContainText("No session ID");
    await expect(group2).toContainText(longPath);
    await expect(group2).toContainText("UTC");
    expect(
      await page.evaluate(
        () => document.documentElement.scrollWidth <= innerWidth,
      ),
      "horizontal overflow with long path at 390px",
    ).toBe(true);

    // Miss state explicitly states it is not a conflict check.
    await input.fill("does/not/exist.go");
    await expect(lookup.locator("[data-resource-lookup-miss]")).toContainText(
      "not a server conflict check",
    );
    await expect(lookup.locator("[data-resource-lookup-results]")).toHaveCount(
      0,
    );

    // Clear restores idle helper state; zero extra API calls were made while typing.
    await lookup.getByRole("button", { name: "Clear" }).click();
    await expect(input).toHaveValue("");
    await expect(lookup.locator("[data-resource-lookup-status]")).toContainText(
      "3 displayed reservations",
    );
    expect(apiRequests).toEqual([]);
    expect(await lookup.innerText()).not.toContain("comparison_value");
  } finally {
    await fixture.close();
  }
});

test("empty resource lookup starts collapsed, expands on click, and auto-opens when reservations appear", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "empty");
  const app = page.locator("#board-app");
  try {
    await page.goto(fixture.url);
    await expect(app.locator(".connection")).toHaveText("Live");

    const details = app.locator("[data-resource-lookup-details]");
    await expect(details).not.toHaveAttribute("open", /.*/);
    await expect(details.locator("summary")).toContainText(
      "Resource lookup — No active reservations",
    );

    // Manual expand reveals lookup controls.
    await details.locator("summary").click();
    await expect(details).toHaveAttribute("open", /.*/);
    await expect(details.locator("[data-resource-lookup-status]")).toContainText(
      "No active reservations are currently displayed.",
    );

    // Collapse again, then claim an issue with a reservation -> auto-opens on live SSE update.
    await details.locator("summary").click();
    await expect(details).not.toHaveAttribute("open", /.*/);

    const created = await fixture.call("create_issue", {
      type: "task",
      title: "Reservation auto-open check",
      status: "ready",
    });
    const issueId = created.display_id ?? created.issue?.display_id ?? created.id;
    await fixture.call("claim_issue", {
      issue_id: issueId,
      lease_seconds: 900,
      resources: [{ kind: "file", path: "internal/auto_open.go" }],
    });
    await expect(details).toHaveAttribute("open", /.*/, { timeout: 10_000 });
    await expect(details.locator("[data-resource-lookup-status]")).toContainText(
      "1 displayed reservation",
    );
  } finally {
    await fixture.close();
  }
});

test("shows orphan reservation holders, truncation caveats, and responsive light/dark themes", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "empty");
  const app = page.locator("#board-app");
  const orphanAttemptId = "01ARZ3NDEKTSV4RRFFQ69G5FA9";
  const orphanIssueId = "01ARZ3NDEKTSV4RRFFQ69G5FA8";

  try {
    await page.route("**/api/board", async (route) => {
      if (route.request().resourceType() !== "fetch") {
        await route.continue();
        return;
      }
      const headers = { ...route.request().headers() };
      delete headers["if-none-match"];
      const resp = await route.fetch({ headers });
      if (resp.status() !== 200) {
        await route.fulfill({ response: resp });
        return;
      }
      const body = await resp.json();
      body.truncation.active_reservations = true;
      body.truncation.active_attempts = true;
      body.active_reservations.push({
        id: "01ARZ3NDEKTSV4RRFFQ69G5FB1",
        issue_id: orphanIssueId,
        attempt_id: orphanAttemptId,
        issue_display_id: "ISSUE-99",
        kind: "file",
        display_value: "internal/orphan/holder.go",
      });
      const responseHeaders: Record<string, string> = {
        "cache-control": "no-store",
      };
      const etag = resp.headers()["etag"];
      if (etag) {
        responseHeaders["etag"] = etag;
        responseHeaders["x-board-etag"] = etag;
      }
      await route.fulfill({
        status: 200,
        contentType: "application/json; charset=utf-8",
        headers: responseHeaders,
        body: JSON.stringify(body),
      });
    });

    await page.goto(fixture.url);
    const lookup = app.locator("[data-resource-lookup]");
    await expect(lookup.locator("[data-resource-lookup-truncated]")).toContainText(
      "first 100 active reservations and first 100 active attempts",
    );

    const input = lookup.getByLabel("Find resource owner");
    await input.fill("internal/orphan");
    const orphanGroup = lookup.locator('[data-orphan="true"]');
    await expect(orphanGroup).toHaveCount(1);
    await expect(orphanGroup).toContainText("ISSUE-99");
    await expect(orphanGroup).toContainText(orphanAttemptId);
    await expect(orphanGroup).toContainText("Outside visible attempt list");
    await expect(orphanGroup).toContainText("Expiry unavailable");
    await expect(orphanGroup).toContainText("file");
    await expect(orphanGroup).toContainText("internal/orphan/holder.go");

    await input.fill("missing/path.go");
    const miss = lookup.locator("[data-resource-lookup-miss]");
    await expect(miss).toContainText("not a server conflict check");
    await expect(miss).toContainText("truncated at 100 entries");

    for (const width of [390, 1440]) {
      await page.setViewportSize({ width, height: 900 });
      for (const theme of ["Light", "Dark"] as const) {
        await app.getByRole("radio", { name: theme }).click();
        expect(
          await page.evaluate(
            () => document.documentElement.scrollWidth <= innerWidth,
          ),
          `overflow at ${width}px (${theme})`,
        ).toBe(true);
      }
    }
  } finally {
    await fixture.close();
  }
});
