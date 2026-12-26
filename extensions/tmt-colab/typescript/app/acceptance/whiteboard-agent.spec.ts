import { expect, test, type Page } from '@playwright/test';
import { boardPage } from './harness/board-page.js';
import { composeChat, freePort, run, sendChat } from './harness/ask.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

/** An agent reads a conversation's board and draws on it, and a person takes that back (#9466). */
test.afterEach(disposeActiveWorlds);

type Item = { id: string; kind: string } & Record<string, unknown>;
const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true });
const ids = (page: Page) =>
  page.evaluate(() =>
    (
      (
        window as unknown as { tmtBoard?: { items(): { items: { id: string }[] } } }
      ).tmtBoard?.items().items ?? []
    ).map(({ id }) => id),
  );

test('an agent that was asked draws on the board, and Undo takes back only that', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const sol = await world.startAgent('sol');
    const link = boardPage(world, door.address);
    const { pages } = JSON.parse(run(world, world.binaries.colab, ['ls', '--json'])) as {
      pages: { pageId: string }[];
    };
    const { pageId } = pages[0]!;
    const command = (verb: 'show' | 'draw', ops?: object[]) =>
      JSON.parse(
        run(
          world,
          world.binaries.colab,
          ['board', verb, pageId, ...(ops ? ['--file', '-'] : []), '--json'],
          ops && JSON.stringify(ops),
          sol.pane,
        ),
      ) as { items: Item[]; removed?: string[] };
    const { context } = await pairBrowser(world, 'ann', { talk: true });
    const ann = await context.newPage();
    await ann.setViewportSize({ width: 1440, height: 900 });
    await ann.goto(link);

    await test.step('not before somebody asked it in that conversation', async () => {
      expect(() => command('show')).toThrow(/COLAB_NOT_ASKED/);
      await sendChat(ann, await composeChat(ann, sol, 'Where should "Forgot password" go?'));
      await expect.poll(() => sol.received().length).toBe(1);
      expect(command('show').items).toEqual([]);
    });

    const flow = [
      { id: 'login', put: { kind: 'box', text: 'Log in' } },
      { id: 'forgot', put: { kind: 'box', text: 'Forgot password' } },
      { id: 'to', put: { kind: 'arrow', from: 'login', to: 'forgot', text: 'below' } },
    ];
    const note = ann.getByText('sol added 3 things');
    await test.step('the closed board says so, and shows it once it is open', async () => {
      const { items } = command('draw', flow);
      expect(items.map(({ id, by, color }) => [id, by, color])).toEqual([
        ['login', 'sol', 'blue'],
        ['forgot', 'sol', 'blue'],
        ['to', 'sol', 'blue'],
      ]);
      await button(ann, 'Whiteboard, an agent drew on it').click();
      await expect(note).toBeVisible({ timeout: 30_000 });
      await expect.poll(() => ids(ann)).toEqual(['login', 'forgot', 'to']);
    });

    await test.step('Undo takes it back for everyone', async () => {
      await button(ann, 'Undo what sol added').click();
      await expect(note).toBeHidden();
      await expect.poll(() => command('show').items).toEqual([]);
    });

    await test.step('it draws the same again on the open board, and what a person drew stays', async () => {
      await ann.evaluate(() => {
        const { tmtBoard } = window as unknown as { tmtBoard: { edit(change: object): void } };
        tmtBoard.edit({ put: [{ id: 'mine', kind: 'box', at: [100, 100, 150, 60] }] });
      });
      await expect.poll(() => command('show').items.map(({ id }) => id)).toEqual(['mine']);
      command('draw', flow);
      await expect(note).toBeVisible();
      await expect.poll(() => ids(ann)).toEqual(['mine', 'login', 'forgot', 'to']);
      // Beside what is there, and not on it.
      const placed = command('show').items.filter(({ kind }) => kind === 'box');
      const [mine, ...added] = placed.map(({ at }) => at as number[]);
      for (const [x] of added) expect(x).toBeGreaterThan(mine![0]! + mine![2]!);
      await button(ann, 'Undo what sol added').click();
      await expect.poll(() => command('show').items.map(({ id }) => id)).toEqual(['mine']);
      await expect.poll(() => ids(ann)).toEqual(['mine']);
    });

    await test.step('and Keep holds after a reload', async () => {
      command('draw', [{ id: 'mine', set: { text: 'Under the button', color: 'red' } }]);
      await expect(ann.getByText('sol changed 1 of yours')).toBeVisible();
      await button(ann, 'Keep').click();
      await ann.reload();
      await button(ann, 'Whiteboard').click();
      await expect(button(ann, 'Give to agent')).toBeEnabled({ timeout: 30_000 });
      await expect.poll(() => ids(ann)).toEqual(['mine']);
      await expect(ann.getByText('sol changed 1 of yours')).toHaveCount(0);
    });
  });
});
