import { useEffect, useRef, type MouseEvent, type PointerEvent, type SyntheticEvent } from 'react';

/** How close to the window's edge a drag scrolls the page, and how far in one second at the edge
 * itself: less further in, so a person can stop where they want. */
const EDGE_PX = 48;
const SCROLL_PX = 900;

/** What takes its own press and click inside a block. */
export const OWN_CLICK =
  '[data-slot="block-handle"], [data-slot="block-menu"], input, textarea, button, a[href], summary';

const blockOf = (target: EventTarget | null) =>
  target instanceof Element ? target.closest<HTMLElement>('[data-block-id]') : null;

/** The block at the pointer's height: beside the text column, past either end of the page or under
 * a bar the mouse still means the block it is level with. */
function under(host: HTMLElement, x: number, y: number): HTMLElement | undefined {
  const all = [...host.querySelectorAll<HTMLElement>('[data-block-id]')];
  const ends = [all[0], all.at(-1)].map((block) => block?.getBoundingClientRect());
  const [first, last] = ends;
  if (!first || !last) return undefined;
  if (y < first.top) return all[0];
  if (y > last.bottom && last.height) return all.at(-1);
  const level = Math.max(1, Math.min(y, innerHeight - 1));
  const beside = Math.max(first.left + 1, Math.min(x, first.right - 1));
  const hit = document.elementsFromPoint(beside, level).find((at) => host.contains(at));
  return blockOf(hit ?? null) ?? undefined;
}

/**
 * Selecting whole blocks with the mouse (#9057). A press in one block that is dragged into another
 * selects both and what is between; inside the first block the browser selects its letters as
 * always. Shift+click selects from the block the person is in. A finger scrolls the page instead.
 */
export function useBlockRange(
  root: () => HTMLElement | null,
  /** Select from `anchor`, or from where the person is now, to `focus`; false when nowhere. */
  onSelect: ((focus: string, anchor?: string) => boolean) | undefined,
) {
  const select = useRef(onSelect);
  select.current = onSelect;
  const press = useRef<{ id: string; over?: string } | undefined>(undefined);
  /** The press selected blocks, so the click that ends it opens no editor. */
  const took = useRef(false);

  useEffect(() => {
    let frame = 0;
    let drawn: number | undefined;
    let at = { x: 0, y: 0 };
    const reach = () => {
      const now = press.current;
      const host = root();
      if (!now || !host) return;
      const id = under(host, at.x, at.y)?.dataset.blockId;
      if (!id || id === (now.over ?? now.id)) return;
      now.over = id;
      took.current = true;
      host.dataset.selecting = '';
      getSelection()?.removeAllRanges();
      select.current?.(id, now.id);
    };
    /** The page moves on while the pointer rests at its edge. */
    const scroll = (now: number) => {
      frame = 0;
      const passed = now - (drawn ?? now);
      drawn = undefined;
      if (!press.current?.over) return;
      const deep = Math.max(0, at.y - (innerHeight - EDGE_PX)) - Math.max(0, EDGE_PX - at.y);
      if (!deep) return;
      const part = Math.min(1, Math.abs(deep) / EDGE_PX);
      // By the time that passed, so a slow frame does not slow the page down.
      const by = Math.sign(deep) * Math.ceil((part * SCROLL_PX * passed) / 1000);
      const before = scrollY;
      scrollBy({ top: by, behavior: 'instant' });
      reach();
      if (by && scrollY === before) return;
      drawn = now;
      frame = requestAnimationFrame(scroll);
    };
    const move = (event: globalThis.PointerEvent) => {
      if (!press.current) return;
      at = { x: event.clientX, y: event.clientY };
      reach();
      if (!frame) frame = requestAnimationFrame(scroll);
    };
    const end = () => {
      press.current = undefined;
      cancelAnimationFrame(frame);
      frame = 0;
      delete root()?.dataset.selecting;
    };
    addEventListener('pointermove', move);
    addEventListener('pointerup', end);
    addEventListener('pointercancel', end);
    return () => {
      end();
      removeEventListener('pointermove', move);
      removeEventListener('pointerup', end);
      removeEventListener('pointercancel', end);
    };
  }, [root]);

  return {
    onPointerDown: (event: PointerEvent) => {
      took.current = false;
      const block = blockOf(event.target);
      if (!block || !select.current || event.button !== 0 || event.pointerType === 'touch') return;
      if ((event.target as Element).closest(OWN_CLICK)) return;
      if (!event.shiftKey) press.current = { id: block.dataset.blockId! };
    },
    onMouseDown: (event: MouseEvent) => {
      const block = blockOf(event.target);
      if (!block || !event.shiftKey || event.button !== 0) return;
      if ((event.target as Element).closest(OWN_CLICK)) return;
      if (!select.current?.(block.dataset.blockId!)) return;
      took.current = true;
      event.preventDefault();
    },
    onClickCapture: (event: SyntheticEvent) => {
      if (!took.current) return;
      took.current = false;
      event.preventDefault();
      event.stopPropagation();
    },
  };
}
