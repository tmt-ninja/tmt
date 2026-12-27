import { fixturePage, runAsk as run } from './ask-fixture.js';
import { expect, test, type Page } from '@playwright/test';
import { captureForReview, capturePath } from './captures.js';
import { chatAction, pageAction } from '../test/page-actions.js';

// #5870: a Chat send belongs to Chat's composer, not to the open panel, so Chat closes while the
// send runs. A failure after closing stays in Chat and is counted on its button (#7544).
const host = (page: Page) => page.locator('#ask-page-fixture');
const chat = (page: Page) => page.getByTestId('chat-panel');
const input = (page: Page) => chat(page).getByRole('combobox', { name: 'Message', exact: true });
const echo = (page: Page) => chat(page).getByTestId('comment-echo');
const notice = (page: Page) => page.locator('.page-unsent').getByRole('listitem');
async function openChat(page: Page) {
  await (await pageAction(host(page), 'Chat')).click();
  await expect(chat(page)).toBeVisible();
}
async function sendHeld(page: Page, body: string) {
  await page.goto(fixturePage);
  await run(page, 'mount');
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
  await openChat(page);
  await input(page).pressSequentially(body);
  await run(page, 'holdReply');
  await input(page).press('Enter');
  await expect(echo(page)).toHaveAttribute('data-echo', 'pending');
}
const chatComments = async (page: Page) =>
  ((await run(page, 'discussionProof')) as { anchor: unknown; comments: unknown[] }[])
    .filter((thread) => !thread.anchor)
    .flatMap((thread) => thread.comments);

for (const close of ['×', 'Escape', 'another panel'] as const)
  test(`Chat closes by ${close} while its send runs; reopening shows it still sending, then recorded once`, async ({
    page,
  }) => {
    await sendHeld(page, 'Held while Chat closes.');
    if (close === '×')
      await page
        .locator('.tmt-side-panel[aria-label="Page panel"]')
        .getByRole('button', { name: 'Close (Esc)', exact: true })
        .click();
    else if (close === 'Escape') await page.keyboard.press('Escape');
    else await (await pageAction(host(page), 'Comments')).click();
    await expect(chat(page)).toBeHidden();
    // Nothing is said on the page or counted on Chat while the send is still running.
    await expect(notice(page)).toHaveCount(0);
    await expect(chatAction(page).locator('.tmt-side-rail-count')).toHaveCount(0);
    await openChat(page);
    await expect(echo(page)).toHaveAttribute('data-echo', 'pending');
    await expect(echo(page)).toContainText('Held while Chat closes.');
    await run(page, 'releaseReply');
    await expect(chat(page).getByTestId('comment-entry')).toContainText('Held while Chat closes.');
    await expect(echo(page)).toHaveCount(0);
    await expect.poll(async () => (await chatComments(page)).length).toBe(1);
  });

test('a Chat send failing after Chat closed stays in Chat, counted on its button; Retry records it once (#7544)', async ({
  page,
}) => {
  await sendHeld(page, 'Kept through a closed Chat.');
  await run(page, 'failNextReply');
  await page.keyboard.press('Escape');
  await expect(chat(page)).toBeHidden();
  await run(page, 'releaseReply');
  // The page says nothing; the Chat button counts it (#7544).
  const button = chatAction(page);
  await expect(button).toHaveAccessibleName('Chat · 1 unconfirmed');
  await expect(button.locator('.tmt-side-rail-count')).toHaveText('1');
  await expect(page.locator('.page-unsent')).toHaveCount(0);
  await expect(page.getByText('Your Chat message was not sent.')).toHaveCount(0);
  expect(await chatComments(page)).toHaveLength(0);
  for (const width of [390, 1440])
    for (const theme of ['light', 'dark'] as const) {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      if (captureForReview)
        await page.screenshot({ path: capturePath(`chat-unsent-count-${width}-${theme}.png`) });
    }
  await button.click();
  await expect(chat(page)).toBeVisible();
  await expect(echo(page)).toHaveAttribute('data-echo', 'failed');
  await expect(echo(page)).toContainText('Kept through a closed Chat.');
  await echo(page).getByRole('button', { name: 'Retry', exact: true }).click();
  await expect(chat(page).getByTestId('comment-entry')).toContainText(
    'Kept through a closed Chat.',
  );
  await expect.poll(async () => (await chatComments(page)).length).toBe(1);
  await page.keyboard.press('Escape');
  await expect(button).toHaveAccessibleName('Chat');
  await expect(button.locator('.tmt-side-rail-count')).toHaveCount(0);
  await expect(page.locator('.page-unsent')).toHaveCount(0);
});

test('a refused Chat send restores only the unconfirmed copy until Put back in message (#8508)', async ({
  page,
}) => {
  const body = 'Check before sending again.';
  const mount = async () => {
    await run(page, 'mount', { drafts: 'session' });
    await expect(host(page).locator('.status')).toContainText('Live');
    await openChat(page);
  };
  await page.goto(fixturePage);
  await mount();
  await input(page).fill(body);
  await run(page, 'holdReply');
  await input(page).press('Enter');
  await expect(echo(page)).toHaveAttribute('data-echo', 'pending');
  await run(page, 'failNextReply');
  await run(page, 'releaseReply');
  await expect(echo(page)).toHaveAttribute('data-echo', 'failed');
  expect(await chatComments(page)).toHaveLength(0);
  // Flush the ordinary draft too, so an immediate reload cannot hide a second copy.
  await page.evaluate(() => {
    window.dispatchEvent(new PageTransitionEvent('pagehide'));
  });
  await page.reload();
  await mount();
  const notice = chat(page).getByTestId('saved-draft');
  await expect(notice).toHaveCount(1);
  await expect(notice).toContainText(body);
  await expect(notice).toContainText('This message may have been sent');
  await expect(input(page)).toHaveText('');
  await notice.getByRole('button', { name: 'Put back in message' }).click();
  await expect(input(page)).toHaveText(body);
  expect(await chatComments(page)).toHaveLength(0);
});

// #7544 (Ben, colab 622): a Chat copy left unconfirmed by an earlier visit was said across the page
// body under the title and over the outline strip. It belongs to Chat: counted on its button and
// listed in Chat with its actions, never on the page.
test('a Chat copy an earlier visit left is counted on Chat and listed there, never said on the page (#7544)', async ({
  page,
}) => {
  await page.goto(fixturePage);
  await page.evaluate(() =>
    sessionStorage.setItem(
      'colab-fixture-drafts:00000000-0000-4000-8000-000000000001',
      JSON.stringify([
        ['unconfirmed:chat:earlier', { value: 'Left by an earlier visit.', edited: true }],
      ]),
    ),
  );
  await run(page, 'mount', { drafts: 'session' });
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
  const button = chatAction(page);
  await expect(button).toHaveAccessibleName('Chat · 1 unconfirmed');
  await expect(button.locator('.tmt-side-rail-count')).toHaveText('1');
  await expect(page.locator('.page-unsent')).toHaveCount(0);
  await expect(page.getByText(/may have been sent/)).toHaveCount(0);
  await button.click();
  const list = chat(page).getByTestId('saved-drafts');
  await expect(list).toContainText('Left by an earlier visit.');
  await expect(list).toContainText('This message may have been sent');
  await expect(list.getByRole('button', { name: 'Put back in message' })).toBeVisible();
  await list.getByRole('button', { name: 'Dismiss notice' }).click();
  await expect(list).toHaveCount(0);
  await page.keyboard.press('Escape');
  await expect(button).toHaveAccessibleName('Chat');
  await expect(button.locator('.tmt-side-rail-count')).toHaveCount(0);
});
