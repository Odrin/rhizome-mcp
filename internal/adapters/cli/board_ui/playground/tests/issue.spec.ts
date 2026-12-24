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

test("gate-progress distinguishes none, complete, partial alignment, and missing action", async ({
  page,
}) => {
  await page.goto("/playground/?example=gate-progress&variant=none");
  await expect(
    page.getByText("No workflow gate requirements apply."),
  ).toBeVisible();

  await page.goto("/playground/?example=gate-progress&variant=complete");
  await expect(
    page.getByText("All 2/2 requirements satisfied."),
  ).toBeVisible();

  await page.goto("/playground/?example=gate-progress&variant=partial");
  await expect(
    page.getByText("1/3 requirements satisfied."),
  ).toBeVisible();
  const rows = page.locator(".gate-unmet li");
  await expect(rows).toHaveCount(2);
  await expect(rows.nth(0)).toContainText("unit_tests");
  await expect(rows.nth(0)).toContainText(
    "Submit passing unit_tests gate evidence.",
  );
  await expect(rows.nth(1)).toContainText("security_review");
  await expect(rows.nth(1)).toContainText(
    "Complete the security review request.",
  );

  await page.goto("/playground/?example=gate-progress&variant=missing-action");
  await expect(
    page.getByText("No next action specified."),
  ).toBeVisible();
});

test("activity-list and reservation-list handle released times, distinct has-more hints, and overflow", async ({
  page,
}) => {
  await page.goto("/playground/?example=activity-list&variant=empty");
  await expect(page.getByText("No activity recorded yet.")).toBeVisible();

  await page.goto("/playground/?example=activity-list&variant=mixed");
  await expect(page.locator(".activity-row")).toHaveCount(4);
  await expect(page.locator(".activity-more")).toHaveCount(0);

  await page.goto("/playground/?example=activity-list&variant=more");
  await expect(
    page.getByText("More activity exists beyond this view."),
  ).toBeVisible();

  await page.goto("/playground/?example=reservation-list&variant=released");
  await expect(page.getByText("Released: 2026-12-24 08:30:00 UTC")).toBeVisible();

  await page.goto("/playground/?example=reservation-list&variant=more");
  await expect(
    page.getByText("More reservations exist beyond this view."),
  ).toBeVisible();

  for (const width of [390, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    for (const theme of ["Light", "Dark"]) {
      await page.goto("/playground/?example=reservation-list&variant=long");
      await page.getByRole("radio", { name: theme }).click();
      expect(
        await page.evaluate(
          () => document.documentElement.scrollWidth <= innerWidth,
        ),
      ).toBe(true);
    }
  }
});
