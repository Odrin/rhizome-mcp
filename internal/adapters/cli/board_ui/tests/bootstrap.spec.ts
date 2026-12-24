import { test as base, expect, BoardFixture, root } from './fixtures.js';
import { readFile, mkdtemp, rm } from 'node:fs/promises';
import { spawnSync } from 'node:child_process';
import { tmpdir } from 'node:os';
import path from 'node:path';

type Fixture = { html: Record<string, string> };
const test = base.extend<{}, Fixture>({
  html: [async ({ }, use) => {
    const dir = await mkdtemp(path.join(tmpdir(), 'board-bootstrap-'));
    try {
      const result = spawnSync('go', ['test', '-tags=boardpreview', './internal/adapters/cli', '-run', '^TestBoardBootstrapExport$', '-count=1'], { cwd: root, env: { ...process.env, BOARD_BOOTSTRAP_EXPORT: dir }, encoding: 'utf8', timeout: 120000 });
      if (result.status !== 0) throw new Error(result.stdout + result.stderr);
      const html: Record<string, string> = {}; for (const page of ['board', 'issue', 'search']) html[page] = await readFile(path.join(dir, `${page}.html`), 'utf8');
      await use(html);
    } finally { await rm(dir, { recursive: true, force: true }); }
  }, { scope: 'worker' }],
});
function corrupt(html: string): string { return html.replace(/(<template id="board-bootstrap">)[\s\S]*?(<\/template>)/, '$1{$2'); }
for (const kind of ['board', 'issue', 'search']) {
  test(`${kind} Go shell mounts and transfers the sole landmark`, async ({ page, html }) => {
    await page.setContent(html[kind]!);
    await expect(page.locator('#board-app')).not.toHaveAttribute('hidden', '');
    await expect(page.locator('main[data-board-main]')).toHaveCount(1);
    await expect(page.locator('main[data-board-main]')).toHaveAttribute('id', 'board-app');
    expect(await page.locator('main:not([hidden])').count()).toBe(1);
    await expect(page.locator('footer:visible')).toHaveCount(1);
    expect(await page.evaluate(() => { const ids = Array.from(document.querySelectorAll('[id]'), el => el.id); return ids.length === new Set(ids).size; })).toBe(true);
    if (kind !== 'board') expect(await page.locator('script').count()).toBeGreaterThan(0);
  });
  test(`${kind} malformed seed preserves Go fallback`, async ({ page, html }) => {
    await page.setContent(corrupt(html[kind]!)); await expect(page.locator('main[data-board-main]')).toBeVisible(); await expect(page.locator('#board-app')).toBeHidden(); await expect(page.locator('body > footer')).toBeVisible();
  });
}
test('rejects malformed required fields in actual Go payloads', async ({ page, html }) => {
  await page.setContent(html.board!);
  const result = await page.evaluate((pages) => {
    const api = (window as any).RhizomeBoard;
    const seed = (text: string) => {
      const document = new DOMParser().parseFromString(text, 'text/html');
      return JSON.parse((document.querySelector('#board-bootstrap') as HTMLTemplateElement).content.textContent!);
    };
    const originals = [seed(pages.board!), seed(pages.issue!), seed(pages.search!)];
    const copies = originals.map(value => structuredClone(value));
    originals.forEach(value => api.decodeBootstrap(value));
    const unchanged = JSON.stringify(originals) === JSON.stringify(copies);
    const changes: [number, (value: any) => void][] = [
      [0, value => { value.data.truncation = {}; }],
      [0, value => { delete value.data.planning_graph.summary.node_count; }],
      [0, value => { delete value.data.active_reservations[0].attempt_id; }],
      [0, value => { value.data.active_attempts[0].issue_title = 42; }],
      [0, value => { value.data.blocked_issues[0].is_claimable = 'yes'; }],
      [1, value => { value.data.Graph.nodes[0].ID = ''; }],
      [1, value => { value.data.Reservations[0].DisplayValue = false; }],
      [1, value => { value.data.Gates.requirement_count = null; }],
      [1, value => { value.data.Activity.HasMore = 'yes'; }],
      [2, value => { value.data.results[0].score = 'high'; }],
      [2, value => { value.data.has_more = 1; }],
      [2, value => { value.data.results[0].entity_id = ''; }],
    ];
    return unchanged && changes.every(([index, change]) => {
      const value = structuredClone(originals[index]);
      change(value);
      try { api.decodeBootstrap(value); return false; } catch { return true; }
    });
  }, html);
  expect(result).toBe(true);
});
test('production Vue mount failure preserves Go fallback', async ({ page, html }) => {
  await page.setContent(corrupt(html.board!));
  const result = await page.evaluate((original) => {
    const parsed = new DOMParser().parseFromString(original, 'text/html');
    (document.querySelector('#board-bootstrap') as HTMLTemplateElement).content.textContent =
      (parsed.querySelector('#board-bootstrap') as HTMLTemplateElement).content.textContent;
    const target = document.querySelector('#board-app')!;
    const insert = target.insertBefore;
    target.insertBefore = () => { throw new Error('injected DOM insertion failure'); };
    try { return (window as any).RhizomeBoard.bootstrap(document); }
    finally { target.insertBefore = insert; }
  }, html.board!);
  expect(result).toBe(false);
  await expect(page.locator('main[data-board-main]')).toBeVisible();
  await expect(page.locator('#board-app')).toBeHidden();
});
test('hostile search snippet round trips as inert text', async ({ page, html }) => {
  await page.setContent(html.search!); expect(await page.evaluate(() => (window as any).RhizomeBoard.decodeBootstrap(JSON.parse((document.querySelector('#board-bootstrap') as HTMLTemplateElement).content.textContent!)).data.results[0].snippet)).toBe('inert </template><script>sentinel</script> & text');
  expect(await page.locator('script').evaluateAll(nodes => nodes.some(node => node.textContent === 'sentinel'))).toBe(false);
});
test('disabled JavaScript keeps Go fallback readable', async ({ browser, html }) => {
  const context = await browser.newContext({ javaScriptEnabled: false }); const page = await context.newPage(); for (const value of Object.values(html)) { await page.setContent(value); await expect(page.locator('main[data-board-main]')).toBeVisible(); await expect(page.locator('#board-app')).toBeHidden(); } await context.close();
});
test('shipped binary keeps all routes legacy', async ({ binary, page }) => {
  const isPreview = process.env.BOARD_TEST_RENDERER === 'preview';
  const fixture = await BoardFixture.create(binary, 'seeded');
  try {
    for (const route of ['/', '/issues/ISSUE-2', '/search?q=payment']) {
      await page.goto(fixture.url + route);
      if (isPreview) {
        await expect(page.locator('#board-bootstrap')).toHaveCount(1);
        await expect(page.locator('main[data-board-main]')).toHaveAttribute('id', 'board-app');
        await expect(page.locator('main[data-board-main]')).toBeVisible();
        await expect(page.locator('main:not([hidden])')).toHaveCount(1);
        await expect(page.locator('footer:visible')).toHaveCount(1);
      } else {
        await expect(page.locator('#board-bootstrap')).toHaveCount(0);
        await expect(page.locator('main[data-board-main]')).toBeVisible();
      }
    }
  } finally {
    await fixture.close();
  }
});
