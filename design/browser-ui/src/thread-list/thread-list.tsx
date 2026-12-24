import {
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type MouseEvent,
  type ReactNode,
} from 'react';
import { useWindowedRows, type WindowPart } from '../windowed-list/index.js';
import './thread-list.css';

export interface BrowserThreadListItem {
  id: string;
  /** What the thread is about: the quoted passage, or a block's name. */
  quote: string;
  /** Who wrote the latest message. */
  author: string;
  /** The latest message's text. */
  message: string;
  /** One quiet line under the message, such as "2 replies" or "Resolved · 3". */
  meta: string;
  /** A resolved thread reads quieter. */
  resolved?: boolean;
  /** News the viewer has not read; the host puts the words in `unseenLabel`. */
  unseen?: boolean;
}

export interface BrowserThreadListProps {
  /** The list's name, such as "Comment threads". */
  label: string;
  /** In the order the host shows them: open threads first, newest activity first, then resolved. */
  items: readonly BrowserThreadListItem[];
  /** The thread whose card is the tab stop when the list appears, such as the one just left; it is
   * drawn wherever it is, so the host can focus it. Else the first. */
  initialCurrent?: string;
  /** The words for an unseen thread's dot, such as "New". */
  unseenLabel: string;
  onOpen(id: string, event: MouseEvent<HTMLButtonElement>): void;
  /** Shown instead of the list while it has no thread. */
  empty?: ReactNode;
}

/** A card with a one-line quote and the gap below it, until it is measured. */
const ROW_ESTIMATE = 98;

/** The longest list drawn whole. At six elements a card it keeps the 1,500-element budget (#8490). */
const DRAWN_WHOLE = 200;

/** The Comments panel's threads as cards (m3, #7089): each names its quote, the latest message and
 * a quiet meta line; a card opens its thread. The list is one tab stop; arrow keys, Home and End move
 * between all cards and Enter or Space opens one. A list over `DRAWN_WHOLE` draws only the cards near
 * the viewport and the tab stop: each names its place in the whole list, but the browser's find in
 * page and a screen reader's browse mode see the drawn cards only. Order and wording belong to the
 * host. */
export function BrowserThreadList({ empty, ...list }: BrowserThreadListProps) {
  return list.items.length ? <ThreadCards {...list} /> : (empty ?? null);
}

function ThreadCards({
  label,
  items,
  initialCurrent,
  unseenLabel,
  onOpen,
}: Omit<BrowserThreadListProps, 'empty'>) {
  const list = useRef<HTMLUListElement>(null);
  const [current, setCurrent] = useState(initialCurrent);
  const moved = useRef(false);
  // The tab stop is the card last moved to while it is listed, else the first.
  const stop = Math.max(
    0,
    items.findIndex((item) => item.id === current),
  );
  const { parts, measure } = useWindowedRows({
    list,
    count: items.length,
    estimate: ROW_ESTIMATE,
    kept: stop,
  });
  // A short list measures its rows all the same, so one that grows past the limit keeps its place.
  const drawn: WindowPart[] =
    items.length > DRAWN_WHOLE ? parts : items.map((_, index) => ({ kind: 'row', index }));
  // A key can move to a card that was not drawn: focus follows once it is the tab stop.
  useLayoutEffect(() => {
    if (!moved.current) return;
    moved.current = false;
    list.current?.querySelector<HTMLElement>('.tmt-thread-card[tabindex="0"]')?.focus();
  }, [current]);
  const move = (event: KeyboardEvent<HTMLButtonElement>, index: number) => {
    const last = items.length - 1;
    const next =
      event.key === 'ArrowDown'
        ? Math.min(index + 1, last)
        : event.key === 'ArrowUp'
          ? Math.max(index - 1, 0)
          : event.key === 'Home'
            ? 0
            : event.key === 'End'
              ? last
              : undefined;
    if (next === undefined || event.altKey || event.ctrlKey || event.metaKey) return;
    event.preventDefault();
    if (next === index) return event.currentTarget.focus();
    moved.current = true;
    setCurrent(items[next]!.id);
  };
  return (
    <ul ref={list} className="tmt-thread-list" aria-label={label}>
      {drawn.map((part, at) => {
        if (part.kind === 'space')
          return <li key={`space-${at}`} aria-hidden="true" style={{ height: part.height }} />;
        const { index } = part;
        const item = items[index]!;
        return (
          <li
            key={item.id}
            ref={measure(index)}
            className="tmt-thread-list-row"
            aria-setsize={items.length}
            aria-posinset={index + 1}
          >
            <button
              type="button"
              className="tmt-thread-card"
              data-thread-id={item.id}
              data-resolved={item.resolved || undefined}
              tabIndex={index === stop ? 0 : -1}
              onFocus={() => setCurrent(item.id)}
              onKeyDown={(event) => move(event, index)}
              onClick={(event) => onOpen(item.id, event)}
            >
              <span className="tmt-thread-card-quote">{item.quote}</span>
              <span className="tmt-thread-card-message">
                <strong>{item.author}</strong> {item.message}
              </span>
              <span className="tmt-thread-card-meta">{item.meta}</span>
              {item.unseen && (
                <span className="tmt-ui-attention-dot tmt-thread-card-dot" data-placement="overlay">
                  <span className="tmt-ui-visually-hidden">{unseenLabel}</span>
                </span>
              )}
            </button>
          </li>
        );
      })}
    </ul>
  );
}
