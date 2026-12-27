import { describe, expect, it, vi } from 'vite-plus/test';
import type { attachment } from '@tmt/colab-client';
import type { AttachmentBinding, AttachmentReference } from '../src/attachment-service.js';
import { AttachmentReadError } from '../src/attachments.js';
import { BlockImageSession } from '../src/block-image-session.js';
import { blockImages } from '../src/block-image-list.js';
import { drawnImage } from '../src/block-images.js';
import type { BlockRecord } from '../src/block-model.js';

const block = (props: Record<string, unknown>): BlockRecord => ({
  id: 'i',
  type: 'image',
  parent: 'root',
  pos: 'V',
  props,
  deleted: false,
});

describe('image blocks (#6005 image step)', () => {
  it('reads images as plain values, with alt from the caption or file name, and validated enums', () => {
    const read = blockImages(
      block({
        layout: 'grid',
        size: 'xl',
        images: [
          { src: 'colab-attachment:a1b2c3d4', alt: 'Sketch' },
          { src: 'colab-attachment:a1b2c3d4', caption: 'Phone' },
          { src: 'colab-attachment:a1b2c3d4', filename: 'menu.png' },
          { src: 42 },
          'not an image',
        ],
      }),
    );
    expect(read.layout).toBe('grid');
    expect(read.size).toBe('m');
    expect(read.images.map((image) => image.alt)).toEqual(['Sketch', 'Phone', 'menu.png']);
    expect(blockImages(block({ layout: '<b>' })).layout).toBe('carousel');
  });
  it('draws the spec states: read, loading, failed with Retry, and never-fetched not-found tiles', () => {
    const held = '11111111-1111-4111-8111-111111111111';
    const other = '22222222-2222-4222-8222-222222222222';
    const source = {
      binding: {} as never,
      descriptors: [held, other].map((attachmentId) => ({
        attachmentId,
        mediaType: 'image/png',
        plaintextBytes: '68',
      })) as never,
    };
    const found = new Map([
      [
        `colab-attachment:11111111`,
        { reference: 'colab-attachment:11111111', url: 'data:image/png;base64,x' },
      ],
      [
        `colab-attachment:${other}`,
        { reference: `colab-attachment:${other}`, reason: 'unavailable' as const },
      ],
    ]);
    const spec = (reference: string) => ({ reference, alt: 'A' });
    const retried: string[] = [];
    const draw = (reference: string) =>
      drawnImage(spec(reference), found, source, (r) => retried.push(r));
    expect(draw('colab-attachment:11111111')).toMatchObject({
      src: 'data:image/png;base64,x',
      status: 'ready',
    });
    const failed = draw(`colab-attachment:${other}`);
    expect(failed).toMatchObject({ src: '', status: 'error' });
    failed.onRetry?.();
    expect(retried).toEqual([`colab-attachment:${other}`]);
    // Held but not read yet: the grey tile.
    expect(drawnImage(spec(`colab-attachment:${held}`), new Map(), source).status).toBe('loading');
    // Not on the page: not found, no Retry.
    expect(draw('colab-attachment:ffffffff')).toEqual({
      src: '',
      alt: 'A',
      status: 'not-found',
      notice: 'File not found',
    });
    // Any other source is never fetched.
    for (const outside of [
      'https://example.com/x.png',
      'data:image/png;base64,AAAA',
      'javascript:x',
    ])
      expect(draw(outside)).toEqual({
        src: '',
        alt: 'A',
        status: 'not-found',
        notice: 'Image not shown on this page',
      });
    // No attachment access here: nothing is read.
    expect(
      drawnImage(spec('colab-attachment:11111111'), found, { descriptors: source.descriptors })
        .notice,
    ).toBe('Image not available here');
  });
});

const raster = Uint8Array.from(
  Buffer.from(
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg==',
    'base64',
  ),
);
const descriptor = (n: number) =>
  ({
    attachmentId: `11111111-1111-4111-8111-${String(n).padStart(12, '0')}`,
    mediaType: 'image/png',
    plaintextBytes: String(raster.length),
  }) as attachment.AttachmentDescriptor;

it('queues beyond the parallel bound and lets visible images through before distant ones', async () => {
  const files = Array.from({ length: 11 }, (_, i) => descriptor(i));
  const reads: { file: attachment.AttachmentDescriptor; finish(): void }[] = [];
  const open = vi.fn(
    (_reference: AttachmentReference, file: attachment.AttachmentDescriptor) =>
      new Promise<Uint8Array>((resolve) =>
        reads.push({ file, finish: () => resolve(raster.slice()) }),
      ),
  );
  const session = new BlockImageSession(
    { open } as unknown as AttachmentBinding,
    undefined,
    async () => true,
  );
  try {
    files.forEach((file, i) => session.watch(file, { priority: () => 10 - i, changed() {} }));
    for (let i = 0; i < 11; i++) {
      await vi.waitFor(() => expect(reads.length).toBe(Math.min(4 + i, 11)));
      expect(reads[i].file).toBe(files[10 - i]);
      reads[i].finish();
    }
    await vi.waitFor(() =>
      expect(files.every((file) => session.result(file) && 'url' in session.result(file)!)).toBe(
        true,
      ),
    );
    expect(open).toHaveBeenCalledTimes(11);
  } finally {
    session.close();
  }
});

it('retries only the transient image and revokes cached originals on access loss and teardown', async () => {
  vi.useFakeTimers();
  let scope = 'authorized';
  const file = descriptor(1),
    unrelated = descriptor(2);
  const open = vi
    .fn()
    .mockRejectedValueOnce(new AttachmentReadError('changed'))
    .mockImplementation(async () => raster.slice());
  const binding = { open, scope: () => scope } as unknown as AttachmentBinding;
  const session = new BlockImageSession(binding, scope, async () => true);
  const changed = vi.fn();
  const watch = (value: attachment.AttachmentDescriptor) =>
    session.watch(value, { priority: () => 0, changed });
  try {
    watch(file);
    watch(unrelated);
    await vi.advanceTimersByTimeAsync(0);
    expect(open).toHaveBeenCalledTimes(2);
    expect(session.result(file)).toBeUndefined();
    expect(session.result(unrelated)).toHaveProperty('url');
    await vi.advanceTimersByTimeAsync(100);
    expect(open).toHaveBeenCalledTimes(3);
    expect(open.mock.calls[2][1]).toBe(file);
    const result = session.result(file);
    expect(result).toHaveProperty('url');
    if (!result || !('url' in result)) throw new Error('Original URL missing');
    expect(new Uint8Array(await (await fetch(result.url)).arrayBuffer())).toEqual(raster);

    session.sync([{ ...file }, unrelated, descriptor(3)]);
    expect(session.result({ ...file })).toEqual(result);
    expect(open).toHaveBeenCalledTimes(3);

    scope = 'blocked';
    expect(session.result(file)).toBeUndefined();
    session.close();
    await expect(fetch(result.url)).rejects.toThrow();
    const replacement = new BlockImageSession(binding, scope, async () => true);
    try {
      expect(replacement.result(file)).toBeUndefined();
    } finally {
      replacement.close();
    }
  } finally {
    session.close();
    vi.useRealTimers();
  }
});

it('keeps an image in sight while the connection is replaced, and drops it with the access', async () => {
  let scope = 'one';
  const file = descriptor(1);
  let answer!: (bytes: Uint8Array) => void;
  const open = vi
    .fn()
    .mockImplementationOnce(async () => raster.slice())
    .mockImplementation(() => new Promise<Uint8Array>((resolve) => (answer = resolve)));
  const binding = { open, scope: () => scope } as unknown as AttachmentBinding;
  const blobs = async () => true;
  const first = new BlockImageSession(binding, scope, blobs);
  const watching = { priority: () => 0, changed: vi.fn() };
  first.watch(file, watching);
  await vi.waitFor(() => expect(first.result(file)).toHaveProperty('url'));
  const shown = first.result(file) as { url: string };

  // Away: the image stays, and nothing is read.
  scope = 'closed';
  expect(first.result(file)).toEqual(shown);
  first.watch(descriptor(2), watching);
  await Promise.resolve();
  expect(open).toHaveBeenCalledOnce();

  // Back under another admission: the image stays until the new read settled.
  scope = 'two';
  const second = new BlockImageSession(binding, scope, blobs, first);
  first.close();
  second.watch(file, watching);
  await vi.waitFor(() => expect(open).toHaveBeenCalledTimes(2));
  expect(second.result(file)).toEqual(shown);
  expect((await fetch(shown.url)).ok).toBe(true);
  answer(raster.slice());
  await vi.waitFor(() => expect(second.result(file)).not.toEqual(shown));
  await expect(fetch(shown.url)).rejects.toThrow();

  const last = second.result(file) as { url: string };
  scope = 'blocked';
  expect(second.result(file)).toBeUndefined();
  const none = new BlockImageSession(binding, scope, blobs, second);
  expect(none.result(file)).toBeUndefined();
  second.close();
  none.close();
  await expect(fetch(last.url)).rejects.toThrow();
});

it('keeps an authorized full raster in the session cache when the shell blocks blob images', async () => {
  let bytes: Uint8Array | undefined;
  const open = vi.fn(async () => (bytes = raster.slice()));
  const blobImages = vi.fn(async () => {
    expect(open).toHaveBeenCalledOnce();
    return false;
  });
  let encoded: Blob | undefined;
  const dataUrl = `data:image/png;base64,${Buffer.from(raster).toString('base64')}`;
  vi.stubGlobal(
    'FileReader',
    class {
      result = dataUrl;
      onload?: () => void;
      readAsDataURL(blob: Blob) {
        encoded = blob;
        this.onload?.();
      }
    },
  );
  let scope = 'authorized';
  const binding = { open, scope: () => scope } as unknown as AttachmentBinding;
  const session = new BlockImageSession(binding, scope, blobImages);
  const file = descriptor(1);
  try {
    expect(blobImages).not.toHaveBeenCalled();
    const reading = new Promise<void>((resolve) =>
      session.watch(file, { priority: () => 0, changed: resolve }),
    );
    await reading;
    expect(session.result(file)).toEqual({ url: dataUrl });
    expect(new Uint8Array(await encoded!.arrayBuffer())).toEqual(raster);
    expect(bytes?.every((byte) => byte === 0)).toBe(true);
    session.sync([{ ...file }, descriptor(2)]);
    expect(session.result(file)).toEqual({ url: dataUrl });
    expect(open).toHaveBeenCalledOnce();

    scope = 'blocked';
    expect(session.result(file)).toBeUndefined();
  } finally {
    session.close();
    vi.unstubAllGlobals();
  }
});

it('does not mint a raster URL if access ends while the policy probe is pending', async () => {
  let allow!: (supported: boolean) => void;
  const support = new Promise<boolean>((resolve) => {
    allow = resolve;
  });
  const probe = vi.fn(() => support);
  const plaintext = raster.slice();
  const open = vi.fn(async () => plaintext);
  const url = vi.spyOn(URL, 'createObjectURL');
  const publish = vi.fn();
  const session = new BlockImageSession({ open } as unknown as AttachmentBinding, undefined, probe);
  try {
    session.watch(descriptor(1), { priority: () => 0, changed: publish });
    await vi.waitFor(() => expect(probe).toHaveBeenCalledOnce());
    session.close();
    allow(true);
    await vi.waitFor(() => expect(plaintext.every((byte) => byte === 0)).toBe(true));
    expect(url).not.toHaveBeenCalled();
    expect(publish).not.toHaveBeenCalled();
    expect(session.result(descriptor(1))).toBeUndefined();
  } finally {
    session.close();
    url.mockRestore();
  }
});
