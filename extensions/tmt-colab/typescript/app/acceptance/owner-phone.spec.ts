import net from 'node:net';
import { chromium, expect, test, type BrowserContext, type Page } from '@playwright/test';
import { freePort, run } from './harness/ask.js';
import { startDoor } from './harness/browser.js';
import { textEnd } from './harness/structured-page.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import { resolveNetworkColab, type AcceptanceWorld } from './harness/world.js';

/**
 * The owner's phone (#8762): pairing, Work and a page of blocks at 390 with touch, through the
 * `tailscale serve` stand-in. What the entry refuses belongs to `remote-owner.spec.ts`; this file
 * holds what the phone shows and what it leaves out.
 */
const NAME = 'desk.tail-example.ts.net';
const ORIGIN = `https://${NAME}`;

test.afterEach(disposeActiveWorlds);

const json = (world: AcceptanceWorld, binary: string, ...args: string[]) =>
  JSON.parse(run(world, binary, [...args, '--json'])) as Record<string, unknown>;

/** The network between the phone and the machine; `silent` drops what is sent and closes nothing. */
async function network(world: AcceptanceWorld, target: string) {
  const [host, port] = target.split(':') as [string, string];
  const sockets = new Set<net.Socket>();
  const state = { silent: false };
  const server = net.createServer((client) => {
    const machine = net.connect(Number(port), host);
    for (const [from, to] of [
      [client, machine],
      [machine, client],
    ] as const) {
      sockets.add(from);
      from.on('data', (data) => {
        if (!state.silent) to.write(data);
      });
      from.on('error', () => {});
      from.on('close', () => {
        sockets.delete(from);
        to.destroy();
      });
    }
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  const close = () => sockets.forEach((socket) => socket.destroy());
  world.onDispose(
    () =>
      new Promise<void>((resolve) => {
        server.close(() => resolve());
        close();
      }),
  );
  const address = `127.0.0.1:${(server.address() as net.AddressInfo).port}`;
  return {
    address,
    goSilent: () => void (state.silent = true),
    comeBack() {
      state.silent = false;
      close();
    },
  };
}

/** A machine that lists itself as `desk`, one page of blocks, and a phone that is not paired yet. */
async function phone(world: AcceptanceWorld) {
  const { colab, remote } = world.binaries;
  const backend = `127.0.0.1:${await freePort()}`;
  const fixture = world.spawn('serve-proxy', resolveNetworkColab().proxy, [NAME, backend]);
  const proxy = (await fixture.event((value) => typeof value.spki === 'string')) as {
    address: string;
    spki: string;
  };
  json(world, remote, 'settings', 'remote-name', 'desk');
  const entry = ['--listen', backend, '--public-origin', ORIGIN];
  entry.push('--tls', 'proxy', '--proxy-peers', '127.0.0.1/32');
  await startDoor(world, await freePort(), entry);
  const page = ['page', 'create', '--title', 'Trip', '--structured', '--no-open'];
  const made = json(world, colab, ...page) as { pageId: string; path: string };
  const insert = ['block', 'insert', made.pageId, '--type', 'paragraph', '--text', 'We leave.'];
  const block = (json(world, colab, ...insert) as { blockIds: string[] }).blockIds[0]!;
  const stored = () =>
    (json(world, colab, 'block', 'get', made.pageId, block) as { block: { base: string } }).block
      .base;
  const between = await network(world, proxy.address);
  const browser = await chromium.launch({
    args: [
      `--host-resolver-rules=MAP ${NAME}:443 ${between.address}, MAP * ~NOTFOUND`,
      `--ignore-certificate-errors-spki-list=${proxy.spki}`,
    ],
  });
  world.onDispose(() => browser.close());
  const context = await browser.newContext({
    viewport: { width: 390, height: 844 },
    isMobile: true,
    hasTouch: true,
  });
  return { context, between, path: made.path, block, stored };
}

/** Pair as the owner does it: the four words are compared on the machine. */
async function pair(world: AcceptanceWorld, context: BrowserContext): Promise<Page> {
  const { remote } = world.binaries;
  const invite = json(
    world,
    remote,
    ...['members', 'invite', 'Phone', '--role', 'owner', '--confirm'],
  ) as { inviteId: string; url: string };
  const page = await context.newPage();
  await page.goto(invite.url);
  await page.getByRole('button', { name: 'Pair', exact: true }).tap();
  await expect(page.locator('#words')).toHaveText(/^\S+ \S+ \S+ \S+$/);
  await expect(page.locator('#status')).toContainText('Compare these four words');
  const words = (await page.locator('#words').innerText()).split(' ');
  await expect
    .poll(
      () => {
        try {
          json(world, remote, 'members', 'confirm', invite.inviteId, ...words);
          return 'confirmed';
        } catch (error) {
          return String(error);
        }
      },
      { timeout: 15_000 },
    )
    .toBe('confirmed');
  await page.getByRole('link', { name: 'Open Work' }).tap();
  return page;
}

const pill = (page: Page) => page.locator('.tmt-ui-shell-open');

test('the owner pairs a phone, and it offers what a phone may do', async () => {
  await withWorld(
    async (world) => {
      const { context, path, block, stored } = await phone(world);
      // Before pairing it says how: the command that makes an invitation for this entry.
      const before = await context.newPage();
      await before.goto(`${ORIGIN}/colab/`);
      await expect(before.locator('.tmt-ui-shell-main')).toContainText(
        'tmt remote members invite Phone --role owner --confirm',
      );
      await expect(before.getByRole('link', { name: 'Pair this browser' })).toHaveCount(0);
      await before.close();

      const page = await pair(world, context);
      await expect(page.getByRole('link', { name: 'Trip', exact: false }).first()).toBeVisible({
        timeout: 30_000,
      });
      // The machine's name is on the pill of every view; the menu leads nowhere the entry refuses.
      await expect(pill(page)).toContainText('desk');
      await expect(page.getByRole('button', { name: /^New page/ })).toHaveCount(0);
      await pill(page).tap();
      const menu = page.getByRole('navigation', { name: 'TMT', exact: true });
      await expect(menu.getByRole('link', { name: 'Work', exact: true })).toBeVisible();
      for (const name of ['Home', 'Remote', 'Digest', 'TMT settings', 'Work settings'])
        await expect(menu.getByRole('link', { name, exact: true }), name).toHaveCount(0);
      await expect(menu.getByRole('button', { name: 'Manage', exact: true })).toHaveCount(0);

      await page.goto(`${ORIGIN}${path}`);
      const text = page.locator(`[data-block-id="${block}"]`);
      await expect(text).toContainText('We leave.', { timeout: 30_000 });
      await expect(pill(page)).toContainText('desk');
      await page.getByRole('button', { name: 'More', exact: true }).tap();
      const more = page.getByRole('menu');
      await expect(more.getByRole('menuitem', { name: 'Export page' })).toBeVisible();
      for (const name of [/^Share/, /^Archive/, /^Manage page/, /^Agent status/, /^Projects/])
        await expect(more.getByRole('menuitem', { name }), String(name)).toHaveCount(0);
      await page.keyboard.press('Escape');

      await text.tap();
      await text.locator('[contenteditable="true"]').press(textEnd);
      await page.keyboard.insertText(' On Friday.');
      await expect.poll(stored, { timeout: 30_000 }).toBe('We leave. On Friday.');

      // Chat takes a message and offers no agent.
      await page.getByRole('button', { name: /^Chat/ }).tap();
      await expect(page.getByText('Write a comment below.')).toBeVisible();
      await expect(page.getByText(/@ to ask/)).toHaveCount(0);

      // Removed on the machine, the phone keeps nothing in sight: not on the open page with its
      // Chat, and not on a list in another tab that reads nothing by itself.
      const list = await context.newPage();
      await list.goto(`${ORIGIN}/colab/`);
      await expect(list.getByRole('link', { name: 'Trip', exact: false }).first()).toBeVisible({
        timeout: 30_000,
      });
      const { remote } = world.binaries;
      const { members } = json(world, remote, 'members', 'list') as {
        members: { memberId: string }[];
      };
      const { machines } = json(
        world,
        remote,
        ...['members', 'machines', members[0]!.memberId],
      ) as { machines: { clientId: string }[] };
      json(world, remote, 'members', 'remove-machine', machines[0]!.clientId);
      for (const open of [page, list]) {
        await open.bringToFront();
        await expect(open.locator('.tmt-ui-shell-main')).toContainText('is not paired', {
          timeout: 45_000,
        });
        await expect(open.locator('[data-block-id]')).toHaveCount(0);
        const left = `${await open.title()} ${await open.locator('body').innerText()}`;
        expect(left).not.toMatch(/Trip|We leave|Chat/);
      }
    },
    undefined,
    { networkColab: true },
  );
});

test('a refused file or a machine that went silent does not leave the phone with a broken page', async () => {
  await withWorld(
    async (world) => {
      const { context, between, path, block, stored } = await phone(world);
      const paired = await pair(world, context);
      await expect(pill(paired)).toContainText('desk', { timeout: 30_000 });

      // Safari that was closed and opened again gets the last visit's files refused once.
      const page = await context.newPage();
      await paired.close();
      const refused: string[] = [];
      await page.route(/\/colab-module\.(js|css)$/, (route) => {
        const file = new URL(route.request().url()).pathname.split('/').pop()!;
        if (refused.includes(file)) return route.continue();
        refused.push(file);
        return route.fulfill({ status: 404, contentType: 'application/json', body: '{}' });
      });
      await page.addInitScript(() => {
        const seen = window as Window & { bare?: boolean; drawn?: boolean };
        new MutationObserver(() => {
          if (!document.querySelector('[data-block-id]')) return;
          seen.drawn = true;
          const sheet = document.querySelector<HTMLLinkElement>('link[href$="/colab-module.css"]');
          if (!sheet?.sheet?.cssRules.length) seen.bare = true;
        }).observe(document, { childList: true, subtree: true });
      });
      let opened = 0;
      page.on('domcontentloaded', () => opened++);
      await page.goto(`${ORIGIN}${path}`);
      const text = page.locator(`[data-block-id="${block}"]`);
      await expect(text).toContainText('We leave.', { timeout: 30_000 });
      expect(refused.sort()).toEqual(['colab-module.css', 'colab-module.js']);
      expect(opened).toBe(1);
      expect(
        await page.evaluate(() => {
          const seen = window as Window & { bare?: boolean; drawn?: boolean };
          return { drawn: seen.drawn, bare: seen.bare };
        }),
      ).toEqual({ drawn: true, bare: undefined });

      // Nothing closes the connection of a computer that sleeps: the page says it by itself.
      between.goSilent();
      const sign = page.locator('.colab-topbar-phone-title');
      await expect(sign).toHaveText('Reconnecting…', { timeout: 45_000 });
      between.comeBack();
      await expect(sign).toHaveCount(0, { timeout: 45_000 });
      await text.tap();
      await text.locator('[contenteditable="true"]').press(textEnd);
      await page.keyboard.insertText(' On Friday.');
      await expect.poll(stored, { timeout: 30_000 }).toBe('We leave. On Friday.');
    },
    undefined,
    { networkColab: true },
  );
});

test('touch walk at 390', async () => {
  test.setTimeout(180000);
  await withWorld(async world => {
    const { context, block, stored, path } = await phone(world);
    const page = await pair(world, context);
    page.setDefaultTimeout(7000);
    const photo = (name: string) => page.screenshot({
      path: process.env.RUNNER_TEMP + '/walk/' + name + '.png',
      animations: 'disabled',
    });
    const link = page.getByRole('link', { name: /Trip/ }).first();
    await expect(link).toBeVisible({timeout:30000});
    await photo('01-work');
    await link.tap();
    const p = page.locator('[data-block-id="' + block + '"]');
    await expect(p).toContainText('We leave.', {timeout:30000});
    await photo('02-tap-open');
    await p.tap();
    await p.locator('[contenteditable=true]').press(textEnd);
    await page.keyboard.insertText(' By train.');
    await expect.poll(stored, {timeout:30000}).toBe('We leave. By train.');
    await photo('03-edited');
    const open = async () => {
      await page.setViewportSize({width:390,height:844});
      await page.goto(ORIGIN + path);
      await expect(p).toContainText('We leave. By train.', {timeout:30000});
      const close = page.getByRole('button',{name:'Close (Esc)'}).last();
      if (await close.isVisible()) await close.tap();
    };
    const check = async (name:string, walk:()=>Promise<void>) => {
      try { await open(); await walk(); }
      catch (error) {
        await photo(name + '-stopped');
        expect.soft(false, name + ' ' + String(error).split('\n')[0]).toBe(true);
      }
    };
    const chat = page.getByTestId('chat-panel');
    const start = async () => {
      await page.getByRole('button',{name:/^Chat/}).last().tap();
      await expect(chat).toBeVisible();
    };
    const message = chat.getByRole('combobox',{name:'Message'});
    await check('04-chat', async () => {
      await start();
      await message.tap();
      await page.keyboard.insertText('Bring a ticket?');
      await page.setViewportSize({width:390,height:488});
      await photo('04-short');
      await chat.getByRole('button',{name:'Send',exact:true}).tap();
      await expect(message).toHaveText('');
      await expect(chat).toContainText('Bring a ticket?');
      await photo('05-sent');
      await open();
      if (!await chat.isVisible()) await start();
      await expect(chat).toContainText('Bring a ticket?');
      await photo('06-reopened');
    });
    await check('07-photo', async () => {
      await start();
      const attach = chat.getByRole('button',{name:'Attach files'});
      await photo('07-attach');
      const [picker] = await Promise.all([page.waitForEvent('filechooser'),attach.tap()]);
      await picker.setFiles({name:'ticket.png',mimeType:'image/png',buffer:await p.screenshot()});
      await message.tap();
      await page.keyboard.insertText('Ticket photo');
      await photo('08-ready');
      await chat.getByRole('button',{name:'Send',exact:true}).tap();
      await expect(message).toHaveText('');
      await expect(chat).toContainText('Ticket photo');
      await photo('09-photo-sent');
      await open();
      if (!await chat.isVisible()) await start();
      await expect(chat).toContainText('Ticket photo');
      await photo('10-photo-reopened');
    });
    await check('11-select', async () => {
      const at = await p.boundingBox();
      const session = await context.newCDPSession(page);
      await session.send('Input.dispatchTouchEvent',{type:'touchStart',touchPoints:[{x:at!.x+53,y:at!.y+14}]});
      // Duration of a long press, independent of page readiness.
      await new Promise(resolve=>setTimeout(resolve,850));
      await session.send('Input.dispatchTouchEvent',{type:'touchEnd',touchPoints:[]});
      await session.detach();
      await expect.poll(()=>page.evaluate(()=>String(getSelection()).trim())).toMatch(/\w/);
      await photo('11-selection');
      await page.getByRole('button',{name:'Annotate',exact:true}).tap();
      const panel=page.getByRole('dialog',{name:'Annotate selection'});
      await panel.getByRole('combobox',{name:'Message'}).tap();
      await page.keyboard.insertText('Which train?');
      await photo('12-annotation');
      await panel.getByRole('button',{name:/^(Send|Comment)$/}).tap();
      await expect(panel).toHaveCount(0);
      await expect(page.getByText('Which train?', {exact:true}).first()).toBeVisible();
      await photo('13-comment');
    });
  },undefined,{networkColab:true});
});
