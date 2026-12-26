// qa-claude-2: QA-088, QA-083, QA-084, QA-085, QA-074 on published files. Local only.
import { randomUUID } from 'node:crypto';
import { expect, test, type Page } from '@playwright/test';
import { pairBrowser, restartColab, startDoor } from '../acceptance/harness/browser.js';
import { createPage, expectLive, freePort, run } from '../acceptance/harness/ask.js';
import { until } from '../acceptance/harness/process.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';
import { worker } from './worker.js';
const OUT = process.env.COLAB_781;
test.skip(!OUT, 'Set COLAB_781 to a folder');
test.afterEach(disposeActiveWorlds);
const END = process.platform === 'darwin' ? 'Meta+ArrowRight' : 'End';

async function start(world: any) {
  const door = await startDoor(world, await freePort());
  await restartColab(world, door, async () => { run(world, world.binaries.colab, ['settings', 'page-store', 'on', '--json']); });
  const colab = (args: string[], input?: string, pane?: string) => JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input, pane));
  const make = (title: string, texts: string[], pane?: string, type = 'paragraph') => {
    const made = colab(['page', 'create', '--title', title, '--no-open'], undefined, pane) as { pageId: string; path: string };
    const ids = texts.map(() => randomUUID() as string);
    colab(['block', 'batch', made.pageId, '--file', '-'], JSON.stringify(texts.map((text, n) => ({ op: 'insert', type, id: ids[n], text }))));
    return { ...made, title, ids };
  };
  const stored = (id: string) => (colab(['block', 'ls', id]).blocks as { text?: { s: string } }[]).map((x) => x.text?.s ?? '');
  const open = async (browser: any, path: string) => { const page = await browser.context.newPage(); await page.goto(new URL(path, `${door.address}/`).href); await expectLive(page); return page as Page; };
  return { door, colab, make, stored, open };
}
const shown = (page: Page) => page.locator('[data-block-id]').evaluateAll((all) => all.map((n) => (n as HTMLElement).innerText.replace(/[\u200b\ufeff]/g, '').replace(/\n$/, '')));

test('QA-088 this Colab with this Remote', async () => {
  test.setTimeout(150_000);
  await withWorld(async (world) => {
    for (const b of ['tmt', 'remote', 'colab'] as const) console.log(`     ${run(world, world.binaries[b], ['--version']).trim().split('\n')[0]}`);
    const { door, make } = await start(world);
    const agent = await worker(world, 'maker');
    const blocks = make('Blocks', ['Body of Blocks'], agent.pane), plain = make('Plain', ['Body of Plain']);
    const html = { title: 'Html', ...createPage(world, 'Html', '<p id="b">Body of Html</p>', agent.pane) };
    agent.say('/busy 600'); await until(() => agent.state() === 'working', 'the agent works');
    const browser = await pairBrowser(world, 'person', { talk: true }); const errors: string[] = []; const faults: string[] = [];
    const page = await browser.context.newPage();
    page.on('console', (m: any) => { if (m.type() === 'error') errors.push(m.text().slice(0, 240)); }); page.on('pageerror', (e: any) => errors.push(`pageerror ${e.message.slice(0, 240)}`));
    const all = [blocks, html, plain];
    const see = async (what: string, one: { title: string }) => {
      const words = `Body of ${one.title}`;
      const there = async () => { for (const f of page.frames()) if (await f.getByText(words, { exact: true }).first().isVisible().catch(() => false)) return true; return false; };
      try { await expect.poll(there, { timeout: 12_000 }).toBe(true); await expectLive(page, 8000); console.log(`     opens and is Live: ${what}`); }
      catch { faults.push(`${what}: ${(await page.locator('main').innerText().catch(() => 'nothing')).replace(/\s+/g, ' ').slice(0, 240)}`); console.log(`     fault ${faults.at(-1)}`); }
    };
    for (const one of all) { const url = new URL(one.path, `${door.address}/`); url.searchParams.set('tabs', ['-', ...all.filter((o) => o !== one).map((o) => o.pageId)].join(',')); await page.goto(url.href); await see(`${one.title}, from its address`, one); }
    for (const one of [blocks, html, plain, html, blocks]) { await page.locator(`[data-document-tab="${one.pageId}"]`).click({ timeout: 8000 }).catch(() => faults.push(`no tab of ${one.title}`)); await see(`${one.title}, by its tab`, one); }
    const works = page.locator('.tmt-ui-shell-open:visible .tmt-ui-busy-mark');
    const mark = await expect(works.first()).toBeVisible({ timeout: 65_000 }).then(() => true, () => false); console.log(`     the working mark in the pill: ${mark}`); if (!mark) faults.push('no working mark within 65 s');
    await page.screenshot({ path: `${OUT}/qa088.png` });
    await page.goto(new URL('/colab/', door.address).href); const row = page.getByText('Blocks', { exact: true }).first();
    const work = await expect(row).toBeVisible({ timeout: 12_000 }).then(() => true, () => false); await page.screenshot({ path: `${OUT}/qa088-work.png` }); console.log(`     Work lists the pages: ${work}`); if (!work) faults.push(`Work: ${(await page.locator('body').innerText({ timeout: 2000 }).catch(() => 'nothing')).slice(0, 200)}`);
    console.log(`     console errors ${errors.length}: ${[...new Set(errors)].slice(0, 5).join(' ¦ ')}`);
    expect(faults).toEqual([]); console.log('ok   QA-088 in this pair');
  });
});

for (const lag of [50, 100, 400])
  test(`QA-084 lines without a pause, ${lag} ms each way`, async () => {
    test.setTimeout(150_000);
    await withWorld(async (world) => {
      const { door, make, stored } = await start(world); const browser = await pairBrowser(world, 'slow'); const faults: string[] = [];
      for (let round = 1; round <= 3; round++) {
        const made = make(`Slow ${round}`, ['Start', 'Other']); const page = await browser.context.newPage();
        await page.routeWebSocket(/\/sync/, (ws) => { const server = ws.connectToServer(); ws.onMessage((m) => void setTimeout(() => server.send(m), lag)); server.onMessage((m) => void setTimeout(() => ws.send(m), lag)); });
        await page.goto(new URL(made.path, `${door.address}/`).href); await expectLive(page, 20_000);
        const first = page.locator(`[data-block-id="${made.ids[0]}"]`), k = page.keyboard;
        const same = async (what: string, want: string[]) => { await page.waitForTimeout(1500 + 6 * lag); const since = Date.now(), trim = (x: string[]) => JSON.stringify(x.map((y) => y.trimEnd())); let got = { stored: stored(made.pageId) as string[], shown: await shown(page) }; const early = got; while (Date.now() - since < 25_000 && (JSON.stringify(got.stored) !== JSON.stringify(want) || trim(got.shown) !== trim(want))) { await page.waitForTimeout(500); got = { stored: stored(made.pageId) as string[], shown: await shown(page) }; } if (early !== got) console.log(`     round ${round}, ${what}: not saved ${1500 + 6 * lag} ms after the last key, looked for ${Date.now() - since} ms more; first ${JSON.stringify(early.stored)}`); if (JSON.stringify(got.stored) !== JSON.stringify(want) || JSON.stringify(got.shown.map((x) => x.trimEnd())) !== JSON.stringify(want.map((x) => x.trimEnd()))) { faults.push(`round ${round}, ${what}: ${JSON.stringify(got)}`); console.log(`     fault ${faults.at(-1)}`); return false; } return true; };
        await first.click(); await k.press(END); await k.type(' four five', { delay: 30 }); await page.waitForTimeout(330);
        const go = { delay: 25 }; await k.press('Enter'); await k.press('Enter'); await k.type('delta', go); await k.press('Enter'); await k.type('epsilon six', go); await k.press('Enter'); await k.type('zeta', go);
        const lines = ['Start four five', '', 'delta', 'epsilon six', 'zeta', 'Other'];
        if (!(await same('step 2', lines))) { await page.close(); continue; }
        await k.press('Enter'); await k.press('Backspace'); await k.type(' eta', go); lines[4] = 'zeta eta';
        if (!(await same('step 3, Enter and at once Backspace', lines))) { await page.close(); continue; }
        await k.type(' theta', go); await k.press('Enter'); await k.type('iota', go); await page.getByText('Other', { exact: true }).click(); lines[4] = 'zeta eta theta'; lines.splice(5, 0, 'iota');
        await same('step 4, a click in another block at once', lines);
        await page.unrouteAll({ behavior: 'ignoreErrors' }); await page.reload(); await expectLive(page, 20_000); await same('after a reload', lines); await page.close();
      }
      expect(faults).toEqual([]); console.log(`ok   QA-084 at ${lag} ms each way: 3 of 3`);
    });
  });

test('QA-085 lines in code, a diagram and a paragraph', async () => {
  test.setTimeout(150_000);
  await withWorld(async (world) => {
    const { colab, make, stored, open } = await start(world); const browser = await pairBrowser(world, 'lines'); const faults: string[] = [];
    const check = (what: string, got: unknown, want: unknown) => { if (JSON.stringify(got) === JSON.stringify(want)) console.log(`     right: ${what}`); else { faults.push(`${what}: ${JSON.stringify(got)} instead of ${JSON.stringify(want)}`); console.log(`     fault ${faults.at(-1)}`); } };
    const made = make('Code', ['first line'], undefined, 'code'); const page = await open(browser, made.path); const k = page.keyboard;
    const code = page.locator(`[data-block-id="${made.ids[0]}"]`); await code.getByText('first line').click({ timeout: 10_000 }); await expect(code.locator('[contenteditable="true"]')).toBeFocused(); await k.press('ControlOrMeta+a'); await k.press('Backspace');
    await k.type('first', { delay: 25 }); await k.press('Enter'); await k.press('Enter'); await k.type('third', { delay: 25 }); await k.press('Enter'); await k.type('four', { delay: 25 }); await page.waitForTimeout(2000); await k.type('th', { delay: 25 });
    await page.waitForTimeout(1200); check('typing on after a rest', stored(made.pageId)[0], 'first\n\nthird\nfourth');
    await k.press('ArrowUp'); await k.press('ArrowUp'); await k.type('tw', { delay: 25 }); await page.waitForTimeout(800);
    const base = stored(made.pageId)[0]!; colab(['block', 'batch', made.pageId, '--file', '-'], JSON.stringify([{ op: 'text', id: made.ids[0], base, set: base.replace('first', 'first and more words') }]));
    await expect(code).toContainText('and more words'); await k.type('o'); await page.waitForTimeout(1200); check('an agent adds words above, then a letter', stored(made.pageId)[0], 'first and more words\ntwo\nthird\nfourth');
    const para = make('Para', ['', 'above', '']); const two = await open(browser, para.path); const j = two.keyboard;
    await two.locator(`[data-block-id="${para.ids[0]}"]`).click(); await j.type('one'); await j.press('Shift+Enter'); await j.type('two'); await j.press('Enter'); await j.type('three'); await two.waitForTimeout(1200);
    check('Shift+Enter and Enter', stored(para.pageId), ['one\ntwo', 'three', 'above', '']);
    await two.locator(`[data-block-id="${para.ids[2]}"]`).click(); await j.press('Shift+Enter'); await j.type('x'); await j.press('ArrowLeft'); await j.press('Backspace'); await two.waitForTimeout(1200);
    check('Backspace after a line break', stored(para.pageId), ['one\ntwo', 'three', 'above', 'x']);
    expect(faults).toEqual([]); console.log('ok   QA-085');
  });
});

test('QA-083 words after a link', async () => {
  test.setTimeout(150_000);
  await withWorld(async (world) => {
    const { colab, make, open } = await start(world); const browser = await pairBrowser(world, 'links'); const faults: string[] = [];
    const made = make('Links', ['See the site', 'Paste here']); const page = await open(browser, made.path); const k = page.keyboard;
    const one = page.locator(`[data-block-id="${made.ids[0]}"]`), two = page.locator(`[data-block-id="${made.ids[1]}"]`);
    await one.click(); await k.press(END); for (let n = 0; n < 4; n++) await k.press('Shift+ArrowLeft');
    const paste = (block: any, text: string) => block.locator('[contenteditable="true"]').first().evaluate((node: Element, value: string) => { const data = new DataTransfer(); data.setData('text/plain', value); node.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true })); }, text);
    await paste(one, 'https://example.com/'); await page.waitForTimeout(800);
    await two.click(); await one.click({ position: { x: 5, y: 5 } }); await k.press(END); await k.type(' and more', { delay: 30 }); await page.waitForTimeout(600);
    const links = async () => { const l = (colab(['block', 'ls', made.pageId]).blocks as any[]).flatMap((x) => (x.text?.m ?? x.text?.marks ?? x.marks ?? []).filter((m: any) => JSON.stringify(m).includes('link')).map((m: any) => [...x.text.s].slice(m.from ?? m[0], m.to ?? m[1]).join(''))); return l; }; console.log(`     raw ${JSON.stringify(colab(['block', 'ls', made.pageId]).blocks).slice(0, 500)}`); let got = await links(); console.log(`     links after typing at the end: ${JSON.stringify(got)}`); if (JSON.stringify(got) !== '["site"]') faults.push(`QA-083 step 1: ${JSON.stringify(got)}`);
    const cdp = await page.context().newCDPSession(page); await one.click({ position: { x: 5, y: 5 } }); await k.press(END); await cdp.send('Input.imeSetComposition', { text: 'ㄓㄨ', selectionStart: 2, selectionEnd: 2 }); const drawn = await one.locator('[contenteditable="true"]').evaluate((root) => { const w = document.createTreeWalker(root, NodeFilter.SHOW_TEXT); const out: string[] = []; for (let n = w.nextNode(); n; n = w.nextNode()) if (n.parentElement!.closest('a, [style*="underline"]')) out.push(n.textContent!); return out.join('|'); }); console.log(`     drawn as a link while composing: ${drawn}`); if (/[ㄅ-ㄩ]/.test(drawn)) faults.push(`QA-083 composing: ${drawn}`); await cdp.send('Input.insertText', { text: '注' }); await page.waitForTimeout(500);
    await two.click(); await k.press(END); await k.type(' '); await paste(two, 'https://example.org/x'); await k.type(' word', { delay: 30 }); await page.waitForTimeout(800);
    got = await links(); console.log(`     links after a pasted address and a word: ${JSON.stringify(got)}`); if (JSON.stringify(got) !== '["site","https://example.org/x"]') faults.push(`QA-083 step 3: ${JSON.stringify(got)}`);
    await page.reload(); await expectLive(page); if (JSON.stringify(await links()) !== JSON.stringify(got)) faults.push('QA-083: a reload shows other links');
    console.log(`     QA-083 faults: ${faults.length}`); await page.close();
    expect(faults).toEqual([]); console.log('ok   QA-083');
  });
});

test('caret after Enter and Backspace, a word, a rest, a word', async () => {
  test.setTimeout(100_000);
  await withWorld(async (world) => {
    const { make, stored, door } = await start(world); const browser = await pairBrowser(world, 'join');
    for (const lag of [0, 50]) for (const gap of [0, 150]) for (const rest of [2000]) {
      const made = make(`Join ${lag} ${gap} ${rest}`, ['zeta', 'Other']); const page = await browser.context.newPage();
      await page.routeWebSocket(/\/sync/, (ws) => { const server = ws.connectToServer(); if (!lag) return; ws.onMessage((m) => void setTimeout(() => server.send(m), lag)); server.onMessage((m) => void setTimeout(() => ws.send(m), lag)); });
      await page.goto(new URL(made.path, `${door.address}/`).href); await expectLive(page, 20_000); const k = page.keyboard;
      await page.locator(`[data-block-id="${made.ids[0]}"]`).click(); await k.press(END); await page.waitForTimeout(300);
      await k.press('Enter'); await page.waitForTimeout(gap); await k.press('Backspace'); await page.waitForTimeout(gap ? 20 : 0); await k.type(' eta', { delay: 25 }); await page.waitForTimeout(rest); await k.type(' theta', { delay: 25 }); await page.waitForTimeout(1500);
      const got = stored(made.pageId).join(' / '); console.log(`     join: ${lag} ms each way, ${gap} ms before Backspace, rest ${rest}: ${got === 'zeta eta theta / Other' ? 'right' : `WRONG ${got}`}`); await page.close();
    }
  });
});

test('QA-087 marks stay on a slow line, and keys that waited act at the caret', async () => {
  test.setTimeout(150_000);
  await withWorld(async (world) => {
    const { colab, make, stored, door } = await start(world); const browser = await pairBrowser(world, 'fast'); const faults: string[] = []; const k = (p: Page) => p.keyboard;
    for (const lag of [60, 200]) for (let round = 1; round <= 3; round++) {
      const made = make(`Marks ${lag} ${round}`, ['strong plain words']); const page = await browser.context.newPage();
      await page.routeWebSocket(/\/sync/, (ws) => { const server = ws.connectToServer(); ws.onMessage((m) => void setTimeout(() => server.send(m), lag)); server.onMessage((m) => void setTimeout(() => ws.send(m), lag)); });
      await page.goto(new URL(made.path, `${door.address}/`).href); await expectLive(page, 20_000);
      const block = page.locator(`[data-block-id="${made.ids[0]}"]`), editor = block.locator('[contenteditable="true"]');
      await block.click(); await k(page).press('Home'); for (let n = 0; n < 6; n++) await k(page).press('Shift+ArrowRight'); await k(page).press('ControlOrMeta+b'); await page.waitForTimeout(900 + 4 * lag);
      const bold = () => editor.evaluate((root) => { const w = document.createTreeWalker(root, NodeFilter.SHOW_TEXT); let out = ''; for (let n = w.nextNode(); n; n = w.nextNode()) if (Number(getComputedStyle(n.parentElement!).fontWeight) >= 600) out += n.textContent; return out; });
      const before = await bold(); if (before !== 'strong') { faults.push(`${lag} ms, round ${round}: my own set-up, bold is "${before}"`); await page.close(); continue; }
      await editor.evaluate((root) => { const seen: string[] = []; (window as any).seen = seen; const look = () => { const w = document.createTreeWalker(root, NodeFilter.SHOW_TEXT); let out = ''; for (let n = w.nextNode(); n; n = w.nextNode()) if (Number(getComputedStyle(n.parentElement!).fontWeight) >= 600) out += n.textContent; if (seen.at(-1) !== out) seen.push(out); requestAnimationFrame(look); }; look(); });
      await k(page).press(END); for (let n = 0; n < 5; n++) await k(page).press('Shift+ArrowLeft'); await k(page).press('ControlOrMeta+b'); await k(page).press(END); await k(page).type(' and more words here', { delay: 40 }); await page.waitForTimeout(900 + 4 * lag);
      const seen: string[] = await page.evaluate(() => (window as any).seen); const lost = seen.filter((x) => !x.startsWith('strong')); if (lost.length) faults.push(`${lag} ms, round ${round}: bold went away: ${JSON.stringify(seen)}`); if (round === 1) console.log(`     ${lag} ms: what was bold, in order: ${JSON.stringify(seen).slice(0, 300)}`);
      if (stored(made.pageId)[0] !== 'strong plain words and more words here') faults.push(`${lag} ms, round ${round}: stored ${stored(made.pageId)[0]}`); await page.close();
    }
    for (let round = 1; round <= 3; round++) for (const keys of [['End', 'Backspace', 'Backspace'], ['End', 'ArrowLeft', 'Backspace']]) {
      const made = make(`Keys ${round}`, ['abcdef']); const head = colab(['block', 'insert', made.pageId, '--type', 'heading', '--text', 'Head', '--first']); void head;
      const page = await browser.context.newPage(); await page.goto(new URL(made.path, `${door.address}/`).href); await expectLive(page);
      await page.locator(`[data-block-id="${made.ids[0]}"]`).click({ position: { x: 2, y: 8 } }); await k(page).press('Home'); await page.waitForTimeout(400);
      await page.evaluate(() => { setTimeout(() => { const t = performance.now() + 400; while (performance.now() < t); }, 0); }); const cdp = await page.context().newCDPSession(page); const code: Record<string, number> = { End: 35, Backspace: 8, ArrowLeft: 37 }; await Promise.all(keys.flatMap((key) => (['rawKeyDown', 'keyUp'] as const).map((type) => cdp.send('Input.dispatchKeyEvent', { type, key, code: key, windowsVirtualKeyCode: code[key], ...(type === 'rawKeyDown' ? { commands: [{ End: 'moveToEndOfLine', Backspace: 'deleteBackward', ArrowLeft: 'moveLeft' }[key]!] } : {}) })))); await page.waitForTimeout(1300);
      const want = JSON.stringify(['Head', keys[1] === 'ArrowLeft' ? 'abcdf' : 'abcd']), got = JSON.stringify(stored(made.pageId)); if (got !== want) faults.push(`round ${round}, ${keys.join(' ')}: ${got} instead of ${want}`); await page.close();
    }
    for (const f of faults) console.log(`     fault ${f}`); expect(faults).toEqual([]); console.log('ok   QA-087');
  });
});

test('QA-074 tabs while text is stored', async () => {
  test.setTimeout(170_000);
  await withWorld(async (world) => {
    const { door, make } = await start(world); const browser = await pairBrowser(world, 'tabs'); const faults: string[] = [];
    // QA-074
    const [A, B, C] = ['A', 'B', 'C'].map((t) => make(`Tab ${t}`, [`Body of ${t}`])) as [any, any, any];
    for (const how of ['drag', 'double', 'two'] as const) for (const slow of ['write 50', 'write 150', 'page 150']) for (let round = 1; round <= 2; round++) {
      const p = await browser.context.newPage(); await p.setViewportSize({ width: 1440, height: 900 }); const asked: string[] = []; p.on('dialog', (d: any) => { asked.push(d.message()); void d.accept(); });
      await p.addInitScript(() => { const put = IDBObjectStore.prototype.put; const w = window as any; IDBObjectStore.prototype.put = function (this: IDBObjectStore, ...a: any[]) { const until = performance.now() + (w.slow ?? 0); if (w.block) while (performance.now() < until); const made = put.apply(this, a as any); if (!w.block && w.slow) { const more = () => { if (performance.now() < until) this.count().onsuccess = more; }; more(); } return made; } as any; });
      const url = new URL(A.path, `${door.address}/`); url.searchParams.set('tabs', `-,${B.pageId},${C.pageId}`); await p.goto(url.href); await expectLive(p);
      const tab = (o: any) => p.locator(`[data-document-tab="${o.pageId}"]`); const x = async () => Promise.all([A, B, C].map(async (o) => { const b = (await tab(o).boundingBox())!; return `${b.x.toFixed(1)}+${b.width.toFixed(1)}`; }));
      await p.evaluate(([ms, block]) => { (window as any).slow = ms; (window as any).block = block; }, [Number(slow.split(' ')[1]), slow.startsWith('page')] as const); const before = await p.evaluate(() => history.length);
      await p.locator(`[data-block-id="${A.ids[0]}"]`).click(); await p.keyboard.press(END); await p.keyboard.type(` ${how}`);
      const b = (await tab(B).boundingBox())!, c = (await tab(C).boundingBox())!;
      if (how === 'drag') { await p.mouse.move(b.x + 40, b.y + 10); await p.mouse.down(); await p.mouse.move(c.x + c.width - 10, c.y + 10, { steps: 6 }); await p.mouse.up(); }
      else if (how === 'double') await tab(B).dblclick(); else { const cdp = await p.context().newCDPSession(p); const at2 = [b, c].flatMap((q) => (['mousePressed', 'mouseReleased'] as const).map((type) => ({ type, x: q.x + 40, y: q.y + 10, button: 'left' as const, clickCount: 1 }))); await Promise.all(at2.map((e) => cdp.send('Input.dispatchMouseEvent', e))); }
      const at = await x(); const to = how === 'two' ? 'C' : 'B'; const came = await expect(p.getByText(`Body of ${to}`, { exact: true })).toBeVisible({ timeout: 6_000 }).then(() => true, () => false); if (!came) { console.log(`     QA-074 ${how}, ${slow}, round ${round}: asked ${asked.length} ${asked[0] ?? ''}; FAULT ${to} is not opened; order ${(await p.locator('[data-document-tab]').evaluateAll((all) => all.map((n) => (n as HTMLElement).title))).join(', ')}`); faults.push(`${how} ${slow}`); await p.close(); continue; } await expectLive(p); await p.waitForTimeout(700); const after = await x(); const grew = (await p.evaluate(() => history.length)) - before;
      const order = await p.locator('[data-document-tab]').evaluateAll((all) => all.map((n) => (n as HTMLElement).title)); await p.goBack(); await p.waitForTimeout(900); const back = await p.getByText(`Body of A`, { exact: false }).first().innerText({ timeout: 4000 }).catch(() => 'NOT A');
      console.log(`     QA-074 ${how}, ${slow}, round ${round}: asked ${asked.length} ${asked[0] ?? ''}; order ${order.join(', ')}; history +${grew}; after Back: ${back}; tabs ${at.join(' ') === after.join(' ') ? 'stay' : `move ${at.join(' ')} > ${after.join(' ')}`}`);
      if (asked.length || grew !== 1 || !back.includes(how) || at.join() !== after.join() || order.join() !== (how === 'drag' ? 'Tab A,Tab C,Tab B' : 'Tab A,Tab B,Tab C')) faults.push(`QA-074 ${how}`); await p.close();
    }
    expect(faults).toEqual([]); console.log('ok   QA-074');
  });
});
