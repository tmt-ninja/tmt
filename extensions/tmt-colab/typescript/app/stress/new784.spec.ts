// qa-claude-2: QA-091 and the terminal cat (#9305) on published files. Local only.
import { writeFileSync } from 'node:fs';
import { expect, test, type Page } from '@playwright/test';
import { pairBrowser, startDoor } from '../acceptance/harness/browser.js';
import { annotationInput, composerText, createPage, expectLive, freePort, openChat, openPage, revokeMachine, run, selectInRenderer } from '../acceptance/harness/ask.js';
import { until } from '../acceptance/harness/process.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';
const OUT = process.env.COLAB_784;
test.skip(!OUT, 'Set COLAB_784 to a folder');
test.afterEach(disposeActiveWorlds);
const box = (page: Page, chat: boolean) => (chat ? page.getByTestId('chat-panel') : page.locator('.tmt-side-panel:not([hidden])')).getByRole('combobox', { name: 'Message', exact: true }).last();
const discussion = async (page: Page) => {
  const panel = page.locator('.tmt-side-panel:not([hidden])'); const open = async () => (await page.getByTestId('comment-thread').filter({ visible: true }).count()) > 0 && (await box(page, false).count()) > 0;
  if (await open() && !(await page.getByTestId('chat-panel').isVisible())) return;
  const rail = page.locator('.tmt-side-rail').getByRole('button', { name: /^Comments/ }); await rail.click({ timeout: 8000 }); await page.waitForTimeout(900);
  if (!(await panel.count())) { await rail.click({ timeout: 8000 }); await page.waitForTimeout(900); }
  if (!(await open())) { console.log(`     comments panel: ${(await panel.allInnerTexts()).join(' ').replace(/\s+/g, ' ').slice(0, 260)}`); await panel.getByText(/START a thread|Passage one/).first().click({ timeout: 8000 }); await page.waitForTimeout(900); }
  await expect(box(page, false)).toBeVisible({ timeout: 8000 });
};
const says = async (page: Page) => (await page.locator('body').innerText()).replace(/\s+/g, ' ');

test('QA-091 unsent words after pairing again', async () => {
  test.setTimeout(170_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort()); const agent = await world.startAgent('note-agent');
    const made = createPage(world, 'Notes', '<p id="one">Passage one.</p><p id="two">Passage two.</p>', agent.pane);
    let browser = await pairBrowser(world, 'owner', { talk: true }); let page = await openPage(door, browser, made); await expectLive(page);
    await selectInRenderer(page, '#one'); await page.getByTestId('selection-ask').click();
    const first = await annotationInput(page.getByRole('dialog', { name: 'Annotate selection' })); await first.fill('@note-agent START a thread'); await first.press('Enter');
    await until(() => agent.received().length === 1, 'the thread is there'); await page.waitForTimeout(1500);
    await discussion(page); await box(page, false).fill('WORDS-DISCUSSION not sent'); await page.waitForTimeout(700);
    await openChat(page); await box(page, true).fill('@note-agent WORDS-CHAT not sent'); await page.waitForTimeout(1500);
    const chat = await composerText(box(page, true));
    const faults: string[] = []; const check = (ok: boolean, what: string) => { console.log(`${ok ? 'ok  ' : '     FAULT'} QA-091 ${what}`); if (!ok) faults.push(what); };
    for (const round of [1, 2]) {
      revokeMachine(world, browser); const main = page.locator('.tmt-ui-shell-main');
      await expect(main).toContainText("This browser's pairing was removed.", { timeout: 90_000 }); const notice = await says(page);
      console.log(`     notice: ${(await main.innerText()).replace(/\s+/g, ' ').slice(0, 300)}`); if (round === 1) await page.screenshot({ path: `${OUT}/qa091-notice.png` });
      check(!/WORDS-/.test(notice) && /kept/i.test(notice), `round ${round}: the notice says kept and shows no words`);
      browser = await pairBrowser(world, 'owner', { talk: true, reuse: browser }); page = await openPage(door, browser, made); await expectLive(page);
      for (const when of ['paired again', 'loaded again']) {
        await openChat(page); await expect.poll(() => composerText(box(page, true)), { timeout: 20_000 }).toBe(chat).catch(() => undefined);
        const a = await composerText(box(page, true)); await discussion(page); await page.waitForTimeout(700); const b = await composerText(box(page, false));
        check(a === chat && b === 'WORDS-DISCUSSION not sent', `round ${round}, ${when}: Chat ${JSON.stringify(a)}, discussion ${JSON.stringify(b)}`);
        const all = await says(page); check((all.match(/WORDS-DISCUSSION/g) ?? []).length === 1, `round ${round}, ${when}: the words of the discussion stand ${(all.match(/WORDS-DISCUSSION/g) ?? []).length} time(s)`);
        await page.screenshot({ path: `${OUT}/qa091-${round}-${when.split(' ')[0]}.png` });
        if (when === 'paired again') { await page.reload(); await expectLive(page); }
      }
    }
    check(agent.received().length === 1, `the agent got ${agent.received().length} message(s), the first only`);
    expect(faults).toEqual([]);
  });
});

for (const kind of ['a visitor who may comment', 'a visitor who may edit'] as const)
  test(`QA-091 ${kind}, then the owner in the same browser`, async () => {
    test.setTimeout(75_000);
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort()); const agent = await world.startAgent('note-agent');
      const made = createPage(world, 'Notes', '<p id="one">Passage one.</p>', agent.pane);
      const colab = (...args: string[]) => JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as any;
      const seed = await pairBrowser(world, 'owner', { talk: true }); const context = seed.context; revokeMachine(world, seed);
      let theirs: Page;
      colab('share', 'mode', made.pageId, 'link', '--yes'); const link = colab('share', 'link', 'add', made.pageId, '--role', kind.endsWith('edit') ? 'editor' : 'commenter', '--yes');
      theirs = await context.newPage(); await theirs.goto(new URL(link.readerUrl ?? link.readerPath, `${door.address}/`).href);
      await theirs.waitForTimeout(8000); console.log(`     they see: ${(await says(theirs)).slice(0, 300)}`); await theirs.screenshot({ path: `${OUT}/qa091-${kind.split(' ').at(-1)}.png` });
      let typed = false; const join = theirs.getByRole('button', { name: /^(Join|Join as guest|Continue as guest|Choose a name)/ }).first();
      if (await join.count()) { const name = theirs.getByRole('textbox', { name: /name/i }).first(); if (await name.count()) await name.fill('Visitor'); await join.click({ timeout: 5000 }).catch(() => undefined); await theirs.waitForTimeout(3000); }
      await selectInRenderer(theirs, '#one').catch(() => undefined); const ask = theirs.getByTestId('selection-ask');
      if (await ask.count()) { await ask.click({ timeout: 5000 }).catch(() => undefined); const input = theirs.getByRole('dialog').getByRole('combobox').or(theirs.getByRole('dialog').getByRole('textbox')).first(); if (await input.count()) { await input.fill('SECRET-VISITOR words'); await theirs.waitForTimeout(2500); typed = (await says(theirs)).includes('SECRET-VISITOR') || (await input.inputValue().catch(() => '')).includes('SECRET'); } }
      await theirs.screenshot({ path: `${OUT}/qa091-${kind.split(' ').at(-1)}-typed.png` }); console.log(`     they typed: ${typed}; the page says ${(await says(theirs)).slice(0, 400)}`);
      const kept = await theirs.evaluate(() => new Promise<string[]>((resolve) => { const r = indexedDB.open('tmt-colab', 1); r.onsuccess = () => { if (!r.result.objectStoreNames.contains('keys')) { r.result.close(); indexedDB.deleteDatabase('tmt-colab'); return resolve(['nothing kept at all']); } const q = r.result.transaction('keys').objectStore('keys').getAllKeys(); q.onsuccess = () => resolve(q.result.map((k) => String(k).split(':')[0]!)); }; r.onerror = () => resolve(['no store']); }));
      console.log(`     records in the browser: ${kept.join(', ')}`); await theirs.close();
      const owner = await pairBrowser(world, 'owner', { talk: true, reuse: seed }); const page = await openPage(door, owner, made); await expectLive(page);
      for (const when of ['paired', 'loaded again']) {
        await openChat(page); await page.waitForTimeout(5000); const now = await composerText(box(page, true)); const all = await says(page);
        console.log(`     owner, ${when}: Chat holds ${JSON.stringify(now)}`); expect(all).not.toContain('SECRET-VISITOR'); expect(now).not.toContain('SECRET');
        await page.reload(); await expectLive(page);
      }
      expect(agent.received()).toHaveLength(0);
      console.log(`ok   QA-091 ${kind}${typed ? '' : ', who has no box to type a message in'}: the owner is never offered their words`);
    });
  });

for (const [width, scheme] of [[1440, 'light'], [1440, 'dark'], [390, 'light'], [390, 'dark']] as const)
  test(`the cat at ${width} ${scheme}`, async () => {
    test.setTimeout(120_000);
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort()); const made = createPage(world, 'Notes', '<p id="one">Passage one.</p>');
      const colab = (...args: string[]) => JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as any;
      const other = colab('page', 'create', '--title', 'Second', '--structured', '--no-open');
      const browser = await pairBrowser(world, 'person', { talk: true }); const page = await browser.context.newPage();
      await page.setViewportSize({ width, height: 900 }); await page.emulateMedia({ colorScheme: scheme });
      await page.addInitScript(() => {
        if (window.top !== window) return; const w = window as any; w.pills = [];
        const look = () => {
          const pill = [...document.querySelectorAll('.tmt-ui-shell-open')].find((n) => n.getBoundingClientRect().width > 0);
          let now = 'no pill';
          if (pill) {
            const r = pill.getBoundingClientRect(), svg = [...pill.querySelectorAll('svg')].find((n) => n.getBoundingClientRect().width > 0), s = svg?.getBoundingClientRect(); const f = (n: number) => Math.round(n * 10) / 10;
            now = `pill ${f(r.x)},${f(r.y)} ${f(r.width)}x${f(r.height)}; cat ${s ? `${f(s.x)},${f(s.y)} ${f(s.width)}` : 'none'} ${svg?.querySelector('rect[fill="#f23b24"]') ? 'terminal' : 'other'} ${(svg?.querySelector('path')?.getAttribute('d') ?? '').slice(0, 14)}; words ${(pill as HTMLElement).innerText.replace(/\s+/g, ' ')}`;
          }
          const icon = document.querySelector('link[rel="icon"]')?.getAttribute('href') ?? 'none'; now += `; tab icon ${icon.length}:${icon.slice(-24)}`;
          if (w.pills.at(-1)?.now !== now) w.pills.push({ t: Math.round(performance.now()), now }); requestAnimationFrame(look);
        }; look();
      });
      const seen = async (what: string) => { for (const p of await page.evaluate(() => { const w = window as any, all = w.pills; w.pills = all.slice(-1); return all; })) console.log(`     ${width} ${scheme} ${what}: ${p.t} ms ${p.now}`); };
      await page.goto(new URL('/colab/', door.address).href); await page.waitForTimeout(4000); await seen('Work'); await page.screenshot({ path: `${OUT}/cat-work-${width}-${scheme}.png` });
      await page.getByText('Second', { exact: true }).first().click(); await page.waitForTimeout(3000); await seen('a page from Work');
      await page.goto(new URL(made.path, `${door.address}/`).href); await expectLive(page); await page.waitForTimeout(1500); await seen('a page by its address'); await page.screenshot({ path: `${OUT}/cat-page-${width}-${scheme}.png` });
      await page.goto(new URL(other.path, `${door.address}/`).href); await expectLive(page); await page.waitForTimeout(1500); await seen('another page by its address');
      const pill = page.locator('.tmt-ui-shell-open').filter({ visible: true }).first(); await pill.screenshot({ path: `${OUT}/cat-pill-${width}-${scheme}.png` });
      const icon = await page.locator('link[rel="icon"]').first().getAttribute('href');
      const heads = await page.evaluate(() => [...document.querySelectorAll('link[rel*="icon"],link[rel="manifest"]')].map((l) => `${l.getAttribute('rel')} ${l.getAttribute('type')} ${l.getAttribute('href')!.slice(0, 40)}`)); console.log(`     heads: ${heads.join(' | ')}`);
      const svg = icon!.startsWith('data:') ? icon! : new URL(icon!, page.url()).href; const sheet = await browser.context.newPage(); await sheet.emulateMedia({ colorScheme: scheme });
      await sheet.goto(new URL('/colab/', door.address).href); await sheet.evaluate(([src, dark]) => { document.body.innerHTML = `<div id="s" style="position:fixed;inset:0;z-index:99;background:${dark ? '#202124' : '#fff'};padding:20px">${[16, 32].map((n) => `<img src="${src}" width="${n}" height="${n}" style="margin:10px">`).join('')}</div>`; }, [svg, scheme === 'dark'] as const);
      await sheet.setViewportSize({ width: 160, height: 90 }); await sheet.waitForTimeout(500); await sheet.screenshot({ path: `${OUT}/cat-tab-${width}-${scheme}.png` }); writeFileSync(`${OUT}/tab-icon.txt`, icon!);
      console.log(`ok   the cat at ${width} ${scheme}: see the pictures`);
    });
  });

test('PAIRING page shows its form once (#9315)', async () => {
  test.setTimeout(150_000);
  await withWorld(async (world) => {
    await startDoor(world, await freePort()); const seed = await pairBrowser(world, 'seed', { talk: true }); revokeMachine(world, seed);
    const faults: string[] = [];
    for (const [n, slow, width, scheme] of [[1, 0, 1440, 'light'], [2, 1200, 1440, 'dark'], [3, 1200, 390, 'light'], [4, 0, 390, 'dark']] as const) {
      const pair = world.spawn(`pair-x${n}`, world.binaries.remote, ['pair', '--json', '--no-open', '--talk']); const offer = await pair.event((v: any) => typeof v.link === 'string');
      const page = await seed.context.newPage(); await page.setViewportSize({ width, height: 900 }); await page.emulateMedia({ colorScheme: scheme });
      await page.addInitScript(() => { const w = window as any; w.saw = []; const look = () => { const form = document.querySelector('form#pair') as HTMLElement | null; const on = !!form && form.getBoundingClientRect().height > 0; const now = `${on ? 'form' : 'no form'}${on && (form!.querySelector('button') as HTMLButtonElement | null)?.disabled ? ' (Pair off)' : ''} / ${(document.body?.innerText ?? '').replace(/\s+/g, ' ').slice(0, 130)}`; if (w.saw.at(-1)?.now !== now) w.saw.push({ t: Math.round(performance.now()), now }); requestAnimationFrame(look); }; look(); });
      if (slow) await page.route(/remote-v1\.js/, async (r) => { await new Promise((ok) => setTimeout(ok, slow)); await r.continue(); });
      await page.goto(offer.link as string, { waitUntil: 'commit' }); await page.locator('#name').waitFor({ state: 'visible', timeout: 20_000 }); await page.locator('#name').click(); await page.keyboard.press('ControlOrMeta+A'); await page.keyboard.type('Early typed name', { delay: 25 }); await page.waitForTimeout(700);
      const name = await page.locator('#name').inputValue(); const saw = await page.evaluate(() => (window as any).saw as { t: number; now: string }[]);
      const flips = saw.map((s) => s.now.startsWith('form')).filter((v, i, a) => i === 0 || v !== a[i - 1]).filter(Boolean).length;
      for (const s of saw) console.log(`     PAIRING ${width} ${scheme}, script ${slow} ms late: ${s.t} ms ${s.now}`);
      console.log(`${name === 'Early typed name' && flips === 1 ? 'ok  ' : '     FAULT'} PAIRING ${n}: the form came ${flips} time(s), the name holds ${JSON.stringify(name)}`); if (name !== 'Early typed name' || flips !== 1) faults.push(String(n));
      await page.screenshot({ path: `${OUT}/pair-${width}-${scheme}.png` });
      await page.locator('form#pair').getByRole('button', { name: 'Pair', exact: true }).click(); await expect(page.locator('#words')).toBeVisible(); await pair.event((v: any) => v.event === 'candidate'); pair.child.stdin.write('confirm\n'); await pair.event((v: any) => v.reason === 'paired');
      await expect(page.locator('#status')).toContainText('This browser is paired'); await pair.exited;
      // The same link again, in the browser that is paired now: no form.
      const again = await seed.context.newPage(); await again.goto(offer.link as string); await again.waitForTimeout(2500); console.log(`     the used link: form ${await again.locator('form#pair').isVisible()}; ${(await says(again)).slice(0, 160)}`); if (await again.locator('form#pair').isVisible()) faults.push(`used ${n}`);
      await again.close(); await page.close();
      const machines = JSON.parse(run(world, world.binaries.remote, ['members', '--json'])); if (n < 4) { const id = (await import('../acceptance/harness/ask.js')).pairedMachines(world).filter((m) => !m.revoked).at(-1)!; void machines; revokeMachine(world, { ...seed, clientId: id.clientId }); }
    }
    expect(faults).toEqual([]);
  });
});
