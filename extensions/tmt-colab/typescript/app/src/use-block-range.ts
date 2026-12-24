import { useEffect, useRef, type MouseEvent, type PointerEvent, type SyntheticEvent } from 'react';

/** How close to the window's edge a drag scrolls the page, and how far in one frame. */
const EDGE_PX = 48;
const SCROLL_PX = 14;

/** What takes its own press and click inside a block. */
export const OWN_CLICK =
  '[data-slot="block-handle"], [data-slot="block-menu"], input, textarea, button, a[href], summary';

const blockOf = (target: EventTarget | null) =>
  target instanceof Element ? target.closest<HTMLElement>('[data-block-id]') : null;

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
    let at = { x: 0, y: 0 };
    const reach = () => {
      const now = press.current;
      const host = root();
      if (!now || !host) return;
      const over = blockOf(document.elementFromPoint(at.x, at.y));
      const id = over && host.contains(over) ? over.dataset.blockId! : undefined;
      if (!id || id === (now.over ?? now.id)) return;
      now.over = id;
      took.current = true;
      host.dataset.selecting = '';
      getSelection()?.removeAllRanges();
      select.current?.(id, now.id);
    };
    /** The page moves on while the pointer rests at its edge. */
    const scroll = () => {
      frame = 0;
      if (!press.current?.over) return;
      const by = at.y < EDGE_PX ? -SCROLL_PX : at.y > innerHeight - EDGE_PX ? SCROLL_PX : 0;
      if (!by) return;
      const before = scrollY;
      scrollBy({ top: by, behavior: 'instant' });
      reach();
      if (scrollY !== before) frame = requestAnimationFrame(scroll);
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
