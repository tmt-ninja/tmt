/**
 * Inline Markdown in written text (#7218): the one rule the serve applies to an op with
 * `markdown: true` and the browser applies to typed and pasted text. Mirrors `blocks/markdown.rs`;
 * `blocks-v1.json` (`markdown`) holds the shared cases.
 *
 * - `**bold**`, `*italic*`, `_italic_`, `~~strike~~` and `` `code` `` (code content is literal).
 * - `[text](url)` when the URL passes the link rule, and the Pandoc span `[text]{.class ...}` with
 *   `.underline`, `.color-<name>` and `.highlight-<name>` (a palette name), each kind once.
 * - A delimiter run counts only at its exact length (1 for `*`, `_` and a backtick; 2 for `**` and
 *   `~~`), and a closer matches its opener's run. An opener is followed by a non-space and a closer
 *   is preceded by one; `_` never opens or closes inside a word. Nothing crosses a line feed.
 * - `\` before one of ``\ * _ ` ~ [ ] { } ( ) > -`` keeps that character literal.
 *
 * Only a construct with a character in a written span converts, and none under a `code` mark, so
 * literal asterisks in text a writer did not write stay as they are. Offsets count scalar values.
 */
import { PALETTE, richFromRuns, validMarkValue, type Mark } from './blocks.js';

type MarkName = Mark['mark'];
type Span = readonly [from: number, to: number];
/** One construct: its source extent, the ranges it removes and the marks it sets (source offsets). */
interface Node {
  from: number;
  to: number;
  removed: Span[];
  marks: { from: number; to: number; mark: MarkName; value?: string }[];
  children: Node[];
}

const ESCAPABLE = new Set(['\\', '*', '_', '`', '~', '[', ']', '{', '}', '(', ')', '>', '-']);
/** Rust's `char::is_whitespace` (Unicode White_Space), which `\s` is not: it takes U+FEFF. */
const SPACE = /[\t\n\v\f\r \u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]/u;
/** Rust's `char::is_alphanumeric`. */
const WORD = /[\p{Alphabetic}\p{N}]/u;

/** What converting the written constructs does: the source ranges to remove (ascending, disjoint)
 * and the marks to add, on the text as it is once they are removed. */
export interface Converted {
  removed: Span[];
  marks: Mark[];
}

/** Where a source offset ends up once the removed ranges are gone. */
export function moved(converted: Converted, at: number): number {
  return (
    at -
    converted.removed.reduce((sum, [from, to]) => sum + Math.max(0, Math.min(to, at) - from), 0)
  );
}

const run = (chars: string[], at: number, end: number): number => {
  let n = 0;
  while (at + n < end && chars[at + n] === chars[at]) n += 1;
  return n;
};

function codeClose(chars: string[], open: number, end: number): number | undefined {
  if (run(chars, open, end) !== 1) return undefined;
  let at = open + 1;
  while (at < end) {
    if (chars[at] === '`') {
      const n = run(chars, at, end);
      if (n === 1 && at > open + 1) return at;
      at += n;
    } else at += 1;
  }
  return undefined;
}

/** The offset just past a code span or escape that starts at `at`, if one does. */
function skip(chars: string[], at: number, end: number): number | undefined {
  if (chars[at] === '\\' && at + 1 < end && ESCAPABLE.has(chars[at + 1]!)) return at + 2;
  if (chars[at] === '`') {
    const close = codeClose(chars, at, end);
    return close === undefined ? undefined : close + 1;
  }
  return undefined;
}

const word = (char: string | undefined) => char !== undefined && WORD.test(char);

function pairMark(char: string, len: number): MarkName | undefined {
  if ((char === '*' || char === '_') && len === 1) return 'italic';
  if (char === '*' && len === 2) return 'bold';
  if (char === '~' && len === 2) return 'strike';
  return undefined;
}

function pairClose(chars: string[], open: number, len: number, end: number): number | undefined {
  const char = chars[open]!;
  let at = open + len;
  while (at < end) {
    const next = skip(chars, at, end);
    if (next !== undefined) {
      at = next;
      continue;
    }
    if (chars[at] !== char) {
      at += 1;
      continue;
    }
    const found = run(chars, at, end);
    const flanked = !SPACE.test(chars[at - 1]!) && (char !== '_' || !word(chars[at + found]));
    if (found === len && at > open + len && flanked) return at;
    at += found;
  }
  return undefined;
}

/** The `]` that closes a bracket opened at `open`, skipping escapes and code spans. */
function bracketMid(chars: string[], open: number, end: number): number | undefined {
  let at = open + 1;
  while (at < end) {
    const next = skip(chars, at, end);
    if (next !== undefined) {
      at = next;
      continue;
    }
    if (chars[at] === ']') return at > open + 1 ? at : undefined;
    if (chars[at] === '[') return undefined;
    at += 1;
  }
  return undefined;
}

/** `(url)` after `]`: balanced parentheses, no space, and the link rule. */
function linkTail(chars: string[], mid: number, end: number): [number, Node['marks']] | undefined {
  let depth = 0;
  for (let at = mid + 2; at < end; at++) {
    const char = chars[at]!;
    if (char === '(') depth += 1;
    else if (char === ')' && depth === 0) {
      const url = chars.slice(mid + 2, at).join('');
      return validMarkValue('link', url)
        ? [at, [{ from: 0, to: 0, mark: 'link', value: url }]]
        : undefined;
    } else if (char === ')') depth -= 1;
    else if (SPACE.test(char) || /\p{Cc}/u.test(char)) return undefined;
  }
  return undefined;
}

/** `{.class ...}` after `]`: one or more of the span classes, each kind at most once. */
function spanTail(chars: string[], mid: number, end: number): [number, Node['marks']] | undefined {
  let close = mid + 2;
  while (close < end && chars[close] !== '}') close += 1;
  if (close >= end) return undefined;
  const marks: Node['marks'] = [];
  for (const name of chars
    .slice(mid + 2, close)
    .join('')
    .split(' ')
    .filter(Boolean)) {
    if (!name.startsWith('.')) return undefined;
    const klass = name.slice(1);
    let mark: Node['marks'][number];
    if (klass === 'underline') mark = { from: 0, to: 0, mark: 'underline' };
    else {
      const [kind, hue] = klass.startsWith('color-')
        ? (['color', klass.slice(6)] as const)
        : klass.startsWith('highlight-')
          ? (['highlight', klass.slice(10)] as const)
          : [undefined, ''];
      if (!kind || !(PALETTE as readonly string[]).includes(hue)) return undefined;
      mark = { from: 0, to: 0, mark: kind, value: hue };
    }
    if (marks.some((seen) => seen.mark === mark.mark)) return undefined;
    marks.push(mark);
  }
  return marks.length ? [close, marks] : undefined;
}

/** The constructs in `[from, end)`, one line, left to right. */
function parse(chars: string[], from: number, end: number): Node[] {
  const nodes: Node[] = [];
  let at = from;
  while (at < end) {
    const char = chars[at]!;
    if (char === '\\' && at + 1 < end && ESCAPABLE.has(chars[at + 1]!)) {
      nodes.push({ from: at, to: at + 2, removed: [[at, at + 1]], marks: [], children: [] });
      at += 2;
      continue;
    }
    if (char === '`') {
      const close = codeClose(chars, at, end);
      if (close === undefined) at += run(chars, at, end);
      else {
        nodes.push({
          from: at,
          to: close + 1,
          removed: [
            [at, at + 1],
            [close, close + 1],
          ],
          marks: [{ from: at + 1, to: close, mark: 'code' }],
          children: [],
        });
        at = close + 1;
      }
      continue;
    }
    if (char === '[') {
      const mid = bracketMid(chars, at, end);
      const opener = mid === undefined || mid + 1 >= end ? undefined : chars[mid + 1];
      const tail =
        opener === '('
          ? linkTail(chars, mid!, end)
          : opener === '{'
            ? spanTail(chars, mid!, end)
            : undefined;
      if (!tail) {
        at += 1;
        continue;
      }
      const [close, marks] = tail;
      nodes.push({
        from: at,
        to: close + 1,
        removed: [
          [at, at + 1],
          [mid!, close + 1],
        ],
        marks: marks.map((mark) => ({ ...mark, from: at + 1, to: mid! })),
        children: parse(chars, at + 1, mid!),
      });
      at = close + 1;
      continue;
    }
    if (char === '*' || char === '_' || char === '~') {
      const len = run(chars, at, end);
      const opens =
        at + len < end &&
        !SPACE.test(chars[at + len]!) &&
        (char !== '_' || at === 0 || !word(chars[at - 1]));
      const mark = opens ? pairMark(char, len) : undefined;
      const close = mark ? pairClose(chars, at, len, end) : undefined;
      if (mark === undefined || close === undefined) {
        at += len;
        continue;
      }
      nodes.push({
        from: at,
        to: close + len,
        removed: [
          [at, at + len],
          [close, close + len],
        ],
        marks: [{ from: at + len, to: close, mark }],
        children: parse(chars, at + len, close),
      });
      at = close + len;
      continue;
    }
    at += 1;
  }
  return nodes;
}

/** Convert the constructs in `text` that touch a `written` span and lie under no `code` mark. */
export function convertMarkdown(
  text: string,
  marks: readonly Mark[],
  written: readonly Span[],
): Converted {
  const chars = Array.from(text);
  const coded = new Set<number>();
  for (const mark of marks)
    if (mark.mark === 'code') for (let at = mark.from; at < mark.to; at++) coded.add(at);
  const nodes: Node[] = [];
  let start = 0;
  for (let at = 0; at <= chars.length; at++)
    if (at === chars.length || chars[at] === '\n') {
      nodes.push(...parse(chars, start, at));
      start = at + 1;
    }
  const removed: Span[] = [];
  const added: Node['marks'] = [];
  const emit = (node: Node) => {
    removed.push(...node.removed);
    added.push(...node.marks);
    node.children.forEach(emit);
  };
  for (const node of nodes) {
    const touched = written.some(([a, b]) => a < b && node.from < b && node.to > a);
    let blocked = false;
    for (let at = node.from; at < node.to && !blocked; at++) blocked = coded.has(at);
    if (touched && !blocked) emit(node);
  }
  removed.sort((a, b) => a[0] - b[0]);
  const merged: [number, number][] = [];
  for (const [from, to] of removed) {
    const last = merged.at(-1);
    if (last && last[1] === from) last[1] = to;
    else merged.push([from, to]);
  }
  const out: Converted = { removed: merged, marks: [] };
  out.marks = added
    .map((mark) => ({ ...mark, from: moved(out, mark.from), to: moved(out, mark.to) }))
    .filter((mark) => mark.from < mark.to);
  return out;
}

/** `text` and `marks` with the inline Markdown that touches `written` converted: the text without
 * its delimiters, the kept marks moved with it, and the new marks set. */
export function inlineMarkdown(
  text: string,
  marks: readonly Mark[] = [],
  written: readonly Span[] = [[0, Array.from(text).length]],
): { s: string; marks: Mark[]; converted: Converted } {
  const converted = convertMarkdown(text, marks, written);
  if (!converted.removed.length && !converted.marks.length)
    return { s: text, marks: [...marks], converted };
  const chars = Array.from(text);
  const attrs: Record<string, unknown>[] = chars.map(() => ({}));
  for (const mark of marks)
    for (let at = mark.from; at < mark.to; at++) attrs[at]![mark.mark] = mark.value ?? true;
  const gone = new Set<number>();
  for (const [from, to] of converted.removed) for (let at = from; at < to; at++) gone.add(at);
  const kept = chars.flatMap((char, at) => (gone.has(at) ? [] : [{ char, attrs: attrs[at]! }]));
  for (const mark of converted.marks)
    for (let at = mark.from; at < mark.to; at++) kept[at]!.attrs[mark.mark] = mark.value ?? true;
  const rich = richFromRuns(kept.map(({ char, attrs }) => ({ insert: char, attributes: attrs })));
  return { ...rich, converted };
}

/** The keys that can close a construct as they are typed (#7218). */
export const MARKDOWN_CLOSERS: ReadonlySet<string> = new Set(['*', '_', '`', '~']);

/** The conversion a delimiter typed at `at` closes: the construct whose last character it is,
 * converted, with where a caret at `caret` (just after the delimiter by default) goes. Undefined
 * when the character closes nothing (it opened something, or nothing matches it, or it sits under
 * a code mark). */
export function typedMarkdown(
  text: string,
  marks: readonly Mark[],
  at: number,
  caret = at + 1,
): { s: string; marks: Mark[]; added: Mark[]; caret: number } | undefined {
  const result = inlineMarkdown(text, marks, [[at, at + 1]]);
  const last = result.converted.removed.at(-1);
  if (!last || last[0] > at || last[1] !== at + 1) return undefined;
  return {
    s: result.s,
    marks: result.marks,
    added: result.converted.marks,
    caret: moved(result.converted, caret),
  };
}
