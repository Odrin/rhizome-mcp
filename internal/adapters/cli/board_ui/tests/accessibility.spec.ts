import { test, expect, BoardFixture } from "./fixtures.js";
import { execFileSync } from "node:child_process";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { pathToFileURL } from "node:url";

const WIDTHS = [320, 390, 768, 1024, 1440] as const;

function attachGuards(page: import("@playwright/test").Page) {
  const errors: string[] = [];
  const external: string[] = [];
  page.on("pageerror", (error) => {
    errors.push(error.message || String(error));
  });
  page.on("request", (request) => {
    const url = request.url();
    if (url.startsWith("file:") || url.startsWith("data:") || url.startsWith("about:")) {
      return;
    }
    const parsed = new URL(url);
    if (parsed.hostname !== "127.0.0.1") {
      external.push(url);
    }
  });
  return { errors, external };
}

async function computeContrastReport(page: import("@playwright/test").Page, route: string) {
  return page.evaluate((currentRoute) => {
    const parseColor = (raw: string): [number, number, number, number] => {
      const nums = (raw.match(/[\d.]+/g) || []).map(Number);
      if (nums.length < 3) return [0, 0, 0, 0];
      return [nums[0]!, nums[1]!, nums[2]!, nums.length >= 4 ? nums[3]! : 1];
    };
    const composite = (fg: [number, number, number, number], bg: [number, number, number, number]): [number, number, number, number] => {
      const a = fg[3] + bg[3] * (1 - fg[3]);
      if (a === 0) return [255, 255, 255, 1];
      return [
        (fg[0] * fg[3] + bg[0] * bg[3] * (1 - fg[3])) / a,
        (fg[1] * fg[3] + bg[1] * bg[3] * (1 - fg[3])) / a,
        (fg[2] * fg[3] + bg[2] * bg[3] * (1 - fg[3])) / a,
        a,
      ];
    };
    const resolvedBackground = (el: Element | null): [number, number, number, number] => {
      const chain: [number, number, number, number][] = [];
      let current: Element | null = el;
      while (current) {
        const bg = parseColor(getComputedStyle(current).backgroundColor);
        if (bg[3] > 0) chain.push(bg);
        if (bg[3] >= 0.999) break;
        current = current.parentElement;
      }
      let base: [number, number, number, number] = [255, 255, 255, 1];
      for (let i = chain.length - 1; i >= 0; i--) {
        base = composite(chain[i]!, base);
      }
      return base;
    };
    const luminance = (c: [number, number, number, number]) =>
      [c[0], c[1], c[2]]
        .map((v) => {
          const s = v / 255;
          return s <= 0.04045 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
        })
        .reduce((sum, v, i) => sum + v * [0.2126, 0.7152, 0.0722][i]!, 0);
    const ratio = (a: [number, number, number, number], b: [number, number, number, number]) => {
      const l1 = luminance(a);
      const l2 = luminance(b);
      return (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
    };

    const failures: { selector: string; ratio: number; fg: string; bg: string }[] = [];
    const checks: [string, Element | null, "color" | "fill"][] = [
      ["body", document.body, "color"],
      ["h1", document.querySelector("#board-app h1"), "color"],
      ["nav link", document.querySelector("#board-app nav a"), "color"],
      ["main link", document.querySelector("#board-app a"), "color"],
      [".connection", document.querySelector("#board-app .connection"), "color"],
      [".generated/timestamp", document.querySelector("#board-app .graph-timestamps, #board-app .search-note, #board-app .overview-meta, #board-app .muted"), "color"],
      ["graph node text", document.querySelector("#board-app svg text"), "fill"],
    ];

    for (const [label, el, prop] of checks) {
      if (!el) continue;
      const style = getComputedStyle(el);
      if (style.display === "none" || style.visibility === "hidden") continue;
      const fgRaw = prop === "fill" ? style.fill : style.color;
      if (!fgRaw || fgRaw === "none") continue;
      const bg = resolvedBackground(el);
      const fg = composite(parseColor(fgRaw), bg);
      const value = ratio(fg, bg);
      if (value < 4.5) {
        failures.push({
          selector: `${currentRoute}:${label}`,
          ratio: Number(value.toFixed(2)),
          fg: fgRaw,
          bg: `rgb(${Math.round(bg[0])}, ${Math.round(bg[1])}, ${Math.round(bg[2])})`,
        });
      }
    }
    return failures;
  }, route);
}

test("five-width matrix fits without page overflow and captures screenshots", async ({
  binary,
  browser,
}, testInfo) => {
  const board = await BoardFixture.create(binary, "seeded");
  const snapshotDir = await mkdtemp(path.join(tmpdir(), "rhizome-a11y-snap-"));
  const snapshotFile = path.join(snapshotDir, "board.html");
  try {
    await board.call("update_issue", {
      issue_id: "ISSUE-2",
      expected_version: 1,
      changes: { title: "Long title " + "unbroken-label-".repeat(12) },
    });
    execFileSync(
      binary,
      ["--data-root", path.join(board.dir, "data"), "board", "--output", snapshotFile],
      { cwd: path.join(board.dir, "project") },
    );

    const routes = [
      { name: "overview", url: `${board.url}/` },
      { name: "graph", url: `${board.url}/#graph` },
      { name: "search", url: `${board.url}/search?q=payment` },
      { name: "detail", url: `${board.url}/issues/ISSUE-2` },
    ];

    const context = await browser.newContext({ timezoneId: "UTC", colorScheme: "light" });
    try {
      const page = await context.newPage();
      const { errors, external } = attachGuards(page);

      for (const width of WIDTHS) {
        await page.setViewportSize({ width, height: 900 });
        for (const route of routes) {
          await page.goto(route.url);
          await expect(page.locator("#board-app")).toBeVisible();
          const overflow = await page.evaluate(
            () => document.documentElement.scrollWidth - window.innerWidth,
          );
          expect(
            overflow,
            `${route.name} overflows at ${width}px by ${overflow}px`,
          ).toBeLessThanOrEqual(0);

          if (width === 390 || width === 1440) {
            for (const theme of ["Light", "Dark"] as const) {
              await page.getByLabel(theme).check();
              await testInfo.attach(`${route.name}-${theme.toLowerCase()}-${width}`, {
                body: await page.screenshot({ fullPage: true }),
                contentType: "image/png",
              });
            }
            await page.getByLabel("Light").check();
          }
        }
      }

      expect(errors).toEqual([]);
      expect(external).toEqual([]);
    } finally {
      await context.close();
    }

    const offlineContext = await browser.newContext({
      javaScriptEnabled: false,
      colorScheme: "light",
    });
    try {
      const page = await offlineContext.newPage();
      const { errors, external } = attachGuards(page);
      await offlineContext.setOffline(true);
      await page.goto(pathToFileURL(snapshotFile).href);
      for (const width of WIDTHS) {
        await page.setViewportSize({ width, height: 900 });
        const overflow = await page.evaluate(
          () => document.documentElement.scrollWidth - window.innerWidth,
        );
        expect(
          overflow,
          `snapshot overflows at ${width}px by ${overflow}px`,
        ).toBeLessThanOrEqual(0);
        if (width === 390 || width === 1440) {
          for (const theme of ["Light", "Dark"] as const) {
            await page.getByLabel(theme).check();
            await testInfo.attach(`snapshot-${theme.toLowerCase()}-${width}`, {
              body: await page.screenshot({ fullPage: true }),
              contentType: "image/png",
            });
          }
          await page.getByLabel("Light").check();
        }
      }
      expect(errors).toEqual([]);
      expect(external).toEqual([]);
    } finally {
      await offlineContext.close();
    }
  } finally {
    await rm(snapshotDir, { recursive: true, force: true });
    await board.close();
  }
});

test("contrast >= 4.5, system/fixed themes, denied storage, reduced motion, and 200% reflow", async ({
  binary,
  browser,
}) => {
  const board = await BoardFixture.create(binary, "seeded");
  try {
    const context = await browser.newContext({
      timezoneId: "UTC",
      viewport: { width: 1280, height: 900 },
      colorScheme: "light",
    });
    try {
      const page = await context.newPage();
      const { errors, external } = attachGuards(page);
      const routes = [
        `${board.url}/`,
        `${board.url}/#graph`,
        `${board.url}/search?q=payment`,
        `${board.url}/issues/ISSUE-2`,
      ];

      // System theme follows OS preference.
      await page.emulateMedia({ colorScheme: "dark" });
      await page.goto(`${board.url}/`);
      await expect(page.getByLabel("System")).toBeChecked();
      await expect(page.locator(".rhizome-board")).toHaveCSS("background-color", "rgb(16, 18, 20)");
      await page.emulateMedia({ colorScheme: "light" });
      await expect(page.locator(".rhizome-board")).toHaveCSS("background-color", "rgb(247, 248, 250)");

      // Contrast >= 4.5:1 across all routes in Light and Dark.
      const contrastFailures: { selector: string; ratio: number; fg: string; bg: string }[] = [];
      for (const route of routes) {
        await page.goto(route);
        await expect(page.locator("#board-app")).toBeVisible();
        for (const theme of ["Light", "Dark"] as const) {
          await page.getByLabel(theme).check();
          const failures = await computeContrastReport(page, `${new URL(route).pathname}${new URL(route).hash}[${theme}]`);
          contrastFailures.push(...failures);
        }
      }
      expect(contrastFailures).toEqual([]);

      // Reduced motion collapses animation/transition durations.
      await page.emulateMedia({ reducedMotion: "reduce" });
      await page.goto(`${board.url}/`);
      const motion = await page.evaluate(() => {
        const el = document.querySelector("#board-app .connection") || document.querySelector(".rhizome-board")!;
        const cs = getComputedStyle(el);
        return {
          transition: Number.parseFloat(cs.transitionDuration) || 0,
          animation: Number.parseFloat(cs.animationDuration) || 0,
        };
      });
      expect(motion.transition).toBeLessThanOrEqual(0.001);
      expect(motion.animation).toBeLessThanOrEqual(0.001);

      // 200% reflow via half-width viewports and zoom=200%.
      for (const vp of [
        { width: 640, height: 450 },
        { width: 320, height: 450 },
      ]) {
        await page.setViewportSize(vp);
        for (const route of routes) {
          await page.goto(route);
          await expect(page.locator("#board-app")).toBeVisible();
          const overflow = await page.evaluate(
            () => document.documentElement.scrollWidth - window.innerWidth,
          );
          expect(overflow, `${route} overflows at half-width ${vp.width}px`).toBeLessThanOrEqual(0);
        }
      }
      await page.setViewportSize({ width: 1280, height: 900 });
      for (const route of routes) {
        await page.goto(route);
        await page.evaluate(() => {
          document.body.style.zoom = "200%";
        });
        const overflow = await page.evaluate(
          () => document.documentElement.scrollWidth - window.innerWidth,
        );
        expect(overflow, `${route} overflows at zoom 200%`).toBeLessThanOrEqual(0);
        await page.evaluate(() => {
          document.body.style.zoom = "";
        });
      }

      expect(errors).toEqual([]);
      expect(external).toEqual([]);
    } finally {
      await context.close();
    }

    // Denied localStorage still permits Light/Dark switching.
    const deniedContext = await browser.newContext({ timezoneId: "UTC", colorScheme: "light" });
    try {
      const page = await deniedContext.newPage();
      const { errors, external } = attachGuards(page);
      await page.addInitScript(() => {
        Object.defineProperty(window, "localStorage", {
          get() {
            throw new Error("denied");
          },
        });
      });
      await page.goto(`${board.url}/`);
      await page.getByLabel("Dark").check();
      await expect(page.locator(".rhizome-board")).toHaveCSS("background-color", "rgb(16, 18, 20)");
      await page.getByLabel("Light").check();
      await expect(page.locator(".rhizome-board")).toHaveCSS("background-color", "rgb(247, 248, 250)");
      expect(errors).toEqual([]);
      expect(external).toEqual([]);
    } finally {
      await deniedContext.close();
    }
  } finally {
    await board.close();
  }
});

test("keyboard navigation shows visible focus and retains focus across live refreshes", async ({
  binary,
  page,
}) => {
  const board = await BoardFixture.create(binary, "seeded");
  try {
    const { errors, external } = attachGuards(page);
    await page.goto(`${board.url}/`);
    const app = page.locator("#board-app");
    await expect(app.locator(".connection")).toHaveText("Live");

    // Check visible focus ring on nav link, theme control, and attempt toggle.
    const navLink = app.getByRole("link", { name: "Graph", exact: true });
    await navLink.focus();
    await expect(navLink).toBeFocused();
    expect(await navLink.evaluate((el) => getComputedStyle(el).outlineStyle)).toBe("solid");

    const toggle = app.getByRole("button", { name: "Expand ISSUE-2" });
    await toggle.focus();
    await expect(toggle).toBeFocused();
    expect(await toggle.evaluate((el) => getComputedStyle(el).outlineStyle)).toBe("solid");

    // Mutate another active issue and verify focus remains on the attempt toggle.
    await board.call("update_issue", {
      issue_id: "ISSUE-6",
      expected_version: 1,
      changes: { title: "Focus check update" },
    });
    await expect(app.getByText("Focus check update").first()).toBeVisible();
    await expect(toggle).toBeFocused();

    // Navigate to graph, focus a node row, mutate another issue, verify focus retained.
    await navLink.click();
    await expect(app.getByRole("heading", { name: "Planning graph", level: 1 })).toBeVisible();
    const firstNode = app.locator(".graph-node-row").first();
    await firstNode.focus();
    await expect(firstNode).toBeFocused();
    await expect(app.locator(".focused-readout")).toBeVisible();

    await board.call("update_issue", {
      issue_id: "ISSUE-4",
      expected_version: 1,
      changes: { title: "Graph focus update" },
    });
    await expect(app.locator('.graph-node-row[aria-label*="Graph focus update"]')).toBeAttached({ timeout: 10_000 });
    await expect(app.locator(".connection")).toHaveText("Live");
    await expect(firstNode).toBeFocused();

    expect(errors).toEqual([]);
    expect(external).toEqual([]);
  } finally {
    await board.close();
  }
});
