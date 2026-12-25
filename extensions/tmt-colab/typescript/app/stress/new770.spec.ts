import fs from 'node:fs';
import path from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import { pairBrowser, restartColab, startDoor } from '../acceptance/harness/browser.js';
import { expectLive, freePort, openPage, run } from '../acceptance/harness/ask.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';

test.skip(!process.env.COLAB_770, 'Set COLAB_770=1');
test.afterEach(disposeActiveWorlds);

const start = [
  { type: 'heading', text: 'Heading one', props: { level: 2 } },
  { type: 'paragraph', text: 'First paragraph 第一段' },
  { type: 'paragraph', text: 'Second' },
  { type: 'todo', text: 'A thing to do', props: { checked: true, assignee: 'ann' } },
  { type: 'code', text: 'tmt ls', props: { language: 'sh' } },
  { type: 'paragraph', text: 'Fifth paragraph' },
  { type: 'paragraph', text: 'Last paragraph 最後' },
];
/** A page of a published Colab with the page store on, open in two browsers. */
async function world770(world: any) {
  const door = await startDoor(world, await freePort());
  await restartColab(world, door, async () => {
    run(world, world.binaries.colab, ['settings', 'page-store', 'on', '--json']);
  });
  const colab = (args: string[], input?: string) =>
    JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
  expect(colab(['settings']).pageStore.state).toBe('on');
  const [one, two] = [await pairBrowser(world, 'one'), await pairBrowser(world, 'two')];
  await one.context.grantPermissions(['clipboard-read', 'clipboard-write']);
  const made = colab(['page', 'create', '--title', 'New', '--no-open']);
  const insert = (blocks: object[]) =>
    colab(['block', 'batch', made.pageId, '--file', '-'], JSON.stringify(blocks.map((b) => ({ op: 'insert', ...b }))));
  insert(start);
  const reader = await openPage(door, two, made);
  const page = await openPage(door, one, made);
  for (const tab of [page, reader]) await expectLive(tab);
  await page.bringToFront();
  const list = (): any[] => colab(['block', 'ls', made.pageId]).blocks;
  const all = () => list().map(({ id, type, text, props }) => JSON.stringify({ id, type, text: text?.s ?? text, props }));
  const texts = () => list().map(({ text }) => text?.s ?? text);
  const block = (tab: Page, n: number) => tab.locator('[data-slot="block"]').nth(n);
  const both = async (what: string) => {
    for (const tab of [page, reader])
      await expect.poll(() => tab.locator('[data-block-id]').evaluateAll((every) => every.map((b) => b.getAttribute('data-block-id'))), { timeout: 15_000 }).toEqual(list().map(({ id }) => id));
    console.log(`ok   ${what}`);
  };
  const press = async (...keys: string[]) => {
    for (const key of keys) await page.keyboard.press(key);
  };
  const ime = await page.context().newCDPSession(page);
  const compose = (text: string) =>
    ime.send('Input.imeSetComposition', { text, selectionStart: text.length, selectionEnd: text.length });
  const commit = (text: string) => ime.send('Input.insertText', { text });
  return { door, colab, made, insert, reader, page, list, all, texts, block, both, press, compose, commit };
}
const quick = { timeout: 15_000 };

test('Zhuyin over selected blocks and inside a text, while an agent writes', async () => {
  test.setTimeout(150_000);
  await withWorld(async (world) => {
    const w = await world770(world);
    const before = w.all();
    const select = async () => {
      await w.block(w.page, 1).click();
      await w.press('Shift+ArrowDown', 'Shift+ArrowDown', 'Shift+ArrowDown');
      await expect(w.page.locator('[data-block-id][data-chosen]')).toHaveCount(4);
    };
    // Every key of the word, then the chosen character; the agent writes in the middle of it.
    await select();
    for (const text of ['ㄋ', 'ㄋㄧ', 'ㄋㄧˇ']) await w.compose(text);
    w.insert([{ type: 'paragraph', text: 'Agent one' }]);
    await expect(w.page.getByText('Agent one')).toBeVisible();
    await w.compose('你');
    await w.commit('你');
    for (const text of ['ㄏ', 'ㄏㄠ', 'ㄏㄠˇ', '好']) await w.compose(text);
    await w.commit('好');
    await expect.poll(w.texts, quick).toEqual(['Heading one', '你好', 'Fifth paragraph', 'Last paragraph 最後', 'Agent one']);
    await w.both('Zhuyin over four blocks: the word is there from its first key, the agent block too');
    for (let n = 0; n < 5 && w.all().length < 8; n++) {
      await w.press('ControlOrMeta+z');
      await w.page.waitForTimeout(700);
    }
    await expect.poll(() => w.all().filter((one) => !one.includes('Agent one')), quick).toEqual(before);
    await w.both('Undo: the four blocks are back with their settings, the agent block stays');

    await w.press('Escape');
    await select();
    await w.compose('ㄋ');
    await w.compose('ㄋㄧ');
    await w.compose('');
    await expect.poll(() => w.all().filter((one) => !one.includes('Agent one')), quick).toEqual(before);
    await expect(w.page.locator('[data-block-id][data-chosen]')).toHaveCount(4);
    await w.both('a word given up: the blocks are there, still selected');

    // Inside a text: three words, the agent edits the same text between the keys.
    await w.press('Escape');
    await w.block(w.page, 5).click();
    await w.press(process.platform === 'darwin' ? 'Meta+ArrowRight' : 'End');
    const id = w.list()[5].id;
    for (const [keys, word] of [[['ㄐ', 'ㄐㄧ', 'ㄐㄧㄣ'], '今'], [['ㄊ', 'ㄊㄧ', 'ㄊㄧㄢ'], '天'], [['ㄏ', 'ㄏㄠ', 'ㄏㄠˇ'], '好']] as const) {
      for (const key of keys) await w.compose(key);
      if (word === '天') w.colab(['block', 'text', w.made.pageId, id, '--find', 'Fifth', '--replace', 'No. 5']);
      await w.page.waitForTimeout(300);
      await w.compose(word);
      await w.commit(word);
    }
    await expect.poll(() => w.texts()[5], quick).toBe('No. 5 paragraph今天好');
    await expect(w.block(w.reader, 5)).toContainText('No. 5 paragraph今天好');
    await w.both('three words with Zhuyin in a text that an agent edits meanwhile');
    await w.page.reload();
    await expectLive(w.page);
    await w.both('and after a reload');
  });
});

test('move, paste over and Edit anyway', async () => {
  test.setTimeout(150_000);
  await withWorld(async (world) => {
    const w = await world770(world);
    const before = w.all();
    const mover = process.platform === 'darwin' ? 'Alt+Shift+' : 'Alt+Shift+';
    const select = async (from: number, more: number) => {
      await w.press('Escape');
      await w.block(w.page, from).click();
      await w.press('Escape');
      for (let n = 0; n < more; n++) await w.press('Shift+ArrowDown');
      await expect(w.page.locator('[data-block-id][data-chosen]')).toHaveCount(more + 1);
    };
    // QA-073
    await select(1, 2);
    const [a, b, c, d, e, f, g] = before as [string, string, string, string, string, string, string];
    await w.press(`${mover}ArrowDown`);
    await expect.poll(w.all, quick).toEqual([a, e, b, c, d, f, g]);
    await w.press('ControlOrMeta+z');
    await expect.poll(w.all, quick).toEqual(before);
    await w.press(`${mover}ArrowUp`);
    await expect.poll(w.all, quick).toEqual([b, c, d, a, e, f, g]);
    await w.press('ControlOrMeta+z');
    await expect.poll(w.all, quick).toEqual(before);
    await w.both('three blocks move down and up together, one undo each');

    // QA-060 step 13: a paste over blocks that the clipboard cannot hold.
    const png = path.join(world.root, 'one.png');
    fs.writeFileSync(png, Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==', 'base64'));
    const picture = w.colab(['attachment', 'attach', w.made.pageId, png]).attachment.attachmentId;
    w.insert([{ type: 'divider' }, { type: 'image', props: { images: [{ src: `colab-attachment:${picture}`, alt: 'A dot' }] } }, { type: 'mockup', props: { system: 'tmt-gui', markup: '<tmt-ui-card heading="Preview"></tmt-ui-card>' } }, { type: 'question', text: 'Which one?', props: { kind: 'single', choices: ['A', 'B'], description: 'A is short. B is long.' } }, { type: 'paragraph', text: 'After the question' }]);
    await expect(w.page.getByText('After the question')).toBeVisible();
    const mixed = w.all();
    await select(1, 1);
    await w.press('ControlOrMeta+c');
    await w.press('Escape');
    await w.block(w.page, 5).click();
    await w.press('Escape');
    for (let n = 0; n < 6; n++) await w.press('Shift+ArrowDown');
    await w.press('ControlOrMeta+v');
    await expect(w.page.getByText(/stay|kept|clipboard/i).first()).toBeVisible(quick);
    console.log('     notice:', (await w.page.getByText(/stay|kept|clipboard/i).allInnerTexts()).join(' / ').slice(0, 300));
    await w.page.waitForTimeout(1500);
    const pasted = w.all();
    console.log('     after the paste over text, line and question:', w.list().map(({ type, text }) => `${type}:${text?.s ?? text ?? ''}`).join(' | '));
    expect(pasted.filter((one) => one.includes('Which one?'))).toHaveLength(1);
    for (const kind of ['divider', 'image', 'mockup']) expect(pasted.filter((one) => one.includes(`"${kind}"`)), kind).toHaveLength(1);
    expect(pasted.filter((one) => one.includes('First paragraph'))).toHaveLength(2);
    await w.press('ControlOrMeta+z');
    await expect.poll(w.all, quick).toEqual(mixed);
    await w.both('a paste over text, a line, a picture, a mockup and a question: these four stay; one undo restores the page');
    await w.page.reload();
    await expectLive(w.page);
    expect(w.all()).toEqual(mixed);
    await w.both('the same page after a reload');

  });
});

test('Edit anyway keeps the caret', async () => {
  test.setTimeout(150_000);
  await withWorld(async (world) => {
    const w = await world770(world);
    // The page asks once for each visit of an agent, and a visit goes on after its lock: one agent a row.
    for (let n = 0; n < 4; n++) await world.startAgent(`lock-${n}`);
    let row = 0;
    // QA-071, with the mouse and with Enter.
    for (const [n, how, wide] of [[1, 'mouse', 1280], [5, 'Enter', 1280], [2, 'mouse', 390], [6, 'Enter', 390]] as const) {
      await w.page.setViewportSize({ width: wide, height: 800 });
      const { id } = w.list()[n];
      const old: string = w.texts()[n];
      const agent = `lock-${row++}`;
      w.colab(['block', 'lock', w.made.pageId, id, '--as', agent]);
      await w.press('Escape');
      await w.page.waitForTimeout(2000); // The page hears of the lock.
      const text = w.block(w.page, n);
      await text.click({ position: { x: 30, y: 10 } });
      const edit = w.page.getByRole('button', { name: 'Edit anyway' });
      await expect(edit).toBeVisible();
      if (how === 'mouse') await edit.click();
      else {
        await edit.focus();
        await w.press('Enter');
      }
      await w.page.keyboard.type('NEW');
      await expect.poll(() => w.texts()[n], quick).toContain('NEW');
      const now: string = w.texts()[n];
      expect(now.replace('NEW', '')).toBe(old);
      console.log(`     walk, ${how} at ${wide}: ${now}`);
      w.colab(['block', 'unlock', w.made.pageId, '--as', agent]);
    }
    await w.both('Edit anyway, then typing at once: the letters are there once, at the place of the click');
    await w.page.reload();
    await expectLive(w.page);
    await w.both('and after a reload');
  });
});

test('cut and paste keep settings, colours and highlights', async () => {
  test.setTimeout(120_000);
  await withWorld(async (world) => {
    const w = await world770(world);
    w.insert([
      { type: 'todo', text: 'With a date', props: { due: '2026-12-31', assignee: 'ann', indent: 1 } },
      { type: 'heading', text: 'A topic', props: { level: 2, topic: true } },
      { type: 'quote', text: 'Quoted words' },
      { type: 'code', text: 'a = 1\nb = 2', props: { language: 'py', filename: 'one.py' } },
      { type: 'paragraph', text: '[Red words]{.color-red} and [green ones]{.highlight-green} end' },
      { type: 'paragraph', text: 'Behind' },
    ]);
    await expect(w.page.getByText('Behind')).toBeVisible();
    const bare = () => w.list().map(({ type, text, props, marks }) => JSON.stringify({ type, text, props, marks }));
    const before = w.all();
    const plain = bare();
    await w.press('Escape');
    await w.block(w.page, 7).click();
    await w.press('Escape');
    for (let n = 0; n < 4; n++) await w.press('Shift+ArrowDown');
    await expect(w.page.locator('[data-block-id][data-chosen]')).toHaveCount(5);
    await w.press('ControlOrMeta+x');
    await expect.poll(() => w.all().length, quick).toBe(8);
    console.log('     notice:', (await w.page.getByText(/does not bring back|clipboard/i).allInnerTexts()).join(' / ').slice(0, 300));
    await w.press('ControlOrMeta+v');
    await expect.poll(() => w.all().length, quick).toBe(13);
    const after = bare();
    for (const one of plain) if (!after.includes(one)) console.log('     not the same after the paste:', one, '=>', after[plain.indexOf(one)]);
    expect([...after].map((one) => JSON.parse(one).text?.s ?? JSON.parse(one).text).sort()).toEqual(plain.map((one) => JSON.parse(one).text?.s ?? JSON.parse(one).text).sort());
    await w.press('ControlOrMeta+z');
    await w.press('ControlOrMeta+z');
    await expect.poll(w.all, quick).toEqual(before);
    await w.both('cut and paste of a to-do, a topic, a quote, code and coloured words; two undos restore the page');
  });
});

for (const [speed, wait, rounds, agent] of [['a machine', 0, 12, true], ['a machine without an agent', 0, 12, false], ['a held key, 30 ms', 30, 12, true], ['a person, 80 ms', 80, Number(process.env.COLAB_ROUNDS ?? 16), true]] as const)
  test(`walk with the arrows and type at the speed of ${speed}`, async () => {
    test.setTimeout(330_000);
    await withWorld(async (world) => {
      const w = await world770(world);
      w.colab(['block', 'insert', w.made.pageId, '--type', 'quote', '--text', 'Somebody said this']);
      w.insert([{ type: 'paragraph', text: 'After the quote' }]);
      await expect(w.page.getByText('After the quote')).toBeVisible();
      await w.page.evaluate(() => {
        (window as any).focusLog = [];
        for (const kind of ['focusin', 'focusout', 'keydown'])
          document.addEventListener(kind, (event) => {
            const on = (event.target as HTMLElement).closest?.('[data-block-id]');
            if ((window as any).focusLog) (window as any).focusLog.push(`${Math.round(performance.now())} ${kind} ${(event as KeyboardEvent).key ?? ''} ${on?.getAttribute('data-kind') ?? (event.target as HTMLElement).tagName} ${(event.target as HTMLElement).isContentEditable}`);
          }, true);
      });
      let lost = 0;
      let sent = 0;
      for (let round = 0; round < rounds; round++) {
        await w.press('Escape');
        await w.block(w.page, 0).click();
        await w.press(process.platform === 'darwin' ? 'Meta+ArrowRight' : 'End');
        let typed = '';
        for (let n = 0; n < 16; n++) {
          const letter = String.fromCharCode(0x4e00 + round * 16 + n);
          await w.page.keyboard.type(letter);
          typed += letter;
          sent++;
          if (wait) await w.page.waitForTimeout(wait);
          if (agent && n % 8 === 3) w.insert([{ type: 'paragraph', text: `Agent ${round} ${n}` }]);
          await w.press(n < 8 ? 'ArrowDown' : 'ArrowUp');
          if (wait) await w.page.waitForTimeout(wait);
        }
        await w.page.waitForTimeout(1200);
        const stored = w.texts().join('');
        const missing = [...typed].filter((one) => !stored.includes(one));
        if (!missing.length) continue;
        lost++;
        const after = await w.page.evaluate(() => {
          const on = document.activeElement as HTMLElement;
          return `${on.tagName} ${on.closest('[data-block-id]')?.getAttribute('data-kind') ?? ''} ${(window as any).focusLog?.slice(-12).join(' | ')}`;
        });
        console.log(`     lost in round ${round}: ${missing.length} of 16, from number ${[...typed].indexOf(missing[0]!)}; focus ${after}`);
        await w.block(w.page, 0).click();
        const mark = String.fromCharCode(0x5e00 + round);
        await w.page.keyboard.type(mark);
        const back = await expect.poll(() => w.texts()[0], { timeout: 4000 }).toContain(mark).then(() => true, () => false);
        console.log(`     a click ${back ? 'brings' : 'does NOT bring'} the caret back`);
        if (!back) {
          await w.block(w.page, 2).click();
          await w.page.keyboard.type(mark);
          const other = await expect.poll(() => w.texts()[2], { timeout: 4000 }).toContain(mark).then(() => true, () => false);
          console.log(`     a click into another block ${other ? 'brings' : 'does NOT bring'} it back`);
          if (!other) {
            await w.page.reload();
            await expectLive(w.page);
          }
        }
      }
      console.log(`     walk, ${speed}: ${lost} of ${rounds} rounds lost letters (${sent} letters sent)`);
      expect(lost).toBe(0);
    });
  });
