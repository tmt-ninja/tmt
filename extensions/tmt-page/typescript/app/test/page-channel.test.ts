import { encodeBinary, text as bytes, textMerge } from '@tmt/colab-client';
import { describe, expect, it, vi } from 'vite-plus/test';
import type { BlockOp } from '../src/block-model.js';
import { BlockTextSync, type Shown } from '../src/block-text-sync.js';
import {
  applyChange,
  rebase,
  typedChange,
  type AppliedChange,
  type AppliedOp,
  type PageContent,
  type PageOp,
} from '../src/page-change.js';
import { PageChannel, type PageLine } from '../src/page-channel.js';
import { SaveNotApplied, SaveRefused } from '../src/save.js';

const ID = '10000000-0000-4000-8000-000000000001';
const OTHER = '10000000-0000-4000-8000-000000000002';
const NEW = '10000000-0000-4000-8000-000000000003';
const paragraph = (s: string, pos: string) => ({
  type: 'paragraph' as const,
  parent: 'root',
  pos,
  props: {},
  text: { s, marks: [] },
});
const content = (text: string): PageContent => ({
  html: '',
  meta: { title: 'Page', pageType: 'blocks' },
  blocks: { [ID]: paragraph(text, 'V'), [OTHER]: paragraph('other', 'W') } as never,
});

const insert = (id: string) =>
  ({ op: 'insert', id, type: 'paragraph', parent: 'root', after: ID, text: 'pasted' }) as BlockOp;

const bold = (id: string, from: number, to: number) =>
  ({ op: 'text', id, format: { from, to, mark: 'bold', value: true } }) as BlockOp;

/** The order that the serve's page owner keeps, with the same rules. */
class Owner {
  page: PageContent;
  revision = 1;
  log: AppliedChange[] = [];
  writers = new Map<string, number>();
  tabs = new Set<Tab>();
  refuse = false;
  constructor(text: string) {
    this.page = content(text);
  }
  join(tab: Tab, frame: Record<string, unknown>) {
    const { writer, fresh, from } = frame as { writer: string; fresh: boolean; from: string };
    const known = this.writers.has(writer) || fresh;
    if (known && !this.writers.has(writer)) this.writers.set(writer, 0);
    const missed = this.log.filter(({ revision }) => revision > Number(from));
    const whole = from === '0' || missed.length !== this.revision - Number(from);
    this.tabs.add(tab);
    tab.writer = writer;
    tab.hear('page-joined', {
      stored: true,
      revision: this.revision,
      last: this.writers.get(writer) ?? 0,
      known,
      ...(whole ? { page: this.page } : { missed }),
    });
  }
  change(
    tab: Tab,
    { number, base, ops }: { number: number; base: number; ops: readonly PageOp[] },
  ) {
    expect(number).toBe(this.writers.get(tab.writer)! + 1);
    if (this.refuse)
      return tab.hear('page-refused', { number: String(number), code: 'COLAB_CAPACITY' }, true);
    for (const theirs of this.log.filter(({ revision }) => revision > base))
      for (const op of theirs.ops) ({ ops } = rebase(ops, op, tab.writer < (theirs.writer ?? '')));
    let page = this.page;
    const made: AppliedOp[] = [];
    const make = (op: AppliedOp) => {
      made.push(op);
      page = applyChange(page, { revision: 0, ops: [op] });
    };
    for (const op of ops) {
      if (op.format) make({ id: op.id!, format: op.format });
      else if (op.text) {
        if (op.text.length) make({ id: op.id!, text: op.text });
      } else
        for (const one of (op.edit!.body as { ops: BlockOp[] }).ops) {
          if (one.op === 'insert') {
            expect(page.blocks[one.id]).toBeUndefined();
            make({ id: one.id, put: paragraph(one.text!, 'X') });
          } else if (one.op === 'text' && 'format' in one) make({ id: one.id, format: one.format });
          else if (one.op === 'text' && 'set' in one) {
            const now = page.blocks[one.id]!.text!.s;
            const { text } = textMerge.merge(one.base!, now, one.set, 'both');
            make({
              id: one.id,
              put: { ...page.blocks[one.id], text: { s: text, marks: [] } },
              moves: { '': typedChange(now, text) },
            });
          } else throw new Error(`The model has no ${one.op}`);
        }
    }
    const applied = { revision: ++this.revision, writer: tab.writer, number, ops: made };
    this.writers.set(tab.writer, number);
    this.log.push(applied);
    this.page = applyChange(this.page, applied);
    for (const one of this.tabs) one.hear('page-changed', applied);
  }
}

/** A tab as the page has it: the channel, one focused text, its sends in turn, and an editor that
 * draws a little later than it is told. Both directions of its connection have a delay. */
class Tab {
  writer = '';
  channel = new PageChannel().hold();
  line?: PageLine;
  up: Record<string, unknown>[] = [];
  down: Record<string, unknown>[] = [];
  connected = false;
  writable = true;
  sync?: BlockTextSync;
  drawn = '';
  caret = 0;
  late = false;
  queue: Promise<unknown> = Promise.resolve();
  /** The next change of this tab is refused. */
  refuse = false;
  views = 0;
  constructor(readonly owner: Owner) {}
  connect() {
    this.connected = true;
    this.line = {
      send: (type, fields) => this.up.push(JSON.parse(JSON.stringify({ type, ...fields }))),
      shown: () => {
        this.views++;
        const sync = this.sync;
        if (sync) this.show(sync.remote(this.channel.text(ID)!, this.caret));
      },
      busy: () => false,
      writable: () => this.writable,
      lost: () => {
        throw new Error('A change had no answer');
      },
    };
    this.channel.connect(this.line);
  }
  /** The page is opened again: the new one joins before the old one closes. */
  reopen() {
    const before = this.line;
    this.owner.tabs.delete(this);
    this.up = [];
    this.down = [];
    this.channel.hold();
    this.connect();
    this.channel.disconnect(before);
    this.channel.close();
  }
  drop() {
    this.connected = false;
    this.owner.tabs.delete(this);
    this.up = [];
    this.down = [];
    this.channel.disconnect();
  }
  hear(type: string, value: object, plain = false) {
    const head = { version: 1, type, space: 's', page: 'p', epoch: 'e' };
    if (plain) return this.down.push({ ...head, ...value });
    const raw = bytes(JSON.stringify(value));
    const size = 32 * 1024;
    const count = Math.ceil(raw.length / size);
    for (let index = 0; index < count; index++)
      this.down.push({
        ...head,
        index,
        count,
        bytes: encodeBinary(raw.subarray(index * size, (index + 1) * size)),
      });
  }
  focus() {
    const text = this.channel.text(ID)!;
    this.sync = new BlockTextSync(ID, text, undefined, this.channel);
    this.drawn = text;
    this.caret = [...text].length;
    this.late = false;
  }
  show(shown: Shown) {
    this.caret = shown.caret;
    this.late = true;
  }
  /** The editor draws the last it was told, as `BlockTextEditor` does. */
  draw() {
    if (!this.late) return;
    this.late = false;
    const { text, caret } = this.sync!.draw(this.caret)!;
    this.drawn = text;
    this.caret = caret;
  }
  type(at: number, gone: number, put: string) {
    const from = [...this.drawn];
    this.drawn = [...from.slice(0, at), put, ...from.slice(at + gone)].join('');
    this.sync!.typed(this.drawn);
    this.caret = at + [...put].length;
  }
  send(ops: readonly BlockOp[], sync?: BlockTextSync) {
    const sent = this.queue.then(() => {
      if (this.refuse) {
        this.refuse = false;
        throw new SaveRefused('REFUSED', '');
      }
      return this.channel.change(ops.map(BlockTextSync.turn));
    });
    const settled = sent.then(
      () => true,
      (error: unknown) => {
        if (!(error instanceof SaveNotApplied || error instanceof SaveRefused)) throw error;
        return false;
      },
    );
    this.queue = settled;
    void settled.then((applied) => {
      const shown = sync?.settled(applied, this.caret);
      if (shown && this.sync === sync) this.show(shown);
    });
    return settled;
  }
  flush() {
    const op = this.sync?.flush();
    if (op) void this.send([op], this.sync);
  }
  step(up: boolean) {
    const frame = (up ? this.up : this.down).shift();
    if (!frame) return false;
    if (!up) this.channel.receive(frame);
    else if (frame.type === 'page-join') this.owner.join(this, frame);
    else this.owner.change(this, frame.change as never);
    return true;
  }
}
const turn = () => new Promise<void>((resolve) => setImmediate(resolve));

async function settle(tabs: Tab[]) {
  for (let quiet = 0; quiet < 2;) {
    let moved = false;
    for (const tab of tabs) {
      if (!tab.connected) tab.connect();
      while (tab.step(true) || tab.step(false)) moved = true;
      await turn();
      if (tab.sync) tab.draw();
      tab.flush();
      await turn();
      if (tab.up.length || tab.down.length) moved = true;
    }
    quiet = moved ? 0 : quiet + 1;
  }
}

async function open(owner: Owner, count: number) {
  const tabs = Array.from({ length: count }, () => new Tab(owner));
  await settle(tabs);
  for (const tab of tabs) tab.focus();
  return tabs;
}

describe('a page of the page store in a tab', () => {
  it('shows a change at once where it was typed, and everywhere once it is ordered', async () => {
    const owner = new Owner('one two');
    const [a, b] = await open(owner, 2);
    a!.type(3, 0, '!');
    b!.type(7, 0, '?');
    a!.flush();
    b!.flush();
    await turn();
    await settle([a!, b!]);
    expect(owner.page.blocks[ID]!.text!.s).toBe('one! two?');
    for (const tab of [a!, b!]) {
      expect(tab.drawn).toBe('one! two?');
      expect(tab.channel.page).toEqual(owner.page);
    }
    // Typing goes out as the letters alone.
    expect(owner.log.map(({ ops }) => ops)).toEqual([
      [{ id: ID, text: [{ k: 3 }, { i: '!' }] }],
      [{ id: ID, text: [{ k: 8 }, { i: '?' }] }],
    ]);
  });

  it('keeps a typed letter once when the answer to it is lost', async () => {
    const owner = new Owner('one');
    const [a] = await open(owner, 1);
    a!.type(3, 0, '!');
    a!.flush();
    await turn();
    expect(a!.step(true)).toBe(true);
    a!.drop();
    a!.type(4, 0, '?');
    await settle([a!]);
    expect([owner.page.blocks[ID]!.text!.s, a!.drawn]).toEqual(['one!?', 'one!?']);
  });

  it('asks again whether a change may go when its connection was cut before it arrived', async () => {
    const owner = new Owner('one');
    const [a, b] = await open(owner, 2);
    // As a topic on its own asks it: may this change go to the page as it is now?
    const guard = vi.fn((blocks: Record<string, unknown>) => {
      if (NEW in blocks) throw new SaveRefused('LEFT', '');
    });
    const text = (set: string): BlockOp => ({ op: 'text', id: OTHER, set, base: 'old' });
    const lost = a!.channel.change([text('mine')], guard);
    const refused = expect(lost).rejects.toMatchObject({ code: 'LEFT' });
    const later = a!.channel.change([bold(ID, 0, 1)]);
    a!.drop();
    void b!.send([insert(NEW)]);
    await settle([b!]);
    const before = owner.page.blocks[OTHER];
    await settle([a!, b!]);
    await refused;
    await later;
    expect(guard).toHaveBeenCalledTimes(2);
    expect(owner.page.blocks[OTHER]).toEqual(before);
    expect(owner.page.blocks[ID]!.text!.marks).toHaveLength(1);
    // One that arrived is not asked about again.
    const asked = vi.fn();
    const arrived = a!.channel.change([bold(ID, 1, 2)], asked);
    expect(a!.step(true)).toBe(true);
    a!.drop();
    await settle([a!, b!]);
    await arrived;
    expect(asked).toHaveBeenCalledOnce();
  });

  it('keeps what was typed when the serve forgot the tab', async () => {
    const owner = new Owner('one');
    const [a, b] = await open(owner, 2);
    a!.type(3, 0, '!');
    a!.flush();
    await turn();
    a!.step(true);
    a!.drop();
    a!.type(4, 0, '?');
    b!.type(0, 0, '>');
    b!.flush();
    await turn();
    b!.step(true);
    owner.writers.delete(a!.writer);
    await settle([a!, b!]);
    expect([owner.page.blocks[ID]!.text!.s, a!.drawn]).toEqual(['>one!?', '>one!?']);
  });

  it.each([false, true])(
    'keeps a departed editor’s text on a whole-page join (stored: %s)',
    async (stored) => {
      const owner = new Owner('one');
      const [a, b] = await open(owner, 2);
      a!.type(3, 0, '!');
      a!.flush();
      await turn();
      expect(a!.up).toHaveLength(1);
      if (stored) expect(a!.step(true)).toBe(true);
      a!.sync!.left = true;
      a!.sync = undefined;
      const next = new BlockTextSync(OTHER, 'other', undefined, a!.channel);
      expect(next.ordered).toBe(true);
      a!.drop();
      b!.type(0, 0, '>');
      b!.flush();
      await settle([b!]);
      owner.log = [];
      a!.connect();
      a!.step(true);
      a!.step(false);
      expect(a!.up).toHaveLength(stored ? 0 : 1);
      await settle([a!, b!]);
      expect(await a!.queue).toBe(true);
      expect(owner.page.blocks[ID]!.text!.s).toBe('>one!');
    },
  );

  it('sends a paste again when the page came whole after a dropped connection', async () => {
    for (const reached of [false, true]) {
      const owner = new Owner('one');
      const [a, b] = await open(owner, 2);
      a!.type(3, 0, '!');
      const typed = a!.sync!.flush()!;
      const pasted = a!.send([typed, insert(NEW)], a!.sync);
      const next = a!.send([{ op: 'delete', id: OTHER } as BlockOp]);
      await turn();
      if (reached) a!.step(true);
      a!.drop();
      b!.type(0, 0, '>');
      b!.flush();
      await turn();
      b!.step(true);
      owner.log = [];
      a!.connect();
      a!.step(true);
      a!.step(false);
      expect(a!.up).toHaveLength(reached ? 0 : 1);
      a!.writable = false;
      await settle([a!, b!]);
      expect(await pasted).toBe(true);
      expect(await next).toBe(false);
      expect(owner.page.blocks[NEW]!.text!.s).toBe('pasted');
      expect([owner.page.blocks[ID]!.text!.s, a!.drawn]).toEqual(['>one!', '>one!']);
    }
  });

  it('keeps refused typing in the editor, and the next change goes out', async () => {
    const owner = new Owner('one');
    const [a] = await open(owner, 1);
    owner.refuse = true;
    a!.type(3, 0, '!');
    a!.flush();
    await turn();
    a!.step(true);
    a!.step(false);
    await turn();
    expect([owner.page.blocks[ID]!.text!.s, a!.sync!.text, a!.sync!.pending]).toEqual([
      'one',
      'one!',
      true,
    ]);
    owner.refuse = false;
    await settle([a!]);
    expect(owner.page.blocks[ID]!.text!.s).toBe('one!');
  });

  it('says when a tab has joined, or that it cannot any more', async () => {
    const [a] = await open(new Owner('one'), 1);
    await a!.channel.joined();
    for (const ends of [
      () => {
        while (a!.step(true) || a!.step(false));
      },
      () => a!.drop(),
    ]) {
      a!.drop();
      a!.connect();
      let there = false;
      const joined = a!.channel.joined().then(() => (there = true));
      await turn();
      expect(there).toBe(false);
      ends();
      await joined;
    }
  });

  it('keeps what was typed while away in the editor when the page was archived', async () => {
    const owner = new Owner('one');
    const [a] = await open(owner, 1);
    a!.type(3, 0, '!');
    a!.flush();
    await turn();
    a!.drop();
    a!.writable = false;
    a!.connect();
    const online = a!.channel.online();
    while (a!.step(true) || a!.step(false));
    await online;
    await turn();
    expect(owner.log).toEqual([]);
    expect([a!.sync!.text, a!.sync!.pending, a!.sync!.sending]).toEqual(['one!', true, false]);
    a!.drop();
    a!.writable = true;
    await settle([a!]);
    expect(owner.page.blocks[ID]!.text!.s).toBe('one!');
  });

  it('never takes a signed block that the page does not have yet for a deleted one', async () => {
    const [a] = await open(new Owner('one'), 1);
    const blocks = { ...content('one').blocks, [NEW]: paragraph('new', 'X') } as never;
    expect(a!.channel.over({ source: '', title: 'Page', blocks })!.blocks).not.toHaveProperty(NEW);
  });

  it('still knows a block that left', async () => {
    const owner = new Owner('one');
    const [a] = await open(owner, 1);
    owner.log.push({ revision: ++owner.revision, ops: [{ id: OTHER, gone: true }] });
    owner.page = applyChange(owner.page, owner.log.at(-1)!);
    a!.hear('page-changed', owner.log.at(-1)!);
    a!.step(false);
    const signed = { source: '', title: 'Page', blocks: content('').blocks as never };
    const { blocks } = a!.channel.over(signed)!;
    expect(blocks![OTHER]!.deleted).toBeGreaterThan(0);
    expect(a!.channel.page!.blocks[OTHER]).toBeUndefined();
  });

  it('asks for what left the page, while a serve answers that', async () => {
    const owner = new Owner('some text');
    const [tab] = await open(owner, 1);
    // This serve did not offer it.
    expect(tab!.channel.earlier).toBeUndefined();
    tab!.drop();
    tab!.connected = true;
    tab!.connect();
    const join = tab!.up.shift()!;
    tab!.writer = join.writer as string;
    tab!.hear('page-joined', {
      stored: true,
      revision: owner.revision,
      last: 0,
      known: true,
      missed: [],
      earlier: true,
    });
    while (tab!.step(false));
    const { earlier } = tab!.channel;
    const texts = earlier!.texts(ID);
    const removed = earlier!.removed();
    expect(tab!.up.splice(0)).toEqual([
      { type: 'page-earlier', number: '1', block: ID },
      { type: 'page-earlier', number: '2', block: '' },
    ]);
    const gone = {
      id: OTHER,
      at: 5,
      who: { name: 'Ann' },
      block: paragraph('gone', 'W'),
      under: 0,
    };
    const was = { revision: 3, at: 4, text: { s: 'was', marks: [] } };
    tab!.hear('page-earlier', { number: '2', removed: [gone] });
    tab!.hear('page-earlier', { number: '1', texts: [was] });
    while (tab!.step(false));
    expect(await removed).toEqual([gone]);
    expect(await texts).toEqual([was]);
    // Nobody waits for an answer that cannot come any more.
    const late = earlier!.removed();
    tab!.drop();
    await expect(late).rejects.toThrow('ended');
    await expect(earlier!.texts(ID)).rejects.toThrow('ended');
    expect(tab!.channel.earlier).toBeUndefined();
  });

  it('keeps the name of the tab when the page is opened again, and closes with the last', async () => {
    const owner = new Owner('text');
    const [tab] = await open(owner, 1);
    const { writer } = tab!;
    tab!.type(4, 0, '!');
    tab!.flush();
    await turn();
    // The serve takes the change, and its answer does not come any more.
    tab!.step(true);
    tab!.reopen();
    await settle([tab!]);
    expect(tab!.writer).toBe(writer);
    expect(owner.page.blocks[ID]!.text!.s).toBe('text!');
    expect([tab!.drawn, tab!.sync!.pending]).toEqual(['text!', false]);
    tab!.channel.close();
    await expect(tab!.channel.change([])).rejects.toThrow();
  });

  it('sends a text whole that the editor left, and what was typed after the op on its way', async () => {
    const owner = new Owner('text');
    const [tab, other] = await open(owner, 2);
    const left = tab!.sync!;
    tab!.type(4, 0, '!');
    tab!.flush();
    tab!.type(5, 0, '?');
    left.left = true;
    tab!.sync = undefined;
    expect(left.rest).toMatchObject({ set: 'text!?', base: 'text!' });
    // Another block is open now, and somebody types in this one.
    const next = new BlockTextSync(OTHER, 'other', undefined, tab!.channel);
    other!.type(0, 0, 'A ');
    other!.flush();
    await settle([other!, tab!]);
    expect(left.ordered).toBe(false);
    expect(next.ordered).toBe(true);
    left.settled(true, 0);
    void tab!.send([left.flush()!]);
    expect(next.ordered).toBe(true);
    await settle([other!, tab!]);
    expect(owner.page.blocks[ID]!.text!.s).toBe('A text!?');
  });

  it('keeps the marks of a paste that goes out again to a page that came whole', async () => {
    const owner = new Owner('Hello world');
    const [mine, other] = await open(owner, 2);
    // A paste into a paragraph and a new one after it, each with a bold word, and then typing in
    // the new one.
    const ops = [
      { op: 'text', id: ID, set: 'Hello big world', base: 'Hello world', overlap: 'both' },
      bold(ID, 6, 9),
      insert(NEW),
      bold(NEW, 0, 4),
    ] as BlockOp[];
    const pasted = mine!.channel.change(ops);
    const after = mine!.channel.change([bold(NEW, 4, 6)]);
    mine!.drop();
    other!.type(0, 0, 'Oh! ');
    other!.flush();
    await settle([other!]);
    owner.log = [];
    mine!.connect();
    await settle([mine!, other!]);
    await Promise.all([pasted, after]);
    expect(owner.page.blocks[ID]!.text).toMatchObject({
      s: 'Oh! Hello big world',
      marks: [{ from: 10, to: 13, mark: 'bold' }],
    });
    expect(owner.page.blocks[NEW]!.text!.marks).toMatchObject([{ from: 0, to: 6 }]);
  });

  it('moves the half after Enter once while somebody types in it (#9260)', async () => {
    for (const late of ['on its way', 'before the change is made'] as const) {
      const owner = new Owner('head|TAIL');
      const [mine, other] = await open(owner, 2);
      const ops: BlockOp[] = [
        { op: 'text', id: ID, set: 'head|', base: 'head|TAIL', overlap: 'both' },
        { ...insert(NEW), text: 'TAIL' } as BlockOp,
      ];
      other!.type(7, 0, 'x');
      other!.flush();
      await turn();
      // The other letter is stored first. This tab hears of it after Enter, or just before.
      if (late === 'on its way') void mine!.send(ops);
      other!.step(true);
      if (late !== 'on its way') {
        while (mine!.step(false));
        void mine!.send(ops);
      }
      await settle([mine!, other!]);
      expect(owner.page.blocks[ID]!.text!.s, late).toBe('head|x');
      expect(owner.page.blocks[NEW]!.text!.s, late).toBe('TAIL');
      for (const tab of [mine!, other!]) expect(tab.channel.page, late).toEqual(owner.page);
    }
  });

  it.each(['typed', 'replaced', 'both'] as const)(
    'moves Enter over one change that changes the text twice (%s, #9260)',
    async (how) => {
      const owner = new Owner('head|TAIL');
      const [mine] = await open(owner, 1);
      // Somebody else's one change: "x" after the T, then "yy" before all.
      const texts = ['head|TAIL', 'head|TxAIL', 'yyhead|TxAIL'];
      let page = owner.page;
      const ops = texts.slice(1).map((to, at): AppliedOp => {
        const move = typedChange(texts[at]!, to);
        const replaced = how === 'replaced' || (how === 'both' && at === 0);
        const op: AppliedOp = replaced
          ? {
              id: ID,
              put: { ...page.blocks[ID], text: { s: to, marks: [] } },
              moves: { '': move },
            }
          : { id: ID, text: move };
        page = applyChange(page, { revision: 0, ops: [op] });
        return op;
      });
      const change = { revision: ++owner.revision, writer: 'another', number: 1, ops };
      owner.page = page;
      owner.log.push(change);
      mine!.hear('page-changed', change);
      while (mine!.step(false));
      expect(mine!.channel.text(ID)).toBe('yyhead|TxAIL');
      // Enter was pressed on the text before it.
      void mine!.send([
        { op: 'text', id: ID, set: 'head|', base: 'head|TAIL', overlap: 'both' },
        { ...insert(NEW), text: 'TAIL' } as BlockOp,
      ]);
      await settle([mine!]);
      expect(owner.page.blocks[ID]!.text!.s).toBe('yyhead|x');
      expect(owner.page.blocks[NEW]!.text!.s).toBe('TAIL');
      expect(mine!.channel.page).toEqual(owner.page);
    },
  );

  it('merges a text whose block left and came back since (#9260)', async () => {
    const owner = new Owner('head|TAIL');
    const [mine] = await open(owner, 1);
    mine!.sync = undefined;
    const block = owner.page.blocks[ID]!;
    const back = { ...block, text: { s: 'new words', marks: [] } };
    for (const op of [
      { id: ID, text: typedChange('head|TAIL', 'head|TAILx') },
      { id: ID, gone: true },
      { id: ID, put: back },
    ] as AppliedOp[]) {
      const change = { revision: ++owner.revision, writer: 'another', ops: [op] };
      owner.page = applyChange(owner.page, change);
      owner.log.push(change);
      mine!.hear('page-changed', change);
    }
    while (mine!.step(false));
    void mine!.send([
      { op: 'text', id: ID, set: 'head|', base: 'head|TAIL', overlap: 'both' },
      { ...insert(NEW), text: 'TAIL' } as BlockOp,
    ]);
    await turn();
    // It goes out with the text it was made from, for the serve to merge.
    expect(JSON.stringify(mine!.up)).toContain('"base":"head|TAIL"');
  });

  it('never loses or repeats a letter, whatever the order of events', async () => {
    let seed = 11;
    const next = (below: number) => {
      seed = (seed * 1103515245 + 12345) % 2147483648;
      return Math.floor((seed / 2147483648) * below);
    };
    const runs = Number(process.env.TMT_COLAB_RANDOM_RUNS ?? 60);
    for (let run = 0; run < runs; run++) {
      const owner = new Owner('some text');
      const tabs = await open(owner, 2 + next(2));
      let letter = 0x4e00;
      const typed: string[] = [];
      const pasted: string[] = [];
      const split: string[] = [];
      for (let step = 0; step < 120; step++) {
        const tab = tabs[next(tabs.length)]!;
        const what = next(22);
        if (what > 19) {
          // Enter in one tab: the text after the caret moves to a new block. The tab edits the first again
          // once that is answered, as a click there does.
          const sync = tab.sync;
          if (tab !== tabs[0] || !sync || sync.sending || sync.pending || !tab.channel.idle)
            continue;
          const [id, from, at] = [crypto.randomUUID(), [...sync.text], next(12)];
          const { base } = sync;
          tab.sync = undefined;
          void tab
            .send([
              { op: 'text', id: ID, set: from.slice(0, at).join(''), base, overlap: 'both' },
              { ...insert(id), text: from.slice(at).join('') } as BlockOp,
            ])
            .then((stored) => {
              if (stored) split.push(id);
              tab.focus();
            });
        } else if (!tab.sync && what < 12) continue;
        else if (what < 8) {
          const put = String.fromCodePoint(letter++);
          typed.push(put);
          tab.type(next([...tab.drawn].length + 1), 0, put);
        } else if (what < 10) tab.flush();
        else if (what === 10) {
          // A split, a paste or an undo: the page's own code changes the text, in a batch that
          // does not go out as typing.
          const sync = tab.sync!;
          const put = String.fromCodePoint(letter++);
          typed.push(put);
          const from = [...sync.text];
          const at = next(from.length + 1);
          // What is typed and not sent yet goes first.
          tab.flush();
          sync.put([...from.slice(0, at), put, ...from.slice(at)].join(''));
          tab.show({ text: sync.text, caret: at + 1, dropped: false, from: '' });
          const ops = [sync.flush()!];
          const id = next(2) ? crypto.randomUUID() : undefined;
          if (id) ops.push(insert(id), bold(id, 0, 4));
          void tab.send(ops, sync).then((stored) => {
            if (id && stored) pasted.push(id);
          });
        } else if (what < 12) tab.draw();
        else if (what < 18) tab.step(next(2) === 0);
        else if (what === 18 && next(4) === 0) {
          // The serve restarts, and every connection ends. Half the time the tabs were away so long
          // that it no longer has the changes they missed: they get the page whole (#8592).
          for (const one of tabs) if (one.connected) one.drop();
          if (next(2)) owner.log = [];
        } else if (what === 18 && next(2)) tab.refuse = true;
        else if (what === 18 && tab.connected) tab[next(2) ? 'drop' : 'reopen']();
        else if (!tab.connected) tab.connect();
        if (next(3) === 0) await turn();
      }
      await settle(tabs);
      const text = owner.page.blocks[ID]!.text!.s;
      const all = text + split.map((id) => owner.page.blocks[id]!.text!.s).join('');
      const context = `run ${run}`;
      expect(Object.keys(owner.page.blocks).sort(), context).toEqual(
        [ID, OTHER, ...pasted, ...split].sort(),
      );
      for (const id of pasted)
        expect(owner.page.blocks[id]!.text!.marks, context).toMatchObject([{ from: 0, to: 4 }]);
      for (const tab of tabs) {
        expect([tab.drawn, tab.sync!.text, tab.channel.text(ID)], context).toEqual([
          text,
          text,
          text,
        ]);
        expect(tab.channel.page, context).toEqual(owner.page);
      }
      const letters = (list: string) => [...list].sort().join('');
      expect(letters(all), context).toBe(letters(`some text${typed.join('')}`));
    }
  });
});
