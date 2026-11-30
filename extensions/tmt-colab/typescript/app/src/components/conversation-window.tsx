import {
  createContext,
  useCallback,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type ComponentPropsWithoutRef,
  type ReactNode,
} from 'react';
import { BrowserAction } from '@tmt/browser-ui/react';
import { text } from '../strings.js';
import { useNotificationConversation } from '../reply-notification-context.js';
import { addVisibilityListener, removeVisibilityListener } from '../page-visibility.js';

/** The viewer's own writer in this window, so a turn can tell its writer's message from another
 * person's (#7026: Chat draws only the viewer's own on the own side). */
export const ConversationOwnWriter = createContext<string | undefined>(undefined);

const bottomThreshold = 24;
function atBottom(node: HTMLElement) {
  return node.scrollHeight - node.clientHeight - node.scrollTop <= bottomThreshold;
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
/** Owns history scrolling; callers retain placement, draft and action lifetimes. */
export function ConversationWindow({
  title,
  collapsed = false,
  summary,
  hideHeader = false,
  historyLabel,
  caption,
  actions,
  messageIds,
  ownWriter,
  historyClassName = '',
  notice,
  composer,
  footer,
  overlay,
  notificationDestination,
  waitForFonts = false,
  children,
  className = '',
  ...attributes
}: Omit<ComponentPropsWithoutRef<'section'>, 'title'> & {
  title: ReactNode;
  collapsed?: boolean;
  summary?: ReactNode;
  hideHeader?: boolean;
  historyLabel?: string;
  caption?: string;
  actions: ReactNode;
  messageIds: readonly string[];
  ownWriter?: string;
  historyClassName?: string;
  notice?: ReactNode;
  composer?: ReactNode;
  /** After the composer, and shown while the history is collapsed. */
  footer?: ReactNode;
  overlay?: ReactNode;
  notificationDestination?: string;
  /** Let fonts settle briefly before the initial history layout. */
  waitForFonts?: boolean;
}) {
  if (hideHeader && !historyLabel)
    throw new Error('A headerless conversation requires a history label');
  const headingId = useId();
  const root = useRef<HTMLElement>(null);
  const history = useRef<HTMLDivElement>(null);
  const content = useRef<HTMLDivElement>(null);
  const arrivals = useRef<HTMLDivElement>(null);
  const previous = useRef<Set<string>>(undefined);
  const following = useRef(true);
  const position = useRef<ReturnType<typeof scrollPosition> | undefined>(undefined);
  const [pending, setPending] = useState(false);
  const [historyReady, setHistoryReady] = useState(!waitForFonts);
  const notification = useNotificationConversation(notificationDestination);
  const notificationRef = useRef(notification);
  const revealFrame = useRef<number>(undefined);
  notificationRef.current = notification;
  const clearPending = useCallback(() => {
    // Removing a focused action must not drop keyboard focus to the document.
    if (arrivals.current?.contains(document.activeElement))
      history.current?.focus({ preventScroll: true });
    setPending(false);
  }, []);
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
    const record = [...node.querySelectorAll<HTMLElement>('[data-conversation-record]')].find(
      (element) => element.dataset.conversationRecord === request.recordKey,
    );
    if (!record) return;
    const scroller = scrollerOf(node);
    scroller.scrollTop += record.getBoundingClientRect().top - scroller.getBoundingClientRect().top;
    position.current = scrollPosition(scroller);
    following.current = atBottom(scroller);
    if (following.current) clearPending();
    node.focus({ preventScroll: true });
    reportReading();
    notificationRef.current.revealed?.(request.id);
  }, [clearPending, reportReading]);
  const scrolled = useCallback(() => {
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
    following.current = atBottom(node);
    if (following.current) clearPending();
    reportReading();
  }, [clearPending, reportReading]);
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
  useLayoutEffect(() => {
    if (!waitForFonts) return;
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
  }, [waitForFonts]);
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
    previous.current = ids;
    if (opened || own || (added.length && following.current)) latest();
    else if (added.some((id) => !landing || !mine(id))) setPending(true);
  }, [messageIds, ownWriter, latest]);
  useLayoutEffect(() => {
    requestReveal();
    return () => {
      if (revealFrame.current !== undefined) cancelAnimationFrame(revealFrame.current);
      revealFrame.current = undefined;
    };
  }, [notification.reveal, messageIds, requestReveal]);
  useLayoutEffect(() => {
    const observer = new ResizeObserver(() => {
      // Chat keeps its drawer mounted while closed. A hidden history has no
      // reading position to retain; its next visible size opens at latest.
      const node = history.current && scrollerOf(history.current);
      if (node && (!node.clientHeight || atBottom(node))) following.current = true;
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
        {!hideHeader && (
          <header className="conversation-window-bar thread-bar">
            <div className="conversation-heading">
              <h2 className="conversation-title" id={headingId}>
                {title}
              </h2>
              {caption && <span className="conversation-caption">{caption}</span>}
            </div>
            <span className="thread-bar-actions">{actions}</span>
          </header>
        )}
        {notice}
        {collapsed && summary}
        <div className="conversation-history" hidden={collapsed || !historyReady}>
          <div
            className={`conversation-messages ${historyClassName}`}
            ref={history}
            role="region"
            aria-labelledby={historyLabel ? undefined : headingId}
            aria-label={historyLabel}
            tabIndex={-1}
            onScroll={scrolled}
          >
            <div className="conversation-message-content" ref={content}>
              {children}
            </div>
          </div>
          <div
            className="conversation-arrivals"
            ref={arrivals}
            role="status"
            aria-live="polite"
            aria-atomic="true"
          >
            {pending && (
              <BrowserAction
                type="button"
                variant="text"
                label={text.newMessages}
                onActivate={(event) => {
                  if (event.isTrusted) latest();
                }}
              />
            )}
          </div>
        </div>
        {composer && (
          <div className="conversation-composer" hidden={collapsed}>
            {composer}
          </div>
        )}
        {footer}
        {overlay}
      </section>
    </ConversationOwnWriter>
  );
}
