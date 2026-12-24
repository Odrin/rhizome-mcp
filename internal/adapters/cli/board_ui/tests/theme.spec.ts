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
    if (process.env.BOARD_TEST_RENDERER === "preview") {
      await board.call("update_issue", { issue_id: "ISSUE-2", expected_version: 1, changes: { title: "Theme refresh check" } });
      await expect(page.locator(".attempt-row").getByText("Theme refresh check")).toBeVisible();
    } else {
      await page.evaluate(async () => {
        const c = (window as any).__rhizomeBoardLiveClient;
        await c.refreshContent(await (await fetch(location.href)).text());
      });
    }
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
    if (process.env.BOARD_TEST_RENDERER !== "preview") {
      await expect(page.locator("svg .graph-background").first()).toHaveCSS("fill", "rgb(16, 18, 20)");
    }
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
    expect(await page.locator("html").getAttribute("data-theme")).toBe(process.env.BOARD_TEST_RENDERER === "preview" ? "dark" : null);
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
            if (process.env.BOARD_TEST_RENDERER === "preview") {
              await expect(page.locator(".attempt-row").first()).toContainText("Long title");
              expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
              await page.screenshot({ path: testInfo.outputPath(`${theme.toLowerCase()}-${width}.png`), fullPage: true });
              continue;
            }
            const metrics = await page.evaluate(() => {
              const rgb = (s: string) =>
                (s.match(/[\d.]+/g) || []).slice(0, 3).map(Number);
              const lum = (v: number[]) =>
                v.map((c) => {
                  c /= 255;
                  return c <= .04045 ? c / 12.92 : ((c + .055) / 1.055) ** 2.4;
                }).reduce(
                  (sum, c, i) => sum + c * [0.2126, 0.7152, 0.0722][i],
                  0,
                );
              const contrast = (a: string, b: string) => {
                const x = lum(rgb(a)), y = lum(rgb(b));
                return (Math.max(x, y) + .05) / (Math.min(x, y) + .05);
              };
              const body = getComputedStyle(document.body);
              const generated = getComputedStyle(
                document.querySelector(".generated")!,
              );
              const anchor = getComputedStyle(
                document.querySelector("main a")!,
              );
              const svgText = getComputedStyle(
                document.querySelector(".graph-label")!,
              );
              const svgBG = getComputedStyle(
                document.querySelector(".graph-background")!,
              );
              const focused = getComputedStyle(
                document.querySelector("label:has(:focus-visible)")!,
              );
              return {
                body: contrast(body.color, body.backgroundColor),
                muted: contrast(generated.color, body.backgroundColor),
                link: contrast(anchor.color, body.backgroundColor),
                svg: contrast(svgText.fill, svgBG.fill),
                focus: focused.outlineStyle,
                overflow: document.documentElement.scrollWidth > innerWidth,
              };
            });
            expect(metrics.body).toBeGreaterThanOrEqual(4.5);
            expect(metrics.muted).toBeGreaterThanOrEqual(4.5);
            expect(metrics.link).toBeGreaterThanOrEqual(4.5);
            expect(metrics.svg).toBeGreaterThanOrEqual(4.5);
            expect(metrics.focus).toBe("solid");
            expect(metrics.overflow).toBe(false);
            const attempts = page.locator("section").filter({
              has: page.getByRole("heading", {
                name: "Active (leased) attempts",
              }),
            });
            const header = attempts.getByRole("columnheader", {
              name: "Started",
            });
            const issue = attempts.getByRole("link", {
              name: "ISSUE-2",
              exact: true,
            });
            expect((await header.boundingBox())!.height).toBeLessThan(40);
            expect((await issue.boundingBox())!.height).toBeLessThan(30);
            const scroll = attempts.locator(".table-scroll");
            const row = attempts.locator("tbody tr").filter({
              hasText: "ISSUE-2",
            });
            const titleCell = row.locator("td").nth(2);
            const dimensions = await scroll.evaluate((el) => ({
              viewport: el.clientWidth,
              table: el.scrollWidth,
            }));
            const rowBox = (await row.boundingBox())!;
            const titleBox = (await titleCell.boundingBox())!;
            if (width === 390) {
              expect(dimensions.table).toBeGreaterThan(dimensions.viewport);
              expect(titleBox.width).toBeGreaterThan(100);
              expect(rowBox.height).toBeLessThan(400);
              console.log(
                `${theme} ${width}: viewport=${dimensions.viewport}, table=${dimensions.table}, title=${titleBox.width}x${titleBox.height}, row=${rowBox.height}`,
              );
            }
            await page.screenshot({
              path: testInfo.outputPath(`${theme.toLowerCase()}-${width}.png`),
              fullPage: true,
            });
            if (width === 390) {
              await titleCell.scrollIntoViewIfNeeded();
              await page.screenshot({
                path: testInfo.outputPath(
                  `${theme.toLowerCase()}-${width}-panned.png`,
                ),
                fullPage: true,
              });
              await scroll.evaluate((el) => {
                el.scrollLeft = 0;
              });
            }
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
