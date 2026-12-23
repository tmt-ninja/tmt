import { encodeBinary, text as bytes } from '@tmt/colab-client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vite-plus/test';
import { GuestSession } from '../src/guest-session.js';
import type { GuestState } from '../src/guest-app.js';

const id = (n: number) => `20000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
const [PAGE, BLOCK, OWNER, GUEST, THREAD, SAID] = [1, 2, 3, 4, 5, 6].map(id) as [
  string,
  ...string[],
];
const page = (s: string) => ({
  html: '',
  meta: { title: 'Weekly', pageType: 'blocks' },
  blocks: {
    [BLOCK!]: { type: 'paragraph', parent: 'root', pos: 'V', props: {}, text: { s, marks: [] } },
  },
});
const threads = (body = 'Look') => ({
  page: PAGE,
  writer: GUEST,
  threads: [
    {
      writer: OWNER,
      id: THREAD,
      revision: '1',
      anchor: { block: BLOCK },
      resolved: false,
      deleted: false,
      deviceName: 'Alex',
      at: '5',
      comments: [
        {
          writer: OWNER,
          id: SAID,
          revision: '1',
          sequence: '1',
          deleted: false,
          body,
          deviceName: 'Alex',
          at: '5',
        },
      ],
    },
  ],
  replies: [
    {
      writer: OWNER,
      id: id(9),
      thread: THREAD,
      messageIds: [SAID],
      agentName: 'helper',
      at: '6',
      body: 'Done',
    },
  ],
});

class Socket {
  static all: Socket[] = [];
  sent: Record<string, any>[] = [];
  onopen?: () => void;
  onclose?: () => void;
  onmessage?: (event: { data: string }) => void;
  constructor(
    readonly url: URL,
    readonly protocol: string,
  ) {
    Socket.all.push(this);
  }
  send(raw: string) {
    this.sent.push(JSON.parse(raw));
  }
  close() {
    this.onclose?.();
  }
  hear(type: string, value: unknown) {
    const raw = bytes(JSON.stringify(value));
    const half = Math.ceil(raw.length / 2);
    [raw.slice(0, half), raw.slice(half)].forEach((part, index) =>
      this.onmessage?.({
        data: JSON.stringify({ type, index, count: 2, bytes: encodeBinary(part) }),
      }),
    );
  }
  open(text = 'Hello') {
    this.onopen!();
    this.hear('page-joined', { stored: true, revision: 1, last: 0, known: true, page: page(text) });
    this.hear('threads', threads());
  }
}
let status: number | undefined;
let signIn: () => Promise<void>;
let load: () => Promise<() => Promise<void>>;
let state: GuestState;
let session: GuestSession;
const start = async () => {
  session = new GuestSession(
    new URL('https://hub.example/r/x/x/colab/'),
    (next) => (state = next),
    () => load(),
  );
  session.start();
  await vi.advanceTimersByTimeAsync(0);
};
const ready = () => {
  if (state.kind !== 'ready') throw new Error(state.kind);
  return state;
};

describe('a guest’s connection (#8764)', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    status = 204;
    signIn = async () => {};
    load = async () => () => signIn();
    Socket.all = [];
    vi.stubGlobal('WebSocket', Socket);
    vi.stubGlobal('addEventListener', () => {});
    vi.stubGlobal('removeEventListener', () => {});
    vi.stubGlobal('fetch', async () => {
      if (status === undefined) throw new TypeError('offline');
      return { status };
    });
  });
  afterEach(() => {
    session.close();
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  it('names no page, and shows the one that the serve sends with its comments', async () => {
    await start();
    expect(state).toEqual({ kind: 'opening' });
    const [socket] = Socket.all;
    expect([String(socket!.url), socket!.protocol]).toEqual([
      'wss://hub.example/r/x/x/colab/api/guest',
      'colab-guest-v1',
    ]);
    socket!.open();
    expect(socket!.sent).toEqual([{ type: 'page-join', writer: expect.any(String), fresh: true }]);
    const { page: shown, held } = ready();
    expect([held, shown.id, shown.title]).toEqual([false, PAGE, 'Weekly']);
    expect(shown.threads[0]).toMatchObject({ threadId: THREAD, comments: [{ body: 'Look' }] });
    expect(shown.asks).toMatchObject([{ agentName: 'helper', reply: 'Done', message: '' }]);
  });

  it('sends an edit, and shows it once it is stored', async () => {
    await start();
    const [socket] = Socket.all;
    socket!.open();
    const before = ready().page.seq;
    const done = ready().session.binding.blocks!([
      { op: 'text', id: BLOCK!, format: { from: 0, to: 5, mark: 'bold', value: true } },
    ]);
    const { change } = socket!.sent[1]!;
    expect(change).toMatchObject({ number: 1, base: 1 });
    socket!.hear('page-changed', {
      revision: 2,
      writer: socket!.sent[0]!.writer,
      ops: [{ id: BLOCK, format: { from: 0, to: 5, mark: 'bold', value: true } }],
    });
    expect((await done).seq).toBeGreaterThan(before);
    expect(ready().page.seq).toBe((await done).seq);
  });

  it('keeps the page while it reconnects, and gets it whole again', async () => {
    await start();
    Socket.all[0]!.open();
    status = undefined;
    Socket.all[0]!.close();
    await vi.advanceTimersByTimeAsync(0);
    expect(ready().held).toBe(true);
    status = 204;
    await vi.advanceTimersByTimeAsync(2000);
    Socket.all[1]!.open('Changed meanwhile');
    expect(ready().held).toBe(false);
    expect(ready().page.blocks[BLOCK!]!.text!.s).toBe('Changed meanwhile');
  });

  it('ends at once when the access is gone, and tries no more', async () => {
    await start();
    Socket.all[0]!.open();
    const comment = ready().session.discussion.reply({ writer: OWNER!, id: THREAD! }, 'Late');
    const refused = expect(comment).rejects.toThrow('Access ended');
    status = 403;
    Socket.all[0]!.close();
    await vi.advanceTimersByTimeAsync(0);
    expect(state).toEqual({ kind: 'ended' });
    await refused;
    await vi.advanceTimersByTimeAsync(60_000);
    expect(Socket.all).toHaveLength(1);
  });

  it('signs in again after a restart of the hub, and ends only for a real end', async () => {
    for (const refusal of [401, 403, 404]) {
      Socket.all = [];
      status = 204;
      await start();
      Socket.all[0]!.open();
      // The hub is back and knows no session, then takes this browser again.
      status = refusal;
      let tries = 0;
      signIn = async () => {
        if (!tries++) throw Object.assign(new Error('no answer'), { reason: 'unreachable' });
        status = 204;
      };
      Socket.all[0]!.close();
      await vi.advanceTimersByTimeAsync(0);
      expect(ready().held).toBe(true);
      await vi.advanceTimersByTimeAsync(5000);
      Socket.all[1]!.open();
      expect([tries, ready().held]).toEqual([2, false]);
      session.close();
    }
    for (const reason of ['revoked', 'expired']) {
      Socket.all = [];
      status = 204;
      await start();
      Socket.all[0]!.open();
      status = 404;
      signIn = async () => {
        throw Object.assign(new Error('refused'), { reason });
      };
      Socket.all[0]!.close();
      await vi.advanceTimersByTimeAsync(0);
      expect(state).toEqual({ kind: 'ended' });
    }
  });

  it('has the sign-in at hand before the hub can go away', async () => {
    let loads = 0;
    load = async () => {
      // The browser keeps a script that failed to load, so a later try would fail as well.
      if (loads++ || status !== 204) throw new TypeError('Failed to fetch');
      return () => signIn();
    };
    await start();
    Socket.all[0]!.open();
    status = 502;
    Socket.all[0]!.close();
    await vi.advanceTimersByTimeAsync(3000);
    status = 404;
    signIn = async () => void (status = 204);
    await vi.advanceTimersByTimeAsync(10_000);
    Socket.all[1]!.open();
    expect([loads, ready().held]).toEqual([1, false]);
  });

  it('opens no page without the sign-in, and tries again with a new page load', async () => {
    const reload = vi.fn();
    vi.stubGlobal('location', { reload });
    load = async () => {
      throw new TypeError('Failed to fetch');
    };
    await start();
    await vi.advanceTimersByTimeAsync(10_000);
    expect(Socket.all).toEqual([]);
    if (state.kind !== 'failed') throw new Error(state.kind);
    state.retry();
    expect(reload).toHaveBeenCalledOnce();
  });

  it('sends a comment again under the same operation when its answer was lost', async () => {
    await start();
    Socket.all[0]!.open();
    const made = ready().session.discussion.create('Is this right?', { block: BLOCK! });
    const first = Socket.all[0]!.sent[1]!;
    expect(first.comment).toEqual({ block: BLOCK, body: 'Is this right?' });
    Socket.all[0]!.close();
    await vi.advanceTimersByTimeAsync(0);
    Socket.all[1]!.open();
    expect(Socket.all[1]!.sent[1]).toEqual(first);
    Socket.all[1]!.hear('commented', { operation: first.operation });
    expect(await made).toEqual({ writer: GUEST, id: first.operation });
  });

  it('refuses a comment that the serve refuses', async () => {
    await start();
    Socket.all[0]!.open();
    const made = ready().session.discussion.edit({ writer: GUEST!, id: SAID! }, '1', 'Better');
    const refused = expect(made).rejects.toThrow('COLAB_INVALID');
    const { operation, comment } = Socket.all[0]!.sent[1]!;
    expect(comment).toEqual({ message: SAID, revision: '1', body: 'Better' });
    Socket.all[0]!.hear('commented', { operation, code: 'COLAB_INVALID' });
    await refused;
  });

  it('says that the page does not open, and tries again when asked', async () => {
    status = undefined;
    await start();
    await vi.advanceTimersByTimeAsync(30_000);
    if (state.kind !== 'failed') throw new Error(state.kind);
    status = 204;
    state.retry();
    await vi.advanceTimersByTimeAsync(0);
    expect(state).toEqual({ kind: 'opening' });
    Socket.all[0]!.open();
    ready();
  });
});
