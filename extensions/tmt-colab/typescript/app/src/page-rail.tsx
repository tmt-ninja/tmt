import { BrowserSideRail, type BrowserSideRailItem } from '@tmt/browser-ui/side-rail';
import { Library, ListChecks, MessageCircle, MessagesSquare, MousePointer2 } from 'lucide-react';
import { createContext, useContext, useLayoutEffect, type ReactNode, type Ref } from 'react';
import type { PageHeaderAction } from './page-header-actions.js';
import { text } from './strings.js';

/** What each page tool looks like, on the page's rail and on the one that holds its place. */
export const pageTools = {
  chat: { shortLabel: text.chat, icon: <MessageCircle /> },
  comments: { shortLabel: text.comments, icon: <MessagesSquare /> },
  select: { shortLabel: text.selectionModeShort, icon: <MousePointer2 /> },
  tidy: { shortLabel: text.tidyChecklists, icon: <ListChecks /> },
  resources: { shortLabel: text.resources.tab, icon: <Library /> },
};
export type PageTool = keyof typeof pageTools;
/** The tools of the page last on screen. The opening frame draws the same ones (#8815). */
export interface PageToolLayout {
  items: readonly PageTool[];
  outline: boolean;
}
export const LastPageTools = createContext<{ current: PageToolLayout }>({
  current: { items: ['chat'], outline: true },
});

/** What the page's tools show and do. */
export interface PageTools {
  /** The side panel the Chat and Comments buttons open. */
  panelId: string;
  /** The rail mounts with the page view, so its place (a phone's bar reserve) is final before the
   * router restores the scroll. Its panels open while the page's content is still drawn, so a switch
   * of pages never greys the openers; they are disabled once the page cannot be used. */
  usable: boolean;
  enabled: boolean;
  panel: PageHeaderAction | null;
  toggle(): void;
  chatUnread: boolean;
  /** Unconfirmed and failed Chat sends (#7544). */
  chatProblems: number;
  chatButton: Ref<HTMLButtonElement>;
  toggleChat(): void;
  /** The open threads; absent while the page's threads are still being verified: a place held, not a false 0. */
  comments?: number;
  /** Some thread has news for the viewer. */
  unseen: boolean;
  commentsButton: Ref<HTMLButtonElement>;
  toggleComments(): void;
  resources: {
    panelId: string;
    count?: number;
    button: Ref<HTMLButtonElement>;
    toggle(): void;
  };
  /** The To-dos tab's opener (#7157): it opens and closes the tab and never sends. */
  tidy?: { toggle(): void; button: Ref<HTMLButtonElement> };
  canSelect: boolean;
  /** The page is visible, but discussion has not finished verifying. */
  selectPending: boolean;
  /** A press already requested Selection mode and is waiting for verification. */
  selectQueued: boolean;
}
type PageToolItem = BrowserSideRailItem & { id: PageTool };

/** The page's tools in their order, wherever they are drawn. */
export function pageToolItems({
  panelId,
  enabled,
  panel,
  toggle,
  chatUnread,
  chatProblems,
  chatButton,
  toggleChat,
  comments,
  unseen,
  commentsButton,
  toggleComments,
  resources,
  tidy,
  canSelect,
  selectPending,
  usable,
}: PageTools): PageToolItem[] {
  // Chat and Comments each open in one action, and opening either leaves Selection mode (#6725).
  // A selection's thread window opens in Comments (#7026), so both stay on the rail throughout.
  const items: PageToolItem[] = [
    {
      id: 'chat',
      label: [
        text.chat,
        chatProblems ? text.chatUnconfirmed(chatProblems) : '',
        chatUnread ? text.chatUnread : '',
      ]
        .filter(Boolean)
        .join(' · '),
      ...pageTools.chat,
      ...(chatProblems ? { count: chatProblems } : {}),
      attention: chatUnread,
      controls: panelId,
      expanded: panel === 'chat',
      disabled: !usable,
      buttonRef: chatButton,
      onActivate: (event) => {
        if (event.isTrusted) toggleChat();
      },
    },
    {
      id: 'comments',
      // No open thread draws no number: the name still says (0) (#6731).
      label: text.commentsLabel(comments, unseen),
      ...pageTools.comments,
      count: comments,
      attention: unseen,
      controls: panelId,
      expanded: panel === 'comments',
      disabled: !usable,
      buttonRef: commentsButton,
      onActivate: (event) => {
        if (event.isTrusted) toggleComments();
      },
    },
  ];
  // Only what this page can use: a reader's or an archived page's rail has no Selection or Tidy
  // to-dos, never a disabled button in their place (#7026).
  if (canSelect || selectPending)
    items.push({
      id: 'select',
      label: text.selectionMode,
      ...pageTools.select,
      pressed: enabled,
      ariaKeyShortcuts: enabled ? 'c Escape' : 'c',
      onActivate: (event) => {
        if (event.isTrusted) toggle();
      },
    });
  if (tidy)
    items.push({
      id: 'tidy',
      label: text.tidyChecklists,
      help: text.tidyChecklistsHelp,
      ...pageTools.tidy,
      controls: panelId,
      expanded: panel === 'tidy',
      disabled: !usable,
      buttonRef: tidy.button,
      onActivate: (event) => {
        if (event.isTrusted) tidy.toggle();
      },
    });
  items.push({
    id: 'resources',
    label: `${text.resources.tab}${resources.count === undefined ? '' : ` (${resources.count})`}`,
    ...pageTools.resources,
    count: resources.count,
    controls: resources.panelId,
    expanded: panel === 'resources',
    disabled: !usable,
    buttonRef: resources.button,
    onActivate: (event) => {
      if (event.isTrusted) resources.toggle();
    },
  });
  return items;
}

/** The control belongs to trusted chrome; only mode is projected into author content.
 *
 * The page's tools in the shell's side rail (#7026): Chat, Comments, Selection and Tidy to-dos, in
 * that order, top to bottom on a wide window and left to right in a phone's bottom bar. */
export function PageFloatingActions({
  scope,
  end,
  column,
  outline = false,
  ...tools
}: PageTools & {
  column?: boolean;
  outline?: boolean;
  /** The page's More menu, after the tools. */
  end?: ReactNode;
  /** A hosted page's own box, which makes room for the rail (#7064). */
  scope?(): HTMLElement | null;
}) {
  const { panel, enabled, selectQueued } = tools;
  const all = pageToolItems(tools);
  // A temporary exit stays within reach while selecting, including on touch screens.
  const items = column
    ? all.filter(({ id }) => id === 'chat' || (id === 'select' && (enabled || selectQueued)))
    : all;
  const last = useContext(LastPageTools);
  useLayoutEffect(() => {
    last.current = { items: column ? ['chat'] : items.map((item) => item.id), outline };
  });
  return (
    <BrowserSideRail
      label={text.pageTools}
      items={items}
      end={column ? <div className="page-outline-slot" /> : end}
      scope={scope}
      // The hint would lie over the open panel; it returns when the panel closes.
      callout={{
        item: 'select',
        content:
          panel === 'chat' || panel === 'comments' || panel === 'tidy' || panel === 'resources'
            ? undefined
            : selectQueued
              ? text.discussionPending
              : enabled
                ? text.selectionModeHint
                : undefined,
      }}
    />
  );
}
