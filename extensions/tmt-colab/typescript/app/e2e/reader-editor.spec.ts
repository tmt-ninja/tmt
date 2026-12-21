import { pageAction, readerAction } from '../test/page-actions.js';
import { expect, test, type Page } from '@playwright/test';
import { text } from '../src/strings.js';
import { reviewScreenshot } from './captures.js';

/** Pages of tests whose cases run as steps, each case with one load. */
const stepped = new WeakSet<Page>();
/** Loads the app, or in a stepped test after its first case, resets the loaded page for the next
 * fixture mount. */
async function load(page: Page) {
  // A test that runs its cases as steps loads the page once; each case's fixture mount then replaces the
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
}
const fixture = '/test/reader-editor-browser.tsx';
async function mount(page: Page, role: 'viewer' | 'editor', metadata = false) {
  await load(page);
  await page.evaluate(
    async ({ fixture, role, metadata }) => (await import(fixture)).mount(role, metadata),
    {
      fixture,
      role,
      metadata,
    },
  );
  const heading = page.locator('#reader-editor-fixture h1.tmt-ui-title');
  await expect(heading).toBeVisible();
  await expect(heading).toHaveText('Release notes');
}
const script = (page: Page, answer: string) =>
  page.evaluate(async ({ fixture, answer }) => (await import(fixture)).script(answer), {
    fixture,
    answer,
  });
const saves = (page: Page) =>
  page.evaluate(async (fixture) => (await import(fixture)).proof().saves, fixture);
const note = (page: Page) => page.locator('.reader-note');
async function info(page: Page) {
  await (await readerAction(page, 'Info')).click();
  return page.locator('.reader-information-panel');
}

test('a viewer link is marked read-only, says so, and has no Source control', async ({ page }) => {
  await mount(page, 'viewer');
  await expect(page.locator('.chip')).toHaveText(text.readerOnly);
  await page.getByRole('button', { name: 'More', exact: true }).click();
  await expect(page.getByRole('menuitem', { name: 'Source', exact: true })).toHaveCount(0);
  await page.keyboard.press('Escape');
  await expect(note(page)).toContainText(text.readerNoteTitle);
  await expect(note(page)).toContainText(text.readerNote);
  // The note is always in view; Info keeps what is about the page, not about the link.
  const panel = await info(page);
  await expect(panel).not.toContainText(text.readerNote);
  await expect(panel.getByRole('heading')).toHaveText([text.aboutAuthor, text.aboutScripts]);
});

test('an editor link is marked Can edit, names what a save does, and saves from the Source drawer', async ({
  page,
}) => {
  await mount(page, 'editor');
  await expect(page.locator('.chip')).toHaveText(text.readerCanEdit);
  await expect(note(page)).toContainText(text.readerNoteTitleEditor);
  await expect(note(page)).toContainText(text.readerNoteEditor);
  await expect(note(page)).not.toContainText('You cannot edit it');
  await (await readerAction(page, 'Source')).click();
  const area = page.locator('#source-edit');
  const save = page.getByRole('button', { name: text.save, exact: true });
  await expect(area).toHaveValue('<main><h1>Release notes</h1></main>');
  await expect(
    page
      .locator('.tmt-ui-drawer[data-panel="source"] header')
      .getByRole('button', { name: text.save, exact: true }),
  ).toHaveCount(1);
  await expect(page.getByTestId('source-draft-status')).toHaveText('Draft unchanged');
  await expect(save).toBeDisabled();
  await area.fill('<main><h1>Release notes v2</h1></main>');
  await expect(page.getByTestId('source-draft-status')).toHaveText('Unsaved changes');
  await expect(save).toBeEnabled();
  await save.click();
  await expect
    .poll(() => saves(page))
    .toEqual([
      {
        source: '<main><h1>Release notes v2</h1></main>',
        base: '<main><h1>Release notes</h1></main>',
      },
    ]);
  // The saved text is the editor's new base: nothing left to save, and no problem is shown.
  await expect(save).toBeDisabled();
  await expect(page.locator('.source-notice')).toHaveCount(0);
});

const typed = '<main><h1>Release notes v2</h1></main>';
async function edit(page: Page, answer: string, source = typed) {
  await script(page, answer);
  await page.locator('#source-edit').fill(source);
  await page.getByRole('button', { name: text.save, exact: true }).click();
}

test('an editor link tells an applied request, a changed page, a request still waiting and a too-large edit apart', async ({
  page,
}) => {
  await mount(page, 'editor');
  await (await readerAction(page, 'Source')).click();
  const area = page.locator('#source-edit');
  const save = page.getByRole('button', { name: text.save, exact: true });
  // Waiting: the request is sent, the page has not changed, and the draft and its button hold.
  await edit(page, 'waiting');
  await expect(page.getByText(text.linkEditWaiting)).toBeVisible();
  await expect(page.getByText(text.saveUnconfirmed, { exact: true })).toBeVisible();
  await expect(save).toBeDisabled();
  await expect(area).toHaveValue(typed);
  // The page then shows the proposed text: applied, and no notice is left.
  await page.evaluate(async ({ fixture, typed }) => (await import(fixture)).settle(typed), {
    fixture,
    typed,
  });
  await expect(page.getByText(text.linkEditWaiting)).toHaveCount(0);
  await expect(save).toBeDisabled();
  await expect(page.locator('.source-notice')).toHaveCount(0);
  // Changed: the page shows something other than the proposed text. Nothing says it was applied.
  await edit(page, 'changed', '<main>two</main>');
  await expect(page.getByText(text.linkEditChanged)).toBeVisible();
  await expect(page.getByText(text.saveUnconfirmed, { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: text.saveCopyDraft })).toBeVisible();
  await expect(area).toHaveValue('<main>two</main>');
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write']);
  const copyDraft = page.getByRole('button', { name: text.saveCopyDraft });
  await copyDraft.click();
  await expect(page.getByText(text.saveDraftCopied)).toBeVisible();
  await area.fill('<main>two revised</main>');
  await expect(page.getByText(text.saveDraftCopied)).toHaveCount(0);
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe('<main>two</main>');
  await copyDraft.click();
  await expect(page.getByText(text.saveDraftCopied)).toBeVisible();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(
    '<main>two revised</main>',
  );
  // Too large: nothing is sent, and the sizes are the edit's and a link's.
  await edit(page, 'large', '<main>three</main>');
  await expect(page.getByText(text.linkEditTooLarge(200 * 1024, 128 * 1024))).toBeVisible();
  await expect(page.getByText(text.saveNotSaved, { exact: true })).toBeVisible();
  // A lost race for the link's stream: nothing was sent, the draft is kept, and saving again is
  // offered.
  await edit(page, 'raced', '<main>four</main>');
  await expect(page.getByText(text.linkEditRaced)).toBeVisible();
  await expect(page.getByText(text.saveNotSaved, { exact: true })).toBeVisible();
  await expect(area).toHaveValue('<main>four</main>');
  await expect(save).toBeEnabled();
  await expect(page.getByText(text.saveMerged)).toHaveCount(0);
});

// The design-review captures of the three notices, at a phone and a desktop width in both themes.
test('link edit notices at each width and theme', async ({ page }) => {
  test.setTimeout(16 * 30_000);
  stepped.add(page);
  for (const width of [390, 1280])
    for (const theme of ['light', 'dark'] as const)
      for (const notice of ['waiting', 'changed', 'large', 'raced'] as const)
        await test.step(`${notice} ${width} ${theme}`, async () => {
          await page.setViewportSize({ width, height: width === 390 ? 844 : 800 });
          await page.emulateMedia({ colorScheme: theme });
          await mount(page, 'editor');
          await (await readerAction(page, 'Source')).click();
          await edit(page, notice);
          await expect(
            page.getByText(
              notice === 'waiting'
                ? text.linkEditWaiting
                : notice === 'changed'
                  ? text.linkEditChanged
                  : notice === 'raced'
                    ? text.linkEditRaced
                    : text.linkEditTooLarge(200 * 1024, 128 * 1024),
            ),
          ).toBeVisible();
          await reviewScreenshot(page, `link-edit-${notice}-${width}-${theme}.png`);
        });
});

// The Save button with nothing to save is the design system's disabled role: dim text, and no
// hover colour even with the pointer on it.
test('link edit Save is dim and unhighlighted while disabled at each width and theme', async ({
  page,
}) => {
  test.setTimeout(8 * 30_000);
  stepped.add(page);
  for (const width of [390, 1024, 1280, 1440])
    for (const theme of ['light', 'dark'] as const)
      await test.step(`${width} ${theme}`, async () => {
        await page.setViewportSize({ width, height: width === 390 ? 844 : 800 });
        await page.emulateMedia({ colorScheme: theme });
        await mount(page, 'editor');
        await (await readerAction(page, 'Source')).click();
        const save = page.getByRole('button', { name: text.save, exact: true });
        await expect(save).toBeDisabled();
        await save.hover({ force: true });
        // Header Save uses the shared compact metrics; disabled paint and draft admission stay owned.
        await expect(save).toHaveCSS('font-size', '11px');
        await expect(save).toHaveCSS('font-weight', '620');
        expect((await save.boundingBox())!.height).toBeCloseTo(30.84375, 2);
        await expect(page.getByTestId('source-draft-status')).toHaveCSS('font-size', '11px');
        // The editor steps down a point on a phone, as the website's does.
        await expect(page.locator('#source-edit')).toHaveCSS(
          'font-size',
          width <= 760 ? '10px' : '11px',
        );
        const colors = await page.evaluate(() => {
          const probe = document.createElement('span');
          probe.style.color = 'var(--tmt-ui-color-disabled-text)';
          document.body.append(probe);
          const dim = getComputedStyle(probe).color;
          probe.remove();
          const button = document.querySelector<HTMLButtonElement>(
            '.tmt-ui-drawer[data-panel="source"] header button[data-variant="primary"]',
          )!;
          return {
            dim,
            button: getComputedStyle(button).color,
            cursor: getComputedStyle(button).cursor,
          };
        });
        expect(colors.button).toBe(colors.dim);
        expect(colors.cursor).toBe('default');
        await reviewScreenshot(page, `link-edit-save-disabled-${width}-${theme}.png`);
      });
});

test('a refused or unconfirmed edit request retains its draft without claiming an owner-applied save', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const outcome of ['refused', 'unconfirmed'] as const) {
    await test.step(`${outcome}`, async () => {
      await mount(page, 'editor');
      await script(page, outcome);
      await (await readerAction(page, 'Source')).click();
      const area = page.locator('#source-edit'),
        save = page.getByRole('button', { name: text.save, exact: true });
      await area.fill('<main>requested draft</main>');
      await save.click();
      await expect(
        page.getByText(outcome === 'refused' ? 'Not sent' : 'Unconfirmed', { exact: true }),
      ).toBeVisible();
      await expect(area).toHaveValue('<main>requested draft</main>');
      expect(await saves(page)).toHaveLength(1);
      // Only the still-admitted source is rendered; sending never substitutes the requested text.
      await expect(
        page.frameLocator('iframe').getByRole('heading', { name: 'Release notes', exact: true }),
      ).toBeVisible();
      await expect(save).toBeEnabled();
      // Nothing is a standing block of the link: the header still says the link can edit.
      await expect(page.locator('.chip')).toHaveText(text.readerCanEdit);
      await expect(page.getByText('Link in use', { exact: true })).toHaveCount(0);
      if (outcome === 'unconfirmed') {
        await expect(page.locator('.source-notice [data-tone="waiting"]')).toBeVisible();
        // No observation or render effect can silently submit another operation.
        expect(await saves(page)).toHaveLength(1);
      }
    });
  }
});

for (const width of [1440, 390])
  test(`the not-sent notice has a plain title, a body that does not repeat it and 16px padding at ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await mount(page, 'editor');
    await script(page, 'refused');
    await (await readerAction(page, 'Source')).click();
    await page.locator('#source-edit').fill('<main>a race lost to another holder</main>');
    await page.getByRole('button', { name: text.save, exact: true }).click();
    await expect(page.getByText('Not sent', { exact: true })).toBeVisible();
    await expect(
      page.getByText(
        'Save again to retry. If it keeps failing, ask the owner for a current link.',
        {
          exact: true,
        },
      ),
    ).toBeVisible();
    // The title is the state word (the body does not repeat it); only the mark carries colour,
    // and the box has the standard 16px padding at both widths.
    const look = await page.evaluate(() => {
      const notice = document.querySelector('.source-notice[data-request] .tmt-ui-notice')!;
      const mark = notice.querySelector('.tmt-ui-notice-mark')!;
      const resolve = (token: string) => {
        const probe = document.createElement('i');
        probe.style.color = `var(${token})`;
        document.body.append(probe);
        const value = getComputedStyle(probe).color;
        probe.remove();
        return value;
      };
      const box = getComputedStyle(notice);
      return {
        state: mark.lastElementChild!.textContent,
        stateColor: getComputedStyle(mark.lastElementChild!).color,
        text: resolve('--tmt-ui-color-text'),
        markColor: getComputedStyle(mark.firstElementChild!).color,
        blocked: resolve('--tmt-ui-color-blocked'),
        padding: [box.paddingTop, box.paddingBottom, box.paddingLeft, box.paddingRight],
        titleTop: mark.getBoundingClientRect().top - notice.getBoundingClientRect().top,
      };
    });
    expect(look.state).toBe('Not sent');
    expect(look.stateColor).toBe(look.text);
    expect(look.markColor).toBe(look.blocked);
    expect(look.padding).toEqual(['16px', '16px', '16px', '16px']);
    expect(look.titleTop).toBeLessThan(20);
    const noOverflow = await page.evaluate(
      () => document.documentElement.scrollWidth <= window.innerWidth,
    );
    expect(noOverflow).toBe(true);
    await reviewScreenshot(page, `hosted-not-sent-${width}.png`);
  });

test('a request that was not sent can be sent again with the next deliberate Save, once each', async ({
  page,
}) => {
  await mount(page, 'editor');
  await script(page, 'refused');
  await (await readerAction(page, 'Source')).click();
  const area = page.locator('#source-edit'),
    save = page.getByRole('button', { name: text.save, exact: true });
  await area.fill('<main>a race lost to another holder</main>');
  await save.click();
  await expect(page.getByText('Not sent', { exact: true })).toBeVisible();
  expect(await saves(page)).toHaveLength(1);
  // The draft stays, Save stays enabled, and nothing resends by itself.
  await expect(save).toBeEnabled();
  await page.waitForTimeout(300);
  expect(await saves(page)).toHaveLength(1);
  await script(page, 'applied');
  await save.click();
  await expect.poll(async () => (await saves(page)).length).toBe(2);
  await expect(page.getByText('Not sent', { exact: true })).toHaveCount(0);
});

test('the owner Source toolbar separates action text from metadata and code at 1024 in each theme', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const theme of ['light', 'dark'] as const)
    await test.step(`${theme}`, async () => {
      await page.setViewportSize({ width: 1024, height: 800 });
      await page.emulateMedia({ colorScheme: theme });
      await load(page);
      await page.evaluate(async () => (await import('../test/ask-page-browser.tsx')).mount());
      await (await pageAction(page, 'Source')).click();
      const source = page.locator('#ask-page-fixture .source');
      const save = page
        .locator('.tmt-ui-drawer[data-panel="source"] header')
        .getByRole('button', { name: text.save, exact: true });
      const area = source.locator('#source-edit');
      await expect(save).toBeDisabled();
      await expect(save).toHaveCSS('font-size', '11px');
      await expect(save).toHaveCSS('font-weight', '620');
      expect((await save.boundingBox())!.height).toBeCloseTo(30.84375, 2);
      await expect(source.getByTestId('source-draft-status')).toHaveCSS('font-size', '11px');
      await expect(area).toHaveCSS('font-size', '11px');
      await area.fill('<main>Edited source</main>');
      await expect(save).toBeEnabled();
      await expect(save).toHaveCSS('font-size', '11px');
      await expect(save).toHaveCSS('font-weight', '620');
      expect((await save.boundingBox())!.height).toBeCloseTo(30.84375, 2);
      await reviewScreenshot(page, `source-toolbar-owner-1024-${theme}.png`);
    });
});

test('reader Info without a metadata writer shows creator and question state read-only for each role and width', async ({
  page,
}) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const role of ['viewer', 'editor'] as const)
    for (const width of [1440, 390]) {
      await test.step(`${role} ${width}`, async () => {
        await page.setViewportSize({ width, height: 568 });
        await mount(page, role, true);
        const panel = await info(page);
        await expect(
          panel.locator('.page-attribution').getByText('Selected creator', { exact: true }),
        ).toBeVisible();
        await expect(
          panel.locator('.page-attribution').getByText('Original writer', { exact: true }),
        ).toBeVisible();
        await expect(panel.locator('.metadata-question-state')).toHaveText(['Open', 'Handled']);
        const panelBox = (await panel.boundingBox())!;
        const titleBox = (await panel
          .locator('.metadata-question-title strong')
          .first()
          .boundingBox())!;
        const stateBox = (await panel.locator('.metadata-question-state').first().boundingBox())!;
        expect(titleBox.x + titleBox.width).toBeLessThanOrEqual(panelBox.x + panelBox.width);
        expect(stateBox.x + stateBox.width).toBeLessThanOrEqual(panelBox.x + panelBox.width);
        await expect(
          panel.getByRole('button', { name: /Mark handled|Reopen|Set creator|Change creator/ }),
        ).toHaveCount(0);
        await expect(panel.locator('code')).toHaveCount(0);
        await expect(
          panel.getByText('Only the page owner can change this here', { exact: true }),
        ).toHaveCount(1);
        expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(width);
        expect(await saves(page)).toEqual([]);
      });
    }
});
