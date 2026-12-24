/** The side panel's movement (#8816). The page takes its new width once, before the first frame.
 * After that only `translate` runs, so no text wraps again while it moves. */

/** An element that stands `by` pixels past its new place when the movement starts. */
export interface BrowserSidePanelShift {
  element: HTMLElement;
  by: number;
}

/** The host's part when a panel takes room from the page or gives it back: it measures what should
 * move, calls `apply` once to change the width, and returns how far each element now has to go. */
export type BrowserSidePanelPush = (apply: () => void) => readonly BrowserSidePanelShift[];

interface Panel {
  node: HTMLElement;
  push(apply: () => void): readonly BrowserSidePanelShift[];
  /** The panel is out of sight. */
  left(): void;
}

/** The panels of one scope. One is on screen at a time, open or leaving. */
interface Side {
  open: Panel[];
  shown?: Panel;
  /** Gives the page its room back; absent while no panel holds it. */
  release?: () => void;
  /** How far the panel on screen is from its place: 0 in it, 1 out of sight. */
  away(): number;
  running: Animation[];
  queued: boolean;
}

const sides = new WeakMap<HTMLElement, Side>();
function sideOf(scope: HTMLElement): Side {
  let side = sides.get(scope);
  if (!side) sides.set(scope, (side = { open: [], away: () => 0, running: [], queued: false }));
  return side;
}

/** Made here, so a panel at rest keeps nothing of the movement that brought it. */
const resting = (away: number) => () => away;

function stop(side: Side, scope: HTMLElement) {
  for (const animation of side.running.splice(0)) animation.cancel();
  scope.removeAttribute('data-side-panel-moving');
}

/** A panel that is open when it mounts stands in its place from the first paint. */
export function placeSidePanel(scope: HTMLElement, panel: Panel, hold: () => () => void) {
  const side = sideOf(scope);
  side.open.push(panel);
  side.shown = panel;
  side.release ??= hold();
}

export function dropSidePanel(scope: HTMLElement, node: HTMLElement) {
  const side = sideOf(scope);
  side.open = side.open.filter((panel) => panel.node !== node);
  if (side.shown?.node === node) {
    stop(side, scope);
    side.shown = side.open.at(-1);
  }
  if (side.open.length) return;
  side.release?.();
  side.release = undefined;
}

export const sidePanelStands = (scope: HTMLElement, node: HTMLElement) =>
  sideOf(scope).open.some((panel) => panel.node === node);

/** Opens or closes a panel. One panel can close and another open in the same commit, where only the
 * content changes, so both are seen together after it and before the next paint. */
export function turnSidePanel(
  scope: HTMLElement,
  panel: Panel,
  open: boolean,
  hold: () => () => void,
) {
  const side = sideOf(scope);
  side.open = side.open.filter((other) => other.node !== panel.node);
  if (open) side.open.push(panel);
  if (side.queued) return;
  side.queued = true;
  const turn = () => {
    side.queued = false;
    settle(side, scope, hold);
  };
  // A running movement tells where it is only from frame to frame. While the page is busy the
  // screen is further on, so it is turned round in the next frame.
  if (side.running.length) requestAnimationFrame(turn);
  else queueMicrotask(turn);
}

/** A token keeps the unit it was written in, and a build writes `180ms` as `.18s`. */
const milliseconds = (time: string) =>
  (parseFloat(time) || 0) * (time.trim().endsWith('ms') ? 1 : 1000);

function settle(side: Side, scope: HTMLElement, hold: () => () => void) {
  const before = side.shown;
  const after = side.open.at(-1);
  const moving = after ?? before;
  if (!moving || (before?.node === after?.node && side.release)) return;
  // A movement turned round, or a panel that replaces another, goes on from where it is.
  const from = before ? side.away() : 1;
  const to = after ? 0 : 1;
  const style = getComputedStyle(moving.node);
  const duration =
    milliseconds(style.getPropertyValue('--tmt-ui-motion-base')) * Math.abs(to - from);
  const easing = style.getPropertyValue(`--tmt-ui-motion-ease-${after ? 'out' : 'in'}`).trim();
  let shifts: readonly BrowserSidePanelShift[] = [];
  const apply = () => {
    stop(side, scope);
    // Set before the width changes, so the host's own transitions of it stay out of this one.
    if (duration) scope.setAttribute('data-side-panel-moving', '');
    if (after) side.release ??= hold();
    else {
      side.release?.();
      side.release = undefined;
    }
  };
  if (!after === !side.release) apply();
  else shifts = moving.push(apply);
  side.shown = moving;
  if (before && before.node !== moving.node) before.left();
  const done = () => {
    stop(side, scope);
    side.away = resting(to);
    if (after) return;
    side.shown = undefined;
    moving.left();
  };
  if (!duration) return done();
  const run = (element: HTMLElement, translate: [string, string]) => {
    const animation = element.animate({ translate }, { duration, easing, fill: 'both' });
    side.running.push(animation);
    return animation;
  };
  const place = (away: number) =>
    `calc(var(--tmt-side-panel-away-x) * ${away}) calc(var(--tmt-side-panel-away-y) * ${away})`;
  const slide = run(moving.node, [place(from), place(to)]);
  side.away = () => from + (to - from) * (slide.effect?.getComputedTiming().progress ?? 1);
  slide.onfinish = done;
  for (const { element, by } of shifts)
    if (Math.abs(by) >= 0.5) run(element, [`${by}px 0`, '0px 0']);
}
