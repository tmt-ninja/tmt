// qa-claude-2: #8174 on published files: Colab stops and starts, or changes its version, with pages open. Does each page come back by itself, with what was typed? Local only.
import { copyFileSync, renameSync } from 'node:fs';
import path from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import { pairBrowser, restartColab, startDoor } from '../acceptance/harness/browser.js';
import { expectLive, freePort, openPage, run } from '../acceptance/harness/ask.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';
const OLD = process.env.COLAB_BACK, NEW = process.env.COLAB_NEXT; test.skip(!OLD || !NEW, 'Set COLAB_BACK and COLAB_NEXT'); test.afterEach(disposeActiveWorlds);
const ROUNDS = 10;
for (const kind of ['stop and start on the old one', 'stop and start on the new one', 'the upgrade and back'] as const)
  test(`STOP ${kind}`, async () => {
    test.setTimeout(290_000);
    await withWorld(async (world) => {
      const live = path.dirname(world.binaries.colab); const put = (from: string) => { copyFileSync(`${from}/tmt-colab`, `${live}/tmt-colab.new`); renameSync(`${live}/tmt-colab.new`, `${live}/tmt-colab`); return run(world, `${live}/tmt-colab`, ['--version']).trim(); };
      const swap = kind === 'the upgrade and back'; console.log(`     starts on ${put(kind.includes('new one') ? NEW! : OLD!)}, ${run(world, `${live}/tmt`, ['--version']).trim().split('\n')[0]}`);
      const door = await startDoor(world, await freePort()); await restartColab(world, door, async () => { run(world, world.binaries.colab, ['settings', 'page-store', 'on', '--json']); });
      const colab = (args: string[]) => JSON.parse(run(world, world.binaries.colab, [...args, '--json'])); const make = (title: string) => { const m = colab(['page', 'create', '--title', title, '--no-open']); const { id } = colab(['block', 'insert', m.pageId, '--type', 'paragraph', '--text', 'start']).block ?? {}; return { ...m, id: id ?? colab(['block', 'ls', m.pageId]).blocks[0].id }; };
      const made = [make('Open for long'), make('Open for long, not typed in'), make('Just opened')]; const browsers: Awaited<ReturnType<typeof pairBrowser>>[] = []; for (let i = 0; i < 6; i++) browsers.push(await pairBrowser(world, `person${i}`));
      const wires = new Map<Page, string[]>(); const hear = (p: Page) => { const list: string[] = []; wires.set(p, list); const add = (x: string) => list.push(`${new Date().toISOString().slice(17, 23)}:${x}`); p.on('response', (r) => { if (r.status() >= 400) add(`${r.status()} ${new URL(r.url()).pathname.slice(0, 40)}`); }); p.on('requestfailed', (r) => add(`failed ${new URL(r.url()).pathname.slice(0, 40)}`)); };
      const text = (p: Page) => p.locator('main [data-block-id]').first(); let whole = 'start'; const back = { up: 0, down: 0, same: 0 }; const bad: string[] = []; const took: number[] = [];
      for (let n = 1; n <= (swap ? 2 * ROUNDS : ROUNDS); n++) {
        const way = !swap ? 'same' : n % 2 ? 'up' : 'down'; 
        // A device has a limit of requests a minute: five stops in 40 s reach it on every version. So each round has another device.
        const browser = browsers[n % browsers.length]!; const long = await openPage(door, browser, made[0]), quiet = await openPage(door, browser, made[1]); await expectLive(long); await expectLive(quiet); hear(long); hear(quiet); const type = async (t: string) => { whole += t; await long.keyboard.type(t); };
        await long.bringToFront(); await text(long).click(); await long.keyboard.press('Meta+ArrowRight'); await type(` a${n}`);
        const fresh = await openPage(door, browser, made[2]); hear(fresh); await expectLive(fresh); await long.bringToFront(); const pages: [string, Page][] = [['long', long], ['quiet', quiet], ['just opened', fresh]]; const moved: string[] = []; for (const [name, p] of pages) p.once('framenavigated', (f) => { if (f === p.mainFrame()) moved.push(name); });
        // The stop comes as soon as the last page is Live, as in the test that fails; a person types on.
        const seen: Record<string, string> = {}; let at = 0;
        await restartColab(world, door, async () => { at = Date.now(); await type(` b${n}`); if (swap) put(way === 'up' ? NEW! : OLD!); await long.waitForTimeout(1500); for (const [name, p] of pages) seen[name] = ((await p.locator('.page-attention').first().getAttribute('data-attention', { timeout: 300 }).catch(() => null)) ?? 'nothing yet'); });
        await type(` c${n}`); const state = await Promise.all(pages.map(async ([name, p]) => { try { await expect(p.locator('.page-connection .status-label')).toHaveText('Live', { timeout: 25_000 }); return ''; } catch { const says = (await p.locator('body').innerText().catch(() => '')).replace(/\s+/g, ' '); await p.screenshot({ path: `${process.env.COLAB_SHOTS}/stop-${kind.replace(/ /g, '-')}-${n}-${name}.png` }); const code = await p.locator('[data-failure-reference]').allInnerTexts().catch(() => []); const label = await p.locator('.status-label').allInnerTexts().catch(() => []); const notes = await p.locator('.page-attention, [role="alert"], [role="status"]').allInnerTexts().catch(() => []); return `${name}: label ${label.join('/')}, reference ${code.join('/') || 'none'}, notices ${notes.join(' / ').replace(/\s+/g, ' ').slice(0, 300)}, closes ${(wires.get(p) ?? []).slice(-8).join(' ')}; page ${says.slice(0, 120)}`; } }));
        took.push(Date.now() - at); const ended = state.filter(Boolean); let kept = 'kept';
        if (!ended.some((e) => e.startsWith('long'))) try { await expect(text(long)).toHaveText(whole, { timeout: 10_000 }); await expect.poll(() => colab(['block', 'get', made[0].pageId, made[0].id]).block.base, { timeout: 15_000 }).toBe(whole); } catch { kept = `TEXT WRONG: ${await text(long).innerText().catch(() => '?')} instead of ${whole}`; }
        if (ended.length || kept !== 'kept' || moved.length) { bad.push(`round ${n} ${way}`); console.log(`     FAULT round ${n} ${way}: not back: ${ended.join(' || ') || 'none'}; text ${kept}; navigated ${moved.join(', ') || 'none'}; after the stop ${JSON.stringify(seen)}`); } else back[way]++;
        if (ended.length) for (const [name, p] of pages) { await p.reload(); await expectLive(p, 45_000).catch(() => console.log(`     ${name}: not Live 45 s after a reload by hand`)); }
        if (ended.some((e) => e.startsWith('long'))) { const now = (await text(long).innerText()).trim(); console.log(`     after a reload by hand the text is ${now === whole ? 'whole' : `WRONG: ${now} instead of ${whole}`}`); whole = now; }
        for (const [, p] of pages) await p.close();
      }
      took.sort((a, b) => a - b); console.log(`${bad.length ? '     FAULT' : 'ok  '} STOP ${kind}: right ${swap ? `up ${back.up} of ${ROUNDS}, back ${back.down} of ${ROUNDS}` : `${back.same} of ${ROUNDS}`}, three pages each; from the stop to Live median ${took[took.length >> 1]} ms, longest ${took.at(-1)} ms`); expect(bad).toEqual([]);
    });
  });
