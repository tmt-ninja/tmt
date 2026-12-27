import { readerAction } from '../test/page-actions.js';
import { expect, test, type Page } from '@playwright/test';
import { capturePath, reviewScreenshot } from './captures.js';
const fixture = '/test/reader-metadata-browser.tsx';
async function run(page: Page, method: string, argument?: unknown) {
  return page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
}
async function mount(page: Page, role = 'editor') {
  await page.goto('/');
  await run(page, 'mount', role);
  await expect(page.locator('#reader-metadata-fixture .status')).toContainText('Live');
}
async function info(page: Page) {
  if (!(await page.getByRole('dialog', { name: 'Info', exact: true }).isVisible()))
    await (await readerAction(page, 'Info')).click();
  return page.locator('.reader-information-panel');
}
test.beforeEach(async ({ page }) => {
  await page.route('**/src/main.tsx', (route) =>
    route.fulfill({ contentType: 'text/javascript', body: '' }),
  );
});
test('editor metadata direct actions preserve source, focus, summaries and responsive look', async ({
  page,
}) => {
  test.setTimeout(90_000);
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark']) {
      await page.setViewportSize({ width, height: 900 });
      await mount(page);
      await page.evaluate((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      if (process.env.COLAB_5195_BEFORE_MODULE) {
        await run(page, 'reference');
        await expect(page.getByRole('dialog', { name: 'Questions', exact: true })).toBeVisible();
        await page.screenshot({
          path: capturePath(`5195-${width}-${theme}-reference-questions.png`),
          fullPage: true,
        });
        await run(page, 'before', process.env.COLAB_5195_BEFORE_MODULE);
        await info(page);
        await page.screenshot({
          path: capturePath(`5195-${width}-${theme}-before-info.png`),
          fullPage: true,
        });
        await run(page, 'after');
      }
      const panel = await info(page);
      // Who the page belongs to is read here and changed by the owner alone (#9439).
      await expect(panel.locator('.page-attribution dt').first()).toHaveText('Owner');
      await expect(panel.locator('.page-attribution dd').first()).toHaveText('Current owner');
      await expect(panel.getByRole('button', { name: /creator|owner/i })).toHaveCount(0);
      await expect(panel).toContainText('1 open · 0 answered · 1 handled');
      await reviewScreenshot(page, `5195-${width}-${theme}-after-info.png`, { fullPage: true });
      await panel.getByRole('button', { name: 'Mark handled', exact: true }).click();
      await expect(panel).toContainText('0 open · 0 answered · 2 handled');
      await reviewScreenshot(page, `5195-${width}-${theme}-handled.png`, { fullPage: true });
      await expect(panel).toContainText('Change applied');
      await panel.getByRole('button', { name: 'Reopen', exact: true }).first().click();
      await expect(panel).toContainText('1 open · 0 answered · 1 handled');
      const proof = await run(page, 'proof');
      expect(proof.requests.map((r: { action: string }) => r.action)).toEqual([
        'question.handle',
        'question.reopen',
      ]);
      expect(proof.saves).toEqual([]);
      expect(proof.view.source).toContain('First question');
      const handle = panel.getByRole('button', { name: 'Mark handled', exact: true });
      await run(page, 'script', 'refused');
      await handle.click();
      await expect(panel).toContainText('Not applied');
      await reviewScreenshot(page, `5195-${width}-${theme}-refused.png`, { fullPage: true });
      await run(page, 'script', 'waiting');
      await handle.click();
      await expect(panel).toContainText('Changing…');
      await reviewScreenshot(page, `5195-${width}-${theme}-busy.png`, { fullPage: true });
      await run(page, 'settle');
      await expect(panel).toContainText('0 open · 0 answered · 2 handled');
      await run(page, 'script', 'unconfirmed');
      await panel.getByRole('button', { name: 'Reopen', exact: true }).first().click();
      await expect(panel).toContainText('Unconfirmed');
      await reviewScreenshot(page, `5195-${width}-${theme}-unconfirmed.png`, { fullPage: true });
      await panel.getByRole('button', { name: 'Check result', exact: true }).click();
      await run(page, 'settle');
      await expect(panel).toContainText('Change applied');
      expect((await run(page, 'proof')).requests).toHaveLength(5);
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(
        true,
      );
    }
});
test('refusal, busy close and uncertain check never replay a submitted metadata action', async ({
  page,
}) => {
  await mount(page);
  await (await readerAction(page, 'Source')).click();
  const area = page.locator('#source-edit');
  await area.fill('<h1>Keep this unsaved source draft</h1>');
  await page.getByRole('button', { name: 'Close Source', exact: true }).click();
  await run(page, 'script', 'refused');
  let panel = await info(page);
  await panel.getByRole('button', { name: 'Mark handled', exact: true }).click();
  await expect(panel).toContainText('Not applied');
  await reviewScreenshot(page, '5195-refused.png', { fullPage: true });
  await page.keyboard.press('Escape');
  await (await readerAction(page, 'Source')).click();
  await expect(area).toHaveValue('<h1>Keep this unsaved source draft</h1>');
  await page.getByRole('button', { name: 'Close Source', exact: true }).click();
  await run(page, 'script', 'waiting');
  panel = await info(page);
  await panel.getByRole('button', { name: 'Mark handled', exact: true }).click();
  await expect(panel).toContainText('Changing…');
  await reviewScreenshot(page, '5195-busy.png', { fullPage: true });
  await page.keyboard.press('Escape');
  await run(page, 'settle');
  panel = await info(page);
  await expect(panel).toContainText('0 open · 0 answered · 2 handled');
  expect((await run(page, 'proof')).requests).toHaveLength(2);
  await run(page, 'script', 'unconfirmed');
  const reopen = panel.getByRole('button', { name: 'Reopen', exact: true }).first();
  await reopen.click();
  await expect(panel).toContainText('Unconfirmed');
  await expect(reopen).toBeDisabled();
  await reviewScreenshot(page, '5195-unconfirmed.png', { fullPage: true });
  await panel.getByRole('button', { name: 'Check result', exact: true }).click();
  await run(page, 'settle');
  await expect(panel).toContainText('Change applied');
  expect((await run(page, 'proof')).requests).toHaveLength(3);
  await run(page, 'script', 'waiting');
  await panel.getByRole('button', { name: 'Mark handled', exact: true }).first().click();
  await expect(panel).toContainText('Changing…');
  await run(page, 'mount', 'viewer');
  await run(page, 'settle');
  panel = await info(page);
  await expect(panel.getByRole('button')).toHaveCount(0);
  await expect(panel).toContainText('1 open · 0 answered · 1 handled');
});
test('non-editors, archived and legacy readers keep their read-only boundary', async ({ page }) => {
  for (const role of ['viewer', 'commenter']) {
    await mount(page, role);
    const panel = await info(page);
    await expect(panel.getByRole('button')).toHaveCount(0);
    await expect(panel).toContainText('Only the page owner can change this here');
    expect((await run(page, 'proof')).requests).toEqual([]);
  }
  await mount(page);
  await run(page, 'archived');
  await expect((await info(page)).getByRole('button')).toHaveCount(0);
  await expect(await info(page)).toContainText('Archived pages cannot be changed');
  await mount(page);
  await run(page, 'legacy');
  await expect((await info(page)).getByRole('button', { name: 'Mark handled' })).toHaveCount(0);
  expect((await run(page, 'proof')).requests).toEqual([]);
});
