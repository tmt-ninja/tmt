// qa-claude-2: words typed into a line that an agent deletes, page loaded again soon after: where are they? Local only.
import { execFile } from 'node:child_process'; import { randomUUID } from 'node:crypto'; import { promisify } from 'node:util';
import { test } from '@playwright/test';
import { pairBrowser, restartColab, startDoor } from '../acceptance/harness/browser.js';
import { expectLive, freePort, run } from '../acceptance/harness/ask.js';
import { textEnd } from '../acceptance/harness/structured-page.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';
test.skip(!process.env.COLAB_PUTBACK); test.afterEach(disposeActiveWorlds);
test('PUTBACK a reload soon after the delete', async () => { test.setTimeout(200_000); await withWorld(async (world) => {
  const door = await startDoor(world, await freePort()); await restartColab(world, door, async () => { run(world, world.binaries.colab, ['settings', 'page-store', 'on', '--json']); }); const { TMT_AGENT: _, ...env } = world.env();
  const colab = async (args: string[], input = '') => { const p = promisify(execFile)(world.binaries.colab, [...args, '--json'], { env }); p.child.stdin!.end(input); return JSON.parse((await p).stdout) as any; }; const words = (b: any) => (typeof b.text === 'object' ? b.text?.s : b.text) ?? ''; const { context } = await pairBrowser(world, 'person');
  for (const wait of [0, 100, 300, 600, 1000, 2000, 5000]) { const id = randomUUID(); const made = await colab(['page', 'create', '--title', `Back ${wait}`, '--no-open']); await colab(['block', 'batch', made.pageId, '--file', '-'], JSON.stringify([{ op: 'insert', type: 'paragraph', id, text: 'My line:' }, { op: 'insert', type: 'paragraph', id: randomUUID(), text: 'Other' }]));
    const page = await context.newPage(); await page.goto(new URL(made.path, `${door.address}/`).href); await expectLive(page); await page.locator('main [data-block-id]').first().click(); await page.keyboard.press(textEnd); await page.keyboard.type(' before the delete', { delay: 30 }); const gone = colab(['block', 'delete', made.pageId, id]); await page.keyboard.type(' and some words after it', { delay: 30 }); await gone;
    const see = async () => (await page.locator('main').innerText()).replace(/\s+/g, ' ').slice(0, 260); let asked = ''; page.on('dialog', (d) => { asked = d.type(); void d.accept(); }); const all = async () => (await colab(['block', 'ls', made.pageId, '--all'])).blocks.map(words); await page.waitForTimeout(wait); const before = await see(); await page.reload(); await expectLive(page); await page.waitForTimeout(4000); const after = await see(), kept = await all(); const where = after.includes('words after it') ? 'offered on the page' : kept.some((t: string) => t.includes('words after it')) ? 'in the deleted block' : 'NOWHERE';
    console.log(`putback reload ${wait} ms after the last key: ${where}; the browser asked ${asked || 'nothing'}; before ${before} | after ${after} | stored ${JSON.stringify(kept)}`); await page.close(); }
}); });
