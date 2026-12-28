import { receivesCenterHit } from '../test/layer-order.js';
import { moreAction } from '../test/page-actions.js';
import { expect, test } from '@playwright/test';
import {
  mount,
  openChat,
  attach,
  send,
  actions,
  PNG,
  holdRead,
  finishRead,
} from '../test/attachment-page.js';
import { reviewScreenshot } from './captures.js';
const captures = process.env.COLAB_2554_COMPOSER_CAPTURE_DIR;
for (const surface of ['chat', 'thread'] as const)
  for (const width of [1440, 390])
    for (const scheme of ['light', 'dark'] as const)
      test(`pending attachments share the input edge without editing or sending ${surface} ${width} ${scheme}`, async ({
        page,
      }) => {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: scheme });
        const bytes = Buffer.from(
          await page.evaluate(() => {
            const canvas = document.createElement('canvas');
            canvas.width = 600;
            canvas.height = 360;
            const c = canvas.getContext('2d')!;
            const gradient = c.createLinearGradient(0, 0, 600, 360);
            gradient.addColorStop(0, '#4387a7');
            gradient.addColorStop(1, '#a3be8c');
            c.fillStyle = gradient;
            c.fillRect(0, 0, 600, 360);
            return canvas.toDataURL('image/png').split(',')[1];
          }),
          'base64',
        );
        const raster = (name: string) => ({ name, mimeType: 'image/png', buffer: bytes });
        await mount(page);
        const { panel, input } = await (async () => {
          if (surface === 'chat') return openChat(page);
          const quote = page.frameLocator('#ask-page-fixture iframe').locator('#selected');
          await quote.evaluate((node) => {
            const selection = getSelection()!;
            const range = document.createRange();
            range.selectNodeContents(node);
            selection.removeAllRanges();
            selection.addRange(range);
          });
          await page.getByTestId('selection-ask').click();
          return {
            panel: page.locator('.comment-thread'),
            input: page.getByRole('combobox', { name: 'Message', exact: true }),
          };
        })();
        await input.fill('A posted image at the message edge.');
        await attach(page, [raster('posted.png')]);
        await send(page).click();
        await expect(panel.locator('.attachment-thumbnail img')).toBeVisible();
        await input.fill('Pending images follow this input text.');
        const editor = await input.elementHandle();
        const before = await actions(page);
        await attach(page, [
          raster('pending-a.png'),
          raster('pending-b.png'),
          {
            name: 'notes-with-a-long-filename.txt',
            mimeType: 'text/plain',
            buffer: Buffer.from('Notes'),
          },
        ]);
        const row = panel.locator('.attachment-pending-row');
        const chips = panel.getByTestId('attachment-chip');
        await expect(chips).toHaveCount(3);
        await expect(row.locator('img')).toHaveCount(2);
        await expect(row.locator('img').first()).toHaveAttribute('src', /^data:image\/png;base64,/);
        await expect(input).toHaveText('Pending images follow this input text.', {
          useInnerText: true,
        });
        expect(await input.evaluate((node, original) => node === original, editor)).toBe(true);
        expect(await actions(page)).toEqual(before);
        const geometry = await row.evaluate((row) => {
          // Chat's field and a sent thread's are the shared chat composer's frame, with Send in its
          // actions row (#7026, #7415).
          const chat = !!row.closest('.tmt-chat-composer');
          const shell = row.closest(chat ? '.tmt-chat-composer-field' : '.rich-input-surface')!;
          const input = shell.querySelector('.rich-input-field')!;
          const send = chat
            ? shell.querySelector('.tmt-chat-composer-send')!
            : row.closest('.annotation-compose')!.querySelector('[data-variant="primary"]')!;
          const frame = getComputedStyle(shell);
          const body = input.querySelector('p')!.getBoundingClientRect();
          const attachment = row.firstElementChild!.getBoundingClientRect();
          const image = row.querySelector('img')!.getBoundingClientRect();
          const file = row.querySelector('[data-kind="file"]')!.getBoundingClientRect();
          const turn = document.querySelector('.conversation-turn')!;
          return {
            outsideText: !input.contains(row),
            left: Math.abs(body.left - attachment.left),
            tile: [attachment.width, attachment.height],
            imageWidth: image.width,
            imageHeight: image.height,
            fileHeight: file.height,
            postedLeft: Math.abs(
              turn.querySelector('.comment-body')!.getBoundingClientRect().left -
                turn.querySelector('.attachment-thumbnail')!.getBoundingClientRect().left,
            ),
            rightToSend: Math.abs(
              shell.getBoundingClientRect().right - send.getBoundingClientRect().right,
            ),
            // The new thread's card holds Send 6px in from its toolbar's 1px edge; the shared
            // composer's frame holds it on its padding.
            sendInset: chat
              ? parseFloat(frame.paddingRight) + parseFloat(frame.borderRightWidth)
              : 7,
            inputToMessage: Math.abs(
              body.left - turn.querySelector('.comment-body')!.getBoundingClientRect().left,
            ),
            documentOverflow: document.documentElement.scrollWidth > innerWidth,
          };
        });
        expect(geometry.outsideText).toBe(true);
        expect(geometry.left).toBeLessThanOrEqual(1);
        expect(geometry.postedLeft).toBeLessThanOrEqual(1);
        // A thread's field is the shared composer's box on the message column, so its text sits in by
        // the box's 1px edge and 8px padding. Chat's own message is a bubble at the panel's end, not
        // on that column.
        if (surface !== 'chat')
          expect(Math.abs(geometry.inputToMessage - 9)).toBeLessThanOrEqual(1);
        // Send ends the field's toolbar or actions row, in from the box's edge.
        expect(Math.abs(geometry.rightToSend - geometry.sendInset)).toBeLessThanOrEqual(1);
        // #5955: a pending image is a 96px tile it fills inside the tile's 1px edge; a file is a
        // card of the same height.
        expect(geometry.tile).toEqual([96, 96]);
        expect(geometry.imageWidth).toBe(94);
        expect(geometry.imageHeight).toBe(94);
        expect(geometry.fileHeight).toBe(96);
        expect(geometry.documentOverflow).toBe(false);
        if (captures) {
          await page.mouse.move(0, 0);
          await page.screenshot({
            path: `${captures}/2554-pending-${surface}-alignment-${width}-${scheme}.png`,
          });
        }
        await chips
          .first()
          .getByRole('button', { name: 'Remove pending-a.png', exact: true })
          .press('Enter');
        await expect(chips).toHaveCount(2);
        await expect(input).toBeFocused();
        expect(await actions(page)).toEqual(before);
        expect(await input.evaluate((node, original) => node === original, editor)).toBe(true);
        await page.keyboard.press('End');
        await page.keyboard.type('!');
        await page.keyboard.press('ControlOrMeta+z');
        await expect(input).toHaveText('Pending images follow this input text.', {
          useInnerText: true,
        });
        await send(page).click();
        await expect(chips).toHaveCount(0);
        expect(await actions(page)).toContain('message:Pending images follow this input text.:2');
      });

// With nothing attached, Chat's composer reserves no band (Ben, 12-02): no tray, and the text field
// starts right at the frame's top padding; the tray appears only with a file and leaves with it.
for (const width of [1440, 390])
  for (const scheme of ['light', 'dark'] as const)
    test(`Chat's composer reserves no tray band until a file is attached ${width} ${scheme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: scheme });
      await mount(page);
      const { panel, input } = await openChat(page);
      const field = panel.locator('.tmt-chat-composer-field');
      const tray = field.locator('.tmt-chat-composer-attachments');
      const editorInset = () =>
        field.evaluate((node) => {
          const text = node.querySelector('.rich-input-field')!;
          return {
            gap: text.getBoundingClientRect().top - node.getBoundingClientRect().top,
            padding:
              parseFloat(getComputedStyle(node).paddingTop) +
              parseFloat(getComputedStyle(node).borderTopWidth),
          };
        });
      await expect(input).toBeVisible();
      await expect(tray).toHaveCount(0);
      const empty = await editorInset();
      expect(Math.abs(empty.gap - empty.padding)).toBeLessThanOrEqual(0.5);
      await reviewScreenshot(page, `chat-composer-empty-${width}-${scheme}.png`);
      await attach(page, [
        { name: 'notes.txt', mimeType: 'text/plain', buffer: Buffer.from('Notes') },
      ]);
      await expect(tray).toBeVisible();
      await expect(tray.getByTestId('attachment-chip')).toHaveCount(1);
      expect((await editorInset()).gap).toBeGreaterThan(empty.gap);
      await reviewScreenshot(page, `chat-composer-one-file-${width}-${scheme}.png`);
      await tray.getByRole('button', { name: 'Remove notes.txt', exact: true }).click();
      await expect(tray).toHaveCount(0);
      expect(await editorInset()).toEqual(empty);
    });

test('a short phone keeps the draft and Send reachable with two rows of files', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 900 });
  await mount(page);
  const { panel, input } = await openChat(page);
  await input.fill('Notes');
  await attach(
    page,
    Array.from({ length: 4 }, (_, n) => ({
      name: 'long-local-filename-4-' + n + '.txt',
      mimeType: 'text/plain',
      buffer: Buffer.from('Notes'),
    })),
  );
  const row = panel.locator('.attachment-pending-row');
  await expect(row.locator('li')).toHaveCount(4);
  await input.focus();
  await page.setViewportSize({ width: 390, height: 420 });
  await page.keyboard.press('End');
  await page.keyboard.type('!');
  await expect(input).toContainText('Notes!');
  for (const end of [false, true]) {
    if (end) {
      await row.hover();
      await page.mouse.wheel(0, 800);
      await expect
        .poll(() => row.evaluate((node) => node.scrollHeight - node.scrollTop - node.clientHeight))
        .toBeLessThanOrEqual(1);
    }
    for (const target of [input, send(page)]) {
      await expect(target).toBeInViewport({ ratio: 0.99 });
      expect(await target.evaluate(receivesCenterHit)).toBe(true);
    }
  }
  expect(await row.evaluate((node) => node.scrollTop)).toBeGreaterThan(0);
});

test('many pending files wrap into rows that scroll inside the tray, never sideways', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 900 });
  await mount(page);
  const { panel, input } = await openChat(page);
  await input.fill('Many local files');
  await attach(
    page,
    Array.from({ length: 16 }, (_, index) => ({
      name: `long-local-filename-${index}.txt`,
      mimeType: 'text/plain',
      buffer: Buffer.from('Notes'),
    })),
  );
  const row = panel.locator('.attachment-pending-row');
  await expect(row.locator('li')).toHaveCount(16);
  expect(
    await row.evaluate((row) => ({
      sideways: row.scrollWidth > row.clientWidth,
      rows: new Set([...row.children].map((child) => child.getBoundingClientRect().top)).size > 2,
      scrollsDown: row.scrollHeight > row.clientHeight && row.clientHeight <= 200,
      pageFits: document.documentElement.scrollWidth <= innerWidth,
    })),
  ).toEqual({ sideways: false, rows: true, scrollsDown: true, pageFits: true });
  await expect(send(page)).toBeInViewport();
  expect(await actions(page)).toEqual([]);
  await expect(input).toHaveText('Many local files', { useInnerText: true });
});

for (const surface of ['chat', 'thread'] as const)
  for (const [width, scheme] of [
    [1440, 'light'],
    [390, 'dark'],
  ] as const)
    test(`panel drop keeps one local draft and shows refusals ${surface} ${width} ${scheme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: scheme });
      await mount(page);
      let panel, input;
      if (surface === 'chat') ({ panel, input } = await openChat(page));
      else {
        await page
          .frameLocator('#ask-page-fixture iframe')
          .locator('#selected')
          .evaluate((node) => {
            const range = document.createRange();
            range.selectNodeContents(node);
            const selection = getSelection()!;
            selection.removeAllRanges();
            selection.addRange(range);
          });
        await page.getByTestId('selection-ask').click();
        panel = page.locator('.comment-thread');
        input = page.getByRole('combobox', { name: 'Message', exact: true });
      }
      await input.fill('Text stays in this draft.');
      const editor = await input.elementHandle();
      const before = await actions(page);
      const drag = await page.evaluateHandle(() => {
        const data = new DataTransfer();
        data.items.add(new File(['local notes'], 'dropped.txt', { type: 'text/plain' }));
        return data;
      });
      const overlay = panel.getByTestId('attachment-drop-overlay');
      // Chat's drop target is its tab's conversation, whose history stands in for the old header.
      const dropSurface = surface === 'chat' ? panel.locator('.conversation-messages') : panel;
      await dropSurface.dispatchEvent('dragenter', { dataTransfer: drag });
      await expect(overlay).toHaveText(
        `⤓ Drop to attach to ${surface === 'chat' ? 'Chat' : 'this thread'}`,
      );
      if (captures)
        await page.screenshot({
          path: `${captures}/2554-overlay-ok-${surface}-${width}-${scheme}.png`,
        });
      // Enter the child before leaving the old child: a native nested crossing stays visible.
      await input.dispatchEvent('dragenter', { dataTransfer: drag });
      await (
        surface === 'chat'
          ? panel.locator('.conversation-messages')
          : // The new thread's card has no title row; its quote is the old child (#7089).
            panel.locator('.annotation-quote')
      ).dispatchEvent('dragleave', { dataTransfer: drag });
      await expect(overlay).toBeVisible();
      await input.dispatchEvent('drop', { dataTransfer: drag });
      await expect(overlay).toHaveCount(0);
      await expect(panel.getByTestId('attachment-chip')).toHaveCount(1); // Bubbling must not add twice.
      expect(await actions(page)).toEqual(before);
      expect(await input.evaluate((node, original) => node === original, editor)).toBe(true);
      await expect(input).toHaveText('Text stays in this draft.', { useInnerText: true });
      const rejected = await page.evaluateHandle(() => {
        const data = new DataTransfer();
        data.items.add(new File([], 'empty.txt', { type: 'text/plain' }));
        return data;
      });
      await panel.dispatchEvent('dragenter', { dataTransfer: rejected });
      await expect(overlay).toHaveText('✕ Empty files cannot be attached.');
      if (captures)
        await page.screenshot({
          path: `${captures}/2554-overlay-refused-${surface}-${width}-${scheme}.png`,
        });
      await panel.dispatchEvent('drop', { dataTransfer: rejected });
      await expect(overlay).toHaveCount(0);
      await expect(panel.getByTestId('attachment-chip')).toHaveCount(1);
      expect(await actions(page)).toEqual(before);
      await panel.dispatchEvent('dragenter', { dataTransfer: drag });
      await panel.dispatchEvent('dragleave', { dataTransfer: drag });
      await expect(overlay).toHaveCount(0);
      await panel.dispatchEvent('dragenter', { dataTransfer: drag });
      await input.press('Escape');
      await expect(overlay).toHaveCount(0);
      await expect(input).toBeFocused();
      // A pending draft survives the publish fence; blocked panels cannot add or send.
      await page.evaluate(
        async (path) => (await import(path)).block(),
        '/test/ask-page-browser.tsx',
      );
      await panel.dispatchEvent('dragenter', { dataTransfer: drag });
      await expect(overlay).toHaveText('✕ Attachments are unavailable here.');
      await panel.dispatchEvent('drop', { dataTransfer: drag });
      await expect(panel.getByTestId('attachment-chip')).toHaveCount(1);
      expect(await actions(page)).toEqual(before);
      await drag.dispose();
      await rejected.dispose();
    });

for (const surface of ['chat', 'thread'] as const)
  test(`archive retains pending local files and refuses panel drops ${surface}`, async ({
    page,
  }) => {
    await mount(page);
    await page.evaluate(async (path) => {
      const { AttachmentDraft } = await import(path);
      const add = AttachmentDraft.prototype.add;
      AttachmentDraft.prototype.add = function (files: readonly File[]) {
        (window as any).archivedAttachmentDraft = this;
        return add.call(this, files);
      };
    }, '/src/attachment-draft.ts');
    let panel, input;
    if (surface === 'chat') ({ panel, input } = await openChat(page));
    else {
      await page
        .frameLocator('#ask-page-fixture iframe')
        .locator('#selected')
        .evaluate((node) => {
          const range = document.createRange();
          range.selectNodeContents(node);
          const selection = getSelection()!;
          selection.removeAllRanges();
          selection.addRange(range);
        });
      await page.getByTestId('selection-ask').click();
      panel = page.locator('.comment-thread');
      input = page.getByRole('combobox', { name: 'Message', exact: true });
    }
    await input.fill('Keep my unsent text and local file.');
    await attach(page, [
      { name: 'local.txt', mimeType: 'text/plain', buffer: Buffer.from('Local bytes') },
    ]);
    await expect(panel.getByTestId('attachment-chip')).toHaveCount(1);
    const snapshot = () =>
      page.evaluate(() => (window as any).archivedAttachmentDraft.getSnapshot());
    const before = await snapshot();
    const effects = await actions(page);
    await page.evaluate(
      async (path) => (await import(path)).archive(),
      '/test/ask-page-browser.tsx',
    );
    await expect(panel.locator('.archive-unsent-draft pre')).toHaveText(
      'Keep my unsent text and local file.',
    );
    await expect(
      panel.getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true }),
    ).toHaveCount(0);
    await expect(panel.getByRole('button', { name: 'Attach', exact: true })).toHaveCount(0);
    const drag = await page.evaluateHandle(() => {
      const data = new DataTransfer();
      data.items.add(new File(['Refused bytes'], 'refused.txt', { type: 'text/plain' }));
      return data;
    });
    await panel.dispatchEvent('dragenter', { dataTransfer: drag });
    await expect(panel.getByTestId('attachment-drop-overlay')).toHaveText(
      '✕ Attachments are unavailable here.',
    );
    await panel.dispatchEvent('drop', { dataTransfer: drag });
    await expect(panel.getByTestId('attachment-drop-overlay')).toHaveCount(0);
    expect(await snapshot()).toEqual(before);
    expect(await actions(page)).toEqual(effects);
    await drag.dispose();
  });

test('Chat drop routing clears on close and never admits another surface', async ({ page }) => {
  await mount(page);
  await page.evaluate(async () => {
    const fixture = '/test/ask-page-browser.tsx';
    (await import(fixture)).chatPolish('messages');
  });
  const { panel, input } = await openChat(page);
  const before = await actions(page);
  const drag = await page.evaluateHandle(() => {
    const data = new DataTransfer();
    data.items.add(new File(['local'], 'retained.txt', { type: 'text/plain' }));
    return data;
  });
  await panel.dispatchEvent('drop', { dataTransfer: drag });
  await expect(panel.getByTestId('attachment-chip')).toHaveCount(1);
  // The page menu is a separate top-layer surface, so its drops cannot go to Chat.
  await moreAction(page.locator('#ask-page-fixture')).click();
  const menu = page
    .getByRole('menu')
    .filter({ has: page.getByRole('menuitem', { name: 'Manage page', exact: true }) });
  await menu.dispatchEvent('dragenter', { dataTransfer: drag });
  await menu.dispatchEvent('drop', { dataTransfer: drag });
  await expect(panel.getByTestId('attachment-drop-overlay')).toHaveCount(0);
  await expect(panel.getByTestId('attachment-chip')).toHaveCount(1);
  await menu.press('Escape');
  await expect(menu).toBeHidden();
  await expect(panel).toBeVisible();
  await panel.dispatchEvent('dragenter', { dataTransfer: drag });
  await expect(panel.getByTestId('attachment-drop-overlay')).toBeVisible();
  await page
    .locator('#ask-page-fixture .tmt-side-panel[aria-label="Page panel"]')
    .getByRole('button', { name: 'Close (Esc)', exact: true })
    .click();
  await expect(panel).toBeHidden();
  await expect(panel.getByTestId('attachment-drop-overlay')).toHaveCount(0);
  await panel.dispatchEvent('drop', { dataTransfer: drag });
  await expect(panel.getByTestId('attachment-chip')).toHaveCount(1);
  const host = page.locator('#ask-page-fixture');
  const { pageAction } = await import('../test/page-actions.js');
  await (await pageAction(host, 'Files')).click();
  const files = host.locator('.tmt-ui-drawer[data-panel=files][open]');
  await files.dispatchEvent('drop', { dataTransfer: drag });
  await expect(panel.getByTestId('attachment-chip')).toHaveCount(1);
  await files.getByRole('button', { name: 'Close Files', exact: true }).click();
  await (await pageAction(host, 'Chat')).click();
  await expect(panel.getByTestId('attachment-drop-overlay')).toHaveCount(0);
  await expect(panel.getByTestId('attachment-chip')).toHaveCount(1);
  await expect(input).toBeVisible();
  expect(await actions(page)).toEqual(before);
  const previous = await panel.elementHandle();
  await page.evaluate(() => {
    location.hash = '/pages/notes';
  });
  // The window keeps Chat open, but the previous page's drop surface must be gone (#7572).
  await expect(host.frameLocator('iframe').locator('#other-page')).toBeVisible();
  await expect.poll(() => previous.evaluate((node) => node.isConnected)).toBe(false);
  const next = host.locator(
    '.tmt-side-panel:not([hidden]) [role="tabpanel"]:not([hidden]):has(.discussion-region[data-panel="chat"])',
  );
  await expect(next).toBeVisible();
  await expect(next.getByTestId('attachment-chip')).toHaveCount(0);
  await expect(next.getByTestId('attachment-drop-overlay')).toHaveCount(0);
  await drag.dispose();
});

for (const [end, title] of [
  ['read', 'Send waits for a file that is still being read, and sends all of them'],
  ['unreadable', 'Send keeps the draft when a file cannot be read'],
  ['removed', 'taking away a file that is still being read gives the draft back'],
] as const)
  for (const width of [1440, 390])
    test(`${title} ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await mount(page);
      const { panel, input } = await openChat(page);
      await input.fill('All of it goes together');
      // The second file's bytes come only when the test says so.
      await holdRead(page, 'late.png');
      await attach(page, [
        { name: 'quick.txt', mimeType: 'text/plain', buffer: Buffer.from('Notes') },
        { name: 'late.png', mimeType: 'image/png', buffer: PNG },
        { name: 'last.txt', mimeType: 'text/plain', buffer: Buffer.from('Notes') },
      ]);
      const pending = panel.locator('.attachment-pending-row li');
      const slow = pending.filter({ hasText: 'late.png' });
      await expect(pending).toHaveCount(3);
      await expect(slow.getByText('Reading…')).toBeVisible();
      const places = () =>
        pending.evaluateAll((nodes) =>
          nodes.map((node) => node.getBoundingClientRect().toJSON() as DOMRect),
        );
      const before = await places();
      await send(page).click();
      await expect(send(page)).toBeDisabled();
      expect(await actions(page)).toEqual([]);
      await expect(slow.getByText('Reading…')).toBeVisible();
      await expect(input).toHaveText('All of it goes together', { useInnerText: true });
      expect(await places()).toEqual(before);
      for (const scheme of ['light', 'dark'] as const) {
        if (end !== 'removed') break;
        await page.emulateMedia({ colorScheme: scheme });
        await page.screenshot({ path: test.info().outputPath(`reading-${width}-${scheme}.png`) });
      }
      const remove = slow.getByRole('button', { name: 'Remove late.png' });
      if (end === 'removed') await remove.click();
      else await finishRead(page, end === 'read');
      if (end === 'read') {
        await expect(panel.locator('.message-file')).toHaveCount(2);
        await expect(panel.locator('.attachment-thumbnail img')).toHaveCount(1);
        await expect.poll(() => actions(page)).toContain('message:All of it goes together:3');
        return;
      }
      await expect(pending).toHaveCount(2);
      await expect(panel.getByTestId('attachment-notice')).toHaveCount(end === 'removed' ? 0 : 1);
      await expect(input).toHaveText('All of it goes together', { useInnerText: true });
      await expect(send(page)).toBeEnabled();
      expect(await actions(page)).toEqual([]);
      if (end !== 'removed') return;
      await expect(input).toBeFocused();
      await send(page).click();
      await expect.poll(() => actions(page)).toContain('message:All of it goes together:2');
    });

for (const surface of ['chat','thread']) for(const end of ['send','remove','fail']) for(let round=1;round<=(surface==='chat'&&end==='send'?10:1);round++)
 test('QA430 '+surface+' '+end+' '+round,async({page})=>{
  const width=round%2?390:1440;
  await page.setViewportSize({width,height:900});
  await page.emulateMedia({colorScheme:round%4<2?'dark':'light'});
  await mount(page);
        const { panel, input } = await (async () => {
          if (surface === 'chat') return openChat(page);
          const quote = page.frameLocator('#ask-page-fixture iframe').locator('#selected');
          await quote.evaluate((node) => {
            const selection = getSelection()!;
            const range = document.createRange();
            range.selectNodeContents(node);
            selection.removeAllRanges();
            selection.addRange(range);
          });
          await page.getByTestId('selection-ask').click();
          return {
            panel: page.locator('.comment-thread'),
            input: page.getByRole('combobox', { name: 'Message', exact: true }),
          };
        })();

  await input.fill('All together');
  await holdRead(page,'slow.png');
  const before=await actions(page);
  await attach(page,[{name:'small.txt',mimeType:'text/plain',buffer:Buffer.from('ok')},{name:'slow.png',mimeType:'image/png',buffer:Buffer.concat([PNG,Buffer.alloc(5*1024*1024)])}]);
  await send(page).click();
  await expect(panel.getByText('Reading…')).toBeVisible();
  expect(await actions(page)).toEqual(before);
  if(round<=2)await page.screenshot({path:process.env.RUNNER_TEMP+'/qa430-'+surface+'-'+end+'-'+round+'.png'});
  if(end==='remove')await panel.getByRole('button',{name:'Remove slow.png'}).click();
  await finishRead(page,end!=='fail');
  if(end==='send'){
    await expect.poll(async()=>(await actions(page)).filter(x=>x.startsWith('message:'))).toEqual(['message:All together:2']);
    expect((await actions(page)).filter(x=>x.startsWith('attach:upload:'))).toEqual(['attach:upload:small.txt','attach:upload:slow.png']);
  }else{
    await expect(send(page)).toBeEnabled();
    await expect(panel.getByTestId('attachment-chip')).toHaveCount(1);
    await expect(panel.getByTestId('attachment-chip')).toContainText('small.txt');
    await expect(input).toHaveText('All together',{useInnerText:true});
    expect(await actions(page)).toEqual(before);
  }
});
