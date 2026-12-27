// Where a paste goes (#9530): fully into the view, and beside what lies there already.
export interface Box {
  readonly left: number;
  readonly top: number;
  readonly right: number;
  readonly bottom: number;
}
export interface Lying extends Box {
  /** Words are covered by anything. A box can have all in it, a picture all but another picture. A
   * line's box says little. */
  readonly is: 'words' | 'thing' | 'picture' | 'line';
}

const GAP = 12;
/** Two things this near to each other look like one. */
const SAME = 8;

const moved = (box: Box, x: number, y: number): Box => ({
  left: x,
  top: y,
  right: x + box.right - box.left,
  bottom: y + box.bottom - box.top,
});
/** The nearest place inside; what is too large shows its beginning. */
const within = (from: number, size: number, start: number, end: number) =>
  Math.max(start, Math.min(from, end - size));

/** This many places beside things, nearest first, and steps across the view are tried each way. */
const TRIED = 80;
const STEPS = 24;

const near = (box: Box, other: Box, gap = 0) =>
  box.left - gap < other.right &&
  box.right + gap > other.left &&
  box.top - gap < other.bottom &&
  box.bottom + gap > other.top;

/** Whether the box hides the other one or is hidden, or stands less than `gap` beside it. */
const covers = (box: Box, other: Lying, picture: boolean, gap: number) => {
  const sides = ['left', 'top', 'right', 'bottom'] as const;
  if (other.is === 'line') return sides.every((side) => Math.abs(box[side] - other[side]) < SAME);
  const inside =
    box.left >= other.left + SAME &&
    box.top >= other.top + SAME &&
    box.right <= other.right - SAME &&
    box.bottom <= other.bottom - SAME;
  const on = other.is === 'thing' || (other.is === 'picture' && !picture);
  return near(box, other, gap) && !(on && inside);
};

/** The place for `box`, as near as possible to where it is. It is in the view unless that is full.
 * `picture`: it has one, which would hide the picture under it. */
export function placeFor(
  box: Box,
  view: Box,
  others: readonly Lying[],
  picture = false,
): readonly [number, number] {
  const [width, height] = [box.right - box.left, box.bottom - box.top];
  const x = within(box.left, width, view.left, view.right);
  const y = within(box.top, height, view.top, view.bottom);
  const nearest = (places: (readonly [number, number])[], among: readonly Lying[], gap = 0) =>
    places
      .sort((a, b) => Math.hypot(a[0] - x, a[1] - y) - Math.hypot(b[0] - x, b[1] - y))
      .find(([x, y]) => {
        const there = moved(box, x, y);
        return !among.some((other) => covers(there, other, picture, gap));
      });
  // All that it can cover while it begins in the view. What is larger than the view goes past it.
  const reach = {
    ...view,
    right: Math.max(view.right, view.left + width),
    bottom: Math.max(view.bottom, view.top + height),
  };
  const seen = others.filter((one) => near(reach, one));
  if (nearest([[x, y]], seen)) return [x, y];
  /** Where it can stand along one way: beside each thing, and in even steps, so that room is found. */
  const along = (at: number, size: number, start: number, end: number, sides: number[]) => {
    const last = Math.max(start, end - size);
    const beside = [...new Set(sides)]
      .filter((side) => side >= start && side <= last)
      .sort((a, b) => Math.abs(a - at) - Math.abs(b - at))
      .slice(0, TRIED);
    const steps = Array.from({ length: STEPS + 1 }, (_, n) => start + ((last - start) * n) / STEPS);
    return [...new Set([at, ...beside, ...steps])];
  };
  const xsOf = (things: readonly Lying[]) =>
    things.flatMap(({ left, right }) => [left - GAP - width, right + GAP]);
  const ysOf = (things: readonly Lying[]) =>
    things.flatMap(({ top, bottom }) => [top - GAP - height, bottom + GAP]);
  const xs = along(x, width, view.left, view.right, xsOf(seen));
  const ys = along(y, height, view.top, view.bottom, ysOf(seen));
  const places = xs.flatMap((x) => ys.map((y) => [x, y] as const));
  return (
    // A little less than the gap, as a sum of fractions can be.
    nearest(places, seen, GAP - 0.01) ??
    nearest(places, seen) ??
    // Past the last thing there is always room.
    nearest(
      [...ysOf(others).map((y) => [x, y] as const), ...xsOf(others).map((x) => [x, y] as const)],
      others,
    ) ?? [x, y]
  );
}

/** How far the view has to go to show the box, or its beginning. */
export function reveal(box: Box, view: Box): readonly [number, number] {
  return [
    box.left - within(box.left, box.right - box.left, view.left, view.right),
    box.top - within(box.top, box.bottom - box.top, view.top, view.bottom),
  ];
}
