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
      for (let n = 1; n <= 50; n++) blocks.push(await add(pageId, `${title}, line ${n}`));
      return { id: pageId as string, path: path as string, blocks };
    };
    const plan = await make('Plan');
    const notes = await make('Notes');
    // An agent holds a block across a visit and a return.
    await colab(world.env(agent.pane), 'block', 'lock', notes.id, notes.blocks[1]!);

    const page = await owner.context.newPage();
    // Every mark ever set, also one that is gone again before a test could look.
    await page.addInitScript(() => {
      const marked: string[] = [];
      Object.assign(window, { marked, mounted: [] });
      new MutationObserver((changes) => {
        for (const { target, attributeName, oldValue, addedNodes } of changes) {
          for (const node of addedNodes) {
            if (!(node instanceof Element)) continue;
            const block = node.matches('[data-block-id]')
              ? node
              : node.querySelector('[data-block-id]');
            if (block)
              (window as unknown as { mounted: string[] }).mounted.push(
                block.getAttribute('data-block-id')!,
              );
            if (node.matches('[data-testid="block-lock"][data-updated]')) marked.push('lock');
          }
          if (oldValue !== null || !(target instanceof HTMLElement)) continue;
          if (attributeName === 'data-recent-update') marked.push(target.dataset.blockId!);
          if (attributeName === 'data-updated' && target.dataset.testid === 'block-lock')
            marked.push('lock');
        }
      }).observe(document, {
        subtree: true,
        childList: true,
        attributeOldValue: true,
        attributeFilter: ['data-recent-update', 'data-updated'],
      });
    });
    const marked = () =>
      page.evaluate(() => (window as unknown as { marked: string[] }).marked.slice());
    const url = new URL(plan.path, door.origin);
    url.searchParams.set('tabs', `-,${notes.id}`);
    await page.goto(url.href);
    const live = async ({ blocks }: { blocks: string[] }) => {
      await expect(page.locator(`[data-block-id="${blocks.at(-1)}"]`)).toBeVisible();
      await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
    };
    await live(plan);

    // Notes for the first time, then both pages again, twice.
    for (const [turn, next] of [notes, plan, notes, plan].entries()) {
      // The current tree can stay while the loader works. The first newly mounted blocks
      // must belong to the destination, even if React replaces them before the next paint.
      await page.evaluate(() => {
        (window as unknown as { mounted: string[] }).mounted.length = 0;
      });
      await page.locator(`[data-document-tab="${next.id}"]`).click();
      await live(next);
      const first = await page.evaluate(
        () => (window as unknown as { mounted: string[] }).mounted[0],
      );
      if (next === notes) await expect(page.getByTestId('block-lock')).toHaveCount(1);
      if (turn === 2) {
        // Releasing a lock without editing must not reveal a hidden change.
        await colab(world.env(agent.pane), 'block', 'unlock', notes.id);
        await expect(page.getByTestId('block-lock')).toHaveCount(0);
      }
      expect(await marked(), `switch ${turn + 1}`).toEqual([]);
      expect(next.blocks).toContain(first);
    }

    const fresh = await add(plan.id, 'Added while the page is open');
    await expect(page.locator(`[data-block-id="${fresh}"]`)).toBeVisible();
    await expect.poll(marked).toEqual([fresh]);
  });
});
