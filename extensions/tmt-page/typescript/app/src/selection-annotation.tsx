import { BrowserIconAction } from '@tmt/browser-ui/react';
import { MessageSquarePlus } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import type { SelectionRect } from './renderer.js';
import { text } from './strings.js';
import type { QuoteSelector } from './thread-records.js';

/** The words selected in one block of `stage`. A selection across blocks is cut to its first. */
export function selectedWords(
  stage: HTMLElement | null,
): { block: HTMLElement; range: Range } | undefined {
  const selection = document.getSelection();
  if (!selection || selection.rangeCount === 0) return undefined;
  const range = selection.getRangeAt(0).cloneRange();
  const start = range.startContainer;
  const element = start instanceof Element ? start : start.parentElement;
  const block = element?.closest<HTMLElement>('[data-block-id]');
  if (!block || !stage?.contains(block)) return undefined;
  if (!block.contains(range.endContainer)) range.setEnd(block, block.childNodes.length);
  return !range.collapsed && range.toString().trim() ? { block, range } : undefined;
}

/** What a comment keeps of the words it is about, or nothing if there are none. */
export function blockQuoteOf(words: string | undefined): QuoteSelector | undefined {
  const exact = [...(words ?? '').replace(/\s+/gu, ' ').trim()].slice(0, 512).join('');
  return exact ? { exact, prefix: '', suffix: '' } : undefined;
}

/** Marks quoted words while their comment is being written: its field takes the focus, and with it
 * the selection. Returns what ends the mark. */
export function markQuote(range: Range | null): (() => void) | undefined {
  if (!range || range.collapsed || typeof Highlight === 'undefined') return undefined;
  CSS.highlights.set('colab-annotating', new Highlight(range));
  return () => {
    CSS.highlights.delete('colab-annotating');
  };
}

/** The Annotate control beside a selection (#7026): it hangs from the selection's lower right
 * corner, or beside or under it on a phone. Pressing it opens the new thread at the top of
 * Comments; nothing else is drawn over the page. */
export function SelectionAnnotation({
  element,
  host,
  structured,
  rectangle,
  inset,
  open,
  control,
}: {
  element: React.RefObject<HTMLDivElement | null>;
  host: HTMLDivElement | null;
  /** Structured pages are rendered in the parent rather than an author iframe. */
  structured?: boolean;
  rectangle: SelectionRect | null;
  /** The height the page's own bar covers. Read only while words are selected: it makes the browser
   * lay out the whole page (#9243). */
  inset(): number;
  open(): void;
  control: boolean;
}) {
  const [position, setPosition] = useState<{ left: number; top?: number; bottom?: number } | null>(
    null,
  );
  const covered = useRef(inset);
  covered.current = inset;
  useEffect(() => {
    if (!rectangle) {
      setPosition(null);
      return;
    }
    const size = 34;
    const place = () => {
      const frame = (structured ? host : host?.querySelector('iframe'))?.getBoundingClientRect();
      if (!frame) {
        setPosition(null);
        return;
      }
      const inset = covered.current();
      // A phone's bar of page tools runs along the bottom: the control stays above it.
      const bar = document.querySelector('.tmt-side-rail')?.getBoundingClientRect();
      const edge = bar && bar.top > innerHeight / 2 ? bar.top - 8 : innerHeight - 8;
      const selectionTop = frame.top + Math.max(0, Math.min(frame.height, rectangle.y)),
        selectionBottom =
          frame.top + Math.max(0, Math.min(frame.height, rectangle.y + rectangle.height)),
        left = frame.left + Math.max(0, Math.min(frame.width, rectangle.x)),
        right = frame.left + Math.max(0, Math.min(frame.width, rectangle.x + rectangle.width));
      if (selectionBottom < inset || selectionTop > innerHeight) {
        setPosition(null);
        return;
      }
      if (innerWidth > 640) {
        // No line to the text; with no room under the selection it sits just above it.
        const below = selectionBottom + 2 + size <= edge;
        setPosition({
          left: Math.max(
            8,
            frame.left,
            Math.min(innerWidth - size - 8, frame.right - size - 8, right - 6),
          ),
          ...(below ? { top: selectionBottom + 2 } : { bottom: innerHeight - selectionTop + 2 }),
        });
        return;
      }
      // On a phone the system's selection handles and menu hold the lower right corner, so the
      // control keeps its place beside or under the selection.
      const beside = right + size + 24 <= Math.min(frame.right, innerWidth - 8);
      const below = selectionBottom + size + 8 <= edge;
      setPosition({
        left: Math.max(
          8,
          Math.min(innerWidth - size - 8, frame.right - size - 8, beside ? right + 24 : left),
        ),
        top: Math.max(
          inset + 4,
          Math.min(
            edge - size,
            beside ? selectionTop : below ? selectionBottom + 6 : selectionTop - size - 6,
          ),
        ),
      });
    };
    place();
    window.addEventListener('scroll', place, { passive: true });
    window.addEventListener('resize', place);
    return () => {
      window.removeEventListener('scroll', place);
      window.removeEventListener('resize', place);
    };
  }, [host, structured, rectangle]);
  return (
    <div
      ref={element}
      className="selection-control"
      data-testid={control ? 'selection-ask' : undefined}
      // The control never takes the pointer from the selection it annotates. On `pointerdown` this
      // would take the click from a finger's tap in WebKit (#9342).
      onMouseDown={(event) => event.preventDefault()}
      style={{
        ...(position ? { left: position.left, top: position.top, bottom: position.bottom } : {}),
        visibility: position && control ? 'visible' : 'hidden',
      }}
    >
      {control && (
        <BrowserIconAction
          type="button"
          variant="primary"
          label={text.annotationTitle}
          icon={<MessageSquarePlus aria-hidden />}
          ariaKeyShortcuts={structured ? undefined : 'c Alt+Enter'}
          onActivate={(event) => {
            if (event.isTrusted) open();
          }}
        />
      )}
    </div>
  );
}
