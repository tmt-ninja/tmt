import { execFile } from 'node:child_process';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { expect, test, type Page } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { freePort, openChat } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

/** Per block, the page's inputs and hooks (`#n`) that were new at each drawing after the first. */
type Draws = Record<string, string[][]>;

/**
 * Counts how often each block's content is drawn, from React's commit hook, installed before React
 * loads. A drawing gives a component a new props object; a bail-out keeps the one it had. The
 * content is known by the inputs only it takes together, since a built app has no component names.
 */
async function countDraws(page: Page) {
  await page.addInitScript(() => {
    interface Fiber {
      tag: number;
      memoizedProps?: Record<string, unknown> | null;
      memoizedState?: unknown;
      child?: Fiber | null;
      sibling?: Fiber | null;
    }
    interface Hook {
      memoizedState: unknown;
      queue?: unknown;
      next?: Hook | null;
    }
    const seen = new Map<string, Record<string, unknown>>();
    let page: Record<string, unknown> = {};
    /** The page's props, and the state its hooks hold. */
    const inputs = ({ memoizedProps, memoizedState }: Fiber) => {
      const found: Record<string, unknown> = { ...memoizedProps };
      let hook = memoizedState as Hook | null | undefined;
      for (let n = 0; hook; n++, hook = hook.next)
        if (hook.queue) found[`#${n}`] = hook.memoizedState;
      return found;
    };
    const log = { draws: {} as Record<string, string[][]> };
    Object.assign(window, { blockDraws: log });
    const visit = (root: { current: Fiber }) => {
      const stack = [root.current];
      const there = new Set<string>();
      let changed: string[] = [];
      while (stack.length) {
        const fiber = stack.pop()!;
        const props = fiber.memoizedProps;
        const block = props?.block as { id?: string } | undefined;
        if (fiber.tag === 0 && props && 'pageId' in props && !('facts' in props) && props.blocks) {
          const now = inputs(fiber);
          changed = Object.keys({ ...page, ...now }).filter(
            (key) => !Object.is(page[key], now[key]),
          );
          page = now;
        }
        if (fiber.tag === 0 && props && block?.id && 'pointer' in props && 'state' in props) {
          there.add(block.id);
          if (seen.get(block.id) !== props) {
            (log.draws[block.id] ??= []).push(seen.has(block.id) ? changed : ['first']);
            seen.set(block.id, props);
          }
        }
        // A message of Chat, known by what its turn is given.
        const message = props?.['data-testid'] === 'comment-entry' && props['data-message-id'];
        if (fiber.tag === 0 && props && typeof message === 'string') {
          there.add(message);
          if (seen.get(message) !== props) {
            (log.draws[message] ??= []).push([]);
            seen.set(message, props);
          }
        }
        if (fiber.sibling) stack.push(fiber.sibling);
        if (fiber.child) stack.push(fiber.child);
      }
      // A page that is left takes its blocks with it: their next drawing is a first one.
      for (const id of seen.keys()) if (!there.has(id)) seen.delete(id);
    };
    Object.defineProperty(window, '__REACT_DEVTOOLS_GLOBAL_HOOK__', {
      value: {
        supportsFiber: true,
        renderers: new Map(),
        inject: () => 1,
        onCommitFiberRoot: (_id: number, root: { current: Fiber }) => visit(root),
        onCommitFiberUnmount: () => {},
        onPostCommitFiberRoot: () => {},
        checkDCE: () => {},
      },
    });
  });
}
const draws = (page: Page) =>
  page.evaluate(() => (window as unknown as { blockDraws: { draws: Draws } }).blockDraws.draws);

/** The drawings once none was added for two seconds: the agents, the discussion, the drafts and the
 * images of a page all answer on their own time. */
async function settled(page: Page): Promise<Draws> {
  let last = '';
  await expect
    .poll(
      async () => {
        const now = JSON.stringify(await draws(page));
        const same = now === last;
        last = now;
        return same;
      },
      { intervals: [2000], timeout: 60_000 },
    )
    .toBe(true);
  return JSON.parse(last) as Draws;
}

// #9109: a tab switch drew every block of the page seven to nine times.
test('a tab switch draws each block once', async () => {
  test.setTimeout(180_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'owner', { talk: true });
    await world.startAgent('gui-claude');
    const { TMT_AGENT: _, ...person } = world.env();
    const colab = async (...args: string[]) =>
      JSON.parse(
        (await promisify(execFile)(world.binaries.colab, [...args, '--json'], { env: person }))
          .stdout,
      );
    const picture = join(world.root, 'picture.png');
    const drawing = await owner.context.newPage();
    await drawing.setViewportSize({ width: 200, height: 120 });
    await drawing.screenshot({ path: picture });
    await drawing.close();
    const make = async (title: string) => {
      const { pageId, path } = await colab('page', 'create', '--title', title, '--no-open');
      const blocks: string[] = [];
      const add = async (type: string, ...more: string[]) =>
        blocks.push(
          (await colab('block', 'insert', pageId, '--type', type, ...more)).blockIds[0] as string,
        );
      await add('heading', '--props', '{"level":2}', '--text', `${title}, a part`);
      for (let n = 1; n <= 12; n++) await add('paragraph', '--text', `${title}, line ${n}`);
      await add('todo', '--text', `${title}, a task`);
      await add(
        'question',
        '--text',
        `${title}, a question?`,
        '--props',
        JSON.stringify({ kind: 'single', choices: ['Yes', 'No'], description: 'One answer.' }),
      );
      const { attachment } = await colab('attachment', 'attach', pageId, picture);
      await add(
        'image',
        '--props',
        JSON.stringify({
          images: [{ src: `colab-attachment:${attachment.attachmentId}`, alt: 'A picture' }],
        }),
      );
      return { id: pageId as string, path: path as string, blocks };
    };
    const plan = await make('Plan');
    const notes = await make('Notes');

    const page = await owner.context.newPage();
    await countDraws(page);
    const url = new URL(plan.path, door.origin);
    url.searchParams.set('tabs', `-,${notes.id}`);
    await page.goto(url.href);
    const whole = async ({ blocks }: { blocks: string[] }) => {
      await expect(page.locator(`[data-block-id="${blocks.at(-1)}"] img`)).toBeVisible();
      await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
      return settled(page);
    };
    await whole(plan);
    const switches: Record<string, string> = {};
    const passes: Record<string, unknown> = {};
    for (const [visit, next] of [
      ['first visit', notes],
      ['return', plan],
      ['second return', notes],
    ] as const) {
      await page.evaluate(() => {
        (window as unknown as { blockDraws: { draws: Draws } }).blockDraws.draws = {};
      });
      await page.locator(`[data-document-tab="${next.id}"]`).click();
      const drawn = await whole(next);
      switches[visit] = next.blocks.map((id) => drawn[id]?.length ?? 0).join(' ');
      // What was new, for the failure's reader.
      passes[visit] = drawn[next.blocks[1]!];
    }
    const once = plan.blocks.map(() => 1).join(' ');
    expect(switches, JSON.stringify(passes, null, 1)).toEqual({
      'first visit': once,
      return: once,
      'second return': once,
    });
  });
});

// #9184: a key drew every block of the page five times, so a key on a long page showed late.
test('typing in a block, and an agent writing in one, draw that block alone', async () => {
  test.setTimeout(180_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'owner', { talk: true });
    const { TMT_AGENT: _, ...person } = world.env();
    const colab = async (...args: string[]) =>
      JSON.parse(
        (await promisify(execFile)(world.binaries.colab, [...args, '--json'], { env: person }))
          .stdout,
      );
    const { pageId, path } = await colab('page', 'create', '--title', 'Long', '--no-open');
    const add = async (type: string, ...more: string[]) =>
      (await colab('block', 'insert', pageId, '--type', type, ...more)).blockIds[0] as string;
    const typed = await add('paragraph', '--text', 'Typed here');
    const written = await add('paragraph', '--text', 'Written by an agent');
    const card = await add('card', '--props', '{"title":"A card"}');
    const others = {
      heading: await add('heading', '--props', '{"level":2}', '--text', 'A part'),
      paragraph: await add('paragraph', '--text', 'A line'),
      list: await add('list', '--props', '{"style":"number"}', '--text', 'First'),
      todo: await add('todo', '--text', 'A task'),
      table: await add(
        'table',
        '--props',
        '{"columns":[{"id":"c1","name":"Name"},{"id":"c2","name":"State"}]}',
      ),
      card,
      'in the card': await add('paragraph', '--parent', card, '--text', 'Inside'),
    };
    const page = await owner.context.newPage();
    await countDraws(page);
    await page.goto(new URL(path, door.origin).href);
    await expect(page.locator(`[data-block-id="${others['in the card']}"]`)).toBeVisible();
    await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
    const block = page.locator(`[data-block-id="${typed}"]`);
    await block.click();
    await page.keyboard.press('End');
    await page.mouse.move(2, 2);
    await settled(page);
    const drawn = async (act: () => Promise<void>) => {
      await page.evaluate(() => {
        (window as unknown as { blockDraws: { draws: Draws } }).blockDraws.draws = {};
      });
      await act();
      const now = await settled(page);
      return {
        typed: !!now[typed],
        written: !!now[written],
        others: Object.entries(others).flatMap(([name, id]) =>
          now[id] ? [`${name} ${now[id].length}`] : [],
        ),
      };
    };
    expect(
      await drawn(async () => {
        for (const letter of ' abc') {
          await page.keyboard.type(letter);
          // Long enough for each letter to go out and come back on its own.
          await expect
            .poll(async () => JSON.stringify(await colab('page', 'read', pageId)))
            .toContain(((await block.textContent()) ?? '').trim());
        }
      }),
    ).toEqual({ typed: true, written: false, others: [] });
    await expect(block).toContainText('Typed here abc');
    expect(
      await drawn(async () => {
        await colab(
          'block',
          'text',
          pageId,
          written,
          '--find',
          'by an agent',
          '--replace',
          'again',
        );
        await expect(page.locator(`[data-block-id="${written}"]`)).toContainText('Written again');
      }),
    ).toEqual({ typed: false, written: true, others: [] });

    // #9243: the same while the person types in Chat, whose own keys draw no block.
    await openChat(page);
    const message = page
      .getByTestId('chat-panel')
      .getByRole('combobox', { name: 'Message', exact: true });
    await message.click();
    await settled(page);
    expect(await drawn(() => page.keyboard.type('A question'))).toEqual({
      typed: false,
      written: false,
      others: [],
    });
    expect(
      await drawn(async () => {
        const write = colab(
          'block',
          'text',
          pageId,
          written,
          '--find',
          'again',
          '--replace',
          'while a person types',
        );
        await page.keyboard.type(' about the page', { delay: 60 });
        await write;
        await expect(page.locator(`[data-block-id="${written}"]`)).toContainText(
          'Written while a person types',
        );
      }),
    ).toEqual({ typed: false, written: true, others: [] });
    await expect(message).toHaveText('A question about the page');

    // Chat's messages stay as they are when an agent changes the page: each read the list of the
    // page's blocks, for the names of the blocks it cites, also when it cites none.
    const said = page.getByTestId('chat-panel').getByTestId('comment-entry');
    for (const words of ['A question about the page', `See colab://block/${pageId}/${written}`]) {
      await message.fill(words);
      const before = await said.count();
      await expect(async () => {
        if ((await message.textContent()) !== '') await message.press('Enter');
        await expect(said).toHaveCount(before + 1, { timeout: 1000 });
      }).toPass({ timeout: 30_000 });
      await expect(message).toHaveText('');
    }
    await expect(said.nth(1).locator('[data-block-reference]')).toContainText('Written while');
    await settled(page);
    const ids = await said.evaluateAll((turns) =>
      turns.map((turn) => (turn as HTMLElement).dataset.messageId!),
    );
    await page.evaluate(() => {
      (window as unknown as { blockDraws: { draws: Draws } }).blockDraws.draws = {};
    });
    await colab('block', 'text', pageId, written, '--find', 'Written', '--replace', 'Changed');
    // The one that cites the block shows its new name.
    await expect(said.nth(1).locator('[data-block-reference]')).toContainText('Changed while');
    const now = await settled(page);
    expect(!!now[ids[0]!], 'the message that cites nothing is drawn').toBe(false);
    expect(!!now[ids[1]!], 'the message that cites the block is drawn').toBe(true);
  });
});
