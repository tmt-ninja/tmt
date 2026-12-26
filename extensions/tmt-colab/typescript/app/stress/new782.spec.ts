// qa-claude-2: #9150 (QA-068), QA-086 (#9312), QA-081 (#9297) on published files. Local only.
import { randomUUID } from 'node:crypto';
import { expect, test, type Page } from '@playwright/test';
import { pairBrowser, restartColab, startDoor } from '../acceptance/harness/browser.js';
import { expectLive, freePort, run } from '../acceptance/harness/ask.js';
import { until } from '../acceptance/harness/process.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';
import { worker } from './worker.js';
const OUT = process.env.COLAB_782;
test.skip(!OUT, 'Set COLAB_782 to a folder');
test.afterEach(disposeActiveWorlds);
const END = process.platform === 'darwin' ? 'Meta+ArrowRight' : 'End', HOME = process.platform === 'darwin' ? 'Meta+ArrowLeft' : 'Home';
async function start(world: any) {
  const door = await startDoor(world, await freePort());
  await restartColab(world, door, async () => { run(world, world.binaries.colab, ['settings', 'page-store', 'on', '--json']); });
  const colab = (args: string[], input?: string, pane?: string) => JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input, pane));
  return { door, colab };
}

for (const [width, scheme] of [[1440, 'light'], [390, 'dark']] as const)
  test(`QA-068 mockup, question and rings at ${width} ${scheme}`, async () => {
    test.setTimeout(150_000);
    await withWorld(async (world) => {
      const { door, colab } = await start(world); const agent = await world.startAgent('maker'), busy = await worker(world, 'busy'); const faults: string[] = [];
      const note = (ok: boolean, what: string) => { console.log(`     ${ok ? 'right' : 'FAULT'}: ${what}`); if (!ok) faults.push(what); };
      const made = colab(['page', 'create', '--title', 'Choices', '--no-open'], undefined, agent.pane); const [intro, mock, ask] = [randomUUID(), randomUUID(), randomUUID()];
      const long = 'A long screen title that has to wrap in a narrow column, surely';
      const screen = (name: string, bg: string) => `<main style="padding:24px;background:${bg};min-height:300px"><h1>${name}</h1><p>Words of ${name}</p></main>`;
      colab(['block', 'batch', made.pageId, '--file', '-'], JSON.stringify([
        { op: 'insert', type: 'paragraph', id: intro, text: 'Look at these screens.' },
        { op: 'insert', type: 'mockup', id: mock, props: { screens: [{ markup: screen('First', '#dfe8dc'), label: 'Start' }, { markup: screen('Second', '#e8dcdc'), label: long }, { markup: screen('Third', '#dcdfe8') }] } },
        { op: 'insert', type: 'question', id: ask, text: 'Which one first?', props: { kind: 'single', choices: ['Table', 'Picture', 'List'], description: 'It decides the order.' } }]), agent.pane);
      const browser = await pairBrowser(world, 'chooser', { talk: true }); const page: Page = await browser.context.newPage();
      page.setDefaultTimeout(10_000); await page.setViewportSize({ width, height: 900 }); await page.emulateMedia({ colorScheme: scheme });
      const step = async (what: string, act: () => Promise<void>) => { try { await act(); } catch (e) { note(false, `${what} stopped: ${String((e as Error).message).replace(/\s+/g, ' ').slice(0, 260)}`); await page.screenshot({ path: `${OUT}/068-stop-${what}-${width}.png` }).catch(() => undefined); } };
      await page.addInitScript((s) => { localStorage.setItem('tmt-ui-theme', s); (window as any).rings = []; const look = () => { for (const n of document.querySelectorAll('.tmt-ui-busy-steps, .tmt-ui-busy-mark')) if ((n as HTMLElement).offsetWidth) { const c = getComputedStyle(n, '::before'); const at = n.closest('.tmt-block-mockup-loading') ? 'mockup' : n.closest('.tmt-ui-shell-open') ? 'pill' : 'page'; const line = `${at} ${c.animationTimingFunction} ${c.animationName}`; if (c.content === 'none') { if (!(window as any).old) (window as any).old = n.parentElement?.className; continue; } if (!(window as any).rings.includes(line)) (window as any).rings.push(line); } requestAnimationFrame(look); }; look(); }, scheme);
      await page.route(/\/(runtime|assets|x\/colab)\//, async (route) => { await new Promise((r) => setTimeout(r, 250)); await route.continue().catch(() => undefined); });
      await page.goto(new URL(made.path, `${door.address}/`).href); await page.waitForTimeout(500); await page.screenshot({ path: `${OUT}/068-opening-${width}.png` }); await expectLive(page, 40_000); await page.unrouteAll({ behavior: 'ignoreErrors' });
      const first: string[] = await page.evaluate(() => (window as any).rings); console.log(`     rings seen while the page opened: ${first.join(' ¦ ')}`); note(first.length > 0 && first.every((x) => x.includes('steps')), 'every ring of the opening goes in steps');
      await step('mockup', async () => {
      const m = page.locator(`[data-block-id="${mock}"]`), well = m.locator('.tmt-block-mockup-well'); await m.scrollIntoViewIfNeeded();
      const words = (name: string) => m.frameLocator('iframe:visible').getByText(`Words of ${name}`); await expect(words('First')).toBeVisible({ timeout: 20_000 });
      const alone = async (n: number) => (await m.locator('[data-screen]').evaluateAll((all) => all.filter((x) => { const b = x.getBoundingClientRect(); return b.width > 0 && b.height > 0 && getComputedStyle(x).visibility !== 'hidden'; }).map((x) => x.getAttribute('data-screen')))).join() === String(n);
      const fills = () => well.evaluate((w) => { const s = [...w.querySelectorAll<HTMLElement>('[data-screen]')].find((x) => x.offsetWidth)!; const c = getComputedStyle(w); return Math.round(w.clientWidth - parseFloat(c.paddingLeft) - parseFloat(c.paddingRight) - s.offsetWidth); });
      const main = () => m.frameLocator('iframe:visible').locator('main').evaluate((n) => Math.round(n.getBoundingClientRect().width)); const w1 = await main(); note(await alone(0), 'only the first screen is in sight'); note(Math.abs(await fills()) <= 1, `it fills the width (rest ${await fills()} px)`); await m.screenshot({ path: `${OUT}/068-mockup-1-${width}.png` });
      await m.getByRole('button', { name: 'Next screen' }).click(); await expect(words('Second')).toBeVisible({ timeout: 15_000 }); note(await alone(1), 'forward: only the second');
      const name = m.locator('button.tmt-block-mockup-name'); if (await name.count()) { await name.click(); note(await name.getAttribute('aria-expanded') === 'true', 'the long name opens'); } else note(width > 390, 'no button for the long name'); await m.screenshot({ path: `${OUT}/068-mockup-2-${width}.png` });
      await m.getByRole('button', { name: /full/i }).first().click(); await page.waitForTimeout(700); await page.screenshot({ path: `${OUT}/068-full-${width}.png` }); const full = page.getByRole('dialog').or(page.locator('[aria-modal="true"]')).first(); note(await full.isVisible().catch(() => false), 'the second screen opens at full size'); await page.keyboard.press('Escape'); await page.waitForTimeout(500); note(await alone(1), 'and closes to the second');
      await m.getByRole('button', { name: 'Next screen' }).click(); await expect(words('Third')).toBeVisible({ timeout: 15_000 }); note(await m.getByRole('button', { name: 'Next screen' }).isDisabled(), 'the last one has no next'); await m.getByRole('button', { name: 'Previous screen' }).click(); await m.getByRole('button', { name: 'Previous screen' }).click(); await expect(words('First')).toBeVisible(); note(await alone(0), 'back to the first'); await page.waitForTimeout(600); const w2 = await main(); await page.reload(); await expectLive(page, 30_000); await m.scrollIntoViewIfNeeded(); await expect(words('First')).toBeVisible({ timeout: 20_000 }); await page.waitForTimeout(600); const p1 = await main(); await m.getByRole('button', { name: 'Next screen' }).click(); await expect(words('Second')).toBeVisible({ timeout: 15_000 }); await m.getByRole('button', { name: 'Previous screen' }).click(); await expect(words('First')).toBeVisible(); await page.waitForTimeout(600); const p2 = await main(); await m.getByRole('button', { name: /full/i }).first().click(); await page.waitForTimeout(700); await page.keyboard.press('Escape'); await page.waitForTimeout(600); console.log(`     first screen after a reload: ${p1}, after next and back ${p2}, after full screen ${await main()} px`); note(w1 === w2, `the first screen has its size as before (${w1} px, then ${w2} px)`); await m.screenshot({ path: `${OUT}/068-mockup-1-again-${width}.png` });
      });
      if (width === 390) await step('fold by touch', async () => {
        const card = page.locator(`[data-block-id="${ask}"]`); await card.scrollIntoViewIfNeeded(); const cdp = await page.context().newCDPSession(page); await cdp.send('Emulation.setTouchEmulationEnabled', { enabled: true });
        const fold = card.locator('.tmt-block-question-fold'); const tap = async (x: number, y: number) => { await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x, y }] }); await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] }); await page.waitForTimeout(500); };
        for (const first of ['nothing tapped before', 'the card tapped before']) {
          if (first.startsWith('the card')) { const h = (await card.locator('h3').first().boundingBox())!; await tap(h.x + 20, h.y + h.height / 2); }
          for (const want of ['false', 'true']) {
            const b = (await fold.boundingBox())!; const over = await page.evaluate(([x, y]) => { const n = document.elementFromPoint(x!, y!); return `${n?.closest('button')?.className ?? n?.className} "${n?.closest('button')?.getAttribute('aria-label') ?? ''}"`; }, [b.x + b.width / 2, b.y + b.height / 2]);
            await tap(b.x + b.width / 2, b.y + b.height / 2); const now = await fold.getAttribute('aria-expanded'); note(now === want, `touch on the fold button (${b.width}x${b.height}), ${first}: expanded ${now}, wanted ${want}; under the finger: ${over}`); await page.screenshot({ path: `${OUT}/068-fold-${want}-${width}.png` });
          }
        }
        if ((await fold.getAttribute('aria-expanded')) === 'false') await fold.press('Enter'); await cdp.send('Emulation.setTouchEmulationEnabled', { enabled: false });
      });
      await step('question', async () => {
      const card = page.locator(`[data-block-id="${ask}"]`); await card.scrollIntoViewIfNeeded(); await card.getByRole('radio', { name: 'Table' }).check(); await card.getByRole('button', { name: 'Discuss Picture' }).click();
      const panel = card.locator('.question-discuss-panel'), input = panel.getByRole('combobox', { name: 'Message' }); await input.click(); await page.keyboard.type('Will this fit on a phone?', { delay: 15 });
      const [listBox, panelBox] = [await card.locator('.tmt-ui-choices').first().boundingBox(), await panel.boundingBox()]; note(panelBox!.y >= listBox!.y + listBox!.height - 1, `the discussion stands below the list (${Math.round(panelBox!.y - listBox!.y - listBox!.height)} px)`); await card.screenshot({ path: `${OUT}/068-question-${width}.png` });
      await card.getByRole('button', { name: /^Collapse / }).press('Enter'); await expect(input).toBeHidden(); await card.getByRole('button', { name: /^Expand / }).press('Enter'); note((await input.innerText()).includes('Will this fit on a phone?') && await card.getByRole('radio', { name: 'Table' }).isChecked(), 'draft and choice survive folding');
      const had = agent.received().length; await input.click(); await page.keyboard.press('Enter'); await until(() => agent.received().length > had, 'the agent gets the discussion', 20_000);
      const got = agent.received().at(-1)!.message as string; note(got.includes('Will this fit on a phone?') && /Picture/.test(got), 'the agent has the question with the second option'); note(await card.getByRole('radio', { name: 'Table' }).isChecked(), 'the first stays selected');
      await expect(panel).toContainText('ask-reply', { timeout: 20_000 }); note(colab(['question', 'ls', made.pageId]).questions[0]?.answer === undefined, 'no answer is recorded yet'); await card.screenshot({ path: `${OUT}/068-discussed-${width}.png` });
      await card.getByRole('button', { name: 'Use in draft' }).first().click(); note(await card.getByRole('radio', { name: 'Picture' }).isChecked(), 'Use in draft changes the choice'); await card.getByRole('button', { name: /^Send( answer)?$/ }).last().click();
      await expect.poll(() => colab(['question', 'ls', made.pageId]).questions[0]?.answer, { timeout: 15_000 }).toBe('Picture'); await page.reload(); await expectLive(page, 30_000); const done = card.locator('.tmt-block-question-answered').first(); await expect(done).toContainText('Picture'); await done.click(); await page.waitForTimeout(400); const more = card.getByRole('button', { name: 'Discuss', exact: true }); if (await more.count()) await more.click(); await page.waitForTimeout(800); note((await card.innerText()).includes('Will this fit on a phone?'), 'after a reload the answer opens with its discussion'); await card.screenshot({ path: `${OUT}/068-answered-${width}.png` });
      });
      await step('pill', async () => {
      const other = colab(['page', 'create', '--title', 'Busy', '--no-open'], undefined, busy.pane); colab(['block', 'insert', other.pageId, '--type', 'paragraph', '--text', 'Busy words'], undefined, busy.pane);
      busy.say('/busy 100'); await until(() => busy.state() === 'working', 'the agent works'); await page.waitForTimeout(300); await page.goto(new URL(other.path, `${door.address}/`).href); await expectLive(page, 30_000); await expect(page.locator('.tmt-ui-shell-open:visible .tmt-ui-busy-mark').first()).toBeVisible({ timeout: 65_000 }); await page.waitForTimeout(300); await page.screenshot({ path: `${OUT}/068-pill-${width}.png` });
      const rings: string[] = await page.evaluate(() => (window as any).rings); console.log(`     rings seen on this page: ${rings.join(' ¦ ')}`); note(rings.some((r) => r.startsWith('pill') && r.includes('steps')), 'the ring in the pill goes in steps');
      await page.emulateMedia({ colorScheme: scheme, reducedMotion: 'reduce' }); await page.waitForTimeout(300); note(await page.locator('.tmt-ui-shell-open:visible .tmt-ui-busy-mark').evaluateAll((all) => all.length > 0 && all.every((n) => getComputedStyle(n, '::before').animationName === 'none')), 'with less motion the ring stands still');
      });
      expect(faults).toEqual([]); console.log(`ok   QA-068 at ${width} ${scheme}`);
    });
  });

test('QA-086 the caret stays while an agent writes in the same text', async () => {
  test.setTimeout(150_000);
  await withWorld(async (world) => {
    const { door, colab } = await start(world); const browser = await pairBrowser(world, 'caret'); const faults: string[] = [];
    for (let round = 1; round <= 3; round++) for (const type of ['paragraph', 'code']) {
      const made = colab(['page', 'create', '--title', `Caret ${round} ${type}`, '--no-open']); const id = randomUUID(); colab(['block', 'batch', made.pageId, '--file', '-'], JSON.stringify([{ op: 'insert', type, id, text: 'The last words' }]));
      const stored = () => colab(['block', 'ls', made.pageId]).blocks[0].text.s as string; const page: Page = await browser.context.newPage(); await page.goto(new URL(made.path, `${door.address}/`).href); await expectLive(page);
      const block = page.locator(`[data-block-id="${id}"]`), ed = block.locator('[contenteditable="true"]'), k = page.keyboard; await block.getByText('The last words').click(); await k.press(END); await k.type('123', { delay: 30 }); await expect.poll(stored).toBe('The last words123');
      const other = async (find: string, by: string, shown: string) => { colab(['block', 'text', made.pageId, id, '--find', find, '--replace', by]); await expect(ed).toHaveText(shown); };
      const see = async (what: string, want: string) => { await page.waitForTimeout(900); const got = stored(); if (got !== want) { faults.push(`${type}, round ${round}, ${what}: "${got}" instead of "${want}"`); console.log(`     fault ${faults.at(-1)}`); return false; } return true; };
      await page.waitForTimeout(700); for (let n = 0; n < 6; n++) await k.press('ArrowLeft'); await other('The', 'These', 'These last words123'); await k.type('X'); if (!(await see('arrows', 'These last woXrds123'))) { await page.close(); continue; }
      await ed.click({ position: { x: 1, y: 8 } }); await other('123', '45', 'These last woXrds45'); await k.type('Y'); if (!(await see('a click', 'YThese last woXrds45'))) { await page.close(); continue; }
      await k.press(END); await other('last', 'final', 'YThese final woXrds45'); await k.type('Z'); if (!(await see('End', 'YThese final woXrds45Z'))) { await page.close(); continue; }
      await k.press(HOME); await other('45', '6', 'YThese final woXrds6Z'); const cdp = await page.context().newCDPSession(page); await cdp.send('Input.imeSetComposition', { text: 'ㄓㄨ', selectionStart: 2, selectionEnd: 2 }); await cdp.send('Input.insertText', { text: '注' }); await see('Home and Zhuyin', '注YThese final woXrds6Z'); await page.close();
    }
    expect(faults).toEqual([]); console.log('ok   QA-086: paragraph and code, 3 of 3');
  });
});

for (const size of [30, 1800])
  test(`QA-081 ten agents change one page of ${size} blocks at once`, async () => {
    test.setTimeout(150_000);
    await withWorld(async (world) => {
      const { spawn } = await import('node:child_process');
      const { door, colab } = await start(world); const made = colab(['page', 'create', '--title', 'Many', '--no-open']); const ids = Array.from({ length: size }, () => randomUUID() as string);
      for (let n = 0; n < size; n += 600) colab(['block', 'batch', made.pageId, '--file', '-'], JSON.stringify(ids.slice(n, n + 600).map((id, i) => ({ op: 'insert', type: 'paragraph', id, text: `Paragraph ${n + i}` }))));
      const browser = await pairBrowser(world, 'typist'); const page: Page = await browser.context.newPage(); await page.goto(new URL(made.path, `${door.address}/`).href); await expectLive(page, 30_000); await page.locator(`[data-block-id="${ids[0]}"]`).click(); await page.keyboard.press(END);
      const times: number[] = []; const bad: string[] = [];
      const one = (args: string[], pane: string) => new Promise<void>((done) => { const t = performance.now(); let out = ''; const p = spawn(world.binaries.colab, [...args, '--json'], { env: world.env(pane), cwd: world.workspace }); p.stdout.on('data', (d) => (out += d)); p.stderr.on('data', (d) => (out += d)); p.on('close', (code) => { times.push(Math.round(performance.now() - t)); if (code) bad.push(out.replace(/\s+/g, ' ').slice(0, 160)); done(); }); });
      const agents: { pane: string }[] = []; for (let n = 0; n < 10; n++) agents.push(await world.startAgent(`writer-${n}`));
      const typing = page.keyboard.type(' typed while ten agents write to it', { delay: 60 });
      for (let turn = 0; turn < 3; turn++) await Promise.all(Array.from({ length: 10 }, async (_, n) => { await one(['block', 'lock', made.pageId, ids[5 + n]!], agents[n]!.pane); await one(['block', 'text', made.pageId, ids[5 + n]!, '--find', `Paragraph ${5 + n}`, '--replace', `Paragraph ${5 + n} +${turn}`], agents[n]!.pane); }));
      await typing; await page.waitForTimeout(1500); const texts = (colab(['block', 'ls', made.pageId]).blocks as any[]).map((b) => b.text.s as string); times.sort((a, b) => a - b);
      const wrong = Array.from({ length: 10 }, (_, n) => texts[5 + n]!).filter((t, n) => t !== `Paragraph ${5 + n} +2 +1 +0`); console.log(`     ${size} blocks: ${times.length} commands, median ${times[times.length >> 1]} ms, worst ${times.at(-1)} ms, failed ${bad.length} ${bad[0] ?? ''}; texts wrong ${wrong.length} ${wrong[0] ?? ''}; typed: ${texts[0]}`);
      expect(bad).toEqual([]); expect(wrong).toEqual([]); expect(texts[0]).toBe('Paragraph 0 typed while ten agents write to it'); expect(times.at(-1)!).toBeLessThan(4000); console.log(`ok   QA-081 with ${size} blocks`);
    });
  });
