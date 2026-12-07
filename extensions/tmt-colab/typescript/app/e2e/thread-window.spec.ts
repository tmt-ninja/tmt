import { expect, test, type Page } from '@playwright/test';
import { chatAction, commentsAction, threadFilterItem } from '../test/page-actions.js';
import { commentsClose, commentsRegion } from '../test/comments-region.js';

async function run(page: Page, method: string, argument?: unknown) {
  return page.evaluate(
    async ({ method, argument }) => {
      const path = '/test/ask-page-browser.tsx';
      return (await import(path))[method](argument);
    },
    { method, argument },
  );
}
async function open(page: Page, count = 2, body = '@ghost-agent Opening note') {
  await page.goto('/');
  await run(page, 'mount');
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
  await run(page, 'seedThread', body);
  if (count > 1) await run(page, 'seedManyThreads', count - 1);
  await commentsAction(page).click();
  // Comments opens to its cards (#7089); the first seeded thread's card opens its view.
  await openFirstSeeded(page);
  return commentsRegion(page);
}
/** Opens a card, then steps back to the first numbered thread, the one seeded first. */
async function openFirstSeeded(page: Page) {
  const panel = commentsRegion(page);
  await panel.getByTestId('comments-list').locator('.tmt-thread-card').first().click();
  await expect(panel.getByTestId('comments-panel')).toBeVisible();
  const previous = panel.getByRole('button', { name: 'Previous', exact: true });
  while (await previous.isEnabled()) await previous.click();
}

test('the rail opens one discussion directly, with a static position and explicit stepping', async ({
  page,
}) => {
  const panel = await open(page);
  const railButtons = page.locator('.tmt-side-rail').getByRole('button');
  await expect(railButtons).toHaveCount(5);
  // The rail's order (#7026): Chat, Comments, Selection mode, Resources, then the page's More (#7148).
  await expect(railButtons.nth(0)).toHaveAccessibleName('Chat');
  await expect(railButtons.nth(1)).toHaveAccessibleName('Comments (2)');
  await expect(railButtons.nth(2)).toHaveAccessibleName('Selection mode');
  await expect(railButtons.nth(3)).toHaveAccessibleName(/^Resources(?: \(0\))?$/);
  await expect(railButtons.nth(4)).toHaveAccessibleName('More');
  await expect(panel.getByTestId('annotation-row')).toHaveCount(0);
  await expect(panel.getByTestId('comment-thread')).toBeVisible();
  await expect(panel.locator('.discussion-position')).toHaveText('1 / 2');
  await expect(panel.getByRole('button', { name: 'All comments', exact: true })).toHaveCount(0);
  await panel.getByRole('button', { name: 'Next', exact: true }).click();
  await expect(panel.locator('.discussion-position')).toHaveText('2 / 2');
  await expect(panel.getByRole('button', { name: 'Next', exact: true })).toBeDisabled();
  await panel.getByRole('button', { name: 'Previous', exact: true }).click();
  await expect(panel.locator('.discussion-position')).toHaveText('1 / 2');
});

test('Resolve removes the selected thread from Open and preserves its draft in All', async ({
  page,
}) => {
  const panel = await open(page, 1);
  const input = panel.getByRole('combobox', { name: 'Message', exact: true });
  await input.fill('Unsent draft');
  await panel.getByRole('button', { name: 'Resolve', exact: true }).click();
  await expect(panel.getByTestId('comments-empty')).toBeVisible();
  // The empty Open view says where the resolved thread went (#6725).
  await expect(panel.getByTestId('comments-empty')).toContainText(
    'Resolved threads are under Resolved in the thread filter.',
  );
  await panel.getByRole('button', { name: 'Thread filter', exact: true }).click();
  // Each view names how many threads it holds.
  expect(
    await page
      .getByRole('menuitemradio')
      .evaluateAll((items) => items.map((item) => item.getAttribute('aria-label'))),
  ).toEqual(['Open 0', 'Needs you 0', 'Resolved 1', 'All 1']);
  await threadFilterItem(page, 'Resolved').click();
  // The resolved thread left Open, so Comments shows the Resolved cards (#7089).
  await openFirstSeeded(page);
  await expect(panel.getByRole('button', { name: 'Reopen', exact: true })).toBeEnabled();
  await expect(panel.locator('.discussion-position')).toHaveText('1 / 1');
  await panel.getByRole('button', { name: 'Thread filter', exact: true }).click();
  await threadFilterItem(page, 'All').click();
  await expect(panel.getByRole('button', { name: 'Reopen', exact: true })).toBeEnabled();
  await expect(panel.getByRole('combobox', { name: 'Message', exact: true })).toHaveText(
    'Unsent draft',
  );
  await panel.getByRole('button', { name: 'Reopen', exact: true }).click();
  await panel.getByRole('button', { name: 'Thread filter', exact: true }).click();
  await expect(threadFilterItem(page, 'Resolved')).toHaveAccessibleName('Resolved 0');
  await expect(threadFilterItem(page, 'Open')).toHaveAccessibleName('Open 1');
});

test('filter choices replace the list tabs and expose the empty Needs you view', async ({
  page,
}) => {
  const panel = await open(page);
  await panel.getByRole('button', { name: 'Thread filter', exact: true }).click();
  await threadFilterItem(page, 'Needs you').click();
  await expect(panel.getByTestId('comments-empty').getByRole('heading')).toHaveText(
    'Nothing waiting here.',
  );
  await expect(panel.getByRole('tab')).toHaveCount(0);
  await panel.getByRole('button', { name: 'Thread filter', exact: true }).click();
  await threadFilterItem(page, 'All').click();
  await openFirstSeeded(page);
  await expect(panel.getByTestId('comment-thread')).toBeVisible();
  await expect(panel.locator('.discussion-position')).toHaveText('1 / 2');
});

test('held Resolve changes only the state and control while retaining discussion geometry', async ({
  page,
}) => {
  const panel = await open(page, 1, 'Opening note without recipients');
  const thread = panel.getByTestId('comment-thread');
  const parts = [
    thread,
    thread.locator('.discussion-quote'),
    thread.getByTestId('comment-entry').first(),
    thread.locator('.conversation-composer'),
  ];
  await expect(parts[2]).toBeVisible();
  const before = await Promise.all(parts.map((part) => part.boundingBox()));
  await run(page, 'holdStatusOnce');
  await panel.getByRole('button', { name: 'Resolve', exact: true }).click();
  await expect(panel.getByRole('button', { name: 'Resolving…', exact: true })).toBeDisabled();
  await expect(parts[2]).toBeVisible();
  expect(await Promise.all(parts.map((part) => part.boundingBox()))).toEqual(before);
  await run(page, 'releaseStatus');
  await expect(panel.getByTestId('comments-empty')).toBeVisible();
});

test('an agent resolution leaves Open immediately with a notice and remains unseen until opened', async ({
  page,
}) => {
  const panel = await open(page, 1, 'Opening note');
  await run(page, 'agentResolves');
  await expect(panel.getByTestId('comments-empty')).toBeVisible();
  await expect(panel.getByRole('status').filter({ hasText: 'Resolved by Atlas' })).toBeVisible();
  await expect(commentsAction(page)).toHaveAccessibleName(/New/);
  expect(await run(page, 'seenProof')).toBe(1);
  await panel.getByRole('button', { name: 'Thread filter', exact: true }).click();
  await threadFilterItem(page, 'All').click();
  // Opening its card is what sees the resolution (#7089).
  await openFirstSeeded(page);
  await expect(commentsAction(page)).not.toHaveAccessibleName(/New/);
  expect(await run(page, 'seenProof')).toBe(2);
});

test('a passive fragment restores an unseen thread without acknowledging it (#7168)', async ({
  page,
}) => {
  await page.goto('/');
  await page.evaluate(() => localStorage.setItem('colab.comments.filter', 'all'));
  await run(page, 'mount', { restoreResolvedThread: true });

  const panel = commentsRegion(page);
  await expect(panel.getByTestId('comment-thread')).toBeVisible();
  await expect(panel.getByTestId('discussion-state')).toContainText('Resolved by Atlas');
  await expect(commentsAction(page)).toHaveAccessibleName(/New/);
  expect(await run(page, 'seenProof')).toBe(0);

  await commentsClose(page, 'discussion').click();
  await commentsAction(page).click();
  await openFirstSeeded(page);
  expect(await run(page, 'seenProof')).toBe(1);
  await expect(commentsAction(page)).not.toHaveAccessibleName(/New/);
});

test('passive arrivals in an already open empty view never acknowledge a resolution', async ({
  page,
}) => {
  await page.goto('/');
  await page.evaluate(() => localStorage.setItem('colab.comments.filter', 'all'));
  await run(page, 'mount');
  await commentsAction(page).click();
  const panel = commentsRegion(page);
  await expect(panel.getByTestId('comments-empty')).toBeVisible();
  await page.evaluate(async () => {
    const path = '/test/ask-page-browser.tsx';
    const fixture = await import(path);
    await fixture.seedThread('Opening note');
    fixture.agentResolves();
  });
  // The arrival is a card in the list (#7089); nothing opens it for the reader.
  await expect(
    panel.getByTestId('comments-list').locator('.tmt-thread-card[data-resolved]'),
  ).toHaveCount(1);
  expect(await run(page, 'seenProof')).toBe(0);
  await expect(commentsAction(page)).toHaveAccessibleName(/New/);
  await commentsClose(page, 'discussion').click();
  await commentsAction(page).click();
  expect(await run(page, 'seenProof')).toBe(0);
  await openFirstSeeded(page);
  await expect(panel.getByTestId('discussion-state')).toHaveText('Resolved by Atlas · just now');
  expect(await run(page, 'seenProof')).toBe(1);
  await expect(commentsAction(page)).not.toHaveAccessibleName(/New/);
});

test('Resolve all confirms the filter snapshot, preserves Cancel and notifies a mentioned agent only once', async ({
  page,
}) => {
  await page.goto('/');
  await run(page, 'mount', { statusAgents: true });
  await run(page, 'seedThread', '@Agent 1 First note');
  await run(page, 'seedThread', '@Agent 1 Second note');
  await commentsAction(page).click();
  const panel = commentsRegion(page);
  const action = panel.getByRole('button', { name: 'Resolve all open (2)', exact: true });
  await action.click();
  const confirm = page.getByRole('dialog', { name: 'Resolve 2 open comments?', exact: true });
  await expect(confirm).toBeVisible();
  await confirm.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(confirm).toBeHidden();
  await expect(action).toBeEnabled();
  expect(
    (await run(page, 'proof')).actions.filter((value: string) => value.startsWith('notify:')),
  ).toEqual([]);
  await action.click();
  await confirm.getByRole('button', { name: 'Resolve all', exact: true }).click();
  await expect(confirm).toBeHidden();
  await expect(panel.getByTestId('comments-empty')).toBeVisible();
  await expect
    .poll(async () =>
      (await run(page, 'proof')).actions.filter((value: string) => value.startsWith('notify:')),
    )
    .toEqual(['notify:Agent 1']);
  // Both statuses went to the binding as one batch.
  expect(
    (await run(page, 'proof')).actions.filter((value: string) => value.startsWith('statuses:')),
  ).toEqual(['statuses:2']);
});

test('a confirmed Resolve-all snapshot excludes an arrival while the confirmation is open', async ({
  page,
}) => {
  const panel = await open(page, 2, 'First note');
  await panel.getByRole('button', { name: 'Resolve all open (2)', exact: true }).click();
  const confirm = page.getByRole('dialog', { name: 'Resolve 2 open comments?', exact: true });
  await run(page, 'seedThread', 'Arrived after confirmation opened');
  await expect(confirm).toBeVisible();
  await confirm.getByRole('button', { name: 'Resolve all', exact: true }).click();
  await expect(
    panel.getByRole('button', { name: 'Resolve all open (1)', exact: true }),
  ).toBeEnabled();
});

test('Resolve all remains busy until original notification attempts settle, including after a new arrival', async ({
  page,
}) => {
  await page.goto('/');
  await run(page, 'mount', { statusAgents: true, holdStatusNotice: true });
  await run(page, 'seedThread', '@Agent 1 First note');
  await commentsAction(page).click();
  const panel = commentsRegion(page);
  await panel.getByRole('button', { name: 'Resolve all open (1)', exact: true }).click();
  await page
    .getByRole('dialog', { name: 'Resolve 1 open comments?', exact: true })
    .getByRole('button', { name: 'Resolve all', exact: true })
    .click();
  await expect(panel.getByTestId('comments-empty')).toBeVisible();
  await run(page, 'seedThread', 'Arrived while notification is pending');
  const action = panel.getByRole('button', { name: 'Resolve all open (1)', exact: true });
  await expect(action).toBeDisabled();
  await run(page, 'finishStatusNotice');
  await expect(action).toBeEnabled();
  expect(
    (await run(page, 'proof')).actions.filter((value: string) => value.startsWith('notify:')),
  ).toEqual(['notify:Agent 1']);
});

test('the legacy Show-resolved preference selects All when no current preference exists', async ({
  page,
}) => {
  await page.addInitScript(() => localStorage.setItem('colab.comments.showResolved', '1'));
  const panel = await open(page);
  await expect(panel.getByRole('button', { name: 'Thread filter', exact: true })).toHaveText('All');
  await expect(panel.locator('.discussion-position')).toHaveText('1 / 2');
});

test('the current filter overrides the legacy Show-resolved preference', async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem('colab.comments.showResolved', '1');
    localStorage.setItem('colab.comments.filter', 'open');
  });
  const panel = await open(page);
  await expect(panel.getByRole('button', { name: 'Thread filter', exact: true })).toHaveText(
    'Open',
  );
});

test('nested filter and batch confirmation consume Escape before the conversation', async ({
  page,
}) => {
  const panel = await open(page);
  const input = panel.getByRole('combobox', { name: 'Message', exact: true });
  await input.fill('Retained through nested Escape');
  await panel.getByRole('button', { name: 'Thread filter', exact: true }).click();
  await expect(page.getByRole('menu')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('menu')).toBeHidden();
  await expect(panel).toBeVisible();
  await panel.getByRole('button', { name: 'Resolve all open (2)', exact: true }).click();
  const confirmation = page.getByRole('dialog', { name: 'Resolve 2 open comments?' });
  await expect(confirmation).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(confirmation).toBeHidden();
  await expect(panel).toBeVisible();
  await expect(input).toHaveText('Retained through nested Escape');
  await expect(
    panel.getByRole('button', { name: 'Resolve all open (2)', exact: true }),
  ).toBeEnabled();
});

test('Resolve all reports a partial failure in the existing Discussion status line', async ({
  page,
}) => {
  const panel = await open(page, 2, 'First note');
  await run(page, 'failStatusOnce');
  await panel.getByRole('button', { name: 'Resolve all open (2)', exact: true }).click();
  await page
    .getByRole('dialog', { name: 'Resolve 2 open comments?' })
    .getByRole('button', { name: 'Resolve all', exact: true })
    .click();
  await expect(panel.locator('.discussion-status')).toContainText(
    '1 comment could not be resolved.',
  );
  await expect(panel.locator('.resolve-all-report')).toHaveCount(0);
  await expect(
    panel.getByRole('button', { name: 'Resolve all open (1)', exact: true }),
  ).toBeEnabled();
});

for (const action of ['navigation', 'filter change', 'close'] as const)
  test(`a Resolve all failure clears after ${action}`, async ({ page }) => {
    const panel = await open(page, 2, 'First note');
    await panel.getByRole('button', { name: 'Thread filter', exact: true }).click();
    await threadFilterItem(page, 'All').click();
    await run(page, 'failStatusOnce');
    await panel.getByRole('button', { name: 'Resolve all open (2)', exact: true }).click();
    await page
      .getByRole('dialog', { name: 'Resolve 2 open comments?' })
      .getByRole('button', { name: 'Resolve all', exact: true })
      .click();
    await expect(panel.locator('.discussion-status')).toContainText(
      '1 comment could not be resolved.',
    );
    if (action === 'navigation') {
      await panel.getByRole('button', { name: 'Next', exact: true }).click();
    } else if (action === 'filter change') {
      await panel.getByRole('button', { name: 'Thread filter', exact: true }).click();
      await threadFilterItem(page, 'Open').click();
    } else {
      await commentsClose(page, 'discussion').click();
      await commentsAction(page).click();
    }
    // The list draws no status line once the report clears (#7089).
    await expect(panel.getByText('1 comment could not be resolved.')).toHaveCount(0);
  });

test('an in-flight Resolve all report cannot reappear after closing and reopening', async ({
  page,
}) => {
  const panel = await open(page, 1, 'First note');
  await run(page, 'holdStatusOnce');
  await panel.getByRole('button', { name: 'Resolve all open (1)', exact: true }).click();
  await page
    .getByRole('dialog', { name: 'Resolve 1 open comments?' })
    .getByRole('button', { name: 'Resolve all', exact: true })
    .click();
  await expect(
    panel.getByRole('button', { name: 'Resolve all open (1)', exact: true }),
  ).toBeDisabled();
  await commentsClose(page, 'discussion').click();
  await commentsAction(page).click();
  await run(page, 'releaseStatus', { fail: true });
  // The list draws no status line once the report clears (#7089).
  await expect(panel.getByText('1 comment could not be resolved.')).toHaveCount(0);
});

for (const width of [390, 1440])
  for (const theme of ['light', 'dark'] as const)
    test(`Discussion review states ${width} ${theme}`, async ({ page }, info) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((value) => {
        document.documentElement.dataset.theme = value;
      }, theme);
      const panel = await open(page, 2, 'First note');
      await expect(panel.getByTestId('comment-thread')).toBeVisible();
      await page.screenshot({ path: info.outputPath('discussion.png') });
      await panel.getByRole('button', { name: 'Thread filter', exact: true }).click();
      await page.screenshot({ path: info.outputPath('filter.png') });
      await page.keyboard.press('Escape');
      await panel.getByRole('button', { name: 'Resolve all open (2)', exact: true }).click();
      const confirm = page.getByRole('dialog', { name: 'Resolve 2 open comments?', exact: true });
      await expect(confirm).toBeVisible();
      await page.screenshot({ path: info.outputPath('confirm.png') });
      await confirm.getByRole('button', { name: 'Cancel', exact: true }).click();
      await panel.getByRole('button', { name: 'Resolve', exact: true }).click();
      // The resolved thread leaves Open: Comments shows the card left (#7089).
      await expect(panel.getByTestId('comments-list')).toBeVisible();
      await panel.getByRole('button', { name: 'Thread filter', exact: true }).click();
      await threadFilterItem(page, 'All').click();
      await openFirstSeeded(page);
      await expect(panel.getByTestId('discussion-state')).toContainText('Resolved');
      await page.screenshot({ path: info.outputPath('resolved.png') });
      await panel.getByRole('button', { name: 'Reopen', exact: true }).click();
      await panel.getByRole('button', { name: 'Thread filter', exact: true }).click();
      await threadFilterItem(page, 'Open').click();
      await run(page, 'failStatusOnce');
      await panel.getByRole('button', { name: 'Resolve all open (2)', exact: true }).click();
      await page
        .getByRole('dialog', { name: 'Resolve 2 open comments?' })
        .getByRole('button', { name: 'Resolve all', exact: true })
        .click();
      await expect(panel.locator('.discussion-status')).toContainText(
        '1 comment could not be resolved.',
      );
      await page.screenshot({ path: info.outputPath('error.png') });
      await panel.getByRole('button', { name: 'Thread filter', exact: true }).click();
      await threadFilterItem(page, 'Needs you').click();
      await expect(panel.getByTestId('comments-empty')).toBeVisible();
      await page.screenshot({ path: info.outputPath('empty.png') });
      await commentsClose(page, 'discussion').click();
      await page.screenshot({ path: info.outputPath('side-rail.png') });
      await chatAction(page.locator('#ask-page-fixture')).click();
      await expect(page.getByTestId('chat-panel')).toBeVisible();
      await page.screenshot({ path: info.outputPath('chat.png') });
    });

test('a comment keeps its element when its first Ask record arrives (#5911)', async ({ page }) => {
  const panel = await open(page, 1, 'Check this passage.');
  const body = panel.locator('.comment-body').filter({ hasText: 'Check this passage.' });
  await expect(body).toBeVisible();
  await body.evaluate((node) => ((node as HTMLElement & { kept?: boolean }).kept = true));
  await run(page, 'windowReply');
  await expect(panel.getByText('Exact associated agent reply.')).toBeVisible();
  // The same element, not a remount that moves the row and reloads its attachments.
  expect(await body.evaluate((node) => (node as HTMLElement & { kept?: boolean }).kept)).toBe(true);
});

/** The nearest scrolling ancestor of the open discussion's history. */
const scroller = (page: Page) =>
  page
    .locator('.conversation-messages')
    .first()
    .evaluateHandle((node) => {
      for (let at: HTMLElement | null = node as HTMLElement; at; at = at.parentElement)
        if (at.scrollHeight > at.clientHeight && /auto|scroll/.test(getComputedStyle(at).overflowY))
          return at;
      throw new Error('no scrolling history');
    });
for (const newer of [false, true])
  test(`a retried reply keeps its row${newer ? ' and moves once below a newer message without scrolling the reader' : ' in place when nothing newer arrived'} (#5911)`, async ({
    page,
  }) => {
    const panel = await open(page, 1, 'Opening note.');
    await run(page, 'windowReply', 24);
    const thread = panel.getByTestId('comment-thread');
    const input = thread.getByRole('combobox', { name: 'Message', exact: true });
    await input.pressSequentially('Retried reply.');
    await run(page, 'holdReply');
    await run(page, 'failNextReply');
    await thread.getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/ }).click();
    await run(page, 'releaseReply');
    const echo = thread.getByTestId('comment-echo');
    await expect(echo).toHaveAttribute('data-echo', 'failed');
    await echo.evaluate((node) => ((node as HTMLElement & { kept?: boolean }).kept = true));
    if (newer) await run(page, 'windowReply', 25);
    const history = await scroller(page);
    // A reader who left the end reads earlier history; one at the end stays there.
    if (newer) await history.evaluate((node) => (node.scrollTop = node.scrollHeight / 3));
    const top = await history.evaluate((node) => node.scrollTop);
    const before = (await echo.boundingBox())!;
    const fromEnd = (node: HTMLElement) => node.scrollHeight - node.clientHeight - node.scrollTop;
    await run(page, 'holdReply');
    // A pointer click would first scroll the row into view; the reader's place is what is under
    // test, so Retry is pressed from the keyboard.
    await echo
      .getByRole('button', { name: 'Retry', exact: true })
      .evaluate((button) => button.focus({ preventScroll: true }));
    await page.keyboard.press('Enter');
    // Retrying is the same message: the same row, at the same place, while it sends.
    await expect(echo).not.toHaveAttribute('data-echo', 'failed');
    expect(await echo.evaluate((node) => (node as HTMLElement & { kept?: boolean }).kept)).toBe(
      true,
    );
    // The failure and the sending state share one status line: the row keeps its height and
    // place, so nothing above or below it moves.
    const sending = (await echo.boundingBox())!;
    expect(sending.y).toBe(before.y);
    expect(sending.height).toBe(before.height);
    expect(await history.evaluate((node) => node.scrollTop)).toBe(top);
    if (!newer) expect(await history.evaluate(fromEnd)).toBeLessThan(2);
    await run(page, 'releaseReply');
    const entries = thread.getByTestId('comment-entry');
    await expect(entries.filter({ hasText: 'Retried reply.' })).toHaveCount(1);
    await expect(echo).toHaveCount(0);
    // Landing orders it by its signed time, after the newer message, without moving the reader;
    // the recorded row has the echo's height.
    await expect(entries.last()).toContainText('Retried reply.');
    expect((await entries.last().boundingBox())!.height).toBe(before.height);
    if (newer) expect(await history.evaluate((node) => node.scrollTop)).toBe(top);
    else expect(await history.evaluate(fromEnd)).toBeLessThan(2);
  });
