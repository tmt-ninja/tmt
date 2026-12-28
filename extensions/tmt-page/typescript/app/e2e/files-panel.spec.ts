import { pageAction } from '../test/page-actions.js';
import { readFileSync } from 'node:fs';
import { expect, test, type Page } from '@playwright/test';
import { text } from '../src/strings.js';
import { finishRead, holdRead } from '../test/attachment-page.js';

const fixture = '/test/ask-page-browser.tsx';
// A 1x1 PNG: a real raster the parent may preview.
const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg==',
  'base64',
);
const note = (name: string) => ({
  name,
  mimeType: 'text/plain',
  buffer: Buffer.from(`bytes of ${name}`),
});

async function mount(page: Page) {
  await page.goto('/');
  await page.evaluate(async ({ fixture }) => (await import(fixture)).mount({ attachments: true }), {
    fixture,
  });
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
}
const actions = async (page: Page): Promise<string[]> =>
  page.evaluate(async (path) => (await import(path)).proof().actions, fixture);
async function openFiles(page: Page) {
  const host = page.locator('#ask-page-fixture');
  const toggle = await pageAction(host, 'Files');
  await toggle.click();
  return page.getByTestId('files-panel');
}
async function attach(panel: ReturnType<Page['getByTestId']>, page: Page, files: unknown[]) {
  const chooser = page.waitForEvent('filechooser');
  await panel.getByLabel(text.filesChoose, { exact: true }).click();
  await (await chooser).setFiles(files as never);
}
const add = (panel: ReturnType<Page['getByTestId']>) =>
  panel.getByRole('button', { name: text.filesAdd, exact: true });

for (const width of [390, 1440])
  for (const action of ['first', 'last', 'dismiss'] as const)
    test(`Files keeps Escape after ${action} staged control at ${width} (#8458)`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 844 });
      await mount(page);
      const panel = await openFiles(page);
      const dismiss = action === 'dismiss';
      await attach(
        panel,
        page,
        dismiss
          ? [{ ...note('empty.txt'), buffer: Buffer.alloc(0) }]
          : action === 'first'
            ? [note('one.txt'), note('two.txt')]
            : [note('one.txt')],
      );
      const button = panel.getByRole('button', {
        name: dismiss ? text.attachDismiss : 'Remove staged file one.txt',
        exact: true,
      });
      await button.press('Enter');
      await expect(button).toHaveCount(0);
      await expect(panel.getByTestId('attachment-chip')).toHaveCount(action === 'first' ? 1 : 0);
      await expect(panel.getByTestId('attachment-notice')).toHaveCount(0);
      await expect(panel.getByRole('heading', { name: text.filesChooseTitle })).toBeFocused();
      await page.keyboard.press('Escape');
      await expect(panel).toBeHidden();
      expect(await actions(page)).toEqual([]);
    });

for (const activation of ['click', 'Enter'] as const)
  test(`Files keeps Escape after Add to page by ${activation} (#8458)`, async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await mount(page);
    const panel = await openFiles(page);
    await attach(panel, page, ['one.txt', 'two.txt', 'three.txt'].map(note));
    const button = add(panel);
    if (activation === 'click') await button.click();
    else await button.press('Enter');
    await expect(panel.getByTestId('file-row')).toHaveCount(3);
    await expect(button).toHaveCount(0);
    await expect(panel.getByRole('heading', { name: text.filesChooseTitle })).toBeFocused();
    await page.keyboard.press('Escape');
    await expect(panel).toBeHidden();
  });

test('Files is a peer panel: empty for a writer, then rows with a count after Add to page', async ({
  page,
}) => {
  await mount(page);
  const toggle = await pageAction(page.locator('#ask-page-fixture'), 'Files');
  await expect(toggle).toHaveAccessibleName('Files 0');
  const panel = await openFiles(page);
  await expect(panel.getByText(text.filesEmpty)).toBeVisible();
  await attach(panel, page, [
    note('notes.txt'),
    { name: 'shot.png', mimeType: 'image/png', buffer: PNG },
  ]);
  const chips = panel.getByTestId('attachment-chip');
  await expect(chips).toHaveCount(2);
  await expect(chips.first()).toContainText(text.filesReady);
  // Choosing stored nothing and wrote nothing into the page.
  expect(await actions(page)).toEqual([]);
  await add(panel).click();
  const rows = panel.getByTestId('file-row');
  await expect(rows).toHaveCount(2);
  await expect(chips).toHaveCount(0);
  expect(await actions(page)).toEqual([
    'attach:upload:notes.txt',
    'attach:upload:shot.png',
    'files:add:notes.txt,shot.png',
  ]);
  // Bytes open only on click.
  expect((await actions(page)).filter((a) => a.startsWith('attach:open'))).toEqual([]);
  expect(await rows.nth(0).locator('button').allTextContents()).toEqual([
    text.attachmentDownload,
    text.attachRemove,
  ]);
  const png = rows.nth(1);
  await png.getByRole('button', { name: text.attachmentPreview }).click();
  const image = page.locator('.tmt-block-image-viewer img');
  await expect(image).toHaveAttribute('src', /^data:image\/png;base64,/);
  await page
    .locator('.tmt-block-image-viewer')
    .getByRole('button', { name: 'Close', exact: true })
    .click();
  await expect(image).toHaveCount(0);
  const download = page.waitForEvent('download');
  await rows.nth(0).getByRole('button', { name: text.attachmentDownload }).click();
  const saved = await download;
  expect(saved.suggestedFilename()).toBe('notes.txt');
  expect((await import('node:fs')).readFileSync((await saved.path())!).toString()).toBe(
    'bytes of notes.txt',
  );
  expect(await actions(page)).toContain('attach:open:notes.txt:document');
  // The Files entry is in More (#4116); opening it closes the panel.
  await expect(await pageAction(page.locator('#ask-page-fixture'), 'Files')).toHaveAccessibleName(
    'Files 2',
  );
});

test('a file sealed under an earlier epoch says it is being secured and stays available', async ({
  page,
}) => {
  await mount(page);
  const panel = await openFiles(page);
  const names = ['notes.txt', 'plan.txt'];
  await attach(panel, page, names.map(note));
  await add(panel).click();
  const rows = panel.getByTestId('file-row');
  await expect(rows).toHaveCount(names.length);
  for (const [index, name] of names.entries()) {
    await expect(rows.nth(index)).toContainText(name);
    await expect(rows.nth(index)).not.toContainText(text.filesResealing);
  }
  // The page's epoch advances: each file stays listed and downloadable, and says so itself.
  await page.evaluate(async (path) => (await import(path)).rotateEpoch(), fixture);
  await expect(rows).toHaveCount(names.length);
  // One label per file: the rows below would accept a second one.
  await expect(panel.getByText(text.filesResealing)).toHaveCount(names.length);
  for (const [index, name] of names.entries()) {
    await expect(rows.nth(index)).toContainText(name);
    await expect(rows.nth(index)).toContainText(text.filesResealing);
    await expect(
      rows.nth(index).getByRole('button', { name: text.attachmentDownload }),
    ).toBeEnabled();
  }
  // Each one still saves its own bytes under its own name, not only the first.
  for (const [index, name] of names.entries()) {
    const download = page.waitForEvent('download');
    await rows.nth(index).getByRole('button', { name: text.attachmentDownload }).click();
    const saved = await download;
    expect(saved.suggestedFilename()).toBe(name);
    expect(readFileSync((await saved.path())!).toString()).toBe(`bytes of ${name}`);
  }
});
test('removing a file drops its row and the count; the last removal restores the empty state', async ({
  page,
}) => {
  await mount(page);
  const panel = await openFiles(page);
  await attach(panel, page, [note('one.txt')]);
  await add(panel).click();
  await expect(panel.getByTestId('file-row')).toHaveCount(1);
  await panel.getByRole('button', { name: text.attachRemove }).click();
  await page.getByRole('button', { name: text.filesRemoveConfirm, exact: true }).click();
  await expect(panel.getByTestId('file-row')).toHaveCount(0);
  await expect(panel.getByText(text.filesEmpty)).toBeVisible();
  expect(await actions(page)).toContain('files:remove:1');
});

test('a page that changed while uploading asks to add again; a failed save keeps the chip', async ({
  page,
}) => {
  await mount(page);
  const panel = await openFiles(page);
  await attach(panel, page, [note('stale.txt')]);
  await add(panel).click();
  await expect(
    panel.getByRole('status').filter({ hasText: text.filesBlocked.stale }),
  ).toBeVisible();
  const chip = panel.getByTestId('attachment-chip');
  await expect(chip).toContainText(text.filesAgainPageChanged);
  await add(panel).click();
  await expect(panel.getByTestId('file-row')).toHaveCount(1);
  await expect(chip).toHaveCount(0);

  await attach(panel, page, [note('unsaved.txt')]);
  await add(panel).click();
  await expect(panel.getByRole('status').filter({ hasText: text.filesBlocked.save })).toBeVisible();
  await expect(chip).toHaveCount(1);
  await add(panel).click();
  await expect(panel.getByTestId('file-row')).toHaveCount(2);
});

test('a same-page owner replacement keeps the picked chip and Add uploads through the new owner', async ({
  page,
}) => {
  await mount(page);
  const panel = await openFiles(page);
  await attach(panel, page, [note('kept.txt')]);
  const chip = panel.getByTestId('attachment-chip');
  await expect(chip).toHaveCount(1);
  await page.evaluate(async (path) => (await import(path)).replaceFilesOwner(), fixture);
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
  await expect(chip).toHaveCount(1);
  await add(panel).click();
  await expect(panel.getByTestId('file-row')).toHaveCount(1);
  await expect(chip).toHaveCount(0);
  const log = await actions(page);
  expect(log).toContain('files-b:target');
  expect(log.filter((entry) => entry.endsWith('upload:kept.txt'))).toEqual([
    'files-b:upload:kept.txt',
    'attach:upload:kept.txt',
  ]);
  expect(log).toContain('files:add:kept.txt');
});

test('an epoch or admission change disposes shown previews and failures, and a later read starts clean', async ({
  page,
}) => {
  await mount(page);
  const panel = await openFiles(page);
  await attach(panel, page, [
    { name: 'shot.png', mimeType: 'image/png', buffer: PNG },
    note('missing.txt'),
  ]);
  await add(panel).click();
  const rows = panel.getByTestId('file-row');
  await expect(rows).toHaveCount(2);
  await rows.nth(0).getByRole('button', { name: text.attachmentPreview }).click();
  await expect(page.locator('.tmt-block-image-viewer img')).toBeVisible();
  await page
    .locator('.tmt-block-image-viewer')
    .getByRole('button', { name: 'Close', exact: true })
    .click();
  await rows.nth(1).getByRole('button', { name: text.attachmentDownload }).click();
  await expect(rows.nth(1).getByRole('alert')).toHaveText(text.attachmentReason.unavailable);

  await page.evaluate(async (path) => (await import(path)).advanceDisclosure(), fixture);
  await expect(page.locator('.tmt-block-image-viewer')).toHaveCount(0);
  await expect(rows.nth(1).getByRole('alert')).toHaveCount(0);
  // The preview is only a click away again, read afresh under the new disclosure.
  const opens = (await actions(page)).filter((a) => a.startsWith('attach:open')).length;
  await rows.nth(0).getByRole('button', { name: text.attachmentPreview }).click();
  await expect(page.locator('.tmt-block-image-viewer img')).toBeVisible();
  expect((await actions(page)).filter((a) => a.startsWith('attach:open')).length).toBe(opens + 1);
});

test('a read that finishes after the disclosure changed drops bytes and shows retry', async ({
  page,
}) => {
  await mount(page);
  const panel = await openFiles(page);
  await attach(panel, page, [{ name: 'slow.png', mimeType: 'image/png', buffer: PNG }]);
  await add(panel).click();
  const row = panel.getByTestId('file-row');
  await row.getByRole('button', { name: text.attachmentPreview }).click();
  await expect
    .poll(async () => (await actions(page)).includes('attach:open:slow.png:document'))
    .toBe(true);
  await page.evaluate(async (path) => (await import(path)).advanceDisclosure(), fixture);
  await page.evaluate(async (path) => (await import(path)).releaseOpen(), fixture);
  await expect(page.getByRole('dialog').getByRole('alert')).toHaveText(
    text.attachmentReason.changed,
  );
  await page
    .locator('.tmt-block-image-viewer')
    .getByRole('button', { name: 'Close', exact: true })
    .click();
  await expect(row.getByRole('button', { name: text.attachmentPreview })).toBeEnabled();
  await expect(page.locator('.tmt-block-image-viewer')).toHaveCount(0);
  await expect(row.getByRole('alert')).toHaveText(text.attachmentReason.changed);
});

test('a slow Preview keeps its label, fences the row without greying it and shows one mark after 400 ms', async ({
  page,
}) => {
  const start = new Date('2026-10-20T00:00:00Z');
  await page.clock.install({ time: start });
  await mount(page);
  const panel = await openFiles(page);
  await attach(panel, page, [{ name: 'slow.png', mimeType: 'image/png', buffer: PNG }]);
  await add(panel).click();
  const row = panel.getByTestId('file-row');
  await expect(row).toHaveCount(1);
  await page.clock.pauseAt(new Date(start.getTime() + 60_000));
  const preview = row.getByRole('button', {
    name: text.attachmentPreview,
    exact: true,
    includeHidden: true,
  });
  const download = row.getByRole('button', {
    name: text.attachmentDownload,
    exact: true,
    includeHidden: true,
  });
  const remove = row.getByRole('button', {
    name: text.attachRemove,
    exact: true,
    includeHidden: true,
  });
  const marks = row.locator('.tmt-ui-action-mark[data-busy="true"] .tmt-ui-busy-mark');
  await preview.click();
  await expect
    .poll(async () => (await actions(page)).includes('attach:open:slow.png:document'))
    .toBe(true);
  for (const action of [preview, download, remove]) {
    await expect(action).toHaveAttribute('aria-busy', 'true');
    expect(await action.evaluate((node) => (node as HTMLButtonElement).disabled)).toBe(false);
  }
  await expect(row.getByText(text.attachmentOpening)).toHaveCount(0);
  await page.clock.runFor(399);
  await expect(marks).toHaveCount(0);
  await page.clock.runFor(1);
  await expect(marks).toHaveCount(1);
  await expect(preview.locator('.tmt-ui-action-mark .tmt-ui-busy-mark')).toHaveCount(1);
  await page.evaluate(async (path) => (await import(path)).releaseOpen(), fixture);
  await expect(page.locator('.tmt-block-image-viewer img')).toBeVisible();
  await page.clock.runFor(1000);
  await expect(marks).toHaveCount(0);
});

test('removing the last page file during a read preserves visible retry feedback', async ({
  page,
}) => {
  await mount(page);
  const panel = await openFiles(page);
  await attach(panel, page, [{ name: 'slow.png', mimeType: 'image/png', buffer: PNG }]);
  await add(panel).click();
  await panel.getByTestId('file-row').getByRole('button', { name: text.attachmentPreview }).click();
  await expect
    .poll(async () => (await actions(page)).includes('attach:open:slow.png:document'))
    .toBe(true);
  await page.evaluate(async (path) => (await import(path)).removePageFiles(), fixture);
  await page.evaluate(async (path) => (await import(path)).releaseOpen(), fixture);
  await expect(page.getByRole('dialog').getByRole('alert')).toHaveText(
    text.attachmentReason.changed,
  );
  await page
    .locator('.tmt-block-image-viewer')
    .getByRole('button', { name: 'Close', exact: true })
    .click();
  await expect(panel.getByTestId('file-row')).toHaveCount(0);
  await expect(panel.getByRole('alert')).toHaveText(text.attachmentReason.changed);
  await expect(page.locator('.tmt-block-image-viewer')).toHaveCount(0);
  expect((await actions(page)).filter((a) => a.startsWith('attach:open'))).toEqual([
    'attach:open:slow.png:document',
  ]);
});

test('a file that cannot open says why: access ended, no longer on the page, changed, or unavailable', async ({
  page,
}) => {
  await mount(page);
  const panel = await openFiles(page);
  await attach(panel, page, [
    note('denied.txt'),
    note('not-found.txt'),
    note('changed.txt'),
    note('missing.txt'),
  ]);
  await add(panel).click();
  const rows = panel.getByTestId('file-row');
  await expect(rows).toHaveCount(4);
  const reasons = [
    text.attachmentReason.denied,
    text.attachmentReason['not-found'],
    text.attachmentReason.changed,
    text.attachmentReason.unavailable,
  ];
  for (const [index, reason] of reasons.entries()) {
    await rows.nth(index).getByRole('button', { name: text.attachmentDownload }).click();
    await expect(rows.nth(index).getByRole('alert')).toHaveText(reason);
  }
});

const reader = '/test/reader-files-browser.tsx';
async function mountReader(page: Page, files: boolean) {
  await page.goto('/');
  await page.evaluate(async ({ reader, files }) => (await import(reader)).mount(files), {
    reader,
    files,
  });
}

test('a reader link lists files read-only and only when the page has files', async ({ page }) => {
  await mountReader(page, false);
  await expect(
    page
      .locator('#reader-files-fixture')
      .getByRole('heading', { name: 'Release notes', exact: true }),
  ).toBeVisible();
  await page.getByRole('button', { name: 'More', exact: true }).click();
  await expect(page.getByRole('menuitem', { name: /^Files(?: \d+)?$/ })).toHaveCount(0);
  await expect(page.getByRole('group', { name: 'Content', exact: true })).toHaveCount(0);
  await expect(page.getByRole('group', { name: 'Page', exact: true })).toBeVisible();
  await page.keyboard.press('Escape');
  await mountReader(page, true);
  const toggle = await pageAction(page, 'Files');
  await expect(toggle).toHaveAccessibleName(`${text.files} 3`);
  await toggle.click();
  const rows = page.getByTestId('file-row');
  await expect(rows).toHaveCount(3);
  // Read-only: no Remove and no attach control anywhere in the panel.
  await expect(page.getByRole('button', { name: text.attachRemove })).toHaveCount(0);
  await expect(page.getByRole('button', { name: text.attachFiles })).toHaveCount(0);
  expect(await rows.nth(0).locator('button').allTextContents()).toEqual([text.attachmentDownload]);
  await rows.nth(1).getByRole('button', { name: text.attachmentPreview }).click();
  await expect(page.locator('.tmt-block-image-viewer img')).toHaveAttribute(
    'src',
    /^data:image\/png;base64,/,
  );
  await page
    .locator('.tmt-block-image-viewer')
    .getByRole('button', { name: 'Close', exact: true })
    .click();
  const download = page.waitForEvent('download');
  await rows.nth(0).getByRole('button', { name: text.attachmentDownload }).click();
  expect((await download).suggestedFilename()).toBe('report.txt');
  await rows.nth(2).getByRole('button', { name: text.attachmentDownload }).click();
  await expect(rows.nth(2).getByRole('alert')).toHaveText(text.attachmentReason.unavailable);
  expect(await page.evaluate(async (reader) => (await import(reader)).opens(), reader)).toEqual([
    'document:shot.png',
    'document:report.txt',
    'document:gone.bin',
  ]);
});

const captures = process.env.COLAB_1855_CAPTURE_DIR;
/** A 160x90 two-tone PNG, large enough to show in a review capture. */
async function swatch() {
  const { deflateSync } = await import('node:zlib');
  const width = 160,
    height = 90;
  const raw = Buffer.alloc((width * 3 + 1) * height);
  for (let y = 0; y < height; y++)
    for (let x = 0; x < width; x++) {
      const at = y * (width * 3 + 1) + 1 + x * 3;
      raw[at] = x < 80 ? 70 : 190;
      raw[at + 1] = 120;
      raw[at + 2] = y < 45 ? 200 : 90;
    }
  const crcTable = Array.from({ length: 256 }, (_, n) => {
    let c = n;
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    return c >>> 0;
  });
  const crc = (buffer: Buffer) => {
    let c = 0xffffffff;
    for (const byte of buffer) c = crcTable[(c ^ byte) & 0xff]! ^ (c >>> 8);
    return (c ^ 0xffffffff) >>> 0;
  };
  const chunk = (type: string, data: Buffer) => {
    const body = Buffer.concat([Buffer.from(type), data]);
    const out = Buffer.alloc(body.length + 8);
    out.writeUInt32BE(data.length, 0);
    body.copy(out, 4);
    out.writeUInt32BE(crc(body), body.length + 4);
    return out;
  };
  const header = Buffer.alloc(13);
  header.writeUInt32BE(width, 0);
  header.writeUInt32BE(height, 4);
  header.set([8, 2, 0, 0, 0], 8);
  return Buffer.concat([
    Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]),
    chunk('IHDR', header),
    chunk('IDAT', deflateSync(raw)),
    chunk('IEND', Buffer.alloc(0)),
  ]);
}
for (const width of [1440, 390])
  for (const scheme of ['light', 'dark'] as const)
    test(`captures the Files panel states at ${width} ${scheme}`, async ({ page }) => {
      test.skip(!captures, 'Set COLAB_1855_CAPTURE_DIR to write UX review captures.');
      await page.emulateMedia({ colorScheme: scheme });
      await page.setViewportSize({ width, height: 900 });
      const shot = (name: string) =>
        page.screenshot({ path: `${captures}/1855-${name}-${width}-${scheme}.png` });
      await mount(page);
      const panel = await openFiles(page);
      await shot('empty');
      await attach(panel, page, [
        note('notes.txt'),
        { name: 'shot.png', mimeType: 'image/png', buffer: await swatch() },
        note('refuse.bin'),
      ]);
      await shot('chips-ready');
      await add(panel).click();
      await expect(panel.getByTestId('attachment-chip').nth(2)).toHaveAttribute(
        'data-state',
        'refused',
      );
      await shot('chip-refused');
      await panel
        .getByRole('button', { name: 'Remove staged file refuse.bin', exact: true })
        .click();
      await add(panel).click();
      const rows = panel.getByTestId('file-row');
      await expect(rows).toHaveCount(2);
      await shot('several');
      await rows.nth(1).getByRole('button', { name: text.attachmentPreview }).click();
      await expect(page.locator('.tmt-block-image-viewer img')).toBeVisible();
      await shot('preview');
      await mountReader(page, true);
      await (await pageAction(page, 'Files')).click();
      await expect(page.getByTestId('file-row')).toHaveCount(3);
      await shot('reader');
    });

test('the Export panel lists every attachment with its outcome and saves an included one under its own name', async ({
  page,
}) => {
  await page.goto('/');
  await page.evaluate(
    async ({ fixture }) => (await import(fixture)).mount({ exportAttachments: true }),
    { fixture },
  );
  const host = page.locator('#ask-page-fixture');
  await expect(host.locator('.status')).toContainText('Live');
  await (await pageAction(host, 'Export page')).click();
  // The drawer is portaled out of the host.
  const panel = page.getByRole('region', { name: 'Export page' });
  const list = panel.getByRole('region', { name: text.exportAttachments });
  await expect(list.getByRole('listitem')).toHaveCount(4);
  // An included file offers a download; every other outcome says why and offers none.
  const row = (name: string) => list.getByRole('listitem').filter({ hasText: name });
  await expect(
    row('note.txt').getByRole('button', { name: text.attachmentDownload }),
  ).toBeEnabled();
  await expect(list.getByRole('button')).toHaveCount(1);
  await expect(list).toContainText(text.exportAttachmentState.missing);
  await expect(list).toContainText(text.exportAttachmentState.denied);
  await expect(list).toContainText(text.exportAttachmentState['too-large']);
  const download = row('note.txt').getByRole('button', { name: text.attachmentDownload });
  await download.evaluate((node: HTMLButtonElement) => node.click());
  await expect(panel.getByRole('status')).toHaveText(text.exportReady);
  await download.focus();
  const pending = page.waitForEvent('download');
  await download.press('Enter');
  const received = await pending;
  expect(received.suggestedFilename()).toBe('note.txt');
  await expect(row('note.txt').getByRole('button')).toHaveText(text.exportAttachmentRequested);
  expect(readFileSync((await received.path())!).toString()).toBe('exported note');
  // Requesting the other files completes the copy: the included attachment counts too.
  await expect(panel.getByRole('status')).toContainText(text.exportPartial);
  for (const name of ['page.html', 'conversations.json', 'conversations.md', 'manifest.json']) {
    const next = page.waitForEvent('download');
    await panel.getByRole('button', { name: `Download ${name}`, exact: true }).click();
    await next;
  }
  await expect(panel.getByRole('status')).toContainText(text.exportRequested);
});

for (const width of [390, 1440])
  for (const theme of ['light', 'dark'] as const)
    test(`reader More groups only admitted actions ${width} ${theme}`, async ({ page }, info) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      await page.addInitScript((value) => {
        document.documentElement.dataset.theme = value;
      }, theme);
      await mountReader(page, true);
      await page.getByRole('button', { name: 'More', exact: true }).click();
      const menu = page.getByRole('menu', { name: 'More', exact: true });
      await expect(menu.getByRole('group', { name: 'Content', exact: true })).toBeVisible();
      await expect(menu.getByRole('group', { name: 'Page', exact: true })).toBeVisible();
      await expect(menu.getByRole('group', { name: 'Share', exact: true })).toHaveCount(0);
      await expect(menu.getByRole('group', { name: 'Organize', exact: true })).toHaveCount(0);
      await expect(menu.getByRole('menuitem', { name: 'Files 3', exact: true })).toBeVisible();
      await page.screenshot({ path: info.outputPath('reader-more.png') });
    });

test('Add to page waits for a file that is still being read, which can be taken away', async ({
  page,
}) => {
  await mount(page);
  const panel = await openFiles(page);
  await holdRead(page, 'late.txt');
  const uploads = async () => (await actions(page)).filter((a) => a.startsWith('attach:upload'));
  await attach(panel, page, [note('one.txt'), note('late.txt')]);
  const chips = panel.getByTestId('attachment-chip');
  await expect(chips).toHaveCount(2);
  await add(panel).click();
  await expect(chips.nth(1)).toContainText('Reading…');
  expect(await uploads()).toEqual([]);
  await panel.getByRole('button', { name: 'Remove staged file late.txt' }).click();
  await expect(panel.getByText(text.filesBlocked.unread)).toBeVisible();
  await expect(chips).toHaveCount(1);
  expect(await uploads()).toEqual([]);
  await attach(panel, page, [note('late.txt')]);
  await add(panel).click();
  await finishRead(page);
  await expect.poll(uploads).toEqual(['attach:upload:one.txt', 'attach:upload:late.txt']);
  await expect(chips).toHaveCount(0);
});
