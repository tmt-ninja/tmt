import { expect, test, type Page } from '@playwright/test';
import { capturePath } from './captures.js';
import { openModuleNavigation } from '../test/home-list.js';

// The capsule menu's Teams rows (#7522): the team pages from the owner list's team tree, sub-teams
// and the pages agents own under their team, needs-you for everyone below, folding remembered in
// this browser, and New team page opening New page on the Team view.
const gui = 'c0000101-1111-4111-8111-000000000001';
const agentPage = 'c0000105-1111-4111-8111-000000000001';

async function mount(page: Page, width: number, theme: 'light' | 'dark') {
  await page.setViewportSize({ width, height: 900 });
  await page.emulateMedia({ colorScheme: theme });
  await page.goto('/');
  await page.evaluate(async (theme) => {
    document.documentElement.dataset.theme = theme;
    const path = '/test/page-list-browser.tsx';
    await (await import(path)).mountPageList('team-agents', '/?view=team');
  }, theme);
  return openModuleNavigation(page, page.locator('#list-fixture'));
}

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`Teams in the capsule menu at ${width} ${theme} (#7522)`, async ({ page }) => {
      const menu = await mount(page, width, theme);
      const link = (id: string) => menu.locator(`a[data-id="${id}"]`);
      const disclosure = (id: string) =>
        menu.locator(`li[data-menu-item="${id}"] > .tmt-ui-rail-disclosure`);
      const teams = link('teams');
      // The Team view is on screen, so Teams is the current row; it starts open in this browser.
      await expect(teams).toHaveAttribute('aria-current', 'page');
      await expect(teams).toHaveAccessibleName(/^Teams · 3 need you/);
      await expect(disclosure('teams')).toHaveAttribute('aria-expanded', 'true');
      const rows = menu.locator(
        'li[data-menu-item="teams"] > .tmt-ui-rail-sub-children a.tmt-ui-rail-sub-item',
      );
      await expect(rows).toHaveText(['tmt-gui', 'tmt-core']);
      // A team row is named by its team; its page title is the tooltip, its count everyone below.
      await expect(link(`team:${gui}`)).toHaveAccessibleName('tmt-gui · 3 need you · GUI squad');
      await expect(link(`team:${gui}`)).toHaveAttribute('href', new RegExp(gui));
      // Team rows carry the team mark, so their labels line up with the agent rows below them.
      await expect(link(`team:${gui}`).locator('svg')).toHaveCount(1);
      // No filter for a short tree.
      await expect(menu.locator('.tmt-ui-rail-filter')).toHaveCount(0);
      await page.screenshot({ path: await capturePath(`7522-teams-${width}-${theme}.png`) });

      // Open tmt-gui: its sub-team, then the page its agent owns, with the agent mark.
      await disclosure(`team:${gui}`).click();
      await expect(rows).toHaveText(['tmt-gui', 'gui-4', 'gui-6', 'tmt-core']);
      await expect(link(`agent:${agentPage}`)).toHaveAccessibleName(
        'gui-6 · 1 needs you · Chat panel follow-ups',
      );
      await expect(link(`agent:${agentPage}`).locator('svg')).toHaveCount(1);
      // Pointing at a row under Teams keeps every needs-you dot and leaves Teams' own action at rest.
      await link(`agent:${agentPage}`).hover();
      await expect(link(`agent:${agentPage}`).locator('.tmt-ui-attention-dot')).toBeVisible();
      await expect(link(`team:${gui}`).locator('.tmt-ui-attention-dot')).toBeVisible();
      await expect(teams.locator('.tmt-ui-attention-dot')).toBeVisible();
      await expect(menu.getByRole('button', { name: 'New team page' })).toBeHidden();
      // The row's tip stays on screen, even beside a full-width phone menu.
      const tip = page.getByRole('tooltip', {
        name: 'gui-6 · 1 needs you · Chat panel follow-ups',
        exact: true,
      });
      await expect(tip).toBeVisible();
      const tipBox = (await tip.boundingBox())!;
      expect(tipBox.x).toBeGreaterThanOrEqual(0);
      expect(tipBox.x + tipBox.width).toBeLessThanOrEqual(width);
      await page.screenshot({ path: await capturePath(`7522-teams-open-${width}-${theme}.png`) });

      // The open rows are this browser's: opening Colab again keeps them.
      const again = await mount(page, width, theme);
      await expect(
        again.locator(
          'li[data-menu-item="teams"] > .tmt-ui-rail-sub-children a.tmt-ui-rail-sub-item',
        ),
      ).toHaveText(['tmt-gui', 'gui-4', 'gui-6', 'tmt-core']);

      // New team page opens New page on the Team view.
      const row = again.locator('li[data-menu-item="teams"]');
      await row.locator(':scope > a').hover();
      await row.getByRole('button', { name: 'New team page' }).click();
      const dialog = page.getByRole('dialog', { name: 'New page' });
      await expect(dialog).toBeVisible();
      await expect(page).toHaveURL(/view=team/);
      await expect(page).not.toHaveURL(/create=/);
    });

test.describe('Teams on touch', () => {
  test.use({ hasTouch: true, isMobile: true });

  test('the New team page action is visible before touching the Teams row', async ({ page }) => {
    const menu = await mount(page, 390, 'light');
    expect(await page.evaluate(() => matchMedia('(pointer: coarse)').matches)).toBe(true);
    const row = menu.locator('li[data-menu-item="teams"]');
    const dot = row.locator(':scope > a .tmt-ui-attention-dot');
    const add = row.getByRole('button', { name: 'New team page', exact: true });
    const disclosure = row.locator(':scope > .tmt-ui-rail-disclosure');
    await expect(add).toBeVisible();
    await expect(dot).toBeVisible();
    const mark = (await dot.boundingBox())!;
    const button = (await add.boundingBox())!;
    expect(mark.x + mark.width).toBeLessThanOrEqual(button.x);
    expect(button.x + button.width).toBeLessThanOrEqual((await disclosure.boundingBox())!.x);
    await add.tap();
    await expect(page.getByRole('dialog', { name: 'New page' })).toBeVisible();
    await expect(page).toHaveURL(/view=team/);
  });
});
