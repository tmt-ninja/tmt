import { encodeBinary, text as bytes } from '@tmt/colab-client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vite-plus/test';
import { guestDiscussion, type GuestLink, GuestSession } from '../src/guest-session.js';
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
  onclose?: (event?: Pick<CloseEvent, 'code' | 'reason'>) => void;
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
    const joined = { stored: true, revision: 1, page: page(text) };
    // Who only reads is no writer: the service has nothing of theirs to know.
    this.hear('page-joined', right === 'view' ? joined : { ...joined, last: 0, known: true });
    this.hear('threads', right === 'view' ? { ...threads(), writer: '' } : threads());
  }
}
const SECRET = 's'.repeat(43);
const PERSON = id(20);
let right: 'edit' | 'view';
let asked: { url: string; authorization?: string }[];
let status: number | undefined;
let state: GuestState;
let session: GuestSession;
const start = async (
  link: GuestLink = { page: PAGE, name: 'Sam', bearer: { secret: SECRET, person: PERSON } },
) => {
  session = new GuestSession(
    new URL('https://hub.example/r/x/x/colab/'),
    link,
    (next: GuestState) => (state = next),
  );
  session.start();
  await vi.advanceTimersByTimeAsync(0);
};
const ready = () => {
  if (state.kind !== 'ready') throw new Error(state.kind);
  return state;
};

describe('a tab’s connection to a shared page (#8980)', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    status = 200;
    right = 'edit';
    asked = [];
    Socket.all = [];
    vi.stubGlobal('WebSocket', Socket);
    vi.stubGlobal('addEventListener', () => {});
    vi.stubGlobal('removeEventListener', () => {});
    vi.stubGlobal('fetch', async (url: URL, { headers }: { headers: Record<string, string> }) => {
      asked.push({ url: String(url), ...headers });
      if (status === undefined) throw new TypeError('offline');
      const told = status === 401 ? { code: 'SHARE_ENDED' } : { right };
      return { status, ok: status === 200, json: async () => told };
    });
  });
  afterEach(() => {
    session.close();
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  it('shows a daily refusal received on the socket without reopening the socket', async () => {
    vi.setSystemTime(new Date('2026-12-25T15:00:00Z'));
    await start();
    Socket.all[0]!.open();
    const page = ready().page;
    Socket.all[0]!.onclose!({ code: 1013, reason: 'SHARE_DAILY_LIMIT' });
    await vi.advanceTimersByTimeAsync(60000);
    expect(ready()).toMatchObject({ held: true, daily: Date.parse('2026-12-26'), page });
    expect(Socket.all).toHaveLength(1);
    expect(asked).toHaveLength(1);
  });

  it('holds the current page through the daily limit and waits for Retry-After', async () => {
    await start();
    Socket.all[0]!.open();
    const page = ready().page;
    const daily = vi.fn(async () =>
      Response.json(
        { code: 'SHARE_DAILY_LIMIT' },
        {
          status: 429,
          headers: { 'Retry-After': '240' },
        },
      ),
    );
    vi.stubGlobal('fetch', daily);
    const until = Date.now() + 240_000;
    Socket.all[0]!.close();
    await vi.advanceTimersByTimeAsync(1000);
    expect(ready()).toMatchObject({ held: true, daily: until, page });
    await vi.advanceTimersByTimeAsync(230_000);
    expect(daily).toHaveBeenCalledTimes(1);
    expect(Socket.all).toHaveLength(1);
    await vi.advanceTimersByTimeAsync(10_000);
    expect(daily).toHaveBeenCalledTimes(2);
  });

  it.each([
    ['Access', 401, '<html>Sign in</html>'],
    ['the service', 403, '{"code":"SIGN_IN"}'],
  ])(
    'keeps the page while %s wants a sign-in, and goes on after it',
    async (_who, refusal, body) => {
      const heard = new Map<string, () => void>();
      vi.stubGlobal('addEventListener', (name: string, go: () => void) => heard.set(name, go));
      const answers = fetch;
      await start();
      Socket.all[0]!.open();
      const { page } = ready();
      const asks = vi.fn(async () => new Response(body, { status: refusal }));
      vi.stubGlobal('fetch', asks);
      Socket.all[0]!.close();
      await vi.advanceTimersByTimeAsync(1000);
      expect(ready()).toMatchObject({ held: true, signedOut: true, daily: undefined, page });
      const before = asks.mock.calls.length;
      await vi.advanceTimersByTimeAsync(58_000);
      expect(asks).toHaveBeenCalledTimes(before);
      // Back from the tab where they signed in.
      vi.stubGlobal('fetch', answers);
      heard.get('focus')!();
      await vi.advanceTimersByTimeAsync(0);
      Socket.all[1]!.open();
      expect(ready()).toMatchObject({ held: false, signedOut: false, page: { title: 'Weekly' } });
    },
  );
  it('says so when the sign-in is missing before the page was ever shown', async () => {
    vi.stubGlobal('fetch', async () => new Response('', { status: 401 }));
    await start();
    expect(state).toEqual({ kind: 'signed-out' });
  });

  it('asks for the page of its address, and shows the one that the serve sends with its comments', async () => {
    await start();
    expect(state).toEqual({ kind: 'opening' });
    const [socket] = Socket.all;
    expect([String(socket!.url), socket!.protocol]).toEqual([
      `wss://hub.example/r/x/x/colab/api/guest/${PAGE}`,
      'colab-guest-v1',
    ]);
    socket!.open();
    // The secret is in no address: the header and the first message have it.
    expect(asked).toEqual([
      {
        url: `https://hub.example/r/x/x/colab/api/guest/${PAGE}`,
        authorization: `Bearer ${SECRET}`,
        // Else an ended sign-in is an answer from another site, which nothing here can read.
        'X-Requested-With': 'XMLHttpRequest',
      },
    ]);
    expect(socket!.sent).toEqual([
      { type: 'open', secret: SECRET, person: PERSON },
      { type: 'page-join', writer: expect.any(String), fresh: true },
    ]);
    const { page: shown, held } = ready();
    expect([held, shown.id, shown.title]).toEqual([false, PAGE, 'Weekly']);
    expect(shown.threads[0]).toMatchObject({ threadId: THREAD, comments: [{ body: 'Look' }] });
    expect(shown.asks).toMatchObject([{ agentName: 'helper', reply: 'Done', message: '' }]);
  });

  it('says nothing of who it is where a person signs in, and has the name from the service', async () => {
    const fetched = vi.fn(async (_url: URL, _options: RequestInit) =>
      Response.json({ right: 'edit', stream: true, name: 'Robin' }),
    );
    vi.stubGlobal('fetch', fetched);
    await start({ page: PAGE, name: '' });
    const [socket] = Socket.all;
    socket!.open();
    expect(fetched.mock.calls[0]![1].headers).toEqual({ 'X-Requested-With': 'XMLHttpRequest' });
    expect(socket!.sent.map(({ type }) => type)).toEqual(['page-join']);
    const { name, rename, session: open } = ready();
    expect([name, rename]).toEqual(['Robin', undefined]);
    const comment = open.discussion.create('Hello', { block: BLOCK! });
    const refused = expect(comment).rejects.toThrow('Access ended');
    expect(socket!.sent[1]).toEqual({
      type: 'comment',
      operation: expect.any(String),
      comment: { block: BLOCK, body: 'Hello' },
    });
    session.close();
    await refused;
  });

  it('sends an edit, and shows it once it is stored', async () => {
    await start();
    const [socket] = Socket.all;
    socket!.open();
    const before = ready().page.seq;
    const done = ready().session.binding.blocks!([
      { op: 'text', id: BLOCK!, format: { from: 0, to: 5, mark: 'bold', value: true } },
    ]);
    const { change } = socket!.sent[2]!;
    expect(change).toMatchObject({ number: 1, base: 1 });
    socket!.hear('page-changed', {
      revision: 2,
      writer: socket!.sent[1]!.writer,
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
    status = 200;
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
    status = 401;
    Socket.all[0]!.close();
    await vi.advanceTimersByTimeAsync(0);
    expect(state).toEqual({ kind: 'ended' });
    await refused;
    await vi.advanceTimersByTimeAsync(60_000);
    expect(Socket.all).toHaveLength(1);
  });

  it('sends a comment again under the same operation when its answer was lost', async () => {
    await start();
    Socket.all[0]!.open();
    const made = ready().session.discussion.create('Is this right?', { block: BLOCK! });
    const first = Socket.all[0]!.sent[2]!;
    expect(first).toMatchObject({ type: 'comment', name: 'Sam' });
    expect(first.comment).toEqual({ block: BLOCK, body: 'Is this right?' });
    Socket.all[0]!.close();
    await vi.advanceTimersByTimeAsync(0);
    Socket.all[1]!.open();
    expect(Socket.all[1]!.sent[2]).toEqual(first);
    Socket.all[1]!.hear('commented', { operation: first.operation });
    expect(await made).toEqual({ writer: GUEST, id: first.operation });
  });

  it('streams the bytes with their digest when the service offers it', async () => {
    vi.stubGlobal('fetch', async () => Response.json({ right: 'edit', stream: true }));
    await start();
    Socket.all[0]!.open();
    const files = ready().session.binding.files!;
    const input = { filename: 'test file', mediaType: 'text/plain', bytes: bytes('abc') };
    const put = vi.fn(
      async (_url: URL, _options: RequestInit) => new Response(null, { status: 200 }),
    );
    vi.stubGlobal('fetch', put);
    const done = await files.attachments.upload(input, files.target(), () => {});
    const [url, options] = put.mock.calls[0]!;
    expect(url.pathname).toBe(
      '/r/x/x/colab/api/guest/' + PAGE + '/files/' + done.original.descriptor.attachmentId,
    );
    expect(options).toMatchObject({
      method: 'PUT',
      body: input.bytes,
      headers: {
        'X-Colab-Name': 'test%20file',
        'X-Content-SHA256': 'ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad',
      },
    });
  });

  it('adds a file under one ID, however often it is sent, and then its block', async () => {
    await start();
    const [socket] = Socket.all;
    socket!.open();
    const answers = [
      undefined,
      { status: 503, code: 'UNAVAILABLE' },
      { status: 409, code: 'SHARE_EXISTS' },
      { status: 200 },
      { status: 507, code: 'SHARE_DISK' },
      { status: 409, code: 'FILES_FULL' },
      { status: 403, code: 'SHARE_VIEW_ONLY' },
    ];
    const sent: { url: string; method?: string; id: string; name: string; bytes: number }[] = [];
    vi.stubGlobal(
      'fetch',
      async (url: URL, { method, body }: { method: string; body: FormData }) => {
        const [[id, file]] = [...body.entries()] as [[string, File]];
        sent.push({ url: String(url), method, id, name: file.name, bytes: file.size });
        const answer = answers.shift();
        if (!answer) throw new TypeError('offline');
        return { ok: answer.status === 200, status: answer.status, json: async () => answer };
      },
    );
    const files = ready().session.binding.files!;
    const input = { filename: 'plan.pdf', mediaType: 'application/pdf', bytes: new Uint8Array(3) };
    const upload = () => files.attachments.upload(input, files.target(), () => {});
    const first = upload();
    const second = expect(upload()).rejects.toThrow('has no room');
    await vi.advanceTimersByTimeAsync(1_900);
    expect(sent).toHaveLength(1); // the other one waits for it
    await vi.advanceTimersByTimeAsync(2_200);
    const { attachmentId } = (await first).original.descriptor;
    await second;
    // A lost answer and a busy service kept its ID. One that is used up for something else is given up once.
    expect(sent[1]).toEqual(sent[0]);
    expect(sent[2]).toEqual(sent[0]);
    expect(sent[3]).toEqual({
      url: `https://hub.example/r/x/x/colab/api/guest/${PAGE}/files`,
      method: 'POST',
      id: attachmentId,
      name: 'plan.pdf',
      bytes: 3,
    });
    expect(sent[3]!.id).not.toBe(sent[0]!.id);
    await expect(upload()).rejects.toThrow('no room for more files');
    await expect(upload()).rejects.toThrow('only for reading');

    const before = socket!.sent.length;
    const shown = files.addToBlocks!([], [{ op: 'delete', id: BLOCK! }]);
    expect(socket!.sent[before]).toMatchObject({ type: 'page-change' });
    const dropped = expect(shown).rejects.toThrow('Page closed');
    session.close();
    await dropped;
  });

  it('shows only this browser’s own comments as its own', () => {
    const told = threads();
    const [said] = told.threads[0]!.comments;
    const shared = [
      { ...said, writer: GUEST, id: id(30), own: true },
      { ...said, writer: GUEST, id: id(31) },
    ];
    told.threads[0]!.comments.push(...shared);
    const [thread] = guestDiscussion(told).threads;
    expect(thread!.comments.map(({ ref }) => ref.writer === GUEST)).toEqual([false, true, false]);
  });

  it('reads without a way to write when the address only views', async () => {
    right = 'view';
    await start();
    const [socket] = Socket.all;
    socket!.open();
    expect(ready().right).toBe('view');
    expect(socket!.sent[1]).toMatchObject({ type: 'page-join', writer: '' });
    await expect(
      ready().session.binding.blocks!([
        { op: 'text', id: BLOCK!, format: { from: 0, to: 5, mark: 'bold', value: true } },
      ]),
    ).rejects.toThrow();
    expect(socket!.sent).toHaveLength(2);
  });

  it('keeps what a full disk refused, and sends it again until it is stored', async () => {
    await start();
    const [socket] = Socket.all;
    socket!.open();
    let stored = false;
    const typed = { op: 'text', id: BLOCK!, format: { from: 0, to: 5, mark: 'bold', value: true } };
    void ready().session.binding.blocks!([typed as never]).then(() => (stored = true));
    const said = ready().session.discussion.create('Fine', { block: BLOCK! });
    const [, , change, comment] = socket!.sent;
    const refuse = () => {
      socket!.hear('page-refused', { number: String(change!.change.number), code: 'SHARE_DISK' });
      socket!.hear('commented', { operation: comment!.operation, code: 'SHARE_DISK' });
    };
    refuse();
    expect(ready().full).toBe(true);
    await vi.advanceTimersByTimeAsync(5_000);
    refuse();
    await vi.advanceTimersByTimeAsync(5_000);
    expect(socket!.sent.slice(2)).toEqual([change, comment, change, comment, change, comment]);
    expect([Socket.all.length, stored]).toEqual([1, false]);
    socket!.hear('page-changed', {
      revision: 2,
      writer: socket!.sent[1]!.writer,
      number: change!.change.number,
      ops: [{ id: BLOCK, format: typed.format }],
    });
    socket!.hear('commented', { operation: comment!.operation });
    await said;
    expect([ready().full, stored]).toEqual([false, true]);
  });

  it('keeps what a page that is taken back refused, and does not send it again', async () => {
    await start();
    const [socket] = Socket.all;
    socket!.open();
    let settled = false;
    const typed = { op: 'text', id: BLOCK!, format: { from: 0, to: 5, mark: 'bold', value: true } };
    void ready().session.binding.blocks!([typed as never])
      .catch(() => {}) // when the tab is closed
      .then(() => (settled = true));
    const change = socket!.sent[2];
    socket!.hear('page-refused', { number: String(change!.change.number), code: 'SHARE_FROZEN' });
    await vi.advanceTimersByTimeAsync(10_000);
    expect([ready().frozen, settled, socket!.sent.length]).toEqual([true, false, 3]);
  });

  it('says that there is no room to edit, and joins as the same writer once there is', async () => {
    await start();
    // Each connection is refused, until the page says so.
    for (let n = 0; n < 10 && state.kind !== 'failed'; n++) {
      const socket = Socket.all.at(-1)!;
      if (!socket.sent.length) {
        socket.onopen!();
        socket.hear('page-refused', { code: 'SHARE_DISK' });
        socket.close();
      }
      await vi.advanceTimersByTimeAsync(5_000);
    }
    if (state.kind !== 'failed') throw new Error(state.kind);
    expect(state.full).toBe(true);
    const refused = Socket.all.length;
    state.retry();
    await vi.advanceTimersByTimeAsync(0);
    expect(Socket.all).toHaveLength(refused + 1);
    Socket.all.at(-1)!.open();
    ready();
    const joins = Socket.all.map(({ sent }) => sent[1]);
    expect(new Set(joins.map((join) => JSON.stringify(join))).size).toBe(1);
  });

  it('refuses a comment that the serve refuses', async () => {
    await start();
    Socket.all[0]!.open();
    const made = ready().session.discussion.edit({ writer: GUEST!, id: SAID! }, '1', 'Better');
    const refused = expect(made).rejects.toThrow('COLAB_INVALID');
    const { operation, comment } = Socket.all[0]!.sent[2]!;
    expect(comment).toEqual({ message: SAID, revision: '1', body: 'Better' });
    Socket.all[0]!.hear('commented', { operation, code: 'COLAB_INVALID' });
    await refused;
  });

  it('says that the page does not open, and tries again when asked', async () => {
    status = undefined;
    await start();
    await vi.advanceTimersByTimeAsync(30_000);
    if (state.kind !== 'failed') throw new Error(state.kind);
    expect(state.full).toBe(false);
    status = 200;
    state.retry();
    await vi.advanceTimersByTimeAsync(0);
    expect(state).toEqual({ kind: 'opening' });
    Socket.all[0]!.open();
    ready();
  });
});
