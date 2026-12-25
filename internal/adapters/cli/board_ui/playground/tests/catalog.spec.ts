import { test, expect } from "@playwright/test";

test.beforeEach(async ({ page }) => {
  page.on("pageerror", (error) => {
    throw error;
  });
  page.on("request", (request) => {
    const url = new URL(request.url());
    if (url.hostname !== "127.0.0.1" || url.pathname.startsWith("/api/")) {
      throw new Error(`Unexpected request: ${url}`);
    }
  });
});

test.afterEach(async ({ page }, testInfo) => {
  if (testInfo.status !== testInfo.expectedStatus) {
    await testInfo.attach("failure", {
      body: await page.screenshot({ fullPage: true }),
      contentType: "image/png",
    });
  }
});

test("every registered example and variant renders cleanly with repeatable deep links", async ({
  page,
}) => {
  await page.goto("/playground/?example=invalid&variant=invalid");
  await expect(page.getByLabel("Example")).toHaveValue("tokens");
  const idsInCatalog = await page
    .getByLabel("Example")
    .locator("option")
    .evaluateAll((options) =>
      options.map((option) => (option as HTMLOptionElement).value),
    );
  expect(idsInCatalog.length).toBeGreaterThanOrEqual(17);

  for (const id of idsInCatalog) {
    await page.getByLabel("Example").selectOption(id);
    const variants = await page
      .getByLabel("Variant")
      .locator("option")
      .evaluateAll((options) =>
        options.map((option) => (option as HTMLOptionElement).value),
      );
    expect(variants.length).toBeGreaterThan(0);

    for (const variant of variants) {
      await page.goto(`/playground/?example=${id}&variant=${variant}`);
      await expect(page.getByLabel("Example")).toHaveValue(id);
      await expect(page.getByLabel("Variant")).toHaveValue(variant);
      const preview = page.getByTestId("playground-preview");
      await expect(preview).toHaveCount(1);
      await expect(preview).toBeVisible();
      const hasContent = await preview.evaluate(
        (el) => el.childElementCount > 0 || (el.textContent?.trim().length ?? 0) > 0,
      );
      expect(hasContent).toBe(true);
      const ids = await page
        .locator("[id]")
        .evaluateAll((els) => els.map((el) => el.id));
      expect(ids.every(Boolean)).toBe(true);
      expect(new Set(ids).size).toBe(ids.length);
    }
  }

  await page.goto("/playground/?example=issue-link&variant=display");
  await expect(page.getByRole("link", { name: "ISSUE-42" })).toHaveAttribute(
    "href",
    "/issues/ISSUE-42",
  );
  await page.getByRole("link", { name: "ISSUE-42" }).click();
  await expect(page.getByRole("status")).toContainText("/issues/ISSUE-42");
  await page.getByLabel("Variant").selectOption("ulid");
  await page.goBack();
  await expect(page.getByLabel("Variant")).toHaveValue("display");
  await page.goForward();
  await expect(page.getByLabel("Variant")).toHaveValue("ulid");
});

test("representative examples fit 390 and 1440 in light and dark themes", async ({
  page,
}, testInfo) => {
  const representatives: readonly [string, string][] = [
    ["shell", "overview"],
    ["search-hit", "display"],
    ["gate-progress", "partial"],
    ["reservation-list", "released"],
    ["attempt-row", "active"],
    ["overview", "list-101"],
    ["graph", "dependency"],
  ];

  for (const [example, variant] of representatives) {
    for (const width of [390, 1440]) {
      await page.setViewportSize({ width, height: 900 });
      await page.goto(`/playground/?example=${example}&variant=${variant}`);
      for (const theme of ["Light", "Dark"] as const) {
        await page.getByRole("radio", { name: theme }).click();
        expect(
          await page.evaluate(
            () => document.documentElement.scrollWidth <= innerWidth,
          ),
          `${example}/${variant} at ${width}px (${theme}) overflows horizontally`,
        ).toBe(true);
        if (
          (example === "shell" ||
            example === "search-hit" ||
            example === "graph") &&
          width === 1440
        ) {
          await testInfo.attach(`${example}-${variant}-${theme.toLowerCase()}-${width}`, {
            body: await page.screenshot({ fullPage: true }),
            contentType: "image/png",
          });
        }
      }
    }
  }
});

test("system theme follows OS preference switching", async ({ page }) => {
  await page.emulateMedia({ colorScheme: "dark" });
  await page.goto("/playground/?example=shell&variant=overview");
  await expect(page.getByRole("radio", { name: "System" })).toBeChecked();
  const darkBg = await page.evaluate(() =>
    getComputedStyle(document.querySelector(".rhizome-board")!).backgroundColor,
  );
  expect(darkBg).toBe("rgb(16, 18, 20)");

  await page.emulateMedia({ colorScheme: "light" });
  await expect
    .poll(() =>
      page.evaluate(() =>
        getComputedStyle(document.querySelector(".rhizome-board")!).backgroundColor,
      ),
    )
    .toBe("rgb(247, 248, 250)");
});
