// A board as an agent reads and writes it (#9466, step 1): things, words and what joins what. It is
// ours: nothing of the drawing component's own file format goes out or comes in.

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
  /** `box`, `note`, `words`, `arrow`, `picture`, `mark`; another kind is kept as it came. */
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
  /** What a pen mark goes around, over, or ends at. Left out where the drawing does not say. */
  readonly around?: readonly string[];
  readonly over?: readonly string[];
  readonly near?: string;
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
  readonly startBinding?: { readonly elementId: string } | null;
  readonly endBinding?: { readonly elementId: string } | null;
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

const colorName = (value: string | undefined): Color | undefined => {
  const known = (Object.keys(COLORS) as Color[]).find(
    (name) => COLORS[name] === value?.toLowerCase(),
  );
  return known === 'ink' ? undefined : known;
};

/** The drawing as a structure. `fileName` gives a pasted picture its name. */
export function readBoard(
  drawn: readonly Drawn[],
  fileName: (file: string) => string | undefined = () => undefined,
): Board {
  const live = drawn.filter((one) => !one.isDeleted);
  const words = new Map<string, string>();
  for (const one of live)
    if (one.type === 'text' && one.containerId)
      words.set(one.containerId, (one.originalText ?? one.text ?? '').trim());
  const things = live.filter(
    (one) =>
      SHAPES.has(one.type) || one.type === 'image' || (one.type === 'text' && !one.containerId),
  );
  const places = things.map((one) => ({ id: one.id, at: place(one) }));
  const named = new Set(things.map(({ id }) => id));
  const items = live.flatMap((one): BoardItem[] => {
    const color = colorName(one.strokeColor);
    const text = words.get(one.id);
    const common = { id: one.id, at: place(one) };
    const rest = { ...(text && { text }), ...(color && { color }) };
    const kept = one.customData?.item as BoardItem | undefined;
    if (kept) return [{ ...kept, ...common }];
    if (SHAPES.has(one.type))
      return [
        {
          id: one.id,
          kind: one.customData?.note ? 'note' : 'box',
          ...(one.type !== 'rectangle' && { shape: one.type as 'ellipse' | 'diamond' }),
          ...rest,
          at: common.at,
        },
      ];
    if (one.type === 'text')
      return one.containerId
        ? []
        : [
            {
              id: one.id,
              kind: 'words',
              text: (one.originalText ?? one.text ?? '').trim(),
              ...(color && { color }),
              at: common.at,
            },
          ];
    if (one.type === 'arrow' || (one.type === 'line' && (one.startBinding || one.endBinding))) {
      const from = one.startBinding?.elementId;
      const to = one.endBinding?.elementId;
      return [
        {
          id: one.id,
          kind: 'arrow',
          ...(from && named.has(from) && { from }),
          ...(to && named.has(to) && { to }),
          ...rest,
          at: common.at,
        },
      ];
    }
    if (one.type === 'image') {
      const name = one.fileId ? fileName(one.fileId) : undefined;
      return [
        {
          id: one.id,
          kind: 'picture',
          ...(one.fileId && { file: one.fileId }),
          ...(name && { name }),
          at: common.at,
        },
      ];
    }
    if (one.type === 'freedraw' || one.type === 'line') {
      const points = (one.points ?? []).map(([x, y]): Point => [one.x + x, one.y + y]);
      const xs = points.map(([x]) => x);
      const ys = points.map(([, y]) => y);
      const at: Place = points.length
        ? [
            round(Math.min(...xs)),
            round(Math.min(...ys)),
            round(Math.max(...xs) - Math.min(...xs)),
            round(Math.max(...ys) - Math.min(...ys)),
          ]
        : common.at;
      return [
        {
          id: one.id,
          kind: 'mark',
          ...readMark(points, places),
          ...(color && { color }),
          at,
        },
      ];
    }
    return [{ id: one.id, kind: one.type, ...rest, at: common.at }];
  });
  return { board: 1, items };
}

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
      if (item.kind === 'arrow' && item[end] !== undefined && !seen.has(item[end]!))
        throw new Error(`The arrow "${item.id}" goes ${end} "${item[end]}", which is not there.`);
  return board;
}

export function applyEdit(board: Board, { put = [], change = [], remove = [] }: BoardEdit): Board {
  const items = new Map(board.items.map((item) => [item.id, item]));
  for (const id of remove) if (!items.delete(id)) throw new Error(`"${id}" is not on the board.`);
  for (const next of change) {
    const old = items.get(next.id);
    if (!old) throw new Error(`"${next.id}" is not on the board.`);
    items.set(next.id, { ...old, ...next });
  }
  for (const item of put) items.set(item.id, item);
  // An arrow whose end has gone stays, as a drawn one does, joined to nothing there.
  const left = [...items.values()].map((item) => {
    if (item.kind !== 'arrow') return item;
    const { from, to, ...rest } = item;
    return {
      ...rest,
      ...(from && items.has(from) && { from }),
      ...(to && items.has(to) && { to }),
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
    if (Array.isArray(item.size)) return item.size as unknown as readonly [number, number];
    const [width, height] = textSize(item.text ?? '');
    if (item.kind === 'words') return [Math.max(width, 16), Math.max(height, 20)];
    if (item.kind === 'picture') return [240, 160];
    const wide = item.shape ? 1.5 : 1;
    return [Math.max(150, (width + 36) * wide), Math.max(58, (height + 36) * wide)];
  };
  const things = items.filter(({ kind }) => kind !== 'arrow' && kind !== 'mark');
  const loose = things.filter(({ at }) => !at);
  const arrows = items.filter(({ kind, from, to }) => kind === 'arrow' && from && to);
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
    if (item.kind === 'arrow' || item.kind === 'mark') return item as never;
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
    items.flatMap(({ around = [], over = [], near }) => [
      ...around,
      ...over,
      ...(near ? [near] : []),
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
  ] as BoardItem[]).filter(({ kind }) => kind !== 'arrow');
  const first = [
    Math.min(...placed.map(({ at }) => at![0])),
    Math.min(...placed.map(({ at }) => at![1])),
  ];
  return placed.map((item) => ({
    ...loose.find(({ id }) => id === item.id),
    at: [item.at![0] - first[0]! + left, item.at![1] - first[1]! + top, item.at![2], item.at![3]],
  })) as BoardItem[];
}

/** Where an arrow between two items starts and ends: on their edges, along their middle line. */
export function arrowBetween(from: Place, to: Place, gap = 6): readonly [Point, Point] {
  const middle = ([x, y, width, height]: Place): Point => [x + width / 2, y + height / 2];
  const a = middle(from);
  const b = middle(to);
  const [dx, dy] = [b[0] - a[0], b[1] - a[1]];
  const long = Math.hypot(dx, dy) || 1;
  const edge = (at: Place, sign: 1 | -1, origin: Point): Point => {
    const reach = Math.min(
      dx ? at[2] / 2 / Math.abs(dx / long) : Infinity,
      dy ? at[3] / 2 / Math.abs(dy / long) : Infinity,
    );
    const by = Math.min(reach + gap, long / 2);
    return [origin[0] + (sign * by * dx) / long, origin[1] + (sign * by * dy) / long];
  };
  return [edge(from, 1, a), edge(to, -1, b)];
}
