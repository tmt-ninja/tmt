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
    await expect(page.getByRole('heading', { name: 'Preview stopped', exact: true })).toHaveCount(
      0,
    );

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
    const epoch = () => (colab(['show', pageId]) as { page: { epoch: string } }).page.epoch;
    const before = BigInt(epoch());

    colab(['share', 'mode', pageId, 'link', '--yes']);
    const link = colab(['share', 'link', 'add', pageId, '--yes']);
    colab(['share', 'link', 'remove', pageId, link.linkId as string, '--yes']);
    expect(BigInt(epoch())).toBeGreaterThan(before);

    colab(['block', 'insert', pageId, '--type', 'paragraph', '--text', 'After']);
    await renders(live, 'After');
    await renders(await open(), 'After');
  });
});

// PROBE #8186, never merged: which WebSockets a page opens while other pages are created.
for (let round = 0; round < 40; round++)
  test(`probe 8186 round ${round}`, async () => {
    test.setTimeout(60_000);
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const browser = await pairBrowser(world, 'other-pages-owner');
      const colab = (args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as Record<
          string,
          unknown
        >;
      const create = (title: string) =>
        colab(['page', 'create', '--structured', '--title', title, '--no-open']);
      const created = create('Open page');
      const pageId = created.pageId as string;
      const page = await browser.context.newPage();
      const start = performance.now();
      const now = () => Math.round(performance.now() - start);
      const sockets: {
        opened: number;
        page?: string;
        subscribed?: number;
        closed?: number;
        errors: string[];
        received: string[];
      }[] = [];
      const marks: Record<string, number> = {};
      page.on('websocket', (socket) => {
        if (!new URL(socket.url()).pathname.endsWith('/sync')) return;
        const entry: (typeof sockets)[number] = { opened: now(), errors: [], received: [] };
        sockets.push(entry);
        socket.on('framesent', ({ payload }) => {
          if (typeof payload !== 'string') return;
          const frame = JSON.parse(payload) as { type: string; page: string };
          if (frame.type === 'hello') entry.page = frame.page === pageId ? 'this' : 'other';
          if (frame.type === 'subscribe') entry.subscribed = now();
        });
        socket.on('framereceived', ({ payload }) => {
          if (typeof payload !== 'string') return;
          const frame = JSON.parse(payload) as { type: string; code?: string };
          if (frame.type === 'error') entry.errors.push(`${frame.code} at ${now()}`);
          else if (entry.received.length < 12) entry.received.push(`${frame.type}@${now()}`);
        });
        socket.on('close', () => (entry.closed = now()));
      });
      await page.goto(new URL(created.path as string, `${door.address}/`).href);
      marks.loaded = now();
      const blocks = page.locator('.structured-page-stage [data-block-id]');
      const edit = async (text: string) => {
        const shown = blocks.filter({ hasText: text }).waitFor({ timeout: 30_000 });
        colab(['block', 'insert', pageId, '--type', 'paragraph', '--text', text]);
        await shown;
        marks[text] = now();
      };
      await edit('First');
      const opened = sockets.length;
      for (let index = 0; index < 5; index++) {
        create(`Other page ${index}`);
        await edit(`Edit ${index}`);
      }
      console.log(
        `probe-8186 ${JSON.stringify({ round, opened, total: sockets.length, subscribed: sockets.filter((entry) => entry.subscribed !== undefined).length, marks, sockets })}`,
      );
    });
  });
