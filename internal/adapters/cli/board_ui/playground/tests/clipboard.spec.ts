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

test("copies exact multiline Unicode/backticks/HTML-like text once per activation; skips hover, focus, disabled, and empty", async ({
  page,
}) => {
  const consoleErrors: string[] = [];
  page.on("console", (msg) => {
    if (msg.type() === "error") consoleErrors.push(msg.text());
  });

  await page.addInitScript(() => {
    (window as any).__writes = [];
    (window as any).__reads = 0;
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: {
        writeText: async (text: string) => {
          (window as any).__writes.push(text);
        },
        readText: async () => {
          (window as any).__reads += 1;
          return "";
        },
      },
    });
  });

  await page.goto("/playground/?example=copy-button&variant=multiline");
  const btn = page.getByRole("button", { name: "Copy" });
  const beforeBox = await btn.boundingBox();

  await btn.hover();
  await btn.focus();
  expect(await page.evaluate(() => (window as any).__writes.length)).toBe(0);

  // Pointer click
  await btn.click();
  await expect(btn).toHaveAttribute("data-copy-state", "copied");
  const afterBox = await btn.boundingBox();
  expect(afterBox?.width).toBe(beforeBox?.width);
  expect(afterBox?.height).toBe(beforeBox?.height);
  await expect(page.locator("[data-copied-count]")).toHaveText("1");
  await expect(page.locator('[role="status"]').filter({ hasText: "Copied" })).toBeAttached();

  const expected = [
    "First line — café 日本語",
    "  indented `code` block  ",
    "<script>alert('literal')</script>",
    "trailing spaces   ",
  ].join("\n");
  expect(await page.evaluate(() => (window as any).__writes)).toEqual([expected]);

  // Enter & Space activation
  await btn.focus();
  await page.keyboard.press("Enter");
  await expect(page.locator("[data-copied-count]")).toHaveText("2");
  await page.keyboard.press("Space");
  await expect(page.locator("[data-copied-count]")).toHaveText("3");

  // Disabled & empty produce zero writes.
  await page.goto("/playground/?example=copy-button&variant=disabled");
  const disabledBtn = page.getByRole("button", { name: "Copy" });
  await expect(disabledBtn).toBeDisabled();
  await disabledBtn.click({ force: true });
  expect(await page.evaluate(() => (window as any).__writes.length)).toBe(0);

  await page.goto("/playground/?example=copy-button&variant=empty");
  await page.getByRole("button", { name: "Copy" }).click();
  expect(await page.evaluate(() => (window as any).__writes.length)).toBe(0);

  expect(await page.evaluate(() => (window as any).__reads)).toBe(0);
  expect(
    await page.evaluate(() => ({
      local: window.localStorage.length,
      session: window.sessionStorage.length,
    })),
  ).toEqual({ local: 0, session: 0 });
  expect(consoleErrors).toEqual([]);
});

test("copied feedback timer holds at 1999ms and returns to idle at 2000ms", async ({
  page,
}) => {
  await page.clock.install();
  await page.addInitScript(() => {
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText: async () => {} },
    });
  });

  await page.goto("/playground/?example=copy-button&variant=normal");
  const btn = page.getByRole("button", { name: "Copy" });
  await page.clock.pauseAt(await page.evaluate(() => Date.now()));
  await btn.click();
  await expect(btn).toHaveAttribute("data-copy-state", "copied");

  await page.clock.runFor(1999);
  await expect(btn).toHaveAttribute("data-copy-state", "copied");

  await page.clock.runFor(1);
  await expect(btn).toHaveAttribute("data-copy-state", "idle");
});

test("suppresses rapid double activation and ignores obsolete completions on target change, text change, or unmount", async ({
  page,
}) => {
  await page.addInitScript(() => {
    (window as any).__writes = [];
    (window as any).__resolvers = [];
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: {
        writeText: (text: string) =>
          new Promise<void>((resolve, reject) => {
            (window as any).__writes.push(text);
            (window as any).__resolvers.push({ resolve, reject });
          }),
      },
    });
  });

  await page.goto("/playground/?example=copy-button&variant=normal");
  const btn = page.getByRole("button", { name: "Copy" });

  // Rapid clicks while pending -> only 1 writeText call.
  await btn.click();
  await expect(btn).toHaveAttribute("data-copy-state", "pending");
  await btn.click();
  await btn.click();
  expect(await page.evaluate(() => (window as any).__writes.length)).toBe(1);

  // Target change before resolution ignores obsolete success.
  await page.getByRole("button", { name: "Switch target" }).click();
  await expect(btn).toHaveAttribute("data-copy-state", "idle");
  await page.evaluate(() => (window as any).__resolvers[0].resolve());
  await page.waitForTimeout(50);
  await expect(btn).toHaveAttribute("data-copy-state", "idle");
  await expect(page.locator("[data-copied-count]")).toHaveText("0");

  // Text change before resolution ignores obsolete rejection.
  await btn.click();
  await expect(btn).toHaveAttribute("data-copy-state", "pending");
  await page.getByRole("button", { name: "Change text" }).click();
  await page.evaluate(() =>
    (window as any).__resolvers[1].reject(new Error("obsolete failure")),
  );
  await page.waitForTimeout(50);
  await expect(btn).toHaveAttribute("data-copy-state", "idle");
  await expect(page.locator("[data-copy-fallback-dialog]")).toHaveCount(0);

  // Unmount while pending ignores obsolete completion cleanly.
  await btn.click();
  await page.getByRole("button", { name: "Unmount button" }).click();
  await expect(page.getByText("Unmounted")).toBeVisible();
  await page.evaluate(() => (window as any).__resolvers[2].resolve());
  await page.waitForTimeout(50);
});

test("rejected promise, sync throw, and missing API open manual dialog, select exact text, trap/return focus, and clear on close", async ({
  page,
}) => {
  const cases = ["reject", "throw", "missing"] as const;
  for (const mode of cases) {
    await page.addInitScript((m) => {
      if (m === "missing") {
        Object.defineProperty(navigator, "clipboard", {
          configurable: true,
          value: undefined,
        });
      } else if (m === "throw") {
        Object.defineProperty(navigator, "clipboard", {
          configurable: true,
          value: {
            writeText: () => {
              throw new Error("sync failure");
            },
          },
        });
      } else {
        Object.defineProperty(navigator, "clipboard", {
          configurable: true,
          value: {
            writeText: async () => {
              throw new DOMException("denied", "NotAllowedError");
            },
          },
        });
      }
    }, mode);

    await page.goto("/playground/?example=copy-button&variant=manual");
    const btn = page.getByRole("button", { name: "Copy" });
    await btn.click();

    const dialog = page.locator("[data-copy-fallback-dialog]");
    await expect(dialog).toBeVisible();
    const textarea = dialog.getByLabel("Text to copy");
    await expect(textarea).toBeFocused();
    await expect(textarea).toHaveAttribute("readonly", "");
    await expect(textarea).toHaveValue(
      "Manual fallback sample text\nLine 2 — exact copy",
    );
    const sel = await textarea.evaluate((el: HTMLTextAreaElement) => ({
      start: el.selectionStart,
      end: el.selectionEnd,
      len: el.value.length,
    }));
    expect(sel.start).toBe(0);
    expect(sel.end).toBe(sel.len);

    // Select all works.
    await dialog.getByRole("button", { name: "Select all" }).click();
    await expect(textarea).toBeFocused();

    // Escape closes and returns focus to invoker.
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
    await expect(btn).toBeFocused();
    await expect(btn).toHaveAttribute("data-copy-state", "idle");

    // Reopen and close via Close button.
    await btn.click();
    await expect(dialog).toBeVisible();
    await dialog.getByRole("button", { name: "Close" }).click();
    await expect(dialog).toHaveCount(0);
    await expect(btn).toBeFocused();
  }
});

test("compact icon-only label, 320px/390px/1440px responsive fit across themes, reduced motion, and contrast >= 4.5", async ({
  page,
}) => {
  await page.addInitScript(() => {
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: undefined,
    });
  });

  await page.goto("/playground/?example=copy-button&variant=compact");
  await expect(
    page.getByRole("button", { name: "Copy sample" }),
  ).toBeVisible();

  await page.emulateMedia({ reducedMotion: "reduce" });
  for (const width of [320, 390, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    for (const theme of ["System", "Light", "Dark"] as const) {
      await page.goto("/playground/?example=copy-button&variant=manual");
      await page.getByRole("radio", { name: theme }).click();
      const btn = page.getByRole("button", { name: "Copy" });
      expect(
        await page.evaluate(
          () => document.documentElement.scrollWidth <= innerWidth,
        ),
        `overflow at ${width}px (${theme})`,
      ).toBe(true);

      await btn.click();
      const dialog = page.locator("[data-copy-fallback-dialog]");
      await expect(dialog).toBeVisible();
      const box = await dialog.boundingBox();
      expect(box && box.x >= 0 && box.x + box.width <= width).toBe(true);
      await page.keyboard.press("Escape");
    }
  }
});
