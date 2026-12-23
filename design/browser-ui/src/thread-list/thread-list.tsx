import {
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type MouseEvent,
  type ReactNode,
} from 'react';
import { useWindowedRows } from '../windowed-list/index.js';
import './thread-list.css';

/** A card with its gap before it is drawn and measured. */
const CARD_ESTIMATE = 96;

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
  /** A card the list draws and starts on, such as the one whose thread the host is returning
   * from, so the host can focus it. Read when the list appears. */
  returnTo?: string;
}

/** The Comments panel's threads as cards (m3, #7089): each names its quote, the latest message and
 * a quiet meta line; a card opens its thread. The list is one tab stop; arrow keys, Home and End move
 * between cards and Enter or Space opens one. Order and wording belong to the host.
 *
 * A long list draws only the cards near its viewport, plus the one that is the tab stop (#8490):
 * each drawn card says its place and the list's size, and the browser's find-in-page does not
 * reach the cards that are not drawn. */
export function BrowserThreadList({ empty, ...props }: BrowserThreadListProps) {
  return props.items.length ? <Cards {...props} /> : (empty ?? null);
}

function Cards({
  label,
  items,
  unseenLabel,
  onOpen,
  returnTo,
}: Omit<BrowserThreadListProps, 'empty'>) {
  const list = useRef<HTMLUListElement>(null);
  const [current, setCurrent] = useState(returnTo);
  // The tab stop is the card last moved to while it is listed, else the first.
  const stop = Math.max(
    0,
    items.findIndex((item) => item.id === current),
  );
  const rows = useWindowedRows({
    count: items.length,
    estimate: CARD_ESTIMATE,
    list,
    kept: stop,
  });
  const cardOf = (id: string) =>
    list.current?.querySelector<HTMLButtonElement>(`[data-thread-id="${CSS.escape(id)}"]`);
  // A card moved to before it was drawn takes focus once it is drawn as the tab stop.
  const awaited = useRef<string>(undefined);
  useLayoutEffect(() => {
    if (awaited.current === undefined) return;
    cardOf(awaited.current)?.focus();
    awaited.current = undefined;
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
    const { id } = items[next]!;
    const card = cardOf(id);
    if (card) return card.focus();
    awaited.current = id;
    setCurrent(id);
  };
  return (
    <ul ref={list} className="tmt-thread-list" aria-label={label}>
      {rows.parts.map((part, at) => {
        if (part.kind === 'space')
          return <li key={`space:${at}`} aria-hidden="true" style={{ height: part.height }} />;
        const item = items[part.index]!;
        return (
          <li
            key={item.id}
            ref={rows.measure(part.index)}
            aria-setsize={items.length}
            aria-posinset={part.index + 1}
          >
            <button
              type="button"
              className="tmt-thread-card"
              data-thread-id={item.id}
              data-resolved={item.resolved || undefined}
              tabIndex={part.index === stop ? 0 : -1}
              onFocus={() => setCurrent(item.id)}
              onKeyDown={(event) => move(event, part.index)}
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
