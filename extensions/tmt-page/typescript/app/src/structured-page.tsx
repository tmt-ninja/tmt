import { marksTyped } from './block-marks.js';
import { usePageFact } from './page-facts.js';
import type { RegisteredAgent } from './question-registry.js';
import { shallowSame, useSteady, useSteadyHandlers } from './steady.js';
import { markBlockArrival } from './reply-block-references.js';
import {
  FRAME_MARKER_GAP,
  FRAME_MARKER_LANE,
  FRAME_MARKER_TARGET,
  placeStructuredComments,
  type StructuredAnnotation,
} from './frame-geometry.js';
import { ticketLinks, type TicketLinks } from './ticket-links.js';
// The parts draw on the design system's UI layer (buttons, selects, chips), as the router's do.
import '@tmt/browser-ui/ui.css';
import { sectionProgress } from './section-view.js';
import {
  Component,
  createContext,
  Fragment,
  memo,
  useCallback,
  useContext,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type ComponentProps,
  type CSSProperties,
  type ClipboardEvent,
  type KeyboardEvent,
  type ReactNode,
  type RefObject,
} from 'react';
import { BrowserAction, BrowserIconAction, BrowserNotice } from '@tmt/browser-ui/react';
import { flushSync } from 'react-dom';
import { isTopic, topicMembers, topicOwner } from './topics.js';
import { WHITEBOARD } from './block-insert.js';
import {
  Archive,
  Bot,
  Copy,
  Ellipsis,
  MessageSquare,
  Plus,
  Presentation,
  TriangleAlert,
} from 'lucide-react';
import {
  Block,
  blockActions,
  nextBlockMenuItem,
  BlockDocument,
  BlockDropLine,
  BlockGhost,
  BlockHandle,
  BlockMenu,
  BlockMenuEmpty,
  BlockMenuFooter,
  BlockMenuGroup,
  BlockMenuSeparator,
  BlockKbd,
  BlockMenuItem,
  BlockToast,
  insertGroups,
  MarkedText,
  authoredPageViewRows,
  ConnectedWorkBundle,
  ChartBlock,
  type ChartBlockProps,
  MockupBlock,
  MockupLoading,
  PageView,
  QuestionBlock,
  WorkBundle,
  Callout,
  calloutLabels,
  CardBlock,
  CodeTextBlock,
  DividerBlock,
  HeadingBlock,
  ListItemBlock,
  QuoteBlock,
  TableBlock,
  TextBlock,
  TodoBlock,
  type BlockKind,
  type CalloutTone,
} from '@tmt/browser-ui/blocks';
import {
  type BlockRecord,
  PAGE_PARENT,
  type TableColumn,
  type TableColumnEdit,
  type TableRowAction,
  newColumnId,
  ROW_TYPE,
  tableColumns,
  TEXT_TYPES,
} from './block-model.js';
import { blockNode, LATER, useLaterBlocks, type LaterBlocks } from './later-blocks.js';
import { PageMenu } from './page-menu.js';
import { indentOf, listNumbers, type QuestionDraft, type QuestionEdit } from './block-ops.js';
import { mockupStarts } from './mockup-start-queue.js';
import { mockupLayout, mockupScreens, pageViewSpec, workBundleProps } from './block-parts.js';
import {
  blockQuestion,
  renderedDescription,
  QuestionEditor,
  StructuredQuestion,
  useQuestionPage,
  TurnIntoQuestion,
} from './structured-question.js';
import { blockAnswerChoices } from './question-form.js';
import { ParentPageView } from './parent-page-view.js';
import { BlockImages, StructuredImages } from './block-images.js';
import type { Theme } from './theme.js';
import { Button, Input } from '@tmt/browser-ui/ui';
import { BLOCK_CELL_BYTES, richType } from './blocks.js';
import { drawnText } from './block-caret.js';
import { BlockTextEditor, type BlockTextEditorProps, type TextRange } from './block-text-editor.js';
import type { BlockTree } from './block-tree.js';
import { text as strings } from './strings.js';
import { blockWords } from './block-strings.js';
import { clearRecentUpdate, markRecentUpdate } from './recent-update.js';
import { DiagramBlock } from './diagram-block.js';
import type { DropTarget } from './block-drop.js';
import { type Drag, useBlockDrag } from './use-block-drag.js';
import { ownPress, useBlockRange } from './use-block-range.js';
import {
  BLOCK_MENU_ACTIONS,
  blockMenuActions,
  mayBeTopic,
  coarsePointer,
  focusWaiting,
  inWaiting,
  type WaitingEditor,
  guestMay,
  type GuestMay,
  type BlockMenuAction,
  type BlockUpload,
  type DeleteToast,
  type InsertMenu,
  type MentionMenu,
} from './use-block-editing.js';

/** The catalog row of each insert entry, for its icon and description. */
const INSERT_ROWS = new Map(
  insertGroups.flatMap((group) => group.items.map((item) => [item.id, item] as const)),
);
/** The same for the page's own row. */
const WHITEBOARD_ROW = { icon: <Presentation />, description: strings.whiteboardRow };

/** The design system's look for each block type the editor draws so far (#6005 step 1). */
const KIND: Partial<Record<BlockRecord['type'], BlockKind>> = {
  paragraph: 'text',
  quote: 'quote',
  divider: 'divider',
  heading: 'heading',
  list: 'list-item',
  todo: 'todo',
  card: 'card',
  callout: 'callout',
  question: 'question',
  code: 'code',
  table: 'table',
  mockup: 'mockup',
};

/** Keys that scroll the page while blocks are selected. */
const SCROLL_KEYS: ReadonlySet<string> = new Set([' ', 'PageUp', 'PageDown', 'Home', 'End']);

/** Blocks that draw a surface over their whole box: a selection is tinted over it (#9057). A card
 * and a picture have theirs further in. */
const SURFACE: ReadonlySet<BlockRecord['type']> = new Set([
  'callout',
  'question',
  'code',
  'mockup',
  'chart',
  'diagram',
  'work-bundle',
  'page-view',
]);

/** What the page shows a block as, for assistive technology: its type and opening text. A topic
 * says so (#7243), since its visible chip is hidden from the group's reading. */
export function blockLabel(block: BlockRecord): string {
  const opening = (block.text ?? '').trim().slice(0, 40);
  const kind = isTopic(block) ? 'topic' : block.type;
  return opening ? `${kind}: ${opening}` : kind;
}

type RecoveryDraft = import('./block-drafts.js').BlockDraft;
function RecoveryNotice({
  draft,
  missing,
  props,
}: {
  draft: RecoveryDraft;
  missing: boolean;
  props: Pick<StructuredPageProps, 'onRestore' | 'onForget' | 'recoveryHeld' | 'readonly'>;
}) {
  return (
    <div className="deleted-draft-notice">
      <BrowserNotice
        tone="waiting"
        variant="tinted"
        announcement="status"
        mark={<TriangleAlert size="1em" />}
        stateLabel={
          props.readonly
            ? strings.unsentDraft
            : missing
              ? strings.blockDelete.draft
              : blockWords.blockEdit.restored
        }
        body={draft.value || '“”'}
        actions={
          // The page takes no text now, and this is kept: it can only be copied.
          props.readonly ? (
            <BrowserAction
              type="button"
              variant="secondary"
              presentation="compact"
              label={strings.copyDraft}
              onActivate={() => void navigator.clipboard.writeText(draft.value).catch(() => {})}
            />
          ) : (
            <>
              <BrowserAction
                type="button"
                variant="primary"
                presentation="compact"
                label={missing ? strings.blockDelete.keep : blockWords.blockEdit.keepRestored}
                disabled={props.recoveryHeld}
                onActivate={() => props.onRestore?.(draft)}
              />
              <BrowserAction
                type="button"
                variant="text"
                presentation="compact"
                label={strings.blockDelete.discard}
                disabled={props.recoveryHeld}
                onActivate={() => props.onForget?.(draft)}
              />
            </>
          )
        }
      />
    </div>
  );
}
export interface StructuredPageProps {
  /** The page, for how it was left. */
  pageId?: string;
  /** How deep Back, Forward or a reload opens the page. */
  restoredDepth?: number;
  restored?: readonly RecoveryDraft[];
  onRestore?(draft: RecoveryDraft): void;
  onForget?(draft: RecoveryDraft): void;
  recoveryError?: string;
  recoveryHeld?: boolean;
  recoveryProblems?: readonly (keyof typeof blockWords.blockDraftRecoveryProblems)[];
  onDismissRecoveryProblems?(): void;
  tree: BlockTree;
  admittedBlocks?: readonly BlockRecord[];
  drafts?: ReadonlyMap<string, { editing: NonNullable<StructuredPageProps['editing']> }>;
  onDraftChange?(id: string, text: string, caret: number): void;
  onKeepDraft?(id: string): void;
  onDiscardDraft?(id: string): void;
  /** Blocks an agent has locked: the lock layer marks their updates (#8722). */
  lockedBlocks?: ReadonlySet<string>;
  /** Someone else changed a locked block, or a block inside it. */
  onLockedChange?(block: string, locked: string): void;
  /** `whole` when no text in the block was selected: the block itself is annotated. Offered while
   * the page's facts say `annotatable`. */
  onAnnotateBlock?(text: string | undefined, block: HTMLElement, whole: boolean): void;
  onOpenAnnotation?(id: string): void;
  /** The focused text block's (or table cell's, by row and `column`) text while it is edited, and
   * where its caret goes on a page change. */
  editing?: {
    id: string;
    column?: string;
    text: string;
    caret: number;
    version: number;
    from?: string;
    follows?: boolean;
    draw?: BlockTextEditorProps['draw'];
    first?: BlockTextEditorProps['first'];
  };
  /** The person focused a text block. */
  /** A click starts editing a text block, with the caret at `at` (a scalar offset) when the click
   * landed on its text, else at its end. */
  onFocus?(id: string, at?: number): void;
  /** Typing in the focused block. */
  onTyped?(id: string, text: string, caret: number): void;
  /** A key in the focused block (Enter, Backspace at its start, a format key); true when the page
   * took it. */
  onKey?(id: string, event: KeyboardEvent, text: string, caret: number, range: TextRange): boolean;
  /** The person focused a table's cell, by its row and column. */
  onFocusCell?(table: string, row: string, column: string): void;
  /** A key in the focused cell (Tab, Shift+Tab, Esc); true when the page took it. */
  textFits?(value: string): boolean;
  onFull?(cell?: boolean): void;
  onCellKey?(event: KeyboardEvent, text: string, caret: number, range: TextRange): boolean;
  /** An empty table's Add a row. */
  onAddRow?(table: string): void;
  /** A row menu's choice: a new row above or below, or the row removed. */
  onRowAction?(table: string, row: string, action: TableRowAction): void;
  /** A column menu's choice: a column added, renamed, moved or removed. */
  onColumnAction?(table: string, edit: TableColumnEdit): void;
  /** Renders a mockup's page source in the sandboxed render frame inside `host` (the router's
   * renderer, with HTML pages' admission); absent draws the mockup unavailable. */
  mountMockup?: MountMockup;
  /** Offered while the page's facts say `diagramTell`. */
  onTellDiagram?(id: string, message: string, trigger: HTMLElement): void;
  /** A to-do's checkbox was ticked or cleared. */
  onChecked?(id: string, checked: boolean): void;
  /** The question block whose editor is open (#6194). */
  authoring?: string;
  /** The text block whose Turn into question… editor is open (#7452). */
  turning?: string;
  /** That editor closes: with the question on Done, else with nothing, and nothing changes. */
  onTurnIntoQuestion?(id: string, draft?: QuestionDraft): void;
  /** An edit in the open question editor. */
  /** Resolves `false` when the serve refused the edit. */
  onQuestionEdit?(id: string, edit: QuestionEdit): Promise<boolean>;
  /** A question's editor opens, or closes (`undefined`). */
  onAuthor?(id: string | undefined): void;
  /** A link in a block was activated (a click at rest, ⌘-click while typing): the page's trusted
   * open path decides, as for any page link. */
  onLink?(href: string, newTab: boolean): void;
  references?: TicketLinks;
  /** A URL pasted over a selected range of the focused block; true when the page linked it. */
  onPasteUrl?(id: string, url: string, text: string, range: TextRange): boolean;
  /** The link popover's Apply (a URL) or Remove link (`null`) on a range of the focused block. */
  onSetLink?(id: string, url: string | null, text: string, range: TextRange): boolean;
  /** Text or HTML pasted into the focused block; true when the page made blocks of it (#6742). */
  onPasteStructure?(
    id: string,
    html: string,
    plain: string,
    text: string,
    range: TextRange,
  ): boolean;
  /** No editing at all: a reader, or a page this device may not change. */
  readonly?: boolean;
  /** The page is shared with this person, who edits it as a guest (#8764): no other pages,
   * and some blocks only move (`guestMay`). */
  guest?: boolean;
  /** These are the blocks of one topic, opened on its own (#9479). */
  inTopic?: boolean;
  /** The insert menu open under the focused block. */
  menu?: InsertMenu;
  /** An insert entry was chosen, or the pointer is over one. */
  onPick?(entry: string): void;
  onHover?(entry: string): void;
  /** The phone sheet's scrim was tapped: the menu closes and the typed text stays. */
  onCloseMenu?(): void;
  /** The selected blocks, and the one keyboard focus sits on. */
  selected?: readonly string[];
  selectionFocus?: string;
  /** The editor that waits for typing over the selected blocks. */
  waiting?: WaitingEditor;
  /** The selection moved without moving the page. */
  selectionStill?: boolean;
  onSelectBlock?(id: string): void;
  /** A click on a block without a text of its own, at this x. */
  onSelectStop?(id: string, x: number): void;
  /** Select whole blocks to `focus`, from `anchor` or where the person is; false when nowhere. */
  onSelectRange?(focus: string, anchor?: string): boolean;
  /** Letters were marked in a block: blocks that were selected are not any more (#9057). */
  onMarkLetters?(): void;
  /** Copy, cut or paste for the selected blocks; true when the page did it. */
  onPageClipboard?(event: ClipboardEvent): boolean;
  /** Changes only when something selects a block on purpose (a menu action, a key, a click), not
   * on a render the page's other changes cause. */
  selectionRequest?: object;
  /** A key on the page outside a block's editor (Delete, arrows, ⌘Z); true when taken. */
  onPageKey?(event: KeyboardEvent): boolean;
  /** The status line after a delete, and its Undo. */
  toast?: DeleteToast;
  onUndo?(): void;
  /** The block menu open on a block, its active action, and what it does. */
  blockMenu?: { id: string; active?: string; list?: 'turn-into' };
  onAction?(action: BlockMenuAction, id: string): void;
  onHoverAction?(action: string): void;
  onCloseBlockMenu?(): void;
  /** The handle: ⋯ opens the block menu, ＋ the insert menu after the block, and the grip drags. */
  onOpenBlockMenu?(id: string): void;
  onInsertAfter?(id: string): void;
  /** The first typed text or insert gesture creates the first paragraph. */
  onInsertFirst?(text: string): Promise<boolean>;
  onOpenFirstPicker?(): void;
  /** Text from a refused first insert, kept so it can be retried. */
  failedFirstText?: string;
  onMove?(id: string, target: DropTarget): void;
  /** The @ menu open in the focused block (#6203), and its choice and pointer. */
  mention?: MentionMenu;
  onPickMention?(entry: string): void;
  onHoverMention?(entry: string): void;
  /** Where a mark naming a block on another page points (#6208); it opens through `onLink`. */
  blockPageHref?(page: string, block: string): string;
  canCopyBlockLink?(id: string): boolean;
  /** The topic menu offers Archive. */
  canArchiveTopic?: boolean;
  /** Whether a topic can be given another agent. */
  canChangeAgent?: boolean;
  /** The block menu offers what a text block said before (#8101). */
  hasEarlier?: boolean;
  topicCodes?: ReadonlyMap<string, string>;
  onCopyTopicReference?(id: string): void;
  /** The menu of a topic opens it on its own (#9479). */
  canOpenTopic?: boolean;
  anchorBlock?: string;
  /** Files dropped or pasted on the page, after the block they landed on (#6202). */
  onAttach?(files: File[], after?: string): void;
  /** Files reached a page that cannot take them now (no file access, or read only): the page says
   * so instead of losing them silently (#6274). */
  onFilesRefused?(): void;
  /** The file blocks this tab is adding, drawn as their upload tile. */
  uploads?: ReadonlyMap<string, BlockUpload>;
  /** "Image or file" was chosen in the insert menu: the file picker opens once per `id`. */
  choosing?: { after?: string; id: number };
  /** Download a file card's file through the page's confirmed download path (#6202). */
  onDownloadFile?(attachmentId: string): void;
}

/** The files a drop or paste carries; none when it carries only text. */
const carried = (data: DataTransfer | null): File[] => (data ? [...data.files] : []);
/** The innermost block an event landed on. */
const landedOn = (target: EventTarget | null) =>
  target instanceof Element
    ? target.closest<HTMLElement>('[data-block-id]')?.dataset.blockId
    : undefined;

/** A key that types into a block, as opposed to a modifier held for a click (⌘-click a link). */
const typesInto = (event: React.KeyboardEvent) =>
  !['Shift', 'Control', 'Alt', 'Meta'].includes(event.key) &&
  event.target instanceof HTMLElement &&
  (event.target.isContentEditable || event.target.matches('input, textarea'));

/** What the blocks call from events. The rest of the page's functions are asked while drawing. */
const BLOCK_HANDLERS = [
  'onAction',
  'onAddRow',
  'onAuthor',
  'onCellKey',
  'onChecked',
  'onCloseBlockMenu',
  'onCloseMenu',
  'onColumnAction',
  'canOpenTopic',
  'onCopyTopicReference',
  'onDiscardDraft',
  'onDownloadFile',
  'onDraftChange',
  'onFocus',
  'onFocusCell',
  'onForget',
  'onFull',
  'onHover',
  'onHoverAction',
  'onHoverMention',
  'onInsertAfter',
  'onKeepDraft',
  'onKey',
  'onLink',
  'onOpenAnnotation',
  'onOpenBlockMenu',
  'onPasteStructure',
  'onPasteUrl',
  'onPick',
  'onPickMention',
  'onQuestionEdit',
  'onRestore',
  'onRowAction',
  'onSelectBlock',
  'onSelectStop',
  'onSetLink',
  'onTellDiagram',
  'onTurnIntoQuestion',
  'onTyped',
  'textFits',
] as const satisfies readonly (keyof StructuredPageProps)[];

/** What every block may need and no single block changes: it lasts while nothing in it differs. */
type BlockPage = Pick<
  StructuredPageProps,
  | (typeof BLOCK_HANDLERS)[number]
  | 'blockPageHref'
  | 'canArchiveTopic'
  | 'canChangeAgent'
  | 'drafts'
  | 'guest'
  | 'hasEarlier'
  | 'inTopic'
  | 'mountMockup'
  | 'readonly'
  | 'recoveryHeld'
  | 'references'
  | 'topicCodes'
  | 'uploads'
> &
  Pick<Pointer, 'startDrag' | 'wasDrag' | 'focus'> & {
    /** Every block shows its comment button: a narrow page that takes comments only. */
    commentsShown: boolean;
    /** From one block's comment button to the next block's (1) or the one before (-1). */
    onCommentStep(from: string, by: 1 | -1): void;
  };

/** What is on one block at a time, or on a few. A block is handed only what is on it or inside it
 * (`stateIn`), so a key, a menu or the pointer draws that block and leaves the others (#9184). */
type BlockState = Pick<
  StructuredPageProps,
  | 'authoring'
  | 'blockMenu'
  | 'canCopyBlockLink'
  | 'editing'
  | 'mention'
  | 'menu'
  | 'restored'
  | 'selected'
  | 'selectionFocus'
  | 'selectionStill'
  | 'turning'
  | 'waiting'
> &
  Pick<Pointer, 'hovered' | 'drag'> & {
    /** The block whose comment button Tab reaches: the page has one, not one for each block. */
    commentStop?: string;
    /** The block an arrow key takes the button from, until the next one has the focus. */
    commentFrom?: string;
  };

function stateIn(state: BlockState, tree: BlockTree, block: string): BlockState {
  const inside = (id: string | undefined) => {
    if (id === undefined) return false;
    const found = tree.get(id);
    return tree.within(found?.type === 'row' ? found.parent : id, block);
  };
  const on = <T extends { id: string }>(value: T | undefined) =>
    inside(value?.id) ? value : undefined;
  const at = (id: string | undefined) => (inside(id) ? id : undefined);
  const restored = state.restored?.filter((draft) => inside(draft.cell?.table ?? draft.id));
  return {
    authoring: at(state.authoring),
    blockMenu: on(state.blockMenu),
    // Which blocks have a link changes with the page; only an open menu asks.
    canCopyBlockLink: on(state.blockMenu) && state.canCopyBlockLink,
    commentStop: at(state.commentStop),
    commentFrom: at(state.commentFrom),
    drag: state.drag,
    editing: on(state.editing),
    hovered: at(state.hovered),
    mention: on(state.mention),
    menu: on(state.menu),
    restored: restored?.length ? restored : undefined,
    selected: state.selected?.some(inside) ? state.selected : undefined,
    selectionFocus: at(state.selectionFocus),
    selectionStill: inside(state.selectionFocus) && state.selectionStill,
    turning: at(state.turning),
    // A selected block leaves the focus to it, and a card draws it after a block inside.
    waiting:
      inside(state.selectionFocus) || inside(state.waiting?.after) ? state.waiting : undefined,
  };
}

/** The page's pointer state that the blocks draw: the hovered block and a drag in progress. */
interface Pointer {
  hovered?: string;
  drag?: Drag;
  startDrag(id: string, event: React.PointerEvent<HTMLButtonElement>): void;
  wasDrag(): boolean;
  /** Whether a redraw may focus the selected block (#6611). */
  focus: FocusRestore;
}

/** A selected block focuses itself once, on the local selection, and again on a redraw only when
 * the person's focus was in the page's blocks just before it: a remounted block lost it under the
 * caret. That second focus never scrolls the page. Focus the person put anywhere else (Chat, a
 * reply, the empty page) stays there. */
interface FocusRestore {
  /** The selected block that has already been focused. */
  applied?: string;
  /** The person's last focus or press was inside the page's blocks. */
  inBlocks: boolean;
}

type ReadingProps = Pick<StructuredPageProps, 'tree' | 'admittedBlocks'> & {
  later: LaterBlocks['ids'];
  root: RefObject<HTMLDivElement | null>;
};
type ReadingAnchor = { block: HTMLElement; top: number };

// Take the snapshot before React inserts siblings. Measuring in a layout effect alone
// would already see the new positions. Local optimistic inserts are in the prior tree.
class ReadingPosition extends Component<ReadingProps, object, ReadingAnchor | null> {
  getSnapshotBeforeUpdate(previous: ReadingProps): ReadingAnchor | null {
    const { admittedBlocks: next, root, later } = this.props;
    const prior = previous.admittedBlocks;
    if (!root.current || !window.scrollY) return null;
    // Blocks whose turn came take the place of their room, which may be of another height.
    const turned = later !== previous.later;
    const added =
      !!next &&
      !!prior &&
      next.length > prior.length &&
      next.some((record) => !record.deleted && !previous.tree.get(record.id));
    if (!turned && !added) return null;
    for (const block of root.current.querySelectorAll<HTMLElement>('[data-block-id]')) {
      const { top, bottom } = block.getBoundingClientRect();
      if (top >= window.innerHeight) break;
      if (bottom > 0) return { block, top };
    }
    return null;
  }

  componentDidUpdate(_previous: ReadingProps, _state: object, anchor?: ReadingAnchor | null) {
    if (!anchor?.block.isConnected) return;
    // The browser may already have compensated. Only correct the remaining displacement.
    const delta = anchor.block.getBoundingClientRect().top - anchor.top;
    if (delta) window.scrollBy({ top: delta, behavior: 'instant' });
  }

  render() {
    return null;
  }
}

/**
 * A structured page drawn from its block tree with the design system's block parts (#6005). Every
 * block draws as static content except the focused text block, which holds the one editor.
 */
export function StructuredPage(props: StructuredPageProps) {
  const root = useRef<HTMLDivElement>(null);
  const later = useLaterBlocks(root, props.tree, props.pageId, {
    block: props.anchorBlock,
    depth: props.restoredDepth,
  });
  const rootElement = useCallback(() => root.current, []);
  // Compare each incoming projection with what this tab already drew, including its
  // optimistic writes. A local acknowledgement must not look like another edit.
  const previous = useRef({
    records: props.admittedBlocks,
    tree: props.tree,
    locked: props.lockedBlocks,
  });
  // Before the paint, so the lock's region already holds what this change added to it.
  useLayoutEffect(() => {
    const before = previous.current;
    const records = props.admittedBlocks;
    const locked = props.lockedBlocks;
    previous.current = { records, tree: props.tree, locked };
    if (!records || !before.records || records === before.records || !root.current) return;
    const changed = new Set<string>();
    for (const next of records) {
      if (next.deleted) continue;
      const prior = before.tree.get(next.id);
      if (next === prior) continue;
      if (
        prior &&
        next.type === prior.type &&
        next.parent === prior.parent &&
        next.pos === prior.pos &&
        next.text === prior.text &&
        !prior.deleted &&
        JSON.stringify(next.props) === JSON.stringify(prior.props) &&
        JSON.stringify(next.marks) === JSON.stringify(prior.marks) &&
        JSON.stringify(next.cells) === JSON.stringify(prior.cells) &&
        JSON.stringify(next.cellMarks) === JSON.stringify(prior.cellMarks)
      )
        continue;
      changed.add(next.cells ? next.parent : next.id);
    }
    if (!changed.size) return;
    // A change and its release can arrive together, so the lock just before counts too.
    const holds = (id: string) => locked?.has(id) || before.locked?.has(id);
    const within = (block: Element | null | undefined) =>
      block?.closest<HTMLElement>('[data-block-id]') ?? undefined;
    const all = [...root.current.querySelectorAll<HTMLElement>('[data-block-id]')];
    const siblings = Map.groupBy(all, (block) => within(block.parentElement));
    for (const block of all) {
      const id = block.dataset.blockId!;
      if (!changed.has(id)) continue;
      let holder: HTMLElement | undefined = block;
      while (holder && !holds(holder.dataset.blockId!)) holder = within(holder.parentElement);
      // An agent locks the block it puts new ones next to: they are part of the same work (#8818).
      if (!holder && !before.tree.get(id)) {
        const row = siblings.get(within(block.parentElement))!;
        for (const step of [-1, 1]) {
          let at = row.indexOf(block) + step;
          while (row[at] && !before.tree.get(row[at]!.dataset.blockId!)) at += step;
          if (row[at] && holds(row[at]!.dataset.blockId!)) holder ??= row[at];
        }
      }
      if (holder) props.onLockedChange?.(id, holder.dataset.blockId!);
      // An archived topic's line says itself when that was.
      else if (props.tree.get(id)?.props.archived !== undefined) clearRecentUpdate(block);
      else markRecentUpdate(block);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [props.admittedBlocks, props.tree, props.lockedBlocks]);
  // From the lock on, the agent's region speaks for its blocks; a mark from just before goes (#8818).
  useLayoutEffect(() => {
    if (!props.lockedBlocks?.size) return;
    for (const block of root.current?.querySelectorAll<HTMLElement>('[data-recent-update]') ?? []) {
      let at: HTMLElement | null | undefined = block;
      while (at && !props.lockedBlocks.has(at.dataset.blockId!))
        at = at.parentElement?.closest<HTMLElement>('[data-block-id]');
      if (at) clearRecentUpdate(block);
    }
  }, [props.lockedBlocks]);
  // The page's topics that are still marked H2s (#7243); a topic block draws its own surface.
  const topics = props.tree
    .children(PAGE_PARENT)
    .filter((block) => block.type === 'heading' && isTopic(block))
    .map((block) => block.id);
  const anchor = props.anchorBlock;
  const jumpedToAnchor = useRef(false);
  useEffect(() => {
    jumpedToAnchor.current = false;
  }, [anchor]);
  useEffect(() => {
    // The first measurement resizes the undrawn space above a deep link before paint.
    // Scroll only once that space has its measured height.
    if (!anchor || jumpedToAnchor.current || !later.measured) return;
    const block = props.tree.get(anchor);
    if (!block || block.deleted || block.type === 'row') return;
    const target = blockNode(root.current, anchor);
    // During a same-tab navigation the anchor can arrive before the new page's blocks.
    if (!target) return;
    jumpedToAnchor.current = true;
    target.scrollIntoView({ block: 'start' });
    markBlockArrival(target);
  }, [anchor, props.tree, later.measured]);
  const [hovered, setHovered] = useState<string>();
  // The last block the pointer entered: typing hides its handle, and the next move shows it again.
  const entered = useRef<string>(undefined);
  const enter = (block: HTMLElement) => {
    entered.current = block.dataset.blockId;
    setHovered(entered.current);
  };
  // Whether the last press was a finger's: Safari's click does not tell.
  const touched = useRef(false);
  const drop = useCallback(
    (id: string, target: DropTarget) => props.onMove?.(id, target),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [props.onMove],
  );
  // The block that had the focus or a click last, else the first one. A screen reader reads on
  // without moving the focus: its click on a block brings the button there.
  const [stop, setStop] = useState<{ at?: string; from?: string }>({});
  const commentStop =
    stop.at !== undefined && props.tree.visible(stop.at)
      ? stop.at
      : props.tree.children(PAGE_PARENT)[0]?.id;
  const commentStopAt = ({ target }: { target: EventTarget }) => {
    const block = (target as Element).closest<HTMLElement>('[data-block-id]');
    const at = block?.dataset.blockId;
    if (at) setStop((now) => (now.at === at && !now.from ? now : { at }));
  };
  const onCommentStep = useCallback((from: string, by: 1 | -1) => {
    const blocks = [
      ...(root.current?.querySelectorAll<HTMLElement>(
        '[data-block-id]:not([data-deleted-draft])',
      ) ?? []),
    ];
    const next = blocks[blocks.findIndex((block) => block.dataset.blockId === from) + by];
    if (!next) return;
    // The button it comes from goes only once the next one has the focus: with the focus nowhere,
    // a selected block would take it.
    flushSync(() => setStop({ at: next.dataset.blockId, from }));
    next.querySelector<HTMLElement>(':scope > .structured-comment-action button')?.focus();
  }, []);
  const { drag, start, wasDrag } = useBlockDrag(props.tree, () => root.current, drop);
  const range = useBlockRange(rootElement, props.onSelectRange, props.onMarkLetters, focusWaiting);
  // A block selected on purpose from its own handle (the ⋯ menu's items keep focus on the handle)
  // takes keyboard focus. Only a new request does: a handle a person tabbed to keeps focus while
  // the page redraws (#6221).
  useEffect(() => {
    const id = props.selectionFocus;
    if (!props.selectionRequest || !id) return;
    const node = root.current?.querySelector<HTMLElement>(`[data-block-id="${CSS.escape(id)}"]`);
    const active = document.activeElement;
    if (node && active && node.contains(active) && active.closest('[data-slot="block-handle"]'))
      node.focus();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [props.selectionRequest]);
  // The insert menu's "Image or file" opens the device's file picker while the key or click that
  // chose it still counts as the person's gesture.
  const picker = useRef<HTMLInputElement>(null);
  const choosing = props.choosing;
  const chosenAfter = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (!choosing || !picker.current) return;
    chosenAfter.current = choosing.after;
    picker.current.value = '';
    picker.current.click();
  }, [choosing]);
  const focus = useRef<FocusRestore>({ inBlocks: false }).current;
  useEffect(() => {
    const note = (event: Event) => {
      const target = event.target;
      focus.inBlocks =
        target instanceof Element &&
        !!root.current?.contains(target) &&
        !!target.closest('[data-block-id], [data-waiting]');
    };
    document.addEventListener('focusin', note, true);
    document.addEventListener('pointerdown', note, true);
    return () => {
      document.removeEventListener('focusin', note, true);
      document.removeEventListener('pointerdown', note, true);
    };
  }, [focus]);
  const waiting = useRef(props.waiting);
  waiting.current = props.waiting;
  // The input method's list opens at the editor that waits: beside the first selected block, but in
  // the window, so that the focus does not move the page.
  const after = props.waiting?.after;
  const count = props.waiting?.count;
  useLayoutEffect(() => {
    const page = root.current;
    if (!page || after === undefined) return;
    const first = page.querySelector(`[data-block-id="${CSS.escape(after)}"]`);
    if (!first) return;
    const { left, top } = first.getBoundingClientRect();
    const within = (at: number, size: number) => `${Math.max(0, Math.min(at, size - 40))}px`;
    page.style.setProperty('--waiting-left', within(left, innerWidth));
    page.style.setProperty('--waiting-top', within(top, innerHeight));
  }, [after, count]);
  // Heard on the way down: at a composition's start the editor puts a character of its own first,
  // and React hears of it only after that.
  useEffect(() => {
    const page = root.current;
    const started = (event: Event) => {
      if (inWaiting(event.target)) waiting.current?.onCompose(waiting.current.id);
    };
    page?.addEventListener('compositionstart', started, true);
    return () => page?.removeEventListener('compositionstart', started, true);
  }, []);
  if (!props.selectionFocus) focus.applied = undefined;
  // Blocks that go away with the focus and leave none selected (a whole page was cut) leave it to
  // the page, so undo and paste still have where to go (#9057).
  useLayoutEffect(() => {
    const page = root.current;
    const active = document.activeElement;
    // The editor that waits lost the focus to a redraw (its place is after another block now).
    if (props.waiting && focus.inBlocks && active === document.body) focusWaiting(page);
    if (!page || props.selectionFocus || props.editing || !focus.inBlocks) return;
    if (active && active !== document.body) return;
    page.tabIndex = -1;
    page.focus({ preventScroll: true });
    // A caret left by an editor that went away would take the paste.
    getSelection()?.removeAllRanges();
    page.addEventListener('blur', () => page.removeAttribute('tabindex'), { once: true });
  });
  const act = (action: BlockMenuAction, id: string) => {
    if (action !== 'comment') {
      props.onAction?.(action, id);
      return;
    }
    const node = root.current?.querySelector<HTMLElement>(`[data-block-id="${CSS.escape(id)}"]`);
    const record = props.tree.get(id);
    if (!node || !record || props.drafts?.has(id) || !props.onAnnotateBlock) return;
    props.onCloseBlockMenu?.();
    props.onAnnotateBlock(record.text?.trim() || undefined, node, true);
  };
  const narrow = useNarrow(NARROW);
  const commentsShown = useNarrow(COMMENTS_SHOWN) && !!props.readonly;
  const pageKey = (event: KeyboardEvent<HTMLElement>) => {
    if ((event.target as HTMLElement).closest('[data-deleted-draft]')) return;
    // The input method's own key, also the one that starts a composition.
    if (inWaiting(event.target) && (event.nativeEvent.isComposing || event.keyCode === 229)) return;
    if (typesInto(event)) setHovered(undefined);
    if (event.key === 'Enter' && props.blockMenu?.active === 'comment') {
      event.preventDefault();
      act('comment', props.blockMenu.id);
      return;
    }
    if (props.onPageKey?.(event)) event.preventDefault();
  };
  const pageClipboard = (event: ClipboardEvent<HTMLElement>) => {
    if (props.onPageClipboard?.(event)) event.preventDefault();
  };
  // The editor that waits only takes typing. What else reaches it is the page's, before the editor
  // hears of it.
  // Zhuyin ends a composition at Escape with its letters, and the same press comes once more after
  // that. It is given up here too: the letters go, and the press ends nothing else.
  const escaped = useRef<'composing' | 'ended'>(undefined);
  const waitingKey = (event: KeyboardEvent<HTMLElement>) => {
    const again = escaped.current === 'ended' && event.key === 'Escape';
    const composing = event.nativeEvent.isComposing || event.keyCode === 229;
    escaped.current = composing && event.key === 'Escape' ? 'composing' : undefined;
    if (again && !composing) {
      event.preventDefault();
      event.stopPropagation();
      return;
    }
    if (!inWaiting(event.target) || composing) return;
    pageKey(event);
    const command = event.altKey || event.ctrlKey || event.metaKey;
    const typing = !command && [...event.key].length === 1 && event.key !== ' ';
    if (typing && !event.defaultPrevented) return;
    event.stopPropagation();
    if (event.key === 'Enter') event.preventDefault();
    if (event.defaultPrevented || command || !SCROLL_KEYS.has(event.key)) return;
    // The browser scrolls the page for a key on a block, not for one in an editor.
    const page = event.currentTarget;
    const id = props.selectionFocus;
    if (id === undefined) return;
    page
      .querySelector<HTMLElement>(`[data-block-id="${CSS.escape(id)}"]`)
      ?.focus({ preventScroll: true });
    document.addEventListener('keyup', () => focusWaiting(page), { once: true });
  };
  const waitingClipboard = (event: ClipboardEvent<HTMLElement>) => {
    if (!inWaiting(event.target)) return;
    pageClipboard(event);
    event.preventDefault();
    event.stopPropagation();
  };
  const handled = useSteadyHandlers({ ...props, onAction: act }, BLOCK_HANDLERS);
  const page: BlockPage = useSteady(
    {
      ...(Object.fromEntries(BLOCK_HANDLERS.map((name) => [name, handled[name]])) as Pick<
        StructuredPageProps,
        (typeof BLOCK_HANDLERS)[number]
      >),
      blockPageHref: props.blockPageHref,
      commentsShown,
      drafts: props.drafts,
      focus,
      guest: props.guest,
      inTopic: props.inTopic,
      hasEarlier: props.hasEarlier,
      mountMockup: props.mountMockup,
      onCommentStep,
      readonly: props.readonly,
      recoveryHeld: props.recoveryHeld,
      references: props.references,
      startDrag: start,
      topicCodes: props.topicCodes,
      canArchiveTopic: props.canArchiveTopic,
      canChangeAgent: props.canChangeAgent,
      uploads: props.uploads,
      wasDrag,
    },
    shallowSame,
  );
  const state: BlockState = {
    authoring: props.authoring,
    blockMenu: props.blockMenu,
    canCopyBlockLink: props.canCopyBlockLink,
    commentStop,
    commentFrom: stop.from,
    drag,
    editing: props.editing,
    hovered,
    mention: props.mention,
    menu: props.menu,
    restored: props.restored,
    selected: props.selected,
    selectionFocus: props.selectionFocus,
    selectionStill: props.selectionStill,
    turning: props.turning,
    waiting: props.waiting,
  };
  return (
    <CommentTooltips>
      {!!props.recoveryProblems?.length && (
        <aside className="deleted-draft-notice">
          <BrowserNotice
            tone="waiting"
            variant="tinted"
            announcement="status"
            mark={<TriangleAlert size="1em" />}
            stateLabel={blockWords.blockDraftsRecoveryUnavailable}
            body={props.recoveryProblems.map((reason) => (
              <p key={reason}>{blockWords.blockDraftRecoveryProblems[reason]}</p>
            ))}
            actions={
              <BrowserAction
                type="button"
                variant="text"
                presentation="compact"
                label={strings.dismissDraftRecoveryNotice}
                onActivate={() => props.onDismissRecoveryProblems?.()}
              />
            }
          />
        </aside>
      )}
      <ReadingPosition
        root={root}
        tree={props.tree}
        admittedBlocks={props.admittedBlocks}
        later={later.ids}
      />
      <BlockDocument
        ref={root}
        data-comment-lane=""
        style={
          {
            '--colab-comment-lane': `${FRAME_MARKER_LANE}px`,
            '--colab-comment-gap': `${FRAME_MARKER_GAP}px`,
            '--colab-comment-target': `${FRAME_MARKER_TARGET}px`,
          } as CSSProperties
        }
        // The page takes the gutter away at phone width: the design system then draws the handle
        // at the block's end (#6742).
        data-narrow={narrow ? '' : undefined}
        data-composing={props.waiting?.composing ? '' : undefined}
        onKeyDownCapture={waitingKey}
        onKeyDown={pageKey}
        onCompositionEnd={(event) => {
          if (!inWaiting(event.target)) return;
          const givenUp = escaped.current === 'composing';
          escaped.current = givenUp && event.data ? 'ended' : undefined;
          props.waiting?.onCompose(props.waiting.id, givenUp ? '' : event.data);
        }}
        {...range}
        onCopyCapture={waitingClipboard}
        onCutCapture={waitingClipboard}
        onCopy={pageClipboard}
        onCut={pageClipboard}
        onPaste={pageClipboard}
        // A press moves the focus before it is let go. Drawing then would bring what the pointer
        // shows, such as the block's handle, between the two and take the click: `onClick` tells
        // where the press was.
        onFocus={(event) => {
          if (!event.currentTarget.matches(':active')) commentStopAt(event);
        }}
        onPointerDownCapture={(event) => {
          touched.current = event.pointerType === 'touch';
        }}
        onClick={(event) => {
          commentStopAt(event);
          const block = (event.target as Element).closest<HTMLElement>('[data-block-id]');
          if (touched.current && block) enter(block);
        }}
        // The handle follows the last block the pointer entered and stays when the pointer leaves
        // it (toward the handle, or into the space between blocks); only entering another block
        // moves it (#6283). Going back out from a nested block to its parent enters nothing.
        // A finger enters a block as it presses: the handle then waits for the click, or it would
        // come up under the finger and take the tap from the control there (#9335).
        onPointerOver={(event) => {
          if (event.pointerType === 'touch') return;
          const block = (event.target as Element).closest<HTMLElement>('[data-block-id]');
          const from = event.relatedTarget;
          if (!block) return;
          // But a topic is what its title stands for: from the blocks in it up to the title enters it.
          const title =
            props.tree.get(block.dataset.blockId!)?.type === 'topic' &&
            onTitle(event.target as Element, block);
          if (!title && from instanceof Node && block.contains(from)) return;
          enter(block);
        }}
        onPointerMove={(event) => {
          if (event.pointerType !== 'touch') setHovered((now) => now ?? entered.current);
        }}
        // A finger leaves the page with every tap: the handle stays on the block it tapped, so a
        // phone reaches the block menu too.
        onPointerLeave={(event) => {
          if (event.pointerType === 'touch') return;
          entered.current = undefined;
          setHovered(undefined);
        }}
        // Dropping files, or pasting them, inserts them after the block they landed on (spec 圖片:
        // 拖檔案或貼上圖片＝插入). Text and a block's own drag are not files and pass through.
        // Files the page cannot take now are still caught, so the browser never opens them in
        // place of the page, and the status line says nothing was added.
        onDragOver={(event) => {
          if (event.dataTransfer.types.includes('Files')) event.preventDefault();
        }}
        onDrop={(event) => {
          const files = carried(event.dataTransfer);
          if (!files.length) return;
          event.preventDefault();
          if (!props.onAttach || props.readonly) props.onFilesRefused?.();
          else props.onAttach(files, landedOn(event.target));
        }}
        onPasteCapture={(event) => {
          const files = carried(event.clipboardData);
          if (!files.length) return waitingClipboard(event);
          const takes = props.onAttach && !props.readonly;
          if (!takes) props.onFilesRefused?.();
          // The text beside files that a guest cannot add now still pastes.
          if (!takes && props.guest && event.clipboardData.getData('text/plain')) return;
          event.preventDefault();
          event.stopPropagation();
          if (takes) props.onAttach!(files, landedOn(event.target));
        }}
      >
        {props.recoveryError && <p role="status">{props.recoveryError}</p>}
        {props.restored
          ?.filter((d) => !props.tree.visible(d.cell?.table ?? d.id))
          .map((d) => (
            <RecoveryNotice key={d.target} draft={d} missing props={props} />
          ))}
        {props.tree.children(PAGE_PARENT).length === 0 && (
          <EmptyDocument
            readonly={props.readonly}
            // The keys were on the page when its last block went: they go on here.
            started={focus.inBlocks && !coarsePointer()}
            onInsert={props.onInsertFirst}
            onFull={props.onFull}
            onOpenPicker={props.onOpenFirstPicker}
            menu={props.menu?.id === 'empty' ? props.menu : undefined}
            onPick={props.onPick}
            onHover={props.onHover}
            onCloseMenu={props.onCloseMenu}
            failedText={props.failedFirstText}
          />
        )}
        {topics.length > 0 && <TopicSurfaces topics={topics} />}
        <BlockImages>
          <Blocks tree={props.tree} parent={PAGE_PARENT} page={page} state={state} later={later} />
        </BlockImages>
        {drag?.target && drag.target.parent === PAGE_PARENT && !drag.target.lineBefore && (
          <BlockDropLine />
        )}
        {drag && <DragGhost drag={drag} tree={props.tree} root={root.current} />}
      </BlockDocument>
      <CommentPlaces root={root} tree={props.tree} />
      {props.onAttach && (
        <input
          ref={picker}
          type="file"
          multiple
          hidden
          aria-label={blockWords.blockFiles.pick}
          onChange={(event) => {
            const files = [...(event.currentTarget.files ?? [])];
            if (files.length) props.onAttach?.(files, chosenAfter.current);
          }}
        />
      )}
      {props.toast && (
        <ToastPlace key={props.toast.id} about={props.toast.about}>
          {props.toast.notice ? (
            // A refused batch offers Retry in the toast's action place, without the Undo shortcut.
            <BlockToast
              onUndo={props.toast.retry}
              undoLabel={blockWords.blockEdit.retry}
              shortcut=""
            >
              {props.toast.notice}
            </BlockToast>
          ) : (
            <BlockToast onUndo={props.onUndo} undoLabel={strings.blockDelete.undo}>
              {props.toast.done ?? strings.blockDelete.deleted(props.toast.count)}
              {props.toast.kept && `. ${props.toast.kept}`}
            </BlockToast>
          )}
        </ToastPlace>
      )}
    </CommentTooltips>
  );
}

/** The place of a line at the bottom. It moves the page up by what it covers of the title it is
 * `about`, which on a phone can stand there. */
function ToastPlace({ about, children }: { about?: string; children: ReactNode }) {
  const place = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const line = place.current?.firstElementChild;
    const title =
      about &&
      document.querySelector(`[data-block-id="${CSS.escape(about)}"]`)?.querySelector('h1, h2, h3');
    if (!line || !title) return;
    const over = title.getBoundingClientRect().bottom - line.getBoundingClientRect().top;
    if (over > 0) scrollBy({ top: over + 8 });
  }, [about]);
  return (
    <div className="tmt-block-toast-place" ref={place}>
      {children}
    </div>
  );
}

/** Keeps the comments' markers beside the text they are about. */
function CommentPlaces({
  root,
  tree,
}: {
  root: RefObject<HTMLDivElement | null>;
  tree: BlockTree;
}) {
  const annotations = usePageFact('annotations');
  const commentInput = useRef({ tree, annotations });
  commentInput.current = { tree, annotations };
  const moved = useRef<ReadonlySet<string>>(new Set());
  /** Places the controls of every block, or after a change of `blocks` alone only what it moves. */
  const place = useCallback((documentBox: HTMLElement | null, blocks?: ReadonlySet<string>) => {
    const { annotations, tree } = commentInput.current;
    if (!documentBox) return;
    moved.current = placeStructuredComments(
      documentBox,
      annotations,
      (id) => tree.get(id)?.text,
      blocks && { blocks, moved: moved.current },
    );
  }, []);
  useLayoutEffect(() => {
    const documentBox = root.current;
    if (!documentBox) return;
    let frame = 0;
    let whole = false;
    const schedule = (all: boolean) => {
      whole ||= all;
      if (frame) return;
      frame = requestAnimationFrame(() => {
        frame = 0;
        place(documentBox, whole ? undefined : new Set());
        whole = false;
      });
    };
    let width: number | undefined;
    const resize = new ResizeObserver(([entry]) => {
      const now = entry!.contentRect.width;
      // A page that only grew or shrank keeps each block's own offsets, but for those at a marker.
      schedule(now !== width);
      width = now;
    });
    // A block's text or a new row places its markers before the frame paints, not a frame later.
    // Placing writes only styles, which this observer does not watch.
    const mutations = new MutationObserver((records) => {
      const blocks = new Set<string>();
      for (const { target, addedNodes } of records) {
        const element = target instanceof Element ? target : target.parentElement;
        const id = element?.closest<HTMLElement>('[data-block-id]')?.dataset.blockId;
        if (id) blocks.add(id);
        for (const node of addedNodes) {
          if (!(node instanceof HTMLElement)) continue;
          if (node.dataset.blockId) blocks.add(node.dataset.blockId);
          for (const row of node.querySelectorAll<HTMLElement>('[data-block-id]'))
            blocks.add(row.dataset.blockId!);
        }
      }
      place(documentBox, blocks);
    });
    const fonts = () => schedule(true);
    resize.observe(documentBox);
    mutations.observe(documentBox, { childList: true, subtree: true, characterData: true });
    documentBox.ownerDocument.fonts.addEventListener('loadingdone', fonts);
    return () => {
      cancelAnimationFrame(frame);
      resize.disconnect();
      mutations.disconnect();
      documentBox.ownerDocument.fonts.removeEventListener('loadingdone', fonts);
    };
  }, [root, place]);
  // A new or resolved comment moves the markers before the frame paints. The host builds its
  // anchors anew when the page changes, so the markers follow what the anchors say: placing them
  // reads layout, which a render that changed nothing must not pay for.
  const anchors = annotationKey(annotations);
  useLayoutEffect(() => place(root.current), [anchors, place, root]);
  // So does text that an agent changed, or a block that moved or was indented.
  const placedTree = useRef(tree);
  useLayoutEffect(() => {
    const before = placedTree.current;
    placedTree.current = tree;
    if (before === tree) return;
    const blocks = new Set<string>();
    for (const block of tree.records())
      if (before.get(block.id) !== block)
        blocks.add(block.type === ROW_TYPE ? block.parent : block.id);
    place(root.current, blocks);
  }, [tree, place, root]);
  return null;
}

const CommentTooltipHost = createContext<HTMLElement | null>(null);

/** Where the comment buttons draw their tooltips: one element after the blocks, outside their text.
 * Its arrival draws the buttons that wait for it, and no block. */
function CommentTooltips({ children }: { children: ReactNode }) {
  const offered = usePageFact('annotatable');
  const [host, setHost] = useState<HTMLElement | null>(null);
  return (
    <CommentTooltipHost.Provider value={host}>
      {children}
      {offered && <div ref={setHost} />}
    </CommentTooltipHost.Provider>
  );
}

function EmptyDocument({
  readonly,
  started: startedHere,
  onInsert,
  onOpenPicker,
  onFull,
  menu,
  onPick,
  onHover,
  onCloseMenu,
  failedText,
}: {
  readonly?: boolean;
  /** The caret is here from the start. */
  started?: boolean;
  onInsert?(text: string): Promise<boolean>;
  onOpenPicker?(): void;
  onFull?(): void;
  menu?: InsertMenu;
  onPick?(entry: string): void;
  onHover?(entry: string): void;
  onCloseMenu?(): void;
  failedText?: string;
}) {
  const [editing, setEditing] = useState(startedHere || failedText !== undefined);
  const [draft, setDraft] = useState(failedText ?? '');
  const started = useRef(false);
  // The first text makes a block with an editor of its own, which a composition does not outlive.
  const composing = useRef(false);
  const latest = useRef('');
  const place = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const start = () => {
      composing.current = true;
    };
    const page = place.current;
    page?.addEventListener('compositionstart', start, true);
    return () => page?.removeEventListener('compositionstart', start, true);
  }, [editing]);
  const insert = (text: string) => {
    if (!text || started.current) return;
    started.current = true;
    void onInsert?.(text).then((sent) => {
      if (sent) return;
      started.current = false;
      setEditing(true);
    });
  };
  const typed = (text: string) => {
    setDraft(text);
    if (failedText === undefined) insert(text);
  };
  if (readonly) return <p className="tmt-block-empty-reader">This page is empty.</p>;
  return (
    <Block className="tmt-block-empty" label="Empty paragraph" kind="text">
      <div data-slot="block-handle" className="tmt-block-handle">
        <button
          type="button"
          className="tmt-block-handle-button"
          aria-label="Insert block"
          onClick={onOpenPicker}
        >
          <Plus aria-hidden="true" />
        </button>
      </div>
      {editing ? (
        <div
          ref={place}
          // Until it has a text the keys and the clipboard are the page's: undo brings blocks back.
          data-waiting={draft ? undefined : 'empty'}
          onCompositionEnd={(event) => {
            composing.current = false;
            // After a refused first text the letters before it stay.
            if (event.data) typed(draft ? latest.current : event.data);
          }}
        >
          <BlockTextEditor
            onFull={onFull}
            label="Empty paragraph"
            text={draft}
            caret={[...draft].length}
            version={0}
            placeholder={blockWords.blockText.paragraph}
            onTyped={(text) => {
              latest.current = text;
              if (!composing.current) typed(text);
            }}
          />
        </div>
      ) : (
        <button type="button" className="tmt-block-empty-start" onClick={() => setEditing(true)}>
          {blockWords.blockText.paragraph}
        </button>
      )}
      {failedText !== undefined && (
        <p role="alert">
          The first block could not be saved.{' '}
          <button type="button" onClick={() => insert(draft)}>
            Retry
          </button>
        </p>
      )}
      {menu && (
        <InsertPopover menu={menu} onPick={onPick} onHover={onHover} onCloseMenu={onCloseMenu} />
      )}
    </Block>
  );
}

function Blocks({
  tree,
  parent,
  page,
  state,
  later,
}: {
  tree: BlockTree;
  parent: string;
  page: BlockPage;
  state: BlockState;
  /** On the page's own level: the blocks whose turn has not come. */
  later?: LaterBlocks;
}): ReactNode {
  const drag = state.drag;
  const scope = useId();
  const siblings = tree.children(parent);
  const itemId = (id: string) => `${scope}-list-item-${id}`;
  // A topic and the blocks under it, up to the next H2, share one surface (#7243): on the page's
  // own level only.
  const topics =
    parent === PAGE_PARENT
      ? topicMembers(
          siblings.map((block) => ({
            id: block.id,
            // A topic block ends a marked H2's topic, and holds its own blocks.
            ...(block.type === 'heading' && { level: headingLevel(block), topic: isTopic(block) }),
            ...(block.type === 'topic' && { level: 2 }),
          })),
        )
      : undefined;
  const numbers = listNumbers(siblings);
  const lists = new Map<string, string[]>();
  const indents = new Map<string, number>();
  let run: string[] | undefined;
  for (const block of siblings) {
    if (block.type === 'list' || block.type === 'todo') {
      if (!run) {
        run = [];
        lists.set(block.id, run);
      }
      run.push(itemId(block.id));
      indents.set(block.id, indentOf(block) + 1);
    } else {
      run = undefined;
    }
  }
  // The editor that waits for typing over the selected blocks is drawn as the paragraph it becomes,
  // in its place: a composition does not outlive a move to another one (#9186).
  const { waiting } = state;
  const first = waiting && siblings.findIndex(({ id }) => id === waiting.after);
  const drawn =
    waiting && first !== undefined && first >= 0
      ? siblings.toSpliced(first + 1, 0, {
          id: waiting.id,
          type: 'paragraph',
          parent,
          pos: '',
          props: {},
          text: '',
          deleted: false,
        })
      : siblings;
  const waits = (id: string) => waiting?.id === id && drawn !== siblings;
  // Keep the focusable blocks keyed in one flat DOM run (#6221). ARIA ownership gives each
  // consecutive list a semantic parent without reparenting or remounting its active editor.
  const one = (block: BlockRecord) => [
    lists.has(block.id) && (
      <div
        key={`list-${block.id}`}
        data-list-owner=""
        role="list"
        aria-owns={lists.get(block.id)!.join(' ')}
      />
    ),
    drag?.target?.lineBefore === block.id && <BlockDropLine key={`drop-${block.id}`} />,
    <PageBlock
      key={block.id}
      block={block}
      tree={tree}
      page={page}
      state={waits(block.id) ? { waiting } : stateIn(state, tree, block.id)}
      standsFor={waits(block.id) ? siblings[first!]!.type : undefined}
      depth={parent === PAGE_PARENT || tree.get(parent)?.type === 'topic' ? 0 : 1}
      number={numbers.get(block.id)}
      topic={topics?.get(block.id)}
      {...(indents.has(block.id) && {
        listItem: itemId(block.id),
        listLevel: indents.get(block.id),
      })}
    />,
  ];
  if (!later?.ids.size) return drawn.flatMap(one);
  const pieces: ReactNode[] = [];
  for (let at = 0; at < drawn.length; at++) {
    const before = drawn[at - 1]?.id;
    const queue: string[] = [];
    while (at < drawn.length && later.ids.has(drawn[at]!.id)) queue.push(drawn[at++]!.id);
    if (queue.length)
      pieces.push(
        <div
          key={`later-${queue.at(-1)}`}
          className={LATER}
          data-run={queue.join(' ')}
          aria-hidden="true"
          style={{ height: later.room(queue, before) }}
        />,
      );
    if (at < drawn.length) pieces.push(...one(drawn[at]!));
  }
  return pieces;
}

interface PageBlockProps {
  block: BlockRecord;
  tree: BlockTree;
  page: BlockPage;
  /** Of the page's state, what is on this block or inside it. */
  state: BlockState;
  depth: 0 | 1;
  /** For the editor that waits: the type of the block before it. */
  standsFor?: BlockRecord['type'];
  /** A numbered item's number. */
  number?: number;
  /** Its place in a topic's surface. */
  topic?: string;
  /** A list item's element ID, which its list owns, and its level. */
  listItem?: string;
  listLevel?: number;
}

/** Whether a block draws the same, so its drawing is left alone (#9184). The tree is new with every
 * change of the page: here only the part under the block counts. */
function drawsTheSame(
  { tree: treeBefore, state: stateBefore, ...before }: PageBlockProps,
  { tree, state, ...now }: PageBlockProps,
): boolean {
  return (
    // The selected block takes a focus back that a drawing of the page took (`FocusRestore`), and
    // an open menu or a restored draft asks the whole page.
    state.selectionFocus === undefined &&
    !state.blockMenu &&
    !state.restored &&
    shallowSame(before, now) &&
    shallowSame(stateBefore, state) &&
    (tree === treeBefore || tree.samePart(treeBefore, now.block.id))
  );
}

/** One block of the page with everything on it. */
const PageBlock = memo(function PageBlock({
  block,
  tree,
  page,
  state,
  standsFor,
  depth,
  number,
  topic,
  listItem,
  listLevel,
}: PageBlockProps) {
  const { focus, startDrag, wasDrag, ...shared } = page;
  const { drag, hovered, ...own } = state;
  const rest = { ...shared, ...own };
  const { waiting } = rest;
  const waits = waiting?.id === block.id;
  const pointer: Pointer = { hovered, drag, startDrag, wasDrag, focus };
  // Under what a person types or points at: for a topic that is its title, not its last block.
  const popovers = (
    <>
      {!rest.readonly && rest.blockMenu?.id === block.id && (
        <ActionsPopover
          block={block}
          active={rest.blockMenu.active}
          list={rest.blockMenu.list}
          topicCode={block.type === 'topic' ? rest.topicCodes?.get(block.id) : undefined}
          canCopy={!!rest.canCopyBlockLink?.(block.id)}
          hasEarlier={rest.hasEarlier}
          guest={rest.guest ? guestMay(tree, block.id) : undefined}
          canTopic={mayBeTopic(tree, block.id, rest.inTopic)}
          canOpen={rest.canOpenTopic}
          canArchive={rest.canArchiveTopic}
          canAgent={rest.canChangeAgent}
          onAction={rest.onAction}
          onHoverAction={rest.onHoverAction}
          onClose={rest.onCloseBlockMenu}
        />
      )}
      {rest.mention?.id === block.id && (
        <MentionPopover
          mention={rest.mention}
          onPick={rest.onPickMention}
          onHover={rest.onHoverMention}
        />
      )}
      {rest.menu?.id === block.id && (
        <InsertPopover
          menu={rest.menu}
          onPick={rest.onPick}
          onHover={rest.onHover}
          onCloseMenu={rest.onCloseMenu}
        />
      )}
    </>
  );
  return (
    <Block
      data-block-id={waits ? undefined : block.id}
      data-waiting={waits ? (waiting.composing ? 'shown' : '') : undefined}
      {...(listItem && { id: listItem, role: 'listitem', 'aria-level': listLevel })}
      data-block-file-failure={JSON.stringify(rest.uploads?.get(block.id)?.diagnostic)}
      data-deleted-draft={rest.drafts?.has(block.id) || undefined}
      data-topic={topic}
      label={waits ? '' : blockLabel(block)}
      // Out of sight it stands for the block before it, so the space between two blocks stays.
      kind={KIND[waits && !waiting.composing ? standsFor! : block.type]}
      level={block.type === 'heading' ? headingLevel(block) : undefined}
      depth={depth}
      selected={
        // Typing in a topic's title does not select what the topic holds.
        (rest.editing?.id === block.id && block.type !== 'topic') ||
        rest.selected?.includes(block.id) ||
        // A card a drag would drop into takes the selection tint.
        drag?.target?.into === block.id
      }
      // Whole blocks a person selected, unlike the one they type in (#9057).
      data-chosen={
        rest.selected?.includes(block.id)
          ? SURFACE.has(block.type)
            ? 'surface'
            : ''
          : waits && !waiting.composing
            ? ''
            : undefined
      }
      state={drag?.id === block.id ? 'dragging' : undefined}
      // A selected block takes keyboard focus, so Delete, the arrows and ⌘Z reach the page; focus
      // already inside it (a table's menu or column name field) stays where it is. This runs on
      // every redraw, and an agent's edit must never move a person's focus into the page (#6611):
      // see `FocusRestore`.
      tabIndex={-1}
      onFocus={(event) => {
        if (
          event.target === event.currentTarget &&
          event.currentTarget.matches(':focus-visible') &&
          !rest.selected?.includes(block.id)
        )
          rest.onSelectBlock?.(block.id);
      }}
      onKeyDown={(event) => {
        if (
          rest.blockMenu?.id !== block.id &&
          block.type === 'question' &&
          event.key === 'Enter' &&
          event.target === event.currentTarget
        ) {
          // A folded question keeps the draft controls mounted but hidden. Enter reaches
          // the disclosure before any of those controls, so the reader can reopen it.
          const answer = event.currentTarget.querySelector<HTMLElement>(
            '.tmt-block-question-fold[aria-expanded="false"], .tmt-block-question input:not(:disabled), .tmt-block-question textarea:not(:disabled), .tmt-block-question-change, .tmt-block-question-answered',
          );
          if (answer) {
            event.preventDefault();
            event.stopPropagation();
            answer.focus();
          }
          return;
        }
      }}
      ref={(node: HTMLDivElement | null) => {
        if (!node || rest.selectionFocus !== block.id) return;
        if (waiting) {
          // The editor that waits has the focus.
          if (pointer.focus.applied === block.id) return;
          pointer.focus.applied = block.id;
          if (!rest.selectionStill) node.scrollIntoView({ block: 'nearest', behavior: 'instant' });
          return;
        }
        const active = document.activeElement;
        // A block selected from another inside it (a card from its text) takes the focus over.
        const inner =
          pointer.focus.applied !== block.id &&
          active !== node &&
          active?.matches('[data-block-id]');
        if (node.contains(active) && !inner) {
          // The outline can focus this block before its selection is drawn.
          pointer.focus.applied = block.id;
          return;
        }
        const lost = !active || active === document.body;
        if (pointer.focus.applied !== block.id) {
          pointer.focus.applied = block.id;
          // The browser's own scroll would put the block in the middle of the window.
          node.focus({ preventScroll: true });
          if (!rest.selectionStill) node.scrollIntoView({ block: 'nearest', behavior: 'instant' });
        } else if (lost && pointer.focus.inBlocks) {
          // Focus a redraw took comes back without moving the page: the person may be reading far
          // from the selected block, answering a question there (#7419).
          node.focus({ preventScroll: true });
        }
      }}
      readonly={rest.readonly}
      onClick={(event) => {
        if (rest.drafts?.has(block.id)) return;
        // A click on the handle or a menu inside the block is theirs, not a click on the block.
        const target = event.target as HTMLElement;
        // The handle, a menu and a control in the block (a to-do's checkbox) take their own click.
        if (ownPress(target)) return;
        // The innermost block takes the click.
        if (target.closest('[data-block-id]') !== event.currentTarget) return;
        // A pointer drag across the text ends in this click (#6636): the dragged text stays the
        // selection, offered for Annotate, instead of the block opening its editor over it.
        const dragged = window.getSelection();
        if (
          dragged &&
          !dragged.isCollapsed &&
          dragged.anchorNode &&
          dragged.focusNode &&
          event.currentTarget.contains(dragged.anchorNode) &&
          event.currentTarget.contains(dragged.focusNode) &&
          !(event.target as HTMLElement).closest('[contenteditable="true"]')
        )
          return;
        // Between a topic's blocks is nobody's text.
        if (block.type === 'topic' && !target.closest('.structured-section-heading')) return;
        if (!rest.readonly && TEXT_TYPES.has(block.type))
          rest.onFocus?.(block.id, clickedAt(event, block.text));
        // A card's own text blocks and a table's cells take their clicks themselves.
        else if (!TEXT_TYPES.has(block.type) && block.type !== 'card' && block.type !== 'table')
          rest.onSelectStop?.(block.id, event.clientX);
      }}
    >
      <CommentMarkers block={block.id} onOpen={rest.onOpenAnnotation} />
      {!rest.drafts?.has(block.id) &&
        (rest.commentsShown ||
          rest.commentStop === block.id ||
          rest.commentFrom === block.id ||
          (!drag && pointer.hovered === block.id)) && (
          <BlockCommentAction
            shown={!drag && pointer.hovered === block.id}
            activate={() => rest.onAction?.('comment', block.id)}
            onStep={(by) => rest.onCommentStep(block.id, by)}
          />
        )}
      {!rest.readonly &&
        !rest.drafts?.has(block.id) &&
        !drag &&
        (pointer.hovered === block.id || rest.selectionFocus === block.id) && (
          <BlockHandle
            menuOpen={rest.blockMenu?.id === block.id}
            onInsert={() => rest.onInsertAfter?.(block.id)}
            onMenu={() => {
              if (!pointer.wasDrag()) rest.onOpenBlockMenu?.(block.id);
            }}
            onGripPointerDown={(event) => pointer.startDrag(block.id, event)}
          />
        )}
      <Content
        block={block}
        {...rest}
        page={page}
        state={state}
        number={number}
        pointer={pointer}
        tree={tree}
        popovers={block.type === 'topic' && popovers}
        {...(rest.drafts?.has(block.id) && {
          editing: rest.drafts.get(block.id)!.editing,
          onTyped: rest.onDraftChange,
          onKey: undefined,
          onPasteUrl: undefined,
          onSetLink: undefined,
          onPasteStructure: undefined,
        })}
        {...(waits && {
          editing: { id: block.id, text: '', caret: 0, version: 0 },
          onTyped: waiting.onTyped,
          onKey: undefined,
          onPasteUrl: undefined,
          onSetLink: undefined,
          onPasteStructure: undefined,
        })}
      />
      {rest.restored
        ?.filter((d) => (d.cell?.table ?? d.id) === block.id)
        .map((d) => (
          <RecoveryNotice
            key={d.target}
            draft={d}
            missing={!tree.holds(d.id, d.cell?.table)}
            props={rest}
          />
        ))}
      {rest.drafts?.has(block.id) && (
        <div className="deleted-draft-notice">
          <BrowserNotice
            tone="waiting"
            variant="tinted"
            announcement="status"
            mark={<TriangleAlert size="1em" />}
            stateLabel={strings.blockDelete.draft}
            body={null}
            actions={
              <>
                <BrowserAction
                  type="button"
                  variant="primary"
                  presentation="compact"
                  label={strings.blockDelete.keep}
                  onActivate={() => rest.onKeepDraft?.(block.id)}
                />
                <BrowserAction
                  type="button"
                  variant="text"
                  presentation="compact"
                  label={strings.blockDelete.discard}
                  onActivate={() => rest.onDiscardDraft?.(block.id)}
                />
              </>
            }
          />
        </div>
      )}
      {block.type !== 'topic' && popovers}
    </Block>
  );
}, drawsTheSame);

/** The numbers of a block's open comments. */
function CommentMarkers({ block, onOpen }: { block: string; onOpen?(id: string): void }) {
  const open = usePageFact('annotations')
    ?.get(block)
    ?.filter((item) => item.open);
  if (!open?.length) return null;
  return (
    <div className="structured-annotation-markers">
      {open.map((item) => (
        <button
          key={item.id}
          type="button"
          className="annotation-number"
          data-colab-thread=""
          data-structured-marker={item.id}
          aria-label={`Open comment ${item.ordinal}`}
          onClick={(event) => {
            if (event.isTrusted) onOpen?.(item.id);
          }}
        >
          {item.ordinal}
        </button>
      ))}
    </div>
  );
}

/** Comments on the whole block. It is there while the pointer is on the block, and where Tab reaches
 * it: a button for each block of a long page made every drawing of the page slow (#9243). */
function BlockCommentAction({
  shown,
  activate,
  onStep,
}: {
  shown: boolean;
  activate(): void;
  onStep(by: 1 | -1): void;
}) {
  const offered = usePageFact('annotatable');
  const tooltipHost = useContext(CommentTooltipHost);
  if (!offered || !tooltipHost) return null;
  return (
    <span className="structured-comment-action" data-shown={shown || undefined}>
      <BrowserIconAction
        type="button"
        label={strings.blockActions.commentOnBlock}
        tooltipLabel={strings.blockActions.commentHelp}
        tooltipHost={tooltipHost}
        icon={<MessageSquare aria-hidden="true" />}
        variant="text"
        ariaKeyShortcuts="ArrowUp ArrowDown"
        onKeyDown={(event) => {
          if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return;
          event.preventDefault();
          event.stopPropagation();
          onStep(event.key === 'ArrowDown' ? 1 : -1);
        }}
        onActivate={(event) => {
          if (event.isTrusted) activate();
        }}
      />
    </span>
  );
}

/** The dragged block under the pointer: its opening text (else its type), as the design system's
 * ghost.
 * It sits in the document body, which positions it, and stays whole inside the window: beside the
 * pointer where there is room, else against the edge, and above it at the bottom. */
function DragGhost({
  drag,
  tree,
  root,
}: {
  drag: Drag;
  tree: BlockTree;
  root: HTMLElement | null;
}) {
  const block = tree.get(drag.id);
  const body = root?.querySelector<HTMLElement>('.tmt-block-doc-body');
  const ghost = useRef<HTMLDivElement>(null);
  // After each move, as its size is known only once it is drawn.
  useLayoutEffect(() => {
    const node = ghost.current;
    if (!node || !body) return;
    const box = body.getBoundingClientRect();
    const gap = 12;
    const edge = 8;
    const right = document.documentElement.clientWidth - node.offsetWidth - edge;
    const below = drag.y + gap;
    const fits = below + node.offsetHeight + edge <= innerHeight;
    const left = Math.max(edge, Math.min(drag.x + gap, right));
    node.style.left = `${left - box.left}px`;
    node.style.top = `${(fits ? below : drag.y - gap - node.offsetHeight) - box.top}px`;
  });
  if (!block || !body) return null;
  return (
    <BlockGhost ref={ghost}>
      <span className="tmt-block-ghost-line">
        {drag.target?.link && `${strings.topic.linkTo} `}
        {(block.text ?? '').trim() || block.type}
      </span>
    </BlockGhost>
  );
}

/**
 * Where a click landed in a block's drawn text, as a scalar offset (#6742): the browser's caret at
 * the click point, counted from the start of the element that draws exactly the block's text. Marks
 * draw inside it, a soft break is one line break element and one position, and a checkbox or list
 * marker sits beside it. None when the click is not on that text: editing then starts at the end.
 */
function clickedAt(
  event: React.MouseEvent<HTMLElement>,
  text: string | undefined,
): number | undefined {
  if (!text) return undefined;
  const doc = event.currentTarget.ownerDocument;
  const position = doc.caretPositionFromPoint?.(event.clientX, event.clientY);
  const range = position ? undefined : doc.caretRangeFromPoint?.(event.clientX, event.clientY);
  const node = position?.offsetNode ?? range?.startContainer;
  const offset = position?.offset ?? range?.startOffset;
  if (!node || offset === undefined || !event.currentTarget.contains(node)) return undefined;
  let drawn: Node | null = node;
  while (drawn && drawn !== event.currentTarget && drawnText(drawn) !== text)
    drawn = drawn.parentNode;
  if (!drawn || drawnText(drawn) !== text) return undefined;
  const before = doc.createRange();
  before.setStart(drawn, 0);
  before.setEnd(node, offset);
  return [...drawnText(before.cloneContents())].length;
}

/** The page's phone width, where its blocks have no gutter (the stage's 8px inset). */
const NARROW = '(max-width: 640px)';
/** Where a page that takes comments only shows the button of every block (style.css). */
const COMMENTS_SHOWN = '(max-width: 900px)';
function useNarrow(width: string): boolean {
  const [narrow, setNarrow] = useState(
    () => typeof matchMedia === 'function' && matchMedia(width).matches,
  );
  useEffect(() => {
    if (typeof matchMedia !== 'function') return;
    const query = matchMedia(width);
    const change = () => setNarrow(query.matches);
    query.addEventListener('change', change);
    return () => query.removeEventListener('change', change);
  }, [width]);
  return narrow;
}

/** Where the insert and @ menus open (#6742): under their block, or above it when the window has
 * no room for the menu below and more above, so a block at the window's bottom edge keeps its menu
 * in view. Chosen as the menu opens, before it is drawn, so it does not jump while the person
 * types. */
function useMenuSide(menu: { current: HTMLElement | null }): {
  side: 'below' | 'above';
  room?: number;
} {
  const [place, setPlace] = useState<{ side: 'below' | 'above'; room?: number }>({
    side: 'below',
  });
  useLayoutEffect(() => {
    const block = menu.current?.parentElement;
    if (!menu.current || !block) return;
    const { top, bottom } = block.getBoundingClientRect();
    // The menu's own 4px gap and 8px from the window's edge.
    const below = innerHeight - bottom - 12;
    const above = top - 12;
    if (menu.current.offsetHeight <= below + 4) return;
    setPlace(above > below ? { side: 'above', room: above } : { side: 'below', room: below });
  }, [menu]);
  return place;
}

/** The design system's cap for a floating menu's height: the room on the side it opens. */
const roomStyle = (room: number) =>
  ({ '--tmt-block-menu-room': `${Math.max(room, 120)}px` }) as React.CSSProperties;

/** A menu row takes the pointer only when the pointer moves over it (#6742). A menu that opens, or
 * whose rows change, under a resting pointer keeps the row the keys chose, so Enter never runs the
 * row the menu happened to open under (Delete, in the block menu). The block, insert and @ menus
 * all go through here. */
function movedOver(onHover: ((id: string) => void) | undefined, id: string) {
  return (event: React.MouseEvent) => {
    if (event.movementX || event.movementY) onHover?.(id);
  };
}

// The editor keeps focus. Scroll only the active row's menu, rounding the
// travel outwards because scrollTop snaps to pixels but row bounds can be fractional.
function revealMenuRow(popup: HTMLElement | null) {
  const menu = popup?.querySelector<HTMLElement>('[data-slot="block-menu"]');
  const id = menu?.getAttribute('aria-activedescendant');
  const row = id && document.getElementById(id);
  if (!menu || !row || !menu.contains(row)) return;
  const top = menu.getBoundingClientRect().top + menu.clientTop;
  const bounds = row.getBoundingClientRect();
  if (bounds.top < top) menu.scrollTop -= Math.ceil(top - bounds.top);
  else if (bounds.bottom > top + menu.clientHeight)
    menu.scrollTop += Math.ceil(bounds.bottom - top - menu.clientHeight);
}

/** The block menu from the handle's ⋯ or the menu key: the design system's block actions this
 * editor runs. A table is not duplicated here (its rows come with the table step). */
function ActionsPopover({
  block,
  active,
  list,
  topicCode,
  canCopy,
  hasEarlier,
  guest,
  canTopic,
  canOpen,
  canArchive,
  canAgent,
  onAction,
  onHoverAction,
  onClose,
}: {
  block: BlockRecord;
  active?: string;
  /** Turn into's own list is open (#6742). */
  list?: 'turn-into';
  /** A topic's code, which the menu's head shows with its agent: a touch screen and a long title
   * have no other place for them (#9479). */
  topicCode?: string;
  canCopy: boolean;
  hasEarlier?: boolean;
  guest?: GuestMay;
  canTopic: boolean;
  canOpen?: boolean;
  canArchive?: boolean;
  canAgent?: boolean;
  onAction?(action: BlockMenuAction, id: string): void;
  onHoverAction?(action: string): void;
  onClose?(): void;
}) {
  const canComment = !!usePageFact('annotatable');
  const sheet = typeof matchMedia === 'function' && matchMedia(NARROW).matches;
  const popup = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => revealMenuRow(popup.current), [active, list]);
  const closeRef = useRef(onClose);
  closeRef.current = onClose;
  const dismiss = useCallback(() => {
    const handle = popup.current
      ?.closest('[data-block-id]')
      ?.querySelector<HTMLButtonElement>('[data-grip]');
    closeRef.current?.();
    requestAnimationFrame(() => handle?.focus());
  }, []);
  useEffect(() => {
    const outside = (event: PointerEvent) => {
      if (event.target instanceof Node && !popup.current?.contains(event.target)) dismiss();
    };
    const escape = (event: globalThis.KeyboardEvent) => {
      if (event.key !== 'Escape') return;
      event.preventDefault();
      event.stopPropagation();
      dismiss();
    };
    document.addEventListener('pointerdown', outside, true);
    document.addEventListener('keydown', escape, true);
    return () => {
      document.removeEventListener('pointerdown', outside, true);
      document.removeEventListener('keydown', escape, true);
    };
  }, [dismiss]);
  const actions = blockActions.filter((action) =>
    (BLOCK_MENU_ACTIONS as readonly string[]).includes(action.id),
  );
  return (
    <div
      ref={popup}
      className="tmt-block-insert tmt-block-actions"
      data-sheet={sheet ? '' : undefined}
      onMouseDown={(event) => {
        if (!sheet || event.target !== event.currentTarget) return;
        event.preventDefault();
        dismiss();
      }}
    >
      <BlockMenu
        kind="actions"
        label={strings.blockActions.label}
        placement={sheet ? 'sheet' : 'below'}
        activeId={active && `block-action-${active}`}
      >
        {topicCode && (
          <BlockMenuGroup>
            <span className="structured-topic-menu-head">
              {canCopy ? (
                <button
                  type="button"
                  role="menuitem"
                  tabIndex={-1}
                  className="structured-topic-code"
                  aria-label={strings.topic.copyLink(topicCode)}
                  onMouseDown={(event) => {
                    event.preventDefault();
                    onAction?.('copy-link', block.id);
                  }}
                >
                  {topicCode}
                </button>
              ) : (
                <span className="structured-topic-code">{topicCode}</span>
              )}
              <TopicOwner block={block} />
            </span>
          </BlockMenuGroup>
        )}
        {list === 'turn-into' &&
          blockMenuActions(block, list, false, false, false, guest).map((id) => {
            const turn = id.slice('turn-'.length) as keyof typeof strings.blockActions.turnTypes;
            return (
              <BlockMenuItem
                key={id}
                id={`block-action-${id}`}
                back={id === 'turn-back'}
                active={id === active}
                onMouseMove={movedOver(onHoverAction, id)}
                onMouseDown={(event) => {
                  event.preventDefault();
                  onAction?.(id, block.id);
                }}
              >
                {id === 'turn-back'
                  ? strings.blockActions.turnInto
                  : strings.blockActions.turnTypes[turn]}
              </BlockMenuItem>
            );
          })}
        {!list &&
          blockMenuActions(
            block,
            undefined,
            canComment,
            canCopy,
            hasEarlier,
            guest,
            true,
            canOpen,
            canArchive,
            canAgent,
          )
            .filter(
              (id) =>
                !id.startsWith('progress-') && (block.type === 'topic' || !id.startsWith('topic-')),
            )
            .map((id) => {
              // Turn into (#6742) opens its list in this menu; the rest are the catalog's actions.
              const action = actions.find((entry) => entry.id === id);
              const label =
                id === 'comment' ||
                id === 'copy-link' ||
                id === 'open-topic' ||
                id === 'edit-question' ||
                id === 'turn-into' ||
                id === 'earlier-text' ||
                id === 'topic-off' ||
                id === 'topic-archive' ||
                id === 'topic-agent'
                  ? {
                      comment: strings.blockActions.comment,
                      'copy-link':
                        block.type === 'topic'
                          ? strings.blockActions.copyTopicLink
                          : strings.blockActions.copyLink,
                      'open-topic': strings.topic.open,
                      'edit-question': strings.blockActions.editQuestion,
                      'turn-into': strings.blockActions.turnInto,
                      'earlier-text': strings.blockActions.earlierText,
                      'topic-off': strings.topic.toHeading,
                      'topic-archive': strings.topic.archive,
                      'topic-agent': strings.topic.agent,
                    }[id]
                  : action?.label;
              if (!label) return null;
              return (
                <BlockMenuItem
                  key={id}
                  id={`block-action-${id}`}
                  // The touch sheet has no keyboard: no key hints there.
                  shortcut={sheet ? undefined : action?.shortcut}
                  danger={action?.danger}
                  submenu={id === 'turn-into'}
                  active={id === active}
                  onMouseMove={movedOver(onHoverAction, id)}
                  onMouseDown={(event) => {
                    event.preventDefault();
                    onAction?.(id, block.id);
                  }}
                >
                  {label}
                </BlockMenuItem>
              );
            })}
        {/* An H2's topic mark (#7243) and a heading's section setting (#6619), after the block's own
            actions. */}
        {!list &&
          block.type !== 'topic' &&
          blockMenuActions(block, undefined, false, false, false, undefined, canTopic)
            .filter((id) => id.startsWith('progress-') || id.startsWith('topic-'))
            .map((id) => (
              <BlockMenuItem
                key={id}
                id={`block-action-${id}`}
                active={id === active}
                onMouseMove={movedOver(onHoverAction, id)}
                onMouseDown={(event) => {
                  event.preventDefault();
                  onAction?.(id, block.id);
                }}
              >
                {
                  {
                    'progress-off': strings.sections.notProgress,
                    'progress-auto': strings.sections.automatic,
                    'topic-on': strings.topic.mark,
                    'topic-off': strings.topic.unmark,
                  }[id as 'progress-off' | 'progress-auto' | 'topic-on' | 'topic-off']
                }
              </BlockMenuItem>
            ))}
      </BlockMenu>
    </div>
  );
}

/** The surface under each topic (#7243): one rounded rect from the topic's H2 to the last block
 * before the next H2, across the column. It sits in the document's own box, so it scrolls with the
 * blocks, and is drawn behind them, so a block's own tints (selection, a drag) stay on top. It is
 * measured from the blocks whenever one moves or resizes: a reorder, an edit, a card or toggle
 * opening, an image or a font arriving. */
function TopicSurfaces({ topics }: { topics: readonly string[] }) {
  const layer = useRef<HTMLDivElement>(null);
  const key = topics.join(' ');
  useLayoutEffect(() => {
    const surfaces = layer.current;
    const body = surfaces?.parentElement;
    if (!surfaces || !body) return;
    const measure = () => {
      const spans = new Map<string, { top: number; bottom: number }>();
      for (const block of body.querySelectorAll<HTMLElement>(':scope > [data-topic]')) {
        const id = block.dataset.topic!;
        const top = block.offsetTop;
        const bottom = top + block.offsetHeight;
        const span = spans.get(id);
        spans.set(
          id,
          span
            ? { top: Math.min(span.top, top), bottom: Math.max(span.bottom, bottom) }
            : { top, bottom },
        );
      }
      // Each write only on a change: setting `hidden` again still records a mutation, which the
      // observers below would answer with another pass, forever.
      for (const surface of surfaces.children as HTMLCollectionOf<HTMLElement>) {
        const span = spans.get(surface.dataset.topic!);
        if (surface.hidden !== !span) surface.hidden = !span;
        if (!span) continue;
        const top = `${span.top - TOPIC_INSET}px`;
        const height = `${span.bottom - span.top + 2 * TOPIC_INSET}px`;
        if (surface.style.top !== top) surface.style.top = top;
        if (surface.style.height !== height) surface.style.height = height;
      }
    };
    // Each block's size, and the document's: a resize anywhere moves the blocks after it.
    const sizes = new ResizeObserver(measure);
    const watch = () => {
      sizes.disconnect();
      sizes.observe(body);
      for (const child of body.children) if (child !== surfaces) sizes.observe(child);
    };
    // A block added, removed or moved, and a block joining or leaving a topic.
    const order = new MutationObserver(() => {
      watch();
      measure();
    });
    order.observe(body, { childList: true });
    const marks = new MutationObserver(measure);
    marks.observe(body, { subtree: true, attributeFilter: ['data-topic', 'open', 'hidden'] });
    document.fonts?.addEventListener('loadingdone', measure);
    watch();
    measure();
    return () => {
      sizes.disconnect();
      order.disconnect();
      marks.disconnect();
      document.fonts?.removeEventListener('loadingdone', measure);
    };
  }, [key]);
  return (
    <div ref={layer} className="structured-topic-surfaces" aria-hidden="true">
      {topics.map((id) => (
        <div key={id} className="structured-topic-surface" data-topic={id} />
      ))}
    </div>
  );
}
/** How far a topic's surface reaches past its first and last block. */
const TOPIC_INSET = 12;

/** The insert menu under the block the slash was typed in: focus stays in the editor, and the
 * active row follows the keys and the pointer. A phone gets the bottom sheet. */
function InsertPopover({
  menu,
  onPick,
  onHover,
  onCloseMenu,
}: Pick<StructuredPageProps, 'onPick' | 'onHover' | 'onCloseMenu'> & { menu: InsertMenu }) {
  const sheet = typeof matchMedia === 'function' && matchMedia(NARROW).matches;
  const element = useRef<HTMLDivElement>(null);
  const { side, room } = useMenuSide(element);
  useLayoutEffect(() => revealMenuRow(element.current), [menu.active, menu.entries, side, room]);
  useEffect(() => {
    if (menu.direct) element.current?.querySelector<HTMLElement>('[role="listbox"]')?.focus();
  }, [menu.direct]);
  return (
    <div
      ref={element}
      className="tmt-block-insert"
      data-sheet={sheet ? '' : undefined}
      data-side={sheet ? undefined : side}
      style={sheet || room === undefined ? undefined : roomStyle(room)}
      onKeyDown={(event) => {
        if (!menu.direct) return;
        if (event.key === 'Escape') {
          event.preventDefault();
          event.stopPropagation();
          onCloseMenu?.();
          return;
        }
        if (event.key === 'Enter' && menu.active) {
          event.preventDefault();
          event.stopPropagation();
          onPick?.(menu.active);
          return;
        }
        if (['ArrowUp', 'ArrowDown', 'Home', 'End'].includes(event.key)) {
          event.preventDefault();
          event.stopPropagation();
          const ids = menu.entries.map((entry) => entry.id);
          const next = nextBlockMenuItem(ids, menu.active, event.key);
          if (next) onHover?.(next);
        }
      }}
      onMouseDown={(event) => {
        // The scrim closes the sheet; focus stays in the editor.
        if (!sheet || event.target !== event.currentTarget) return;
        event.preventDefault();
        onCloseMenu?.();
      }}
    >
      <BlockMenu
        kind="insert"
        label={blockWords.blockInsert.label}
        placement={sheet ? 'sheet' : side}
        activeId={menu.active && `block-insert-${menu.active}`}
      >
        {menu.entries.map((entry, index) => {
          const row = entry.id === WHITEBOARD.id ? WHITEBOARD_ROW : INSERT_ROWS.get(entry.id);
          const group = entry.group;
          return (
            <Fragment key={entry.id}>
              {group && menu.entries[index - 1]?.group !== group && (
                <BlockMenuGroup>{group}</BlockMenuGroup>
              )}
              <BlockMenuItem
                id={`block-insert-${entry.id}`}
                icon={row?.icon}
                description={row?.description}
                shortcut={entry.shortcut}
                active={entry.id === menu.active}
                onMouseMove={movedOver(onHover, entry.id)}
                // Choosing never takes focus from the editor.
                onMouseDown={(event) => {
                  event.preventDefault();
                  onPick?.(entry.id);
                }}
              >
                {entry.label}
              </BlockMenuItem>
            </Fragment>
          );
        })}
        {menu.entries.length === 0 && (
          <BlockMenuEmpty>{blockWords.blockInsert.empty}</BlockMenuEmpty>
        )}
        {!sheet && <MenuKeys />}
      </BlockMenu>
    </div>
  );
}

/** The @ menu under the block the @ was typed in (#6203, spec "@ 一個區塊"): the same floating
 * listbox as the insert menu, focus staying in the editor, under the text on a phone too. */
function MentionPopover({
  mention,
  onPick,
  onHover,
}: {
  mention: MentionMenu;
  onPick?(entry: string): void;
  onHover?(entry: string): void;
}) {
  const element = useRef<HTMLDivElement>(null);
  const { side, room } = useMenuSide(element);
  // Above the caret the bottom edge is fixed. Let late matches scroll inside the
  // opening height so adding a row cannot lift the choices already on screen.
  useLayoutEffect(() => {
    const list = element.current?.querySelector<HTMLElement>('[role=listbox]');
    if (
      side !== 'above' ||
      mention.pendingQuery === undefined ||
      !list?.querySelector('[role=option]')
    )
      return;
    list.style.maxHeight = `${list.getBoundingClientRect().height}px`;
    return () => {
      list.style.maxHeight = '';
    };
  }, [side, mention.pendingQuery]);
  useLayoutEffect(() => {
    const list = element.current?.querySelector<HTMLElement>('[role=listbox]');
    const selected = list?.querySelector<HTMLElement>('[aria-selected=true]');
    if (!list || !selected) return;
    const row = selected.getBoundingClientRect();
    const box = list.getBoundingClientRect();
    if (row.bottom > box.bottom) list.scrollTop += row.bottom - box.bottom;
    else if (row.top < box.top) list.scrollTop -= box.top - row.top;
  }, [mention.active]);
  const rowId = (entry: string) => `block-mention-${entry.replace(/[^A-Za-z0-9-]/g, '-')}`;
  const row = (entry: MentionMenu['entries'][number]) => (
    <BlockMenuItem
      key={entry.id}
      id={rowId(entry.id)}
      active={entry.id === mention.active}
      submenu={entry.mark === 'page'}
      back={entry.mark === 'back'}
      onMouseMove={movedOver(onHover, entry.id)}
      // Choosing never takes focus from the editor.
      onMouseDown={(event) => {
        event.preventDefault();
        onPick?.(entry.id);
      }}
    >
      {entry.label}
    </BlockMenuItem>
  );
  // Preserve keyboard order. A late directory answer can follow the other pages.
  const firstPage = mention.entries.findIndex((entry) => entry.mark === 'page');
  const here = firstPage < 0 ? mention.entries : mention.entries.slice(0, firstPage);
  const pages = mention.entries.filter((entry) => entry.mark === 'page');
  const late = firstPage < 0 ? [] : mention.entries.slice(firstPage + pages.length);
  const active = mention.entries.find((entry) => entry.id === mention.active)?.mark;
  return (
    <div
      ref={element}
      className="tmt-block-insert"
      data-side={side}
      style={room === undefined ? undefined : roomStyle(room)}
    >
      <BlockMenu
        kind="insert"
        label={blockWords.blockMention.label}
        placement={side}
        activeId={mention.active && rowId(mention.active)}
      >
        {here.map(row)}
        {pages.length > 0 && (
          <>
            {here.length > 0 && <BlockMenuSeparator />}
            <div role="group" aria-label={blockWords.blockMention.otherPages}>
              <BlockMenuGroup>{blockWords.blockMention.otherPages}</BlockMenuGroup>
              {pages.map(row)}
            </div>
          </>
        )}
        {late.length > 0 && <BlockMenuSeparator />}
        {late.map(row)}
        {mention.reading ? (
          <BlockMenuEmpty>{blockWords.blockMention.reading}</BlockMenuEmpty>
        ) : (
          !mention.entries.some((entry) => entry.mark !== 'back') && (
            <BlockMenuEmpty>{blockWords.blockMention.empty}</BlockMenuEmpty>
          )
        )}
        <MenuKeys action={active === 'page' ? 'open' : active === 'back' ? 'back' : 'insert'} />
      </BlockMenu>
    </div>
  );
}

/** The key hints under the insert and @ menus, as the DS block-menu tag draws them: each key a
 * DS kbd chip, then what it does. */
function MenuKeys({ action = 'insert' }: { action?: 'insert' | 'open' | 'back' }) {
  const { choose, close } = blockWords.blockInsert.keys;
  const insert = blockWords.blockInsert.keys[action];
  return (
    <BlockMenuFooter>
      <span>
        <BlockKbd>↑↓</BlockKbd> {choose}
      </span>
      <span>
        <BlockKbd>Enter</BlockKbd> {insert}
      </span>
      <span>
        <BlockKbd>Esc</BlockKbd> {close}
      </span>
    </BlockMenuFooter>
  );
}

/** The router's sandboxed renderer for a mockup's source. */
export type MountMockup = (
  host: HTMLElement,
  source: string,
  signal: AbortSignal,
  /** The stage's Light or Dark; absent follows the viewer. */
  theme?: Theme,
  /** Called when the frame settles: drawn (its components or the design system's notice) or not. */
  onReady?: () => void,
  /** Lay the markup out at its natural width, centred (an Auto stage, #7244). */
  fit?: boolean,
  /** While fitting: the narrowest width the markup fits in, each time it changes. */
  onFitWidth?: (width: number) => void,
  /** Escape pressed in the frame (a cosmetic key request). */
  onEscape?: () => void,
) => Promise<{
  destroy(): void;
  setTheme(theme?: Theme): void;
  /** The stage's Auto turned on or off, in the open frame. */
  setFit(fit: boolean): void;
  /** New markup in the open frame; `remount` asks for a fresh frame. */
  update(source: string): Promise<'applied' | 'remount' | 'superseded'>;
}>;

/**
 * A mockup block (#6005, #7244, #7449): DS `MockupBlock`'s frame around a sandboxed render frame per
 * stage, for each of its screens. The markup is untrusted page markup: it renders only in a frame, as
 * an HTML page does, and never enters the parent's DOM. A frame paints one theme, so Both draws two;
 * full screen, a size and a theme change go into the open frames, and a new source replaces them.
 */
function MockupFrame({ block, mount }: { block: BlockRecord; mount?: MountMockup }) {
  const screens = mockupScreens(block);
  const several = Array.isArray(block.props.screens);
  const sources = screens.map((screen) => screen.source).join('\u0000');
  const [failed, setFailed] = useState(false);
  // A new source, or a frame host that has come back, tries again.
  useEffect(() => setFailed(false), [sources, mount]);
  const first = screens[0]!;
  return (
    <MockupBlock
      system={typeof block.props.system === 'string' ? block.props.system : 'tmt-gui'}
      size={first.size}
      theme={first.theme}
      themed={first.themed}
      {...(several && {
        screens: screens.map(({ label, size, theme, themed, heightHint }) => ({
          label,
          size,
          theme,
          themed,
          heightHint,
        })),
        layout: mockupLayout(block),
      })}
      reportsFit
      heightKey={block.id}
      // A declared or stored height reserves space until the stage first draws; it never sizes a
      // drawn stage.
      heightHint={first.heightHint}
      labels={typeof block.props.toolbarLabels === 'string' ? block.props.toolbarLabels : undefined}
      unavailable={!mount || failed}
    >
      {mount &&
        (({ theme, full, screen, auto, fitWidth, closeFull }) => (
          <MockupCanvas
            source={screens[screen]?.source ?? ''}
            mount={mount}
            theme={theme}
            fit={auto}
            onFitWidth={fitWidth}
            onFailed={() => setFailed(true)}
            onEscape={full ? closeFull : undefined}
            // Full screen and an explicit page switch are in front of the
            // person: start at once without waiting in the page's queue.
            eager={full || (several && mockupLayout(block) !== 'grid' && screen > 0)}
          />
        ))}
    </MockupBlock>
  );
}

/** One sandboxed frame drawing a mockup's markup, showing the stage's busy mark until the frame
 * draws, then fading in. `fit` lays the markup out at its natural width, centred (Auto). The frame
 * starts near the viewport, a few at a time, and then stays: a new theme, size, box or markup goes
 * into the open frame (#7449). */
function MockupCanvas({
  source,
  mount,
  theme,
  onFailed,
  fit,
  onFitWidth,
  onEscape,
  eager = false,
}: {
  source: string;
  mount: MountMockup;
  theme?: Theme;
  onFailed?: () => void;
  fit: boolean;
  onFitWidth?: (width: number) => void;
  /** Escape pressed in the frame, while the block is in full screen. */
  onEscape?: () => void;
  /** Start now if still waiting, outside the page's queue (the full-screen view). */
  eager?: boolean;
}) {
  // The stage may draw its content again (a new size, a theme): the frame follows the node it is in.
  const [node, setNode] = useState<HTMLDivElement | null>(null);
  // A design system may take a while to read: the stage shows it is loading until the frame draws.
  const [ready, setReady] = useState(false);
  // The place the queue gave this frame, released once it has drawn or failed.
  const [started, setStarted] = useState<{ done(): void }>();
  // A source the open frame could not take asks for a fresh one.
  const [remounts, setRemounts] = useState(0);
  const themeRef = useRef(theme);
  themeRef.current = theme;
  const fitRef = useRef(fit);
  fitRef.current = fit;
  const sourceRef = useRef(source);
  sourceRef.current = source;
  const failedRef = useRef(onFailed);
  failedRef.current = onFailed;
  const fitWidthRef = useRef(onFitWidth);
  fitWidthRef.current = onFitWidth;
  const escapeRef = useRef(onEscape);
  escapeRef.current = onEscape;
  const frame = useRef<Awaited<ReturnType<MountMockup>>>(undefined);
  // The source the open frame holds.
  const drawn = useRef<string>(undefined);
  // The queue request still waiting, which an eager start gives up.
  const waiting = useRef<() => void>(undefined);
  // New markup goes into the open frame; only markup it cannot take draws a fresh frame.
  const apply = (handle: Awaited<ReturnType<MountMockup>>, next: string) => {
    drawn.current = next;
    void handle.update(next).then((result) => {
      if (result === 'remount' && frame.current === handle) setRemounts((count) => count + 1);
    });
  };
  useEffect(() => {
    if (!node) return;
    // A place taken just before unmounting is given back even if the frame never began to draw.
    let place: (() => void) | undefined;
    // The stage's spot on the page comes near, not the frame inside it. Until it draws, the frame
    // has no height and sits at the edge of the stage's clipped box: scaled down for a phone, the
    // stage clipped it out of every intersection, so it never started (390). And a design-system
    // stage scrolls its own content, so a scroller looked for from inside it can be the stage.
    const spot = node.closest('[data-tmt-ds-scope]') ?? node;
    const cancel = mockupStarts.request(spot, (done) => {
      waiting.current = undefined;
      place = done;
      setStarted({ done });
    });
    // A stage in view starts within the request itself: it waits no more, and Full screen must not
    // start it again (#9717).
    if (!place) waiting.current = cancel;
    return () => {
      waiting.current = undefined;
      cancel();
      place?.();
    };
  }, [node]);
  // Full screen starts a frame that is still waiting; one already started stays as it is.
  useEffect(() => {
    if (!eager || !waiting.current) return;
    waiting.current();
    waiting.current = undefined;
    setStarted({ done() {} });
  }, [eager]);
  useEffect(() => frame.current?.setTheme(theme), [theme]);
  useEffect(() => {
    frame.current?.setFit(fit);
    // Out of Auto, the page lays out at the stage's width: nothing to fit.
    if (!fit) fitWidthRef.current?.(0);
  }, [fit]);
  useEffect(() => {
    if (!node || !started) return;
    const controller = new AbortController();
    const settled = () => started.done();
    setReady(false);
    const draw = () => {
      if (controller.signal.aborted) return;
      setReady(true);
      settled();
    };
    const fitWidth = (width: number) => {
      if (!controller.signal.aborted) fitWidthRef.current?.(width);
    };
    const escape = () => {
      if (!controller.signal.aborted) escapeRef.current?.();
    };
    const opening = sourceRef.current;
    mount(
      node,
      opening,
      controller.signal,
      themeRef.current,
      draw,
      fitRef.current,
      fitWidth,
      escape,
    ).then(
      (handle) => {
        if (controller.signal.aborted) return handle.destroy();
        frame.current = handle;
        drawn.current = opening;
        handle.setTheme(themeRef.current);
        handle.setFit(fitRef.current);
        // Markup that changed while the frame opened goes in now.
        if (sourceRef.current !== opening) apply(handle, sourceRef.current);
      },
      () => {
        settled();
        if (!controller.signal.aborted) failedRef.current?.();
      },
    );
    return () => {
      controller.abort();
      settled();
      frame.current?.destroy();
      frame.current = undefined;
      drawn.current = undefined;
      node.replaceChildren();
    };
  }, [node, mount, started, remounts]);
  useEffect(() => {
    const handle = frame.current;
    if (handle && drawn.current !== source) apply(handle, source);
  }, [source]);
  return (
    <>
      {/* Only a frame that has started announces its loading: a page of mockups waiting for
          their turn off screen would otherwise hold one live status each. */}
      {!ready && <MockupLoading announce={started !== undefined} />}
      <div ref={setNode} className="tmt-block-mockup-frame" aria-busy={!ready || undefined} />
    </>
  );
}

/**
 * A table block: its cells draw their marks at rest and are edited in place as a block's text is
 * (the one editor moves to the focused cell), and a table with no rows offers Add a row. A click on a cell
 * focuses it; the row and column come from the cell's own marker, never from its text.
 */
const COLUMN_MENU = ['rename', 'move-left', 'move-right', 'add', 'remove'] as const;
type ColumnMenuKey = (typeof COLUMN_MENU)[number];
const ROW_MENU: readonly TableRowAction[] = ['above', 'below', 'remove'];
/** The longest cell, in characters, of a column that hugs its content. */
const SHORT_CELL = 16;

/** A table block: each cell edits in place, and the column and row menus (the design system's
 * menu) add, rename, move and remove columns and add or remove rows. */
function Table({
  block,
  tree,
  editing,
  onTyped,
  readonly,
  onFocusCell,
  textFits,
  onFull,
  onCellKey,
  onAddRow,
  onRowAction,
  onColumnAction,
  references,
  onLink,
  blockPageHref,
}: StructuredPageProps & { block: BlockRecord }) {
  const columns = tableColumns(block.props);
  const rows = tree.rows(block.id);
  const editable = !readonly && onFocusCell !== undefined;
  // A column of short labels never breaks; the table shares the rest of its width as the
  // reference table does.
  const short = (column: TableColumn) =>
    [column.name, ...rows.map((row) => row.cells?.[column.id] ?? '')].every(
      (value) => [...value].length <= SHORT_CELL,
    );
  // The column whose name is being typed, after Rename or a new column.
  const [renaming, setRenaming] = useState<string>();
  const columnChoice = (column: TableColumn, index: number, key: ColumnMenuKey) => {
    const edit = (value: TableColumnEdit) => onColumnAction?.(block.id, value);
    switch (key) {
      case 'rename':
        return setRenaming(column.id);
      case 'move-left':
        // After the column two to the left, or first.
        return edit({
          action: 'move-column',
          column: column.id,
          after: index > 1 ? columns[index - 2]!.id : null,
        });
      case 'move-right':
        return edit({ action: 'move-column', column: column.id, after: columns[index + 1]!.id });
      case 'add': {
        const id = newColumnId();
        edit({
          action: 'add-column',
          column: { id, name: blockWords.blockTable.newColumn(columns.length + 1) },
          after: column.id,
        });
        return setRenaming(id);
      }
      case 'remove':
        return edit({ action: 'remove-column', column: column.id });
    }
  };
  const columnMenu = (column: TableColumn, index: number) => (
    <PageMenu<ColumnMenuKey>
      label={blockWords.blockTable.columnActions(column.name)}
      items={COLUMN_MENU.map((key) => {
        const t = blockWords.blockTable;
        switch (key) {
          case 'rename':
            return { key, label: t.rename };
          case 'move-left':
            return index === 0
              ? { key, label: t.moveLeft, disabled: true, disabledReason: t.firstColumn }
              : { key, label: t.moveLeft };
          case 'move-right':
            return index === columns.length - 1
              ? { key, label: t.moveRight, disabled: true, disabledReason: t.lastColumn }
              : { key, label: t.moveRight };
          case 'add':
            return { key, label: t.addColumn, separated: true };
          case 'remove':
            return columns.length === 1
              ? { key, label: t.removeColumn, disabled: true, disabledReason: t.lastOne }
              : { key, label: t.removeColumn };
        }
      })}
      onSelect={(key) => columnChoice(column, index, key)}
    />
  );
  const heading = (column: TableColumn) => {
    if (renaming !== column.id) return column.name;
    const done = (name?: string) => {
      setRenaming(undefined);
      const value = name?.trim();
      if (value && value !== column.name)
        onColumnAction?.(block.id, { action: 'rename-column', column: column.id, name: value });
    };
    // The field lies over the heading's own box, so the columns keep their widths.
    return (
      <span className="tmt-block-table-rename">
        <span aria-hidden="true">{column.name}</span>
        <Input
          className="tmt-block-table-rename-field"
          aria-label={blockWords.blockTable.columnName}
          defaultValue={column.name}
          autoFocus
          onFocus={(event) => event.currentTarget.select()}
          onBlur={(event) => done(event.currentTarget.value)}
          onKeyDown={(event) => {
            // The name field's keys are its own, never the page's block keys.
            event.stopPropagation();
            if (event.key === 'Enter') done(event.currentTarget.value);
            if (event.key === 'Escape') done();
          }}
        />
      </span>
    );
  };
  return (
    <div
      className="tmt-block-table-cells"
      onClick={(event) => {
        if (!editable) return;
        const marker = (event.target as HTMLElement)
          .closest('td, th')
          ?.querySelector<HTMLElement>('[data-cell-row]');
        const { cellRow, cellColumn } = marker?.dataset ?? {};
        if (cellRow && cellColumn) onFocusCell(block.id, cellRow, cellColumn);
      }}
    >
      <TableBlock
        label={typeof block.props.label === 'string' ? block.props.label : 'Table'}
        density={block.props.density === 'compact' ? 'compact' : 'roomy'}
        columns={columns.map((column, index) => ({
          key: column.id,
          name: column.name,
          ...(column.hideNarrow && { hideNarrow: true }),
          ...((column.width === 'narrow' || short(column)) && { nowrap: true }),
          ...(editable &&
            onColumnAction && {
              name: heading(column),
              action: columnMenu(column, index),
            }),
        }))}
        rowKeys={rows.map((row) => row.id)}
        {...(editable &&
          onRowAction && {
            rowActionsLabel: blockWords.blockTable.rowActionsHeading,
            rowActions: rows.map((row, index) => (
              <PageMenu<TableRowAction>
                key={row.id}
                label={blockWords.blockTable.rowActions(index + 1)}
                items={ROW_MENU.map((key) => ({
                  key,
                  label:
                    key === 'above'
                      ? blockWords.blockTable.insertAbove
                      : key === 'below'
                        ? blockWords.blockTable.insertBelow
                        : blockWords.blockTable.removeRow,
                  ...(key === 'remove' && { separated: true }),
                }))}
                onSelect={(key) => onRowAction(block.id, row.id, key)}
              />
            )),
          })}
        rows={rows.map((row, index) =>
          columns.map((column) => {
            const value = row.cells?.[column.id] ?? '';
            return !readonly && editing?.id === row.id && editing.column === column.id ? (
              <div key={column.id} data-cell-row={row.id} data-cell-column={column.id}>
                <BlockTextEditor
                  textFits={textFits}
                  references={references}
                  maxBytes={BLOCK_CELL_BYTES}
                  onFull={() => onFull?.(true)}
                  label={blockWords.blockTable.cell(column.name, index + 1)}
                  text={editing.text}
                  caret={editing.caret}
                  version={editing.version}
                  from={editing.from}
                  follows={editing.follows}
                  draw={editing.draw}
                  first={editing.first}
                  onTyped={(text, caret) => onTyped?.(row.id, text, caret)}
                  onKey={(event, text, at, range) => onCellKey?.(event, text, at, range) ?? false}
                />
              </div>
            ) : (
              // A line feed in a cell draws as a line break, as in a block's text and the export.
              <span key={column.id} data-cell-row={row.id} data-cell-column={column.id}>
                <MarkedText
                  text={value}
                  marks={row.cellMarks?.[column.id]}
                  derivedLinks={
                    references && ticketLinks(value, row.cellMarks?.[column.id], references.href)
                  }
                  onDerivedLink={references?.open}
                  blockHref={(id, page) => (page ? blockPageHref?.(page, id) : `#block-${id}`)}
                  onLink={onLink}
                />
              </span>
            );
          }),
        )}
        empty={
          editable && columns.length ? (
            <Button size="sm" variant="ghost" onClick={() => onAddRow?.(block.id)}>
              {blockWords.blockTable.addRow}
            </Button>
          ) : undefined
        }
      />
    </div>
  );
}

/** A question block where nothing can be answered: its question and choices only. */
function ReadOnlyQuestion({ block }: { block: BlockRecord }) {
  const question = blockQuestion(block);
  return (
    <QuestionBlock
      title={question.title}
      description={renderedDescription(question.description)}
      agent={question.agent}
      kind={question.kind === 'long' ? 'short' : question.kind}
      choices={blockAnswerChoices(question)}
      other={question.other}
    />
  );
}

/** A question on a page shared with a guest (#8764): what the owner was asked, and the answer the
 * block stores. Nothing here can be picked, because only the owner answers. */
function GuestQuestion({ block }: { block: BlockRecord }) {
  const question = blockQuestion(block);
  const { state, answer } = block.props;
  const answered = state === 'answered' && typeof answer === 'string';
  const choices = blockAnswerChoices(question);
  return (
    <section className="tmt-block-question" role="group" aria-label={question.title}>
      <div className="tmt-block-question-mark" aria-hidden="true">
        {answered ? '✓' : '?'}
      </div>
      <div className="tmt-block-question-content">
        <div className="tmt-block-question-eyebrow">
          {answered ? strings.guest.questionAnswered : strings.guest.question}
        </div>
        <h3 className="tmt-block-question-heading">{question.title}</h3>
        {question.description && (
          <div className="tmt-block-question-description">
            {renderedDescription(question.description)}
          </div>
        )}
        {answered ? (
          <p className="guest-question-answer">{answer}</p>
        ) : (
          choices.length > 0 && (
            <ul className="guest-question-choices">
              {choices.map((choice, index) => (
                <li key={`${choice}-${index}`}>{choice}</li>
              ))}
            </ul>
          )
        )}
      </div>
    </section>
  );
}

/** A callout's tone from its props: one the design system draws, else `working`. */
const calloutTone = (tone: unknown): CalloutTone =>
  typeof tone === 'string' && Object.hasOwn(calloutLabels, tone)
    ? (tone as CalloutTone)
    : 'working';

const headingLevel = (block: BlockRecord): 2 | 3 => (block.props.level === 3 ? 3 : 2);

/** A heading with its topic chip before it and its section's count after it, both outside its
 * editor; a heading with neither stands alone. */
function SectionHeading({
  block,
  chip,
  children,
  after,
}: {
  block: string;
  chip?: ReactNode;
  children: ReactNode;
  /** What stands behind the title and the count. */
  after?: ReactNode;
}) {
  const section = usePageFact('sections')?.get(block);
  if (!section && !chip && !after) return children;
  const view = section && sectionProgress(section);
  return (
    <div className="structured-section-heading">
      {chip}
      {children}
      {view && (
        <span className="structured-section-count" contentEditable={false} data-tone={view.tone}>
          {view.count}
        </span>
      )}
      {after}
    </div>
  );
}

/** Whether `target` is in the title row of `block` itself, not of a block in it. */
const onTitle = (target: Element, block: Element) =>
  target.closest('.structured-section-heading')?.closest('[data-block-id]') === block;

function TopicOwner({ block }: { block: BlockRecord }) {
  const owner = block.props.owner as { name: string } | undefined;
  return (
    owner && (
      <span className="structured-topic-owner">
        <Bot aria-hidden />
        {owner.name}
      </span>
    )
  );
}

/** What a topic says besides its title, while the pointer or the caret is there: its code, its
 * agent and its menu (#9479). The place is always kept, so nothing moves. */
function TopicDetails({
  block,
  code,
  menuOpen,
  onCopy,
  onMenu,
}: {
  block: BlockRecord;
  code?: string;
  menuOpen: boolean;
  onCopy?(): void;
  onMenu?(): void;
}) {
  return (
    <span
      className="structured-topic-details"
      contentEditable={false}
      data-open={menuOpen || undefined}
    >
      <span className="structured-topic-facts">
        {code &&
          (onCopy ? (
            <button
              type="button"
              className="structured-topic-code"
              aria-label={strings.topic.copyReference(code)}
              onClick={onCopy}
            >
              {code}
            </button>
          ) : (
            <span className="structured-topic-code">{code}</span>
          ))}
        <TopicOwner block={block} />
      </span>
      {onMenu && (
        <BrowserIconAction
          type="button"
          variant="text"
          label={strings.topic.menu}
          icon={<Ellipsis />}
          aria-expanded={menuOpen}
          onActivate={onMenu}
        />
      )}
    </span>
  );
}

/** An archived topic is one quiet line: its blocks are on a page of their own (#9479). */
function ArchivedTopic({
  block,
  code,
  href,
  editor,
}: {
  block: BlockRecord;
  code?: string;
  href?: string;
  editor?: ReactNode;
}) {
  const { at } = block.props.archived as { at: number };
  return (
    <div className="structured-topic-archived">
      <Archive aria-hidden />
      {editor ? (
        <div>{editor}</div>
      ) : href ? (
        <a href={href}>{block.text}</a>
      ) : (
        <span>{block.text}</span>
      )}
      {code && <span className="structured-topic-code">{code}</span>}
      <span className="structured-topic-date">{strings.topic.archived(at)}</span>
    </div>
  );
}

/** A question answered through the page; on a page without its discussion it only shows. */
function PageQuestion({
  topicAgent,
  ...props
}: Omit<ComponentProps<typeof StructuredQuestion>, 'page'> & { topicAgent?: RegisteredAgent }) {
  const page = useQuestionPage(topicAgent);
  return page ? (
    <StructuredQuestion {...props} page={page} />
  ) : (
    <ReadOnlyQuestion block={props.block} />
  );
}

function TodoNumber({ block }: { block: string }) {
  const number = usePageFact('todoNumbers')?.[block];
  return (
    number && (
      <>
        <span className="tmt-block-todo-number">{number}</span>{' '}
      </>
    )
  );
}

function PageDiagram({
  onTell,
  topicAgent,
  ...props
}: Omit<ComponentProps<typeof DiagramBlock>, 'tellLabel' | 'tellBlocked'> & {
  topicAgent?: RegisteredAgent;
}) {
  const offered = usePageFact('diagramTell');
  // Another agent is told, so it does not wait for the page's owner.
  const tell =
    offered && topicAgent
      ? { label: strings.diagram.tell(topicAgent.name), blocked: undefined }
      : offered;
  return (
    <DiagramBlock
      {...props}
      {...(tell && { tellLabel: tell.label, tellBlocked: tell.blocked, onTell })}
    />
  );
}

function PageWorkBundle({
  bundle,
  onOpenTicket,
}: {
  bundle: ReturnType<typeof workBundleProps>;
  onOpenTicket(ticket: { href: string }): void;
}) {
  // Page metadata is the owner's: only the gated source (owner-only content) gives it.
  const source = usePageFact('workSource');
  return source && bundle.page ? (
    <ConnectedWorkBundle {...bundle} source={source} onOpenTicket={onOpenTicket} />
  ) : (
    <WorkBundle {...bundle} state="unavailable" onOpenTicket={onOpenTicket} />
  );
}

const OwnerPageView = (props: Omit<ComponentProps<typeof ParentPageView>, 'source'>) => (
  <ParentPageView {...props} source={usePageFact('pageViewSource')} />
);

function Content({
  block,
  tree,
  editing,
  onTyped,
  onKey,
  number,
  page,
  state,
  popovers,
  ...rest
}: Omit<BlockPage, 'startDrag' | 'wasDrag' | 'focus'> &
  Omit<BlockState, 'drag' | 'hovered'> &
  Pick<PageBlockProps, 'block' | 'tree' | 'number' | 'page' | 'state'> & {
    pointer: Pointer;
    /** A topic's menus, which open under its title. */
    popovers?: ReactNode;
  }): ReactNode {
  // Only the block being typed in shows its placeholder: an empty block at rest reads as space. A
  // page that takes no edits draws what it holds: typing that has not landed waits, kept, unshown
  // (#6820).
  const typing = !rest.readonly && editing?.id === block.id;
  const topicAgent = () => topicOwner((id) => tree.get(id), block.id);
  const placeholder =
    block.type === 'paragraph'
      ? blockWords.blockText.paragraph
      : block.type === 'heading' || block.type === 'topic'
        ? blockWords.blockText.heading
        : undefined;
  const references = block.type === 'code' ? undefined : rest.references;
  const text = typing ? (
    <BlockTextEditor
      textFits={rest.textFits}
      onFull={() => rest.onFull?.()}
      label={
        rest.waiting?.id === block.id
          ? blockWords.blockEdit.typeOver(rest.waiting.count)
          : blockLabel(block)
      }
      text={editing.text}
      references={references}
      marks={
        block.text === editing.text
          ? block.marks
          : marksTyped(block.text ?? '', editing.text, block.marks)
      }
      ahead={block.text !== editing.text}
      caret={editing.caret}
      version={editing.version}
      from={editing.from}
      follows={editing.follows}
      draw={editing.draw}
      first={editing.first}
      placeholder={placeholder}
      onTyped={(value, caret) => onTyped?.(block.id, value, caret)}
      onKey={(event, value, caret, range) => onKey?.(block.id, event, value, caret, range) ?? false}
      onLink={(href) => rest.onLink?.(href, true)}
      onPasteUrl={(url, value, range) => rest.onPasteUrl?.(block.id, url, value, range) ?? false}
      onSetLink={
        rest.onSetLink && richType(block.type)
          ? (url, value, range) => rest.onSetLink?.(block.id, url, value, range) ?? false
          : undefined
      }
      onPasteStructure={(html, plain, value, range) =>
        rest.onPasteStructure?.(block.id, html, plain, value, range) ?? false
      }
    />
  ) : // Empty text stays empty, so the part keeps its one-line height (`data-empty`).
  block.text ? (
    <MarkedText
      text={block.text}
      marks={block.marks}
      derivedLinks={references && ticketLinks(block.text, block.marks, references.href)}
      onDerivedLink={references?.open}
      blockHref={(id, page) => (page ? rest.blockPageHref?.(page, id) : `#block-${id}`)}
      onLink={rest.onLink}
    />
  ) : (
    block.text
  );
  // Turn into question… (#7452): the block's place holds the question's editor until it closes.
  if (!rest.readonly && rest.onTurnIntoQuestion && rest.turning === block.id)
    return (
      <TurnIntoQuestion
        topicAgent={topicAgent()}
        title={block.text ?? ''}
        onDone={(draft) => rest.onTurnIntoQuestion?.(block.id, draft)}
      />
    );
  switch (block.type) {
    case 'topic': {
      const code = rest.topicCodes?.get(block.id);
      if (block.props.archived !== undefined)
        return (
          <ArchivedTopic
            block={block}
            code={code}
            editor={typing && text}
            href={rest.blockPageHref?.(block.id, block.id).split('#')[0]}
          />
        );
      return (
        <div className="structured-topic">
          <div className="structured-topic-title">
            <SectionHeading
              block={block.id}
              after={
                <TopicDetails
                  block={block}
                  code={code}
                  menuOpen={rest.blockMenu?.id === block.id}
                  onCopy={
                    rest.onCopyTopicReference && (() => rest.onCopyTopicReference?.(block.id))
                  }
                  onMenu={
                    rest.readonly || !rest.onOpenBlockMenu
                      ? undefined
                      : () => rest.onOpenBlockMenu?.(block.id)
                  }
                />
              }
            >
              <HeadingBlock level={2} placeholder="" editing={typing}>
                {text}
              </HeadingBlock>
            </SectionHeading>
            {popovers}
          </div>
          <Blocks tree={tree} parent={block.id} page={page} state={state} />
          {rest.pointer.drag?.target?.parent === block.id &&
            !rest.pointer.drag.target.lineBefore && <BlockDropLine />}
        </div>
      );
    }
    case 'heading': {
      const heading = (
        <HeadingBlock level={headingLevel(block)} placeholder="" editing={typing}>
          {text}
        </HeadingBlock>
      );
      const topic = isTopic(block);
      const code = topic ? rest.topicCodes?.get(block.id) : undefined;
      const title = (
        <SectionHeading
          block={block.id}
          chip={
            topic && (
              <span className="structured-topic-chip tmt-ui-chip" contentEditable={false}>
                <span className="tmt-ui-chip-label">{code ?? strings.topic.chip}</span>
                {code && rest.onCopyTopicReference && (
                  <BrowserIconAction
                    type="button"
                    variant="text"
                    label={strings.topic.copyReference(code)}
                    icon={<Copy />}
                    onActivate={() => rest.onCopyTopicReference?.(block.id)}
                  />
                )}
              </span>
            )
          }
        >
          {heading}
        </SectionHeading>
      );
      return title;
    }
    case 'list': {
      const numbered = block.props.style === 'number';
      return (
        <ListItemBlock
          marker={numbered ? 'number' : 'bullet'}
          number={number}
          indent={indentOf(block)}
        >
          {text}
        </ListItemBlock>
      );
    }
    case 'todo':
      return (
        <TodoBlock
          checked={block.props.checked === true}
          label={block.text || blockWords.blockText.todo}
          indent={indentOf(block)}
          onCheckedChange={
            rest.readonly || !rest.onChecked
              ? undefined
              : (checked: boolean) => rest.onChecked?.(block.id, checked)
          }
          editing={typing}
        >
          <TodoNumber block={block.id} />
          {/* Its own element, so the caret finds the text beside the number (#9057). */}
          {typing ? text : <span>{text}</span>}
        </TodoBlock>
      );
    case 'card':
      return (
        <CardBlock
          variant={block.props.variant === 'section' ? 'section' : 'card'}
          title={typeof block.props.title === 'string' ? block.props.title : undefined}
          meta={typeof block.props.meta === 'string' ? block.props.meta : undefined}
          collapsible={block.props.collapsible === true}
          collapsed={block.props.collapsed === true}
        >
          <Blocks tree={tree} parent={block.id} page={page} state={state} />
          {rest.pointer.drag?.target?.parent === block.id &&
            !rest.pointer.drag.target.lineBefore && <BlockDropLine />}
        </CardBlock>
      );
    case 'table':
      return <Table block={block} tree={tree} editing={editing} onTyped={onTyped} {...rest} />;
    case 'callout':
      return (
        <Callout
          tone={calloutTone(block.props.tone)}
          label={typeof block.props.label === 'string' ? block.props.label : undefined}
          heading={typeof block.props.heading === 'string' ? block.props.heading : undefined}
        >
          {text}
        </Callout>
      );
    case 'quote':
      return <QuoteBlock>{text}</QuoteBlock>;
    case 'divider':
      return <DividerBlock />;
    case 'paragraph':
      return (
        <TextBlock placeholder="" editing={typing}>
          {text}
        </TextBlock>
      );
    case 'code':
      // The design system's code box and body (#6749); a page's code block has no head yet.
      return <CodeTextBlock editing={typing}>{text}</CodeTextBlock>;
    case 'work-bundle': {
      const bundle = workBundleProps(block);
      const openTicket = (ticket: { href: string }) => rest.onLink?.(ticket.href, true);
      return <PageWorkBundle bundle={bundle} onOpenTicket={openTicket} />;
    }
    case 'chart':
      // Data only, checked by the page's schema before it reaches here (#6746).
      return <ChartBlock {...(block.props as unknown as ChartBlockProps)} />;
    case 'diagram':
      return (
        <PageDiagram
          id={block.id}
          topicAgent={topicAgent()}
          title={typeof block.props.title === 'string' ? block.props.title : undefined}
          source={block.text ?? ''}
          editing={typing}
          onTell={(message, trigger) => rest.onTellDiagram?.(block.id, message, trigger)}
        >
          {text}
        </PageDiagram>
      );
    case 'page-view': {
      const spec = pageViewSpec(block);
      // Authored rows draw as plain values; a live view is the parent's owner list, gated.
      if (Array.isArray(block.props.rows))
        return (
          <PageView
            title={spec.title}
            rows={authoredPageViewRows(block.props.rows, {
              filters: spec.filters,
              sort: spec.sort,
              limit: spec.limit,
            })}
            filters={spec.filters.map((filter, index) => ({
              id: String(index),
              label: `${filter.field}: ${filter.value}`,
            }))}
            state={spec.state === 'auto' ? 'ready' : spec.state}
            groupBy={spec.groupBy}
            columns={spec.columns.length ? spec.columns : undefined}
            density={spec.density}
            selectable={spec.selectable}
            selected={spec.selected}
          />
        );
      if (rest.guest) return <p className="guest-list-closed">{strings.guest.listClosed}</p>;
      return <OwnerPageView spec={spec} />;
    }
    case 'question':
      if (rest.guest) return <GuestQuestion block={block} />;
      // A writer edits it in place; answers go through the page's answer path; without one (a
      // reader) it only shows.
      if (!rest.readonly && rest.onQuestionEdit && rest.authoring === block.id)
        return (
          <QuestionEditor
            block={block}
            topicAgent={topicAgent()}
            onEdit={(edit) => rest.onQuestionEdit?.(block.id, edit)}
            onDone={() => rest.onAuthor?.(undefined)}
          />
        );
      return (
        <PageQuestion
          block={block}
          topicAgent={topicAgent()}
          onDescribe={
            !rest.readonly && rest.onQuestionEdit && rest.onAuthor
              ? () => rest.onAuthor?.(block.id)
              : undefined
          }
        />
      );
    case 'mockup':
      return <MockupFrame block={block} mount={rest.mountMockup} />;
    case 'image':
      return (
        <StructuredImages
          block={block}
          upload={rest.uploads?.get(block.id)}
          onDownload={rest.onDownloadFile}
        />
      );
    default:
      // A type this editor does not draw (a newer one): its name, muted.
      return <TextBlock tone="muted">{block.type}</TextBlock>;
  }
}

/** What the comment markers are placed from: each anchor's block, thread, number, state and quote. */
function annotationKey(
  annotations: ReadonlyMap<string, readonly StructuredAnnotation[]> | undefined,
) {
  let key = '';
  for (const [block, list] of annotations ?? [])
    for (const { id, ordinal, open, quote } of list)
      key += `${block} ${id} ${ordinal} ${open ? 1 : 0} ${quote ? JSON.stringify(quote) : ''}\n`;
  return key;
}
