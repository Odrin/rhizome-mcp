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

test("status-counts, attempt-row, blocker-row, and review-row cover all required variants", async ({
  page,
}) => {
  await page.goto("/playground/?example=status-counts&variant=zero");
  await expect(page.locator('[data-status="ready"] .status-count-value')).toHaveText("2");
  await expect(page.locator('[data-status="blocked"] .status-count-value')).toHaveText("0");

  await page.goto("/playground/?example=status-counts&variant=unknown");
  await expect(page.getByText("paused_external")).toBeVisible();
  await expect(page.locator('[data-status="paused_external"] .status-count-value')).toHaveText("4");

  // Keyboard disclosure on attempt-row
  await page.goto("/playground/?example=attempt-row&variant=active");
  await expect(page.locator("[data-checkpoint-progress]")).toContainText(
    "3 checkpoints · last 2m ago",
  );
  await expect(page.locator("[data-checkpoint-progress] time")).toHaveAttribute(
    "title",
    "Last checkpoint 2026-12-24 09:13:00 UTC",
  );
  await expect(
    page.getByRole("button", { name: "Copy gate analysis prompt" }),
  ).toBeVisible();
  const toggle = page.getByRole("button", { name: /Expand ISSUE-2/ });
  await toggle.focus();
  await page.keyboard.press("Enter");
  await expect(page.getByText("01ATT00000000000000000001")).toBeVisible();
  await expect(page.locator(".attempt-details").getByText("internal/payments")).toBeVisible();

  // Unnamed session + none apply gates
  await page.goto("/playground/?example=attempt-row&variant=unnamed");
  await expect(page.getByText("Unnamed session")).toBeVisible();
  await expect(page.getByText("None apply")).toBeVisible();
  await expect(page.locator("[data-checkpoint-progress]")).toContainText(
    "0 checkpoints",
  );
  await expect(
    page.getByRole("button", { name: "Copy gate analysis prompt" }),
  ).toHaveCount(0);

  // Missing gate row + singular checkpoint label
  await page.goto("/playground/?example=attempt-row&variant=missing-gates");
  await expect(page.getByText("Unavailable")).toBeVisible();
  await expect(page.locator("[data-checkpoint-progress]")).toContainText(
    "1 checkpoint · last 1m ago",
  );

  // Combined blocker shows both manual reason and dependency count
  await page.goto("/playground/?example=blocker-row&variant=combined");
  await expect(page.getByText("Frozen until release sign-off.")).toBeVisible();
  await expect(page.getByText(/Blocked by/)).toBeVisible();

  // Review missing owner falls back safely to issue_id
  await page.goto("/playground/?example=review-row&variant=missing-owner");
  await expect(
    page.getByRole("link", { name: "01ISS00000000000000000099" }),
  ).toHaveAttribute("href", "/issues/01ISS00000000000000000099");
});

test("overview list-100 and list-101 render exactly 100 rows; only list-101 shows truncation hint", async ({
  page,
}) => {
  await page.goto("/playground/?example=overview&variant=list-100");
  await expect(page.locator(".attempt-row")).toHaveCount(100);
  await expect(page.getByText("Showing the first 100 active attempts.")).toHaveCount(0);

  // Entry points are immediately below Active attempts, above Blocked issues & Review requests.
  const panelOrder = await page.locator(".overview-stack > *").evaluateAll((els) =>
    els.map((el) => {
      if (el.hasAttribute("data-entry-points-panel")) return "entry-points";
      if (el.hasAttribute("data-resource-lookup-details")) return "resource-lookup";
      return el.querySelector("h2")?.textContent?.trim() ?? "";
    }),
  );
  const attemptsIdx = panelOrder.findIndex((label) => label.startsWith("Active attempts"));
  const entryIdx = panelOrder.indexOf("entry-points");
  const blockedIdx = panelOrder.findIndex((label) => label.startsWith("Blocked issues"));
  const reviewsIdx = panelOrder.findIndex((label) => label.startsWith("Review requests"));
  expect(attemptsIdx).toBeGreaterThanOrEqual(0);
  expect(entryIdx).toBe(attemptsIdx + 1);
  expect(blockedIdx).toBeGreaterThan(entryIdx);
  expect(reviewsIdx).toBeGreaterThan(entryIdx);

  // Empty Resource lookup starts collapsed with explicit summary.
  const lookupDetails = page.locator("[data-resource-lookup-details]");
  await expect(lookupDetails).not.toHaveAttribute("open", /.*/);
  await expect(lookupDetails.locator("summary")).toContainText(
    "Resource lookup — No active reservations",
  );

  await page.goto("/playground/?example=overview&variant=list-101");
  await expect(page.locator(".attempt-row")).toHaveCount(100);
  await expect(page.getByText("Showing the first 100 active attempts.")).toBeVisible();
});

test("overview long paths have no horizontal overflow in light and dark at 390 and 1440 px", async ({
  page,
}) => {
  for (const width of [390, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    for (const theme of ["Light", "Dark"]) {
      await page.goto("/playground/?example=attempt-row&variant=long-path");
      await page.getByRole("radio", { name: theme }).click();
      await page.getByRole("button", { name: /Expand/ }).click();
      expect(
        await page.evaluate(
          () => document.documentElement.scrollWidth <= innerWidth,
        ),
      ).toBe(true);
    }
  }
});
