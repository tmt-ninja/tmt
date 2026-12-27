import { readFileSync } from 'node:fs';
import { afterEach, expect, it, vi } from 'vite-plus/test';
import * as c from '@tmt/colab-client';
import { AdmittedAttachmentRead, NoObjectChannelError } from '../src/attachments.js';
import { ReaderSession } from '../src/reader.js';
import { linkedPage, readerDoor } from './reader-door.js';

// A link to a page just after Colab started (#9560): its pictures find no object channel, and the
// session's own way back is the only one. The session, its writer and its attachments are the real
// ones; the socket is not.
const made = vi.hoisted(() => [] as FakeConnection[]);
interface FakeConnection {
  active: boolean;
  append: ReturnType<typeof vi.fn>;
  close(error?: Error): void;
}
const hash = new Uint8Array(32).fill(7);
/** Any valid description of a file. */
const { input } = JSON.parse(
  readFileSync(new URL('../../../contracts/vectors/attachment-v1.json', import.meta.url), 'utf8'),
).cases.find(({ name }: { name: string }) => name === 'document');
const descriptor = c.attachment.decodeAttachment(c.text(input));
/** What the owner's Colab holds of this device: an append it took stays when its receipt is lost. */
const stream = { seq: 0n, hash: new Uint8Array(32) };
/** Whether the first connection's append arrived before that connection ended. */
let landed = false;
/** How many connections, from the first, have no object channel. */
let without = 1;
vi.mock('../src/own-seal.js', () => ({
  sealOwnUpdate: async (_a: unknown, head: { seq: bigint }) => ({
    seq: String(head.seq + 1n),
    envelopeHash: c.encodeBinary(hash),
    envelope: 'update',
  }),
  sealedRevision: () => 1,
  sealedKind: (entry: { envelope: string }) => entry.envelope,
  currentEntry: <T>(entry: T) => entry,
}));
vi.mock('../src/connection.js', () => ({
  Connection: class {
    active = true;
    ready = Promise.resolve();
    readonly at = made.length;
    readonly #failed: (error: Error) => void;
    #lose?: (error: Error) => void;
    constructor(
      readonly admission: Record<string, unknown>,
      _mount: URL,
      _sharing: unknown,
      _show: unknown,
      failed: (error: Error) => void,
    ) {
      this.#failed = failed;
      Object.assign(admission, { head: { revision: 1n }, pageHead: { revision: 1n } });
      admission.ownAuthor = async () => {};
      made.push(this);
    }
    objects = { head: () => ({ ...stream }), hasUnseenCut: () => false };
    attachmentSnapshot = async () => ({ revision: `v1:${'0'.repeat(64)}` });
    attachmentObjects = {
      read: () => ({
        readCommitted: async () => {
          if (this.at < without) throw new NoObjectChannelError();
          return new Uint8Array(5);
        },
      }),
    };
    fold = {
      run: async ({ type }: { type: string }) => ({
        update: new Uint8Array(type === 'prepare-own' ? [1] : []),
      }),
    };
    send() {}
    run = (fn: () => unknown) => fn();
    waitForOwnRecords = async () => {};
    /** The first connection gives no receipt before it ends. */
    append = vi.fn((_entry: unknown) => {
      if (this.at > 0 || landed) Object.assign(stream, { seq: 1n, hash });
      return this.at > 0
        ? Promise.resolve()
        : new Promise<void>((_, reject) => (this.#lose = reject));
    });
    close(error = new Error('Page closed')) {
      if (!this.active) return;
      this.active = false;
      this.#lose?.(error);
      this.#failed(error);
    }
  },
}));

afterEach(() => {
  made.length = 0;
  Object.assign(stream, { seq: 0n, hash: new Uint8Array(32) });
  landed = false;
  without = 1;
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

async function session(role: string) {
  vi.stubGlobal('fetch', readerDoor());
  vi.stubGlobal('navigator', {
    locks: { request: (_key: string, _options: unknown, fn: () => unknown) => fn() },
  });
  vi.stubGlobal(
    'BroadcastChannel',
    class {
      postMessage() {}
      close() {}
    },
  );
  // Who may read what is not the subject here.
  vi.spyOn(AdmittedAttachmentRead, 'capture').mockResolvedValue({
    disclose: (objects: { readCommitted(): Promise<Uint8Array> }) => objects.readCommitted(),
  } as unknown as AdmittedAttachmentRead);
  const away = vi.fn();
  const reader = await ReaderSession.open(
    await linkedPage(role),
    new URL('http://localhost/r/x/'),
    () => {},
    () => {},
    away,
  );
  const picture = () =>
    reader.attachments.open({ kind: 'document' }, descriptor).then((bytes) => bytes.length);
  return { reader, picture, away };
}

it('pictures of a link read on one new connection when the first has no object channel', async () => {
  const { reader, picture, away } = await session('viewer');
  expect(await Promise.all([picture(), picture(), picture()])).toEqual([5, 5, 5]);
  expect(made).toHaveLength(2);
  expect(made.map(({ active }) => active)).toEqual([false, true]);
  expect(away).not.toHaveBeenCalled();
  reader.close();
});

it('a link whose new connection has none either stays open and does not go round', async () => {
  without = 2;
  const { reader, picture } = await session('viewer');
  await expect(picture()).rejects.toBeInstanceOf(NoObjectChannelError);
  await expect(picture()).rejects.toBeInstanceOf(NoObjectChannelError);
  expect(made).toHaveLength(2);
  expect(made[1].active).toBe(true);
  reader.close();
});

it.each([true, false])(
  'an edit of a link on its way at that moment is recorded once (it had arrived: %s)',
  async (arrived) => {
    landed = arrived;
    const { reader, picture } = await session('editor');
    let ended: unknown;
    const edit = reader.edit('<p>New</p>', '').catch((error: unknown) => (ended = error));
    await vi.waitFor(() => expect(made[0].append).toHaveBeenCalledOnce());
    expect(await picture()).toBe(5);
    await vi.waitFor(() => expect(stream.seq).toBe(1n));
    if (arrived) expect(made[1].append).not.toHaveBeenCalled();
    else {
      expect(made[1].append).toHaveBeenCalledOnce();
      // The same sealed bytes, which the serve takes at most once.
      expect(made[1].append.mock.calls[0][0]).toEqual(made[0].append.mock.calls[0][0]);
    }
    // It still waits for the page's answer: nothing told the person that it failed.
    expect(ended).toBeUndefined();
    reader.close();
    await edit;
  },
);
