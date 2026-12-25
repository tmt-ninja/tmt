import { useEffect, useLayoutEffect, useRef } from 'react';
import { drawnText } from './block-caret.js';
import { domRange } from './block-text-editor.js';
import { leftPages, type LeftPage } from './left-pages.js';
import { usePageFact } from './page-facts.js';
import type { useBlockEditing } from './use-block-editing.js';

type Blocks = Pick<
  ReturnType<typeof useBlockEditing>,
  'tree' | 'editing' | 'selection' | 'select' | 'focus' | 'focusCell' | 'typingIn'
>;

/** Notes the selected blocks or the caret a page of blocks is left with, and gives them back when
 * its tab shows it again (#9145). Editing itself stays with `useBlockEditing`. A part of its own, as
 * the caret waits for a fact that must draw no block. */
export function LeftBlocks({
  pageId,
  blocks,
  editable,
  locked,
}: {
  pageId: string | undefined;
  blocks: Blocks;
  editable: boolean;
  locked: ReadonlySet<string> | undefined;
}) {
  const ready = !!usePageFact('locksRead') && editable;
  const latest = useRef(blocks);
  latest.current = blocks;
  /** The caret the person took to the tabs. Anything else that took the focus ended the typing. */
  const caret = useRef<LeftPage['caret']>(undefined);
  /** The caret still to give back: once the page takes text and its locks are known. */
  const waiting = useRef<LeftPage['caret']>(undefined);

  useLayoutEffect(() => {
    if (!pageId) return;
    const selection = leftPages.take(pageId, 'selection');
    // The page stays where it was left. Blocks that are gone leave the selection as always.
    if (selection) latest.current.select({ ...selection, still: true });
    waiting.current = leftPages.take(pageId, 'caret');
    return () =>
      leftPages.note(pageId, { selection: latest.current.selection, caret: caret.current });
  }, [pageId]);

  useEffect(() => {
    const left = (event: FocusEvent) => {
      const text = event.target;
      if (!(text instanceof HTMLElement) || !text.isContentEditable) return;
      const typing = latest.current.typingIn();
      const tabs =
        event.relatedTarget instanceof Element &&
        event.relatedTarget.closest('.tmt-ui-document-tabs');
      caret.current =
        typing && tabs && text.closest('[data-block-id]')
          ? { ...typing, at: domRange(text, drawnText(text)).from }
          : undefined;
    };
    const entered = (event: FocusEvent) => {
      if (event.target instanceof HTMLElement && event.target.isContentEditable)
        caret.current = undefined;
    };
    document.addEventListener('focusout', left);
    document.addEventListener('focusin', entered);
    return () => {
      document.removeEventListener('focusout', left);
      document.removeEventListener('focusin', entered);
    };
  }, []);

  useEffect(() => {
    const back = waiting.current;
    if (!back || !ready) return;
    waiting.current = undefined;
    // On a touch screen the caret would raise the keyboard over the page.
    if (matchMedia('(pointer: coarse)').matches) return;
    const block = back.cell?.table ?? back.id;
    if (locked?.has(block)) return;
    // The focus is where the press on the tab left it, or the person has put it somewhere since.
    const at = document.activeElement;
    if (at && at !== document.body && !at.closest('.tmt-ui-document-tabs')) return;
    if (back.cell) latest.current.focusCell(back.cell.table, back.id, back.cell.column, back.at);
    else latest.current.focus(back.id, back.at);
  }, [ready, locked]);
  return null;
}
