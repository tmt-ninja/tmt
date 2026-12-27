import {
  binary,
  concat,
  decodeText,
  encodeBinary,
  exactKeys,
  requireValue,
  text as bytesOf,
} from '@tmt/colab-client';
import type { BlockOp } from './block-model.js';
import { BLOCK_DOCUMENT_BYTES } from './block-page-size.js';
import { type BlockEntry, type RichText } from './blocks.js';
import {
  admitPage,
  applyChange,
  applyText,
  over,
  projectionOf,
  rebase,
  type AppliedChange,
  type AppliedOp,
  typedChange,
  type Delta,
  type PageContent,
  type PageOp,
} from './page-change.js';
import type { Projection } from './fold-protocol.js';
import { BLOCK_BATCH_OPS, SaveNotApplied, SaveRefused } from './save.js';
import { text as strings } from './strings.js';
import type { BlocksGuard, PageView } from './transport.js';

/**
 * A page of the page store in this tab (#8101): its content, then every change in the order its
 * owner made them, this tab's included. See "The page store" in colab-v1.md. It lives as long as
 * the page is open, across connections: the change on its way goes out again on the next one, and
 * its number keeps it from counting twice.
 */

/** What the text being edited hears about itself. The page already has the change. */
export interface TextWatcher {
  /** Someone changed it, this tab too if it was not typed here. `first` says that this tab's
   * letters come first at one place. */
  moved(change: Delta, first: boolean): void;
  /** The page came whole. */
  replaced(): void;
  /** The typed change behind this operation, if that is the one on its way. */
  sending(op: BlockOp): TypedChange | undefined;
  /** A typed change is on the page. */
  stored(typed: TypedChange): void;
  /** A typed change did not reach the page. */
  dropped(typed: TypedChange): void;
}

/** The text of the page's blocks, exactly as ordered, for the one that is being edited. */
export interface OrderedTexts {
  text(id: string): string | undefined;
  /** One text is edited at a time: this ends the watch before it. */
  watch(id: string, watcher: TextWatcher): void;
  watches(watcher: TextWatcher): boolean;
}

/** Who took something away, as the serve shows it. */
export interface Who {
  readonly name: string;
  readonly agent?: boolean;
}
/** A text that a block had until `at`, when `who` changed it. */
export interface EarlierText {
  readonly revision: number;
  readonly at: number;
  readonly who?: Who;
  readonly text: RichText;
}
/** A deleted block that can come back, with the `under` blocks under it. */
export interface RemovedBlock {
  readonly id: string;
  readonly at: number;
  readonly who?: Who;
  readonly block: BlockEntry;
  readonly under: number;
}
/** What left the page and can still come back, for a tab that may edit it. */
export interface EarlierContent {
  texts(block: string): Promise<readonly EarlierText[]>;
  removed(): Promise<readonly RemovedBlock[]>;
}

/** What was typed into a text, exactly. */
export interface TypedChange {
  readonly change: Delta;
  readonly watcher: TextWatcher;
  /** What changed the text after it was typed and before it went out. */
  readonly since: { readonly change: Delta; readonly first: boolean }[];
  /** Its place in the text is no longer known. */
  lost?: boolean;
}
/** The typed change behind a text operation. Such an operation goes out as that change, and as the
 * whole text where the page is not in the page store. */
export const typedChanges = new WeakMap<BlockOp, TypedChange>();

/** A text as its sender has it, with what it was made from: the serve merges it. */
const wholeText = (id: string, base: string, set: string): PageOp => ({
  edit: {
    kind: 'blocks',
    action: 'block.batch',
    body: { ops: [{ op: 'text', id, set, base, overlap: 'both' }] },
  },
});

/** The operations as a change carries them: at most 256 parts, each one operation or a batch of at
 * most 256. A mark goes alone, so that it moves with what others type meanwhile, unless they are too
 * many for that. On a block that the change itself makes nobody else types: its marks go with it. */
function parts(
  ops: readonly BlockOp[],
  typed: (op: BlockOp) => boolean,
  marks = true,
): BlockOp[][] {
  const own = new Set<string>();
  const list: BlockOp[][] = [];
  let batch: BlockOp[] | undefined;
  for (const op of ops) {
    if (op.op === 'insert' || op.op === 'restore') own.add(op.id);
    if (typed(op) || (marks && op.op === 'text' && 'format' in op && !own.has(op.id))) {
      batch = undefined;
      list.push([op]);
    } else if (batch && batch.length < BLOCK_BATCH_OPS) batch.push(op);
    else list.push((batch = [op]));
  }
  return marks && list.length > BLOCK_BATCH_OPS ? parts(ops, typed, false) : list;
}

interface Waiting {
  /** The operations, always moved to the page's revision here. */
  ops: readonly PageOp[];
  number?: number;
  readonly typed: readonly TypedChange[];
  readonly guard?: BlocksGuard;
  resolve(): void;
  reject(error: Error): void;
}

/** The connection that the page is on. */
export interface PageLine {
  send(type: string, fields: Record<string, unknown>): void;
  /** The page's content moved. */
  shown(): void;
  /** So much waits to leave this device that the next part has to wait too. */
  busy(): boolean;
  /** Whether this tab may change the page now; not an archived one. */
  writable(): boolean;
  /** The answer to a change did not come: this connection ends, and the next one tells. */
  lost(): void;
}

/** So many changes of texts are kept, to find what a new text was made from. */
const TEXTS_KEPT = 64;
/** A change takes 256 parts. One with more texts than this goes out as a batch of whole ones. */
const EXACT_TEXTS = 32;

/** How long the answer to a change may take, as for a save. A change in parts starts it again with
 * each of them. */
const ANSWER_MS = 30_000;

/** A change up to this size goes out whole: one frame holds 64 KiB, with what names the change. */
export const WHOLE_CHANGE_BYTES = 63 * 1024;
/** What a change takes besides its operations, with room to spare. */
const CHANGE_ENVELOPE_BYTES = 256;
/** The serve takes parts of exactly this size, and a smaller last one. */
const PART_BYTES = 32 * 1024;
/** The serve takes so many operations in one change, as in one batch of an agent. */
const CHANGE_OPS = 8192;

/** A change that cannot go out: its size, and what one change may take. `page` says that the page
 * is what has no room, and `most` is then what is left of it; `store` that the page would take more
 * in the page store. */
export interface TooLarge {
  /** Both are numbers of blocks and formats, not of bytes. */
  readonly count?: true;
  readonly size: number;
  readonly most: number;
  readonly page?: true;
  readonly store?: true;
}

/** The share service could store nothing: its disk is full or read-only (#8980). What was refused
 * is right, so it stays here and goes out again. */
export const DISK_FULL = 'SHARE_DISK';
export const DISK_RETRY_MS = 5_000;
/** Whoever shares the page takes it back, so nothing on it changes any more. */
export const FROZEN = 'SHARE_FROZEN';

/** A tab offers this to the serve if it can join a page of the page store. */
export const PAGE_STORE_PROTOCOL = 'colab-page-store-v1';

/** A message that comes in parts, one after the other. */
export class MessageParts {
  #parts: { kind: string; list: Uint8Array[]; count: number } | undefined;
  /** The message, once its last part is here. */
  add(frame: Record<string, unknown>): unknown {
    const kind = frame.type as string;
    const count = frame.count as number;
    const parts = (this.#parts ??= { kind, list: [], count });
    requireValue(
      parts.kind === kind &&
        Number.isSafeInteger(count) &&
        count > 0 &&
        count <= 1024 &&
        parts.count === count &&
        frame.index === parts.list.length,
    );
    parts.list.push(binary(frame.bytes, 32 * 1024));
    if (parts.list.length < count) return undefined;
    this.#parts = undefined;
    return JSON.parse(decodeText(concat(...parts.list)));
  }
}

export class PageChannel implements OrderedTexts {
  /** A writer is one tab. The serve ties the name to this device. */
  #writer = crypto.randomUUID();
  #fresh = true;
  #number = 0;
  #revision = 0;
  /** The local order of the page content this tab received (`PageView.seq`), over every binding
   * the page is opened with. It is never sent anywhere. */
  order = 0;
  #page?: PageContent;
  #sent?: Waiting;
  #queue: Waiting[] = [];
  #line?: PageLine;
  #joining?: PageLine;
  #parts = new MessageParts();
  #watched?: { id: string; watcher: TextWatcher };
  #holders = 0;
  #closed = false;
  #answer?: ReturnType<typeof setTimeout>;
  /** The serve no longer knew this tab, so it cannot tell which of the changes were its own. */
  #forgotten = false;

  /** The change on its way was refused for a full disk, and waits to go out again. */
  full = false;
  /** What was refused for this stays here, unsent, until the link ends. */
  frozen = false;
  /** The most that a change may take in parts. A serve from before this does not say it, and takes
   * a change only whole. */
  #parted = 0;

  /** A link reader gets the page and sends nothing. */
  constructor(readonly reader = false) {}

  /** A serve told whether the page is in the page store. Until then nobody knows what one change of
   * it can take, and a change waits for that answer (`joined`). */
  told = false;

  /** The page, or nothing while its content comes from the signed updates. */
  get page(): PageContent | undefined {
    return this.#page;
  }

  #over?: { page: PageContent; signed: Projection['blocks']; view: Partial<PageView> };
  /** The blocks that left while this tab looked on. */
  #gone: Record<string, BlockEntry> = {};
  /** The latest changes of blocks' texts, each with the text before it. */
  #texts: { id: string; from: string; change: Delta; own: boolean; first: boolean }[] = [];
  #known?: { page: PageContent; blocks: Record<string, BlockEntry> };
  /** The page's blocks and those that left: they are not on the page, but undo and what was said
   * about them still need to know them. */
  get blocks(): Record<string, BlockEntry> {
    const page = this.#page!;
    if (this.#known?.page !== page)
      this.#known = { page, blocks: { ...this.#gone, ...page.blocks } };
    return this.#known.blocks;
  }
  /** What this page shows instead of the signed content. */
  over(signed: Projection): Partial<PageView> | undefined {
    const page = this.#page;
    if (!page) return undefined;
    if (this.#over?.page !== page || this.#over.signed !== signed.blocks) {
      const left = Object.entries(signed.blocks ?? {})
        // One that is signed and not here yet is new, not gone.
        .filter(([id, block]) => !page.blocks[id] && block.deleted !== undefined);
      const view = projectionOf({
        ...page,
        blocks: { ...Object.fromEntries(left), ...this.blocks },
      });
      this.#over = {
        page,
        signed: signed.blocks,
        view: { ...view, state: view.pageState ?? 'todo' },
      };
    }
    return this.#over.view;
  }

  /** A new connection did not join yet. What is signed is newer there than the page that this
   * tab still has: the two are shown together once both are. */
  get waits(): boolean {
    return this.#page !== undefined && this.#line === undefined;
  }
  /** Until this tab is on its page again, or its connection ended. */
  async online(): Promise<void> {
    if (this.waits) await new Promise<void>((resolve) => this.#waiters.push(resolve));
  }
  /** Until the serve told whether the page is in the page store. A change that went the signed way
   * meanwhile would be hidden by the page as it came with that answer, which is from before it. */
  async joined(): Promise<void> {
    if (this.#joining) await new Promise<void>((resolve) => this.#waiters.push(resolve));
  }
  #waiters: (() => void)[] = [];
  #online() {
    for (const resolve of this.#waiters.splice(0)) resolve();
  }

  /** A connection caught up: join the page on it, if the serve has the page store on. */
  connect(line: PageLine, on = true): void {
    this.#offline();
    if (!on) return this.#leave(line);
    line.send('page-join', {
      writer: this.reader ? '' : this.#writer,
      fresh: this.#fresh,
      from: String(this.#page && !this.#forgotten ? this.#revision : 0),
    });
    this.#joining = line;
  }
  /** The end of the connection with this line. The page can be on another one already. */
  disconnect(line = this.#line ?? this.#joining): void {
    if (line === (this.#line ?? this.#joining)) this.#offline();
    this.#online();
  }
  #offline() {
    clearTimeout(this.#answer);
    this.#line = this.#joining = this.#earlier = undefined;
    this.#parts = new MessageParts();
    for (const { reject } of this.#asked.values()) reject(new Error('Page connection ended'));
    this.#asked.clear();
  }

  #asks = 0;
  readonly #asked = new Map<
    string,
    { resolve(answer: Record<string, unknown>): void; reject(error: Error): void }
  >();
  #earlier?: EarlierContent;
  /** Nothing for a link reader, or while a serve from before this answers. */
  get earlier(): EarlierContent | undefined {
    return this.#earlier;
  }
  #ask(block: string): Promise<Record<string, unknown>> {
    return new Promise((resolve, reject) => {
      const number = String(++this.#asks);
      this.#asked.set(number, { resolve, reject });
      this.#line!.send('page-earlier', { number, block });
    });
  }
  #offerEarlier(): EarlierContent {
    const line = this.#line;
    const ask = async (block: string, key: string) => {
      if (this.#line !== line) throw new Error('Page connection ended');
      const list = (await this.#ask(block))[key];
      requireValue(Array.isArray(list));
      for (const { at, who } of list as { at: unknown; who?: Who }[])
        requireValue(
          Number.isSafeInteger(at) && (who === undefined || typeof who.name === 'string'),
        );
      return list as unknown[];
    };
    return {
      texts: async (block) => {
        const list = (await ask(block, 'texts')) as EarlierText[];
        for (const { text } of list)
          requireValue(typeof text?.s === 'string' && Array.isArray(text.marks));
        return list;
      },
      removed: async () => {
        const list = (await ask('', 'removed')) as RemovedBlock[];
        for (const { id, block } of list)
          requireValue(typeof id === 'string' && typeof block?.type === 'string');
        return list;
      },
    };
  }

  /** One of this channel's messages. */
  receive(frame: Record<string, unknown>): void {
    const envelope = ['version', 'type', 'space', 'page', 'epoch'];
    if (frame.type === 'page-refused') {
      exactKeys(frame, [...envelope, 'number', 'code', ...('message' in frame ? ['message'] : [])]);
      this.deliver(frame.type, frame);
      return;
    }
    exactKeys(frame, [...envelope, 'index', 'count', 'bytes']);
    const whole = this.#parts.add(frame);
    if (whole) this.deliver(frame.type as string, whole);
  }
  /** One message, whole. */
  deliver(type: string, whole: unknown): void {
    if (type === 'page-refused') {
      this.#refused(whole as Record<string, unknown>);
      return;
    }
    if (type === 'page-earlier') {
      const answer = whole as Record<string, unknown>;
      const asked = this.#asked.get(answer.number as string);
      requireValue(asked !== undefined);
      this.#asked.delete(answer.number as string);
      asked.resolve(answer);
      return;
    }
    if (type === 'page-joined') this.#joined(whole as Record<string, unknown>);
    else {
      this.#take(whole as AppliedChange);
      this.#line?.shown();
    }
    this.#next();
  }

  /** The page is not in the page store, or no longer: its signed updates show it. */
  #leave(line: PageLine) {
    this.told = true;
    const had = this.#page;
    this.#page = this.#watched = undefined;
    this.#fail(new SaveNotApplied(''));
    if (had) line.shown();
    this.#online();
  }

  #joined(joined: Record<string, unknown>) {
    requireValue(this.#joining !== undefined);
    const line = this.#joining;
    this.#joining = undefined;
    if (joined.stored !== true) {
      this.#leave(line);
      return;
    }
    if (!this.reader && joined.known !== true) {
      // Away for so long that the serve forgot this tab, and what it stored of it. Nothing is sent
      // again: the whole page shows that, and what was typed is still in the editor and its draft.
      this.#forgotten = true;
      this.#writer = crypto.randomUUID();
      this.#fresh = true;
      this.#number = 0;
      if (this.#sent) this.#sent.number = undefined;
      this.connect(line);
      return;
    }
    this.told = true;
    this.#line = line;
    this.#parted = Number.isSafeInteger(joined.changeBytes) ? (joined.changeBytes as number) : 0;
    if (joined.earlier === true) this.#earlier = this.#offerEarlier();
    this.#fresh = false;
    const last = (joined.last as number | undefined) ?? 0;
    const sent = this.#sent;
    const stored = sent?.number !== undefined && sent.number <= last;
    this.#number = last;
    for (const change of (joined.missed as AppliedChange[] | undefined) ?? []) this.#take(change);
    if (joined.page) {
      const before = this.#forgotten ? undefined : this.#page;
      this.#page = admitPage(joined.page);
      this.#texts = [];
      this.#revision = joined.revision as number;
      this.#forgotten = false;
      if (this.#watched && this.text(this.#watched.id) !== undefined)
        this.#watched.watcher.replaced();
      if (stored) this.#settle();
      // Guests always get the whole page. Even after focus moved, the channel still
      // knows the old text and can move an unacknowledged change over the new one.
      const waiting = [...(this.#sent ? [this.#sent] : []), ...this.#queue];
      const made = new Set<string>();
      const kept = waiting.filter((one) => before && this.#replace(one, before, made));
      this.#sent = undefined;
      this.#queue = kept;
      for (const one of kept) one.number = undefined;
      for (const one of waiting) if (!kept.includes(one)) this.#drop(one, new SaveNotApplied(''));
    }
    requireValue(this.#revision === joined.revision);
    // It was not stored, and goes out again from this revision.
    if (this.#sent) this.#sent.number = undefined;
    line.shown();
    this.#online();
  }

  /** Moves a change to a page that came whole: what differs between the two texts of a block moves
   * what changes or marks it. Nobody else knows a block that waits here to be `made`. */
  #replace(waiting: Waiting, before: PageContent, made: Set<string>): boolean {
    const own = new Set(made);
    for (const { edit } of waiting.ops)
      for (const op of (edit?.body as { ops?: readonly BlockOp[] } | undefined)?.ops ?? [])
        if (op.op === 'insert') own.add(op.id);
    const known = ({ id }: PageOp) => id !== undefined && own.has(id);
    if (!waiting.ops.some((op) => op.edit || op.text || known(op))) return false;
    let { ops } = waiting;
    for (const id of new Set(ops.flatMap(({ id }) => id ?? []))) {
      const [was, now] = [before.blocks[id]?.text?.s, this.text(id)];
      if (own.has(id)) continue;
      if (was === undefined || now === undefined || ops.some((op) => op.id === id && op.cell))
        return false;
      ({ ops } = rebase(ops, { id, text: typedChange(was, now) }, false));
    }
    waiting.ops = ops;
    for (const id of own) made.add(id);
    return true;
  }

  #take(change: AppliedChange) {
    requireValue(this.#page !== undefined && change.revision === this.#revision + 1);
    const own = change.writer === this.#writer;
    const sent = own ? this.#sent : undefined;
    for (const { id, gone } of change.ops)
      if (gone && this.#page.blocks[id])
        this.#gone[id] = { ...this.#page.blocks[id], deleted: Date.now() };
    const first = !own && this.#writer < (change.writer ?? '');
    // One change can change a text more than once: each starts from the text that the last one left.
    const texts = new Map<string, string | undefined>();
    for (const op of change.ops) {
      if (op.cell || op.hidden) continue;
      const from = texts.has(op.id) ? texts.get(op.id) : this.text(op.id);
      const moved = op.text ?? op.moves?.[''];
      if (from !== undefined && moved)
        this.#texts.push({ id: op.id, from, change: moved, own, first });
      const to = op.text && from !== undefined ? applyText(from, op.text) : from;
      texts.set(op.id, op.gone ? undefined : op.put ? (op.put as BlockEntry).text?.s : to);
      // A block that left and came back, say: nothing leads from the texts before to the one now.
      if (!moved && from !== texts.get(op.id))
        this.#texts = this.#texts.filter(({ id }) => id !== op.id);
    }
    this.#texts = this.#texts.slice(-TEXTS_KEPT);
    this.#page = applyChange(this.#page, change);
    this.#revision = change.revision;
    for (const waiting of [this.#sent, ...this.#queue])
      if (waiting && waiting !== sent)
        for (const op of change.ops) ({ ops: waiting.ops } = rebase(waiting.ops, op, first));
    for (const op of change.ops) this.#tell(op, first, sent);
    if (sent) this.#settle();
  }

  #tell(op: AppliedOp, first: boolean, sent?: Waiting) {
    const { id, watcher } = this.#watched ?? {};
    const move = op.text ? (op.cell ? undefined : op.text) : op.moves?.[''];
    if (!watcher || op.hidden || op.id !== id || !move?.length) return;
    // What was typed here is not news: it is stored once its change is (`#settle`).
    if (!op.text || !sent?.typed.some((typed) => typed.watcher === watcher))
      watcher.moved(move, first);
  }

  #settle() {
    clearTimeout(this.#answer);
    const sent = this.#sent!;
    this.full = false;
    this.#sent = undefined;
    this.#number = Math.max(this.#number, sent.number ?? 0);
    for (const typed of sent.typed) if (this.watches(typed.watcher)) typed.watcher.stored(typed);
    sent.resolve();
  }

  #refused(frame: Record<string, unknown>) {
    const sent = this.#sent;
    requireValue(sent?.number !== undefined && frame.number === String(sent.number));
    clearTimeout(this.#answer);
    if (frame.code === FROZEN) {
      this.frozen = true;
      this.#line?.shown();
      return;
    }
    if (frame.code === DISK_FULL) {
      this.full = true;
      this.#answer = setTimeout(() => {
        sent.number = undefined;
        this.#next();
      }, DISK_RETRY_MS);
      this.#line?.shown();
      return;
    }
    this.full = false;
    this.#sent = undefined;
    this.#drop(sent, new SaveRefused(String(frame.code), String(frame.message ?? '')));
    this.#next();
  }

  #drop(waiting: Pick<Waiting, 'typed' | 'reject'>, error: Error) {
    for (const typed of waiting.typed)
      if (this.watches(typed.watcher)) typed.watcher.dropped(typed);
    waiting.reject(error);
  }

  #fail(error: Error) {
    const waiting = [...(this.#sent ? [this.#sent] : []), ...this.#queue];
    this.full = false;
    this.#sent = undefined;
    this.#queue = [];
    for (const one of waiting) this.#drop(one, error);
  }

  /** Sends the next change once the one before it is on the page. */
  #next(): void {
    if (!this.#line) return;
    // Nothing more is on its way that could be stored, so what waits is decided by its sender.
    if (!this.#line.writable()) return this.#fail(new SaveNotApplied(''));
    this.#sent ??= this.#queue.shift();
    const sent = this.#sent;
    if (!sent || sent.number !== undefined) return;
    try {
      sent.guard?.(this.#page!.blocks);
    } catch (error) {
      this.#sent = undefined;
      this.#drop(sent, error as Error);
      return this.#next();
    }
    sent.number = this.#number + 1;
    void this.#send(this.#line, sent);
  }

  /** Every change leaves the page here. A large one goes in parts, which the serve puts together
   * and stores as the one change it is. */
  async #send(line: PageLine, sent: Waiting) {
    const { number } = sent;
    const change = { number, base: this.#revision, ops: sent.ops };
    const raw = bytesOf(JSON.stringify(change));
    const count = raw.length <= WHOLE_CHANGE_BYTES ? 0 : Math.ceil(raw.length / PART_BYTES);
    let index = 0;
    try {
      const over = this.#overMost(raw.length);
      if (over) throw new SaveRefused('COLAB_CAPACITY', strings.blockEdit.tooLarge(over));
      do {
        this.#expect(line);
        while (line.busy()) {
          await new Promise((resolve) => setTimeout(resolve, 10));
          // It goes out again on another connection, or its answer is here.
          if (this.#line !== line || this.#sent !== sent || sent.number !== number) return;
        }
        const from = index * PART_BYTES;
        line.send(
          'page-change',
          count
            ? { index, count, bytes: encodeBinary(raw.slice(from, from + PART_BYTES)) }
            : { change },
        );
      } while (++index < count);
      this.#expect(line);
    } catch (error) {
      // The serve has a part of it: only the end of the connection takes that back.
      if (index > 0) return line.lost();
      // Nothing of it left, so it is refused and what was changed after it goes on.
      clearTimeout(this.#answer);
      this.#sent = undefined;
      this.#drop(sent, error instanceof SaveRefused ? error : new SaveNotApplied(''));
      this.#next();
    }
  }
  #expect(line: PageLine) {
    clearTimeout(this.#answer);
    this.#answer = setTimeout(() => line.lost(), ANSWER_MS);
  }
  #overMost(size: number): TooLarge | undefined {
    const most = Math.max(WHOLE_CHANGE_BYTES, this.#parted);
    return size > most ? { size, most } : undefined;
  }

  /** Why a change of these blocks cannot go out, before anything shows it. */
  tooLarge(ops: readonly BlockOp[]): TooLarge | undefined {
    const size = bytesOf(JSON.stringify(ops)).length + CHANGE_ENVELOPE_BYTES;
    if (ops.length > CHANGE_OPS) return { size: ops.length, most: CHANGE_OPS, count: true };
    const over = this.#overMost(size);
    // What is small, or takes something away, is for the serve to judge: it counts what is deleted.
    if (over || size <= WHOLE_CHANGE_BYTES || !ops.some(({ op }) => op === 'insert')) return over;
    const page = bytesOf(JSON.stringify(this.#page?.blocks ?? {})).length;
    const most = Math.max(0, BLOCK_DOCUMENT_BYTES - page);
    return size > most ? { size, most, page: true } : undefined;
  }

  /** A new text as a change of the page's text by now, so that what it takes out leaves also where
   * others type in it: Enter puts those letters in a new block, and they would be there twice
   * (#9260). Nothing if the text it was made from is not known here: the serve then merges it. */
  #exact(op: BlockOp): PageOp | undefined {
    if (op.op !== 'text' || !('set' in op) || op.base === undefined) return undefined;
    const { id, base, set } = op;
    const change = typedChange(base, set);
    if (this.text(id) === base) return { id, text: change };
    const since = this.#texts.filter((one) => one.id === id);
    const at = since.findLastIndex(({ from }) => from === base);
    // One of this tab's own can be this very change, which counts once.
    if (at < 0 || since.slice(at).some(({ own }) => own)) return undefined;
    return {
      id,
      text: since.slice(at).reduce((moved, one) => over(moved, one.change, one.first), change),
    };
  }

  /** Makes one change. It resolves once the page shows it. */
  change(ops: readonly BlockOp[], guard?: BlocksGuard): Promise<void> {
    const typed: TypedChange[] = [];
    const list: PageOp[] = [];
    // Nobody told a text that is not watched here what changed since: it goes out whole.
    const knownOf = (op: BlockOp) => {
      const typedIn = typedChanges.get(op);
      return typedIn && this.watches(typedIn.watcher)
        ? typedIn
        : this.#watched?.watcher.sending(op);
    };
    const texts = ops.flatMap((op) => (op.op === 'text' && 'set' in op ? [op] : []));
    const exact = new Map(
      // Each is a part of its own, and a second one of a block is made from the first.
      texts.length <= EXACT_TEXTS && new Set(texts.map(({ id }) => id)).size === texts.length
        ? texts.flatMap((op): [BlockOp, PageOp][] => {
            const made = knownOf(op) ? undefined : this.#exact(op);
            return made ? [[op, made]] : [];
          })
        : [],
    );
    for (const batch of parts(ops, (op) => exact.has(op) || knownOf(op) !== undefined)) {
      const op = batch[0]!;
      const made = exact.get(op);
      if (made) {
        list.push(made);
        continue;
      }
      const known = knownOf(op);
      const text = op.op === 'text' ? op : undefined;
      if (known && text) {
        typed.push(known);
        // The page came whole since: see `#replace`.
        if (known.lost && 'set' in text) list.push(wholeText(text.id, text.base!, text.set));
        else list.push({ id: text.id, text: known.change });
      } else if (text && 'format' in text && batch.length === 1)
        list.push({ id: text.id, format: text.format });
      else list.push({ edit: { kind: 'blocks', action: 'block.batch', body: { ops: batch } } });
    }
    return new Promise((resolve, reject) => {
      const waiting: Waiting = { ops: list, typed, guard, resolve, reject };
      const only = !ops.some(({ op }) => op !== 'text');
      if (this.#closed || !this.#page || this.reader || (only && typed.some(({ lost }) => lost)))
        return this.#drop(waiting, new SaveNotApplied(''));
      for (const { since, lost } of typed)
        for (const { change, first } of lost ? [] : since) {
          const { id } = list.find(({ text }) => text)!;
          ({ ops: waiting.ops } = rebase(waiting.ops, { id: id!, text: change }, first));
        }
      this.#queue.push(waiting);
      this.#next();
    });
  }

  text(id: string): string | undefined {
    return this.#page?.blocks[id]?.text?.s;
  }
  watch(id: string, watcher: TextWatcher): void {
    this.#watched = { id, watcher };
  }
  watches(watcher: TextWatcher): boolean {
    return this.#watched?.watcher === watcher;
  }

  /** No change of this tab is on its way. */
  get idle(): boolean {
    return !this.#sent && this.#queue.length === 0;
  }
  /** A page that is opened again goes on with the channel of the one before, so that the serve
   * knows the tab and what it stored of it (#8368). It closes with the last of them. */
  hold(): this {
    this.#holders++;
    return this;
  }
  close(): void {
    if (--this.#holders > 0) return;
    this.#closed = true;
    this.disconnect();
    this.#fail(new Error('Page closed'));
  }
}
