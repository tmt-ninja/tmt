// qa-claude-2: #8815 on published files: one tab bar in every frame, and no tab moves in a quick switch. Local only.
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { expect, test, type Page } from '@playwright/test';
import { pairBrowser, startDoor } from '../acceptance/harness/browser.js';
import { createPage, expectLive, freePort } from '../acceptance/harness/ask.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';
const OUT = process.env.COLAB_TABS;
test.skip(!OUT, 'Set COLAB_TABS to a folder');
test.afterEach(disposeActiveWorlds);
const TITLES = ['A', 'Release notes for the big spring version of the whole product and its parts', '專案討論與決定事項的長標題，給所有人看', 'Notes', 'Notes', 'B2', 'Weekly plan', '短'];

/** Every frame: the bars and page headers that a person sees, and the box of each tab in each bar. */
const watch = (page: Page) => page.evaluate(() => {
  const own = window as any; own.frames = []; if (own.watching) return; own.watching = true;
  const seen = (n: Element) => n.checkVisibility({ visibilityProperty: true, opacityProperty: true });
  const look = () => {
    const bars = [...document.querySelectorAll('[role="tablist"][aria-label="Open pages"]')].filter(seen); const boxes: Record<string, string> = {};
    for (const [b, bar] of bars.entries()) for (const tab of bar.querySelectorAll('[data-document-tab]')) if (seen(tab)) { const r = tab.getBoundingClientRect(); boxes[`${b}:${(tab as HTMLElement).dataset.documentTab!.slice(0, 8)}`] = `${r.left.toFixed(1)}+${r.width.toFixed(1)}`; }
    own.frames.push({ bars: bars.length, heads: [...document.querySelectorAll('h1')].filter(seen).length, boxes, chosen: document.querySelectorAll('[data-document-tab][aria-selected="true"]').length });
    requestAnimationFrame(look);
  };
  requestAnimationFrame(look);
});
const judge = (all: any[]) => {
  const keys = [...new Set(all.flatMap((f) => Object.keys(f.boxes)))]; let most = 0; const moved: string[] = [];
  for (const k of keys) { const boxes = all.map((f) => f.boxes[k]); if (boxes.some((b) => !b)) { moved.push(`${k} away in ${boxes.filter((b) => !b).length} frames`); continue; } const nums = boxes.map((b) => b.split('+').map(Number)); for (const i of [0, 1]) { const v = nums.map((n) => n[i]); const by = Math.max(...v) - Math.min(...v); most = Math.max(most, by); if (by > 0.5) moved.push(`${k} ${i ? 'width' : 'place'} by ${by.toFixed(1)}`); } }
  return { frames: all.length, two: all.filter((f) => f.bars > 1).length, none: all.filter((f) => f.bars < 1).length, heads: all.filter((f) => f.heads > 1).length, chosen: all.filter((f) => f.chosen !== 1).length, tabs: keys.length, most, moved };
};
const taken = (page: Page): Promise<any[]> => page.evaluate(() => (window as any).frames.splice(0));

test('TABS switch quickly between 8 tabs in a space of 200 pages', async () => {
  test.setTimeout(300_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort()); const { TMT_AGENT: _, ...env } = world.env(); const colab = async (args: string[]) => JSON.parse((await promisify(execFile)(world.binaries.colab, [...args, '--json'], { env, maxBuffer: 1 << 26 })).stdout) as any;
    const t0 = Date.now(); let n = 0; await Promise.all(Array.from({ length: 6 }, async () => { while (n < 192) { const i = n++; await colab(['page', 'create', '--title', `Page number ${i}`, '--no-open']); } })); console.log(`     192 other pages in ${Math.round((Date.now() - t0) / 1000)} s`);
    const made: { pageId: string; path: string }[] = [];
    for (const [i, title] of TITLES.entries()) { if (i % 2) made.push(createPage(world, title, `<h2>Part</h2><p>Body of tab ${i}.</p>${'<p>Some words to read, 也有中文.</p>'.repeat(30)}`) as any); else { const m = await colab(['page', 'create', '--title', title, '--no-open']); await colab(['block', 'insert', m.pageId, '--type', 'paragraph', '--text', `Body of tab ${i}.`]); made.push(m); } }
    const faults: string[] = []; const { context } = await pairBrowser(world, 'person'); let late = 0;
    await context.routeWebSocket(/\/sync/, (tab) => { const server = tab.connectToServer(); tab.onMessage((m) => void setTimeout(() => server.send(m), late)); server.onMessage((m) => void setTimeout(() => tab.send(m), late)); });
    await context.route(/\/api\//, async (route) => { if (late) await new Promise((d) => setTimeout(d, late * 2)); await route.continue().catch(() => undefined); });
    const open = async (width: number) => { const page = await context.newPage(); page.setDefaultTimeout(12_000); await page.setViewportSize({ width, height: 850 }); const url = new URL(made[0]!.path, `${door.address}/`); url.searchParams.set('tabs', `-,${made.slice(1).map((m) => m.pageId).join(',')}`); await page.goto(url.href); await expectLive(page, 20_000); await page.waitForTimeout(1500); await watch(page); await page.waitForTimeout(200); return page; };
    const row = (page: Page) => page.locator('[data-document-tab]:visible').evaluateAll((all) => all.map((t) => (t as HTMLElement).dataset.documentTab!));
    const body = async (page: Page, id: string) => { const i = made.findIndex((m) => m.pageId === id); const words = `Body of tab ${i}.`; return expect.poll(async () => { for (const f of page.frames()) if (await f.getByText(words, { exact: true }).filter({ visible: true }).count().catch(() => 0)) return true; return false; }, { timeout: 15_000 }).toBe(true).then(() => true, () => false); };
    const walk = async (page: Page, what: string, wait: number, times: number, shot = '') => {
      const ids = await row(page); await taken(page); let last = ids[0]!; for (let k = 0; k < times; k++) { last = ids[(k * 3 + 1) % ids.length]!; await page.locator(`[data-document-tab="${last}"]`).click(); if (shot && k === 2) await page.screenshot({ path: `${OUT}/${shot}.png` }); await page.waitForTimeout(wait); }
      const there = await body(page, last); await page.waitForTimeout(500); const j = judge(await taken(page)); const bad = j.two || j.none || j.heads || j.moved.length || !there || JSON.stringify(await row(page)) !== JSON.stringify(ids);
      console.log(`     ${bad ? 'FAULT' : 'right'} ${what}: ${times} switches, ${j.frames} frames, ${j.tabs} tabs on the row, two bars ${j.two}, no bar ${j.none}, two headers ${j.heads}, largest movement ${j.most} px, the last page is there ${there}${j.moved.length ? `; ${j.moved.join(', ').slice(0, 400)}` : ''}`); if (bad) faults.push(what);
    };
    const at: Page[] = [];
    for (const width of [1440, 980]) { late = 0; const page = await open(width); await walk(page, `${width}, first round`, 250, 16); await walk(page, `${width}, 60 ms between clicks`, 60, 24); late = 250; await walk(page, `${width}, slow network, 300 ms between clicks`, 300, 16, `slow-${width}`); await walk(page, `${width}, slow network, each page waited for`, 1500, 8); late = 0; at.push(page); }
    // Two windows of one browser, each switching at its own time; then one of them closes a tab.
    await Promise.all(at.map((page, i) => walk(page, `two windows, ${i ? 980 : 1440}`, i ? 170 : 230, 16)));
    await taken(at[1]!); const ids = await row(at[0]!); const chosen = at[0]!.locator(`[data-document-tab="${ids[1]}"]`); await chosen.click(); await at[0]!.waitForTimeout(800); await taken(at[0]!); await chosen.hover(); const name = await at[0]!.locator('[role="tablist"][aria-label="Open pages"]').getByRole('button', { name: /close/i }).evaluateAll((all) => all.map((b) => b.getAttribute('aria-label')));
    await chosen.locator('xpath=..').getByRole('button', { name: /close/i }).first().click({ timeout: 4000 }).catch((e) => { console.log(`     the close button was not pressed: ${name.join(' | ')} ${String(e).slice(0, 120)}`); }); await at[0]!.waitForTimeout(1500);
    const a = await taken(at[0]!), b = judge(await taken(at[1]!)); console.log(`     a tab closed in the first window: row ${ids.length} to ${(await row(at[0]!)).length}, two bars ${a.filter((f) => f.bars > 1).length}, no bar ${a.filter((f) => f.bars < 1).length}; different rows on the way ${a.map((f) => JSON.stringify(f.boxes)).filter((x, i, l) => x !== l[i - 1]).length}`); console.log(`     ${b.two || b.moved.length ? 'FAULT' : 'right'} the second window meanwhile: ${b.frames} frames, two bars ${b.two}, largest movement ${b.most} px ${b.moved.join(', ')}`); if (b.two || b.moved.length) faults.push('second window'); if (a.some((f) => f.bars !== 1)) faults.push('closing');
    await at[0]!.screenshot({ path: `${OUT}/closed-1440.png` }); console.log(`${faults.length ? '     FAULT' : 'ok  '} TABS #8815, faults: ${faults.join('; ') || 'none'}`); expect(faults).toEqual([]);
  });
});
