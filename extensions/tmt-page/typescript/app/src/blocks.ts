import { BLOCK_DOCUMENT_BYTES } from './block-page-size.js';
import { topicDigits, validTopicCode } from './topics.js';
/** The closed shape of a structured page's `blocks` value (#6004): a map from block id to block,
 * each with its type, place in the tree, props under the type's schema, and text with inline marks.
 * Mirrors `blocks::schema` and `blocks::text` in the native crate, and both run
 * `contracts/vectors/blocks-v1.json`. No Yjs, storage or authority. */
import {
  byteLength,
  canonical,
  coreIdentity,
  id,
  keys,
  multiline,
  nonempty,
  object,
  plain,
  requireValue,
} from './closed.js';

export const BLOCK_TYPES = [
  'paragraph',
  'quote',
  'divider',
  'heading',
  'list',
  'todo',
  'table',
  'card',
  'question',
  'callout',
  'code',
  'image',
  'mockup',
  'work-bundle',
  'page-view',
  'chart',
  'diagram',
  'topic',
] as const;
export type BlockType = (typeof BLOCK_TYPES)[number];
/** A table's rows are blocks of this type; only `table add-row` makes one. */
export const ROW = 'row';
/** The parent of a block that sits on the page itself. */
export const ROOT = 'root';

export const BLOCKS = 2048;
export const BLOCK_PROPS_BYTES = 8 * 1024;
export const BLOCK_TEXT_BYTES = 64 * 1024;
export const BLOCK_CELL_BYTES = 4 * 1024;
export const BLOCK_ROW_CELLS = 64;
export const BLOCK_TABLE_ROWS = 512;
export const BLOCK_TABLE_COLUMNS = 32;
const MAX_TIME = Number.MAX_SAFE_INTEGER;

/** Every mark, in the order that breaks a tie between two ranges that start and end together. The
 * flags come first; the marks #7218 added sit after the older ones of their kind, so a stored
 * value keeps its canonical order. Mirrors `MARKS` in `blocks/text.rs`. */
export const MARKS = [
  'bold',
  'italic',
  'code',
  'strike',
  'underline',
  'link',
  'agent',
  'block',
  'color',
  'highlight',
] as const;
const FLAGS = 5;
/** The names a `color` or `highlight` mark may carry (#7218). Each is a design token in light and
 * dark; a page never carries a colour value of its own. */
export const PALETTE = [
  'grey',
  'brown',
  'orange',
  'yellow',
  'green',
  'blue',
  'purple',
  'pink',
  'red',
] as const;
export type PaletteName = (typeof PALETTE)[number];
/** A flag mark (value `true`), as opposed to one that carries a value. */
export function isFlag(mark: string): boolean {
  const index = (MARKS as readonly string[]).indexOf(mark);
  return index >= 0 && index < FLAGS;
}
export interface Mark {
  from: number;
  to: number;
  mark: (typeof MARKS)[number];
  value?: string;
}
export interface RichText {
  s: string;
  marks: Mark[];
}
/** One block of the projected `blocks` value, as `validateBlocks` accepts it: its type (one of
 * `BLOCK_TYPES`, or the internal `ROW`), its place in the tree, its props under the type's schema,
 * its text when the type has one, a table row's cells, and the time it was deleted. */
export interface BlockEntry {
  type: string;
  parent: string;
  pos: string;
  props: Record<string, unknown>;
  text?: RichText;
  cells?: Record<string, RichText>;
  deleted?: number;
}

/** The schemes a link mark, and a file's `href`, may use. */
const LINK_SCHEMES = ['https://', 'http://', 'mailto:'] as const;
// Keep token boundaries identical to the link mark's whitespace and control rule.
const URL_SEPARATORS = String.raw`\p{Cc} \u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000`;
const URL_BREAK = new RegExp(`[${URL_SEPARATORS}]`, 'u');
const URL_TOKEN = new RegExp(
  `(?:^|${URL_BREAK.source})[([<"']*(https?://[^${URL_SEPARATORS}]*)`,
  'gu',
);
/** The one URL rule: at most 2048 bytes, one of `schemes` followed by something, and no control or
 * whitespace character. A `javascript:` or `data:` URL, a relative one and one with a space are
 * all refused, whatever block or mark carries them. Mirrors `safe_url` in `blocks/text.rs`. */
export function safeUrl(value: unknown, schemes: readonly string[]): boolean {
  return (
    typeof value === 'string' &&
    byteLength(value) <= 2048 &&
    schemes.some((scheme) => value.length > scheme.length && value.startsWith(scheme)) &&
    !URL_BREAK.test(value)
  );
}
const ATTACHMENT = 'colab-attachment:';
/** The token of a `colab-attachment:` reference, the grammar an HTML page uses: 8 lowercase hex
 * digits (a unique ID prefix) or a full attachment ID; `null` is anything else. */
export function attachmentToken(value: unknown): string | null {
  if (typeof value !== 'string' || !value.startsWith(ATTACHMENT)) return null;
  const token = value.slice(ATTACHMENT.length);
  return /^[0-9a-f]{8}$/.test(token) ||
    /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(token)
    ? token
    : null;
}
/** An image's `src`: an attachment reference or an `https` URL, nothing else. */
export function imageSource(value: unknown): boolean {
  return attachmentToken(value) !== null || safeUrl(value, LINK_SCHEMES.slice(0, 1));
}
const URL_TRAILING = new Set(['.', ',', ';', ':', '!', '?', '*', '>', '"', "'"]);
const URL_CLOSERS: Readonly<Record<string, string>> = { ')': '(', ']': '[' };
const count = (text: string, char: string) => text.split(char).length - 1;
/** One link mark autolinking adds, on scalar offsets. */
export interface Autolink {
  from: number;
  to: number;
  value: string;
}
/**
 * The bare URLs in `text` a writer links when it autolinks (#7202): a token of non-space,
 * non-control characters that starts with `https://` or `http://`, after any opening bracket or
 * quote, without its trailing punctuation or an unmatched `)` or `]`. Each passes the link mark's
 * rule and overlaps no `link` or `code` mark. Mirrors `RichText::autolinks` in `blocks/text.rs`;
 * `blocks-v1.json` holds the shared cases.
 */
export function autolinks(text: string, marks: readonly Mark[] = []): Autolink[] {
  if (!text.includes('http')) return [];
  const out: Autolink[] = [];
  // RegExp indices are UTF-16 offsets. Count each scalar once, only up to the last link.
  let unit = 0;
  let scalar = 0;
  const offset = (end: number) => {
    while (unit < end) {
      unit += text.codePointAt(unit)! > 0xffff ? 2 : 1;
      scalar++;
    }
    return scalar;
  };
  for (const match of text.matchAll(URL_TOKEN)) {
    const token = match[1]!;
    const start = match.index + match[0].length - token.length;
    let stop = token.length;
    const excess: Record<string, number> = {};
    while (stop > 0) {
      const last = token[stop - 1]!;
      if (!URL_TRAILING.has(last)) {
        const opener = URL_CLOSERS[last];
        if (!opener) break;
        // Only closing brackets can be stripped. Count each kind at most once.
        excess[last] ??= count(token, last) - count(token, opener);
        if (excess[last] <= 0) break;
        excess[last]--;
      }
      stop--;
    }
    const value = token.slice(0, stop);
    if (!safeUrl(value, LINK_SCHEMES.slice(0, 2))) continue;
    const from = offset(start);
    const to = offset(start + stop);
    if (
      !marks.some(
        (run) => (run.mark === 'link' || run.mark === 'code') && run.from < to && run.to > from,
      )
    )
      out.push({ from, to, value });
  }
  return out;
}
/** The bare URL a space or line break typed at `at` completes: the last one in the text before
 * `at`, when nothing but its trailing punctuation comes between them. */
export function autolinkBefore(
  text: string,
  marks: readonly Mark[],
  at: number,
): Autolink | undefined {
  const head = Array.from(text).slice(0, at);
  const last = autolinks(head.join(''), marks).at(-1);
  return last && !head.slice(last.to).some((char) => URL_BREAK.test(char)) ? last : undefined;
}
/** A file's `href`: an attachment reference or a link's URL. */
export function fileHref(value: unknown): boolean {
  return attachmentToken(value) !== null || safeUrl(value, LINK_SCHEMES);
}

/** A generated ID: a lowercase v4 UUID, as the serve's `values::generated_id`. */
const GENERATED_ID = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
export function validMarkValue(mark: string, value: unknown): boolean {
  if (typeof value !== 'string') return false;
  if (mark === 'color' || mark === 'highlight')
    return (PALETTE as readonly string[]).includes(value);
  if (mark === 'link') return safeUrl(value, LINK_SCHEMES);
  if (mark === 'agent')
    return (
      value !== '' &&
      byteLength(value) <= 128 &&
      !/[\p{Cc} \u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]/u.test(value)
    );
  if (mark === 'block') {
    // A block on this page by its ID, or on another page as `<pageId>/<blockId>` (#6208).
    const ids = value.split('/');
    return ids.length <= 2 && ids.every((id) => GENERATED_ID.test(id));
  }
  return false;
}
/** Line feeds and tabs are text; every other control character is not. */
export function validText(value: unknown, bytes: number): value is string {
  return (
    typeof value === 'string' &&
    byteLength(value) <= bytes &&
    !/[\p{Cc}\p{Cs}]/u.test(value.replaceAll('\n', '').replaceAll('\t', ''))
  );
}

/** Parse `{"s","marks"}`: exact keys, text within `bytes`, marks only when `rich`, ranges inside
 * the text, valid values, one value per mark and character, and the canonical order and run
 * merging (so a value has exactly one spelling). */
export function validateRich(
  value: unknown,
  rich: boolean,
  bytes: number,
): asserts value is RichText {
  keys(value, ['s', 'marks']);
  const { s, marks } = value as Record<string, unknown>;
  requireValue(validText(s, bytes));
  requireValue(Array.isArray(marks) && (rich || marks.length === 0));
  let length = 0;
  if (marks.length > 0) for (const _ of s as string) length++;
  // The latest run of each mark: runs are in order, so only it can touch the next one.
  const runs: { to: number; value: unknown }[] = [];
  let before = [-1, -1, -1];
  for (const mark of marks as unknown[]) {
    keys(mark, ['from', 'to', 'mark'], ['value']);
    const { from, to, mark: name, value: given } = mark as Record<string, unknown>;
    requireValue(typeof name === 'string');
    const index = (MARKS as readonly string[]).indexOf(name);
    requireValue(index >= 0);
    requireValue(Number.isSafeInteger(from) && Number.isSafeInteger(to));
    const [a, b] = [from as number, to as number];
    requireValue(a >= 0 && a < b && b <= length);
    if (index < FLAGS) requireValue(!Object.hasOwn(mark as object, 'value'));
    else requireValue(validMarkValue(name, given));
    // Ordered by start, end and mark.
    const [start, end, last] = before;
    requireValue(a > start! || (a === start && (b > end! || (b === end && index > last!))));
    before = [a, b, index];
    // One value per mark and character, and two runs that touch are one if their value is.
    const run = runs[index];
    requireValue(!run || a > run.to || (a === run.to && given !== run.value));
    runs[index] = { to: b, value: given };
  }
}

/** One run of a `Y.Text` delta: its characters and the attributes on them. */
export interface Run {
  insert: unknown;
  attributes?: Record<string, unknown>;
}
/** The canonical text value of a `Y.Text`'s delta. Only plain string runs are text, and only the
 * closed marks are attributes; anything else is a rejection. Each mark is a maximal run of one value,
 * and they are ordered by start, end and mark. */
export function richFromRuns(runs: Run[]): RichText {
  let s = '';
  let at = 0;
  const open: ({ from: number; value: unknown } | undefined)[] = [];
  const found: { mark: Mark; index: number }[] = [];
  const end = (index: number) => {
    const { from, value } = open[index]!;
    const mark = { from, to: at, mark: MARKS[index]!, ...(index < FLAGS ? {} : { value }) } as Mark;
    found.push({ mark, index });
    open[index] = undefined;
  };
  for (const run of runs) {
    requireValue(typeof run.insert === 'string');
    const values: unknown[] = [];
    for (const [name, value] of Object.entries(run.attributes ?? {})) {
      const index = (MARKS as readonly string[]).indexOf(name);
      requireValue(index >= 0);
      requireValue(index < FLAGS ? value === true : validMarkValue(name, value));
      values[index] = value;
    }
    if (run.insert === '') continue;
    // A mark goes on over the next run while its value stays the same.
    for (let index = 0; index < MARKS.length; index++) {
      if (open[index] && open[index]!.value !== values[index]) end(index);
      if (!open[index] && values[index] !== undefined)
        open[index] = { from: at, value: values[index] };
    }
    s += run.insert;
    for (const _ of run.insert) at++;
  }
  open.forEach((run, index) => run && end(index));
  found.sort((a, b) => a.mark.from - b.mark.from || a.mark.to - b.mark.to || a.index - b.index);
  return { s, marks: found.map(({ mark }) => mark) };
}

/** A block of this type has text, and may carry marks only when `richType`. */
export function hasText(type: string): boolean {
  return [
    'paragraph',
    'quote',
    'heading',
    'list',
    'todo',
    'callout',
    'code',
    'question',
    'diagram',
    'topic',
  ].includes(type);
}
export function richType(type: string): boolean {
  return ['paragraph', 'heading', 'list', 'todo', 'quote', 'callout', 'topic'].includes(type);
}

/** A key that never ends in `0` and sorts by plain string order. */
export function validPos(value: unknown): boolean {
  return typeof value === 'string' && /^[0-9A-Za-z]{1,64}$/.test(value) && !value.endsWith('0');
}

type Prop =
  | { kind: 'bool' }
  | { kind: 'enum'; values: readonly string[] }
  | { kind: 'int'; low: number; high: number }
  | { kind: 'text'; max: number }
  | { kind: 'date' }
  | { kind: 'id' }
  | { kind: 'custom'; check: (value: unknown) => void };
const bool: Prop = { kind: 'bool' };
const choice = (...values: string[]): Prop => ({ kind: 'enum', values });
const int = (low: number, high: number): Prop => ({ kind: 'int', low, high });
const line = (max: number): Prop => ({ kind: 'text', max });
const custom = (check: (value: unknown) => void): Prop => ({ kind: 'custom', check });
const indent = int(0, 2);

function list(value: unknown, max: number): unknown[] {
  requireValue(Array.isArray(value) && value.length <= max);
  return value;
}
function columnId(value: unknown): string {
  requireValue(typeof value === 'string' && /^[A-Za-z0-9_-]{1,32}$/.test(value));
  return value;
}
function columns(value: unknown) {
  const seen = new Set<string>();
  for (const column of list(value, BLOCK_TABLE_COLUMNS)) {
    const map = keys(column, ['id', 'name'], ['width', 'hideNarrow']);
    const key = columnId(map.id);
    requireValue(!seen.has(key));
    seen.add(key);
    nonempty(map.name, 128);
    if (Object.hasOwn(map, 'width')) requireValue(map.width === 'auto' || map.width === 'narrow');
    if (Object.hasOwn(map, 'hideNarrow')) requireValue(typeof map.hideNarrow === 'boolean');
  }
}
function choices(value: unknown) {
  for (const item of list(value, 20)) nonempty(item, 256);
}
/** The most rounds a question block asks (#7452), and its props with the earlier ones kept. */
export const QUESTION_ROUNDS = 10;
const QUESTION_PROPS_BYTES = 80 * 1024;
/** A question's earlier rounds (#7452): at most nine, numbered 1, 2, … in order, each the title,
 * kind, choices, Other and description it was asked with. */
function rounds(value: unknown) {
  const entries = list(value, QUESTION_ROUNDS - 1);
  requireValue(entries.length > 0);
  entries.forEach((entry, index) => {
    const map = keys(entry, ['round', 'title', 'kind'], ['choices', 'other', 'description']);
    requireValue(map.round === index + 1);
    nonempty(map.title, BLOCK_TEXT_BYTES);
    const title = map.title as string;
    requireValue(title.trim() !== '' && [...title].length <= 200);
    requireValue(map.kind === 'single' || map.kind === 'multiple' || map.kind === 'short');
    if (Object.hasOwn(map, 'choices')) choices(map.choices);
    if (Object.hasOwn(map, 'other')) requireValue(typeof map.other === 'boolean');
    if (Object.hasOwn(map, 'description')) description(map.description);
  });
}
function images(value: unknown) {
  for (const image of list(value, 100)) {
    const map = keys(image, ['src'], ['alt', 'caption', 'tag', 'filename', 'status']);
    nonempty(map.src, 2048);
    requireValue(imageSource(map.src));
    for (const key of ['alt', 'caption', 'tag', 'filename'])
      if (Object.hasOwn(map, key)) plain(map[key], 1024);
    if (Object.hasOwn(map, 'status'))
      requireValue(map.status === 'loading' || map.status === 'error');
  }
}
function files(value: unknown) {
  for (const file of list(value, 100)) {
    const map = keys(file, ['name'], ['size', 'type', 'href']);
    nonempty(map.name, 256);
    for (const [key, max] of [
      ['size', 32],
      ['type', 128],
    ] as const)
      if (Object.hasOwn(map, key)) plain(map[key], max);
    if (Object.hasOwn(map, 'href')) {
      plain(map.href, 2048);
      requireValue(fileHref(map.href));
    }
  }
}
function tickets(value: unknown) {
  for (const ticket of list(value, 20)) {
    const map = keys(ticket, ['label', 'href']);
    nonempty(map.label, 128);
    plain(map.href, 2048);
    requireValue((map.href as string).startsWith('https://github.com/'));
  }
}
/** Strings, integers, booleans, arrays and objects of bounded depth: no floats, no null. */
function jsonShape(value: unknown, depth: number): boolean {
  if (depth > 4) return false;
  if (typeof value === 'string') return byteLength(value) <= 1024 && !/[\p{Cc}\p{Cs}]/u.test(value);
  if (typeof value === 'boolean') return true;
  if (typeof value === 'number') return Number.isSafeInteger(value) && value >= 0;
  if (Array.isArray(value)) return value.every((item) => jsonShape(item, depth + 1));
  if (value !== null && typeof value === 'object')
    return Object.entries(value).every(
      ([key, item]) => byteLength(key) <= 64 && jsonShape(item, depth + 1),
    );
  return false;
}
function categories(value: unknown) {
  const items = list(value, 60);
  requireValue(items.length > 0);
  for (const item of items) nonempty(item, 64);
}
/** One to eight series, each a name and one value per category: a whole number from 0 up, or
 * `null` for no value (drawn as a gap, never as zero). */
function chartSeries(value: unknown) {
  const items = list(value, 8);
  requireValue(items.length > 0);
  for (const series of items) {
    const map = keys(series, ['name', 'values']);
    nonempty(map.name, 64);
    for (const item of list(map.values, 60))
      requireValue(item === null || (Number.isSafeInteger(item) && (item as number) >= 0));
  }
}
/** Every series has one value per category, and a bar chart or a meter draws exactly one series. */
function chart(map: Record<string, unknown>) {
  for (const key of ['kind', 'title', 'categories', 'series'])
    requireValue(Object.hasOwn(map, key));
  const count = (map.categories as unknown[]).length;
  const series = map.series as { values: unknown[] }[];
  requireValue(series.every((item) => item.values.length === count));
  if (map.kind === 'bar' || map.kind === 'meter') requireValue(series.length === 1);
}
function rows(value: unknown) {
  list(value, 200);
  requireValue(byteLength(canonical(value)) <= 24 * 1024 && jsonShape(value, 0));
}
function filters(value: unknown) {
  for (const filter of list(value, 20)) {
    const map = keys(filter, ['field', 'value']);
    requireValue(['project', 'state', 'owner'].includes(map.field as string));
    plain(map.value, 128);
  }
}
function columnNames(value: unknown) {
  for (const item of list(value, 32)) nonempty(item, 64);
}
function markup(value: unknown) {
  multiline(value, 64 * 1024);
}
/** A mockup's screens (#7449): one to eight, each its own markup and how it opens. */
function screens(value: unknown) {
  const listed = list(value, 8);
  requireValue(listed.length >= 1);
  for (const screen of listed) {
    const map = keys(screen, ['markup'], ['label', 'preset', 'width', 'theme']);
    markup(map.markup);
    for (const [key, prop] of [
      ['label', line(64)],
      ['preset', choice('auto', '390', '1440', 'custom')],
      ['width', int(1, 4000)],
      ['theme', choice('light', 'dark', 'both')],
    ] as const)
      if (Object.hasOwn(map, key)) checkProp(prop, map[key]);
  }
}
/** A question's background: `QUESTION_DESCRIPTION_BYTES` in the serve's `limits.rs`. */
function description(value: unknown) {
  multiline(value, 2000);
}

const SCHEMA: Record<string, Record<string, Prop>> = {
  quote: {},
  divider: {},
  paragraph: { tone: choice('default', 'muted') },
  // `done` is the retired hand mark (#6997): older pages may hold it, it counts for nothing, and the
  // serve refuses an op that writes it.
  // `topic` marks an H2 as a topic, the page's big ticket (#7243): an H2 only.
  heading: {
    level: int(2, 3),
    progress: choice('done', 'off'),
    topic: bool,
    code: { kind: 'custom', check: (value) => requireValue(validTopicCode(value)) },
  },

  list: { style: choice('bullet', 'number'), indent },
  todo: {
    checked: bool,
    assignee: line(128),
    due: { kind: 'date' },
    thread: { kind: 'id' },
    indent,
  },
  table: {
    label: line(256),
    columns: custom(columns),
    header: bool,
    density: choice('roomy', 'compact'),
  },
  card: {
    variant: choice('card', 'section'),
    title: line(256),
    meta: line(128),
    collapsible: bool,
    collapsed: bool,
  },
  question: {
    kind: choice('single', 'multiple', 'short'),
    description: custom(description),
    agent: line(128),
    choices: custom(choices),
    other: bool,
    otherMax: int(1, 2000),
    state: choice('waiting', 'answered', 'dismissed'),
    answer: line(2000),
    // The serve writes these two, only through `reask` (#7452).
    round: int(2, QUESTION_ROUNDS),
    rounds: custom(rounds),
  },
  callout: {
    tone: choice('working', 'waiting', 'review', 'blocked'),
    label: line(64),
    heading: line(256),
  },
  code: { language: line(32), filename: line(256) },
  image: {
    images: custom(images),
    files: custom(files),
    layout: choice('carousel', 'grid', 'single'),
    size: choice('s', 'm', 'l'),
    variant: choice('image', 'file'),
  },
  mockup: {
    system: line(64),
    lock: line(64),
    preset: choice('auto', '390', '1440', 'custom'),
    width: int(1, 4000),
    theme: choice('light', 'dark', 'both'),
    // Legacy (#7244): accepted so stored blocks stay valid; the page fits the content instead.
    height: int(0, 100_000),
    toolbarLabels: line(512),
    markup: custom(markup),
    // Several screens (#7449) in place of `markup`, laid out as an image block's images.
    screens: custom(screens),
    layout: choice('carousel', 'grid', 'single'),
  },
  'work-bundle': {
    page: { kind: 'id' },
    number: int(1, 0xffffffff),
    work: line(2000),
    editable: bool,
    tickets: custom(tickets),
  },
  'page-view': {
    label: line(128),
    rows: custom(rows),
    filters: custom(filters),
    columns: custom(columnNames),
    sort: choice('updated', 'title'),
    limit: int(1, 200),
    groupBy: choice('state', 'project', 'owner', 'none'),
    state: choice('auto', 'loading', 'empty', 'error'),
    density: choice('compact', 'comfortable'),
    selected: line(128),
    selectable: bool,
  },
  // A chart is data only (#6746): the page draws it, nothing in it is markup or script.
  chart: {
    kind: choice('bar', 'stacked-bar', 'meter'),
    title: custom((value) => nonempty(value, 128)),
    categories: custom(categories),
    series: custom(chartSeries),
    max: int(1, Number.MAX_SAFE_INTEGER),
    // Values are whole numbers; one is shown divided by 10^decimals (625 at 1 is 62.5).
    decimals: int(0, 3),
  },
  // A diagram's text is its Mermaid source (#6746); the page draws only what it admits.
  diagram: { title: line(128) },
  // A topic holds its own blocks and stands on the page itself (#9479). Its text is its title. An
  // archived one is the line that is left here: its blocks are on a page with the topic's ID.
  topic: {
    code: { kind: 'custom', check: (value) => requireValue(validTopicCode(value)) },
    progress: choice('done', 'off'),
    owner: custom((value) => {
      const map = keys(value, ['id', 'name']);
      coreIdentity(map.id);
      nonempty(map.name, 128);
    }),
    archived: custom((value) => {
      const map = keys(value, ['at', 'by']);
      requireValue(
        Number.isSafeInteger(map.at) && (map.at as number) >= 0 && (map.at as number) <= MAX_TIME,
      );
      nonempty(map.by, 128);
    }),
  },
};
/** Whether a block of type `parent` may hold one of type `child`: a card holds no container, and a
 * topic holds everything but a topic. A table's rows are not blocks. */
export function holds(parent: string | undefined, child: string): boolean {
  if (child === 'topic' || child === ROW) return false;
  return parent === 'topic' || (parent === 'card' && child !== 'card');
}
/** Whether a block is on the page: neither it nor a block it is in is deleted. */
export function onPage(blocks: Readonly<Record<string, BlockEntry>>, id: string): boolean {
  const seen = new Set<string>();
  for (let at = id; at !== ROOT && !seen.has(at) && blocks[at]; at = blocks[at]!.parent) {
    if (blocks[at]!.deleted !== undefined) return false;
    seen.add(at);
  }
  return true;
}
/** What a type's props may hold in all, as canonical JSON bytes. */
function propsBytes(type: string): number {
  return type === 'mockup'
    ? 72 * 1024
    : type === 'question'
      ? QUESTION_PROPS_BYTES
      : type === 'image' || type === 'page-view'
        ? 32 * 1024
        : BLOCK_PROPS_BYTES;
}

/** The props of one block: only keys of its type's schema, each valid, within the type's size. */
/** The types a block may change between, keeping its ID, text and what points at it (#6742). */
export const RETYPE_TYPES = [
  'paragraph',
  'heading',
  'list',
  'todo',
  'quote',
  'callout',
  'code',
] as const;

/** The text types that turn into a question, and back (#7452): the retype types but code. */
export const QUESTION_RETYPE_TYPES = RETYPE_TYPES.filter((type) => type !== 'code');

/** Whether a block of `type` may hold the prop `name` with this `value`: a retype keeps a prop the
 * two types share only when its value is one the new type allows (#6742). */
export function keepsProp(type: string, name: string, value: unknown): boolean {
  const schema = SCHEMA[type] ?? {};
  if (!Object.hasOwn(schema, name)) return false;
  try {
    checkProp(schema[name]!, value);
    return true;
  } catch {
    return false;
  }
}

export function validateProps(type: string, props: unknown) {
  const map = object(props);
  requireValue(byteLength(canonical(props)) <= propsBytes(type));
  const schema = SCHEMA[type] ?? {};
  for (const [key, value] of Object.entries(map)) {
    const prop = Object.hasOwn(schema, key) ? schema[key]! : undefined;
    requireValue(prop !== undefined);
    checkProp(prop, value);
  }
  // A mockup draws its markup or its screens, one of the two; a work card nothing without its page,
  // and a chart nothing without its kind, title and data.
  if (type === 'mockup')
    requireValue(Object.hasOwn(map, 'markup') !== Object.hasOwn(map, 'screens'));
  if (type === 'heading' && map.topic === true) requireValue((map.level ?? 2) === 2);
  if (type === 'work-bundle') requireValue(Object.hasOwn(map, 'page'));
  if (type === 'chart') chart(map);
  // Round N has the N - 1 rounds before it, and the first round has none (#7452).
  if (type === 'question')
    requireValue(
      (typeof map.round === 'number' ? map.round : 1) ===
        (Array.isArray(map.rounds) ? map.rounds.length : 0) + 1,
    );
}

/** One prop's value against its kind. */
function checkProp(prop: Prop, value: unknown) {
  switch (prop.kind) {
    case 'bool':
      requireValue(typeof value === 'boolean');
      break;
    case 'enum':
      requireValue(typeof value === 'string' && prop.values.includes(value));
      break;
    case 'int':
      requireValue(
        Number.isSafeInteger(value) &&
          (value as number) >= prop.low &&
          (value as number) <= prop.high,
      );
      break;
    case 'text':
      plain(value, prop.max);
      break;
    case 'date':
      requireValue(
        typeof value === 'string' &&
          /^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])$/.test(value),
      );
      break;
    case 'id':
      id(value);
      break;
    case 'custom':
      prop.check(value);
      break;
  }
}

function validateBlock(key: string, block: unknown, all: Record<string, unknown>) {
  const map = keys(block, ['type', 'parent', 'pos', 'props'], ['text', 'cells', 'deleted']);
  requireValue(typeof map.type === 'string' && typeof map.parent === 'string');
  const type = map.type;
  const parent = map.parent;
  requireValue(parent !== key && validPos(map.pos));
  if (Object.hasOwn(map, 'deleted'))
    requireValue(
      Number.isSafeInteger(map.deleted) &&
        (map.deleted as number) >= 0 &&
        (map.deleted as number) <= MAX_TIME,
    );
  const parentBlock = Object.hasOwn(all, parent) ? all[parent] : undefined;
  const parentType =
    parentBlock !== null && typeof parentBlock === 'object'
      ? ((parentBlock as Record<string, unknown>).type as string | undefined)
      : undefined;
  if (type === ROW) {
    requireValue(
      object(map.props) &&
        Object.keys(map.props as object).length === 0 &&
        !Object.hasOwn(map, 'text'),
    );
    requireValue(parentType === 'table');
    const cells = object(map.cells);
    requireValue(Object.keys(cells).length <= BLOCK_ROW_CELLS);
    for (const [column, cell] of Object.entries(cells)) {
      columnId(column);
      validateRich(cell, true, BLOCK_CELL_BYTES);
    }
    return;
  }
  requireValue((BLOCK_TYPES as readonly string[]).includes(type) && !Object.hasOwn(map, 'cells'));
  requireValue(parent === ROOT || holds(parentType, type));
  // An archived topic is drawn as a line, so nobody would see a block in it. Deleted ones may stay.
  if (parentType === 'topic' && !Object.hasOwn(map, 'deleted'))
    requireValue(!Object.hasOwn(object((parentBlock as BlockEntry).props), 'archived'));
  validateProps(type, map.props);
  if (hasText(type)) {
    requireValue(Object.hasOwn(map, 'text'));
    validateRich(map.text, richType(type), BLOCK_TEXT_BYTES);
  } else requireValue(!Object.hasOwn(map, 'text'));
}

/** The whole `blocks` value: at most `BLOCKS` entries (tombstones included), every one valid, no
 * table holding too many rows, and the whole within the document size. */
export function validateBlocks(blocks: unknown): asserts blocks is Record<string, BlockEntry> {
  const all = object(blocks);
  const entries = Object.entries(all);
  requireValue(entries.length <= BLOCKS);
  const rowsOf = new Map<string, number>();
  const codes = new Set<string>();
  for (const [key, block] of entries) {
    id(key);
    validateBlock(key, block, all);
    const code = (block as BlockEntry).props.code;
    if (validTopicCode(code)) {
      requireValue(topicDigits(key).startsWith(code.slice(2)) && !codes.has(code));
      codes.add(code);
    }
    if ((block as Record<string, unknown>).type === ROW) {
      const parent = (block as Record<string, string>).parent!;
      const count = (rowsOf.get(parent) ?? 0) + 1;
      rowsOf.set(parent, count);
      requireValue(count <= BLOCK_TABLE_ROWS);
    }
  }
  // The order of the keys does not change the size.
  requireValue(byteLength(JSON.stringify(blocks)) <= BLOCK_DOCUMENT_BYTES);
}
