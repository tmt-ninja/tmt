import { expect, test, type Page } from '@playwright/test';
import { capturePath } from './captures.js';
import { showWorkView } from '../test/home-list.js';

// The multi-level team Work page (#7314): The Team view opens its tree, each row's numbers include
// everyone below, and the open rows are part of the address.
const lead = 'c0000101-1111-4111-8111-000000000001';
const sub = 'c0000102-1111-4111-8111-000000000001';
const longMember = 'accessibility-and-interaction-review-coordinator';

async function mount(page: Page, width: number, theme: 'light' | 'dark', hash = '/?view=team') {
  await page.setViewportSize({ width, height: 900 });
  await page.emulateMedia({ colorScheme: theme });
  await page.goto('/');
  await page.clock.setFixedTime(new Date('2026-10-09T00:00:00Z'));
  await page.evaluate(
    async ({ theme, hash }) => {
      document.documentElement.dataset.theme = theme;
      const path = '/test/page-list-browser.tsx';
      await (await import(path)).mountPageList('team', hash);
    },
    { theme, hash },
  );
}

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`The Team view opens its tree and expands level by level at ${width} ${theme}`, async ({
      page,
    }) => {
      await mount(page, width, theme);
      const tree = page.locator('[data-team-tree]');
      await expect(tree).toBeVisible();
      await expect(page).toHaveURL(/view=team/);
      // The tree spans every project, so the Team view shows no project filter and its counts.
      await expect(page.getByRole('group', { name: 'Project' })).toHaveCount(0);
      // The cards are the whole tree: 2 questions, 9 of 16 to-dos, and the pages updated today.
      const cards = tree.getByRole('list', { name: 'Team' });
      await expect(cards).toContainText('2 questions');
      await expect(cards).toContainText('56%');
      const kpis = cards.getByRole('listitem');
      await expect(kpis).toHaveCount(3);
      if (width === 1440) {
        const row = (await tree.locator('.team-work-tree').boundingBox())!;
        const first = (await kpis.nth(0).boundingBox())!;
        const last = (await kpis.nth(2).boundingBox())!;
        expect(first.x, 'first KPI shares the tree left edge').toBe(row.x);
        expect(last.x + last.width, 'last KPI reaches the tree right edge').toBe(row.x + row.width);
      }
      // The leads who report to you; a page under no team is not a row.
      const rows = tree.locator('.team-work-row');
      await expect(rows.locator('.team-work-name > a')).toHaveText(['tmt-gui', 'tmt-core']);
      const gui = rows.filter({ hasText: 'tmt-gui' });
      // Its numbers include the sub-lead below: 7 of 11 to-dos, 2 waiting.
      await expect(gui.getByRole('img', { name: '7 of 11 done' })).toHaveCount(width > 640 ? 1 : 0);
      await expect(gui.locator('.team-work-needs')).toHaveText('Needs you 2');
      await expect(rows.filter({ hasText: 'tmt-core' }).locator('.team-work-needs')).toHaveText('');
      await page.screenshot({ path: await capturePath(`7314-tree-${width}-${theme}.png`) });
      // Expand: the sub-lead (itself expandable) and the member without a squad.
      await gui.getByRole('button', { name: "Show tmt-gui's team" }).click();
      await expect(page).toHaveURL(new RegExp(`open=.*${lead}`));
      await expect(rows.locator('.team-work-name > a')).toHaveText([
        'tmt-gui',
        'gui-4',
        longMember,
        'tmt-core',
      ]);
      await rows
        .filter({ hasText: 'gui-4' })
        .getByRole('button', { name: "Show gui-4's team" })
        .click();
      await expect(rows.locator('.team-work-name > a')).toHaveText([
        'tmt-gui',
        'gui-4',
        'gui-4a',
        'gui-4b',
        longMember,
        'tmt-core',
      ]);
      // A member's row opens their to-dos on the lead's page.
      const member = rows.getByRole('link', { name: `Open ${longMember}'s to-dos`, exact: true });
      await expect(member).toHaveAttribute('href', /anchor=block-d0000001/);
      await expect(member).toHaveAttribute('title', longMember);
      if (width === 390) {
        await expect(member).toHaveCSS('white-space', 'nowrap');
        await expect(member).toHaveCSS('text-overflow', 'ellipsis');
        await expect(member).toHaveCSS('overflow-x', 'hidden');
        expect(await member.evaluate((link) => link.scrollWidth > link.clientWidth)).toBe(true);
      }
      await expect(rows.filter({ hasText: 'gui-4b' }).locator('.team-work-needs')).toHaveText(
        'Needs you 1',
      );
      await page.screenshot({ path: await capturePath(`7314-tree-open-${width}-${theme}.png`) });
      // Every row's progress starts at the same x, whatever its needs-you count.
      const starts = await rows
        .locator('.team-work-progress')
        .evaluateAll((nodes) => nodes.map((node) => Math.round(node.getBoundingClientRect().x)));
      expect(new Set(starts).size, `${width}px progress column ${starts}`).toBe(1);
      // The caption stands apart from the cards above it.
      const cardsBottom = (await cards.boundingBox())!;
      const caption = (await tree.locator('.team-work-caption').boundingBox())!;
      expect(caption.y - (cardsBottom.y + cardsBottom.height)).toBeGreaterThanOrEqual(4);
      // A phone keeps the name, progress and needs-you (Ⓓ).
      if (width === 390)
        for (const hidden of ['.team-work-age', '.team-work-detail', '.team-work-mark'])
          await expect(rows.first().locator(hidden)).toBeHidden();
      expect(
        await page.evaluate(
          () => document.documentElement.scrollWidth <= document.documentElement.clientWidth,
        ),
      ).toBe(true);
    });

test('Work keeps its existing addresses and opens the rows a link names', async ({ page }) => {
  // The open rows are in the address; an existing key still reads, and an unknown ID is dropped.
  await mount(
    page,
    1440,
    'light',
    `/?view=team&period=month&open=${encodeURIComponent(JSON.stringify([sub, lead, 'not-an-id']))}`,
  );
  const names = page.locator('[data-team-tree] .team-work-name > a');
  await expect(names).toHaveText(['tmt-gui', 'gui-4', 'gui-4a', 'gui-4b', longMember, 'tmt-core']);
  // The Pages-only deep link remains usable after its capsule row is retired.
  await mount(page, 1440, 'light', '/?view=pages');
  await expect(page).toHaveURL(/view=pages/);
  await expect(page.locator('[data-team-tree]')).toHaveCount(0);
  await showWorkView(page, 'team');
  await expect(page.locator('[data-team-tree]')).toBeVisible();
});

test('New page checks live teams and sends the selected layout, parent and owner', async ({
  page,
}) => {
  await mount(page, 390, 'light');
  await page.getByRole('button', { name: 'New page', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'New page', exact: true });
  await dialog.getByRole('textbox', { name: 'Title', exact: true }).fill('New team');
  await expect(dialog.getByRole('radio', { name: 'Blocks' })).toBeChecked();
  const team = dialog.getByRole('textbox', { name: 'Team (optional)', exact: true });
  await team.fill('tmt-gui');
  const submit = dialog.getByRole('button', { name: 'Create page', exact: true });
  await expect(dialog.getByRole('button', { name: 'Open GUI squad' })).toBeVisible();
  await expect(submit).toBeDisabled();
  await team.fill('tmt-go');
  await dialog.getByRole('radio', { name: 'HTML page' }).check();
  await dialog.getByRole('combobox', { name: 'Parent Work page' }).click();
  await page.getByRole('option', { name: 'tmt-gui · GUI squad' }).click();
  await dialog.getByRole('combobox', { name: 'Owner agent' }).click();
  await page.getByRole('option', { name: 'gui-4', exact: true }).click();
  await submit.click();
  await expect(dialog).toBeHidden();
  const sent = await page.evaluate(() => window.__newPages);
  expect(sent).toHaveLength(1);
  expect(sent[0]).toEqual({
    operationId: expect.any(String),
    title: 'New team',
    kind: 'html',
    team: 'tmt-go',
    parentPageId: lead,
    owner: { id: 'agent-gui-4', name: 'gui-4' },
  });
});
