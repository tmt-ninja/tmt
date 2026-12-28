import { expect, test, type Locator } from '@playwright/test';
import { reviewScreenshot } from './captures.js';
import { openModuleNavigation, showWorkView } from '../test/home-list.js';

test('Work keeps the pinned tab and replaces only the preview, including a to-do link', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  await page.evaluate(async () => {
    const path = '/test/page-list-browser.tsx';
    await (
      await import(path)
    ).mountPageList('work-home', '/page/c0000001-1111-4111-8111-000000000001');
  });
  const pin = page.getByRole('button', { name: 'Pin tab', exact: true });
  await pin.click();
  const work = async () => {
    await expect(pin).toHaveAttribute('aria-pressed', 'true');
    const menu = await openModuleNavigation(page);
    await menu.locator('a.tmt-ui-rail-item[data-id="colab"]').click();
    await expect(page.locator('#list-fixture .work-landing')).toBeVisible();
  };
  const tabs = page.getByRole('tablist', { name: 'Open pages' }).getByRole('tab');
  await work();
  await expect(tabs).toHaveText([/Batch reads/]);
  await page
    .locator('#list-fixture .work-landing')
    .getByRole('list', { name: 'In progress' })
    .getByRole('link', { name: /Mockup toolbar/ })
    .click();
  await expect(tabs).toHaveText([/Batch reads/, /Mockup toolbar/]);
  await expect(tabs.last()).toHaveAttribute('data-preview', '');
  await tabs.first().click();
  await work();
  await showWorkView(page, 'todos');
  await page.locator('.work-home-todo').filter({ hasText: 'Review the approved mockup' }).click();
  const block = 'c0000702-1111-4111-8111-000000000001';
  await expect(page).toHaveURL(new RegExp('anchor=' + block));
  await expect(page.locator(`[data-block-id="${block}"]`)).toBeInViewport();
  await expect(tabs).toHaveText([/Batch reads/, /A Colab page is the work/]);
  await expect(tabs.first()).toHaveAttribute('aria-description', 'Pinned tab');
  await expect(tabs.last()).toHaveAttribute('data-preview', '');
});

for (const width of [1440, 390]) {
  test(`Work landing shows compact activity at ${width} and ignores the old saved view`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto('/');
    await page.clock.setFixedTime(new Date('2026-10-09T00:00:00Z'));
    await page.evaluate(async () => {
      const path = '/test/page-list-browser.tsx';
      localStorage.setItem('tmt-colab-work-home-view-2', 'team');
      await (await import(path)).mountPageList('work-landing', '/page/');
    });
    await expect(page).toHaveURL(/\/page\/$/);
    const host = page.locator('#list-fixture');
    const landing = host.locator('.work-landing');
    await expect(landing).toBeVisible();
    await expect(host.locator('[data-team-tree]')).toHaveCount(0);
    const pinned = landing.getByRole('list', { name: 'Pinned', exact: true });
    await expect(pinned.getByRole('listitem')).toHaveCount(3);
    await expect(landing.getByRole('region', { name: 'Needs you', exact: true })).toHaveCount(0);
    const progress = landing.getByRole('region', { name: 'In progress', exact: true });
    const rows = progress.getByRole('listitem');
    await expect(rows.first()).toContainText('A Colab page is the work');
    await expect(rows.first()).toContainText('Decisions');
    await expect(rows.first().getByRole('img', { name: '4 of 9 sections done' })).toBeVisible();
    const working = rows.filter({ hasText: 'Restore the compact mockup toolbar spacing' });
    await expect(working).toContainText('In progress');
    await expect(working.getByRole('img')).toHaveCount(0);
    await expect(progress.getByText('Delete the timing-only tests')).toHaveCount(0);
    const recent = landing.getByRole('region', { name: 'Recently updated', exact: true });
    await expect(recent.getByRole('listitem')).toHaveCount(5);
    const tracker = rows.first();
    const title = tracker.getByRole('link');
    const bar = tracker.getByRole('img', { name: '4 of 9 sections done' });
    const section = tracker.getByText('Decisions', { exact: true });
    const badge = tracker.locator('.tmt-ui-chip[data-tone="waiting"]');
    await expect(badge).toHaveText('Needs you');
    await expect(bar).toHaveClass('tmt-ui-progress-bar');
    await expect(bar.locator('span')).toHaveAttribute('style', /width: 44.4%/);
    const [left, right, titleBox, barBox, sectionBox, badgeBox] = await Promise.all(
      [progress, recent, title, bar, section, badge].map(
        async (part) => (await part.boundingBox())!,
      ),
    );
    expect(barBox.width).toBeGreaterThan(0);
    expect(barBox.height).toBeGreaterThan(0);
    const pinnedBox = (await pinned.boundingBox())!;
    expect(left.x).toBe(right.x);
    expect(left.width).toBe(right.width);
    expect(pinnedBox.x).toBe(left.x);
    expect(pinnedBox.y + pinnedBox.height).toBeLessThan(left.y);
    expect(left.y + left.height).toBeLessThan(right.y);
    const pinLine = await pinned
      .getByRole('listitem')
      .evaluateAll((pins) => pins.map((pin) => pin.getBoundingClientRect().top));
    expect(new Set(pinLine).size).toBe(1);
    if (width === 390) {
      const pinScroll = landing.locator('.work-landing-pin-bar [data-slot="tabs-bar-scroller"]');
      expect(await pinScroll.evaluate((node) => node.scrollWidth > node.clientWidth)).toBe(true);
      await expect(pinScroll).toHaveAttribute('data-fade-end', 'true');
      await expect(pinScroll).toHaveCSS('mask-image', /32px/);
      await pinScroll.evaluate((node) => node.scrollTo(node.scrollWidth, 0));
      await expect(pinScroll).not.toHaveAttribute('data-fade-end');
      await expect(pinScroll).toHaveAttribute('data-fade-start', 'true');
      expect(titleBox.y + titleBox.height).toBeLessThan(barBox.y);
      expect(badgeBox.y + badgeBox.height).toBeLessThan(barBox.y);
      expect(barBox.y + barBox.height).toBeLessThan(sectionBox.y);
      expect(barBox.x).toBe(titleBox.x);
      expect(barBox.x + barBox.width).toBe(badgeBox.x + badgeBox.width);
      const workingTitle = (await working.getByRole('link').boundingBox())!;
      const workingBadge = (await working.locator('.work-landing-state').boundingBox())!;
      const workingTime = (await working.locator('.work-landing-time').boundingBox())!;
      expect(workingTitle.y + workingTitle.height / 2).toBeCloseTo(
        workingBadge.y + workingBadge.height / 2,
        1,
      );
      expect(workingTime.x).toBe(workingTitle.x);
      expect(workingTime.y).toBeGreaterThan(workingTitle.y + workingTitle.height);
    } else {
      const count = tracker.getByText('4/9', { exact: true });
      await expect(count).toBeVisible();
      const countBox = (await count.boundingBox())!;
      for (const part of [barBox, countBox, sectionBox, badgeBox])
        expect(part.y + part.height / 2).toBeCloseTo(titleBox.y + titleBox.height / 2, 1);
      expect(titleBox.x + titleBox.width).toBeLessThan(barBox.x);
      expect(barBox.x + barBox.width).toBeLessThan(countBox.x);
      expect(countBox.x + countBox.width).toBeLessThan(sectionBox.x);
      expect(sectionBox.x + sectionBox.width).toBeLessThan(badgeBox.x);
      const blocked = rows.filter({ hasText: 'Batch reads for large design pages' });
      const blockedBar = (await blocked
        .getByRole('img', { name: '1 of 3 sections done' })
        .boundingBox())!;
      const blockedCount = (await blocked.getByText('1/3', { exact: true }).boundingBox())!;
      expect(blockedBar.x).toBe(barBox.x);
      expect(blockedBar.width).toBe(barBox.width);
      expect(blockedCount.x + blockedCount.width).toBe(countBox.x + countBox.width);
      for (const state of await rows.locator('.work-landing-state').all()) {
        const stateBox = (await state.boundingBox())!;
        expect(stateBox.x + stateBox.width).toBe(badgeBox.x + badgeBox.width);
      }
      const workingTitle = (await working.getByRole('link').boundingBox())!;
      const workingTime = (await working.locator('.work-landing-time').boundingBox())!;
      expect(workingTitle.x).toBe(titleBox.x);
      expect(workingTitle.x + workingTitle.width).toBe(countBox.x + countBox.width);
      expect(workingTitle.x + workingTitle.width).toBeLessThan(workingTime.x);
    }
    const header = host.locator('.colab-catalog-head');
    await expect(header.getByRole('button', { name: 'Search pages', exact: true })).toBeVisible();
    await expect(header.getByRole('button', { name: 'New page', exact: true })).toBeVisible();
    await expect(
      host
        .getByRole('navigation', { name: 'Work views' })
        .getByRole('link', { name: /^All pages \d+$/ }),
    ).toHaveAttribute('href', '/page/work/list');
    await expect(landing.getByRole('link', { name: 'All pages', exact: true })).toHaveAttribute(
      'href',
      '/page/work/list',
    );
  });
}

for (const width of [1440, 390]) {
  test(`Work aligns the waiting age and places questions above progress at ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto('/');
    await page.clock.setFixedTime(new Date('2026-10-09T00:00:00Z'));
    await page.evaluate(async () => {
      const path = '/test/page-list-browser.tsx';
      await (await import(path)).mountPageList('work-needs-you', '/page/');
    });
    const host = page.locator('#list-fixture');
    const waiting = host.getByRole('region', { name: 'Needs you', exact: true });
    const rows = waiting.getByRole('listitem');
    const first = rows.nth(0);
    const titleBox = (await first.locator('.tmt-ui-list-label').boundingBox())!;
    const ageBox = (await first.locator('.tmt-ui-list-updated').boundingBox())!;
    const rowBox = (await first.boundingBox())!;
    const ageCenter = ageBox.y + ageBox.height / 2;
    if (width === 390) {
      expect(ageBox.x).toBeGreaterThan(titleBox.x + titleBox.width);
      expect(ageCenter).toBeCloseTo(titleBox.y + titleBox.height / 2, 1);
    } else {
      expect(Math.abs(ageCenter - (rowBox.y + rowBox.height / 2))).toBeLessThanOrEqual(1);
    }
    const progress = host.getByRole('region', { name: 'In progress', exact: true });
    const [waitingBox, progressBox] = await Promise.all([
      waiting.boundingBox(),
      progress.boundingBox(),
    ]);
    expect(waitingBox!.x).toBe(progressBox!.x);
    expect(waitingBox!.y + waitingBox!.height).toBeLessThan(progressBox!.y);
  });
}

test('Work offers New page in a zero-page space and shows recent pages in a quiet space', async ({
  page,
}) => {
  await page.goto('/');
  await page.evaluate(async () => {
    const path = '/test/page-list-browser.tsx';
    await (await import(path)).mountPageList('none', '/page/');
  });
  const host = page.locator('#list-fixture');
  const empty = host.locator('.work-landing-empty');
  await expect(empty.getByText('No pages yet.', { exact: true })).toBeVisible();
  await expect(host.getByRole('button', { name: 'New page', exact: true })).toHaveCount(1);
  await empty.getByRole('button', { name: 'New page', exact: true }).click();
  await expect(page.getByRole('dialog', { name: 'New page', exact: true })).toBeVisible();

  await page.goto('/');
  await page.evaluate(async () => {
    const path = '/test/page-list-browser.tsx';
    await (await import(path)).mountPageList('quiet', '/page/');
  });
  const recent = host.getByRole('region', { name: 'Recently updated', exact: true });
  await expect(recent.getByRole('link', { name: 'Gamma notes', exact: true })).toBeVisible();
});

// Work home (#6474) over the owner list: open work by status, a count that filters the project
// rows, and what got done with its owner and release.
test('Work home opens section details and filters by blocked status', async ({ page }) => {
  await page.goto('/');
  await page.clock.setFixedTime(new Date('2026-10-09T00:00:00Z'));
  await page.evaluate(async () => {
    const path = '/test/page-list-browser.tsx';
    await (await import(path)).mountPageList('work-home', '/?view=pages');
  });
  const home = page.locator('#list-fixture');
  const rows = home.locator('.tmt-ui-work-row');
  await expect(
    rows.filter({ hasText: 'COLAB-119' }).getByRole('img', {
      name: '2 of 5 sub-pages done',
    }),
  ).toBeVisible();
  // Sections are progress (#6619): a page with sections shows one bar and one number, and its
  // details name the stuck section.
  const sectioned = rows.filter({ hasText: 'COLAB-140' });
  await expect(sectioned.getByRole('img', { name: '4 of 9 sections done' })).toBeVisible();
  await sectioned.locator('.work-home-row-status').click();
  const details = page.locator('.work-status-details');
  await expect(details).toContainText('Needs you: stuck at the section “Decisions”.');
  await expect(details.locator('.work-home-section-details li')).toHaveCount(9);
  await page.keyboard.press('Escape');
  await home.getByRole('button', { name: '1 Blocked' }).click();
  await expect(rows).toHaveCount(1);
  await expect(rows.first()).toContainText('COLAB-119');
});

test('the To-dos view survives reload and opens its blocks on the parent page', async ({
  page,
}) => {
  const mount = () =>
    page.evaluate(async () => {
      const path = '/test/page-list-browser.tsx';
      const current = location.pathname.startsWith('/page/')
        ? location.pathname + location.search
        : '/page/';
      await (await import(path)).mountPageList('work-home', current);
    });
  await page.goto('/');
  await mount();
  const home = page.locator('#list-fixture');
  await expect(home.locator('.work-landing')).toBeVisible();
  await expect(home.getByText('Review the approved mockup')).toHaveCount(0);
  await showWorkView(page, 'todos');
  await expect(page).toHaveURL(/[?&]view=todos/);
  await expect(home.getByText('2 open · 1 waiting on you')).toBeVisible();
  const rows = home.locator('.work-home-todo');
  await expect(rows).toHaveCount(2);
  await expect(home.getByText('Shipped inline work')).toHaveCount(0);
  const waiting = rows.first();
  await expect(waiting).toContainText('Review the approved mockup');
  await expect(waiting.locator('small')).toHaveText('A Colab page is the work');
  await expect(home.getByText('Unassigned follow-up')).toHaveCount(0);
  await page.reload();
  await mount();
  await expect(page).toHaveURL(/[?&]view=todos/);
  await waiting.click();
  const blockId = 'c0000702-1111-4111-8111-000000000001';
  await expect(page).toHaveURL(new RegExp(`anchor=${blockId}`));
  await expect(page.locator(`[data-block-id="${blockId}"]`)).toBeInViewport();
  await expect(page.getByText('Document line 1', { exact: true })).not.toBeInViewport();
  await page.goBack();
  await expect(page).toHaveURL(/[?&]view=todos/);
  await expect(waiting).toBeVisible();
});

// A working agent's activity time moves on every read; that alone must not read the list again,
// and the re-read the first answer caused must not ask for activity again (#6578 review).
test('Work home reads owner activity once per event, never in a loop', async ({ page }) => {
  await page.goto('/');
  await page.clock.setFixedTime(new Date('2026-10-09T00:00:00Z'));
  await page.evaluate(async () => {
    const path = '/test/page-list-browser.tsx';
    await (await import(path)).mountPageList('work-home', '/?view=pages');
  });
  const counts = () =>
    page.evaluate(() => ({ activity: window.__activityReads, list: window.__listReads }));
  await expect(page.locator('#list-fixture .tmt-ui-work-row').first()).toBeVisible();
  // Opening: the mount's list read, one activity read, and the list re-read its answer asked for.
  await expect.poll(counts).toEqual({ activity: 1, list: 2 });
  // The tab becoming visible reads activity again; the same states re-read nothing.
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  await expect.poll(counts).toEqual({ activity: 2, list: 2 });
});

// A row's status dot opens its details (spec 工作頁細節 › 操作); the title still opens the page.
test('a Work home row shows status details from its dot and opens its page from its title', async ({
  page,
}) => {
  await page.goto('/');
  await page.clock.setFixedTime(new Date('2026-10-09T00:00:00Z'));
  await page.evaluate(async () => {
    const path = '/test/page-list-browser.tsx';
    await (await import(path)).mountPageList('work-home', '/?view=pages');
  });
  const home = page.locator('#list-fixture');
  await home.getByRole('button', { name: 'COLAB-143, show status details' }).click();
  const details = page.locator('.work-status-details');
  await expect(details).toContainText('In progress');
  await expect(details).toContainText('PR #6470');
  await page.keyboard.press('Escape');
  await expect(details).toHaveCount(0);
  const owner = home.locator('.tmt-ui-work-owner').filter({ hasText: 'gui-3' }).first();
  await expect(owner).toBeVisible();
  await expect(owner).toHaveJSProperty('tagName', 'SPAN');
  // The page's icon (#6997) leads the title; the link keeps the title alone as its name.
  const link = home.getByRole('link', { name: 'Mockup toolbar has no spacing', exact: true });
  await expect(link.locator('.page-list-icon')).toHaveText('🎨');
  await link.click();
  await expect(page).toHaveURL(/#\/pages\/|\/pages\//);
  await expect(
    home.getByRole('heading', { name: 'COLAB-143 Mockup toolbar has no spacing', exact: true }),
  ).toBeVisible();
});

// The view lives in the URL (#6612): a filter, a page opened from it and Back restore the filter.
for (const width of [390, 1440])
  test(`Work home keeps its filters in the URL at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto('/');
    await page.clock.setFixedTime(new Date('2026-10-09T00:00:00Z'));
    await page.evaluate(async () => {
      const path = '/test/page-list-browser.tsx';
      await (await import(path)).mountPageList('work-home', '/page/?view=pages');
    });
    const home = page.locator('#list-fixture');
    const rows = home.locator('.tmt-ui-work-row');
    await expect(rows).toHaveCount(8);
    if (width === 390) {
      await expect
        .poll(() =>
          page.evaluate(() => {
            const { scrollWidth, clientWidth } = document.documentElement;
            return { scrollWidth, clientWidth };
          }),
        )
        .toEqual({ scrollWidth: 390, clientWidth: 390 });
    }
    await home.getByRole('button', { name: '3 In progress' }).click();
    await home.getByRole('button', { name: '30 days' }).click();
    await expect(rows).toHaveCount(3);
    await expect(page).toHaveURL(/status=working/);
    await home.getByRole('link', { name: 'Mockup toolbar has no spacing' }).click();
    await expect(page).toHaveURL(/\/page\/COLAB-143$/);
    await page.goBack();
    await expect(rows).toHaveCount(3);
    await expect(home.getByRole('button', { name: '3 In progress' })).toHaveAttribute(
      'aria-pressed',
      'true',
    );
    await expect(home.getByRole('button', { name: '30 days' })).toHaveAttribute(
      'aria-pressed',
      'true',
    );
    // Back again undoes one choice at a time.
    await page.goBack();
    await expect(home.getByRole('button', { name: '30 days' })).toHaveAttribute(
      'aria-pressed',
      'false',
    );
    await page.goBack();
    await expect(rows).toHaveCount(8);
    await page.goForward();
    await expect(rows).toHaveCount(3);
    await expect(page).toHaveURL(/status=working/);
  });

async function mountOrder(page: import('@playwright/test').Page) {
  await page.evaluate(async () => {
    const path = '/test/page-list-browser.tsx';
    await (await import(path)).mountPageList('work-order', '/page/?view=pages&project=Colab');
  });
  await expect(page).toHaveURL(/[?&]view=pages/);
  const order = page.getByRole('button', { name: 'Project order', exact: true });
  await order.click();
  await expect(page.getByRole('button', { name: 'Back to Work' })).toBeVisible();
}

for (const width of [1440, 390, 320])
  test(`Work says how many pages its numbers leave out, in the line under them, at ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto('/');
    await page.evaluate(async () => {
      const path = '/test/page-list-browser.tsx';
      await (await import(path)).mountPageList('stages', '/page/?view=pages');
    });
    const home = page.locator('#list-fixture');
    const line = home.locator('.work-home-view-bar');
    const note = line.getByText(/^[1-9]\d* pages? not checked yet$/);
    await expect(note).toBeVisible();
    // Nothing moves when the last page is checked, also not with a long number.
    const heights = await note.evaluate((node) => {
      const bar = node.parentElement!;
      node.textContent = '1000 pages not checked yet';
      const shown = bar.getBoundingClientRect().height;
      node.style.display = 'none';
      return { shown, gone: bar.getBoundingClientRect().height };
    });
    expect(heights.shown).toBe(heights.gone);
    // With every page checked the line says nothing about it.
    await page.evaluate(async () => {
      const path = '/test/page-list-browser.tsx';
      await (await import(path)).mountPageList('work-home', '/page/?view=pages');
    });
    await expect(home.locator('.tmt-ui-work-row')).toHaveCount(8);
    await expect(line).toHaveText('Sorted by attention');
  });

for (const width of [1440, 390])
  test(`the page numbers and the last line of a row stand in line at ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto('/');
    await page.evaluate(async () => {
      const path = '/test/page-list-browser.tsx';
      await (await import(path)).mountPageList('work-home', '/page/?view=pages');
    });
    const home = page.locator('#list-fixture');
    await expect(home.locator('.tmt-ui-work-row')).toHaveCount(8);
    // How far each label stands below the top of its card: the same for all four.
    const labels = await home.locator('.work-home-overview > li').evaluateAll((cards) =>
      cards.map((card) => {
        const range = document.createRange();
        range.selectNodeContents(card.querySelector('.tmt-ui-work-count-number')!.nextSibling!);
        return range.getBoundingClientRect().top - card.getBoundingClientRect().top;
      }),
    );
    expect(labels).toHaveLength(4);
    for (const label of labels) expect(Math.abs(label - labels[0]!)).toBeLessThan(0.1);
    if (width > 760) return;
    // On a phone the time follows the owner. A long name gives way, and the time stays whole.
    const row = home
      .locator('.work-home-page-row')
      .filter({ has: page.locator('.tmt-ui-work-owner:not(:empty)') })
      .first();
    const line = () =>
      row.evaluate((node) => {
        const box = (part: string) => node.querySelector(part)!.getBoundingClientRect();
        const time = node.querySelector('.tmt-ui-work-time')!;
        return {
          gap: Math.round(box('.tmt-ui-work-time').left - box('.tmt-ui-work-owner').right),
          whole: time.scrollWidth <= time.clientWidth,
          inside: box('.tmt-ui-work-time').right <= node.getBoundingClientRect().right,
        };
      });
    expect(await line()).toEqual({ gap: 8, whole: true, inside: true });
    await row.locator('.tmt-ui-work-owner > :last-child').evaluate((node) => {
      node.textContent = 'an-agent-with-a-name-that-no-phone-has-room-for-'.repeat(2);
    });
    expect(await line()).toEqual({ gap: 8, whole: true, inside: true });
  });

test('keyboard reorder survives reload when the list omits the project order', async ({ page }) => {
  await page.goto('/');
  await mountOrder(page);
  const next = page.getByRole('region', { name: 'Next', exact: true });
  const rows = next.locator('[data-order-key]');
  await expect(rows).toHaveCount(8);
  await rows.nth(1).getByRole('button', { name: 'Move up' }).press('Enter');
  await expect(rows.first()).toContainText('Queued item 2');
  await expect(rows.first()).toBeFocused();
  await expect(rows.first().locator('.tmt-ui-work-rank')).toHaveText('1');
  await expect(
    page.getByRole('status').filter({ hasText: 'Queued item 2 moved to position 1.' }),
  ).toBeVisible();
  await page.reload();
  await mountOrder(page);
  await expect(rows.first()).toContainText('Queued item 2');
  expect(await page.evaluate(() => sessionStorage.getItem('fixture-notifications'))).toBeNull();
  // At 1440, 1280 and 1024 a hovered row's actions cover its trailing facts whole: no fact shows between or
  // around the buttons (#6688).
  for (const width of [1440, 1280, 1024]) {
    await page.setViewportSize({ width, height: 900 });
    await rows.first().hover();
    const actions = rows.first().locator('.work-order-actions');
    await expect(actions).toHaveCSS('opacity', '1');
    const covered = await actions.evaluate((box) => {
      const row = box.closest('[data-order-key]')!.getBoundingClientRect();
      const own = box.getBoundingClientRect();
      const buttons = [...box.querySelectorAll('button')].map((b) => b.getBoundingClientRect());
      const first = buttons[0]!;
      // Every point across the buttons' band, gaps included, is the actions' own.
      const band: boolean[] = [];
      for (let x = first.left; x < own.right; x += 4)
        for (const y of [row.top + 2, (row.top + row.bottom) / 2, row.bottom - 2])
          band.push(box.contains(document.elementFromPoint(x, y)));
      return {
        fullHeight: Math.abs(own.top - row.top) <= 1.5 && Math.abs(own.bottom - row.bottom) <= 1.5,
        band: band.every(Boolean),
      };
    });
    expect(covered, `${width}`).toEqual({ fullHeight: true, band: true });
    await page.screenshot({ path: test.info().outputPath(`order-hover-${width}.png`) });
  }
  // A Remove that loses to another device's change says so, and the list shows the order as stored.
  await page.evaluate(() => {
    const order = JSON.parse(sessionStorage.getItem('fixture-order')!);
    sessionStorage.setItem(
      'fixture-order',
      JSON.stringify({ revision: order.revision + 1, items: order.items.slice(0, 7) }),
    );
  });
  const first = await rows.first().getAttribute('data-order-key');
  await rows.first().getByRole('button', { name: 'Remove from Next' }).click();
  await expect(
    page
      .getByRole('status')
      .filter({ hasText: 'The order changed on another device. Review it and try again.' }),
  ).toBeVisible();
  await expect(rows).toHaveCount(7);
  await expect(rows.first()).toHaveAttribute('data-order-key', first!);
});

test('Notify sends once to each explicitly chosen recipient', async ({ page }) => {
  await page.goto('/');
  await mountOrder(page);
  const next = page.getByRole('region', { name: 'Next', exact: true });
  await next.locator('[data-order-key]').nth(1).hover();
  await next.locator('[data-order-key]').nth(1).getByRole('button', { name: 'Move up' }).click();
  await expect(next.locator('[data-order-key]').first()).toContainText('Queued item 2');
  await page.getByRole('button', { name: 'Notify' }).click();
  const card = page.getByRole('dialog', { name: 'Recipients' });
  await expect(card.locator('blockquote')).toHaveText(
    'The work order for Colab has changed. Please arrange your work in the current order.',
  );
  await expect(page.getByRole('checkbox', { name: /Ada/ })).toBeChecked();
  const bea = page.getByRole('checkbox', { name: /Bea/ });
  await expect(bea).toBeChecked();
  await bea.uncheck();
  expect(await page.evaluate(() => sessionStorage.getItem('fixture-notifications'))).toBeNull();
  const send = page.getByRole('button', { name: 'Send', exact: true });
  await send.click();
  await expect(send).toBeDisabled();
  await expect(card.getByRole('status')).toHaveText('Sent');
  const messages = await page.evaluate(() =>
    JSON.parse(sessionStorage.getItem('fixture-notifications') ?? '[]'),
  );
  expect(messages).toHaveLength(1);
  expect(messages[0].agentId).toBe('c0000501-1111-4111-8111-000000000001');
  expect(messages[0].message).toBe(
    'The work order for Colab has changed. Please arrange your work in the current order.\n' +
      new URL('/page/?view=pages&project=Colab&order=true', page.url()).href,
  );
});

test('Notify stops after the first verified talk refusal', async ({ page }) => {
  await page.goto('/');
  await page.evaluate(() => sessionStorage.setItem('fixture-talk-denied', 'true'));
  await mountOrder(page);
  await page.getByRole('button', { name: 'Notify' }).click();
  const card = page.getByRole('dialog', { name: 'Recipients' });
  for (const name of ['Ada', 'Bea']) await card.getByRole('checkbox', { name }).check();
  const send = card.getByRole('button', { name: 'Send', exact: true });
  await send.click();
  await expect(card.locator('label').filter({ hasText: 'Ada' })).toContainText('Not allowed');
  await expect(
    card.getByText(
      'This browser is not allowed to send to agents. Turn sending on in Remote settings, or pair with talk.',
    ),
  ).toBeVisible();
  await expect(send).toBeDisabled();
  expect(
    await page.evaluate(() => JSON.parse(sessionStorage.getItem('fixture-notifications')!)),
  ).toHaveLength(1);
});

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`The menu moves between Work and the existing List at ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      // Only the fixture owns browser history while it switches between real path routes.
      await page.route('**/src/main.tsx', (route) =>
        route.fulfill({
          contentType: 'text/javascript',
          body: "document.body.classList.remove('guidance');",
        }),
      );
      await page.goto('/');
      await page.clock.setFixedTime(new Date('2026-10-09T00:00:00Z'));
      const openWork = (url?: string) =>
        page.evaluate(async (url) => {
          const path = '/test/page-list-browser.tsx';
          const fixture = await import(path);
          await fixture.mountPageList(
            'work-home',
            url ?? location.pathname + location.search,
            undefined,
            true,
            undefined,
            true,
          );
        }, url);
      await openWork('/page/all?stage=all&q=Mockup');
      const branch = page.locator('#list-fixture');
      await expect(page).toHaveURL(/\/page\/work\/list\?/);
      await expect(
        branch
          .getByRole('navigation', { name: 'Work views', exact: true })
          .getByRole('link', { name: /^All pages/ }),
      ).toHaveAttribute('aria-current', 'page');
      await expect(branch.locator('[data-page-list]')).toBeVisible();
      const rail = branch.locator('nav.tmt-ui-rail');
      // The drawer, or a wide screen's menu floated from the pill (#6997).
      await openModuleNavigation(page, branch);
      await expect(rail.locator('.tmt-ui-shell-brand-machine')).toBeVisible();
      const modules = rail.locator(':scope > ul a.tmt-ui-rail-item');
      const submenu = rail.locator(':scope > .tmt-ui-rail-current-menu');
      await expect(modules.locator('.tmt-ui-rail-label')).toHaveText([
        'Work',
        'Design',
        'Remote',
        'Digest',
      ]);
      await expect(modules.and(rail.locator('[aria-current="page"]'))).toHaveAttribute(
        'data-id',
        'colab',
      );
      await expect(submenu).toHaveAttribute('aria-label', 'Work');
      await expect(submenu.locator('a[data-id]')).toHaveCount(3);
      await expect(submenu.locator('a[data-id="templates"]')).toBeVisible();
      await expect(submenu.locator('a[data-id="teams"]')).toBeVisible();
      await expect(submenu.locator('a[data-id="colab-settings"]')).toBeVisible();
      expect((await submenu.boundingBox())!.y).toBeGreaterThan(
        (await modules.last().boundingBox())!.y,
      );
      await expect(rail.locator('.tmt-ui-shell-brand-machine')).toHaveText('· studio-mac');
      await expect(
        rail.locator('[data-id="all"], [data-id="home"], [data-id^="work:"]'),
      ).toHaveCount(0);
      await expect(rail.locator('[aria-current="page"]')).toHaveCount(1);
      if (process.env.COLAB_CAPTURE_DIR)
        await reviewScreenshot(page, `work-list-rail-${width}-${theme}.png`);
      await page.keyboard.press('Escape');
      // Escape closes the menu at every width and its pill says so (#7026).
      const opener = branch
        .getByRole('button', { name: /^tmt · / })
        .locator('visible=true')
        .first();
      await expect(opener).toHaveAttribute('aria-expanded', 'false');
      await expect(rail).toBeHidden();
      await opener.evaluate((button) => (button as HTMLElement).blur());
      const bar = branch.locator('.tmt-ui-topbar:visible');
      // Work List is a top view of the Work module and shows no crumb in the bar (#7113).
      await expect(bar.locator('.tmt-ui-topbar-title-current')).toHaveCount(0);
      await expect(bar.locator('.tmt-ui-topbar-title-prefix')).toHaveCount(0);
      for (const box of ['.tmt-ui-shell-open-mark', '.tmt-ui-shell-open-mark > .tmt-brand-mark'])
        await expect(opener.locator(box)).toHaveCSS('border-radius', '0px');
      const search = branch.locator('.page-list-search-box');
      const stageTabs = branch.locator('.page-stage-tabs [role="tablist"]');
      await expect(search).toBeVisible();
      const catalog = branch.locator('.colab-catalog-head');
      expect((await catalog.boundingBox())!.x).toBeCloseTo((await stageTabs.boundingBox())!.x, 0);
      if (width < 761) {
        expect((await catalog.boundingBox())!.x).toBeCloseTo((await search.boundingBox())!.x, 0);
      } else {
        expect(
          Math.abs((await stageTabs.boundingBox())!.y - (await search.boundingBox())!.y),
        ).toBeLessThanOrEqual(12);
      }
      // All pages starts below the pill on desktop and at the bar's bottom on phones.
      const barBox = (await bar.boundingBox())!;
      const pillBox = (await opener.boundingBox())!;
      const head = (await catalog.boundingBox())!;
      if (width < 901) expect(head.y).toBe(barBox.y + barBox.height);
      else {
        expect(head.y - pillBox.y - pillBox.height).toBe(24);
        expect(head.y).toBe(71);
        const heading = (await catalog
          .getByRole('heading', { name: 'Work', exact: true })
          .boundingBox())!;
        expect(heading.x).toBe(head.x);
      }
      const title = branch.getByText('Mockup toolbar has no spacing', { exact: true });
      await expect(title).toBeVisible();
      const bookmark = page.url();
      if (process.env.COLAB_CAPTURE_DIR)
        await reviewScreenshot(page, `work-list-${width}-${theme}.png`);
      // The Work module and its tabs keep the bookmarked trail during keyboard navigation.
      const module = rail.locator('a.tmt-ui-rail-item[data-id="colab"]');
      const tabs = branch.getByRole('navigation', { name: 'Work views', exact: true });
      const overview = tabs.getByRole('link', { name: 'Overview', exact: true });
      const list = tabs.getByRole('link', { name: /^All pages / });
      await opener.focus();
      await opener.press('Enter');
      await expect(module).toBeFocused();
      await module.press('Enter');
      await expect(page).toHaveURL(/\/page\/$/);
      await expect(branch.locator('[data-work-home] .work-home-title')).toBeVisible();
      await expect(overview).toHaveAttribute('aria-current', 'page');
      await expect(list).not.toHaveAttribute('aria-current', 'page');
      await expect(bar.locator('.tmt-ui-topbar-title-current')).toHaveCount(0);
      await expect(bar.locator('.tmt-ui-topbar-title-prefix')).toHaveCount(0);
      await openModuleNavigation(page, branch);
      await expect(module).toHaveAttribute('aria-current', 'page');
      await expect(rail.locator('[aria-current="page"]')).toHaveCount(1);
      await page.keyboard.press('Escape');
      if (process.env.COLAB_CAPTURE_DIR) {
        await reviewScreenshot(page, `work-home-focus-${width}-${theme}.png`);
        await opener.evaluate((button) => button.blur());
        await reviewScreenshot(page, `work-home-${width}-${theme}.png`);
      }
      await page.goBack();
      await expect(page).toHaveURL(bookmark);
      await expect(list).toHaveAttribute('aria-current', 'page');
      await expect(title).toBeVisible();
      await page.goForward();
      await expect(overview).toHaveAttribute('aria-current', 'page');
      await list.press('Enter');
      await expect(list).toHaveAttribute('aria-current', 'page');
      await expect(branch.locator('[data-page-list]')).toBeVisible();
      await page.goto(bookmark);
      await openWork();
      await expect(list).toHaveAttribute('aria-current', 'page');
      await expect(title).toBeVisible();
      await expect(page).toHaveURL(bookmark);
    });

test('the same pinned pages appear in List and Work To-dos even with no open to-dos (#7158)', async ({
  page,
}) => {
  await page.goto('/');
  await page.evaluate(async () => {
    const fixture = '/test/page-list-browser.tsx';
    await (await import(fixture)).mountPageList('work-pinned', '/work/list');
  });
  const fixture = page.locator('#list-fixture');
  const pins = fixture.getByRole('list', { name: 'Pinned pages', exact: true });
  const names = [
    '夜のレビュー：共有ページと進捗',
    'Review 2',
    'A deliberately long page title that must truncate cleanly without pushing other columns outside the list',
  ];
  await expect(pins.getByRole('link')).toHaveText(names);
  await showWorkView(page, 'overview');
  const home = fixture.locator('[data-work-home]');
  await expect(home).toBeVisible();
  await expect(
    home.getByRole('list', { name: 'Pinned', exact: true }).getByRole('link'),
  ).toHaveText(names);
  await showWorkView(page, 'todos');
  await expect(home.getByText('No to-dos to show for this project selection.')).toBeVisible();
  await expect(home.locator('.work-home-todo')).toHaveCount(0);
  await expect(pins.getByRole('link')).toHaveText(names);
});

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`Work Pages-only pins match List cards at ${width} ${theme} (#7223)`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      await page.goto('/');
      await page.evaluate(async () => {
        const fixture = '/test/page-list-browser.tsx';
        await (await import(fixture)).mountPageList('work-pinned', '/work/list');
      });

      const fixture = page.locator('#list-fixture');
      const pins = fixture.getByRole('list', { name: 'Pinned pages', exact: true });
      const card = pins.locator('.tmt-page-list-pin').filter({
        has: page.getByRole('link', { name: 'Review 2', exact: true }),
      });
      const measure = async () => {
        await expect(pins).toBeVisible();
        await expect(card).toBeVisible();
        const style = await card.evaluate((node) => {
          const paint = getComputedStyle(node);
          const project = getComputedStyle(node.querySelector('.tmt-page-list-project')!);
          return {
            border: paint.borderTop,
            borderStyle: paint.borderTopStyle,
            borderWidth: paint.borderTopWidth,
            radius: paint.borderRadius,
            font: paint.fontFamily,
            projectFont: project.fontFamily,
            projectBorder: project.borderTop,
          };
        });
        const header = await fixture
          .getByRole('navigation', { name: 'Work views', exact: true })
          .boundingBox();
        const stack = await pins.boundingBox();
        expect(header).not.toBeNull();
        expect(stack).not.toBeNull();
        return { ...style, headerGap: stack!.y - (header!.y + header!.height) };
      };

      const projectChip = fixture
        .locator('.page-list-table')
        .getByRole('row')
        .filter({ has: page.getByRole('link', { name: 'Review 2', exact: true }) })
        .locator('.tmt-page-list-project');
      await expect(projectChip).toHaveText('blog');
      const projectFont = await projectChip.evaluate((node) => getComputedStyle(node).fontFamily);
      const list = await measure();
      expect(list).toMatchObject({
        borderStyle: 'solid',
        borderWidth: '1px',
        headerGap: 12,
        projectFont,
      });
      expect(list.radius).not.toBe('0px');
      if (process.env.COLAB_CAPTURE_DIR)
        await reviewScreenshot(page, `list-pins-${width}-${theme}.png`);

      // Pages only remains a legacy deep link; the capsule no longer exposes it.
      await page.evaluate(async () => {
        const fixture = '/test/page-list-browser.tsx';
        await (await import(fixture)).mountPageList('work-pinned', '/?view=pages');
      });
      await expect(page).toHaveURL(/view=pages/);
      await expect(fixture.locator('[data-work-home]')).toBeVisible();
      expect(await measure()).toEqual(list);
      const lastPin = await pins.locator('.tmt-page-list-pin').last().boundingBox();
      const projectFilters = await fixture.locator('.work-home-projects').boundingBox();
      expect(lastPin).not.toBeNull();
      expect(projectFilters).not.toBeNull();
      expect(projectFilters!.y - (lastPin!.y + lastPin!.height)).toBe(12);
      if (process.env.COLAB_CAPTURE_DIR)
        await reviewScreenshot(page, `work-pins-${width}-${theme}.png`);
    });

// #7297: a chosen project's label stays readable on its fill, including under the pointer.
for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`the Work project chip keeps a readable label in every state at ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      await page.goto('/');
      await page.clock.setFixedTime(new Date('2026-10-09T00:00:00Z'));
      await page.evaluate(async () => {
        const path = '/test/page-list-browser.tsx';
        await (await import(path)).mountPageList('work-home', '/page/?view=pages');
      });
      const home = page.locator('#list-fixture');
      // The label's colour against the first opaque background behind it, as a WCAG ratio.
      const ratio = (control: Locator) =>
        control.evaluate((node) => {
          const rgba = (value: string) => {
            const parts = value.match(/[\d.]+/g)!.map(Number);
            return [parts[0], parts[1], parts[2], parts[3] ?? 1];
          };
          let backdrop: Element | null = node;
          while (backdrop && rgba(getComputedStyle(backdrop).backgroundColor)[3] === 0)
            backdrop = backdrop.parentElement;
          const luminance = (rgb: number[]) => {
            const [r, g, b] = rgb.slice(0, 3).map((c) => {
              const v = c / 255;
              return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4;
            });
            return 0.2126 * r + 0.7152 * g + 0.0722 * b;
          };
          const a = luminance(rgba(getComputedStyle(node).color));
          const b = luminance(rgba(getComputedStyle(backdrop ?? document.body).backgroundColor));
          return Math.round(((Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05)) * 100) / 100;
        });
      const ratios: Record<string, number> = {};
      const all = home
        .getByRole('group', { name: 'Project', exact: true })
        .getByRole('button', { name: /^All/ });
      await expect(all).toHaveAttribute('aria-pressed', 'true');
      await page.mouse.move(0, 0);
      ratios['All project chosen, rest'] = await ratio(all);
      await all.hover();
      ratios['All project chosen, hover'] = await ratio(all);
      await page.mouse.down();
      ratios['All project chosen, pressed'] = await ratio(all);
      await page.mouse.up();
      await page.mouse.move(0, 0);
      await page.keyboard.press('Shift');
      await all.focus();
      expect(await all.evaluate((node) => node.matches(':focus-visible'))).toBe(true);
      ratios['All project chosen, focus-visible'] = await ratio(all);
      // Body text on its surface: at least 4.5:1 for every control in every state.
      for (const [state, ratio] of Object.entries(ratios))
        expect(ratio, `${state} at ${width} ${theme}`).toBeGreaterThanOrEqual(4.5);
    });

for (const width of [1440, 390]) {
  test(`Work keeps its title row on all four tabs and preserves a saved shortcut at ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto('/');
    await page.evaluate(async () => {
      const fixturePath = '/test/page-list-browser.tsx';
      const storePath = '/src/shortcut-store.ts';
      const { mountPageList, pageListSpace } = await import(fixturePath);
      const { ShortcutStore } = await import(storePath);
      new ShortcutStore(pageListSpace).save({
        name: 'Colab in progress',
        search: { project: ['Colab'], state: ['in-progress'] },
      });
      await mountPageList('work-needs-you', '/page/');
    });
    const host = page.locator('#list-fixture');
    const header = host.locator('.work-frame > header');
    const title = header.getByRole('heading', { name: 'Work', exact: true });
    const tabs = host.getByRole('navigation', { name: 'Work views' });
    await expect(title).toBeVisible();
    await page.evaluate(() => document.fonts.ready);
    const originalTitle = await title.boundingBox();
    const originalHeader = await header.boundingBox();
    const node = await header.elementHandle();
    for (const [name, url] of [
      ['Team', /[?&]view=team/],
      ['To-dos', /[?&]view=todos/],
      [/^All pages/, /\/page\/work\/list/],
      ['Overview', /\/page\/$/],
    ] as const) {
      const tab = tabs.getByRole('link', { name, exact: true });
      await tab.click();
      await expect(page).toHaveURL(url);
      await expect(tab).toHaveAttribute('aria-current', 'page');
      await expect(tabs.locator('[aria-current="page"]')).toHaveCount(1);
      expect(await header.evaluate((current, initial) => current === initial, node)).toBe(true);
      expect(await title.boundingBox()).toEqual(originalTitle);
      expect(await header.boundingBox()).toEqual(originalHeader);
    }
    const menu = await openModuleNavigation(page);
    await menu.getByRole('link', { name: /Colab in progress/ }).click();
    await expect(tabs.getByRole('link', { name: /^All pages/ })).toHaveAttribute(
      'aria-current',
      'page',
    );
    const shortcutRow = host.locator('.page-list-shortcut-chip');
    await expect(
      shortcutRow.getByRole('button', { name: 'Remove shortcut Colab in progress', exact: true }),
    ).toBeVisible();
    const edit = shortcutRow.getByRole('button', { name: 'Edit shortcut', exact: true });
    await expect(edit).toBeVisible();
    await expect(host.locator('.page-list-actions')).toHaveCount(0);
    const [chip, pencil] = await Promise.all([
      shortcutRow.locator('.tmt-ui-chip').boundingBox(),
      edit.boundingBox(),
    ]);
    expect(chip).not.toBeNull();
    expect(pencil).not.toBeNull();
    expect(pencil!.x - (chip!.x + chip!.width)).toBe(8);
    expect(
      Math.abs(pencil!.y + pencil!.height / 2 - (chip!.y + chip!.height / 2)),
    ).toBeLessThanOrEqual(1);
    await expect(host.getByRole('button', { name: 'Remove project filter Colab' })).toBeVisible();
    await expect(host.locator('.page-list-search-box')).toContainText('In progress');
    await page.goBack();
    await expect(tabs.getByRole('link', { name: 'Overview', exact: true })).toHaveAttribute(
      'aria-current',
      'page',
    );
    await page.goForward();
    await expect(host.getByRole('button', { name: 'Remove project filter Colab' })).toBeVisible();
    await host.getByRole('button', { name: 'Remove project filter Colab' }).click();
    await expect(host.getByRole('button', { name: 'Remove project filter Colab' })).toHaveCount(0);
    await expect(host.locator('.page-list-search-box')).toContainText('In progress');
  });
}
