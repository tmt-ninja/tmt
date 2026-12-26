import { askFixture as fixture, fixturePage, resetAskPage, runAsk as run } from './ask-fixture.js';
import { caretAtEnd } from './caret.js';
import { dismissOpen, pageAction, showResolvedOn } from '../test/page-actions.js';
import { mkdirSync, writeFileSync } from 'node:fs';
import { expect, test, type Locator, type Page } from '@playwright/test';
import { captureDirectory, captureForReview, capturePath, loadingCaptures } from './captures.js';
import { text } from '../src/strings.js';
import {
  backToComments,
  commentsRegion,
  discussionThread,
  openCard,
} from '../test/comments-region.js';
import { sheetMarkers } from './sheet-markers.js';
const captureDir =
  process.env.COLAB_TURN_CAPTURE_DIR ?? (captureForReview ? captureDirectory() : undefined);
const request = 'Explain <img src=x onerror=alert(1)> in this selection.\nKeep the exact text.';
const reply = 'Keep <script>reply</script> as text.\nThis is Atlas’s answer.';
/** Infinite animations running in a thread: the marks that turn while an agent works (#3978). */
/** The marks that turn in `thread`: one busy mark counts once, though each of its dots animates. */
const turning = (thread: Locator) =>
  thread.evaluate(
    (node) =>
      new Set(
        node
          .getAnimations({ subtree: true })
          .filter((animation) => animation.effect?.getComputedTiming().iterations === Infinity)
          .map((animation) => {
            const target = (animation.effect as KeyframeEffect).target as Element;
            return target.closest('.tmt-ui-busy-mark') ?? target;
          }),
      ).size,
  );
/** The dialog or side panel around `node` has finished sliding in: a box read mid-slide moves
    between two reads of one test. Endless animations (the busy marks) are left to run. */
const arrived = (node: Locator) =>
  node.evaluate((element) =>
    Promise.all(
      (element.closest('dialog, .tmt-side-panel') ?? element)
        .getAnimations({ subtree: true })
        .filter((animation) => animation.effect?.getComputedTiming().iterations !== Infinity)
        .map((animation) => animation.finished),
    ),
  );
/** Pages of tests whose cases run as steps, each case with one mount. */
const stepped = new WeakSet<Page>();
async function mount(page: Page, surface: 'thread' | 'chat', state = 'waiting') {
  if (stepped.has(page)) await resetAskPage(page);
  else await page.goto(fixturePage);
  await run(page, 'mount');
  await run(page, 'conversation', { surface, state });
  const host = page.locator('#ask-page-fixture');
  await expect(host.locator('.status')).toContainText('Live');
  if (surface === 'thread') {
    // The previous surface may have left Chat open over the phone's marker (#7572).
    await dismissOpen(host);
    await sheetMarkers(page).click();
    await expect(page.getByTestId('comment-thread')).toHaveAttribute('data-layout', 'discussion');
  } else {
    const toggle = await pageAction(host, 'Chat');
    await toggle.click();
    await arrived(page.getByTestId('chat-panel'));
  }
}
const agentPlaceholder = (chat: Locator) => chat.getByTestId('chat-agent-placeholder');
const agentStatus = (chat: Locator) => agentPlaceholder(chat).getByRole('status');

test('Chat keeps the same agent placeholder from Send through approval and work until the reply', async ({
  page,
}) => {
  await page.goto(fixturePage);
  await run(page, 'mount', {
    creator: true,
    observeSend: true,
    holdChatForApproval: true,
    holdChatIntent: true,
  });
  const host = page.locator('#ask-page-fixture');
  await expect(host.locator('.status')).toContainText('Live');
  await (await pageAction(host, 'Chat')).click();
  const chat = page.getByTestId('chat-panel');
  const editor = chat.getByRole('combobox', { name: 'Message', exact: true });
  await editor.pressSequentially('First message.');
  const transitions = await chat.evaluateHandle((root) => {
    const events = { mounted: 0, removed: 0, messageStatus: false };
    const bubble = '[data-testid="chat-agent-placeholder"]';
    const oldStatus = '.tmt-chat-message-status, .comment-echo-mark';
    const contains = (node: Node, selector: string) =>
      node instanceof Element && (node.matches(selector) || !!node.querySelector(selector));
    new MutationObserver((records) => {
      for (const record of records) {
        for (const node of record.addedNodes) {
          if (contains(node, bubble)) events.mounted++;
          if (contains(node, oldStatus) && !contains(node, '[data-echo="failed"]'))
            events.messageStatus = true;
        }
        for (const node of record.removedNodes) if (contains(node, bubble)) events.removed++;
      }
    }).observe(root, { childList: true, subtree: true });
    return events;
  });
  await run(page, 'holdReply');
  await editor.press('Enter');
  await expect(agentStatus(chat)).toHaveText('Sending');
  const original = await agentPlaceholder(chat).elementHandle();
  const recipient = await agentPlaceholder(chat).getAttribute('data-recipient');
  const assertOne = async (label: string) => {
    await expect(agentStatus(chat)).toHaveText(label);
    await expect(agentPlaceholder(chat)).toHaveAttribute('data-recipient', recipient!);
    expect(await agentPlaceholder(chat).evaluate((node, first) => node === first, original)).toBe(
      true,
    );
    await expect(chat.locator('.tmt-chat-message-status, .comment-echo-mark')).toHaveCount(0);
    await expect(chat.getByText('Sent', { exact: true })).toHaveCount(0);
  };
  await assertOne('Sending');
  await run(page, 'releaseReply');
  await expect.poll(() => run(page, 'chatIntentWaiting')).toBe(true);
  await assertOne('Sending');
  await run(page, 'finishChatIntent');
  await assertOne('Waiting for approval');
  await run(page, 'advanceChatOperation', 'accepted');
  await assertOne('Agent 1 is working on a reply');
  await run(page, 'advanceChatOperation', 'replied');
  await expect(chat.getByTestId('ask-reply')).toHaveText('Reply to the first message.');
  await expect(agentPlaceholder(chat)).toHaveCount(0);
  expect((await run(page, 'proof')).sends).toHaveLength(1); // Approval did not cause a second send on this client.
  expect(await transitions.jsonValue()).toEqual({ mounted: 1, removed: 1, messageStatus: false });
});

test('Chat leaves only the failed message status and Retry sends the same draft once', async ({
  page,
}) => {
  await page.goto(fixturePage);
  await run(page, 'mount', { creator: true, observeSend: true });
  const host = page.locator('#ask-page-fixture');
  await expect(host.locator('.status')).toContainText('Live');
  await (await pageAction(host, 'Chat')).click();
  const chat = page.getByTestId('chat-panel');
  const editor = chat.getByRole('combobox', { name: 'Message', exact: true });
  await expect(editor.locator('.agent-chip-name')).toHaveText('@Agent 1');
  await caretAtEnd(editor);
  await editor.pressSequentially('Keep the failed draft.');
  await expect(editor).toHaveText('@Agent 1 Keep the failed draft.', { useInnerText: true });
  await run(page, 'holdReply');
  await editor.press('Enter');
  await expect(agentStatus(chat)).toHaveText('Sending');
  await run(page, 'failNextReply');
  await run(page, 'releaseReply');
  const failed = chat.getByTestId('comment-echo');
  await expect(failed).toHaveAttribute('data-echo', 'failed');
  await expect(failed.locator('.comment-body')).toHaveText('Agent 1 Keep the failed draft.');
  await expect(failed.getByRole('alert')).toHaveText('✕ Not sent. (ref S12)');
  await expect(chat.locator('.tmt-chat-message-status')).toHaveCount(1);
  await expect(agentPlaceholder(chat)).toHaveCount(0);
  expect((await run(page, 'proof')).sends).toHaveLength(0);
  await failed.getByRole('button', { name: 'Retry', exact: true }).click();
  await expect(chat.getByTestId('comment-entry').locator('.comment-body')).toHaveText(
    'Agent 1 Keep the failed draft.',
  );
  await expect(agentStatus(chat)).toHaveText('Agent 1 is working on a reply');
  await expect(chat.locator('.tmt-chat-message-status')).toHaveCount(0);
  expect((await run(page, 'proof')).sends).toHaveLength(1);
});

test('Chat keeps one tail placeholder per agent as queued replies arrive at each width and theme', async ({
  page,
}) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark'] as const)
      await test.step(`${width} ${theme}`, async () => {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme });
        await mount(page, 'chat');
        const chat = page.getByTestId('chat-panel');
        const turns = chat.locator('.conversation-turn');
        await run(page, 'queuedChat', { replied: 0 });
        await expect(agentStatus(chat)).toHaveText('Atlas is working on a reply');
        await expect(turns.last()).toHaveAttribute('data-testid', 'chat-agent-placeholder');
        await expect(chat.getByTestId('ask-state')).toHaveCount(0);
        await expect(chat.locator('.tmt-chat-message-status')).toHaveCount(0);
        // No activity observation means no visible agent turn yet.
        await expect(agentPlaceholder(chat)).toHaveClass(/tmt-ui-visually-hidden/);
        const gap = await turns.evaluateAll((nodes) => {
          const boxes = nodes.map((node) =>
            node.querySelector('.tmt-chat-bubble')!.getBoundingClientRect(),
          );
          return boxes[2].top - boxes[1].bottom;
        });
        expect(gap).toBeCloseTo(16, 0);
        await capture(page, chat, `chat-agent-placeholder-${width}-${theme}`);
        const original = await agentPlaceholder(chat).elementHandle();
        await run(page, 'queuedChat', { replied: 1 });
        await expect(chat.getByTestId('ask-entry').first().getByTestId('ask-reply')).toHaveText(
          'Reply to message 1.',
        );
        await expect(agentStatus(chat)).toHaveText('Atlas is working on a reply');
        await expect(turns.last()).toHaveAttribute('data-testid', 'chat-agent-placeholder');
        expect(
          await agentPlaceholder(chat).evaluate((node, first) => node === first, original),
        ).toBe(true);
        await run(page, 'queuedChat', { replied: 3 });
        await expect(chat.getByTestId('ask-reply')).toHaveText([
          'Reply to message 1.',
          'Reply to message 2.',
          'Reply to message 3.',
        ]);
        await expect(agentPlaceholder(chat)).toHaveCount(0);
        await run(page, 'queuedChat', { replied: 0, twoAgents: true });
        await expect(agentStatus(chat)).toHaveText([
          'Atlas is working on a reply',
          'Atlas is working on a reply',
        ]);
        await expect(turns.nth(3)).toHaveAttribute('data-testid', 'chat-agent-placeholder');
        await expect(turns.nth(4)).toHaveAttribute('data-testid', 'chat-agent-placeholder');
      });
});

test('delivered Chat turns omit the empty action menu at each width', async ({ page }) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    await test.step(`${width}`, async () => {
      await page.setViewportSize({ width, height: 900 });
      await mount(page, 'chat');
      await run(page, 'queuedChat', { replied: 0 });
      const chat = page.getByTestId('chat-panel');
      const turn = chat.getByTestId('comment-entry').first();
      await expect(turn).toBeVisible();
      await turn.locator('.tmt-chat-bubble').hover();
      await expect(turn.getByRole('button', { name: 'Message actions', exact: true })).toHaveCount(
        0,
      );
    });
});

test('Chat Check again hit target stays clear of adjacent turns at each width', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    await test.step(`${width}`, async () => {
      await page.setViewportSize({ width, height: 900 });
      await mount(page, 'chat');
      await run(page, 'queuedChat', { replied: 0, trackMiddle: true });
      const chat = page.getByTestId('chat-panel');
      const turns = chat.getByTestId('comment-entry');
      await expect(turns).toHaveCount(3);
      const check = turns.nth(1).getByRole('button', { name: 'Check again', exact: true });
      await expect(check).toBeEnabled();
      const geometry = await check.evaluate((button) => {
        const turn = button.closest('[data-testid="comment-entry"]')!;
        const siblings = [
          ...turn.closest('.chat-panel')!.querySelectorAll('[data-testid="comment-entry"]'),
        ];
        const [previous, , next] = siblings;
        const target = button.getBoundingClientRect();
        const hit = (control: Element, x: number, y: number) =>
          control.contains(document.elementFromPoint(x, y));
        const x = target.x + target.width / 2;
        return {
          width: target.width,
          height: target.height,
          top: hit(button, x, target.top + 0.5),
          bottom: hit(button, x, target.bottom - 0.5),
          previousClearance: target.top - previous.getBoundingClientRect().bottom,
          nextClearance: next.getBoundingClientRect().top - target.bottom,
        };
      });
      const size = width === 390 ? 44 : 34;
      expect(geometry.width).toBeCloseTo(size, 0);
      expect(geometry.height).toBeCloseTo(size, 0);
      expect(geometry.top).toBe(true);
      expect(geometry.bottom).toBe(true);
      expect(geometry.previousClearance).toBeGreaterThanOrEqual(0);
      expect(geometry.nextClearance).toBeGreaterThanOrEqual(0);
      await expect(chat.getByRole('button', { name: 'Message actions', exact: true })).toHaveCount(
        0,
      );
    });
});

async function annotate(page: Page) {
  await page.goto(fixturePage);
  await run(page, 'mount');
  await page
    .frameLocator('#ask-page-fixture iframe')
    .locator('#selected')
    .evaluate((node) => {
      const range = node.ownerDocument.createRange();
      range.selectNodeContents(node);
      const selection = node.ownerDocument.getSelection()!;
      selection.removeAllRanges();
      selection.addRange(range);
    });
  await page.getByTestId('selection-ask').click();
  await expect(page.getByTestId('annotation-window')).toBeVisible();
}
async function capture(page: Page, window: Locator, name: string) {
  if (!captureDir) return;
  mkdirSync(captureDir, { recursive: true });
  await page.screenshot({ path: `${captureDir}/${name}.png` });
  writeFileSync(`${captureDir}/${name}.json`, JSON.stringify(await window.boundingBox()));
}
async function styles(message: Locator) {
  return message.evaluate((node) => {
    const properties = [
      'display',
      'box-sizing',
      'margin',
      'padding',
      'border-top',
      'border-right',
      'border-bottom',
      'border-left',
      'border-radius',
      'background-color',
      'box-shadow',
      'color',
      'font-family',
      'font-size',
      'font-weight',
      'line-height',
      'text-align',
      'max-width',
      'align-self',
      'white-space',
      'overflow-wrap',
    ];
    const read = (element: Element) => {
      const style = getComputedStyle(element);
      return Object.fromEntries(properties.map((key) => [key, style.getPropertyValue(key)]));
    };
    return {
      row: read(node),
      meta: read(node.querySelector('.comment-byline')!),
      body: read(node.querySelector('.conversation-body')!),
    };
  });
}
/** A thread's text sits directly on its surface; Chat's bubbles are the shared chat components. */
async function onSurface(turn: Locator) {
  const body = turn.locator('.conversation-body');
  await expect(body).toHaveCSS('border-top-width', '0px');
  await expect(body).toHaveCSS('border-radius', '0px');
  await expect(body).toHaveCSS('margin-left', '0px');
  await expect(body).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
}
async function flat(message: Locator) {
  const chat = await message.evaluate((node) => !!node.closest('.chat-panel'));
  // The Discussion view is the sheet itself: its turns run full width with a rule between them,
  // and the last turn ends the thread without one.
  const discussion = await message.evaluate(
    (node) => !!node.closest('.comment-thread[data-layout="discussion"]'),
  );
  const last = await message.evaluate((node) => node.matches(':last-child'));
  await expect(message).toHaveCSS('border-radius', '0px');
  await expect(message).toHaveCSS('box-shadow', 'none');
  await expect(message).toHaveCSS('border-bottom-width', discussion && !last ? '1px' : '0px');
  // One turn look: no fill and no rule for an agent either, in Chat and in a thread (#4111).
  await expect(message).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
  await expect(message).toHaveCSS('border-left-width', '0px');
  if (!discussion) await expect(message).toHaveCSS('padding-top', chat ? '8px' : '0px');
  expect(await message.getAttribute('data-turn-layout')).toBeNull();
  const bounds = await message.evaluate((node) => {
    const history = node.closest('.conversation-messages')!;
    const a = node.getBoundingClientRect(),
      b = history.getBoundingClientRect();
    return { left: a.left - b.left, right: a.right - b.right };
  });
  expect(bounds.left).toBeGreaterThanOrEqual(0);
  expect(bounds.right).toBeLessThanOrEqual(1);
}
/** How the shared chat composer is drawn: Send's box, the field's frame, the recipient line's type
 * and the text's. One composer serves Chat and a thread (#7415), so both read the same. */
const composerLook = (window: Locator) =>
  window.locator('.conversation-composer .tmt-chat-composer').evaluate((node) => {
    const send = node.querySelector('.tmt-chat-composer-send')!.getBoundingClientRect();
    const field = getComputedStyle(node.querySelector('.tmt-chat-composer-field')!);
    const hint = getComputedStyle(node.querySelector('.tmt-chat-composer-hint')!);
    const text = getComputedStyle(node.querySelector('.rich-input-field')!);
    return {
      send: [send.width, send.height],
      field: [field.padding, field.borderTopWidth, field.borderRadius, field.backgroundColor],
      hint: [hint.fontSize, hint.lineHeight, hint.marginBottom],
      text: [text.fontSize, text.lineHeight, text.padding, text.borderRadius, text.minHeight],
    };
  });
async function shell(window: Locator) {
  // Only the active header offers Close. Chat has an agent heading and threads have tabs.
  const side = window.page().locator('.tmt-side-panel:not([hidden])');
  await expect(side).toHaveCount(1);
  await expect(window.locator(':scope > .conversation-composer')).toHaveCount(1);
  await expect(window.locator('.conversation-composer .annotation-compose')).toHaveCount(1);
  // Chat's field and a thread's are the shared chat composer: the recipient line over one bordered
  // field. The unsent new-thread card is a form with its own actions.
  const card = await window.evaluate(
    (node) => node.matches('[data-card]') || !!node.querySelector('[data-card]'),
  );
  await expect(window.locator('.conversation-composer .tmt-chat-composer')).toHaveCount(
    card ? 0 : 1,
  );
  for (const button of await window.locator('.conversation-composer button').all())
    await expect(button).toBeInViewport();
  const bounds = await window.evaluate((node) => {
    const panel = node.closest('.tmt-side-panel')!;
    const bar = panel.querySelector(
      node.matches('[data-testid="chat-panel"]') ? '.page-chat-heading' : '.tmt-ui-tabs-header',
    )!;
    const header = bar.getBoundingClientRect();
    const actions = bar.querySelector('button[aria-label="Close (Esc)"]')!.getBoundingClientRect();
    const history = node.querySelector('.conversation-messages')!.getBoundingClientRect();
    const composer = node.querySelector('.conversation-composer')!.getBoundingClientRect();
    return { header, actions, history, composer };
  });
  expect(bounds.actions.top).toBeGreaterThanOrEqual(bounds.header.top);
  expect(bounds.actions.bottom).toBeLessThanOrEqual(bounds.header.bottom);
  expect(bounds.history.bottom).toBeLessThanOrEqual(bounds.composer.top + 1);
}
for (const width of [1440, 390]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`turn looks for Chat's panel, a thread and annotate at ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      const computed: Record<string, Awaited<ReturnType<typeof styles>>> = {};
      // Chat shows the agent and Close in one row, without a second caption or tab strip.
      await mount(page, 'chat');
      await shell(page.getByTestId('chat-panel'));
      const chatComposer = await composerLook(page.getByTestId('chat-panel'));
      const side = page.locator('.tmt-side-panel:not([hidden])');
      const caption = side.locator('.tmt-side-panel-caption:visible');
      await expect(caption).toHaveCount(1);
      await expect(caption.locator('.page-chat-heading')).toBeVisible();
      await expect(side.getByRole('tablist')).toBeHidden();
      await expect(side.locator('.page-chat-heading strong')).toBeVisible();
      await expect(side.getByRole('button', { name: 'Close (Esc)', exact: true })).toBeVisible();
      await capture(page, page.getByTestId('chat-panel'), `chat-${width}-${theme}`);
      // Chat's delivery states, as Colab composes them into the shared bubbles: the same words as a
      // thread's, and Check again beside them, centred on the line and a 44px target on a phone.
      const chat = page.getByTestId('chat-panel');
      for (const [state, label] of [
        ['waiting', 'Atlas is working on a reply'],
        ['held', 'Waiting for approval'],
        ['replied', ''],
        ['failed', 'Not delivered'],
        ['uncertain', 'Delivery unconfirmed'],
      ]) {
        await run(page, 'conversation', { surface: 'chat', state });
        const active = state === 'waiting' || state === 'held';
        const status = active ? agentStatus(chat) : chat.getByTestId('ask-state');
        const check = chat.getByRole('button', { name: text.askRecheck, exact: true });
        await expect(agentPlaceholder(chat)).toHaveCount(active ? 1 : 0);
        if (active) await expect(chat.getByTestId('ask-state')).toHaveCount(0);
        if (state === 'replied') {
          await expect(status).toHaveCount(0);
          await expect(check).toHaveCount(0);
          continue;
        }
        await expect(status).toHaveText(state === 'failed' ? `✕${label}` : label);
        if (state === 'failed') await expect(status.locator('.ask-state-mark')).toHaveText('✕');
        if (state === 'uncertain')
          await expect(chat.locator('.ask-supporting')).toHaveText(text.askUncertainAgain);
        if (state === 'uncertain') await capture(page, chat, `chat-${width}-${theme}-uncertain`);
        if (state === 'uncertain') {
          await expect(check).toHaveCount(0);
          await oneLine(chat, text.chatRetry, width);
          continue;
        }
        if (state !== 'waiting' && state !== 'held') continue;
        await expect(check).toBeEnabled();
        const c = (await check.boundingBox())!;
        if (active) {
          const row = (await agentPlaceholder(chat).boundingBox())!;
          expect(c.y + c.height).toBeLessThanOrEqual(row.y + 1);
        } else {
          const line = (await status.boundingBox())!;
          expect(Math.abs(line.y + line.height / 2 - c.y - c.height / 2)).toBeLessThan(1);
        }
        if (width === 390) {
          expect(c.width).toBeGreaterThanOrEqual(44);
          expect(c.height).toBeGreaterThanOrEqual(44);
        }
      }
      const surface = 'thread';
      await mount(page, surface);
      const window = page.getByTestId('comment-thread');
      await shell(window);
      // A thread's composer is Chat's, drawn the same.
      expect(await composerLook(window)).toEqual(chatComposer);
      const user = window.locator('.conversation-turn[data-turn-role="user"]');
      const agent = window.locator('.conversation-turn[data-turn-role="agent"]');
      await expect(user).toHaveCount(1);
      await expect(user.locator('.conversation-author')).toHaveText('You');
      await expect(user.locator('.conversation-body')).toHaveText(request);
      await flat(user);
      await onSurface(user);
      await expect(user).toHaveCSS('padding-left', '0px');
      computed[`${surface}-user`] = await styles(user);
      for (const [state, label] of [
        ['waiting', 'Sent'],
        ['held', 'Waiting for approval'],
        ['replied', ''],
        ['failed', 'Not delivered'],
        ['uncertain', 'Delivery unconfirmed'],
      ]) {
        await run(page, 'conversation', { surface, state });
        if (state === 'replied') {
          await expect(agent).toHaveCount(1);
          await flat(agent);
          // The rule between two turns of a thread belongs to the first.
          await expect(user).toHaveCSS('border-bottom-width', '1px');
          await onSurface(agent);
          await expect(agent.getByTestId('ask-reply')).toHaveText(reply);
          await expect(agent.getByTestId('ask-reply-attribution')).toHaveText('Atlas · 5m ago');
          computed[`${surface}-agent`] = await styles(agent);
          await expect(window.getByTestId('ask-state')).toHaveCount(0);
          // The person's status line stays reserved, empty, once the reply takes over (#5911).
          await expect(user.locator('.conversation-turn-status')).toHaveCount(1);
          await expect(user.locator('.conversation-turn-status')).toHaveText('');
          await expect(window.getByRole('button', { name: text.askRecheck })).toHaveCount(0);
        } else {
          await expect(agent).toHaveCount(0);
          const status = user.getByTestId('ask-state');
          await expect(status).toHaveText(label);
          if (state === 'waiting')
            await expect(status.locator('.ask-state-mark svg.lucide')).toBeHidden();
          else await expect(status.locator('.ask-state-mark svg.lucide')).toBeVisible();
          await expect(user.locator('header').getByTestId('ask-state')).toHaveCount(0);
          const placement = await user.evaluate((node) => {
            const main = node.querySelector('.conversation-main')!;
            const byline = main.querySelector('header')!;
            const body = main.querySelector('.conversation-body')!;
            const status = main.querySelector('.conversation-turn-status')!;
            const children = Array.from(main.children);
            return {
              order: [byline, body, status].map((child) => children.indexOf(child)),
              body: body.getBoundingClientRect().toJSON(),
              status: status.getBoundingClientRect().toJSON(),
            };
          });
          expect(placement.order[0]).toBeLessThan(placement.order[1]);
          expect(placement.order[1]).toBeLessThan(placement.order[2]);
          expect(placement.status.top).toBeGreaterThanOrEqual(placement.body.bottom);
          // The status starts where the text above it starts.
          expect(placement.status.left).toBeCloseTo(placement.body.left, 0);
          if (state === 'uncertain') {
            await expect(window.getByRole('button', { name: text.askRecheck })).toHaveCount(0);
            await oneLine(user, text.askAgain, width);
          }
          if (state === 'waiting' || state === 'held') {
            const group = user.locator('.conversation-status');
            const check = group.getByRole('button', { name: text.askRecheck });
            await expect(check).toBeEnabled();
            const s = (await status.boundingBox())!,
              c = (await check.boundingBox())!;
            expect(Math.abs(s.y + s.height / 2 - c.y - c.height / 2)).toBeLessThan(1);
            const u = (await user.boundingBox())!;
            expect(c.x + c.width).toBeLessThanOrEqual(u.x + u.width);
            await expect(check.locator('svg.lucide-rotate-cw')).toBeVisible();
            await expect(check).toHaveText('');
            if (width === 390) {
              expect(c.width).toBeGreaterThanOrEqual(44);
              expect(c.height).toBeGreaterThanOrEqual(44);
            }
          }
          if (state === 'uncertain')
            await expect(user.locator('.ask-supporting')).toHaveText(text.askUncertainAgain);
        }
        await expect(window.locator('script,img')).toHaveCount(0);
        // A turn leads with the shared round mark, the person's and the agent's alike. The agent's
        // name stays as the chip's text, without its icon.
        await expect(window.locator('.tmt-ui-avatar')).toHaveCount(state === 'replied' ? 2 : 1);
        await expect(
          window.locator('.conversation-turn .tmt-ui-avatar[aria-hidden="true"]'),
        ).toHaveCount(state === 'replied' ? 2 : 1);
        // The mark's kind follows the turn's role.
        await expect(
          window.locator('[data-turn-role="user"] .tmt-ui-avatar[data-kind="person"]'),
        ).toHaveCount(1);
        await expect(
          window.locator('[data-turn-role="agent"] .tmt-ui-avatar[data-kind="agent"]'),
        ).toHaveCount(state !== 'replied' ? 0 : 1);
        await expect(
          window.locator('[data-turn-role="agent"] .conversation-author .agent-chip'),
        ).toHaveCount(state === 'replied' ? 1 : 0);
        await expect(
          window.locator('[data-turn-role="agent"] .conversation-author .agent-chip-mark'),
        ).toHaveCount(0);
        expect(await run(page, 'proof')).toEqual({ sends: [], actions: [] });
        await capture(page, window, `${surface}-${width}-${theme}-${state}`);
      }
      // A lone turn ends the thread, so it has no rule; the rule runs between two (checked below).
      expect(computed['thread-user'].row['border-bottom']).toContain('0px');
      expect(computed['thread-agent'].row['border-left']).toContain('0px');
      await annotate(page);
      await shell(page.getByTestId('annotation-window'));
      await capture(page, page.getByTestId('annotation-window'), `annotate-${width}-${theme}`);
    });
  }
}

async function chatGeometry(window: Locator) {
  return window.evaluate((node) => {
    const rect = (element: Element) => element.getBoundingClientRect().toJSON();
    const find = (selector: string) => node.querySelector<HTMLElement>(selector)!;
    // Measure the same heading that remains fixed above the message history.
    const drawer = node.closest('.tmt-side-panel')!;
    const composer = find('.conversation-composer');
    const history = find('.conversation-messages');
    return {
      drawer: rect(drawer),
      header: rect(drawer.querySelector('.page-chat-heading')!),
      composer: rect(composer),
      field: rect(find('[role="combobox"]')),
      status: rect(find('.tmt-chat-composer-hint')),
      send: rect(find('.tmt-chat-composer-send')),
      history: rect(history),
      historyTop: history.scrollTop,
      historyOverflow: history.scrollHeight - history.clientHeight,
      outer: [drawer, node.parentElement!, node, composer].map((element) => ({
        top: element.scrollTop,
        overflow: element.scrollHeight - element.clientHeight,
      })),
      pageScroll: scrollY,
      viewport: { width: innerWidth, height: innerHeight },
    };
  });
}
function visibleChatComposer(geometry: Awaited<ReturnType<typeof chatGeometry>>) {
  for (const bounds of [
    geometry.header,
    geometry.composer,
    geometry.field,
    geometry.status,
    geometry.send,
  ]) {
    expect(bounds.top).toBeGreaterThanOrEqual(geometry.drawer.top);
    expect(bounds.bottom).toBeLessThanOrEqual(geometry.drawer.bottom);
    expect(bounds.left).toBeGreaterThanOrEqual(geometry.drawer.left);
    expect(bounds.right).toBeLessThanOrEqual(geometry.drawer.right);
    expect(bounds.top).toBeGreaterThanOrEqual(0);
    expect(bounds.bottom).toBeLessThanOrEqual(geometry.viewport.height);
    expect(bounds.left).toBeGreaterThanOrEqual(0);
    expect(bounds.right).toBeLessThanOrEqual(geometry.viewport.width);
  }
  for (const bounds of [geometry.field, geometry.status, geometry.send]) {
    expect(bounds.top).toBeGreaterThanOrEqual(geometry.composer.top);
    expect(bounds.bottom).toBeLessThanOrEqual(geometry.composer.bottom);
  }
  expect(geometry.history.top).toBeGreaterThanOrEqual(geometry.header.bottom - 1);
  expect(geometry.history.bottom).toBeLessThanOrEqual(geometry.composer.top + 1);
  for (const element of geometry.outer) {
    expect(element.overflow).toBeLessThanOrEqual(1);
    expect(element.top).toBe(0);
  }
}
for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`long Chat keeps its whole composer visible at ${width} ${theme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      await mount(page, 'chat');
      const window = page.getByTestId('chat-panel');
      const short = await chatGeometry(window);
      await run(page, 'scrollHistory');
      await expect(window.getByTestId('comment-entry')).toHaveCount(40);
      const history = window.locator('.conversation-messages');
      await expect
        .poll(() =>
          history.evaluate((node) => node.scrollHeight - node.clientHeight - node.scrollTop),
        )
        .toBeLessThanOrEqual(1);
      const long = await chatGeometry(window);
      visibleChatComposer(long);
      expect(long.composer.height).toBeCloseTo(short.composer.height, 1);
      expect(long.historyOverflow).toBeGreaterThan(0);
      await capture(page, window, `chat-composer-${width}-${theme}`);
      await history.evaluate((node) => {
        node.scrollTop = 150;
      });
      await expect.poll(() => history.evaluate((node) => node.scrollTop)).toBe(150);
      const scrolled = await chatGeometry(window);
      visibleChatComposer(scrolled);
      for (const key of ['header', 'composer', 'field', 'status', 'send'] as const)
        expect(scrolled[key]).toEqual(long[key]);
      expect(scrolled.outer).toEqual(long.outer);
      expect(scrolled.pageScroll).toBe(long.pageScroll);
      await page.setViewportSize({ width, height: 500 });
      const resized = await chatGeometry(window);
      visibleChatComposer(resized);
      expect(resized.composer.height).toBeCloseTo(long.composer.height, 1);
      expect(resized.history.height).toBeLessThan(long.history.height);
      expect(resized.historyOverflow).toBeGreaterThan(0);
      if (width === 390) {
        // The full-screen phone layout keeps its controls when history has no space.
        await page.setViewportSize({
          width,
          height: Math.ceil(resized.drawer.height - resized.history.height),
        });
        const minimum = await chatGeometry(window);
        await expect(page.locator('#ask-page-fixture .tmt-side-rail')).toBeHidden();
        await expect(page.locator('.tmt-ui-shell-open:visible')).toHaveCount(0);
        expect(minimum.drawer.top).toBe(0);
        expect(minimum.drawer.bottom).toBe(minimum.viewport.height);
        const close = page
          .locator('.page-chat-heading')
          .getByRole('button', { name: 'Close (Esc)', exact: true });
        await expect(close).toBeVisible();
        expect(
          await close.evaluate((button) => {
            const { x, y, width, height } = button.getBoundingClientRect();
            return button.contains(document.elementFromPoint(x + width / 2, y + height / 2));
          }),
        ).toBe(true);
        if (captureDir)
          await page.screenshot({ path: `${captureDir}/chat-minimum-${width}-${theme}.png` });
        visibleChatComposer(minimum);
        expect(minimum.composer.height).toBeCloseTo(long.composer.height, 1);
        expect(minimum.history.height).toBeLessThanOrEqual(1);
      }
    });

test('Check again has hover/focus detail and trusted keyboard activation below the message on each surface', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const surface of ['chat', 'thread'] as const)
    await test.step(`${surface}`, async () => {
      await page.setViewportSize({ width: 390, height: 900 });
      await mount(page, surface, 'waiting');
      const window = page.getByTestId(surface === 'chat' ? 'chat-panel' : 'comment-thread');
      const check = window.getByRole('button', { name: text.askRecheck, exact: true });
      const tooltip = window.locator('.conversation-status .tmt-ui-icon-action-tooltip');
      await check.hover();
      await expect(tooltip).toBeVisible();
      await expect(tooltip).toHaveText(text.askRecheck);
      await page.mouse.move(389, 899);
      await expect(tooltip).toBeHidden();
      await check.focus();
      await check.press('Tab');
      await page.keyboard.press('Shift+Tab');
      await expect(check).toBeFocused();
      await expect(tooltip).toBeVisible();
      await expect(tooltip).toHaveText(text.askRecheck);
      await check.press('Enter');
      expect((await run(page, 'proof')).actions).toEqual([
        'recheck:00000000-0000-4000-8000-000000000043',
      ]);
      expect((await run(page, 'proof')).sends).toEqual([]);
    });
});

/** The state, asking again and Abandon stand in one line, and the words below keep clear (#9404). */
async function oneLine(scope: Locator, again: string, width: number) {
  const box = async (part: Locator) => (await part.boundingBox())!;
  const state = await box(scope.getByTestId('ask-state'));
  const ask = await box(scope.getByRole('button', { name: again, exact: true }));
  const abandon = await box(scope.getByRole('button', { name: text.askAbandon, exact: true }));
  const words = await box(scope.locator('.ask-supporting'));
  const middle = state.y + state.height / 2;
  for (const part of [ask, abandon])
    expect(Math.abs(part.y + part.height / 2 - middle)).toBeLessThan(1.5);
  expect(state.x + state.width).toBeLessThanOrEqual(ask.x);
  expect(ask.x + ask.width).toBeLessThanOrEqual(abandon.x);
  expect(abandon.x + abandon.width).toBeLessThanOrEqual(width);
  expect(words.y - (abandon.y + abandon.height)).toBeGreaterThanOrEqual(4);
  if (width === 390) expect(Math.min(ask.width, ask.height)).toBeGreaterThanOrEqual(44);
}

test('Abandon on its way looks unavailable in Chat and in a thread (#8567)', async ({ page }) => {
  await showResolvedOn(page);
  for (const surface of ['chat', 'thread'] as const)
    await test.step(surface, async () => {
      await mount(page, surface, 'uncertain');
      const window =
        surface === 'chat' ? page.getByTestId('chat-panel') : page.getByTestId('comment-thread');
      const abandon = window.getByRole('button', { name: text.askAbandon });
      const look = () =>
        abandon.evaluate((node) => {
          const style = getComputedStyle(node);
          return [style.opacity, style.cursor];
        });
      await expect(abandon).toBeEnabled();
      expect(await look()).toEqual(['1', 'pointer']);
      await run(page, 'holdTracking');
      await abandon.click();
      await expect(abandon).toBeDisabled();
      expect(await look()).toEqual(['0.6', 'default']);
      await run(page, 'finishTracking');
    });
});

test('status copy preserves every ledger outcome and explicit trusted tracking actions', async ({
  page,
}) => {
  await showResolvedOn(page);
  await mount(page, 'thread', 'held');
  const window = page.getByTestId('comment-thread');
  const check = window.getByRole('button', { name: text.askRecheck });
  await check.evaluate((node) => node.dispatchEvent(new MouseEvent('click', { bubbles: true })));
  expect((await run(page, 'proof')).actions).toEqual([]);
  await check.click();
  await run(page, 'conversation', { surface: 'thread', state: 'uncertain' });
  await window.getByRole('button', { name: text.askAbandon }).click();
  expect((await run(page, 'proof')).actions).toEqual([
    'recheck:00000000-0000-4000-8000-000000000043',
    'abandon:00000000-0000-4000-8000-000000000043',
  ]);
  for (const [state, label, supporting] of [
    // The pending state is announced without painting a mark on the person's message.
    ['dispatching', 'Sending to your machine…', ''],
    ['accepted', 'Sent', ''],
    ['held', 'Waiting for approval', text.askHeld],
    ['timeout', 'Sent', ''],
    ['failed', 'Not delivered', text.askOperationFailed],
    ['refused', 'Not delivered', text.askRefused],
    ['cancelled', 'Not delivered', text.askCancelled],
    ['expired', 'Not delivered', text.askExpiredState],
    ['uncertain', 'Delivery unconfirmed', text.askUncertainAgain],
    ['abandoned', 'Tracking abandoned', text.askAbandoned],
    [
      'unavailable',
      'Result unavailable',
      `${text.askDeliveryAccepted} ${text.askFinalUnavailable}`,
    ],
  ]) {
    await run(page, 'conversation', { surface: 'thread', state });
    await expect(window.getByTestId('ask-state')).toHaveText(label);
    if (state === 'dispatching') {
      await expect(window.getByTestId('ask-state')).toHaveCSS('clip-path', 'inset(50%)');
      await expect(window.getByTestId('ask-state').locator('.tmt-ui-busy-mark')).toHaveCount(0);
    }
    if (['dispatching', 'accepted', 'timeout'].includes(state))
      await expect(
        window.getByTestId('ask-state').locator('.ask-state-mark svg.lucide'),
      ).toBeHidden();
    else
      await expect(
        window.getByTestId('ask-state').locator('.ask-state-mark svg.lucide'),
      ).toBeVisible();
    if (supporting) await expect(window.locator('.ask-supporting')).toHaveText(supporting);
    else await expect(window.locator('.ask-supporting')).toHaveCount(0);
    await expect(window.getByRole('button', { name: text.askRecheck })).toHaveCount(
      ['dispatching', 'accepted', 'held', 'timeout'].includes(state) ? 1 : 0,
    );
  }
  await run(page, 'conversation', { surface: 'thread', state: 'empty' });
  await expect(window.getByTestId('ask-reply')).toHaveAttribute('data-empty', 'true');
  await expect(window.getByText(text.askEmptyReply)).toBeVisible();
  await expect(window.getByTestId('ask-state')).toHaveCount(0);
  await expect(window.getByRole('button', { name: text.askRecheck })).toHaveCount(0);
  await page
    .locator(
      '.tmt-side-panel:not([hidden]) [role="tabpanel"]:not([hidden]):has(.discussion-region[data-panel="comments"]) .discussion-caption',
    )
    .getByRole('button', { name: text.threadResolve, exact: true })
    .click();
  await expect(page.getByTestId('discussion-state')).toContainText(text.threadResolved);
  expect((await run(page, 'proof')).sends).toEqual([]);
});

test('editable mention chips keep their original text in the confirmed discussion', async ({
  page,
}) => {
  await annotate(page);
  const window = page.getByRole('dialog', { name: 'Annotate selection' });
  const input = window.getByRole('combobox', { name: 'Message', exact: true });
  await input.fill('@');
  await page.getByRole('option').first().click();
  await input.press('End');
  await page.keyboard.type('Explain this. @someone');
  const token = input.locator('.agent-chip');
  await expect(token.locator('.agent-chip-name')).toHaveText('@Agent 1');
  await expect(token.getByRole('button', { name: /^Remove mention:/ })).toBeVisible();
  await expect(token).toHaveCSS('border-top-width', '1px');
  await expect(token).toHaveCSS('border-radius', '10px');
  await input.press('Enter');
  // The double publishes the admitted Ask attribution separately, like the signed own stream.
  await run(page, 'windowReply');
  const thread = discussionThread(page);
  await expect(thread).toHaveAttribute('data-layout', 'discussion');
  await expect(window).toHaveCount(0);
  await expect(thread.locator('.comment-body')).toHaveText('@Agent 1 Explain this. @someone');
  const sent = thread.locator('.comment-body .agent-chip');
  await expect(sent).toHaveCount(2);
  await expect(sent).toHaveText(['@Agent 1', '@someone']);
  await expect(sent.getByRole('button')).toHaveCount(0);
  // The discussion is there once the comment is stored; its agent is asked behind it (#9222).
  await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(1);
});

test('a long agent label wraps in the Chat placeholder without clipping or hiding Check again', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 900 });
  await mount(page, 'chat');
  const name = 'LongAgentLabel'.repeat(8);
  await run(page, 'conversation', { surface: 'chat', state: 'waiting', agentName: name });
  const chat = page.getByTestId('chat-panel');
  await run(page, 'conversationActivity', { kind: 'unknown' });
  await expect(agentStatus(chat)).toHaveText(`${name}'s activity is not reported`);
  await expect(chat.getByTestId('ask-state')).toHaveCount(0);
  await expect(agentPlaceholder(chat)).toHaveCSS('clip-path', 'inset(50%)');
  await run(page, 'conversationActivity', { kind: 'working' });
  const label = agentPlaceholder(chat).locator('.tmt-chat-bubble-meta');
  await expect(label).toContainText(name);
  await expect(label).toBeVisible();
  const geometry = await label.evaluate((node) => {
    const lines = document.createRange();
    lines.selectNodeContents(node.firstChild!);
    const style = getComputedStyle(node);
    const body = node
      .closest('.conversation-messages')!
      .querySelector('.tmt-chat-bubble-body')!
      .getBoundingClientRect();
    return {
      width: node.clientWidth,
      scroll: node.scrollWidth,
      top: node.getBoundingClientRect().top,
      bodyBottom: body.bottom,
      nameLines: lines.getClientRects().length,
      overflow: style.textOverflow,
    };
  });
  expect(geometry.nameLines).toBeGreaterThan(1);
  expect(geometry.scroll).toBeLessThanOrEqual(geometry.width + 1);
  expect(geometry.top).toBeGreaterThanOrEqual(geometry.bodyBottom);
  expect(geometry.overflow).not.toBe('ellipsis');
  await expect(chat.getByRole('button', { name: text.askRecheck, exact: true })).toBeInViewport();
  expect((await run(page, 'proof')).sends).toEqual([]);
});

/** The Comments region a selection's window lives in (#7026). */
const regionBox = (page: Page) =>
  commentsRegion(page)
    .locator('.discussion-region')
    .evaluate((node) => node.getBoundingClientRect().toJSON() as DOMRect);

async function windowGeometry(window: Locator) {
  return window.evaluate((node) => {
    const rect = (selector: string) =>
      node.querySelector(selector)!.getBoundingClientRect().toJSON();
    const history = node.querySelector<HTMLElement>('.conversation-messages')!;
    const quote = node.querySelector('.annotation-quote, .discussion-quote')!;
    const panel = node.closest('.comments-panel[data-view="discussion"]');
    const status = panel?.querySelector('.discussion-status');
    const area = panel?.getBoundingClientRect();
    // m3's unsent card keeps the panel's inset inside the region and draws its own rule (#7089).
    const holder = node.closest('.discussion-annotation');
    return {
      cardInset: holder ? parseFloat(getComputedStyle(holder).paddingLeft) : 0,
      cardRule: parseFloat(getComputedStyle(node).borderLeftWidth),
      window: node.getBoundingClientRect().toJSON(),
      quote: quote.getBoundingClientRect().toJSON(),
      discussion:
        panel && area && status
          ? {
              top:
                status.getBoundingClientRect().bottom +
                parseFloat(getComputedStyle(status).marginBottom),
              bottom: area.bottom,
              width:
                area.width -
                parseFloat(getComputedStyle(panel).paddingLeft) -
                parseFloat(getComputedStyle(panel).paddingRight),
            }
          : null,
      composer: rect('.conversation-composer'),
      field: rect('[role="combobox"]'),
      // The card's Comment, or the shared chat composer's Send once the window is a thread.
      send: rect('.message-toolbar-end [data-variant="primary"], .tmt-chat-composer-send'),
      history: rect('.conversation-messages'),
      scrollHeight: history.scrollHeight,
      clientHeight: history.clientHeight,
      quoteSpacing: parseFloat(getComputedStyle(quote).marginBottom),
      pageScroll: scrollY,
    };
  });
}

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`annotation content fit and shared window geometry at ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      const directory = process.env.COLAB_2134_CAPTURE_DIR;
      const record = async (window: Locator, state: string) => {
        await page.mouse.move(width - 1, 899);
        const geometry = await windowGeometry(window);
        if (directory) {
          mkdirSync(directory, { recursive: true });
          const name = `${width}-${theme}-${state}`;
          await page.screenshot({ path: `${directory}/${name}.png` });
          writeFileSync(`${directory}/${name}.json`, JSON.stringify(geometry, null, 2));
        }
        return geometry;
      };
      await annotate(page);
      const annotation = page.getByTestId('annotation-window');
      const short = await record(annotation, 'short-quote');
      const input = page
        .getByRole('dialog', { name: 'Annotate selection' })
        .getByRole('combobox', { name: 'Message', exact: true });
      await input.fill('A plain first turn.');
      await input.press('Enter');
      const continued = discussionThread(page);
      await expect(continued.getByTestId('comment-entry')).toHaveCount(1);
      await expect(annotation).toHaveCount(0);
      const firstSend = await windowGeometry(continued);
      const region = await regionBox(page);
      await expect(continued.getByRole('combobox', { name: 'Message', exact: true })).toHaveCSS(
        'font-size',
        '13px',
      );
      const newTurn = (await continued.getByTestId('comment-entry').boundingBox())!;
      // The attached thread has no whole-thread action row: measure the new turn itself.
      await expect(
        continued.locator('.conversation-message-content > .comment-actions'),
      ).toHaveCount(0);
      const turnSpacing = await continued.getByTestId('comment-entry').evaluate((node) => {
        const style = getComputedStyle(node);
        return parseFloat(style.marginTop) + parseFloat(style.marginBottom);
      });

      expect(firstSend.field.height).toBe(short.field.height);
      await backToComments(page).click();
      await openCard(page);
      const reopened = await windowGeometry(continued);
      expect(reopened.field).toEqual(firstSend.field);
      expect(reopened.composer).toEqual(firstSend.composer);

      await annotate(page);
      const longQuote = 'This selected passage must scroll inside the annotation window. '
        .repeat(50)
        .trim();
      await page
        .getByRole('dialog', { name: 'Annotate selection' })
        .getByRole('button', { name: 'Cancel', exact: true })
        .click();
      // A script-free edit reaches the open frame in place (#5022).
      await run(
        page,
        'change',
        `<p id="selected" style="margin:0;font:14px/1.5 sans-serif">${longQuote}</p>`,
      );
      await expect(
        page.frameLocator('#ask-page-fixture iframe').locator('#selected'),
      ).toContainText('This selected passage');
      await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
      await page
        .frameLocator('#ask-page-fixture iframe')
        .locator('#selected')
        .evaluate((node) => {
          const range = node.ownerDocument.createRange();
          range.selectNodeContents(node);
          const selection = node.ownerDocument.getSelection()!;
          selection.removeAllRanges();
          selection.addRange(range);
          node.ownerDocument.defaultView!.focus();
        });
      // The long selection ends below this viewport. Alt+Enter opens a bounded
      // annotation without clicking an offscreen selection affordance.
      await page.keyboard.press('Alt+Enter');
      await expect(annotation).toBeVisible();
      await expect(annotation.locator('.annotation-quote')).toHaveAttribute('title', longQuote);
      const long = await record(annotation, 'long-quote');
      const history = annotation.locator('.conversation-messages');
      await history.evaluate((node) => {
        node.scrollTop = node.scrollHeight;
      });
      const scrolled = await windowGeometry(annotation);

      // The unsent card and the canonical discussion each have their own inset.
      // The quote is a compact footer hint; it never duplicates the long source in history.
      expect(short.history.height).toBe(0);
      // Unsent, the window fits its content at the top of Comments; from its first send it takes the
      // region like a selected thread (#7026, #4144): its box is the region's.
      // The unsent card keeps the panel's inset from the region's edges (m3, #7089).
      expect(short.cardInset).toBeGreaterThan(0);
      expect(short.window.top).toBeCloseTo(region.top + short.cardInset, 0);
      expect(short.window.bottom).toBeLessThan(region.bottom);
      expect(firstSend.window.top).toBe(firstSend.discussion!.top);
      expect(firstSend.window.bottom).toBe(region.bottom);
      expect(firstSend.window.width).toBe(firstSend.discussion!.width);
      expect(firstSend.history.height).toBeGreaterThanOrEqual(newTurn.height + turnSpacing);
      expect(long.scrollHeight).toBeLessThanOrEqual(long.clientHeight + 1);
      // A long quote's unsent card keeps the same inset and stays inside the region (#7089).
      expect(long.window.top).toBeCloseTo(region.top + long.cardInset, 0);
      expect(long.window.bottom).toBeLessThanOrEqual(region.bottom + 0.5);
      for (const bounds of [long.field, long.send]) {
        expect(bounds.top).toBeGreaterThanOrEqual(long.window.top);
        expect(bounds.bottom).toBeLessThanOrEqual(long.window.bottom);
      }
      expect(scrolled.field).toEqual(long.field);
      expect(scrolled.send).toEqual(long.send);
      expect(scrolled.pageScroll).toBe(long.pageScroll);
    });

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`a new thread opens its canonical discussion on first Send at ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      await page.goto(fixturePage);
      await run(page, 'mount');
      await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
      await run(
        page,
        'change',
        '<div style="height:600px"></div><p id="selected">Exact selected text</p>',
      );
      // A script-free edit reaches the open frame in place (#5022).
      await expect
        .poll(() =>
          page
            .frameLocator('#ask-page-fixture iframe')
            .locator('#selected')
            .evaluate((node: HTMLElement) => node.offsetTop),
        )
        .toBeGreaterThan(500);
      await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
      const selected = page.frameLocator('#ask-page-fixture iframe').locator('#selected');
      await selected.evaluate((node) => {
        const range = node.ownerDocument.createRange();
        range.selectNodeContents(node);
        const selection = node.ownerDocument.getSelection()!;
        selection.removeAllRanges();
        selection.addRange(range);
      });
      await page.getByTestId('selection-ask').click();
      const dialog = page.getByRole('dialog', { name: 'Annotate selection' });
      const window = dialog.locator('.conversation-window');
      const before = await windowGeometry(window);
      const selection = (await selected.boundingBox())!;
      const input = dialog.getByRole('combobox', { name: 'Message', exact: true });
      await input.fill('First turn above the selection.');
      await input.press('Enter');
      const thread = discussionThread(page);
      await expect(thread.getByTestId('comment-entry')).toHaveCount(1);
      await expect(dialog).toHaveCount(0);
      await expect(thread.getByRole('combobox', { name: 'Message', exact: true })).toBeFocused();
      const after = await windowGeometry(thread);
      const region = await regionBox(page);
      const directory = process.env.COLAB_2134_CAPTURE_DIR;
      if (directory) {
        mkdirSync(directory, { recursive: true });
        await page.mouse.move(width - 1, 899);
        const name = `${width}-${theme}-above-first-send`;
        await page.screenshot({ path: `${directory}/${name}.png` });
        writeFileSync(
          `${directory}/${name}.json`,
          JSON.stringify({ before, after, selection }, null, 2),
        );
      }
      // It leads Comments (#7026, m3), on a phone's sheet too: unsent it fits its content at the
      // region's top; from its first send it takes the whole region (#4144).
      expect(before.cardInset).toBeGreaterThan(0);
      expect(before.window.top).toBeCloseTo(region.top + before.cardInset, 0);
      expect(before.window.bottom).toBeLessThan(region.bottom);
      expect(after.window.top).toBe(after.discussion!.top);
      expect(after.window.bottom).toBe(region.bottom);
      expect(after.window.width).toBe(after.discussion!.width);
      expect(after.field.height).toBe(before.field.height);
      await backToComments(page).click();
      await openCard(page);
      const reopened = await windowGeometry(thread);
      expect(reopened.field).toEqual(after.field);
      expect(reopened.composer).toEqual(after.composer);
      expect(after.pageScroll).toBe(before.pageScroll);
    });

for (const width of [1440, 390]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`verified reply keeps one look, running or finished, without remount at ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      for (const surface of ['chat', 'thread'] as const) {
        await mount(page, surface, 'replied');
        const window = page.getByTestId(surface === 'chat' ? 'chat-panel' : 'comment-thread');
        const agent = window.getByRole('article', { name: 'Agent reply', exact: true });
        await expect(agent).toHaveCount(1);
        const editor = window.locator('[contenteditable="true"]');
        const retained = await agent.elementHandle();
        await expect(agent).not.toHaveAttribute('data-running-driver');
        await expect(agent.locator('.agent-chip-driver')).toHaveCount(0);
        // The turn's avatar names the agent in Chat and in a thread, so the chip's icon is gone.
        await expect(agent.locator('.agent-chip .lucide-bot')).toHaveCount(0);
        await expect(agent.getByTestId('ask-reply')).toHaveText(reply);
        await editor.focus();
        await capture(page, window, `reply-${surface}-finished-${width}-${theme}`);
        // A running driver is observed but never shown: the reply looks the same running or finished,
        // in Chat and in an annotation thread (#4111).
        const edge = () =>
          agent.evaluate((node) => {
            const style = getComputedStyle(node);
            return `${style.borderLeftWidth} ${style.borderLeftStyle} ${style.borderLeftColor}`;
          });
        const finishedEdge = await edge();
        for (const driver of ['claude', 'codex'] as const) {
          await run(page, 'driverObservation', { driver, held: true });
          await run(page, 'settleDriverObservation');
          if (surface === 'chat') await expect(agentPlaceholder(window)).toHaveCount(1);
          await expect(agent).not.toHaveAttribute('data-running-driver');
          await expect(agent.locator('.agent-chip-driver')).toHaveCount(0);
          expect(await edge()).toBe(finishedEdge);
          await expect(agent.locator('.agent-chip svg')).toHaveCount(0);
          // Chat names the agent in the shared bubble's name line (#7026); a thread keeps its chip.
          if (surface === 'chat')
            await expect(agent.locator('.tmt-chat-bubble-meta')).toHaveText(/^\S.* · \S+/);
          else {
            await expect(agent.locator('.agent-chip-name')).toHaveCSS('font-weight', '500');
            await flat(agent);
          }
          expect(await agent.evaluate((node, retained) => node === retained, retained)).toBe(true);
          await expect(editor).toBeFocused();
          await capture(page, window, `reply-${surface}-${driver}-${width}-${theme}`);
          await run(page, 'conversation', {
            surface,
            state: 'replied',
            agentName: 'A very long agent name with words and unbrokenSuffix'.repeat(3),
          });
          await shell(window);
          const overflow = await agent.evaluate((node) => node.scrollWidth - node.clientWidth);
          expect(overflow).toBeLessThanOrEqual(1);
          expect(await edge()).toBe(finishedEdge);
          expect(await agent.evaluate((node, retained) => node === retained, retained)).toBe(true);
          await expect(editor).toBeFocused();
          await capture(page, window, `reply-${surface}-${driver}-long-${width}-${theme}`);
        }
        for (const options of [
          {},
          { driver: 'claude', mismatch: 'machine' },
          { driver: 'codex', mismatch: 'agent' },
          { driver: 'claude', failed: true },
        ]) {
          await run(page, 'driverObservation', options);
          await expect(agent).not.toHaveAttribute('data-running-driver');
          await expect(agent.locator('.agent-chip-driver')).toHaveCount(0);
          await expect(agent.locator('.agent-chip .lucide-bot')).toHaveCount(0);
          expect(await agent.evaluate((node, retained) => node === retained, retained)).toBe(true);
          await expect(editor).toBeFocused();
        }
        await run(page, 'driverObservation', { driver: 'claude' });
        await expect(agent).not.toHaveAttribute('data-running-driver');
        expect(await edge()).toBe(finishedEdge);
        await run(page, 'driverClient', { enabled: true, held: true, driver: 'codex' });
        await run(page, 'settleDriverObservation');
        await expect(agent).not.toHaveAttribute('data-running-driver');
        expect(await edge()).toBe(finishedEdge);
        expect(await agent.evaluate((node, retained) => node === retained, retained)).toBe(true);
        await expect(editor).toBeFocused();
        await run(page, 'driverObservation', {});
        // Hostile authored body/name contain driver vocabulary and markup, without authority.
        await run(page, 'conversation', {
          surface,
          state: 'replied',
          agentName: 'claude codex <b data-running-driver="codex">',
          message: 'runningDriver=claude <style>.conversation-turn{color:red}</style>',
          reply:
            'claude codex <b data-running-driver=codex> <style>.conversation-turn{color:red}</style>',
        });
        await expect(agent).not.toHaveAttribute('data-running-driver');
        await expect(
          agent.locator(surface === 'chat' ? '.tmt-chat-bubble-meta' : '.conversation-author'),
        ).toContainText('claude codex <b data-running-driver="codex">');
        await expect(
          window.locator(
            '.conversation-body style, .conversation-body script, .conversation-body img',
          ),
        ).toHaveCount(0);
        await expect(agent.getByTestId('ask-reply')).toHaveText(
          'claude codex <b data-running-driver=codex> <style>.conversation-turn{color:red}</style>',
        );
        expect(await agent.evaluate((node, retained) => node === retained, retained)).toBe(true);
        await expect(editor).toBeFocused();
      }
    });
  }
}

for (const [width, theme] of [
  [1440, 'light'],
  [390, 'dark'],
] as const)
  test(`Chat polish keeps identity, day boundaries and controls at ${width} ${theme}`, async ({
    page,
  }) => {
    // Keep five-minute-old fixture messages on Today, including CI runs near midnight.
    await page.clock.setFixedTime(new Date(2026, 9, 23, 12));
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ colorScheme: theme });
    await page.addInitScript((theme) => {
      document.documentElement.dataset.theme = theme;
    }, theme);
    await page.goto(fixturePage);
    await run(page, 'mount', { attachments: true, creator: true });
    await run(page, 'chatPolish', 'empty');
    await (await pageAction(page.locator('#ask-page-fixture'), 'Chat')).click();
    const panel = page.getByTestId('chat-panel');
    await expect(
      page
        .locator('.tmt-side-panel[aria-label="Page panel"]')
        .getByRole('button', { name: 'Close (Esc)', exact: true }),
    ).toBeVisible();
    await expect(panel.locator('.chat-empty h3')).toHaveText(text.chatEmpty);
    await expect(panel.locator('.chat-empty p')).toHaveText(text.chatEmptyHint);
    await capture(page, panel, `chat-polish-empty-${width}-${theme}`);
    await run(page, 'chatPolish', 'messages');
    await expect(panel.locator('.chat-day')).toHaveCount(2);
    await expect(panel.locator('.chat-day').last()).toHaveText(text.chatToday);
    // Chat turns are the shared chat bubbles (#7026): another person and the agent on one side with
    // their names, the viewer's own on the other, named for assistive technology only.
    const bubbles = panel.locator('.tmt-chat-bubble');
    await expect(bubbles).toHaveCount(3);
    expect(
      await bubbles.evaluateAll((nodes) => nodes.map((node) => node.getAttribute('data-side'))),
    ).toEqual(['agent', 'own', 'agent']);
    await expect(bubbles.nth(0).locator('.tmt-chat-bubble-meta')).toContainText('Pat');
    await expect(bubbles.nth(1).locator('.tmt-ui-visually-hidden')).toContainText('You');
    await expect(bubbles.nth(2).locator('.tmt-chat-bubble-meta')).toContainText('Atlas');
    for (const bubble of await bubbles.all())
      await expect(bubble.locator('time')).toHaveAttribute('datetime', /^\d{4}-\d\d-\d\dT/);
    await expect(panel.getByTestId('ask-state')).toHaveCount(0);
    await capture(page, panel, `chat-polish-messages-${width}-${theme}`);
    await run(page, 'chatPolish', 'failed');
    await expect(panel.getByTestId('ask-state')).toContainText('✕Not delivered');
    await expect(panel.getByRole('button', { name: text.chatRetry, exact: true })).toBeVisible();
    await capture(page, panel, `chat-polish-failed-${width}-${theme}`);
    const input = panel.getByRole('combobox', { name: 'Message', exact: true });
    await input.fill('A comment without a recipient.');
    await expect(panel.locator('.annotation-hint[role="status"]')).toContainText(
      `${text.recipientCommentOnly}${text.messageNoAgentEnterSend}`,
    );
    await capture(page, panel, `chat-polish-comment-${width}-${theme}`);
    // Lexical admits the selection through trusted editing keys.
    await input.press('ControlOrMeta+A');
    await input.press('Backspace');
    await expect(input).toHaveText('');
    await input.pressSequentially('@A');
    await page.getByRole('option').first().click();
    await expect(panel.locator('.annotation-hint[role="status"]')).toContainText('Send to ');
    await expect(panel.locator('.annotation-hint[role="status"]')).not.toContainText(
      `${text.recipientCommentOnly}${text.messageNoAgentEnterSend}`,
    );
    await capture(page, panel, `chat-polish-recipient-${width}-${theme}`);
    await panel.getByTestId('attachment-input').setInputFiles([
      { name: 'notes.txt', mimeType: 'text/plain', buffer: Buffer.from('Notes') },
      { name: 'plan.txt', mimeType: 'text/plain', buffer: Buffer.from('Plan') },
      { name: 'review.txt', mimeType: 'text/plain', buffer: Buffer.from('Review') },
    ]);
    await expect(panel.getByTestId('attachment-chip')).toHaveCount(3);
    await capture(page, panel, `chat-polish-pending-${width}-${theme}`);
    expect(await run(page, 'proof')).toEqual({ sends: [], actions: [] });
  });

for (const [width, theme] of [
  [1440, 'light'],
  [390, 'dark'],
] as const)
  test(`archived empty Chat has no @ invitation ${width} ${theme}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ colorScheme: theme });
    await page.goto(fixturePage);
    await run(page, 'mount');
    await run(page, 'chatPolish', 'empty');
    await (await pageAction(page.locator('#ask-page-fixture'), 'Chat')).click();
    const chat = page.getByTestId('chat-panel');
    await expect(chat.getByText(text.chatEmptyHint, { exact: true })).toBeVisible();
    await run(page, 'archive');
    await expect(page.locator('#ask-page-fixture .status')).toContainText(text.archiveReadOnly);
    await expect(chat.locator('.chat-empty h3')).toHaveText(text.chatEmpty);
    await expect(chat.getByText(text.chatEmptyHint, { exact: true })).toHaveCount(0);
    await expect(chat.getByRole('combobox')).toHaveCount(0);
    expect(await run(page, 'proof')).toEqual({ sends: [], actions: [] });
  });

/** Core's message state as Remote carries it (#4317); the wording is Core's own. */
const core = (
  state: string,
  code: string,
  text: string,
  extra: { remainingMs?: number; canSendNow?: boolean } = {},
) => ({
  state,
  reason: { code, text },
  latestMs: extra.remainingMs === undefined ? null : 1_700_000_000_000 + extra.remainingMs,
  remainingMs: extra.remainingMs ?? null,
  canSendNow: extra.canSendNow ?? false,
});
test("Core's message state replaces the Sent line and counts down on each surface and theme", async ({
  page,
}) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const surface of ['chat', 'thread'] as const)
    for (const theme of ['light', 'dark'] as const)
      await test.step(`${surface} ${theme}`, async () => {
        await page.setViewportSize({ width: 1440, height: 900 });
        await page.emulateMedia({ colorScheme: theme, reducedMotion: 'no-preference' });
        await mount(page, surface);
        await page.evaluate((theme) => {
          document.documentElement.dataset.theme = theme;
        }, theme);
        const window =
          surface === 'chat' ? page.getByTestId('chat-panel') : page.getByTestId('comment-thread');
        const status = window.getByTestId('ask-state');
        await expect(surface === 'chat' ? agentStatus(window) : status).toHaveText(
          surface === 'chat' ? 'Atlas is working on a reply' : 'Sent',
        );
        const before = await run(page, 'proof');
        for (const [state, expected, mark] of [
          [
            core('sent', 'waiting_for_delivery', 'waiting for delivery', { canSendNow: true }),
            'Waiting for delivery',
            '○',
          ],
          [
            core(
              'batched',
              'held_to_save_usage',
              'batched to save usage, sends when the agent finishes this turn',
              { remainingMs: 151_000, canSendNow: true },
            ),
            /^\s?Batched to save usage, sends when the agent finishes this turn · in 2:[0-5]\d$/,
            'dashed',
          ],
          [core('delivered', 'reached_the_agent', 'delivered'), 'Delivered', '✓'],
          [
            core('working', 'agent_working', 'the agent has started on it'),
            'The agent has started on it',
            '',
          ],
          [
            core(
              'unconfirmed',
              'handed_over',
              'handed to the agent, delivery unconfirmed, do not resend',
            ),
            'Handed to the agent, delivery unconfirmed, do not resend',
            '?',
          ],
          [
            core('not_sent', 'unreachable', 'not sent, the agent could not be reached'),
            'Not sent, the agent could not be reached',
            '✕',
          ],
        ] as const) {
          await run(page, 'conversationMessageState', { state });
          if (surface === 'chat' && state.state !== 'not_sent' && state.state !== 'unconfirmed') {
            const label =
              state.state === 'working'
                ? 'Atlas is working on a reply'
                : state.reason.text[0].toUpperCase() + state.reason.text.slice(1);
            await expect(agentStatus(window)).toHaveText(label);
            if (state.state === 'batched')
              await expect(agentPlaceholder(window).locator('.tmt-chat-bubble-meta')).toHaveText(
                /^Atlas · in 2:[0-5]\d$/,
              );
            await expect(status).toHaveCount(0);
            await expect(
              window.getByRole('button', { name: text.askRecheck, exact: true }),
            ).toHaveCount(1);
            await expect(
              window.getByRole('button', { name: text.sendNow, exact: true }),
            ).toHaveCount(state.canSendNow ? 1 : 0);
            continue;
          }
          await expect(window.locator('.tmt-chat-typing')).toHaveCount(0);
          const line = status.locator('.agent-activity');
          await expect(line).toHaveAttribute('data-message-state', state.state);
          if (typeof expected === 'string') await expect(status).toContainText(expected);
          else await expect(status).toHaveText(expected);
          // ◌ is drawn from the icon set, at the size of the ○ beside it: no text glyph to fall back.
          if (mark === 'dashed') {
            const dashed = line.locator('.agent-activity-mark > svg.agent-activity-dashed');
            await expect(dashed).toHaveCount(1);
            const [circle, box] = await Promise.all([
              dashed.boundingBox(),
              line.locator('.agent-activity-mark').boundingBox(),
            ]);
            expect(circle!.width).toBeGreaterThanOrEqual(8);
            expect(circle!.width).toBeLessThanOrEqual(12);
            expect(box!.height).toBeLessThan(24);
          } else if (mark) await expect(line.locator('.agent-activity-mark')).toHaveText(mark);
          // Check again re-reads the state and never resends; it is not offered beside "do not resend".
          await expect(window.getByRole('button', { name: text.askRecheck })).toHaveCount(
            state.state === 'unconfirmed' ? 0 : 1,
          );
          await expect(line.locator('.agent-activity-spinner')).toHaveCount(
            state.state === 'working' ? 1 : 0,
          );
          // Core's wording is drawn as text; the one action beside it is Send now, and only when Core
          // says the message may be sent now (#4136).
          await expect(window.getByRole('button', { name: /send now/i })).toHaveCount(
            state.canSendNow ? 1 : 0,
          );
          const captures = process.env.COLAB_ACTIVITY_CAPTURE_DIR;
          if (captures) {
            mkdirSync(captures, { recursive: true });
            await page.screenshot({
              path: `${captures}/message-state-${surface}-${theme}-${state.state}.png`,
            });
          }
        }
        // A countdown ticks by itself, from the remainder Core gave when the page read it.
        await run(page, 'conversationMessageState', {
          state: core(
            'batched',
            'held_to_save_usage',
            'batched to save usage, sends when the agent finishes this turn',
            { remainingMs: 151_000 },
          ),
        });
        const countdown =
          surface === 'chat' ? agentPlaceholder(window).locator('.tmt-chat-bubble-meta') : status;
        await expect(countdown).toContainText('· in 2:');
        const first = await countdown.textContent();
        await expect.poll(async () => countdown.textContent()).not.toBe(first);
        // It never goes below zero.
        await run(page, 'conversationMessageState', {
          state: core(
            'batched',
            'held_to_save_usage',
            'batched to save usage, sends when the agent finishes this turn',
            { remainingMs: 1_000 },
          ),
          ageMs: 60_000,
        });
        await expect(countdown).toContainText('· in 0:00');
        await run(page, 'conversationMessageState', {});
        await expect(surface === 'chat' ? agentStatus(window) : status).toHaveText(
          surface === 'chat' ? 'Atlas is working on a reply' : 'Sent',
        );
        expect(await run(page, 'proof')).toEqual(before);
      });
});

// Send now (#4136): the button is Core's answer (`canSendNow`) and nothing else, one ask per press.
const asked = (code: string) => ({
  state: 'batched',
  reason: {
    code: 'held_to_save_usage',
    text: 'batched to save usage, sends when the agent finishes this turn',
  },
  latestMs: 1_700_000_150_000,
  remainingMs: 151_000,
  canSendNow: code === 'sendable',
});
const sendNowButton = (window: Locator) =>
  window.getByRole('button', { name: /^(Send now|Try again)$/ });
test('Send now is offered only when Core says the message may be sent now, on each surface', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const surface of ['chat', 'thread'] as const)
    await test.step(`${surface}`, async () => {
      await page.setViewportSize({ width: 1440, height: 900 });
      await mount(page, surface);
      const window =
        surface === 'chat' ? page.getByTestId('chat-panel') : page.getByTestId('comment-thread');
      for (const [state, offered] of [
        [core('sent', 'waiting_for_delivery', 'waiting for delivery', { canSendNow: true }), true],
        [asked('sendable'), true],
        [
          core('not_sent', 'unreachable', 'not sent, the agent could not be reached', {
            canSendNow: true,
          }),
          true,
        ],
        // Core says no: delivered, working, unconfirmed, and any device that is not the owner's.
        [core('delivered', 'reached_the_agent', 'delivered'), false],
        [core('working', 'agent_working', 'the agent has started on it'), false],
        [
          core(
            'unconfirmed',
            'handed_over',
            'handed to the agent, delivery unconfirmed, do not resend',
          ),
          false,
        ],
        [
          core('sent', 'waiting_for_delivery', 'waiting for delivery', { canSendNow: false }),
          false,
        ],
        [asked('not-owner'), false],
      ] as const) {
        await run(page, 'conversationMessageState', { state });
        const inTail =
          surface === 'chat' && state.state !== 'unconfirmed' && state.state !== 'not_sent';
        const status = inTail ? agentStatus(window) : window.getByTestId('ask-state');
        if (inTail && state.state === 'working')
          await expect(status).toHaveText('Atlas is working on a reply');
        else
          await expect(status).toContainText(
            state.reason.text[0].toUpperCase() + state.reason.text.slice(1),
          );
        await expect(sendNowButton(window)).toHaveCount(offered ? 1 : 0);
      }
      // No state at all (an older Remote): the line it always was, and no button.
      await run(page, 'conversationMessageState', {});
      await expect(
        surface === 'chat' ? agentStatus(window) : window.getByTestId('ask-state'),
      ).toHaveText(surface === 'chat' ? 'Atlas is working on a reply' : 'Sent');
      await expect(sendNowButton(window)).toHaveCount(0);
    });
});

test("Send now never appears beside Colab's own approval hold, on each surface", async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const surface of ['chat', 'thread'] as const)
    await test.step(`${surface}`, async () => {
      await page.setViewportSize({ width: 1440, height: 900 });
      await mount(page, surface, 'held');
      const window =
        surface === 'chat' ? page.getByTestId('chat-panel') : page.getByTestId('comment-thread');
      const held = surface === 'chat' ? agentStatus(window) : window.getByTestId('ask-state');
      await expect(held).toHaveText(text.askApproval);
      await run(page, 'conversationMessageState', { state: asked('sendable') });
      await expect(held).toHaveText(text.askApproval);
      await expect(sendNowButton(window)).toHaveCount(0);
      expect(await run(page, 'proof')).toMatchObject({ actions: [] });
    });
});

test('one press asks once and holds the button until it is over, on each surface', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const surface of ['chat', 'thread'] as const)
    await test.step(`${surface}`, async () => {
      await page.setViewportSize({ width: 1440, height: 900 });
      await mount(page, surface);
      const window =
        surface === 'chat' ? page.getByTestId('chat-panel') : page.getByTestId('comment-thread');
      await run(page, 'conversationMessageState', { state: asked('sendable') });
      const button = window.getByRole('button', { name: text.sendNow });
      await expect(button).toBeEnabled();
      await run(page, 'holdTracking');
      await button.click();
      await expect(button).toBeDisabled();
      // A second press while it is in flight asks nobody.
      await button.click({ force: true });
      await button.press('Enter', { noWaitAfter: true }).catch(() => {});
      let proof = (await run(page, 'proof')) as { actions: string[] };
      expect(proof.actions.filter((action) => action.startsWith('sendNow:'))).toHaveLength(1);
      await run(page, 'finishTracking');
      await expect(button).toBeEnabled();
      proof = (await run(page, 'proof')) as { actions: string[] };
      expect(proof.actions.filter((action) => action.startsWith('sendNow:'))).toHaveLength(1);
    });
});

test("what a Send now came to is drawn from Core's code, as text, on each surface", async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const surface of ['chat', 'thread'] as const)
    await test.step(`${surface}`, async () => {
      await page.setViewportSize({ width: 1440, height: 900 });
      await mount(page, surface);
      const window =
        surface === 'chat' ? page.getByTestId('chat-panel') : page.getByTestId('comment-thread');
      const status = surface === 'chat' ? agentStatus(window) : window.getByTestId('ask-state');
      const show = (sendNow: unknown) =>
        run(page, 'conversationMessageState', { state: asked('sendable'), sendNow });
      // On its way: the line says so, with the spinner, and the button is disabled.
      await show({ phase: 'sending' });
      await expect(status).toHaveText(text.sendNowSending);
      if (surface === 'chat') {
        await expect(status.locator('.tmt-chat-typing-dots > span')).toHaveCount(3);
        await expect(window.getByTestId('ask-state')).toHaveCount(0);
      } else await expect(status.locator('.agent-activity-spinner')).toHaveCount(1);
      await expect(window.getByRole('button', { name: text.sendNow })).toBeDisabled();
      // Core refused with its own sentence: drawn as it is, whatever the code; Colab keeps no table of
      // codes. The button reads Try again and Check again stays beside it.
      for (const [reason, reasonText] of [
        ['SEND_NOW_UNREACHABLE', 'Could not send now: the agent could not be reached'],
        [
          'SEND_NOW_NOT_ALLOWED',
          'Could not send now: only its sender or the owner can send it early',
        ],
        // A code Colab has never heard of still shows Core's sentence, never the bare code.
        ['A_CODE_FROM_A_NEWER_CORE', 'Could not send now: a sentence from a newer Core'],
      ] as const) {
        await show({ phase: 'outcome', outcome: 'refused', reason, reasonText });
        await expect(status).toContainText(reasonText);
        await expect(status).not.toContainText('Batched to save usage');
        await expect(status).not.toContainText(reason);
        await expect(window.getByRole('button', { name: text.sendNowTryAgain })).toBeEnabled();
        await expect(window.getByRole('button', { name: text.askRecheck })).toHaveCount(1);
      }
      // Core's sentence is text, never markup.
      await show({
        phase: 'outcome',
        outcome: 'refused',
        reason: 'SEND_NOW_UNREACHABLE',
        reasonText: '<img src=x onerror=alert(1)> Could not send now',
      });
      await expect(status).toContainText('<img src=x onerror=alert(1)> Could not send now');
      await expect(status.locator('img')).toHaveCount(0);
      // Remote's own refusal of a device that did not send it has no Core sentence: Colab's one.
      await show({ phase: 'outcome', outcome: 'refused', reason: 'REMOTE_SCOPE_DENIED' });
      await expect(status).toContainText(
        'Could not send now: only the browser that sent it can send it early',
      );
      // No sentence and no code Colab knows: the one general line, never the bare code.
      for (const reason of [
        'SEND_NOW_UNREACHABLE',
        'A_CODE_FROM_A_NEWER_CORE',
        undefined,
      ] as const) {
        await show({ phase: 'outcome', outcome: 'refused', ...(reason ? { reason } : {}) });
        await expect(status).toContainText('Could not send now. It stays batched.');
        await expect(status).not.toContainText(reason ?? 'SEND_NOW_');
      }
      // It may have been typed: Core's sentence when it has one (DELIVERY_UNCERTAIN), else Colab's.
      // No button to ask again either way, Check again stays.
      await show({
        phase: 'outcome',
        outcome: 'unconfirmed',
        reason: 'DELIVERY_UNCERTAIN',
        reasonText: 'It may have been sent. Delivery is not confirmed, so do not send it again.',
      });
      await expect(status).toContainText(
        'It may have been sent. Delivery is not confirmed, so do not send it again.',
      );
      await expect(sendNowButton(window)).toHaveCount(0);
      await show({ phase: 'outcome', outcome: 'unconfirmed' });
      await expect(status).toContainText(text.sendNowUnconfirmed);
      await expect(status).toBeInViewport();
      expect(await status.evaluate((node) => node.getBoundingClientRect().width)).toBeGreaterThan(
        1,
      );
      await expect(
        status.locator('xpath=ancestor::*[contains(@class,"tmt-ui-visually-hidden")]'),
      ).toHaveCount(0);
      await expect(sendNowButton(window)).toHaveCount(0);
      await expect(window.getByRole('button', { name: text.askRecheck })).toHaveCount(1);
      // Remote could not ask or answer: nothing typed, so it can be tried again.
      await show({ phase: 'outcome', outcome: 'unavailable' });
      await expect(status).toContainText('Your machine did not answer. Nothing was sent.');
      await expect(window.getByRole('button', { name: text.sendNowTryAgain })).toBeEnabled();
      // The outcome goes with the state it was reported for.
      await run(page, 'conversationMessageState', {
        state: core('delivered', 'reached_the_agent', 'delivered'),
      });
      await expect(status).toContainText('Delivered');
      await expect(sendNowButton(window)).toHaveCount(0);
    });
});

// Captures for the look (#4136), written only when asked for: a batched message with Send now, in
// flight, after the state is read again, refused with its reason, possibly typed, and unanswered.
for (const surface of ['chat', 'thread'] as const)
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark'] as const)
      test(`Send now looks: ${surface} ${width} ${theme}`, async ({ page }) => {
        const captures = process.env.COLAB_ACTIVITY_CAPTURE_DIR;
        test.skip(!captures, 'captures are written only when COLAB_ACTIVITY_CAPTURE_DIR is set');
        mkdirSync(captures!, { recursive: true });
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme, reducedMotion: 'no-preference' });
        await mount(page, surface);
        await page.evaluate((theme) => {
          document.documentElement.dataset.theme = theme;
        }, theme);
        const window =
          surface === 'chat' ? page.getByTestId('chat-panel') : page.getByTestId('comment-thread');
        const status = surface === 'chat' ? agentStatus(window) : window.getByTestId('ask-state');
        for (const [name, progress, state] of [
          ['batched', undefined, asked('sendable')],
          ['in-flight', { phase: 'sending' }, asked('sendable')],
          ['after-success', undefined, core('delivered', 'reached_the_agent', 'delivered')],
          [
            'refused',
            { phase: 'outcome', outcome: 'refused', reason: 'SEND_NOW_UNREACHABLE' },
            asked('sendable'),
          ],
          ['maybe-sent', { phase: 'outcome', outcome: 'unconfirmed' }, asked('sendable')],
          ['unanswered', { phase: 'outcome', outcome: 'unavailable' }, asked('sendable')],
        ] as const) {
          await run(page, 'conversationMessageState', { state, sendNow: progress });
          await expect(status).toBeVisible();
          if (name === 'maybe-sent') {
            await expect(status).toContainText(text.sendNowUnconfirmed);
            await expect(status).toBeInViewport();
            expect(
              await status.evaluate((node) => node.getBoundingClientRect().height),
            ).toBeGreaterThan(1);
          }
          await page.screenshot({
            path: `${captures}/send-now-${surface}-${width}-${theme}-${name}.png`,
          });
        }
      });

// A wrapped action starts flush with the status text; the gap applies only on the same line.
for (const surface of ['thread'] as const)
  test(`a wrapped Send now or Try again starts flush with the status text: ${surface}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await mount(page, surface);
    const window = page.getByTestId('comment-thread');
    const status = window.getByTestId('ask-state');
    let wrapped = 0;
    for (const width of [1440, 390, 320])
      for (const sendNow of [
        undefined,
        { phase: 'outcome', outcome: 'refused', reason: 'SEND_NOW_UNREACHABLE' },
        { phase: 'outcome', outcome: 'unavailable' },
      ] as const) {
        await page.setViewportSize({ width, height: 900 });
        await run(page, 'conversationMessageState', { state: asked('sendable'), sendNow });
        const action = sendNowButton(window);
        await expect(action).toHaveCount(1);
        // The two boxes are read at different instants of a layout that just changed width.
        let below = false;
        await expect(async () => {
          const [text, box] = await Promise.all([status.boundingBox(), action.boundingBox()]);
          below = box!.y + box!.height / 2 > text!.y + text!.height;
          if (below) {
            // On a line of its own: the action's label starts where the text does.
            expect(Math.abs(box!.x - text!.x)).toBeLessThanOrEqual(1);
          } else {
            // On the text's last line: after it, with the gap.
            expect(box!.x).toBeGreaterThan(text!.x);
          }
        }).toPass();
        if (below) wrapped++;
      }
    // The check is not vacuous: at least one of these did wrap.
    expect(wrapped).toBeGreaterThan(0);
  });

// The countdown and the elapsed time tick every second; only a change of state is announced.
test('the ticking clocks of a state line are hidden from the live region', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, 'chat');
  const window = page.getByTestId('chat-panel');
  await run(page, 'conversationMessageState', { state: asked('sendable') });
  const status = agentStatus(window);
  await expect(status).toHaveText('Batched to save usage, sends when the agent finishes this turn');
  const countdown = agentPlaceholder(window).locator('.tmt-chat-bubble-meta');
  await expect(countdown).toHaveText(/^Atlas · in 2:[0-5]\d$/);
  await expect(countdown.getByRole('status')).toHaveCount(0);
  await run(page, 'conversationActivity', { kind: 'working', ageMs: 75_000 });
  await run(page, 'conversationMessageState', {
    state: core('working', 'agent_working', 'the agent has started on it'),
  });
  // Chat shows a working agent as the typing bubble (#7026, m11 ②): its live words never tick, and
  // the elapsed time sits in its name line, outside the live region.
  const typing = window.locator('.tmt-chat-bubble[data-side="agent"]:has(.tmt-chat-typing)');
  await expect(typing.getByRole('status')).toHaveText('Atlas is working on a reply');
  await expect(typing.locator('.tmt-chat-bubble-meta')).toContainText(/· \d+:\d\d$/);
});

// Every Chat bubble kind keeps the panel's inline inset (Ben, 12-02): the typing bubble once sat
// against the panel's start edge.
test("every Chat bubble keeps the panel's inline inset at each width", async ({ page }) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    await test.step(`${width}`, async () => {
      await page.setViewportSize({ width, height: 900 });
      await mount(page, 'chat');
      const window = page.getByTestId('chat-panel');
      await run(page, 'conversationActivity', { kind: 'working', ageMs: 8_000 });
      await run(page, 'conversationMessageState', {
        state: core('working', 'agent_working', 'the agent has started on it'),
      });
      await expect(
        window.locator('.tmt-chat-bubble[data-side="agent"]:has(.tmt-chat-typing)'),
      ).toBeVisible();
      const bubbles = await window.locator('.conversation-messages').evaluate((list) => {
        const box = list.getBoundingClientRect();
        const turn = list.querySelector('.conversation-turn')!;
        const inset = parseFloat(getComputedStyle(turn).paddingInlineStart);
        return {
          inset,
          bubbles: [...list.querySelectorAll('.tmt-chat-bubble')].map((bubble) => {
            const rect = bubble.getBoundingClientRect();
            return {
              kind: bubble.querySelector('.tmt-chat-typing')
                ? 'typing'
                : (bubble.getAttribute('data-side') ?? ''),
              start: rect.left - box.left,
              end: box.left + list.clientWidth - rect.right,
            };
          }),
        };
      });
      expect(bubbles.inset).toBeGreaterThan(0);
      expect(bubbles.bubbles.map((bubble) => bubble.kind)).toEqual(
        expect.arrayContaining(['own', 'typing']),
      );
      for (const bubble of bubbles.bubbles) {
        expect(bubble.start, `${bubble.kind} start`).toBeGreaterThanOrEqual(bubbles.inset - 0.5);
        expect(bubble.end, `${bubble.kind} end`).toBeGreaterThanOrEqual(bubbles.inset - 0.5);
      }
      if (captureForReview)
        await page.screenshot({ path: capturePath(`chat-typing-inset-${width}.png`) });
    });
});

// A batched message with Send now keeps a 44 px target at 390, and sits after the countdown.
for (const surface of ['chat', 'thread'] as const)
  for (const width of [1440, 390, 320])
    test(`Send now is a 44 px target on the line, after the countdown: ${surface} ${width}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await mount(page, surface);
      const window =
        surface === 'chat' ? page.getByTestId('chat-panel') : page.getByTestId('comment-thread');
      await run(page, 'conversationMessageState', { state: asked('sendable') });
      // Wait for the admitted row and the Chat history's follow-to-bottom update before measuring.
      if (surface === 'chat') {
        await expect(agentStatus(window)).toHaveText(
          'Batched to save usage, sends when the agent finishes this turn',
        );
        const send = window.getByRole('button', { name: text.sendNow, exact: true });
        const check = window.getByRole('button', { name: text.askRecheck, exact: true });
        const [button, recheck, placeholder] = await Promise.all([
          send.boundingBox(),
          check.boundingBox(),
          agentPlaceholder(window).boundingBox(),
        ]);
        expect(button!.y + button!.height).toBeLessThanOrEqual(placeholder!.y + 1);
        expect(recheck!.x).toBeGreaterThanOrEqual(button!.x + button!.width);
        if (width <= 390) {
          expect(button!.height).toBeGreaterThanOrEqual(44);
          expect(button!.width).toBeGreaterThanOrEqual(44);
          expect(recheck!.height).toBeGreaterThanOrEqual(44);
          expect(recheck!.width).toBeGreaterThanOrEqual(44);
        }
        return;
      }
      await expect(window.getByTestId('ask-state')).toHaveCount(1);
      const [clockNode, sendNode, checkNode] = await Promise.all([
        window.getByTestId('ask-state').locator('.agent-activity-clock').elementHandle(),
        window.getByRole('button', { name: text.sendNow }).elementHandle(),
        window.getByRole('button', { name: text.askRecheck }).elementHandle(),
      ]);
      expect(clockNode).not.toBeNull();
      expect(sendNode).not.toBeNull();
      expect(checkNode).not.toBeNull();
      // One browser frame supplies every box, so a follow scroll cannot mix coordinate spaces.
      const { clock, send, check } = await page.evaluate(
        ({ clockNode, sendNode, checkNode }) => {
          const copy = (box: DOMRect) => ({
            x: box.x,
            y: box.y,
            width: box.width,
            height: box.height,
          });
          return {
            clock: copy([...clockNode!.getClientRects()].at(-1)!),
            send: copy(sendNode!.getBoundingClientRect()),
            check: copy(checkNode!.getBoundingClientRect()),
          };
        },
        { clockNode, sendNode, checkNode },
      );
      if (width <= 390) {
        expect(send!.height).toBeGreaterThanOrEqual(44);
        expect(check!.width).toBeGreaterThanOrEqual(44);
        expect(check!.height).toBeGreaterThanOrEqual(44);
      }
      // Send now follows the countdown's last line; when that line has no room left (a wider system
      // font fills a 286px column sooner) it starts the next one, flush with the text.
      const after = send!.x >= clock.x + clock.width;
      const below = send!.y + send!.height / 2 > clock.y + clock.height;
      expect(after || below, `clock ${JSON.stringify(clock)}, send ${JSON.stringify(send)}`).toBe(
        true,
      );
      // Check again follows on the same line, or wraps to a later line when this one has no room.
      expect(
        check!.x >= send!.x + send!.width || check!.y >= send!.y + send!.height / 2,
        `Send now ${JSON.stringify(send)}, Check again ${JSON.stringify(check)}`,
      ).toBe(true);
      // Wrapped controls may share vertical space, but their 44px hit boxes must not overlap.
      expect(
        check!.x >= send!.x + send!.width ||
          check!.x + check!.width <= send!.x ||
          check!.y >= send!.y + send!.height,
      ).toBe(true);
      if (after)
        expect(Math.abs(send!.y + send!.height / 2 - (clock.y + clock.height / 2))).toBeLessThan(
          send!.height / 2,
        );
    });

// A batched line runs to several lines in a narrow Chat; the control follows its last word.
for (const surface of ['chat', 'thread'] as const)
  for (const width of [1440, 390])
    test(`Check again stays inline after the batched countdown: ${surface} ${width}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: 'light', reducedMotion: 'no-preference' });
      await mount(page, surface);
      const window =
        surface === 'chat' ? page.getByTestId('chat-panel') : page.getByTestId('comment-thread');
      await run(page, 'conversationMessageState', {
        state: core(
          'batched',
          'held_to_save_usage',
          'batched to save usage, sends when the agent finishes this turn',
          { remainingMs: 151_000 },
        ),
      });
      if (surface === 'chat') {
        const check = window.getByRole('button', { name: 'Check again', exact: true });
        const placeholder = agentPlaceholder(window);
        await expect(placeholder.locator('.tmt-chat-bubble-meta')).toHaveText(
          /^Atlas · in 2:[0-5]\d$/,
        );
        await expect(check).toHaveCount(1);
        const [action, row, bubble] = await Promise.all([
          check.boundingBox(),
          placeholder.boundingBox(),
          window.locator('.tmt-chat-bubble[data-side="own"]').boundingBox(),
        ]);
        expect(action!.x + action!.width).toBeLessThan(bubble!.x);
        expect(action!.y + action!.height / 2).toBeCloseTo(bubble!.y + bubble!.height / 2, 0);
        expect(action!.y + action!.height).toBeLessThanOrEqual(row!.y + 1);
        if (width === 390) expect(action!.height).toBeGreaterThanOrEqual(44);
        return;
      }
      const clockLine = window.getByTestId('ask-state').locator('.agent-activity-clock');
      await expect(clockLine).toContainText('· in 2:');
      const button = window.getByRole('button', { name: text.askRecheck });
      await expect(button).toHaveCount(1);
      await expect(button).toHaveAccessibleName('Check again');
      // A countdown that wraps has one text box per line; the control follows the last word. Both are
      // read in one evaluation: the clock ticks every second and a tick changes its width, so two
      // separate reads can straddle it.
      const { clock, control } = await button.evaluate(
        (node, line) => {
          const range = document.createRange();
          range.selectNodeContents(line);
          const rects = [...range.getClientRects()].filter((rect) => rect.width > 0);
          const last = rects[rects.length - 1];
          const box = node.getBoundingClientRect();
          return {
            clock: { x: last.x, y: last.y, width: last.width, height: last.height },
            control: { x: box.x, y: box.y, height: box.height },
          };
        },
        await clockLine.elementHandle(),
      );
      // The same line as the countdown, and after it.
      expect(Math.abs(control.y + control.height / 2 - (clock.y + clock.height / 2))).toBeLessThan(
        control.height / 2,
      );
      expect(control.x).toBeGreaterThanOrEqual(clock.x + clock.width);
      const captures = process.env.COLAB_ACTIVITY_CAPTURE_DIR;
      if (captures) {
        mkdirSync(captures, { recursive: true });
        await page.screenshot({
          path: `${captures}/message-state-${surface}-${width}-light-batched.png`,
        });
      }
    });

test('agent activity stays cosmetic and bounded on each surface, width and theme', async ({
  page,
}) => {
  test.setTimeout(8 * 30_000);
  stepped.add(page);
  for (const surface of ['chat', 'thread'] as const)
    for (const width of [1440, 390])
      for (const theme of ['light', 'dark'] as const)
        await test.step(`${surface} ${width} ${theme}`, async () => {
          await page.setViewportSize({ width, height: 900 });
          await page.emulateMedia({ colorScheme: theme, reducedMotion: 'no-preference' });
          await mount(page, surface);
          await page.evaluate((theme) => {
            document.documentElement.dataset.theme = theme;
          }, theme);
          const window =
            surface === 'chat'
              ? page.getByTestId('chat-panel')
              : page.getByTestId('comment-thread');
          const status = surface === 'chat' ? agentStatus(window) : window.getByTestId('ask-state');
          await expect(status).toHaveText(
            surface === 'chat' ? 'Atlas is working on a reply' : 'Sent',
          );
          await expect(status.locator('.agent-activity-spinner')).toHaveCount(0);
          expect(await turning(window)).toBe(0);
          const before = await run(page, 'proof');
          for (const [kind, label] of [
            ['working', /Atlas is working · 3:0[5-9]/],
            ['queued', /Atlas is finishing an earlier turn · 3m/],
            ['finished', /Atlas finished without replying · 3m ago/],
            ['unknown', /sent · Atlas's activity is not reported/],
          ] as const) {
            await run(page, 'conversationActivity', { kind });
            if (surface === 'chat') {
              const labels = {
                working: 'Atlas is working on a reply',
                queued: 'Atlas is finishing an earlier turn · 3m',
                finished: 'Atlas finished without replying · 3m ago',
                unknown: "Atlas's activity is not reported",
              };
              await expect(status).toHaveText(labels[kind]);
              await expect(status.locator('.tmt-chat-typing-dots > span')).toHaveCount(3);
              await expect(window.getByTestId('ask-state')).toHaveCount(0);
              expect(await turning(window)).toBe(kind === 'working' ? 3 : 0);
              if (kind === 'working') {
                await expect(agentPlaceholder(window).locator('.tmt-chat-bubble-meta')).toHaveText(
                  /^Atlas · working · 3:0[5-9]$/,
                );
                await page.emulateMedia({ reducedMotion: 'reduce' });
                await expect(status.locator('.tmt-chat-typing-dots > span').first()).toHaveCSS(
                  'animation-name',
                  'none',
                );
                await page.emulateMedia({ reducedMotion: 'no-preference' });
              }
              continue;
            }
            await expect(window.locator('.tmt-chat-typing')).toHaveCount(0);
            await expect(status).toContainText(label);
            const colours = await status.locator('.agent-activity').evaluate((line) => {
              const name = line.querySelector('.agent-activity-name, .agent-chip-name')!;
              const spinner = line.querySelector('.agent-activity-spinner');
              const mark = spinner ?? line.querySelector('.agent-activity-mark')!;
              return {
                line: getComputedStyle(line).color,
                name: getComputedStyle(name).color,
                mark: getComputedStyle(mark).color,
              };
            });
            expect(colours.name).toBe(colours.line);
            if (kind === 'working' || kind === 'finished')
              expect(colours.mark).not.toBe(colours.line);
            else expect(colours.mark).toBe(colours.line);
            await expect(status.locator('.agent-activity-spinner')).toHaveCount(
              kind === 'working' ? 1 : 0,
            );
            // The line's mark is the one animation of a working agent; no chip turns beside it.
            expect(await turning(window)).toBe(kind === 'working' ? 1 : 0);
            if (kind === 'working') {
              await expect(
                status.locator('.agent-activity-spinner .tmt-ui-busy-dot').first(),
              ).toHaveCSS('animation-name', 'tmt-ui-busy');
              await page.emulateMedia({ reducedMotion: 'reduce' });
              await expect(
                status.locator('.agent-activity-spinner .tmt-ui-busy-dot').first(),
              ).toHaveCSS('animation-name', 'none');
              expect(await turning(window)).toBe(0);
              await expect(status).toContainText('Atlas is working');
              await page.emulateMedia({ reducedMotion: 'no-preference' });
              await page.emulateMedia({ forcedColors: 'active' });
              await expect(status.locator('.agent-activity-spinner')).toBeVisible();
              await expect(status.locator('.agent-activity')).toContainText('Atlas is working');
              await page.emulateMedia({ forcedColors: 'none' });
            }
            const captures = process.env.COLAB_ACTIVITY_CAPTURE_DIR;
            if (captures) {
              mkdirSync(captures, { recursive: true });
              await page.screenshot({
                path: `${captures}/${surface}-${width}-${theme}-${kind}.png`,
              });
            }
          }
          await run(page, 'conversationActivity', { kind: 'working', ageMs: 120_000 });
          await expect(status).toContainText(
            surface === 'chat'
              ? "Atlas's activity is not reported"
              : "sent · Atlas's activity is not reported",
          );
          await expect(status.locator('.agent-activity-spinner')).toHaveCount(0);
          await run(page, 'conversationActivity', { kind: 'working', active: false });
          await expect(status).toHaveText(
            surface === 'chat' ? 'Atlas is working on a reply' : 'Sent',
          );
          expect(await run(page, 'proof')).toEqual(before);
          await run(page, 'conversation', { surface, state: 'replied' });
          await expect(window.getByTestId('ask-reply')).toHaveText(reply);
          await expect(status).toHaveCount(0);
        });
});

for (const surface of ['chat', 'thread'] as const)
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark'] as const)
      test(`all page chips share the existing activity observation: ${surface} ${width} ${theme}`, async ({
        page,
      }) => {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
        await mount(page, surface);
        await page.evaluate((value) => {
          document.documentElement.dataset.theme = value;
        }, theme);
        await run(page, 'conversation', {
          surface,
          state: 'waiting',
          agentName: 'Agent 1',
          message: '@Agent 1 Please check this passage.',
        });
        const window =
          surface === 'chat' ? page.getByTestId('chat-panel') : page.getByTestId('comment-thread');
        const input = window.getByRole('combobox', { name: 'Message', exact: true });
        await input.fill('@');
        await page.getByRole('option').first().click();
        await input.press('End');
        await input.pressSequentially('Keep this draft.');
        const draft = await input.textContent();
        const before = await run(page, 'proof');
        // Earlier-turn working is still agent-wide working, even while this Ask is queued.
        await run(page, 'conversationActivity', { kind: 'queued', chipState: 'working' });
        const chips = window
          .locator('.agent-chip')
          .filter({ has: page.locator('.agent-chip-name').filter({ hasText: /^@?Agent 1$/ }) });
        await expect.poll(() => chips.count()).toBeGreaterThanOrEqual(3);
        await expect(input.locator('.agent-chip-mark[data-working]')).toBeVisible();
        expect(await turning(window)).toBe(0);
        for (const chip of await chips.all()) {
          // A working chip is the robot with a static dot, and says so in words.
          await expect(chip.locator('.agent-chip-mark[data-working]')).toHaveCount(1);
          await expect(chip.locator('.agent-chip-icon')).toBeVisible();
          await expect(chip.locator('.agent-chip-state')).toHaveText(', working');
          expect(
            await chip.evaluate(
              (node) =>
                getComputedStyle(node.querySelector('.agent-chip-name')!).color ===
                getComputedStyle(node).color,
            ),
          ).toBe(true);
        }
        const status = surface === 'chat' ? agentStatus(window) : window.getByTestId('ask-state');
        await expect(status).toContainText('finishing an earlier turn');
        const captures = process.env.COLAB_ACTIVITY_CAPTURE_DIR;
        if (captures) {
          mkdirSync(captures, { recursive: true });
          await page.screenshot({ path: `${captures}/all-chips-${surface}-${width}-${theme}.png` });
        }
        // A known working agent with an unclassifiable turn clock keeps plain Sent.
        await run(page, 'conversationActivity', { kind: 'sent', chipState: 'working' });
        await expect(status).toHaveText(
          surface === 'chat' ? 'Agent 1 is working on a reply' : 'Sent',
        );
        await expect(input.locator('.agent-chip-mark[data-working]')).toBeVisible();
        expect(await turning(window)).toBe(0);
        if (captures)
          await page.screenshot({
            path: `${captures}/clock-incomplete-${surface}-${width}-${theme}.png`,
          });
        for (const observation of [
          { chipState: 'idle' },
          { chipState: 'working', ageMs: 120_000 },
          { chipState: 'working', active: false },
        ]) {
          await run(page, 'conversationActivity', { kind: 'queued', ...observation });
          await expect(window.locator('.agent-chip-mark[data-working]')).toHaveCount(0);
          // Chat's mention keeps its robot; a Discussion view's is the composer's soft tag, which
          // shows the mark only while the agent works.
          await expect(chips.first().locator('.agent-chip-icon')).toHaveCount(
            surface === 'chat' ? 1 : 0,
          );
        }
        await expect(input).toHaveText(draft!);
        expect(await run(page, 'proof')).toEqual(before);
      });

for (const width of [320, 390])
  test(`Chat opens long history at its final scroll position ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto(fixturePage);
    await run(page, 'mount', { history: 'chat' });
    const host = page.locator('#ask-page-fixture');
    await expect(host.locator('.status')).toContainText('Live');
    await page.evaluate(() => {
      const state = window as typeof window & {
        __chatOpenFrames: { top: number; gap: number; lastY: number }[];
      };
      state.__chatOpenFrames = [];
      let recording = false;
      const observer = new MutationObserver(() => {
        const history = document.querySelector<HTMLElement>(
          '.tmt-side-panel:not([hidden]) [role="tabpanel"]:not([hidden]):has(.discussion-region[data-panel="chat"]) .conversation-messages',
        );
        const rows = history?.querySelectorAll<HTMLElement>('[data-conversation-record]');
        if (recording || !history || !rows || rows.length < 40 || !history.getClientRects().length)
          return;
        recording = true;
        observer.disconnect();
        const sample = () => {
          const last = history.querySelectorAll<HTMLElement>('[data-conversation-record]');
          state.__chatOpenFrames.push({
            top: history.scrollTop,
            gap: history.scrollHeight - history.clientHeight - history.scrollTop,
            lastY: last[last.length - 1]!.getBoundingClientRect().y,
          });
          if (state.__chatOpenFrames.length < 5) requestAnimationFrame(sample);
        };
        requestAnimationFrame(sample);
      });
      observer.observe(document.body, { childList: true, attributes: true, subtree: true });
    });
    await (await pageAction(host, 'Chat')).click();
    await expect
      .poll(() =>
        page.evaluate(
          () => (window as typeof window & { __chatOpenFrames: unknown[] }).__chatOpenFrames.length,
        ),
      )
      .toBe(5);
    const frames = await page.evaluate(
      () =>
        (
          window as typeof window & {
            __chatOpenFrames: { top: number; gap: number; lastY: number }[];
          }
        ).__chatOpenFrames,
    );
    expect(frames[0]!.gap).toBeLessThanOrEqual(1);
    expect(
      Math.max(...frames.map((frame) => frame.top)) - Math.min(...frames.map((frame) => frame.top)),
    ).toBeLessThanOrEqual(1);
    expect(
      Math.max(...frames.map((frame) => frame.lastY)) -
        Math.min(...frames.map((frame) => frame.lastY)),
    ).toBeLessThanOrEqual(1);
  });

for (const width of [390, 1440])
  test(`Chat history opens while fonts are delayed at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto(fixturePage);
    await run(page, 'mount', { history: 'chat' });
    const host = page.locator('#ask-page-fixture');
    await expect(host.locator('.status')).toContainText('Live');
    await page.evaluate(() => {
      Object.defineProperty(document.fonts, 'ready', { value: new Promise(() => {}) });
    });
    await (await pageAction(host, 'Chat')).click();
    await expect(host.locator('.chat-panel .conversation-history')).toBeVisible({ timeout: 1000 });
  });

/** Chat turns mounted on open and per scroll to the top (chat-panel.tsx CHAT_TURN_BATCH). */
const batch = 50;

/** Chat opened on a long history, as a page that has one opens: the turns are there first. */
async function openLongChat(page: Page, turns: number) {
  await page.goto(fixturePage);
  await run(page, 'mount');
  await run(page, 'conversation', { surface: 'chat', state: 'waiting' });
  await run(page, 'scrollHistory', turns);
  const host = page.locator('#ask-page-fixture');
  await expect(host.locator('.status')).toContainText('Live');
  await (await pageAction(host, 'Chat')).click();
  await arrived(page.getByTestId('chat-panel'));
}

const historyEnd = (history: Locator) =>
  history.evaluate((node) => node.scrollHeight - node.clientHeight - node.scrollTop);

test('a long Chat mounts its newest turns, and older ones as the reader scrolls up, keeping what they read in place', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openLongChat(page, 450);
  const window = page.getByTestId('chat-panel');
  const entries = window.getByTestId('comment-entry');
  const history = window.locator('.conversation-messages');
  // Opening mounts the newest batch and reads at the end.
  await expect(entries).toHaveCount(batch);
  await expect(entries.first()).toContainText(`History turn ${451 - batch}.`);
  await expect(entries.last()).toContainText('History turn 450.');
  await expect.poll(() => historyEnd(history)).toBeLessThanOrEqual(1);
  // At the top the next batch mounts above, and the turn that was first stays where the reader is.
  await history.evaluate((node) => (node.scrollTop = 0));
  await expect(entries).toHaveCount(2 * batch);
  await expect(entries.first()).toContainText(`History turn ${451 - 2 * batch}.`);
  const read = entries.filter({ hasText: `History turn ${451 - batch}.` });
  const [view, turn] = await Promise.all([history.boundingBox(), read.boundingBox()]);
  expect(turn!.y).toBeGreaterThanOrEqual(view!.y);
  expect(turn!.y).toBeLessThan(view!.y + 80);
  // Each further batch mounts at the top; the last mounts the rest, and then nothing is left.
  for (let count = 3 * batch; count < 450 + batch; count += batch) {
    await history.evaluate((node) => (node.scrollTop = 0));
    await expect(entries).toHaveCount(Math.min(count, 450));
  }
  await expect(entries.first()).toContainText('History turn 1.');
  await expect(window.locator('.conversation-earlier')).toHaveCount(0);
});

test('an arrival in a long Chat never unmounts a drawn turn, and New messages still jumps to the latest', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await openLongChat(page, 120);
  const window = page.getByTestId('chat-panel');
  const entries = window.getByTestId('comment-entry');
  const history = window.locator('.conversation-messages');
  const jump = window.getByRole('button', { name: 'New messages', exact: true });
  await expect(entries).toHaveCount(batch);
  await expect(entries.first()).toContainText(`History turn ${121 - batch}.`);
  await expect.poll(() => historyEnd(history)).toBeLessThanOrEqual(1);
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  // Observe the native animation from its start event, even on a slow runner.
  await history.evaluate((node) => {
    node.addEventListener('animationstart', (event) => {
      if (!(event instanceof AnimationEvent) || event.animationName !== 'chat-arrival') return;
      const animation = (event.target as HTMLElement)
        .getAnimations()
        .find((item) => item instanceof CSSAnimation && item.animationName === event.animationName);
      const effect = animation?.effect as KeyframeEffect;
      const frames = effect.getKeyframes();
      node.dataset.arrival = JSON.stringify([
        effect.getTiming().duration,
        frames[0].opacity,
        frames[0].height,
      ]);
    });
  });
  // At the end an arrival is drawn below and followed; the oldest drawn turn stays drawn.
  await run(page, 'scrollArrival');
  await expect(entries).toHaveCount(batch + 1);
  await expect(entries.first()).toContainText(`History turn ${121 - batch}.`);
  await expect(entries.last()).toContainText('A new turn from another browser.');
  await expect(history).toHaveAttribute('data-arrival', JSON.stringify([180, '0', '0px']));
  await expect(history.locator('[data-arriving]')).toHaveCount(0);
  await history.evaluate((node) => {
    delete node.dataset.arrival;
  });
  await expect.poll(() => historyEnd(history)).toBeLessThanOrEqual(1);
  await expect(jump).toHaveCount(0);
  // Reading further up, an arrival keeps the reader's place and offers New messages.
  // Commit before the queued scroll event so following cannot rely on its delivery (#7736).
  const { position, committed } = await history.evaluate(async (node, path) => {
    const { immediateArrival } = await import(path);
    node.scrollTop = (node.scrollHeight - node.clientHeight) / 2;
    const position = node.scrollTop;
    immediateArrival();
    return { position, committed: node.querySelectorAll('[data-testid="comment-entry"]').length };
  }, fixture);
  expect(committed).toBe(batch + 2);
  await expect(entries).toHaveCount(batch + 2);
  await expect(entries.first()).toContainText(`History turn ${121 - batch}.`);
  await expect.poll(() => history.evaluate((node) => node.scrollTop)).toBe(position);
  await expect(jump).toBeVisible();
  await jump.click();
  await expect.poll(() => historyEnd(history)).toBeLessThanOrEqual(1);
  await expect(jump).toHaveCount(0);
  await expect(history).not.toHaveAttribute('data-arrival');
  await expect(entries).toHaveCount(batch + 2);
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await run(page, 'scrollArrival');
  await expect(entries).toHaveCount(batch + 3);
  await expect.poll(() => historyEnd(history)).toBeLessThanOrEqual(1);
  await expect(history.locator('[data-arriving]')).toHaveCount(0);
  await expect(history).not.toHaveAttribute('data-arrival');
});

for (const width of [1440, 390])
  for (const kind of ['comment', 'reply'] as const)
    test(`a new ${kind} above the visible part of Chat is told of, and New messages leads to it, at ${width} (#9369)`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await openLongChat(page, 120);
      const window = page.getByTestId('chat-panel');
      const history = window.locator('.conversation-messages');
      const jump = window.getByRole('button', { name: 'New messages', exact: true });
      const last = window.getByTestId('comment-entry').last();
      const arrivals = window.locator('.conversation-arrivals');
      const words =
        kind === 'reply' ? 'A newly admitted answer.' : 'A new turn from another browser.';
      const arrival = window.getByText(words, { exact: true });
      await expect.poll(() => historyEnd(history)).toBeLessThanOrEqual(1);
      // The reader at the end stays there, and the notice stays until they have seen it.
      await run(page, 'scrollArrival', { kind, after: 90 });
      await expect(jump).toBeVisible();
      await expect(arrival).not.toBeInViewport();
      await expect.poll(() => historyEnd(history)).toBeLessThanOrEqual(1);
      await expect(last).toBeInViewport({ ratio: 0.99 });
      // It leads up, so it stands at the top edge, in the middle, and covers nothing at the end.
      const [view, chip] = await Promise.all([history.boundingBox(), arrivals.boundingBox()]);
      expect(chip!.y - view!.y).toBeGreaterThanOrEqual(0);
      expect(chip!.y - view!.y).toBeLessThanOrEqual(12);
      expect(Math.abs(chip!.x + chip!.width / 2 - (view!.x + view!.width / 2))).toBeLessThanOrEqual(
        8,
      );
      await expect(jump.locator('svg')).toBeVisible();
      const space = await arrivals.evaluate((node) => {
        const chip = node.getBoundingClientRect();
        const arrow = node.querySelector('svg')!.getBoundingClientRect();
        const label = node.querySelector('.tmt-ui-action-label')!.getBoundingClientRect();
        return Math.abs(arrow.left - chip.left - (chip.right - label.right));
      });
      expect(space).toBeLessThanOrEqual(2);
      // What comes in at the end meanwhile is followed, and does not take the notice away.
      await run(page, 'scrollArrival');
      await expect.poll(() => historyEnd(history)).toBeLessThanOrEqual(1);
      await expect(jump).toBeVisible();
      await jump.click();
      await expect(arrival.first()).toBeInViewport();
      await expect(jump).toHaveCount(0);
      await expect(history).toBeFocused();
      // Scrolling to it by hand answers the notice too.
      await history.evaluate((node) => (node.scrollTop = node.scrollHeight));
      await expect.poll(() => historyEnd(history)).toBeLessThanOrEqual(1);
      await run(page, 'scrollArrival', { kind, after: 88 });
      await expect(jump).toBeVisible();
      await arrival.first().scrollIntoViewIfNeeded();
      await expect(jump).toHaveCount(0);
    });

for (const width of [1440, 390])
  test(`in Comments a late answer above the visible part is told of, and New messages leads to it, at ${width} (#9369)`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await mount(page, 'thread');
    const thread = page.getByTestId('comment-thread');
    const jump = thread.getByRole('button', { name: 'New messages', exact: true });
    const last = thread.getByTestId('comment-entry').last();
    const answer = thread.getByText('A newly admitted answer.', { exact: true });
    // A whole history that comes in at once stands at the end: nothing in it landed above.
    await run(page, 'scrollHistory', 40);
    await expect(last).toContainText('History turn 40.');
    await expect(last).toBeInViewport({ ratio: 0.99 });
    await expect(jump).toHaveCount(0);
    await run(page, 'scrollArrival', { kind: 'reply', after: 10 });
    await expect(jump).toBeInViewport({ ratio: 0.99 });
    await expect(answer).not.toBeInViewport();
    await expect(last).toBeInViewport({ ratio: 0.99 });
    await jump.click();
    await expect(answer).toBeInViewport({ ratio: 0.99 });
    await expect(jump).toHaveCount(0);
  });

test('a message above a reader who has scrolled up moves nothing that they read (#9369)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 900 });
  await openLongChat(page, 120);
  const window = page.getByTestId('chat-panel');
  const history = window.locator('.conversation-messages');
  const jump = window.getByRole('button', { name: 'New messages', exact: true });
  await expect.poll(() => historyEnd(history)).toBeLessThanOrEqual(1);
  const read = window.getByTestId('comment-entry').filter({ hasText: 'History turn 105.' });
  await read.evaluate((node) => node.scrollIntoView({ block: 'center' }));
  const place = () => read.evaluate((node) => node.getBoundingClientRect().top);
  const before = await place();
  await run(page, 'scrollArrival', { kind: 'comment', after: 80 });
  await expect(jump).toBeVisible();
  expect(Math.abs((await place()) - before)).toBeLessThanOrEqual(1);
  await jump.click();
  await expect(
    window.getByText('A new turn from another browser.', { exact: true }),
  ).toBeInViewport();
  await expect(jump).toHaveCount(0);
});

test('New messages mounts older turns until it finds the one it leads to (#9369)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 900 });
  await openLongChat(page, 220);
  const window = page.getByTestId('chat-panel');
  const history = window.locator('.conversation-messages');
  const jump = window.getByRole('button', { name: 'New messages', exact: true });
  await expect(window.getByTestId('comment-entry')).toHaveCount(batch);
  await expect.poll(() => historyEnd(history)).toBeLessThanOrEqual(1);
  await run(page, 'scrollArrival', { kind: 'comment', after: 60 });
  await expect(jump).toBeVisible();
  await jump.click();
  await expect(
    window.getByText('A new turn from another browser.', { exact: true }),
  ).toBeInViewport();
  await expect(jump).toHaveCount(0);
});

for (const width of [1440, 390])
  for (const surface of ['thread', 'chat'] as const)
    for (const count of [1, 3, 6])
      test(`${surface} keeps both turns fixed and rechecks ${count} recipients once at ${width}`, async ({
        page,
      }) => {
        await page.setViewportSize({ width, height: 900 });
        await mount(page, surface);
        const panel = page.getByTestId(surface === 'chat' ? 'chat-panel' : 'comment-thread');
        const entries = panel.getByTestId('comment-entry');
        const check = entries.first().getByRole('button', { name: 'Check again', exact: true });
        const expected = await run(page, 'deliveryGroup', { count, phase: 'sending' });
        await expect(entries).toHaveCount(2);
        await page.evaluate(() => document.fonts.ready.then(() => {}));
        const boxes = () =>
          entries.evaluateAll((nodes) =>
            nodes.map((node) => node.getBoundingClientRect().toJSON()),
          );
        await expect(check).toHaveCount(1);
        const start = await boxes();
        for (const phase of ['sent', 'delivered']) {
          await run(page, 'deliveryGroup', { count, phase });
          await expect(
            entries
              .first()
              .locator('[data-message-state="' + phase + '"]')
              .first(),
          ).toBeAttached();
          await expect(check).toHaveCount(1);
          expect(await boxes()).toEqual(start);
        }
        const painted = () =>
          check.evaluate((node) => node.checkVisibility({ checkOpacity: true }));
        expect(await painted()).toBe(false);
        await check.focus();
        expect(await painted()).toBe(true);
        await check.blur();
        await entries.first().hover();
        expect(await painted()).toBe(true);
        expect(await boxes()).toEqual(start);
        if (process.env.COLAB_CAPTURE_DIR)
          await capture(page, panel, `delivery-${surface}-${count}-${width}`);
        await check.click();
        await expect
          .poll(async () =>
            ((await run(page, 'proof')).actions as string[]).filter((action) =>
              action.startsWith('recheck:'),
            ),
          )
          .toEqual(expected);
      });

test('Chat working dots occupy the reply slot at each width', async ({ page }) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    await test.step(`${width}`, async () => {
      await page.setViewportSize({ width, height: 900 });
      await mount(page, 'chat');
      const chat = page.getByTestId('chat-panel');
      await page.emulateMedia({ reducedMotion: 'no-preference' });
      const entry = chat.getByTestId('comment-entry');
      await expect(entry.locator('.tmt-chat-typing-dots, .tmt-ui-busy-mark')).toHaveCount(0);
      await run(page, 'conversationActivity', { kind: 'working' });
      const indicator = chat.locator('[data-typing] .tmt-chat-typing');
      await expect(indicator).toBeVisible();
      await expect(indicator.locator('.tmt-chat-typing-dots > span')).toHaveCount(3);
      if (process.env.COLAB_CAPTURE_DIR) await capture(page, chat, `working-${width}`);
      // The panel slides in (#8816); its parts are measured one after another.
      await expect(page.locator('[data-side-panel-moving]')).toHaveCount(0);
      const bubble = await entry.locator('.tmt-chat-bubble').boundingBox();
      const placeholder = await agentPlaceholder(chat).locator('.tmt-chat-bubble').boundingBox();
      expect(placeholder!.y - (bubble!.y + bubble!.height)).toBeCloseTo(16, 0);
      if (loadingCaptures) {
        const previous = await page.evaluate(() =>
          document.documentElement.getAttribute('data-theme'),
        );
        for (const theme of ['light', 'dark'] as const) {
          await page.evaluate((value) => {
            document.documentElement.dataset.theme = value;
          }, theme);
          await chat.screenshot({ path: `${loadingCaptures}/chat-dots-${width}-${theme}.png` });
        }
        await page.evaluate((value) => {
          if (value === null) document.documentElement.removeAttribute('data-theme');
          else document.documentElement.dataset.theme = value;
        }, previous);
      }
      const typing = await indicator.boundingBox();
      const own = await entry.boundingBox();
      await run(page, 'advanceChatOperation', 'replied');
      await expect(chat.getByTestId('ask-reply')).toHaveText('Reply to the first message.');
      await expect(agentPlaceholder(chat)).toHaveCount(0);
      await expect(chat.locator('[data-arriving]')).toHaveCount(0);
      const reply = await chat
        .locator('.tmt-chat-message[data-side="agent"] .tmt-chat-bubble-body')
        .boundingBox();
      expect([reply!.x, reply!.y]).toEqual([typing!.x, typing!.y]);
      expect(await entry.boundingBox()).toEqual(own);
    });
});
