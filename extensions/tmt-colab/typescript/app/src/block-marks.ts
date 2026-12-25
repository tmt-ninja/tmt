import { textMerge } from '@tmt/colab-client';
import type { BlockOp, TextMark } from './block-model.js';
import { autolinks, isFlag, type Mark, richFromRuns } from './blocks.js';
import { inlineMarkdown, moved } from './block-markdown.js';

/** One character's marks: a flag mark as `true`, a valued mark as its value. */
type CharMarks = Partial<Record<TextMark, unknown>>;

const perChar = (text: string, marks: readonly Mark[] = []): CharMarks[] => {
  const chars: CharMarks[] = Array.from(text, () => ({}));
  for (const mark of marks)
    for (let at = mark.from; at < Math.min(mark.to, chars.length); at++)
      chars[at]![mark.mark] = mark.value ?? true;
  return chars;
};
// The fold's own canonical form: maximal runs, ordered as the serve projects them.
const canonical = (text: string, chars: CharMarks[]): Mark[] =>
  richFromRuns(Array.from(text, (insert, at) => ({ insert, attributes: chars[at] }))).marks;

/**
 * Marks on scalar offsets as the serve keeps them when a whole-text op turns `before` into `after`
 * (#6005): an unchanged character keeps its marks, a new one has none (`blocks::text::splice`).
 */
export function marksThrough(before: string, after: string, marks: readonly Mark[] = []): Mark[] {
  if (!marks.length || before === after) return [...marks];
  const chars = perChar(before, marks);
  for (const hunk of textMerge.hunks([...before], [...after]).reverse())
    chars.splice(hunk.from, hunk.to - hunk.from, ...Array.from(hunk.text, () => ({})));
  return canonical(after, chars);
}

/** A whole-text edit from `before` to `after` as the serve applies one that asks for `markdown`
 * and `autolink` (#7218, #7202): the marks kept through the edit, then the inline Markdown that
 * touches the written text converted, then the bare URLs it wrote linked. Returns the text, which
 * loses the delimiters it converted, with its marks. */
export function inlinedThrough(
  before: string,
  after: string,
  marks: readonly Mark[] = [],
  ask: { markdown?: boolean; autolink?: boolean },
): { text: string; marks: Mark[] } {
  let out = marksThrough(before, after, marks);
  let text = after;
  let written: [number, number][] = [];
  let shift = 0;
  for (const hunk of textMerge.hunks([...before], [...after])) {
    const length = Array.from(hunk.text).length;
    written.push([hunk.from + shift, hunk.from + shift + length]);
    shift += length - (hunk.to - hunk.from);
  }
  if (ask.markdown) {
    const converted = inlineMarkdown(text, out, written);
    text = converted.s;
    out = converted.marks;
    written = written.map(([from, to]) => [
      moved(converted.converted, from),
      moved(converted.converted, to),
    ]);
  }
  if (ask.autolink)
    for (const link of autolinks(text, out))
      if (written.some(([from, to]) => from < to && link.from < to && link.to > from))
        out = formatMarks(text, out, { ...link, mark: 'link' });
  return { text, marks: out };
}

/** `mark` set on scalar `from..to` (`value` `false` or `null` clears it), as a `format` op applies:
 * the range must be inside the text and not empty, or the serve refuses the batch. */
export function formatMarks(
  text: string,
  marks: readonly Mark[] = [],
  format: { from: number; to: number; mark: TextMark; value: unknown },
): Mark[] {
  const chars = perChar(text, marks);
  if (!(format.from < format.to && format.to <= chars.length))
    throw new Error(`${format.from}..${format.to} is outside the text`);
  for (let at = format.from; at < format.to; at++)
    if (format.value === false || format.value === null) delete chars[at]![format.mark];
    else chars[at]![format.mark] = format.value;
  return canonical(text, chars);
}

/** Whether every character of `from..to` carries `mark` (with `value`, when given). */
export function marked(
  marks: readonly Mark[] = [],
  from: number,
  to: number,
  mark: TextMark,
  value?: unknown,
): boolean {
  if (from >= to) return false;
  let at = from;
  for (const run of marks)
    if (
      run.mark === mark &&
      run.from <= at &&
      run.to > at &&
      (value === undefined || run.value === value)
    )
      at = run.to;
  return at >= to;
}

/**
 * The `format` ops that give typed characters the marks of the text they were typed into, as the
 * editor draws them (Lexical types into the text node at the caret): an insertion takes the marks
 * of the character before it (the first one at the start), a replacement those of the first
 * character it replaced. A link grows only from inside: at its start or end the insertion is plain
 * (#9262). An insertion at `plainAt` (in `before`), where a typed Markdown
 * conversion closed a construct (#7218), takes none. Offsets are in `after`, the text the op beside
 * them sets.
 */
export function typedMarks(
  id: string,
  before: string,
  after: string,
  marks: readonly Mark[] = [],
  plainAt?: number,
): BlockOp[] {
  if (!marks.length) return [];
  const chars = perChar(before, marks);
  const ops: BlockOp[] = [];
  let shift = 0;
  for (const hunk of textMerge.hunks([...before], [...after])) {
    const added = [...hunk.text].length;
    const from = hunk.from + shift;
    shift += added - (hunk.to - hunk.from);
    if (!added || (hunk.from === hunk.to && hunk.from === plainAt)) continue;
    const inserted = hunk.from === hunk.to;
    const source = chars[inserted ? Math.max(0, hunk.from - 1) : hunk.from] ?? {};
    const inLink = !inserted || (hunk.from > 0 && chars[hunk.from]?.link === source.link);
    for (const [mark, value] of Object.entries(source) as [TextMark, unknown][])
      if (mark !== 'link' || inLink)
        ops.push({ op: 'text', id, format: { from, to: from + added, mark, value } });
  }
  return ops;
}

/** `marks` of `before` on `after`, a text typed from it: as `typedMarks` stores them. */
export function marksTyped(
  before: string,
  after: string,
  marks: readonly Mark[] = [],
): readonly Mark[] {
  if (before === after || !marks.length) return marks;
  return typedMarks('', before, after, marks).reduce(
    (now, op) => ('format' in op && op.format ? formatMarks(after, now, op.format) : now),
    marksThrough(before, after, marks),
  );
}

/** What gives block `id` another text with its marks: `to` in place of `from`. */
export function replaceText(
  id: string,
  from: { readonly text: string; readonly marks?: readonly Mark[] },
  to: { readonly text: string; readonly marks?: readonly Mark[] },
): BlockOp[] {
  const end = [...to.text].length;
  // The letters that stay keep their marks, which the other text may not have.
  const gone = end ? new Set((from.marks ?? []).map(({ mark }) => mark)) : [];
  return [
    ...(from.text === to.text
      ? []
      : [{ op: 'text', id, set: to.text, base: from.text, overlap: 'both' } as const]),
    ...Array.from(gone, (mark): BlockOp => ({
      op: 'text',
      id,
      format: { from: 0, to: end, mark, value: isFlag(mark) ? false : null },
    })),
    ...markOps(id, to.marks, 0, end, 0),
  ];
}

/** The `format` ops that turn the marks `now` of `text` into `to`; none where they agree. */
export function markChanges(
  id: string,
  text: string,
  now: readonly Mark[] = [],
  to: readonly Mark[] = [],
): BlockOp[] {
  const is = perChar(text, now);
  const want = perChar(text, to);
  return [...new Set([...now, ...to].map(({ mark }) => mark))].flatMap((mark) => {
    const ops: BlockOp[] = [];
    let run: { from: number; to: number; mark: TextMark; value: unknown } | undefined;
    is.forEach((chars, at) => {
      const value = want[at]![mark] ?? (isFlag(mark) ? false : null);
      if ((chars[mark] ?? (isFlag(mark) ? false : null)) === value) return;
      if (run?.to === at && run.value === value) run.to++;
      else ops.push({ op: 'text', id, format: (run = { from: at, to: at + 1, mark, value }) });
    });
    return ops;
  });
}

/** `format` ops that set `marks` on `id`, each clipped to `from..to` and moved by `by`: the marks
 * of text that moves to another block (Enter's rest, Backspace's join). */
export function markOps(
  id: string,
  marks: readonly Mark[] = [],
  from: number,
  to: number,
  by: number,
): BlockOp[] {
  return marks
    .filter((run) => run.from < to && run.to > from)
    .map((run) => ({
      op: 'text',
      id,
      format: {
        from: Math.max(run.from, from) + by,
        to: Math.min(run.to, to) + by,
        mark: run.mark,
        value: run.value ?? true,
      },
    }));
}
