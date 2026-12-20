import { expect, test, type Page } from '@playwright/test';

import { reviewScreenshot } from './captures.js';

async function mount(page: Page) {
  await page.goto('/');
  await page.evaluate(async () => {
    const path = '/test/page-list-browser.tsx';
    await (await import(path)).mountPageList('shells', '/settings');
  });
  return page.locator('#list-fixture');
}
for (const theme of ['light', 'dark'] as const)
  for (const width of [1586, 1440, 390])
    test(`machine settings stay CLI managed, ${width} ${theme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 992 });
      await page.emulateMedia({ colorScheme: theme });
      const app = await mount(page);
      // The page names itself in its head row, the pill's row (#7305); the bar names nothing.
      await expect(app.locator('.tmt-ui-topbar')).toBeVisible();
      await expect(
        app.locator('[data-shell-head-row]').getByRole('heading', { level: 1, name: 'Settings' }),
      ).toBeVisible();
      const panel = app.getByRole('region', { name: 'Machine settings', exact: true });
      await expect(panel).toBeVisible();
      await expect(panel.locator('.colab-settings-value')).toHaveCount(0);
      await expect(panel).not.toContainText('180 days');
      await expect(app.getByRole('button', { name: 'Copy', exact: true })).toBeEnabled();
      const fits = () => page.evaluate(() => document.documentElement.scrollWidth);
      expect(await fits()).toBeLessThanOrEqual(width);
      await reviewScreenshot(page, `settings-general-${width}-${theme}.png`);
      const commands = app.getByText('How to change these settings', { exact: true });
      await commands.click();
      await expect(app.locator('.colab-settings-commands')).toContainText(
        'tmt colab settings page-store',
      );
      await expect(app.getByText('tmt colab serve', { exact: true })).toBeVisible();
      expect(await fits()).toBeLessThanOrEqual(width);
      await reviewScreenshot(page, `settings-commands-${width}-${theme}.png`, { fullPage: true });
      await commands.click();
      await app.getByRole('tab', { name: 'Templates' }).click();
      await expect(app.getByRole('radio', { name: 'Default: starter' })).toBeChecked();
      await expect(app.getByRole('button', { name: 'Preview report' })).toBeVisible();
      expect(await fits()).toBeLessThanOrEqual(width);
      await reviewScreenshot(page, `settings-templates-${width}-${theme}.png`);
      const preview = app.getByRole('button', { name: 'Preview report' });
      await preview.click();
      const dialog = page.getByRole('dialog', { name: 'New page' });
      await expect(dialog.getByRole('option', { selected: true })).toContainText('report');
      expect(await fits()).toBeLessThanOrEqual(width);
      await reviewScreenshot(page, `settings-preview-${width}-${theme}.png`);
      await page.keyboard.press('Escape');
      await expect(preview).toBeFocused();
      expect(await page.evaluate(() => [window.__templateDefaults, window.__newPages])).toEqual([
        [],
        [],
      ]);
    });

for (const theme of ['light', 'dark'] as const)
  for (const width of [1440, 390])
    test(`template recovery after an unconfirmed change, ${width} ${theme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 992 });
      await page.emulateMedia({ colorScheme: theme });
      await page.goto('/');
      await page.evaluate(async () => {
        const path = '/test/page-list-browser.tsx';
        await (
          await import(path)
        ).mountPageList('shells', '/colab/settings', undefined, true, undefined, true);
        window.__missingDefault = 'x'.repeat(40);
        window.__loseTemplateReply = true;
      });
      const app = page.locator('#list-fixture');
      // Hold the owner's first catalog read so the pending and retry states are observable.
      const failRead = await page.evaluateHandle(() => {
        let refuse!: () => void;
        window.__holdTemplateRead = new Promise<void>((_, reject) => {
          refuse = () => reject(new Error('Templates unavailable'));
        });
        return () => {
          window.__holdTemplateRead = undefined;
          refuse();
        };
      });
      const templates = app.getByRole('tab', { name: 'Templates' });
      await app.getByRole('tab', { name: 'General' }).press('ArrowRight');
      await expect(templates).toBeFocused();
      await expect(templates).toHaveAttribute('aria-selected', 'true');
      const panel = app.locator('#colab-settings-templates');
      await expect(panel.getByRole('status')).toContainText('Reading templates');
      await reviewScreenshot(page, `settings-loading-${width}-${theme}.png`);
      await failRead.evaluate((reject) => reject());
      await failRead.dispose();
      const retry = panel.getByRole('button', { name: 'Retry', exact: true });
      await expect(retry).toBeVisible();
      await retry.focus();
      await reviewScreenshot(page, `settings-retry-${width}-${theme}.png`);
      await retry.press('Enter');
      const warning = app.locator('.template-settings-gone');
      await expect(warning).toContainText('x'.repeat(40));
      await expect(app.getByRole('radio', { name: 'Default: starter' })).toBeFocused();
      const report = app.getByRole('radio', { name: 'Default: report' });
      await report.focus();
      await report.hover();
      await reviewScreenshot(page, `settings-missing-${width}-${theme}.png`);
      await report.press('Space');
      const failure = app.locator('.template-settings-error');
      await expect(failure).toBeVisible();
      await expect(app.getByRole('radio', { name: 'Default: starter' })).toBeChecked();
      await reviewScreenshot(page, `settings-error-${width}-${theme}.png`);
      await expect(page).toHaveURL(/\/colab\/settings\?tab=templates$/);
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(
        width,
      );
      await failure.getByRole('button', { name: 'Refresh templates' }).click();
      await expect(report).toBeChecked();
      await expect(report).toBeFocused();
      await expect(failure).toHaveCount(0);
      await expect(warning).toHaveCount(0);
      expect(await page.evaluate(() => window.__templateDefaults)).toEqual(['report']);
      await templates.press('ArrowLeft');
      await expect(page).toHaveURL(/\/colab\/settings$/);
    });

test('an injected non-default source never becomes reference values', async ({ page }) => {
  await page.goto('/');
  await page.evaluate(async () => {
    const path = '/test/colab-settings-browser.tsx';
    await (
      await import(path)
    ).mount({
      open: false,
      pageExpiryDays: null,
    });
  });
  const app = page.locator('#settings-fixture');
  await expect(app.getByRole('region', { name: 'Current settings', exact: true })).toBeVisible();
  await expect(app.locator('.colab-settings-value')).toHaveText(['Off', 'Never']);
});

test('command copy keeps trusted success and refusal without running a command', async ({
  page,
}) => {
  await page.addInitScript(() => {
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: {
        writeText: async (text: string) => {
          (window as unknown as { copied: string[] }).copied.push(text);
        },
      },
    });
    (window as unknown as { copied: string[] }).copied = [];
  });
  const app = await mount(page);
  const copy = app.getByRole('button', { name: 'Copy', exact: true });
  await copy.dispatchEvent('click');
  expect(await page.evaluate(() => (window as unknown as { copied: string[] }).copied)).toEqual([]);
  await copy.focus();
  await page.keyboard.press('Enter');
  await expect(app.locator('.tmt-ui-command-feedback[role="status"]')).toContainText('Copied');
  expect(await page.evaluate(() => (window as unknown as { copied: string[] }).copied)).toEqual([
    'tmt colab settings',
  ]);
  await page.evaluate(() => {
    navigator.clipboard.writeText = async () => {
      throw new Error('denied');
    };
  });
  await copy.click();
  await expect(app.locator('.tmt-ui-command-feedback[role="status"]')).toContainText(
    'Clipboard unavailable',
  );
});
