import { pendingDot, moreAction, openNeedsYou } from '../test/page-actions.js';
import { mkdirSync } from 'node:fs';
import { expect, test, type Page } from '@playwright/test';
import { rgb, tokens } from './tokens.js';
import { expectAnswered } from './question-line.js';
import { chooseTheme } from '../test/shell-menu.js';
import { slowFrame } from './slow-frame.js';

const fixture = '/test/ask-page-browser.tsx';
async function run(page: Page, method: string, argument?: unknown) {
  return page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
}
async function mount(page: Page, options = {}) {
  await page.goto('/');
  await run(page, 'mount');
  await run(page, 'review', options);
  await expect(page.locator('[data-inline-review]').first()).not.toHaveAttribute('data-detached');
}

test('registered questions count separately and menu navigation only scrolls and focuses', async ({
  page,
}) => {
  await mount(page, { sections: 2, group: true });
  const trigger = pendingDot(page, 4);
  await expect(trigger).toBeVisible();
  const before = await run(page, 'proof');
  const threads = await run(page, 'discussionProof');
  await openNeedsYou(page, trigger);
  const menu = page.getByRole('menu');
  await expect(menu.getByText('Please answer · 2')).toBeVisible();
  await expect(menu.getByText('Please confirm · 2')).toBeVisible();
  await expect(menu.getByText('Please read · 0')).toHaveCount(0);
  await menu.getByRole('menuitem', { name: 'First heading? · Agent 1' }).click();
  await expect(menu).toHaveCount(0);
  await expect(
    page
      .getByRole('region', { name: 'First heading?', exact: true })
      .getByLabel('Your answer', { exact: true }),
  ).toBeFocused();
  await page.getByRole('button', { name: 'Collapse First heading?', exact: true }).click();
  await openNeedsYou(page, trigger);
  await page.getByRole('menuitem', { name: 'First heading? · Agent 1' }).click();
  const expand = page.getByRole('button', { name: 'Expand First heading?', exact: true });
  await expect(expand).toBeFocused();
  await expect(expand).toHaveAttribute('aria-expanded', 'false');
  await expand.press('Enter');
  await expect(page.getByRole('region', { name: 'First heading?', exact: true })).toBeVisible();
  expect(await run(page, 'proof')).toEqual(before);
  expect(await run(page, 'discussionProof')).toEqual(threads);
  await openNeedsYou(page, trigger, 'Enter');
  await page.getByRole('menuitem', { name: 'Section 2 · Agent 1' }).click();
  await expect(
    page
      .locator('.review-card')
      .nth(1)
      .getByRole('button', { name: 'Confirm and close', exact: true }),
  ).toBeFocused();
  expect(await run(page, 'proof')).toEqual(before);
});

test('confirmed and waiting-for-agent sections leave the count; zero is a stable noninteractive state', async ({
  page,
}) => {
  await mount(page, { sections: 2 });
  const trigger = pendingDot(page, 2);
  await expect(trigger).toBeVisible();
  const before = await moreAction(page).boundingBox();
  const first = page.locator('.review-card').first();
  await first.getByRole('button', { name: 'Confirm and close', exact: true }).click();
  await expect(first).toHaveAttribute('data-review-state', 'closed');
  await expect(pendingDot(page, 1)).toBeVisible();
  const second = page.locator('.review-card').nth(1);
  await second.getByRole('button', { name: 'Needs change…', exact: true }).click();
  await second
    .getByLabel('What needs to change', { exact: true })
    .fill('Please explain the trade-off.');
  await second.getByRole('button', { name: 'Send', exact: true }).click();
  await expect(second).toHaveAttribute('data-review-state', 'changes');
  const zero = page.locator('#ask-page-fixture').getByLabel('✓ Nothing waits', { exact: true });
  await expect(zero).toBeVisible();
  await expect(zero.getByRole('button')).toHaveCount(0);
  // Nothing shows at zero (#4116): the element that stays is a one-pixel anchor, not the slot's width.
  expect((await zero.boundingBox())!.width).toBeLessThanOrEqual(1);
  expect(before!.width).toBeGreaterThan(1);
});

for (const via of ['keyboard', 'pointer'] as const)
  test(`the list emptying under a ${via}-opened menu returns focus to More`, async ({ page }) => {
    await page.goto('/');
    await run(page, 'mount');
    await run(page, 'chipPage', { count: 1 });
    const trigger = pendingDot(page, 1);
    if (via === 'keyboard') await openNeedsYou(page, trigger, 'Enter');
    else await openNeedsYou(page, trigger);
    await expect(page.getByRole('menu')).toBeVisible();
    await run(page, 'handleQuestions');
    const zero = page.locator('#ask-page-fixture').getByLabel('✓ Nothing waits', { exact: true });
    await expect(moreAction(page)).toBeFocused();
    await expect(page.getByRole('menu')).toHaveCount(0);
    // Tab never stops on the empty status.
    await expect(zero).not.toHaveAttribute('tabindex', '0');
    await page.keyboard.press('Shift+Tab');
    await expect(zero).not.toBeFocused();
  });

test('the list emptying with the menu closed does not take focus', async ({ page }) => {
  await page.goto('/');
  await run(page, 'mount');
  await run(page, 'chipPage', { count: 1 });
  await expect(pendingDot(page, 1)).toBeVisible();
  await run(page, 'handleQuestions');
  const zero = page.locator('#ask-page-fixture').getByLabel('✓ Nothing waits', { exact: true });
  await expect(zero).toBeVisible();
  await expect(zero).not.toBeFocused();
});

test('More opens the next unanswered question without changing its retained draft', async ({
  page,
}) => {
  await page.goto('/');
  await run(page, 'mount');
  await run(page, 'chipPage');
  const trigger = pendingDot(page);
  await expect(trigger).toHaveAccessibleName('Needs you (2)');
  await expect(trigger).toBeVisible();
  // Synthetic activation cannot open the menu.
  await moreAction(page).evaluate((node) => (node as HTMLButtonElement).click());
  await expect(page.getByRole('menu')).toHaveCount(0);
  await openNeedsYou(page, trigger, 'Enter');
  await page.getByRole('menuitem', { name: 'Which list version? · Agent 1' }).click();
  const panel = page.locator('[data-question-group]');
  await expect(panel.locator('.question-compact-block')).toBeVisible();
  await expect(panel.locator('.question-card:visible').getByRole('radio').first()).toBeFocused();
  await panel.getByLabel('One column', { exact: true }).check();
  await panel.getByRole('button', { name: /^Send/ }).click();
  await expectAnswered(panel.locator('.question-line').first(), 'One column');
  await expect(trigger).toBeVisible();
  // Answer text arrives before the Send footer and disclosure settle; wait for collapse before
  // clicking Q2. Group Send includes every prepared answer, so only now start its retained draft.
  await expect(panel.locator('.question-line').first()).toHaveAttribute('aria-expanded', 'false');
  await panel.locator('.question-line').nth(1).click();
  await panel.getByLabel('Your answer', { exact: true }).fill('Keep this unsent draft.');
  await panel.locator('.question-line').first().click();
  const before = await run(page, 'proof');
  const records = await run(page, 'discussionProof');
  await openNeedsYou(page, trigger);
  await page.getByRole('menuitem', { name: 'Hide read pages? · Agent 1' }).click();
  await expect(panel.locator('.question-line').nth(1)).toBeVisible();
  await expect(panel.getByLabel('Your answer', { exact: true })).toHaveValue(
    'Keep this unsent draft.',
  );
  await expect(
    panel.locator('.question-card:visible').getByLabel('Your answer', { exact: true }),
  ).toBeFocused();
  expect(await run(page, 'proof')).toEqual(before);
  expect(await run(page, 'discussionProof')).toEqual(records);
});

test('archived navigation retains the pending target without exposing a write action', async ({
  page,
}) => {
  await mount(page);
  await run(page, 'archive');
  const trigger = pendingDot(page, 1);
  await expect(trigger).toBeVisible();
  const before = await run(page, 'proof');
  await openNeedsYou(page, trigger);
  await page.getByRole('menuitem', { name: 'Section 1 · Agent 1' }).click();
  const target = page.locator('[data-inline-review]');
  await expect(target).toBeFocused();
  await expect(target.getByRole('button')).toHaveCount(0);
  expect(await run(page, 'proof')).toEqual(before);
});

test('sticky More regains focus after Needs you closes or empties', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 480 });
  await page.goto('/');
  await run(page, 'mount');
  await run(page, 'chipPage', { count: 1 });
  const trigger = pendingDot(page, 1);
  await expect(trigger).toBeVisible();
  await page.evaluate(() => scrollTo(0, document.documentElement.scrollHeight));
  const sticky = page
    .locator('.page-more-sticky')
    .getByRole('button', { name: 'More', exact: true });
  await expect(sticky).toBeVisible();
  await openNeedsYou(page, trigger, 'Enter');
  await page.keyboard.press('Escape');
  await expect(sticky).toBeFocused();
  await openNeedsYou(page, trigger);
  await run(page, 'handleQuestions');
  await expect(page.getByRole('menu')).toHaveCount(0);
  await expect(sticky).toBeFocused();
});

test('replacement markup withdraws vanished targets and Escape returns focus without publication', async ({
  page,
}) => {
  await mount(page);
  const trigger = pendingDot(page, 1);
  await openNeedsYou(page, trigger, 'ArrowDown');
  await expect(page.getByRole('menuitem', { name: 'Section 1 · Agent 1' })).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(moreAction(page)).toBeFocused();
  await run(page, 'change', '<h1>The old section was removed.</h1>');
  await expect(page.locator('[data-inline-review]')).toHaveCount(0);
  await expect(trigger).toHaveCount(0);
  await expect(
    page.locator('#ask-page-fixture').getByLabel('✓ Nothing waits', { exact: true }),
  ).toBeVisible();
  expect((await run(page, 'proof')).actions).toEqual([]);
  expect(await run(page, 'discussionProof')).toHaveLength(0);
});

const mixedSource = `<style>
body { margin:24px; font:16px/1.5 sans-serif; background:#fff; color:#222 }
html[data-theme="dark"] body { background:#181818; color:#eee }
tmt-read,tmt-review { display:block; margin:20px 0 }
</style><h1>Release decisions</h1>
<tmt-read data-id="a0000000-0000-4000-8000-000000500101" data-agent="Agent 1" data-why="Read the summary before choosing the layout."><h2 data-title>Read the summary</h2><p>Keep the page compact and make the next action clear. The new layout keeps the important material together.</p></tmt-read>
<div>The layout has one remaining decision: <tmt-questions data-id="a0000000-0000-4000-8000-000000500102" data-form="chip"><p data-title>Choose the layout</p><tmt-question data-id="a0000000-0000-4000-8000-000000500103" data-kind="short" data-agent="Agent 1"><p data-question>Which layout should ship?</p></tmt-question></tmt-questions> Details stay on the page.</div>
<tmt-review data-id="a0000000-0000-4000-8000-000000500104" data-agent="Agent 1"><h2 data-title>Confirm the scope</h2><p>The release includes these presentation changes. Confirm this scope after reading the summary.</p></tmt-review><p>The rest of the page remains available.</p>`;
async function capture(page: Page, name: string) {
  const directory = process.env.COLAB_NEEDS_YOU_CAPTURES;
  if (!directory) return;
  mkdirSync(directory, { recursive: true });
  await page.screenshot({ path: `${directory}/${name}.png` });
}
for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const) {
    test(`mixed pending actions, grouped menu and settled header ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 1100 });
      await page.emulateMedia({ colorScheme: theme });
      await page.goto('/');
      await run(page, 'mount');
      await run(page, 'change', mixedSource);
      const root = page.locator('#ask-page-fixture');
      await chooseTheme(root, theme === 'dark' ? 'Dark' : 'Light');
      const trigger = pendingDot(page, 3);
      await expect(trigger).toBeVisible();
      await expect(root.locator('[data-inline-reading]')).not.toHaveAttribute('data-detached');
      await expect(root.locator('[data-inline-review]')).not.toHaveAttribute('data-detached');
      await expect(root.locator('.question-line')).toBeVisible();
      const initialWidth = (await moreAction(page).boundingBox())!.width;
      const widths: number[] = [];
      await expect(page.locator('html')).toHaveAttribute('data-theme', theme);
      await expect(trigger).toHaveAccessibleName('Needs you (3)');
      await expect(trigger).toHaveCSS('background-color', rgb(tokens.browser.color.waiting[theme]));
      await expect(root.locator('.tmt-ui-topbar .needs-you-header-trigger')).toHaveCount(0);
      const more = moreAction(page);
      const look = () =>
        more.evaluate((node) => {
          const style = getComputedStyle(node);
          return {
            decoration: style.textDecorationLine,
            background: style.backgroundColor,
            ring: [style.outlineStyle, style.outlineWidth, style.outlineColor],
          };
        });
      await page.mouse.move(0, 0);
      const rest = await look();
      expect(rest.decoration).toBe('none');

      await more.hover();
      await expect.poll(async () => (await look()).background).not.toBe(rest.background);
      expect((await look()).decoration).toBe('none');
      await page.mouse.move(0, 0);
      await more.press('Shift+Tab');
      await page.keyboard.press('Tab');
      await expect(moreAction(page)).toBeFocused();
      expect((await look()).ring).toEqual([
        'solid',
        tokens.browser.metric['focus-width'],
        rgb(tokens.browser.color.focus[theme]),
      ]);
      await more.evaluate((node) => (node as HTMLButtonElement).blur());
      expect((await look()).ring).toEqual(rest.ring);
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(
        true,
      );
      await capture(page, `needs-you-3-${width}-${theme}`);
      const before = await run(page, 'proof');
      await more.click();
      await expect(
        page.getByRole('menuitem', { name: 'Needs you (3)', exact: true }),
      ).toBeVisible();
      await capture(page, `needs-you-more-${width}-${theme}`);
      await page.keyboard.press('Escape');
      await openNeedsYou(page, trigger);
      const menu = page.getByRole('menu');
      await expect(menu.getByRole('group')).toHaveCount(3);
      expect(await menu.locator('.needs-you-header-group').allTextContents()).toEqual([
        'Please read · 1',
        'Please answer · 1',
        'Please confirm · 1',
      ]);
      await expect(menu.locator('[data-needs-you-kind]')).toHaveCount(3);
      await expect(menu.getByRole('menuitem', { name: 'Clear all', exact: true })).toBeVisible();
      // Each row: the agent's round initials mark (decorative, the name is in the row), the title and
      // the agent under it (#4503).
      const avatars = menu.locator('.needs-you-header-row .tmt-ui-avatar');
      await expect(avatars).toHaveCount(3);
      await expect(avatars.first()).toHaveText('A1');
      await expect(avatars.first()).toHaveAttribute('aria-hidden', 'true');
      // A row names an agent, so its mark carries the agent kind (the mint fill).
      await expect(
        menu.locator('.needs-you-header-row .tmt-ui-avatar[data-kind="agent"]'),
      ).toHaveCount(3);
      await expect(avatars.first()).toHaveCSS('width', '24px');
      await expect(menu.locator('.needs-you-header-title')).toHaveText([
        'Read the summary',
        'Which layout should ship?',
        'Confirm the scope',
      ]);
      await expect(menu.locator('.needs-you-header-agent').first()).toContainText('Agent 1');
      // The avatar names the agent once: the second line keeps the name's text without the robot icon.
      await expect(menu.locator('.agent-chip-name')).toHaveText(['Agent 1', 'Agent 1', 'Agent 1']);
      await expect(menu.locator('.agent-chip-mark')).toHaveCount(0);
      // The open menu keeps at least 8px from both edges of the window, also on a phone where the
      // trigger sits on the right.
      const edges = await menu.evaluate((node) => {
        const box = node.getBoundingClientRect();
        return { left: box.left, right: innerWidth - box.right };
      });
      expect(edges.left).toBeGreaterThanOrEqual(8);
      expect(edges.right).toBeGreaterThanOrEqual(8);
      await capture(page, `needs-you-menu-${width}-${theme}`);
      await menu.getByRole('menuitem', { name: 'Read the summary · Agent 1' }).click();
      const markRead = root
        .locator('[data-inline-reading]')
        .getByRole('button', { name: 'Mark read', exact: true });
      await expect(markRead).toBeFocused();
      expect(await run(page, 'proof')).toEqual(before);
      await markRead.press('Enter');
      await expect(pendingDot(page, 2)).toBeVisible();
      widths.push((await moreAction(page).boundingBox())!.width);
      await openNeedsYou(page, pendingDot(page, 2));
      await page.getByRole('menuitem', { name: 'Which layout should ship? · Agent 1' }).click();
      const panel = root.locator('[data-question-group]');
      await expect(
        panel.locator('.question-card:visible').getByLabel('Your answer', { exact: true }),
      ).toBeFocused();
      await panel.getByLabel('Your answer', { exact: true }).fill('Use the compact layout.');
      await panel.getByRole('button', { name: /^Send/ }).click();
      await expect(pendingDot(page, 1)).toBeVisible();
      widths.push((await moreAction(page).boundingBox())!.width);
      await expect(panel.locator('.question-line')).toHaveAttribute('aria-expanded', 'false');
      await openNeedsYou(page, pendingDot(page, 1));
      await page.getByRole('menuitem', { name: 'Confirm the scope · Agent 1' }).click();
      const confirm = root
        .locator('[data-inline-review]')
        .getByRole('button', { name: 'Confirm and close', exact: true });
      await expect(confirm).toBeFocused();
      await confirm.press('Enter');
      const zero = root.getByLabel('✓ Nothing waits', { exact: true });
      await expect(zero).toBeVisible();
      await expect(zero.getByRole('button')).toHaveCount(0);
      await expect(pendingDot(page)).toHaveCount(0);
      await more.click();
      await expect(page.getByRole('menuitem', { name: /^Needs you/ })).toHaveCount(0);
      await page.keyboard.press('Escape');
      expect((await more.boundingBox())!.width).toBe(initialWidth);
      expect(widths).toEqual([initialWidth, initialWidth]);
      expect((await zero.boundingBox())!.width).toBeLessThanOrEqual(1);
      expect((await run(page, 'proof')).actions).toEqual(['status:resolve', 'status:resolve']);
      expect(await run(page, 'discussionProof')).toHaveLength(3);
      await capture(page, `needs-you-0-${width}-${theme}`);
    });
  }

/** A page with `reads` readings, `reviews` reviews and `groups` question groups, each waiting on the reader. */
function waitingPage(reads: number, reviews: number, groups: number) {
  const id = (base: number, index: number) =>
    `a0000000-0000-4000-8000-${String(base + index).padStart(12, '0')}`;
  const blocks = (count: number, render: (index: number) => string) =>
    Array.from({ length: count }, (_, index) => render(index)).join('\n');
  return `<style>
body { margin:24px; font:16px/1.5 sans-serif; background:#fff; color:#222 }
html[data-theme="dark"] body { background:#181818; color:#eee }
tmt-read,tmt-review { display:block; margin:8px 0 }
</style><h1>Everything waits</h1>
${blocks(reads, (index) => `<tmt-read data-id="${id(1000, index)}" data-agent="Agent 1" data-why="Read it."><h2 data-title>Summary ${index + 1}</h2><p>Body ${index + 1}.</p></tmt-read>`)}
${blocks(reviews, (index) => `<tmt-review data-id="${id(2000, index)}" data-agent="Agent 1"><h2 data-title>Scope ${index + 1}</h2><p>Confirm ${index + 1}.</p></tmt-review>`)}
${blocks(groups, (index) => `<div>Decision ${index + 1}: <tmt-questions data-id="${id(3000, index)}" data-form="chip"><p data-title>Choose ${index + 1}</p><tmt-question data-id="${id(4000, index)}" data-kind="short" data-agent="Agent 1"><p data-question>Which?</p></tmt-question></tmt-questions></div>`)}`;
}
for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`a long list keeps the exact count on More and its menu row at ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      // The frame used to discard all three groups when one text walk ran long (#7771).
      if (width === 1440 && theme === 'light') await slowFrame(page, 0.1);
      await page.goto('/');
      await run(page, 'mount');
      await run(page, 'change', waitingPage(50, 50, 20));
      const root = page.locator('#ask-page-fixture');
      await chooseTheme(root, theme === 'dark' ? 'Dark' : 'Light');
      const trigger = pendingDot(page, 120);
      await expect(trigger).toBeVisible();
      await expect(trigger).toHaveAccessibleName('Needs you (120)');
      await moreAction(page).click();
      const row = page.getByRole('menuitem', { name: 'Needs you (120)', exact: true });
      await expect(row).toBeVisible();
      const right = await row.evaluate((node) => node.getBoundingClientRect().right);
      expect(right).toBeLessThanOrEqual(width);
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(
        true,
      );
      await capture(page, `needs-you-120-${width}-${theme}`);
      await row.click();
      await expect(page.getByRole('menu').locator('.needs-you-header-group')).toHaveText([
        'Please read · 50',
        'Please answer · 20',
        'Please confirm · 50',
      ]);
    });

test('a row without an agent keeps its title in line with the rows that have one', async ({
  page,
}) => {
  await page.goto('/');
  await run(page, 'mount');
  await run(
    page,
    'change',
    `<h1>Mixed</h1><tmt-read data-id="a0000000-0000-4000-8000-000000600001" data-agent="Agent 1" data-why="Read it."><h2 data-title>With an agent</h2><p>Body.</p></tmt-read><tmt-review data-id="a0000000-0000-4000-8000-000000600002"><h2 data-title>Without an agent</h2><p>Body.</p></tmt-review>`,
  );
  await openNeedsYou(page, pendingDot(page, 2));
  const rows = page.getByRole('menu').locator('.needs-you-header-row');
  await expect(rows).toHaveCount(2);
  await expect(rows.nth(1).locator('.tmt-ui-avatar')).toHaveCount(0);
  await expect(rows.nth(1).locator('.needs-you-header-avatar-gap')).toHaveCount(1);
  const left = (index: number) =>
    rows
      .nth(index)
      .locator('.needs-you-header-title')
      .evaluate((node) => node.getBoundingClientRect().left);
  expect(await left(1)).toBe(await left(0));
});

test('the menu does not shift the authored page under the fixed header', async ({ page }) => {
  await mount(page);
  const padding = await page.locator('body').evaluate((node) => getComputedStyle(node).paddingTop);
  const top = (await page.locator('#ask-page-fixture iframe').boundingBox())!.y;
  await openNeedsYou(page, pendingDot(page, 1));
  await expect(page.getByRole('menu')).toBeVisible();
  expect(await page.locator('body').evaluate((node) => getComputedStyle(node).paddingTop)).toBe(
    padding,
  );
  expect((await page.locator('#ask-page-fixture iframe').boundingBox())!.y).toBe(top);
});

for (const width of [390, 320])
  test(`long target and agent labels remain accessible in contained one-line title and agent rows ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto('/');
    await run(page, 'mount');
    const title = 'A long section heading that explains the pending decision in detail. '
      .repeat(2)
      .trim();
    const agent = 'Agent with a deliberately long visible name';
    await run(
      page,
      'change',
      `<h1>Long labels</h1><tmt-review data-id="a0000000-0000-4000-8000-000000500105" data-agent="${agent}"><h2 data-title>${title}</h2><p>The section remains on the page.</p></tmt-review>`,
    );
    const trigger = pendingDot(page, 1);
    await openNeedsYou(page, trigger);
    const row = page.getByRole('menuitem', { name: `${title} · ${agent}`, exact: true });
    await expect(row).toBeVisible();
    // Two lines, each contained and ellipsized: the title, then the agent.
    const shape = await row.locator('.needs-you-header-row').evaluate((node) => {
      const rect = node.getBoundingClientRect();
      const line = (selector: string) => {
        const element = node.querySelector<HTMLElement>(selector)!;
        const style = getComputedStyle(element);
        return {
          ellipsis: style.textOverflow,
          lines: style.whiteSpace,
          clipped: element.scrollWidth > element.clientWidth,
        };
      };
      return {
        title: line('.needs-you-header-title'),
        agent: line('.needs-you-header-agent'),
        left: rect.left,
        right: rect.right,
      };
    });
    for (const line of [shape.title, shape.agent]) {
      expect(line.ellipsis).toBe('ellipsis');
      expect(line.lines).toBe('nowrap');
    }
    expect(shape.title.clipped).toBe(true);
    expect(shape.left).toBeGreaterThanOrEqual(0);
    expect(shape.right).toBeLessThanOrEqual(width);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(
      true,
    );
    await page.keyboard.press('Escape');
    await expect(moreAction(page)).toBeFocused();
    expect((await run(page, 'proof')).actions).toEqual([]);
  });

test('archived readings keep cosmetic focus without Mark read or a notification', async ({
  page,
}) => {
  await page.goto('/');
  await run(page, 'mount');
  await run(page, 'change', mixedSource);
  const root = page.locator('#ask-page-fixture');
  await expect(pendingDot(page, 3)).toBeVisible();
  await run(page, 'archive');
  const before = await run(page, 'proof');
  await openNeedsYou(page, pendingDot(page, 3));
  await page.getByRole('menuitem', { name: 'Read the summary · Agent 1' }).click();
  const reading = root.locator('[data-inline-reading]');
  await expect(reading).toBeFocused();
  await expect(reading.getByRole('button')).toHaveCount(0);
  expect(await run(page, 'proof')).toEqual(before);
  expect(await run(page, 'discussionProof')).toHaveLength(0);
});

test('Needs-you entries are links and modified activation leaves this page unchanged', async ({
  page,
}) => {
  await mount(page, { sections: 2, group: true });
  const before = await run(page, 'proof');
  const threads = await run(page, 'discussionProof');
  await openNeedsYou(page, pendingDot(page, 4));
  const menu = page.getByRole('menu');
  const link = menu.getByRole('menuitem', { name: 'First heading? · Agent 1' });
  await expect(link).toHaveJSProperty('tagName', 'A');
  const href = await link.getAttribute('href');
  expect(href).toContain('/pages/');
  // Opening a tab is the browser's job, and a headless tab opens, or reports its URL, unreliably.
  // What this page owns is leaving a modified click alone and, for the keyboard, the window.open
  // call, so those are what the test observes.
  await page.evaluate(() => {
    const seen = window as unknown as { clicks: MouseEvent[]; opened: unknown[][] };
    seen.clicks = [];
    seen.opened = [];
    // The events are kept and read after the click, so `defaultPrevented` is the final answer of
    // every handler, not what a capture-phase listener sees before the app's.
    for (const type of ['click', 'auxclick'])
      window.addEventListener(type, (event) => seen.clicks.push(event as MouseEvent), true);
    window.open = (...args: unknown[]) => {
      seen.opened.push(args);
      return null;
    };
  });
  for (const options of [
    { modifiers: ['ControlOrMeta'] },
    { modifiers: ['Shift'] },
    { button: 'middle' as const },
  ] satisfies NonNullable<Parameters<typeof link.click>[0]>[]) {
    await link.click(options);
    await expect(menu).toBeVisible();
    await page.bringToFront();
  }
  expect(
    await page.evaluate(() =>
      (window as unknown as { clicks: MouseEvent[] }).clicks.map((event) => ({
        type: event.type,
        button: event.button,
        modified: event.ctrlKey || event.metaKey || event.shiftKey,
        defaultPrevented: event.defaultPrevented,
      })),
    ),
  ).toEqual([
    { type: 'click', button: 0, modified: true, defaultPrevented: false },
    { type: 'click', button: 0, modified: true, defaultPrevented: false },
    { type: 'auxclick', button: 1, modified: false, defaultPrevented: false },
  ]);
  for (const key of ['Control+Enter', 'Meta+Enter', 'Shift+Enter']) {
    await link.press(key);
    await expect(menu).toBeVisible();
  }
  expect(await page.evaluate(() => (window as unknown as { opened: unknown[][] }).opened)).toEqual(
    [href, href, href].map((url, index) => [
      url,
      '_blank',
      index === 2 ? 'noopener,popup' : 'noopener',
    ]),
  );
  expect(await run(page, 'proof')).toEqual(before);
  expect(await run(page, 'discussionProof')).toEqual(threads);
  await link.press('Enter');
  await expect(menu).toHaveCount(0);
  await expect(
    page
      .getByRole('region', { name: 'First heading?', exact: true })
      .getByLabel('Your answer', { exact: true }),
  ).toBeFocused();
  expect(await run(page, 'proof')).toEqual(before);
});

test('separate placements count each registered question and name the remaining target', async ({
  page,
}) => {
  await page.goto('/');
  await run(page, 'mount');
  await run(page, 'questionGroup', { split: true });
  const trigger = pendingDot(page);
  await expect(trigger).toHaveAccessibleName('Needs you (2)');
  await expect(trigger).toBeVisible();
  await openNeedsYou(page, trigger);
  const item = page.getByRole('menuitem', { name: 'Which heading should we use? · Agent 1' });
  await expect(item).toHaveCount(1);
  await item.click();
  const rows = page.locator('.question-line');
  await expect(rows.first()).toBeVisible();
  await page.getByLabel('Keep it', { exact: true }).check();
  await page.getByRole('button', { name: 'Send answer · to @Agent 1', exact: true }).click();
  await expectAnswered(rows.first(), 'Keep it');
  await expect(trigger).toHaveAccessibleName('Needs you (1)');
  const records = await run(page, 'discussionProof');
  await openNeedsYou(page, trigger);
  await expect(
    page.getByRole('menuitem', { name: 'What should the introduction say? · Agent 1' }),
  ).toHaveCount(1);
  await page.getByRole('menuitem', { name: 'What should the introduction say? · Agent 1' }).click();
  await expect(rows.nth(1)).toBeVisible();
  await expect(
    page
      .getByRole('region', { name: 'What should the introduction say?', exact: true })
      .getByLabel('Your answer', { exact: true }),
  ).toBeFocused();
  expect(await run(page, 'discussionProof')).toEqual(records);
});

test('removed question targets leave Needs you while their registered records remain', async ({
  page,
}) => {
  await page.goto('/');
  await run(page, 'mount');
  await run(page, 'chipPage', { count: 1 });
  await expect(pendingDot(page, 1)).toBeVisible();
  await run(page, 'change', '<p>The question passage was removed.</p>');
  await expect(pendingDot(page)).toHaveCount(0);
  await expect(
    page.locator('#ask-page-fixture').getByLabel('✓ Nothing waits', { exact: true }),
  ).toHaveCount(1);
});

test('confirmed Clear all survives reload for this viewer and a changed question returns', async ({
  page,
}) => {
  const mountAttention = async () => {
    await run(page, 'mount', { persistAttention: true });
    await run(page, 'chipPage', { count: 1 });
  };
  await page.goto('/');
  await mountAttention();
  const trigger = pendingDot(page, 1);
  await openNeedsYou(page, trigger);
  await page.getByRole('menuitem', { name: 'Clear all', exact: true }).click();
  const confirm = page.getByRole('dialog', { name: 'Clear all waiting items?', exact: true });
  await expect(confirm).toBeVisible();
  await confirm.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(trigger).toBeVisible();
  await openNeedsYou(page, trigger);
  await page.getByRole('menuitem', { name: 'Clear all', exact: true }).click();
  await confirm.getByRole('button', { name: 'Clear all', exact: true }).click();
  await expect(confirm).toBeHidden();
  await expect(trigger).toHaveCount(0);
  expect(await run(page, 'discussionProof')).toEqual([]);
  expect((await run(page, 'proof')).sends).toEqual([]);
  await page.reload();
  await mountAttention();
  await expect(page.locator('[data-inline-chip]')).not.toHaveAttribute('data-detached');
  await expect(trigger).toHaveCount(0);
  const source = await run(page, 'currentSource');
  await run(page, 'change', source.replace('Which list version?', 'A changed question?'));
  await expect(trigger).toBeVisible();
});

test('Clear all versions belong to the authored target, not neighboring anchor context', async ({
  page,
}) => {
  await page.goto('/');
  await run(page, 'mount', { persistAttention: true });
  const source =
    '<p>Neighbor text.</p><tmt-review data-id="10000000-0000-4000-8000-000000000601" data-agent="Agent 1"><h2 data-title>Review section</h2><p>Original section body.</p></tmt-review>';
  await run(page, 'change', source);
  const trigger = pendingDot(page, 1);
  await openNeedsYou(page, trigger);
  await page.getByRole('menuitem', { name: 'Clear all', exact: true }).click();
  await page
    .getByRole('dialog', { name: 'Clear all waiting items?', exact: true })
    .getByRole('button', { name: 'Clear all', exact: true })
    .click();
  await expect(trigger).toHaveCount(0);
  const neighbor = source.replace('Neighbor text.', 'Different neighboring text.');
  await run(page, 'change', neighbor);
  await expect(page.locator('[data-inline-review]')).not.toHaveAttribute('data-detached');
  await expect(trigger).toHaveCount(0);
  await run(page, 'change', neighbor.replace('Original section body.', 'Changed section body.'));
  await expect(trigger).toBeVisible();
});

test('Clear all confirmation keeps its captured list while the page refreshes', async ({
  page,
}) => {
  await page.goto('/');
  await run(page, 'mount', { persistAttention: true });
  await run(page, 'chipPage', { count: 1 });
  const trigger = pendingDot(page, 1);
  await openNeedsYou(page, trigger);
  await page.getByRole('menuitem', { name: 'Clear all', exact: true }).click();
  const confirm = page.getByRole('dialog', { name: 'Clear all waiting items?', exact: true });
  await expect(confirm).toBeVisible();
  const source = await run(page, 'currentSource');
  await run(page, 'change', `<p>An unrelated update.</p>${source}`);
  await expect(confirm).toBeVisible();
  await confirm.getByRole('button', { name: 'Clear all', exact: true }).click();
  await expect(confirm).toBeHidden();
  await expect(trigger).toHaveCount(0);
});

test('Clear all retains partial completion and retries the remaining acknowledgement', async ({
  page,
}) => {
  await page.goto('/');
  await run(page, 'mount');
  await run(page, 'reading', { count: 1 });
  const source = await run(page, 'currentSource');
  await run(
    page,
    'change',
    `${source}<tmt-review data-id="10000000-0000-4000-8000-000000000602" data-agent="Agent 1"><h2 data-title>Separate review</h2><p>Review this content.</p></tmt-review>`,
  );
  await openNeedsYou(page, pendingDot(page, 2));
  await page.getByRole('menuitem', { name: 'Clear all', exact: true }).click();
  const confirm = page.getByRole('dialog', { name: 'Clear all waiting items?', exact: true });
  await run(page, 'failAttentionOnce');
  await confirm.getByRole('button', { name: 'Clear all', exact: true }).click();
  await expect(confirm.getByRole('alert')).toContainText('try again.');
  const completed = await run(page, 'discussionProof');
  expect(completed).toHaveLength(1);
  await confirm.getByRole('button', { name: 'Clear all', exact: true }).click();
  await expect(confirm).toBeHidden();
  await expect(pendingDot(page)).toHaveCount(0);
  expect(await run(page, 'discussionProof')).toEqual(completed);
});

test('Clear all confirmation belongs to its page and closes on navigation', async ({ page }) => {
  await mount(page, { sections: 1 });
  await openNeedsYou(page, pendingDot(page, 1));
  await page.getByRole('menuitem', { name: 'Clear all', exact: true }).click();
  const confirm = page.getByRole('dialog', { name: 'Clear all waiting items?', exact: true });
  await expect(confirm).toBeVisible();
  const records = await run(page, 'discussionProof');
  await page.evaluate(() => (location.hash = '/pages/review-b'));
  await expect(
    page.frameLocator('#ask-page-fixture iframe').locator('#review-b-page'),
  ).toBeVisible();
  await expect(confirm).toBeHidden();
  expect(await run(page, 'discussionProof')).toEqual(records);
});
