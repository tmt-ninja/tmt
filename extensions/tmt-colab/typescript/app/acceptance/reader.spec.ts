import { readerAction } from '../test/page-actions.js';
import { rgb, tokens } from '../e2e/tokens.js';
import { createPrivateKey, createPublicKey, randomBytes, randomUUID } from 'node:crypto';
import { request } from 'node:http';
import {
  binary,
  decodeHeader,
  deriveSpaceId,
  digest,
  encodeBinary,
  Envelope,
  MAX_ENVELOPE_BYTES,
  payload,
  statement,
  strictJson,
  text,
} from '@tmt/colab-client';
import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { mkdir, writeFile } from 'node:fs/promises';
import path from 'node:path';
import { expect, test } from '@playwright/test';
import { openReaderLink, restartColab, pairBrowser, startDoor } from './harness/browser.js';
import { text as copy } from '../src/strings.js';
import { patchArgs, createPage, freePort, run } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import type { AcceptanceWorld } from './harness/world.js';

// #1545 read-only share link. The page, the link and Reset are the real owner commands; the
// reader is a Chromium profile that never paired with the door.

test.afterEach(disposeActiveWorlds);

const colab = (world: AcceptanceWorld, args: string[], input?: string) =>
  JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input)) as Record<
    string,
    unknown
  >;

/** Link-device rows in the owner store: one per link, however often it is opened. */
const deviceRows = (world: AcceptanceWorld) =>
  Number(
    execFileSync(
      'sqlite3',
      [path.join(world.dataRoot, 'colab', 'space.db'), 'SELECT count(*) FROM devices'],
      { encoding: 'utf8' },
    ).trim(),
  );

/** The owner's root public key, which a reader link carries as `root` (the key derives the space). */
const ownerRoot = (world: AcceptanceWorld) => {
  const seed = readFileSync(path.join(world.dataRoot, 'colab', 'owner.key'));
  const pkcs8 = Buffer.concat([Buffer.from('302e020100300506032b657004220420', 'hex'), seed]);
  const key = createPrivateKey({ key: pkcs8, format: 'der', type: 'pkcs8' });
  return createPublicKey(key).export({ format: 'jwk' }).x!;
};

/** The seed is the one secret in a reader link; it lives in the fragment only. */
const seedOf = (readerPath: string) => new URLSearchParams(readerPath.split('#')[1]).get('seed')!;

test('an unpaired reader draws the shipped design system like the owner', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const created = createPage(
      world,
      'Release review',
      '<meta name="tmt-ds" content="tmt-gui"><h1>Release review</h1><tmt-ui-button>Approve release</tmt-ui-button>',
    );
    colab(world, ['share', 'mode', created.pageId, 'link', '--yes']);
    const link = colab(world, ['share', 'link', 'add', created.pageId, '--yes']);
    const reader = await openReaderLink(world, door, String(link.readerPath), 'design-reader');
    const owner = await pairBrowser(world, 'design-owner');
    await owner.page.goto(new URL(created.path, door.address).href);
    const captures = process.env.COLAB_READER_CAPTURE_DIR;
    if (captures) await mkdir(captures, { recursive: true });
    for (const width of [1440, 390]) {
      for (const theme of ['light', 'dark'] as const) {
        const styles = [];
        for (const [name, page] of [
          ['owner', owner.page],
          ['reader', reader.page],
        ] as const) {
          await page.setViewportSize({ width, height: 900 });
          await page.emulateMedia({ colorScheme: theme });
          await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
          const frame = page.frameLocator('iframe');
          const button = frame.getByRole('button', { name: 'Approve release' });
          await expect(button).toBeVisible();
          // Theme switches animate ink and fill. Compare the settled paint in each frame.
          await expect(button).toHaveCSS(
            'background-color',
            rgb(tokens.browser.color['accent-fill'][theme]),
          );
          await expect(button).toHaveCSS('color', rgb(tokens.browser.color['on-accent'][theme]));
          styles.push(
            await button.evaluate((node) => {
              const style = getComputedStyle(node);
              return [style.backgroundColor, style.color, style.paddingInlineStart];
            }),
          );
          if (captures)
            await page.screenshot({ path: path.join(captures, `${name}-${width}-${theme}.png`) });
        }
        expect(styles[1]).toEqual(styles[0]);
      }
    }
    // #6969: open a desktop capture through the shipped HTML image block in the phone reader.
    await test.step('the unpaired reader fits a wide image and can inspect its original pixels', async () => {
      await reader.page.setViewportSize({ width: 390, height: 844 });
      const png = path.join(world.root, 'release-review.png');
      await owner.page.setViewportSize({ width: 1440, height: 900 });
      await owner.page.screenshot({ path: png, scale: 'css', animations: 'disabled' });
      const { attachment } = colab(world, ['attachment', 'attach', created.pageId, png]) as {
        attachment: { attachmentId: string };
      };
      const images = JSON.stringify([
        { src: `colab-attachment:${attachment.attachmentId}`, alt: 'Desktop review' },
      ]);
      colab(
        world,
        patchArgs(world, created.pageId, ['--file', '-']),
        `<meta name="tmt-ds" content="tmt-gui"><tmt-ui-image-block images='${images}'></tmt-ui-image-block>`,
      );
      const frame = reader.page.frameLocator('iframe');
      const open = frame.getByRole('button', { name: 'Image 1: open viewer' });
      await expect(open.locator('img')).toHaveJSProperty('naturalWidth', 1440);
      await open.click();
      const viewer = frame.getByRole('dialog', { name: 'Desktop review' });
      const image = viewer.getByAltText('Desktop review');
      await expect(image).toBeInViewport({ ratio: 0.99 });
      await expect(image).toHaveJSProperty('naturalWidth', 1440);
      const drawnWidth = async () => (await image.boundingBox())?.width;
      await expect.poll(drawnWidth).toBeLessThanOrEqual(390);
      await viewer.getByRole('button', { name: 'Actual size' }).click();
      await expect.poll(drawnWidth).toBeCloseTo(1440, 0);
      await reader.page.keyboard.press('Escape');
      await expect(viewer).toHaveCount(0);
      await expect(open).toBeFocused();
    });
    const read = colab(world, ['page', 'read', created.pageId]);
    colab(
      world,
      patchArgs(world, created.pageId, [
        '--file',
        '-',
        '--expected-revision',
        String(read.revision),
      ]),
      '<meta name="tmt-ds" content="team-kit"><p>Team mockup</p>',
    );
    await expect(reader.page.frameLocator('iframe').getByRole('alert')).toHaveText(
      'This page uses a design system that is not included in the share.',
    );
  });
});

test('reader link: opens unpaired, shows live edits read-only, and ends on Reset', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const longBody = Array.from(
      { length: 48 },
      (_, index) =>
        `<p style="min-height:54px">Reader paragraph ${index + 1}. The browser window scrolls beneath the Colab bar.</p>`,
    ).join('');
    const created = createPage(
      world,
      'Reader acceptance',
      `<h1 id="text">First text</h1><a href="#target">Jump to reader anchor</a>${longBody}<h2 id="target">Reader anchor</h2><div style="height:900px"></div>`,
    );
    colab(world, ['share', 'mode', created.pageId, 'link', '--yes']);
    const baseline = deviceRows(world);
    const added = colab(world, ['share', 'link', 'add', created.pageId, '--yes']);
    // Link creation keeps its derived devices, one per transport, before any reader opens it.
    expect(deviceRows(world)).toBe(baseline + 2);
    const readerPath = added.readerPath as string;
    expect(readerPath.startsWith(`/read/${added.linkId}#v=1&`)).toBe(true);
    const printed = new URLSearchParams(readerPath.split('#')[1]);
    expect([...printed.keys()].sort()).toEqual(
      ['link', 'page', 'rev', 'role', 'root', 'seed', 'space', 'st', 'v'].sort(),
    );
    expect(printed.get('root')).toBe(ownerRoot(world));
    expect(printed.get('role')).toBe('viewer');

    // An unpaired profile gets the reader entry but no owner file.
    const owner = await fetch(`${door.address}/x/colab/index.html`);
    expect(owner.status).toBe(403);

    const subscriptions: string[] = [];
    const reader = await openReaderLink(world, door, readerPath, 'reader-one', (page) => {
      page.on('websocket', (socket) => {
        if (!new URL(socket.url()).pathname.endsWith('/sync')) return;
        socket.on('framesent', ({ payload }) => {
          if (typeof payload !== 'string') return;
          const frame = JSON.parse(payload) as { type?: string; page?: string; cursors?: unknown };
          if (frame.type === 'subscribe') {
            expect(frame.cursors).toEqual([]);
            if (frame.page) subscriptions.push(frame.page);
          }
        });
      });
    });
    await expect.poll(() => subscriptions).toEqual([created.pageId]);
    await expect(reader.page).toHaveTitle('Work');
    const frame = reader.page.frameLocator('iframe');
    await expect(frame.locator('#text')).toHaveText('First text', { timeout: 30_000 });
    const element = reader.page.locator('iframe');
    await expect.poll(async () => (await element.boundingBox())?.height ?? 0).toBeGreaterThan(3000);
    await expect(element).toHaveAttribute('scrolling', 'no');
    await expect
      .poll(() =>
        frame.locator('html').evaluate((node) => node.scrollHeight <= node.clientHeight + 1),
      )
      .toBe(true);
    const captures = process.env.COLAB_READER_CAPTURE_DIR;
    if (captures) await mkdir(captures, { recursive: true });
    for (const width of [1440, 390]) {
      await reader.page.setViewportSize({ width, height: 900 });
      for (const theme of ['light', 'dark'] as const) {
        await reader.page.evaluate(
          (value) => (document.documentElement.dataset.theme = value),
          theme,
        );
        await expect
          .poll(async () => (await element.boundingBox())?.height ?? 0)
          .toBeGreaterThan(3000);
        const frameBox = await element.boundingBox();
        const contentWidth = await reader.page.evaluate(() => document.documentElement.clientWidth);
        expect(frameBox?.x).toBe(0);
        expect(Math.abs((frameBox?.width ?? 0) - contentWidth)).toBeLessThan(1);
        await reader.page.evaluate(() => window.scrollTo(0, 0));
        await expect.poll(() => reader.page.evaluate(() => window.scrollY)).toBe(0);
        await expect(reader.page.locator('.tmt-ui-header')).toBeInViewport();
        if (captures)
          await reader.page.screenshot({ path: `${captures}/reader-${width}-${theme}-top.png` });
        await reader.page.evaluate(() => window.scrollTo(0, 1800));
        await expect.poll(() => reader.page.evaluate(() => window.scrollY)).toBeGreaterThan(1000);
        await expect(reader.page.locator('.tmt-ui-header')).toBeInViewport();
        expect(
          Math.abs((await reader.page.locator('.tmt-ui-header').boundingBox())?.y ?? Infinity),
        ).toBeLessThan(1);
        expect(
          await frame.locator('html').evaluate((node) => node.ownerDocument.defaultView!.scrollY),
        ).toBe(0);
        if (captures)
          await reader.page.screenshot({
            path: `${captures}/reader-${width}-${theme}-scrolled.png`,
          });
      }
    }
    await reader.page.setViewportSize({ width: 1280, height: 900 });
    await reader.page.evaluate(() => {
      document.documentElement.dataset.theme = 'light';
      window.scrollTo(0, 0);
    });
    const frameWidth = (await element.boundingBox())?.width;
    // The frame re-measures its content after the width change: read the height once it holds
    // across a few frames, not mid-resize.
    const settledHeight = () =>
      reader.page.evaluate(async () => {
        const read = () => document.documentElement.scrollHeight;
        const before = read();
        for (let i = 0; i < 6; i++) await new Promise((done) => requestAnimationFrame(done));
        return before === read() ? before : -1;
      });
    await expect.poll(settledHeight).toBeGreaterThan(0);
    const pageHeight = await settledHeight();
    await (await readerAction(reader.page, 'Info')).click();
    await expect(reader.page.getByText('You are reading a shared page.')).toBeVisible();
    expect((await element.boundingBox())?.width).toBe(frameWidth);
    expect(await reader.page.evaluate(() => document.documentElement.scrollHeight)).toBe(
      pageHeight,
    );
    await reader.page.getByRole('button', { name: 'Close Info', exact: true }).click();
    await frame.getByRole('link', { name: 'Jump to reader anchor' }).click();
    await expect.poll(() => reader.page.evaluate(() => window.scrollY)).toBeGreaterThan(2000);
    expect(
      await frame.locator('html').evaluate((node) => node.ownerDocument.defaultView!.scrollY),
    ).toBe(0);
    await reader.page.evaluate(() => window.scrollTo(0, 0));
    // The fragment left the address bar, and the page offers no write or Ask control.
    expect(await reader.page.evaluate(() => location.hash)).toBe('');
    await expect(reader.page.getByText('Read-only').first()).toBeVisible();
    await expect(reader.page.locator('textarea, [data-testid=ask-action]')).toHaveCount(0);

    // A live edit by the owner's agent reaches the reader.
    const read = colab(world, ['page', 'read', created.pageId]);
    colab(
      world,
      patchArgs(world, created.pageId, [
        '--file',
        '-',
        '--expected-revision',
        read.revision as string,
      ]),
      '<h1 id="text">Second text</h1>',
    );
    await expect(frame.locator('#text')).toHaveText('Second text', { timeout: 30_000 });
    await expect
      .poll(async () => (await element.boundingBox())?.height ?? Infinity)
      .toBeLessThan(1100);

    await reader.page.reload();
    await expect(reader.page.getByRole('alert')).toContainText(copy.readerMissing);
    await reader.page.goto(new URL(readerPath, door.address).href);
    await expect(frame.locator('#text')).toHaveText('Second text');
    expect(await reader.page.evaluate(() => location.hash)).toBe('');

    // Re-opening the same link in more browsers presents the same derived device: no new row.
    for (const name of ['reader-again-1', 'reader-again-2']) {
      const again = await openReaderLink(world, door, readerPath, name);
      await expect(again.page.frameLocator('iframe').locator('#text')).toHaveText('Second text', {
        timeout: 30_000,
      });
    }
    expect(deviceRows(world)).toBe(baseline + 2);

    // The seed never left the browser: no request URL or body carries it.
    const seed = seedOf(readerPath);
    expect(
      reader.requests.filter((r) => r.url.includes(seed) || (r.body ?? '').includes(seed)),
    ).toEqual([]);

    // A link printed before `root` and `role` existed says so, and tells the viewer what to ask for.
    const older = await openReaderLink(
      world,
      door,
      readerPath.replace(/&root=[^&]*&role=viewer$/, ''),
      'reader-older',
    );
    await expect(
      older.page.getByRole('heading', { name: 'Link out of date', level: 2 }),
    ).toBeVisible({
      timeout: 30_000,
    });
    await expect(older.page.getByText('tmt colab share link reset')).toBeVisible();
    expect(older.requests.filter((r) => r.url.includes('/api/'))).toEqual([]);

    // Reset ends the old link, live, and the replacement opens in another profile.
    const reset = colab(world, [
      'share',
      'link',
      'reset',
      created.pageId,
      added.linkId as string,
      '--yes',
    ]);
    await expect(reader.page.getByRole('heading', { name: 'Access ended', level: 2 })).toBeVisible({
      timeout: 60_000,
    });
    await expect(reader.page.locator('iframe')).toHaveCount(0);
    const stale = await openReaderLink(world, door, readerPath, 'reader-stale');
    await expect(stale.page.getByRole('heading', { name: 'Access ended', level: 2 })).toBeVisible({
      timeout: 30_000,
    });
    const fresh = await openReaderLink(world, door, reset.readerPath as string, 'reader-fresh');
    await expect(fresh.page.frameLocator('iframe').locator('#text')).toHaveText('Second text', {
      timeout: 30_000,
    });
    // The replacement link is a new identity with its own devices; the old ones stay revoked.
    expect(deviceRows(world)).toBe(baseline + 4);
  });
});

// #8835: the link has left the address bar, so a reload cannot open it again. While the serve cannot
// take a reader or is away, the page keeps the link and offers another try.
test('a shared page that cannot be reached says so and opens on another try', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const created = createPage(world, 'Unreachable', '<h1 id="text">Shared text</h1>');
    colab(world, ['share', 'mode', created.pageId, 'link', '--yes']);
    const { readerPath } = colab(world, ['share', 'link', 'add', created.pageId, '--yes']);
    const { page } = await openReaderLink(
      world,
      door,
      readerPath as string,
      'reader-unreachable',
      // The serve's own answer when 64 readers are open.
      async (page) => {
        await page.route(
          '**/api/readers/challenge',
          (route) => route.fulfill({ status: 503, json: { code: 'CAPACITY' } }),
          { times: 1 },
        );
      },
    );
    const card = page.getByRole('heading', { name: copy.readerFailedTitle, level: 2 });
    const again = page.getByRole('button', { name: copy.guest.again, exact: true });
    const shared = page.frameLocator('iframe').locator('#text');
    await expect(card).toBeVisible({ timeout: 30_000 });
    await expect(page.getByText(copy.readerFailed)).toBeVisible();
    await again.click();
    await expect(shared).toHaveText('Shared text', { timeout: 30_000 });

    // The computer goes away for longer than the page tries by itself.
    await restartColab(world, door, async () => {
      await expect(card).toBeVisible({ timeout: 90_000 });
      await again.click();
      await expect(card).toBeVisible({ timeout: 90_000 });
    });
    await again.click();
    await expect(shared).toHaveText('Shared text', { timeout: 30_000 });
  });
});

// Local-owner setup is needed because the UI/CLI Create link intentionally selects one page.
// It uses the same private root-authorized IPC as the CLI, never inserts store rows.
async function twoPageLink(world: AcceptanceWorld, pages: string[]) {
  const current = colab(world, ['show', pages[0]]) as {
    spaceId: string;
    membershipHead: { revision: string };
  };
  const linkId = randomUUID(),
    seed = randomBytes(32).toString('base64url');
  const operationId = randomUUID();
  const body = JSON.stringify({
    space: current.spaceId,
    page: pages[0],
    expectedRevision: current.membershipHead.revision,
    operationId,
    operation: 'link.add',
    payload: Buffer.from(
      JSON.stringify({ linkId, role: 'viewer', pages: [...pages].sort(), seed }),
    ).toString('base64url'),
  });
  const ack = await new Promise<{
    operationId: string;
    membershipHead: { revision: string; statementHash: string };
  }>((resolve, reject) => {
    const req = request(
      {
        socketPath: path.join(world.dataRoot, 'colab', 'door.sock'),
        path: '/.tmt/colab/management',
        method: 'POST',
        headers: {
          Host: 'localhost',
          'Content-Length': Buffer.byteLength(body),
          Connection: 'close',
        },
      },
      (response) => {
        let data = '';
        response.setEncoding('utf8');
        response.on('data', (part: string) => {
          data += part;
          if (data.length > 8192) req.destroy(new Error('Owner IPC acknowledgment exceeds bound'));
        });
        response.on('end', () => {
          if (response.statusCode !== 200)
            reject(new Error(`Owner IPC denied: ${response.statusCode} ${data}`));
          else resolve(JSON.parse(data));
        });
        response.on('error', reject);
      },
    );
    req.setTimeout(4000, () => req.destroy(new Error('Owner IPC deadline exceeded')));
    req.on('error', reject);
    req.end(body);
  });
  expect(ack.operationId).toBe(operationId);
  return {
    linkId,
    readerPath: `/read/${linkId}#v=1&space=${current.spaceId}&page=${pages[0]}&link=${linkId}&rev=${ack.membershipHead.revision}&st=${ack.membershipHead.statementHash}&seed=${seed}&root=${ownerRoot(world)}&role=viewer`,
  };
}

/** Drive the shipped public ticket transport in an unpaired profile; no new public UI. */
async function publicRead(
  world: AcceptanceWorld,
  door: Awaited<ReturnType<typeof startDoor>>,
  pageId: string,
  source: string,
  name: string,
) {
  const browser = await openReaderLink(
    world,
    door,
    '/read/00000000-0000-4000-8000-000000000001',
    name,
  );
  const { spaceId: space } = colab(world, ['show', pageId]) as { spaceId: string };
  const admitted = await browser.page.evaluate(
    async ({ mount, space, page }) => {
      const post = async (path: string, body: unknown) => {
        const response = await fetch(new URL(path, mount), {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(body),
          signal: AbortSignal.timeout(10000),
        });
        if (response.status !== 200)
          throw new Error(`Public admission rejected: ${response.status}`);
        return response.json();
      };
      const challenge = await post('api/readers/challenge', { kind: 'public', space, page });
      const session = await post('api/readers/session', {
        kind: 'public',
        challengeId: challenge.challengeId,
      });
      const url = new URL('sync', mount);
      url.protocol = 'ws:';
      const socket = new WebSocket(url, ['colab-sync-v2', `colab-reader-v1.${session.token}`]);
      const state = { closed: false, denial: '', socket, session };
      Object.assign(window, { publicReader: state });
      const frames: Record<string, unknown>[] = [];
      await new Promise<void>((resolve, reject) => {
        const deadline = setTimeout(
          () => reject(new Error('Public catchup deadline exceeded')),
          10000,
        );
        socket.onopen = () =>
          socket.send(
            JSON.stringify({
              version: 1,
              type: 'hello',
              space,
              page,
              epoch: session.epoch,
              device: session.principal,
              membershipRevision: '0',
              cursors: [],
            }),
          );
        socket.onerror = () => {
          clearTimeout(deadline);
          reject(new Error('Public socket failed'));
        };
        socket.onclose = () => {
          state.closed = true;
          clearTimeout(deadline);
          reject(new Error('Public socket ended before catchup'));
        };
        socket.onmessage = (event) => {
          const frame = JSON.parse(event.data);
          if (frame.type === 'error') {
            state.denial = frame.code;
            clearTimeout(deadline);
            reject(new Error(`Public catchup: ${frame.code}`));
            return;
          }
          if (frame.type !== 'catchup' || frames.length >= 32) {
            clearTimeout(deadline);
            reject(new Error('Unexpected public frame'));
            return;
          }
          frames.push(frame);
          if (frame.more)
            socket.send(
              JSON.stringify({
                version: 1,
                type: 'ack',
                space,
                page,
                epoch: session.epoch,
                cursors: [],
              }),
            );
          else {
            clearTimeout(deadline);
            socket.onmessage = (event) => {
              const value = JSON.parse(event.data);
              if (value.type === 'error') state.denial = value.code;
            };
            socket.onclose = () => {
              state.closed = true;
            };
            resolve();
          }
        };
      });
      return {
        frames,
        session: {
          space: session.space,
          page: session.page,
          epoch: session.epoch,
          ownerKey: session.ownerKey,
        },
      };
    },
    { mount: `${door.address}/x/colab/`, space, page: pageId },
  );
  // Native public-key publication is admitted by the shared browser codecs before any read.
  const owner = binary(admitted.session.ownerKey, 32, 32);
  expect(await deriveSpaceId(owner)).toBe(space);
  let head: statement.Head | null = null;
  let root: Uint8Array | undefined;
  let signedBaseline: payload.Baseline | undefined;
  for (const frame of admitted.frames) {
    expect(frame).toMatchObject({
      version: 1,
      type: 'catchup',
      space,
      page: pageId,
      epoch: admitted.session.epoch,
    });
    const membership = (frame.membershipHead ?? frame.membership) as
      | { statements: string[] }
      | undefined;
    for (const raw of membership?.statements ?? []) {
      const verified = await statement.Envelope.fromJson(
        binary(raw, payload.MAX_BYTES * 2),
      ).verifyNext(space, owner, head);
      head = verified.head;
      const p = verified.payload;
      if (
        p.operation === 'epoch.advance' &&
        p.value.pageId === pageId &&
        p.value.epoch === admitted.session.epoch
      )
        signedBaseline = p.value.baseline;
      if (p.operation === 'page.share' && p.value.pageId === pageId && p.value.mode === 'public') {
        const key = p.value.publishedKeys?.find((key) => key.epoch === admitted.session.epoch);
        if (key) root = binary(key.key, 32, 32);
      }
    }
    if (frame.wraps) expect(frame.wraps).toEqual([]);
  }
  expect(head).not.toBeNull();
  expect(root).toBeDefined();
  expect(signedBaseline).toBeDefined();
  const first = admitted.frames[0] as unknown as {
    membershipHead: { revision: string; statementHash: string };
    baseline: string;
    baselineObject: { envelope: string; envelopeHash: string };
  };
  expect(String(head!.revision)).toBe(first.membershipHead.revision);
  expect(encodeBinary(head!.hash)).toBe(first.membershipHead.statementHash);
  const baseline = payload.decodeBaseline(binary(first.baseline, 8192));
  expect(baseline).toEqual(signedBaseline);
  const envelope = Envelope.fromBytes(binary(first.baselineObject.envelope, MAX_ENVELOPE_BYTES));
  const hash = encodeBinary(await envelope.hash());
  expect(hash).toBe(first.baselineObject.envelopeHash);
  expect(hash).toBe(baseline.objectEnvelopeHash);
  const context = decodeHeader(envelope.header()).context;
  expect(context).toMatchObject({
    space,
    page: pageId,
    epoch: admitted.session.epoch,
    kind: 'html',
    namespace: 'content',
    membershipRevision: baseline.membershipRevision,
    authorDevice: head!.ownerMember.id,
  });
  const plain = strictJson(
    await envelope.open(context, root!, head!.ownerMember.signingKey),
    16 * 1024 * 1024,
  ) as {
    source: string;
    update: string;
  };
  expect(plain.source).toBe(source);
  expect(encodeBinary(await digest(text(source)))).toBe(baseline.sourceDigest);
  return browser;
}

test('editor link: the reader offers the Source drawer, its edit request changes the owner page, and a viewer or commenter link has none', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const created = createPage(world, 'Editor link acceptance', '<h1 id="text">First text</h1>');
    colab(world, ['share', 'mode', created.pageId, 'link', '--yes']);
    const added = colab(world, [
      'share',
      'link',
      'add',
      created.pageId,
      '--role',
      'editor',
      '--yes',
    ]);
    const readerPath = added.readerPath as string;
    expect(new URLSearchParams(readerPath.split('#')[1]).get('role')).toBe('editor');

    const editor = await openReaderLink(world, door, readerPath, 'editor-one');
    const frame = editor.page.frameLocator('iframe');
    await expect(frame.locator('#text')).toHaveText('First text', { timeout: 30_000 });
    await expect(editor.page.locator('.chip')).toHaveText('Can edit');
    await (await readerAction(editor.page, 'Source')).click();
    const area = editor.page.locator('#source-edit');
    await expect(area).toHaveValue(/First text/);
    await area.fill((await area.inputValue()).replace('First text', 'Edited through a link'));
    await editor.page.getByRole('button', { name: 'Save source', exact: true }).click();
    // The link sealed an edit request into its own stream and the owner's serve applied it as the
    // owner's browser edit: the owner's page, read by the owner's CLI, has it, and the reader shows
    // the applied page, with no notice left.
    await expect
      .poll(() => String(colab(world, ['page', 'read', created.pageId]).source), {
        timeout: 30_000,
      })
      .toContain('Edited through a link');
    await expect(frame.locator('#text')).toHaveText('Edited through a link', { timeout: 30_000 });
    await expect(
      editor.page.getByRole('button', { name: 'Save source', exact: true }),
    ).toBeDisabled();
    await expect(editor.page.locator('.source-notice')).toHaveCount(0);

    // A viewer link to the same page reads it, with no Source control, and sees the edit.
    const viewerLink = colab(world, ['share', 'link', 'add', created.pageId, '--yes']);
    const viewer = await openReaderLink(world, door, viewerLink.readerPath as string, 'viewer-one');
    await expect(viewer.page.frameLocator('iframe').locator('#text')).toHaveText(
      'Edited through a link',
      { timeout: 30_000 },
    );
    await expect(viewer.page.locator('.chip')).toHaveText('Read-only');
    await viewer.page.getByRole('button', { name: 'More', exact: true }).click();
    await expect(viewer.page.getByRole('menuitem', { name: 'Source', exact: true })).toHaveCount(0);
    await viewer.page.keyboard.press('Escape');
    // A commenter link reads the edit too and has no Source drawer.
    const commenterLink = colab(world, [
      'share',
      'link',
      'add',
      created.pageId,
      '--role',
      'commenter',
      '--yes',
    ]);
    const commenter = await openReaderLink(
      world,
      door,
      commenterLink.readerPath as string,
      'commenter-one',
    );
    await expect(commenter.page.frameLocator('iframe').locator('#text')).toHaveText(
      'Edited through a link',
      { timeout: 30_000 },
    );
    await commenter.page.getByRole('button', { name: 'More', exact: true }).click();
    await expect(commenter.page.getByRole('menuitem', { name: 'Source', exact: true })).toHaveCount(
      0,
    );
    await commenter.page.keyboard.press('Escape');
  });
});

/** Streams the owner store holds frozen: a stream is frozen when its author signed two originals
 * for one sequence. */
const frozenStreams = (world: AcceptanceWorld) =>
  Number(
    execFileSync(
      'sqlite3',
      [
        '-readonly',
        // Match the native store's reader busy timeout while the middle check is live.
        '-cmd',
        '.timeout 5000',
        path.join(world.dataRoot, 'colab', 'space.db'),
        'SELECT count(*) FROM streams WHERE frozen=1',
      ],
      { encoding: 'utf8' },
    ).trim(),
  );

test('two sessions of one editor link race for its stream: the loser is told, sends again, and nothing freezes', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const lines = [
      '<h1 id="a">Alpha</h1>',
      ...[2, 3, 4, 5, 6, 7, 8].map((n) => `<p>line ${n}</p>`),
    ];
    const source = [...lines, '<h2 id="b">Bravo</h2>'].join('\n');
    const created = createPage(world, 'Editor link race', source);
    colab(world, ['share', 'mode', created.pageId, 'link', '--yes']);
    const added = colab(world, [
      'share',
      'link',
      'add',
      created.pageId,
      '--role',
      'editor',
      '--yes',
    ]);
    const readerPath = added.readerPath as string;
    // Holder two's sync tunnel holds back the page and stream updates it is sent, so its session
    // still holds the link's stream as it was while holder one writes to it.
    const hold = { on: false };
    const first = await openReaderLink(world, door, readerPath, 'holder-one');
    const second = await openReaderLink(world, door, readerPath, 'holder-two', async (page) => {
      await page.routeWebSocket(/\/sync/, (socket) => {
        const server = socket.connectToServer();
        socket.onMessage((message) => server.send(message));
        server.onMessage((message) => {
          if (hold.on && typeof message === 'string' && JSON.parse(message).type === 'broadcast')
            return;
          socket.send(message);
        });
        socket.onClose((code, reason) => void server.close({ code, reason }));
        server.onClose((code, reason) => void socket.close({ code, reason }));
      });
    });
    for (const holder of [first, second]) {
      await expect(holder.page.frameLocator('iframe').locator('#a')).toHaveText('Alpha', {
        timeout: 30_000,
      });
      await (await readerAction(holder.page, 'Source')).click();
      await expect(holder.page.locator('#source-edit')).toHaveValue(source);
    }
    hold.on = true;
    const save = (holder: typeof first) =>
      holder.page.getByRole('button', { name: copy.save, exact: true });
    // Holder one writes the stream's next sequence, and the owner applies it.
    await first.page.locator('#source-edit').fill(source.replace('Alpha', 'Alpha by one'));
    await save(first).click();
    await expect
      .poll(() => String(colab(world, ['page', 'read', created.pageId]).source), {
        timeout: 30_000,
      })
      .toContain('Alpha by one');
    // Holder two seals the same sequence, on a stream it has not seen move: it loses the race,
    // is told so, and keeps its draft.
    const draft = source.replace('Bravo', 'Bravo by two');
    await second.page.locator('#source-edit').fill(draft);
    await save(second).click();
    await expect(second.page.getByText(copy.linkEditRaced)).toBeVisible({ timeout: 30_000 });
    await expect(second.page.locator('#source-edit')).toHaveValue(draft);
    expect(frozenStreams(world)).toBe(0);
    hold.on = false;
    // Its session reconnects without a reload, learns the stream, and the same Save now seals at
    // the new head: the owner's page ends with both edits.
    await expect(save(second)).toBeEnabled({ timeout: 30_000 });
    await save(second).click();
    await expect
      .poll(() => String(colab(world, ['page', 'read', created.pageId]).source), {
        timeout: 30_000,
      })
      .toMatch(/Alpha by one[\s\S]*Bravo by two/);
    for (const holder of [first, second]) {
      const frame = holder.page.frameLocator('iframe');
      await expect(frame.locator('#a')).toHaveText('Alpha by one', { timeout: 30_000 });
      await expect(frame.locator('#b')).toHaveText('Bravo by two', { timeout: 30_000 });
    }
    // The owner can still settle the save after both frames paint. Stop the owned writer
    // before the final store check, when there is no further live behavior to exercise.
    await door.colab.stop();
    expect(frozenStreams(world)).toBe(0);
  });
});

test('public transport is read-only and both narrowing paths revoke two-page links after scoped Reset', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const source = '<h1 id="public">Authenticated public baseline</h1>';
    const first = createPage(world, 'Public first', source);
    const second = createPage(world, 'Public second', source);
    for (const page of [first, second])
      colab(world, ['share', 'mode', page.pageId, 'link', '--yes']);
    const before = colab(world, ['page', 'read', first.pageId]);
    const link = await twoPageLink(world, [first.pageId, second.pageId]);
    const otherPath = (readerPath: string) =>
      readerPath.replace(`page=${first.pageId}`, `page=${second.pageId}`);
    const old = await openReaderLink(world, door, link.readerPath, 'multi-old-first');
    const oldOther = await openReaderLink(
      world,
      door,
      otherPath(link.readerPath),
      'multi-old-second',
    );
    for (const reader of [old, oldOther])
      await expect(reader.page.frameLocator('iframe').locator('#public')).toHaveText(
        'Authenticated public baseline',
      );
    const reset = colab(world, ['share', 'link', 'reset', first.pageId, link.linkId, '--yes']);
    for (const reader of [old, oldOther])
      await expect(
        reader.page.getByRole('heading', { name: 'Access ended', exact: true, level: 2 }),
      ).toBeVisible({ timeout: 60000 });
    const replacement = reset.readerPath as string;
    const fresh = await openReaderLink(world, door, replacement, 'multi-fresh-first');
    const freshOther = await openReaderLink(
      world,
      door,
      otherPath(replacement),
      'multi-fresh-second',
    );
    for (const reader of [fresh, freshOther])
      await expect(reader.page.frameLocator('iframe').locator('#public')).toHaveText(
        'Authenticated public baseline',
      );
    const links = colab(world, ['share', 'link', 'ls', second.pageId]).links as {
      id: string;
      pages: string[];
      revoked: boolean;
    }[];
    expect(
      links.find((l) => l.id === new URLSearchParams(replacement.split('#')[1]).get('link')),
    ).toMatchObject({
      pages: [first.pageId, second.pageId].sort(),
      revoked: false,
    });
    // Link readers require link mode. Publishing preserves the link assignment so a
    // later narrowing must revoke it globally, including the other page's live reader.
    colab(world, ['share', 'mode', first.pageId, 'public', '--yes']);
    const publicOne = await publicRead(world, door, first.pageId, source, 'public-before-private');
    for (const api of ['api/session', 'api/pages', 'api/management']) {
      expect(
        await publicOne.page.evaluate(
          async (url) =>
            (
              await fetch(url, {
                method: url.endsWith('management') ? 'POST' : 'GET',
                body: url.endsWith('management') ? '{}' : undefined,
              })
            ).status,
          `${door.address}/x/colab/${api}`,
        ),
      ).toBe(403);
    }
    const denied = await publicRead(world, door, first.pageId, source, 'public-append-denied');
    await denied.page.evaluate(() => {
      const { socket, session } = (
        window as unknown as {
          publicReader: {
            socket: WebSocket;
            session: { space: string; page: string; epoch: string; principal: string };
          };
        }
      ).publicReader;
      socket.send(
        JSON.stringify({
          version: 1,
          type: 'append',
          space: session.space,
          page: session.page,
          epoch: session.epoch,
          streamId: session.principal,
          seq: '1',
          envelopeHash: 'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA',
          envelope: { objectId: '00'.repeat(32) },
        }),
      );
    });
    await expect
      .poll(() =>
        denied.page.evaluate(
          () => (window as unknown as { publicReader: { denial: string } }).publicReader.denial,
        ),
      )
      .toBe('DENIED');
    const publicPrivate = publicOne;
    colab(world, ['share', 'mode', first.pageId, 'private', '--yes']);
    await expect
      .poll(() =>
        publicPrivate.page.evaluate(
          () => (window as unknown as { publicReader: { closed: boolean } }).publicReader.closed,
        ),
      )
      .toBe(true);
    for (const reader of [fresh, freshOther])
      await expect(
        reader.page.getByRole('heading', { name: 'Access ended', exact: true, level: 2 }),
      ).toBeVisible({ timeout: 60000 });
    const stale = await openReaderLink(world, door, otherPath(replacement), 'multi-narrowed-stale');
    await expect(
      stale.page.getByRole('heading', { name: 'Access ended', exact: true, level: 2 }),
    ).toBeVisible();
    const space = colab(world, ['show', first.pageId]).spaceId as string;
    const noPublicTicket = async (browser: typeof publicPrivate) =>
      browser.page.evaluate(
        async ({ url, space, page }) =>
          (
            await fetch(url, {
              method: 'POST',
              headers: { 'Content-Type': 'application/json' },
              body: JSON.stringify({ kind: 'public', space, page }),
            })
          ).status,
        { url: `${door.address}/x/colab/api/readers/challenge`, space, page: first.pageId },
      );
    expect(await noPublicTicket(publicPrivate)).toBe(403);
    colab(world, ['share', 'mode', first.pageId, 'link', '--yes']);
    const next = await twoPageLink(world, [first.pageId, second.pageId]);
    const nextOther = await openReaderLink(
      world,
      door,
      otherPath(next.readerPath),
      'multi-next-second',
    );
    await expect(nextOther.page.frameLocator('iframe').locator('#public')).toHaveText(
      'Authenticated public baseline',
    );
    colab(world, ['share', 'mode', first.pageId, 'public', '--yes']);
    const publicLink = await publicRead(world, door, first.pageId, source, 'public-link-live');
    colab(world, ['share', 'mode', first.pageId, 'link', '--yes']);
    await expect
      .poll(() =>
        publicLink.page.evaluate(
          () => (window as unknown as { publicReader: { closed: boolean } }).publicReader.closed,
        ),
      )
      .toBe(true);
    await expect(
      nextOther.page.getByRole('heading', { name: 'Access ended', exact: true, level: 2 }),
    ).toBeVisible({ timeout: 60000 });
    expect(await noPublicTicket(publicLink)).toBe(403);
    expect((colab(world, ['show', second.pageId]).page as { sharing: string }).sharing).toBe(
      'link',
    );
    const staleNext = await openReaderLink(
      world,
      door,
      otherPath(next.readerPath),
      'multi-link-narrowed-stale',
    );
    await expect(
      staleNext.page.getByRole('heading', { name: 'Access ended', exact: true, level: 2 }),
    ).toBeVisible();
    expect(colab(world, ['page', 'read', first.pageId]).source).toBe(before.source);
    expect(world.coreCalls().filter((c) => c.operation === 'dispatch.create')).toHaveLength(0);
  });
});

test('editor metadata: owner applies creator and handled/reopen requests, refuses stale/unknown, and readers stay read-only', async () => {
  await withWorld(async (world) => {
    const first = await world.startAgent('metadata-first');
    const next = await world.startAgent('metadata-next');
    const door = await startDoor(world, await freePort());
    const question = randomUUID();
    const created = createPage(
      world,
      'Editor metadata acceptance',
      `<h1>Metadata stays separate from source</h1><tmt-questions data-id="${randomUUID()}"><p data-title>Questions</p><tmt-question data-id="${question}" data-kind="short"><p data-question>Verify the release</p></tmt-question></tmt-questions>`,
      first.pane,
      [{ id: question }],
    );
    const read = () => colab(world, ['page', 'read', created.pageId]);
    const source = read().source;
    colab(world, ['share', 'mode', created.pageId, 'link', '--yes']);
    const added = colab(world, [
      'share',
      'link',
      'add',
      created.pageId,
      '--role',
      'editor',
      '--yes',
    ]);
    const editor = await openReaderLink(world, door, added.readerPath as string, 'metadata-editor');
    const info = () => readerAction(editor.page, 'Info').then((item) => item.click());
    const panel = editor.page.locator('.reader-information-panel');
    await expect(editor.page.locator('.status')).toContainText('Live');
    await info();
    const status = panel.getByTestId('reader-metadata-status');
    const settled = async (applied: boolean) => {
      await expect(status).toContainText(applied ? 'Change applied' : 'Not applied', {
        timeout: 30000,
      });
      const dialog = editor.page.getByRole('dialog', { name: 'Change creator', exact: true });
      if (await dialog.isVisible())
        await dialog.getByRole('button', { name: 'Close', exact: true }).click();
      if (!(await editor.page.getByRole('dialog', { name: 'Info', exact: true }).isVisible()))
        await info();
    };
    const changeCreator = async (selector: string, beforeSend?: () => void) => {
      await panel.getByRole('button', { name: 'Change creator…', exact: true }).click();
      const dialog = editor.page.getByRole('dialog', { name: 'Change creator', exact: true });
      await dialog.getByLabel('Agent name or ID').fill(selector);
      beforeSend?.();
      await dialog.getByRole('button', { name: 'Change creator', exact: true }).click();
    };
    await changeCreator(next.name);
    await settled(true);
    await expect.poll(read).toMatchObject({ creator: { agent: { id: next.id } } });
    await panel.getByRole('button', { name: 'Mark handled', exact: true }).click();
    await settled(true);
    await expect
      .poll(() => colab(world, ['question', 'ls', created.pageId]))
      .toMatchObject({ questions: [{ id: question, state: 'handled' }] });
    await panel.getByRole('button', { name: 'Reopen', exact: true }).click();
    await settled(true);
    await expect
      .poll(() => colab(world, ['question', 'ls', created.pageId]))
      .toMatchObject({ questions: [{ id: question, state: 'open' }] });
    await changeCreator('definitely-missing-metadata-agent');
    await settled(false);
    await expect(status).toContainText('That identity was not found.');
    await expect.poll(read).toMatchObject({ creator: { agent: { id: next.id } } });
    await changeCreator(next.name, () => {
      colab(world, ['page', 'creator', created.pageId, first.name]);
    });
    await settled(false);
    await expect(status).toContainText('Page changed since the editing base');
    expect(read()).toMatchObject({ creator: { agent: { id: first.id } }, source });
    for (const role of ['viewer', 'commenter']) {
      const args = ['share', 'link', 'add', created.pageId, '--yes'];
      if (role !== 'viewer') args.push('--role', role);
      const link = colab(world, args);
      const reader = await openReaderLink(
        world,
        door,
        link.readerPath as string,
        `metadata-${role}`,
      );
      await (await readerAction(reader.page, 'Info')).click();
      await expect(
        reader.page.locator('.reader-information-panel').getByRole('button'),
      ).toHaveCount(0);
    }
    colab(world, ['share', 'link', 'reset', created.pageId, added.linkId as string, '--yes']);
    await expect(
      editor.page.getByRole('heading', { name: 'Access ended', exact: true, level: 2 }),
    ).toBeVisible({ timeout: 60000 });
    await expect(editor.page.locator('iframe')).toHaveCount(0);
    expect(read()).toMatchObject({ creator: { agent: { id: first.id } }, source });
  });
});

test('a structured share link renders admitted blocks and follows owner edits', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const created = colab(world, [
      'page',
      'create',
      '--structured',
      '--title',
      'Release checklist',
      '--no-open',
    ]);
    const pageId = String(created.pageId);
    const table = randomUUID();
    const ops = [
      { type: 'heading', text: 'Release handoff', props: { level: 2 } },
      { type: 'paragraph', text: 'Review the candidate with the delivery team.' },
      { type: 'todo', text: 'Confirm the smoke test' },
      { type: 'code', text: 'tmt colab ls --json' },
    ].map((block) => ({ op: 'insert', id: randomUUID(), ...block }));
    colab(
      world,
      ['block', 'batch', pageId, '--file', '-'],
      JSON.stringify([
        ...ops,
        {
          op: 'insert',
          id: table,
          type: 'table',
          props: { columns: [{ id: 'stage', name: 'Stage' }] },
        },
        {
          op: 'table',
          id: table,
          action: 'add-row',
          row: randomUUID(),
          cells: { stage: 'Verification' },
        },
      ]),
    );
    colab(world, ['share', 'mode', pageId, 'link', '--yes']);
    const link = colab(world, ['share', 'link', 'add', pageId, '--yes']);
    const reader = await openReaderLink(world, door, String(link.readerPath), 'structured-reader');
    const body = reader.page.frameLocator('iframe');
    await expect(body.getByRole('heading', { name: 'Release handoff' })).toBeVisible();
    await expect(body.getByText('Review the candidate with the delivery team.')).toBeVisible();
    await expect(body.getByText('Confirm the smoke test')).toBeVisible();
    await expect(body.getByRole('cell', { name: 'Verification' })).toBeVisible();
    await expect(body.locator('code')).toHaveText('tmt colab ls --json');
    colab(world, ['block', 'insert', pageId, '--type', 'paragraph', '--text', 'Ready for review.']);
    await expect(body.getByText('Ready for review.')).toBeVisible();
    const captures = process.env.COLAB_READER_CAPTURE_DIR;
    const owner = captures ? await pairBrowser(world, 'structured-owner') : undefined;
    if (captures && owner) {
      await mkdir(captures, { recursive: true });
      await owner.page.goto(new URL(String(created.path), door.address).href);
      await expect(
        owner.page.getByText('Ready for review.', { exact: true }).first(),
      ).toBeVisible();
    }
    for (const width of [1440, 390]) {
      for (const theme of ['light', 'dark'] as const) {
        for (const page of [reader.page, ...(owner ? [owner.page] : [])]) {
          await page.setViewportSize({ width, height: 900 });
          await page.emulateMedia({ colorScheme: theme });
          await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
        }
        await expect(body.locator('body')).toHaveCSS(
          'background-color',
          rgb(tokens.browser.surface.paper[theme]),
        );
        await expect(body.getByText('Ready for review.')).toHaveCSS(
          'color',
          rgb(tokens.browser.color.text[theme]),
        );
        const title = await reader.page.locator('.page-mobile-title h1').boundingBox();
        const left = Math.max(16, (width - 1280) / 2);
        expect(title?.x).toBe(left);
        const heading = body.getByRole('heading', { name: 'Release handoff' });
        expect((await heading.boundingBox())?.x).toBe(left);
        for (const row of [
          body.getByRole('table'),
          body.getByRole('row').first(),
          body.getByRole('cell', { name: 'Verification' }),
        ]) {
          const box = await row.boundingBox();
          expect(box?.x).toBe(left);
          expect(box?.width).toBe(title!.width);
        }
        if (captures && owner) {
          await reader.page.screenshot({
            path: path.join(captures, `reader-${width}-${theme}.png`),
          });
          await owner.page.screenshot({ path: path.join(captures, `owner-${width}-${theme}.png`) });
          if (width === 390 && theme === 'dark')
            await owner.page
              .locator('.structured-section-heading')
              .first()
              .screenshot({ path: path.join(captures, 'owner-section-dark.png') });
        }
      }
    }
  });
});

test('a structured share link opens its images full size and offers its files', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const created = colab(world, [
      'page',
      'create',
      '--structured',
      '--title',
      'Header review',
      '--no-open',
    ]);
    const pageId = String(created.pageId);
    colab(world, ['block', 'insert', pageId, '--type', 'paragraph', '--text', 'Compare both.']);
    colab(world, ['share', 'mode', pageId, 'link', '--yes']);
    const link = colab(world, ['share', 'link', 'add', pageId, '--yes']);
    const reader = await openReaderLink(world, door, String(link.readerPath), 'structured-images');
    const body = reader.page.frameLocator('iframe');
    await expect(body.getByText('Compare both.')).toBeVisible();

    const attach = (file: string) =>
      (
        colab(world, ['attachment', 'attach', pageId, file]) as {
          attachment: { attachmentId: string };
        }
      ).attachment.attachmentId;
    const shots: string[] = [];
    for (const width of [1440, 900]) {
      await reader.page.setViewportSize({ width, height: 900 });
      const png = path.join(world.root, `header-${width}.png`);
      await reader.page.screenshot({ path: png, scale: 'css', animations: 'disabled' });
      shots.push(attach(png));
    }
    const notes = path.join(world.root, 'notes.txt');
    await writeFile(notes, 'Header notes\n');
    const file = attach(notes);
    const insert = (props: Record<string, unknown>) => ({
      op: 'insert',
      id: randomUUID(),
      type: 'image',
      props,
    });
    colab(
      world,
      ['block', 'batch', pageId, '--file', '-'],
      JSON.stringify([
        insert({
          images: [
            { src: `colab-attachment:${shots[0]}`, alt: 'Desktop header', caption: 'Desktop' },
            { src: `colab-attachment:${shots[1]}`, alt: 'Tablet header', caption: 'Tablet' },
          ],
        }),
        insert({
          variant: 'file',
          files: [{ name: 'notes.txt', size: '13 B', href: `colab-attachment:${file}` }],
        }),
      ]),
    );

    const first = body.getByRole('button', { name: 'Image 1: open viewer' });
    await expect(first.locator('img')).toHaveJSProperty('naturalWidth', 1440);
    await expect(
      body.getByRole('button', { name: 'Image 2: open viewer' }).locator('img'),
    ).toHaveJSProperty('naturalWidth', 900);

    const captures = process.env.COLAB_READER_CAPTURE_DIR;
    const owner = captures ? await pairBrowser(world, 'structured-images-owner') : undefined;
    if (captures && owner) {
      await mkdir(captures, { recursive: true });
      await owner.page.goto(new URL(String(created.path), door.address).href);
      await expect(
        owner.page.getByRole('button', { name: 'Image 2: open viewer' }).locator('img'),
      ).toHaveJSProperty('naturalWidth', 900);
    }
    for (const width of [1440, 390]) {
      for (const theme of ['light', 'dark'] as const) {
        for (const page of [reader.page, ...(owner ? [owner.page] : [])]) {
          await page.setViewportSize({ width, height: 900 });
          await page.emulateMedia({ colorScheme: theme });
          await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
        }
        // The pinned page keeps the reading column and the paint of a page without images.
        await expect(body.locator('body')).toHaveCSS(
          'background-color',
          rgb(tokens.browser.surface.paper[theme]),
        );
        await expect(body.getByText('Compare both.')).toHaveCSS(
          'color',
          rgb(tokens.browser.color.text[theme]),
        );
        const left = Math.max(16, (width - 1280) / 2);
        await expect
          .poll(async () => (await body.getByText('Compare both.').boundingBox())?.x)
          .toBe(left);
        const region = await body.getByRole('region', { name: 'Images' }).boundingBox();
        expect(region?.x).toBe(left);
        expect(region!.x + region!.width).toBeLessThanOrEqual(width - left);
        const files = await body.getByRole('region', { name: 'Files' }).boundingBox();
        expect(files!.y - region!.y - region!.height).toBeCloseTo(16, 0);
        if (captures && owner) {
          const pages = [
            ['reader', reader.page, body],
            ['owner', owner.page, owner.page],
          ] as const;
          for (const [name, page, root] of pages) {
            await page.screenshot({
              path: path.join(captures, `images-${name}-${width}-${theme}.png`),
              animations: 'disabled',
            });
            await root.getByRole('button', { name: 'Image 1: open viewer' }).click();
            const opened = root.getByRole('dialog', { name: 'Desktop', exact: true });
            // The frame swaps the attachment in after the viewer opens.
            await expect(opened.getByAltText('Desktop header')).toHaveJSProperty(
              'naturalWidth',
              1440,
            );
            await expect(opened.getByAltText('Desktop header')).toBeInViewport({ ratio: 0.99 });
            await page.screenshot({
              path: path.join(captures, `viewer-${name}-${width}-${theme}.png`),
              animations: 'disabled',
            });
            await page.keyboard.press('Escape');
            await expect(root.getByRole('dialog')).toHaveCount(0);
          }
        }
      }
    }

    await test.step('the viewer fits, shows real pixels, pans, moves on and gives focus back', async () => {
      // The loop above ends on a phone. A viewer is named by its image's caption.
      const files = body.getByRole('region', { name: 'Files', includeHidden: true });
      const resting = await files.boundingBox();
      await first.click();
      const viewer = body.getByRole('dialog', { name: 'Desktop', exact: true });
      const image = viewer.getByAltText('Desktop header');
      await expect(image).toBeInViewport({ ratio: 0.99 });
      // The page behind the viewer keeps its place.
      expect(await files.boundingBox()).toEqual(resting);
      const box = async () => (await image.boundingBox())!;
      await expect.poll(async () => (await box()).width).toBeLessThanOrEqual(390);
      await viewer.getByRole('button', { name: 'Actual size' }).click();
      await expect.poll(async () => (await box()).width).toBeCloseTo(1440, 0);
      const before = await box();
      await reader.page.mouse.move(260, 400);
      await reader.page.mouse.down();
      await reader.page.mouse.move(140, 400, { steps: 4 });
      await reader.page.mouse.up();
      await expect.poll(async () => (await box()).x - before.x).toBeCloseTo(-120, 0);
      await viewer.getByRole('button', { name: 'Fit to window' }).click();
      await expect.poll(async () => (await box()).width).toBeLessThanOrEqual(390);
      await reader.page.keyboard.press('ArrowRight');
      const second = body.getByRole('dialog', { name: 'Tablet', exact: true });
      await expect(second.getByAltText('Tablet header')).toHaveJSProperty('naturalWidth', 900);
      await reader.page.keyboard.press('Escape');
      await expect(body.getByRole('dialog')).toHaveCount(0);
      await expect(first).toBeFocused();
      // The strip scrolls sideways, so a ring outside the picture's frame would be cut off.
      await expect(first).toHaveCSS('outline-style', 'solid');
      await expect(first).toHaveCSS('outline-offset', '-2px');
      await reader.page.keyboard.press('Enter');
      await expect(body.getByRole('dialog')).toBeVisible();
      const heading = body.getByRole('dialog').getByRole('heading', { name: 'Desktop' });
      await expect(heading).toBeFocused();
      await expect(heading).toHaveCSS('outline-style', 'none');
      await reader.page.keyboard.press('Escape');
      await expect(body.getByRole('dialog')).toHaveCount(0);
    });

    await test.step('a file downloads only after the reader confirms it', async () => {
      let downloads = 0;
      reader.page.on('download', () => downloads++);
      await body.getByRole('link', { name: 'Download notes.txt' }).click();
      const bar = reader.page.getByRole('dialog', { name: 'Download attachment' });
      await expect(bar).toContainText('notes.txt');
      expect(downloads).toBe(0);
      const saved = reader.page.waitForEvent('download');
      await bar.getByRole('button', { name: 'Download' }).click();
      expect(readFileSync((await (await saved).path())!, 'utf8')).toBe('Header notes\n');
    });
  });
});
