// #9280 on an ordinary page of a published Colab: every answer needs COLAB_RTT ms; a sentence, two Enters, type on; and lines of text.
import { expect, test } from '@playwright/test';
import { writeFileSync } from 'node:fs';
import { pairBrowser, restartColab, startDoor } from '../acceptance/harness/browser.js';
import { expectLive, freePort, run } from '../acceptance/harness/ask.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';
const OUT = process.env.COLAB_ANSWER_TIME;
test.skip(!OUT, 'Set COLAB_ANSWER_TIME to a folder');
test.afterEach(disposeActiveWorlds);
const RTT = (process.env.COLAB_RTT ?? '0,100,200,300,500').split(',').map(Number);
const ROUNDS = 3;
const sleep = (ms: number) => new Promise((done) => setTimeout(done, ms));
const CASES = [
  { kind: 'two Enters', before: 'pause', gap: 60, key: 90 }, { kind: 'two Enters', before: 'flow', gap: 150, key: 90 },
  { kind: 'lines', before: 'fast', gap: 0, key: 25 },
  { kind: 'lines', before: 'usual', gap: 0, key: 90 },
];
test('an ordinary page whose answers need their time', async () => {
  test.setTimeout(330_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    await restartColab(world, door, async () => { run(world, world.binaries.colab, ['settings', 'page-store', 'on', '--json']); });
    const colab = (args: string[], input?: string) => JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
    expect(colab(['settings']).pageStore.state).toBe('on');
    const lanes = [];
    for (const rtt of RTT) {
      const pages = CASES.map((c) => {
        const made = colab(['page', 'create', '--title', `${rtt} ${c.kind} ${c.before} ${c.gap}`, '--no-open']);
        const { blockIds } = colab(['block', 'batch', made.pageId, '--file', '-'], JSON.stringify(Array.from({ length: ROUNDS }, (_, i) => ({ op: 'insert', type: 'paragraph', text: `Start${i}.` }))));
        return { ...c, rtt, made, blockIds };
      });
      lanes.push({ rtt, pages, who: await pairBrowser(world, `r${rtt}`) });
    }
    const table: any[] = [];
    await Promise.all(lanes.map(async ({ rtt, pages, who }) => {
      let sockets = 0, frames = 0; const posts: Record<string, number> = {};
      await who.context.routeWebSocket(/.*/, (tab) => {
        sockets++; const server = tab.connectToServer();
        tab.onMessage((m) => { frames++; setTimeout(() => server.send(m), rtt / 2); });
        server.onMessage((m) => setTimeout(() => tab.send(m), rtt / 2));
      });
      await who.context.route(/\/api\//, async (route) => {
        const r = route.request(); if (r.method() !== 'GET') { const at = new URL(r.url()).pathname.replace(/[0-9a-f-]{36}/g, 'ID'); posts[at] = (posts[at] ?? 0) + 1; }
        await sleep(rtt); await route.continue().catch(() => undefined);
      });
      const page = await who.context.newPage();
      for (const c of pages) {
        await page.goto(new URL(c.made.path, `${door.address}/`).href); await expectLive(page, 30_000);
        for (let i = 0; i < ROUNDS; i++) {
          await page.locator(`[data-block-id="${c.blockIds[i]}"]`).click({ timeout: 10_000 }); await page.keyboard.press(process.platform === 'darwin' ? 'Meta+ArrowRight' : 'End');
          await sleep(300 + rtt);
          if (c.kind === 'two Enters') {
            await page.keyboard.type(' the end of it', { delay: c.key }); if (c.before === 'pause') await sleep(330);
            await page.keyboard.press('Enter'); await sleep(c.gap); await page.keyboard.press('Enter'); await sleep(c.gap);
            await page.keyboard.type(`next${i}`, { delay: c.key });
          } else for (const [n, line] of [' alpha one two', 'beta', 'gamma four five', 'delta', 'epsilon six'].entries()) {
            if (n) await page.keyboard.press('Enter'); await page.keyboard.type(line, { delay: c.key });
          }
          await sleep(600 + 2 * rtt);
        }
        await sleep(1500 + 4 * rtt);
        const said = (await page.locator('[role="alert"], [role="status"]').allInnerTexts()).map((s) => s.trim()).filter((s) => s.length > 20).join(' / ');
        const seen = await page.locator('[data-block-id]').evaluateAll((every) => every.map((b) => (b.querySelector('[contenteditable]') ?? b).textContent));
        table.push({ ...c, said, seen });
      }
      console.log(`way ${rtt} ms: sockets ${sockets}, messages of the tab ${frames}, requests ${JSON.stringify(posts)}`);
    }));
    const rows = table.map(({ made, blockIds, seen, ...c }) => {
      const texts: string[] = colab(['block', 'ls', made.pageId]).blocks.map(({ text }: any) => text?.s ?? text ?? '');
      const wrong: string[] = [];
      for (let i = 0; i < ROUNDS; i++) {
        const s = texts.findIndex((t) => t.startsWith(`Start${i}.`)), e = texts.findIndex((t) => t.startsWith(`Start${i + 1}.`));
        const part = texts.slice(s, e < 0 ? undefined : e);
        const want = c.kind === 'two Enters' ? [`Start${i}. the end of it`, '', `next${i}`] : [`Start${i}. alpha one two`, 'beta', 'gamma four five', 'delta', 'epsilon six'];
        if (JSON.stringify(part) !== JSON.stringify(want)) wrong.push(JSON.stringify(part));
      }
      return { ...c, right: ROUNDS - wrong.length, of: ROUNDS, wrong, seenDiffers: JSON.stringify(seen) !== JSON.stringify(texts) };
    }).sort((a, b) => a.rtt - b.rtt);
    for (const r of rows) console.log(`answer ${JSON.stringify(r)}`);
    writeFileSync(`${OUT}/answer-time-${process.env.COLAB_LABEL ?? 'x'}.json`, JSON.stringify(rows, null, 1));
    expect(rows).toHaveLength(RTT.length * CASES.length);
  });
});
