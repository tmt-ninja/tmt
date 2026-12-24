import {
  backToComments,
  commentsClose,
  commentsRegion,
  discussionThread,
  openPanel,
} from '../test/comments-region.js';
import { pageAction, showResolvedOn, selectDiscussion } from '../test/page-actions.js';
import { mkdirSync } from 'node:fs';
import { expect, test, type Locator, type Page } from '@playwright/test';
import { text } from '../src/strings.js';
import { annotationInput } from '../acceptance/harness/ask.js';

const fixture = '/test/ask-page-browser.tsx';
const captureDir = process.env.COLAB_UPDATE_CAPTURE_DIR ?? '/tmp/colab-live-update-captures';
// The script keeps every revision of this page a fresh frame (#5022): these cases are about what
// the parent keeps while a replacement frame loads.
const source = `<style>body{margin:0;padding:24px;font:18px/1.5 sans-serif}.before{height:1400px}.after{height:1800px}</style>
<div class="before"></div><p id="selected">Exact selected text</p><div class="after"></div><script></script>`;
const revised = source.replace('Exact selected text', 'New source without the captured quote');

async function run(page: Page, method: string, argument?: string) {
  return page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
}
async function change(page: Page, html: string) {
  const frame = page.locator('#ask-page-fixture iframe');
  const before = await frame.getAttribute('data-render-id');
  await run(page, 'change', html);
  await expect(frame).not.toHaveAttribute('data-render-id', before!);
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
  await expect.poll(async () => (await frame.boundingBox())?.height ?? 0).toBeGreaterThan(3200);
}
async function changeWhileTyping(
  page: Page,
  html: string,
  input: Locator,
  addition: string,
  surface: string,
) {
  const value = await messageText(input);
  const caret = value.length - 1;
  await input.focus();
  await input.evaluate((node, caret) => {
    const walker = node.ownerDocument.createTreeWalker(node, NodeFilter.SHOW_TEXT, {
      acceptNode: (text) =>
        text.parentElement?.closest('.tmt-ui-icon-action-tooltip,.agent-chip-machine')
          ? NodeFilter.FILTER_REJECT
          : NodeFilter.FILTER_ACCEPT,
    });
    let remaining = caret;
    for (let text = walker.nextNode(); text; text = walker.nextNode()) {
      if (remaining <= text.textContent!.length) {
        const range = node.ownerDocument.createRange();
        range.setStart(text, remaining);
        range.collapse(true);
        const selection = node.ownerDocument.getSelection()!;
        selection.removeAllRanges();
        selection.addRange(range);
        return;
      }
      remaining -= text.textContent!.length;
    }
    throw new Error('Caret is outside the retained message');
  }, caret);
  let release!: () => void;
  const gate = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route('**/renderer.html', async (route) => {
    await gate;
    await route.continue();
  });
  try {
    const update = change(page, html);
    await expect(page.locator('#ask-page-fixture .status')).toContainText(text.loading);
    await expect(input).toHaveAttribute('contenteditable', 'true');
    await expect(input).toBeFocused();
    expect(
      await input.evaluate((node) => {
        const selection = node.ownerDocument.getSelection()!;
        const before = node.ownerDocument.createRange();
        before.selectNodeContents(node);
        before.setEnd(selection.focusNode!, selection.focusOffset);
        const message = before.cloneContents();
        message
          .querySelectorAll('.tmt-ui-icon-action-tooltip,.agent-chip-machine')
          .forEach((node) => node.remove());
        return message.textContent!.length;
      }),
    ).toBe(caret);
    // Unicode fixture text exercises the caret path used by IME-produced text.
    await page.keyboard.insertText(addition);
    const expected = value.slice(0, caret) + addition + value.slice(caret);
    await expect.poll(() => messageText(input)).toBe(expected);
    const width = page.viewportSize()!.width;
    const theme = await page.evaluate(() => document.documentElement.dataset.theme);
    await page.screenshot({ path: `${captureDir}/${surface}-${width}-${theme}-loading.png` });
    release();
    await update;
    await expect(input).toBeFocused();
    expect(
      await input.evaluate((node) => {
        const selection = node.ownerDocument.getSelection()!;
        const before = node.ownerDocument.createRange();
        before.selectNodeContents(node);
        before.setEnd(selection.focusNode!, selection.focusOffset);
        const message = before.cloneContents();
        message
          .querySelectorAll('.tmt-ui-icon-action-tooltip,.agent-chip-machine')
          .forEach((node) => node.remove());
        return message.textContent!.length;
      }),
    ).toBe(caret + addition.length);
    return expected;
  } finally {
    release();
    await page.unroute('**/renderer.html');
  }
}
/** Rendered editor plaintext: inline chip layout and tooltip labels are not message bytes. */
async function messageText(input: Locator) {
  return input.evaluate((node) =>
    [...node.querySelectorAll(':scope > p')]
      .map((paragraph) => {
        const message = paragraph.cloneNode(true) as Element;
        message
          .querySelectorAll('.tmt-ui-icon-action-tooltip,.agent-chip-machine')
          .forEach((node) => node.remove());
        return message.textContent ?? '';
      })
      .join('\n'),
  );
}
async function select(page: Page) {
  await page
    .frameLocator('#ask-page-fixture iframe')
    .locator('#selected')
    .evaluate((node) => {
      const range = node.ownerDocument.createRange();
      range.selectNodeContents(node);
      const selection = node.ownerDocument.defaultView!.getSelection()!;
      selection.removeAllRanges();
      selection.addRange(range);
    });
  await expect(page.getByTestId('selection-ask')).toBeVisible();
  await page.getByTestId('selection-ask').click();
}
async function panel(page: Page, name: 'chat' | 'comments') {
  const host = page.locator('#ask-page-fixture');
  const toggle = await pageAction(host, name === 'chat' ? 'Chat' : 'Comments');
  await toggle.click();
}

test('clearing an annotation immediately before Escape does not restore the removed text', async ({
  page,
}) => {
  await page.goto('/');
  await run(page, 'mount');
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
  await change(page, source);
  await page.evaluate(() => window.scrollTo(0, 1100));
  await select(page);
  const composer = page.getByRole('dialog', { name: 'Annotate selection' });
  const input = composer.getByRole('combobox', { name: 'Message', exact: true });
  await expect(input).toBeFocused();
  await page.keyboard.insertText('@');
  await expect(input).toHaveAttribute('aria-expanded', 'true');
  await input.press('Escape');
  await input.press('ControlOrMeta+A');
  await input.press('Backspace');
  await input.press('Escape');
  await expect(composer).toHaveCount(0);
  await select(page);
  await expect(input).toHaveText('', { useInnerText: true });
  await expect(input).toBeFocused();
  await page.keyboard.insertText('Typed immediately after reopening.');
  await expect(input).toHaveText('Typed immediately after reopening.', { useInnerText: true });
  expect((await run(page, 'proof')).sends).toHaveLength(0);
});

for (const width of [1440, 390]) {
  for (const theme of ['light', 'dark']) {
    test(`source revisions preserve frozen annotation, thread and Chat drafts and scroll at ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.goto('/');
      await run(page, 'mount');
      await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
      await change(page, source);
      await page.evaluate((theme) => {
        document.documentElement.dataset.theme = theme;
        window.scrollTo(0, 1100);
      }, theme);
      await select(page);
      const composer = page.getByRole('dialog', { name: 'Annotate selection' });
      const input = await annotationInput(composer, 'Agent 1');
      await expect(input).toHaveText('', { useInnerText: true });
      mkdirSync(captureDir, { recursive: true });
      await page.screenshot({ path: `${captureDir}/annotation-${width}-${theme}-empty.png` });
      const draft = '@Agent 1 Keep this exact unsent draft.';
      await input.fill(draft);
      const position = (await composer.boundingBox())!;
      const scroll = await page.evaluate(() => window.scrollY);
      // Keeping the value alone is insufficient: the real input must survive loading.
      await input.evaluate((node) => Object.assign(window, { retainedComposer: node }));
      await page.screenshot({ path: `${captureDir}/annotation-${width}-${theme}-before.png` });
      const continuedDraft = await changeWhileTyping(page, revised, input, '新', 'annotation');
      await expect.poll(() => messageText(input)).toBe(continuedDraft);
      expect(
        await input.evaluate(
          (node) => (window as unknown as { retainedComposer: Element }).retainedComposer === node,
        ),
      ).toBe(true);
      await expect(composer.locator('.annotation-quote')).toHaveAttribute(
        'title',
        'Exact selected text',
      );
      await expect(composer.getByText(text.commentQuoteChanged)).toBeVisible();
      await expect(
        page.frameLocator('#ask-page-fixture iframe').locator('[data-colab-thread]'),
      ).toHaveCount(0);
      const after = (await composer.boundingBox())!;
      console.log(
        JSON.stringify({
          position,
          after,
          scroll,
          updatedScroll: await page.evaluate(() => window.scrollY),
          frame: await page.locator('#ask-page-fixture iframe').boundingBox(),
        }),
      );
      await page.screenshot({ path: `${captureDir}/annotation-${width}-${theme}-updated.png` });
      // The window leads Comments at every width, so its top stays put as it grows (#7026, m3).
      expect(Math.abs(after.x - position.x)).toBeLessThan(2);
      expect(Math.abs(after.y - position.y)).toBeLessThan(2);
      expect(Math.abs((await page.evaluate(() => window.scrollY)) - scroll)).toBeLessThan(2);
      expect((await run(page, 'proof')).sends).toEqual([]);
      await input.press('Enter');
      await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(1);
      const sent = (await run(page, 'proof')).sends[0];
      expect(sent.message).toContain('Exact selected text');
      expect(sent.message).toContain(continuedDraft);
      expect(sent.message).not.toContain('New source without the captured quote');
      expect((await run(page, 'discussionProof'))[0].anchor.exact).toBe('Exact selected text');

      const thread = page.getByTestId('comment-thread');
      await expect(thread).toHaveAttribute('data-anchor', 'detached');
      await expect(thread.getByText(text.commentQuoteChanged)).toBeVisible();
      const reply = thread.getByRole('combobox', { name: 'Message' });
      const threadDraft = '@Agent 1 A thread reply still being written.';
      await reply.fill(threadDraft);
      const threadScroll = await page.evaluate(() => window.scrollY);
      const continuedThreadDraft = await changeWhileTyping(page, source, reply, '文', 'thread');
      await expect.poll(() => messageText(reply)).toBe(continuedThreadDraft);
      await expect(thread).toHaveAttribute('data-anchor', 'attached');
      await expect(thread.getByText(text.commentQuoteChanged)).toHaveCount(0);
      await expect(
        page.frameLocator('#ask-page-fixture iframe').locator('[data-colab-thread]'),
      ).toHaveCount(1);
      expect(Math.abs((await page.evaluate(() => window.scrollY)) - threadScroll)).toBeLessThan(2);
      await backToComments(page).click();
      await panel(page, 'chat');
      const chat = await annotationInput(page.getByTestId('chat-panel'), 'Agent 1');
      const chatDraft = '@Agent 1 A Chat draft during another edit.';
      await chat.fill(chatDraft);
      const chatScroll = await page.evaluate(() => window.scrollY);
      const continuedChatDraft = await changeWhileTyping(page, revised, chat, '續', 'chat');
      await expect.poll(() => messageText(chat)).toBe(continuedChatDraft);
      expect(Math.abs((await page.evaluate(() => window.scrollY)) - chatScroll)).toBeLessThan(2);
      await page.screenshot({ path: `${captureDir}/chat-${width}-${theme}-updated.png` });
      await commentsClose(page, 'empty').click();
      await panel(page, 'comments');
      await selectDiscussion(page, 'Exact selected text');
      await expect.poll(() => messageText(reply)).toBe(continuedThreadDraft);
      await expect(thread).toHaveAttribute('data-anchor', 'detached');
      await expect(thread.getByText(text.commentQuoteChanged)).toBeVisible();
      await page.screenshot({ path: `${captureDir}/thread-${width}-${theme}-updated.png` });
      expect((await run(page, 'proof')).sends).toHaveLength(1);

      // A different page is the reset boundary, including drafts kept after close.
      await commentsClose(page, 'discussion').click();
      await change(page, source);
      await select(page);
      await input.fill('@Agent 1 This belongs to the previous page only.');
      await page
        .getByRole('dialog', { name: 'Annotate selection' })
        .getByRole('button', { name: 'Cancel', exact: true })
        .click();
      await page.evaluate(() => (location.hash = '/pages/notes'));
      await expect(
        page.frameLocator('#ask-page-fixture iframe').locator('#other-page'),
      ).toBeVisible();
      await expect(composer).toHaveCount(0);
      await expect(page.getByTestId('chat-panel')).toHaveCount(0);
      await page.evaluate(() => (location.hash = '/pages/welcome'));
      await expect(page.frameLocator('#ask-page-fixture iframe').locator('#selected')).toHaveText(
        'Exact selected text',
      );
      await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
      await expect
        .poll(
          async () => (await page.locator('#ask-page-fixture iframe').boundingBox())?.height ?? 0,
        )
        .toBeGreaterThan(3200);
      await page.evaluate(() => window.scrollTo(0, 1100));
      await select(page);
      await expect(input).toHaveText('', { useInnerText: true });
      await expect(composer.getByText('Draft kept', { exact: true })).toHaveCount(0);
      expect((await run(page, 'proof')).sends).toHaveLength(1);
      await input.fill('Retain this draft when the connection fails.');
      await run(page, 'block');
      await expect(input).toHaveText('Retain this draft when the connection fails.', {
        useInnerText: true,
      });
      await expect(input).toHaveAttribute('contenteditable', 'false');
      await expect(composer).toBeVisible();
      await expect(composer.locator('.annotation-quote')).toHaveAttribute(
        'title',
        'Exact selected text',
      );
      await expect(page.locator('#ask-page-fixture iframe')).toHaveCount(0);
      const notice = page.locator('#ask-page-fixture .tmt-ui-notice');
      await expect(notice).toHaveAttribute('role', 'status');
      await expect(notice).toHaveAttribute('data-tone', 'muted');
      await expect(notice).toContainText(text.notConnected);
      await expect(notice).toContainText(text.failurePageGone);
      await expect(notice).not.toContainText(text.limit);
      // The retained draft stays in Comments under the panel's own ended notice and fits the
      // viewport. A wide window keeps the page's notice clear of the panel; a phone's sheet lies over
      // the page (#7026).
      const ended = commentsRegion(page).locator('.panel-notice');
      await expect(ended).toBeVisible();
      await expect(
        commentsRegion(page).getByRole('link', { name: text.retry, exact: true }),
      ).toHaveCount(1);
      await expect
        .poll(async () => {
          const [card, said, draft] = await Promise.all([
            notice.boundingBox(),
            ended.boundingBox(),
            composer.boundingBox(),
          ]);
          if (!card || !said || !draft) return false;
          const apart =
            draft.x >= card.x + card.width ||
            draft.x + draft.width <= card.x ||
            draft.y >= card.y + card.height ||
            draft.y + draft.height <= card.y;
          return (
            (width <= 760 || apart) &&
            draft.y >= said.y + said.height &&
            draft.height > 0 &&
            draft.y + draft.height <= (page.viewportSize()?.height ?? 0)
          );
        })
        .toBe(true);
      await page.screenshot({ path: `${captureDir}/annotation-${width}-${theme}-failure.png` });
      expect((await run(page, 'proof')).sends).toHaveLength(1);
    });
  }
}

for (const width of [1440, 390]) {
  for (const theme of ['light', 'dark']) {
    test(`anchored window keeps one composer, exact association and collapsed draft at ${width} ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await showResolvedOn(page);
      await page.goto('/');
      // #5815: the send handoff requires the fixture's admitted Ask publication, like native.
      await page.evaluate(
        async (fixture) => (await import(fixture)).mount({ observeSend: true }),
        fixture,
      );
      await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
      await change(page, source);
      await page.evaluate((theme) => {
        document.documentElement.dataset.theme = theme;
        window.scrollTo(0, 1100);
      }, theme);
      await select(page);
      const dialog = page.getByRole('dialog', { name: 'Annotate selection' });
      const input = dialog.getByRole('combobox', { name: 'Message', exact: true });
      await expect(input).toBeFocused();
      const scroll = await page.evaluate(() => window.scrollY);
      mkdirSync(captureDir, { recursive: true });
      await page.screenshot({ path: `${captureDir}/window-${width}-${theme}-empty.png` });
      await input.fill('First plain turn without an agent.');
      await input.press('Enter');
      const thread = discussionThread(page);
      await expect(thread.getByTestId('comment-entry')).toHaveCount(1);
      await expect(dialog).toHaveCount(0);
      const composer = thread.getByRole('combobox', { name: 'Message', exact: true });
      await expect(composer).toHaveText('', { useInnerText: true });
      await expect(openPanel(page)).toHaveCount(1);
      expect((await run(page, 'proof')).sends).toHaveLength(0);
      const spacing = await thread.evaluate((node) => {
        const panel = node.closest('.comments-panel[data-view="discussion"]')!;
        const status = panel.querySelector('.discussion-status')!;
        const sent = node.getBoundingClientRect();
        return {
          inset: sent.left - panel.getBoundingClientRect().left,
          padding: parseFloat(getComputedStyle(panel).paddingLeft),
          afterStatus: sent.top - status.getBoundingClientRect().bottom,
          statusMargin: parseFloat(getComputedStyle(status).marginBottom),
        };
      });
      expect(spacing.inset).toBe(spacing.padding);
      expect(spacing.afterStatus).toBe(spacing.statusMargin);
      expect(Math.abs((await page.evaluate(() => window.scrollY)) - scroll)).toBeLessThan(2);
      await annotationInput(thread, 'Agent 1');
      await composer.fill('@Agent 1 Second turn from the same window.');
      await composer.press('Enter');
      await expect(thread.getByTestId('comment-entry')).toHaveCount(2);
      await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(1);
      const sentBody = thread.getByTestId('comment-entry').last().locator('.comment-body');
      await expect(sentBody).toHaveText('@Agent 1 Second turn from the same window.');
      await expect(sentBody).toBeInViewport({ ratio: 1 });
      const threadId = await thread.getAttribute('data-thread-id');
      const editorBox = (await composer.boundingBox())!;
      const hintBox = (await thread.locator('.annotation-hint[role="status"]').boundingBox())!;
      // A thread's composer is the shared chat composer: who is asked sits over the field.
      expect(hintBox.y + hintBox.height).toBeLessThanOrEqual(editorBox.y);
      await page.screenshot({ path: `${captureDir}/window-${width}-${theme}-sent.png` });
      // Shared top-layer menus fit the viewport, independently of the history scroller.
      const latestTurn = thread.getByTestId('comment-entry').last();
      await latestTurn.hover();
      await latestTurn.getByRole('button', { name: 'Message actions', exact: true }).click();
      const editAction = latestTurn.getByRole('menuitem', { name: 'Edit', exact: true });
      await expect(editAction).toBeInViewport({ ratio: 1 });
      const menuBox = (await latestTurn.getByRole('menu').boundingBox())!;
      const viewport = page.viewportSize()!;
      expect(menuBox.y).toBeGreaterThanOrEqual(8);
      expect(menuBox.y + menuBox.height).toBeLessThanOrEqual(viewport.height - 8);
      expect(menuBox.x + menuBox.width).toBeLessThanOrEqual(viewport.width - 8);
      await editAction.click();
      await expect(
        latestTurn.getByRole('combobox', { name: 'Edit comment', exact: true }),
      ).toBeFocused();
      await latestTurn.getByRole('button', { name: 'Cancel', exact: true }).click();
      await page.evaluate(async (fixture) => (await import(fixture)).windowReply(24), fixture);
      await expect(thread.getByTestId('ask-reply')).toHaveText('Exact associated agent reply.');
      const history = thread.locator('.thread-messages');
      const scroller = commentsRegion(page).locator('.discussion-region[data-panel="comments"]');
      await expect(history).toHaveCSS('overflow-y', 'visible');
      await expect(scroller).toHaveCSS('overflow-y', 'auto');
      await expect
        .poll(() =>
          scroller.evaluate((node) => node.scrollHeight - node.clientHeight - node.scrollTop),
        )
        .toBeLessThanOrEqual(1);
      expect(await scroller.evaluate((node) => node.scrollHeight > node.clientHeight)).toBe(true);
      const header = commentsRegion(page).locator('.discussion-caption');
      const headerBefore = (await header.boundingBox())!;
      const layout = await scroller.evaluate((node) => ({
        scroller: node.getBoundingClientRect().height,
        panel: node
          .querySelector('.comments-panel[data-view="discussion"]:not([hidden])')!
          .getBoundingClientRect().height,
      }));
      expect(layout.panel).toBe(Math.round(layout.panel));
      expect(layout.scroller).toBe(Math.round(layout.scroller));
      const inputBefore = (await composer.boundingBox())!;
      await scroller.evaluate((node) => {
        node.scrollTop = 0;
      });
      expect((await header.boundingBox())!.y).toBe(headerBefore.y);
      expect((await composer.boundingBox())!.y).toBe(inputBefore.y);
      await expect(composer).toBeInViewport({ ratio: 1 });
      await run(page, 'unrelatedWindowUpdate');
      await expect(
        page.getByRole('heading', { name: 'Unrelated live title', exact: true }),
      ).toBeVisible();
      expect(await scroller.evaluate((node) => node.scrollTop)).toBe(0);
      await page.screenshot({ path: `${captureDir}/window-${width}-${theme}-history.png` });
      await run(page, 'updateWindowReply');
      await expect(thread.getByTestId('ask-reply')).toHaveText('Updated associated agent reply.');
      expect(await scroller.evaluate((node) => node.scrollTop)).toBe(0);
      await expect(thread.getByRole('button', { name: 'New messages', exact: true })).toHaveCount(
        0,
      );
      const readableTurn = await thread
        .locator('.conversation-turn[data-turn-role="agent"]')
        .evaluate((node) => {
          const style = getComputedStyle(node);
          const body = node.querySelector('.conversation-body')!;
          return (
            node.querySelector('.comment-byline')!.getBoundingClientRect().height +
            parseFloat(getComputedStyle(body).lineHeight) +
            parseFloat(style.paddingTop) +
            parseFloat(style.paddingBottom) +
            8
          );
        });
      expect(await scroller.evaluate((node) => node.clientHeight)).toBeGreaterThanOrEqual(
        readableTurn,
      );
      await page.screenshot({ path: `${captureDir}/window-${width}-${theme}-reply.png` });
      await composer.fill('@Agent 1 Exact unsent draft retained on collapse.');
      // Use a real parent-document outside click. The empty bar passes through to the frame.
      await page.evaluate(() => window.scrollTo(0, 0));
      // A phone's sheet covers the title, and its bar holds the tabs button: the free end of the bar.
      if (width === 390) await page.mouse.click(width - 10, 6);
      else
        await page
          .locator('#ask-page-fixture .page-mobile-title')
          .getByRole('heading', { name: 'Unrelated live title', exact: true })
          .click();
      await expect(thread).toHaveCount(0);
      // The associated marker opens the thread's Discussion view with its quote, draft and bound mention.
      const marker = page
        .frameLocator('#ask-page-fixture iframe')
        .locator(`[data-colab-thread$="${threadId}"]`);
      // A phone's Comments sheet lies over the page: the reader closes it to reach the marker (#7026).
      if (width === 390) await commentsClose(page, 'discussion').click();
      await marker.click();
      const drawer = commentsRegion(page);
      const discussion = drawer.getByTestId('comment-thread');
      await expect(discussion).toHaveAttribute('data-thread-id', threadId!);
      await expect(discussion).toHaveAttribute('data-layout', 'discussion');
      const reply = discussion.getByRole('combobox', { name: 'Message', exact: true });
      await expect(reply).toHaveText('@Agent 1 Exact unsent draft retained on collapse.', {
        useInnerText: true,
      });
      await expect(discussion.locator('.annotation-hint[role="status"]')).toContainText(
        'Send to Agent 1 · Enter to send',
      );
      await expect
        .poll(() =>
          scroller.evaluate((node) => node.scrollHeight - node.clientHeight - node.scrollTop),
        )
        .toBeLessThanOrEqual(1);
      await expect(discussion.locator('.thread-state')).toHaveAttribute(
        'title',
        'Exact selected text',
      );
      const frameText = await page
        .frameLocator('#ask-page-fixture iframe')
        .locator('body')
        .innerText();
      expect(frameText).not.toContain('First plain turn');
      expect(frameText).not.toContain('Exact associated agent reply');
      expect(frameText).not.toContain('Exact unsent draft');
      await page.screenshot({ path: `${captureDir}/window-${width}-${theme}-reopened.png` });
      const state = page.getByTestId('discussion-state');
      // Resolve stands in the panel's header; an open thread has no state line.
      const headerActions = page.locator(
        '.tmt-side-panel:not([hidden]) [role="tabpanel"]:not([hidden]):has(.discussion-region[data-panel="comments"]) .discussion-caption',
      );
      await headerActions.getByRole('button', { name: 'Resolve', exact: true }).click();
      await expect(state).toContainText(text.threadResolved);
      await headerActions.getByRole('button', { name: text.threadReopen, exact: true }).click();
      await expect(state).toHaveCount(0);
      expect((await run(page, 'proof')).sends).toHaveLength(1);
    });
  }
}

test('a same-page reopen keeps a dirty Source draft, its base and caret, and saves nothing', async ({
  page,
}) => {
  await page.goto('/');
  await run(page, 'mount');
  await change(page, source);
  await (await pageAction(page, 'Source')).click();
  const area = page.locator('#source-edit:visible');
  await expect(area).toHaveValue(source);
  const loads = await run(page, 'pageLoadCount');
  // A clean draft adopts the reopened page.
  await run(page, 'change', revised);
  await run(page, 'staleEpoch');
  await expect.poll(() => run(page, 'pageLoadCount')).toBe(loads + 1);
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
  await expect(area).toHaveValue(revised);
  // A dirty draft keeps its text and caret through the next reopen, and nothing is saved.
  const draft = revised.replace('New source', 'Unsaved edit of the source');
  await area.fill(draft);
  await area.evaluate((node: HTMLTextAreaElement) => node.setSelectionRange(10, 14));
  await run(page, 'change', source);
  await run(page, 'staleEpoch');
  await expect.poll(() => run(page, 'pageLoadCount')).toBe(loads + 2);
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
  await expect(page.frameLocator('#ask-page-fixture iframe').locator('#selected')).toHaveText(
    'Exact selected text',
  );
  await expect(area).toHaveValue(draft);
  expect(
    await area.evaluate((node: HTMLTextAreaElement) => [node.selectionStart, node.selectionEnd]),
  ).toEqual([10, 14]);
  expect(await run(page, 'sourceSaveCount')).toBe(0);
});

// #5891: the Source editor mounts only while its drawer is open, and the draft lives with the page,
// so an unsaved draft survives closing the drawer, a live write meanwhile, and reopening it.
test('closing and reopening Source keeps its unsaved draft through a live write', async ({
  page,
}) => {
  await page.goto('/');
  await run(page, 'mount');
  await change(page, source);
  await (await pageAction(page, 'Source')).click();
  const area = page.locator('#source-edit:visible');
  await expect(area).toHaveValue(source);
  const draft = source.replace('Exact selected text', 'Unsaved edit of the source');
  await area.fill(draft);
  await page.keyboard.press('Escape');
  await expect(page.locator('#source-edit')).toHaveCount(0);
  await run(page, 'change', revised);
  await expect(page.frameLocator('#ask-page-fixture iframe').locator('body')).toContainText(
    'New source',
  );
  await (await pageAction(page, 'Source')).click();
  await expect(area).toHaveValue(draft);
  await expect(page.getByRole('button', { name: 'Save source', exact: true })).toBeEnabled();
  expect(await run(page, 'sourceSaveCount')).toBe(0);
});
