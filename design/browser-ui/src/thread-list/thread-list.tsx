import {
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type MouseEvent,
  type ReactNode,
} from 'react';
import { useWindowedRows } from '../windowed-list/use-windowed-rows.js';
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
  /** The words for an unseen thread's dot, such as "New". */
  unseenLabel: string;
  onOpen(id: string, event: MouseEvent<HTMLButtonElement>): void;
  /** The card the list opens at: drawn, and its tab stop, wherever it is. The host names the thread
   * it returns from here, then focuses its card. */
  initial?: string;
  /** Shown instead of the list while it has no thread. */
  empty?: ReactNode;
}

/** A one-line quote's card with the space after it; drawn cards are measured. */
const CARD_HEIGHT = 96;

/** The Comments panel's threads as cards (m3, #7089): each names its quote, the latest message and
 * a quiet meta line; a card opens its thread. The list is one tab stop; arrow keys, Home and End move
 * between cards and Enter or Space opens one. Order and wording belong to the host. Only the cards
 * near the viewport and the tab stop are drawn (#8490); each states its place among all threads. */
export function BrowserThreadList(props: BrowserThreadListProps) {
  return props.items.length ? <Cards {...props} /> : (props.empty ?? null);
}

function Cards({ label, items, unseenLabel, onOpen, initial }: BrowserThreadListProps) {
  const list = useRef<HTMLUListElement>(null);
  const [current, setCurrent] = useState(initial);
  // The tab stop is the card last moved to while it is listed, else the first.
  const stop = Math.max(
    0,
    items.findIndex((item) => item.id === current),
  );
  const { parts, measure } = useWindowedRows({
    count: items.length,
    estimate: CARD_HEIGHT,
    list,
    kept: stop,
  });
  const card = (index: number) =>
    list.current?.querySelector<HTMLButtonElement>(
      `[aria-posinset="${index + 1}"] > .tmt-thread-card`,
    );
  // A card that is not drawn becomes the tab stop first, and takes focus once drawn.
  const pendingFocus = useRef<number>(undefined);
  useLayoutEffect(() => {
    if (pendingFocus.current === undefined) return;
    card(pendingFocus.current)?.focus();
    pendingFocus.current = undefined;
  });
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
    const target = card(next);
    if (target) return target.focus();
    pendingFocus.current = next;
    setCurrent(items[next]!.id);
  };
  return (
    <ul ref={list} className="tmt-thread-list" aria-label={label}>
      {parts.map((part, at) => {
        if (part.kind === 'space') {
          const place = at === 0 ? 'before' : at === parts.length - 1 ? 'after' : 'between';
          return <li key={place} aria-hidden="true" style={{ height: part.height }} />;
        }
        const { index } = part;
        const item = items[index]!;
        return (
          <li
            key={item.id}
            ref={measure(index)}
            className="tmt-thread-list-item"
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
