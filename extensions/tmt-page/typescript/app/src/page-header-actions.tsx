import { RemoteMoreMenu, useRemoteHeaderSource } from './remote-header.js';
import { Ellipsis, MessagesSquare, Library, ListChecks, MousePointer2 } from 'lucide-react';
import { useDocumentStrip } from './document-tabs.js';
import { createPortal } from 'react-dom';
import {
  type Ref,
  useContext,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from 'react';
import { PageMenu as BrowserMenu } from './page-menu.js';
import { BrowserIconAction, type BrowserMenuItem } from '@tmt/browser-ui/react';
import {
  Share2,
  Folder,
  CircleHelp,
  UserRound,
  Paperclip,
  Code2,
  Download,
  Bot,
  Settings,
  Info,
  Pin,
  Archive,
  CornerDownRight,
  LayoutTemplate,
  X,
  CircleDot,
  ListTree,
  PencilLine,
  Trash2,
} from 'lucide-react';
import { getThemeChoice, setThemeChoice, subscribeTheme, type ThemeChoice } from './theme.js';
import { text } from './strings.js';
import { pinMenuItem, type PagePinState } from './pins.js';
import { NeedsYouMenu, type PageAttention } from './needs-you-header.js';
import { pendingNeedsYouCount } from './needs-you.js';
import { SharedTopBar } from './shared-top-bar.js';

export type PageHeaderAction =
  | 'chat'
  | 'comments'
  | 'tidy'
  | 'resources'
  | 'agents'
  | 'files'
  | 'source'
  | 'export'
  | 'manage'
  | 'about'
  | 'questions'
  | 'archive'
  | 'put-under'
  | 'add-subpage'
  | 'page-state'
  | 'team-work-page'
  | 'rename'
  | 'open-parent'
  | 'open-page'
  | 'subpages'
  | 'template-save'
  | 'template-settings'
  | 'template-remove';

/** The trigger stays in the heading when its menu closes and the selected tool opens. */
export function moreButton(): HTMLButtonElement | undefined {
  return [
    ...document.querySelectorAll<HTMLButtonElement>(
      '.page-header-actions button[aria-haspopup="menu"]',
    ),
  ].find(
    (button) => !button.closest('dialog, [role="menu"]') && button.getClientRects().length > 0,
  );
}

export function moreButtonRect(): DOMRect | undefined {
  return moreButton()?.getBoundingClientRect();
}

/** Keeps this window's tab without changing the owner's Home list. */
function TabPin() {
  const tabs = useDocumentStrip();
  if (!tabs?.current || !tabs.togglePin) return null;
  const kept = tabs.preview !== tabs.current;
  return (
    <button
      type="button"
      className="page-tab-pin"
      aria-label="Pin tab"
      aria-pressed={kept}
      title={kept ? 'Unpin this tab' : 'Pin to keep it as a tab'}
      onClick={(event) => {
        if (event.isTrusted) tabs.togglePin?.();
      }}
    >
      <Pin aria-hidden="true" fill={kept ? 'currentColor' : 'none'} />
      <span>{kept ? 'Pinned' : 'Pin'}</span>
    </button>
  );
}

export function ChatHeading({
  name,
  state,
  closeButton,
  close,
}: {
  name?: string;
  state?: string;
  closeButton?: Ref<HTMLButtonElement>;
  close(): void;
}) {
  return (
    <header className="page-chat-heading">
      <Bot aria-hidden="true" />
      <div>
        <strong title={name}>{name ?? text.pageAgent}</strong>
        <span data-state={state}>
          {state === 'loading'
            ? text.loading
            : state === 'working'
              ? 'Working'
              : state === 'idle'
                ? 'Idle'
                : state === 'ended'
                  ? 'Ended'
                  : name
                    ? 'Status unavailable'
                    : 'Unassigned'}
        </span>
      </div>
      <span className="page-chat-back">
        <BrowserIconAction
          buttonRef={closeButton}
          type="button"
          variant="text"
          label={text.discussionClose}
          icon={<X aria-hidden="true" />}
          onActivate={(event) => {
            if (event.isTrusted) close();
          }}
        />
      </span>
    </header>
  );
}

interface PageTools {
  comments?: number;
  unseen: boolean;
  resources?: number;
  todos?: number;
  selecting: boolean;
  commentsOpen(): void;
  resourcesOpen(): void;
  tidyOpen?(): void;
  select?(): void;
}
export function PageHeaderActions({
  topic = false,
  menuSlot,
  attention,
  tools,
  files,
  canExport,
  canManage,
  elsewhere = false,
  canShare = true,
  readOnly = false,
  canFiles,
  canProjects,
  canArchive = false,
  canMove = false,
  canAddSubpage = false,
  canSetPageState = false,
  canSetTeam = false,
  canRename = false,
  parentTitle,
  subpageCount,
  onConvert,
  onRevert,
  onRemovedBlocks,
  showSource = true,
  pin,
  access,
  template,
  onSelect,
}: {
  /** One topic of a page, opened on its own (#9479): nothing here is about the whole page. */
  topic?: boolean;
  menuSlot?: HTMLElement | null;
  attention?: PageAttention;
  tools?: PageTools;
  files: number;
  canExport: boolean;
  canManage: boolean;
  /** A browser on another machine (#8762): what only the machine's own browser does is left out. */
  elsewhere?: boolean;
  /** An archived topic can only be read, brought back or deleted (#9479). */
  canShare?: boolean;
  canFiles: boolean;
  /** The viewer can set the page's projects (the picker is beside the title). */
  canProjects: boolean;
  canArchive?: boolean;
  canMove?: boolean;
  canAddSubpage?: boolean;
  canSetPageState?: boolean;
  canSetTeam?: boolean;
  /** The owner can rename the page in its title row (#6709). */
  canRename?: boolean;
  parentTitle?: string;
  /** A phone viewer's sub-pages (#6652): the owner has them in the status details, a wider
   * viewer's bar has its own chip. */
  subpageCount?: number;
  onConvert?(): void;
  onRevert?(): void;
  /** The page keeps its deleted blocks for a while (#8101). */
  onRemovedBlocks?(): void;
  showSource?: boolean;
  pin?: PagePinState;
  readOnly?: boolean;
  /** The page's sharing and connection words, the secondary text of the Share… item. */
  access: string;
  /** The owner may save this page as a template (`save`) or it is one (`template`) (#5077). */
  template?: 'save' | 'template';
  onSelect(action: PageHeaderAction | 'projects' | 'pin'): void;
}) {
  const choice = useSyncExternalStore(subscribeTheme, getThemeChoice);
  // The shared top bar owns Theme and the Remote link; the menu keeps neither.
  const sharedBar = useContext(SharedTopBar);
  const remoteAvailable = useRemoteHeaderSource() && !sharedBar;
  const [attentionOpen, setAttentionOpen] = useState(false);
  // The trigger remounts when it crosses between the title and the sticky bar.
  // Focus events from the portal still pass through the same navigation owner.
  const focusedMore = useRef(false);
  useLayoutEffect(() => {
    if (focusedMore.current && document.activeElement === document.body)
      moreButton()?.focus({ preventScroll: true });
  }, [menuSlot]);
  const count = attention && !topic ? pendingNeedsYouCount(attention.ready, attention.items) : 0;
  const waiting = count
    ? [{ key: 'needs-you', label: text.needsYouLabel(count), leadingIcon: <CircleHelp /> }]
    : [];
  const homePin = pinMenuItem(pin, canProjects, readOnly);
  const pinItem =
    homePin && tools
      ? { ...homePin, label: pin?.pinned ? 'Unpin from Home' : 'Pin to Home' }
      : homePin;
  // After Pin and before About, set apart (#5077).
  const templateItems: BrowserMenuItem[] =
    template === 'save'
      ? [{ key: 'template-save', label: text.templates.saveAs, leadingIcon: <LayoutTemplate /> }]
      : template === 'template'
        ? [
            {
              key: 'template-settings',
              label: text.templates.settings,
              leadingIcon: <LayoutTemplate />,
            },
            { key: 'template-remove', label: text.templates.remove, leadingIcon: <X /> },
          ]
        : [];
  const offered = (item: BrowserMenuItem) =>
    (canShare || item.key !== 'share') &&
    (!elsewhere || !['share', 'manage', 'agents'].includes(item.key));
  const topicItems: BrowserMenuItem[] = [
    { key: 'open-page', label: text.topic.openPage, leadingIcon: <CornerDownRight /> },
    ...(canRename ? [{ key: 'rename', label: text.rename.item, leadingIcon: <PencilLine /> }] : []),
    ...(onRemovedBlocks
      ? [{ key: 'removed-blocks', label: text.removedBlocks, leadingIcon: <Trash2 /> }]
      : []),
  ];
  const themes: BrowserMenuItem[] = sharedBar
    ? []
    : (['light', 'dark', 'system'] as const).map((theme) => ({
        key: theme,
        label: text.themeChoice[theme],
        checked: choice === theme,
      }));
  const legacyItems: BrowserMenuItem[] = [
    ...waiting,
    {
      key: 'share',
      label: text.shareItem,
      content: (
        <span className="more-item">
          <span>{text.shareItem}</span>
          <span className="more-item-detail">{access}</span>
        </span>
      ),
      disabled: !canManage,
    },
    ...(canRename ? [{ key: 'rename', label: text.rename.item }] : []),
    ...(canProjects ? [{ key: 'projects', label: text.projectsItem }] : []),
    ...(pinItem ? [pinItem] : []),
    ...templateItems.map((item, index) => ({
      key: item.key,
      label: item.label,
      ...(index === 0 ? { separated: true } : {}),
    })),
    ...(canMove ? [{ key: 'put-under', label: text.workBand.putUnder }] : []),
    ...(canAddSubpage ? [{ key: 'add-subpage', label: text.workBand.addSubpage }] : []),
    ...(canSetTeam ? [{ key: 'team-work-page', label: text.teamWorkPage.item }] : []),
    ...(canSetPageState ? [{ key: 'page-state', label: text.workBand.manualPageState }] : []),
    ...(subpageCount ? [{ key: 'subpages', label: text.pageBar.subpagesItem(subpageCount) }] : []),
    { key: 'questions', label: text.metadata.questionsItem },
    ...(!readOnly ? [{ key: 'agents', label: text.agentStatus }] : []),
    // A page that cannot hold a file and holds none has nothing to open; a writer keeps the entry,
    // which is where files are added.
    ...(files > 0 || canFiles
      ? [{ key: 'files', label: `${text.files} (${files})`, disabled: !canFiles }]
      : []),
    ...(showSource ? [{ key: 'source', label: text.source }] : []),
    ...(onConvert ? [{ key: 'convert', label: text.convertStructured }] : []),
    ...(onRevert ? [{ key: 'revert', label: text.revertStructured }] : []),
    ...(onRemovedBlocks ? [{ key: 'removed-blocks', label: text.removedBlocks }] : []),
    ...(!readOnly ? [{ key: 'export', label: text.export, disabled: !canExport }] : []),
    { key: 'manage', label: text.managePage, disabled: !canManage, separated: true },
    ...(canArchive ? [{ key: 'archive', label: text.pageList.archiveItem, separated: true }] : []),
    ...themes,
    { key: 'about', label: text.aboutPage },
  ];
  const groups: { heading: string; items: BrowserMenuItem[] }[] = [
    {
      heading: text.moreGroups.share,
      items: [
        {
          key: 'share',
          label: text.shareItem,
          detail: access,
          leadingIcon: <Share2 />,
          disabled: !canManage,
        },
      ],
    },
    {
      heading: text.moreGroups.organize,
      items: [
        ...(canRename
          ? [{ key: 'rename', label: text.rename.item, leadingIcon: <PencilLine /> }]
          : []),
        ...(canProjects
          ? [{ key: 'projects', label: text.projectsItem, leadingIcon: <Folder /> }]
          : []),
        ...(pinItem
          ? [
              {
                ...pinItem,
                leadingIcon: <Pin />,
              },
            ]
          : []),
        ...(canMove
          ? [{ key: 'put-under', label: text.workBand.putUnder, leadingIcon: <CornerDownRight /> }]
          : []),
        ...(canAddSubpage
          ? [
              {
                key: 'add-subpage',
                label: text.workBand.addSubpage,
                leadingIcon: <CornerDownRight />,
              },
            ]
          : []),
        ...(canSetTeam
          ? [{ key: 'team-work-page', label: text.teamWorkPage.item, leadingIcon: <UserRound /> }]
          : []),
        ...(canSetPageState
          ? [
              {
                key: 'page-state',
                label: text.workBand.manualPageState,
                leadingIcon: <CircleDot />,
              },
            ]
          : []),
        ...(parentTitle
          ? [
              {
                key: 'open-parent',
                label: text.pageHierarchy.back(parentTitle),
                leadingIcon: <CornerDownRight />,
              },
            ]
          : []),
        ...(subpageCount
          ? [
              {
                key: 'subpages',
                label: text.pageBar.subpagesItem(subpageCount),
                leadingIcon: <ListTree />,
              },
            ]
          : []),
        ...waiting,
        { key: 'questions', label: text.metadata.questionsItem, leadingIcon: <CircleHelp /> },
      ],
    },
    { heading: text.templates.title, items: templateItems },
    {
      heading: text.moreGroups.content,
      items: [
        ...(files > 0 || canFiles
          ? [
              {
                key: 'files',
                label: text.files,
                meta: String(files),
                leadingIcon: <Paperclip />,
                disabled: !canFiles,
              },
            ]
          : []),
        ...(showSource ? [{ key: 'source', label: text.source, leadingIcon: <Code2 /> }] : []),
        ...(onConvert
          ? [{ key: 'convert', label: text.convertStructured, leadingIcon: <Code2 /> }]
          : []),
        ...(onRevert
          ? [{ key: 'revert', label: text.revertStructured, leadingIcon: <Code2 /> }]
          : []),
        ...(onRemovedBlocks
          ? [{ key: 'removed-blocks', label: text.removedBlocks, leadingIcon: <Trash2 /> }]
          : []),
        ...(!readOnly
          ? [{ key: 'export', label: text.export, leadingIcon: <Download />, disabled: !canExport }]
          : []),
      ],
    },
    {
      heading: text.moreGroups.page,
      items: [
        ...(!readOnly ? [{ key: 'agents', label: text.agentStatus, leadingIcon: <Bot /> }] : []),
        { key: 'manage', label: text.managePage, leadingIcon: <Settings />, disabled: !canManage },
        ...(canArchive
          ? [
              {
                key: 'archive',
                label: text.pageList.archiveItem,
                leadingIcon: <Archive />,
                separated: true,
              },
            ]
          : []),
        { key: 'about', label: text.aboutPage, leadingIcon: <Info /> },
      ],
    },
  ]
    .map((group) => ({ ...group, items: group.items.filter(offered) }))
    .filter((group) => group.items.length > 0);
  const groupedItems = groups.flatMap((group, groupIndex) =>
    group.items.map((item, index) =>
      index === 0 ? { ...item, heading: group.heading, separated: groupIndex > 0 } : item,
    ),
  );
  const menuItems = sharedBar ? groupedItems : legacyItems.filter(offered);
  const commentsLabel = tools && text.commentsLabel(tools.comments, tools.unseen);
  const shortcuts: BrowserMenuItem[] = tools
    ? [
        {
          key: 'comments',
          label: sharedBar ? text.comments : commentsLabel!,
          meta: sharedBar && tools.comments !== undefined ? String(tools.comments) : undefined,
          leadingIcon: <MessagesSquare />,
          detail: tools.unseen ? text.threadUnseen : undefined,
        },
        ...(tools.tidyOpen
          ? [
              {
                key: 'tidy',
                label: text.tidy.tab,
                leadingIcon: <ListChecks />,
                meta: tools.todos === undefined ? undefined : String(tools.todos),
              },
            ]
          : []),
        ...(tools.select
          ? [
              {
                key: 'select',
                label: text.selectionMode,
                role: 'menuitemcheckbox' as const,
                checked: remoteAvailable ? undefined : tools.selecting,
                leadingIcon: <MousePointer2 />,
              },
            ]
          : []),
        {
          key: 'resources',
          label: text.resources.tab,
          leadingIcon: <Library />,
          meta: tools.resources === undefined ? undefined : String(tools.resources),
        },
      ]
    : [];
  const more = {
    items: topic
      ? [...shortcuts, ...topicItems, ...themes]
      : tools
        ? [...shortcuts, ...menuItems.filter((item) => item.key !== 'share')]
        : menuItems,
    onSelect: (key: string) => {
      if (key === 'comments') tools?.commentsOpen();
      else if (key === 'tidy') tools?.tidyOpen?.();
      else if (key === 'select') tools?.select?.();
      else if (key === 'resources') tools?.resourcesOpen();
      else if (key === 'needs-you') setAttentionOpen(true);
      else if (key === 'share') onSelect('manage');
      else if (key === 'convert') onConvert?.();
      else if (key === 'revert') onRevert?.();
      else if (key === 'removed-blocks') onRemovedBlocks?.();
      else if (key === 'projects') onSelect('projects');
      else if (key === 'pin') onSelect('pin');
      else if (
        key === 'questions' ||
        key === 'archive' ||
        key === 'put-under' ||
        key === 'add-subpage' ||
        key === 'team-work-page' ||
        key === 'page-state' ||
        key === 'rename' ||
        key === 'open-parent' ||
        key === 'open-page' ||
        key === 'subpages' ||
        key === 'agents' ||
        key === 'manage' ||
        key === 'about' ||
        key === 'files' ||
        key === 'source' ||
        key === 'export' ||
        key === 'template-save' ||
        key === 'template-settings' ||
        key === 'template-remove'
      )
        onSelect(key);
      else setThemeChoice(key as ThemeChoice);
    },
  };
  const menu = (
    <>
      {remoteAvailable ? (
        <RemoteMoreMenu remoteAfter={tools ? 'resources' : topic ? undefined : 'share'} {...more} />
      ) : (
        <BrowserMenu
          label={text.more}
          icon={
            <>
              <Ellipsis aria-hidden="true" />
              {/* The phone's rail bar names each tool under its icon; the button's name says it. */}
              <span className="tmt-side-rail-label" aria-hidden="true">
                {text.more}
              </span>
            </>
          }
          popupLayout={sharedBar && !topic ? 'grouped' : undefined}
          {...more}
        />
      )}
      {commentsLabel && (
        <span role="status" className="page-comments-status" aria-label={commentsLabel}>
          <span className="tmt-ui-visually-hidden">{commentsLabel}</span>
          {tools?.unseen && !count && <span className="page-needs-dot" aria-hidden="true" />}
        </span>
      )}
      {count > 0 && (
        <span role="status" aria-label={text.needsYouLabel(count)} className="page-needs-dot" />
      )}
      {attention && !topic && (
        <NeedsYouMenu {...attention} open={attentionOpen} onOpenChange={setAttentionOpen} />
      )}
    </>
  );
  return (
    <nav
      className="page-header-actions"
      aria-label={text.pageHeaderActions}
      onFocusCapture={(event) => {
        focusedMore.current = event.target.matches('button[aria-haspopup="menu"]');
      }}
      onBlurCapture={() => {
        focusedMore.current = false;
      }}
    >
      {tools && <TabPin />}
      {tools && !topic && !elsewhere && canManage && canShare && (
        <button
          type="button"
          className="page-share"
          onClick={(event) => {
            if (event.isTrusted) onSelect('manage');
          }}
          aria-label="Share"
          aria-description={access}
          title={access}
        >
          <Share2 aria-hidden="true" />
          <span>Share</span>
        </button>
      )}
      {menuSlot ? (
        <>
          <span className="page-more-reserve" aria-hidden />
          {createPortal(menu, menuSlot)}
        </>
      ) : (
        menu
      )}
    </nav>
  );
}
