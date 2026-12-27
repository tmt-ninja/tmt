import { expect, test, type Page } from '@playwright/test';
import { attach, fixture, mount, openChat, PNG, send } from '../test/attachment-page.js';
import { reviewScreenshot } from './captures.js';

// A message stands in Chat at once, also while its photo still uploads (#9337).
const call = (page: Page, method: string) =>
  page.evaluate(
    async ([fixture, method]) => (await import(fixture!))[method!](),
    [fixture, method],
  );
const warns = (page: Page) =>
  page.evaluate(() => !window.dispatchEvent(new Event('beforeunload', { cancelable: true })));

for (const width of [390, 1440])
  for (const theme of ['light', 'dark'] as const)
    test(`a message says that its photo uploads and then that it is stored, and nothing moves (${width} ${theme})`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 844 });
      await page.emulateMedia({ colorScheme: theme });
      await mount(page);
      const { panel, input } = await openChat(page);
      await call(page, 'pauseAttachmentUploads');
      await input.fill('Our photo.');
      await attach(page, [{ name: 'coast.png', mimeType: 'image/png', buffer: PNG }]);
      expect(await warns(page)).toBe(false);
      await send(page).click();
      const line = panel.getByTestId('upload-line');
      await expect(line).toHaveText('Uploading photo… 50%');
      const words = panel.getByText('Our photo.', { exact: true });
      const places = async () => [await words.boundingBox(), (await line.boundingBox())!.y];
      const before = await places();
      await reviewScreenshot(page, `9337-uploading-${width}-${theme}.png`);
      // Leaving now would lose the photo, so the browser asks first.
      expect(await warns(page)).toBe(true);
      await call(page, 'resumeAttachmentUploads');
      await expect(line).toHaveText('Photo saved');
      await expect(panel.getByTestId('comment-echo')).toHaveCount(0);
      expect(await places()).toEqual(before);
      expect(await warns(page)).toBe(false);
      await reviewScreenshot(page, `9337-stored-${width}-${theme}.png`);
    });

test('a message with files names what it stores, and one without says nothing', async ({
  page,
}) => {
  await mount(page);
  const { panel, input } = await openChat(page);
  await input.fill('Words alone.');
  await send(page).click();
  await expect(panel.getByTestId('comment-entry')).toHaveCount(1);
  await expect(panel.getByTestId('upload-line')).toHaveCount(0);
  await input.fill('Two of them.');
  await attach(page, [
    { name: 'coast.png', mimeType: 'image/png', buffer: PNG },
    { name: 'plan.txt', mimeType: 'text/plain', buffer: Buffer.from('by train') },
  ]);
  await send(page).click();
  await expect(panel.getByTestId('upload-line')).toHaveText('Files saved');
});

for (const theme of ['light', 'dark'] as const)
  test(`a photo that was cut off is said to be not saved, and its words can be put back (${theme})`, async ({
    page,
  }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.emulateMedia({ colorScheme: theme });
    const open = async () => {
      await page.goto('/');
      await page.evaluate(
        async (path) => (await import(path)).mount({ attachments: true, drafts: 'session' }),
        fixture,
      );
      await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
    };
    await open();
    const first = await openChat(page);
    await call(page, 'pauseAttachmentUploads');
    await first.input.fill('Our photo.');
    await attach(page, [{ name: 'coast.png', mimeType: 'image/png', buffer: PNG }]);
    await send(page).click();
    await expect(first.panel.getByTestId('upload-line')).toContainText('Uploading photo…');
    page.once('dialog', (dialog) => void dialog.accept());
    await open();
    // Chat was open before, so it is again: in this page, and in the boot app hidden behind it.
    const panel = page.locator('#ask-page-fixture .discussion-region[data-panel="chat"]');
    const input = panel.getByRole('combobox', { name: 'Message', exact: true });
    const kept = panel.getByTestId('saved-draft');
    await expect(kept).toContainText('Our photo.');
    await expect(kept).toContainText('Not sent. The photo was not saved: attach it again.');
    await reviewScreenshot(page, `9337-cut-390-${theme}.png`);
    await kept.getByRole('button', { name: 'Put back in message' }).click();
    await expect(input).toHaveText('Our photo.');
    await expect(kept).toHaveCount(0);
  });
