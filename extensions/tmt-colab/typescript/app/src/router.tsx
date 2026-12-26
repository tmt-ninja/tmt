import { aloneSnapshot } from './topic-alone.js';
import { addressedTopics } from './topic-address.js';
import { TopicPlace } from './topic-place.js';
import { blockNode, laterTop } from './later-blocks.js';
import { useNeedsYouVersions } from './use-needs-you-versions.js';
import { createPortal } from 'react-dom';
import { previewTransport } from './local-pages.js';
import { PageMenu as BrowserMenu } from './page-menu.js';
import { useEditLockLayer } from './edit-lock-layer.js';
import { ShellNotices } from './shell-notices.js';
import { ShellPage } from './shell-page.js';
import { PageStateMenu, PageWorkBand, showsComputedStatus } from './work-band-live.js';
import {
  htmlOutlineSections,
  liveSections,
  outlineSectionCounts,
  pageTodoGroups,
  sectionCountLabels,
  pageTodoCount,
  sectionTotals,
} from './section-view.js';
import { isTopic } from './topics.js';
import { MobileWorkTitle, renameOnOpen } from './work-band.js';
import { useMedia } from './use-media.js';
import { Sheet, SheetContent, SheetTitle, UiTheme } from '@tmt/browser-ui/ui';
import { PageStatusDetails } from './page-status-details.js';
import { PageBarSummary, pageStatusIdentity } from './page-bar-summary.js';
import { PageOutline, type OutlineAgent } from './page-outline.js';
import { AskTodoContext, askTodoProgress } from './ask-todo-line.js';
import { usePageWorkflow } from './use-page-workflow.js';
import { AddSubpageDialog } from './work-add-dialog.js';
import { pageLocation, parentRefusal } from './work-tree.js';
import { PageOperationDialog } from './page-operation-dialog.js';
import {
  StructuredConversionDialog,
  StructuredRevertDialog,
} from './structured-conversion-dialog.js';
import { pageDesignSystems, withoutDesignSystems } from './design-system-pages.js';
import { mentionPages } from './mention-pages.js';
import { usePageAttachmentDownload } from './page-attachment-download.js';
import { RelatedPages, usePageHierarchy } from './page-hierarchy.js';
import { nearestWorkPage, type WorkPageRef } from './team-work-model.js';
import { useWorkChat } from './work-chat.js';
import { subpages } from './work.js';
import type { CommentView } from './thread-records.js';
import { useLinkedPages } from './work-stages.js';
import { documentLinks, relatedPages } from './related-pages.js';
import { OutsideLinkContext, usePageLinks } from './page-link-bar.js';
import { usePageLayers } from './page-layers.js';
import { blockDraftClipboardText, restorable, type BlockDraftStore } from './block-drafts.js';
import { blockTree } from './block-projection.js';
import type { BlockRecord } from './block-model.js';
import {
  blockLabel,
  ReplyBlockReferenceContext,
  useReplyBlockSource,
  ReplyPageReferenceContext,
  useCrossPageTopics,
} from './reply-block-references.js';
import { pageSendFailures, ThreadSendFailureProvider } from './comment-send-failures.js';
import { AgentActivityProvider } from './components/agent-activity.js';
import { RemoteAttention, RemotePresenceProvider } from './remote-header.js';
import { PagePinNotice, PageProjects, type PageProjectState } from './page-projects.js';
import { PageMetaPicker } from './page-meta-picker.js';
import type { PagePinRequest, PagePinState } from './pins.js';
import { OwnPublicationTimeout } from './own-publication.js';
import { designBase, entryMount, entryOpenTarget, inShell, publicEntry } from './entry.js';
import {
  BrowserAction,
  BrowserCommand,
  BrowserIconAction,
  BrowserNotice,
  BrowserNotifications,
  BrowserShellNotice,
  BusyMark,
  HostedShell,
} from '@tmt/browser-ui/react';
import { browserUiClasses as ui } from '@tmt/browser-ui/static';
import { registeredDoors } from '@tmt/remote-client/registered-doors';
import {
  type ListedPage,
  listedPage,
  listedPages,
  pageHandle,
  pageSelector,
  shortLocation,
  shortLocationPrefix,
  workNumber,
} from './short-links.js';
import {
  hintFragment,
  hintSearch,
  ownerPageHint,
  ownerReadingHref,
  openSearch,
  pageSearch,
  splitPageHint,
  type PageHint,
} from './reading-link.js';
import {
  Archive,
  ArrowLeft,
  ArrowUpRight,
  ChevronLeft,
  ChevronRight,
  CircleHelp,
  CopyPlus,
  Ellipsis,
  Library,
  ListChecks,
  MessageCircle,
  MessagesSquare,
  MousePointer2,
  X,
} from 'lucide-react';
import { moreButtonRect, PageHeaderActions, type PageHeaderAction } from './page-header-actions.js';
import { AppHeader } from './app-header.js';
import { SharedTopBar } from './shared-top-bar.js';
import { ColabHeader } from './colab-header.js';
import { keepTabs, tabSearch } from './document-search.js';
import {
  DocumentStrip,
  DocumentTabsContext,
  useDocumentTabs,
  useOpenPageTitle,
} from './document-tabs.js';
import { PageAttribution } from './page-attribution.js';
import { PageLayoutSection } from './page-layout-section.js';
import { ErrorDetails, NoticeCard, RecoveryBody } from './notice-card.js';
import { openFailure } from './open-failure.js';
import { mountUrl } from './bootstrap.js';
import { FIRST_MOUNT_PROBE_DELAY_MS, nextMountProbeDelay } from './readmit.js';
import { classify, passes } from './connection-state.js';
import { addVisibilityListener, pageHidden, removeVisibilityListener } from './page-visibility.js';
import {
  createContext,
  lazy,
  Suspense,
  useCallback,
  useContext,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type ComponentProps,
  type ReactNode,
  type Ref,
} from 'react';
import {
  createHashHistory,
  createBrowserHistory,
  createRootRouteWithContext,
  createRoute,
  createRouter,
  lazyRouteComponent,
  Link,
  redirect,
  Outlet,
  useParams,
  useRouterState,
  useRouter,
  useElementScrollRestoration,
} from '@tanstack/react-router';
import type { PageView, PageSnapshot, PageTransport, SpaceHome } from './transport.js';
import type { PageRouting } from './page-routing.js';
import {
  EmbeddedPageContext,
  ShownReleaseContext,
  type EmbeddedPageProps,
  type ShippedPage,
} from './embedded-page.js';
import { AnnotationInput } from './annotation-input.js';
import {
  onRememberedPages,
  rememberedPages,
  rememberPages,
  SwitcherSourceStore,
} from './quick-switcher-source.js';
import { noteOpened } from './recently-opened.js';
import { QuickSwitcherHost, QuickSwitcherModalPresence } from './quick-switcher-dialog.js';
import {
  isListPath,
  keepListSearch,
  storedListSearch,
  WORK_HOME_PATH,
  WORK_LIST_PATH,
} from './list-history.js';
import { ColabShell, ShellHostSlot } from './colab-shell.js';
import {
  embeddedPageEnvironment,
  PageEnvironmentProvider,
  usePageEnvironment,
} from './page-environment.js';
import './copy-command.css';
import { TemplatesPage } from './templates-page.js';
import './template-settings.css';
import './colab-settings.css';
import { TemplateDialogs, type TemplateDialogKind } from './template-dialogs.js';
import { Toast, useToast } from './template-toast.js';
import { useQuickSwitcher } from './quick-switcher-context.js';
import { SaveRefused } from './save.js';
import { shareView } from './share-view.js';
import {
  focusNeedsYouTarget,
  pendingNeedsYou,
  workQuestionAttention,
  type NeedsYouCandidate,
} from './needs-you.js';
import { needsYouTarget, readNeedsYouAcknowledgements } from './needs-you-acknowledgement.js';
import { REPLY_REVEAL_WAIT_MS, useReplyNotifications } from './use-reply-notifications.js';
import { ReplyNotificationObserver } from './reply-notifications.js';
import {
  ReplyNotificationContext,
  threadNotificationDestination,
  type ReplyReveal,
} from './reply-notification-context.js';
import type { ResourceOccurrence } from './page-resources.js';
import { ResourcesPanel, usePageResources } from './resources-panel.js';
import { AnchorGoneContext, ThreadPanel, ThreadWindow } from './thread-panel.js';
import { ResolveAllThreads } from './resolve-all-threads.js';
import { isOpenThread, isStatusThread, openThreadCount } from './thread-status-view.js';
import { cardOrder, listedThreads, threadKey, type ThreadFilter } from './comments-listing.js';
import { useThreadFilter } from './use-thread-filter.js';
import { anchorQuote, type QuoteSelector, type ThreadAnchor } from './thread-records.js';
import { Home, validateHomeSearch } from './home.js';
import { WorkHome } from './work-home.js';
import { WorkFrame, WorkSurface } from './work-frame.js';
import { validateWorkSearch } from './work-home-model.js';
import { HomeReadFailure, isOrdinaryListReadFailure } from './home-load-error.js';
import { ColdPageList } from './home-cold.js';
import { PageListError } from '@tmt/browser-ui/data-table';
import '@tmt/browser-ui/ui.css';
import { getTheme, subscribeTheme } from './theme.js';
import './about-drawer.css';
import { mountRenderer, MAX_RENDER_SOURCE_BYTES } from './renderer.js';
import { framedLayout } from './page-layout.js';
import { SheetMarkers } from './sheet-markers.js';
import type { RenderState } from './renderer.js';
import { localTime } from './expiry.js';
import { FAILED_MARK, text } from './strings.js';
import { SharedNotice, useShared } from './shared-notice.js';
import {
  htmlOutlineStripFits,
  pinnedOutlineFits,
  type StructuredAnnotation,
} from './frame-geometry.js';
import type { ConnectionState, EndedAction } from './connection-model.js';
import { useConnection } from './use-connection.js';
import { RetentionHint } from './retention-hint.js';
import { terminalFailure } from './terminal-failure.js';
import { buildWatch, usePageStoreStopped, useSharing } from './app-build.js';
import { SessionEvictedError } from './ask-remote.js';
import { SessionLimitError } from './session-limit-error.js';
import { SessionLimitBody } from './session-limit.js';
import { ExportPanel } from './export-panel.js';
import { BrowserDrawer } from '@tmt/browser-ui/react';
import {
  BrowserSidePanel,
  BrowserSideRail,
  type BrowserSideRailItem,
} from '@tmt/browser-ui/side-rail';
import { AgentStatusPanel } from './agent-status-panel.js';
import { AgentPresentation, AgentsOffered, useAgentPresentation } from './agent-directory.js';
import { ChatPanel } from './chat-panel.js';
import { accessEnd, pairingEnded } from './access-end.js';
import { useAccessEnd } from './use-access-end.js';
import { useTerminalSends } from './terminal-send-card.js';
import { AttachmentDropPanel, AttachmentDropRegion } from './attachment-drop.js';
import { FilesSurface } from './files-panel.js';
import type { PageFiles } from './use-block-editing.js';
import './question-registry-view.css';
import './metadata-dialogs.css';
import {
  ManagePage,
  QuestionsDialog,
  NewPageDialog,
  TeamWorkDialog,
  loadDialogs,
  useIdleDialogs,
} from './late-dialogs.js';
import { verifiedQuestionStates } from './question-registry.js';
import { CreatorDefaultProvider } from './creator-default.js';
import type { QuickChatSend } from './annotation-input.js';
import {
  CHAT_DRAFT,
  SavedDrafts,
  arrivedCopies,
  listedDrafts,
  unconfirmedDrafts,
} from './saved-drafts.js';
import {
  PendingMessageContext,
  pendingMessageStore,
  persistable,
  sendCopies,
} from './draft-store.js';
import type { ComposerRecovery } from './components/message-composer-edit.js';
import { isChatThread, threadNumbers } from './thread-records.js';
import { PageSizeSection, usePageSize } from './page-size.js';
import { SourceDraft } from './use-page-editor.js';
import { PageSource } from './page-source.js';
import { useOwnerActivity } from './owner-activity.js';
import { PageAgentSend, TidyTodos } from './tidy-panel.js';
import {
  rememberWindowPanel,
  usePagePanels,
  windowPanel,
  type WindowPanel,
} from './use-page-panels.js';
import { usePanelPush } from './panel-push.js';
import {
  blockQuoteOf,
  markQuote,
  selectedWords,
  SelectionAnnotation,
} from './selection-annotation.js';
import { codeReloaded, loadBlocks, reloadForCode } from './blocks-code.js';
import { CodeUnavailableError } from './code-unavailable.js';
import { mountAnswers } from './mount-probe.js';
import { StillBlocks } from './still-blocks.js';
import { useTicketLinks, type TicketTarget } from './use-ticket-links.js';
import { TicketDrawer } from './ticket-drawer.js';
import { mayContainWorkNumber } from './ticket-links.js';
import './panel-layout.css';
import { useAnnotations } from './use-annotations.js';
import { useTaskCheckbox } from './use-task-checkbox.js';
import { usePageRenderer, useMockupMount, useBlockSources } from './use-page-renderer.js';

/** The control belongs to trusted chrome; only mode is projected into author content. */
/** What each page tool looks like, on the page's rail and on the one that holds its place. */
const pageTools = {
  chat: { shortLabel: text.chat, icon: <MessageCircle /> },
  comments: { shortLabel: text.comments, icon: <MessagesSquare /> },
  select: { shortLabel: text.selectionModeShort, icon: <MousePointer2 /> },
  tidy: { shortLabel: text.tidyChecklists, icon: <ListChecks /> },
  resources: { shortLabel: text.resources.tab, icon: <Library /> },
};
type PageTool = keyof typeof pageTools;
/** The tools of the page last on screen. The opening frame draws the same ones (#8815). */
const LastPageTools = createContext<{ current: readonly PageTool[] }>({
  current: ['chat', 'comments', 'resources'],
});

/** The page's tools in the shell's side rail (#7026): Chat, Comments, Selection and Tidy to-dos, in
 * that order, top to bottom on a wide window and left to right in a phone's bottom bar. */
function PageFloatingActions({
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
  selectQueued,
  usable,
  scope,
  end,
}: {
  /** The side panel the Chat and Comments buttons open. */
  panelId: string;
  /** The page's More menu, after the tools. */
  end?: ReactNode;
  /** A hosted page's own box, which makes room for the rail (#7064). */
  scope?(): HTMLElement | null;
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
}) {
  // Chat and Comments each open in one action, and opening either leaves Selection mode (#6725).
  // A selection's thread window opens in Comments (#7026), so both stay on the rail throughout.
  const items: (BrowserSideRailItem & { id: PageTool })[] = [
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
      label: `${text.comments}${comments === undefined ? '' : ` (${comments})`}${unseen ? ` · ${text.threadUnseen}` : ''}`,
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
  const last = useContext(LastPageTools);
  useLayoutEffect(() => {
    last.current = items.map((item) => item.id);
  });
  return (
    <BrowserSideRail
      label={text.pageTools}
      items={items}
      end={end}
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

/** The same empty list at every drawing: a new one would draw each message of a Chat again. */
const NONE: readonly never[] = [];
const managementChanged = 'Management changed. Reopen the page to load its latest state.';

/** A terminal refusal as a sentence; its raw code stays as a small reference. */
function TerminalFailure({
  error,
  accessEnded = false,
  reference: showReference = true,
}: {
  error: Error;
  accessEnded?: boolean;
  reference?: boolean;
}) {
  if (error.message === managementChanged) return <p>{managementChanged}</p>;
  const { sentence, reference, referenceLabel } = terminalFailure(error);
  return (
    <>
      <p>{accessEnded ? text.failureAccessRefused : sentence}</p>
      {showReference && reference && (
        <p>
          <small className="failure-reference">
            {text.failureCodeLabel}{' '}
            <code
              className="tmt-ui-code"
              data-failure-reference
              title={reference}
              data-own-publication={
                error instanceof OwnPublicationTimeout && error.diagnostic
                  ? JSON.stringify(error.diagnostic)
                  : undefined
              }
            >
              {referenceLabel}
            </code>
          </small>
        </p>
      )}
    </>
  );
}

/** Open this pairing's kept text only for a trusted Copy action. */
function EndedDraftCopy({ store, page, blocks, mode }: EndedDraftSource) {
  const [feedback, setFeedback] = useState('');
  const scope = useRef<AbortController>(null);
  useLayoutEffect(() => {
    const controller = new AbortController();
    scope.current = controller;
    setFeedback('');
    return () => controller.abort();
  }, [store, page, mode]);

  return (
    <>
      {mode === 'legacy' && <p>{text.blockDraftsBeforePairing}</p>}
      <BrowserAction
        type="button"
        variant="secondary"
        presentation="compact"
        label={mode === 'device' ? text.copyDeviceBlockDrafts : text.copyBlockDrafts}
        onActivate={async (event) => {
          if (!event.nativeEvent.isTrusted || !scope.current) return;
          const { signal } = scope.current;
          const read = async () => {
            const drafts = restorable(page, await store.load(page));
            signal.throwIfAborted();
            if (!drafts.length) throw new Error('No kept block drafts');
            return blockDraftClipboardText(drafts, blocks ?? {});
          };
          try {
            if (typeof ClipboardItem === 'function' && navigator.clipboard.write) {
              // Start the clipboard write in the click. Some browsers require user activation
              // even though reading and opening the sealed record is asynchronous.
              const plain = read().then((value) => new Blob([value], { type: 'text/plain' }));
              void plain.catch(() => {}); // The clipboard may refuse before consuming the data.
              await navigator.clipboard.write([new ClipboardItem({ 'text/plain': plain })]);
            } else {
              await navigator.clipboard.writeText(await read());
            }
            if (!signal.aborted) setFeedback(text.blockDraftsCopied);
          } catch {
            if (!signal.aborted) setFeedback(text.blockDraftsCopyFailed);
          }
        }}
      />
      <span role="status">{feedback}</span>
    </>
  );
}

interface EndedDraftSource {
  store: BlockDraftStore;
  page: string;
  blocks: PageView['blocks'];
  mode: 'device' | 'legacy';
}

/** The ended message shared by the page card and the drawer row. The row leaves out the code. */
function EndedBody({
  error,
  action,
  compact,
  kept,
  ownerKept,
  draftCopy,
}: {
  error: Error;
  action: EndedAction;
  compact?: boolean;
  /** A page of blocks: what was typed while it reconnected stays on this device (#6795). */
  kept?: boolean;
  ownerKept?: boolean;
  draftCopy?: EndedDraftSource;
}) {
  if (error instanceof SessionEvictedError)
    return <SessionLimitBody limit={error.limit} settingsUrl={error.settingsUrl} />;
  if (error instanceof SessionLimitError)
    return <SessionLimitBody refused limit={error.limit} settingsUrl={error.settingsUrl} />;
  return (
    <>
      <TerminalFailure error={error} reference={!compact} />
      {ownerKept && <p>{text.blockDraftsKeptForOwner}</p>}
      {kept && !ownerKept && <p>{text.blockDraftsKept}</p>}
      {action === 'pair' && (
        <>
          {draftCopy && <EndedDraftCopy {...draftCopy} />}
          <p>{text.pairAgain}</p>
          <BrowserCommand text={text.pairCommand} />
        </>
      )}
    </>
  );
}

/** All that is left once this browser may not open the space any more: why, and what helps. */
function AccessEndedNotice({
  error,
  ownerKept,
  draftCopy,
}: {
  error: Error;
  ownerKept?: boolean;
  draftCopy?: EndedDraftSource;
}) {
  return (
    <NoticeCard
      view
      state="blocked"
      eyebrow={text.product}
      title={text.accessEnded}
      actions={
        <BrowserAction
          type="button"
          variant="text"
          label={text.reload}
          onActivate={() => location.reload()}
        />
      }
    >
      <EndedBody error={error} action="pair" compact ownerKept={ownerKept} draftCopy={draftCopy} />
    </NoticeCard>
  );
}

/** A quote short enough to name in one line: whitespace collapsed, at most 40 characters. */
function quoteExcerpt(quote: string) {
  const characters = [...quote.replace(/\s+/g, ' ').trim()];
  return characters.length > 40 ? `${characters.slice(0, 39).join('')}…` : characters.join('');
}

function EndedLink({ action, primary = false }: { action: EndedAction; primary?: boolean }) {
  return (
    <>
      {action === 'reload' && (
        <BrowserAction
          type="button"
          variant={primary ? 'primary' : 'text'}
          label={text.reload}
          onActivate={() => location.reload()}
        />
      )}
      <Link className={ui.action} data-variant="text" to="/">
        {text.retry}
      </Link>
    </>
  );
}

/** The ended notice takes its height from the scroller under it. A thread scrolled to a place stays
 * at that place on the screen; one at its top moves down, so its header is never scrolled away. */
function keepReadingPlace(notice: HTMLElement | null) {
  const region = notice?.nextElementSibling;
  if (notice && region && region.scrollTop > 0) region.scrollTop += notice.offsetHeight;
}

/** The page owner projects C1 once; composers do not classify transport errors. */
export type ComposerConnectionPresentation = {
  phase: 'reconnecting' | 'ended';
  body: ReactNode;
};
function composerConnection(state: ConnectionState): ComposerConnectionPresentation | undefined {
  if (state.phase === 'connected') return undefined;
  return {
    phase: state.phase,
    body:
      state.phase === 'reconnecting' ? (
        text.reconnecting
      ) : (
        <>
          <EndedBody error={state.error} action={state.action} compact />
          <EndedLink action={state.action} />
        </>
      ),
  };
}

type KnownPages = readonly ListedPage[];
/** The live page a work number names, in any letter case. */
const numberedPage = (pages: KnownPages, selector: string) =>
  workNumber(selector) && listedPage(pages, selector);
type AppContext = {
  transport: PageTransport;
  space?: string;
  // The short-URL history resolves a prefix against the catalog the loaders last saw.
  rememberPages?: (pages: KnownPages) => void;
  // An opened page tells its own number: a page made after the last catalog read is not in it.
  rememberPage?: (page: PageSnapshot) => void;
  /** The live page a work number names in that catalog. */
  numberedPage?: (selector: string) => string | undefined;
  // The displayed catalog only while this router's list owns an open Manage page dialog.
  managedList: { current?: SpaceHome & { readAt: number } };
};
const pageOpenFailureTitle = (failure: { kind: 'retry' | 'large' }) =>
  failure.kind === 'retry' ? text.openFailed : text.openTooLarge;
/** The view that was tried again by itself last. One that fails again waits longer each time. */
let recovered: { pathname: string; delay: number; at: number } | undefined;
const RECOVERY_SETTLED_MS = 60_000;
// Keep the failure card in place during the outage. Once the same mount responds, the
// normal router loader still owns page/list verification and the resulting route. Every failure
// that passes is waited out, whichever step of the open it stopped (#8174).
function useMountRecovery(error: unknown, pathname: string, retry: () => void) {
  const code = error instanceof CodeUnavailableError;
  const eligible = code ? !codeReloaded() : passes(error);
  const cancel = useRef<(() => void) | undefined>(undefined);
  const [trying, setTrying] = useState(false);

  useEffect(() => {
    if (!eligible) {
      setTrying(false);
      return;
    }
    const again = code ? reloadForCode : retry;
    let mount: URL;
    try {
      mount = mountUrl();
    } catch {
      setTrying(false);
      return;
    }

    let stopped = false;
    let delay =
      recovered?.pathname === pathname && Date.now() - recovered.at < RECOVERY_SETTLED_MS
        ? nextMountProbeDelay(recovered.delay)
        : FIRST_MOUNT_PROBE_DELAY_MS;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let probe: AbortController | undefined;
    const schedule = () => {
      if (stopped || pageHidden() || probe || timer !== undefined) return;
      timer = setTimeout(() => {
        timer = undefined;
        if (!stopped && !pageHidden()) void check();
      }, delay);
    };
    const check = async () => {
      const attempt = new AbortController();
      probe = attempt;
      const reachable = await mountAnswers(mount, attempt.signal);
      probe = undefined;
      if (stopped || pageHidden()) return;
      if (!attempt.signal.aborted && reachable) {
        stop();
        recovered = { pathname, delay, at: Date.now() };
        again();
        return;
      }
      if (!attempt.signal.aborted) delay = nextMountProbeDelay(delay);
      schedule();
    };
    function stop() {
      stopped = true;
      clearTimeout(timer);
      probe?.abort();
      removeVisibilityListener(visibility);
    }
    function visibility() {
      const visible = !pageHidden();
      setTrying(visible);
      if (visible) schedule();
      else {
        clearTimeout(timer);
        timer = undefined;
        probe?.abort();
      }
    }
    cancel.current = stop;
    addVisibilityListener(visibility);
    visibility();
    return stop;
  }, [eligible, code, error, pathname, retry]);

  return {
    trying: eligible && trying,
    retry() {
      cancel.current?.();
      setTrying(false);
      if (code) reloadForCode();
      else retry();
    },
  };
}

function MountRecoveryStatus() {
  return <span className="mount-recovery-status">{text.mountRetrying}</span>;
}

/**
 * A page that could not open. A failure that reopening may cure is plain copy with a Retry that
 * runs the page's loader again (the router then shows the same opening frame as a first open), and
 * the raw token moves to a small reference; only a refusal keeps the red card (see `openFailure`).
 * Return to space is always there.
 */
function PageOpenFailure({
  failure,
  onRetry,
  trying,
}: {
  failure: Exclude<ReturnType<typeof openFailure>, { kind: 'refused' }>;
  onRetry: () => void;
  trying: boolean;
}) {
  const retry = failure.kind === 'retry';
  return (
    <NoticeCard
      view
      state="inactive"
      stateLabel={text.openFailedLabel}
      eyebrow={text.product}
      title={pageOpenFailureTitle(failure)}
      testId="page-open-failure"
      actions={
        <>
          {retry && (
            <BrowserAction
              type="button"
              variant="primary"
              label={text.openRetry}
              onActivate={onRetry}
            />
          )}
          <Link className={ui.action} data-variant="text" to="/">
            {text.retry}
          </Link>
          {trying && <MountRecoveryStatus />}
        </>
      }
    >
      <RecoveryBody
        trying={trying}
        fallback={
          retry ? (
            text.openFailedBody
          ) : (
            <>
              {text.openTooLargeBefore}
              <code className="tmt-ui-code">{text.openTooLargeCommand}</code>
              {text.openTooLargeAfter}
            </>
          )
        }
      />
      <p>
        <small className="failure-reference">
          {text.failureCodeLabel}{' '}
          <code className="tmt-ui-code" data-failure-reference>
            {retry ? failure.reference : text.openTooLargeLabel}
          </code>
        </small>
      </p>
    </NoticeCard>
  );
}
/** A page that cannot open keeps the window's other tabs in reach (#8723). Nothing has read the list
 * yet when the window opens on such a page, so their titles are read here. */
function useFailedPageTabs(pageId: string | undefined) {
  const { transport, space } = useRouter().options.context as AppContext;
  const location = useRouterState({ select: (state) => state.location });
  const listed = useSyncExternalStore(onRememberedPages, () => rememberedPages(transport, space));
  const documents = useDocumentTabs(pageId, location.pathname, location.search, listed);
  const unread = listed === undefined && (documents?.tabs.length ?? 0) > 0;
  useEffect(() => {
    if (unread)
      transport.spaceHome?.().then(
        (home) => rememberPages(transport, space, home.pages),
        () => undefined,
      );
  }, [unread, transport, space]);
  return documents;
}
/** The page search of a window that shows a route: its result opens in this router. */
function PageSearch(
  props: Omit<
    ComponentProps<typeof QuickSwitcherHost>,
    'transport' | 'space' | 'navigate' | 'pageHref'
  >,
) {
  const router = useRouter();
  const { transport, space } = router.options.context as AppContext;
  return (
    <QuickSwitcherHost
      {...props}
      transport={transport}
      space={space}
      navigate={(pageId) => router.navigate({ to: '/pages/$pageId', params: { pageId } })}
      pageHref={(pageId) =>
        router.history.createHref(
          router.buildLocation({ to: '/pages/$pageId', params: { pageId } }).publicHref,
        )
      }
    />
  );
}
const root = createRootRouteWithContext<AppContext>()({
  // The document tabs belong to the window, so every route keeps them (#7522).
  validateSearch: tabSearch,
  search: { middlewares: [keepTabs] },
  component: Shell,
  errorComponent: function RootError({ error }) {
    const router = useRouter();
    const pathname = useRouterState({ select: (state) => state.location.pathname });
    const opening = pathname.startsWith('/pages/');
    const onList = isListPath(pathname);
    const retryRoute = useCallback(() => void router.invalidate(), [router]);
    // A short address is a page that opens too, and waits as its own address does (#8174).
    const shortened = pathname.startsWith('/short/') && passes(error);
    const recovery = useMountRecovery(
      onList || opening || shortened ? error : undefined,
      pathname,
      retryRoute,
    );
    const listFailure = onList && error instanceof HomeReadFailure;
    const theme = useSyncExternalStore(subscribeTheme, getTheme, () => 'light' as const);
    const failure =
      error instanceof Error && (opening || shortened || error.message === text.reconnectFailed)
        ? openFailure(error)
        : undefined;
    const accessEnded =
      failure?.kind === 'refused' && error instanceof Error && classify(error).cause === 'access';
    // The heading takes focus once it is drawn: in the shared bar it mounts after this view.
    const header = useCallback((node: HTMLElement | null) => {
      const title = node?.matches('h1') ? node : node?.querySelector('h1');
      if (title) {
        title.tabIndex = -1;
        title.focus({ preventScroll: true });
      }
    }, []);
    const hostSlot = useContext(ShellHostSlot);
    const failedPage =
      opening && hostSlot ? pathname.slice('/pages/'.length).split('/')[0] : undefined;
    const { transport } = router.options.context as AppContext;
    const ended = useAccessEnd(transport);
    const accessError = ended ?? (pairingEnded(error) ? error : undefined);
    useLayoutEffect(() => {
      if (accessError) accessEnd(transport).end(accessError);
    }, [accessError, transport]);
    const documents = useFailedPageTabs(accessError ? undefined : failedPage);
    // Inside the TMT web app the error view keeps the host's header slot, like every other view (#4373).
    const inHost = (view: ReactNode) =>
      hostSlot ? (
        <HostedShell slot={hostSlot} menu={undefined}>
          <DocumentTabsContext.Provider value={documents}>
            <SharedTopBar value={hostSlot.topBarReady()}>
              {/* "+" stays: a reader stopped here wants another page. */}
              <PageSearch
                pageId={failedPage}
                routeKey={pathname}
                allowed={failedPage !== undefined}
                shortcut={false}
              >
                {!accessError && <DocumentStrip />}
              </PageSearch>
              {view}
            </SharedTopBar>
          </DocumentTabsContext.Provider>
        </HostedShell>
      ) : (
        view
      );
    if (accessError)
      return inHost(
        <main>
          <AccessEndedNotice error={accessError} />
        </main>,
      );
    return inHost(
      <ShellNotices>
        <AppHeader
          title={
            listFailure
              ? text.pageList.allPages
              : failure && failure.kind !== 'refused'
                ? pageOpenFailureTitle(failure)
                : text.error
          }
          headerRef={header}
        />
        <main>
          {listFailure ? (
            <section
              className="home tmt-ui-page"
              data-page-list
              data-shell-content-column="padded"
              data-shell-head-none
            >
              <ColdPageList theme={theme} canCreate>
                <PageListError onRetry={() => void router.invalidate()} />
              </ColdPageList>
            </section>
          ) : failure && failure.kind !== 'refused' ? (
            <PageOpenFailure failure={failure} onRetry={recovery.retry} trying={recovery.trying} />
          ) : (
            <NoticeCard
              view
              state="blocked"
              eyebrow={text.product}
              title={text.error}
              actions={
                <>
                  {!accessEnded && (
                    <BrowserAction
                      type="button"
                      variant="text"
                      label={text.crashRetry}
                      onActivate={recovery.retry}
                    />
                  )}
                  <Link className={ui.action} data-variant="text" to="/">
                    {text.retry}
                  </Link>
                  {recovery.trying && <MountRecoveryStatus />}
                </>
              }
            >
              {failure ? (
                <TerminalFailure error={error as Error} accessEnded={accessEnded} />
              ) : (
                <>
                  <RecoveryBody trying={recovery.trying} fallback={text.errorBody} />
                  <ErrorDetails error={error} />
                </>
              )}
            </NoticeCard>
          )}
        </main>
      </ShellNotices>,
    );
  },
  notFoundComponent: () => (
    <>
      <NoticeCard
        view
        state="blocked"
        eyebrow={text.product}
        title={text.error}
        actions={
          <Link className={ui.action} data-variant="text" to="/">
            {text.retry}
          </Link>
        }
      />
    </>
  ),
});
async function loadSpaceHome(context: AppContext, refreshingList: boolean) {
  // Design-system pages belong to the Design tab, not the Colab list (#5866).
  let loaded;
  try {
    loaded = await context.transport.spaceHome();
  } catch (error) {
    if (!isOrdinaryListReadFailure(error)) {
      void buildWatch.check(true);
      throw error;
    }
    // Replacing the list with the retry view would discard the dialog's pending acknowledgment.
    if (refreshingList && context.managedList.current) return context.managedList.current;
    throw new HomeReadFailure(error);
  }
  const home = withoutDesignSystems(loaded);
  context.rememberPages?.(listedPages(home));
  // A quick switcher opened later shows this list at once and refreshes it. Home reads the list as
  // remembered, so a page the owner is refolding keeps its last summary there too (#7314).
  rememberPages(context.transport, context.space, home.pages);
  return {
    ...home,
    pages: rememberedPages(context.transport, context.space) ?? home.pages,
    readAt: Date.now(),
  };
}
function HomePending() {
  const opening = useContext(OpeningFrame);
  useLayoutEffect(() => {
    opening(true);
    return () => opening(false);
  }, [opening]);
  return <WorkSurface />;
}

const work = createRoute({
  getParentRoute: () => root,
  id: '_work',
  // The same owner catalog supplies the overview, views, list and tab count.
  loader: ({ context, cause, location }) =>
    loadSpaceHome(context, cause === 'stay' && isListPath(location.pathname)),
  component: WorkFrame,
  pendingComponent: HomePending,
  pendingMs: 150,
  pendingMinMs: 300,
});
const workOverview = createRoute({
  getParentRoute: () => work,
  path: WORK_HOME_PATH,
  validateSearch: validateWorkSearch,
  component: WorkHome,
});
const oldWork = createRoute({
  getParentRoute: () => root,
  path: '/work',
  beforeLoad: ({ location }) => {
    throw redirect({ to: WORK_HOME_PATH, search: location.search, replace: true });
  },
});
const workList = createRoute({
  getParentRoute: () => work,
  path: WORK_LIST_PATH,
  validateSearch: validateHomeSearch,
  component: Home,
});
const allPages = createRoute({
  getParentRoute: () => root,
  path: '/all',
  validateSearch: validateHomeSearch,
  beforeLoad: ({ search }) => {
    throw redirect({ to: WORK_LIST_PATH, search, replace: true });
  },
});
/**
 * Timings of opening a page, for whoever profiles it: local performance entries only, no report.
 * The frame appears after `SLOW_OPEN_MS`, or `KEPT_OPEN_MS` for a page the window still holds.
 */
const openMarks = { start: 'colab:page-open', frame: 'colab:page-frame', page: 'colab:page-shown' };
function markOpen(name: string, from?: string) {
  performance.mark(name);
  if (from) performance.measure(`${name} (from ${from})`, from, name);
}
/**
 * What the reader sees while a slow page loads: the real header with the title the list already held
 * (the space home loaded; else the neutral word), the page's own head and one ring where its text
 * comes. It mounts no renderer, frame or page action and fetches nothing. The open has no deadline:
 * the ring stays while the open progresses and gives way only to the router's error state when it
 * really fails.
 */
/** Set while the opening frame is drawn: the shell then names the page being opened (#5911). */
const OpeningFrame = createContext<(shown: boolean) => void>(() => {});
const nothing = () => {};
function PageFrame() {
  const { transport, space } = root.useRouteContext();
  const opening = useContext(OpeningFrame);
  useLayoutEffect(() => {
    opening(true);
    return () => opening(false);
  }, [opening]);
  const pageId = useParams({ strict: false }).pageId;
  // The list the space home last loaded, which the quick switcher also shows at once.
  const listed = new SwitcherSourceStore(transport, space).initial();
  const row =
    listed.state === 'ready' ? listed.pages.find((page) => page.id === pageId) : undefined;
  const title = row?.title || text.loading;
  const blocks = row?.pageType === 'blocks';
  useEffect(() => markOpen(openMarks.frame, openMarks.start), []);
  // The outline's place decides the column, so it is held here as on the page itself.
  const workspace = useRef<HTMLDivElement>(null);
  const wide = useMedia('(min-width: 901px)');
  const [pinFits, setPinFits] = useState(false);
  useLayoutEffect(
    () => setPinFits(pinnedOutlineFits(workspace.current!.clientWidth, 'structured-shell')),
    [wide],
  );
  return (
    <div data-page-frame="" aria-busy="true">
      <ColabHeader
        page
        pageRoute
        remoteMenu={false}
        title={title}
        remote={{ deviceName: transport.backendName }}
        pillAgent="reading"
      />
      {/* The page's own head, where it stays (#9038): its text comes under it and moves nothing. Only
          a page of blocks has a place known before its content; of any other page the ring stands
          alone, and the head comes with the page. */}
      <div className="workspace" ref={workspace}>
        {blocks && (
          <MobileWorkTitle
            title={title}
            workNumber={row.workNumber}
            onSize={nothing}
            headRow
            opening
          />
        )}
        <div className="canvas canvas-structured">
          <div className={blocks ? 'structured-layout' : undefined}>
            {blocks && (
              <PageOutline
                headings={[]}
                locate={() => undefined}
                collapsedRail={wide}
                inlinePinFits={pinFits}
              />
            )}
            <div
              className={blocks ? 'structured-page-stage page-opening' : 'page-opening'}
              data-shell-content-column={blocks || undefined}
            >
              <span role="status" aria-label={text.openingPage} className="page-opening-mark">
                <BusyMark className="tmt-ui-busy-steps" />
              </span>
            </div>
          </div>
        </div>
      </div>
      <OpeningTools />
    </div>
  );
}
/** The rail and the panels of a page on its way, in their places and without its content: a switch of
 * pages moves and empties nothing around the page (#8815). The choice of a panel is the window's, so
 * it works while the page loads, and the page then opens as the reader left it. */
function OpeningTools() {
  const id = useId();
  const tools = useContext(LastPageTools).current;
  const [panel, setPanel] = useState<WindowPanel | null>(windowPanel);
  const choose = (next: WindowPanel | null) => {
    rememberWindowPanel(next);
    setPanel(next);
  };
  useEffect(() => {
    if (!panel) return;
    // Escape closes the panel from anywhere, as on the page.
    const key = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented) return;
      event.preventDefault();
      rememberWindowPanel(null);
      setPanel(null);
    };
    document.addEventListener('keydown', key);
    return () => document.removeEventListener('keydown', key);
  }, [panel]);
  const waiting = {
    body: (
      // A phone's panel covers the frame's own mark.
      <div className="page-opening-panel">
        <BusyMark />
      </div>
    ),
  };
  const chrome = { aboveRail: true, onDismiss: () => choose(null) };
  const conversation = panel === 'resources' ? null : panel;
  return (
    <>
      <BrowserSideRail
        label={text.pageTools}
        items={tools.map((tool) => ({
          id: tool,
          label: pageTools[tool].shortLabel,
          ...pageTools[tool],
          ...(tool === 'select'
            ? { inert: true, onActivate: nothing }
            : {
                controls: `${id}-${tool === 'resources' ? 'resources' : 'panel'}`,
                expanded: panel === tool,
                onActivate: () => choose(panel === tool ? null : tool),
              }),
        }))}
        end={
          <span className="page-opening-more" inert>
            <BrowserIconAction
              type="button"
              variant="text"
              label={text.more}
              icon={
                <>
                  <Ellipsis />
                  <span className="tmt-side-rail-label">{text.more}</span>
                </>
              }
              onActivate={nothing}
            />
          </span>
        }
      />
      <BrowserSidePanel
        {...chrome}
        id={`${id}-panel`}
        open={conversation !== null}
        label={text.tidy.panel}
        closeLabel={text.discussionClose}
        tabs={[
          { id: 'chat', label: text.chat },
          { id: 'comments', label: text.comments },
          ...(tools.includes('tidy') ? [{ id: 'tidy', label: text.tidy.tab }] : []),
        ].map((tab) => ({
          ...tab,
          tabId: `${id}-${tab.id}`,
          panelId: `${id}-${tab.id}-panel`,
        }))}
        current={conversation ?? 'chat'}
        onTab={(next) => choose(next as WindowPanel)}
      >
        {() => waiting}
      </BrowserSidePanel>
      <BrowserSidePanel
        {...chrome}
        id={`${id}-resources`}
        open={panel === 'resources'}
        label={text.resources.tab}
        closeLabel={text.resources.close}
        region={waiting}
      />
    </>
  );
}
/** What the router keeps of an open page. */
interface OpenedPage {
  snapshot?: PageSnapshot;
}
/**
 * Holds the page for its route and lets go of it when the reader leaves. A match the reader left can
 * stay reachable: the browser keeps the functions on an abort error's stack, and they hold the
 * router's matches. With the page inside, no page was ever freed (#8638).
 */
function openedPage(snapshot: PageSnapshot, signal: AbortSignal): OpenedPage {
  const opened: OpenedPage = signal.aborted ? {} : { snapshot };
  signal.addEventListener('abort', () => delete opened.snapshot, { once: true });
  return opened;
}
/** How long the page on screen stands in for one whose content has not arrived. */
const SLOW_OPEN_MS = 400;
/** The same for a page this window holds. Only its connection is missing, which comes in a moment, so
 * nothing is hidden for it (#9038). When nothing answers it does not come, and nobody may go on
 * reading and typing in the page before under this one's name. */
const KEPT_OPEN_MS = 2000;
/** One topic of the page, on its own (#9479). */
const topicSearch = ({ topic }: Record<string, unknown>): { topic?: string } =>
  typeof topic === 'string' && /^[0-9a-f-]{36}$/.test(topic) ? { topic } : {};
const page = createRoute({
  getParentRoute: () => root,
  path: '/pages/$pageId',
  validateSearch: (search: Record<string, unknown>) => ({
    ...pageSearch(search),
    ...openSearch(search),
    ...topicSearch(search),
  }),
  loaderDeps: ({ search: { topic } }) => ({ topic }),
  beforeLoad: () => markOpen(openMarks.start),
  loader: async ({ context, params, deps, route, abortController: { signal } }) => {
    // The router's wait is a clock, which also runs while the computer draws.
    route.update({
      pendingMs: context.transport.keeps?.(params.pageId) ? KEPT_OPEN_MS : SLOW_OPEN_MS,
    });
    // Beside the page, as most pages are of blocks. A page says it is Live only with its code here:
    // a Colab that stops in between would take the page away (#8174).
    const code = loadBlocks();
    code.catch(() => {});
    const snapshot = await context.transport.page(params.pageId, signal);
    if (snapshot.blocks)
      try {
        await code;
      } catch (error) {
        snapshot.binding?.close();
        throw error;
      }
    context.rememberPage?.(snapshot);
    const alone = deps.topic ? aloneSnapshot(snapshot, deps.topic) : snapshot;
    if (!alone) {
      snapshot.binding?.close();
      throw new Error('Page unavailable');
    }
    return openedPage(alone, signal);
  },
  // The router keeps the old screen until the load resolves, and its tab says at once that it loads
  // (document-tabs.tsx). Only a page whose content is still not here gets this frame instead, and
  // the page takes its place as soon as it is.
  pendingComponent: PageFrame,
  pendingMs: SLOW_OPEN_MS,
  // Said, as the router otherwise holds the frame for half a second.
  pendingMinMs: 0,
  onEnter: () => markOpen(openMarks.page, openMarks.start),
  // A loaded page owns a live connection that closes when the reader leaves it. The router must not
  // keep the match, or entering the page again shows that closed snapshot as Live while it reloads.
  gcTime: 0,
  // Staying on the page (a thread selection rewrites only the fragment) never reloads it: a reload
  // would replace the binding, closing the writer under any send in flight.
  staleTime: Infinity,
  component: Page,
});

const THREAD_FRAGMENT = /^#?t=[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
/** The mounted block positions the page. The route's top reset would undo that jump. */
const resetsScroll = (anchor?: string) => (anchor?.startsWith('block-') ? false : undefined);
/** The redirect from a short location to the page it names, with its hint. */
const openShortPage = (pageId: string, location: { search: object; hash: string }) => {
  const search = location.search as Record<string, unknown>;
  const hint = pageSearch(search);
  return redirect({
    to: '/pages/$pageId',
    params: { pageId },
    search: { ...hint, ...openSearch(search) },
    // Inside the app the address is real: a thread the short link names rides to the page.
    ...(THREAD_FRAGMENT.test(location.hash) ? { hash: location.hash.replace(/^#/, '') } : {}),
    replace: true,
    // A redirect does not carry the option of the navigation it replaces.
    resetScroll: resetsScroll(hint.anchor),
  });
};
const shortPage = createRoute({
  getParentRoute: () => root,
  path: '/short/$prefix',
  // A short link keeps the page's open chapter panel (`?open=`) as well as its one hint.
  validateSearch: (search: Record<string, unknown>) => ({
    ...pageSearch(search),
    ...openSearch(search),
  }),
  // A number names one page for good, so a known one opens without reading the catalog again.
  beforeLoad: ({ context, params, location }) => {
    const pageId = context.numberedPage?.(params.prefix);
    if (pageId) throw openShortPage(pageId, location);
  },
  loader: async ({ context, params, location }) => {
    const { open } = await addressedTopics(context.transport, params.prefix, 0);
    if (open)
      throw redirect({
        to: '/pages/$pageId',
        params: { pageId: open.pageId },
        search: { topic: open.topicId },
        replace: true,
      });
    const selector = pageSelector(params.prefix);
    if (!selector) throw new Error('Page unavailable');
    const home = await context.transport.spaceHome();
    const known = listedPages(home);
    context.rememberPages?.(known);
    // A number that opens nothing still shows the window's other tabs, by title (#8723).
    rememberPages(context.transport, context.space, home.pages);
    const listed = listedPage(known, selector);
    if (listed) throw openShortPage(listed, location);
    // The list has no deleted pages, so the owner says what else the selector names.
    const named = await context.transport.namedPages?.(selector);
    const pages = (named?.pages ?? []).map(({ pageId: id, deleted }) => {
      const page = home.pages.find((page) => page.id === id);
      return {
        id,
        deleted,
        title: deleted ? '' : (page?.title ?? text.unknownPageTitle),
        archived: page?.archived,
      };
    });
    if (pages.length === 0) throw new Error('Page unavailable');
    if (pages.length === 1 && !pages[0].deleted) throw openShortPage(pages[0].id, location);
    return { pages, more: !!named?.more, prefix: params.prefix };
  },
  component: ShortPageChoice,
});
function ShortPageChoice() {
  const { pages, more, prefix } = shortPage.useLoaderData();
  const search = shortPage.useSearch();
  const deleted = pages.length === 1 && pages[0].deleted;
  return (
    <NoticeCard
      view
      state={deleted ? 'blocked' : 'waiting'}
      eyebrow={text.pages}
      title={deleted ? 'This page was deleted' : 'Choose a page'}
      testId="short-page-choice"
      actions={
        deleted ? (
          <Link className={ui.action} data-variant="text" to={WORK_LIST_PATH}>
            Back to pages
          </Link>
        ) : undefined
      }
    >
      {deleted ? (
        <p>Its owner deleted it. Ask them for a new link if you still need it.</p>
      ) : (
        <p>
          More than one page matches {prefix}. Choose the page you want to open.
          {more && ' There are more than these: use more of the ID to find one of them.'}
        </p>
      )}
      <ul className="short-page-options">
        {pages.map((page) => (
          <li key={page.id}>
            {page.deleted ? (
              <span aria-disabled="true">
                Deleted page
                <br />
                <code className="tmt-ui-code">{page.id}</code>
              </span>
            ) : (
              <Link to="/pages/$pageId" params={{ pageId: page.id }} search={search}>
                <span>
                  <span className="short-page-title">
                    {page.title}
                    {page.archived ? ' · Archived' : ''}
                  </span>
                  <br />
                  <code className="tmt-ui-code">{page.id}</code>
                </span>
                <ArrowUpRight aria-hidden />
              </Link>
            )}
          </li>
        ))}
      </ul>
    </NoticeCard>
  );
}

// The Design pack is lazy: ordinary Colab pages do not load its catalog or styles. Its pages are
// Colab pages, so the route hands it the embedded page view.
const LazyDesign = lazyRouteComponent(() => import('./design-route.js'), 'DesignRoute');
// In the same file as the blocks it lies on (still-blocks.tsx).
const LazyBlockLocks = lazy(() =>
  loadBlocks().then(({ BlockLockLayer }) => ({ default: BlockLockLayer })),
);
function Design() {
  return (
    <EmbeddedPageContext.Provider value={EmbeddedPage}>
      <LazyDesign />
    </EmbeddedPageContext.Provider>
  );
}
const design = createRoute({ getParentRoute: () => root, path: '/design', component: Design });
const designPage = createRoute({
  getParentRoute: () => root,
  path: '/design/$',
  component: Design,
});
// Settings come with the dialogs a person opens by a click.
const LazySettings = lazyRouteComponent(loadDialogs, 'ColabSettings');
function Settings() {
  return <LazySettings stopped={usePageStoreStopped()} />;
}
Settings.preload = () => LazySettings.preload?.();
const colabSettings = createRoute({
  getParentRoute: () => root,
  path: '/settings',
  validateSearch: (search: Record<string, unknown>): { tab?: 'templates' } =>
    search.tab === 'templates' ? { tab: 'templates' } : {},
  component: Settings,
});
const templates = createRoute({
  getParentRoute: () => root,
  path: '/templates',
  component: TemplatesPage,
});
const blocked = createRoute({
  getParentRoute: () => root,
  path: '/blocked',
  loader: () => {
    throw new Error(text.pinMismatch);
  },
});

function Shell() {
  const { transport, space } = root.useRouteContext();
  useIdleDialogs(!!transport.management);
  // The header, main and footer follow the screen that is drawn, not the location the router is
  // loading: they switch with the new content, never over the old one (#5911). While a slow page
  // draws its opening frame, that frame is the screen.
  const [opening, setOpening] = useState(false);
  const lastPageTools = useRef<readonly PageTool[]>(['chat', 'comments', 'resources']);
  const pathname = useRouterState({
    select: (state) =>
      opening ? state.location.pathname : (state.resolvedLocation ?? state.location).pathname,
  });
  const isPage = pathname.startsWith('/pages/');
  // Work and All pages draw their own headers.
  const isWork = pathname === WORK_HOME_PATH || isListPath(pathname);
  // Colab's own shell has the shared bar's Search on every route, and the bar owns the one shortcut.
  const hostSlot = useContext(ShellHostSlot);
  const ownShell = hostSlot === null;
  const sharedSearch = ownShell || hostSlot.topBarReady();
  const ended = useAccessEnd(transport);
  // An open page draws the notice itself: it may still offer what was typed there.
  if (ended && !isPage)
    return (
      <ColabShell transport={transport} space={space} ended>
        <main>
          <AccessEndedNotice error={ended} />
        </main>
      </ColabShell>
    );
  // Design owns its docs navigation and header rather than the Colab page/list chrome.
  if (pathname === '/design' || pathname.startsWith('/design/')) return <Outlet />;
  return (
    <RemotePresenceProvider owner={transport.remotePresence}>
      <PageSearch
        pageId={isPage ? pathname.slice('/pages/'.length) : undefined}
        routeKey={pathname}
        allowed={ownShell || isPage || isWork}
        shortcut={!sharedSearch}
      >
        <ColabShell transport={transport} space={space} ended={ended !== undefined}>
          {/* The list names its own scope; a page draws its own header. */}
          {!isPage && !isWork && (
            <AppHeader
              // Settings and Templates name themselves in their head row (#7305).
              titleVisible={pathname !== '/settings' && pathname !== '/templates'}
              title={
                pathname.startsWith('/short/')
                  ? text.openAPage
                  : pathname === '/settings'
                    ? text.colabSettings.section
                    : pathname === '/templates'
                      ? text.templates.title
                      : text.error
              }
            />
          )}
          <main className={isPage ? 'page-main' : undefined}>
            <OpeningFrame.Provider value={setOpening}>
              <LastPageTools.Provider value={lastPageTools}>
                <AgentsOffered.Provider value={!transport.elsewhere}>
                  <Outlet />
                </AgentsOffered.Provider>
              </LastPageTools.Provider>
            </OpeningFrame.Provider>
          </main>
          {/* The sample notice belongs to the local preview's sample pages only, never to a
              paired owner's real list (#6636). */}
          {!isPage && location.pathname.startsWith('/r/') && <footer>{text.mountedNote}</footer>}
          {!isPage && !location.pathname.startsWith('/r/') && transport === previewTransport && (
            <footer>{text.adapter}</footer>
          )}
        </ColabShell>
      </PageSearch>
    </RemotePresenceProvider>
  );
}
/** The page route: what only a route can know (its loader data, its search, where the reader came
 * from and the router), handed to the page as props and a `PageRouting`. */
function Page() {
  const router = useRouter();
  const { transport, space } = root.useRouteContext();
  const opened = page.useLoaderData();
  // The router lets go of a page as it is left; the one on screen stays whole until it unmounts.
  const loaded = useMemo(() => opened.snapshot, [opened]);
  const search = page.useSearch();
  // The list the reader came from, when it was scoped to a project: history state, not the address.
  const routing = useMemo(() => routePageRouting(router), [router]);
  if (!loaded) return <PageFrame />;
  return (
    <OpenPage
      key={search.topic ?? ''}
      transport={transport}
      space={space}
      loaded={loaded}
      search={search}
      routing={routing}
    />
  );
}

/** The page route's own routing. */
function routePageRouting(router: ReturnType<typeof useRouter>): PageRouting {
  return {
    open(route, anchor) {
      void router.navigate({
        to: route,
        search: anchor ? { anchor } : {},
        resetScroll: resetsScroll(anchor),
      });
    },
    pageHref: (pageId, hint) =>
      router.history.createHref(
        // A page's address is shared, compared and handed to page content: it names no other tab.
        router.buildLocation({
          to: '/pages/$pageId',
          params: { pageId },
          search: { ...hint, tabs: undefined },
        }).publicHref,
      ),
  };
}

/** A page hosted inside another view: a chapter in the shell's panel, or a Design page (#5866). It
 * opens the page through the transport as the route would, and gives its live connection up when the
 * host leaves it (back to the summary, the full page, Esc), so one page never holds two. The host may
 * route the page's own links (Design keeps its tree's pages in Design). */
/** A shipped page as the page view draws it before it has a discussion page: its source only. */
const shippedSnapshot = (shipped: ShippedPage): PageSnapshot => ({
  id: `shipped:${shipped.title}`,
  title: shipped.title,
  source: shipped.source,
  sharing: 'private',
  layout: 'column',
});
/** A shipped page's discussion page, drawn with the shipped source: the page's stored copy (and
 * every later version of it) is never shown, only its threads and Chat. */
function withShippedSource(snapshot: PageSnapshot, source: string): PageSnapshot {
  const binding = snapshot.binding;
  return {
    ...snapshot,
    source,
    ...(binding && {
      binding: new Proxy(binding, {
        get(target, key) {
          if (key === 'subscribe')
            return (publish: (view: PageView) => void, failed: (error: Error) => void) =>
              target.subscribe((view) => publish({ ...view, source }), failed);
          const value = Reflect.get(target, key) as unknown;
          return typeof value === 'function' ? value.bind(target) : value;
        },
      }),
    }),
  };
}

function EmbeddedPage({
  pageId,
  shipped,
  anchor,
  routing: hostRouting,
  design,
}: EmbeddedPageProps) {
  const router = useRouter();
  const { transport, space } = root.useRouteContext();
  const host = usePageEnvironment();
  // A shipped page opens its discussion page once found (or made); until then, only its source.
  const [discussion, setDiscussion] = useState<{ for: ShippedPage; id: string | undefined }>();
  const [starting, setStarting] = useState<string>();
  useEffect(() => {
    if (!shipped) return;
    let live = true;
    shipped.find().then(
      (id) => {
        if (live) setDiscussion({ for: shipped, id });
      },
      () => {
        if (live) setDiscussion({ for: shipped, id: undefined });
      },
    );
    return () => {
      live = false;
    };
  }, [shipped]);
  const looked = shipped ? discussion?.for === shipped : true;
  const opened = shipped ? (looked ? discussion!.id : undefined) : pageId;
  const [loaded, setLoaded] = useState<PageSnapshot | 'failed'>();
  useEffect(() => {
    setLoaded(undefined);
    if (!looked) return;
    if (!opened) {
      setLoaded(shipped ? shippedSnapshot(shipped) : 'failed');
      return;
    }
    const abort = new AbortController();
    let held: PageSnapshot | undefined;
    transport.page(opened, abort.signal).then(
      (snapshot) => {
        if (abort.signal.aborted) snapshot.binding?.close();
        else {
          held = snapshot;
          setLoaded(shipped ? withShippedSource(snapshot, shipped.source) : snapshot);
        }
      },
      () => {
        if (!abort.signal.aborted) setLoaded('failed');
      },
    );
    return () => {
      abort.abort();
      held?.binding?.close();
    };
  }, [transport, opened, looked, shipped]);
  // The first Comment or Chat on a shipped page makes its discussion page, then opens it.
  const create = shipped?.create;
  const ensureDiscussion = useMemo(
    () =>
      shipped && create && looked && !opened
        ? async () => {
            setStarting(undefined);
            try {
              const id = await create();
              setDiscussion({ for: shipped, id });
            } catch (failure) {
              setStarting(failure instanceof Error ? failure.message : String(failure));
            }
          }
        : undefined,
    [shipped, create, looked, opened],
  );
  const routing = useMemo<PageRouting>(() => {
    const base = routePageRouting(router);
    return hostRouting ? hostRouting(base) : base;
  }, [router, hostRouting]);
  const wrap = useRef<HTMLDivElement>(null);
  const environment = useMemo(
    () => embeddedPageEnvironment(host, () => wrap.current, { shellTools: design }),
    [host, design],
  );
  return (
    <div className="shell-embedded" ref={wrap}>
      {starting && (
        <p className="shell-state" role="alert">
          {starting}
        </p>
      )}
      {loaded === undefined ? (
        <p className="shell-state" role="status">
          <BusyMark /> {text.loading}
        </p>
      ) : loaded === 'failed' ? (
        <p className="shell-state" role="status">
          {text.blocked}
        </p>
      ) : (
        <PageEnvironmentProvider value={environment}>
          <OpenPage
            key={loaded.id}
            embedded
            design={design}
            ensureDiscussion={ensureDiscussion}
            transport={transport}
            space={space}
            loaded={loaded}
            search={anchor ? { anchor } : {}}
            routing={routing}
          />
        </PageEnvironmentProvider>
      )}
    </div>
  );
}

/** The one block a quote is in, as the page reads now. */
function locateBlockQuote(
  blocks: readonly Pick<BlockRecord, 'id' | 'text'>[],
  quote: QuoteSelector,
): string | undefined {
  const candidates = blocks.filter((block) => {
    const value = block.text?.replace(/\s+/gu, ' ').trim() ?? '';
    const at = value.indexOf(quote.exact);
    return (
      at >= 0 &&
      value.indexOf(quote.exact, at + 1) < 0 &&
      (!quote.prefix || value.slice(0, at).endsWith(quote.prefix)) &&
      (!quote.suffix || value.slice(at + quote.exact.length).startsWith(quote.suffix))
    );
  });
  return candidates.length === 1 ? candidates[0]!.id : undefined;
}
function locateBlockAnchor(
  blocks: readonly Pick<BlockRecord, 'id' | 'text'>[],
  anchor: ThreadAnchor,
): string | undefined {
  return 'block' in anchor
    ? blocks.find((block) => block.id === anchor.block)?.id
    : locateBlockQuote(blocks, anchor);
}
const pageBlockHref = (routing: PageRouting) => (page: string, block: string) =>
  `${new URL(routing.pageHref(page), window.location.href).href}#block-${block}`;

/** What an opened page shows before its connection publishes. What its blocks are drawn from is all
 * here, so a first publication that says the same draws none of them again (#9109). */
const snapshotView = (snapshot: PageSnapshot): PageView => ({
  discussionPending: snapshot.discussionPending,
  attachmentsReady: snapshot.attachmentsReady,
  pageType: snapshot.pageType,
  blocks: snapshot.blocks,
  seq: snapshot.seq,
  topic: snapshot.topic,
  ownerOnlyContent: snapshot.ownerOnlyContent,
  ownerOnlyWorkBundle: snapshot.ownerOnlyWorkBundle,
  todoNumbers: snapshot.todoNumbers,
  convertedAt: snapshot.convertedAt,
  shell: snapshot.shell,
  work: snapshot.work,
  owner: snapshot.owner,
  priority: snapshot.priority,
  next: snapshot.next,
  blocked: snapshot.blocked,
  archived: snapshot.archived,
  source: snapshot.source,
  title: snapshot.title,
  icon: snapshot.icon,
  originalAuthor: snapshot.originalAuthor,
  questions: snapshot.questions,
  layout: snapshot.layout,
  layoutReason: snapshot.layoutReason,
  publisherAgent: snapshot.publisherAgent,
  ownData: snapshot.ownData ?? false,
  own: snapshot.own,
  asks: snapshot.asks,
  threads: snapshot.threads,
  threadPresentations: snapshot.threadPresentations,
  editLocks: snapshot.editLocks,
  workFacts: snapshot.workFacts,
});
function OpenPage({
  transport,
  space,
  loaded,
  search,
  routing,
  embedded = false,
  design = false,
  ensureDiscussion,
}: {
  transport: PageTransport;
  space: string | undefined;
  loaded: PageSnapshot;
  /** The reading or element a link or a shell item opened the page at. */
  search: { read?: string; anchor?: string };
  routing: PageRouting;
  /** The page is hosted in a panel of another page: its drawers and menus stay the app's, but the
   * panel already names it, so it keeps only its actions and status. */
  embedded?: boolean;
  /** A Design page (#6060): only the renderer, annotations, discussion and the Chat FAB. The Design
   * header is the page's only header, so there is no page header, `...` row, link bar or work band. */
  design?: boolean;
  /** A Design page with no discussion page yet: the first Comment or Chat makes it, and the page
   * then opens again with it (#6060). */
  ensureDiscussion?: () => Promise<void>;
}) {
  const environment = usePageEnvironment();
  const terminalSends = useTerminalSends(transport.orderAgents);
  // The renderer's thread handler outlives a render, so it reads the environment through a ref.
  const environmentRef = useRef(environment);
  environmentRef.current = environment;
  const quickSwitcher = useQuickSwitcher();
  const quickSwitcherOwner = useRef(quickSwitcher);
  quickSwitcherOwner.current = quickSwitcher;
  // A reopened binding replaces the loaded snapshot until the route loads a newer one.
  const [reopened, setReopened] = useState<{
    from: typeof loaded;
    next: typeof loaded;
  } | null>(null);
  const snapshot = reopened?.from === loaded ? reopened.next : loaded;
  const replyObserver = useMemo(() => new ReplyNotificationObserver(snapshot), [snapshot]);
  const toolbar = useRef<HTMLElement>(null);
  const linkCanvas = useRef<HTMLDivElement>(null);
  const [workBandSize, setWorkBandSize] = useState(0);
  const [pageProjects, setPageProjects] = useState<PageProjectState>();
  const barLabels = pageProjects?.labels ?? [];
  const [addingSubpage, setAddingSubpage] = useState(false);
  // A phone viewer's sub-pages, opened from the page menu (#6652).
  const [viewerSheet, setViewerSheet] = useState(false);
  const compactBar = useMedia('(max-width: 900px)');
  const wideOutline = useMedia('(min-width: 1280px)');
  // A wide screen's menu floats over the page (#6833, #7026): the bar leads with the way back and
  // the outline becomes a strip, only for the route's own page, not one hosted in a panel or Design.
  const railCollapsed = !compactBar && !embedded;
  const uiTheme = useSyncExternalStore(subscribeTheme, getTheme, () => 'light' as const);
  const [manualStateOpen, setManualStateOpen] = useState(false);
  const [renaming, setRenaming] = useState(false);
  const addSubpageDraft = useRef<import('./page-list-search.js').SearchEdit | undefined>(undefined);
  const {
    reset: resetPageLinks,
    request: requestPageLink,
    outside: requestOutsideLink,
    bar: pageLinkBar,
  } = usePageLinks({
    base: () => (publicEntry() ? entryMount().href : location.href),
    space,
    inset: () => toolbar.current?.getBoundingClientRect().bottom ?? 0,
    navigate: routing.open,
    pageSurface: () => linkCanvas.current,
  });
  const panels = usePagePanels(snapshot.id, snapshot.binding, embedded);
  const sidePanelId = useId();
  const resourcesPanelId = useId();
  // While Comments is open, a selection's new thread and its window sit at the top of the tab
  // instead of floating over the page (#7026, m3).
  const [annotationSlot, setAnnotationSlot] = useState<HTMLDivElement | null>(null);
  // Handlers the renderer and the keys keep across renders reach the panels through a ref.
  const panelsRef = useRef(panels);
  panelsRef.current = panels;
  const {
    panel,
    chatOpened,
    chatActivation,
    activeThread,
    listing,
    toggle,
    show,
    close,
    closeIf,
    showNewThread,
    showThread,
    showList,
    openChat,
    settleChatActivation,
    setActiveThread,
  } = panels;
  const floatingChat = useRef<HTMLButtonElement>(null);
  const chatOpener = useRef<HTMLElement | null>(null);
  useEffect(() => {
    if (panel !== 'chat') chatOpener.current = null;
  }, [panel]);
  const floatingComments = useRef<HTMLButtonElement>(null);
  const floatingTidy = useRef<HTMLButtonElement>(null);
  const floatingResources = useRef<HTMLButtonElement>(null);
  const discussionMarkerOpener = useRef<string | null>(null);
  useEffect(() => {
    if (panel !== 'comments') discussionMarkerOpener.current = null;
  }, [panel]);
  const closeChat = () => {
    const opener = chatOpener.current;
    (opener?.isConnected ? opener : floatingChat.current)?.focus({ preventScroll: true });
    chatOpener.current = null;
    close();
  };
  const closeComments = () => {
    const marker = discussionMarkerOpener.current;
    const currentRenderer = renderer.current;
    discussionMarkerOpener.current = null;
    floatingComments.current?.focus({ preventScroll: true });
    close();
    if (marker)
      requestAnimationFrame(() => {
        if (panelsRef.current.panel !== null) return;
        // A sheet's markers are beside its frame (#9003).
        const beside = document.querySelector<HTMLElement>(
          `[data-sheet-marker="${CSS.escape(marker)}"]`,
        );
        if (beside) beside.focus({ preventScroll: true });
        else currentRenderer?.focusThread(marker);
      });
  };
  const activateChat = useRef<() => boolean>(() => false);

  // The page's own projects: the picker opens from its chips and from Projects… in the More menu.
  const [projects, setProjects] = useState<{ request: number; from?: DOMRect }>({ request: 0 });
  const openProjects = (from?: DOMRect) =>
    setProjects((previous) => ({ request: previous.request + 1, from }));
  const [teamDialog, setTeamDialog] = useState<string>();
  const [questionsDialog, setQuestionsDialog] = useState(false);
  // Save as template, Template settings and Remove template, and Use template (#5077).
  const [templateDialog, setTemplateDialog] = useState<TemplateDialogKind | null>(null);
  const [usingTemplate, setUsingTemplate] = useState(false);
  const [templateToast, showTemplateToast] = useToast();
  const [conversion, setConversion] = useState<{
    kind: 'convert' | 'revert';
    revision: string;
    count: number;
  } | null>(null);
  const [conversionError, setConversionError] = useState<string>();
  const [conversionBusy, setConversionBusy] = useState(false);
  const conversionLock = useRef(false);
  const conversionPage = useRef(snapshot.id);
  const settleBlocks = useRef<(() => Promise<void>) | undefined>(undefined);
  const [blockFiles, setBlockFiles] = useState<PageFiles>();
  const setBlockSettler = useCallback((settle: (() => Promise<void>) | undefined) => {
    settleBlocks.current = settle;
  }, []);
  conversionPage.current = snapshot.id;
  useEffect(() => {
    setConversion(null);
    setConversionError(undefined);
  }, [snapshot.id]);
  const [pin, setPin] = useState<PagePinState>();
  const [pinRequest, setPinRequest] = useState<PagePinRequest>();
  const requestPin = (action: PagePinRequest['action']) =>
    setPinRequest((previous) => ({ id: (previous?.id ?? 0) + 1, action }));
  // Keep each view with the snapshot that supplied it. A tab change must draw its own tree
  // immediately, before the subscription runs, or every arriving block looks edited (#9038).
  const [shown, setShown] = useState(() => ({ snapshot, view: snapshotView(snapshot) }));
  const current = shown.snapshot === snapshot ? shown : { snapshot, view: snapshotView(snapshot) };
  if (current !== shown) setShown(current);
  const { view } = current;
  const viewBinding = current.snapshot.binding;
  /** Rename from the title row (#6709): the reason it was not saved, or nothing once it was. */
  async function renamePage(draft: string): Promise<string | undefined> {
    const binding = snapshot.binding;
    if (!binding?.metadataRevision || !binding.metadata) return text.rename.failed;
    const title = draft.trim();
    if (!title) return text.rename.empty;
    if (/\p{Cc}/u.test(title)) return text.rename.oneLine;
    if (new TextEncoder().encode(title).length > 512) return text.rename.tooLong;
    const shown = latest.current;
    if (title === shown.title) return undefined;
    try {
      const revision = await binding.metadataRevision(shown, 'title');
      await binding.metadata('page.title', { title }, revision);
      return undefined;
    } catch (error) {
      return error instanceof Error && 'code' in error && error.code === 'COLAB_STALE_BASE'
        ? text.rename.changed
        : text.rename.failed;
    }
  }
  /** Set or clear the page's icon from either owner entry point. */
  async function setPageIcon(icon: string | null): Promise<string | undefined> {
    const binding = snapshot.binding;
    if (!binding?.metadataRevision || !binding.metadata) return text.pageIcon.failed;
    const shown = latest.current;
    if (icon === (shown.icon ?? null)) return undefined;
    try {
      const revision = await binding.metadataRevision(shown, 'icon');
      await binding.metadata('page.icon', { icon }, revision);
      return undefined;
    } catch (error) {
      return error instanceof Error && 'code' in error && error.code === 'COLAB_STALE_BASE'
        ? text.pageIcon.changed
        : text.pageIcon.failed;
    }
  }
  async function openConversion(kind: 'convert' | 'revert') {
    const binding = snapshot.binding;
    if (conversionLock.current || !binding?.metadataRevision || !binding.metadata) return;
    const pageId = snapshot.id;
    conversionLock.current = true;
    setConversionError(undefined);
    try {
      if (kind === 'revert') {
        if (!settleBlocks.current) throw new Error('The block editor is still opening.');
        await settleBlocks.current();
      }
      const shown = latest.current;
      const revision = await binding.metadataRevision(shown, 'conversion');
      if (conversionPage.current === pageId)
        setConversion({ kind, revision, count: Object.keys(shown.blocks ?? {}).length });
    } catch (error) {
      if (conversionPage.current === pageId)
        setConversionError(
          error instanceof Error && 'code' in error && error.code === 'COLAB_STALE_BASE'
            ? text.conversion.changed
            : error instanceof SaveRefused
              ? error.message
              : text.conversion.readFailed,
        );
    } finally {
      conversionLock.current = false;
    }
  }
  async function submitConversion() {
    if (conversionLock.current || !conversion || !snapshot.binding?.metadata) return;
    const pageId = snapshot.id;
    conversionLock.current = true;
    setConversionBusy(true);
    setConversionError(undefined);
    try {
      await snapshot.binding.metadata(
        conversion.kind === 'convert' ? 'page.convert' : 'page.revert',
        {},
        conversion.revision,
      );
      if (conversionPage.current === pageId) setConversion(null);
    } catch (error) {
      if (conversionPage.current === pageId) {
        setConversion(null);
        setConversionError(
          error instanceof Error && 'code' in error && error.code === 'COLAB_STALE_BASE'
            ? text.conversion.changed
            : error instanceof SaveRefused
              ? error.message
              : text.conversion.changeFailed,
        );
      }
    } finally {
      conversionLock.current = false;
      setConversionBusy(false);
    }
  }
  const attachmentDownload = usePageAttachmentDownload(
    snapshot.binding?.files?.attachments,
    view.attachments ?? [],
    () => toolbar.current?.getBoundingClientRect().bottom ?? 0,
  );
  const resetAttachmentDownload = attachmentDownload.reset;
  useEffect(() => {
    resetAttachmentDownload();
  }, [snapshot.id, view.source, resetAttachmentDownload]);
  // The document shows before its threads and asks are verified; until they follow, nothing that
  // reads them speaks (#3894): no count, no band, no Needs you, and the discussion stays shut.
  const discussionPending = !!view.discussionPending;
  useEffect(() => {
    return environment.setTitle(`${view.title || snapshot.title} · ${text.product}`);
  }, [environment, view.title, snapshot.title]);
  // This device remembers which pages it opened, for a quick switcher to offer first; local only.
  useEffect(() => {
    void noteOpened(space, snapshot.id);
  }, [space, snapshot.id]);
  const latest = useRef(view);
  const size = usePageSize(snapshot.id, snapshot.binding);
  // The Source draft lives outside the route's state: only the Source drawer renders as it changes.
  const [sourceDraft] = useState(() => new SourceDraft(snapshot));
  const { state: connection, controller: connectionOwner } = useConnection({
    loaded,
    binding: () => snapshot.binding,
    reopen: (signal) => transport.page(loaded.id, signal, snapshot.binding),
    // A reopened binding replaces the loaded snapshot until the route loads a newer one.
    opened: (next) => setReopened({ from: loaded, next }),
    failed: () => void buildWatch.check(),
  });
  // Anything not connected holds writes; only an ended connection replaces the page with a card.
  const liveError = connection.phase === 'connected' ? null : connection.error;
  const endedError = connection.phase === 'ended' ? connection.error : null;
  const endedPresentation = endedError ? terminalFailure(endedError) : undefined;
  const recoveryRequired = connection.phase === 'reconnecting';
  // The shell's dot must not say that all is well meanwhile (#8762).
  const shellSlot = useContext(ShellHostSlot);
  useLayoutEffect(() => {
    if (!recoveryRequired) return;
    shellSlot?.machineWaiting?.(true);
    return () => shellSlot?.machineWaiting?.(false);
  }, [recoveryRequired, shellSlot]);
  const connectionPresentation = composerConnection(connection);
  // An ended page speaks once in Comments: the notice above the scroller has the reason and its
  // action, so no composer repeats them (#8650).
  const commentsConnection =
    connection.phase === 'ended' && connectionPresentation
      ? { ...connectionPresentation, body: null }
      : connectionPresentation;
  const endedAction = connection.phase === 'ended' ? connection.action : 'none';
  const ended = useAccessEnd(transport);
  const accessError = ended ?? (pairingEnded(endedError) ? endedError : undefined);
  useLayoutEffect(() => {
    if (accessError) accessEnd(transport).end(accessError);
  }, [accessError, transport]);
  const agents = useAgentPresentation(
    snapshot.binding?.ask,
    snapshot.id,
    !!snapshot.binding && !liveError,
    JSON.stringify({
      asks: (view.asks ?? []).map(({ writer, operationId }) => [writer, operationId]).sort(),
      locks: (view.editLocks ?? [])
        .map((lock) => [lock.holder.id, lock.lockId, lock.revision])
        .sort(),
    }),
  );
  const {
    archived,
    archiveAnnouncement,
    pageOperation,
    setPageOperation,
    pageOperationBusy,
    pageOperationNotice,
    choosingParent,
    setChoosingParent,
    parentPages,
    moveFailure,
    moveUncertain,
    moveBusy,
    movePage,
    retryMove,
    runLifecycle,
  } = usePageWorkflow(transport, snapshot, view, space);
  // An ended card can remember what was durable while it was live. Only the device store can
  // be opened at terminal loss, and the Copy label names that scope.
  const draftEligible =
    view.pageType === 'blocks' && (endedError ? endedAction !== 'pages' : archived);
  const ownerDraftStore = draftEligible ? snapshot.binding?.blockDrafts : undefined;
  const wasOwner = !!ownerDraftStore?.recoveryOwner?.();
  const ownerReadable = !endedError && ownerDraftStore?.ownerDraftSession?.();
  const draftStore = draftEligible
    ? ((ownerReadable ? ownerDraftStore : undefined) ?? transport.blockDrafts)
    : undefined;
  const [draftsHeld, setDraftsHeld] = useState<{
    store: BlockDraftStore;
    page: string;
    kept: boolean;
  }>();
  useEffect(() => {
    if (!draftStore) return;
    setDraftsHeld(undefined);
    let request = 0;
    const check = () => {
      const latest = ++request;
      const settle = (kept: boolean) =>
        latest === request && setDraftsHeld({ store: draftStore, page: snapshot.id, kept });
      void draftStore.load(snapshot.id).then(
        (drafts) => settle(restorable(snapshot.id, drafts).length > 0),
        () => settle(false),
      );
    };
    if (endedAction === 'pair') window.addEventListener('colab:block-draft-durable', check);
    check();
    return () => {
      request++;
      window.removeEventListener('colab:block-draft-durable', check);
    };
  }, [draftStore, endedAction, snapshot.id]);
  // The archived banner waits for the answer, so its kept sentence never arrives later and moves
  // the page.
  const sameDrafts = draftsHeld?.store === draftStore && draftsHeld?.page === snapshot.id;
  const ownerKept = !!ownerDraftStore?.knownOwnerDrafts?.(snapshot.id);
  const keptKnown = ownerKept || !draftStore || sameDrafts;
  const keptDrafts = endedAction !== 'pair' && (ownerKept || (sameDrafts && draftsHeld.kept));
  // On another machine the kept text waits in the store for the next sign-in.
  const draftCopy =
    !transport.elsewhere &&
    endedError &&
    endedAction === 'pair' &&
    transport.blockDrafts &&
    sameDrafts &&
    draftsHeld.kept
      ? ({
          store: transport.blockDrafts,
          page: snapshot.id,
          blocks: view.blocks,
          mode: wasOwner ? 'device' : 'legacy',
        } as const)
      : undefined;
  useEffect(() => {
    sourceDraft.adoptSnapshot(snapshot);
    // The first publication shares what it has in common with this page, not with the one before.
    latest.current = snapshotView(snapshot);
    connectionOwner.reset();
    let firstView = true;
    const unsubscribe = snapshot.binding?.subscribe(
      (value) => {
        // Every update arrives as a fresh copy of the whole page's state; what did not change keeps
        // the identity it had, so only the sections keyed on what changed run again. The view
        // itself is always a new object: a publication with the same data still renders the page,
        // because the binding (its Ask facade, its files) can change without the data changing.
        const next = {
          ...shareView(latest.current, { ...value, ownData: value.ownData ?? false }),
        };
        if (firstView) {
          firstView = false;
          replyObserver.baselineFirstView(next);
        }
        latest.current = next;
        setShown((previous) =>
          previous.snapshot === snapshot ? { snapshot, view: next } : previous,
        );
        sourceDraft.adoptUpdate(value.source);
      },
      (error) => connectionOwner.report(error),
    );
    return () => {
      unsubscribe?.();
    };
  }, [snapshot, loaded, transport, connectionOwner, replyObserver, sourceDraft]);
  const refreshSize = size.refresh;
  useEffect(() => {
    if (panel === 'about' || panel === 'source') void refreshSize();
  }, [panel, refreshSize]);
  const toggleSelectionMode = useRef<() => void>(() => {});
  const escapeAnnotation = useRef<() => void>(() => {});
  const chatBusy = useRef(false);
  const [pageAgentSend, setPageAgentSend] = useState<{
    pageId: string;
    binding: typeof snapshot.binding;
    request: QuickChatSend;
  }>();
  // Chat's composer holds a send that failed before it was recorded (#5870).
  const [chatUnsent, setChatUnsent] = useState(false);
  const [chatRecovery, setChatRecovery] = useState<ComposerRecovery>();
  const [commentRecoveryRevision, setCommentRecoveryRevision] = useState(0);
  const binding = useRef(snapshot.binding);
  const renderer = useRef<Awaited<ReturnType<typeof mountRenderer>> | null>(null);
  const host = useRef<HTMLDivElement>(null);
  const structuredStage = useRef<HTMLDivElement>(null);
  const blockPage = view.pageType === 'blocks';
  const mountedBlockPage = !design && !embedded && blockPage;
  // A mounted page of either kind draws one page head (n1, #7305): its title row is the head row,
  // the icon is the row's tile and the status sits on the meta line; the bar holds only the pill
  // until the heading scrolls away.
  const pageHead = !design && !embedded && view.pageType !== 'shell';
  useOpenPageTitle(snapshot.id, view.title || snapshot.title || text.unknownPageTitle, view.icon);
  const selectionLayer = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (!design) return;
    const bar = host.current
      ?.closest('.tmt-ui-shell')
      ?.querySelector<HTMLElement>('.tmt-ui-shell-bar');
    toolbar.current = bar ?? null;
    return () => {
      if (toolbar.current === bar) toolbar.current = null;
    };
  }, [design]);
  binding.current = snapshot.binding;
  // An unsent selection is attached on the HTML revision it was captured from.
  const htmlSource = useRef({ source: view.source, revision: 0 });
  if (htmlSource.current.source !== view.source)
    htmlSource.current = { source: view.source, revision: htmlSource.current.revision + 1 };
  const htmlVersion = htmlSource.current.revision;
  const {
    selectionMode: selectionRequested,
    setSelectionMode,
    selector,
    currentSelector,
    rectangle,
    currentRectangle,
    annotation,
    annotations,
    unsentAnnotations,
    unsentHighlights,
    openUnsent,
    discardDraft,
    annotationRef,
    popover,
    drafts,
    draftsReady,
    adopted,
    draftsReturn,
    draftsUnsaved,
    keepDraft,
    annotationDraft,
    annotationSending,
    annotationRecorded,
    statusBusy,
    changingStatus,
    setChangingStatus,
    annotate,
    annotationKey,
    closeAnnotation,
    closeRef,
    onSelection,
    onContentClick,
    openThread,
    continueAnnotation,
    annotationHandoff,
    setAnnotationHandoff,
  } = useAnnotations({
    snapshot,
    transport,
    binding,
    renderer,
    host,
    structuredStage,
    htmlVersion,
    panels: {
      showNewThread,
      showThread,
      showList,
      commentsOpen: panel === 'comments',
      activeDiscussion: panel === 'comments' && !listing ? (activeThread ?? undefined) : undefined,
    },
    chatBusy,
  });
  useEffect(() => {
    if (!archived) return;
    setSelectionMode(false);
    closeIf('agents', 'export');
  }, [archived, closeIf, setSelectionMode]);
  const numbers = useMemo(() => threadNumbers(view.threads ?? []), [view.threads]);
  // The Comments drawer shows one thread's Discussion view while a thread of this page is selected
  // and no selection's window leads it.
  const discussedThread =
    panel === 'comments' &&
    !annotation &&
    !listing &&
    activeThread !== null &&
    (view.threads ?? []).some(
      (thread) =>
        !isChatThread(thread) && `${thread.ref.writer}:${thread.threadId}` === activeThread,
    );
  // The Discussion header's arrows walk the threads in the order of their numbers, the order of the
  // position it shows.
  const [resolveSlot, setResolveSlot] = useState<HTMLElement | null>(null);
  const [backSlot, setBackSlot] = useState<HTMLElement | null>(null);
  const [resolveAllSlot, setResolveAllSlot] = useState<HTMLElement | null>(null);
  const [batchStatus, setBatchStatus] = useState<{ generation: number; content: ReactNode } | null>(
    null,
  );
  const [batchGeneration, setBatchGeneration] = useState(0);
  const [threadFilter, setThreadFilter, revealThread] = useThreadFilter(
    panel === 'comments' && !listing && activeThread !== null,
  );
  const [agentResolutionNotice, setAgentResolutionNotice] = useState<string>();
  const viewedStatus = useRef<{ id: string; resolved: boolean } | undefined>(undefined);
  useEffect(() => {
    if (panel !== 'comments' || threadFilter !== 'open' || !activeThread) {
      viewedStatus.current = undefined;
      return;
    }
    const thread = (view.threads ?? []).find((item) => threadKey(item) === activeThread);
    if (!thread) return;
    if (
      viewedStatus.current?.id === activeThread &&
      !viewedStatus.current.resolved &&
      thread.resolved &&
      thread.status?.actor === 'agent'
    )
      setAgentResolutionNotice(text.threadResolvedBy(thread.status.agentName ?? 'Agent'));
    viewedStatus.current = { id: activeThread, resolved: thread.resolved };
  }, [panel, threadFilter, activeThread, view.threads]);
  useEffect(() => {
    setAgentResolutionNotice(undefined);
  }, [panel, threadFilter]);
  // A thread that leaves the list returns Comments to it without clearing a Resolve-all report: the
  // report is about that change (#7089). Any other move between threads clears it.
  const returnedToList = useRef(false);
  useEffect(() => {
    if (returnedToList.current) {
      returnedToList.current = false;
      return;
    }
    setBatchStatus(null);
    setBatchGeneration((generation) => generation + 1);
  }, [panel, activeThread, threadFilter]);
  const listed = useMemo(
    () =>
      listedThreads(
        view.threads ?? [],
        numbers,
        threadFilter,
        // Needs you keeps the thread whose view shows; on the cards nothing shows (#7089).
        listing ? null : activeThread,
        view.threadPresentations,
      ),
    [view.threads, numbers, threadFilter, listing, activeThread, view.threadPresentations],
  );
  /** Opens the thread a direct reference names (a marker, a notification, a block's annotation or
   * the address): one the filter does not list, such as a resolved thread under Open, widens it to
   * All first, so its view shows and is acknowledged instead of Comments returning to its cards. */
  const openReferenced = useRef(openThread);
  openReferenced.current = (ref, options) => {
    const key = `${ref.writer}:${ref.id}`;
    if (!listed.some((item) => threadKey(item) === key)) revealThread();
    openThread(ref, options);
  };
  // Publication may acknowledge the new thread before it arrives in the admitted live projection.
  const handoffSelected =
    annotationHandoff !== undefined &&
    panel === 'comments' &&
    !listing &&
    activeThread === annotationHandoff &&
    !annotation &&
    !liveError;
  const projectedHandoff = handoffSelected
    ? view.threads?.find((thread) => threadKey(thread) === annotationHandoff)
    : undefined;
  const awaitingAnnotation = handoffSelected && !projectedHandoff;
  useEffect(() => {
    if (
      annotationHandoff === undefined ||
      (handoffSelected && discussionPending) ||
      awaitingAnnotation
    )
      return;
    if (projectedHandoff && !projectedHandoff.deleted) {
      if (!listed.some((thread) => threadKey(thread) === annotationHandoff)) revealThread();
      binding.current?.markThreadStatusSeen?.(projectedHandoff.ref);
      // The old composer took focus with it. Do not move focus from a control the reader chose
      // while publication was pending.
      if (document.activeElement === document.body) {
        const discussion = annotationSlot?.parentElement?.querySelector<HTMLElement>(
          '.comments-panel[data-view="discussion"]:not([hidden])',
        );
        const reply = discussion?.querySelector<HTMLElement>(
          '.conversation-composer .rich-input-field',
        );
        (reply ?? discussion)?.focus({ preventScroll: true });
      }
    }
    setAnnotationHandoff(undefined);
  }, [
    annotationHandoff,
    annotationSlot,
    awaitingAnnotation,
    discussionPending,
    handoffSelected,
    projectedHandoff,
    listed,
    revealThread,
    setAnnotationHandoff,
  ]);
  useEffect(() => {
    // Comments opens to its list (m3, #7089); a thread that leaves the list (deleted, or filtered
    // out) returns the panel to it. A confirmed new thread gets its first projection before this check.
    if (
      panel !== 'comments' ||
      discussionPending ||
      // Absent rather than empty: a page on its way in has not read its threads yet (#9145).
      !view.threads ||
      changingStatus ||
      annotation ||
      handoffSelected
    )
      return;
    if (activeThread && !listed.some((thread) => threadKey(thread) === activeThread)) {
      returnedToList.current = true;
      setActiveThread(null);
    }
  }, [
    panel,
    annotation,
    discussionPending,
    changingStatus,
    handoffSelected,
    activeThread,
    listed,
    view.threads,
    setActiveThread,
  ]);
  const position =
    activeThread === null ? -1 : listed.findIndex((t) => threadKey(t) === activeThread);
  const neighbour = (offset: -1 | 1) => (position < 0 ? undefined : listed[position + offset]);
  // The thread a card opened (#7089), followed by the caption's arrows: Escape takes that view back
  // to the list. A view a marker, a notification or a kept draft opened closes Comments on Escape and
  // returns focus to its opener, as before; Back always shows the list.
  const cardThread = useRef<string | null>(null);
  useEffect(() => {
    if (panel !== 'comments') cardThread.current = null;
  }, [panel]);
  const fromCard = !listing && activeThread !== null && activeThread === cardThread.current;
  /** Leaves a thread's view for the list, on that thread's card (#7089). */
  const backToList = () => {
    const card = activeThread;
    // The view is left: a later marker opening the same thread is not a card's.
    cardThread.current = null;
    showList();
    requestAnimationFrame(() =>
      document
        .querySelector<HTMLElement>(`.tmt-thread-card[data-thread-id="${CSS.escape(card ?? '')}"]`)
        ?.focus({ preventScroll: true }),
    );
  };
  const openNeighbour = (offset: -1 | 1) => {
    const thread = neighbour(offset);
    if (!thread) return;
    if (fromCard) cardThread.current = threadKey(thread);
    openThread(thread.ref);
  };
  const openThreads = discussionPending ? undefined : openThreadCount(view.threads ?? []);
  const fileCount = view.attachments?.length ?? 0;
  const unseenThreads = (view.threadPresentations ?? []).some((value) => value.status.unseen);
  const statusCoordinator =
    archived || liveError?.message === managementChanged ? undefined : snapshot.binding?.status;
  const restored = useElementScrollRestoration({ getElement: () => window })?.scrollY;
  // Where Back, Forward or a reload puts the window when this page comes; later it only follows it.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const restoredDepth = useMemo(() => (embedded ? 0 : (restored ?? 0)), [snapshot.id]);
  const [frameState, setState] = useState<RenderState | 'loading'>('loading');
  // A page of blocks waits for no frame: ready from its first drawing, it is not drawn again to say
  // so (#9038).
  const state = view.pageType === 'blocks' ? (endedError ? 'failed' : 'ready') : frameState;
  // The Colab tells after the page opened that it can share.
  useSharing();
  // Read again when the Share dialog closes.
  const shared = useShared(transport.management?.shares, snapshot.id, panel !== 'manage');
  // Metadata admission precedes the body renderer's readiness. The icon tile belongs to the
  // admitted title row, so a history restore does not first lay the row out without it.
  const canSetIcon =
    !design &&
    !!snapshot.binding?.canMetadata?.() &&
    !!snapshot.binding?.metadata &&
    !!snapshot.binding?.metadataRevision &&
    !archived &&
    !shared &&
    !liveError;
  // The owner renames a ready page, here or from More (#6709).
  const canRename = canSetIcon && state === 'ready';
  // The list's Rename… opened this page: its title starts in edit once it can be renamed.
  useEffect(() => {
    if (!canRename || renameOnOpen.page !== snapshot.id) return;
    renameOnOpen.page = undefined;
    setRenaming(true);
  }, [canRename, snapshot.id]);
  // Read once, so the annotation windows below keep its narrowing.
  const pageBinding = snapshot.binding;
  const sidePanelOpen =
    panel === 'comments' || panel === 'chat' || panel === 'tidy' || panel === 'resources';
  // Closing the panel puts its window away with its draft kept: it never leaves an invisible window,
  // its highlight and a hidden Annotate behind (#7064).
  const sidePanelWasOpen = useRef(sidePanelOpen);
  useEffect(() => {
    if (sidePanelWasOpen.current && !sidePanelOpen && annotationRef.current)
      closeRef.current(false);
    sidePanelWasOpen.current = sidePanelOpen;
  }, [sidePanelOpen, annotationRef, closeRef]);
  // Author loading does not block discussion: sends use the captured quote.
  const discussionBlocked =
    archived || !!liveError || state === 'failed' || state === 'navigation' || discussionPending;
  const selectable =
    view.pageType !== 'shell' &&
    (!!snapshot.binding?.discussion || !!ensureDiscussion) &&
    state === 'ready';
  const canSelect = selectable && !discussionBlocked;
  const canPickElement = !blockPage && canSelect;
  const selectionMode = canPickElement && selectionRequested;
  useEffect(() => {
    if (blockPage) setSelectionMode(false);
  }, [blockPage, setSelectionMode]);
  // The Annotate control shows for a selection when no window is open.
  const annotationControl =
    !annotation &&
    !!snapshot.binding?.discussion &&
    !selectionMode &&
    !liveError &&
    state === 'ready';
  // Counts sources the open frame applied in place (#5022): what the page draws over the frame is
  // placed again for each, as it is when a fresh frame becomes ready.
  const [contentRevision, setContentRevision] = useState(0);
  const accessLabel = archived
    ? text.archiveReadOnly
    : recoveryRequired
      ? text.reconnecting
      : state === 'ready'
        ? text.live
        : state === 'loading'
          ? text.loading
          : text.blocked;
  // The thread the address names when the page opens (a link with `#t=`), shown once it exists.
  // Opening a thread later writes the address too, but that is not a link: a change to the threads
  // afterwards must never open Comments again, close Chat or move focus (#6266).
  const deepThread = useRef<{ page: string; thread: string } | null>(null);
  useEffect(() => {
    const target = environment.threadFragment()?.read();
    deepThread.current = target ? { page: snapshot.id, thread: target } : null;
  }, [environment, snapshot.id]);
  useEffect(() => {
    const target = deepThread.current;
    if (state !== 'ready' || target?.page !== snapshot.id) return;
    const thread = view.threads?.find(
      (value) => value.threadId === target.thread && !value.deleted,
    );
    if (!thread) return;
    deepThread.current = null;
    openReferenced.current(thread.ref, { markStatusSeen: false });
  }, [state, snapshot.id, view.threads]);

  const pageOwner = view.owner;
  const pageAgentSendAvailable =
    !discussionBlocked && !recoveryRequired && !!pageBinding?.discussion && !!pageBinding.ask;
  const pageAgentSendCurrent =
    pageAgentSend?.pageId === snapshot.id &&
    pageAgentSend.binding === pageBinding &&
    panel === 'chat' &&
    pageAgentSendAvailable;
  useEffect(() => {
    if (pageAgentSend && !pageAgentSendCurrent) setPageAgentSend(undefined);
  }, [pageAgentSend, pageAgentSendCurrent]);
  // The rail's Tidy opens the To-dos tab; only the tab's Send asks the page's agent (#7157).
  const tidyOffered = view.pageType === 'blocks' && !!pageOwner && !archived;
  // A To-dos tab withdrawn while it shows (the page is archived, or its owner is gone) closes its
  // panel rather than leaving a selected tab that no longer exists.
  useEffect(() => {
    if (!tidyOffered) closeIf('tidy');
  }, [tidyOffered, closeIf]);
  // One owner busy state for every action that asks the page's agent (#7157): restrictive only.
  const { activity: ownerActivity, reading: ownerReading } = useOwnerActivity(
    liveError || archived ? undefined : pageBinding?.ask,
    pageOwner,
    view.agentActivity,
    pageBinding?.last,
  );
  // The recorded owner's name, else the name its agent row gives it.
  const ownerName = pageOwner?.name ?? ownerActivity?.name;
  const ownerBusy = ownerActivity?.state === 'working' ? text.ownerBusy(ownerName) : undefined;
  const diagramTellLabel = text.diagram.tell(pageOwner?.name);
  const diagramTell = useMemo(
    () =>
      pageAgentSendAvailable
        ? { label: diagramTellLabel, ...(ownerBusy && { blocked: ownerBusy }) }
        : undefined,
    [pageAgentSendAvailable, diagramTellLabel, ownerBusy],
  );
  const pageAgentSendBlocked = !pageAgentSendAvailable
    ? text.tidy.unavailable
    : ownerBusy
      ? ownerBusy
      : pageAgentSend
        ? text.tidy.sending
        : chatUnsent
          ? text.tidy.unsent
          : !draftsReady
            ? text.tidy.unavailable
            : undefined;
  const sendPageAgent = (body: string, opener: HTMLButtonElement) => {
    if (view.topic) return;
    if (chatBusy.current || pageAgentSendBlocked !== undefined || !pageOwner) return;
    chatOpener.current = opener;
    const id = crypto.randomUUID();
    setPageAgentSend({
      pageId: snapshot.id,
      binding: pageBinding,
      request: {
        id,
        body,
        owner: pageOwner,
        consumed: () =>
          setPageAgentSend((current) => (current?.request.id === id ? undefined : current)),
      },
    });
    openChat();
  };
  // Selecting is offered once the threads are verified; until then its button holds its place.
  const selectPending = !blockPage && selectable && discussionPending && !archived && !liveError;
  activateChat.current = () => {
    // Chat and Comments are one panel's tabs (#7026): from Comments, @ moves to Chat.
    if (
      archived ||
      view.topic ||
      (panel !== null && panel !== 'chat' && panel !== 'comments') ||
      environment.overlayOpen('chat')
    )
      return false;
    if (ensureDiscussion && !snapshot.binding?.discussion) {
      void ensureDiscussion();
      return true;
    }
    const insertMention = panel !== 'chat';
    if (insertMention)
      chatOpener.current =
        document.activeElement instanceof HTMLElement && document.activeElement !== document.body
          ? document.activeElement
          : null;
    openChat(
      !discussionBlocked && !recoveryRequired && !chatBusy.current
        ? { id: crypto.randomUUID(), insertMention }
        : undefined,
    );
    return true;
  };
  escapeAnnotation.current = () => {
    // Chat closes during a send like an anchored window: its composer stays mounted and keeps the
    // send (#5870).
    if (panel === 'chat') closeChat();
    else if (panel === 'resources') close();
    // A selection's window leads Comments (#7026): Escape anywhere in it puts it away and returns to
    // the page first; the next one closes the panel.
    else if (annotationRef.current) closeRef.current(true);
    else if (panel === 'comments') {
      // A thread's view goes back to the list first (#7089); the list's Escape closes the panel.
      if (statusBusy.current) return;
      if (fromCard) backToList();
      else closeComments();
    } else if (selectionRequested) setSelectionMode(false);
  };
  toggleSelectionMode.current = () => {
    if (!canPickElement) return;
    // A Design page with no discussion page yet makes it first; select again once it opens.
    if (ensureDiscussion && !snapshot.binding?.discussion) void ensureDiscussion();
    else setSelectionMode((enabled) => !enabled);
  };
  useEffect(() => {
    renderer.current?.selectionMode(selectionMode);
  }, [selectionMode]);
  /** Reports a block, or text in it, as the selection, placed at `rect` (#6449, #6611). */
  const selectBlock = (value: string | undefined, block: HTMLElement, rect: DOMRect) => {
    const surface = host.current?.parentElement;
    const id = block.dataset.blockId;
    const quote = blockQuoteOf(value);
    if (!surface || !id) return false;
    const bounds = surface.getBoundingClientRect();
    onSelection(
      { block: id, ...(quote && { quote }) },
      {
        x: rect.left - bounds.left,
        y: rect.top - bounds.top,
        width: rect.width,
        height: rect.height,
      },
    );
    return true;
  };
  const selectBlockRef = useRef(selectBlock);
  selectBlockRef.current = selectBlock;
  // The text a block selection quotes, and the whole-block annotations from Comment actions, which
  // title their window "Annotate the block"; a text selection's says "Annotate the selection".
  const blockQuote = useRef<Range | null>(null);
  const wholeBlocks = useRef(new Set<string>());
  /** Takes the words that are selected now, if there are any. */
  const readWords = useRef<() => void>(undefined);
  // A block page's text is its editor, in the parent document: a text selection in one block
  // offers the same Annotate control an HTML page's selection does, without Selection mode (#6611).
  useEffect(() => {
    if (!blockPage || !canSelect) return;
    let reported = false;
    blockQuote.current = null;
    const read = () => {
      const words = selectedWords(structuredStage.current);
      if (!words) return false;
      const { block, range } = words;
      reported = selectBlockRef.current(range.toString(), block, range.getBoundingClientRect());
      if (reported) blockQuote.current = range;
      return true;
    };
    readWords.current = read;
    const change = () => {
      // An open window moves focus to its composer; that is not a new selection.
      if (annotationRef.current || document.activeElement?.closest('.selection-control')) return;
      if (!read() && reported) {
        reported = false;
        onSelection(null, null);
      }
    };
    document.addEventListener('selectionchange', change);
    return () => {
      document.removeEventListener('selectionchange', change);
      readWords.current = undefined;
      if (reported) onSelection(null, null);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- onSelection only sets state
  }, [blockPage, canSelect, annotationRef]);
  // A block page's window closing (sent, or dismissed) leaves no text selected: the Annotate control
  // leaves with it instead of staying over the page where the selection was (#6636).
  const annotating = !!annotation;
  useEffect(() => {
    if (!blockPage || annotating || !currentSelector.current) return;
    const selection = document.getSelection();
    const anchor = selection?.anchorNode;
    if (selection && !selection.isCollapsed && anchor && structuredStage.current?.contains(anchor))
      return;
    onSelection(null, null);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- onSelection only sets state
  }, [blockPage, annotating]);
  // The composer takes focus from the editor, which drops the selection; a decoration keeps the
  // quoted text marked while its window is open, as an HTML page's frame keeps its selection.
  const quoting = !!annotation && blockPage;
  useEffect(
    () => (quoting ? markQuote(blockQuote.current) : undefined),
    [quoting, annotation?.key],
  );
  useEffect(() => {
    const key = (event: KeyboardEvent) => {
      const target = event.target;
      const editing =
        target instanceof HTMLElement &&
        (target.isContentEditable || !!target.closest('input,textarea,select,[role="textbox"]'));
      if (
        !event.isTrusted ||
        // The page that was left stays mounted, not drawn, while the next one loads (#8815).
        !host.current?.parentElement?.getClientRects().length ||
        quickSwitcherOwner.current?.open ||
        event.defaultPrevented ||
        editing ||
        event.repeat ||
        event.isComposing ||
        event.keyCode === 229 ||
        (event.code !== 'KeyC' && event.key !== 'Escape' && event.key !== '@') ||
        event.altKey ||
        event.ctrlKey ||
        event.metaKey ||
        (event.shiftKey && event.key !== '@') ||
        (event.code === 'KeyC' && !canPickElement)
      )
        return;
      if (event.key === '@') {
        if (activateChat.current()) event.preventDefault();
        return;
      }
      if (
        event.key === 'Escape' &&
        !panelsRef.current.panel &&
        !annotationRef.current &&
        !selectionRequested
      )
        return;
      event.preventDefault();
      if (event.key === 'Escape') escapeAnnotation.current();
      else if (!selectionMode && currentSelector.current && currentRectangle.current) annotate();
      else toggleSelectionMode.current();
    };
    document.addEventListener('keydown', key);
    return () => document.removeEventListener('keydown', key);
  }, [
    canPickElement,
    selectionMode,
    selectionRequested,
    annotate,
    annotationRef,
    currentSelector,
    currentRectangle,
  ]);
  const { read: readingHint, anchor } = search;
  const {
    readings,
    inlineSlots,
    reviewLayer,
    readingLayer,
    questionLayer,
    onQuestionAnchors,
    onReadingAnchors,
  } = usePageLayers({
    snapshot,
    view,
    binding,
    renderer,
    host,
    state,
    contentRevision,
    discussionBlocked,
    statusCoordinator,
    connectionPresentation,
    readingHint: space ? readingHint : undefined,
  });
  const editLockLayer = useEditLockLayer({
    page: snapshot.id,
    view,
    agents,
    renderer,
    host,
    toolbar,
    state,
    contentRevision,
    admitted: !discussionPending && !liveError && !archived,
    drawsBlocks: true,
  });
  // The layer outlives the last lock: it tells who waited, and marks what changed.
  const blockLocksSeen = useRef<string>(undefined);
  if (editLockLayer.blockLocks.length) blockLocksSeen.current = snapshot.id;
  const changedLocked = useRef(new Map<string, string>());
  const lockedBlocks = useMemo(
    () => new Set(editLockLayer.blockLocks.flatMap((lock) => lock.blocks)),
    [editLockLayer.blockLocks],
  );
  const shownRelease = useContext(ShownReleaseContext);
  const designSystems = useMemo(
    () => pageDesignSystems(transport, shownRelease),
    [transport, shownRelease],
  );
  // An image block reads its attachments as an HTML page's images do: this page's verified list and
  // its attachment binding (#6005 image step).
  const imageBinding = snapshot.binding?.files?.attachments;
  const referencesEnabled =
    !!space &&
    !!transport.management &&
    !embedded &&
    !design &&
    !liveError &&
    view.pageType === 'blocks' &&
    snapshot.binding?.canMetadata?.() === true;
  const [reference, setReference] = useState<{
    source: string;
    binding: PageSnapshot['binding'];
    target: TicketTarget;
  }>();
  const referenceBase = useCallback(() => (publicEntry() ? entryMount().href : location.href), []);
  const previewReference = useCallback(
    (target: TicketTarget) => {
      setReference({ source: snapshot.id, binding: snapshot.binding, target });
      show('reference');
    },
    [show, snapshot.id, snapshot.binding],
  );
  const needsWorkNumbers = useMemo(
    () =>
      referencesEnabled &&
      Object.values(view.blocks ?? {}).some(
        (block) =>
          block.deleted === undefined &&
          block.type !== 'code' &&
          (mayContainWorkNumber(block.text?.s ?? '') ||
            Object.values(block.cells ?? {}).some((cell) => mayContainWorkNumber(cell.s))),
      ),
    [referencesEnabled, view.blocks],
  );
  const referenceLinks = useTicketLinks({
    enabled: referencesEnabled,
    needsWorkNumbers,
    transport,
    space,
    repository: snapshot.ticketRepository,
    routing,
    base: referenceBase,
    preview: previewReference,
  });
  const activeReference =
    referencesEnabled &&
    panel === 'reference' &&
    reference?.source === snapshot.id &&
    reference.binding === snapshot.binding
      ? reference.target
      : undefined;

  // The one gate for every image the page reads, in its blocks (#6976) and in its frame (#7402):
  // nothing is read until this binding's own view says its attachments are ready.
  const imageSource = useMemo(
    () => ({
      binding: imageBinding,
      descriptors: view.attachments ?? [],
      ready:
        viewBinding === snapshot.binding &&
        !liveError &&
        (view.attachmentsReady ?? !discussionPending),
    }),
    [
      discussionPending,
      imageBinding,
      liveError,
      snapshot.binding,
      view.attachments,
      view.attachmentsReady,
      viewBinding,
    ],
  );
  const mountMockup = useMockupMount(designSystems, requestPageLink, imageSource);
  const { pageViewSource, workSource } = useBlockSources(transport, space, routing, binding, view);
  // The @ picker's other pages (#6208): the same gated page list, and one page opened on choice.
  const atPages = useMemo(() => {
    if (!pageViewSource) return undefined;
    const admitted = () => binding.current?.ownerOnlyContent?.() === true;
    return mentionPages(pageViewSource, (id, signal) => transport.page(id, signal), admitted);
  }, [pageViewSource, transport]);
  const taskCheckbox = useTaskCheckbox(view, snapshot.binding);
  const openFromMarker = (id: string) => {
    const thread = latest.current.threads?.find(
      (value) => `${value.ref.writer}:${value.threadId}` === id && !value.deleted,
    );
    if (!thread) return;
    if (panelsRef.current.panel !== 'comments') discussionMarkerOpener.current = id;
    openReferenced.current(thread.ref);
  };
  const openListFromMarker = (id: string) => {
    if (panelsRef.current.panel !== 'comments') discussionMarkerOpener.current = id;
    if (annotationRef.current) closeRef.current(false);
    panelsRef.current.showList();
  };
  const {
    resolved: frameResolved,
    anchorsChecked: frameAnchorsChecked,
    anchorPlaces,
    pageScheme,
    missingAnchor,
    outline: frameOutline,
    rendererMounts,
  } = usePageRenderer({
    snapshot,
    view,
    endedError,
    host,
    renderer,
    setState,
    toolbar,
    workBandSize,
    // A phone's bar of page tools runs along the window's bottom (#7026).
    viewportBottom: () => {
      const bar = document.querySelector('.tmt-side-rail')?.getBoundingClientRect();
      return bar && bar.top > innerHeight / 2 ? Math.max(0, innerHeight - bar.top) : 0;
    },
    // The FAB group and its margin, measured from the window's bottom.
    // A page of blocks finds its own block from the link (#6749); the HTML renderer never looks
    // for it as a passage.
    anchor: view.pageType === 'blocks' ? undefined : anchor,
    layers: {
      onEditLocks: editLockLayer.onEditLocks,
      onSlots: inlineSlots.onSlots,
      onQuestions: onQuestionAnchors,
      onReadings: onReadingAnchors,
    },
    resetPageLinks,
    requestPageLink,
    onContentApplied: () => setContentRevision((count) => count + 1),
    designSystem: designSystems,
    pageView: pageViewSource,
    workBundle: workSource,
    images: imageSource,
    handlers: {
      onTaskCheckbox: taskCheckbox.nominate,
      onSelection,
      onContentClick,
      onAnnotate: annotate,
      onToggleSelectionMode: () => toggleSelectionMode.current(),
      onKey: (key) => {
        if (quickSwitcherOwner.current?.open) return;
        if (key === 'Escape') escapeAnnotation.current();
        else if (key === '@') activateChat.current();
        else quickSwitcherOwner.current?.activate();
      },
      onOpenThread: openFromMarker,
      onOpenList: openListFromMarker,
      onAttachmentDownload: (id) => attachmentDownload.request(id),
      onImageDownload: (image) => attachmentDownload.requestImage(image),
    },
  });
  const htmlHeadings = useMemo(
    () =>
      (frameOutline?.entries ?? []).map((entry, index) => ({
        id: String(index),
        title: entry.text,
        level: entry.level,
      })),
    [frameOutline],
  );
  const hasHtmlOutline = htmlHeadings.length >= 3;
  // A phone's outline is a bar above the page: its space is there before the frame names the
  // headings, so the page does not move down when they arrive (#9003, #9038).
  const outlineComing = useMemo(
    () => view.pageType !== 'blocks' && (view.source.match(/<h[23][\s>]/giu)?.length ?? 0) >= 3,
    [view.pageType, view.source],
  );
  const htmlSections = useMemo(
    () => htmlOutlineSections(view.workFacts?.sections ?? [], htmlHeadings),
    [view.workFacts?.sections, htmlHeadings],
  );
  // Each comment thread's to-do (#6474): the line under an Ask's comment.
  const askTodos = useMemo(
    () => askTodoProgress(view.blocks, view.todoNumbers, view.asks ?? []),
    [view.blocks, view.todoNumbers, view.asks],
  );
  const htmlOutline = useRef<HTMLDivElement>(null);
  const [htmlOutlineHeight, setHtmlOutlineHeight] = useState(0);
  useEffect(() => {
    const node = htmlOutline.current;
    if (!node) {
      setHtmlOutlineHeight(0);
      return;
    }
    const measure = () => setHtmlOutlineHeight(node.offsetHeight);
    const observer = new ResizeObserver(measure);
    observer.observe(node);
    measure();
    return () => observer.disconnect();
  }, [hasHtmlOutline, view.pageType, design]);
  const locateHtmlHeading = useCallback(
    (id: string) => {
      const index = Number(id);
      const entry = frameOutline?.entries[index];
      const frame = host.current?.querySelector('iframe');
      if (!entry || !frame || !frameOutline) return undefined;
      const version = frameOutline.snapshot;
      return {
        top: () => {
          const frameTop = frame.getBoundingClientRect().top;
          const barBottom = toolbar.current?.getBoundingClientRect().bottom ?? 0;
          // In the bounded inner-scroll mode the frame can begin below the bar. Its own top,
          // rather than the bar, is then the first position an internally scrolled heading reaches.
          const lead = frame.dataset.scrollMode === 'frame' ? Math.max(0, frameTop - barBottom) : 0;
          return frameTop + entry.top - lead;
        },
        scrollTo: () => renderer.current?.scrollOutline(version, index),
      };
    },
    [frameOutline, host, renderer],
  );
  const locateStructuredHeading = useCallback((id: string) => {
    // Asked anew each time: a heading that waits for its turn is drawn in the meantime (#9038).
    const top = () =>
      structuredStage.current
        ?.querySelector(`[data-block-id="${CSS.escape(id)}"]`)
        ?.getBoundingClientRect().top ?? laterTop(id);
    const found = top();
    if (found === undefined) return undefined;
    return {
      top: () => top() ?? found,
      scrollTo: (keyboard: boolean) => {
        const node = blockNode(structuredStage.current, id);
        node?.scrollIntoView({ block: 'start', behavior: 'instant' });
        if (keyboard) node?.focus({ preventScroll: true });
      },
      // A block that changes its height changes the stage's; anything else above the stage changes
      // the page's.
      watch: (changed: () => void) => {
        const stage = structuredStage.current;
        if (!stage) return () => {};
        const observer = new ResizeObserver(changed);
        observer.observe(stage);
        observer.observe(document.body);
        return () => observer.disconnect();
      },
    };
  }, []);
  const [htmlCanvasWidth, setHtmlCanvasWidth] = useState(0);
  const [htmlStripFits, setHtmlStripFits] = useState(false);
  // The workspace and side rail both attach through callback refs. In their next commit the
  // rail's layout effect reserves its lane before this parent measures the workspace (#7523).
  const [workspace, setWorkspace] = useState<HTMLDivElement | null>(null);
  // What the page decides from its width, read again before it is drawn beside a panel (#8816).
  const widthReaders = useRef(new Set<() => void>());
  const pushPage = usePanelPush(workspace, toolbar, widthReaders, renderer);
  const [structuredPinFits, setStructuredPinFits] = useState(false);
  // The title eases between outline lanes only once the first lane is set (#7519).
  // Another page starts over, as the document tabs keep this view from page to page (#8723).
  const [pinSettled, setPinSettled] = useState<string>();
  // Measured before the first paint: the outline opens pinned or in its strip, never moving there.
  useLayoutEffect(() => {
    if (!workspace) return;
    const kind = embedded ? 'structured-embedded' : 'structured-shell';
    const measure = () => setStructuredPinFits(pinnedOutlineFits(workspace.clientWidth, kind));
    const observer = new ResizeObserver(measure);
    const readers = widthReaders.current;
    observer.observe(workspace);
    readers.add(measure);
    measure();
    // Reading the width styles the title in the strip's lane before the measured lane lands. The
    // title's transition starts a frame after that first lane has been drawn, so the correction is
    // instant and only later outline changes animate.
    let frame = requestAnimationFrame(() => {
      frame = requestAnimationFrame(() => setPinSettled(snapshot.id));
    });
    return () => {
      cancelAnimationFrame(frame);
      observer.disconnect();
      readers.delete(measure);
    };
  }, [embedded, snapshot.id, workspace]);
  useLayoutEffect(() => {
    const canvas = host.current?.parentElement;
    if (!canvas) return;
    // The canvas does not shrink when the frame makes room for the outline.
    const measure = () => {
      const railWidth = parseFloat(
        getComputedStyle(canvas).getPropertyValue('--tmt-ui-side-rail-width'),
      );
      setHtmlCanvasWidth(canvas.clientWidth);
      setHtmlStripFits(htmlOutlineStripFits(canvas.clientWidth, railWidth));
    };
    const observer = new ResizeObserver(measure);
    const readers = widthReaders.current;
    observer.observe(canvas);
    readers.add(measure);
    measure();
    return () => {
      observer.disconnect();
      readers.delete(measure);
    };
  }, [host]);
  // A page without Colab's column is a sheet with its outline in the space at its left (#9003).
  const sheet = view.pageType !== 'blocks' && !framedLayout(view.layout);
  const sheetStrip = useMedia('(min-width: 901px)');
  const htmlOutlineAtEdge = sheet
    ? sheetStrip
    : railCollapsed && view.layout === 'column' && wideOutline && htmlStripFits;
  // Resolving hides the margin marker; Reopen restores it. Resolved history stays in Comments.
  // A reply or a status change elsewhere leaves this list as it was, so the document is not told
  // to highlight again.
  const highlights = useRef<readonly { id: string; selector: QuoteSelector; ordinal: number }[]>(
    [],
  );
  highlights.current = shareView(
    highlights.current,
    (view.threads ?? []).flatMap((thread) =>
      isStatusThread(thread) && !thread.resolved && thread.anchor && !('block' in thread.anchor)
        ? [
            {
              id: `${thread.ref.writer}:${thread.threadId}`,
              selector: thread.anchor,
              ordinal: numbers.get(`${thread.ref.writer}:${thread.threadId}`)!,
            },
          ]
        : [],
    ),
  );
  const anchoredThreads = highlights.current,
    threadTotal = numbers.size;
  // Structured pages do not have an author frame. Resolve only unambiguous quotes against their
  // visible block text, so a repeated passage never points to the wrong block.
  const structuredBlocks = useMemo(
    () => (view.pageType === 'blocks' && view.blocks ? blockTree(view.blocks).tree.flat() : []),
    [view.pageType, view.blocks],
  );
  useEffect(() => {
    const anchor = annotationRef.current?.selector;
    if (!anchor || !('block' in anchor) || !view.blocks?.[anchor.block]?.deleted) return;
    closeRef.current(true);
    showTemplateToast(text.blockDelete.remote);
  }, [view.blocks, annotationRef, closeRef, showTemplateToast]);
  // A structured page counts its sections from the blocks it holds (#6687): a checked to-do or an
  // answered question shows at once, here and in another browser; an HTML page's come from the
  // serve, which reads its source.
  // The editor's drawn page includes this tab's changes still on their way to the serve.
  const [drawnBlocks, setDrawnBlocks] = useState<readonly BlockRecord[]>();
  const [removedOpen, setRemovedOpen] = useState(false);
  // The page's own status (its bar chip, details and band): on a page of blocks, the outline marks
  // the waiting questions, so the status names the rest of the work (#6997).
  const ownFacts = useMemo(
    () =>
      view.workFacts?.ownState
        ? { ...view.workFacts, state: view.workFacts.ownState }
        : view.workFacts,
    [view.workFacts],
  );
  // A question block waits while its registered question has no answer (#6997). Keyed by the IDs, so
  // the set (and the sections counted from it) changes only when an answer does.
  const verifiedQuestions = verifiedQuestionStates(view);
  const waitingKey = (verifiedQuestions ?? [])
    .filter((question) => question.state === 'open')
    .map((question) => question.id)
    .join('\n');
  const waitingQuestions = useMemo(
    () => new Set(waitingKey ? waitingKey.split('\n') : []),
    [waitingKey],
  );
  // The flat shell takes the block identity only after its heading has scrolled above the bar.
  const [headingInView, setHeadingInView] = useState(true);
  const [scrolled, setScrolled] = useState(false);
  // Any page that scrolls the window passes its content under the bare bar (Ben, 12-02).
  useLayoutEffect(() => {
    const update = () => setScrolled(window.scrollY > 0);
    update();
    window.addEventListener('scroll', update, { passive: true });
    return () => window.removeEventListener('scroll', update);
  }, []);
  useEffect(() => {
    const heading = workspace?.querySelector<HTMLElement>('.page-mobile-title h1');
    if (!heading) {
      setHeadingInView(false);
      return;
    }
    const top = Math.round(toolbar.current?.getBoundingClientRect().bottom ?? 0);
    const observer = new IntersectionObserver(
      ([entry]) =>
        setHeadingInView(pageHead ? entry!.boundingClientRect.bottom > top : entry!.isIntersecting),
      { rootMargin: `-${top}px 0px 0px 0px` },
    );
    observer.observe(heading);
    return () => observer.disconnect();
  }, [workspace, snapshot.id, view.title, renaming, pageHead]);
  // The page summary counts its to-dos from the visible block projection.
  const pageTodos = useMemo(
    () => (view.pageType === 'blocks' ? pageTodoCount(drawnBlocks ?? structuredBlocks) : undefined),
    [view.pageType, drawnBlocks, structuredBlocks],
  );
  const todoGroups = useMemo(
    () => (view.pageType === 'blocks' ? pageTodoGroups(drawnBlocks ?? structuredBlocks) : []),
    [view.pageType, drawnBlocks, structuredBlocks],
  );
  const pageSections = useMemo(
    () =>
      view.pageType === 'blocks'
        ? liveSections(drawnBlocks ?? structuredBlocks, view.workFacts?.sections, waitingQuestions)
        : view.workFacts?.sections,
    [view.pageType, drawnBlocks, structuredBlocks, view.workFacts?.sections, waitingQuestions],
  );
  const sectionsById = useMemo(
    () => new Map((pageSections ?? []).map((section) => [section.id, section])),
    [pageSections],
  );
  const [outlineAgents, setOutlineAgents] = useState<ReadonlyMap<string, OutlineAgent>>();
  const outlineHeadings = useMemo(
    () =>
      structuredBlocks.flatMap((block) =>
        block.type === 'heading' && block.text?.trim()
          ? [
              {
                id: block.id,
                title: block.text.trim(),
                level: block.props.level === 3 ? 3 : 2,
                ...(isTopic(block) && { topic: true }),
              },
            ]
          : [],
      ),
    [structuredBlocks],
  );
  // Display-only counts for headings past liveSections's 64-section contract cap (#7108).
  const outlineExtraCounts = useMemo(
    () =>
      view.pageType === 'blocks'
        ? outlineSectionCounts(drawnBlocks ?? structuredBlocks)
        : undefined,
    [view.pageType, drawnBlocks, structuredBlocks],
  );
  // The To-dos tab names each heading's progress as the page outline does (#7157): one count.
  const todoCounts = useMemo(
    () => sectionCountLabels(sectionsById.values(), outlineExtraCounts ?? []),
    [sectionsById, outlineExtraCounts],
  );
  const blockDeepLink = useCallback(
    (block: string) => {
      const anchor = `block-${block}`;
      const number = snapshot.workNumber && workNumber(snapshot.workNumber);
      // Inside the app a numbered page's link names its number (#7677), as the address bar does.
      const href =
        number && inShell()
          ? `${shortLocation(number, true)}?${new URLSearchParams({ anchor })}`
          : routing.pageHref(snapshot.id, { anchor });
      return new URL(href, new URL(window.location.pathname, window.location.origin)).href;
    },
    [routing, snapshot.id, snapshot.workNumber],
  );
  const blockPageHref = useMemo(() => pageBlockHref(routing), [routing]);
  const copyBlockLink = useCallback(
    async (block: string) => {
      try {
        await navigator.clipboard.writeText(blockDeepLink(block));
        showTemplateToast(text.blockActions.linkCopied);
      } catch {
        showTemplateToast(text.blockActions.linkCopyFailed);
      }
    },
    [blockDeepLink, showTemplateToast],
  );
  const copyTopicReference = useCallback(
    async (block: string) => {
      try {
        await navigator.clipboard.writeText(`colab://block/${snapshot.id}/${block}`);
        showTemplateToast(text.topic.referenceCopied);
      } catch {
        showTemplateToast(text.blockActions.linkCopyFailed);
      }
    },
    [snapshot.id, showTemplateToast],
  );
  const { otherTopics, readOtherTopics, settledPages, catalogue, readCatalogue } =
    useCrossPageTopics(atPages, snapshot.id);
  // A copy this tab is still recording is no unconfirmed message; read again as sends settle.
  useSyncExternalStore(sendCopies.subscribe, sendCopies.revision);
  // Before the notice is read or drawn: a message that did arrive needs no copy any more (#9419).
  useLayoutEffect(() => {
    if (!draftsReady || discussionPending || !view.threads) return;
    const threads = onWorkChat ? [...view.threads, ...onWorkChat.threads] : view.threads;
    for (const key of arrivedCopies(drafts.current, threads)) discardDraft(key);
  });
  // While the discussion loads nobody can tell yet, so nothing is said that is taken back.
  const copiesRead = draftsReady && (!discussionPending || !!liveError);
  const unconfirmedComments =
    copiesRead && panel !== 'comments' ? unconfirmedDrafts(drafts.current, 'comment') : [];
  // Chat's unconfirmed and failed sends, counted on its button (#7544). A failed send in this tab
  // keeps its copy in the store, not in the page's drafts, so it counts once.
  const chatProblems = Math.max(
    copiesRead ? unconfirmedDrafts(drafts.current, 'chat').length : 0,
    chatUnsent ? 1 : 0,
  );
  const replyBlockScope = useMemo(() => {
    const localBlocks = view.pageType === 'blocks' && view.blocks;
    if (!localBlocks && !readOtherTopics) return undefined;
    return {
      pageId: snapshot.id,
      blocks: new Map(structuredBlocks.map((block) => [block.id, block])),
      ...(localBlocks
        ? {
            rowIds: new Set(
              Object.keys(localBlocks).filter((id) => localBlocks[id].type === 'row'),
            ),
            hrefForBlock: blockDeepLink,
          }
        : { localBlocks: false as const }),
      otherTopics,
      settledPages,
      readOtherTopics,
      openOtherTopic: (page: string, block: string) =>
        routing.open(`/pages/${page}`, `block-${block}`),
    };
  }, [
    snapshot.id,
    structuredBlocks,
    view.pageType,
    view.blocks,
    blockDeepLink,
    otherTopics,
    settledPages,
    readOtherTopics,
    routing,
  ]);
  const replyBlocks = useReplyBlockSource(replyBlockScope);
  // #7354: the pages a Chat or comment citation may name, on every page kind: the list the space
  // home last loaded, and this page by its current title and icon. Any other ID stays text.
  const listedPages = useSyncExternalStore(onRememberedPages, () =>
    rememberedPages(transport, space),
  );
  // The remotes this browser registered in Remote, read without creating or changing that store:
  // their Colab links become chips named by alias, opened through the bar (#7354).
  const [registeredRemotes, setRegisteredRemotes] = useState<ReadonlyMap<string, string>>();
  useEffect(() => {
    let current = true;
    void registeredDoors().then((doors) => {
      const remotes = new Map<string, string>();
      for (const { alias, origin } of doors)
        if (origin !== location.origin && !remotes.has(origin)) remotes.set(origin, alias);
      if (current) setRegisteredRemotes(remotes);
    });
    return () => {
      current = false;
    };
  }, [snapshot.id]);
  const replyPageScope = useMemo(() => {
    const pages = new Map<string, { title: string; icon?: string }>();
    for (const page of listedPages ?? [])
      pages.set(page.id, {
        title: page.titleMissing ? text.unknownPageTitle : page.title,
        ...(page.summary?.icon ? { icon: page.summary.icon } : {}),
      });
    pages.set(snapshot.id, {
      title: view.title || snapshot.title || text.unknownPageTitle,
      ...(view.icon ? { icon: view.icon } : {}),
    });
    return {
      pages,
      catalogue,
      readCatalogue,
      // A cited page is linked by its work number when the owner's list knows one (#7677).
      hrefForPage: (id: string) =>
        shortLocation(
          workNumber(
            (id === snapshot.id ? snapshot.workNumber : undefined) ??
              listedPages?.find((page) => page.id === id)?.workNumber ??
              '',
          ) ?? id,
          inShell(),
        ),
      remotes: registeredRemotes,
      openOutside: (href: string, trigger: HTMLElement) =>
        requestPageLink(
          { type: 'colab.render.link', renderId: crypto.randomUUID(), href, newTab: true },
          true,
          trigger,
        ),
    };
  }, [
    listedPages,
    snapshot.id,
    snapshot.title,
    snapshot.workNumber,
    view.title,
    view.icon,
    registeredRemotes,
    requestPageLink,
    catalogue,
    readCatalogue,
  ]);
  // A block anchor whose block the page deleted (#6725) or has since purged (#8101); HTML anchors
  // are never gone.
  const anchorGone = (anchor: ThreadAnchor) => {
    if (view.pageType !== 'blocks' || !('block' in anchor) || !view.blocks) return false;
    const block = view.blocks[anchor.block];
    return !block || block.deleted !== undefined;
  };
  function commentRecovery(key: string) {
    const stored = drafts.current.get(key);
    if (!stored?.destination || archived || discussionPending || discussionBlocked) return;
    const { destination: target, ...edit } = stored;
    if ('writer' in target) {
      const thread = view.threads?.find(
        (candidate) => candidate.ref.writer === target.writer && candidate.threadId === target.id,
      );
      if (!thread || thread.deleted || isChatThread(thread)) return;
      const targetKey = threadKey(thread);
      const previous = drafts.current.get(targetKey);
      if (previous?.value.trim() && previous.value !== edit.value) return;
      return { edit, targetKey, thread };
    }
    if (anchorGone(target)) return;
    const targetKey = JSON.stringify(target);
    const previous = drafts.current.get(targetKey);
    if (previous && previous.value !== edit.value) return;
    return { edit, targetKey };
  }

  const blockAnchors = useMemo(() => {
    const found = new Map<string, StructuredAnnotation[]>();
    if (view.pageType !== 'blocks' || !view.blocks) return found;
    for (const thread of view.threads ?? []) {
      if (thread.deleted || isChatThread(thread) || !thread.anchor) continue;
      const blockId = locateBlockAnchor(structuredBlocks, thread.anchor);
      if (!blockId) continue;
      const id = `${thread.ref.writer}:${thread.threadId}`;
      const ordinal = numbers.get(id);
      if (ordinal === undefined) continue;
      const list = found.get(blockId) ?? [];
      list.push({ id, ordinal, open: !thread.resolved, quote: anchorQuote(thread.anchor) });
      found.set(blockId, list);
    }
    return found;
  }, [structuredBlocks, numbers, view.blocks, view.pageType, view.threads]);
  const resolved =
    view.pageType === 'blocks'
      ? [...blockAnchors.values()].flatMap((items) => items.map((item) => item.id))
      : frameResolved;
  const anchorsChecked = view.pageType === 'blocks' ? !!view.blocks : frameAnchorsChecked;
  const referenceEntries = useRef<readonly { id: string; number: number; excerpt: string }[]>([]);
  referenceEntries.current = shareView(
    referenceEntries.current,
    (view.threads ?? []).flatMap((thread) => {
      if (thread.deleted || isChatThread(thread) || !thread.anchor) return [];
      const id = `${thread.ref.writer}:${thread.ref.id}`;
      const number = numbers.get(id);
      return number === undefined
        ? []
        : [
            {
              id,
              number,
              excerpt: [
                ...(anchorQuote(thread.anchor)?.exact ?? text.block).replace(/\s+/gu, ' ').trim(),
              ]
                .slice(0, 80)
                .join(''),
            },
          ];
    }),
  );
  const admittedReferences = referenceEntries.current;
  useEffect(() => {
    if (state !== 'ready') return;
    renderer.current?.threadReferences([...admittedReferences]);
  }, [state, contentRevision, admittedReferences]);
  // A template's rules show above its blocks only to someone who may edit the page (#6333).
  const showRules = !!view.template && !!snapshot.binding?.canMetadata?.() && !archived;
  useEffect(() => {
    if (state !== 'ready') return;
    renderer.current?.templateRules(showRules);
  }, [state, contentRevision, showRules]);
  // A resolved thread leaves the marker set, but while its Discussion view is open the page keeps a
  // quiet mark on its passage, so the person can see and scroll to what it was about.
  const quietCandidate =
    discussedThread && activeThread !== null
      ? (view.threads ?? []).find(
          (thread) =>
            !isChatThread(thread) &&
            `${thread.ref.writer}:${thread.threadId}` === activeThread &&
            thread.resolved &&
            !thread.deleted &&
            thread.anchor,
        )
      : undefined;
  const quietRef = useRef<{ id: string; selector: QuoteSelector } | undefined>(undefined);
  quietRef.current = shareView(
    quietRef.current,
    quietCandidate?.anchor && !('block' in quietCandidate.anchor)
      ? { id: activeThread!, selector: quietCandidate.anchor }
      : undefined,
  );
  const quietThread = quietRef.current;
  // An in-place edit resolves the frame's current highlight request as part of applying
  // the source. Sending it again on acknowledgement clears those resolved anchors and
  // repeats matching on the large page. A new frame still needs the current request.
  useEffect(() => {
    if (state !== 'ready') return;
    renderer.current?.highlight(
      anchoredThreads as { id: string; selector: QuoteSelector; ordinal: number }[],
      anchorQuote(annotation?.selector),
      threadTotal,
      quietThread,
      unsentHighlights,
    );
  }, [
    state,
    rendererMounts,
    anchoredThreads,
    annotation,
    threadTotal,
    quietThread,
    unsentHighlights,
  ]);
  // The selected Discussion marks its passage as soon as the renderer has the anchor.
  const openThreadId = discussedThread ? activeThread : null;
  useEffect(() => {
    if (state !== 'ready') return;
    renderer.current?.select(openThreadId);
  }, [state, rendererMounts, anchoredThreads, openThreadId]);
  // A modal drawer makes the page-level card inert, so an ended connection also speaks in the
  // drawer: the same sentence and action under its header. A reconnecting page says so only in its
  // bar (#6795).
  const endedNotice = endedError && (
    <div className="drawer-recovery" role="status" data-tone={endedPresentation?.state}>
      <span className="drawer-recovery-state">
        <span aria-hidden="true">
          {endedPresentation?.state === 'inactive' ? '○ ' : `${FAILED_MARK} `}
        </span>
        {text.blocked}
      </span>
      <EndedBody
        error={endedError}
        action={endedAction}
        compact
        kept={keptDrafts}
        ownerKept={ownerKept}
        draftCopy={draftCopy}
      />
      <EndedLink action={endedAction} />
    </div>
  );
  const notificationScope = JSON.stringify([
    space ?? '',
    snapshot.id,
    snapshot.binding?.discussion?.deviceId ?? '',
  ]);
  const notificationClassification = { questionThreads: questionLayer.notificationThreads };
  const chatScope = snapshot.binding?.discussion?.scope;
  const notifications = useReplyNotifications({
    pageKey: notificationScope,
    observer: replyObserver,
    sources: view,
    deviceId: snapshot.binding?.discussion?.deviceId,
    classification: notificationClassification,
    blocked: archived || !!endedError,
    chatReadingAllowed: panel === 'chat' && !quickSwitcher?.open && !recoveryRequired,
    chatScope: chatScope
      ? JSON.stringify([
          chatScope.spaceId,
          chatScope.pageId,
          chatScope.epoch,
          snapshot.binding?.discussion?.deviceId,
        ])
      : undefined,
    activate: (event) => {
      if (panel || statusBusy.current) return false;
      if (event.destination === 'Chat') {
        if (annotationRef.current) closeRef.current(false);
        openChat();
      } else if (event.destination === 'Answer') {
        return questionLayer.activateNotification(event);
      } else if (event.thread) openReferenced.current(event.thread);
      else return false;
      return true;
    },
  });
  const [resourceReveal, setResourceReveal] = useState<{ page: string; request: ReplyReveal }>();
  const resourceRequest = resourceReveal?.page === snapshot.id ? resourceReveal.request : undefined;
  useEffect(() => {
    if (!resourceRequest) return;
    const timeout = setTimeout(() => {
      setResourceReveal((current) => (current?.request === resourceRequest ? undefined : current));
    }, REPLY_REVEAL_WAIT_MS);
    return () => clearTimeout(timeout);
  }, [resourceRequest]);
  const resourceContext = useMemo(
    () => ({
      base: publicEntry() ? entryMount().href : location.href,
      space: space ?? '',
      page: snapshot.id,
      shell: inShell(),
      hrefForPage: (id: string, anchor?: string) =>
        new URL(routing.pageHref(id, anchor ? { anchor } : undefined), location.href).href,
      blockScope: replyBlockScope,
    }),
    [space, snapshot.id, replyBlockScope, routing],
  );
  const pageResources = usePageResources(view, resourceContext);
  const openResourceSource = (source: ResourceOccurrence) => {
    if (statusBusy.current) return;
    let destination: string;
    if (source.chat) {
      if (annotationRef.current) closeRef.current(false);
      openChat();
      destination = 'Chat';
    } else if (source.thread) {
      openReferenced.current(source.thread, { revealInPage: false });
      destination = threadNotificationDestination(source.thread.writer, source.thread.id);
    } else return;
    setResourceReveal({
      page: snapshot.id,
      request: { id: crypto.randomUUID(), destination, recordKey: source.recordKey },
    });
  };
  const filterLabels: Record<ThreadFilter, string> = {
    open: text.commentsViewOpen,
    needs: text.needsYouWord,
    resolved: text.commentsViewResolved,
    all: text.commentsViewAll,
  };
  const threadFilterMenu = (
    <BrowserMenu
      label={text.commentsFilter}
      triggerText={filterLabels[threadFilter]}
      disabled={changingStatus}
      items={(['open', 'needs', 'resolved', 'all'] as const).map((key) => ({
        key,
        label: filterLabels[key],
        // Each view says how many threads it holds, so a resolved thread is never out of sight.
        meta: String(
          listedThreads(view.threads ?? [], numbers, key, null, view.threadPresentations).length,
        ),
        role: 'menuitemradio' as const,
        checked: key === threadFilter,
      }))}
      // A thread's view stays while the new filter lists it on its own merits; otherwise Comments
      // shows the list (#7089). Needs you keeps a viewed thread only once it is there.
      onSelect={(filter) => {
        setThreadFilter(filter);
        if (
          activeThread !== null &&
          !listedThreads(view.threads ?? [], numbers, filter, null, view.threadPresentations).some(
            (thread) => threadKey(thread) === activeThread,
          )
        )
          setActiveThread(null);
      }}
    />
  );
  const attentionBinding = snapshot.binding?.discussion;
  const attentionScope = attentionBinding?.scope;
  const workBlocks = blockPage && view.team;
  const attentionVersions = useNeedsYouVersions(view.source, [
    ...readingLayer.items
      .filter((item) => inlineSlots.readingIds.has(item.id))
      .map((item) => ({
        ...item,
        kind: 'reading' as const,
        agents: [readings.find((reading) => reading.id === item.id)?.agent ?? ''].filter(Boolean),
      })),
    ...(workBlocks
      ? workQuestionAttention(structuredBlocks, verifiedQuestions, view.owner?.name)
      : view.questions === undefined
        ? questionLayer.navigation
        : (verifiedQuestions ?? [])
            .filter((question) => question.state === 'open' && questionLayer.attached(question.id))
            .map((question) => ({
              kind: 'answer' as const,
              version: JSON.stringify([question, questionLayer.version(question.id)]),
              state: 'unanswered' as const,
              id: question.id,
              title: question.title ?? question.id,
              agents: [question.agent?.name ?? view.owner?.name ?? ''].filter(Boolean),
            }))),
    ...reviewLayer.navigation,
  ]);
  const needsYouItems: NeedsYouCandidate[] = pendingNeedsYou(
    attentionVersions.items,
    view.questions !== undefined,
    attentionScope && attentionBinding
      ? readNeedsYouAcknowledgements(view.own ?? {}, attentionScope, attentionBinding.deviceId)
      : new Set(),
  );
  // PageProjects already loads the owner catalog on a direct visit with management access.
  // Follow that read (and its cancellation) instead of starting another for Related.
  const { pages: linkedPages } = useLinkedPages(
    transport,
    space,
    view.work,
    (pageHead && !transport.management) || panel === 'chat',
  );
  const hierarchy = usePageHierarchy({
    pages: linkedPages,
    pageId: snapshot.id,
    work: view.work,
    pageHref: (pageId) => routing.pageHref(pageId),
  });
  const links = useMemo(() => {
    if (!pageHead) return new Set<string>();
    // As in inspectQuestions, skip the whole-page parse on live edits without anchors (#5891).
    const html =
      !blockPage &&
      /<a[\s/]/i.test(view.source) &&
      new TextEncoder().encode(view.source).length <= MAX_RENDER_SOURCE_BYTES
        ? view.source
        : '';
    return documentLinks(structuredBlocks, html, resourceContext);
  }, [pageHead, blockPage, structuredBlocks, view.source, resourceContext]);
  const relatedRows = useMemo(
    () =>
      pageHead && linkedPages
        ? relatedPages(
            linkedPages,
            snapshot.id,
            hierarchy.parentPage?.id,
            hierarchy.children,
            links,
            pageResources?.active ?? [],
            resourceContext,
          )
        : [],
    [
      pageHead,
      linkedPages,
      snapshot.id,
      hierarchy.parentPage?.id,
      hierarchy.children,
      links,
      pageResources?.active,
      resourceContext,
    ],
  );
  const related = relatedRows.length > 0 && (
    <RelatedPages
      rows={relatedRows}
      pageHref={routing.pageHref}
      openPage={(id) => routing.open(`/pages/${id}`)}
    />
  );
  // A page under a team's Work page joins that page's one Chat (#7314). Its binding opens with the
  // Chat window and closes with it or the route; its unread stays the Work page's own.
  const teamChat = useMemo(
    () => (linkedPages ? nearestWorkPage(snapshot.id, linkedPages) : undefined),
    [linkedPages, snapshot.id],
  );
  const workChat = useWorkChat(transport, panel === 'chat' ? teamChat?.pageId : undefined);
  const onWorkChat = workChat?.state === 'ready' ? workChat : undefined;
  // The Work page whose Chat is shown: the one this page joined, or this page itself, as read.
  const shownWork = useMemo<WorkPageRef | undefined>(
    () =>
      onWorkChat
        ? teamChat
        : view.team
          ? { pageId: snapshot.id, team: view.team, title: view.title || snapshot.title }
          : undefined,
    [onWorkChat, teamChat, view.team, view.title, snapshot.id, snapshot.title],
  );
  const ownDevice = (onWorkChat?.discussion ?? snapshot.binding?.discussion)?.deviceId;
  const saidOn = useCallback(
    (comment: CommentView) => {
      const from = comment.fromPage;
      if (!shownWork || !from) return null;
      // Only a page still under this Work page names where it was said; fromPage is a hint. The
      // live page answers first: the Work page on screen lists its own sub-pages, and the page on
      // screen is under the Work page it joined. The owner list answers for deeper pages; it may
      // not have summarised a page yet (a fresh tab keeps nothing from before).
      const under =
        (shownWork.pageId === snapshot.id && subpages(view.work).includes(from.pageId)) ||
        (shownWork !== undefined && onWorkChat !== undefined && from.pageId === snapshot.id) ||
        (linkedPages !== undefined &&
          nearestWorkPage(from.pageId, linkedPages, shownWork) === shownWork);
      if (!under) return null;
      const said = linkedPages?.find((item) => item.id === from.pageId);
      const title = from.pageId === snapshot.id ? view.title || snapshot.title : said?.title;
      return (
        <p
          className="chat-said-on"
          data-said-on={from.pageId}
          data-own={comment.ref.writer === ownDevice || undefined}
        >
          {text.teamChat.saidOn}{' '}
          <a href={routing.pageHref(from.pageId)}>{title || from.pageId.slice(0, 8)}</a>
        </p>
      );
    },
    [
      shownWork,
      ownDevice,
      linkedPages,
      routing,
      snapshot.id,
      snapshot.title,
      view.work,
      view.title,
      onWorkChat,
    ],
  );

  // The parent link and sub-pages toggle, drawn in the bar's status details (#6652); the same
  // owner draws the Add window outside them, so the page menu's Add sub-page works while closed.
  const workBand = (dialogOnly: boolean, close?: () => void, viewer?: { defaultOpen: boolean }) => (
    <PageWorkBand
      dialogOnly={dialogOnly}
      defaultOpen={viewer?.defaultOpen}
      work={view.work}
      priority={view.priority}
      owner={view.owner}
      // A viewer's sub-pages stand alone; its parent is in the page menu.
      beforeSubpages={viewer ? undefined : hierarchy.parent}
      workFacts={ownFacts}
      blockedReason={view.blocked}
      pageState={view.state === undefined ? (view.pageState ?? 'todo') : view.state}
      binding={archived || liveError ? undefined : snapshot.binding}
      transport={transport}
      space={space}
      pageId={snapshot.id}
      title={view.title}
      pageHref={routing.pageHref}
      openPage={(id) => routing.open(`/pages/${id}`)}
      adding={dialogOnly && addingSubpage}
      addDraft={addSubpageDraft}
      onAddingChange={(open) => {
        if (!open) addSubpageDraft.current = undefined;
        // The Add window replaces the status details it was opened from.
        if (open) close?.();
        setAddingSubpage(open);
      }}
    />
  );
  const recoveryTime = transport.management ? snapshot.historyReclaimedAtMs : undefined;
  const recoveryAudit =
    recoveryTime === undefined ? undefined : text.historyReclaimedAt(localTime(recoveryTime));
  const recoveryKey = `colab:history-reclaimed:${space ?? ''}:${snapshot.id}`;
  const [dismissedRecovery, setDismissedRecovery] = useState<string>();
  const recoveryVersion = recoveryTime === undefined ? undefined : String(recoveryTime);
  let recoveryDismissed = dismissedRecovery === `${recoveryKey}:${recoveryVersion}`;
  try {
    if (recoveryVersion !== undefined)
      recoveryDismissed ||= localStorage.getItem(recoveryKey) === recoveryVersion;
  } catch {
    // This tab can still dismiss the notice when device storage is unavailable.
  }
  const workControls = !design;
  const labelPort =
    pageHead && !view.topic && !archived && !liveError ? transport.management : undefined;
  const barStatus =
    !design &&
    !transport.elsewhere &&
    showsComputedStatus(archived || liveError ? undefined : snapshot.binding);
  // Without a status chip to open, the bar offers the sub-pages alone (#6652): a chip up to the
  // phone width, then the page menu's Sub-pages (N), which opens them as a sheet.
  const viewerSubpages = workControls && !barStatus && hierarchy.hasSubpages;
  // The page's section progress beside its status (#6619): done sections over counted ones.
  const pageSectionTotals = pageSections?.length ? sectionTotals(pageSections) : undefined;
  const projectControls = (
    <PageProjects
      transport={transport}
      space={space}
      pageId={snapshot.id}
      title={view.title || snapshot.title}
      request={projects.request}
      from={projects.from}
      pinRequest={pinRequest}
      onPinState={setPin}
      onProjects={setPageProjects}
    />
  );
  // What the row under the title showed, now opened from the bar's status chip (#6652).
  const barDetails = (sheet: boolean, close: () => void) => (
    <PageStatusDetails
      facts={ownFacts}
      blocked={view.blocked}
      owner={view.owner}
      priority={view.priority}
      next={view.next}
      sections={pageSectionTotals}
      links={workBand(false, close)}
      change={
        archived || liveError
          ? undefined
          : snapshot.binding?.changeTitleMatch?.bind(snapshot.binding)
      }
      projects={sheet ? barLabels : undefined}
      onProjects={
        sheet
          ? (from) => {
              close();
              openProjects(from);
            }
          : undefined
      }
    />
  );
  // The rail's Chat and Comments buttons, and the panel's tabs, open the same way (#7026).
  const toggleResources = () => {
    if (selectionRequested) setSelectionMode(false);
    toggle('resources');
  };
  const toggleTidy = () => {
    if (selectionRequested) setSelectionMode(false);
    toggle('tidy');
  };
  const toggleChat = () => {
    if (selectionRequested) setSelectionMode(false);
    if (ensureDiscussion && !snapshot.binding?.discussion) {
      void ensureDiscussion();
      return;
    }
    if (panel !== 'chat') chatOpener.current = floatingChat.current;
    toggle('chat');
  };
  /** Comments again as it was (#7064). A thread's view that shows again is seen: like opening it,
   * this acknowledges its new status, so its New and the rail's dot clear. A selection's window
   * (`windowLeads`) or the cards (#7089) lead Comments instead, and acknowledge nothing; so does a
   * thread that left the filter meanwhile (resolved under Open), since Comments returns to its
   * cards rather than showing it. */
  function showComments(windowLeads: boolean) {
    panelsRef.current.show('comments');
    if (windowLeads || panelsRef.current.listing) return;
    const thread = listed.find((value) => threadKey(value) === panelsRef.current.activeThread);
    if (thread) snapshot.binding?.markThreadStatusSeen?.(thread.ref);
  }
  const toggleComments = () => {
    if (selectionRequested) setSelectionMode(false);
    if (panel !== 'comments') panels.remember('comments');
    discussionMarkerOpener.current = null;
    // Switching from Chat, or back to a new thread's window, keeps what Comments holds: every tab
    // stays mounted (#7064). Otherwise the rail opens Comments on its list (m3, #7089); a marker, a
    // notification or a kept draft's Open goes to a thread instead.
    if (panel === 'chat' || panel === 'resources' || (panel !== 'comments' && annotation))
      showComments(!!annotation);
    else if (panel === 'comments') toggle('comments');
    else showList();
  };
  // On an open page the archive action takes the place of the withdrawn editing controls.
  const inlineArchive = pageHead && archived;
  const lifecycleNotice = ((archived && keptKnown) || pageOperationNotice) && (
    <div className="page-lifecycle-notice">
      <BrowserNotice
        tone={pageOperationNotice?.failed ? 'blocked' : 'muted'}
        announcement={pageOperationNotice?.failed ? 'alert' : 'status'}
        stateLabel={
          pageOperationNotice?.failed
            ? text.pageList.operationFailed
            : archived
              ? text.pageList.archiveState
              : text.pageList.operationState
        }
        mark={
          pageOperationNotice?.failed ? <X aria-hidden="true" /> : <Archive aria-hidden="true" />
        }
        body={
          pageOperationNotice?.text ??
          (keptDrafts
            ? `${text.archiveAnnouncement} ${text.archivedDraftsKept}`
            : text.archiveAnnouncement)
        }
        actions={
          archived && transport.management ? (
            <BrowserAction
              type="button"
              variant="secondary"
              presentation={inlineArchive ? 'compact' : undefined}
              label={text.pageList.restoreButton}
              onActivate={() => setPageOperation('page.unarchive')}
            />
          ) : undefined
        }
      />
    </div>
  );
  const content = (
    <section
      className="page"
      style={{ '--colab-work-band-size': `${workBandSize}px` } as React.CSSProperties}
    >
      <BrowserNotifications
        pageKey={notificationScope}
        events={notifications.events}
        suspended={
          notifications.activating ||
          panel !== null ||
          notifications.modalCount > 0 ||
          recoveryRequired ||
          quickSwitcher?.open === true
        }
        isEligible={notifications.isEligible}
      />
      {!design && (
        <ColabHeader
          embedded={embedded}
          remoteMenu={false}
          remoteChip={false}
          headingSuffix={
            <>
              {view.template && (
                <span className="template-badge" data-kind="template">
                  {text.templates.templateChip}
                </span>
              )}
              {(!pageHead || viewerSubpages) && (
                <PageBarSummary
                  facts={ownFacts}
                  todos={pageTodos}
                  status={barStatus}
                  subpages={
                    viewerSubpages ? workBand(false, undefined, { defaultOpen: false }) : undefined
                  }
                  labels={pageHead ? [] : barLabels}
                  details={workControls ? barDetails : undefined}
                  onLabels={openProjects}
                  away={scrolled}
                />
              )}
            </>
          }
          barRef={toolbar}
          page
          pageRoute
          structuredPage={pageHead}
          pillAgent={
            ownerActivity
              ? { name: ownerName ?? text.pageAgent, state: ownerActivity.state }
              : ownerReading || (discussionPending && !liveError && !archived)
                ? 'reading'
                : undefined
          }
          pillSummary={
            barStatus ? { status: pageStatusIdentity(ownFacts), progress: pageTodos } : undefined
          }
          titleIcon={view.icon}
          onTitleIcon={canSetIcon && !view.topic ? setPageIcon : undefined}
          titleAway={headingInView}
          title={view.title || snapshot.title || text.unknownPageTitle}
          // The page's heading is its own title below; the bar repeats it without a second h1.
          accessibleTitle={view.title || snapshot.title || text.unknownPageTitle}
          workNumber={view.topic?.code ?? snapshot.workNumber}
          // Not live: on a phone the bar says so in the title's place (#6795).
          phoneTitle={
            recoveryRequired && !archived ? (
              transport.elsewhere ? (
                // Beside the machine's name there is room for one line of the short words (#8762).
                <span
                  style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}
                >
                  {text.reconnecting}
                </span>
              ) : (
                <>
                  <span data-mark>◐</span>
                  {blockPage ? text.reconnectingKept : text.reconnecting}
                </>
              )
            ) : undefined
          }
          remote={{ deviceName: transport.backendName }}
          status={
            <div className="page-header-meta">
              {attentionVersions.failed && <span role="status">{text.needsYouUnavailable}</span>}

              {/* The connection state is not shown (a notice below the header carries trouble); its words
                stay in the document for assistive technology and as the page's readiness signal. */}
              <span
                className={`status page-connection tmt-ui-visually-hidden ${state === 'ready' ? 'live' : ''}`}
              >
                {archived ? '○ ' : `${text[snapshot.sharing]} · `}
                <span className="status-label">{accessLabel}</span>
              </span>
              <RemoteAttention />
              {recoveryRequired && !archived && (
                // Not live, so the person is told (#6795): a page of blocks keeps their typing.
                <span className="page-attention" data-attention="reconnecting">
                  <span aria-hidden="true">◐</span>
                  <span className="page-attention-word">
                    {blockPage ? text.reconnectingKept : text.reconnecting}
                  </span>
                </span>
              )}
              {archived ? (
                <span
                  className="page-attention"
                  data-attention="archived"
                  title={text.archiveReadOnlyHint}
                >
                  <span aria-hidden="true">○</span>
                  <span className="page-attention-word">{text.archived}</span>
                </span>
              ) : (
                snapshot.sharing !== 'private' && (
                  <span className="page-attention" data-attention="shared" title={text.shared}>
                    <span aria-hidden="true">◉</span>
                    <span className="page-attention-word">{text.shared}</span>
                  </span>
                )
              )}
            </div>
          }
          actions={
            <>
              {view.template && transport.management && !archived && (
                <span className="page-use-template">
                  <BrowserAction
                    type="button"
                    variant="primary"
                    presentation="compact"
                    label={text.templates.useTemplate}
                    leadingIcon={<CopyPlus aria-hidden="true" />}
                    onActivate={() => setUsingTemplate(true)}
                  />
                </span>
              )}
            </>
          }
        />
      )}
      <BrowserDrawer
        open={manualStateOpen}
        title={text.workBand.pageState}
        panel="page-state"
        onDismiss={() => setManualStateOpen(false)}
      >
        <PageStateMenu
          binding={snapshot.binding}
          state={view.state === undefined ? view.pageState : view.state}
        />
      </BrowserDrawer>
      <TemplateDialogs
        key={`template:${snapshot.id}`}
        kind={templateDialog}
        pageId={snapshot.id}
        view={view}
        binding={snapshot.binding}
        management={transport.management}
        onDismiss={() => setTemplateDialog(null)}
        onDone={(message) => {
          setTemplateDialog(null);
          showTemplateToast(message);
        }}
      />
      <NewPageDialog
        transport={transport}
        open={usingTemplate}
        onClose={() => setUsingTemplate(false)}
        focusFallback={() => null}
        management={transport.management}
        initialTemplate={snapshot.id}
        onCreated={(pageId) => routing.open(`/pages/${pageId}`)}
      />
      <Toast message={templateToast} />
      {taskCheckbox.dialog}
      {questionsDialog && (
        <QuestionsDialog
          key={snapshot.id}
          view={view}
          binding={snapshot.binding}
          onDismiss={() => setQuestionsDialog(false)}
        />
      )}
      {teamDialog === snapshot.id && (
        <TeamWorkDialog
          view={view}
          binding={snapshot.binding}
          onDismiss={() => setTeamDialog(undefined)}
          transport={transport}
          pageId={snapshot.id}
          onOpen={(id) => {
            setTeamDialog(undefined);
            routing.open('/pages/' + id);
          }}
          onMove={(target, title, expected) => movePage(target, title, { expected })}
          onConfirm={() => {
            setTeamDialog(undefined);
            void transport.spaceHome().then(
              (home) => rememberPages(transport, space, home.pages),
              () => {},
            );
          }}
        />
      )}
      {conversion &&
        (conversion.kind === 'convert' ? (
          <StructuredConversionDialog
            busy={conversionBusy}
            onCancel={() => setConversion(null)}
            onConfirm={() => void submitConversion()}
          />
        ) : (
          <StructuredRevertDialog
            blockCount={conversion.count}
            busy={conversionBusy}
            onCancel={() => setConversion(null)}
            onConfirm={() => void submitConversion()}
          />
        ))}
      {conversionError && (
        <div className="page-lifecycle-notice">
          <BrowserNotice
            tone="blocked"
            announcement="alert"
            stateLabel={text.conversion.failed}
            mark={<X aria-hidden="true" />}
            body={conversionError}
          />
        </div>
      )}
      <PagePinNotice failure={pin?.failure} close={() => requestPin('dismiss')} />
      {choosingParent && (
        <AddSubpageDialog
          mode="parent"
          title={view.title || snapshot.title}
          pages={parentPages}
          nowUnder={
            parentPages
              ? pageLocation(
                  parentPages.find((page) => page.id === snapshot.id) ?? snapshot,
                  parentPages,
                )
              : undefined
          }
          refusal={(candidate) =>
            parentPages ? parentRefusal(snapshot.id, candidate, parentPages) : { kind: 'self' }
          }
          onClose={() => setChoosingParent(false)}
          onChoose={(choice) =>
            choice.kind === 'attach'
              ? movePage(choice.pageId, choice.title)
              : Promise.resolve(text.workBand.moveUnknown)
          }
        />
      )}
      {moveFailure && (
        <div className="page-lifecycle-notice">
          <BrowserNotice
            tone="blocked"
            announcement="alert"
            stateLabel={text.workBand.moveNotMoved}
            mark={<X aria-hidden="true" />}
            body={text.workBand.moveFailed(moveFailure.title)}
            actions={
              <BrowserAction
                type="button"
                variant="secondary"
                label={text.workBand.retry}
                disabled={moveBusy}
                onActivate={() => void retryMove()}
              />
            }
          />
        </div>
      )}
      {moveUncertain && (
        <div className="page-lifecycle-notice">
          <BrowserNotice
            tone="waiting"
            announcement="status"
            stateLabel={text.workBand.moveUnconfirmed}
            mark={<CircleHelp aria-hidden="true" />}
            body={text.workBand.moveUnknown}
          />
        </div>
      )}
      <PageOperationDialog
        operation={pageOperation}
        titles={[view.title || snapshot.title]}
        busy={pageOperationBusy}
        onConfirm={() => void runLifecycle()}
        onCancel={() => setPageOperation(undefined)}
      />
      {!inlineArchive && lifecycleNotice}
      <p role="status" className="archive-announcement tmt-ui-visually-hidden">
        {archiveAnnouncement}
      </p>
      {/* Said once when the page starts reconnecting; cleared, not announced, when it is live. */}
      <p role="status" className="connection-announcement tmt-ui-visually-hidden">
        {recoveryRequired && !archived
          ? blockPage
            ? text.reconnectingKept
            : text.reconnecting
          : ''}
      </p>
      <ExportPanel
        key={`export:${snapshot.id}`}
        binding={snapshot.binding}
        designSystems={designSystems}
        blocked={!!liveError}
        drawer
        notice={endedNotice}
        opened={panel === 'export'}
        changeOpen={(open) => (open ? show('export') : close())}
      />
      <ManagePage
        pageId={snapshot.id}
        title={view.title || snapshot.title}
        open={panel === 'manage'}
        close={() => close()}
        changed={(operation) => {
          // Archive commits invalidate sync; verified read catch-up keeps this draft owner mounted.
          if (operation === 'page.archive') return;
          snapshot.binding?.close();
          connectionOwner.report(new Error(managementChanged));
        }}
      />
      <BrowserDrawer
        notice={endedNotice}
        focusFallback={environment.focusFallback}
        open={panel === 'about'}
        title={text.aboutPage}
        panel="about"
        onDismiss={() => close()}
      >
        <section aria-labelledby="about-author-heading">
          <h3 id="about-author-heading">{text.aboutAuthor}</h3>
          <PageAttribution
            owner={view.owner}
            originalAuthor={view.originalAuthor}
            publisherAgent={view.publisherAgent}
          />
        </section>
        <RetentionHint page={snapshot} />
        <PageLayoutSection layout={view.layout} reason={view.layoutReason} />
        {recoveryAudit && (
          <section aria-labelledby="about-content-history-heading">
            <h3 id="about-content-history-heading">{text.historyReclaimed}</h3>
            <p>{recoveryAudit}</p>
          </section>
        )}
        <PageSizeSection size={size} exportPage={() => show('export')} />
        <section aria-labelledby="about-scripts-heading">
          <h3 id="about-scripts-heading">{text.aboutScripts}</h3>
          <p>{text.warning}</p>
        </section>
      </BrowserDrawer>
      <div
        className="workspace"
        ref={setWorkspace}
        data-pin-settled={pinSettled === snapshot.id ? '' : undefined}
      >
        {workControls && (
          <>
            <MobileWorkTitle
              title={view.title || snapshot.title}
              workNumber={view.topic?.code ?? snapshot.workNumber}
              notice={
                recoveryAudit && recoveryVersion && !recoveryDismissed ? (
                  <div className="page-history-recovery-notice">
                    <BrowserNotice
                      tone="muted"
                      announcement="status"
                      stateLabel=""
                      mark={<Archive aria-hidden="true" />}
                      body={recoveryAudit}
                      actions={
                        <BrowserAction
                          type="button"
                          variant="text"
                          presentation="compact"
                          label={text.historyReclaimedDismiss}
                          onActivate={() => {
                            setDismissedRecovery(`${recoveryKey}:${recoveryVersion}`);
                            try {
                              localStorage.setItem(recoveryKey, recoveryVersion);
                            } catch {
                              // The notice has already been dismissed in this tab.
                            }
                          }}
                        />
                      }
                    />
                  </div>
                ) : undefined
              }
              onSize={setWorkBandSize}
              headRow={pageHead}
              rename={
                canRename
                  ? { editing: renaming, onEditing: setRenaming, onSave: renamePage }
                  : undefined
              }
              icon={view.icon}
              onIcon={canSetIcon && !view.topic ? setPageIcon : undefined}
              meta={{
                archive: inlineArchive ? (
                  lifecycleNotice
                ) : shared ? (
                  <SharedNotice
                    port={transport.management!.shares!}
                    pageId={snapshot.id}
                    shared={shared}
                  />
                ) : undefined,
                owner: view.topic ? (
                  <TopicPlace
                    page={view.topic.page}
                    href={routing.pageHref(snapshot.id)}
                    owner={view.owner}
                  />
                ) : pageHead && canSetIcon && snapshot.binding && transport.management?.agents ? (
                  <PageMetaPicker
                    kind="owner"
                    view={view}
                    binding={snapshot.binding}
                    port={transport.management}
                    notify={showTemplateToast}
                  />
                ) : undefined,
                author: view.originalAuthor,
                updatedAtMs: view.workFacts?.lastActivityAtMs ?? snapshot.lastUpdateAtMs,
                nowMs: view.workFacts?.asOfMs ?? Date.now(),
                summary:
                  pageHead && (barStatus || pageProjects || labelPort)
                    ? (attribution) => (
                        <PageBarSummary
                          placement="meta"
                          attribution={attribution}
                          facts={ownFacts}
                          todos={pageTodos}
                          status={barStatus}
                          labels={barLabels}
                          details={barDetails}
                          labelPicker={
                            !labelPort
                              ? undefined
                              : pageProjects
                                ? {
                                    kind: 'labels',
                                    projects: pageProjects,
                                    pageId: snapshot.id,
                                    port: labelPort,
                                    notify: showTemplateToast,
                                  }
                                : { kind: 'pending' }
                          }
                        />
                      )
                    : undefined,
              }}
            />
            {/* The project picker and the Add sub-page window, opened from the bar, its sheet and
                the page menu (#6652); neither draws anything until asked. */}
            {projectControls}
            {workBand(true)}
            {viewerSubpages && compactBar && (
              <UiTheme theme={uiTheme}>
                <Sheet open={viewerSheet} onOpenChange={setViewerSheet}>
                  <SheetContent side="bottom" className="page-bar-sheet">
                    <SheetTitle>{text.pageBar.subpagesItem(hierarchy.subpageCount)}</SheetTitle>
                    <div className="page-status-links">
                      {workBand(false, undefined, { defaultOpen: true })}
                    </div>
                  </SheetContent>
                </Sheet>
              </UiTheme>
            )}
          </>
        )}
        {!design && pageLinkBar}
        {attachmentDownload.bar}
        <div
          ref={linkCanvas}
          className={view.pageType === 'blocks' ? 'canvas canvas-structured' : 'canvas'}
          data-layout={framedLayout(view.layout) ? view.layout : undefined}
          data-sheet={sheet || undefined}
          style={{ '--html-outline-height': `${htmlOutlineHeight}px` } as React.CSSProperties}
        >
          {missingAnchor && (
            <p className="page-anchor-missing" role="status">
              {text.anchorMissing}
            </p>
          )}
          {/* A first comment that failed after its window closed is said in the shell's notices
              row, never only on the quote: Open shows that window with the failed row, its draft
              and Retry (#5816). Chat's unconfirmed and failed sends stay in Chat, counted on its
              button (#7544). */}
          {(unsentAnnotations.length > 0 || unconfirmedComments.length > 0) && (
            <BrowserShellNotice>
              <ul className="page-unsent" role="alert">
                {unconfirmedComments.map((item) => (
                  <li key={item.key}>
                    <X aria-hidden="true" className="page-unsent-mark" />
                    <span>
                      {text.messageInterrupted} {quoteExcerpt(item.text)}
                    </span>
                    <BrowserAction
                      type="button"
                      variant="text"
                      label={text.annotationUnsentOpen}
                      onActivate={(event) => {
                        if (event.isTrusted) show('comments');
                      }}
                    />
                  </li>
                ))}
                {unsentAnnotations.map((item) => (
                  <li key={item.key}>
                    <X aria-hidden="true" className="page-unsent-mark" />
                    <span>
                      {text.annotationUnsent(
                        quoteExcerpt(anchorQuote(item.selector)?.exact ?? text.block),
                      )}
                    </span>
                    <BrowserAction
                      type="button"
                      variant="text"
                      label={text.annotationUnsentOpen}
                      onActivate={(event) => {
                        if (event.isTrusted) openUnsent(item.key);
                      }}
                    />
                  </li>
                ))}
              </ul>
            </BrowserShellNotice>
          )}
          {!design && view.pageType !== 'blocks' && hasHtmlOutline && (
            <div
              ref={htmlOutline}
              className="html-outline"
              data-theme={sheet ? undefined : pageScheme}
              data-compact={!htmlOutlineAtEdge || undefined}
            >
              <PageOutline
                headings={htmlHeadings}
                locate={locateHtmlHeading}
                compact
                sections={htmlSections}
                collapsedRail={htmlOutlineAtEdge}
                inlinePinFits={
                  htmlOutlineAtEdge && pinnedOutlineFits(htmlCanvasWidth, 'html-column')
                }
                waiting={waitingQuestions.size}
              />
            </div>
          )}
          {!design && outlineComing && !frameOutline && (
            <div className="html-outline-space" aria-hidden />
          )}
          {!embedded && view.pageType !== 'blocks' && (
            <span className="html-shell-column" data-shell-content-column="padded" aria-hidden />
          )}
          {!blockPage && related}
          {sheet && (
            <SheetMarkers
              threads={anchoredThreads}
              places={anchorPlaces}
              selected={openThreadId}
              onOpen={openFromMarker}
              onOpenList={openListFromMarker}
            />
          )}
          <div
            className="frame-host"
            ref={host}
            hidden={view.pageType === 'blocks'}
            data-dark-page={pageScheme === 'dark' || undefined}
          />
          {/* A page of blocks draws its layout, the outline's place and the block column, from its
              first paint, and its blocks when they are read: the title's column comes from this
              layout, so the title never slides into place as the page loads (#7519, #7408). */}
          {view.pageType === 'blocks' && (
            <div
              className="structured-layout"
              data-chrome-scrolled={mountedBlockPage && scrolled ? '' : undefined}
            >
              <PageOutline
                /* Until the blocks are drawn the outline holds its place empty, so it never lists
                   sections beside a column that is still blank. */
                headings={drawnBlocks ? outlineHeadings : []}
                locate={locateStructuredHeading}
                sections={pageSections}
                sectionCounts={outlineExtraCounts}
                agents={outlineAgents}
                collapsedRail={railCollapsed}
                inlinePinFits={structuredPinFits}
                waiting={waitingQuestions.size}
              />
              <div
                className="structured-page-stage"
                data-shell-content-column={!embedded || undefined}
                ref={structuredStage}
                onKeyDownCapture={(event) => {
                  if (
                    event.key !== 'Tab' ||
                    event.shiftKey ||
                    !annotationControl ||
                    !blockQuote.current
                  )
                    return;
                  const button = selectionLayer.current?.querySelector<HTMLButtonElement>('button');
                  if (button) {
                    event.preventDefault();
                    event.stopPropagation();
                    button.focus();
                  }
                }}
              >
                {related}
                {view.blocks && (
                  <Suspense fallback={null}>
                    <StillBlocks
                      key={snapshot.id}
                      pageId={snapshot.id}
                      restoredDepth={restoredDepth}
                      facts={{
                        annotatable: canSelect,
                        annotations: blockAnchors,
                        diagramTell,
                        imageSource,
                        locksRead: !!view.editLocks,
                        pageViewSource,
                        questionPage: {
                          title: view.title || snapshot.title,
                          questions: view.questions,
                          threads: view.threads,
                          discussionPending: view.discussionPending,
                          owner: view.owner,
                          asks: view.asks,
                          discussion: snapshot.binding?.discussion,
                          ask: snapshot.binding?.ask,
                          blocked: !!(liveError || archived),
                          metadata: liveError || archived ? undefined : snapshot.binding,
                        },
                        sections: sectionsById,
                        todoNumbers: view.todoNumbers,
                        workSource,
                      }}
                      creator={view.owner?.name}
                      ask={snapshot.binding?.ask}
                      blockDrafts={snapshot.binding?.blockDrafts ?? transport.blockDrafts}
                      onDrawn={setDrawnBlocks}
                      removedOpen={removedOpen}
                      onCloseRemoved={() => setRemovedOpen(false)}
                      onSettle={setBlockSettler}
                      onFiles={setBlockFiles}
                      blocks={view.blocks}
                      lockedBlocks={lockedBlocks}
                      onLockedChange={(block, locked) => changedLocked.current.set(block, locked)}
                      seq={view.seq}
                      onOpenAnnotation={(id) => {
                        const thread = latest.current.threads?.find(
                          (value) =>
                            `${value.ref.writer}:${value.threadId}` === id && !value.deleted,
                        );
                        if (thread) openReferenced.current(thread.ref, { revealInPage: false });
                      }}
                      onTellDiagram={(id, report, trigger) => {
                        if (!pageAgentSendAvailable) return;
                        const block = trigger.closest<HTMLElement>('[data-block-id]');
                        if (block?.dataset.blockId !== id) return;
                        blockQuote.current = null;
                        if (!selectBlock(undefined, block, block.getBoundingClientRect())) return;
                        if (currentSelector.current)
                          wholeBlocks.current.add(JSON.stringify(currentSelector.current));
                        annotate(report);
                      }}
                      onAnnotateBlock={(value, block, whole) => {
                        if (!canSelect) return;
                        blockQuote.current = null;
                        if (!selectBlock(value, block, block.getBoundingClientRect())) return;
                        if (whole && currentSelector.current)
                          wholeBlocks.current.add(JSON.stringify(currentSelector.current));
                        annotate();
                      }}
                      binding={liveError || archived || shared ? undefined : snapshot.binding}
                      held={recoveryRequired && !archived && !shared}
                      shared={!!shared && !archived && !liveError}
                      mentionPages={atPages}
                      blockPageHref={blockPageHref}
                      onCopyBlockLink={embedded ? undefined : copyBlockLink}
                      onCopyTopicReference={embedded ? undefined : copyTopicReference}
                      mountMockup={mountMockup}
                      onDownloadFile={(id) => attachmentDownload.request(id)}
                      references={referenceLinks.references}
                      onLink={(href, newTab) => {
                        if (referenceLinks.authored(href, newTab)) return;
                        requestPageLink(
                          {
                            type: 'colab.render.link',
                            renderId: crypto.randomUUID(),
                            href,
                            newTab,
                          },
                          true,
                        );
                      }}
                    />
                  </Suspense>
                )}
                {drawnBlocks && blockLocksSeen.current === snapshot.id && (
                  <Suspense fallback={null}>
                    <LazyBlockLocks
                      key={snapshot.id}
                      stage={structuredStage}
                      locks={editLockLayer.blockLocks}
                      changed={changedLocked.current}
                      headings={outlineHeadings}
                      onSections={setOutlineAgents}
                    />
                  </Suspense>
                )}
              </div>
            </div>
          )}
          {editLockLayer.layer}
          {!discussionPending && (
            <>
              {reviewLayer.inline}
              {readingLayer.inline}
              <div className="page-cards" data-theme={pageScheme}>
                {questionLayer.inline}
              </div>
            </>
          )}
          {(state === 'navigation' || state === 'failed') && (
            <NoticeCard
              state={endedPresentation?.state ?? 'blocked'}
              stateLabel={endedPresentation?.state === 'inactive' ? text.notConnected : undefined}
              eyebrow={text.product}
              title={text.blocked}
              actions={
                <EndedLink action={endedAction} primary={endedPresentation?.state === 'inactive'} />
              }
            >
              {endedError ? (
                <EndedBody
                  error={endedError}
                  action={endedAction}
                  kept={keptDrafts}
                  ownerKept={ownerKept}
                  draftCopy={draftCopy}
                />
              ) : (
                <>
                  <p>{state === 'navigation' ? text.navigation : text.failed}</p>
                  {state === 'failed' &&
                    new TextEncoder().encode(view.source).length > MAX_RENDER_SOURCE_BYTES && (
                      <p>{text.limit}</p>
                    )}
                </>
              )}
            </NoticeCard>
          )}
        </div>
      </div>
      <PageFloatingActions
        // The page's More menu is the rail's last control (Ben, 12-02): after the separator on a
        // wide window, the phone bar's last item. Routes without the rail keep their own menu; a
        // Design page is only the renderer, annotations and Chat, so it has none.
        end={
          design ? undefined : (
            <PageHeaderActions
              attention={{
                ready:
                  !discussionPending &&
                  (workBlocks
                    ? verifiedQuestions !== undefined
                    : questionLayer.ready && reviewLayer.ready && readingLayer.ready) &&
                  attentionVersions.ready,
                href: (item) =>
                  routing.pageHref(
                    snapshot.id,
                    item.blockId
                      ? { anchor: `block-${item.blockId}` }
                      : item.kind === 'reading'
                        ? { read: item.id }
                        : undefined,
                  ),
                items: needsYouItems,
                onClear:
                  !discussionBlocked && attentionBinding?.acknowledgeNeedsYou
                    ? async (items) => {
                        const heldBinding = attentionBinding;
                        for (const item of items.filter((item) => item.kind === 'reading')) {
                          const reading = readings.find((reading) => reading.id === item.id);
                          if (!reading || !(await readingLayer.actions.mark(reading, false)))
                            throw new Error(text.needsYouClearFailed);
                        }
                        if (binding.current?.discussion !== heldBinding)
                          throw new Error(text.needsYouClearFailed);
                        await heldBinding.acknowledgeNeedsYou!(
                          items.filter((item) => item.kind !== 'reading').map(needsYouTarget),
                        );
                      }
                    : undefined,
                onPick: (item) => {
                  if (item.kind === 'reading') readingLayer.jump(item.id, true);
                  else if (item.kind === 'answer') {
                    if (item.blockId) {
                      const target = blockNode(
                        structuredStage.current,
                        item.blockId,
                      )?.querySelector<HTMLElement>('.tmt-block-question');
                      if (focusNeedsYouTarget(target ?? undefined)) return;
                    } else if (questionLayer.open(item.targetId ?? item.id)) return;
                    setQuestionsDialog(true);
                  } else if (item.kind === 'review') reviewLayer.jump(item.id);
                },
              }}
              template={
                transport.management &&
                snapshot.binding?.canMetadata?.() &&
                state === 'ready' &&
                !archived &&
                !liveError &&
                !view.pageType
                  ? view.template
                    ? 'template'
                    : 'save'
                  : undefined
              }
              files={fileCount}
              readOnly={archived}
              access={`${archived ? '○ ' : `${text[snapshot.sharing]} · `}${accessLabel}`}
              canExport={!!snapshot.binding && !liveError && !archived}
              canManage={!!transport.management}
              elsewhere={transport.elsewhere}
              canFiles={!!snapshot.binding?.files}
              canProjects={!!transport.management}
              canArchive={!!transport.management && !archived && !liveError}
              canMove={
                !transport.elsewhere &&
                !!snapshot.binding?.work &&
                !!snapshot.binding.canWork?.() &&
                !archived &&
                !liveError
              }
              canAddSubpage={
                !design &&
                !hierarchy.hasSubpages &&
                !transport.elsewhere &&
                !!snapshot.binding?.work &&
                !!snapshot.binding.canWork?.() &&
                !archived &&
                !liveError
              }
              canSetTeam={!transport.elsewhere && canRename && view.pageType !== 'shell'}
              canSetPageState={
                !design &&
                !!snapshot.binding?.canWork?.() &&
                !!snapshot.binding?.canMetadata?.() &&
                !!snapshot.binding?.metadata &&
                !!snapshot.binding?.metadataRevision &&
                (view.state === undefined ? view.pageState : view.state) != null &&
                state === 'ready' &&
                !archived &&
                !liveError
              }
              canRename={canRename}
              parentTitle={hierarchy.parentPage?.title}
              subpageCount={viewerSubpages && compactBar ? hierarchy.subpageCount : undefined}
              pin={pin}
              showSource={view.pageType !== 'blocks'}
              onConvert={
                !transport.elsewhere &&
                snapshot.binding?.canMetadata?.() &&
                state === 'ready' &&
                !archived &&
                !liveError &&
                !view.pageType &&
                !view.template
                  ? () => void openConversion('convert')
                  : undefined
              }
              onRevert={
                !transport.elsewhere &&
                snapshot.binding?.canMetadata?.() &&
                state === 'ready' &&
                !archived &&
                !liveError &&
                view.pageType === 'blocks' &&
                view.convertedAt !== undefined
                  ? () => void openConversion('revert')
                  : undefined
              }
              onRemovedBlocks={
                snapshot.binding?.earlier && view.pageType === 'blocks' && !archived && !liveError
                  ? () => setRemovedOpen(true)
                  : undefined
              }
              onSelect={(action) => {
                if (action === 'subpages') {
                  setViewerSheet(true);
                } else if (action === 'open-parent' && hierarchy.parentPage) {
                  routing.open(`/pages/${hierarchy.parentPage.id}`);
                } else if (action === 'add-subpage') {
                  setAddingSubpage(true);
                } else if (action === 'team-work-page') {
                  close();
                  setTeamDialog(snapshot.id);
                } else if (action === 'page-state') {
                  setManualStateOpen(true);
                } else if (action === 'rename') {
                  setRenaming(true);
                } else if (action === 'put-under') {
                  setChoosingParent(true);
                } else if (action === 'archive') {
                  setPageOperation('page.archive');
                } else if (action === 'questions') {
                  close();
                  setQuestionsDialog(true);
                } else if (action === 'projects') openProjects(moreButtonRect());
                else if (action === 'pin') requestPin('toggle');
                else if (action === 'template-save') setTemplateDialog('save');
                else if (action === 'template-settings') setTemplateDialog('settings');
                else if (action === 'template-remove') setTemplateDialog('remove');
                else toggle(action);
              }}
            />
          )
        }
        panelId={sidePanelId}
        scope={environment.toolsScope}
        usable={canSelect || (!liveError && (state === 'ready' || state === 'loading'))}
        enabled={selectionMode}
        panel={panel === 'reference' ? null : panel}
        toggle={() => {
          if (selectPending) setSelectionMode(true);
          else toggleSelectionMode.current();
        }}
        chatUnread={notifications.chatUnread}
        chatProblems={chatProblems}
        chatButton={floatingChat}
        toggleChat={toggleChat}
        comments={openThreads}
        unseen={unseenThreads}
        commentsButton={floatingComments}
        toggleComments={toggleComments}
        resources={{
          panelId: resourcesPanelId,
          count: pageResources?.active?.length,
          button: floatingResources,
          toggle: toggleResources,
        }}
        tidy={tidyOffered ? { toggle: toggleTidy, button: floatingTidy } : undefined}
        canSelect={canPickElement}
        selectPending={selectPending}
        selectQueued={selectPending && selectionRequested}
      />
      {pageBinding?.discussion && annotationControl && (
        <SelectionAnnotation
          element={selectionLayer}
          host={
            view.pageType === 'blocks'
              ? (host.current?.parentElement as HTMLDivElement | null)
              : host.current
          }
          structured={view.pageType === 'blocks'}
          rectangle={rectangle}
          inset={() => toolbar.current?.offsetHeight ?? 0}
          open={() => {
            // The browser tells of the last keys a moment later, when the focus is here already.
            readWords.current?.();
            annotate();
          }}
          control={annotationControl}
        />
      )}
      {/* Each selection's thread window lives at the top of Comments (#7026, m3), mounted even
          while the panel is closed so a send in flight and its draft survive; nothing floats. */}
      {pageBinding?.discussion &&
        annotationSlot &&
        annotations.map((item) => {
          const shown = item.key === annotation?.key;
          const annotationWindow = (
            <section
              key={item.key}
              className="annotation-new"
              role="dialog"
              aria-label="Annotate selection"
              hidden={!shown}
              ref={shown ? popover : undefined}
              onKeyDown={(event) => {
                if (
                  event.key === 'Escape' &&
                  event.isTrusted &&
                  !event.defaultPrevented &&
                  !event.repeat &&
                  !event.nativeEvent.isComposing &&
                  event.keyCode !== 229 &&
                  !event.altKey &&
                  !event.ctrlKey &&
                  !event.metaKey &&
                  !event.shiftKey
                ) {
                  event.preventDefault();
                  escapeAnnotation.current();
                }
              }}
            >
              <ThreadWindow
                connectionPresentation={commentsConnection}
                archived={archived}
                anchor={item.selector ?? undefined}
                wholeBlock={
                  !!item.selector && wholeBlocks.current.has(JSON.stringify(item.selector))
                }
                attached={
                  view.pageType === 'blocks'
                    ? !!item.selector && !!locateBlockAnchor(structuredBlocks, item.selector)
                    : item.htmlAtSelection === htmlVersion
                }
                anchorsChecked={anchorsChecked}
                selection={anchorQuote(selector) ?? null}
                binding={pageBinding.discussion}
                ask={pageBinding.ask}
                asks={view.asks ?? []}
                title={view.title || snapshot.title}
                close={() => {
                  if (annotationRef.current?.key === item.key) closeAnnotation(true);
                }}
                blocked={discussionBlocked}
                observationUnavailable={view.askUnavailable}
                backSlot={shown ? backSlot : null}
                composer={
                  <>
                    {draftsUnsaved && <p className="annotation-hint">{text.draftsNotSaved}</p>}
                    <AnnotationInput
                      connectionPresentation={commentsConnection}
                      archived={archived}
                      owner={pageOwner}
                      binding={pageBinding.ask}
                      discussion={pageBinding.discussion}
                      anchor={item.selector}
                      asks={view.asks ?? []}
                      title={view.title || snapshot.title}
                      blocked={discussionBlocked}
                      recoveryRequired={recoveryRequired}
                      initialEdit={item.restored}
                      diagramReport={item.diagramReport}
                      activation={
                        item.diagramReport && !pageOwner && !item.restored && shown
                          ? { id: item.key, insertMention: true, consumed() {} }
                          : undefined
                      }
                      onDraft={(_value, edit) => {
                        // A hidden window's composer still owns its draft (a failed row's text).
                        if (annotationRef.current?.key === item.key) annotationDraft.current = edit;
                        keepDraft(annotationKey(item), edit);
                      }}
                      onBusy={(busy) => annotationSending(item.key, busy)}
                      onRecorded={() => annotationRecorded(item.key)}
                      cancel={() => closeAnnotation(true)}
                      card
                      committed={(ref, nextDraft) => continueAnnotation(item.key, ref, nextDraft)}
                    />
                  </>
                }
              />
            </section>
          );
          return createPortal(annotationWindow, annotationSlot, item.key);
        })}
      {snapshot.binding?.files && (
        <FilesSurface
          notice={endedNotice}
          focusFallback={environment.focusFallback}
          open={panel === 'files'}
          onDismiss={() => close()}
          descriptors={view.attachments ?? []}
          files={snapshot.binding.files}
          page={
            blockPage
              ? {
                  files: blockFiles,
                  blocks: view.blocks,
                  onAdded: (block) =>
                    blockNode(structuredStage.current, block)?.scrollIntoView({
                      block: 'center',
                      behavior: 'instant',
                    }),
                }
              : undefined
          }
          readOnly={archived}
          disabled={!!liveError || (blockPage && !blockFiles)}
          afterSave={() => sourceDraft.saveSettled ?? Promise.resolve(true)}
        />
      )}
      <PageSource
        draft={sourceDraft}
        binding={snapshot.binding}
        latest={latest}
        size={size}
        open={panel === 'source'}
        notice={endedNotice}
        focusFallback={environment.focusFallback}
        archived={archived}
        disabled={!!liveError}
        onDismiss={() => close()}
        exportPage={() => show('export')}
      />
      <BrowserDrawer
        notice={endedNotice}
        focusFallback={environment.focusFallback}
        open={panel === 'agents'}
        title={text.agentStatus}
        panel="agents"
        onDismiss={() => close()}
      >
        <AgentStatusPanel
          open={panel === 'agents'}
          binding={snapshot.binding?.ask}
          page={snapshot.id}
          admitted={!!snapshot.binding && !liveError}
        />
      </BrowserDrawer>
      {activeReference && (
        <TicketDrawer
          key={activeReference.href}
          target={activeReference}
          space={space}
          routing={routing}
          base={referenceBase}
          transport={transport}
          current={{ ...snapshot, ...view }}
          designSystem={designSystems}
          onDismiss={close}
          focusFallback={environment.focusFallback}
        />
      )}
      <BrowserSidePanel
        id={sidePanelId}
        aboveRail
        open={sidePanelOpen && panel !== 'resources'}
        label={text.tidy.panel}
        tabs={[
          {
            id: 'chat',
            label: text.chat,
            tabId: `${sidePanelId}-chat`,
            panelId: `${sidePanelId}-chat-panel`,
          },
          {
            id: 'comments',
            label: text.comments,
            count: openThreads || undefined,
            tabId: `${sidePanelId}-comments`,
            panelId: `${sidePanelId}-comments-panel`,
          },
          ...(tidyOffered
            ? [
                {
                  id: 'tidy',
                  label: text.tidy.tab,
                  tabId: `${sidePanelId}-tidy`,
                  panelId: `${sidePanelId}-tidy-panel`,
                },
              ]
            : []),
        ]}
        current={panel === 'comments' || panel === 'tidy' ? panel : 'chat'}
        onTab={(next) => {
          if (next === panel) return;
          if (next === 'chat') toggleChat();
          else if (next === 'tidy') toggleTidy();
          else toggleComments();
        }}
        closeLabel={text.discussionClose}
        scope={environment.toolsScope}
        onPush={pushPage}
        focusFallback={() =>
          (panel === 'comments'
            ? floatingComments.current
            : panel === 'tidy'
              ? floatingTidy.current
              : floatingChat.current) ?? environment.focusFallback()
        }
        onDismiss={(reason) => {
          if (panel === 'tidy') close();
          else if (reason === 'escape') escapeAnnotation.current();
          else if (panel === 'comments') closeComments();
          else closeChat();
        }}
      >
        {(tab) => {
          return tab.id === 'tidy'
            ? {
                body: <TidyTodos groups={todoGroups} counts={todoCounts} />,
                // A page without to-dos still offers Send: the agent tidies the whole page (Ben, #7157).
                footer: (
                  <PageAgentSend
                    label={text.tidy.send(ownerName)}
                    disabled={pageAgentSendBlocked !== undefined}
                    reason={pageAgentSendBlocked}
                    send={(button) =>
                      sendPageAgent(text.tidyChecklistsPrompt, floatingTidy.current ?? button)
                    }
                  />
                ),
              }
            : tab.id === 'chat' && view.topic
              ? {
                  body: (
                    <p className="discussion-pending">
                      Chat with this topic&apos;s agent is not open yet in this trial.
                    </p>
                  ),
                }
              : tab.id === 'chat'
                ? {
                    body: (
                      <AttachmentDropPanel
                        key={`chat-drop:${snapshot.id}`}
                        target="chat"
                        active={panel === 'chat'}
                      >
                        <AttachmentDropRegion className="discussion-region" data-panel="chat">
                          {archived && endedNotice && (
                            <div className="panel-notice">{endedNotice}</div>
                          )}
                          {chatOpened && discussionPending && !liveError && (
                            <p role="status" className="discussion-pending">
                              {text.discussionPending}
                            </p>
                          )}
                          {chatOpened && !discussionPending && (
                            <ChatPanel
                              terminalSends={terminalSends}
                              connectionPresentation={connectionPresentation}
                              archived={archived}
                              owner={view.owner}
                              key={`chat:${snapshot.id}`}
                              failures={pageSendFailures(
                                transport,
                                (onWorkChat && teamChat?.pageId) || snapshot.id,
                              )}
                              composerKey={`${draftsReady ? 'ready' : 'loading'}:${adopted.chat}`}
                              initialEdit={drafts.current.get(CHAT_DRAFT)}
                              activation={
                                panel === 'chat' &&
                                draftsReady &&
                                chatActivation &&
                                !discussionBlocked &&
                                !chatBusy.current
                                  ? {
                                      ...chatActivation,
                                      consumed: () => settleChatActivation(chatActivation.id),
                                    }
                                  : undefined
                              }
                              onBusy={(busy) => {
                                chatBusy.current = busy;
                              }}
                              quickChatSend={
                                pageAgentSendCurrent ? pageAgentSend.request : undefined
                              }
                              onUnsent={setChatUnsent}
                              recovered={chatRecovery}
                              onDraft={(edit) => keepDraft(CHAT_DRAFT, edit)}
                              unsaved={draftsUnsaved}
                              recovery={
                                unconfirmedDrafts(drafts.current, 'chat').length ? (
                                  <SavedDrafts
                                    drafts={unconfirmedDrafts(drafts.current, 'chat')}
                                    discard={discardDraft}
                                    archived={archived}
                                    restore={
                                      archived
                                        ? undefined
                                        : (key) => {
                                            const edit = drafts.current.get(key);
                                            if (!edit) return;
                                            setChatRecovery({
                                              id: key,
                                              edit: structuredClone(edit),
                                              consumed: () => {
                                                discardDraft(key);
                                                setChatRecovery(undefined);
                                              },
                                            });
                                          }
                                    }
                                    restoreDisabled={chatUnsent}
                                  />
                                ) : undefined
                              }
                              observationUnavailable={view.askUnavailable}
                              threads={onWorkChat ? onWorkChat.threads : (view.threads ?? NONE)}
                              asks={onWorkChat ? onWorkChat.asks : (view.asks ?? NONE)}
                              binding={
                                liveError?.message === managementChanged
                                  ? undefined
                                  : onWorkChat
                                    ? onWorkChat.ask
                                    : snapshot.binding?.ask
                              }
                              discussion={
                                liveError?.message === managementChanged
                                  ? undefined
                                  : onWorkChat
                                    ? onWorkChat.discussion
                                    : snapshot.binding?.discussion
                              }
                              title={onWorkChat ? onWorkChat.title : view.title || snapshot.title}
                              fromPage={onWorkChat ? { pageId: snapshot.id } : undefined}
                              teamNotice={
                                teamChat && workChat ? (
                                  <p aria-live="polite" className="annotation-hint" data-team-chat>
                                    {workChat.state === 'ready'
                                      ? text.teamChat.joined(teamChat.team, workChat.title)
                                      : workChat.state === 'opening'
                                        ? text.teamChat.opening(teamChat.team)
                                        : text.teamChat.stayed(teamChat.team)}
                                  </p>
                                ) : undefined
                              }
                              saidOn={saidOn}
                              blocked={discussionBlocked || workChat?.state === 'opening'}
                              recoveryRequired={recoveryRequired}
                              close={closeChat}
                              escape={() => escapeAnnotation.current()}
                            />
                          )}
                        </AttachmentDropRegion>
                      </AttachmentDropPanel>
                    ),
                  }
                : {
                    caption: (
                      <div className="discussion-caption">
                        {/* A thread's view goes back to the list (m3, #7089). */}
                        {discussedThread && (
                          <BrowserIconAction
                            type="button"
                            variant="text"
                            label={text.discussionBack}
                            icon={<ArrowLeft />}
                            onActivate={(event) => {
                              if (event.isTrusted) backToList();
                            }}
                          />
                        )}
                        {/* A new thread's window that has sent puts itself away from here. */}
                        {!discussedThread && (
                          <span className="discussion-header-slot" ref={setBackSlot} />
                        )}
                        {discussedThread && position >= 0 && (
                          <span className="discussion-position">
                            {text.discussionPosition(position + 1, listed.length)}
                          </span>
                        )}
                        {threadFilterMenu}
                        {discussedThread && numbers.get(activeThread!) !== undefined ? (
                          <span className="discussion-caption-actions">
                            <BrowserIconAction
                              type="button"
                              variant="text"
                              label={text.discussionPrevious}
                              icon={<ChevronLeft />}
                              disabled={!neighbour(-1)}
                              onActivate={(event) => {
                                if (event.isTrusted) openNeighbour(-1);
                              }}
                            />
                            <BrowserIconAction
                              type="button"
                              variant="text"
                              label={text.discussionNext}
                              icon={<ChevronRight />}
                              disabled={!neighbour(1)}
                              onActivate={(event) => {
                                if (event.isTrusted) openNeighbour(1);
                              }}
                            />
                            <span className="discussion-separator" aria-hidden="true" />
                            <span className="discussion-header-slot" ref={setResolveSlot} />
                            <span className="discussion-header-slot" ref={setResolveAllSlot} />
                          </span>
                        ) : (
                          // The list resolves every open thread from the same caption (#7089).
                          <span className="discussion-caption-actions">
                            <span className="discussion-header-slot" ref={setResolveAllSlot} />
                          </span>
                        )}
                      </div>
                    ),
                    body: (
                      <>
                        {endedNotice && (
                          <div className="panel-notice" ref={keepReadingPlace}>
                            {endedNotice}
                          </div>
                        )}
                        <div
                          className="discussion-region"
                          data-panel="comments"
                          data-discussion={discussedThread || undefined}
                        >
                          <div ref={setAnnotationSlot} className="discussion-annotation" />
                          <div className="discussion-rest">
                            {(discussionPending || awaitingAnnotation) && !liveError && (
                              <p role="status" className="discussion-pending">
                                {text.discussionPending}
                              </p>
                            )}
                            <SavedDrafts
                              archived={archived}
                              drafts={
                                discussionPending
                                  ? []
                                  : listedDrafts(
                                      drafts.current,
                                      view.threads,
                                      !!annotation || !!discussedThread,
                                    )
                              }
                              discard={discardDraft}
                              canRestore={(key) => !!commentRecovery(key)}
                              restore={(key) => {
                                const recovery = commentRecovery(key);
                                if (!recovery) return;
                                keepDraft(recovery.targetKey, recovery.edit);
                                discardDraft(key);
                                if (recovery.thread) {
                                  if (activeThread === recovery.targetKey)
                                    setCommentRecoveryRevision((revision) => revision + 1);
                                  else openThread(recovery.thread.ref, { revealInPage: false });
                                }
                              }}
                            />
                            {draftsUnsaved && (
                              <p role="status" className="annotation-hint saved-drafts-notice">
                                {text.draftsNotSaved}
                              </p>
                            )}
                            {!discussionPending && !awaitingAnnotation && (
                              <>
                                {agentResolutionNotice && (
                                  <p role="status">{agentResolutionNotice}</p>
                                )}
                                <AskTodoContext.Provider value={askTodos}>
                                  <ThreadPanel
                                    connectionPresentation={commentsConnection}
                                    archived={archived}
                                    owner={view.owner}
                                    hideHeader
                                    blockPage={blockPage}
                                    numbers={numbers}
                                    key={`discussion:${snapshot.id}`}
                                    composerKey={`${draftsReady ? 'ready' : 'loading'}:${commentRecoveryRevision}:${adopted.comments}`}
                                    threads={(view.threads ?? []).filter(
                                      (thread) => !isChatThread(thread),
                                    )}
                                    resolved={resolved}
                                    anchorsChecked={anchorsChecked}
                                    selection={anchorQuote(selector) ?? null}
                                    binding={
                                      liveError?.message === managementChanged
                                        ? undefined
                                        : snapshot.binding?.discussion
                                    }
                                    ask={
                                      liveError?.message === managementChanged
                                        ? undefined
                                        : snapshot.binding?.ask
                                    }
                                    title={view.title || snapshot.title}
                                    asks={view.asks ?? []}
                                    observationUnavailable={view.askUnavailable}
                                    active={activeThread}
                                    concealed={!!annotation || listing}
                                    listed={cardOrder(listed, view.asks)}
                                    onOpen={(thread) => {
                                      cardThread.current = threadKey(thread);
                                      openThread(thread.ref, { revealInPage: false });
                                    }}
                                    blockText={(id) => {
                                      const block = replyBlockScope?.blocks.get(id);
                                      return block && blockLabel(block);
                                    }}
                                    // Escape in a card's thread goes back to the list (#7089).
                                    close={fromCard ? backToList : closeComments}
                                    headerSlot={resolveSlot}
                                    batchStatus={
                                      batchStatus?.generation === batchGeneration
                                        ? batchStatus.content
                                        : null
                                    }
                                    showInPage={(ref) => {
                                      // The panel stays: it is beside or over the page, not a modal that hides it.
                                      const thread = view.threads?.find(
                                        (item) =>
                                          item.ref.writer === ref.writer && item.ref.id === ref.id,
                                      );
                                      const block =
                                        thread?.anchor &&
                                        locateBlockAnchor(structuredBlocks, thread.anchor);
                                      if (block)
                                        blockNode(structuredStage.current, block)?.scrollIntoView({
                                          block: 'start',
                                        });
                                      else
                                        renderer.current?.scrollAnchor(`${ref.writer}:${ref.id}`);
                                    }}
                                    presentations={view.threadPresentations}
                                    onStatusChange={
                                      statusCoordinator
                                        ? (thread, resolved) =>
                                            statusCoordinator.change(thread, resolved)
                                        : undefined
                                    }
                                    onBusy={(busy) => {
                                      statusBusy.current = busy;
                                      setChangingStatus(busy);
                                    }}
                                    draft={(ref) => drafts.current.get(`${ref.writer}:${ref.id}`)}
                                    onDraft={(ref, edit) =>
                                      keepDraft(`${ref.writer}:${ref.id}`, edit)
                                    }
                                    blocked={discussionBlocked}
                                  />
                                </AskTodoContext.Provider>
                                <ResolveAllThreads
                                  headerSlot={resolveAllSlot}
                                  threads={(view.threads ?? []).filter(isOpenThread)}
                                  coordinator={
                                    (view.threadPresentations ?? []).some(
                                      (value) => value.status.controllable,
                                    )
                                      ? statusCoordinator
                                      : undefined
                                  }
                                  blocked={discussionBlocked || changingStatus}
                                  onReport={(content) =>
                                    setBatchStatus(
                                      content === null
                                        ? null
                                        : { generation: batchGeneration, content },
                                    )
                                  }
                                />
                              </>
                            )}
                          </div>
                        </div>
                      </>
                    ),
                  };
        }}
      </BrowserSidePanel>
      <BrowserSidePanel
        id={resourcesPanelId}
        aboveRail
        open={panel === 'resources'}
        label={text.resources.tab}
        closeLabel={text.resources.close}
        scope={environment.toolsScope}
        onPush={pushPage}
        focusFallback={() => floatingResources.current ?? environment.focusFallback()}
        onDismiss={close}
        region={{
          body:
            panel === 'resources' ? (
              <ResourcesPanel
                key={snapshot.id}
                result={pageResources}
                view={view}
                binding={pageBinding}
                blocked={archived || !!liveError}
                openLink={(href, trigger) =>
                  requestPageLink(
                    {
                      type: 'colab.render.link',
                      renderId: crypto.randomUUID(),
                      href,
                      newTab: false,
                    },
                    true,
                    trigger,
                  )
                }
                openOriginal={openResourceSource}
              />
            ) : null,
          footer:
            panel === 'resources' && pageOwner && !archived ? (
              <PageAgentSend
                label={text.resources.askAgent}
                disabled={pageAgentSendBlocked !== undefined}
                reason={pageAgentSendBlocked}
                send={(button) =>
                  sendPageAgent(text.resources.updatePrompt, floatingChat.current ?? button)
                }
              />
            ) : undefined,
        }}
      />
    </section>
  );
  const creatorScope = JSON.stringify([
    space ?? '',
    snapshot.id,
    loaded.binding?.discussion?.deviceId ?? '',
  ]);
  // Nothing of the page stays beside the notice, on any width (#8762). An unsent message comes back
  // with the owner's next pairing, as typed blocks do (#8014), so the notice says so.
  if (accessError)
    return (
      <AccessEndedNotice
        error={accessError}
        ownerKept={
          ownerKept ||
          (!draftsUnsaved && draftsReturn.current && [...drafts.current.values()].some(persistable))
        }
        draftCopy={draftCopy}
      />
    );
  return (
    <CreatorDefaultProvider key={creatorScope} scope={creatorScope}>
      <ReplyNotificationContext
        value={{
          ...notifications.context,
          reveal: resourceRequest ?? notifications.context.reveal,
          current: (id) => resourceRequest?.id === id || notifications.context.current(id),
          revealed: (id) => {
            if (resourceRequest?.id === id) setResourceReveal(undefined);
            else notifications.context.revealed(id);
          },
          headerBottom: () => toolbar.current?.getBoundingClientRect().bottom ?? 0,
          blockSurface:
            notifications.modalCount || recoveryRequired || quickSwitcher?.open
              ? 'covered'
              : panel === 'comments'
                ? 'comments'
                : panel
                  ? 'covered'
                  : 'page',
        }}
      >
        <QuickSwitcherModalPresence />
        <AnchorGoneContext value={anchorGone}>
          <AgentPresentation value={agents}>
            <AgentActivityProvider
              observation={liveError || archived ? undefined : view.agentActivity}
              messages={liveError || archived ? undefined : view.messageStates}
            >
              {view.pageType === 'shell' ? (
                <section className="page">
                  <AppHeader
                    page
                    title={view.title || snapshot.title}
                    // The dashboard names itself in its head row (#7305).
                    titleVisible={false}
                    remote={{ deviceName: transport.backendName }}
                  />
                  <main className="canvas">
                    {(view.shell || !endedError) && (
                      <ShellPage
                        title={view.title || snapshot.title}
                        shell={view.shell}
                        embed={embedded ? undefined : (pageId) => <EmbeddedPage pageId={pageId} />}
                      />
                    )}
                    {endedError && <EndedBody error={endedError} action={endedAction} />}
                  </main>
                </section>
              ) : (
                <PendingMessageContext
                  value={
                    transport.drafts
                      ? pendingMessageStore(transport.drafts, snapshot.id)
                      : undefined
                  }
                >
                  <ReplyPageReferenceContext value={replyPageScope}>
                    <ReplyBlockReferenceContext value={replyBlocks}>
                      <ThreadSendFailureProvider
                        key={snapshot.id}
                        store={pageSendFailures(transport, snapshot.id)}
                      >
                        <OutsideLinkContext value={requestOutsideLink}>
                          {content}
                        </OutsideLinkContext>
                      </ThreadSendFailureProvider>
                    </ReplyBlockReferenceContext>
                  </ReplyPageReferenceContext>
                </PendingMessageContext>
              )}
            </AgentActivityProvider>
          </AgentPresentation>
        </AnchorGoneContext>
      </ReplyNotificationContext>
    </CreatorDefaultProvider>
  );
}
/**
 * Colab's history inside the TMT web app. Another route's address (such as `/digest`) is never Colab's
 * location: the router keeps the last Colab one, so a module kept while another route shows never
 * loads, unloads or rewrites a page for that address (#5954).
 *
 * The router knows a page by its ID only. The address names a numbered page by its work number
 * (`/colab/p/W-116`, #8075): `parseLocation` and `createHref` map one to the other over the known
 * catalog. A number the catalog does not name yet is a short location, which reads it.
 */
function shellHistory(pages: () => KnownPages) {
  // Taken before the router wraps it: `settle` changes only what the address shows.
  const replaceState = window.history.replaceState.bind(window.history);
  const routed = (pathname: string) => {
    const written = pathname.startsWith('/colab/p/') && shortLocationPrefix(pathname, true);
    if (!written) return pathname;
    const id = numberedPage(pages(), written);
    return id ? `/colab/pages/${id}` : `/colab/short/${workNumber(written) ?? written}`;
  };
  const createHref = (path: string) =>
    path
      .replace(/^\/colab\/pages\/([^/?#]+)(?=[?#]|$)/, (route, id: string) => {
        const number = pages().find((row) => row.pageId === id)?.workNumber;
        return number ? shortLocation(number, true) : route;
      })
      .replace(/^\/colab\/short\/([^/?#]+)(?=[?#]|$)/, (route, selector: string) => {
        const number = workNumber(selector);
        return number ? shortLocation(number, true) : route;
      });
  let last: ReturnType<typeof createBrowserHistory>['location'] | undefined;
  const history = createBrowserHistory({
    createHref,
    parseLocation: () => {
      const own = location.pathname === '/colab' || location.pathname.startsWith('/colab/');
      if (last && !own) return last;
      const state = window.history.state;
      const pathname = routed(location.pathname);
      last = {
        href: pathname + location.search + location.hash,
        pathname,
        search: location.search,
        hash: location.hash,
        state: { ...state, __TSR_index: state?.__TSR_index ?? 0 },
      };
      return last;
    },
  });
  // Router pushes update its in-memory location before the browser URL is flushed. Keep that
  // location too, so leaving immediately after an in-app navigation cannot restore a stale page.
  history.subscribe(({ location: next }) => {
    if (next.pathname === '/colab' || next.pathname.startsWith('/colab/')) last = next;
  });
  /** Shows an open page by its number when it was opened by its ID, or its number was learned while
   * it loaded. The entry, its state and the router's own location stay as they are. */
  const settle = () => {
    history.flush();
    const { pathname } = history.location;
    if (!pathname.startsWith('/colab/pages/') || routed(location.pathname) !== pathname) return;
    const address = createHref(pathname);
    if (address !== location.pathname)
      replaceState(window.history.state, '', address + location.search + location.hash);
  };
  return { history, settle };
}

/** The `space` an owner link named, kept by `shellLocation` until the router knows its space. */
let linkSpace: string | undefined;
/**
 * Inside the TMT app Colab's routes are paths under `/colab/`. Links printed or saved before keep
 * working: the preview's `#/pages/<id>` and an owner fragment's `path=` become the same path, with
 * its reading or anchor hint as search keys. The module runs it before anything reads the location
 * (the paired bootstrap keeps only a canonical fragment).
 */
export function shellLocation() {
  const hash = location.hash.slice(1);
  const fragment = new URLSearchParams(hash);
  // An owner link names its space; the router checks it once it knows this space.
  linkSpace = fragment.get('space') ?? undefined;
  const short = /^\/colab\/p\/([A-Za-z0-9_-]{3,64})$/.exec(location.pathname)?.[1];
  let path: string | undefined;
  let keep = '';
  if (hash.startsWith('/')) path = hash;
  else if (fragment.get('path')) path = fragment.get('path')!;
  else if (short) {
    // The short link `/p/<id>` lands here; a thread (`#t=`) stays a fragment for the page. A work
    // number stays the address (`shellHistory` reads it); an ID prefix becomes its chooser's route.
    const number = workNumber(short);
    path = number ? `/p/${number}` : `/short/${short}`;
    if (fragment.has('t')) keep = location.hash;
  }
  if (!path) return;
  const keys = new URLSearchParams(location.search);
  const question = path.indexOf('?');
  if (question >= 0 && /^\/(?:work(?:\/list)?)?$/.test(path.slice(0, question))) {
    const routeSearch = new URLSearchParams(path.slice(question));
    for (const key of routeSearch.keys()) keys.delete(key);
    for (const [key, value] of routeSearch) keys.append(key, value);
    path = path.slice(0, question);
  }
  for (const key of ['read', 'anchor', 'open'])
    if (fragment.has(key)) keys.set(key, fragment.get(key)!);
  const search = keys.size ? `?${keys}` : '';
  if (
    /^\/(?:all|work(?:\/list)?|settings|templates|pages\/[0-9a-f-]+|(?:p|short)\/[A-Za-z0-9_-]{3,64})?$/.test(
      path,
    )
  ) {
    const address = `/colab${path}${search}${keep}`;
    // A module that comes back reads its own address again: nothing to change.
    if (address !== location.pathname + location.search + location.hash)
      history.replaceState(history.state, '', address);
  }
}
export function createAppRouter(transport: PageTransport, space?: string, pages: KnownPages = []) {
  let knownPages = pages;
  // An owner link to another space opens the blocked view, never a page of this one.
  if (inShell() && space && linkSpace !== undefined && linkSpace !== space)
    window.history.replaceState(window.history.state, '', '/colab/blocked');
  linkSpace = undefined;
  const shell = inShell() ? shellHistory(() => knownPages) : undefined;
  const history = shell
    ? shell.history
    : space
      ? createBrowserHistory({
          parseLocation: () => {
            const fragment = new URLSearchParams(location.hash.slice(1));
            const prefix = location.pathname.startsWith('/p/') ? location.pathname.slice(3) : '';
            let path: string;
            let hint: PageHint | undefined;
            let workSearch = '';
            if (publicEntry()) {
              try {
                const target = entryOpenTarget();
                const page = listedPage(knownPages, prefix);
                const params = new URLSearchParams(location.search);
                path = !prefix
                  ? params.get('work') === 'list'
                    ? WORK_LIST_PATH
                    : WORK_HOME_PATH
                  : page
                    ? `/pages/${page}`
                    : `/short/${prefix}`;
                if (path === WORK_HOME_PATH) {
                  params.delete('work');
                  workSearch = params.size ? `?${params}` : '';
                }
                // A thread names a place inside the page; a reading or shell anchor is a page hint.
                if (target && !('thread' in target) && !isListPath(path) && path !== WORK_HOME_PATH)
                  hint = target;
              } catch {
                path = '/blocked';
              }
            } else {
              path = fragment.get('space') === space ? (fragment.get('path') ?? '/') : '/blocked';
              hint = ownerPageHint(new URL(location.href), space);
              const question = path.indexOf('?');
              if (question >= 0 && /^\/(?:work)?$/.test(path.slice(0, question))) {
                workSearch = path.slice(question);
                path = path.slice(0, question);
              }
            }
            if (
              !/^\/(?:all|work(?:\/list)?|pages\/[0-9a-f-]+|short\/(?:[0-9a-f-]{8,36}|[A-Za-z]{1,6}-[0-9]{1,19}))?$/.test(
                path,
              )
            )
              path = '/blocked';
            const search = hint
              ? hintSearch(hint)
              : isListPath(path)
                ? storedListSearch(window.history.state)
                : path === WORK_HOME_PATH || path === '/work'
                  ? workSearch
                  : '';
            return {
              href: path + search,
              pathname: path,
              search,
              hash: '',
              state: {
                ...window.history.state,
                __TSR_index: window.history.state?.__TSR_index ?? 0,
              },
            };
          },
          createHref: (routerPath) => {
            // The list's search is never part of the address (see `keepListSearch`).
            const path = isListPath(routerPath) ? WORK_LIST_PATH : routerPath;
            if (!publicEntry()) return ownerReadingHref(path, location.pathname, space);
            if (path === WORK_LIST_PATH) return '/colab/?work=list';
            if (path === WORK_HOME_PATH || path.startsWith('/?')) return `/colab${path}`;
            const { route, hint } = splitPageHint(path);
            const id = route.replace(/^\/(?:pages|short)\//, '');
            if (route === '/' || !pageSelector(id)) return '/colab/';
            const current = location.pathname.startsWith('/p/') ? location.pathname.slice(3) : '';
            // The address keeps the selector it was opened by; otherwise it names the page by its
            // work number, else its shortest unique prefix (#7677).
            const target = route.startsWith('/pages/')
              ? pageSelector(current) === current && listedPage(knownPages, current) === id
                ? current
                : pageHandle(
                    knownPages.find((row) => row.pageId === id) ?? {
                      pageId: id,
                      shortLength: id.length,
                    },
                  )
              : id;
            const tail = hint
              ? hintFragment(hint)
              : target === current && location.hash.startsWith('#t=')
                ? location.hash
                : '';
            return `/p/${target}${tail}`;
          },
        })
      : createHashHistory();
  if (space) keepListSearch(history);
  const router = createRouter({
    routeTree: root.addChildren([
      work.addChildren([workOverview, workList]),
      oldWork,
      allPages,
      page,
      shortPage,
      colabSettings,
      templates,
      blocked,
      design,
      designPage,
    ]),
    history,
    // Back and Forward restore list and page positions (#6612, #7570). Each history entry has its own
    // place, so a new visit to the same address starts at the top as before.
    scrollRestoration: inShell() || (({ location }) => location.pathname.startsWith('/pages/')),
    getScrollRestorationKey: (location) => location.state.__TSR_key ?? location.href,
    // Design and Work each keep their scroll element across views. Start a new view at the top
    // while preserving each history entry's position on Back and Forward.
    scrollToTopSelectors: ['.design-workspace', '.work-frame'],
    // In the TMT app the router's paths sit under /colab/, or at the root when the shell mounted
    // this module for Design at /design/ (#5873), where its /design routes match as they are.
    ...(inShell() ? { basepath: designBase() === '/design' ? '/' : '/colab' } : {}),
    context: {
      transport,
      space,
      managedList: {},
      rememberPages: (pages) => (knownPages = pages),
      rememberPage: ({ id, workNumber }) => {
        if (workNumber && !knownPages.some((row) => row.pageId === id && row.workNumber))
          knownPages = [
            ...knownPages.filter((row) => row.pageId !== id),
            { ...knownPages.find((row) => row.pageId === id), pageId: id, workNumber },
          ];
      },
      numberedPage: (selector) => numberedPage(knownPages, selector),
    },
  });
  if (shell) router.subscribe('onResolved', shell.settle);
  router.subscribe('onResolved', () => void buildWatch.check());
  return router;
}
declare module '@tanstack/react-router' {
  interface Register {
    router: ReturnType<typeof createAppRouter>;
  }
}
