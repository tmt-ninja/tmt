import type { DesignSystemSource } from './design-system.js';
import type { EditLockRecord } from './edit-locks.js';
import type { ActivityObservation } from './agent-activity.js';
import type { MessageStates } from './message-state.js';
import type { RemotePresence } from './remote-presence.js';
import type { CompactReport, PageUsage } from './page-usage.js';
import type { attachment } from '@tmt/colab-client';
import type { ThreadPresentation } from './thread-status-presentation.js';
import type { ThreadStatusCoordinator } from './thread-status-coordinator.js';
import type { ThreadBinding } from './thread-store.js';
import type { DocumentFiles } from './document-files.js';
import type { DiscussionRef, ThreadView } from './thread-records.js';
import type { AskBinding, PageAsk } from './ask-panel.js';
import type { ExportBundle } from './export.js';
import type { ManagementPort } from './management.js';
import type { ReadingDetails } from './reading-details.js';
import type { OwnState, Projection } from './fold-protocol.js';
import type {
  BlocksResult,
  MetadataAction,
  SubpageBatchBody,
  SubpageBatchResult,
  WorkAction,
} from './save.js';
import type { BlockDraft } from './block-drafts.js';
import type { BlockOp } from './block-model.js';
export interface AloneTopic {
  readonly id: string;
  /** Its `T-...` name. */
  readonly code: string;
  /** The title of the page. */
  readonly page: string;
}
export interface PageView extends Projection {
  /** Unsigned owner-local work observations; absent on readers or when unavailable. */
  readonly workFacts?: import('./reading-details.js').WorkFactView;
  /** Owner-local labels for admitted to-do blocks, absent to readers. */
  readonly todoNumbers?: Readonly<Record<string, string>>;
  /** The local, per-binding order of the content this view shows: higher is newer. It orders views
   * of one binding only and is never sent over the wire (#6005). */
  readonly seq?: number;
  /** The topic that is all of this page, opened on its own, and the page it is in (#9479). */
  readonly topic?: AloneTopic;
  /** Verified only after catch-up; false once a non-owner content writer is admitted. */
  readonly ownerOnlyContent?: boolean;
  /** Verified owner-only content including a proven prior-epoch baseline. */
  readonly ownerOnlyWorkBundle?: boolean;
  /** The manual state of an ordinary page; a shell has none. */
  readonly state?: 'todo' | 'in-progress' | 'done' | null;
  readonly progress?: import('./bootstrap.js').PageProgress | null;
  /** The document is shown, but its threads and asks are still being verified: `threads`, `asks`
   * and `threadPresentations` are absent, never empty, so nothing unverified reads as verified. */
  readonly discussionPending?: boolean;
  /** The mounted attachment binding can read its verified document list. */
  readonly attachmentsReady?: boolean;
  readonly archived?: boolean;
  readonly ownData?: boolean;
  readonly own?: OwnState;
  readonly asks?: readonly PageAsk[];
  readonly threads?: readonly ThreadView[];
  /** Latest authenticated identity lock actions; current presence remains a separate observation. */
  readonly editLocks?: readonly EditLockRecord[];
  readonly threadPresentations?: readonly ThreadPresentation[];
  readonly askUnavailable?: boolean;
  readonly agentActivity?: ActivityObservation;
  readonly messageStates?: MessageStates;
}
import type { NamedPages, NamedTopics, PageActivity, ProjectPins } from './bootstrap.js';
import type { DraftStore } from './draft-store.js';
import type { RetentionInfo } from './expiry.js';
export interface PageSummary extends Partial<RetentionInfo> {
  readonly workNumber?: string;
  /** How much of its ID is its own, when the usual 8 characters are not (`ListedPage`). */
  readonly shortLength?: number;
  readonly state?: PageView['state'];
  readonly progress?: PageView['progress'];
  readonly stateError?: 'page-unavailable';
  readonly id: string;
  readonly title: string;
  /** No usable browser-local title has been cached yet. */
  readonly titleMissing?: boolean;
  readonly sharing: 'private' | 'link' | 'public';
  readonly archived?: boolean;
  /** Display-only projects from the owner store; absent where a source has none (fixtures, a reader). */
  readonly projects?: readonly string[];
  /** Pinned by the owner (display-only): the list leads with these, in the order the owner gives. */
  readonly pinned?: boolean;
  /** The owner's display-only summary (comment count, pending-item count, the creator); absent until derived. */
  readonly summary?: PageActivity;
  /** `shell` for a shell page, `blocks` for a page of blocks; absent where the list does not say. The
   * app admits only `blocks` from the owner list, and no serve sends it yet (#9038). */
  readonly pageType?: Projection['pageType'];
}
export interface PageSnapshot extends PageSummary {
  readonly topic?: PageView['topic'];
  /** Validated mounted-owner hint, absent from documents and reader projections. */
  readonly ticketRepository?: string;
  readonly attachments?: Projection['attachments'];
  readonly historyReclaimedAtMs?: number;
  readonly todoNumbers?: PageView['todoNumbers'];
  readonly workFacts?: PageView['workFacts'];
  readonly owner?: Projection['owner'];
  readonly priority?: Projection['priority'];
  readonly next?: Projection['next'];
  /** The page's icon (`meta.icon`, #6997). */
  readonly icon?: Projection['icon'];
  readonly blocked?: Projection['blocked'];
  /** The page's chosen layout (`meta.layout`); absent is `freeform`. */
  readonly layout?: Projection['layout'];
  /** Why a canvas page draws its own frame (`meta.layoutReason`). */
  readonly layoutReason?: Projection['layoutReason'];
  /** As on the view: the threads and asks follow through the binding once verified. */
  readonly discussionPending?: boolean;
  /** The mounted attachment binding can read its verified document list. */
  readonly attachmentsReady?: boolean;
  readonly shell?: Projection['shell'];
  readonly blocks?: Projection['blocks'];
  /** The whiteboard that the page keeps, if it is one. */
  readonly board?: Projection['board'];
  readonly seq?: PageView['seq'];
  /** A first hint: the binding decides again before each owner-only read. */
  readonly ownerOnlyContent?: PageView['ownerOnlyContent'];
  readonly ownerOnlyWorkBundle?: PageView['ownerOnlyWorkBundle'];
  readonly convertedAt?: Projection['convertedAt'];
  readonly topicOf?: Projection['topicOf'];
  /** The page's sub-pages and summary (`meta.work`); never on a dashboard. */
  readonly work?: Projection['work'];
  readonly pageState?: Projection['pageState'];
  readonly resources?: Projection['resources'];
  readonly questions?: Projection['questions'];
  readonly originalAuthor?: Projection['originalAuthor'];
  readonly publisherAgent?: Projection['publisherAgent'];
  readonly source: string;
  readonly binding?: PageBinding;
  readonly ownData?: boolean;
  readonly own?: OwnState;
  readonly asks?: readonly PageAsk[];
  readonly threads?: readonly ThreadView[];
  /** Latest authenticated identity lock actions; current presence remains a separate observation. */
  readonly editLocks?: readonly EditLockRecord[];
  readonly threadPresentations?: readonly ThreadPresentation[];
  readonly askUnavailable?: boolean;
  readonly agentActivity?: ActivityObservation;
  readonly messageStates?: MessageStates;
}
/** What a Save did: `merged` when the page had changed meanwhile and the edit was merged into it. */
export interface SaveOutcome {
  merged: boolean;
}
/** What a block batch could not apply: a whole-text op's typed hunks that overlapped another
 * writer's change under `overlap: 'remote'` (empty under `both`, and after a lost reply). */
export interface BlocksOutcome {
  droppedHunks: NonNullable<BlocksResult['receipt']>['droppedHunks'];
  /** The first `PageView.seq` that shows the commit: a view with a lower one predates it. */
  seq: number;
}
/** What a work action made: the page of a `subpage.create`. */
export interface WorkOutcome {
  /** The page a committed `subpage.create` made and attached. */
  childPage?: string;
}
export type MetadataRevisionScope =
  | 'page-state'
  | 'conversion'
  | 'title'
  | 'icon'
  | 'team'
  | { readonly resourceKey: string };

/** Throws when a batch may not go to the page with these blocks. It is asked each time before the batch
 * leaves, also when a lost one goes out again. */
export type BlocksGuard = (blocks: NonNullable<PageView['blocks']>) => void;

export interface PageBinding {
  /** Local block drafts for a verified mounted page, with live owner admission checked at use. */
  readonly blockDrafts?: import('./block-drafts.js').BlockDraftStore;
  /** Trusted current-epoch content provenance; absent means not proven owner-only. */
  ownerOnlyContent?(): boolean;
  ownerOnlyWorkBundle?(): boolean;
  readonly ask?: AskBinding;
  readonly discussion?: ThreadBinding;
  readonly status?: ThreadStatusCoordinator;
  /** Files attached to the page document. */
  readonly files?: DocumentFiles;
  markThreadStatusSeen?(thread: DiscussionRef): void;
  reconnect?(): Promise<boolean>;
  subscribe(publish: (value: PageView) => void, failed: (error: Error) => void): () => void;
  /** Save the source the editor opened as `base` changed into `source`, merging it into a page
   * that moved meanwhile; a typed change also sets or removes document attachment references. */
  edit(source: string, base: string, attachments?: attachment.DocumentChange): Promise<SaveOutcome>;
  /** Whether this device may change the page's work (the owner device's alone). */
  canWork?(): boolean;
  /** One closed work action, committed by the serve; the new value follows through `subscribe`.
   * Throws `SaveRefused` with the serve's code (`COLAB_LINK_REFUSED`, `COLAB_STALE_BASE`, …). */
  work?(
    action: WorkAction,
    body: Record<string, unknown>,
    operationId?: string,
  ): Promise<WorkOutcome>;
  /** Read the retained outcome of a work operation without issuing it again. */
  workStatus?(operationId: string): Promise<WorkOutcome>;
  /** Create an ordered batch or inspect its retained/running outcome using the same ID. */
  subpageBatch?(operationId: string, body: SubpageBatchBody): Promise<SubpageBatchResult>;
  subpageBatchStatus?(operationId: string): Promise<SubpageBatchResult>;
  /** Why one batch of these ops cannot be sent, asked before the page shows it. */
  blocksOver?(ops: readonly BlockOp[]): import('./page-channel.js').TooLarge | undefined;
  /** One batch of a structured page's block ops (#6004), merged and committed by the serve; it
   * resolves once the page shows the commit, with the typed hunks a whole-text op could not apply.
   * Throws `SaveRefused` with the serve's code (`COLAB_BLOCK_BAD_AFTER`, …). */
  /** The exact text of the blocks, on a page of the page store (#8101). */
  readonly texts?: import('./page-channel.js').OrderedTexts;
  /** What its parts found out last, which a return to it starts from. */
  readonly last?: import('./kept-pages.js').LastKnown;
  /** What left a page of the page store and can come back (#8101), while this tab may ask. */
  readonly earlier?: import('./page-channel.js').EarlierContent;
  blocks?(
    ops: readonly BlockOp[],
    attachments?: attachment.DocumentChange,
    guard?: BlocksGuard,
  ): Promise<BlocksOutcome>;
  /** The page is one topic of a page, opened on its own (`topic-alone.ts`). */
  readonly inTopic?: boolean;
  /** Whether its page has this block now, also outside the topic. */
  pageHas?(block: string): boolean;
  /** Those of the page's drafts that are of this topic's blocks; the others wait on the page. */
  topicDrafts?(drafts: readonly BlockDraft[]): Promise<BlockDraft[]>;
  /** Metadata writes belong only to the authenticated owner device, independently of Work. */
  canMetadata?(): boolean;
  /** Invalidate optional owner progress after an already-observed child state changes. */
  refreshProgress?(): void;
  changeTitleMatch?(url: string, ignore: boolean): Promise<void>;
  /** Freeze the verified revision when opening an editor, never silently retarget a stale choice. */
  metadataRevision?(
    shown: Pick<PageView, 'questions' | 'pageState'> &
      Partial<
        Pick<
          PageView,
          | 'source'
          | 'pageType'
          | 'blocks'
          | 'convertedAt'
          | 'title'
          | 'icon'
          | 'resources'
          | 'team'
          | 'owner'
        >
      >,
    scope?: MetadataRevisionScope,
  ): Promise<string>;
  metadata?(
    action: MetadataAction,
    body: Record<string, unknown>,
    expectedRevision: string,
  ): Promise<void>;
  /** How full the page is, from the serve. Present only where this device may save. */
  usage?(): Promise<PageUsage>;
  /** Combine this serve's own stream and report what changed. Present only where `usage` is. */
  compact?(): Promise<CompactReport>;
  /** `designSystems` is where the page's frame reads its pinned design system (#6157). */
  export(designSystems?: DesignSystemSource): Promise<ExportBundle>;
  close(): void;
}
export interface SpaceHome {
  readonly title: string;
  /** Every project of the space, those with no page too; absent where a source has none. */
  readonly projects?: readonly string[];
  /** The owner's side-menu projects; absent where a source has none (the menu then lists every project). */
  readonly projectPins?: ProjectPins;
  readonly projectPrefixes?: import('./bootstrap.js').Bootstrap['projectPrefixes'];
  readonly projectOrdersOmitted?: readonly string[];
  readonly projectOrders?: import('./bootstrap.js').Bootstrap['projectOrders'];
  readonly pages: readonly PageSummary[];
}

/** Shared across a bounded group of read-only page folds, including failed reads. */
export interface TitleReadBudget {
  remainingBytes: number;
}

/** App data port. Mounted adapters own authentication and admission;
 * neither HTML nor the renderer receives that adapter or its capabilities. */
export interface DesignLibraryIntakeSource {
  readonly package: string;
  readonly version: string;
  readonly sourceUrl: string;
  readonly source: string;
}

/** The Libraries dialog's autocomplete (#7826): a search, or one package's tags or full list. */
export type DesignLibraryLookup =
  | { readonly search: string }
  | { readonly package: string; readonly all?: true };
export interface DesignLibraryLookupResult {
  readonly packages?: readonly {
    readonly name: string;
    readonly version: string;
    readonly description?: string;
  }[];
  readonly tags?: Readonly<Record<string, string>>;
  readonly versions?: readonly string[];
}

export interface PageTransport {
  /** Owner Design chrome only: registry data shown as text; it downloads and stores nothing. */
  lookupDesignLibrary?(request: DesignLibraryLookup): Promise<DesignLibraryLookupResult>;
  /** Owner Design chrome only. This is the one explicit download operation. */
  /** `version` is exact, or an allowlisted peer's caret `range` (#8033) that the native side
   * resolves once; the result names the exact version. */
  intakeDesignLibrary?(
    name: string,
    version: string | { readonly range: string },
  ): Promise<DesignLibraryIntakeSource>;
  readonly orderAgents?: Pick<
    import('./ask-remote.js').RemoteClient,
    'listAgents' | 'send' | 'terminalSendsOffered' | 'terminalSends' | 'answerTerminalSend'
  >;
  /** Mounted-door snapshot only; absent for hosted and detached adapters. */
  readonly remotePresence?: RemotePresence;
  /** Display-only name from the mounted session device context. */
  readonly backendName?: string;
  /** Device-local unsent-draft persistence; absent means drafts stay in memory. */
  readonly drafts?: DraftStore;
  readonly blockDrafts?: import('./block-drafts.js').BlockDraftStore;
  readonly management?: ManagementPort;
  /** This browser is on another machine than the space (#8762): it reads, edits and comments.
   * Management, agents and their windows stay with the machine's own browser. */
  readonly elsewhere?: boolean;
  /** Tells once that this browser may not open the space any more. */
  readonly access?: import('./access-end.js').AccessEnd;
  /** The space's page list. A `signal` that aborts ends the read: a reader that leaves cancels it. */
  spaceHome(signal?: AbortSignal): Promise<SpaceHome>;
  /** The pages an ID prefix or a work number names, deleted ones included: for a selector that
   * names no listed page for certain. */
  namedPages?(selector: string, signal?: AbortSignal): Promise<NamedPages>;
  /** The topics of the space that `T-...` names (#9479). */
  namedTopics?(selector: string, signal?: AbortSignal): Promise<NamedTopics>;
  /** Owner-only (#6474): the last observed activity of the named page owners, one bounded batch. */
  workActivity?(
    owners: readonly string[],
    signal: AbortSignal,
  ): Promise<Record<string, import('./reading-details.js').OwnerActivityView>>;
  /** Owner-only (#6474): one page's work facts, read when a Work home row's details open. */
  workFacts?(
    pageId: string,
    signal: AbortSignal,
    options?: import('./reading-details.js').WorkFactOptions,
  ): Promise<import('./reading-details.js').WorkFactView>;
  /** Optional, owner-only cached reading metadata. No page subscription, fold or publication. */
  readingDetails?(id: string, signal: AbortSignal): Promise<ReadingDetails>;
  /** A verified title only: no editor, discussion or live subscription. */
  readTitle?(id: string, budget: TitleReadBudget, signal: AbortSignal): Promise<string | undefined>;
  /** `before` is the binding that this one takes the place of, where the same page is opened again. */
  page(id: string, signal?: AbortSignal, before?: PageBinding): Promise<PageSnapshot>;
  /** Whether this window still holds the page, so that opening it only draws. */
  keeps?(id: string): boolean;
  /** The owner's live page list (contract: Live page list): `changed` hears every page's content
   * revision, once known and again whenever the list moves, over one held read per tab and no page
   * connection. A content revision moves only when the page's own content does, not on another
   * page's create, share or archive. Absent where no owner list exists (hosted, readers, fixtures). */
  watchPages?(changed: (contents: ReadonlyMap<string, string>) => void): () => void;
}

/** Detached, read-only local fixture adapter; not a persisted or authenticated backend. */
export function localTransport(title: string, input: readonly PageSnapshot[]): PageTransport {
  const pages = new Map(input.map((page) => [page.id, Object.freeze({ ...page })]));
  if (pages.size !== input.length) throw new Error('Duplicate local page ID');
  return {
    async spaceHome() {
      return {
        title,
        pages: [...pages.values()].map(({ id, title, sharing, pageType }) => ({
          id,
          title,
          sharing,
          ...(pageType ? { pageType } : {}),
        })),
      };
    },
    async page(id) {
      const page = pages.get(id);
      if (!page) throw new Error('Unknown page');
      return { ...page };
    },
  };
}
