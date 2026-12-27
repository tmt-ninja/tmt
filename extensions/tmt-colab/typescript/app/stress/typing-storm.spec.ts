import { execFile } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { promisify } from 'node:util';
import { expect, test, type BrowserContext, type Locator, type Page } from '@playwright/test';
import { expectLive, freePort, run } from '../acceptance/harness/ask.js';
import { pairBrowser, restartColab, startDoor } from '../acceptance/harness/browser.js';
import { slowLine } from '../acceptance/harness/slow-line.js';
import { textEnd } from '../acceptance/harness/structured-page.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';
import { blockWords } from '../src/block-strings.js';
import { text } from '../src/strings.js';
import type { AcceptanceWorld } from '../acceptance/harness/world.js';

// QA-400: random keys, typed without a look at the page. Run it for each version that changes typing.
// COLAB_STORM_SEED is the first of the seeds.
test.afterEach(disposeActiveWorlds);

const SEEDS = 15;
const FIRST_SEED = Number(process.env.COLAB_STORM_SEED ?? 1);
const DELAYS = [150, 0, 250];
const KEYS = 70;
const BETWEEN_MS = 30;
/** Each letter is typed once, so a lost one and a doubled one can be told. */
const FIRST_LETTER = 0x4e00;

interface Block {
  id: string;
  text?: string | { s: string };
}
const textOf = ({ text }: Block) => (typeof text === 'object' ? text.s : text) ?? '';

/** A door to pages in the page store, turned on as a person does it: published files can run this. */
async function doorOf(world: AcceptanceWorld) {
  const door = await startDoor(world, await freePort());
  await restartColab(world, door, async () => {
    run(world, world.binaries.colab, ['settings', 'page-store', 'on', '--json']);
  });
  return door;
}

/** The commands of an agent, beside the test: the keys keep their time. */
function agentOf(world: AcceptanceWorld) {
  const { TMT_AGENT: _, ...env } = world.env();
  const json = async (args: string[], input = '') => {
    const command = promisify(execFile)(world.binaries.colab, [...args, '--json'], { env });
    command.child.stdin!.end(input);
    return JSON.parse((await command).stdout) as never;
  };
  return {
    async create(texts: string[]) {
      const made: { pageId: string; path: string } = await json([
        'page',
        'create',
        '--title',
        'Storm',
        '--no-open',
      ]);
      const inserts = texts.map((text) => ({
        op: 'insert',
        type: 'paragraph',
        id: randomUUID(),
        text,
      }));
      await json(['block', 'batch', made.pageId, '--file', '-'], JSON.stringify(inserts));
      return made;
    },
    blocks: async (pageId: string, ...flags: string[]) =>
      ((await json(['block', 'ls', pageId, ...flags])) as { blocks: Block[] }).blocks,
    remove: async (pageId: string, id: string) => {
      await json(['block', 'delete', pageId, id]);
    },
  };
}
type Agent = ReturnType<typeof agentOf>;

/** The same numbers below `limit` for the same seed. */
function randomOf(seed: number) {
  let state = seed * 7919;
  return (limit: number) => {
    state = (state * 1103515245 + 12345) % 2 ** 31;
    return Math.floor((state / 2 ** 31) * limit);
  };
}

/** What the blocks say, without the hint in an empty one that has the caret. */
const shown = async (blocks: Locator) =>
  (await blocks.allInnerTexts()).map((words) =>
    words
      .replace(blockWords.blockText.paragraph, '')
      .replace(/\u200b/g, '')
      .trim(),
  );
/** The blocks of the page. One deleted under the caret still shows its words, with an offer to keep them. */
const blocksOf = (page: Page) => page.locator('main [data-block-id]:not([data-deleted-draft])');
const caretBlock = (page: Page) =>
  page.evaluate(
    () => document.activeElement?.closest<HTMLElement>('[data-block-id]')?.dataset.blockId,
  );

interface Storm {
  name: string;
  cuts: boolean;
  /** Which block the agent deletes: the one that has the caret, or one that the person is not in. */
  deletes?: 'caret' | 'other';
}
const OTHERS = ['X', 'Y', 'Z'];

async function deleteOne(agent: Agent, page: Page, pageId: string, which: 'caret' | 'other') {
  const caret = await caretBlock(page);
  const blocks = await agent.blocks(pageId);
  const other = blocks.find((block) => block.id !== caret && OTHERS.includes(textOf(block)));
  // A line that is not stored yet has no block to delete: the one before the last is near it.
  const near = blocks.find(({ id }) => id === caret) ?? blocks.at(-2);
  const one = which === 'other' ? other : near;
  if (one && blocks.length > 2) await agent.remove(pageId, one.id);
}

async function storm(
  agent: Agent,
  context: BrowserContext,
  door: string,
  seed: number,
  { cuts, deletes }: Storm,
) {
  const ms = DELAYS[(seed - FIRST_SEED) % DELAYS.length]!;
  const below = randomOf(seed);
  const typed: string[] = [];
  const keys = Array.from({ length: KEYS }, () => {
    if (!below(3)) return ['Enter', 'Enter', 'Home', 'End'][below(4)]!;
    typed.push(String.fromCodePoint(FIRST_LETTER + typed.length));
    return typed.at(-1)!;
  });
  const cutAt = cuts ? [10 + below(8), 35 + below(10)] : [];
  const backAt = cutAt.map((at) => at + 6 + below(10));
  let deleteAt: number[] = [];
  if (deletes) deleteAt = cuts ? [6 + below(4), 28 + below(5), 58 + below(4)] : [25 + below(12)];

  const { pageId, path } = await agent.create([
    'Start',
    ...(deletes === 'other' ? OTHERS : []),
    'Other',
  ]);
  const page = await context.newPage();
  const line = await slowLine(page, /\/sync/, ms);
  await page.goto(new URL(path, `${door}/`).href);
  await expectLive(page);
  const blocks = blocksOf(page);
  await blocks.first().click();
  await page.keyboard.press(textEnd);
  const deleted: Promise<void>[] = [];
  for (const [n, key] of keys.entries()) {
    if (cutAt.includes(n)) await line.cut();
    if (backAt.includes(n)) line.back();
    if (deleteAt.includes(n)) deleted.push(deleteOne(agent, page, pageId, deletes!));
    if (key.length === 1) await page.keyboard.insertText(key);
    else await page.keyboard.press(key);
    await page.waitForTimeout(BETWEEN_MS);
  }
  line.back();
  await Promise.all(deleted);

  const settled = async () => {
    await expect(async () => {
      const stored = (await agent.blocks(pageId)).map((block) => textOf(block).trim());
      expect(await shown(blocks)).toEqual(stored);
      // Nothing is on its way any more: a while later it is still so.
      await page.waitForTimeout(1_500);
      expect((await agent.blocks(pageId)).map((block) => textOf(block).trim())).toEqual(stored);
    }).toPass({ timeout: 40_000 });
    await expectLive(page);
  };
  await settled();
  await page.reload();
  await expectLive(page);
  await settled();

  const stored = [...(await agent.blocks(pageId)).map(textOf).join('')];
  // A deleted block still has its words. No letter was typed in a block that the person is not in.
  const kept = (await agent.blocks(pageId, '--all')).map(textOf).join('');
  const offered = await page.locator('body').innerText();
  const found = deletes === 'caret' ? kept + offered : stored.join('');
  await page.close();
  return {
    // A letter typed while no line had the caret is lost too.
    lost: typed.filter((letter) => !found.includes(letter)),
    twice: typed.filter((letter) => stored.indexOf(letter) !== stored.lastIndexOf(letter)),
  };
}

const storms: Storm[] = [
  { name: 'the connection is cut twice', cuts: true },
  { name: 'an agent deletes the line', cuts: false, deletes: 'caret' },
  { name: 'cuts, and an agent deletes the line', cuts: true, deletes: 'caret' },
  { name: 'cuts, and an agent deletes other lines', cuts: true, deletes: 'other' },
];

for (const one of storms)
  test(`random keys lose and double no letter: ${one.name}`, async () => {
    test.setTimeout(300_000);
    await withWorld(async (world) => {
      const door = await doorOf(world);
      const agent = agentOf(world);
      const seeds = Array.from({ length: SEEDS }, (_, n) => FIRST_SEED + n);
      const browsers: BrowserContext[] = [];
      // More than one, as each paired browser has a limit of requests.
      for (const name of ['one', 'two', 'three'])
        browsers.push((await pairBrowser(world, name)).context);
      await Promise.all(
        browsers.map(async (context) => {
          for (let seed = seeds.shift(); seed !== undefined; seed = seeds.shift())
            expect
              .soft(await storm(agent, context, door.address, seed, one), `seed ${seed}`)
              .toEqual({ lost: [], twice: [] });
        }),
      );
    });
  });

test('the words typed into a line that an agent deletes can be kept', async () => {
  await withWorld(async (world) => {
    const door = await doorOf(world);
    const agent = agentOf(world);
    const { context } = await pairBrowser(world, 'person');
    const { pageId, path } = await agent.create(['My line:', 'Other']);
    const page = await context.newPage();
    await slowLine(page, /\/sync/, 100);
    await page.goto(new URL(path, `${door.address}/`).href);
    await expectLive(page);
    const blocks = blocksOf(page);
    await blocks.first().click();
    await page.keyboard.press(textEnd);
    await page.keyboard.type(' before the delete', { delay: BETWEEN_MS });
    const [first] = await agent.blocks(pageId);
    const deleted = agent.remove(pageId, first!.id);
    await page.keyboard.type(' and some words after it', { delay: BETWEEN_MS });
    await deleted;
    await expect(blocks).toHaveText(['Other']);
    // The page itself offers the words, also after a reload.
    await page.reload();
    await expectLive(page);
    const whole = 'My line: before the delete and some words after it';
    const offer = page.locator('main .deleted-draft-notice');
    await expect(offer).toContainText(whole);
    await offer.getByRole('button', { name: text.blockDelete.keep }).click();
    await expect
      .poll(async () => (await agent.blocks(pageId)).map(textOf).sort())
      .toEqual([whole, 'Other']);
    await expect(offer).toHaveCount(0);
  });
});
