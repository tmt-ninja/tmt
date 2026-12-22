import { expect, test, type Locator, type Page } from '@playwright/test';
import { reviewScreenshot } from './captures.js';

/** Pages of tests whose cases run as steps, each case with one mount. */
const stepped = new WeakSet<Page>();
/** Home is the one vertical viewport for the website hero, controls and windowed rows. */
async function mount(
  page: Page,
  width: number,
  theme: 'light' | 'dark',
  holdSearchNavigation = false,
) {
  await page.setViewportSize({ width, height: width < 480 ? 844 : 900 });
  await page.emulateMedia({ colorScheme: theme });
  // A test that runs its cases as steps loads the page once; each case's mount then replaces the
  // fixture's root, router and Remote double in place, with what a new tab would have: no stored
  // records (local, session or device storage), no selection or hover, no explicit theme, at the
  // top. Fixture module state the remount does not replace is listed in the PR (#7705).
  if (stepped.has(page) && page.url() !== 'about:blank') {
    await page.mouse.move(0, 0);
    await page.evaluate(async () => {
      localStorage.clear();
      sessionStorage.clear();
      await new Promise<void>((resolve, reject) => {
        const request = indexedDB.deleteDatabase('tmt-colab');
        request.onsuccess = () => resolve();
        request.onerror = () => reject(request.error);
      });
      getSelection()?.removeAllRanges();
      window.scrollTo(0, 0);
      delete document.documentElement.dataset.theme;
    });
  } else await page.goto('/');
  await page.clock.setFixedTime(new Date('2026-10-09T00:00:00Z'));
  await page.evaluate(
    async ({ theme, holdSearchNavigation }) => {
      document.documentElement.dataset.theme = theme;
      const path = '/test/page-list-browser.tsx';
      const router = (await (await import(path)).mountPageList('work')) as Awaited<
        ReturnType<typeof import('../test/page-list-browser.js').mountPageList>
      >;
      if (!holdSearchNavigation) return;
      const fixture = document.querySelector('#list-fixture')!;
      fixture.addEventListener(
        'pointerdown',
        (event) => {
          if (
            event.target instanceof Element &&
            event.target.closest('button[aria-label="Filter"]')
          ) {
            fixture.setAttribute('data-filter-press', 'down');
          }
        },
        true,
      );
      fixture.addEventListener(
        'pointerup',
        () => {
          if (fixture.getAttribute('data-filter-press') === 'down') {
            fixture.setAttribute('data-filter-press', 'up');
          }
        },
        true,
      );
      const release = new Promise<void>((resolve) =>
        fixture.addEventListener('release-search', () => resolve(), { once: true }),
      );
      let heldSearchCommits = 0;
      const unblock = router.history.block({
        enableBeforeUnload: false,
        blockerFn: async ({ nextLocation }) => {
          if (new URLSearchParams(nextLocation.search).get('q') !== 'e') return false;
          fixture.setAttribute('data-search-commit-count', String(++heldSearchCommits));
          fixture.setAttribute(
            'data-search-navigation-held',
            fixture.getAttribute('data-filter-press') ?? 'before-press',
          );
          await release;
          unblock();
          return false;
        },
      });
    },
    { theme, holdSearchNavigation },
  );
}
const app = (page: Page) => page.locator('#list-fixture');
const rows = (page: Page) => app(page).locator('.page-list-table [data-page-id]');
/** The list's grid counts every page and its header row, drawn or not (gui-smooth). */
const grid = (page: Page) => app(page).locator('.page-list-table [role="grid"]');
/** The row at `rowIndex` in the grid (the header is 1), once it is drawn. */
const rowAt = (page: Page, rowIndex: number) =>
  app(page).locator(`.page-list-table [role="row"][aria-rowindex="${rowIndex}"]`);

// The timing samples live in perf-baseline. Check the amount of work at the
// same fixed distance here, independently of the speed of the machine.
for (const width of [1440, 390])
  test(`All pages keeps a small window during a 2,000-page scroll at ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await page.goto('/');
    await page.evaluate(async () => {
      const path = '/test/page-list-browser.tsx';
      await (await import(path)).mountPageList('scale', '/work/list?stage=all');
    });
    await expect(grid(page)).toHaveAttribute('aria-rowcount', '2001');
    await expect(rowAt(page, 2)).toBeVisible();
    await reviewScreenshot(page, `scale-open-${width}.png`);
    const list = app(page).locator('[data-page-list]');
    await list.evaluate(async (node) => {
      for (let step = 1; step <= 120; step++) {
        node.scrollTop = step * 20;
        await new Promise(requestAnimationFrame);
      }
    });
    // Keep the viewport filled, with room for overscan and the kept focus row.
    await reviewScreenshot(page, `scale-scrolled-${width}.png`);
    await expect
      .poll(() =>
        list.evaluate((node) => {
          const { top, bottom } = node.getBoundingClientRect();
          const boxes = [...node.querySelectorAll('[data-page-id][data-table-row]')].map((row) =>
            row.getBoundingClientRect(),
          );
          const visible = boxes.filter((box) => box.bottom > top && box.top < bottom);
          return (
            visible.length > 0 &&
            visible[0]!.top <= top + 1 &&
            visible.at(-1)!.bottom >= bottom - 1 &&
            boxes.length - visible.length <= 9
          );
        }),
      )
      .toBe(true);
    await list.evaluate((node) => (node.scrollTop = node.scrollHeight));
    await expect(rowAt(page, 2001)).toBeInViewport();
    await rowAt(page, 2001).focus();
    await page.keyboard.press('Home');
    await expect(rowAt(page, 2)).toBeFocused();
    await expect(rowAt(page, 2)).toBeInViewport();
  });

test('one page viewport with a scrolling hero and lazy rows at each width and theme', async ({
  page,
}) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark'] as const)
      await test.step(`${width} ${theme}`, async () => {
        await mount(page, width, theme);
        // Work List is a top view of the Work module and shows no crumb in the bar (#7113).
        await expect(app(page).locator('.tmt-ui-topbar-title-current')).toHaveCount(0);
        const stages = app(page).getByRole('tablist', { name: 'Page views' });
        await expect(stages.getByRole('tab')).toHaveCount(6);
        for (const name of [
          'All, 75',
          '◆ Needs you, 1 · waiting',
          'Discussion, 25',
          'In progress, 25',
          'Done, 25',
          'Archived, 1',
        ])
          await expect(app(page).getByRole('tab', { name, exact: true })).toBeVisible();
        await expect(app(page).getByRole('tab', { name: 'All, 75' })).toHaveAttribute(
          'aria-selected',
          'true',
        );
        await expect(app(page).getByRole('tablist', { name: 'Page views' })).toBeVisible();
        await expect(app(page).getByRole('button', { name: 'New page' })).toBeVisible();
        // All 75 pages count; only the rows near the viewport are drawn.
        await expect(grid(page)).toHaveAttribute('aria-rowcount', '76');
        const drawn = await rows(page).count();
        expect(drawn).toBeGreaterThan(width === 390 ? 5 : 10);
        expect(drawn).toBeLessThan(40);
        await expect(app(page).locator('[data-page-list-count]')).toHaveCount(0);

        const top = async () => {
          const box = (selector: string) =>
            app(page)
              .locator(selector)
              .first()
              .boundingBox()
              .then((value) => value!);
          const [search, tabs, list] = await Promise.all([
            box('.page-list-search'),
            box('.page-stage-tabs [role="tablist"]'),
            box('.page-list-scroll'),
          ]);
          return { search, tabs, list };
        };
        const before = await top();
        // Stage tabs and Filter share one row on wide viewports; Filter wraps below on narrow ones (#7113).
        const tabsRow = (await app(page).locator('.tmt-page-list-tabs-row').first().boundingBox())!;
        if (width >= 900) {
          expect(Math.abs(before.search.y - before.tabs.y)).toBeLessThanOrEqual(12);
          expect(before.search.x).toBeGreaterThanOrEqual(tabsRow.x + tabsRow.width - 1);
          // Empty search placeholder stays on one line with ellipsis at 1440 and 1024 (#7113).
          for (const checkWidth of [width, 1024]) {
            if (checkWidth !== width)
              await page.setViewportSize({ width: checkWidth, height: 900 });
            const placeholder = await app(page)
              .locator('.page-list-search .tmt-rich-input[data-empty] .tmt-rich-input-text')
              .evaluate((node) => {
                const style = getComputedStyle(node, '::before');
                return {
                  whiteSpace: style.whiteSpace,
                  overflow: style.overflow,
                  textOverflow: style.textOverflow,
                  height: parseFloat(style.height),
                  lineHeight: parseFloat(style.lineHeight),
                };
              });
            expect(placeholder.whiteSpace, `width ${checkWidth}`).toBe('nowrap');
            expect(placeholder.overflow, `width ${checkWidth}`).toBe('hidden');
            expect(placeholder.textOverflow, `width ${checkWidth}`).toBe('ellipsis');
            expect(placeholder.height, `width ${checkWidth}`).toBeLessThanOrEqual(
              placeholder.lineHeight * 1.25,
            );
            // At both 1440 and 1024, stage tabs + search + Filter + Sort stay on one non-overlapping
            // row with no horizontal page overflow (tabs scroll inside their scroller if needed).
            const row = await app(page)
              .locator('.page-stage-tabs')
              .evaluate((node) => {
                const tabsBox = node
                  .querySelector('.tmt-page-list-tabs-row')!
                  .getBoundingClientRect();
                const controlsBox = node
                  .querySelector('.page-list-controls')!
                  .getBoundingClientRect();
                return {
                  sameRow: Math.abs(tabsBox.y - controlsBox.y) <= 12,
                  clear: controlsBox.left >= tabsBox.right - 1,
                  controlsInside: controlsBox.right <= document.documentElement.clientWidth + 0.5,
                  docOverflow: document.documentElement.scrollWidth <= window.innerWidth,
                };
              });
            expect(row, `width ${checkWidth}`).toEqual({
              sameRow: true,
              clear: true,
              controlsInside: true,
              docOverflow: true,
            });
          }
          await page.setViewportSize({ width, height: 900 });
        } else {
          expect(before.search.y).toBeGreaterThanOrEqual(before.tabs.y + before.tabs.height - 1);
        }
        expect(before.list.y).toBeGreaterThanOrEqual(tabsRow.y + tabsRow.height);
        expect(before.list.y).toBeGreaterThanOrEqual(before.search.y + before.search.height);
        expect(before.search.height).toBeGreaterThan(0);

        if (width < 480) {
          const tops = await stages
            .getByRole('tab')
            .evaluateAll((tabs) => tabs.map((tab) => tab.getBoundingClientRect().top));
          expect(Math.max(...tops) - Math.min(...tops)).toBeLessThanOrEqual(1);
          expect(
            await app(page)
              .locator('.page-stage-tabs [data-slot=tabs-bar-scroller]')
              .evaluate((node) => node.scrollWidth > node.clientWidth),
          ).toBe(true);
        }
        await reviewScreenshot(page, `4273-list-${width}-${theme}.png`);

        const list = app(page).locator('[data-page-list]');
        await list.evaluate((node) => (node.scrollTop = node.scrollHeight));
        await expect(rowAt(page, 76)).toBeVisible();
        await list.evaluate((node) => (node.scrollTop = node.scrollHeight / 2));
        expect((await top()).search.y).toBeLessThan(before.search.y);
        expect(
          await app(page)
            .locator('.page-list-scroll')
            .evaluate((node) => node.scrollTop),
        ).toBe(0);
        expect(await page.evaluate(() => document.documentElement.scrollHeight > innerHeight)).toBe(
          false,
        );
        await reviewScreenshot(page, `4273-list-${width}-${theme}-scrolled.png`);
      });
});

test('a phone held sideways gives the list the whole height below the bar (#6731)', async ({
  page,
}) => {
  await mount(page, 844, 'light');
  await page.setViewportSize({ width: 844, height: 390 });
  const gap = () =>
    app(page)
      .locator('.home[data-page-list]')
      .evaluate((node) => Math.round(innerHeight - node.getBoundingClientRect().bottom));
  const list = app(page).locator('.home[data-page-list]');
  // The main holding the list has no footer after it (a paired owner's list): none is kept
  // clear, and the list ends at the viewport.
  expect(await list.evaluate((node) => node.closest('main')?.nextElementSibling?.tagName)).not.toBe(
    'FOOTER',
  );
  await expect.poll(gap).toBe(0);
  // Where the shell draws its one-line footer after that main, the list keeps the line clear.
  await list.evaluate((node) => {
    const footer = document.createElement('footer');
    footer.textContent = 'Sample pages';
    node.closest('main')!.after(footer);
  });
  await expect.poll(gap).toBe(57);
});

test('Needs you is a tab: it lists the pages waiting on you and leaves with another tab', async ({
  page,
}) => {
  await mount(page, 1440, 'light');
  await app(page)
    .getByRole('tab', { name: /Needs you, 1/ })
    .click();
  await expect(rows(page)).toHaveCount(1);
  await expect(rows(page).locator('.tmt-ui-list-title > a')).toHaveText('Review 2');
  expect(new URL(page.url()).hash).toContain('needs=true');
  await app(page).getByRole('tab', { name: 'Discussion, 25' }).click();
  await expect(grid(page)).toHaveAttribute('aria-rowcount', '26');
  expect(await rows(page).count()).toBeLessThanOrEqual(25);
  expect(new URL(page.url()).hash).not.toContain('needs');
});

test('New page creates a page from the chosen template and opens it (#5076)', async ({ page }) => {
  await mount(page, 1440, 'light');
  const opener = app(page).getByRole('button', { name: 'New page', exact: true });
  await opener.click();
  const dialog = page.getByRole('dialog', { name: 'New page' });
  const title = dialog.getByRole('textbox', { name: 'Title' });
  await expect(title).toBeFocused();
  await dialog.getByText('Choose a template', { exact: true }).click();
  const cards = dialog.getByRole('listbox', { name: 'Template' });
  // Blocks are the default. A deliberate template choice switches to HTML.
  await expect(cards.getByRole('option').first()).toContainText('Blank page');
  await expect(cards.getByRole('option').nth(1)).toContainText('starter');
  await expect(cards.getByRole('option', { selected: true })).toContainText('Blank page');
  await expect(dialog.getByRole('radio', { name: 'Blocks', exact: true })).toBeChecked();
  await cards.getByRole('option').nth(1).click();
  await expect(dialog.getByRole('radio', { name: 'HTML page', exact: true })).toBeChecked();
  await expect(cards.getByRole('option', { selected: true })).toContainText('starter');
  // The terminal command follows the choice: a template is an HTML page, the CLI's default is not.
  await dialog.getByText('Or create from a terminal').click();
  await expect(dialog).toContainText(
    'tmt colab page create --title "Notes" --html --template starter',
  );
  // The CLI refuses HTML without a reason, so Copy waits for one (#8392).
  const reason = dialog.getByRole('textbox', { name: 'Why does this page need HTML?' });
  const copy = dialog.getByRole('button', { name: 'Copy', exact: true });
  const command = dialog.locator('pre code');
  await expect(reason).toHaveAccessibleDescription(/The command needs a reason/);
  await expect(copy).toBeDisabled();
  await reason.fill('a'.repeat(1025));
  await expect(reason).toHaveAttribute('aria-invalid', 'true');
  await expect(reason).toHaveAccessibleDescription(/Use one line of up to 1,024 bytes/);
  await expect(copy).toBeDisabled();
  await reason.fill('');
  await reason.pressSequentially(" It's a wide grid ");
  await expect(reason).not.toHaveAttribute('aria-invalid', 'true');
  // Enter in the reason creates nothing; Tab goes on to Copy, which copies the whole command.
  await reason.press('Enter');
  await expect(dialog).toBeVisible();
  await expect(dialog).not.toContainText('Give the page a title.');
  await reason.press('Tab');
  await expect(copy).toBeFocused();
  await page.evaluate(() => {
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: async (value: string) => void (document.body.dataset.copied = value) },
    });
  });
  await copy.press('Enter');
  const starter = `tmt colab page create --title "Notes" --html --template starter --reason 'It'\\''s a wide grid'`;
  await expect(command).toHaveText(starter);
  await expect.poll(() => page.evaluate(() => document.body.dataset.copied)).toBe(starter);
  // Blocks need no reason; a blank HTML page does, and keeps the one typed.
  await dialog.getByRole('radio', { name: 'Blocks', exact: true }).check();
  await expect(reason).toHaveCount(0);
  await expect(command).toHaveText('tmt colab page create --title "Notes"');
  await expect(copy).toBeEnabled();
  await dialog.getByRole('radio', { name: 'HTML page', exact: true }).check();
  await expect(command).toHaveText(
    `tmt colab page create --title "Notes" --html --layout column --reason 'It'\\''s a wide grid'`,
  );
  await reason.fill('');
  await expect(copy).toBeDisabled();
  // Without a title nothing is sent, and the title says why.
  await dialog.getByRole('button', { name: 'Create page' }).click();
  await expect(title).toBeFocused();
  await expect(dialog).toContainText('Give the page a title.');
  expect(await page.evaluate(() => window.__newPages.length)).toBe(0);
  await title.fill('Week 43');
  await cards.getByRole('option', { name: /weekly-review/ }).click();
  await expect(cards).toBeFocused();
  await expect(dialog).toContainText(
    'tmt colab page create --title "Week 43" --html --template weekly-review',
  );
  // A refusal stays in the dialog with its reason; the dialog is not closed.
  await page.evaluate(() => (window.__newPageRefusal = 'TEMPLATE_CHANGED'));
  await page.keyboard.press('Enter');
  await expect(dialog.getByRole('alert')).toContainText('The template changed');
  await expect(dialog).toBeVisible();
  // Create page sends one page.new with the template's page and opens the page it made.
  await dialog.getByRole('button', { name: 'Create page' }).click();
  await expect(dialog).toHaveCount(0);
  const sent = await page.evaluate(() => window.__newPages);
  expect(sent).toHaveLength(2);
  expect(sent[1]).toMatchObject({
    title: 'Week 43',
    template: 'd0000002-1111-4111-8111-000000000001',
  });
  expect(sent[1]!.creator).toBeUndefined();
  await expect
    .poll(() => new URL(page.url()).hash)
    .toContain(`/pages/e${sent[1]!.operationId.slice(1)}`);
});

test('the template cards move with the arrow keys and Enter creates (#5077)', async ({ page }) => {
  await mount(page, 1440, 'light');
  await app(page).getByRole('button', { name: 'New page', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'New page' });
  await dialog.getByRole('textbox', { name: 'Title' }).fill('Notes');
  await dialog.getByText('Choose a template', { exact: true }).click();
  const cards = dialog.getByRole('listbox', { name: 'Template' });
  await cards.focus();
  const selected = () => cards.getByRole('option', { selected: true });
  await expect(selected()).toContainText('Blank page');
  await page.keyboard.press('ArrowRight');
  await expect(selected()).toContainText('starter');
  // Two columns: right is the next card, down is the one below it.
  await page.keyboard.press('ArrowRight');
  await expect(selected()).toContainText('report');
  await page.keyboard.press('ArrowDown');
  await expect(selected()).toContainText('compare');
  await page.keyboard.press('ArrowLeft');
  await expect(selected()).toContainText('review');
  await page.keyboard.press('End');
  await expect(selected()).toContainText('weekly-review');
  await page.keyboard.press('Home');
  await expect(selected()).toContainText('Blank page');
  await expect(cards).toHaveAttribute(
    'aria-activedescendant',
    (await selected().getAttribute('id'))!,
  );
  // More than six templates: the filter narrows the cards, and the source chips filter by source.
  const filter = dialog.getByRole('searchbox', { name: 'Filter templates' });
  await filter.fill('review');
  await expect(cards.getByRole('option')).toHaveCount(2);
  await dialog.getByRole('radio', { name: /This space/ }).click();
  await expect(cards.getByRole('option')).toHaveCount(1);
  await filter.focus();
  await page.keyboard.press('ArrowDown');
  await expect(selected()).toContainText('weekly-review');
  await page.keyboard.press('Enter');
  await expect(dialog).toHaveCount(0);
  expect((await page.evaluate(() => window.__newPages))[0]).toMatchObject({ title: 'Notes' });
  // The page it made opens; back on the list, the template used last comes right after the default.
  await expect.poll(() => new URL(page.url()).hash).toContain('/pages/');
  await page.goBack();
  await app(page).getByRole('button', { name: 'New page', exact: true }).click();
  await dialog.getByText('Choose a template', { exact: true }).click();
  await expect(dialog.getByRole('option').nth(2)).toContainText('weekly-review');
  await page.keyboard.press('Escape');
  await expect(dialog).toHaveCount(0);
  await expect(app(page).getByRole('button', { name: 'New page', exact: true })).toBeFocused();
});

test('New page names the chosen agent as creator and offers it next time (#5076)', async ({
  page,
}) => {
  await mount(page, 1440, 'light');
  const opener = app(page).getByRole('button', { name: 'New page', exact: true });
  await opener.click();
  const dialog = page.getByRole('dialog', { name: 'New page' });
  const creator = dialog.getByRole('combobox', { name: 'Creator' });
  // This machine's agents through Remote, in the design system's Select; No agent until one is chosen.
  await expect(creator).toBeEnabled();
  await expect(creator).toHaveText('No agent');
  await expect(dialog).not.toContainText('Agents could not be listed');
  await dialog.getByRole('textbox', { name: 'Title' }).fill('Week 43');
  await creator.click();
  // The Select's list is the one listbox while it is open (the rest of the page is hidden).
  const agents = page
    .getByRole('listbox')
    .filter({ has: page.getByRole('option', { name: 'No agent' }) });
  await expect(agents.getByRole('option')).toHaveText([
    'No agent',
    'tmt-gui-lead · My machine',
    'gui-4 · My machine',
  ]);
  await agents.getByRole('option', { name: 'gui-4 · My machine' }).click();
  await expect(agents).toHaveCount(0);
  await expect(creator).toHaveText('gui-4 · My machine');
  await expect(creator).toBeFocused();
  await dialog.getByRole('button', { name: 'Create page' }).click();
  await expect(dialog).toHaveCount(0);
  expect((await page.evaluate(() => window.__newPages))[0]!.creator).toEqual({
    agent: { id: 'agent-gui-4', name: 'gui-4' },
  });
  // The agent used last is chosen the next time.
  await expect.poll(() => new URL(page.url()).hash).toContain('/pages/');
  await page.goBack();
  await opener.click();
  await expect(creator).toHaveText('gui-4 · My machine');
  await page.keyboard.press('Escape');
  await expect(dialog).toHaveCount(0);
  // Without Remote's list the creator stays No agent and says why; the page is still created.
  await page.evaluate(() => (window.__agentsUnavailable = true));
  await opener.click();
  await expect(creator).toBeDisabled();
  await expect(creator).toHaveText('No agent');
  await expect(creator).toHaveAccessibleDescription(
    'Agents could not be listed; the page is created without one.',
  );
  await dialog.getByRole('textbox', { name: 'Title' }).fill('Week 44');
  await dialog.getByRole('button', { name: 'Create page' }).click();
  await expect(dialog).toHaveCount(0);
  expect((await page.evaluate(() => window.__newPages))[1]!.creator).toBeUndefined(); // From a view of one project the page starts in it, and Blank page, the first card, makes a page
  // of blocks: no template (#6707).
  await page.evaluate(
    () => (location.hash = `/work/list?project=${encodeURIComponent('["blog"]')}`),
  );
  await expect(app(page).locator('.colab-catalog-title')).toHaveText('Work');
  await expect(
    app(page).getByRole('button', { name: 'Remove project filter blog', exact: true }),
  ).toBeVisible();
  await expect(app(page).locator('.tmt-ui-topbar-title')).not.toContainText('blog');
  await opener.click();
  const projectField = dialog.getByRole('combobox', { name: 'Project' });
  await expect(projectField).toHaveText('blog');
  await dialog.getByText('Choose a template', { exact: true }).click();
  const cards = dialog.getByRole('listbox', { name: 'Template' }).getByRole('option');
  await expect(cards.first()).toContainText('Blank page');
  await cards.first().click();
  await expect(cards.first()).toHaveAttribute('aria-selected', 'true');
  await expect(dialog.locator('code, .copy-command').first()).toContainText(
    'tmt colab page create --title "Notes" --project "blog"',
  );
  await dialog.getByRole('textbox', { name: 'Title' }).fill('Blog notes');
  await dialog.getByRole('button', { name: 'Create page' }).click();
  await expect(dialog).toHaveCount(0);
  const blank = (await page.evaluate(() => window.__newPages))[2]!;
  expect(blank).toMatchObject({ title: 'Blog notes', project: 'blog' });
  expect(blank.template).toBeUndefined();
  // The project can be cleared; a template card names its template.
  await page.goBack();
  await opener.click();
  await projectField.click();
  await page.getByRole('option', { name: 'No project' }).click();
  await expect(projectField).toHaveText('No project');
  await dialog.getByText('Choose a template', { exact: true }).click();
  await cards.filter({ hasText: 'report' }).click();
  await dialog.getByRole('textbox', { name: 'Title' }).fill('Plain report');
  await dialog.getByRole('button', { name: 'Create page' }).click();
  await expect(dialog).toHaveCount(0);
  const plain = (await page.evaluate(() => window.__newPages))[3]!;
  expect(plain.project).toBeUndefined();
  expect(plain.template).toBe('report');
});

test('website page dialogs remain contained at each width and theme', async ({ page }) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const width of [1586, 390])
    for (const theme of ['light', 'dark'] as const)
      await test.step(`${width} ${theme}`, async () => {
        await mount(page, width, theme);
        await page.setViewportSize({ width, height: 992 });
        const opener = app(page).getByRole('button', { name: 'New page', exact: true });
        await opener.click();
        const create = app(page).getByRole('dialog', { name: 'New page', exact: true });
        await expect(
          create.locator('footer').getByRole('button', { name: 'Cancel', exact: true }),
        ).toBeVisible();
        await create.getByText('Choose a template', { exact: true }).click();
        await expect(create.getByRole('option').first()).toBeVisible();
        await create.getByText('Or create from a terminal').click();
        await expect(
          create
            .getByRole('button', { name: 'Copy', exact: true })
            .locator('svg[aria-hidden="true"]'),
        ).toHaveCount(1);
        expect(await create.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
        await reviewScreenshot(page, `new-page-${width}-${theme}.png`);
        // An HTML page adds the reason its command needs (#8392).
        await create.getByRole('radio', { name: 'HTML page', exact: true }).check();
        const reason = create.getByRole('textbox', { name: 'Why does this page need HTML?' });
        await reason.fill('A wide comparison grid that blocks cannot lay out');
        await expect(create.getByRole('button', { name: 'Copy', exact: true })).toBeEnabled();
        expect(await create.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
        await reviewScreenshot(page, `new-page-reason-${width}-${theme}.png`);
        await create.getByRole('button', { name: 'Cancel', exact: true }).click();
        await expect(opener).toBeFocused();
        const menu = rows(page)
          .first()
          .getByRole('button', { name: /^More for/ });
        await menu.click();
        await page.getByRole('menuitem', { name: 'Archive', exact: true }).click();
        const archive = app(page).getByRole('dialog');
        await expect(archive).toContainText(
          'An archived page stays readable, but nobody can edit it.',
        );
        await expect(archive.locator('footer')).toHaveCSS('border-top-width', '1px');
        const cancel = archive
          .locator('footer')
          .getByRole('button', { name: 'Cancel', exact: true });
        await expect(cancel).toHaveCSS('border-top-width', '1px');
        expect(await archive.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(
          true,
        );
        await reviewScreenshot(page, `archive-${width}-${theme}.png`);
        await cancel.click();
        await expect(archive).toHaveCount(0);
        await expect(menu).toBeFocused();
        expect(await page.evaluate(() => window.__pageOperations)).toEqual([]);
      });
});

test('website list density and truthful metadata at each width and theme', async ({ page }) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark'] as const)
      await test.step(`${width} ${theme}`, async () => {
        await mount(page, width, theme);
        const home = app(page).locator('[data-page-list]');
        await expect(home).toHaveClass(/tmt-ui-page/);
        expect((await home.boundingBox())!.width).toBe(width);
        const gutter = width === 1440 ? 240 : 16;
        await expect(home).toHaveCSS('padding-left', `${gutter}px`);
        const column = (await home.locator('.colab-catalog-head').boundingBox())!;
        expect(column.x).toBe(gutter);
        expect(column.width).toBe(width - 2 * gutter);
        await expect(rows(page).first().locator('progress')).toHaveCount(0);
        await expect(rows(page).first().locator('.page-comments')).toHaveCount(0);
        const sort = app(page).getByRole('button', { name: 'Sort: Recently updated' });
        if (width === 390) {
          await expect(sort).toHaveAccessibleName('Sort: Recently updated');
          await expect(sort.locator('svg.lucide-arrow-down-up')).toHaveCount(1);
        } else await expect(sort).toHaveText('Sort');
        const search = app(page).getByRole('combobox', { name: 'Search pages' });
        await expect(search).toHaveCSS('font-size', '14px');
        expect((await search.boundingBox())!.height).toBe(33);
        // Sub-pages are the Progress column, not a second line; Needs you is its own column (#7113).
        await expect(
          rows(page)
            .getByRole('img', { name: /^\d+ of \d+ sub-pages done$/ })
            .first(),
        ).toBeVisible();
        await expect(
          rows(page).locator('.tmt-data-table-sub').filter({ hasText: 'sub-pages' }),
        ).toHaveCount(0);
        await expect(rows(page).locator('.tmt-page-list-stage')).toHaveCount(0);
        await expect(rows(page).locator('.tmt-page-list-waiting')).toHaveCount(1);
        expect(await home.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
        if (width === 390) {
          const first = rows(page).first();
          const title = (await first.locator('[data-role=primary]').boundingBox())!;
          const detail = (await first.locator('[data-role=chips]').boundingBox())!;
          expect(detail.y).toBeGreaterThanOrEqual(title.y);
        }
        await expect(rows(page).locator('.tmt-page-list-project').first()).toBeVisible();
      });
});

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const) {
    test(`file icons stay inside their clipping boxes at ${width} ${theme}`, async ({ page }) => {
      await mount(page, width, theme);
      await page.evaluate(async () => {
        const path = '/test/page-list-browser.tsx';
        await (await import(path)).mountPageList('quiet');
      });
      await expect(rows(page)).toHaveCount(2);
      await reviewScreenshot(page, `4883-icons-${width}-${theme}.png`);
      const geometry = await rows(page)
        .first()
        .locator('.tmt-data-table-lead')
        .evaluate((icon) => {
          const svg = icon.querySelector('svg')!;
          const box = svg.getBoundingClientRect();
          const clips: {
            name: string;
            top: number;
            bottom: number;
            left: number;
            right: number;
          }[] = [];
          for (let node: Element | null = icon; node; node = node.parentElement) {
            const style = getComputedStyle(node);
            if (
              node === icon ||
              /(hidden|clip|scroll|auto)/.test(`${style.overflowX} ${style.overflowY}`)
            ) {
              const bounds = node.getBoundingClientRect();
              clips.push({
                name: node.className.toString(),
                top: bounds.top,
                bottom: bounds.bottom,
                left: bounds.left,
                right: bounds.right,
              });
            }
          }
          const artwork = svg.getBBox();
          const stroke = parseFloat(getComputedStyle(svg).strokeWidth) / 2;
          return {
            box: { top: box.top, bottom: box.bottom, left: box.left, right: box.right },
            clips,
            artwork: {
              left: artwork.x - stroke,
              top: artwork.y - stroke,
              right: artwork.x + artwork.width + stroke,
              bottom: artwork.y + artwork.height + stroke,
            },
            view: { width: svg.viewBox.baseVal.width, height: svg.viewBox.baseVal.height },
          };
        });
      await test.info().attach('icon-geometry', {
        body: JSON.stringify(geometry),
        contentType: 'application/json',
      });
      for (const clip of geometry.clips) {
        expect(geometry.box.top, clip.name).toBeGreaterThanOrEqual(clip.top - 0.5);
        expect(geometry.box.bottom, clip.name).toBeLessThanOrEqual(clip.bottom + 0.5);
        expect(geometry.box.left, clip.name).toBeGreaterThanOrEqual(clip.left - 0.5);
        expect(geometry.box.right, clip.name).toBeLessThanOrEqual(clip.right + 0.5);
      }
      expect(geometry.artwork.left).toBeGreaterThanOrEqual(0);
      expect(geometry.artwork.top).toBeGreaterThanOrEqual(0);
      expect(geometry.artwork.right).toBeLessThanOrEqual(geometry.view.width);
      expect(geometry.artwork.bottom).toBeLessThanOrEqual(geometry.view.height);
      if (width === 1440) {
        const first = rows(page).first();
        const title = (await first.locator('.tmt-ui-list-title > a').boundingBox())!;
        const tag = (await first.locator('.tmt-page-list-project').first().boundingBox())!;
        expect(Math.abs(title.y + title.height / 2 - tag.y - tag.height / 2)).toBeLessThanOrEqual(
          1,
        );
      }
    });

    test(`row titles and project tags align at ${width} ${theme}`, async ({ page }) => {
      await mount(page, width, theme);
      const first = rows(page)
        .filter({ has: page.locator('.tmt-page-list-project') })
        .first();
      await reviewScreenshot(page, `4883-alignment-${width}-${theme}.png`);
      const title = (await first.locator('.tmt-ui-list-title > a').boundingBox())!;
      const tag = (await first.locator('.tmt-page-list-project').first().boundingBox())!;
      await test.info().attach('title-tag-geometry', {
        body: JSON.stringify({ title, tag }),
        contentType: 'application/json',
      });
      if (width === 1440)
        expect(Math.abs(title.y + title.height / 2 - tag.y - tag.height / 2)).toBeLessThanOrEqual(
          1,
        );
      else {
        const detail = (await first.locator('[data-role=chips]').boundingBox())!;
        const titleCell = (await first.locator('[data-role=primary]').boundingBox())!;
        expect(detail.y).toBeGreaterThanOrEqual(titleCell.y + titleCell.height);
      }
      expect(
        await app(page)
          .locator('[data-page-list]')
          .evaluate((node) => node.scrollWidth <= node.clientWidth),
      ).toBe(true);
      expect(await page.evaluate(() => window.__pageOperations)).toEqual([]);
      await page.evaluate(async () => {
        const path = '/test/page-list-browser.tsx';
        await (await import(path)).mountPageList('long');
      });
      const longRow = rows(page).filter({ hasText: 'Long names' });
      await expect(longRow).toHaveCount(1);
      expect(await longRow.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
      if (width === 390) {
        const titleCell = (await longRow.locator('[data-role=primary]').boundingBox())!;
        const detail = (await longRow.locator('[data-role=chips]').boundingBox())!;
        expect(detail.y).toBeGreaterThanOrEqual(titleCell.y + titleCell.height);
      }
    });
  }

test('row Projects menu and tag-area plus share the picker at each width', async ({ page }) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    await test.step(`${width}`, async () => {
      await mount(page, width, 'light');
      const row = rows(page)
        .filter({ has: page.locator('.tmt-page-list-project') })
        .first();
      const entry = row.locator('.tmt-page-list-project-picker');
      await expect(entry).toBeVisible();
      await row.hover();
      await expect(entry).toBeVisible();
      const add = row.locator('[data-role=chips]').getByRole('button', { name: /^Projects for/ });
      await expect(add).toBeVisible();
      await add.focus();
      await page.keyboard.press('Enter');
      await expect(page.getByRole('menuitemcheckbox').first()).toBeVisible();
      expect(await page.evaluate(() => window.__projectRequests)).toEqual([]);
      await page.keyboard.press('Escape');
      await expect(add).toBeFocused();
      await row.getByRole('button', { name: /^More for/ }).click();
      await page.getByRole('menuitem', { name: 'Projects…', exact: true }).click();
      await expect(page.getByRole('menuitemcheckbox').first()).toBeVisible();
      await expect(page.locator('[role="menu"]:visible')).toHaveCount(1);
      await page.keyboard.press('Escape');
      await expect(add).toBeFocused();
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(
        true,
      );
      const box = (await add.boundingBox())!;
      expect(box.x).toBeGreaterThanOrEqual(0);
      expect(box.x + box.width).toBeLessThanOrEqual(width);
    });
});

// Locator.click can scroll the sticky toolbar across the compact boundary (#7307).
async function clickCompactCreate(page: Page, home: Locator) {
  const create = home
    .locator('.page-list-compact-create')
    .getByRole('button', { name: 'New page', exact: true });
  await expect(home).toHaveAttribute('data-compact', '');
  await expect(create).toBeInViewport();
  const center = await create.evaluate((node) => {
    const box = node.getBoundingClientRect();
    return { x: box.x + box.width / 2, y: box.y + box.height / 2 };
  });
  await expect
    .poll(() =>
      create.evaluate((node, { x, y }) => node.contains(document.elementFromPoint(x, y)), center),
    )
    .toBe(true);
  await page.mouse.click(center.x, center.y);
  expect(await home.evaluate((node) => node.scrollTop)).toBe(520);
}

test('sticky controls retain search and commands at each width and theme', async ({ page }) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark'] as const)
      await test.step(`${width} ${theme}`, async () => {
        await mount(page, width, theme);
        const home = app(page).locator('[data-page-list]');
        const controls = home.locator('.page-list-controls');
        const search = home.getByRole('combobox', { name: 'Search pages' });
        // The list follows the typed draft (#6688): a draft that still matches enough pages to scroll.
        await search.fill('e');
        const editor = await search.elementHandle();
        await home.evaluate((node) => (node.scrollTop = 520));
        await expect(home).toHaveAttribute('data-compact', '');
        await expect(search).toHaveText('e');
        expect(await search.evaluate((node, previous) => node === previous, editor)).toBe(true);
        const geometry = await controls.evaluate((node) => {
          const root = node.closest('[data-page-list]')!;
          const box = node.getBoundingClientRect();
          const search = node.querySelector('.page-list-search')!.getBoundingClientRect();
          const action = node.querySelector('.page-list-compact-create')!.getBoundingClientRect();
          return {
            top: box.top,
            expectedTop:
              root
                .closest('.tmt-ui-shell')
                ?.querySelector('.tmt-ui-shell-open')
                ?.getBoundingClientRect().top ?? root.getBoundingClientRect().top,
            height: box.height,
            searchTop: search.top,
            searchBottom: search.bottom,
            actionTop: action.top,
            actionBottom: action.bottom,
            overflow: root.scrollWidth > root.clientWidth,
          };
        });
        expect(geometry.top).toBe(geometry.expectedTop);
        expect(geometry.height).toBe(53);
        expect(geometry.searchTop).toBeLessThan(geometry.actionBottom);
        expect(geometry.actionTop).toBeLessThan(geometry.searchBottom);
        expect(geometry.overflow).toBe(false);
        await expect(controls.locator('.page-scope-filters')).toHaveCount(0);
        await expect(controls.locator('.page-list-sort')).toBeVisible();
        const heights = await controls.evaluate((node) =>
          [
            '.page-list-search-box',
            '.page-list-filter-menu button',
            '.page-list-sort button',
            '.page-list-compact-create button',
          ].map((selector) => node.querySelector(selector)!.getBoundingClientRect().height),
        );
        expect(heights).toEqual([36, 36, 36, 36]);
        await reviewScreenshot(page, `5818-sticky-${width}-${theme}.png`);
        await search.focus();
        await expect(search).toBeFocused();
        const create = home.getByRole('button', { name: 'New page', exact: true });
        await clickCompactCreate(page, home);
        const dialog = page.getByRole('dialog', { name: 'New page', exact: true });
        await expect(dialog).toBeVisible();
        await dialog.getByRole('button', { name: 'Cancel', exact: true }).click();
        await expect(create).toBeFocused();
        await home.evaluate((node) => (node.scrollTop = 0));
        await expect(home).not.toHaveAttribute('data-compact');
        await expect(search).toHaveText('e');
        expect(await search.evaluate((node, previous) => node === previous, editor)).toBe(true);
        await expect(home.getByRole('button', { name: 'New page', exact: true })).toBeFocused();
        expect(
          await page.evaluate(() => ({
            projects: window.__projectRequests,
            manage: window.__projectManage,
            pins: window.__pinRequests,
            operations: window.__pageOperations,
          })),
        ).toEqual({ projects: [], manage: [], pins: [], operations: [] });
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(
          true,
        );
      });
});

test('compact project condition preserves draft and focus across viewport changes', async ({
  page,
}) => {
  await mount(page, 1440, 'light', true);
  const home = app(page).locator('[data-page-list]');
  const search = home.getByRole('combobox', { name: 'Search pages' });
  // The list follows the typed text (#6688), so the text still matches enough pages to scroll.
  await search.fill('e');
  await home.evaluate((node) => (node.scrollTop = 520));
  await expect(home).toHaveAttribute('data-compact', '');
  const filter = home.getByRole('button', { name: 'Filter', exact: true });
  await expect(search).toBeFocused();
  await filter.click();
  // The history blocker records the real press phase and holds the commit while the menu opens.
  await expect(app(page)).toHaveAttribute('data-search-navigation-held', 'up');
  const blog = page.getByRole('menuitemcheckbox', { name: 'blog', exact: true });
  await expect(blog).toBeVisible();
  expect(new URLSearchParams(new URL(page.url()).hash.split('?')[1]).has('q')).toBe(false);
  await app(page).dispatchEvent('release-search');
  await expect(page).toHaveURL(/\?q=e(?:&|$)/);
  await expect(blog).toBeVisible();
  await blog.click();
  await expect(home).not.toHaveAttribute('data-compact');
  await expect(app(page).locator('.colab-catalog-title')).toHaveText('Work');
  await expect(
    app(page).getByRole('button', { name: 'Remove project filter blog', exact: true }),
  ).toBeVisible();
  await expect(app(page).locator('.tmt-ui-topbar-title')).not.toContainText('blog');
  // The picked project is a token in the field beside the typed text; leaving the field for the
  // menu applied that text, as Enter does.
  const chip = home.getByRole('button', { name: 'Remove project filter blog', exact: true });
  await expect(chip).toBeVisible();
  await expect(search).toContainText('e');
  expect(decodeURIComponent(new URL(page.url()).hash)).toContain('project=["blog"]');
  expect(new URL(page.url()).hash).toContain('q=e');
  await home.evaluate((node) => (node.scrollTop = 520));
  await expect(home).toHaveAttribute('data-compact', '');
  await chip.focus();
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(chip).toBeFocused();
  await expect(home.locator('.page-scope-filters')).toHaveCount(0);
  await expect(home.locator('.page-list-controls')).toHaveCSS('animation-name', 'none');
  expect(await home.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
  await page.setViewportSize({ width: 1440, height: 900 });
  await expect(chip).toBeFocused();
  await expect(search).toContainText('e');
  await search.fill('');
  await search.press('Escape');
  await page.keyboard.press('/');
  await expect(search).toBeFocused();
});

for (const { width, dismissal } of [
  { width: 1440, dismissal: 'Escape' },
  { width: 390, dismissal: 'outside press' },
] as const) {
  test(`closing the List Filter without a choice commits Search once at ${width} via ${dismissal}`, async ({
    page,
  }) => {
    await mount(page, width, 'light', true);
    const home = app(page).locator('[data-page-list]');
    const search = home.getByRole('combobox', { name: 'Search pages' });
    await search.fill('e');
    await home.evaluate((node) => (node.scrollTop = 520));
    await expect(home).toHaveAttribute('data-compact', '');
    const before = page.url();
    const entries = await page.evaluate(() => history.length);
    const filter = home.getByRole('button', { name: 'Filter', exact: true });
    await expect(search).toBeFocused();
    await filter.click();
    await expect(app(page)).toHaveAttribute('data-search-navigation-held', 'up');
    const menu = page.getByRole('menu', { name: 'Filter', exact: true });
    await expect(menu.getByRole('menuitemcheckbox', { name: 'blog', exact: true })).toBeVisible();
    if (dismissal === 'Escape') {
      await page.keyboard.press('Escape');
    } else {
      const box = await menu.boundingBox();
      const y = page.viewportSize()!.height - 8;
      expect(box!.y + box!.height).toBeLessThan(y);
      await page.mouse.click(8, y);
    }
    await expect(menu).toBeHidden();
    await expect(page).toHaveURL(before);
    await expect(app(page)).toHaveAttribute('data-search-commit-count', '1');

    await app(page).dispatchEvent('release-search');
    await expect(page).toHaveURL(`${before}?q=e`);
    await expect(search).toHaveText('e');
    await expect(menu).toBeHidden();
    expect(await page.evaluate(() => history.length)).toBe(entries + 1);
    await page.goBack();
    await expect(page).toHaveURL(before);
  });
}

test('compact list keeps row keys, bulk selection, lazy drawing and pin changes with their owners', async ({
  page,
}) => {
  await mount(page, 1440, 'light');
  const home = app(page).locator('[data-page-list]');
  await home.evaluate((node) => (node.scrollTop = node.scrollHeight));
  await expect(rowAt(page, 76)).toBeVisible();
  await expect(home).toHaveAttribute('data-compact', '');
  const link = rows(page).last().locator('.tmt-ui-list-title > a');
  await link.focus();
  await page.keyboard.press('k');
  await expect(rowAt(page, 75).locator('.tmt-ui-list-title > a')).toBeFocused();
  await page.keyboard.press('x');
  await expect(home.getByRole('region', { name: 'Bulk actions' })).toContainText('1');
  await page.keyboard.press('l');
  await expect(page.getByRole('menuitemcheckbox').first()).toBeVisible();
  await page.keyboard.press('Escape');
  expect(await page.evaluate(() => window.__projectRequests)).toEqual([]);
  await home.evaluate((node) => (node.scrollTop = 0));
  await expect(home).not.toHaveAttribute('data-compact');
  await home.getByRole('button', { name: 'Clear selection', exact: true }).click();
  const first = rows(page).first();
  await first.getByRole('button', { name: /^Pin / }).click();
  await expect(home.getByRole('list', { name: 'Pinned pages' }).getByRole('link')).toHaveCount(1);
  await home.evaluate((node) => (node.scrollTop = 520));
  await expect(home).toHaveAttribute('data-compact', '');
  await home.evaluate((node) => (node.scrollTop = 0));
  await expect(home).not.toHaveAttribute('data-compact');
  expect(await page.evaluate(() => window.__pinRequests)).toHaveLength(1);
});

test('short and empty lists stay full; viewers omit empty project lists and writers keep the picker', async ({
  page,
}) => {
  await mount(page, 1440, 'light');
  for (const size of ['none', 'unmanaged', 'few'] as const) {
    await page.evaluate(async (size) => {
      const path = '/test/page-list-browser.tsx';
      await (await import(path)).mountPageList(size);
    }, size);
    const home = app(page).locator('[data-page-list]');
    await expect(home).toBeVisible();
    await home.evaluate((node) => (node.scrollTop = node.scrollHeight));
    await expect(home).not.toHaveAttribute('data-compact');
    if (size !== 'none') {
      const row = rows(page).filter({ hasText: 'Gamma notes' });
      await expect(row.locator('ul[aria-label="Projects"]')).toHaveCount(0);
      await expect(row.locator('.tmt-page-list-project-picker')).toHaveCount(
        size === 'few' ? 1 : 0,
      );
    }
  }
});

test('list replacement disconnects its scroll observers', async ({ page }) => {
  await page.goto('/');
  const observers = await page.evaluateHandle(() => {
    const records: { root: Element | Document | null; disconnected: boolean }[] = [];
    const Original = IntersectionObserver;
    window.IntersectionObserver = class extends Original {
      private record: (typeof records)[number];
      constructor(callback: IntersectionObserverCallback, options?: IntersectionObserverInit) {
        super(callback, options);
        this.record = { root: options?.root ?? null, disconnected: false };
        records.push(this.record);
      }
      override disconnect() {
        this.record.disconnected = true;
        super.disconnect();
      }
    };
    const OriginalResize = ResizeObserver;
    window.ResizeObserver = class extends OriginalResize {
      private records: typeof records = [];
      override observe(target: Element, options?: ResizeObserverOptions) {
        const record = { root: target, disconnected: false };
        this.records.push(record);
        records.push(record);
        super.observe(target, options);
      }
      override unobserve(target: Element) {
        for (const record of this.records) if (record.root === target) record.disconnected = true;
        super.unobserve(target);
      }
      override disconnect() {
        for (const record of this.records) record.disconnected = true;
        super.disconnect();
      }
    };
    return records;
  });
  await page.evaluate(async () => {
    const path = '/test/page-list-browser.tsx';
    await (await import(path)).mountPageList('work');
  });
  await expect(app(page).locator('[data-page-list]')).toBeVisible();
  const count = await observers.evaluate(
    (records) =>
      records.filter(
        (record) => record.root instanceof Element && record.root.matches('[data-page-list]'),
      ).length,
  );
  expect(count).toBeGreaterThanOrEqual(3);
  await page.evaluate(async () => {
    const path = '/test/page-list-browser.tsx';
    await (await import(path)).mountPageList('none');
  });
  await expect
    .poll(() =>
      observers.evaluate((records) =>
        records
          .filter((record) => record.root instanceof Element && !record.root.isConnected)
          .every((record) => record.disconnected),
      ),
    )
    .toBe(true);
});

test('a scroll transition never steals dialog focus and dismissal returns to the visible create action', async ({
  page,
}) => {
  await mount(page, 1440, 'light');
  const home = app(page).locator('[data-page-list]');
  const create = home.getByRole('button', { name: 'New page', exact: true });
  const dialog = page.getByRole('dialog', { name: 'New page', exact: true });
  await create.click();
  await expect(dialog).toBeVisible();
  await home.evaluate((node) => (node.scrollTop = 520));
  await expect(home).toHaveAttribute('data-compact', '');
  expect(await dialog.evaluate((node) => node.contains(document.activeElement))).toBe(true);
  await dialog.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(create).toBeFocused();
  await clickCompactCreate(page, home);
  await expect(dialog).toBeVisible();
  await home.evaluate((node) => (node.scrollTop = 0));
  await expect(home).not.toHaveAttribute('data-compact');
  expect(await dialog.evaluate((node) => node.contains(document.activeElement))).toBe(true);
  await dialog.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(create).toBeFocused();
});

test('sticky mode stays stable just across its boundary at each width', async ({ page }) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    await test.step(`${width}`, async () => {
      await mount(page, width, 'light');
      const home = app(page).locator('[data-page-list]');
      const transitions = await home.evaluate(async (node) => {
        const events: boolean[] = [];
        const observer = new MutationObserver(() => events.push(node.hasAttribute('data-compact')));
        observer.observe(node, { attributes: true, attributeFilter: ['data-compact'] });
        const boundary = node.querySelector('.page-list-controls-boundary')!;
        const threshold =
          boundary.getBoundingClientRect().bottom -
          node.getBoundingClientRect().top +
          node.scrollTop;
        node.scrollTop = threshold + 2;
        // Frames let the real IntersectionObserver and scroll anchoring settle. No timer advances state.
        for (let frame = 0; frame < 30; frame++) await new Promise(requestAnimationFrame);
        observer.disconnect();
        return {
          events,
          compact: node.hasAttribute('data-compact'),
          scroll: node.scrollTop,
          threshold,
        };
      });
      expect(transitions.events).toEqual([true]);
      expect(transitions.compact).toBe(true);
      expect(Math.abs(transitions.scroll - transitions.threshold - 2)).toBeLessThan(1);
      await home.evaluate((node) => (node.scrollTop = 0));
      await expect(home).not.toHaveAttribute('data-compact');
    });
});

test('motion preferences control both directions of the compact transition', async ({ page }) => {
  await mount(page, 1440, 'light');
  const home = app(page).locator('[data-page-list]');
  const controls = home.locator('.page-list-controls');
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await expect(controls).toHaveCSS('animation-name', 'page-list-full-in');
  await home.evaluate((node) => (node.scrollTop = 520));
  await expect(home).toHaveAttribute('data-compact', '');
  await expect(controls).toHaveCSS('animation-name', 'page-list-compact-in');
  await home.evaluate((node) => (node.scrollTop = 0));
  await expect(home).not.toHaveAttribute('data-compact');
  await expect(controls).toHaveCSS('animation-name', 'page-list-full-in');
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await expect(controls).toHaveCSS('animation-name', 'none');
  await home.evaluate((node) => (node.scrollTop = 520));
  await expect(home).toHaveAttribute('data-compact', '');
  await expect(controls).toHaveCSS('animation-name', 'none');
});

test('instant scroll and short viewport geometry restore the full header at each width', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    await test.step(`${width}`, async () => {
      await mount(page, width, 'light');
      // Pinned cards put the boundary below a very short viewport, as in a populated list.
      await page.evaluate(async () => {
        const path = '/test/page-list-browser.tsx';
        await (await import(path)).mountPageList('work-pinned');
      });
      const home = app(page).locator('[data-page-list]');
      // Shorten the viewport until the boundary sits just below the list's own viewport.
      const below = await home.evaluate(
        (node) =>
          node.querySelector('.page-list-controls-boundary')!.getBoundingClientRect().top -
          node.getBoundingClientRect().bottom,
      );
      const height = width < 480 ? 844 : 900;
      await page.setViewportSize({ width, height: Math.min(180, Math.floor(height + below) - 8) });
      const outside = await home.evaluate(
        (node) =>
          node.querySelector('.page-list-controls-boundary')!.getBoundingClientRect().top >
          node.getBoundingClientRect().bottom,
      );
      expect(outside).toBe(true);
      await home.evaluate((node) => (node.scrollTop = 520));
      await expect(home).toHaveAttribute('data-compact', '');
      await home.evaluate((node) => (node.scrollTop = 0));
      await expect(home).not.toHaveAttribute('data-compact');
      await home.evaluate((node) => (node.scrollTop = 520));
      await expect(home).toHaveAttribute('data-compact', '');
      if (width === 1440) {
        await home.getByRole('button', { name: 'Filter', exact: true }).click();
        await page.getByRole('menuitemcheckbox', { name: 'blog' }).click();
        await expect(home).not.toHaveAttribute('data-compact');
        expect(await home.evaluate((node) => node.scrollTop)).toBe(0);
      }
      await page.setViewportSize({ width, height: 1000 });
      await home.evaluate((node) => (node.scrollTop = 0));
      await expect(home).not.toHaveAttribute('data-compact');
      expect(await page.evaluate(() => window.__pageOperations)).toEqual([]);
    });
});

test('row project groups keep zero, one and four memberships at each width and theme', async ({
  page,
}) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark'] as const)
      await test.step(`${width} ${theme}`, async () => {
        await mount(page, width, theme);
        await page.evaluate(async () => {
          const fixture = '/test/page-list-browser.tsx';
          await (await import(fixture)).mountPageList('groups');
        });
        const alpha = rows(page).filter({ hasText: 'Alpha plan' });
        const beta = rows(page).filter({ hasText: 'Beta review' });
        const gamma = rows(page).filter({ hasText: 'Gamma notes' });
        await expect(
          alpha.locator('.tmt-page-list-project, .tmt-page-list-project-overflow'),
        ).toHaveText(['design', '+3']);
        expect(
          await alpha
            .locator('.tmt-page-list-project > span')
            .first()
            .evaluate((node) => {
              const range = document.createRange();
              range.selectNodeContents(node);
              return range.getBoundingClientRect().width <= node.getBoundingClientRect().width;
            }),
        ).toBe(true);

        await expect(beta.locator('.tmt-page-list-project')).toHaveText(['design']);
        await expect(gamma.locator('.tmt-page-list-project')).toHaveCount(0);
        await expect(gamma.locator('.tmt-page-list-project-picker')).toHaveAccessibleName(
          'Projects for Gamma notes',
        );
        await expect(alpha.locator('.tmt-page-list-project-picker')).toHaveAccessibleName(
          'Projects for Alpha plan: design, q4 plan, research, ops',
        );
        for (const row of [alpha, beta, gamma]) {
          const group = row.locator('.tmt-page-list-project-picker');
          if (width === 390 && row === gamma) {
            await row.getByRole('button', { name: /^More for/ }).click();
            await page.getByRole('menuitem', { name: 'Projects…', exact: true }).click();
            await expect(page.getByRole('menuitemcheckbox').first()).toBeVisible();
            await page.keyboard.press('Escape');
          } else {
            await group.focus();
            await expect(group).toHaveCSS('opacity', '1');
            await group.press('Space');
            await expect(page.getByRole('menuitemcheckbox').first()).toBeVisible();
            await page.keyboard.press('Escape');
            await expect(group).toBeFocused();
          }
        }
        const metrics = await alpha
          .locator('.tmt-page-list-project')
          .first()
          .evaluate((node) => {
            const style = getComputedStyle(node);
            return {
              height: node.getBoundingClientRect().height,
              font: style.fontSize,
              weight: style.fontWeight,
              start: style.paddingLeft,
              end: style.paddingRight,
            };
          });
        expect(metrics.height).toBeGreaterThan(0);
        expect(metrics.height).toBeLessThanOrEqual(32);
        // The column holds its group whole; it takes no more than that, the title the rest (#6665).
        if (width === 1440)
          expect(
            await alpha
              .locator('[data-role=chips]')
              .evaluate((node) => node.scrollWidth <= node.clientWidth),
          ).toBe(true);
        await expect(rows(page)).toHaveCount(4);
        expect(await page.evaluate(() => window.__projectRequests)).toEqual([]);
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(
          true,
        );
      });
});

// The phone card's meta line starts at the same place on every row (#7113): a page with no
// project or nothing waiting leaves that value out rather than an empty slot.
test('every phone card starts its meta line at the same place', async ({ page }) => {
  await mount(page, 390, 'light');
  await expect(rows(page).first()).toBeVisible();
  // Each card's first drawn meta value starts where every other card's does.
  const starts = await rows(page).evaluateAll((all) =>
    all.map((row) => {
      const first = [...row.querySelectorAll<HTMLElement>("[data-phone='meta']")].find(
        (cell) =>
          getComputedStyle(cell).display !== 'none' &&
          !!cell.firstElementChild &&
          getComputedStyle(cell.firstElementChild).opacity !== '0',
      );
      return first ? Math.round(first.getBoundingClientRect().left) : null;
    }),
  );
  expect(new Set(starts.filter((start) => start !== null)).size).toBe(1);
});
