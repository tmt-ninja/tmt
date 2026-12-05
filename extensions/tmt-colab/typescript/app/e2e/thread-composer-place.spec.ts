import { expect, test, type Locator, type Page } from '@playwright/test';
import { capturePath } from './captures.js';
import { commentsClose, commentsRegion, discussionThread } from '../test/comments-region.js';
import { attach } from '../test/attachment-page.js';

/**
 * A reply that arrives while the reader is in a thread never moves the composer under them
 * (UX ruling on #4144): after its first send a selection's window takes the Comments region like a
 * selected thread (#7026, m3), so the new message appears above a composer pinned at its bottom.
 * Draft, caret and focus are never disturbed.
 */
const fixture = '/test/ask-page-browser.tsx';
const run = (page: Page, method: string, argument?: unknown) =>
  page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
const look = process.env.COLAB_LOOK ?? '1440:light';

async function open(page: Page) {
  const [width, scheme] = look.split(':');
  await page.setViewportSize({ width: Number(width), height: 900 });
  await page.emulateMedia({ colorScheme: scheme === 'dark' ? 'dark' : 'light' });
  await page.goto('/');
  await run(page, 'mount', { observeSend: true });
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
  const window = page.getByTestId('annotation-window');
  await expect(window).toBeVisible();
  const input = window.getByRole('combobox', { name: 'Message', exact: true });
  await expect(input).toBeVisible();
  await input.fill('@');
  await page.getByRole('option').first().click();
  await input.fill('@Agent 1 Please read this');
  await input.press('Enter');
  await expect(page.getByTestId('comment-entry')).toHaveCount(1);
  return discussionThread(page);
}
/** The composer's helper line has said who is asked: its text, and so its line count, is settled. */
const settled = (thread: Locator) =>
  expect(thread.locator('.annotation-hint[role="status"]')).toContainText('Enter to send');
const place = (target: Locator) =>
  target.evaluate((node) => {
    const box = node.getBoundingClientRect();
    return { y: Math.round(box.y), height: Math.round(box.height), bottom: Math.round(box.bottom) };
  });

test('a reply that arrives grows the thread above a composer that stays where it is', async ({
  page,
}) => {
  const thread = await open(page);
  const composer = thread.locator('.conversation-composer');
  const input = thread.getByRole('combobox', { name: 'Message', exact: true });
  await settled(thread);
  await input.click();
  await input.pressSequentially('A draft');
  const before = { composer: await place(composer), window: await place(thread) };
  if (process.env.COLAB_CAPTURE_DIR)
    await page.screenshot({ path: capturePath(`composer-before-${look.replace(':', '-')}.png`) });
  await run(page, 'windowReply');
  await expect(thread.getByText('Exact associated agent reply.')).toBeVisible();
  if (process.env.COLAB_CAPTURE_DIR)
    await page.screenshot({ path: capturePath(`composer-after-${look.replace(':', '-')}.png`) });
  const after = { composer: await place(composer), window: await place(thread) };
  expect(after.composer.y).toBe(before.composer.y);
  expect(after.composer.height).toBe(before.composer.height);
  // The window holds the whole Comments region before and after: its history takes the reply.
  const region = await place(commentsRegion(page).locator('.discussion-region'));
  expect(before.window).toEqual(after.window);
  expect(after.window.bottom).toBe(region.bottom);
  const reply = await thread.getByText('Exact associated agent reply.').boundingBox();
  expect(reply!.y + reply!.height).toBeLessThanOrEqual(after.composer.y);
  await expect(input).toBeFocused();
  await expect(input).toHaveText('A draft', { useInnerText: true });
});

const marker = (page: Page, index: number) =>
  page.frameLocator('#ask-page-fixture iframe').locator('[data-colab-thread]').nth(index);
async function twoThreads(page: Page) {
  await page.goto('/');
  await run(page, 'mount');
  await run(page, 'largePage', { paragraphs: 3, threads: 2 });
  // The second thread is taller than the first one was when its reply lifted the window.
  await run(page, 'largePageReply', 1);
  await expect(marker(page, 1)).toBeVisible();
}

test('a Discussion view switched to another thread starts from that thread’s own place', async ({
  page,
}) => {
  // The control: the second thread opened with nothing before it.
  await twoThreads(page);
  await marker(page, 1).click();
  await settled(page.getByTestId('comment-thread'));
  const control = await place(page.getByTestId('comment-thread'));
  // A reply lifted the first thread's Discussion view; the switch must not carry that over.
  await twoThreads(page);
  await marker(page, 0).click();
  const first = page.getByTestId('comment-thread');
  await expect(first.getByTestId('comment-entry')).toHaveCount(1);
  await run(page, 'largePageReply', 0);
  await expect(first.getByTestId('comment-entry')).toHaveCount(2);
  await commentsClose(page, 'discussion').click();
  await marker(page, 1).click();
  await expect(page.getByTestId('comment-thread')).toHaveAttribute(
    'data-thread-id',
    await marker(page, 1).evaluate((node) =>
      (node.getAttribute('data-colab-thread') ?? '').split(':').at(-1)!,
    ),
  );
  await settled(page.getByTestId('comment-thread'));
  const switched = await place(page.getByTestId('comment-thread'));
  expect(Math.abs(switched.y - control.y)).toBeLessThanOrEqual(1);
  expect(Math.abs(switched.height - control.height)).toBeLessThanOrEqual(1);
});

async function history(page: Page, attachments = false) {
  await page.goto('/');
  await run(page, 'mount', { history: 'thread', attachments });
  await page.frameLocator('#ask-page-fixture iframe').locator('[data-colab-thread]').click();
  const thread = page.getByTestId('comment-thread');
  await expect(thread).toBeVisible();
  await settled(thread);
  return thread;
}
const distance = (messages: Locator) =>
  messages.evaluate((node) => node.scrollHeight - node.clientHeight - node.scrollTop);

test('in a long thread a reader at the bottom stays pinned and the composer holds', async ({
  page,
}) => {
  const thread = await history(page);
  const messages = commentsRegion(page).locator('.discussion-region');
  const composer = thread.locator('.conversation-composer');
  await expect.poll(() => distance(messages)).toBeLessThanOrEqual(1);
  // Compare actual coordinates: rounding each side first can turn a subpixel offset into 1px.
  const before = (await composer.boundingBox())!;
  await run(page, 'scrollArrival');
  await expect(thread.getByTestId('comment-entry')).toHaveCount(41);
  await expect.poll(() => distance(messages)).toBeLessThanOrEqual(1);
  const after = (await composer.boundingBox())!;
  expect(Math.abs(after.y - before.y)).toBeLessThanOrEqual(0.25);
  expect(Math.abs(after.height - before.height)).toBeLessThanOrEqual(0.25);
});

test('in a long thread a reader scrolled up is held and the composer holds', async ({ page }) => {
  const thread = await history(page);
  const scroller = thread.locator(
    'xpath=ancestor::div[contains(concat(" ", normalize-space(@class), " "), " discussion-region " )]',
  );
  const composer = thread.locator('.conversation-composer');
  await scroller.evaluate((node) => {
    node.scrollTop = 150;
  });
  await scroller.evaluate(
    () => new Promise<void>((resolve) => requestAnimationFrame(() => resolve())),
  );
  const top = await scroller.evaluate((node) => node.scrollTop);
  expect(top).toBe(150);
  const before = await place(composer);
  const beforeBox = (await composer.boundingBox())!;
  await run(page, 'scrollArrival');
  await expect(thread.getByTestId('comment-entry')).toHaveCount(41);
  await expect.poll(() => scroller.evaluate((node) => node.scrollTop)).toBe(top);
  expect(await place(composer)).toEqual(before);
  expect(Math.abs((await composer.boundingBox())!.y - beforeBox.y)).toBeLessThanOrEqual(0.01);
});

test('a draft with an attachment stays fixed when a thread receives a message', async ({
  page,
}) => {
  const thread = await history(page, true);
  const composer = thread.locator('.conversation-composer');
  const input = thread.getByRole('combobox', { name: 'Message', exact: true });
  await input.fill('A retained draft');
  await attach(page, [{ name: 'notes.txt', mimeType: 'text/plain', buffer: Buffer.from('Notes') }]);
  await expect(thread.getByTestId('attachment-chip')).toHaveCount(1);
  const scroller = thread.locator(
    'xpath=ancestor::div[contains(concat(" ", normalize-space(@class), " "), " discussion-region " )]',
  );
  await scroller.evaluate((node) => {
    node.scrollTop = 150;
  });
  await expect.poll(() => scroller.evaluate((node) => node.scrollTop)).toBe(150);
  // The scroll event reaches the history before the next animation frame; an arrival sooner would
  // still find the reader following the end.
  await page.evaluate(() => new Promise(requestAnimationFrame));
  const before = (await composer.boundingBox())!;
  await run(page, 'scrollArrival');
  await expect(thread.getByTestId('comment-entry')).toHaveCount(41);
  const after = (await composer.boundingBox())!;
  expect(Math.abs(after.y - before.y)).toBeLessThanOrEqual(0.01);
  expect(Math.abs(after.height - before.height)).toBeLessThanOrEqual(0.01);
  await expect(input).toHaveText('A retained draft', { useInnerText: true });
  await expect(thread.getByTestId('attachment-chip')).toHaveCount(1);
});
