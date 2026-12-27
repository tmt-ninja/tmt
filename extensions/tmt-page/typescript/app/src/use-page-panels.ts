import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import type { PageHeaderAction } from './page-header-actions.js';
import { leftPages } from './left-pages.js';

type PagePanel = PageHeaderAction | 'reference';
const PANEL_KEY = 'tmt:colab:side-panel';
export type WindowPanel = 'comments' | 'chat' | 'resources' | 'tidy';
function sidePanel(value: string | null): WindowPanel | null {
  return value === 'comments' || value === 'chat' || value === 'resources' || value === 'tidy'
    ? value
    : null;
}

/** The panel this window opens its next page with. */
export function windowPanel() {
  try {
    return sessionStorage.getItem(PANEL_KEY) === 'chat' ? 'chat' : null;
  } catch {
    return null;
  }
}

/** The opening frame and the mounted page reserve the same outline column. */
export function outlineExpanded() {
  try {
    return localStorage.getItem('tmt:colab:outline-pin') === 'pinned';
  } catch {
    return false;
  }
}

/** Keeps the panel the window opens its next page with; null for none. */
export function rememberWindowPanel(value: WindowPanel | null) {
  try {
    if (value === 'chat') sessionStorage.setItem(PANEL_KEY, value);
    else sessionStorage.removeItem(PANEL_KEY);
  } catch {
    // The current page still works without session storage.
  }
}

/** At this width an open panel lies over the whole page. */
const PANEL_COVERS = '(max-width: 760px)';
const uncovers = new Set<() => void>();

/** The reader goes on to a page or a place in one: what they opened is what they see, so on a phone
 * the window's panel does not follow them there. `here` is a place on the page that is open, whose
 * panel closes now; another page opens without one. Back, Forward and a reload keep the panel. */
export function uncoverPage(here: boolean) {
  if (typeof matchMedia !== 'function' || !matchMedia(PANEL_COVERS).matches) return;
  rememberWindowPanel(null);
  if (here) for (const uncover of uncovers) uncover();
}

/** A request for the Chat composer to take focus once the panel is open. */
export interface ChatActivation {
  id: string;
  insertMention: boolean;
}

/**
 * Which of the page's panels is open (at most one), whether Chat has been opened on this page, the
 * Chat activation waiting for its composer, and the thread the Comments panel has selected. The
 * header, the keys, a notification and a thread link all open or close panels, so they say what they
 * mean here (`show`, `showThread`, `showNewThread`, `openChat`) instead of setting the pieces. Everything
 * page-specific clears when the page changes. Only an explicit rail or tab choice follows the
 * window (#7572), never a deep link, thread selection or draft.
 */
export function usePagePanels(pageId: string, binding: unknown, embedded: boolean) {
  const [panel, setPanel] = useState<PagePanel | null>(() => (embedded ? null : windowPanel()));
  const [chatOpened, setChatOpened] = useState(panel === 'chat');
  const [chatActivation, setChatActivation] = useState<ChatActivation>();
  const [activeThread, setActiveThread] = useState<string | null>(null);
  /** The page `activeThread` is of: another page is drawn once before the effect below runs. */
  const [threadPage, setThreadPage] = useState(pageId);
  // Comments shows its cards over the last thread's view, which stays mounted and hidden, so a
  // draft, a send in flight or a failed row survives a trip to the list (#7089).
  const [listing, setListing] = useState(panel === 'comments');
  const shown = useRef(panel);
  shown.current = panel;
  const discussion = useRef({ thread: activeThread, listing });
  discussion.current = { thread: activeThread, listing };
  useEffect(() => {
    if (panel !== 'chat') setChatActivation(undefined);
  }, [panel]);
  useEffect(() => setChatActivation(undefined), [binding]);
  useLayoutEffect(() => {
    // Restore the tab's discussion before the new page's first paint (#9145).
    const left = embedded ? undefined : leftPages.take(pageId, 'discussion');
    const saved = left ? 'comments' : embedded ? null : windowPanel();
    setActiveThread(left?.thread ?? null);
    setThreadPage(pageId);
    setPanel(saved);
    setListing(left ? left.listing : saved === 'comments');
    setChatOpened(saved === 'chat');
    setChatActivation(undefined);
    if (embedded) return;
    return () =>
      leftPages.note(pageId, {
        discussion: shown.current === 'comments' ? discussion.current : undefined,
      });
  }, [pageId, embedded]);

  useEffect(() => {
    if (embedded) return;
    const uncover = () =>
      setPanel((open) => (open === 'chat' || open === 'comments' ? null : open));
    uncovers.add(uncover);
    return () => void uncovers.delete(uncover);
  }, [embedded]);

  const actions = useMemo(() => {
    function remember(value: WindowPanel | null) {
      if (!embedded) rememberWindowPanel(value);
    }
    return {
      remember,
      /** The header opens a panel, or closes it when it is the one open. */
      toggle(value: PageHeaderAction) {
        if (sidePanel(value)) remember(shown.current === value ? null : sidePanel(value));
        if (value === 'chat') setChatOpened(true);
        setPanel((previous) => (previous === value ? null : value));
      },
      show(value: PagePanel) {
        setPanel(value);
      },
      close() {
        if (sidePanel(shown.current)) remember(null);
        setPanel(null);
      },
      /** Closes the open panel when it is one of `these`. */
      closeIf(...these: PagePanel[]) {
        setPanel((current) => (current && these.includes(current) ? null : current));
      },
      /** Comments led by a new or unsent thread's window (#7026, m3). The selected thread stays
       * selected under it, so its view (and its composer's agent directory read) is not mounted
       * again for every new thread. The window returns to where the person came from (#7089):
       * an open Comments stays as it was, and a window opened from the page leaves the cards. */
      showNewThread() {
        if (shown.current !== 'comments') setListing(true);
        setPanel('comments');
      },
      /** Comments on its list of threads (m3, #7089). */
      showList() {
        setListing(true);
        setPanel('comments');
      },
      /** Comments, with this thread selected. */
      showThread(id: string) {
        setListing(false);
        setActiveThread(id);
        setPanel('comments');
      },
      /** Chat, with `activation` for its composer (none: it opens without taking focus). */
      openChat(activation?: ChatActivation) {
        setChatOpened(true);
        setPanel('chat');
        setChatActivation(activation);
      },
      /** The composer took its activation. */
      settleChatActivation(id: string) {
        setChatActivation((current) => (current?.id === id ? undefined : current));
      },
      setActiveThread,
    };
  }, [embedded]);
  return {
    panel,
    chatOpened,
    chatActivation,
    activeThread: threadPage === pageId ? activeThread : null,
    listing,
    ...actions,
  };
}
