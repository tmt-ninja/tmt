import { waitReadmitDelay } from './readmit.js';
import { recoveryDiagnostics } from './recovery-diagnostics.js';
import {
  pageMoved,
  ProgressReads,
  readReadingDetails,
  readWorkFacts,
  readWorkNumbers,
  type WorkFactView,
} from './reading-details.js';
import { readEditLocks } from './edit-locks.js';
import { canonical } from './closed.js';
import type { CompactReport, PageUsage } from './page-usage.js';
import { disclosureScope } from './attachment-service.js';
import { LiveDocumentFiles, type DocumentFiles } from './document-files.js';
import { pageHandle } from './short-links.js';
import { commentsForAnswerBatch } from './answer-batch.js';
import { inspectQuestions } from './questions.js';
import {
  type AnswerBinding,
  askedForm,
  bindAnswers,
  blockQuestion,
  formDigest,
} from './question-form.js';
import { ThreadStore, askedComment, commentForAsk, conversationForAsk } from './thread-store.js';
import type { ThreadView } from './thread-records.js';
import { readThreads, type DiscussionRef } from './thread-records.js';
import { ThreadStatusCoordinator } from './thread-status-coordinator.js';
import { statusNotificationForAsk } from './thread-status-notification.js';
import { projectThreadPresentations } from './thread-status-presentation.js';
import { retryLeft } from './ask-record-store.js';
import { VerifiedAsks } from './ask-records.js';
import { ThreadStatusSeen } from './thread-status-view.js';
import { askTodoFrom, todoInsertOps } from './ask-todo.js';
import type { PageAsk } from './ask-panel.js';
import { type BlockEntry, onPage } from './blocks.js';
import { ownerBlockDraftStore, type BlockDraftStore } from './block-drafts.js';
import { LiveAsk, pageAsks } from './live-ask.js';
import { attachment, digest, encodeBinary, requireValue, text as bytesOf } from '@tmt/colab-client';
import type { Bootstrap, PageInfo } from './bootstrap.js';
import { ReopenFailedError, type Registration } from './registration.js';
import type {
  BlocksGuard,
  BlocksOutcome,
  MetadataRevisionScope,
  PageBinding,
  PageSnapshot,
  PageView,
  SaveOutcome,
  WorkOutcome,
} from './transport.js';
import { SessionEndedError, SessionEvictedError, type RemoteClient } from './ask-remote.js';
import { classify, passes, ResumeRejected, SYNC_DISCONNECTED } from './connection-state.js';
import { Admission } from './admission.js';
import { shareView } from './share-view.js';
import type { KeptPage, KeptPages, LastKnown, ShownPart } from './kept-pages.js';
import { blocksOverFrame, Connection, SAVE_REPLY_MS, type RetainedFold } from './connection.js';
import { PageChannel } from './page-channel.js';
import { Writer, type OwnCompaction } from './writer.js';
import {
  SAVE_REOPEN_MS,
  COMMIT_POSITION_PROTOCOL,
  type AppliedThrough,
  SaveNotApplied,
  SaveOutcomeUnknown,
  SaveRefused,
  SaveTooLarge,
  settled,
  unfinished,
  settledAgainst,
  type BlocksResult,
  type SaveResult,
  type WorkAction,
  type MetadataAction,
  type WorkResult,
  type SubpageBatchBody,
  type SubpageBatchResult,
} from './save.js';
import type { BlockOp } from './block-model.js';
import { hunksOf } from './save-hunks.js';
import { copyOfBoard } from './board/boards.js';
import { lateCode } from './code-unavailable.js';
import type { ExportBundle } from './export.js';
import { hex } from './hex.js';
import { loadDialogs } from './late-dialogs.js';
import type { DesignSystemSource } from './design-system.js';
import { text } from './strings.js';
import { RecoveryRequiredError } from './session-recovery.js';
import { pageHidden, addVisibilityListener, removeVisibilityListener } from './page-visibility.js';

class ConnectionReadyTimeout extends Error {}

/** Bound a pending connection without cancelling or replaying an operation. */
async function connectionBefore<T>(connection: Promise<T>, deadline: number): Promise<T> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  try {
    return await Promise.race([
      connection,
      new Promise<never>((_, reject) => {
        timer = setTimeout(
          () => reject(new ConnectionReadyTimeout('Page connection timed out')),
          Math.max(0, deadline - Date.now()),
        );
      }),
    ]);
  } finally {
    clearTimeout(timer);
  }
}

export interface LiveSession {
  registration: Registration;
  remote: RemoteClient | null;
}
export interface LiveSessionOwner {
  /** This browser is on another machine than the space (#8762). */
  readonly elsewhere?: boolean;
  /** For a browser that can lose the machine without notice: runs `lost` each time it gave no
   * answer. Returns the end of it. */
  onLost?(lost: () => void): () => void;
  refreshSharing?(registration: Registration): Promise<PageInfo['sharing']>;
  rememberTitle?(page: string, title: string, registration: Registration): Promise<void>;
  recover?(): Promise<boolean>;
  reconnect(previous: Registration): Promise<LiveSession>;
}

interface LiveOpen {
  replaceSession: boolean;
  pending: boolean;
  registration: Registration;
  remote: RemoteClient | null;
  connection: Connection | null;
  started: number;
  attachmentsTimed?: boolean;
  paintScheduled?: boolean;
}

/** How long a lost connection waits for Remote to say why. Remote can take up to 40 s to answer, and
 * until then the page still reads as live although nothing reaches it (#8174). */
const DIAGNOSIS_MS = 5_000;

/** A failure that passes waits for the page's silent retry. Any other refusal of a fresh open ends the
 * page with its typed reason. */
function waitsWhenPassing(error: unknown): never {
  throw passes(error) ? new RecoveryRequiredError(error as Error) : error;
}

/** Mounted update-only page binding. A fresh reconnect reconstructs from seq 1;
 * unsupported history is a blocking failure rather than a partial projection. */
/** Whether a page lists exactly these descriptors, in this order, every field equal. The page
 * decodes each one with its own key order, so only the order of keys is ignored (#6162). */
export function sameDescriptors(
  shown: readonly attachment.AttachmentDescriptor[],
  expected: readonly attachment.AttachmentDescriptor[],
) {
  return canonical(shown) === canonical(expected);
}

// Only JSON trees from the admitted document and its discussion are shared. Mark
// every node ourselves, since a shallow freeze alone says nothing about its children.
const immutable = new WeakSet<object>();
function shareTree<T>(value: T): T {
  const pending: unknown[] = [value];
  while (pending.length) {
    const node = pending.pop();
    if (!node || typeof node !== 'object' || immutable.has(node)) continue;
    Object.freeze(node);
    immutable.add(node);
    for (const child of Object.values(node)) pending.push(child);
  }
  return value;
}

export class Live implements PageBinding {
  /** The exact page cuts associated with recent displayed metadata fences. */
  #metadataCuts = new Map<string, string>();
  ask?: LiveAsk;
  readonly discussion: ThreadStore;
  readonly status: ThreadStatusCoordinator;
  readonly files: DocumentFiles;
  readonly blockDrafts?: BlockDraftStore;
  #progressReads: ProgressReads;
  #answerRefs = '';
  #answerBindings?: AnswerBinding[];
  /** The answers known when the latest bindings read began, and when the one shown began. */
  #bindingsAsking: ReadonlySet<string> = new Set();
  #bindingsAsked: ReadonlySet<string> = new Set();
  #progressKey?: string;
  #progressSource?: string;
  #progress: PageView['progress'] = null;
  #remote: RemoteClient | null = null;
  #seen?: { deviceId: string; value: ThreadStatusSeen };
  #observation: AbortController | null = null;
  #refreshOlderAsks = true;
  #views = Promise.resolve();
  /** The first view whose threads and asks were verified has been published. Until then the page
   * shows the document alone (`discussionPending`) rather than wait for that crypto (#3894). */
  #discussionVerified = false;
  #processingViews = false;
  #pendingView: { value: PageView; admission: Admission; open: LiveOpen } | null = null;
  #admitted: PageView = { source: '', title: '' };
  /** The page's content where the page store has it. */
  readonly texts: PageChannel;
  readonly last: LastKnown;
  #connection: Connection | null = null;
  #current: Promise<Connection>;
  #writer: Writer;
  #closed = false;
  #unwatch: (() => void) | undefined;
  #retainedFold: RetainedFold | null = null;
  /** The discussion as the page was left with it, shown until this connection has verified its own.
   * It goes with the kept state: a page that is read from the start shows none of it. */
  #before: ShownPart['discussion'];
  #discardFold() {
    this.#retainedFold?.fold.close();
    this.#retainedFold = null;
  }
  #shownDiscussion(): ShownPart['discussion'] {
    const view = this.#threadProjection?.view;
    if (!view) return this.#before;
    const { own, asks, threads, threadPresentations, editLocks } = view;
    return { own, asks, threads, threadPresentations, editLocks };
  }
  /** A page that is left while it is live and whole keeps its state for the way back, and so does
   * one that is waiting for its connection to come back: only a lost connection retains a fold. */
  #left(): KeptPage | undefined {
    if (!this.kept || (this.#error && !this.#retainedFold) || !this.texts.idle) return;
    const state = this.#connection?.leave() ?? this.#retainedFold;
    if (!state) return;
    this.#retainedFold = null;
    return {
      state,
      texts: this.texts.hold(),
      asks: this.#verifiedAsks,
      last: this.last,
      shown: {
        discussion: this.#shownDiscussion(),
        workFacts: this.#workFacts?.known ? this.#workFacts : undefined,
        todoNumbers: this.#todoNumbers,
      },
    };
  }
  #opening: LiveOpen | null = null;
  #attempts = 0;
  #ownerDevice = false;
  #diagnosing: LiveOpen | null = null;
  #projection: PageView = { source: '', title: '' };
  #todoNumbers: Record<string, string> = {};
  #todoKey = '';
  #todoGeneration = 0;
  #todoRetryGeneration = 0;
  #todoTimer?: ReturnType<typeof setTimeout>;
  #workFacts?: WorkFactView;
  #workFactsRequest?: AbortController;
  #workFactsTimer?: ReturnType<typeof setTimeout>;
  #workFactsDirty = false;
  /** The last read answered `known: false` (the page is being recomputed) while an earlier one was
   * known: that earlier status stays shown, and the next ready detail reads again (#6636). */
  #workFactsPending = false;
  #threadProjection?: { connection: Connection; admission: Admission; view: PageView };
  #listeners = new Set<{ publish(value: PageView): void; failed(error: Error): void }>();
  #verifiedAsks = new VerifiedAsks();
  #error: Error | null = null;
  #recovering: Promise<boolean> | null = null;
  #dropStarted: number | undefined;
  #diagnostics = false;
  constructor(
    readonly mount: URL,
    readonly bootstrap: Bootstrap,
    public registration: Registration,
    readonly page: PageInfo,
    readonly signal?: AbortSignal,
    remote: RemoteClient | null = null,
    private sessionOwner?: LiveSessionOwner,
    before?: Pick<Live, 'last' | 'texts'>,
    /** The state of pages this window left; going back to one reads only what changed (#8815). */
    private readonly kept?: KeptPages,
  ) {
    const left = kept?.take(page.pageId);
    this.#retainedFold = left?.state ?? null;
    if (left) {
      this.#verifiedAsks = left.asks;
      this.#before = left.shown.discussion;
      this.#workFacts = left.shown.workFacts;
      this.#todoNumbers = { ...left.shown.todoNumbers };
    }
    // What is typed in this tab goes on where it was, and so does the order of what it shows: a
    // save the binding before still waits for ends in the same order.
    this.texts = (before?.texts ?? left?.texts ?? new PageChannel()).hold();
    left?.texts.close();
    this.last = before?.last ?? left?.last ?? {};
    this.#diagnostics = !!(sessionOwner && registration.remoteSession && registration.issuer);
    this.#unwatch = sessionOwner?.onLost?.(() => {
      if (this.#connection?.active) this.#connection.close(new Error(SYNC_DISCONNECTED));
    });
    if (sessionOwner && registration.remoteSession && registration.issuer) {
      this.blockDrafts = ownerBlockDraftStore(bootstrap.space, registration.deviceId, () => {
        const connection = this.#connection;
        if (
          this.#closed ||
          this.#error ||
          this.signal?.aborted ||
          this.#opening?.pending ||
          !connection?.active ||
          !this.registration.remoteSession ||
          !connection.admission.ownerDevice(this.registration.deviceId)
        )
          return undefined;
        return { root: encodeBinary(connection.admission.owner), session: connection };
      });
    }
    this.#progressReads = new ProgressReads(
      async (signal) => {
        const includeBindings = this.#answerRefs !== '' && this.#answerRefs !== '[]';
        this.#bindingsAsking = new Set(
          includeBindings
            ? (JSON.parse(this.#answerRefs) as [string, string, string][]).map(
                ([writer, id]) => `${writer}:${id}`,
              )
            : [],
        );
        let details = await readReadingDetails(
          this.mount,
          this.page.pageId,
          signal,
          includeBindings,
        );
        for (const delay of [100, 250, 500, 1000, 2000]) {
          if (details.state !== 'pending' || !includeBindings) break;
          await waitReadmitDelay(delay, signal);
          details = await readReadingDetails(this.mount, this.page.pageId, signal, true);
        }
        return details;
      },
      (detail) => {
        if (this.#closed || this.#error) return;
        if (detail?.state === 'ready' && (!this.#workFacts?.known || this.#workFactsPending))
          this.#refreshWorkFacts();
        const progress =
          detail?.state === 'ready' && detail.pageState === this.#admitted.state
            ? (detail.progress ?? null)
            : null;
        const bindings =
          detail?.state === 'ready' && this.#answerRefs && this.#answerRefs !== '[]'
            ? (detail.answerBindings ?? [])
            : this.#answerBindings;
        const asked = detail?.state === 'ready' ? this.#bindingsAsking : this.#bindingsAsked;
        const bindingsChanged =
          JSON.stringify(bindings) !== JSON.stringify(this.#answerBindings) ||
          asked.size !== this.#bindingsAsked.size ||
          [...asked].some((key) => !this.#bindingsAsked.has(key));
        if (bindingsChanged || canonical(progress) !== canonical(this.#progress)) {
          this.#answerBindings = bindings;
          this.#bindingsAsked = asked;
          this.#progress = progress;
          this.#publish();
        }
      },
    );
    this.#remote = remote;
    this.#current = this.#startOpen();
    this.#writer = this.#startWriter(
      `writer:${bootstrap.space}:${page.pageId}:${page.epoch}:${registration.deviceId}`,
      // An answer whose agent was never asked keeps saying so after a reload. Only a request to ask
      // again is finished here: until it is stored, the agent cannot be asked at all (#9795).
      () => this.#retryLeft(),
    );
    this.discussion = new ThreadStore({
      spaceId: bootstrap.space,
      pageId: page.pageId,
      epoch: page.epoch,
      get sharing() {
        return page.sharing;
      },
      deviceId: () => this.registration.deviceId,
      deviceName: () => this.registration.deviceName ?? '',
      blockAnchors: () => this.#admitted.pageType === 'blocks',
      currentQuestionForm: (id) => {
        const blocks = this.#admitted.blocks;
        const block = blocks?.[id];
        const question = blocks
          ? block?.type === 'question' && onPage(blocks, id)
            ? blockQuestion({ id, props: block.props, text: block.text?.s })
            : undefined
          : inspectQuestions(this.#admitted.source).questions.find((item) => item.id === id);
        return question && formDigest(askedForm(question));
      },
      own: () => this.#admitted.own ?? {},
      views: (connection) =>
        connection === this.#threadProjection?.connection &&
        connection.admission === this.#threadProjection.admission &&
        this.#threadProjection.view.own === this.#admitted.own
          ? this.#threadProjection.view.threads
          : undefined,
      // A page that came back shows its discussion before this connection has verified it (#9038):
      // what is sent in that moment waits for it, and is not refused.
      connection: async () => {
        const connection = await this.#current;
        if (!this.#discussionVerified) await this.#views;
        return connection;
      },
      settled: async () => {
        const connection = await this.#settled();
        await this.#views;
        requireValue(
          !this.#closed &&
            !this.#error &&
            !this.#opening?.pending &&
            this.#discussionVerified &&
            connection === this.#connection,
        );
        return connection;
      },
      line: () =>
        this.#attachmentsReady() && this.#connection?.active ? this.#connection : undefined,
      reopen: (from) => this.#reopenForObjects(from),
      publish: (records) => this.#writer.submitOwnRecords(records),
      available: () => this.#attachmentsReady(),
      // A page that waits for its machine reads nothing, but its access has not ended.
      scope: () =>
        this.#error
          ? this.#error instanceof RecoveryRequiredError
            ? 'closed'
            : 'blocked'
          : disclosureScope(this.#connection),
    });
    this.files = new LiveDocumentFiles({
      service: this.discussion.attachments,
      epoch: () => this.page.epoch,
      source: () => this.#admitted.source,
      publish: (records) => this.#writer.submitOwnRecords(records),
      edit: (source, base, change) => this.edit(source, base, change),
      blocks: (ops, change) => this.blocks(ops, change),
      page: () => this.#admitted,
    });
    this.status = new ThreadStatusCoordinator({
      binding: this.discussion,
      asks: () => this.#projection.asks ?? [],
      destinations: async () => (this.ask ? this.ask.destinations() : []),
      notify: async (status, recipient, thread, destinations) =>
        this.ask
          ? this.ask.notifyStatus(
              { status: status.ref, recipient, thread },
              this.#admitted.title,
              this.mount.href,
              destinations,
            )
          : { adopted: false, reason: 'RECIPIENT_UNAVAILABLE' },
    });
    this.#replaceAsk(remote);
    if (typeof document !== 'undefined') addVisibilityListener(this.#visibility);
    signal?.addEventListener('abort', this.#abort, { once: true });
    if (signal?.aborted) this.close();
  }
  #replaceAsk(remote: RemoteClient | null) {
    this.#refreshOlderAsks = true;
    this.#projection = { ...this.#projection, agentActivity: undefined, messageStates: undefined };
    this.#remote = remote;
    this.ask?.close();
    const { bootstrap, page, registration } = this;
    const facade: LiveAsk | undefined = remote
      ? new LiveAsk({
          remote,
          space: bootstrap.space,
          page: page.pageId,
          // The Ask link names the page by its work number when it has one (#7677).
          shortId: pageHandle(page),
          get sharing() {
            return page.sharing;
          },
          deviceId: registration.deviceId,
          key: registration.keys.sign,
          publicKey: registration.keys.signPublic,
          own: () => this.#admitted.own ?? {},
          todos: () => this.#admitted.pageType === 'blocks',
          commentContext: async (context) => {
            const connection = this.#connection;
            if (!connection) throw new Error('Discussion connection unavailable');
            const own = this.#admitted.own ?? {};
            const threads = readThreads(
              own,
              { spaceId: bootstrap.space, pageId: page.pageId, epoch: page.epoch },
              (writer) => connection.objects.ownSigningKey(writer),
              (writer) => connection.objects.statusWriter(writer),
            );
            if (!context.conversation) return commentForAsk(threads, context);
            const asks = await pageAsks(own, connection.admission, (writer) =>
              connection.objects.ownSigningKey(writer),
            );
            return conversationForAsk(threads, context, asks, page.pageId);
          },
          answerContext: (batch) => {
            const connection = this.#connection;
            if (!connection) throw new Error('Discussion connection unavailable');
            const threads = readThreads(
              this.#admitted.own ?? {},
              { spaceId: bootstrap.space, pageId: page.pageId, epoch: page.epoch },
              (writer) => connection.objects.ownSigningKey(writer),
              (writer) => connection.objects.statusWriter(writer),
            );
            return commentsForAnswerBatch(
              threads,
              batch,
              inspectQuestions(this.#admitted.source),
              registration.deviceId,
            );
          },
          statusContext: (context) => {
            const connection = this.#connection;
            requireValue(connection !== null);
            const threads = readThreads(
              this.#admitted.own ?? {},
              { spaceId: bootstrap.space, pageId: page.pageId, epoch: page.epoch },
              (writer) => connection.objects.ownSigningKey(writer),
              (writer) => connection.objects.statusWriter(writer),
            );
            return statusNotificationForAsk(threads, context, registration.deviceId, page.pageId);
          },
          publish: (root, key, value) => this.#writer.submitOwn(root, key, value),
          connection: () => this.#current,
          current: () => this.ask,
          observe: () => this.#observe(),
          activityObserved: (agentActivity) => {
            if (
              this.#closed ||
              this.#error ||
              this.ask !== facade ||
              this.registration !== registration
            )
              return;
            this.#projection = { ...this.#projection, agentActivity };
            this.#publish();
          },
          messageStateObserved: (operationId, observed) => {
            if (
              this.#closed ||
              this.#error ||
              this.ask !== facade ||
              this.registration !== registration
            )
              return;
            const { [operationId]: _, ...others } = this.#projection.messageStates ?? {};
            const messageStates = observed ? { ...others, [operationId]: observed } : others;
            this.#projection = {
              ...this.#projection,
              messageStates: Object.keys(messageStates).length ? messageStates : undefined,
            };
            this.#publish();
          },
          observationUnavailable: (unavailable) => {
            if (
              this.#closed ||
              this.#error ||
              this.ask !== facade ||
              this.registration !== registration ||
              !this.#observation ||
              this.#observation.signal.aborted
            )
              return;
            if (this.#projection.askUnavailable === unavailable) return;
            this.#projection = { ...this.#projection, askUnavailable: unavailable };
            this.#publish();
          },
          sessionEnded: (error) => {
            if (this.ask === facade && this.registration === registration)
              this.#failed(error ?? new SessionEndedError('REMOTE_SESSION_ENDED'));
          },
        })
      : undefined;
    this.ask = facade;
  }
  #attachmentsReady(): boolean {
    return !this.#closed && !this.#error && !this.#opening?.pending && this.#discussionVerified;
  }
  /** Share immutable document trees. Each listener still owns the remaining mutable fields. */
  #view(): PageView {
    const current =
      this.#projection.source === this.#progressSource &&
      canonical({ work: this.#projection.work, state: this.#projection.state }) ===
        this.#progressKey;
    const { blocks, own, threads, ...rest } = this.#projection;
    return {
      ...structuredClone({
        ...rest,
        attachmentsReady: this.#attachmentsReady() && !!this.#connection?.active,
        workFacts: this.#workFacts,
        todoNumbers: this.#todoNumbers,
        progress: current ? this.#progress : null,
      }),
      ...(blocks && { blocks: shareTree(blocks) }),
      ...(own && { own: shareTree(own) }),
      ...(threads && {
        threads: shareTree(
          this.#answerBindings
            ? bindAnswers(threads, this.#answerBindings, this.#bindingsAsked)
            : threads,
        ),
      }),
    };
  }
  #todoIds(value: PageView) {
    return Object.entries(value.blocks ?? {})
      .filter(([, block]) => block.type === 'todo' && block.deleted === undefined)
      .map(([id]) => id)
      .sort();
  }
  #cancelTodoRetries() {
    this.#todoRetryGeneration++;
    clearTimeout(this.#todoTimer);
    this.#todoTimer = undefined;
  }
  async #refreshTodoNumbers(value: PageView, force = false) {
    const ids = this.#todoIds(value);
    const key = ids.join(',');
    if (key === this.#todoKey && (!force || ids.every((id) => this.#todoNumbers[id]))) return;
    const changed = key !== this.#todoKey;
    if (changed) this.#cancelTodoRetries();
    this.#todoKey = key;
    const generation = ++this.#todoGeneration;
    if (ids.length === 0) {
      this.#todoNumbers = {};
      return;
    }
    try {
      const numbers = await readWorkNumbers(this.mount, this.page.pageId, ids, this.signal);
      if (!this.#closed && generation === this.#todoGeneration) {
        this.#todoNumbers = numbers;
        if (ids.every((id) => numbers[id])) this.#cancelTodoRetries();
        else if (changed && this.canWork()) this.#retryTodoNumbers();
        this.#publish();
      }
    } catch {
      if (!this.#closed && changed && generation === this.#todoGeneration && this.canWork())
        this.#retryTodoNumbers();
    }
  }
  #retryTodoNumbers() {
    this.#cancelTodoRetries();
    const generation = this.#todoRetryGeneration;
    const delays = [500, 1000, 2500];
    const attempt = (index: number) => {
      if (
        this.#closed ||
        generation !== this.#todoRetryGeneration ||
        this.#todoIds(this.#admitted).every((id) => this.#todoNumbers[id])
      )
        return;
      this.#todoTimer = setTimeout(async () => {
        this.#todoTimer = undefined;
        if (this.#closed || generation !== this.#todoRetryGeneration) return;
        await this.#refreshTodoNumbers(this.#admitted, true);
        if (index + 1 < delays.length) attempt(index + 1);
      }, delays[index]);
    };
    attempt(0);
  }
  #publish() {
    this.#listeners.forEach((listener) => listener.publish(this.#view()));
    this.#observeRecovery();
  }
  #observeRecovery() {
    const open = this.#opening;
    const drop = this.#dropStarted;
    if (!this.#diagnostics || !open || open.pending || !open.connection?.active || this.#error)
      return;
    if (this.#attachmentsReady() && !open.attachmentsTimed) {
      open.attachmentsTimed = true;
      recoveryDiagnostics.phase('attachments-ready', open.started);
    }
    if (drop === undefined || open.paintScheduled) return;
    open.paintScheduled = true;
    recoveryDiagnostics.phase('reconnect', drop);
    // The second frame callback is after the first paint opportunity for the committed view.
    requestAnimationFrame(() =>
      requestAnimationFrame(() => {
        if (!this.#owns(open) || this.#dropStarted !== drop || this.#error) return;
        recoveryDiagnostics.phase('first-paint', open.started);
        this.#dropStarted = undefined;
        recoveryDiagnostics.reportAfterReady(
          this.mount,
          () =>
            this.#owns(open) &&
            this.#dropStarted === undefined &&
            !this.#error &&
            !!open.connection?.active,
        );
      }),
    );
  }
  #abort = () => this.close();
  async #readFacts(signal: AbortSignal): Promise<WorkFactView> {
    let facts = await readWorkFacts(this.mount, this.page.pageId, signal);
    // A busy serve answers "not known" and knows a moment later. The first answer that is shown
    // waits for it, so an opening page does not say "Status unknown" in between (#9155).
    for (const delay of [100, 250, 500]) {
      if (facts.known || this.#workFacts) break;
      await waitReadmitDelay(delay, signal);
      facts = await readWorkFacts(this.mount, this.page.pageId, signal);
    }
    return facts;
  }
  #refreshWorkFacts() {
    if (this.#closed || this.#error || !this.canWork() || pageHidden()) return;
    // The network entry refuses this read: only the machine's own browser asks for it (#8762).
    if (this.sessionOwner?.elsewhere) return;
    if (this.#workFactsRequest) {
      this.#workFactsDirty = true;
      return;
    }
    clearTimeout(this.#workFactsTimer);
    this.#workFactsTimer = undefined;
    const request = new AbortController();
    this.#workFactsRequest = request;
    let moved = false;
    void this.#readFacts(request.signal)
      .then((facts) => {
        if (this.#closed || request.signal.aborted) return;
        this.#workFactsPending = !facts.known && this.#workFacts?.known === true;
        if (this.#workFactsPending) return;
        this.#workFacts = facts;
        this.#publish();
      })
      .catch((error) => {
        if (this.#closed || request.signal.aborted) return;
        // The page moved during every read: what is shown stays, and a read soon has it (#9224).
        moved = pageMoved(error);
        if (moved) return;
        if (this.#workFacts === undefined) {
          // The first read failed: the status is unknown, no longer being checked (#9155).
          this.#workFacts = {
            asOfMs: Date.now(),
            known: false,
            state: 'unknown',
            activity: null,
            pulls: [],
          };
        } else if (this.#workFacts.known) {
          // Unknown for the page's own status too: an older `ownState` would outlive it (#6997).
          const { ownState: _, ...known } = this.#workFacts;
          this.#workFacts = {
            ...known,
            state: 'unknown',
            activity: null,
            pulls: this.#workFacts.pulls.map(({ url }) => ({ url, fact: null })),
          };
        } else return;
        this.#publish();
      })
      .finally(() => {
        if (this.#workFactsRequest !== request) return;
        this.#workFactsRequest = undefined;
        if (this.#closed) return;
        if (this.#workFactsDirty) {
          this.#workFactsDirty = false;
          this.#refreshWorkFacts();
        } else if (moved) {
          this.#workFactsTimer = setTimeout(() => this.#refreshWorkFacts(), 1000);
        } else if (
          this.#workFacts?.pulls.length ||
          (this.#workFacts?.titleDiscovery &&
            this.#workFacts.titleDiscovery.state !== 'unconfigured')
        ) {
          this.#workFactsTimer = setTimeout(() => this.#refreshWorkFacts(), 60_000);
        }
      });
  }
  #visibility = () => {
    if (pageHidden()) {
      this.#observation?.abort();
    } else {
      this.#refreshOlderAsks = true;
      this.#observe();
      this.#refreshWorkFacts();
    }
  };
  #observe() {
    if (
      this.#closed ||
      this.#opening?.pending ||
      !this.ask ||
      this.#error ||
      this.#observation ||
      this.#listeners.size === 0 ||
      pageHidden()
    )
      return;
    const controller = new AbortController();
    const refreshOlder = this.#refreshOlderAsks;
    this.#refreshOlderAsks = false;
    this.#observation = controller;
    void this.ask
      .observe(controller.signal, refreshOlder)
      .catch(() => {
        if (!controller.signal.aborted && !this.#closed) {
          this.#projection = { ...this.#projection, askUnavailable: true };
          this.#publish();
        }
      })
      .finally(() => {
        if (this.#observation === controller) this.#observation = null;
        if (controller.signal.aborted && !this.#closed && !pageHidden()) this.#observe();
      });
  }
  #owns(open: LiveOpen) {
    // #block clears #opening before closing the Connection, so even an
    // in-flight blocked attempt loses ownership before its callbacks run.
    // A retained recovery error fences writes, not the fresh replacement read.
    return (
      !this.#closed &&
      this.#opening === open &&
      this.registration === open.registration &&
      this.#remote === open.remote
    );
  }
  #startOpen(replaceSession = false, refreshSharing = false) {
    this.#progressKey = undefined;
    const open: LiveOpen = {
      replaceSession,
      pending: true,
      registration: this.registration,
      remote: this.#remote,
      connection: null,
      started: performance.now(),
    };
    this.#opening = open;
    const current = this.#open(open, refreshSharing);
    void current.catch((error) => {
      // Connection.close rejects ready before its failure callback starts the
      // exact old-session diagnosis. That one read owns the pending outcome.
      if (this.#owns(open) && this.#diagnosing !== open)
        this.#block(error instanceof Error ? error : new Error('Sync unavailable'));
    });
    return current;
  }
  async #open(open: LiveOpen, refreshSharing: boolean): Promise<Connection> {
    let ready = false;
    try {
      if (open.replaceSession) {
        if (!this.sessionOwner) throw new Error('Session replacement unavailable');
        const session = await this.sessionOwner
          .reconnect(open.registration)
          .catch(waitsWhenPassing);
        requireValue(this.#owns(open));
        this.registration = open.registration = session.registration;
        open.remote = session.remote;
        this.#replaceAsk(session.remote);
      }
      // A resync can follow a same-epoch audience change. Verify the fresh
      // descriptor against the signed log before publishing it to this binding.
      const sharing =
        refreshSharing && this.sessionOwner?.refreshSharing
          ? await this.sessionOwner.refreshSharing(open.registration).catch(waitsWhenPassing)
          : this.page.sharing;
      requireValue(this.#owns(open));
      const admission = async () => {
        const fresh = new Admission(
          this.bootstrap.space,
          this.page.pageId,
          this.page.epoch,
          this.bootstrap.owner,
          open.registration,
        );
        await fresh.restore();
        requireValue(this.#owns(open));
        return fresh;
      };
      let syncStarted = performance.now();
      const connect = (a: Admission, resume?: RetainedFold) => {
        syncStarted = performance.now();
        const c = new Connection(
          a,
          this.mount,
          sharing,
          (value) => {
            if (!this.#owns(open)) return;
            // Share immutable decoder trees with the connection, including on a
            // page-store-only publication where neither tree has changed.
            const { blocks: decoded, own, ...rest } = value;
            const blocks = shareView(this.#admitted.blocks, decoded);
            // Content that says the same, as after a comment, keeps its place in the order.
            if (blocks !== this.#admitted.blocks || rest.source !== this.#admitted.source)
              this.texts.order++;
            this.#admitted = {
              ...structuredClone(rest),
              ...(blocks && { blocks: shareTree(blocks) }),
              ...(own && { own: shareTree(own) }),
              seq: this.texts.order,
            };
            this.#refreshWorkFacts();
            void this.#refreshTodoNumbers(value);
            const progressKey = canonical({ work: value.work, state: value.state });
            if (progressKey !== this.#progressKey || value.source !== this.#progressSource) {
              this.#progressKey = progressKey;
              this.#progressSource = value.source;
              this.#progress = null;
              void this.#progressReads.refresh();
            }
            this.#showDocument(this.#admitted);
            this.#pendingView = { value: this.#admitted, admission: a, open };
            if (!this.#processingViews) {
              this.#processingViews = true;
              this.#views = Promise.resolve().then(() => this.#publishViews());
            }
          },
          (error) => {
            if (!(error instanceof ResumeRejected) && this.#owns(open) && open.connection === c)
              this.#failed(error);
          },
          ['colab-sync-v2', COMMIT_POSITION_PROTOCOL],
          true,
          undefined,
          this.#diagnostics,
          {
            resume,
            reuseView: (previous) => {
              const retained = this.#threadProjection;
              if (
                !this.#owns(open) ||
                this.#pendingView ||
                this.#processingViews ||
                !retained ||
                retained.admission !== previous ||
                retained.view.own !== this.#admitted.own ||
                retained.view.ownerOnlyContent !== c.ownerOnlyContent ||
                retained.view.ownerOnlyWorkBundle !== c.ownerOnlyWorkBundle
              )
                return false;
              this.#threadProjection = { ...retained, connection: c, admission: a };
              return true;
            },
            retain: (state) => {
              if (!this.#owns(open)) return state.fold.close();
              this.#discardFold();
              this.#retainedFold = state;
            },
          },
          this.texts,
        );
        this.#connection = open.connection = c;
        return c;
      };
      const a = await admission();
      if (this.#diagnostics) recoveryDiagnostics.phase('auth', open.started);
      let resume: RetainedFold | undefined;
      if (this.#retainedFold && a.retainAuthors(this.#retainedFold.objects.admission)) {
        resume = this.#retainedFold;
        this.#retainedFold = null;
      } else {
        this.#discardFold();
        this.#before = undefined;
      }
      // From here on the connection owns the kept state: it closes it, retains it or, when the
      // reader leaves again, hands it on.
      let c: Connection;
      try {
        c = connect(a, resume);
        await c.ready;
      } catch (error) {
        if (!open.connection) resume?.fold.close();
        if (!resume || !(error instanceof ResumeRejected)) throw error;
        requireValue(this.#owns(open));
        this.#before = undefined;
        c = connect(await admission());
        await c.ready;
      }
      requireValue(this.#owns(open));
      this.page.sharing = sharing;
      if (this.#diagnostics) recoveryDiagnostics.phase('sync', syncStarted);
      c.send('subscribe', { cursors: [] });
      // Editing goes on once the page shows what happened meanwhile, an archive among it.
      await this.texts.online();
      requireValue(this.#owns(open));
      this.#attempts = 0;
      this.#ownerDevice = c.admission.ownerDevice(this.registration.deviceId);
      ready = true;
      return c;
    } finally {
      if (ready && this.#owns(open)) {
        open.pending = false;
        if (this.#discussionVerified) this.#publish();
        else this.#observeRecovery();
        this.#observe();
        this.#refreshWorkFacts();
      }
    }
  }
  /** Before the first verified view: the admitted document and own maps, without the threads and
   * asks still being verified. Those are absent rather than empty, so nothing unverified can read
   * as verified, and the page shows once the connection is admitted. A page this window left shows
   * the ones it verified then; its locks only while nothing says otherwise. */
  #showDocument(value: PageView) {
    if (this.#discussionVerified) return;
    const before = this.#before;
    const {
      asks: _asks,
      threads: _threads,
      editLocks: _locks,
      threadPresentations: _presentations,
      ...document
    } = value;
    this.#projection = {
      ...document,
      ...(before
        ? {
            asks: before.asks,
            threads: before.threads,
            threadPresentations: before.threadPresentations,
            ...(before.own === value.own && { editLocks: before.editLocks }),
          }
        : { discussionPending: true }),
      askUnavailable: this.#projection.askUnavailable ?? false,
      agentActivity: this.#projection.agentActivity,
      messageStates: this.#projection.messageStates,
    };
    this.#publish();
  }
  async #publishViews(): Promise<void> {
    try {
      // At most one active and one latest pending snapshot: slow crypto never
      // builds an unbounded queue of detached own documents.
      while (this.#pendingView && !this.#closed) {
        const { value, admission, open } = this.#pendingView;
        this.#pendingView = null;
        const connection = open.connection;
        if (!this.#owns(open) || !connection || connection.admission !== admission) continue;
        try {
          const asks = await pageAsks(
            value.own ?? {},
            admission,
            (writer) => connection.objects.ownSigningKey(writer),
            this.#verifiedAsks,
          );
          if (!this.#owns(open) || this.#pendingView) continue;
          await this.sessionOwner?.rememberTitle?.(
            this.page.pageId,
            value.title,
            open.registration,
          );
          if (!this.#owns(open) || this.#pendingView) continue;
          const threads = readThreads(
            value.own ?? {},
            { spaceId: admission.space, pageId: admission.page, epoch: admission.epoch },
            (writer) => connection.objects.ownSigningKey(writer),
            (writer) => connection.objects.statusWriter(writer),
          );
          const answerRefs = JSON.stringify(
            threads.flatMap((thread) =>
              thread.deleted
                ? []
                : thread.comments
                    .filter(
                      (comment) => !comment.deleted && comment.deviceAuthor && comment.questionId,
                    )
                    .map((comment) => [comment.ref.writer, comment.ref.id, comment.revision]),
            ),
          );
          if (this.#answerRefs !== answerRefs) {
            this.#answerRefs = answerRefs;
            if (answerRefs !== '[]') void this.#progressReads.refresh();
          }
          if (value.archived) {
            this.#observation?.abort();
            this.#observation = null;
            this.ask?.close();
            this.ask = undefined;
          }
          this.#projection = {
            ...value,
            asks,
            threads,
            editLocks: readEditLocks(
              value.own ?? {},
              { spaceId: admission.space, pageId: admission.page, epoch: admission.epoch },
              (writer) => connection.objects.statusWriter(writer),
            ),
            // Seen state and owner authority are read only when a thread needs them.
            threadPresentations: threads.length
              ? projectThreadPresentations(
                  threads,
                  asks,
                  this.#statusSeen(),
                  admission.ownerDevice(this.registration.deviceId),
                )
              : [],
            askUnavailable: this.#projection.askUnavailable ?? false,
            agentActivity: this.#projection.agentActivity,
            messageStates: this.#projection.messageStates,
          };
          this.#threadProjection = { connection, admission, view: this.#projection };
          this.#discussionVerified = true;
          this.#publish();
          void this.#askTodos(asks, value, threads);
          this.#observe();
        } catch (error) {
          if (this.#owns(open))
            this.#block(error instanceof Error ? error : new Error('Ask data unavailable'));
        }
      }
    } finally {
      this.#processingViews = false;
    }
  }
  #failed(error: Error) {
    const open = this.#opening;
    if (!open || !this.#owns(open)) return;
    if (this.#diagnostics) {
      this.#dropStarted ??= performance.now();
      recoveryDiagnostics.failure(classify(error));
    }
    this.#progress = null;
    this.#progressReads.invalidate();
    this.#publish();
    // Mounted WebSocket close does not carry Remote's signed reason. Read once
    // against the old session before deciding whether to reopen or show eviction.
    const remote = open.remote;
    if (
      error.message === SYNC_DISCONNECTED &&
      remote &&
      typeof remote.listAgents === 'function' &&
      !(open.pending && open.replaceSession)
    ) {
      if (this.#diagnosing === open) return;
      this.#diagnosing = open;
      let told = false;
      const recover = (reason: Error) => {
        if (told) return;
        told = true;
        clearTimeout(timer);
        if (this.#owns(open)) this.#recoverFailure(reason);
      };
      const done = () => {
        if (this.#diagnosing === open) this.#diagnosing = null;
      };
      const timer = setTimeout(() => {
        recover(error);
        done();
      }, DIAGNOSIS_MS);
      void remote
        .listAgents()
        .then(
          () => recover(error),
          (reason: unknown) =>
            recover(
              reason instanceof SessionEvictedError || reason instanceof SessionEndedError
                ? reason
                : error,
            ),
        )
        .finally(done);
      return;
    }
    this.#recoverFailure(error);
  }
  #recoverFailure(error: Error) {
    const open = this.#opening;
    if (!open || !this.#owns(open)) return;
    const { recovery } = classify(error);
    const sessionEnded = recovery === 'session';
    // A lost sequencing window replaces the transport session, but conveys no admission
    // verdict. The new connection must still prove the same owner before it uses the fold.
    if (
      error.message !== SYNC_DISCONNECTED &&
      !(error instanceof SessionEndedError && error.code === 'REMOTE_SEQUENCE_UNAVAILABLE')
    )
      this.#discardFold();
    if (
      error instanceof SessionEvictedError ||
      (sessionEnded && (!this.sessionOwner || (open.pending && open.replaceSession))) ||
      (open.pending && !sessionEnded)
    ) {
      this.#block(error);
      return;
    }
    if (this.#attempts++ < 3 && (sessionEnded || recovery === 'resync')) {
      // Retire this attempt before close callbacks or late readiness can run.
      this.#opening = null;
      this.#observation?.abort();
      this.#observation = null;
      this.ask?.close();
      this.ask = undefined;
      this.#pendingView = null;
      this.#publish();
      this.#connection = null;
      if (this.#diagnostics)
        open.connection?.closeForRecovery(sessionEnded ? 'session-ended' : 'resync');
      else open.connection?.close();
      // A tunnel resync retains the verified Session and Remote port. Only a
      // session fault may replace them and end other mounted tunnels.
      if (!sessionEnded) this.#replaceAsk(this.#remote);
      this.#current = this.#startOpen(sessionEnded, error.message === 'RESYNC_REQUIRED');
    } else this.#block(error);
  }
  #block(error: Error) {
    this.#progress = null;
    const failure = error;
    const cause = failure instanceof RecoveryRequiredError ? failure.cause : failure;
    const offlineUnreachable =
      cause instanceof ReopenFailedError &&
      cause.reason === 'unreachable' &&
      globalThis.navigator?.onLine === false;
    if (!(cause instanceof Error && cause.message === SYNC_DISCONNECTED) && !offlineUnreachable)
      this.#discardFold();
    // A lost tunnel, or a serve that asks for a fresh catch-up, says nothing against this tab:
    // it keeps what was typed and comes back (#8348).
    if (
      classify(error).recovery === 'resync' ||
      (error instanceof SessionEndedError &&
        this.#recovering &&
        this.#opening?.pending &&
        this.#opening.replaceSession)
    )
      // An explicit fresh-session refusal keeps the waiting card while its
      // bounded reload fallback runs; other non-network faults stay terminal.
      error = new RecoveryRequiredError(error);
    const connection = this.#connection;
    this.#opening = null;
    this.#connection = null;
    this.#pendingView = null;
    this.#error = error;
    this.#observation?.abort();
    this.#observation = null;
    this.ask?.close();
    this.ask = undefined;
    this.#writer.close();
    if (this.#diagnostics)
      connection?.closeForRecovery(
        failure instanceof SessionEndedError ? 'session-ended' : 'connection-failure',
        failure,
      );
    else connection?.close(failure);
    this.#listeners.forEach((v) => v.failed(error));
  }
  async snapshot(): Promise<PageSnapshot> {
    await this.#current;
    // The first open does not wait for verification: the document shows, and the threads and asks
    // follow through the binding. A page already verified waits for its latest view as before.
    if (this.#discussionVerified) await this.#views;
    await this.#progressReads.settled();
    this.signal?.throwIfAborted();
    const { page } = this;
    return {
      id: this.page.pageId,
      // Lay out Updated before history restores the scroll. Live work facts take precedence later.
      lastUpdateAtMs: this.page.lastUpdateAtMs,
      retentionDays: this.page.retentionDays,
      historyReclaimedAtMs: this.page.historyReclaimedAtMs,
      workNumber: this.page.workNumber,
      ...(this.canMetadata() && this.page.ticketRepository
        ? { ticketRepository: this.page.ticketRepository }
        : {}),
      get sharing() {
        return page.sharing;
      },
      ...this.#view(),
      title: this.#projection.title || text.unknownPageTitle,
      binding: this,
    };
  }
  subscribe(publish: (value: PageView) => void, failed: (error: Error) => void) {
    const listener = { publish, failed };
    this.#listeners.add(listener);
    if (this.#error) failed(this.#error);
    else {
      publish(this.#view());
      this.#observe();
    }
    return () => {
      this.#listeners.delete(listener);
      // A same-turn subscriber replacement retains the binding (including React's
      // effect replay). Last-consumer release owns socket/Worker/writer cleanup.
      queueMicrotask(() => {
        if (this.#listeners.size === 0) this.close();
      });
    };
  }
  /** The connection to take the page revision from. A combine another device made reaches this
   * connection as a notice only. When the serve holds a checkpoint this connection has not
   * recorded, reopen once: catch-up admits that checkpoint and verifies it. Nothing retries, and
   * nothing reopens on a timer; the caller decides what a cut still unseen afterwards means. */
  async #settled(): Promise<Connection> {
    const c = await this.#current;
    if (this.#closed || this.#error || c !== this.#connection || !c.objects.hasUnseenCut())
      return c;
    this.#failed(new Error('RESYNC_REQUIRED'));
    return this.#current;
  }
  /** A connection the serve named as having no object channel goes through the same path as a
   * lost one: the writer, its pending appends and the drafts stay, and catch-up admits the
   * replacement. One call reopens at most once, and only when `from` is still the connection in
   * force; the caller decides what a replacement that is still without a channel means. */
  async #reopenForObjects(from: Connection): Promise<Connection> {
    if (!this.#closed && !this.#error && from === this.#connection) {
      this.#failed(new Error('RESYNC_REQUIRED'));
    }
    return this.#current;
  }
  async export(designSystems?: DesignSystemSource): Promise<ExportBundle> {
    // First, so that nothing waits for it between the page's view and its files.
    const { gatherAttachments, prepareExport, standaloneRequest } = await lateCode(
      'dialogs',
      loadDialogs(),
    );
    const c = await this.#settled();
    const view = await c.run(async () => {
      requireValue(!this.#closed && !this.#error && c === this.#connection);
      const a = c.admission;
      a.validatePage(this.page.sharing);
      requireValue(a.head !== null && a.root !== null);
      const own = this.#admitted.own ?? {};
      const signingKeys: Record<string, Uint8Array> = {};
      const statusWriters: string[] = [];
      for (const writer of Object.keys(own)) {
        const key = c.objects.ownSigningKey(writer);
        if (key) signingKeys[writer] = key;
        if (key && c.objects.statusWriter(writer)) statusWriters.push(writer);
      }
      return {
        ...this.#admitted,
        own,
        signingKeys,
        statusWriters,
        spaceId: a.space,
        pageId: a.page,
        epoch: a.epoch,
        membershipHead: { revision: a.head.revision.toString(), statementHash: hex(a.head.hash) },
        exportedAtMs: Date.now(),
        // The page revision a document attachment is fenced by, taken with the same view.
        revision: await c.objects.revision(),
      };
    });
    const { attachments: document, revision, ...page } = view;
    // Each attachment is read under the authority in force when its turn comes: a page that
    // changed since this view lists the entry as unavailable, never as another version.
    const attachments = await gatherAttachments(
      {
        spaceId: page.spaceId,
        pageId: page.pageId,
        epoch: page.epoch,
        revision,
        document: document ?? [],
        own: page.own,
      },
      (selector) => this.discussion.attachments.read(selector),
    );
    const standalone = await standaloneRequest(page, designSystems);
    const boardCopy = page.board && (await copyOfBoard(page.pageId));
    return prepareExport({
      ...page,
      ...(boardCopy && { boardCopy }),
      attachmentEntries: attachments,
      ...(standalone === undefined ? {} : { standalone }),
    });
  }
  #statusSeen() {
    const deviceId = this.registration.deviceId;
    if (this.#seen?.deviceId === deviceId) return this.#seen.value;
    let storage: Pick<Storage, 'getItem' | 'setItem'>;
    try {
      storage = globalThis.localStorage;
      requireValue(storage !== undefined);
    } catch {
      storage = { getItem: () => null, setItem: () => {} };
    }
    const value = new ThreadStatusSeen(
      { spaceId: this.bootstrap.space, pageId: this.page.pageId, epoch: this.page.epoch },
      deviceId,
      storage,
    );
    this.#seen = { deviceId, value };
    return value;
  }
  /** Called only by the trusted parent open handler, never from rendering. */
  markThreadStatusSeen(ref: DiscussionRef) {
    if (this.#closed) return;
    const threads = this.#projection.threads ?? [];
    const matches = threads.filter(
      (thread) => thread.ref.writer === ref.writer && thread.ref.id === ref.id,
    );
    if (matches.length !== 1) return;
    const seen = this.#statusSeen();
    seen.opened(matches[0]);
    this.#projection = {
      ...this.#projection,
      threadPresentations: projectThreadPresentations(
        threads,
        this.#projection.asks ?? [],
        seen,
        this.#connection?.admission.ownerDevice(this.registration.deviceId) ?? false,
      ),
    };
    this.#publish();
  }
  reconnect(): Promise<boolean> {
    if (this.#recovering) return this.#recovering;
    if (
      !this.sessionOwner ||
      this.#closed ||
      (this.#error && !(this.#error instanceof RecoveryRequiredError))
    )
      return Promise.resolve(false);
    // Keep this binding's projection, composers and write fence until a fresh
    // same-device Session and Connection have admitted the replacement view.
    if (!this.#error) this.#block(new RecoveryRequiredError(new Error(SYNC_DISCONNECTED)));
    const stopped = this.#error;
    this.#recovering = Promise.resolve()
      .then(async () => {
        if (this.#closed) return false;
        this.#current = this.#startOpen(true);
        let open = this.#opening!;
        try {
          await this.#current;
          await this.#views;
          // The new line can drop before its page is read. It is opened again by itself, so this
          // attempt goes on with that one instead of leaving it behind (#8174).
          while (this.#opening && this.#opening !== open && this.#error === stopped) {
            open = this.#opening;
            await this.#current;
            await this.#views;
          }
          if (!this.#owns(open) || this.#error !== stopped) return false;
          // #block retired the old writer. Its existing lock/staging owner keeps
          // exact pending envelopes; the replacement finishes what this page left and submits
          // nothing new.
          const { key, unfinished } = this.#writer;
          this.#writer = this.#startWriter(key, async () => unfinished || this.#retryLeft());
          this.#error = null;
          this.#publish();
          this.#observe();
          return this.#owns(open) && !this.#error;
        } catch (error) {
          if (this.#closed) return false;
          if (this.#owns(open))
            this.#block(error instanceof Error ? error : new Error(text.reconnectFailed));
          // Only a verified refusal of the fresh Session permits the bounded
          // guidance/reload fallback. Network and admission failures do not.
          if (!(error instanceof SessionEndedError) || !this.sessionOwner?.recover) return false;
          try {
            const recovered = await this.sessionOwner.recover();
            if (this.#closed) return false;
            if (!recovered) this.#block(new Error(text.reconnectFailed));
            this.close();
            return recovered;
          } catch (fallback) {
            if (!this.#closed)
              this.#block(fallback instanceof Error ? fallback : new Error(text.reconnectFailed));
            return false;
          }
        }
      })
      .finally(() => {
        this.#recovering = null;
      });
    return this.#recovering;
  }
  /** Save the source through native publication. `base` is the source the editor opened. While
   * the page is still that source, the whole `source` is saved. When the page moved meanwhile, the
   * serve merges the edit, sent as anchored hunks, into the page as it is now, or refuses it as a
   * `SaveConflict` when the text it anchors to changed; a typed attachment change has no such
   * merge and needs the admitted source as its base. A lost reply is settled by exactly one status
   * request on the reopened connection; the save is never sent again. */
  async edit(
    source: string,
    base: string,
    attachments?: attachment.DocumentChange,
  ): Promise<SaveOutcome> {
    if (this.#closed || this.#error) throw new Error('Page editing unavailable');
    const c = await this.#current;
    requireValue(attachments === undefined || base === this.#admitted.source);
    // The list this save must produce, decided by the same rules native preparation applies.
    const change = attachments === undefined ? undefined : attachment.documentChange(attachments);
    const expected =
      change && !attachment.emptyDocumentChange(change)
        ? attachment.applyDocumentChange(
            this.#admitted.attachments ?? [],
            change,
            hex(await digest(bytesOf(source))),
          )
        : undefined;
    const hunks = change === undefined ? hunksOf(base, source) : undefined;
    const operationId = crypto.randomUUID();
    let result: SaveResult;
    let recovered = false;
    try {
      result = await c.save(operationId, base, source, change, hunks);
    } catch (error) {
      if (
        !(error instanceof Error) ||
        error instanceof SaveTooLarge ||
        error instanceof SaveNotApplied ||
        c.active
      )
        throw error;
      result = await this.#settleLost(c, operationId);
      recovered = true;
    }
    // The first hunk that does not fit is named from the base the editor holds.
    settledAgainst(result, hunks);
    // The record of a recovered save does not say whether it merged, so its revision is the other
    // way to tell that the page shows it.
    await this.#shows(
      source,
      expected,
      result.merged ? result.sourceSha256 : undefined,
      hunks && recovered ? result.revision : undefined,
    );
    return { merged: result.merged === true };
  }
  /** Whether this device may change the page's work: the owner device's alone. */
  ownerOnlyContent(): boolean {
    return (
      !this.#closed &&
      !this.#error &&
      !this.#opening?.pending &&
      this.#connection?.ownerOnlyContent === true
    );
  }
  ownerOnlyWorkBundle(): boolean {
    return (
      !this.#closed &&
      !this.#error &&
      !this.#opening?.pending &&
      this.#connection?.ownerOnlyWorkBundle === true
    );
  }
  /** While the page only catches up again, the last answer stands: its owner's controls stay. */
  canWork(): boolean {
    return (
      !this.#closed &&
      !this.#error &&
      (this.#connection?.admission.ownerDevice(this.registration.deviceId) === true ||
        (this.#opening?.pending === true && this.#ownerDevice))
    );
  }
  /** One closed work action, committed by the serve as the owner's own write. Nothing is applied
   * here: the new value arrives through the page's own stream, and this resolves once the page
   * shows the commit (or the wait ran out). A refusal throws `SaveRefused` with the serve's code;
   * a lost reply is settled by exactly one status request, and the action is never sent again. */
  async work(
    action: WorkAction,
    body: Record<string, unknown>,
    operationId = crypto.randomUUID(),
  ): Promise<WorkOutcome> {
    if (this.#closed || this.#error) throw new Error('Page editing unavailable');
    const deadline = Date.now() + SAVE_REPLY_MS;
    const c = await connectionBefore(this.#current, deadline).catch((error: unknown) => {
      if (error instanceof ConnectionReadyTimeout) throw new SaveNotApplied(operationId);
      throw error;
    });
    let result: WorkResult;
    try {
      result = await c.work(operationId, action, body, Math.max(0, deadline - Date.now()));
    } catch (error) {
      if (error instanceof SaveNotApplied || !(error instanceof Error) || c.active) throw error;
      result = await this.#settleLost(c, operationId);
    }
    settled(result);
    await this.#showsRevision(result.revision);
    return result.childPage === undefined ? {} : { childPage: result.childPage };
  }
  /** Recheck a previously uncertain work operation without replaying it. */
  async workStatus(operationId: string): Promise<WorkOutcome> {
    let result: SaveResult;
    try {
      const connection = await connectionBefore(this.#current, Date.now() + SAVE_REPLY_MS);
      result = await connection.saveStatus(operationId);
    } catch {
      throw new SaveOutcomeUnknown(operationId);
    }
    settled(result);
    await this.#showsRevision(result.revision);
    return result.childPage === undefined ? {} : { childPage: result.childPage };
  }
  /** Send one batch; after a lost reply, status and one same-ID replay recover retained entries. */
  async subpageBatch(operationId: string, body: SubpageBatchBody): Promise<SubpageBatchResult> {
    if (this.#closed || this.#error) throw new Error('Page editing unavailable');
    const deadline = Date.now() + SAVE_REPLY_MS;
    const c = await connectionBefore(this.#current, deadline).catch((error: unknown) => {
      if (error instanceof ConnectionReadyTimeout) throw new SaveNotApplied(operationId);
      throw error;
    });
    try {
      return await c.subpageBatch(operationId, body, Math.max(0, deadline - Date.now()));
    } catch (error) {
      if (error instanceof SaveNotApplied || !(error instanceof Error) || c.active) throw error;
      try {
        const deadline = Date.now() + SAVE_REOPEN_MS;
        const next = await this.#reopened(c, deadline);
        while (Date.now() < deadline) {
          const status = await next.subpageBatchStatus(
            operationId,
            Math.max(0, deadline - Date.now()),
          );
          if (status.state === 'absent')
            return await next.subpageBatch(operationId, body, Math.max(0, deadline - Date.now()));
          if (status.state !== 'running') return status;
          await new Promise((resolve) =>
            setTimeout(resolve, Math.min(100, Math.max(0, deadline - Date.now()))),
          );
        }
        throw new SaveOutcomeUnknown(operationId);
      } catch {
        throw new SaveOutcomeUnknown(operationId);
      }
    }
  }
  /** Inspect an uncertain batch without sending a new create. */
  async subpageBatchStatus(operationId: string): Promise<SubpageBatchResult> {
    try {
      const c = await connectionBefore(this.#current, Date.now() + SAVE_REPLY_MS);
      return await c.subpageBatchStatus(operationId);
    } catch {
      throw new SaveOutcomeUnknown(operationId);
    }
  }
  /** A block batch, settled as `work` is: a lost reply by exactly one status request, never sent
   * again; it resolves once the page shows the commit. */
  /** Block IDs whose Ask to-do this tab is inserting; the page's blocks are the durable answer. */
  #todosInserting = new Set<string>();
  /**
   * A block page's own settled Asks become to-dos (#6474): an Ask this device sent that Remote
   * accepted, and whose to-do block the page does not have yet, even deleted. A held, uncertain or
   * refused Ask inserts nothing; the thread-derived block ID keeps a retry from adding a second.
   */
  async #askTodos(
    asks: readonly PageAsk[],
    value: { pageType?: string; blocks?: Record<string, BlockEntry>; archived?: boolean },
    threads: readonly ThreadView[],
  ) {
    if (value.pageType !== 'blocks' || !value.blocks || value.archived) return;
    for (const ask of asks) {
      if (ask.state !== 'accepted' || !ask.canTrack || !ask.thread) continue;
      const todo = await askTodoFrom(
        this.page.pageId,
        { thread: ask.thread, message: ask.message, agentName: ask.agentName },
        askedComment(threads, ask.thread, ask.messageIds ?? []),
      );
      if (!todo || this.#todosInserting.has(todo.block)) continue;
      // The block the Ask's comment is anchored to, so the to-do lands in its section (#6636).
      const anchor = threads.find((view) => view.threadId === ask.thread)?.anchor;
      const ops = todoInsertOps(
        value.blocks,
        todo,
        ask.agentName,
        ask.thread,
        anchor && 'block' in anchor ? anchor.block : undefined,
      );
      if (!ops.length) continue;
      this.#todosInserting.add(todo.block);
      const sentOn = this.#connection;
      void this.blocks(ops).then(
        () => this.#todosInserting.delete(todo.block),
        () => {
          this.#todosInserting.delete(todo.block);
          // A refused save is tried again on the next verified view. A lost one was still being
          // settled when the replacement connection's view arrived, so it is tried again here: at
          // most once per replacement, and not when that view already has the block.
          if (this.#closed || this.#error || this.#connection === sentOn) return;
          const { asks, threads } = this.#projection;
          if (asks && threads) void this.#askTodos(asks, this.#projection, threads);
        },
      );
    }
  }

  /** The order of the content that the page shows. */
  get seq() {
    return this.texts.order;
  }
  get earlier() {
    return this.texts.earlier;
  }

  blocksOver(ops: readonly BlockOp[]) {
    if (this.texts.page) return this.texts.tooLarge(ops);
    // Right after the page opened (#9478): `blocks` waits for the answer, and refuses with the reason
    // what is too large then.
    if (!this.texts.told) return undefined;
    return blocksOverFrame(
      { space: this.bootstrap.space, page: this.page.pageId, epoch: this.page.epoch },
      ops,
    );
  }

  async blocks(
    ops: readonly BlockOp[],
    attachments?: attachment.DocumentChange,
    guard?: BlocksGuard,
  ): Promise<BlocksOutcome> {
    if (this.#closed || this.#error) throw new Error('Page editing unavailable');
    let c = await this.#joined();
    if (this.texts.page && (!attachments || attachment.emptyDocumentChange(attachments))) {
      await this.texts.change(ops, guard);
      if (this.canWork()) this.#retryTodoNumbers();
      return { droppedHunks: [], seq: this.texts.order };
    }
    const operationId = crypto.randomUUID();
    let result: BlocksResult;
    // A cut can take the change on its way, its answer, or the answer to what became of it. The page
    // asks on its next connection, and sends the change again if it never arrived, under the same ID:
    // the serve applies an ID once (#9375).
    for (let asks = false; ;) {
      if (guard && !asks) {
        // What others changed while the line was cut is on the page first.
        while (!(await this.#published()));
        guard(this.#admitted.blocks ?? {});
      }
      try {
        result = await (asks ? c.saveStatus(operationId) : c.blocks(operationId, ops, attachments));
        if (!asks || (result.state !== 'absent' && !unfinished(result))) break;
        if (result.state === 'absent') asks = false;
        else await new Promise((resolve) => setTimeout(resolve, 100));
      } catch (error) {
        if (!(error instanceof Error)) throw error;
        const sent: boolean = asks || !(error instanceof SaveNotApplied);
        const next = c.active ? undefined : await this.#opensAgain(c);
        if (!next) throw asks || (sent && !c.active) ? new SaveOutcomeUnknown(operationId) : error;
        asks = sent;
        c = next;
      }
    }
    settled(result);
    // A serve that names what the batch applied through (#6735) ends the wait when this tab holds
    // it; one that does not (an older serve, or a status reply) is waited out by revision. The
    // objects hold the commit before the page shows it: a line that is cut in between leaves that
    // to the next connection, and until then the page has the batch only from its sender.
    do {
      if (result.appliedThrough) await this.#holds(result.appliedThrough, operationId);
      else await this.#showsRevision(result.revision);
    } while (!(await this.#published()));
    if (this.canWork()) this.#retryTodoNumbers();
    // A status reply carries no receipt: the page's text then shows what landed.
    return { droppedHunks: result.receipt?.droppedHunks ?? [], seq: this.texts.order };
  }
  async changeTitleMatch(url: string, ignore: boolean): Promise<void> {
    if (this.#closed || !this.canWork()) throw new Error('Owner page unavailable');
    const facts = await readWorkFacts(this.mount, this.page.pageId, undefined, {
      exclusion: { url, ignore },
    });
    if (this.#closed) return;
    // A read started before the change must not replace the mutation response.
    this.#workFactsRequest?.abort();
    this.#workFactsPending = false;
    this.#workFacts = facts;
    this.#publish();
  }
  refreshProgress(): void {
    void this.#progressReads.refresh();
  }
  canMetadata(): boolean {
    return this.canWork();
  }
  async metadataRevision(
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
  ): Promise<string> {
    const conversion = (value: typeof shown) =>
      canonical({
        pageType: value.pageType,
        blocks: value.blocks,
        convertedAt: value.convertedAt,
      });
    const conversionChanged = () =>
      shown.source !== this.#admitted.source || conversion(shown) !== conversion(this.#admitted);
    const metadata = (
      value: Pick<PageView, 'questions' | 'pageState'> &
        Partial<Pick<PageView, 'title' | 'icon' | 'resources' | 'team' | 'owner'>>,
    ) =>
      canonical(
        scope === 'page-state'
          ? { pageState: value.pageState ?? 'todo' }
          : scope === 'title'
            ? { title: value.title ?? '' }
            : scope === 'icon'
              ? { icon: value.icon ?? null }
              : scope === 'team'
                ? { team: value.team ?? null, owner: value.owner ?? null }
                : typeof scope === 'object'
                  ? (value.resources?.entries[scope.resourceKey] ?? null)
                  : { questions: value.questions },
      );
    const changed = () =>
      scope === 'conversion' ? conversionChanged() : metadata(shown) !== metadata(this.#admitted);
    // A reconnect must not make an already unseen change appear to be the displayed base.
    if (changed())
      throw new SaveRefused(
        'COLAB_STALE_BASE',
        'Page metadata changed. Read it again before writing.',
      );
    // Freeze the displayed page's current admitted base before sending a metadata write.
    const connection = await this.#settled();
    // Capture through the same serialized owner as Export: a newly admitted revision cannot
    // silently turn an old visible choice into an edit of newer metadata.
    return connection.run(async () => {
      if (!this.canMetadata() || connection !== this.#connection)
        throw new Error('Page metadata editing unavailable');
      if (changed())
        throw new SaveRefused(
          'COLAB_STALE_BASE',
          'Page metadata changed. Read it again before writing.',
        );
      const revision = await connection.objects.revision();
      this.#metadataCuts.set(revision, connection.objects.cuts());
      if (this.#metadataCuts.size > 32)
        this.#metadataCuts.delete(this.#metadataCuts.keys().next().value!);
      return revision;
    });
  }
  /** Verify a fresh head without retiring the page connection; retry only if its cuts agree. */
  async #membershipOnlyRevision(connection: Connection, cuts: string): Promise<string | undefined> {
    const registration = this.registration;
    const admission = new Admission(
      this.bootstrap.space,
      this.page.pageId,
      this.page.epoch,
      this.bootstrap.owner,
      registration,
    );
    await admission.restore();
    if (this.#closed || this.#error || connection !== this.#connection) return undefined;
    const witness = new Connection(
      admission,
      this.mount,
      this.page.sharing,
      () => {},
      () => {},
      ['colab-sync-v2', COMMIT_POSITION_PROTOCOL],
      true,
    );
    try {
      await witness.ready;
      return await connection.run(async () => {
        if (
          this.#closed ||
          this.#error ||
          connection !== this.#connection ||
          !connection.active ||
          this.registration !== registration ||
          connection.objects.cuts() !== cuts ||
          witness.objects.cuts() !== cuts ||
          admission
            .statements()
            .slice(connection.admission.statements().length)
            .some(
              ({ payload }) =>
                'pageId' in payload.value && payload.value.pageId === this.page.pageId,
            )
        )
          return undefined;
        await connection.admission.advanceFrom(admission);
        connection.admission.validatePage(this.page.sharing);
        if (!connection.admission.ownerDevice(registration.deviceId)) return undefined;
        return connection.objects.revision();
      });
    } finally {
      witness.close();
    }
  }
  async metadata(
    action: MetadataAction,
    body: Record<string, unknown>,
    expectedRevision: string,
  ): Promise<void> {
    if (!this.canMetadata()) throw new Error('Page metadata editing unavailable');
    const c = await this.#current;
    const operationId = crypto.randomUUID();
    let result: SaveResult;
    try {
      result = await c.metadata(operationId, action, body, expectedRevision);
    } catch (error) {
      if (error instanceof SaveNotApplied || !(error instanceof Error) || c.active) throw error;
      result = await this.#settleLost(c, operationId);
    }
    if (
      action !== 'html.checkbox' &&
      result.state === 'rejected' &&
      result.code === 'COLAB_STALE_BASE'
    ) {
      const cuts = this.#metadataCuts.get(expectedRevision);
      if (cuts !== undefined) {
        const revision = await this.#membershipOnlyRevision(c, cuts).catch(() => undefined);
        if (revision && revision !== expectedRevision) {
          const retryId = crypto.randomUUID();
          try {
            result = await c.metadata(retryId, action, body, revision);
          } catch (error) {
            if (error instanceof SaveNotApplied || !(error instanceof Error) || c.active)
              throw error;
            result = await this.#settleLost(c, retryId);
          }
        }
      }
    }
    settled(result);
    await this.#showsRevision(result.revision);
  }
  /** The serve counts every device but its own as "other". This device's own changes are not
   * other devices': it can combine them itself, so the page-size surface counts them as its own. */
  #mine(usage: PageUsage, own: number): PageUsage {
    return {
      ...usage,
      otherDeviceUpdates: Math.max(0, usage.otherDeviceUpdates - Math.min(own, usage.updates)),
    };
  }
  /** How full the page is now. Never retried: the next request asks again. */
  async usage(): Promise<PageUsage> {
    if (this.#closed || this.#error) throw new Error('Page usage unavailable');
    const c = await this.#current;
    const usage = await c.usage();
    return this.#mine(usage, c.objects.tail(this.registration.deviceId));
  }
  /** Combine the serve's own stream, then this device's: each device combines only its own. The
   * page's content is unchanged, so the editor's base is too; nothing is saved or resent. */
  async compact(): Promise<CompactReport> {
    if (this.#closed || this.#error) throw new Error('Page compaction unavailable');
    const c = await this.#current;
    const device = this.registration.deviceId;
    const before = c.objects.tail(device);
    const serve = await c.compact();
    // The serve folds this device's stream too, and that checkpoint reaches this connection as a
    // notice only: catch up to it first, or the checkpoint this device seals next would take the
    // same position with other bytes and be refused.
    const settled = await this.#settled();
    let own: OwnCompaction;
    try {
      own = await this.#writer.compact();
    } catch {
      own = { outcome: 'not-combined' };
    }
    const combined = serve.compacted || own.outcome === 'combined';
    // After this device combined, ask again so `after` is what the serve now counts.
    const after = own.outcome === 'combined' ? await settled.usage() : serve.after;
    return {
      pageId: serve.pageId,
      compacted: combined,
      ...(combined
        ? {}
        : {
            skipped:
              serve.skipped === 'not-combined' || own.outcome === 'not-combined'
                ? ('not-combined' as const)
                : ('nothing-to-combine' as const),
          }),
      by: serve.by,
      through: serve.through,
      mergedObjects: serve.mergedObjects + (own.outcome === 'combined' ? own.merged : 0),
      sourceSha256: serve.sourceSha256,
      before: this.#mine(serve.before, before),
      after: this.#mine(after, settled.objects.tail(device)),
    };
  }
  async #settleLost(lost: Connection, operationId: string): Promise<SaveResult> {
    try {
      const next = await this.#reopened(lost);
      return await next.saveStatus(operationId);
    } catch {
      throw new SaveOutcomeUnknown(operationId);
    }
  }
  /** The page's connection once the tab has joined its page there, also when a cut comes first. */
  async #joined(): Promise<Connection> {
    for (;;) {
      const c = await this.#opensAgain();
      if (!c) throw new Error('Page editing unavailable');
      await this.texts.joined();
      if (c === this.#connection && c.active) return c;
    }
  }
  /** Whether the page ended. One that waits to come back has not. */
  get #over() {
    return this.#closed || (this.#error && !(this.#error instanceof RecoveryRequiredError));
  }
  /** The next connection of the page, however long it takes; none when the page is closed, or stopped
   * for a reason that it cannot mend itself. After a cut it opens again (`reconnect`), and its error
   * is gone then. */
  async #opensAgain(lost?: Connection): Promise<Connection | undefined> {
    while (!this.#over) {
      // Not `#current`: one that is given up for another opening never ends.
      const next = this.#connection;
      if (next && next !== lost && next.active && !this.#opening?.pending) return next;
      await new Promise((resolve) => setTimeout(resolve, 100));
    }
    return undefined;
  }
  /** The connection Live reopens after `lost` failed, once it is caught up. */
  async #reopened(lost: Connection, deadline = Date.now() + SAVE_REOPEN_MS): Promise<Connection> {
    while (!this.#closed && !this.#error && Date.now() < deadline) {
      const next = await connectionBefore(this.#current, deadline).catch(() => null);
      if (next && next !== lost && next.active) return next;
      await new Promise((resolve) => setTimeout(resolve, 100));
    }
    throw new Error('Page connection unavailable');
  }
  #retryLeft() {
    return retryLeft(this.bootstrap.space, this.page.pageId, this.registration.deviceId);
  }
  /** A lost connection stays `#current` while the page asks Remote why it ended, so a write waits
   * for the next one instead of taking the lost one for it (#7613). */
  #startWriter(key: string, finishes: () => Promise<boolean>) {
    return new Writer(
      key,
      () => this.#current,
      undefined,
      (lost) => this.#reopened(lost).catch(() => this.#current),
      finishes,
    );
  }
  /** The admitted page shows the saved source, so the editor's base moves with it. A merged save
   * is saved as a source the editor never held: it is shown once the page holds the digest the
   * serve named, or, for a save whose reply was lost, the revision its record names. */
  async #shows(
    source: string,
    attachments?: readonly attachment.AttachmentDescriptor[],
    mergedDigest?: string,
    revision?: string,
  ) {
    const deadline = Date.now() + SAVE_REOPEN_MS;
    const admitted = async (view: PageView) =>
      mergedDigest !== undefined
        ? encodeBinary(await digest(bytesOf(view.source))) === mergedDigest
        : (view.source === source &&
            (attachments === undefined || sameDescriptors(view.attachments ?? [], attachments))) ||
          (revision !== undefined &&
            (await this.#connection?.objects.revision().catch(() => null)) === revision);
    let saved: PageView | undefined;
    while (!this.#closed && !this.#error) {
      const view = this.#admitted;
      if (!saved && (await admitted(view))) saved = view;
      // The editor takes its next base from the published view. Verification may still be
      // pending, or a newer view may replace the saved one before it is published.
      if (
        saved &&
        (this.#projection.source === saved.source ||
          (saved.seq !== undefined && (this.#projection.seq ?? 0) >= saved.seq))
      )
        return;
      if (Date.now() >= deadline) return;
      await new Promise((resolve) => setTimeout(resolve, 25));
    }
  }
  /** Until this tab's objects hold `through`'s stream at or past its sequence, from the update
   * itself or an admitted checkpoint covering it, or the page stops. A combine changes the page
   * revision but not that position, so no deadline is needed. When the serve has announced a
   * checkpoint covering it that this tab only noted (the update was pruned before it arrived),
   * the existing catch-up admits that checkpoint: the notice alone never completes the wait. One
   * catch-up that still leaves the head behind settles the batch as not confirmed, so the status
   * line says so and the queue moves on. */
  async #holds(through: AppliedThrough, operationId: string) {
    for (;;) {
      if (this.#over) return;
      const c = this.#connection;
      if (c && c.objects.head(through.streamId).seq >= through.seq) return;
      if (!c?.objects.noticeCovers(through.streamId, through.seq)) {
        await new Promise((resolve) => setTimeout(resolve, 25));
        continue;
      }
      // One catch-up, never a loop: the caught-up connection holds the commit or it is reported.
      const next = await this.#settled().catch(() => undefined);
      if (this.#over) return;
      // Cut again: what the page took is not in doubt for that.
      if (!next) continue;
      if (next.objects.head(through.streamId).seq < through.seq)
        throw new SaveOutcomeUnknown(operationId);
      return;
    }
  }
  /** Whether the page has what its connection holds. If not, it may be worth asking again. */
  async #published(): Promise<boolean> {
    if (this.#over || ((await this.#connection?.applied()) && !this.#error)) return true;
    await new Promise((resolve) => setTimeout(resolve, 25));
    return false;
  }
  async #showsRevision(revision: string | undefined) {
    if (revision === undefined) return;
    const deadline = Date.now() + SAVE_REOPEN_MS;
    while (
      !this.#over &&
      Date.now() < deadline &&
      (await this.#connection?.objects.revision().catch(() => null)) !== revision
    )
      await new Promise((resolve) => setTimeout(resolve, 25));
  }
  close() {
    if (this.#closed) return;
    this.#closed = true;
    this.#unwatch?.();
    // What was typed or sent just before is still on its way: the connection stays for its answer,
    // out of sight, and a return waits for it.
    const last = this.kept && !this.#error && this.#connection?.busy ? this.#connection : undefined;
    const left = last ? undefined : this.#left();
    if (left) this.kept!.keep(this.page.pageId, left);
    this.#discardFold();
    this.#workFactsRequest?.abort();
    clearTimeout(this.#workFactsTimer);
    this.#cancelTodoRetries();
    this.#progressReads.close();
    this.#opening = null;
    this.#observation?.abort();
    if (typeof document !== 'undefined') removeVisibilityListener(this.#visibility);
    this.signal?.removeEventListener('abort', this.#abort);
    this.ask?.close();
    this.#pendingView = null;
    this.#admitted = { source: '', title: '' };
    this.#writer.close();
    this.#listeners.clear();
    const end = () => {
      this.#connection?.close();
      this.texts.close();
    };
    if (!last) return end();
    this.kept!.leaving(
      this.page.pageId,
      last.settled().then(() => {
        const left = this.#left();
        end();
        return left;
      }),
    );
  }
}
