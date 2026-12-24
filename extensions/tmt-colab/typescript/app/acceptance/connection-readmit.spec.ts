import { expect, test } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import {
  patchArgs,
  composeChat,
  createPage,
  freePort,
  openChat,
  openPage,
  run,
  sendChat,
} from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

// #2557 (#2559 C2): an epoch advance ends the owner's sync socket with STALE_EPOCH while the
// device is still paired and serve is running. The open page re-admits on its own: no reload,
// no stopped card, the page reads the next write and the composer still reaches the agent.
test('an open owner page survives an epoch advance: it stays live, reads and sends without a reload', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('readmit-agent');
    const browser = await pairBrowser(world, 'readmit-owner', { talk: true });
    const created = createPage(world, 'Epoch advance', '<h1 id="h">Before</h1>', agent.pane);
    const page = await openPage(door, browser, created);
    await expect(page.locator('.status.live .status-label')).toHaveText('Live');
    await openChat(page);

    const colab = (args: string[], input?: string) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input)) as Record<
        string,
        unknown
      >;
    // Adding then removing a share link advances the page epoch, which ends the live socket.
    colab(['share', 'mode', created.pageId, 'link', '--yes']);
    const link = colab(['share', 'link', 'add', created.pageId, '--yes']);
    colab(['share', 'link', 'remove', created.pageId, link.linkId as string, '--yes']);

    const navigations: string[] = [];
    page.on('framenavigated', (frame) => {
      if (frame === page.mainFrame()) navigations.push(frame.url());
    });
    // The stopped card may never become the final state, and the status returns to Live.
    await expect(page.locator('.status.live .status-label')).toHaveText('Live', {
      timeout: 60_000,
    });
    await expect(
      page.getByRole('heading', { name: /^(Preview stopped|Access ended)$/ }),
    ).toHaveCount(0);

    // It reads: a write after the advance reaches the open tab.
    colab(patchArgs(world, created.pageId, ['--file', '-']), '<h1 id="h">After</h1>');
    await expect(page.frameLocator('iframe').locator('#h')).toHaveText('After', {
      timeout: 60_000,
    });

    // It talks: the composer reaches the agent with the exact text.
    const composed = await composeChat(page, agent, 'Still connected?');
    await sendChat(page, composed);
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
      .toContain('Still connected?');
    expect(navigations).toEqual([]);
  });
});

// #8105: a new epoch rebuilds the whole page as one baseline, which for a page of blocks can be
// far over what one change may hold. The open tab takes it, and so does a tab opened afterwards.
test('a page of blocks over one update renders after its epoch advances', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'large-epoch-owner');
    const colab = (args: string[], input?: string) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input)) as Record<
        string,
        unknown
      >;
    const created = colab(['page', 'create', '--structured', '--title', 'Large', '--no-open']);
    const pageId = created.pageId as string;
    const label = (index: number) => `Block ${String(index).padStart(3, '0')}`;
    // 400 KiB of text, in batches that each fit one update.
    for (let batch = 0; batch < 4; batch++)
      colab(
        ['block', 'batch', pageId, '--file', '-'],
        JSON.stringify(
          Array.from({ length: 25 }, (_, index) => ({
            op: 'insert',
            type: 'paragraph',
            text: `${label(batch * 25 + index)} ${'lorem ipsum '.repeat(342)}`,
          })),
        ),
      );
    const href = new URL(created.path as string, `${door.address}/`).href;
    const open = async () => {
      const page = await browser.context.newPage();
      await page.goto(href);
      return page;
    };
    const renders = async (page: Awaited<ReturnType<typeof open>>, last: string) => {
      const blocks = page.locator('.structured-page-stage [data-block-id]');
      await expect(blocks.filter({ hasText: last })).toHaveCount(1, { timeout: 60_000 });
      await expect(blocks).toHaveCount(last === 'After' ? 101 : 100);
      await expect(blocks.first()).toContainText(label(0));
      await blocks.last().scrollIntoViewIfNeeded();
      await expect(blocks.last()).toContainText(last);
    };
    const live = await open();
    await renders(live, label(99));
    const show = () => colab(['show', pageId]) as { spaceId: string; page: { epoch: string } };
    const before = show();

    // #8544: hold the shared membership log as another tab can. After widening,
    // the new hello fills its eight credits before it can commit the first
    // membership frame and ACK it. Observe one socket, never a sum across tabs.
    const lock = 'colab-log:' + before.spaceId;
    const release = await live.evaluateHandle(
      (name) =>
        new Promise<() => void>((held) => {
          void navigator.locks.request(name, () => new Promise<void>((unlock) => held(unlock)));
        }),
      lock,
    );
    let full = false;
    live.on('websocket', (socket) => {
      if (!new URL(socket.url()).pathname.endsWith('/sync')) return;
      let frames = 0;
      let pending = false;
      socket.on('framesent', ({ payload }) => {
        if (typeof payload !== 'string') return;
        const frame = JSON.parse(payload) as { type: string; page: string };
        pending = frame.type === 'hello' && frame.page === pageId;
      });
      socket.on('framereceived', () => {
        if (pending && ++frames === 8) full = true;
      });
    });
    try {
      colab(['share', 'mode', pageId, 'link', '--yes']);
      await expect.poll(() => full).toBe(true);
      await expect
        .poll(() =>
          live.evaluate(
            async (name) =>
              (await navigator.locks.query()).pending?.some((request) => request.name === name),
            lock,
          ),
        )
        .toBe(true);
      const link = colab(['share', 'link', 'add', pageId, '--yes']);
      colab(['share', 'link', 'remove', pageId, link.linkId as string, '--yes']);
      // The page's next write brings its new epoch.
      colab(['block', 'insert', pageId, '--type', 'paragraph', '--text', 'After']);
      expect(BigInt(show().page.epoch)).toBeGreaterThan(BigInt(before.page.epoch));
    } finally {
      await release.evaluate((unlock) => unlock());
    }
    await renders(live, 'After');
    await renders(await open(), 'After');
  });
});

// #8178: an edit cites the last membership statement that concerns its own page, so an open page
// that has not heard of a page created since shows the edit on the connection it has. A change to
// the page's own settings still needs a reconnect, which is what every such edit cost before: the
// two medians in the log are that cost and the cost now.
test('an open page shows edits on the same connection while other pages are created', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'other-pages-owner');
    const colab = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as Record<string, unknown>;
    const create = (title: string) =>
      colab(['page', 'create', '--structured', '--title', title, '--no-open']);
    const created = create('Open page');
    const pageId = created.pageId as string;
    const page = await browser.context.newPage();
    // The page's own connection is the one that subscribes. Opening a page also reads the space
    // list, each time over a short connection of its own that may start after the first edit shows
    // (#8186).
    const connections = { subscribed: 0, closed: 0 };
    page.on('websocket', (socket) => {
      if (!new URL(socket.url()).pathname.endsWith('/sync')) return;
      let subscribed = false;
      socket.on('framesent', ({ payload }) => {
        if (subscribed || typeof payload !== 'string') return;
        if ((JSON.parse(payload) as { type: string }).type !== 'subscribe') return;
        subscribed = true;
        connections.subscribed++;
      });
      socket.on('close', () => {
        if (subscribed) connections.closed++;
      });
    });
    await page.goto(new URL(created.path as string, `${door.address}/`).href);
    const blocks = page.locator('.structured-page-stage [data-block-id]');
    const edit = async (text: string) => {
      const shown = blocks.filter({ hasText: text }).waitFor({ timeout: 60_000 });
      const start = performance.now();
      colab(['block', 'insert', pageId, '--type', 'paragraph', '--text', text]);
      await shown;
      return Math.round(performance.now() - start);
    };
    await edit('First');
    await expect.poll(() => connections).toEqual({ subscribed: 1, closed: 0 });
    const same: number[] = [];
    for (let index = 0; index < 5; index++) {
      create(`Other page ${index}`);
      same.push(await edit(`After other page ${index}`));
    }
    expect(connections).toEqual({ subscribed: 1, closed: 0 });
    const replaced: number[] = [];
    for (let index = 0; index < 5; index++) {
      colab(['share', 'history', pageId, index % 2 ? 'shared' : 'current', '--yes']);
      replaced.push(await edit(`After own change ${index}`));
    }
    // The same count sees a reconnect when there is one.
    expect(connections.subscribed).toBeGreaterThan(1);
    expect(connections.closed).toBeGreaterThan(0);
    const median = (values: number[]) => values.toSorted((a, b) => a - b)[2];
    console.log(
      `colab-edit-display ${JSON.stringify({ same, replaced, sameMedian: median(same), replacedMedian: median(replaced) })}`,
    );
  });
});
