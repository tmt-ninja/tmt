// qa-claude-2: QA-402 (#9394): a Chat message, Enter, and the page loaded again 0 to 20 ms later: are its words anywhere, and never twice? Local only.
import { expect, test } from '@playwright/test';
import { pairBrowser, restartColab, startDoor } from '../acceptance/harness/browser.js';
import { createPage, expectLive, freePort, openChat, openPage, run } from '../acceptance/harness/ask.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';
const OUT = process.env.COLAB_GONE; test.skip(!OUT, 'Set COLAB_GONE'); test.afterEach(disposeActiveWorlds);
for (const how of ['typed as a person does', 'put in at once'] as const)
  test(`GONE ${how}`, async () => {
    test.setTimeout(290_000);
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort()); await restartColab(world, door, async () => { run(world, world.binaries.colab, ['settings', 'page-store', 'on', '--json']); }); const colab = (args: string[]) => JSON.parse(run(world, world.binaries.colab, [...args, '--json'])); const agent = await world.startAgent('maker');
      const browsers: Awaited<ReturnType<typeof pairBrowser>>[] = []; for (let i = 0; i < 4; i++) browsers.push(await pairBrowser(world, `p${i}`, { talk: true })); let kept = 0, n = 0; const gone: string[] = [], twice: string[] = [], places: Record<string, number> = {};
      await Promise.all(browsers.map(async (browser, lane) => { for (let i = 0; i < 6; i++) {
        const made = createPage(world, `Gone ${lane}-${i}`, '<p>Words.</p>', agent.pane); const page = await openPage(door, browser, made); page.setDefaultTimeout(15_000); await expectLive(page); page.on('dialog', (d) => void d.accept().catch(() => undefined)); const wait = [0, 0, 5, 10, 20, 0][i]!, mention = i % 2 === 0, word = `WORD-${lane}-${i}-end`, text = `${mention ? '@maker ' : ''}please read ${word}`; n++;
        await openChat(page); const box = page.getByTestId('chat-panel').getByRole('combobox', { name: 'Message', exact: true }); await box.click(); if (how === 'put in at once') await box.fill(text); else await page.keyboard.type(text, { delay: 35 });
        await page.keyboard.press('Enter'); if (wait) await page.waitForTimeout(wait); await page.evaluate(() => setTimeout(() => location.reload(), 0)).catch(() => undefined); await page.waitForTimeout(1500); await expectLive(page, 30_000); await openChat(page); await page.waitForTimeout(3500);
        const stored = JSON.stringify(colab(['threads', made.pageId])).split(word).length - 1; const input = (await page.getByTestId('chat-panel').getByRole('combobox', { name: 'Message', exact: true }).innerText().catch(() => '')).replace(/\s+/g, ' ').trim(); const panel = (await page.getByTestId('chat-panel').innerText()).replace(/\s+/g, ' '); const times = panel.split(word).length - 1; const place = input.includes(word) ? 'box' : panel.includes('Unconfirmed') && times ? 'unconfirmed' : times ? 'Chat' : 'NOWHERE'; places[place] = (places[place] ?? 0) + 1;
        if (!times) { gone.push(word); await page.screenshot({ path: `${OUT}/gone-${how.slice(0, 3)}-${lane}-${i}.png` }); console.log(`     GONE ${word} after ${wait} ms, ${mention ? 'with' : 'without'} a name; stored ${stored}; the box holds "${input}"; panel ${panel.slice(0, 240)}`); } else kept++; if (times > 1) { twice.push(word); console.log(`     TWICE ${word}: ${panel.slice(0, 400)}`); } await page.close();
      } })); console.log(`${gone.length || twice.length ? '     FAULT' : 'ok  '} GONE ${how}: kept ${kept} of ${n}, ${JSON.stringify(places)}, twice ${twice.length}`); expect([...gone, ...twice]).toEqual([]);
    });
  });
