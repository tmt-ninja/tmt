import { binary, decodeText, encodeBinary, text } from '@tmt/colab-client';
import { describe, expect, it, vi } from 'vite-plus/test';
import { boardFrame, boardLine } from '../src/board/line.js';
import { type BoardOp, type Item, type Items } from '../src/board/record.js';
import { Refused, takeOps } from './board-rules.js';
import { BoardChannel, type BoardWatcher } from '../src/board/sync.js';

// The tests run without a window. What asks before leaving is counted here.
const asking = new Set<unknown>();
vi.stubGlobal('addEventListener', (_: string, ask: unknown) => asking.add(ask));
vi.stubGlobal('removeEventListener', (_: string, ask: unknown) => asking.delete(ask));

/** A serve with one board: it takes changes in their order, and holds what it sends until asked. */
class Serve {
  items: Items = new Map();
  gone = new Map<string, Item>();
  revision = 1;
  changes: { revision: number; writer: string; number: number; ops: BoardOp[] }[] = [];
  last = new Map<string, number>();
  open = new Map<string, { writer: string; line: { send: ReturnType<typeof vi.fn> } }>();
  /** Answers wait here, as on a slow line. */
  slow?: (() => void)[];
  parts: Uint8Array[] = [];
  refuse?: string;
  /** The pictures that it has, and those it has no room for. */
  files = new Set<string>();
  full = false;

  connect(page: string) {
    const line = {
      send: vi.fn((type: string, fields: Record<string, unknown>) => {
        if (type === 'board-join') {
          const writer = fields.writer as string;
          this.open.set(page, { writer, line });
          const from = Number(fields.from);
          const missed = this.changes.filter((c) => c.revision > from);
          this.#tell(page, 'board-joined', {
            board: 'chat',
            revision: this.revision,
            last: this.last.get(writer) ?? 0,
            known: fields.fresh === true || this.last.has(writer),
            // As the Go side writes it: nothing missed, or an empty board, is not named.
            whole: !from,
            ...(from
              ? missed.length && { missed }
              : this.items.size && { items: Object.fromEntries(this.items) }),
          });
        } else if (type === 'board-file-add') {
          const { file, count } = fields;
          if (this.full && !this.files.has(file as string))
            return boardFrame(page, {
              type: 'board-file-refused',
              board: 'chat',
              file,
              code: 'COLAB_CAPACITY',
            });
          this.files.add(file as string); // of one part, in these tests
          boardFrame(page, { type: 'board-file-added', board: 'chat', file, next: count });
        } else if (type === 'board-change') {
          if (fields.change) return this.take(page, fields.change as never);
          this.parts.push(binary(fields.bytes, 32 * 1024));
          if (this.parts.length < Number(fields.count)) return;
          this.take(page, JSON.parse(this.parts.splice(0).map(decodeText).join('')) as never);
        }
      }),
    };
    boardLine(page, line);
    return line;
  }
  take(page: string, { number, ops }: { number: number; ops: BoardOp[] }) {
    const { writer } = this.open.get(page)!;
    const refuse = (code: string) =>
      boardFrame(page, { type: 'board-refused', board: 'chat', number: `${number}`, code });
    if (this.refuse) {
      const code = this.refuse;
      this.refuse = undefined;
      return refuse(code);
    }
    expect(number).toBe((this.last.get(writer) ?? 0) + 1);
    let taken;
    try {
      taken = takeOps(this.items, this.gone, ops);
    } catch (error) {
      if (error instanceof Refused) return refuse(error.code);
      throw error;
    }
    for (const { id } of taken.applied) {
      const file = taken.items.get(id)?.file as string | undefined;
      if (file && file !== this.items.get(id)?.file && !this.files.has(file))
        return refuse('COLAB_STATE_MISSING');
    }
    this.items = taken.items;
    this.gone = new Map(taken.gone);
    this.last.set(writer, number);
    const change = { revision: ++this.revision, writer, number, ops: taken.applied };
    this.changes.push(change);
    for (const to of this.open.keys()) this.#tell(to, 'board-changed', { board: 'chat', change });
  }
  #tell(page: string, type: string, value: unknown) {
    const raw = text(JSON.stringify(value));
    const send = () => {
      const count = Math.ceil(raw.length / 32768);
      for (let index = 0; index < count; index++) {
        const bytes = encodeBinary(raw.slice(index * 32768, (index + 1) * 32768));
        boardFrame(page, { type, index, count, bytes });
      }
    };
    if (this.slow) this.slow.push(send);
    else send();
  }
}
const wholeFrame = (type: string, value: unknown) => ({
  type,
  index: 0,
  count: 1,
  bytes: encodeBinary(text(JSON.stringify(value))),
});
const item = (id: string, more: object = {}): Item =>
  ({ id, kind: 'box', at: [0, 0, 1, 1], order: 'a1', ...more }) as Item;
const tab = (page: string, watcher: Partial<BoardWatcher> = {}) => {
  const moved = vi.fn();
  return { channel: new BoardChannel(page, 'chat', { moved, ...watcher }), moved };
};
const put = (channel: BoardChannel, ...items: Item[]) =>
  channel.draw(new Map([...channel.items, ...items.map((one) => [one.id, one] as const)]));

describe('a board in two tabs', () => {
  it('shows each what the other draws, and does not echo ones own', async () => {
    const serve = new Serve();
    const [ann, bob] = [tab('a1'), tab('b1')];
    serve.connect('a1');
    serve.connect('b1');
    await Promise.all([ann.channel.ready(), bob.channel.ready()]);
    put(ann.channel, item('a'));
    expect([...bob.channel.items.keys()]).toEqual(['a']);
    expect(bob.moved).toHaveBeenCalledTimes(1);
    expect(ann.moved).not.toHaveBeenCalled();
    ann.channel.close();
    bob.channel.close();
  });

  it('keeps a move and a color that cross on the way', () => {
    const serve = new Serve();
    const [ann, bob] = [tab('a2'), tab('b2')];
    serve.connect('a2');
    serve.connect('b2');
    put(ann.channel, item('a'));
    serve.slow = [];
    put(ann.channel, item('a', { at: [5, 5, 1, 1] }));
    put(bob.channel, item('a', { color: 'red' }));
    for (const send of serve.slow.splice(0)) send();
    for (const { channel } of [ann, bob])
      expect(channel.items.get('a')).toMatchObject({ at: [5, 5, 1, 1], color: 'red' });
    ann.channel.close();
    bob.channel.close();
  });

  it('sends what was drawn without a connection, once, and hears what it missed', () => {
    const serve = new Serve();
    const waiting = vi.fn();
    const [ann, bob] = [tab('a3', { waiting }), tab('b3')];
    const line = serve.connect('a3');
    serve.connect('b3');
    put(ann.channel, item('a'));
    serve.slow = []; // the answer to this one is lost with the connection
    put(ann.channel, item('b'));
    boardLine('a3', line, true);
    serve.open.delete('a3');
    serve.slow = undefined;
    put(ann.channel, item('c'));
    put(bob.channel, item('d'));
    expect(waiting).toHaveBeenLastCalledWith(true);
    serve.connect('a3');
    expect([...serve.items.keys()].sort()).toEqual(['a', 'b', 'c', 'd']);
    expect([...ann.channel.items.keys()].sort()).toEqual(['a', 'b', 'c', 'd']);
    expect(serve.changes.filter(({ ops }) => ops.some(({ id }) => id === 'b'))).toHaveLength(1);
    expect(waiting).toHaveBeenLastCalledWith(false);
    ann.channel.close();
    bob.channel.close();
  });

  it('hears of what an agent drew, now or while it was away, and takes it back in one change', () => {
    const serve = new Serve();
    const drawn = vi.fn();
    const ann = tab('a9', { drawn });
    serve.connect('a9');
    put(ann.channel, item('a'));
    const [b, c] = [item('b', { by: 'sol' }), item('c', { by: 'sol' })];
    const change = {
      revision: ++serve.revision,
      writer: 'agent',
      number: 1,
      agent: 'sol',
      ops: [
        { id: 'b', put: b },
        { id: 'c', put: c },
      ],
      undo: [
        { id: 'b', delete: true },
        { id: 'c', delete: true },
      ] as const,
    };
    serve.items = new Map([...serve.items, ['b', b], ['c', c]]);
    boardFrame('a9', wholeFrame('board-changed', { board: 'chat', change }));
    expect(drawn).toHaveBeenCalledTimes(1);
    expect(ann.channel.drawn).toEqual([change]);
    expect(ann.moved).toHaveBeenCalledTimes(1);

    const before = serve.changes.length;
    ann.channel.takeBack([change]);
    expect(serve.changes).toHaveLength(before + 1);
    expect([...serve.items.keys()]).toEqual(['a']);
    expect(ann.moved).toHaveBeenCalledTimes(2);
    expect([...ann.channel.items.keys()]).toEqual(['a']);
    ann.channel.takeBack([change]); // there is nothing left to take back
    expect(serve.changes).toHaveLength(before + 1);
    ann.channel.close();
  });

  it('takes back in a fresh tab what an agent added or changed and then removed', () => {
    const serve = new Serve();
    const ann = tab('c9');
    const made = { writer: 'agent', agent: 'sol' };
    const [a, b] = [item('a', { text: 'New' }), item('b', { by: 'sol' })];
    serve.gone = new Map([
      ['a', a],
      ['b', b],
    ]);
    const line = { send: vi.fn() };
    boardLine('c9', line);
    const joined = {
      board: 'chat',
      revision: 3,
      last: 0,
      known: true,
      whole: true,
      gone: { a, b },
      drawn: [
        {
          ...made,
          revision: 2,
          number: 1,
          ops: [
            { id: 'a', set: { text: 'New' } },
            { id: 'b', put: b },
          ],
          undo: [
            { id: 'a', set: { text: 'Mine' } },
            { id: 'b', delete: true },
          ],
        },
        {
          ...made,
          revision: 3,
          number: 2,
          ops: [
            { id: 'a', delete: true },
            { id: 'b', delete: true },
          ],
          undo: [
            { id: 'a', restore: true },
            { id: 'b', restore: true },
          ],
        },
      ],
    };
    boardFrame('c9', wholeFrame('board-joined', joined));
    ann.channel.takeBack(ann.channel.drawn);
    expect([...ann.channel.items.values()]).toEqual([item('a', { text: 'Mine' })]);
    const [, { change }] = line.send.mock.lastCall as [string, { change: { ops: BoardOp[] } }];
    const taken = takeOps(serve.items, serve.gone, change.ops);
    expect([...taken.items.values()]).toEqual([item('a', { text: 'Mine' })]);
    ann.channel.close();
  });

  it('stores a picture again before what shows it, if the board gave its room away', async () => {
    const serve = new Serve();
    const refused = vi.fn();
    const [ann, bob] = [tab('p8', { refused }), tab('q8')];
    serve.connect('p8');
    serve.connect('q8');
    const png = (text: string) => new Blob([text], { type: 'image/png' });
    const file = await ann.channel.addFile(png('one'));
    serve.files.clear(); // before the item was drawn
    put(ann.channel, item('p', { kind: 'picture', file }));
    put(ann.channel, item('b'));
    expect(serve.items.size).toBe(0);
    await vi.waitFor(() => expect([...bob.channel.items.keys()]).toEqual(['p', 'b']));
    expect(serve.files.has(file)).toBe(true);

    const drop = () =>
      ann.channel.draw(new Map([...ann.channel.items].filter(([id]) => id !== 'p')));
    const before = ann.channel.items;
    drop();
    serve.files.clear();
    ann.channel.draw(before); // Undo
    expect(bob.channel.items.has('p')).toBe(false);
    await vi.waitFor(() => expect(bob.channel.items.has('p')).toBe(true));
    expect(serve.files.has(file)).toBe(true);
    expect(refused).not.toHaveBeenCalled();

    drop();
    serve.files.clear();
    serve.full = true;
    ann.channel.draw(before);
    put(ann.channel, item('c'));
    await vi.waitFor(() =>
      expect(refused).toHaveBeenCalledWith('COLAB_CAPACITY', expect.anything()),
    );
    for (const { channel } of [ann, bob]) expect([...channel.items.keys()]).toEqual(['b', 'c']);
    expect(ann.channel.waits).toBe(false);
    ann.channel.close();
    bob.channel.close();
  });

  it('asks before the page is left while a drawing waits, and only then', () => {
    const serve = new Serve();
    const ann = tab('c7');
    const line = serve.connect('c7');
    put(ann.channel, item('a'));
    expect(asking.size).toBe(0);
    boardLine('c7', line, true);
    put(ann.channel, item('b'));
    put(ann.channel, item('c'));
    expect(asking.size).toBe(1);
    serve.connect('c7');
    expect(asking.size).toBe(0);
    ann.channel.close();
  });

  it('comes as a new tab when the serve has forgotten it', () => {
    const serve = new Serve();
    const ann = tab('a7');
    const line = serve.connect('a7');
    put(ann.channel, item('a'));
    boardLine('a7', line, true);
    put(ann.channel, item('b'));
    serve.last.clear();
    serve.connect('a7');
    expect([...serve.items.keys()]).toEqual(['a', 'b']);
    expect(new Set(serve.changes.map(({ writer }) => writer)).size).toBe(2);
    ann.channel.close();
  });

  it('takes back a delete, and the other tab gets the item again', () => {
    const serve = new Serve();
    const [ann, bob] = [tab('a4'), tab('b4')];
    serve.connect('a4');
    serve.connect('b4');
    put(ann.channel, item('a', { text: 'Mine' }));
    const before = ann.channel.items;
    ann.channel.draw(new Map());
    expect(bob.channel.items.size).toBe(0);
    ann.channel.draw(before);
    expect(serve.changes.at(-1)!.ops).toEqual([{ id: 'a', put: item('a', { text: 'Mine' }) }]);
    expect(bob.channel.items.get('a')).toMatchObject({ text: 'Mine' });
    ann.channel.close();
    bob.channel.close();
  });

  it('takes back a delete that the serve has already forgotten', () => {
    const serve = new Serve();
    const ann = tab('a8');
    serve.connect('a8');
    put(ann.channel, item('a', { text: 'Mine' }), item('b'));
    const before = ann.channel.items;
    ann.channel.draw(new Map([...before].filter(([id]) => id === 'b')));
    serve.gone.clear(); // the board was full
    ann.channel.draw(before);
    expect(serve.items.get('a')).toMatchObject({ text: 'Mine' });
    expect(ann.channel.items.get('a')).toMatchObject({ text: 'Mine' });
    expect(ann.channel.waits).toBe(false);
    ann.channel.close();
  });

  it('keeps what it shows after a break in which nothing happened', () => {
    const serve = new Serve();
    const ann = tab('c1');
    const line = serve.connect('c1');
    put(ann.channel, item('a'));
    boardLine('c1', line, true);
    serve.connect('c1');
    expect([...ann.channel.items.keys()]).toEqual(['a']);
    put(ann.channel, item('b'));
    expect([...ann.channel.items.keys()]).toEqual(['a', 'b']);
    ann.channel.close();
  });

  it.each(['before the answer', 'without a connection'])('takes back a delete %s', (when) => {
    const serve = new Serve();
    const ann = tab('c2');
    const line = serve.connect('c2');
    put(ann.channel, item('a', { text: 'Mine' }));
    if (when === 'before the answer') serve.slow = [];
    else boardLine('c2', line, true);
    const before = ann.channel.items;
    ann.channel.draw(new Map());
    ann.channel.draw(before);
    if (serve.slow) while (serve.slow.length) serve.slow.shift()!();
    else serve.connect('c2');
    expect(serve.items.get('a')).toMatchObject({ text: 'Mine' });
    expect(ann.channel.items.get('a')).toMatchObject({ text: 'Mine' });
    ann.channel.close();
  });

  it('does not undo what others did since the serve forgot it', () => {
    const serve = new Serve();
    const refused = vi.fn();
    const [ann, bob] = [tab('c3', { refused }), tab('d3')];
    const line = serve.connect('c3');
    serve.connect('d3');
    put(ann.channel, item('a'));
    serve.slow = []; // stored, and the answer is lost
    put(ann.channel, item('a', { color: 'blue' }), item('b'));
    boardLine('c3', line, true);
    serve.open.delete('c3');
    for (const send of serve.slow.splice(0)) send();
    serve.slow = undefined;
    put(bob.channel, item('a', { color: 'red' }), item('b', { color: 'red' }));
    serve.last.clear();
    serve.connect('c3');
    for (const id of ['a', 'b']) {
      expect(serve.items.get(id)).toMatchObject({ color: 'red' });
      expect(ann.channel.items.get(id)).toMatchObject({ color: 'red' });
    }
    expect(refused).toHaveBeenCalledWith('COLAB_STALE_BASE');
    ann.channel.close();
    bob.channel.close();
  });

  it('loses only the drawing that is refused, not those that waited with it', () => {
    const serve = new Serve();
    const refused = vi.fn();
    const ann = tab('c4', { refused });
    put(ann.channel, item('a'));
    put(ann.channel, item('large', { text: 'x'.repeat(33_000) }));
    put(ann.channel, item('b'));
    serve.connect('c4');
    expect([...serve.items.keys()]).toEqual(['a', 'b']);
    expect([...ann.channel.items.keys()]).toEqual(['a', 'b']);
    expect(refused).toHaveBeenCalledTimes(1);
    ann.channel.close();
  });

  it('stores a drawing that takes the place of a full board as one, or nothing of it', () => {
    const serve = new Serve();
    const refused = vi.fn();
    const ann = tab('c6', { refused });
    serve.connect('c6');
    put(ann.channel, ...Array.from({ length: 5000 }, (_, n) => item(`i${n}`)));
    const before = ann.channel.items;
    ann.channel.draw(new Map([['large', item('large', { text: 'x'.repeat(33_000) })]]));
    expect(refused).toHaveBeenCalledTimes(1);
    expect(serve.items.size).toBe(5000);
    expect(ann.channel.items).toEqual(before);
    ann.channel.draw(new Map([['small', item('small')]]));
    expect([...serve.items.keys()]).toEqual(['small']);
    ann.channel.close();
  });

  it('sends much that waited in changes of a size that the serve takes', () => {
    const serve = new Serve();
    const ann = tab('c5');
    const line = serve.connect('c5');
    put(ann.channel, item('a'));
    boardLine('c5', line, true);
    for (let n = 0; n < 150; n++)
      put(ann.channel, item('a', { text: String(n).padEnd(30_000, 'x') }));
    const sizes: number[] = [];
    const take = serve.take.bind(serve);
    serve.take = (page, change) => {
      sizes.push(JSON.stringify(change).length);
      take(page, change);
    };
    serve.connect('c5');
    expect(serve.items.get('a')!.text).toMatch(/^149x/);
    expect(Math.max(...sizes)).toBeLessThan(1.1 * 1024 * 1024);
    ann.channel.close();
  });

  it('takes a refused change off and goes on with the next', () => {
    const serve = new Serve();
    const refused = vi.fn();
    const ann = tab('a5', { refused });
    serve.connect('a5');
    serve.refuse = 'COLAB_CAPACITY';
    put(ann.channel, item('a'));
    expect(refused).toHaveBeenCalledWith('COLAB_CAPACITY', undefined);
    expect(ann.channel.items.size).toBe(0);
    put(ann.channel, item('b'));
    expect([...serve.items.keys()]).toEqual(['b']);
    ann.channel.close();
  });

  it('sends a large change in parts that make the whole', () => {
    const ann = tab('a6');
    const sent: Record<string, unknown>[] = [];
    boardLine('a6', {
      send: (type, fields) => {
        if (type === 'board-change') sent.push(fields);
      },
    });
    boardFrame('a6', {
      type: 'board-joined',
      index: 0,
      count: 1,
      bytes: encodeBinary(
        text(JSON.stringify({ board: 'chat', revision: 0, last: 0, known: true, whole: true })),
      ),
    });
    put(ann.channel, ...Array.from({ length: 3000 }, (_, n) => item(`i${n}`)));
    expect(sent.length).toBeGreaterThan(1);
    const whole = JSON.parse(
      sent.map(({ bytes }) => decodeText(binary(bytes, 32 * 1024))).join(''),
    ) as { ops: unknown[] };
    expect(whole.ops).toHaveLength(3000);
    ann.channel.close();
  });
});

describe('Keep as a page', () => {
  const joined = (more = {}) =>
    wholeFrame('board-joined', {
      board: 'chat',
      revision: 1,
      last: 0,
      known: true,
      whole: true,
      ...more,
    });
  const asked = (line: { send: ReturnType<typeof vi.fn> }) =>
    line.send.mock.calls.filter(([type]) => type === 'board-keep').map(([, fields]) => fields);
  const kept = { page: 'k1', workNumber: 'TMT-7' };

  it('asks again after a lost connection, and is told once', () => {
    const watcher = { moved: vi.fn(), kept: vi.fn() };
    const channel = new BoardChannel('k1', 'chat', watcher);
    const [first, second] = [{ send: vi.fn() }, { send: vi.fn(), keeps: true }];
    boardLine('k1', first);
    expect(channel.keeps).toBe(false);
    boardFrame('k1', joined());
    channel.keep('Plan');
    expect(asked(first)).toEqual([{ board: 'chat', title: 'Plan' }]);
    boardLine('k1', first, true);
    boardLine('k1', second);
    expect(channel.keeps).toBe(true);
    boardFrame('k1', joined());
    expect(asked(second)).toHaveLength(1);
    boardFrame('k1', { type: 'board-kept', board: 'chat', kept });
    expect([channel.kept, channel.keeping]).toEqual([kept, undefined]);
    expect(watcher.kept).toHaveBeenCalledTimes(2); // asked, and answered
    channel.close();
  });
  it('was made although the answer was lost, and is not asked for twice', () => {
    const channel = new BoardChannel('k2', 'chat', { moved: vi.fn() });
    const [first, second] = [{ send: vi.fn() }, { send: vi.fn() }];
    boardLine('k2', first);
    boardFrame('k2', joined());
    channel.keep('Plan');
    boardLine('k2', first, true);
    boardLine('k2', second);
    boardFrame('k2', joined({ kept }));
    expect([channel.kept, asked(second)]).toEqual([kept, []]);
    // Its page was deleted, so it can be kept again.
    boardFrame('k2', { type: 'board-ended', board: 'chat' });
    boardFrame('k2', joined());
    expect(channel.kept).toBeUndefined();
    channel.close();
  });
  it('asks after what was drawn is stored, also when a lost connection took it', () => {
    const channel = new BoardChannel('k4', 'chat', { moved: vi.fn() });
    const [first, second] = [{ send: vi.fn() }, { send: vi.fn() }];
    boardLine('k4', first);
    boardFrame('k4', joined());
    channel.draw(new Map([['a', item('a')]]));
    channel.keep('Plan');
    expect(asked(first)).toEqual([]);
    boardLine('k4', first, true);
    boardLine('k4', second);
    boardFrame('k4', joined());
    expect(asked(second)).toEqual([]);
    const [, { change }] = second.send.mock.lastCall as [string, { change: { ops: BoardOp[] } }];
    const writer = (second.send.mock.calls[0] as [string, { writer: string }])[1].writer;
    boardFrame(
      'k4',
      wholeFrame('board-changed', { board: 'chat', change: { ...change, revision: 2, writer } }),
    );
    expect(asked(second)).toHaveLength(1);
    channel.close();
  });
  it('takes one name at a time, and asks before the page is left', () => {
    const channel = new BoardChannel('k5', 'chat', { moved: vi.fn() });
    const line = { send: vi.fn() };
    boardLine('k5', line);
    boardFrame('k5', joined());
    channel.keep('x'.repeat(513));
    channel.keep('Plan');
    expect(asked(line)).toHaveLength(1);
    expect(asking.size).toBe(1);
    const refused = { type: 'board-keep-refused', board: 'chat', message: 'Too long.' };
    boardFrame('k5', refused);
    channel.keep('Plan');
    expect(asked(line).at(-1)).toEqual({ board: 'chat', title: 'Plan' });
    expect(channel.keeping).toEqual({ title: 'Plan' });
    boardFrame('k5', { type: 'board-kept', board: 'chat', kept });
    expect([channel.kept, channel.keeping, asking.size]).toEqual([kept, undefined, 0]);
    channel.close();
  });
  it('says why it was refused', () => {
    const channel = new BoardChannel('k3', 'chat', { moved: vi.fn() });
    boardLine('k3', { send: vi.fn() });
    boardFrame('k3', joined());
    channel.keep('Plan');
    boardFrame('k3', { type: 'board-keep-refused', board: 'chat', message: 'This space is full.' });
    expect(channel.keeping).toEqual({ title: 'Plan', failed: 'This space is full.' });
    expect(asking.size).toBe(0);
    channel.close();
  });
});
