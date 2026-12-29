import { sidePanelAtRest } from '../test/page-actions.js';
import fs from 'node:fs';
import net from 'node:net';
import { join } from 'node:path';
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
  const state = { silent: false, left: Infinity };
  let fell = () => {};
  const fellSilent = new Promise<void>((resolve) => (fell = resolve));
  const server = net.createServer((client) => {
    const machine = net.connect(Number(port), host);
    for (const [from, to] of [
      [client, machine],
      [machine, client],
    ] as const) {
      sockets.add(from);
      from.on('data', (data) => {
        if (!state.silent) to.write(data);
        if (from !== client || (state.left -= data.length) > 0) return;
        state.left = Infinity;
        state.silent = true;
        fell();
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
    /** Goes silent by itself once the phone has sent so many bytes more. */
    silentAfter: (bytes: number) => void (state.left = bytes),
    fellSilent,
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
  const page = ['create', '--title', 'Trip', '--structured', '--no-open'];
  const made = json(world, colab, ...page) as { pageId: string; path: string };
  const insert = ['block', 'insert', made.pageId, '--type', 'paragraph', '--text', 'We leave.'];
  const block = (json(world, colab, ...insert) as { blockIds: string[] }).blockIds[0]!;
  const drawPicture = async (from: BrowserContext) => {
    const drawing = await from.newPage();
    await drawing.setContent('<body style="background:#cfe3d6;font:40px sans-serif">The coast');
    const file = join(world.workspace, 'coast.png');
    fs.writeFileSync(
      file,
      await drawing.screenshot({ clip: { x: 0, y: 0, width: 200, height: 160 } }),
    );
    await drawing.close();
    const { attachment } = json(world, colab, 'attachment', 'attach', made.pageId, file) as {
      attachment: { attachmentId: string };
    };
    const images = [{ src: `colab-attachment:${attachment.attachmentId}`, alt: 'The coast' }];
    const props = ['--type', 'image', '--props', JSON.stringify({ images })];
    json(world, colab, 'block', 'insert', made.pageId, ...props);
  };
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
  return { context, between, path: made.path, block, stored, drawPicture };
}

/** Pair as the owner does it: the four words are compared on the machine. */
async function pair(world: AcceptanceWorld, context: BrowserContext): Promise<Page> {
  const { remote } = world.binaries;
  const member = ['Phone', '--role', 'owner', '--confirm'];
  const invite = json(world, remote, 'members', 'invite', ...member) as {
    inviteId: string;
    url: string;
  };
  const page = await context.newPage();
  await page.goto(invite.url);
  await page.getByRole('button', { name: 'Pair', exact: true }).tap();
  await expect(page.locator('#words')).toHaveText(/^\S+ \S+ \S+ \S+$/);
  await expect(page.locator('#status')).toContainText('tmt remote members confirm');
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

/** Nothing of the space, its machine or a pairing is in sight or in the document. */
async function expectNothingLeft(page: Page) {
  await expect(page.locator('[data-block-id], .colab-document-tabs, iframe')).toHaveCount(0);
  await expect(page.locator('.tmt-ui-shell-open-dot')).toBeHidden();
  const left = await page.evaluate(() => `${document.title} ${document.body.textContent}`);
  expect(left).not.toMatch(/Trip|We leave|desk/);
}

const INVITE = 'tmt remote members invite Phone --role owner --confirm';

/** What the one notice says and where it stands; `cut` names each word drawn over two lines. */
function noticeSeen(page: Page) {
  return page.locator('.tmt-ui-notice').evaluate((notice) => {
    const code = notice.querySelector('.tmt-ui-command-text code')!;
    const cut: string[] = [];
    const walk = document.createTreeWalker(code, NodeFilter.SHOW_TEXT);
    for (let node = walk.nextNode(); node; node = walk.nextNode())
      for (const { index, 0: word } of node.textContent!.matchAll(/\S+/g)) {
        const range = document.createRange();
        range.setStart(node, index);
        range.setEnd(node, index + word.length);
        if (new Set([...range.getClientRects()].map((box) => Math.round(box.top))).size > 1)
          cut.push(word);
      }
    // Selecting it copies the command as it is typed.
    getSelection()!.selectAllChildren(code);
    const text = getSelection()!.toString();
    getSelection()!.removeAllRanges();
    const { x, y, width, height } = notice.getBoundingClientRect();
    return {
      titles: [...document.querySelectorAll('.tmt-ui-shell-main :is(h1, h2)')].map(
        (title) => title.textContent,
      ),
      words: (notice as HTMLElement).innerText,
      command: { text, cut },
      box: [x, y, width, height].map(Math.round),
    };
  });
}

/** The page leaves the sight or comes back; headless Chromium does not say so by itself. */
const sight = (page: Page, state: 'hidden' | 'visible') =>
  page.evaluate((next) => {
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => next });
    document.dispatchEvent(new Event('visibilitychange'));
  }, state);

/** The words that can be seen, and where the pill and the first of the page's blocks stand. */
const inSight = (page: Page) =>
  page.evaluate(() => {
    const seen: string[] = [];
    const walk = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
    for (let node = walk.nextNode(); node; node = walk.nextNode())
      if (
        // The page's age is told by the clock.
        /^(?!Updated )\S/.test(node.textContent!.trim()) &&
        node.parentElement!.checkVisibility({ opacityProperty: true, visibilityProperty: true })
      )
        seen.push(node.textContent!.trim());
    const box = (selector: string) => {
      const { x, y, width, height } = document.querySelector(selector)!.getBoundingClientRect();
      return [x, y, width, height];
    };
    return { seen, pill: box('.tmt-ui-shell-open'), block: box('[data-block-id]') };
  });

const READ = '**/x/-/shell';

/** Hold every read of the shell until the returned function lets them go. */
async function heldReads(page: Page): Promise<() => Promise<void>> {
  let open = () => {};
  const opened = new Promise<void>((resolve) => (open = resolve));
  await page.route(READ, async (route) => {
    await opened;
    await route.fallback();
  });
  return async () => {
    open();
    await page.unroute(READ);
  };
}

const pill = (page: Page) => page.locator('.tmt-ui-shell-open');

test('the owner pairs a phone, and it offers what a phone may do', async () => {
  await withWorld(
    async (world) => {
      const { context, between, path, block, stored } = await phone(world);
      // Before pairing it says how: the command that makes an invitation for this entry.
      const before = await context.newPage();
      await before.goto(`${ORIGIN}/page/`);
      await expect(before.locator('.tmt-ui-shell-main')).toContainText(
        'This browser is not paired with this machine.',
      );
      expect((await noticeSeen(before)).command).toEqual({ text: INVITE, cut: [] });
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
      await list.goto(`${ORIGIN}/page/`);
      await expect(list.getByRole('link', { name: 'Trip', exact: false }).first()).toBeVisible({
        timeout: 30_000,
      });
      // Typed while the machine is out of reach: it is kept on the phone for a later sign-in.
      await page.bringToFront();
      await page
        .getByRole('button', { name: /^Close/ })
        .first()
        .tap();
      await page.evaluate(() => {
        const seen = window as Window & { kept?: boolean };
        addEventListener('colab:block-draft-durable', () => (seen.kept = true));
      });
      between.goSilent();
      await text.tap();
      await text.locator('[contenteditable="true"]').press(textEnd);
      await page.keyboard.insertText(' By train.');
      await expect
        .poll(() => page.evaluate(() => (window as Window & { kept?: boolean }).kept))
        .toBe(true);
      await page.getByRole('button', { name: /^Chat/ }).tap();
      const { remote } = world.binaries;
      const { members } = json(world, remote, 'members') as {
        members: { memberId: string }[];
      };
      const owner = members[0]!.memberId;
      const { machines } = json(world, remote, 'members', 'machines', owner) as {
        machines: { clientId: string }[];
      };
      json(world, remote, 'members', 'remove-machine', machines[0]!.clientId);
      between.comeBack();
      for (const open of [page, list]) {
        await open.bringToFront();
        await expect(open.locator('.tmt-ui-shell-main')).toContainText('pairing was removed', {
          timeout: 45_000,
        });
        await expectNothingLeft(open);
        await expect(open.getByRole('button', { name: /Copy/ })).toHaveCount(0);
        // Only the page where something was typed says that it is kept.
        const kept = open.locator('.tmt-ui-notice p', { hasText: 'is kept for this owner' });
        await expect(kept).toHaveCount(open === page ? 1 : 0);
        if (open === page) await kept.evaluate((line) => line.remove());
        const said = await noticeSeen(open);
        expect(said.titles).toEqual(['Access ended']);
        expect(said.command).toEqual({ text: INVITE, cut: [] });
        await open.reload();
        await expect(open.locator('.tmt-ui-notice')).toContainText('pairing was removed');
        await expectNothingLeft(open);
        expect(await noticeSeen(open)).toEqual(said);
      }
      expect(stored()).toBe('We leave. On Friday.');
    },
    undefined,
    { networkColab: true },
  );
});

test('a refused file or a machine that went silent does not leave the phone with a broken page', async () => {
  await withWorld(
    async (world) => {
      const { context, between, path, block, stored, drawPicture } = await phone(world);
      await drawPicture(context);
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

      // The header waits for the answer: no name and no dot before it, and nothing moves then.
      const named = (await inSight(page)).pill;
      const answered = await heldReads(page);
      await page.reload({ waitUntil: 'commit' });
      await expect(pill(page)).toBeVisible();
      await expect(pill(page)).not.toContainText('desk');
      await expect(page.locator('.tmt-ui-shell-open-dot')).toBeHidden();
      expect(await pill(page).evaluate((open) => open.getBoundingClientRect().width)).toBe(
        named[2],
      );
      await answered();
      await expect(text).toContainText('We leave.', { timeout: 30_000 });
      await expect(pill(page)).toContainText('desk');
      expect((await inSight(page)).pill).toEqual(named);

      // Every tab follows the pairing when it comes back, and nothing moves.
      const before = await inSight(page);
      expect(before.seen.join(' ')).toMatch(/Trip.*We leave/);
      const release = await heldReads(page);
      await sight(page, 'hidden');
      await sight(page, 'visible');
      const covered = await inSight(page);
      expect(covered.seen.join(' ')).toMatch(/^(tmt · )?Work · desk$/);
      expect([covered.pill, covered.block]).toEqual([before.pill, before.block]);
      await release();
      await expect.poll(async () => (await inSight(page)).seen).toEqual(before.seen);
      expect(await inSight(page)).toEqual(before);

      // Without an answer nothing is known about the pairing: the page stays and is tried again.
      await sight(page, 'hidden');
      await page.route(READ, (route) => route.abort());
      await sight(page, 'visible');
      await expect.poll(async () => (await inSight(page)).seen.join(' ')).toContain('We leave.');
      await page.unroute(READ);

      // A sign-in that fails for its connection says so and never asks for a new pairing.
      const entry = '**/sdk/mount';
      await page.route(entry, (route) => route.abort());
      await page.goto(`${ORIGIN}/page/`);
      const notice = page.locator('.tmt-ui-notice');
      await expect(notice).toContainText('Could not connect', { timeout: 30_000 });
      await expect(notice.getByRole('button', { name: 'Try again' })).toBeVisible();
      await expect(page.locator('.tmt-ui-command')).toHaveCount(0);
      await page.unroute(entry);
      const trip = page.getByRole('link', { name: 'Trip', exact: false }).first();
      await expect(trip).toBeVisible({ timeout: 45_000 });

      // An entry that describes no Work to this browser does not say that none runs.
      await page.route(READ, (route) =>
        route.fulfill({ json: { version: 1, modules: [], machineName: 'desk', role: 'owner' } }),
      );
      await page.reload();
      const main = page.locator('.tmt-ui-shell-main');
      await expect(main).toContainText('Work is not available to this browser.');
      await expect(main).not.toContainText('not running');
      await page.unroute(READ);
      await expect(trip).toBeVisible({ timeout: 45_000 });
      await page.goto(`${ORIGIN}${path}`);
      await expect(text).toContainText('We leave.', { timeout: 30_000 });

      // Nothing closes the connection of a computer that sleeps: the page says it by itself, and
      // its picture stays as it was.
      const picture = page.getByRole('img', { name: 'The coast' });
      const drawn = () =>
        picture.evaluate((image: HTMLImageElement) => {
          const { x, y, width, height } = image.getBoundingClientRect();
          return { whole: image.complete && image.naturalWidth, box: [x, y, width, height] };
        });
      await expect(picture).toBeVisible({ timeout: 30_000 });
      await expect.poll(async () => (await drawn()).whole).toBe(200);
      const seen = await drawn();
      const bar = () =>
        Promise.all([pill(page).boundingBox(), page.locator('.colab-document-tabs').boundingBox()]);
      const connected = await bar();
      expect(connected).not.toContain(null);
      between.goSilent();
      const sign = page.locator('.colab-topbar-phone-title');
      await expect(sign).toHaveText('Reconnecting…', { timeout: 45_000 });
      // The word is whole, and the dot beside the machine's name is not green meanwhile.
      const dot = page.locator('.tmt-ui-shell-open-dot');
      const colour = (name: string) =>
        page.evaluate((token) => {
          const probe = document.body.appendChild(document.createElement('i'));
          probe.style.background = `var(${token})`;
          const { backgroundColor } = getComputedStyle(probe);
          probe.remove();
          return backgroundColor;
        }, name);
      await expect(dot).toHaveCSS('background-color', await colour('--tmt-ui-color-waiting'));
      await expect(sign).toBeInViewport({ ratio: 1 });
      expect(await bar()).toEqual(connected);
      await page.screenshot({ path: test.info().outputPath('offline.png') });
      expect(
        await sign.locator('> span').evaluate((word) => word.scrollWidth - word.clientWidth),
      ).toBe(0);
      expect(await drawn()).toEqual(seen);
      between.comeBack();
      await expect(sign).toHaveCount(0, { timeout: 45_000 });
      expect(await bar()).toEqual(connected);
      expect(await drawn()).toEqual(seen);
      await expect(dot).toHaveCSS('background-color', await colour('--tmt-ui-color-working'));
      await text.tap();
      await text.locator('[contenteditable="true"]').press(textEnd);
      await page.keyboard.insertText(' On Friday.');
      await expect.poll(stored, { timeout: 30_000 }).toBe('We leave. On Friday.');
    },
    undefined,
    { networkColab: true },
  );
});

/** A picture that no compression makes small. */
async function noisyPhoto(context: BrowserContext, width: number, height: number) {
  const drawing = await context.newPage();
  const base64 = await drawing.evaluate(
    ([width, height]) => {
      const canvas = document.createElement('canvas');
      [canvas.width, canvas.height] = [width!, height!];
      const draw = canvas.getContext('2d')!;
      const dots = draw.createImageData(width!, height!);
      let noise = 123456789;
      for (let at = 0; at < dots.data.length; at++) {
        noise ^= noise << 13;
        noise ^= noise >>> 17;
        noise ^= noise << 5;
        dots.data[at] = at % 4 === 3 ? 255 : noise & 255;
      }
      draw.putImageData(dots, 0, 0);
      return canvas.toDataURL('image/png').split(',')[1]!;
    },
    [width, height],
  );
  await drawing.close();
  return Buffer.from(base64, 'base64');
}

async function openChat(context: BrowserContext, path: string) {
  const page = await context.newPage();
  await page.goto(`${ORIGIN}${path}`);
  await expect(page.locator('[data-block-id]').first()).toBeVisible({ timeout: 30_000 });
  await page.getByRole('button', { name: /^Chat/ }).tap();
  await expect(page.getByTestId('chat-panel')).toBeVisible();
  await sidePanelAtRest(page);
  return { page, chat: page.getByTestId('chat-panel') };
}
async function sendPhoto(
  { page, chat }: Awaited<ReturnType<typeof openChat>>,
  photo: Buffer,
  words: string,
) {
  const chooser = page.waitForEvent('filechooser');
  await chat.getByRole('button', { name: 'Attach files' }).tap();
  await (await chooser).setFiles({ name: 'coast.png', mimeType: 'image/png', buffer: photo });
  await expect(chat.getByTestId('attachment-chip')).toHaveCount(1);
  await chat.getByRole('combobox', { name: 'Message', exact: true }).tap();
  await page.keyboard.insertText(words);
  await chat
    .getByRole('button', { name: /^(Send|Comment)$/ })
    .last()
    .tap();
}

test('a photo that was cut off on its way is said to be not saved, and one that arrived stays', async () => {
  await withWorld(
    async (world) => {
      const { context, between, path } = await phone(world);
      const paired = await pair(world, context);
      await expect(pill(paired)).toContainText('desk', { timeout: 30_000 });
      await paired.close();
      const photo = await noisyPhoto(context, 400, 300);
      const first = await openChat(context, path);
      between.goSilent();
      await sendPhoto(first, photo, 'Cut off.');
      await expect(first.chat.getByTestId('upload-line')).toContainText('Uploading photo…');
      await expect(first.chat.getByTestId('comment-echo')).toContainText('Cut off.');
      // The browser asks before it leaves; a phone that closes it anyway asks nobody.
      const asked = first.page.waitForEvent('dialog');
      await first.page.close({ runBeforeUnload: true });
      const question = await asked;
      expect(question.type()).toBe('beforeunload');
      await question.dismiss();
      await first.page.close();
      between.comeBack();

      // A paired phone reopens the unsent draft through an old bookmark.
      expect(path).toMatch(/^\/page\//);
      const second = await openChat(context, path.replace('/page/', '/p/'));
      expect(new URL(second.page.url()).pathname).toMatch(/^\/page\//);
      const kept = second.chat.getByTestId('saved-draft');
      await expect(kept).toContainText('Cut off.');
      await expect(kept).toContainText('Not sent. The photo was not saved: attach it again.');
      await sendPhoto(second, photo, 'Arrived.');
      await expect(second.chat.getByTestId('upload-line')).toHaveText('Photo saved', {
        timeout: 30_000,
      });
      await second.page.close();

      const third = await openChat(context, path);
      const image = third.chat.getByTestId('comment-entry').locator('img');
      await expect
        .poll(() => image.evaluate((node: HTMLImageElement) => node.naturalWidth), {
          timeout: 30_000,
        })
        .toBe(400);
      await expect(third.chat.getByTestId('comment-entry')).toHaveCount(1);
    },
    undefined,
    { networkColab: true },
  );
});

for (const back of ['by itself', 'after 18 silent seconds', 'with Retry after a long break'] as const)
  test(`a photo whose line breaks in the middle goes on from there ${back}`, async () => {
    await withWorld(
      async (world) => {
        const { context, between, path } = await phone(world);
        const paired = await pair(world, context);
        await expect(pill(paired)).toContainText('desk', { timeout: 30_000 });
        await paired.close();
        const photo = await noisyPhoto(context, 800, 800);
        const here = await openChat(context, path);
        const line = here.chat.getByTestId('upload-line');
        const percent = async () => Number(/(\d+)%/.exec((await line.textContent()) ?? '')?.[1]);
        // More than half of the photo passes, then nothing does.
        between.silentAfter(photo.length * 0.6);
        await sendPhoto(here, photo, 'By train.');
        await expect.poll(percent, { timeout: 30_000 }).toBeGreaterThan(20);
        const reached = await between.fellSilent.then(percent);
        const at=Date.now();
        const seconds=back==='by itself'?4:back==='after 18 silent seconds'?18:65;
        world.onFailure(async()=>{await here.page.screenshot({path:process.env.CAP_DIR+'/failure-'+seconds+'.png'})});
        const retry=seconds===65;
        if(!retry)await here.page.waitForTimeout(seconds*1000);
        const failed = here.chat.locator('.comment-echo-failure');
        if (retry){
          await expect(failed).toContainText('Not sent.', { timeout: 60000 });
          console.log('QA433 phone failure after',Date.now()-at);
          await here.page.waitForTimeout(Math.max(0,65000-(Date.now()-at)));
          await expect(here.chat.getByText('By train.',{exact:false}).first()).toBeVisible();
        }else await expect(failed).toHaveCount(0);
        console.log('QA433 phone paused',seconds,reached,Date.now()-at);
        await here.page.screenshot({path:process.env.CAP_DIR+'/paused-'+seconds+'.png'});
        // The least percent that the line says from here on, until the photo is saved.
        const least = here.page.evaluate(
          () =>
            new Promise<number>((resolve) => {
              let least = 100;
              const look = () => {
                const said =
                  document.querySelector('[data-testid="upload-line"]')?.textContent ?? '';
                if (said === 'Photo saved') return resolve(least);
                if (said) least = Math.min(least, Number(/(\d+)%/.exec(said)?.[1] ?? 0));
                requestAnimationFrame(look);
              };
              look();
            }),
        );
        between.comeBack();
        if (retry) await here.chat.getByRole('button', { name: 'Retry' }).tap();
        // What was stored is not sent again.
        const low=await least;console.log('QA433 phone resumed',seconds,reached,low);expect(low).toBeGreaterThanOrEqual(reached);
        await expect(failed).toHaveCount(0);
        await expect(line).toHaveText('Photo saved', { timeout: 30_000 });
        await here.page.close();
        const { chat } = await openChat(context, path);
        const image = chat.getByTestId('comment-entry').locator('img');
        await expect
          .poll(() => image.evaluate((node: HTMLImageElement) => node.naturalWidth), {
            timeout: 30_000,
          })
          .toBe(800);
        await expect(chat.getByTestId('comment-entry')).toHaveCount(1);
      },
      undefined,
      { networkColab: true },
    );
  });
