import { expect, test } from '@playwright/test';
import { pairBrowser, restartColab, startDoor } from '../acceptance/harness/browser.js';
import { expectLive, freePort, openPage, run } from '../acceptance/harness/ask.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';

test.skip(!process.env.COLAB_KEYS, 'Set COLAB_KEYS=1');
test.afterEach(disposeActiveWorlds);

/** Arrow keys and block selection (#9114) lose nothing while an agent writes; the page store is on. */
test('keys over blocks lose nothing while an agent writes', async () => {
  test.setTimeout(200_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    await restartColab(world, door, async () => {
      run(world, world.binaries.colab, ['settings', 'page-store', 'on', '--json']);
    });
    const colab = (args: string[], input?: string) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
    expect(colab(['settings']).pageStore.state).toBe('on');
    const browser = await pairBrowser(world, 'keys');
    await browser.context.grantPermissions(['clipboard-read', 'clipboard-write']);
    const made = colab(['page', 'create', '--title', 'Keys', '--no-open']);
    const start = [
      { type: 'heading', text: 'Heading one', props: { level: 2 } },
      { type: 'paragraph', text: 'First paragraph 第一段' },
      { type: 'paragraph', text: 'short' },
      { type: 'todo', text: 'A thing to do', props: { checked: true, assignee: 'ann' } },
      { type: 'code', text: 'tmt ls', props: { language: 'sh' } },
      { type: 'quote', text: 'Somebody said this' },
      { type: 'paragraph', text: 'Second paragraph' },
      { type: 'paragraph', text: 'Last paragraph 最後' },
    ];
    const insert = (blocks: object[]) =>
      colab(
        ['block', 'batch', made.pageId, '--file', '-'],
        JSON.stringify(blocks.map((one) => ({ op: 'insert', ...one }))),
      );
    insert(start);
    const list = (): any[] => colab(['block', 'ls', made.pageId]).blocks;
    const texts = () => list().map(({ text }) => (typeof text === 'string' ? text : text.s));
    // Everything but the id, as a pasted block has a new one.
    const all = () => JSON.stringify(list().map(({ type, text, props }) => ({ type, text, props })));
    const writer = await openPage(door, browser, made);
    const reader = await openPage(door, browser, made);
    for (const page of [writer, reader]) await expectLive(page);
    const shown = (page: typeof writer) => page.locator('[data-slot="block"]').allInnerTexts();
    const block = (n: number) => writer.locator('[data-slot="block"]').nth(n);
    const chosen = writer.locator('[data-block-id][data-chosen]');
    const end = process.platform === 'darwin' ? 'Meta+ArrowRight' : 'End';
    const press = (...keys: string[]) =>
      keys.reduce((last, key) => last.then(() => writer.keyboard.press(key)), Promise.resolve());
    const quick = { timeout: 15_000 };
    const ok = async (what: string) => {
      for (const page of [writer, reader]) {
        for (const text of texts())
          await expect.poll(async () => (await shown(page)).join('\n'), quick).toContain(text);
      }
      console.log(`ok   ${what}`);
    };

    await writer.bringToFront(); // The clipboard needs the page in front, as a person has it.
    // 1. Hold Down from the first text to the last, a new letter at each stop; an agent writes meanwhile.
    await block(0).click();
    await press(end);
    let typed = '';
    for (let n = 0; n < 24; n++) {
      const letter = String.fromCharCode(0x3400 + n);
      await writer.keyboard.type(letter);
      typed += letter;
      await writer.waitForTimeout(100); // #9228: at machine speed an arrow can lose the caret.
      if (n % 8 === 3) insert([{ type: 'paragraph', text: `From the agent ${n}` }]);
      await press(n < 12 ? 'ArrowDown' : 'ArrowUp');
      await writer.waitForTimeout(100);
    }
    await expect.poll(() => [...typed].filter((one) => texts().join('').split(one).length !== 2), quick).toEqual([]);
    const plain = texts().map((text) => [...text].filter((one) => !typed.includes(one)).join(''));
    expect(plain.slice(0, 8)).toEqual(start.map(({ text }) => text));
    expect(plain.slice(8)).toEqual(['From the agent 3', 'From the agent 11', 'From the agent 19']);
    await ok('24 letters typed while walking up and down are there once, and nothing else changed');

    // 2. Select over blocks: cut, delete, type over, each with one undo.
    const whole = all();
    const select = async () => {
      await writer.keyboard.press('Escape');
      await block(1).click();
      for (let n = 0; n < 5; n++) await press('Shift+ArrowDown');
      expect(await chosen.count()).toBeGreaterThan(3);
    };
    for (const [what, keys] of [
      ['cut', ['ControlOrMeta+x']],
      ['delete', ['Delete']],
    ] as const) {
      await select();
      const count = await chosen.count();
      await press(...keys);
      await expect.poll(() => list().length, quick).toBe(11 - count);
      await press('ControlOrMeta+z');
      await expect.poll(all, quick).toBe(whole);
      await ok(`${what} of ${count} blocks and one undo: the page is as before`);
    }
    await select();
    await writer.keyboard.type('Typed over');
    await expect.poll(() => texts().join('\n'), quick).toContain('Typed over');
    for (let n = 0; n < 6 && all() !== whole; n++) {
      await press('ControlOrMeta+z');
      await writer.waitForTimeout(700);
    }
    expect(all()).toBe(whole);
    await ok('a sentence typed over the selection and undo: the page is as before');

    // 3. Cut, paste and two undos without a pause.
    await select();
    await press('ControlOrMeta+x', 'ControlOrMeta+v', 'ControlOrMeta+z', 'ControlOrMeta+z');
    await expect.poll(all, quick).toBe(whole);
    await ok('cut, paste and two undos without a pause: the page is as before');

    // 4. The whole page away, an agent writes, undo: both are there.
    await writer.keyboard.press('Escape');
    await block(1).click();
    await press('ControlOrMeta+a', 'ControlOrMeta+a', 'Delete');
    await expect.poll(() => texts().join('').includes('Second paragraph'), quick).toBe(false);
    insert([{ type: 'paragraph', text: 'While the page was empty' }]);
    await expect(writer.getByText('While the page was empty')).toBeVisible();
    await press('ControlOrMeta+z');
    await expect.poll(() => list().filter(({ text }) => JSON.stringify(text).includes('While the page')).length, quick).toBe(1);
    await expect
      .poll(() => JSON.stringify(JSON.parse(all()).filter((one: any) => !JSON.stringify(one).includes('While the page'))), quick)
      .toBe(whole);
    await ok('the whole page deleted, an agent writes, undo: both are there');

    // 5. Colab restarts, and the page is read again.
    const last = all();
    await restartColab(world, door);
    await writer.reload();
    await expectLive(writer);
    expect(all()).toBe(last);
    await ok('after a restart of Colab and a reload');
  });
});
