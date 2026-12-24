import { text } from '../src/strings.js';
import { expect, test, type Locator, type Page, type Request } from '@playwright/test';
import { commentsRegion, discussionThread } from '../test/comments-region.js';
import { pairBrowser, restartColab, restartRemote, startDoor } from './harness/browser.js';
import {
  annotationInput,
  askEntry,
  composerText,
  selectInRenderer,
  patchArgs,
  revokeMachine,
  composeChat,
  createPage,
  expectLive,
  expectReconnecting,
  freePort,
  openChat,
  openPage,
  run,
  sendChat,
} from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

/** Whether the whole element is drawn in the window with nothing over its corners or its middle. */
const inSight = (part: Locator) =>
  part.evaluate((node) => {
    const { left, right, top, bottom } = node.getBoundingClientRect();
    return (
      [
        [left + 2, top + 2],
        [right - 2, bottom - 2],
        [(left + right) / 2, (top + bottom) / 2],
      ] as const
    ).every(([x, y]) => {
      const hit = document.elementFromPoint(x, y);
      return !!hit && (node.contains(hit) || hit.contains(node));
    });
  });

// #2572 (#2559 C1a): a Remote restart ends the open page's tunnel and Remote session while the
// device is still paired and serve is running. The page reconnects on its own: no Reconnect
// click, no reload, then it reads the next write and the composer reaches the agent.
test('an open owner page survives a Remote restart without a click or a reload', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('reconnect-agent');
    const browser = await pairBrowser(world, 'reconnect-owner', { talk: true });
    const source =
      '<h1 id="h">Before</h1><h2>Tasks</h2><label><input type="checkbox"> Review</label>';
    const created = createPage(world, 'Remote restart', source, agent.pane);
    const page = await openPage(door, browser, created);
    await expect(page.locator('.status.live .status-label')).toHaveText('Live');
    const frame = await page.locator('iframe').elementHandle();
    const originalFrame = () =>
      page.evaluate((before) => before === document.querySelector('iframe'), frame);
    const checkbox = page.frameLocator('iframe').getByRole('checkbox', { name: 'Review' });
    const confirmation = page.getByRole('dialog', { name: 'Check saved checkbox?' });
    await checkbox.click();
    await expect(confirmation).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(confirmation).toBeHidden();
    await openChat(page);
    const navigations: string[] = [];
    page.on('framenavigated', (frame) => {
      if (frame === page.mainFrame()) navigations.push(frame.url());
    });

    // Remote dies and comes back on the same port, as after a tmt upgrade.
    await door.remote.kill();
    // While it is down the page says so quietly: no card, no button, the page stays.
    await expect(page.locator('.status')).toContainText('Reconnecting…', { timeout: 30_000 });
    await expect(page.getByRole('heading', { name: 'Connection lost', exact: true })).toHaveCount(
      0,
    );
    await expect(page.getByRole('button', { name: 'Reconnect', exact: true })).toHaveCount(0);
    await expect(page.frameLocator('iframe').locator('#h')).toHaveText('Before');
    expect(await originalFrame()).toBe(true);
    // An offline owner click cannot change either the rendered checkbox or saved source.
    await checkbox.click();
    await expect(checkbox).not.toBeChecked();
    await expect(confirmation).toHaveCount(0);
    const saved = JSON.parse(
      run(world, world.binaries.colab, ['page', 'read', created.pageId, '--json']),
    ) as { source: string };
    expect(saved.source).toBe(source);
    await new Promise((resolve) => setTimeout(resolve, 3000));
    await restartRemote(world, door);

    await expect(page.locator('.status.live .status-label')).toHaveText('Live', {
      timeout: 90_000,
    });
    await expect(page.getByRole('button', { name: 'Reconnect', exact: true })).toHaveCount(0);
    expect(await originalFrame()).toBe(true);
    await expect(checkbox).not.toBeChecked();
    await checkbox.click();
    await expect(confirmation).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(confirmation).toBeHidden();

    // It reads: a write after the restart reaches the open tab.
    run(
      world,
      world.binaries.colab,
      patchArgs(world, created.pageId, ['--file', '-', '--json']),
      '<h1 id="h">After</h1>',
    );
    await expect(page.frameLocator('iframe').locator('#h')).toHaveText('After', {
      timeout: 60_000,
    });

    // It talks: the composer reaches the agent with the exact text.
    const composed = await composeChat(page, agent, 'Back after the restart?');
    const sent = await sendChat(page, composed);
    await expect
      .poll(
        () => {
          try {
            return composed.delivered();
          } catch {
            return '';
          }
        },
        { timeout: 60_000 },
      )
      .toContain('Back after the restart?');
    // Count after the answer so the first receipt alone cannot satisfy the restart check (#7668).
    const entry = askEntry(page, sent.operationId);
    await expect(entry.getByTestId('ask-reply')).toBeVisible();
    await expect(entry).toHaveAttribute('data-ledger-state', 'accepted');
    expect(agent.received()).toHaveLength(1);
    const dispatches = world.coreCalls().filter((call) => call.operation === 'dispatch.create');
    expect(dispatches.map((call) => call.operationId)).toEqual([sent.operationId]);
    expect(navigations).toEqual([]);
  });
});

// #8174: Remote can take longer to explain the closed tunnel than the page can stay Live.
test('a stopped Colab shows Reconnecting while Remote is silent and resumes without reload', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'slow-diagnosis');
    const created = createPage(world, 'Slow diagnosis', '<h1>Before</h1>');
    const page = await openPage(door, browser, created);
    const heading = page.frameLocator('iframe').getByRole('heading');
    await expectLive(page);
    await expect(heading).toHaveText('Before');
    let navigations = 0;
    page.on('framenavigated', (frame) => {
      if (frame === page.mainFrame()) navigations++;
    });

    // Hold only the old session's directory probe. Let the real tunnel close and retry.
    let release!: () => void;
    const held = new Promise<void>((resolve) => (release = resolve));
    let probe: Request | undefined;
    await page.route('**/append', async (route) => {
      const request = route.request();
      if (
        request.method() === 'POST' &&
        request.headers()['content-type']?.includes('application/json') &&
        request.postDataJSON()?.operation === 'agents.list'
      ) {
        probe ??= request;
        await held;
      }
      await route.continue();
    });
    try {
      await restartColab(world, door, async () => {
        await expectReconnecting(page);
        expect(probe, 'the disconnect diagnosis reached Remote’s request barrier').toBeDefined();
        await expect(heading).toHaveText('Before');
      });
    } finally {
      release();
      await page.unrouteAll({ behavior: 'wait' });
    }
    // A cancelled probe would not exercise a real late reply.
    expect((await probe!.response())?.status()).toBe(200);
    await expectLive(page, 30_000);
    run(
      world,
      world.binaries.colab,
      patchArgs(world, created.pageId, ['--file', '-', '--json']),
      '<h1>After</h1>',
    );
    await expect(heading).toHaveText('After', { timeout: 30_000 });
    expect(navigations).toBe(0);
  });
});

// #8716: after 50 changes the serve combines them into a checkpoint. An open page holds them one by
// one, and once the serve came back it ended there. It loads the page once more by itself, and
// every text typed before, while the serve was away and after is there exactly once.
test('a page with many changes stays open over a restart and keeps every typed text', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'combined-restart');
    const colab = (args: string[], input?: string) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
    world.linkExtensions();
    const created = colab(['page', 'create', '--title', 'Combined', '--no-open']);
    const [typed, quoted] = [crypto.randomUUID(), crypto.randomUUID()];
    const insert = (id: string, text: string) =>
      colab(
        ['block', 'batch', created.pageId, '--file', '-'],
        JSON.stringify([{ op: 'insert', type: 'paragraph', id, text }]),
      );
    insert(typed, 'start');
    insert(quoted, 'Quote this');

    // One tab types in the page and holds a Chat draft; the other holds an open comment.
    const writer = await openPage(door, browser, created);
    const reader = await openPage(door, browser, created);
    const tabs = [writer, reader];
    const navigations: string[] = [];
    for (const tab of tabs) {
      await expectLive(tab);
      tab.on('framenavigated', (frame) => {
        if (frame === tab.mainFrame()) navigations.push(frame.url());
      });
    }
    const textEnd = process.platform === 'darwin' ? 'Meta+ArrowRight' : 'End';
    const block = (tab: Page, id: string) => tab.locator(`[data-block-id="${id}"]`);
    await reader.bringToFront();
    await block(reader, quoted).click();
    await reader.keyboard.press(textEnd);
    for (const _ of 'this') await reader.keyboard.press('Shift+ArrowLeft');
    await reader.getByRole('button', { name: 'Annotate', exact: true }).click();
    const comment = await annotationInput(
      reader.getByRole('dialog', { name: 'Annotate selection' }),
    );
    await comment.fill('An open comment');
    await writer.bringToFront();
    await openChat(writer);
    const chat = await annotationInput(writer.getByTestId('chat-panel'));
    await chat.fill('A Chat draft');

    for (let i = 0; i < 55; i++) insert(crypto.randomUUID(), `Change ${i}`);
    const { usage } = colab(['page', 'read', created.pageId]);
    expect(usage.checkpointBytes, 'the serve combined the changes').toBeGreaterThan(0);
    for (const tab of tabs) await expect(tab.getByText('Change 54', { exact: true })).toBeVisible();

    await block(writer, typed).click();
    await writer.keyboard.press(textEnd);
    // The serve stops right after the last key, before it can have confirmed this text.
    await writer.keyboard.type(' before');
    await restartColab(world, door, async () => {
      for (const tab of tabs) await expectReconnecting(tab);
      await writer.keyboard.type(' during');
    });
    for (const tab of tabs) await expectLive(tab, 30_000);
    await writer.keyboard.type(' after');

    const whole = 'start before during after';
    for (const tab of tabs) await expect(block(tab, typed)).toHaveText(whole, { timeout: 30_000 });
    // The exact stored text: nothing is missing and nothing is there twice.
    const stored = () => colab(['block', 'get', created.pageId, typed]).block.base;
    await expect.poll(stored, { timeout: 30_000 }).toBe(whole);
    expect(await composerText(comment)).toBe('An open comment');
    expect(await composerText(chat)).toBe('A Chat draft');
    expect(navigations).toEqual([]);

    await writer.reload();
    await expectLive(writer);
    await expect(block(writer, typed)).toHaveText(whole);
    await openChat(writer);
    await expect
      .poll(async () => composerText(await annotationInput(writer.getByTestId('chat-panel'))))
      .toBe('A Chat draft');
  });
});

// #2572 (#2559 C1b-2): a grant the owner revokes while the page is open is a refused fresh open,
// not a lost connection. The page does not retry forever: it ends with the access sentence and
// the one action that fits, pairing again.
test('a device revoked while its page is open ends with the access card and Pair again', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'revoked-owner');
    const created = createPage(world, 'Revoked while open', '<h1 id="h">Revoked</h1>');
    const page = await openPage(door, browser, created);
    await expect(page.locator('.status.live .status-label')).toHaveText('Live');

    revokeMachine(world, browser);

    const card = page.locator('.tmt-ui-notice');
    await expect(card).toContainText(text.failurePairingRemoved, { timeout: 90_000 });
    await expect(card).toContainText('Pair again');
    await expect(card).toContainText('tmt remote pair');
    await expect(page.getByRole('button', { name: 'Reconnect', exact: true })).toHaveCount(0);
  });
});

// A modal drawer makes the page-level card inert, so an ended connection also speaks inside the
// open drawer: its composer owns the same sentence and one action (#2573).
test('a device revoked while its Chat drawer is open shows the ended notice in the drawer', async ({
  browserName,
}, testInfo) => {
  expect(browserName).toBe('chromium');
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'revoked-drawer');
    const created = createPage(world, 'Revoked with Chat open', '<h1 id="h">Revoked</h1>');
    const page = await openPage(door, browser, created);
    await expect(page.locator('.status.live .status-label')).toHaveText('Live');
    await openChat(page);
    const drawer = page.locator('.tmt-side-panel .discussion-region[data-panel="chat"]');
    await expect(drawer).toBeVisible();
    await expect(drawer.locator('.drawer-recovery')).toHaveCount(0);

    revokeMachine(world, browser);

    const notice = drawer.getByTestId('annotation-compose').getByRole('status');
    await expect(drawer.locator('.drawer-recovery')).toHaveCount(0);
    await expect(notice).toContainText(text.failurePairingRemoved, { timeout: 90_000 });
    await expect(notice).toContainText('Pair again');
    await expect(notice).toContainText('tmt remote pair');
    await expect(
      drawer.getByText(text.failurePairingRemoved, {
        exact: true,
      }),
    ).toHaveCount(1);
    await expect(notice.getByRole('button', { name: 'Reconnect', exact: true })).toHaveCount(0);
    // Nothing can be published from an ended page: the composer is not editable and Send is off.
    await expect(
      drawer.getByRole('combobox', { name: 'Message', exact: true }),
    ).not.toHaveAttribute('contenteditable', 'true');
    await expect(
      drawer.getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true }),
    ).toBeDisabled();
    for (const [width, theme] of [
      [1440, 'light'],
      [390, 'dark'],
    ] as const) {
      await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
      await page.evaluate((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      await expect(notice).toBeVisible();
      await page.screenshot({ path: testInfo.outputPath(`ended-drawer-${theme}-${width}.png`) });
    }
  });
});

// #8650: a reply is open and scrolled to when its page ends. Comments says why and offers the way
// back once, in sight without scrolling and clear of the thread, and keeps the draft. On a phone the
// panel covers the page's own card, so this notice is the only one a person can see.
for (const cause of ['page deleted', 'device revoked'] as const)
  test(`a reply open when its connection ends keeps its draft under one reason in sight: ${cause}`, async ({
    browserName,
  }, testInfo) => {
    expect(browserName).toBe('chromium');
    test.setTimeout(240_000);
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const browser = await pairBrowser(world, 'ended-reply');
      const created = createPage(world, 'Ended reply', '<p id="quote">Quoted passage.</p>');
      const page = await openPage(door, browser, created);
      await expectLive(page);
      await selectInRenderer(page, '#quote');
      await page.getByTestId('selection-ask').click();
      const dialog = page.getByRole('dialog', { name: 'Annotate selection' });
      // Long enough to scroll, so the reply is written at the end of the thread.
      const lines = Array.from({ length: 40 }, (_, n) => `Line ${n + 1}`);
      await (await annotationInput(dialog)).fill(lines.join('\n'));
      await dialog.getByRole('button', { name: 'Comment', exact: true }).click();
      const thread = discussionThread(page);
      await expect(thread).toContainText('Line 40');
      await (await annotationInput(thread)).fill('Reply not sent yet');
      const region = commentsRegion(page).locator('.discussion-region');
      await expect.poll(() => region.evaluate((node) => node.scrollTop)).toBeGreaterThan(0);
      const place = async () => ({
        read: (await thread.locator('.comment-body').boundingBox())!.y,
        reply: (await thread.getByRole('combobox', { name: 'Message' }).boundingBox())!.y,
      });
      const before = await place();

      const deleted = cause === 'page deleted';
      if (deleted) run(world, world.binaries.colab, ['delete', created.pageId, '--yes']);
      else revokeMachine(world, browser);

      const panel = commentsRegion(page);
      const notice = panel.locator('.panel-notice');
      const reason = deleted ? text.failurePageGone : text.failurePairingRemoved;
      await expect(notice).toContainText(reason, { timeout: 90_000 });
      const input = panel.getByRole('combobox', { name: 'Message', exact: true });
      await expect(input).not.toHaveAttribute('contenteditable', 'true');
      const after = await place();
      expect(Math.abs(after.read - before.read), 'what is read stays').toBeLessThanOrEqual(1);
      expect(Math.abs(after.reply - before.reply), 'the reply stays').toBeLessThanOrEqual(1);
      await expect(panel.getByTestId('annotation-compose').getByRole('status')).toHaveCount(0);
      const once = [
        panel.getByText(reason, { exact: true }),
        panel.getByRole('link', { name: text.retry, exact: true }),
        ...(deleted ? [] : [panel.locator('.tmt-ui-command')]),
      ];
      const back = panel.getByRole('button', { name: 'Back to comments', exact: true });
      // 480 is a phone with its keyboard open.
      for (const [width, height] of [
        [1440, 900],
        [390, 844],
        [390, 480],
      ] as const) {
        await page.setViewportSize({ width, height });
        for (const part of once) {
          await expect(part, `${width}x${height}`).toHaveCount(1);
          await expect.poll(() => inSight(part), `${width}x${height}`).toBe(true);
        }
        await expect.poll(() => inSight(back), `${width}x${height} header`).toBe(true);
        await expect.poll(() => inSight(input), `${width}x${height} draft`).toBe(true);
        expect(await composerText(input)).toBe('Reply not sent yet');
        for (const theme of ['light', 'dark'] as const) {
          await page.evaluate((theme) => {
            document.documentElement.dataset.theme = theme;
          }, theme);
          await page.screenshot({
            animations: 'disabled',
            path: testInfo.outputPath(`ended-reply-${width}x${height}-${theme}.png`),
          });
        }
      }
    });
  });
