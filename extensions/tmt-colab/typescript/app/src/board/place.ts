// Where a paste goes (#9530): fully into the view, and beside what lies there already.
export interface Box {
  readonly left: number;
  readonly top: number;
  readonly right: number;
  readonly bottom: number;
}
export interface Lying extends Box {
  /** Words cover what they lie on. A box or a picture can have things on it. A line's box says little. */
  readonly is: 'words' | 'thing' | 'line';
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

const covers = (box: Box, other: Lying) => {
  const over =
    box.left < other.right &&
    box.right > other.left &&
    box.top < other.bottom &&
    box.bottom > other.top;
  const sides = ['left', 'top', 'right', 'bottom'] as const;
  if (other.is === 'line') return sides.every((side) => Math.abs(box[side] - other[side]) < SAME);
  const inside =
    box.left >= other.left + SAME &&
    box.top >= other.top + SAME &&
    box.right <= other.right - SAME &&
    box.bottom <= other.bottom - SAME;
  return over && !(other.is === 'thing' && inside);
};

/** The place for `box`, as near as possible to where it is. It is in the view unless that is full. */
export function placeFor(box: Box, view: Box, others: readonly Lying[]): readonly [number, number] {
  const [width, height] = [box.right - box.left, box.bottom - box.top];
  const x = within(box.left, width, view.left, view.right);
  const y = within(box.top, height, view.top, view.bottom);
  const free = ([x, y]: readonly [number, number]) => {
    const there = moved(box, x, y);
    return !others.some((other) => covers(there, other));
  };
  if (free([x, y])) return [x, y];
  const beside = (near: readonly Lying[]) => ({
    xs: near.flatMap(({ left, right }) => [left - GAP - width, right + GAP]),
    ys: near.flatMap(({ top, bottom }) => [top - GAP - height, bottom + GAP]),
  });
  const nearest = (places: (readonly [number, number])[]) =>
    places
      .sort((a, b) => Math.hypot(a[0] - x, a[1] - y) - Math.hypot(b[0] - x, b[1] - y))
      .find(free);
  const seen = others.filter(
    (one) =>
      one.left < view.right &&
      one.right > view.left &&
      one.top < view.bottom &&
      one.bottom > view.top,
  );
  const { xs, ys } = beside(seen);
  const inView = [
    ...xs.map((x) => [x, y] as const),
    ...ys.map((y) => [x, y] as const),
    // Both ways at once is only worth its time while the view has few things.
    ...(seen.length <= 60 ? xs.flatMap((x) => ys.map((y) => [x, y] as const)) : []),
  ].filter(
    ([x, y]) =>
      x >= view.left &&
      y >= view.top &&
      x <= Math.max(view.left, view.right - width) &&
      y <= Math.max(view.top, view.bottom - height),
  );
  const all = beside(others);
  return (
    nearest(inView) ??
    // Past the last thing there is always room.
    nearest([...all.ys.map((y) => [x, y] as const), ...all.xs.map((x) => [x, y] as const)]) ?? [
      x,
      y,
    ]
  );
}

/** How far the view has to go to show the box, or its beginning. */
export function reveal(box: Box, view: Box): readonly [number, number] {
  return [
    box.left - within(box.left, box.right - box.left, view.left, view.right),
    box.top - within(box.top, box.bottom - box.top, view.top, view.bottom),
  ];
}
