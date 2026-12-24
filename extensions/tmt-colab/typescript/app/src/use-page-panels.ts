import { useEffect, useMemo, useRef, useState } from 'react';
import type { PageHeaderAction } from './page-header-actions.js';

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
    return sidePanel(sessionStorage.getItem(PANEL_KEY));
  } catch {
    return null;
  }
}

/** Keeps the panel the window opens its next page with; null for none. */
export function rememberWindowPanel(value: WindowPanel | null) {
  try {
    if (value) sessionStorage.setItem(PANEL_KEY, value);
    else sessionStorage.removeItem(PANEL_KEY);
  } catch {
    // The current page still works without session storage.
  }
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
  // Comments shows its cards over the last thread's view, which stays mounted and hidden, so a
  // draft, a send in flight or a failed row survives a trip to the list (#7089).
  const [listing, setListing] = useState(panel === 'comments');
  const shown = useRef(panel);
  shown.current = panel;
  useEffect(() => {
    if (panel !== 'chat') setChatActivation(undefined);
  }, [panel]);
  useEffect(() => setChatActivation(undefined), [binding]);
  useEffect(() => {
    const saved = embedded ? null : windowPanel();
    setActiveThread(null);
    setPanel(saved);
    setListing(saved === 'comments');
    setChatOpened(saved === 'chat');
    setChatActivation(undefined);
  }, [pageId, embedded]);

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
  return { panel, chatOpened, chatActivation, activeThread, listing, ...actions };
}
