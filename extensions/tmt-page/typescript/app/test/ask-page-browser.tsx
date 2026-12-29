import { anchorQuote, type ThreadAnchor } from '../src/thread-records.js';
import { pendingVectorData, type PendingVector } from './pending-vector.js';
/** Deterministic app data/Remote double. Never imported by production. */
import '@tmt/browser-ui/static.css';
import '../src/style.css';
import { flushSync } from 'react-dom';
import { createRoot, type Root } from 'react-dom/client';
import { StrictMode, type ReactNode } from 'react';
import { RouterProvider } from '@tanstack/react-router';
import { ReadRefusedError, type TerminalSend } from '../src/ask-remote.js';
import type { AskBinding, PageAsk } from '../src/ask-panel.js';
import type { MessageAttachments, ThreadBinding } from '../src/thread-store.js';
import { copyOfBoard } from '../src/board/boards.js';
import { serveBoards, type BoardTrial } from './board-serve.js';
import { statusBatch } from './status-batch.js';
import {
  AttachmentStaleError,
  AttachmentUploadError,
  type AttachmentBinding,
  type StoredAttachment,
} from '../src/attachment-service.js';
import type { FrozenAttachmentUpload } from '../src/attachment-channel.js';
import type { DocumentFiles } from '../src/document-files.js';
import { AttachmentReadError } from '../src/attachments.js';
import { ExportBundle } from '../src/export.js';
import type { QuoteSelector, ThreadView } from '../src/thread-records.js';
import type { JsonValue, Projection } from '../src/fold-protocol.js';
import type { BlockOp } from '../src/block-model.js';
import type { PageView, PageBinding, PageTransport } from '../src/transport.js';
import { PageEnvironmentProvider, usePageEnvironment } from '../src/page-environment.js';
import { createAppRouter } from '../src/router.js';
import { rememberPages } from '../src/quick-switcher-source.js';
import { RemotePresence } from '../src/remote-presence.js';
import { LocalDraftStore, type DraftStore } from '../src/draft-store.js';
import type { ComposerEdit } from '../src/components/message-composer-edit.js';
import type { AgentDestination } from '../src/live-ask.js';
import { ManagementError, type ManagementPort } from '../src/management.js';
import type { ProjectChange } from '../src/projects.js';
import { commentsForAnswerBatch } from '../src/answer-batch.js';
import { inspectQuestions } from '../src/questions.js';
import { fixtureAttempt } from './ask-browser-attempt.js';
import { ThreadStatusCoordinator } from '../src/thread-status-coordinator.js';
import { projectThreadPresentation } from '../src/thread-status-presentation.js';
import { ThreadStatusSeen } from '../src/thread-status-view.js';
import type { ThreadStatusView } from '../src/thread-status.js';
import type { MessageState, SendNowProgress } from '../src/message-state.js';
import { destination, id, pageLink, RemoteDouble, selection } from './ask-fixtures.js';
let root: Root | undefined;
let appRouter: ReturnType<typeof createAppRouter> | undefined;
let sends: RemoteDouble;
let dispatched: RemoteDouble[];
let actions: string[];
let projectRequests: ProjectChange[];
let pinRequests: { pageId: string; pinned: boolean }[];
let spaceHomeReads: number;
let spaceHomeRunning: number;
let spaceHomeAborted: number;
let releaseSpaceHome: (() => void) | undefined;
let answerAttempts: {
  input: Parameters<AskBinding['prepare']>[0];
  selection: ReturnType<typeof selection>;
  operationId: string;
}[];
let publish: ((value: PageView) => void) | undefined;
let fail: ((error: Error) => void) | undefined;
let records: PageAsk[];
let current: PageView;
/** One linked sub-page: enough for the work band to have a list to open. */
const SUBPAGE_WORK: NonNullable<PageView['work']> = {
  version: 2,
  order: ['20000000-0000-4000-8000-000000000002'],
};
let attentionFailure = false;
export function failAttentionOnce() {
  attentionFailure = true;
}
let registryAgents: readonly AgentDestination[] = [];
let admitFixtureQuestions = true;
let seen: ThreadStatusSeen | undefined;
let seenOpens = 0;
let scope = 'epoch-1';
let pageEpoch = '1';
let openGate: (() => void) | undefined;
let ownerDevice = true;
let hooks: { seed(body?: string): Promise<unknown>; agentResolves(): void } | undefined;
/** These scenarios model admitted first-party pages. Explicitly supply their registry instead
 * of making the UI infer registration authority from markup. Keep removed registrations. */
function registerFixtureQuestions() {
  if (!admitFixtureQuestions) return;
  const entries = [...(current.questions ?? [])];
  for (const question of inspectQuestions(current.source).questions) {
    if (entries.some((entry) => entry.id === question.id)) continue;
    const matches = registryAgents.filter((agent) => agent.agentName === question.agent);
    entries.push({
      id: question.id,
      title: question.title,
      state: 'open',
      ...(matches.length === 1
        ? { agent: { id: matches[0].agent, name: matches[0].agentName } }
        : {}),
      attribution: { writerId: id(4), timeMs: 1 },
    });
  }
  current = { ...current, questions: entries };
}
/** What a viewer is given while the discussion is unverified: the document, without its threads and asks. */
function shown(): PageView {
  registerFixtureQuestions();
  if (!current.discussionPending) return current;
  const {
    threads: _threads,
    asks: _asks,
    threadPresentations: _presentations,
    ...document
  } = current;
  return document;
}
/** Parent-computed presentation inputs, as Live publishes them. */
function emit() {
  registerFixtureQuestions();
  if (current.discussionPending) return publish?.(shown());
  current = {
    ...current,
    threadPresentations: (current.threads ?? []).map((thread) =>
      projectThreadPresentation(thread, current.asks ?? [], seen, ownerDevice),
    ),
  };
  publish?.(current);
}
let readRefusal: ConstructorParameters<typeof ReadRefusedError>[0] | undefined;
let trackingGate: Promise<void> | undefined;
let releaseTracking: (() => void) | undefined;
/** The next Send now or Abandon stays in flight, as a slow Remote would hold it, until
 * `finishTracking`. */
export function holdTracking() {
  trackingGate = new Promise((resolve) => (releaseTracking = resolve));
}
export function finishTracking() {
  releaseTracking?.();
  releaseTracking = undefined;
  trackingGate = undefined;
}
let prepareRelease: (() => void) | undefined;
let releaseChatIntent: (() => void) | undefined;
export function chatIntentWaiting() {
  return !!releaseChatIntent;
}
export function finishChatIntent() {
  releaseChatIntent?.();
  releaseChatIntent = undefined;
}
let preparing: Promise<void> | undefined;
let finishDirectory: (() => void) | undefined;
let failNextStatus = false;
let releaseStatusNotice: (() => void) | undefined;
export function finishStatusNotice() {
  releaseStatusNotice?.();
  releaseStatusNotice = undefined;
}
/** The next status action fails before it is published, like a lost connection. */
let sourceSaves = 0;
let failQuestionAction: 'question.handle' | 'question.reopen' | undefined;
export function failQuestionActionOnce(action: 'question.handle' | 'question.reopen') {
  failQuestionAction = action;
}
export function questionDismissProof() {
  return { source: current.source, questions: current.questions, actions: [...actions] };
}
/** The next Source save waits for `releaseEdit`, as a slow Save does. */
let editGate: { held?: Promise<void>; release?(fail: boolean): void } = {};
export function holdEdit() {
  editGate.held = new Promise<void>(
    (resolve, reject) =>
      (editGate.release = (fail) => (fail ? reject(new Error('Save failed')) : resolve())),
  );
}
export function releaseEdit(options: { fail?: boolean } = {}) {
  editGate.release?.(!!options.fail);
  editGate = {};
}
let pageLoads = 0;
/** Page snapshots the route or a reopen asked the transport for. */
export function pageLoadCount() {
  return pageLoads;
}
/** Source saves the page asked the binding for. */
export function sourceSaveCount() {
  return sourceSaves;
}
/** The binding reports a stale epoch, so the page reopens the same page with a new binding. */
export function staleEpoch() {
  fail?.(new Error('STALE_EPOCH'));
}
export function failStatusOnce() {
  failNextStatus = true;
}
let holdNextStatus = false;
let heldStatus: { release(fail: boolean): void; settled: Promise<void> } | undefined;
/** The next status change waits for `releaseStatus`. */
export function holdStatusOnce() {
  holdNextStatus = true;
}
/** Settles the held status change, then waits until the page has rendered its outcome. */
export async function releaseStatus(options: { fail?: boolean } = {}) {
  const held = heldStatus!;
  heldStatus = undefined;
  held.release(!!options.fail);
  await held.settled;
  await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)));
}
let questionDirectory: Promise<void> | undefined;
let releaseQuestionDirectory: (() => void) | undefined;
export function finishQuestionDirectory() {
  releaseQuestionDirectory?.();
  releaseQuestionDirectory = undefined;
}
let presentationAgents: AgentDestination[] = [];
let presentationReads = 0;
/** Agent directory reads: one per composer that mounts. */
let directoryReads = 0;
let presentationGate: Promise<void> | undefined;
let releasePresentation: (() => void) | undefined;
let rejectPresentation = false;
let presentationClient: AskBinding | undefined;
let presentationAsk: AskBinding | undefined;

export function finishMentionDirectory() {
  finishDirectory?.();
}
let holdAttachmentUploads = false;
let releaseAttachmentUpload: (() => void) | undefined;
let replacedFiles = false;
let rekeyed = false;
/** Reload-surviving stand-in for the encrypted device store (its crypto has unit tests). */
let releaseDraftRead: (() => void) | undefined;
let releaseDraftWrites: (() => void) | undefined;
let boards: ReturnType<typeof serveBoards>;
/** The same, begun while the serve holds the board's pictures back. */
export async function exportedWhileHeld() {
  const copy = exportedBoard();
  // Long enough for a copy that does not wait to be made of what is there.
  const early = await Promise.race([
    copy.then(() => true),
    new Promise<boolean>((done) => setTimeout(() => done(false), 700)),
  ]);
  boards.release();
  return { early, ...(await copy) };
}
/** What an export of the open page would have of its whiteboard. */
export async function exportedBoard() {
  const { items, look, pictures } = await copyOfBoard(id(1));
  const drawn = await createImageBitmap(new Blob([look as BlobPart], { type: 'image/png' }));
  const canvas = new OffscreenCanvas(drawn.width, drawn.height).getContext('2d')!;
  canvas.drawImage(drawn, 0, 0);
  const middle = canvas.getImageData(drawn.width / 2, drawn.height / 2, 1, 1).data;
  return {
    middle: Array.from(middle.subarray(0, 3)),
    kinds: Object.values(items).map((item) => (item as { kind: string }).kind),
    head: Array.from(look.subarray(1, 4)),
    pictures: pictures.length,
    elsewhere: await copyOfBoard(id(2)).catch((error: Error) => error.message),
  };
}
/** Unmount the current React root and let its draft-session close flush settle before clearing storage. */
export const boardHolds = (type: string) => boards.hold(type);
export const boardReleases = () => boards.release();
export function agentDraws(drawing: { by: string; items: Parameters<typeof boards.draw>[2] }) {
  boards.draw('chat', drawing.by, drawing.items);
}
export function refuseBoardChange(code: string) {
  boards.refuse(code);
}
export async function unmount() {
  finishDraftRead();
  releaseDraftWrite();
  root?.unmount();
  root = undefined;
  document.getElementById('ask-page-fixture')?.remove();
  await new Promise((resolve) => setTimeout(resolve, 0));
}

export function finishDraftRead() {
  releaseDraftRead?.();
  releaseDraftRead = undefined;
}
/** Lets the held draft writes of the first page finish (the `split` store). */
export function releaseDraftWrite() {
  releaseDraftWrites?.();
}
/** `split`: the first page's writes wait for `releaseDraftWrite` and then succeed; every other
 * page's writes fail. */
function sessionDrafts(mode: 'session' | 'failing' | 'split', wait?: Promise<void>): DraftStore {
  const held =
    mode === 'split'
      ? new Promise<void>((resolve) => {
          releaseDraftWrites = resolve;
        })
      : undefined;
  const name = (page: string) => `colab-fixture-drafts:${page}`;
  const read = (page: string) =>
    new Map<string, ComposerEdit>(JSON.parse(sessionStorage.getItem(name(page)) ?? '[]'));
  return {
    async load(page) {
      await wait;
      return read(page);
    },
    async apply(page, changes) {
      if (mode === 'failing' || (mode === 'split' && page !== id(1))) return false;
      await held;
      const drafts = read(page);
      for (const [key, edit] of changes) {
        drafts.delete(key);
        if (edit) drafts.set(key, edit);
      }
      sessionStorage.setItem(name(page), JSON.stringify([...drafts]));
      return true;
    },
  };
}
/** The work under the first three outline sections (#6687): Overview has one of two to-dos checked
 * and holds Details with both checked (3/4), and Decisions has an open to-do and a waiting question. */
const OUTLINE_WORK: Record<number, Record<string, unknown>[]> = {
  0: [
    { type: 'todo', props: { checked: true }, text: { s: 'Write the outline', marks: [] } },
    { type: 'todo', props: { checked: false }, text: { s: 'Review the outline', marks: [] } },
  ],
  1: [
    { type: 'todo', props: { checked: true }, text: { s: 'List the details', marks: [] } },
    { type: 'todo', props: { checked: true }, text: { s: 'Check the details', marks: [] } },
  ],
  2: [
    { type: 'todo', props: { checked: false }, text: { s: 'Decide the release', marks: [] } },
    // Registered and unanswered (`questions` below): the answer, not the block, says it waits.
    {
      type: 'question',
      props: { kind: 'short', description: 'The release notes are ready.' },
      text: { s: 'Ship this week?', marks: [] },
    },
  ],
};
/** A heading's (0) or its paragraph's (1) position: A to F for the first three sections, then
 * two letters after Z, so any number of sections keeps its order. */
function outlinePos(index: number, part: 0 | 1) {
  if (index < 3) return String.fromCharCode(65 + index * 2 + part);
  const n = (index - 3) * 2 + part;
  return `Z${String.fromCharCode(65 + Math.floor(n / 26))}${String.fromCharCode(65 + (n % 26))}`;
}
// This fixture routes by hash, so it supplies the thread fragment through the page environment.
function FixtureThreadFragment({ threadId, children }: { threadId: string; children: ReactNode }) {
  const environment = usePageEnvironment();
  return (
    <PageEnvironmentProvider
      value={{ ...environment, threadFragment: () => ({ read: () => threadId, write: () => {} }) }}
    >
      {children}
    </PageEnvironmentProvider>
  );
}

export async function mount(
  options: {
    creator?: boolean;
    dismissQuestions?: boolean;
    /** Expose each real Ask own-publication for pending-send lifecycle scenarios. */
    observeSend?: boolean;
    holdChatForApproval?: boolean;
    holdChatIntent?: boolean;
    /** Viewer-owned records survive this private fixture's reload. */
    persistAttention?: boolean;
    /** Comment-capable binding without the independent Ask facade. */
    commentOnly?: boolean;
    /** A bounded preparation fault before any intent exists. */
    prepareFailures?: number;
    /** Real fixture ledger refusals, so reload retries exercise the same admission as production. */
    refuseAsks?: number;
    checking?: boolean;
    /** Explicit admitted-directory presentation states; production discovery remains unchanged. */
    agents?: AgentDestination[];
    /** Names the observed directory lists, as it does for a viewer who holds no Ask record. */
    presentation?: readonly string[];
    agentsUnavailable?: boolean;
    /** One barrier shared by all destination reads in this mounted question page. */
    holdQuestionDirectory?: boolean;
    /** The status coordinator resolves mentions against the directory and records each notice. */
    statusAgents?: boolean;
    /** Seed an unseen agent resolution before restoring the selected thread. */
    restoreResolvedThread?: boolean;
    /** Hold only notification completion, after the ordinary record and status are admitted. */
    holdStatusNotice?: boolean;
    /** `sealed` is the store of the shipped app. */
    drafts?: 'session' | 'failing' | 'split' | 'sealed';
    /** A Remote that offers terminal sends (#7184): the owner's own browser, or `false` for any
     * other device, whose capabilities do not list them. */
    terminalSends?: boolean;
    /** Hold the existing draft-store read to test shortcut lifetime fences. */
    holdDraftRead?: boolean;
    /** In-memory storage; a file name steers the outcome: `refuse`, `unknown`, `stale`. */
    attachments?: boolean;
    /** With `attachments`: the page's document shows one stored image, `#full`. */
    pageImage?: boolean;
    /** An Export panel with one included attachment and one of each outcome that includes none. */
    exportAttachments?: boolean;
    /** A real exported attachment label for filename containment and download checks. */
    exportAttachmentName?: string;
    /** An admitted reply already present in the initial loader snapshot. */
    pastReplies?: boolean;
    /** The earlier reply's text, such as one citing this page's blocks (#7056). */
    pastReply?: string;
    /** Other pages the space home already listed, which a reply's page citations name (#7354). */
    listedPages?: readonly { id: string; title: string; icon?: string }[];
    /** Restore saved question history before the first loader/binding view. */
    restoreQuestionPage?: boolean;
    /** Retain the committed answer until the test releases the verified projection. */
    holdQuestionView?: boolean;
    /** One answer publication fails, before commit or after a deliberately lost acknowledgement. */
    failAnswerAt?: number;
    recordBeforeFail?: boolean;
    /** Every answer is committed, and its caller never hears of it. */
    loseAnswerReceipts?: boolean;
    /** Presentation-only test port for the real Manage dialog. */
    management?: ManagementPort;
    strict?: boolean;
    /** The viewer writes projects: the space's names and the ones this page is in. */
    /** `deepLink`: the page was opened by a link, so no list was loaded before it. */
    projects?: {
      names: string[];
      current: string[];
      fail?: boolean;
      /** The next `page.pin` request is refused with this code. */
      pinFail?: string;
      deepLink?: boolean;
      /** The first owner-list read waits until it is aborted or `releaseSpaceHome()`. */
      slowRead?: boolean;
    };
    /** The page is readable by anyone who holds its link. */
    shared?: boolean;
    /** The Remote door cannot be read, so the header shows its attention mark. */
    remoteOffline?: boolean;
    /** Historical turns are part of the initial load, not a live arrival batch. */
    history?: 'thread' | 'chat';
    /** The page's layout and, for a canvas, its reason; absent is `freeform`. */
    layout?: Projection['layout'];
    layoutReason?: string;
    /** The page opens with its document only; `verifyDiscussion` brings the threads and asks. */
    discussionPending?: boolean;
    /** The page has one sub-page, so its work band opens a list. */
    subpage?: boolean;
    /** A structured page with a text-bearing block. */
    structured?: boolean;
    /** The page keeps a whiteboard. */
    board?: boolean;
    ticketReferences?: 'owner' | 'reader';
    ticketHtml?: boolean;
    /** A long structured page with headings for the outline. */
    structuredOutline?: boolean;
    outlineFirstTitle?: string;
    /** Its first heading, Overview, is a topic holding Details (#7243). */
    outlineTopic?: boolean;
    /** Enable the owner’s keyboard block selection without allowing a fixture write. */
    selectOutlineBlocks?: boolean;
    /** Accept plain paragraph edits and publish them back to the open page. */
    editOutlineText?: boolean;
    /** Include a list row and a unique late quote for the shared comment-lane measurements. */
    commentMeasureQuote?: string;
    /** The page's sections: fewer than three, or more than the window holds after the first three. */
    outlineSections?: number;
    /** This many more to-dos after the outline, for the To-dos measurements. */
    scaleTodos?: number;
    /** The same sections' blocks without their headings: a page with no outline (#6951). */
    headingless?: boolean;
    /** A checked to-do in each section after the first three, so each counts as done. */
    outlineTodos?: boolean;
    /** Open to-dos with these texts, after the page's own blocks. */
    todoTexts?: readonly string[];
    /** The page's title, when it is not the fixture's short one. */
    pageTitle?: string;
    /** How the serve of the page's boards behaves. */
    boardTrial?: BoardTrial;
    /** What the mockup shows, on a phone's width. */
    structuredMarkup?: string;
    structuredKind?: 'diagram' | 'duplicate' | 'image' | 'mockup' | 'table';
  } = {},
) {
  resumeAttachmentUploads();
  finishStatusNotice();
  finishQuestionDirectory();
  boards = serveBoards(id(1), options.boardTrial);
  root?.unmount();
  document.getElementById('ask-page-fixture')?.remove();
  document.getElementById('root')?.setAttribute('hidden', '');
  const ticketSpace = options.ticketReferences ? selection().space : undefined;
  location.hash = ticketSpace ? 'space=' + ticketSpace + '&path=/pages/' + id(1) : '/pages/welcome';
  const host = document.createElement('div');
  host.id = 'ask-page-fixture';
  document.body.append(host);
  sends = new RemoteDouble();
  dispatched = [];
  actions = [];
  directoryReads = 0;
  projectRequests = [];
  pinRequests = [];
  spaceHomeReads = 0;
  spaceHomeRunning = 0;
  spaceHomeAborted = 0;
  releaseSpaceHome = undefined;
  answerAttempts = [];
  readRefusal = undefined;
  records = options.pastReplies
    ? [
        {
          operationId: id(21),
          requestId: `req_${id(901)}`,
          writer: id(4),
          agent: id(6),
          agentName: 'Agent 1',
          deviceName: 'You',
          issuedAt: Date.now() - 60_000,
          machine: id(5),
          message: 'An earlier question',
          state: 'accepted',
          canTrack: true,
          reply: options.pastReply ?? 'A reply from before this page opened.',
        },
      ]
    : [];
  admitFixtureQuestions = true;
  attentionFailure = false;
  const ticketText = 'Read #6745, W-182, and the Colab page. Ignore #9000.';
  const relatedHref = new URL(location.pathname, location.origin);
  relatedHref.hash = 'space=' + ticketSpace + '&path=/pages/' + id(2);
  current = {
    source: '<p id="selected">Exact selected text</p>',
    ...(options.board && {
      pageType: 'blocks' as const,
      blocks: {},
      board: { page: id(2), conversation: 'chat' },
    }),
    ...((options.structured || options.structuredOutline) && {
      pageType: 'blocks' as const,
      blocks: options.structuredOutline
        ? Object.fromEntries(
            [
              options.outlineFirstTitle ?? 'Overview',
              'Details',
              'Decisions',
              ...Array.from(
                { length: Math.max(0, (options.outlineSections ?? 3) - 3) },
                (_, index) => `Section ${index + 4}`,
              ),
            ]
              .slice(0, options.outlineSections ?? 3)
              .flatMap((title, index) => [
                ...(options.headingless
                  ? []
                  : [
                      [
                        id(101 + index * 2),
                        {
                          type: 'heading',
                          parent: 'root',
                          pos: outlinePos(index, 0),
                          props:
                            index === 0
                              ? options.outlineTopic
                                ? { topic: true }
                                : {}
                              : { level: index === 1 ? 3 : 2 },
                          text: { s: title, marks: [] },
                        },
                      ] as const,
                    ]),
                [
                  id(102 + index * 2),
                  {
                    type: 'paragraph',
                    parent: 'root',
                    pos: outlinePos(index, 1),
                    props: {},
                    text: {
                      s:
                        options.commentMeasureQuote && index === 0
                          ? `${`${title} section. `.repeat(60)}${options.commentMeasureQuote}`
                          : `${title} section. `.repeat(100),
                      marks: [],
                    },
                  },
                ],
                ...(options.commentMeasureQuote && index === 0
                  ? [
                      [
                        id(108),
                        {
                          type: 'list',
                          parent: 'root',
                          pos: `${outlinePos(index, 1)}Z`,
                          props: { style: 'bullet' },
                          text: { s: 'Measure this list item.', marks: [] },
                        },
                      ] as const,
                    ]
                  : []),
                // The page counts its sections from these (#6687), as `workFacts.sections` says.
                ...(
                  OUTLINE_WORK[index] ??
                  (options.outlineTodos
                    ? [
                        {
                          type: 'todo',
                          props: { checked: true },
                          text: { s: `${title} done`, marks: [] },
                        },
                      ]
                    : [])
                ).map(
                  (block, at) =>
                    [
                      id(900 + index * 10 + at),
                      { parent: 'root', pos: `${outlinePos(index, 1)}${at}`, ...block },
                    ] as const,
                ),
              ]),
          )
        : {
            [id(98)]: {
              type: 'paragraph',
              parent: 'root',
              pos: 'V',
              props: {},
              text: options.ticketReferences
                ? {
                    s: ticketText,
                    marks: [
                      {
                        from: ticketText.indexOf('Colab page'),
                        to: ticketText.indexOf('Colab page') + 'Colab page'.length,
                        mark: 'link',
                        value: relatedHref.href,
                      },
                      {
                        from: ticketText.indexOf('#9000'),
                        to: ticketText.indexOf('#9000') + '#9000'.length,
                        mark: 'code',
                      },
                    ],
                  }
                : { s: 'Exact selected text', marks: [] },
            },
          },
    }),
    // Sections are progress (#6619): Overview done, Details (under it) in progress, Decisions
    // waiting on a person.
    ...(options.structuredOutline && {
      questions: [
        {
          id: id(921),
          title: 'Ship this week?',
          state: 'open' as const,
          attribution: { writerId: id(4), timeMs: 1 },
        },
      ],
      workFacts: {
        state: 'working' as const,
        known: true,
        pulls: [],
        activity: null,
        asOfMs: 1,
        sections: [
          {
            id: id(101),
            title: 'Overview',
            level: 2,
            done: 3,
            total: 4,
            state: 'working' as const,
          },
          { id: id(103), title: 'Details', level: 3, done: 2, total: 2, state: 'done' as const },
          {
            id: id(105),
            title: 'Decisions',
            level: 2,
            done: 0,
            total: 1,
            state: 'needs-you' as const,
            questions: 1,
          },
        ],
      },
    }),
    title: options.pageTitle ?? 'Live shared page',
    own: options.persistAttention
      ? JSON.parse(sessionStorage.getItem('test:attention-own') ?? '{}')
      : {},
    ...(options.discussionPending ? { discussionPending: true } : { asks: records, threads: [] }),
    publisherAgent: 'Agent 1',
    ...(options.layout ? { layout: options.layout } : {}),
    ...(options.layoutReason ? { layoutReason: options.layoutReason } : {}),
    ...(options.subpage ? { work: SUBPAGE_WORK } : {}),
    ...(options.creator
      ? { owner: { id: destination().agent, name: options.presentation?.[0] ?? 'Agent 1' } }
      : {}),
  };
  if (options.todoTexts)
    current = {
      ...current,
      blocks: {
        ...current.blocks,
        ...Object.fromEntries(
          options.todoTexts.map((s, n) => [
            id(970 + n),
            {
              type: 'todo',
              parent: 'root',
              pos: `zz${n}`,
              props: { checked: false },
              text: { s, marks: [] },
            },
          ]),
        ),
      },
    };
  if (options.scaleTodos)
    current = {
      ...current,
      blocks: {
        ...current.blocks,
        ...Object.fromEntries(
          Array.from({ length: options.scaleTodos }, (_, n) => [
            `80000000-0000-4000-8000-${String(n).padStart(12, '0')}`,
            {
              type: 'todo',
              parent: 'root',
              pos: `zz${String(n).padStart(4, '0')}`,
              props: { checked: n % 3 === 0 },
              text: { s: `To-do ${n + 1}: check the shared page`, marks: [] },
            },
          ]),
        ),
      },
    };
  if (options.structuredKind === 'table') {
    // A table as wide as its column allows, in the first section: six columns of long cells.
    const columns = ['Area', 'Owner', 'State', 'Due', 'Risk', 'Notes'].map((name, at) => ({
      id: `c${at}`,
      name,
    }));
    current = {
      ...current,
      blocks: {
        ...current.blocks,
        [id(80)]: { type: 'table', parent: 'root', pos: 'BV', props: { columns } },
        ...Object.fromEntries(
          [1, 2, 3].map((row) => [
            id(80 + row),
            {
              type: 'row',
              parent: id(80),
              pos: String.fromCharCode(64 + row),
              props: {},
              cells: Object.fromEntries(
                columns.map((column) => [
                  column.id,
                  { s: `${column.name} ${row}: a long cell that wraps in its column`, marks: [] },
                ]),
              ),
            },
          ]),
        ),
      },
    };
  } else if (options.structuredKind === 'diagram') {
    // A diagram the page cannot draw, so its block offers Tell (#7040).
    current = {
      ...current,
      blocks: {
        ...current.blocks,
        [id(99)]: {
          type: 'diagram',
          parent: 'root',
          pos: 'W',
          props: {},
          text: { s: 'flowchart LR\n  A[', marks: [] },
        },
      },
    };
  } else if (options.structuredKind) {
    const kind = options.structuredKind;
    current = {
      ...current,
      blocks: {
        ...current.blocks,
        [id(99)]:
          kind === 'duplicate'
            ? {
                type: 'paragraph',
                parent: 'root',
                pos: 'W',
                props: {},
                text: { s: 'Exact selected text', marks: [] },
              }
            : kind === 'image'
              ? {
                  type: 'image',
                  parent: 'root',
                  pos: 'W',
                  props: {
                    layout: 'grid',
                    images: [
                      {
                        src: 'colab-attachment:00000000-0000-4000-8000-000000000098',
                        alt: 'A screenshot',
                      },
                    ],
                  },
                }
              : {
                  type: 'mockup',
                  parent: 'root',
                  pos: 'W',
                  // A desktop stage, scaled down in the column, so it offers its full-size view.
                  props: {
                    system: 'tmt-gui',
                    markup: options.structuredMarkup ?? '<p>Preview</p>',
                    preset: options.structuredMarkup ? '390' : '1440',
                  },
                },
      },
    };
  }
  registryAgents =
    options.agents ??
    Array.from({ length: 5 }, (_, index) => ({
      ...destination(),
      agent: id(6 + index),
      agentName: `Agent ${index + 1}`,
      presence: index === 0 ? ('active' as const) : ('unknown' as const),
    }));
  let preparationFailures = options.prepareFailures ?? 0;
  let askRefusals = options.refuseAsks ?? 0;
  presentationAgents = (options.presentation ?? []).map((agentName) => ({
    ...destination(),
    agentName,
    presence: 'active' as const,
  }));
  presentationGate = undefined;
  releasePresentation = undefined;
  rejectPresentation = false;
  questionDirectory = options.holdQuestionDirectory
    ? new Promise<void>((resolve) => {
        releaseQuestionDirectory = resolve;
      })
    : undefined;
  const ask: AskBinding = {
    async observeDestinations() {
      presentationReads++;
      const agents = structuredClone(presentationAgents);
      const failed = rejectPresentation;
      if (presentationGate) await presentationGate;
      if (failed) throw new Error('Fixture directory unavailable');
      return { kind: 'ready', checkedAt: Date.now(), destinations: agents };
    },
    async destinations() {
      directoryReads++;
      await questionDirectory;
      if (options.agentsUnavailable) throw new Error('Fixture directory unavailable');
      if (options.checking)
        await new Promise<void>((resolve) => {
          finishDirectory = resolve;
        });
      return (
        options.agents ??
        Array.from({ length: 5 }, (_, index) => ({
          ...destination(),
          agent: id(6 + index),
          agentName: `Agent ${index + 1}`,
          presence: index === 0 ? ('active' as const) : ('unknown' as const),
        }))
      );
    },
    async prepare(input) {
      if (preparationFailures > 0) {
        preparationFailures--;
        throw new Error('Fixture preparation unavailable');
      }
      // The fixture routes by hash, so location.href is not the mounted page URL a real app has.
      const captured = {
        ...selection(),
        ...input,
        url: pageLink(),
        ...(input.batch
          ? commentsForAnswerBatch(
              [...(current.threads ?? [])],
              input.batch,
              inspectQuestions(current.source),
              id(4),
            )
          : input.context
            ? { thread: input.context.thread.id, messageIds: [input.context.message.id] }
            : {}),
      };
      const fixture = fixtureAttempt(captured, input.destination, {
        retryOf: input.retryOf,
        mode: askRefusals-- > 0 ? 'refused' : options.holdChatForApproval ? 'held' : 'accepted',
        ...(options.observeSend
          ? {
              published: async (
                views: readonly import('../src/ask-records.js').AskLedgerView[],
              ) => {
                records = views.map((view) => ({
                  thread: view.intent.thread,
                  messageIds: view.intent.messageIds,
                  operationId: view.intent.operationId,
                  writer: view.writer,
                  message: view.intent.message,
                  agent: view.intent.agent,
                  agentName: view.agentName,
                  deviceName: view.deviceName,
                  issuedAt: view.intent.issuedAt,
                  machine: view.intent.machine,
                  state: view.state,
                  ...(view.intentOnly ? { intentOnly: view.intentOnly } : {}),
                  canTrack: true,
                }));
                current = { ...current, asks: records };
                emit();
                if (options.holdChatIntent && views.some((view) => view.intentOnly))
                  await new Promise<void>((resolve) => {
                    releaseChatIntent = resolve;
                  });
              },
            }
          : {}),
      });
      if (preparing) await preparing;
      const result = await fixture;
      sends = result.remote;
      dispatched.push(sends);
      if (input.context && input.comment.startsWith('Answer to “'))
        answerAttempts.push({
          input: structuredClone(input),
          selection: structuredClone(captured),
          operationId: result.attempt.preview.view.operationId,
        });
      return result.attempt;
    },
    async recheck(operationId) {
      actions.push(`recheck:${operationId}`);
      if (readRefusal) throw new ReadRefusedError(readRefusal);
    },
    async resend(operationId) {
      actions.push(`resend:${operationId}`);
    },
    async sendNow(operationId) {
      actions.push(`sendNow:${operationId}`);
      await trackingGate;
    },
    async abandon(operationId) {
      actions.push(`abandon:${operationId}`);
      await trackingGate;
    },
  };
  const stored = new Map<string, Uint8Array>();
  let staleOnce = true;
  let lostOnce = true;
  scope = 'epoch-1';
  pageEpoch = '1';
  replacedFiles = false;
  rekeyed = false;
  const attachments: AttachmentBinding | undefined = options.attachments
    ? {
        scope: () => scope,
        async limits() {
          return { payloadBytes: 12 * 1024 * 1024 };
        },
        async upload(input, target, progress) {
          actions.push(`attach:upload:${input.filename}`);
          progress(1, 2);
          if (holdAttachmentUploads)
            await new Promise<void>((resolve) => {
              releaseAttachmentUpload = resolve;
            });
          if (input.filename.includes('refuse'))
            throw new AttachmentUploadError({ kind: 'refused', reason: 'capacity' });
          const original = {
            transferId: crypto.randomUUID(),
            descriptor: {
              attachmentId: crypto.randomUUID(),
              epoch: pageEpoch,
              filename: input.filename,
              mediaType: input.mediaType,
              plaintextBytes: String(input.bytes.length),
              source:
                target.kind === 'message'
                  ? {
                      kind: 'message',
                      writerId: id(4),
                      messageId: target.messageId,
                      messageRevision: '1',
                    }
                  : { kind: 'document', sourceDigest: '0'.repeat(64) },
            },
          } as unknown as FrozenAttachmentUpload;
          if (input.filename.includes('unknown') && lostOnce) {
            lostOnce = false;
            stored.set(original.descriptor.attachmentId, input.bytes.slice());
            throw new AttachmentUploadError({ kind: 'unknown', original });
          }
          progress(2, 2);
          stored.set(original.descriptor.attachmentId, input.bytes.slice());
          return { original, filename: input.filename, size: input.bytes.length };
        },
        async resume(original, input) {
          actions.push(`attach:resume:${original.transferId}`);
          return { original, filename: input.filename, size: input.size };
        },
        async discard(original) {
          actions.push(`attach:discard:${original.descriptor.filename}`);
        },
        async open(message, descriptor) {
          // As the page's own service: nothing is read before the discussion is verified.
          if (current.discussionPending) throw new Error('Unavailable');
          actions.push(
            `attach:open:${descriptor.filename}:${message.kind === 'message' ? message.revision : 'document'}`,
          );
          if (descriptor.filename.includes('slow')) await new Promise<void>((r) => (openGate = r));
          const bytes = stored.get(descriptor.attachmentId);
          for (const reason of ['denied', 'not-found', 'changed'] as const)
            if (descriptor.filename.startsWith(reason)) throw new AttachmentReadError(reason);
          if (!bytes || descriptor.filename.includes('missing')) throw new Error('Unavailable');
          return bytes.slice();
        },
      }
    : undefined;
  let staleFile = true;
  let lostSave = true;
  const files: DocumentFiles | undefined = attachments && {
    attachments,
    get epoch() {
      return pageEpoch;
    },
    target: () => ({ kind: 'document', source: current.source }),
    async add(list) {
      const names = list.map((s: StoredAttachment) => s.filename);
      if (names.some((name: string) => name.includes('stale')) && staleFile) {
        staleFile = false;
        throw new AttachmentStaleError(
          list.map((s: StoredAttachment) => s.original.descriptor.attachmentId),
        );
      }
      if (names.some((name: string) => name.includes('unsaved')) && lostSave) {
        lostSave = false;
        throw new Error('Save failed');
      }
      actions.push(`files:add:${names.join(',')}`);
      current = {
        ...current,
        attachments: [
          ...(current.attachments ?? []),
          ...list.map((s: StoredAttachment) => s.original.descriptor),
        ],
      };
      emit();
    },
    async remove(ids) {
      actions.push(`files:remove:${ids.length}`);
      current = {
        ...current,
        attachments: (current.attachments ?? []).filter((d) => !ids.includes(d.attachmentId)),
      };
      emit();
    },
  };
  if (options.pageImage && attachments) {
    const descriptor = {
      attachmentId: id(701),
      epoch: pageEpoch,
      filename: 'full.png',
      mediaType: 'image/png',
      plaintextBytes: '68',
      source: { kind: 'document', sourceDigest: '0'.repeat(64) },
    } as unknown as NonNullable<PageView['attachments']>[number];
    stored.set(
      descriptor.attachmentId,
      Uint8Array.from(
        atob(
          'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg==',
        ),
        (character) => character.charCodeAt(0),
      ),
    );
    current = {
      ...current,
      source: `${current.source}<img id="full" src="colab-attachment:${descriptor.attachmentId}" alt="Full" width="240" height="120">`,
      attachments: [descriptor],
    };
  }
  // A replacement owner of the same page's files: it records its own uploads and targets, then
  // delegates, so a test tells which owner an upload went through.
  const replacementFiles: DocumentFiles | undefined = files && {
    attachments: {
      ...files.attachments,
      async upload(input, target, progress) {
        actions.push(`files-b:upload:${input.filename}`);
        return files.attachments.upload(input, target, progress);
      },
    },
    get epoch() {
      return files.epoch;
    },
    target() {
      actions.push('files-b:target');
      return files.target();
    },
    add: (list) => files.add(list),
    remove: (ids) => files.remove(ids),
  };
  let answerPublications = 0;
  function publishAnswer<T>(body: string, commit: () => T): T | Promise<T> {
    if (body.startsWith('Answer to “') && ++answerPublications === options.failAnswerAt) {
      if (options.recordBeforeFail) commit();
      throw new Error('Fixture answer publication was not confirmed');
    }
    if (options.loseAnswerReceipts && body.startsWith('Answer to “')) {
      commit();
      return new Promise<T>(() => {});
    }
    return commit();
  }
  function addTurn(
    body: string,
    thread: ThreadView,
    attach?: MessageAttachments,
    questionId?: string,
  ) {
    if (attach?.stored.some((s: StoredAttachment) => s.filename.includes('stale')) && staleOnce) {
      staleOnce = false;
      throw new AttachmentStaleError(
        attach.stored.map((s: StoredAttachment) => s.original.descriptor.attachmentId),
      );
    }
    if (options.attachments) actions.push(`message:${body}:${attach?.stored.length ?? 0}`);
    const messageId = attach?.messageId ?? crypto.randomUUID();
    const {
      kind: _kind,
      threadId: _id,
      createdAt: _createdAt,
      anchor: _anchor,
      resolved: _resolved,
      comments: _comments,
      ref: _ref,
      status: _status,
      notifications: _notifications,
      ...scope
    } = thread;
    const comment: ThreadView['comments'][number] = {
      ...scope,
      kind: 'comment',
      deviceAuthor: true,
      sequence: String(thread.comments.length + 1),
      thread: thread.ref,
      body,
      messageId,
      ...(questionId === undefined ? {} : { questionId }),
      ...(attach?.stored.length
        ? { attachments: attach.stored.map((s: StoredAttachment) => s.original.descriptor) }
        : {}),
      ref: { writer: id(4), id: messageId },
    };
    current = {
      ...current,
      threads: [
        ...current.threads!.filter((value) => value.threadId !== thread.threadId),
        { ...thread, comments: [...thread.comments, comment] },
      ],
    };
    if (!options.holdQuestionView) emit();
    return {
      thread: thread.ref,
      threadRevision: thread.revision,
      message: { writer: id(4), id: messageId },
      messageRevision: '1',
    };
  }
  function createThread(
    body: string,
    anchor: ThreadAnchor | null,
    threadId: string,
    attach?: MessageAttachments,
    questionId?: string,
  ) {
    const thread: ThreadView = {
      version: 1,
      kind: 'thread',
      spaceId: selection().space,
      pageId: id(1),
      epoch: '1',
      senderDevice: id(4),
      deviceName: 'You',
      threadId,
      revision: '1',
      createdAt: String(Date.now()),
      at: String(Date.now()),
      anchor,
      resolved: false,
      deleted: false,
      ref: { writer: id(4), id: threadId },
      comments: [],
    };
    return addTurn(body, thread, attach, questionId);
  }
  const discussion: ThreadBinding = {
    attachments,
    async setStatus(ref, _previous, resolved, recipients) {
      if (holdNextStatus) {
        holdNextStatus = false;
        let settle!: () => void;
        const settled = new Promise<void>((resolve) => (settle = resolve));
        const fail = await new Promise<boolean>((release) => {
          heldStatus = { release, settled };
        });
        // The caller's own continuation runs before the page renders its outcome.
        queueMicrotask(settle);
        if (fail) throw new Error('Fixture status publication was not confirmed');
      }
      if (failNextStatus) {
        failNextStatus = false;
        throw new Error('Fixture status publication was not confirmed');
      }
      actions.push(`status:${resolved ? 'resolve' : 'reopen'}`);
      return {
        changed: true,
        status: setResolved(
          find(ref),
          resolved,
          'person',
          structuredClone([...((await recipients) ?? [])]),
        ),
      };
    },
    setStatuses(requests) {
      actions.push(`statuses:${requests.length}`);
      return statusBatch((ref, previous, resolved, recipients) =>
        discussion.setStatus(ref, previous, resolved, recipients),
      )(requests);
    },
    async notificationFailed() {
      throw new Error('Not used');
    },
    deviceId: id(4),
    scope: { spaceId: selection().space, pageId: id(1), epoch: '1' },
    async acknowledgeNeedsYou(items) {
      if (!items.length) return;
      if (attentionFailure) {
        attentionFailure = false;
        throw new Error('Acknowledgement refused');
      }
      const actionId = crypto.randomUUID();
      const own = structuredClone(current.own ?? {});
      const writer = (own[id(4)] ??= { threads: {}, messages: {}, intents: {}, replies: {} });
      writer.messages[`${actionId}:needs-you-handled`] = {
        version: 1,
        kind: 'needs-you-handled',
        spaceId: selection().space,
        pageId: id(1),
        epoch: '1',
        senderDevice: id(4),
        actionId,
        at: String(Date.now()),
        items: structuredClone(items) as unknown as JsonValue,
      };
      current = { ...current, own };
      if (options.persistAttention)
        sessionStorage.setItem('test:attention-own', JSON.stringify(own));
      emit();
    },
    async createChat(body, attach) {
      await replyGate.held;
      if (replyGate.fail) {
        replyGate.fail = false;
        throw new Error('Chat message refused');
      }
      // The record outlives a reload where the drafts do.
      if (options.drafts === 'sealed') localStorage.setItem('test:chat-recorded', body);
      return createThread(body, null, id(4), attach);
    },
    async reply(ref, body, _expected, attach, questionId) {
      await replyGate.held;
      if (replyGate.fail) {
        replyGate.fail = false;
        throw new Error('Reply refused');
      }
      return publishAnswer(body, () =>
        addTurn(
          body,
          current.threads!.find((thread) => thread.ref.id === ref.id)!,
          attach,
          questionId,
        ),
      );
    },
    async create(body, anchor, attach, questionId) {
      await replyGate.held;
      if (replyGate.fail) {
        replyGate.fail = false;
        throw new Error('Comment refused');
      }
      return publishAnswer(body, () =>
        createThread(body, anchor, crypto.randomUUID(), attach, questionId),
      );
    },
    async edit() {
      throw new Error('Not used');
    },
    async updateThread(ref, revision, change) {
      const thread = current.threads!.find((value) => value.ref.id === ref.id)!;
      if (thread.revision !== revision) throw new Error('Stale fixture revision');
      actions.push(`thread:${JSON.stringify(change)}`);
      current = {
        ...current,
        threads: [{ ...thread, ...change, revision: String(Number(revision) + 1) }],
      };
      emit();
    },
  };
  seenOpens = 0;
  ownerDevice = true;
  seen = new ThreadStatusSeen({ spaceId: selection().space, pageId: id(1), epoch: '1' }, id(4), {
    getItem: () => null,
    setItem: () => {},
  });
  const find = (ref: { writer: string; id: string }) =>
    current.threads!.find((value) => value.ref.writer === ref.writer && value.ref.id === ref.id)!;
  function statusView(
    thread: ThreadView,
    previous: ThreadStatusView | undefined,
    resolved: boolean,
    actor: 'person' | 'agent',
    recipients: ThreadStatusView['recipients'] = [],
  ): ThreadStatusView {
    const actionId = crypto.randomUUID();
    return {
      version: 1,
      kind: 'thread-status',
      spaceId: thread.spaceId,
      pageId: thread.pageId,
      epoch: thread.epoch,
      senderDevice: id(4),
      deviceName: 'You',
      revision: '1',
      deleted: false,
      at: String(Date.now()),
      actionId,
      thread: thread.ref,
      previous: previous?.ref ?? null,
      resolved,
      actor,
      agentName: actor === 'agent' ? 'Atlas' : null,
      recipients,
      ref: { writer: id(4), id: actionId },
      depth: (previous?.depth ?? 0) + 1,
    };
  }
  function setResolved(
    thread: ThreadView,
    resolved: boolean,
    actor: 'person' | 'agent',
    recipients: ThreadStatusView['recipients'] = [],
  ) {
    const status = statusView(thread, thread.status, resolved, actor, recipients);
    current = {
      ...current,
      threads: current.threads!.map((value) =>
        value === thread ? { ...value, resolved, status } : value,
      ),
    };
    emit();
    return status;
  }
  hooks = {
    seed(body = 'Opening note') {
      return discussion.create(body, {
        exact: 'Exact selected text',
        prefix: '',
        suffix: '',
      });
    },
    agentResolves() {
      setResolved(
        current.threads!.find((value) => value.anchor)!,
        true,
        'agent',
      );
    },
  };
  presentationAsk = ask;
  presentationClient = options.commentOnly ? undefined : ask;
  const statusNotice = options.holdStatusNotice
    ? new Promise<void>((resolve) => {
        releaseStatusNotice = resolve;
      })
    : undefined;
  const binding: PageBinding = {
    ...(options.editOutlineText && {
      async blocks(ops: readonly BlockOp[]) {
        for (const op of ops) {
          if (op.op !== 'text' || !('set' in op)) throw new Error('Expected paragraph text');
          editBlock({ id: op.id, text: op.set });
        }
        return { seq: current.seq ?? 1, droppedHunks: [] };
      },
    }),
    ...(options.selectOutlineBlocks && {
      async blocks() {
        throw new Error('Unexpected block write in the outline selection fixture');
      },
    }),
    get ask() {
      return presentationClient;
    },
    discussion,
    files,
    status: new ThreadStatusCoordinator({
      binding: discussion,
      asks: () => current.asks ?? [],
      destinations: async () => (options.statusAgents ? await ask.destinations() : []),
      notify: async (_status, recipient) => {
        if (options.statusAgents) actions.push(`notify:${recipient.agentName}`);
        await statusNotice;
        return { adopted: true };
      },
    }),
    markThreadStatusSeen(ref) {
      seenOpens++;
      seen!.opened(find(ref));
      emit();
    },
    subscribe(next, failed) {
      publish = next;
      fail = failed;
      next(shown());
      emit();
      return () => {
        if (publish === next) publish = undefined;
        if (fail === failed) fail = undefined;
      };
    },
    async edit(source, base) {
      sourceSaves++;
      await editGate.held;
      if (options.dismissQuestions) {
        if (base !== current.source) throw new Error('Stale fixture source');
        current = { ...current, source };
        emit();
      }
      return { merged: false };
    },
    ...(options.ticketReferences === 'owner'
      ? {
          async blocks() {
            actions.push('ticket fixture block write');
            return { seq: current.seq ?? 1, droppedHunks: [] };
          },
        }
      : {}),
    canMetadata: () => !!options.dismissQuestions || options.ticketReferences === 'owner',
    async metadataRevision() {
      return 'fixture-revision';
    },
    async metadata(action, body) {
      if (failQuestionAction === action) {
        failQuestionAction = undefined;
        throw new Error('Fixture metadata refused');
      }
      if (action !== 'question.handle' && action !== 'question.reopen')
        throw new Error('Unexpected action');
      actions.push(action);
      current = {
        ...current,
        questions: current.questions?.map((entry) =>
          entry.id === body.id
            ? { ...entry, state: action === 'question.handle' ? 'handled' : 'open' }
            : entry,
        ),
      };
      emit();
    },
    async export() {
      if (!options.exportAttachments) throw new Error('Not used');
      const utf8 = (value: string) => new TextEncoder().encode(value);
      const file = `attachments/${id(40)}`;
      const info = (name: string, bytes: Uint8Array) => ({
        name,
        sizeBytes: bytes.length,
        sha256: '0'.repeat(64),
      });
      const [html, json, markdown, note, manifest] = [
        utf8('<p>page</p>'),
        utf8('{}'),
        utf8('# Conversations'),
        utf8('exported note'),
        utf8('{}'),
      ];
      return new ExportBundle(
        new Map([
          ['page.html', html],
          ['conversations.json', json],
          ['conversations.md', markdown],
          [file, note],
          ['manifest.json', manifest],
        ]),
        [
          info('page.html', html),
          info('conversations.json', json),
          info('conversations.md', markdown),
          info(file, note),
          info('manifest.json', manifest),
        ],
        [
          {
            attachmentId: id(40),
            filename: options.exportAttachmentName ?? 'note.txt',
            plaintextBytes: 13,
            state: 'included',
            file,
          },
          { attachmentId: id(41), filename: 'gone.bin', plaintextBytes: 7, state: 'missing' },
          {
            attachmentId: id(42),
            filename: 'revoked.bin',
            plaintextBytes: 9,
            state: 'unavailable',
            reason: 'denied',
          },
          {
            attachmentId: id(43),
            filename: 'huge.bin',
            plaintextBytes: 13,
            state: 'unavailable',
            reason: 'too-large',
          },
        ],
      );
    },
    close() {},
  };
  if (options.restoreQuestionPage) restoreQuestionPage();
  if (options.history) {
    conversation({ surface: options.history, state: 'waiting' });
    scrollHistory();
  }
  root = createRoot(host);
  const draftRead = options.holdDraftRead
    ? new Promise<void>((resolve) => {
        releaseDraftRead = resolve;
      })
    : undefined;
  const secondPage = '<p id="review-b-page">Second page</p>';
  const replacedBinding = Object.defineProperties({} as PageBinding, {
    ...Object.getOwnPropertyDescriptors(binding),
    files: { value: replacementFiles },
  });
  // A page whose key changed reopens with a binding of its own, and so a file service of its own.
  const rekeyedBinding = () =>
    Object.defineProperties({} as PageBinding, {
      ...Object.getOwnPropertyDescriptors(binding),
      ask: { value: binding.ask && { ...binding.ask } },
      files: {
        value:
          files &&
          Object.defineProperties({} as DocumentFiles, {
            ...Object.getOwnPropertyDescriptors(files),
            attachments: { value: { ...attachments! } },
          }),
      },
    });
  const remoteGeneration = {};
  const projectState = options.projects && {
    names: new Set(options.projects.names),
    current: [...options.projects.current],
    pinned: false,
    pinFail: options.projects.pinFail,
  };
  const projectPort = projectState
    ? ({
        async setProjects(changes: readonly ProjectChange[]) {
          if (options.projects?.fail) throw new ManagementError('UNKNOWN');
          for (const change of changes) {
            projectRequests.push(change);
            projectState.current = [...change.projects];
            for (const name of change.projects) projectState.names.add(name);
          }
        },
        async manageProject() {},
        async setPinned(pageId: string, pinned: boolean) {
          pinRequests.push({ pageId, pinned });
          if (projectState.pinFail) {
            const code = projectState.pinFail;
            projectState.pinFail = undefined;
            throw new ManagementError(code);
          }
          projectState.pinned = pinned;
        },
      } as unknown as ManagementPort)
    : undefined;
  const projectPages = () => [
    {
      id: id(1),
      title: 'Live shared page',
      sharing: 'private' as const,
      projects: [...projectState!.current],
      ...(projectState!.pinned ? { pinned: true } : {}),
    },
  ];
  const listedPages = options.listedPages?.map(({ id, title, icon }) => ({
    id,
    title,
    sharing: 'private' as const,
    ...(icon ? { summary: { comments: 0, waiting: false, needsYou: 0, icon } } : {}),
  }));
  terminalSendState.offered = options.terminalSends ?? false;
  terminalSendState.reads = 0;
  terminalSendState.answers = [];
  terminalSendState.sends = [];
  const transport: PageTransport = {
    ...(options.terminalSends !== undefined ? { orderAgents: terminalSendRemote } : {}),
    management: options.management ?? projectPort,
    drafts:
      options.drafts === 'sealed'
        ? new LocalDraftStore('fixture', 'device')
        : options.drafts
          ? sessionDrafts(options.drafts, draftRead)
          : undefined,
    async spaceHome(signal) {
      spaceHomeReads++;
      if (options.projects?.slowRead && spaceHomeReads === 1) {
        spaceHomeRunning++;
        try {
          await new Promise<void>((resolve, reject) => {
            releaseSpaceHome = resolve;
            signal?.addEventListener('abort', () => reject(signal.reason), { once: true });
          });
        } catch (error) {
          spaceHomeAborted++;
          throw error;
        } finally {
          spaceHomeRunning--;
        }
      }
      return {
        title: 'Fixture space',
        ...(projectState ? { projects: [...projectState.names] } : {}),
        pages: options.ticketReferences
          ? [{ id: id(2), title: 'Release checklist', sharing: 'private', workNumber: 'W-182' }]
          : projectState
            ? projectPages()
            : (listedPages ?? []),
      };
    },
    async page(pageId) {
      pageLoads++;
      // The same review source on a different page, with its own discussion binding.
      if (pageId === 'review-b' || pageId === id(3))
        return {
          id: id(3),
          sharing: 'private',
          ...current,
          source: `${current.source}${secondPage}`,
          binding: {
            ...binding,
            discussion: { ...discussion },
            subscribe: (next, failed) =>
              binding.subscribe(
                (view) => next({ ...view, source: `${view.source}${secondPage}` }),
                failed,
              ),
          },
        };
      if (options.ticketReferences && pageId === id(2)) {
        const target = { id: id(2), title: 'Release checklist', sharing: 'private' as const };
        if (options.ticketHtml)
          return {
            ...target,
            source:
              '<style>body{margin:16px}article{border-left:4px solid #478567;padding-left:12px}</style><article><h2>Overview</h2><p>Verify the rollout.</p></article>',
          };
        // The target has its own document image. Reading through the opener cannot resolve it.
        const canvas = document.createElement('canvas');
        canvas.width = 600;
        canvas.height = 128;
        const ctx = canvas.getContext('2d')!;
        ctx.fillStyle = '#e6f3ed';
        ctx.fillRect(0, 0, 600, 128);
        ctx.fillStyle = '#23674d';
        ctx.font = 'bold 22px system-ui';
        ctx.fillText('Rollout by region', 24, 38);
        [36, 48, 35, 44, 56, 60, 48, 54, 65, 64, 63, 66].forEach((h, i) =>
          ctx.fillRect(24 + 46 * i, 112 - h, 34, h),
        );
        const png = Uint8Array.from(atob(canvas.toDataURL().split(',')[1]!), (c) =>
          c.charCodeAt(0),
        );
        const descriptor = {
          attachmentId: id(702),
          epoch: pageEpoch,
          filename: 'rollout.png',
          mediaType: 'image/png',
          plaintextBytes: String(png.length),
          source: { kind: 'document', sourceDigest: '0'.repeat(64) },
        } as unknown as NonNullable<PageView['attachments']>[number];
        const view: PageView = {
          title: target.title,
          source: '',
          pageType: 'blocks',
          attachments: [descriptor],
          attachmentsReady: true,
          blocks: {
            [id(501)]: {
              type: 'heading',
              parent: 'root',
              pos: 'G',
              props: { level: 2, topic: true, code: 'T-0000' },
              text: { s: 'Overview', marks: [] },
            },
            [id(502)]: {
              type: 'paragraph',
              parent: 'root',
              pos: 'V',
              props: {},
              text: { s: 'Verify the rollout.', marks: [] },
            },
            [id(503)]: {
              type: 'todo',
              parent: 'root',
              pos: 'W',
              props: { checked: true },
              text: { s: 'Check all regions', marks: [] },
            },
            [id(504)]: {
              type: 'mockup',
              parent: 'root',
              pos: 'X',
              props: {
                system: 'tmt-gui',
                markup:
                  '<div style="padding:16px;display:flex;align-items:center;justify-content:space-between"><strong>Deployment</strong><tmt-ui-badge variant="secondary">Ready</tmt-ui-badge></div>',
              },
            },
            [id(505)]: {
              type: 'image',
              parent: 'root',
              pos: 'Y',
              props: {
                layout: 'grid',
                images: [{ src: 'colab-attachment:' + id(702), alt: 'Rollout by region' }],
              },
            },
          },
        };
        return {
          ...target,
          ...view,
          binding: {
            ...binding,
            files: files && {
              ...files,
              attachments: {
                ...files.attachments,
                async open(target, entry) {
                  if (target.kind !== 'document' || entry.attachmentId !== descriptor.attachmentId)
                    throw new Error('Wrong document image');
                  return png.slice();
                },
              },
            },
            subscribe(next) {
              next(view);
              return () => {};
            },
            close() {
              actions.push('close ticket');
            },
          },
        };
      }
      if (pageId === 'notes' || pageId === id(2))
        return {
          id: id(2),
          sharing: 'private',
          title: 'Another fixture page',
          source: '<p id="other-page">Another fixture page</p>',
          own: {},
          // The split draft store needs a composer on the second page too.
          ...(options.drafts === 'split' ? { binding } : {}),
        };
      return {
        id: id(1),
        sharing: options.shared ? 'link' : 'private',
        ...shown(),
        ...(options.ticketReferences === 'owner' ? { ticketRepository: 'tmt-ninja/tmt' } : {}),
        binding: replacedFiles ? replacedBinding : rekeyed ? rekeyedBinding() : binding,
      };
    },
    ...(options.remoteOffline
      ? {
          remotePresence: new RemotePresence(
            () => ({
              generation: remoteGeneration,
              devices: async () => {
                throw new Error('Refused');
              },
            }),
            new URL('/settings', location.href).href,
            () => Date.now(),
          ),
        }
      : {}),
  };
  // Arriving from the list: the space home has loaded, which the page's chips read.
  if (projectState && !options.projects?.deepLink)
    rememberPages(transport, undefined, projectPages());
  if (listedPages) rememberPages(transport, undefined, listedPages);
  appRouter = createAppRouter(transport, ticketSpace);
  let app = <RouterProvider router={appRouter} />;
  if (options.restoreResolvedThread) {
    await hooks.seed();
    hooks.agentResolves();
    const thread = current.threads!.find((entry) => entry.anchor)!;
    app = <FixtureThreadFragment threadId={thread.threadId}>{app}</FixtureThreadFragment>;
  }
  root.render(options.strict ? <StrictMode>{app}</StrictMode> : app);
}
/** Remote's terminal sends as this fixture's owner (#7184): what it lists, what was asked. */
const terminalSendState: {
  offered: boolean;
  reads: number;
  answers: [string, boolean][];
  sends: TerminalSend[];
  gate?: Promise<void>;
  release?: () => void;
  refuse?: string;
} = { offered: false, reads: 0, answers: [], sends: [] };
const terminalSendRemote: NonNullable<PageTransport['orderAgents']> = {
  listAgents: async () => [],
  send: async () => {
    throw new Error('not in this fixture');
  },
  terminalSendsOffered: async () => terminalSendState.offered,
  terminalSends: async () => {
    if (!terminalSendState.offered) throw new Error('a non-owner session asked for terminal sends');
    terminalSendState.reads++;
    return structuredClone(terminalSendState.sends);
  },
  answerTerminalSend: async (sendId, allow) => {
    if (!terminalSendState.offered) throw new Error('a non-owner session answered');
    terminalSendState.answers.push([sendId, allow]);
    await terminalSendState.gate;
    if (terminalSendState.refuse) {
      const refusal = terminalSendState.refuse;
      terminalSendState.refuse = undefined;
      throw new Error(refusal);
    }
    const index = terminalSendState.sends.findIndex((send) => send.sendId === sendId);
    const settled: TerminalSend = {
      ...terminalSendState.sends[index]!,
      state: allow ? 'typed' : 'denied',
      answeredVia: 'Owner browser',
      settledAtMs: Date.now(),
    };
    terminalSendState.sends[index] = settled;
    return structuredClone(settled);
  },
};
/** A line `Atlas` (the conversation's agent) asks to type, expiring in `minutes`. */
export function seedTerminalSend(
  options: { line?: string; minutes?: number; sender?: string } = {},
) {
  const now = Date.now();
  const send: TerminalSend = {
    sendId: `req_${id(70 + terminalSendState.sends.length)}`,
    terminalId: `term_${'a'.repeat(32)}`,
    memberId: id(71),
    member: 'gui-4',
    terminal: 'Terminal 1',
    senderId: options.sender ?? id(6),
    sender: options.sender ? 'Other agent' : 'Atlas',
    line: options.line ?? 'cargo test -p tmt-ops header::spinner',
    createdAtMs: now,
    expiresAtMs: now + (options.minutes ?? 9) * 60_000,
    state: 'pending',
  };
  terminalSendState.sends.push(send);
  return send.sendId;
}
/** Another device answered: the next read shows the settled line. */
export function settleTerminalSendElsewhere(options: { sendId: string; allow: boolean }) {
  const index = terminalSendState.sends.findIndex((send) => send.sendId === options.sendId);
  terminalSendState.sends[index] = {
    ...terminalSendState.sends[index]!,
    state: options.allow ? 'typed' : 'denied',
    answeredVia: 'Phone',
    settledAtMs: Date.now(),
  };
}
export function holdTerminalAnswer() {
  terminalSendState.gate = new Promise((resolve) => (terminalSendState.release = resolve));
}
export function finishTerminalAnswer(options: { refuse?: string } = {}) {
  terminalSendState.refuse = options.refuse;
  terminalSendState.release?.();
  terminalSendState.gate = undefined;
}
export function terminalSendProof() {
  return { reads: terminalSendState.reads, answers: terminalSendState.answers };
}
/** The local device loses owner-member provenance (a non-owner member). */
export function nonOwnerDevice() {
  ownerDevice = false;
  emit();
}
/** An anchored thread, as if a person had just saved it. */
/** The page's epoch or admission head moved (a revoke or an epoch advance). */
export function advanceDisclosure() {
  scope = `${scope}+`;
  emit();
}
/** An admitted document update removed every file while a read was pending. */
export function removePageFiles() {
  current = { ...current, attachments: [] };
  emit();
}
/** The page's epoch advanced: files sealed under the old one wait to be re-sealed. */
export function rotateEpoch() {
  pageEpoch = String(Number(pageEpoch) + 1);
  emit();
}
/** The threads and asks are verified: what the fixture holds is now published with the document. */
export async function verifyDiscussion() {
  const { discussionPending: _pending, ...verified } = current;
  current = { ...verified, asks: records, threads: verified.threads ?? [] };
  emit();
  await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)));
}
/** Lets a read of a file whose name contains `slow` finish. */
export function releaseOpen() {
  openGate?.();
}
export function referenceFixtureThreads() {
  const base = current.threads![0];
  const chat = {
    ...structuredClone(base),
    threadId: base.ref.writer,
    anchor: null,
    ref: { writer: base.ref.writer, id: base.ref.writer },
    comments: [],
  };
  const deleted = {
    ...structuredClone(base),
    threadId: id(98),
    deleted: true,
    anchor: null,
    ref: { writer: base.ref.writer, id: id(98) },
    comments: [],
  };
  current = { ...current, threads: [base, chat, deleted] };
  emit();
  return { chat: chat.ref, deleted: deleted.ref };
}
export function seedThread(body?: string) {
  return hooks!.seed(body);
}
export async function seedManyThreads(count = 500) {
  // Fixed ordering, even when several fixture writes share the same millisecond.
  let createdAt =
    Math.max(Date.now(), ...(current.threads ?? []).map((thread) => Number(thread.createdAt))) + 1;
  for (let index = 0; index < count; index++) {
    await hooks!.seed(index === 0 ? '@Agent 1 Opening note' : `Background thread ${index}`);
    const last = current.threads!.at(-1)!;
    current = {
      ...current,
      threads: current.threads!.map((thread) =>
        thread === last ? { ...thread, createdAt: String(createdAt++) } : thread,
      ),
    };
  }
  emit();
}
/** The agent's winning resolution arrives from another stream. */
export function agentResolves() {
  hooks!.agentResolves();
}
/** How many times the parent's trusted open path acknowledged an agent resolution. */
export function seenProof() {
  return seenOpens;
}
export function blockCitationHref(blockId: string): string {
  if (!appRouter) throw new Error('Fixture page not mounted');
  const route = appRouter.buildLocation({
    to: '/pages/$pageId',
    params: { pageId: id(1) },
    search: { anchor: `block-${blockId}` },
  });
  return new URL(
    appRouter.history.createHref(route.publicHref),
    new URL(location.pathname, location.origin),
  ).href;
}
export function proof() {
  return { sends: dispatched.flatMap((remote) => remote.sends), actions };
}
/** How often composers read the agent directory since mount. */
export function directoryProof() {
  return { reads: directoryReads };
}
/** Leave the mounted page through its real router. */
export async function navigateTicket() {
  if (!appRouter) throw new Error('The fixture has no mounted router.');
  await appRouter.navigate({ to: '/pages/$pageId', params: { pageId: id(2) } });
}
export async function navigateHome() {
  if (!appRouter) throw new Error('The fixture has no mounted router.');
  await appRouter.navigate({ to: '/' });
}
/** What the page's own project picker wrote and how often it read the owner list. */
export function projectProof() {
  return {
    requests: structuredClone(projectRequests),
    pins: structuredClone(pinRequests),
    spaceHomeReads,
    spaceHomeRunning,
    spaceHomeAborted,
  };
}
/** Lets the waiting first owner-list read finish. */
export function releaseProjectRead() {
  releaseSpaceHome?.();
}
export function answerBatchProof() {
  return structuredClone(answerAttempts);
}
export function discussionProof() {
  return structuredClone(current.threads);
}

/** Notification scenarios supply already admitted view data, never a Send result. */
export function notificationSources(
  value: Pick<PageView, 'asks' | 'threads' | 'askUnavailable'> & { source?: string },
) {
  records = structuredClone([...(value.asks ?? [])]);
  current = { ...current, ...structuredClone(value), asks: records };
  emit();
}
/** A page of exactly this markup, in the layout `mount` chose. */
export function authored(source: string) {
  current = { ...current, threads: [], asks: [], source };
  emit();
}
/** A live, metadata-only change: the source stays and the page's layout (and reason) change. */
export function setLayout(next: { layout?: Projection['layout']; layoutReason?: string }) {
  const { layout: _layout, layoutReason: _reason, ...rest } = current;
  current = {
    ...rest,
    ...(next.layout ? { layout: next.layout } : {}),
    ...(next.layoutReason ? { layoutReason: next.layoutReason } : {}),
  };
  emit();
}
/** The page source the fixture currently publishes. */
export function currentSource() {
  return current.source;
}
export function removeStructuredBlock(block: string) {
  const blocks = { ...current.blocks };
  delete blocks[block];
  current = { ...current, blocks };
  emit();
}

export function changeStructuredBlock(block: string) {
  const previous = current.blocks?.[block];
  if (!previous) throw new Error('Missing block');
  current = {
    ...current,
    blocks: {
      ...current.blocks,
      [block]: { ...previous, text: { s: 'Edited block text', marks: [] } },
    },
  };
  emit();
}

/** Another writer turned the block into another type in place (#6742). */
export function retypeStructuredBlock(change: {
  block: string;
  type: string;
  props: Record<string, unknown>;
}) {
  const previous = current.blocks?.[change.block];
  if (!previous) throw new Error('Missing block');
  current = {
    ...current,
    blocks: {
      ...current.blocks,
      [change.block]: { ...previous, type: change.type, props: change.props },
    },
  };
  emit();
}

export function change(source: string) {
  current = { ...current, source, title: 'Changed live title' };
  emit();
}
/** The page's key changed: the same page reopens with a new binding whose discussion is not
 * verified yet. It shows the document and reads no file until `verifyDiscussion`. */
export function reopenUnverified() {
  rekeyed = true;
  current = { ...current, discussionPending: true };
  fail?.(new Error('STALE_EPOCH'));
}
/** The page reconnects: its new binding still reads its agents until `finishQuestionDirectory`. */
export function reconnectReadingAgents() {
  questionDirectory = new Promise<void>((resolve) => (releaseQuestionDirectory = resolve));
  rekeyed = true;
  fail?.(new Error('STALE_EPOCH'));
}
/** The same page reopens with a binding whose files have a replacement owner. */
export function replaceFilesOwner() {
  replacedFiles = true;
  fail?.(new Error('STALE_EPOCH'));
}
/** Holds or refuses the next reply or Chat write, as a slow or refused Remote append would. */
let replyGate: { held?: Promise<void>; release?(): void; fail?: boolean } = {};
export function holdReply() {
  replyGate.held = new Promise<void>((resolve) => (replyGate.release = resolve));
}
export function releaseReply() {
  replyGate.release?.();
  replyGate = { fail: replyGate.fail };
}
export function failNextReply() {
  replyGate.fail = true;
}
export function block() {
  fail?.(new Error('Page unavailable'));
}
export function pausePrepare() {
  preparing = new Promise<void>((resolve) => {
    prepareRelease = resolve;
  });
}
export function resumePrepare() {
  prepareRelease?.();
  preparing = undefined;
}
/** The admitted record of the ask this page just sent. */
export function syncSent() {
  syncRecords('accepted', sends.sends[0].operationId);
}
export function syncRecords(state: PageAsk['state'] = 'uncertain', operationId = id(21)) {
  records = [
    {
      operationId,
      ...(state === 'accepted' ? { requestId: `req_${id(901)}` } : {}),
      writer: id(4),
      agent: id(6),
      agentName: 'Agent 1',
      deviceName: 'You',
      issuedAt: Date.now(),
      machine: id(5),
      message: '<script>inert ask</script>',
      state,
      canTrack: true,
      ...(state === 'accepted' ? { reply: '<img src=x onerror=alert(1)>' } : {}),
    },
    {
      operationId: id(22),
      requestId: `req_${id(902)}`,
      writer: id(99),
      agent: id(7),
      agentName: 'Agent 2',
      deviceName: 'Alex’s browser',
      issuedAt: Date.now() - 5 * 60 * 1000,
      machine: id(5),
      message: 'Other member ask',
      state: 'accepted',
      canTrack: false,
      reply: '',
    },
  ];
  current = { ...current, asks: records };
  emit();
}

/** An unconfirmed Ask that is too old to be asked again (#9404). */
export function syncOldRecords() {
  syncRecords();
  records[0].issuedAt -= 8 * 24 * 60 * 60 * 1000;
  current = { ...current, asks: [...records] };
  emit();
}

export function syncRefusal(reason: string) {
  syncRecords('refused');
  records[0].reason = reason;
  current = { ...current, asks: records };
  emit();
}

export function refuseRead(code: ConstructorParameters<typeof ReadRefusedError>[0]) {
  readRefusal = code;
}

export function pending() {
  syncRecords('accepted');
  delete records[0].reply;
  publish?.({ ...current, asks: [...records] });
}

/** Admitted presentation double for shared Chat/annotation turns; no Remote effects. */
export function conversation(options: {
  surface: 'thread' | 'chat';
  state: PageAsk['state'] | 'waiting' | 'replied' | 'empty' | 'unavailable' | 'timeout';
  message?: string;
  agentName?: string;
  reply?: string;
}) {
  const at = String(
    Date.now() - (options.state === 'timeout' ? 2 * 60 * 60 * 1000 + 1 : 5 * 60 * 1000),
  );
  const thread: ThreadView = {
    version: 1,
    kind: 'thread',
    spaceId: selection().space,
    pageId: id(1),
    epoch: '1',
    senderDevice: id(4),
    deviceName: 'Asker browser',
    threadId: options.surface === 'chat' ? id(4) : id(41),
    revision: '1',
    at,
    createdAt: at,
    anchor:
      options.surface === 'chat' ? null : { exact: 'Exact selected text', prefix: '', suffix: '' },
    resolved: false,
    deleted: false,
    ref: { writer: id(4), id: options.surface === 'chat' ? id(4) : id(41) },
    comments: [],
  };
  thread.comments.push({
    version: 1,
    kind: 'comment',
    spaceId: thread.spaceId,
    pageId: thread.pageId,
    epoch: '1',
    senderDevice: id(4),
    deviceName: thread.deviceName,
    messageId: id(42),
    revision: '1',
    at,
    thread: thread.ref,
    body:
      options.message ??
      'Explain <img src=x onerror=alert(1)> in this selection.\nKeep the exact text.',
    deleted: false,
    ref: { writer: id(4), id: id(42) },
  });
  const replied = options.state === 'replied' || options.state === 'empty';
  records = [
    {
      thread: thread.threadId,
      messageIds: [id(42)],
      operationId: id(43),
      writer: id(4),
      agent: id(6),
      agentName: options.agentName ?? 'Atlas',
      deviceName: 'Asker browser',
      issuedAt: Number(at),
      machine: id(5),
      message: 'Frozen ask bytes',
      state: ['replied', 'empty', 'waiting', 'unavailable', 'timeout'].includes(options.state)
        ? 'accepted'
        : (options.state as PageAsk['state']),
      ...(options.state === 'unavailable' ? { resultUnavailable: true } : {}),
      canTrack: true,
      ...(replied
        ? {
            reply:
              options.state === 'empty'
                ? ''
                : (options.reply ??
                  'Keep <script>reply</script> as text.\nThis is Atlas’s answer.'),
          }
        : {}),
    },
  ];
  current = {
    ...current,
    threads: [thread],
    asks: records,
    agentActivity: undefined,
    messageStates: undefined,
  };
  emit();
}

/** Advance the first observed Chat operation as if the owner approved it or a reply arrived. */
export function advanceChatOperation(state: 'accepted' | 'replied') {
  const first = current.asks![0];
  records = current.asks!.map((record) =>
    record === first
      ? {
          ...record,
          state: 'accepted',
          ...(state === 'replied' ? { reply: 'Reply to the first message.' } : {}),
        }
      : record,
  );
  current = { ...current, asks: records };
  emit();
}

/** One message, a following turn, and independent signed operations for its recipients. */
export function deliveryGroup({
  count,
  phase,
}: {
  count: number;
  phase: 'sending' | 'sent' | 'delivered';
}) {
  const thread = current.threads![0];
  const first = thread.comments[0];
  const next = {
    ...first,
    messageId: id(91),
    ref: { ...first.ref, id: id(91) },
    body: 'Next message',
    at: String(Number(first.at) + 1),
  };
  const base = current.asks![0];
  records = Array.from({ length: count }, (_, index) => ({
    ...base,
    operationId: id(50 + index),
    agent: id(70 + index),
    agentName: 'Agent ' + (index + 1),
    state: phase === 'sending' ? ('dispatching' as const) : ('accepted' as const),
  }));
  current = {
    ...current,
    threads: [{ ...thread, comments: [first, next] }],
    asks: records,
    messageStates:
      phase === 'sending'
        ? undefined
        : Object.fromEntries(
            records.map((record) => [
              record.operationId,
              {
                state: phase,
                reason: { code: phase, text: phase },
                latestMs: null,
                remainingMs: null,
                canSendNow: false,
                receivedAt: performance.now(),
              },
            ]),
          ),
  };
  emit();
  return records.map((record) => 'recheck:' + record.operationId);
}

export function queuedChat(options: {
  replied: number;
  twoAgents?: boolean;
  trackMiddle?: boolean;
}) {
  conversation({ surface: 'chat', state: 'waiting' });
  const thread = current.threads![0];
  const first = current.asks![0];
  const comments = [1, 2, 3].map((turn) => {
    const message = thread.comments[0];
    const messageId = id(60 + turn);
    return {
      ...message,
      messageId,
      ref: { ...message.ref, id: messageId },
      at: String(Number(message.at) + turn),
      body: `Queued message ${turn}.`,
    };
  });
  records = comments.map((message, index) => ({
    ...first,
    operationId: id(70 + index),
    messageIds: [message.messageId],
    issuedAt: Number(message.at),
    agent: options.twoAgents && index === 2 ? id(9) : first.agent,
    message: message.body,
    canTrack: options.trackMiddle === true && index === 1,
    ...(index < options.replied ? { reply: `Reply to message ${index + 1}.` } : {}),
  }));
  current = { ...current, threads: [{ ...thread, comments }], asks: records };
  emit();
}

/** Page-owned cosmetic observation, published through the real router projection. */
export function conversationActivity(options: {
  kind: 'sent' | 'working' | 'queued' | 'finished' | 'unknown';
  active?: boolean;
  ageMs?: number;
  chipState?: 'working' | 'idle' | 'unknown' | 'ended';
}) {
  const record = current.asks![0];
  current = {
    ...current,
    agentActivity: {
      active: options.active ?? true,
      receivedAt: performance.now() - (options.ageMs ?? 0),
      intervalMs: 60_000,
      agents: options.chipState
        ? [
            {
              machine: record.machine,
              machineName: 'This machine',
              agent: record.agent,
              name: record.agentName,
              state: options.chipState,
            },
          ]
        : [],
      entries: [
        {
          operationId: record.operationId,
          machine: record.machine,
          agent: record.agent,
          kind: options.kind,
          elapsedMs: 185000,
        },
      ],
    },
  };
  emit();
}

/** Core's state of the first ask's message, published through the real router projection (#4317);
 * no `state` takes it away. `ageMs` is how long ago the page read it. */
export function conversationMessageState(options: {
  state?: MessageState;
  ageMs?: number;
  sendNow?: SendNowProgress;
}) {
  const record = current.asks![0];
  current = {
    ...current,
    messageStates: options.state && {
      [record.operationId]: {
        ...options.state,
        receivedAt: performance.now() - (options.ageMs ?? 0),
        ...(options.sendNow ? { sendNow: options.sendNow } : {}),
      },
    },
  };
  emit();
}

/** One anchored thread on paragraph `index` of `largePage`, with a single opening comment. */
function largeThread(index: number, comments = 1): ThreadView {
  // Fixed times, so a thread keeps its place in the page's numbering when a reply arrives.
  const at = String(1_760_000_000_000 + index * 1000);
  const threadId = id(1000 + index);
  const exact = `Paragraph ${index} has its own unique sentence`;
  const thread: ThreadView = {
    version: 1,
    kind: 'thread',
    spaceId: selection().space,
    pageId: id(1),
    epoch: '1',
    senderDevice: id(4),
    deviceName: 'Asker browser',
    threadId,
    revision: '1',
    at,
    createdAt: at,
    anchor: { exact, prefix: '', suffix: '' },
    resolved: false,
    deleted: false,
    ref: { writer: id(4), id: threadId },
    comments: [],
  };
  for (let n = 0; n < comments; n++) {
    const messageId = id(100_000 + index * 100 + n);
    thread.comments.push({
      version: 1,
      kind: 'comment',
      spaceId: thread.spaceId,
      pageId: thread.pageId,
      epoch: '1',
      senderDevice: id(4),
      deviceName: thread.deviceName,
      messageId,
      revision: '1',
      at,
      thread: thread.ref,
      body: n === 0 ? `Comment on paragraph ${index}.` : `Reply ${n} on paragraph ${index}.`,
      deleted: false,
      ref: { writer: id(4), id: messageId },
    });
  }
  return thread;
}
export function seedStructuredDiscussion(options?: { quote?: string; resolved?: boolean }) {
  current = {
    ...current,
    threads: [102, 106].map((block, index) => ({
      ...largeThread(index),
      anchor: {
        block: id(block),
        ...(index === 0 &&
          options?.quote && {
            quote: { exact: options.quote, prefix: '', suffix: '' },
          }),
      },
      resolved: options?.resolved ?? false,
    })),
  };
  emit();
}

/** A large page: `paragraphs` paragraphs of prose with a thread on each of the first `threads`. */
export function largePage(options: { paragraphs: number; threads: number }) {
  const source = Array.from(
    { length: options.paragraphs },
    (_, index) =>
      `<p id="para-${index}">Paragraph ${index} has its own unique sentence, followed by enough ordinary words to make every block a realistic line of prose for a page that has grown over many sessions.</p>`,
  ).join('\n');
  current = {
    ...current,
    source,
    threads: Array.from({ length: options.threads }, (_, index) => largeThread(index)),
    asks: [],
  };
  emit();
}
/** A question, a review and a reading at the top of a long page. */
export function longBlocks(options: { paragraphs: number }) {
  const lines = Array.from(
    { length: options.paragraphs },
    (_, index) =>
      `<p>Line ${index} has enough ordinary words to make a realistic line of prose for a page that has grown over many sessions.</p>`,
  ).join('');
  current = {
    ...current,
    source: `<h1>Long notes</h1><tmt-question data-id="${id(90)}" data-kind="single" data-agent="Agent 1"><p data-question>Which heading should we use?</p><span data-choice>Keep it</span><span data-choice>Change it</span></tmt-question><tmt-review data-id="${id(200)}" data-agent="Agent 1"><h2 data-title>Section 1</h2><p>Content of section 1.</p></tmt-review><tmt-read data-id="${id(240)}" data-agent="Agent 1" data-why="Read before approving the release"><h2 data-title>Decision 1</h2><p>Content of decision 1.</p></tmt-read>${lines}`,
    threads: [],
    asks: [],
  };
  emit();
}
/** An admitted reply on thread `index`, published as Live does: a fresh clone of the projection. */
export function largePageReply(index: number) {
  current = structuredClone({
    ...current,
    threads: current.threads!.map((thread, at) => (at === index ? largeThread(index, 2) : thread)),
  });
  emit();
}

/** Admitted reply/history publication double; it never prepares or dispatches an Ask. */
export function windowReply(count = 0) {
  const thread = current.threads!.find((value) => value.anchor)!;
  const opening = thread.comments.at(-1)!;
  const comments = [...thread.comments];
  for (let index = 0; index < count; index++) {
    const messageId = crypto.randomUUID();
    comments.push({
      ...opening,
      ref: { ...opening.ref, id: messageId },
      messageId,
      body: `History turn ${index + 1}.`,
      at: String(Date.now()),
    });
  }
  const record: PageAsk = {
    thread: thread.threadId,
    messageIds: [opening.messageId],
    operationId: dispatched[0]?.sends[0]?.operationId ?? id(43),
    writer: opening.ref.writer,
    agent: id(6),
    agentName: 'Agent 1',
    deviceName: 'You',
    issuedAt: Date.now(),
    machine: id(5),
    message: opening.body,
    state: 'accepted',
    canTrack: true,
    reply: 'Exact associated agent reply.',
  };
  current = {
    ...current,
    threads: current.threads!.map((value) => (value === thread ? { ...thread, comments } : value)),
    asks: [record],
  };
  emit();
}

/** A source-independent publication still clones thread/Ask records like Live. */
export function unrelatedWindowUpdate() {
  current = { ...structuredClone(current), title: 'Unrelated live title' };
  emit();
}

/** Update the admitted reply on the same operation/thread, without another send. */
export function updateWindowReply() {
  current = {
    ...structuredClone(current),
    asks: current.asks!.map((record) => ({ ...record, reply: 'Updated associated agent reply.' })),
  };
  emit();
}

/** Long admitted history for both conversation surfaces, with stable identities. The scale
 * measurements ask for a thousand turns, or for turns that each carry their own link (Resources). */
export function scrollHistory(turns = 40, links = false) {
  const body = (index: number) =>
    links
      ? `Notes ${index + 1}: https://example.com/doc/${index}`
      : `History turn ${index + 1}. Reading the shared page together.`;
  const thread = current.threads![0];
  const opening = thread.comments[0];
  const message = (index: number) =>
    index < 40 ? id(100 + index) : `50000000-0000-4000-8000-${String(index).padStart(12, '0')}`;
  current = {
    ...current,
    threads: [
      {
        ...thread,
        comments: Array.from({ length: turns }, (_, index) => ({
          ...opening,
          messageId: message(index),
          ref: { writer: id(7), id: message(index) },
          senderDevice: id(7),
          deviceName: 'Other browser',
          body: body(index),
        })),
      },
    ],
    asks: [],
  };
  emit();
}

/** Many anchored threads of one comment each, for the Comments measurements. */
export function scaleThreads(count: number) {
  const thread = current.threads!.find((entry) => entry.anchor) ?? current.threads![0];
  const opening = thread.comments[0];
  const threadId = (n: number) => `60000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
  const messageId = (n: number) => `70000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
  current = {
    ...current,
    threads: Array.from({ length: count }, (_, n) => {
      const ref = { writer: id(7), id: threadId(n) };
      return {
        ...thread,
        threadId: threadId(n),
        ref,
        senderDevice: id(7),
        deviceName: 'Other browser',
        anchor: { exact: 'Exact selected text', prefix: '', suffix: '' },
        comments: [
          {
            ...opening,
            messageId: messageId(n),
            ref: { writer: id(7), id: messageId(n) },
            thread: ref,
            senderDevice: id(7),
            deviceName: 'Other browser',
            body: `Comment ${n + 1} on the selected text.`,
          },
        ],
      };
    }),
    asks: [],
  };
  emit();
}

/** Keep one admitted turn to exercise a history that fits the fixed Chat window. */
export function shortHistory() {
  const thread = current.threads![0];
  current = { ...current, threads: [{ ...thread, comments: thread.comments.slice(-1) }] };
  emit();
}

/** Foreign comment or a newly admitted answer, at the end or after turn `after`; never dispatches
 * an Ask. */
export function scrollArrival(
  arrival: 'comment' | 'reply' | { kind: 'comment' | 'reply'; after: number } = 'comment',
) {
  const { kind, after } =
    typeof arrival === 'string' ? { kind: arrival, after: undefined } : arrival;
  const thread = current.threads![0];
  const place = after ?? thread.comments.length;
  const last = thread.comments[place - 1]!;
  if (kind === 'comment') {
    const messageId = crypto.randomUUID();
    current = {
      ...current,
      threads: [
        {
          ...thread,
          comments: [
            ...thread.comments.slice(0, place),
            {
              ...last,
              messageId,
              ref: { writer: id(7), id: messageId },
              body: 'A new turn from another browser.',
            },
            ...thread.comments.slice(place),
          ],
        },
      ],
    };
  } else {
    current = {
      ...current,
      asks: [
        ...current.asks!,
        {
          thread: thread.threadId,
          messageIds: [last.messageId],
          operationId: crypto.randomUUID(),
          writer: last.ref.writer,
          agent: id(6),
          agentName: 'Atlas',
          deviceName: last.deviceName,
          issuedAt: Date.now(),
          machine: id(5),
          message: last.body,
          state: 'accepted',
          canTrack: true,
          reply: 'A newly admitted answer.',
        },
      ],
    };
  }
  emit();
}

/** Commit the incoming turn before the browser dispatches a queued scroll (#7736). */
export function immediateArrival() {
  flushSync(() => scrollArrival());
}

/** Content growth is an edit, never a message identity arrival. */
export function resizeHistory() {
  const thread = current.threads![0];
  current = {
    ...current,
    threads: [
      {
        ...thread,
        comments: thread.comments.map((comment, index) =>
          index === thread.comments.length - 1
            ? {
                ...comment,
                body: `${comment.body}\n${'More detail in the same turn.\n'.repeat(60)}`,
              }
            : comment,
        ),
      },
    ],
  };
  emit();
}

/** The page owner's agent row in the directory reads (#7157): its agent-wide activity, or none. */
export function setOwnerActivity(state: 'working' | 'idle' | 'unknown' | 'ended' | null) {
  presentationAgents = [
    {
      ...destination(),
      agentName: 'Board agent',
      presence: 'active',
      ...(state ? { activity: { state, sinceMs: 0 } } : {}),
    },
  ];
}

/** Trusted admitted-observation seam. Publishing a new operation uses the production trigger;
 * no fixture control reaches the authored page frame or changes a retained turn key. */
export function driverObservation(options: {
  driver?: 'claude' | 'codex';
  mismatch?: 'machine' | 'agent';
  held?: boolean;
  failed?: boolean;
}) {
  presentationAgents = [
    {
      ...destination(),
      presence: 'active',
      ...(options.driver ? { runningDriver: options.driver } : {}),
      ...(options.mismatch === 'machine' ? { machine: id(99) } : {}),
      ...(options.mismatch === 'agent' ? { agent: id(99) } : {}),
    },
  ];
  rejectPresentation = !!options.failed;
  presentationGate = options.held
    ? new Promise<void>((resolve) => {
        releasePresentation = resolve;
      })
    : undefined;
  // Separate operation with no reply triggers observation without replacing the first exchange.
  const seed = records[0]!;
  const trigger = {
    ...seed,
    operationId: crypto.randomUUID(),
    reply: undefined,
    messageIds: undefined,
    thread: undefined,
  };
  current = { ...current, asks: [...records, trigger] };
  emit();
}
export function settleDriverObservation() {
  releasePresentation?.();
  presentationGate = undefined;
  releasePresentation = undefined;
}

/** Same-client restoration is a scope change, not a new operation or a new turn. */
export function driverClient(options: {
  enabled: boolean;
  held?: boolean;
  driver?: 'claude' | 'codex';
}) {
  if (!presentationAsk) throw new Error('Fixture page not mounted');
  presentationAgents = [
    { ...destination(), ...(options.driver ? { runningDriver: options.driver } : {}) },
  ];
  rejectPresentation = false;
  presentationGate = options.held
    ? new Promise<void>((resolve) => {
        releasePresentation = resolve;
      })
    : undefined;
  presentationClient = options.enabled ? presentationAsk : undefined;
  emit();
}

/** The author's page paint: a light or a dark page, or `bare` for a page that sets no background
 *  (the render frame's canvas stays white). */
function pagePaint(options: { darkPage?: boolean; bare?: boolean }) {
  if (options.bare) return '';
  return `background:${options.darkPage ? '#181818' : '#fff'};color:${options.darkPage ? '#eee' : '#222'}`;
}

/** Inert authored questions plus admitted thread projections; no publication proof. */
export function question(
  options: {
    kind?: 'single' | 'multiple' | 'short' | 'long';
    agent?: string;
    title?: string;
    choices?: Array<string | { label: string; description?: string }>;
    other?: boolean;
    placement?: 'inline' | 'duplicate' | 'nested';
    darkPage?: boolean;
    bare?: boolean;
  } = {},
) {
  const escape = (value: string) =>
    value.replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('"', '&quot;');
  const kind = options.kind ?? 'single';
  const choices =
    options.choices ?? (kind === 'single' || kind === 'multiple' ? ['Keep it', 'Change it'] : []);
  const markup = `<tmt-question data-id="${id(90)}" data-kind="${kind}" data-agent="${escape(options.agent ?? 'Agent 1')}" ${options.other ? 'data-other' : ''}><p data-question>${escape(options.title ?? 'Which heading should we use?')}</p>${choices
    .map((choice) => {
      const { label, description } = typeof choice === 'string' ? { label: choice } : choice;
      return `<span data-choice>${escape(label)}${description === undefined ? '' : `<span data-choice-description>${escape(description)}</span>`}</span>`;
    })
    .join('')}</tmt-question>`;
  current = {
    ...current,
    source: `<style>body{margin:24px;font:16px/1.5 sans-serif;${pagePaint(options)}}tmt-question{display:block}</style><h1>Project notes</h1><p>Before the question.</p>${options.placement === 'nested' ? `<tmt-question data-id="${id(91)}">${markup}</tmt-question>` : markup}${options.placement === 'duplicate' ? markup : ''}<p id="after-question">The page continues here.</p>`,
    threads: [],
  };
  emit();
}

/** Grouped authored markup uses the same parent parser and real quote/thread owners. */
export function questionGroup(
  options: {
    count?: number;
    layout?: 'centered' | 'nested';
    multiple?: boolean;
    darkPage?: boolean;
    bare?: boolean;
    longLabels?: boolean;
    lone?: boolean;
    agents?: string[];
    split?: boolean;
  } = {},
) {
  const count = options.count ?? 2;
  const questions = Array.from({ length: count }, (_, index) => {
    const kind = index === 0 ? 'single' : index === 1 ? 'short' : 'long';
    const label = options.longLabels
      ? `Question ${String(index + 1).padStart(2, '0')}: page review`
      : `Q${index + 1}`;
    return `<tmt-question data-id="${id(100 + index)}" data-kind="${kind}" data-agent="${options.agents?.[index] ?? 'Agent 1'}" data-label="${label}"><p data-question>${index === 0 ? 'Which heading should we use?' : index === 1 ? 'What should the introduction say?' : `What should section ${index + 1} explain?`}</p><p>Consider clarity and the intended reader.</p>${index === 0 ? '<span data-choice>Keep it</span><span data-choice>Change it</span>' : ''}</tmt-question>`;
  });
  const second = options.multiple
    ? `<tmt-questions data-id="${id(98)}"><p data-title>Second review</p>${questions.join('').replaceAll(id(100), id(110)).replaceAll(id(101), id(111)).replaceAll('Which heading should we use?', 'Which second heading should we use?').replaceAll('What should the introduction say?', 'What should the second introduction say?')}</tmt-questions>`
    : '';
  const block = options.split
    ? questions
        .map((question) =>
          question.replace('<tmt-question ', `<tmt-question data-group="${id(99)}" `),
        )
        .join('<p>A separate passage follows.</p>')
    : `<tmt-questions data-id="${id(99)}"><p data-title>Review the page</p>${questions.join('')}</tmt-questions>`;
  const main = `<h1>Project notes</h1><p id="container-prose">Before the question.</p>${block}${second}${options.lone ? `<tmt-question data-id="${id(120)}" data-kind="long"><p data-question>Any other feedback?</p></tmt-question>` : ''}<p id="after-question">The page continues here.</p>`;
  const content = main.replace(
    '<tmt-questions',
    '<div style="height:900px" aria-hidden="true"></div><tmt-questions',
  );
  const container =
    options.layout === 'nested'
      ? `<main style="max-width:1280px;margin:auto"><section id="author-container" style="max-width:620px;margin:auto">${content}</section></main><div style="height:1000px" aria-hidden="true"></div>`
      : options.layout === 'centered'
        ? `<main id="author-container" style="max-width:1280px;margin:auto">${content}</main><div style="height:1000px" aria-hidden="true"></div>`
        : main;
  current = {
    ...current,
    threads: [],
    asks: [],
    source: `<style>body{margin:24px;font:16px/1.5 sans-serif;${pagePaint(options)}}</style>${container}`,
  };
  emit();
}

/** A page whose answer block is the compact chip form, inline in running text. */
export function chipPage(options: { count?: 1 | 2; darkPage?: boolean; bare?: boolean } = {}) {
  const count = options.count ?? 2;
  const first = `<tmt-question data-id="${id(131)}" data-kind="single" data-agent="Agent 1"><p data-question>Which list version?</p><span data-choice>One column</span><span data-choice>Side categories</span></tmt-question>`;
  const second = `<tmt-question data-id="${id(132)}" data-kind="short" data-agent="Agent 1"><p data-question>Hide read pages?</p></tmt-question>`;
  const block =
    count === 1
      ? first.replace('data-kind="single"', 'data-kind="single" data-form="chip"')
      : `<tmt-questions data-id="${id(130)}" data-form="chip"><p data-title>Two list decisions</p>${first}${second}</tmt-questions>`;
  current = {
    ...current,
    threads: [],
    asks: [],
    source: `<style>body{margin:24px;font:16px/1.5 sans-serif;${pagePaint(options)}}</style><h1>Project notes</h1><div id="host-text">The list must filter and show each page's state. The two versions differ in where the categories live ${block} and the details follow in the next paragraph of this very long sentence so that it wraps on a narrow screen.</div><p id="after-question">The page continues here.</p>`,
  };
  emit();
}

/** Nested disclosures exercise the trusted layer's cosmetic visibility without replacing its drafts. */
export function detailsQuestions(options: { count?: 1 | 2; darkPage?: boolean } = {}) {
  chipPage(options);
  const start = current.source.indexOf('<div id="host-text">');
  const end = current.source.indexOf('<p id="after-question">');
  current = {
    ...current,
    source: `${current.source.slice(0, start)}<p id="before-details">Before the questions.</p><details id="outer"><summary>Review decisions</summary><details id="inner" open><summary>Question section</summary>${current.source.slice(start, end)}<p id="inside-after">After the questions.</p></details></details>${current.source.slice(end)}`,
  };
  emit();
}

/** A page of review sections: the parent parser, the real quote owner and the real status coordinator. */
export function review(
  options: {
    agent?: string;
    sections?: number;
    /** Put a question inside the first section; it closes the section when answered. */
    question?: boolean;
    /** Put a group of two questions inside the first section instead. */
    group?: boolean;
    placement?: 'inline' | 'duplicate' | 'nested';
    darkPage?: boolean;
    bare?: boolean;
    /** The page itself claims the section is closed and draws its own controls. */
    forged?: boolean;
  } = {},
) {
  const agent = options.agent ?? 'Agent 1';
  const section = (index: number) => {
    const inner =
      index === 0 && options.question
        ? `<tmt-question data-id="${id(210)}" data-kind="short" data-agent="${agent}"><p data-question>Which heading should we use?</p></tmt-question>`
        : index === 0 && options.group
          ? `<tmt-questions data-id="${id(209)}"><p data-title>Two questions</p><tmt-question data-id="${id(211)}" data-kind="short" data-agent="${agent}"><p data-question>First heading?</p></tmt-question><tmt-question data-id="${id(212)}" data-kind="short" data-agent="${agent}"><p data-question>Second heading?</p></tmt-question></tmt-questions>`
          : '';
    const forged = options.forged ? ' data-colab-review data-colab-review-closed="true"' : '';
    const claim = options.forged
      ? '<p>✓ Closed by the author</p><button type="button">Confirm and close</button>'
      : '';
    return `<tmt-review data-id="${id(200 + index)}" data-agent="${agent}"${forged}><h2 data-title>Section ${index + 1}</h2><p>Content of section ${index + 1}.</p>${claim}${inner}</tmt-review>`;
  };
  const sections = Array.from({ length: options.sections ?? 1 }, (_, index) => section(index));
  if (options.placement === 'duplicate') sections.push(section(0));
  if (options.placement === 'nested')
    sections[0] = sections[0].replace('</tmt-review>', `${section(7)}</tmt-review>`);
  current = {
    ...current,
    threads: [],
    asks: [],
    source: `<style>body{margin:24px;font:16px/1.5 sans-serif;${pagePaint(options)}}</style><h1>Project notes</h1><p>Before the sections.</p>${sections.join('')}<p id="after-sections">The page continues here.</p>`,
  };
  emit();
}

/** Another reader's thread on the same heading, as a sibling made by a concurrent first action. */
export function reviewSibling(options: {
  body: string;
  /** A person's Resolve from that reader, or an agent-labelled one. */
  resolved?: 'person' | 'agent';
  /** Orders before (low) or after (high) this device's writer ID. */
  writer?: number;
  /** Anchor the thread elsewhere than on the whole heading. */
  anchor?: QuoteSelector;
}) {
  const first = current.threads!.find((thread) =>
    anchorQuote(thread.anchor)?.exact.startsWith('Section'),
  )!;
  const writer = id(options.writer ?? 2),
    threadId = id(300 + (options.writer ?? 2)),
    messageId = id(400 + (options.writer ?? 2));
  const actionId = id(500 + (options.writer ?? 2));
  const sibling: ThreadView = {
    ...first,
    threadId,
    ref: { writer, id: threadId },
    ...(options.anchor ? { anchor: options.anchor } : {}),
    resolved: !!options.resolved,
    comments: [
      {
        ...first.comments[0],
        thread: { writer, id: threadId },
        messageId,
        ref: { writer, id: messageId },
        body: options.body,
        sequence: '1',
        deviceAuthor: true,
        deviceName: 'Other reader',
      },
    ],
    ...(options.resolved
      ? {
          status: {
            version: 1,
            kind: 'thread-status',
            spaceId: first.spaceId,
            pageId: first.pageId,
            epoch: first.epoch,
            senderDevice: writer,
            deviceName: 'Other reader',
            revision: '1',
            deleted: false,
            at: String(Date.now()),
            actionId,
            thread: { writer, id: threadId },
            previous: null,
            resolved: true,
            actor: options.resolved,
            agentName: options.resolved === 'agent' ? 'Atlas' : null,
            recipients: [],
            ref: { writer, id: actionId },
            depth: 1,
          },
        }
      : {}),
  };
  current = { ...current, threads: [...current.threads!, sibling] };
  emit();
}

/** A reload restores only a verified projection, never local tab state or control text. */
export function saveQuestionPage() {
  const { source, title, threads, asks, archived } = current;
  sessionStorage.setItem(
    'colab-fixture-question-page',
    JSON.stringify({ source, title, threads, asks, archived }),
  );
}
export function restoreQuestionPage() {
  current = { ...current, ...JSON.parse(sessionStorage.getItem('colab-fixture-question-page')!) };
  emit();
}
export function releaseQuestionView() {
  emit();
}

/** One controlled renderer-placement race after pointer coordinates have been chosen. */
export function shiftQuestionOnPointerDown() {
  const line = document.querySelector<HTMLButtonElement>('.question-line');
  const slot = line?.closest<HTMLElement>('[data-inline-question]');
  if (!line || !slot) throw new Error('No inline question for the placement fixture');
  line.addEventListener(
    'pointerdown',
    () => {
      slot.style.translate = `0 ${line.getBoundingClientRect().height + 32}px`;
    },
    { once: true },
  );
}

/** Admitted answer Ask state attached to the same normal annotation turn. */
export function questionAsk(state: PageAsk['state'] | 'replied') {
  const thread = current.threads!.find((thread) => !thread.deleted)!;
  const comment = thread.comments.at(-1)!;
  current = {
    ...current,
    asks: [
      {
        thread: thread.threadId,
        messageIds: [comment.messageId],
        operationId: sends.sends[0].operationId,
        writer: id(4),
        message: comment.body,
        agent: destination().agent,
        agentName: destination().agentName,
        deviceName: 'You',
        machine: destination().machine,
        issuedAt: Date.now(),
        canTrack: true,
        state: state === 'replied' ? 'accepted' : state,
        ...(state === 'refused' ? { requestId: null, reason: 'REMOTE_SCOPE_DENIED' } : {}),
        ...(state === 'replied' ? { reply: 'I read your answer in this thread.' } : {}),
      },
    ],
  };
  emit();
}

/** Admitted batch records for display/reload cases. The captured Ask uses the real validator. */
export function questionBatchAsk(state: PageAsk['state'] | 'replied') {
  current = {
    ...current,
    asks: answerAttempts.map(({ input, selection, operationId }) => ({
      thread: selection.thread,
      messageIds: selection.messageIds,
      operationId,
      writer: id(4),
      message: selection.comment,
      agent: input.destination.agent,
      agentName: input.destination.agentName,
      deviceName: 'You',
      machine: input.destination.machine,
      issuedAt: Date.now(),
      canTrack: true,
      state: state === 'replied' ? 'accepted' : state,
      // Match the accepted response supplied by this fixture's RemoteDouble.
      ...(state === 'accepted' || state === 'replied' ? { requestId: `req_${id(8)}` } : {}),
      ...(state === 'refused' ? { requestId: null, reason: 'REMOTE_SCOPE_DENIED' } : {}),
      ...(state === 'replied'
        ? { reply: `I read the answers: ${input.destination.agentName}.` }
        : {}),
    })),
  };
  emit();
}

/** Two verified reader streams can create sibling normal annotations concurrently. */
export function questionSibling(options: {
  body: string;
  sequence: string;
  device?: boolean;
  reverse?: boolean;
  index?: number;
  canonical?: boolean;
  empty?: boolean;
}) {
  const first = current.threads!.find((thread) => !thread.deleted && thread.comments.length)!;
  const threadId = id(92 + (options.index ?? 0) * 3),
    writer = options.canonical ? id(2) : id(93 + (options.index ?? 0) * 3),
    messageId = id(94 + (options.index ?? 0) * 3);
  // This fixture is a legacy unbound annotation, not a copy of the new answer binding.
  const { questionId: _binding, ...legacyComment } = first.comments[0];
  const sibling: ThreadView = {
    ...first,
    threadId,
    ref: { writer, id: threadId },
    comments: options.empty
      ? []
      : [
          {
            ...legacyComment,
            thread: { writer, id: threadId },
            messageId,
            ref: { writer, id: messageId },
            body: options.body,
            sequence: options.sequence,
            deviceAuthor: options.device !== false,
            deviceName: options.device === false ? 'Agent' : 'Other reader',
          },
        ],
  };
  const threads = [...current.threads!.filter((thread) => thread.ref.id !== threadId), sibling];
  current = { ...current, threads: options.reverse ? threads.reverse() : threads };
  emit();
}

/** A verified sync publication after an archive commit. */
export function archive() {
  current = { ...current, archived: true };
  emit();
}

/** A fresh connection publishes verified writable policy after a restore resync. */
export function restore() {
  current = { ...current, archived: false };
  emit();
}

/** Verified-projection presentation fixture for Chat identity and local-day headings. */
export function chatPolish(state: 'empty' | 'messages' | 'failed') {
  if (state === 'empty') {
    current = { ...current, threads: [], asks: [] };
    emit();
    return;
  }
  conversation({ surface: 'chat', state: state === 'failed' ? 'refused' : 'replied' });
  if (state === 'failed') {
    records[0].reason = 'REMOTE_SCOPE_DENIED';
    records[0].requestId = null;
  }
  const thread = current.threads![0];
  const own = thread.comments[0];
  const prior = new Date(Number(own.at));
  prior.setDate(prior.getDate() - 1);
  const messageId = id(45);
  const person = {
    ...own,
    at: String(prior.getTime()),
    messageId,
    senderDevice: id(46),
    deviceName: 'Pat',
    ref: { writer: id(46), id: messageId },
    body: 'Keep the conversation beside the selected page text.',
  };
  current = { ...current, threads: [{ ...thread, comments: [person, own] }] };
  emit();
}

/** Static admitted discussion projection for the annotation design matrix; no effect adapters. */
export function annotationLook() {
  conversation({
    surface: 'thread',
    state: 'replied',
    message: 'Could @Atlas check this at 390px? @Ben can review the copy.',
    reply: 'Checked the mobile layout. The message remains beside its source.',
  });
  const opening = current.threads![0];
  const quotes = [
    'Check the mobile layout before release.',
    'Make sure the Remote door restarts cleanly after the upgrade on every supported platform, including the slower CI runners.',
    'first range',
    'second range',
    'old decision text',
  ];
  current = {
    ...current,
    source: `<style>body{margin:40px;font:18px/1.65 sans-serif;max-width:650px;background:#fff;color:#343434}html[data-theme="dark"] body{background:#080808;color:#ddd}h2{font:13px monospace;letter-spacing:.12em;margin-top:30px}p{margin:14px 0}@media(max-width:640px){body{margin:24px}}</style><h2>01 / RELEASE CHECKLIST</h2><p id="selected"><strong>${quotes[0]}</strong></p><p>Keep the preview focused.</p><p id="wrapped">${quotes[1]}</p><p>Two notes next to each other: <span style="white-space:nowrap"><span>${quotes[2]}</span> <span>${quotes[3]}</span></span>.</p><p>${quotes[4]}</p>`,
    threads: quotes.map((exact, index) => {
      const threadId = index === 0 ? opening.threadId : id(51 + index);
      const ref = { writer: opening.ref.writer, id: threadId };
      return {
        ...opening,
        threadId,
        ref,
        createdAt: String(index + 1),
        anchor: { exact, prefix: '', suffix: '' },
        resolved: index === 4,
        comments: [
          {
            ...opening.comments[0],
            thread: ref,
            messageId: index === 0 ? opening.comments[0].messageId : id(61 + index),
            ref: index === 0 ? opening.comments[0].ref : { writer: ref.writer, id: id(61 + index) },
          },
        ],
      };
    }),
  };
  emit();
}
export function annotationLookDelete() {
  current = {
    ...current,
    threads: current.threads!.map((thread, index) =>
      index === 0 ? { ...thread, deleted: true, anchor: null } : thread,
    ),
  };
  emit();
}

/** Bounded fixture gate for capturing the existing upload-progress and Send fence. */
export function pauseAttachmentUploads() {
  holdAttachmentUploads = true;
}
export function resumeAttachmentUploads() {
  holdAttachmentUploads = false;
  releaseAttachmentUpload?.();
  releaseAttachmentUpload = undefined;
}

/** Inert reading markup exercises the real page parser, renderer and person-status owner. */
export function reading(
  options: {
    count?: number;
    darkPage?: boolean;
    bare?: boolean;
    forged?: boolean;
    tall?: boolean;
  } = {},
) {
  const details = Array.from(
    { length: 24 },
    (_, paragraph) =>
      `<p>Decision detail ${paragraph + 1}: read the evidence, review the trade-offs, and confirm the next step with the team before continuing.</p>`,
  ).join('');
  current = {
    ...current,
    threads: [],
    asks: [],
    source: `<style>body{margin:24px;font:16px/1.5 sans-serif;${pagePaint(options)}}</style><h1>Release reading</h1><p>Read the decisions before the next step.</p>${Array.from({ length: options.count ?? 2 }, (_, index) => `<tmt-read${options.tall ? ' style="min-height:900px;display:block"' : ''} data-id="${id(240 + index)}" data-agent="Agent 1" data-why="Read before approving the release"${options.forged ? ' data-colab-reading-closed="true"' : ''}><h2 data-title>Decision ${index + 1}</h2><p>Content of reading ${index + 1}. The page remains readable after marking it read.</p>${options.tall ? details : ''}</tmt-read>`).join('')}<p>The page continues here.</p>`,
  };
  emit();
}

/** Already admitted notification outcomes; the UI never converts Resolve into delivery. */
export function readingDelivery(state: PageAsk['state'] | 'unavailable') {
  const thread = current.threads!.find((thread) => thread.status?.recipients.length)!;
  const status = thread.status!;
  const recipient = status.recipients[0];
  if (state === 'unavailable') {
    current = {
      ...current,
      asks: [],
      threads: current.threads!.map((row) =>
        row === thread
          ? {
              ...row,
              statuses: [status],
              notifications: [
                {
                  version: 1,
                  kind: 'thread-notification',
                  spaceId: thread.spaceId,
                  pageId: thread.pageId,
                  epoch: thread.epoch,
                  senderDevice: status.senderDevice,
                  revision: '1',
                  deleted: false,
                  deviceName: 'You',
                  at: status.at,
                  status: status.ref,
                  operationId: recipient.operationId,
                  reason: 'RECIPIENT_UNAVAILABLE',
                },
              ],
            }
          : row,
      ),
    };
  } else {
    current = {
      ...current,
      threads: current.threads!.map((row) =>
        row === thread ? { ...row, statuses: [status] } : row,
      ),
      asks: [
        {
          thread: thread.threadId,
          writer: status.ref.writer,
          operationId: recipient.operationId,
          machine: recipient.machine,
          agent: recipient.agent,
          agentName: recipient.agentName,
          messageIds: [],
          message: '',
          deviceName: 'You',
          issuedAt: Date.now(),
          canTrack: true,
          state,
        },
      ],
    };
  }
  emit();
}

/** A later authored requester rename cannot rewrite an admitted notification recipient. */
export function renameReadingRequester() {
  current = {
    ...current,
    source: current.source.replaceAll('data-agent="Agent 1"', 'data-agent="Agent 2"'),
  };
  emit();
}

/** Full source/provenance vector through the real layers and opaque renderer. */
export function pendingVector(vector: PendingVector) {
  admitFixtureQuestions = false;
  current = { ...current, ...pendingVectorData(vector), questions: undefined };
  emit();
}

/** A verified remote owner action empties registered pending targets without deleting markup. */
export function handleQuestions() {
  current = {
    ...current,
    questions: current.questions?.map((entry) => ({ ...entry, state: 'handled' })),
  };
  emit();
}

/** An admitted owner metadata change; no source or existing question assignment is rewritten. */
export function changePageOwner(index: number) {
  const agent = registryAgents[index];
  if (!agent) throw new Error('Unknown fixture owner');
  current = {
    ...current,
    owner: { id: agent.agent, name: agent.agentName },
  };
  emit();
}

/** Admitted lock projection updates, independent of source and discussion changes. */
export function setEditLocks(editLocks: import('../src/edit-locks.js').EditLockRecord[]) {
  current = { ...current, editLocks: structuredClone(editLocks) };
  emit();
}

export function savedParagraph(id: string) {
  return current.blocks?.[id]?.text?.s;
}

/** An agent's committed change to one block's text. */
export function editBlock({ id: block, text }: { id: string; text: string }) {
  const blocks = current.blocks!;
  current = {
    ...current,
    blocks: { ...blocks, [block]: { ...blocks[block]!, text: { s: text, marks: [] } } },
  };
  emit();
}

/** The page's blocks after one committed batch: inserts, moves, changes and deletes arrive together. */
export function setBlocks(blocks: NonNullable<Projection['blocks']>) {
  current = { ...current, blocks: structuredClone(blocks) };
  emit();
}

/** Public directory snapshots for lock lifecycle cases; no authored frame can reach this seam. */
export function setEditLockHolders(input: {
  holders: Pick<AgentDestination, 'agent' | 'presence' | 'activity'>[];
  failed?: boolean;
}) {
  presentationAgents = input.holders.map((holder) => ({ ...destination(), ...holder }));
  rejectPresentation = !!input.failed;
}
export function editLockDirectoryReads() {
  return presentationReads;
}

/** One existing non-compact owner under nested disclosures, without changing its admitted state. */
export function detailsSlots(options: { kind: 'review' | 'reading'; darkPage?: boolean }) {
  if (options.kind === 'review') review({ sections: 1, darkPage: options.darkPage });
  else reading({ count: 1, darkPage: options.darkPage });
  const tag = options.kind === 'reading' ? 'read' : options.kind;
  const start = current.source.indexOf(`<tmt-${tag}`);
  const end = current.source.indexOf(`</tmt-${tag}>`, start) + `</tmt-${tag}>`.length;
  if (start < 0 || end <= start) throw new Error('The fixed slot fixture is missing its block.');
  current = {
    ...current,
    source: `${current.source.slice(0, start)}<details id="outer"><summary>Review decisions</summary><details id="inner" open><summary>Section details</summary>${current.source.slice(start, end)}</details></details>${current.source.slice(end)}`,
  };
  emit();
}
/** A live change to one block's props, as another browser's edit arrives (#6687). The page's
 * `workFacts` stay as they were: only the blocks say what changed. */
export function setStructuredProps(change: {
  block: number;
  props: Record<string, unknown>;
  text?: string;
}) {
  const blocks = { ...current.blocks };
  const key = id(change.block);
  // A null removes the prop.
  const props = Object.fromEntries(
    Object.entries({ ...blocks[key]!.props, ...change.props }).filter(
      ([, value]) => value !== null,
    ),
  );
  blocks[key] = {
    ...blocks[key]!,
    props,
    ...(change.text === undefined ? {} : { text: { s: change.text, marks: [] } }),
  };
  current = { ...current, blocks };
  emit();
}
