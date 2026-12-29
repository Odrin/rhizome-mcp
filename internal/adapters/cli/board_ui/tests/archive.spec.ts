import { BoardFixture, expect, test } from "./fixtures.js";

test("default excludes archived records; archive-only IDs and text appear with Include archived and round-trip via history and detail return", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  const apiRequests: string[] = [];
  page.on("request", (req) => {
    const url = new URL(req.url());
    if (url.pathname === "/api/search") apiRequests.push(req.url());
  });

  try {
    await fixture.call("update_issue", {
      issue_id: "ISSUE-5",
      expected_version: 1,
      changes: {
        description: "Unique archive_only_needle token for search check.",
      },
    });
    await fixture.call("archive_issue", {
      issue_id: "ISSUE-5",
      expected_version: 2,
    });
    const archivedList = await fixture.call("list_issues", {
      include_archived: true,
    });
    const issue5 = archivedList.items.find(
      (i: any) => i.display_id === "ISSUE-5",
    );
    expect(issue5?.id).toBeTruthy();

    // Default excludes archives.
    await page.goto(`${fixture.url}/search`);
    const archiveSwitch = app.getByRole("switch", { name: "Include archived" });
    await expect(archiveSwitch).toHaveAttribute("data-state", "unchecked");
    expect(new URL(page.url()).searchParams.has("include_archived")).toBe(false);

    // Toggling Include archived with empty query syncs URL without calling /api/search.
    await archiveSwitch.click();
    await expect(archiveSwitch).toHaveAttribute("data-state", "checked");
    await expect(page).toHaveURL(/include_archived=true/);
    expect(apiRequests).toHaveLength(0);
    await archiveSwitch.click();
    await expect(archiveSwitch).toHaveAttribute("data-state", "unchecked");
    expect(new URL(page.url()).searchParams.has("include_archived")).toBe(false);
    expect(apiRequests).toHaveLength(0);

    // Archive-only ISSUE-N, ULID, and text queries return 0 results by default.
    const queryInput = app.getByLabel("Search query");
    for (const term of ["ISSUE-5", issue5.id, "archive_only_needle"]) {
      await queryInput.fill(term);
      await queryInput.press("Enter");
      await expect(app.getByText("No matching records.")).toBeVisible();
    }

    // Enabling Include archived reveals the text match and updates URL.
    await archiveSwitch.click();
    await expect(archiveSwitch).toHaveAttribute("data-state", "checked");
    await expect(page).toHaveURL(/include_archived=true/);
    await expect(app.locator("[data-board-search-results] li")).toHaveCount(1);
    await expect(
      app.locator("[data-board-search-results] li").first(),
    ).toContainText("ISSUE-5");

    // Archive-only ISSUE-N and ULID matches work with Include archived enabled.
    await queryInput.fill("ISSUE-5");
    await queryInput.press("Enter");
    await expect(
      app.locator("[data-board-search-results] li").first(),
    ).toContainText("ISSUE-5");

    await queryInput.fill(issue5.id);
    await queryInput.press("Enter");
    await expect(
      app.locator("[data-board-search-results] li").first(),
    ).toContainText("ISSUE-5");

    // Narrow to Issues type filter and verify URL sync.
    await app.getByRole("button", { name: "Issues" }).click();
    await expect(
      app.getByRole("button", { name: "Issues" }),
    ).toHaveAttribute("aria-pressed", "true");
    const filteredURL = new URL(page.url());
    expect(filteredURL.searchParams.get("entity_type")).toBe("issue");
    expect(filteredURL.searchParams.get("include_archived")).toBe("true");
    expect(filteredURL.searchParams.get("q")).toBe(issue5.id);

    // Navigate to archived issue detail and return via Back to search preserving context.
    await app
      .locator('[data-board-search-results] a[href="/issues/ISSUE-5"]')
      .first()
      .click();
    await expect(page).toHaveURL(`${fixture.url}/issues/ISSUE-5`);
    await expect(app.locator(".archived-badge")).toHaveText("Archived");
    const backLink = app.getByRole("link", { name: "← Back to search" });
    await expect(backLink).toBeVisible();
    const backHref = (await backLink.getAttribute("href"))!;
    expect(backHref).toContain("entity_type=issue");
    expect(backHref).toContain("include_archived=true");
    await backLink.click();

    await expect(page).toHaveURL(/\/search\?/);
    await expect(archiveSwitch).toHaveAttribute("data-state", "checked");
    await expect(
      app.getByRole("button", { name: "Issues" }),
    ).toHaveAttribute("aria-pressed", "true");
    await expect(queryInput).toHaveValue(issue5.id);
    await expect(
      app.locator("[data-board-search-results] li").first(),
    ).toContainText("ISSUE-5");

    // Back/Forward restores previous search state.
    await page.goBack();
    await expect(
      app.getByRole("button", { name: "All" }),
    ).toHaveAttribute("aria-pressed", "true");
    await page.goForward();
    await expect(
      app.getByRole("button", { name: "Issues" }),
    ).toHaveAttribute("aria-pressed", "true");
  } finally {
    await fixture.close();
  }
});

test("resets pagination cursor when toggling Include archived and drops stale responses in cancel races", async ({
  binary,
  page,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const app = page.locator("#board-app");
  const seenCalls: { q: string; includeArchived: string | null; cursor: string | null }[] = [];
  let releaseSlow!: () => void;
  const slowGate = new Promise<void>((resolve) => {
    releaseSlow = resolve;
  });

  try {
    await page.route("**/api/search?*", async (route) => {
      const url = new URL(route.request().url());
      const q = url.searchParams.get("q") ?? "";
      const includeArchived = url.searchParams.get("include_archived");
      const cursor = url.searchParams.get("cursor");
      seenCalls.push({ q, includeArchived, cursor });

      if (q === "paged_archive" && !cursor && includeArchived !== "true") {
        await route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify({
            results: [
              {
                entity_type: "issue",
                entity_id: "P1",
                title: "Page 1 active",
                snippet: "first",
                score: 1,
                issue_id: "ISSUE-2",
                issue_display_id: "ISSUE-2",
              },
            ],
            next_cursor: "cur-2",
            has_more: true,
          }),
        });
        return;
      }
      if (q === "paged_archive" && cursor === "cur-2") {
        await route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify({
            results: [
              {
                entity_type: "issue",
                entity_id: "P2",
                title: "Page 2 active",
                snippet: "second",
                score: 0.9,
                issue_id: "ISSUE-3",
                issue_display_id: "ISSUE-3",
              },
            ],
            next_cursor: null,
            has_more: false,
          }),
        });
        return;
      }
      if (q === "paged_archive" && includeArchived === "true") {
        await route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify({
            results: [
              {
                entity_type: "issue",
                entity_id: "ARCH-1",
                title: "Archived page 1",
                snippet: "fresh",
                score: 1,
                issue_id: "ISSUE-5",
                issue_display_id: "ISSUE-5",
              },
            ],
            next_cursor: null,
            has_more: false,
          }),
        });
        return;
      }
      if (q === "race_token" && includeArchived !== "true") {
        await slowGate;
        await route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify({
            results: [
              {
                entity_type: "issue",
                entity_id: "STALE-1",
                title: "Non-archived stale",
                snippet: "stale",
                score: 1,
                issue_id: "ISSUE-2",
              },
            ],
            next_cursor: null,
            has_more: false,
          }),
        });
        return;
      }
      if (q === "race_token" && includeArchived === "true") {
        await route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify({
            results: [
              {
                entity_type: "issue",
                entity_id: "WIN-1",
                title: "Archived winner",
                snippet: "winner",
                score: 1,
                issue_id: "ISSUE-5",
              },
            ],
            next_cursor: null,
            has_more: false,
          }),
        });
        return;
      }
      await route.continue();
    });

    // Cursor reset after Load more.
    await page.goto(`${fixture.url}/search`);
    const queryInput = app.getByLabel("Search query");
    await queryInput.fill("paged_archive");
    await queryInput.press("Enter");
    await expect(app.getByText("Page 1 active")).toBeVisible();

    await app.getByRole("button", { name: "Load more" }).click();
    await expect(app.getByText("Page 2 active")).toBeVisible();

    const archiveSwitch = app.getByRole("switch", { name: "Include archived" });
    await archiveSwitch.click();
    await expect(app.getByText("Archived page 1")).toBeVisible();
    const afterToggle = seenCalls[seenCalls.length - 1]!;
    expect(afterToggle).toEqual({
      q: "paged_archive",
      includeArchived: "true",
      cursor: null,
    });
    expect(new URL(page.url()).searchParams.has("cursor")).toBe(false);

    // Cursor reset from direct deep link containing cursor=cur-2.
    await page.goto(`${fixture.url}/search?q=paged_archive&cursor=cur-2`);
    await archiveSwitch.click();
    await expect(app.getByText("Archived page 1")).toBeVisible();
    expect(seenCalls[seenCalls.length - 1]).toEqual({
      q: "paged_archive",
      includeArchived: "true",
      cursor: null,
    });
    expect(new URL(page.url()).searchParams.has("cursor")).toBe(false);

    // Cancel race: slow non-archived response must not overwrite fast archived response.
    await archiveSwitch.click();
    await queryInput.fill("race_token");
    await queryInput.press("Enter");
    await archiveSwitch.click();
    await expect(app.getByText("Archived winner")).toBeVisible();
    releaseSlow();
    await page.waitForTimeout(200);
    await expect(app.getByText("Non-archived stale")).toHaveCount(0);
    await expect(app.getByText("Archived winner")).toBeVisible();
  } finally {
    await fixture.close();
  }
});

test("copies escaped filtered search link and port-independent relative path with manual fallback and no storage persistence", async ({
  binary,
  browser,
}) => {
  const fixture = await BoardFixture.create(binary, "seeded");
  const specialQuery = '"rate-limit" & a=b+c#1';
  const expectedPath = `/search?${new URLSearchParams({
    q: specialQuery,
    entity_type: "issue",
    include_archived: "true",
  }).toString()}`;
  const expectedFullURL = `${fixture.url}${expectedPath}`;

  try {
    // Part A: Clipboard write succeeds.
    const clipContext = await browser.newContext({ timezoneId: "UTC" });
    try {
      const page = await clipContext.newPage();
      await page.addInitScript(() => {
        (window as any).__copied = [];
        Object.defineProperty(navigator, "clipboard", {
          configurable: true,
          value: {
            writeText: async (text: string) => {
              (window as any).__copied.push(text);
            },
          },
        });
      });

      const app = page.locator("#board-app");
      await page.goto(`${fixture.url}/search`);
      await app.getByLabel("Search query").fill(specialQuery);
      await app.getByLabel("Search query").press("Enter");
      await app.getByRole("switch", { name: "Include archived" }).click();
      await app.getByRole("button", { name: "Issues" }).click();

      await app.getByRole("button", { name: "Copy link" }).click();
      await expect(app.getByText("Copied search link.")).toBeVisible();
      await app.getByRole("button", { name: "Copy path" }).click();
      await expect(
        app.getByText("Copied relative path (works across server ports)."),
      ).toBeVisible();

      const copied = await page.evaluate<string[]>(() => (window as any).__copied);
      expect(copied).toEqual([expectedFullURL, expectedPath]);
      expect(copied[1]).toMatch(/^\/search\?/);
      expect(copied[1]).not.toContain("127.0.0.1");

      // Navigating to the copied relative path restores query, type, and archive state.
      await page.goto(`${fixture.url}${copied[1]!}`);
      await expect(app.getByLabel("Search query")).toHaveValue(specialQuery);
      await expect(
        app.getByRole("button", { name: "Issues" }),
      ).toHaveAttribute("aria-pressed", "true");
      await expect(
        app.getByRole("switch", { name: "Include archived" }),
      ).toHaveAttribute("data-state", "checked");

      // Never persist query text in localStorage or sessionStorage.
      const storedValues = await page.evaluate(() => ({
        local: Object.entries(window.localStorage),
        session: Object.entries(window.sessionStorage),
      }));
      expect(JSON.stringify(storedValues)).not.toContain("rate-limit");
      expect(JSON.stringify(storedValues)).not.toContain(specialQuery);
    } finally {
      await clipContext.close();
    }

    // Part B: Clipboard write denied -> manual fallback opens with selectable values & responsive themes.
    const deniedContext = await browser.newContext({ timezoneId: "UTC" });
    try {
      const page = await deniedContext.newPage();
      const pageErrors: string[] = [];
      page.on("pageerror", (error) =>
        pageErrors.push(error.message || String(error)),
      );
      await page.addInitScript(() => {
        Object.defineProperty(navigator, "clipboard", {
          configurable: true,
          value: {
            writeText: async () => {
              throw new DOMException("Clipboard denied", "NotAllowedError");
            },
          },
        });
      });

      const app = page.locator("#board-app");
      await page.goto(expectedFullURL);
      await app.getByRole("button", { name: "Copy link" }).click();

      const fullInput = app.getByLabel("Current server link");
      const relInput = app.getByLabel("Relative path (across server ports)");
      await expect(fullInput).toBeVisible();
      await expect(fullInput).toBeFocused();
      await expect(fullInput).toHaveValue(expectedFullURL);
      await expect(relInput).toHaveValue(expectedPath);
      expect(pageErrors).toEqual([]);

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
    } finally {
      await deniedContext.close();
    }
  } finally {
    await fixture.close();
  }
});
