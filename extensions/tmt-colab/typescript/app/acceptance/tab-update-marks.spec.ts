import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { expect, test } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { freePort } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

// #9038: the new page was first drawn with the blocks of the page before it, so each of its own
// blocks counted as changed: a tab change marked the whole page "Updated just now".
test('a tab change marks no block as updated; a change made afterwards is marked', async () => {
  test.setTimeout(150_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'owner');
    const agent = await world.startAgent('gui-claude');
    const { TMT_AGENT: _, ...person } = world.env();
    const colab = async (env: NodeJS.ProcessEnv, ...args: string[]) =>
      JSON.parse(
        (await promisify(execFile)(world.binaries.colab, [...args, '--json'], { env })).stdout,
      );
    const add = async (id: string, text: string): Promise<string> =>
      (await colab(person, 'block', 'insert', id, '--type', 'paragraph', '--text', text))
        .blockIds[0];
    const make = async (title: string) => {
      const { pageId, path } = await colab(person, 'page', 'create', '--title', title, '--no-open');
      const blocks = [];
      for (let n = 1; n <= 4; n++) blocks.push(await add(pageId, `${title}, line ${n}`));
      return { id: pageId as string, path: path as string, blocks };
    };
    const plan = await make('Plan');
    const notes = await make('Notes');
    // An agent works on one page all the time.
    await colab(world.env(agent.pane), 'block', 'lock', notes.id, notes.blocks[1]!);

    const page = await owner.context.newPage();
    // Every mark ever set, also one that is gone again before a test could look.
    await page.addInitScript(() => {
      const marked: string[] = [];
      Object.assign(window, { marked });
      new MutationObserver((changes) => {
        for (const { target } of changes) {
          const { blockId, recentUpdate, testid, updated } = (target as HTMLElement).dataset;
          if (recentUpdate) marked.push(blockId!);
          if (testid === 'block-lock' && updated) marked.push('lock');
        }
      }).observe(document, {
        subtree: true,
        attributes: true,
        attributeFilter: ['data-recent-update', 'data-updated'],
      });
    });
    const marked = () =>
      page.evaluate(() => (window as unknown as { marked: string[] }).marked.splice(0));
    const url = new URL(plan.path, door.origin);
    url.searchParams.set('tabs', `-,${notes.id}`);
    await page.goto(url.href);
    const live = async ({ blocks }: { blocks: string[] }) => {
      await expect(page.locator(`[data-block-id="${blocks[3]}"]`)).toBeVisible();
      await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
    };
    await live(plan);

    // Notes for the first time, then both pages again, twice.
    for (const [turn, next] of [notes, plan, notes, plan].entries()) {
      await page.locator(`[data-document-tab="${next.id}"]`).click();
      await live(next);
      if (next === notes) await expect(page.getByTestId('block-lock')).toHaveCount(1);
      expect(await marked(), `switch ${turn + 1}`).toEqual([]);
    }

    const fresh = await add(plan.id, 'Added while the page is open');
    await expect(page.locator(`[data-block-id="${fresh}"]`)).toBeVisible();
    await expect.poll(marked).toEqual([fresh]);
  });
});
