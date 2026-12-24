import { expect, test, type Page } from '@playwright/test';
import { join } from 'node:path';
import {
  buildSettingsHost,
  openSettings,
  removeSettingsHost,
  type SettingsHost,
} from './settings-host.js';

const origin = 'http://localhost:4578';
let host: SettingsHost;
test.beforeAll(async () => {
  host = await buildSettingsHost('./settings-general-harness.ts', 'settings-general-');
});
test.afterAll(() => removeSettingsHost(host));
const open = (page: Page, state: string, width = 1440, theme = 'light') =>
  openSettings(page, host, origin, { section: 'general', state, width, theme });
const row = (page: Page, key: string) => page.locator(`[data-key="${key}"]`);
async function capture(page: Page, name: string) {
  const directory = process.env.TMT_SETTINGS_CAPTURE_DIR;
  if (!directory) return;
  await page.evaluate(() => document.fonts.ready);
  await page.screenshot({ path: join(directory, `${name}.png`), fullPage: true });
}

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'])
    test(`Core settings in groups at ${width} ${theme}`, async ({ page }) => {
      await open(page, 'injected', width, theme);
      await expect(page.locator('.tmt-settings-stack .tmt-ui-card-title')).toHaveText([
        'Appearance',
        'Names and colors',
        'Messages',
        'Agents',
        'Workspace and background',
        /^Advanced/,
      ]);
      await capture(page, `list-${width}-${theme}`);
      const replies = row(page, 'notifications.replyBatchWindowMs');
      await expect(replies.locator('summary')).toContainText('Collect replies');
      await expect(replies.locator('summary')).toContainText('5 seconds');
      await expect(replies.locator('code')).toBeHidden();
      await replies.locator('summary').click();
      await expect(replies).toContainText('Default 5 seconds · Takes effect: for the next reply.');
      await expect(replies.locator('code')).toHaveText(
        'tmt config set notifications.replyBatchWindowMs 5000 --global',
      );
      await expect(row(page, 'timeout')).toBeHidden();
      await expect(page.locator('html')).toHaveJSProperty('scrollWidth', width);
      await capture(page, `open-${width}-${theme}`);
    });

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'])
    test(`long, invalid and idle values fit at ${width} ${theme}`, async ({ page }) => {
      await open(page, 'strained', width, theme);
      const service = row(page, 'service.mode');
      await expect(service.locator('summary')).toContainText('Invalid value');
      await service.locator('summary').click();
      await expect(service).toContainText('so the default is used');
      await row(page, 'preambleEvery').locator('summary').click();
      await expect(row(page, 'preambleEvery')).toContainText('Has no effect while');
      await expect(page.locator('html')).toHaveJSProperty('scrollWidth', width);
      await capture(page, `strained-${width}-${theme}`);
    });

test('search looks into the folded group and leaves it as it was', async ({ page }) => {
  await open(page, 'injected');
  const search = page.getByRole('searchbox', { name: 'Find a setting' });
  await search.fill('claude channel');
  await expect(page.locator('.tmt-settings-value:visible')).toHaveCount(1);
  await expect(row(page, 'experimental.channel')).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Messages', exact: true })).toBeHidden();
  await capture(page, 'search-1440-light');
  await search.fill('no such words');
  await expect(page.getByText('No setting matches.')).toBeVisible();
  await search.fill('');
  await expect(row(page, 'experimental.channel')).toBeHidden();
  await expect(row(page, 'user.name')).toBeVisible();
});

test('the keyboard opens a setting and the open rows survive a section change', async ({
  page,
}) => {
  await open(page, 'injected');
  await row(page, 'exchange.retentionDays').locator('summary').focus();
  await page.keyboard.press('Enter');
  await expect(row(page, 'exchange.retentionDays').locator('code')).toBeVisible();
  await page.goto(`${origin}/settings/?state=injected#drivers`);
  await page.goto(`${origin}/settings/?state=injected#general`);
  await expect(row(page, 'exchange.retentionDays').locator('code')).toBeVisible();
});

test('without the catalog the page says what to run', async ({ page }) => {
  await open(page, 'unavailable');
  await expect(page.locator('.tmt-settings-warning')).toContainText(
    'Run tmt upgrade in a terminal.',
  );
  await expect(page.getByRole('button', { name: 'Copy tmt config ls' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Appearance' })).toBeVisible();
  await capture(page, 'unavailable-1440-light');
});
