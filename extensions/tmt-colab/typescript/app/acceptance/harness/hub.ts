import { chromium, expect, type Browser, type BrowserContext, type Page } from '@playwright/test';
import { textEnd } from './structured-page.js';

/**
 * One guest on one shared page of a hub (#8764), from two browsers that reach it over HTTPS only.
 * The native spec and the container's hosted proof run this same scenario; they differ in how they
 * start a hub and run its commands.
 */
export interface Hub {
  /** The public HTTPS origin, which the stand-in for `tailscale serve` answers. */
  origin: string;
  proxy: { address: string; spki: string };
  /** `/r/<prefix>`. */
  prefix: string;
  /** Runs one command at the hub's own terminal; its JSON answer. */
  remote(...args: string[]): Record<string, unknown>;
  colab(...args: string[]): Record<string, unknown>;
  /** Ends the hub's processes and starts them again on the same folder. */
  restart(): Promise<void>;
  onDispose(close: () => Promise<void>): void;
}

/** One person's own browser: another process and another profile than anyone else's. */
async function profile(hub: Hub): Promise<BrowserContext> {
  const name = new URL(hub.origin).host;
  const browser: Browser = await chromium.launch({
    args: [
      `--host-resolver-rules=MAP ${name}:443 ${hub.proxy.address}, MAP * ~NOTFOUND`,
      `--ignore-certificate-errors-spki-list=${hub.proxy.spki}`,
    ],
  });
  hub.onDispose(() => browser.close());
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
  // A step that cannot happen fails by itself, and not as the whole test's timeout.
  context.setDefaultTimeout(30_000);
  return context;
}

async function join(page: Page, url: string, name: string) {
  await page.goto(url);
  await expect(page.getByRole('heading', { name: 'Join with this browser' })).toBeVisible();
  await expect(page.getByText('Ready to join', { exact: true })).toBeVisible();
  await page.getByLabel('Device name').fill(name);
  await page.getByRole('button', { name: 'Join', exact: true }).click();
}

/** The status of a request with the browser's own cookie. */
const status = (page: Page, target: string, body?: unknown) =>
  page.evaluate(
    async ([url, sent]) =>
      (
        await fetch(url as string, {
          ...(sent !== undefined && {
            method: 'POST',
            body: JSON.stringify(sent),
            headers: { 'content-type': 'application/json' },
          }),
        })
      ).status,
    [target, body] as const,
  );

/** A socket of the browser's own session. `closed` resolves to the time it ended. */
async function watchSocket(page: Page, hub: Hub, route: string, protocol: string) {
  const closed = page.evaluate(
    ([url, spoken]) =>
      new Promise<number>((resolve) => {
        const socket = new WebSocket(url!, spoken);
        socket.onopen = () => (document.documentElement.dataset.probe = 'open');
        socket.onclose = () => resolve(Date.now());
      }),
    [`${hub.origin.replace('https:', 'wss:')}${hub.prefix}/x/colab/${route}`, protocol],
  );
  await expect(page.locator('html')).toHaveAttribute('data-probe', 'open');
  return { closed };
}

async function append(page: Page, block: string, text: string) {
  const target = page.locator(`[data-block-id="${block}"]`);
  await target.click();
  await target.locator('[contenteditable="true"]').press(textEnd);
  await page.keyboard.insertText(text);
}

export async function oneGuestOnOnePage(
  hub: Hub,
  capture?: (page: Page, name: string) => Promise<void>,
) {
  const mount = `${hub.prefix}/x/colab/`;
  const looks = async (page: Page, name: string) => {
    if (!capture) return;
    for (const width of [1440, 390])
      for (const colorScheme of ['light', 'dark'] as const) {
        await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
        await page.emulateMedia({ colorScheme });
        await page.waitForTimeout(400);
        await capture(page, `${name}-${width}-${colorScheme}`);
      }
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.emulateMedia({ colorScheme: null });
    await page.waitForTimeout(400);
  };
  const text = (page: Page, block: string) => page.locator(`[data-block-id="${block}"]`);
  const refused = async (page: Page, wanted: number, routes: readonly string[], body?: unknown) => {
    for (const route of routes) expect(await status(page, route, body), route).toBe(wanted);
  };

  // The owner's laptop joins and compares its words at the hub's terminal. That lets it read and
  // edit. It manages pages only after a second command for this one device.
  const laptop = await profile(hub);
  // Over a slow connection the page's decoder arrives late. The page waits for it and opens.
  let late = 0;
  await laptop.route(/\/module-fold\.js$/, async (route) => {
    if (late++ === 0) await new Promise((resolve) => setTimeout(resolve, 3_000));
    await route.continue();
  });
  const owner = await laptop.newPage();
  const invite = hub.remote('members', 'invite', 'Pat', '--role', 'owner', '--confirm') as {
    inviteId: string;
    url: string;
  };
  await join(owner, invite.url, 'Laptop');
  await expect(owner.locator('#words')).toHaveText(/^\S+ \S+ \S+ \S+$/);
  const words = (await owner.locator('#words').innerText()).split(' ');
  await expect
    .poll(() => {
      try {
        return hub.remote('members', 'confirm', invite.inviteId, ...words).confirmed;
      } catch (error) {
        return String(error);
      }
    })
    .toBe(true);
  await owner.waitForURL(`${hub.origin}/colab/**`, { timeout: 30_000 });
  await expect(
    owner.getByText('No pages', { exact: false }).or(owner.locator('main')).first(),
  ).toBeVisible();
  expect(await status(owner, `${mount}api/management`, {})).toBe(403);
  await expect(owner.getByRole('button', { name: 'New page' })).toHaveCount(0);
  hub.remote('members', 'manage', invite.inviteId, 'on');
  await owner.reload();
  await owner.getByRole('button', { name: 'New page' }).first().click();
  const making = owner.getByRole('dialog', { name: 'New page' });
  await making.getByLabel('Title').fill('Launch plan');
  await making.getByRole('button', { name: 'Create page' }).click();
  await expect(making).toBeHidden({ timeout: 30_000 });
  const { pages } = hub.colab('ls') as { pages: { pageId: string; title: string }[] };
  expect(pages.map((page) => page.title)).toEqual(['Launch plan']);
  const pageId = pages[0]!.pageId;
  const [block] = hub.colab('block', 'insert', pageId, '--type', 'paragraph', '--text', 'Ship it.')
    .blockIds as [string];
  const other = hub.colab('page', 'create', '--title', 'Private', '--structured', '--no-open') as {
    pageId: string;
  };
  await expect(text(owner, block)).toHaveText('Ship it.', { timeout: 30_000 });
  expect(late).toBeGreaterThan(0);

  // The owner invites Sam from the page. Sam opens the link in another browser.
  const share = async () => {
    await owner.getByRole('button', { name: 'More', exact: true }).click();
    await owner.getByRole('menuitem', { name: 'Manage page' }).click();
    // The dialog's own words say why there is no invitation, if there is none.
    await expect(owner.getByRole('dialog', { name: 'Launch plan' })).toContainText(
      /Create invite link|Remove…/,
      {
        timeout: 20_000,
      },
    );
    return owner.getByRole('region', { name: 'People' });
  };
  const people = await share();
  await looks(owner, 'owner-share');
  await expect(owner.getByRole('button', { name: /^Delete page/ })).toHaveCount(0);
  await people.getByLabel('Name').fill('Sam');
  await people.getByRole('button', { name: 'Create invite link' }).click();
  const link = await people.getByRole('textbox', { name: 'Share link' }).inputValue();
  expect(link).toMatch(new RegExp(`^${hub.origin}${hub.prefix}/join#`));
  await owner.keyboard.press('Escape');
  await expect(owner.getByRole('dialog', { name: 'Launch plan' })).toHaveCount(0);
  const sams = await profile(hub);
  const guest = await sams.newPage();
  await guest.goto(link);
  await expect(guest.getByRole('button', { name: 'Join', exact: true })).toBeVisible();
  await looks(guest, 'join');
  await join(guest, link, 'Sam’s laptop');
  await expect(text(guest, block)).toHaveText('Ship it.', { timeout: 30_000 });
  await looks(guest, 'guest-joined');
  expect(hub.remote('members', 'guests').guests).toEqual([
    {
      memberId: expect.any(String),
      name: 'Sam',
      joined: true,
      invitedBy: { clientId: invite.inviteId, name: 'Laptop' },
    },
  ]);

  // The link worked once, for one browser.
  const stranger = await (await profile(hub)).newPage();
  await stranger.goto(link);
  await expect(
    stranger.getByText('This invitation is unavailable. Ask the owner for a new link.'),
  ).toBeVisible({ timeout: 30_000 });
  await expect(stranger.getByRole('button', { name: 'Join', exact: true })).toBeHidden();
  await refused(stranger, 404, [mount, `${mount}api/pages`, `${mount}assets/colab-module.js`]);

  // Both edit, and each sees the other's change. The guest comments.
  await append(guest, block, ' Today.');
  await expect(text(owner, block)).toHaveText('Ship it. Today.', { timeout: 30_000 });
  await append(owner, block, ' At noon.');
  await expect(text(guest, block)).toHaveText('Ship it. Today. At noon.', { timeout: 30_000 });
  await text(guest, block).hover();
  await guest.locator('[data-grip]').first().click();
  await guest
    .getByRole('menu', { name: 'Block actions' })
    .getByRole('menuitem', { name: /^Comment/ })
    .click();
  await guest.getByRole('combobox', { name: 'Message' }).fill('Noon works for me.');
  await guest.getByRole('button', { name: 'Send comment' }).click();
  await expect
    .poll(() => JSON.stringify(hub.colab('threads', pageId)), { timeout: 30_000 })
    .toContain('Noon works for me.');
  // From here on the block carries the comment's number, for both of them.
  for (const page of [owner, guest])
    await expect(
      text(page, block).getByRole('button', { name: 'Open comment 1', exact: true }),
    ).toBeVisible({ timeout: 30_000 });

  // Nothing else is there: no other page, no list, no management, no settings, no agents, no jobs.
  await refused(guest, 403, [
    `${mount}api/pages`,
    `${mount}api/templates`,
    `${mount}api/session`,
    `${mount}api/summary/${other.pageId}`,
  ]);
  await refused(guest, 403, [`${mount}api/management`, `${mount}api/storage`], {});
  for (const page of [guest, owner]) {
    await refused(page, 404, ['/', '/remote/', '/settings', '/digest', `${hub.prefix}/x/-/limits`]);
    await refused(page, 404, [`${hub.prefix}/x/-/digest/24h`]);
  }
  await refused(owner, 403, [`${mount}api/storage`, `${mount}api/work-activity`], {});

  // A restart is not a removal: both browsers sign in again by themselves.
  await hub.restart();
  await append(owner, block, ' Again.');
  // Each place in turn, so that a failure says where the words stopped.
  await expect(text(owner, block)).toHaveText('1Ship it. Today. At noon. Again.');
  await expect
    .poll(() => JSON.stringify(hub.colab('block', 'ls', pageId)), { timeout: 60_000 })
    .toContain('Again.');
  await expect(text(guest, block)).toHaveText('1Ship it. Today. At noon. Again.', {
    timeout: 60_000,
  });
  await expect(guest.getByText('Your access has ended')).toHaveCount(0);
  // The address of the invitation, without its code, is the way back in.
  await guest.goto(`${hub.origin}${hub.prefix}/join`);
  await expect(text(guest, block)).toHaveText('1Ship it. Today. At noon. Again.', {
    timeout: 30_000,
  });

  // The owner removes Sam. Sam's open connections end within a second.
  const sam = await watchSocket(guest, hub, 'api/guest', 'colab-guest-v1');
  const removing = await share();
  await removing.getByRole('button', { name: 'Remove…' }).click();
  const asked = Date.now();
  await removing.getByRole('button', { name: 'Remove', exact: true }).click();
  expect((await sam.closed) - asked).toBeLessThan(1_000);
  await expect(guest.getByRole('heading', { name: 'Your access has ended' })).toBeVisible({
    timeout: 30_000,
  });
  await expect(guest.locator('[data-block-id]')).toHaveCount(0);
  await looks(guest, 'guest-removed');
  await expect(removing.getByLabel('Name')).toBeVisible({ timeout: 30_000 });
  await owner.keyboard.press('Escape');
  await expect(owner.getByRole('dialog', { name: 'Launch plan' })).toHaveCount(0);
  const outside = async () => {
    // Colab refuses at once; the door does too when Remote has revoked the member.
    await expect.poll(() => status(guest, `${mount}api/pages`), { timeout: 30_000 }).toBe(404);
    await refused(guest, 404, [mount, `${mount}api/guest`]);
    await guest.goto(`${hub.origin}${hub.prefix}/join`);
    await expect(
      guest.getByText('Your access has ended. Ask the owner for a new link.'),
    ).toBeVisible({ timeout: 30_000 });
  };
  await outside();
  await hub.restart();
  await outside();

  // Taking the right back ends the owner's sessions within a second. Reading goes on.
  await expect.poll(() => status(owner, `${mount}api/session`), { timeout: 30_000 }).toBe(200);
  const pat = await watchSocket(owner, hub, 'sync', 'colab-sync-v2');
  const taken = Date.now();
  hub.remote('members', 'manage', invite.inviteId, 'off');
  expect((await pat.closed) - taken).toBeLessThan(1_000);
  await owner.goto(`${hub.origin}/colab/`);
  await expect.poll(() => status(owner, `${mount}api/pages`), { timeout: 30_000 }).toBe(200);
  await refused(owner, 403, [`${mount}api/management`], {});
}
