import {
  createContext,
  useCallback,
  useLayoutEffect,
  useRef,
  useState,
  type ComponentPropsWithoutRef,
  type ReactNode,
} from 'react';
import { ArrowUp } from 'lucide-react';
import { BrowserAction } from '@tmt/browser-ui/react';
import { text } from '../strings.js';
import { useNotificationConversation } from '../reply-notification-context.js';
import { addVisibilityListener, removeVisibilityListener } from '../page-visibility.js';

/** The viewer's own writer in this window, so a turn can tell its writer's message from another
 * person's (#7026: Chat draws only the viewer's own on the own side). */
export const ConversationOwnWriter = createContext<string | undefined>(undefined);

const bottomThreshold = 24;
function atBottom(position: ReturnType<typeof scrollPosition>, range = position) {
  return range.contentHeight - range.height - position.top <= bottomThreshold;
}
function scrollPosition(node: HTMLElement) {
  return { top: node.scrollTop, height: node.clientHeight, contentHeight: node.scrollHeight };
}
/** The element whose scroll offset is the reading position: the history when it scrolls itself,
 * else the nearest ancestor that does (the Comments panel's body, which also holds the pinned
 * composer and the footer). */
function scrollerOf(history: HTMLElement): HTMLElement {
  if (getComputedStyle(history).overflowY !== 'visible') return history;
  for (let node = history.parentElement; node; node = node.parentElement) {
    const overflow = getComputedStyle(node).overflowY;
    if (overflow === 'auto' || overflow === 'scroll' || overflow === 'overlay') return node;
  }
  return history;
}
function recordOf(history: HTMLElement, id: string) {
  return [...history.querySelectorAll<HTMLElement>('[data-conversation-record]')].find(
    (element) => element.dataset.conversationRecord === id,
  );
}
/** Whether a turn has left the screen at the top, but for a sliver. */
function isAbove(row: HTMLElement, scroller: HTMLElement) {
  return (
    row.getBoundingClientRect().bottom <= scroller.getBoundingClientRect().top + bottomThreshold
  );
}
/** Owns history scrolling; callers retain placement, draft and action lifetimes. */
export function ConversationWindow({
  historyLabel,
  messageIds,
  ownWriter,
  historyClassName = '',
  typing,
  notice,
  composer,
  footer,
  overlay,
  notificationDestination,
  waitForFonts = false,
  earlier,
  children,
  className = '',
  ...attributes
}: ComponentPropsWithoutRef<'section'> & {
  /** Names the history region: a conversation draws no title row of its own. */
  historyLabel: string;
  messageIds: readonly string[];
  ownWriter?: string;
  historyClassName?: string;
  /** A reply replacing these indicators already has a place in the chat. */
  typing?: ReadonlySet<string>;
  notice?: ReactNode;
  composer?: ReactNode;
  /** After the composer. */
  footer?: ReactNode;
  overlay?: ReactNode;
  notificationDestination?: string;
  /** Let fonts settle briefly before the initial history layout. */
  waitForFonts?: boolean;
  /** Older turns are not mounted yet: called as the reader nears the top (or a requested reply is
   * not found), and the host mounts the next batch. The reading position stays where it was. */
  earlier?: () => void;
}) {
  const root = useRef<HTMLElement>(null);
  const history = useRef<HTMLDivElement>(null);
  const content = useRef<HTMLDivElement>(null);
  const arrivals = useRef<HTMLDivElement>(null);
  const previous = useRef<Set<string>>(undefined);
  const previousTyping = useRef(typing);
  const following = useRef(true);
  const position = useRef<ReturnType<typeof scrollPosition> | undefined>(undefined);
  const [pending, setPending] = useState(false);
  // An arrival that landed above what is on screen, such as a late answer under its question. The
  // reader at the end is told of it too, until it has been on screen (#9369).
  const [above, setAbove] = useState<string>();
  const aboveRef = useRef<string>(undefined);
  // Set while the reader's way to it needs older turns that are not mounted yet.
  const seeking = useRef(false);
  // Fonts that are already loaded leave nothing to wait for: the history shows in its first frame.
  const [historyReady, setHistoryReady] = useState(
    () => !waitForFonts || document.fonts.status === 'loaded',
  );
  const notification = useNotificationConversation(notificationDestination);
  const notificationRef = useRef(notification);
  const revealFrame = useRef<number>(undefined);
  notificationRef.current = notification;
  const earlierRef = useRef(earlier);
  earlierRef.current = earlier;
  const top = useRef<HTMLDivElement>(null);
  // The distance from the reading position to the end, kept while older turns mount above it.
  const anchor = useRef<number>(undefined);
  const keepFocus = useCallback(() => {
    // Removing a focused action must not drop keyboard focus to the document.
    if (arrivals.current?.contains(document.activeElement))
      history.current?.focus({ preventScroll: true });
  }, []);
  const clearPending = useCallback(() => {
    if (aboveRef.current === undefined) keepFocus();
    setPending(false);
  }, [keepFocus]);
  const markAbove = useCallback((id: string | undefined) => {
    aboveRef.current = id;
    seeking.current = false;
    setAbove(id);
  }, []);
  /** Forgets the arrival above once it has been on screen. */
  const seeAbove = useCallback(() => {
    const node = history.current;
    const id = aboveRef.current;
    if (!node || id === undefined) return;
    const row = recordOf(node, id);
    if (!row || isAbove(row, scrollerOf(node))) return;
    if (following.current) keepFocus();
    markAbove(undefined);
  }, [keepFocus, markAbove]);
  const reportReading = useCallback(() => {
    const node = history.current;
    notificationRef.current.report({
      visible:
        !!node &&
        !node.ownerDocument.hidden &&
        node.clientHeight > 0 &&
        node.getClientRects().length > 0,
      atEnd: following.current,
    });
  }, []);
  const revealRecord = useCallback(() => {
    const node = history.current;
    const request = notificationRef.current.reveal;
    if (!node || !request || !node.clientHeight || !node.getClientRects().length) return;
    const record = recordOf(node, request.recordKey);
    if (!record) {
      // A reply older than the mounted turns: mount the next batch, and look again after it.
      earlierRef.current?.();
      return;
    }
    const scroller = scrollerOf(node);
    scroller.scrollTop += record.getBoundingClientRect().top - scroller.getBoundingClientRect().top;
    position.current = scrollPosition(scroller);
    following.current = atBottom(position.current);
    if (following.current) clearPending();
    node.focus({ preventScroll: true });
    reportReading();
    notificationRef.current.revealed?.(request.id);
  }, [clearPending, reportReading]);
  const sampleScroll = useCallback(
    (source: 'scroll' | 'arrival') => {
      const node = history.current && scrollerOf(history.current);
      if (!node) return;
      const previousPosition = position.current;
      const currentPosition = scrollPosition(node);
      position.current = currentPosition;
      // A queued scroll may reflect a layout clamp before size observation.
      // Only ignore the offset that the shrinking range can clamp to, using
      // either content/viewport ordering. A reader's different offset still
      // detaches even when a resize is pending; size observation owns following.
      if (
        !previousPosition ||
        currentPosition.top ===
          Math.min(
            previousPosition.top,
            Math.max(
              0,
              Math.min(previousPosition.contentHeight, currentPosition.contentHeight) -
                Math.max(previousPosition.height, currentPosition.height),
            ),
          )
      )
        return;
      // The DOM already contains the incoming row, but the reader scrolled in the old range.
      following.current = atBottom(
        currentPosition,
        source === 'arrival' ? previousPosition : currentPosition,
      );
      if (following.current) clearPending();
      reportReading();
    },
    [clearPending, reportReading],
  );
  const scrolled = useCallback(() => {
    sampleScroll('scroll');
    seeAbove();
  }, [sampleScroll, seeAbove]);
  const requestReveal = useCallback(() => {
    if (!notificationRef.current.reveal || revealFrame.current !== undefined) return;
    // Native Drawer promotion/focus runs in its parent's layout effect. Reveal
    // after that opening phase rather than racing it from the child effect.
    revealFrame.current = requestAnimationFrame(() => {
      revealFrame.current = undefined;
      revealRecord();
    });
  }, [revealRecord]);
  const latest = useCallback(() => {
    const node = history.current && scrollerOf(history.current);
    if (!node) return;
    following.current = true;
    node.scrollTop = node.scrollHeight;
    position.current = scrollPosition(node);
    clearPending();
    reportReading();
  }, [clearPending, reportReading]);
  /** To the arrival above, at the top of the screen, mounting older turns until it is found. */
  const showAbove = useCallback(() => {
    const node = history.current;
    const id = aboveRef.current;
    if (!node || id === undefined) return;
    const row = recordOf(node, id);
    seeking.current = !row;
    if (!row) return earlierRef.current?.();
    const scroller = scrollerOf(node);
    scroller.scrollTop += row.getBoundingClientRect().top - scroller.getBoundingClientRect().top;
    position.current = scrollPosition(scroller);
    following.current = atBottom(position.current);
    node.focus({ preventScroll: true });
    markAbove(undefined);
    reportReading();
  }, [markAbove, reportReading]);
  useLayoutEffect(() => {
    if (!waitForFonts || historyReady) return;
    let active = true;
    const show = () => {
      if (active) setHistoryReady(true);
    };
    const timeout = window.setTimeout(show, 100);
    void document.fonts.ready.then(() => {
      window.clearTimeout(timeout);
      show();
    });
    return () => {
      active = false;
      window.clearTimeout(timeout);
    };
  }, [historyReady, waitForFonts]);
  useLayoutEffect(() => {
    if (!waitForFonts || !historyReady) return;
    latest();
    // The composer can finish laying out in the opening frame. Re-measure before
    // that frame paints, while respecting a requested jump to a specific reply.
    const frame = requestAnimationFrame(() => {
      if (following.current && !notificationRef.current.reveal) latest();
    });
    return () => cancelAnimationFrame(frame);
  }, [historyReady, latest, waitForFonts]);
  useLayoutEffect(() => {
    const ids = new Set(messageIds);
    const opened = previous.current === undefined;
    const added = [...ids].filter((id) => !previous.current?.has(id));
    // A record that takes the place of its echo is the same message landing, not a new one: it
    // moves the reader only if they follow the end (#5911). A retry keeps its echo's ID.
    const landing = [...(previous.current ?? [])].some(
      (id) => id.startsWith('echo:') && !ids.has(id),
    );
    const mine = (id: string) =>
      id.startsWith('echo:') ||
      (!!ownWriter &&
        (id.startsWith(`comment:${ownWriter}:`) || id.startsWith(`ask:${ownWriter}:`)));
    const own = added.some((id) => mine(id) && (!landing || id.startsWith('echo:')));
    // The browser can defer the scroll event until after this commit (#7736).
    const contentHeight = position.current?.contentHeight;
    if (!opened && !own && added.length) sampleScroll('arrival');
    // Animate only a new turn at the live edge. A history batch, an echo being
    // adopted, and an open all preserve their measured height from the first paint.
    const chat = typing !== undefined;
    const occupied = previousTyping.current;
    previousTyping.current = typing;
    if (
      chat &&
      !opened &&
      following.current &&
      !landing &&
      added.length &&
      !window.matchMedia('(prefers-reduced-motion: reduce)').matches
    ) {
      for (const id of added) {
        if (occupied?.has(id)) continue;
        const row = content.current && recordOf(content.current, id);
        if (!row) continue;
        row.setAttribute('data-arriving', '');
        const release = () => row.removeAttribute('data-arriving');
        void Promise.allSettled(row.getAnimations().map((animation) => animation.finished)).then(
          release,
        );
      }
    }
    const known = previous.current;
    previous.current = ids;
    const follow = opened || own || (added.length > 0 && following.current);
    if (follow) latest();
    // A record that is gone leaves nothing to lead to.
    if (aboveRef.current !== undefined && !ids.has(aboveRef.current)) markAbove(undefined);
    const news = opened ? [] : added.filter((id) => !mine(id));
    const node = history.current;
    if (!news.length) return;
    if (!node?.clientHeight) {
      if (!follow) setPending(true);
      return;
    }
    const scroller = scrollerOf(node);
    const edge = scroller.getBoundingClientRect().top;
    // Only what comes in before a turn that was there already lands above. A history that loads, or
    // many turns that come at once, stand at the end. A turn that is not mounted is older than every
    // one that is.
    const last = [...node.querySelectorAll<HTMLElement>('[data-conversation-record]')].findLast(
      ({ dataset }) => known?.has(dataset.conversationRecord!),
    );
    const over = news.filter((id) => {
      if (!last) return false;
      const row = recordOf(node, id);
      if (!row) return earlierRef.current !== undefined;
      return (
        row.getBoundingClientRect().top < edge &&
        (row.compareDocumentPosition(last) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0
      );
    });
    // What comes in above a reader who has scrolled up moves nothing that they read.
    if (!follow && over.length === added.length && contentHeight !== undefined) {
      scroller.scrollTop += scroller.scrollHeight - contentHeight;
      position.current = scrollPosition(scroller);
    }
    // Measured after the reader's place is settled; the earliest one stays the target.
    const unseen = over.filter((id) => {
      const row = recordOf(node, id);
      return !row || isAbove(row, scroller);
    });
    if (aboveRef.current === undefined && unseen.length) markAbove(unseen[0]);
    if (!follow && over.length < news.length) setPending(true);
  }, [messageIds, ownWriter, latest, typing, sampleScroll, markAbove]);
  // A mounted batch is a new `earlier`: a reply the last look did not find is looked for again.
  useLayoutEffect(() => {
    requestReveal();
    return () => {
      if (revealFrame.current !== undefined) cancelAnimationFrame(revealFrame.current);
      revealFrame.current = undefined;
    };
  }, [notification.reveal, messageIds, earlier, requestReveal]);
  useLayoutEffect(() => {
    const observer = new ResizeObserver(() => {
      // Chat keeps its drawer mounted while closed. A hidden history has no
      // reading position to retain; its next visible size opens at latest.
      const node = history.current && scrollerOf(history.current);
      if (node && (!node.clientHeight || atBottom(scrollPosition(node)))) following.current = true;
      if (following.current) latest();
      else if (node) position.current = scrollPosition(node);
      requestReveal();
      reportReading();
    });
    if (history.current) observer.observe(history.current);
    if (content.current) observer.observe(content.current);
    // The window as a whole: a composer whose helper line wraps or whose tray grows moves the end of
    // a history that has no scroll of its own, so a reader at the end follows it there.
    if (root.current) observer.observe(root.current);
    addVisibilityListener(reportReading);
    reportReading();
    return () => {
      observer.disconnect();
      removeVisibilityListener(reportReading);
    };
  }, [latest, requestReveal, reportReading]);
  // Older turns mount above the reader without moving what they read: the distance to the end is
  // kept across the commit that adds them, before it paints.
  useLayoutEffect(() => {
    const distance = anchor.current;
    // Only a commit that mounted a batch reads the scroller: reading styles here forces a style
    // recalculation in every other commit of the panel.
    if (distance === undefined || !history.current) return;
    const node = scrollerOf(history.current);
    anchor.current = undefined;
    node.scrollTop = node.scrollHeight - distance;
    position.current = scrollPosition(node);
    requestReveal();
  });
  // Each batch that mounts on the way to the arrival above is looked through before it paints.
  useLayoutEffect(() => {
    if (seeking.current) showAbove();
  });
  // The top edge mounts the next batch while it is within a screen of the reader. The observer is
  // made anew after each batch, so a short history keeps mounting until it scrolls or is whole.
  useLayoutEffect(() => {
    const node = history.current;
    const edge = top.current;
    if (!earlier || !node || !edge) return;
    const scroller = scrollerOf(node);
    const observer = new IntersectionObserver(
      (entries) => {
        if (!entries.some((entry) => entry.isIntersecting) || anchor.current !== undefined) return;
        anchor.current = scroller.scrollHeight - scroller.scrollTop;
        earlierRef.current?.();
      },
      { root: scroller, rootMargin: '100% 0px 0px 0px' },
    );
    observer.observe(edge);
    return () => observer.disconnect();
  }, [earlier]);
  // A history with no scroll of its own (the Comments panel's) reads and follows in the ancestor
  // that scrolls; the history's own scroll event never fires there.
  useLayoutEffect(() => {
    const node = history.current;
    const scroller = node && scrollerOf(node);
    if (!scroller || scroller === node) return;
    scroller.addEventListener('scroll', scrolled, { passive: true });
    return () => scroller.removeEventListener('scroll', scrolled);
  }, [scrolled]);
  return (
    <ConversationOwnWriter value={ownWriter}>
      <section {...attributes} ref={root} className={`conversation-window ${className}`}>
        {notice}
        <div className="conversation-history" hidden={!historyReady}>
          <div
            className={`conversation-messages ${historyClassName}`}
            ref={history}
            role="region"
            aria-label={historyLabel}
            tabIndex={-1}
            onScroll={scrolled}
          >
            <div className="conversation-message-content" ref={content}>
              {earlier && <div className="conversation-earlier" ref={top} aria-hidden="true" />}
              {children}
            </div>
          </div>
          <div
            className="conversation-arrivals-place"
            data-above={above === undefined ? undefined : ''}
          >
            <div
              className="conversation-arrivals"
              ref={arrivals}
              role="status"
              aria-live="polite"
              aria-atomic="true"
            >
              {(pending || above !== undefined) && (
                <BrowserAction
                  type="button"
                  variant="text"
                  label={text.newMessages}
                  leadingIcon={above === undefined ? undefined : <ArrowUp aria-hidden="true" />}
                  onActivate={(event) => {
                    if (!event.isTrusted) return;
                    if (above !== undefined) showAbove();
                    else latest();
                  }}
                />
              )}
            </div>
          </div>
        </div>
        {composer && <div className="conversation-composer">{composer}</div>}
        {footer}
        {overlay}
      </section>
    </ConversationOwnWriter>
  );
}
