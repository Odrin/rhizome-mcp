import { test, expect } from "@playwright/test";

test.beforeEach(async ({ page }) => {
  page.on("pageerror", (error) => {
    throw error;
  });
  page.on("request", (request) => {
    const url = new URL(request.url());
    if (url.hostname !== "127.0.0.1" || url.pathname.startsWith("/api/"))
      throw new Error(`Unexpected request: ${url}`);
  });
});

test("retry resets and theme controls work with keyboard", async ({ page }) => {
  await page.goto("/playground/?example=panel&variant=error");
  await page.getByRole("button", { name: "Retry" }).click();
  await expect(page.getByText("Retries: 1")).toBeVisible();
  await page.getByLabel("Variant").selectOption("empty");
  await expect(page.getByText("Retries: 0")).toBeVisible();
  await page.getByRole("radio", { name: "Dark" }).focus();
  await page.keyboard.press("Space");
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  await page.getByRole("radio", { name: "System" }).focus();
  await page.keyboard.press("Space");
  await expect(page.locator("html")).not.toHaveAttribute("data-theme");
});

test("responsive previews and screenshots", async ({ page }) => {
  for (const width of [320, 390, 768, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/playground/?example=shell&variant=overview");
    expect(
      await page.evaluate(
        () => document.documentElement.scrollWidth <= innerWidth,
      ),
    ).toBeTruthy();
    if (width === 390 || width === 1440)
      for (const theme of ["Light", "Dark"]) {
        await page.getByRole("radio", { name: theme }).click();
        await page.screenshot({
          path: test.info().outputPath(`${theme.toLowerCase()}-${width}.png`),
          fullPage: true,
        });
      }
  }
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.evaluate(() => {
    document.body.style.zoom = "200%";
  });
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
  ).toBeTruthy();
});

test("system theme follows OS, denied storage and listener cleanup", async ({
  page,
}) => {
  await page.addInitScript(() => {
    Object.defineProperty(window, "localStorage", {
      get() {
        throw new Error("denied");
      },
    });
    const original = window.matchMedia.bind(window);
    const counts = { added: 0, removed: 0 };
    Object.assign(window, { themeCounts: counts });
    window.matchMedia = (query) => {
      const result = original(query);
      const add = result.addEventListener.bind(result);
      const remove = result.removeEventListener.bind(result);
      result.addEventListener = ((...args: Parameters<typeof add>) => {
        counts.added++;
        add(...args);
      }) as typeof result.addEventListener;
      result.removeEventListener = ((...args: Parameters<typeof remove>) => {
        counts.removed++;
        remove(...args);
      }) as typeof result.removeEventListener;
      return result;
    };
  });
  await page.emulateMedia({ colorScheme: "dark" });
  await page.goto("/playground/?example=theme-selector&variant=system");
  await expect(page.getByRole("radio", { name: "System" })).toBeChecked();
  await expect(page.locator("html")).not.toHaveAttribute("data-theme");
  await page.getByRole("radio", { name: "Light" }).click();
  await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
  await page.getByRole("radio", { name: "System" }).click();
  await page.getByLabel("Example").selectOption("shell");
  const counts = await page.evaluate(
    () =>
      (window as unknown as { themeCounts: { added: number; removed: number } })
        .themeCounts,
  );
  expect(counts.removed).toBeGreaterThanOrEqual(2);
  expect(counts.added - counts.removed).toBe(1);
});

test("examples show their prescribed states and active navigation", async ({
  page,
}) => {
  await page.goto("/playground/?example=tokens&variant=default");
  for (const label of ["Surfaces & text", "Issue states", "Typography", "Spacing · px", "Components"])
    await expect(page.getByRole("heading", { name: label })).toBeVisible();
  await expect(page.locator(".swatch")).toHaveCount(8);
  await page.goto("/playground/?example=status-label&variant=all");
  for (const status of [
    "Open",
    "Ready",
    "In progress",
    "Blocked",
    "In review",
    "Done",
    "Cancelled",
  ])
    await expect(
      page.getByTestId("playground-preview").getByText(status, { exact: true }),
    ).toBeVisible();
  for (const state of [
    "connecting",
    "live",
    "polling",
    "stale",
    "stale-unknown",
  ]) {
    await page.goto(`/playground/?example=connection-status&variant=${state}`);
    await expect(
      page.getByTestId("playground-preview").getByRole("status"),
    ).toContainText(
      state.startsWith("stale")
        ? "Stale"
        : state[0].toUpperCase() + state.slice(1),
    );
  }
  await page.goto("/playground/?example=issue-link&variant=long");
  await expect(page.getByRole("link", { name: "ISSUE-42" })).toHaveAttribute(
    "href",
    "/issues/ISSUE-42",
  );
  await expect(page.getByText(/very long example issue title/)).toBeVisible();
  await page.goto("/playground/?example=panel&variant=truncated");
  await expect(
    page.getByText("Showing 100 of more than 100 issues"),
  ).toBeVisible();
  await expect(
    page.getByTestId("playground-preview").locator("li"),
  ).toHaveCount(100);
  await page.goto("/playground/?example=panel&variant=complete");
  await expect(page.getByText(/Showing the first/)).toHaveCount(0);
  for (const [variant, link] of [
    ["overview", "Overview"],
    ["search", "Search"],
    ["graph", "Graph"],
  ]) {
    await page.goto(`/playground/?example=shell&variant=${variant}`);
    await expect(
      page.getByRole("link", { name: link, exact: true }),
    ).toHaveAttribute("aria-current", "page");
    await expect(page.locator("[data-saved-views-toggle]")).toBeVisible();
    await expect(page.locator("[data-changes-toggle]")).toBeVisible();
  }
  await page.goto("/playground/?example=shell&variant=issue");
  await expect(
    page.locator('nav[aria-label="Main navigation"] a[aria-current="page"]'),
  ).toHaveCount(0);
  await expect(page.locator("[data-saved-views-toggle]")).toBeVisible();
  await expect(page.locator("[data-changes-toggle]")).toBeVisible();
  await page.getByRole("link", { name: "Overview", exact: true }).focus();
  expect(
    await page
      .getByRole("link", { name: "Overview", exact: true })
      .evaluate((el) => getComputedStyle(el).outlineWidth),
  ).toBe("2px");
});

test("command palette opens via trigger, Ctrl/Cmd+K, and / outside inputs without calling /api/", async ({
  page,
}) => {
  await page.goto("/playground/?example=shell&variant=overview");
  const trigger = page.locator("[data-command-palette-trigger]");
  await expect(trigger).toBeVisible();

  // Trigger opens palette and Escape restores focus.
  await trigger.click();
  const dialog = page.locator("[data-command-palette]");
  const input = page.locator("[data-command-palette-input]");
  await expect(dialog).toBeVisible();
  await expect(input).toBeFocused();
  await expect(dialog.getByRole("option", { name: /Overview/ })).toBeVisible();
  await expect(dialog.getByRole("option", { name: /Issues/ })).toBeVisible();
  await expect(dialog.getByRole("option", { name: /Graph/ })).toBeVisible();
  await expect(dialog.getByRole("option", { name: /Search/ })).toBeVisible();

  // ArrowDown/ArrowUp moves selection across quick-nav options.
  const firstOpt = dialog.locator('[role="option"]').first();
  await expect(firstOpt).toHaveAttribute("aria-selected", "true");
  await input.press("ArrowDown");
  await expect(firstOpt).toHaveAttribute("aria-selected", "false");
  await input.press("ArrowUp");
  await expect(firstOpt).toHaveAttribute("aria-selected", "true");

  // Typing ISSUE-42 shows direct jump first.
  await input.fill("ISSUE-42");
  await expect(firstOpt).toContainText("Go to ISSUE-42");
  await expect(firstOpt).toHaveAttribute("aria-selected", "true");

  // Escape closes and restores focus to trigger.
  await input.press("Escape");
  await expect(dialog).toHaveCount(0);
  await expect(trigger).toBeFocused();

  // Ctrl+K opens and closes.
  await page.keyboard.press("Control+k");
  await expect(dialog).toBeVisible();
  await page.keyboard.press("Control+k");
  await expect(dialog).toHaveCount(0);

  // '/' inside an input does NOT open palette; '/' outside opens it.
  await page.evaluate(() => {
    const el = document.createElement("input");
    el.id = "temp-test-input";
    document.body.appendChild(el);
    el.focus();
  });
  await page.keyboard.type("/");
  await expect(dialog).toHaveCount(0);
  await page.evaluate(() => {
    document.getElementById("temp-test-input")?.remove();
    (document.activeElement as HTMLElement | null)?.blur?.();
  });
  await page.keyboard.press("/");
  await expect(dialog).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
});
