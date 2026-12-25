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
 * One op is in flight at a time. The page can show that op before its save settles, so while it is
 * in flight the page's text is held, not merged; once the save settles (the binding's `edit`
 * resolves only after the page shows it) the held text is merged from the text that was sent, or,
 * for a refused op, from the old base, so the person's newer typing is never mistaken for a
 * conflict with their own sent edit.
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

export class BlockTextSync {
  /** The page text that local typing started from. */
  #base: string;
  /** The person typed in this editor (`changed`). */
  #changed = false;
  /** What the editor shows now. */
  #local: string;
  /** The op on its way, with the base it was sent with; `typed` and its `change` by now while
   * `ordered`. */
  #inflight?: { set: string; base: string; op: BlockOp; typed?: TypedChange; change: Delta };
  /** Typed since, on the page text with the op in flight. Only kept while `ordered`. */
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
  /** Where Enters that still wait for the op on its way split the text, in the order of the text
   * the editor shows (#9280). While there is one, nothing more goes out from here: the split takes
   * all that is typed. */
  #breaks: number[] = [];

  constructor(
    readonly id: string,
    text: string,
    /** A table cell's text instead of a block's: `id` is its row. */
    readonly cell?: TableCell,
    readonly page?: OrderedTexts,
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

  /** Follows the page's changes from here on, once this is the page's text as it is now. The
   * serve still converts what a cell's typing wrote, so a cell is sent as a whole. */
  #order(): boolean {
    if (this.ordered) return true;
    if (
      this.left ||
      !this.page ||
      this.cell ||
      this.#inflight ||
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
      const sent = this.#inflight;
      if (sent?.typed?.lost) return;
      sent?.typed?.since.push({ change, first });
      this.#base = applyText(this.#base, change);
      if (sent) {
        const moved = over(sent.change, change, first);
        change = over(change, sent.change, !first);
        sent.change = moved;
        sent.base = this.#base;
        sent.set = applyText(this.#base, moved);
      }
      const typing = over(this.#typing, change, first);
      this.#move(over(change, this.#typing, !first), !first);
      this.#typing = typing;
    },
    replaced: () => {
      if (this.#inflight?.typed) this.#inflight.typed.lost = true;
      else this.#take(this.#base);
    },
    sending: (op) => {
      const sent = this.#inflight;
      return sent && 'set' in op && 'set' in sent.op && op.id === this.id && op.set === sent.op.set
        ? sent.typed
        : undefined;
    },
    stored: (typed) => {
      const sent = this.#inflight;
      if (!sent || sent.typed !== typed) return;
      this.#answered = true;
      if (typed.lost || sent.set !== this.page!.text(this.id)) return this.#take(sent.set);
      this.#base = sent.set;
      this.#inflight = undefined;
    },
    dropped: (typed) => {
      if (this.#inflight?.typed !== typed) return;
      this.#answered = true;
      this.#drop();
    },
  };

  #drop() {
    const sent = this.#inflight!;
    if (sent.typed?.lost) return this.#take(this.#has(sent) ? sent.set : sent.base);
    this.#typing = compose(sent.change, this.#typing);
    this.#inflight = undefined;
  }

  /** The page's text is not `from` any more, and how it changed is not known. */
  #take(from: string) {
    const text = this.page!.text(this.id) ?? from;
    if (text !== from) {
      const merged = textMerge.merge(from, text, this.#local, 'both').text;
      this.#move(typedChange(this.#local, merged), false);
    }
    this.#base = text;
    this.#inflight = undefined;
    this.#typing = typedChange(text, this.#local);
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
    this.#breaks = this.#moved(this.#breaks);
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
  /** Whether an op is on its way. */
  get sending(): boolean {
    return this.#inflight !== undefined || this.#answered;
  }

  /** An Enter at `at` waits here for the op on its way. */
  break(at: number): void {
    this.#breaks = [...this.#breaks, at].sort((a, b) => a - b);
  }
  /** Backspace at `at` takes back the Enter that waits there; whether there was one. */
  unbreak(at: number): boolean {
    const found = this.#breaks.lastIndexOf(at);
    if (found >= 0) this.#breaks.splice(found, 1);
    return found >= 0;
  }
  get breaking(): boolean {
    return this.#breaks.length > 0;
  }
  /** The waiting Enters' places in `text`, which wait no more. */
  takeBreaks(): number[] {
    const breaks = this.#moved(this.#breaks);
    this.#breaks = [];
    return breaks;
  }
  #moved(places: readonly number[]): number[] {
    return places.map((at) =>
      this.#moves.reduce((now, { change, after }) => place(change, now, after), at),
    );
  }
  /** What is typed at a waiting Enter comes after it. The caret says where the typing was: the
   * texts alone do not, when a letter is typed next to the same one. */
  #typeOver(from: string, to: string, caret?: number) {
    if (!this.#breaks.length || from === to) return;
    const by = [...to].length - [...from].length;
    this.#breaks = this.#breaks.map((at) => {
      if (caret === undefined) return caretThrough(from, to, at);
      return at > caret - by ? at + by : Math.min(at, caret);
    });
  }

  /** The person typed: the editor now shows `text`, with the caret at `caret`. */
  typed(text: string, caret?: number): void {
    const local = this.#local;
    this.#typeOver(this.ordered ? this.#shown : local, text, caret);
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

  /** The op for typing not sent yet, or none (nothing new, or an op already on its way). `upTo` is
   * the text at an earlier moment: what was typed after it stays for the next op. */
  flush(upTo = this.#local): BlockOp | undefined {
    if (this.sending || upTo === this.#base) return undefined;
    const ordered = this.#order();
    const all = upTo === this.#local;
    const change = all ? this.#typing : typedChange(this.#base, upTo);
    const op = this.operation(upTo, this.#base);
    const typed = ordered ? { change, watcher: this.#watcher, since: [] } : undefined;
    this.#inflight = { set: upTo, base: this.#base, op, typed, change };
    this.#typing = all ? [] : typedChange(upTo, this.#local);
    if (typed) typedChanges.set(op, typed);
    return op;
  }

  /** The text of the op on its way. */
  get sent(): string | undefined {
    return this.#inflight?.set;
  }
  /** What was typed after the op on its way, which goes out next. */
  get rest(): BlockOp | undefined {
    return this.#inflight && this.#local !== this.#inflight.set
      ? this.operation(this.#local)
      : undefined;
  }

  operation(value: string, base = this.#inflight?.set ?? this.#base): BlockOp {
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
    if (this.#inflight) {
      this.#held = { text: remote, seq };
      return { text: from, caret, dropped: false, from };
    }
    const breaks = this.#breaks;
    const shown = this.#merge(this.#base, remote, caret);
    if (this.#order()) {
      this.#breaks = breaks;
      this.#shown = shown.from;
      this.#moves = [{ change: typedChange(shown.from, shown.text), after: false }];
      this.#told = 1;
    }
    return shown;
  }

  /** The op in flight settled: `applied` when the serve committed it (the page shows it from view
   * order `seq` on), not when it was refused (its typing stays local and goes in the next op). A
   * held text from a view before the commit is dropped. */
  settled(applied: boolean, caret: number, seq?: number): Shown {
    if (this.ordered) {
      // Without an answer to the op itself it went another way, or never left.
      if (this.#answered) this.#answered = false;
      else if (this.#inflight)
        if (applied) this.#take(this.#inflight.set);
        else this.#drop();
      return this.#now(caret);
    }
    this.#answered = false;
    const sent = this.#inflight;
    if (!sent) return { text: this.#local, caret, dropped: false, from: this.#local };
    this.#inflight = undefined;
    const from = applied ? sent.set : sent.base;
    if (applied && seq !== undefined) this.#after = Math.max(this.#after, seq);
    const held = this.#held;
    this.#held = undefined;
    if (held === undefined || (held.seq !== undefined && held.seq < this.#after)) {
      this.#base = from;
      return { text: this.#local, caret, dropped: false, from: this.#local };
    }
    return this.#merge(from, held.text, caret);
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
    this.#breaks = this.#breaks.map((at) => caretThrough(this.#local, merged.text, at));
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
