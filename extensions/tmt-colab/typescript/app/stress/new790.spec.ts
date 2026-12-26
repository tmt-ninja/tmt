// qa-claude-2: QA-096 and QA-098, Chat of two tabs and two devices, on published files. Local only.
import { execFile } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { promisify } from 'node:util';
import { expect, test, type Page } from '@playwright/test';
import { pairBrowser, restartColab, startDoor } from '../acceptance/harness/browser.js';
import { expectLive, freePort, openChat, run } from '../acceptance/harness/ask.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';
const OUT = process.env.COLAB_790;
test.skip(!OUT, 'Set COLAB_790 to a folder');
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
  const open = new Set<any>(); const at = { away: false, opened: 0, free: 0 };
  await page.routeWebSocket(/\/sync/, (tab) => {
    if (at.away) return void tab.close({ code: 1011 });
    const server = tab.connectToServer(); open.add(tab); at.opened++;
    const gone = () => open.delete(tab);
    tab.onMessage((m) => { const size = m.length; at.free = Math.max(at.free, Date.now()) + (rate ? (size / rate) * 1000 : 0); setTimeout(() => { if (open.has(tab)) server.send(m); }, at.free - Date.now() + ms); });
    server.onMessage((m) => setTimeout(() => { if (open.has(tab)) tab.send(m); }, ms));
    tab.onClose((code, reason) => { gone(); void server.close({ code, reason }); }); server.onClose((code, reason) => { gone(); void tab.close({ code, reason }); });
  });
  return { cut: async () => { at.away = true; for (const tab of [...open]) { open.delete(tab); await tab.close({ code: 1011 }); } }, back: () => { at.away = false; }, at };
}
const clean = (x: string) => x.replace(/[\u200b\ufeff]/g, '').replace(/\n$/, '').trim();
const chat = (page: Page) => page.getByTestId('chat-panel'); const entries = (page: Page) => chat(page).getByTestId('comment-entry');
const say = async (page: Page, words: string) => { const box = chat(page).getByRole('combobox', { name: 'Message', exact: true }); await box.click(); for (const [i, l] of words.split('\n').entries()) { if (i) await page.keyboard.press('Shift+Enter'); await page.keyboard.type(l); } await chat(page).getByRole('button', { name: /^(?:Send|Comment)$/ }).click(); };
const order = async (page: Page, said: string[]) => { const all = await entries(page).allInnerTexts(); return all.map((t) => said.findIndex((s) => t.includes(s.split('\n')[0]!))); };
const lastSeen = (page: Page) => entries(page).last().evaluate((n) => { const r = n.getBoundingClientRect(); let box: Element | null = n.parentElement; while (box && box.scrollHeight <= box.clientHeight + 1) box = box.parentElement; const b = (box ?? document.documentElement).getBoundingClientRect(); return r.bottom <= b.bottom + 4 && r.bottom > b.top; });

test('QA-096 the first messages of two tabs, sent at once', async () => {
  test.setTimeout(120_000);
  await withWorld(async (world) => {
    const { door, make } = await start(world); const faults: string[] = []; const lanes = []; for (const n of [1, 2]) lanes.push((await pairBrowser(world, `t${n}`)).context); let done = 0;
    await Promise.all(lanes.map(async (context, l) => { for (let r = 0; r < 5; r++) {
      const made = await make(`Two tabs ${l}-${r}`, [{ op: 'insert', type: 'paragraph', id: randomUUID(), text: 'Text' }]); const said = [`First tab ${l}${r}.`, `Second tab ${l}${r}.`]; const tabs: Page[] = [];
      for (const _ of said) { const page = await context.newPage(); page.setDefaultTimeout(10_000); await line(page, 300); await page.goto(new URL(made.path, `${door.address}/`).href); await expectLive(page, 20_000); await openChat(page); tabs.push(page); }
      await Promise.all(tabs.map(async (tab, i) => { await tab.waitForTimeout(i * r * 60); await say(tab, said[i]!); }));
      for (const round of ['before', 'after']) { if (round === 'after') for (const tab of tabs) { await tab.reload(); await openChat(tab); } for (const [i, tab] of tabs.entries()) { const ok = await expect.poll(async () => [...(await order(tab, said))].sort().join(), { timeout: 15_000 }).toBe('0,1').then(() => true, () => false); const says = clean(await chat(tab).innerText()); if (!ok || /Not sent/.test(says)) { faults.push(`${l}-${r} ${round} the reload, tab ${i + 1}`); console.log(`     FAULT ${l}-${r} ${round} the reload, tab ${i + 1}: ${says.replace(/\s+/g, ' ').slice(0, 260)}`); } } }
      done++; for (const tab of tabs) await tab.close({ runBeforeUnload: false }); } }));
    console.log(`${faults.length ? '     FAULT' : 'ok  '} QA-096 ${done} rounds, faults ${faults.length}`); expect(faults).toEqual([]);
  });
});

test('QA-098 messages of two devices, in the order they were sent, each new one in view', async () => {
  test.setTimeout(200_000);
  await withWorld(async (world) => {
    const { door, make } = await start(world); const faults: string[] = []; let line2: Promise<unknown> = Promise.resolve(); const pairNext = (name: string) => { const mine = line2.then(() => pairBrowser(world, name)); line2 = mine.catch(() => undefined); return mine; };
    const lane = async (l: number) => { for (let r = 0; r < 5; r++) {
      const id = `${l}${r}`; const fault = (x: string) => { faults.push(x); console.log(`     FAULT ${id}: ${x}`); }; const made = await make(`Two devices ${id}`, [{ op: 'insert', type: 'paragraph', id: randomUUID(), text: 'Text' }]); const pages: Page[] = [];
      for (const [name, width, height] of [['phone', 390, 844], ['laptop', 1280, 800]] as const) { const page = await (await pairNext(`${name}${id}`)).context.newPage(); page.setDefaultTimeout(10_000); await page.setViewportSize({ width, height }); await page.goto(new URL(made.path, `${door.address}/`).href); await expectLive(page, 20_000); await openChat(page); pages.push(page); }
      const said: string[] = []; const want = () => said.map((_, i) => i).join();
      const check = async (when: string, view = true) => { for (const [i, page] of pages.entries()) { const right = await expect.poll(async () => (await order(page, said)).join(), { timeout: 12_000 }).toBe(want()).then(() => true, () => false); if (!right) fault(`${when}, ${i ? 'laptop' : 'phone'}: order ${(await order(page, said)).join()}`); await page.waitForTimeout(400); if (view && !(await lastSeen(page))) fault(`${when}, ${i ? 'laptop' : 'phone'}: the new message is out of view`); } };
      for (let n = 0; n < 6; n++) { said.push(`Words number ${n} of ${id}.\nline two\nline three\nline four\nline five`); await say(pages[n % 2]!, said.at(-1)!); await check(`message ${n + 1}`); }
      const phone = pages[0]!; await entries(phone).first().scrollIntoViewIfNeeded(); const cb = (await chat(phone).boundingBox())!; await phone.mouse.move(cb.x + cb.width / 2, cb.y + cb.height / 2); await phone.mouse.wheel(0, -3000); await phone.waitForTimeout(700); const at = async () => Math.round((await entries(phone).first().boundingBox())!.y); const before = await at(); const jump = chat(phone).getByRole('button', { name: /New message/i }).or(chat(phone).getByText(/^New messages?$/)).first();
      said.push(`Words number 6 of ${id}.\nline two`); await say(pages[1]!, said.at(-1)!); if (!(await jump.waitFor({ timeout: 8000 }).then(() => true, () => false))) fault('no "New messages" on the phone'); if ((await at()) !== before) fault(`the phone moved ${(await at()) - before} px`); if (r === 0 && l === 1) await phone.screenshot({ path: `${OUT}/qa098-phone.png` });
      await jump.click().catch(() => fault('"New messages" cannot be pressed')); await phone.waitForTimeout(900); await check('after "New messages"'); for (const page of pages) { await page.reload(); await openChat(page); } await check('after the reload'); for (const page of pages) await page.context().close();
    } };
    await Promise.all([1, 2].map(lane)); console.log(`${faults.length ? '     FAULT' : 'ok  '} QA-098 10 rounds, faults ${faults.length}`); expect(faults).toEqual([]);
  });
});
