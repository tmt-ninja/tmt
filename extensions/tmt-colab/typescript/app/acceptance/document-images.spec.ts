import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { expect, test, type Page, type Response } from '@playwright/test';
import { openReaderLink, pairBrowser, startDoor } from './harness/browser.js';
import {
  attachLiveState,
  patchArgs,
  createPage,
  revokeMachine,
  freePort,
  openPage,
  run,
} from './harness/ask.js';
import { blockImageMints } from './harness/delivery-diagnostic.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

function observeReads(page: Page, reads: Response[]) {
  page.on('response', (response) => {
    if (response.url().includes('/objects/read/')) reads.push(response);
  });
}

async function decodedBlockImage(page: Page, name: string) {
  const image = page.getByRole('img', { name, exact: true });
  await expect(image).toHaveAttribute('src', /^blob:/);
  await expect(image).toHaveJSProperty('naturalWidth', 1);
}

// The server hides a failed permit recheck as 404. Keep the original 200 gate
// even if the browser later recovers by minting a fresh permit.
function decodedRead(reads: Response[]) {
  expect(reads.map((read) => read.status())).toEqual([200]);
  const response = reads[0]!;
  expect(response.request().method()).toBe('GET');
  return response;
}

/** For the report of a failed case (#7402): what the page's frame holds where its images should
 * be. Only the labels of its image placeholders and the size of its body: no URL, no page text. A
 * refused image leaves a labelled placeholder; a frame without its images leaves none. */
async function reportFrame(page: Page) {
  const frame = page.frames().find((child) => child.parentFrame() === page.mainFrame());
  const body = JSON.stringify(
    await Promise.race([
      frame?.evaluate(() => ({
        placeholders: [...document.querySelectorAll('[data-colab-image]')].map((node) =>
          node.getAttribute('aria-label'),
        ),
        images: document.querySelectorAll('img').length,
        bodyLength: document.body?.innerHTML.length ?? 0,
      })) ?? 'no frame',
      new Promise((resolve) => setTimeout(() => resolve('unreadable'), 2000)),
    ]).catch(() => 'unreadable'),
  );
  console.log(`colab-document-images-frame ${body}`);
  await test
    .info()
    .attach('colab-document-images-frame', { body, contentType: 'application/json' });
}
const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg==',
  'base64',
);

test('document image references disclose verified page files to paired and reader views, and end with the ticket', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const author = await pairBrowser(world, 'document-images');
    const created = createPage(world, 'Document images', '<h1>Document images</h1>');
    const foreign = createPage(world, 'Other page', '<h1>Other page</h1>');
    const page = await openPage(door, author, created);
    await expect(
      page.frameLocator('iframe').getByRole('heading', { name: 'Document images' }),
    ).toBeVisible();
    const colab = (args: string[], input?: string) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
    const image = path.join(world.root, 'image.png');
    const foreignImage = path.join(world.root, 'foreign.png');
    const pdf = path.join(world.root, 'not-an-image.pdf');
    // Valid PNG followed by inert trailing bytes: the object is bigger than the HTML cap,
    // while its raster dimensions remain bounded. Embedding its base64 could not fit.
    const imageBytes = Buffer.concat([PNG, Buffer.alloc(2 * 1024 * 1024, 0x5a)]);
    fs.writeFileSync(image, imageBytes);
    fs.writeFileSync(foreignImage, PNG);
    fs.writeFileSync(pdf, '%PDF-1.7\n');
    const attached = colab(['attachment', 'attach', created.pageId, image]).attachment;
    const other = colab(['attachment', 'attach', foreign.pageId, foreignImage]).attachment;
    const document = colab(['attachment', 'attach', created.pageId, pdf]).attachment;
    const source = `<h1>Document images</h1><img id="full" src="colab-attachment:${attached.attachmentId}" alt="Full ID"><img id="short" src="colab-attachment:${attached.attachmentId.slice(0, 8)}" alt="Short ID"><img src="colab-attachment:${other.attachmentId}" alt="Another page"><img src="colab-attachment:${document.attachmentId}" alt="Not raster">`;
    colab(patchArgs(world, created.pageId, ['--file', '-']), source);
    const written = colab(['page', 'read', created.pageId]);
    expect(written.source).toBe(source);
    expect(Buffer.byteLength(written.source)).toBeLessThan(2048);
    const check = async (viewer: typeof page) => {
      const frame = viewer.frameLocator('iframe');
      for (const id of ['full', 'short']) {
        await expect(frame.locator(`#${id}`)).toHaveAttribute('src', /^data:image\/png;base64,/, {
          timeout: 30_000,
        });
        const url = (await frame.locator(`#${id}`).getAttribute('src'))!;
        expect(Buffer.from(url.slice(url.indexOf(',') + 1), 'base64')).toEqual(imageBytes);
        await expect
          .poll(() =>
            frame.locator(`#${id}`).evaluate((image: HTMLImageElement) => image.naturalWidth),
          )
          .toBe(1);
      }
      await expect(frame.getByRole('img', { name: 'Another page' })).toContainText(
        'Image unavailable',
      );
      await expect(frame.getByRole('img', { name: 'Not raster' })).toContainText(
        'Not shown: unsupported image type',
      );
    };
    await check(page);
    colab(['share', 'mode', created.pageId, 'link', '--yes']);
    const link = colab(['share', 'link', 'add', created.pageId, '--yes']);
    const reader = await openReaderLink(world, door, link.readerPath, 'document-image-reader');
    await check(reader.page);
    colab(['share', 'link', 'reset', created.pageId, link.linkId, '--yes']);
    await expect(
      reader.page.getByRole('heading', { name: 'Access ended', level: 2 }),
    ).toBeVisible();
    await expect(reader.page.locator('iframe')).toHaveCount(0);
    await expect(reader.page.locator('img[src^="data:"]')).toHaveCount(0);
  });
});

test('mounted block images use exact private ciphertext GETs and close with reader authority', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'object-http-owner');
    const colab = (args: string[], input?: string) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
    const created = colab([
      'page',
      'create',
      '--title',
      'Private object HTTP',
      '--structured',
      '--no-open',
    ]);
    const image = path.join(world.root, 'private-object.png');
    fs.writeFileSync(image, PNG);
    const id = colab(['attachment', 'attach', created.pageId, image]).attachment.attachmentId;
    colab(
      ['block', 'batch', created.pageId, '--file', '-'],
      JSON.stringify([
        {
          op: 'insert',
          id: crypto.randomUUID(),
          type: 'image',
          props: { images: [{ src: `colab-attachment:${id}`, alt: 'Exact original' }] },
        },
      ]),
    );

    const ownerReads: Response[] = [];
    const page = await openPage(door, owner, created, (tab) => observeReads(tab, ownerReads));
    await decodedBlockImage(page, 'Exact original');
    const response = decodedRead(ownerReads);
    const request = response.request();
    const bytes = await response.body();
    const digest = createHash('sha256').update(bytes).digest('hex');
    const etag = `"${digest}"`;
    expect(response.headers()['etag']).toBe(etag);
    expect(response.headers()['cache-control']).toBe('private, no-cache');
    expect(bytes.equals(PNG)).toBe(false);

    const url = request.url();
    const proof = (await request.headerValue('tmt-object-proof'))!;
    expect(proof).toMatch(/^[0-9a-f-]{36}$/);
    const headers = { 'tmt-object-proof': proof };
    expect((await page.request.get(url, { headers: { Range: 'bytes=0-7' } })).status()).toBe(404);
    expect((await page.request.get(url, { headers: { 'If-None-Match': etag } })).status()).toBe(
      404,
    );
    const partial = await page.request.get(url, {
      headers: { ...headers, Range: 'bytes=0-7', 'If-Range': etag },
    });
    expect(partial.status()).toBe(206);
    expect(partial.headers()['content-range']).toBe(`bytes 0-7/${bytes.length}`);
    expect(await partial.body()).toEqual(bytes.subarray(0, 8));
    expect(
      (await page.request.get(url, { headers: { ...headers, Range: 'bytes=0-7,9-10' } })).status(),
    ).toBe(416);
    expect(
      (await page.request.get(url, { headers: { ...headers, 'If-None-Match': etag } })).status(),
    ).toBe(304);
    const changedValidator = await page.request.get(url, {
      headers: { ...headers, Range: 'bytes=0-7', 'If-Range': '"another-generation"' },
    });
    expect(changedValidator.status()).toBe(200);
    expect(await changedValidator.body()).toEqual(bytes);

    expect(
      (
        await page.request.get(url, { headers: { ...headers, Origin: 'https://wrong.invalid' } })
      ).status(),
    ).toBe(403);
    const forgedHost = new URL(url);
    expect(
      (
        await page.request.get(url, { headers: { ...headers, Host: `[::1]:${forgedHost.port}` } })
      ).status(),
    ).toBe(400);

    const otherReads: Response[] = [];
    const otherTab = await openPage(door, owner, created, (tab) => observeReads(tab, otherReads));
    await decodedBlockImage(otherTab, 'Exact original');
    const otherRequest = decodedRead(otherReads).request();
    const otherProof = (await otherRequest.headerValue('tmt-object-proof'))!;
    expect(otherProof).toMatch(/^[0-9a-f-]{36}$/);
    expect(otherProof).not.toBe(proof);
    expect(
      (await otherTab.request.get(url, { headers: { 'tmt-object-proof': otherProof } })).status(),
    ).toBe(404);
    expect((await page.request.get(url, { headers })).status()).toBe(200);
    const readerSource = createPage(world, 'Private HTTP reader', '<h1>Private HTTP reader</h1>');
    const readerAttachment = colab(['attachment', 'attach', readerSource.pageId, image]).attachment
      .attachmentId;
    colab(
      patchArgs(world, readerSource.pageId, ['--file', '-']),
      `<h1>Private HTTP reader</h1><img id="reader-original" src="colab-attachment:${readerAttachment}" alt="Reader original">`,
    );
    colab(['share', 'mode', readerSource.pageId, 'link', '--yes']);
    const link = colab(['share', 'link', 'add', readerSource.pageId, '--yes']);
    // The opaque reader frame still uses its existing trusted-parent data URL bridge.
    const readerReads: Response[] = [];
    const reader = await openReaderLink(
      world,
      door,
      link.readerPath,
      'object-http-reader',
      (page) => observeReads(page, readerReads),
    );
    const readerTile = reader.page.frameLocator('iframe').locator('#reader-original');
    await expect(readerTile).toHaveAttribute('src', /^data:image\/png;base64,/);
    await expect(readerTile).toHaveJSProperty('naturalWidth', 1);
    const readerRequest = decodedRead(readerReads).request();
    const readerHeaders = {
      'tmt-object-proof': (await readerRequest.headerValue('tmt-object-proof'))!,
    };
    colab(['share', 'link', 'reset', readerSource.pageId, link.linkId, '--yes']);
    await expect(
      reader.page.getByRole('heading', { name: 'Access ended', level: 2 }),
    ).toBeVisible();
    expect(
      (await reader.page.request.get(readerRequest.url(), { headers: readerHeaders })).status(),
    ).toBe(404);
    await expect(readerTile).toHaveCount(0);
  });
});

test('visible block images share a negotiated mint with one ciphertext GET each', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'object-batch-owner');
    const colab = (args: string[], input?: string) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
    const created = colab([
      'page',
      'create',
      '--title',
      'Private batch',
      '--structured',
      '--no-open',
    ]);
    const file = path.join(world.root, 'batch.png');
    fs.writeFileSync(file, PNG);
    const ids = Array.from(
      { length: 2 },
      () => colab(['attachment', 'attach', created.pageId, file]).attachment.attachmentId,
    );
    colab(
      ['block', 'batch', created.pageId, '--file', '-'],
      JSON.stringify([
        {
          op: 'insert',
          id: crypto.randomUUID(),
          type: 'image',
          props: {
            images: ids.map((id, index) => ({
              src: `colab-attachment:${id}`,
              alt: `Batch image ${index + 1}`,
            })),
          },
        },
      ]),
    );
    const mints = blockImageMints(ids);
    const minted = mints.batches;
    const requests: string[] = [];
    const reads: Response[] = [];
    const report = () =>
      reads.map((read) => {
        const request = read.request();
        const { requestStart, responseStart } = request.timing();
        return {
          ...mints.match(read.url(), request.headers()['tmt-object-proof'], read.status()),
          fromServiceWorker: read.fromServiceWorker(),
          waitMs:
            requestStart >= 0 && responseStart >= requestStart
              ? Math.round(responseStart - requestStart)
              : null,
        };
      });
    world.onFailure(async () => {
      console.log(`colab-block-image-reads ${JSON.stringify(report().slice(0, 16))}`);
    });
    const page = await openPage(door, owner, created, (tab) => {
      observeReads(tab, reads);
      tab.on('request', (request) => {
        if (request.url().includes('/objects/read/')) requests.push(request.url());
      });
      tab.on('websocket', (socket) => {
        socket.on('framesent', ({ payload }) => mints.frame(payload, 'sent'));
        socket.on('framereceived', ({ payload }) => mints.frame(payload, 'received'));
      });
    });
    // Both descriptors must reach the negotiated batch. Its indexed replies
    // arrive independently, so the first decoded tile says nothing about the second.
    await expect.poll(() => minted.map((batch) => batch.length)).toEqual([2]);
    expect(new Set(minted[0])).toEqual(new Set(ids));
    await expect.poll(() => reads.map((read) => read.status())).toEqual([200, 200]);
    for (let index = 1; index <= ids.length; index++) {
      await decodedBlockImage(page, `Batch image ${index}`);
    }
    expect(minted).toHaveLength(1);
    expect(new Set(requests).size).toBe(2);
    expect(requests.length).toBe(2);
    // A second, single grant must never stand in for an unused batch reply.
    expect(
      report()
        .map((row) => row.proofMatches && row.index)
        .sort(),
    ).toEqual([0, 1]);
    expect(reads.map((read) => read.request().method())).toEqual(['GET', 'GET']);
  });
});

// The PNG is identical across the key change. Remember which reference each image had
// when the renderer removed its src to show a placeholder, including in replacement frames.
async function observeImageReferences(page: Page) {
  await page.addInitScript(() => {
    if (window === window.top) return;
    new MutationObserver((records) => {
      for (const { target, oldValue } of records) {
        if (target instanceof HTMLImageElement && oldValue?.startsWith('colab-attachment:'))
          Object.defineProperty(target, 'testImageReference', {
            value: oldValue,
            configurable: true,
          });
      }
    }).observe(document, { subtree: true, attributeFilter: ['src'], attributeOldValue: true });
  });
}

test('page images keep their attachment references after a key change and the second Save', async () => {
  test.setTimeout(180_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const author = await pairBrowser(world, 'image-rekey-author');
    const viewer = await pairBrowser(world, 'image-rekey-viewer');
    const created = createPage(world, 'Rekey images', '<h1>Rekey images</h1>');
    const authorPage = await openPage(door, author, created);
    await expect(
      authorPage.frameLocator('iframe').getByRole('heading', { name: 'Rekey images' }),
    ).toBeVisible();
    const page = await openPage(door, viewer, created, observeImageReferences);
    const navigation = { page: 0, frame: 0, detached: 0 };
    world.onFailure(async () => {
      console.log(`colab-image-rekey-navigation ${JSON.stringify(navigation)}`);
      await Promise.all([attachLiveState(page), reportFrame(page)]);
    });
    await expect(
      page.frameLocator('iframe').getByRole('heading', { name: 'Rekey images' }),
    ).toBeVisible();
    const colab = (args: string[], input?: string) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
    const file = path.join(world.root, 'image.png');
    fs.writeFileSync(file, PNG);
    const old = colab(['attachment', 'attach', created.pageId, file]).attachment
      .attachmentId as string;
    const html = (id: string, short: string) =>
      `<h1>Rekey images</h1>é<img id="full" src="colab-attachment:${id}" alt="Full"><img id="short" src="colab-attachment:${short}" alt="Short">🦀`;
    colab(patchArgs(world, created.pageId, ['--file', '-']), html(old, old.slice(0, 8)));
    const check = async (full: string, short: string) => {
      for (const [id, reference] of [
        ['full', full],
        ['short', short],
      ] as const) {
        const image = page.frameLocator('iframe').locator(`#${id}`);
        await expect(image).toHaveJSProperty(
          'testImageReference',
          `colab-attachment:${reference}`,
          {
            timeout: 30_000,
          },
        );
        const url = (await image.getAttribute('src'))!;
        expect(url).toMatch(/^data:image\/png;base64,/);
        expect(Buffer.from(url.slice(url.indexOf(',') + 1), 'base64')).toEqual(PNG);
        await expect
          .poll(() => image.evaluate((node: HTMLImageElement) => node.naturalWidth))
          .toBe(1);
      }
    };
    await check(old, old.slice(0, 8));
    // Only count navigation during the key change. The reader stays open, but it can replace
    // its renderer. Record counts without logging the viewer or frame URLs.
    page.on('framenavigated', (frame) => {
      if (frame === page.mainFrame()) navigation.page++;
      else if (frame.parentFrame() === page.mainFrame()) navigation.frame++;
    });
    page.on('framedetached', () => navigation.detached++);
    revokeMachine(world, author);
    // The page's next write brings its new epoch, and then the serve rekeys its images.
    colab(['page', 'compact', created.pageId]);
    let current = old;
    await expect
      .poll(
        () => {
          const read = colab(['page', 'read', created.pageId]).source as string;
          const match = read.match(/id="full" src="colab-attachment:([0-9a-f-]+)"/);
          current = match?.[1] ?? old;
          return current !== old && read === html(current, current);
        },
        { timeout: 120_000 },
      )
      .toBe(true);
    await check(current, current);
    expect(navigation.page).toBe(0);
    expect(colab(['page', 'read', created.pageId]).source).toBe(html(current, current));
  });
});
