import { requireValue } from '@tmt/colab-client';
import { richFromRuns, type BlockEntry, type Mark, type RichText, type Run } from './blocks.js';
import { validateProjection, type Projection } from './fold-protocol.js';

/**
 * The rules of ordered changes (#8101), as `delta.go` and `page_change.go` have them: both run
 * `page-change-v1.json`. See "The page store" in colab-v1.md. Lengths count Unicode scalar values.
 */

/** One step through a text: keep `k`, delete `d` or insert `i`. */
export interface Step {
  readonly k?: number;
  readonly d?: number;
  readonly i?: string;
}
/** One change of a text. What follows the last step stays. */
export type Delta = readonly Step[];

export interface TextFormat {
  readonly from: number;
  readonly to: number;
  readonly mark: string;
  readonly value: unknown;
}
/** One operation of a change that this tab sends. */
export interface PageOp {
  readonly id?: string;
  readonly cell?: string;
  readonly text?: Delta;
  readonly format?: TextFormat;
  readonly version?: number;
  readonly edit?: Record<string, unknown>;
}
/** One operation as the page's owner made it: a text change, a whole part, or a block that left. */
export interface AppliedOp {
  readonly id: string;
  readonly cell?: string;
  readonly text?: Delta;
  readonly format?: TextFormat;
  readonly put?: unknown;
  readonly moves?: Readonly<Record<string, Delta>>;
  readonly gone?: boolean;
  readonly hidden?: boolean;
}
export interface AppliedChange {
  readonly revision: number;
  readonly writer?: string;
  readonly number?: number;
  readonly ops: readonly AppliedOp[];
}
export interface PageContent {
  readonly html: string;
  readonly meta: Readonly<Record<string, unknown>>;
  readonly blocks: Readonly<Record<string, BlockEntry>>;
}

export const scalars = (text: string) => {
  let count = 0;
  for (const _ of text) count++;
  return count;
};

class Steps {
  readonly list: { k?: number; d?: number; i?: string }[] = [];
  add(step: Step) {
    const last = this.list.at(-1);
    if (step.k) {
      if (last?.k) last.k += step.k;
      else this.list.push({ k: step.k });
    } else if (step.d) {
      if (last?.d) last.d += step.d;
      else this.list.push({ d: step.d });
    } else if (step.i) {
      if (last?.i) last.i += step.i;
      else this.list.push({ i: step.i });
    }
  }
  /** Without a last step that only keeps, so that one change has one form. */
  done(): Delta {
    while (this.list.at(-1)?.k) this.list.pop();
    return this.list;
  }
}

/** Walks a change, a part of a step at a time. */
class Walk {
  #at = 0;
  #done = 0;
  constructor(readonly steps: Delta) {}
  get step(): Step | undefined {
    const step = this.steps[this.#at];
    if (!step || step.i) return step;
    return step.k ? { k: step.k - this.#done } : { d: step.d! - this.#done };
  }
  /** Passes `n` of the step, or a whole insertion. */
  take(n: number) {
    const step = this.steps[this.#at]!;
    this.#done += n;
    if (step.i || this.#done === (step.k ?? 0) + (step.d ?? 0)) {
      this.#at++;
      this.#done = 0;
    }
  }
}
const length = (step: Step) => (step.k ?? 0) + (step.d ?? 0);

/** Moves `change`, made beside `other` on the same text, to after `other`. `first` says whose
 * insertion comes first where both insert at one place. */
export function over(change: Delta, other: Delta, first: boolean): Delta {
  const out = new Steps();
  const a = new Walk(change);
  const b = new Walk(other);
  for (;;) {
    const x = a.step;
    const y = b.step;
    if (x?.i && (first || !y?.i)) {
      out.add(x);
      a.take(0);
      continue;
    }
    if (y?.i) {
      out.add({ k: scalars(y.i) });
      b.take(0);
      continue;
    }
    if (!x) return out.done();
    const n = y ? Math.min(length(x), length(y)) : length(x);
    if (y) b.take(n);
    a.take(n);
    if (y?.d) continue; // it is gone, whatever this change did with it
    out.add(x.d ? { d: n } : { k: n });
  }
}

/** One change that does `first` and then `next`. */
export function compose(first: Delta, next: Delta): Delta {
  const out = new Steps();
  const a = new Walk(first);
  const b = new Walk(next);
  let rest: string[] | undefined; // of the insertion of `first` that `next` walks through
  for (;;) {
    const y = b.step;
    if (y?.i) {
      out.add(y);
      b.take(0);
      continue;
    }
    const x = a.step;
    if (x?.d) {
      out.add(x);
      a.take(x.d);
      continue;
    }
    if (x?.i) {
      rest ??= [...x.i];
      const n = y ? Math.min(rest.length, length(y)) : rest.length;
      if (!y?.d) out.add({ i: rest.slice(0, n).join('') });
      rest = rest.slice(n);
      if (y) b.take(n);
      if (!rest.length) {
        rest = undefined;
        a.take(0);
      }
      continue;
    }
    if (!y) {
      if (!x) return out.done();
      out.add(x);
      a.take(x.k!);
      continue;
    }
    const n = x ? Math.min(x.k!, length(y)) : length(y);
    if (x) a.take(n);
    b.take(n);
    out.add(y.d ? { d: n } : { k: n });
  }
}

/** Where a position goes. An insertion exactly there pushes it on when `after` is set. */
export function place(change: Delta, at: number, after: boolean): number {
  let from = 0;
  let to = 0;
  for (const step of change) {
    if (step.i) {
      if (from < at || (from === at && after)) to += scalars(step.i);
    } else if (step.k) {
      if (from + step.k > at) return to + at - Math.min(from, at);
      from += step.k;
      to += step.k;
    } else {
      if (from + step.d! > at) return to; // inside what was deleted
      from += step.d!;
    }
  }
  return to + Math.max(at - from, 0);
}

/** The text after a change. One that does not fit the text is a mistake, never cut to fit. */
export function applyText(text: string, change: Delta): string {
  const from = [...text];
  const out: string[] = [];
  let at = 0;
  for (const step of change) {
    if (step.i) out.push(step.i);
    else {
      requireValue(at + length(step) <= from.length);
      if (step.k) out.push(from.slice(at, at + step.k).join(''));
      at += length(step);
    }
  }
  out.push(from.slice(at).join(''));
  return out.join('');
}

/** The one change that typing made between two texts of an editor. */
export function typedChange(from: string, to: string): Delta {
  const a = [...from];
  const b = [...to];
  let start = 0;
  while (start < a.length && start < b.length && a[start] === b[start]) start++;
  let end = 0;
  while (
    end < a.length - start &&
    end < b.length - start &&
    a[a.length - end - 1] === b[b.length - end - 1]
  )
    end++;
  const out = new Steps();
  out.add({ k: start });
  out.add({ d: a.length - start - end });
  out.add({ i: b.slice(start, b.length - end).join('') });
  return out.done();
}

type Attributes = Record<string, unknown>;

/** Every character of a text with its marks. */
function characters(text: RichText): Run[] {
  const runs: Run[] = [...text.s].map((insert) => ({ insert }));
  for (const mark of text.marks)
    for (let at = mark.from; at < mark.to; at++) {
      const run = runs[at]!;
      run.attributes = { ...run.attributes, [mark.mark]: (mark as Mark).value ?? true };
    }
  return runs;
}

function changeRich(text: RichText, change: Delta): RichText {
  if (!text.marks.length) return { s: applyText(text.s, change), marks: [] };
  const from = characters(text);
  const out: Run[] = [];
  let at = 0;
  for (const step of change) {
    if (step.i) out.push({ insert: step.i });
    else {
      requireValue(at + length(step) <= from.length);
      if (step.k) out.push(...from.slice(at, at + step.k));
      at += length(step);
    }
  }
  out.push(...from.slice(at));
  return richFromRuns(out);
}

function formatRich(text: RichText, { from, to, mark, value }: TextFormat): RichText {
  const runs = characters(text);
  requireValue(from >= 0 && to <= runs.length);
  for (const run of runs.slice(from, to)) {
    const attributes: Attributes = { ...run.attributes };
    if (value === false || value === null) delete attributes[mark];
    else attributes[mark] = value;
    run.attributes = attributes;
  }
  return richFromRuns(runs);
}

/** The page after one change of its owner. Parts that the change leaves alone stay the same
 * objects, so what draws them can tell. */
export function applyChange(page: PageContent, change: AppliedChange): PageContent {
  let { html, meta } = page;
  const blocks: Record<string, BlockEntry> = { ...page.blocks };
  for (const op of change.ops) {
    if (op.hidden) continue;
    if (op.gone) delete blocks[op.id];
    else if (op.put !== undefined) {
      if (op.id === 'html') html = op.put as string;
      else if (op.id === 'meta') meta = op.put as PageContent['meta'];
      else blocks[op.id] = op.put as BlockEntry;
    } else {
      const block = blocks[op.id];
      requireValue(block !== undefined);
      const change = (text: RichText) =>
        op.text ? changeRich(text, op.text) : formatRich(text, op.format!);
      blocks[op.id] = op.cell
        ? {
            ...block,
            cells: {
              ...block.cells,
              [op.cell]: change(block.cells?.[op.cell] ?? { s: '', marks: [] }),
            },
          }
        : { ...block, text: change(block.text!) };
    }
  }
  return { html, meta, blocks };
}

/** Moves operations over one applied one, and that one over them. */
export function rebase(
  ops: readonly PageOp[],
  theirs: AppliedOp,
  first: boolean,
): { ops: readonly PageOp[]; theirs: AppliedOp } {
  const moves: Record<string, Delta> = theirs.text
    ? { [theirs.cell ?? '']: theirs.text }
    : { ...theirs.moves };
  if (!Object.keys(moves).length) return { ops, theirs };
  const moved = ops.map((op) => {
    const move = moves[op.cell ?? ''];
    if (op.id !== theirs.id || !move?.length) return op;
    if (op.text) {
      moves[op.cell ?? ''] = over(move, op.text, !first);
      return { ...op, text: over(op.text, move, first) };
    }
    if (op.format)
      return {
        ...op,
        format: {
          ...op.format,
          from: place(move, op.format.from, true),
          to: place(move, op.format.to, false),
        },
      };
    return op;
  });
  return {
    ops: moved,
    theirs: theirs.text ? { ...theirs, text: moves[theirs.cell ?? '']! } : { ...theirs, moves },
  };
}

/** The page as the rest of the app takes it. */
export function projectionOf({ html, meta, blocks }: PageContent): Projection {
  const { title, ...fields } = meta;
  return {
    ...fields,
    source: html,
    title: typeof title === 'string' ? title : '',
    blocks: blocks as Record<string, BlockEntry>,
  } as Projection;
}

/** A whole page from the serve, checked as any other content. */
export function admitPage(value: unknown): PageContent {
  requireValue(!!value && typeof value === 'object');
  const page = value as PageContent;
  requireValue(
    typeof page.html === 'string' &&
      !!page.meta &&
      page.meta.pageType === 'blocks' &&
      !!page.blocks,
  );
  validateProjection(projectionOf(page));
  return page;
}
