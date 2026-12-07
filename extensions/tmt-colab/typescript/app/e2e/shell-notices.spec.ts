import { expect, test, type Page } from '@playwright/test';

const fixture = '/test/shell-notices-browser.tsx';
const call = (page: Page, name: string, argument?: string) =>
  page.evaluate(async ({ fixture, name, argument }) => (await import(fixture))[name](argument), {
    fixture,
    name,
    argument,
  });

test("Colab's notices row stays under a top bar adopted late and leaves with a suspended Colab", async ({
  page,
}) => {
  await page.goto('/');
  await call(page, 'mount', '/colab/');
  // The fixture's own shell: the boot app's shell stays in the document, hidden, with its own bar
  // and its own (empty) notices row.
  const shell = page.locator('body > .tmt-ui-shell');
  const bar = shell.locator('.tmt-ui-shell-bar');
  const notice = bar.locator('> .colab-shell-notices > .page-pin-notice');
  await expect(notice).toHaveText('Pinning failed');
  const below = async () => {
    const [header, row] = await Promise.all([
      bar.locator('> .tmt-ui-topbar').boundingBox(),
      notice.boundingBox(),
    ]);
    expect(row!.y).toBeGreaterThanOrEqual(header!.y + header!.height - 1);
  };
  // The top bar is adopted in a later commit; adopting replaces the bar's children.
  await page.evaluate(() => window.adoptTopBar());
  await expect(bar.getByRole('heading', { name: 'Notices page' })).toBeAttached();
  await expect(notice).toBeVisible();
  await below();
  // Leaving suspends Colab: its notice leaves with its header, so the next route shows none.
  await call(page, 'navigate', '/digest/');
  await expect(page.getByText('Digest activity')).toBeVisible();
  await expect(shell.locator('.colab-shell-notices')).toHaveCount(0);
  await expect(page.getByText('Pinning failed')).toHaveCount(0);
  // Coming back redraws the bar; the notice is under the header again.
  await call(page, 'navigate', '/colab/');
  await expect(notice).toBeVisible();
  await below();
});
