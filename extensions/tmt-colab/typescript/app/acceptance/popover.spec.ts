import { expect, test, type Page } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { createPage, freePort, openPage, run, selectInRenderer } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import {
  backToComments,
  discussionThread,
  chatRegion,
  commentsClose,
  commentsRegion,
} from '../test/comments-region.js';

async function tap(page: Page, target: ReturnType<Page['locator']>) {
  // Wait for the control to stop moving: its position follows the selection asynchronously.
  let box = (await target.boundingBox())!;
  for (let settled = 0; settled < 3;) {
    await page.waitForTimeout(60);
    const next = (await target.boundingBox())!;
    settled = next.x === box.x && next.y === box.y ? settled + 1 : 0;
    box = next;
  }
  await tapAt(page, box.x + box.width / 2, box.y + box.height / 2);
}

/** A real touch: CDP dispatches touch events, which the browser turns into touch pointer events. */
async function tapAt(page: Page, x: number, y: number) {
  const point = { x, y, id: 1 };
  const client = await page.context().newCDPSession(page);
  await client.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [point] });
  await client.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
  await client.detach();
}
const clearSelection = (page: Page) =>
  page
    .frameLocator('iframe')
    .locator('body')
    .evaluate((node) => node.ownerDocument.getSelection()?.removeAllRanges());

test.afterEach(disposeActiveWorlds);
test('the annotation window closes by Cancel, Escape anywhere in it, an outside press or a cleared selection, and keeps a typed draft', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('popover-agent');
    const browser = await pairBrowser(world, 'popover-reader', { talk: true });
    const html =
      '<style>body{margin:0;padding:24px;font:16px/1.6 sans-serif}</style><h1>Popover page</h1><p id="quote">A quote to annotate.</p><p id="other">Another sentence.</p>';
    const page = await openPage(door, browser, createPage(world, 'Popover page', html, agent.pane));
    const popover = page.getByRole('dialog', { name: 'Annotate selection' });
    const pressOutside = async (touch: boolean) => {
      const corner = await page.locator('.tmt-ui-topbar:visible').evaluate((header) => {
        const box = header.getBoundingClientRect();
        const x = box.x + 4;
        const y = box.y + 4;
        const hit = document.elementFromPoint(x, y);
        const outsideInShell =
          !!hit?.closest('.tmt-ui-shell') && !hit.closest('iframe, [role="dialog"], button, a');
        return { x, y, outsideInShell };
      });
      expect(corner.outsideInShell).toBe(true);
      if (touch) await tapAt(page, corner.x, corner.y);
      else await page.mouse.click(corner.x, corner.y);
    };
    // The window is the Comments tab's new thread (#7026); it is a thread once its send is recorded.
    const close = popover.getByRole('button', { name: 'Cancel', exact: true });
    const input = popover.getByRole('combobox', { name: 'Message' });
    // Closing the window leaves Comments open; the reader closes it before the next selection, as
    // a phone's sheet lies over the page.
    const uncover = async (touch: boolean) => {
      await expect(commentsRegion(page)).toBeVisible();
      if (touch) await tap(page, commentsClose(page, 'discussion'));
      else await commentsClose(page, 'discussion').click();
      await expect(commentsRegion(page)).toHaveCount(0);
    };
    const open = async (touch: boolean) => {
      await selectInRenderer(page, '#quote');
      const bubble = page.getByTestId('selection-ask');
      if (touch) await tap(page, bubble);
      else await bubble.click();
      await expect(popover).toBeVisible();
      await expect(
        commentsRegion(page).getByRole('dialog', { name: 'Annotate selection' }),
      ).toHaveCount(1);
      await expect(input).toHaveText(`@${agent.name} `, { useInnerText: true });
    };
    for (const width of [1440, 390]) {
      const touch = width === 390;
      await page.setViewportSize({ width, height: 900 });
      for (const theme of ['light', 'dark']) {
        await page.evaluate((theme) => (document.documentElement.dataset.theme = theme), theme);
        // Cancel closes, returns focus to the page frame and the selection (and its Annotate
        // control) is still there; clearing the selection then removes the control.
        await open(touch);
        await page.screenshot({
          path: test.info().outputPath(`1713-native-${width}-${theme}-popover.png`),
        });
        if (touch) await tap(page, close);
        else await close.click();
        await expect(popover).toHaveCount(0);
        await expect(page.locator('iframe')).toBeFocused();
        await uncover(touch);
        await expect(page.getByTestId('selection-ask')).toBeVisible();
        await clearSelection(page);
        await expect(page.getByTestId('selection-ask')).toBeHidden();

        // Escape from a control that is not the textarea.
        await open(touch);
        await close.focus();
        await page.keyboard.press('Escape');
        await expect(popover).toHaveCount(0);
        await expect(page.locator('iframe')).toBeFocused();
        await uncover(touch);

        // A press outside the popover.
        await open(touch);
        // The empty bar corner passes the press to the parent shell.
        await pressOutside(touch);
        await expect(popover).toHaveCount(0);
        await uncover(touch);

        // A cleared selection closes an untouched composer, including its automatic creator seed.
        await open(touch);
        await clearSelection(page);
        await expect(popover).toHaveCount(0);
        await expect(page.getByTestId('selection-ask')).toBeHidden();
        await uncover(touch);
      }
    }
    // A typed draft is never lost: a page click that clears the selection leaves it open, every
    // close path keeps it, and the same selection brings it back with a quiet note.
    await page.setViewportSize({ width: 1440, height: 900 });
    await open(false);
    await input.fill(`@${agent.name} Keep this draft.`);
    await clearSelection(page);
    await expect(popover).toBeVisible();
    await expect(input).toHaveText(`@${agent.name} Keep this draft.`, { useInnerText: true });
    await input.press('Escape');
    await expect(popover).toHaveCount(0);
    await selectInRenderer(page, '#quote');
    await page.getByTestId('selection-ask').click();
    await expect(popover).toBeVisible();
    await expect(input).toHaveText(`@${agent.name} Keep this draft.`, { useInnerText: true });
    await expect(popover.getByText('Draft kept', { exact: true })).toHaveCount(0);
    await page.screenshot({ path: '/tmp/1713-native-1440-light-draft-kept.png' });
    await pressOutside(false);
    await expect(popover).toHaveCount(0);
    // A different selection gets its settled creator seed, never the earlier typed body.
    await selectInRenderer(page, '#other');
    await page.getByTestId('selection-ask').click();
    await expect(input).toHaveText(`@${agent.name} `, { useInnerText: true });
    await expect(input).not.toContainText('Keep this draft.');
    await expect(popover.getByText('Draft kept', { exact: true })).toHaveCount(0);
    await close.click();
    expect(agent.received()).toHaveLength(0);

    // A send in flight belongs to its window (#5816): the × closes it without waiting, and the same
    // quote shows that window again, still sending and still fencing a second send.
    await selectInRenderer(page, '#quote');
    await page.getByTestId('selection-ask').click();
    await expect(popover.getByText('Draft kept', { exact: true })).toHaveCount(0);
    // Agents are loaded once the list offers them; only then hold the send.
    await input.fill('@');
    await page
      .getByRole('option')
      .filter({ hasText: `@${agent.name} ·` })
      .click();
    let release = () => {};
    const held = new Promise<void>((resolve) => (release = resolve));
    await page.route('**/append', async (route) => {
      // The send's own appends are held; the agent directory read is not. Since #7087 the send
      // first renews the directory (`agents.list`), a separate control call: holding that too
      // stalls the session, not the send.
      const request = route.request();
      const operation = request.headers()['content-type']?.includes('application/json')
        ? (request.postDataJSON() as { operation?: unknown }).operation
        : undefined;
      if (operation !== 'agents.list') await held;
      await route.continue();
    });
    await input.fill(`@${agent.name} Hold this send.`);
    await input.press('Enter');
    // The echo clears the draft immediately; the send fence still prevents a second send.
    await expect(popover.getByTestId('comment-echo')).toContainText('Hold this send.');
    await expect(input).toHaveAttribute('contenteditable', 'true');
    await expect(
      popover.getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true }),
    ).toBeDisabled();
    // From its echo the window is drawn as its thread's view (#7415): the Comments caption's Back
    // puts it away with the send still running. Comments stays open beside the page at 1440, and
    // the next selection still offers Annotate.
    const putAway = backToComments(page);
    await expect(putAway).toBeVisible();
    await putAway.click({ timeout: 2_000 });
    await expect(popover).toHaveCount(0);
    await expect(commentsRegion(page)).toBeVisible();
    await selectInRenderer(page, '#quote');
    await page.getByTestId('selection-ask').click();
    await expect(popover.getByTestId('comment-echo')).toContainText('Hold this send.');
    await expect(
      popover.getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true }),
    ).toBeDisabled();
    expect(agent.received()).toHaveLength(0);
    release();
    await expect.poll(() => agent.received().length).toBe(1);
    await expect(popover).toHaveCount(0);
    const discussion = discussionThread(page);
    const replyInput = discussion.getByRole('combobox', { name: 'Message', exact: true });
    await expect.poll(() => agent.rows().find((row) => row.event === 'replied')?.body).toBeTruthy();
    const reply = agent.rows().find((row) => row.event === 'replied')!.body as string;
    await expect(discussion.getByTestId('ask-reply')).toHaveText(reply);
    // The thread is in the canonical Comments discussion; Chat stays closed.
    await expect(
      commentsRegion(page).getByRole('dialog', { name: 'Annotate selection' }),
    ).toHaveCount(0);
    await expect(chatRegion(page)).toHaveCount(0);
    // Sending clears the old body; the next fresh message is seeded with the same recipient.
    await expect(replyInput).toHaveText(`@${agent.name} `, { useInnerText: true });
    await expect(replyInput.locator('.agent-chip[data-variant="chip"]')).toHaveCount(1);
    await expect(replyInput.locator('.agent-chip-name')).toHaveText(`@${agent.name}`);
    // The recipient line's control names who is asked (m11, #7089).
    await expect(discussion.getByRole('button', { name: /^Who is asked/ })).toHaveText(agent.name);
    await expect(replyInput).not.toContainText('Hold this send.');
    expect(agent.received()).toHaveLength(1);
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      1,
    );
    await replyInput.fill(`@${agent.name} Continue this annotation.`);
    expect(agent.received()).toHaveLength(1);
    await replyInput.press('Enter');
    await expect.poll(() => agent.received().length).toBe(2);
    await expect(discussion.getByTestId('ask-reply')).toHaveCount(2);
    expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
      2,
    );
    await backToComments(page).click();
    await expect(discussion).toHaveCount(0);
  });
});

for (const [width, theme] of [
  [1440, 'light'],
  [390, 'dark'],
] as const)
  test(`@ uses the existing Chat on a bare-paired device without probing talk or sending ${width}`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const agent = await world.startAgent('shortcut-agent');
      const browser = await pairBrowser(world, 'shortcut-reader');
      const page = await openPage(
        door,
        browser,
        createPage(
          world,
          'Shortcut page',
          '<h1>Shortcut page</h1><p id="quote">A real served page.</p>',
          agent.pane,
        ),
      );
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.frameLocator('iframe').locator('#quote').click();
      await page.keyboard.press('Shift+@');
      const chat = page.getByTestId('chat-panel');
      const input = chat.getByRole('combobox', { name: 'Message', exact: true });
      await expect(input).toBeFocused();
      await expect(input).toContainText('@');
      await expect(page.getByRole('option').first()).toBeVisible();
      await input.press('Escape');
      await input.fill('An unsent served draft');
      await input.evaluate((node) => node.setAttribute('data-editor-lifetime', 'retained'));
      await page
        .locator('.tmt-side-panel[aria-label="Page panel"]')
        .getByRole('button', { name: 'Close (Esc)', exact: true })
        .focus();
      await page.keyboard.press('Shift+@');
      await expect(input).toBeFocused();
      await expect(input).toHaveText('An unsent served draft');
      await expect(input).toHaveAttribute('data-editor-lifetime', 'retained');
      // System mode has no data-theme attribute. Check the sheet that will be captured.
      await expect
        .poll(() =>
          chat.evaluate((el) => {
            const sheet = getComputedStyle(el).getPropertyValue('--tmt-ui-surface-sheet').trim();
            return sheet.replace(/^#([\da-f])([\da-f])([\da-f])$/i, '#$1$1$2$2$3$3');
          }),
        )
        .toBe(theme === 'dark' ? '#23221f' : '#ffffff');
      const capture = process.env.COLAB_CAPTURE_DIR;
      if (capture)
        await page.screenshot({ path: `${capture}/2722-served-chat-${width}-${theme}.png` });
      await input.press('Escape');
      await expect(chat).toBeHidden();
      await expect(page.locator('iframe')).toBeFocused();
      expect(agent.received()).toHaveLength(0);
    });
  });

for (const ending of [
  'Escape',
  'blur',
  'keyboard blur',
  'release outside',
  'source update',
] as const)
  test(`a served selection clears and recovers after ${ending}`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const browser = await pairBrowser(world, 'selection-reader');
      const created = createPage(
        world,
        'Selection lifecycle',
        '<p id="quote" style="display:inline-block">A quote to annotate.</p>',
      );
      const page = await openPage(door, browser, created);
      const target = page.frameLocator('iframe').locator('#quote');
      const action = page.getByTestId('selection-ask');
      await selectInRenderer(page, '#quote');
      if (ending === 'Escape') {
        await page.locator('iframe').focus();
        await page.keyboard.press('Escape');
      } else if (ending === 'source update') {
        const renderId = await page.locator('iframe').getAttribute('data-render-id');
        run(world, world.binaries.colab, [
          'page',
          'patch',
          created.pageId,
          '--find',
          'display:inline-block',
          '--replace',
          'display:none',
          '--json',
        ]);
        await expect(target).toBeHidden();
        await expect(page.locator('iframe')).toHaveAttribute('data-render-id', renderId!);
      } else {
        if (ending === 'keyboard blur') {
          await page.locator('iframe').focus();
          await page.keyboard.down('Shift');
          await page.keyboard.down('ArrowLeft');
          await page.locator('body').evaluate((node) => {
            node.tabIndex = -1;
            node.focus();
          });
          await page.keyboard.up('ArrowLeft');
          await page.keyboard.up('Shift');
        } else {
          const box = (await target.boundingBox())!;
          await page.mouse.move(box.x + 1, box.y + box.height / 2);
          await page.mouse.down();
          await page.mouse.move(box.x + box.width - 1, box.y + box.height / 2, { steps: 8 });
          if (ending === 'release outside') await page.mouse.move(-10, -10, { steps: 4 });
          else
            await page.locator('body').evaluate((node) => {
              node.tabIndex = -1;
              node.focus();
            });
          await page.mouse.up();
        }
        await clearSelection(page);
      }
      await expect(action).toBeHidden();
      if (ending !== 'source update') {
        await selectInRenderer(page, '#quote');
        await clearSelection(page);
        await expect(action).toBeHidden();
      }
      expect(world.coreCalls().filter((call) => call.operation === 'dispatch.create')).toHaveLength(
        0,
      );
    });
  });

// Ben's colab 547 report: a selection at the right end of a wide line opened its window far to the
// left, detached from the text. The window now lives at the top of Comments (#7026, m3), so wherever
// the selection is, its thread opens there with the quote and nothing floats over the page.
test('a selection at the right end of a wide line opens its thread in Comments with the quote', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('edge-agent');
    const browser = await pairBrowser(world, 'edge-reader', { talk: true });
    const html =
      '<style>body{margin:0;padding:24px;font:16px/1.6 sans-serif}</style><h1>Edge page</h1>' +
      '<p id="line" style="text-align:right">The plan for the restyle moves the tools onto the <span id="edge">right rail, with the new Chat look)</span></p>';
    const page = await openPage(door, browser, createPage(world, 'Edge page', html, agent.pane));
    for (const width of [1440, 1024]) {
      await page.setViewportSize({ width, height: 900 });
      await selectInRenderer(page, '#edge');
      // The selection really sits at the line's right end.
      const [span, line] = await Promise.all([
        page.frameLocator('iframe').locator('#edge').boundingBox(),
        page.frameLocator('iframe').locator('#line').boundingBox(),
      ]);
      expect(Math.abs(span!.x + span!.width - (line!.x + line!.width))).toBeLessThanOrEqual(1);
      await page.getByTestId('selection-ask').click();
      const comments = commentsRegion(page);
      await expect(comments).toBeVisible();
      const window = comments.getByRole('dialog', { name: 'Annotate selection' });
      await expect(window).toBeVisible();
      await expect(window.locator('.annotation-quote')).toContainText(
        'right rail, with the new Chat look)',
      );
      await expect(window.getByRole('combobox', { name: 'Message' })).toBeFocused();
      // Nothing is drawn over the page: every dialog that shows is inside the side panel.
      const floating = await page.evaluate(
        () =>
          [...document.querySelectorAll('[role="dialog"]')].filter(
            (node) => node.getClientRects().length > 0 && !node.closest('.tmt-side-panel'),
          ).length,
      );
      expect(floating).toBe(0);
      // Escape in its field puts the new thread away first; the next one closes the panel.
      await page.keyboard.press('Escape');
      await expect(window).toBeHidden();
      await page.keyboard.press('Escape');
      await expect(page.locator('.tmt-side-panel[aria-label="Page panel"]')).toBeHidden();
      await clearSelection(page);
    }
  });
});
