import { expect, test, type Page } from '@playwright/test';
import { homeList, openMountedList, showAllPages } from '../test/home-list.js';
import { freePort, run } from './harness/ask.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

// #9479: archived topics are listed from the serve, stay when their page is deleted, and come back
// from there, also when another tab was first.
test.afterEach(disposeActiveWorlds);

test('archived topics are in the list, stay without their page, and come back', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const { context } = await pairBrowser(world, 'archived');
    const cli = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const { pageId } = cli('page', 'create', '--title', 'Plan', '--structured', '--no-open') as {
      pageId: string;
    };
    const topic = (title: string) => {
      const { blockIds } = cli('block', 'insert', pageId, '--type', 'heading', '--text', title) as {
        blockIds: string[];
      };
      cli('block', 'topic', pageId, blockIds[0]!);
      cli('topic', 'archive', pageId, blockIds[0]!);
      return blockIds[0]!;
    };
    topic('Launch');
    const old = topic('Old measures');

    const open = async () => {
      const page = await context.newPage();
      await openMountedList(page, `${door.address}/x/colab/`, '/colab/work/list');
      return page;
    };
    const archived = async (page: Page) => {
      await homeList(page)
        .getByRole('tab', { name: /^Archived/ })
        .click();
      return homeList(page).getByRole('region', { name: 'Topics' });
    };
    const first = await open();
    const topics = await archived(first);
    await expect(topics.getByRole('listitem')).toHaveCount(2);
    await topics.getByRole('button', { name: 'Bring back “Launch”' }).click();
    await expect(topics.getByRole('status')).toHaveText(
      '“Launch” is back on “Plan”. Open the page',
    );
    await expect(topics.getByRole('listitem')).toHaveCount(1);

    // A second tab deletes the page. The first one still shows the topic as one of that page.
    const second = await open();
    await showAllPages(second);
    await homeList(second).getByRole('button', { name: 'More for Plan' }).click();
    await second.getByRole('menuitem', { name: 'Delete' }).click();
    const question = second.getByRole('dialog', { name: 'Delete “Plan”?' });
    await expect(question).toContainText('1 archived topic stays. You find it under Archived.');
    await question.getByRole('button', { name: 'Delete page' }).click();
    await expect(question).toHaveCount(0);
    const rest = await archived(second);
    await expect(rest.getByRole('listitem')).toHaveText([/Old measures.*Its page is deleted/]);

    // Both bring it back, one after the other, and are told the same.
    for (const list of [topics, rest]) {
      await list.getByRole('button', { name: 'Bring back “Old measures”' }).click();
      await expect(list.getByRole('status')).toHaveText(
        '“Old measures” is now a page of its own. Open the page',
      );
      await expect(list.getByRole('listitem')).toHaveCount(0);
    }
    await rest.getByRole('link', { name: 'Open the page' }).click();
    await expect(second).toHaveTitle(/Old measures/);
    expect(cli('topic', 'ls')).toEqual({ topics: [], unread: 0 });
    expect(cli('ls').pages.map((page: { pageId: string }) => page.pageId)).toEqual([old]);
  });
});
