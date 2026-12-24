import { execFile } from 'node:child_process';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { expect, test, type Page } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { freePort } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

/** Per block, the inputs that were new at each of its drawings after the first. */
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
      child?: Fiber | null;
      sibling?: Fiber | null;
    }
    const seen = new Map<string, { props: Record<string, unknown> }>();
    const log = { draws: {} as Record<string, string[][]> };
    Object.assign(window, { blockDraws: log });
    const visit = (root: { current: Fiber }) => {
      const stack = [root.current];
      const there = new Set<string>();
      while (stack.length) {
        const fiber = stack.pop()!;
        const props = fiber.memoizedProps;
        const block = props?.block as { id?: string } | undefined;
        if (fiber.tag === 0 && props && block?.id && 'pointer' in props && 'tree' in props) {
          there.add(block.id);
          const last = seen.get(block.id);
          if (last?.props !== props) {
            const changed = last
              ? Object.keys({ ...last.props, ...props }).filter(
                  (key) =>
                    typeof props[key] !== 'function' && !Object.is(last.props[key], props[key]),
                )
              : ['first'];
            (log.draws[block.id] ??= []).push(changed);
            seen.set(block.id, { props });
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
    console.log(`BLOCK DRAWS ${JSON.stringify({ switches, passes }, null, 1)}`);
    const once = plan.blocks.map(() => 1).join(' ');
    expect(switches, JSON.stringify(passes, null, 1)).toEqual({
      'first visit': once,
      return: once,
      'second return': once,
    });
  });
});
