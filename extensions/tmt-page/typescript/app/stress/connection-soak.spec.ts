import { text } from '../src/strings.js';
import { createHash } from 'node:crypto';
import {
  expect,
  test,
  type BrowserContext,
  type Page,
  type WebSocketRoute,
} from '@playwright/test';
import {
  pairBrowser,
  restartColab,
  restartRemote,
  startDoor,
  type Door,
  type PairedBrowser,
} from '../acceptance/harness/browser.js';
import {
  patchArgs,
  annotationInput,
  askEntry,
  pairedMachine,
  revokeMachine,
  composeChat,
  composerText,
  createPage,
  freePort,
  openChat,
  openPage,
  run,
  sendChat,
  type CreatedPage,
} from '../acceptance/harness/ask.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';
import type { AcceptanceWorld, Agent } from '../acceptance/harness/world.js';

test.afterEach(disposeActiveWorlds);

interface OpenOwner {
  world: AcceptanceWorld;
  door: Door;
  browser: PairedBrowser;
  agent: Agent;
  created: CreatedPage;
  page: Page;
  navigations: string[];
  sockets: Set<object>;
  openedSockets(): number;
}

async function owner(
  world: AcceptanceWorld,
  configure?: (context: BrowserContext) => Promise<void>,
): Promise<OpenOwner> {
  const door = await startDoor(world, await freePort());
  const agent = await world.startAgent('soak-agent');
  const browser = await pairBrowser(world, 'soak-owner', { talk: true });
  await configure?.(browser.context);
  const sockets = new Set<object>();
  let opened = 0;
  // Observe from page creation, before any SDK or mounted sync transport can attach.
  browser.context.on('page', (next) => {
    next.on('websocket', (socket) => {
      opened++;
      sockets.add(socket);
      socket.once('close', () => sockets.delete(socket));
    });
  });
  const created = createPage(world, 'Connection soak', '<h1 id="source">Before</h1>', agent.pane);
  const page = await openPage(door, browser, created);
  await expect(page.frameLocator('iframe').locator('#source')).toHaveText('Before');
  const navigations: string[] = [];
  page.on('framenavigated', (frame) => {
    if (frame === page.mainFrame()) navigations.push(frame.url());
  });
  return {
    world,
    door,
    agent,
    browser,
    created,
    page,
    navigations,
    sockets,
    openedSockets: () => opened,
  };
}

/** A new source and reply must cross the recovered connection, not a retained screenshot. */
async function readSendReceive(s: OpenOwner, label: string) {
  const receivedBefore = s.agent.received().length;
  const dispatches = () =>
    s.world.coreCalls().filter((call) => call.operation === 'dispatch.create');
  const dispatchesBefore = dispatches().length;
  const source = `After ${label}`;
  run(
    s.world,
    s.world.binaries.colab,
    patchArgs(s.world, s.created.pageId, ['--file', '-', '--json']),
    `<h1 id="source">${source}</h1>`,
  );
  await expect(s.page.frameLocator('iframe').locator('#source')).toHaveText(source, {
    timeout: 60_000,
  });
  await expect(s.page.locator('.status.live .status-label')).toHaveText('Live');
  const question = `Reply after ${label}.`;
  const composed = await composeChat(s.page, s.agent, question);
  // Enter is not an auto-waiting button click: readiness must precede it.
  await expect(
    s.page
      .getByTestId('chat-panel')
      .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true }),
  ).toBeEnabled();
  const ask = await sendChat(s.page, composed);
  await expect.poll(() => s.agent.received().length, { timeout: 60_000 }).toBe(receivedBefore + 1);
  const message = composed.delivered();
  expect(message.startsWith(`[remote: ${s.browser.name}]\n`)).toBe(true);
  expect(message).toContain(question);
  // The link names the page by the work number the CLI reported for it (#7677).
  expect(s.created.workNumber).toMatch(/^W-[1-9][0-9]*$/);
  expect(message).toContain(`\nLink: ${s.door.origin}/page/${s.created.workNumber}\n`);
  const reply = `ask-reply:${createHash('sha256').update(message).digest('hex').slice(0, 16)}`;
  const entry = askEntry(s.page, ask.operationId);
  await expect(entry.getByTestId('ask-reply')).toHaveText(reply, { timeout: 60_000 });
  await expect(entry.locator('[data-turn-role="agent"] .tmt-chat-bubble-meta')).toContainText(
    s.agent.name,
  );
  expect(s.agent.received()).toHaveLength(receivedBefore + 1);
  expect(new Set(s.agent.received().map((row) => row.requestId)).size).toBe(receivedBefore + 1);
  expect(dispatches()).toHaveLength(dispatchesBefore + 1);
  expect(s.navigations).toEqual([]);
}

const triggers: Array<{ name: string; apply(s: OpenOwner): Promise<void> }> = [
  {
    name: 'in-place source write',
    async apply(s) {
      run(
        s.world,
        s.world.binaries.colab,
        patchArgs(s.world, s.created.pageId, ['--file', '-', '--json']),
        '<h1 id="source">Trigger write</h1>',
      );
      await expect(s.page.frameLocator('iframe').locator('#source')).toHaveText('Trigger write');
    },
  },
  {
    name: 'Colab restart',
    async apply(s) {
      await restartColab(s.world, s.door, async () => {
        // Do not mistake the old Live status for the replacement's catch-up.
        await expect(s.page.locator('.status')).toContainText('Reconnecting…', {
          timeout: 30_000,
        });
      });
      // Mounted stdout proves process readiness, not the browser's verified fold.
      await expect(s.page.locator('.status.live .status-label')).toHaveText('Live', {
        timeout: 60_000,
      });
    },
  },
  {
    name: 'Remote restart',
    async apply(s) {
      await s.door.remote.kill();
      await expect(s.page.locator('.status')).toContainText('Reconnecting…', { timeout: 30_000 });
      await restartRemote(s.world, s.door);
    },
  },
  {
    name: 'page epoch advance',
    async apply(s) {
      const colab = (args: string[]) =>
        JSON.parse(run(s.world, s.world.binaries.colab, [...args, '--json'])) as Record<
          string,
          unknown
        >;
      colab(['share', 'mode', s.created.pageId, 'link', '--yes']);
      const link = colab(['share', 'link', 'add', s.created.pageId, '--yes']);
      expect(typeof link.linkId).toBe('string');
      colab(['share', 'link', 'remove', s.created.pageId, link.linkId as string, '--yes']);
    },
  },
  {
    name: 'grant revision change',
    async apply(s) {
      const change = (enabled: string) => {
        const machine = pairedMachine(s.world, s.browser);
        run(s.world, s.world.binaries.remote, [
          'members',
          'sending',
          machine.memberId,
          enabled,
          '--member-revision',
          String(machine.memberRevision),
          '--json',
        ]);
        return pairedMachine(s.world, s.browser);
      };
      const off = change('off');
      expect(off.sendingScope).toBe(false);
      const on = change('on');
      expect(on.sendingScope).toBe(true);
      expect(on.revision).toBeGreaterThan(off.revision);
    },
  },
];

for (const trigger of triggers) {
  test(`connection soak: ${trigger.name} preserves reads, one Send and its reply without reload`, async () => {
    test.setTimeout(240_000);
    await withWorld(async (world) => {
      let holdCatchup = false;
      const held: Array<() => void> = [];
      const s = await owner(
        world,
        trigger.name === 'Colab restart'
          ? async (context) => {
              // Delay real replacement frames, never fabricate readiness or payloads.
              await context.routeWebSocket(/\/sync(?:\?|$)/, (page) => {
                const server = page.connectToServer();
                const replacement = holdCatchup;
                page.onMessage((message) => server.send(message));
                server.onMessage((message) => {
                  if (replacement && holdCatchup) held.push(() => page.send(message));
                  else page.send(message);
                });
              });
            }
          : undefined,
      );
      await readSendReceive(s, 'positive control');
      const old = s.door.colab;
      holdCatchup = trigger.name === 'Colab restart';
      let finished = false;
      const applying = trigger.apply(s).finally(() => {
        finished = true;
      });
      // Teardown still owns a failed attempt; this observer does not consume its error.
      void applying.catch(() => {});
      if (holdCatchup) {
        await expect.poll(() => s.door.colab !== old).toBe(true);
        await expect.poll(() => held.length).toBeGreaterThan(0);
        expect(finished, 'process mounted must not complete browser recovery').toBe(false);
        await expect(s.page.locator('.status')).toContainText('Reconnecting…');
        holdCatchup = false;
        held.splice(0).forEach((send) => send());
      }
      await applying;
      await readSendReceive(s, trigger.name);
    });
  });
}

test('connection soak: same-tab owner fetches only updates missed during a disconnect', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const rounds: {
      page: string;
      cursors: unknown[];
      entries: number;
      done: boolean;
      subscribed: boolean;
      error?: string;
    }[] = [];
    const s = await owner(world, async (context) => {
      await context.addInitScript(() => {
        const target = window as Window & { closeColabSockets?: () => void };
        const sockets = new Set<WebSocket>();
        window.WebSocket = new Proxy(WebSocket, {
          construct: (original, args: ConstructorParameters<typeof WebSocket>) => {
            const socket = new original(...args);
            sockets.add(socket);
            socket.addEventListener('close', () => sockets.delete(socket), { once: true });
            return socket;
          },
        });
        target.closeColabSockets = () => {
          for (const socket of sockets)
            if (socket.readyState === WebSocket.OPEN) socket.close(1000);
        };
      });
      context.on('page', (page) => {
        page.on('websocket', (socket) => {
          let round: (typeof rounds)[number] | undefined;
          socket.on('framesent', ({ payload }) => {
            if (typeof payload !== 'string') return;
            const value = JSON.parse(payload);
            if (value.type === 'subscribe' && round) round.subscribed = true;
            if (value.type !== 'hello' || !Array.isArray(value.cursors)) return;
            round = {
              page: value.page,
              cursors: value.cursors,
              entries: 0,
              done: false,
              subscribed: false,
            };
            rounds.push(round);
          });
          socket.on('framereceived', ({ payload }) => {
            if (!round || typeof payload !== 'string') return;
            const value = JSON.parse(payload);
            if (value.type === 'error') round.error = value.code;
            if (value.type !== 'catchup') return;
            round.entries += value.streams.length;
            round.done = !value.more;
          });
        });
      });
    });
    const reads = () =>
      rounds.filter((round) => round.page === s.created.pageId && round.done && round.subscribed);
    await expect.poll(() => reads().length).toBe(1);
    const initial = reads()[0]!;
    expect(initial.cursors).toEqual([]);
    expect(initial.entries).toBeGreaterThan(0);

    for (const edit of [false, true]) {
      await s.browser.context.setOffline(true);
      await s.page.evaluate(() =>
        (window as Window & { closeColabSockets?: () => void }).closeColabSockets?.(),
      );
      await expect(s.page.locator('.status')).toContainText('Reconnecting…', { timeout: 30_000 });
      if (edit)
        run(
          world,
          world.binaries.colab,
          patchArgs(world, s.created.pageId, ['--file', '-', '--json']),
          '<h1 id="source">While offline</h1>',
        );
      await s.browser.context.setOffline(false);
      await expect(s.page.locator('.status.live .status-label')).toHaveText('Live', {
        timeout: 30_000,
      });
      await expect(s.page.frameLocator('iframe').locator('#source')).toHaveText(
        edit ? 'While offline' : 'Before',
      );
      await expect.poll(() => reads().length).toBe(edit ? 3 : 2);
      const resumed = reads().at(-1)!;
      expect(
        resumed.cursors.length,
        JSON.stringify(
          rounds.map(({ cursors, entries, subscribed, error }) => ({
            cursors: cursors.length,
            entries,
            subscribed,
            error,
          })),
        ),
      ).toBeGreaterThan(0);
      expect(resumed.entries).toBe(edit ? 1 : 0);
    }
    expect(s.navigations).toEqual([]);
    await s.page.reload();
    await expect(s.page.frameLocator('iframe').locator('#source')).toHaveText('While offline');
    await expect.poll(() => reads().length).toBe(4);
    expect(reads().at(-1)!.cursors).toEqual([]);
  });
});

// Remote's public detached-session grace is 60 seconds, with one-second maintenance.
const detachedGraceMs = 60_000;

for (const beyondGrace of [false, true]) {
  test(`connection soak: offline ${beyondGrace ? 'past detached grace' : 'and back online'} recovers without reload`, async () => {
    test.setTimeout(240_000);
    await withWorld(async (world) => {
      let offline = false;
      const routes = new Set<{ page: WebSocketRoute; server: WebSocketRoute }>();
      const s = await owner(world, async (context) => {
        // Chromium's offline emulation leaves established sockets open; cut the real passthrough too.
        await context.routeWebSocket(/.*/, (page) => {
          if (offline) {
            void page.close();
            return;
          }
          const server = page.connectToServer();
          routes.add({ page, server });
        });
      });
      await readSendReceive(s, 'online positive control');
      expect(s.openedSockets()).toBeGreaterThan(0);
      if (!beyondGrace) {
        // This transport-side close reports a real numeric CloseEvent to the page.
        const previous = s.openedSockets();
        const closing = [...routes];
        routes.clear();
        await Promise.all(closing.map(({ page }) => page.close({ code: 1012 })));
        await expect.poll(() => s.openedSockets()).toBeGreaterThan(previous);
        await readSendReceive(s, 'server close');
      }
      offline = true;
      await s.browser.context.setOffline(true);
      // As in page-save's lost-reply case, default close (1000) is transient, not an ended frame.
      await Promise.all([...routes].flatMap(({ page, server }) => [page.close(), server.close()]));
      routes.clear();
      await expect.poll(() => s.sockets.size, { timeout: 30_000 }).toBe(0);
      await expect(s.page.locator('.status')).toContainText('Reconnecting…', { timeout: 30_000 });
      if (beyondGrace) {
        // This elapsed-time wait is the property under test, after proven transport closure.
        await s.page.waitForTimeout(detachedGraceMs + 5_000);
        expect(s.sockets.size).toBe(0);
      }
      offline = false;
      await s.browser.context.setOffline(false);
      await readSendReceive(s, beyondGrace ? 'expired detached session' : 'offline recovery');
      expect(s.openedSockets()).toBeGreaterThan(1);
      if (!beyondGrace) {
        const diagnosticUrl = new URL('x/-/diagnostics', `${s.door.address}/`);
        const noCookie = await fetch(diagnosticUrl, {
          method: 'POST',
          headers: { origin: diagnosticUrl.origin, 'content-type': 'application/json' },
          body: '[]',
        });
        expect(noCookie.status).toBe(404);
        const wrongOrigin = await s.browser.context.request.post(diagnosticUrl.href, {
          headers: { origin: 'http://unrelated.invalid' },
          data: [],
        });
        expect(wrongOrigin.status()).toBe(403);
        const diagnostics = () =>
          JSON.parse(
            run(world, world.binaries.remote, ['diagnostics', '--since', '30m', '--json']),
          );
        await expect.poll(diagnostics, { timeout: 15_000 }).toMatchObject({
          sinceMs: 1_800_000,
          door: expect.arrayContaining([
            expect.objectContaining({ event: 'closed', reason: expect.any(String) }),
            expect.objectContaining({
              event: 'opened',
              authMs: expect.any(Number),
              upgradeMs: expect.any(Number),
            }),
          ]),
          tab: expect.arrayContaining([
            expect.objectContaining({ event: 'drop', category: 'close-event', code: 1012 }),
            expect.objectContaining({ event: 'drop', side: 'client', category: 'offline' }),
            ...['reconnect', 'auth', 'sync', 'first-paint', 'attachments-ready'].map((phase) =>
              expect.objectContaining({ event: 'phase', phase, elapsedMs: expect.any(Number) }),
            ),
          ]),
        });
      }
    });
  });
}

test('connection soak: explicit revoke ends access and cannot dispatch a retained draft', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const s = await owner(world);
    await readSendReceive(s, 'revoke positive control');
    const panel = s.page.getByTestId('chat-panel');
    const input = await annotationInput(panel);
    const draft = '@soak-agent Do not dispatch after revoke.';
    await input.fill(draft);
    const dispatches = () =>
      world.coreCalls().filter((call) => call.operation === 'dispatch.create');
    const before = dispatches().length;
    revokeMachine(world, s.browser);
    // One notice stands in the page's place (#9160): no box is left that could send, and it says that
    // the words are kept.
    const main = s.page.locator('.tmt-ui-shell-main');
    await expect(main).toContainText(text.failurePairingRemoved, { timeout: 90_000 });
    await expect(main).toContainText(text.blockDraftsKeptForOwner);
    await expect(s.page.getByRole('combobox', { name: 'Message' })).toHaveCount(0);
    await s.page.keyboard.press('Enter');
    expect(s.agent.received()).toHaveLength(1);
    expect(dispatches()).toHaveLength(before);
    expect(s.navigations).toEqual([]);

    // Pairing again is another device: the draft is back in its box, once, and still not sent.
    const again = await pairBrowser(world, 'soak-owner', { talk: true, reuse: s.browser });
    expect(again.clientId).not.toBe(s.browser.clientId);
    const page = await openPage(s.door, again, s.created);
    const kept = page
      .getByTestId('chat-panel')
      .getByRole('combobox', { name: 'Message', exact: true });
    await openChat(page);
    await expect.poll(() => composerText(kept), { timeout: 30_000 }).toBe(draft);
    await page.reload();
    await expect.poll(() => composerText(kept), { timeout: 30_000 }).toBe(draft);
    expect(s.agent.received()).toHaveLength(1);
    expect(dispatches()).toHaveLength(before);
  });
});
