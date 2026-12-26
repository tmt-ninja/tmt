// qa-claude-2: QA-082 and step 8 of the tab case (#9038) on published files. Local only.
import { randomUUID } from 'node:crypto';
import { mkdirSync } from 'node:fs';
import { expect, test, type Page } from '@playwright/test';
import { pairBrowser, restartColab, startDoor } from '../acceptance/harness/browser.js';
import { annotationInput, expectLive, freePort, run } from '../acceptance/harness/ask.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';
const OUT = process.env.COLAB_778;
test.skip(!OUT, 'Set COLAB_778 to a folder');
test.afterEach(disposeActiveWorlds);

async function start(world: any) {
  const door = await startDoor(world, await freePort());
  await restartColab(world, door, async () => { run(world, world.binaries.colab, ['settings', 'page-store', 'on', '--json']); });
  const colab = (args: string[], input?: string) => JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
  expect(colab(['settings']).pageStore.state).toBe('on');
  const make = (title: string, texts: string[], more: object[] = []) => {
    const made = colab(['page', 'create', '--title', title, '--no-open']) as { pageId: string; path: string };
    const ids = texts.map(() => randomUUID() as string);
    colab(['block', 'batch', made.pageId, '--file', '-'], JSON.stringify([...texts.map((text, n) => ({ op: 'insert', type: 'paragraph', id: ids[n], text })), ...more]));
    return { ...made, title, ids };
  };
  return { door, colab, make };
}
const END = process.platform === 'darwin' ? 'Meta+ArrowRight' : 'End';

for (const pace of [60, 25])
  test(`QA-082 Enter while another person types, a key each ${pace} ms`, async () => {
    test.setTimeout(170_000);
    await withWorld(async (world) => {
      const { door, colab, make } = await start(world);
      const [a, b] = [await pairBrowser(world, 'enter-a'), await pairBrowser(world, 'enter-b')];
      const words = Array.from({ length: 33 }, (_, n) => `w${String(n).padStart(2, '0')}`);
      const faults: string[] = [];
      for (let round = 1; round <= 3; round++) {
        const made = make(`Enter ${round}`, [words.join(' ')]);
        const pages = [await a.context.newPage(), await b.context.newPage()] as const;
        for (const page of pages) { await page.goto(new URL(made.path, `${door.address}/`).href); await expectLive(page); }
        const [first, second] = pages;
        // The second person types at the end of the last word but one, and stays there.
        await second.locator(`[data-block-id="${made.ids[0]}"]`).click();
        await second.keyboard.press(END); for (let n = 0; n < 4; n++) await second.keyboard.press('ArrowLeft');
        let typed = ''; let on = true;
        const typing = (async () => { for (let n = 0; on; n++) { const c = String.fromCodePoint(0x4e00 + n); typed += c; await second.keyboard.type(c); await second.waitForTimeout(pace); } })();
        await first.locator(`[data-block-id="${made.ids[0]}"]`).click();
        await first.keyboard.press('Meta+ArrowUp'); await first.keyboard.press('Meta+ArrowLeft');
        // Ten Enters, each three words on, always in the paragraph where the other one types.
        for (let n = 0; n < 10; n++) {
          for (let m = 0; m < 12; m++) await first.keyboard.press('ArrowRight');
          await first.keyboard.press('Enter'); await first.waitForTimeout(150 + 37 * n);
        }
        on = false; await typing; await second.waitForTimeout(2000);
        const read = (page: Page) => page.locator('[data-block-id]').allInnerTexts();
        const stored = (colab(['block', 'ls', made.pageId]).blocks as { text?: { s: string } }[]).map((x) => x.text?.s ?? '');
        const all = { stored, first: await read(first), second: await read(second) };
        const flat = (list: string[]) => list.map((x) => x.replace(/[\n\u200b\ufeff]/g, '').trimEnd()).join('¶');
        if (flat(all.first) !== flat(stored) || flat(all.second) !== flat(stored)) faults.push(`round ${round}: the three differ: ${JSON.stringify(all).slice(0, 900)}`);
        const text = stored.join(' ');
        for (const w of words) if (text.split(w).length !== 2) faults.push(`round ${round}: ${w} is there ${text.split(w).length - 1} times`);
        const count = [...typed].filter((c) => text.split(c).length !== 2);
        if (count.length) faults.push(`round ${round}: letters not there once: ${count.map((c) => `${c}×${text.split(c).length - 1}`).join(' ')}`);
        console.log(`     round ${round}: ${typed.length} letters typed, ${stored.length} paragraphs`);
        if (stored.length < 9) faults.push(`round ${round}: only ${stored.length} paragraphs, the keys did not do what was meant`);
        for (const page of pages) await page.close();
      }
      for (const f of faults) console.log('     fault', f.slice(0, 1000));
      expect(faults).toEqual([]);
      console.log(`ok   QA-082, a key each ${pace} ms: 3 of 3`);
    });
  });

test('caret: another person presses Enter before the place where I type', async () => {
  test.setTimeout(100_000);
  await withWorld(async (world) => {
    const { door, colab, make } = await start(world);
    const [a, b] = [await pairBrowser(world, 'enter-a'), await pairBrowser(world, 'enter-b')];
    const made = make('Caret', ['one two three FOUR five']);
    const pages = [await a.context.newPage(), await b.context.newPage()] as const;
    for (const page of pages) { await page.goto(new URL(made.path, `${door.address}/`).href); await expectLive(page); }
    const [first, second] = pages; const block = (p: Page) => p.locator(`[data-block-id="${made.ids[0]}"]`);
    await block(second).click(); await second.keyboard.press(END); for (let n = 0; n < 5; n++) await second.keyboard.press('ArrowLeft');
    await second.keyboard.type('X1'); await expect(block(first)).toContainText('X1'); await second.waitForTimeout(500);
    await block(first).click(); await first.keyboard.press(END); await first.keyboard.press('Home'); for (let n = 0; n < 8; n++) await first.keyboard.press('ArrowRight');
    await first.keyboard.press('Enter'); await expect(second.locator('[data-block-id]')).toHaveCount(2); await second.waitForTimeout(500);
    await second.keyboard.type('X2'); await second.waitForTimeout(1000);
    const stored = (colab(['block', 'ls', made.pageId]).blocks as { text?: { s: string } }[]).map((x) => x.text?.s ?? '');
    console.log(`     caret: ${JSON.stringify(stored)}; the caret ${stored.join('').includes('X1X2') ? 'went with its text' : 'left its text'}`);
  });
});

/** After each painted frame: which page is there, a ring, and the words of the head. */
const film = (page: Page) => page.evaluate(() => {
  const own = window as any; own.film = []; if (own.filming) return; own.filming = true;
  const look = () => {
    const { port1, port2 } = new MessageChannel();
    port1.onmessage = () => {
      const seen = (n: Element) => n.checkVisibility({ opacityProperty: true, visibilityProperty: true }) && n.getClientRects().length > 0;
      const ids = [...document.querySelectorAll('[data-block-id]')].filter((n) => { const b = n.getBoundingClientRect(); return b.height > 0 && b.bottom > 0 && b.top < innerHeight; });
      const text = ids.slice(0, 40).map((n) => n.textContent!);
      const which = [...new Set(text.map((t) => /of (P[AB])/.exec(t)?.[1]).filter(Boolean))].join('+') || 'EMPTY';
      const ring = [...document.querySelectorAll('[data-page-frame], [role="status"][aria-label="Opening page"]')].some(seen);
      const head: string[] = [];
      for (const n of document.querySelectorAll('.structured-page-stage *, .work-band *, .page-actions *, header *')) {
        if (n.closest('.tmt-ui-document-tabs, .page-connection, [data-block-id]')) continue;
        const words = [...n.childNodes].filter((c) => c.nodeType === 3 && c.textContent!.trim()).map((c) => c.textContent!.trim()).join(' ');
        if (!words || words.startsWith('Updated') || !seen(n)) continue;
        const b = n.getBoundingClientRect(); if (b.top > innerHeight || b.bottom < 0) continue;
        head.push(`${words.slice(0, 60)}@${Math.round(b.left)},${Math.round(b.top)}`);
      }
      own.film.push({ at: Math.round(performance.now()), which, ring, head: head.join(' | '), top: ids[0] ? Math.round(ids[0].getBoundingClientRect().top) : null });
    };
    port2.postMessage(0); requestAnimationFrame(look);
  };
  requestAnimationFrame(look);
});
for (const [width, theme] of [[1440, 'light'], [1440, 'dark'], [390, 'light']] as const)
  test(`step 8 of the tab case at ${width}, ${theme}`, async () => {
    test.setTimeout(170_000); mkdirSync(OUT!, { recursive: true });
    await withWorld(async (world) => {
      const { door, colab, make } = await start(world);
      const lines = (p: string) => Array.from({ length: 300 }, (_, n) => `Line ${n} of ${p}. ${'Some words to read, 也有中文. '.repeat(4)}`);
      const A = make('Page A', lines('PA'), [{ op: 'insert', id: randomUUID(), type: 'todo', text: 'Done of PA.', props: { checked: true } }, { op: 'insert', id: randomUUID(), type: 'todo', text: 'Open of PA.' }]);
      const B = make('Page B', lines('PB'));
      const owner = await pairBrowser(world, 'owner', { talk: true }); const page = await owner.context.newPage();
      await page.addInitScript((to) => localStorage.setItem('tmt-ui-theme', to), theme);
      await page.setViewportSize({ width: 1440, height: 900 });
      const url = new URL(A.path, `${door.address}/`); url.searchParams.set('tabs', `-,${B.pageId}`); await page.goto(url.href); await expectLive(page);
      const block = (id: string) => page.locator(`[data-block-id="${id}"]`);
      await block(A.ids[0]!).hover(); await block(A.ids[0]!).getByRole('button', { name: 'Comment on block', exact: true }).click();
      const dialog = page.getByRole('dialog', { name: 'Annotate selection' });
      await (await annotationInput(dialog)).fill('About A'); await dialog.getByRole('button', { name: /^(Send|Comment)$/ }).click();
      await expect(dialog).toHaveCount(0, { timeout: 15_000 });
      await page.locator('.tmt-side-panel:not([hidden])').getByRole('button', { name: 'Close (Esc)', exact: true }).click();
      await page.setViewportSize({ width, height: 900 });
      const press = async (to: typeof A) => {
        if (width === 390) { await page.getByRole('button', { name: '2 tabs', exact: true }).click(); await page.getByRole('button', { name: to.title, exact: true }).last().click(); }
        else await page.locator(`[data-document-tab="${to.pageId}"]`).click();
      };
      const shows = (to: typeof A) => expect(block(to.ids[0]!)).toBeVisible();
      for (const to of [B, A, B, A]) { await press(to); await shows(to); await expectLive(page); await page.waitForTimeout(1200); }
      await film(page);
      const faults: string[] = [];
      const take = () => page.evaluate(() => (window as any).film.splice(0)) as Promise<any[]>;
      const judge = (all: any[], what: string, whole: boolean) => {
        const empty = all.filter((f) => f.which === 'EMPTY').length, rings = all.filter((f) => f.ring).length, mixed = all.filter((f) => f.which.includes('+')).length;
        if (empty || rings || mixed) faults.push(`${what}: ${all.length} frames, empty ${empty}, ring ${rings}, both pages ${mixed}`);
        if (whole) {
          const last = all.at(-1); const own = all.filter((f) => f.which === last.which);
          const late = own.filter((f) => f.head !== last.head || f.top !== last.top);
          if (late.length) faults.push(`${what}: the head or the first line changed after the page came, ${late.length} of ${own.length} frames, ${late.at(-1).at - own[0].at} ms: FIRST ${own[0].head.slice(0, 420)} top ${own[0].top} LAST ${last.head.slice(0, 420)} top ${last.top}`);
        }
      };
      for (const [what, to] of [['to B', B], ['to A', A], ['to B again', B], ['to A again', A]] as const) { await take(); await press(to); await shows(to); await page.waitForTimeout(1800); judge(await take(), what, true); }
      await page.screenshot({ path: `${OUT}/step8-${width}-${theme}.png` });
      await take(); let at = Date.now();
      for (let n = 0; n < 10; n++) { await press(n % 2 ? A : B); at += 500; await page.waitForTimeout(Math.max(0, at - Date.now())); }
      await shows(A); await page.waitForTimeout(1000); judge(await take(), 'ten presses, two a second', false);
      // The same on a slow computer, only the empty screen, the ring and two pages at once.
      const cdp = await page.context().newCDPSession(page); await cdp.send('Emulation.setCPUThrottlingRate', { rate: 4 });
      at = Date.now(); for (let n = 0; n < 10; n++) { await press(n % 2 ? A : B); at += 500; await page.waitForTimeout(Math.max(0, at - Date.now())); }
      await shows(A); await page.waitForTimeout(1500); judge(await take(), 'ten presses at 4x', false); await cdp.send('Emulation.setCPUThrottlingRate', { rate: 1 });
      // Words typed at once after a press belong to the page that the person sees, once.
      if (width !== 390) {
        await block(A.ids[1]!).click(); await page.keyboard.press(END); await page.keyboard.type(' KEPTA', { delay: 25 }); await press(B); await page.keyboard.type('stray'); await shows(B); await page.waitForTimeout(1500);
        const text = (id: string) => JSON.stringify(colab(['page', 'read', id])); const [ta, tb] = [text(A.pageId), text(B.pageId)];
        if (ta.split('KEPTA').length !== 2) faults.push(`KEPTA is in A ${ta.split('KEPTA').length - 1} times`); if (/KEPTA|stray/.test(tb)) faults.push('words of A came into B');
        await press(A); await expect(block(A.ids[1]!)).toContainText('KEPTA');
      }
      for (const f of faults) console.log('     fault', f);
      expect(faults).toEqual([]); console.log(`ok   step 8 at ${width} ${theme}: whole at once, no empty screen, no ring`);
    });
  });
