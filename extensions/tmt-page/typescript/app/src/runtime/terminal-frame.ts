/** Browser adapter for the role-only portable terminal renderer. */
import * as React from 'react';
// Portable grid v2. Keep palette resolution and DOM work in TerminalFrame.
import tokens from '../../../../../../design/tokens/tokens.json' with { type: 'json' };

type Role = keyof typeof tokens.color;
type Surface = 'idle' | 'hot' | 'disabled' | null;
export type Cell = {
  glyph: string;
  underlay: Role | null;
  fg: Role | null;
  bg: Role | null;
  bold: boolean;
  chip_surface: Surface;
  heat_level?: 0 | 1 | 2 | 3 | 4 | 5;
  continuation: boolean;
};
type Hit = { rect: { x: number; y: number; width: number; height: number }; id: string };
export type Grid = { version: number; width: number; height: number; cells: Cell[]; hits: Hit[] };

function fail(code: string): never {
  throw new Error(code);
}
const utf8 = new TextEncoder();
const graphemes = new Intl.Segmenter('en', { granularity: 'grapheme' });
function bounded(s: unknown, limit: number, code: string): string {
  if (
    typeof s !== 'string' ||
    s.length > limit ||
    /[\uD800-\uDFFF]/u.test(s) ||
    utf8.encode(s).length > limit
  )
    fail(code);
  return s;
}
function checkStrings(value: unknown): void {
  if (typeof value === 'string') {
    bounded(value, 4096, 'string_size');
    if (value.length > 16)
      for (const { segment } of graphemes.segment(value)) {
        if (segment.length > 16 && utf8.encode(segment).length > 64) fail('string_size');
      }
  } else if (value !== null && typeof value === 'object') {
    for (const [key, child] of Object.entries(value)) {
      bounded(key, 4096, 'string_size');
      checkStrings(child);
    }
  }
}
function parseProps(input: string): unknown {
  let depth = 0,
    quoted = false,
    escaped = false;
  for (const c of input) {
    if (escaped) escaped = false;
    else if (quoted && c === '\\') escaped = true;
    else if (c === '"') quoted = !quoted;
    else if (!quoted && (c === '[' || c === '{')) {
      if (++depth > 32) fail('depth');
    } else if (!quoted && (c === ']' || c === '}')) depth = Math.max(0, depth - 1);
  }
  let value: unknown;
  try {
    value = JSON.parse(input);
  } catch {
    fail('json');
  }
  checkStrings(value);
  return value;
}

type Decoder<T> = (value: unknown) => T;
function fields<T extends Record<string, Decoder<unknown>>>(schema: T) {
  return (value: unknown) => {
    if (!value || typeof value !== 'object' || Array.isArray(value)) fail('props');
    for (const key of Object.keys(value)) if (!Object.hasOwn(schema, key)) fail('props');
    const result: Record<string, unknown> = {};
    for (const [key, read] of Object.entries(schema))
      result[key] = read((value as Record<string, unknown>)[key]);
    return result as { [K in keyof T]: ReturnType<T[K]> };
  };
}
const nullable =
  <T>(read: Decoder<T>) =>
  (v: unknown) =>
    v === null ? null : read(v);
const list =
  <T>(read: Decoder<T>, max = 256) =>
  (v: unknown): T[] => {
    if (!Array.isArray(v)) fail('props');
    if (v.length > max) fail('collection_size');
    return v.map(read);
  };
const str = (v: unknown) => (typeof v === 'string' ? v : fail('props'));
const bool = (v: unknown) => (typeof v === 'boolean' ? v : fail('props'));
const role = (v: unknown) =>
  typeof v === 'string' && Object.hasOwn(tokens.color, v) ? (v as Role) : fail('props');
const integer = (v: unknown) =>
  typeof v === 'number' && Number.isInteger(v) && v >= 0 && v <= 65535 ? v : fail('props');
function decimal(v: unknown): bigint {
  if (v === undefined) fail('props');
  if (typeof v !== 'string' || v.length > 20 || !/^(0|[1-9][0-9]*)$/.test(v)) fail('decimal');
  const n = BigInt(v);
  return n <= 18446744073709551615n ? n : fail('decimal');
}

// Strip terminal controls and hidden direction markers before fitting labels.
function singleLine(text: string, escape = false) {
  let out = '';
  const chars = Array.from(text);
  for (let i = 0; i < chars.length; i++) {
    const c = chars[i];
    if (c === '\t') {
      out += '    ';
      continue;
    }
    if (c === '\n' || c === '\u2028' || c === '\u2029') {
      out += escape ? (c === '\n' ? '\\n' : '\\u{' + c.charCodeAt(0).toString(16) + '}') : ' ';
      continue;
    }
    if (c === '\x1b' || /[\u0090\u0098\u009b\u009d-\u009f]/u.test(c)) {
      const kind = c === '\x1b' ? chars[++i] : String.fromCharCode(c.charCodeAt(0) - 64);
      if (kind === '[') {
        while (++i < chars.length && !/[@-~]/.test(chars[i])) continue;
      } else if (kind && ']PX^_'.includes(kind)) {
        while (++i < chars.length) {
          if (chars[i] === '\x07' || chars[i] === '\u009c') break;
          if (chars[i] === '\x1b') {
            if (chars[i + 1] === '\\') i++;
            break;
          }
        }
      }
      continue;
    }
    if (
      !/[\p{Cc}\u061c\u180e\u200b\u200e\u200f\u202a-\u202e\u2060-\u2064\u2066-\u206f\ufeff\ufff9-\ufffb]/u.test(
        c,
      )
    )
      out += c;
  }
  return out;
}
function columns(glyph: string) {
  if (/\p{Mc}/u.test(glyph) && !/^\p{Mc}/u.test(glyph)) return 2;
  if (/^[\p{Mark}\p{Default_Ignorable_Code_Point}]+$/u.test(glyph)) return 0;
  if (/[\p{Emoji_Presentation}\uFE0F]/u.test(glyph) && !glyph.includes('\uFE0E')) return 2;
  return /^[\u1100-\u115f\u2329\u232a\u2e80-\u303e\u3040-\ua4cf\uac00-\ud7a3\uf900-\ufaff\ufe10-\ufe19\ufe30-\ufe6f\uff01-\uff60\uffe0-\uffe6\u{16fe0}-\u{18dff}\u{1b000}-\u{1b2ff}\u{1f200}-\u{1f251}\u{20000}-\u{3fffd}]/u.test(
    glyph,
  )
    ? 2
    : 1;
}
function widthOf(text: string) {
  let n = 0;
  for (const { segment } of graphemes.segment(text)) n += columns(segment);
  return n;
}
function fit(text: string, width: number) {
  if (width <= 0) return '';
  if (widthOf(text) <= width) return text;
  let result = '',
    used = 0;
  for (const { segment } of graphemes.segment(text)) {
    used += columns(segment);
    if (used >= width) break;
    result += segment;
  }
  return result + '…';
}
function padded(text: string, width: number) {
  const shown = fit(text, width);
  return shown + ' '.repeat(width - widthOf(shown));
}
function cell(
  glyph: string,
  fg: Role | null,
  bg: Role | null = null,
  bold = false,
  chip: Surface = null,
  continuation = false,
): Cell {
  return { glyph, underlay: null, fg, bg, bold, chip_surface: chip, continuation };
}
function canvas(width: number, height: number, clear: boolean) {
  const cells = Array.from({ length: width * height }, () => cell(' ', clear ? 'text' : null));
  const hits: Hit[] = [];
  function write(
    x: number,
    y: number,
    text: string,
    fg: Role | null,
    limit = width - x,
    bold = false,
    bg: Role | null = null,
    chip: Surface = null,
  ) {
    const end = Math.min(width, x + limit);
    for (const { segment } of graphemes.segment(text)) {
      const n = columns(segment);
      if (n === 0) continue;
      if (x + n > end) break;
      cells[y * width + x++] = cell(segment, fg, bg, bold, chip);
      if (n === 2) cells[y * width + x++] = cell('', fg, bg, bold, chip, true);
    }
  }
  function hit(x: number, y: number, w: number, id: bigint) {
    hits.push({ rect: { x, y, width: w, height: 1 }, id: id.toString() });
  }
  return { cells, hits, width, height, write, hit };
}
type Canvas = ReturnType<typeof canvas>;
function component<T>(read: Decoder<T>, paint: (c: Canvas, p: T) => void, clear = false) {
  return (input: unknown, width: number, height: number): Grid => {
    const props = read(input);
    const c = canvas(width, height, clear);
    paint(c, props);
    return { version: 2, width, height, cells: c.cells, hits: c.hits };
  };
}

const ruleFields = { title: str, note: nullable(str), note_role: nullable(role), focused: bool };
const readRule = fields(ruleFields);
function rule({ width, write }: Canvas, p: ReturnType<typeof readRule>) {
  const title = singleLine(p.title);
  if (!title) {
    write(0, 0, '─'.repeat(width), 'dim');
    return;
  }
  const size = widthOf(title);
  const prefix = Math.min(width, 3);
  write(0, 0, '── ', 'dim', prefix);
  const budget = Math.min(width - prefix, size + 1);
  write(prefix, 0, padded(title + ' ', budget), p.focused ? 'text' : 'muted');
  const after = prefix + budget;
  if (p.note && size + widthOf(p.note) + 9 <= width) {
    const x = width - widthOf(p.note) - 3;
    write(after, 0, '─'.repeat(x - after - 1), 'dim');
    write(x, 0, p.note, p.note_role);
    write(width - 3, 0, ' ──', 'dim');
  } else write(after, 0, '─'.repeat(width - after), 'dim');
}
const paneRule = component(fields({ ...ruleFields, ascii: bool }), (c, p) => {
  rule(c, { ...p, focused: false });
  if (!p.focused) return;
  for (let x = 0; x < c.width; x++) {
    const item = c.cells[x];
    if (item.glyph !== '─') continue;
    item.glyph = x === 0 && p.ascii ? '>' : '━';
    item.underlay = item.fg;
    item.fg = 'text';
    item.bold = x === 0;
  }
});
const frame = component(
  fields({ title: str, focused: bool, ascii: bool, back_hint: bool }),
  ({ width, height, write }, p) => {
    if (height < 3 || width < 3) return;
    const [line, left, right, side, bl, br] = p.ascii
      ? p.focused
        ? '=++#++'
        : '-++|++'
      : p.focused
        ? '━┏┓┃┗┛'
        : '─┌┐│└┘';
    const boxed = height >= 6;
    const marker = p.focused && p.ascii ? '> ' : '';
    const hint = p.focused && p.back_hint ? ' · Esc back' : '';
    const title = singleLine(p.title, true);
    const budget = Math.min(widthOf(title), Math.max(0, width - 5 - marker.length - hint.length));
    const head = ' ' + marker + padded(title, budget) + hint + ' ';
    const after = 2 + widthOf(head);
    const border = p.focused ? 'text' : 'dim';
    write(0, 0, (boxed ? left : line) + line, border);
    write(2, 0, head, p.focused ? 'text' : 'muted', width - 2, p.focused);
    write(after, 0, line.repeat(Math.max(0, width - after - 1)) + (boxed ? right : line), border);
    if (boxed) {
      for (let y = 1; y < height - 1; y++) {
        write(0, y, side, border);
        write(width - 1, y, side, border);
      }
      write(0, height - 1, bl + line.repeat(width - 2) + br, border);
    }
  },
);
const chips = component(
  fields({
    label: str,
    chips: list(fields({ id: decimal, label: str, gap: str, enabled: bool })),
    selected: nullable(integer),
    cursor: nullable(integer),
    active: bool,
  }),
  ({ width, write, hit }, p) => {
    for (const index of [p.selected, p.cursor])
      if (index !== null && index >= p.chips.length) fail('props');
    write(0, 0, p.label, 'muted');
    let x = widthOf(p.label);
    for (const [index, item] of p.chips.entries()) {
      const label = ' ' + item.label + ' ',
        size = widthOf(label);
      if (x + size > width) break;
      const hot = p.selected === index || (p.active && p.cursor === index);
      const surface = !item.enabled ? 'disabled' : hot ? 'hot' : null;
      write(x, 0, label, surface ? 'text' : 'muted', size, false, null, surface);
      if (item.enabled) hit(x, 0, size, item.id);
      x += size;
      write(x, 0, item.gap, 'muted');
      x += widthOf(item.gap);
    }
  },
);
const gauge = component(
  fields({
    label: str,
    label_width: integer,
    numerator: decimal,
    denominator: decimal,
    total: nullable(str),
    filled_role: role,
    rest_role: role,
  }),
  ({ width, write }, p) => {
    const n = p.numerator < p.denominator ? p.numerator : p.denominator;
    const d = p.denominator;
    const round = (scale: number) => (d === 0n ? 0 : Number((n * BigInt(scale) + d / 2n) / d));
    const percent = d === 0n ? '—' : round(100) + '%';
    const label = Math.min(p.label_width, width);
    write(0, 0, fit(p.label, label), 'text', label);
    const start = label + 1;
    const available =
      width - start - 2 - percent.length - (p.total === null ? 0 : 3 + widthOf(p.total));
    if (available < 0) return;
    const count = Math.min(available, 24),
      filled = round(count);
    write(start, 0, '█'.repeat(filled), p.filled_role);
    write(start + filled, 0, '·'.repeat(count - filled), p.rest_role);
    const x = start + count + 2;
    write(x, 0, percent, 'text');
    if (p.total !== null) write(x + percent.length + 3, 0, p.total, 'text');
  },
  true,
);
const blocks = ' ▁▂▃▄▅▆▇█';
const points = list(nullable(decimal), 4096);
const ceil = (n: bigint, d: bigint) => (n + d - 1n) / d;
const spark = component(
  fields({ points, scale: decimal, unavailable: bool }),
  ({ width, write }, p) => {
    const count = p.points.length;
    if (count > width) return;
    for (const [i, value] of p.points.entries()) {
      const glyph = p.unavailable
        ? ' '
        : value === null
          ? '·'
          : blocks[Math.min(8, Number(ceil(value * 8n, p.scale || 1n)))];
      const start = Math.floor((width * i) / count);
      write(start, 0, glyph.repeat(Math.floor((width * (i + 1)) / count) - start), 'muted');
    }
  },
);
const bars = component(
  fields({
    points: list(fields({ used: nullable(decimal), saved: nullable(decimal) }), 4096),
    used_role: role,
    saved_role: role,
    missing_role: role,
  }),
  ({ width, height, write }, p) => {
    if (!p.points.length) {
      write(0, 0, 'No aligned used/saved observations yet', p.missing_role);
      return;
    }
    let max = 1n;
    for (const { used, saved } of p.points)
      if (used !== null && saved !== null && saved <= used && used > max) max = used;
    for (let y = 0; y < Math.min(2, height); y++) {
      const level = (n: bigint) => Math.max(0, Math.min(8, Number(n) - (1 - y) * 8));
      for (let x = 0; x < width; x++) {
        const { used, saved } = p.points[Math.floor((x * p.points.length) / width)];
        if (used === null || saved === null || saved > used) {
          write(x, y, '·', p.missing_role);
          continue;
        }
        const top = level(ceil(used * 16n, max)),
          base = level((saved * 16n) / max);
        const split = base > 0 && base < top;
        write(
          x,
          y,
          blocks[split ? base : top],
          base ? p.saved_role : p.used_role,
          1,
          false,
          split ? p.used_role : null,
        );
      }
    }
  },
  true,
);
const activity = component(
  fields({ values: points, selected: bool }),
  ({ width, cells }, p) => {
    const max = p.values.reduce<bigint>((m, v) => (v !== null && v > m ? v : m), 0n);
    for (const [i, value] of p.values.slice(0, width).entries()) {
      const glyph =
        value === null ? '·' : value === 0n ? '▁' : '▂▃▄▅▆█'[Number(ceil(value * 6n, max)) - 1];
      const item = cell(glyph, value ? 'text' : p.selected ? 'muted' : 'dim');
      if (p.selected) item.underlay = 'selection';
      cells[i] = item;
    }
  },
  true,
);

const marks = {
  working: '●',
  waiting: '◆',
  blocked: '✕',
  review: '◐',
  idle: '◌',
  offline: '○',
  ended: '○',
  shell: '▪',
};
const mark = component(
  fields({ state: str, label: str, emphasis: bool }),
  ({ width, write }, p) => {
    if (!Object.hasOwn(marks, p.state)) fail('props');
    const glyph = marks[p.state as keyof typeof marks];
    const label = fit(glyph + ' ' + p.label, width);
    if (!label.startsWith(glyph)) {
      write(0, 0, label, 'muted');
      return;
    }
    const fg = p.state === 'waiting' || p.state === 'blocked' ? p.state : 'muted';
    write(0, 0, glyph, fg, 1, p.emphasis && fg !== 'muted');
    write(1, 0, label.slice(glyph.length), 'muted');
  },
  true,
);
const more = component(
  fields({ count: decimal, direction: (v) => (v === undefined ? 'down' : str(v)), ascii: bool }),
  ({ width, write }, p) => {
    const arrows = p.ascii
      ? { down: 'v', up: '^', right: '>' }
      : { down: '↓', up: '↑', right: '→' };
    const direction = p.direction;
    if (direction !== 'truncated' && !Object.hasOwn(arrows, direction)) fail('props');
    const label =
      direction === 'truncated'
        ? '+' + p.count + ' more'
        : p.count + ' more ' + arrows[direction as keyof typeof arrows];
    write(0, 0, padded(label, width), 'dim');
  },
);
const line = (v: unknown) => singleLine(str(v));
const table = component(
  fields({
    columns: list(fields({ header: line, width: integer, role, right_aligned: bool })),
    rows: list(fields({ values: list(line), selected: bool, id: nullable(decimal) })),
  }),
  ({ width, height, cells, write, hit }, p) => {
    if (p.rows.some((r) => r.values.length > p.columns.length)) fail('props');
    const rows = p.rows.slice(0, height - 1);
    let x = 0;
    for (const [i, col] of p.columns.entries()) {
      if (
        col.width > width - x ||
        widthOf(col.header) > col.width ||
        p.rows.some((row) => widthOf(row.values[i] ?? '') > col.width)
      )
        continue;
      const left = (text: string) => x + (col.right_aligned ? col.width - widthOf(text) : 0);
      write(left(col.header), 0, col.header, 'muted');
      for (const [index, row] of rows.entries()) {
        const value = row.values[i];
        if (value !== undefined) write(left(value), index + 1, value, col.role);
      }
      x += col.width + 1;
    }
    for (const [index, row] of rows.entries()) {
      const y = index + 1;
      if (row.selected) for (let j = 0; j < width; j++) cells[y * width + j].underlay = 'selection';
      if (row.id !== null) hit(0, y, width, row.id);
    }
  },
  true,
);
const text = component(
  fields({
    spans: list(fields({ text: line, role, bold: (v) => (v === undefined ? false : bool(v)) })),
  }),
  ({ width, write }, p) => {
    let x = 0;
    for (const span of p.spans) {
      if (x >= width) break;
      write(x, 0, span.text, span.role, width - x, span.bold);
      x += widthOf(span.text);
    }
  },
  true,
);
const components = {
  'section-rule': component(readRule, rule),
  'pane-rule': paneRule,
  'pane-frame': frame,
  'chip-row': chips,
  gauge,
  sparkline: spark,
  'stacked-bars': bars,
  mark,
  'more-hint': more,
  'activity-cells': activity,
  'totals-table': table,
  text,
};
export function registry() {
  return JSON.stringify({ version: 1, components: Object.keys(components) });
}
export function render(name: string, props: string, width: number, height: number): string {
  try {
    if (![width, height].every((n) => Number.isInteger(n) && n >= 1 && n <= 512))
      fail('dimensions');
    bounded(name, 64, 'unknown_component');
    bounded(props, 65536, 'input_size');
    if (!Object.hasOwn(components, name)) fail('unknown_component');
    if (height > 256 || width * height > 32768) fail('dimensions');
    const grid = components[name as keyof typeof components](parseProps(props), width, height);
    const output = JSON.stringify(grid);
    if (utf8.encode(output).length > 16 * 1024 * 1024) fail('output_size');
    return output;
  } catch (error) {
    if (error instanceof Error) throw JSON.stringify({ code: error.message });
    throw error;
  }
}

type Props = {
  component: string;
  width: number;
  height: number;
  look?: 'tmt' | 'tmt-light' | 'terminal' | 'NO_COLOR';
  onHit?: (id: string) => void;
  [prop: string]: unknown;
};
const colors = tokens.color as Record<string, { dark: string; light: string; terminal: string }>;
// The terminal fallback's representative ANSI colors are the same as theme.rs ANSI_RGB.
const ansi: Record<string, string> = {
  black: '#000000',
  red: '#cd3131',
  green: '#0dbc79',
  yellow: '#e5e510',
  blue: '#2472c8',
  magenta: '#bc3ebc',
  cyan: '#11a8cd',
  white: '#e5e5e5',
  'bright black': '#666666',
  'bright red': '#f14c4c',
  'bright green': '#23d18b',
  'bright yellow': '#f5f543',
  'bright blue': '#3b8eea',
  'bright magenta': '#d670d6',
  'bright cyan': '#29b8cd',
  'bright white': '#ffffff',
};
const backgrounds = new Set([
  'selection',
  'track',
  'keycap',
  'keycap-selected',
  'attachment',
  'conversation',
]);

/** Resolve the same role, chip and no-colour modifiers as the native grid adapter. */
function paintCell(cell: Cell, look: NonNullable<Props['look']>) {
  const light = look === 'tmt-light';
  const defaults = {
    fg: light ? tokens.color.text.light : tokens.color.text.dark,
    bg: light ? tokens.surface.paper.light : tokens.surface.term.dark,
  };
  let fg = defaults.fg;
  let bg = defaults.bg;
  let dim = false;
  let bold = cell.bold;
  let reverse = false;
  const roleColor = (role: string | null) => {
    if (!role || !colors[role] || look === 'NO_COLOR') return undefined;
    return look === 'terminal'
      ? ansi[colors[role].terminal]
      : colors[role][light ? 'light' : 'dark'];
  };
  const apply = (role: string | null) => {
    if (!role || !colors[role] || look === 'NO_COLOR') return;
    if (look === 'terminal') {
      dim ||= colors[role].terminal === 'dim';
      reverse ||= colors[role].terminal === 'reverse';
    }
    const color = roleColor(role);
    if (color) {
      if (backgrounds.has(role)) bg = color;
      else fg = color;
    }
  };
  if (cell.heat_level !== undefined) {
    if (look === 'terminal') {
      const step = cell.heat_level;
      bg = [
        ansi.black,
        ansi['bright black'],
        ansi['bright black'],
        ansi.white,
        ansi.white,
        ansi['bright white'],
      ][step]!;
      fg = step < 3 ? ansi['bright white']! : ansi.black!;
    } else if (look !== 'NO_COLOR') {
      // Match screen::neutral_ramp: interpolate the greys of Track and Text.
      const grey = (hex: string) =>
        Math.floor(
          (parseInt(hex.slice(1, 3), 16) +
            parseInt(hex.slice(3, 5), 16) +
            parseInt(hex.slice(5, 7), 16)) /
            3,
        );
      const end = light ? 'light' : 'dark';
      const value = Math.floor(
        (grey(colors.track![end]) * (5 - cell.heat_level) +
          grey(colors.text![end]) * cell.heat_level) /
          5,
      );
      bg = `rgb(${value}, ${value}, ${value})`;
      const channel = value / 255;
      const luminance = channel <= 0.04045 ? channel / 12.92 : ((channel + 0.055) / 1.055) ** 2.4;
      fg = (luminance + 0.05) / 0.05 >= 1.05 / (luminance + 0.05) ? '#000000' : '#ffffff';
    }
  } else if (cell.chip_surface) {
    const hot = cell.chip_surface === 'hot';
    if (look === 'NO_COLOR') {
      reverse = cell.chip_surface !== 'disabled';
      dim = cell.chip_surface === 'disabled';
      bold ||= hot;
    } else if (look === 'terminal') {
      apply(hot ? 'selection' : 'track');
      dim ||= cell.chip_surface === 'disabled';
      bold ||= hot;
    } else {
      bg = colors[hot ? 'selection' : 'track'][light ? 'light' : 'dark'];
      fg = light ? '#000000' : '#ffffff';
      dim = cell.chip_surface === 'disabled';
    }
  } else {
    apply(cell.underlay);
    apply(cell.fg);
  }
  if (look === 'NO_COLOR' && cell.underlay === 'selection') reverse = true;
  if (cell.bg) bg = backgrounds.has(cell.bg) ? defaults.bg : (roleColor(cell.bg) ?? defaults.bg);
  if (reverse) [fg, bg] = [bg, fg];
  return {
    color: dim ? `color-mix(in srgb, ${fg} 65%, ${bg})` : fg,
    backgroundColor: bg,
    fontWeight: bold ? '700' : '400',
  };
}
/** One immutable cell grid; hit IDs remain decimal strings for the caller. */
export function TerminalFrame({ component, width, height, look = 'tmt', onHit, ...props }: Props) {
  let grid: Grid;
  try {
    grid = JSON.parse(render(component, JSON.stringify(props), width, height)) as Grid;
  } catch {
    return React.createElement('span', { role: 'status' }, 'Part unavailable');
  }
  return TerminalGrid({ grid, width, height, look, onHit });
}

export function TerminalGrid({
  grid,
  width,
  height,
  look,
  onHit,
}: Pick<Props, 'width' | 'height' | 'onHit'> & { grid: Grid; look: NonNullable<Props['look']> }) {
  if (
    grid.version !== 2 ||
    grid.cells.some(
      (cell) =>
        cell.heat_level !== undefined &&
        (!Number.isInteger(cell.heat_level) || cell.heat_level < 0 || cell.heat_level > 5),
    ) ||
    grid.width !== width ||
    grid.height !== height ||
    grid.cells.length !== width * height
  )
    return React.createElement('span', { role: 'status' }, 'Part unavailable');
  const light = look === 'tmt-light';
  const cells = grid.cells.flatMap((cell, index) => {
    if (cell.continuation) return [];
    const x = index % width;
    const y = Math.floor(index / width);
    const wide = x + 1 < width && grid.cells[index + 1]?.continuation;
    // Wide fallback glyphs normally have a 1em advance, which can be narrower than two mono cells.
    // Scale only the ink: the painted cell, grid geometry and hit rectangles keep their native spans.
    return [
      React.createElement(
        'span',
        {
          key: index,
          style: {
            gridColumn: `${x + 1} / span ${wide ? 2 : 1}`,
            gridRow: y + 1,
            textAlign: wide ? 'center' : undefined,
            ...paintCell(cell, look),
          },
        },
        wide &&
          cell.glyph &&
          !cell.glyph.includes(' ') &&
          (cell.heat_level === undefined || look === 'NO_COLOR')
          ? React.createElement(
              'span',
              {
                style: {
                  display: 'inline-block',
                  transform: 'scaleX(calc(2ch / 1em))',
                },
              },
              cell.glyph,
            )
          : cell.heat_level !== undefined && look !== 'NO_COLOR'
            ? ' '
            : cell.glyph || ' ',
      ),
    ];
  });
  const hits = onHit
    ? grid.hits.map(({ id, rect }) =>
        React.createElement('button', {
          key: id,
          type: 'button',
          'aria-label': `Terminal control ${id}`,
          onClick: () => onHit(id),
          style: {
            position: 'absolute',
            left: `${rect.x}ch`,
            top: `${rect.y * 1.4}em`,
            width: `${rect.width}ch`,
            height: `${rect.height * 1.4}em`,
            opacity: 0,
            cursor: 'pointer',
          },
        }),
      )
    : [];
  return React.createElement(
    'span',
    {
      style: {
        display: 'grid',
        width: 'max-content',
        position: 'relative',
        gridTemplateColumns: `repeat(${width}, 1ch)`,
        gridTemplateRows: `repeat(${height}, 1.4em)`,
        fontFamily: 'var(--tmt-ui-font-mono, monospace)',
        fontVariantLigatures: 'none',
        lineHeight: 1.4,
        whiteSpace: 'pre',
        color: light ? tokens.color.text.light : tokens.color.text.dark,
        backgroundColor: light ? tokens.surface.paper.light : tokens.surface.term.dark,
      },
    },
    ...cells,
    ...hits,
  );
}
