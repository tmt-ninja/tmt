// A board as an agent reads and writes it (#9466, step 1): things, words and what joins what. It is
// ours: nothing of the drawing component's own file format goes out or comes in.

import { edgePoint, heldPoint, holdOf, type End, type Hold, type Shape } from './hold.js';

export type Place = readonly [x: number, y: number, width: number, height: number];
export const COLORS = {
  ink: '#1f1e1b',
  red: '#b33a2a',
  orange: '#9e4a15',
  green: '#2a6f48',
  blue: '#2a67b0',
  purple: '#6a5aa8',
} as const;
export type Color = keyof typeof COLORS;

export interface BoardItem {
  readonly id: string;
  /** `box`, `note`, `words`, `arrow`, `line`, `picture`, `frame`, `mark`; another is kept as it came. */
  readonly kind: string;
  readonly at?: readonly number[];
  readonly text?: string;
  readonly shape?: 'ellipse' | 'diamond';
  readonly color?: Color;
  /** An arrow's ends: the items they are joined to. An end that is joined to nothing is left out. */
  readonly from?: string;
  readonly to?: string;
  readonly file?: string;
  readonly name?: string;
  /** The frame that holds it. */
  readonly in?: string;
  // What only a person's drawing needs. An agent does not get these and need not know them.
  /** Its place among the others, from below to above. */
  readonly order?: string;
  /** Whole degrees. */
  readonly angle?: number;
  /** Drawn by hand, not calm. */
  readonly hand?: true;
  readonly groups?: readonly string[];
  /** Whole half pixels: the start, from the left top corner of `at`, then the step to each point. */
  readonly line?: readonly number[];
  readonly fromAt?: Hold;
  readonly toAt?: Hold;
  /** Tenths of a pixel, where it is not the tool's own. */
  readonly thick?: number;
  /** The height of the letters, where it is not 16. */
  readonly size?: number | readonly [width: number, height: number];
  /** A person set the width of the words. */
  readonly wrap?: true;
  /** What a pen mark goes around, over, or ends at. Left out where the drawing does not say. */
  readonly around?: readonly string[];
  readonly over?: readonly string[];
  readonly near?: string;
  /** The picture under a pen mark that holds nothing whole, and which part of it, in percent:
   * left, top, width, height. */
  readonly on?: string;
  readonly part?: Place;
  readonly [other: string]: unknown;
}
export interface Board {
  readonly board: 1;
  readonly items: readonly BoardItem[];
}
export interface BoardEdit {
  readonly put?: readonly BoardItem[];
  readonly change?: readonly ({ readonly id: string } & Partial<BoardItem>)[];
  readonly remove?: readonly string[];
}

/** The part of a drawn element that this module reads. */
export interface Drawn {
  readonly id: string;
  readonly type: string;
  readonly x: number;
  readonly y: number;
  readonly width: number;
  readonly height: number;
  readonly isDeleted?: boolean;
  readonly strokeColor?: string;
  readonly text?: string;
  readonly originalText?: string;
  readonly containerId?: string | null;
  readonly fileId?: string | null;
  readonly points?: readonly (readonly [number, number])[];
  readonly startBinding?: { readonly elementId: string; readonly focus?: number } | null;
  readonly endBinding?: { readonly elementId: string; readonly focus?: number } | null;
  readonly angle?: number;
  readonly index?: string | null;
  readonly groupIds?: readonly string[];
  readonly frameId?: string | null;
  readonly name?: string | null;
  readonly roughness?: number;
  readonly strokeWidth?: number;
  readonly fontSize?: number;
  readonly autoResize?: boolean;
  readonly customData?: Record<string, unknown>;
}

type Point = readonly [number, number];
const SHAPES = new Set(['rectangle', 'ellipse', 'diamond']);
/** A mark ends "at" an item within this distance. */
const REACH = 28;

const round = (value: number) => Math.round(value);
const place = ({ x, y, width, height }: Drawn): Place => [
  round(Math.min(x, x + width)),
  round(Math.min(y, y + height)),
  round(Math.abs(width)),
  round(Math.abs(height)),
];
const inside = ([x, y]: Point, [left, top, width, height]: Place, by = 0) =>
  x >= left - by && x <= left + width + by && y >= top - by && y <= top + height + by;

function within([x, y]: Point, ring: readonly Point[]): boolean {
  let odd = false;
  for (let at = 0, last = ring.length - 1; at < ring.length; last = at++) {
    const [ax, ay] = ring[at]!;
    const [bx, by] = ring[last]!;
    if (ay > y !== by > y && x < ((bx - ax) * (y - ay)) / (by - ay) + ax) odd = !odd;
  }
  return odd;
}

/** What a pen line says about the items. It answers only where the drawing is clear: a ring says
 * what it holds, a line drawn through an item says so, and a line that ends at one item names it. */
export function readMark(
  points: readonly Point[],
  items: readonly { id: string; at: Place }[],
): Pick<BoardItem, 'around' | 'over' | 'near'> {
  const first = points[0];
  const last = points.at(-1);
  if (!first || !last || points.length < 2) return {};
  let length = 0;
  for (let at = 1; at < points.length; at++)
    length += Math.hypot(points[at]![0] - points[at - 1]![0], points[at]![1] - points[at - 1]![1]);
  const open = Math.hypot(last[0] - first[0], last[1] - first[1]);
  if (length > 120 && open < length * 0.18) {
    // Nine places of an item; a ring that cuts it in half says nothing about it.
    const held = items.filter(({ at: [x, y, width, height] }) => {
      let count = 0;
      for (const across of [0.1, 0.5, 0.9])
        for (const down of [0.1, 0.5, 0.9])
          if (within([x + width * across, y + height * down], points)) count++;
      return count >= 7;
    });
    return held.length ? { around: held.map(({ id }) => id) } : {};
  }
  const over = items.filter(({ at }) => {
    const crossed = points.filter((point) => inside(point, at));
    const across = crossed.map(([x]) => x);
    const down = crossed.map(([, y]) => y);
    return (
      crossed.length > 1 &&
      (Math.max(...across) - Math.min(...across) > at[2] * 0.6 ||
        Math.max(...down) - Math.min(...down) > at[3] * 0.8)
    );
  });
  if (over.length) return { over: over.map(({ id }) => id) };
  const ends = [first, last].flatMap((end) => items.filter(({ at }) => inside(end, at, REACH)));
  const near = [...new Set(ends.map(({ id }) => id))];
  return near.length === 1 ? { near: near[0]! } : {};
}

/** A ring around one button of a mockup: the part of the picture that it stands on. */
export function partOf(
  [x, y, width, height]: Place,
  pictures: readonly { id: string; at: Place }[],
): Pick<BoardItem, 'on' | 'part'> {
  // The uppermost picture is the one that a person sees there.
  const under = pictures.findLast(({ at }) => inside([x + width / 2, y + height / 2], at));
  if (!under) return {};
  const [left, top, wide, high] = under.at;
  const cut = (value: number) => Math.min(1, Math.max(0, value));
  const [from, down] = [cut((x - left) / wide), cut((y - top) / high)];
  const [to, end] = [cut((x + width - left) / wide), cut((y + height - top) / high)];
  const percent = (value: number) => Math.round(value * 100);
  return {
    on: under.id,
    part: [percent(from), percent(down), percent(to - from), percent(end - down)],
  };
}

const colorName = (value: string | undefined): Color | undefined => {
  const known = (Object.keys(COLORS) as Color[]).find(
    (name) => COLORS[name] === value?.toLowerCase(),
  );
  return known === 'ink' ? undefined : known;
};

/** The usual line of a tool, in tenths of a pixel. */
export const usualThick = (kind: string) => (kind === 'mark' ? 8 : 16);
const absolute = (one: Drawn) => (one.points ?? []).map(([x, y]): Point => [one.x + x, one.y + y]);
const around = (points: readonly Point[]): Place => {
  const [xs, ys] = [points.map(([x]) => x), points.map(([, y]) => y)];
  const [left, top] = [round(Math.min(...xs)), round(Math.min(...ys))];
  return [left, top, round(Math.max(...xs) - left), round(Math.max(...ys) - top)];
};
/** Points as a flat list of half pixels from the corner of their place, each from the one before. */
export function packLine(points: readonly Point[], [left, top]: readonly number[]): number[] {
  let [x, y] = [left! * 2, top! * 2];
  return points.flatMap((point) => {
    const [across, down] = [round(point[0] * 2), round(point[1] * 2)];
    const step = [across - x, down - y];
    [x, y] = [across, down];
    return step;
  });
}
export function unpackLine(line: readonly number[], [left, top]: readonly number[]): Point[] {
  let [x, y] = [left! * 2, top! * 2];
  const points: Point[] = [];
  for (let at = 0; at + 1 < line.length; at += 2) {
    x += line[at]!;
    y += line[at + 1]!;
    points.push([x / 2, y / 2]);
  }
  return points;
}

/** The serve takes 32 KiB for one thing, and a pen that fills a whole patch without a pause goes over
 * that. Points that lie close together go first; a shorter line stays as it was drawn. */
const LINE_LENGTH = 24 * 1024;
function packMark(points: readonly Point[]): Pick<BoardItem, 'line' | 'at'> {
  let kept = points;
  for (let apart = 1; ; apart *= 1.5) {
    const at = around(kept);
    const line = packLine(kept, at);
    if (JSON.stringify(line).length <= LINE_LENGTH) return { line, at };
    let last = points[0]!;
    kept = points.filter((point, index) => {
      const far = Math.hypot(point[0] - last[0], point[1] - last[1]) >= apart;
      if (far) last = point;
      return far || !index || index === points.length - 1;
    });
  }
}

/** The drawing as it is kept: from these items alone it can be drawn again. */
export function keepBoard(
  drawn: readonly Drawn[],
  fileName: (file: string) => string | undefined = () => undefined,
): Board {
  const live = drawn.filter((one) => !one.isDeleted);
  const byId = new Map(live.map((one) => [one.id, one]));
  const words = new Map(
    live.flatMap((one) => (one.type === 'text' && one.containerId ? [[one.containerId, one]] : [])),
  );
  const items = live.flatMap((one): BoardItem[] => {
    if (one.type === 'text' && one.containerId && byId.has(one.containerId)) return [];
    const label = one.type === 'text' ? one : words.get(one.id);
    const text = (label?.originalText ?? label?.text ?? '').trim();
    const color = colorName(one.strokeColor);
    const angle = round(((one.angle ?? 0) * 180) / Math.PI) % 360;
    const size = label?.fontSize === undefined ? 16 : round(label.fontSize);
    const kind = SHAPES.has(one.type)
      ? one.customData?.note
        ? 'note'
        : 'box'
      : ({ text: 'words', image: 'picture', freedraw: 'mark' }[one.type] ?? one.type);
    const thick = round((one.strokeWidth ?? usualThick(kind) / 10) * 10);
    const lined = ['mark', 'box', 'arrow', 'line'].includes(kind);
    const every = {
      ...(one.frameId && byId.has(one.frameId) && { in: one.frameId }),
      ...(one.index && { order: one.index }),
      ...(angle && { angle }),
      ...(one.groupIds?.length && { groups: one.groupIds }),
      ...(one.roughness && kind !== 'mark' && kind !== 'picture' && { hand: true as const }),
      ...(lined && thick !== usualThick(kind) && { thick }),
      ...(text && size !== 16 && { size }),
    };
    const kept = one.customData?.item as BoardItem | undefined;
    if (kept) return [{ ...kept, ...every, id: one.id, at: place(one) }];
    const start = { id: one.id, kind };
    const rest = { ...(text && { text }), ...(color && { color }), ...every };
    if (kind === 'arrow' || kind === 'line') {
      const points = absolute(one);
      const hold = (side: 'from' | 'to') => {
        const bound = side === 'from' ? one.startBinding : one.endBinding;
        const thing = bound && byId.get(bound.elementId);
        if (!thing) return {};
        const next = points.at(side === 'from' ? 1 : -2) ?? [one.x, one.y];
        const held = holdOf(
          { at: place(thing), shape: thing.type as Shape, angle: thing.angle },
          bound.focus ?? 0,
          next,
        );
        return { [side]: thing.id, ...(held && { [`${side}At`]: held }) };
      };
      const ends: Partial<BoardItem> = { ...hold('from'), ...hold('to') };
      const straight = ends.from !== undefined && ends.to !== undefined && points.length < 3;
      const at = points.length ? around(points) : place(one);
      return [
        {
          ...start,
          ...ends,
          ...rest,
          // Joined at both ends without a bend, its place comes from the two things.
          ...(points.length && !straight && { line: packLine(points, at) }),
          ...(!straight && { at }),
        },
      ];
    }
    if (kind === 'mark') {
      const points = absolute(one);
      const line = points.length ? packMark(points) : { line: [], at: place(one) };
      return [{ ...start, ...rest, ...line }];
    }
    if (kind === 'picture') {
      const name = one.fileId ? fileName(one.fileId) : undefined;
      const file = one.fileId ? { file: one.fileId } : {};
      return [{ ...start, ...file, ...(name && { name }), ...every, at: place(one) }];
    }
    const shape: Pick<BoardItem, 'shape'> =
      one.type === 'ellipse' || one.type === 'diamond' ? { shape: one.type } : {};
    const wrap = kind === 'words' && one.autoResize === false ? { wrap: true as const } : {};
    const title = kind === 'frame' && one.name ? { text: one.name } : {};
    return [{ ...start, ...(kind === 'box' && shape), ...rest, ...title, ...wrap, at: place(one) }];
  });
  return { board: 1, items };
}

/** How many areas a drawing has. It is asked on every move of the pointer, so it takes the places alone:
 * what each pen mark is about takes a second and more on a big board (#9466). */
export function countAreas(drawn: readonly Drawn[]): number {
  const live = drawn.filter((one) => !one.isDeleted);
  const ids = new Set(live.map(({ id }) => id));
  const places = live.flatMap((one): BoardItem[] => {
    if (one.type === 'text' && one.containerId && ids.has(one.containerId)) return [];
    const at = one.points?.length ? around(absolute(one)) : place(one);
    return [{ id: one.id, kind: one.type, at }];
  });
  return boardAreas(places).length;
}

/** What only the drawing needs, which an agent neither gets nor has to know. */
const DRAWING = new Set<string>(
  'order angle hand groups line fromAt toAt thick size wrap'.split(' '),
);
const DRAWN = new Set([
  ...DRAWING,
  ...'id kind at text shape color from to file name in'.split(' '),
]);
/** The items of a drawing with what `before` has and this version does not know. A later version, or
 * an agent, wrote it, and it is not ours to take away. */
export const withUnknown = (
  items: readonly BoardItem[],
  before: ReadonlyMap<string, Readonly<Record<string, unknown>>>,
): BoardItem[] =>
  items.map((item) => {
    const old = Object.entries(before.get(item.id) ?? {}).filter(([name]) => !DRAWN.has(name));
    return old.length ? { ...Object.fromEntries(old), ...item } : item;
  });
/** The structure that an agent gets: the kept items, and what the pen's marks are about. */
export function readBoard(
  drawn: readonly Drawn[],
  fileName?: (file: string) => string | undefined,
): Board {
  const { items } = keepBoard(drawn, fileName);
  const places = items.flatMap(({ id, kind, at }) =>
    ['box', 'note', 'words', 'picture'].includes(kind)
      ? [{ id, kind, at: at as unknown as Place }]
      : [],
  );
  return {
    board: 1,
    items: items.map((item) => {
      const seen = Object.entries(item).filter(([name]) => !DRAWING.has(name));
      const own = joins(item) && !item.at && drawn.find(({ id }) => id === item.id);
      const at = own && { at: own.points?.length ? around(absolute(own)) : place(own) };
      let marks: Partial<BoardItem> = {};
      if (item.kind === 'mark') {
        marks = readMark(unpackLine(item.line!, item.at!), places);
        if (!marks.around)
          marks = {
            ...marks,
            ...partOf(
              item.at as Place,
              places.filter(({ kind }) => kind === 'picture'),
            ),
          };
      }
      return { ...(Object.fromEntries(seen) as unknown as BoardItem), ...at, ...marks };
    }),
  };
}

export const joins = ({ kind }: BoardItem) => kind === 'arrow' || kind === 'line';

/** A structure somebody wrote, or why it cannot be one. */
export function parseBoard(value: unknown): Board {
  const board = value as Board;
  if (board?.board !== 1 || !Array.isArray(board.items))
    throw new Error('A board is {"board": 1, "items": [...]}.');
  const seen = new Set<string>();
  for (const [at, item] of board.items.entries()) {
    const where = `Item ${at + 1}`;
    if (typeof item?.id !== 'string' || !item.id || typeof item.kind !== 'string')
      throw new Error(`${where} needs an "id" and a "kind".`);
    if (seen.has(item.id)) throw new Error(`${where}: the id "${item.id}" is there twice.`);
    seen.add(item.id);
    if (
      item.at !== undefined &&
      (!Array.isArray(item.at) ||
        ![2, 4].includes(item.at.length) ||
        !item.at.every((one: unknown) => Number.isFinite(one)))
    )
      throw new Error(`${where}: "at" is [x, y] or [x, y, width, height].`);
    if (item.color !== undefined && !Object.hasOwn(COLORS, item.color))
      throw new Error(`${where}: a color is one of ${Object.keys(COLORS).join(', ')}.`);
  }
  for (const item of board.items)
    for (const end of ['from', 'to'] as const)
      if (joins(item) && item[end] !== undefined && !seen.has(item[end]!))
        throw new Error(
          `The ${item.kind} "${item.id}" goes ${end} "${item[end]}", which is not there.`,
        );
  return board;
}

export function applyEdit(board: Board, { put = [], change = [], remove = [] }: BoardEdit): Board {
  const items = new Map(board.items.map((item) => [item.id, item]));
  for (const id of remove) if (!items.delete(id)) throw new Error(`"${id}" is not on the board.`);
  for (const next of change) {
    const old = items.get(next.id);
    if (!old) throw new Error(`"${next.id}" is not on the board.`);
    const all = { ...old, ...next };
    // Joined to something else, or put elsewhere by its two corners, it is a new straight line.
    if (joins(old) && ('from' in next || 'to' in next || 'at' in next) && !next.line)
      Object.assign(all, { line: undefined, fromAt: undefined, toAt: undefined });
    items.set(next.id, all);
  }
  for (const item of put) items.set(item.id, item);
  // An arrow whose end has gone stays, as a drawn one does, joined to nothing there.
  const left = [...items.values()].map((item) => {
    if (!joins(item)) return item;
    const { from, to, fromAt, toAt, ...rest } = item;
    return {
      ...rest,
      ...(from && items.has(from) && { from, ...(fromAt && { fromAt }) }),
      ...(to && items.has(to) && { to, ...(toAt && { toAt }) }),
    } as BoardItem;
  });
  return parseBoard({ board: 1, items: left });
}

/** The room a text needs in a box. Wide letters count twice. */
export function textSize(text: string): readonly [number, number] {
  const lines = text.split('\n');
  const width = Math.max(
    0,
    ...lines.map((line) =>
      [...line].reduce((sum, letter) => sum + (letter.codePointAt(0)! > 0x2e7f ? 16 : 9), 0),
    ),
  );
  return [width, lines.length * 20];
}

/** Every item with a place. Things without one stand in columns, in the direction of their arrows,
 * beside what is there already, or below it once that is wide. */
export function placeItems(items: readonly BoardItem[]): (BoardItem & { readonly at?: Place })[] {
  const size = (item: BoardItem): readonly [number, number] => {
    if (item.at?.length === 4) return [item.at[2]!, item.at[3]!];
    if (item.kind === 'frame') return [480, 320];
    if (Array.isArray(item.size)) return item.size as unknown as readonly [number, number];
    const [width, height] = textSize(item.text ?? '');
    if (item.kind === 'words') return [Math.max(width, 16), Math.max(height, 20)];
    if (item.kind === 'picture') return [240, 160];
    const wide = item.shape ? 1.5 : 1;
    return [round(Math.max(150, (width + 36) * wide)), round(Math.max(58, (height + 36) * wide))];
  };
  const things = items.filter((item) => !joins(item) && item.kind !== 'mark');
  const loose = things.filter(({ at }) => !at);
  const arrows = items.filter((item) => joins(item) && item.from && item.to);
  const column = new Map(loose.map(({ id }) => [id, 0]));
  // As many rounds as there are things; a circle of arrows stops there.
  for (let round = 0; round < loose.length; round++) {
    let moved = false;
    for (const { from, to } of arrows) {
      const next = (column.get(from!) ?? -1) + 1;
      if (from === to || !column.has(from!) || !column.has(to!) || next >= loose.length) continue;
      if (column.get(to!)! < next) {
        column.set(to!, next);
        moved = true;
      }
    }
    if (!moved) break;
  }
  const area = boardAreas(items).at(-1)?.at;
  const beside = !area || area[2] < 1000;
  const left = area ? (beside ? area[0] + area[2] + 80 : area[0]) : 40;
  const top = area ? (beside ? area[1] : area[1] + area[3] + 80) : 40;
  const placed = new Map<string, Place>();
  let x = left;
  for (let at = 0; at <= Math.max(0, ...column.values()); at++) {
    // What an arrow holds stands in its row; the rest comes below.
    const held = ({ id }: BoardItem) => arrows.some(({ from, to }) => from === id || to === id);
    const stack = loose
      .filter(({ id }) => column.get(id) === at)
      .toSorted((a, b) => Number(held(b)) - Number(held(a)));
    let y = top;
    for (const item of stack) {
      const [width, height] = size(item);
      placed.set(item.id, [x, y, width, height]);
      y += height + 50;
    }
    // The words of an arrow need their room between two columns.
    const words = Math.max(
      0,
      ...arrows
        .filter(({ from }) => column.get(from!) === at)
        .map(({ text }) => textSize(text ?? '')[0]),
    );
    if (stack.length)
      x += Math.max(...stack.map((item) => size(item)[0])) + Math.max(90, words + 70);
  }
  return items.map((item) => {
    if (joins(item) || item.kind === 'mark') return item as never;
    const at = placed.get(item.id) ?? [item.at![0]!, item.at![1]!, ...size(item)];
    return { ...item, at: at as Place };
  });
}

export interface Area {
  readonly name: string;
  readonly at: Place;
}
/** The areas of a board: what stands together, apart from the rest by a wide empty strip. */
export function boardAreas(items: readonly BoardItem[], apart = 200): Area[] {
  const placed = items.filter((item) => item.at?.length === 4);
  const sorted = placed.toSorted((a, b) => a.at![0]! - b.at![0]!);
  const groups: BoardItem[][] = [];
  let edge = -Infinity;
  for (const item of sorted) {
    if (item.at![0]! - edge > apart) groups.push([]);
    groups.at(-1)!.push(item);
    edge = Math.max(edge, item.at![0]! + item.at![2]!);
  }
  return groups.map((group, index) => {
    const side = (pick: (at: Place) => number, best: (...all: number[]) => number) =>
      best(...group.map(({ at }) => pick(at as Place)));
    const left = side(([x]) => x, Math.min);
    const top = side(([, y]) => y, Math.min);
    // Its own words name it, or else the first picture on it.
    const first = group
      .filter(({ text, name }) => text || name)
      .toSorted((a, b) => Number(!a.text) - Number(!b.text) || a.at![1]! - b.at![1]!)[0];
    return {
      name: (first?.text ?? first?.name ?? `Area ${index + 1}`).split('\n')[0]!.slice(0, 40),
      at: [
        left,
        top,
        side(([x, , width]) => x + width, Math.max) - left,
        side(([, y, , height]) => y + height, Math.max) - top,
      ],
    };
  });
}

/** Things joined by arrows in even columns, where they stand. What a pen mark is about keeps its
 * place, for the mark cannot follow. */
export function tidyItems(items: readonly BoardItem[]): BoardItem[] {
  const marked = new Set(
    items.flatMap(({ around = [], over = [], near, on }) => [
      ...around,
      ...over,
      ...(near ? [near] : []),
      ...(on ? [on] : []),
    ]),
  );
  const joined = new Set(items.flatMap(({ from, to }) => (from && to ? [from, to] : [])));
  const loose = items.filter(({ id }) => joined.has(id) && !marked.has(id));
  if (loose.length < 2) return [];
  const left = Math.min(...loose.map(({ at }) => at![0]!));
  const top = Math.min(...loose.map(({ at }) => at![1]!));
  const ids = new Set(loose.map(({ id }) => id));
  const sizes = new Map(loose.map((item) => [item.id, item.at!]));
  const placed = placeItems([
    ...loose.map((item) => ({ ...item, at: undefined, size: sizes.get(item.id)!.slice(2) })),
    ...items.filter(({ from, to }) => ids.has(from ?? '') && ids.has(to ?? '')),
  ] as BoardItem[]).filter((item) => !joins(item));
  const first = [
    Math.min(...placed.map(({ at }) => at![0])),
    Math.min(...placed.map(({ at }) => at![1])),
  ];
  return placed.map((item) => ({
    ...loose.find(({ id }) => id === item.id),
    at: [item.at![0] - first[0]! + left, item.at![1] - first[1]! + top, item.at![2], item.at![3]],
  })) as BoardItem[];
}

/** Where an arrow between two items starts and ends: on their edges, along the line between the
 * places it holds on to. */
export function arrowBetween(from: End | Place, to: End | Place, gap = 6): readonly [Point, Point] {
  const end = (one: End | Place): End =>
    Array.isArray(one) ? { at: one as unknown as Place } : (one as End);
  const [a, b] = [end(from), end(to)];
  return [edgePoint(a, heldPoint(b), gap), edgePoint(b, heldPoint(a), gap)];
}
