import { useLayoutEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from 'react';

/** A press that moves less than this opens the tab; more drags it. */
const DRAG_START = 4;

/** The order of every tab once `id` stands at `place` on the row. What waits in the list keeps its
 * order after the row, so the row still holds the same tabs. */
export function orderAfterMove(
  ids: readonly string[],
  row: readonly string[],
  id: string,
  place: number,
): string[] {
  const next = row.filter((held) => held !== id);
  next.splice(place, 0, id);
  return [...next, ...ids.filter((held) => !next.includes(held))];
}

/** A tab under the pointer: how far it has gone, and the place it would take. */
export interface TabDrag {
  id: string;
  from: number;
  to: number;
  dx: number;
}

/**
 * Drags one tab along a row of equally wide ones (#8819). A press that does not move stays a press;
 * Escape or a lost pointer puts the tab back. `drop` gets the place it was let go at.
 */
export function useTabDrag(
  row: readonly string[],
  /** A tab's width and its gap. */
  step: number,
  drop: (id: string, place: number) => void,
) {
  const [drag, setDrag] = useState<TabDrag>();
  const latest = useRef({ row, step, drop });
  latest.current = { row, step, drop };
  const stop = useRef<(() => void) | undefined>(undefined);
  /** The press that ended a drag also clicks the tab; that click opens nothing. */
  const dragged = useRef(false);
  useLayoutEffect(() => () => stop.current?.(), []);
  const press = (event: ReactPointerEvent<HTMLElement>, id: string) => {
    dragged.current = false;
    if (event.button || !event.isPrimary || (event.target as Element).closest('button')) return;
    const tab = event.currentTarget;
    const owner = tab.ownerDocument;
    const { clientX: start, pointerId } = event;
    const from = latest.current.row.indexOf(id);
    let now: TabDrag | undefined;
    const end = (place?: number) => {
      stop.current?.();
      setDrag(undefined);
      if (place !== undefined && place !== from) latest.current.drop(id, place);
    };
    const move = (next: PointerEvent) => {
      if (next.pointerId !== pointerId) return;
      const { row, step } = latest.current;
      const far = next.clientX - start;
      if (!now && Math.abs(far) < DRAG_START) return;
      // Over a page's own frame the pointer still belongs to the tab.
      if (!now) tab.setPointerCapture(pointerId);
      dragged.current = true;
      // It stays on the row, whose ends are the first and the last place.
      const dx = Math.min(Math.max(far, -from * step), (row.length - 1 - from) * step);
      now = { id, from, dx, to: from + Math.round(dx / step) };
      setDrag(now);
    };
    const up = (next: PointerEvent) => {
      if (next.pointerId === pointerId) end(now?.to);
    };
    const cancel = (next: PointerEvent) => {
      if (next.pointerId !== pointerId) return;
      end();
      // No click follows a cancelled press.
      dragged.current = false;
    };
    const key = (next: KeyboardEvent) => {
      if (next.key !== 'Escape' || !now) return;
      next.preventDefault();
      next.stopPropagation();
      end();
    };
    stop.current?.();
    owner.addEventListener('pointermove', move);
    owner.addEventListener('pointerup', up);
    owner.addEventListener('pointercancel', cancel);
    owner.addEventListener('keydown', key, true);
    stop.current = () => {
      stop.current = undefined;
      owner.removeEventListener('pointermove', move);
      owner.removeEventListener('pointerup', up);
      owner.removeEventListener('pointercancel', cancel);
      owner.removeEventListener('keydown', key, true);
    };
  };
  /** How far the tab at `at` stands from its place: the dragged one follows the pointer, and those
   * it has passed make room. */
  const shift = (at: number) => {
    if (!drag) return 0;
    if (at === drag.from) return drag.dx;
    if (drag.to > drag.from && at > drag.from && at <= drag.to) return -step;
    if (drag.to < drag.from && at < drag.from && at >= drag.to) return step;
    return 0;
  };
  const wasDrag = () => {
    const was = dragged.current;
    dragged.current = false;
    return was;
  };
  return { drag, press, shift, wasDrag };
}
