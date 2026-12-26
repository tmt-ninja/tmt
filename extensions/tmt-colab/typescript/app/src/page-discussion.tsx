import { BrowserIconAction } from '@tmt/browser-ui/react';
import { ArrowLeft, ChevronLeft, ChevronRight, X } from 'lucide-react';
import { useCallback, useState, type ComponentProps, type ReactNode, type Ref } from 'react';
import { createPortal } from 'react-dom';
import { AnnotationInput } from './annotation-input.js';
import { AskTodoContext } from './ask-todo-line.js';
import { listedThreads, threadKey, type ThreadFilter } from './comments-listing.js';
import { PageMenu } from './page-menu.js';
import { keepReadingPlace } from './page-notices.js';
import { ResolveAllThreads } from './resolve-all-threads.js';
import { SavedDrafts } from './saved-drafts.js';
import { text } from './strings.js';
import { ThreadPanel, ThreadWindow, type ThreadWindowProps } from './thread-panel.js';
import type { ThreadView } from './thread-records.js';
import type { ThreadPresentation } from './thread-status-presentation.js';

// The Comments panel of a page: its caption, its body and the window of a new comment. The page owns
// all state (the open thread, the filter, the unsent comments) and hands it in.

/** The places in the Comments panel that another part of it draws into. */
export function useCommentsSlots() {
  // In the caption: a sent new comment's Back, a thread's Resolve and Resolve all.
  const [back, setBack] = useState<HTMLElement | null>(null);
  const [resolve, setResolve] = useState<HTMLElement | null>(null);
  const [resolveAll, setResolveAll] = useState<HTMLElement | null>(null);
  // At the top of the body: the window of a new comment.
  const [annotation, setAnnotation] = useState<HTMLElement | null>(null);
  // The same portal host moves between the side panel and the selected block.
  const [rest] = useState(() => document.createElement('div'));
  // The list finds its scroll parent in its first layout effect. Attach the host from
  // the preceding sibling's ref, before the list measures itself.
  const attach = useCallback(
    (node: HTMLElement | null) => {
      if (node) {
        rest.className = 'discussion-rest';
        node.after(rest);
      } else rest.remove();
      setAnnotation(node);
    },
    [rest],
  );
  return {
    rest,
    back,
    setBack,
    resolve,
    setResolve,
    resolveAll,
    setResolveAll,
    annotation,
    setAnnotation: attach,
  };
}
type CommentsSlots = ReturnType<typeof useCommentsSlots>;

const filterLabels: Record<ThreadFilter, string> = {
  open: text.commentsViewOpen,
  needs: text.needsYouWord,
  resolved: text.commentsViewResolved,
  all: text.commentsViewAll,
};

/** Which threads the list shows. */
export function CommentsFilter({
  threads,
  numbers,
  presentations,
  filter,
  disabled,
  activeThread,
  choose,
  leaveThread,
}: {
  threads: readonly ThreadView[];
  numbers: ReadonlyMap<string, number>;
  presentations?: readonly ThreadPresentation[];
  filter: ThreadFilter;
  disabled: boolean;
  activeThread: string | null;
  choose(filter: ThreadFilter): void;
  /** The chosen filter does not list the thread whose view shows. */
  leaveThread(): void;
}) {
  return (
    <PageMenu
      label={text.commentsFilter}
      triggerText={filterLabels[filter]}
      disabled={disabled}
      items={(['open', 'needs', 'resolved', 'all'] as const).map((key) => ({
        key,
        label: filterLabels[key],
        // Each view says how many threads it holds, so a resolved thread is never out of sight.
        meta: String(listedThreads(threads, numbers, key, null, presentations).length),
        role: 'menuitemradio' as const,
        checked: key === filter,
      }))}
      // A thread's view stays while the new filter lists it on its own merits; otherwise Comments
      // shows the list (#7089). Needs you keeps a viewed thread only once it is there.
      onSelect={(next) => {
        choose(next);
        if (
          activeThread !== null &&
          !listedThreads(threads, numbers, next, null, presentations).some(
            (thread) => threadKey(thread) === activeThread,
          )
        )
          leaveThread();
      }}
    />
  );
}

/** The row under the panel's tabs: the filter, and for a thread's view the way back, its place in
 * the list and its neighbours. */
export function CommentsCaption({
  slots,
  discussed,
  numbered,
  position,
  total,
  filter,
  back,
  hasNeighbour,
  openNeighbour,
}: {
  slots: CommentsSlots;
  /** The panel shows one thread's view. */
  discussed: boolean;
  /** That thread has a number, so it has a place among the others. */
  numbered: boolean;
  /** From 0; -1 when the list does not hold the thread. */
  position: number;
  total: number;
  filter: ReactNode;
  back(): void;
  hasNeighbour(offset: -1 | 1): boolean;
  openNeighbour(offset: -1 | 1): void;
}) {
  return (
    <div className="discussion-caption">
      {/* A thread's view goes back to the list (m3, #7089). */}
      {discussed && (
        <BrowserIconAction
          type="button"
          variant="text"
          label={text.discussionBack}
          icon={<ArrowLeft />}
          onActivate={(event) => {
            if (event.isTrusted) back();
          }}
        />
      )}
      {/* A new thread's window that has sent puts itself away from here. */}
      {!discussed && <span className="discussion-header-slot" ref={slots.setBack} />}
      {discussed && position >= 0 && (
        <span className="discussion-position">{text.discussionPosition(position + 1, total)}</span>
      )}
      {filter}
      {discussed && numbered ? (
        <span className="discussion-caption-actions">
          <BrowserIconAction
            type="button"
            variant="text"
            label={text.discussionPrevious}
            icon={<ChevronLeft />}
            disabled={!hasNeighbour(-1)}
            onActivate={(event) => {
              if (event.isTrusted) openNeighbour(-1);
            }}
          />
          <BrowserIconAction
            type="button"
            variant="text"
            label={text.discussionNext}
            icon={<ChevronRight />}
            disabled={!hasNeighbour(1)}
            onActivate={(event) => {
              if (event.isTrusted) openNeighbour(1);
            }}
          />
          <span className="discussion-separator" aria-hidden="true" />
          <span className="discussion-header-slot" ref={slots.setResolve} />
          <span className="discussion-header-slot" ref={slots.setResolveAll} />
        </span>
      ) : (
        // The list resolves every open thread from the same caption (#7089).
        <span className="discussion-caption-actions">
          <span className="discussion-header-slot" ref={slots.setResolveAll} />
        </span>
      )}
    </div>
  );
}

/** The panel's body: the place of a new comment, the unsent ones, then the list or one thread. */
export function CommentsBody({
  slots,
  onCloseInline,
  pageId,
  notice,
  discussed,
  waiting,
  ready,
  saved,
  unsaved,
  resolution,
  todos,
  threads,
  resolveAll,
}: {
  slots: CommentsSlots;
  onCloseInline?(): void;
  pageId: string;
  /** Why the page's connection ended. */
  notice: ReactNode;
  discussed: boolean;
  /** Says that the threads are still being read. */
  waiting: boolean;
  /** The threads can be shown. */
  ready: boolean;
  saved: ComponentProps<typeof SavedDrafts>;
  /** This browser does not keep unsent comments. */
  unsaved: boolean;
  /** An agent resolved the thread whose view showed. */
  resolution?: string;
  todos: ComponentProps<typeof AskTodoContext.Provider>['value'];
  threads: Omit<ComponentProps<typeof ThreadPanel>, 'hideHeader' | 'headerSlot'>;
  resolveAll: Omit<ComponentProps<typeof ResolveAllThreads>, 'headerSlot'>;
}) {
  const [inlineActions, setInlineActions] = useState<HTMLSpanElement | null>(null);
  return (
    <>
      {notice && (
        <div className="panel-notice" ref={keepReadingPlace}>
          {notice}
        </div>
      )}
      <div
        className="discussion-region"
        data-panel="comments"
        data-discussion={discussed || undefined}
      >
        <div ref={slots.setAnnotation} className="discussion-annotation" />
        {createPortal(
          <>
            {onCloseInline && (
              <div className="inline-discussion-actions">
                <span ref={setInlineActions} />
                <BrowserIconAction
                  type="button"
                  variant="text"
                  icon={<X />}
                  label={text.discussionClose}
                  onActivate={(event) => {
                    if (event.isTrusted) onCloseInline();
                  }}
                />
              </div>
            )}
            {waiting && (
              <p role="status" className="discussion-pending">
                {text.discussionPending}
              </p>
            )}
            <SavedDrafts {...saved} />
            {unsaved && (
              <p role="status" className="annotation-hint saved-drafts-notice">
                {text.draftsNotSaved}
              </p>
            )}
            {ready && (
              <>
                {resolution && <p role="status">{resolution}</p>}
                <AskTodoContext.Provider value={todos}>
                  <ThreadPanel
                    key={`discussion:${pageId}`}
                    {...threads}
                    hideHeader
                    headerSlot={onCloseInline ? inlineActions : slots.resolve}
                  />
                </AskTodoContext.Provider>
                <ResolveAllThreads {...resolveAll} headerSlot={slots.resolveAll} />
              </>
            )}
          </>,
          slots.rest,
        )}
      </div>
    </>
  );
}

/** The window of one new comment, drawn into the place that the page gives. It stays mounted while it is
 * not shown, so a send in flight and its draft survive. */
export function NewComment({
  place,
  backPlace,
  shown,
  element,
  escape,
  unsaved,
  window,
  composer,
}: {
  /** Where the window is drawn; none until it is on the page. */
  place: HTMLElement | null;
  /** Where a sent comment's Back is drawn. */
  backPlace: HTMLElement | null;
  /** The one of several windows that is on the screen. */
  shown: boolean;
  /** The shown window's own element. */
  element: Ref<HTMLElement>;
  escape(): void;
  /** This browser does not keep unsent comments. */
  unsaved: boolean;
  window: Omit<ThreadWindowProps, 'thread' | 'composer' | 'backSlot'>;
  /** What the composer needs beyond its window. */
  composer: Omit<ComponentProps<typeof AnnotationInput>, SharedWithWindow | 'card'>;
}) {
  if (!place) return null;
  return createPortal(
    <section
      className="annotation-new"
      role="dialog"
      aria-label="Annotate selection"
      hidden={!shown}
      ref={shown ? element : undefined}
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
          escape();
        }
      }}
    >
      <ThreadWindow
        {...window}
        backSlot={shown ? backPlace : null}
        composer={
          <>
            {unsaved && <p className="annotation-hint">{text.draftsNotSaved}</p>}
            <AnnotationInput
              {...composer}
              connectionPresentation={window.connectionPresentation}
              archived={window.archived}
              binding={window.ask}
              discussion={window.binding}
              anchor={window.anchor ?? null}
              asks={window.asks}
              title={window.title}
              blocked={window.blocked}
              card
            />
          </>
        }
      />
    </section>,
    place,
  );
}
type SharedWithWindow =
  | 'connectionPresentation'
  | 'archived'
  | 'binding'
  | 'discussion'
  | 'anchor'
  | 'asks'
  | 'title'
  | 'blocked';
