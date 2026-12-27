import { expect, test, type Locator, type Page } from '@playwright/test';
import { receivesCenterHit } from '../test/layer-order.js';
import { capturePath } from './captures.js';
import { pageAction } from '../test/page-actions.js';
import { text } from '../src/strings.js';
import { destination } from '../test/ask-fixtures.js';
import {
  backToComments,
  commentsClose,
  commentsRegion,
  discussionThread,
  openCard,
} from '../test/comments-region.js';
import { sheetMarkers } from './sheet-markers.js';

// #5816: an annotation's send belongs to that annotation, so its window closes while the send
// runs, another annotation opens beside it, and a failure after closing is never lost.
const fixture = '/test/ask-page-browser.tsx';
async function run(page: Page, method: string, argument?: unknown) {
  return page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
}
/** Selects `[start, end)` of the fixture's one paragraph, as a reader's drag would. */
async function select(page: Page, start: number, end: number) {
  await page
    .frameLocator('#ask-page-fixture iframe')
    .locator('#selected')
    .evaluate(
      (node, [start, end]) => {
        const range = node.ownerDocument.createRange();
        range.setStart(node.firstChild!, start);
        range.setEnd(node.firstChild!, end);
        const selection = node.ownerDocument.getSelection()!;
        selection.removeAllRanges();
        selection.addRange(range);
        node.ownerDocument.dispatchEvent(new Event('selectionchange'));
      },
      [start, end],
    );
}
// "Exact selected text": two quotes of the same paragraph.
const FIRST = [0, 5] as const;
const SECOND = [6, 14] as const;
const dialog = (page: Page) =>
  page.getByRole('dialog', { name: 'Annotate selection', exact: true });
const input = (page: Page) => dialog(page).getByRole('combobox', { name: 'Message', exact: true });
async function annotate(page: Page, [start, end]: readonly [number, number], body?: string) {
  await select(page, start, end);
  await page.getByRole('button', { name: 'Annotate', exact: true }).click();
  await expect(dialog(page)).toBeVisible();
  if (body === undefined) return;
  await input(page).pressSequentially(body);
  await expect(input(page)).toHaveText(body, { useInnerText: true });
}
const paint = (page: Page, state: 'sending' | 'failed') =>
  page
    .frameLocator('#ask-page-fixture iframe')
    .locator('body')
    .evaluate((_body, state) => CSS.highlights.get(`colab-unsent-${state}`)?.size ?? 0, state);
async function captureUnsent(page: Page, state: string) {
  if ((await dialog(page).count()) === 0)
    // Clear the fixture's native selection so it cannot obscure the underline comparison.
    await page
      .frameLocator('#ask-page-fixture iframe')
      .locator('#selected')
      .click({ position: { x: 180, y: 8 } });
  for (const width of [390, 1440])
    for (const theme of ['light', 'dark'] as const) {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.screenshot({
        path: capturePath(`annotation-unsent-${state}-${width}-${theme}.png`),
      });
    }
}
const send = (page: Page) =>
  dialog(page).getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/ });

test('a long failed comment after Back leaves the phone discussion controls reachable', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto('/');
  await run(page, 'mount');
  const quote = 'Please confirm the updated shipping window before the meeting.';
  await run(page, 'change', '<p id="selected">' + quote + '</p>');
  await expect(page.frameLocator('#ask-page-fixture iframe').locator('#selected')).toHaveText(
    quote,
  );
  const close = commentsClose(page, 'empty');
  if (await close.isVisible()) await close.click();
  await annotate(page, [0, quote.length], 'Check delivery.');
  await run(page, 'holdReply');
  await run(page, 'failNextReply');
  await send(page).click();
  await expect(dialog(page).getByTestId('comment-echo')).toBeVisible();
  await backToComments(page).click();
  await expect(dialog(page)).toHaveCount(0);
  await run(page, 'releaseReply');
  const open = page.locator('.page-unsent').getByRole('button', { name: 'Open', exact: true });
  await expect(open).toBeVisible();
  const tabs = page.locator('.tmt-side-panel [role=tab]:visible');
  await expect(tabs).toHaveCount(2);
  for (const control of [open, close, ...(await tabs.all())]) {
    await expect.poll(() => control.evaluate(receivesCenterHit)).toBe(true);
  }
  await close.click();
  await open.click();
  await expect(dialog(page).getByTestId('comment-echo')).toContainText('Check delivery.');
});

for (const close of ['Back', 'Escape', 'outside'] as const)
  test(`a pending annotation closes by ${close}; a second one opens, keeps its text and sends`, async ({
    page,
  }) => {
    await page.goto('/');
    await run(page, 'mount');
    await annotate(page, FIRST, 'First comment, held.');
    await run(page, 'holdReply');
    await send(page).click();
    await expect(dialog(page).getByTestId('comment-echo')).toBeVisible();
    // Once sent, the window is a thread's view: the panel's Back puts it away, its send still running.
    if (close === 'Back') await backToComments(page).click();
    else if (close === 'Escape') await page.keyboard.press('Escape');
    else await page.mouse.click(4, 600);
    await expect(dialog(page)).toHaveCount(0);
    // #5850: the hidden first send has no recorded thread yet, but its quote stays marked.
    await expect
      .poll(() =>
        page
          .frameLocator('#ask-page-fixture iframe')
          .locator('body')
          .evaluate(() => CSS.highlights.get('colab-unsent-sending')?.size ?? 0),
      )
      .toBe(1);
    if (close === 'Back') await captureUnsent(page, 'sending');
    if (close === 'Back') {
      // The same quote shows that window again, still sending and still fencing a second send.
      await annotate(page, FIRST);
      await expect(dialog(page).getByTestId('comment-echo')).toContainText('First comment, held.');
      await expect(input(page)).toHaveAttribute('contenteditable', 'true');
      await expect(send(page)).toBeDisabled();
      await backToComments(page).click();
      await expect(dialog(page)).toHaveCount(0);
    }
    // The second annotation is not fenced by the first send: a fresh, enabled composer.
    await annotate(page, SECOND);
    await expect(input(page)).toBeEnabled();
    await expect(input(page)).toHaveText('', { useInnerText: true });
    await input(page).pressSequentially('Second comment, while the first is held.');
    await expect(send(page)).toBeEnabled();
    await send(page).click();
    await run(page, 'releaseReply');
    // Both sends finish, each once.
    await expect.poll(async () => (await run(page, 'discussionProof')).length).toBe(2);
    await expect.poll(() => paint(page, 'sending')).toBe(0);
    await expect.poll(() => paint(page, 'failed')).toBe(0);
  });

// One look for a thread (#7415): from its first send a new thread's window draws as the thread's
// view does, so when its record lands and that view takes over, nothing the reader looks at moves.
for (const width of [1440, 390])
  test(`a sent annotation hands over to its thread's view without moving at ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto('/');
    await run(page, 'mount');
    await annotate(page, FIRST, 'Held, then recorded.');
    await run(page, 'holdReply');
    await send(page).click();
    await expect(dialog(page).getByTestId('comment-echo')).toBeVisible();
    /** Where the quote, the one turn and the composer are drawn, and the window's own surface. */
    const drawn = (window: Locator, turn: string) =>
      window.evaluate((node, turn) => {
        const box = (selector: string) => {
          const { x, y, width, height } = node.querySelector(selector)!.getBoundingClientRect();
          return [x, y, width, height].map((value) => Math.round(value * 2) / 2);
        };
        return {
          layout: node.getAttribute('data-layout'),
          surface: getComputedStyle(node).backgroundColor,
          quote: box('.discussion-quote'),
          turn: box(`[data-testid="${turn}"]`),
          text: box(`[data-testid="${turn}"] .conversation-body`),
          composer: box('.conversation-composer'),
        };
      }, turn);
    const sending = await drawn(page.getByTestId('annotation-window'), 'comment-echo');
    // Its send still running, the window is already the thread's view, not a panel of its own.
    expect(sending).toMatchObject({ layout: 'discussion', surface: 'rgba(0, 0, 0, 0)' });
    await expect(backToComments(page)).toBeVisible();
    await run(page, 'releaseReply');
    await expect(discussionThread(page).getByTestId('comment-entry')).toHaveCount(1);
    await expect(dialog(page)).toHaveCount(0);
    expect(await drawn(discussionThread(page), 'comment-entry')).toEqual(sending);
  });

// #9222: the window is done when the comment is stored. Its agents are asked one after the other
// behind it, and the discussion that took its place shows how each of them goes.
test.describe('a comment for two agents', () => {
  const leaveWarns = (page: Page) =>
    page.evaluate(() => !window.dispatchEvent(new Event('beforeunload', { cancelable: true })));
  const agents = ['Alpha', 'Beta'].map((agentName, at) => ({
    ...destination(),
    agent: `30000000-0000-4000-8000-00000000000${at + 1}`,
    agentName,
    presence: 'active' as const,
  }));
  const asked = (page: Page) =>
    page.evaluate(async (fixture) => (await import(fixture)).proof().sends.length, fixture);

  test('closes once it is stored, and a reply waits for its agents', async ({ page }) => {
    await page.goto('/');
    await run(page, 'mount', { agents });
    await annotate(page, FIRST);
    await input(page).fill('@Alpha @Beta One question.');
    await run(page, 'pausePrepare');
    await input(page).press('Enter');
    await expect(dialog(page)).toHaveCount(0);
    const thread = discussionThread(page);
    await expect(thread.getByTestId('comment-entry')).toHaveCount(1);
    await expect(thread.getByTestId('comment-entry')).toContainText('One question.');
    expect(await asked(page), 'no agent has been asked yet').toBe(0);
    const reply = thread.getByRole('combobox', { name: 'Message', exact: true });
    await reply.fill('@Alpha And one more.');
    await reply.press('Enter');
    await expect(thread.getByTestId('comment-echo')).toContainText('And one more.');
    await run(page, 'resumePrepare');
    await expect.poll(() => asked(page)).toBe(3);
    const order = await page.evaluate(
      async (fixture) => JSON.stringify((await import(fixture)).proof().sends),
      fixture,
    );
    expect(order.indexOf('And one more.')).toBeGreaterThan(order.lastIndexOf('One question.'));
  });

  // Its record comes a moment before the first word about its delivery.
  for (const width of [1440, 390])
    test(`an agent that is still being asked is not called unconfirmed at ${width}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.goto('/');
      await run(page, 'mount', { agents, observeSend: true, holdChatIntent: true });
      await annotate(page, FIRST);
      await input(page).fill('@Alpha One question.');
      await run(page, 'pausePrepare');
      await input(page).press('Enter');
      await expect(dialog(page)).toHaveCount(0);
      const entry = discussionThread(page).getByTestId('comment-entry');
      await expect(entry).toContainText('One question.');
      const height = async () => (await entry.boundingBox())!.height;
      const before = await height();
      await run(page, 'resumePrepare');
      await expect(discussionThread(page).getByTestId('ask-state')).toHaveAttribute(
        'data-state',
        'dispatching',
      );
      await expect(entry).not.toContainText('Delivery unconfirmed');
      await expect(entry).not.toContainText('Abandon tracking');
      expect(await height()).toBe(before);
      await run(page, 'finishChatIntent');
      await expect(discussionThread(page).getByTestId('ask-state')).toHaveAttribute(
        'data-state',
        'accepted',
      );
      expect(await height()).toBe(before);
    });

  test('an agent that could not be asked is at the comment, with the way to ask again', async ({
    page,
  }) => {
    await page.goto('/');
    await run(page, 'mount', { agents, prepareFailures: 1 });
    await annotate(page, FIRST);
    await input(page).fill('@Alpha @Beta One question.');
    await input(page).press('Enter');
    await expect(dialog(page)).toHaveCount(0);
    const thread = discussionThread(page);
    const failure = thread.getByTestId('recipient-failure');
    await expect(failure).toHaveCount(1);
    await expect(failure).toContainText('Alpha · Not delivered');
    await expect.poll(() => asked(page)).toBe(1);
    await thread.getByRole('button', { name: 'Ask again', exact: true }).click();
    await expect.poll(() => asked(page)).toBe(2);
    await expect(failure).toHaveCount(0);
  });

  test('the browser asks before it leaves while an agent is still to be asked', async ({
    page,
  }) => {
    await page.goto('/');
    await run(page, 'mount', { agents });
    await annotate(page, FIRST);
    await input(page).fill('@Alpha @Beta One question.');
    await run(page, 'pausePrepare');
    await input(page).press('Enter');
    await expect(dialog(page)).toHaveCount(0);
    expect(await leaveWarns(page)).toBe(true);
    await run(page, 'resumePrepare');
    await expect.poll(() => asked(page)).toBe(2);
    await expect.poll(() => leaveWarns(page)).toBe(false);
  });

  test('an agent that was not reached before the reader went to another page is at the comment later', async ({
    page,
  }) => {
    await page.goto('/');
    await run(page, 'mount', { agents, prepareFailures: 1 });
    await annotate(page, FIRST);
    await input(page).fill('@Alpha @Beta One question.');
    await run(page, 'pausePrepare');
    await input(page).press('Enter');
    await expect(dialog(page)).toHaveCount(0);
    await run(page, 'navigateHome');
    await expect(page.locator('#ask-page-fixture iframe')).toHaveCount(0);
    await run(page, 'resumePrepare');
    await expect.poll(() => asked(page)).toBe(1);
    await page.goBack();
    await expect(page.locator('#ask-page-fixture iframe')).toHaveCount(1);
    if (!(await commentsRegion(page).isVisible()))
      await (await pageAction(page, 'Comments')).click();
    await openCard(page);
    await expect(discussionThread(page).getByTestId('recipient-failure')).toContainText(
      'Alpha · Not delivered',
    );
  });

  test('Chat keeps the same two rules', async ({ page }) => {
    const chat = page.getByTestId('chat-panel').filter({ visible: true });
    await page.goto('/');
    await run(page, 'mount', { agents, prepareFailures: 1 });
    await (await pageAction(page, 'Chat')).click();
    const message = chat.getByRole('combobox', { name: 'Message' });
    await message.fill('@Alpha @Beta One question.');
    await run(page, 'pausePrepare');
    await message.press('Enter');
    await expect.poll(() => leaveWarns(page)).toBe(true);
    await run(page, 'navigateHome');
    await expect(page.locator('#ask-page-fixture iframe')).toHaveCount(0);
    await run(page, 'resumePrepare');
    await expect.poll(() => asked(page)).toBe(1);
    await expect.poll(() => leaveWarns(page)).toBe(false);
    await page.goBack();
    await expect(page.locator('#ask-page-fixture iframe')).toHaveCount(1);
    if (!(await chat.count())) await (await pageAction(page, 'Chat')).click();
    await expect(chat.getByTestId('recipient-failure')).toContainText('Alpha · Not delivered');
  });

  test('an error while the discussion takes over stops no agent from being asked', async ({
    page,
  }) => {
    await page.goto('/');
    await run(page, 'mount', { agents });
    await annotate(page, FIRST);
    await input(page).fill('@Alpha @Beta One question.');
    // The page's frame is told to drop its selection in the middle of the hand-over.
    await page.evaluate(() => {
      const post = MessagePort.prototype.postMessage;
      MessagePort.prototype.postMessage = function (this: MessagePort, ...given: unknown[]) {
        if ((given[0] as { type?: string } | null)?.type === 'colab.render.clear-selection') {
          document.body.dataset.refused = '';
          throw new Error('Refused by the test.');
        }
        return Reflect.apply(post, this, given);
      } as typeof post;
    });
    await input(page).press('Enter');
    await expect(page.locator('body[data-refused]')).toHaveCount(1);
    await expect.poll(() => asked(page)).toBe(2);
    await expect(dialog(page)).toHaveCount(0);
  });

  test('a comment that cannot be stored keeps the window and its text', async ({ page }) => {
    await page.goto('/');
    await run(page, 'mount', { agents });
    await annotate(page, FIRST);
    await input(page).fill('@Alpha @Beta One question.');
    await run(page, 'failNextReply');
    await input(page).press('Enter');
    const row = dialog(page).getByTestId('comment-echo');
    await expect(row.getByRole('button', { name: 'Retry', exact: true })).toBeVisible();
    await expect(row).toContainText('One question.');
    expect(await asked(page)).toBe(0);
  });
});

// The recipient line changes its words as a message is typed (nobody asked, an unknown name, a
// chosen agent). It stays one line, so the field above it and the history never move (#7415).
for (const width of [1440, 390])
  test(`typing through the recipient line's states keeps the composer still at ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto('/');
    await run(page, 'mount');
    await annotate(page, FIRST);
    const place = () =>
      dialog(page).evaluate((node) => {
        const box = (selector: string) => {
          const { y, height } = node.querySelector(selector)!.getBoundingClientRect();
          return [y, height].map((value) => Math.round(value * 2) / 2);
        };
        return { line: box('.annotation-helper'), field: box('.rich-input-surface') };
      });
    const hint = dialog(page).locator('.annotation-hint');
    await expect(hint).toHaveText('Comment only, no agent is asked · Enter to send');
    const empty = await place();
    await input(page).pressSequentially('@Agent');
    await expect(hint).toHaveText('Comment only · No agent named @Agent. This posts as a comment.');
    expect(await place()).toEqual(empty);
    await page.keyboard.press('Enter');
    await expect(hint).toHaveText('Send to Agent 1 · Enter to send');
    expect(await place()).toEqual(empty);
  });

test('a sent annotation clears the page selection and its Annotate control (#6725)', async ({
  page,
}) => {
  await page.goto('/');
  await run(page, 'mount');
  await annotate(page, FIRST, 'Recorded, then the selection goes.');
  await send(page).click();
  await expect.poll(async () => (await run(page, 'discussionProof')).length).toBe(1);
  const frameSelection = () =>
    page
      .frameLocator('#ask-page-fixture iframe')
      .locator('body')
      .evaluate((body) => body.ownerDocument.getSelection()?.toString() ?? '');
  await expect.poll(frameSelection).toBe('');
  // The recorded discussion remains open; closing it leaves no Annotate behind.
  await expect(
    discussionThread(page).getByText('Recorded, then the selection goes.'),
  ).toBeVisible();
  await expect(dialog(page)).toHaveCount(0);
  await page.keyboard.press('Escape');
  await expect(discussionThread(page)).toHaveCount(0);
  await expect(page.getByTestId('selection-ask')).toBeHidden();
  // A new selection still offers Annotate.
  await select(page, ...SECOND);
  await expect(page.getByTestId('selection-ask')).toBeVisible();
});

test('a send that fails after its window closed is said on the page; Open brings back its draft and Retry records it once', async ({
  page,
}) => {
  await page.goto('/');
  await run(page, 'mount');
  await annotate(page, FIRST, 'Kept through a failure.');
  await run(page, 'holdReply');
  await run(page, 'failNextReply');
  await send(page).click();
  await page.keyboard.press('Escape');
  await expect(dialog(page)).toHaveCount(0);
  // Another annotation opens and closes meanwhile without touching the held one.
  await annotate(page, SECOND, 'Draft of another quote.');
  await page.keyboard.press('Escape');
  await run(page, 'releaseReply');
  // The failure is said on the page without reopening anything; nothing was recorded.
  const notice = page.locator('.page-unsent').getByRole('listitem');
  await expect(page.locator('.page-unsent')).toHaveRole('alert');
  await expect(notice).toHaveCount(1);
  await expect(notice).toHaveText(/^Your comment on “Exact” was not sent\.\s*Open$/);
  await expect(dialog(page)).toHaveCount(0);
  expect(await run(page, 'discussionProof')).toHaveLength(0);
  await expect.poll(() => paint(page, 'failed')).toBe(1);
  await expect.poll(() => paint(page, 'sending')).toBe(0);
  await captureUnsent(page, 'notice');
  // Open shows that window with the failed row, its exact draft and Retry.
  await notice.getByRole('button', { name: 'Open', exact: true }).click();
  const echo = dialog(page).getByTestId('comment-echo');
  await expect(echo).toHaveAttribute('data-echo', 'failed');
  await expect(echo).toContainText('Kept through a failure.');
  await expect(notice).toHaveCount(0);
  for (const width of [390, 1440])
    for (const theme of ['light', 'dark'] as const) {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.screenshot({
        path: capturePath(`annotation-failed-after-close-${width}-${theme}.png`),
      });
    }
  // Closing it again names it again, and the same quote opens it too.
  await page.keyboard.press('Escape');
  await expect(notice).toHaveCount(1);
  await annotate(page, FIRST);
  await expect(echo).toHaveAttribute('data-echo', 'failed');
  await run(page, 'holdReply');
  await echo.getByRole('button', { name: 'Retry', exact: true }).click();
  await expect.poll(() => paint(page, 'failed')).toBe(0);
  await expect.poll(() => paint(page, 'sending')).toBe(1);
  await captureUnsent(page, 'retry');
  await run(page, 'releaseReply');
  await expect(discussionThread(page).getByTestId('comment-entry')).toHaveCount(1);
  await expect.poll(async () => (await run(page, 'discussionProof')).length).toBe(1);
  await expect(page.locator('.page-unsent')).toHaveCount(0);
  await expect.poll(() => paint(page, 'sending')).toBe(0);
  await expect.poll(() => paint(page, 'failed')).toBe(0);
  await expect(sheetMarkers(page)).toHaveCount(1);
  await captureUnsent(page, 'recorded');
  // The other quote's draft is still its own.
  await page.keyboard.press('Escape');
  await annotate(page, SECOND);
  await expect(input(page)).toHaveText('Draft of another quote.', { useInnerText: true });
});

test('discarding the kept draft of a send that failed after closing releases its window and alert row', async ({
  page,
}) => {
  await page.goto('/');
  await run(page, 'mount');
  await annotate(page, FIRST, 'Discard this one.');
  await run(page, 'holdReply');
  await run(page, 'failNextReply');
  await send(page).click();
  await page.keyboard.press('Escape');
  await run(page, 'releaseReply');
  await expect(page.locator('.page-unsent').getByRole('listitem')).toHaveCount(1);
  await expect.poll(() => paint(page, 'failed')).toBe(1);
  // The failed comment's draft is listed with the page's kept drafts; Discard there drops it all.
  // The window lived in Comments, which stays open once Escape puts it away (#7026).
  await expect(commentsRegion(page)).toBeVisible();
  const saved = page.getByTestId('saved-draft');
  await expect(saved).toHaveCount(1);
  await expect(saved.locator('.saved-draft-text')).toHaveText('Discard this one.');
  await saved.getByRole('button', { name: text.savedDraftDiscard }).click();
  await expect(saved).toHaveCount(0);
  await expect(page.locator('.page-unsent')).toHaveCount(0);
  await expect.poll(() => paint(page, 'failed')).toBe(0);
  await expect.poll(() => paint(page, 'sending')).toBe(0);
  await commentsClose(page, 'empty').click();
  await captureUnsent(page, 'discarded');
  // The same quote opens a fresh composer: no failed row, no draft, nothing recorded.
  await annotate(page, FIRST);
  await expect(dialog(page).getByTestId('comment-echo')).toHaveCount(0);
  await expect(input(page)).toBeEnabled();
  await expect(input(page)).toHaveText('', { useInnerText: true });
  expect(await run(page, 'discussionProof')).toHaveLength(0);
});

test('leaving and reopening the page clears unsent paint and late completion cannot restore it', async ({
  page,
}) => {
  await page.goto('/');
  await run(page, 'mount');
  await annotate(page, FIRST, 'Held across leaving.');
  await run(page, 'holdReply');
  await send(page).click();
  await page.keyboard.press('Escape');
  await expect.poll(() => paint(page, 'sending')).toBe(1);
  await run(page, 'navigateHome');
  const host = page.locator('#ask-page-fixture');
  await expect(host.locator('iframe')).toHaveCount(0);
  // This fixture intentionally has an empty home list; browser Back re-enters its real route.
  await page.goBack();
  await expect(host.locator('iframe')).toHaveCount(1);
  await expect.poll(() => paint(page, 'sending')).toBe(0);
  await expect.poll(() => paint(page, 'failed')).toBe(0);
  await run(page, 'releaseReply');
  await expect.poll(async () => (await run(page, 'discussionProof')).length).toBe(1);
  await expect.poll(() => paint(page, 'sending')).toBe(0);
  await expect.poll(() => paint(page, 'failed')).toBe(0);
  await expect(page.locator('.page-unsent')).toHaveCount(0);
});

for (const recovery of ['Retry', 'clear and close'] as const)
  test(`a reply failing before its record after close keeps its failed row and file until ${recovery}`, async ({
    page,
  }) => {
    await page.goto('/');
    await run(page, 'mount', { attachments: true });
    await annotate(page, FIRST, 'Recorded opening comment.');
    await send(page).click();
    await expect(discussionThread(page).getByTestId('comment-entry')).toHaveCount(1);
    const thread = discussionThread(page);
    const reply = thread.getByRole('combobox', { name: 'Message', exact: true });
    await expect(dialog(page)).toHaveCount(0);
    await expect(reply).toHaveText('', { useInnerText: true });
    const body = 'Keep this failed reply and its file.';
    await reply.pressSequentially(body);
    await thread
      .getByTestId('attachment-input')
      .setInputFiles([
        { name: 'reply.txt', mimeType: 'text/plain', buffer: Buffer.from('Retained reply file') },
      ]);
    await expect(thread.getByTestId('attachment-chip')).toHaveCount(1);
    await run(page, 'holdReply');
    await run(page, 'failNextReply');
    await thread.getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/ }).click();
    await expect(thread.getByTestId('comment-echo')).toContainText(body);
    const close = commentsClose(page, 'discussion');
    const reopen = async () => {
      await (await pageAction(page.locator('#ask-page-fixture'), 'Comments')).click();
      await openCard(page);
    };
    await close.click();
    await expect(thread).toHaveCount(0);
    await run(page, 'releaseReply');
    await expect(sheetMarkers(page)).toHaveCount(1);
    await expect.poll(() => paint(page, 'sending')).toBe(0);
    await expect.poll(() => paint(page, 'failed')).toBe(0);
    await reopen();
    const echo = thread.getByTestId('comment-echo');
    await expect(echo).toHaveAttribute('data-echo', 'failed');
    await expect(echo).toContainText(body);
    await expect(echo).toContainText('reply.txt');
    // Send's automatic empty field must not discard the retained failure on another close.
    await close.click();
    await expect(thread).toHaveCount(0);
    await reopen();
    await expect(echo).toHaveAttribute('data-echo', 'failed');
    await expect(echo).toContainText('reply.txt');
    if (recovery === 'Retry') {
      await captureUnsent(page, 'reply-recovered');
      await echo.getByRole('button', { name: 'Retry', exact: true }).click();
      await expect(thread.getByTestId('comment-entry')).toHaveCount(2);
      const threads = await run(page, 'discussionProof');
      expect(threads).toHaveLength(1);
      expect(threads[0].comments).toHaveLength(2);
      expect(
        threads[0].comments.filter((comment: { body: string }) => comment.body === body),
      ).toHaveLength(1);
      expect(threads[0].comments[1].attachments).toEqual([
        expect.objectContaining({ filename: 'reply.txt' }),
      ]);
      await expect(page.locator('.page-unsent')).toHaveCount(0);
      await captureUnsent(page, 'reply-recorded');
      await close.click();
    } else {
      await echo.getByRole('button', { name: 'Edit', exact: true }).click();
      await expect(reply).toHaveText(body, { useInnerText: true });
      await expect(thread.getByTestId('attachment-chip')).toHaveCount(1);
      await reply.press('ControlOrMeta+A');
      await reply.press('Backspace');
      await expect(reply).toHaveText('', { useInnerText: true });
      await close.click();
      await expect(page.locator('.page-unsent')).toHaveCount(0);
      const threads = await run(page, 'discussionProof');
      expect(threads).toHaveLength(1);
      expect(threads[0].comments).toHaveLength(1);
      await captureUnsent(page, 'reply-cleared');
    }
    await expect(page.locator('.annotation-new')).toHaveCount(0);
    await expect(sheetMarkers(page)).toHaveCount(1);
    await expect.poll(() => paint(page, 'sending')).toBe(0);
    await expect.poll(() => paint(page, 'failed')).toBe(0);
  });
