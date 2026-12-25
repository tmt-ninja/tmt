import fs from 'node:fs';
import path from 'node:path';
import { chromium, expect, test, type BrowserContext, type Page } from '@playwright/test';
import { annotationInput, freePort, run } from './harness/ask.js';
import { startDoor } from './harness/browser.js';
import { textEnd } from './harness/structured-page.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import { resolveNetworkColab, type AcceptanceWorld } from './harness/world.js';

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

/** A browser on the other machine enrolls as the owner. With `confirm`, the owner compares the
 * four words on this machine. */
async function enroll(
  world: AcceptanceWorld,
  proxy: { address: string; spki: string },
  name: string,
  confirm: boolean,
): Promise<{ context: BrowserContext; memberId: string }> {
  const browser = await chromium.launch({
    args: [
      `--host-resolver-rules=MAP ${NAME}:443 ${proxy.address}, MAP * ~NOTFOUND`,
      `--ignore-certificate-errors-spki-list=${proxy.spki}`,
    ],
  });
  world.onDispose(() => browser.close());
  const invite = members(
    world,
    'invite',
    name,
    '--role',
    'owner',
    ...(confirm ? ['--confirm'] : []),
  ) as { inviteId: string; memberId: string; url: string };
  const context = await browser.newContext();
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
  return { context, memberId: invite.memberId };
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

test('the owner works on a page from another machine, until the device is removed', async () => {
  await withWorld(
    async (world) => {
      const backend = `127.0.0.1:${await freePort()}`;
      const fixture = world.spawn('serve-proxy', resolveNetworkColab().proxy, [NAME, backend]);
      const proxy = (await fixture.event((value) => typeof value.spki === 'string')) as {
        address: string;
        spki: string;
      };
      const network = ['--listen', backend, '--public-origin', ORIGIN];
      network.push('--tls', 'proxy', '--proxy-peers', '127.0.0.1/32');
      const door = await startDoor(world, await freePort(), network);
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
      const { context, memberId } = await enroll(world, proxy, 'Laptop', true);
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
      for (const route of ['/', '/remote/', '/settings', '/digest', `${prefix}/x/-/limits`])
        expect(await status(page, route), route).toBe(404);

      // An owner browser that nobody confirmed here gets nothing of Colab.
      const unconfirmed = await enroll(world, proxy, 'Tablet', false);
      const other = await unconfirmed.context.newPage();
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
    },
    undefined,
    { networkColab: true },
  );
});
