import { expect, test, type Locator, type Page } from '@playwright/test';
import { receivesCenterHit } from '../test/layer-order.js';
import { commentsClose, commentsRegion } from '../test/comments-region.js';
import {
  chatAction,
  commentsAction,
  commentsStatus,
  moreAction,
  pageAction,
  showResolvedOn,
  selectDiscussion,
} from '../test/page-actions.js';
import { capturePath } from './captures.js';
import { PNG, attach, send } from '../test/attachment-page.js';

const fixture = '/test/reply-notifications-browser.ts';
const run = (page: Page, method: string, argument?: unknown) =>
  page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
async function mount(page: Page) {
  // One app owner: hiding the preview app would leave its portalled live region mounted.
  await page.goto('/test/reply-notifications.html');
  await run(page, 'mount');
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
  await expect(page.frameLocator('#ask-page-fixture iframe').locator('#selected')).toHaveText(
    'Exact selected text',
  );
}
const cards = (page: Page) => page.locator('.tmt-ui-notification');
const live = (page: Page) => page.locator('.tmt-ui-notification-status');
async function open(page: Page, name: string) {
  await (await pageAction(page.locator('#ask-page-fixture'), name)).click();
}
async function close(page: Page, name: string) {
  // Chat and Comments are tabs of one side panel with one Close (#7026).
  if (name === 'Chat' || name === 'Comments') await commentsClose(page, 'discussion').click();
  else await page.getByRole('button', { name: `Close ${name}`, exact: true }).click();
}
async function revealVisible(history: Locator, record: Locator) {
  const bounds = await history.boundingBox();
  const target = await record.boundingBox();
  expect(bounds).not.toBeNull();
  expect(target).not.toBeNull();
  expect(target!.y).toBeGreaterThanOrEqual(bounds!.y - 1);
  expect(target!.y).toBeLessThan(bounds!.y + bounds!.height);
}

test('own replies notify once; foreign conversations and re-delivery do not notify or dispatch', async ({
  page,
}) => {
  await mount(page);
  await run(page, 'arrive', { destination: 'Chat', foreign: true });
  await expect(cards(page)).toHaveCount(0);
  await run(page, 'arrive', {
    destination: 'Chat',
    body: 'Exact admitted Chat reply\nSecond line',
  });
  await expect(cards(page)).toHaveCount(1);
  await expect(cards(page)).toContainText('Exact admitted Chat reply');
  await expect(cards(page)).not.toContainText('Second line');
  await run(page, 'repeat');
  await expect(cards(page)).toHaveCount(1);
  await cards(page).getByRole('button', { name: 'Dismiss Chat reply' }).click();
  await run(page, 'repeat');
  await expect(cards(page)).toHaveCount(0);
  await run(page, 'foreignConversation');
  await run(page, 'arrive', { destination: 'Thread', human: true, foreign: true });
  await expect(cards(page)).toHaveCount(0);
  const proof = await run(page, 'proof');
  expect(proof.sends).toEqual([]);
});

test('a full reply queue leaves all five page tools reachable on a short phone', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 420 });
  await mount(page);
  for (const destination of ['Chat', 'Thread', 'Chat', 'Thread', 'Chat'])
    await run(page, 'arrive', { destination });
  await expect(cards(page)).toHaveCount(3);
  await expect(page.locator('.tmt-ui-notification-waiting')).toHaveText('2 more waiting');
  const queue = page.locator('.tmt-ui-notifications');
  const bounds = (await queue.boundingBox())!;
  const more = (await moreAction(page).boundingBox())!;
  const chat = (await chatAction(page).boundingBox())!;
  expect(bounds.y).toBeGreaterThanOrEqual(more.y + more.height);
  expect(bounds.y + bounds.height).toBeLessThanOrEqual(chat.y);
  await page.screenshot({ path: capturePath('replies-short-phone.png') });
  const last = cards(page).last().getByRole('button', { name: 'Open Chat' });
  await last.scrollIntoViewIfNeeded();
  await expect(last).toBeInViewport({ ratio: 1 });
  expect(await last.evaluate(receivesCenterHit)).toBe(true);
  for (const tool of [chatAction(page), moreAction(page)]) {
    await expect(tool).toBeVisible();
    expect(await tool.evaluate(receivesCenterHit)).toBe(true);
  }
  await expect(cards(page)).toHaveCount(3);
  const comments = await commentsAction(page);
  for (const item of [
    comments,
    page.getByRole('menuitemcheckbox', { name: 'Selection mode' }),
    page.getByRole('menuitem', { name: /^Resources/ }),
  ]) {
    await expect(item).toBeVisible();
    await expect.poll(() => item.evaluate(receivesCenterHit)).toBe(true);
  }
  await comments.click();
  await expect(page.getByRole('tab', { name: 'Comments', selected: true })).toBeVisible();
});

test('reply cards render inline Markdown at symmetric phone insets', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 900 });
  await mount(page);
  await run(page, 'arrive', {
    destination: 'Chat',
    body: '**Ready** to *review* `review_ready` and [read](https://example.com).\nSecond line',
  });
  await run(page, 'arrive', {
    destination: 'Thread',
    human: true,
    body: '**Thread** with *context* and `status`.\nHidden detail',
  });
  const chat = page.getByRole('article', { name: 'Chat reply', exact: true });
  const thread = page.getByRole('article', { name: 'Thread reply', exact: true });
  const chatPreview = chat.locator('.tmt-ui-notification-line');
  const threadPreview = thread.locator('.tmt-ui-notification-line');
  await expect(chatPreview.locator('strong')).toHaveText('Ready');
  await expect(chatPreview.locator('em')).toHaveText('review');
  await expect(chatPreview.locator('code')).toHaveText('review_ready');
  await expect(threadPreview.locator('strong')).toHaveText('Thread');
  await expect(threadPreview.locator('em')).toHaveText('context');
  await expect(threadPreview.locator('code')).toHaveText('status');
  await expect(chatPreview).toHaveText(
    'Ready to review review_ready and read (https://example.com).',
  );
  await expect(threadPreview).toHaveText('Thread with context and status.');
  await expect(chatPreview.getByRole('link')).toHaveCount(0);
  for (const card of [chat, thread]) {
    const box = (await card.boundingBox())!;
    expect(box.x).toBe(15);
    expect(box.x + box.width).toBe(375);
  }
});

test('Chat activation opens Chat and reveals the exact reply rather than the latest turn', async ({
  page,
}) => {
  await mount(page);
  await run(page, 'history', 'Chat');
  await run(page, 'arrive', { destination: 'Chat', body: 'The exact notification target' });
  await expect(cards(page)).toHaveCount(1);
  await cards(page).getByRole('button', { name: 'Open Chat', exact: true }).click();
  const chat = page.getByTestId('chat-panel');
  await expect(chat).toBeVisible();
  const target = chat
    .locator('[data-conversation-record]')
    .filter({ hasText: 'The exact notification target' });
  await expect(target).toBeVisible();
  await expect
    .poll(async () => {
      const a = await target.boundingBox();
      const b = await chat.locator('.conversation-messages').boundingBox();
      return !!a && !!b && a.y >= b.y - 1 && a.y < b.y + b.height;
    })
    .toBe(true);
  await revealVisible(chat.locator('.conversation-messages'), target);
  await expect(chat.locator('.conversation-messages')).toBeFocused();
  await close(page, 'Chat');
  await run(page, 'repeat');
  await expect(cards(page)).toHaveCount(0);
});

test('Thread activation opens the canonical Discussion view and quote without creating a conversation', async ({
  page,
}) => {
  await mount(page);
  await run(page, 'arrive', {
    destination: 'Thread',
    human: true,
    body: 'A participant replied at this quote',
  });
  await expect(cards(page)).toHaveCount(1);
  await expect(cards(page).locator('blockquote')).toHaveText('Exact selected text');
  await cards(page).getByRole('button', { name: 'Open Thread', exact: true }).click();
  const thread = page.getByTestId('comment-thread');
  await expect(thread).toBeVisible();
  await expect(thread).toHaveAttribute('data-layout', 'discussion');
  await expect(thread.locator('.thread-state').first()).toHaveAttribute(
    'title',
    'Exact selected text',
  );
  await expect(
    thread.getByTestId('comment-entry').filter({ hasText: 'A participant replied at this quote' }),
  ).toBeVisible();
  const proof = await run(page, 'proof');
  expect(proof.sends).toEqual([]);
  const snapshot = await run(page, 'snapshot');
  expect(snapshot.threads).toHaveLength(2);
});

for (const destination of ['Chat', 'Thread'] as const) {
  for (const removal of ['expiry', 'Escape', 'Open'] as const) {
    test(`${destination} ${removal} preserves the total and only opening the canonical thread clears Unseen`, async ({
      page,
    }) => {
      if (removal === 'expiry') await page.clock.install();
      // The news is in a resolved thread, which the Comments panel lists only with Show resolved on.
      await showResolvedOn(page);
      await mount(page);
      await run(page, 'secondThread');
      const discussion = commentsStatus(page);
      await expect(discussion).toHaveAccessibleName('Comments (2)');
      await run(page, 'agentResolves');
      await expect(discussion).toHaveAccessibleName('Comments (1) · New');
      if (removal === 'expiry') {
        await page.clock.pauseAt(await page.evaluate(() => new Date(Date.now() + 100)));
      }
      const openDestination = async () => {
        if (destination === 'Chat') await open(page, 'Chat');
        else {
          await open(page, 'Comments');
          await expect(commentsRegion(page)).toBeVisible();
          await selectDiscussion(page, 'Resolved by Atlas');
        }
      };
      const body = `Retained ${destination} reply after ${removal}`;
      await run(page, 'arrive', { destination, body });
      await expect(cards(page)).toHaveCount(1);
      await expect(cards(page)).toContainText(body);
      if (removal === 'expiry') {
        await page.mouse.move(0, 800);
        await page.clock.runFor(5999);
        await expect(cards(page)).toHaveCount(1);
        await page.clock.runFor(1);
      } else if (removal === 'Escape') {
        await cards(page)
          .getByRole('button', { name: `Open ${destination}`, exact: true })
          .focus();
        await page.keyboard.press('Escape');
      } else {
        await cards(page)
          .getByRole('button', { name: `Open ${destination}`, exact: true })
          .click();
      }
      await expect(cards(page)).toHaveCount(0);
      if (removal !== 'Open') {
        await expect(discussion).toHaveAccessibleName('Comments (1) · New');
        expect(await run(page, 'seenProof')).toBe(0);
        // The record remains available even after the transient card is gone.
        const snapshot = await run(page, 'snapshot');
        expect(snapshot.threads).toHaveLength(3);
        expect(snapshot.asks).toHaveLength(1);
        expect(snapshot.asks[0].reply).toBe(body);
        if (removal === 'expiry') await page.clock.resume();
        await openDestination();
      }
      const surface = page.getByTestId(destination === 'Chat' ? 'chat-panel' : 'comment-thread');
      await expect(surface).toBeVisible();
      await expect(surface.getByTestId('ask-reply')).toHaveText(body);
      await expect(discussion).toHaveAccessibleName(
        destination === 'Thread' ? 'Comments (1)' : 'Comments (1) · New',
      );
      const proof = await run(page, 'proof');
      expect(proof.sends).toEqual([]);
      expect(proof.actions).toEqual([]);
      expect(await run(page, 'discussionProof')).toHaveLength(3);
      await close(page, destination === 'Chat' ? 'Chat' : 'Comments');
      await run(page, 'repeat');
      await expect(cards(page)).toHaveCount(0);
      await expect(discussion).toHaveAccessibleName(
        destination === 'Thread' ? 'Comments (1)' : 'Comments (1) · New',
      );
      await openDestination();
      await expect(surface.getByTestId('ask-reply')).toHaveText(body);
      await expect(discussion).toHaveAccessibleName(
        destination === 'Thread' ? 'Comments (1)' : 'Comments (1) · New',
      );
      await expect(live(page)).toHaveText('');
    });
  }
}

test('an open Chat at the end suppresses the toast after closing; scrolled-away arrivals wait for its modal', async ({
  page,
}) => {
  await mount(page);
  await run(page, 'history', 'Chat');
  await open(page, 'Chat');
  const history = page.getByTestId('chat-panel').locator('.conversation-messages');
  await expect
    .poll(() => history.evaluate((node) => node.scrollHeight - node.clientHeight - node.scrollTop))
    .toBeLessThanOrEqual(1);
  await run(page, 'arrive', { destination: 'Chat', body: 'Already visible at the end' });
  await expect(page.getByTestId('chat-panel').getByTestId('ask-reply')).toHaveText(
    'Already visible at the end',
  );
  await close(page, 'Chat');
  await expect(cards(page)).toHaveCount(0);
  await open(page, 'Chat');
  // The outgoing turn exists before the reader leaves the end. Its final reply
  // must not be mistaken for a newly sent own turn that intentionally follows.
  const index = await run(page, 'arrive', { destination: 'Chat', pending: true });
  await expect(
    page.getByTestId('chat-panel').getByTestId('chat-agent-placeholder').getByRole('status'),
  ).toBeVisible();
  await history.evaluate(async (node) => {
    node.scrollTop = 100;
    await new Promise<void>((resolve) => requestAnimationFrame(() => resolve()));
  });
  await expect.poll(() => history.evaluate((node) => node.scrollTop)).toBe(100);
  await run(page, 'complete', { index, body: 'Not at the reader position' });
  await expect(live(page)).toHaveText('');
  await expect(
    page.getByTestId('chat-panel').getByRole('button', { name: 'New messages' }),
  ).toBeVisible();
  await close(page, 'Chat');
  await expect(cards(page)).toHaveCount(1);
  await expect(cards(page)).toContainText('Not at the reader position');
});

test('Chat New messages attention leads to a reply above the reader without changing the discussion total', async ({
  page,
}) => {
  await mount(page);
  await run(page, 'history', 'Chat');
  await open(page, 'Chat');
  const chat = page.getByTestId('chat-panel');
  const history = chat.locator('.conversation-messages');
  const index = await run(page, 'arrive', { destination: 'Chat', pending: true });
  await expect(chat.getByTestId('chat-agent-placeholder').getByRole('status')).toBeVisible();
  await history.evaluate(async (node) => {
    node.scrollTop = 100;
    await new Promise<void>((resolve) => requestAnimationFrame(() => resolve()));
  });
  await expect.poll(() => history.evaluate((node) => node.scrollTop)).toBe(100);
  // The reply comes in under the first turn, above what the reader has in view: their place is that
  // of the words they read, not of the scroll offset (#9369).
  const read = chat.getByTestId('comment-entry').filter({ hasText: 'Earlier turn 2.' });
  await expect(read).toBeInViewport();
  const place = () => read.evaluate((node) => node.getBoundingClientRect().top);
  const before = await place();
  await run(page, 'complete', { index, body: 'Retained reply beyond the reading position' });
  const attention = chat.getByRole('button', { name: 'New messages', exact: true });
  await expect(attention).toBeVisible();
  await expect(live(page)).toHaveText('');
  await expect(commentsStatus(page)).toHaveAccessibleName('Comments (1)');
  await run(page, 'repeat');
  await expect(attention).toBeVisible();
  await expect.poll(async () => Math.abs((await place()) - before)).toBeLessThanOrEqual(1);
  await attention.click();
  await expect(attention).toHaveCount(0);
  await expect(history).toBeFocused();
  await expect(chat.getByTestId('ask-reply')).toBeInViewport({ ratio: 0.99 });
  await expect(chat.getByTestId('ask-reply')).toHaveText(
    'Retained reply beyond the reading position',
  );
  await expect(commentsStatus(page)).toHaveAccessibleName('Comments (1)');
  expect(await run(page, 'seenProof')).toBe(0);
  expect((await run(page, 'proof')).sends).toEqual([]);
});

test('Menu and Manage suspension recheck withdrawn records before display and announcement', async ({
  page,
}) => {
  await mount(page);
  const header = page.locator('#ask-page-fixture .page-header-actions');
  await header.getByRole('button', { name: 'More', exact: true }).click();
  await run(page, 'arrive', { destination: 'Chat', body: 'Queued behind a Menu' });
  await expect(page.locator('.tmt-ui-notifications')).not.toBeVisible();
  await expect(live(page)).toHaveText('');
  await page.getByRole('menuitem', { name: 'Manage page', exact: true }).click();
  await expect(page.locator('.management-dialog')).toBeVisible();
  await run(page, 'arrive', { destination: 'Thread', body: 'Withdrawn while Manage is open' });
  await run(page, 'withdraw', 'Thread');
  await expect(live(page)).toHaveText('');
  await page
    .locator('.management-dialog')
    .getByRole('button', { name: /^Close / })
    .click();
  await expect(cards(page)).toHaveCount(1);
  await expect(cards(page)).toContainText('Queued behind a Menu');
  await expect(live(page)).not.toContainText('Withdrawn');
});

test('a nested attachment modal cannot resume while Chat remains open', async ({ page }) => {
  await mount(page);
  await open(page, 'Chat');
  const chat = page.getByTestId('chat-panel');
  await chat.getByRole('combobox', { name: 'Message', exact: true }).fill('Preview this image');
  await attach(page, [{ name: 'notification-preview.png', mimeType: 'image/png', buffer: PNG }]);
  await send(page).click();
  const image = chat.getByRole('button', { name: 'Preview notification-preview.png', exact: true });
  await expect(image).toBeVisible();
  await image.click();
  const viewer = page.locator('.tmt-block-image-viewer');
  await expect(viewer).toBeVisible();
  await run(page, 'arrive', { destination: 'Thread', body: 'Reply behind two modal owners' });
  await expect(live(page)).toHaveText('');
  await viewer.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(viewer).toHaveCount(0);
  await expect(chat).toBeVisible();
  await expect(page.locator('.tmt-ui-notifications')).not.toBeVisible();
  await expect(live(page)).toHaveText('');
  await close(page, 'Chat');
  await expect(cards(page)).toHaveCount(1);
  await expect(cards(page)).toContainText('Reply behind two modal owners');
});

test('typing focus and caret survive arrivals; hidden-document resume announces only new displayed replies', async ({
  page,
}) => {
  await mount(page);
  await run(page, 'arrive', { destination: 'Thread', body: 'Open this conversation' });
  await cards(page).getByRole('button', { name: 'Open Thread', exact: true }).click();
  const field = page
    .getByTestId('comment-thread')
    .getByRole('combobox', { name: 'Message', exact: true });
  await field.fill('Retained unsent draft');
  await field.press('ArrowLeft');
  const identity = await field.getAttribute('id');
  const caret = () =>
    field.evaluate(() => ({
      anchor: getSelection()?.anchorOffset,
      focus: getSelection()?.focusOffset,
    }));
  const selection = await caret();
  await page.evaluate(() => {
    const regions = [
      ...document.querySelectorAll('.tmt-ui-notification-status, .reply-announcement'),
    ];
    const events: { region: string; text: string }[] = [];
    Object.assign(window, { notificationAnnouncements: events, notificationHidden: true });
    for (const region of regions) {
      let previous = region.textContent ?? '';
      new MutationObserver(() => {
        const value = region.textContent ?? '';
        if (value && value !== previous) events.push({ region: region.className, text: value });
        previous = value;
      }).observe(region, { subtree: true, characterData: true, childList: true });
    }
    Object.defineProperty(document, 'hidden', {
      configurable: true,
      get: () => (window as unknown as { notificationHidden: boolean }).notificationHidden,
    });
    document.dispatchEvent(new Event('visibilitychange'));
  });
  await run(page, 'arrive', { destination: 'Chat', body: 'New reply during hidden document' });
  await expect(live(page)).toHaveText('');
  await expect(field).toBeFocused();
  await page.evaluate(() => {
    Object.assign(window, { notificationHidden: false });
    document.dispatchEvent(new Event('visibilitychange'));
  });
  // The open Discussion view also holds the queue after document visibility resumes.
  await expect(live(page)).toHaveText('');
  await expect(page.locator('.tmt-ui-notifications')).not.toBeVisible();
  await expect(field).toBeFocused();
  await expect(field).toHaveText('Retained unsent draft');
  expect(await field.getAttribute('id')).toBe(identity);
  expect(await caret()).toEqual(selection);
  await commentsClose(page, 'discussion').click();
  await expect(live(page)).toContainText('New reply during hidden document');
  await run(page, 'repeat');
  const events = await page.evaluate(
    () =>
      (window as unknown as { notificationAnnouncements: { region: string; text: string }[] })
        .notificationAnnouncements,
  );
  expect(events.filter((event) => event.text.includes('New reply during hidden document'))).toEqual(
    [{ region: 'tmt-ui-notification-status', text: 'Chat: New reply during hidden document\n' }],
  );
});

test('Answer and Chat share the sole polite queue and announce once after modal suspension', async ({
  page,
}) => {
  await page.goto('/test/reply-notifications.html');
  await run(page, 'mountBlocks');
  await expect(page.locator('.reply-announcement')).toHaveCount(0);
  await expect(live(page)).toHaveCount(1);
  await expect(live(page)).toHaveAttribute('aria-live', 'polite');
  await page.evaluate(() => {
    const events: string[] = [];
    Object.assign(window, { blockAnnouncements: events });
    new MutationObserver((changes) => {
      if (changes.length) {
        const value = document.querySelector('.tmt-ui-notification-status')?.textContent;
        if (value) events.push(value);
      }
    }).observe(document.querySelector('.tmt-ui-notification-status')!, {
      childList: true,
      characterData: true,
      subtree: true,
    });
  });
  await open(page, 'Agents');
  await run(page, 'arrive', { destination: 'Answer', body: 'Answer notification one' });
  await run(page, 'arrive', {
    destination: 'Chat',
    human: true,
    body: 'Chat notification two',
  });
  await expect(live(page)).toHaveText('');
  await close(page, 'Agent status');
  await expect(cards(page)).toHaveCount(2);
  await expect(live(page)).toContainText('Chat notification two');
  await run(page, 'repeat');
  const events = await page.evaluate(
    () => (window as unknown as { blockAnnouncements: string[] }).blockAnnouncements,
  );
  expect(events.filter((value) => value.includes('Answer notification one'))).toHaveLength(1);
  expect(events.filter((value) => value.includes('Chat notification two'))).toHaveLength(1);
  await test.info().attach('block-live-region-events.json', {
    body: JSON.stringify(events),
    contentType: 'application/json',
  });
});

for (const width of [1440, 390]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`persistent count and attention captures ${width} ${theme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.clock.install();
      await showResolvedOn(page);
      await mount(page);
      await run(page, 'secondThread');
      await run(page, 'agentResolves');
      const discussion = commentsStatus(page);
      await expect(discussion).toHaveAccessibleName('Comments (1) · New');
      await page.clock.pauseAt(await page.evaluate(() => new Date(Date.now() + 100)));
      for (const destination of ['Chat', 'Thread', 'Chat', 'Thread'] as const) {
        await run(page, 'arrive', { destination });
      }
      await expect(cards(page)).toHaveCount(3);
      await expect(page.locator('.tmt-ui-notification-waiting')).toHaveText('1 more waiting');
      for (const tool of [chatAction(page), moreAction(page)]) {
        expect(await tool.evaluate(receivesCenterHit)).toBe(true);
      }
      await page.screenshot({ path: capturePath(`counts-queue-${width}-${theme}.png`) });
      await cards(page).first().getByRole('button', { name: 'Open Chat', exact: true }).focus();
      await page.keyboard.press('Escape');
      await expect(cards(page)).toHaveCount(3);
      await expect(discussion).toHaveAccessibleName('Comments (1) · New');
      await page.screenshot({ path: capturePath(`counts-dismissed-${width}-${theme}.png`) });
      await page.mouse.move(0, 800);
      await page.clock.runFor(6000);
      await expect(cards(page)).toHaveCount(0);
      await expect(discussion).toHaveAccessibleName('Comments (1) · New');
      expect(await run(page, 'seenProof')).toBe(0);
      await page.screenshot({ path: capturePath(`counts-expired-${width}-${theme}.png`) });
      await page.clock.resume();
      await open(page, 'Comments');
      await selectDiscussion(page, 'Resolved by Atlas');
      await expect(page.getByTestId('comment-thread').getByTestId('ask-reply')).toHaveText([
        'Thread reply 201\nSecond reply line',
        'Thread reply 203\nSecond reply line',
      ]);
      await expect(discussion).toHaveAccessibleName('Comments (1)');
      await page.screenshot({ path: capturePath(`counts-thread-open-${width}-${theme}.png`) });
      await close(page, 'Comments');
      await open(page, 'Chat');
      await expect(page.getByTestId('chat-panel').getByTestId('ask-reply')).toHaveText([
        'Chat reply 200\nSecond reply line',
        'Chat reply 202\nSecond reply line',
      ]);
      await expect(discussion).toHaveAccessibleName('Comments (1)');
      await expect(live(page)).toHaveText('');
      await page.screenshot({ path: capturePath(`counts-chat-open-${width}-${theme}.png`) });
    });
  }
}

for (const [width, theme] of [
  [1440, 'light'],
  [390, 'dark'],
] as const) {
  test(`real parent mixed reply queue and activation capture ${width} ${theme}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ colorScheme: theme });
    await mount(page);
    for (const destination of ['Chat', 'Thread', 'Chat', 'Thread', 'Chat'] as const) {
      await run(page, 'arrive', { destination });
    }
    await expect(cards(page)).toHaveCount(3);
    await expect(page.locator('.tmt-ui-notification-waiting')).toHaveText('2 more waiting');
    await expect(page.locator('.reply-announcement')).toHaveCount(0);
    await expect(commentsStatus(page)).toHaveAccessibleName('Comments (1)');
    await page.screenshot({ path: capturePath(`replies-queue-${width}-${theme}.png`) });
    await cards(page)
      .filter({ has: page.getByRole('button', { name: 'Open Thread', exact: true }) })
      .getByRole('button', { name: 'Open Thread', exact: true })
      .click();
    await expect(page.getByTestId('comment-thread')).toBeVisible();
    await expect(page.locator('.tmt-ui-notifications')).not.toBeVisible();
    await expect(live(page)).toHaveText('');
    await expect(commentsStatus(page)).toHaveAccessibleName('Comments (1)');
    await page.screenshot({ path: capturePath(`replies-thread-${width}-${theme}.png`) });
    await run(page, 'arrive', { destination: 'Chat', body: 'Held while reading the thread' });
    await expect(page.locator('.tmt-ui-notifications')).not.toBeVisible();
    await expect(live(page)).toHaveText('');
    await commentsClose(page, 'discussion').click();
    await expect(cards(page)).toHaveCount(3);
    // Reply 203 belongs to the thread the Discussion view displayed, so reading it settled that
    // entry; the Chat replies keep their original order and the held one waits behind them.
    await expect(cards(page)).toContainText(['Chat reply 200', 'Chat reply 202', 'Chat reply 204']);
    await expect(page.locator('.tmt-ui-notification-waiting')).toHaveText('1 more waiting');
    await expect(live(page)).toContainText('Chat reply 204');
    await expect(live(page)).not.toContainText('Thread reply 203');
    await expect(live(page)).not.toContainText('Chat reply 200');
    await expect(live(page)).not.toContainText('Chat reply 202');
  });
}

for (const [width, theme] of [
  [1440, 'light'],
  [390, 'dark'],
] as const) {
  for (const destination of ['Answer'] as const) {
    test(`${destination} follow-up opens its block with a pointer-visible arrival cue ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.goto('/test/reply-notifications.html');
      await run(page, 'mountBlocks');
      const block = page.locator('.question-card');
      await expect(block).toHaveCount(1);
      // A question starts closed; its compact row owns placement until arrival opens the controls.
      const placement = page.locator('.question-compact-block');
      await expect(placement).toBeVisible();
      await expect
        .poll(() => placement.evaluate((node) => node.getBoundingClientRect().top))
        .toBeGreaterThan(900);
      await run(page, 'arrive', { destination, body: `${destination} exact follow-up` });
      await expect(cards(page)).toHaveCount(1);
      await expect(cards(page)).toContainText(`${destination} exact follow-up`);
      await cards(page)
        .getByRole('button', { name: `Open ${destination}`, exact: true })
        .click();
      await expect(block).toBeFocused();
      await expect(block).toHaveAttribute('data-arrived', '');
      await expect(block).toContainText(`${destination} exact follow-up`);
      const geometry = await block.evaluate((node) => {
        const css = getComputedStyle(node);
        const token = document.createElement('span');
        token.style.color = 'var(--tmt-ui-color-focus)';
        node.append(token);
        const color = getComputedStyle(token).color;
        token.remove();
        return {
          top: node.getBoundingClientRect().top,
          header: document.querySelector('.tmt-ui-topbar')!.getBoundingClientRect().bottom,
          width: css.outlineWidth,
          style: css.outlineStyle,
          color: css.outlineColor,
          token: color,
        };
      });
      expect(geometry.top).toBeGreaterThanOrEqual(geometry.header);
      expect(geometry.top).toBeGreaterThanOrEqual(48);
      expect(geometry.top).toBeLessThan(900);
      expect(geometry.width).toBe('1px');
      expect(geometry.style).toBe('solid');
      expect(geometry.color).toBe(geometry.token);
      await page.screenshot({
        path: capturePath(
          `notification-standalone-${destination.toLowerCase()}-arrival-${width}-${theme}.png`,
        ),
      });
      await page.keyboard.press('Tab');
      await expect(block).not.toHaveAttribute('data-arrived', '');
      await run(page, 'repeat');
      await expect(cards(page)).toHaveCount(0);
      expect((await run(page, 'proof')).sends).toEqual([]);
    });
  }
}

test('visible open Answer history suppresses arrivals', async ({ page }) => {
  await page.goto('/test/reply-notifications.html');
  await run(page, 'mountBlocks');
  await page.locator('.question-line').click();
  const answer = page.locator('.question-card');
  // The whole history in view, so the arrival lands in view too: a partly visible card's new
  // record can fall below the window, and then it rightly notifies.
  await answer.evaluate((node) => node.scrollIntoView({ block: 'start' }));
  await run(page, 'arrive', {
    destination: 'Answer',
    human: true,
    body: 'Visible answer follow-up',
  });
  await expect(answer).toContainText('Visible answer follow-up');
  await expect(cards(page)).toHaveCount(0);
});

test('Answer activation opens its closed question; a covering modal holds the arrival instead of suppressing it', async ({
  page,
}) => {
  await page.goto('/test/reply-notifications.html');
  await run(page, 'mountBlocks', { grouped: true });
  const block = page.getByRole('region', { name: 'Question for you?', exact: true });
  await expect(block).toBeHidden();
  await run(page, 'arrive', {
    destination: 'Answer',
    human: true,
    body: 'Follow-up for the inactive question',
  });
  await expect(cards(page)).toHaveCount(1);
  await cards(page).getByRole('button', { name: 'Open Answer', exact: true }).click();
  await expect(block).toBeFocused();
  await expect(block).toHaveAttribute('data-arrived', '');
  await expect(block).toContainText('Follow-up for the inactive question');
  await open(page, 'Agents');
  await run(page, 'arrive', { destination: 'Answer', human: true, body: 'Held under the modal' });
  await expect(cards(page)).toHaveCount(0);
  await close(page, 'Agent status');
  // The block is visible after close, so it has now become read; never replay it.
  await expect(block).toContainText('Held under the modal');
  await expect(cards(page)).toHaveCount(0);
});
