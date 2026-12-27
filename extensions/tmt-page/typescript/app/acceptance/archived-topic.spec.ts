import { expect, test } from '@playwright/test';
import { commentsClose, commentsRegion, discussionThread } from '../test/comments-region.js';
import { pageAction } from '../test/page-actions.js';
import { annotationInput, freePort, run } from './harness/ask.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

// #9479: an archived topic opens as a page that is only read, with the comments it had, and comes
// back from there.
test.afterEach(disposeActiveWorlds);

const shots = process.env.TMT_ARCHIVED_TOPIC_SHOTS;

for (const [width, height] of [
  [1440, 900],
  [390, 844],
] as const) {
  test(`an archived topic is read with its comments and comes back, ${width}px wide`, async () => {
    test.setTimeout(120_000);
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const { context } = await pairBrowser(world, 'archived-topic');
      const cli = (...args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
      const { pageId } = cli('create', '--title', 'Plan', '--structured', '--no-open');
      const [topic] = cli('block', 'insert', pageId, '--type', 'heading', '--text', 'Launch')
        .blockIds as string[];
      const text = ['--type', 'paragraph', '--text', 'We start on Monday.', '--after', topic!];
      const [words] = cli('block', 'insert', pageId, ...text).blockIds as string[];
      cli('block', 'topic', pageId, topic!);

      const page = await context.newPage();
      page.setDefaultTimeout(20_000);
      await page.setViewportSize({ width: 1440, height: 900 });
      await page.goto(`${door.origin}/page/${pageId}`);
      const block = page.locator(`[data-block-id="${words}"]`).first();
      await block.hover();
      await block.getByRole('button', { name: 'Comment on block', exact: true }).click();
      const compose = page.getByRole('dialog', { name: 'Annotate selection' });
      await (await annotationInput(compose)).fill('Is **Monday** sure?');
      await compose.getByRole('button', { name: /^(Send|Comment)$/ }).click();
      await expect(discussionThread(page)).toContainText('Is Monday sure?');
      const share = page.getByRole('button', { name: 'Share', exact: true });
      const filter = page.getByLabel('Thread filter');
      await expect(share).toBeVisible();
      await expect(filter).toBeVisible();
      cli('topic', 'archive', pageId, topic!);

      await page.setViewportSize({ width, height });
      await page.goto(`${door.origin}/page/${pageId}`);
      await page.getByRole('link', { name: /Launch/ }).click();
      const notice = page.locator('.page-lifecycle-notice');
      await expect(notice).toContainText('Read only. Open its page');
      // Its words stand in one row, on a phone too.
      const row = await notice.locator('.tmt-ui-notice-body').boundingBox();
      expect(row!.height).toBeLessThan(28);
      const kept = page.locator(`[data-block-id="${words}"]`);
      await expect(kept).toContainText('We start on Monday.');
      await kept.click();
      await expect(page.locator('[contenteditable="true"]')).toHaveCount(0);
      // The serve shares no archived topic.
      await expect(share).toHaveCount(0);

      // Nothing of the record is read before Comments opens.
      await expect(page.locator('.topic-record, .topic-record-note')).toHaveCount(0);
      await notice.getByRole('button', { name: 'Read its comments' }).click();
      const comments = commentsRegion(page);
      await expect(comments.locator('.comment-body')).toHaveText('Is Monday sure?');
      await expect(comments.locator('.comment-body strong')).toHaveText('Monday');
      await expect(comments.getByRole('textbox')).toHaveCount(0);
      await expect(filter).toHaveCount(0);
      if (shots)
        for (const colorScheme of ['light', 'dark'] as const) {
          await page.emulateMedia({ colorScheme });
          await page.screenshot({
            animations: 'disabled',
            path: `${shots}/comments-${width}-${colorScheme}.png`,
          });
        }
      await commentsClose(page, 'empty').click();
      await expect(comments).toBeHidden();
      if (shots)
        for (const colorScheme of ['light', 'dark'] as const) {
          await page.emulateMedia({ colorScheme });
          await page.screenshot({
            animations: 'disabled',
            path: `${shots}/page-${width}-${colorScheme}.png`,
          });
        }

      await notice.getByRole('button', { name: 'Bring back' }).click();
      await expect(page).toHaveTitle(/Plan/);
      await expect(page.locator(`[data-block-id="${words}"]`).first()).toBeVisible();
      expect(cli('topic', 'ls')).toEqual({ topics: [], unread: 0 });

      // Manage opens for an archived topic too, and only deletes it.
      cli('topic', 'archive', pageId, topic!);
      await page.goto(`${door.origin}/page/${pageId}`);
      const line = page.getByRole('link', { name: /Launch/ });
      const href = (await line.getAttribute('href'))!;
      await line.click();
      await expect(notice).toContainText('Read only.');
      const dialog = page.locator('dialog.management-dialog');
      const lifecycle = dialog.getByRole('region', { name: 'Page lifecycle' });
      const erase = async () => {
        await lifecycle.getByRole('button').click();
        await dialog.getByRole('button', { name: 'Delete page', exact: true }).click();
      };
      // Its line cannot go while its page takes no edit, so the topic stays and the dialog says why.
      cli('archive', pageId);
      await (await pageAction(page, 'Manage page')).click();
      await erase();
      await expect(dialog.getByRole('alert')).toContainText('The page of this topic is archived.');
      cli('unarchive', pageId);
      await page.reload();
      await expect(notice).toContainText('Read only.');
      await (await pageAction(page, 'Manage page')).click();
      await expect(lifecycle.getByRole('button')).toHaveText(['Delete page…']);
      await expect(dialog.getByRole('region')).toHaveCount(1);
      await expect(dialog).toContainText('Archived: readable, but no one can edit it');
      await erase();
      await expect(dialog.locator('.management-dialog-body').getByRole('status')).toContainText(
        'Done.',
      );
      expect(cli('topic', 'ls')).toEqual({ topics: [], unread: 0 });
      await page.goto(`${door.origin}/page/${pageId}`);
      await expect(page).toHaveTitle(/Plan/);
      await expect(page.getByRole('link', { name: /Launch/ })).toHaveCount(0);
      // A line that stayed behind, as after a crash, leads to a page that says so.
      await page.goto(new URL(href, door.origin).href);
      await expect(page.getByText('This page was deleted.', { exact: true })).toBeVisible();
    });
  });
}
