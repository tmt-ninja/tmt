import { requireValue, encodeBinary, text as bytesOf } from '@tmt/colab-client';
import { askBeforeLeaving, BoardFileRefused, BoardFiles } from './files.js';
import { MessageParts, WHOLE_CHANGE_BYTES } from '../page-channel.js';
import { takeBoardLine, type BoardLine, type BoardPort } from './line.js';
import {
  applyOps,
  changeOps,
  takeBack,
  type AppliedBoardChange,
  type BoardOp,
  type Items,
} from './record.js';

/**
 * A conversation's board in this tab (#9466): its items, then every change in the order the serve
 * made them, this tab's included. What a person draws is shown at once, and goes out one change at a
 * time. It waits here while there is no connection, and a change's number keeps it from counting
 * twice.
 */

/** What another tab does just now, such as the stroke it is drawing. */
export interface Live {
  readonly writer: string;
  readonly name?: string;
  /** Nothing once that tab has left. */
  readonly data?: unknown;
}
/** The page that keeps this board. */
export interface Kept {
  readonly page: string;
  readonly workNumber?: string;
}
export interface Keeping {
  readonly title: string;
  readonly failed?: string;
}
export interface BoardWatcher {
  /** The board changed, and not by `draw`: others did it, or a change was refused. */
  moved(items: Items): void;
  live?(live: Live): void;
  /** What was drawn last did not reach the board, and is off it again. */
  refused?(code: string, message?: string): void;
  /** An agent drew: `BoardChannel.drawn` has more. */
  drawn?(): void;
  /** `BoardChannel.kept` or `.keeping` changed. */
  kept?(): void;
  /** Whether what is drawn is stored, or waits in this browser. */
  waiting?(waits: boolean): void;
}

const PART_BYTES = 32 * 1024;
/** The serve takes so many operations in one change, and 4 MiB of them. */
const CHANGE_OPS = 15_000;
const CHANGE_BYTES = 1024 * 1024;
const MOST_BYTES = 4 * CHANGE_BYTES;
/** Refusals that are about one draw, and not about those that went out with it. */
const SPLITS = new Set(['COLAB_CAPACITY', 'COLAB_INVALID', 'COLAB_STATE_MISSING']);

export class BoardChannel implements BoardPort {
  #writer = crypto.randomUUID();
  #fresh = true;
  #number = 0;
  #revision = 0;
  #line?: BoardLine;
  #joined = false;
  #parts = new MessageParts();
  /** As the serve has it. */
  #ordered: Items = new Map();
  /** What this tab saw deleted, to bring it back. */
  #gone = new Map<string, Items extends ReadonlyMap<string, infer T> ? T : never>();
  /** Each list is one `draw`, which stands or falls on its own. */
  #sent?: { readonly number: number; readonly draws: readonly (readonly BoardOp[])[] };
  #queue: (readonly BoardOp[])[] = [];
  /** So many go out one by one, after they were refused together. */
  #alone = 0;
  /** A picture is stored again before what shows it goes out. Each draw waits for that once. */
  #held = false;
  readonly #heldOnce = new WeakSet<readonly BoardOp[]>();
  /** What was on its way when the serve forgot this tab, so it may be stored or not. */
  #unsure: readonly BoardOp[] = [];
  #shown: Items = this.#ordered;
  /** What waits is only in this tab. */
  #stay?: () => void;
  readonly #waiters: (() => void)[] = [];
  readonly #files: BoardFiles;
  readonly #leave: () => void;

  constructor(
    page: string,
    /** `chat`, or a thread's ID. */
    readonly board: string,
    readonly watcher: BoardWatcher,
  ) {
    this.#files = new BoardFiles(board);
    this.#leave = takeBoardLine(page, this);
  }
  close() {
    this.#stored();
    this.#leave();
    this.disconnect();
    this.#files.close(this.#shut);
  }

  /** The board as this tab shows it. */
  get items(): Items {
    return this.#shown;
  }
  /** Until the board is here. */
  async ready(): Promise<void> {
    if (!this.#joined) await new Promise<void>((resolve) => this.#waiters.push(resolve));
  }
  /** The changes of agents that the serve still has, the last at the end. */
  get drawn(): readonly AppliedBoardChange[] {
    return this.#drawn;
  }
  #drawn: readonly AppliedBoardChange[] = [];
  #agents(changes: readonly AppliedBoardChange[]) {
    const last = this.#drawn.at(-1)?.revision ?? 0;
    this.#drawn = changes;
    if ((changes.at(-1)?.revision ?? 0) > last) this.watcher.drawn?.();
  }
  /** The page that keeps this board, for the conversation it came from. */
  get kept(): Kept | undefined {
    return this.#kept;
  }
  #kept?: Kept;
  /** Whether this browser may give it one, as the last connection said: without one the wish waits. */
  get keeps(): boolean {
    return this.#mayKeep;
  }
  #mayKeep = false;
  /** The name for a page that was asked for, until the serve has answered. After a refusal, why. */
  get keeping(): Keeping | undefined {
    return this.#keeping;
  }
  #keeping?: Keeping;
  #asked = false;
  /** Gives the board a page with this name. Without a connection it waits, and asks again: a board
   * is kept once, so that cannot make two pages. The answer names no request, so one waits at a time. */
  keep(title: string): void {
    if (this.#keeps) return;
    this.#keeping = { title };
    this.#asked = false;
    this.#stay ??= askBeforeLeaving();
    this.watcher.kept?.();
    this.#ask();
  }
  get #keeps() {
    return this.#keeping !== undefined && this.#keeping.failed === undefined;
  }
  /** Once on each connection, after what was drawn: the serve keeps no empty board. */
  #ask() {
    if (!this.#joined || !this.#keeps || this.#asked || this.waits) return;
    this.#asked = true;
    this.#line!.send('board-keep', { board: this.board, title: this.#keeping!.title });
  }
  #isKept(kept: Kept) {
    this.#kept = kept;
    this.#answered();
  }
  #notKept(message: unknown) {
    const failed = (message as string | undefined) ?? 'The page could not be made.';
    if (this.#keeps) this.#answered({ title: this.#keeping!.title, failed });
  }
  #answered(keeping?: Keeping) {
    this.#keeping = keeping;
    if (!this.waits) this.#stored();
    this.watcher.kept?.();
  }
  get waits(): boolean {
    return this.#sent !== undefined || this.#queue.length > 0;
  }
  /** Something here is not at the serve yet: a drawing, or the wish for a page. */
  get unfinished(): boolean {
    return this.waits || this.#keeps;
  }
  /** The serve did not open the board on this connection. */
  get shut(): boolean {
    return this.#shut !== undefined;
  }
  /** It never will, so nothing gets there any more. */
  get gone(): boolean {
    return this.shut && this.#shut!.code !== 'COLAB_UNAVAILABLE';
  }
  #shut?: BoardFileRefused;

  /** The board as a person left it. Only what differs goes out. */
  draw(items: Items): void {
    const ops = changeOps(this.#shown, items, this.#gone);
    this.#draw(ops);
  }
  /** What takes back what agents drew. */
  undoOf(changes: readonly AppliedBoardChange[]): readonly BoardOp[] {
    return takeBack(this.#shown, changes, this.#gone);
  }
  /** Takes it back, as one change. */
  takeBack(changes: readonly AppliedBoardChange[]): void {
    this.#draw(this.undoOf(changes));
    this.watcher.moved(this.#shown);
  }
  #draw(ops: readonly BoardOp[]) {
    if (!ops.length) return;
    const waited = this.waits;
    // Undo can come before the serve has answered to the delete.
    for (const op of ops) {
      const item = 'delete' in op && this.#shown.get(op.id);
      if (item) this.#gone.set(op.id, item);
    }
    this.#queue.push(ops);
    this.#stay ??= askBeforeLeaving();
    this.#show();
    this.#next();
    if (!waited) this.watcher.waiting?.(true);
  }
  /** Stores a picture, and gives the ID that an item names as its `file`. Fails with a
   * `BoardFileRefused` if the board does not take it. Without a connection it waits. */
  addFile(picture: Blob): Promise<string> {
    return this.#files.add(picture);
  }
  /** A picture on this board, whoever added it. */
  file(id: string): Promise<Blob> {
    return this.#files.read(id);
  }
  /** Shows the others what is not finished yet. It is never stored. */
  show(data: unknown): void {
    if (this.#joined) this.#line?.send('board-live', { board: this.board, live: data });
  }

  connect(line: BoardLine): void {
    this.#files.disconnect();
    this.#line = line;
    this.#mayKeep = line.keeps === true;
    this.#shut = undefined;
    this.#joined = false;
    this.#parts = new MessageParts();
    line.send('board-join', {
      board: this.board,
      writer: this.#writer,
      fresh: this.#fresh,
      from: String(this.#revision),
    });
  }
  disconnect(): void {
    this.#files.disconnect();
    this.#line = undefined;
    this.#joined = false;
  }

  receive(frame: Record<string, unknown>): void {
    const { type } = frame;
    if (type === 'board-joined' || type === 'board-changed') {
      const whole = this.#parts.add(frame) as
        | (Joined & { board: string; change: AppliedBoardChange })
        | undefined;
      // What was on its way for the board before this one.
      if (whole?.board !== this.board) return;
      if (type === 'board-joined') this.#join(whole);
      else if (this.#joined) {
        this.#take(whole.change);
        if (whole.change.agent) this.#agents([...this.#drawn, whole.change]);
        this.#next();
      }
    } else if (frame.board !== this.board) return;
    else if (String(type).startsWith('board-file')) this.#files.receive(frame);
    else if (type === 'board-live') this.watcher.live?.(frame.live as Live);
    else if (type === 'board-refused') this.#refused(frame);
    else if (type === 'board-kept') this.#isKept(frame.kept as Kept);
    else if (type === 'board-keep-refused') {
      this.#notKept(frame.message);
    } else if (type === 'board-ended' && this.#line) this.connect(this.#line);
  }

  #join(joined: Joined) {
    if (!joined.known) {
      // Away for so long that the serve forgot this tab, and what it stored of it. It comes as a new
      // one, and `#settle` looks at what was on its way.
      this.#writer = crypto.randomUUID();
      this.#fresh = true;
      this.#unsure = [...this.#unsure, ...(this.#sent?.draws.flat() ?? [])];
      this.#sent = undefined;
      this.connect(this.#line!);
      return;
    }
    this.#fresh = false;
    this.#number = joined.last;
    this.#joined = true;
    const before = this.#shown;
    for (const [id, item] of Object.entries(joined.gone ?? {})) this.#gone.set(id, item);
    if (!joined.whole) for (const change of joined.missed ?? []) this.#order(change);
    else {
      const items: Items = new Map(Object.entries(joined.items ?? {}));
      for (const [id, item] of this.#ordered) if (!items.has(id)) this.#gone.set(id, item);
      for (const id of items.keys()) this.#gone.delete(id);
      this.#ordered = items;
      this.#revision = joined.revision;
      if (this.#sent && this.#sent.number <= this.#number) this.#sent = undefined;
    }
    requireValue(this.#revision === joined.revision);
    if (this.#sent) {
      // It was not stored. It goes out again, with what was drawn since.
      this.#queue.unshift(...this.#sent.draws);
      this.#sent = undefined;
    }
    const lost = this.#settle();
    this.#show();
    this.#files.connect(this.#line!);
    for (const resolve of this.#waiters.splice(0)) resolve();
    if (changeOps(before, this.#shown).length) this.watcher.moved(this.#shown);
    if (lost) this.watcher.refused?.('COLAB_STALE_BASE');
    this.#agents(joined.drawn ?? []);
    // The page can have been deleted since.
    this.#kept = undefined;
    if (joined.kept) this.#isKept(joined.kept);
    this.#asked = false;
    this.#next();
  }
  /** Sends again what is missing: new items. One that somebody deleted more than seven days ago can
   * come back so, which is seen and can be deleted; the other way, a drawing would be lost. A change to one that is there could undo what
   * another person did to it since, so it is left out, and this says so. */
  #settle(): boolean {
    const items = this.#ordered;
    const ops = this.#unsure;
    this.#unsure = [];
    const add = ops.filter((op) => 'put' in op && !items.has(op.id));
    if (add.length) this.#queue.unshift(add);
    return ops.some((op) => {
      const item = items.get(op.id);
      if ('put' in op) return false;
      if ('restore' in op) return !item;
      if ('delete' in op) return item !== undefined;
      return (
        applyOps(items, [op]).get(op.id) !== item &&
        changeOps(items, applyOps(items, [op])).length > 0
      );
    });
  }

  #order(change: AppliedBoardChange) {
    if (change.revision <= this.#revision) {
      // The answer to a change that was stored before.
      if (change.writer === this.#writer && change.number === this.#sent?.number)
        this.#sent = undefined;
      return;
    }
    for (const op of change.ops) {
      const old = this.#ordered.get(op.id);
      if ('delete' in op && old) this.#gone.set(op.id, old);
      else if ('put' in op) this.#gone.delete(op.id);
    }
    this.#ordered = applyOps(this.#ordered, change.ops);
    this.#revision = change.revision;
    if (change.writer === this.#writer && change.number === this.#sent?.number) {
      this.#again(this.#sent.draws.flat());
      this.#sent = undefined;
    }
  }
  /** A full board forgets what was deleted first, and then has nothing to restore. This tab still
   * has it, so its Undo adds it as a new item. */
  #again(ops: readonly BoardOp[]) {
    const back = ops.flatMap((op) => {
      const item = 'restore' in op && !this.#ordered.has(op.id) && this.#gone.get(op.id);
      return item ? [item] : [];
    });
    if (!back.length) return;
    // With what the same Undo changed of them.
    const items = applyOps(new Map(back.map((item) => [item.id, item])), ops);
    for (const { id } of back) this.#gone.delete(id);
    this.#queue.unshift(changeOps(new Map(), items));
  }
  #take(change: AppliedBoardChange) {
    const before = this.#shown;
    this.#order(change);
    this.#show();
    if (changeOps(before, this.#shown).length) this.watcher.moved(this.#shown);
  }
  #show() {
    const shown = this.#ordered;
    const ops = [...(this.#sent?.draws ?? []), ...this.#queue].flat();
    this.#shown = ops.length ? applyOps(shown, ops, this.#gone) : shown;
  }

  #stored() {
    this.#stay?.();
    this.#stay = undefined;
  }
  #next() {
    if (!this.#joined || !this.#line || this.#sent || this.#held) return;
    if (!this.#queue.length) {
      if (!this.#keeps) this.#stored();
      this.watcher.waiting?.(false);
      this.#ask();
      return;
    }
    let [count, size, ops] = [0, 0, 0];
    for (const draw of this.#queue) {
      const more = bytesOf(JSON.stringify(draw)).length;
      if (count && (this.#alone || ops + draw.length > CHANGE_OPS || size + more > CHANGE_BYTES))
        break;
      [count, size, ops] = [count + 1, size + more, ops + draw.length];
    }
    this.#alone = Math.max(0, this.#alone - 1);
    const draws = this.#queue.splice(0, count);
    this.#sent = { number: ++this.#number, draws };
    // The serve would end the connection, and it would come back with the same.
    if (size > MOST_BYTES || ops > CHANGE_OPS)
      return this.#refused({ number: String(this.#number), code: 'COLAB_CAPACITY' });
    const change = { number: this.#number, ops: draws.flat() };
    const bytes = bytesOf(JSON.stringify(change));
    if (bytes.length <= WHOLE_CHANGE_BYTES)
      return this.#line.send('board-change', { board: this.board, change });
    const parts = Math.ceil(bytes.length / PART_BYTES);
    for (let index = 0; index < parts; index++)
      this.#line.send('board-change', {
        board: this.board,
        index,
        count: parts,
        bytes: encodeBinary(bytes.subarray(index * PART_BYTES, (index + 1) * PART_BYTES)),
      });
  }
  #refused({ number, code, message }: Record<string, unknown>) {
    // "0" refuses the board and not a change: it stays as it is here, and a later connection asks.
    if (number !== String(this.#sent?.number)) {
      if (number !== '0') return;
      this.#shut = new BoardFileRefused(code as string, message as string | undefined);
      this.watcher.refused?.(code as string);
      this.#notKept(message);
      return;
    }
    this.#number--;
    const { draws } = this.#sent!;
    this.#sent = undefined;
    if (draws.length > 1 && SPLITS.has(code as string)) {
      // One of them is at fault, and the others are not lost with it.
      this.#queue.unshift(...draws);
      this.#alone = draws.length;
      this.#next();
      return;
    }
    const [draw] = draws;
    if (code === 'COLAB_STATE_MISSING' && !this.#heldOnce.has(draw!))
      return void this.#pictures(draw!);
    this.#off(code as string, message as string | undefined);
  }
  /** The board gave the room of a picture to another one, before what shows it was stored. */
  async #pictures(draw: readonly BoardOp[]) {
    this.#heldOnce.add(draw);
    this.#queue.unshift(draw);
    this.#held = true;
    const items = applyOps(this.#ordered, draw, this.#gone);
    const files = new Set(draw.flatMap(({ id }) => items.get(id)?.file ?? []));
    let failed: BoardFileRefused | undefined;
    for (const file of files)
      await this.#files.keep(file as string).catch((error: BoardFileRefused) => (failed ??= error));
    this.#held = false;
    if (!failed) return this.#next();
    this.#queue = this.#queue.filter((one) => one !== draw);
    this.#off(failed.code, failed.message);
  }
  #off(code: string, message?: string) {
    // What was drawn since may stand on what was refused, but each item stands for itself.
    this.#show();
    this.watcher.moved(this.#shown);
    this.watcher.refused?.(code, message);
    this.#next();
  }
}

interface Joined {
  readonly revision: number;
  readonly last: number;
  readonly known: boolean;
  readonly kept?: Kept;
  /** `items` is all of the board. Otherwise this tab goes on with what it has, and `missed`. */
  readonly whole: boolean;
  readonly items?: Record<string, never>;
  readonly missed?: readonly AppliedBoardChange[];
  /** The changes of agents that are still kept, missed or not. */
  readonly drawn?: readonly AppliedBoardChange[];
  /** The deleted things that taking those back would bring back. */
  readonly gone?: Record<string, never>;
}
