import fs from 'node:fs';
import path from 'node:path';
import {
  chromium,
  expect,
  test,
  type BrowserContext,
  type Page,
  type Response,
} from '@playwright/test';
import { text } from '../src/strings.js';
import { pageAction } from '../test/page-actions.js';
import { annotationInput, createPage, freePort, run } from './harness/ask.js';
import { startDoor } from './harness/browser.js';
import { textEnd } from './harness/structured-page.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import { resolveBinaries, resolveNetworkColab, type AcceptanceWorld } from './harness/world.js';

/**
 * The owner opens this machine's Colab from another machine (#8762), through the `tailscale serve`
 * stand-in. No Tailscale takes part: the browser maps the test name to the stand-in and trusts
 * only its certificate. Released builds refuse this route.
 */
const NAME = 'desk.tail-example.ts.net';
const ORIGIN = `https://${NAME}`;
const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg==',
  'base64',
);

test.afterEach(disposeActiveWorlds);

const members = (world: AcceptanceWorld, ...args: string[]) =>
  JSON.parse(run(world, world.binaries.remote, ['members', ...args, '--json'])) as Record<
    string,
    unknown
  >;

/** The stand-in in front of an entry, and the options of `serve` that open this entry. */
async function standIn(world: AcceptanceWorld) {
  const backend = `127.0.0.1:${await freePort()}`;
  const fixture = world.spawn('serve-proxy', resolveNetworkColab().proxy, [NAME, backend]);
  const proxy = (await fixture.event((value) => typeof value.spki === 'string')) as {
    address: string;
    spki: string;
  };
  const network = ['--listen', backend, '--public-origin', ORIGIN];
  network.push('--tls', 'proxy', '--proxy-peers', '127.0.0.1/32');
  return { proxy, network };
}

/** A browser on the other machine, which reaches this one through the stand-in only. */
async function elsewhere(
  world: AcceptanceWorld,
  proxy: { address: string; spki: string },
): Promise<BrowserContext> {
  const browser = await chromium.launch({
    args: [
      `--host-resolver-rules=MAP ${NAME}:443 ${proxy.address}, MAP * ~NOTFOUND`,
      `--ignore-certificate-errors-spki-list=${proxy.spki}`,
    ],
  });
  world.onDispose(() => browser.close());
  return browser.newContext();
}

/** The browser enrolls as the owner. With `confirm`, the owner compares the four words on this
 * machine. */
async function enroll(
  world: AcceptanceWorld,
  context: BrowserContext,
  name: string,
  confirm: boolean,
): Promise<string> {
  const invite = members(
    world,
    'invite',
    name,
    '--role',
    'owner',
    ...(confirm ? ['--confirm'] : []),
  ) as { inviteId: string; memberId: string; url: string };
  const page = await context.newPage();
  await page.goto(invite.url);
  await page.getByLabel('Device name').fill(name);
  await page.getByRole('button', { name: 'Pair', exact: true }).click();
  if (confirm) {
    await expect(page.locator('#words')).toHaveText(/^\S+ \S+ \S+ \S+$/);
    const words = (await page.locator('#words').innerText()).split(' ');
    await expect
      .poll(
        () => {
          try {
            members(world, 'confirm', invite.inviteId, ...words);
            return 'confirmed';
          } catch (error) {
            return String(error);
          }
        },
        { timeout: 15_000 },
      )
      .toBe('confirmed');
  }
  // Only a browser that was confirmed here has a way on to Work.
  await expect(page.locator('#status')).toHaveText(
    confirm ? 'This browser is paired.' : 'This browser is paired. You can close this page.',
  );
  if (confirm) await expect(page.getByRole('link', { name: 'Open Work' })).toBeVisible();
  else await expect(page.locator('#entry-link')).toBeHidden();
  await page.close();
  return invite.memberId;
}

/** Remote signs its answer to a known key, also a refusal, which has no status of its own. */
async function refusal(response: Response): Promise<string | undefined> {
  const { payload } = (await response.json()) as { payload: string };
  const answer = JSON.parse(Buffer.from(payload, 'base64url').toString()) as {
    error?: { code: string };
  };
  return answer.error?.code;
}

/** The status of a request that carries the browser's own cookie. */
const status = (page: Page, target: string, method = 'GET') =>
  page.evaluate(
    async ([url, verb]) =>
      (
        await fetch(url!, {
          method: verb!,
          ...(verb === 'POST'
            ? { body: '{}', headers: { 'content-type': 'application/json' } }
            : {}),
        })
      ).status,
    [target, method],
  );

/** A browser that has a key signs in with it: 'signed in', or the reason that it was not. */
const signIn = (page: Page) =>
  page.evaluate(async () => {
    const path = '/sdk/remote-v1.js';
    const sdk = (await import(path)) as {
      reopenSession(previous: undefined, options: { signal: AbortSignal }): Promise<unknown>;
    };
    return sdk.reopenSession(undefined, { signal: AbortSignal.timeout(10_000) }).then(
      () => 'signed in',
      (error: { reason?: string }) => error.reason ?? String(error),
    );
  });

test('the owner works on a page from another machine, until the device is removed', async () => {
  await withWorld(
    async (world) => {
      const { proxy, network } = await standIn(world);
      const port = await freePort();
      let door = await startDoor(world, port, network);
      const prefix = new URL(door.address).pathname;

      const colab = (...args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
      const created = colab('page', 'create', '--title', 'Plan', '--structured', '--no-open') as {
        pageId: string;
        path: string;
      };
      const add = (type: string, ...args: string[]) =>
        (
          colab('block', 'insert', created.pageId, '--type', type, ...args).blockIds as string[]
        )[0]!;
      const paragraph = add('paragraph', '--text', 'Ship it.');
      const image = path.join(world.root, 'dot.png');
      fs.writeFileSync(image, PNG);
      const { attachment } = colab('attachment', 'attach', created.pageId, image) as {
        attachment: { attachmentId: string };
      };
      const src = `colab-attachment:${attachment.attachmentId}`;
      add('image', '--props', JSON.stringify({ images: [{ src, alt: 'A dot' }] }));
      const stored = () =>
        (colab('block', 'get', created.pageId, paragraph) as { block: { base: string } }).block
          .base;

      // The owner's own browser, whose key was compared here, reads and edits the page.
      const context = await elsewhere(world, proxy);
      const memberId = await enroll(world, context, 'Laptop', true);
      const page = await context.newPage();
      await page.goto(`${ORIGIN}${created.path}`);
      const block = page.locator(`[data-block-id="${paragraph}"]`);
      await expect(block).toHaveText('Ship it.', { timeout: 30_000 });
      await expect(page.getByRole('img', { name: 'A dot' })).toHaveJSProperty('naturalWidth', 1);
      await block.click();
      await block.locator('[contenteditable="true"]').press(textEnd);
      await page.keyboard.insertText(' Today.');
      await expect.poll(stored, { timeout: 30_000 }).toBe('Ship it. Today.');

      // It comments on a passage. No agent can be asked from here, so the comment only records.
      await block.locator('[contenteditable="true"]').selectText();
      await page.getByTestId('selection-ask').click();
      const dialog = page.getByRole('dialog', { name: 'Annotate selection' });
      await (await annotationInput(dialog)).fill('Why today?');
      await dialog.getByRole('button', { name: 'Comment', exact: true }).click();
      await expect
        .poll(() => JSON.stringify(colab('threads', created.pageId)), { timeout: 30_000 })
        .toContain('Why today?');

      // Sharing, storage, jobs and this machine's settings are not there.
      const mount = `${prefix}/x/colab/`;
      expect(await status(page, `${mount}api/pages`)).toBe(200);
      for (const route of ['api/management', 'api/storage', 'api/work-activity'])
        expect(await status(page, `${mount}${route}`, 'POST'), route).toBe(403);
      for (const route of ['/remote/', '/settings', '/digest', `${prefix}/x/-/limits`])
        expect(await status(page, route), route).toBe(404);

      // The bare address leads to Colab, and the page's shell knows this machine's name.
      const typed = await context.newPage();
      await typed.goto(ORIGIN);
      expect(new URL(typed.url()).pathname).toBe('/colab/');
      await typed.close();
      expect(
        await page.evaluate(
          async (url) =>
            ((await (await fetch(url)).json()) as { machineName?: string }).machineName,
          `${prefix}/x/-/shell`,
        ),
      ).toBe('desk');

      // Remote starts again at the same address, and a reload signs in by itself. The paragraph
      // now also shows the number of its comment, so its name tells the text.
      const edited = 'paragraph: Ship it. Today.';
      await door.colab.stop();
      await door.remote.stop();
      door = await startDoor(world, port, network);
      await page.reload();
      await expect(block).toHaveAccessibleName(edited, { timeout: 30_000 });
      await expect(page.getByRole('img', { name: 'A dot' })).toHaveJSProperty('naturalWidth', 1);

      // An owner browser that nobody confirmed here gets nothing of Colab.
      const tablet = await elsewhere(world, proxy);
      await enroll(world, tablet, 'Tablet', false);
      const other = await tablet.newPage();
      await other.goto(`${ORIGIN}${created.path}`);
      await expect.poll(() => status(other, `${prefix}/x/-/shell`)).toBe(200);
      expect(await status(other, `${mount}api/pages`)).toBe(404);
      expect(await status(other, `${mount}assets/colab-module.js`)).toBe(404);
      await expect(other.locator('[data-block-id]')).toHaveCount(0);

      // Removing the device ends its open page and its access.
      const { machines } = members(world, 'machines', memberId) as {
        machines: { clientId: string }[];
      };
      const socket = page.evaluate(
        (address) =>
          new Promise<string>((resolve) => {
            const open = new WebSocket(address, 'colab-sync-v2');
            open.onopen = () => (document.documentElement.dataset.probe = 'open');
            open.onclose = () => resolve('closed');
          }),
        `wss://${NAME}${mount}sync`,
      );
      await expect(page.locator('html')).toHaveAttribute('data-probe', 'open');
      members(world, 'remove-machine', machines[0]!.clientId);
      expect(await socket).toBe('closed');
      expect(await status(page, `${mount}api/pages`)).toBe(404);
      await page.reload();
      await expect(page.locator('[data-block-id]')).toHaveCount(0);
      expect(stored()).toBe('Ship it. Today.');

      // The owner works on with a new key in another browser. After one more start of Remote the
      // old key, which is still in the first browser, signs in no more.
      const fresh = await elsewhere(world, proxy);
      await enroll(world, fresh, 'New laptop', true);
      await door.colab.stop();
      await door.remote.stop();
      await startDoor(world, port, network);
      const signIn = page.waitForResponse((response) =>
        response.url().endsWith(`${prefix}/append`),
      );
      await page.goto(`${ORIGIN}${created.path}`);
      expect(await refusal(await signIn)).toBe('REMOTE_DEVICE_REVOKED');
      expect(await status(page, `${mount}api/pages`)).toBe(404);
      await expect(page.locator('[data-block-id]')).toHaveCount(0);
      const renewedPage = await fresh.newPage();
      await renewedPage.goto(`${ORIGIN}${created.path}`);
      await expect(renewedPage.locator(`[data-block-id="${paragraph}"]`)).toHaveAccessibleName(
        edited,
        { timeout: 30_000 },
      );

      // A new invitation is how a browser gets a new key. The removed one stays without access.
      const again = await enroll(world, context, 'Laptop again', true);
      await page.goto(`${ORIGIN}${created.path}`);
      await expect(block).toHaveAccessibleName(edited, { timeout: 30_000 });
      const renewed = members(world, 'machines', again) as { machines: { clientId: string }[] };
      expect(renewed.machines.map((machine) => machine.clientId)).not.toContain(
        machines[0]!.clientId,
      );
    },
    undefined,
    { networkColab: true },
  );
});

test('a browser that is removed while it sends a file stays out, also after a change to an ordinary build', async () => {
  await withWorld(
    async (world) => {
      const { proxy, network } = await standIn(world);
      const port = await freePort();
      let door = await startDoor(world, port, network);
      const restart = async () => {
        await door.colab.stop();
        await door.remote.stop();
        door = await startDoor(world, port, network);
      };
      const prefix = new URL(door.address).pathname;
      const mount = `${prefix}/x/colab/`;
      const colab = (...args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
      // The Files panel adds to a page of HTML only (#9447).
      const created = createPage(world, 'Plan', '<h1>Ship it.</h1>');
      const content = (page: Page) =>
        page.frameLocator('iframe').getByRole('heading', { name: 'Ship it.' });
      const stored = () =>
        (colab('page', 'read', created.pageId) as { meta: { attachments?: unknown[] } }).meta
          .attachments ?? [];
      const signedIn = async (page: Page) => {
        await page.goto(`${ORIGIN}${created.path}`);
        await expect(content(page)).toBeVisible({ timeout: 30_000 });
      };

      const addFile = async (page: Page) => {
        await (await pageAction(page, 'Files')).click();
        const panel = page.getByTestId('files-panel');
        const buffer = Buffer.alloc(150 * 1024, 'a');
        await panel
          .getByLabel(text.filesChoose, { exact: true })
          .setInputFiles([{ name: 'notes.txt', mimeType: 'text/plain', buffer }]);
        await panel.getByRole('button', { name: text.filesAdd, exact: true }).click();
      };

      // A confirmed browser, which goes on after a restart. Its file stops after the first part.
      const context = await elsewhere(world, proxy);
      let parts = 0;
      let commits = 0;
      const waiting: (() => void)[] = [];
      await context.routeWebSocket(/\/sync/, (tab) => {
        const server = tab.connectToServer();
        tab.onMessage((message) => {
          const frame = JSON.parse(String(message)) as { request?: { method: string } };
          const method = frame.request?.method;
          if (method === 'commit') commits++;
          if (method === 'part' && ++parts > 1) waiting.push(() => server.send(message));
          else server.send(message);
        });
      });
      const memberId = await enroll(world, context, 'Laptop', true);
      const page = await context.newPage();
      await signedIn(page);
      await restart();
      await page.reload();
      await signedIn(page);

      await addFile(page);
      await expect.poll(() => waiting.length, { timeout: 30_000 }).toBeGreaterThan(0);

      // The removal ends the transfer: what was on its way arrives nowhere.
      const cookies = await context.cookies();
      expect(cookies.length).toBeGreaterThan(0);
      const { machines } = members(world, 'machines', memberId) as {
        machines: { clientId: string }[];
      };
      members(world, 'remove-machine', machines[0]!.clientId);
      for (const send of waiting) send();
      await expect.poll(() => status(page, `${mount}api/pages`)).toBe(404);
      await expect(content(page)).toHaveCount(0);
      expect(commits).toBe(0);
      expect(stored()).toEqual([]);

      // The old key and the old cookie, each tried alone. The pairing page is there in every build.
      const join = `${ORIGIN}${prefix}/join`;
      const own = [`${mount}api/pages`, `${mount}assets/colab-module.js`];
      const refused = async () => {
        const visit = await context.newPage();
        await visit.goto(join);
        expect(await signIn(visit)).toBe('revoked');
        for (const route of own) expect(await status(visit, route), route).toBe(404);
        await visit.close();
        const copy = await elsewhere(world, proxy);
        await copy.addCookies(cookies);
        const thief = await copy.newPage();
        await thief.goto(join);
        for (const route of own) expect(await status(thief, route), route).toBe(404);
        expect(await status(thief, `${prefix}/x/-/shell`)).not.toBe(200);
        await copy.close();
      };

      // A new key works on, also with the same file, and only that one.
      const fresh = await elsewhere(world, proxy);
      await enroll(world, fresh, 'New laptop', true);
      const renewed = await fresh.newPage();
      await signedIn(renewed);
      await addFile(renewed);
      await expect.poll(() => stored().length, { timeout: 30_000 }).toBe(1);
      await refused();

      // An ordinary build at the same address knows the new key, and shows nobody Colab.
      await door.colab.stop();
      await door.remote.stop();
      world.replaceRemote(resolveBinaries().remote);
      door = await startDoor(world, port, network);
      await renewed.goto(join);
      expect(await signIn(renewed)).toBe('signed in');
      expect(await status(renewed, `${prefix}/x/-/shell`)).toBe(200);
      for (const route of [...own, '/colab/', created.path])
        expect(await status(renewed, route), route).toBe(404);
      await refused();
    },
    undefined,
    { networkColab: true },
  );
});
