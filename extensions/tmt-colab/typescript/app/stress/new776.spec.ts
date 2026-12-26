// qa-claude-2: QA-078, QA-080, QA-077 on published files, with real programs. Local only.
import { expect, test, type Page } from '@playwright/test';
import { randomUUID } from 'node:crypto';
import { copyFileSync, chmodSync, existsSync, readdirSync, statSync, symlinkSync } from 'node:fs';
import { join } from 'node:path';
import { tmpdir } from 'node:os';
import { pairBrowser, startDoor } from '../acceptance/harness/browser.js';
import { annotationInput, createPage, expectLive, freePort, openChat, openPage, run, selectInRenderer } from '../acceptance/harness/ask.js';
import { until } from '../acceptance/harness/process.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';
import { backToPageList } from '../test/home-list.js';
const OUT = process.env.COLAB_776;
test.skip(!OUT, 'Set COLAB_776 to a folder');
test.afterEach(disposeActiveWorlds);

/** The stand-in provider of scripts/qa: it reports its turns through TMT's real hooks. */
async function worker(world: any, name: string) {
  const wrap = world.wrapperDirectory, claude = join(wrap, 'claude');
  if (!existsSync(claude)) {
    const folder = join(tmpdir(), `tmt-qa-fake-${process.getuid!()}`);
    const newest = readdirSync(folder).map((f) => join(folder, f)).sort((a, b) => statSync(b).mtimeMs - statSync(a).mtimeMs)[0]!;
    copyFileSync(newest, claude); chmodSync(claude, 0o700);
    if (!existsSync(join(wrap, 'tmt'))) symlinkSync(world.binaries.tmt, join(wrap, 'tmt'));
  }
  const pane = world.tmux(['new-window', '-d', '-P', '-F', '#{pane_id}', '-t', 'acceptance:', '-n', name, '-c', world.workspace, `PATH='${wrap}':"$PATH" exec '${world.binaries.tmt}' run --save ${name} claude`]).trim();
  world.agentPanes.add(pane);
  world.tmux(['set-option', '-w', '-t', pane, 'remain-on-exit', 'on']);
  const row = () => (JSON.parse(run(world, world.binaries.tmt, ['ls', '--json'])) as any);
  const mine = () => { let hit: any; const walk = (x: any) => { if (x && typeof x === 'object') { if (x.name === name && x.session) hit = x; Object.values(x).forEach(walk); } }; walk(row()); return hit; };
  await until(() => world.tmux(['capture-pane', '-p', '-t', pane]).includes('READY'), `${name} is ready`);
  const state = () => mine()?.session?.activity?.state ?? mine()?.session?.activity?.phase ?? JSON.stringify(mine()?.session?.activity ?? null);
  const say = (line: string) => { world.tmux(['send-keys', '-t', pane, '-l', line]); world.tmux(['send-keys', '-t', pane, 'Enter']); };
  return { name, pane, state, say };
}
const watch = (page: Page) => page.evaluate(() => {
  const own = window as any; own.frames = []; if (own.watching) return; own.watching = true;
  const look = () => {
    const seen = (node?: Element | null) => !!node?.checkVisibility({ visibilityProperty: true });
    const pill = [...document.querySelectorAll('.tmt-ui-shell-open')].find((n) => n.checkVisibility());
    const boxes: Record<string, string> = {};
    const put = (key: string, node?: Element | null) => { if (node) { const { left, width } = node.getBoundingClientRect(); boxes[key] = `${left.toFixed(1)}+${width.toFixed(1)}`; } };
    put('pill', pill);
    for (const tab of document.querySelectorAll('[data-document-tab]')) if (tab.checkVisibility()) put((tab as HTMLElement).dataset.documentTab!.slice(0, 8), tab);
    const works = [...(pill?.querySelectorAll('.tmt-ui-busy-mark') ?? [])].filter(seen).length;
    const dots = [...(pill?.querySelectorAll('.tmt-ui-shell-open-dot, .tmt-ui-state-mark') ?? [])].filter(seen).length;
    own.frames.push({ at: Math.round(performance.now()), boxes, mark: works && dots ? 'BOTH' : works > 1 || dots > 1 ? 'TWO' : works ? 'working' : dots ? 'dot' : 'none' });
    requestAnimationFrame(look);
  };
  requestAnimationFrame(look);
});
const taken = (page: Page): Promise<any[]> => page.evaluate(() => (window as any).frames.splice(0));
const runs = (all: any[], of: (f: any) => string) => all.map(of).filter((v, i, list) => v !== list[i - 1]);
/** What moved, and the marks in their order. */
const judge = (all: any[]) => {
  const keys = [...new Set(all.flatMap((f) => Object.keys(f.boxes)))];
  const moved = Object.fromEntries(keys.map((k) => [k, [...new Set(all.map((f) => f.boxes[k] ?? 'away'))]]).filter(([, v]) => v!.length > 1));
  return { frames: all.length, moved, marks: runs(all, (f) => f.mark), last: all.length ? all.at(-1).at - (all.findLast((f, i) => i && f.mark !== all[i - 1].mark)?.at ?? all.at(-1).at) : 0, took: (all.findLast((f, i) => i && f.mark !== all[i - 1].mark)?.at ?? all[0]?.at) - (all[0]?.at ?? 0) };
};

for (const [width, theme] of [[1440, 'light'], [1440, 'dark'], [390, 'light'], [390, 'dark']] as const)
  test(`QA-078 at ${width}, ${theme}`, async () => {
    test.setTimeout(170_000);
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const [a, b, idle] = [await worker(world, 'works-a'), await worker(world, 'works-b'), await worker(world, 'idle-c')];
      const made = [['Works A', a.pane], ['Works B 專案討論', b.pane], ['Idle C', idle.pane], ['No owner D', undefined]].map(([title, pane]) => ({
        title: title!, ...JSON.parse(run(world, world.binaries.colab, ['page', 'create', '--title', title!, '--no-open', '--json'], undefined, pane)) as { pageId: string; path: string },
      }));
      for (const m of made) run(world, world.binaries.colab, ['block', 'insert', m.pageId, '--type', 'paragraph', '--text', `Body of ${m.title}`, '--json']);
      a.say('/busy 600'); b.say('/busy 60');
      const began = Date.now();
      await until(() => a.state() === 'working' && b.state() === 'working', `both work, not ${a.state()} ${b.state()}`);
      console.log(`     states: ${a.state()} ${b.state()} ${idle.state()}`);
      const browser = await pairBrowser(world, 'person', { talk: true });
      const page = await browser.context.newPage();
      await page.setViewportSize({ width, height: 850 });
      await page.addInitScript((to) => localStorage.setItem('tmt-ui-theme', to), theme);
      const url = new URL(made[0]!.path, `${door.address}/`); url.searchParams.set('tabs', `-,${made.slice(1).map((m) => m.pageId).join(',')}`);
      await page.goto(url.href); await expectLive(page);
      const pill = page.locator('.tmt-ui-shell-open:visible');
      await expect(pill.locator('.tmt-ui-busy-mark')).toBeVisible({ timeout: 40_000 });
      const go = async (n: number) => {
        if (width === 390) {
          await page.getByRole('button', { name: /^4 tabs$/ }).click();
          await page.getByRole('button', { name: made[n]!.title, exact: true }).last().click();
        } else await page.locator(`[data-document-tab="${made[n]!.pageId}"]`).click();
      };
      const there = (n: number) => expect(page.getByText(`Body of ${made[n]!.title}`, { exact: true })).toBeVisible();
      for (const n of [1, 2, 3, 0]) { await go(n); await there(n); await page.waitForTimeout(500); }
      await watch(page); await page.waitForTimeout(300); await taken(page);
      const faults: string[] = [];
      const wants = ['working', 'working', 'dot', 'dot'];
      const note = (what: string, all: any[], marks?: string[]) => {
        const j = judge(all); const bad = [];
        if (Object.keys(j.moved).length) bad.push(`moved ${JSON.stringify(j.moved)}`);
        if (j.marks.some((m) => m === 'BOTH' || m === 'TWO' || m === 'none')) bad.push(`marks ${j.marks}`);
        if (marks && JSON.stringify(j.marks) !== JSON.stringify(marks.filter((m, i) => m !== marks[i - 1]))) bad.push(`marks ${j.marks}, expected ${marks}`);
        if (bad.length) { faults.push(`${what} (${j.frames} frames): ${bad.join('; ')}`); console.log(`     fault ${faults.at(-1)!.slice(0, 900)}`); } else console.log(`     right: ${what}, ${j.frames} frames, ${j.marks}, the last mark after ${j.took} ms`);
      };
      if (Date.now() - began < 40_000) {
        for (const [from, to] of [[0, 1], [1, 0], [0, 2], [2, 1], [1, 3], [3, 0]] as const) {
          await go(to); await there(to); await page.waitForTimeout(1600);
          note(`${from} to ${to}`, await taken(page), [wants[from]!, wants[to]!]);
        }
      } else console.log('     NOT TESTED slow changes: the start took too long');
      await page.screenshot({ path: `${OUT}/qa078-${width}-${theme}.png` });
      const busyEnds = Date.now();
      await go(1); await there(1); await taken(page);
      await expect(pill.locator('.tmt-ui-busy-mark')).toBeHidden({ timeout: 100_000 });
      console.log(`     b ended; the open page says so ${Math.round((Date.now() - began - 60_000) / 1000)} s after its turn (waited ${Math.round((Date.now() - busyEnds) / 1000)} s)`);
      note('b ends while its page is open', await taken(page), ['working', 'dot']);
      b.say('/busy 600'); const again = Date.now();
      await expect(pill.locator('.tmt-ui-busy-mark')).toBeVisible({ timeout: 100_000 });
      console.log(`     b starts; the open page says so after ${Math.round((Date.now() - again) / 1000)} s`);
      note('b starts while its page is open', await taken(page), ['dot', 'working']);
      if (width !== 390) {
        for (const n of [0, 2, 1, 3, 2, 0, 3, 1, 0, 1, 2, 3, 0]) { await go(n); await page.waitForTimeout(70); }
        await there(0); await page.waitForTimeout(500); note('13 quick changes', await taken(page));
        await backToPageList(page); await page.waitForTimeout(700); await go(0); await there(0); await page.waitForTimeout(500);
        const list = await taken(page); console.log(`     page list and back: ${JSON.stringify(judge(list)).slice(0, 700)}`);
        if (list.some((f) => ['BOTH', 'TWO'].includes(f.mark))) faults.push('page list: two marks');
      }
      expect(faults).toEqual([]);
      console.log(`ok   QA-078 at ${width} ${theme}: one mark, nothing moves`);
    });
  });

const buttons = [300, 60, 420, 200, 120];
const study = (question: string, kind: string) => `<!doctype html><html><head><style>*{box-sizing:border-box}body{margin:0;font:16px/1.5 sans-serif}.wrap{max-width:900px;margin:auto;padding:0 24px}footer{border-top:3px solid #333;margin-top:24px}</style></head><body><main class="wrap"><h1>Study</h1><p>${buttons.map((h) => `<button class="draw" data-h="${h}">Draw ${h}</button>`).join(' ')}</p><div id="art"></div><p class="before">Words before.</p>${
  kind === 'question' ? `<tmt-question data-id="${question}" data-kind="single"><p data-question>Which one?</p><p data-question-description>Why it matters.</p><span data-choice>One</span><span data-choice>Two</span></tmt-question>`
    : kind === 'reading' ? `<tmt-read data-id="${question}" data-why="Read first"><h2 data-title>Read this section</h2><p>Reading content.</p></tmt-read>` : ''
}<footer class="after"><span>END</span> <span>of the page</span></footer></main><script>document.addEventListener('click',(e)=>{const b=e.target.closest('.draw');if(!b)return;const h=b.dataset.h;document.getElementById('art').innerHTML='<svg xmlns="http://www.w3.org/2000/svg" width="300" height="'+h+'"><rect width="300" height="'+h+'" fill="#7ab"/></svg>'});</script></body></html>`;
async function apart(page: Page) {
  const frame = page.locator('.frame-host iframe');
  const cards = await frame.evaluate((node) => {
    const origin = node.getBoundingClientRect();
    return [...document.querySelectorAll('.question-inline:not([data-detached]), [data-inline-reading], [data-inline-review]')].filter((c) => c.checkVisibility()).map((card) => { const { top, height } = card.getBoundingClientRect(); return { top: top - origin.top - node.clientTop, height }; });
  });
  const { spaces, words } = await page.frameLocator('.frame-host iframe').locator('body').evaluate((body) => {
    const boxes = (s: string) => [...body.querySelectorAll(s)].map((n) => { const { top, height } = n.getBoundingClientRect(); return { top, height }; });
    return { spaces: boxes('[data-colab-block-slot]'), words: boxes('.before,.after,#art') };
  });
  if (!cards.length || cards.length !== spaces.length) return `${cards.length} cards, ${spaces.length} spaces`;
  for (const [i, card] of cards.entries()) {
    const off = Math.max(Math.abs(card.top - spaces[i]!.top), Math.abs(card.height - spaces[i]!.height));
    if (off > 1.5) return `card ${i} is ${off.toFixed(1)} px from its space`;
    if (words.some((w) => w.top < card.top + card.height - 1 && w.top + w.height > card.top + 1)) return `card ${i} lies over the page`;
  }
  return 'in place';
}
for (const width of [1440, 390])
  test(`QA-080 at ${width}`, async () => {
    test.setTimeout(150_000);
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const agent = await world.startAgent('asks');
      const id = randomUUID();
      const made = createPage(world, 'Study', study(id, 'question'), agent.pane, [{ id }]);
      const browser = await pairBrowser(world, 'person', { talk: true });
      const page = await openPage(door, browser, made, (p) => p.setViewportSize({ width, height: 850 }));
      await expectLive(page);
      const inner = page.frameLocator('.frame-host iframe');
      const faults: string[] = [];
      let late = 0;
      const press = async (what: string) => {
        for (let n = 0; n < 10; n++) {
          await inner.locator('.draw').nth((n * 3 + 1) % 5).click();
          const t = Date.now(); let said = '';
          while (Date.now() - t < 4000 && (said = await apart(page)) !== 'in place') await page.waitForTimeout(40);
          late = Math.max(late, Date.now() - t);
          await page.waitForTimeout(150); said = await apart(page);
          if (said !== 'in place') faults.push(`${what}, press ${n + 1}: ${said}`);
        }
      };
      await expect.poll(() => apart(page), { timeout: 15_000 }).toBe('in place');
      await press('open');
      await page.screenshot({ path: `${OUT}/qa080-open-${width}.png` });
      const card = page.locator('.question-inline').first();
      await card.getByText('One', { exact: true }).first().click();
      await card.getByRole('button', { name: /^Send answer/ }).click();
      const strip = card.locator('.answered-strip');
      await expect(strip).toHaveAttribute('aria-expanded', 'false', { timeout: 15_000 });
      await press('answered, folded');
      await page.screenshot({ path: `${OUT}/qa080-folded-${width}.png` });
      await strip.click(); await expect(strip).toHaveAttribute('aria-expanded', 'true');
      await press('answered, opened');
      await page.screenshot({ path: `${OUT}/qa080-opened-${width}.png` });
      for (const w of [700, 390, 1440, width]) { await page.setViewportSize({ width: w, height: 850 }); await page.waitForTimeout(400); const said = await apart(page); if (said !== 'in place') faults.push(`width ${w}: ${said}`); }
      console.log(`     longest until in place ${late} ms`); for (const f of faults) console.log('     fault', f);
      expect(faults).toEqual([]);
      console.log(`ok   QA-080 question at ${width}: 30 presses and four widths, the card stands in its space`);
    });
  });

test('QA-077 a comment to two agents', async () => {
  test.setTimeout(175_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const alpha = await world.startAgent('note-alpha'), beta = await world.startAgent('note-beta');
    const made = createPage(world, 'Notes', ['one', 'two', 'three', 'four', 'five'].map((n) => `<p id="${n}">Passage number ${n} of this page.</p>`).join(''), alpha.pane);
    const browser = await pairBrowser(world, 'person', { talk: true });
    const page = await openPage(door, browser, made); await expectLive(page);
    const dialog = page.getByRole('dialog', { name: 'Annotate selection' });
    const write = async (where: string, body: string) => {
      await selectInRenderer(page, `#${where}`); await page.getByTestId('selection-ask').click();
      const input = await annotationInput(dialog); await input.fill(body); return input;
    };
    const text = async () => (await page.locator('.tmt-side-panel:not([hidden])').allInnerTexts()).join(' ').replace(/\s*\n\s*/g, ' | ').slice(0, 700);
    // A request also carries the words before it in its thread, so it counts for the newest words in it.
    const order_ = ['FIRST', 'SECOND', 'OFFLINE', 'STAY-comment', 'STAY-chat', 'STOPPED'];
    const newest = (r: any) => order_.filter((w) => String(r.message).includes(w)).at(-1);
    const got = (agent: any, word: string) => agent.received().filter((r: any) => newest(r) === word).length;
    const both = `@${alpha.name} @${beta.name} `;
    // 1 and 2
    let input = await write('one', `${both}FIRST please look`); let t = Date.now(); await input.press('Enter');
    await expect(dialog).toHaveCount(0, { timeout: 15_000 }); console.log(`     1: the window closed after ${Date.now() - t} ms`);
    const thread = page.getByTestId('comment-thread').filter({ visible: true }).first();
    await expect(thread).toContainText('FIRST please look');
    const reply = thread.locator('xpath=ancestor-or-self::*').last().page().locator('.tmt-side-panel:not([hidden])').getByRole('combobox', { name: 'Message', exact: true });
    await reply.fill(`@${alpha.name} SECOND a reply at once`); await reply.press('Enter');
    await until(() => got(alpha, 'SECOND') === 1 && got(alpha, 'FIRST') === 1 && got(beta, 'FIRST') === 1, 'the comment at both and the reply at one');
    const order = alpha.received().map((r: any) => (newest(r) === 'SECOND' ? 'reply' : 'comment')); console.log('     2: alpha got', order.join(', '), '/ panel:', await text());
    expect(got(beta, 'SECOND')).toBe(0); expect(order[0]).toBe('comment');
    console.log('ok   QA-077 1 and 2');
    // 4 the network is off
    input = await write('two', `${both}OFFLINE words`); await page.context().setOffline(true); await input.press('Enter'); await page.waitForTimeout(6000);
    const kept = await dialog.count() ? (await dialog.innerText()).replace(/\s*\n\s*/g, ' | ') : 'NO WINDOW'; console.log('     4: the window says:', kept.slice(0, 500));
    await page.screenshot({ path: `${OUT}/qa077-offline.png` });
    await page.context().setOffline(false); expect(kept).toContain('OFFLINE words'); await page.waitForTimeout(4000);
    const retry = page.getByRole('button', { name: /^(Retry|Try again)$/ }).first(); if (await retry.count()) await retry.click(); else console.log('     4: no Retry in sight after the network is back');
    for (let n = 0; n < 100 && !(got(alpha, 'OFFLINE') && got(beta, 'OFFLINE')); n++) await page.waitForTimeout(100);
    await page.waitForTimeout(1500); console.log(`     4: alpha got it ${got(alpha, 'OFFLINE')} times, beta ${got(beta, 'OFFLINE')}; panel:`, await text());
    await page.screenshot({ path: `${OUT}/qa077-after-offline.png` }); expect(got(alpha, 'OFFLINE') < 2 && got(beta, 'OFFLINE') < 2).toBe(true);
    await page.reload(); await expectLive(page);
    // 5 loaded again at once, and the person stays
    let asked = 0; page.on('dialog', (d) => { asked++; void (d.type() === 'beforeunload' ? d.dismiss() : d.accept()); });
    await page.route(/\/api\//, async (route) => { if (route.request().method() !== 'GET') await new Promise((r) => setTimeout(r, 500)); await route.continue().catch(() => undefined); });
    for (const where of ['comment', 'chat'] as const) {
      const word = `STAY-${where}`;
      if (where === 'comment') input = await write('three', `${both}${word}`);
      else { await openChat(page); input = page.getByTestId('chat-panel').getByRole('combobox', { name: 'Message', exact: true }); await input.fill(`${both}${word}`); }
      const before = asked; await input.press('Enter'); if (where === 'comment') await expect(dialog).toHaveCount(0, { timeout: 15_000 });
      await page.evaluate(() => setTimeout(() => location.reload(), 0)); await page.waitForTimeout(1500);
      console.log(`     5: ${where}: the browser asked ${asked - before} time(s)`);
      await until(() => got(alpha, word) >= 1 && got(beta, word) >= 1, `both got ${word}`); await page.waitForTimeout(1500);
      expect([got(alpha, word), got(beta, word)]).toEqual([1, 1]); expect(asked - before).toBe(1);
    }
    await page.unrouteAll({ behavior: 'ignoreErrors' }); console.log('ok   QA-077 5: asked once each, both agents got it once');
    // 3 one agent has stopped just before
    input = await write('four', `${both}STOPPED one of you`); world.tmux(['kill-pane', '-t', beta.pane]); t = Date.now(); await input.press('Enter');
    await expect(dialog).toHaveCount(0, { timeout: 15_000 }); await until(() => got(alpha, 'STOPPED') === 1, 'the one that runs got it'); await page.waitForTimeout(5000);
    console.log('     3: panel:', await text()); await page.screenshot({ path: `${OUT}/qa077-stopped.png` });
    console.log('ok   QA-077 3 ran, see the panel');
  });
});
