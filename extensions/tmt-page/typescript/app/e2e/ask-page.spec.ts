import { fixturePage, resetAskPage, runAsk as run } from './ask-fixture.js';
import { headerHeight } from './tokens.js';
import {
  backToComments,
  commentsClose,
  commentsRegion,
  openCard,
  openPanel,
} from '../test/comments-region.js';
import {
  pageAction,
  chatAction,
  commentsAction,
  moreAction,
  selectionAction,
  toolAction,
} from '../test/page-actions.js';
import { expect, test, type Page } from '@playwright/test';
import { servePageRuntime } from './page-runtime.js';
import { captureForReview, capturePath, captureTurn, loadingCaptures } from './captures.js';
import { text } from '../src/strings.js';
import { destination, id } from '../test/ask-fixtures.js';
import { receivesCenterHit, topmostAtViewerCorner } from '../test/layer-order.js';
import { sheetMarkers } from './sheet-markers.js';
/** Pages of tests whose cases run as steps, each case with one load. */
const stepped = new WeakSet<Page>();
async function load(page: Page) {
  if (stepped.has(page)) await resetAskPage(page);
  else await page.goto(fixturePage);
}
async function mount(page: Page) {
  await load(page);
  await run(page, 'mount');
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
  const toggle = await pageAction(page.locator('#ask-page-fixture'), 'Chat');
  await toggle.click();
  await expect(page.getByTestId('chat-panel')).toBeVisible();
}
async function compose(page: Page) {
  const input = page.getByTestId('chat-panel').getByRole('combobox', { name: 'Message' });
  await input.fill('@');
  await expect(page.getByRole('option')).toHaveCount(5);
  await page.getByRole('option').first().click();
  await input.fill('@Agent 1 Explain exactly');
  return input;
}
test('Chat retains drafts across close and live edits; only trusted Enter freezes and sends the current text without a confirmation', async ({
  page,
}) => {
  await mount(page);
  const input = await compose(page);
  await page
    .locator('.tmt-side-panel[aria-label="Page panel"]')
    .getByRole('button', { name: 'Close (Esc)', exact: true })
    .click();
  expect((await run(page, 'proof')).sends).toEqual([]);
  await (await pageAction(page.locator('#ask-page-fixture'), 'Chat')).click();
  await expect(input).toHaveText('@Agent 1 Explain exactly', { useInnerText: true });
  await run(page, 'change', '<p id="selected">Changed selected text</p>');
  await expect(page.getByRole('heading', { name: 'Changed live title' })).toBeVisible();
  await input.evaluate((node) =>
    node.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })),
  );
  expect((await run(page, 'proof')).sends).toEqual([]);
  await input.press('Enter');
  await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(1);
  const sent = (await run(page, 'proof')).sends[0];
  expect(sent.message).toContain('Page: Changed live title');
  expect(sent.message).toContain('@Agent 1 Explain exactly');
  expect(sent.message).not.toContain('Changed selected text');
  await expect(page.getByTestId('ask-preview')).toHaveCount(0);
  await expect(input).toHaveText('', { useInnerText: true });
  await (await pageAction(page.locator('#ask-page-fixture'), 'Comments')).click();
  await expect(page.getByTestId('annotation-row')).toHaveCount(0);
  await (await pageAction(page.locator('#ask-page-fixture'), 'Chat')).click();
  await run(page, 'syncOldRecords');
  await expect(
    page.locator('[data-turn-role="user"] .tmt-chat-bubble-body > .markdown-body', {
      hasText: '<script>',
    }),
  ).toHaveText('<script>inert ask</script>');
  await expect(page.locator('.chat-panel script,.chat-panel img')).toHaveCount(0);
  await expect(page.getByText('The agent returned an empty reply.')).toBeVisible();
  await expect(
    page.getByTestId('ask-entry').locator('[data-turn-role="agent"] .tmt-chat-bubble-meta'),
  ).toContainText('Agent 2');
  await page.getByRole('button', { name: 'Check again' }).click();
  await page.getByRole('button', { name: 'Abandon tracking' }).click();
  expect((await run(page, 'proof')).actions).toEqual([
    'recheck:00000000-0000-4000-8000-000000000021',
    'abandon:00000000-0000-4000-8000-000000000021',
  ]);
  expect((await run(page, 'proof')).sends).toHaveLength(1);
});
test('closing a pending explicit send retains it and never dispatches again on reopen; connection loss disables new turns', async ({
  page,
}) => {
  await mount(page);
  const input = await compose(page);
  await run(page, 'pausePrepare');
  await input.press('Enter');
  // The pending send shows as the sent message; the composer is cleared and stays editable.
  await expect(
    page
      .getByTestId('chat-panel')
      .locator('[data-testid="comment-echo"], [data-testid="comment-entry"]'),
  ).toContainText('Explain exactly');
  await expect(input).toHaveText('', { useInnerText: true });
  await expect(input).toHaveAttribute('contenteditable', 'true');
  await page
    .locator('.tmt-side-panel[aria-label="Page panel"]')
    .getByRole('button', { name: 'Close (Esc)', exact: true })
    .click();
  await run(page, 'resumePrepare');
  await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(1);
  await (await pageAction(page.locator('#ask-page-fixture'), 'Chat')).click();
  await expect(input).toHaveText('', { useInnerText: true });
  expect((await run(page, 'proof')).sends).toHaveLength(1);
  await run(page, 'block');
  await expect(input).toHaveAttribute('contenteditable', 'false');
  await expect(page.getByTestId('ask-preview')).toHaveCount(0);
});
test('Chat shows held, pending, replied and display-only reply timeout without changing the ledger or sending', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 900 });
  await page.clock.install();
  await mount(page);
  await page.evaluate(() => (document.documentElement.dataset.theme = 'dark'));
  await run(page, 'syncRecords', 'held');
  const entry = page.locator(`[data-testid="ask-entry"][data-operation-id="${id(21)}"]`);
  const placeholder = page.getByTestId('chat-agent-placeholder');
  const status = placeholder.getByRole('status');
  await expect(entry).toHaveAttribute('data-ledger-state', 'held');
  await expect(status).toHaveText('Waiting for approval');
  await expect(entry.getByTestId('ask-state')).toHaveCount(0);
  const retained = await placeholder.elementHandle();
  if (captureForReview) await page.screenshot({ path: capturePath('1730-390-dark-held.png') });
  await run(page, 'pending');
  await expect(entry).toHaveAttribute('data-ledger-state', 'accepted');
  await expect(status).toHaveText('Agent 1 is working on a reply');
  await expect(entry.getByTestId('ask-state')).toHaveCount(0);
  expect(await placeholder.evaluate((node, original) => node === original, retained)).toBe(true);
  if (captureForReview) await page.screenshot({ path: capturePath('1730-390-dark-waiting.png') });
  await page.clock.fastForward(2 * 60 * 60 * 1000 + 1);
  await expect(entry).toHaveAttribute('data-ledger-state', 'accepted');
  await expect(status).toHaveText('Agent 1 is working on a reply');
  expect(await placeholder.evaluate((node, original) => node === original, retained)).toBe(true);
  if (captureForReview)
    await page.screenshot({ path: capturePath('1645-chromium-390-dark-timeout.png') });
  await run(page, 'syncRecords', 'accepted');
  await expect(placeholder).toHaveCount(0);
  await expect(page.getByTestId('ask-reply')).toHaveCount(2);
  await expect(
    page.getByTestId('ask-entry').locator('[data-turn-role="agent"] .tmt-chat-bubble-meta').first(),
  ).toContainText('Agent 1');
  if (captureForReview) await page.screenshot({ path: capturePath('1730-390-dark-replied.png') });
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.evaluate(() => (document.documentElement.dataset.theme = 'light'));
  if (captureForReview) await page.screenshot({ path: capturePath('1730-1440-light-replied.png') });
  expect((await run(page, 'proof')).sends).toEqual([]);
});
test('verified refusal reasons use actionable copy without exposing a resend', async ({ page }) => {
  await mount(page);
  for (const [reason, copy] of [
    [
      'TALK_NOT_ENABLED',
      'cannot send to agents. Ask the owner to enable sending for your member in Remote settings, or on the machine that runs Remote: tmt remote members sending <member-id> on',
    ],
    // ask-panel.test.ts pins the exact recovery copy. Here the live record must
    // replace the previous reason and keep the problem mark and action fence.
    ['REMOTE_SCOPE_DENIED', text.askScopeDenied],
    ['REMOTE_INPUT_INVALID', text.askInputInvalid],
    ['REMOTE_RATE_LIMITED', text.askRateLimited],
    ['REMOTE_INTENT_CONFLICT', text.askIntentConflict],
    ['REMOTE_CLOSED', text.askRemoteClosed],
    ['REMOTE_SESSION_ENDED', text.askSessionEnded],
  ]) {
    await run(page, 'syncRefusal', reason);
    await expect(page.getByTestId('ask-state').first()).toContainText('Not delivered');
    await expect(page.getByTestId('ask-entry').first()).toContainText(copy);
    if (reason === 'TALK_NOT_ENABLED') {
      await expect(page.getByTestId('ask-entry').first()).toContainText(`browser ID: ${id(4)}`);
      await expect(page.getByTestId('ask-entry').first()).not.toContainText(
        `members sending ${id(4)}`,
      );
    }
    const mark = page
      .getByTestId('ask-state')
      .first()
      .locator('.ask-state[data-tone="problem"] .ask-state-mark');
    await expect(mark).toBeVisible();
    await expect(mark).toHaveText('✕');
    await expect(page.getByRole('button', { name: 'Abandon tracking' })).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'Check again' })).toHaveCount(0);
    await expect(
      page.getByTestId('ask-entry').first().locator('.conversation-status-actions'),
    ).toHaveCount(0);
  }
  expect((await run(page, 'proof')).sends).toEqual([]);
  if (captureForReview)
    await page.screenshot({
      path: capturePath('ask-refused-session.png'),
      fullPage: true,
    });
});

test('read refusals show ephemeral copy without changing the admitted operation or dispatching', async ({
  page,
}) => {
  await mount(page);
  await run(page, 'syncOldRecords');
  for (const [code, copy] of [
    ['REMOTE_INPUT_TOO_LARGE', 'Remote rejected the message size. Write a shorter message.'],
    ['REMOTE_STATE_UNAVAILABLE', 'Remote cannot read this operation yet. Check again later.'],
    ['REMOTE_CORE_UNAVAILABLE', 'The agent service is unavailable. Check again later.'],
  ]) {
    await run(page, 'refuseRead', code);
    await page.getByRole('button', { name: 'Check again' }).click();
    await expect(page.locator('.ask-panel [role=alert]')).toContainText(copy);
    await page.getByTestId('chat-panel').getByRole('combobox', { name: 'Message' }).fill('Draft');
    await expect(page.locator('.ask-panel [role=alert]')).toContainText(copy);
    await expect(page.getByTestId('ask-state').first()).toHaveAttribute('data-state', 'uncertain');
    expect((await run(page, 'proof')).sends).toEqual([]);
  }
  if (captureForReview)
    await page.screenshot({
      path: capturePath('ask-read-refused.png'),
      fullPage: true,
    });
});

test('an action error stays through a refresh of the same records and clears when the ask changes (#5911)', async ({
  page,
}) => {
  await mount(page);
  await run(page, 'syncOldRecords');
  await run(page, 'refuseRead', 'REMOTE_CORE_UNAVAILABLE');
  await page.getByRole('button', { name: 'Check again' }).click();
  const alert = page.locator('.ask-panel [role=alert]');
  await expect(alert).toContainText('The agent service is unavailable.');
  // The page reads its records again and nothing changed: the error is still the answer.
  // The fixture reissues the same operation with a fresh timestamp. Wait for that
  // render so the assertion cannot pass against the previous view.
  const issued = page
    .locator(`[data-testid="ask-entry"][data-operation-id="${id(21)}"] time`)
    .first();
  const issuedAt = async () => Date.parse((await issued.getAttribute('datetime')) ?? '');
  const before = await issuedAt();
  expect(Number.isFinite(before)).toBe(true);
  await run(page, 'syncOldRecords');
  await expect.poll(issuedAt).toBeGreaterThan(before);
  await expect(alert).toContainText('The agent service is unavailable.');
  // The ask itself moved on: its old error no longer describes it.
  await run(page, 'syncRecords', 'accepted');
  await expect(alert).toHaveCount(0);
});

test('mobile floating Chat keeps the shared autocomplete visible and clickable', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 900 });
  await mount(page);
  const drawer = page.locator(
    '.tmt-side-panel:not([hidden]) [role="tabpanel"]:not([hidden]):has(.discussion-region[data-panel="chat"])',
  );
  expect(await drawer.evaluate((node) => node.matches(':modal'))).toBe(false);
  const input = drawer.getByRole('combobox', { name: 'Message' });
  await input.fill('@');
  const option = page.getByRole('listbox', { name: 'Message' }).getByRole('option').first();
  await expect(option).toBeInViewport();
  await expect
    .poll(() =>
      option.evaluate((node) => {
        const box = node.getBoundingClientRect();
        return node.contains(
          document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2),
        );
      }),
    )
    .toBe(true);
  await option.click();
  await expect(input).toHaveText('@Agent 1 ', { useInnerText: true });
  await expect(input).toBeFocused();
  expect((await run(page, 'proof')).sends).toEqual([]);
});

test('mobile Chat preserves an open autocomplete inside its dialog across keyboard close and reopen', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 900 });
  await mount(page);
  const drawer = page.locator(
    '.tmt-side-panel:not([hidden]) [role="tabpanel"]:not([hidden]):has(.discussion-region[data-panel="chat"])',
  );
  const input = drawer.getByRole('combobox', { name: 'Message' });
  await input.fill('@');
  await expect(page.getByRole('listbox', { name: 'Message' }).getByRole('option')).toHaveCount(5);
  const close = page
    .locator('.tmt-side-panel:not([hidden])')
    .getByRole('button', { name: 'Close (Esc)', exact: true });
  await close.focus();
  await close.press('Enter');
  await expect(
    page.locator(
      '.tmt-side-panel:not([hidden]) [role="tabpanel"]:not([hidden]):has(.discussion-region[data-panel="chat"])',
    ),
  ).toHaveCount(0);
  const toggle = await pageAction(page.locator('#ask-page-fixture'), 'Chat');
  await toggle.focus();
  await toggle.press('Enter');
  await expect(input).toHaveText('@', { useInnerText: true });
  const option = page.getByRole('listbox', { name: 'Message' }).getByRole('option').first();
  await expect(option).toBeInViewport();
  await expect
    .poll(() =>
      option.evaluate((node) => {
        const box = node.getBoundingClientRect();
        return node.contains(
          document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2),
        );
      }),
    )
    .toBe(true);
  await option.click();
  await expect(input).toHaveText('@Agent 1 ', { useInnerText: true });
  expect((await run(page, 'proof')).sends).toEqual([]);
});

test('Chat keeps focused selected text or a mid-text caret across both drawer breakpoints', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const selected of [false, true]) {
    await test.step(`${selected ? 'selected text' : 'mid-text caret'}`, async () => {
      await page.setViewportSize({ width: 390, height: 900 });
      await mount(page);
      const drawer = page.locator(
        '.tmt-side-panel:not([hidden]) [role="tabpanel"]:not([hidden]):has(.discussion-region[data-panel="chat"])',
      );
      const input = drawer.getByRole('combobox', { name: 'Message', exact: true });
      const draft = 'Before draft after';
      await input.fill(draft);
      await expect(input).toHaveText(draft, { useInnerText: true });
      const editorId = await input.getAttribute('id');
      const selection = () =>
        input.evaluate((node) => {
          const range = node.ownerDocument.getSelection()!;
          return {
            anchor: range.anchorNode?.textContent,
            anchorOffset: range.anchorOffset,
            focus: range.focusNode?.textContent,
            focusOffset: range.focusOffset,
            inside: node.contains(range.anchorNode) && node.contains(range.focusNode),
          };
        });
      for (const width of [1440, 390]) {
        await input.focus();
        await input.evaluate((node, selected) => {
          const walker = node.ownerDocument.createTreeWalker(node, NodeFilter.SHOW_TEXT);
          const text = walker.nextNode()!;
          const range = node.ownerDocument.createRange();
          range.setStart(text, 7);
          range.setEnd(text, selected ? 12 : 7);
          const selection = node.ownerDocument.getSelection()!;
          selection.removeAllRanges();
          selection.addRange(range);
        }, selected);
        const before = await selection();
        expect(before).toEqual({
          anchor: draft,
          anchorOffset: 7,
          focus: draft,
          focusOffset: selected ? 12 : 7,
          inside: true,
        });
        await page.setViewportSize({ width, height: 900 });
        await page.evaluate((width) => {
          document.documentElement.dataset.theme = width === 390 ? 'dark' : 'light';
        }, width);
        // The same panel stays mounted across the geometry change.
        await expect.poll(() => drawer.evaluate((node) => node.matches(':modal'))).toBe(false);
        await expect(input).toBeFocused();
        await expect(input).toHaveAttribute('id', editorId!);
        await expect(input).toHaveText(draft, { useInnerText: true });
        expect(await selection()).toEqual(before);
      }
      await page.keyboard.type('kept');
      await expect(input).toHaveText(selected ? 'Before kept after' : 'Before keptdraft after', {
        useInnerText: true,
      });
      expect((await run(page, 'proof')).sends).toEqual([]);
      expect(await run(page, 'discussionProof')).toEqual([]);
      await input.evaluate((node) => {
        const range = node.ownerDocument.createRange();
        range.selectNodeContents(node);
        range.collapse(false);
        const selection = node.ownerDocument.getSelection()!;
        selection.removeAllRanges();
        selection.addRange(range);
      });
      await input.pressSequentially(' @');
      await page.getByRole('listbox', { name: 'Message' }).getByRole('option').first().click();
      await input.press('Enter');
      await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(1);
      expect((await run(page, 'proof')).sends[0].message).toContain(
        selected ? 'Before kept after' : 'Before keptdraft after',
      );
      await expect(input).toHaveText('', { useInnerText: true });
      expect((await run(page, 'proof')).sends).toHaveLength(1);
    });
  }
});

for (const width of [1440, 980])
  test(`on a sheet beside the outline's space Annotate stands at the selection's end ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto(fixturePage);
    await run(page, 'mount');
    const sheet = page.locator('#ask-page-fixture .canvas[data-sheet] > .frame-host');
    const quote = page.frameLocator('#ask-page-fixture iframe').locator('#selected');
    await expect(quote).toHaveText('Exact selected text');
    await quote.evaluate((node) => {
      (node as HTMLElement).style.display = 'inline-block';
    });
    // The sheet has space at its left: a place read in the frame is not one in the window (#9003).
    expect((await sheet.boundingBox())!.x).toBeGreaterThan(40);
    const box = (await quote.boundingBox())!;
    const middle = box.y + box.height / 2;
    await page.mouse.move(box.x + 1, middle);
    await page.mouse.down();
    await page.mouse.move(box.x + box.width - 1, middle, { steps: 8 });
    await page.mouse.up();
    const action = page.getByTestId('selection-ask');
    await expect(action).toBeVisible();
    const { x, y } = (await action.boundingBox())!;
    expect(Math.abs(x - (box.x + box.width - 6))).toBeLessThanOrEqual(3);
    expect(Math.abs(y - (box.y + box.height + 2))).toBeLessThanOrEqual(3);
    if (captureForReview)
      await page.screenshot({ path: capturePath(`selection-sheet-${width}.png`) });
  });

for (const theme of ['light', 'dark'] as const)
  test(`390px ${theme}: Annotate waits for drag release; C opens without sending and stays out of the composing field`, async ({
    page,
  }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.emulateMedia({ colorScheme: theme });
    await page.addInitScript((theme) => {
      document.documentElement.dataset.theme = theme;
    }, theme);
    await page.goto(fixturePage);
    await run(page, 'mount');
    const frame = page.frameLocator('#ask-page-fixture iframe');
    const quote = frame.locator('#selected');
    await expect(quote).toHaveText('Exact selected text');
    await quote.evaluate((node) => {
      (node as HTMLElement).style.display = 'inline-block';
    });
    const box = (await quote.boundingBox())!;
    await page.mouse.move(box.x + 1, box.y + box.height / 2);
    await page.mouse.down();
    try {
      await page.mouse.move(box.x + box.width - 1, box.y + box.height / 2, { steps: 8 });
      expect(await quote.evaluate(() => getSelection()!.toString())).toBe('Exact selected text');
      await quote.evaluate(
        () =>
          new Promise<void>((resolve) =>
            requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
          ),
      );
      await expect(page.getByTestId('selection-ask')).toBeHidden();
    } finally {
      await page.mouse.up();
    }
    const action = page.getByTestId('selection-ask');
    await expect(action).toBeVisible();
    const actionBox = (await action.boundingBox())!;
    expect(actionBox.x).toBeGreaterThan(box.x + box.width);
    expect(actionBox.x + actionBox.width).toBeLessThanOrEqual(390);
    if (captureForReview)
      await page.screenshot({ path: capturePath(`selection-finished-390-${theme}.png`) });
    await expect(page.getByRole('button', { name: 'Annotate', exact: true })).toHaveAttribute(
      'aria-keyshortcuts',
      'c Alt+Enter',
    );
    await page.keyboard.press('c');
    const input = page.getByRole('combobox', { name: 'Message', exact: true });
    await expect(input).toBeFocused();
    await expect(
      page.getByRole('dialog', { name: 'Annotate selection' }).locator('.annotation-quote'),
    ).toHaveAttribute('title', 'Exact selected text');
    await expect(input).toHaveText('', { useInnerText: true });
    expect((await run(page, 'proof')).sends).toEqual([]);
    // Capture the opened annotation before the separate editing and IME controls type into it.
    if (captureForReview)
      await page.screenshot({ path: capturePath(`selection-annotation-390-${theme}.png`) });
    await input.press('c');
    await expect(page.locator('.tmt-side-rail [data-id="select"]')).toHaveCount(0);
    await expect(input).toHaveText('c', { useInnerText: true });
    await page.evaluate(() => {
      document.addEventListener(
        'keydown',
        (event) => {
          Object.assign(window, {
            composingKey: { trusted: event.isTrusted, composing: event.isComposing },
          });
        },
        { capture: true, once: true },
      );
    });
    const client = await page.context().newCDPSession(page);
    await client.send('Input.imeSetComposition', {
      text: 'c',
      selectionStart: 1,
      selectionEnd: 1,
      replacementStart: 0,
      replacementEnd: 1,
    });
    await page.keyboard.press('c');
    expect(
      await page.evaluate(() => (window as unknown as { composingKey: unknown }).composingKey),
    ).toEqual({ trusted: true, composing: true });
    await expect(input).toBeFocused();
    await expect(page.locator('.tmt-side-rail [data-id="select"]')).toHaveCount(0);
    await expect(page.getByRole('dialog', { name: 'Annotate selection' })).toHaveCount(1);
    expect((await run(page, 'proof')).sends).toEqual([]);
    await client.detach();
  });

test('Chat at the end suppresses own and foreign replies across reopen and page changes at each width', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390]) {
    await test.step(`${width}`, async () => {
      await page.setViewportSize({ width, height: 900 });
      await mount(page);
      const live = page.locator('.tmt-ui-notification-status');
      const legacy = page.locator('.reply-announcement');
      await expect(live).toHaveCount(1);
      await expect(live).toHaveAttribute('role', 'status');
      await expect(live).toHaveAttribute('aria-live', 'polite');
      await expect(
        page.locator(
          'dialog:modal .tmt-ui-notification-status, .tmt-side-panel .tmt-ui-notification-status',
        ),
      ).toHaveCount(0);
      await expect(legacy).toHaveCount(0);
      await page.evaluate(() => {
        const events: string[] = [];
        Object.assign(window, { replyAnnouncements: events });
        new MutationObserver((records) => {
          for (const record of records) {
            const target =
              record.target instanceof Element ? record.target : record.target.parentElement;
            const live = target?.closest('.tmt-ui-notification-status, .reply-announcement');
            if (live?.textContent) events.push(live.textContent);
          }
        }).observe(document.body, { subtree: true, childList: true, characterData: true });
      });
      const events = () =>
        page.evaluate(
          () => (window as unknown as { replyAnnouncements: string[] }).replyAnnouncements,
        );
      const input = page.getByTestId('chat-panel').getByRole('combobox', { name: 'Message' });
      await input.focus();
      await run(page, 'syncRecords', 'uncertain');
      await expect(live).toHaveText(''); // Another writer's completed Ask is not this device's reply.
      await run(page, 'syncRecords', 'accepted');
      await expect(
        page
          .locator(`[data-testid=ask-entry][data-operation-id="${id(21)}"]`)
          .getByTestId('ask-reply'),
      ).toHaveText('<img src=x onerror=alert(1)>');
      await expect(live).toHaveText('');
      await expect(legacy).toHaveCount(0);
      await expect(input).toBeFocused();
      await expect.poll(events).toEqual([]);
      await page
        .locator('.tmt-side-panel[aria-label="Page panel"]')
        .getByRole('button', { name: 'Close (Esc)', exact: true })
        .press('Enter');
      await (await pageAction(page, 'Chat')).click();
      await expect(live).toHaveCount(1);
      await expect(live).toHaveText(''); // Reading at the end suppresses the event before the drawer closes.
      await run(page, 'syncRecords', 'accepted');
      await page.evaluate(
        () =>
          new Promise<void>((resolve) =>
            requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
          ),
      );
      expect(await events()).toEqual([]);
      await page.evaluate(() => {
        location.hash = '/pages/notes';
      });
      await expect(page.getByRole('heading', { name: 'Another fixture page' })).toBeVisible();
      await expect(live).toHaveCount(1);
      await expect(live).toHaveText('');
      await page.evaluate(() => {
        location.hash = '/pages/welcome';
      });
      await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
      await expect(live).toHaveCount(1);
      await expect(live).toHaveText('');
      expect(await events()).toEqual([]);
      await test.info().attach('reply-live-region-events.json', {
        body: JSON.stringify(await events(), null, 2),
        contentType: 'application/json',
      });
      expect((await run(page, 'proof')).sends).toEqual([]);
      expect(await run(page, 'seenProof')).toBe(0);
    });
  }
});

test('initial admitted reply history stays silent after loading and reopening', async ({
  page,
}) => {
  await page.goto(fixturePage);
  await run(page, 'mount', { pastReplies: true });
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
  const live = page.locator('.tmt-ui-notification-status');
  await expect(page.locator('.reply-announcement')).toHaveCount(0);
  await expect(live).toHaveCount(1);
  await expect(live).toHaveText('');
  await (await pageAction(page, 'Chat')).click();
  await expect(page.getByTestId('ask-reply')).toHaveText('A reply from before this page opened.');
  await expect(live).toHaveText('');
  await page
    .locator('.tmt-side-panel[aria-label="Page panel"]')
    .getByRole('button', { name: 'Close (Esc)', exact: true })
    .press('Enter');
  await (await pageAction(page, 'Chat')).click();
  await expect(live).toHaveText('');
  expect((await run(page, 'proof')).sends).toEqual([]);
});

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const) {
    test(`selection mode retains anchored drafts without dispatch ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((value) => {
        document.documentElement.dataset.theme = value;
      }, theme);
      await page.goto(fixturePage);
      await run(page, 'mount');
      const mode = page
        .locator('.tmt-side-rail')
        .getByRole('button', { name: 'Selection mode', exact: true });
      const entry = await selectionAction(page);
      await expect(entry).toHaveAttribute('aria-checked', 'false');
      await page.keyboard.press('Escape');
      await expect(mode).toHaveCount(0);
      if (captureForReview)
        await page.screenshot({ path: capturePath(`1923-off-${width}-${theme}.png`) });
      await moreAction(page).focus();
      for (const key of ['Shift+c', 'Alt+c', 'Control+c', 'Meta+c']) await page.keyboard.press(key);
      await expect(mode).toHaveCount(0);
      await page.keyboard.down('c');
      await page.keyboard.down('c');
      await page.keyboard.up('c');
      await expect(mode).toHaveAttribute('aria-pressed', 'true');
      await expect(page.getByText(text.selectionModeHint, { exact: true })).toBeVisible();
      await expect(openPanel(page)).toHaveCount(0);
      await expect(moreAction(page)).toBeFocused();
      await expect(mode).toHaveAttribute('aria-keyshortcuts', 'c Escape');
      const callout = page.locator('.tmt-side-rail-callout');
      await expect(callout).toBeInViewport({ ratio: 1 });
      const moreBox = (await moreAction(page).boundingBox())!;
      expect((await callout.boundingBox())!.y).toBeGreaterThanOrEqual(moreBox.y + moreBox.height);
      // Use the hint after the button as a test-only starting point for native Shift+Tab navigation.
      const hint = page.getByText(text.selectionModeHint, { exact: true });
      await hint.evaluate((node: HTMLElement) => {
        node.tabIndex = -1;
        node.focus();
        node.removeAttribute('tabindex');
      });
      await page.keyboard.press('Shift+Tab');
      await expect(mode).toBeFocused();
      expect(await mode.evaluate((node) => node.matches(':focus-visible'))).toBe(true);
      // Release this test's forced keyboard focus before exercising the body shortcut.
      await mode.evaluate((node) => node.blur());
      await page.keyboard.press('c');
      await expect(mode).toHaveCount(0);
      await page.keyboard.press('c');
      await expect(mode).toHaveAttribute('aria-pressed', 'true');
      expect(await mode.evaluate((node) => getComputedStyle(node).outlineStyle)).toBe('none');
      await mode.click();
      await expect(mode).toHaveCount(0);
      await (await selectionAction(page)).click();
      await expect(mode).toHaveAttribute('aria-pressed', 'true');
      expect(await mode.evaluate((node) => getComputedStyle(node).outlineStyle)).toBe('none');
      await expect(mode.locator('..').locator('.tmt-ui-icon-action-tooltip')).toBeHidden();
      // A pressed mode is one of the rail's ink controls: sheet-coloured ink on a text fill (#7026).
      expect(
        await mode.evaluate((node) => {
          const probe = document.createElement('span');
          probe.style.color = 'var(--tmt-ui-surface-sheet)';
          probe.style.backgroundColor = 'var(--tmt-ui-color-text)';
          node.append(probe);
          const ink = getComputedStyle(probe);
          const look = [ink.color, ink.backgroundColor];
          probe.remove();
          const style = getComputedStyle(node);
          return style.color === look[0] && style.backgroundColor === look[1];
        }),
      ).toBe(true);
      if (captureForReview)
        await page.screenshot({ path: capturePath(`1923-on-${width}-${theme}.png`) });
      const frame = page.frameLocator('#ask-page-fixture iframe');
      await frame.locator('#selected').hover();
      await expect(frame.locator('[data-colab-selection-outline]')).toHaveCount(1);
      if (captureForReview)
        await page.screenshot({ path: capturePath(`1923-hover-${width}-${theme}.png`) });
      await frame.locator('#selected').click();
      const input = page
        .getByRole('dialog', { name: 'Annotate selection' })
        .getByRole('combobox', { name: 'Message' });
      await expect(input).toBeFocused();
      // The mode stays on while the comment is written (#6725).
      await expect(mode).toHaveAttribute('aria-pressed', 'true');
      await expect(
        page.getByRole('dialog', { name: 'Annotate selection' }).locator('.annotation-quote'),
      ).toHaveAttribute('title', 'Exact selected text');
      await expect(page.getByText(text.selectionModeHint, { exact: true })).toHaveCount(0);
      await input.fill('Retain this selection draft');
      // C in the composer is text, not the mode's shortcut.
      await input.press('c');
      await expect(mode).toHaveAttribute('aria-pressed', 'true');
      const modeBox = (await mode.boundingBox())!;
      const windowBox = (await page
        .getByRole('dialog', { name: 'Annotate selection' })
        .boundingBox())!;
      const headerBox = (await page.locator('.tmt-ui-topbar:visible').boundingBox())!;
      expect(modeBox.y).toBeGreaterThanOrEqual(headerBox.y + headerBox.height);
      expect(
        modeBox.y + modeBox.height <= windowBox.y ||
          modeBox.y >= windowBox.y + windowBox.height ||
          modeBox.x + modeBox.width <= windowBox.x ||
          modeBox.x >= windowBox.x + windowBox.width,
      ).toBe(true);
      if (captureForReview)
        await page.screenshot({ path: capturePath(`1923-discussion-${width}-${theme}.png`) });
      const originalDraft = await input.textContent();
      await page
        .getByRole('dialog', { name: 'Annotate selection' })
        .getByRole('button', { name: 'Cancel', exact: true })
        .click();
      await expect(mode).toHaveAttribute('aria-pressed', 'true');
      if (width === 390) {
        await commentsClose(page, 'discussion').click();
        await expect(commentsRegion(page)).toBeHidden();
      }
      await frame.locator('#selected').click();
      await expect(input).toHaveText(originalDraft!);
      expect((await run(page, 'proof')).sends).toEqual([]);
      await page
        .getByRole('dialog', { name: 'Annotate selection' })
        .getByRole('button', { name: 'Cancel', exact: true })
        .click();
      // A phone's Comments sheet stays over the page until the reader closes it too (#7026).
      if (width === 390) await commentsClose(page, 'discussion').click();
      // Still in the mode: the next click annotates without turning it on again.
      await expect(mode).toHaveAttribute('aria-pressed', 'true');
      if (width === 1440) {
        await (await pageAction(page, 'Source')).click();
        await expect(openPanel(page)).toHaveCount(1);
        // The rail stays at the window's end, under the Source drawer; the mode stays on (#7026).
        await expect(mode).toHaveAttribute('aria-pressed', 'true');
        if (captureForReview)
          await page.screenshot({ path: capturePath(`1923-panel-${width}-${theme}.png`) });
        await page.getByRole('button', { name: 'Close Source', exact: true }).click();
      }
      await run(
        page,
        'change',
        '<p id="selected">Exact selected text</p><div id="empty" style="width:80px;height:80px"></div>',
      );
      await expect(frame.locator('#empty')).toBeVisible();
      await frame.locator('#empty').click();
      await expect(frame.getByRole('status')).toHaveText('Select some text to comment');
      await expect(page.getByRole('dialog', { name: 'Annotate selection' })).toHaveCount(0);
      if (captureForReview)
        await page.screenshot({ path: capturePath(`1923-textless-${width}-${theme}.png`) });
      expect((await run(page, 'proof')).sends).toEqual([]);
      await frame.locator('#selected').hover();
      await expect(frame.getByRole('status')).toHaveCount(0);
      await frame.locator('#selected').click();
      await expect(input).toHaveText(originalDraft!);
    });
  }

test('reselecting text keeps the drag active until release, with and without selection mode', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const selectionMode of [false, true])
    await test.step(`selection mode ${selectionMode}`, async () => {
      await load(page);
      await run(page, 'mount');
      await run(
        page,
        'change',
        '<p id="first" style="display:inline-block">First selected passage.</p><p id="second" style="display:inline-block">Another selected passage.</p>',
      );
      const frame = page.frameLocator('#ask-page-fixture iframe');
      const first = frame.locator('#first');
      const second = frame.locator('#second');
      if (selectionMode) await (await selectionAction(page)).click();
      await first.evaluate((node) => {
        const range = node.ownerDocument.createRange();
        range.selectNodeContents(node);
        node.ownerDocument.getSelection()?.removeAllRanges();
        node.ownerDocument.getSelection()?.addRange(range);
      });
      const painted = () =>
        second.evaluate(
          () =>
            new Promise<void>((resolve) =>
              requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
            ),
        );
      await painted();
      const box = (await second.boundingBox())!;
      await page.mouse.move(box.x + 1, box.y + box.height / 2);
      await page.mouse.down();
      try {
        // The new press collapses the old range before the pointer starts extending it.
        expect(
          await second.evaluate((node) => node.ownerDocument.getSelection()?.isCollapsed),
        ).toBe(true);
        await painted();
        await page.mouse.move(box.x + box.width - 1, box.y + box.height / 2, { steps: 8 });
        await painted();
        expect(
          await second.evaluate((node) => node.ownerDocument.getSelection()?.toString()),
        ).not.toBe('');
        if (!selectionMode) await expect(page.getByTestId('selection-ask')).toBeHidden();
      } finally {
        await page.mouse.up();
      }
      if (selectionMode)
        await expect(
          page
            .getByRole('dialog', { name: 'Annotate selection' })
            .getByRole('combobox', { name: 'Message' }),
        ).toBeFocused();
      else await expect(page.getByTestId('selection-ask')).toBeVisible();
      expect((await run(page, 'proof')).sends).toEqual([]);
    });
});

test('selection mode stays as it was after a drag or a completed selection opens a comment, until a second Escape', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const gesture of ['drag', 'completed selection C'] as const)
    await test.step(`${gesture}`, async () => {
      await load(page);
      await run(page, 'mount');
      const mode = page.locator('.tmt-side-rail').getByRole('button', {
        name: 'Selection mode',
        exact: true,
      });
      const target = page.frameLocator('#ask-page-fixture iframe').locator('#selected');
      await expect(target).toBeVisible();
      if (gesture === 'drag') await (await selectionAction(page)).click();
      const box = (await target.boundingBox())!;
      await page.mouse.move(box.x + 1, box.y + box.height / 2);
      await page.mouse.down();
      await page.mouse.move(box.x + box.width - 1, box.y + box.height / 2, { steps: 8 });
      await page.mouse.up();
      if (gesture === 'completed selection C') await page.keyboard.press('c');
      const input = page
        .getByRole('dialog', { name: 'Annotate selection' })
        .getByRole('combobox', { name: 'Message' });
      await expect(input).toBeFocused();
      // Opening a comment leaves the mode as it was (#6725): annotating block after block needs no
      // toggle each time.
      const pressed = () =>
        gesture === 'drag'
          ? expect(mode).toHaveAttribute('aria-pressed', 'true')
          : expect(mode).toHaveCount(0);
      await pressed();
      await expect(page.getByText(text.selectionModeHint, { exact: true })).toHaveCount(0);
      await input.press('Escape');
      await expect(page.getByRole('dialog', { name: 'Annotate selection' })).toHaveCount(0);
      await pressed();
      if (gesture === 'drag') {
        // The mode still annotates the next click, and that window stays. Escape then steps back one
        // layer at a time: the window, the Comments it opened, then the mode.
        await target.click();
        const window = page.getByRole('dialog', { name: 'Annotate selection' });
        await expect(window).toHaveCount(1);
        await page.keyboard.press('Escape');
        await expect(window).toHaveCount(0);
        await expect(commentsRegion(page)).toBeVisible();
        await expect(mode).toHaveAttribute('aria-pressed', 'true');
        await page.keyboard.press('Escape');
        await expect(commentsRegion(page)).toHaveCount(0);
        await expect(mode).toHaveAttribute('aria-pressed', 'true');
        await page.keyboard.press('Escape');
        await expect(mode).toHaveCount(0);
      }
      await target.click();
      await expect(page.getByRole('dialog', { name: 'Annotate selection' })).toHaveCount(0);
      expect((await run(page, 'proof')).sends).toEqual([]);
    });
});

// A page with no heading draws no outline but keeps the strip's lane (#6951), so its centred column
// stays put too.
// A wide screen's side menu is always the collapsed rail (#6997).
test('an open Discussion leaves the low block comment reachable at each width, theme and heading', async ({
  page,
}) => {
  test.setTimeout(7 * 30_000);
  stepped.add(page);
  for (const [width, theme, headings] of [
    [1280, 'light', true],
    [1440, 'light', true],
    [1280, 'light', false],
    [1440, 'dark', true],
    [390, 'light', true],
    [390, 'dark', true],
    [2200, 'light', true],
  ] as const)
    await test.step(`${width} ${theme}${headings ? '' : ' and no heading'}`, async () => {
      const collapsed = width > 900;
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await load(page);
      if (collapsed) await page.mouse.move(width / 2, 450);
      await run(page, 'mount', {
        structuredOutline: true,
        commentOnly: true,
        headingless: !headings,
      });
      await run(page, 'seedStructuredDiscussion');
      const stage = page.locator('.structured-page-stage');
      const first = stage.getByRole('button', { name: 'Open comment 1', exact: true });
      const low = stage.getByRole('button', { name: 'Open comment 2', exact: true });
      const discussion = page.locator(
        '.tmt-side-panel:not([hidden]) [role="tabpanel"]:not([hidden]):has(.discussion-region[data-panel="comments"])',
      );
      await expect(first).toBeVisible();
      const strip = page.locator('.page-outline[data-strip] .page-outline-strip');
      if (collapsed) {
        await expect(page.locator('.tmt-ui-shell')).not.toHaveAttribute('data-nav-open');
        await expect(strip).toHaveCount(headings ? 1 : 0);
      }
      const before = (await stage.boundingBox())!;
      // A marker opens in the document. The Comments list opens the same thread in the panel.
      await first.click();
      const inline = stage.locator('.inline-discussion');
      await expect(inline.getByText('Comment on paragraph 0.', { exact: true })).toBeVisible();
      await expect(
        stage.locator(`[data-block-id="${id(102)}"] + .inline-discussion`),
      ).toBeVisible();
      await expect(discussion).toHaveCount(0);
      await inline.getByRole('button', { name: 'Close (Esc)' }).click();
      await expect(first).toBeFocused();
      await (await commentsAction(page)).click();
      await openCard(page, 'Comment on paragraph 0.');
      await expect(discussion.getByText('Comment on paragraph 0.', { exact: true })).toBeVisible();
      const card = (await discussion.boundingBox())!;
      if (width === 390) {
        // The phone's sheet lies over the page: the stage keeps its place and width.
        const after = (await stage.boundingBox())!;
        expect(after.x).toBeCloseTo(before.x, 0);
        expect(after.width).toBeCloseTo(before.width, 0);
      }
      if (collapsed) {
        // From 1280px the panel pushes the page: the stage, its marker lane and the outline strip all
        // end before the panel (#7026).
        const after = (await stage.boundingBox())!;
        expect(after.x + after.width).toBeLessThanOrEqual(card.x + 0.5);
        if (headings) {
          const outlineStrip = (await strip.boundingBox())!;
          expect(outlineStrip.x + outlineStrip.width).toBeLessThanOrEqual(card.x + 0.5);
        }
      }
      // On desktop the marker stays vertically alongside the card. A phone's Comments sheet covers all
      // but the bar's strip of the page, so the reader closes it and scrolls the marker into view (#7026).
      if (width === 390) await commentsClose(page, 'discussion').click();
      const target = width === 390 ? 450 : card.y + card.height / 2;
      await low.evaluate((button, y) => {
        const box = button.getBoundingClientRect();
        window.scrollBy({ top: box.top + box.height / 2 - y, behavior: 'instant' });
      }, target);
      await expect(low).toBeInViewport();
      if ((width === 1440 || width === 390) && headings) {
        if (captureForReview)
          await page.screenshot({
            path: capturePath(
              `6832-discussion-${width}-${theme}${collapsed ? '-collapsed' : ''}.png`,
            ),
          });
      }
      const hit = await low.evaluate((button) => {
        const box = button.getBoundingClientRect();
        const target = document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2);
        return {
          marker: target === button,
          target: target?.closest('button, a, [role], [class]')?.outerHTML.slice(0, 160),
          at: box.toJSON(),
          stage: button.closest('.structured-page-stage')?.getBoundingClientRect().toJSON(),
        };
      });
      expect(hit.marker, JSON.stringify({ ...hit, card })).toBe(true);
      if (collapsed) expect(hit.at.right).toBeLessThan(card.x);
      await low.click();
      await expect(
        stage.locator(`[data-block-id="${id(106)}"] + .inline-discussion`),
      ).toBeVisible();
      await expect(inline.getByText('Comment on paragraph 1.', { exact: true })).toBeVisible();
      await expect(discussion).toHaveCount(0);
      await expect(low).toHaveAttribute('data-colab-selected', '');
    });
});

for (const width of [1440, 1280, 1024, 390]) {
  test(`structured rows share a stable comment measure at ${width}px`, async ({ page }) => {
    const quote = 'Measure the release quote.';
    await page.setViewportSize({ width, height: 900 });
    if (width === 1280 || width === 1024)
      await page.addInitScript(() => localStorage.setItem('tmt:colab:outline-pin', 'pinned'));
    await page.goto(fixturePage);
    await run(page, 'mount', {
      structuredOutline: true,
      commentOnly: true,
      commentMeasureQuote: quote,
    });
    const stage = page.locator('.structured-page-stage');
    const paragraph = stage.locator(`[data-block-id="${id(102)}"]`);
    await expect(paragraph).toContainText(quote);
    await expect(page.locator('.tmt-side-rail')).toBeVisible();
    if (width === 1280 || width === 1024) {
      const outline = page.getByRole('navigation', { name: 'Page outline' });
      await expect(outline).toHaveAttribute('data-inline-pinned', '');
      await expect(
        outline.getByRole('button', { name: 'Collapse outline column', exact: true }),
      ).toBeVisible();
    }
    const rows = stage.locator('.tmt-block-doc-body > .tmt-block[data-kind]');
    const measureRows = () =>
      rows.evaluateAll((blocks) =>
        blocks.map((block) => {
          const box = block.getBoundingClientRect();
          const style = getComputedStyle(block);
          return {
            id: (block as HTMLElement).dataset.blockId,
            kind: (block as HTMLElement).dataset.kind,
            start: box.left + parseFloat(style.borderLeftWidth) + parseFloat(style.paddingLeft),
            end: box.right - parseFloat(style.borderRightWidth) - parseFloat(style.paddingRight),
          };
        }),
      );
    const measureQuote = () =>
      paragraph.evaluate((block, exact) => {
        const walker = document.createTreeWalker(block, NodeFilter.SHOW_TEXT);
        for (let node = walker.nextNode(); node; node = walker.nextNode()) {
          const start = node.textContent?.indexOf(exact) ?? -1;
          if (start < 0) continue;
          const range = document.createRange();
          range.setStart(node, start);
          range.setEnd(node, start + exact.length);
          const first = range.getClientRects()[0]!;
          return { x: first.x, line: first.y - block.getBoundingClientRect().y };
        }
        throw new Error('The exact quote has no rendered line');
      }, quote);
    // The question is drawn after the text of the page.
    await expect(rows.and(stage.locator('[data-kind="question"]')).first()).toBeVisible();
    const before = await measureRows();
    expect(new Set(before.map(({ kind }) => kind))).toEqual(
      new Set(['text', 'heading', 'list-item', 'todo', 'question']),
    );
    const anchor = await measureQuote();
    expect(anchor.line).toBeGreaterThan(24);
    await paragraph.hover({ position: { x: 40, y: 12 } });
    expect.soft(await measureRows(), 'hover preserves all row measures').toEqual(before);
    expect.soft(await measureQuote(), 'hover preserves the anchored line').toEqual(anchor);

    await run(page, 'seedStructuredDiscussion', { quote });
    const marker = paragraph.getByRole('button', { name: 'Open comment 1', exact: true });
    const fallbackBlock = stage.locator(`[data-block-id="${id(106)}"]`);
    const fallback = fallbackBlock.getByRole('button', { name: 'Open comment 2', exact: true });
    await expect(marker).toBeAttached();
    await expect(fallback).toBeAttached();
    await page.evaluate(
      () =>
        new Promise<void>((resolve) =>
          requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
        ),
    );
    const marked = await measureRows();
    expect.soft(marked, 'adding markers preserves all row measures').toEqual(before);
    const common = marked[0]!;
    for (const row of marked) {
      expect.soft(Math.abs(row.start - common.start), `${row.kind} start`).toBeLessThanOrEqual(0.5);
      expect.soft(Math.abs(row.end - common.end), `${row.kind} end`).toBeLessThanOrEqual(0.5);
    }
    const markedQuote = await measureQuote();
    expect.soft(markedQuote, 'adding a marker preserves the anchored line').toEqual(anchor);
    const markerBox = (await marker.boundingBox())!;
    const fallbackBox = (await fallback.boundingBox())!;
    if (width === 1280 || width === 1024) {
      const rail = (await page.locator('.tmt-side-rail').boundingBox())!;
      expect(markerBox.x - common.end).toBeCloseTo(4, 0);
      expect(markerBox.width).toBe(24);
      expect(rail.x - markerBox.x - markerBox.width).toBeGreaterThanOrEqual(40);
    }
    const quotedRow = (await paragraph.boundingBox())!;
    const fallbackRow = (await fallbackBlock.boundingBox())!;
    expect
      .soft(Math.abs(markerBox.x - fallbackBox.x), 'markers share one lane')
      .toBeLessThanOrEqual(1);
    expect
      .soft(markerBox.x, 'the lane is outside the text measure')
      .toBeGreaterThanOrEqual(common.end);
    expect
      .soft(Math.abs(markerBox.y - quotedRow.y - markedQuote.line), 'quote line')
      .toBeLessThanOrEqual(2);
    expect
      .soft(Math.abs(fallbackBox.y - fallbackRow.y), 'whole-block fallback')
      .toBeLessThanOrEqual(2);

    if (process.env.COLAB_CAPTURE_DIR) {
      await page.evaluate(
        (y) => window.scrollBy(0, y - innerHeight / 3),
        quotedRow.y + markedQuote.line,
      );
      await page.screenshot({ path: capturePath(`7099-comment-lane-${width}.png`) });
    }

    await run(page, 'seedStructuredDiscussion', { quote, resolved: true });
    await expect(marker).toHaveCount(0);
    await expect(fallback).toHaveCount(0);
    expect(await measureRows(), 'resolving preserves all row measures').toEqual(before);
    expect(await measureQuote(), 'resolving preserves the anchored line').toEqual(anchor);
  });
}

// The column outline with its toggle lives below the wide breakpoint: from 901px the always-collapsed
// side menu (#6997) turns it into the strip.
test('structured page outline navigates headings and remembers collapse at each width', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const width of [900, 390])
    await test.step(`${width}`, async () => {
      await page.setViewportSize({ width, height: 900 });
      await load(page);
      await run(page, 'mount', { structuredOutline: true });
      const outline = page.getByRole('navigation', { name: 'Page outline' });
      await expect(outline).toBeVisible();
      const toggle = outline.locator('.page-outline-toggle');
      if (width === 900) {
        await page.setViewportSize({ width: 390, height: 900 });
        await expect(toggle).toHaveAttribute('aria-expanded', 'false');
        await page.setViewportSize({ width: 900, height: 900 });
        await expect(toggle).toHaveAttribute('aria-expanded', 'true');
        const stage = page.locator('.structured-page-stage');
        const expanded = (await stage.boundingBox())!;
        const control = (await toggle.boundingBox())!;
        // The outline starts level with the page title row, not with the first block (#6470).
        const title = (await page.locator('.page-mobile-title h1').boundingBox())!;
        // Sections are progress (#6619): each counted heading keeps its mark and count; total count
        // and page meter are removed (#7108).
        await expect(toggle.locator('.page-outline-progress')).toHaveCount(0);
        await expect(outline.locator('.page-outline-meter')).toHaveCount(0);
        // Each counted row has one continuous bar and its count (#6997), the word for a screen reader
        // when it says more; the waiting section keeps its real count beside its "? 1".
        await expect(outline.locator('.page-outline-section-count')).toHaveText([
          '3/4, In progress',
          '2/2, Done',
          '0/1, Needs you',
        ]);
        await expect(outline.locator('.page-outline-list .tmt-ui-progress-bar')).toHaveCount(3);
        await expect(outline.locator('.page-outline-list .page-outline-questions')).toHaveCount(1);
        await expect(outline.locator('.page-outline-meter')).toHaveCount(0);
        await expect(outline.locator('.page-outline-progress')).toHaveCount(0);
        expect(Math.abs(control.y - title.y)).toBeLessThanOrEqual(4);
        expect(control.x + control.width).toBeLessThanOrEqual(title.x);
        // The page counts its sections from its own blocks (#6687): a to-do checked and a heading
        // marked done elsewhere show at once, while the serve's facts still say 3/4.
        const change = (block: number, props: Record<string, unknown>) =>
          run(page, 'setStructuredProps', { block, props });
        await change(901, { checked: true });
        // Progress is mechanical (#6997): every to-do checked says 4/4 and names Done in words.
        await expect(outline.locator('.page-outline-section-count').first()).toHaveText(
          '4/4, Done',
        );
        // A heading an older page marked done by hand counts nothing (#6997): progress is counted.
        await change(105, { progress: 'done' });
        await expect(outline.locator('.page-outline-section-count').last()).toHaveText(
          '0/1, Needs you',
        );
        await change(901, { checked: false });
        await change(105, { progress: null });
        await expect(outline.locator('.page-outline-section-count').first()).toHaveText(
          '3/4, In progress',
        );
        // A long section title keeps two lines in the outline, then an ellipsis; the row names it whole.
        const long = 'Decisions on the hosted reader, the pairing door and every rollout step';
        await run(page, 'setStructuredProps', { block: 105, props: {}, text: long });
        const longRow = outline.getByRole('button', { name: new RegExp(`^${long}`) });
        await expect(longRow).toHaveAttribute('title', long);
        const lines = await longRow
          .locator('.page-outline-title')
          .evaluate(
            (node) =>
              node.getBoundingClientRect().height / parseFloat(getComputedStyle(node).lineHeight),
          );
        expect(lines).toBeLessThanOrEqual(2.05);
        await toggle.click();
        await expect(toggle).toHaveAttribute('aria-expanded', 'false');
        // The 34px outline leaves a wider track. Center the stage in that track, up to 960px,
        // while the toggle stays in place and the title follows the stage's starting edge.
        const closed = (await toggle.boundingBox())!;
        expect([closed.x, closed.y, closed.width]).toEqual([control.x, control.y, 34]);
        const grid = await stage.locator('..').evaluate((node) => ({
          width: node.getBoundingClientRect().width,
          left: node.getBoundingClientRect().left,
          gap: parseFloat(getComputedStyle(node).columnGap),
        }));
        const inset = closed.width + grid.gap;
        const trackWidth = grid.width - inset;
        const columnWidth = Math.min(960, trackWidth);
        const columnStart = grid.left + inset + (trackWidth - columnWidth) / 2;
        await expect.poll(async () => (await stage.boundingBox())!.x).toBeCloseTo(columnStart, 0);
        expect((await stage.boundingBox())!.width).toBeCloseTo(columnWidth, 0);
        await expect(toggle).toHaveAccessibleName(/^Outline( · |$)/);
        const titleX = (await page.locator('.page-mobile-title h1').boundingBox())!.x;
        expect(titleX - columnStart).toBeCloseTo(title.x - expanded.x, 0);
        // A click draws no focus frame, even after a key press such as a shortcut's modifier.
        await page.keyboard.press('Shift');
        await expect(toggle).toHaveCSS('outline-style', 'none');
        await page.evaluate(() => window.scrollTo(0, 500));
        await expect(toggle).toBeInViewport();
        await toggle.click();
        await expect(toggle).toHaveAttribute('aria-expanded', 'true');
        await expect.poll(async () => (await stage.boundingBox())!.width).toBe(expanded.width);
      }
      if (width === 390) await toggle.click();
      await expect(outline.getByRole('button', { name: 'Details' })).toBeVisible();
      await outline.getByRole('button', { name: 'Details' }).click();
      if (width === 390) {
        await expect(toggle).toContainText('Details');
        // The phone bar shows the current section's progress (#6953): Details has both to-dos done.
        await expect(toggle.locator('.page-outline-count')).toHaveText('2/2');
        await expect(toggle.locator('.page-outline-count .tmt-ui-progress-bar')).toHaveCount(1);
        const heading = page
          .locator('.structured-page-stage')
          .getByRole('heading', { name: 'Details' });
        await expect(heading).toBeInViewport();
        const headingBox = (await heading.boundingBox())!;
        const outlineBox = (await outline.boundingBox())!;
        expect(headingBox.y).toBeGreaterThanOrEqual(outlineBox.y + outlineBox.height - 1);
      } else
        await expect(outline.getByRole('button', { name: 'Details' })).toHaveAttribute(
          'aria-current',
          'location',
        );
      if (width !== 390) await toggle.click();
      await expect(toggle).toHaveAttribute('aria-expanded', 'false');
      await run(page, 'mount', { structuredOutline: true });
      await expect(
        page.getByRole('navigation', { name: 'Page outline' }).locator('.page-outline-toggle'),
      ).toHaveAttribute('aria-expanded', 'false');
      if (width === 900) {
        // A list longer than the window scrolls inside the outline, which ends at the window's
        // bottom edge, and fades out while more of it is below.
        await run(page, 'mount', { structuredOutline: true, outlineSections: 30 });
        await toggle.click();
        const list = outline.locator('.page-outline-list');
        expect(
          (await outline.boundingBox())!.y + (await outline.boundingBox())!.height,
        ).toBeLessThanOrEqual(900);
        await expect(list).toHaveAttribute('data-more', 'true');
        await list.evaluate((node) => node.scrollTo(0, node.scrollHeight));
        await expect(list).not.toHaveAttribute('data-more');
      }
      await run(page, 'mount', { structured: true });
      await expect(page.getByRole('navigation', { name: 'Page outline' })).toHaveCount(0);
    });
});

// #7419. A jump from the outline is one scroll, and blocks above the heading can still change their
// height after it: a mockup that draws late grows, a question that is handled or answered shrinks.
// The block just above the heading is in view under the bar, where the browser keeps that block
// still and lets the heading go, so the outline holds the heading until the person scrolls.
const blockTop = (page: Page, block: number) =>
  page
    .locator(`.structured-page-stage [data-block-id="${id(block)}"]`)
    .evaluate((node) => node.getBoundingClientRect().top);
const blockHeight = (page: Page, block: number) =>
  page
    .locator(`.structured-page-stage [data-block-id="${id(block)}"]`)
    .evaluate((node) => node.getBoundingClientRect().height);
// Two frames: the layout that follows a change has been drawn.
const drawn = (page: Page) =>
  page.evaluate(
    () =>
      new Promise<void>((done) => requestAnimationFrame(() => requestAnimationFrame(() => done()))),
  );
async function chooseInOutline(page: Page, width: number, title: RegExp, keyboard = false) {
  const outline = page.getByRole('navigation', { name: 'Page outline' });
  await expect(outline).toBeVisible();
  if (width === 390) await outline.locator('.page-outline-toggle').click();
  else await outline.locator('.page-outline-strip').hover();
  // The phone bar's toggle names the current section too: the row is in the list.
  const row = outline.locator('.page-outline-list').getByRole('button', { name: title });
  if (keyboard) {
    await row.focus();
    await page.keyboard.press('Enter');
  } else await row.click();
}
// The outline's mark for the current section: the phone bar names it, the strip marks its bar.
async function expectCurrent(page: Page, width: number, title: string, index: number) {
  const outline = page.getByRole('navigation', { name: 'Page outline' });
  if (width === 390) await expect(outline.locator('.page-outline-toggle')).toContainText(title);
  else
    await expect(outline.locator('.page-outline-bar[data-current]')).toHaveAttribute(
      'data-outline-index',
      String(index),
    );
}
test('an outline jump holds its heading while the blocks above change height at each width', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    await test.step(`${width}`, async () => {
      await page.setViewportSize({ width, height: 900 });
      await load(page);
      await run(page, 'mount', { structuredOutline: true, outlineSections: 10 });
      // Section 6's heading is block 111; the block just above it is section 5's paragraph, 110.
      await chooseInOutline(page, width, /^Section 6/);
      await expect.poll(() => blockTop(page, 111)).toBeLessThan(200);
      // The pointer leaves the outline for the page, as it does to read.
      await page.mouse.move(width - 5, 880);
      await drawn(page);
      const landed = await blockTop(page, 111);
      // The heading is at the top of the view, under the bar, and the block above ends in view.
      expect(landed).toBeGreaterThan(0);
      expect((await blockTop(page, 110)) + (await blockHeight(page, 110))).toBeGreaterThan(0);
      // Section 6 is the sixth heading, and the current one.
      await expectCurrent(page, width, 'Section 6', 5);
      const height = await blockHeight(page, 110);
      await run(page, 'setStructuredProps', {
        block: 110,
        props: {},
        text: `${'Section 5 section. '.repeat(100)}${'A late block grows. '.repeat(300)}`,
      });
      await expect.poll(() => blockHeight(page, 110)).toBeGreaterThan(height + 500);
      await drawn(page);
      expect(Math.abs((await blockTop(page, 111)) - landed)).toBeLessThanOrEqual(1);
      // The heading the person chose is still the current one, not the section whose block grew.
      await expectCurrent(page, width, 'Section 6', 5);
      await run(page, 'setStructuredProps', { block: 110, props: {}, text: 'Short.' });
      await expect.poll(() => blockHeight(page, 110)).toBeLessThan(height - 100);
      await drawn(page);
      expect(Math.abs((await blockTop(page, 111)) - landed)).toBeLessThanOrEqual(1);
      await expectCurrent(page, width, 'Section 6', 5);
      // Two blocks above (section 5's heading, block 109, out of view) the browser itself keeps the
      // view still by scrolling the window. The hold follows that and adds nothing to it.
      const anchored = await page.evaluate(() => scrollY);
      const title = await blockHeight(page, 109);
      await run(page, 'setStructuredProps', {
        block: 109,
        props: {},
        text: 'Section 5 with a long title. '.repeat(60),
      });
      await expect.poll(() => blockHeight(page, 109)).toBeGreaterThan(title + 100);
      await drawn(page);
      expect(Math.abs((await blockTop(page, 111)) - landed)).toBeLessThanOrEqual(1);
      const grown = (await blockHeight(page, 109)) - title;
      expect(Math.abs((await page.evaluate(() => scrollY)) - anchored - grown)).toBeLessThanOrEqual(
        1,
      );
      // The hold is still there after it: the block just above grows again.
      await run(page, 'setStructuredProps', {
        block: 110,
        props: {},
        text: 'A late block grows again. '.repeat(200),
      });
      await expect.poll(() => blockHeight(page, 110)).toBeGreaterThan(200);
      await drawn(page);
      expect(Math.abs((await blockTop(page, 111)) - landed)).toBeLessThanOrEqual(1);
      await expectCurrent(page, width, 'Section 6', 5);
      // The person's own scroll ends the hold: the heading goes with the page from then on.
      await page.mouse.move(width / 2, 450);
      await page.mouse.wheel(0, 300);
      await expect.poll(() => blockTop(page, 111)).toBeLessThan(landed - 250);
      const scrolled = await page.evaluate(() => scrollY);
      await run(page, 'setStructuredProps', {
        block: 102,
        props: {},
        text: 'A block far above grows. '.repeat(400),
      });
      await drawn(page);
      expect(await blockTop(page, 111)).toBeLessThan(landed - 250);
      expect(await page.evaluate(() => scrollY)).toBeGreaterThanOrEqual(scrolled);
      // So does a scroll with no wheel, touch or key (the scrollbar), after a new jump.
      await chooseInOutline(page, width, /^Section 6/);
      await expect.poll(async () => Math.abs((await blockTop(page, 111)) - landed)).toBeLessThan(2);
      await drawn(page);
      await page.evaluate(() => scrollBy({ top: -120, behavior: 'instant' }));
      await expect.poll(() => blockTop(page, 111)).toBeGreaterThan(landed + 100);
      await drawn(page);
      const dragged = await blockTop(page, 111);
      const before = await blockHeight(page, 110);
      await run(page, 'setStructuredProps', {
        block: 110,
        props: {},
        text: 'After the scrollbar, the block above grows. '.repeat(300),
      });
      await expect.poll(() => blockHeight(page, 110)).toBeGreaterThan(before + 200);
      await drawn(page);
      expect(await blockTop(page, 111)).toBeGreaterThan(dragged + 200);
    });
});

test('an outline jump holds its heading when the question above it is handled at each width', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    await test.step(`${width}`, async () => {
      await page.setViewportSize({ width, height: 900 });
      await load(page);
      await run(page, 'mount', { structuredOutline: true, outlineSections: 10 });
      // Section 4's heading is block 107; the waiting question, block 921, ends the section above it.
      await chooseInOutline(page, width, /^Section 4/);
      await expect.poll(() => blockTop(page, 107)).toBeLessThan(200);
      await drawn(page);
      const landed = await blockTop(page, 107);
      const height = await blockHeight(page, 921);
      await run(page, 'handleQuestions');
      await expect.poll(() => blockHeight(page, 921)).toBeLessThan(height - 20);
      await drawn(page);
      expect(Math.abs((await blockTop(page, 107)) - landed)).toBeLessThanOrEqual(1);
      // Section 4 is the fourth heading.
      await expectCurrent(page, width, 'Section 4', 3);
    });
});

// #7419. Answering a question takes its focused control away, and the redraw that follows gives
// focus back to the selected block, which can be far away: that focus must not scroll the page.
test('answering a question keeps it in place while a far block is selected at each width', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    await test.step(`${width}`, async () => {
      await page.setViewportSize({ width, height: 900 });
      await load(page);
      await run(page, 'mount', {
        structuredOutline: true,
        outlineSections: 8,
        selectOutlineBlocks: true,
        creator: true,
      });
      // A keyboard choice in the outline focuses Section 8's heading (block 115), which selects it.
      await chooseInOutline(page, width, /^Section 8/, true);
      const selected = page.locator(`.structured-page-stage [data-block-id="${id(115)}"]`);
      await expect(selected).toHaveAttribute('data-selected', '');
      const question = page.locator(`.structured-page-stage [data-block-id="${id(921)}"]`);
      await question.evaluate((node) =>
        node.scrollIntoView({ block: 'center', behavior: 'instant' }),
      );
      await expect(question).toBeInViewport();
      const field = question.getByRole('textbox', { name: 'Your answer', exact: true });
      await field.click();
      await field.fill('Yes, this week.');
      await drawn(page);
      const before = await blockTop(page, 921);
      const at = await page.evaluate(() => scrollY);
      await question.getByRole('button', { name: 'Send', exact: true }).click();
      await expect(question.locator('.tmt-block-question-change')).toBeVisible();
      await drawn(page);
      expect(Math.abs((await blockTop(page, 921)) - before)).toBeLessThanOrEqual(1);
      expect(await page.evaluate(() => scrollY)).toBe(at);
      await expect(selected).not.toBeInViewport();
      // Focus stays on the question: its in-place Change answer button, where the next key starts.
      await expect(question.locator('.tmt-block-question-change')).toBeFocused();
    });
});

// #7419. While the person types in a block, the page is theirs: a held jump lets go instead of
// scrolling the page under the caret.
test('an outline jump lets go while the person types in a block at each width', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    await test.step(`${width}`, async () => {
      await page.setViewportSize({ width, height: 900 });
      await load(page);
      await run(page, 'mount', { structuredOutline: true, outlineSections: 10, creator: true });
      // Section 6's heading is block 111; the block just above it is section 5's paragraph, 110.
      await chooseInOutline(page, width, /^Section 6/);
      await expect.poll(() => blockTop(page, 111)).toBeLessThan(200);
      await drawn(page);
      const landed = await blockTop(page, 111);
      // The person's caret is in a block's field (the question's answer, block 921), put there
      // without a key or a scroll.
      const field = page
        .locator(`.structured-page-stage [data-block-id="${id(921)}"]`)
        .getByRole('textbox', { name: 'Your answer', exact: true });
      await field.evaluate((node: HTMLElement) => node.focus({ preventScroll: true }));
      await expect(field).toBeFocused();
      const at = await page.evaluate(() => scrollY);
      const height = await blockHeight(page, 110);
      await run(page, 'setStructuredProps', {
        block: 110,
        props: {},
        text: `${'Section 5 section. '.repeat(100)}${'A late block grows. '.repeat(300)}`,
      });
      await expect.poll(() => blockHeight(page, 110)).toBeGreaterThan(height + 500);
      await drawn(page);
      expect(await page.evaluate(() => scrollY)).toBe(at);
      expect(await blockTop(page, 111)).toBeGreaterThan(landed + 500);
    });
});

// A page of blocks keeps its outline's place (#6951): one heading shows the outline, and a page with
// no heading keeps the place empty, so the block column and the title start where they do on a page
// of three sections, in the strip's lane of the always-collapsed side menu (#6997), whether the
// reader left the outline open or closed.
for (const outline of ['open', 'closed'] as const)
  test(`a page of blocks keeps its column with one heading or none, outline ${outline}`, async ({
    page,
  }) => {
    await page.addInitScript(
      (outline) => localStorage.setItem('tmt:colab:outline', outline),
      outline,
    );
    await page.emulateMedia({ reducedMotion: 'reduce' });
    const place = async (width: number, outlineSections: number, headingless = false) => {
      await page.setViewportSize({ width, height: 900 });
      await page.goto(fixturePage);
      await page.mouse.move(width / 2, 450);
      await run(page, 'mount', { structuredOutline: true, outlineSections, headingless });
      const stage = page.locator('.structured-page-stage');
      await expect(stage.getByText('Overview section.', { exact: false }).first()).toBeVisible();
      const nav = page.getByRole('navigation', { name: 'Page outline' });
      await expect(nav).toHaveCount(headingless ? 0 : 1);
      // The outline's control: the strip beside the collapsed side menu.
      if (!headingless)
        await expect(nav.locator('.page-outline-strip, .page-outline-toggle')).toBeVisible();
      await expect(page.locator('.tmt-ui-shell')).not.toHaveAttribute('data-nav-open');
      const box = (await stage.boundingBox())!;
      const title = (await page.locator('.page-mobile-title h1').boundingBox())!;
      return { stage: [box.x, box.width], title: title.x };
    };
    for (const width of [1440, 1280]) {
      const withOutline = await place(width, 3);
      expect(await place(width, 1)).toEqual(withOutline);
      expect(await place(width, 3, true)).toEqual(withOutline);
    }
  });

for (const width of [1280, 1440, 1920, 2560])
  test(`a long page title aligns with the column beside the outline strip at ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto(fixturePage);
    await page.mouse.move(width / 2, 450);
    const pageTitle =
      'Release plan for the hosted reader, the pairing door, the collapsed outline strip, the phone bar and every rollout step that follows them';
    await run(page, 'mount', { structuredOutline: true, pageTitle });
    const strip = page.locator('.page-outline-strip');
    await expect(strip).toBeVisible();
    const title = page.locator('.page-mobile-title h1');
    await expect(title).toContainText(pageTitle);
    const lines = await title.evaluate(
      (node) => node.getBoundingClientRect().height / parseFloat(getComputedStyle(node).lineHeight),
    );
    // The title wraps (two lines here, three with Linux's wider fonts), so its end is reached.
    expect(Math.round(lines)).toBeGreaterThanOrEqual(2);
    // The title and its actions share the text column, with the strip in the right rail.
    const box = (await title.boundingBox())!;
    const column = (await page.locator('.structured-page-stage').boundingBox())!;
    const actions = (await page.locator('.page-title-row > .page-header-actions').boundingBox())!;
    expect(box.x).toBe(column.x + 56);
    expect(box.x + box.width).toBeLessThanOrEqual(actions.x - 16);
    expect(actions.x + actions.width).toBe(column.x + column.width);
    const stripBox = (await strip.boundingBox())!;
    const rail = (await page.locator('.tmt-side-rail').boundingBox())!;
    expect(stripBox.x + stripBox.width / 2).toBeCloseTo(rail.x + rail.width / 2, 0);
    // Centre the text between the window and rail. Both the 56px handle gutter
    // and the 28px comment lane are inside the stage (#7194).
    const textEnd = column.x + column.width - 28;
    expect(textEnd - box.x).toBe(800);
    expect(box.x).toBe(rail.x - textEnd);
    expect(stripBox.x - (column.x + column.width)).toBeGreaterThanOrEqual(40);
  });

for (const width of [390, 900])
  test(`outline keeps the tapped heading after scrollend until the page moves at ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto(fixturePage);
    await run(page, 'mount', { structuredOutline: true });
    const outline = page.getByRole('navigation', { name: 'Page outline' });
    const toggle = outline.locator('.page-outline-toggle');
    const details = outline.getByRole('button', { name: 'Details' });
    if (width === 390) await toggle.click();
    else {
      // Exercise a deterministic off-edge landing on desktop as well as the natural phone case.
      await page
        .locator('.structured-page-stage')
        .getByRole('heading', { name: 'Details' })
        .evaluate((heading) => {
          const block = heading.closest<HTMLElement>('[data-block-id]')!;
          block.style.scrollMarginTop = `calc(${getComputedStyle(block).scrollMarginTop} + 1px)`;
        });
    }
    await expect(details).toBeVisible();
    const settled = await page.evaluateHandle(() => ({
      ended: new Promise<void>((resolve) => {
        document.addEventListener(
          'scrollend',
          () => requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
          { once: true },
        );
      }),
    }));
    await details.click();
    await settled.evaluate(({ ended }) => ended);
    await settled.dispose();
    if (width === 390) {
      await expect(toggle).toHaveAttribute('aria-expanded', 'false');
      await expect(toggle).toContainText('Details');
    } else {
      await expect(details).toHaveAttribute('aria-current', 'location');
    }
    await page.evaluate(() => window.scrollTo(0, 0));
    if (width === 390) await expect(toggle).toContainText('Overview');
    else
      await expect(outline.getByRole('button', { name: /^Overview/ })).toHaveAttribute(
        'aria-current',
        'location',
      );
  });

// The browser scrolls to whole pixels, so a heading stands up to half a pixel beside its place.
for (const width of [1440, 390])
  test(`the outline marks the heading that a link brought to the top at ${width} (#9381)`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await load(page);
    await run(page, 'mount', { structuredOutline: true, outlineSections: 16 });
    const stage = page.locator('.structured-page-stage');
    for (let section = 4; section <= 12; section++) {
      const heading = stage.getByRole('heading', { name: `Section ${section}`, exact: true });
      // Each heading a little further below its place, up to the half pixel.
      await heading.evaluate(
        (element, below) => {
          const block = element.closest<HTMLElement>('[data-block-id]')!;
          block.scrollIntoView({ block: 'start', behavior: 'instant' });
          const place = parseFloat(getComputedStyle(block).scrollMarginTop);
          const now = block.getBoundingClientRect().top;
          block.style.translate = `0 ${place + below - now}px`;
          window.dispatchEvent(new Event('scroll'));
        },
        (section - 4) / 16,
      );
      await expectCurrent(page, width, `Section ${section}`, section - 1);
    }
  });

test('phone outline keeps the tapped heading through a long smooth jump', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 900 });
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await page.goto(fixturePage);
  await run(page, 'mount', { structuredOutline: true, outlineSections: 30 });
  const outline = page.getByRole('navigation', { name: 'Page outline' });
  const toggle = outline.locator('.page-outline-toggle');
  await expect(toggle).toContainText('Overview');
  await toggle.click();
  const pick = outline.getByRole('button', { name: 'Section 29', exact: true });
  await expect(pick).toBeVisible();
  const heading = page
    .locator('.structured-page-stage')
    .getByRole('heading', { name: 'Section 29' });
  const settled = await heading.evaluateHandle((heading) => {
    const block = heading.closest<HTMLElement>('[data-block-id]')!;
    // Force a 1 px off-edge landing and make the real pointer jump animate in this fixture.
    block.style.scrollMarginTop = `calc(${getComputedStyle(block).scrollMarginTop} + 1px)`;
    const scrollIntoView = block.scrollIntoView.bind(block);
    return {
      elapsed: new Promise<number>((resolve) => {
        block.scrollIntoView = () => {
          const started = performance.now();
          document.addEventListener(
            'scrollend',
            () => {
              const elapsed = performance.now() - started;
              requestAnimationFrame(() => requestAnimationFrame(() => resolve(elapsed)));
            },
            { once: true },
          );
          scrollIntoView({ block: 'start', behavior: 'smooth' });
        };
      }),
    };
  });
  await pick.click();
  expect(await settled.evaluate(({ elapsed }) => elapsed)).toBeGreaterThan(500);
  await settled.dispose();
  await expect(toggle).toHaveAttribute('aria-expanded', 'false');
  await expect(heading).toBeInViewport();
  await expect(toggle).toContainText('Section 29');
});

for (const width of [1440, 390])
  test(`HTML outline follows visible headings and jumps without resizing the frame at ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto(fixturePage);
    await run(page, 'mount');
    await run(page, 'authored', '<h2>Only one</h2><h3>Only two</h3>');
    await expect(
      page.frameLocator('#ask-page-fixture iframe').getByRole('heading', { name: 'Only two' }),
    ).toBeVisible();
    await expect(page.getByRole('navigation', { name: 'Page outline' })).toHaveCount(0);
    await run(
      page,
      'authored',
      '<h2>First <span hidden>secret</span>section</h2><p style="height:900px">First body</p><h3>Second section</h3><p style="height:900px">Second body</p><h2>Third section</h2><p style="height:900px">Third body</p><h2 hidden>Hidden section</h2><tmt-question><h2>Question heading</h2></tmt-question>',
    );
    const outline = page.getByRole('navigation', { name: 'Page outline' });
    await expect(outline).toBeVisible();
    const frame = page.locator('#ask-page-fixture iframe');
    const frameWidth = (await frame.boundingBox())!.width;
    // A phone's bar, or the strip in the right rail beside the sheet.
    const toggle = outline.locator(width === 390 ? '.page-outline-toggle' : '.page-outline-strip');
    if (width === 1440) {
      const bar = (await page.locator('.tmt-ui-shell-bar').boundingBox())!;
      const frameBox = (await frame.boundingBox())!;
      const control = (await toggle.boundingBox())!;
      expect(control.y).toBeGreaterThanOrEqual(bar.y + bar.height - 0.5);
      expect(control.x).toBeGreaterThanOrEqual(0);
      expect(control.x).toBeGreaterThanOrEqual(frameBox.x + frameBox.width);
      await toggle.hover();
      await expect(toggle).toHaveAttribute('aria-expanded', 'true');
    } else if ((await toggle.getAttribute('aria-expanded')) === 'false') await toggle.click();
    if (width === 1440) {
      const bar = (await page.locator('.tmt-ui-shell-bar').boundingBox())!;
      const list = outline.locator('.page-outline-list');
      expect((await list.boundingBox())!.y).toBeGreaterThan(bar.y + bar.height);
      await expect(list).toHaveCSS('overflow-y', 'auto');
    }
    await expect(outline.getByRole('button', { name: /section$/ })).toHaveText([
      'First section',
      'Second section',
      'Third section',
    ]);
    await outline.getByRole('button', { name: 'Second section' }).click();
    if (width === 390) await expect(toggle).toContainText('Second section');
    else {
      // As on a page of blocks, a pick keeps the list open. Escape closes it and puts the focus on the
      // strip, and a click on the page closes it too.
      await expect(toggle).toHaveAttribute('aria-expanded', 'true');
      await expect(outline.getByRole('button', { name: 'Second section' })).toHaveAttribute(
        'aria-current',
        'location',
      );
      await page.keyboard.press('Escape');
      await expect(toggle).toHaveAttribute('aria-expanded', 'false');
      await expect(toggle).toBeFocused();
      await page.mouse.move(width / 2, 600);
      await toggle.hover();
      await expect(toggle).toHaveAttribute('aria-expanded', 'true');
      await page.mouse.click(width / 2, 600);
      await expect(toggle).toHaveAttribute('aria-expanded', 'false');
    }
    await expect(
      page
        .frameLocator('#ask-page-fixture iframe')
        .getByRole('heading', { name: 'Second section' }),
    ).toBeInViewport();
    if (width === 390) {
      const heading = page
        .frameLocator('#ask-page-fixture iframe')
        .getByRole('heading', { name: 'Second section' });
      await expect
        .poll(
          async () =>
            (await heading.boundingBox())!.y -
            ((await outline.boundingBox())!.y + (await outline.boundingBox())!.height),
        )
        .toBeGreaterThanOrEqual(-1);
    }
    expect((await frame.boundingBox())!.width).toBe(frameWidth);
    await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
    if (width === 390) await expect(toggle).toContainText('Third section');
    else {
      await toggle.hover();
      await expect(outline.getByRole('button', { name: 'Third section' })).toHaveAttribute(
        'aria-current',
        'location',
      );
    }
    await page
      .frameLocator('#ask-page-fixture iframe')
      .locator('body')
      .evaluate((body) => {
        const heading = body.ownerDocument.createElement('h3');
        heading.textContent = 'Added section';
        body.append(heading);
      });
    if (width === 390) await toggle.click();
    // At the end of the scroll the added heading is also the current one, so the phone bar's
    // toggle names it too: the row is the exact name.
    await expect(outline.getByRole('button', { name: 'Added section', exact: true })).toBeVisible();
    if (width === 390) {
      // The outline can list the heading before the frame grows to fit it; once the frame has
      // grown, the page is no longer at its end. Scroll to the grown page's end, so the end rule
      // is what decides the current heading (#7832).
      const added = page
        .frameLocator('#ask-page-fixture iframe')
        .getByRole('heading', { name: 'Added section' });
      await expect
        .poll(async () => {
          const [box, frameBox] = [await added.boundingBox(), await frame.boundingBox()];
          return !!box && !!frameBox && box.y + box.height <= frameBox.y + frameBox.height + 0.5;
        })
        .toBe(true);
      await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
      await expect(toggle).toContainText('Added section');
    }
    if (width === 1440) {
      // An open list is never restored on load.
      await page.mouse.move(width / 2, 600);
      await run(page, 'mount');
      await run(page, 'authored', '<h2>One</h2><h3>Two</h3><h2>Three</h2>');
      await expect(
        page.getByRole('navigation', { name: 'Page outline' }).locator('.page-outline-strip'),
      ).toHaveAttribute('aria-expanded', 'false');
    }
  });

test('HTML outline follows and jumps within the bounded inner-scroll fallback', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(fixturePage);
  await run(page, 'mount');
  await run(
    page,
    'authored',
    '<style>body{margin:0}.grow{height:calc(100vh + 120px)}</style><h2>First</h2><div class="grow"></div><h3>Second</h3><div class="grow"></div><h2>Third</h2>',
  );
  const frame = page.locator('#ask-page-fixture iframe');
  await expect(frame).toHaveAttribute('data-scroll-mode', 'frame');
  const outline = page.getByRole('navigation', { name: 'Page outline' });
  await outline.locator('.page-outline-strip').hover();
  await outline.getByRole('button', { name: 'Second', exact: true }).click();
  await expect(
    page
      .frameLocator('#ask-page-fixture iframe')
      .getByRole('heading', { name: 'Second', exact: true }),
  ).toBeInViewport();
  // The list stays open and marks where the page is.
  await expect(outline.getByRole('button', { name: 'Second', exact: true })).toHaveAttribute(
    'aria-current',
    'location',
  );
});

// The desktop preview stands beside the right rail, independent of the page bar.
async function expectOutlinePreview(page: Page) {
  const rail = (await page.locator('.tmt-side-rail').boundingBox())!;
  const preview = page.locator('.page-outline-float:popover-open');
  await expect(preview).toBeVisible();
  await expect
    .poll(async () => {
      const box = (await preview.boundingBox())!;
      return Math.round(rail.x - box.x - box.width);
    })
    .toBe(6);
  const box = (await preview.boundingBox())!;
  expect(box.y).toBeCloseTo(rail.y, 0);
  expect(box.height).toBe(page.viewportSize()!.height - 32);
}
async function expectOutlineColumn(page: Page, width: number) {
  const rail = page.locator('.tmt-side-rail');
  const outline = rail.locator('nav[data-inline-pinned]');
  const columnWidth = Math.max(216, Math.min(width * 0.18, width - 1064, 284));
  await expect.poll(async () => (await rail.boundingBox())?.width).toBeCloseTo(columnWidth, 0);
  const box = (await outline.boundingBox())!;
  expect(box.width).toBeCloseTo(columnWidth - 2, 0);
  expect(box.x + box.width).toBeCloseTo(width - 15, 0);
  const stage = (await page.locator('.structured-page-stage').boundingBox())!;
  expect(box.x - stage.x - stage.width).toBeGreaterThanOrEqual(40);
  await expect(outline.locator('.page-outline-strip, .page-outline-float')).toHaveCount(0);
  await expect(outline.getByRole('button', { name: 'Collapse outline column' })).toBeVisible();
}

for (const width of [1440, 390])
  test(`with the side menu collapsed the outline uses progress bars on desktop at ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto(fixturePage);
    // A new page's pointer starts wherever the platform puts it; at the left edge (Linux) it floats
    // the rail over the page. This case reads the page with the pointer over it.
    await page.mouse.move(width / 2, 450);
    await run(page, 'mount', { structuredOutline: true, structuredKind: 'table' });
    const outline = page.getByRole('navigation', { name: 'Page outline' });
    await expect(outline).toBeVisible();
    const strip = outline.getByRole('button', { name: 'Outline', exact: true });
    if (width === 390) {
      await expect(strip).toHaveCount(0);
      const phoneBar = outline.locator('.page-outline-toggle');
      await expect(phoneBar).toBeVisible();
      // The phone list marks the section waiting on its question (#6997), and so does the bar once
      // the reader is in it.
      if ((await phoneBar.getAttribute('aria-expanded')) === 'false') await phoneBar.click();
      await expect(outline.locator('.page-outline-waiting')).toHaveText(/1 question waits on you/);
      const decisions = outline.getByRole('button', { name: /^Decisions/ });
      await expect(decisions.locator('.page-outline-questions')).toHaveText(/\? 1/);
      await decisions.click();
      await expect(phoneBar.locator('.page-outline-phone')).toHaveText('Decisions');
      await expect(phoneBar.locator('.page-outline-count .page-outline-questions')).toContainText(
        '? 1',
      );
      await expect(phoneBar.locator('.page-outline-count .tmt-ui-progress-bar')).toHaveCount(1);
      return;
    }
    // The bar leads with the pill; the crumb never repeats Work (#7113).
    await expect(page.locator('.tmt-ui-shell')).not.toHaveAttribute('data-nav-open');
    await expect(page.locator('.tmt-ui-topbar').getByRole('link', { name: 'Work' })).toHaveCount(0);
    await expect(
      page.locator('.tmt-ui-topbar').getByRole('button', { name: /^tmt · / }),
    ).toBeVisible();
    await expect(strip).toHaveAttribute('aria-expanded', 'false');
    // Overview has three of four complete, Details is complete, and Decisions waits for a person:
    // each bar fills to its share, the waiting one keeps its real progress with a "?" beside it,
    // and the top total count is removed (#7108).
    await expect(strip.locator('.page-outline-strip-total')).toHaveCount(0);
    const bars = strip.locator('.page-outline-bar');
    await expect(bars).toHaveCount(3);
    const toggleBox = (await outline.locator('.outline-column-toggle').boundingBox())!;
    const firstTick = (await bars.first().boundingBox())!;
    expect(firstTick.y).toBeGreaterThan(toggleBox.y + toggleBox.height);
    expect(firstTick.x + firstTick.width / 2).toBeCloseTo(toggleBox.x + toggleBox.width / 2, 0);
    const share = (at: number) =>
      bars.nth(at).evaluate((node) => node.style.getPropertyValue('--page-outline-share'));
    await expect(bars.nth(0)).toHaveAttribute('data-current', '');
    expect(await share(0)).toBe('75%');
    await expect(bars.nth(1)).not.toHaveAttribute('data-tone');
    expect(await share(1)).toBe('100%');
    await expect(bars.nth(2)).not.toHaveAttribute('data-tone');
    expect(await share(2)).toBe('0%');
    await expect(bars.nth(2).locator('.page-outline-ask')).toHaveText('?');
    await expect(bars.nth(0).locator('.page-outline-ask')).toHaveCount(0);
    const stripBox = (await strip.boundingBox())!;
    // The page reads in a centred column, and the title starts where its text does.
    const stage = (await page.locator('.structured-page-stage').boundingBox())!;
    expect(stage.width).toBe(56 + 800 + 28);
    expect(stage.x + stage.width).toBeLessThan(stripBox.x);
    // A wide table keeps to the column, clear of the strip.
    const table = (await page.locator('.tmt-block[data-kind="table"]').boundingBox())!;
    expect(table.width).toBeGreaterThan(720);
    expect(table.x + table.width).toBeLessThan(stripBox.x);
    const text = await page
      .locator('.structured-page-stage')
      .getByRole('heading', { name: 'Overview' })
      .evaluate((node) => {
        const range = document.createRange();
        range.selectNodeContents(node);
        return range.getBoundingClientRect().x;
      });
    const title = (await page.locator('.page-mobile-title h1').boundingBox())!;
    expect(Math.abs(title.x - text)).toBeLessThanOrEqual(1);
    // The pointer opens the outline at the strip edge; a pick keeps it open.
    await strip.hover();
    const float = outline.locator('.page-outline-float');
    await expect(float).toBeVisible();
    await expect(strip).toHaveAttribute('aria-expanded', 'true');
    await expectOutlinePreview(page);
    // W3 (#6997): the panel says how many questions wait, the waiting row carries "? 1" beside a
    // continuous bar, and nothing is drawn as one segment per to-do.
    await expect(float.locator('.page-outline-waiting')).toHaveText(/1 question waits on you/);
    const decisionsRow = float.getByRole('button', { name: /^Decisions/ });
    await expect(decisionsRow.locator('.page-outline-questions')).toContainText('? 1');
    await expect(decisionsRow.locator('.tmt-ui-progress-bar')).toHaveCount(1);
    await expect(float.locator('.tmt-ui-segments')).toHaveCount(0);
    await expect(float.locator('.page-outline-progress')).toHaveCount(0);
    await expect(float.locator('.page-outline-meter')).toHaveCount(0);
    // One inset: the head and the rows' text start at one x, the current row's marker
    // sits inside the panel, and the last row ends above a bottom pad.
    const inset = await float.evaluate((panel) => {
      const box = panel.getBoundingClientRect();
      const x = (selector: string) => panel.querySelector(selector)!.getBoundingClientRect().left;
      const current = panel.querySelector('.page-outline-list button[aria-current]')!;
      const marker = getComputedStyle(current, '::before');
      const rows = [...panel.querySelectorAll('.page-outline-list li')];
      return {
        head: x('.page-outline-float-title'),
        row: x('.page-outline-list .page-outline-title'),
        marker: current.getBoundingClientRect().left + parseFloat(marker.left) - box.left,
        bottom: box.bottom - rows.at(-1)!.getBoundingClientRect().bottom,
      };
    });
    expect(Math.abs(inset.head - inset.row)).toBeLessThanOrEqual(1);
    expect(inset.marker).toBeGreaterThanOrEqual(8);
    expect(inset.bottom).toBeGreaterThanOrEqual(8);
    // Details, not the last heading: the page cannot scroll the last section up to the bar, so the
    // outline's scroll position never marks it (as in the expanded outline).
    await float.getByRole('button', { name: /^Details/ }).click();
    await expect(float).toBeVisible();
    await expect(float.getByRole('button', { name: /^Details/ })).toHaveAttribute(
      'aria-current',
      'location',
    );
    await expect(
      page.locator('.structured-page-stage').getByRole('heading', { name: 'Details' }),
    ).toBeInViewport();
    await expect(bars.nth(1)).toHaveAttribute('data-current', '');
    // The last section is shorter than the window, so it never reaches the bar: at the end of the
    // scroll, the last heading in view is current, and a jump to it marks its bar. Its paragraph is
    // cut to half so the section stays shorter than the window under its heading's progress line.
    await run(page, 'setStructuredProps', {
      block: 106,
      props: {},
      text: 'Decisions section. '.repeat(50),
    });
    await float.getByRole('button', { name: /^Decisions/ }).click();
    await expect(float).toBeVisible();
    await expect(float.getByRole('button', { name: /^Decisions/ })).toHaveAttribute(
      'aria-current',
      'location',
    );
    // Once the jump has settled at the page's end (the scroll, not the click, decides).
    const settled = () =>
      page.evaluate(
        () =>
          new Promise<boolean>((resolve) => {
            const before = scrollY;
            setTimeout(
              () =>
                resolve(
                  scrollY === before &&
                    scrollY + innerHeight >= document.documentElement.scrollHeight - 2,
                ),
              150,
            );
          }),
      );
    await expect.poll(settled).toBe(true);
    await expect(bars.nth(2)).toHaveAttribute('data-current', '');
    await expect(bars.nth(1)).not.toHaveAttribute('data-current');
    // The pin (#6997): its icon sits in the middle of its button; pinned, the panel stays open when
    // the pointer leaves and when a row jumps, and the jump reaches its section.
    await page.mouse.move(700, 450);
    await expect(float).toBeHidden();
    await strip.hover();
    const pinButton = outline.getByRole('button', { name: 'Open outline column', exact: true });
    const centred = await pinButton.evaluate((button) => {
      const box = button.getBoundingClientRect();
      const icon = button.querySelector('svg')!.getBoundingClientRect();
      return {
        x: Math.abs(icon.left + icon.width / 2 - (box.left + box.width / 2)),
        y: Math.abs(icon.top + icon.height / 2 - (box.top + box.height / 2)),
      };
    });
    expect(centred.x).toBeLessThanOrEqual(0.5);
    expect(centred.y).toBeLessThanOrEqual(0.5);
    await expect(
      float.getByRole('button', { name: /Pin outline|Open outline column/ }),
    ).toHaveCount(0);
    await pinButton.click();
    await expect(outline).toHaveAttribute('data-pinned', '');
    await expectOutlineColumn(page, width);
    await expect(outline.getByRole('button', { name: 'Collapse outline column' })).toBeFocused();
    await expect(outline).toHaveCSS('box-shadow', 'none');
    await expect(outline).toHaveCSS('border-top-width', '0px');
    await page.mouse.move(700, 450);
    await expect(outline).toHaveAttribute('data-inline-pinned', '');
    await outline.getByRole('button', { name: /^Overview/ }).click();
    await expect(
      page.locator('.structured-page-stage').getByRole('heading', { name: 'Overview' }),
    ).toBeInViewport();
    await expect(outline.locator('.page-outline-list button').nth(0)).toHaveAttribute(
      'aria-current',
      'location',
    );
    await expect(outline).toHaveAttribute('data-inline-pinned', '');
    // The pin is remembered for the next page and renders inline again when room fits.
    await page.reload();
    await run(page, 'mount', { structuredOutline: true, structuredKind: 'table' });
    await expect(outline).toHaveAttribute('data-inline-pinned', '');
    await outline.getByRole('button', { name: 'Collapse outline column', exact: true }).click();
    await expect(outline).not.toHaveAttribute('data-pinned');
    await expect(outline).not.toHaveAttribute('data-inline-pinned');
    await page.mouse.move(700, 450);
    await expect(float).toBeHidden();
    // Leaving closes the list, and keyboard focus opens it again. Escape returns to the strip.
    await strip.hover();
    await expect(float).toBeVisible();
    await page.mouse.move(700, 450);
    await expect(float).toBeHidden();
    await pinButton.focus();
    await page.keyboard.press('Tab');
    await expect(strip).toBeFocused();
    await expect(float).toBeVisible();
    await page.keyboard.press('Tab');
    await expect(float.getByRole('button').first()).toBeFocused();
    await page.keyboard.press('Escape');
    await expect(float).toBeHidden();
    await expect(strip).toBeFocused();
    await page.keyboard.press('Enter');
    await expect(float).toBeVisible();
    await page.locator('.page-mobile-title h1').click();
    await expect(float).toBeHidden();
    // No total-count element appears on a long 14-section strip (#7108).
    await run(page, 'mount', { structuredOutline: true, outlineSections: 14, outlineTodos: true });
    await expect(page.locator('.page-outline-strip-total')).toHaveCount(0);
    await expect(page.locator('.page-outline-bar')).toHaveCount(14);
  });

test('the outline dims only off-screen tick ink and restores it on hover and keyboard focus', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(fixturePage);
  await page.mouse.move(720, 450);
  await run(page, 'mount', { structuredOutline: true, structuredKind: 'table' });
  const strip = page
    .getByRole('navigation', { name: 'Page outline' })
    .getByRole('button', { name: 'Outline', exact: true });
  const ticks = strip.locator('.page-outline-bar');
  await expect(ticks).toHaveCount(3);
  const ink = (index: number) =>
    ticks
      .nth(index)
      .evaluate((node) => getComputedStyle(node).getPropertyValue('--page-outline-ink').trim());
  const later = page
    .locator('.structured-page-stage')
    .getByRole('heading', { name: 'Decisions', exact: true });
  await later.evaluate((node: HTMLElement) => {
    node.style.marginBlockStart = '150vh';
  });
  await expect.poll(() => ink(0)).toBe('100%');
  await expect.poll(() => ink(2)).toBe('35%');
  const ask = ticks.nth(2).locator('.page-outline-ask');
  await expect(ask).toHaveText('?');
  await expect(ask).toHaveCSS('opacity', '1');
  await strip.hover();
  await expect.poll(() => ink(2)).toBe('100%');
  await page.mouse.move(720, 450);
  await expect.poll(() => ink(2)).toBe('35%');
  await page.keyboard.press('Tab');
  await strip.focus();
  await expect.poll(() => ink(2)).toBe('100%');
  await strip.blur();
  await later.scrollIntoViewIfNeeded();
  await expect.poll(() => ink(2)).toBe('100%');
  await expect.poll(() => ink(0)).toBe('35%');
});

// Topics (#7243): in the strip a topic and its sub-headings are one tinted group with a longer,
// thicker topic tick; in the outline's list a topic row sits on the same tint with the Topic chip;
// and the page draws the topic, up to the next H2, as one surface with the chip before its heading.
test('a topic groups its headings in the outline and draws one surface on the page at each width (#7243)', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    await test.step(`${width}`, async () => {
      await page.setViewportSize({ width, height: 900 });
      await load(page);
      await page.mouse.move(width / 2, 450);
      await run(page, 'mount', { structuredOutline: true, outlineTopic: true });
      const stage = page.locator('.structured-page-stage');
      const block = (name: string) =>
        stage
          .locator('[data-block-id]')
          .filter({ has: page.getByRole('heading', { name, exact: true }) });
      const colour = (locator: import('@playwright/test').Locator) =>
        locator.evaluate((node) => getComputedStyle(node).backgroundColor);
      // The page: the group says topic, the chip stands before the heading, and one surface runs from
      // Overview's heading past the Details section and ends above Decisions.
      await expect(stage.getByRole('group', { name: /^topic: Overview/ })).toHaveCount(1);
      const topicChip = block('Overview').locator('.structured-topic-chip');
      await expect(topicChip.locator('.tmt-ui-chip-label')).toHaveText(/^T-[A-F0-9]{4,32}$/);
      const code = await topicChip.locator('.tmt-ui-chip-label').innerText();
      await expect(
        topicChip.getByRole('button', { name: `Copy reference for ${code}`, exact: true }),
      ).toBeVisible();
      await expect(block('Decisions').locator('.structured-topic-chip')).toHaveCount(0);
      const surface = stage.locator('.structured-topic-surface');
      await expect(surface).toHaveCount(1);
      const area = (await surface.boundingBox())!;
      const overview = (await block('Overview').boundingBox())!;
      const details = (await stage
        .locator('[data-block-id]', { hasText: /^Details section\./ })
        .boundingBox())!;
      const decisions = (await block('Decisions').boundingBox())!;
      expect(area.y).toBeLessThan(overview.y);
      expect(area.y + area.height).toBeGreaterThan(details.y + details.height);
      expect(area.y + area.height).toBeLessThan(decisions.y);
      const tint = await colour(surface);
      expect(tint).not.toBe('rgba(0, 0, 0, 0)');
      const outline = page.getByRole('navigation', { name: 'Page outline' });
      if (width === 390) {
        // The phone list: the topic row carries the chip on the topic tint; the others neither.
        const phoneBar = outline.locator('.page-outline-toggle');
        if ((await phoneBar.getAttribute('aria-expanded')) === 'false') await phoneBar.click();
        const row = outline.getByRole('button', { name: /^Topic\s*Overview/ });
        await expect(row.locator('.page-outline-topic-chip')).toHaveText('Topic');
        expect(await colour(row)).toBe(tint);
        await expect(
          outline.getByRole('button', { name: /^Decisions/ }).locator('.page-outline-topic-chip'),
        ).toHaveCount(0);
        return;
      }
      // The strip: Overview's and Details' ticks share one tinted group; Decisions' stands alone.
      const strip = outline.getByRole('button', { name: 'Outline', exact: true });
      const group = strip.locator('.page-outline-topic');
      await expect(group).toHaveCount(1);
      await expect(group.locator('.page-outline-bar')).toHaveCount(2);
      await expect(strip.locator('.page-outline-bar')).toHaveCount(3);
      expect(await colour(group)).toBe(tint);
      // What shows is what the ticks box does not clip (#7330): the whole group, and a topic tick
      // longer and thicker than a plain one.
      const shown = await strip.evaluate((node) => {
        const clip = node.querySelector('.page-outline-strip-ticks')!.getBoundingClientRect();
        const visible = (selector: string) => {
          const box = node.querySelector(selector)!.getBoundingClientRect();
          return {
            width: Math.min(box.right, clip.right) - Math.max(box.left, clip.left),
            height: box.height,
            whole: box.left >= clip.left && box.right <= clip.right,
          };
        };
        return {
          group: visible('.page-outline-topic'),
          topic: visible('.page-outline-bar[data-topic]'),
          plain: visible('.page-outline-strip-ticks > .page-outline-bar'),
        };
      });
      expect(shown.group.whole).toBe(true);
      expect(shown.topic.whole).toBe(true);
      expect(shown.topic.width).toBeGreaterThan(shown.plain.width);
      expect(shown.topic.height).toBeGreaterThan(shown.plain.height);
      // The float: Overview's row carries the chip and, once another row is current, the tint.
      await strip.hover();
      const float = outline.locator('.page-outline-float');
      await expect(float).toBeVisible();
      await float.getByRole('button', { name: /^Details/ }).click();
      await expect(float.getByRole('button', { name: /^Details/ })).toHaveAttribute(
        'aria-current',
        'location',
      );
      const row = float.getByRole('button', { name: /^Topic\s*Overview/ });
      await expect(row.locator('.page-outline-topic-chip')).toHaveText('Topic');
      expect(await colour(row)).toBe(tint);
      const decisionsRow = float.getByRole('button', { name: /^Decisions/ });
      await expect(decisionsRow.locator('.page-outline-topic-chip')).toHaveCount(0);
      expect(await colour(decisionsRow)).toBe('rgba(0, 0, 0, 0)');
    });
});

for (const theme of ['light', 'dark'] as const)
  for (const topics of [true, false])
    test(`outline hover column centers its bars ${topics ? 'with topics' : 'without topics'} in ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width: 1440, height: 900 });
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      await page.goto(fixturePage);
      await page.mouse.move(720, 450);
      await page.evaluate((value) => {
        document.documentElement.dataset.theme = value;
      }, theme);
      await run(page, 'mount', { structuredOutline: true, outlineTopic: topics });
      const outline = page.getByRole('navigation', { name: 'Page outline' });
      const strip = outline.getByRole('button', { name: 'Outline', exact: true });
      const ticks = strip.locator('.page-outline-bar');
      await expect(ticks).toHaveCount(3);
      await expect(strip.locator('.page-outline-topic')).toHaveCount(topics ? 1 : 0);
      await expect(strip.locator('.page-outline-bar[data-level="3"]')).toHaveCount(1);
      await expect(strip.locator('.page-outline-bar[data-current]')).toHaveCount(1);
      await expect(strip.locator('.page-outline-ask')).toHaveCount(1);
      const barEdges = () =>
        ticks.evaluateAll((nodes) =>
          nodes.map((node) => {
            const { left, right } = node.getBoundingClientRect();
            return { left, right };
          }),
        );
      const band = () =>
        outline.evaluate((node) => {
          const nav = node.getBoundingClientRect();
          const strip = node.querySelector('.page-outline-strip')!;
          const paint = getComputedStyle(node, '::after');
          const button = strip.getBoundingClientRect();
          const hasBand = paint.display !== 'none' && paint.content !== 'none';
          const start = hasBand ? nav.left + parseFloat(paint.left) : button.left;
          const width = hasBand ? parseFloat(paint.width) : button.width;
          return {
            colour: hasBand ? paint.backgroundColor : getComputedStyle(strip).backgroundColor,
            left: start,
            right: start + width,
            gaps: Array.from(
              strip.querySelectorAll('.page-outline-bar, .page-outline-topic'),
              (part) => {
                const box = part.getBoundingClientRect();
                return { left: box.left - start, right: start + width - box.right };
              },
            ),
          };
        });
      await expect(strip).toHaveAttribute('aria-expanded', 'false');
      expect((await band()).colour).toBe('rgba(0, 0, 0, 0)');
      await page.evaluate(() => document.fonts.ready.then(() => undefined));
      const rest = await barEdges();
      await strip.hover();
      const float = outline.locator('.page-outline-float');
      await expect(float).toBeVisible();
      await page.evaluate(() => document.fonts.ready.then(() => undefined));
      if (topics && process.env.COLAB_OUTLINE_HOVER_CAPTURES)
        await page.screenshot({ path: capturePath(`7437-hover-1440-${theme}.png`) });

      expect(await strip.evaluate((button) => button.matches(':hover'))).toBe(true);
      expect(await barEdges()).toEqual(rest);
      const painted = await band();
      expect(painted.colour).not.toBe('rgba(0, 0, 0, 0)');
      for (const { left, right } of painted.gaps) {
        expect(left).toBeGreaterThan(0);
        expect(right).toBeGreaterThan(0);
        expect(Math.abs(left - right)).toBeLessThanOrEqual(1);
      }
      expect((await float.boundingBox())!.x + (await float.boundingBox())!.width).toBeLessThan(
        painted.left,
      );
      await float.hover();
      await expect(float).toBeVisible();
      await expect(strip).toHaveAttribute('aria-expanded', 'true');
      expect(await strip.evaluate((button) => button.matches(':hover'))).toBe(false);
      expect(await barEdges()).toEqual(rest);
      expect(await band()).toEqual(painted);
      await page.mouse.move(720, 450);
      await expect(strip).toHaveAttribute('aria-expanded', 'false');
      expect((await band()).colour).toBe('rgba(0, 0, 0, 0)');
      expect(await barEdges()).toEqual(rest);
    });

// Visual review evidence for #7243: the topic surface, its chip and the outline, at both widths and
// themes, beside the contrast of the tint with the paper under it. Captures only run with
// COLAB_TOPIC_CAPTURES set.
for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`Topic captures ${width} ${theme} (#7243)`, async ({ page }) => {
      test.skip(
        !process.env.COLAB_TOPIC_CAPTURES,
        'Set COLAB_TOPIC_CAPTURES for the visual review.',
      );
      await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
      await page.addInitScript((value) => localStorage.setItem('tmt-ui-theme', value), theme);
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      await page.goto(fixturePage);
      await page.mouse.move(width / 2, 450);
      await run(page, 'mount', { structuredOutline: true, outlineTopic: true });
      const surface = page.locator('.structured-topic-surface');
      await expect(surface).toHaveCount(1);
      // The theme took before load: a dark capture has a dark page behind it.
      const darkBody = await page.evaluate(() => {
        const [r, g, b] = getComputedStyle(document.body)
          .backgroundColor.match(/\d+/g)!
          .map(Number);
        return r! + g! + b! < 300;
      });
      expect(darkBody).toBe(theme === 'dark');
      // The tint, the paper behind it and the selection over it, and their contrast ratios.
      const contrast = await surface.evaluate((node) => {
        const rgb = (colour: string) => colour.match(/\d+/g)!.slice(0, 3).map(Number);
        const behind = (element: Element | null): string => {
          for (let at = element; at; at = at.parentElement) {
            const colour = getComputedStyle(at).backgroundColor;
            if (colour !== 'rgba(0, 0, 0, 0)') return colour;
          }
          return getComputedStyle(document.body).backgroundColor;
        };
        const luminance = (colour: number[]) => {
          const [r, g, b] = colour.map((value) => {
            const c = value / 255;
            return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
          });
          return 0.2126 * r! + 0.7152 * g! + 0.0722 * b!;
        };
        const ratio = (a: number[], b: number[]) => {
          const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
          return Math.round(((hi! + 0.05) / (lo! + 0.05)) * 1000) / 1000;
        };
        const tint = rgb(getComputedStyle(node).backgroundColor);
        const paper = rgb(behind(node.parentElement));
        const selection = rgb(
          getComputedStyle(document.documentElement)
            .getPropertyValue('--tmt-ui-surface-selection')
            .trim()
            .replace(/^#/, '')
            .match(/../g)!
            .map((hex) => parseInt(hex, 16))
            .join(','),
        );
        return {
          tint,
          paper,
          selection,
          paperRatio: ratio(tint, paper),
          selectionRatio: ratio(selection, tint),
        };
      });
      test.info().annotations.push({
        type: `contrast ${width} ${theme}`,
        description: JSON.stringify(contrast),
      });
      console.log(`7243 contrast ${width} ${theme}: ${JSON.stringify(contrast)}`);
      const outline = page.getByRole('navigation', { name: 'Page outline' });
      if (width === 390) {
        await page.screenshot({ path: capturePath(`7243-page-${width}-${theme}.png`) });
        const phoneBar = outline.locator('.page-outline-toggle');
        if ((await phoneBar.getAttribute('aria-expanded')) === 'false') await phoneBar.click();
        await page.screenshot({ path: capturePath(`7243-outline-${width}-${theme}.png`) });
        return;
      }
      await page.screenshot({ path: capturePath(`7243-page-${width}-${theme}.png`) });
      // The end of the topic, where its surface meets the next H2.
      await page
        .locator('.structured-page-stage')
        .getByRole('heading', { name: 'Decisions' })
        .scrollIntoViewIfNeeded();
      await page.evaluate(() => window.scrollBy(0, -innerHeight / 2));
      await page.screenshot({ path: capturePath(`7243-page-end-${width}-${theme}.png`) });
      await page.evaluate(() => window.scrollTo(0, 0));
      await outline.getByRole('button', { name: 'Outline', exact: true }).hover();
      await expect(outline.locator('.page-outline-float')).toBeVisible();
      await page.screenshot({ path: capturePath(`7243-outline-${width}-${theme}.png`) });
    });

for (const width of [1440, 1280] as const)
  test(`expanded outline stays beside Chat at ${width} and yields to the phone bar (#7108)`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 860 });
    await page.emulateMedia({ colorScheme: 'light', reducedMotion: 'reduce' });
    await page.goto(fixturePage);
    await run(page, 'mount', { structuredOutline: true, structuredKind: 'table' });
    const outline = page.getByRole('navigation', { name: 'Page outline' });
    const strip = outline.locator('.page-outline-strip');
    await expect(strip).toBeVisible();
    if (process.env.COLAB_CAPTURE_DIR && width === 1440) {
      await page.screenshot({
        path: `${process.env.COLAB_CAPTURE_DIR}/7108-strip-top-1440-light.png`,
      });
    }
    if (width === 1440) {
      const shell = page.locator('.tmt-ui-shell');
      const bar = shell.locator(':scope > .tmt-ui-shell-content > .tmt-ui-shell-bar');
      const initialHeight = await bar.evaluate((node) => (node as HTMLElement).offsetHeight);
      const before = await strip.boundingBox();
      const taller = initialHeight + 24;
      await expect(shell).toHaveCSS('--tmt-ui-shell-bar-height', `${initialHeight}px`);
      await bar.evaluate((node, height) => {
        node.style.minHeight = `${height}px`;
      }, taller);
      await expect(shell).toHaveCSS('--tmt-ui-shell-bar-height', `${taller}px`);
      expect(await strip.boundingBox()).toEqual(before);
      await bar.evaluate((node) => node.style.removeProperty('min-height'));
      await expect(shell).toHaveCSS('--tmt-ui-shell-bar-height', `${initialHeight}px`);
      expect(await strip.boundingBox()).toEqual(before);
    }
    await strip.hover();
    await expectOutlinePreview(page);
    if (process.env.COLAB_CAPTURE_DIR && width === 1440) {
      await page.screenshot({
        path: `${process.env.COLAB_CAPTURE_DIR}/7108-popover-1440-light.png`,
      });
    }
    await expect(outline.locator('.page-outline-strip-total')).toHaveCount(0);
    await expect(outline.locator('.page-outline-progress')).toHaveCount(0);
    await expect(outline.locator('.page-outline-meter')).toHaveCount(0);

    await outline.getByRole('button', { name: 'Open outline column', exact: true }).click();
    await expectOutlineColumn(page, width);
    await expect(outline).toHaveCSS('box-shadow', 'none');
    await expect(outline).toHaveCSS('border-top-width', '0px');
    if (process.env.COLAB_CAPTURE_DIR) {
      await page.screenshot({
        path: `${process.env.COLAB_CAPTURE_DIR}/7108-pinned-${width}-light.png`,
      });
      await page.emulateMedia({ colorScheme: 'dark', reducedMotion: 'reduce' });
      await page.evaluate(() => {
        document.documentElement.dataset.theme = 'dark';
      });
      await page.screenshot({
        path: `${process.env.COLAB_CAPTURE_DIR}/7108-pinned-${width}-dark.png`,
      });
      await page.emulateMedia({ colorScheme: 'light', reducedMotion: 'reduce' });
      await page.evaluate(() => {
        document.documentElement.dataset.theme = 'light';
      });
    }

    await chatAction(page).click();
    await expect(page.locator('.chat-outline-dock nav[data-inline-pinned]')).toBeVisible();
    await expect(page.locator('.tmt-side-rail')).toBeHidden();
    expect(await page.evaluate(() => localStorage.getItem('tmt:colab:outline-pin'))).toBe('pinned');
    await chatAction(page).click();
    await expectOutlineColumn(page, width);
    await page.setViewportSize({ width: 1024, height: 860 });
    await expectOutlineColumn(page, 1024);
    await page.setViewportSize({ width, height: 860 });
    await expectOutlineColumn(page, width);

    // Phone offers no pin and no inline column, preserving desktop pin preference.
    await page.setViewportSize({ width: 390, height: 844 });
    await expect(outline).not.toHaveAttribute('data-inline-pinned');
    await expect(
      outline.getByRole('button', { name: /Open outline column|Collapse outline column/ }),
    ).toHaveCount(0);
    expect(await page.evaluate(() => localStorage.getItem('tmt:colab:outline-pin'))).toBe('pinned');
    await page.setViewportSize({ width, height: 860 });
    await expect(outline).toHaveAttribute('data-inline-pinned', '');

    // Unpin returns to strip and clears preference.
    await outline.getByRole('button', { name: 'Collapse outline column', exact: true }).click();
    await expect(outline).toHaveAttribute('data-strip', '');
    expect(await page.evaluate(() => localStorage.getItem('tmt:colab:outline-pin'))).toBeNull();
  });

test('a 40+ section page self-scrolls the strip, popover, and pinned column to keep current in view (#7108)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 860 });
  await page.emulateMedia({ colorScheme: 'light', reducedMotion: 'reduce' });
  await page.goto(fixturePage);
  await run(page, 'mount', { structuredOutline: true, outlineSections: 72, outlineTodos: true });
  const outline = page.getByRole('navigation', { name: 'Page outline' });
  const strip = outline.locator('.page-outline-strip');
  const ticks = outline.locator('.page-outline-strip-ticks');
  await expect(strip).toBeVisible();
  await expect(outline.locator('.page-outline-bar')).toHaveCount(72);
  await expect(ticks).toHaveAttribute('data-more-bottom', 'true');

  // Scroll deep (Section 48 of 72): the active tick stays at least a third from the strip bottom
  // so upcoming sections remain visible below it, with both top and bottom edge fades (#7108).
  await page
    .getByRole('heading', { name: 'Section 48', exact: true })
    .evaluate((node) => node.scrollIntoView({ block: 'start' }));
  const deepTick = outline.locator('.page-outline-bar').nth(47);
  await expect(deepTick).toHaveAttribute('data-current', '');
  await expect(ticks).toHaveAttribute('data-more-top', 'true');
  await expect(ticks).toHaveAttribute('data-more-bottom', 'true');
  const deepMetrics = await deepTick.evaluate((node) => {
    const box = node.getBoundingClientRect();
    const container = node.closest('.page-outline-strip-ticks')!.getBoundingClientRect();
    return {
      height: box.height,
      inStrip: box.top >= container.top - 1 && box.bottom <= container.bottom + 1,
      inViewport: box.top >= 0 && box.bottom <= innerHeight,
      bottomShare: (container.bottom - box.bottom) / container.height,
    };
  });
  expect(deepMetrics.height).toBeGreaterThanOrEqual(2);
  expect(deepMetrics.inStrip).toBe(true);
  expect(deepMetrics.inViewport).toBe(true);
  expect(deepMetrics.bottomShare).toBeGreaterThanOrEqual(1 / 3);
  if (process.env.COLAB_CAPTURE_DIR) {
    await page.screenshot({
      path: `${process.env.COLAB_CAPTURE_DIR}/7108-long-strip-1440-light.png`,
    });
  }

  // Scroll to the last section (Section 72); the active tick stays inside both strip and viewport.
  await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
  const lastTick = outline.locator('.page-outline-bar').last();
  await expect(lastTick).toHaveAttribute('data-current', '');
  await expect(ticks).toHaveAttribute('data-more-top', 'true');
  const tickInView = await lastTick.evaluate((node) => {
    const box = node.getBoundingClientRect();
    const container = node.closest('.page-outline-strip-ticks')!.getBoundingClientRect();
    return (
      box.height >= 2 &&
      box.top >= container.top - 1 &&
      box.bottom <= container.bottom + 1 &&
      box.top >= 0 &&
      box.bottom <= innerHeight
    );
  });
  expect(tickInView).toBe(true);

  // Hovering the strip opens the popover scrolled to the current (last) section.
  await strip.hover();
  const float = outline.locator('.page-outline-float');
  await expect(float).toBeVisible();
  const floatCurrent = float.locator('.page-outline-list button[aria-current]');
  await expect(floatCurrent).toBeVisible();
  const floatRowInView = await floatCurrent.evaluate((node) => {
    const box = node.getBoundingClientRect();
    const listBox = node.closest('.page-outline-list')!.getBoundingClientRect();
    return box.top >= listBox.top - 1 && box.bottom <= listBox.bottom + 1;
  });
  expect(floatRowInView).toBe(true);

  // Pinning keeps the current (last) row in view inside the inline column with top fade.
  await outline.getByRole('button', { name: 'Open outline column', exact: true }).click();
  await expect(outline).toHaveAttribute('data-inline-pinned', '');
  const pinnedList = outline.locator('.page-outline-list');
  await expect(pinnedList).toHaveAttribute('data-more-top', 'true');
  // Every one of the 72 headings keeps its progress bar and count; rows past 64 use plain counts
  // with no computed-state colour, while page-level progress keeps main's exact value (#7108).
  await expect(pinnedList.locator('.page-outline-section-count')).toHaveCount(72);
  const lastCount = pinnedList.locator('.page-outline-section-count').last();
  await expect(lastCount).toHaveText('1/1');
  await expect(lastCount).not.toHaveAttribute('data-tone');
  const pinnedCurrent = pinnedList.locator('button[aria-current]');
  const pinnedRowInView = await pinnedCurrent.evaluate((node) => {
    const box = node.getBoundingClientRect();
    const listBox = node.closest('.page-outline-list')!.getBoundingClientRect();
    return (
      box.top >= listBox.top - 1 &&
      box.bottom <= listBox.bottom + 1 &&
      box.top >= 0 &&
      box.bottom <= innerHeight
    );
  });
  expect(pinnedRowInView).toBe(true);
  if (process.env.COLAB_CAPTURE_DIR) {
    await page.screenshot({
      path: `${process.env.COLAB_CAPTURE_DIR}/7108-long-pinned-1440-light.png`,
    });
  }
  await outline.getByRole('button', { name: 'Collapse outline column', exact: true }).click();
});

for (const width of [1440, 390])
  for (const colorScheme of ['light', 'dark'] as const)
    test(`page outline resting and expanded states at ${width} ${colorScheme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme });
      await page.goto(fixturePage);
      await page.mouse.move(width / 2, 450);
      await run(page, 'mount', {
        structuredOutline: true,
        structuredKind: 'table',
        ...(width === 1440 && { outlineSections: 5 }),
      });
      const outline = page.getByRole('navigation', { name: 'Page outline' });
      const desktop = width === 1440;
      const trigger = outline.locator(desktop ? '.page-outline-strip' : '.page-outline-toggle');
      await expect(trigger).toBeVisible();
      if (!desktop && (await trigger.getAttribute('aria-expanded')) === 'true')
        await trigger.click();
      await expect(trigger).toHaveAttribute('aria-expanded', 'false');
      const stripBox = (await trigger.boundingBox())!;
      const bar = (await page.locator('.tmt-ui-shell-bar').boundingBox())!;
      expect((await trigger.boundingBox())!.y).toBeGreaterThanOrEqual(bar.y + bar.height - 1);
      const capture = async (state: string) => {
        const dir = process.env.COLAB_CAPTURE_DIR;
        if (dir)
          await page.screenshot({ path: `${dir}/7145-${width}-${colorScheme}-${state}.png` });
      };
      await capture('rest');

      if (desktop) await trigger.hover();
      else await trigger.click();
      await expect(trigger).toHaveAttribute('aria-expanded', 'true');
      if (desktop) {
        const panel = outline.locator('.page-outline-float');
        await expect(panel).toBeVisible();
        const panelBox = (await panel.boundingBox())!;
        expect(await trigger.boundingBox()).toEqual(stripBox);
        await expectOutlinePreview(page);
        const crossY = stripBox.y + stripBox.height / 2;
        await page.mouse.move(panelBox.x + panelBox.width - 4, crossY, { steps: 12 });
        await expect(panel).toBeVisible();
        const title = (await page.locator('.page-mobile-title h1').boundingBox())!;
        const readingColumn = (await page
          .locator('.structured-page-stage')
          .getByRole('heading', { name: 'Overview', exact: true })
          .boundingBox())!;
        expect(title.x).toBeCloseTo(readingColumn.x, 0);
        // The preview covers the right end of the title row, including the menu.
        const more = (await moreAction(page).boundingBox())!;
        const meet = { x: more.x + more.width / 2, y: more.y + more.height / 2 };
        expect(meet.x).toBeGreaterThan(panelBox.x);
        expect(meet.x).toBeLessThan(panelBox.x + panelBox.width);
        const topmost = () =>
          page.evaluate(({ x, y }) => {
            const hit = document.elementFromPoint(x, y);
            if (hit?.closest('.page-outline-float')) return 'outline panel';
            if (hit?.closest('.page-header-actions button')) return 'menu';
            return hit?.tagName.toLowerCase() ?? 'nothing';
          }, meet);
        expect(await topmost()).toBe('outline panel');
        // It closes when the pointer leaves it, and on Escape.
        await page.mouse.move(width / 2, 860);
        await expect(trigger).toHaveAttribute('aria-expanded', 'false');
        await expect(panel).toBeHidden();
        expect(await topmost()).toBe('menu');
        await trigger.hover();
        await expect(panel).toBeVisible();
        expect(await topmost()).toBe('outline panel');
        await page.keyboard.press('Escape');
        await expect(trigger).toHaveAttribute('aria-expanded', 'false');
        await expect(panel).toBeHidden();
        expect(await topmost()).toBe('menu');
        // The pointer still rests on the strip after Escape; it enters again to reopen the float.
        await page.mouse.move(width / 2, 860);
        await trigger.hover();
        await expect(panel).toBeVisible();
        await capture('floating');
        const ticks = trigger.locator('.page-outline-bar');
        await expect(ticks).toHaveCount(5);
        expect(
          await ticks.evaluateAll((bars) =>
            bars.map((tick) => {
              const box = tick.getBoundingClientRect();
              return tick.contains(
                document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2),
              );
            }),
          ),
        ).toEqual([true, true, true, true, true]);
        const heading = page
          .locator('.structured-page-stage [data-block-id]')
          .filter({ has: page.getByRole('heading', { name: 'Decisions', exact: true }) });
        const distanceFromLanding = () =>
          heading.evaluate((node) =>
            Math.round(
              Math.abs(
                node.getBoundingClientRect().top -
                  parseFloat(getComputedStyle(node).scrollMarginTop),
              ),
            ),
          );
        expect(await distanceFromLanding()).toBeGreaterThan(0);
        await ticks.nth(2).click();
        await expect(panel).toBeVisible();
        await expect.poll(distanceFromLanding).toBe(0);
        await expect(panel.getByRole('button', { name: /^Decisions/ })).toHaveAttribute(
          'aria-current',
          'location',
        );
        await outline.getByRole('button', { name: 'Open outline column', exact: true }).click();
        await expect(outline).toHaveAttribute('data-inline-pinned', '');
      } else {
        await expect(outline.locator('.page-outline-strip, .page-outline-float')).toHaveCount(0);
        await expect(
          outline.getByRole('button', { name: 'Open outline column', exact: true }),
        ).toHaveCount(0);
      }
      await expect(
        outline.locator('.page-outline-list').getByRole('button', { name: /^Overview/ }),
      ).toBeVisible();
      await capture(desktop ? 'pinned' : 'expanded');
    });

test('the wide HTML outline stays at the shell edge and clears the framed column', async ({
  page,
}) => {
  await page.addInitScript(() => {
    window.addEventListener('error', (event) => {
      if (event.message.startsWith('ResizeObserver loop'))
        document.documentElement.dataset.fixtureResizeObserverLoop = event.message;
    });
  });
  await page.setViewportSize({ width: 1200, height: 900 });
  await page.goto(fixturePage);
  await page.mouse.move(720, 450);
  await run(page, 'mount');
  await run(page, 'setLayout', { layout: 'column' });
  await run(
    page,
    'authored',
    '<h2>First</h2><p style="height:1000px">One</p><h3>Second</h3><p style="height:1000px">Two</p><h2>Third</h2>',
  );
  const outline = page.getByRole('navigation', { name: 'Page outline' });
  const frame = page.frameLocator('#ask-page-fixture iframe');
  const first = frame.getByRole('heading', { name: 'First', exact: true });
  const third = frame.getByRole('heading', { name: 'Third', exact: true });
  await expect(outline.locator('.page-outline-toggle')).toHaveAttribute('aria-expanded', 'false');
  await expect(outline).not.toHaveAttribute('data-strip');

  // The frame centres in the space left of the tools, including both 44px gutters.
  const expected = (width: number, tools: number) => {
    const space = width - tools;
    const reading = Math.min(1280, space - 88);
    return { x: (space - reading) / 2, width: reading };
  };
  for (const width of [1280, 1440, 1920, 2560] as const) {
    await page.setViewportSize({ width, height: 900 });
    await expect(outline).toHaveAttribute('data-strip', '');
    const strip = outline.locator('.page-outline-strip');
    await expect(strip).toHaveAccessibleName('Outline');
    const stripBox = (await strip.boundingBox())!;
    expect(stripBox.x + stripBox.width).toBeCloseTo(width - 15, 0);
    expect(stripBox.width).toBe(46);
    const checkColumn = async (tools: number) => {
      const target = expected(width, tools);
      await expect
        .poll(async () => (await first.boundingBox())!.width)
        .toBeCloseTo(target.width, 0);
      const content = (await first.boundingBox())!;
      expect(content.x).toBeCloseTo(target.x, 0);
      expect(width - tools - content.x - content.width).toBeGreaterThanOrEqual(43.5);
    };
    await checkColumn(70);
    await expect(strip.locator('.page-outline-bar[data-plain]')).toHaveCount(3);
    await strip.hover();
    const panel = outline.locator('.page-outline-float');
    await expect(panel).toBeVisible();
    await expectOutlinePreview(page);
    if (width === 1440) {
      await expect(third).not.toBeInViewport();
      const row = panel.getByRole('button', { name: 'Third', exact: true });
      await row.click();
      await expect(third).toBeInViewport();
      await expect(panel).toBeVisible();
      await expect(row).toHaveAttribute('aria-current', 'location');
      await page.keyboard.press('Escape');
      await expect(panel).toBeHidden();
      await expect(strip).toBeFocused();
      await page.mouse.move(700, 450);
      await strip.hover();
    }
    await outline.getByRole('button', { name: 'Open outline column', exact: true }).click();
    await expect(outline).toHaveAttribute('data-inline-pinned', '');
    const pinned = (await outline.boundingBox())!;
    const size = Math.min(width * 0.18, width - 1064, 284);
    expect(pinned.width).toBeCloseTo(size - 2, 0);
    await checkColumn(size + 24);
    await expect
      .poll(async () => (await outline.boundingBox())!.x + pinned.width)
      .toBeCloseTo(width - 15, 0);
    await outline.getByRole('button', { name: 'Collapse outline column', exact: true }).click();
    await expect(outline).toHaveAttribute('data-strip', '');
  }
  await expect(page.locator('html')).not.toHaveAttribute('data-fixture-resize-observer-loop');
});

test('the expanded blocks and HTML outlines keep their place beside Chat and Comments', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const kind of ['blocks', 'html'] as const) {
    await test.step(`${kind}`, async () => {
      await page.setViewportSize({ width: 1920, height: 900 });
      await page.emulateMedia({ colorScheme: 'light', reducedMotion: 'reduce' });
      await load(page);
      if (kind === 'blocks') {
        await run(page, 'mount', { structuredOutline: true, structuredKind: 'table' });
      } else {
        await run(page, 'mount');
        await run(page, 'setLayout', { layout: 'column' });
        await run(
          page,
          'authored',
          '<h2>Overview</h2><p>Leave room for the outline and the panel.</p><h2>Decisions</h2><h2>Next steps</h2>',
        );
      }
      const frame = page.frameLocator('#ask-page-fixture iframe');
      const outline = page.getByRole('navigation', { name: 'Page outline' });
      const strip = outline.locator('.page-outline-strip');
      const rail = page.locator('.tmt-side-rail');
      const panel = page.locator('.tmt-side-panel:not([hidden])');
      const contentBox = async () => {
        if (kind === 'html') {
          const box = (await frame
            .getByRole('heading', { name: 'Overview', exact: true })
            .boundingBox())!;
          return { left: box.x, right: box.x + box.width, width: box.width };
        }
        return page.locator('.structured-page-stage .tmt-block-doc-body').evaluate((node) => {
          const box = node.getBoundingClientRect();
          const css = getComputedStyle(node);
          const left = box.left + parseFloat(css.paddingLeft);
          const right = box.right - parseFloat(css.paddingRight);
          return { left, right, width: right - left };
        });
      };
      await strip.hover();
      await outline.getByRole('button', { name: 'Open outline column', exact: true }).click();
      await expect(outline).toHaveAttribute('data-inline-pinned', '');
      await rail.getByRole('button', { name: /^Chat/ }).click();
      await expect(page.getByTestId('chat-panel')).toBeVisible();

      const check = async (width: number, chat = true) => {
        await page.setViewportSize({ width, height: 900 });
        await expect(panel).toBeVisible();
        await expect(outline).toHaveAttribute('data-pinned', '');
        await expect(outline).toHaveAttribute('data-inline-pinned', '');
        const size = Math.min(width * 0.18, width - 1064, 284);
        const column = (await outline.boundingBox())!;
        const sheet = (await panel.boundingBox())!;
        expect(sheet.x + sheet.width).toBeCloseTo(width - 12, 0);
        expect(sheet.width).toBeCloseTo(384 + (chat ? size : 0), 0);
        expect(column.width).toBeCloseTo(size - (chat ? 0 : 2), 0);
        if (chat) {
          expect(column.x).toBeCloseTo(sheet.x + 1, 0);
          await expect(rail).toBeHidden();
        } else {
          expect(sheet.x - column.x - column.width).toBeCloseTo(13, 0);
          await expect(rail).toBeVisible();
        }
        const reading = await contentBox();
        expect(reading.left).toBeGreaterThanOrEqual(16);
        expect(column.x - reading.right).toBeGreaterThanOrEqual(16);
        const available = width - 408 - size;
        // The parent reserves the left inset. The right marker lane and
        // both author gutters are inside the iframe's integer viewport.
        if (kind === 'html') {
          const viewport = Math.round(available - 28);
          expect(await frame.locator('html').evaluate((node) => node.clientWidth)).toBe(viewport);
          expect(reading.width).toBe(viewport - 28 - 2 * 16);
        } else expect(reading.width).toBeCloseTo(Math.min(800, available - 96), 0);
        expect(reading.width).toBeGreaterThanOrEqual(560);
        expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(width);
        if (kind === 'html') {
          expect(await frame.locator('html').evaluate((node) => node.scrollWidth)).toBe(
            await frame.locator('html').evaluate((node) => node.clientWidth),
          );
        }
        expect(await page.evaluate(() => localStorage.getItem('tmt:colab:outline-pin'))).toBe(
          'pinned',
        );
        if (
          process.env.COLAB_CAPTURE_DIR &&
          [1280, 1440, 1920].includes(width) &&
          (await page.getByTestId('chat-panel').isVisible())
        ) {
          await page.screenshot({
            path: `${process.env.COLAB_CAPTURE_DIR}/pin-chat-${kind}-${width}.png`,
          });
        }
      };
      for (const width of [1920, 1440, 1326, 1325, 1280, 1920]) await check(width);
      await (await commentsAction(page)).click();
      await expect(panel.getByRole('tab', { name: 'Comments' })).toHaveAttribute(
        'aria-selected',
        'true',
      );
      await check(1440, false);
    });
  }
});

// A wide HTML column leaves a gutter for the outline. A full page uses the compact trigger.
test('HTML outline uses the strip beside a column page and takes no width from a full page', async ({
  page,
}) => {
  await page.setViewportSize({ width: 2200, height: 900 });
  await page.goto(fixturePage);
  await run(page, 'mount');
  await run(page, 'setLayout', { layout: 'column' });
  await run(page, 'authored', '<h2>First</h2><h3>Second</h3><h2>Third</h2>');
  const frame = page.locator('#ask-page-fixture iframe');
  const outline = page.getByRole('navigation', { name: 'Page outline' });
  await expect(outline).toBeVisible();
  await expect(outline).toHaveAttribute('data-strip', '');
  await expect(outline.locator('.page-outline-toggle')).toHaveCount(0);
  // A full page has no gutter: the outline is its toggle, closed, and takes no width, so the frame
  // fills the main area, which is the window less the page tools' 70px rail: the menu floats and
  // reserves nothing (#7026).
  await run(page, 'setLayout', { layout: 'full' });
  await expect(outline).not.toHaveAttribute('data-strip');
  await expect(outline.locator('.page-outline-toggle')).toHaveAttribute('aria-expanded', 'false');
  const main = page.locator('.tmt-ui-shell-main');
  await expect.poll(async () => (await frame.boundingBox())!.width).toBe(2200 - 70);
  expect((await main.boundingBox())!.width).toBe(2200 - 70);
});

test('Escape leaves a block editor when the outline floats on hover (#7155)', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(fixturePage);
  await run(page, 'mount', { structuredOutline: true, selectOutlineBlocks: true });

  const block = page.locator('.structured-page-stage [data-block-id]').filter({
    hasText: 'Overview section.',
  });
  await block.click();
  const editor = block.locator('[contenteditable="true"]');
  await expect(editor).toBeFocused();

  const outline = page.getByRole('navigation', { name: 'Page outline' });
  await outline.locator('.page-outline-strip').hover();
  await expect(outline.locator('.page-outline-list')).toBeVisible();
  await expect(editor).toBeFocused();

  await page.keyboard.press('Escape');
  await expect(editor).toHaveCount(0);
  await expect(block).toHaveAttribute('data-selected', '');
  await expect(block).toBeFocused();
});
test('HTML outline stays below the bar and clears the pill and crumb as the shell narrows (#7023)', async ({
  page,
}) => {
  const intersects = (
    a: { x: number; y: number; width: number; height: number },
    b: { x: number; y: number; width: number; height: number },
  ) => a.x < b.x + b.width && a.x + a.width > b.x && a.y < b.y + b.height && a.y + a.height > b.y;
  const assertBelowBarAndClear = async (
    control: ReturnType<typeof page.locator>,
    frame: ReturnType<typeof page.locator>,
  ) => {
    await expect(control).toBeVisible();
    const controlBox = (await control.boundingBox())!;
    const barBox = (await page.locator('.tmt-ui-shell-bar').boundingBox())!;
    const frameBox = (await frame.boundingBox())!;
    expect(controlBox.y).toBeGreaterThanOrEqual(barBox.y + barBox.height - 0.5);
    if (await control.evaluate((node) => node.matches('.page-outline-strip'))) {
      expect(controlBox.x).toBeGreaterThan(frameBox.x + frameBox.width);
    } else
      expect(controlBox.x + controlBox.width).toBeLessThanOrEqual(frameBox.x + frameBox.width + 1);
    const pill = page.locator('.tmt-ui-shell-open:visible');
    if ((await pill.count()) > 0) {
      const pillBox = (await pill.first().boundingBox())!;
      expect(intersects(controlBox, pillBox)).toBe(false);
    }
    const title = page.locator('.tmt-ui-topbar-title:visible');
    if ((await title.count()) > 0) {
      const titleBox = (await title.first().boundingBox())!;
      expect(intersects(controlBox, titleBox)).toBe(false);
    }
    return { controlBox, frameBox };
  };

  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(fixturePage);
  await page.mouse.move(720, 450);
  await run(page, 'mount');
  await run(page, 'setLayout', { layout: 'column' });
  await run(
    page,
    'authored',
    '<h2>Overview</h2><p style="min-height:240px">Review the release checklist.</p><h2>Decisions</h2><p style="min-height:240px">Pick the launch layout.</p><h2>Next steps</h2><p style="min-height:240px">Publish the release notes.</p>',
  );
  const frame = page.locator('#ask-page-fixture iframe');
  const outline = page.getByRole('navigation', { name: 'Page outline' });
  const toggle = outline.locator('.page-outline-toggle');
  const list = outline.locator('.page-outline-list');

  // At 1440 the strip shares Chat's surface while the preview opens to its left.
  const strip = outline.locator('.page-outline-strip');
  const floating = outline.locator('.page-outline-float');
  const chatPanel = page.locator('.tmt-side-panel:not([hidden])');
  await (await pageAction(page.locator('#ask-page-fixture'), 'Chat')).click();
  await expect(chatPanel).toBeVisible();
  const { controlBox } = await assertBelowBarAndClear(strip, frame);
  const dock = (await chatPanel.locator('.chat-outline-dock').boundingBox())!;
  expect(controlBox.x + controlBox.width / 2).toBeCloseTo(dock.x + (dock.width - 1) / 2, 1);
  await strip.hover();
  await expect(list).toBeVisible();
  await expect
    .poll(async () => {
      const box = (await floating.boundingBox())!;
      return box.x + box.width;
    })
    .toBeCloseTo(dock.x - 6, 0);
  expect((await floating.boundingBox())!.y).toBeCloseTo(dock.y, 0);
  expect(intersects((await floating.boundingBox())!, (await chatPanel.boundingBox())!)).toBe(false);
  // The viewport centre is inside the preview with Chat open. Cross the
  // preview, then leave it over the visible part of the document.
  await floating.hover();
  await expect(list).toBeVisible();
  const previewLeft = (await floating.boundingBox())!.x;
  await page.mouse.move(previewLeft - 32, 450);
  await expect(list).toBeHidden();

  // Opening the left menu leaves the outline below the bar and clear of its controls.
  const pill = page.locator('.tmt-ui-shell-open').first();
  await pill.click();
  await expect(page.locator('.tmt-ui-rail')).toBeVisible();
  await assertBelowBarAndClear(strip, frame);
  await page.keyboard.press('Escape');
  await expect(page.locator('.tmt-ui-rail')).toBeHidden();

  // Close side panel and shrink to 1024px with rail collapsed: compact trigger stays below the bar.
  if ((await page.locator('.tmt-side-panel:not([hidden])').count()) > 0) {
    await chatAction(page).click();
  }
  await expect(page.locator('.tmt-side-panel:not([hidden])')).toHaveCount(0);
  await page.setViewportSize({ width: 1024, height: 900 });
  await expect(page.locator('.html-outline[data-compact]')).toBeVisible();
  const at1024 = await assertBelowBarAndClear(toggle, frame);
  expect(at1024.frameBox.width).toBe(1024 - 70);
  if (process.env.COLAB_CAPTURE_DIR) {
    await page.screenshot({
      path: `${process.env.COLAB_CAPTURE_DIR}/7023-1024-collapsed-light.png`,
    });
  }
  await toggle.click();
  await expect(list).toBeVisible();
  const list1024 = (await list.boundingBox())!;
  expect(list1024.y).toBeGreaterThanOrEqual(at1024.controlBox.y + at1024.controlBox.height);
  expect(list1024.x).toBeGreaterThanOrEqual(0);
  expect(list1024.x + list1024.width).toBeLessThanOrEqual(
    at1024.frameBox.x + at1024.frameBox.width + 1,
  );
  if (process.env.COLAB_CAPTURE_DIR) {
    await page.screenshot({
      path: `${process.env.COLAB_CAPTURE_DIR}/7023-1024-collapsed-open-light.png`,
    });
    await page.emulateMedia({ colorScheme: 'dark' });
    await page.screenshot({
      path: `${process.env.COLAB_CAPTURE_DIR}/7023-1024-collapsed-open-dark.png`,
    });
    await page.emulateMedia({ colorScheme: 'light' });
  }
  await toggle.click();
  await expect(list).toBeHidden();
});

test('a comment-only reader can comment on a whole block at 390 in each theme', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const theme of ['light', 'dark'] as const) {
    await test.step(`${theme}`, async () => {
      await page.setViewportSize({ width: 390, height: 900 });
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      await load(page);
      await run(page, 'mount', { structured: true, commentOnly: true });
      const document = page.locator('.tmt-block-doc[data-comment-lane]');
      const block = document.locator(`[data-block-id="${id(98)}"]`);
      await expect(block).toHaveAttribute('data-readonly', '');
      await expect(block.getByText('Exact selected text', { exact: true })).toBeVisible();
      await expect(
        document.locator('[data-slot="block-handle"], [contenteditable="true"]'),
      ).toHaveCount(0);
      await expect(page.getByRole('button', { name: 'Selection mode', exact: true })).toHaveCount(
        0,
      );
      const comment = block.getByRole('button', { name: 'Comment on block', exact: true });
      await expect(comment).toBeVisible();
      await expect(comment).toBeInViewport({ ratio: 1 });
      await expect(block.locator('.structured-comment-action')).toHaveCSS('opacity', '1');
      if (process.env.COLAB_CAPTURE_DIR)
        await page.screenshot({ path: capturePath(`comment-only-block-lane-390-${theme}.png`) });
      await comment.click();
      const annotation = page.getByRole('dialog', { name: 'Annotate selection' });
      const input = annotation.getByRole('combobox', { name: 'Message' });
      await expect(input).toBeFocused();
      if (process.env.COLAB_CAPTURE_DIR)
        await page.screenshot({
          path: capturePath(`comment-only-block-composer-390-${theme}.png`),
        });
      // The card quotes its passage, titled with it (m3, #7089).
      await expect(annotation.locator('.annotation-quote')).toHaveAttribute(
        'title',
        'Exact selected text',
      );
      await expect(
        annotation.getByText('This text changed on the page', { exact: false }),
      ).toHaveCount(0);
      await input.fill('Review this block');
      await annotation
        .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
        .click();
      await expect.poll(async () => (await run(page, 'discussionProof'))?.length).toBe(1);
      expect((await run(page, 'discussionProof'))[0].anchor).toEqual({
        block: id(98),
        quote: { exact: 'Exact selected text', prefix: '', suffix: '' },
      });
      await backToComments(page).click();
      await expect(
        commentsRegion(page).getByRole('button', {
          name: 'Exact selected text You Review this block 1 message',
          exact: true,
        }),
      ).toBeVisible();
      await commentsClose(page, 'empty').click();
      await expect(commentsRegion(page)).toBeHidden();
      const marker = block.getByRole('button', { name: 'Open comment 1', exact: true });
      await expect(marker).toBeInViewport();
      const markerBox = (await marker.boundingBox())!;
      expect(markerBox.x + markerBox.width).toBeLessThanOrEqual(390);
      await marker.click();
      await expect(page.getByText('Review this block', { exact: true })).toBeVisible();
    });
  }
});

test('a structured text selection can ask an agent with the selected quote', async ({ page }) => {
  await page.goto(fixturePage);
  await run(page, 'mount', { structured: true });
  const block = page.locator('[data-block-id]').filter({ hasText: 'Exact selected text' });
  await expect(block).toBeVisible();
  await expect(page.getByRole('button', { name: 'Selection mode', exact: true })).toHaveCount(0);
  await page.keyboard.press('c');
  await expect(page.getByRole('dialog', { name: 'Annotate selection' })).toHaveCount(0);
  const box = (await block.getByText('Exact selected text').boundingBox())!;
  await page.mouse.move(box.x + 2, box.y + box.height / 2);
  await page.mouse.down();
  await page.mouse.move(box.x + box.width - 2, box.y + box.height / 2, { steps: 8 });
  await page.mouse.up();
  await page.getByRole('button', { name: 'Annotate', exact: true }).click();
  const annotation = page.getByRole('dialog', { name: 'Annotate selection' });
  const input = annotation.getByRole('combobox', { name: 'Message' });
  await expect(input).toBeFocused();
  await input.fill('@');
  await page
    .getByRole('option', { name: /Agent 1/ })
    .first()
    .click();
  await input.fill('@Agent 1 Review this passage');
  await input.press('Enter');
  await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(1);
  const thread = (await run(page, 'discussionProof'))[0];
  expect(thread.anchor.block).toBe(id(98));
  expect(thread.anchor.quote.exact).toContain('selected');
  expect((await run(page, 'proof')).sends[0].message).toContain('Review this passage');
  expect((await run(page, 'proof')).sends[0].message).toContain(id(98));
});

test('Full screen and back keep the frame that a mockup already draws (#9717)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await load(page);
  await run(page, 'mount', { structured: true, structuredKind: 'mockup', creator: true });
  const stage = page.locator('.tmt-block-mockup-frame').first();
  await expect(stage.locator('iframe')).toHaveCount(1);
  await expect(stage).not.toHaveAttribute('aria-busy', 'true');
  // A new frame would take the mockup's state, its scroll and the focus in it away.
  const frames = await stage.evaluateHandle((node) => {
    const added: string[] = [];
    new MutationObserver((changes) => {
      for (const change of changes) for (const item of change.addedNodes) added.push(item.nodeName);
    }).observe(node, { childList: true });
    return { added, first: node.querySelector('iframe') };
  });
  const kept = () =>
    stage.evaluate((node, was) => node.querySelector('iframe') === was.first, frames);
  await page.getByRole('button', { name: 'Full screen', exact: true }).press('Enter');
  const viewer = page.getByRole('dialog');
  await expect(viewer).toBeVisible();
  await page.keyboard.press('Tab');
  await expect(viewer.locator('iframe')).toBeFocused();
  expect(await kept()).toBe(true);
  // Close is a control of the page, so leave the frame first.
  await viewer.getByRole('button', { name: 'Close full screen', exact: true }).press('Enter');
  await expect(viewer).toHaveCount(0);
  expect(await kept()).toBe(true);
  expect(await frames.evaluate(({ added }) => added)).toEqual([]);
});

// A full-screen viewer paints above the open side panel (#7193), focus stays in it, and closing it
// returns focus to its opener with the panel as it was. The mockup's full-screen view stands for
// every block viewer: each one portals through its block's UiTheme.
test('a full-screen mockup view paints above the open side panel at each width (#7193)', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    await test.step(`${width}`, async () => {
      await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
      await load(page);
      await run(page, 'mount', { structured: true, structuredKind: 'mockup', creator: true });
      await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
      await (await toolAction(page, /^To-dos\b/)).click();
      const tab = page
        .getByRole('complementary', { name: 'Page panel', exact: true })
        .getByRole('tab', { name: 'To-dos', exact: true });
      await expect(tab).toHaveAttribute('aria-selected', 'true');
      // At 390px the panel lies over the page, so the opener is reached by keyboard.
      const opener = page.getByRole('button', { name: 'Full screen', exact: true });
      await opener.press('Enter');
      const viewer = page.getByRole('dialog');
      await expect(viewer).toBeVisible();
      expect(await viewer.evaluate(topmostAtViewerCorner)).toBe('viewer');
      for (let press = 0; press < 8; press += 1) {
        await page.keyboard.press('Tab');
        expect(await viewer.evaluate((node) => node.contains(document.activeElement))).toBe(true);
      }
      await page.keyboard.press('Escape');
      await expect(viewer).toHaveCount(0);
      await expect(opener).toBeFocused();
      await expect(tab).toHaveAttribute('aria-selected', 'true');
    });
});

for (const kind of ['duplicate', 'image', 'mockup'] as const)
  test(`a ${kind} block comment stays on the chosen block`, async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(fixturePage);
    await run(page, 'mount', { structured: true, structuredKind: kind, commentOnly: true });
    const chosen = page.locator(`[data-block-id="${id(99)}"]`);
    const other = page.locator(`[data-block-id="${id(98)}"]`);
    await expect(chosen).toBeVisible();
    await chosen.hover({ position: { x: 4, y: 4 } });
    await chosen.getByRole('button', { name: 'Comment on block', exact: true }).click();
    const annotation = page.getByRole('dialog', { name: 'Annotate selection' });
    await annotation.getByRole('combobox', { name: 'Message' }).fill('Review this block');
    await annotation
      .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
      .click();
    await expect.poll(async () => (await run(page, 'discussionProof'))?.length).toBe(1);
    const thread = (await run(page, 'discussionProof'))[0];
    expect(thread.anchor.block).toBe(id(99));
    if (kind === 'duplicate') expect(thread.anchor.quote.exact).toBe('Exact selected text');
    else expect(thread.anchor.quote).toBeUndefined();
    await backToComments(page).click();
    await expect(chosen.getByRole('button', { name: 'Open comment 1' })).toBeVisible();
    const marker = (await chosen.getByRole('button', { name: 'Open comment 1' }).boundingBox())!;
    expect(marker.x + marker.width).toBeLessThanOrEqual(1440 - 8);
    await expect(other.getByRole('button', { name: 'Open comment 1' })).toHaveCount(0);
    if (kind === 'duplicate') {
      await run(page, 'changeStructuredBlock', id(99));
      await expect(chosen).toContainText('Edited block text');
      await expect(chosen.getByRole('button', { name: 'Open comment 1' })).toBeVisible();
      await expect(other.getByRole('button', { name: 'Open comment 1' })).toHaveCount(0);
      // Turned into a heading in place (#6742), the block keeps its ID, so its comment stays.
      await run(page, 'retypeStructuredBlock', {
        block: id(99),
        type: 'heading',
        props: { level: 3 },
      });
      await expect(chosen.getByRole('heading', { level: 3 })).toHaveText('Edited block text');
      await expect(chosen.getByRole('button', { name: 'Open comment 1' })).toBeVisible();
      // Into code, the comment's quote may no longer be found, but its thread opens on the block.
      const errors: string[] = [];
      page.on('pageerror', (error) => errors.push(error.message));
      await run(page, 'retypeStructuredBlock', { block: id(99), type: 'code', props: {} });
      await expect(page.getByRole('group', { name: 'code: Edited block text' })).toBeVisible();
      await chosen.getByRole('button', { name: 'Open comment 1' }).click();
      const discussion = page.locator(`[data-block-id="${id(99)}"] + .inline-discussion`);
      await expect(discussion.getByText('Review this block', { exact: true })).toBeVisible();
      await discussion.getByRole('button', { name: 'Close (Esc)' }).click();
      await expect(discussion).toHaveCount(0);
      expect(errors).toEqual([]);
      await run(page, 'removeStructuredBlock', id(99));
      await expect(chosen).toHaveCount(0);
      await expect(other.getByRole('button', { name: 'Open comment 1' })).toHaveCount(0);
      await (await pageAction(page.locator('#ask-page-fixture'), 'Comments')).click();
      // Comments opens to its cards (#7089); the comment's card opens it.
      await openCard(page);
      await expect(page.getByText('Review this block', { exact: true })).toBeVisible();
    }
  });

test('selection uses admitted comment authority without Ask; a read-only page has no mode or C action', async ({
  page,
}) => {
  await page.goto(fixturePage);
  await run(page, 'mount', { commentOnly: true });
  const mode = page.locator('.tmt-side-rail [data-id="select"]');
  const entry = await selectionAction(page);
  await expect(entry).toHaveAttribute('aria-checked', 'false');
  await entry.click();
  await page.frameLocator('#ask-page-fixture iframe').locator('#selected').click();
  const input = page
    .getByRole('dialog', { name: 'Annotate selection' })
    .getByRole('combobox', { name: 'Message' });
  await expect(input).toBeFocused();
  await input.fill('A comment without Ask authority');
  expect((await run(page, 'proof')).sends).toEqual([]);
  await page.getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true }).click();
  await expect.poll(async () => (await run(page, 'discussionProof'))?.length).toBe(1);
  expect((await run(page, 'proof')).sends).toEqual([]);
  await page.evaluate(() => {
    location.hash = '/pages/notes';
  });
  const readonly = page.frameLocator('#ask-page-fixture iframe').locator('#other-page');
  await expect(readonly).toHaveText('Another fixture page');
  await expect(await selectionAction(page)).toHaveCount(0);
  await page.keyboard.press('Escape');
  await expect(mode).toHaveCount(0);
  await readonly.click();
  await page.keyboard.press('c');
  await expect(mode).toHaveCount(0);
  await expect(page.getByRole('dialog', { name: 'Annotate selection' })).toHaveCount(0);
  expect((await run(page, 'proof')).sends).toEqual([]);
});

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`highlight opens its retained discussion without publishing ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((value) => {
        document.documentElement.dataset.theme = value;
      }, theme);
      await page.goto(fixturePage);
      await run(page, 'mount');
      await run(page, 'conversation', {
        surface: 'thread',
        state: 'empty',
        message: 'Existing anchored discussion',
      });
      const frame = page.frameLocator('#ask-page-fixture iframe');
      await expect(sheetMarkers(page)).toHaveCount(1);
      const before = await run(page, 'discussionProof');
      const proof = await run(page, 'proof');
      // The passage's centre in the window; opening its Discussion may scroll the page to it.
      const passage = async () => {
        const rect = await frame.locator('#selected').evaluate((node) => {
          const range = node.ownerDocument.createRange();
          range.selectNodeContents(node);
          const box = range.getBoundingClientRect();
          return { x: box.left + box.width / 2, y: box.top + box.height / 2 };
        });
        const iframe = (await page.locator('#ask-page-fixture iframe').boundingBox())!;
        return { x: iframe.x + rect.x, y: iframe.y + rect.y };
      };
      const point = await passage();
      await page.mouse.move(point.x, point.y);
      await expect(frame.locator('[data-colab-selection-outline]')).toHaveCount(1);
      if (captureForReview)
        await page.screenshot({ path: capturePath(`2586-hover-${width}-${theme}.png`) });
      await page.mouse.click(point.x, point.y);
      const window = page.getByTestId('comment-thread');
      await expect(window).toBeVisible();
      await expect(window).toHaveAttribute('data-layout', 'discussion');
      await expect(
        window.getByText('Existing anchored discussion', { exact: true }).first(),
      ).toBeVisible();
      if (captureForReview)
        await page.screenshot({ path: capturePath(`2586-open-${width}-${theme}.png`) });
      const input = window.getByRole('combobox', { name: 'Message' });
      await input.fill('Keep this discussion draft');
      await commentsClose(page, 'discussion').click();
      await expect(openPanel(page)).toHaveCount(0);
      await (await selectionAction(page)).click();
      const again = await passage();
      await page.mouse.click(again.x, again.y);
      await expect(input).toHaveText('Keep this discussion draft');
      await expect(
        window.getByText('Existing anchored discussion', { exact: true }).first(),
      ).toBeVisible();
      expect(await run(page, 'discussionProof')).toEqual(before);
      expect(await run(page, 'proof')).toEqual(proof);
    });

test('a live archive preserves Chat text for Copy and removes publication controls', async ({
  page,
}) => {
  await mount(page);
  const input = await compose(page);
  const draft = '@Agent 1 Explain exactly';
  await expect(input).toHaveText(draft, { useInnerText: true });
  await page.evaluate(() => {
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: {
        writeText: async (value: string) => {
          (window as any).copiedArchiveDraft = value;
        },
      },
    });
  });
  await run(page, 'archive');
  await expect(page.locator('#ask-page-fixture .status')).toContainText(text.archiveReadOnly);
  const chat = page.getByTestId('chat-panel');
  await expect(chat.getByText(text.unsentDraft, { exact: true })).toBeVisible();
  await expect(chat.locator('.archive-unsent-draft pre')).toHaveText(draft);
  await expect(chat.getByRole('combobox')).toHaveCount(0);
  await expect(
    chat.getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true }),
  ).toHaveCount(0);
  await expect(chat.getByRole('button', { name: /Attach/ })).toHaveCount(0);
  await chat.getByRole('button', { name: text.copyDraft, exact: true }).click();
  expect(await page.evaluate(() => (window as any).copiedArchiveDraft)).toBe(draft);
  await expect(page.getByRole('button', { name: 'Agents', exact: true })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Selection mode', exact: true })).toHaveCount(0);
  expect((await run(page, 'proof')).sends).toEqual([]);
  expect((await run(page, 'proof')).actions).toEqual([]);
});

test('a verified restore keeps a Chat draft inert until the reader sends', async ({ page }) => {
  await mount(page);
  const input = await compose(page);
  const draft = '@Agent 1 Explain exactly';
  await expect(input).toHaveText(draft, { useInnerText: true });
  await run(page, 'archive');
  const chat = page.getByTestId('chat-panel');
  await expect(chat.locator('.archive-unsent-draft pre')).toHaveText(draft);
  await run(page, 'restore');
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
  await expect(chat.getByRole('combobox', { name: 'Message', exact: true })).toHaveText(draft, {
    useInnerText: true,
  });
  await expect(chat.locator('.archive-unsent-draft')).toHaveCount(0);
  expect((await run(page, 'proof')).sends).toEqual([]);
  expect((await run(page, 'proof')).actions).toEqual([]);
});

test('archive keeps an open anchored draft mounted as read-only Copy text', async ({ page }) => {
  await page.goto(fixturePage);
  await run(page, 'mount');
  const quote = page.frameLocator('iframe').locator('#selected');
  await quote.evaluate((node) => {
    const range = document.createRange();
    range.selectNodeContents(node);
    const selection = node.ownerDocument.getSelection()!;
    selection.removeAllRanges();
    selection.addRange(range);
  });
  await expect(page.getByTestId('selection-ask')).toBeVisible();
  await page.getByTestId('selection-ask').click();
  const annotation = page.getByRole('dialog', { name: 'Annotate selection' });
  await annotation
    .getByRole('combobox', { name: 'Message', exact: true })
    .fill('Keep this anchored draft');
  await run(page, 'archive');
  await expect(annotation).toBeVisible();
  await expect(annotation.locator('.archive-unsent-draft pre')).toHaveText(
    'Keep this anchored draft',
  );
  await expect(annotation.getByRole('button', { name: 'Copy', exact: true })).toBeVisible();
  await expect(annotation.getByRole('combobox')).toHaveCount(0);
  await expect(
    annotation.getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true }),
  ).toHaveCount(0);
  expect((await run(page, 'proof')).sends).toEqual([]);
  expect((await run(page, 'proof')).actions).toEqual([]);
});

for (const [width, height, theme] of [
  [1440, 900, 'light'],
  [390, 900, 'dark'],
  [1440, 500, 'light'],
  [390, 300, 'dark'],
  [720, 450, 'light'],
] as const) {
  test(`Escape steps the retained Discussion ladder and keeps the draft ${width} ${height} ${theme}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height });
    const scale = width === 720 ? await page.context().newCDPSession(page) : undefined;
    if (scale) {
      // The layout/DPR combination of a 1440x900 display at 200% zoom; this is
      // an explicit metrics control, not manipulation of browser chrome.
      await scale.send('Emulation.setDeviceMetricsOverride', {
        width,
        height,
        deviceScaleFactor: 2,
        mobile: false,
      });
      expect(await page.evaluate(() => devicePixelRatio)).toBe(2);
    }
    await page.emulateMedia({ colorScheme: theme });
    await page.addInitScript((value) => {
      document.documentElement.dataset.theme = value;
    }, theme);
    await page.goto(fixturePage);
    await run(page, 'mount');
    await run(
      page,
      'change',
      '<main style="height:1800px"><p id="selected" style="margin-left:calc(100% - 150px);padding-top:1000px">Exact selected text</p></main>',
    );
    await run(page, 'conversation', {
      surface: 'thread',
      state: 'replied',
      message: 'Existing discussion. '.repeat(45),
    });
    // A sheet over a short viewport leaves no room above it, and the group then hides (its state
    // stays in the DOM): the control is read through that, and pressed while the page shows it.
    const mode = page
      .locator('.tmt-side-rail')
      .getByRole('button', { name: 'Selection mode', exact: true, includeHidden: true });
    await (await selectionAction(page)).click();
    await expect(mode).toHaveAccessibleName(text.selectionMode);
    await expect(mode).toHaveAttribute('aria-keyshortcuts', 'c Escape');
    await sheetMarkers(page).click();
    const window = commentsRegion(page);
    await expect(page.getByTestId('comment-thread')).toHaveAttribute('data-layout', 'discussion');
    const input = window.getByRole('combobox', { name: 'Message' });
    await input.fill('Draft retained @');
    await expect(page.getByRole('option').first()).toBeVisible();
    await input.press('Escape');
    await expect(page.getByRole('option')).toHaveCount(0);
    await expect(window).toBeVisible();
    await expect(mode).toHaveAttribute('aria-pressed', 'true');
    await expect(input).toHaveText('Draft retained @');
    for (const key of ['Shift+Escape', 'Alt+Escape', 'Control+Escape', 'Meta+Escape'])
      await input.press(key);
    await expect(window).toBeVisible();
    if (captureForReview)
      await page.screenshot({ path: capturePath(`2719-thread-${width}-${height}-${theme}.png`) });
    if (height <= 500) {
      if (width === 1440) {
        const box = (await window.boundingBox())!;
        const header = (await page.locator('.tmt-ui-shell-bar').boundingBox())!;
        expect(box.y).toBeGreaterThanOrEqual(header.y + header.height);
        expect(box.y + box.height).toBeLessThanOrEqual(height);
      }
      const send = window.getByRole('button', {
        name: /^(?:Send(?: · to .+)?|Comment)$/,
        exact: true,
      });
      await send.scrollIntoViewIfNeeded();
      await expect
        .poll(async () => {
          const action = (await send.boundingBox())!;
          const shell = (await window.boundingBox())!;
          return action.y >= shell.y && action.y + action.height <= shell.y + shell.height;
        })
        .toBe(true);
      if (captureForReview)
        await page.screenshot({
          path: capturePath(`2719-composer-${width}-${height}-${theme}.png`),
        });
    }
    // With no list rung, Escape closes the Discussion and retains selection mode.
    await input.press('Escape');
    await expect(window).toHaveCount(0);
    await expect(mode).toHaveAttribute('aria-pressed', 'true');
    await page.keyboard.press('Escape');
    await expect(mode).toHaveCount(0);
    await expect(await selectionAction(page)).toHaveAccessibleName(text.selectionMode);
    await page.keyboard.press('Escape');
    await sheetMarkers(page).click();
    await expect(input).toHaveText('Draft retained @');
    expect((await run(page, 'proof')).sends).toEqual([]);
    expect((await run(page, 'proof')).actions).toEqual([]);
    await expect(page.getByRole('option')).toHaveCount(0);
    await commentsClose(page, 'discussion').click();
    await expect(window).toHaveCount(0);
    await (await selectionAction(page)).click();
    await moreAction(page).evaluate((node) => node.blur());
    for (const key of ['Shift+Escape', 'Alt+Escape', 'Control+Escape', 'Meta+Escape'])
      await page.keyboard.press(key);
    await page.evaluate(() =>
      document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })),
    );
    await expect(mode).toHaveAttribute('aria-pressed', 'true');
    await page.keyboard.down('Escape');
    await page.keyboard.down('Escape');
    await page.keyboard.up('Escape');
    await expect(mode).toHaveCount(0);
    await scale?.detach();
  });
}

test('Escape closes Chat after suggestions, keeps its draft and keeps a busy send running at each width', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390]) {
    await test.step(`${width}`, async () => {
      await page.setViewportSize({ width, height: 900 });
      await mount(page);
      const chat = page.getByTestId('chat-panel');
      const input = chat.getByRole('combobox', { name: 'Message' });
      await input.fill('Chat draft @');
      await expect(page.getByRole('option').first()).toBeVisible();
      await input.press('Escape');
      await expect(page.getByRole('option')).toHaveCount(0);
      await expect(chat).toBeVisible();
      const close = page
        .locator('.tmt-side-panel[aria-label="Page panel"]')
        .getByRole('button', { name: 'Close (Esc)', exact: true });
      await close.focus();
      for (const key of ['Shift+Escape', 'Alt+Escape', 'Control+Escape', 'Meta+Escape'])
        await page.keyboard.press(key);
      await expect(chat).toBeVisible();
      await input.press('Escape');
      await expect(chat).toBeHidden();
      await expect(openPanel(page)).toHaveCount(0);
      await expect(chatAction(page)).toBeFocused();
      await (await pageAction(page, 'Chat')).click();
      await expect(input).toHaveText('Chat draft @');
      expect((await run(page, 'proof')).sends).toEqual([]);
      await compose(page);
      await run(page, 'pausePrepare');
      await input.press('Enter');
      await expect(
        chat.getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true }),
      ).toBeDisabled();
      await page
        .locator('.tmt-side-panel[aria-label="Page panel"]')
        .getByRole('button', { name: 'Close (Esc)', exact: true })
        .focus();
      // #5870: Escape closes Chat during the send, which keeps running in its hidden composer.
      await page.keyboard.press('Escape');
      await expect(chat).toBeHidden();
      expect((await run(page, 'proof')).sends).toEqual([]);
      await run(page, 'resumePrepare');
      await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(1);
      await (await pageAction(page, 'Chat')).click();
      await expect(chat).toBeVisible();
    });
  }
});

test('Escape does not close the Discussion view during its explicit send', async ({ page }) => {
  await page.goto(fixturePage);
  await run(page, 'mount');
  await run(page, 'conversation', {
    surface: 'thread',
    state: 'replied',
    message: 'Existing discussion',
  });
  await sheetMarkers(page).click();
  const window = commentsRegion(page);
  const input = window.getByRole('combobox', { name: 'Message' });
  await input.fill('@');
  await page.getByRole('option').first().click();
  await input.fill('@Agent 1 Anchored busy turn');
  await run(page, 'pausePrepare');
  await input.press('Enter');
  await expect(
    window.getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true }),
  ).toBeDisabled();
  await commentsClose(page, 'discussion').focus();
  await page.keyboard.press('Escape');
  await expect(window).toBeVisible();
  expect((await run(page, 'proof')).sends).toEqual([]);
  await run(page, 'resumePrepare');
  await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(1);
});

for (const [width, theme] of [
  [1440, 'light'],
  [390, 'dark'],
] as const) {
  test(`@ opens the existing Chat once and retains its editor ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ colorScheme: theme });
    await page.goto(fixturePage);
    await run(page, 'mount');
    const frame = page.frameLocator('#ask-page-fixture iframe');
    await frame.locator('#selected').click();
    await page.evaluate(() =>
      document.body.dispatchEvent(new KeyboardEvent('keydown', { key: '@', bubbles: true })),
    );
    for (const modified of ['Control+Shift+@', 'Alt+Shift+@', 'Meta+Shift+@'])
      await page.keyboard.press(modified);
    const keys = await page.context().newCDPSession(page);
    await keys.send('Input.dispatchKeyEvent', {
      type: 'keyDown',
      key: '@',
      code: 'Digit2',
      modifiers: 8,
      autoRepeat: true,
    });
    await keys.send('Input.dispatchKeyEvent', {
      type: 'keyUp',
      key: '@',
      code: 'Digit2',
      modifiers: 8,
    });
    await keys.detach();
    await expect(page.getByTestId('chat-panel')).toHaveCount(0);
    // An open menu keeps the shortcut from opening Chat.
    await page.locator('.page-header-actions').getByRole('button', { name: 'More' }).click();
    await page.keyboard.press('Shift+@');
    await expect(page.getByRole('menu')).toBeVisible();
    await expect(page.getByTestId('chat-panel')).toHaveCount(0);
    await page.keyboard.press('Escape');
    await frame.locator('#selected').click();
    await page.keyboard.press('Shift+@');
    const chat = page.getByTestId('chat-panel');
    const input = chat.getByRole('combobox', { name: 'Message' });
    await expect(input).toBeFocused();
    await expect(input).toHaveText('@');
    await expect(page.getByRole('option').first()).toBeVisible();
    if (captureForReview)
      await page.screenshot({ path: capturePath(`2722-chat-shortcut-${width}-${theme}.png`) });
    await input.press('Escape');
    await input.fill('Retained Chat draft');
    await input.evaluate((node) => node.setAttribute('data-editor-lifetime', 'retained'));
    const close = page
      .locator('.tmt-side-panel[aria-label="Page panel"]')
      .getByRole('button', { name: 'Close (Esc)', exact: true });
    await close.focus();
    await page.keyboard.press('Shift+@');
    await expect(input).toBeFocused();
    await expect(input).toHaveText('Retained Chat draft');
    await expect(input).toHaveAttribute('data-editor-lifetime', 'retained');
    if (captureForReview)
      await page.screenshot({ path: capturePath(`2722-chat-${width}-${theme}.png`) });
    await input.press('Escape');
    await expect(chat).toBeHidden();
    await expect(page.locator('#ask-page-fixture iframe')).toBeFocused();
    await page.keyboard.press('Shift+@');
    await expect(input).toBeFocused();
    await expect(input).toContainText('Retained Chat draft');
    await expect(input).toContainText('@');
    await expect(input).toHaveAttribute('data-editor-lifetime', 'retained');
    await close.click();
    await expect(chat).toBeHidden();
    expect((await run(page, 'proof')).sends).toEqual([]);
    // An annotation window is not modal: @ still reaches the existing Chat while it is open.
    await frame.locator('#selected').evaluate((node) => {
      const range = node.ownerDocument.createRange();
      range.selectNodeContents(node);
      const selection = node.ownerDocument.getSelection()!;
      selection.removeAllRanges();
      selection.addRange(range);
    });
    await page.getByTestId('selection-ask').click();
    const thread = page.getByRole('dialog', { name: 'Annotate selection' });
    // The new thread's window in Comments is a card with no title row: Cancel and Comment end its
    // field's row (#7089, m3).
    const dismiss = thread.getByRole('button', { name: 'Cancel', exact: true });
    await expect(thread.getByRole('button', { name: 'Comment', exact: true })).toBeVisible();
    const draft = thread.getByRole('combobox', { name: 'Message' });
    await draft.fill('Keep this selection draft');
    const original = await draft.elementHandle();
    await dismiss.focus();
    await page.keyboard.press('Tab');
    await page.keyboard.press('Shift+Tab');
    await expect(dismiss).toBeFocused();
    if (captureForReview)
      await page.screenshot({ path: capturePath(`2722-thread-${width}-${theme}.png`) });
    await page.keyboard.press('Shift+@');
    await expect(input).toBeFocused();
    // The annotation stays mounted behind Chat. Close returns to the invoking control.
    await expect(thread).toBeHidden();
    if (width === 390) {
      await close.click();
      await expect(dismiss).toBeFocused();
    } else await (await commentsAction(page)).click();
    await expect(thread).toBeVisible();
    await expect(draft).toHaveText('Keep this selection draft');
    expect(await draft.evaluate((node, before) => node === before, original)).toBe(true);
    expect((await run(page, 'proof')).sends).toEqual([]);
  });
  test(`all shared drawer gutters preserve the author frame ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ colorScheme: theme });
    await page.goto(fixturePage);
    await run(page, 'mount', { attachments: true });
    const frame = page.locator('#ask-page-fixture iframe');
    await expect(frame).toBeVisible();
    const before = await frame.boundingBox();
    // Chat and Comments are the side panel's tabs now: side-rail.spec.ts holds their geometry.
    for (const [action, panel] of [
      ['Source', 'source'],
      ['Agents', 'agents'],
      ['Files', 'files'],
      ['Export page', 'export'],
    ]) {
      await (await pageAction(page, action!)).click();
      const drawer = page.locator(`.tmt-ui-drawer[data-panel=${panel}][open]`);
      await expect(drawer).toBeVisible();
      const box = (await drawer.boundingBox())!;
      const gap = width <= 480 ? 4 : 8;
      expect(box.x + box.width).toBe(width - gap);
      expect(box.y).toBe(headerHeight(width) + gap);
      expect(box.y + box.height).toBe(900 - gap);
      await expect(drawer).toHaveCSS('border-right-width', '1px');
      expect((await frame.boundingBox())?.width).toBe(before?.width);
      if (captureForReview)
        await page.screenshot({ path: capturePath(`2722-gutter-${panel}-${width}-${theme}.png`) });
      await drawer.getByRole('button', { name: /^Close / }).click();
      await expect(drawer).toBeHidden();
    }
  });
}

test('@ waits for restored drafts and cancels on close, closed early or not', async ({ page }) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const closeEarly of [false, true]) {
    await test.step(`close early ${closeEarly}`, async () => {
      await load(page);
      await run(page, 'mount', { drafts: 'session', holdDraftRead: true });
      await page.frameLocator('#ask-page-fixture iframe').locator('#selected').click();
      await page.keyboard.press('Shift+@');
      const chat = page.getByTestId('chat-panel');
      const input = chat.getByRole('combobox', { name: 'Message' });
      await expect(chat).toBeVisible();
      await expect(input).toHaveText('');
      if (closeEarly)
        await page
          .locator('.tmt-side-panel[aria-label="Page panel"]')
          .getByRole('button', { name: 'Close (Esc)', exact: true })
          .click();
      await run(page, 'finishDraftRead');
      if (closeEarly) {
        await expect(chat).toBeHidden();
        await (await pageAction(page, 'Chat')).click();
        await expect(input).toHaveText('');
      } else {
        await expect(input).toBeFocused();
        await expect(input).toHaveText('@');
      }
      expect((await run(page, 'proof')).sends).toEqual([]);
    });
  }
});

for (const width of [1440, 390])
  test(`@ refuses a live archived page ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto(fixturePage);
    await run(page, 'mount');
    await run(page, 'archive');
    await expect(page.locator('#ask-page-fixture .status')).toContainText(text.archiveReadOnly);
    await page.frameLocator('#ask-page-fixture iframe').locator('#selected').click();
    await page.keyboard.press('Shift+@');
    await expect(page.getByTestId('chat-panel')).toHaveCount(0);
    await page.locator('#ask-page-fixture iframe').focus();
    await page.keyboard.press('Shift+@');
    await expect(page.getByTestId('chat-panel')).toHaveCount(0);
    expect((await run(page, 'proof')).sends).toEqual([]);
  });

test('on a phone the annotation window leaves its quote in view (#6731)', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(fixturePage);
  await run(page, 'mount');
  await run(
    page,
    'change',
    '<div style="height:560px"></div><p id="selected">Exact selected text</p><div style="height:1200px"></div>',
  );
  const target = page.frameLocator('#ask-page-fixture iframe').locator('#selected');
  await expect(target).toBeVisible();
  await (await selectionAction(page)).click();
  await target.click();
  const popover = page.getByRole('dialog', { name: 'Annotate selection' });
  await expect(popover.getByRole('combobox', { name: 'Message' })).toBeFocused();
  // The window opens in the Comments sheet over the page, and quotes the passage at its top, in
  // view above its field (#7026, m3).
  const quote = popover.locator('.annotation-quote');
  await expect(quote).toHaveText('Exact selected text');
  await expect(quote).toBeInViewport({ ratio: 1 });
  const field = (await popover.getByRole('combobox', { name: 'Message' }).boundingBox())!;
  expect((await quote.boundingBox())!.y).toBeLessThan(field.y);
});

test('selection affordance clears after each ending', async ({ page }) => {
  test.setTimeout(7 * 30_000);
  stepped.add(page);
  for (const ending of [
    'Escape',
    'blur',
    'keyboard blur',
    'empty click',
    'scroll away',
    'release outside',
    'source update',
  ] as const)
    await test.step(`${ending}`, async () => {
      await load(page);
      await run(page, 'mount');
      await run(
        page,
        'change',
        '<p id="selected" style="display:inline-block">Exact selected text</p><div style="height:2000px"></div>',
      );
      const target = page.frameLocator('#ask-page-fixture iframe').locator('#selected');
      await expect(target).toHaveText('Exact selected text');
      const action = page.getByTestId('selection-ask');
      const select = async () => {
        const box = (await target.boundingBox())!;
        await page.mouse.move(box.x + 1, box.y + box.height / 2);
        await page.mouse.down();
        await page.mouse.move(box.x + box.width - 1, box.y + box.height / 2, { steps: 8 });
        return box;
      };
      await select();
      await page.mouse.up();
      await expect(action).toBeVisible();
      const renderId = await page
        .locator('#ask-page-fixture iframe')
        .getAttribute('data-render-id');
      if (ending === 'Escape') {
        await page.keyboard.press('Escape');
      } else if (ending === 'empty click') {
        await page
          .frameLocator('#ask-page-fixture iframe')
          .locator('body')
          .click({ position: { x: 300, y: 150 } });
      } else if (ending === 'scroll away') {
        await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
      } else if (ending === 'source update') {
        await run(page, 'change', '<p id="selected" style="display:none">Exact selected text</p>');
        await expect(target).toBeHidden();
        await expect(page.locator('#ask-page-fixture iframe')).toHaveAttribute(
          'data-render-id',
          renderId!,
        );
      } else {
        if (ending === 'keyboard blur') {
          await page.keyboard.down('Shift');
          await page.keyboard.down('ArrowLeft');
          await page.locator('.tmt-ui-topbar:visible').getByRole('button').first().focus();
          await page.keyboard.up('ArrowLeft');
          await page.keyboard.up('Shift');
        } else await select();
        if (ending === 'release outside') {
          await page.mouse.move(4, 4, { steps: 4 });
          await page.mouse.up();
        } else {
          await page.locator('.tmt-ui-topbar:visible').getByRole('button').first().focus();
          await page.mouse.up();
        }
        // Simulate the page clearing its selection after the gesture lost its iframe endpoint.
        await target.evaluate((node) => node.ownerDocument.getSelection()?.removeAllRanges());
      }
      await expect(action).toBeHidden();
      // A later completed selection must still publish, without select-and-cancel recovery.
      if (ending !== 'source update' && ending !== 'scroll away') {
        await target.evaluate((node) => {
          const range = node.ownerDocument.createRange();
          range.selectNodeContents(node);
          node.ownerDocument.getSelection()?.removeAllRanges();
          node.ownerDocument.getSelection()?.addRange(range);
        });
        await expect(action).toBeVisible();
      }
      expect((await run(page, 'proof')).sends).toEqual([]);
    });
});

for (const width of [1440, 390])
  for (const colorScheme of ['light', 'dark'] as const)
    test(`block ticket links preview in a drawer at ${width} ${colorScheme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme });
      await page
        .context()
        .route('https://github.com/**', (route) => route.fulfill({ body: 'GitHub fixture' }));
      await servePageRuntime(page);
      await page.goto(fixturePage);
      await run(page, 'mount', {
        structured: true,
        ticketReferences: 'owner',
        attachments: true,
        projects: { names: ['Colab'], current: ['Colab'] },
      });
      const stage = page.locator('.structured-page-stage');
      const github = stage.getByRole('link', { name: '#6745', exact: true });
      const colab = stage.getByRole('link', { name: 'W-182', exact: true });
      const initial = page.url();
      await expect(stage.getByRole('link', { name: '#9000' })).toHaveCount(0);
      await github.focus();
      await page.keyboard.press('Enter');
      const ticket = page.getByRole('dialog', { name: '#6745' });
      await expect(ticket.getByText('tmt-ninja/tmt')).toBeVisible();
      if (captureForReview)
        await page.screenshot({
          path: capturePath(`ticket-github-${width}-${colorScheme}.png`),
          animations: 'disabled',
        });
      expect(page.url()).toBe(initial);
      const [popup] = await Promise.all([
        page.waitForEvent('popup'),
        ticket.getByRole('button', { name: 'Open on GitHub' }).click(),
      ]);
      await expect(popup).toHaveURL('https://github.com/tmt-ninja/tmt/issues/6745');
      await popup.close();
      await page.keyboard.press('Escape');
      await expect(ticket).toHaveCount(0);
      await expect(github).toBeFocused();

      for (const link of [colab, stage.getByRole('link', { name: 'Colab page', exact: true })]) {
        await link.click();
        const title = link === colab ? 'W-182 · Release checklist' : 'Release checklist';
        const drawer = page.getByRole('dialog', { name: title, exact: true });
        const blocks = drawer.locator('.colab-ticket-blocks');
        await expect(blocks.getByText('Overview')).toBeInViewport();
        await expect(blocks.getByText('Verify the rollout.')).toBeInViewport();
        await expect(blocks.locator('.structured-topic-chip')).toHaveText('T-0000');
        await expect(blocks.locator('.structured-topic-surface')).toBeVisible();
        await expect(blocks.locator('.structured-section-count')).toHaveText('1/1');
        const todo = blocks.getByRole('checkbox', { name: 'Check all regions' });
        await expect(todo).toHaveJSProperty('readOnly', true);
        await expect(todo).toBeChecked();
        await todo.click();
        await expect(todo).toBeChecked();
        await blocks.getByText('Verify the rollout.').click();
        await expect(
          blocks.locator('[contenteditable=true], [data-slot="block-handle"]'),
        ).toHaveCount(0);
        const mockup = blocks.locator('.tmt-block-mockup-frame iframe');
        await expect(mockup).toHaveAttribute('sandbox', 'allow-scripts');
        await expect(mockup.contentFrame().getByText('Deployment')).toBeVisible();
        await expect(mockup.contentFrame().locator('html')).toHaveAttribute(
          'data-colab-scheme',
          colorScheme,
        );
        const image = blocks.getByRole('img', { name: 'Rollout by region' });
        await expect(image).toHaveJSProperty('naturalWidth', 600);
        const surface = await drawer.evaluate(
          (element) => getComputedStyle(element).backgroundColor,
        );
        await expect(blocks).toHaveCSS('background-color', surface);
        expect(await drawer.evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(
          true,
        );
        expect(
          await drawer.evaluate(
            (element) => getComputedStyle(element, '::backdrop').backdropFilter,
          ),
        ).toBe('none');
        if (link === colab && captureForReview)
          await page.screenshot({
            path: capturePath(`ticket-colab-${width}-${colorScheme}.png`),
            animations: 'disabled',
          });
        expect(page.url()).toBe(initial);
        expect(await drawer.boundingBox()).toMatchObject(
          width === 390 ? { x: 0, width: 390, height: 594 } : { width: 430 },
        );
        await drawer.getByRole('button', { name: `Close ${title}`, exact: true }).click();
        await expect(drawer).toHaveCount(0);
        await expect(link).toBeFocused();
      }

      await stage.getByText('Ignore', { exact: false }).click();
      const editor = stage.locator('[contenteditable=true]');
      await expect(editor).toBeFocused();
      const editingTicket = editor.getByText('#6745', { exact: true });
      await editingTicket.hover();
      await expect(editingTicket).toHaveAttribute('title', '⌘/Ctrl-click to open in a new tab');
      await editingTicket.click();
      await expect(editor).toBeFocused();
      await expect(page.getByRole('dialog')).toHaveCount(0);
      const [editorPopup] = await Promise.all([
        page.waitForEvent('popup'),
        editingTicket.click({ modifiers: ['ControlOrMeta'] }),
      ]);
      await expect(editorPopup).toHaveURL('https://github.com/tmt-ninja/tmt/issues/6745');
      await editorPopup.close();
      await expect(editor).toContainText('#6745');
      const { actions } = await run(page, 'proof');
      expect(actions).not.toContain('ticket fixture block write');
      expect(actions.filter((action: string) => action === 'close ticket')).toHaveLength(2);
      await run(page, 'navigateTicket');
      const topic = stage.locator('.structured-topic-chip');
      await expect(topic.locator('.tmt-ui-chip-label')).toHaveText('T-0000');
      await expect(
        topic.getByRole('button', { name: 'Copy reference for T-0000', exact: true }),
      ).toBeVisible();
      await expect(
        stage.frameLocator('.tmt-block-mockup-frame iframe').getByText('Deployment'),
      ).toBeVisible();
      await expect(stage.getByRole('img', { name: 'Rollout by region' })).toHaveJSProperty(
        'naturalWidth',
        600,
      );
      if (captureForReview)
        await page.screenshot({
          path: capturePath(`ticket-route-${width}-${colorScheme}.png`),
          animations: 'disabled',
        });
    });

for (const width of [1440, 390])
  for (const colorScheme of ['light', 'dark'] as const)
    test(`HTML ticket preview preserves the page frame at ${width} ${colorScheme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme });
      await page.goto(fixturePage);
      await run(page, 'mount', {
        structured: true,
        ticketReferences: 'owner',
        ticketHtml: true,
        projects: { names: ['Colab'], current: ['Colab'] },
      });
      await page
        .locator('.structured-page-stage')
        .getByRole('link', { name: 'W-182', exact: true })
        .click();
      const drawer = page.getByRole('dialog', { name: 'W-182 · Release checklist', exact: true });
      const frame = drawer.frameLocator('iframe');
      await expect(drawer.locator('iframe')).toHaveAttribute('sandbox', 'allow-scripts');
      await expect(frame.getByText('Verify the rollout.')).toBeInViewport();
      await expect(frame.locator('article')).toHaveCSS('border-left-width', '4px');
      if (captureForReview)
        await page.screenshot({
          path: capturePath(`ticket-html-${width}-${colorScheme}.png`),
          animations: 'disabled',
        });
      await page.keyboard.press('Escape');
      await expect(drawer).toHaveCount(0);
      await run(page, 'navigateTicket');
      const article = page.frameLocator('iframe').locator('article');
      await expect(article).toHaveCSS('border-left-width', '4px');
      await expect(article.getByText('Verify the rollout.')).toBeInViewport();
      // Layout can be available before the frame has painted its first content.
      await article.evaluate(async (node) => {
        await node.ownerDocument.fonts.ready;
        await new Promise<void>((done) =>
          requestAnimationFrame(() => requestAnimationFrame(() => done())),
        );
      });
      if (captureForReview)
        await page.screenshot({
          path: capturePath(`ticket-html-route-${width}-${colorScheme}.png`),
          animations: 'disabled',
        });
    });

for (const width of [1440, 390])
  for (const colorScheme of ['light', 'dark'] as const)
    test(`a non-owner block view does not get ticket autolinks at ${width} ${colorScheme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme });
      await page.goto(fixturePage);
      await run(page, 'mount', { structured: true, ticketReferences: 'reader' });
      const stage = page.locator('.structured-page-stage');
      await expect(stage).toContainText('#6745');
      await expect(stage.getByRole('link', { name: '#6745' })).toHaveCount(0);
      await expect(stage.getByRole('link', { name: 'W-182' })).toHaveCount(0);
      if (captureForReview)
        await page.screenshot({
          path: capturePath(`ticket-reader-${width}-${colorScheme}.png`),
          animations: 'disabled',
        });
    });

test('Resources asks the page agent through one Chat send (#7322)', async ({ page }) => {
  await page.goto(fixturePage);
  await run(page, 'mount', {
    structuredOutline: true,
    structuredKind: 'diagram',
    creator: true,
    presentation: ['Board agent'],
  });
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
  await (await toolAction(page, /^Resources\b/)).click();
  await expect(moreAction(page)).toHaveAttribute('aria-expanded', 'false');
  expect((await run(page, 'proof')).sends).toEqual([]);
  const panel = page.getByRole('complementary', { name: 'Resources', exact: true });
  const send = panel.getByRole('button', { name: 'Ask agent to update', exact: true });
  await expect(send).toBeEnabled();
  await send.click();
  await expect(page.getByTestId('chat-panel')).toBeVisible();
  await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(1);
  const [sent] = (await run(page, 'proof')).sends;
  expect(sent.agentId).toBe(destination().agent);
  expect(sent.message).toContain(
    'Update titles and statuses with `tmt page resource update` when you can verify them.',
  );
  expect(sent.message).toContain(
    "Review this page's Resources using the `tmt page resource` commands.",
  );
});

test('Resources preserves conversation drafts and the To-dos view at each width and theme', async ({
  page,
}) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const [width, theme] of [
    [1440, 'light'],
    [1440, 'dark'],
    [390, 'light'],
    [390, 'dark'],
  ] as const) {
    await test.step(`${width} ${theme}`, async () => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await load(page);
      await run(page, 'mount', { structuredOutline: true, creator: true });
      await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
      await run(page, 'seedThread', 'An existing discussion');
      const rail = page.locator('.tmt-side-rail');
      const chat = rail.getByRole('button', { name: /^Chat/ });
      const resourcePanel = page.getByRole('complementary', { name: 'Resources', exact: true });
      await expect(rail.getByRole('button', { name: 'Selection mode', exact: true })).toHaveCount(
        0,
      );
      if (process.env.COLAB_CAPTURE_DIR)
        await page.screenshot({ path: capturePath(`resources-block-rail-${width}-${theme}.png`) });
      await chat.click();
      const chatInput = page.getByTestId('chat-panel').getByRole('combobox', { name: 'Message' });
      await chatInput.fill('Keep this Chat draft');
      if (width === 390) {
        const sheet = (await page
          .getByRole('complementary', { name: 'Page panel', exact: true })
          .boundingBox())!;
        await expect(rail).toBeHidden();
        expect(sheet).toMatchObject({ x: 0, y: 0, width, height: page.viewportSize()!.height });
        if (process.env.COLAB_CAPTURE_DIR)
          await page.screenshot({ path: capturePath(`resources-switch-chat-390-${theme}.png`) });
      }
      if (width === 390) await commentsClose(page, 'empty').click();
      await (await toolAction(page, /^Resources\b/)).click();
      await expect(resourcePanel).toBeVisible();
      if (process.env.COLAB_CAPTURE_DIR)
        await page.screenshot({ path: capturePath(`resources-block-open-${width}-${theme}.png`) });
      await expect(chatInput).toBeHidden();
      await chat.click();
      await expect(chatInput).toHaveText('Keep this Chat draft');
      if (width === 390) await commentsClose(page, 'empty').click();
      await (await commentsAction(page)).click();
      await openCard(page);
      const commentInput = page
        .getByTestId('comments-panel')
        .getByRole('combobox', { name: 'Message' });
      await commentInput.fill('Keep this Comments draft');
      const more = moreAction(page);
      if (width === 390) {
        await expect(page.locator('.page-more-sticky')).toBeVisible();
        await expect.poll(() => more.evaluate(receivesCenterHit)).toBe(true);
        await page.screenshot({ path: capturePath(`resources-switch-comments-390-${theme}.png`) });
      }
      await (await toolAction(page, /^Resources\b/)).click();
      await expect(resourcePanel).toBeVisible();
      await expect(commentInput).toBeHidden();
      await expect.poll(() => more.evaluate(receivesCenterHit)).toBe(true);
      await (await commentsAction(page)).click();
      await expect(commentInput).toHaveText('Keep this Comments draft');
      await (await toolAction(page, /^To-dos\b/)).click();
      const todoTab = page.getByRole('tabpanel', { name: 'To-dos', exact: true });
      await expect(todoTab).toBeVisible();
      const todoView = await todoTab.elementHandle();
      await (await toolAction(page, /^Resources\b/)).click();
      await expect(resourcePanel).toBeVisible();
      await (await toolAction(page, /^To-dos\b/)).click();
      await expect(todoTab).toBeVisible();
      expect(await todoTab.evaluate((node, prior) => node === prior, todoView)).toBe(true);
      await (await toolAction(page, /^Resources\b/)).click();
      await resourcePanel.getByRole('button', { name: text.resources.close, exact: true }).click();
      await expect(resourcePanel).toBeHidden();
      await expect(more).toBeFocused();
      expect((await run(page, 'proof')).sends).toEqual([]);
    });
  }
});

test('Tidy to-dos only opens the To-dos tab; its Send waits while the creator agent works (#7157)', async ({
  page,
}) => {
  await page.clock.install();
  await page.goto(fixturePage);
  await run(page, 'mount', {
    structuredOutline: true,
    structuredKind: 'diagram',
    creator: true,
    presentation: ['Board agent'],
  });
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
  await run(page, 'setOwnerActivity', 'idle');
  // The owner read runs at the Ask observation's floor while the page is visible.
  await page.clock.runFor(60_000);
  const pill = page.locator('.tmt-ui-topbar:visible .tmt-ui-shell-open');
  await expect(pill).toHaveAccessibleName(/ · Board agent is idle$/);
  const agentMark = pill.locator('.tmt-ui-shell-open-state');
  // Ben (#7157, #9242): one mark, a spinner only while the agent works; no word.
  await expect(agentMark).toHaveCount(1);
  await expect(agentMark).toHaveAttribute('title', 'Board agent is idle');
  await expect(agentMark.locator('.tmt-ui-busy-mark')).toBeHidden();
  // Only the spoken phrase carries words.
  expect(
    await agentMark.evaluate((mark) =>
      [...mark.children]
        .filter((part) => !part.classList.contains('tmt-ui-visually-hidden'))
        .map((part) => part.textContent)
        .join(''),
    ),
  ).toBe('');
  const panel = page.locator('.tmt-side-panel[aria-label="Page panel"]');
  const overview = panel.getByRole('region', { name: 'Overview', exact: true });
  // Opening and closing To-dos through More never sends a message.
  for (let press = 0; press < 3; press += 1) {
    await (await toolAction(page, /^To-dos\b/)).click();
    await expect(panel).toBeVisible();
    await expect(panel.getByRole('tab', { name: 'To-dos', exact: true })).toHaveAttribute(
      'aria-selected',
      'true',
    );
    await (await toolAction(page, /^To-dos\b/)).click();
    await expect(panel).toBeHidden();
  }
  expect((await run(page, 'proof')).sends).toEqual([]);
  await (await toolAction(page, /^To-dos\b/)).click();
  // Each to-do once, under its nearest heading, with the heading's count.
  await expect(overview.getByRole('listitem')).toHaveText([
    'Done: Write the outline',
    'Review the outline',
  ]);
  // Each heading's progress is the page heading's own (one count), and a subsection is nested.
  for (const name of ['Overview', 'Details', 'Decisions']) {
    const onPage = page
      .locator('.structured-section-heading')
      .filter({ hasText: name })
      .locator('.structured-section-count');
    await expect(onPage).toHaveCount(1);
    await expect(panel.getByRole('region', { name, exact: true }).getByRole('heading')).toHaveText(
      `${name}${await onPage.textContent()}`,
    );
  }
  await expect(overview.getByRole('heading')).toHaveText('Overview3/4');
  await expect(panel.getByRole('region', { name: 'Details', exact: true })).toHaveAttribute(
    'data-level',
    '3',
  );
  await expect(
    panel.getByRole('region', { name: 'Details', exact: true }).getByRole('listitem'),
  ).toHaveText(['Done: List the details', 'Done: Check the details']);
  await expect(
    panel.getByRole('region', { name: 'Decisions', exact: true }).getByRole('listitem'),
  ).toHaveText(['Decide the release']);
  const send = panel.getByRole('button', { name: /^Send to / });
  await expect(send).toBeEnabled();

  // While the creator's agent works, Send waits with its reason, and the pill says so.
  await run(page, 'setOwnerActivity', 'working');
  await page.clock.runFor(60_000);
  await expect(send).toBeDisabled();
  await expect(send).toHaveAccessibleDescription(/is working on a request/);
  await expect(pill).toHaveAccessibleName(/ · Board agent is working$/);
  await expect(agentMark).toHaveAttribute('title', 'Board agent is working');
  // The spinner, and its own still frame under reduced motion (this suite's default), never a dot.
  for (const reducedMotion of ['reduce', 'no-preference'] as const) {
    await page.emulateMedia({ reducedMotion });
    const working = agentMark.locator('.tmt-ui-busy-mark');
    await expect(working).toBeVisible();
    await expect(working).toHaveCSS('width', '13px');
    await expect(working).toHaveCSS('height', '13px');
    expect(
      await working.evaluate(
        (mark) => getComputedStyle(mark).maskImage.match(/linear-gradient/g)?.length,
      ),
    ).toBe(24);
    await expect(agentMark.locator('.tmt-ui-shell-open-dot')).toBeHidden();
  }
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await send.dispatchEvent('click');
  expect((await run(page, 'proof')).sends).toEqual([]);
  // The same busy state holds back a diagram's Tell, with the same reason (#7040).
  const tell = page.locator('.structured-diagram').getByRole('button', { name: /^Tell / });
  await expect(tell).toBeVisible({ timeout: 30_000 });
  await expect(tell).toBeDisabled();
  await expect(tell).toHaveAccessibleDescription(/is working on a request/);
  if (captureForReview)
    await page.screenshot({ path: capturePath('tidy-busy-1440.png'), animations: 'disabled' });

  // Remote's unknown and ended states hold nothing back, and are spoken only.
  for (const [state, phrase] of [
    ['unknown', 'is in an unknown state'],
    ['ended', 'is offline'],
  ] as const) {
    await run(page, 'setOwnerActivity', state);
    await page.clock.runFor(60_000);
    await expect(pill).toHaveAccessibleName(new RegExp(` · Board agent ${phrase}$`));
    await expect(agentMark.locator('.tmt-ui-busy-mark')).toBeHidden();
    await expect(send).toBeEnabled();
    await expect(tell).toBeEnabled();
  }
  // No activity on the row holds nothing back and says nothing.
  await run(page, 'setOwnerActivity', null);
  await page.clock.runFor(60_000);
  await expect(send).toBeEnabled();
  await expect(tell).toBeEnabled();
  await expect(pill).not.toHaveAccessibleName(/Board agent/);
  await run(page, 'setOwnerActivity', 'idle');
  await page.clock.runFor(60_000);
  await expect(send).toBeEnabled();
  await send.click();
  await expect(page.getByTestId('chat-panel')).toBeVisible();
  await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(1);
  expect((await run(page, 'proof')).sends[0].message).toContain("Tidy this page's checklists");
  // Archiving withdraws the To-dos tab, and the panel showing it closes with it.
  await (await toolAction(page, /^To-dos\b/)).click();
  await expect(panel.getByRole('tab', { name: 'To-dos', exact: true })).toHaveAttribute(
    'aria-selected',
    'true',
  );
  await run(page, 'archive');
  await expect(page.getByRole('complementary', { name: 'Page panel', exact: true })).toHaveCount(0);
  await moreAction(page).click();
  await expect(page.getByRole('menuitem', { name: /^To-dos\b/ })).toHaveCount(0);
  await page.keyboard.press('Escape');
});

for (const width of [1440, 390])
  test(`a long unbroken to-do wraps in the To-dos tab and leaves the others whole at ${width} (#8682)`, async ({
    page,
  }) => {
    const texts = [
      'Short to-do',
      'Check that this sentence wraps inside the panel. '.repeat(5).trim(),
      `https://example.com/${'a'.repeat(160)}`,
    ];
    await page.setViewportSize({ width, height: 844 });
    await page.goto(fixturePage);
    await run(page, 'mount', { structuredOutline: true, creator: true, todoTexts: texts });
    await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
    await (await toolAction(page, /^To-dos\b/)).click();
    const tab = page.getByRole('tabpanel', { name: 'To-dos', exact: true });
    for (const text of texts) {
      const item = tab.getByRole('listitem').filter({ hasText: text });
      await expect(item).toHaveCount(1);
      const past = await item.evaluate((node) => {
        const words = document.createRange();
        words.selectNodeContents(node);
        const panel = node.closest('[role="tabpanel"]')!.getBoundingClientRect();
        return words.getBoundingClientRect().right - panel.right;
      });
      expect(past, `${width}: ${text.slice(0, 30)}`).toBeLessThanOrEqual(0);
    }
    const sideways = await tab.evaluate((node) => {
      let most = 0;
      for (let at = node; !at.matches('.tmt-side-panel'); at = at.parentElement!)
        most = Math.max(most, at.scrollWidth - at.clientWidth);
      return most;
    });
    expect(sideways, `${width}: sideways scroll`).toBeLessThanOrEqual(0);
  });

test('the To-dos tab of a page without to-dos shows its empty state and still sends (#7157)', async ({
  page,
}) => {
  await page.goto(fixturePage);
  await run(page, 'mount', { structured: true, creator: true });
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
  await (await toolAction(page, /^To-dos\b/)).click();
  const panel = page.locator('.tmt-side-panel[aria-label="Page panel"]');
  const empty = panel.getByTestId('tidy-empty');
  await expect(empty).toBeVisible();
  await expect(empty).toContainText('No to-dos on this page');
  await expect(empty).toContainText("Send asks the page's agent to tidy the page.");
  await expect(panel.getByRole('listitem')).toHaveCount(0);
  // Ben (#7157): nothing listed still lets the page's agent tidy the whole page.
  const send = panel.getByRole('button', { name: /^Send to / });
  await expect(send).toBeEnabled();
  await send.click();
  await expect(page.getByTestId('chat-panel')).toBeVisible();
  await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(1);
  expect((await run(page, 'proof')).sends[0].message).toContain("Tidy this page's checklists");
});

// Exact-head visual review evidence for #7157: the To-dos tab idle, busy and empty, and the pill's
// owner mark, at both widths and themes. Captures only run with COLAB_TIDY_CAPTURES set.
for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`Tidy to-dos captures ${width} ${theme} (#7157)`, async ({ page }) => {
      test.skip(
        !process.env.COLAB_TIDY_CAPTURES && !loadingCaptures,
        'Set COLAB_TIDY_CAPTURES for the visual review.',
      );
      const shot = (name: string) => {
        const file = `7157-${name}-${width}-${theme}.png`;
        return loadingCaptures ? `${loadingCaptures}/${file}` : capturePath(file);
      };
      await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
      await page.addInitScript((value) => localStorage.setItem('tmt-ui-theme', value), theme);
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      await page.clock.install();
      await page.goto(fixturePage);
      await run(page, 'mount', {
        structuredOutline: true,
        creator: true,
        presentation: ['Board agent'],
      });
      await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
      // The theme took before load: a dark capture has a dark page behind it.
      const darkBody = await page.evaluate(() => {
        const [r, g, b] = getComputedStyle(document.body)
          .backgroundColor.match(/\d+/g)!
          .map(Number);
        return r! + g! + b! < 300;
      });
      expect(darkBody).toBe(theme === 'dark');
      const pill = page.locator('.tmt-ui-topbar:visible .tmt-ui-shell-open');
      const mark = pill.locator('.tmt-ui-shell-open-state');
      await run(page, 'setOwnerActivity', 'idle');
      await page.clock.runFor(60_000);
      await expect(mark).toHaveAttribute('title', 'Board agent is idle');
      await pill.screenshot({ path: shot('pill-idle'), animations: 'disabled' });
      await (await toolAction(page, /^To-dos\b/)).click();
      const panel = page.locator('.tmt-side-panel[aria-label="Page panel"]');
      await expect(panel.getByRole('region', { name: 'Overview', exact: true })).toBeVisible();
      await page.screenshot({ path: shot('panel-idle'), animations: 'disabled' });
      await run(page, 'setOwnerActivity', 'working');
      await page.clock.runFor(60_000);
      await expect(panel.getByRole('button', { name: /^Send to / })).toBeDisabled();
      await expect(mark).toHaveAttribute('title', 'Board agent is working');
      await pill.screenshot({ path: shot('pill-working-reduced'), animations: 'disabled' });
      await page.screenshot({ path: shot('panel-busy'), animations: 'disabled' });
      // The spinner itself, mid-turn: motion allowed for this one capture.
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'no-preference' });
      await expect(mark.locator('.tmt-ui-busy-mark')).toBeVisible();
      await pill.screenshot({ path: shot('pill-working'), animations: 'allow' });
      await captureTurn(mark.locator('.tmt-ui-busy-mark'), `pill-${width}-${theme}`);
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      for (const [state, words] of [
        ['unknown', 'is in an unknown state'],
        ['ended', 'is offline'],
      ] as const) {
        await run(page, 'setOwnerActivity', state);
        await page.clock.runFor(60_000);
        await expect(mark).toHaveAttribute('title', `Board agent ${words}`);
        await pill.screenshot({ path: shot(`pill-${state}`), animations: 'disabled' });
      }
      await run(page, 'mount', { structured: true, creator: true });
      await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
      // A new page opens with To-dos closed. Only Chat carries over.
      await expect(panel).toBeHidden();
      await (await toolAction(page, /^To-dos\b/)).click();
      await expect(panel.getByTestId('tidy-empty')).toBeVisible();
      await page.screenshot({ path: shot('panel-empty'), animations: 'disabled' });
    });
