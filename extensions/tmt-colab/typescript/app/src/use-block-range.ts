import {
  useEffect,
  useRef,
  type MouseEvent as ReactMouseEvent,
  type PointerEvent,
  type SyntheticEvent,
} from 'react';

/** How close to the window's edge a drag scrolls the page, and how far in one second at the edge
 * itself: less further in, so a person can stop where they want. */
const EDGE_PX = 48;
const SCROLL_PX = 900;
/** A press beside the text that moves less is a click. */
const SLACK_PX = 5;

/** A field in a block that is not the block's own text: a message, an answer, a caption. */
export const OWN_FIELD =
  'input, textarea, select, [contenteditable="true"]:not(.tmt-block-editor-text)';
const OWN = `label, ${OWN_FIELD}, [data-slot="block-handle"], .tmt-block-question-discussion`;
/** The focus is there only to scroll it with keys: a wide drawing, a row of screens. */
const SCROLLS = '[role="img"], [role="group"]';

/** Whether a press is for something in the block and not for the block: for a label, a field, a
 * conversation, or whatever can take the focus. A new control needs no entry here (#9465). */
export function ownPress(target: Element): boolean {
  const end = target.closest('[data-block-id], [data-slot="block-doc"]');
  if (!end) return false;
  for (let at: Element | null = target; at && at !== end; at = at.parentElement) {
    if (at.matches(OWN)) return true;
    if (at.matches(`${SCROLLS}, .tmt-block-editor-text`)) continue;
    if (at.hasAttribute('tabindex') || (at as HTMLElement).tabIndex >= 0) return true;
  }
  return false;
}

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
  /** Letters in a block were marked. */
  onLetters?: () => void,
  /** A drag over blocks ended: the browser took the focus for the letters under it. */
  onEnd?: (page: Element | null) => void,
) {
  const letters = useRef(onLetters);
  letters.current = onLetters;
  const ended = useRef(onEnd);
  ended.current = onEnd;
  const select = useRef(onSelect);
  select.current = onSelect;
  /** Where the mouse went down: in a block, or beside the text (no `id`), where the block it is
   * level with, or else the first one it reaches, is the first one selected. */
  const press = useRef<{ id?: string; over?: string; x: number; y: number } | undefined>(undefined);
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
      if (now.id === undefined) {
        if (Math.hypot(at.x - now.x, at.y - now.y) < SLACK_PX) return;
        now.id = under(host, now.x, now.y)?.dataset.blockId ?? id;
      }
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
      if (press.current?.over) ended.current?.(root());
      press.current = undefined;
      cancelAnimationFrame(frame);
      frame = 0;
      delete root()?.dataset.selecting;
    };
    /** A press beside the text: left or right of it, or between two blocks. */
    const beside = (event: globalThis.PointerEvent) => {
      const host = root();
      const target = event.target;
      if (!host || !(target instanceof Element) || !select.current) return;
      if (event.button !== 0 || event.shiftKey || event.pointerType === 'touch') return;
      if (blockOf(target) || !(target.contains(host) || host.contains(target))) return;
      // The window's own scroll bar is no place on the page.
      if (ownPress(target) || event.clientX >= document.documentElement.clientWidth) return;
      press.current = { x: event.clientX, y: event.clientY };
      host.dataset.selecting = '';
    };
    const marked = () => {
      const now = getSelection();
      if (press.current?.over || !now || now.isCollapsed) return;
      // Not from a window over the page: ⌘A in a full-size picture marks the page behind it.
      if (document.activeElement?.closest('[role="dialog"], [role="alertdialog"]')) return;
      if (blockOf(now.anchorNode?.parentElement ?? null) && root()?.contains(now.anchorNode))
        letters.current?.();
    };
    addEventListener('pointerdown', beside);
    document.addEventListener('selectionchange', marked);
    addEventListener('pointermove', move);
    addEventListener('pointerup', end);
    addEventListener('pointercancel', end);
    return () => {
      end();
      removeEventListener('pointerdown', beside);
      document.removeEventListener('selectionchange', marked);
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
      if (ownPress(event.target as Element)) return;
      if (!event.shiftKey)
        press.current = { id: block.dataset.blockId!, x: event.clientX, y: event.clientY };
    },
    onMouseDown: (event: ReactMouseEvent) => {
      const block = blockOf(event.target);
      if (!block || !event.shiftKey || event.button !== 0) return;
      if (ownPress(event.target as Element)) return;
      if (!select.current?.(block.dataset.blockId!)) return;
      took.current = true;
      event.preventDefault();
    },
    onClickCapture: (event: SyntheticEvent) => {
      if (!took.current) return;
      took.current = false;
      // A key pressed on a control: no drag ends in it.
      if (event.nativeEvent instanceof MouseEvent && !event.nativeEvent.detail) return;
      event.preventDefault();
      event.stopPropagation();
    },
  };
}
