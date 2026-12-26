// Between the structure and the drawing component's elements (#9466). Loaded with the component only.
import { convertToExcalidrawElements, FONT_FAMILY } from '@excalidraw/excalidraw';
import type { ExcalidrawElement } from '@excalidraw/excalidraw/element/types';
import {
  applyEdit,
  arrowBetween,
  COLORS,
  placeItems,
  readBoard,
  type BoardEdit,
  type BoardItem,
  type Place,
} from './structure.js';

/** Calm lines for things, a hand's line for the pen only; `hand` draws all by hand. */
export const lineStyle = (hand: boolean) => ({
  roughness: hand ? 1 : 0,
  fontFamily: hand ? FONT_FAMILY.Excalifont : FONT_FAMILY.Nunito,
});

/** A note's paper. The component turns it over in the dark with the rest. */
const NOTE = '#f6e7a8';

type Skeletons = NonNullable<Parameters<typeof convertToExcalidrawElements>[0]>;
const make = (skeletons: unknown[]) =>
  convertToExcalidrawElements(skeletons as Skeletons, {
    regenerateIds: false,
  }) as ExcalidrawElement[];

function drawItem(item: BoardItem, places: ReadonlyMap<string, Place>, hand: boolean) {
  const style = lineStyle(hand);
  const strokeColor = COLORS[item.color ?? 'ink'];
  const base = { id: item.id, strokeColor, strokeWidth: 1.6, roughness: style.roughness };
  const label = (text: string | undefined) =>
    text ? { label: { text, strokeColor, fontFamily: style.fontFamily, fontSize: 16 } } : {};
  if (item.kind === 'arrow') {
    const from = item.from ? places.get(item.from) : undefined;
    const to = item.to ? places.get(item.to) : undefined;
    const at = item.at as Place | undefined;
    const [start, end] =
      from && to
        ? arrowBetween(from, to)
        : at?.length === 4
          ? [
              [at[0], at[1]],
              [at[0] + at[2], at[1] + at[3]],
            ]
          : [];
    // An arrow with a loose end needs a place: without one there is nothing to draw.
    if (!start || !end) return [];
    const [arrow, ...words] = make([
      {
        ...base,
        type: 'arrow',
        x: start[0],
        y: start[1],
        width: end[0]! - start[0]!,
        height: end[1]! - start[1]!,
        points: [
          [0, 0],
          [end[0]! - start[0]!, end[1]! - start[1]!],
        ],
        ...label(item.text),
      },
    ]);
    const bind = (id: string | undefined) => (id ? { elementId: id, focus: 0, gap: 6 } : null);
    return [{ ...arrow, startBinding: bind(item.from), endBinding: bind(item.to) }, ...words];
  }
  const [x, y, width, height] = item.at as Place;
  if (item.kind === 'words')
    return make([
      {
        id: item.id,
        type: 'text',
        text: item.text ?? '',
        x,
        y,
        strokeColor,
        fontFamily: style.fontFamily,
        fontSize: 16,
      },
    ]);
  if (item.kind === 'picture' && item.file)
    return make([
      { ...base, type: 'image', fileId: item.file, status: 'saved', x, y, width, height },
    ]);
  const known = item.kind === 'box' || item.kind === 'note';
  const isNote = item.kind === 'note';
  return make([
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
  ]);
}

/** Tell each thing which arrows and words hold on to it, as the component keeps it on both sides. */
function tie(elements: readonly ExcalidrawElement[]): ExcalidrawElement[] {
  const held = new Map<string, { id: string; type: 'arrow' | 'text' }[]>();
  const hold = (id: string | null | undefined, one: { id: string; type: 'arrow' | 'text' }) => {
    if (id) held.set(id, [...(held.get(id) ?? []), one]);
  };
  for (const one of elements) {
    if (one.type === 'text') hold(one.containerId, { id: one.id, type: 'text' });
    if (one.type === 'arrow')
      for (const end of new Set([one.startBinding?.elementId, one.endBinding?.elementId]))
        hold(end, { id: one.id, type: 'arrow' });
  }
  return elements.map((one) => ({ ...one, boundElements: held.get(one.id) ?? null }));
}

/** The drawing after an edit: only the items it names, and the arrows that hold on to them, are
 * drawn anew. What a person drew or moved stays as it is. */
export function editScene(
  elements: readonly ExcalidrawElement[],
  edit: BoardEdit,
  hand = false,
): ExcalidrawElement[] {
  const live = elements.filter((one) => !one.isDeleted);
  const before = readBoard(live as never);
  const items = placeItems(applyEdit(before, edit).items);
  const places = new Map(items.flatMap(({ id, at }) => (at?.length === 4 ? [[id, at]] : [])));
  const named = new Set([
    ...(edit.put ?? []).map(({ id }) => id),
    ...(edit.change ?? []).map(({ id }) => id),
  ]);
  const gone = new Set(edit.remove);
  const anew = new Map<string, ExcalidrawElement[]>();
  for (const item of items) {
    const joined =
      item.kind === 'arrow' &&
      [item.from, item.to].some((end) => end !== undefined && named.has(end));
    if (!named.has(item.id) && !joined) continue;
    const old = live.find(({ id }) => id === item.id);
    // The pen's line is in the drawing only. A change can move it or give it another color.
    if (item.kind === 'mark') {
      if (!old) continue;
      const [x, y] = readBoard([old] as never).items[0]!.at!;
      const color = item.color ? COLORS[item.color] : old.strokeColor;
      anew.set(item.id, [
        {
          ...old,
          x: old.x + (item.at![0]! - x!),
          y: old.y + (item.at![1]! - y!),
          strokeColor: color,
        },
      ]);
      continue;
    }
    const drawn = drawItem(item, places, hand) as ExcalidrawElement[];
    if (drawn.length) anew.set(item.id, drawn);
  }
  const owner = (one: ExcalidrawElement) => (one.type === 'text' && one.containerId) || one.id;
  const kept = live.filter((one) => !anew.has(owner(one)) && !gone.has(owner(one)));
  const loose = kept.map((one) =>
    one.type === 'arrow'
      ? {
          ...one,
          startBinding: gone.has(one.startBinding?.elementId ?? '') ? null : one.startBinding,
          endBinding: gone.has(one.endBinding?.elementId ?? '') ? null : one.endBinding,
        }
      : one,
  );
  return tie([...loose, ...[...anew.values()].flat()]);
}
