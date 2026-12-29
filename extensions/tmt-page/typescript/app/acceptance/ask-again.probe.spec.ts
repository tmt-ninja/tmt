import { expect, test } from '@playwright/test';
import { text } from '../src/strings.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { createPage, freePort, openPage, run } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
test.afterEach(disposeActiveWorlds);
const ROUNDS = Number(process.env.ROUNDS ?? 3);
const SLOW = Number(process.env.SLOW ?? 1);
for (let round = 1; round <= ROUNDS; round++)
test(`press after a reload ${round}`, async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('waiting-agent');
    const reader = await pairBrowser(world, 'reload-asked', { talk: true });
    // The answer's comment is stored; the record of its Ask, which goes before it, never is.
    let armed = false;
    let stored = false;
    let held = 0;
    await reader.context.routeWebSocket(/\/sync/, (ws) => {
      const server = ws.connectToServer();
      ws.onMessage((message) => {
        const type = (JSON.parse(String(message)) as { type: string }).type;
        if (armed && stored && type === 'append') {
          held++;
          return;
        }
        if (armed && type === 'append') stored = true;
        server.send(message);
      });
      server.onMessage((message) => ws.send(message));
    });
    const question = '10000000-0000-4000-8000-000000000101';
    const created = createPage(
      world,
      'Told late',
      `<h1>Told late</h1><tmt-question data-id="${question}" data-kind="single"><p data-question>Keep the heading?</p><span data-choice>Yes</span><span data-choice>No</span></tmt-question>`,
      agent.pane,
      [{ id: question }],
    );
    const page = await openPage(door, reader, created);
    const group = page.locator('[data-question-group]');
    const line = group.locator('.question-line').first();
    const answers = () =>
      JSON.parse(run(world, world.binaries.colab, ['threads', created.pageId, '--json'])).threads;
    const told = () =>
      agent
        .received()
        .filter(({ message }) => String(message).includes('Answer to “Keep the heading?”'));
    await group.getByLabel('Yes', { exact: true }).check();
    armed = true;
    await group.getByRole('button', { name: /^Send answer/ }).click();
    await expect.poll(() => held, { timeout: 15_000 }).toBeGreaterThan(0);
    await expect(line).toHaveAttribute('data-state', 'sending');
    expect(answers()).toHaveLength(1);
    // The browser asks before the page goes; the person leaves all the same.
    const asked: string[] = [];
    page.once('dialog', (dialog) => {
      asked.push(dialog.type());
      void dialog.accept();
    });
    armed = false;
    const seen: string[] = [];
    const t0 = Date.now();
    const at = () => String(Date.now() - t0).padStart(6);
    page.on('request', (r) => { if (!/\.(js|css|woff2?|svg|png|ico)(\?|$)/.test(r.url())) seen.push(`${at()} > ${r.method()} ${new URL(r.url()).pathname}`); });
    page.on('response', (r) => { if (!/\.(js|css|woff2?|svg|png|ico)(\?|$)/.test(r.url())) seen.push(`${at()} < ${r.status()} ${new URL(r.url()).pathname}`); });
    page.on('requestfailed', (r) => seen.push(`${at()} ! ${new URL(r.url()).pathname} ${r.failure()?.errorText}`));
    page.on('websocket', (ws) => { seen.push(`${at()} ws open ${new URL(ws.url()).pathname}`); ws.on('close', () => seen.push(`${at()} ws closed`)); ws.on('framesent', (f) => { try { seen.push(`${at()} ws > ${JSON.parse(String(f.payload)).type}`); } catch {} }); ws.on('framereceived', (f) => { try { seen.push(`${at()} ws < ${JSON.parse(String(f.payload)).type}`); } catch {} }); });
    page.on('console', (m) => seen.push(`${at()} console ${m.text().slice(0, 300)}`));
    page.on('pageerror', (e) => seen.push(`${at()} pageerror ${e.message}`));
    await page.addInitScript(() => {
      let last = '';
      const look = () => {
        const n = document.querySelector('[data-question-group] [data-testid=recipient-failure]');
        const line = document.querySelector('[data-question-group] .question-line');
        const b = n?.querySelector('button[aria-label="Ask again"]');
        const now = JSON.stringify([line?.getAttribute('data-state'), n?.textContent ?? null, b ? [(b as HTMLButtonElement).disabled, b.getAttribute('aria-disabled'), b.getAttribute('aria-busy')] : null]);
        if (now !== last) { last = now; console.log('LOOK ' + now); }
      };
      new MutationObserver(look).observe(document, { subtree: true, childList: true, attributes: true, characterData: true });
      for (const type of ['pointerdown', 'click'])
        document.addEventListener(type, (e) => console.log(`EVENT ${type} ${(e.target as Element).closest('button')?.getAttribute('aria-label')} ${e.isTrusted}`), true);
    });
    if (SLOW > 1) { const cdp = await reader.context.newCDPSession(page); await cdp.send('Emulation.setCPUThrottlingRate', { rate: SLOW }); }
    await page.reload();
    expect(asked).toEqual(['beforeunload']);
    const notice = group.getByTestId('recipient-failure');
    await expect(notice).toContainText(`${agent.name} · ${text.askNotDelivered}`, {
      timeout: 20_000,
    });
    await expect(line).toHaveAttribute('data-state', 'undelivered');
    expect(told()).toHaveLength(0);
    await notice.getByRole('button', { name: text.askAgain, exact: true }).click();
    seen.push(`${at()} PRESSED`);
    try {
      await expect.poll(() => told().length, { timeout: 20_000 }).toBe(1);
      const alerts = seen.filter((l) => /LOOK/.test(l) && /nothing was sent/.test(l));
      console.log(`ROUND ${round} ok ${at()} notices ${alerts.length}`);
    } catch (error) {
      console.log(`ROUND ${round} LOST\n${seen.join('\n')}\nROWS ${JSON.stringify(agent.rows()).slice(0, 2000)}\nHTML ${(await group.innerHTML()).slice(0, 4000)}\nASKS ${run(world, world.binaries.colab, ['threads', created.pageId, '--json']).slice(0, 3000)}`);
      throw error;
    }
  });
});
