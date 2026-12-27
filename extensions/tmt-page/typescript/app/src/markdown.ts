import { inShell } from './entry.js';
import { pageSelector, shortLocation, shortLocationPrefix, topicSelector } from './short-links.js';

/**
 * A small, safe Markdown subset for comment and Chat bodies (#4112). The parser outputs a tree, never
 * HTML: the renderer turns it into React elements, so no author text is ever parsed as markup.
 *
 * Blocks: paragraph, `#` to `###` headings, fenced code, block quote, bullet and numbered lists
 * (nested to `MAX_DEPTH`), thematic breaks and pipe tables (a header row, a delimiter row, then body rows; up to
 * `MAX_COLUMNS` columns; alignment colons are read and not kept). Inline: `code`, **strong**, *emphasis* and `[text](link)`. Everything else
 * stays literal text: raw HTML, entities as typed, deeper headings, images and any other syntax. A
 * source over `MAX_SOURCE` characters, or a tree over `MAX_NODES`, falls back to plain paragraphs.
 */
export type Inline =
  | { kind: 'text'; value: string }
  | { kind: 'code'; value: string }
  | { kind: 'strong' | 'emphasis'; children: Inline[] }
  | { kind: 'link'; href: string; authoredHref?: string; children: Inline[] };
export type Block =
  | { kind: 'paragraph'; children: Inline[] }
  | { kind: 'heading'; level: 1 | 2 | 3; children: Inline[] }
  | { kind: 'code'; value: string }
  | { kind: 'divider' }
  | { kind: 'quote'; children: Block[] }
  | { kind: 'list'; ordered: boolean; items: { number?: number; blocks: Block[] }[] }
  | { kind: 'table'; head: Inline[][]; rows: Inline[][][] };

export const MAX_SOURCE = 20_000;
export const MAX_DEPTH = 3;
export const MAX_NODES = 4_000;
export const MAX_COLUMNS = 16;
const MAX_HREF = 2_048;

class Overflow extends Error {}
interface MarkdownOptions {
  /** Indexing may keep outside-link labels. Message rendering stays inert for those URLs. */
  outsideLinks?: boolean;
  /** An index can admit targets against its current page and mount context. */
  classifyLink?: (href: string) => HrefKind;
  shell?: boolean;
  /** Structured paste keeps standalone rule text as it did before message dividers. */
  thematicBreaks?: boolean;
  /** A paste is a whole document (#9122): the limits of a message are not its own. */
  document?: boolean;
  /** A question's description (#7452): paragraphs and lists only, with the inline subset. Headings,
   * fences, quotes, rules and tables stay the literal text the author wrote. */
  description?: boolean;
}
interface Budget extends MarkdownOptions {
  nodes: number;
}
const spend = (budget: Budget) => {
  if (++budget.nodes > MAX_NODES && !budget.document) throw new Overflow();
};

/** What a link target is: a page of this space (opens in the app), an outside URL (shown inert until
 * the app confirms outside links) or nothing safe (kept as the text the author wrote). */
export type HrefKind =
  | { kind: 'page'; href: string }
  | { kind: 'outside'; href: string }
  | { kind: 'none' };

/** An authored link's selector in any letter case: an ID prefix, a work number, or inside the app a
 * topic's code. */
const linkSelector = (value: string | undefined, shell: boolean) =>
  value === undefined
    ? undefined
    : (pageSelector(value.toLowerCase()) ?? (shell ? topicSelector(value) : undefined));

export function classifyHref(raw: string, origin: string, shell = inShell()): HrefKind {
  if (raw.length === 0 || raw.length > MAX_HREF) return { kind: 'none' };
  // No whitespace or control character anywhere, so no scheme can be split or hidden by one.
  if (/[\s\p{Cc}\\]/u.test(raw)) return { kind: 'none' };
  if (raw.startsWith('//')) return { kind: 'none' };
  // An authored page link is always `/page/<prefix>` or `/page/<work number>`; the app opens it at its own
  // short location.
  const relative = /^(\/(?:page|(?:colab\/)?p)\/[0-9A-Za-z-]+)(#[A-Za-z0-9_-]{1,64})?$/.exec(raw);
  if (relative) {
    const prefix = linkSelector(shortLocationPrefix(relative[1], shell), shell);
    return prefix
      ? { kind: 'page', href: `${shortLocation(prefix)}${relative[2] ?? ''}` }
      : { kind: 'none' };
  }
  if (!/^https?:\/\//i.test(raw)) return { kind: 'none' };
  let url: URL;
  try {
    url = new URL(raw);
  } catch {
    return { kind: 'none' };
  }
  if (url.username || url.password) return { kind: 'none' };
  const same = linkSelector(shortLocationPrefix(url.pathname, shell), shell);
  if (url.origin === origin && same)
    return { kind: 'page', href: `${shortLocation(same)}${url.hash}` };
  const local = ['localhost', '127.0.0.1', '[::1]'].includes(url.hostname);
  if (url.protocol === 'https:' || (url.protocol === 'http:' && local))
    return { kind: 'outside', href: url.href };
  return { kind: 'none' };
}

const plain = (source: string): Block[] =>
  source
    .split(/\n{2,}/)
    .filter((part) => part.trim() !== '')
    .map((part) => ({ kind: 'paragraph', children: [{ kind: 'text', value: part }] }));

/** The tree of a body; a body that is too large or too deep for the subset stays plain text. */
export function parseMarkdown(source: string, origin: string, options?: MarkdownOptions): Block[] {
  const normalized = source.replace(/\r\n?/g, '\n');
  if (normalized.length > MAX_SOURCE && !options?.document) return plain(normalized);
  try {
    return blocks(normalized.split('\n'), 0, { ...options, nodes: 0 }, origin);
  } catch (error) {
    if (error instanceof Overflow) return plain(normalized);
    throw error;
  }
}

const FENCE = /^ {0,3}(`{3,}|~{3,})[^`]*$/;
const QUOTE = /^ {0,3}>[ \t]?(.*)$/;
const ITEM = /^( {0,3})([-*+]|\d{1,9}[.)])[ \t]+(\S.*)$/;
const HEADING = /^ {0,3}(#{1,3})(?:[ \t]+(.*?))?(?:[ \t]+#+)?[ \t]*$/;
const DELIMITER = /^ {0,3}\|?[ \t]*:?-+:?[ \t]*(?:\|[ \t]*:?-+:?[ \t]*)*\|?[ \t]*$/;
const blank = (line: string) => line.trim() === '';

/** A table row's cells: split on each `|` that is not escaped, without the outer pipes. A `\|`
 * stays in the cell's source, where the inline parser reads it as a literal pipe. */
function cells(line: string): string[] {
  const parts: string[] = [];
  let cell = '';
  for (let i = 0; i < line.length; i++) {
    const char = line[i]!;
    if (char === '\\' && line[i + 1] === '|') {
      cell += '\\|';
      i++;
    } else if (char === '|') {
      parts.push(cell);
      cell = '';
    } else cell += char;
  }
  parts.push(cell);
  const trimmed = line.trim();
  if (trimmed.startsWith('|')) parts.shift();
  if (trimmed.endsWith('|') && !trimmed.endsWith('\\|')) parts.pop();
  return parts.map((part) => part.trim());
}

/** The column count when `lines[at]` opens a table: a row with a pipe, then a delimiter row with the
 * same number of cells, at most `MAX_COLUMNS`; otherwise 0. */
function tableAt(lines: readonly string[], at: number): number {
  const head = lines[at]!;
  const delimiter = lines[at + 1];
  if (
    !head.includes('|') ||
    delimiter === undefined ||
    !delimiter.includes('|') ||
    !DELIMITER.test(delimiter)
  )
    return 0;
  const columns = cells(head).length;
  return columns <= MAX_COLUMNS && cells(delimiter).length === columns ? columns : 0;
}

const THEMATIC_BREAK = /^ {0,3}(?:(?:-[ \t]*){3,}|(?:\*[ \t]*){3,}|(?:_[ \t]*){3,})$/;

const startsBlock = (lines: readonly string[], at: number, full: boolean) => {
  const line = lines[at]!;
  if (!full) return ITEM.test(line);
  return (
    FENCE.test(line) ||
    QUOTE.test(line) ||
    ITEM.test(line) ||
    HEADING.test(line) ||
    tableAt(lines, at) > 0
  );
};

function blocks(lines: string[], depth: number, budget: Budget, origin: string): Block[] {
  const out: Block[] = [];
  const full = !budget.description;
  let i = 0;
  while (i < lines.length) {
    const line = lines[i]!;
    if (blank(line)) {
      i++;
      continue;
    }
    const fence = full && FENCE.exec(line);
    if (fence) {
      const marker = fence[1]!;
      const close = new RegExp(
        `^ {0,3}${marker[0] === '`' ? '`' : '~'}{${marker.length},}[ \\t]*$`,
      );
      const body: string[] = [];
      i++;
      while (i < lines.length && !close.test(lines[i]!)) body.push(lines[i++]!);
      i++;
      spend(budget);
      out.push({ kind: 'code', value: body.join('\n') });
      continue;
    }
    if (full && QUOTE.test(line)) {
      const inner: string[] = [];
      while (i < lines.length && QUOTE.test(lines[i]!)) inner.push(QUOTE.exec(lines[i++]!)![1]!);
      spend(budget);
      // Past the depth cap the quote's own text is kept, markers included.
      out.push(
        depth >= MAX_DEPTH
          ? { kind: 'paragraph', children: [{ kind: 'text', value: inner.join('\n') }] }
          : { kind: 'quote', children: blocks(inner, depth + 1, budget, origin) },
      );
      continue;
    }
    // A thematic break takes precedence over a list marker at the start of a block.
    if (full && budget.thematicBreaks !== false && THEMATIC_BREAK.test(line)) {
      i++;
      spend(budget);
      out.push({ kind: 'divider' });
      continue;
    }
    const item = ITEM.exec(line);
    if (item) {
      i = list(lines, i, depth, budget, origin, out);
      continue;
    }
    const heading = full && HEADING.exec(line);
    if (heading) {
      i++;
      spend(budget);
      out.push({
        kind: 'heading',
        level: heading[1]!.length as 1 | 2 | 3,
        children: inline(heading[2] ?? '', 0, budget, origin),
      });
      continue;
    }
    const columns = full ? tableAt(lines, i) : 0;
    if (columns) {
      const row = (source: string) => {
        const values = cells(source);
        return Array.from({ length: columns }, (_, column) => {
          spend(budget);
          return inline(values[column] ?? '', 0, budget, origin);
        });
      };
      spend(budget);
      const head = row(line);
      const rows: Inline[][][] = [];
      i += 2;
      // Body rows run to a blank line or the start of another block.
      while (i < lines.length && !blank(lines[i]!) && !startsBlock(lines, i, full))
        rows.push(row(lines[i++]!));
      out.push({ kind: 'table', head, rows });
      continue;
    }
    const paragraph: string[] = [];
    while (
      i < lines.length &&
      !blank(lines[i]!) &&
      (paragraph.length === 0 || !startsBlock(lines, i, full))
    )
      paragraph.push(lines[i++]!);
    spend(budget);
    out.push({ kind: 'paragraph', children: inline(paragraph.join('\n'), 0, budget, origin) });
  }
  return out;
}

function list(
  lines: string[],
  start: number,
  depth: number,
  budget: Budget,
  origin: string,
  out: Block[],
): number {
  const first = ITEM.exec(lines[start]!)!;
  const ordered = /\d/.test(first[2]!);
  const base = first[1]!.length;
  const items: Extract<Block, { kind: 'list' }>['items'] = [];
  let i = start;
  while (i < lines.length) {
    const match = ITEM.exec(lines[i]!);
    if (!match || /\d/.test(match[2]!) !== ordered || match[1]!.length > base + 1) break;
    const contentAt = match[1]!.length + match[2]!.length + 1;
    const content = [match[3]!];
    i++;
    // The item's own lines: more indented than its marker (continuations and nested lists).
    while (i < lines.length) {
      const next = lines[i]!;
      if (blank(next)) {
        // A blank line stays inside the list only when another item of this list follows.
        let j = i;
        while (j < lines.length && blank(lines[j]!)) j++;
        const following = j < lines.length ? ITEM.exec(lines[j]!) : null;
        if (following && /\d/.test(following[2]!) === ordered && following[1]!.length <= base + 1)
          i = j;
        break;
      }
      const indent = /^ */.exec(next)![0].length;
      if (indent < base + 2) break;
      content.push(next.slice(Math.min(indent, contentAt)));
      i++;
    }
    spend(budget);
    items.push({
      number: ordered ? Number.parseInt(match[2]!, 10) : undefined,
      blocks:
        depth >= MAX_DEPTH
          ? [{ kind: 'paragraph', children: [{ kind: 'text', value: content.join('\n') }] }]
          : blocks(content, depth + 1, budget, origin),
    });
  }
  spend(budget);
  out.push({ kind: 'list', ordered, items });
  return i;
}

const ESCAPABLE = /[\\`*_{}[\]()#+\-.!>~|<]/;
const alnum = (char: string | undefined) => char !== undefined && /[\p{L}\p{N}]/u.test(char);
const space = (char: string | undefined) => char === undefined || /\s/u.test(char);

/**
 * What one `inline` call has learned, so no scan over its text is repeated: a search that found
 * nothing from a position finds nothing from any later one, and the brackets are matched once. Every
 * scan over a body is therefore linear, however many unmatched openers it holds.
 */
interface Scan {
  /** The position from which a backtick run of this length found no closing run. */
  noSpan: Map<number, number>;
  /** The position from which this emphasis delimiter found no closer. */
  noCloser: Map<string, number>;
  /** Each `[` that has a `]`, mapped to the index just past it; matched on first use. */
  brackets?: Map<number, number>;
}

const TICKS = /`+/y;
/** The length of the backtick run that starts at `at`, which must hold a backtick. */
function tickRun(source: string, at: number): number {
  TICKS.lastIndex = at;
  return TICKS.exec(source)![0].length;
}

/** The index of the run of exactly `length` backticks that closes a span whose opening run ends at
 * `from`, or -1. */
function spanClose(source: string, from: number, length: number, scan: Scan): number {
  const failed = scan.noSpan.get(length);
  if (failed !== undefined && from >= failed) return -1;
  const ticks = '`'.repeat(length);
  let close = source.indexOf(ticks, from);
  // A longer run is a different delimiter.
  while (close >= 0 && source[close + length] === '`')
    close = source.indexOf(ticks, close + tickRun(source, close));
  if (close < 0) scan.noSpan.set(length, from);
  return close;
}

/** Each `[` that has a matching `]` (nested pairs count, escapes and code spans do not), in one pass. */
function matchBrackets(source: string, scan: Scan): Map<number, number> {
  const ends = new Map<number, number>();
  const open: number[] = [];
  for (let i = 0; i < source.length; i++) {
    const char = source[i]!;
    if (char === '\\') i++;
    else if (char === '`') {
      const run = tickRun(source, i);
      const close = spanClose(source, i + run, run, scan);
      i = (close >= 0 ? close + run : i + run) - 1;
    } else if (char === '[') open.push(i);
    else if (char === ']' && open.length > 0) ends.set(open.pop()!, i + 1);
  }
  return ends;
}

/** The index of the delimiter that closes an emphasis whose text starts at `from`, or -1. */
function emphasisClose(
  source: string,
  from: number,
  char: string,
  width: number,
  scan: Scan,
): number {
  const delimiter = char.repeat(width);
  const failed = scan.noCloser.get(delimiter);
  if (failed !== undefined && from >= failed) return -1;
  let j = from;
  while (j < source.length) {
    if (source[j] === '\\') j += 2;
    else if (source[j] === '`') {
      const run = tickRun(source, j);
      const close = spanClose(source, j + run, run, scan);
      j = close >= 0 ? close + run : j + run;
    } else if (
      source.startsWith(delimiter, j) &&
      j > from &&
      !space(source[j - 1]) &&
      (char === '*' || !alnum(source[j + width])) &&
      !(width === 1 && source[j + 1] === char)
    )
      return j;
    else j++;
  }
  scan.noCloser.set(delimiter, from);
  return -1;
}

function inline(source: string, depth: number, budget: Budget, origin: string, linked = false) {
  const scan: Scan = { noSpan: new Map(), noCloser: new Map() };
  const out: Inline[] = [];
  let text = '';
  const flush = () => {
    if (text === '') return;
    spend(budget);
    out.push({ kind: 'text', value: text });
    text = '';
  };
  let i = 0;
  while (i < source.length) {
    const char = source[i]!;
    if (char === '\\' && i + 1 < source.length && ESCAPABLE.test(source[i + 1]!)) {
      text += source[i + 1];
      i += 2;
      continue;
    }
    if (char === '`') {
      const run = tickRun(source, i);
      const close = spanClose(source, i + run, run, scan);
      if (close >= 0) {
        let value = source.slice(i + run, close).replace(/\n/g, ' ');
        if (value.length > 2 && value.startsWith(' ') && value.endsWith(' '))
          value = value.slice(1, -1);
        flush();
        spend(budget);
        out.push({ kind: 'code', value });
        i = close + run;
      } else {
        text += '`'.repeat(run);
        i += run;
      }
      continue;
    }
    if (char === '[' && !linked && depth <= MAX_DEPTH) {
      const end = (scan.brackets ??= matchBrackets(source, scan)).get(i) ?? -1;
      if (end > 0 && source[end] === '(') {
        // A target is at most MAX_HREF long, so the search for its `)` never reads further.
        const reach = source.slice(end + 1, end + 2 + MAX_HREF);
        const length = reach.indexOf(')');
        const target = length >= 0 ? reach.slice(0, length) : '';
        const kind = budget.classifyLink?.(target) ?? classifyHref(target, origin, budget.shell);
        if (length >= 0 && kind.kind !== 'none') {
          const label = inline(source.slice(i + 1, end - 1), depth + 1, budget, origin, true);
          flush();
          spend(budget);
          if (kind.kind === 'page' || budget.outsideLinks)
            out.push({
              kind: 'link',
              href: kind.href,
              ...(budget.outsideLinks ? { authoredHref: target } : {}),
              children: label,
            });
          // Outside links stay inert until the app confirms them (#4083): the words, then the URL.
          else out.push(...label, { kind: 'text', value: ` (${target})` });
          i = end + 1 + length + 1;
          continue;
        }
      }
    }
    if ((char === '*' || char === '_') && depth < MAX_DEPTH) {
      const width = source.startsWith(char.repeat(2), i) ? 2 : 1;
      const delimiter = char.repeat(width);
      const opens =
        !space(source[i + width]) &&
        (char === '*' || !alnum(source[i - 1])) &&
        !(width === 1 && source[i + 1] === char);
      const close = opens ? emphasisClose(source, i + width, char, width, scan) : -1;
      if (close > 0) {
        flush();
        spend(budget);
        out.push({
          kind: width === 2 ? 'strong' : 'emphasis',
          children: inline(source.slice(i + width, close), depth + 1, budget, origin, linked),
        });
        i = close + width;
        continue;
      }
      text += delimiter;
      i += width;
      continue;
    }
    text += char;
    i++;
  }
  flush();
  return out;
}

/** Phrasing without links: text, `code`, strong and emphasis. */
export type PhrasingInline =
  | Exclude<Inline, { kind: 'link' | 'strong' | 'emphasis' }>
  | {
      kind: 'strong' | 'emphasis';
      children: PhrasingInline[];
    };

/**
 * A body as one line of phrasing, for a preview (a notification, an answered strip): every block's
 * words in order, a space between blocks and for each newline, a link as its words and a code
 * block as inline code. No structure survives.
 */
export function markdownLine(source: string, origin: string): PhrasingInline[] {
  const out: PhrasingInline[] = [];
  const gap = () => {
    if (out.length) out.push({ kind: 'text', value: ' ' });
  };
  const line = (value: string) => value.replace(/\s*\n\s*/g, ' ');
  const inlines = (nodes: readonly Inline[]): PhrasingInline[] =>
    nodes.flatMap((node): PhrasingInline[] => {
      switch (node.kind) {
        case 'text':
          return [{ kind: 'text', value: line(node.value) }];
        case 'code':
          return [{ kind: 'code', value: line(node.value) }];
        case 'link':
          return inlines(node.children);
        case 'strong':
        case 'emphasis':
          return [{ kind: node.kind, children: inlines(node.children) }];
      }
    });
  const blocks = (nodes: readonly Block[]) => {
    for (const node of nodes)
      switch (node.kind) {
        case 'paragraph':
        case 'heading':
          gap();
          out.push(...inlines(node.children));
          break;
        case 'code':
          gap();
          out.push({ kind: 'code', value: line(node.value) });
          break;
        case 'divider':
          break;
        case 'quote':
          blocks(node.children);
          break;
        case 'list':
          for (const item of node.items) blocks(item.blocks);
          break;
        case 'table':
          for (const row of [node.head, ...node.rows])
            for (const cell of row) {
              gap();
              out.push(...inlines(cell));
            }
          break;
      }
  };
  blocks(parseMarkdown(source, origin));
  return out;
}

/** A body's words as plain text on one line: what `markdownLine` shows, without its marks. */
export function markdownPlainText(source: string, origin: string): string {
  const words = (nodes: readonly PhrasingInline[]): string =>
    nodes.map((node) => ('value' in node ? node.value : words(node.children))).join('');
  return words(markdownLine(source, origin)).trim();
}
