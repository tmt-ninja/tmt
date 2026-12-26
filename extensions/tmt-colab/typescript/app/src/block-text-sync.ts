import { textMerge } from '@tmt/colab-client';
import type { BlockOp } from './block-model.js';
import { applyText, compose, over, place, typedChange, type Delta } from './page-change.js';
import {
  typedChanges,
  type OrderedTexts,
  type TextWatcher,
  type TypedChange,
} from './page-channel.js';

/** How long typing rests before its edit is sent (#6005): a burst is one op. */
export const TEXT_FLUSH_MS = 300;
/** Continuous input is sent in steps when the transport is available. */
export const TEXT_MAX_WAIT_MS = 1000;

/** A character no block text holds, marking the caret while a merge moves it. */
const CARET = '﷐';

/** Reconcile a page redraw with keys typed since it was prepared. A newly mounted
 * editor has no seen text, so its initial empty value never counts as typing. */
export function textRedraw(
  seen: ReadonlySet<string>,
  now: string,
  from: string | undefined,
  text: string,
) {
  const late = from !== undefined && now !== from && seen.has(from);
  const shown = late ? textMerge.merge(from, text, now, 'both').text : text;
  const texts = new Set([shown, now]);
  // A held view and the batch settling can both redraw from the same base.
  // If the first kept the editor unchanged, the second still needs that base (#7710).
  if (late && shown === now) texts.add(from);
  return { late, shown, texts };
}

/** What the editor shows after the page's text changed. */
export interface Shown {
  readonly text: string;
  /** The caret's scalar offset in `text`. */
  readonly caret: number;
  /** Part of the local typing overlapped another writer's change there and was not kept. */
  readonly dropped: boolean;
  /** The text the editor showed when this was made. Keys it takes before it draws `text` merge onto
   * `text` from here, as typing merges onto the page's text (#6221). */
  readonly from: string;
}

/**
 * One focused text block's edits while the page also changes (#6005). The person's typing stays
 * local and is sent as one whole-text op with its merge base, so typing never waits on the network.
 * The editor shows `textMerge.merge(base, page, local)`: the same merge the serve applies, so both
 * sides agree on the result, and the caret moves through that same merge.
 *
 * Several ops can be on their way, each made from the text that the one before it leaves (#9308).
 * The page can show an op before its save settles, so while any is on its way the page's text is
 * held, not merged; once the last settles (the binding's `edit` resolves only after the page shows
 * it) the held text is merged from the text that was sent, or, for a refused op, from the old base,
 * so the person's newer typing is never mistaken for a conflict with their own sent edit. What a
 * refused op changed is part of the next one, or of the typing not sent yet.
 *
 * On a page of the page store (`page`, #8101) the changes of everyone's text arrive exactly and in
 * order, so nothing is merged from whole texts: what is typed is kept as a change, and moves over
 * each one that arrives by the rule the serve applies. The views are then only drawn.
 */
/** A table cell: its table and column; the row is the sync's `id`. */
export interface TableCell {
  readonly table: string;
  readonly column: string;
}

/** A change of the text that is on its way or waits for its turn, from `base` to `set` by now. `typed`
 * is there once it went out to a page that this text follows. */
interface Sent {
  base: string;
  set: string;
  change: Delta;
  typed?: TypedChange;
}
/** The change behind an op of `flush`. */
const made = new WeakMap<BlockOp, { sync: BlockTextSync; sent: Sent }>();

export class BlockTextSync {
  /** The page text that local typing started from. */
  #base: string;
  /** The person typed in this editor (`changed`). */
  #changed = false;
  /** What the editor shows now. */
  #local: string;
  /** The changes on their way, the first one first. */
  #sent: Sent[] = [];
  /** Typed since, on the text after the last of `#sent`. Only kept while `ordered`. */
  #typing: Delta = [];
  /** What the editor shows, and the changes it did not draw yet. The first `#told` of these moved
   * its caret already. */
  #shown: string;
  #moves: { change: Delta; after: boolean }[] = [];
  #told = 0;
  /** The page's own code put a text the editor did not draw yet, and with it the caret. */
  #placed = false;
  /** The page took the op or refused it, and its sender did not hear yet. */
  #answered = false;
  /** The page's latest text while an op is in flight, with the order of the view it came from. */
  #held?: { text: string; seq?: number };
  /** The first view order that shows the last applied op: a view below it predates the commit,
   * however many of them arrive late. */
  #after = -Infinity;
  /** Its editor closed or went to another block, and what is typed here still goes out. It does not
   * follow the page any more: another text may. */
  left = false;
  /** A change of it was refused after its editor closed, and goes once more by itself. */
  again = false;
  constructor(
    readonly id: string,
    text: string,
    /** A table cell's text instead of a block's: `id` is its row. */
    readonly cell?: TableCell,
    readonly page?: OrderedTexts,
    /** Whether a change of this text that this tab made outside this editor is still on its way. */
    readonly awaits: () => boolean = () => false,
  ) {
    this.#base = text;
    this.#local = text;
    this.#shown = text;
    this.#order();
  }

  /** Whether the page's changes reach this text one by one. */
  get ordered(): boolean {
    return !!this.page?.watches(this.#watcher);
  }

  /** Follows the page's changes from here on, once this is the page's text as it is now. The same
   * words are not enough while changes that this text has already are on their way: an undo and its
   * redo leave the text as it was, and following would make both once more (#9445). The serve still converts what a cell's typing wrote, so a cell is sent as a whole. */
  #order(): boolean {
    if (this.ordered) return true;
    if (
      this.left ||
      !this.page ||
      this.cell ||
      this.#sent.length ||
      this.awaits() ||
      this.page.text(this.id) !== this.#base
    )
      return false;
    this.page.watch(this.id, this.#watcher);
    this.#typing = typedChange(this.#base, this.#local);
    this.#held = undefined;
    this.#shown = this.#local;
    this.#moves = [];
    this.#told = 0;
    return true;
  }

  readonly #watcher: TextWatcher = {
    moved: (change, first) => {
      if (this.#sent[0]?.typed?.lost) return;
      this.#base = applyText(this.#base, change);
      let base = this.#base;
      for (const sent of this.#sent) {
        const moved = over(sent.change, change, first);
        change = over(change, sent.change, !first);
        sent.change = moved;
        sent.base = base;
        base = sent.set = applyText(base, moved);
      }
      const typing = over(this.#typing, change, first);
      this.#move(over(change, this.#typing, !first), !first);
      this.#typing = typing;
    },
    replaced: () => {
      if (this.#sent[0]?.typed) this.#sent[0].typed.lost = true;
      else this.#take(this.#base);
    },
    sending: (op) => {
      const sent = this.#sent[0];
      return sent?.typed && 'set' in op && op.id === this.id && op.set === sent.set
        ? sent.typed
        : undefined;
    },
    stored: (typed) => {
      const sent = this.#sent[0];
      if (!sent || sent.typed !== typed) return;
      this.#answered = true;
      this.#sent.shift();
      this.#base = sent.set;
      // The page has the next one too when both went out in one change.
      const last = !this.#sent[0]?.typed;
      if (typed.lost || (last && sent.set !== this.page!.text(this.id))) this.#take(sent.set);
    },
    dropped: (typed) => {
      if (this.#sent[0]?.typed !== typed) return;
      this.#answered = true;
      this.#drop();
    },
  };

  /** The first change was refused: the next one, or the typing, has it too. */
  #drop() {
    const sent = this.#sent.shift()!;
    const has = !!sent.typed?.lost && this.#has(sent);
    const next = has ? undefined : this.#sent[0];
    if (next) next.base = sent.base;
    if (sent.typed?.lost) return this.#take(has ? sent.set : sent.base);
    if (next) next.change = compose(sent.change, next.change);
    else this.#typing = compose(sent.change, this.#typing);
  }

  /** The page's text is not `from` any more, and how it changed is not known. */
  #take(from: string) {
    const text = this.page!.text(this.id) ?? from;
    this.#base = text;
    let base = text;
    for (const sent of this.#sent) {
      const set = textMerge.merge(sent.base, base, sent.set, 'both').text;
      from = sent.set;
      Object.assign(sent, { base, set, change: typedChange(base, set), typed: undefined });
      base = set;
    }
    if (base !== from) {
      const merged = textMerge.merge(from, base, this.#local, 'both').text;
      this.#move(typedChange(this.#local, merged), false);
    }
    this.#typing = typedChange(base, this.#local);
  }

  /** Whether the page has an op although nobody can say so any more. */
  #has({ base, set }: { base: string; set: string }) {
    const text = this.page!.text(this.id);
    return text !== undefined && textMerge.merge(base, text, set, 'both').text === text;
  }

  #move(change: Delta, after: boolean) {
    if (!change.length) return;
    this.#local = applyText(this.#local, change);
    this.#moves.push({ change, after });
  }

  /** What the editor has to show, with its caret moved over what came since it last heard. */
  #now(caret: number): Shown {
    for (const { change, after } of this.#moves.slice(this.#told))
      caret = place(change, caret, after);
    this.#told = this.#moves.length;
    return { text: this.#local, caret, dropped: false, from: this.#shown };
  }

  /** The editor draws now. It gets the latest text, so nothing typed while a redraw was on its way
   * has to be found again; none while whole texts are merged (`textRedraw`). `seen` is what the
   * person sees in the editor until now: its caret is the one that goes on (#9285), unless the
   * page's own code places it. `caret` is the page's, noted with the last text. */
  draw(caret: number, seen?: { readonly text: string; readonly caret: number }): Shown | undefined {
    if (!this.ordered) return undefined;
    if (seen && !this.#placed && seen.text === this.#shown) {
      this.#told = 0;
      caret = seen.caret;
    }
    const now = this.#now(caret);
    this.#placed = false;
    this.#shown = this.#local;
    this.#moves = [];
    this.#told = 0;
    return now;
  }

  /** The page text the next op merges from. */
  get base(): string {
    return this.#base;
  }
  /** The text the editor shows. */
  get text(): string {
    return this.#local;
  }
  /** Whether the editor holds typing the page has not been sent or does not show yet. */
  get pending(): boolean {
    return this.#local !== this.#base;
  }
  /** Whether an op is on its way or waits for its turn. */
  get sending(): boolean {
    return this.#sent.length > 0 || this.#answered;
  }

  /** The person typed: the editor now shows `text`. */
  typed(text: string): void {
    const local = this.#local;
    if (this.ordered) {
      let typed = typedChange(this.#shown, text);
      const change = typed;
      this.#moves = this.#moves.map((move) => {
        const moved = over(move.change, typed, move.after);
        typed = over(typed, move.change, !move.after);
        return { change: moved, after: move.after };
      });
      // The caret comes with the text.
      if (change.length) this.#told = 0;
      this.#typing = compose(this.#typing, typed);
      this.#local = applyText(this.#local, typed);
    } else this.#local = text;
    if (this.#local !== local) this.#changed = true;
    this.#shown = text;
  }

  /** The page's own code puts `text`, made from `this.text`, in its place, and then shows it. */
  put(text: string): void {
    if (!this.ordered) return this.typed(text);
    const change = typedChange(this.#local, text);
    if (!change.length) return;
    this.#changed = true;
    this.#placed = true;
    this.#move(change, false);
    this.#told = this.#moves.length;
    this.#typing = compose(this.#typing, change);
  }

  /** Whether the person changed the text in this editor, sent or not; the page's own changes
   * never count. */
  get changed(): boolean {
    return this.#changed;
  }

  /** The op for typing not sent yet, or none. It is drawn at once and goes out at its turn, as
   * `turn` gives it then. `upTo` is the text at an earlier moment: what was typed after it stays
   * for the next op. */
  flush(upTo = this.#local): BlockOp | undefined {
    const base = this.sent ?? this.#base;
    if (upTo === base) return undefined;
    this.#order();
    const all = upTo === this.#local;
    const change = all && this.ordered ? this.#typing : typedChange(base, upTo);
    const sent: Sent = { base, set: upTo, change };
    this.#sent.push(sent);
    this.#typing = all ? [] : typedChange(upTo, this.#local);
    const op = this.operation(upTo, base);
    made.set(op, { sync: this, sent });
    return op;
  }

  /** An op as it goes out now. One of `flush` starts from the page's text by now, whatever others
   * wrote and whatever was refused since it was made. */
  static turn(op: BlockOp): BlockOp {
    const { sync, sent } = made.get(op) ?? {};
    if (!sync || !sent || !sync.#sent.includes(sent)) return op;
    const now = sync.operation(sent.set, sent.base);
    if (sync.ordered) {
      sent.typed = { change: sent.change, watcher: sync.#watcher, since: [] };
      typedChanges.set(now, sent.typed);
    }
    return now;
  }

  /** The texts that `ops` change, each with how many of its changes they are. */
  static of(ops: readonly BlockOp[]): Map<BlockTextSync, number> {
    const syncs = new Map<BlockTextSync, number>();
    for (const op of ops) {
      const sync = made.get(op)?.sync;
      if (sync) syncs.set(sync, (syncs.get(sync) ?? 0) + 1);
    }
    return syncs;
  }

  /** The text after the last op on its way. */
  get sent(): string | undefined {
    return this.#sent.at(-1)?.set;
  }
  /** What was typed after the ops on their way, which goes out next. */
  get rest(): BlockOp | undefined {
    return this.#sent.length && this.#local !== this.sent ? this.operation(this.#local) : undefined;
  }

  operation(value: string, base = this.sent ?? this.#base): BlockOp {
    return this.cell
      ? {
          op: 'table',
          id: this.cell.table,
          action: 'set-cell',
          row: this.id,
          column: this.cell.column,
          text: value,
          base,
          overlap: 'both',
          // A cell has no mark editing here: the serve converts the inline Markdown its typing wrote
          // and links the URLs (#7218, #7202), as the command line does.
          autolink: true,
          markdown: true,
        }
      : { op: 'text', id: this.id, set: value, base, overlap: 'both' };
  }

  /** The page's text for the block is now `remote`, from a view of order `seq` (`PageView.seq`;
   * absent when the page gives none, and then taken as current). A view older than the last
   * applied op is dropped; while an op is in flight the text is held. */
  remote(remote: string, caret: number, seq?: number): Shown {
    if (this.ordered) return this.#now(caret);
    const from = this.#local;
    if (seq !== undefined && seq < this.#after) return { text: from, caret, dropped: false, from };
    if (this.#sent.length) {
      this.#held = { text: remote, seq };
      return { text: from, caret, dropped: false, from };
    }
    const shown = this.#merge(this.#base, remote, caret);
    if (this.#order()) {
      this.#shown = shown.from;
      this.#moves = [{ change: typedChange(shown.from, shown.text), after: false }];
      this.#told = 1;
    }
    return shown;
  }

  /** The first `count` ops on their way settled: `applied` when the serve committed them (the page
   * shows them from view order `seq` on), not when they were refused. A held text from a view before
   * the commit is dropped. */
  settled(applied: boolean, caret: number, seq?: number, count = 1): Shown {
    if (this.ordered) {
      // Without an answer to the ops themselves they went another way, or never left.
      if (this.#answered) this.#answered = false;
      else
        for (let n = 0; n < count && this.#sent.length; n++)
          if (applied) this.#take(this.#sent.shift()!.set);
          else this.#drop();
      return this.#now(caret);
    }
    this.#answered = false;
    const same = { text: this.#local, caret, dropped: false, from: this.#local };
    if (!this.#sent.length) return same;
    for (let n = 0; n < count && this.#sent.length; n++)
      if (applied) this.#base = this.#sent.shift()!.set;
      else this.#drop();
    if (applied && seq !== undefined) this.#after = Math.max(this.#after, seq);
    const held = this.#held;
    if (held?.seq !== undefined && held.seq < this.#after) this.#held = undefined;
    // The next op goes out from what this tab made. The serve merges it, and the page shows that.
    if (this.#sent.length || !this.#held) return same;
    this.#held = undefined;
    return this.#merge(this.#base, held!.text, caret);
  }

  // The serve merges the browser's ops with `overlap: 'both'`, so the editor shows the same merge.
  #merge(from: string, remote: string, caret: number): Shown {
    const shown = this.#local;
    if (remote === from) {
      this.#base = from;
      return { text: shown, caret, dropped: false, from: shown };
    }
    const merged =
      this.#local === from
        ? { text: remote, dropped: [] }
        : textMerge.merge(from, remote, this.#local, 'both');
    const moved = caretThrough(this.#local, merged.text, caret);
    this.#base = remote;
    this.#local = merged.text;
    return { text: merged.text, caret: moved, dropped: merged.dropped.length > 0, from: shown };
  }
}

/** Where a caret at scalar `caret` in `before` lands in `after`: the caret is a one-character
 * insertion merged onto the change, so it follows the same rule as any other edit. Where the
 * change replaced the caret's place it stays at its offset, within the new text. */
export function caretThrough(before: string, after: string, caret: number): number {
  const scalars = [...before];
  const at = Math.max(0, Math.min(caret, scalars.length));
  const clamped = Math.min(at, [...after].length);
  if (before.includes(CARET) || after.includes(CARET)) return clamped;
  const marked = [...scalars.slice(0, at), CARET, ...scalars.slice(at)].join('');
  const index = [...textMerge.merge(before, after, marked).text].indexOf(CARET);
  return index < 0 ? clamped : index;
}
