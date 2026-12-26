import { expect, test, type Page } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { expectLive, expectReconnecting, freePort, run } from './harness/ask.js';
import { slowDecoder, slowLine } from './harness/slow-line.js';
import { textEnd } from './harness/structured-page.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

/** The time between two keys of a person who types on without a look. */
const BETWEEN_MS = 40;

function keysOf(page: Page) {
  const rest = () => page.waitForTimeout(BETWEEN_MS);
  return {
    press: async (...keys: string[]) => {
      for (const key of keys) {
        await page.keyboard.press(key);
        await rest();
      }
    },
    type: async (text: string) => {
      for (const letter of text) {
        await page.keyboard.type(letter);
        await rest();
      }
    },
    paste: async (text: string) => {
      await page.evaluate((value) => navigator.clipboard.writeText(value), text);
      await page.keyboard.press('ControlOrMeta+v');
      await rest();
    },
    /** The person stops until all is saved, and types on without a click. */
    pause: () => page.waitForTimeout(2_000),
    /** The steps of one syllable, and the character it becomes. */
    compose: async (...steps: string[]) => {
      const ime = await page.context().newCDPSession(page);
      for (const text of steps.slice(0, -1)) {
        await ime.send('Input.imeSetComposition', {
          text,
          selectionStart: text.length,
          selectionEnd: text.length,
        });
        await rest();
      }
      await ime.send('Input.insertText', { text: steps.at(-1)! });
      await rest();
    },
  };
}
type Keys = ReturnType<typeof keysOf>;
const UNDO = 'ControlOrMeta+z';
const REDO = 'ControlOrMeta+Shift+z';

/** Each starts with an "x" typed at the end of the text `at`, whose save is on its way. `leaves` is
 * what the page holds in the end: a text, or a list item with its indent. */
interface Case {
  name: string;
  texts: string[];
  list?: true;
  at?: number;
  go(keys: Keys): Promise<void>;
  leaves: (string | [string, number])[];
}
const cases: Case[] = [
  {
    name: 'Backspace at the start joins, then letters',
    texts: ['one', 'two'],
    at: 1,
    go: async ({ press, type }) => {
      await press('Home', 'Backspace');
      await type('yz');
    },
    leaves: ['oneyztwox'],
  },
  {
    name: 'a second Backspace takes the letter before the join',
    texts: ['one', 'two'],
    at: 1,
    go: async ({ press, type }) => {
      await press('Home', 'Backspace', 'Backspace');
      await type('yz');
    },
    leaves: ['onyztwox'],
  },
  {
    name: 'Enter, Backspace, letters',
    texts: ['one'],
    go: async ({ press, type }) => {
      await press('Enter', 'Backspace');
      await type('yz');
    },
    leaves: ['onexyz'],
  },
  {
    name: 'Tab in a list, letters',
    texts: ['one', 'two'],
    list: true,
    at: 1,
    go: async ({ press, type }) => {
      await press('Tab');
      await type('yz');
    },
    leaves: [
      ['one', 0],
      ['twoxyz', 1],
    ],
  },
  {
    name: 'Tab, a letter, Shift+Tab, a letter',
    texts: ['one', 'two'],
    list: true,
    at: 1,
    go: async ({ press, type }) => {
      await press('Tab');
      await type('y');
      await press('Shift+Tab');
      await type('z');
    },
    leaves: [
      ['one', 0],
      ['twoxyz', 0],
    ],
  },
  {
    name: 'Tab, Enter, letters',
    texts: ['one', 'two'],
    list: true,
    at: 1,
    go: async ({ press, type }) => {
      await press('Tab', 'Enter');
      await type('yz');
    },
    leaves: [
      ['one', 0],
      ['twox', 1],
      ['yz', 0],
    ],
  },
  {
    name: 'a pasted word, letters',
    texts: ['one'],
    go: async ({ paste, type }) => {
      await paste('PQ');
      await type('yz');
    },
    leaves: ['onexPQyz'],
  },
  {
    name: 'two pasted paragraphs, letters',
    texts: ['one'],
    go: async ({ paste, type }) => {
      await paste('P\n\nQ');
      await type('yz');
    },
    leaves: ['onexP', 'Qyz'],
  },
  {
    name: 'a letter, two pasted paragraphs, letters',
    texts: ['one'],
    go: async ({ paste, type }) => {
      await type('w');
      await paste('P\n\nQ');
      await type('yz');
    },
    leaves: ['onexwP', 'Qyz'],
  },
  {
    name: 'a letter, Undo, letters',
    texts: ['one'],
    go: async ({ press, type }) => {
      await type('w');
      await press(UNDO);
      await type('yz');
    },
    leaves: ['oneyz'],
  },
  {
    name: 'Enter, a letter, Undo twice',
    texts: ['one'],
    go: async ({ press, type }) => {
      await press('Enter');
      await type('w');
      await press(UNDO, UNDO);
    },
    leaves: ['onex'],
  },
  {
    name: 'Undo, Redo, letters',
    texts: ['one'],
    go: async ({ press, type }) => {
      await press(UNDO, REDO);
      await type('yz');
    },
    leaves: ['onexyz'],
  },
  {
    name: 'the arrow down to the next text, letters',
    texts: ['one', 'two'],
    go: async ({ press, type }) => {
      await press('ArrowDown', textEnd);
      await type('yz');
    },
    leaves: ['onex', 'twoyz'],
  },
  {
    name: 'the arrow right into the next text, letters',
    texts: ['one', 'two'],
    go: async ({ press, type }) => {
      await press('ArrowRight');
      await type('yz');
    },
    leaves: ['onex', 'yztwo'],
  },
  {
    name: 'the arrow up, a letter, the arrow down, a letter',
    texts: ['one', 'two'],
    at: 1,
    go: async ({ press, type }) => {
      await press('ArrowUp', textEnd);
      await type('y');
      await press('ArrowDown', textEnd);
      await type('z');
    },
    leaves: ['oney', 'twoxz'],
  },
  {
    name: 'Zhuyin, letters',
    texts: ['one'],
    go: async ({ compose, type }) => {
      await compose('ㄓ', 'ㄓㄨ', '中');
      await type('yz');
    },
    leaves: ['onex中yz'],
  },
  {
    name: 'Enter, Zhuyin, letters',
    texts: ['one'],
    go: async ({ press, compose, type }) => {
      await press('Enter');
      await compose('ㄓ', 'ㄓㄨ', '中');
      await type('yz');
    },
    leaves: ['onex', '中yz'],
  },
  {
    name: 'Zhuyin, Enter, Zhuyin',
    texts: ['one'],
    go: async ({ press, compose }) => {
      await compose('ㄓ', 'ㄓㄨ', '中');
      await press('Enter');
      await compose('ㄨ', 'ㄨㄣ', '文');
    },
    leaves: ['onex中', '文'],
  },
  {
    name: 'Shift+Enter, letters',
    texts: ['one'],
    go: async ({ press, type }) => {
      await press('Shift+Enter');
      await type('yz');
    },
    leaves: ['onex\nyz'],
  },
  {
    name: 'typed bold, letters',
    texts: ['one'],
    go: ({ type }) => type(' **b** yz'),
    leaves: ['onex b yz'],
  },
  {
    name: 'a typed list marker, letters',
    texts: ['one', ''],
    at: 1,
    go: async ({ press, type }) => {
      await press('Home');
      await type('- yz');
    },
    leaves: ['one', ['yzx', 0]],
  },
  {
    name: 'a word, Enter, Backspace, letters, a pause, letters',
    texts: ['one', 'two'],
    go: async ({ press, type, pause }) => {
      await pause();
      await type(' w');
      await press('Enter', 'Backspace');
      await type(' yz');
      await pause();
      await type(' ab');
    },
    leaves: ['onex w yz ab', 'two'],
  },
  {
    name: 'Enter inside a text, Backspace, letters, a pause, letters',
    texts: ['onetwo'],
    go: async ({ press, type, pause }) => {
      await press(...Array<string>(4).fill('ArrowLeft'), 'Enter', 'Backspace');
      await type(' yz');
      await pause();
      await type(' ab');
    },
    leaves: ['one yz abtwox'],
  },
];

interface Stored {
  type: string;
  text?: string | { s: string };
  props?: { indent?: number };
}

for (const pageStore of [true, false])
  for (const ms of [0, 150, 250])
    test(`every key takes its turn, ${ms} ms each way, ${pageStore ? 'in' : 'outside'} the page store`, async () => {
      test.setTimeout(300_000);
      await withWorld(
        async (world) => {
          const door = await startDoor(world, await freePort());
          const { context } = await pairBrowser(world, 'keys');
          await context.grantPermissions(['clipboard-read', 'clipboard-write']);
          const json = (args: string[]) =>
            JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as never;
          for (const { name, texts, list, at = 0, go, leaves } of cases)
            await test.step(name, async () => {
              const { pageId, path } = json(['page', 'create', '--title', 'Keys', '--no-open']) as {
                pageId: string;
                path: string;
              };
              const type = list ? 'list' : 'paragraph';
              for (const text of texts)
                json(['block', 'insert', pageId, '--type', type, '--text', text]);
              const stored = () =>
                (json(['block', 'ls', pageId]) as { blocks: Stored[] }).blocks.map(
                  ({ type, text, props }) => {
                    const value = (typeof text === 'object' ? text.s : text) ?? '';
                    return type === 'list' ? [value, props?.indent ?? 0] : value;
                  },
                );
              const page = await context.newPage();
              await slowLine(page, /\/sync/, ms);
              await page.goto(new URL(path, `${door.address}/`).href);
              const blocks = page.locator('main [data-block-id]');
              await blocks.nth(at).click();
              await page.keyboard.press(textEnd);
              await page.keyboard.type('x');
              // Longer than typing rests before it is sent, and shorter than its answer takes then.
              await page.waitForTimeout(330);
              await go(keysOf(page));
              await expect.soft.poll(stored, { message: name, timeout: 10_000 }).toEqual(leaves);
              // What the page shows is what it stored.
              const shown = leaves.map((one) => (typeof one === 'string' ? one : one[0]));
              await expect.soft(blocks, name).toHaveText(
                shown.map((text) => text.trim()),
                { useInnerText: true },
              );
              await page.close();
            });
        },
        undefined,
        { pageStore },
      );
    });

// The second cut comes while the page asks what became of the change that the first one hit.
for (const pageStore of [true, false])
  test(`an Enter at a cut leaves each letter once, ${pageStore ? 'in' : 'outside'} the page store (#9375)`, async () => {
    test.setTimeout(180_000);
    await withWorld(
      async (world) => {
        const door = await startDoor(world, await freePort());
        const { context } = await pairBrowser(world, 'cut');
        const json = (args: string[]) =>
          JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as never;
        for (const second of [400, 800, 1200, 1600])
          await test.step(`cut again after ${second} ms`, async () => {
            const { pageId, path } = json(['page', 'create', '--title', 'Cut', '--no-open']) as {
              pageId: string;
              path: string;
            };
            for (const text of ['Start', 'Other'])
              json(['block', 'insert', pageId, '--type', 'paragraph', '--text', text]);
            const page = await context.newPage();
            const line = await slowLine(page, /\/sync/, 250);
            await page.goto(new URL(path, `${door.address}/`).href);
            await expectLive(page);
            const blocks = page.locator('main [data-block-id]');
            await blocks.first().click();
            await page.keyboard.press(textEnd);
            await page.keyboard.type(' one');
            await page.keyboard.press('Enter');
            await page.keyboard.type('two');
            await page.keyboard.press('Enter');
            await page.keyboard.type('three');
            // The first change is stored, and its answer is on the way back.
            await page.waitForTimeout(150);
            await line.cut();
            await page.waitForTimeout(300);
            line.back();
            await page.waitForTimeout(second);
            await line.cut();
            await page.waitForTimeout(300);
            line.back();
            const leaves = ['Start one', 'two', 'three', 'Other'];
            await expect
              .soft(async () => {
                const { blocks } = json(['block', 'ls', pageId]) as { blocks: Stored[] };
                expect(
                  blocks.map(({ text }) => (typeof text === 'object' ? text.s : (text ?? ''))),
                ).toEqual(leaves);
              })
              .toPass({ timeout: 30_000 });
            await expect.soft(blocks).toHaveText(leaves, { useInnerText: true });
            await page.reload();
            await expect(blocks).toHaveText(leaves, { useInnerText: true });
            await page.close();
          });
      },
      undefined,
      { pageStore },
    );
  });

// The cut comes when the page has the change and does not show it yet, and the next connection is as
// slow to show it.
test('the lines and the caret stay when a cut comes between a save and its view (#9436)', async () => {
  test.setTimeout(120_000);
  await withWorld(
    async (world) => {
      const door = await startDoor(world, await freePort());
      const { context } = await pairBrowser(world, 'between');
      const json = (args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as never;
      const { pageId, path } = json(['page', 'create', '--title', 'Cut', '--no-open']) as {
        pageId: string;
        path: string;
      };
      for (const text of ['Start', 'Other'])
        json(['block', 'insert', pageId, '--type', 'paragraph', '--text', text]);
      const page = await context.newPage();
      const line = await slowLine(page, /\/sync/, 0);
      const decoder = await slowDecoder(page);
      await page.goto(new URL(path, `${door.address}/`).href);
      await expectLive(page);
      const blocks = page.locator('main [data-block-id]');
      const lines = (last: string) =>
        expect(blocks).toHaveText(['Start one', 'two', last, 'Other'], { useInnerText: true });
      await blocks.first().click();
      await page.keyboard.press(textEnd);
      await decoder.hold();
      await page.keyboard.type(' one');
      await page.keyboard.press('Enter');
      await page.keyboard.type('two');
      await page.keyboard.press('Enter');
      await page.keyboard.type('three');
      await expect.poll(decoder.waiting).toBeGreaterThan(0);
      await line.cut();
      await expectReconnecting(page);
      await lines('three');
      await page.keyboard.type(' four');
      await lines('three four');
      expect(await decoder.waiting()).toBe(0);
      line.back();
      await expect.poll(decoder.waiting, { timeout: 30_000 }).toBeGreaterThan(0);
      await lines('three four');
      await page.keyboard.type(' five');
      await decoder.release();
      await expectLive(page);
      await expect(async () => {
        const { blocks } = json(['block', 'ls', pageId]) as { blocks: Stored[] };
        expect(
          blocks.map(({ text }) => (typeof text === 'object' ? text.s : (text ?? ''))),
        ).toEqual(['Start one', 'two', 'three four five', 'Other']);
      }).toPass({ timeout: 30_000 });
      await lines('three four five');
    },
    undefined,
    { pageStore: false },
  );
});
