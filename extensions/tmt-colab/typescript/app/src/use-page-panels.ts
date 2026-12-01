import { useEffect, useMemo, useState } from 'react';
import type { PageHeaderAction } from './page-header-actions.js';

type PagePanel = PageHeaderAction | 'reference';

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
 * clears when the page changes, and a pending activation when Chat closes or the binding changes.
 */
export function usePagePanels(pageId: string, binding: unknown) {
  const [panel, setPanel] = useState<PagePanel | null>(null);
  const [chatOpened, setChatOpened] = useState(false);
  const [chatActivation, setChatActivation] = useState<ChatActivation>();
  const [activeThread, setActiveThread] = useState<string | null>(null);
  useEffect(() => {
    if (panel !== 'chat') setChatActivation(undefined);
  }, [panel]);
  useEffect(() => setChatActivation(undefined), [binding]);
  useEffect(() => {
    setActiveThread(null);
    setPanel(null);
    setChatOpened(false);
    setChatActivation(undefined);
  }, [pageId]);

  const actions = useMemo(
    () => ({
      /** The header opens a panel, or closes it when it is the one open. */
      toggle(value: PageHeaderAction) {
        if (value === 'chat') setChatOpened(true);
        setPanel((previous) => (previous === value ? null : value));
      },
      show(value: PagePanel) {
        setPanel(value);
      },
      close() {
        setPanel(null);
      },
      /** Closes the open panel when it is one of `these`. */
      closeIf(...these: PagePanel[]) {
        setPanel((current) => (current && these.includes(current) ? null : current));
      },
      /** Comments led by a new or unsent thread's window (#7026, m3). The selected thread stays
       * selected under it, so its view (and its composer's agent directory read) is not mounted
       * again for every new thread. */
      showNewThread() {
        setPanel('comments');
      },
      /** Comments, with this thread selected. */
      showThread(id: string) {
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
    }),
    [],
  );
  return { panel, chatOpened, chatActivation, activeThread, ...actions };
}
