import { expect, test, type Page } from '@playwright/test';
import { pairBrowser, restartColab, startDoor } from '../acceptance/harness/browser.js';
import { expectLive, freePort, openPage, run } from '../acceptance/harness/ask.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';

test.skip(!process.env.COLAB_773, 'Set COLAB_773=1');
test.afterEach(disposeActiveWorlds);

const start = [
  { type: 'heading', text: 'Heading one', props: { level: 2 } },
  { type: 'paragraph', text: 'First paragraph 第一段' },
  { type: 'paragraph', text: 'Second' },
  { type: 'todo', text: 'A thing to do', props: { checked: true, assignee: 'ann' } },
  { type: 'code', text: 'tmt ls', props: { language: 'sh' } },
  { type: 'paragraph', text: 'Fifth paragraph' },
  { type: 'paragraph', text: 'Last paragraph 最後' },
];
/** A page of a published Colab with the page store on, open in two browsers. */
async function world770(world: any, store = true) {
  const door = await startDoor(world, await freePort());
  if (store) await restartColab(world, door, async () => {
    run(world, world.binaries.colab, ['settings', 'page-store', 'on', '--json']);
  });
  const colab = (args: string[], input?: string) =>
    JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
  if (store) expect(colab(['settings']).pageStore.state).toBe('on');
  const [one, two] = [await pairBrowser(world, 'one'), await pairBrowser(world, 'two')];
  await one.context.grantPermissions(['clipboard-read', 'clipboard-write']);
  const made = colab(['page', 'create', '--title', 'New', '--no-open']);
  const insert = (blocks: object[]) =>
    colab(['block', 'batch', made.pageId, '--file', '-'], JSON.stringify(blocks.map((b) => ({ op: 'insert', ...b }))));
  insert(start);
  const reader = await openPage(door, two, made);
  const page = await openPage(door, one, made);
  for (const tab of [page, reader]) await expectLive(tab);
  await page.bringToFront();
  const list = (): any[] => colab(['block', 'ls', made.pageId]).blocks;
  const all = () => list().map(({ id, type, text, props }) => JSON.stringify({ id, type, text: text?.s ?? text, props }));
  const texts = () => list().map(({ text }) => text?.s ?? text);
  const block = (tab: Page, n: number) => tab.locator('[data-slot="block"]').nth(n);
  const both = async (what: string) => {
    for (const tab of [page, reader])
      await expect.poll(() => tab.locator('[data-block-id]').evaluateAll((every) => every.map((b) => b.getAttribute('data-block-id'))), { timeout: 15_000 }).toEqual(list().map(({ id }) => id));
    console.log(`ok   ${what}`);
  };
  const press = async (...keys: string[]) => {
    for (const key of keys) await page.keyboard.press(key);
  };
  const ime = await page.context().newCDPSession(page);
  const compose = (text: string) =>
    ime.send('Input.imeSetComposition', { text, selectionStart: text.length, selectionEnd: text.length });
  const commit = (text: string) => ime.send('Input.insertText', { text });
  return { door, colab, made, insert, reader, page, list, all, texts, block, both, press, compose, commit };
}
const quick = { timeout: 15_000 };


const undo = 'ControlOrMeta+z';
const redo = 'ControlOrMeta+Shift+z';
type Kind = 'text' | 'html' | 'list';
const rows = (count: number) => Array.from({ length: count }, (_, n) => `Row ${n} 第 ${n} 行`);
async function fresh(w: any, title: string) {
  const made = w.colab(['page', 'create', '--title', title, '--no-open']);
  w.colab(['block', 'batch', made.pageId, '--file', '-'], JSON.stringify(['Above', 'Below'].map((text) => ({ op: 'insert', type: 'paragraph', text }))));
  await w.page.goto(new URL(made.path, `${w.door.address}/`).href);
  await expectLive(w.page);
  const texts = () => w.colab(['block', 'ls', made.pageId]).blocks.map(({ text }: any) => text?.s ?? text);
  const caret = async () => {
    await w.page.locator('[data-slot="block"]').first().click();
    await w.press('End');
  };
  const paste = async (list: string[], kind: Kind = 'text') => {
    await w.page.evaluate(([text, html]: [string, string]) => {
      const data = new DataTransfer();
      data.setData('text/plain', text);
      if (html) data.setData('text/html', html);
      document.activeElement!.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }));
    }, [kind === 'list' ? list.map((one) => `- ${one}`).join('\n') : list.join('\n\n'), kind === 'html' ? list.map((one) => `<p>${one}</p>`).join('') : ''] as [string, string]);
  };
  const notice = async () => (await w.page.locator('[role="alert"], [role="status"]').allInnerTexts()).map((one: string) => one.trim()).filter((one: string) => one.length > 25).join(' / ').slice(0, 420);
  const long = { timeout: 45_000 };
  return { made, texts, caret, paste, notice, long };
}
/** The first row goes on in the block with the caret, each other one is a block of its own, before the block below. */
const same = (list: string[], count: number) => {
  const [first, ...others] = rows(count);
  return JSON.stringify(list) === JSON.stringify([`Above${first}`, ...others, 'Below']);
};

for (const [name, count, kind] of [['2,000 paragraphs as text', 2000, 'text'], ['1,000 paragraphs as HTML', 1000, 'html'], ['a list of 1,000 items', 1000, 'list']] as [string, number, Kind][])
  test(`QA-075 many: ${name}`, async () => {
    test.setTimeout(170_000);
    await withWorld(async (world) => {
      const w = await world770(world);
      const p = await fresh(w, 'Many');
      await p.caret();
      const began = Date.now();
      await p.paste(rows(count), kind);
      await expect.poll(() => p.texts().length, p.long).toBe(count + 1);
      console.log(`     walk, saved after ${Date.now() - began} ms`);
      expect(same(p.texts(), count)).toBe(true);
      await w.press(undo);
      await expect.poll(p.texts, p.long).toEqual(['Above', 'Below']);
      await w.press(redo);
      await expect.poll(() => same(p.texts(), count), p.long).toBe(true);
      await w.page.reload();
      await expectLive(w.page);
      expect(same(p.texts(), count)).toBe(true);
      await w.page.locator('[data-slot="block"]').first().click();
      await w.press('End');
      const typed = Date.now();
      await w.page.keyboard.type(' typed');
      await expect.poll(() => p.texts()[0], p.long).toBe('AboveRow 0 第 0 行 typed');
      console.log(`     walk, a typed word is saved after ${Date.now() - typed} ms`);
      console.log(`ok   ${name}: each a block, once, in order; one undo, redo, reload`);
      if (count !== 2000) return;
      // Step 6: what was undone keeps its room.
      const q = await fresh(w, 'Again');
      await q.caret();
      await q.paste(rows(count));
      await expect.poll(() => q.texts().length, q.long).toBe(count + 1);
      await w.press(undo);
      await expect.poll(q.texts, q.long).toEqual(['Above', 'Below']);
      await q.caret();
      await q.paste(rows(count));
      await w.page.waitForTimeout(1500);
      console.log('     notice of the second paste:', await q.notice());
      expect(q.texts()).toEqual(['Above', 'Below']);
      await w.press(redo);
      await expect.poll(() => same(q.texts(), count), q.long).toBe(true);
      console.log('ok   a second paste after an undo is refused as a whole, and redo brings the first one back');
    });
  });

test('QA-075 too many, and one long paragraph', async () => {
  test.setTimeout(150_000);
  await withWorld(async (world) => {
    const w = await world770(world);
    const p = await fresh(w, 'Too many');
    await p.caret();
    await p.paste(rows(2100));
    await w.page.waitForTimeout(1500);
    console.log('     notice of 2,100 rows:', await p.notice());
    expect(p.texts()).toEqual(['Above', 'Below']);
    console.log('ok   2,100 rows: nothing changed');
    for (const [what, one] of [['English', 'This is sentence number # of a long text. '], ['Chinese', '這是一段很長的文字裡的第#句話，沒有空白。']] as const) {
      const q = await fresh(w, what);
      let text = '';
      for (let n = 0; new TextEncoder().encode(text).length < 200_000; n++) text += one.replace('#', String(n));
      await q.caret();
      await q.paste([text.trim()]);
      await expect.poll(() => q.texts().join('').length, q.long).toBeGreaterThanOrEqual(text.trim().length);
      const got = q.texts().slice(0, -1);
      const tight = (all: string) => all.replace(/\s/g, '');
      expect(tight(got.join(''))).toBe(tight(`Above${text}`));
      expect(got.length).toBeGreaterThan(2);
      const ends = got.filter((part: string) => part && part !== 'Above').every((part: string) => /[.。]\s*$/.test(part));
      expect(ends, 'each part ends after a sentence').toBe(true);
      await w.press(undo);
      await expect.poll(q.texts, q.long).toEqual(['Above', 'Below']);
      console.log(`ok   ${what}, one paragraph of 200 KB: ${got.length} blocks, no letter lost, cut after sentences, one undo`);
    }
  });
});

test('QA-075 without the page store', async () => {
  test.setTimeout(120_000);
  await withWorld(async (world) => {
    const w = await world770(world, false);
    for (const count of [200, 257, 1000]) {
      const p = await fresh(w, `Off ${count}`);
      await p.caret();
      await p.paste(rows(count));
      await expect.poll(() => p.texts().join('\n').includes(`Row ${count - 1} `), p.long).toBe(true);
      await w.page.waitForTimeout(800);
      console.log(`     notice of ${count} rows with the store off: ${p.texts().length} blocks;`, await p.notice());
      if (count === 200) expect(same(p.texts(), count)).toBe(true);
      else expect(p.texts().length).toBeLessThan(5);
      expect(p.texts().join('\n').match(/Row \d+ /g)).toHaveLength(count);
      await w.page.reload();
      await expectLive(w.page);
      expect(p.texts().join('\n').match(/Row \d+ /g)).toHaveLength(count);
      console.log(`ok   ${count} rows without the page store: all there, also after a reload`);
    }
  });
});

test('move blocks at 1440 and 390 px, light and dark; QA-076', async () => {
  test.setTimeout(170_000);
  await withWorld(async (world) => {
    const w = await world770(world);
    const mover = 'Alt+Shift+';
    const before = w.all();
    for (const [width, theme] of [[1440, 'dark'], [390, 'dark'], [390, 'light'], [1440, 'light']] as const) {
      await w.page.evaluate((to: string) => localStorage.setItem('tmt-ui-theme', to), theme);
      await w.page.setViewportSize({ width, height: 850 });
      await w.page.reload();
      await expectLive(w.page);
      const ground = await w.page.evaluate(() => getComputedStyle(document.body).backgroundColor);
      await w.block(w.page, 1).click();
      await w.press('Escape');
      await w.press('Shift+ArrowDown', 'Shift+ArrowDown');
      await expect(w.page.locator('[data-block-id][data-chosen]')).toHaveCount(3);
      const [a, b, c, d, e, f, g] = before as [string, string, string, string, string, string, string];
      await w.press(`${mover}ArrowDown`);
      await expect.poll(w.all, quick).toEqual([a, e, b, c, d, f, g]);
      await expect(w.page.locator('[data-block-id][data-chosen]')).toHaveCount(3);
      const wide = await w.page.evaluate(() => document.documentElement.scrollWidth - innerWidth);
      await w.page.screenshot({ path: `${process.env.COLAB_773}/move-${width}-${theme}.png` });
      await w.press(undo);
      await expect.poll(w.all, quick).toEqual(before);
      await w.press(`${mover}ArrowUp`);
      await expect.poll(w.all, quick).toEqual([b, c, d, a, e, f, g]);
      await w.press(undo);
      await expect.poll(w.all, quick).toEqual(before);
      expect(wide).toBeLessThanOrEqual(0);
      console.log(`ok   three blocks move down and up at ${width} px, ${theme} (${ground}); one undo each`);
    }
    // QA-076: the status while an agent locks, changes and leaves a paragraph.
    await world.startAgent('status-agent');
    for (const width of [1440, 390]) {
      await w.page.setViewportSize({ width, height: 850 });
      await w.page.waitForTimeout(600);
      await w.page.evaluate(() => {
        const own = window as any;
        own.words = new Set();
        own.tops = new Set();
        own.watching = true;
        const look = () => {
          for (const match of document.body.innerText.match(/Status unknown/g) ?? []) own.words.add(match);
          own.tops.add(Math.round(document.querySelector('[data-slot="block"]')!.getBoundingClientRect().top + scrollY));
          if (own.watching) requestAnimationFrame(look);
        };
        look();
      });
      const { id } = w.list()[5];
      for (let n = 0; n < 10; n++) {
        w.colab(['block', 'lock', w.made.pageId, id, '--as', 'status-agent']);
        w.colab(['block', 'batch', w.made.pageId, '--file', '-', '--as', 'status-agent'], JSON.stringify([{ op: 'text', id, base: w.texts()[5], set: `Fifth ${width} ${n}` }]));
        w.colab(['block', 'unlock', w.made.pageId, '--as', 'status-agent']);
      }
      await w.page.waitForTimeout(3000);
      const seen = await w.page.evaluate(() => {
        const own = window as any;
        own.watching = false;
        return { words: [...own.words], tops: [...own.tops] };
      });
      console.log(`     walk, at ${width} px: words ${JSON.stringify(seen.words)}, places of the first block ${JSON.stringify(seen.tops)}`);
      expect(seen.words).toEqual([]);
      expect(seen.tops).toHaveLength(1);
      console.log(`ok   ten changes of an agent at ${width} px: no "Status unknown", the page does not move`);
    }
  });
});
