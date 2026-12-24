import { expect, test, type Page } from '@playwright/test';
import {
  buildSettingsHost,
  captureSettings as capture,
  openSettings,
  removeSettingsHost,
  type SettingsHost,
} from './settings-host.js';

const origin = 'http://localhost:4578';
let host: SettingsHost;
test.beforeAll(async () => {
  host = await buildSettingsHost('./settings-general-harness.ts', 'settings-edit-');
});
test.afterAll(() => removeSettingsHost(host));

const row = (page: Page, key: string) => page.locator(`[data-key="${key}"]`);
const status = (page: Page, key: string) => row(page, key).locator('.tmt-settings-value-status');
/** Opens General and waits until Remote has answered what this browser may change. */
async function open(page: Page, state: string, width = 1440, theme = 'light') {
  await openSettings(page, host, origin, { section: 'general', state, width, theme });
  await expect(page.locator('.tmt-settings-access')).not.toBeEmpty();
}
const tops = (page: Page) =>
  page
    .locator('.tmt-settings-value, .tmt-settings-card')
    .evaluateAll((nodes) => nodes.map((node) => node.getBoundingClientRect().top));

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'])
    test(`a value is saved at once and no row moves at ${width} ${theme}`, async ({ page }) => {
      await openSettings(page, host, origin, {
        section: 'general',
        state: 'editable',
        width,
        theme,
      });
      await expect(row(page, 'ui.paneBadge')).toBeVisible();
      const before = await tops(page);
      const badge = page.getByRole('switch', { name: 'Agent names on panes' });
      await expect(badge).toHaveAttribute('aria-checked', 'true');
      expect(await tops(page)).toEqual(before);
      await badge.click();
      await expect(badge).toHaveAttribute('aria-checked', 'false');
      await expect(status(page, 'ui.paneBadge')).toHaveText('Saved');
      const replies = page.getByRole('combobox', { name: 'Collect replies' });
      await replies.selectOption({ label: '30 seconds' });
      await expect(status(page, 'notifications.replyBatchWindowMs')).toHaveText('Saved');
      expect(await tops(page)).toEqual(before);
      await capture(page, `edit-saved-${width}-${theme}`);
      await expect(status(page, 'notifications.replyBatchWindowMs')).toHaveText(
        'Default: 5 seconds',
      );
      expect(await tops(page)).toEqual(before);
      await expect(page.locator('html')).toHaveJSProperty('scrollWidth', width);
    });

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'])
    test(`another number is typed in its own unit at ${width} ${theme}`, async ({ page }) => {
      await open(page, 'editable', width, theme);
      const typing = row(page, 'notifications.typingQuietMs');
      const list = typing.getByRole('combobox');
      await list.selectOption({ label: 'Other…' });
      const field = typing.getByRole('textbox', { name: 'Other value' });
      await expect(field).toBeFocused();
      await expect(field).toHaveValue('2');
      await field.fill('90');
      await field.press('Enter');
      await expect(typing).toContainText('This is outside the limits. From 0 to 30 seconds.');
      await expect(field).toBeFocused();
      // The number, its unit and both buttons keep one line, also on a phone.
      const middles = await typing.locator('.tmt-settings-other-line > *').evaluateAll((nodes) =>
        nodes.map((node) => {
          const { top, height } = node.getBoundingClientRect();
          return Math.round(top + height / 2);
        }),
      );
      expect(Math.max(...middles) - Math.min(...middles)).toBeLessThanOrEqual(2);
      await capture(page, `edit-other-${width}-${theme}`);
      await field.fill('1.5');
      await field.press('Enter');
      await expect(status(page, 'notifications.typingQuietMs')).toHaveText('Saved');
      await expect(field).toBeHidden();
      await expect(list).toBeFocused();
      await expect(list.locator('option:checked')).toHaveText('1.5 seconds');
      await typing.getByRole('button', { name: 'Back to default (2 seconds)' }).click();
      await expect(list.locator('option:checked')).toHaveText('2 seconds');
      await expect(list).toBeFocused();
      await expect(typing.getByRole('button', { name: /^Back to default/ })).toHaveCount(0);
    });

test('a phone gives each sentence the whole row and shows the whole chosen value', async ({
  page,
}) => {
  await open(page, 'editable', 390);
  const every = row(page, 'preambleEvery');
  const wide = await every.evaluate((node) => node.clientWidth);
  const sentence = await every
    .locator('.tmt-settings-value-summary')
    .evaluate((node) => node.clientWidth);
  expect(sentence).toBe(wide);
  const list = every.getByRole('combobox', { name: 'Repeat the instructions' });
  const line = await list.evaluate((node) => {
    const style = getComputedStyle(node);
    const pen = document.createElement('canvas').getContext('2d')!;
    pen.font = style.font;
    const text = (node as HTMLSelectElement).selectedOptions[0]!.text;
    const arrow = 20;
    const room = node.clientWidth - Number.parseFloat(style.paddingInlineStart) - arrow;
    return { text: pen.measureText(text).width, room };
  });
  expect(line.text).toBeLessThanOrEqual(line.room);
});

test('Escape leaves the field and keeps the value', async ({ page }) => {
  await open(page, 'editable');
  const typing = row(page, 'notifications.typingQuietMs');
  await typing.getByRole('combobox').selectOption({ label: 'Other…' });
  await typing.getByRole('textbox').fill('9');
  await page.keyboard.press('Escape');
  await expect(typing.getByRole('textbox')).toHaveCount(0);
  await expect(typing.getByRole('combobox')).toBeFocused();
  await expect(typing.locator('option:checked')).toHaveText('2 seconds');
});

test('a setting outside the closed list keeps its value and says where to change it', async ({
  page,
}) => {
  await open(page, 'editable');
  const name = row(page, 'user.name');
  await expect(name.locator('.tmt-settings-value-now')).toHaveText('ann');
  await expect(name.getByRole('textbox')).toHaveCount(0);
  await name.locator('.tmt-settings-value-now').click();
  await expect(name).toContainText('Change it on the Ops board or in a terminal.');
  await expect(name.getByRole('button', { name: /^Copy tmt config set user.name/ })).toBeVisible();
});

test('no row moves on a phone when Remote refuses this browser', async ({ page }) => {
  await openSettings(page, host, origin, {
    section: 'general',
    state: 'injected',
    width: 390,
    theme: 'light',
  });
  await expect(row(page, 'ui.paneBadge')).toBeVisible();
  const before = await tops(page);
  await open(page, 'other-browser', 390);
  expect(await tops(page)).toEqual(before);
  await capture(page, 'edit-other-browser-390-light');
});

test('a browser that was not chosen sees the values and who can change them', async ({ page }) => {
  await open(page, 'other-browser');
  await expect(page.locator('.tmt-settings-access')).toContainText(
    'Only the browser that you chose as owner browser can change these.',
  );
  await expect(page.getByRole('link', { name: 'Choose this browser' })).toHaveAttribute(
    'href',
    '/remote/settings',
  );
  await expect(page.getByRole('switch')).toHaveCount(0);
  await capture(page, 'edit-other-browser-1440-light');
});

test('a refused value goes back and says why', async ({ page }) => {
  await open(page, 'refused');
  const badge = page.getByRole('switch', { name: 'Agent names on panes' });
  await badge.click();
  await expect(row(page, 'ui.paneBadge').getByRole('alert')).toHaveText(
    'TMT does not accept this value.',
  );
  await expect(status(page, 'ui.paneBadge')).toHaveText('Not saved');
  await expect(badge).toHaveAttribute('aria-checked', 'true');
  await capture(page, 'edit-refused-1440-light');
});

test('a value that changed elsewhere is shown, not overwritten', async ({ page }) => {
  await open(page, 'stale');
  const keep = row(page, 'exchange.retentionDays');
  await keep.getByRole('combobox').selectOption({ label: '7 days' });
  await expect(keep.getByRole('alert')).toHaveText(
    'It was changed somewhere else. This is the value now.',
  );
  await expect(keep.locator('option:checked')).toHaveText('1 year');
});

test('a lost answer is read, and the change is not sent again', async ({ page }) => {
  await open(page, 'lost');
  const keep = row(page, 'exchange.retentionDays');
  await keep.getByRole('combobox').selectOption({ label: '7 days' });
  await expect(status(page, 'exchange.retentionDays')).toHaveText('Saved');
  await expect(keep.locator('option:checked')).toHaveText('7 days');
});

for (const width of [1440, 390])
  test(`an invalid value can be replaced at ${width}`, async ({ page }) => {
    await open(page, 'strained-editable', width, 'dark');
    const keep = row(page, 'exchange.retentionDays');
    await expect(keep.locator('option:checked')).toHaveText('Invalid value');
    await expect(page.locator('html')).toHaveJSProperty('scrollWidth', width);
    await capture(page, `edit-strained-${width}-dark`);
    await keep.getByRole('combobox').selectOption({ label: '7 days' });
    await expect(status(page, 'exchange.retentionDays')).toHaveText('Saved');
    await expect(keep).not.toContainText('Invalid value');
  });
