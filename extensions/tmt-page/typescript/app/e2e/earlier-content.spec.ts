import { expect, test, type Page } from '@playwright/test';

type Kind = 'text' | 'removed' | 'empty' | 'long' | 'long-removed';
async function mount(page: Page, kind: Kind) {
  // Load the app styles without starting a router on the root that the fixture replaces.
  await page.goto('/test/ask-page-browser.html');
  await page.evaluate(async (kind) => {
    const path = '/test/earlier-content-browser.tsx';
    (await import(path)).mount(kind);
  }, kind);
}

test('an earlier text shows what is gone, and comes back', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 800 });
  await mount(page, 'text');
  const dialog = page.getByRole('dialog', { name: 'Earlier text' });
  const versions = dialog.getByRole('list', { name: 'Versions' });
  await expect(versions.getByRole('button')).toHaveText([
    /Today 14:20Ben/,
    /Today 13:50tmt-gui-lead/,
    /Yesterday 18:10Ben/,
    /, 09:30Unknown/,
  ]);
  await expect(dialog.locator('mark')).toHaveCount(0);
  await versions.getByRole('button', { name: /Today 13:50/ }).click();
  await expect(dialog.locator('mark')).toHaveText('週末由 Ben 試用兩頁，');
  await expect(dialog.getByText('Highlighted: not in the text now.')).toBeVisible();

  // On a phone the text and its buttons come first, and nothing is wider than the screen.
  const top = async (name: string) => (await dialog.locator(name).boundingBox())!.y;
  expect(await top('.earlier-shown')).toBeLessThan(await top('.earlier-actions'));
  expect(await top('.earlier-actions')).toBeLessThan(await top('.earlier-versions'));
  expect(await dialog.evaluate((node) => node.scrollWidth - node.clientWidth)).toBe(0);

  await dialog.getByRole('button', { name: 'Put this text back' }).click();
  await expect(page.getByTestId('result')).toHaveText(/週末由 Ben 試用兩頁/);
  await mount(page, 'empty');
  await expect(dialog.getByText('This block had no other text in the last 7 days.')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByTestId('result')).toHaveText('closed');
});

test('removed blocks come back one by one', async ({ page }) => {
  await mount(page, 'removed');
  const dialog = page.getByRole('dialog', { name: 'Removed blocks' });
  const rows = dialog.getByRole('listitem');
  await expect(rows).toHaveCount(3);
  await expect(rows.nth(0)).toContainText('Paragraph · removed by Ben · today 11:05');
  await expect(rows.nth(2)).toContainText('Cardwith 3 blocks in it · removed ');
  await rows.nth(0).getByRole('button').click();
  await expect(rows).toHaveCount(2);
  await expect(dialog.getByRole('status')).toHaveText('The block is back.');
  await expect(dialog.getByRole('status')).toBeFocused();
  // One that cannot come back stays in the list, and the dialog says so.
  await dialog.getByRole('button', { name: 'Put back: 要先問 PM 的三件事' }).click();
  await expect(dialog.getByRole('status')).toHaveText(
    'The block was not put back. Reload the page, then try again.',
  );
  await expect(rows).toHaveCount(2);
});

test('switching older versions keeps the preview, restore and selection in reach', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mount(page, 'long');
  const dialog = page.getByRole('dialog');
  const versions = dialog.getByRole('list', { name: 'Versions' }).getByRole('button');
  const restore = dialog.getByRole('button', { name: 'Put this text back' });
  for (const index of [13, 10, 7]) {
    const version = versions.nth(index);
    await version.click();
    await expect(version).toBeFocused();
    await expect(version).toHaveAttribute('aria-current', 'true');
    await expect(dialog.locator('.earlier-words')).toHaveText(new RegExp('^' + index + ' '));
    for (const target of [version, restore, dialog.locator('.earlier-words')])
      await expect(target).toBeInViewport({ ratio: 0.99 });
  }
  await restore.click();
  await expect(page.getByTestId('result')).toHaveText(/^7 /);
});

test('long texts and names stay inside both dialogs', async ({ page }) => {
  for (const width of [390, 1440]) {
    await page.setViewportSize({ width, height: 800 });
    for (const kind of ['long', 'long-removed'] as const) {
      await mount(page, kind);
      const dialog = page.getByRole('dialog');
      await expect(dialog.getByRole('listitem')).toHaveCount(14);
      const wider = await dialog.evaluate((node) =>
        [node, ...node.querySelectorAll('.earlier-text, .earlier-shown, .earlier-removed')]
          .filter((part) => part.scrollWidth > part.clientWidth)
          .map((part) => part.className),
      );
      expect(wider, `${kind} at ${width}`).toEqual([]);
    }
  }
});
