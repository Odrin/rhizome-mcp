import { expect, test } from "@playwright/test";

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

test("search-hit variants render safe owners, highlights, and literal fallbacks", async ({
  page,
}) => {
  // display: prefers issue_display_id
  await page.goto("/playground/?example=search-hit&variant=display");
  await expect(page.getByRole("link", { name: "View ISSUE-42" })).toHaveAttribute(
    "href",
    "/issues/ISSUE-42",
  );
  await expect(page.locator("[data-board-search-result] mark")).toHaveText([
    "payment",
  ]);

  // orphan: plain text, no link
  await page.goto("/playground/?example=search-hit&variant=orphan");
  await expect(page.locator("[data-board-search-result] a")).toHaveCount(0);
  await page.locator('summary[aria-label="Record details"]').click();
  await expect(page.getByText("No owning issue")).toBeVisible();

  // decision: falls back to ULID issue_id when issue_display_id is absent
  await page.goto("/playground/?example=search-hit&variant=decision");
  await expect(
    page.getByRole("link", { name: "View 01ISSUE000000000000000417" }),
  ).toHaveAttribute("href", "/issues/01ISSUE000000000000000417");

  // reservation: renders reservation entity type and owner link
  await page.goto("/playground/?example=search-hit&variant=reservation");
  await expect(page.locator(".search-hit-type")).toHaveText("reservation");
  await expect(page.getByRole("link", { name: "View ISSUE-2" })).toHaveAttribute(
    "href",
    "/issues/ISSUE-2",
  );

  // highlights: multiple balanced <mark> tags
  await page.goto("/playground/?example=search-hit&variant=highlights");
  await expect(page.locator("[data-board-search-result] mark")).toHaveText([
    "payment",
    "webhook",
    "idempotency",
  ]);

  // malformed: nested/unclosed/empty brackets remain literal text with zero <mark>
  await page.goto("/playground/?example=search-hit&variant=malformed");
  await expect(page.locator("[data-board-search-result] mark")).toHaveCount(0);
  await expect(page.locator(".search-hit-snippet")).toContainText(
    "[unclosed and [nested [marker]] and []",
  );

  // hostile: zero injected elements or executed scripts
  await page.goto("/playground/?example=search-hit&variant=hostile");
  await expect(page.locator("[data-board-search-result] img")).toHaveCount(0);
  await expect(page.locator("[data-board-search-result] script")).toHaveCount(0);
  await expect(page.locator("[data-board-search-result] b")).toHaveCount(0);
  expect(await page.evaluate(() => (window as any).__xss ?? null)).toBeNull();
  await expect(page.locator("[data-board-search-result] mark")).toHaveText([
    "</mark><script>window.__xss=1</script>",
  ]);
});

test("search-hit variants have no horizontal overflow in light and dark themes", async ({
  page,
}) => {
  for (const width of [390, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    for (const theme of ["Light", "Dark"]) {
      await page.goto("/playground/?example=search-hit&variant=long");
      await page.getByRole("radio", { name: theme }).click();
      expect(
        await page.evaluate(
          () => document.documentElement.scrollWidth <= innerWidth,
        ),
      ).toBe(true);
    }
  }
});
