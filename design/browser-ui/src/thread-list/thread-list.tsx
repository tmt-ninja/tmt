import {
  useImperativeHandle,
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type MouseEvent,
  type ReactNode,
  type Ref,
} from 'react';
import { useWindowedRows, type WindowPart } from '../windowed-list/index.js';
import './thread-list.css';

/** A list this short draws every card; a longer one draws only those near its viewport (#8490).
 * A card is at most 8 elements, so this many stay within the 1,500 an open surface may hold. */
const DRAW_ALL = 150;
/** A card's height before it is measured. */
const CARD_HEIGHT = 96;

export interface BrowserThreadListHandle {
  /** Focuses a listed thread's card, drawing it first when it is away from the viewport. */
  focus(id: string, options?: FocusOptions): void;
}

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
  ref?: Ref<BrowserThreadListHandle>;
}

/** The Comments panel's threads as cards (m3, #7089): each names its quote, the latest message and
 * a quiet meta line; a card opens its thread. The list is one tab stop; arrow keys, Home and End move
 * between cards and Enter or Space opens one. Order and wording belong to the host. A list longer
 * than 150 draws the cards near its viewport and the tab stop (#8490): each drawn card states its
 * place in the whole list, and the browser's find reaches the drawn cards only. */
export function BrowserThreadList({ empty, ...props }: BrowserThreadListProps) {
  // The cards mount with their list element, which the window measures and listens around.
  return props.items.length ? <ThreadCards {...props} /> : (empty ?? null);
}

function ThreadCards({
  label,
  items,
  unseenLabel,
  onOpen,
  ref,
}: Omit<BrowserThreadListProps, 'empty'>) {
  const list = useRef<HTMLUListElement>(null);
  const [current, setCurrent] = useState<string>();
  // The tab stop is the card last moved to while it is listed, else the first.
  const found = items.findIndex((item) => item.id === current);
  const stopIndex = Math.max(found, 0);
  const stop = items[stopIndex]!.id;
  const windowed = useWindowedRows({
    count: items.length,
    estimate: CARD_HEIGHT,
    overscan: 12,
    list,
    kept: stopIndex,
  });
  const parts: WindowPart[] =
    items.length > DRAW_ALL ? windowed.parts : items.map((_, index) => ({ kind: 'row', index }));
  const card = (id: string) =>
    list.current?.querySelector<HTMLButtonElement>(
      `.tmt-thread-card[data-thread-id="${CSS.escape(id)}"]`,
    );
  // A card that is not drawn becomes the tab stop, which is always drawn, and takes focus then.
  const pending = useRef<{ id: string; options?: FocusOptions }>(undefined);
  const focus = (id: string, options?: FocusOptions) => {
    if (!items.some((item) => item.id === id)) return;
    setCurrent(id);
    const node = card(id);
    if (node) node.focus(options);
    else pending.current = { id, options };
  };
  useLayoutEffect(() => {
    const wanted = pending.current;
    if (!wanted) return;
    pending.current = undefined;
    card(wanted.id)?.focus(wanted.options);
  });
  useImperativeHandle(ref, () => ({ focus }));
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
    focus(items[next]!.id);
  };
  return (
    <ul ref={list} className="tmt-thread-list" aria-label={label}>
      {parts.map((part, at) => {
        if (part.kind === 'space')
          return (
            <li
              key={`space-${at}`}
              aria-hidden="true"
              className="tmt-thread-list-space"
              style={{ height: part.height }}
            />
          );
        const item = items[part.index]!;
        return (
          <li
            key={item.id}
            ref={windowed.measure(part.index)}
            aria-posinset={part.index + 1}
            aria-setsize={items.length}
          >
            <button
              type="button"
              className="tmt-thread-card"
              data-thread-id={item.id}
              data-resolved={item.resolved || undefined}
              tabIndex={item.id === stop ? 0 : -1}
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
