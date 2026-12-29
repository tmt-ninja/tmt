import { pageAction, openDrawer, drawerAtRest } from '../test/page-actions.js';
import { execFileSync, spawn } from 'node:child_process';
import { createHash, randomUUID } from 'node:crypto';
import { DatabaseSync } from 'node:sqlite';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import {
  expect,
  test,
  type Page,
  type Request,
  type Response,
  type WebSocketRoute,
} from '@playwright/test';
import { observeTabStates, openReaderLink, pairBrowser, startDoor } from './harness/browser.js';
import {
  attachLiveState,
  patchArgs,
  annotationInput,
  recordedAttachments,
  revokeMachine,
  createPage,
  freePort,
  openChat,
  openPage,
  run,
  selectInRenderer,
} from './harness/ask.js';
import {
  attachmentReadReport,
  type MessageMint,
  type ObjectRead,
} from './harness/delivery-diagnostic.js';
import { captureResponsive } from './harness/captures.js';
import { captureForReview, reviewScreenshot } from '../e2e/captures.js';
import { until } from './harness/process.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import { text } from '../src/strings.js';

test.afterEach(disposeActiveWorlds);

const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg==',
  'base64',
);
const bytes = (size: number, seed: number) =>
  Buffer.from(Uint8Array.from({ length: size }, (_, i) => (i * 131 + seed) & 0xff));
const sha = (value: Buffer) => createHash('sha256').update(value).digest('hex');

test('committed page deletion removes file data while retaining fixed namespace accounting', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const author = await pairBrowser(world, 'delete-files-author');
    const created = createPage(world, 'Delete files', '<h1>Delete files</h1>');
    const page = await openPage(door, author, created);
    await expect(
      page.frameLocator('iframe').getByRole('heading', { name: 'Delete files', exact: true }),
    ).toBeVisible();
    const file = path.join(world.workspace, 'delete-files.bin');
    fs.writeFileSync(file, bytes(40 * 1024, 21));
    const colab = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as Record<string, any>;
    colab(['attachment', 'attach', created.pageId, file]);

    // Only inspect this world's actual Remote ledger, read-only. No fixture
    // result or writable helper stands in for the native removal operation.
    const ledger = new DatabaseSync(path.join(world.dataRoot, 'remote', 'objects.db'), {
      readOnly: true,
    });
    try {
      const rows = ledger.prepare("SELECT namespace FROM intents WHERE extension='colab'").all();
      expect(rows).toHaveLength(1);
      const namespace = rows[0]!.namespace as Uint8Array;
      const projection = () =>
        ledger
          .prepare(
            "SELECT COALESCE(SUM(payload_charged),0) AS payload, COALESCE(SUM(entry_held),0) AS entries, COALESCE(SUM(phase IN ('staging','committing')),0) AS active, COUNT(*) AS retained FROM intents WHERE extension='colab' AND namespace=?",
          )
          .get(namespace)!;
      const before = projection();
      expect(before.payload).toBeGreaterThan(40 * 1024);
      expect(before.entries).toBe(1);
      const directory = path.join(
        world.dataRoot,
        'colab',
        'objects',
        'blobs',
        Buffer.from(namespace).toString('hex'),
      );
      expect(fs.existsSync(directory)).toBe(true);

      const deleted = colab(['delete', created.pageId, '--yes']);
      expect(deleted.storage).toBe('freed');
      expect(
        ledger
          .prepare("SELECT state FROM namespaces WHERE extension='colab' AND namespace=?")
          .get(namespace)?.state,
      ).toBe('removed');
      expect(projection()).toEqual({ payload: 0, entries: 0, active: 0, retained: 1 });
      expect(fs.existsSync(directory)).toBe(false);
      // Remote's conservative formula retains OBJECT_RECORD_BYTES (8192)
      // and OBJECT_FENCE_BYTES (4096+512); removal promises file data, not zero allocation.
      const charge = ledger
        .prepare(
          "SELECT COALESCE(SUM(payload_charged),0) + COUNT(*)*8192 + (SELECT COUNT(*)*4608 FROM namespaces WHERE extension='colab' AND namespace=?) AS bytes FROM intents WHERE extension='colab' AND namespace=?",
        )
        .get(namespace, namespace)!.bytes;
      expect(charge).toBe(8192 + 4608);
      expect(charge).toBeLessThan(Number(before.payload) + 8192 + 4608);
      const repeated = colab([
        'delete',
        created.pageId,
        '--yes',
        '--operation-id',
        deleted.operationId,
        '--expected-revision',
        deleted.expectedRevision,
      ]);
      expect(repeated.storage).toBe('freed');
      expect(projection()).toEqual({ payload: 0, entries: 0, active: 0, retained: 1 });
      const human = run(world, world.binaries.colab, [
        'delete',
        created.pageId,
        '--yes',
        '--operation-id',
        deleted.operationId,
        '--expected-revision',
        deleted.expectedRevision,
      ]);
      expect(human).toContain('File data freed. A small fixed record remains.');
      expect(projection()).toEqual({ payload: 0, entries: 0, active: 0, retained: 1 });
    } finally {
      ledger.close();
    }
  });
});

test('files attached in Chat reach a second paired device, preview and download exactly, and survive reload', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const author = await pairBrowser(world, 'attach-author');
    const viewer = await pairBrowser(world, 'attach-viewer');
    const messageMints = new Map<string, MessageMint>();
    const mintSent = new Map<string, number>();
    const reads = new Map<Request, ObjectRead>();
    const report = () => attachmentReadReport([...messageMints.values()], [...reads.values()]);
    let reloading = false;
    let rangeReads = 0;
    let mintBytes = 0;
    let mintReplies = 0;
    // Colab's upgrade does not negotiate compression. Include RFC 6455 length and mask bytes.
    const frameBytes = (payload: string, masked: boolean) => {
      const size = Buffer.byteLength(payload);
      return size + (size < 126 ? 2 : size <= 65_535 ? 4 : 10) + (masked ? 4 : 0);
    };
    const objectResponses: Response[] = [];
    let objectBytes = 0;
    let httpHeaders = 0;
    viewer.context.on('page', (page) =>
      page.on('websocket', (socket) => {
        const reloaded = reloading;
        socket.on('framesent', ({ payload }) => {
          if (typeof payload !== 'string' || !payload.includes('"requestId"')) return;
          const frame = JSON.parse(payload);
          if (frame.type !== 'object') return;
          if (frame.request.method === 'read') rangeReads++;
          if (frame.request.method === 'httpread') {
            expect(frame.request.selector.kind).toBe('message');
            messageMints.set(frame.requestId, { reloaded });
            mintSent.set(frame.requestId, performance.now());
            mintBytes += frameBytes(payload, true);
          }
        });
        socket.on('framereceived', ({ payload }) => {
          if (typeof payload !== 'string' || !payload.includes('"object-result"')) return;
          const frame = JSON.parse(payload);
          const mint = messageMints.get(frame.requestId);
          if (!mint) return;
          const ok = frame.result?.ok;
          mint.id = ok?.result === 'minted-read' && typeof ok.id === 'string' ? ok.id : null;
          mint.code = frame.result?.error?.code;
          mint.waitMs = Math.round(performance.now() - mintSent.get(frame.requestId)!);
          mintReplies++;
          mintBytes += frameBytes(payload, false);
        });
      }),
    );
    viewer.context.on('request', (request) => {
      const id = new URL(request.url()).pathname.split('/objects/read/')[1];
      if (id) reads.set(request, { id });
    });
    viewer.context.on('requestfailed', (request) => {
      const read = reads.get(request);
      if (read) read.failed = true;
    });
    viewer.context.on('response', (response) => {
      if (!response.url().includes('/objects/read/')) return;
      objectResponses.push(response);
      const read = reads.get(response.request());
      if (read) {
        read.status = response.status();
        read.fromServiceWorker = response.fromServiceWorker();
      }
    });
    const created = createPage(world, 'Attachments', '<h1>Attachments</h1>');
    const first = await openPage(door, author, created);
    const second = await openPage(door, viewer, created);
    world.onFailure(async () => {
      console.log(`colab-attachment-reads ${JSON.stringify(report())}`);
      await attachLiveState(second);
    });
    await expect(
      first.frameLocator('iframe').getByRole('heading', { name: 'Attachments', exact: true }),
    ).toBeVisible();

    // Several 32 KiB parts, an ordinary file and bytes that merely look like video.
    const notes = { name: 'notes.txt', mimeType: 'text/plain', buffer: bytes(100 * 1024, 3) };
    const clip = {
      name: 'clip.mp4',
      mimeType: 'video/mp4',
      buffer: Buffer.concat([
        Buffer.from([0, 0, 0, 0x18]),
        Buffer.from('ftypmp42'),
        bytes(200 * 1024, 9),
      ]),
    };
    const picture = { name: 'dot.png', mimeType: 'image/png', buffer: PNG };

    await openChat(first);
    const panel = first.getByTestId('chat-panel');
    const input = await annotationInput(panel);
    await input.fill('Three files');
    const chooser = first.waitForEvent('filechooser');
    await panel.getByRole('button', { name: text.messageAttach }).click();
    await (await chooser).setFiles([notes, clip, picture]);
    await expect(panel.getByTestId('attachment-chip')).toHaveCount(3);
    // Choosing stored nothing: the page's other device sees no message yet.
    await openChat(second);
    await expect(second.getByTestId('chat-panel').getByTestId('comment-entry')).toHaveCount(0);

    await panel
      .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
      .click();
    await expect(recordedAttachments(panel)).toHaveCount(3, { timeout: 30_000 });
    await expect(panel.getByTestId('attachment-chip')).toHaveCount(0);

    const there = second.getByTestId('chat-panel');
    await expect(there.getByTestId('message-attachment')).toHaveCount(3, { timeout: 30_000 });
    let checkedResponses = 0;
    for (const reloaded of [false, true]) {
      if (reloaded) {
        reloading = true;
        await second.reload();
        await openChat(second);
        await expect(there.getByTestId('message-attachment')).toHaveCount(3, { timeout: 30_000 });
      }
      const rows = there.getByTestId('message-attachment');
      const row = (name: string) =>
        rows.filter({ has: second.getByRole('button', { name: `Preview ${name}`, exact: true }) });
      // Visible raster tiles use the same admitted read; non-images remain click-only.
      await expect(rows.filter({ hasText: 'clip.mp4' }).locator('img')).toHaveCount(0);
      await expect(rows.filter({ hasText: 'notes.txt' }).locator('img')).toHaveCount(0);
      // Attachment rows can be present before Chat brings the tile into its scrollport.
      // The preview read starts only after the image tile is in view.
      const tile = row('dot.png').getByRole('button', { name: 'Preview dot.png', exact: true });
      await tile.scrollIntoViewIfNeeded();
      await expect(tile).toBeInViewport();
      await expect(row('dot.png').locator('img')).toHaveAttribute(
        'src',
        /^data:image\/png;base64,/,
      );
      await expect(there.locator('video, audio, object, embed')).toHaveCount(0);
      if (!reloaded) await captureResponsive(second, 'chat-attachments');
      for (const file of [notes, clip, picture]) {
        const download = second.waitForEvent('download');
        if (file === picture) {
          await row(file.name).getByRole('button').click();
          await second
            .locator('.tmt-block-image-viewer')
            .getByRole('button', { name: `Download ${picture.name}`, exact: true })
            .click();
        } else
          await rows
            .filter({ hasText: file.name })
            .getByRole('button', { name: text.attachmentDownload })
            .click();
        const saved = await download;
        expect(saved.suggestedFilename()).toBe(file.name);
        expect(sha(fs.readFileSync((await saved.path())!))).toBe(sha(file.buffer));
        if (file === picture) await second.keyboard.press('Escape');
      }
      // Chromium can discard response bodies on navigation. Wait for late
      // response events and verify each round while its document owns the bytes.
      const afterDownloads = report();
      if (!afterDownloads.complete) {
        console.log(`colab-attachment-reads after downloads ${JSON.stringify(afterDownloads)}`);
        await expect
          .poll(() => report().complete, { message: 'one HTTP response per grant' })
          .toBe(true);
      }
      for (; checkedResponses < objectResponses.length; checkedResponses++) {
        const response = objectResponses[checkedResponses];
        expect(response.status()).toBe(200);
        const body = await response.body();
        expect(body.length).toBe(Number(response.headers()['content-length']));
        expect(response.headers().etag).toBe(`"${sha(body)}"`);
        objectBytes += body.length;
        const sizes = await response.request().sizes();
        expect(sizes.responseBodySize).toBe(body.length);
        httpHeaders += sizes.requestHeadersSize + sizes.responseHeadersSize;
      }
    }
    expect(messageMints.size).toBeGreaterThanOrEqual(6);
    expect(mintReplies).toBe(messageMints.size);
    expect(objectResponses.length).toBe(messageMints.size);
    expect(report().complete).toBe(true);
    expect(rangeReads).toBe(0);
    expect(objectBytes).toBeGreaterThan(2 * (notes.buffer.length + clip.buffer.length));
    // Even after mint control and HTTP headers, the total is below the base64 body alone.
    expect(objectBytes + httpHeaders + mintBytes).toBeLessThan((4 * objectBytes) / 3);
  });
});

test('native attach lists a file for every device, reads back byte-equal, and refuses what it must', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const author = await pairBrowser(world, 'native-author');
    const viewer = await pairBrowser(world, 'native-viewer');
    const created = createPage(world, 'Native attach', '<h1>Native attach</h1>');
    const first = await openPage(door, author, created);
    const second = await openPage(door, viewer, created);
    observeTabStates(world, first, second);
    const colab = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as Record<string, any>;
    const refused = (args: string[], code: RegExp) =>
      expect(() => run(world, world.binaries.colab, [...args, '--json'])).toThrow(code);
    // Every slot of the serve: its name and the files it still holds.
    const slots = () => {
      const found = fs
        .readdirSync(world.dataRoot, { recursive: true, encoding: 'utf8' })
        .filter((entry) => entry.endsWith('attach-slots'));
      expect(found).toHaveLength(1);
      const directory = path.join(world.dataRoot, found[0]!);
      return Object.fromEntries(
        fs.readdirSync(directory).map((name) => [name, fs.readdirSync(path.join(directory, name))]),
      );
    };
    // A finished slot keeps only its small answer: no plaintext, no ciphertext.
    const onlyAnswers = () => Object.values(slots()).every((files) => files.join() === 'slot.json');
    const input = fs.mkdtempSync(path.join(os.tmpdir(), 'colab-native-attach-'));
    const out = fs.mkdtempSync(path.join(os.tmpdir(), 'colab-native-read-'));
    try {
      await expect(
        first.frameLocator('iframe').getByRole('heading', { name: 'Native attach', exact: true }),
      ).toBeVisible();
      const notes = bytes(40 * 1024, 21);
      fs.writeFileSync(path.join(input, 'notes.txt'), notes);
      fs.writeFileSync(path.join(input, 'dot.png'), PNG);

      // The serve seals, uploads and lists the file; the reply carries the exact reference.
      const added = colab(['attachment', 'attach', created.pageId, path.join(input, 'notes.txt')]);
      expect(added.attachment).toMatchObject({
        filename: 'notes.txt',
        mediaType: 'application/octet-stream',
        plaintextBytes: notes.length,
      });
      expect(Object.keys(slots())).toHaveLength(1);
      expect(onlyAnswers()).toBe(true);

      // Every device lists it and downloads the same bytes, live and without a reload.
      await openFiles(first);
      await expectFilesCount(first, 1);
      await expectFilesCount(second, 1);
      const rowsOn = (page: Page) =>
        page
          .getByTestId('files-panel')
          .or(page.locator('dialog[data-panel=files]'))
          .getByTestId('file-row');
      await openFiles(second);
      await expect(rowsOn(second)).toHaveCount(1, { timeout: 30_000 });
      const pending = second.waitForEvent('download');
      await rowsOn(second).first().getByRole('button', { name: text.attachmentDownload }).click();
      const saved = await pending;
      expect(saved.suggestedFilename()).toBe('notes.txt');
      expect(sha(fs.readFileSync((await saved.path())!))).toBe(sha(notes));

      // The reference it printed reads the same bytes back through the serve.
      const reference = path.join(input, 'reference.json');
      fs.writeFileSync(reference, JSON.stringify(added.attachment.reference));
      const read = colab([
        'attachment',
        'read',
        created.pageId,
        '--reference',
        reference,
        '--output',
        out,
      ]);
      expect(sha(fs.readFileSync(read.path as string))).toBe(sha(notes));

      // A picture takes its type from its bytes and previews like a browser upload.
      colab(['attachment', 'attach', created.pageId, path.join(input, 'dot.png')]);
      await expect(rowsOn(second)).toHaveCount(2, { timeout: 30_000 });
      await expect(
        rowsOn(second)
          .filter({ hasText: 'dot.png' })
          .getByRole('button', { name: text.attachmentPreview }),
      ).toHaveCount(1);

      // A reply lost after the serve started: the CLI dies once the file is sealed and uploading,
      // the serve finishes on its own, and the explicit resume of that slot returns the same
      // attachment without a second upload.
      fs.writeFileSync(path.join(input, 'large.bin'), bytes(8 * 1024 * 1024, 3));
      const before = new Set(Object.keys(slots()));
      const child = spawn(
        world.binaries.colab,
        ['attachment', 'attach', created.pageId, path.join(input, 'large.bin'), '--json'],
        { env: world.env(), stdio: ['ignore', 'pipe', 'pipe'] },
      );
      let announced = '';
      let printed = '';
      child.stderr.on('data', (chunk) => (announced += chunk));
      child.stdout.on('data', (chunk) => (printed += chunk));
      const slotOf = () => /slot ([0-9a-f]{32})/.exec(announced)?.[1];
      await expect
        .poll(() => slotOf() ?? `no slot yet; stderr=${announced} stdout=${printed}`, {
          timeout: 30_000,
        })
        .toMatch(/^[0-9a-f]{32}$/);
      const slot = slotOf()!;
      expect(before.has(slot)).toBe(false);
      await expect
        .poll(() => (slots()[slot] ?? []).includes('object'), { timeout: 30_000 })
        .toBe(true);
      child.kill('SIGKILL');
      await expectFilesCount(second, 3, 120_000);
      const resumed = colab(['attachment', 'attach', created.pageId, '--resume', slot]);
      expect(resumed.attachment).toMatchObject({
        filename: 'large.bin',
        plaintextBytes: 8 * 1024 * 1024,
      });
      expect(resumed.slot).toBe(slot);
      // The same attachment again, not a second one, and it reads back byte for byte.
      await expect(rowsOn(second)).toHaveCount(3);
      fs.writeFileSync(reference, JSON.stringify(resumed.attachment.reference));
      const large = colab([
        'attachment',
        'read',
        created.pageId,
        '--reference',
        reference,
        '--output',
        out,
      ]);
      expect(sha(fs.readFileSync(large.path as string))).toBe(sha(bytes(8 * 1024 * 1024, 3)));
      expect(onlyAnswers()).toBe(true);

      // Refusals stage nothing and add no attachment.
      const staged = Object.keys(slots()).length;
      fs.symlinkSync(path.join(input, 'notes.txt'), path.join(input, 'link.txt'));
      fs.writeFileSync(path.join(input, 'big.bin'), Buffer.alloc(8 * 1024 * 1024 + 1));
      refused(
        ['attachment', 'attach', created.pageId, path.join(input, 'absent.txt')],
        /COLAB_INPUT_INVALID/,
      );
      refused(
        ['attachment', 'attach', created.pageId, path.join(input, 'link.txt')],
        /COLAB_INPUT_INVALID/,
      );
      refused(['attachment', 'attach', created.pageId, input], /COLAB_INPUT_INVALID/);
      refused(
        ['attachment', 'attach', created.pageId, path.join(input, 'big.bin')],
        /COLAB_CAPACITY/,
      );
      refused(
        [
          'attachment',
          'attach',
          '20000000-0000-4000-8000-0000000000aa',
          path.join(input, 'notes.txt'),
        ],
        /COLAB_PAGE_NOT_FOUND/,
      );
      refused(
        ['attachment', 'attach', created.pageId, '--resume', 'f'.repeat(32)],
        /COLAB_STATE_MISSING/,
      );
      // A slot belongs to its page: another page cannot resume it.
      const other = createPage(world, 'Other page', '<h1>Other page</h1>');
      refused(['attachment', 'attach', other.pageId, '--resume', slot], /COLAB_STATE_MISSING/);
      expect(Object.keys(slots())).toHaveLength(staged);
      await expect(rowsOn(second)).toHaveCount(3);

      // An archived page refuses before anything is staged.
      run(world, world.binaries.colab, ['archive', created.pageId]);
      refused(
        ['attachment', 'attach', created.pageId, path.join(input, 'notes.txt')],
        /COLAB_PAGE_INACTIVE/,
      );
      expect(Object.keys(slots())).toHaveLength(staged);
    } finally {
      fs.rmSync(input, { recursive: true, force: true });
      fs.rmSync(out, { recursive: true, force: true });
    }
  });
});

/** The Files entry says how many files the page lists (in More for an owner page). */
async function expectFilesCount(page: Page, count: number, timeout = 30_000) {
  await expect(await pageAction(page, 'Files')).toHaveAccessibleName(`${text.files} ${count}`, {
    timeout,
  });
}
async function openFiles(page: Page) {
  const toggle = await pageAction(page, 'Files');
  await expect(toggle).toBeVisible({ timeout: 30_000 });
  await toggle.click();
  await drawerAtRest(page);
  return page.getByTestId('files-panel');
}

for (const width of [1440, 390])
  test(`the Files panel adds files to a page of blocks and takes them off at ${width} (#9447)`, async () => {
    test.setTimeout(180_000);
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const author = await pairBrowser(world, 'block-files');
      world.linkExtensions();
      const cli = (...args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
      const created = cli('create', '--title', 'Notes', '--structured', '--no-open');
      const paragraph = (text: string) =>
        cli('block', 'insert', created.pageId, '--type', 'paragraph', '--text', text);
      for (let line = 1; line <= 30; line++) paragraph(`Line ${line}.`);
      const listed = () =>
        (
          (
            cli('read', created.pageId) as {
              meta: { attachments?: { filename: string }[] };
            }
          ).meta.attachments ?? []
        ).map(({ filename }) => filename);
      const page = await openPage(door, author, created);
      await page.setViewportSize({ width, height: 900 });
      await expect(page.getByText('Line 1.', { exact: true })).toBeVisible({ timeout: 30_000 });
      const capture = async (state: string) => {
        if (!captureForReview) return;
        for (const scheme of ['light', 'dark'] as const) {
          await page.emulateMedia({ colorScheme: scheme });
          // Each opening and change of colour has ended; a pulse never does.
          await page.evaluate(() =>
            Promise.allSettled(
              document
                .getAnimations()
                .filter((one) => Number.isFinite(one.effect?.getComputedTiming().endTime))
                .map((one) => one.finished),
            ).then(() => {}),
          );
          await reviewScreenshot(page, `files-blocks-${state}-${width}-${scheme}.png`);
        }
        await page.emulateMedia({ colorScheme: 'light' });
      };
      const picture = page.locator('[data-block-id]').getByRole('img', { name: 'sketch.png' });
      const card = page.locator('[data-block-id] .tmt-block-file');
      const sketch = await page.evaluate(() => {
        const canvas = Object.assign(document.createElement('canvas'), { width: 480, height: 200 });
        const pen = canvas.getContext('2d')!;
        pen.fillStyle = '#5b7f95';
        pen.fillRect(0, 0, 480, 200);
        return canvas.toDataURL('image/png').split(',')[1]!;
      });
      const picked = [
        { name: 'sketch.png', mimeType: 'image/png', buffer: Buffer.from(sketch, 'base64') },
        { name: 'notes.txt', mimeType: 'text/plain', buffer: Buffer.from('Ship the stack.') },
      ];
      const panel = await openFiles(page);
      const rows = panel.getByTestId('file-row');
      await panel.getByLabel(text.filesChoose, { exact: true }).setInputFiles(picked);
      await panel.getByRole('button', { name: text.filesAdd, exact: true }).click();
      await expect(rows).toHaveCount(2, { timeout: 30_000 });
      await expect(panel.getByRole('status')).toHaveText(text.filesAdded(2));
      await capture('added');
      await page.keyboard.press('Escape');
      await expect(panel).toBeHidden();
      // They stand at the end of the page, which has gone there.
      await expect(picture).toBeInViewport();
      await expect(card).toContainText('notes.txt');
      await capture('page');
      expect(listed()).toEqual(['sketch.png', 'notes.txt']);

      // One Undo takes the blocks and the files away, and Redo brings both back.
      await page.getByText('Line 30.').click();
      await page.keyboard.press('ControlOrMeta+z');
      await expect(picture).toHaveCount(0);
      await expect(card).toHaveCount(0);
      await expect.poll(listed, { timeout: 30_000 }).toEqual([]);
      await page.keyboard.press('ControlOrMeta+Shift+z');
      await expect(picture).toBeVisible();
      await expect.poll(listed, { timeout: 30_000 }).toHaveLength(2);

      await page.reload();
      await expect(card).toContainText('notes.txt', { timeout: 30_000 });
      await expect
        .poll(() => picture.evaluate((node) => (node as HTMLImageElement).naturalWidth))
        .toBeGreaterThan(0);

      // Its card goes with the file, after the person has read so and confirmed.
      await openFiles(page);
      await expect(rows).toHaveCount(2, { timeout: 30_000 });
      const note = rows.filter({ hasText: 'notes.txt' });
      await note.getByRole('button', { name: text.attachRemove }).click();
      const dialog = page.getByRole('dialog', { name: text.filesRemoveTitle('notes.txt') });
      await expect(dialog).toContainText(text.filesRemoveShown(1));
      await capture('remove');
      expect(listed()).toHaveLength(2);
      await dialog.getByRole('button', { name: text.filesRemoveConfirm, exact: true }).click();
      await expect(rows).toHaveCount(1, { timeout: 30_000 });
      await expect(card).toHaveCount(0);
      await expect.poll(listed, { timeout: 30_000 }).toEqual(['sketch.png']);

      // A picture that a mockup shows too is not taken from under it.
      const [{ attachmentId }] = cli('read', created.pageId).meta.attachments;
      const markup = `<p>Plan</p><img src="colab-attachment:${attachmentId}" alt="">`;
      const props = JSON.stringify({ markup });
      cli('block', 'insert', created.pageId, '--type', 'mockup', '--props', props);
      await rows.getByRole('button', { name: text.attachRemove }).click();
      const kept = page.getByRole('dialog', { name: text.filesRemoveTitle('sketch.png') });
      await expect(kept).toContainText(text.filesRemoveAmong, { timeout: 30_000 });
      await expect(
        kept.getByRole('button', { name: text.filesRemoveConfirm, exact: true }),
      ).toBeDisabled();
      await capture('kept');
    });
  });

test('one Add saves every file through a connection that is lost on the way (#8370)', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const author = await pairBrowser(world, 'files-author');
    const created = createPage(world, 'Page files', '<h1>Page files</h1>');
    const lines = new Set<WebSocketRoute>();
    let opened = 0;
    await author.context.routeWebSocket(/\/sync/, (tab) => {
      const server = tab.connectToServer();
      opened++;
      lines.add(tab);
      tab.onClose((code, reason) => {
        lines.delete(tab);
        void server.close({ code, reason });
      });
      server.onClose((code, reason) => {
        lines.delete(tab);
        void tab.close({ code, reason });
      });
    });
    const page = await openPage(door, author, created);
    await expect(
      page.frameLocator('iframe').getByRole('heading', { name: 'Page files', exact: true }),
    ).toBeVisible();
    const panel = await openFiles(page);
    const chips = panel.getByTestId('attachment-chip');
    const rows = panel.getByTestId('file-row');
    const names: string[] = [];
    // The first file, a later one, and the save of all three.
    for (const [when, chip, state] of [
      ['first', 0, 'uploading'],
      ['later', 1, 'uploading'],
      ['save', 2, 'stored'],
    ] as const)
      await test.step(when, async () => {
        const picked = ['a', 'b', 'c'].map((name, n) => ({
          name: `${when}-${name}.txt`,
          mimeType: 'text/plain',
          buffer: bytes(150 * 1024, names.length + n + 1),
        }));
        await panel.getByLabel(text.filesChoose, { exact: true }).setInputFiles(picked);
        await expect(chips).toHaveCount(3);
        names.push(...picked.map(({ name }) => name));
        const before = opened;
        await panel.getByRole('button', { name: text.filesAdd, exact: true }).click();
        await page.waitForFunction(
          ([chip, state]) =>
            document
              .querySelectorAll<HTMLElement>('[data-testid="attachment-chip"]')
              [chip]?.matches(`[data-state="${state}"]`),
          [chip, state] as const,
          { polling: 5 },
        );
        for (const line of lines) await line.close({ code: 1011 });
        await expect(rows).toHaveCount(names.length, { timeout: 30_000 });
        await expect(chips).toHaveCount(0);
        expect(opened).toBeGreaterThan(before);
      });
    const { meta } = JSON.parse(
      run(world, world.binaries.colab, ['read', created.pageId, '--json']),
    ) as { meta: { attachments: { filename: string }[] } };
    expect(meta.attachments.map(({ filename }) => filename).sort()).toEqual([...names].sort());
  });
});

for (const [when, cutAt] of [
  ['before the first upload', 0],
  ['during the first upload', 1],
] as const)
  test(`an Add that found no connection is told, and the next Add saves its files, lost ${when} (#8370)`, async () => {
    test.setTimeout(180_000);
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const author = await pairBrowser(world, 'files-author');
      const created = createPage(world, 'Page files', '<h1>Page files</h1>');
      const lines = new Set<WebSocketRoute>();
      let away = false;
      let adding = false;
      let sent = 0;
      const cut = () => {
        away = true;
        for (const line of lines) void line.close({ code: 1011 });
      };
      await author.context.routeWebSocket(/\/sync/, (tab) => {
        if (away) {
          void tab.close({ code: 1011 });
          return;
        }
        const server = tab.connectToServer();
        lines.add(tab);
        // The request at which the line is cut never arrives, so its answer stays open.
        tab.onMessage((message) => {
          if (away) return;
          if (adding && sent++ === cutAt) cut();
          else server.send(message);
        });
        tab.onClose((code, reason) => {
          lines.delete(tab);
          void server.close({ code, reason });
        });
        server.onClose((code, reason) => {
          lines.delete(tab);
          void tab.close({ code, reason });
        });
      });
      const page = await openPage(door, author, created);
      await expect(
        page.frameLocator('iframe').getByRole('heading', { name: 'Page files', exact: true }),
      ).toBeVisible();
      const panel = await openFiles(page);
      const chips = panel.getByTestId('attachment-chip');
      await panel.getByLabel(text.filesChoose, { exact: true }).setInputFiles(
        ['a', 'b', 'c'].map((name, n) => ({
          name: `${name}.txt`,
          mimeType: 'text/plain',
          buffer: bytes(150 * 1024, n + 1),
        })),
      );
      await expect(chips).toHaveCount(3);
      const add = panel.getByRole('button', { name: text.filesAdd, exact: true });
      adding = true;
      await add.click();
      await expect(panel.getByText(text.filesBlocked.connection)).toBeVisible({ timeout: 45_000 });
      await expect(chips).toHaveCount(3);
      adding = false;
      away = false;
      // The page comes back by itself.
      await expect(add).toBeEnabled({ timeout: 60_000 });
      await add.click();
      await expect(panel.getByTestId('file-row')).toHaveCount(3, { timeout: 45_000 });
      await expect(chips).toHaveCount(0);
    });
  });

test('a file past the unfinished uploads of one connection is refused alone, and the page stays connected (#9348)', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const author = await pairBrowser(world, 'files-author');
    const created = createPage(world, 'Page files', '<h1>Page files</h1>');
    let opened = 0;
    let closed = 0;
    let full = false;
    const refusals: unknown[] = [];
    await author.context.routeWebSocket(/\/sync/, (tab) => {
      const server = tab.connectToServer();
      opened++;
      const ours = new Set<string>();
      let ack: string | Buffer | undefined;
      tab.onMessage((message) => {
        const frame = JSON.parse(String(message));
        if (frame.type === 'ack') ack = message;
        // Eight uploads that were begun and given up stand before the page's own first one.
        if (!full && frame.type === 'object' && frame.request.method === 'begin') {
          full = true;
          for (let n = 0; n < 8; n++) {
            const requestId = randomUUID();
            ours.add(requestId);
            const request = { ...frame.request, transferId: randomUUID() };
            server.send(JSON.stringify({ ...frame, requestId, request }));
          }
          // The serve takes eight requests at once, so the page's own waits for their answers.
          held = message;
          return;
        }
        server.send(message);
      });
      let held: string | Buffer | undefined;
      server.onMessage((message) => {
        const frame = JSON.parse(String(message));
        if (frame.type !== 'object-result' || !ours.delete(frame.requestId)) {
          if (frame.result?.error?.code === 'capacity') refusals.push(frame.result);
          tab.send(message);
          return;
        }
        // Each frame waits for its receipt before a ninth leaves.
        if (ack) server.send(ack);
        if (!ours.size && held) server.send(held);
      });
      server.onClose((code, reason) => {
        closed++;
        void tab.close({ code, reason });
      });
      tab.onClose((code, reason) => {
        closed++;
        void server.close({ code, reason });
      });
    });
    const page = await openPage(door, author, created);
    await expect(
      page.frameLocator('iframe').getByRole('heading', { name: 'Page files', exact: true }),
    ).toBeVisible();
    const panel = await openFiles(page);
    const picked = { name: 'ninth.txt', mimeType: 'text/plain', buffer: bytes(40 * 1024, 1) };
    await panel.getByLabel(text.filesChoose, { exact: true }).setInputFiles([picked]);
    const [before, ended] = [opened, closed];
    await panel.getByRole('button', { name: text.filesAdd, exact: true }).click();
    const chip = panel.getByTestId('attachment-chip');
    await expect(chip).toHaveAttribute('data-state', 'refused', { timeout: 30_000 });
    await expect(chip).toContainText(text.attachRefused.unfinished);
    expect(refusals).toEqual([{ error: { code: 'capacity', limit: 'active-intents' } }]);
    expect([opened, closed]).toEqual([before, ended]);
    // A new connection has room again.
    await page.reload();
    const again = await openFiles(page);
    await again.getByLabel(text.filesChoose, { exact: true }).setInputFiles([picked]);
    await again.getByRole('button', { name: text.filesAdd, exact: true }).click();
    await expect(again.getByTestId('file-row')).toHaveCount(1, { timeout: 30_000 });
  });
});

test('files added to the page reach another device and a read-only link byte-identically, and removal follows', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const author = await pairBrowser(world, 'files-author');
    const viewer = await pairBrowser(world, 'files-viewer');
    const created = createPage(world, 'Page files', '<h1>Page files</h1>');
    const colab = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as Record<string, unknown>;
    colab(['share', 'mode', created.pageId, 'link', '--yes']);
    const added = colab(['share', 'link', 'add', created.pageId, '--yes']);
    const readerPath = added.readerPath as string;
    const first = await openPage(door, author, created);
    const second = await openPage(door, viewer, created);
    await expect(
      first.frameLocator('iframe').getByRole('heading', { name: 'Page files', exact: true }),
    ).toBeVisible();

    const notes = { name: 'notes.txt', mimeType: 'text/plain', buffer: bytes(100 * 1024, 5) };
    const clip = {
      name: 'clip.mp4',
      mimeType: 'video/mp4',
      buffer: Buffer.concat([
        Buffer.from([0, 0, 0, 0x18]),
        Buffer.from('ftypmp42'),
        bytes(200 * 1024, 11),
      ]),
    };
    const picture = { name: 'dot.png', mimeType: 'image/png', buffer: PNG };
    const all = [notes, clip, picture];

    const panel = await openFiles(first);
    await expect(panel.getByText(text.filesEmpty)).toBeVisible();
    const chooser = first.waitForEvent('filechooser');
    await panel.getByLabel(text.filesChoose, { exact: true }).click();
    await (await chooser).setFiles(all);
    await expect(panel.getByTestId('attachment-chip')).toHaveCount(3);
    // Choosing stored and wrote nothing: the other device still shows no files.
    await expect(await pageAction(second, 'Files')).toHaveAccessibleName('Files 0');

    const savedFiles = () => {
      const { meta } = colab(['read', created.pageId]) as {
        meta: { attachments?: { filename: string }[] };
      };
      return (meta.attachments ?? []).map((item) => item.filename).sort();
    };
    await panel.getByRole('button', { name: text.filesAdd, exact: true }).click();
    try {
      await expect(panel.getByTestId('file-row')).toHaveCount(3, { timeout: 30_000 });
    } catch (cause) {
      // #8370: keep distinct failure locations even in the sanitized hosted report.
      const visible = await panel.isVisible();
      const saved = savedFiles().length;
      if (!visible) throw new Error(`Files panel closed with ${saved} files saved`, { cause });
      if (saved !== 3) throw new Error(`Only ${saved} of three files saved`, { cause });
      throw new Error('All three files saved but missing in the open Files panel', { cause });
    }
    expect(savedFiles()).toEqual(all.map((file) => file.name).sort());
    await expect(await pageAction(first, 'Files')).toHaveAccessibleName('Files 3');
    await expect(await pageAction(second, 'Files')).toHaveAccessibleName('Files 3', {
      timeout: 30_000,
    });

    const check = async (page: Page, writer: boolean) => {
      const rows = page
        .getByTestId('files-panel')
        .or(page.locator('dialog[data-panel=files]'))
        .getByTestId('file-row');
      const row = (name: string) => rows.filter({ hasText: name });
      await expect(rows).toHaveCount(3, { timeout: 30_000 });
      await expect(
        row('clip.mp4').getByRole('button', { name: text.attachmentPreview }),
      ).toHaveCount(0);
      await row('dot.png').getByRole('button', { name: text.attachmentPreview }).click();
      await expect(page.locator('.tmt-block-image-viewer img')).toHaveAttribute(
        'src',
        /^data:image\/png;base64,/,
      );
      await expect(page.locator('video, audio, object, embed')).toHaveCount(0);
      // The viewer is a modal dialog over the rows; close it before their controls are used.
      const viewer = page.getByRole('dialog', { name: picture.name, exact: true });
      await viewer.getByRole('button', { name: 'Close', exact: true }).click();
      await expect(viewer).toBeHidden();
      for (const file of all) {
        const download = page.waitForEvent('download');
        await row(file.name).getByRole('button', { name: text.attachmentDownload }).click();
        const saved = await download;
        expect(saved.suggestedFilename()).toBe(file.name);
        expect(sha(fs.readFileSync((await saved.path())!))).toBe(sha(file.buffer));
      }
      await expect(page.getByRole('button', { name: text.attachRemove })).toHaveCount(
        writer ? 3 : 0,
      );
    };

    await openFiles(second);
    await check(second, true);
    await second.reload();
    await openFiles(second);
    await check(second, true);

    const reader = await openReaderLink(world, door, readerPath, 'files-reader');
    await expect(await pageAction(reader.page, 'Files')).toHaveAccessibleName(`${text.files} 3`, {
      timeout: 30_000,
    });
    await openDrawer(reader.page, 'Files');
    await check(reader.page, false);
    await expect(reader.page.getByRole('button', { name: text.attachFiles })).toHaveCount(0);

    // Reading the covered header count dismissed Files; reopen before its next action.
    await openFiles(first);
    // Removing a file removes its row for every device, live.
    await panel
      .getByTestId('file-row')
      .filter({ hasText: 'notes.txt' })
      .getByRole('button', { name: text.attachRemove })
      .click();
    await first.getByRole('button', { name: text.filesRemoveConfirm, exact: true }).click();
    await expect(panel.getByTestId('file-row')).toHaveCount(2, { timeout: 30_000 });
    await expect(await pageAction(second, 'Files')).toHaveAccessibleName('Files 2', {
      timeout: 30_000,
    });
    await expect(await pageAction(reader.page, 'Files')).toHaveAccessibleName(`${text.files} 2`, {
      timeout: 30_000,
    });

    await openDrawer(reader.page, 'Files');
    // Removing a reference ended the earlier display lifetime. Read the remaining picture
    // under the new reference before testing that ending the link disposes its preview.
    await expect(reader.page.locator('.tmt-block-image-viewer')).toHaveCount(0);
    await reader.page
      .getByTestId('file-row')
      .filter({ hasText: 'dot.png' })
      .getByRole('button', { name: text.attachmentPreview })
      .click();
    await expect(reader.page.locator('.tmt-block-image-viewer img')).toBeVisible();
    colab(['share', 'link', 'reset', created.pageId, added.linkId as string, '--yes']);
    await expect(reader.page.getByRole('heading', { name: 'Access ended', level: 2 })).toBeVisible({
      timeout: 60_000,
    });
    await expect(reader.page.locator('img[src^="data:"]')).toHaveCount(0);
    await expect(reader.page.getByTestId('file-row')).toHaveCount(0);
  });
});

test('a foreign write during an upload leaves a message attachment valid; a membership change does not', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const author = await pairBrowser(world, 'fence-author');
    const viewer = await pairBrowser(world, 'fence-viewer');
    const created = createPage(world, 'Fence', '<h1>Fence</h1>');
    let heldPart: { arrived: boolean; wait: Promise<void>; release(): void } | undefined;
    await author.context.routeWebSocket(/\/sync/, (socket) => {
      const server = socket.connectToServer();
      socket.onMessage(async (message) => {
        const frame = JSON.parse(String(message)) as { type: string; request?: { method: string } };
        const held = heldPart;
        if (held && !held.arrived && frame.type === 'object' && frame.request?.method === 'part') {
          held.arrived = true;
          await held.wait;
        }
        server.send(message);
      });
      server.onMessage((message) => socket.send(message));
    });
    const first = await openPage(door, author, created);
    const second = await openPage(door, viewer, created);
    await openChat(first);
    await openChat(second);
    const mine = first.getByTestId('chat-panel');
    const theirs = second.getByTestId('chat-panel');
    const big = {
      name: 'big.bin',
      mimeType: 'application/octet-stream',
      buffer: bytes(3 * 1024 * 1024, 21),
    };
    const sendBig = async (message: string) => {
      let release = () => {};
      heldPart = {
        arrived: false,
        wait: new Promise<void>((resolve) => (release = resolve)),
        release: () => release(),
      };
      await (await annotationInput(mine)).fill(message);
      const chooser = first.waitForEvent('filechooser');
      await mine.getByRole('button', { name: text.messageAttach }).click();
      await (await chooser).setFiles([big]);
      await mine
        .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
        .click();
      await expect.poll(() => heldPart?.arrived).toBe(true);
      await expect(mine.locator('[data-testid=comment-echo][data-echo=pending]')).toContainText(
        message,
      );
    };
    const colab = (args: string[], input?: string) =>
      run(world, world.binaries.colab, [...args, '--json'], input);

    // A foreign write (the page's source moves) while the upload runs: the message still
    // sends with its attachment and no "page changed" notice appears.
    try {
      await sendBig('Big one');
      // The old sender check passes here, while the first part is still held.
      await expect(mine.getByTestId('message-attachment')).toHaveCount(1);
      await expect(mine.getByTestId('attachment-chip')).toHaveCount(0);
      await expect(recordedAttachments(mine)).toHaveCount(0);
      await expect(theirs.getByTestId('message-attachment')).toHaveCount(0);
      colab(
        patchArgs(world, created.pageId, ['--file', '-']),
        '<h1>Fence, moved by another writer</h1>',
      );
    } finally {
      heldPart?.release();
    }
    await expect(recordedAttachments(mine)).toHaveCount(1, { timeout: 120_000 });
    await expect(first.getByText(text.attachAgainPageChanged)).toHaveCount(0);
    await expect(theirs.getByTestId('message-attachment')).toHaveCount(1, { timeout: 30_000 });

    // A membership change (the share mode) while it runs: that upload is no longer valid.
    try {
      await sendBig('Second one');
      colab(['share', 'mode', created.pageId, 'link', '--yes']);
    } finally {
      heldPart?.release();
    }
    const failed = mine.locator('[data-testid=comment-echo][data-echo=failed]');
    await expect(failed.getByRole('alert')).toContainText(text.messageUnsent, { timeout: 120_000 });
    await expect(failed).toContainText('Second one');
    await expect(failed.getByTestId('message-attachment')).toHaveCount(1);
    await expect(recordedAttachments(mine)).toHaveCount(1);
    await expect(theirs.getByTestId('message-attachment')).toHaveCount(1);
  });
});

test('export and attachment read return the same bytes as the browser, and say why they cannot', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const author = await pairBrowser(world, 'export-files-author');
    const created = createPage(world, 'Export files', '<h1>Export files</h1>');
    const first = await openPage(door, author, created);
    const colab = (args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as Record<string, unknown>;
    const out = fs.mkdtempSync(path.join(os.tmpdir(), 'colab-export-files-'));
    try {
      const notes = { name: 'notes.txt', mimeType: 'text/plain', buffer: bytes(40 * 1024, 5) };
      const picture = { name: 'dot.png', mimeType: 'image/png', buffer: PNG };
      const chat = {
        name: 'chat.bin',
        mimeType: 'application/octet-stream',
        buffer: bytes(3000, 7),
      };

      // Two document files through the Files panel and one message attachment through Chat.
      const files = await openFiles(first);
      const chooser = first.waitForEvent('filechooser');
      await files.getByLabel(text.filesChoose, { exact: true }).click();
      await (await chooser).setFiles([notes, picture]);
      await files.getByRole('button', { name: text.filesAdd, exact: true }).click();
      await expect(files.getByTestId('file-row')).toHaveCount(2, { timeout: 30_000 });
      await openChat(first);
      const panel = first.getByTestId('chat-panel');
      await (await annotationInput(panel)).fill('One file');
      const pick = first.waitForEvent('filechooser');
      await panel.getByRole('button', { name: text.messageAttach }).click();
      await (await pick).setFiles([chat]);
      await panel
        .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
        .click();
      // Only a verified record is durable enough for export; the local echo is provisional.
      await expect(
        panel.getByTestId('comment-entry').getByTestId('message-attachment'),
      ).toHaveCount(1, { timeout: 30_000 });
      const originals = new Map([notes, picture, chat].map((file) => [file.name, file.buffer]));

      // The CLI export lists and includes all three, byte for byte, in private files.
      const exported = colab(['export', created.pageId, '--dir', out]);
      const directory = exported.directory as string;
      const manifest = JSON.parse(fs.readFileSync(path.join(directory, 'manifest.json'), 'utf8'));
      type Row = {
        filename: string;
        source: string;
        state: string;
        file?: string;
        sha256?: string;
        reference: Record<string, unknown>;
      };
      const rows = manifest.attachments as Row[];
      expect(rows.map((row) => [row.filename, row.source, row.state]).sort()).toEqual(
        [
          ['chat.bin', 'message', 'included'],
          ['dot.png', 'document', 'included'],
          ['notes.txt', 'document', 'included'],
        ].sort(),
      );
      for (const row of rows) {
        const written = fs.readFileSync(path.join(directory, row.file!));
        expect(sha(written)).toBe(sha(originals.get(row.filename)!));
        expect(row.sha256).toBe(sha(written));
        expect(fs.statSync(path.join(directory, row.file!)).mode & 0o777).toBe(0o600);
      }
      expect(fs.statSync(path.join(directory, 'attachments')).mode & 0o777).toBe(0o700);

      // The browser's Export panel offers the same three files under their own names.
      await openDrawer(first, 'Export page');
      const exportPanel = first.getByRole('region', { name: 'Export page' });
      for (const file of [notes, picture, chat]) {
        const pending = first.waitForEvent('download');
        const row = exportPanel
          .getByRole('list', { name: text.exportAttachments, exact: true })
          .getByRole('listitem')
          .filter({ hasText: file.name });
        await expect(row.locator('.tmt-ui-list-label')).toHaveText(file.name);
        await expect(row.locator('.tmt-ui-list-description')).not.toBeEmpty();
        await row.getByRole('button', { name: text.attachmentDownload }).click();
        const saved = await pending;
        expect(saved.suggestedFilename()).toBe(file.name);
        expect(sha(fs.readFileSync((await saved.path())!))).toBe(sha(file.buffer));
      }
      await first
        .locator('.tmt-ui-drawer[data-panel="export"] .tmt-ui-drawer-header button')
        .click();

      // attachment read returns one file from its manifest reference, and only that file.
      const referenceOf = (name: string) => {
        const file = path.join(out, `${name}.reference.json`);
        fs.writeFileSync(
          file,
          JSON.stringify(rows.find((row) => row.filename === name)!.reference),
        );
        return file;
      };
      const read = (name: string) =>
        colab([
          'attachment',
          'read',
          created.pageId,
          '--reference',
          referenceOf(name),
          '--output',
          out,
        ]);
      const result = read('notes.txt');
      // The extension comes from the verified media type, never from the author's file name: the
      // stored type is decided from the bytes, so arbitrary bytes named notes.txt read as .bin and
      // a real PNG reads as .png.
      expect(path.extname(result.path as string)).toBe('.bin');
      const dot = read('dot.png');
      expect(path.extname(dot.path as string)).toBe('.png');
      expect(sha(fs.readFileSync(dot.path as string))).toBe(sha(picture.buffer));
      expect(sha(fs.readFileSync(result.path as string))).toBe(sha(notes.buffer));
      expect(JSON.stringify(result)).not.toContain(notes.buffer.toString('latin1').slice(0, 64));
      expect(fs.readdirSync(result.directory as string).sort()).toEqual(
        [path.basename(result.path as string), 'manifest.json'].sort(),
      );

      // The page's source moves: the old document reference is stale, a message's is not.
      run(
        world,
        world.binaries.colab,
        patchArgs(world, created.pageId, ['--file', '-']),
        '<h1>Moved</h1>',
      );
      expect(() => read('notes.txt')).toThrow(/COLAB_STALE_BASE/);
      const chatAgain = read('chat.bin');
      expect(path.extname(chatAgain.path as string)).toBe('.bin');
      expect(sha(fs.readFileSync(chatAgain.path as string))).toBe(sha(chat.buffer));
      expect(() =>
        run(world, world.binaries.colab, [
          'attachment',
          'read',
          created.pageId,
          '--reference',
          path.join(out, 'missing.json'),
        ]),
      ).toThrow();

      // With no serve, an export starts none: every row is listed and none is disclosed.
      run(world, world.binaries.colab, ['stop']);
      const offline = colab(['export', created.pageId, '--dir', out]);
      const offlineManifest = JSON.parse(
        fs.readFileSync(path.join(offline.directory as string, 'manifest.json'), 'utf8'),
      );
      expect(
        (offlineManifest.attachments as Row[]).map((row) => [row.state, row.file, row.sha256]),
      ).toEqual(Array(3).fill(['unavailable', undefined, undefined]));
      expect(fs.existsSync(path.join(offline.directory as string, 'attachments'))).toBe(false);
      // A read needs the serve, so the command starts it and returns the same bytes (#8835).
      const started = read('chat.bin');
      expect(sha(fs.readFileSync(started.path as string))).toBe(sha(chat.buffer));
      run(world, world.binaries.colab, ['stop']);
    } finally {
      fs.rmSync(out, { recursive: true, force: true });
    }
  });
});

test('revoking a device rekeys a native document attachment with one complete swap and exact browser and CLI bytes', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const author = await pairBrowser(world, 'rekey-author');
    const viewer = await pairBrowser(world, 'rekey-viewer');
    const created = createPage(world, 'Rekey', '<h1>Rekey</h1>');
    const first = await openPage(door, author, created);
    const second = await openPage(door, viewer, created);
    type Reference = {
      kind: 'document-current';
      attachmentId: string;
      descriptorHash: string;
      contentRevision: string;
    };
    type Row = {
      attachmentId: string;
      filename: string;
      source: string;
      state: string;
      reference: Reference;
      file?: string;
    };
    type Slot = {
      replaces?: string;
      doneMs?: number;
      sealed?: { descriptor: { attachmentId: string; epoch: string; payloadSha256: string } };
    };
    const input = fs.mkdtempSync(path.join(world.root, 'rekey-'));
    const exportPage = () => {
      const result = JSON.parse(
        run(world, world.binaries.colab, ['export', created.pageId, '--dir', input, '--json']),
      ) as { directory: string };
      const manifest = JSON.parse(
        fs.readFileSync(path.join(result.directory, 'manifest.json'), 'utf8'),
      ) as { epoch: string; attachments: Row[] };
      return { ...manifest, directory: result.directory };
    };
    try {
      for (const page of [first, second]) {
        await expect(
          page.frameLocator('iframe').getByRole('heading', { name: 'Rekey', exact: true }),
        ).toBeVisible();
      }
      const notes = bytes(40 * 1024, 33);
      fs.writeFileSync(path.join(input, 'notes.txt'), notes);
      const added = JSON.parse(
        run(world, world.binaries.colab, [
          'attachment',
          'attach',
          created.pageId,
          path.join(input, 'notes.txt'),
          '--json',
        ]),
      ) as { attachment: { attachmentId: string; reference: Reference } };
      await openFiles(second);
      const rows = second
        .getByTestId('files-panel')
        .or(second.locator('dialog[data-panel=files]'))
        .getByTestId('file-row');
      await expect(rows).toHaveCount(1, { timeout: 30_000 });
      const before = exportPage();
      expect(before.attachments).toHaveLength(1);
      expect(before.attachments[0]).toMatchObject({
        attachmentId: added.attachment.attachmentId,
        source: 'document',
        state: 'included',
        reference: added.attachment.reference,
      });
      expect(fs.readFileSync(path.join(before.directory, before.attachments[0]!.file!))).toEqual(
        notes,
      );

      const paths = fs.readdirSync(world.dataRoot, { recursive: true, encoding: 'utf8' });
      const slotDirectories = paths.filter((entry) => entry.endsWith('attach-slots'));
      const databases = paths.filter((entry) => entry.endsWith('/space.db'));
      expect(slotDirectories).toHaveLength(1);
      expect(databases).toHaveLength(1);
      const records = () => {
        const directory = path.join(world.dataRoot, slotDirectories[0]!);
        return fs
          .readdirSync(directory)
          .map(
            (name) =>
              JSON.parse(fs.readFileSync(path.join(directory, name, 'slot.json'), 'utf8')) as Slot,
          );
      };
      const original = records().find(
        (record) => record.sealed?.descriptor.attachmentId === added.attachment.attachmentId,
      )!.sealed!.descriptor;
      expect(original.epoch).toBe(before.epoch);

      // Revoke an actually registered device through the real Remote door, rather than a
      // sharing-mode toggle. The page's next write brings its new epoch, and then the serve
      // rekeys the file. Compaction is a write that adds no content update.
      revokeMachine(world, author);
      run(world, world.binaries.colab, ['compact', created.pageId, '--json']);

      // Wait on the published reference, not on a staging record or a fixed delay. Every
      // sampled snapshot must contain one complete old or new reference, never neither/both.
      const observations: { epoch: string; reference: Reference }[] = [];
      let after = before;
      await until(
        () => {
          after = exportPage();
          expect(after.attachments).toHaveLength(1);
          const row = after.attachments[0]!;
          expect(row).toMatchObject({ filename: 'notes.txt', source: 'document' });
          expect(row.reference).toMatchObject({
            kind: 'document-current',
            attachmentId: row.attachmentId,
          });
          expect(row.reference.descriptorHash).toMatch(/^[a-f0-9]{64}$/);
          expect(row.reference.contentRevision).toMatch(/^v1:/);
          observations.push({ epoch: after.epoch, reference: row.reference });
          return row.attachmentId !== added.attachment.attachmentId && row.state === 'included';
        },
        'the published document reference moved to the new epoch',
        90_000,
      );
      expect(BigInt(after.epoch)).toBe(BigInt(before.epoch) + 1n);
      const current = after.attachments[0]!;
      expect(current.reference.descriptorHash).not.toBe(added.attachment.reference.descriptorHash);
      expect(fs.readFileSync(path.join(after.directory, current.file!))).toEqual(notes);
      await until(
        () => records().some((record) => record.replaces && record.doneMs),
        'the rekey slot settled',
      );
      const replacements = records().filter((record) => record.replaces);
      expect(replacements).toHaveLength(1);
      const swapped = replacements[0]!;
      expect(swapped.replaces).toBe(added.attachment.attachmentId);
      expect(swapped.sealed!.descriptor).toMatchObject({
        attachmentId: current.attachmentId,
        epoch: after.epoch,
      });
      expect(swapped.sealed!.descriptor.payloadSha256).not.toBe(original.payloadSha256);
      for (const observation of observations) {
        const expected =
          observation.reference.attachmentId === added.attachment.attachmentId
            ? added.attachment.reference
            : current.reference;
        expect(observation.reference.attachmentId).toBe(expected.attachmentId);
        expect(observation.reference.descriptorHash).toBe(expected.descriptorHash);
      }

      // Independent, read-only durable evidence: exactly one content update in the new epoch
      // made the swap. Separate remove/add writes or repeated swaps cannot pass this check.
      const swaps = () =>
        Number(
          execFileSync(
            'sqlite3',
            [
              '-readonly',
              path.join(world.dataRoot, databases[0]!),
              `SELECT count(*) FROM receipts WHERE page='${created.pageId}' AND epoch='${after.epoch}' AND namespace='content'`,
            ],
            { encoding: 'utf8' },
          ).trim(),
        );
      expect(swaps()).toBe(1);

      // The surviving browser opens the new epoch and downloads the re-sealed object.
      await second.reload();
      await openFiles(second);
      await expect(rows).toHaveCount(1, { timeout: 30_000 });
      await expect(rows.first()).not.toContainText(text.filesResealing);
      const download = second.waitForEvent('download', { timeout: 30_000 });
      await rows.first().getByRole('button', { name: text.attachmentDownload }).click();
      const saved = await download;
      expect(saved.suggestedFilename()).toBe('notes.txt');
      expect(fs.readFileSync((await saved.path())!)).toEqual(notes);

      // The CLI reads the same new reference byte for byte; the superseded one is stale.
      const reference = path.join(input, 'reference.json');
      fs.writeFileSync(reference, JSON.stringify(current.reference));
      const readArgs = [
        'attachment',
        'read',
        created.pageId,
        '--reference',
        reference,
        '--output',
        input,
        '--json',
      ];
      const read = JSON.parse(run(world, world.binaries.colab, readArgs)) as {
        directory: string;
        path: string;
      };
      expect(fs.readFileSync(read.path)).toEqual(notes);
      fs.writeFileSync(reference, JSON.stringify(added.attachment.reference));
      expect(() => run(world, world.binaries.colab, readArgs)).toThrow(/COLAB_STALE_BASE/);
      const reopened = exportPage();
      expect(reopened.attachments).toHaveLength(1);
      expect(reopened.attachments[0]).toMatchObject({
        attachmentId: current.attachmentId,
        state: 'included',
        reference: current.reference,
      });
      expect(swaps()).toBe(1);
      expect(records().filter((record) => record.replaces)).toHaveLength(1);
    } finally {
      fs.rmSync(input, { recursive: true, force: true });
    }
  });
});

for (const surface of ['chat', 'thread'] as const)
  test(`pending row and panel drops stay local on the served ${surface}`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const author = await pairBrowser(world, `pending-${surface}`);
      const created = createPage(
        world,
        'Pending attachments',
        '<h1>Pending attachments</h1><p id="quote">A real page quote.</p>',
      );
      const page = await openPage(door, author, created);
      await expect(page.frameLocator('iframe').locator('#quote')).toBeVisible();
      const picture = Buffer.from(
        await page.evaluate(() => {
          const canvas = document.createElement('canvas');
          canvas.width = 600;
          canvas.height = 360;
          const context = canvas.getContext('2d')!;
          const gradient = context.createLinearGradient(0, 0, 600, 360);
          gradient.addColorStop(0, '#4387a7');
          gradient.addColorStop(1, '#a3be8c');
          context.fillStyle = gradient;
          context.fillRect(0, 0, 600, 360);
          return canvas.toDataURL('image/png').split(',')[1];
        }),
        'base64',
      );
      if (surface === 'chat') await openChat(page);
      else {
        await selectInRenderer(page, '#quote');
        await page.getByTestId('selection-ask').click();
        const fresh = page.locator('.annotation-new');
        await (await annotationInput(fresh)).fill('Start this thread.');
        await fresh
          .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
          .click();
      }
      const panel =
        surface === 'chat'
          ? page.locator('.tmt-side-panel .discussion-region[data-panel="chat"]')
          : page.getByTestId('comment-thread').first();
      const input = await annotationInput(panel);
      await input.fill('A posted image at the message edge.');
      const attachName = text.attachFiles;
      const posted = page.waitForEvent('filechooser');
      await panel.getByRole('button', { name: attachName, exact: true }).click();
      await (
        await posted
      ).setFiles([{ name: 'posted.png', mimeType: 'image/png', buffer: picture }]);
      await panel
        .getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/, exact: true })
        .click();
      // The native verified read has a 30-second bound, including object-channel reads.
      await expect(panel.locator('.attachment-thumbnail img')).toBeVisible({ timeout: 30_000 });
      await input.fill('Pending files remain local until Send.');
      const editor = await input.elementHandle();
      const chooser = page.waitForEvent('filechooser');
      await panel.getByRole('button', { name: attachName, exact: true }).click();
      await (
        await chooser
      ).setFiles([
        { name: 'first.png', mimeType: 'image/png', buffer: picture },
        { name: 'second.png', mimeType: 'image/png', buffer: picture },
        {
          name: 'notes-with-a-long-filename.txt',
          mimeType: 'text/plain',
          buffer: Buffer.from('Notes'),
        },
      ]);
      const row = panel.locator('.attachment-pending-row');
      await expect(row.locator('img')).toHaveCount(2);
      await expect(panel.getByTestId('attachment-chip')).toHaveCount(3);
      const capture = async (state: string, width: number, theme: string) => {
        const directory = process.env.COLAB_2554_COMPOSER_CAPTURE_DIR;
        if (directory)
          await page.screenshot({
            path: path.join(directory, `served-${surface}-${state}-${width}-${theme}.png`),
          });
      };
      for (const [width, theme] of [
        [1440, 'light'],
        [390, 'dark'],
      ] as const) {
        await page.setViewportSize({ width, height: 900 });
        await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
        const edges = await panel.evaluate((panel) => {
          const text = panel.querySelector('.rich-input-field p')!.getBoundingClientRect().left;
          return [
            panel.querySelector('.attachment-pending-item')!,
            panel.querySelector('.conversation-turn .comment-body')!,
          ].map((node) => Math.abs(node.getBoundingClientRect().left - text));
        });
        // The pending item shares the input text's edge. A thread's field is the shared composer's
        // box on the message column, so its text sits 9px in (a 1px edge and 8px padding); Chat's own
        // message is a bubble at the panel's end, not on that column (#7026).
        expect(edges[0]).toBeLessThanOrEqual(1);
        if (surface !== 'chat') expect(Math.abs(edges[1] - 9)).toBeLessThanOrEqual(1);
        await page.mouse.move(0, 0);
        await capture('pending', width, theme);
      }
      // Take both pending captures before refusal feedback changes the panel.
      for (const [width, theme] of [
        [1440, 'light'],
        [390, 'dark'],
      ] as const) {
        await page.setViewportSize({ width, height: 900 });
        await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
        const overlay = panel.getByTestId('attachment-drop-overlay');
        const drag = await page.evaluateHandle(() => {
          const data = new DataTransfer();
          data.items.add(new File(['Notes'], 'drop.txt', { type: 'text/plain' }));
          return data;
        });
        await panel.dispatchEvent('dragenter', { dataTransfer: drag });
        await expect(overlay).toHaveText(
          `⤓ Drop to attach to ${surface === 'chat' ? 'Chat' : 'this thread'}`,
        );
        await capture('overlay-ok', width, theme);
        await panel.dispatchEvent('dragleave', { dataTransfer: drag });
        const refused = await page.evaluateHandle(() => {
          const data = new DataTransfer();
          data.items.add(new File([], 'empty.txt', { type: 'text/plain' }));
          return data;
        });
        await panel.dispatchEvent('dragenter', { dataTransfer: refused });
        await expect(overlay).toHaveText('✕ Empty files cannot be attached.');
        await capture('overlay-refused', width, theme);
        await panel.dispatchEvent('drop', { dataTransfer: refused });
        await expect(overlay).toHaveCount(0);
        await expect(panel.getByTestId('attachment-chip')).toHaveCount(3);
        await input.focus();
        expect(await input.evaluate((node, original) => node === original, editor)).toBe(true);
        await drag.dispose();
        await refused.dispose();
      }
      // Native publication still contains only the explicitly sent image.
      const listed = JSON.parse(
        run(world, world.binaries.colab, ['threads', created.pageId, '--json']),
      );
      expect(JSON.stringify(listed)).not.toContain('first.png');
      expect(JSON.stringify(listed)).not.toContain('second.png');
      expect(JSON.stringify(listed)).not.toContain('empty.txt');
      await panel.getByRole('button', { name: 'Remove first.png', exact: true }).press('Enter');
      await expect(input).toBeFocused();
      await expect(panel.getByTestId('attachment-chip')).toHaveCount(2);
    });
  });

import {holdRead,finishRead} from '../test/attachment-page.js';
import {openSource} from './harness/page-source.js';
for(const surface of ['chat','thread','files','source','answer']) for(const end of surface==='source'?['remove']:surface==='chat'?['send','remove','fail']:['send','remove'])
test('QA430 '+surface+' '+end,async()=>{
 test.setTimeout(420000);
 await withWorld(async world=>{
 const door=await startDoor(world,await freePort());
 const author=await pairBrowser(world,'slow-file',{talk:true});
 const agent=surface==='answer'?await world.startAgent('slow-answer',{gated:true}):null;
 const id='10000000-0000-4000-8000-000000000096';
 const created=agent?createPage(world,'Question','<h1>Review</h1><tmt-question data-id="'+id+'" data-kind="short"><p data-question>Which heading?</p></tmt-question>',agent.pane,[{id,agent:agent.id}]):createPage(world,'Files','<p id="quote">A real page quote.</p>');
 const page=await openPage(door,author,created);
 const shot=(name:string)=>page.screenshot({path:process.env.COLAB_CAPTURE_DIR+'/'+surface+'-'+end+'-'+name+'.png'});
 world.onFailure(async()=>{await shot('failure');});
 const slow={name:'slow.png',mimeType:'image/png',buffer:Buffer.concat([PNG,Buffer.alloc(5*1024*1024)])};
 const small={name:'small.txt',mimeType:'text/plain',buffer:Buffer.from('ready')};
 await holdRead(page,slow.name);
 if(agent){
  await page.locator('.question-line').click();
  const field=page.getByLabel('Your answer',{exact:true});
  await field.fill('Use this heading');
  await field.evaluate((node,b64)=>{
   const data=new DataTransfer();
   const bytes=Uint8Array.from(atob(b64),c=>c.charCodeAt(0));
   data.items.add(new File([bytes],'first.png',{type:'image/png'}));
   data.items.add(new File([bytes,new Uint8Array(5242880)],'slow.png',{type:'image/png'}));
   node.dispatchEvent(new ClipboardEvent('paste',{clipboardData:data,bubbles:true,cancelable:true}));
  },PNG.toString('base64'));
  const send=page.getByRole('button',{name:/^Send/});
  await expect(page.getByText('Reading…')).toBeVisible();
  await expect(send).toBeDisabled();
  await shot('held');
  if(end==='remove')await page.getByRole('button',{name:'Remove slow.png'}).click();
  await finishRead(page);
  await expect(send).toBeEnabled();
  await expect(page.getByTestId('attachment-chip')).toHaveCount(end==='remove'?1:2);
  if(end==='send'){
    await send.click();
    const row=page.locator('.question-line');
    await expect(row).toHaveAttribute('data-state','answered',{timeout:60000});
    await expect(row).toHaveAttribute('aria-expanded','false');
    const cli=(args:string[])=>JSON.parse(run(world,world.binaries.colab,[...args,'--json']));
    const comments=cli(['threads',created.pageId]).threads.flatMap((t:any)=>t.comments)
      .filter((c:any)=>c.questionId===id && c.body.includes('Use this heading'));
    expect(comments).toHaveLength(1);
    const files=comments[0].attachments;
    expect(files.map((f:any)=>f.name).sort()).toEqual(['first.png','slow.png']);
    expect(new Set(files.map((f:any)=>f.id)).size).toBe(2);
    const out=fs.mkdtempSync(path.join(os.tmpdir(),'qa430-answer-'));
    try{
      for(const f of files){
        const saved=cli(['attachment','read',created.pageId,f.id,'--output',out]);
        const bytes=fs.readFileSync(saved.path);
        expect(bytes.equals(f.name==='first.png'?PNG:slow.buffer)).toBe(true);
        console.log('QA430 stored with answer, bytes matched',f.name,bytes.length);
      }
    }finally{fs.rmSync(out,{recursive:true,force:true});}
    await row.click();
    const answer=page.locator('.question-answer:visible');
    await expect(answer).toContainText('Use this heading');
    await expect(answer.getByTestId('message-attachment')).toHaveCount(2);
    for(const name of ['first.png','slow.png']){
      await expect(answer.getByRole('button',{name:'Preview '+name,exact:true})).toBeVisible();
      await expect(answer.getByRole('img',{name,exact:true})).toBeVisible({timeout:30000});
    }
    await shot('opened');
  }else await expect(field).toHaveValue('Use this heading');
  return;
 }
 await expect(page.frameLocator('iframe').locator('#quote')).toBeVisible();
 if(surface==='files'||surface==='source'){
  if(surface==='source'){
   const box=await openSource(page);
   await box.fill('<p id="quote">Changed source</p>');
   await page.evaluate(()=>{
    const send=WebSocket.prototype.send;
    const pending:Array<()=>void>=[];
    WebSocket.prototype.send=function(data){pending.push(()=>send.call(this,data))};
    (window as any).resumeSave=()=>{WebSocket.prototype.send=send;pending.forEach(fn=>fn())};
   });
   const save=page.getByRole('button',{name:text.save,exact:true});
   await save.click();
   await expect(save).toHaveAttribute('aria-busy','true');
  }
  const panel=await openFiles(page);
  await panel.getByLabel(text.filesChoose,{exact:true}).setInputFiles([small,slow]);
  const add=panel.getByRole('button',{name:text.filesAdd,exact:true});
  await add.click();
  await expect(panel.getByText('Reading…')).toBeVisible();
  await expect(panel.getByTestId('file-row')).toHaveCount(0);
  await shot('held');
  if(end==='remove'){
   await panel.getByRole('button',{name:'Remove staged file slow.png'}).click();
   await expect(panel.getByText(text.filesBlocked.unread)).toBeVisible();
   if(surface==='source'){
    await page.evaluate(()=>(window as any).resumeSave());
    await expect(page.frameLocator('iframe').locator('#quote')).toHaveText('Changed source',{timeout:30000});
   }
   await expect(panel.getByTestId('attachment-chip')).toContainText('small.txt');
   await expect(panel.getByTestId('file-row')).toHaveCount(0);
   await add.click();
  }
  await finishRead(page);
  await expect(panel.getByTestId('file-row')).toHaveCount(end==='send'?2:1,{timeout:60000});
  return;
 }
 if(surface==='chat')await openChat(page);
 else{
  await selectInRenderer(page,'#quote');await page.getByTestId('selection-ask').click();
  const fresh=page.locator('.annotation-new');
  await (await annotationInput(fresh)).fill('Start this thread.');
  await fresh.getByRole('button',{name:/^(?:Send(?: · to .+)?|Comment)$/}).click();
 }
 const panel=surface==='chat'?page.getByTestId('chat-panel'):page.getByTestId('comment-thread').first();
 const input=await annotationInput(panel);
 const entries=panel.getByTestId('comment-entry');
 const offset=surface==='chat'?0:1;
 const rounds=surface==='chat'&&end==='send'?10:1;
 for(let i=0;i<rounds;i++){
  const msg='All together round '+(i+1)+'.';
  await input.fill(msg);
  const chooser=page.waitForEvent('filechooser');
  await panel.getByRole('button',{name:text.attachFiles,exact:true}).click();
  await (await chooser).setFiles([small,slow]);
  const send=panel.getByRole('button',{name:/^(?:Send(?: · to .+)?|Comment)$/});
  await send.click();
  await expect(panel.getByText('Reading…')).toBeVisible();
  await expect(entries).toHaveCount(offset+i);
  if(!i)await shot('held');
  if(end==='remove')await panel.getByRole('button',{name:'Remove slow.png'}).click();
  await finishRead(page,end!=='fail');
  if(end==='send'){
   await expect(recordedAttachments(panel)).toHaveCount((i+1)*2,{timeout:60000});
   await expect(entries).toHaveCount(offset+i+1);
   const entry=entries.filter({hasText:msg});
   await expect(entry).toHaveCount(1);
   await expect(entry.getByTestId('message-attachment')).toHaveCount(2);
   await expect(panel.getByTestId('attachment-chip')).toHaveCount(0);
   console.log(surface,'confirmed pair',i+1);
  }else{
   await expect(panel.getByTestId('attachment-chip')).toContainText('small.txt');
   await expect(input).toHaveText(msg,{useInnerText:true});
   await expect(entries).toHaveCount(offset);
   if(end==='fail')await expect(panel.getByTestId('attachment-notice')).toBeVisible();
  }
 }
 await shot('result');
 if(surface==='chat'&&end==='send'){
  await page.reload();await openChat(page);
  await expect(entries).toHaveCount(10);
  await expect(recordedAttachments(panel)).toHaveCount(20,{timeout:30000});
 }
 });
});
