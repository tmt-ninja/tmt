import { textMerge, type attachment } from '@tmt/colab-client';
import { typedMarks } from './block-marks.js';
import type { BlockOp, BlockRecord } from './block-model.js';
import { inverseOps, placedNow, placesFor } from './block-ops.js';
import { BlockTree } from './block-tree.js';

/** How many gestures ⌘Z can take back. */
export const UNDO_DEPTH = 100;
/** A pause this long ends a typing run, so one ⌘Z takes back what was typed since (#6742). */
export const RUN_PAUSE_MS = 1000;
/** A typing run also ends after this many characters changed: about a paragraph, never three. */
export const RUN_SCALARS = 200;

/** One block's typing, or one table cell's (`cell`, with the row as `id`), from the text it
 * started from (`before`, whose text is `base`) to `set`. */
interface Run {
  readonly id: string;
  readonly cell?: { readonly table: string; readonly column: string };
  readonly before: BlockRecord;
  readonly base: string;
  set: string;
  open: boolean;
  /** The step that made the block and that the typing belongs to (#9057): typing over selected
   * blocks. One undo takes back the step with everything typed since. */
  readonly start?: { readonly ops: readonly BlockOp[]; readonly inverse: BlockOp[] };
}

/** Typing sent: a block's whole text, or a cell's. */
export type Typed =
  | { readonly op: 'text'; readonly id: string; readonly set: string; readonly base: string }
  | {
      readonly op: 'table';
      readonly id: string;
      readonly action: 'set-cell';
      readonly row: string;
      readonly column: string;
      readonly text: string;
      readonly base?: string;
    };
/** The text of each block a step names, as the step found it or left it. */
type Texts = ReadonlyMap<string, string>;
export type Entry = {
  ops: BlockOp[];
  inverse: BlockOp[];
  run?: Run;
  before?: Texts;
  after?: Texts;
  /** The order under each parent that the step moved blocks to or from. */
  places?: ReadonlyMap<string, readonly string[]>;
  /** What the step changed in the page's list of files, and what takes that back (#9447). */
  listing?: Listing;
};
interface Listing {
  readonly change: attachment.DocumentChange;
  readonly inverse: attachment.DocumentChange;
}

const NO_PLACES: ReadonlyMap<string, readonly string[]> = new Map();

/** The texts `ops` change or mark, before them and after them. */
function texts(tree: BlockTree, ops: readonly BlockOp[]): { before: Texts; after: Texts } {
  const before = new Map(ops.map(({ id }) => [id, tree.get(id)?.text ?? '']));
  const after = new Map(before);
  for (const op of ops)
    if (op.op === 'insert') after.set(op.id, op.text ?? '');
    else if (op.op === 'text' && 'set' in op) after.set(op.id, op.set);
  return { before, after };
}

/**
 * A recorded step's `ops` for the page as it is now (#9050). They were made for the texts in
 * `from`; others may have typed there since. Each text op takes only this tab's own characters, and
 * each mark lands on the characters it was made for, wherever they are now. A text nobody else
 * changed keeps its op as recorded.
 */
function rebased(ops: readonly BlockOp[], from: Texts | undefined, tree: BlockTree): BlockOp[] {
  /** `text` as the step expects it, `now` as it is, `placed` where its characters are in `now`. */
  type At = { text: string; now: string; placed?: (number | undefined)[] };
  const blocks = new Map<string, At>();
  const at = (id: string, text: string): At => {
    const known = blocks.get(id);
    if (known?.text === text) return known;
    const now = tree.get(id)?.text ?? text;
    return {
      text,
      now,
      ...(now !== text && { placed: textMerge.mergeOwn(text, now, text).placed }),
    };
  };
  return ops.flatMap((op): BlockOp[] => {
    if (op.op === 'insert') {
      blocks.set(op.id, at(op.id, op.text ?? ''));
      return [op];
    }
    if (op.op === 'table' && op.action === 'set-cell' && op.base !== undefined) {
      const row = tree.get(op.row);
      const now = row?.cells?.[op.column] ?? '';
      if (!row || now === op.base) return [op];
      const { text } = textMerge.mergeOwn(op.base, now, op.text);
      return text === now ? [] : [{ ...op, text, base: now }];
    }
    if (op.op !== 'text') return [op];
    if ('set' in op) {
      const { now } = at(op.id, op.base);
      if (now === op.base) {
        blocks.set(op.id, { text: op.set, now: op.set });
        return [op];
      }
      const { text, placed } = textMerge.mergeOwn(op.base, now, op.set);
      blocks.set(op.id, { text: op.set, now: text, placed });
      return text === now ? [] : [{ ...op, set: text, base: now }];
    }
    if (!('format' in op)) return [op];
    const text = blocks.get(op.id)?.text ?? from?.get(op.id);
    const placed = text === undefined ? undefined : at(op.id, text).placed;
    if (!placed) return [op];
    const parts: { from: number; to: number }[] = [];
    for (const to of placed.slice(op.format.from, op.format.to)) {
      if (to === undefined) continue;
      const last = parts.at(-1);
      if (last?.to === to) last.to++;
      else parts.push({ from: to, to: to + 1 });
    }
    return parts.map((part) => ({ ...op, format: { ...op.format, ...part } }));
  });
}

/** How many characters differ between `a` and `b`, after their common start and end. */
function changed(a: string, b: string): number {
  const x = [...a];
  const y = [...b];
  let start = 0;
  while (start < x.length && start < y.length && x[start] === y[start]) start++;
  let end = 0;
  while (
    end < x.length - start &&
    end < y.length - start &&
    x[x.length - 1 - end] === y[y.length - 1 - end]
  )
    end++;
  return x.length - start - end + (y.length - start - end);
}

/** The run as a step: its whole text from where it started with the marks the typed text took,
 * and the text back as it was, with its marks. */
function runEntry(run: Run): { ops: BlockOp[]; inverse: BlockOp[] } {
  if (run.start) {
    const { ops, inverse } = run.start;
    return {
      ops: ops.map((op) =>
        op.op === 'insert' && op.id === run.id ? { ...op, text: run.set } : op,
      ),
      inverse,
    };
  }
  if (run.cell) {
    // A cell is plain text: its whole text, and back.
    const cell = (text: string, base: string): BlockOp => ({
      op: 'table',
      id: run.cell!.table,
      action: 'set-cell',
      row: run.id,
      column: run.cell!.column,
      text,
      base,
      overlap: 'both',
    });
    return { ops: [cell(run.set, run.base)], inverse: [cell(run.base, run.set)] };
  }
  const text: BlockOp = { op: 'text', id: run.id, set: run.set, base: run.base, overlap: 'both' };
  return {
    ops: [text, ...typedMarks(run.id, run.base, run.set, run.before.marks)],
    inverse: inverseOps(new BlockTree([run.before]), [text]),
  };
}

/**
 * This tab's undo and redo of its own gestures (#6005): each entry is one gesture's ops and the
 * ops that take it back, made from the tree it was applied to. Undo sends the inverse as a new
 * batch, moved to where its text is by then (`rebased`), so it merges with whatever others wrote
 * meanwhile; it never rewinds another writer's change. A new gesture clears redo.
 */
export class BlockHistory {
  readonly #undo: Entry[] = [];
  readonly #redo: Entry[] = [];
  /** Called when a new step is the latest, which ⌘Z takes back first. */
  onStep?: () => void;

  /** Record a gesture just sent, with the tree it was made from. No ops records nothing. It ends
   * the typing run before it. `inverse` replaces the derived one for a gesture whose marks stay on
   * text it keeps (a typed Markdown conversion, #7218). */
  record(
    before: BlockTree,
    ops: readonly BlockOp[],
    inverse = inverseOps(before, ops),
    listing?: Listing,
  ) {
    if (!ops.length) return;
    const places = placesFor(before, [...ops, ...inverse]);
    this.#push({
      ops: [...ops],
      inverse,
      places,
      ...texts(before, ops),
      ...(listing && { listing }),
    });
  }
  /**
   * Typing just sent in one block or one table cell (#6742): `before` is the block (the row, for a
   * cell) as it was when that text was its page text (the op's base). It joins the open run of the
   * same block or cell, so one ⌘Z takes back a run, not a keystroke; a `fresh` run (after a pause),
   * another block or cell, another gesture in between, a change by someone else in between (the
   * base moved), or a run past `RUN_SCALARS` starts a new step.
   */
  typing(before: BlockRecord, op: Typed, fresh: boolean) {
    const cell = op.op === 'table' ? { table: op.id, column: op.column } : undefined;
    const id = op.op === 'table' ? op.row : op.id;
    const set = op.op === 'table' ? op.text : op.set;
    const base = op.op === 'table' ? (op.base ?? before.cells?.[op.column] ?? '') : op.base;
    const top = this.#undo.at(-1);
    const run = top?.run;
    if (
      top &&
      run?.open &&
      !fresh &&
      run.id === id &&
      run.cell?.table === cell?.table &&
      run.cell?.column === cell?.column &&
      run.set === base &&
      changed(run.base, set) <= RUN_SCALARS
    ) {
      run.set = set;
      Object.assign(top, runEntry(run));
      this.#redo.length = 0;
      // Letters that were typed and deleted again are no step: ⌘Z would seem to do nothing.
      if (set === run.base && !run.start) this.#undo.pop();
      return;
    }
    const next: Run = { id, ...(cell && { cell }), before, base, set, open: true };
    this.#push({ ...runEntry(next), run: next });
  }
  /** Record a gesture that inserts `block` with its first typed text: what is typed into it next
   * joins this step (#9057). */
  replaced(before: BlockTree, ops: readonly BlockOp[], block: BlockRecord) {
    const text = block.text ?? '';
    const start = { ops, inverse: inverseOps(before, ops) };
    const run: Run = { id: block.id, before: block, base: text, set: text, open: true, start };
    this.#push({ ...runEntry(run), run });
  }
  #push(entry: Entry) {
    const top = this.#undo.at(-1);
    if (top?.run) top.run.open = false;
    this.#undo.push(entry);
    if (this.#undo.length > UNDO_DEPTH) this.#undo.shift();
    this.#redo.length = 0;
    this.onStep?.();
  }
  canUndo(): boolean {
    return this.#undo.length > 0;
  }
  canRedo(): boolean {
    return this.#redo.length > 0;
  }
  /** What the next undo or redo changes in the page's list of files. */
  listing(direction: 'undo' | 'redo'): attachment.DocumentChange | undefined {
    return direction === 'undo'
      ? this.#undo.at(-1)?.listing?.inverse
      : this.#redo.at(-1)?.listing?.change;
  }
  /** The latest gesture, for `undo` to take back a little later: what is typed until then is a
   * gesture of its own. */
  take(): Entry | undefined {
    return this.#undo.pop();
  }
  /** The ops that take the latest gesture back on the page as it is in `tree`, or nothing to undo. */
  undo(tree: BlockTree, entry = this.take()): BlockOp[] | undefined {
    if (!entry) return undefined;
    if (entry.run) entry.run.open = false;
    this.#redo.push(entry);
    return placedNow(tree, rebased(entry.inverse, entry.after, tree), entry.places ?? NO_PLACES);
  }
  /** The ops that make the latest undone gesture again on the page as it is in `tree`. */
  redo(tree: BlockTree): BlockOp[] | undefined {
    const entry = this.#redo.pop();
    if (!entry) return undefined;
    this.#undo.push(entry);
    return placedNow(tree, rebased(entry.ops, entry.before, tree), entry.places ?? NO_PLACES);
  }
}
