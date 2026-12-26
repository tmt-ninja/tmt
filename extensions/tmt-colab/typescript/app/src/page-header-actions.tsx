import { RemoteMoreMenu, useRemoteHeaderSource } from './remote-header.js';
import { Ellipsis } from 'lucide-react';
import { useContext, useState, useSyncExternalStore } from 'react';
import { PageMenu as BrowserMenu } from './page-menu.js';
import type { BrowserMenuItem } from '@tmt/browser-ui/react';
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

/** Where the More trigger is (the last visible button of the page's More menu on the side rail,
 * outside any open menu), for a menu opened from one of its items that belongs beside it. */
export function moreButtonRect(): DOMRect | undefined {
  const rects = [...document.querySelectorAll('.page-header-actions button')]
    .filter((button) => !button.closest('dialog, [role="menu"]'))
    .map((button) => button.getBoundingClientRect())
    .filter((rect) => rect.width > 0);
  return rects[rects.length - 1];
}

/** The page's More menu: the side rail's last control, after the page tools. */
export function PageHeaderActions({
  topic = false,
  attention,
  files,
  canExport,
  canManage,
  elsewhere = false,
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
  attention?: PageAttention;
  files: number;
  canExport: boolean;
  canManage: boolean;
  /** A browser on another machine (#8762): what only the machine's own browser does is left out. */
  elsewhere?: boolean;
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
  const count = attention && !topic ? pendingNeedsYouCount(attention.ready, attention.items) : 0;
  const waiting = count
    ? [{ key: 'needs-you', label: text.needsYouLabel(count), leadingIcon: <CircleHelp /> }]
    : [];
  const pinItem = pinMenuItem(pin, canProjects, readOnly);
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
    !elsewhere || !['share', 'manage', 'agents'].includes(item.key);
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
        ...(pinItem ? [{ ...pinItem, leadingIcon: <Pin /> }] : []),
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
  const more = {
    items: topic
      ? [...topicItems, ...themes]
      : sharedBar
        ? groupedItems
        : legacyItems.filter(offered),
    onSelect: (key: string) => {
      if (key === 'needs-you') setAttentionOpen(true);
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
  return (
    <nav className="page-header-actions" aria-label={text.pageHeaderActions}>
      {remoteAvailable ? (
        <RemoteMoreMenu remoteAfter={topic ? undefined : 'share'} {...more} />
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
      {count > 0 && (
        <span role="status" aria-label={text.needsYouLabel(count)} className="page-needs-dot" />
      )}
      {attention && !topic && (
        <NeedsYouMenu {...attention} open={attentionOpen} onOpenChange={setAttentionOpen} />
      )}
    </nav>
  );
}
