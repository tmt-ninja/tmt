import { backToPageList, homeList, openMountedList, workTabs } from '../test/home-list.js';
import { pageAction, commentsAction, drawerAtRest } from '../test/page-actions.js';
import { expectStableLayout, layoutShift, watchLayout } from '../test/layout-shift.js';
import { openShellMenu } from '../test/shell-menu.js';
import { mkdirSync } from 'node:fs';
import { expect, test, type Locator, type Page } from '@playwright/test';
import { openReaderLink, pairBrowser, startDoor } from './harness/browser.js';
import { textEnd } from './harness/structured-page.js';
import {
  type CreatedPage,
  annotationInput,
  composerText,
  openChat,
  createPage,
  freePort,
  openPage,
  composeChat,
  run,
} from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

/** Every mutation below traverses paired Remote admission and the real Colab engine. */
async function manage(page: Page) {
  await (await pageAction(page, 'Manage page')).click();
  const dialog = page.locator('dialog.management-dialog');
  await expect(dialog.getByRole('button', { name: /^Who can open this page/ })).toBeVisible();
  return dialog;
}

// The modal also hosts the page's reply announcer; only this body owns
// management progress and signed-log verification outcomes.
const managementStatus = (dialog: Locator) =>
  dialog.locator('.management-dialog-body').getByRole('status');

async function choose(dialog: Locator, label: string, option: string) {
  await dialog.getByRole('button', { name: new RegExp(`^${label}`) }).click();
  await dialog
    .getByRole('menu', { name: label })
    .getByRole('menuitemradio', { name: option })
    .click();
}

async function expectMountedManagementWrite(
  page: Page,
  mount: string,
  action: () => Promise<void>,
) {
  const [write] = await Promise.all([
    page.waitForResponse(
      (response) =>
        response.request().method() === 'POST' &&
        new URL(response.url()).pathname.endsWith('/api/management'),
    ),
    action(),
  ]);
  expect(write.url()).toBe(new URL('api/management', mount).href);
  expect(write.ok()).toBe(true);
  return write;
}

test.afterEach(disposeActiveWorlds);

test('a page is saved as a template from its menu, changed and removed (#9694)', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'save-template');
    const cli = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const saved = () =>
      (
        cli('template', 'ls').templates as {
          name: string;
          summary: string;
          source: string;
          id?: string;
        }[]
      )
        .filter((template) => template.source === 'space')
        .map(({ name, summary, id }) => ({ name, summary, id }));
    const created = createPage(world, 'Weekly plan', '<h2>Monday</h2><p>One action</p>');
    const { pageId } = created;
    const page = await openPage(door, browser, created);
    await (await pageAction(page, 'Save as template…')).click();
    const save = page.getByRole('dialog', { name: 'Save as template' });
    await save.getByRole('textbox', { name: 'Name' }).fill('weekly');
    await save.getByRole('textbox', { name: 'Description' }).fill('A plan for each week');
    await save.getByRole('button', { name: 'Save as template', exact: true }).click();
    await expect(save).toHaveCount(0);
    expect(saved()).toEqual([{ name: 'weekly', summary: 'A plan for each week', id: pageId }]);

    await (await pageAction(page, 'Template settings…')).click();
    const settings = page.getByRole('dialog', { name: 'Template settings' });
    await expect(settings.getByRole('textbox', { name: 'Name' })).toHaveValue('weekly');
    await settings.getByRole('textbox', { name: 'Name' }).fill('monday');
    await settings.getByRole('button', { name: 'Save', exact: true }).click();
    await expect(settings).toHaveCount(0);
    expect(saved()).toEqual([{ name: 'monday', summary: 'A plan for each week', id: pageId }]);

    await (await pageAction(page, 'Remove template')).click();
    const remove = page.getByRole('dialog', { name: 'Remove template' });
    await remove.getByRole('button', { name: 'Remove template', exact: true }).click();
    await expect(remove).toHaveCount(0);
    expect(saved()).toEqual([]);
    expect(cli('read', pageId).source).toContain('One action');
  });
});

for (const template of ['report', 'weekly'] as const) {
  test(`Work creates a durable HTML page from the ${template} template (#8439)`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const { page } = await pairBrowser(world, 'template-browser');
      const mount = `${door.address}/x/colab/`;
      const cli = (...args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
      const read = (id: string) => cli('read', id);
      const builtIn = template === 'report';
      const weekly = '<h2>Monday review</h2><p>One action</p>';
      let original: string;
      if (builtIn) {
        await page.setViewportSize({ width: 390, height: 844 });
        await page.goto(`${door.origin}/page/settings?tab=templates`);
        const report = page.getByRole('radio', { name: 'Default: report', exact: true });
        await report.press('Space');
        await expect(report).toBeChecked();
        await page.reload();
        await expect(report).toBeChecked();
        original = cli(
          'create',
          '--title',
          'CLI report',
          '--html',
          '--reason',
          'Reference',
          '--template',
          'report',
          '--no-open',
        ).pageId;
      } else {
        await page.setViewportSize({ width: 1440, height: 900 });
        original = createPage(world, 'Original', weekly).pageId;
        cli('template', 'save', original, '--name', template);
      }
      const reference = read(original);
      if (builtIn) {
        expect(reference.source).toContain('First finding');
        expect(reference.source).not.toContain('{{style}}');
      } else {
        expect(reference.source).toBe(weekly);
      }
      await page.goto(mount);
      await page.getByRole('button', { name: 'New page', exact: true }).click();
      const dialog = page.getByRole('dialog', { name: 'New page' });
      const title = `Work copy of ${template}`;
      await dialog.getByRole('textbox', { name: 'Title', exact: true }).fill(title);
      await dialog.getByText('Choose a template', { exact: true }).click();
      await dialog.locator(`[data-template="${template}"]`).click();
      await expect(dialog.getByRole('radio', { name: 'HTML page', exact: true })).toBeChecked();
      // Creating a page navigates immediately. Read the real owner's reply before
      // Chromium can discard its body with the previous document (#8516).
      let pageId = '';
      await page.route(
        new URL('api/management', mount).href,
        async (route) => {
          expect(route.request().method()).toBe('POST');
          const response = await route.fetch({ maxRedirects: 0 });
          expect(response.ok()).toBe(true);
          pageId = (await response.json()).pageId;
          await route.fulfill({ response });
        },
        { times: 1 },
      );
      await expectMountedManagementWrite(page, mount, () =>
        dialog.getByRole('button', { name: 'Create page', exact: true }).click(),
      );
      expect(pageId).toBeTruthy();
      expect(pageId).not.toBe(original);
      await expect(dialog).toBeHidden();
      const checkPage = async () => {
        const frame = page.frameLocator('iframe');
        await expect(
          frame.getByRole('heading', { name: builtIn ? 'Summary' : 'Monday review', exact: true }),
        ).toBeVisible();
        if (builtIn) {
          await expect(frame.getByRole('table')).toContainText('First finding');
          await expect(frame.getByRole('heading', { name: 'Next steps' })).toBeVisible();
        } else {
          await expect(frame.getByText('One action', { exact: true })).toBeVisible();
        }
        const copy = read(pageId);
        expect(copy).toMatchObject({
          title,
          source: reference.source,
          meta: { layout: 'column' },
          fromTemplate: { name: template },
        });
        if (!builtIn)
          expect(copy.fromTemplate.revision).toBe(cli('template', 'show', template).revision);
        expect(copy.template).toBeUndefined();
      };
      await checkPage();
      await page.reload();
      await checkPage();
      expect(read(original).source).toBe(reference.source);
    });
  });
}

async function allowLinksInOtherTab(page: Page) {
  const manager = await page.context().newPage();
  await manager.goto(page.url());
  await expect(manager.locator('.page-connection .status-label')).toHaveText('Live');
  const dialog = await manage(manager);
  await choose(dialog, 'Who can open this page', 'Anyone with the link');
  await dialog.getByRole('button', { name: 'Allow access by link' }).click();
  await expect(managementStatus(dialog)).toContainText('Done.');
  await manager.close();
  await page.bringToFront();
}

for (const action of ['manual state', 'source', 'Chat', 'block typing'] as const) {
  test(`a link mode change in another owner tab preserves ${action}`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const owner = await pairBrowser(world, 'sharing-owner');
      world.linkExtensions();
      const cli = (...args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
      const created: CreatedPage =
        action === 'block typing'
          ? cli('create', '--title', 'Notes', '--structured', '--no-open')
          : createPage(world, 'Notes', '<h1>Plan</h1>');
      const { pageId } = created;
      const id =
        action === 'block typing'
          ? cli('block', 'insert', pageId, '--type', 'paragraph', '--text', 'Plan').blockIds[0]
          : undefined;
      const page = await openPage(door, owner, created);
      const live = page.locator('.page-connection .status-label');
      await expect(live).toHaveText('Live');
      if (action === 'block typing') {
        const block = page.locator(`[data-block-id="${id}"]`);
        await expect(block).toHaveText('Plan');
        await allowLinksInOtherTab(page);
        await block.click();
        const editor = block.locator('[contenteditable=true]');
        await editor.press(textEnd);
        await page.keyboard.type(' edits');
        const stored = () => cli('block', 'get', pageId, id).block.base;
        await expect.poll(stored).toBe('Plan edits');
        await expect(editor).toBeFocused();
        await page.keyboard.type(' continued');
        await expect.poll(stored).toBe('Plan edits continued');
        await expect(editor).toBeFocused();
        await expect(live).toHaveText('Live');
        await page.reload();
        await expect(block).toHaveText('Plan edits continued');
      } else if (action === 'manual state') {
        await allowLinksInOtherTab(page);
        await page.getByRole('button', { name: 'More', exact: true }).click();
        await page.getByRole('menuitem', { name: 'Manual page state…' }).click();
        const drawer = page.getByRole('dialog', { name: 'Page state' });
        await drawerAtRest(page);
        await drawer.getByRole('button', { name: /^Page state:/ }).click();
        await page.getByRole('menuitemradio', { name: 'Done', exact: true }).click();
        await expect.poll(() => cli('show', pageId).page.state).toBe('done');
      } else if (action === 'source') {
        await (await pageAction(page, 'Source')).click();
        const box = page.getByRole('textbox', { name: 'Page source', exact: true });
        const edited = (await box.inputValue()) + '<p>New note</p>';
        await box.fill(edited);
        await allowLinksInOtherTab(page);
        await expect(box).toHaveValue(edited);
        await page.getByRole('button', { name: 'Save source', exact: true }).click();
        await expect.poll(() => cli('read', pageId).source).toBe(edited);
        await expect(page.frameLocator('iframe').locator('p')).toHaveText('New note');
      } else {
        await openChat(page);
        const chat = page.getByTestId('chat-panel');
        const box = await annotationInput(chat);
        const body = 'A note after sharing';
        await box.fill(body);
        await expect.poll(() => composerText(box)).toBe(body);
        await allowLinksInOtherTab(page);
        await box.press('Enter');
        const entry = chat.getByTestId('comment-entry').filter({ hasText: body });
        await expect(entry).toBeVisible();
        const second = 'A note after creating a link';
        await box.fill(second);
        await expect.poll(() => composerText(box)).toBe(second);
        cli('share', 'link', 'add', pageId, '--yes');
        await box.press('Enter');
        const later = chat.getByTestId('comment-entry').filter({ hasText: second });
        await expect(later).toBeVisible();
        await page.reload();
        await openChat(page);
        await expect(entry).toHaveCount(1);
        await expect(later).toHaveCount(1);
        await expect.poll(() => composerText(box)).toBe('');
        await expect(chat.getByTestId('saved-draft')).toHaveCount(0);
      }
      await expect(live).toHaveText('Live');
    });
  });
}

test('native sharing and lifecycle verification preserve Ask, page recovery and last-page uncertainty', async () => {
  const testInfo = test.info();
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const recipient = await world.startAgent('management-recipient');
    const device = await pairBrowser(world, 'management-browser');
    const first = createPage(world, 'Managed page', '<p id="quote">Management selection.</p>');
    const second = createPage(world, 'Remaining page', '<p>Still readable.</p>');
    const page = await openPage(door, device, first);
    await composeChat(page, recipient, 'Do not send this draft');
    // Narrow page actions must open outside the header menu and return focus there.
    await page
      .locator('.tmt-side-panel[aria-label="Page panel"]')
      .getByRole('button', { name: 'Close (Esc)', exact: true })
      .click();
    await page.setViewportSize({ width: 390, height: 844 });
    await page.getByRole('button', { name: 'More', exact: true }).click();
    let dialog = await manage(page);
    await expect(page.getByRole('button', { name: 'More', exact: true })).toHaveAttribute(
      'aria-expanded',
      'false',
    );
    await dialog.getByRole('button', { name: 'Close Managed page', exact: true }).click();
    await expect(page.getByRole('button', { name: 'More', exact: true })).toBeFocused();
    await page.setViewportSize({ width: 1280, height: 900 });
    dialog = await manage(page);
    const initialCatalog = JSON.parse(run(world, world.binaries.colab, ['ls', '--json']));
    const initialPage = initialCatalog.pages.find(
      (item: { pageId: string }) => item.pageId === first.pageId,
    );
    expect(Number.isSafeInteger(initialPage.lastUpdateAtMs)).toBe(true);
    expect(initialPage.retentionDays).toBe(30);
    expect(initialPage).not.toHaveProperty('expiresAtMs');
    expect(initialPage.warnings).toEqual([]);
    await expect(dialog.locator('.retention-hint')).toHaveText('30-day retention');
    await expect(dialog.locator('.retention-hint')).not.toHaveAttribute('title');
    for (const theme of ['light', 'dark']) {
      await page.evaluate((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      await page.screenshot({
        path: testInfo.outputPath(`management-${theme}.png`),
        fullPage: true,
      });
    }
    await page.setViewportSize({ width: 390, height: 844 });
    await page.screenshot({ path: testInfo.outputPath('management-mobile.png'), fullPage: true });
    expect(await dialog.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
    const scrollCaptures = process.env.COLAB_MANAGE_SCROLL_CAPTURE_DIR;
    if (scrollCaptures) {
      mkdirSync(scrollCaptures, { recursive: true });
      const body = dialog.locator('.tmt-ui-dialog-body');
      const close = dialog.getByRole('button', { name: 'Close Managed page', exact: true });
      for (const [width, theme] of [
        [1440, 'light'],
        [390, 'dark'],
      ] as const) {
        await page.setViewportSize({ width, height: 900 });
        await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
        await body.evaluate((node) => (node.scrollTop = 0));
        await expect(close).toBeInViewport({ ratio: 1 });
        await page.screenshot({ path: `${scrollCaptures}/manage-top-${width}-${theme}.png` });
        await body.evaluate((node) => (node.scrollTop = node.scrollHeight));
        expect(await body.evaluate((node) => node.scrollTop)).toBeGreaterThan(0);
        await expect(close).toBeInViewport({ ratio: 1 });
        await page.screenshot({ path: `${scrollCaptures}/manage-bottom-${width}-${theme}.png` });
      }
      await body.evaluate((node) => (node.scrollTop = 0));
    }
    await page.setViewportSize({ width: 1280, height: 900 });

    await dialog.getByLabel('No expiry: links and grants keep working').check();
    await dialog.getByRole('button', { name: 'Set access expiry', exact: true }).click();
    await dialog.getByRole('button', { name: 'Set access expiry', exact: true }).click();
    await expect(managementStatus(dialog)).toContainText('Done.');
    const forever = JSON.parse(
      run(world, world.binaries.colab, ['show', first.pageId, '--json']),
    ).page;
    expect(forever.lastUpdateAtMs).toBe(initialPage.lastUpdateAtMs);
    expect(forever.retentionDays).toBeNull();
    expect(forever).not.toHaveProperty('expiresAtMs');
    expect(forever).not.toHaveProperty('warnings');
    await expect(page.getByTestId('ask-preview')).toHaveCount(0);
    await dialog.getByRole('button', { name: 'Close Managed page', exact: true }).click();
    await expect(page.locator('iframe')).toBeVisible();
    expect(recipient.received()).toHaveLength(0);

    dialog = await manage(page);
    await choose(dialog, 'Who can open this page', 'Anyone with the link');
    await dialog.getByRole('button', { name: 'Allow access by link' }).click();
    await expect(managementStatus(dialog)).toContainText('Done.');
    await dialog.getByRole('button', { name: 'Manage another change' }).click();
    await dialog.getByRole('button', { name: 'Create a sharing link…', exact: true }).click();
    await expect(dialog).toContainText('People with this link can read this page.');
    const captureCopy = async (phase: 'confirm' | 'verified') => {
      for (const width of [1440, 390]) {
        await page.setViewportSize({ width, height: 900 });
        for (const theme of ['light', 'dark']) {
          await page.evaluate((value) => {
            document.documentElement.dataset.theme = value;
          }, theme);
          await page.screenshot({
            path: testInfo.outputPath(`link-copy-${phase}-${width}-${theme}.png`),
            mask: [dialog.getByLabel('Share link', { exact: true })],
          });
        }
      }
      await page.setViewportSize({ width: 1280, height: 900 });
      await page.evaluate(() => {
        document.documentElement.dataset.theme = 'light';
      });
    };
    await captureCopy('confirm');
    await expect(dialog.getByLabel('Share link', { exact: true })).toHaveCount(0);
    await dialog.getByRole('button', { name: 'Create a sharing link', exact: true }).click();
    await expect(dialog.getByLabel('Share link', { exact: true })).toBeVisible();
    const shared = new URL(await dialog.getByLabel('Share link', { exact: true }).inputValue());
    expect(shared.origin).toBe(door.origin);
    expect(shared.pathname).toMatch(/^\/read\/[0-9a-f-]{36}$/);
    const capability = new URLSearchParams(shared.hash.slice(1));
    expect(capability.get('link')).toBe(shared.pathname.slice(6));
    expect(capability.get('page')).toBe(first.pageId);
    expect(capability.get('seed')).toMatch(/^[A-Za-z0-9_-]{43}$/);
    expect(shared.search).toBe('');
    await expect(dialog.getByLabel('Link seed')).toHaveCount(0);
    await expect(dialog.getByLabel('Link ID', { exact: true })).toHaveCount(0);
    const copiedReader = await openReaderLink(world, door, shared.href, 'copied-reader');
    await expect(copiedReader.page.frameLocator('iframe').locator('#quote')).toHaveText(
      'Management selection.',
    );
    expect(copiedReader.page.url()).toBe(`${shared.origin}${shared.pathname}`);
    await captureCopy('verified');
    const oldLink = shared.pathname.slice(6);
    await dialog.getByRole('button', { name: 'Manage another change' }).click();
    await dialog.getByRole('button', { name: 'Replace link…', exact: true }).click();
    await dialog.getByRole('button', { name: 'Replace link', exact: true }).click();
    await expect(managementStatus(dialog)).toContainText('Done.');
    const reset = new URL(await dialog.getByLabel('Share link', { exact: true }).inputValue());
    expect(reset.pathname.slice(6)).not.toBe(oldLink);
    expect(reset.origin).toBe(door.origin);
    await expect(
      copiedReader.page.getByRole('heading', { name: 'Access ended', level: 2 }),
    ).toBeVisible();
    await dialog.getByRole('button', { name: 'Manage another change' }).click();
    await choose(dialog, 'Who can open this page', 'Only me');
    await expect(dialog).toContainText('Existing links stop working on these pages');
    await dialog.getByRole('button', { name: 'Stop access through existing links' }).click();
    await expect(managementStatus(dialog)).toContainText('Done.');
    await dialog.getByRole('button', { name: 'Close Managed page', exact: true }).click();
    await expect(page.locator('iframe')).toBeVisible();
    await page.reload();
    await expect(await commentsAction(page)).toBeVisible();
    await page.keyboard.press('Escape');
    expect(recipient.received()).toHaveLength(0);
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      0,
    );

    dialog = await manage(page);
    await dialog.getByRole('button', { name: 'Archive and stop edits…', exact: true }).click();
    await dialog.getByRole('button', { name: 'Archive and stop edits', exact: true }).click();
    await expect(managementStatus(dialog)).toContainText('Done.');
    // Navigate explicitly: the archived page has no editing route.
    await dialog.getByRole('button', { name: 'Close Managed page', exact: true }).click();
    const mount = `${door.address}/x/colab/`;
    await openMountedList(page, mount, '/page/work/list');
    await expect(homeList(page)).toBeVisible();
    await page.getByRole('tab', { name: /^Archived/ }).click();
    const row = page.locator(`.page-list-table [role="row"][data-page-id="${first.pageId}"]`);
    await row.getByRole('button', { name: /^More for/ }).click();
    // The stage is a fact in the row menu (#7113).
    await expect(page.getByRole('menu').locator('.tmt-page-list-stage')).toHaveText('Archived');
    await page.getByRole('menuitem', { name: 'Manage…', exact: true }).click();
    dialog = page.locator('dialog.management-dialog');
    await expect(
      dialog.getByRole('button', { name: 'Archive and stop edits…', exact: true }),
    ).toBeDisabled();
    await dialog.getByRole('button', { name: 'Delete page…', exact: true }).click();
    await expect(dialog).toContainText('Copies already made cannot be taken back');
    await expectMountedManagementWrite(page, mount, () =>
      dialog.getByRole('button', { name: 'Delete page', exact: true }).click(),
    );
    await expect(managementStatus(dialog)).toContainText('Done.');
    await dialog.getByRole('button', { name: 'Close Managed page', exact: true }).click();
    await page.getByRole('tab', { name: /^All, \d+\+?$/ }).click();
    const remaining = page.locator(
      `.page-list-table [role="row"][data-page-id="${second.pageId}"]`,
    );
    await remaining.getByRole('button', { name: /^More for/ }).click();
    await page.getByRole('menuitem', { name: 'Manage…', exact: true }).click();
    dialog = page.locator('dialog.management-dialog');
    await expect(dialog.getByRole('button', { name: 'Delete page…', exact: true })).toBeVisible();
    await dialog.getByRole('button', { name: 'Delete page…', exact: true }).click();
    await expectMountedManagementWrite(page, mount, () =>
      dialog.getByRole('button', { name: 'Delete page', exact: true }).click(),
    );
    await expect(dialog.getByRole('alert')).toContainText(
      'Your machine accepted the deletion, but it is not confirmed yet',
    );
    await dialog.getByRole('button', { name: 'Check again' }).click();
    await expect(dialog.getByRole('alert')).toContainText(
      'Your machine accepted the deletion, but it is not confirmed yet',
    );
    const catalog = JSON.parse(run(world, world.binaries.colab, ['ls', '--archived', '--json']));
    expect(catalog.pages).toHaveLength(0);
    expect(recipient.received()).toHaveLength(0);
  });
});

// L6: browser intent is checked against the real owner's verified CLI projection.
test('history changes and epoch advance admit the same owner policy', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const device = await pairBrowser(world, 'history-policy-browser');
    const created = createPage(
      world,
      'History policy',
      '<p>Current baseline survives policy changes.</p>',
    );
    const page = await openPage(door, device, created);
    const detail = () =>
      JSON.parse(run(world, world.binaries.colab, ['show', created.pageId, '--json']));
    const dialog = await manage(page);
    expect(detail().page.history).toBe('shared');
    await choose(dialog, 'What people who join later see', 'Current page only');
    await dialog.getByRole('button', { name: 'Change history', exact: true }).click();
    await expect(managementStatus(dialog)).toContainText('Done.');
    expect(detail().page.history).toBe('current');
    const beforeCurrent = BigInt(detail().page.epoch);
    await dialog.getByRole('button', { name: 'Manage another change' }).click();
    await dialog.getByRole('button', { name: 'Start new history…', exact: true }).click();
    await dialog.getByRole('button', { name: 'Start new history' }).click();
    await expect(managementStatus(dialog)).toContainText('Done.');
    expect(BigInt(detail().page.epoch)).toBe(beforeCurrent + 1n);
    await dialog.getByRole('button', { name: 'Close History policy', exact: true }).click();
    await page.reload();
    await expect(
      page.frameLocator('iframe').getByText('Current baseline survives policy changes.'),
    ).toBeVisible();
    expect(world.coreCalls().filter((c) => c.operation === 'dispatch.create')).toHaveLength(0);
  });
});

test('a lost management reply permits only an explicit byte-identical retry of the original operation', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const device = await pairBrowser(world, 'management-retry-browser');
    const created = createPage(world, 'Frozen management retry', '<p>No agent work.</p>');
    const page = await openPage(door, device, created);
    const dialog = await manage(page);
    const before = JSON.parse(run(world, world.binaries.colab, ['show', created.pageId, '--json']));
    const bodies: string[] = [];
    let acknowledgment:
      | { operationId: string; membershipHead: { revision: string; statementHash: string } }
      | undefined;
    await device.context.route('**/api/management', async (route) => {
      bodies.push(route.request().postData()!);
      const response = await route.fetch(); // Commit at the real owner before losing the first reply.
      expect(response.status()).toBe(200);
      const result = await response.json();
      if (bodies.length === 1) {
        acknowledgment = result;
        await route.abort('failed');
      } else {
        expect(result).toEqual(acknowledgment);
        await route.fulfill({ response });
      }
    });
    await dialog.getByLabel('No expiry: links and grants keep working').check();
    await dialog.getByRole('button', { name: 'Set access expiry', exact: true }).click();
    await dialog.getByRole('button', { name: 'Set access expiry', exact: true }).click();
    await expect(dialog.getByRole('alert')).toContainText('Result unknown');
    expect(bodies).toHaveLength(1);
    const committed = JSON.parse(
      run(world, world.binaries.colab, ['show', created.pageId, '--json']),
    );
    expect(committed.page.retentionDays).toBeNull();
    expect(committed.membershipHead).toEqual(acknowledgment!.membershipHead);
    expect(BigInt(committed.membershipHead.revision)).toBe(
      BigInt(before.membershipHead.revision) + 1n,
    );
    await dialog.getByRole('button', { name: 'Retry this request' }).click();
    await expect(managementStatus(dialog)).toContainText('Done.');
    expect(bodies).toHaveLength(2);
    expect(bodies[1]).toBe(bodies[0]); // Includes original ID, signed framing, expiry and selected payload.
    expect(
      JSON.parse(run(world, world.binaries.colab, ['show', created.pageId, '--json']))
        .membershipHead,
    ).toEqual(committed.membershipHead);
    expect(world.coreCalls().filter((c) => c.operation === 'dispatch.create')).toHaveLength(0);
  });
});

test('a newly paired owner opens an archived block page on its first visit', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    world.linkExtensions();
    const cli = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const { pageId, path } = cli([
      'create',
      '--title',
      'Archived release plan',
      '--structured',
      '--no-open',
    ]);
    cli(['block', 'insert', pageId, '--type', 'paragraph', '--text', 'Keep the release notes.']);
    cli(['archive', pageId]);
    const owner = await pairBrowser(world, 'archived-first');
    const page = await owner.context.newPage();
    await page.goto(new URL(path, door.address).href);
    await expect(page.locator('.workspace h1')).toContainText('Archived release plan');
    await expect(page.getByText('Keep the release notes.', { exact: true })).toBeVisible();
    await expect(page.locator('.status')).toContainText('Archived · Read only');
    await expect(page.getByRole('button', { name: 'Selection mode', exact: true })).toHaveCount(0);
    await page.getByRole('button', { name: 'Restore page', exact: true }).click();
    await page
      .getByRole('dialog')
      .getByRole('button', { name: 'Restore page', exact: true })
      .click();
    await expect(page.getByRole('button', { name: 'Restore page', exact: true })).toHaveCount(0);
    await page.reload();
    await expect(page.getByText('Keep the release notes.', { exact: true })).toBeVisible();
    await expect(page.locator('.status')).not.toContainText('Archived');
  });
});

test('archive commit reopens paired tabs read-only while retaining unsent Chat drafts', async () => {
  const info = test.info();
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const recipient = await world.startAgent('archive-recipient');
    const device = await pairBrowser(world, 'archive-browser');
    const created = createPage(
      world,
      'Archived readable page',
      '<p id="quote">Still readable after archive.</p>',
    );
    const page = await openPage(door, device, created, watchLayout);
    await composeChat(page, recipient, 'Keep this unsent archive draft');
    const chat = page.getByTestId('chat-panel');
    const expected = '@archive-recipient Keep this unsent archive draft';
    const second = await openPage(door, device, created);
    const reader = await openPage(door, device, created, async (tab) => {
      await tab.setViewportSize({ width: 390, height: 844 });
      await watchLayout(tab);
    });
    await expect(
      reader.frameLocator('iframe').getByText('Still readable after archive.'),
    ).toBeVisible();
    await expect(reader.locator('.page-connection .status-label')).toHaveText('Live');
    // Commit through the actual management modal. The other tabs receive the sync invalidation.
    const dialog = await manage(second);
    await dialog.getByRole('button', { name: 'Archive and stop edits…', exact: true }).click();
    await Promise.all([layoutShift(reader), layoutShift(page)]);
    const top = () =>
      reader.locator('.canvas').evaluate((node) => node.getBoundingClientRect().top);
    const before = await top();
    await dialog.getByRole('button', { name: 'Archive and stop edits', exact: true }).click();
    await expect(managementStatus(dialog)).toContainText('Done.');
    await dialog.getByRole('button', { name: 'Close Archived readable page', exact: true }).click();
    for (const tab of [reader, page]) {
      await expect(tab.getByRole('button', { name: 'Restore page', exact: true })).toBeVisible();
      await expect(tab.locator('.page-meta-line')).toContainText('Updated');
      await expectStableLayout(tab, tab === reader ? 'reading' : 'composing');
    }
    expect(await top()).toBe(before);
    for (const tab of [page, second]) {
      await expect(tab.locator('.status')).toContainText('Archived · Read only');
      await expect(tab.getByRole('button', { name: 'Agents', exact: true })).toHaveCount(0);
      await expect(tab.getByRole('button', { name: 'Selection mode', exact: true })).toHaveCount(0);
      await expect(
        tab.frameLocator('iframe').getByText('Still readable after archive.'),
      ).toBeVisible();
    }
    await expect(chat.getByText('Unsent draft', { exact: true })).toBeVisible();
    await expect(chat.locator('.archive-unsent-draft pre')).toHaveText(expected);
    await expect(
      chat.getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true }),
    ).toHaveCount(0);
    await page.evaluate(() => {
      Object.defineProperty(navigator, 'clipboard', {
        configurable: true,
        value: {
          writeText: async (value: string) => {
            (window as any).archiveCopy = value;
          },
        },
      });
    });
    await chat.getByRole('button', { name: 'Copy', exact: true }).click();
    expect(await page.evaluate(() => (window as any).archiveCopy)).toBe(expected);
    for (const [width, theme] of [
      [1440, 'light'],
      [390, 'dark'],
    ] as const) {
      await page.setViewportSize({ width, height: 900 });
      await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
      await page.screenshot({ path: info.outputPath(`archived-draft-${width}-${theme}.png`) });
    }
    await page
      .locator('.tmt-side-panel[aria-label="Page panel"]')
      .getByRole('button', { name: 'Close (Esc)', exact: true })
      .click();
    for (const [width, theme] of [
      [1440, 'light'],
      [390, 'dark'],
    ] as const) {
      await page.setViewportSize({ width, height: 900 });
      await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
      await expect(page.locator('.status')).toContainText('Archived · Read only');
      await page.screenshot({ path: info.outputPath(`archived-page-${width}-${theme}.png`) });
    }
    await (await pageAction(second, 'Source')).click();
    await expect(second.getByRole('textbox', { name: 'Page source' })).toHaveAttribute(
      'readonly',
      '',
    );
    await expect(second.getByRole('button', { name: 'Save', exact: true })).toHaveCount(0);
    expect(recipient.received()).toHaveLength(0);
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      0,
    );
    await second.reload();
    await expect(second.locator('.status')).toContainText('Archived · Read only');
  });
});

test('sidebar shortcuts reorder and delete survive a real served-page reload', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const device = await pairBrowser(world, 'shortcut-sidebar');
    const created = createPage(world, 'Shortcut source', '<p>Shortcut source.</p>');
    const page = await openPage(door, device, created);
    await page.setViewportSize({ width: 1440, height: 900 });
    await openMountedList(page, `${door.address}/x/colab/`, '/page/work/list');
    await expect(homeList(page)).toBeVisible();
    // The owner's real list carries no sample-preview notice (#6636).
    await expect(
      page.getByText('This preview uses local sample pages.', { exact: false }),
    ).toHaveCount(0);
    // Colab's own pages sit in the menu the pill opens (#7026); its rows read while it is closed.
    const rail = page.locator('nav.tmt-ui-rail');
    const list = workTabs(page).getByRole('link', { name: /^All pages [1-9]\d*$/ });
    for (const name of ['First shortcut', 'Second shortcut']) {
      await page.getByRole('button', { name: 'Save as shortcut', exact: true }).click();
      const save = page.getByRole('dialog', { name: 'Save as shortcut', exact: true });
      await save.getByRole('textbox', { name: 'Name', exact: true }).fill(name);
      await save.getByRole('button', { name: 'Save', exact: true }).click();
      await expect(save).not.toBeVisible();
      await expect(list).toBeVisible();
      await backToPageList(page);
      await expect(homeList(page)).toBeVisible();
      await expect(list).toHaveAttribute('aria-current', 'page');
    }
    const labels = rail.locator('a[data-id^="shortcut:"] .tmt-ui-module-menu-label');
    await openShellMenu(page);
    await expect(labels).toHaveText(['First shortcut', 'Second shortcut']);
    // Rail rows are navigation only; the shared Manage list owns moves and deletes.
    const manage = async () => {
      await openShellMenu(page);
      await rail.getByRole('button', { name: 'Manage', exact: true }).click();
      return page.getByRole('dialog', { name: 'Manage shortcuts', exact: true });
    };
    let dialog = await manage();
    await dialog.getByRole('button', { name: 'Second shortcut', exact: true }).press('Alt+ArrowUp');
    await expect(dialog.locator('.tmt-ui-manage-list > li').first()).toContainText(
      'Second shortcut',
    );
    await dialog.getByRole('button', { name: 'Close Manage shortcuts', exact: true }).click();
    await expect(labels).toHaveText(['Second shortcut', 'First shortcut']);
    await page.reload();
    await expect(labels).toHaveText(['Second shortcut', 'First shortcut']);
    dialog = await manage();
    await dialog.getByRole('button', { name: 'Delete First shortcut', exact: true }).click();
    await expect(dialog.getByRole('button', { name: 'First shortcut', exact: true })).toHaveCount(
      0,
    );
    await dialog.getByRole('button', { name: 'Close Manage shortcuts', exact: true }).click();
    await expect(labels).toHaveText(['Second shortcut']);
    await page.reload();
    await expect(labels).toHaveText(['Second shortcut']);
  });
});

test('a page-list Pin is confirmed by the real owner and survives a reload', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const device = await pairBrowser(world, 'page-list-pin');
    const created = createPage(world, 'Pin target', '<p>Pin target.</p>');
    const page = await openPage(door, device, created);
    await page.setViewportSize({ width: 1440, height: 900 });
    const mount = `${door.address}/x/colab/`;
    await openMountedList(page, mount, '/page/work/list');
    await expect(homeList(page)).toBeVisible();
    const row = page.getByRole('row').filter({ hasText: 'Pin target' });
    await row.hover();
    await expectMountedManagementWrite(page, mount, () =>
      row.getByRole('button', { name: /^Pin Pin target/ }).click(),
    );
    await expect(page.getByText('Pinned “Pin target”.')).toBeVisible();
    await expect(page.getByText(/The result is unknown/)).toHaveCount(0);
    await expect(page.getByRole('list', { name: 'Pinned pages' })).toContainText('Pin target');
    await page.reload();
    await expect(page.getByRole('list', { name: 'Pinned pages' })).toContainText('Pin target');
  });
});
