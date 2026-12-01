import { useRef, useState, type KeyboardEvent, type MouseEvent, type ReactNode } from 'react';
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
  /** Shown instead of the list while it has no thread. */
  empty?: ReactNode;
}

/** The Comments panel's threads as cards (m3, #7089): each names its quote, the latest message and
 * a quiet meta line; a card opens its thread. The list is one tab stop; arrow keys, Home and End move
 * between cards and Enter or Space opens one. Order and wording belong to the host. */
export function BrowserThreadList({
  label,
  items,
  unseenLabel,
  onOpen,
  empty,
}: BrowserThreadListProps) {
  const list = useRef<HTMLUListElement>(null);
  const [current, setCurrent] = useState<string>();
  if (!items.length) return empty ?? null;
  // The tab stop is the card last moved to while it is listed, else the first.
  const stop = items.some((item) => item.id === current) ? current : items[0]!.id;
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
    setCurrent(items[next]!.id);
    list.current
      ?.querySelectorAll<HTMLButtonElement>(':scope > li > .tmt-thread-card')
      [next]?.focus();
  };
  return (
    <ul ref={list} className="tmt-thread-list" aria-label={label}>
      {items.map((item, index) => (
        <li key={item.id}>
          <button
            type="button"
            className="tmt-thread-card"
            data-thread-id={item.id}
            data-resolved={item.resolved || undefined}
            tabIndex={item.id === stop ? 0 : -1}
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
      ))}
    </ul>
  );
}
