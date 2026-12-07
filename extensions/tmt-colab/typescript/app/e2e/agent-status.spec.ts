import { pageAction } from '../test/page-actions.js';
import { expect, test, type Page, type Locator } from '@playwright/test';
import { mkdirSync } from 'node:fs';
const fixture = '/test/agent-status-browser.html';
async function command(
  page: Page,
  name:
    | 'setMode'
    | 'replaceClient'
    | 'resolvePrevious'
    | 'failPage'
    | 'disableClient'
    | 'mountAdmissionProbe'
    | 'setAdmission'
    | 'resolveOldest'
    | 'refuseNewest'
    | 'mountReaderHeader',
  value?: string | boolean,
) {
  await page.evaluate(
    async ({ name, value }) => {
      const path = '/test/agent-status-browser.tsx';
      const fixture = await import(path);
      fixture[name](value);
    },
    { name, value },
  );
}
async function openStatus(page: Page) {
  await (await pageAction(page, 'Agents')).click();
  return page.locator('.tmt-ui-drawer[data-panel=agents]');
}
async function proof(page: Page) {
  return page.evaluate(async () => {
    const path = '/test/agent-status-browser.tsx';
    return (await import(path)).proof();
  });
}
test('Agent status belongs to More and returns focus there', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(fixture);
  await expect(
    page.frameLocator('iframe').getByRole('heading', { name: 'Storage discussion' }),
  ).toBeVisible();
  await expect(page.getByRole('button', { name: 'Agents', exact: true })).toHaveCount(0);
  const more = page
    .locator('.page-header-actions')
    .getByRole('button', { name: 'More', exact: true });
  await more.click();
  await page.getByRole('menuitem', { name: 'Agent status', exact: true }).click();
  const panel = page.locator('.tmt-ui-drawer[data-panel=agents]');
  await expect(panel.locator('.agent-status-health dd')).toHaveText(['Available', 'Read', 'Read']);
  const recheck = panel.getByRole('button', { name: 'Recheck status' });
  await expect(recheck).toHaveAttribute('data-variant', 'secondary');
  await expect(
    recheck.locator('.tmt-ui-action-mark[data-leading][aria-hidden="true"] svg'),
  ).toHaveCount(1);
  expect(
    await recheck.evaluate((node) => parseFloat(getComputedStyle(node).borderTopWidth)),
  ).toBeGreaterThan(0);
  await expect(panel.locator('.agent-status-list code')).toHaveText([
    '00000000-0000-4000-8000-000000000006',
    '00000000-0000-4000-8000-000000000007',
    '00000000-0000-4000-8000-000000000008',
  ]);

  await expect(panel.getByRole('button', { name: 'Recheck status' })).toHaveText('Recheck');
  await expect(panel.locator('.agent-status-note')).toHaveText(
    'Read-only observations. This panel does not send messages, control an agent, reopen a session or prove delivery.',
  );
  await panel.getByRole('button', { name: 'Close Agent status', exact: true }).click();
  await expect(more).toBeFocused();
});
async function expectObservationRows(panel: Locator) {
  for (const row of await panel.locator('.agent-status-list li').all()) {
    const data = row.locator('.agent-status-observation-data');
    await expect(data.locator('svg')).toHaveCount(0);
    const layout = await row.evaluate((node) => {
      const mark = node.querySelector('.agent-status-observation-mark')!;
      const data = node.querySelector('.agent-status-observation-data')!;
      const name = node.querySelector('.agent-status-name')!;
      const machine = node.querySelector('.agent-status-machine')!;
      const id = data.querySelector('code')!;
      const rect = (el: Element) => el.getBoundingClientRect();
      const caption = getComputedStyle(machine).getPropertyValue('--tmt-ui-caption-size').trim();
      const reference = document.createElement('span');
      reference.style.color = 'var(--tmt-ui-color-secondary)';
      node.append(reference);
      const secondary = getComputedStyle(reference).color;
      reference.remove();
      return {
        markRight: rect(mark).right,
        nameLeft: rect(name).left,
        machineLeft: rect(machine).left,
        idLeft: rect(id).left,
        markCenter: rect(mark).top + rect(mark).height / 2,
        dataCenter: rect(data).top + rect(data).height / 2,
        machineSize: getComputedStyle(machine).fontSize,
        idSize: getComputedStyle(id).fontSize,
        machineColor: getComputedStyle(machine).color,
        caption,
        secondary,
      };
    });
    expect(layout.markRight).toBeLessThan(layout.nameLeft);
    expect(layout.nameLeft).toBe(layout.machineLeft);
    expect(layout.nameLeft).toBe(layout.idLeft);
    expect(Math.abs(layout.markCenter - layout.dataCenter)).toBeLessThanOrEqual(1);
    expect(layout.machineSize).toBe(layout.caption);
    expect(layout.idSize).toBe(layout.caption);
    expect(layout.machineColor).toBe(layout.secondary);
  }
}
for (const width of [1586, 390])
  for (const theme of ['light', 'dark'] as const) {
    test(`actual agent drawer shows admitted presence and read health: ${width}px ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 844 });
      await page.emulateMedia({ colorScheme: theme });
      await page.goto(fixture);
      await page.evaluate((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      await expect(
        page.frameLocator('iframe').getByRole('heading', { name: 'Storage discussion' }),
      ).toBeVisible();
      // The page observes driver metadata once; the closed drawer adds no reads or effects.
      expect(await proof(page)).toEqual({
        checks: 1,
        prepares: 0,
        writes: 0,
        ledgerActions: 0,
        destinationReads: 0,
      });
      const before = await page.locator('iframe').boundingBox();
      const panel = await openStatus(page);
      await expect(panel).toBeVisible();
      await expect(panel.locator('.agent-status-list li')).toHaveCount(3);
      await expectObservationRows(panel);
      for (const presence of ['Active', 'Offline', 'Unknown'])
        await expect(panel.getByText(presence, { exact: true })).toBeVisible();
      await expect(panel.getByText('Read', { exact: true })).toHaveCount(2);
      await expect(panel.getByText('Same name', { exact: true })).toHaveCount(2);
      await expect(panel.getByText('Studio Mac', { exact: true })).toHaveCount(3);
      expect((await page.locator('iframe').boundingBox())?.width).toBe(before?.width);
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(width);
      const captures = process.env.COLAB_STATUS_CAPTURE_DIR;
      if (captures) {
        mkdirSync(captures, { recursive: true });
        await page.screenshot({ path: `${captures}/${width}-${theme}-ready.png` });
      }
      await command(page, 'setMode', 'directory-failed');
      await panel.getByRole('button', { name: 'Recheck status' }).click();
      await expect(
        panel.getByText('Previous snapshot · current presence is unavailable'),
      ).toBeVisible();
      await expect(panel.locator('.agent-status-list li')).toHaveCount(3);
      await expect(panel.getByText('Read', { exact: true })).toHaveCount(1);
      if (captures) await page.screenshot({ path: `${captures}/${width}-${theme}-stale.png` });
      expect(await proof(page)).toEqual({
        checks: 3,
        prepares: 0,
        writes: 0,
        ledgerActions: 0,
        destinationReads: 0,
      });
      await panel.getByRole('button', { name: 'Close Agent status', exact: true }).click();
      await expect(panel).not.toBeVisible();
    });
  }
for (const [mode, session, directory] of [
  ['session-ended', 'Session ended', 'Session ended'],
  ['session-evicted', 'Session limit reached', 'Read unavailable'],
  ['channel-unavailable', 'Session channel unavailable', 'Session channel unavailable'],
  ['scope-refused', 'Read', 'Read refused'],
] as const) {
  test(`${mode} is separate from presence and clears current rows`, async ({ page }) => {
    await page.goto(fixture);
    const panel = await openStatus(page);
    await expect(panel.locator('.agent-status-list li')).toHaveCount(3);
    await command(page, 'setMode', mode);
    await panel.getByRole('button', { name: 'Recheck status' }).click();
    const health = panel.locator('.agent-status-health dd');
    await expect(health.nth(1)).toHaveText(session);
    await expect(health.nth(2)).toHaveText(directory);
    await expect(panel.locator('.agent-status-list li')).toHaveCount(0);
    await expect(panel.getByText('No successful directory read yet.')).toBeVisible();
    const state = await proof(page);
    expect(state.prepares + state.writes + state.ledgerActions + state.destinationReads).toBe(0);
  });
}
test('empty successful directory and unavailable page are distinct', async ({ page }) => {
  await page.goto(fixture);
  await command(page, 'setMode', 'empty');
  const panel = await openStatus(page);
  await expect(panel.getByText('No admitted agents in this directory.')).toBeVisible();
  await command(page, 'failPage');
  await expect(panel.locator('.agent-status-list li')).toHaveCount(0);
  await expect(panel.getByRole('button', { name: 'Recheck status' })).toBeDisabled();
  expect((await proof(page)).checks).toBe(2);
});

for (const kind of ['fast', 'slow'] as const)
  test(`a Recheck that takes ${kind === 'fast' ? 'under' : 'over'} 400 ms ${kind === 'fast' ? 'changes nothing' : 'shows one mark and no new words'}`, async ({
    page,
  }) => {
    const start = new Date('2026-10-20T00:00:00Z');
    await page.clock.install({ time: start });
    await page.goto(fixture);
    await command(page, 'mountAdmissionProbe');
    const panel = page.getByRole('region', { name: 'Agent status', exact: true });
    await expect(panel.locator('.agent-status-list li')).toHaveCount(3);
    await command(page, 'setMode', 'pending');
    await page.clock.pauseAt(new Date(start.getTime() + 60_000));
    const recheck = panel.getByRole('button', { name: 'Recheck status' });
    const marks = panel.locator('.tmt-ui-action-mark[data-busy="true"] .tmt-ui-busy-mark');
    const idle = await recheck.boundingBox();
    await recheck.click();
    // Fenced, not greyed, and the rows keep what they showed.
    await expect(recheck).toHaveAttribute('aria-busy', 'true');
    expect(await recheck.evaluate((node) => (node as HTMLButtonElement).disabled)).toBe(false);
    await expect(recheck).toBeFocused();
    expect(await recheck.boundingBox()).toEqual(idle);
    await page.clock.runFor(399);
    await expect(panel.getByText('Checking…')).toHaveCount(0);
    await expect(panel.getByText('Read', { exact: true })).toHaveCount(2);
    await expect(marks).toHaveCount(0);
    if (kind === 'slow') {
      await page.clock.runFor(1);
      // The mark is the only busy signal: the rows keep their words.
      await expect(panel.getByText('Checking…')).toHaveCount(0);
      await expect(panel.getByText('Read', { exact: true })).toHaveCount(2);
      await expect(marks).toHaveCount(1);
    }
    await command(page, 'resolvePrevious');
    await page.clock.runFor(1000);
    await expect(panel.getByText('Checking…')).toHaveCount(0);
    await expect(recheck).not.toHaveAttribute('aria-busy', 'true');
    await expect(panel.getByText('Read', { exact: true })).toHaveCount(2);
  });
test('same-client admission restoration cannot resurrect cached rows or late results', async ({
  page,
}) => {
  await page.goto(fixture);
  await command(page, 'mountAdmissionProbe');
  const panel = page.getByRole('region', { name: 'Agent status', exact: true });
  await expect(panel.locator('.agent-status-list li')).toHaveCount(3);
  const input = page.getByRole('combobox', { name: 'Message', exact: true });
  await input.fill('Keep the draft through admission loss');
  await command(page, 'setMode', 'pending');
  await panel.getByRole('button', { name: 'Recheck status' }).click();
  await expect(panel.getByRole('button', { name: 'Recheck status' })).toBeDisabled();
  await command(page, 'setAdmission', false);
  await expect(panel.locator('.agent-status-list li')).toHaveCount(0);
  await command(page, 'setAdmission', true);
  await expect(panel.getByRole('button', { name: 'Recheck status' })).toBeDisabled();
  await expect(panel.locator('.agent-status-list li')).toHaveCount(0);
  await expect(panel.getByText('Last successful check:', { exact: false })).toHaveCount(0);
  await command(page, 'resolveOldest');
  await expect(panel.locator('.agent-status-list li')).toHaveCount(0);
  await expect(panel.getByRole('button', { name: 'Recheck status' })).toBeDisabled();
  await command(page, 'refuseNewest');
  await expect(panel.getByText('Read refused', { exact: true })).toBeVisible();
  await expect(panel.locator('.agent-status-list li')).toHaveCount(0);
  await expect(panel.getByText('No successful directory read yet.')).toBeVisible();
  await expect(input).toHaveText('Keep the draft through admission loss', { useInnerText: true });
  const effects = await proof(page);
  // One initial page presentation read, then the probe’s three explicit status reads.
  expect(effects.checks).toBe(4);
  expect(effects.prepares + effects.writes + effects.ledgerActions).toBe(0);
});
test('replaced binding drops the old pending directory and retains a Chat draft', async ({
  page,
}) => {
  await page.goto(fixture);
  await (await pageAction(page, 'Chat')).click();
  const chat = page.locator('.tmt-side-panel .discussion-region[data-panel="chat"]');
  await chat.getByRole('combobox', { name: 'Message', exact: true }).fill('Retain this draft');
  await page
    .locator('.tmt-side-panel[aria-label="Page panel"]')
    .getByRole('button', { name: 'Close (Esc)', exact: true })
    .click();
  const panel = await openStatus(page);
  await expect(panel.locator('.agent-status-list li')).toHaveCount(3);
  await command(page, 'setMode', 'pending');
  await panel.getByRole('button', { name: 'Recheck status' }).click();
  await expect(panel.getByRole('button', { name: 'Recheck status' })).toBeDisabled();
  await command(page, 'replaceClient');
  await expect(panel.getByText('New Unobserved agent', { exact: true })).toBeVisible();
  await command(page, 'resolvePrevious');
  await expect(panel.getByText('Unobserved agent', { exact: true })).toHaveCount(0);
  await panel.getByRole('button', { name: 'Close Agent status', exact: true }).click();
  await (await pageAction(page, 'Chat')).click();
  await expect(chat.getByRole('combobox', { name: 'Message', exact: true })).toHaveText(
    'Retain this draft',
    { useInnerText: true },
  );
  const state = await proof(page);
  expect(state.prepares + state.writes + state.ledgerActions).toBe(0);
});

test('disabling the Ask client leaves the page usable and performs no further status reads', async ({
  page,
}) => {
  await page.goto(fixture);
  await expect(
    page.frameLocator('iframe').getByRole('heading', { name: 'Storage discussion' }),
  ).toBeVisible();
  const before = await proof(page);
  expect(before.checks).toBe(1);
  await command(page, 'disableClient');
  const panel = await openStatus(page);
  await expect(panel.getByRole('button', { name: 'Recheck status' })).toBeDisabled();
  await expect(panel.getByText('No successful directory read yet.')).toBeVisible();
  await expect(
    page.frameLocator('iframe').getByRole('heading', { name: 'Storage discussion' }),
  ).toBeVisible();
  expect(await proof(page)).toEqual({
    checks: before.checks,
    prepares: 0,
    writes: 0,
    ledgerActions: 0,
    destinationReads: 0,
  });
});

test('readers have no Agent status menu item', async ({ page }) => {
  await page.goto(fixture);
  await expect(
    page.frameLocator('iframe').getByRole('heading', { name: 'Storage discussion' }),
  ).toBeVisible();
  await command(page, 'mountReaderHeader');
  await page.getByRole('button', { name: 'More', exact: true }).click();
  await expect(page.getByRole('menu')).toBeVisible();
  await expect(page.getByRole('menuitem', { name: 'Agent status', exact: true })).toHaveCount(0);
  expect((await proof(page)).checks).toBe(1);
});
