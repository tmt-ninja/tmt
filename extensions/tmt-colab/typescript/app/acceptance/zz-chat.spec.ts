// qa-claude-2: does every agent named get the words when the line breaks or the page is loaded again at once? Counts only. Local only.
import { randomUUID } from 'node:crypto';
import { expect, test } from '@playwright/test';
import { pairBrowser, restartColab, startDoor } from '../acceptance/harness/browser.js';
import { annotationInput, createPage, expectLive, freePort, openChat, openPage, run, selectInRenderer } from '../acceptance/harness/ask.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';
test.skip(!process.env.COLAB_ASKS, 'Set COLAB_ASKS');
test.afterEach(disposeActiveWorlds);
const ROUNDS = 4;
test('asks when the line breaks or the page is loaded again', async () => {
  test.setTimeout(200_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort()); await restartColab(world, door, async () => { run(world, world.binaries.colab, ['settings', 'page-store', 'on', '--json']); });
    const colab = (args: string[], input?: string, pane?: string) => JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input, pane));
    let line: Promise<unknown> = Promise.resolve(); const pairNext = (name: string) => { const mine = line.then(() => pairBrowser(world, name, { talk: true })); line = mine.catch(() => undefined); return mine; };
    const lane = async (kind: 'comment, 6 s offline' | 'chat, 6 s offline' | 'comment, loaded again' | 'chat, loaded again' | 'answer, loaded again', n: number) => {
      const alpha = await world.startAgent(`a${n}`), beta = await world.startAgent(`b${n}`); const answer = kind.startsWith('answer'), chat = kind.startsWith('chat'), offline = kind.endsWith('offline');
      const ids = Array.from({ length: ROUNDS }, () => randomUUID() as string);
      let made: any;
      if (answer) { made = colab(['page', 'create', '--title', `Lane ${n}`, '--no-open'], undefined, alpha.pane); colab(['block', 'batch', made.pageId, '--file', '-'], JSON.stringify(ids.map((id, i) => ({ op: 'insert', type: 'question', id, text: `Q${i}`, props: { kind: 'single', choices: [`WORD-${n}-${i}-`, 'No'], description: 'Why.' } }))), alpha.pane); }
      else made = createPage(world, `Lane ${n}`, ids.map((_, i) => `<p id="p${i}">Passage number ${i} of this page.</p>`).join(''), alpha.pane);
      const browser = await pairNext(`person${n}`); const page = await openPage(door, browser, made); await expectLive(page);
      let asked = 0; page.on('dialog', (d: any) => { asked++; void (d.type() === 'beforeunload' ? d.dismiss() : d.accept()); });
      const got = (agent: any, word: string) => agent.received().filter((r: any) => { const all = [...String(r.message).matchAll(/WORD-\d+-\d+-/g)].map((m) => m[0]); return all.at(-1) === word; }).length;
      const out: string[] = [];
      for (let i = 0; i < ROUNDS; i++) {
        const word = `WORD-${n}-${i}-`; const both = `@${alpha.name} @${beta.name} `; let send: () => Promise<void>;
        if (answer) { const card = page.locator(`[data-block-id="${ids[i]}"]`); await card.getByLabel(word, { exact: true }).check(); send = () => card.getByRole('button', { name: 'Send', exact: true }).click(); }
        else if (chat) { await openChat(page); const input = page.getByTestId('chat-panel').getByRole('combobox', { name: 'Message', exact: true }); await input.fill(both + word); send = () => input.press('Enter'); }
        else { await selectInRenderer(page, `#p${i}`); await page.getByTestId('selection-ask').click(); const input = await annotationInput(page.getByRole('dialog', { name: 'Annotate selection' })); await input.fill(both + word); send = () => input.press('Enter'); }
        const before = asked; if (offline) await page.context().setOffline(true); await send();
        if (offline) { await page.waitForTimeout(6000); await page.context().setOffline(false); } else { await page.waitForTimeout([0, 40, 120, 300][i]!); await page.evaluate(() => setTimeout(() => location.reload(), 0)).catch(() => undefined); }
        await page.waitForTimeout(9000); const says = (await page.locator('body').innerText()).match(/Delivery unconfirmed|Ask again|Send now|Retry|could not be reached|Not sent/g) ?? [];
        const stored = JSON.stringify(colab(['threads', made.pageId])).includes(word);
        out.push(`${stored ? 'stored' : 'NOT STORED'}, ${answer ? `maker ${got(alpha, word)}` : `a ${got(alpha, word)} b ${got(beta, word)}`}, asked ${asked - before}, page says: ${[...new Set(says)].join(' + ') || '-'}`);
        await page.reload(); await expectLive(page, 20_000);
      }
      await page.waitForTimeout(6000);
      for (const [i, o] of out.entries()) console.log(`asks ${kind}, round ${i + 1}: ${o}; at the end ${answer ? `maker ${got(alpha, `WORD-${n}-${i}-`)}` : `a ${got(alpha, `WORD-${n}-${i}-`)} b ${got(beta, `WORD-${n}-${i}-`)}`}`);
    };
    const done = await Promise.allSettled((['comment, 6 s offline', 'chat, 6 s offline', 'comment, loaded again', 'chat, loaded again', 'answer, loaded again'] as const).map(lane));
    for (const d of done) if (d.status === 'rejected') console.log(`asks lane stopped: ${String(d.reason).replace(/\s+/g, ' ').slice(0, 300)}`);
    expect(done.filter((d) => d.status === 'rejected')).toHaveLength(0);
  });
});

test('ASKS close: loaded again within 0 to 300 ms, what stands where', async () => {
  test.setTimeout(200_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort()); await restartColab(world, door, async () => { run(world, world.binaries.colab, ['settings', 'page-store', 'on', '--json']); });
    const colab = (args: string[], input?: string, pane?: string) => JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input, pane));
    let line: Promise<unknown> = Promise.resolve(); const pairNext = (name: string) => { const mine = line.then(() => pairBrowser(world, name, { talk: true })); line = mine.catch(() => undefined); return mine; };
    const lane = async (kind: 'comment, 6 s offline' | 'chat, 6 s offline' | 'comment, loaded again' | 'chat, loaded again' | 'answer, loaded again', n: number) => {
      const alpha = await world.startAgent(`a${n}`), beta = await world.startAgent(`b${n}`); const answer = kind.startsWith('answer'), chat = kind.startsWith('chat'), offline = kind.endsWith('offline');
      const ids = Array.from({ length: 6 }, () => randomUUID() as string);
      let made: any;
      if (answer) { made = colab(['page', 'create', '--title', `Lane ${n}`, '--no-open'], undefined, alpha.pane); colab(['block', 'batch', made.pageId, '--file', '-'], JSON.stringify(ids.map((id, i) => ({ op: 'insert', type: 'question', id, text: `Q${i}`, props: { kind: 'single', choices: [`WORD-${n}-${i}-`, 'No'], description: 'Why.' } }))), alpha.pane); }
      else made = createPage(world, `Lane ${n}`, ids.map((_, i) => `<p id="p${i}">Passage number ${i} of this page.</p>`).join(''), alpha.pane);
      const browser = await pairNext(`person${n}`); const page = await openPage(door, browser, made); await expectLive(page);
      let asked = 0; page.on('dialog', (d: any) => { asked++; void (d.type() === 'beforeunload' ? d.dismiss() : d.accept()); });
      const got = (agent: any, word: string) => agent.received().filter((r: any) => { const all = [...String(r.message).matchAll(/WORD-\d+-\d+-/g)].map((m) => m[0]); return all.at(-1) === word; }).length;
      const out: string[] = []; const waits = n === 4 ? [0, 40, 80, 120, 200, 300] : [0, 0, 5, 10, 20, 0];
      for (let i = 0; i < 6; i++) {
        const word = `WORD-${n}-${i}-`; const both = `@${alpha.name} @${beta.name} `; let send: () => Promise<void>;
        if (answer) { const card = page.locator(`[data-block-id="${ids[i]}"]`); await card.getByLabel(word, { exact: true }).check(); send = () => card.getByRole('button', { name: 'Send', exact: true }).click(); }
        else if (chat) { await openChat(page); const input = page.getByTestId('chat-panel').getByRole('combobox', { name: 'Message', exact: true }); await input.fill(both + word); send = () => input.press('Enter'); }
        else { await selectInRenderer(page, `#p${i}`); await page.getByTestId('selection-ask').click(); const input = await annotationInput(page.getByRole('dialog', { name: 'Annotate selection' })); await input.fill(both + word); send = () => input.press('Enter'); }
        const before = asked; if (offline) await page.context().setOffline(true); await send();
        if (offline) { await page.waitForTimeout(6000); await page.context().setOffline(false); } else { await page.waitForTimeout(waits[i % waits.length]!); await page.evaluate(() => setTimeout(() => location.reload(), 0)).catch(() => undefined); }
        await page.waitForTimeout(9000); const says = (await page.locator('body').innerText()).match(/Delivery unconfirmed|Ask again|Send now|Retry|could not be reached|Not sent/g) ?? [];
        const stored = JSON.stringify(colab(['threads', made.pageId])).includes(word);
        out.push(`${stored ? 'stored' : 'NOT STORED'}, ${answer ? `maker ${got(alpha, word)}` : `a ${got(alpha, word)} b ${got(beta, word)}`}, asked ${asked - before}, page says: ${[...new Set(says)].join(' + ') || '-'}`);
        const looked: string[] = []; if (chat || !stored) { if (chat) await openChat(page); else await page.locator('.tmt-side-rail').getByRole('button', { name: /^Comments/ }).click({ timeout: 5000 }).catch(() => undefined); await page.waitForTimeout(1500); looked.push((await page.locator('.tmt-side-panel:not([hidden])').allInnerTexts()).join(' ').replace(/\s+/g, ' ').slice(0, 6000)); await page.screenshot({ path: `${process.env.COLAB_ASKS}/gone-${chat ? 'chat' : 'comment'}-${i}.png` }); }
        const boxes = await page.locator('[role="combobox"][contenteditable="true"], [role="combobox"][contenteditable=""]').allInnerTexts(); const card = answer ? (await page.locator(`[data-block-id="${ids[i]}"]`).innerText()).replace(/\s+/g, ' ').slice(0, 220) : '';
        if (answer && (i === 1 || i === 2)) await page.screenshot({ path: `${process.env.COLAB_ASKS}/answer-${i}.png` });
        out[out.length - 1] += `; after ${waits[i % waits.length]} ms; in a box: ${boxes.some((x) => x.includes(word))}; on the page: ${(await page.locator('body').innerText()).includes(word)}${looked.length ? `; panel has it ${looked[0]!.split(word).length - 1} times, unconfirmed ${/Unconfirmed messages/.test(looked[0]!) && looked[0]!.split('Unconfirmed messages')[1]!.split('Dismiss notice').slice(0, -1).some((x) => x.includes(word))}` : ''}${answer ? `; card: ${card}` : ''}`;
        if (!stored && !answer) { const input = page.getByRole('combobox', { name: 'Message', exact: true }).last(); if (await input.count()) await input.fill('').catch(() => undefined); }
        await page.reload(); await expectLive(page, 20_000).catch(async (e: Error) => { await page.screenshot({ path: `${process.env.COLAB_ASKS}/not-live-${n}.png` }); console.log(`asks ${kind}: NOT LIVE after round ${i + 1}, ${page.url().slice(-60)}: ${(await page.locator('body').innerText()).replace(/\s+/g, ' ').slice(0, 300)} / ${out.join(' // ').slice(0, 600)}`); throw e; });
      }
      await page.waitForTimeout(6000);
      for (const [i, o] of out.entries()) console.log(`asks ${kind}, round ${i + 1}: ${o}; at the end ${answer ? `maker ${got(alpha, `WORD-${n}-${i}-`)}` : `a ${got(alpha, `WORD-${n}-${i}-`)} b ${got(beta, `WORD-${n}-${i}-`)}`}`);
    };
    const done = await Promise.allSettled((['chat, loaded again', 'chat, loaded again', 'chat, loaded again', 'chat, loaded again'] as const).map((k, n) => (k.endsWith('offline') ? Promise.resolve() : lane(k, n))));
    for (const d of done) if (d.status === 'rejected') console.log(`asks lane stopped: ${String(d.reason).replace(/\s+/g, ' ').slice(0, 300)}`);
    expect(done.filter((d) => d.status === 'rejected')).toHaveLength(0);
  });
});

test('ASKS slow line, and a pause before Enter', async () => {
  test.setTimeout(200_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort()); await restartColab(world, door, async () => { run(world, world.binaries.colab, ['settings', 'page-store', 'on', '--json']); });
    const colab = (args: string[], input?: string, pane?: string) => JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input, pane));
    let line: Promise<unknown> = Promise.resolve(); const pairNext = (name: string) => { const mine = line.then(() => pairBrowser(world, name, { talk: true })); line = mine.catch(() => undefined); return mine; };
    const lane = async (kind: 'comment, 6 s offline' | 'chat, 6 s offline' | 'comment, loaded again' | 'chat, loaded again' | 'answer, loaded again', n: number) => {
      const alpha = await world.startAgent(`a${n}`), beta = await world.startAgent(`b${n}`); const answer = kind.startsWith('answer'), chat = kind.startsWith('chat'), offline = kind.endsWith('offline');
      const ids = Array.from({ length: 6 }, () => randomUUID() as string);
      let made: any;
      if (answer) { made = colab(['page', 'create', '--title', `Lane ${n}`, '--no-open'], undefined, alpha.pane); colab(['block', 'batch', made.pageId, '--file', '-'], JSON.stringify(ids.map((id, i) => ({ op: 'insert', type: 'question', id, text: `Q${i}`, props: { kind: 'single', choices: [`WORD-${n}-${i}-`, 'No'], description: 'Why.' } }))), alpha.pane); }
      else made = createPage(world, `Lane ${n}`, ids.map((_, i) => `<p id="p${i}">Passage number ${i} of this page.</p>`).join(''), alpha.pane);
      const browser = await pairNext(`person${n}`); const rtt = chat ? 0 : 300; if (rtt) {
        await browser.context.routeWebSocket(/.*/, (tab: any) => { const server = tab.connectToServer(); tab.onMessage((m: any) => { setTimeout(() => { try { server.send(m); } catch { /* the page has gone */ } }, rtt / 2); }); server.onMessage((m: any) => { setTimeout(() => { try { tab.send(m); } catch { /* the page has gone */ } }, rtt / 2); }); });
        await browser.context.route(/\/api\//, async (route: any) => { await new Promise((d) => setTimeout(d, rtt)); await route.continue().catch(() => undefined); });
      }
      const page = await openPage(door, browser, made); await expectLive(page);
      let asked = 0; page.on('dialog', (d: any) => { asked++; void (d.type() === 'beforeunload' ? d.dismiss() : d.accept()); });
      const got = (agent: any, word: string) => agent.received().filter((r: any) => { const all = [...String(r.message).matchAll(/WORD-\d+-\d+-/g)].map((m) => m[0]); return all.at(-1) === word; }).length;
      const out: string[] = []; const waits = kind.startsWith('chat') ? [0, 5, 0, 10, 20, 0] : [80, 200, 400, 700, 1000, 1500];
      for (let i = 0; i < 6; i++) {
        const word = `WORD-${n}-${i}-`; const both = `@${alpha.name} @${beta.name} `; let send: () => Promise<void>;
        if (answer) { const card = page.locator(`[data-block-id="${ids[i]}"]`); await card.getByLabel(word, { exact: true }).check(); send = () => card.getByRole('button', { name: 'Send', exact: true }).click(); }
        else if (chat) { await openChat(page); const input = page.getByTestId('chat-panel').getByRole('combobox', { name: 'Message', exact: true }); await input.fill(both + word); await page.waitForTimeout(1500); send = () => input.press('Enter'); }
        else { await selectInRenderer(page, `#p${i}`); await page.getByTestId('selection-ask').click(); const input = await annotationInput(page.getByRole('dialog', { name: 'Annotate selection' })); await input.fill(both + word); send = () => input.press('Enter'); }
        const before = asked; if (offline) await page.context().setOffline(true); await send();
        if (offline) { await page.waitForTimeout(6000); await page.context().setOffline(false); } else { await page.waitForTimeout(waits[i % waits.length]!); await page.evaluate(() => setTimeout(() => location.reload(), 0)).catch(() => undefined); }
        await page.waitForTimeout(9000); const says = (await page.locator('body').innerText()).match(/Delivery unconfirmed|Ask again|Send now|Retry|could not be reached|Not sent/g) ?? [];
        const stored = JSON.stringify(colab(['threads', made.pageId])).includes(word);
        out.push(`${stored ? 'stored' : 'NOT STORED'}, ${answer ? `maker ${got(alpha, word)}` : `a ${got(alpha, word)} b ${got(beta, word)}`}, asked ${asked - before}, page says: ${[...new Set(says)].join(' + ') || '-'}`);
        const looked: string[] = []; if (!stored) { if (chat) await openChat(page); else await page.locator('.tmt-side-rail').getByRole('button', { name: /^Comments/ }).click({ timeout: 5000 }).catch(() => undefined); await page.waitForTimeout(1500); looked.push((await page.locator('.tmt-side-panel:not([hidden])').allInnerTexts()).join(' ').replace(/\s+/g, ' ').slice(0, 260)); await page.screenshot({ path: `${process.env.COLAB_ASKS}/gone-${chat ? 'chat' : 'comment'}-${i}.png` }); }
        const boxes = await page.locator('[role="combobox"][contenteditable="true"], [role="combobox"][contenteditable=""]').allInnerTexts(); const card = answer ? (await page.locator(`[data-block-id="${ids[i]}"]`).innerText()).replace(/\s+/g, ' ').slice(0, 220) : '';
        if (answer && (i === 1 || i === 2)) await page.screenshot({ path: `${process.env.COLAB_ASKS}/answer-${i}.png` });
        out[out.length - 1] += `; after ${waits[i % waits.length]} ms; in a box: ${boxes.some((x) => x.includes(word))}; on the page: ${(await page.locator('body').innerText()).includes(word)}${looked.length ? `; panel: ${looked[0]}` : ''}${answer ? `; card: ${card}` : ''}`;
        if (!stored && !answer) { const input = page.getByRole('combobox', { name: 'Message', exact: true }).last(); if (await input.count()) await input.fill('').catch(() => undefined); }
        await page.reload(); await expectLive(page, 20_000).catch(async (e: Error) => { await page.screenshot({ path: `${process.env.COLAB_ASKS}/not-live-${n}.png` }); console.log(`asks ${kind}: NOT LIVE after round ${i + 1}, ${page.url().slice(-60)}: ${(await page.locator('body').innerText()).replace(/\s+/g, ' ').slice(0, 300)} / ${out.join(' // ').slice(0, 600)}`); throw e; });
      }
      await page.waitForTimeout(6000);
      for (const [i, o] of out.entries()) console.log(`asks ${kind}, round ${i + 1}: ${o}; at the end ${answer ? `maker ${got(alpha, `WORD-${n}-${i}-`)}` : `a ${got(alpha, `WORD-${n}-${i}-`)} b ${got(beta, `WORD-${n}-${i}-`)}`}`);
    };
    const done = await Promise.allSettled((['comment, 6 s offline', 'chat, 6 s offline', 'comment, loaded again', 'chat, loaded again', 'answer, loaded again'] as const).map((k, n) => (k.endsWith('offline') ? Promise.resolve() : lane(k, n))));
    for (const d of done) if (d.status === 'rejected') console.log(`asks lane stopped: ${String(d.reason).replace(/\s+/g, ' ').slice(0, 300)}`);
    expect(done.filter((d) => d.status === 'rejected')).toHaveLength(0);
  });
});
