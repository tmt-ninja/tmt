import { binary, decodeText, encodeBinary, text } from '@tmt/colab-client';
import { describe, expect, it, vi } from 'vite-plus/test';
import { boardFrame, boardLine } from '../src/board/line.js';
import { applyOps, type BoardOp, type Item, type Items } from '../src/board/record.js';
import { BoardChannel, type BoardWatcher } from '../src/board/sync.js';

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
  refuse?: string;

  connect(page: string) {
    const line = {
      send: vi.fn((type: string, fields: Record<string, unknown>) => {
        if (type === 'board-join') {
          const writer = fields.writer as string;
          this.open.set(page, { writer, line });
          const from = Number(fields.from);
          this.#tell(page, 'board-joined', {
            board: 'chat',
            revision: this.revision,
            last: this.last.get(writer) ?? 0,
            known: fields.fresh === true || this.last.has(writer),
            ...(from
              ? { missed: this.changes.filter((c) => c.revision > from) }
              : { items: Object.fromEntries(this.items) }),
          });
        } else if (type === 'board-change') this.take(page, fields.change as never);
      }),
    };
    boardLine(page, line);
    return line;
  }
  take(page: string, { number, ops }: { number: number; ops: BoardOp[] }) {
    const { writer } = this.open.get(page)!;
    if (this.refuse) {
      const code = this.refuse;
      this.refuse = undefined;
      return boardFrame(page, { type: 'board-refused', board: 'chat', number: `${number}`, code });
    }
    expect(number).toBe((this.last.get(writer) ?? 0) + 1);
    const whole = ops.flatMap((op): BoardOp[] => {
      const back = 'restore' in op ? this.gone.get(op.id) : undefined;
      return back ? [{ id: op.id, put: back }] : 'restore' in op ? [] : [op];
    });
    for (const op of whole)
      if ('delete' in op && this.items.has(op.id)) this.gone.set(op.id, this.items.get(op.id)!);
    this.items = applyOps(this.items, whole);
    this.last.set(writer, number);
    const change = { revision: ++this.revision, writer, number, ops: whole };
    this.changes.push(change);
    for (const to of this.open.keys()) this.#tell(to, 'board-changed', { board: 'chat', change });
  }
  #tell(page: string, type: string, value: unknown) {
    const raw = text(JSON.stringify(value));
    const send = () =>
      boardFrame(page, { type, index: 0, count: 1, bytes: encodeBinary(raw.slice()) });
    if (this.slow) this.slow.push(send);
    else send();
  }
}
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
        text(JSON.stringify({ board: 'chat', revision: 0, last: 0, known: true })),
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
