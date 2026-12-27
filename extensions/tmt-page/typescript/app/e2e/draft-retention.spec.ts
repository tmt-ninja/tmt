import { commentsClose, commentsRegion, discussionThread } from '../test/comments-region.js';
import { chatAction, commentsAction, pageAction, showResolvedOn } from '../test/page-actions.js';
import { expect, test, type Page } from '@playwright/test';
import { text } from '../src/strings.js';
import { annotationInput } from '../acceptance/harness/ask.js';

const fixture = '/test/ask-page-browser.tsx';
const source = '<p id="selected">Exact selected text</p>';
const storageKey = 'colab-fixture-drafts:00000000-0000-4000-8000-000000000001';

type Mode = 'session' | 'failing' | 'split' | 'sealed';
async function mount(page: Page, drafts: Mode, holdQuestionView = false, holdDraftRead = false) {
  await page.evaluate(async ({ fixture, ...options }) => (await import(fixture)).mount(options), {
    fixture,
    drafts,
    holdQuestionView,
    holdDraftRead,
  });
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
}
async function call(page: Page, method: string, argument?: unknown) {
  return page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
}
async function select(page: Page, selector = '#selected') {
  await page
    .frameLocator('#ask-page-fixture iframe')
    .locator(selector)
    .evaluate((node) => {
      const range = node.ownerDocument.createRange();
      range.selectNodeContents(node);
      const selection = node.ownerDocument.defaultView!.getSelection()!;
      selection.removeAllRanges();
      selection.addRange(range);
    });
  await page.getByTestId('selection-ask').click();
}
async function panel(page: Page, name: 'chat' | 'comments') {
  const host = page.locator('#ask-page-fixture');
  const toggle = await pageAction(host, name === 'chat' ? 'Chat' : 'Comments');
  await toggle.click();
}
/** The fixture store has accepted a draft once sessionStorage holds it: the durable signal. */
async function stored(page: Page, needle: string) {
  await expect
    .poll(() => page.evaluate((key) => sessionStorage.getItem(key) ?? '', storageKey))
    .toContain(needle);
}
async function reload(page: Page, drafts: Mode) {
  await page.reload();
  await call(page, 'change', source);
  await mount(page, drafts);
}

for (const width of [1440, 390]) {
  test(`a selection draft survives reload and returns when the quote is selected again at ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto('/');
    await mount(page, 'session');
    await select(page);
    const composer = page.getByRole('dialog', { name: 'Annotate selection' });
    const input = await annotationInput(composer, 'Agent 1');
    const draft = '@Agent 1 Multiline\n文 draft with 🐈 that reload must keep.';
    await input.fill(draft);
    await page
      .getByRole('dialog', { name: 'Annotate selection' })
      .getByRole('button', { name: 'Cancel', exact: true })
      .click();
    await stored(page, 'Multiline');

    await reload(page, 'session');
    await panel(page, 'comments');
    const saved = page.getByTestId('saved-draft');
    await expect(saved).toHaveCount(1);
    await expect(saved.locator('blockquote')).toHaveText('Exact selected text');
    await expect(saved.locator('.saved-draft-text')).toHaveText(draft);
    await expect(saved.getByText(text.savedDraftQuote)).toBeVisible();
    await commentsClose(page, 'empty').click();

    await select(page);
    await expect(composer.getByText('Draft kept', { exact: true })).toHaveCount(0);
    await expect(input).toHaveText(draft, { useInnerText: true });
    // Restoring neither prepares nor sends.
    expect((await call(page, 'proof')).sends).toEqual([]);
  });
}

test('a confirmed annotation waits for its admitted projection before opening the thread', async ({
  page,
}) => {
  await page.goto('/');
  await mount(page, 'session', true);
  await select(page);
  const annotation = page.getByRole('dialog', { name: 'Annotate selection' });
  const input = annotation.getByRole('combobox', { name: 'Message', exact: true });
  const body = 'Recorded before the live view arrives.';
  await input.fill(body);
  // The words are on the screen in every frame from the send to the thread (#9713).
  await page.evaluate((body) => {
    const seen = { shown: 0, gone: 0, stop: false };
    Object.assign(window, { sentWords: seen });
    const look = () => {
      const drawn = [...document.querySelectorAll<HTMLElement>('.comment-body')].some(
        (node) => node.textContent?.includes(body) && node.checkVisibility(),
      );
      if (drawn) seen.shown++;
      else if (seen.shown) seen.gone++;
      if (!seen.stop) requestAnimationFrame(look);
    };
    requestAnimationFrame(look);
  }, body);
  await input.press('Enter');
  await expect.poll(async () => (await call(page, 'discussionProof')).length).toBe(1);
  await expect(annotation.locator('.comment-body')).toHaveText(body);
  // The sent comment stands where its thread will, so no line says that the discussion loads.
  await expect(
    commentsRegion(page).getByRole('status').filter({ hasText: text.discussionPending }),
  ).toHaveCount(0);
  await expect(discussionThread(page)).toHaveCount(0);
  const [record] = await call(page, 'discussionProof');
  // What is typed meanwhile is the discussion's next message; Enter does not send it from here.
  await input.fill('And one more thing.');
  await input.press('Enter');
  await call(page, 'releaseQuestionView');
  const thread = discussionThread(page);
  await expect(thread.getByTestId('comment-entry')).toHaveCount(1);
  await expect(thread.getByTestId('comment-entry')).toContainText(body);
  await expect(annotation).toHaveCount(0);
  await expect(thread).toHaveAttribute('data-thread-id', record.threadId);
  await expect(thread.getByRole('combobox', { name: 'Message', exact: true })).toHaveText(
    'And one more thing.',
    { useInnerText: true },
  );
  expect((await call(page, 'discussionProof'))[0].comments).toHaveLength(1);
  const words = await page.evaluate(() => {
    const seen = (window as any).sentWords as { shown: number; gone: number; stop: boolean };
    seen.stop = true;
    return seen;
  });
  expect(words.shown).toBeGreaterThan(0);
  expect(words.gone).toBe(0);
});

for (const colorScheme of ['light', 'dark'] as const) {
  test(`a sent annotation opens the same Comments discussion at once in ${colorScheme}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.emulateMedia({ colorScheme });
    await page.goto('/');
    await mount(page, 'session');
    await select(page);
    const annotation = page.getByRole('dialog', { name: 'Annotate selection' });
    const input = await annotationInput(annotation, 'Agent 1');
    const draft = 'A note that belongs in Discussion.';
    await input.fill(draft);
    await expect(annotation.getByText('Draft kept', { exact: true })).toHaveCount(0);
    await expect(commentsRegion(page).getByTestId('saved-draft')).toHaveCount(0);
    await input.press('Enter');
    const region = commentsRegion(page);
    const discussion = region.locator('[data-testid="comments-panel"][data-view="discussion"]');
    const thread = discussion.getByTestId('comment-thread');
    await expect(annotation).toHaveCount(0);
    await expect(discussion).toBeVisible();
    await expect(thread).toHaveAttribute('data-layout', 'discussion');
    await expect(thread.getByTestId('comment-entry')).toHaveCount(1);
    await expect(thread.getByTestId('comment-entry').locator('.comment-body')).toHaveText(draft);
    const id = await thread.getAttribute('data-thread-id');
    expect(id).toBeTruthy();
    const reply = thread.getByRole('combobox', { name: 'Message' });
    await reply.fill('A reply kept silently.');
    await expect(region.getByTestId('saved-draft')).toHaveCount(0);
    await expect(region.getByText('Draft kept', { exact: true })).toHaveCount(0);
    await region.getByRole('button', { name: text.discussionBack, exact: true }).click();
    await region.getByTestId('comments-list').locator('.tmt-thread-card').click();
    await expect(thread).toHaveAttribute('data-thread-id', id!);
    await expect(reply).toHaveText('A reply kept silently.', { useInnerText: true });
    await commentsClose(page, 'discussion').click();
    await panel(page, 'chat');
    const chat = page.getByTestId('chat-panel');
    await chat.getByRole('combobox', { name: 'Message' }).fill('A Chat draft kept silently.');
    await expect(chat.getByText('Draft kept', { exact: true })).toHaveCount(0);
    await expect(chat.getByTestId('saved-draft')).toHaveCount(0);
  });
}

// A press in the page's content closes an open saved annotation, as a press on the page around the
// frame does, and keeps its unsent draft for the thread (#7266). A press that starts a selection
// keeps it open. Beside the page only: on a phone the window's sheet covers the content.
test('a press in the page content closes a saved annotation and keeps its draft; a selecting drag does not (#7266)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  await mount(page, 'session');
  await call(
    page,
    'change',
    '<p id="other">A passage nobody annotated, long enough to drag across.</p><p id="selected">Exact selected text</p><p id="second">Second passage to annotate</p>',
  );
  const frame = page.frameLocator('#ask-page-fixture iframe');
  await expect(frame.locator('#other')).toBeVisible();
  const window = page.getByRole('dialog', { name: 'Annotate selection' });
  const discussion = commentsRegion(page).locator('[data-view="discussion"]');
  // A successful first message hands off to the selected discussion.
  const saved = async (passage: string, message: string) => {
    await frame.locator(passage).evaluate((node) => {
      const range = node.ownerDocument.createRange();
      range.selectNodeContents(node);
      const selection = node.ownerDocument.defaultView!.getSelection()!;
      selection.removeAllRanges();
      selection.addRange(range);
    });
    await page.getByTestId('selection-ask').click();
    const input = await annotationInput(window, 'Agent 1');
    await input.fill(`@Agent 1 ${message}`);
    await input.press('Enter');
    await expect(window).toHaveCount(0);
    await expect(discussion).toBeVisible();
    return discussion.getByRole('combobox', { name: 'Message' });
  };
  // The passage nobody annotated, where the page shows it.
  const other = async () => {
    const box = (await frame.locator('#other').boundingBox())!;
    const at = { x: box.x + 8, y: box.y + box.height / 2 };
    expect(await page.evaluate(({ x, y }) => document.elementFromPoint(x, y)?.localName, at)).toBe(
      'iframe',
    );
    return { ...at, end: box.x + Math.min(box.width, 300) - 8 };
  };

  const input = await saved('#selected', 'First note');
  const draft = '@Agent 1 An unsent reply for later.';
  await input.fill(draft);
  const point = await other();
  await page.mouse.click(point.x, point.y);
  await expect(discussion).toBeHidden();
  // Its thread opens with the draft, and nothing was sent.
  const panel = commentsRegion(page);
  await panel.getByTestId('comments-list').locator('.tmt-thread-card').first().click();
  const reply = panel.getByTestId('comments-panel').getByRole('combobox', { name: 'Message' });
  await expect(reply).toHaveText(draft, { useInnerText: true });
  expect((await call(page, 'proof')).sends).toHaveLength(1);

  // A drag that selects in the content keeps the saved window and its draft.
  const second = await saved('#second', 'Second note');
  await second.fill(draft);
  const drag = await other();
  await page.mouse.move(drag.x, drag.y);
  await page.mouse.down();
  await page.mouse.move(drag.end, drag.y, { steps: 8 });
  await page.mouse.up();
  expect(
    await frame
      .locator('#other')
      .evaluate((node) => node.ownerDocument.getSelection()!.toString().trim()),
  ).not.toBe('');
  // Two frames on, the window and its draft are still there.
  await page.evaluate(
    () => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))),
  );
  await expect(discussion).toBeVisible();
  await expect(second).toHaveText(draft, { useInnerText: true });
  expect((await call(page, 'proof')).sends).toHaveLength(2);
});

// The content press is a cosmetic frame message (#7266): the page admits it only from the bound
// frame, with the live render and exactly its two keys. Another frame's copy, or one with an extra
// key or an old render, closes nothing; the exact one from the frame closes the saved window.
test('a content-click from another frame, with an extra key or an old render closes nothing (#7266)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  await page.evaluate(() => {
    const seen: string[] = [];
    (window as unknown as { renderIds: string[] }).renderIds = seen;
    addEventListener('message', (event) => {
      const id = (event.data as { renderId?: unknown } | null)?.renderId;
      if (typeof id === 'string') seen.push(id);
    });
  });
  await mount(page, 'session');
  await select(page);
  const window = page.getByRole('dialog', { name: 'Annotate selection' });
  const input = await annotationInput(window, 'Agent 1');
  await input.fill('@Agent 1 First note');
  await input.press('Enter');
  const discussion = commentsRegion(page).locator('[data-view="discussion"]');
  await expect(window).toHaveCount(0);
  await expect(discussion).toBeVisible();
  const reply = discussion.getByRole('combobox', { name: 'Message' });
  const draft = '@Agent 1 Kept through forged presses.';
  await reply.fill(draft);
  const renderId = await page.evaluate(() =>
    (window as unknown as { renderIds: string[] }).renderIds.at(-1)!,
  );
  // Another frame on the page, with the live render and the exact keys.
  await page.evaluate(
    (renderId) =>
      new Promise<void>((resolve) => {
        const other = document.createElement('iframe');
        addEventListener('message', function done(event) {
          if (event.source !== other.contentWindow) return;
          removeEventListener('message', done);
          resolve();
        });
        other.srcdoc = `<script>parent.postMessage(${JSON.stringify({ type: 'colab.render.content-click', renderId })}, '*')</script>`;
        document.body.append(other);
      }),
    renderId,
  );
  // The bound frame, with an extra key, then with another render's ID.
  const frame = page.frameLocator('#ask-page-fixture iframe');
  const post = (message: Record<string, unknown>) =>
    frame.locator('body').evaluate((body, message) => {
      body.ownerDocument.defaultView!.parent.postMessage(message, '*');
    }, message);
  await post({ type: 'colab.render.content-click', renderId, x: 1 });
  await post({ type: 'colab.render.content-click', renderId: `${renderId}-old` });
  // Two frames later the window and its draft are still there.
  await page.evaluate(
    () => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))),
  );
  await expect(discussion).toBeVisible();
  await expect(reply).toHaveText(draft, { useInnerText: true });
  // The exact message from the bound frame closes it.
  await post({ type: 'colab.render.content-click', renderId });
  await expect(discussion).toBeHidden();
  expect((await call(page, 'proof')).sends).toHaveLength(1);
});

// Every tab of the side panel stays mounted (#7026): Comments -> Chat -> Comments keeps a new
// thread's unsent window with its text, and the switch changes nothing Comments holds (#7064).
test('switching to Chat and back keeps an unsent new-thread window and its text', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  await mount(page, 'session');
  await select(page);
  const composer = page.getByRole('dialog', { name: 'Annotate selection' });
  const input = await annotationInput(composer, 'Agent 1');
  await input.fill('Unsent words that a tab switch must keep.');
  const original = await input.elementHandle();
  const tabs = page.locator('.tmt-side-panel:not([hidden])').getByRole('tablist');
  await tabs.getByRole('tab', { name: /^Chat/ }).click();
  await expect(composer).toBeHidden();
  await expect(tabs).toBeHidden();
  await expect(page.locator('.page-chat-heading:visible')).toHaveCount(1);
  await (await commentsAction(page)).click();
  await expect(composer).toBeVisible();
  expect(await input.evaluate((node, original) => node === original, original)).toBe(true);
  await expect(input).toHaveText('Unsent words that a tab switch must keep.', {
    useInnerText: true,
  });
  // Opening Chat from the rail and returning through More keeps it too.
  await chatAction(page).click();
  await expect(composer).toBeHidden();
  await (await commentsAction(page)).click();
  await expect(composer).toBeVisible();
  expect(await input.evaluate((node, original) => node === original, original)).toBe(true);
  await expect(input).toHaveText('Unsent words that a tab switch must keep.', {
    useInnerText: true,
  });
});

// A status change runs on its own: closing the panel puts its thread away at once (#7064), and the
// next passage can be annotated while the write is still out (#8148, #7608).
for (const action of [text.threadResolve, text.threadReopen]) {
  test(`a passage can be annotated while a ${action} is still being written`, async ({ page }) => {
    const reopening = action === text.threadReopen;
    await page.setViewportSize({ width: 1440, height: 900 });
    if (reopening) await showResolvedOn(page);
    await page.goto('/');
    await mount(page, 'session');
    if (reopening) {
      await call(page, 'change', source + '<p id="next">A second passage.</p>');
      await expect(page.frameLocator('#ask-page-fixture iframe').locator('#next')).toBeVisible();
    }
    await select(page);
    const composer = page.getByRole('dialog', { name: 'Annotate selection' });
    const input = composer.getByRole('combobox', { name: 'Message', exact: true });
    await input.pressSequentially('A comment to resolve.');
    await input.press('Enter');
    const thread = discussionThread(page);
    await expect(thread.getByTestId('comment-entry')).toHaveCount(1);
    await expect(composer).toHaveCount(0);
    const statusButton = (name: string) =>
      commentsRegion(page).getByRole('button', { name, exact: true });
    if (reopening) await statusButton(text.threadResolve).click();
    await expect(statusButton(action)).toBeEnabled();
    await call(page, 'holdStatusOnce');
    await statusButton(action).click();
    await expect(
      statusButton(reopening ? text.threadReopening : text.threadResolving),
    ).toBeDisabled();
    // The rail's Comments is fenced while the status is busy; the panel's own Close still ends it.
    await commentsClose(page, 'discussion').click();
    await expect(page.locator('.tmt-side-panel:not([hidden])')).toHaveCount(0);
    await expect(thread).toHaveCount(0);
    await select(page, reopening ? '#next' : '#selected');
    await expect(input).toBeEnabled();
    await input.pressSequentially('Typed during the write.');
    await expect(input).toHaveText('Typed during the write.', { useInnerText: true });
    await call(page, 'releaseStatus');
    // The settled status belongs to the other thread: this window keeps its words and can send them.
    await expect(input).toHaveText('Typed during the write.', { useInnerText: true });
    await input.press('Enter');
    await expect(thread.getByTestId('comment-entry')).toHaveText(/Typed during the write\./);
    expect((await call(page, 'proof')).actions).toContain(
      reopening ? 'status:reopen' : 'status:resolve',
    );
  });
}

test('Chat and thread reply drafts survive reload; an emptied draft stays gone', async ({
  page,
}) => {
  await page.goto('/test/ask-page-browser.html');
  await mount(page, 'session');
  await panel(page, 'chat');
  const chat = await annotationInput(page.getByTestId('chat-panel'), 'Agent 1');
  await chat.fill('Chat draft that survives.');
  await stored(page, 'Chat draft that survives.');
  await reload(page, 'session');
  await expect(page.getByTestId('chat-panel')).toBeVisible();
  const restored = await annotationInput(page.getByTestId('chat-panel'), 'Agent 1');
  await expect(restored).toHaveText('Chat draft that survives.', { useInnerText: true });
  await restored.press('ControlOrMeta+A');
  await restored.press('Backspace');
  await expect
    .poll(() => page.evaluate((key) => sessionStorage.getItem(key) ?? '', storageKey))
    .not.toContain('Chat draft');
  await reload(page, 'session');
  await expect(page.getByTestId('chat-panel')).toBeVisible();
  await expect(await annotationInput(page.getByTestId('chat-panel'), 'Agent 1')).toHaveText('', {
    useInnerText: true,
  });
  expect((await call(page, 'proof')).sends).toEqual([]);
});

for (const [title, earlier] of [
  ['with nothing stored', undefined],
  ['with an older draft stored', 'An older draft.'],
] as const)
  test(`words typed in Chat as the stored drafts arrive stay, in the same box, ${title} (#9459)`, async ({
    page,
  }) => {
    await page.goto('/test/ask-page-browser.html');
    if (earlier) {
      await mount(page, 'session');
      await panel(page, 'chat');
      await (await annotationInput(page.getByTestId('chat-panel'), 'Agent 1')).fill(earlier);
      await stored(page, earlier);
      await page.reload();
    }
    await mount(page, 'session', false, true);
    if (!earlier) await panel(page, 'chat');
    const input = await annotationInput(page.getByTestId('chat-panel'), 'Agent 1');
    await input.click();
    const box = (await input.elementHandle())!;
    // The last words and the stored drafts come in one task, so one render has both.
    await page.evaluate(async (fixture) => {
      const { finishDraftRead } = await import(fixture);
      document.execCommand('insertText', false, 'Typed as they arrive');
      finishDraftRead();
    }, fixture);
    await stored(page, 'Typed as they arrive');
    await page.keyboard.type(', and on.');
    await expect(input).toHaveText('Typed as they arrive, and on.', { useInnerText: true });
    expect(await input.evaluate((now, before) => now === before, box)).toBe(true);
    await stored(page, 'Typed as they arrive, and on.');
  });

test('an older draft comes into the empty Chat box that has the cursor (#9459)', async ({
  page,
}) => {
  await page.goto('/test/ask-page-browser.html');
  await mount(page, 'session');
  await panel(page, 'chat');
  await (await annotationInput(page.getByTestId('chat-panel'), 'Agent 1')).fill('An older draft.');
  await stored(page, 'An older draft.');
  await page.reload();
  await mount(page, 'session', false, true);
  const input = await annotationInput(page.getByTestId('chat-panel'), 'Agent 1');
  await input.click();
  await expect(input).toHaveText('', { useInnerText: true });
  await call(page, 'finishDraftRead');
  await expect(input).toHaveText('An older draft.', { useInnerText: true });
  await expect(input).toBeFocused();
});

test('dragging another tab opens its page and keeps the unsent text of this one (#8819)', async ({
  page,
}) => {
  const [first, second] = [1, 2].map(
    (n) => `00000000-0000-4000-8000-${String(n).padStart(12, '0')}`,
  );
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/test/ask-page-browser.html');
  await mount(page, 'session');
  // The fixture opens its own address first.
  await page.evaluate((hash) => {
    location.hash = hash;
  }, `/pages/${first}?tabs=-,${second}`);
  const row = page.locator('[data-document-tab]');
  const order = () =>
    row.evaluateAll((all) => all.map((one) => (one as HTMLElement).dataset.documentTab));
  await expect.poll(order).toEqual([first, second]);
  await panel(page, 'chat');
  const chat = await annotationInput(page.getByTestId('chat-panel'), 'Agent 1');
  await chat.fill('Not sent yet.');
  // At once, before the draft's own delayed write.
  const [to, from] = [(await row.first().boundingBox())!, (await row.last().boundingBox())!];
  await page.mouse.move(from.x + 40, from.y + 10);
  await page.mouse.down();
  await page.mouse.move(to.x + 40, to.y + 10, { steps: 4 });
  await page.mouse.up();
  await expect(
    page.frameLocator('#ask-page-fixture iframe').getByText('Another fixture page'),
  ).toBeVisible();
  expect(await order()).toEqual([second, first]);
  await stored(page, 'Not sent yet.');
  await row.last().click();
  await expect(await annotationInput(page.getByTestId('chat-panel'), 'Agent 1')).toHaveText(
    'Not sent yet.',
    { useInnerText: true },
  );
  expect((await call(page, 'proof')).sends).toEqual([]);
});

test('a draft for a thread that no longer exists is listed, readable and discardable', async ({
  page,
}) => {
  await page.goto('/');
  const gone = '00000000-0000-4000-8000-000000000004:00000000-0000-4000-8000-0000000000aa';
  await page.evaluate(
    ({ key, gone }) =>
      sessionStorage.setItem(
        key,
        JSON.stringify([[gone, { value: 'Reply to a vanished thread.' }]]),
      ),
    { key: storageKey, gone },
  );
  await mount(page, 'session');
  await panel(page, 'comments');
  const saved = page.getByTestId('saved-draft');
  await expect(saved).toHaveCount(1);
  await expect(saved.locator('.saved-draft-text')).toHaveText('Reply to a vanished thread.');
  await expect(saved.getByText(text.savedDraftThreadGone)).toBeVisible();
  await saved.getByRole('button', { name: text.savedDraftDiscard }).click();
  await expect(saved).toHaveCount(0);
  await expect
    .poll(() => page.evaluate((key) => sessionStorage.getItem(key) ?? '', storageKey))
    .not.toContain('vanished');
});

test('failed device storage says drafts are not saved and keeps the in-tab draft', async ({
  page,
}) => {
  await page.goto('/');
  await mount(page, 'failing');
  await select(page);
  const composer = page.getByRole('dialog', { name: 'Annotate selection' });
  const input = await annotationInput(composer, 'Agent 1');
  await input.fill('@Agent 1 Only in this tab.');
  await expect(composer.getByText(text.draftsNotSaved)).toBeVisible();
  await expect(input).toHaveText('@Agent 1 Only in this tab.', { useInnerText: true });
  await page
    .getByRole('dialog', { name: 'Annotate selection' })
    .getByRole('button', { name: 'Cancel', exact: true })
    .click();
  await select(page);
  await expect(input).toHaveText('@Agent 1 Only in this tab.', { useInnerText: true });
  expect((await call(page, 'proof')).sends).toEqual([]);
});

test("a late draft write of the page left behind never clears the next page's not-saved notice", async ({
  page,
}) => {
  await page.goto('/test/ask-page-browser.html');
  await mount(page, 'split');
  await panel(page, 'chat');
  const first = await annotationInput(page.getByTestId('chat-panel'), 'Agent 1');
  await first.fill('Draft on the first page.');
  const previous = await first.elementHandle();
  await page.evaluate(() => {
    location.hash = '/pages/notes';
  });
  // Chat follows the window, but the previous page's composer must be gone (#7572).
  await expect.poll(() => previous.evaluate((node) => node.isConnected)).toBe(false);
  await expect(page.getByTestId('chat-panel')).toBeVisible();
  const second = await annotationInput(page.getByTestId('chat-panel'), 'Agent 1');
  await second.fill('Draft on the second page.');
  const notice = page.getByTestId('chat-panel').getByText(text.draftsNotSaved);
  await expect(notice).toBeVisible();
  await call(page, 'releaseDraftWrite');
  await stored(page, 'Draft on the first page.');
  await expect(notice).toBeVisible();
  await expect(second).toHaveText('Draft on the second page.', { useInnerText: true });
  expect((await call(page, 'proof')).sends).toEqual([]);
});

test('a page that goes at any moment after Enter keeps the words once, or has sent them', async ({
  page,
}) => {
  test.setTimeout(90_000);
  page.on('dialog', (dialog) => void dialog.accept());
  const openChat = async () => {
    await mount(page, 'sealed');
    const chat = page.getByTestId('chat-panel');
    if (!(await chat.isVisible())) await panel(page, 'chat');
    return { chat, input: await annotationInput(chat, 'Agent 1') };
  };
  await page.goto('/test/ask-page-browser.html');
  for (const wait of [0, 5, 15, 30, 45, 60, 75, 90, 120]) {
    const words = `Words that go after ${wait} ms`;
    const { input } = await openChat();
    await input.click();
    await input.pressSequentially(words);
    // A draft of what is typed is stored soon after its last key.
    await expect
      .poll(() =>
        page.evaluate(async () => {
          const path = '/src/draft-store.ts';
          const { LocalDraftStore } = await import(path);
          const drafts = await new LocalDraftStore('fixture', 'device').load(
            '00000000-0000-4000-8000-000000000001',
          );
          return drafts.get('chat')?.value;
        }),
      )
      .toBe(words);
    const loaded = page.waitForEvent('load');
    await page.evaluate((wait) => {
      const go = () => setTimeout(() => location.reload(), wait);
      document.addEventListener('keydown', go, { capture: true, once: true });
    }, wait);
    // The page can go while the key is still being reported.
    await input.press('Enter').catch(() => {});
    await loaded;
    const recorded = await page.evaluate(() => localStorage.getItem('test:chat-recorded'));
    const { chat, input: box } = await openChat();
    const times = async () => (await chat.innerText()).split(words).length - 1;
    if (recorded === words) {
      // Its copy may still wait for the confirmation. Back in the box, it would go twice.
      await expect(box, `${wait} ms: recorded`).toHaveText('', { useInnerText: true });
      expect(await times(), `${wait} ms: recorded`).toBeLessThanOrEqual(1);
    } else await expect.poll(times, `${wait} ms`).toBe(1);
    // The next round starts from an empty device.
    await page.evaluate(() => {
      localStorage.clear();
      indexedDB.deleteDatabase('tmt-colab');
    });
    await page.reload();
  }
});

test('the real encrypted store keeps drafts in IndexedDB across reload and refuses a copied scope', async ({
  page,
}) => {
  await page.goto('/');
  const load = (space: string) =>
    page.evaluate(async (space) => {
      const path = '/src/draft-store.ts';
      const { LocalDraftStore } = await import(path);
      const loaded = await new LocalDraftStore(space, 'device').load('page');
      return loaded ? [...loaded] : null;
    }, space);
  const saved = await page.evaluate(async () => {
    const path = '/src/draft-store.ts';
    const { LocalDraftStore } = await import(path);
    const store = new LocalDraftStore('space', 'device');
    return store.apply(
      'page',
      new Map([['chat', { value: 'Real IndexedDB draft 🐈\nsecond line', edited: true }]]),
    );
  });
  expect(saved).toBe(true);
  await page.reload();
  expect(await load('space')).toEqual([
    ['chat', { value: 'Real IndexedDB draft 🐈\nsecond line', edited: true }],
  ]);
  // The same bytes under another scope do not decrypt.
  expect(await load('other-space')).toEqual([]);
  const raw = await page.evaluate(
    () =>
      new Promise<string>((resolve, reject) => {
        const open = indexedDB.open('tmt-colab', 1);
        open.onerror = () => reject(open.error);
        open.onsuccess = () => {
          const get = open.result
            .transaction('keys')
            .objectStore('keys')
            .get('drafts:space:device:page');
          get.onsuccess = () => resolve(JSON.stringify(get.result));
        };
      }),
  );
  expect(raw).not.toContain('Real IndexedDB');
});
