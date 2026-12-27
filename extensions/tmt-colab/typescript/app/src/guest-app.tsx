import {
  createContext,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
  type Ref,
} from 'react';
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router';
import {
  BrandMark,
  BrowserAction,
  BrowserDrawer,
  BrowserPanel,
  BusyMark,
} from '@tmt/browser-ui/react';
import { MessagesSquare } from 'lucide-react';
import { PageFactsProvider, type PageFacts } from './page-facts.js';
import type { PageAsk } from './ask-panel.js';
import type { BlockImageSource } from './block-images.js';
import { sharedBlockDraftStore } from './block-drafts.js';
import type { BlockEntry } from './blocks.js';
import { ReaderTheme } from './colab-header.js';
import { GuestComments, type GuestComment, type GuestDiscussion } from './guest-comments.js';
import { threadKey } from './comments-listing.js';
import { DraftSession, LocalDraftStore } from './draft-store.js';
import { NoticeCard } from './notice-card.js';
import { usePageAttachmentDownload } from './page-attachment-download.js';
import { usePageLinks } from './page-link-bar.js';
import {
  blockQuoteOf,
  markQuote,
  selectedWords,
  SelectionAnnotation,
} from './selection-annotation.js';
import { guestText } from './share-strings.js';
import { text } from './strings.js';
import { LiveStructuredPage } from './structured-page-live.js';
import { anchorQuote, isChatThread, threadNumbers, type ThreadView } from './thread-records.js';
import type { PageBinding } from './transport.js';
import { useMedia } from './use-media.js';
import { readerDesignSystem } from './design-system.js';
import { useMockupMount } from './use-page-renderer.js';
import './panel-layout.css';
import './guest-app.css';

/** The one page an address opens, as the service sends it. It holds what the blocks store
 * themselves: nothing here can name another page (#8980). */
export interface GuestPage {
  readonly id: string;
  readonly title: string;
  readonly blocks: Readonly<Record<string, BlockEntry>>;
  readonly seq: number;
  readonly threads: readonly ThreadView[];
  readonly asks: readonly PageAsk[];
}
export interface GuestSession {
  readonly binding: PageBinding;
  readonly discussion: GuestDiscussion;
  readonly images: BlockImageSource;
}
export type GuestState =
  | { kind: 'opening' }
  /** The service has used up its day, and answers again at `until`. */
  | { kind: 'daily'; until: number }
  /** A closed trial lets this person in again after they sign in. */
  | { kind: 'signed-out' }
  | {
      kind: 'ready';
      page: GuestPage;
      session: GuestSession;
      /** The connection dropped and is coming back. */
      held: boolean;
      /** When the service answers again, if it has used up its day. */
      daily?: number;
      /** The sign-in ended. The page and what was typed stay. */
      signedOut?: boolean;
      /** The service cannot store: its disk is full. What was typed waits and goes out again. */
      full: boolean;
      /** The page is being taken back: it is read, and what was typed stays unsent. */
      frozen?: boolean;
      right: 'edit' | 'view';
      /** What this person's comments are signed with, empty until they say. */
      name: string;
      /** Not for whoever signed in: the service has their name. */
      rename?(name: string): void;
    }
  | { kind: 'ended' }
  /** This tab was opened without the secret part of an address. */
  | { kind: 'no-address' }
  /** Without a connection, or while the service has no room for one more who edits. */
  | { kind: 'failed'; full?: boolean; retry(): void };

type Ready = Extract<GuestState, { kind: 'ready' }>;
type Unsent = {
  blocks: ReturnType<typeof sharedBlockDraftStore>;
  comments: ReadonlyMap<string, string>;
  comment(key: string, value: string): void;
};
const Shown = createContext<(Ready & { unsent: Unsent }) | null>(null);

/** The block editor asks a router for the linked block. A guest has one page and no address of it
 * to go to, so the router lives in memory. */
function guestRouter() {
  return createRouter({
    routeTree: createRootRoute({ component: Page }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  });
}

/** Opens beside this tab, which keeps its page and everything unsent. */
export function SignIn() {
  return (
    <a className="guest-sign-in" href="/signed-in" target="_blank" rel="noreferrer">
      {guestText.signIn}
    </a>
  );
}

/** The shell's pill without a menu: a guest has one page, and nothing to go to. */
export function GuestBar({
  title,
  held,
  daily,
  signedOut,
  full,
  frozen,
  viewing,
  actions,
  barRef,
}: {
  title: string;
  held?: boolean;
  daily?: number;
  signedOut?: boolean;
  full?: boolean;
  frozen?: boolean;
  viewing?: boolean;
  actions?: ReactNode;
  barRef?: Ref<HTMLElement>;
}) {
  return (
    <header className="guest-bar" ref={barRef}>
      <div className="tmt-ui-shell-open guest-pill">
        <span className="tmt-ui-shell-open-mark">
          <BrandMark />
        </span>
        <span className="guest-pill-title" title={title}>
          {title}
        </span>
        {viewing && <span className="guest-pill-note">{guestText.viewing}</span>}
        {full && !held && (
          <span className="guest-pill-held guest-pill-full" role="alert">
            {guestText.disk}
          </span>
        )}
        {frozen && !held && (
          <span className="guest-pill-held guest-pill-full" role="alert">
            {guestText.frozen}
          </span>
        )}
        {daily && (
          <span className="guest-pill-held guest-pill-full" role="alert">
            {guestText.dailyHeld(daily)}
          </span>
        )}
        {signedOut && (
          <span className="guest-pill-held guest-pill-full" role="alert">
            {guestText.signedOutHeld} <SignIn />
          </span>
        )}
        {held && !daily && !signedOut && (
          <span className="guest-pill-held" role="status" title={guestText.reconnecting}>
            <BusyMark />
            <span>{guestText.reconnecting}</span>
          </span>
        )}
      </div>
      {actions && <div className="guest-bar-actions">{actions}</div>}
    </header>
  );
}

function Page() {
  const { page, session, held, daily, signedOut, full, frozen, right, name, rename, unsent } =
    useContext(Shown)!;
  const edits = right === 'edit';
  const phone = useMedia('(max-width: 900px)');
  const narrow = useMedia('(max-width: 640px)');
  const [panel, setPanel] = useState(false);
  const [open, setOpen] = useState<GuestComment>();
  const bar = useRef<HTMLElement>(null);
  const stage = useRef<HTMLDivElement>(null);
  const control = useRef<HTMLDivElement>(null);
  const [words, setWords] = useState<ReturnType<typeof selectedWords>>();
  useEffect(() => {
    if (!edits) return;
    const change = () => {
      if (!control.current?.contains(document.activeElement))
        setWords(selectedWords(stage.current));
    };
    document.addEventListener('selectionchange', change);
    return () => document.removeEventListener('selectionchange', change);
  }, [edits]);
  const place = useMemo(() => {
    if (!words || !stage.current) return null;
    const [at, around] = [words.range, stage.current].map((one) => one.getBoundingClientRect());
    return {
      x: at!.left - around!.left,
      y: at!.top - around!.top,
      width: at!.width,
      height: at!.height,
    };
  }, [words]);
  /** The words that the comment being written is about. */
  const about = useRef<Range | null>(null);
  const writing = panel && !!open && 'anchor' in open && 'quote' in open.anchor ? open : undefined;
  useEffect(() => (writing ? markQuote(about.current) : undefined), [writing]);
  const commentsButton = () =>
    bar.current?.querySelector<HTMLButtonElement>('.guest-comments-button button') ?? null;
  const inset = () => bar.current?.getBoundingClientRect().bottom ?? 0;
  const download = usePageAttachmentDownload(
    session.images.binding,
    session.images.descriptors,
    inset,
  );
  const links = usePageLinks({
    // Without the part after the #, which holds the secret.
    base: () => new URL('./', location.href).href,
    inset,
  });
  const mountMockup = useMockupMount(readerDesignSystem, links.request, session.images);
  const numbers = useMemo(
    () => threadNumbers(page.threads.filter((thread) => !isChatThread(thread))),
    [page.threads],
  );
  const annotations = useMemo(() => {
    const found = new Map<
      string,
      NonNullable<ReturnType<NonNullable<PageFacts['annotations']>['get']>>[number][]
    >();
    for (const thread of page.threads) {
      const { anchor } = thread;
      if (thread.deleted || !anchor || !('block' in anchor)) continue;
      const id = threadKey(thread);
      const list = found.get(anchor.block) ?? [];
      list.push({
        id,
        ordinal: numbers.get(id)!,
        open: !thread.resolved,
        quote: anchorQuote(anchor),
      });
      found.set(anchor.block, list);
    }
    return found;
  }, [page.threads, numbers]);
  const show = (comment?: GuestComment) => {
    setOpen(comment);
    setPanel(true);
  };
  const count = page.threads.filter(
    (thread) => !thread.deleted && !thread.resolved && !isChatThread(thread),
  ).length;
  const comments = (
    <GuestComments
      threads={page.threads}
      asks={page.asks}
      discussion={session.discussion}
      name={name}
      onName={rename}
      viewing={!edits}
      open={open}
      onOpen={setOpen}
      drafts={unsent.comments}
      onDraft={unsent.comment}
      blocked={held}
      title={page.title}
      blockText={(id) => {
        const block = page.blocks[id];
        return block && block.deleted === undefined ? (block.text?.s ?? '') : undefined;
      }}
    />
  );
  return (
    <>
      {links.bar}
      {download.bar}
      <GuestBar
        barRef={bar}
        title={page.title || text.unknownPageTitle}
        held={held}
        daily={daily}
        signedOut={signedOut}
        full={full}
        frozen={frozen}
        viewing={!edits}
        actions={
          <>
            <ReaderTheme />
            <span className="guest-comments-button">
              <BrowserAction
                type="button"
                variant="ghost"
                label={guestText.comments(count)}
                visibleLabel={narrow ? (count ? String(count) : '') : undefined}
                leadingIcon={<MessagesSquare />}
                onActivate={() => setPanel(!panel)}
              />
            </span>
          </>
        }
      />
      <main className="guest-page" data-panel={(panel && !phone) || undefined}>
        <div className="workspace">
          <div className="canvas canvas-structured">
            <h1 className="guest-title">{page.title || text.unknownPageTitle}</h1>
            <div className="structured-layout">
              <div
                className="structured-page-stage"
                ref={stage}
                onKeyDownCapture={(event) => {
                  const button = control.current?.querySelector('button');
                  if (event.key !== 'Tab' || event.shiftKey || !button) return;
                  event.preventDefault();
                  event.stopPropagation();
                  button.focus();
                }}
              >
                <PageFactsProvider
                  facts={{ annotatable: edits, annotations, imageSource: session.images }}
                >
                  <LiveStructuredPage
                    guest
                    pageId={page.id}
                    blocks={page.blocks}
                    seq={page.seq}
                    binding={held || !edits ? undefined : session.binding}
                    held={held && edits}
                    blockDrafts={unsent.blocks.store}
                    onOpenAnnotation={(id) => show({ thread: id })}
                    onAnnotateBlock={(_text, block) =>
                      show({ anchor: { block: block.dataset.blockId! } })
                    }
                    onDownloadFile={download.request}
                    mountMockup={mountMockup}
                    onLink={(href, newTab) =>
                      links.request(
                        {
                          type: 'colab.render.link',
                          renderId: crypto.randomUUID(),
                          href,
                          newTab,
                        },
                        true,
                      )
                    }
                  />
                </PageFactsProvider>
              </div>
            </div>
          </div>
        </div>
        {words && (
          <SelectionAnnotation
            element={control}
            host={stage.current}
            structured
            rectangle={place}
            inset={() => bar.current?.offsetHeight ?? 0}
            control
            open={() => {
              // The browser tells of the last keys a moment later, when the focus is here already.
              const { block, range } = selectedWords(stage.current) ?? words;
              const quote = blockQuoteOf(range.toString());
              about.current = range;
              setWords(undefined);
              show({ anchor: { block: block.dataset.blockId!, ...(quote && { quote }) } });
            }}
          />
        )}
        {!phone && (
          <BrowserPanel
            open={panel}
            title={text.comments}
            mode="column"
            onDismiss={() => setPanel(false)}
            focusFallback={commentsButton}
          >
            {comments}
          </BrowserPanel>
        )}
      </main>
      {phone && (
        <BrowserDrawer
          open={panel}
          keepMounted={false}
          title={text.comments}
          onDismiss={() => setPanel(false)}
          focusFallback={commentsButton}
        >
          {comments}
        </BrowserDrawer>
      )}
    </>
  );
}

function Ended({ unsent }: { unsent: Unsent }) {
  const blocks = useSyncExternalStore(unsent.blocks.subscribe, unsent.blocks.unsent);
  const left = [...blocks, ...[...unsent.comments.values()].filter((value) => value.trim())];
  return (
    <NoticeCard state="ended" eyebrow={guestText.product} title={guestText.ended}>
      <p>{guestText.endedBody}</p>
      {left.length > 0 && (
        <div className="guest-unsent">
          <p>{guestText.unsent}</p>
          {left.map((value, index) => (
            <pre key={index} tabIndex={0}>
              {value}
            </pre>
          ))}
        </div>
      )}
    </NoticeCard>
  );
}

/** A guest's whole view: one page, its comments, and what happened to their access. */
export function GuestApp({
  state,
  last,
}: {
  state: GuestState;
  /** The page that the address names. */
  last?: string;
}) {
  const [router] = useState(guestRouter);
  const [blocks] = useState(() => sharedBlockDraftStore(last));
  const [comments, setComments] = useState<ReadonlyMap<string, string>>(new Map());
  // Comments not sent yet are kept on this device, like the blocks' text.
  const id = state.kind === 'ready' ? state.page.id : last;
  const kept = useMemo(
    () => (id ? new DraftSession(new LocalDraftStore('shared', 'guest'), id, () => {}) : undefined),
    [id],
  );
  useEffect(() => {
    if (!kept) return;
    let current = true;
    void kept.load().then((saved) => {
      if (current && saved?.size)
        setComments(
          (now) => new Map([...[...saved].map(([k, v]) => [k, v.value] as const), ...now]),
        );
    });
    const flush = () => void kept.flush();
    addEventListener('pagehide', flush);
    return () => {
      current = false;
      removeEventListener('pagehide', flush);
      flush();
    };
  }, [kept]);
  const unsent: Unsent = {
    blocks,
    comments,
    comment: (key, value) => {
      kept?.set(key, value ? { value } : null);
      setComments((previous) => {
        const next = new Map(previous);
        if (value) next.set(key, value);
        else next.delete(key);
        return next;
      });
    },
  };
  if (state.kind === 'ready')
    return (
      <Shown.Provider value={{ ...state, unsent }}>
        <RouterProvider router={router} />
      </Shown.Provider>
    );
  return (
    <>
      <GuestBar
        title={
          state.kind === 'daily'
            ? guestText.daily
            : state.kind === 'signed-out'
              ? guestText.signedOut
              : state.kind === 'opening'
                ? guestText.opening
                : state.kind === 'ended'
                  ? guestText.ended
                  : state.kind === 'no-address'
                    ? guestText.noAddress
                    : guestText.openFailed
        }
      />
      <main>
        {state.kind === 'ended' ? (
          <Ended unsent={unsent} />
        ) : state.kind === 'no-address' ? (
          <NoticeCard state="inactive" eyebrow={guestText.product} title={guestText.noAddress}>
            <p>{guestText.noAddressBody}</p>
          </NoticeCard>
        ) : state.kind === 'daily' ? (
          <NoticeCard state="inactive" eyebrow={guestText.product} title={guestText.daily}>
            <p>{guestText.dailyBody(state.until)}</p>
          </NoticeCard>
        ) : state.kind === 'signed-out' ? (
          <NoticeCard state="inactive" eyebrow={guestText.product} title={guestText.signedOut}>
            <p>{guestText.signedOutBody}</p>
            <p>
              <SignIn />
            </p>
          </NoticeCard>
        ) : state.kind === 'opening' ? (
          <NoticeCard state="opening" eyebrow={guestText.product} title={guestText.opening}>
            <p>{guestText.openingBody}</p>
          </NoticeCard>
        ) : (
          <NoticeCard
            state="blocked"
            eyebrow={guestText.product}
            title={guestText.openFailed}
            actions={
              <BrowserAction
                type="button"
                variant="primary"
                label={guestText.again}
                onActivate={state.retry}
              />
            }
          >
            <p>{state.full ? guestText.openFullBody : guestText.openFailedBody}</p>
          </NoticeCard>
        )}
      </main>
    </>
  );
}
