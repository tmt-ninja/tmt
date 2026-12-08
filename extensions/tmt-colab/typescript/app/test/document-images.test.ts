import { afterEach, expect, it, vi } from 'vite-plus/test';
import type { attachment } from '@tmt/colab-client';
import type { AttachmentBinding } from '../src/attachment-service.js';
import { DocumentImages, IMAGE_BYTES, type DocumentImage } from '../src/document-images.js';

const id = '11111111-1111-4111-8111-111111111111';
const descriptor = (attachmentId = id, mediaType = 'image/png', plaintextBytes = '68') =>
  ({ attachmentId, mediaType, plaintextBytes }) as attachment.AttachmentDescriptor;
const PNG = Uint8Array.from(
  Buffer.from(
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg==',
    'base64',
  ),
);
function binding(
  open: AttachmentBinding['open'] = vi.fn(async () => PNG.slice()),
  scope = () => 'admitted',
) {
  return { open, scope } as unknown as AttachmentBinding;
}
function display() {
  vi.stubGlobal(
    'FileReader',
    class {
      result = 'data:image/png;base64,verified';
      onload?: () => void;
      readAsDataURL() {
        this.onload?.();
      }
    },
  );
}
afterEach(() => vi.unstubAllGlobals());

it('admits only current document descriptors, resolving unique short and full aliases once', async () => {
  display();
  const open = vi.fn(async () => PNG.slice());
  const result: DocumentImage[] = [];
  const images = new DocumentImages(
    { binding: binding(open), descriptors: [descriptor()] },
    () => true,
  );
  await images.resolve(
    [`colab-attachment:11111111`, `colab-attachment:${id}`, 'colab-attachment:99999999'],
    (image) => result.push(image),
  );
  expect(open).toHaveBeenCalledExactlyOnceWith({ kind: 'document' }, descriptor());
  expect(result).toEqual([
    { reference: 'colab-attachment:11111111', url: 'data:image/png;base64,verified' },
    { reference: `colab-attachment:${id}`, url: 'data:image/png;base64,verified' },
    { reference: 'colab-attachment:99999999', reason: 'unavailable' },
  ]);
});
it('does not read ambiguous, non-raster or absent-backend references', async () => {
  const open = vi.fn();
  const descriptors = [
    descriptor(),
    descriptor('11111111-2222-4222-8222-222222222222'),
    descriptor('33333333-3333-4333-8333-333333333333', 'application/pdf'),
  ];
  const result: DocumentImage[] = [];
  await new DocumentImages({ binding: binding(open), descriptors }, () => true).resolve(
    ['colab-attachment:11111111', 'colab-attachment:33333333'],
    (image) => result.push(image),
  );
  expect(result.map((image) => 'reason' in image && image.reason)).toEqual([
    'unavailable',
    'unsupported',
  ]);
  await new DocumentImages({ descriptors: [] }, () => true).resolve(
    ['colab-attachment:11111111'],
    (image) => result.push(image),
  );
  expect(result.at(-1)).toEqual({ reference: 'colab-attachment:11111111', reason: 'not-here' });
  expect(open).not.toHaveBeenCalled();
});
it('charges unique descriptors in document order and refuses reads over the render budget', async () => {
  display();
  const descriptors = Array.from({ length: 9 }, (_, i) =>
    descriptor(
      `${i + 1}`.repeat(8) + '-1111-4111-8111-111111111111',
      'image/png',
      String(IMAGE_BYTES / 8),
    ),
  );
  const open = vi.fn(async () => PNG.slice());
  const result: DocumentImage[] = [];
  await new DocumentImages({ binding: binding(open), descriptors }, () => true).resolve(
    descriptors.map((d) => `colab-attachment:${d.attachmentId}`),
    (image) => result.push(image),
  );
  expect(open).toHaveBeenCalledTimes(8);
  for (let i = 0; i < 8; i++)
    expect(open).toHaveBeenNthCalledWith(i + 1, { kind: 'document' }, descriptors[i]);
  expect(result.at(-1)).toEqual({
    reference: `colab-attachment:${descriptors[8].attachmentId}`,
    reason: 'limit',
  });
});
it('clears late plaintext and suppresses disclosure after close or admission changes', async () => {
  display();
  for (const change of ['close', 'scope', 'standing']) {
    let finish!: (bytes: Uint8Array) => void;
    const open = vi.fn(
      () =>
        new Promise<Uint8Array>((resolve) => {
          finish = resolve;
        }),
    );
    let scope = 'admitted',
      standing = true;
    const images = new DocumentImages(
      { binding: binding(open, () => scope), descriptors: [descriptor()] },
      () => standing,
    );
    const publish = vi.fn();
    const pending = images.resolve([`colab-attachment:${id}`], publish);
    await Promise.resolve();
    if (change === 'close') images.close();
    else if (change === 'scope') scope = 'revoked';
    else standing = false;
    const bytes = PNG.slice();
    finish(bytes);
    await pending;
    expect(publish).not.toHaveBeenCalled();
    expect(bytes.every((byte) => byte === 0)).toBe(true);
  }
});

it('reads again at the new revision when the page moves before a read is admitted, a few times', async () => {
  display();
  const { AttachmentReadError } = await import('../src/attachments.js');
  const moving = vi
    .fn<AttachmentBinding['open']>()
    .mockRejectedValueOnce(new AttachmentReadError('changed'))
    .mockResolvedValueOnce(PNG.slice());
  const result: DocumentImage[] = [];
  await new DocumentImages(
    { binding: binding(moving), descriptors: [descriptor()] },
    () => true,
  ).resolve([`colab-attachment:${id}`], (image) => result.push(image));
  expect(moving).toHaveBeenCalledTimes(2);
  expect(result).toEqual([
    { reference: `colab-attachment:${id}`, url: 'data:image/png;base64,verified' },
  ]);
  const always = vi.fn<AttachmentBinding['open']>(async () => {
    throw new AttachmentReadError('changed');
  });
  const failed: DocumentImage[] = [];
  await new DocumentImages(
    { binding: binding(always), descriptors: [descriptor()] },
    () => true,
  ).resolve([`colab-attachment:${id}`], (image) => failed.push(image));
  expect(always).toHaveBeenCalledTimes(3);
  expect(failed).toEqual([{ reference: `colab-attachment:${id}`, reason: 'unavailable' }]);
  // Any other failure is not read again.
  const denied = vi.fn<AttachmentBinding['open']>(async () => {
    throw new AttachmentReadError('denied');
  });
  await new DocumentImages(
    { binding: binding(denied), descriptors: [descriptor()] },
    () => true,
  ).resolve([`colab-attachment:${id}`], () => {});
  expect(denied).toHaveBeenCalledTimes(1);
});
it('answers a request made before the page can read its attachments once it can (#7402)', async () => {
  display();
  let verified = false;
  // As the page's own service does: a read before its binding is verified fails outright.
  const open = vi.fn<AttachmentBinding['open']>(async () => {
    if (!verified) throw new Error('Unavailable');
    return PNG.slice();
  });
  const source = binding(open);
  const descriptors = [descriptor()];
  const images = new DocumentImages({ binding: source, descriptors, ready: false }, () => true);
  const result: DocumentImage[] = [];
  await images.resolve([`colab-attachment:${id}`], (image) => result.push(image));
  // Not ready is not an answer: nothing was read and nothing was refused.
  expect(open).not.toHaveBeenCalled();
  expect(result).toEqual([]);
  // Another list is another request; this one keeps waiting.
  expect(images.follow({ binding: source, descriptors: [descriptor()], ready: true })).toBe(false);
  expect(open).not.toHaveBeenCalled();
  verified = true;
  expect(images.follow({ binding: source, descriptors, ready: true })).toBe(true);
  await vi.waitFor(() =>
    expect(result).toEqual([
      { reference: `colab-attachment:${id}`, url: 'data:image/png;base64,verified' },
    ]),
  );
  expect(open).toHaveBeenCalledExactlyOnceWith({ kind: 'document' }, descriptor());
});
