import { useCallback, useEffect, useRef, useState, type RefObject } from 'react';
import type { ComposerEdit } from './components/message-composer-edit.js';
import { DraftSession, persistable, type StoredDraft } from './draft-store.js';
import { CHAT_DRAFT } from './saved-drafts.js';
import { usePageEnvironment } from './page-environment.js';
import type { mountRenderer } from './renderer.js';
import type { SelectionRect, UnsentHighlight } from './renderer.js';
import { shareView } from './share-view.js';
import { anchorQuote, type DiscussionRef, type ThreadAnchor } from './thread-records.js';
import type { PageBinding, PageSnapshot, PageTransport } from './transport.js';
import { pageHidden, addVisibilityListener, removeVisibilityListener } from './page-visibility.js';

/** The composer for a selection until its first comment is confirmed. */
export interface Annotation {
  key: string;
  selector: ThreadAnchor | null;
  htmlAtSelection?: number;
  rectangle: SelectionRect;
  /** Text kept from an earlier close of this selection. */
  restored?: ComposerEdit;
  diagramReport?: string;
}

/** What the annotation window needs from the page's panels: Comments, where every window opens. */
interface AnnotationPanels {
  showNewThread(): void;
  showThread(id: string): void;
  showList(): void;
  commentsOpen: boolean;
  activeDiscussion?: string;
}

/**
 * The page's selection and annotation: selection mode, the quote selected and where, the open
 * annotation composer on a selection, the unsent drafts kept per
 * quote or thread and their device-local session, and the actions that open, continue and close
 * them. Everything here clears when the page changes.
 *
 * Each annotation keeps its own composer, and so its own send, for as long as that send runs
 * (#5816): closing a window whose send is in flight only hides it, another annotation opens beside
 * it, and nothing waits for another annotation's send. A hidden annotation goes when its send
 * settles with a record (its thread carries the status and recovery from then on); one whose send
 * failed before a record stays hidden with its failed row, draft and files, is listed in
 * `unsentAnnotations` so the page says so, and opens again from there or on the same quote.
 */
export function useAnnotations({
  snapshot,
  transport,
  binding,
  renderer,
  host,
  structuredStage,
  htmlVersion,
  panels,
  chatBusy,
}: {
  snapshot: PageSnapshot;
  transport: PageTransport;
  binding: RefObject<PageBinding | undefined>;
  renderer: RefObject<Awaited<ReturnType<typeof mountRenderer>> | null>;
  host: RefObject<HTMLDivElement | null>;
  structuredStage: RefObject<HTMLDivElement | null>;
  htmlVersion: number;
  panels: AnnotationPanels;
  chatBusy: RefObject<boolean>;
}) {
  const environment = usePageEnvironment();
  // A topic opened on its own keeps what is unsent beside its page's: its Chat has another agent.
  const draftsOf = snapshot.topic?.id ?? snapshot.id;
  // The renderer's thread handler outlives a render, so it reads the environment and the panels
  // through refs.
  const environmentRef = useRef(environment);
  environmentRef.current = environment;
  const panelsRef = useRef(panels);
  panelsRef.current = panels;
  const [selectionMode, setSelectionMode] = useState(false);
  const [selector, setSelector] = useState<ThreadAnchor | null>(null);
  const currentSelector = useRef<ThreadAnchor | null>(null);
  const [rectangle, setRectangle] = useState<SelectionRect | null>(null);
  const currentRectangle = useRef<SelectionRect | null>(null);
  const [annotations, setAnnotations] = useState<Annotation[]>([]);
  // The one window shown; every other annotation is hidden while its send runs or holds a failure.
  const [visibleKey, setVisibleKey] = useState<string>();
  const annotation = annotations.find((value) => value.key === visibleKey);
  // The annotations whose send is in flight; each one reports its own.
  const sending = useRef(new Set<string>());
  // The annotations whose send failed before a record: their composer holds the failed row.
  const unsent = useRef(new Set<string>());
  const [, setSendVersion] = useState(0);
  // The annotations whose last send recorded its message; recovery is on its thread from then on.
  const recorded = useRef(new Set<string>());
  const annotationDiscussion = useRef<string>(undefined);
  const [annotationHandoff, setAnnotationHandoff] = useState<string>();
  // The window whose comment is stored. It stays on the screen until its discussion can be drawn.
  const [leaving, setLeaving] = useState<Annotation>();
  const annotationRef = useRef(annotation);
  annotationRef.current = annotation;
  const popover = useRef<HTMLElement>(null);
  // An unsent draft lives in memory for this page only: never stored, never sent to the frame.
  const drafts = useRef(new Map<string, StoredDraft>());
  // Device-local persistence behind `drafts`: it restores text only and never sends or opens.
  const session = useRef<DraftSession | undefined>(undefined);
  const [draftsReady, setDraftsReady] = useState(!transport.drafts);
  const [draftsUnsaved, setDraftsUnsaved] = useState(false);
  const [, setDraftKeys] = useState(0);
  // How often stored words came in for each box. Only such a box is drawn anew: another one may
  // have the words, the caret or the composition of someone who types in it now (#9459).
  const [arrivals, setArrivals] = useState<ReadonlyMap<string, number>>(new Map());
  // Whether this pairing is marked as the owner's: only then its drafts come back to the next one.
  const draftsReturn = useRef(false);
  function keepDraft(key: string, edit: ComposerEdit | null) {
    const had = drafts.current.has(key);
    if (edit) drafts.current.set(key, edit);
    else drafts.current.delete(key);
    session.current?.set(key, edit);
    if (had !== !!edit) setDraftKeys((n) => n + 1);
  }
  /** Text typed before a read finished is newer than anything stored. */
  const typedIn = (key: string) => {
    const now = drafts.current.get(key);
    return !!now && persistable(now);
  };
  /** Puts stored words in the boxes that are not taken. */
  function bringDrafts(
    found: ReadonlyMap<string, StoredDraft>,
    taken: (key: string) => boolean = typedIn,
  ) {
    const arrived = [...found].filter(([key]) => !taken(key));
    if (!arrived.length) return;
    for (const [key, edit] of arrived) drafts.current.set(key, edit);
    // The box is drawn anew with the words, and keeps the cursor if it had it.
    const box = '[data-testid="chat-panel"] [role="combobox"]';
    if (arrived.some(([key]) => key === CHAT_DRAFT) && document.activeElement?.closest(box))
      requestAnimationFrame(() => document.querySelector<HTMLElement>(box)?.focus());
    setArrivals((was) => {
      const next = new Map(was);
      for (const [key] of arrived) next.set(key, (was.get(key) ?? 0) + 1);
      return next;
    });
  }
  const annotationDraft = useRef<ComposerEdit>({ value: '' });
  const statusBusy = useRef(false);
  const [changingStatus, setChangingStatus] = useState(false);
  useEffect(() => {
    setAnnotations([]);
    setVisibleKey(undefined);
    sending.current.clear();
    unsent.current.clear();
    recorded.current.clear();
    annotationDiscussion.current = undefined;
    setAnnotationHandoff(undefined);
    drafts.current.clear();
    annotationDraft.current = { value: '' };
    statusBusy.current = false;
    setChangingStatus(false);
    setSelectionMode(false);
    setSelector(null);
    currentSelector.current = null;
    currentRectangle.current = null;
    setRectangle(null);
  }, [snapshot.id]);
  useEffect(() => {
    const store = transport.drafts;
    setDraftsUnsaved(false);
    if (!store) {
      setDraftsReady(true);
      return;
    }
    setDraftsReady(false);
    let live = true;
    // Only the live session presents: a write that settles after leaving never sets the notice.
    const current = new DraftSession(store, draftsOf, (unsaved) => {
      if (live) setDraftsUnsaved(unsaved);
    });
    session.current = current;
    void current.load().then((saved) => {
      if (!live) return;
      if (saved) bringDrafts(saved);
      setDraftsReady(true);
    });
    const leave = () => void current.flush();
    const hide = () => pageHidden() && leave();
    window.addEventListener('pagehide', leave);
    addVisibilityListener(hide);
    return () => {
      live = false;
      window.removeEventListener('pagehide', leave);
      removeVisibilityListener(hide);
      session.current = undefined;
      void current.close();
    };
  }, [draftsOf, transport.drafts]); // eslint-disable-line react-hooks/exhaustive-deps
  // A new pairing is a new device. Once it is proven to be the owner's, what an earlier pairing of
  // this browser kept unsent on this page comes back to its box (#8014), as typed blocks do (#6796).
  const owner = snapshot.binding?.blockDrafts;
  const ownerSession = owner?.ownerDraftSession?.();
  useEffect(() => {
    const current = session.current;
    if (!draftsReady || !ownerSession || !current) return;
    const taken = (key: string) => typedIn(key) || (key === CHAT_DRAFT && chatBusy.current);
    void current
      .adopt(() => owner?.ownerDraftSession?.(), taken)
      .then((found) => {
        if (found) draftsReturn.current = true;
        // Also under a next connection the words found belong to this page.
        if (session.current === current && found) bringDrafts(found, taken);
      })
      .catch(() => {}); // Kept where it was; the next open of the page looks again.
  }, [draftsReady, owner, ownerSession, chatBusy]); // eslint-disable-line react-hooks/exhaustive-deps
  const annotationsRef = useRef(annotations);
  annotationsRef.current = annotations;
  const annotate = useCallback(
    (diagramReport?: string) => {
      if (!currentSelector.current || !currentRectangle.current) return;
      const quote = JSON.stringify(currentSelector.current);
      closeRef.current(false);
      // Selection mode stays on (#6725): Escape closes this window first and leaves the mode only on
      // a second press, so picking another HTML element needs no toggle each time.
      // The same quote again shows the hidden annotation whose send failed before it was recorded.
      const held = annotationsRef.current.find((value) => annotationKey(value) === quote);
      const rectangle = { ...currentRectangle.current };
      if (held) {
        setAnnotations((all) =>
          all.map((value) =>
            value.key === held.key ? { ...value, rectangle, htmlAtSelection: htmlVersion } : value,
          ),
        );
        setVisibleKey(held.key);
      } else {
        const key = crypto.randomUUID();
        setAnnotations((all) => [
          ...all,
          {
            key,
            selector: structuredClone(currentSelector.current),
            htmlAtSelection: htmlVersion,
            rectangle,
            restored: drafts.current.get(quote),
            diagramReport,
          },
        ]);
        setVisibleKey(key);
      }
      setRectangle(null);
      panelsRef.current.showNewThread();
    },
    [htmlVersion],
  );
  const annotationKey = (value: Annotation) => JSON.stringify(value.selector);
  /** Every nonblank message is a draft; recipient selection never replaces its bytes. */
  const typed = () =>
    annotationDraft.current.edited !== false && annotationDraft.current.value.trim() !== '';
  /** Closes without losing typed text: it comes back when the same selection is annotated again.
   * A window whose send is in flight (or whose send failed before a record) is hidden instead, so
   * its composer keeps the send, the failed row and the files. */
  function closeAnnotation(focusPage: boolean) {
    if (!annotation) return;
    // Only a deliberate empty edit discards a failure. Send's automatically cleared field is not
    // that action: its retained composer still owns the failed row, draft and files.
    if (
      unsent.current.has(annotation.key) &&
      annotationDraft.current.edited === true &&
      annotationDraft.current.value.trim() === ''
    ) {
      unsent.current.delete(annotation.key);
      setSendVersion((n) => n + 1);
    }
    if (!retained(annotation.key)) {
      const key = annotationKey(annotation);
      keepDraft(key, typed() || annotationDraft.current.edited ? annotationDraft.current : null);
      setAnnotations((all) => all.filter((value) => value.key !== annotation.key));
    }
    annotationDraft.current = { value: '' };
    setVisibleKey(undefined);
    setRectangle(currentRectangle.current);
    if (focusPage) {
      const block =
        annotation.selector && 'block' in annotation.selector
          ? annotation.selector.block
          : undefined;
      queueMicrotask(() => {
        const target =
          block &&
          structuredStage.current?.querySelector<HTMLElement>(
            `[data-block-id="${CSS.escape(block)}"]`,
          );
        if (target) target.focus();
        else host.current?.querySelector('iframe')?.focus();
      });
    }
  }
  const retained = (key: string) => sending.current.has(key) || unsent.current.has(key);
  /** An annotation's composer reports its own send; a hidden one goes once nothing needs it. */
  function annotationSending(key: string, busy: boolean) {
    if (busy) {
      sending.current.add(key);
      unsent.current.delete(key);
      recorded.current.delete(key);
      setSendVersion((n) => n + 1);
      return;
    }
    if (!sending.current.delete(key)) return;
    setSendVersion((n) => n + 1);
    // A pre-record failure stays with its composer: its failed row and
    // files cannot be reconstructed from the saved text draft alone.
    const value = annotationsRef.current.find((item) => item.key === key);
    if (!recorded.current.delete(key) && value) unsent.current.add(key);
    if (key !== annotationRef.current?.key && !unsent.current.has(key))
      setAnnotations((all) => all.filter((item) => item.key !== key));
  }
  /** Discarding a kept draft also releases the hidden window of that quote whose first comment
   * was not sent: its failed row, alert row and draft go together. A send still running stays. */
  function discardDraft(key: string) {
    keepDraft(key, null);
    const held = annotationsRef.current.find(
      (value) =>
        value.key !== annotationRef.current?.key &&
        unsent.current.has(value.key) &&
        annotationKey(value) === key,
    );
    if (!held) return;
    unsent.current.delete(held.key);
    setSendVersion((n) => n + 1);
    setAnnotations((all) => all.filter((value) => value.key !== held.key));
  }
  /** Shows a hidden annotation whose send failed before a record: its failed row, draft and Retry. */
  function openUnsent(key: string) {
    if (!unsent.current.has(key)) return;
    if (annotationRef.current) closeRef.current(false);
    setSelectionMode(false);
    setVisibleKey(key);
    setRectangle(null);
    panelsRef.current.showNewThread();
  }
  /** An annotation's send recorded its message; its delivery may still be running. */
  function annotationRecorded(key: string) {
    recorded.current.add(key);
    setSendVersion((n) => n + 1);
  }
  const closeRef = useRef(closeAnnotation);
  closeRef.current = closeAnnotation;
  /** The page clears the selection a send just recorded (#6725): that clear keeps the window. */
  const clearingSent = useRef(false);
  const selectionCleared = useRef<() => void>(() => {});
  selectionCleared.current = () => {
    // A new selection keeps typed text.
    if (annotation && !typed()) closeAnnotation(false);
  };
  function dismissAnnotationDiscussion() {
    const id = annotationDiscussion.current;
    if (!id || panelsRef.current.activeDiscussion !== id || annotationRef.current) return;
    annotationDiscussion.current = undefined;
    panelsRef.current.showList();
  }
  useEffect(() => {
    if (!annotation && !panels.activeDiscussion) return;
    const outside = (event: PointerEvent) => {
      if (environment.modalOpen()) return;
      const target = event.target;
      if (
        target instanceof Element &&
        !popover.current?.contains(target) &&
        // Keep the editor when switching panels through More or using the conversation's whiteboard.
        !target.closest(
          '[role="listbox"], .tmt-side-panel, .tmt-side-rail, .board-dock, .board-switch, .board-draw-on, .page-header-actions .tmt-ui-menu',
        )
      ) {
        if (annotationRef.current) closeRef.current(false);
        else dismissAnnotationDiscussion();
      }
    };
    document.addEventListener('pointerdown', outside, true);
    return () => document.removeEventListener('pointerdown', outside, true);
  }, [annotation, environment, panels.activeDiscussion]);
  function selectThread(ref: DiscussionRef, revealInPage: boolean, markStatusSeen: boolean) {
    const id = `${ref.writer}:${ref.id}`;
    if (markStatusSeen) binding.current?.markThreadStatusSeen?.(ref);
    panelsRef.current.showThread(id);
    environmentRef.current.threadFragment()?.write(ref.id);
    if (revealInPage) renderer.current?.scrollAnchor(id);
  }
  function openThread(ref: DiscussionRef, { revealInPage = true, markStatusSeen = true } = {}) {
    if (statusBusy.current) return;
    if (annotationRef.current) closeRef.current(false);
    annotationDiscussion.current = undefined;
    selectThread(ref, revealInPage, markStatusSeen);
  }
  /** A confirmed first comment moves a visible annotation into Comments' discussion. */
  function continueAnnotation(key: string, ref: DiscussionRef, nextDraft?: ComposerEdit) {
    const value = annotationsRef.current.find((item) => item.key === key);
    if (!value) return;
    // Its composer goes with it, and reports nothing more: what is left of the send is the thread's.
    sending.current.delete(key);
    recorded.current.delete(key);
    if (unsent.current.delete(key)) setSendVersion((n) => n + 1);
    keepDraft(annotationKey(value), null);
    if (nextDraft?.value.trim() && nextDraft.edited !== false)
      keepDraft(`${ref.writer}:${ref.id}`, nextDraft);
    setAnnotations((all) => all.filter((item) => item.key !== key));
    if (annotationRef.current?.key !== key) return;
    setVisibleKey(undefined);
    annotationDraft.current = { value: '' };
    if (!panelsRef.current.commentsOpen) return;
    // A background send must not clear a newer selection or reopen a drawer.
    if (currentSelector.current && renderer.current) {
      clearingSent.current = true;
      renderer.current.clearSelection();
    }
    const id = `${ref.writer}:${ref.id}`;
    annotationDiscussion.current = id;
    setAnnotationHandoff(id);
    setLeaving(value);
    selectThread(ref, false, false);
  }
  /** A plain content press closes a discussion opened by a new annotation, while a drag keeps it. */
  function onContentClick() {
    if (!environment.modalOpen()) dismissAnnotationDiscussion();
  }
  /** The renderer reports the selection (or that it cleared). */
  function onSelection(
    quote: ThreadAnchor | null | undefined,
    rect: SelectionRect | null | undefined,
  ) {
    setSelector(quote ?? null);
    currentSelector.current = quote ?? null;
    currentRectangle.current = rect ?? null;
    setRectangle(rect ?? null);
    if (quote) clearingSent.current = false;
    else if (clearingSent.current) clearingSent.current = false;
    else selectionCleared.current();
  }

  // Cosmetic paint only: failed quotes take priority, then creation order. No send is dropped
  // when the bounded renderer projection fills; all failed windows stay in the page notice.
  const unsentHighlights = useRef<UnsentHighlight[]>([]);
  unsentHighlights.current = shareView(
    unsentHighlights.current,
    projectUnsentHighlights(annotations, sending.current, unsent.current, recorded.current),
  );

  return {
    unsentHighlights: unsentHighlights.current,
    selectionMode,
    setSelectionMode,
    selector,
    currentSelector,
    rectangle,
    currentRectangle,
    annotation,
    annotations,
    // Closed windows whose current send failed before its record; each has an alert and Open.
    unsentAnnotations: annotations.filter(
      (value) => value.key !== visibleKey && unsent.current.has(value.key),
    ),
    openUnsent,
    discardDraft,
    annotationRef,
    popover,
    drafts,
    draftsReady,
    draftArrivals: (key: string) => arrivals.get(key) ?? 0,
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
    leaving: annotationHandoff === undefined ? undefined : leaving,
  };
}

/** Paint projection only; every retained composer and failure notice outlives this 64-quote cap. */
export function projectUnsentHighlights(
  annotations: readonly Annotation[],
  sending: ReadonlySet<string>,
  failed: ReadonlySet<string>,
  recorded: ReadonlySet<string>,
): UnsentHighlight[] {
  const candidates = annotations.flatMap((value) => {
    const quote = anchorQuote(value.selector);
    if (!quote || recorded.has(value.key)) return [];
    const state = failed.has(value.key)
      ? ('failed' as const)
      : sending.has(value.key)
        ? ('sending' as const)
        : undefined;
    return state ? [{ selector: quote, state }] : [];
  });
  return [
    ...candidates.filter((value) => value.state === 'failed'),
    ...candidates.filter((value) => value.state === 'sending'),
  ].slice(0, 64);
}
