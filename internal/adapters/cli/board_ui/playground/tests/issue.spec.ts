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
  await expect(page.locator(".activity-time").first()).toContainText(
    "2026-12-24 10:15 UTC",
  );
  await expect(page.locator(".activity-row").first().getByRole("link", { name: "ISSUE-42" })).toHaveAttribute(
    "href",
    "/issues/ISSUE-42",
  );
  await expect(page.locator("[data-activity-filter-bar]")).toBeVisible();
  await page.locator('[data-activity-filter="decision"]').click();
  await expect(page.locator(".activity-row")).toHaveCount(1);
  await expect(page.locator(".activity-row").first()).toContainText("Active");
  await page.locator('[data-activity-filter="all"]').click();
  await expect(page.locator(".activity-row")).toHaveCount(4);

  await page.goto("/playground/?example=markdown-prose&variant=rich");
  await expect(page.locator("[data-markdown-prose] h3")).toContainText("Section overview");
  await expect(page.locator("[data-markdown-prose] h4")).toContainText("Nested heading");
  await expect(page.locator("[data-markdown-prose] strong")).toContainText("critical");
  await expect(page.locator("[data-markdown-prose] em")).toContainText("edge cases");
  await expect(page.locator("[data-markdown-prose] ul li")).toHaveCount(2);
  await expect(page.locator("[data-markdown-prose] ol li")).toHaveCount(2);
  await expect(page.locator("[data-markdown-prose] blockquote")).toContainText("ISSUE-12");
  await expect(page.locator("[data-markdown-prose] a", { hasText: "ISSUE-42" })).toHaveAttribute("href", "/issues/ISSUE-42");
  // Inline code literal must NOT autolink.
  await expect(page.locator("[data-markdown-prose] code.md-inline-code")).toContainText("ISSUE-99");
  await expect(page.locator("[data-markdown-prose] a", { hasText: "ISSUE-99" })).toHaveCount(0);
  await expect(page.locator("[data-code-lang]")).toHaveText("go");
  await expect(page.locator("[data-code-block] pre code")).toContainText('return "ISSUE-88"');
  await expect(page.locator("[data-code-block]").getByRole("button", { name: "Copy code block" })).toBeVisible();

  await page.goto("/playground/?example=markdown-prose&variant=hostile");
  await expect(page.locator("[data-markdown-prose] script")).toHaveCount(0);
  await expect(page.locator("[data-markdown-prose] img")).toHaveCount(0);
  await expect(page.locator("[data-markdown-prose] a[href^='javascript:']")).toHaveCount(0);
  expect(await page.evaluate(() => (window as unknown as { __mdXss?: number }).__mdXss ?? null)).toBeNull();
  await expect(page.locator("[data-markdown-prose]")).toContainText("<script>window.__mdXss = 1</script>");
  await expect(page.locator("[data-markdown-prose]")).toContainText("javascript:alert(1)");
  await expect(page.locator("[data-markdown-prose] a", { hasText: "ISSUE-42" })).toHaveAttribute("href", "/issues/ISSUE-42");

  await page.goto("/playground/?example=markdown-prose&variant=code-only");
  await expect(page.locator("[data-code-lang]")).toHaveCount(0);
  await expect(page.locator("[data-code-block] pre code")).toContainText('const sample = "ISSUE-7";');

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
