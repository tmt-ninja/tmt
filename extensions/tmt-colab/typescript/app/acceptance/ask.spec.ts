import { text } from '../src/strings.js';
import { selectionAction } from '../test/page-actions.js';
import { discussionThread } from '../test/comments-region.js';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import {
  expect,
  test,
  type BrowserContext,
  type Page,
  type Request,
  type Response,
} from '@playwright/test';
import { pairBrowser, restartColab, restartRemote, startDoor } from './harness/browser.js';
import {
  attachLiveState,
  patchArgs,
  annotationInput,
  selectInRenderer,
  askEntry,
  askState,
  revokeMachine,
  createPage,
  freePort,
  openPage,
  composeChat,
  expectLive,
  openChat,
  run,
  sendChat,
  pageAddress,
} from './harness/ask.js';
import { until } from './harness/process.js';
import { captureResponsive } from './harness/captures.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import type { AcceptanceWorld } from './harness/world.js';

// #1110 Ask agent real-binary acceptance. The Ask UI, Remote operations, the page
// (`tmt colab page create`), the recipient and `tmt reply` are all real; the page exists
// before the paired browsers register. The held case waits for a Remote-provided hold
// fixture; held behavior is also covered by unit tests.
//
// Architecture: no native bridge ledger. The asker's browser calls Remote
// operations as its paired device and records the ask, its states and the
// reply in its own Colab stream. v1 is owner-only.

const PAGE_HTML = '<h1>Ask acceptance</h1><p id="quote">Exact selected sentence for the agent.</p>';

/** Arm before Remote dies; a fresh mounted registration proves post-restart recovery. The page
 * reconnects by itself (#2572): there is nothing to click. */
function restartRecovery(page: Page) {
  const content = page.frameLocator('iframe').getByRole('heading', { name: 'Ask acceptance' });
  let registered = false;
  const observe = (response: Response) => {
    if (
      new URL(response.url()).pathname.endsWith('/api/devices/register') &&
      response.request().method() === 'POST' &&
      response.status() === 200
    )
      registered = true;
  };
  page.on('response', observe);
  return async () => {
    try {
      await expect.poll(() => registered, { timeout: 90_000 }).toBe(true);
      await expect(page.locator('.status.live .status-label')).toHaveText('Live', {
        timeout: 60_000,
      });
      await expect(page.getByRole('button', { name: 'Reconnect', exact: true })).toHaveCount(0);
      await expect(
        page.getByRole('heading', { name: /^(Preview stopped|Access ended)$/ }),
      ).toHaveCount(0);
      await expect(content).toBeVisible();
      await openChat(page);
    } finally {
      page.off('response', observe);
    }
  };
}

// #8358: a page presence read can already be in progress when Chat mounts. Observe
// from navigation through composition, without routing requests or retaining any payload.
function driverDirectory() {
  type Step = 'session' | 'mount' | 'agents';
  const reads: Record<Step, { started: number; state: string }[]> = {
    session: [],
    mount: [],
    agents: [],
  };
  const watch = async (request: Request) => {
    const path = new URL(request.url()).pathname;
    let step: Step;
    if (path.endsWith('/api/session')) step = 'session';
    else if (path === '/sdk/mount') step = 'mount';
    else {
      if (
        request.method() !== 'POST' ||
        !path.endsWith('/append') ||
        !request.headers()['content-type']?.includes('application/json')
      )
        return;
      try {
        if (request.postDataJSON()?.operation !== 'agents.list') return;
      } catch {
        return;
      }
      step = 'agents';
    }
    const read = { started: performance.now(), state: 'pending' };
    if (reads[step].length === 4) reads[step].shift();
    reads[step].push(read);
    try {
      const response = await request.response();
      if (!response || (await response.finished())) read.state = 'failed';
      else read.state = `HTTP ${response.status()}`;
    } catch {
      read.state = 'failed';
    }
  };
  const summary = () => {
    const now = performance.now();
    return JSON.stringify(reads, (key, value) =>
      key === 'started' ? `${Math.round(now - value)} ms ago` : value,
    );
  };
  return { reads, watch, summary };
}

/** Parks only the browser's fresh SDK `listAgents` read while `__holdFreshDirectory` is set, so a
 * test can observe the composer between Reconnect and the directory answer. Production binaries,
 * transport and dispatch are untouched. */
async function holdableDirectory(context: BrowserContext) {
  await context.route('**/sdk/remote-v1.js', async (route) => {
    const response = await route.fetch();
    let body = await response.text();
    body = body.replace(
      'function operations(session, options = {})',
      'function nativeOperations(session, options = {})',
    );
    if (!body.includes('function nativeOperations('))
      throw new Error('SDK operations owner not found');
    body += `\nfunction operations(session, options = {}) { const port = nativeOperations(session, options); return { ...port, listAgents: async () => { if (globalThis.__holdFreshDirectory) { globalThis.__directoryHeld = true; await new Promise((resolve) => (globalThis.__heldDirectoryReads ??= []).push(resolve)); } return port.listAgents(); } }; }\n`;
    await route.fulfill({ response, body });
  });
}
async function scenario(
  world: AcceptanceWorld,
  options: { gated?: boolean; holdDirectory?: boolean } = {},
) {
  const door = await startDoor(world, await freePort());
  const recipient = await world.startAgent('ask-recipient', options);
  const asker = await pairBrowser(world, 'asker-browser', { talk: true });
  if (options.holdDirectory) await holdableDirectory(asker.context);
  const viewer = await pairBrowser(world, 'viewer-browser');
  // The page is created first; each paired device registers when it opens it.
  const page = createPage(world, 'Ask acceptance', PAGE_HTML);
  const askerPage = await openPage(door, asker, page);
  return { door, recipient, page, asker, viewer, askerPage };
}

const replyBody = (message: string) =>
  `ask-reply:${createHash('sha256').update(message).digest('hex').slice(0, 16)}`;
const dispatches = (world: AcceptanceWorld) =>
  world.coreCalls().filter((call) => call.operation === 'dispatch.create');
const askerName = 'asker-browser';

test.describe('Ask agent real-binary acceptance (#1110)', () => {
  test.afterEach(disposeActiveWorlds);

  for (const driver of ['claude', 'codex', undefined] as const) {
    test(`verified driver crosses the served Remote boundary without changing the reply look: ${driver ?? 'absent'}`, async () => {
      await withWorld(async (world) => {
        const door = await startDoor(world, await freePort());
        const recipient = await world.startAgent(
          driver ? `${driver}-recipient` : 'claude-codex-content',
          { driver },
        );
        // Core provenance: real launch and installed provider hook, not a stored claim.
        const listing = await world.tmt(['ls', '--json']);
        expect(listing.code).toBe(0);
        const rows = listing.json?.identities as Array<{ id: string; runningDriver?: string }>;
        const row = rows.find((value) => value.id === recipient.id);
        expect(row).toBeDefined();
        if (driver) expect(row?.runningDriver).toBe(driver);
        else expect(row).not.toHaveProperty('runningDriver');
        const browser = await pairBrowser(world, 'driver-viewer', { talk: true });
        const created = createPage(world, 'Verified driver', '<h1>Verified driver</h1>');
        const { reads, watch, summary } = driverDirectory();
        const page = await openPage(door, browser, created, (page) => {
          page.on('request', watch);
        });
        // Production mounted app and SDK, without interception or directory/store seams.
        let draft: Awaited<ReturnType<typeof composeChat>>;
        try {
          draft = await composeChat(page, recipient, 'claude codex data-running-driver=codex');
        } catch (error) {
          // Snapshot at the failed assertion, before collecting the page's connection state.
          const traffic = summary();
          const shown = await attachLiveState(page);
          if (error instanceof Error)
            error.message += ` · page ${shown?.state ?? 'unknown'} · directory HTTP ${traffic}`;
          throw error;
        } finally {
          page.off('request', watch);
        }
        expect(reads.agents.length).toBeGreaterThan(0);
        const ask = await sendChat(page, draft);
        await until(() => recipient.received().length === 1, 'one real recipient delivery');
        const entry = askEntry(page, ask.operationId);
        await expect(entry.getByTestId('ask-reply')).toHaveText(replyBody(ask.delivered()));
        const turn = entry.locator('.conversation-turn[data-turn-role="agent"]');
        // The verified driver is observed but never shown: one reply look (#4111).
        await expect(turn).not.toHaveAttribute('data-running-driver');
        await expect(turn.locator('.agent-chip-driver')).toHaveCount(0);
        // The turn's avatar names the agent, so the chip carries no icon.
        await expect(turn.locator('.agent-chip .lucide-bot')).toHaveCount(0);
        await captureResponsive(page, `real-driver-${driver ?? 'absent'}`);
        await page.reload();
        // Reload returns after navigation; wait for the verified page before opening its rail.
        await expectLive(page);
        await openChat(page);
        await expect(askEntry(page, ask.operationId).getByTestId('ask-reply')).toHaveText(
          replyBody(ask.delivered()),
        );
        await expect(
          askEntry(page, ask.operationId).locator('.conversation-turn[data-turn-role="agent"]'),
        ).not.toHaveAttribute('data-running-driver');
        await expect(askEntry(page, ask.operationId).locator('.agent-chip-driver')).toHaveCount(0);
        expect(recipient.received()).toHaveLength(1);
        expect(dispatches(world)).toHaveLength(1);
      });
    });
  }

  test(`direct Chat send: the turn reaches the recipient exactly once and the reply shows in a second viewer`, async () => {
    await withWorld(async (world) => {
      const s = await scenario(world);
      const draft = await composeChat(s.askerPage, s.recipient, 'Explain this sentence');
      expect(new URL(s.askerPage.url()).pathname).toBe(pageAddress(s.page));
      expect(new URL(s.askerPage.url()).hash).toBe('');
      const ask = await sendChat(s.askerPage, draft);
      // The input stays ready for another explicit turn; no preview screen exists.
      await expect(s.askerPage.getByTestId('ask-preview')).toHaveCount(0);
      await expect(
        s.askerPage.getByTestId('chat-panel').getByRole('combobox', { name: 'Message' }),
      ).toBeFocused();
      await expect(askEntry(s.askerPage, ask.operationId)).toHaveAttribute(
        'data-ledger-state',
        'accepted',
      );
      await until(() => s.recipient.received().length === 1, 'recipient received the ask');
      expect(s.recipient.received()).toHaveLength(1);
      // The text starts with Remote's stable device-name line and names the page itself.
      expect(draft.delivered().startsWith(`[remote: ${askerName}]\n`)).toBe(true);
      // The link names the page by the work number the CLI reported for it (#7677).
      expect(s.page.workNumber).toMatch(/^W-[1-9][0-9]*$/);
      expect(draft.delivered()).toContain(`\nLink: ${s.door.origin}/page/${s.page.workNumber}\n`);
      expect(dispatches(world)).toHaveLength(1);
      // The real `tmt reply` shows up on the asker's page, attributed to the agent,
      // and in a second paired viewer.
      const reply = replyBody(draft.delivered());
      const entry = askEntry(s.askerPage, ask.operationId);
      await expect(entry.getByTestId('ask-reply')).toHaveText(reply);
      await expect(entry.locator('[data-turn-role="agent"] .tmt-chat-bubble-meta')).toContainText(
        s.recipient.name,
      );
      const second: Page = await openPage(s.door, s.viewer, s.page);
      await openChat(second);
      const mirrored = askEntry(second, ask.operationId);
      await expect(mirrored.getByTestId('ask-reply')).toHaveText(reply);
      await expect(
        mirrored.locator('[data-turn-role="agent"] .tmt-chat-bubble-meta'),
      ).toContainText(s.recipient.name);
      // agents.list has presence only in v1: no delivery state is shown.
      await expect(
        s.askerPage.locator('[data-testid=ask-agent-option][data-delivery=unavailable]'),
      ).toHaveCount(0);
    });
  });

  test(`browser reload restores the ask from its own stream with the same operation ID and no second wake`, async () => {
    await withWorld(async (world) => {
      const s = await scenario(world, { gated: true });
      const draft = await composeChat(s.askerPage, s.recipient, 'Hold the reply');
      const ask = await sendChat(s.askerPage, draft);
      await until(() => s.recipient.received().length === 1, 'recipient received the ask');
      const requestId = s.recipient.received()[0].requestId as string;
      await s.askerPage.reload();
      await openChat(s.askerPage);
      await expect(askEntry(s.askerPage, ask.operationId)).toHaveAttribute(
        'data-ledger-state',
        'accepted',
      );
      // Releasing the gate lets the real reply flow; still one wake, one dispatch.
      fs.writeFileSync(`${s.recipient.gate}/${requestId}.release`, '');
      await expect(askEntry(s.askerPage, ask.operationId).getByTestId('ask-reply')).toHaveText(
        replyBody(draft.delivered()),
      );
      expect(s.recipient.received()).toHaveLength(1);
      expect(dispatches(world)).toHaveLength(1);
    });
  });

  for (const width of [1440, 390])
    for (const surface of ['Chat', 'annotation'] as const) {
      test(`automatic reconnect retains the mounted ${surface} draft and caret at ${width} without resending`, async ({
        browserName,
      }, testInfo) => {
        expect(browserName).toBe('chromium');
        await withWorld(async (world) => {
          const s = await scenario(world, { holdDirectory: true });
          const initial = await composeChat(
            s.askerPage,
            s.recipient,
            'One original Ask before recovery',
          );
          const ask = await sendChat(s.askerPage, initial);
          const entry = askEntry(s.askerPage, ask.operationId);
          await until(() => s.recipient.received().length === 1, 'one original recipient wake');
          await expect(entry.getByTestId('ask-reply')).toHaveText(replyBody(initial.delivered()));
          await s.askerPage.setViewportSize({ width, height: 900 });
          if (surface === 'annotation') {
            await s.askerPage
              .locator('.tmt-side-panel[aria-label="Page panel"]')
              .getByRole('button', { name: 'Close (Esc)', exact: true })
              .click();
            await selectInRenderer(s.askerPage, '#quote');
            await s.askerPage.getByTestId('selection-ask').click();
            await annotationInput(
              s.askerPage.getByRole('dialog', { name: 'Annotate selection' }),
              s.recipient.name,
            );
          }
          const container =
            surface === 'Chat'
              ? s.askerPage.getByTestId('chat-panel')
              : s.askerPage.getByRole('dialog', { name: 'Annotate selection' });
          const input = container.getByRole('combobox', { name: 'Message', exact: true });
          const action = container.getByRole('button', {
            name: /^(?:Send(?: · to .+)?|Comment)$/,
            exact: true,
          });
          await s.door.remote.kill();
          // The page keeps trying on its own: the chip says so and nothing asks for a click.
          await expect(s.askerPage.locator('.status')).toHaveText(/Reconnecting…/, {
            timeout: 60_000,
          });
          await expect(
            s.askerPage.getByRole('button', { name: 'Reconnect', exact: true }),
          ).toHaveCount(0);
          // Reconnecting is silent in the open drawer too; only an ended connection speaks there.
          await expect(s.askerPage.locator('.drawer-recovery')).toHaveCount(0);
          const draft = `Keep this draft typed while disconnected. @${s.recipient.name}`;
          await input.fill(draft);
          await input.evaluate((node) => {
            const first = node.ownerDocument
              .createTreeWalker(node, NodeFilter.SHOW_TEXT)
              .nextNode()!;
            const range = node.ownerDocument.createRange();
            range.setStart(first, 5);
            range.collapse(true);
            const selection = node.ownerDocument.getSelection()!;
            selection.removeAllRanges();
            selection.addRange(range);
          });
          const selection = () =>
            input.evaluate((node) => {
              const value = getSelection()!;
              return {
                anchor: value.anchorOffset,
                focus: value.focusOffset,
                inside: node.contains(value.anchorNode) && node.contains(value.focusNode),
              };
            });
          const before = await selection();
          expect(before).toEqual({ anchor: 5, focus: 5, inside: true });
          await input.evaluate((node) => {
            Object.assign(window, { recoveryDraftNode: node });
          });
          await expect(action).toBeDisabled();
          if (surface === 'Chat') {
            await s.askerPage.evaluate(
              (theme) => {
                document.documentElement.dataset.theme = theme;
              },
              width === 1440 ? 'light' : 'dark',
            );
            await s.askerPage.screenshot({
              path: testInfo.outputPath(`drawer-disconnected-${width}.png`),
            });
          }
          if (surface === 'annotation')
            await expect(
              container.getByRole('button', {
                name: /^(?:Send(?: · to .+)?|Comment)$/,
                exact: true,
              }),
            ).toBeDisabled();
          // Door still down: the owner keeps retrying behind the draft, with no card in the way.
          await expect(
            s.askerPage.getByRole('heading', { name: 'Connection lost', exact: true }),
          ).toHaveCount(0);
          await input.focus();
          await expect.poll(selection).toEqual(before);
          await expect(input).toHaveText(draft);
          expect(s.recipient.received()).toHaveLength(1);
          expect(dispatches(world)).toHaveLength(1);
          await expect(entry).toHaveAttribute('data-ledger-state', 'accepted');
          let registrations = 0;
          const navigations: string[] = [];
          const registered = (response: Response) => {
            if (
              new URL(response.url()).pathname.endsWith('/api/devices/register') &&
              response.request().method() === 'POST' &&
              response.status() === 200
            )
              registrations++;
          };
          s.askerPage.on('response', registered);
          s.askerPage.on('framenavigated', (frame) => {
            if (frame === s.askerPage.mainFrame()) navigations.push(frame.url());
          });
          await s.askerPage.evaluate(() => {
            Object.assign(window, { __holdFreshDirectory: true });
          });
          await restartRemote(world, s.door);
          // The owner's next attempt admits the replacement without a click or a reload.
          await expect(s.askerPage.locator('.status.live .status-label')).toHaveText('Live', {
            timeout: 90_000,
          });
          await expect(
            s.askerPage.frameLocator('iframe').getByRole('heading', { name: 'Ask acceptance' }),
          ).toBeVisible();
          await expect.poll(() => registrations).toBe(1);
          if (surface === 'Chat') {
            await expect(s.askerPage.locator('.drawer-recovery')).toHaveCount(0);
            await s.askerPage.screenshot({
              path: testInfo.outputPath(`drawer-reconnected-${width}.png`),
            });
          }
          if (surface === 'Chat') await openChat(s.askerPage);
          await input.focus();
          await expect.poll(selection).toEqual(before);
          expect(
            await input.evaluate(
              (node) =>
                node === (window as unknown as { recoveryDraftNode: Element }).recoveryDraftNode,
            ),
          ).toBe(true);
          await expect(input).toHaveText(draft);
          // The fresh directory read is parked: nothing can be asked yet (#2066).
          await expect
            .poll(() =>
              s.askerPage.evaluate(
                () => !!(window as unknown as { __directoryHeld?: boolean }).__directoryHeld,
              ),
            )
            .toBe(true);
          // The line's control leads it; the state follows (#7089). The typed @name is not an
          // agent until the directory answers, so the control reads Comment only.
          await expect(container.locator('.annotation-hint[role="status"]')).toHaveText(
            'Comment only · Checking for agents…',
          );
          await expect(action).toBeDisabled();
          for (const theme of ['light', 'dark']) {
            await s.askerPage.evaluate(
              (theme) => (document.documentElement.dataset.theme = theme),
              theme,
            );
            await s.askerPage.screenshot({
              path: testInfo.outputPath(`loading-${surface}-${width}-${theme}.png`),
            });
          }
          await s.askerPage.evaluate(() => delete document.documentElement.dataset.theme);
          await input.press('Enter');
          await expect(container.getByRole('alert')).toHaveText(
            `✕ ${text.messageNotSentAdmission} (ref S6)`,
          );
          // Capture the refusal in its real pane/thread context, including Send.
          for (const theme of ['light', 'dark']) {
            await s.askerPage.evaluate(
              (theme) => (document.documentElement.dataset.theme = theme),
              theme,
            );
            const notice = container.getByRole('alert');
            await expect(notice).toBeInViewport();
            await expect(action).toBeInViewport();
            const fieldBox = await input.boundingBox();
            const noticeBox = await notice.boundingBox();
            expect(fieldBox).not.toBeNull();
            expect(noticeBox).not.toBeNull();
            // The notice fills the composer's reserved slot above the field (#5911), its words
            // aligned with the field's text: 12px in.
            expect(Math.abs(noticeBox!.x - (fieldBox!.x + 12))).toBeLessThanOrEqual(1);
            expect(fieldBox!.y - (noticeBox!.y + noticeBox!.height)).toBeGreaterThanOrEqual(0);
            expect(fieldBox!.y - (noticeBox!.y + noticeBox!.height)).toBeLessThanOrEqual(16);
            await s.askerPage.screenshot({
              path: testInfo.outputPath(`send-refusal-${surface}-${width}-${theme}.png`),
            });
          }
          await s.askerPage.evaluate(() => delete document.documentElement.dataset.theme);
          expect(s.recipient.received()).toHaveLength(1);
          expect(dispatches(world)).toHaveLength(1);
          await expect(input).toHaveText(draft);
          // Every parked read is released, and later ones are no longer parked.
          await s.askerPage.evaluate(() => {
            const held = window as unknown as {
              __holdFreshDirectory?: boolean;
              __heldDirectoryReads?: (() => void)[];
            };
            held.__holdFreshDirectory = false;
            for (const release of held.__heldDirectoryReads ?? []) release();
            held.__heldDirectoryReads = [];
          });
          await expect(action).toBeEnabled();
          await expect(container.locator('.annotation-hint[role="status"]')).toHaveText(
            `Send to ${s.recipient.name} · Enter to send`,
          );
          await expect(entry).toHaveAttribute('data-ledger-state', 'accepted');
          await expect(entry.getByTestId('ask-reply')).toHaveText(replyBody(initial.delivered()));
          expect(navigations).toEqual([]);
          expect(s.recipient.received()).toHaveLength(1);
          expect(dispatches(world)).toHaveLength(1);
          // Directory recovery does not erase the refused Send; the deliberate edit does.
          await expect(container.getByRole('alert')).toHaveText(
            `✕ ${text.messageNotSentAdmission} (ref S6)`,
          );
          await input.press('X');
          await expect(container.getByRole('alert')).toHaveCount(0);
          const edited = draft.slice(0, 5) + 'X' + draft.slice(5);
          await expect(input).toHaveText(edited);
          await s.askerPage.screenshot({
            path: testInfo.outputPath(`reconnected-${surface}-${width}.png`),
            fullPage: true,
          });
          let finalInput = input;
          let finalAction = action;
          if (surface === 'annotation') {
            const post = container.getByRole('button', {
              name: /^(?:Send(?: · to .+)?|Comment)$/,
              exact: true,
            });
            await expect(post).toBeEnabled();
            const plain = edited.replace(` @${s.recipient.name}`, '');
            await input.fill(plain);
            await post.click();
            const discussion = discussionThread(s.askerPage);
            await expect(discussion).toHaveAttribute('data-layout', 'discussion');
            await expect(discussion.getByTestId('comment-entry')).toHaveCount(1);
            await expect(discussion.getByText(plain, { exact: true })).toBeVisible();
            await expect(container).toHaveCount(0);
            finalInput = discussion.getByRole('combobox', { name: 'Message', exact: true });
            finalAction = discussion.getByRole('button', {
              name: /^(?:Send(?: · to .+)?|Comment)$/,
              exact: true,
            });
            await expect(finalInput).toHaveText('');
            expect(s.recipient.received()).toHaveLength(1);
            expect(dispatches(world)).toHaveLength(1);
            await finalInput.fill(`@${s.recipient.name} One new explicit Ask after recovery.`);
          }
          await finalAction.click();
          await until(() => s.recipient.received().length === 2, 'one new explicit recipient wake');
          expect(s.recipient.received()).toHaveLength(2);
          expect(dispatches(world)).toHaveLength(2);
          const received = s.recipient.received()[1];
          expect(String(received.message)).toContain(
            surface === 'Chat' ? edited : 'One new explicit Ask after recovery.',
          );
          await expect(finalInput).toHaveText('');
          s.askerPage.off('response', registered);
        });
      });
    }

  test(`remote restart after the core accepted recovers via operation.show with no second wake`, async () => {
    await withWorld(async (world) => {
      const s = await scenario(world);
      const draft = await composeChat(s.askerPage, s.recipient, 'Survive a restart');
      world.armNextBarrier('after');
      // #5815 keeps the pending echo until the held send settles; it is not an admitted row.
      const panel = s.askerPage.getByTestId('chat-panel');
      await panel.getByRole('combobox', { name: 'Message' }).press('Enter');
      const parked = await world.barrierEntered();
      expect(typeof parked.operationId).toBe('string');
      const ask = { ...draft, operationId: parked.operationId as string };
      await expect(panel.getByTestId('comment-echo')).toHaveCount(1);
      await expect(askEntry(s.askerPage, ask.operationId)).toHaveCount(0);
      // The real core has accepted; Remote dies before it can answer the browser.
      const recover = restartRecovery(s.askerPage);
      await s.door.remote.kill();
      world.releaseBarrier();
      await restartRemote(world, s.door);
      // The mounted owner can replace a verified ended Session automatically.
      // Recovery observes the original operation ID read-only, never a resend.
      await recover();
      await expect(askEntry(s.askerPage, ask.operationId)).toHaveAttribute(
        'data-ledger-state',
        'accepted',
        { timeout: 60_000 },
      );
      await until(() => s.recipient.received().length === 1, 'recipient received the ask');
      expect(s.recipient.received()).toHaveLength(1);
      expect(dispatches(world)).toHaveLength(1);
    });
  });

  test(`remote restart before dispatch stays uncertain with no new dispatch; abandon records MAY_HAVE_BEEN_DELIVERED`, async () => {
    await withWorld(async (world) => {
      const s = await scenario(world);
      const draft = await composeChat(s.askerPage, s.recipient, 'Never reaches the core');
      world.armNextBarrier('before');
      // #5815 keeps the pending echo until the held send settles; it is not an admitted row.
      const panel = s.askerPage.getByTestId('chat-panel');
      await panel.getByRole('combobox', { name: 'Message' }).press('Enter');
      const parked = await world.barrierEntered();
      expect(typeof parked.operationId).toBe('string');
      const ask = { ...draft, operationId: parked.operationId as string };
      await expect(panel.getByTestId('comment-echo')).toHaveCount(1);
      await expect(askEntry(s.askerPage, ask.operationId)).toHaveCount(0);
      // Remote dies and its parked core launch is killed before the core acts, so
      // nothing is dispatched (releasing it would let the dispatch run).
      const recover = restartRecovery(s.askerPage);
      await s.door.remote.kill();
      process.kill(parked.pid as number, 'SIGKILL');
      await restartRemote(world, s.door);
      // Recovery preserves the original uncertain state and offers to ask the same operation again
      // or to abandon it, and does neither by itself; no recipient effect or second core launch is allowed.
      expect(s.recipient.received()).toHaveLength(0);
      // The harness records the parked launch before core runs; it has no effect.
      expect(dispatches(world)).toHaveLength(1);
      await recover();
      await expect(askState(s.askerPage, ask.operationId)).toHaveAttribute(
        'data-state',
        'uncertain',
        { timeout: 60_000 },
      );
      await expect(
        askEntry(s.askerPage, ask.operationId).getByRole('button', { name: 'Retry', exact: true }),
      ).toBeEnabled();
      await expect(s.askerPage.getByRole('button', { name: 'Check again' })).toHaveCount(0);
      await expect(askState(s.askerPage, ask.operationId)).toHaveAttribute(
        'data-state',
        'uncertain',
      );
      await expect(
        askEntry(s.askerPage, ask.operationId).getByRole('button', {
          name: /^(?:Send(?: · to .+)?|Comment)$/,
          exact: true,
        }),
      ).toHaveCount(0);
      await expect(
        s.askerPage
          .getByTestId('chat-panel')
          .getByRole('combobox', { name: 'Message', exact: true }),
      ).toHaveText('');
      await expect(
        s.askerPage
          .getByTestId('chat-panel')
          .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true }),
      ).toBeDisabled();
      await s.askerPage.getByRole('button', { name: 'Abandon tracking' }).click();
      await expect(askState(s.askerPage, ask.operationId)).toHaveAttribute(
        'data-state',
        'abandoned',
      );
      // No effect: the recipient never received anything.
      expect(s.recipient.received()).toHaveLength(0);
      expect(dispatches(world)).toHaveLength(1);
    });
  });

  test(`colab restart keeps the ask and delivers the reply from the own stream once`, async () => {
    await withWorld(async (world) => {
      const s = await scenario(world, { gated: true });
      const draft = await composeChat(s.askerPage, s.recipient, 'Reply after a restart');
      const ask = await sendChat(s.askerPage, draft);
      await until(() => s.recipient.received().length === 1, 'recipient received the ask');
      const requestId = s.recipient.received()[0].requestId as string;
      await restartColab(world, s.door);
      fs.writeFileSync(`${s.recipient.gate}/${requestId}.release`, '');
      // The open page loses its sync tunnel with Colab; reopening it resumes the
      // observer for the unresolved ask, which publishes the reply from Remote.
      await s.askerPage.reload();
      await openChat(s.askerPage);
      const reply = askEntry(s.askerPage, ask.operationId).getByTestId('ask-reply');
      await expect(reply).toHaveText(replyBody(draft.delivered()), { timeout: 30_000 });
      await expect(askEntry(s.askerPage, ask.operationId).getByTestId('ask-reply')).toHaveCount(1);
      expect(s.recipient.received()).toHaveLength(1);
    });
  });

  test(`revoking the asker device refuses a later send and creates no recipient work`, async () => {
    await withWorld(async (world) => {
      const s = await scenario(world);
      // Positive control: the same device can send before it is revoked.
      const draft = await composeChat(s.askerPage, s.recipient, 'Before revoke');
      const first = await sendChat(s.askerPage, draft);
      await expect(askEntry(s.askerPage, first.operationId)).toHaveAttribute(
        'data-ledger-state',
        'accepted',
      );
      await until(() => s.recipient.received().length === 1, 'recipient received the ask');
      revokeMachine(world, s.asker);
      const before = dispatches(world).length;
      await s.askerPage.reload();
      await expect(s.askerPage.getByTestId('ask-send')).toHaveCount(0);
      expect(dispatches(world)).toHaveLength(before);
      expect(s.recipient.received()).toHaveLength(1);
    });
  });

  test.fixme(`a held grant shows held until local approval, then accepted (waits for a Remote-provided hold fixture; held is covered by unit tests)`, async () => {
    // Needs a way to give the paired device mode "hold": Remote's own tests
    // seed it directly in Remote storage while serve is stopped (a test-only
    // step this suite has not adopted). Then: Send shows held, the recipient
    // has no row, `tmt-remote approve <operationId> --json` confirms the frozen
    // message, and the ask becomes accepted with exactly one received row.
  });

  // Both surfaces wait out the same sixty seconds, each on its own page with its own agent, so
  // neither's send, write or reply can wake the other's reads.
  test('a reply stays prompt during the active observation window: Chat after idle, and an annotation after a write', async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const asker = await pairBrowser(world, askerName, { talk: true });
      const open = async (name: string, title: string) => {
        const recipient = await world.startAgent(name, { gated: true });
        const created = createPage(world, title, PAGE_HTML);
        const page = await openPage(door, asker, created);
        const reads: number[] = [];
        page.on('response', (response) => {
          const request = response.request();
          if (request.method() !== 'POST' || !request.url().endsWith('/append')) return;
          try {
            if (request.postDataJSON().operation === 'result') reads.push(Date.now());
          } catch {
            // Unrelated or non-JSON traffic is not result evidence.
          }
        });
        return { recipient, created, page, reads };
      };
      type Asked = Awaited<ReturnType<typeof open>>;
      const accepted = async ({ recipient, page }: Asked) => {
        await until(() => recipient.received().length === 1, 'one original delivery');
        await expect(page.getByTestId('ask-entry')).toHaveAttribute(
          'data-ledger-state',
          'accepted',
        );
      };
      // A sixty-second pending result reached the old thirty-second step.
      // Use actual completed read traffic, not a sleep or a forged result.
      const waited = ({ reads }: Asked) =>
        expect
          .poll(() => (reads.at(-1) ?? 0) - (reads[0] ?? 0), { timeout: 75000 })
          .toBeGreaterThanOrEqual(60000);
      const prompt = async ({ recipient, page }: Asked) => {
        const received = recipient.received()[0];
        const requestId = received.requestId as string;
        fs.writeFileSync(`${recipient.gate}/${requestId}.release`, '');
        await until(
          () =>
            recipient.rows().some((row) => row.event === 'replied' && row.requestId === requestId),
          'durable original Core reply',
        );
        // Three seconds between reads, plus normal native publication/decoding.
        await expect(page.getByTestId('ask-reply')).toHaveText(
          replyBody(received.message as string),
          { timeout: 5000 },
        );
        await expect(page.getByTestId('ask-reply')).toHaveCount(1);
        expect(recipient.received()).toHaveLength(1);
        expect(recipient.rows().filter((row) => row.event === 'replied')).toHaveLength(1);
      };

      const chat = await open('chat-recipient', 'Ask from Chat');
      const draft = await composeChat(chat.page, chat.recipient, 'Reply while I wait');
      await sendChat(chat.page, draft);
      await accepted(chat);

      const annotation = await open('annotation-recipient', 'Ask from an annotation');
      await (await selectionAction(annotation.page)).click();
      await annotation.page.frameLocator('iframe').locator('#quote').click();
      const input = await annotationInput(
        annotation.page.getByRole('dialog', { name: 'Annotate selection' }),
        annotation.recipient.name,
      );
      await input.fill(`@${annotation.recipient.name} Reply to this annotation`);
      await annotation.page
        .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
        .click();
      await accepted(annotation);

      await waited(chat);
      await prompt(chat);

      await waited(annotation);
      run(
        world,
        world.binaries.colab,
        patchArgs(world, annotation.created.pageId, ['--file', '-', '--json']),
        '<h1>Updated page</h1><p id="quote">Updated passage for the agent.</p>',
      );
      await expect(annotation.page.frameLocator('iframe').locator('#quote')).toHaveText(
        'Updated passage for the agent.',
      );
      await prompt(annotation);

      expect(dispatches(world)).toHaveLength(2);
    });
  });
});
