import { expect, it, vi } from 'vite-plus/test';
import { AttachmentDraft } from '../src/attachment-draft.js';
import {
  AttachmentUploadError,
  type AttachmentBinding,
  type StoredAttachment,
} from '../src/attachment-service.js';
import type { FrozenAttachmentUpload } from '../src/attachment-channel.js';

let counter = 0;
const original = () =>
  ({
    transferId: `t${++counter}`,
    descriptor: { attachmentId: `a${counter}` },
  }) as unknown as FrozenAttachmentUpload;
const file = (name: string, size = 10) => new File([new Uint8Array(size).fill(1)], name);

function binding(overrides: Partial<AttachmentBinding> = {}) {
  const uploads: { messageId: string; filename: string }[] = [];
  const value: AttachmentBinding = {
    limits: vi.fn(async () => ({ payloadBytes: 1 })),
    upload: vi.fn(async (input, target, progress) => {
      uploads.push({
        messageId: target.kind === 'message' ? target.messageId : `document:${target.source}`,
        filename: input.filename,
      });
      progress(1, 2);
      progress(2, 2);
      return { original: original(), filename: input.filename, size: input.bytes.length };
    }),
    resume: vi.fn(async (o, input) => ({
      original: o,
      filename: input.filename,
      size: input.size,
    })),
    discard: vi.fn(async () => {}),
    open: vi.fn(async () => new Uint8Array()),
    ...overrides,
  };
  return { value, uploads };
}
const states = (draft: AttachmentDraft) => draft.getSnapshot().chips.map((c) => c.state.kind);

// Real 1x1 raster bytes; the file's declared MIME and name never authorize preview.
const previewPng = Uint8Array.from(
  Buffer.from(
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg==',
    'base64',
  ),
);

it('previews only picked raster bytes, caches the display copy and never uploads or exposes bytes', async () => {
  const read = vi.fn();
  vi.stubGlobal(
    'FileReader',
    class {
      result = 'data:image/png;base64,local';
      onload?: () => void;
      readAsDataURL(blob: Blob) {
        read(blob);
        this.onload?.();
      }
    },
  );
  try {
    const { value } = binding();
    const draft = new AttachmentDraft(() => value);
    await draft.add([new File([previewPng], 'local.bin', { type: 'text/plain' })]);
    const id = draft.getSnapshot().chips[0].id;
    expect(await draft.preview(id)).toBe('data:image/png;base64,local');
    expect(await draft.preview(id)).toBe('data:image/png;base64,local');
    expect(read).toHaveBeenCalledOnce();
    expect(new Uint8Array(await read.mock.calls[0][0].arrayBuffer())).toEqual(previewPng);
    expect(draft.getSnapshot().chips[0]).not.toHaveProperty('bytes');
    expect(draft.getSnapshot().chips[0]).not.toHaveProperty('preview');
    for (const method of ['open', 'upload', 'resume', 'discard', 'limits'] as const)
      expect(value[method]).not.toHaveBeenCalled();
    expect(states(draft)).toEqual(['ready']);
    draft.remove(id);
    expect(await draft.preview(id)).toBeUndefined();
  } finally {
    vi.unstubAllGlobals();
  }
});

it('does not decode non-raster content, a forged image name/MIME or excessive raster dimensions', async () => {
  const read = vi.fn();
  vi.stubGlobal(
    'FileReader',
    class {
      readAsDataURL = read;
    },
  );
  try {
    const oversized = previewPng.slice();
    new DataView(oversized.buffer).setUint32(16, 16000001);
    const { value } = binding();
    const draft = new AttachmentDraft(() => value);
    await draft.add([
      new File(['<svg/>'], 'forged.png', { type: 'image/png' }),
      new File(['plain text'], 'notes.txt'),
      new File([oversized], 'large.png', { type: 'image/png' }),
    ]);
    for (const chip of draft.getSnapshot().chips)
      expect(await draft.preview(chip.id)).toBeUndefined();
    expect(read).not.toHaveBeenCalled();
    expect(value.upload).not.toHaveBeenCalled();
  } finally {
    vi.unstubAllGlobals();
  }
});

it('drops a late local display copy after removal, publication or composer disposal', async () => {
  const finish: (() => void)[] = [];
  vi.stubGlobal(
    'FileReader',
    class {
      result = 'data:image/png;base64,late';
      onload?: () => void;
      readAsDataURL() {
        finish.push(() => this.onload?.());
      }
    },
  );
  try {
    for (const end of ['remove', 'committed', 'dispose'] as const) {
      const { value } = binding();
      const draft = new AttachmentDraft(() => value);
      await draft.add([new File([previewPng], 'local.png')]);
      const id = draft.getSnapshot().chips[0].id;
      const pending = draft.preview(id);
      if (end === 'remove') draft.remove(id);
      else draft[end]();
      finish.shift()!();
      expect(await pending).toBeUndefined();
      expect(await draft.preview(id)).toBeUndefined();
      expect(value.upload).not.toHaveBeenCalled();
      expect(value.open).not.toHaveBeenCalled();
    }
  } finally {
    vi.unstubAllGlobals();
  }
});

it('picking files only makes local chips: nothing is stored until Send prepares them', async () => {
  const { value } = binding();
  const draft = new AttachmentDraft(() => value);
  await draft.add([file('a.txt'), file('b.png')]);
  expect(states(draft)).toEqual(['ready', 'ready']);
  expect(value.upload).not.toHaveBeenCalled();
  expect(value.limits).not.toHaveBeenCalled();
});

it('refuses empty, oversized and surplus files as notices without reading or adding them', async () => {
  const { value } = binding();
  const draft = new AttachmentDraft(() => value);
  const big = new File([new Uint8Array(1)], 'big.bin');
  Object.defineProperty(big, 'size', { value: 8 * 1024 * 1024 + 1 });
  await draft.add([file('empty.txt', 0), big]);
  expect(draft.getSnapshot().chips).toHaveLength(0);
  expect(draft.getSnapshot().notices.map((n) => n.reason)).toEqual(['empty', 'too-large']);
  await draft.add(Array.from({ length: 17 }, (_, i) => file(`f${i}`)));
  expect(draft.getSnapshot().chips).toHaveLength(16);
  expect(draft.getSnapshot().notices.at(-1)!.reason).toBe('too-many');
});

it('prepare uploads in order under one message id and returns the stored originals', async () => {
  const settle = vi.fn();
  const { value, uploads } = binding({ settle });
  const draft = new AttachmentDraft(() => value);
  await draft.add([file('one'), file('two')]);
  const messageId = draft.getSnapshot().messageId;
  const result = await draft.prepare();
  expect(settle).not.toHaveBeenCalled();
  expect(uploads).toEqual([
    { messageId, filename: 'one' },
    { messageId, filename: 'two' },
  ]);
  expect(result.ok && result.attach?.messageId).toBe(messageId);
  expect(result.ok && result.attach?.stored).toHaveLength(2);
  expect(states(draft)).toEqual(['stored', 'stored']);
});

it('a refused upload stops the send, keeps the other chips and never retries on its own', async () => {
  let n = 0;
  const { value } = binding({
    upload: vi.fn(async (input, _id, _p) => {
      if (++n === 2) throw new AttachmentUploadError({ kind: 'refused', reason: 'capacity' });
      return { original: original(), filename: input.filename, size: 1 };
    }),
  });
  const draft = new AttachmentDraft(() => value);
  await draft.add([file('one'), file('two'), file('three')]);
  expect(await draft.prepare()).toEqual({ ok: false, why: 'failed' });
  expect(states(draft)).toEqual(['stored', 'refused', 'ready']);
  expect(value.upload).toHaveBeenCalledTimes(2);
  // The refused chip blocks Send until the user chooses to try it again or removes it.
  expect(await draft.prepare()).toEqual({ ok: false, why: 'refused' });
  expect(value.upload).toHaveBeenCalledTimes(2);
  draft.retry(draft.getSnapshot().chips[1].id);
  expect((await draft.prepare()).ok).toBe(true);
});

it('an unknown upload blocks Send; check asks status of the same original and removal releases it', async () => {
  const lost = original();
  const { value } = binding({
    upload: vi.fn(async () => {
      throw new AttachmentUploadError({ kind: 'unknown', original: lost });
    }),
  });
  const draft = new AttachmentDraft(() => value);
  await draft.add([file('one')]);
  expect(await draft.prepare()).toEqual({ ok: false, why: 'failed' });
  expect(states(draft)).toEqual(['unknown']);
  expect(await draft.prepare()).toEqual({ ok: false, why: 'unknown' });
  expect(value.upload).toHaveBeenCalledTimes(1);
  await draft.check(draft.getSnapshot().chips[0].id);
  expect(value.resume).toHaveBeenCalledWith(
    lost,
    { filename: 'one', size: 10 },
    expect.any(Function),
  );
  expect(states(draft)).toEqual(['stored']);
});

it('a status answer that the upload is gone attaches again from the local bytes', async () => {
  const lost = original();
  let first = true;
  const { value } = binding({
    upload: vi.fn(async (input) => {
      if (first) {
        first = false;
        throw new AttachmentUploadError({ kind: 'unknown', original: lost });
      }
      return { original: original(), filename: input.filename, size: 10 };
    }),
    resume: vi.fn(async () => {
      throw new AttachmentUploadError({ kind: 'gone' });
    }),
  });
  const draft = new AttachmentDraft(() => value);
  await draft.add([file('one')]);
  await draft.prepare();
  await draft.check(draft.getSnapshot().chips[0].id);
  expect(states(draft)).toEqual(['again']);
  const messageId = draft.getSnapshot().messageId;
  expect((await draft.prepare()).ok).toBe(true);
  expect(value.upload).toHaveBeenCalledTimes(2);
  expect(draft.getSnapshot().messageId).toBe(messageId);
});

it('a stale page reuses the local bytes and the message id, and releases the old original', async () => {
  const { value } = binding();
  const draft = new AttachmentDraft(() => value);
  await draft.add([file('one')]);
  const first = await draft.prepare();
  const ids = first.ok
    ? first.attach!.stored.map((s: StoredAttachment) => s.original.descriptor.attachmentId)
    : [];
  draft.stale(ids);
  expect(states(draft)).toEqual(['again']);
  expect((await draft.prepare()).ok).toBe(true);
  expect(value.upload).toHaveBeenCalledTimes(2);
  expect(value.discard).toHaveBeenCalledTimes(1);
});

it('files sent again with other words are another message, and the first keeps its files (#9798)', async () => {
  const { value } = binding();
  const draft = new AttachmentDraft(() => value);
  await draft.add([file('one')]);
  draft.saying('First');
  await draft.prepare();
  const { messageId } = draft.getSnapshot();
  draft.saying('First');
  await draft.prepare();
  expect([draft.getSnapshot().messageId, states(draft)]).toEqual([messageId, ['stored']]);
  draft.saying('Other');
  expect(draft.getSnapshot().messageId).not.toBe(messageId);
  expect(await draft.prepare()).toMatchObject({
    attach: { messageId: draft.getSnapshot().messageId },
  });
  expect(value.upload).toHaveBeenCalledTimes(2);
  expect(value.discard).not.toHaveBeenCalled();
});

it('removing or leaving the composer releases what was stored; sending keeps it', async () => {
  const { value } = binding();
  const draft = new AttachmentDraft(() => value);
  await draft.add([file('one'), file('two')]);
  await draft.prepare();
  draft.remove(draft.getSnapshot().chips[0].id);
  expect(value.discard).toHaveBeenCalledTimes(1);
  draft.dispose();
  expect(value.discard).toHaveBeenCalledTimes(2);
  const sent = new AttachmentDraft(() => value);
  await sent.add([file('three')]);
  await sent.prepare();
  const before = sent.getSnapshot().messageId;
  sent.committed();
  sent.dispose();
  expect(value.discard).toHaveBeenCalledTimes(2);
  expect(sent.getSnapshot().messageId).not.toBe(before);
  expect(sent.getSnapshot().chips).toHaveLength(0);
});

it('one Add waits for verification and uploads all picked files against the settled document', async () => {
  let release!: () => void;
  const verified = new Promise<void>((resolve) => {
    release = resolve;
  });
  const settle = vi.fn(() => verified);
  const { value, uploads } = binding({ settle });
  let source = 'opening';
  const draft = new AttachmentDraft(
    () => value,
    () => ({ kind: 'document', source }),
  );
  const names = ['notes.txt', 'clip.mp4', 'dot.png'];
  await draft.add(names.map((name) => file(name)));
  expect(settle).not.toHaveBeenCalled();
  const pending = draft.prepare();
  expect(settle).toHaveBeenCalledOnce();
  expect(uploads).toEqual([]);
  source = 'verified';
  release();
  const result = await pending;
  expect(settle).toHaveBeenCalledOnce();
  expect(result.ok && result.attach?.stored.map((item) => item.filename)).toEqual(names);
  expect(uploads).toEqual(names.map((filename) => ({ messageId: 'document:verified', filename })));
});

it('failed document verification keeps the local chips for an explicit Add', async () => {
  const settle = vi.fn().mockRejectedValueOnce(new Error('closed')).mockResolvedValue(undefined);
  const { value, uploads } = binding({ settle });
  const draft = new AttachmentDraft(
    () => value,
    () => ({ kind: 'document', source: 'page' }),
  );
  await draft.add([file('picked.txt')]);
  expect(await draft.prepare()).toEqual({ ok: false, why: 'failed' });
  expect(uploads).toEqual([]);
  expect(states(draft)).toEqual(['ready']);
  expect((await draft.prepare()).ok).toBe(true);
  expect(uploads).toEqual([{ messageId: 'document:page', filename: 'picked.txt' }]);
});

it('a batch goes on over the next connection: the unconfirmed file is asked for, the refused one is ready (#8370)', async () => {
  let line: object | undefined = {};
  let settles = 0;
  const frozen = original();
  const { value, uploads } = binding({
    line: () => line,
    settle: vi.fn(async () => {
      // The page is back at the third question.
      if (!line && ++settles === 3) line = {};
      if (!line) throw new Error('closed');
    }),
  });
  const upload = value.upload;
  const lost = (failure: ConstructorParameters<typeof AttachmentUploadError>[0]) =>
    vi.fn(async () => {
      line = undefined;
      throw new AttachmentUploadError(failure);
    });
  const draft = new AttachmentDraft(
    () => value,
    () => ({ kind: 'document', source: 'page' }),
  );
  await draft.add([file('a.txt'), file('b.txt')]);
  value.upload = lost({ kind: 'unknown', original: frozen });
  expect(await draft.prepare()).toEqual({ ok: false, why: 'failed' });
  expect(await draft.reconnected(Date.now() + 5_000)).toBe(true);
  expect(value.resume).toHaveBeenCalledExactlyOnceWith(
    frozen,
    { filename: 'a.txt', size: 10 },
    expect.any(Function),
  );
  expect(states(draft)).toEqual(['stored', 'ready']);

  settles = 0;
  value.upload = lost({ kind: 'refused', reason: 'unavailable' });
  expect(await draft.prepare()).toEqual({ ok: false, why: 'failed' });
  expect(await draft.reconnected(Date.now() + 5_000)).toBe(true);
  expect(states(draft)).toEqual(['stored', 'ready']);
  value.upload = upload;
  const done = await draft.prepare();
  expect(done.ok && done.attach?.stored.map((item) => item.filename)).toEqual(['a.txt', 'b.txt']);
  expect(uploads.map((item) => item.filename)).toEqual(['b.txt']);
});

for (const failure of ['refused', 'unknown'] as const)
  it(`one message goes on over the next connection after an upload that was ${failure} (#7613)`, async () => {
    let line: object | undefined = {};
    const { value, uploads } = binding({
      line: () => line,
      settle: vi.fn(async () => {
        line ??= {};
      }),
    });
    const upload = value.upload;
    value.upload = vi.fn(async () => {
      line = undefined;
      value.upload = upload;
      throw new AttachmentUploadError(
        failure === 'refused'
          ? { kind: 'refused', reason: 'unavailable' }
          : { kind: 'unknown', original: original() },
      );
    });
    const draft = new AttachmentDraft(() => value);
    await draft.add([file('a.txt'), file('b.txt')]);
    const { messageId } = draft.getSnapshot();
    const done = await draft.prepareThrough(5_000);
    expect(done.ok && done.attach?.messageId).toBe(messageId);
    expect(done.ok && done.attach?.stored.map((item) => item.filename)).toEqual(['a.txt', 'b.txt']);
    // An upload that may have arrived is asked for, never sent again.
    expect(value.resume).toHaveBeenCalledTimes(failure === 'unknown' ? 1 : 0);
    expect(uploads.map((item) => item.filename)).toEqual(
      failure === 'unknown' ? ['b.txt'] : ['a.txt', 'b.txt'],
    );
  });

it('one message waits for a connection as long after a long upload, and so long in all (#7613)', async () => {
  vi.useFakeTimers();
  try {
    let line: object | undefined = {};
    let away = 20_000;
    const { value } = binding({
      line: () => line,
      settle: async () => {
        if (!line) throw new Error('closed');
      },
    });
    const slow = (lose: boolean) => async () => {
      await new Promise((resolve) => setTimeout(resolve, 60_000));
      if (!lose) return { original: original(), filename: 'a.txt', size: 10 };
      line = undefined;
      setTimeout(() => (line = {}), away);
      throw new AttachmentUploadError({ kind: 'refused', reason: 'unavailable' });
    };
    const send = async (...losses: boolean[]) => {
      const draft = new AttachmentDraft(() => value);
      await draft.add([file('a.txt')]);
      const upload = vi.fn();
      for (const lose of losses) upload.mockImplementationOnce(slow(lose));
      value.upload = upload;
      const done = draft.prepareThrough(30_000);
      await vi.advanceTimersByTimeAsync(400_000);
      return [(await done).ok, upload.mock.calls.length];
    };
    expect(await send(true, false)).toEqual([true, 2]);
    expect(await send(true, true, false)).toEqual([false, 2]);
    // A machine that never answers loses every connection: that ends too.
    away = 0;
    expect(await send(true, true, true, true, false)).toEqual([true, 5]);
    expect(await send(true, true, true, true, true, false)).toEqual([false, 5]);
  } finally {
    vi.useRealTimers();
  }
});

it('one message is told at once what the standing connection refused, and ends with its composer (#7613)', async () => {
  const line = {};
  const settle = vi.fn(async () => {});
  const upload = vi.fn(async () => {
    throw new AttachmentUploadError({ kind: 'refused', reason: 'unavailable' });
  });
  const { value } = binding({ line: () => line, settle, upload });
  const draft = new AttachmentDraft(() => value);
  await draft.add([file('a.txt')]);
  expect(await draft.prepareThrough(5_000)).toEqual({ ok: false, why: 'failed' });
  expect(upload).toHaveBeenCalledOnce();
  expect(settle).not.toHaveBeenCalled();
  // Nothing is left of a composer that closed while its message waited for the connection.
  draft.retry(draft.getSnapshot().chips[0]!.id);
  value.line = () => undefined;
  settle.mockImplementation(async () => {
    draft.dispose();
    value.line = () => line;
  });
  expect(await draft.prepareThrough(5_000)).toEqual({ ok: false, why: 'failed' });
  expect(upload).toHaveBeenCalledTimes(2);
});

it('a connection that stays away leaves every file staged, and a refusal for a reason stays one', async () => {
  const { value } = binding({
    line: () => undefined,
    settle: () => new Promise(() => {}),
    upload: vi.fn(async () => {
      throw new AttachmentUploadError({ kind: 'refused', reason: 'too-large' });
    }),
  });
  const draft = new AttachmentDraft(() => value);
  await draft.add([file('a.txt'), file('b.txt')]);
  expect(await draft.prepare()).toEqual({ ok: false, why: 'failed' });
  expect(await draft.reconnected(Date.now() + 30)).toBe(false);
  expect(states(draft)).toEqual(['refused', 'ready']);
  const lost = new AttachmentDraft(() => ({
    ...value,
    upload: vi.fn(async () => {
      throw new AttachmentUploadError({ kind: 'refused', reason: 'unavailable' });
    }),
  }));
  await lost.add([file('a.txt')]);
  expect(await lost.prepare()).toEqual({ ok: false, why: 'failed' });
  expect(await lost.reconnected(Date.now() + 30)).toBe(false);
  expect(states(lost)).toEqual(['ready']);
  value.line = () => value;
  value.settle = async () => {};
  expect(await draft.reconnected(Date.now() + 1_000)).toBe(true);
  expect(states(draft)).toEqual(['refused', 'ready']);
});

it('an old verification cannot start uploads on a replacement page binding', async () => {
  const replacement = binding();
  const first = binding({
    async settle() {
      current = replacement.value;
    },
  });
  let current = first.value;
  const draft = new AttachmentDraft(
    () => current,
    () => ({ kind: 'document', source: 'page' }),
  );
  await draft.add([file('picked.txt')]);
  expect(await draft.prepare()).toEqual({ ok: false, why: 'failed' });
  expect(first.uploads).toEqual([]);
  expect(replacement.uploads).toEqual([]);
  expect(states(draft)).toEqual(['ready']);
  expect((await draft.prepare()).ok).toBe(true);
  expect(replacement.uploads).toEqual([{ messageId: 'document:page', filename: 'picked.txt' }]);
});

it('ignores a file read completing after disposal or publication replaces its message', async () => {
  for (const end of ['dispose', 'committed'] as const) {
    const { value } = binding();
    const draft = new AttachmentDraft(() => value);
    let finish!: (value: ArrayBuffer) => void;
    const file = new File(['local'], 'late.txt');
    vi.spyOn(file, 'arrayBuffer').mockImplementation(
      () =>
        new Promise((resolve) => {
          finish = resolve;
        }),
    );
    const pending = draft.add([file]);
    draft[end]();
    finish(new Uint8Array([1, 2, 3]).buffer);
    await pending;
    expect(draft.getSnapshot().chips).toHaveLength(0);
    expect(value.upload).not.toHaveBeenCalled();
  }
});

it('an explicit second try goes on with what was cut off and sends the refused again (#9339)', async () => {
  const line = { current: undefined as object | undefined };
  const lost = original();
  let n = 0;
  const { value } = binding({
    upload: vi.fn(async (input, _target, progress) => {
      progress(1, 2);
      if (++n === 1) throw new AttachmentUploadError({ kind: 'unknown', original: lost });
      return { original: original(), filename: input.filename, size: input.bytes.length };
    }),
    resume: vi.fn(async (original, input, progress) => {
      expect(line.current).toBeDefined();
      progress(3, 4);
      return { original, filename: input.filename, size: input.size };
    }),
    settle: vi.fn(async () => void (line.current = {})),
    line: () => line.current,
  });
  const draft = new AttachmentDraft(() => value);
  await draft.add([file('a', 30), file('b', 10)]);
  expect((await draft.prepare()).ok).toBe(false);
  // Without it nothing changes: this is what a Retry did before.
  expect(await draft.prepare()).toEqual({ ok: false, why: 'unknown' });
  expect(draft.uploaded).toBe(37);
  const percents: number[] = [];
  draft.subscribe(() => percents.push(draft.uploaded));
  await draft.again(5_000);
  // The percent goes on from where the cut left it.
  expect(percents[0]).toBe(37);
  expect(percents).toEqual([...percents].sort((a, b) => a - b));
  expect(await draft.prepare()).toMatchObject({ ok: true });
  expect(value.resume).toHaveBeenCalledOnce();
  expect(value.upload).toHaveBeenCalledTimes(2);
});

it('tells how much is stored, and never sends without the files when its composer goes away', async () => {
  let finish = () => {};
  const held = new Promise<void>((resolve) => (finish = resolve));
  const { value } = binding({
    upload: vi.fn(async (input, _target, progress) => {
      progress(1, 2);
      await held;
      return { original: original(), filename: input.filename, size: input.bytes.length };
    }),
  });
  const draft = new AttachmentDraft(() => value);
  expect(draft.uploaded).toBe(0);
  await draft.add([file('a', 30), file('b', 10)]);
  const sent = draft.prepare();
  expect(draft.uploaded).toBe(37);
  draft.dispose();
  finish();
  expect(await sent).toEqual({ ok: false, why: 'failed' });
});

it('adds files that belong together all or not at all', async () => {
  const draft = new AttachmentDraft(() => binding().value);
  const names = () => draft.getSnapshot().chips.map(({ filename }) => filename);
  const board = [file('whiteboard-1.png'), file('whiteboard-1.json')];
  await draft.add(Array.from({ length: 15 }, (_, at) => file(`${at}.txt`)));
  await draft.addTogether(board);
  expect(names()).toHaveLength(15);
  expect(names()).not.toContain('whiteboard-1.png');
  expect(draft.getSnapshot().notices).toMatchObject([
    { filename: 'whiteboard-1.png', reason: 'too-many' },
  ]);
  // Another file takes the place while the two are read.
  draft.remove(draft.getSnapshot().chips[0]!.id);
  const both = draft.addTogether(board);
  await Promise.all([draft.add([file('late.txt')]), both]);
  expect(names().filter((name) => name.startsWith('whiteboard-')).length % 2).toBe(0);
  expect(names().length).toBeLessThanOrEqual(16);
  // The two name each other, and a file that was picked alone names none.
  const free = new AttachmentDraft(() => binding().value);
  await free.add([file('whiteboard-1.json')]);
  await free.addTogether(board);
  const [alone, picture, structure] = free.getSnapshot().chips;
  expect(alone!.together).toBeUndefined();
  expect(picture!.together).toBeDefined();
  expect(structure!.together).toBe(picture!.together);
  // One file more than fits is the only one that stays out, as before.
  const other = new AttachmentDraft(() => binding().value);
  await other.add(Array.from({ length: 17 }, (_, at) => file(`${at}.txt`)));
  expect(other.getSnapshot().chips).toHaveLength(16);
  expect(other.getSnapshot().notices).toMatchObject([{ filename: '16.txt', reason: 'too-many' }]);
});

it('waits for the files that are still being read, and is stopped by one that cannot be read', async () => {
  const { value, uploads } = binding();
  const draft = new AttachmentDraft(() => value);
  const slow = file('slow.txt');
  const gate = Promise.withResolvers<ArrayBuffer>();
  slow.arrayBuffer = () => gate.promise;
  const added = draft.add([file('quick.txt'), slow, file('last.txt')]);
  await vi.waitFor(() => expect(states(draft)).toEqual(['ready', 'reading', 'ready']));
  const prepared = draft.prepare();
  await new Promise((resolve) => setTimeout(resolve));
  expect(uploads).toEqual([]);
  gate.resolve(new Uint8Array(3).buffer);
  expect(await prepared).toMatchObject({ ok: true, attach: { stored: { length: 3 } } });
  expect(uploads.map(({ filename }) => filename)).toEqual(['quick.txt', 'slow.txt', 'last.txt']);
  await added;
  expect(await draft.whole()).toBe(true);

  const broken = file('broken.txt');
  const never = Promise.withResolvers<ArrayBuffer>();
  broken.arrayBuffer = () => never.promise;
  const refused = draft.add([broken]);
  const stopped = draft.prepare();
  never.reject(new Error('gone'));
  expect(await stopped).toEqual({ ok: false, why: 'unread' });
  await refused;
  expect(draft.getSnapshot().notices).toMatchObject([
    { filename: 'broken.txt', reason: 'unreadable' },
  ]);
  expect(uploads).toHaveLength(3);

  // Taken away under the read: what waits for it ends at once, and the others stay.
  const taken = file('taken.txt');
  taken.arrayBuffer = () => new Promise(() => {});
  const pair = [file('board.png'), file('board.json')];
  pair[0]!.arrayBuffer = () => new Promise(() => {});
  const waits = [draft.add([taken]), draft.addTogether(pair)];
  const ended = draft.whole();
  for (const name of ['taken.txt', 'board.png'])
    draft.remove(draft.getSnapshot().chips.find(({ filename }) => filename === name)!.id);
  expect(await ended).toBe(false);
  await Promise.all(waits);
  expect(states(draft)).toEqual(['stored', 'stored', 'stored']);
  expect(draft.getSnapshot().notices).toHaveLength(1);

  // A composer that goes away under the read sends nothing in its place.
  const left = file('left.txt');
  const late = Promise.withResolvers<ArrayBuffer>();
  left.arrayBuffer = () => late.promise;
  void draft.add([left]);
  const whole = draft.whole();
  draft.dispose();
  late.resolve(new Uint8Array(1).buffer);
  expect(await whole).toBe(false);
});
