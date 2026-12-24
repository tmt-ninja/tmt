import { createContext, useContext, useMemo, useRef, useState, useSyncExternalStore } from 'react';
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router';
import { BrowserAction, BrowserDrawer, BrowserPanel } from '@tmt/browser-ui/react';
import { MessagesSquare } from 'lucide-react';
import { AnnotateRight } from './annotate-right.js';
import type { PageAsk } from './ask-panel.js';
import type { BlockImageSource } from './block-images.js';
import { memoryBlockDraftStore } from './block-drafts.js';
import type { BlockEntry } from './blocks.js';
import { ColabHeader } from './colab-header.js';
import { GuestComments, type GuestComment, type GuestDiscussion } from './guest-comments.js';
import { threadKey } from './comments-listing.js';
import { NoticeCard } from './notice-card.js';
import { usePageLinks } from './page-link-bar.js';
import { text } from './strings.js';
import type { StructuredPageProps } from './structured-page.js';
import { LiveStructuredPage } from './structured-page-live.js';
import { anchorQuote, isChatThread, threadNumbers, type ThreadView } from './thread-records.js';
import type { PageBinding } from './transport.js';
import { useMedia } from './use-media.js';
import { readerDesignSystem } from './design-system.js';
import { useMockupMount } from './use-page-renderer.js';
import './panel-layout.css';
import './guest-app.css';

/** The one page a guest has, as the serve sends it. It holds what the blocks store themselves:
 * nothing here can name another page of the space (#8764). */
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
  /** `held`: the connection dropped and is coming back. */
  | { kind: 'ready'; page: GuestPage; session: GuestSession; held: boolean }
  | { kind: 'ended' }
  | { kind: 'failed'; retry(): void };

type Ready = Extract<GuestState, { kind: 'ready' }>;
type Unsent = {
  blocks: ReturnType<typeof memoryBlockDraftStore>;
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

function Page() {
  const { page, session, held, unsent } = useContext(Shown)!;
  const phone = useMedia('(max-width: 900px)');
  const [panel, setPanel] = useState(false);
  const [open, setOpen] = useState<GuestComment>();
  const bar = useRef<HTMLElement>(null);
  const commentsButton = () =>
    bar.current?.querySelector<HTMLButtonElement>('.guest-comments-button button') ?? null;
  const links = usePageLinks({
    base: () => location.href,
    inset: () => bar.current?.getBoundingClientRect().bottom ?? 0,
  });
  const mountMockup = useMockupMount(readerDesignSystem, links.request, session.images);
  const numbers = useMemo(
    () => threadNumbers(page.threads.filter((thread) => !isChatThread(thread))),
    [page.threads],
  );
  const annotations = useMemo(() => {
    const found = new Map<
      string,
      NonNullable<ReturnType<NonNullable<StructuredPageProps['annotations']>['get']>>[number][]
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
      <ColabHeader
        reader
        headerRef={bar}
        title={page.title || text.unknownPageTitle}
        caption={text.guest.caption}
        status={held ? <span role="status">{text.guest.reconnecting}</span> : undefined}
        actions={
          <span className="guest-comments-button">
            <BrowserAction
              type="button"
              variant="text"
              label={text.guest.comments(count)}
              leadingIcon={<MessagesSquare />}
              onActivate={() => setPanel(!panel)}
            />
          </span>
        }
      />
      <main className="guest-page" data-panel={(panel && !phone) || undefined}>
        <div className="workspace">
          <div className="canvas canvas-structured">
            <h1 className="guest-title">{page.title || text.unknownPageTitle}</h1>
            <div className="structured-layout">
              <div className="structured-page-stage">
                <AnnotateRight.Provider value>
                  <LiveStructuredPage
                    guest
                    pageId={page.id}
                    blocks={page.blocks}
                    seq={page.seq}
                    binding={held ? undefined : session.binding}
                    held={held}
                    blockDrafts={unsent.blocks.store}
                    annotations={annotations}
                    onOpenAnnotation={(id) => show({ thread: id })}
                    onAnnotateBlock={(_text, block) =>
                      show({ anchor: { block: block.dataset.blockId! } })
                    }
                    imageSource={session.images}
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
                </AnnotateRight.Provider>
              </div>
            </div>
          </div>
        </div>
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
    <NoticeCard state="ended" eyebrow={text.product} title={text.guest.ended}>
      <p>{text.guest.endedBody}</p>
      {left.length > 0 && (
        <div className="guest-unsent">
          <p>{text.guest.unsent}</p>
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
export function GuestApp({ state }: { state: GuestState }) {
  const [router] = useState(guestRouter);
  const [blocks] = useState(memoryBlockDraftStore);
  const [comments, setComments] = useState<ReadonlyMap<string, string>>(new Map());
  const unsent: Unsent = {
    blocks,
    comments,
    comment: (key, value) =>
      setComments((previous) => {
        const next = new Map(previous);
        if (value) next.set(key, value);
        else next.delete(key);
        return next;
      }),
  };
  if (state.kind === 'ready')
    return (
      <Shown.Provider value={{ ...state, unsent }}>
        <RouterProvider router={router} />
      </Shown.Provider>
    );
  return (
    <>
      <ColabHeader
        reader
        brandOnly
        title={
          state.kind === 'opening'
            ? text.guest.opening
            : state.kind === 'ended'
              ? text.guest.ended
              : text.guest.openFailed
        }
      />
      <main>
        {state.kind === 'ended' ? (
          <Ended unsent={unsent} />
        ) : state.kind === 'opening' ? (
          <NoticeCard state="opening" eyebrow={text.product} title={text.guest.opening}>
            <p>{text.guest.openingBody}</p>
          </NoticeCard>
        ) : (
          <NoticeCard
            state="blocked"
            eyebrow={text.product}
            title={text.guest.openFailed}
            actions={
              <BrowserAction
                type="button"
                variant="primary"
                label={text.guest.again}
                onActivate={state.retry}
              />
            }
          >
            <p>{text.guest.openFailedBody}</p>
          </NoticeCard>
        )}
      </main>
    </>
  );
}
