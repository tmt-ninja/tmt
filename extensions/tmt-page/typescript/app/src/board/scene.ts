// Between the structure and the drawing component's elements (#9466). Loaded with the component only.
import { convertToExcalidrawElements, FONT_FAMILY, restoreElements } from '@excalidraw/excalidraw';
import type { ExcalidrawElement } from '@excalidraw/excalidraw/element/types';
import { edgePoint, focusOf, type End } from './hold.js';
import { mergeItem, type Item } from './record.js';
import {
  applyEdit,
  arrowBetween,
  COLORS,
  joins,
  keepBoard,
  placeItems,
  unpackLine,
  usualThick,
  withUnknown,
  type Board,
  type BoardEdit,
  type BoardItem,
  type Place,
} from './structure.js';

/** Calm lines for things, a hand's line for the pen only; `hand` draws all by hand. */
export const lineStyle = (hand: boolean) => ({
  roughness: hand ? 1 : 0,
  fontFamily: hand ? FONT_FAMILY.Excalifont : FONT_FAMILY.Nunito,
});

/** A note is yellow paper with dark words in both themes. In the dark the component turns every color
 * over (`invert(93%) hue-rotate(180deg)`), so these are what comes out as #c0a863 and #1f1e1b. */
const NOTE = '#f6e7a8';
const NOTE_IN_THE_DARK = { paper: '#6c5000', words: '#f2f1ed' };

/** The notes for this theme, or nothing when they have its colors already. What is kept has no
 * color for a note, so the theme of one reader never reaches another. */
export function toneNotes(
  elements: readonly ExcalidrawElement[],
  dark: boolean,
): ExcalidrawElement[] | undefined {
  const { paper, words } = dark ? NOTE_IN_THE_DARK : { paper: NOTE, words: COLORS.ink };
  const notes = new Set(elements.flatMap((one) => (one.customData?.note ? [one.id] : [])));
  let changed = false;
  const toned = elements.map((one) => {
    const letters = one.type === 'text' && notes.has(one.containerId ?? '');
    if (!letters && !notes.has(one.id)) return one;
    const strokeColor = letters ? words : paper;
    const backgroundColor = letters ? one.backgroundColor : paper;
    if (one.strokeColor === strokeColor && one.backgroundColor === backgroundColor) return one;
    changed = true;
    return {
      ...one,
      strokeColor,
      backgroundColor,
      version: one.version + 1,
      versionNonce: one.versionNonce + 1,
    };
  });
  return changed ? toned : undefined;
}

type Skeletons = NonNullable<Parameters<typeof convertToExcalidrawElements>[0]>;
const make = (skeletons: unknown[]) =>
  convertToExcalidrawElements(skeletons as Skeletons, {
    regenerateIds: false,
  }) as ExcalidrawElement[];

type Any = Record<string, unknown>;
/** Lines with a kind of points: the component measures them from the first one. */
function lined(points: readonly (readonly [number, number])[]) {
  const [[x, y]] = points as [readonly [number, number]];
  const own = points.map(([px, py]) => [px - x, py - y]);
  const [xs, ys] = [own.map(([px]) => px!), own.map(([, py]) => py!)];
  return {
    x,
    y,
    width: Math.max(...xs) - Math.min(...xs),
    height: Math.max(...ys) - Math.min(...ys),
    points: own,
  };
}

function drawItem(
  item: BoardItem,
  all: ReadonlyMap<string, BoardItem>,
  moved: ReadonlySet<string>,
): ExcalidrawElement[] {
  const style = lineStyle(!!item.hand);
  const strokeColor = COLORS[item.color ?? 'ink'];
  const base = {
    id: item.id,
    strokeColor,
    strokeWidth: (item.thick ?? usualThick(item.kind)) / 10,
    roughness: style.roughness,
  };
  const fontSize = typeof item.size === 'number' ? item.size : 16;
  const letters = { strokeColor, fontFamily: style.fontFamily, fontSize };
  const label = (text: string | undefined) => (text ? { label: { text, ...letters } } : {});
  // What each kind has in common, and what the component's maker of elements leaves out.
  const finish = (made: readonly ExcalidrawElement[], own: Any = {}): ExcalidrawElement[] =>
    made.map((one, at) => ({
      ...one,
      ...(at === 0 && own),
      ...(at > 0 && one.type === 'text' && { id: `${item.id}:t` }),
      angle: at === 0 ? ((item.angle ?? 0) * Math.PI) / 180 : one.angle,
      groupIds: item.groups ?? [],
      frameId: item.in ?? null,
      index: at === 0 ? (item.order ?? null) : null,
    })) as ExcalidrawElement[];
  const plain = { roundness: null, backgroundColor: 'transparent' };

  if (item.kind === 'mark') {
    if (!item.line?.length) return [];
    const shape = lined(unpackLine(item.line, item.at!));
    const own = { type: 'freedraw', ...shape, pressures: [], simulatePressure: true };
    return finish(make([{ ...base, type: 'rectangle', x: 0, y: 0, width: 1, height: 1 }]), {
      ...own,
      ...plain,
      roughness: 1,
      lastCommittedPoint: null,
    });
  }
  if (joins(item)) {
    const end = (side: 'from' | 'to'): End | undefined => {
      const thing = all.get(item[side] ?? '');
      if (thing?.at?.length !== 4) return undefined;
      const { at, shape, angle = 0 } = thing;
      return { at: at as Place, shape, angle: (angle * Math.PI) / 180, hold: item[`${side}At`] };
    };
    const [from, to] = [end('from'), end('to')];
    const at = item.at as Place | undefined;
    let points = item.line && at ? unpackLine(item.line, at) : [];
    if (points.length < 2) {
      if (from && to) points = [...arrowBetween(from, to)];
      else if (at?.length === 4)
        points = [
          [at[0], at[1]],
          [at[0] + at[2], at[1] + at[3]],
        ];
      // An arrow with a loose end needs a place: without one there is nothing to draw.
      else return [];
    }
    // A bent line keeps its bends; an end follows the thing that moved.
    if (from && moved.has(item.from!)) points[0] = edgePoint(from, points[1]!);
    if (to && moved.has(item.to!)) points[points.length - 1] = edgePoint(to, points.at(-2)!);
    const shape = lined(points);
    const bind = (
      id: string | undefined,
      held: End | undefined,
      next: readonly [number, number],
    ) => (held ? { elementId: id!, focus: focusOf(held, next), gap: 6 } : null);
    return finish(make([{ ...base, type: item.kind, ...shape, ...label(item.text) }]), {
      ...shape,
      startBinding: bind(item.from, from, points[1]!),
      endBinding: bind(item.to, to, points.at(-2)!),
      roundness: { type: 2 },
    });
  }
  const [x, y, width, height] = item.at as Place;
  if (item.kind === 'words') {
    const made = make([{ ...base, type: 'text', text: item.text ?? '', x, y, ...letters }]);
    if (!item.wrap) return finish(made);
    // Its width is the person's; the component breaks the lines anew.
    return finish(
      restoreElements(
        made.map((one) => ({ ...one, autoResize: false, width })) as ExcalidrawElement[],
        null,
        { refreshDimensions: true },
      ),
    );
  }
  if (item.kind === 'picture' && item.file)
    return finish(
      make([{ ...base, type: 'image', fileId: item.file, status: 'saved', x, y, width, height }]),
    );
  if (item.kind === 'frame')
    return finish(make([{ ...base, type: 'rectangle', x, y, width, height }]), {
      ...plain,
      type: 'frame',
      name: item.text ?? null,
      strokeColor: '#bbb',
      strokeWidth: 2,
      roughness: 0,
    });
  const known = item.kind === 'box' || item.kind === 'note';
  const isNote = item.kind === 'note';
  return finish(
    make([
      {
        ...base,
        ...(isNote && {
          backgroundColor: NOTE,
          fillStyle: 'solid',
          strokeColor: NOTE,
          customData: { note: true },
        }),
        type: known ? (item.shape ?? 'rectangle') : 'rectangle',
        x,
        y,
        width,
        height,
        roundness: item.shape === 'ellipse' ? null : { type: 3, value: isNote ? 6 : 10 },
        // A kind of a later version is shown by its name and kept as it came.
        ...(known
          ? label(item.text)
          : { strokeStyle: 'dashed', customData: { item }, ...label(item.text ?? item.kind) }),
      },
    ]),
  );
}

/** What a person wrote on a thing that somebody else changed meanwhile: only what the person changed
 * goes over the other's. */
export const afterBoth = (item: BoardItem, base: Item, theirs: Item): BoardItem =>
  mergeItem(
    base,
    withUnknown([item], new Map([[item.id, base]]))[0] as unknown as Item,
    theirs,
  ) as unknown as BoardItem;

/** From below to above. Two tabs can give the same order to what each adds, and all must put one of
 * them on top alike. */
const above = (a: string, first: string, b: string, second: string) =>
  first === second ? (a < b ? -1 : a > b ? 1 : 0) : first < second ? -1 : 1;

/** A drawing from its items alone. */
export function drawBoard({ items }: Board): ExcalidrawElement[] {
  const all = new Map(items.map((item) => [item.id, item]));
  const order = (item: BoardItem) => item.order ?? '~';
  const sorted = items.toSorted((a, b) => above(a.id, order(a), b.id, order(b)));
  return tie(sorted.flatMap((item) => drawItem(item, all, new Set())));
}

/** Tell each thing which arrows and words hold on to it, as the component keeps it on both sides. One
 * that knows already stays the same object: the component knows by that what a person draws now. */
function tie(elements: readonly ExcalidrawElement[]): ExcalidrawElement[] {
  const held = new Map<string, { id: string; type: 'arrow' | 'text' }[]>();
  const hold = (id: string | null | undefined, one: { id: string; type: 'arrow' | 'text' }) => {
    if (id) held.set(id, [...(held.get(id) ?? []), one]);
  };
  for (const one of elements) {
    if (one.type === 'text') hold(one.containerId, { id: one.id, type: 'text' });
    if (one.type === 'arrow' || one.type === 'line')
      for (const end of new Set([one.startBinding?.elementId, one.endBinding?.elementId]))
        hold(end, { id: one.id, type: 'arrow' });
  }
  const names = (list: ExcalidrawElement['boundElements'] | undefined) =>
    (list ?? [])
      .map(({ id }) => id)
      .toSorted()
      .join();
  return elements.map((one) => {
    const now = held.get(one.id);
    return names(now) === names(one.boundElements) ? one : { ...one, boundElements: now ?? null };
  });
}

/** The drawing after an edit: only the items it names, and the arrows that hold on to them, are
 * drawn anew. What a person drew or moved stays as it is. */
export function editScene(
  elements: readonly ExcalidrawElement[],
  edit: BoardEdit,
  hand = false,
): ExcalidrawElement[] {
  const live = elements.filter((one) => !one.isDeleted);
  const before = keepBoard(live as never);
  const old = new Set(before.items.map(({ id }) => id));
  // What an agent adds has the look that the board has now.
  const put = (edit.put ?? []).map((item) =>
    hand && !old.has(item.id) ? { ...item, hand: true as const } : item,
  );
  const items = placeItems(applyEdit(before, { ...edit, put }).items);
  const all = new Map(items.map((item) => [item.id, item]));
  const named = new Set([...put, ...(edit.change ?? [])].map(({ id }) => id));
  const gone = new Set(edit.remove);
  const anew = new Map<string, ExcalidrawElement[]>();
  for (const item of items) {
    const joined =
      joins(item) && [item.from, item.to].some((end) => end !== undefined && named.has(end));
    if (!named.has(item.id) && !joined) continue;
    const drawn = drawItem(item, all, named);
    if (drawn.length) anew.set(item.id, drawn);
  }
  const owner = (one: ExcalidrawElement) => (one.type === 'text' && one.containerId) || one.id;
  const kept = live.filter((one) => !anew.has(owner(one)) && !gone.has(owner(one)));
  const loose = kept.map((one) =>
    one.type === 'arrow' || one.type === 'line'
      ? {
          ...one,
          startBinding: gone.has(one.startBinding?.elementId ?? '') ? null : one.startBinding,
          endBinding: gone.has(one.endBinding?.elementId ?? '') ? null : one.endBinding,
        }
      : one,
  );
  return tie([...loose, ...[...anew.values()].flat()]);
}

/** The drawing after somebody else changed it: the items that differ are drawn anew and the others
 * stay the very same elements, also the one that a person is drawing now. */
export function followScene(
  elements: readonly ExcalidrawElement[],
  before: ReadonlyMap<string, BoardItem>,
  after: ReadonlyMap<string, BoardItem>,
  busy: ReadonlySet<string> = new Set(),
): ExcalidrawElement[] {
  const live = elements.filter((one) => !one.isDeleted);
  const here = new Set(live.map(({ id }) => id));
  const differs = [...after.values()].filter(
    (item) =>
      !busy.has(item.id) &&
      (!here.has(item.id) || JSON.stringify(before.get(item.id)) !== JSON.stringify(item)),
  );
  const named = new Set(differs.map(({ id }) => id));
  const gone = new Set([...before.keys()].filter((id) => !after.has(id)));
  const anew = [...after.values()].filter(
    (item) =>
      named.has(item.id) ||
      // An arrow that is joined at both ends has no place of its own.
      (joins(item) && !item.at && (named.has(item.from ?? '') || named.has(item.to ?? ''))),
  );
  const drawn = new Set(anew.map(({ id }) => id));
  const owner = (one: ExcalidrawElement) => (one.type === 'text' && one.containerId) || one.id;
  const all = [
    ...live.filter((one) => !drawn.has(owner(one)) && !gone.has(owner(one))),
    ...anew.flatMap((item) => drawItem(item, after, new Set())),
  ];
  // Each thing with its own words over it.
  const order = new Map(all.map((one) => [one.id, one.index as string | null]));
  const place = (one: ExcalidrawElement) => order.get(owner(one)) ?? '~';
  return tie(
    all.toSorted(
      (a, b) =>
        above(owner(a), place(a), owner(b), place(b)) ||
        Number(owner(a) !== a.id) - Number(owner(b) !== b.id),
    ),
  );
}
