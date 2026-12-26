import { requireValue, encodeBinary, text as bytesOf } from '@tmt/colab-client';
import { BoardFiles } from './files.js';
import { MessageParts, WHOLE_CHANGE_BYTES } from '../page-channel.js';
import { takeBoardLine, type BoardLine, type BoardPort } from './line.js';
import {
  applyOps,
  changeOps,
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
export interface BoardWatcher {
  /** The board changed, and not by `draw`: others did it, or a change was refused. */
  moved(items: Items): void;
  live?(live: Live): void;
  /** What was drawn last did not reach the board, and is off it again. */
  refused?(code: string, message?: string): void;
  /** Whether what is drawn is stored, or waits in this browser. */
  waiting?(waits: boolean): void;
}

const PART_BYTES = 32 * 1024;
/** The serve takes so many operations in one change. */
const CHANGE_OPS = 5000;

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
  #sent?: { readonly number: number; readonly ops: readonly BoardOp[] };
  #queue: BoardOp[] = [];
  #shown: Items = this.#ordered;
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
    this.#leave();
    this.disconnect();
    this.#files.close();
  }

  /** The board as this tab shows it. */
  get items(): Items {
    return this.#shown;
  }
  /** Until the board is here. */
  async ready(): Promise<void> {
    if (!this.#joined) await new Promise<void>((resolve) => this.#waiters.push(resolve));
  }
  get waits(): boolean {
    return this.#sent !== undefined || this.#queue.length > 0;
  }

  /** The board as a person left it. Only what differs goes out. */
  draw(items: Items): void {
    const ops = changeOps(this.#shown, items, this.#gone);
    if (!ops.length) return;
    const waited = this.waits;
    this.#queue.push(...ops);
    this.#show();
    // A full board can have dropped the picture of a deleted item. This tab still has it.
    for (const op of ops) {
      const file = 'restore' in op ? this.#shown.get(op.id)?.file : undefined;
      if (typeof file === 'string')
        this.#files.keep(file).catch((error) => this.watcher.refused?.(error.code, error.message));
    }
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
        this.#next();
      }
    } else if (frame.board !== this.board) return;
    else if (String(type).startsWith('board-file')) this.#files.receive(frame);
    else if (type === 'board-live') this.watcher.live?.(frame.live as Live);
    else if (type === 'board-refused') this.#refused(frame);
    else if (type === 'board-ended' && this.#line) this.connect(this.#line);
  }

  #join(joined: Joined) {
    if (!joined.known) {
      // Away for so long that the serve forgot this tab, and what it stored of it. It comes as a new
      // one. What waits goes out again: an operation that was stored already changes nothing.
      this.#writer = crypto.randomUUID();
      this.#fresh = true;
      this.connect(this.#line!);
      return;
    }
    this.#fresh = false;
    this.#number = joined.last;
    this.#joined = true;
    const before = this.#shown;
    if (joined.missed) for (const change of joined.missed) this.#order(change);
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
      this.#queue.unshift(...this.#sent.ops);
      this.#sent = undefined;
    }
    this.#show();
    this.#files.connect(this.#line!);
    for (const resolve of this.#waiters.splice(0)) resolve();
    if (changeOps(before, this.#shown).length) this.watcher.moved(this.#shown);
    this.#next();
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
      this.#again(this.#sent.ops);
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
    this.#queue.unshift(...changeOps(new Map(), items));
  }
  #take(change: AppliedBoardChange) {
    const before = this.#shown;
    this.#order(change);
    this.#show();
    if (changeOps(before, this.#shown).length) this.watcher.moved(this.#shown);
  }
  #show() {
    let shown = this.#ordered;
    if (this.#sent) shown = applyOps(shown, this.#sent.ops, this.#gone);
    this.#shown = this.#queue.length ? applyOps(shown, this.#queue, this.#gone) : shown;
  }

  #next() {
    if (!this.#joined || !this.#line || this.#sent) return;
    if (!this.#queue.length) {
      this.watcher.waiting?.(false);
      return;
    }
    const ops = this.#queue.splice(0, CHANGE_OPS);
    this.#sent = { number: ++this.#number, ops };
    const change = { number: this.#sent.number, ops };
    const bytes = bytesOf(JSON.stringify(change));
    if (bytes.length <= WHOLE_CHANGE_BYTES)
      return this.#line.send('board-change', { board: this.board, change });
    const count = Math.ceil(bytes.length / PART_BYTES);
    for (let index = 0; index < count; index++)
      this.#line.send('board-change', {
        board: this.board,
        index,
        count,
        bytes: encodeBinary(bytes.subarray(index * PART_BYTES, (index + 1) * PART_BYTES)),
      });
  }
  #refused({ number, code, message }: Record<string, unknown>) {
    // "0" refuses the board and not a change: it stays as it is here, and a later connection asks.
    if (number !== String(this.#sent?.number)) {
      if (number === '0') this.watcher.refused?.(code as string);
      return;
    }
    this.#number--;
    this.#sent = undefined;
    // What was drawn since may stand on what was refused, but each item stands for itself.
    this.#show();
    this.watcher.moved(this.#shown);
    this.watcher.refused?.(code as string, message as string | undefined);
    this.#next();
  }
}

interface Joined {
  readonly revision: number;
  readonly last: number;
  readonly known: boolean;
  readonly items?: Record<string, never>;
  readonly missed?: readonly AppliedBoardChange[];
}
