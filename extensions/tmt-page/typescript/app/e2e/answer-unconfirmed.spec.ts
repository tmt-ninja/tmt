/** An answer that is on its way (#8921): the page says so until the write is confirmed, and a
 * reload in that moment does not lose it. `holdReply` holds the write, as a silent serve does. */
import { expect, test, type Page } from '@playwright/test';
import { fixturePage, runAsk as run } from './ask-fixture.js';
import { captureForReview, capturePath } from './captures.js';
import { servePageRuntime } from './page-runtime.js';
import { expectAnswered } from './question-line.js';
import { text } from '../src/strings.js';
import { chooseTheme } from '../test/shell-menu.js';

const leaveWarns = (page: Page) =>
  page.evaluate(() => !window.dispatchEvent(new Event('beforeunload', { cancelable: true })));
const copies = (page: Page) =>
  page.evaluate(() =>
    Object.values(sessionStorage).flatMap((stored) =>
      [...stored.matchAll(/unconfirmed:comment:/g)].map(String),
    ),
  );

/** After a reload the page names what is unconfirmed, and Open shows each answer whole. */
async function expectKept(page: Page, answers: readonly string[]) {
  const notice = page.locator('.page-unsent');
  await expect(notice.locator('li')).toHaveCount(answers.length);
  await notice
    .getByRole('button', { name: text.annotationUnsentOpen, exact: true })
    .first()
    .click();
  for (const answer of answers)
    await expect(page.getByTestId('saved-draft').filter({ hasText: answer })).toHaveCount(1);
}

async function sendHeld(page: Page, options: Record<string, unknown> = {}) {
  await page.goto(fixturePage);
  await run(page, 'mount', { agents: [], ...options });
  await run(page, 'questionGroup', { count: 1 });
  const line = page.locator('[data-question-group] .question-line').first();
  await line.click();
  await page
    .locator('.question-card:visible')
    .first()
    .getByLabel('Keep it', { exact: true })
    .check();
  await run(page, 'holdReply');
  await page.getByRole('button', { name: 'Send answer · to thread only', exact: true }).click();
  await expect(line.locator('.question-line-answer')).toContainText('Keep it');
  return line;
}

test('an answer is not called answered before its write is confirmed', async ({ page }) => {
  const line = await sendHeld(page);
  await expect(line).toHaveAttribute('data-state', 'sending');
  await expect(line).toHaveAttribute('aria-label', /, Not sent yet: Keep it$/);
  await expect(line.locator('.answered-strip-sending')).toHaveText('Not sent yet');
  const height = (await line.boundingBox())!.height;
  const titleX = async () => (await line.locator('.answered-strip-title').boundingBox())!.x;
  await expect(line.locator('.answered-strip-mark .tmt-ui-busy-mark')).toBeVisible();
  const sendingX = await titleX();
  expect(await run(page, 'discussionProof')).toHaveLength(0);
  await run(page, 'releaseReply');
  await expect(line).toHaveAttribute('data-state', 'answered');
  await expectAnswered(line, 'Keep it');
  await expect(line.locator('.answered-strip-sending')).toHaveCount(0);
  await expect(line.locator('.answered-strip-mark svg')).toBeVisible();
  expect(await titleX()).toBe(sendingX);
  expect((await line.boundingBox())!.height).toBe(height);
  expect(await run(page, 'discussionProof')).toHaveLength(1);
});

test('a reload before the write is confirmed keeps the answer and says it is unconfirmed', async ({
  page,
}) => {
  await sendHeld(page, { drafts: 'session' });
  await expect.poll(() => copies(page)).toHaveLength(1);
  // The copy is stored, so leaving loses nothing and needs no question.
  await expect.poll(() => leaveWarns(page)).toBe(false);
  await expect(page.locator('.page-unsent')).toHaveCount(0);
  await page.reload();
  await run(page, 'mount', { agents: [], drafts: 'session' });
  await run(page, 'questionGroup', { count: 1 });
  await expectKept(page, ['Answer to “Which heading should we use?”: Keep it']);
  expect(await run(page, 'discussionProof')).toHaveLength(0);
});

test('without a stored copy the browser asks before it drops an answer on its way', async ({
  page,
}) => {
  const line = await sendHeld(page, { drafts: 'failing' });
  expect(await leaveWarns(page)).toBe(true);
  await run(page, 'releaseReply');
  await expect(line).toHaveAttribute('data-state', 'answered');
  await expect.poll(() => leaveWarns(page)).toBe(false);
});

test('a refused answer stays in its card, and its copy goes once a retry is confirmed', async ({
  page,
}) => {
  await sendHeld(page, { drafts: 'session' });
  await run(page, 'failNextReply');
  await run(page, 'releaseReply');
  const card = page.locator('.question-card:visible').first();
  await expect(card.getByRole('alert')).toHaveText(
    'Could not confirm this answer. Your draft is kept for the next Send.',
  );
  await expect(card.getByLabel('Keep it', { exact: true })).toBeChecked();
  // The card itself holds the answer, so the page does not name it a second time.
  await expect(page.locator('.page-unsent')).toHaveCount(0);
  expect(await copies(page)).toHaveLength(1);
  await card.getByRole('button', { name: 'Retry', exact: true }).click();
  await expect(page.locator('[data-question-group] .question-line').first()).toHaveAttribute(
    'data-state',
    'answered',
  );
  await expect.poll(() => copies(page)).toHaveLength(0);
});

for (const kind of ['multiple', 'short', 'long'] as const)
  test(`a ${kind} answer is sending until confirmed, and a reload keeps it`, async ({ page }) => {
    await page.goto(fixturePage);
    await run(page, 'mount', { agents: [], drafts: 'session' });
    await run(page, 'question', { kind });
    const line = page.locator('.question-line').first();
    await line.click();
    const card = page.locator('.question-card:visible').first();
    if (kind === 'multiple')
      for (const choice of ['Keep it', 'Change it'])
        await card.getByLabel(choice, { exact: true }).check();
    else await card.getByLabel('Your answer', { exact: true }).fill('Keep it');
    await run(page, 'holdReply');
    await page.getByRole('button', { name: /^Send answer/ }).click();
    await expect(line).toHaveAttribute('data-state', 'sending');
    await expect.poll(() => copies(page)).toHaveLength(1);
    await page.reload();
    await run(page, 'mount', { agents: [], drafts: 'session' });
    await run(page, 'question', { kind });
    await expectKept(page, [kind === 'multiple' ? ': Keep it; Change it' : ': Keep it']);
  });

test('one Send of a whole group keeps every answer that is not confirmed', async ({ page }) => {
  await page.goto(fixturePage);
  await run(page, 'mount', { agents: [], drafts: 'session' });
  await run(page, 'questionGroup', { count: 3 });
  const lines = page.locator('[data-question-group] .question-line');
  const card = page.locator('.question-group-row:focus-within .question-card:visible').first();
  await lines.first().click();
  await card.getByLabel('Keep it', { exact: true }).check();
  await lines.nth(1).click();
  await card.getByLabel('Your answer', { exact: true }).fill('A clear introduction');
  await lines.nth(2).click();
  await card.getByLabel('Your answer', { exact: true }).fill('Explain the tradeoffs');
  await run(page, 'holdReply');
  await page.getByRole('button', { name: /^Send 3 answers/ }).click();
  for (let index = 0; index < 3; index++)
    await expect(lines.nth(index)).toHaveAttribute('data-state', 'sending');
  await expect.poll(() => copies(page)).toHaveLength(3);
  await page.reload();
  await run(page, 'mount', { agents: [], drafts: 'session' });
  await run(page, 'questionGroup', { count: 3 });
  await expectKept(page, [': Keep it', ': A clear introduction', ': Explain the tradeoffs']);
});

test('an answer that did arrive has no copy after a reload, so it is not stored twice', async ({
  page,
}) => {
  await page.goto(fixturePage);
  const options = { agents: [], drafts: 'session' };
  await run(page, 'mount', { ...options, holdQuestionView: true, loseAnswerReceipts: true });
  await run(page, 'questionGroup', { count: 1 });
  const line = page.locator('[data-question-group] .question-line').first();
  await line.click();
  await page
    .locator('.question-card:visible')
    .first()
    .getByLabel('Keep it', { exact: true })
    .check();
  await page.getByRole('button', { name: 'Send answer · to thread only', exact: true }).click();
  await expect(line).toHaveAttribute('data-state', 'sending');
  await expect.poll(async () => (await run(page, 'discussionProof')).length).toBe(1);
  expect(await copies(page)).toHaveLength(1);
  await run(page, 'saveQuestionPage');
  await page.reload();
  await run(page, 'mount', { ...options, restoreQuestionPage: true });
  await expect(line).toHaveAttribute('data-state', 'answered');
  await expect.poll(() => copies(page)).toHaveLength(0);
  await expect(page.locator('.page-unsent')).toHaveCount(0);
  expect(await run(page, 'discussionProof')).toHaveLength(1);
});

test('an answer sent again after a reload is stored once, and its copy goes', async ({ page }) => {
  await sendHeld(page, { drafts: 'session' });
  await expect.poll(() => copies(page)).toHaveLength(1);
  await page.reload();
  await run(page, 'mount', { agents: [], drafts: 'session' });
  await run(page, 'questionGroup', { count: 1 });
  await expect(page.locator('.page-unsent li')).toHaveCount(1);
  const line = page.locator('[data-question-group] .question-line').first();
  await line.click();
  await page
    .locator('.question-card:visible')
    .first()
    .getByLabel('Keep it', { exact: true })
    .check();
  await page.getByRole('button', { name: 'Send answer · to thread only', exact: true }).click();
  await expect(line).toHaveAttribute('data-state', 'answered');
  await expect.poll(() => copies(page)).toHaveLength(0);
  await expect(page.locator('.page-unsent')).toHaveCount(0);
  const threads = await run(page, 'discussionProof');
  expect(threads).toHaveLength(1);
  expect(threads[0].comments).toHaveLength(1);
});

for (const [width, theme] of [
  [1440, 'light'],
  [1440, 'dark'],
  [390, 'light'],
  [390, 'dark'],
] as const) {
  test(`a question block says its answer is not sent yet, and nothing moves, ${width} ${theme}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ colorScheme: theme });
    await servePageRuntime(page);
    await page.goto(fixturePage);
    await page.evaluate(async () => {
      const fixture = '/test/structured-page-browser.tsx';
      (await import(fixture)).mount('spec', { holdAnswers: true });
    });
    const question = page.locator(
      '#structured-page-fixture [data-block-id="7a1c2e3f-4b5d-4e6f-8a9b-0c1d2e3f4a5b"]',
    );
    await question.scrollIntoViewIfNeeded();
    // The two buttons after Send share one row in a wide font too, as on Linux (#8942).
    await page.addStyleTag({
      content:
        '.tmt-block-question-actions > button { font-family: Verdana, "DejaVu Sans", sans-serif }',
    });
    const box = async () => {
      const { width: wide, height } = (await question.boundingBox())!;
      return { wide, height };
    };
    const before = await box();
    await question.getByLabel('圖片', { exact: true }).check();
    await question.getByRole('button', { name: 'Send', exact: true }).click();
    const status = question.locator('.tmt-block-question-eyebrow');
    await expect(status).toContainText('Not sent yet');
    const wordsX = () =>
      status.evaluate((node) => {
        const range = document.createRange();
        range.selectNodeContents(node.querySelector('span')!.lastChild!);
        return range.getBoundingClientRect().x;
      });
    const sendingX = await wordsX();
    await expect(question).not.toContainText('✓');
    expect(await page.evaluate(() => window.answers())).toHaveLength(0);
    expect(await box()).toEqual(before);
    if (captureForReview) {
      await page.mouse.move(0, 0);
      await question.screenshot({ path: capturePath(`8921-block-sending-${width}-${theme}.png`) });
    }
    await page.evaluate(() => window.releaseAnswers());
    await expect(status).toContainText('Answered');
    expect(await wordsX()).toBe(sendingX);
    expect(await page.evaluate(() => window.answers())).toHaveLength(1);
    expect(await box()).toEqual(before);
    if (captureForReview)
      await question.screenshot({ path: capturePath(`8921-block-answered-${width}-${theme}.png`) });
  });

  test(`an answer line that is not sent yet fits, ${width} ${theme}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    const line = await sendHeld(page, { drafts: 'session' });
    await chooseTheme(page.locator('#ask-page-fixture'), theme === 'dark' ? 'Dark' : 'Light');
    const sending = line.locator('.answered-strip-sending');
    await expect(sending).toBeVisible();
    const fits = (target: typeof line) =>
      target.evaluate((node) => node.scrollWidth <= node.clientWidth + 1);
    expect(await fits(line)).toBe(true);
    // The short answer reads whole beside the words, on a phone too.
    expect(await fits(line.locator('.question-line-answer'))).toBe(true);
    if (captureForReview)
      await page.screenshot({ path: capturePath(`8921-line-sending-${width}-${theme}.png`) });
    await run(page, 'releaseReply');
    await expect(line).toHaveAttribute('data-state', 'answered');
    if (captureForReview)
      await page.screenshot({ path: capturePath(`8921-line-answered-${width}-${theme}.png`) });
  });
}
