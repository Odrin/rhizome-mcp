import { BoardFixture, expect, test } from "./fixtures.js";
import { execFileSync } from "node:child_process";
import path from "node:path";
import { pathToFileURL } from "node:url";

test("theme follows system, persists overrides, and survives refresh and routes", async ({ binary, page }) => {
  const board = await BoardFixture.create(binary, "seeded");
  try {
    await page.emulateMedia({ colorScheme: "dark" });
    const response = await page.goto(board.url);
    const html = await response!.text();
    expect(html.indexOf("localStorage.getItem")).toBeLessThan(
      html.indexOf("<style>"),
    );
    await expect(page.getByLabel("System")).toBeChecked();
    await expect(page.locator("body")).toHaveCSS(
      "background-color",
      "rgb(16, 18, 20)",
    );
    await page.emulateMedia({ colorScheme: "light" });
    await expect(page.locator("body")).toHaveCSS(
      "background-color",
      "rgb(247, 248, 250)",
    );
    await page.getByLabel("Dark").check();
    await page.getByLabel("Dark").focus();
    await board.call("update_issue", { issue_id: "ISSUE-2", expected_version: 1, changes: { title: "Theme refresh check" } });
    await expect(page.locator(".attempt-row").getByText("Theme refresh check")).toBeVisible();
    await expect(page.getByLabel("Dark")).toBeChecked();
    await expect(page.getByLabel("Dark")).toBeFocused();
    await page.reload();
    await expect(page.getByLabel("Dark")).toBeChecked();
    await expect(page.locator("body")).toHaveCSS(
      "background-color",
      "rgb(16, 18, 20)",
    );
    await page.goto(`${board.url}/issues/ISSUE-2`);
    await expect(page.getByLabel("Dark")).toBeChecked();
    await page.getByLabel("System").check();
    expect(
      await page.evaluate(() => localStorage.getItem("rhizome.board.theme")),
    ).toBeNull();
    await expect(page.locator("body")).toHaveCSS(
      "background-color",
      "rgb(247, 248, 250)",
    );
    await page.getByLabel("Light").focus();
    await page.keyboard.press("ArrowRight");
    await expect(page.getByLabel("Dark")).toBeChecked();
  } finally {
    await board.close();
  }
});

test("denied storage still permits current-tab choice", async ({ binary, page }) => {
  const board = await BoardFixture.create(binary, "empty");
  try {
    await page.addInitScript(() => {
      Object.defineProperty(window, "localStorage", {
        get() {
          throw new Error("denied");
        },
      });
    });
    await page.goto(board.url);
    await page.getByLabel("Dark").check();
    await expect(page.locator("body")).toHaveCSS(
      "background-color",
      "rgb(16, 18, 20)",
    );
    await expect(page.locator("svg .graph-empty")).toHaveCSS(
      "fill",
      "rgb(166, 176, 187)",
    );
  } finally {
    await board.close();
  }
});

test("offline and script-disabled views remain operable", async ({ binary, browser }) => {
  const board = await BoardFixture.create(binary, "seeded");
  const context = await browser.newContext({
    javaScriptEnabled: false,
    colorScheme: "light",
  });
  try {
    const file = path.join(board.dir, "board.html");
    execFileSync(binary, [
      "--data-root",
      path.join(board.dir, "data"),
      "board",
      "--output",
      file,
    ], { cwd: path.join(board.dir, "project") });
    const page = await context.newPage();
    await context.setOffline(true);
    await page.goto(pathToFileURL(file).href);
    expect(await page.locator("script").count()).toBe(0);
    await page.getByLabel("Dark").check();
    await expect(page.locator("body")).toHaveCSS(
      "background-color",
      "rgb(16, 18, 20)",
    );
    await context.setOffline(false);
    await page.goto(board.url);
    await page.getByLabel("Dark").check();
    await expect(page.locator("body")).toHaveCSS(
      "background-color",
      "rgb(16, 18, 20)",
    );
  } finally {
    await context.close();
    await board.close();
  }
});

test("prepaint override is applied before body and synchronized without a theme change", async ({ binary, page }) => {
  const board = await BoardFixture.create(binary, "empty");
  try {
    await page.goto(board.url);
    await page.evaluate(() =>
      localStorage.setItem("rhizome.board.theme", "dark")
    );
    await page.emulateMedia({ colorScheme: "light" });
    await page.route("**/", async (route) => {
      const response = await route.fetch();
      const html = (await response.text()).replace(
        "<body>",
        `<body><script>window.__themeBeforeControls = {theme: document.documentElement.dataset.theme, bg: getComputedStyle(document.body).backgroundColor};</script>`,
      );
      await route.fulfill({ response, body: html });
    });
    await page.reload();
    expect(await page.evaluate(() => (window as any).__themeBeforeControls))
      .toEqual({ theme: "dark", bg: "rgb(16, 18, 20)" });
    await expect(page.getByLabel("Dark")).toBeChecked();
    expect(await page.locator("html").getAttribute("data-theme")).toBe("dark");
    await expect(page.locator("body")).toHaveCSS(
      "background-color",
      "rgb(16, 18, 20)",
    );
  } finally {
    await board.close();
  }
});

test(
  "themes retain contrast and responsive focus with long content",
  async ({ binary, browser }, testInfo) => {
    const board = await BoardFixture.create(binary, "seeded");
    try {
      const title = "Long title " + "unbroken-label-".repeat(18);
      await board.call("update_issue", {
        issue_id: "ISSUE-2",
        expected_version: 1,
        changes: { title },
      });
      for (const width of [1440, 390]) {
        const context = await browser.newContext({
          viewport: { width, height: 900 },
          colorScheme: "light",
        });
        try {
          const page = await context.newPage();
          await page.goto(board.url);
          for (const theme of ["Light", "Dark"] as const) {
            await page.getByLabel(theme).check();
            await page.keyboard.press("Tab");
            await page.getByLabel(theme).focus();
            await expect(page.getByLabel(theme)).toBeFocused();
            await expect(page.locator(".attempt-row").first()).toContainText("Long title");
            expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
            await page.screenshot({ path: testInfo.outputPath(`${theme.toLowerCase()}-${width}.png`), fullPage: true });
          }
          await page.goto(`${board.url}/issues/ISSUE-2`);
          await expect(page.getByRole("heading", { name: /Long title/ }))
            .toBeVisible();
          expect(
            await page.evaluate(() =>
              document.documentElement.scrollWidth <= innerWidth
            ),
          ).toBe(true);
        } finally {
          await context.close();
        }
      }
    } finally {
      await board.close();
    }
  },
);
