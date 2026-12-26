// qa-claude-2: QA-089, QA-094, QA-092, a finger on a question (#9335), two people typing, on published files. Local only.
import { execFile } from 'node:child_process';
import { randomBytes, randomUUID } from 'node:crypto';
import { promisify } from 'node:util';
import { chromium, expect, test, webkit, type Page } from '@playwright/test';
import { pairBrowser, restartColab, startDoor } from '../acceptance/harness/browser.js';
import { createPage, expectLive, freePort, openChat, run } from '../acceptance/harness/ask.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';
import { textEnd } from '../acceptance/harness/structured-page.js';
import { pageAction } from '../test/page-actions.js';
import { cases, keysOf } from './keys-cases.js';
const OUT = process.env.COLAB_787;
test.skip(!OUT, 'Set COLAB_787 to a folder');
test.afterEach(disposeActiveWorlds);

async function start(world: any, store = true) {
  const door = await startDoor(world, await freePort());
  if (store) await restartColab(world, door, async () => { run(world, world.binaries.colab, ['settings', 'page-store', 'on', '--json']); });
  const { TMT_AGENT: _, ...env } = world.env();
  const colab = async (args: string[], input?: string) => { const p = promisify(execFile)(world.binaries.colab, [...args, '--json'], { env, maxBuffer: 1 << 26 }); if (input !== undefined) p.child.stdin!.end(input); return JSON.parse((await p).stdout) as any; };
  const make = async (title: string, ops: any[]) => { const made = await colab(['page', 'create', '--title', title, '--no-open']); await colab(['block', 'batch', made.pageId, '--file', '-'], JSON.stringify(ops)); return made as { pageId: string; path: string }; };
  const stored = async (id: string) => ((await colab(['block', 'ls', id])).blocks as any[]).map(({ type, text, props }) => { const v = (typeof text === 'object' ? text?.s : text) ?? ''; return type === 'list' ? [v, props?.indent ?? 0] : v; });
  return { door, colab, make, stored, state: async () => (await colab(['settings'])).pageStore?.state };
}
/** A line that is slow, can be cut, and takes `rate` bytes a second towards the server. */
async function line(page: Page, ms: number, rate = 0) {
  const open = new Set<any>(); const at: { away: boolean; opened: number; free: number; hear?: (m: string) => void } = { away: false, opened: 0, free: 0 };
  await page.routeWebSocket(/\/sync/, (tab) => {
    if (at.away) return void tab.close({ code: 1011 });
    const server = tab.connectToServer(); open.add(tab); at.opened++;
    const gone = () => open.delete(tab);
    tab.onMessage((m) => { const size = m.length; at.free = Math.max(at.free, Date.now()) + (rate ? (size / rate) * 1000 : 0); setTimeout(() => { if (open.has(tab)) server.send(m); }, at.free - Date.now() + ms); });
    server.onMessage((m) => setTimeout(() => { if (open.has(tab)) { tab.send(m); at.hear?.(String(m)); } }, ms));
    tab.onClose((code, reason) => { gone(); void server.close({ code, reason }); }); server.onClose((code, reason) => { gone(); void tab.close({ code, reason }); });
  });
  return { cut: async () => { at.away = true; for (const tab of [...open]) { open.delete(tab); await tab.close({ code: 1011 }); } }, back: () => { at.away = false; }, at };
}
const clean = (x: string) => x.replace(/[\u200b\ufeff]/g, '').replace(/\n$/, '').trim();
const shown = async (page: Page) => (await page.locator('main [data-block-id]').evaluateAll((all) => all.map((n) => (n as HTMLElement).innerText))).map(clean);
const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

for (const store of [true, false])
  for (const ms of [0, 150, 250])
    test(`KEYS ${ms} ms each way, page store ${store ? 'on' : 'off'}`, async () => {
      test.setTimeout(170_000);
      await withWorld(async (world) => {
        const { door, make, stored, state } = await start(world, store); console.log(`     page store: ${await state()}`);
        const contexts: import('@playwright/test').BrowserContext[] = []; for (const name of ['k1', 'k2', 'k3']) { const { context } = await pairBrowser(world, name); await context.grantPermissions(['clipboard-read', 'clipboard-write']); contexts.push(context); }
        const faults: string[] = []; const left = [...cases]; let paste = Promise.resolve();
        const lane = async (context: (typeof contexts)[number]) => {
          for (let one = left.shift(); one; one = left.shift()) {
            const { name, texts, list, at = 0, go, leaves } = one; const words = leaves.map((x) => (typeof x === 'string' ? x : x[0]).trim());
            const made = await make('Keys', texts.map((text) => ({ op: 'insert', type: list ? 'list' : 'paragraph', id: randomUUID(), text })));
            const page = await context.newPage(); await line(page, ms); await page.goto(new URL(made.path, `${door.address}/`).href);
            try { await expectLive(page, 20_000); } catch { console.log(`     NOT LIVE before ${name}: ${clean(await page.locator('body').innerText()).replace(/\s+/g, ' ').slice(0, 300)}`); await page.screenshot({ path: `${OUT}/not-live-${Date.now()}.png` }); await page.reload(); await expectLive(page, 20_000); }
            await page.locator('main [data-block-id]').nth(at).click(); await page.keyboard.press(textEnd); await page.keyboard.type('x'); await page.waitForTimeout(330);
            if (name.includes('paste')) { const before = paste; let done!: () => void; paste = new Promise((r) => (done = r)); await before; await go(keysOf(page)); done(); } else await go(keysOf(page));
            let got = { stored: [] as any, shown: [] as string[] }; const ok = () => same(got.stored, leaves) && same(got.shown, words);
            const look = async () => { for (const end = Date.now() + 8000; ;) { got = { stored: await stored(made.pageId), shown: await shown(page) }; if (ok() || Date.now() > end) return ok(); await page.waitForTimeout(250); } };
            let when = 'typed'; let right = await look(); if (right) { when = 'loaded again'; await page.reload(); await expectLive(page, 20_000); right = await look(); }
            if (!right) { faults.push(name); console.log(`     fault ${name} (${when}): ${JSON.stringify(got)} instead of ${JSON.stringify(leaves)}`); }
            await page.close({ runBeforeUnload: false });
          }
        };
        await Promise.all(contexts.map(lane)); console.log(`${faults.length ? '     FAULT' : 'ok  '} KEYS ${ms} ms, store ${store ? 'on' : 'off'}: ${cases.length - faults.length} of ${cases.length}`); expect(faults).toEqual([]);
      });
    });

test('CUT Enter, then no network, a word and Enter', async () => {
  test.setTimeout(150_000);
  await withWorld(async (world) => {
    const { door, make, stored } = await start(world); const { context } = await pairBrowser(world, 'cut'); const faults: string[] = [];
    for (const ms of [0, 150, 250]) {
      const made = await make('Cut', [{ op: 'insert', type: 'paragraph', id: randomUUID(), text: 'Start' }, { op: 'insert', type: 'paragraph', id: randomUUID(), text: 'Other' }]);
      const page = await context.newPage(); const net = await line(page, ms); await page.goto(new URL(made.path, `${door.address}/`).href); await expectLive(page, 20_000);
      await page.locator('main [data-block-id]').first().click(); await page.keyboard.press(textEnd); await page.keyboard.press('Enter'); await net.cut(); await page.keyboard.type('word', { delay: 40 }); const before = await page.locator('main [data-block-id]').count(); await page.keyboard.press('Enter'); await page.waitForTimeout(1200);
      const after = await page.locator('main [data-block-id]').count(); const says = (await page.locator('body').innerText()).replace(/\s+/g, ' '); await page.screenshot({ path: `${OUT}/cut-${ms}.png` }); net.back(); await expectLive(page, 45_000); await page.waitForTimeout(2500);
      for (const when of ['back', 'loaded again']) { const got = { stored: await stored(made.pageId), shown: await shown(page) }; const want = ['Start', 'word', 'Other']; const ok = same(got.stored, want) && same(got.shown, want); if (!ok) faults.push(`${ms} ms, ${when}: ${JSON.stringify(got)}`); console.log(`     ${ok ? 'right' : 'FAULT'} ${ms} ms, ${when}: ${JSON.stringify(got)}; blocks before and after the second Enter ${before}, ${after}`); if (when === 'back') { await page.reload(); await expectLive(page, 20_000); await page.waitForTimeout(800); } }
      console.log(`     page says: ${says.slice(0, 260)}`); await page.close({ runBeforeUnload: false });
    }
    expect(faults).toEqual([]); console.log('ok   CUT 0, 150 and 250 ms');
  });
});

for (const ms of [0, 150, 250])
  test(`TWO people in a table and in the lines around it, ${ms} ms each way`, async () => {
    test.setTimeout(170_000);
    await withWorld(async (world) => {
      const { door, make } = await start(world); const a = await pairBrowser(world, 'ann'), b = await pairBrowser(world, 'bob'); await a.context.grantPermissions(['clipboard-read', 'clipboard-write']); const faults: string[] = [];
      for (let round = 1; round <= 3; round++) {
        const top = randomUUID(), table = randomUUID(), end = randomUUID(); const columns = ['c1', 'c2', 'c3'], rows = [randomUUID(), randomUUID(), randomUUID()];
        const made = await make(`Two ${round}`, [{ op: 'insert', type: 'paragraph', id: top, text: 'Top' }, { op: 'insert', type: 'table', id: table, props: { columns: columns.map((id) => ({ id, name: id })) } }, ...rows.map((row) => ({ op: 'table', id: table, action: 'add-row', row, cells: { c1: 'x', c2: 'x', c3: 'x' } })), { op: 'insert', type: 'paragraph', id: end, text: 'End' }]);
        const pages = [] as Page[]; for (const who of [a, b]) { const p = await who.context.newPage(); p.setDefaultTimeout(10_000); await line(p, ms); await p.goto(new URL(made.path, `${door.address}/`).href); await expectLive(p, 20_000); pages.push(p); } const [ann, bob] = pages as [Page, Page];
        const cell = (p: Page, r: number, c: number) => p.locator(`[data-cell-row="${rows[r]}"][data-cell-column="${columns[c]}"]`);
        const cells = async (p: Page) => (await p.locator('[data-cell-row][data-cell-column]').evaluateAll((all) => all.map((n) => (n as HTMLElement).innerText))).map(clean);
        const lines = async (p: Page) => (await p.locator(`main [data-block-id]:not([data-block-id="${table}"])`).evaluateAll((all) => all.map((n) => (n as HTMLElement).innerText))).map(clean);
        const settle = async (what: string, wantCells: string[] | undefined, wantLines: string[] | ((x: string[]) => boolean)) => {
          let got: any[] = []; const right = () => got.every((g) => same(g, got[0]) && (!wantCells || same(g.cells, wantCells)) && (typeof wantLines === 'function' ? wantLines(g.lines) : same(g.lines, wantLines)));
          for (const last = Date.now() + 9000; ;) { got = []; for (const p of pages) got.push({ cells: await cells(p), lines: await lines(p) }); if (right() || Date.now() > last) break; await ann.waitForTimeout(300); }
          if (right()) { const fresh = await a.context.newPage(); await fresh.goto(new URL(made.path, `${door.address}/`).href); await expectLive(fresh, 20_000); await fresh.waitForTimeout(700); got.push({ cells: await cells(fresh), lines: await lines(fresh) }); await fresh.close(); }
          const ok = right(); console.log(`     ${ok ? 'right' : 'FAULT'} round ${round}, ${what}${ok ? '' : `: ${JSON.stringify(got)} instead of ${JSON.stringify(wantCells)} ${typeof wantLines === 'function' ? '' : JSON.stringify(wantLines)}`}`); if (!ok) faults.push(`round ${round}, ${what}`); return ok;
        };
        const go = { delay: 40 };
        await cell(ann, 0, 0).click(); await ann.keyboard.press(textEnd); await bob.locator(`[data-block-id="${top}"]`).click(); await bob.keyboard.press(textEnd);
        await Promise.all([
          (async () => { for (let n = 0; n < 9; n++) { await ann.keyboard.type(` a${n} word`, go); if (n % 3 === 1) { await ann.keyboard.press('Backspace'); await ann.keyboard.type('d', go); } if (n < 8) { await ann.keyboard.press('Tab', go); await ann.keyboard.press(textEnd); } } })(),
          (async () => { const k = bob.keyboard; await k.type(' one', go); await k.press('Enter'); await k.type('two', go); await k.press('Enter'); await k.press('Backspace'); await k.type(' more', go); await k.press('Enter'); await k.type('threex', go); await k.press('Backspace'); await k.press('Enter'); await k.press('Enter'); await k.type('five', go); })(),
        ]);
        const all = Array.from({ length: 9 }, (_, n) => `x a${n} word`); let text = ['Top one', 'two more', 'three', '', 'five', 'End'];
        if (!(await settle('nine cells with Tab beside lines with Enter', all, text))) { for (const p of pages) await p.close(); continue; }
        await ann.locator(`[data-block-id="${end}"]`).click(); await ann.keyboard.press(textEnd); await cell(bob, 1, 1).click(); await bob.keyboard.press(textEnd); await ann.evaluate(() => navigator.clipboard.writeText(' P\n\nQ'));
        await Promise.all([
          (async () => { const k = ann.keyboard; await k.type(' w', go); await k.press('ControlOrMeta+v'); await k.type('yz', go); await k.press('Enter'); await k.type('gone', go); await ann.waitForTimeout(700); for (const _ of 'gone') await k.press('Backspace', go); await k.type('kept', go); })(),
          (async () => { await bob.keyboard.type(' bob in the cell', go); await bob.keyboard.press('Tab'); await bob.keyboard.press(textEnd); await bob.keyboard.type(' next', go); })(),
        ]);
        all[4] += ' bob in the cell'; all[5] += ' next'; text = [...text.slice(0, 5), 'End w P', 'Qyz', 'kept'];
        if (!(await settle('a paste and deleting beside two cells', all, text))) { for (const p of pages) await p.close(); continue; }
        await ann.locator(`[data-block-id="${top}"]`).click(); await ann.keyboard.press(textEnd); await bob.locator(`[data-block-id="${top}"]`).click(); await bob.keyboard.press('Meta+ArrowUp');
        await Promise.all([ann.keyboard.type(' ANN WRITES AT THE END', go), bob.keyboard.type('bob writes first ', go)]);
        text[0] = 'bob writes first Top one ANN WRITES AT THE END'; await settle('both in one line', all, text);
        await cell(ann, 2, 2).click(); await ann.keyboard.press(textEnd); await ann.waitForTimeout(500);
        await Promise.all([ann.keyboard.type(' undone', go), bob.keyboard.type('BOB ', go)]); await ann.waitForTimeout(900); for (let n = 0; n < 12 && (await cell(ann, 2, 2).innerText()).includes(' u'); n++) { await ann.keyboard.press('ControlOrMeta+z'); await ann.waitForTimeout(300 + 4 * ms); }
        text[0] = 'bob writes first BOB Top one ANN WRITES AT THE END'; await settle('Undo of one person leaves the words of the other', all, text);
        for (const p of pages) await p.close({ runBeforeUnload: false });
      }
      expect(faults).toEqual([]); console.log(`ok   TWO at ${ms} ms: 3 of 3`);
    });
  });

for (const [when, away] of [['at once', 5], ['at the last file', 5], ['for a minute', 60]] as const)
  test(`FILES the network goes ${when}, away ${away} s`, async () => {
    test.setTimeout(170_000);
    await withWorld(async (world) => {
      const { door, colab } = await start(world); const who = await pairBrowser(world, 'files'); const made = createPage(world, 'Files', '<h1>Page files</h1>'); const faults: string[] = [];
      const page = await who.context.newPage(); const net = await line(page, 0, away === 60 ? 60_000 : 0); await page.goto(new URL((made as any).path, `${door.address}/`).href); await expectLive(page, 20_000);
      await (await pageAction(page, 'Files')).click(); const panel = page.getByTestId('files-panel'), chips = panel.getByTestId('attachment-chip'), rows = panel.getByTestId('file-row'); const add = panel.getByRole('button', { name: 'Add to page', exact: true }); const names: string[] = [];
      for (let round = 1; round <= (away === 60 ? 1 : 3); round++) {
        const picked = ['a', 'b', 'c'].map((n) => ({ name: `r${round}-${n}.txt`, mimeType: 'text/plain', buffer: randomBytes(400 * 1024) })); names.push(...picked.map((x) => x.name));
        await panel.getByLabel('Choose files to stage', { exact: true }).setInputFiles(picked); await expect(chips).toHaveCount(3); await add.click();
        if (when === 'at the last file') await page.waitForFunction(() => document.querySelectorAll<HTMLElement>('[data-testid="attachment-chip"]')[2]?.dataset.state === 'stored', undefined, { polling: 5, timeout: 20_000 }).catch(() => console.log('     the last file was never seen as stored')); else if (away === 60) await page.waitForTimeout(400);
        await net.cut(); await page.waitForTimeout(away * 1000); const says = clean(await panel.innerText()).replace(/\s+/g, ' ');
        if (away === 60) { const told = says.includes('not connected'); const kept = await chips.count(); if (!told || kept !== 3) faults.push(`after a minute: ${kept} chosen, says ${says.slice(0, 200)}`); console.log(`     after a minute: ${kept} files chosen; ${says.slice(0, 240)}`); await page.screenshot({ path: `${OUT}/files-minute.png` }); }
        net.back(); await expectLive(page, 60_000); if (away === 60) { await expect(add).toBeEnabled({ timeout: 30_000 }); await add.click(); }
        const t = Date.now(); const there = await expect(rows).toHaveCount(names.length, { timeout: 40_000 }).then(() => true, () => false); if (!there) faults.push(`round ${round}: ${await rows.count()} of ${names.length}; ${clean(await panel.innerText()).replace(/\s+/g, ' ').slice(0, 300)}`);
        const meta = ((await colab(['page', 'read', (made as any).pageId])).meta?.attachments ?? []).map((x: any) => x.filename).sort(); const ok = same(meta, [...names].sort()); if (!ok) faults.push(`round ${round}: the page holds ${meta}`);
        console.log(`     ${ok && there ? 'right' : 'FAULT'} round ${round}: ${meta.length} files, ${Date.now() - t} ms after Live, chips left ${await chips.count()}`); if (!ok || !there) break;
      }
      expect(faults).toEqual([]); console.log(`ok   FILES ${when}`);
    });
  });

for (const engine of ['chromium', 'webkit'] as const)
  for (const width of [390, 360]) {
    const phone = async (world: any) => { const real = chromium.launchPersistentContext; const from = engine === 'webkit' ? webkit : chromium; const open = from === webkit ? webkit.launchPersistentContext.bind(webkit) : real.bind(chromium); (chromium as any).launchPersistentContext = (profile: string, o: any) => open(profile, { ...o, viewport: { width, height: 844 }, isMobile: true, hasTouch: true, deviceScaleFactor: 2 }); try { return await pairBrowser(world, 'phone', { talk: true }); } finally { delete (chromium as any).launchPersistentContext; } };
    test(`FINGER a question, a name and a page, ${engine} ${width}`, async () => {
      test.setTimeout(120_000);
      await withWorld(async (world) => {
        const { door, colab } = await start(world); await world.startAgent('note-agent'); const id = randomUUID(); const faults: string[] = [];
        const made = await colab(['page', 'create', '--title', 'Ask', '--no-open']); await colab(['block', 'batch', made.pageId, '--file', '-'], JSON.stringify([{ op: 'insert', type: 'paragraph', id: randomUUID(), text: 'Above' }, { op: 'insert', type: 'question', id, text: 'Which of these should be built first, and why that one before the others?', props: { kind: 'single', choices: ['Table', 'Picture', 'List'], description: 'It decides the order.' } }, { op: 'insert', type: 'paragraph', id: randomUUID(), text: 'Below' }]));
        await colab(['page', 'create', '--title', 'Second page', '--no-open']);
        const who = await phone(world); const page = await who.context.newPage(); page.setDefaultTimeout(10_000); await page.goto(new URL(made.path, `${door.address}/`).href); await expectLive(page, 20_000);
        const card = page.locator(`[data-block-id="${id}"]`), fold = card.locator('.tmt-block-question-fold');
        for (let n = 1; n <= 8; n++) { const was = await fold.getAttribute('aria-expanded'); const over = await fold.evaluate((f) => { f.scrollIntoView({ block: 'nearest' }); const b = f.getBoundingClientRect(); const hit = document.elementFromPoint(b.x + b.width / 2, b.y + b.height / 2); return f.contains(hit) ? '' : (hit as HTMLElement)?.className || 'something'; }); const box = (await fold.boundingBox())!; await page.touchscreen.tap(box.x + box.width / 2, box.y + box.height / 2); await page.waitForTimeout(450); const is = await fold.getAttribute('aria-expanded'); if (is === was || over) faults.push(`tap ${n}: ${was} to ${is}${over ? `, under ${over}` : ''}`); if (n === 1 || n === 2) await page.screenshot({ path: `${OUT}/finger-${engine}-${width}-${n}.png` }); if (n === 4) await page.locator('main').getByText('Above').tap(); }
        console.log(`     eight taps on the fold button: ${faults.length ? faults.join(' ¦ ') : 'each one folds or opens'}`);
        if ((await fold.getAttribute('aria-expanded')) === 'false') { await page.locator('main').getByText('Above').tap(); await fold.focus(); await page.keyboard.press('Enter'); } await card.getByText('Picture', { exact: true }).tap(); await card.getByRole('button', { name: 'Send', exact: true }).tap(); const sent = await expect(card).toContainText('✓', { timeout: 8000 }).then(() => true, () => false); const state = JSON.stringify((await colab(['block', 'get', made.pageId, id])).block).includes('Picture'); console.log(`     answer by finger: check mark or closed ${sent}, stored ${state}`);
        await page.screenshot({ path: `${OUT}/finger-${engine}-${width}-answer.png` });
        await openChat(page).catch(async () => { await page.getByRole('button', { name: /^Chat/ }).first().tap(); }); const input = page.getByTestId('chat-panel').getByRole('combobox', { name: 'Message', exact: true }).last(); await input.tap(); await page.keyboard.type('Look, @note', { delay: 40 }); const row = page.getByRole('option', { name: /note-agent/ }).first(); const seen = await expect(row).toBeVisible({ timeout: 8000 }).then(() => true, () => false);
        if (seen) { await row.tap(); await page.keyboard.type('now', { delay: 40 }); await page.waitForTimeout(300); } const text = clean(await input.innerText()).replace(/\s+/g, ' '); if (!/^Look, @note-agent\s*now$/.test(text)) faults.push(`a name by finger: ${JSON.stringify(text)}, list ${seen}`); console.log(`     a name by finger: ${JSON.stringify(text)}`); await page.screenshot({ path: `${OUT}/finger-${engine}-${width}-name.png` });
        expect(faults).toEqual([]); console.log(`ok   FINGER ${engine} ${width}`);
      });
    });
    if (width === 390) test(`PHOTO the phone closes while it uploads, ${engine}`, async () => {
      test.setTimeout(220_000);
      await withWorld(async (world) => {
        const { door, make } = await start(world); const made = await make('Trip', [{ op: 'insert', type: 'paragraph', id: randomUUID(), text: 'We leave.' }]); const who = await phone(world); const faults: string[] = []; const check = (ok: boolean, what: string) => { console.log(`     ${ok ? 'right' : 'FAULT'} ${what}`); if (!ok) faults.push(what); };
        const draw = await who.context.newPage(); const photo = Buffer.from(await draw.evaluate(() => { const c = document.createElement('canvas'); [c.width, c.height] = [1000, 1000]; const d = c.getContext('2d')!; const dots = d.createImageData(1000, 1000); for (let at = 0; at < dots.data.length; at++) dots.data[at] = at % 4 === 3 ? 255 : Math.random() * 256; d.putImageData(dots, 0, 0); return c.toDataURL('image/png').split(',')[1]!; }), 'base64'); await draw.close(); console.log(`     the photo: ${Math.round(photo.length / 1e5) / 10} MB`);
        const open = async (rate: number) => { const page = await who.context.newPage(); await line(page, 150, rate); await page.goto(new URL(made.path, `${door.address}/`).href); await expectLive(page, 30_000); await page.getByRole('button', { name: /^Chat/ }).first().tap(); return { page, chat: page.getByTestId('chat-panel') }; };
        const post = async ({ page, chat }: any, words: string) => { const chooser = page.waitForEvent('filechooser'); await chat.getByRole('button', { name: 'Attach files' }).tap(); await (await chooser).setFiles({ name: 'coast.png', mimeType: 'image/png', buffer: photo }); await expect(chat.getByTestId('attachment-chip')).toHaveCount(1); await chat.getByRole('combobox', { name: 'Message', exact: true }).tap(); await page.keyboard.insertText(words); await chat.getByRole('button', { name: /^(Send|Comment)$/ }).last().tap(); };
        const first = await open(250_000); await post(first, 'Cut off.'); const up = first.chat.getByTestId('upload-line'); await expect(up).toContainText('Uploading photo…', { timeout: 10_000 }); const seen = new Set<string>(); for (let n = 0; n < 12; n++) { seen.add(clean(await up.innerText())); await first.page.waitForTimeout(250); } check([...seen].some((x) => /\d+\s*%/.test(x)), `the line counts: ${[...seen].join(', ')}`); await first.page.screenshot({ path: `${OUT}/photo-${engine}-up.png` }); await first.page.close({ runBeforeUnload: false });
        const second = await open(700_000); const kept = second.chat.getByTestId('saved-draft'); await kept.first().waitFor({ timeout: 15_000 }).catch(() => undefined); const says = clean((await second.chat.innerText()).replace(/\s+/g, ' ')); check(says.includes('Cut off.') && says.includes('Not sent. The photo was not saved: attach it again.'), `after the close: ${says.slice(0, 300)}`); await second.page.screenshot({ path: `${OUT}/photo-${engine}-again.png` });
        await post(second, 'Arrived.'); await expect(second.chat.getByTestId('upload-line')).toContainText('Uploading', { timeout: 10_000 });
        await second.page.waitForTimeout(3000); await second.page.evaluate(() => { const f: string[] = []; (window as any).places = f; const look = () => { const l = document.querySelector('[data-testid="upload-line"]'); if (l) { const b = l.getBoundingClientRect(), s = (l.parentElement!.closest('[data-testid]') ?? l.parentElement!).getBoundingClientRect(); const now = [b.y, b.height, s.y, s.height].map((x) => Math.round(x)).join('/'); if (f.at(-1) !== now) f.push(now); } requestAnimationFrame(look); }; look(); });
        const done = await expect(second.chat.getByTestId('upload-line')).toHaveText('Photo saved', { timeout: 80_000 }).then(() => true, () => false); check(done, 'the line says Photo saved'); const places = await second.page.evaluate(() => (window as any).places); check(places.length <= 1, `places of the line and its message: ${places.join(' > ')}`); await second.page.screenshot({ path: `${OUT}/photo-${engine}-saved.png` }); await second.page.close({ runBeforeUnload: false });
        const third = await open(0); const image = third.chat.getByTestId('comment-entry').locator('img').first(); const wide = await expect.poll(() => image.evaluate((n: HTMLImageElement) => n.naturalWidth), { timeout: 20_000 }).toBeGreaterThan(0).then(() => true, () => false); check(wide, 'the photo is there after opening again'); check((await third.chat.getByTestId('comment-entry').count()) === 1, 'one message');
        expect(faults).toEqual([]); console.log(`ok   PHOTO ${engine}`);
      });
    });
  }

test('PICK with C, then a click at once or after a move (#9192)', async () => {
  test.setTimeout(120_000);
  await withWorld(async (world) => {
    const { door } = await start(world); const who = await pairBrowser(world, 'picker'); const made = createPage(world, 'Harbor', '<style>body{margin:0;padding:32px;background:#12161c;color:#dfe6ee;font:17px/1.6 sans-serif}p{padding:18px 22px}</style><h2>Harbor plan</h2><p id="night">Closed for repair until March.</p><p id="blue" style="background:#2563eb;color:#fff">A blue card about the pier.</p>'); const faults: string[] = [];
    for (const theme of ['dark', 'light'] as const) for (const wait of [0, 60, 400]) for (const pick of ['night', 'blue']) {
      const page = await who.context.newPage(); await page.emulateMedia({ colorScheme: theme }); await page.goto(new URL((made as any).path, `${door.address}/`).href); await expectLive(page, 20_000); const target = page.frameLocator('iframe').locator(`#${pick}`); await expect(target).toBeVisible();
      const b = (await target.boundingBox())!; await page.mouse.move(b.x + 60, b.y - 4); await page.keyboard.press('c'); await page.waitForTimeout(wait); await page.mouse.move(b.x + 90, b.y + b.height / 2, { steps: 4 }); await page.mouse.down(); await page.mouse.up();
      const box = page.getByRole('dialog', { name: 'Annotate selection' }).getByRole('combobox').or(page.locator('.annotation-new [role=combobox], [data-testid=annotation-window] [role=combobox]')).first(); const opened = await expect(box).toBeFocused({ timeout: 5000 }).then(() => true, () => false); if (opened) await page.keyboard.type('Confirm the date.'); await page.waitForTimeout(300);
      if (wait === 400) await page.screenshot({ path: `${OUT}/pick-${theme}-${pick}.png` }); console.log(`     ${opened ? 'right' : 'FAULT'} ${theme} ${pick}, ${wait} ms after C: the box ${opened ? 'has the focus' : 'did not open'}`); if (!opened) faults.push(`${theme} ${pick} ${wait}`); await page.close({ runBeforeUnload: false });
    }
    expect(faults).toEqual([]); console.log('ok   PICK 12 of 12');
  });
});

/** Every typed letter is one of its own kind, so a lost, doubled or moved one has a name. */
for (const kind of ['cuts', 'cuts and an agent that deletes the line', 'ERASE an agent deletes the line, the network is fine', 'ASIDE cuts and an agent that deletes another line'] as const)
  test(`STORM ${kind}`, async () => {
    test.setTimeout(200_000);
    await withWorld(async (world) => {
      const { door, colab, make, stored } = await start(world); const contexts: import('@playwright/test').BrowserContext[] = []; for (const name of ['s1', 's2', 's3']) contexts.push((await pairBrowser(world, name)).context);
      const agent = kind !== 'cuts', aside = kind.startsWith('ASIDE'); const faults: string[] = []; const jobs: { seed: number; ms: number }[] = []; const from = Number(process.env.COLAB_SEED ?? 1); for (let n = 0; n < 15; n++) jobs.push({ seed: from + n, ms: [150, 0, 250][n % 3]! }); let done = 0;
      const lane = async (context: (typeof contexts)[number]) => {
        for (let job = jobs.shift(); job; job = jobs.shift()) {
          const { seed, ms } = job; let state = seed * 7919; const next = (below: number) => { state = (state * 1103515245 + 12345) % 2147483648; return Math.floor((state / 2147483648) * below); };
          let letter = 0x4e00; const keys = Array.from({ length: 70 }, () => (next(3) ? String.fromCodePoint(letter++) : ['Enter', 'Enter', 'Home', 'End'][next(4)]!)); const plain = kind.startsWith('ERASE'); const cuts = plain ? [] : [10 + next(8), 35 + next(10)], back = cuts.map((n) => n + 6 + next(10)), hits = plain ? [25 + next(12)] : agent ? [6 + next(4), 28 + next(5), 58 + next(4)] : [];
          const made = await make(`Storm ${seed}`, [{ op: 'insert', type: 'paragraph', id: randomUUID(), text: 'Start' }, ...(aside ? ['X', 'Y', 'Z'].map((text) => ({ op: 'insert', type: 'paragraph', id: randomUUID(), text })) : []), { op: 'insert', type: 'paragraph', id: randomUUID(), text: 'Other' }]);
          const page = await context.newPage(); page.setDefaultTimeout(10_000); const net = await line(page, ms); await page.goto(new URL(made.path, `${door.address}/`).href); await expectLive(page, 20_000); await page.locator('main [data-block-id]').first().click(); await page.keyboard.press(textEnd);
          const nowhere: string[] = []; const log: string[] = []; const gone: string[] = []; const agents: Promise<void>[] = [];
          for (const [n, key] of keys.entries()) {
            if (cuts.includes(n)) { await net.cut(); log.push('CUT'); } if (back.includes(n)) { net.back(); log.push('BACK'); }
            if (hits.includes(n)) { log.push('AGENT'); agents.push((async () => { const all = (await colab(['block', 'ls', made.pageId])).blocks as any[]; const at = await page.evaluate(() => document.activeElement?.closest<HTMLElement>('[data-block-id]')?.dataset.blockId); const words = (b: any) => (typeof b.text === 'object' ? b.text?.s : b.text) ?? ''; const one = aside ? all.find((b) => b.id !== at && ['X', 'Y', 'Z'].includes(words(b))) : all.find((b) => b.id === at) ?? all.at(-2); if (!one || all.length < 3) return; await colab(['block', 'batch', made.pageId, '--file', '-'], JSON.stringify([{ op: 'delete', id: one.id }])); gone.push((typeof one.text === 'object' ? one.text?.s : one.text) ?? ''); })().catch((e) => { log.push(`(agent: ${String(e.stderr ?? e.message).slice(0, 80)})`); })); }
            if (key.length === 1) { if (!(await page.evaluate(() => document.activeElement?.closest('[data-block-id]') !== null && (document.activeElement as HTMLElement)?.isContentEditable))) nowhere.push(key); await page.keyboard.insertText(key); } else await page.keyboard.press(key); log.push(key); await page.waitForTimeout(30);
          }
          net.back(); await Promise.all(agents); const typed = keys.filter((k) => k.length === 1); const letters = (x: string) => [...x].filter((c) => c >= '\u4e00' && c < '\u9fff');
          let texts: string[] = [], last = ''; const read = async () => { let same = 0; for (const end = Date.now() + 25_000; Date.now() < end; ) { await page.waitForTimeout(1200); texts = (await stored(made.pageId)) as string[]; const seen = await shown(page); const now = JSON.stringify([texts, seen]); const live = await page.locator('.page-connection .status-label').innerText().catch(() => ''); same = now === last && live === 'Live' ? same + 1 : 0; if (same > 0 && (same >= 3 || texts.map(clean).join('|') === seen.join('|'))) break; last = now; } };
          await read(); const drawn = await shown(page); const says = clean(await page.locator('body').innerText()).replace(/\s+/g, ' '); await page.screenshot({ path: `${OUT}/storm-${plain ? 'plain' : agent ? 'agent' : 'cut'}-${seed}.png` }); await page.reload(); await expectLive(page, 20_000); await page.waitForTimeout(700); last = ''; await read(); const after = clean(await page.locator('body').innerText());
          const live = new Set(((await colab(['block', 'ls', made.pageId])).blocks as any[]).map((b) => b.id)); for (const b of (await colab(['block', 'ls', made.pageId, '--all'])).blocks as any[]) if (!live.has(b.id)) gone.push((typeof b.text === 'object' ? b.text?.s : b.text) ?? '');
          const all = letters(texts.join('')); const lost = typed.filter((c) => !all.includes(c)); const twice = all.filter((c, i) => all.indexOf(c) !== i); const byAgent = lost.filter((c) => gone.join('').includes(c)), offered = lost.filter((c) => !byAgent.includes(c) && after.includes(c)), really = lost.filter((c) => !byAgent.includes(c) && !offered.includes(c) && !nowhere.includes(c)); const unheard = lost.filter((c) => nowhere.includes(c) && !byAgent.includes(c) && !offered.includes(c));
          const other = texts.map(clean).join('|') !== drawn.join('|'); if (really.length || unheard.length || twice.length) faults.push(`seed ${seed}`);
          console.log(`     ${really.length || unheard.length || twice.length ? 'FAULT' : 'right'} seed ${seed}, ${ms} ms: ${typed.length} typed, lost ${really.join('') || 0}, twice ${twice.join('') || 0}, in a deleted line ${byAgent.length}, offered back ${offered.length}, LOST with no line under the caret ${unheard.length}${other ? ', drawn before the reload was not what is stored' : ''}`);
          if (really.length || unheard.length || twice.length || other) { console.log(`     fault keys ${log.join(' ')}`); console.log(`     fault stored ${JSON.stringify(texts)} drawn ${JSON.stringify(drawn)} says ${says.slice(0, 500)}`); } done++; await page.close({ runBeforeUnload: false });
        }
      };
      await Promise.all(contexts.map(lane)); console.log(`${faults.length ? '     FAULT' : 'ok  '} STORM ${kind}: ${done - faults.length} of ${done}`); expect(faults).toEqual([]);
    });
  });

for (const width of [1440, 390])
  for (const plain of [true, false])
    test(`BACK the words of a deleted line at ${width}, ${plain ? 'network fine' : 'network away for a moment'}`, async () => {
      test.setTimeout(75_000);
      await withWorld(async (world) => {
        const { door, colab, make, stored } = await start(world); const { context } = await pairBrowser(world, 'person'); const id = randomUUID();
        const made = await make('Back', [{ op: 'insert', type: 'paragraph', id, text: 'My line:' }, { op: 'insert', type: 'paragraph', id: randomUUID(), text: 'Other' }]);
        const page = await context.newPage(); page.setDefaultTimeout(8000); await page.setViewportSize({ width, height: 900 }); const net = await line(page, 100); await page.goto(new URL(made.path, `${door.address}/`).href); await expectLive(page, 20_000);
        await page.locator('main [data-block-id]').first().click(); await page.keyboard.press(textEnd); await page.keyboard.type(' before the delete', { delay: 40 }); if (!plain) await net.cut();
        const gone = colab(['block', 'delete', made.pageId, id]); await page.keyboard.type(' and quite some words after it, typed without a look', { delay: 40 }); await gone; await page.waitForTimeout(1500); net.back(); await expectLive(page, 45_000); await page.waitForTimeout(3000);
        const see = async () => clean(await page.locator('main').innerText()).replace(/\s+/g, ' ').slice(0, 420); console.log(`     before the reload: ${await see()}`); await page.screenshot({ path: `${OUT}/back-${width}-${plain}-1.png` });
        const all = async () => ((await colab(['block', 'ls', made.pageId, '--all'])).blocks as any[]).map((b) => (typeof b.text === 'object' ? b.text?.s : b.text)); console.log(`     stored: ${JSON.stringify(await stored(made.pageId))}; with deleted ones ${JSON.stringify(await all())}`);
        await page.reload(); await expectLive(page, 20_000); await page.waitForTimeout(1500); console.log(`     after the reload: ${await see()}`); await page.screenshot({ path: `${OUT}/back-${width}-${plain}-2.png` });
        // As a person: the page's "More", then what it says about deleted blocks.
        await page.getByRole('button', { name: 'More', exact: true }).filter({ visible: true }).first().click(); await page.waitForTimeout(500); const menu = (await page.getByRole('menuitem').allInnerTexts()).map((x) => x.replace(/\s+/g, ' ').trim()); console.log(`     the page menu: ${menu.join(' | ')}`); await page.screenshot({ path: `${OUT}/back-${width}-${plain}-3.png` });
        const item = page.getByRole('menuitem', { name: /(removed|deleted) blocks/i }).first(); if (!(await item.count())) throw new Error('no way to the deleted blocks in the page menu'); await item.click(); await page.waitForTimeout(1200); const dialog = page.getByRole('dialog').last(); console.log(`     the dialog: ${clean(await dialog.innerText()).replace(/\s+/g, ' ').slice(0, 400)}`); await page.screenshot({ path: `${OUT}/back-${width}-${plain}-4.png` });
        await dialog.getByRole('button', { name: /put back|restore/i }).first().click(); await page.waitForTimeout(1500); const now = await stored(made.pageId); console.log(`     put back: ${JSON.stringify(now)}`); expect(now[0]).toBe('My line: before the delete and quite some words after it, typed without a look'); console.log(`ok   BACK ${width} ${plain}`);
      });
    });

/** The connection goes away N ms after the answer to the first write of a page: the lines stay on the screen and the caret stays in its line. */
test('VANISH', async () => {
  test.setTimeout(200_000);
  await withWorld(async (world) => {
    const { door, make, stored } = await start(world); const contexts: import('@playwright/test').BrowserContext[] = []; for (const name of ['v1', 'v2', 'v3']) contexts.push((await pairBrowser(world, name)).context);
    const jobs = [0, 0, 10, 10, 20, 30, 45, 60, 100, 200, 500, -1, -1, 0, 10, 20, 45, 1500]; const faults: string[] = []; let done = 0, turn = 0;
    await Promise.all(contexts.map(async (context) => { for (let after = jobs.shift(); after !== undefined; after = jobs.shift()) {
      const k = ++turn; const made = await make(`Vanish ${k}`, ['Start', 'Other'].map((text) => ({ op: 'insert', type: 'paragraph', id: randomUUID(), text }))); const page = await context.newPage(); page.setDefaultTimeout(10_000); const net = await line(page, 250); let cut = false, began = 0, cutAt = 0, answers = 0;
      const drop = () => { if (cut) return; cut = true; cutAt = Date.now(); void net.cut(); }; net.at.hear = (m) => { if (!began || !m.includes('"blocksresult"')) return; answers++; if (after! >= 0) setTimeout(drop, after); };
      await page.goto(new URL(made.path, `${door.address}/`).href); await expectLive(page, 20_000); await page.locator('main [data-block-id]').first().click(); await page.keyboard.press(textEnd);
      const typed: string[] = []; let letter = 0x4e00, least = 99, away = 0, seenCut = 0; began = Date.now(); for (let n = 0; n < 60; n++) { if (after < 0 && n === 14) drop(); const state = await page.evaluate(() => ({ lines: document.querySelectorAll('main [data-block-id]').length, caret: !!(document.activeElement as HTMLElement)?.isContentEditable && !!document.activeElement?.closest('[data-block-id]') })); if (cut) { seenCut++; least = Math.min(least, state.lines); if (!state.caret) away++; } if (n % 7 === 6) await page.keyboard.press('Enter'); else { const c = String.fromCodePoint(letter++); typed.push(c); await page.keyboard.insertText(c); } await page.waitForTimeout(30); }
      const ended = Date.now(); if (cutAt && ended - cutAt < 1200) await page.waitForTimeout(1200); net.back(); await expectLive(page, 40_000); let all = ''; const missing = () => typed.filter((c) => !all.includes(c)); for (const end = Date.now() + 20_000; Date.now() < end; ) { all = ((await stored(made.pageId)) as string[]).join(''); if (!missing().length) break; await page.waitForTimeout(500); } const late = Date.now() - ended; if (missing().length) { const drawn = (await shown(page)).join(''); await page.reload(); await expectLive(page, 20_000); await page.waitForTimeout(3000); all = ((await stored(made.pageId)) as string[]).join(''); console.log(`     missing ${missing().join('')}; on the screen before the reload ${missing().filter((c) => drawn.includes(c)).length}`); } const lost = missing(); if (lost.length || away) faults.push(`${k}`); done++;
      console.log(`     ${lost.length || away ? 'FAULT' : 'right'} cut ${after < 0 ? 'before the answer' : `${after} ms after the answer`}: ${seenCut} keys away, fewest lines ${least}, keys without a caret ${away}, letters lost ${lost.length} of ${typed.length}; ${answers} answers, cut ${cutAt ? cutAt - began : 'never'} ms after the first key, typing took ${ended - began} ms, all stored ${late} ms later`); await page.close({ runBeforeUnload: false });
    } })); console.log(`${faults.length ? '     FAULT' : 'ok  '} VANISH ${done - faults.length} of ${done}`); expect(faults).toEqual([]);
  });
});
