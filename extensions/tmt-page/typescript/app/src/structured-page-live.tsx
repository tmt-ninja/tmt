import { useChatBoard } from './board/boards.js';
import { useBlocker, useRouterState } from '@tanstack/react-router';
import {
  BlockDraftSession,
  heardLanded,
  heldByPage,
  landedNotes,
  recoveryBase,
  restorable,
  sweepLanded,
  type BlockDraftStore,
  type BlockDraft,
  type DraftRecoveryIssue,
} from './block-drafts.js';
import { blockWords } from './block-strings.js';
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { usePendingVisit } from './document-tabs.js';
import { usePageFact } from './page-facts.js';
import type { AttachmentInput, StoredAttachment } from './attachment-service.js';
import { uploadBlockFile, type BlockFiles } from './block-uploads.js';
import type { BlockOp, BlockRecord } from './block-model.js';
import { blockRecords } from './block-projection.js';
import type { BlockEntry } from './blocks.js';
import type { DirectorySource } from './agent-directory.js';
import type { MountMockup, StructuredPageProps } from './structured-page.js';
import { StructuredPage } from './structured-page.js';
import { sameData, useSteady } from './steady.js';
import { resendStale, SaveHeld, SaveKept } from './save.js';
import type { PageBinding } from './transport.js';
import { type PageFiles, useBlockEditing } from './use-block-editing.js';
import { LeftBlocks } from './left-blocks.js';
import { TopicAgentDialog } from './late-dialogs.js';
import type { TopicAgent } from './topic-agent-dialog.js';
import { EarlierTextDialog, RemovedBlocksDialog } from './earlier-content.js';
import { topicCodes } from './topics.js';
import type { MentionPages } from './mention-pages.js';
import type { attachment } from '@tmt/colab-client';

export { BlockLockLayer } from './block-lock-layer.js';

/** The live page's block write (`PageBinding.blocks`). */
type BlockWrite = NonNullable<PageBinding['blocks']>;

interface DraftOfferScope {
  recovery: BlockDraftSession;
  ownerRoot?: string;
}

/** Keeps what the editing asks for at a key or a drop, without drawing the page for it: whether the
 * person may annotate, and how many files the page lists. */
function ReadFacts({
  annotatable,
  listed,
}: {
  annotatable: { current: boolean };
  listed: { current: number };
}) {
  const right = usePageFact('annotatable') ?? false;
  const files = usePageFact('imageSource')?.descriptors.length ?? 0;
  useLayoutEffect(() => {
    annotatable.current = right;
    listed.current = files;
  }, [annotatable, right, listed, files]);
  return null;
}

function sameDraftOffer(
  previous: DraftOfferScope | undefined,
  recovery: BlockDraftSession | undefined,
  ownerRoot: string | undefined,
): boolean {
  return (
    !!previous &&
    !!recovery &&
    previous.ownerRoot === ownerRoot &&
    (ownerRoot === undefined
      ? previous.recovery === recovery
      : previous.recovery.page === recovery.page)
  );
}

/**
 * A structured page (`pageType` `blocks`, #6005) over its live binding: the fold projection's
 * `blocks` root draws through `StructuredPage`, and typing goes out as block batches
 * (`binding.blocks`), which resolve once the page shows the commit. A binding without block
 * writes draws the page read-only, unless the page is only reconnecting (`held`, #6795): then text
 * is typed and kept as drafts, and goes out once the page is live again.
 */
export function LiveStructuredPage({
  pageId,
  restoredDepth,
  blockDrafts,
  blocks,
  creator,
  ask,
  lockedBlocks,
  onLockedChange,
  seq,
  binding,
  held = false,
  onLink,
  references,
  mountMockup,
  onTellDiagram,
  onDownloadFile,
  onSettle,
  onFiles,
  mentionPages,
  blockPageHref,
  onCopyBlockLink,
  onCopyTopicReference,
  onOpenTopic,
  onArchiveTopic,
  onAnnotateBlock,
  onOpenAnnotation,
  onDrawn,
  removedOpen = false,
  onCloseRemoved,
  guest = false,
  shared = false,
}: {
  pageId?: string;
  /** How deep Back, Forward or a reload opens the page. */
  restoredDepth?: number;
  blockDrafts?: BlockDraftStore;
  blocks: Readonly<Record<string, BlockEntry>>;
  /** The page's creator, and the agents this page can ask, for the @ menu. */
  creator?: string;
  ask?: DirectorySource;
  /** Blocks an agent has locked: the lock layer marks their updates (#8722). */
  lockedBlocks?: ReadonlySet<string>;
  onLockedChange?(block: string, locked: string): void;
  /** The view's local order (`PageView.seq`). */
  seq?: number;
  binding?: PageBinding;
  /** The connection dropped and is being restored (#6795): the page stays editable, typed text
   * waits for it as drafts, and other changes are refused with a notice. Never set when archived
   * or ended. */
  held?: boolean;
  /** A link in a block was activated: the page's trusted open path (`usePageLinks`) takes it. */
  onLink?(href: string, newTab: boolean): void;
  references?: import('./ticket-links.js').TicketLinks;
  /** The router's sandboxed renderer for mockup blocks. */
  mountMockup?: MountMockup;
  onTellDiagram?: StructuredPageProps['onTellDiagram'];
  /** A file card's Download: the page's confirmed download path. */
  onDownloadFile?(attachmentId: string): void;
  /** Give page actions the editor's flush-and-admit barrier. */
  /** Hands out the wait for the saves of this tab; it says whether all of it is stored. */
  onSettle?(stored: (() => Promise<boolean>) | undefined): void;
  /** Gives the Files panel its way to change the page's files (#9447). */
  onFiles?(files: PageFiles | undefined): void;
  /** Other pages an @ can name, under the page list's authority (#6208). */
  mentionPages?: MentionPages;
  /** Where a block on another page is, for its chip. */
  blockPageHref?(page: string, block: string): string;
  onCopyBlockLink?(id: string): void;
  onCopyTopicReference?(id: string): void;
  onOpenTopic?(id: string): void;
  /** Asks whether to archive a topic; none where that cannot be done (#9479). */
  onArchiveTopic?(id: string, title: string): void;
  onAnnotateBlock?(text: string | undefined, block: HTMLElement, whole: boolean): void;
  onOpenAnnotation?(id: string): void;
  /** The page as this tab draws it, its own changes on their way included (#6687): what the page
   * counts its sections from, so a checked to-do shows in the outline at once. */
  onDrawn?(blocks: readonly BlockRecord[] | undefined): void;
  /** The page menu opened its deleted blocks (#8101). */
  removedOpen?: boolean;
  onCloseRemoved?(): void;
  /** This person edits the page as a guest (#8764). */
  guest?: boolean;
  /** The page takes no edits here while it is shared (#8980): text that did not reach it is shown. */
  shared?: boolean;
}) {
  const hash = useRouterState({ select: (state) => state.location.hash });
  // A link from another page names its block as the route's anchor (#6749); one on this page, as
  // the fragment.
  const linked = useRouterState({
    select: (state) => (state.location.search as { anchor?: unknown }).anchor,
  });
  const anchor = hash || (typeof linked === 'string' ? linked : '');
  // Each view brings every block anew. One that did not change keeps its record, so it is not
  // compared or drawn again (#9184).
  const known = useRef<ReadonlyMap<string, BlockRecord>>(new Map());
  const records = useMemo(() => {
    const read = blockRecords(blocks).records.map((record) => {
      const before = known.current.get(record.id);
      return before && sameData(before, record) ? before : record;
    });
    known.current = new Map(read.map((record) => [record.id, record]));
    return read;
  }, [blocks]);
  const codes = useSteady(
    useMemo(() => topicCodes(records), [records]),
    (a, b) => a.size === b.size && [...a].every(([id, code]) => b.get(id) === code),
  );
  // The agents an @ names (#6203): the ones this page can ask, and its creator.
  const agents = { creator, directory: ask };
  const write: BlockWrite | undefined = useMemo(() => binding?.blocks?.bind(binding), [binding]);
  const pageFiles = write ? binding?.files : undefined;
  const editable = !!write || held;
  const earlier = write ? binding?.earlier : undefined;
  // One draft session per page, across a reconnect and an archive (#6795, #6820): what was typed
  // stays one draft until the page admits it or the person chooses, so a restore never offers the
  // same text twice. It is used only while the page takes edits.
  const session = useMemo(
    () => (pageId && blockDrafts ? new BlockDraftSession(blockDrafts, pageId) : undefined),
    [pageId, blockDrafts],
  );
  const recovery = editable || shared ? session : undefined;
  // Typed text sent while the page reconnects waits for the next live write, in this tab's order.
  const live = useRef(write);
  // Ended or archived instead of back: the waiting text fails, and stays in the device store.
  const waiting = useRef<{ resume(write: BlockWrite): void; fail(): void }[]>([]);
  useEffect(() => {
    live.current = write;
    if (write) for (const waiter of waiting.current.splice(0)) waiter.resume(write);
    else if (!held) for (const waiter of waiting.current.splice(0)) waiter.fail();
  }, [write, held]);
  const [restored, setRestored] = useState<BlockDraft[]>([]);
  const topicDrafts = binding?.topicDrafts;
  const ownerRoot = recovery?.store.recoveryOwner?.();
  const [offerScope, setOfferScope] = useState<
    DraftOfferScope & { issues: DraftRecoveryIssue[] }
  >();
  // An epoch reopen replaces the binding. Keep the same owner's visible offer in place while
  // the replacement store verifies the draft before its actions can run (#7214).
  const currentOffer = sameDraftOffer(offerScope, recovery, ownerRoot);
  const ownerSession = recovery?.store.ownerDraftSession?.();
  const ownerRecoveryHeld = !!ownerRoot && !ownerSession;
  const offerReady = currentOffer && offerScope?.recovery === recovery && !ownerRecoveryHeld;
  const offeredGenerations = useRef<(DraftOfferScope & { key: string }) | undefined>(undefined);
  const [clearFailed, setClearFailed] = useState<ReadonlySet<string>>(new Set());
  /** Waits for this tab's typing and batches on their way to land or fail (set once the editing
   * hook below exists). */
  const settled = useRef<() => Promise<void>>(async () => {});
  /** Offers the page's stored drafts, as a reload does, once this tab's own sends have settled:
   * a draft such a send lands is never offered and withdrawn a moment later (#6820). */
  const offer = useCallback(
    (active: () => boolean = () => true) => {
      if (!recovery) return;
      const stillCurrent = () =>
        active() &&
        recovery.store.recoveryOwner?.() === ownerRoot &&
        recovery.store.ownerDraftSession?.() === ownerSession &&
        (!ownerRoot || !!ownerSession);
      // A shared page takes nothing more, so what is typed never settles: it only has to be kept.
      void (shared ? recovery.waitForStorage() : settled.current())
        .catch(() => {})
        .then(async () => {
          if (!stillCurrent()) return undefined;
          const notes = landedNotes(recovery.page);
          const found = recovery.store.recover
            ? await recovery.store.recover(recovery.page)
            : { drafts: await recovery.store.load(recovery.page), issues: [] };
          return { ...found, notes };
        })
        .then(async (result) => {
          if (!result) return undefined;
          const all = result.drafts;
          // What is wrong with the page's drafts is told on the page.
          return topicDrafts
            ? { ...result, all, drafts: await topicDrafts(all), issues: [] }
            : { ...result, all };
        })
        .then(
          (result) => {
            if (!result || !stillCurrent()) return;
            const offered = recovery.offers(result.drafts);
            void sweepLanded(recovery.store, recovery.page, result.all, result.notes).catch(
              () => {},
            );
            setOfferScope((previous) => {
              // With nothing to offer there is no offer, and nothing to draw.
              if (!previous || !sameDraftOffer(previous, recovery, ownerRoot))
                return offered.length || result.issues.length
                  ? { recovery, ownerRoot, issues: result.issues }
                  : undefined;
              const known = new Set(previous.issues.map(({ id }) => id));
              const added = result.issues.filter(({ id }) => !known.has(id));
              return added.length || previous.recovery !== recovery
                ? { recovery, ownerRoot, issues: [...previous.issues, ...added] }
                : previous;
            });
            setRestored((now) => (now.length || offered.length ? offered : now));
            const key = JSON.stringify(offered.map(({ generation }) => generation).sort());
            const previousOffer = offeredGenerations.current;
            offeredGenerations.current = { recovery, ownerRoot, key };
            if (previousOffer?.key === key && sameDraftOffer(previousOffer, recovery, ownerRoot))
              return;
            // What a reload offers, for a check that nothing landed comes back (#6749).
            window.dispatchEvent(
              new CustomEvent('colab:block-drafts-offered', { detail: { count: offered.length } }),
            );
          },
          () => {},
        );
    },
    [ownerRoot, ownerSession, recovery, setOfferScope, shared, topicDrafts],
  );
  useEffect(() => {
    let active = true;
    if (!recovery) offeredGenerations.current = undefined;
    if (!ownerRecoveryHeld) offer(() => active);
    return () => {
      active = false;
    };
  }, [offer, ownerRecoveryHeld, recovery]);
  useEffect(() => {
    if (!offerReady || !recovery || !offerScope?.issues.length) return;
    void recovery.store.markRecoveryIssuesSeen?.(recovery.page, offerScope.issues).catch(() => {});
  }, [offerReady, offerScope, recovery]);
  const send = useCallback(
    async (
      ops: BlockOp[],
      stored?: readonly StoredAttachment[],
      listing?: attachment.DocumentChange,
    ) => {
      if (!write && !held) throw new Error('Page editing unavailable');
      const files = pageFiles;
      if (listing && files?.changeWithBlocks)
        return (await resendStale(() => files.changeWithBlocks!(ops, listing))).seq;
      // A batch the page moved under is sent again as a new one (#6220); a batch that adds files
      // keeps its own recovery.
      if (!stored?.length) {
        // What is made while the page reconnects is refused before it comes here, but for typed text.
        // A change made before that waits behind another one, and for the page too (#9375).
        const waited = !live.current;
        const now =
          live.current ??
          (await new Promise<BlockWrite>((resume, reject) =>
            waiting.current.push({ resume, fail: () => reject(new SaveKept()) }),
          ));
        try {
          return (await resendStale(() => now(ops))).seq;
        } catch (error) {
          // Text kept while reconnecting that the page cannot take now (its block went meanwhile)
          // is offered back from the device store, never dropped.
          if (waited) offer();
          throw error;
        }
      }
      // The files join the page's list in the same batch as the blocks that show them (#6202).
      if (!pageFiles?.addToBlocks) throw new Error('Files are not available on this page.');
      return (await pageFiles.addToBlocks(stored, ops)).seq;
    },
    [write, held, pageFiles, offer],
  );
  const canComment = useRef(false);
  const listed = useRef(0);
  const files = useMemo<BlockFiles | undefined>(
    () =>
      pageFiles?.addToBlocks
        ? {
            count: () => listed.current,
            upload: (input: AttachmentInput) => uploadBlockFile(pageFiles, input),
          }
        : undefined,
    [pageFiles],
  );
  const openWhiteboard = useChatBoard();
  const blockEditing = useBlockEditing(
    records,
    send,
    seq,
    files,
    agents,
    mentionPages,
    recovery,
    binding?.blocksOver?.bind(binding),
    !write && held,
    !editable,
    canComment,
    onCopyBlockLink,
    binding?.texts,
    !!earlier,
    guest,
    binding?.inTopic,
    onOpenTopic,
    onArchiveTopic,
    pageId,
    binding?.pageHas,
    guest || !binding?.discussion?.attachments ? undefined : openWhiteboard,
  );
  const {
    tree,
    drafts,
    changeDraft,
    keepDraft,
    discardDraft,
    editing,
    focus,
    focusCell,
    cellKey,
    addRowTo,
    rowAction,
    columnAction,
    pasteUrl,
    setLink,
    pasteStructure,
    textFits,
    onFull,
    check,
    authoring,
    author,
    turning,
    turnedIntoQuestion,
    earlierOf,
    closeEarlier,
    agentOf,
    chooseAgent,
    closeAgent,
    restoreBlock,
    questionEdit,
    typed,
    flush,
    settle,
    stored,
    key,
    menu,
    pick,
    hover,
    closeMenu,
    selected,
    waiting: waitingEditor,
    selectionFocus,
    selectionStill,
    selectionRequest,
    selectForKeyboard,
    selectStop,
    selectRange,
    pageClipboard,
    endSelection,
    pageKey,
    toast,
    undo,
    blockMenu,
    canCopyBlockLink,
    act,
    move,
    openBlockMenu,
    insertAfter,
    insertFirst,
    openFirstPicker,
    failedFirstText,
    closeBlockMenu,
    hoverBlockMenu,
    attach,
    pageFiles: panelFiles,
    refuseFiles,
    uploads,
    choosing,
    mention,
    pickMention,
    hoverMention,
  } = blockEditing;
  settled.current = settle;
  const waitForVisit = usePendingVisit();
  // The guest router uses memory history, which has no browser unload event.
  useEffect(() => {
    if (!guest || !editable || !recovery) return;
    const ask = (event: BeforeUnloadEvent) => {
      if (recovery.unsafe()) event.preventDefault();
    };
    window.addEventListener('beforeunload', ask);
    return () => window.removeEventListener('beforeunload', ask);
  }, [guest, editable, recovery]);
  useBlocker({
    disabled: !editable,
    enableBeforeUnload: () => recovery?.unsafe() ?? false,
    shouldBlockFn: ({ current, next }) => {
      // A new order of the tabs or an open panel changes the address, not the page.
      if (next.pathname === current.pathname) return false;
      flush();
      if (!recovery?.unsafe()) return false;
      return waitForVisit(next, async () => {
        await recovery.waitForStorage();
        return recovery.unsafe() && !window.confirm(blockWords.blockEdit.leaveUnsaved);
      });
    },
  });
  useEffect(() => {
    const hidden = () => {
      if (document.visibilityState === 'hidden') flush();
    };
    const blur = (event: FocusEvent) => {
      if (event.target instanceof HTMLElement && event.target.isContentEditable) flush();
    };
    document.addEventListener('focusout', blur);
    document.addEventListener('visibilitychange', hidden);
    window.addEventListener('pagehide', flush);
    return () => {
      document.removeEventListener('focusout', blur);
      document.removeEventListener('visibilitychange', hidden);
      window.removeEventListener('pagehide', flush);
    };
  }, [flush]);
  const dismiss = useCallback(
    async (draft: BlockDraft) => {
      if (
        !offerReady ||
        !recovery ||
        recovery.store.recoveryOwner?.() !== ownerRoot ||
        (ownerRoot && !recovery.store.ownerDraftSession?.())
      )
        return;
      if (await recovery.store.clear(recovery.page, draft)) {
        setRestored((entries) => entries.filter((e) => e !== draft));
        setClearFailed((previous) => {
          const next = new Set(previous);
          next.delete(draft.target);
          return next;
        });
      } else {
        setClearFailed((previous) => new Set(previous).add(draft.target));
        setRecoveryError(blockWords.blockEdit.notApplied);
      }
    },
    [offerReady, ownerRoot, recovery],
  );
  const present = (draft: BlockDraft) => {
    if (!tree.holds(draft.id, draft.cell?.table)) return undefined;
    const block = tree.get(draft.id);
    return draft.cell ? block?.cells?.[draft.cell.column] : block?.text;
  };
  const busy = useRef(new Set<string>());
  const keep = async (draft: BlockDraft) => {
    if (
      !editable ||
      !offerReady ||
      !recovery ||
      recovery.store.recoveryOwner?.() !== ownerRoot ||
      (ownerRoot && !recovery.store.ownerDraftSession?.()) ||
      busy.current.has(draft.target)
    )
      return;
    busy.current.add(draft.target);
    try {
      if (!live.current) throw new SaveHeld();
      // Its block has left the topic: the draft waits on the page.
      if (topicDrafts && !(await topicDrafts([draft])).length) return;
      const current = present(draft);
      if (current === undefined || !heldByPage(draft, current)) {
        if (current === undefined) {
          await send([
            {
              op: 'insert',
              id: crypto.randomUUID(),
              parent: 'root',
              after: null,
              type: 'paragraph',
              text: draft.value,
            },
          ]);
        } else {
          const base = recoveryBase(draft, current);
          await send([
            draft.cell
              ? {
                  op: 'table',
                  id: draft.cell.table,
                  action: 'set-cell',
                  row: draft.id,
                  column: draft.cell.column,
                  base,
                  text: draft.value,
                  overlap: 'both',
                }
              : { op: 'text', id: draft.id, base, set: draft.value, overlap: 'both' },
          ]);
        }
      }
      await dismiss(draft);
    } catch (error) {
      setRecoveryError(
        error instanceof SaveHeld ? blockWords.blockEdit.held : blockWords.blockEdit.notApplied,
      );
    } finally {
      busy.current.delete(draft.target);
    }
  };
  const [recoveryError, setRecoveryError] = useState('');
  useEffect(() => {
    if (!offerReady) return;
    for (const draft of restored) {
      const block = records.find((b) => b.id === draft.id && !b.deleted);
      const shown = draft.cell ? block?.cells?.[draft.cell.column] : block?.text;
      if (block && heldByPage(draft, shown ?? '')) void dismiss(draft);
    }
  }, [offerReady, records, restored, dismiss]);
  useEffect(() => {
    if (!recovery || !restored.length) return;
    const heard = (event: StorageEvent) => {
      if (heardLanded(recovery.page, event)) setRestored((now) => restorable(recovery.page, now));
    };
    window.addEventListener('storage', heard);
    return () => window.removeEventListener('storage', heard);
  }, [recovery, restored]);
  useEffect(() => {
    if (!topicDrafts || !restored.length) return;
    let active = true;
    void topicDrafts(restored).then((own) => {
      if (active && own.length < restored.length) setRestored(own);
    });
    return () => void (active = false);
  }, [records, restored, topicDrafts]);
  useEffect(() => {
    onDrawn?.(tree.flat());
  }, [tree, onDrawn]);
  useEffect(() => () => onDrawn?.(undefined), [onDrawn]);
  useEffect(() => {
    onSettle?.(stored);
    return () => onSettle?.(undefined);
  }, [onSettle, stored]);
  useEffect(() => {
    onFiles?.(panelFiles);
    return () => onFiles?.(undefined);
  }, [onFiles, panelFiles]);
  const agentTopic = agentOf === undefined ? undefined : tree.get(agentOf);
  const earlierBlock = earlierOf === undefined ? undefined : tree.get(earlierOf);
  const page = (
    <StructuredPage
      pageId={pageId}
      restoredDepth={restoredDepth}
      anchorBlock={anchor.startsWith('block-') ? anchor.slice(6) : anchor}
      tree={tree}
      admittedBlocks={records}
      recoveryError={recoveryError}
      recoveryProblems={
        currentOffer ? [...new Set(offerScope?.issues.map(({ reason }) => reason))] : undefined
      }
      onDismissRecoveryProblems={() => {
        setOfferScope((previous) => previous && { ...previous, issues: [] });
      }}
      restored={
        currentOffer
          ? restored.filter((d) => {
              // The editor already offers it in its deleted block's place, or it has landed since.
              if (drafts.has(d.id) || !recovery?.offers([d]).length) return false;
              const shown = present(d);
              return clearFailed.has(d.target) || shown === undefined || !heldByPage(d, shown);
            })
          : []
      }
      onRestore={keep}
      onForget={dismiss}
      recoveryHeld={ownerRecoveryHeld || (currentOffer && !offerReady)}
      drafts={drafts}
      onDraftChange={changeDraft}
      onKeepDraft={keepDraft}
      onDiscardDraft={discardDraft}
      lockedBlocks={lockedBlocks}
      onLockedChange={onLockedChange}
      topicCodes={codes}
      onCopyTopicReference={onCopyTopicReference}
      canOpenTopic={!!onOpenTopic}
      onAnnotateBlock={onAnnotateBlock}
      onOpenAnnotation={onOpenAnnotation}
      editing={editing}
      onFocus={focus}
      onTyped={typed}
      onKey={key}
      onFocusCell={focusCell}
      onCellKey={cellKey}
      onAddRow={(table) => void addRowTo(table)}
      onRowAction={rowAction}
      onColumnAction={columnAction}
      onPasteUrl={pasteUrl}
      onSetLink={setLink}
      textFits={textFits}
      onFull={onFull}
      onPasteStructure={pasteStructure}
      onChecked={check}
      authoring={authoring}
      onAuthor={author}
      turning={turning}
      onTurnIntoQuestion={turnedIntoQuestion}
      onQuestionEdit={questionEdit}
      onLink={onLink}
      references={references}
      mountMockup={mountMockup}
      onTellDiagram={onTellDiagram}
      menu={menu}
      onPick={(entry) => void pick(entry)}
      onHover={hover}
      onCloseMenu={closeMenu}
      selected={selected}
      waiting={editable ? waitingEditor : undefined}
      selectionFocus={selectionFocus}
      selectionStill={selectionStill}
      selectionRequest={selectionRequest}
      onSelectBlock={write ? selectForKeyboard : undefined}
      onSelectStop={write ? selectStop : undefined}
      onSelectRange={write ? selectRange : undefined}
      onMarkLetters={endSelection}
      onPageClipboard={write ? pageClipboard : undefined}
      onPageKey={editable ? pageKey : undefined}
      toast={toast}
      onUndo={undo}
      blockMenu={blockMenu}
      onAction={act}
      onHoverAction={hoverBlockMenu}
      onCloseBlockMenu={closeBlockMenu}
      onOpenBlockMenu={openBlockMenu}
      onInsertAfter={insertAfter}
      onInsertFirst={insertFirst}
      onOpenFirstPicker={openFirstPicker}
      failedFirstText={failedFirstText}
      onMove={move}
      onAttach={files && ((picked, after) => void attach(picked, after))}
      onFilesRefused={refuseFiles}
      uploads={uploads}
      choosing={choosing}
      onDownloadFile={onDownloadFile}
      blockPageHref={blockPageHref}
      canCopyBlockLink={canCopyBlockLink}
      canArchiveTopic={!!onArchiveTopic}
      canChangeAgent={!!ask}
      hasEarlier={!!earlier}
      mention={mention}
      onPickMention={pickMention}
      onHoverMention={hoverMention}
      readonly={!editable}
      guest={guest}
      inTopic={binding?.inTopic}
    />
  );
  return (
    <>
      <ReadFacts annotatable={canComment} listed={listed} />
      {page}
      <LeftBlocks pageId={pageId} blocks={blockEditing} editable={editable} locked={lockedBlocks} />
      {earlier && earlierBlock && (
        <EarlierTextDialog block={earlierBlock} source={earlier} onClose={closeEarlier} />
      )}
      {ask && write && agentTopic && !agentTopic.deleted && (
        <TopicAgentDialog
          title={agentTopic.text?.trim() ?? ''}
          now={agentTopic.props.owner as TopicAgent | undefined}
          pageOwner={creator}
          agents={async () =>
            (await ask.destinations()).map((to) => ({ id: to.agent, name: to.agentName }))
          }
          onChoose={chooseAgent}
          onClose={closeAgent}
        />
      )}
      {earlier && removedOpen && (
        <RemovedBlocksDialog
          source={earlier}
          onRestore={restoreBlock}
          onClose={() => onCloseRemoved?.()}
        />
      )}
    </>
  );
}
