import { expect, test, type Page } from '@playwright/test';
import { commentsRegion, discussionThread, showLastCards } from '../test/comments-region.js';
import { text } from '../src/strings.js';
import { chooseThreadFilter, pageAction, selectDiscussion } from '../test/page-actions.js';
import { slowFrame } from './slow-frame.js';

/**
 * An admitted update on a large page re-renders what changed. A reply to one thread updates that
 * thread; the document, its highlights and the other threads are not touched again.
 */
const fixture = '/test/ask-page-browser.tsx';
const run = (page: Page, method: string, argument?: unknown) =>
  page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
const frame = (page: Page) => page.frameLocator('#ask-page-fixture iframe');

/** What the parent sends the document frame, by type: the cost of "re-rendering the page". */
async function countFrameMessages(page: Page) {
  await page.addInitScript(() => {
    const counts: Record<string, number> = {};
    Object.defineProperty(window, 'frameMessages', { value: counts });
    const post = MessagePort.prototype.postMessage;
    MessagePort.prototype.postMessage = function (
      this: MessagePort,
      message: unknown,
      ...rest: never[]
    ) {
      const type = (message as { type?: string } | null)?.type;
      if (type?.startsWith('colab.render.')) counts[type] = (counts[type] ?? 0) + 1;
      return post.call(this, message, ...(rest as []));
    } as typeof post;
  });
}
const frames = (page: Page) =>
  page.evaluate(
    () =>
      new Promise<void>((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
      ),
  );
/** Returns the counts once the frame has been sent nothing for several frames in a row. */
async function quiet(page: Page) {
  let last = '';
  for (let steady = 0, tries = 0; steady < 5; tries++) {
    if (tries > 200) throw new Error('The page never went quiet');
    await frames(page);
    const now = JSON.stringify(await messages(page));
    steady = now === last ? steady + 1 : 0;
    last = now;
  }
  return JSON.parse(last) as Record<string, number>;
}
const messages = (page: Page) =>
  page.evaluate(() => ({
    ...(window as unknown as { frameMessages: Record<string, number> }).frameMessages,
  }));

// Matching once had 20 ms for the whole page, and then dropped every mark (#8157).
test('a large page draws every thread mark when matching takes many slices', async ({ page }) => {
  await slowFrame(page, 0.3);
  await page.goto('/');
  await run(page, 'mount', { statusAgents: true });
  await run(page, 'largePage', { paragraphs: 400, threads: 120 });
  await expect(frame(page).locator('[data-colab-thread]')).toHaveCount(120);
});

// The paired-writers page has 40 sections and a script. Cover the same restore on a
// plain page too, where the original frame receives the edit (#7929, #8005).
for (const scripted of [false, true]) {
  const mode = scripted ? 'in a replacement frame' : 'in place';
  test(`restoring a quote after an agent reply ${mode}`, async ({ page }) => {
    await slowFrame(page, 0.3);
    await page.goto('/');
    await run(page, 'mount', { statusAgents: true });
    const context = '<section><h2>Context</h2><p>Details for review.</p></section>'.repeat(40);
    const quote = 'Exact <em>selected</em> text';
    const source = `<p id="quote">${quote}</p>${context}${scripted ? '<script></script>' : ''}`;
    await run(page, 'change', source.replace(quote, 'The source was updated.'));
    const passage = frame(page).locator('#quote');
    await expect(passage).toHaveText('The source was updated.');
    await run(page, 'conversation', {
      surface: 'thread',
      state: 'waiting',
      message: 'Explain this.',
    });
    await (await pageAction(page, 'Comments')).click();
    await selectDiscussion(page, 'Explain this.');
    const thread = discussionThread(page);
    const warning = thread.getByText(text.commentQuoteChanged);
    await expect(thread).toHaveAttribute('data-anchor', 'detached');
    await expect(warning).toBeVisible();
    await run(page, 'advanceChatOperation', 'replied');
    const reply = thread.getByTestId('ask-reply');
    await expect(reply).toHaveText('Reply to the first message.');

    const renderer = page.locator('#ask-page-fixture iframe');
    const before = await renderer.getAttribute('data-render-id');
    await run(page, 'change', source);
    await expect(passage).toHaveText('Exact selected text');
    if (scripted) await expect(renderer).not.toHaveAttribute('data-render-id', before!);
    else await expect(renderer).toHaveAttribute('data-render-id', before!);
    await expect(thread).toHaveAttribute('data-anchor', 'attached');
    await expect(warning).toHaveCount(0);
    await expect(frame(page).locator('[data-colab-thread]')).toHaveCount(1);

    // Check again after Live republishes the same discussion with a new reply.
    await run(page, 'updateWindowReply');
    await expect(reply).toHaveText('Updated associated agent reply.');
    await expect(thread).toHaveAttribute('data-anchor', 'attached');
    await expect(warning).toHaveCount(0);
  });
}

test('a comment whose text the page could not get to says so, and not that it changed', async ({
  page,
}) => {
  await slowFrame(page, 5);
  await page.goto('/');
  await run(page, 'mount', { statusAgents: true });
  await run(page, 'largePage', { paragraphs: 400, threads: 120 });
  await (await pageAction(page, 'Comments')).click();
  const drawer = commentsRegion(page);
  await chooseThreadFilter(page, 'All');
  const cards = drawer.getByTestId('comments-list').getByRole('button');
  await showLastCards(page, 120);
  await cards.filter({ hasText: 'Comment on paragraph 7.' }).click();
  await expect(drawer.getByText(text.commentQuoteUnsearched)).toBeVisible();
  await expect(drawer.getByText(text.commentQuoteChanged)).toHaveCount(0);
});

const sendAnswer = { name: 'Send answer · to @Agent 1', exact: true };
/** The three blocks in both themes, kept with the test output for the visual review. */
async function captureBlocks(page: Page, name: string) {
  const bar = page.locator('[data-inline-review] .needs-you-bar');
  const colour = () => bar.evaluate((node) => getComputedStyle(node).color);
  await page.emulateMedia({ colorScheme: 'light' });
  const light = await colour();
  await page.screenshot({ path: test.info().outputPath(`${name}-light.png`) });
  await page.emulateMedia({ colorScheme: 'dark' });
  await expect.poll(colour).not.toBe(light);
  await page.screenshot({ path: test.info().outputPath(`${name}-dark.png`) });
}

// They shared one 20 ms limit, and then Send stayed disabled without a reason (#8172).
test('a question, review and reading on a long page work when the lookup takes many slices', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 1000 });
  await slowFrame(page, 0.3);
  await page.goto('/');
  await run(page, 'mount', { statusAgents: true });
  await run(page, 'longBlocks', { paragraphs: 400 });
  const card = page.locator('.question-group-card');
  await card.getByLabel('Keep it', { exact: true }).check();
  await expect(card.getByRole('button', sendAnswer)).toBeEnabled();
  await expect(card.getByText(text.questionUnsearched)).toHaveCount(0);
  const review = page.locator('[data-inline-review]');
  await expect(review.getByRole('button', { name: text.reviewConfirm, exact: true })).toBeEnabled();
  const reading = page.locator('[data-inline-reading]');
  await expect(reading.getByRole('button', { name: text.readingMark, exact: true })).toBeEnabled();
  await captureBlocks(page, 'found');
});

test('a question, review and reading the page could not get to say so', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 });
  await slowFrame(page, 5);
  await page.goto('/');
  await run(page, 'mount', { statusAgents: true });
  await run(page, 'longBlocks', { paragraphs: 400 });
  const card = page.locator('.question-group-card');
  await card.getByLabel('Keep it', { exact: true }).check();
  await expect(card.getByText(text.questionUnsearched)).toBeVisible();
  await expect(card.getByRole('button', sendAnswer)).toBeDisabled();
  for (const band of ['[data-inline-review]', '[data-inline-reading]']) {
    await expect(page.locator(band).getByText(text.blockUnsearchedWhy)).toBeVisible();
    await expect(page.locator(band).getByRole('button')).toHaveCount(0);
  }
  await captureBlocks(page, 'not-found');
});

test('a reply on a large page updates its thread and leaves the document alone', async ({
  page,
}) => {
  await countFrameMessages(page);
  await page.goto('/');
  await run(page, 'mount', { statusAgents: true });
  await run(page, 'largePage', { paragraphs: 400, threads: 120 });
  await expect(frame(page).locator('[data-colab-thread]')).toHaveCount(120);
  await (await pageAction(page, 'Comments')).click();
  const drawer = commentsRegion(page);
  // Open the target card directly. Walking back from the newest thread renders
  // more than a hundred unrelated discussions before the measurement starts.
  await chooseThreadFilter(page, 'All');
  const cards = drawer.getByTestId('comments-list').getByRole('button');
  await showLastCards(page, 120);
  await cards.filter({ hasText: 'Comment on paragraph 7.' }).click();
  await expect(
    drawer.getByTestId('comment-entry').getByText('Comment on paragraph 7.'),
  ).toBeVisible();
  // Let the opening work settle, then count only what the reply causes.
  const before = await quiet(page);
  await run(page, 'largePageReply', 7);
  await expect(drawer.getByText('Reply 1 on paragraph 7.')).toBeVisible();
  const after = await quiet(page);
  const caused = Object.fromEntries(
    Object.keys({ ...before, ...after })
      .map((type) => [type, (after[type] ?? 0) - (before[type] ?? 0)])
      .filter(([, n]) => n),
  );
  expect(caused).toEqual({});
});

test('an update that changes no thread leaves the document alone on a large page', async ({
  page,
}) => {
  await countFrameMessages(page);
  await page.goto('/');
  await run(page, 'mount', { statusAgents: true });
  await run(page, 'largePage', { paragraphs: 400, threads: 120 });
  await expect(frame(page).locator('[data-colab-thread]')).toHaveCount(120);
  const before = await quiet(page);
  // Live publishes a fresh copy of the whole projection; here only the title differs.
  await run(page, 'unrelatedWindowUpdate');
  await expect(page).toHaveTitle(/Unrelated live title/);
  expect(await quiet(page)).toEqual(before);

  const renderer = page.locator('#ask-page-fixture iframe');
  const renderId = await renderer.getAttribute('data-render-id');
  const digest = await renderer.getAttribute('data-source-digest');
  const source = await run(page, 'currentSource');
  await run(page, 'change', `${source}<p>Content added after the threads.</p>`);
  await expect(frame(page).getByText('Content added after the threads.')).toBeVisible();
  await expect(renderer).not.toHaveAttribute('data-source-digest', digest!);
  await expect(renderer).toHaveAttribute('data-render-id', renderId!);
  await expect(frame(page).locator('[data-colab-thread]')).toHaveCount(120);
  expect((await quiet(page))['colab.render.highlight']).toBe(before['colab.render.highlight']);
});
