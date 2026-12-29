import {
  backToComments,
  discussionThread,
  chatRegion,
  commentsClose,
  commentsRegion,
} from '../test/comments-region.js';
import {
  chatAction,
  commentsStatus,
  commentsAction,
  selectionAction,
  pageAction,
  selectThread,
  selectDiscussion,
  chooseThreadFilter,
  sidePanelAtRest,
  openDrawer,
  openComments,
} from '../test/page-actions.js';
import {
  expect,
  test,
  type Locator,
  type Page,
  type Request,
  type Route,
  type WebSocketRoute,
} from '@playwright/test';
import { text } from '../src/strings.js';
import { mkdirSync, writeFileSync } from 'node:fs';
import { createHash } from 'node:crypto';
import path from 'node:path';
import { pairBrowser, restartColab, startDoor } from './harness/browser.js';
import { rmSync } from 'node:fs';
import nodePath from 'node:path';
import {
  patchArgs,
  annotationInput as inputFor,
  composerText,
  composerTrace,
  composerAssets,
  createPage,
  freePort,
  openPage,
  openChat,
  run,
  selectInRenderer,
} from './harness/ask.js';
import { captureResponsive } from './harness/captures.js';
import { until } from './harness/process.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import type { AcceptanceWorld } from './harness/world.js';

async function edit(found: Locator, body: string) {
  // The text filter stops matching once the draft replaces the body, so pin the row by its message id.
  const id = await found.getAttribute('data-message-id');
  const comment = found.page().locator(`[data-testid=comment-entry][data-message-id="${id}"]`);
  await comment.hover();
  await comment.getByRole('button', { name: 'Message actions', exact: true }).click();
  await comment.getByRole('menuitem', { name: 'Edit', exact: true }).click();
  await comment.getByLabel('Edit comment', { exact: true }).fill(body);
  await comment.getByRole('button', { name: 'Save comment', exact: true }).click();
  await expect(comment.locator('.comment-body')).toHaveText(body);
}
const cards = (page: Page) =>
  commentsRegion(page).getByTestId('comments-list').locator('.tmt-thread-card');
/** The count belongs to the launcher. The open conversation replaces it with Close. */
async function closeRestoredChat(page: Page) {
  await expect(page.getByTestId('chat-panel')).toBeVisible();
  await page.locator('.page-chat-back').getByRole('button', { name: 'Close (Esc)' }).click();
  await expect(page.getByTestId('chat-panel')).toBeHidden();
  await sidePanelAtRest(page);
}
async function comments(page: Page) {
  // A visible discussion returns to its cards through the shared Comments caption.
  if (await backToComments(page).isVisible()) await backToComments(page).click();
  // Wait for the verified count. A restored thread can precede its list (#8552).
  await expect(commentsStatus(page)).toHaveAccessibleName(/^Comments \(\d+\)/);
  if (!(await commentsRegion(page).isVisible())) await (await commentsAction(page)).click();
  await expect(commentsRegion(page)).toBeVisible();
  await sidePanelAtRest(page);
}

// The address still names the last thread even after Back to comments. On
// reload the router opens it once the live projection arrives. Clicking the
// rail during that handoff can close the panel it just opened (#8552).
async function reloadThread(page: Page) {
  const id = new URLSearchParams(new URL(page.url()).hash.slice(1)).get('t');
  expect(id).toBeTruthy();
  await page.reload();
  await expect(discussionThread(page)).toHaveAttribute('data-thread-id', id!);
  await expect(discussionThread(page)).toBeVisible();
}

test.afterEach(disposeActiveWorlds);

/** Whether the page shows all of `target`, inside the frame: no bar, band or rail over any corner
 * or its center. */
async function uncovered(page: Page, target: Locator) {
  const box = await target.boundingBox();
  if (!box) return false;
  return page.evaluate(
    ({ x, y, width, height }) =>
      [
        [x + 1, y + 1],
        [x + width - 1, y + 1],
        [x + width / 2, y + height / 2],
        [x + 1, y + height - 1],
        [x + width - 1, y + height - 1],
      ].every(([px, py]) => document.elementFromPoint(px!, py!)?.tagName === 'IFRAME'),
    box,
  );
}

/** Before Send, the selection composer stays in Comments and Chat stays closed. */
async function windowInComments(page: Page) {
  await expect(page.getByRole('dialog', { name: 'Annotate selection' })).toHaveCount(1);
  await expect(
    commentsRegion(page).getByRole('dialog', { name: 'Annotate selection' }),
  ).toHaveCount(1);
  await expect(chatRegion(page)).toHaveCount(0);
}

/** #7544 review captures at both widths and themes, only when a capture directory is named. */
async function captureStates(page: Page, name: string) {
  const directory = process.env.COLAB_7544_CAPTURE_DIR;
  if (!directory) return;
  mkdirSync(directory, { recursive: true });
  const size = page.viewportSize();
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark'] as const) {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
      // A theme change runs colour transitions: shoot the settled state.
      await page.evaluate(() =>
        Promise.all(document.getAnimations().map((animation) => animation.finished)),
      );
      await page.screenshot({ path: path.join(directory, `7544-${name}-${width}-${theme}.png`) });
    }
  if (size) await page.setViewportSize(size);
  await page.emulateMedia({ colorScheme: 'light' });
  await page.evaluate(() => delete document.documentElement.dataset.theme);
}

test('a same-request annotation reply recovers from a visible transient read failure without another send', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('late-annotation-agent', { gated: true });
    const browser = await pairBrowser(world, 'late-annotation-author', { talk: true });
    const created = createPage(
      world,
      'Delayed annotation',
      '<p id="quote">Quoted passage.</p>',
      agent.pane,
    );
    const page = await openPage(door, browser, created);
    const mode = page.getByRole('button', { name: 'Selection mode', exact: true });
    await (await selectionAction(page)).click();
    await expect(mode).toHaveAttribute('aria-pressed', 'true');
    await page.frameLocator('iframe').locator('#quote').click();
    expect(agent.received()).toHaveLength(0);
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      0,
    );
    const input = await inputFor(
      page.getByRole('dialog', { name: 'Annotate selection' }),
      agent.name,
    );
    await expect(input).toHaveText(`@${agent.name} `, { useInnerText: true });
    await input.fill(`@${agent.name} Explain this passage.`);
    // Hiding pauses future cycles but cannot cancel an in-flight result read.
    // Install response loss before Send, so no result can bypass this route.
    let failedReads = 0;
    const failedResult = async (route: Route) => {
      const request = route.request();
      if (request.method() !== 'POST' || request.postDataJSON().operation !== 'result')
        return route.continue();
      // Let the real signed read reach Remote, then lose its response. This keeps
      // admitted session sequences intact and never fabricates a result or send.
      await route.fetch();
      failedReads++;
      await route.abort('failed');
    };
    await page.route('**/append', failedResult);
    await page
      .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
      .click();
    await until(() => agent.received().length === 1, 'annotation delivery');
    await expect(page.getByTestId('ask-state')).toHaveAttribute('data-state', 'accepted');
    const requestId = agent.received()[0].requestId as string;
    // Drive the observer's visibility input, leaving Remote and its signed clock untouched.
    await page.evaluate(() => {
      Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'hidden' });
      document.dispatchEvent(new Event('visibilitychange'));
    });
    writeFileSync(path.join(agent.gate, `${requestId}.release`), '');
    await until(
      () => agent.rows().some((row) => row.event === 'replied' && row.requestId === requestId),
      'same-request durable reply',
    );
    await page.evaluate(() => {
      Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' });
      document.dispatchEvent(new Event('visibilitychange'));
    });
    const window = discussionThread(page);
    await expect(
      window.getByText(text.askObservationUnavailable, { exact: true }),
    ).toBeInViewport();
    expect(failedReads).toBeGreaterThan(0);
    await expect(commentsRegion(page)).toBeVisible();
    const failureCaptures = process.env.COLAB_DISCUSSION_CAPTURE_DIR;
    if (failureCaptures) {
      mkdirSync(failureCaptures, { recursive: true });
      for (const width of [1440, 390]) {
        await page.setViewportSize({ width, height: 900 });
        for (const theme of ['light', 'dark']) {
          await page.evaluate((theme) => (document.documentElement.dataset.theme = theme), theme);
          await expect(
            window.getByText(text.askObservationUnavailable, { exact: true }),
          ).toBeInViewport();
          await page.screenshot({
            path: `${failureCaptures}/1761-native-${width}-${theme}-read-failure.png`,
          });
        }
      }
    }
    // Finish admitted reads before removing interception and allowing recovery.
    await page.unrouteAll({ behavior: 'wait' });
    const expected = agent.rows().find((row) => row.event === 'replied')!.body as string;
    await expect(page.getByTestId('ask-reply')).toHaveText(expected);
    await expect(window.getByText(text.askObservationUnavailable, { exact: true })).toHaveCount(0);
    await expect(page.getByTestId('ask-reply-attribution')).toContainText(agent.name);
    await expect(page.getByTestId('ask-reply-attribution')).not.toContainText(
      'late-annotation-author',
    );
    await expect(page.getByTestId('ask-state')).toHaveCount(0);
    await reloadThread(page);
    await comments(page);
    await selectDiscussion(page, 'Quoted passage.');
    await expect(page.getByTestId('ask-reply')).toHaveText(expected);
    await expect(page.getByTestId('ask-reply-attribution')).toContainText(agent.name);
    await expect(page.getByTestId('ask-reply-attribution')).not.toContainText(
      'late-annotation-author',
    );
    await expect(page.getByTestId('ask-state')).toHaveCount(0);
    expect(agent.received()).toHaveLength(1);
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      1,
    );
    const directory = process.env.COLAB_1699_CAPTURE_DIR;
    if (directory) {
      mkdirSync(directory, { recursive: true });
      for (const theme of ['light', 'dark']) {
        await page.evaluate((theme) => (document.documentElement.dataset.theme = theme), theme);
        for (const width of [1440, 390]) {
          await page.setViewportSize({ width, height: 900 });
          await page.screenshot({ path: `${directory}/native-reply-${width}-${theme}.png` });
        }
      }
    }
  });
});
test('paired writers retain anchored annotation conversations, direct exact sends and one window scroll through restart', async () => {
  const captureDir = process.env.COLAB_DISCUSSION_CAPTURE_DIR ?? test.info().outputPath('captures');
  mkdirSync(captureDir, { recursive: true });
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('discussion-agent');
    const a = await pairBrowser(world, 'discussion-author', { talk: true });
    const b = await pairBrowser(world, 'discussion-replier', { talk: true });
    const paragraphs = Array.from(
      { length: 40 },
      (_, index) =>
        `<section><h2>Paragraph ${index + 1}</h2><p>This numbered paragraph is visible page content. The browser window moves it beneath the fixed Colab header.</p></section>`,
    ).join('');
    const html =
      '<script>const every=Array.prototype.every;window.anchorTraffic=[];Array.prototype.every=function(callback,...args){if(this[0]?.selector&&this[0]?.id)window.anchorTraffic.push(JSON.stringify(this));return every.call(this,callback,...args)};</script><style>body{margin:0;padding:24px 48px 24px 24px;font:16px/1.6 sans-serif}p{max-width:70ch}h2{margin-top:32px}</style><h1>Shared review</h1><p id="quote">An &amp; <em>🌍 exact quote</em> for review.</p><p id="next">Another selection.</p>' +
      paragraphs +
      '<h2 id="scroll-end">END OF PAGE</h2>';
    const created = createPage(world, 'Shared review', html, agent.pane);
    const first = await openPage(door, a, created);
    const second = await openPage(door, b, created);
    await expect
      .poll(async () => (await first.locator('iframe').boundingBox())?.height ?? 0)
      .toBeGreaterThan(2400);
    await expect(first.locator('iframe')).toHaveAttribute('scrolling', 'no');
    for (const width of [1440, 390]) {
      await first.setViewportSize({ width, height: 900 });
      await expect
        .poll(() =>
          first
            .frameLocator('iframe')
            .locator('html')
            .evaluate(
              (node) => node.scrollHeight <= node.ownerDocument.defaultView!.innerHeight + 1,
            ),
        )
        .toBe(true);
      await first.evaluate(() => window.scrollTo(0, 0));
      await first.screenshot({ path: `${captureDir}/1587-native-${width}-light-long-top.png` });
      await first.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
      const windowScrollTop = await first.evaluate(() => document.scrollingElement!.scrollTop);
      const frameScrollTop = await first
        .frameLocator('iframe')
        .locator('html')
        .evaluate((node) => node.ownerDocument.scrollingElement!.scrollTop);
      expect(windowScrollTop).toBeGreaterThan(1000);
      expect(frameScrollTop).toBe(0);
      await expect(first.frameLocator('iframe').locator('#scroll-end')).toBeInViewport();
      console.log(
        JSON.stringify({ width, windowScrollTop, frameScrollTop, marker: 'END OF PAGE' }),
      );
      expect(
        (await first.locator('.tmt-ui-shell-bar > .tmt-ui-topbar:visible').boundingBox())?.y,
      ).toBe(0);
      await first.screenshot({
        path: `${captureDir}/1587-native-${width}-light-long-scrolled.png`,
      });
    }
    await first.setViewportSize({ width: 1440, height: 900 });
    await first.evaluate(() => window.scrollTo(0, 0));
    await selectInRenderer(first, '#quote');
    await expect(first.getByTestId('selection-ask')).toBeVisible();
    await first.screenshot({ path: `${captureDir}/1587-native-1440-light-selection.png` });
    // The first open seeds the page creator; each pass removes that mention, and the composer keeps
    // that edited draft for this selection, so later passes open empty.
    let seeded = true;
    for (const width of [1440, 390]) {
      await first.setViewportSize({ width, height: 900 });
      for (const theme of ['light', 'dark']) {
        await first.evaluate((theme) => (document.documentElement.dataset.theme = theme), theme);
        await selectInRenderer(first, '#quote');
        await first.getByTestId('selection-ask').click();
        const popover = first.getByRole('dialog', { name: 'Annotate selection' });
        const prefilled = popover.getByRole('combobox', { name: 'Message' });
        await expect(prefilled).toHaveText(seeded ? `@${agent.name} ` : '', { useInnerText: true });
        seeded = false;
        await expect(prefilled).toBeFocused();
        expect(
          await prefilled.evaluate((node) => {
            const selection = node.ownerDocument.getSelection();
            if (
              !selection?.isCollapsed ||
              !selection.anchorNode ||
              !node.contains(selection.anchorNode)
            )
              return false;
            const after = node.ownerDocument.createRange();
            after.selectNodeContents(node);
            after.setStart(selection.anchorNode, selection.anchorOffset);
            return after.toString() === '';
          }),
        ).toBe(true);
        await windowInComments(first);
        await first.screenshot({ path: `${captureDir}/1587-native-${width}-${theme}-popover.png` });
        await prefilled.fill('@');
        await expect(first.getByRole('listbox')).toBeVisible();
        await first.screenshot({
          path: `${captureDir}/1587-native-${width}-${theme}-autocomplete.png`,
        });
        await prefilled.press('Escape');
        // Trusted editing keys let Lexical admit the selected range before deletion.
        await prefilled.press('ControlOrMeta+A');
        await prefilled.press('Backspace');
        await prefilled.press('Escape');
        await expect(popover).toHaveCount(0);
        await expect(first.getByTestId('selection-ask')).toBeVisible();
        expect(agent.received()).toHaveLength(0);
        // The next Escape closes the panel (#7026), whose phone sheet lies over the page.
        await first.keyboard.press('Escape');
        await expect(commentsRegion(first)).toHaveCount(0);
      }
    }
    await first.setViewportSize({ width: 1440, height: 900 });
    await first.evaluate(() => (document.documentElement.dataset.theme = 'light'));
    await selectInRenderer(first, '#quote');
    await first.getByTestId('selection-ask').click();
    const compose = first.locator('.annotation-new');
    const input = await inputFor(compose, agent.name);
    // The reader removed the mention and closed this same selection earlier.
    await expect(input).toHaveText('', { useInnerText: true });
    const over = `@${agent.name} ${'é'.repeat(8193)}`;
    await input.fill(over);
    await input.press('Enter');
    // The failed row holds the exact draft until Edit restores it to the composer.
    const unsent = compose.locator('[data-testid=comment-echo][data-echo=failed]');
    await expect(unsent.getByRole('alert')).toContainText(text.messageUnsent);
    // The row is drawn as a thread's turn, so the mention is the thread's tag with its @ (#7415).
    await expect(unsent.locator('.comment-body .agent-chip')).toHaveText(`@${agent.name}`);
    await expect(unsent.locator('.comment-body')).toHaveText(over);
    await expect(unsent.getByRole('button', { name: text.chatRetry, exact: true })).toBeEnabled();
    await unsent.getByRole('button', { name: text.commentEdit, exact: true }).click();
    await expect(unsent).toHaveCount(0);
    await expect(input).toHaveText(over, { useInnerText: true });
    expect(agent.received()).toHaveLength(0);
    const opening = `@${agent.name} <script>plain discussion</script>\nPlease explain this.`;
    await input.fill(opening);
    await expect(compose.locator('details')).toHaveCount(0);
    // The unsent card quotes its passage, titled with it (m3, #7089).
    const quote = await compose.locator('.annotation-quote').getAttribute('title');
    const offset = await first.evaluate(() => window.scrollY);
    const replaceSource = async (source: string) => {
      const read = JSON.parse(
        run(world, world.binaries.colab, ['read', created.pageId, '--json']),
      ) as { revision: string; source: string };
      // The shown source's digest changes whether the frame is replaced or updated in place (#5022).
      const digest = await first.locator('iframe').getAttribute('data-source-digest');
      run(
        world,
        world.binaries.colab,
        patchArgs(
          world,
          created.pageId,
          ['--file', '-', '--expected-revision', read.revision, '--json'],
          read.source,
        ),
        source,
        agent.pane,
      );
      await expect(first.locator('iframe')).not.toHaveAttribute('data-source-digest', digest!);
      await expect(first.locator('.tmt-ui-topbar .status')).toContainText('Live');
    };
    await replaceSource(
      html.replace('An &amp; <em>🌍 exact quote</em> for review.', 'The source was updated.'),
    );
    await expect(input).toHaveText(opening, { useInnerText: true });
    await expect(compose.locator('.annotation-quote')).toHaveAttribute('title', quote!);
    await expect(compose.getByText(text.commentQuoteChanged)).toBeVisible();
    expect(Math.abs((await first.evaluate(() => window.scrollY)) - offset)).toBeLessThan(2);
    await input.evaluate((node) => Object.assign(window, { retainedAnnotationInput: node }));
    await compose
      .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
      .click();
    await until(() => agent.received().length === 1, 'opening annotation delivered');
    expect(agent.received()[0].message).toContain('[remote: discussion-author]\n');
    const deliveredOpening = `@${agent.name} &lt;script>plain discussion&lt;/script>\nPlease explain this.`;
    expect(agent.received()[0].message).toContain(deliveredOpening);
    expect(agent.received()[0].message).toContain(quote!);
    const t1 = discussionThread(first);
    await expect(compose).toHaveCount(0);
    await expect(t1).toBeVisible();
    await expect(chatRegion(first)).toHaveCount(0);
    const replyInput = t1.getByRole('combobox', { name: 'Message', exact: true });
    expect(
      await replyInput.evaluate(
        (node) =>
          (window as unknown as { retainedAnnotationInput: Element }).retainedAnnotationInput !==
          node,
      ),
    ).toBe(true);
    await expect(t1).toHaveAttribute('data-anchor', 'detached');
    await expect(t1.getByText(text.commentQuoteChanged)).toBeVisible();
    // The agent reply is a concurrent page write; observe its admitted publication before patching.
    await expect(t1.getByTestId('ask-reply')).toHaveCount(1);
    await replaceSource(html);
    await expect(t1).toHaveAttribute('data-anchor', 'attached');
    await expect(t1.getByText(text.commentQuoteChanged)).toHaveCount(0);
    const threadId = (await t1.getAttribute('data-thread-id'))!;
    const messageId = await t1.getByTestId('comment-entry').first().getAttribute('data-message-id');
    await comments(second);
    await selectDiscussion(second, 'An & 🌍 exact quote for review.');
    const t2 = second.getByTestId('comment-thread').first();
    await expect(t2).toHaveAttribute('data-anchor', 'attached');
    await expect(t2.getByTestId('comment-entry').first().locator('.comment-byline')).toHaveText(
      'discussion-author · just now',
    );
    // Status is not writer-owned: this is another owner device, so it may resolve the thread.
    await expect(
      commentsRegion(second).getByRole('button', { name: text.threadResolve, exact: true }),
    ).toBeEnabled();
    await expect(t1.getByTestId('ask-reply')).toBeVisible();
    await expect(t2.getByTestId('ask-reply')).toBeVisible();
    await expect(t1.getByTestId('ask-reply-attribution')).toContainText(agent.name);
    await expect(t1.getByTestId('ask-reply-attribution')).not.toContainText('discussion-replier');
    await expect(t1.getByTestId('ask-state')).toHaveCount(0);
    await expect(t2.getByTestId('ask-state')).toHaveCount(0);
    await expect(t1.locator('.conversation-turn[data-turn-role=agent]')).toHaveCount(1);
    const firstReply = await t1.getByTestId('ask-reply').textContent();
    const follow = await inputFor(t2, agent.name);
    await follow.fill(`@${agent.name} A follow-up from another device.`);
    await follow.press('Shift+Enter');
    await expect(follow).toHaveText(`@${agent.name} A follow-up from another device.\n`, {
      useInnerText: true,
    });
    await follow.type('One more line.');
    await follow.press('Enter');
    await until(() => agent.received().length === 2, 'follow-up annotation delivered');
    expect(agent.received()[1].message).toContain(deliveredOpening);
    expect(agent.received()[1].message).toContain(firstReply!);
    expect(agent.received()[1].message).toContain('Previous turn (quoted data):');
    await expect(t1.getByTestId('comment-entry')).toHaveCount(2);
    const replyId = await t2
      .getByTestId('comment-entry')
      .filter({ hasText: 'A follow-up from another device.' })
      .getAttribute('data-message-id');
    // Pinned by id: the text filter would stop matching once the body is edited.
    const reply1 = t1.locator(`[data-testid=comment-entry][data-message-id="${replyId}"]`);
    const reply2 = t2.locator(`[data-testid=comment-entry][data-message-id="${replyId}"]`);
    await expect(reply1.getByRole('button', { name: 'Message actions', exact: true })).toHaveCount(
      0,
    );
    await edit(reply2, 'An edited reply.');
    await expect(reply1.locator('.comment-byline')).toHaveText(
      'discussion-replier · just now · edited',
    );
    // The anchored history contains both own and foreign turns without opening a drawer.
    for (const width of [1440, 390]) {
      await first.setViewportSize({ width, height: 900 });
      for (const theme of ['light', 'dark']) {
        await first.evaluate((theme) => (document.documentElement.dataset.theme = theme), theme);
        await first.screenshot({ path: `${captureDir}/1761-native-${width}-${theme}-window.png` });
      }
    }
    await first.setViewportSize({ width: 1440, height: 900 });
    await first.evaluate(() => (document.documentElement.dataset.theme = 'light'));
    const beforeCommentsWidth = (await first.locator('iframe').boundingBox())!.width;
    await comments(first);
    await selectThread(first, threadId);
    await commentsRegion(first)
      .getByRole('button', { name: text.threadResolve, exact: true })
      .click();
    await chooseThreadFilter(second, 'All');
    await expect(second.getByTestId('discussion-state')).toContainText(text.threadResolved);
    // A person's resolve notifies the mentioned agent exactly once, through the Ask path.
    await until(() => agent.received().length === 3, 'resolve notification delivered');
    const notice = String(agent.received()[2].message);
    expect(notice).toContain('Thread resolved by discussion-author.');
    expect(notice).toContain(quote!);
    await commentsRegion(first)
      .getByRole('button', { name: text.threadReopen, exact: true })
      .click();
    // The second device still shows All: let it see the reopen before it filters to Open, or Open
    // can run while the thread is still resolved there and show no thread to open (#7823).
    await expect(
      second.locator('[data-testid="discussion-state"][data-state="resolved"]'),
    ).toHaveCount(0);
    await chooseThreadFilter(second, 'Open');
    await expect(t2).toBeVisible();
    await expect(second.getByTestId('discussion-state')).toHaveCount(0);
    await expect(t2).toBeVisible();
    const marker = first.frameLocator('iframe').locator('[data-colab-thread]');
    await expect(marker).toHaveCount(1);
    const traffic = await first
      .frameLocator('iframe')
      .locator('html')
      .evaluate(
        (node) =>
          (node.ownerDocument.defaultView as unknown as { anchorTraffic: string[] }).anchorTraffic,
      );
    expect(traffic.length).toBeGreaterThan(0);
    let paints = 0;
    // This author probe observes both question lookup selectors and numbered highlight anchors.
    for (const batch of traffic) {
      expect(batch).not.toContain(opening.split('\n')[0].slice(0, 32));
      for (const anchor of JSON.parse(batch)) {
        const numbered = 'ordinal' in anchor;
        expect(Object.keys(anchor).sort()).toEqual(
          numbered ? ['id', 'ordinal', 'selector'] : ['id', 'selector'],
        );
        if (numbered) {
          paints++;
          expect(Number.isSafeInteger(anchor.ordinal) && anchor.ordinal > 0).toBe(true);
        }
      }
    }
    expect(paints).toBeGreaterThan(0);
    await expect(first.getByTestId('annotation-row')).toHaveCount(0);
    await expect(marker).toHaveAttribute(
      'title',
      `Thread ${await marker.textContent()}: An & 🌍 exact quote for review.`,
    );
    // On its way back to the edge the bar of tools crosses the lane of the markers (#9672).
    await commentsClose(first, 'discussion').click();
    await sidePanelAtRest(first);
    await marker.click();
    await expect(t1).toBeVisible();
    // Wide Discussion floats without narrowing the authored page.
    await expect(commentsRegion(first)).toBeVisible();
    await expect(first.locator('.tmt-ui-drawer[open]')).toHaveCount(0);
    await sidePanelAtRest(first);
    const frameWidth = (await first.locator('iframe').boundingBox())!.width;
    expect(frameWidth).toBe(beforeCommentsWidth);
    await first
      .frameLocator('iframe')
      .locator('body')
      .evaluate((node) => node.ownerDocument.getSelection()?.removeAllRanges());
    for (const width of [1440, 390]) {
      await first.setViewportSize({ width, height: 900 });
      await first.evaluate(() => window.scrollTo(0, 0));
      await expect(t1).toHaveAttribute('data-anchor', 'attached');
      await commentsClose(first, 'discussion').click();
      await sidePanelAtRest(first);
      await first.screenshot({ path: `${captureDir}/1587-native-${width}-light-markers.png` });
      // Focus comes back to the marker clear of the bar, a phone's second bar row and its outline
      // band: nothing covers it (#7064).
      await expect.poll(() => uncovered(first, marker)).toBe(true);
      await marker.click();
      await expect(commentsRegion(first)).toBeVisible();
      await expect(first.locator('.tmt-ui-drawer[open]')).toHaveCount(0);
      await comments(first);
      await selectThread(first, threadId);
      for (const theme of ['light', 'dark']) {
        await first.evaluate((theme) => {
          document.documentElement.dataset.theme = theme;
        }, theme);
        // Blur the field for capture on the panel's Comments tab; Escape would close the panel.
        await first
          .locator('.tmt-side-panel:not([hidden])')
          .getByRole('tab', { name: /^Comments/ })
          .click();
        await commentsRegion(first)
          .locator('.discussion-region')
          .evaluate((node) => {
            node.scrollTop = 0;
          });
        await first.screenshot({ path: `${captureDir}/1587-native-${width}-${theme}-threads.png` });
        await selectThread(first, threadId);
        await expect(t1).toHaveAttribute('data-anchor', 'attached');
        await commentsRegion(first)
          .locator('.discussion-region')
          .evaluate((node) => {
            node.scrollTop = 0;
          });
        await first.screenshot({ path: `${captureDir}/1587-native-${width}-${theme}-thread.png` });
        // Comment order within a thread is not fixed; take the one this browser wrote.
        const own = t1.getByTestId('comment-entry').filter({ hasText: 'You ·' }).first();
        const menu = own.getByRole('button', { name: 'Message actions', exact: true });
        await own.hover();
        await menu.click();
        await expect(own.getByRole('menuitem')).toHaveText(['Edit']);
        await first.screenshot({
          path: `${captureDir}/1690-native-${width}-${theme}-comment-menu.png`,
        });
        await menu.press('Escape');
        await expect(own.getByRole('menuitem')).toHaveCount(0);
        await t1.getByRole('combobox', { name: 'Message', exact: true }).scrollIntoViewIfNeeded();
        await first.screenshot({ path: `${captureDir}/1587-native-${width}-${theme}-input.png` });
      }
      await first.evaluate(() => {
        document.documentElement.dataset.theme = 'light';
      });
      await commentsClose(first, 'discussion').click();
      await sidePanelAtRest(first);
      await marker.click();
      await expect(t1).toBeVisible();
    }
    await first.setViewportSize({ width: 1440, height: 900 });
    await comments(first);
    await selectThread(first, threadId);
    await openDrawer(first, 'Source');
    const inserted = '<p style="height:300px">Inserted above.</p>' + html;
    const hiddenThread = first.locator(
      `[data-testid="comment-thread"][data-thread-id="${threadId}"]`,
    );
    await expect(hiddenThread).toBeHidden();
    const source = first.getByRole('textbox', { name: 'Page source', exact: true });
    await source.fill(inserted);
    await first.getByRole('button', { name: 'Save source', exact: true }).click();
    // Saved means the draft equals the new base again; a second save before that uses a stale base.
    await expect(first.getByRole('button', { name: 'Save source', exact: true })).toBeDisabled();
    await expect(
      second.frameLocator('iframe').getByText('Inserted above.', { exact: true }),
    ).toBeVisible();
    await expect(hiddenThread).toHaveAttribute('data-anchor', 'attached');
    await source.fill(html.replace('exact quote', 'changed quote'));
    await first.getByRole('button', { name: 'Save source', exact: true }).click();
    await expect(second.frameLocator('iframe').locator('#quote')).toContainText('changed quote');
    await expect(hiddenThread).toHaveAttribute('data-anchor', 'detached');
    await expect(marker).toHaveCount(0);
    await first.getByRole('button', { name: 'Close Source', exact: true }).click();
    await selectInRenderer(first, '#next');
    await comments(first);
    // Comments opens to its cards (#7089); the detached thread's card opens it, selection kept.
    await selectThread(first, threadId);
    await t1.getByRole('button', { name: 'Reattach to selection', exact: true }).click();
    await t1.getByRole('button', { name: 'Confirm reattach', exact: true }).click();
    await expect(t2).toHaveAttribute('data-anchor', 'attached');
    await expect(t2.locator('.thread-state').first()).toHaveAttribute(
      'title',
      'Another selection.',
    );
    await reply2.hover();
    await reply2.getByRole('button', { name: 'Message actions', exact: true }).click();
    await expect(reply2.getByRole('menuitem', { name: 'Edit', exact: true })).toBeVisible();
    await expect(reply2.getByRole('menuitem', { name: 'Delete', exact: true })).toHaveCount(0);
    await second.keyboard.press('Escape');
    await expect(t1.getByRole('button', { name: 'Delete thread', exact: true })).toHaveCount(0);
    await expect(t2.getByRole('button', { name: 'Delete thread', exact: true })).toHaveCount(0);
    await expect(t2.getByRole('combobox')).toBeVisible();
    await commentsClose(first, 'discussion').click();
    await selectInRenderer(first, '#quote');
    await first.getByTestId('selection-ask').click();
    const secondCompose = first.getByRole('dialog', { name: 'Annotate selection' });
    const secondInput = await inputFor(secondCompose, agent.name);
    await secondInput.fill('A second discussion.');
    await secondCompose
      .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
      .click();
    await expect(discussionThread(first)).toContainText('A second discussion.');
    await backToComments(first).click();
    await comments(first);
    // Comments opens to its cards (#7089): one per thread.
    await expect(cards(first)).toHaveCount(2);
    await reloadThread(first);
    await comments(first);
    await selectThread(first, threadId);
    await expect(first.getByTestId('comment-thread')).toHaveAttribute('data-thread-id', threadId);
    await expect(first.getByTestId('comment-thread')).toContainText('An edited reply.');
    await restartColab(world, door);
    await second.reload();
    // The reload keeps that tab's thread address (`#t=`): once the restarted Colab lists the
    // thread, Comments opens on it by itself, and its caption counts both threads. Nothing is
    // clicked here: a rail click (Comments opens to its cards, #7089) landing as the address
    // restores would show the cards instead.
    await expect(commentsRegion(second).locator('.discussion-position')).toContainText('/ 2');
    await selectThread(second, threadId);
    await expect(second.getByTestId('comment-thread')).toContainText('An edited reply.');
    await expect(
      second.getByTestId('comment-thread').getByTestId('ask-reply').first(),
    ).toBeVisible();
    expect(messageId).toMatch(/^[a-f0-9-]{36}$/);
    // Opening, follow-up and the one resolve notification; Reopen sends nothing.
    expect(agent.received()).toHaveLength(3);
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      3,
    );
  });
});

test('composer records plain annotations and replies without a recipient, then sends one explicit mention Ask', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('composer-agent', { gated: true });
    const browser = await pairBrowser(world, 'composer-author', { talk: true });
    await composerTrace(world, browser, door.address, 'composer-owner');
    const operations: string[] = [];
    browser.context.on('request', (request) => {
      if (
        request.method() !== 'POST' ||
        !new URL(request.url()).pathname.endsWith('/append') ||
        !request.headers()['content-type']?.includes('application/json')
      )
        return;
      const operation = (request.postDataJSON() as { operation?: string }).operation;
      if (typeof operation === 'string') operations.push(operation);
    });
    const created = createPage(
      world,
      'Composer acceptance',
      '<p id="quote">Frozen original quote.</p>',
      agent.pane,
    );
    const page = await browser.context.newPage();
    let injectedContextReads = 0;
    let bootstrapContext = true;
    // Let the initial mounted session open; fail subsequent context reads before the eager
    // composer can discover its directory. No signed response or admission is fabricated.
    const unavailableDirectoryContext = async (route: Route) => {
      if (route.request().method() !== 'GET') return route.continue();
      if (bootstrapContext) {
        bootstrapContext = false;
        return route.continue();
      }
      injectedContextReads++;
      await route.abort('failed');
    };
    await page.route('**/api/session', unavailableDirectoryContext);
    await page.goto(new URL(created.path, `${door.address}/`).href);
    await selectInRenderer(page, '#quote');
    await composerAssets(page, 'composer-owner');
    const opened = operations.filter((operation) => operation === 'session.open').length;
    await page.getByTestId('selection-ask').click();
    const compose = page.getByRole('dialog', { name: 'Annotate selection' });
    const input = compose.getByRole('combobox', { name: 'Message', exact: true });
    const plain = 'Plain annotation without a recipient.\nSecond line.';
    await expect(compose.locator('.annotation-hint[role=status]')).toContainText(
      text.messageAgentsUnavailable,
    );
    await expect(input).toBeEnabled();
    await input.fill(plain);
    await sidePanelAtRest(page);
    await expect(
      compose.getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true }),
    ).toBeEnabled();
    await compose
      .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
      .click();
    // A plain turn becomes the same window in Comments, without opening Chat or requesting an agent.
    const thread = discussionThread(page);
    await expect(thread).toBeVisible();
    await expect(commentsRegion(page)).toBeVisible();
    const original = thread
      .getByTestId('comment-entry')
      .filter({ hasText: 'Plain annotation without a recipient.' });
    const threadId = (await thread.getAttribute('data-thread-id'))!;
    const originalId = (await original.getAttribute('data-message-id'))!;
    await expect.poll(() => original.locator('.comment-body').textContent()).toBe(plain);
    await expect
      .poll(() => thread.locator('.thread-state').first().getAttribute('title'))
      .toBe('Frozen original quote.');
    expect(agent.received()).toHaveLength(0);
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      0,
    );
    const edited = 'Edited plain annotation.\n  Exact spacing stays.  ';
    await edit(original, edited);
    const originalById = thread.locator(`[data-message-id="${originalId}"]`);
    await expect.poll(() => originalById.locator('.comment-body').textContent()).toBe(edited);
    const reply = thread.getByRole('combobox', { name: 'Message', exact: true });
    const plainReply = 'Plain reply without a recipient.\n  Retained bytes.  ';
    // The thread owns a fresh composer after the edit. Check its directory
    // result and exact multiline draft before sending the plain reply.
    await expect(thread.locator('.annotation-hint[role="status"]')).toContainText(
      text.messageAgentsUnavailable,
    );
    await reply.fill(plainReply);
    await expect.poll(() => composerText(reply)).toBe(plainReply);
    await thread
      .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
      .click();
    await expect(thread.getByTestId('comment-entry')).toHaveCount(2);
    const replyEntry = thread
      .getByTestId('comment-entry')
      .filter({ hasText: 'Plain reply without a recipient.' });
    const replyId = (await replyEntry.getAttribute('data-message-id'))!;
    await expect.poll(() => replyEntry.locator('.comment-body').textContent()).toBe(plainReply);
    expect(agent.received()).toHaveLength(0);
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      0,
    );
    expect(injectedContextReads).toBeGreaterThan(0);
    expect(operations.filter((operation) => operation === 'session.open')).toHaveLength(opened);
    await expect(page.frameLocator('iframe').locator('#quote')).toHaveText(
      'Frozen original quote.',
    );
    await expect(thread.getByRole('button', { name: 'Try again', exact: true })).toBeEnabled();
    await page.unroute('**/api/session', unavailableDirectoryContext);
    // The failed read says so in place, after the recipient control (#7089); Try again recovers
    // without closing the thread.
    await expect(thread.locator('.annotation-hint[role="status"]')).toContainText(
      'Agents are unavailable. You can still post a comment.',
    );
    await thread.getByRole('button', { name: 'Try again', exact: true }).click();
    // The fresh reply composer keeps the page creator mentioned, so the hint names it once the
    // directory is read again.
    await expect(thread.locator('.annotation-hint[role="status"]')).toContainText(
      `${text.messageSendTo} ${agent.name} ${text.messageEnterSend}`,
    );
    await expect(thread.getByTestId('comment-entry')).toHaveCount(2);
    const question = `@${agent.name} Explain this exact quote.\n  Keep these spaces and this line.  `;
    // Canonical Discussion keeps the @ in the rendered mention tag.
    const shown = question;
    await reply.fill(question);
    await inputFor(thread, agent.name);
    await expect.poll(() => composerText(reply)).toBe(question);
    // Re-reading the shared field preserves exact multiline mention bytes.
    await inputFor(thread, agent.name);
    await expect.poll(() => composerText(reply)).toBe(question);
    expect(agent.received()).toHaveLength(0);
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      0,
    );
    const directory = process.env.COLAB_1817_CAPTURE_DIR;
    if (directory) {
      mkdirSync(directory, { recursive: true });
      for (const width of [1440, 390]) {
        await page.setViewportSize({ width, height: 900 });
        for (const theme of ['light', 'dark']) {
          await page.evaluate((theme) => (document.documentElement.dataset.theme = theme), theme);
          await reply.scrollIntoViewIfNeeded();
          await page.screenshot({
            path: path.join(directory, `native-composer-${width}-${theme}.png`),
          });
        }
      }
    }
    expect(operations.filter((operation) => operation === 'session.open')).toHaveLength(opened);
    world.armNextBarrier('after');
    await thread
      .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
      .click();
    const parked = await world.barrierEntered();
    // #5815 reserves the pending echo until this explicit send returns from the held core call.
    const entry = thread.getByTestId('ask-entry');
    await expect(entry).toHaveCount(0);
    await expect(thread.getByTestId('comment-echo')).toContainText('Explain this exact quote.');
    expect(typeof parked.operationId).toBe('string');
    const operationId = parked.operationId as string;
    await until(() => agent.received().length === 1, 'one explicitly selected annotation Ask');
    const received = agent.received()[0];
    const requestId = received.requestId as string;
    expect(requestId).toMatch(/^req_[0-9a-f-]+$/);
    expect(received.identityId).toBe(agent.id);
    expect(typeof received.message).toBe('string');
    const delivered = received.message as string;
    expect(delivered.slice(-question.length)).toBe(question);
    expect(agent.received()[0].message).toContain('Frozen original quote.');
    expect(agent.received()[0].message).toContain(`@${agent.name}`);
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      1,
    );
    expect(
      world
        .coreCalls()
        .filter((call) => call.operation === 'dispatch.create')
        .map((call) => call.operationId),
    ).toEqual([operationId]);
    expect(agent.received(requestId)).toHaveLength(1);
    world.releaseBarrier();
    await expect(entry).toHaveAttribute('data-operation-id', operationId);
    await expect(entry).toHaveAttribute('data-ledger-state', 'accepted');
    const askComment = thread
      .getByTestId('comment-entry')
      .filter({ hasText: 'Explain this exact quote.' });
    const askMessageId = (await askComment.getAttribute('data-message-id'))!;
    await expect.poll(() => askComment.locator('.comment-body').textContent()).toBe(shown);
    writeFileSync(path.join(agent.gate, `${requestId}.release`), '');
    const expectedReply = `ask-reply:${createHash('sha256').update(delivered).digest('hex').slice(0, 16)}`;
    await expect.poll(() => entry.getByTestId('ask-reply').textContent()).toBe(expectedReply);
    await until(
      () => agent.rows().some((row) => row.event === 'replied' && row.requestId === requestId),
      'reply for the original request',
    );
    await reloadThread(page);
    await expect(page.frameLocator('iframe').locator('#quote')).toHaveText(
      'Frozen original quote.',
    );
    await comments(page);
    await selectThread(page, threadId);
    const restored = page.locator(`[data-testid=comment-thread][data-thread-id="${threadId}"]`);
    await expect
      .poll(() => restored.locator(`[data-message-id="${originalId}"] .comment-body`).textContent())
      .toBe(edited);
    await expect
      .poll(() => restored.locator(`[data-message-id="${replyId}"] .comment-body`).textContent())
      .toBe(plainReply);
    await expect
      .poll(() =>
        restored.locator(`[data-message-id="${askMessageId}"] .comment-body`).textContent(),
      )
      .toBe(question);
    await expect
      .poll(() => restored.locator('.thread-state').first().getAttribute('title'))
      .toBe('Frozen original quote.');
    const restoredAsk = restored.locator(
      `[data-testid=ask-entry][data-operation-id="${operationId}"]`,
    );
    await expect.poll(() => restoredAsk.getByTestId('ask-reply').textContent()).toBe(expectedReply);
    expect(agent.received(requestId)).toHaveLength(1);
    expect(
      world
        .coreCalls()
        .filter((call) => call.operation === 'dispatch.create')
        .map((call) => call.operationId),
    ).toEqual([operationId]);
    expect(agent.received()).toHaveLength(1);
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      1,
    );
  });
});

test('answer blocks publish verified normal annotations and keep changes and agent replies in one thread', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('answer-agent', { gated: true });
    const browser = await pairBrowser(world, 'answer-reader', { talk: true });
    const created = createPage(
      world,
      'Question review',
      '<h1>Project notes</h1><p>Before the question.</p><tmt-question data-id="10000000-0000-4000-8000-000000000090" data-kind="single" data-agent="answer-agent"><p data-question>Which heading should we use?</p><span data-choice>Keep it</span><span data-choice>Change it</span></tmt-question><p>The page continues here.</p>',
      agent.pane,
      [{ id: '10000000-0000-4000-8000-000000000090', agent: agent.id }],
    );
    const page = await openPage(door, browser, created);
    const card = page.locator('.question-group-card');
    const row = card.locator('.question-line');
    await expect(card.getByLabel('Keep it', { exact: true })).toBeVisible();
    await expect(
      card.getByRole('button', { name: 'Send answer · to @answer-agent', exact: true }),
    ).toBeVisible();
    await expect(card.getByRole('button', { name: /^Send answer/ })).toHaveText('Send');
    await card.getByLabel('Keep it', { exact: true }).check();
    await card.getByRole('button', { name: /^Send answer/ }).click();
    await expect(row).toHaveAttribute('data-state', 'answered');
    await expect(row.locator('.question-line-answer')).toHaveText('Keep it');
    await expect(row).toHaveAttribute('aria-expanded', 'false');
    await row.click();
    await until(() => agent.received().length === 1, 'first question answer');
    const first = agent.received()[0];
    expect(first.identityId).toBe(agent.id);
    expect(first.message).toContain('Quote:\nWhich heading should we use?');
    expect(first.message).toContain(
      'Answer to “Which heading should we use?”: Keep it\nPage: Question review\n@answer-agent',
    );
    writeFileSync(path.join(agent.gate, `${first.requestId}.release`), '');
    await until(
      () =>
        agent.rows().some((row) => row.event === 'replied' && row.requestId === first.requestId),
      'question correlated reply',
    );
    const reply = agent
      .rows()
      .find((row) => row.event === 'replied' && row.requestId === first.requestId)!.body as string;
    await expect(
      card.getByRole('heading', { name: 'Conversation · Agent replied', exact: true }),
    ).toBeVisible();
    await expect(card.getByTestId('ask-reply')).toHaveText(reply);
    const threads = () =>
      JSON.parse(run(world, world.binaries.colab, ['threads', created.pageId, '--json'])).threads;
    const initial = threads();
    expect(initial).toHaveLength(1);
    expect(initial[0].anchor.exact).toBe('Which heading should we use?');
    expect(initial[0].comments[0].questionId).toBe('10000000-0000-4000-8000-000000000090');
    const metadata = () =>
      JSON.parse(run(world, world.binaries.colab, ['read', created.pageId, '--json']));
    expect(metadata().questionStates[0].state).toBe('answered');
    await card.getByRole('button', { name: 'Change answer', exact: true }).click();
    await card.getByLabel('Change it', { exact: true }).check();
    await card.getByRole('button', { name: /^Send answer/ }).click();
    await until(() => agent.received().length === 2, 'changed question answer');
    await expect(row).toHaveAttribute('data-state', 'answered');
    await expect(row.locator('.question-line-answer')).toHaveText('Change it');
    const changed = threads();
    expect(changed).toHaveLength(1);
    expect(changed[0].id).toBe(initial[0].id);
    expect(changed[0].comments).toHaveLength(2);
    expect(
      changed[0].comments.map((comment: { questionId: string }) => comment.questionId),
    ).toEqual(Array(2).fill('10000000-0000-4000-8000-000000000090'));
    await page.reload();
    await expect(row).toHaveAttribute('data-state', 'answered');
    await expect(row.locator('.question-line-answer')).toHaveText('Change it');
    await expect(row).toHaveAttribute('aria-expanded', 'false');
    await row.click();
    await expect(card.getByRole('button', { name: 'Change answer', exact: true })).toBeEnabled();
    expect(agent.received()).toHaveLength(2);
    const captures = process.env.COLAB_QUESTION_NATIVE_CAPTURE_DIR;
    if (captures) {
      mkdirSync(captures, { recursive: true });
      await page.screenshot({ path: `${captures}/question-native-reloaded.png` });
    }
    const previousSource = metadata().source as string;
    const revised = previousSource.replace(
      'Which heading should we use?',
      'Which heading should we publish?',
    );
    expect(revised).not.toBe(previousSource);
    const receipt = JSON.parse(
      run(
        world,
        world.binaries.colab,
        patchArgs(world, created.pageId, ['--file', '-', '--json']),
        revised,
        agent.pane,
      ),
    );
    expect(receipt.reopenedQuestions).toEqual([initial[0].comments[0].questionId]);
    expect(receipt.questionHint).toContain('A fresh answer is needed');
    const reopened = metadata().questionStates[0];
    expect(reopened.state).toBe('open');
    expect(reopened.earlierAnswer.answer).toBe('Change it');
    await expect(
      card.getByText(text.questionEarlierVersion('Change it'), { exact: true }),
    ).toBeVisible();
    await expect(
      card.getByText(text.questionEarlierVersion('Change it'), { exact: true }),
    ).toHaveCSS('clip-path', 'none');
    expect(agent.received()).toHaveLength(2);
    await page.reload();
    await expect(
      card.getByText(text.questionEarlierVersion('Change it'), { exact: true }),
    ).toBeVisible();
    if (captures) {
      for (const width of [1440, 390]) {
        await page.setViewportSize({ width, height: 900 });
        for (const theme of ['light', 'dark'] as const) {
          await page.emulateMedia({ colorScheme: theme });
          await page.evaluate((value) => localStorage.setItem('tmt-ui-theme', value), theme);
          await page.reload();
          const history = card.getByText(text.questionEarlierVersion('Change it'), { exact: true });
          await expect(history).toBeVisible();
          await expect(history).toHaveCSS('clip-path', 'none');
          await expect(card.getByText('Checking for agents…', { exact: true })).toHaveCount(0);
          await history.scrollIntoViewIfNeeded();
          await page.screenshot({
            path: `${captures}/earlier-answer-${width}-${theme}.png`,
            animations: 'disabled',
          });
        }
      }
    }
    run(
      world,
      world.binaries.colab,
      patchArgs(world, created.pageId, ['--file', '-', '--json']),
      previousSource,
      agent.pane,
    );
    await expect(row.locator('.question-line-answer')).toHaveText('Change it');
    expect(metadata().questionStates[0].answer).toBe('Change it');
    expect(agent.received()).toHaveLength(2);
  });
});

test('paired comment-only selection creates one durable comment without any Ask dispatch', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'selection-comment-only');
    const created = createPage(
      world,
      'Comment selection',
      '<p id="quote">Comment without talk.</p>',
    );
    const page = await openPage(door, browser, created);
    const mode = page.getByRole('button', { name: 'Selection mode', exact: true });
    await (await selectionAction(page)).click();
    await expect(mode).toHaveAttribute('aria-pressed', 'true');
    await page.frameLocator('iframe').locator('#quote').click();
    const window = page.getByRole('dialog', { name: 'Annotate selection' });
    const input = window.getByRole('combobox', { name: 'Message', exact: true });
    await expect(input).toBeFocused();
    await expect(input).toHaveText('', { useInnerText: true });
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      0,
    );
    await input.fill('A durable selected comment');
    await sidePanelAtRest(page);
    await window
      .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
      .click();
    await expect(
      discussionThread(page).getByTestId('comment-entry').locator('.comment-body'),
    ).toHaveText('A durable selected comment');
    await reloadThread(page);
    await comments(page);
    await selectDiscussion(page, 'Comment without talk.');
    await expect(page.getByTestId('comment-entry').locator('.comment-body')).toHaveText(
      'A durable selected comment',
    );
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      0,
    );
  });
});

test('changing a block answer records a second comment and updates the registry', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('question-author', { gated: true });
    const { page } = await pairBrowser(world, 'question-owner', { talk: true });
    const cli = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], '', agent.pane));
    const created = cli('create', '--title', 'Release date', '--no-open');
    const { blockIds } = cli(
      'block',
      'insert',
      created.pageId,
      '--type',
      'question',
      '--text',
      'Which day?',
      '--props',
      '{"kind":"short","description":"For the review meeting."}',
    );
    await page.goto(new URL(created.path, door.address).href);
    const block = page.locator(`[data-block-id="${blockIds[0]}"]`);
    const field = block.getByRole('textbox', { name: 'Your answer' });
    const send = block.getByRole('button', { name: 'Send', exact: true });
    await field.fill('Friday');
    await send.click();
    await expect
      .poll(() => cli('question', 'ls', created.pageId).questions[0]?.answer)
      .toBe('Friday');
    await page.reload();
    await block.getByRole('button', { name: /Which day.*Friday/ }).click();
    await field.fill('Monday');
    await send.click();
    const bodies = () =>
      cli('threads', created.pageId).threads.flatMap(
        (thread: { comments: { body: string; questionId?: string }[] }) =>
          thread.comments
            .filter((comment) => comment.questionId === blockIds[0])
            .map((comment) => comment.body),
      );
    await expect
      .poll(bodies)
      .toEqual([expect.stringContaining('Friday'), expect.stringContaining('Monday')]);
    await expect
      .poll(() => cli('question', 'ls', created.pageId).questions[0]?.answer)
      .toBe('Monday');
    await page.reload();
    await expect(block.getByRole('button', { name: /Which day.*Monday/ })).toBeVisible();
  });
});

test('answer Send names start with visible text through the served question group', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'answer-names', { talk: true });
    const created = createPage(
      world,
      'Question names',
      '<h1>Question names</h1><tmt-questions data-id="10000000-0000-4000-8000-000000000100"><p data-title>Review choices</p><tmt-question data-id="10000000-0000-4000-8000-000000000101" data-kind="single"><p data-question>Keep the heading?</p><span data-choice>Yes</span><span data-choice>No</span></tmt-question><tmt-question data-id="10000000-0000-4000-8000-000000000102" data-kind="short"><p data-question>Any details?</p></tmt-question></tmt-questions>',
      undefined,
      [
        { id: '10000000-0000-4000-8000-000000000101' },
        { id: '10000000-0000-4000-8000-000000000102' },
      ],
    );
    const page = await openPage(door, browser, created);
    const group = page.locator('[data-question-group]');
    const rows = group.locator('.question-line');
    await rows.first().click();
    const first = group.locator('.question-card:visible').first();
    await first.getByLabel('Yes', { exact: true }).check();
    const send = group.getByRole('button', { name: /^Send 1 answer/ });
    await expect(send).toHaveText('Send');
    await expect(
      group.getByRole('button', { name: 'Send 1 answer · to thread only', exact: true }),
    ).toBeVisible();
    await send.click();
    await expect(rows.first()).toHaveAttribute('aria-expanded', 'false');
    await expect(rows.first()).toHaveAttribute('data-state', 'answered');
    await expect(rows.first().locator('.question-line-answer')).toHaveText('Yes');
    await rows.nth(1).click();
    const last = group.locator('.question-card:visible').last();
    await last.getByLabel('Your answer', { exact: true }).fill('One detail');
    await expect(group.getByRole('button', { name: /^Send 1 answer/ })).toHaveText('Send');
    await expect(
      group.getByRole('button', { name: 'Send 1 answer · to thread only', exact: true }),
    ).toBeVisible();
    const threads = JSON.parse(
      run(world, world.binaries.colab, ['threads', created.pageId, '--json']),
    ).threads;
    expect(threads).toHaveLength(1);
    expect(threads[0].anchor.exact).toBe('Keep the heading?');
    expect(threads[0].comments[0].body).toContain('Answer to “Keep the heading?”: Yes');
  });
});

test('a served question group records three answers and asks each recipient once, with one canonical reply and ordinary Change answer', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const alpha = await world.startAgent('batch-alpha', { gated: true });
    const beta = await world.startAgent('batch-beta', { gated: true });
    const browser = await pairBrowser(world, 'batch-reader', { talk: true });
    const created = createPage(
      world,
      'Batch review',
      '<h1>Batch review</h1><tmt-questions data-id="10000000-0000-4000-8000-000000000110"><p data-title>Review choices</p><tmt-question data-id="10000000-0000-4000-8000-000000000111" data-kind="single" data-agent="batch-alpha"><p data-question>Keep the heading?</p><span data-choice>Yes</span><span data-choice>No</span></tmt-question><tmt-question data-id="10000000-0000-4000-8000-000000000112" data-kind="short" data-agent="batch-beta"><p data-question>Any details?</p></tmt-question><tmt-question data-id="10000000-0000-4000-8000-000000000113" data-kind="long" data-agent="batch-alpha"><p data-question>Any tradeoffs?</p></tmt-question></tmt-questions>',
      alpha.pane,
      [
        { id: '10000000-0000-4000-8000-000000000111', agent: alpha.id },
        { id: '10000000-0000-4000-8000-000000000112', agent: beta.id },
        { id: '10000000-0000-4000-8000-000000000113', agent: alpha.id },
      ],
    );
    const page = await openPage(door, browser, created);
    const group = page.locator('[data-question-group]');
    const rows = group.locator('.question-line');
    await rows.first().click();
    const current = () => group.locator('.question-group-row:focus-within .question-card:visible');
    await expect(
      group.getByRole('button', { name: 'Remove @batch-alpha', exact: true }),
    ).toHaveCount(1);
    await expect(
      group.getByRole('button', { name: 'Remove @batch-beta', exact: true }),
    ).toHaveCount(1);
    await current().getByLabel('Yes', { exact: true }).check();
    await rows.nth(1).click();
    await current().getByLabel('Your answer', { exact: true }).fill('Keep the introduction brief');
    await rows.nth(2).click();
    await current().getByLabel('Your answer', { exact: true }).fill('Explain the tradeoffs');
    expect(alpha.received()).toHaveLength(0);
    expect(beta.received()).toHaveLength(0);
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      0,
    );
    await group
      .getByRole('button', { name: 'Send 3 answers · to @batch-alpha, @batch-beta', exact: true })
      .click();
    await until(
      () => alpha.received().length === 1 && beta.received().length === 1,
      'one batch Ask per recipient',
    );
    await expect(rows.nth(2)).toHaveAttribute('aria-expanded', 'false');
    await rows.nth(2).click();
    for (const agent of [alpha, beta]) {
      const receipt = agent.received()[0];
      expect(receipt.identityId).toBe(agent.id);
      expect(receipt.message).toContain('Quote:\nKeep the heading?');
      expect(receipt.message).toContain(
        'Answers to 3 questions:\nKeep the heading?: Yes\nAny details?: Keep the introduction brief\nAny tradeoffs?: Explain the tradeoffs',
      );
      writeFileSync(path.join(agent.gate, `${receipt.requestId}.release`), '');
    }
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      2,
    );
    const threads = () =>
      JSON.parse(run(world, world.binaries.colab, ['threads', created.pageId, '--json'])).threads;
    const before: { id: string; anchor: { exact: string }; comments: { body: string }[] }[] =
      threads();
    expect(before).toHaveLength(3);
    expect(new Set(before.map((thread) => thread.id)).size).toBe(3);
    expect(before.map((thread) => thread.anchor.exact).sort()).toEqual([
      'Any details?',
      'Any tradeoffs?',
      'Keep the heading?',
    ]);
    for (const thread of before) expect(thread.comments).toHaveLength(1);
    await expect(group.getByTestId('ask-reply')).toHaveCount(2);
    // Read Q3 by its question. Focus can change between assertions and must never
    // redirect the zero-reply check or the shared Ask to a different row (#6881).
    const third = group.getByRole('region', { name: 'Any tradeoffs?', exact: true });
    try {
      await expect(current().and(third)).toHaveCount(1);
      await expect(third.getByTestId('ask-reply')).toHaveCount(0);
      // Both identities and the shared count matter. Either agent may arrive first.
      await expect(third.locator('.question-shared-ask')).toHaveText(
        /^Asked (?:batch-alpha, batch-beta|batch-beta, batch-alpha) with 3 answers\.$/,
      );
      await expect(current().and(third)).toHaveCount(1);
    } catch (error) {
      // Says whether the line is missing or Q3 lost focus, and whether its layer was hidden (#6881).
      const state = await page.evaluate(() => {
        const focused = document.activeElement;
        return {
          focus: `${focused?.tagName} ${focused?.className}`,
          layers: [...document.querySelectorAll<HTMLElement>('.question-inline')].map((layer) => ({
            detached: layer.hasAttribute('data-detached'),
            expanded: [...layer.querySelectorAll('.question-line')].map((line) =>
              line.getAttribute('aria-expanded'),
            ),
            sharedAsk: layer.querySelectorAll('.question-shared-ask').length,
          })),
        };
      });
      throw new Error(`${error}\nThe page was: ${JSON.stringify(state)}`, { cause: error });
    }
    await third.getByRole('button', { name: 'Open reply · Q1', exact: true }).click();
    const first = current().and(
      group.getByRole('region', { name: 'Keep the heading?', exact: true }),
    );
    await expect(first.getByTestId('ask-entry').first()).toBeFocused();
    await expect(first.getByTestId('ask-reply')).toHaveCount(2);
    await page.reload();
    await expect(group.getByTestId('ask-reply')).toHaveCount(2);
    expect(alpha.received()).toHaveLength(1);
    expect(beta.received()).toHaveLength(1);
    await rows.nth(1).click();
    await group
      .locator('.question-group-row:focus-within')
      .getByRole('button', { name: 'Change answer', exact: true })
      .click();
    await current().getByLabel('Your answer', { exact: true }).fill('One revised detail');
    // Reload restores answer history before the fresh directory has seeded recipients.
    await group
      .getByRole('button', {
        name: 'Send 1 answer · to @batch-alpha, @batch-beta',
        exact: true,
      })
      .click();
    await until(
      () => alpha.received().length === 2 && beta.received().length === 2,
      'one-question follow-up per recipient',
    );
    for (const agent of [alpha, beta]) {
      expect(agent.received()[1].message).toContain('Answer to “Any details?”: One revised detail');
      expect(agent.received()[1].message).not.toContain('Answers to 3 questions:');
    }
    const after: typeof before = threads();
    expect(after).toHaveLength(3);
    for (const original of before) {
      const updated = after.find((thread) => thread.id === original.id);
      expect(updated?.comments).toHaveLength(original.anchor.exact === 'Any details?' ? 2 : 1);
    }
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      4,
    );
  });
});

test('served question controls follow closed details and retain an unsent draft', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('details-answer-agent', { gated: true });
    const browser = await pairBrowser(world, 'details-answer-reader', { talk: true });
    const id = '10000000-0000-4000-8000-000000000096';
    const created = createPage(
      world,
      'Questions in details',
      `<h1>Review notes</h1><details id="questions"><summary>Review questions</summary><tmt-question data-id="${id}" data-kind="short"><p data-question>Which heading?</p></tmt-question></details><p>After the questions.</p>`,
      agent.pane,
      [{ id, agent: agent.id }],
    );
    const page = await openPage(door, browser, created);
    const details = page.frameLocator('iframe').locator('#questions');
    const row = page.locator('.question-line');
    const slot = page.locator('.question-compact-inline');
    await expect(slot).toHaveCSS('display', 'none');
    await details.locator('summary').click();
    await expect(row).toBeVisible();
    await row.click();
    const answer = page.getByLabel('Your answer', { exact: true });
    await answer.fill('A retained draft');
    await details.locator('summary').click();
    await expect(slot).toHaveCSS('display', 'none');
    expect(
      await answer.evaluate((node) => {
        (node as HTMLElement).focus();
        return document.activeElement === node;
      }),
    ).toBe(false);
    await details.locator('summary').click();
    await expect(answer).toHaveValue('A retained draft');
    expect(agent.received()).toHaveLength(0);
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      0,
    );
  });
});

test('served non-compact slots hide through nested details without losing drafts or publishing', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('details-slots-agent', { gated: true });
    const browser = await pairBrowser(world, 'details-slots-reader', { talk: true });
    const created = createPage(world, 'Slots in details', '<h1>Release review</h1>', agent.pane);
    const source = `<h1>Release review</h1><details id="outer"><summary>Review decisions</summary><details id="inner" open><summary>Section details</summary><tmt-review data-id="10000000-0000-4000-8000-000000000097" data-agent="${agent.name}"><h2 data-title>Review section</h2><p>Review the release notes.</p></tmt-review><tmt-read data-id="10000000-0000-4000-8000-000000000098" data-agent="${agent.name}" data-why="Read before release"><h2 data-title>Release reading</h2><p>Read these release notes.</p></tmt-read></details></details><p>After the decisions.</p>`;
    run(
      world,
      world.binaries.colab,
      patchArgs(world, created.pageId, ['--file', '-', '--json']),
      source,
      agent.pane,
    );
    const page = await openPage(door, browser, created);
    const outer = page.frameLocator('iframe').locator('#outer'),
      inner = page.frameLocator('iframe').locator('#inner');
    const slots = page.locator('[data-inline-review],[data-inline-reading]');
    await expect(slots).toHaveCount(2);
    for (const slot of await slots.all()) await expect(slot).toHaveCSS('display', 'none');
    await outer.locator(':scope > summary').click();
    for (const slot of await slots.all()) await expect(slot).toBeVisible();
    const review = page.locator('[data-inline-review]');
    await review.getByRole('button', { name: 'Add a note', exact: true }).click();
    await review.getByLabel('Note (optional)', { exact: true }).fill('An unsent review');
    await inner.locator(':scope > summary').click();
    for (const slot of await slots.all()) {
      await expect(slot).toHaveCSS('display', 'none');
      expect(
        await slot
          .locator('button')
          .first()
          .evaluate((node) => {
            (node as HTMLElement).focus();
            return document.activeElement === node;
          }),
      ).toBe(false);
    }
    await outer.locator(':scope > summary').click();
    await outer.locator(':scope > summary').click();
    for (const slot of await slots.all()) await expect(slot).toHaveCSS('display', 'none');
    await inner.locator(':scope > summary').click();
    await expect(review.getByLabel('Note (optional)', { exact: true })).toHaveValue(
      'An unsent review',
    );
    const after = JSON.parse(run(world, world.binaries.colab, ['read', created.pageId, '--json']));
    expect(after.source).toBe(source);
    expect(agent.received()).toHaveLength(0);
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      0,
    );
  });
});

test('interrupted Chat send remains visible after reload', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const author = await pairBrowser(world, 'reload-chat');
    let armed = false;
    let held = 0;
    await author.context.routeWebSocket(/\/sync/, (ws) => {
      const server = ws.connectToServer();
      ws.onMessage((message) => {
        const type = (JSON.parse(String(message)) as { type: string }).type;
        if (armed && type === 'append') {
          held++;
          return;
        }
        server.send(message);
      });
      server.onMessage((message) => ws.send(message));
    });
    const created = createPage(world, 'Reload chat', '<h1>Reload chat</h1>');
    const page = await openPage(door, author, created);
    await openChat(page);
    await page.setViewportSize({ width: 1440, height: 900 });
    const panel = page.getByTestId('chat-panel');
    await page.evaluate(() => {
      const request = navigator.locks.request.bind(navigator.locks);
      const gate = document.documentElement;
      const ready = new Promise<void>((resolve) =>
        window.addEventListener('release-draft-write', () => resolve(), { once: true }),
      );
      navigator.locks.request = (async (...args: unknown[]) => {
        if (typeof args[0] !== 'string' || !args[0].startsWith('colab-drafts:'))
          return Reflect.apply(request, navigator.locks, args);
        const first = gate.dataset.draftWriteHeld === undefined;
        gate.dataset.draftWriteHeld = 'true';
        await ready;
        const started = performance.now();
        const result = await Reflect.apply(request, navigator.locks, args);
        if (first) gate.dataset.draftRetainMs = (performance.now() - started).toFixed(2);
        return result;
      }) as typeof navigator.locks.request;
    });
    const input = await inputFor(panel);
    const body = 'A pending chat that must remain recoverable';
    await input.fill(body);
    armed = true;
    const send = panel.getByRole('button', {
      name: /^(?:Send(?: · to .+)?|Comment)$/,
      exact: true,
    });
    await send.click();
    await expect(page.locator('html')).toHaveAttribute('data-draft-write-held', 'true');
    await expect(input, 'the draft stays in the composer while retention is held').toContainText(
      body,
    );
    await expect(send).toBeEnabled();
    const leaveWarns = () =>
      page.evaluate(() => !window.dispatchEvent(new Event('beforeunload', { cancelable: true })));
    expect(await leaveWarns()).toBe(true);
    expect(held).toBe(0);
    const newer = 'A newer draft typed while retention waits';
    await input.fill(newer);
    await page.evaluate(() => window.dispatchEvent(new Event('release-draft-write')));
    await expect.poll(() => held, { timeout: 15_000 }).toBeGreaterThan(0);
    const retainMs = Number(await page.locator('html').getAttribute('data-draft-retain-ms'));
    expect(retainMs).toBeGreaterThan(0);
    console.log(`Interrupted Chat retention at 1440px: ${retainMs} ms`);
    expect(await leaveWarns()).toBe(false);
    await expect(panel.getByText(body, { exact: true })).toBeVisible();
    await expect.poll(() => composerText(input)).toBe(newer);
    await page.reload();
    // #7544: the earlier visit's copy belongs to Chat, counted on its button, never on the page.
    await closeRestoredChat(page);
    const chatButton = chatAction(page);
    await expect(chatButton).toHaveAccessibleName('Chat · 1 unconfirmed', { timeout: 15_000 });
    await expect(chatButton.locator('.tmt-side-rail-count')).toHaveText('1');
    await expect(page.locator('.page-unsent')).toHaveCount(0);
    await captureStates(page, 'chat-unconfirmed-count');
    await openChat(page);
    await expect(page.getByTestId('chat-panel')).toContainText(body, { timeout: 15_000 });
    await expect(page.getByTestId('chat-panel')).toContainText(text.messageInterrupted);
    await expect(
      page.getByTestId('chat-panel').getByText(text.chatEmpty, { exact: true }),
    ).toHaveCount(0);
    const restoredInput = await inputFor(page.getByTestId('chat-panel'));
    await restoredInput.fill('Existing draft');
    await expect.poll(() => composerText(restoredInput)).toBe('Existing draft');
    const heldBeforeRestore = held;
    await page.getByRole('button', { name: text.messageInterruptedRestore, exact: true }).click();
    await expect.poll(() => composerText(restoredInput)).toBe(`Existing draft\n${body}`);
    await expect(page.getByTestId('chat-panel')).not.toContainText(text.messageInterrupted);
    expect(held).toBe(heldBeforeRestore);
  });
});

test('interrupted anchored comment remains visible after reload', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const author = await pairBrowser(world, 'reload-comment');
    let armed = false;
    let held = 0;
    await author.context.routeWebSocket(/\/sync/, (ws) => {
      const server = ws.connectToServer();
      ws.onMessage((message) => {
        const type = (JSON.parse(String(message)) as { type: string }).type;
        if (armed && type === 'append') {
          held++;
          return;
        }
        server.send(message);
      });
      server.onMessage((message) => ws.send(message));
    });
    const created = createPage(world, 'Reload comment', '<p id="quote">Quoted passage.</p>');
    const page = await openPage(door, author, created);
    const mode = page.getByRole('button', { name: 'Selection mode', exact: true });
    await (await selectionAction(page)).click();
    await expect(mode).toHaveAttribute('aria-pressed', 'true');
    await page.frameLocator('iframe').locator('#quote').click();
    const dialog = page.getByRole('dialog', { name: 'Annotate selection' });
    const input = await inputFor(dialog);
    const body = 'A pending comment that must remain recoverable';
    await input.fill(body);
    armed = true;
    await dialog
      .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
      .click();
    await expect.poll(() => held, { timeout: 15_000 }).toBeGreaterThan(0);
    await expect(dialog).toContainText(body);
    await page.reload();
    await expect(page.locator('body')).toContainText(body, { timeout: 15_000 });
    // #7544: a comment's unconfirmed copy is named in the shell's notices row, not in the page.
    await expect(page.locator('.tmt-ui-shell-notices > .page-unsent[role="alert"]')).toContainText(
      text.messageInterrupted,
    );
    await expect(chatAction(page)).toHaveAccessibleName('Chat');
    await captureStates(page, 'comment-unconfirmed-notice');
    // The notices row never stretches the page's head row: on a phone the title keeps its place
    // beside the icon, as it does without a notice (#7544).
    const phoneHeadRow = async () => {
      const size = page.viewportSize()!;
      await page.setViewportSize({ width: 390, height: 900 });
      // The shell republishes its bar geometry from a resize observer, before the next frame.
      await page.evaluate(
        () => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))),
      );
      const height = await page
        .locator('.page-title-row')
        .evaluate((row) => row.getBoundingClientRect().height);
      await page.setViewportSize(size);
      return height;
    };
    const headWithNotice = await phoneHeadRow();
    await openComments(page);
    await page.getByRole('button', { name: text.messageInterruptedRestore, exact: true }).click();
    await expect(page.getByRole('button', { name: text.messageInterruptedRestore })).toHaveCount(0);
    await expect(page.locator('.page-unsent')).toHaveCount(0);
    expect(await phoneHeadRow(), 'the head row ignores the notices row').toBe(headWithNotice);
    const heldBeforeRestore = held;
    await (await pageAction(page, 'Comments')).click();
    await (await selectionAction(page)).click();
    await page.frameLocator('iframe').locator('#quote').click();
    const restored = await inputFor(dialog);
    await expect.poll(() => composerText(restored)).toBe(body);
    expect(held).toBe(heldBeforeRestore);
  });
});

test('an interrupted reply returns to its original thread without sending', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const author = await pairBrowser(world, 'reload-reply');
    let armed = false;
    let held = 0;
    await author.context.routeWebSocket(/\/sync/, (ws) => {
      const server = ws.connectToServer();
      ws.onMessage((message) => {
        const type = (JSON.parse(String(message)) as { type: string }).type;
        if (armed && type === 'append') {
          held++;
          return;
        }
        server.send(message);
      });
      server.onMessage((message) => ws.send(message));
    });
    const created = createPage(world, 'Reload comment', '<p id="quote">Quoted passage.</p>');
    const page = await openPage(door, author, created);
    const mode = page.getByRole('button', { name: 'Selection mode', exact: true });
    await (await selectionAction(page)).click();
    await expect(mode).toHaveAttribute('aria-pressed', 'true');
    await page.frameLocator('iframe').locator('#quote').click();
    const dialog = page.getByRole('dialog', { name: 'Annotate selection' });
    const input = await inputFor(dialog);
    const first = 'The existing comment on this quote';
    await input.fill(first);
    await dialog
      .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
      .click();
    const panel = discussionThread(page);
    await expect(panel.getByTestId('comment-entry').filter({ hasText: first })).toHaveCount(1);
    await expect(dialog).toHaveCount(0);
    const body = 'An interrupted reply for this thread only';
    const reply = await inputFor(panel);
    await reply.fill(body);
    armed = true;
    await panel
      .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
      .click();
    await expect.poll(() => held, { timeout: 15_000 }).toBeGreaterThan(0);
    await page.reload();
    const recovery = page.getByRole('region', { name: text.unconfirmedMessages });
    await expect(recovery).toContainText(text.messageInterrupted);
    await expect(panel.getByTestId('comment-entry').filter({ hasText: first })).toHaveCount(1);
    const heldBeforeRestore = held;
    await recovery
      .getByRole('button', { name: text.messageInterruptedRestore, exact: true })
      .click();
    await expect.poll(async () => composerText(await inputFor(panel))).toBe(body);
    await expect(panel.getByRole('button', { name: text.messageInterruptedRestore })).toHaveCount(
      0,
    );
    expect(held).toBe(heldBeforeRestore);
  });
});

test('an answer the serve never took is not called answered, and a reload keeps it (#8921)', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const reader = await pairBrowser(world, 'reload-answer');
    let armed = false;
    let held = 0;
    await reader.context.routeWebSocket(/\/sync/, (ws) => {
      const server = ws.connectToServer();
      ws.onMessage((message) => {
        const type = (JSON.parse(String(message)) as { type: string }).type;
        if (armed && type === 'append') {
          held++;
          return;
        }
        server.send(message);
      });
      server.onMessage((message) => ws.send(message));
    });
    const question = '10000000-0000-4000-8000-000000000101';
    const created = createPage(
      world,
      'Reload answer',
      `<h1>Reload answer</h1><tmt-question data-id="${question}" data-kind="single"><p data-question>Keep the heading?</p><span data-choice>Yes</span><span data-choice>No</span></tmt-question>`,
      undefined,
      [{ id: question }],
    );
    const page = await openPage(door, reader, created);
    const group = page.locator('[data-question-group]');
    const line = group.locator('.question-line').first();
    await group.getByLabel('Yes', { exact: true }).check();
    armed = true;
    await group.getByRole('button', { name: /^Send answer/ }).click();
    await expect.poll(() => held, { timeout: 15_000 }).toBeGreaterThan(0);
    await expect(line).toHaveAttribute('data-state', 'sending');
    await page.reload();
    const notice = page.locator('.tmt-ui-shell-notices > .page-unsent[role="alert"]');
    await expect(notice).toContainText(text.messageInterrupted, { timeout: 15_000 });
    await notice.getByRole('button', { name: text.annotationUnsentOpen, exact: true }).click();
    await expect(page.getByTestId('saved-draft')).toContainText(
      'Answer to “Keep the heading?”: Yes',
    );
    const { threads } = JSON.parse(
      run(world, world.binaries.colab, ['threads', created.pageId, '--json']),
    );
    expect(threads).toHaveLength(0);
  });
});

/** An answer that is stored while the record of its Ask is not, and the page after a reload. */
async function untoldAnswer(world: AcceptanceWorld) {
  const door = await startDoor(world, await freePort());
  const agent = await world.startAgent('waiting-agent');
  const reader = await pairBrowser(world, 'reload-asked', { talk: true });
  // The answer's comment is stored; the record of its Ask, which goes before it, never is.
  let armed = false;
  let stored = false;
  let held = 0;
  let down = false;
  let loses = false;
  const lines: WebSocketRoute[] = [];
  const breakLines = () => {
    down = true;
    for (const ws of lines) void ws.close({ code: 1001 }).catch(() => {});
  };
  await reader.context.routeWebSocket(/\/sync/, (ws) => {
    if (down) return void ws.close({ code: 1001 });
    lines.push(ws);
    const server = ws.connectToServer();
    ws.onMessage((message) => {
      const type = (JSON.parse(String(message)) as { type: string }).type;
      if (loses && type === 'append') {
        loses = false;
        breakLines();
        return;
      }
      if (armed && stored && type === 'append') {
        held++;
        return;
      }
      if (armed && type === 'append') stored = true;
      server.send(message);
    });
    server.onMessage((message) => ws.send(message));
  });
  const question = '10000000-0000-4000-8000-000000000101';
  const created = createPage(
    world,
    'Told late',
    `<h1>Told late</h1><tmt-question data-id="${question}" data-kind="single"><p data-question>Keep the heading?</p><span data-choice>Yes</span><span data-choice>No</span></tmt-question>`,
    agent.pane,
    [{ id: question }],
  );
  const page = await openPage(door, reader, created);
  const appends = new Set<Request>();
  page.on('request', (request) => request.url().endsWith('/append') && appends.add(request));
  page.on('requestfinished', (request) => appends.delete(request));
  page.on('requestfailed', (request) => appends.delete(request));
  const group = page.locator('[data-question-group]');
  const line = group.locator('.question-line').first();
  const answers = () =>
    JSON.parse(run(world, world.binaries.colab, ['threads', created.pageId, '--json'])).threads;
  const told = () =>
    agent
      .received()
      .filter(({ message }) => String(message).includes('Answer to “Keep the heading?”'));
  await group.getByLabel('Yes', { exact: true }).check();
  armed = true;
  await group.getByRole('button', { name: /^Send answer/ }).click();
  await expect.poll(() => held, { timeout: 15_000 }).toBeGreaterThan(0);
  await expect(line).toHaveAttribute('data-state', 'sending');
  expect(answers()).toHaveLength(1);
  // The browser asks before the page goes; the person leaves all the same.
  const asked: string[] = [];
  page.once('dialog', (dialog) => {
    asked.push(dialog.type());
    void dialog.accept();
  });
  armed = false;
  await page.reload();
  expect(asked).toEqual(['beforeunload']);
  const notice = group.getByTestId('recipient-failure');
  await expect(notice).toContainText(`${agent.name} · ${text.askNotDelivered}`, {
    timeout: 20_000,
  });
  await expect(line).toHaveAttribute('data-state', 'undelivered');
  expect(told()).toHaveLength(0);
  const again = notice.getByRole('button', { name: text.askAgain, exact: true });
  return {
    page,
    door,
    group,
    line,
    notice,
    answers,
    told,
    again,
    /** Waits for the one message, and says what the page and the agent had when none came (#9785). */
    async heard() {
      await expect
        .poll(() => told().length, { timeout: 20_000 })
        .toBe(1)
        .catch(async (cause: unknown) => {
          const shown = await notice.allTextContents();
          const rows = agent.rows().map(({ event, stage }) => [event, stage]);
          throw new Error(
            `#9785 the agent heard nothing; the page: ${JSON.stringify([await line.getAttribute('data-state'), shown])}; the agent: ${JSON.stringify(rows)}; lines opened: ${lines.length}`,
            { cause },
          );
        });
    },
    /** Presses Ask again, and breaks the page's line to its machine while the press reads the
     * agents: before anything of it can be sent. The line comes back at once unless `mends` is off. */
    async pressAndBreak(mends = true) {
      let release = () => {};
      const broken = new Promise<void>((resolve) => (release = resolve));
      const held = new Set<Request>();
      await page.route(/\/append$/, async (route) => {
        held.add(route.request());
        await broken;
        await route.continue();
      });
      // The press joins a read of the agents that is already on its way. Let that one end first:
      // else the press is past its read, and the line breaks while the message goes out.
      await expect.poll(() => [...appends].filter((one) => !held.has(one)).length).toBe(0);
      await again.click();
      await expect(again).toHaveAttribute('aria-busy', 'true');
      await expect.poll(() => held.size).toBeGreaterThan(0);
      down = !mends;
      await Promise.all(lines.map((ws) => ws.close({ code: 1001 }).catch(() => {})));
      release();
    },
    mend: () => (down = false),
    /** The next record that the page stores is lost with the line, which stays broken. */
    loseRecord: () => (loses = true),
    broken: () => down,
  };
}

test('an answer stored before its agent was asked says so after a reload, and one press tells the agent (#9353)', async () => {
  await withWorld(async (world) => {
    const { page, line, notice, answers, told, again, heard } = await untoldAnswer(world);
    await again.click();
    await heard();
    await expect(line).toHaveAttribute('data-state', 'answered');
    await expect(notice).toHaveCount(0);
    await page.reload();
    await expect(line).toHaveAttribute('data-state', 'answered', { timeout: 20_000 });
    await expect(notice).toHaveCount(0);
    expect(told()).toHaveLength(1);
    expect(answers()).toHaveLength(1);
  });
});

test('one press on Ask again tells the agent once, though the line breaks under it (#9785)', async () => {
  await withWorld(async (world) => {
    const { line, notice, told, heard, pressAndBreak } = await untoldAnswer(world);
    await pressAndBreak();
    await heard();
    await expect(line).toHaveAttribute('data-state', 'answered');
    await expect(notice).toHaveCount(0);
    expect(told()).toHaveLength(1);
  });
});

test('Ask again says that nothing was sent when the line stays broken, and moves nothing (#9785)', async () => {
  const captureDir = process.env.COLAB_DISCUSSION_CAPTURE_DIR ?? test.info().outputPath('captures');
  mkdirSync(captureDir, { recursive: true });
  await withWorld(async (world) => {
    const { page, group, line, notice, told, again, heard, pressAndBreak, mend } =
      await untoldAnswer(world);
    const heights = () =>
      Promise.all([notice, group].map(async (node) => (await node.boundingBox())!.height));
    const before = await heights();
    await pressAndBreak(false);
    const reason = notice.getByRole('alert');
    await expect(reason).toHaveText(text.askRetryCancelled, { timeout: 15_000 });
    expect(await heights()).toEqual(before);
    mend();
    // It stays once the page is connected again, beside a button that works.
    await expect(again).toBeEnabled({ timeout: 30_000 });
    await expect(reason).toHaveText(text.askRetryCancelled);
    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: 900 });
      for (const theme of ['light', 'dark']) {
        await page.evaluate((theme) => (document.documentElement.dataset.theme = theme), theme);
        await page.screenshot({ path: `${captureDir}/9785-notice-${width}-${theme}.png` });
      }
      expect(
        await reason.evaluate((node) => {
          // In parts of a pixel: an ellipsis needs less than one.
          const words = node.ownerDocument.createRange();
          words.selectNodeContents(node);
          return words.getBoundingClientRect().width <= node.getBoundingClientRect().width + 0.02;
        }),
        `the whole reason shows at ${width}`,
      ).toBe(true);
    }
    expect(told()).toHaveLength(0);
    await again.click();
    await heard();
    await expect(line).toHaveAttribute('data-state', 'answered');
    await expect(notice).toHaveCount(0);
  });
});

for (const reload of [false, true])
  test(`an agent whose request was lost with the line is asked again once, ${reload ? 'after a reload' : 'without a reload'} (#9795)`, async () => {
    await withWorld(async (world) => {
      const { page, line, notice, told, again, heard, loseRecord, broken, mend } =
        await untoldAnswer(world);
      loseRecord();
      await again.click();
      await expect.poll(broken).toBe(true);
      await expect(notice).toContainText(text.askUnconfirmed);
      // Long enough that the page gives up the line, and opens a new one later.
      await page.waitForTimeout(4000);
      mend();
      if (reload) {
        page.on('dialog', (dialog) => void dialog.accept());
        await page.reload();
      }
      await expect(notice).toContainText(text.askUnconfirmed, { timeout: 30_000 });
      await expect(again).toBeEnabled({ timeout: 30_000 });
      // The request is stored now, and no agent hears of it before the person asks.
      expect(told()).toHaveLength(0);
      await again.click();
      await heard();
      await expect(notice).toHaveCount(0);
      await expect(line).toHaveAttribute('data-state', 'answered');
      await page.reload();
      await expect(line).toHaveAttribute('data-state', 'answered', { timeout: 20_000 });
      expect(told()).toHaveLength(1);
    });
  });

for (const arrived of [false, true])
  test(`an answer whose delivery nobody could confirm is asked again once, ${arrived ? 'though it had arrived' : 'as it never arrived'} (#9404)`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const agent = await world.startAgent('maybe-agent');
      const reader = await pairBrowser(world, 'ask-again-once', { talk: true });
      const question = '10000000-0000-4000-8000-000000000102';
      const created = createPage(
        world,
        'Told once',
        `<h1>Told once</h1><tmt-question data-id="${question}" data-kind="single"><p data-question>Keep the heading?</p><span data-choice>Yes</span><span data-choice>No</span></tmt-question>`,
        agent.pane,
        [{ id: question }],
      );
      const page = await openPage(door, reader, created);
      const told = () =>
        agent
          .received()
          .filter(({ message }) => String(message).includes('Answer to “Keep the heading?”'));
      // The line breaks as the Ask goes out, and nothing can be read of it until the person acts.
      let broken = true;
      let lost = 0;
      await page.route('**/append', async (route) => {
        const request = route.request();
        const operation =
          request.method() === 'POST'
            ? (request.postDataJSON() as { operation: string }).operation
            : '';
        if (!broken || !['dispatch.create', 'operation.show'].includes(operation))
          return route.continue();
        if (operation === 'dispatch.create') {
          if (arrived) await route.fetch();
          lost++;
        }
        await route.abort('connectionfailed').catch(() => {});
      });
      const group = page.locator('[data-question-group]');
      await group.getByLabel('Yes', { exact: true }).check();
      await group.getByRole('button', { name: /^Send answer/ }).click();
      await expect.poll(() => lost, { timeout: 15_000 }).toBe(1);
      page.on('dialog', (dialog) => void dialog.accept());
      await page.reload();
      const notice = group.getByTestId('recipient-failure');
      await expect(notice).toContainText(`${agent.name} · ${text.askUnconfirmed}`, {
        timeout: 20_000,
      });
      const again = notice.getByRole('button', { name: text.askAgain, exact: true });
      await expect(again).toBeEnabled();
      // Nothing goes by itself.
      expect(told()).toHaveLength(arrived ? 1 : 0);
      broken = false;
      await again.click();
      await expect(notice).toHaveCount(0, { timeout: 20_000 });
      await expect(group.locator('.question-line').first()).toHaveAttribute(
        'data-state',
        'answered',
      );
      await expect.poll(() => told().length, { timeout: 20_000 }).toBe(1);
      await page.reload();
      await expect(group.locator('.question-line').first()).toHaveAttribute(
        'data-state',
        'answered',
        { timeout: 20_000 },
      );
      expect(told()).toHaveLength(1);
      expect(
        JSON.parse(run(world, world.binaries.colab, ['threads', created.pageId, '--json'])).threads,
      ).toHaveLength(1);
    });
  });

test('a lost receipt does not publish another Chat copy after reload', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const author = await pairBrowser(world, 'reload-receipt');
    let armed = false;
    let appends = 0;
    let heldReceipts = 0;
    await author.context.routeWebSocket(/\/sync/, (ws) => {
      const server = ws.connectToServer();
      ws.onMessage((message) => {
        const type = (JSON.parse(String(message)) as { type: string }).type;
        if (armed && type === 'append') appends++;
        server.send(message);
      });
      server.onMessage((message) => {
        const type = (JSON.parse(String(message)) as { type: string }).type;
        if (armed && appends && type === 'receipt') {
          heldReceipts++;
          return;
        }
        ws.send(message);
      });
    });
    const created = createPage(world, 'Reload receipt', '<h1>Reload receipt</h1>');
    const page = await openPage(door, author, created);
    await openChat(page);
    const panel = page.getByTestId('chat-panel');
    const input = await inputFor(panel);
    const body = 'One committed chat with a lost receipt';
    await input.fill(body);
    armed = true;
    await panel
      .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
      .click();
    await expect.poll(() => heldReceipts, { timeout: 15_000 }).toBeGreaterThan(0);
    const sentBeforeReload = appends;
    await page.reload();
    await openChat(page);
    const entries = page
      .getByTestId('chat-panel')
      .getByTestId('comment-entry')
      .filter({ hasText: body });
    await expect(entries).toHaveCount(1, { timeout: 30_000 });
    expect(appends).toBe(sentBeforeReload);
  });
});

test('a message that arrived is not unconfirmed too after a reload, and an equal one that did not is (#9419)', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const author = await pairBrowser(world, 'arrived-copy');
    let lose: 'receipt' | 'append' | undefined;
    let lost = 0;
    await author.context.routeWebSocket(/\/sync/, (ws) => {
      const server = ws.connectToServer();
      let sent = false;
      ws.onMessage((message) => {
        const append = (JSON.parse(String(message)) as { type: string }).type === 'append';
        if (append && lose === 'append') return void lost++;
        if (append && lose) sent = true;
        server.send(message);
      });
      server.onMessage((message) => {
        const { type } = JSON.parse(String(message)) as { type: string };
        if (sent && lose === 'receipt' && type === 'receipt') return void lost++;
        ws.send(message);
      });
    });
    // Each notice of an unconfirmed message that a person could see while the page loads.
    await author.context.addInitScript(() => {
      const seen: string[] = [];
      Object.assign(window, { unconfirmedSeen: seen });
      const look = () => {
        const chat = document.querySelector('button[aria-label*="unconfirmed"]');
        const row = document.querySelector('.page-unsent');
        if (chat || row) seen.push((chat ?? row)!.outerHTML.slice(0, 200));
        requestAnimationFrame(look);
      };
      requestAnimationFrame(look);
    });
    const seen = (page: Page) =>
      page.evaluate(() => (window as unknown as { unconfirmedSeen: string[] }).unconfirmedSeen);
    const created = createPage(world, 'Arrived copy', '<p id="quote">Quoted passage.</p>');
    const page = await openPage(door, author, created);
    const send = { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true };
    const panel = page.getByTestId('chat-panel');
    const reload = async () => {
      await expect.poll(() => lost, { timeout: 15_000 }).toBeGreaterThan(0);
      lose = undefined;
      lost = 0;
      await page.reload();
    };

    const said = 'One message whose receipt was lost';
    await openChat(page);
    await (await inputFor(panel)).fill(said);
    lose = 'receipt';
    await panel.getByRole('button', send).click();
    await reload();
    await openChat(page);
    const entries = panel.getByTestId('comment-entry').filter({ hasText: said });
    await expect(entries).toHaveCount(1, { timeout: 30_000 });
    await expect(panel).not.toContainText(text.messageInterrupted);
    await closeRestoredChat(page);
    await expect(chatAction(page)).toHaveAccessibleName('Chat');
    expect(await seen(page)).toEqual([]);

    await (await selectionAction(page)).click();
    await page.frameLocator('iframe').locator('#quote').click();
    const dialog = page.getByRole('dialog', { name: 'Annotate selection' });
    await (await inputFor(dialog)).fill('A comment whose receipt was lost');
    lose = 'receipt';
    await dialog.getByRole('button', send).click();
    await reload();
    await (await pageAction(page, 'Comments')).click();
    await expect(page.getByText('A comment whose receipt was lost').first()).toBeVisible({
      timeout: 30_000,
    });
    await expect(page.getByText(text.messageInterrupted)).toHaveCount(0);
    expect(await seen(page)).toEqual([]);

    // The same words again, and this time they never leave the browser: two messages, one arrived.
    await openChat(page);
    await (await inputFor(panel)).fill(said);
    lose = 'append';
    await panel.getByRole('button', send).click();
    await reload();
    await closeRestoredChat(page);
    await expect(chatAction(page)).toHaveAccessibleName('Chat · 1 unconfirmed', {
      timeout: 15_000,
    });
    await openChat(page);
    await expect(entries).toHaveCount(1, { timeout: 30_000 });
    await expect(panel.getByTestId('saved-draft')).toHaveCount(1);

    // The next message takes it along: it arrives under its own ID, and its notice goes by itself.
    await (await inputFor(panel)).fill('The next message');
    await panel.getByRole('button', send).click();
    await expect(entries).toHaveCount(2, { timeout: 30_000 });
    await expect(panel.getByTestId('saved-draft')).toHaveCount(0);
    await closeRestoredChat(page);
    await expect(chatAction(page)).toHaveAccessibleName('Chat');
  });
});

test('the first Chat messages of two tabs, sent at once, both stand in Chat (#9350)', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'two-tabs');
    const created = createPage(world, 'Two tabs', '<p>Two tabs.</p>');
    // Nothing leaves either tab until both have sent, so neither knows of the other's message.
    let holding = false;
    const held: (() => void)[] = [];
    await browser.context.routeWebSocket(/\/sync/, (tab) => {
      const server = tab.connectToServer();
      tab.onMessage((message) => {
        if (holding) held.push(() => server.send(message));
        else server.send(message);
      });
    });
    const first = await openPage(door, browser, created);
    const second = await browser.context.newPage();
    await second.goto(first.url());
    const said = ['From the first tab', 'From the second tab'];
    const tabs = [first, second];
    for (const [n, tab] of tabs.entries()) {
      await openChat(tab);
      await (await inputFor(chatRegion(tab))).fill(said[n]!);
    }
    holding = true;
    for (const tab of tabs) {
      await chatRegion(tab)
        .getByRole('button', { name: /^(?:Send|Comment)$/ })
        .click();
      await expect(chatRegion(tab).getByTestId('comment-echo')).toHaveCount(1);
    }
    // One tab writes, and the other has decided too and waits for its turn.
    await expect
      .poll(() =>
        first.evaluate(async () => {
          const { held, pending } = await navigator.locks.query();
          return [held, pending].map(
            (locks) => locks!.filter(({ name }) => name!.startsWith('discussion:')).length,
          );
        }),
      )
      .toEqual([1, 1]);
    holding = false;
    for (const send of held.splice(0)) send();
    const stands = async () => {
      for (const tab of tabs) {
        const entries = chatRegion(tab).getByTestId('comment-entry');
        await expect(entries).toHaveCount(2, { timeout: 30_000 });
        for (const words of said) await expect(entries.filter({ hasText: words })).toHaveCount(1);
        await expect(chatRegion(tab).getByRole('alert')).toHaveCount(0);
      }
    };
    await stands();
    for (const tab of tabs) {
      await tab.reload();
      await openChat(tab);
    }
    await stands();
  });
});

// Remote refuses a device whose clock is more than 60 seconds off, so a fast one stays within that.
for (const [clock, ahead] of [
  ['the same clock', 0],
  ['one clock 40 seconds fast', 40_000],
] as const)
  test(`messages of two devices stand in Chat in the order they were sent, each new one in view, ${clock} (#9369)`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const created = createPage(world, 'Two devices', '<p>Two devices.</p>');
      const pages: Page[] = [];
      for (const name of ['phone', 'laptop']) {
        const page = await openPage(door, await pairBrowser(world, name), created);
        await page.setViewportSize({ width: 390, height: 844 });
        await openChat(page);
        if (name === 'phone')
          await page.evaluate((ahead) => {
            const real = Date.now.bind(Date);
            Date.now = () => real() + ahead;
          }, ahead);
        pages.push(page);
      }
      // Enough lines that a message put anywhere but at the end is out of sight.
      const said: string[] = [];
      for (let n = 0; n < 6; n++) {
        const words = `Message ${n + 1} from the ${n % 2 ? 'laptop' : 'phone'}`;
        said.push(words);
        const from = chatRegion(pages[n % 2]!);
        await (await inputFor(from)).fill([words, ...'abcdefgh'].join('\n'));
        await from.getByRole('button', { name: /^(?:Send|Comment)$/ }).click();
        for (const page of pages) {
          const entries = chatRegion(page).getByTestId('comment-entry');
          await expect(entries).toHaveCount(said.length);
          await expect(entries.last()).toContainText(words);
          // The other device did nothing but have its Chat open.
          await expect(entries.last()).toBeInViewport({ ratio: 0.99 });
        }
      }
      const inOrder = async () => {
        for (const page of pages)
          for (const [n, words] of said.entries())
            await expect(chatRegion(page).getByTestId('comment-entry').nth(n)).toContainText(words);
      };
      await inOrder();
      // Neither device shows a time that is still to come.
      for (const page of pages)
        await expect(chatRegion(page).getByText(/\bin \d+[mhd]\b/)).toHaveCount(0);
      if (!ahead)
        await captureResponsive(pages[0]!, 'two-devices', () =>
          pages[0]!
            .waitForFunction(() =>
              document.getAnimations().every((animation) => animation.playState !== 'running'),
            )
            .then(() => {}),
        );
      await pages[0]!.setViewportSize({ width: 390, height: 844 });
      // A reader who has scrolled up stays where they are, and Chat says that there is more.
      const [phone, laptop] = pages.map((page) => chatRegion(page)) as [Locator, Locator];
      const oldest = phone.getByTestId('comment-entry').first();
      await oldest.scrollIntoViewIfNeeded();
      const place = () => oldest.evaluate((node) => node.getBoundingClientRect().top);
      const before = await place();
      said.push('Message 7 from the laptop');
      await (await inputFor(laptop)).fill(said.at(-1)!);
      await laptop.getByRole('button', { name: /^(?:Send|Comment)$/ }).click();
      await expect(phone.getByTestId('comment-entry')).toHaveCount(said.length);
      const more = phone.getByRole('button', { name: text.newMessages });
      await expect(more).toBeVisible();
      expect(await place()).toBe(before);
      await more.click();
      await expect(phone.getByTestId('comment-entry').last()).toBeInViewport({ ratio: 0.99 });
      await expect(more).toHaveCount(0);
      for (const page of pages) {
        await page.reload();
        await openChat(page);
        await expect(chatRegion(page).getByTestId('comment-entry')).toHaveCount(said.length);
        await expect(chatRegion(page).getByTestId('comment-entry').last()).toBeInViewport();
      }
      await inOrder();
    });
  });

test('UPGRADE95 an answer that was stuck in the released version', async () => {
  test.setTimeout(180_000);
  const way = process.env.HELPER!;
  await withWorld(async (world) => {
    const fresh = world.binaries.colab;
    const use = (file: string) => {
      world.binaries.colab = file;
      rmSync(nodePath.join((world as unknown as { wrapperDirectory: string }).wrapperDirectory, 'tmt-page'), { force: true });
      world.linkExtensions();
    };
    use(nodePath.join(nodePath.dirname(fresh), 'tmt-page-old'));
    const { page, door, line, notice, told, again, loseRecord, broken, mend } = await untoldAnswer(world);
    // The names are fixed, so the scripts that the browser loaded are told apart by content.
    let loaded: Promise<string>[] = [];
    page.on('response', (response) => {
      if (response.request().resourceType() !== 'script' || !response.ok()) return;
      loaded.push(
        // The body of a script that a reload cut off may never come.
        Promise.race([
          response.body().then(
            (body) => createHash('sha256').update(body).digest('hex').slice(0, 12),
            () => 'unread',
          ),
          new Promise<string>((resolve) => setTimeout(() => resolve('cut off'), 5000)),
        ]),
      );
    });
    const app = async () => {
      const all = await Promise.all(loaded);
      console.log('SCRIPTS95', all.length, 'cut off', all.filter((h) => h === 'cut off').length);
      const found = [...new Set(all)].sort();
      loaded = [];
      return found;
    };
    const version = () => run(world, world.binaries.colab, ['--version']).trim();
    const shown = async () => `${await line.getAttribute('data-state')} ${JSON.stringify(await notice.allTextContents())}`;
    page.on('dialog', (dialog) => void dialog.accept());
    loseRecord();
    await again.click();
    await expect.poll(broken).toBe(true);
    await page.waitForTimeout(4000);
    mend();
    await page.reload();
    await expect(again).toBeEnabled({ timeout: 30_000 });
    await again.click();
    await expect(notice).toContainText('could not be prepared', { timeout: 20_000 });
    const old = await app();
    expect(old.length).toBeGreaterThan(0);
    const steps = [`old ${version()}: ${await shown()} told ${told().length}`];
    await restartColab(world, door, async () => use(fresh));
    await page.reload();
    await expect(again).toBeEnabled({ timeout: 30_000 });
    const now = await app();
    expect(now.length).toBeGreaterThan(0);
    // Something that the old page never loaded: the new program runs in the browser.
    expect(now.filter((hash) => hash.length === 12 && !old.includes(hash))).not.toEqual([]);
    steps.push(`upgraded ${version()}: ${await shown()} told ${told().length}`);
    if (way === 'comment') {
      await selectInRenderer(page, 'h1');
      await page.getByTestId('selection-ask').click();
      const compose = page.locator('.annotation-new');
      const input = await inputFor(compose, 'waiting-agent');
      await input.fill('A plain comment');
      await input.press('Enter');
      await expect(page.locator('[data-testid=comment-entry]').filter({ hasText: 'A plain comment' })).toBeVisible();
      await page.waitForTimeout(3000);
    } else if (way === 'chat') {
      await openChat(page);
      const input = page.getByTestId('chat-panel').getByRole('combobox', { name: 'Message' });
      await input.fill('A plain message');
      await input.press('Enter');
      await page.waitForTimeout(4000);
    }
    steps.push(`after ${way}: ${await shown()} told ${told().length}`);
    if (way !== 'none') {
      await page.keyboard.press('Escape');
      await page.reload();
      await expect(again).toBeEnabled({ timeout: 30_000 });
    }
    await again.click();
    await page.waitForTimeout(8000);
    steps.push(`pressed: ${await shown()} told ${told().length}`);
    await page.reload();
    await page.waitForTimeout(5000);
    steps.push(`reloaded: ${await shown()} told ${told().length}`);
    console.log('UPGRADE95', way, JSON.stringify(steps));
  });
});
