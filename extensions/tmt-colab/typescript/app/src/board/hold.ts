// Where an arrow holds on to a thing (#9466). The drawing component keeps it as a "focus", a number
// that means something only together with the line's other end. Ours is a place on the thing.
import type { Place } from './structure.js';

type Point = readonly [number, number];
export type Shape = 'ellipse' | 'diamond' | undefined;
/** Thousandths of the thing's box, across and down. */
export type Hold = readonly [across: number, down: number];
export interface End {
  readonly at: Place;
  readonly shape?: Shape;
  readonly hold?: Hold;
  /** In radians, as the component has it. */
  readonly angle?: number;
}

const cross = (a: Point, b: Point, c: Point) =>
  (a[0] - c[0]) * (b[1] - c[1]) - (a[1] - c[1]) * (b[0] - c[0]);
const middle = ([x, y, width, height]: Place): Point => [x + width / 2, y + height / 2];
function turn([x, y]: Point, [cx, cy]: Point, angle = 0): Point {
  const [cos, sin] = [Math.cos(angle), Math.sin(angle)];
  return [cx + (x - cx) * cos - (y - cy) * sin, cy + (x - cx) * sin + (y - cy) * cos];
}

/** `determineFocusPoint` of the component 0.18.1, for a thing that is not turned. */
function focusPoint({ at, shape }: End, focus: number, from: Point): Point {
  const [cx, cy] = middle(at);
  if (!focus) return [cx, cy];
  const [w, h] = [(at[2] / 2) * Math.abs(focus), (at[3] / 2) * Math.abs(focus)];
  const corners: Point[] =
    shape === 'diamond'
      ? [
          [cx - w, cy],
          [cx, cy - h],
          [cx + w, cy],
          [cx, cy + h],
        ]
      : [
          [cx - w, cy - h],
          [cx + w, cy - h],
          [cx + w, cy + h],
          [cx - w, cy + h],
        ];
  const corner = (index: number) => corners[(index + 4) % 4]!;
  for (let side = 0; side < 4; side++) {
    if (cross(from, corner(side + 1), corner(side)) <= 0) continue;
    const beside =
      focus > 0
        ? cross(from, corner(side + 2), corner(side + 1)) < 0
        : cross(from, corner(side), corner(side + 3)) < 0;
    if (beside) return focus > 0 ? corner(side + 1) : corner(side);
  }
  // Seen from a corner, two sides are open: the nearer one counts.
  return corners.toSorted(
    (a, b) =>
      Math.hypot(a[0] - from[0], a[1] - from[1]) - Math.hypot(b[0] - from[0], b[1] - from[1]),
  )[0]!;
}

/** The place that the component's focus means, or nothing for the middle. */
export function holdOf(end: End, focus: number, from: Point): Hold | undefined {
  const { at, angle } = end;
  if (Math.abs(focus) < 0.02 || !at[2] || !at[3]) return undefined;
  const [x, y] = focusPoint(end, focus, turn(from, middle(at), -(angle ?? 0)));
  const part = (value: number, start: number, size: number) =>
    Math.max(0, Math.min(1000, Math.round(((value - start) / size) * 1000)));
  return [part(x, at[0], at[2]), part(y, at[1], at[3])];
}

/** The component's focus for a place, seen from the line's other end. */
export function focusOf(end: End, from: Point): number {
  const { at, shape, hold, angle } = end;
  if (!hold) return 0;
  const [across, down] = [Math.abs(hold[0] - 500) / 500, Math.abs(hold[1] - 500) / 500];
  const size = Math.min(1, shape === 'diamond' ? across + down : Math.max(across, down));
  const want: Point = [at[0] + (at[2] * hold[0]) / 1000, at[1] + (at[3] * hold[1]) / 1000];
  const seen = turn(from, middle(at), -(angle ?? 0));
  const away = (focus: number) => {
    const [x, y] = focusPoint(end, focus, seen);
    return Math.hypot(x - want[0], y - want[1]);
  };
  return away(size) <= away(-size) ? size : -size;
}

/** The point on the thing that a line goes to. */
export function heldPoint({ at, hold, angle }: End): Point {
  const [across, down] = hold ?? [500, 500];
  return turn([at[0] + (at[2] * across) / 1000, at[1] + (at[3] * down) / 1000], middle(at), angle);
}

/** Where a line from `from` to the thing stops: before its edge, by the gap. */
export function edgePoint(end: End, from: Point, gap = 6): Point {
  const { at, shape, angle } = end;
  const center = middle(at);
  const [w, h] = [at[2] / 2 + gap, at[3] / 2 + gap];
  const within = (point: Point) => {
    const [x, y] = turn(point, center, -(angle ?? 0));
    const [dx, dy] = [Math.abs(x - center[0]) / w, Math.abs(y - center[1]) / h];
    if (shape === 'ellipse') return dx * dx + dy * dy <= 1;
    return shape === 'diamond' ? dx + dy <= 1 : dx <= 1 && dy <= 1;
  };
  const target = heldPoint(end);
  // Halving the way finds the edge of every shape. Two things that touch meet in the middle.
  let [inside, outside] = [0, within(from) ? 0.5 : 1];
  if (outside === 1)
    for (let step = 0; step < 24; step++) {
      const half = (inside + outside) / 2;
      const point: Point = [
        target[0] + (from[0] - target[0]) * half,
        target[1] + (from[1] - target[1]) * half,
      ];
      if (within(point)) inside = half;
      else outside = half;
    }
  const exact = (axis: 0 | 1) =>
    Math.round((target[axis] + (from[axis] - target[axis]) * outside) * 100) / 100;
  return [exact(0), exact(1)];
}
