import { mkdirSync } from 'node:fs';
import { expect, test, type Page } from '@playwright/test';
import { openCard } from '../test/comments-region.js';
import { pageAction } from '../test/page-actions.js';
import { rgb, tokens } from './tokens.js';
import { expectAnswered, expectSending, openAnsweredQuestion } from './question-line.js';
import { chooseTheme } from '../test/shell-menu.js';
const fixture = '/test/ask-page-browser.tsx';
async function run(page: Page, method: string, argument?: unknown) {
  return page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
}
/** Pages of tests whose cases run as steps, each case with one mount. */
const stepped = new WeakSet<Page>();
async function mount(page: Page, question = {}, options = {}) {
  // A test that runs its cases as steps loads the page once; each case's mount then replaces the
  // fixture's root, router and Remote double in place, with what a new tab would have: no stored
  // records (local, session or device storage), no selection or hover, no explicit theme, at the
  // top. Fixture module state the remount does not replace is listed in the PR (#7705).
  if (stepped.has(page) && page.url() !== 'about:blank') {
    await page.mouse.move(0, 0);
    await page.evaluate(async () => {
      localStorage.clear();
      sessionStorage.clear();
      await new Promise<void>((resolve, reject) => {
        const request = indexedDB.deleteDatabase('tmt-colab');
        request.onsuccess = () => resolve();
        request.onerror = () => reject(request.error);
      });
      getSelection()?.removeAllRanges();
      window.scrollTo(0, 0);
      delete document.documentElement.dataset.theme;
    });
  } else await page.goto('/');
  await run(page, 'mount', options);
  await run(page, 'question', question);
  await expect(page.locator('[data-inline-question]')).not.toHaveAttribute('data-detached');
  const card = page.locator('.question-group-card');
  await expect(
    card.getByRole('button', { name: 'Send answer · to @Agent 1', exact: true }),
  ).toBeVisible();
  return card;
}
/** `Not delivered` when the agent could not be asked: only a told agent makes it `Answered`. */
async function send(page: Page, state: 'Answered' | 'Not delivered' = 'Answered') {
  const card = page.locator('.question-group-card');
  await card.getByRole('button', { name: /^Send answer/ }).press('Enter');
  const line = card.locator('.question-line');
  await expect(line).toHaveAttribute('aria-label', new RegExp(`${state}:`));
  await openAnsweredQuestion(line);
  await expect(card.getByRole('button', { name: 'Change answer', exact: true })).toBeEnabled();
}
test('the answer-history handoff waits for verified second-send disclosure across placement changes', async ({
  page,
}) => {
  const card = await mount(page, {}, { holdQuestionView: true });
  const line = card.locator('.question-line');
  const slot = page.locator('[data-inline-question]');
  for (const [index, answer] of ['Keep it', 'Change it'].entries()) {
    if (index) await card.getByRole('button', { name: 'Change answer', exact: true }).click();
    await card.getByLabel(answer, { exact: true }).check();
    let reopened = false;
    const handoff = send(page).then(() => {
      reopened = true;
    });
    try {
      await expect(line.locator('.question-line-answer')).toContainText(answer);
      await expect(line).toHaveAttribute('aria-disabled', 'true');
      await expect(line).toHaveAttribute('aria-expanded', 'false');
      expect(reopened).toBe(false);
      await expect
        .poll(async () => (await run(page, 'discussionProof'))[0]?.comments.length ?? 0)
        .toBe(index + 1);
      const beforeTop = await slot.evaluate((node) => parseFloat((node as HTMLElement).style.top));
      expect(Number.isFinite(beforeTop)).toBe(true);
      // Real author-frame geometry changes still travel through the renderer/slot owner.
      await page
        .frameLocator('#ask-page-fixture iframe')
        .locator('body')
        .evaluate(
          (node, padding) => {
            node.style.paddingTop = `${padding}px`;
          },
          (index + 1) * 120,
        );
      await expect
        .poll(() => slot.evaluate((node) => parseFloat((node as HTMLElement).style.top)))
        .not.toBe(beforeTop);
      // Model a remaining placement update landing during pointer activation of the second answer.
      if (index) await run(page, 'shiftQuestionOnPointerDown');
    } finally {
      await run(page, 'releaseQuestionView');
      await handoff;
    }
    await expect(line).toHaveAttribute('aria-expanded', 'true');
    await expect(card.locator('.question-answer > .markdown-body > p')).toHaveText(answer);
    await expect(card.locator('.question-history article')).toHaveCount(index + 1);
  }
  const threads = await run(page, 'discussionProof');
  expect(threads).toHaveLength(1);
  expect(threads[0].comments).toHaveLength(2);
  await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(2);
});

test('the placement fixture makes a coordinate reopen miss without changing the recorded answer', async ({
  page,
}) => {
  const card = await mount(page);
  await card.getByLabel('Keep it', { exact: true }).check();
  await card.getByRole('button', { name: /^Send answer/ }).press('Enter');
  const line = card.locator('.question-line');
  await expectAnswered(line, 'Keep it');
  await expect(line).toBeEnabled();
  await expect(line).toHaveAttribute('aria-expanded', 'false');
  const before = (await line.boundingBox())!;
  await run(page, 'shiftQuestionOnPointerDown');
  await line.click();
  await expect(line).toHaveAttribute('aria-expanded', 'false');
  await expect(card.getByRole('button', { name: 'Change answer', exact: true })).toBeHidden();
  expect((await line.boundingBox())!.y).toBeGreaterThan(before.y + before.height);
  await expectAnswered(line, 'Keep it');
  const threads = await run(page, 'discussionProof');
  expect(threads).toHaveLength(1);
  expect(threads[0].comments).toHaveLength(1);
  await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(1);
});

test('each question kind creates a normal quote thread and changing answers appends', async ({
  page,
}) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const kind of ['single', 'multiple', 'short', 'long']) {
    await test.step(`${kind}`, async () => {
      const card = await mount(page, { kind, other: kind === 'single' || kind === 'multiple' });
      await expect(card.locator('.question-line')).toContainText('Waiting for your answer');
      if (kind === 'single' || kind === 'multiple') {
        await card.getByLabel('Change it', { exact: true }).check();
        if (kind === 'multiple') await card.getByLabel('Keep it', { exact: true }).check();
      } else await card.getByLabel('Your answer', { exact: true }).fill('Use a clearer heading.');
      // Synthetic activation has no send/publication authority.
      await card
        .getByRole('button', { name: /^Send answer/ })
        .evaluate((node) => (node as HTMLButtonElement).click());
      expect(await run(page, 'discussionProof')).toHaveLength(0);
      expect((await run(page, 'proof')).sends).toHaveLength(0);
      await send(page);
      await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(1);
      const initial = await run(page, 'discussionProof');
      expect(initial).toHaveLength(1);
      expect(initial[0].anchor.exact).toBe('Which heading should we use?');
      expect(initial[0].anchor.exact).not.toContain('tmt-question:');
      expect(initial[0].comments[0].body).toBe(
        `Answer to “Which heading should we use?”: ${kind === 'single' ? 'Change it' : kind === 'multiple' ? 'Keep it; Change it' : 'Use a clearer heading.'}\nPage: Live shared page\n@Agent 1`,
      );
      await run(page, 'questionAsk', 'replied');
      await expect(card.getByTestId('ask-reply')).toContainText(
        'I read your answer in this thread.',
      );
      await card.getByRole('button', { name: 'Change answer', exact: true }).press('Enter');
      // Change answer starts from the answer it changes (#6400).
      if (kind === 'single' || kind === 'multiple') {
        await expect(card.getByLabel('Change it', { exact: true })).toBeChecked();
        if (kind === 'multiple')
          await expect(card.getByLabel('Keep it', { exact: true })).toBeChecked();
        await card.getByLabel('Other', { exact: true }).check();
        const field = card.getByLabel('Your other answer', { exact: true });
        await field.fill('Try another heading.');
        if (kind === 'single') {
          // Shift+Enter is a new line; Enter in the one-line Other field sends (#6400).
          await field.press('Shift+Enter');
          await expect(field).toHaveValue('Try another heading.\n');
          await field.press('Backspace');
          await field.press('Enter');
          const line = card.locator('.question-line');
          await expect(line).toHaveAttribute('aria-label', /Answered:/);
          await openAnsweredQuestion(line);
        } else await send(page);
      } else {
        const field = card.getByLabel('Your answer', { exact: true });
        await expect(field).toHaveValue('Use a clearer heading.');
        await field.fill('My changed answer.');
        await send(page);
      }
      await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(2);
      const changed = await run(page, 'discussionProof');
      expect(changed).toHaveLength(1);
      expect(changed[0].ref).toEqual(initial[0].ref);
      expect(changed[0].comments).toHaveLength(2);
      expect(changed[0].comments[1].body).toContain(
        kind === 'single' || kind === 'multiple'
          ? 'Other: Try another heading.'
          : 'My changed answer.',
      );
    });
  }
});

test('a saved question answer renders Markdown and keeps its authored text when edited', async ({
  page,
}) => {
  const card = await mount(page, { kind: 'long' });
  const answer = 'Use **the new heading** with *care*.\n\n- Keep `name`';
  await card.getByLabel('Your answer', { exact: true }).fill(answer);
  await send(page);
  const body = card.locator('.question-answer > .markdown-body');
  await expect(body.locator('p > strong')).toHaveText('the new heading');
  await expect(body.locator('p > em')).toHaveText('care');
  await expect(body.locator('ul > li code')).toHaveText('name');
  await card.getByRole('button', { name: 'Change answer', exact: true }).press('Enter');
  await expect(card.getByLabel('Your answer', { exact: true })).toHaveValue(answer);
});

test('the answered strip keeps inline Markdown in a single button', async ({ page }) => {
  const card = await mount(page, { kind: 'long' });
  const answer = '**Use this** `name`.\n\n- Keep *the heading*.';
  await card.getByLabel('Your answer', { exact: true }).fill(answer);
  await card.getByRole('button', { name: /^Send answer/ }).press('Enter');
  const strip = card.locator('.answered-strip');
  const summary = strip.locator('.question-line-answer');
  await expect(strip).toHaveAccessibleName(
    'Which heading should we use?, Answered: Use this name. Keep the heading.',
  );
  await expect(strip).toHaveAttribute('aria-expanded', 'false');
  await expect(summary.locator('strong')).toHaveText('Use this');
  await expect(summary.locator('code')).toHaveText('name');
  await expect(summary.locator('em')).toHaveText('the heading');
  await expect(summary.locator('p, ul, ol, li, blockquote, pre, a, button')).toHaveCount(0);
  await expect(summary).toHaveCSS('white-space', 'nowrap');
  await expect(summary).toHaveCSS('text-overflow', 'ellipsis');
  await openAnsweredQuestion(strip);
  await expect(strip).toHaveAttribute('aria-expanded', 'true');
});

test('the collapsed answer keeps its keyboard focus ring inside the rounded strip at each width', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    await test.step(`${width}`, async () => {
      await page.setViewportSize({ width, height: 900 });
      const card = await mount(page, { kind: 'long' });
      await card.getByLabel('Your answer', { exact: true }).fill('Keep the current heading.');
      await card.getByRole('button', { name: /^Send answer/ }).press('Enter');
      const strip = card.locator('.answered-strip');
      await expect(strip).toHaveAttribute('aria-expanded', 'false');
      await strip.focus();
      await expect(strip).toBeFocused();
      await expect(strip).toHaveCSS('outline-style', 'solid');
      await expect(strip).toHaveCSS('outline-width', '1px');
      await expect(strip).toHaveCSS('outline-offset', '-2px');
      await expect(strip).toHaveCSS('border-radius', '14px');
    });
});

test('question/choice mentions never add destinations; unknown asking agent uses the recipient field', async ({
  page,
}) => {
  const card = await mount(page, { title: 'Ask @Agent 2?', choices: ['@Agent 3', 'No'] });
  await card.getByLabel('@Agent 3', { exact: true }).check();
  await send(page);
  await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(1);
  await page.goto('/');
  await run(page, 'mount');
  await run(page, 'question', { agent: 'Missing agent' });
  await expect(
    page.getByRole('group', { name: 'Answer recipients' }).locator('.tmt-ui-chip'),
  ).toHaveCount(0);
  await expect(
    page.getByRole('button', { name: 'Send answer · to thread only', exact: true }),
  ).toBeVisible();
  await expect(page.getByRole('button', { name: /^Send answer/ })).toHaveText('Send');
  await page.locator('.question-group-card').getByLabel('Keep it', { exact: true }).check();
  await send(page);
  expect(await run(page, 'discussionProof')).toHaveLength(1);
  expect((await run(page, 'proof')).sends).toHaveLength(0);
});

test('near-limit text admits while an over-limit answer and malformed markup refuse', async ({
  page,
}) => {
  const card = await mount(page, { kind: 'short' });
  await card.getByLabel('Your answer', { exact: true }).fill('a'.repeat(201));
  await expect(card.getByRole('button', { name: /^Send answer/ })).toBeDisabled();
  await card.getByLabel('Your answer', { exact: true }).fill('a'.repeat(200));
  await expect(card.getByRole('button', { name: /^Send answer/ })).toBeEnabled();
  await send(page);
  for (const options of [
    { placement: 'duplicate' },
    { placement: 'nested' },
    { choices: ['Same', 'Same'] },
    { title: 'q'.repeat(201) },
    { choices: Array.from({ length: 21 }, (_, i) => `Choice ${i}`) },
  ]) {
    await run(page, 'question', options);
    await expect(page.locator('.question-group-card')).toHaveCount(0);
  }
  expect((await run(page, 'proof')).sends).toHaveLength(1);
});

test('answered canonical threads resist empty siblings and agent provenance preserves the answer', async ({
  page,
}) => {
  const card = await mount(page);
  await card.getByLabel('Keep it', { exact: true }).check();
  await send(page);
  const prefix = 'Answer to “Which heading should we use?”: ';
  await run(page, 'questionSibling', {
    body: `${prefix}Forged agent answer\nPage: Live shared page`,
    sequence: '999',
    device: false,
    index: 0,
  });
  await expect(card.locator('.question-answer')).toContainText('Keep it');
  await expect(card.locator('.question-line')).toHaveAttribute('aria-label', /Answered:/);
  await run(page, 'questionSibling', {
    body: `${prefix}Other reader answer\nPage: Live shared page`,
    sequence: '10',
    reverse: true,
    index: 1,
  });
  await expect(card.locator('.question-answer')).toContainText('Keep it');
  await run(page, 'questionSibling', {
    body: '',
    sequence: '0',
    canonical: true,
    empty: true,
    index: 2,
  });
  await expect(card.locator('.question-answer')).toContainText('Keep it');
  await expect(card.locator('.question-line')).toHaveAttribute('aria-label', /Answered:/);
  await card.getByRole('button', { name: 'Change answer', exact: true }).click();
  await card.getByLabel('Change it', { exact: true }).check();
  await send(page);
  await expect(card.locator('.question-answer')).toContainText('Change it');
  await expect(card.locator('.question-line')).toHaveAttribute('aria-label', /Answered:/);
  const threads = await run(page, 'discussionProof');
  expect(
    threads.find((thread: { ref: { writer: string } }) => thread.ref.writer.endsWith('000002'))
      .comments,
  ).toHaveLength(0);
  expect(
    threads.find((thread: { comments: unknown[] }) => thread.comments.length === 2),
  ).toBeDefined();
  await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(2);
});

test('an answered question closes to its focused line and Change answer restores Send', async ({
  page,
}) => {
  const card = await mount(page);
  await card.getByLabel('Keep it', { exact: true }).check();
  await card.getByRole('button', { name: /^Send answer/ }).press('Enter');
  const line = card.locator('.question-line');
  await expectAnswered(line, 'Keep it');
  await expect(line).toHaveAttribute('aria-expanded', 'false');
  await expect(line).toBeFocused();
  // Nothing of the answer being written stays next to the folded line.
  await expect(card.getByRole('button', { name: /^Send answer/ })).toHaveCount(0);
  await expect(card.getByRole('group', { name: 'Choose one' })).toHaveCount(0);
  await expect(card.getByRole('button', { name: 'Remove @Agent 1' })).toHaveCount(0);
  await line.click();
  await expect(card.locator('.question-answer > .markdown-body > p')).toHaveText('Keep it');
  await card.getByRole('button', { name: 'Change answer', exact: true }).click();
  await expect(card.getByRole('group', { name: 'Choose one' })).toBeVisible();
  await expect(card.getByRole('button', { name: /^Send answer/ })).toBeVisible();
  await expect(card.getByRole('button', { name: 'Remove @Agent 1' })).toBeVisible();
});

/** Each change of the card's reserved height (the page moves by it), with the step it came in. */
async function watchSlotHeight(page: Page) {
  await page.evaluate(() => {
    const steps: { step: string; height: number }[] = [];
    const watch = window as unknown as { slotSteps: typeof steps; slotStep: string };
    watch.slotSteps = steps;
    watch.slotStep = 'before';
    let last = 0;
    const tick = () => {
      const slot = document.querySelector('[data-inline-slot]');
      const height = slot ? Math.round(slot.getBoundingClientRect().height) : last;
      if (Math.abs(height - last) > 1) {
        if (last) steps.push({ step: watch.slotStep, height: height - last });
        last = height;
      }
      requestAnimationFrame(tick);
    };
    tick();
  });
}
const slotStep = (page: Page, step: string) =>
  page.evaluate((step) => {
    (window as unknown as { slotStep: string }).slotStep = step;
  }, step);
const slotSteps = (page: Page) =>
  page.evaluate(() => (window as unknown as { slotSteps: unknown[] }).slotSteps);

test('answering a card moves the page once, however late the record and the Ask land', async ({
  page,
}) => {
  const card = await mount(page, {}, { holdQuestionView: true });
  await card.getByLabel('Keep it', { exact: true }).check();
  await run(page, 'pausePrepare');
  await watchSlotHeight(page);
  await slotStep(page, 'send');
  await card.getByRole('button', { name: /^Send answer/ }).click();
  // The record is held, so the folded line must not call the answer recorded (#8921).
  await expect(card.locator('.question-line')).toHaveAttribute('aria-label', /Not sent yet:/);
  await expect(card.locator('.question-line-answer')).toContainText('Keep it');
  await page.waitForTimeout(600);
  await slotStep(page, 'record');
  await run(page, 'releaseQuestionView');
  // The record has landed once the answer's history stands in the folded card.
  await expect(card.locator('.question-history').first()).toBeAttached();
  await expect(card.locator('.question-line')).toHaveAttribute('aria-label', /Not sent yet:/);
  await page.waitForTimeout(600);
  await slotStep(page, 'ask');
  await run(page, 'resumePrepare');
  await expect(card.locator('.question-line')).toHaveAttribute('aria-label', /Answered:/);
  await expect(card.locator('.question-line')).toHaveAttribute('aria-expanded', 'false');
  await page.waitForTimeout(600);
  // The sampler sees every frame: the one fold is Send's; the record and the Ask move nothing.
  const steps = (await slotSteps(page)) as { step: string; height: number }[];
  expect(
    steps.map(({ step }) => step),
    JSON.stringify(steps),
  ).toEqual(['send']);
  expect(steps[0].height).toBeLessThan(0);
});

test('a failed answer re-opens its folded card on the error row, Retry focused, draft kept', async ({
  page,
}) => {
  const card = await mount(page, {}, { failAnswerAt: 1 });
  const line = card.locator('.question-line');
  await card.getByLabel('Keep it', { exact: true }).check();
  await card.getByRole('button', { name: /^Send answer/ }).click();
  // The failure is the one move after Send's fold: the card opens in place on its error row.
  const retry = card.getByRole('button', { name: 'Retry', exact: true });
  await expect(card.getByRole('alert')).toHaveText(
    'Could not confirm this answer. Your draft is kept for the next Send.',
  );
  await expect(line).toContainText('Waiting for your answer');
  await expect(retry).toBeFocused();
  await expect(card.getByLabel('Keep it', { exact: true })).toBeChecked();
  expect(await run(page, 'discussionProof')).toHaveLength(0);
  await retry.click();
  await expectAnswered(line, 'Keep it');
  await expect(line).toHaveAttribute('aria-expanded', 'false');
  await expect.poll(async () => (await run(page, 'discussionProof')).length).toBe(1);
});

test('Retry pressed while a new connection still reads its agents goes out once they are here (#9798)', async ({
  page,
}) => {
  const card = await mount(page, {}, { failAnswerAt: 1 });
  const line = card.locator('.question-line');
  await card.getByLabel('Keep it', { exact: true }).check();
  await card.getByRole('button', { name: /^Send answer/ }).click();
  const retry = card.getByRole('button', { name: 'Retry', exact: true });
  await expect(retry).toBeFocused();
  await run(page, 'reconnectReadingAgents');
  // The new connection is here, and knows no agents yet.
  await expect(card.getByRole('button', { name: 'Send answer · to @Agent 1' })).toBeDisabled();
  await expect(retry).toBeEnabled();
  await retry.click();
  // The press is taken: the card waits, and nothing went out.
  await expect(retry).toBeDisabled();
  expect(await run(page, 'discussionProof')).toHaveLength(0);
  await run(page, 'finishQuestionDirectory');
  await expectAnswered(line, 'Keep it');
  await expect.poll(async () => (await run(page, 'discussionProof')).length).toBe(1);
});

test('a failed answer that the page has after all goes on by itself, and its agent is asked once (#9800)', async ({
  page,
}) => {
  const card = await mount(
    page,
    {},
    { failAnswerAt: 1, recordBeforeFail: true, drafts: 'session' },
  );
  await card.getByLabel('Keep it', { exact: true }).check();
  await card.getByRole('button', { name: /^Send answer/ }).click();
  await expectAnswered(card.locator('.question-line'), 'Keep it');
  await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(1);
  await expect(card.getByRole('button', { name: 'Retry', exact: true })).toHaveCount(0);
});

test('a verified answer before Ask completion releases its recorded draft, with and without Change answer', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const change of [false, true]) {
    await test.step(`Change answer ${change}`, async () => {
      const card = await mount(page);
      await card.getByLabel('Keep it', { exact: true }).check();
      if (change) {
        await send(page);
        await card.getByRole('button', { name: 'Change answer', exact: true }).click();
        await card.getByLabel('Change it', { exact: true }).check();
      }
      await run(page, 'pausePrepare');
      await card.getByRole('button', { name: /^Send answer/ }).click();
      // The answer stands on its folded line at once; no step is spelled out.
      const line = card.locator('.question-line');
      await expectSending(line, `${change ? 'Change it' : 'Keep it'}`);
      await expect(line).toHaveAttribute('aria-expanded', 'false');
      await expect(page.getByText('Sending…', { exact: true })).toHaveCount(0);
      await expect(page.getByText(/waiting for the verified view/)).toHaveCount(0);
      // The line shows the answer before its comment is recorded.
      await expect
        .poll(async () => (await run(page, 'discussionProof'))[0]?.comments.length)
        .toBe(change ? 2 : 1);
      const recorded = await run(page, 'discussionProof');
      expect(recorded).toHaveLength(1);
      expect((await run(page, 'proof')).sends).toHaveLength(change ? 1 : 0);
      await run(page, 'resumePrepare');
      await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(change ? 2 : 1);
      await expectAnswered(line, `${change ? 'Change it' : 'Keep it'}`);
      await expect(card.locator('.question-line')).toHaveAttribute('aria-expanded', 'false');
      await card.locator('.question-line').click();
      await expect(card.getByRole('button', { name: 'Change answer', exact: true })).toBeEnabled();
      expect(await run(page, 'discussionProof')).toEqual(recorded);
      await expect(card.getByRole('button', { name: /^Send answer/ })).toHaveCount(0);
    });
  }
});

test('the answer entry omits raw Page and mention metadata without changing its record', async ({
  page,
}) => {
  const card = await mount(page, {}, { presentation: ['Agent 1'] });
  await card.getByLabel('Keep it', { exact: true }).check();
  await send(page);
  const entry = card.locator('.question-answer-record');
  await expect(entry.locator('.question-answer > .markdown-body > p')).toHaveText('Keep it');
  await expect(entry).not.toContainText('Page:');
  await expect(entry.locator('.agent-chip-name')).toHaveCount(0);
  const [thread] = await run(page, 'discussionProof');
  expect(thread.comments[0].body).toContain('Page: Live shared page\n@Agent 1');
  await run(page, 'questionAsk', 'replied');
  await expect(card.getByTestId('ask-reply')).toContainText('I read your answer in this thread.');
  await expect(entry.locator('.question-answer > .markdown-body > p')).toHaveText('Keep it');
});

test('ordinary answer history growth keeps the inline card in window scrolling', async ({
  page,
}) => {
  const card = await mount(page);
  await card.getByLabel('Keep it', { exact: true }).check();
  await send(page);
  const frame = page.locator('#ask-page-fixture iframe');
  for (let index = 0; index < 6; index++) {
    const oldHeight = await frame.evaluate((node) => node.getBoundingClientRect().height);
    const block = card.locator('.question-compact-block');
    const oldContent = await block.evaluate((node) => node.scrollHeight);
    const oldBox = (await block.boundingBox())!.height;
    await run(page, 'questionSibling', {
      body: `Ordinary follow-up ${index}:\n` + 'Details about the requested revision.\n'.repeat(12),
      sequence: String(index + 1),
      device: false,
      index,
    });
    await expect(card.locator('.question-history article')).toHaveCount(index + 2);
    await expect
      .poll(() => block.evaluate((node) => node.scrollHeight))
      .toBeGreaterThan(oldContent);
    await expect
      .poll(() => frame.evaluate((node) => node.getBoundingClientRect().height))
      .toBeGreaterThan(oldHeight);
    expect((await block.boundingBox())!.height).toBeGreaterThan(oldBox);
    await expect(frame).toHaveAttribute('data-scroll-mode', 'window');
    await expect(card.getByRole('button', { name: 'Change answer', exact: true })).toBeEnabled();
    await expect(page.locator('[data-inline-question]')).not.toHaveAttribute('data-detached');
  }
  await expect(card.locator('.question-answer > .markdown-body > p')).toHaveText('Keep it');
  expect((await run(page, 'proof')).sends).toHaveLength(1);
});

test('repeated Change answer keeps growing history attached in window scrolling', async ({
  page,
}) => {
  const card = await mount(page);
  await card.getByLabel('Keep it', { exact: true }).check();
  await send(page);
  for (let index = 0; index < 6; index++) {
    await card.getByRole('button', { name: 'Change answer', exact: true }).click();
    await card.getByLabel(index % 2 ? 'Keep it' : 'Change it', { exact: true }).check();
    await send(page);
    await expect(card.locator('.question-history article')).toHaveCount(index + 2);
    await expect(page.locator('#ask-page-fixture iframe')).toHaveAttribute(
      'data-scroll-mode',
      'window',
    );
    await expect(page.locator('[data-inline-question]')).not.toHaveAttribute('data-detached');
  }
  const threads = await run(page, 'discussionProof');
  expect(threads).toHaveLength(1);
  expect(threads[0].comments).toHaveLength(7);
  await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(7);
});

test('authored viewport feedback still detaches a question card while its history grows', async ({
  page,
}) => {
  const card = await mount(page);
  await card.getByLabel('Keep it', { exact: true }).check();
  await send(page);
  await page
    .frameLocator('#ask-page-fixture iframe')
    .locator('body')
    .evaluate((body) => {
      const growth = body.ownerDocument.createElement('div');
      growth.style.height = 'calc(100vh + 120px)';
      growth.textContent = 'Authored viewport feedback';
      body.append(growth);
    });
  await run(page, 'questionSibling', {
    body: 'An ordinary follow-up grows the trusted conversation during authored viewport feedback.',
    sequence: '1',
    device: false,
    index: 0,
  });
  await expect(card.locator('.question-history article')).toHaveCount(2);
  const frame = page.locator('#ask-page-fixture iframe');
  await expect(frame).toHaveAttribute('data-scroll-mode', 'frame');
  await expect(frame).toHaveAttribute('scrolling', 'auto');
  await expect(page.locator('[data-inline-question]')).toHaveAttribute('data-detached', 'true');
  await expect(page.locator('.question-group-card')).not.toBeVisible();
  expect(await run(page, 'discussionProof')).toHaveLength(2);
  await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(1);
});

test('uncertain delivery keeps the answer and never resends automatically', async ({ page }) => {
  const card = await mount(page);
  await card.getByLabel('Keep it', { exact: true }).check();
  await send(page);
  await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(1);
  await run(page, 'questionAsk', 'uncertain');
  await expect(card.getByTestId('ask-state')).toHaveAttribute('data-state', 'uncertain');
  // Offered, of the same operation (#9404), and never done by itself.
  await expect(card.getByRole('button', { name: 'Ask again', exact: true })).toHaveCount(1);
  await expect(card.getByRole('button', { name: 'Check again', exact: true })).toHaveCount(0);
  expect((await run(page, 'proof')).sends).toHaveLength(1);
  expect((await run(page, 'discussionProof'))[0].comments).toHaveLength(1);
});

test('preparation refusal retains its comment and explicit retry creates no second comment', async ({
  page,
}) => {
  const card = await mount(page, {}, { prepareFailures: 1 });
  await card.getByLabel('Keep it', { exact: true }).check();
  await send(page, 'Not delivered');
  await expect(card.getByTestId('recipient-failure')).toBeVisible();
  expect((await run(page, 'proof')).sends).toHaveLength(0);
  await card.getByRole('button', { name: 'Ask again', exact: true }).click();
  await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(1);
  await expect(card.locator('.question-line')).toHaveAttribute('aria-label', /Answered:/);
  expect((await run(page, 'discussionProof'))[0].comments).toHaveLength(1);
});

test('removed markup leaves a normal annotation accessible in Comments', async ({ page }) => {
  const card = await mount(page);
  await card.getByLabel('Keep it', { exact: true }).check();
  await send(page);
  await run(page, 'change', '<p>The question was removed.</p>');
  await expect(page.locator('.question-group-card')).toHaveCount(0);
  await (await pageAction(page.locator('#ask-page-fixture'), 'Comments')).click();
  // Comments opens to its cards (#7089); the annotation's card opens it.
  await openCard(page);
  await expect(page.getByTestId('comment-thread')).toContainText('Which heading should we use?');
  expect((await run(page, 'proof')).sends).toHaveLength(1);
});

test('question slot and presentation at each width, theme and page theme', async ({ page }) => {
  test.setTimeout(8 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark'])
      for (const darkPage of [false, true]) {
        await test.step(`${width} ${theme} page-${darkPage ? 'dark' : 'light'}`, async () => {
          await page.setViewportSize({ width, height: 900 });
          const card = await mount(page, { other: true, darkPage });
          if (theme === 'dark') await chooseTheme(page.locator('#ask-page-fixture'), 'Dark');
          const frame = page.frameLocator('#ask-page-fixture iframe');
          await expect(frame.locator('html')).toHaveAttribute('data-theme', theme);
          // The cards take the scheme the page paints, whatever the app theme (#4081).
          const scheme = darkPage ? 'dark' : 'light';
          await expect(
            page.locator('.page-cards', { has: page.locator('.question-group-card') }),
          ).toHaveAttribute('data-theme', scheme);
          const question = card.locator('.question-compact-block');
          // The sheet of the scheme the page paints (#3959, #4068, #4081).
          await expect(question).toHaveCSS(
            'background-color',
            rgb(tokens.browser.surface.sheet[scheme]),
          );
          await expect(question).toHaveCSS('color', rgb(tokens.browser.color.text[scheme]));
          // Compact questions stay flat while text and controls follow the painted scheme.
          for (const surface of [
            card.locator('.question-controls'),
            card.locator('.question-group-footer'),
          ]) {
            await expect(surface).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
            await expect(surface).toHaveCSS('color', rgb(tokens.browser.color.text[scheme]));
            await expect(surface).toHaveCSS('color-scheme', scheme);
            await expect(surface).toHaveCSS('box-shadow', 'none');
          }
          // Compact disclosure text stays neutral; only its mark carries attention.
          await expect(card.locator('.question-line')).toHaveCSS(
            'color',
            rgb(tokens.browser.color.text[scheme]),
          );
          // The waiting card uses one sheet without an extra footer divider.
          await expect(card.locator('.question-group-footer')).toHaveCSS('border-top-width', '0px');
          await expect(card.getByRole('button', { name: /^Send answer/ })).toHaveCSS(
            'color',
            rgb(tokens.browser.color['disabled-text'][scheme]),
          );
          const after = page.frameLocator('#ask-page-fixture iframe').locator('#after-question');
          await expect
            .poll(async () => {
              const box = await card.locator('.question-compact-block').boundingBox(),
                below = await after.boundingBox();
              return !!box && !!below && below.y >= box.y + box.height - 1;
            })
            .toBe(true);
          const captures = process.env.COLAB_QUESTION_CAPTURE_DIR;
          if (captures) {
            mkdirSync(captures, { recursive: true });
            await expect(page.locator('[data-inline-question]')).not.toHaveAttribute(
              'data-detached',
            );
            await page.screenshot({
              fullPage: false,
              path: `${captures}/question-open-${width}-${theme}-page-${darkPage ? 'dark' : 'light'}.png`,
            });
          }
          await card.getByLabel('Other', { exact: true }).check();
          await card
            .getByLabel('Your other answer', { exact: true })
            .fill('Try a clearer heading.');
          const sendButton = card.getByRole('button', { name: /^Send answer/ });
          await expect(sendButton).toBeEnabled();
          // Send is the card's one primary action: the accent fill, not an underlined link.
          await expect(sendButton).toHaveAttribute('data-variant', 'primary');
          await expect(sendButton).toHaveCSS(
            'background-color',
            rgb(tokens.browser.color['accent-fill'][scheme]),
          );
          await expect(sendButton).toHaveCSS('text-decoration-line', 'none');
          await sendButton.press('Tab');
          await page.keyboard.press('Shift+Tab');
          await expect(sendButton).toBeFocused();
          await expect(sendButton).toHaveCSS('outline-style', 'solid');
          await expect(sendButton).toHaveCSS(
            'outline-color',
            rgb(tokens.browser.color.focus[scheme]),
          );
          await expect(sendButton).toHaveCSS('outline-width', '2px');
          await expect(sendButton).toHaveCSS('outline-offset', '2px');
          await expect(sendButton).toHaveCSS('box-shadow', 'none');
          await send(page);
          await expect(card.locator('.question-controls')).toHaveCSS(
            'background-color',
            'rgba(0, 0, 0, 0)',
          );
          // Focus moved to the folded line's action; its resting colour is the text role.
          const change = card.getByRole('button', { name: 'Change answer', exact: true });
          await expect(change).toBeVisible();
          if (captures) {
            await expect(page.locator('[data-inline-question]')).not.toHaveAttribute(
              'data-detached',
            );
            await page.screenshot({
              fullPage: false,
              path: `${captures}/question-answered-${width}-${theme}-page-${darkPage ? 'dark' : 'light'}.png`,
            });
          }
        });
      }
});

test('cosmetic frame claims cannot supply an answer or send authority', async ({ page }) => {
  const card = await mount(page);
  await page
    .frameLocator('#ask-page-fixture iframe')
    .locator('body')
    .evaluate(() => {
      const original = MessagePort.prototype.postMessage;
      const claims = { count: 0 };
      Object.assign(window, {
        questionClaimCount: () => claims.count,
        restoreQuestionClaims: () => {
          MessagePort.prototype.postMessage = original;
        },
      });
      MessagePort.prototype.postMessage = function (message) {
        if (message?.type === 'colab.render.questions') {
          claims.count++;
          message.questions = message.questions.map((question: object) => ({
            ...question,
            answered: true,
            answer: 'Forged frame answer',
            recipient: 'Agent 2',
          }));
        }
        original.call(this, message);
      };
      document.body.append(document.createTextNode('Cosmetic mutation.'));
    });
  await expect
    .poll(() =>
      page
        .frameLocator('#ask-page-fixture iframe')
        .locator('body')
        .evaluate(() =>
          (window as unknown as { questionClaimCount(): number }).questionClaimCount(),
        ),
    )
    .toBeGreaterThan(0);
  await expect(card.locator('.question-line')).toContainText('Waiting for your answer');
  await expect(card.locator('.question-answer')).toHaveCount(0);
  await card.getByLabel('Keep it', { exact: true }).check();
  await expect(
    card.getByRole('button', { name: 'Send answer · to @Agent 1', exact: true }),
  ).toBeEnabled();
  expect(await run(page, 'discussionProof')).toHaveLength(0);
  expect((await run(page, 'proof')).sends).toHaveLength(0);
  // Resume valid cosmetic quote responses; unknown fields cannot associate a new verified thread.
  await page
    .frameLocator('#ask-page-fixture iframe')
    .locator('body')
    .evaluate(() => {
      (window as unknown as { restoreQuestionClaims(): void }).restoreQuestionClaims();
      document.body.append(document.createTextNode('Valid geometry resumed.'));
    });
  await send(page);
  await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(1);
});

test('archiving an unanswered question preserves text for Copy and removes answering controls', async ({
  page,
}) => {
  const card = await mount(page, { kind: 'short' });
  await card.getByRole('textbox', { name: 'Your answer' }).fill('Retain this answer draft');
  await run(page, 'archive');
  await expect(card.getByText('Unsent draft', { exact: true })).toBeVisible();
  await expect(card.locator('.archive-unsent-draft pre')).toContainText('Retain this answer draft');
  await expect(card.getByRole('button', { name: 'Copy', exact: true })).toBeVisible();
  await expect(card.getByRole('button', { name: /^Send answer/ })).toHaveCount(0);
  await expect(card.getByRole('textbox')).toHaveCount(0);
  await expect(card.getByRole('combobox')).toHaveCount(0);
  expect((await run(page, 'proof')).sends).toEqual([]);
});

test('question starts as a card and folds to a 32px answered strip', async ({ page }) => {
  await page.goto('/');
  await run(page, 'mount', {});
  await run(page, 'question', {});
  const card = page.locator('.question-group-card');
  await expect(card.getByRole('button', { name: /^Send answer/ })).toBeVisible();
  if (process.env.COLAB_CAPTURE_DIR) {
    mkdirSync(process.env.COLAB_CAPTURE_DIR, { recursive: true });
    await card
      .locator('.question-compact-block')
      .screenshot({ path: `${process.env.COLAB_CAPTURE_DIR}/question-waiting.png` });
  }
  await card.getByLabel('Keep it', { exact: true }).check();
  await card.getByRole('button', { name: /^Send answer/ }).click();
  const line = card.locator('.question-line');
  await expect(line.locator('.question-line-answer')).toContainText('Keep it');
  await expect(card.locator('.question-compact-block')).toHaveCSS('height', '32px');
  if (process.env.COLAB_CAPTURE_DIR)
    await card
      .locator('.question-compact-block')
      .screenshot({ path: `${process.env.COLAB_CAPTURE_DIR}/question-answered.png` });
});

test('an answer appears once with its edit and Ask retry actions', async ({ page }) => {
  const card = await mount(page, {}, { prepareFailures: 1 });
  await card.getByLabel('Keep it', { exact: true }).check();
  await send(page, 'Not delivered');
  const entry = card.locator('.question-answer-record');
  await expect(entry).toHaveCount(1);
  await expect(entry).toContainText('Your answer');
  await expect(entry.locator('.question-answer > .markdown-body > p')).toHaveText('Keep it');
  await expect(card.locator('.question-answer')).toHaveCount(1);
  await expect(entry).not.toContainText('Answer to “');
  await expect(entry).not.toContainText('Page:');
  await entry.getByRole('button', { name: 'Message actions', exact: true }).click();
  const menu = page.getByRole('menu');
  await expect(menu.getByRole('menuitem', { name: 'Edit', exact: true })).toBeVisible();
  await expect(menu.getByRole('menuitem', { name: 'Delete', exact: true })).toHaveCount(0);
  await page.keyboard.press('Escape');
  await expect(card.getByTestId('recipient-failure')).toBeVisible();
  await card
    .getByTestId('recipient-failure')
    .getByRole('button', { name: 'Ask again', exact: true })
    .click();
  await expect.poll(async () => (await run(page, 'proof')).sends.length).toBe(1);
  expect((await run(page, 'discussionProof'))[0].comments).toHaveLength(1);
});

for (const width of [1440, 390])
  test(`a question or a group that is the first thing on a column page is shown and answered, ${width}`, async ({
    page,
  }, info) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto('/');
    await run(page, 'mount', { layout: 'column' });
    for (const [method, tag] of [
      ['question', 'tmt-question'],
      ['questionGroup', 'tmt-questions'],
    ] as const) {
      await run(page, method, {});
      const { source } = await run(page, 'questionDismissProof');
      const block = new RegExp(`<${tag} .*</${tag}>`).exec(source)![0];
      for (const after of ['<p id="after-question">The page continues here.</p>', '']) {
        await run(page, 'authored', block + after);
        const slot = page.locator('[data-inline-slot]');
        await expect(slot).toHaveCount(1);
        await expect(slot).toBeVisible();
        const frame = page.locator('#ask-page-fixture iframe');
        // At the top of the page, and what follows starts below the card. The
        // frame has no box for a moment while it takes the new source.
        await expect(async () => {
          const card = (await slot.boundingBox())!;
          expect(card.y).toBeGreaterThanOrEqual((await frame.boundingBox())!.y);
          if (!after) return;
          const next = (await frame.contentFrame().locator('#after-question').boundingBox())!;
          expect(next.y).toBeGreaterThanOrEqual(card.y + card.height);
        }).toPass({ timeout: 10_000 });
        if (after) await page.screenshot({ path: info.outputPath(`${tag}-first.png`) });
      }
      await page.getByLabel('Keep it', { exact: true }).check();
      await page.getByRole('button', { name: /^Send/ }).first().click();
      await expect.poll(async () => (await run(page, 'discussionProof')).length).toBe(1);
    }
  });
