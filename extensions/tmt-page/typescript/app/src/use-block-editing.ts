import {
  type ClipboardEvent,
  type KeyboardEvent,
  use,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  useLayoutEffect,
} from 'react';
import { flushSync } from 'react-dom';
import { blockKeyAction, insertGroups, nextBlockMenuItem } from '@tmt/browser-ui/blocks';
import {
  type BlockOp,
  type BlockRecord,
  type Parent,
  isArchived,
  isBlockType,
  PAGE_PARENT,
  TEXT_TYPES,
  type TableColumnEdit,
  type TableRowAction,
  type TextMark,
  tableColumns,
  type EntryType,
} from './block-model.js';
import { OWN_FIELD } from './use-block-range.js';
import {
  filterInsert,
  insertType,
  opensInsert,
  WHITEBOARD,
  type InsertEntry,
} from './block-insert.js';
import { BlockHistory, RUN_PAUSE_MS } from './block-history.js';
import {
  addRow,
  allOf,
  deleteBlocks,
  duplicateBlock,
  editQuestion,
  insertBlock,
  insertOver,
  inverseOps,
  joinBlock,
  joinTarget,
  leaveTopic,
  topicBefore,
  madeAgain,
  markTopic,
  newTopics,
  dropBlock,
  newQuestionProps,
  nudgeBlocks,
  QUESTION_TITLE_POINTS,
  type QuestionEdit,
  questionRefusal,
  splitBlock,
} from './block-ops.js';
import {
  type BlockSelection,
  extendSelection,
  besides,
  extendTo,
  neighbour,
  selectBlock,
  selectedIds,
  settleSelection,
} from './block-selection.js';
import type { BlockDraftSession } from './block-drafts.js';
import {
  BlockTextSync,
  caretThrough,
  type Shown,
  type TableCell,
  TEXT_FLUSH_MS,
  TEXT_MAX_WAIT_MS,
} from './block-text-sync.js';
import { WHOLE_CHANGE_BYTES, type OrderedTexts, type TooLarge } from './page-channel.js';
import { marked, replaceText, typedMarks } from './block-marks.js';
import {
  indentBlock,
  indentOf,
  pasteBlocks,
  retypeBlock,
  turnIntoQuestion,
  type QuestionDraft,
  type TurnInto,
} from './block-ops.js';
import {
  caretX,
  type Direction,
  drawnAs,
  drawnBlocks,
  entry,
  lineStep,
  nextStop,
  placeCaret,
  revealCaret,
  type Stop,
  wayOut,
  stops,
  textElement,
} from './block-caret.js';
import type { DropTarget } from './block-drop.js';
import { copiedBlocks, cutBlocks, lostBlocks, type LostKind, pasteOver } from './block-copy.js';
import {
  flat,
  insertPasted,
  isCutTopic,
  pasted,
  plainText,
  type PastedBlock,
} from './block-paste.js';
import type { TextRange } from './block-text-editor.js';
import { applyOps } from './block-apply.js';
import { MARKDOWN_CLOSERS, typedMarkdown } from './block-markdown.js';
import { textMerge } from '@tmt/colab-client';
import {
  BLOCK_CELL_BYTES,
  BLOCK_TEXT_BYTES,
  BLOCKS,
  RETYPE_TYPES,
  type RichText,
  autolinkBefore,
  isFlag,
  richType,
  validMarkValue,
} from './blocks.js';
import { byteLength } from './closed.js';
import { BlockTree } from './block-tree.js';
import { attachment } from '@tmt/colab-client';
import {
  AttachmentStaleError,
  AttachmentUploadError,
  type StoredAttachment,
} from './attachment-service.js';
import { AgentPresentation, type DirectorySource, useAgentDirectory } from './agent-directory.js';
import { AttachmentReadError } from './attachments.js';
import {
  BlockFileRefused,
  type BlockFiles,
  fileBlock,
  fitsAttachments,
  readBlockFile,
  storedBlock,
} from './block-uploads.js';
import { showsFile } from './blocks-attachments.js';
import {
  SaveHeld,
  SaveKept,
  SaveNotApplied,
  SaveOutcomeUnknown,
  SaveRefused,
  SHARED_ELSEWHERE,
  canSendAgain,
} from './save.js';
import { text as strings } from './strings.js';
import { blockWords } from './block-strings.js';
import { isTopic } from './topics.js';
import {
  type MentionEntry,
  mentionEntries,
  topicMentionEntries,
  type MentionPagesState,
  mentionQuery,
} from './block-mention.js';
import { type MentionPages, PAGE_READ_MS } from './mention-pages.js';

/** The insert menu's entries: the design system's catalog, the one the menu draws. */
const INSERT_ENTRIES: readonly InsertEntry[] = [
  ...insertGroups.flatMap((group) =>
    group.items.map(({ id, label, shortcut }) => ({ id, label, shortcut, group: group.name })),
  ),
  // The catalog's last group is Media.
  WHITEBOARD,
];

/** Whether `op` writes the text that the editor `at` holds: a block's, or a table cell's. */
function writesText(op: BlockOp, { id, column }: { id: string; column?: string }): boolean {
  if (op.op === 'table') return op.action === 'set-cell' && op.row === id && op.column === column;
  return op.op === 'restore' || (op.op === 'text' && 'set' in op)
    ? op.id === id && column === undefined
    : false;
}

/** The text `current` edits as `tree` draws it: a block's text, or a cell's; none when the tree
 * does not draw it (deleted, or not on the page yet). */
function drawnText(
  tree: BlockTree,
  { id, cell }: { id: string; cell?: TableCell },
): string | undefined {
  if (!cell) {
    const block = tree.get(id);
    return block && tree.visible(id) ? (block.text ?? '') : undefined;
  }
  const { table, column } = cell;
  if (!tree.visible(table) || !tableColumns(tree.get(table)!.props).some((c) => c.id === column))
    return undefined;
  const row = tree.rows(table).find((r) => r.id === id);
  return row && (row.cells?.[column] ?? '');
}

/** The insert menu open on a block: what follows `/` filters it. */
export interface InsertMenu {
  id: string;
  entries: InsertEntry[];
  /** The picker was opened by Add, before any block was inserted. */
  direct?: boolean;
  /** The active entry's id. */
  active?: string;
}

/** The @ menu open in the focused block (#6203): what follows the @ filters it. */
export interface MentionMenu {
  id: string;
  entries: MentionEntry[];
  /** The active entry's id. */
  active?: string;
  /** A query opened while waiting for the directory. */
  pendingQuery?: string;
  /** Another page's blocks are being read (#6208). */
  reading?: boolean;
}

/** The active row: the one the keys or pointer chose, else the first that is not the way back. */
function activeMention(entries: readonly MentionEntry[], active?: string): string | undefined {
  if (active && entries.some((entry) => entry.id === active)) return active;
  return (entries.find((entry) => entry.mark !== 'back') ?? entries[0])?.id;
}

/** The block menu's actions this editor runs, in the design system's catalog order (Move to…, copy
 * link and @ this block come with their own steps). */
export const BLOCK_MENU_ACTIONS = ['move-up', 'move-down', 'duplicate', 'delete'] as const;
/** A heading's section setting (#6619): not progress, or counted automatically. Progress is
 * counted from to-dos, never marked done by hand (#6997). */
export const HEADING_MENU_ACTIONS = ['progress-off', 'progress-auto'] as const;
/** An H2's topic mark (#7243). Neither way asks first, since ⌘Z brings it back. */
export const TOPIC_MENU_ACTIONS = ['topic-on', 'topic-off'] as const;
/** What Turn into offers (#6742), in its list's order. */
export const TURN_INTO: readonly TurnInto[] = [
  'paragraph',
  'heading-2',
  'heading-3',
  'list',
  'todo',
  'quote',
  'callout',
  'code',
  'question',
];
export type BlockMenuAction =
  | (typeof BLOCK_MENU_ACTIONS)[number]
  | (typeof HEADING_MENU_ACTIONS)[number]
  | (typeof TOPIC_MENU_ACTIONS)[number]
  | 'topic-archive'
  | 'topic-agent'
  | 'edit-question'
  | 'copy-link'
  | 'open-topic'
  | 'comment'
  | 'turn-into'
  | 'earlier-text'
  | 'turn-back'
  | `turn-${TurnInto}`;
/** What a text block is now, as Turn into names it. */
const turnedAs = (block: { type: string; props: Record<string, unknown> }) =>
  block.type === 'heading' ? `heading-${block.props.level === 3 ? 3 : 2}` : block.type;
/** The block menu's items for a block: a text block adds Turn into (#6742), a heading the section
 * settings it is not on, and an H2 its topic mark (#7243). With `list` open, Turn into's own list:
 * the way back, then the types. */
export function blockMenuActions(
  block?: { type: string; props: Record<string, unknown> },
  list?: 'turn-into',
  canComment = false,
  canCopy = false,
  hasEarlier = false,
  /** What a guest of the page may do with the block (`guestMay`). */
  guest?: GuestMay,
  /** Whether a heading here can become a topic (`mayBeTopic`). */
  canTopic = true,
  /** Whether a topic here can be opened on its own. */
  canOpen = false,
  /** Whether a topic here can be archived: by the page's owner, where the serve can do it. */
  canArchive = false,
  /** Whether another agent can be given a topic here. */
  canAgent = false,
): readonly BlockMenuAction[] {
  const retype = Boolean(block && (RETYPE_TYPES as readonly string[]).includes(block.type));
  if (list === 'turn-into' && block && retype)
    return [
      'turn-back',
      // Code holds no question (#7452).
      ...TURN_INTO.filter(
        (into) =>
          into !== turnedAs(block) && (into !== 'question' || (block.type !== 'code' && !guest)),
      ).map((into) => `turn-${into}` as const),
    ];
  // Edit question and Turn into go before Delete, which stays last of the block's own actions.
  const own: readonly BlockMenuAction[] =
    guest === 'move'
      ? ['move-up', 'move-down']
      : block?.type === 'question'
        ? ['move-up', 'move-down', 'duplicate', 'edit-question', 'delete']
        : retype
          ? [
              'move-up',
              'move-down',
              'duplicate',
              'turn-into',
              ...(hasEarlier ? (['earlier-text'] as const) : []),
              'delete',
            ]
          : block?.type === 'topic' && (!newTopics.allowed || isArchived(block))
            ? BLOCK_MENU_ACTIONS.filter((action) => action !== 'duplicate')
            : BLOCK_MENU_ACTIONS;
  const comment: readonly BlockMenuAction[] = canComment ? ['comment'] : [];
  const link: readonly BlockMenuAction[] = canCopy ? ['copy-link'] : [];
  const open: readonly BlockMenuAction[] =
    canOpen && block?.type === 'topic' && !isArchived(block) ? ['open-topic'] : [];
  // A topic is a ticket: it opens, and its link comes next.
  const actions =
    block?.type === 'topic'
      ? [...open, ...link, ...comment, ...own]
      : [...comment, ...link, ...own];
  if (block?.type === 'topic' && newTopics.allowed && !guest && !isArchived(block))
    // Its blocks stay, so it is no kind of Delete, which is last.
    return [
      ...actions.filter((action) => action !== 'delete'),
      ...(canAgent ? (['topic-agent'] as const) : []),
      'topic-off',
      ...(canArchive ? (['topic-archive'] as const) : []),
      'delete',
    ];
  if (block?.type !== 'heading') return actions;
  const current = block.props.progress === 'off' ? 'progress-off' : 'progress-auto';
  const topic: readonly BlockMenuAction[] =
    guest || block.props.level === 3
      ? []
      : isTopic(block)
        ? ['topic-off']
        : canTopic
          ? ['topic-on']
          : [];
  return [...actions, ...topic, ...HEADING_MENU_ACTIONS.filter((action) => action !== current)];
}

/** A topic holds no topic (#9479): not on its own page (`inTopic`), and not under it on the page. */
export function mayBeTopic(tree: BlockTree, id: string, inTopic = false): boolean {
  if (inTopic) return false;
  for (let at = tree.parentOf(id); at !== undefined && at !== PAGE_PARENT; at = tree.parentOf(at))
    if (tree.get(at)?.type === 'topic') return false;
  return true;
}

export type GuestMay = 'move' | 'edit';
/** What a guest may do with each type of block (#8764), as the serve's `guestEdits` says: HTML runs in
 * everyone's page, and a question or a work item is a decision. */
const GUEST_MAY: Readonly<Record<EntryType, GuestMay>> = {
  paragraph: 'edit',
  quote: 'edit',
  divider: 'edit',
  heading: 'edit',
  list: 'edit',
  todo: 'edit',
  table: 'edit',
  row: 'edit',
  card: 'edit',
  callout: 'edit',
  code: 'edit',
  image: 'edit',
  'page-view': 'edit',
  chart: 'edit',
  diagram: 'edit',
  topic: 'edit',
  mockup: 'move',
  question: 'move',
  'work-bundle': 'move',
};
/** A topic is a ticket and an assigned to-do is someone's work: a guest edits their text, but does
 * not set, copy or delete them. */
const given = (props?: Readonly<Record<string, unknown>>) =>
  props?.topic === true || !!props?.assignee;
/** What a guest may do with a whole block: only move it when it is, or holds, one of those. */
export function guestMay(tree: BlockTree, id: string): GuestMay {
  const block = tree.get(id);
  return (block && GUEST_MAY[block.type] === 'move') ||
    block?.type === 'topic' ||
    given(block?.props) ||
    tree.children(id).some((child) => guestMay(tree, child.id) === 'move')
    ? 'move'
    : 'edit';
}

const ARROWS: Readonly<Record<string, Direction | undefined>> = {
  ArrowUp: 'up',
  ArrowDown: 'down',
  ArrowLeft: 'left',
  ArrowRight: 'right',
};

/** How long the status line after a delete stays. */
export const TOAST_MS = 6000;
/** How long a settled batch stays drawn while the page's view has not yet reached its commit (the
 * view comes after the commit is admitted; a view that never does must not pin the batch). */
const VIEW_WAIT_MS = 5000;
/** After this long a batch still waiting for its commit (or behind one that is) says so in the
 * status line, so a write is never pending unseen (#6735). */
export const SAVE_SLOW_MS = 2000;

/** The format keys with ⌘ (Ctrl elsewhere) on a selected range: each toggles its mark. */
function insertProps(entry: string, type: string): Record<string, unknown> | undefined {
  if (type === 'question') return newQuestionProps();
  if (type === 'heading') return { level: entry === 'heading-3' ? 3 : 2 };
  if (type === 'list') return { style: entry === 'numbered-list' ? 'number' : 'bullet' };
  if (entry === 'toggle') return { title: 'Toggle', collapsible: true };
  if (type === 'chart') {
    return {
      kind: 'bar',
      title: 'Chart',
      categories: ['Category'],
      series: [{ name: 'Series', values: [null] }],
    };
  }
  return undefined;
}

/** The first child gives a new toggle an editable body immediately. */
function appendToggleChild(ops: BlockOp[], parent: string): string {
  const id = crypto.randomUUID();
  ops.push({ op: 'insert', id, parent, after: null, type: 'paragraph', text: '' });
  return id;
}

const BLOCK_START = new Map([
  ['## ', 'heading'],
  ['### ', 'heading-3'],
  ['- ', 'bulleted-list'],
  ['* ', 'bulleted-list'],
  ['1. ', 'numbered-list'],
  ['[] ', 'todo'],
  ['> ', 'quote'],
  ['--- ', 'divider'],
  ['```', 'code'],
  ['!! ', 'callout'],
]);

const FORMAT_KEYS: Readonly<Record<string, 'bold' | 'italic' | 'code'>> = {
  b: 'bold',
  i: 'italic',
  e: 'code',
};
/** The mark a format key sets: ⌘/Ctrl+B, I and E, and ⌘/Ctrl+Shift+S for strike (Notion's, #7218). */
function formatKeyOf(event: KeyboardEvent): 'bold' | 'italic' | 'code' | 'strike' | undefined {
  if (!(event.metaKey || event.ctrlKey) || event.altKey) return undefined;
  const key = event.key.toLowerCase();
  if (event.shiftKey) return key === 's' ? 'strike' : undefined;
  return FORMAT_KEYS[key];
}

/** The status line after a delete, with Undo, or a notice about files that were not added. */
export interface DeleteToast {
  /** How many blocks the delete took. */
  count: number;
  /** What was done, when it was no delete: a heading marked as a topic. */
  done?: string;
  /** The block it was done to, which the line does not cover. */
  about?: string;
  /** What a cut left in place, and why (#9057). */
  kept?: string;
  /** Why files were not added (#6202), or that a batch was refused (#6220); no Undo then. */
  notice?: string;
  /** Sends a refused batch again; the notice then has Retry and stays until it is sent. */
  retry?: () => void;
  /** Moves with every line, so a new one restarts it. */
  id: number;
}

/** A file block this tab is adding (#6202): its tile while the file uploads, or once the upload
 * or its batch failed, with Retry. */
export type BlockUpload =
  | { state: 'loading'; diagnostic?: never }
  | {
      state: 'failed';
      diagnostic: { phase: 'upload' | 'publication'; code: string; elapsedMs: number };
      retry(): void;
    };

// A failed tile exposes typed causes only. Error messages and attachment metadata stay private.
function blockUploadCode(error: unknown): string {
  if (error instanceof AttachmentUploadError) {
    const { failure } = error;
    return failure.kind === 'refused' ? failure.reason : failure.kind;
  }
  if (error instanceof AttachmentReadError) return error.reason;
  if (error instanceof AttachmentStaleError) return 'stale';
  if (error instanceof SaveHeld) return 'held';
  if (error instanceof SaveOutcomeUnknown) return 'unknown';
  if (error instanceof SaveNotApplied) return 'not-applied';
  if (error instanceof SaveRefused) {
    switch (error.code) {
      case 'COLAB_STALE_BASE':
      case 'COLAB_UNAVAILABLE':
      case 'COLAB_CAPACITY':
      case 'COLAB_DENIED':
      case 'COLAB_CONFLICT':
      case 'COLAB_INVALID':
        return error.code;
    }
  }
  return 'other';
}

/** What the focused block, or table cell, shows while it is edited. */
export interface Editing {
  /** The block, or a cell's row. */
  id: string;
  /** A cell's column; absent for a block. */
  column?: string;
  text: string;
  caret: number;
  /** Moves on every text the page sends, so the editor replaces its text even when it is equal to
   * the last one sent. */
  version: number;
  /** The text the editor showed when `text` was made; absent when the editor opens on `text`. Keys
   * it takes before it draws `text` merge onto it from here (#6221). */
  from?: string;
  /** Somebody else's text, or an answer: the caret stays where the person sees it, not at `caret`
   * (#9285). */
  follows?: boolean;
  /** The latest of both, when the editor draws, from what it shows until now; absent where it merges
   * its keys itself (`from`). */
  draw?(seen?: { readonly text: string; readonly caret: number }): Shown | undefined;
  /** What the text is now, for an editor that is only made now: `text` is from an earlier moment
   * when the block left the page for a while (#9376). */
  first(): { readonly text: string; readonly caret: number };
}

/** A batch the serve refused: what the status line says, and whether it may be sent again. It may
 * not when its outcome is in doubt (it may have landed) or when the serve refuses it the same way
 * each time (#6227): that one is told for a while, with its reason, and not drawn. */
interface Refusal {
  key: number;
  ops: BlockOp[];
  message: string;
  retryable: boolean;
}
function refusalOf(key: number, ops: BlockOp[], error: unknown): Refusal {
  if (error instanceof SaveRefused)
    return {
      key,
      ops,
      retryable: canSendAgain(error),
      message:
        error.code === 'COLAB_STALE_BASE'
          ? blockWords.blockEdit.stale
          : error.code === 'COLAB_GUEST'
            ? strings.guest.refused
            : error.message === strings.saveRefusals.COLAB_CAPACITY
              ? blockWords.blockEdit.pageFull
              : error.message
                ? blockWords.blockEdit.refused(error.message)
                : blockWords.blockEdit.failed,
    };
  if (error instanceof SaveNotApplied)
    return { key, ops, retryable: true, message: blockWords.blockEdit.notApplied };
  if (error instanceof SaveHeld)
    return { key, ops, retryable: true, message: blockWords.blockEdit.held };
  if (error instanceof SaveKept)
    return { key, ops, retryable: false, message: blockWords.blockEdit.kept };
  if (error instanceof SaveOutcomeUnknown)
    return { key, ops, retryable: false, message: blockWords.blockEdit.unknown };
  return { key, ops, retryable: false, message: blockWords.blockEdit.failed };
}

/** The status line for the oldest refused batch: it stays until Retry sends the batch again, and
 * a reconnect notice must never hide the way to send it. */
function shownRefusal(refusal: Refusal | undefined, retry: () => void): DeleteToast | undefined {
  return refusal && { count: 0, notice: refusal.message, retry, id: -refusal.key };
}

/**
 * The structured page's editing state (#6005): the tree the page draws from `records` (the page's
 * latest blocks), and the one focused text block's typing. Typing goes out through `send` as one
 * op once it rests `TEXT_FLUSH_MS` (or when focus leaves); `send` resolves once the page shows the
 * op (with the first view order that shows it) and rejects when the serve refuses it. While an op
 * is out, the page's text for that block is held and merged when it settles; views older than the
 * commit are dropped by their order (`BlockTextSync`).
 *
 * No gesture waits for the save before it (#9308): it changes what the person sees at the key, and
 * its batch, with the typing not sent yet, goes out behind that save and starts from what it leaves.
 * A batch for a block whose insert was refused never leaves, and its text goes back to the block it
 * came from.
 */
const MAC = typeof navigator !== 'undefined' && /Mac|iPhone|iPad|iPod/.test(navigator.platform);

/** From something over the page: a picture's viewer (its events come here through React, not the
 * document) or a mockup in full screen. The page behind it takes no key and no clipboard. The
 * browser sends a cut to where the text selection was, so the focus is asked too. */
const overPage = ({ currentTarget, target }: { currentTarget: Element; target: EventTarget }) =>
  !currentTarget.contains(target as Node) ||
  [target as Element, document.activeElement].some((at) =>
    at?.closest('[role="dialog"], [role="alertdialog"]'),
  );

/** In the editor that waits for typing over selected blocks (#9186). */
export const inWaiting = (target: EventTarget | null): boolean =>
  target instanceof Element && !!target.closest('[data-waiting]');

/** ⌘A, or Ctrl+A. */
const allKey = (event: KeyboardEvent) =>
  (event.ctrlKey || event.metaKey) && !event.altKey && event.key.toLowerCase() === 'a';

/** A finger is this device's pointer: a field with the focus would open its keyboard. */
export const coarsePointer = () => matchMedia('(pointer: coarse)').matches;

/** Gives the focus and the caret to the editor that waits, without moving the page. */
export function focusWaiting(page: Element | null) {
  const editor = page?.querySelector<HTMLElement>('[data-waiting] .tmt-block-editor-text');
  if (!editor) return;
  editor.focus({ preventScroll: true });
  if (!editor.contains(getSelection()?.anchorNode ?? null)) getSelection()?.collapse(editor, 0);
}

/** The insert of an empty paragraph that is only drawn yet. */
type EmptyLine = Extract<BlockOp, { op: 'insert' }>;
const emptyLine = (parent: Parent, after: string): EmptyLine => ({
  op: 'insert',
  id: crypto.randomUUID(),
  type: 'paragraph',
  parent,
  after,
  text: '',
});

/** An empty editor, out of sight, that has the focus while several blocks are selected (#9186). A
 * browser gives a key to the input method before the page hears of it, so an editor made at the key
 * would miss the first one. */
export interface WaitingEditor {
  /** The block it becomes with the first text. */
  readonly id: string;
  /** The first selected block: the new one takes the place after it. */
  readonly after: string;
  readonly count: number;
  /** Letters are being composed in it: it is in sight, in the place of the selected blocks. */
  readonly composing: boolean;
  onTyped(id: string, text: string, at: number): void;
  /** A composition starts, or ends with `text` (empty when it was given up). */
  onCompose(id: string, text?: string): void;
}

/** Undo or redo from the keyboard, with the platform's command key: ⌘Z and ⌘⇧Z (or ⌘Y) on macOS,
 * Ctrl+Z and Ctrl+Shift+Z (or Ctrl+Y) elsewhere. Ctrl+Y on macOS stays the text field's own. */
function historyKey(event: KeyboardEvent): 'undo' | 'redo' | undefined {
  const command = MAC ? event.metaKey && !event.ctrlKey : event.ctrlKey && !event.metaKey;
  if (!command || event.altKey) return undefined;
  const letter = event.key.toLowerCase();
  if (letter === 'z') return event.shiftKey ? 'redo' : 'undo';
  return letter === 'y' && !event.shiftKey ? 'redo' : undefined;
}

/** A text on its way, at the address a draft keeps. */
interface SentText {
  id: string;
  cell?: TableCell;
  base: string;
  value: string;
}

/** The texts a batch carries, at the address a draft keeps (#6769): a block's text and a cell's. */
function sentTexts(ops: readonly BlockOp[]): SentText[] {
  return ops.flatMap((op): SentText[] =>
    op.op === 'text' && 'set' in op
      ? [{ id: op.id, base: op.base, value: op.set }]
      : op.op === 'table' && op.action === 'set-cell' && op.base !== undefined
        ? [
            {
              id: op.row,
              cell: { table: op.id, column: op.column },
              base: op.base,
              value: op.text,
            },
          ]
        : [],
  );
}

/** Whether `op` makes the block or the table row `id`. */
const makes = (op: BlockOp, id: string) =>
  op.op === 'insert'
    ? op.id === id
    : op.op === 'table' && 'row' in op && op.action === 'add-row' && op.row === id;

/** No draft holds what this change adds: the text of new blocks, or more than one frame takes. */
const hasNoDraft = (ops: readonly BlockOp[]) =>
  ops.some((op) => op.op === 'insert' && op.text) ||
  byteLength(JSON.stringify(ops)) > WHOLE_CHANGE_BYTES;

/** So many batches wait for their turn at most, where they can be joined: what comes then goes out
 * with the last of them, and nobody waits (#9308). */
const UNSENT_BATCHES = 8;
/** The serve takes so many operations at once. */
const JOINED_OPS = 256;
interface Unsent {
  ops: BlockOp[];
  stored?: readonly StoredAttachment[];
  listing?: attachment.DocumentChange;
  /** Whether the person hears of its refusal. */
  tells: boolean;
  sent: Promise<number | void>;
}

/** The files of a page of blocks, for its Files panel (#9447). */
export interface PageFiles {
  /** Lists stored files and shows them at the end of the page. Resolves with the first block. */
  add(stored: readonly StoredAttachment[]): Promise<string>;
  /** Takes a file off the page, with the blocks that show only it. */
  remove(file: attachment.AttachmentDescriptor): Promise<void>;
}
/** A block shows the file among other things, so neither can go. */
export class FileInUse extends Error {}

/** The step that lists stored files, and what takes it back. */
const added = (stored: readonly StoredAttachment[]) => ({
  change: { set: stored.map(({ original }) => original.descriptor) },
  inverse: { remove: stored.map(({ original }) => original.descriptor.attachmentId) },
});

/** A change that never left, as the block it is for was refused before it. That one told the person. */
class SaveBehind extends Error {}

/** The browser asks before it leaves the page until `landed`. */
function askBeforeLeaving(landed: Promise<unknown>) {
  // One listener for each change, so that the last of them to land takes the question away.
  const ask = (event: BeforeUnloadEvent) => event.preventDefault();
  window.addEventListener('beforeunload', ask);
  const done = () => window.removeEventListener('beforeunload', ask);
  landed.then(done, done);
}

/** What a cut or a paste over blocks says of those that stay, and of what does not come back. */
const keptNotice = (stay: number, lost: readonly LostKind[], removable = true) =>
  [
    stay && strings.blockDelete.kept(stay),
    stay && removable && strings.blockDelete.remove(stay),
    lost.length && strings.blockDelete.lost(lost),
  ]
    .filter(Boolean)
    .join(' ') || undefined;

/** Typed text only (a block's or a cell's): what waits while the page reconnects (#6795). */
function heldText(ops: readonly BlockOp[]): boolean {
  return (
    ops.length > 0 &&
    ops.every(
      (op) =>
        (op.op === 'text' && 'set' in op) ||
        (op.op === 'table' && op.action === 'set-cell' && op.base !== undefined),
    )
  );
}

/** The draft for a text on its way: the one already kept for it, or a new one. */
function sending(recovery: BlockDraftSession, { id, cell, base, value }: SentText) {
  if (!recovery.matching(id, cell, value)) recovery.remember(id, cell, base, value);
  return recovery.matching(id, cell, value);
}

export function useBlockEditing(
  records: readonly BlockRecord[],
  /** Sends one batch; `stored` files join the page's attachment list in that same batch. */
  send: (
    ops: BlockOp[],
    stored?: readonly StoredAttachment[],
    /** A change to that list for files the page knows already: an undo, a redo, a removal. */
    listing?: attachment.DocumentChange,
  ) => Promise<number | void>,
  /** The local order of the view `records` came from (`PageView.seq`), when the page gives one. */
  seq?: number,
  /** The page's files, when this tab may add them (#6202). */
  files?: BlockFiles,
  /** The agents an @ can name (#6203): the page's creator and those of the directory. */
  { creator, directory: agentSource }: { creator?: string; directory?: DirectorySource } = {},
  /** Other pages an @ can name, under the page list's authority (#6208); absent without it. */
  pages?: MentionPages,
  recovery?: BlockDraftSession,
  over?: (ops: readonly BlockOp[]) => TooLarge | undefined,
  /** The page is reconnecting (#6795): typed text waits for it, anything else is refused at once. */
  held = false,
  /** The page takes no edits now (archived, ended): it is drawn as it holds, without this tab's
   * batches on their way, which land or fail once it takes edits again (#6820). */
  blocked = false,
  /** Whether the block menu offers Comment now, asked when a key moves through it. */
  canComment?: { readonly current: boolean },
  copyBlockLink?: (id: string) => void,
  /** The exact text of the blocks, on a page of the page store (#8101). */
  texts?: OrderedTexts,
  /** The block menu offers what a text block said before (#8101). */
  hasEarlier = false,
  /** This page is someone else's, shared with this person (#8764). */
  guest = false,
  /** These are the blocks of one topic, opened on its own (#9479). */
  inTopic = false,
  /** Opens a topic of the page on its own. */
  openTopic?: (id: string) => void,
  /** Asks whether to archive a topic (#9479); none where that cannot be done. */
  archiveTopic?: (id: string, title: string) => void,
  pageId?: string,
  /** Of a topic opened on its own: whether its page has a block now. */
  pageHas?: (block: string) => boolean,
  /** Opens the whiteboard of the page's Chat; none where there is none (#9466). */
  openWhiteboard?: () => void,
) {
  /** This tab's batches on their way: the page draws them at once and drops each when the page's
   * view shows it (`shownAt`: the view order of its commit), or when it was refused (#6249). A
   * file's placeholder is drawn the same way while the file uploads, and is never sent. */
  const [pending, setPending] = useState<
    readonly { key: number; ops: BlockOp[]; shownAt?: number }[]
  >([]);
  /** The batches the serve refused for good, oldest first (#6220): the page no longer draws them,
   * and the status line says so and sends the oldest again on Retry. */
  const [refusals, setRefusals] = useState<readonly Refusal[]>([]);
  /** The same, known before the page is drawn with them. */
  const refusalsRef = useRef(refusals);
  refusalsRef.current = refusals;
  const refuse = useCallback((refusal: Refusal) => {
    refusalsRef.current = [...refusalsRef.current, refusal];
    setRefusals((now) => [...now, refusal]);
  }, []);
  const [uploads, setUploads] = useState<ReadonlyMap<string, BlockUpload>>(new Map());
  const [failedFirstText, setFailedFirstText] = useState<string>();
  const batchKey = useRef(0);
  const fits = useMemo(() => over && ((ops: readonly BlockOp[]) => !over(ops)), [over]);
  /** The page as the serve shows it: what the focused block's text merges with. */
  const pageTree = useMemo(() => new BlockTree(records), [records]);
  const pageRef = useRef(pageTree);
  pageRef.current = pageTree;
  // A batch the view shows already is in `records`: it is not drawn on top again.
  const drawing = useMemo(
    () =>
      blocked
        ? []
        : pending.filter(
            (batch) => batch.shownAt === undefined || seq === undefined || batch.shownAt > seq,
          ),
    [blocked, pending, seq],
  );
  /** The page as drawn: the serve's blocks with this tab's batches on their way applied. A batch
   * the serve would refuse is left out. */
  const laid = useMemo(() => {
    let drawn: readonly BlockRecord[] = records;
    for (const batch of drawing)
      try {
        drawn = applyOps(drawn, batch.ops);
      } catch {
        // Drawn without it; the serve refuses it too, and the page stays as it shows.
      }
    return drawing.length ? new BlockTree(drawn) : pageTree;
  }, [records, drawing, pageTree]);
  const laidRef = useRef(laid);
  laidRef.current = laid;
  /** An empty line that is only drawn, so the keys have a place where somebody deleted the line with
   * the caret, and below a new divider (#9191). Its first letter stores it (`storeLine`); without
   * one it goes when the caret does. */
  const [line, setLine] = useState<EmptyLine>();
  const lineRef = useRef(line);
  const drawLine = useCallback((next: EmptyLine | undefined) => {
    lineRef.current = next;
    setLine(next);
  }, []);
  const tree = useMemo(() => {
    if (!line) return laid;
    try {
      return new BlockTree(applyOps([...laid.records()], [line]));
    } catch {
      return laid; // its place is gone for good
    }
  }, [laid, line]);
  const treeRef = useRef(tree);
  treeRef.current = tree;
  /** The batches that went out since the page was drawn last. A key can come before that drawing
   * does, and what it does belongs to the text as it is by then (#9549). */
  const undrawn = useRef<readonly { key: number; ops: readonly BlockOp[] }[]>([]);
  undrawn.current = undrawn.current.filter(({ key }) => !pending.some((one) => one.key === key));
  /** A block with all that this tab did to its text, drawn yet or not. */
  const textedBlock = useCallback((id: string): BlockRecord | undefined => {
    const drawn = treeRef.current.get(id);
    const ops = undrawn.current.flatMap((batch) =>
      batch.ops.filter((op) => op.op === 'text' && op.id === id),
    );
    if (!drawn || !ops.length) return drawn;
    try {
      return applyOps([drawn], ops)[0];
    } catch {
      return drawn;
    }
  }, []);
  // A batch the page's view shows now is the page's own: it is no longer drawn on top (#6249).
  useEffect(() => {
    if (seq === undefined) return;
    setPending((now) =>
      now.some((batch) => batch.shownAt !== undefined && batch.shownAt <= seq)
        ? now.filter((batch) => batch.shownAt === undefined || batch.shownAt > seq)
        : now,
    );
  }, [seq, pending]);
  const [editing, setEditing] = useState<Editing>();
  // Undo can reopen a paragraph before the preceding conversion lands. Until the restore is
  // in the page's view, older snapshots may still show its tombstone.
  const restoringEditor =
    editing !== undefined &&
    drawing.some((batch) => batch.ops.some((op) => op.op === 'restore' && op.id === editing.id));
  const sync = useRef<BlockTextSync | undefined>(undefined);
  // The editor can open on a text that this tab changed a moment ago: an undo from another block, a
  // restored paragraph, typing left and come back to. Until that is in the page's view, the view
  // still has the text from before, which is nobody's new change (#9445).
  const ownOnWay =
    editing !== undefined &&
    drawing.some(
      ({ ops }) =>
        ops.some((op) => writesText(op, editing)) &&
        !(sync.current && BlockTextSync.of(ops).has(sync.current)),
    );
  /** The latest editor's text of each block, and the text that an Enter took a new one from. */
  const texted = useRef(new Map<string, BlockTextSync>());
  const cameFrom = useRef(new Map<BlockTextSync, BlockTextSync>());
  /** Blocks whose insert was refused: what waits behind it for them never goes out. */
  const absent = useRef(new Set<string>());
  /** What this tab sent and the page does not have yet. */
  const onWay = useRef(new Set<readonly BlockOp[]>());
  const edit = useCallback(
    (id: string, text: string, cell?: TableCell) => {
      const next = new BlockTextSync(id, text, cell, texts, () =>
        [...onWay.current].some((ops) => ops.some((op) => writesText(op, { id }))),
      );
      if (!cell) texted.current.set(id, next);
      return next;
    },
    [texts],
  );
  const caret = useRef(0);
  const version = useRef(0);
  const firstUnsent = useRef<number | undefined>(undefined);
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  /** The latest send, settled. */
  const inflight = useRef<Promise<void>>(Promise.resolve());
  /** Texts whose editor closed or moved on before all that was typed could go out, each with the
   * batch that draws the rest until then. */
  const leaving = useRef(new Map<BlockTextSync, number>());
  /** A block this tab inserted and focused before the page shows it. */
  const arriving = useRef<string | undefined>(undefined);
  const sendRef = useRef(send);
  sendRef.current = send;
  const heldRef = useRef(held);
  heldRef.current = held;
  const blockedRef = useRef(blocked);
  blockedRef.current = blocked;
  /** This tab's own gestures, for ⌘Z and Undo (`BlockHistory`). */
  const history = useRef(new BlockHistory());
  /** A pause in typing ends the run: the next typing is a step of its own (#6742). */
  const freshRun = useRef(false);
  const lastKeyAt = useRef(0);
  /** ⌘Z and ⌘⇧Z while typing, which is defined after the keys that reach it. */
  const replayRef = useRef<(direction: 'undo' | 'redo', tree?: BlockTree) => void>(() => {});
  const [selection, setSelection] = useState<BlockSelection>();
  /** Counts blocks deleted elsewhere while selected here, or open with nothing unsent; each shows the toast. */
  const [closedByDelete, setClosedByDelete] = useState(0);
  // A selected block the page no longer draws leaves the selection, in the drawing that takes it
  // away: later, it would undo a selection that a quick next key made (⌘X ⌘V ⌘Z ⌘Z).
  const [settledTree, setSettledTree] = useState(tree);
  if (settledTree !== tree) {
    setSettledTree(tree);
    const next = settleSelection(tree, selection);
    const gone = selection && !next && pageTree.get(selection.focus);
    // Somebody else deleted it, since what this tab takes away has moved the selection already: the
    // neighbour is selected, as after one's own delete (#9191).
    const near = gone && !pageTree.visible(gone.id) && besides(settledTree, selection, tree);
    setSelection(near ? selectBlock(drawnAs(tree, near)) : next);
    if (near) setClosedByDelete((count) => count + 1);
  }
  /** The next block to come from typing over selected ones, and its composition (`WaitingEditor`). */
  const [standIn, setStandIn] = useState<string>(() => crypto.randomUUID());
  const [composedOver, setComposedOver] = useState(false);
  const composingOver = useRef(false);
  /** The selection a key asked the editor for, where it does not wait by itself. */
  const [called, setCalled] = useState<typeof selection>();
  // One selection at a time (#9057): blocks that are selected end the marking of letters, and
  // letters that are marked end the selection of blocks (`useBlockRange`).
  useEffect(() => {
    const active = document.activeElement;
    // The caret of a field that has the focus is no marking: without it the field takes no key.
    if (selection && !sync.current && !inWaiting(active) && !active?.matches(OWN_FIELD))
      getSelection()?.removeAllRanges();
  }, [selection]);
  const endSelection = useCallback(() => setSelection(undefined), []);
  const [toast, setToast] = useState<DeleteToast>();
  /** Batches waiting longer than `SAVE_SLOW_MS`; while any does, the status line says so. */
  const [slow, setSlow] = useState(0);
  /** The block menu open on a block, and its active action. */
  const [blockMenu, setBlockMenu] = useState<{
    id: string;
    active?: string;
    /** Turn into's own list is open in the menu (#6742). */
    list?: 'turn-into';
  }>();
  const toastTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  /** The line of a delete, or of a topic made, is shown. Its Undo is ⌘Z, so it goes when that takes back something else:
   * with the next step of this tab, or its first typed letter (#9430). */
  const deleteShown = useRef(false);
  const endDeleteLine = useCallback(() => {
    if (!deleteShown.current) return;
    deleteShown.current = false;
    setToast((now) => (now?.notice === undefined ? undefined : now));
  }, []);
  history.current.onStep = endDeleteLine;
  /** The block the insert menu is open on, and its active entry. */
  const [menuAt, setMenuAt] = useState<{ id: string; query: string; active?: string }>();
  const [insertAt, setInsertAt] = useState<{ after?: string; active?: string }>();
  const insertAtRef = useRef(insertAt);
  insertAtRef.current = insertAt;
  /** The question block whose editor is open (#6194): a new question from the insert menu, or
   * Enter on a selected one. */
  const [authoring, setAuthoring] = useState<string>();
  /** The text block whose Turn into question… editor is open (#7452). */
  const [turning, setTurning] = useState<string>();
  /** The text block whose earlier texts are open (#8101). */
  const [earlierOf, setEarlierOf] = useState<string>();
  /** The topic whose agent is being chosen (#9479). */
  const [agentOf, setAgentOf] = useState<string>();
  const menuRef = useRef(menuAt);
  menuRef.current = menuAt;
  /** The @ the caret is in (#6203): its scalar offset in the block's text, what follows it, and the
   * active entry. */
  /** The insert menu's entries this page offers: "Image or file" only where files can be added. */
  const menuAnchor = insertAt?.after ?? menuAt?.id;
  const nestedInsert = menuAnchor !== undefined && tree.parentOf(menuAnchor) !== PAGE_PARENT;
  const insertEntries = useMemo(
    () =>
      INSERT_ENTRIES.filter(
        ({ id }) =>
          (files || id !== 'file') &&
          (openWhiteboard || id !== WHITEBOARD.id) &&
          (!nestedInsert || id !== 'toggle') &&
          (!guest || id !== 'question'),
      ),
    [files, openWhiteboard, nestedInsert, guest],
  );
  const insertRef = useRef(insertEntries);
  insertRef.current = insertEntries;
  /** "Image or file" was chosen: the page opens its file picker, and the files go after `after`. */
  const [choosing, setChoosing] = useState<{ after?: string; id: number }>();
  const [mentionAt, setMentionAt] = useState<{
    id: string;
    from: number;
    query: string;
    topic?: true;
    active?: string;
    initialAgents?: readonly string[];
  }>();
  const mentionRef = useRef(mentionAt);
  mentionRef.current = mentionAt;
  // Only a text caret needs the directory. Subscribing an idle document to the
  // page's presentation would redraw every block as the surrounding page loads.
  const caretSource = editing && !editing.column ? agentSource : undefined;
  const { directory } = useAgentDirectory(caretSource);
  const candidates =
    directory.state === 'ready'
      ? directory.agents
      : caretSource
        ? use(AgentPresentation)
        : undefined;
  const agents = useMemo(
    () => [...(creator ? [creator] : []), ...(candidates?.map((agent) => agent.agentName) ?? [])],
    [creator, candidates],
  );
  const pendingAgents = useRef<readonly string[] | undefined>(undefined);
  pendingAgents.current = caretSource && directory.state === 'loading' ? agents : undefined;
  /** The other pages in the @ menu (#6208): the list, or the page opened in it. Every read takes the
   * menu's signal, so closing the menu ends it; the list is read once per menu. */
  const [other, setOther] = useState<MentionPagesState>();
  const otherRef = useRef(other);
  otherRef.current = other;
  const pagesRef = useRef(pages);
  pagesRef.current = pages;
  const menuReads = useRef<AbortController | undefined>(undefined);
  const pageRead = useRef<AbortController | undefined>(undefined);
  const pageList = useRef<readonly { id: string; title: string }[]>([]);
  const mentionOpen = !!mentionAt && !mentionAt.topic;
  useEffect(() => {
    if (!mentionOpen) {
      menuReads.current?.abort();
      menuReads.current = undefined;
      pageRead.current = undefined;
      pageList.current = [];
      setOther(undefined);
      return;
    }
    const source = pagesRef.current;
    if (!source || menuReads.current) return;
    const reads = new AbortController();
    menuReads.current = reads;
    // A reader without the page list's authority gets no rows and no hint: the menu is #6203's.
    source.list(reads.signal).then(
      (list) => {
        if (reads.signal.aborted) return;
        pageList.current = list;
        setOther((now) => now ?? { pages: list });
      },
      () => {},
    );
  }, [mentionOpen]);
  useEffect(() => () => menuReads.current?.abort(), []);
  /** Open another page in the @ menu: its blocks are read once, bounded by `PAGE_READ_MS`. */
  const openPage = useCallback((page: { id: string; title: string }) => {
    const source = pagesRef.current;
    const reads = menuReads.current;
    if (!source || !reads) return;
    pageRead.current?.abort();
    const read = new AbortController();
    pageRead.current = read;
    const signal = AbortSignal.any([reads.signal, read.signal, AbortSignal.timeout(PAGE_READ_MS)]);
    setOther({ open: page, state: 'loading' });
    setMentionAt((at) => (at ? { ...at, active: undefined } : at));
    source.blocks(page.id, signal).then(
      (blocks) => {
        if (pageRead.current === read && !reads.signal.aborted)
          setOther({ open: page, state: 'ready', blocks });
      },
      () => {
        if (pageRead.current === read && !reads.signal.aborted)
          setOther({ open: page, state: 'failed' });
      },
    );
  }, []);
  /** Back from an opened page to the list. */
  const closePage = useCallback(() => {
    pageRead.current?.abort();
    pageRead.current = undefined;
    setOther({ pages: pageList.current });
    setMentionAt((at) => (at ? { ...at, active: undefined } : at));
  }, []);

  const drawOf = useCallback(
    (current: BlockTextSync) =>
      current.ordered
        ? (seen?: { readonly text: string; readonly caret: number }) => {
            const shown = current.draw(caret.current, seen);
            if (shown) caret.current = shown.caret;
            return shown;
          }
        : undefined,
    [],
  );
  const open = useCallback(
    (next: BlockTextSync, at: number, from?: string) => {
      sync.current = next;
      caret.current = at;
      setEditing({
        id: next.id,
        column: next.cell?.column,
        text: next.text,
        caret: at,
        version: ++version.current,
        from,
        draw: drawOf(next),
        first: () => ({ text: next.text, caret: caret.current }),
      });
    },
    [drawOf],
  );

  /** `open` outside a key press. The editor is there at once: a letter typed before the next draw
   * would go into the one that is left, and be lost. */
  const openNow = useCallback(
    (next: BlockTextSync, at: number, from?: string) => flushSync(() => open(next, at, from)),
    [open],
  );

  /** The caret goes to an empty line after `after`, drawn or deleted, which is only stored with its
   * first letter (#9191). */
  const openLine = useCallback(
    (parent: Parent, after: string) => {
      const next = emptyLine(parent, after);
      drawLine(next);
      arriving.current = next.id;
      open(edit(next.id, ''), 0);
      setSelection(undefined);
    },
    [drawLine, edit, open],
  );
  /** `storeLine`, which is defined after the sends that need it. */
  const storeRef = useRef<(text: string, at: number) => void>(() => {});
  /** The empty line goes without a trace. */
  const dropLine = useCallback(() => {
    const id = lineRef.current?.id;
    if (id === undefined) return;
    drawLine(undefined);
    if (arriving.current === id) arriving.current = undefined;
    if (sync.current?.id !== id) return;
    sync.current = undefined;
    setEditing(undefined);
  }, [drawLine]);
  useLayoutEffect(() => {
    if (!line) return;
    if (editing?.id !== line.id) return dropLine();
    // A press draws nothing until it is let go, or the page would move away under the pointer.
    const away = (event: Event) => {
      const at = event.target;
      if (at instanceof Element && at.closest(`[data-block-id="${line.id}"]`)) return;
      if (event.type === 'focusin' && document.body.matches(':active')) return;
      setTimeout(() => lineRef.current?.id === line.id && dropLine());
    };
    document.addEventListener('click', away, true);
    document.addEventListener('focusin', away, true);
    return () => {
      document.removeEventListener('click', away, true);
      document.removeEventListener('focusin', away, true);
    };
  }, [line, editing?.id, dropLine]);

  /** What a text that is left still has to send, drawn on the page until it goes out. */
  const drawRest = useCallback((current: BlockTextSync, ops?: BlockOp[]) => {
    const key = leaving.current.get(current);
    leaving.current.delete(current);
    if (key !== undefined) setPending((now) => now.filter((batch) => batch.key !== key));
    if (!ops) return;
    const next = ++batchKey.current;
    leaving.current.set(current, next);
    setPending((now) => [...now, { key: next, ops }]);
  }, []);
  const restRef = useRef<(current: BlockTextSync) => void>(() => {});
  /** What was typed and refused is never dropped (#9363). The open editor keeps it and sends it with
   * its next op. Any other text comes here, and once the page is drawn without the refused batch:
   * - its block is there: it goes once more by itself. Refused again it is told, and its draft stays;
   * - its block was refused too: it joins that refusal, so Retry brings both back;
   * - its block is gone: its draft stays, which the page offers when it is opened again. */
  const owed = useRef(new Set<BlockTextSync>());
  const [owing, setOwing] = useState(0);
  /** The page is closed: nothing is drawn, so nothing owed goes out any more, and its draft stays. */
  const closed = useRef(false);
  useEffect(() => {
    closed.current = false;
    return () => {
      closed.current = true;
    };
  }, []);
  const owe = useCallback((text: BlockTextSync) => {
    owed.current.add(text);
    setOwing((now) => now + 1);
  }, []);
  // `flush` and `show` call each other; `flush` reaches `show` through a ref, so both stay stable.
  const showRef = useRef<(current: BlockTextSync, shown: Shown, follows?: boolean) => void>(
    () => {},
  );
  /** Send `ops`, with `current`'s text op among them, and show its settle in the editor. Resolves
   * `true` once the page shows the batch and `false` when the serve refused it for good; it never
   * rejects. A refusal goes to the status line with Retry (#6220), unless `report` is off: typing
   * stays in the editor and goes out again with the next op, and a file's tile has its own Retry. */
  const queue = useRef<Promise<void>>(Promise.resolve());
  /** The batches that wait for their turn, the first one first. */
  const unsent = useRef<Unsent[]>([]);
  const overRef = useRef(over);
  overRef.current = over;
  /** The latest batch of this tab, settled: `true` once admitted, `false` when refused. */
  const lastBatch = useRef<Promise<boolean>>(Promise.resolve(true));
  /** `notice`, which is defined after the sends that report to it. */
  const noticeRef = useRef<(message: string) => void>(() => {});
  const out = useCallback(
    (
      current: BlockTextSync | undefined,
      ops: BlockOp[],
      stored?: readonly StoredAttachment[],
      report: boolean | ((error: unknown) => void) = stored === undefined,
      pastedBlocks = false,
      listing?: attachment.DocumentChange,
    ): Promise<boolean> => {
      // Text leaving for the serve is the draft a reload restores until it lands (#6769), whoever
      // sends it (typing, undo, a paste, a picked mention): it is remembered here, and its landing
      // clears exactly that draft. A block this tab deletes takes its draft with it. A paste of
      // several blocks lands whole or not at all, so its first part alone is no draft: what was
      // typed before stays the draft until then (#9122).
      const drawn = lineRef.current?.id;
      if (drawn && ops.some((op) => Object.values(op).includes(drawn))) storeRef.current('', 0);
      const captured = recovery
        ? sentTexts(ops).map((text) =>
            pastedBlocks ? recovery.kept(text.id, text.cell) : sending(recovery, text),
          )
        : [];
      const deleted = ops.flatMap((op) => (op.op === 'delete' ? [op.id] : []));
      const key = ++batchKey.current;
      setPending((now) => [...now, { key, ops }]);
      undrawn.current = [...undrawn.current, { key, ops }];
      // This tab's batches commit in the order it made them (a column's rename after its add): each
      // goes once the one before it settles, and is drawn at once meanwhile. A stale batch is sent
      // again inside its own turn (`resendStale`), so a later batch never lands before it.
      // While the page reconnects only typed text waits in the queue; any other change is refused
      // now with a notice, never queued behind it to land unseen later (#6795).
      const last = unsent.current.at(-1);
      const joins =
        unsent.current.length >= UNSENT_BATCHES &&
        !stored?.length &&
        !last!.stored?.length &&
        !listing &&
        !last!.listing &&
        last!.ops.length + ops.length <= JOINED_OPS &&
        !overRef.current?.([...last!.ops, ...ops]);
      let sent: Promise<number | void>;
      if (heldRef.current && (stored?.length || !heldText(ops)))
        sent = Promise.reject(new SaveHeld());
      else if (joins) {
        last!.ops.push(...ops);
        const told = last!.tells;
        last!.tells ||= report !== false;
        sent = last!.sent.catch((error: unknown) => {
          throw told ? new SaveBehind() : error;
        });
      } else {
        const batch: Unsent = {
          ops: [...ops],
          stored,
          listing,
          tells: report !== false,
          sent: Promise.resolve(),
        };
        unsent.current.push(batch);
        sent = queue.current.then(() => {
          unsent.current.shift();
          for (const op of batch.ops) if (op.op === 'insert') absent.current.delete(op.id);
          const gone = (id: unknown) =>
            absent.current.has(id as string) && !pageRef.current.get(id as string);
          if (batch.ops.some((op) => Object.values(op).some(gone))) throw new SaveBehind();
          return sendRef.current(batch.ops.map(BlockTextSync.turn), stored, listing);
        });
        batch.sent = sent;
      }
      queue.current = sent.then(
        () => {},
        () => {},
      );
      onWay.current.add(ops);
      const arrived = () => void onWay.current.delete(ops);
      sent.then(arrived, arrived);
      if (hasNoDraft(ops)) askBeforeLeaving(sent);
      let late = false;
      const slowTimer = setTimeout(() => {
        late = true;
        setSlow((now) => now + 1);
      }, SAVE_SLOW_MS);
      const landed = () => {
        clearTimeout(slowTimer);
        if (late) setSlow((now) => now - 1);
      };
      sent.then(landed, landed);
      sent.catch((error: unknown) => {
        if (error instanceof SaveRefused && error.code === 'COLAB_SHARED')
          window.dispatchEvent(new Event(SHARED_ELSEWHERE));
      });
      const drop = () => {
        undrawn.current = undrawn.current.filter((batch) => batch.key !== key);
        setPending((now) => now.filter((batch) => batch.key !== key));
      };
      // The live page resolves a batch when its commit is admitted, a little before the view that
      // shows it reaches `records`: dropping the batch then would take its block away and bring it
      // back. It stays drawn until the view's order reaches the commit's (or `VIEW_WAIT_MS` passes).
      sent.then((at) => {
        if (typeof at !== 'number') return drop();
        setPending((now) =>
          now.map((batch) => (batch.key === key ? { ...batch, shownAt: at } : batch)),
        );
        setTimeout(drop, VIEW_WAIT_MS);
      }, drop);
      const texts = BlockTextSync.of(ops);
      if (current && !texts.has(current)) texts.set(current, 0);
      inflight.current = sent.then(
        (at) => {
          for (const draft of captured) if (draft) void recovery?.admitted(draft);
          for (const id of deleted) void recovery?.forget(id, undefined);
          for (const [text, count] of texts) {
            const shown = text.settled(
              true,
              caret.current,
              typeof at === 'number' ? at : undefined,
              count,
            );
            text.again = false;
            if (text.left) restRef.current(text);
            else showRef.current(text, shown, true);
          }
        },
        (error: unknown) => {
          for (const op of ops) if (op.op === 'insert') absent.current.add(op.id);
          for (const [text, count] of texts) {
            const shown = text.settled(false, caret.current, undefined, count);
            if (text.left) drawRest(text);
            else showRef.current(text, shown, true);
            // The open editor sends it again, and an op behind this one has it too.
            if (text === sync.current || !text.pending || text.sending) continue;
            if (!text.again || drawnText(treeRef.current, text) === undefined) {
              owe(text);
              continue;
            }
            // No editor holds the text any more, so the status line offers it.
            text.again = false;
            refuse(refusalOf(key, [text.operation(text.text, text.base)], error));
          }
        },
      );
      const settled = sent.then(
        () => true,
        (error: unknown) => {
          if (error instanceof SaveBehind) return false;
          if (typeof report === 'function') report(error);
          else if (report) {
            const refusal = refusalOf(key, ops, error);
            if (refusal.retryable) {
              // A timed line (a delete's Undo) no longer tells the truth: the batch did not land.
              clearTimeout(toastTimer.current);
              setToast(undefined);
              refuse(refusal);
            } else noticeRef.current(refusal.message);
          }
          return false;
        },
      );
      lastBatch.current = settled;
      return settled;
    },
    [recovery, drawRest, owe, refuse],
  );
  /** The typing not sent yet, with the marks its new characters take from the text they were
   * typed into (as the editor draws them). It joins this tab's history as a typing run (#6742),
   * unless the caller records it inside a gesture of its own (`record` false). */
  const typedOps = useCallback(
    (current: BlockTextSync, record = true, upTo?: string): BlockOp[] => {
      const op = current.flush(upTo);
      if (!op) return [];
      if (op.op === 'table' && op.action === 'set-cell') {
        // A cell's typing is a step too, so ⌘Z in a cell takes it back (#6742).
        const row = [treeRef.current.get(op.row), pageRef.current.get(op.row)].find(
          (block) => (block?.cells?.[op.column] ?? '') === op.base,
        );
        if (record && row) {
          history.current.typing(row, op, freshRun.current);
          freshRun.current = false;
        }
        return [op];
      }
      if (op.op !== 'text' || !('set' in op)) return [op];
      const from = [textedBlock(op.id), pageRef.current.get(op.id)].find(
        (block) => block?.text === op.base,
      );
      if (record && from) {
        history.current.typing(from, op, freshRun.current);
        freshRun.current = false;
      }
      const closed = closedAt.current;
      closedAt.current = undefined;
      const plainAt = closed?.id === op.id && closed.text === op.base ? closed.at : undefined;
      return [op, ...typedMarks(op.id, op.base, op.set, from?.marks, plainAt)];
    },
    [textedBlock],
  );
  const flush = useCallback(() => {
    clearTimeout(timer.current);
    const current = sync.current;
    const ops = current ? typedOps(current) : [];
    if (!current || !ops.length) return;
    firstUnsent.current = undefined;
    void out(current, ops, undefined, false);
  }, [out, typedOps]);
  /** The text that is left goes out as it was typed, one op after the other. */
  const rest = useCallback(
    (current: BlockTextSync) => {
      drawRest(current);
      const ops = typedOps(current);
      if (ops.length) void out(current, ops, undefined, false);
    },
    [drawRest, out, typedOps],
  );
  restRef.current = rest;
  useEffect(() => {
    const texts = [...owed.current];
    owed.current.clear();
    for (const text of texts) {
      if (text === sync.current) {
        clearTimeout(timer.current);
        timer.current = setTimeout(flush, TEXT_FLUSH_MS);
      } else if (!text.pending || text.sending) continue;
      else if (drawnText(treeRef.current, text) === undefined)
        setRefusals((now) =>
          now.map((refusal) =>
            refusal.ops.some((op) => makes(op, text.id))
              ? { ...refusal, ops: [...refusal.ops, text.operation(text.text, text.base)] }
              : refusal,
          ),
        );
      else {
        text.left = text.again = true;
        rest(text);
      }
    }
  }, [owing, flush, rest]);
  /** The editor closes or goes to another block. What is typed goes out; while an op is on its way,
   * the rest follows it (#8368). */
  const leave = useCallback(() => {
    flush();
    const current = sync.current;
    if (!current) return;
    current.left = true;
    if (current.rest) drawRest(current, [current.rest]);
  }, [flush, drawRest]);
  /** The text with more to send that the editor comes back to. */
  const returning = useCallback(
    (id: string, column?: string) => {
      for (const current of leaving.current.keys())
        if (current.id === id && current.cell?.column === column) {
          drawRest(current);
          current.left = false;
          return current;
        }
      return undefined;
    },
    [drawRest],
  );
  /** A gesture goes out behind the saves before it, from the text that they leave (#9308). While the
   * page reconnects it is refused. */
  const mayChange = useCallback(() => {
    clearTimeout(timer.current);
    if (!heldRef.current) return true;
    noticeRef.current(blockWords.blockEdit.held);
    if (sync.current?.pending) timer.current = setTimeout(flush, TEXT_FLUSH_MS);
    return false;
  }, [flush]);
  /** Flush the active editor and wait until its latest batch is admitted or refused. */
  const settle = useCallback(async () => {
    let last;
    do {
      flush();
      last = lastBatch.current;
      await last;
      // With more typed meanwhile, a gesture that waited for the same save goes on first: a flush
      // before it would send typing that the gesture then takes for unsent (#8592).
      if (sync.current?.pending || owed.current.size)
        await new Promise((resolve) => setTimeout(resolve));
    } while (
      !closed.current &&
      (sync.current?.pending || owed.current.size || lastBatch.current !== last)
    );
  }, [flush]);
  /** Whether everything typed and changed here is stored, once what is on its way has its answer
   * (#9479). A refusal that still waits for its Retry is a no, and so is a save that fails again, or
   * a page that takes no edits any more. */
  const stored = useCallback(async () => {
    let failed = 0;
    let counted;
    while (!closed.current) {
      flush();
      const last = lastBatch.current;
      const landed = await Promise.race([
        last,
        new Promise<undefined>((resolve) => setTimeout(resolve, TEXT_FLUSH_MS)),
      ]);
      if (blockedRef.current) return false;
      if (landed === undefined) continue;
      if (!landed && last !== counted) {
        counted = last;
        failed++;
      }
      // A refused text goes once more by itself, after the page is drawn without it.
      await new Promise((resolve) => setTimeout(resolve));
      if (refusalsRef.current.length || failed > 2) return false;
      if (
        !sync.current?.pending &&
        !owed.current.size &&
        !leaving.current.size &&
        !onWay.current.size &&
        lastBatch.current === last
      )
        return true;
    }
    return false;
  }, [flush]);
  const show = useCallback(
    (current: BlockTextSync, shown: Shown, follows = false) => {
      if (sync.current !== current) return;
      caret.current = shown.caret;
      const next: Editing = {
        id: current.id,
        column: current.cell?.column,
        text: shown.text,
        caret: shown.caret,
        version: ++version.current,
        from: shown.from,
        follows,
        draw: drawOf(current),
        first: () => ({ text: current.text, caret: caret.current }),
      };
      // An agent that writes elsewhere on the page leaves the editor alone (#9184).
      setEditing((now) =>
        now?.id === next.id &&
        now.column === next.column &&
        now.text === shown.text &&
        shown.from === shown.text
          ? now
          : next,
      );
      // Typing that waited for the op in flight goes out now.
      if (!current.pending || current.sending) return;
      clearTimeout(timer.current); // a key set it meanwhile
      timer.current = setTimeout(flush, TEXT_FLUSH_MS);
    },
    [drawOf, flush],
  );
  showRef.current = show;

  const [drafts, setDrafts] = useState<
    ReadonlyMap<string, { block: BlockRecord; editing: Editing }>
  >(new Map());
  const latestDrafts = useRef(drafts);
  latestDrafts.current = drafts;
  const savingDrafts = useRef(new Set<string>());
  /** A cell whose table somebody deleted, with letters that still go out to it. */
  const orphan = useRef<BlockTextSync | undefined>(undefined);
  const [previousPage, setPreviousPage] = useState(pageTree);
  if (previousPage !== pageTree) {
    setPreviousPage(pageTree);
    const current = sync.current;
    // A cell goes with its table.
    const previous = current && previousPage.get(current.cell?.table ?? current.id);
    if (
      current &&
      previous &&
      !restoringEditor &&
      previousPage.visible(previous.id) &&
      !pageTree.visible(previous.id) &&
      editing?.id === current.id &&
      document.activeElement
        ?.closest('[contenteditable=true]')
        ?.closest<HTMLElement>('[data-block-id]')?.dataset.blockId === previous.id
    ) {
      sync.current = undefined;
      setEditing(undefined);
      clearTimeout(timer.current);
      if (current.changed && !current.cell) {
        // Preserve the keyed editor in this render, before React can detach it and its selection.
        const parent = tree.visible(previous.parent) ? previous.parent : PAGE_PARENT;
        const draft = {
          block: { ...previous, parent, text: current.text },
          editing: { ...editing, text: current.text, caret: caret.current },
        };
        setDrafts(new Map(drafts).set(previous.id, draft));
      } else {
        if (current.changed) orphan.current = current;
        else void recovery?.forget(current.id, current.cell);
        // Only an editor the person typed in becomes a draft (#6725): one they only opened leaves
        // with its block, and the status line says why. The keys go on in an empty line in its
        // place, or in the place of the card that took it along (#9191). An empty page has its own.
        let gone = previous;
        while (gone.parent !== PAGE_PARENT && !pageTree.visible(gone.parent))
          gone = previousPage.get(gone.parent)!;
        if (pageTree.children().length) openLine(previousPage.parentOf(gone.id)!, gone.id);
        setClosedByDelete((count) => count + 1);
      }
    }
  }
  useEffect(() => {
    if (closedByDelete) noticeRef.current(strings.blockDelete.remote);
    const cell = orphan.current;
    orphan.current = undefined;
    if (cell) restRef.current(cell);
  }, [closedByDelete]);
  // The line with the caret stays drawn while nobody deleted it: without it its editor would go,
  // and the keys would go nowhere. A tree that lost it does not know it; a deleted one it knows.
  // One whose insert was refused leaves: Retry has its text.
  const caretLine = useRef<BlockRecord | undefined>(undefined);
  const drawnLine = editing && tree.get(editing.id);
  if (drawnLine || !editing) caretLine.current = drawnLine;
  const lost =
    editing && !drawnLine && !absent.current.has(editing.id) && caretLine.current?.id === editing.id
      ? caretLine.current
      : undefined;
  const drawTree = useMemo(
    () =>
      tree.withDrafts([...[...drafts.values()].map(({ block }) => block), ...(lost ? [lost] : [])]),
    [tree, drafts, lost],
  );
  const changeDraft = (id: string, text: string, at: number) => {
    const draft = latestDrafts.current.get(id);
    if (draft) recovery?.remember(id, undefined, draft.block.text ?? '', text);
    setDrafts((now) => {
      const draft = now.get(id);
      return draft
        ? new Map(now).set(id, { ...draft, editing: { ...draft.editing, text, caret: at } })
        : now;
    });
  };
  const removeDraft = async (id: string) => {
    if (recovery && !(await recovery.forget(id, undefined))) return false;
    setDrafts((now) => {
      const next = new Map(now);
      next.delete(id);
      return next;
    });
    return true;
  };
  const keepDraft = async (id: string) => {
    const draft = drafts.get(id);
    if (!draft || !isBlockType(draft.block.type) || savingDrafts.current.has(id)) return;
    savingDrafts.current.add(id);
    const newId = crypto.randomUUID();
    const parent = tree.visible(draft.block.parent) ? draft.block.parent : PAGE_PARENT;
    const siblings = drawTree.children(parent);
    const after = siblings
      .slice(
        0,
        siblings.findIndex((item) => item.id === id),
      )
      .reverse()
      .find((item) => tree.visible(item.id))?.id;
    const op = insertBlock(tree, {
      id: newId,
      type: draft.block.type,
      parent,
      after,
      props: draft.block.props,
      text: draft.editing.text,
    });
    const saved = await out(undefined, [op], undefined, false);
    if (!saved) {
      savingDrafts.current.delete(id);
      noticeRef.current(blockWords.blockEdit.notApplied);
      return;
    }
    let latest = latestDrafts.current.get(id)?.editing ?? draft.editing;
    while (true) {
      if (latest.text !== draft.editing.text && recovery) {
        recovery.remember(newId, undefined, draft.editing.text, latest.text);
        if (!(await recovery.waitForStorage())) {
          savingDrafts.current.delete(id);
          noticeRef.current(blockWords.blockEdit.notApplied);
          return;
        }
      }
      const current = latestDrafts.current.get(id)?.editing ?? latest;
      if (current.text !== latest.text) {
        latest = current;
        continue;
      }
      if (await removeDraft(id)) break;
      const changed = latestDrafts.current.get(id)?.editing;
      if (!changed || changed.text === latest.text) {
        savingDrafts.current.delete(id);
        noticeRef.current(blockWords.blockEdit.notApplied);
        return;
      }
      latest = changed;
    }
    latest = latestDrafts.current.get(id)?.editing ?? latest;
    savingDrafts.current.delete(id);
    arriving.current = newId;
    const replacement = edit(newId, draft.editing.text);
    replacement.typed(latest.text);
    open(replacement, latest.caret);
    if (replacement.pending) flush();
  };
  const discardDraft = async (id: string) => {
    if (savingDrafts.current.has(id)) return;
    savingDrafts.current.add(id);
    if (!(await removeDraft(id))) {
      savingDrafts.current.delete(id);
      noticeRef.current(blockWords.blockEdit.notApplied);
      return;
    }
    savingDrafts.current.delete(id);
    const siblings = drawTree.flat();
    const index = siblings.findIndex((block) => block.id === id);
    const next = [...siblings.slice(index + 1), ...siblings.slice(0, index).reverse()].find(
      (block) => tree.visible(block.id),
    );
    if (next) setSelection(selectBlock(next.id));
    else
      requestAnimationFrame(() =>
        document
          .querySelector<HTMLElement>('[data-slot="block-document"] button, .tmt-side-rail button')
          ?.focus(),
      );
  };

  useEffect(() => {
    const id = blockMenu?.id ?? selection?.focus;
    if (!id || !pageTree.get(id)?.deleted || drafts.has(id)) return;
    // This tab's own undo is bringing it back: the page shows it before the serve does.
    if (tree.visible(id)) return;
    setBlockMenu(undefined);
    noticeRef.current(strings.blockDelete.remote);
  }, [pageTree, tree, blockMenu, selection, drafts]);

  // The page's text for the focused block moved: merge it into what the editor shows.
  useEffect(() => {
    const current = sync.current;
    if (!current || ownOnWay) return;
    // The serve's page, not the drawn one: the focused text merges with what others wrote, and this
    // tab's own batches settle through `BlockTextSync`.
    const text = drawnText(pageTree, current);
    if (text === undefined) {
      // Not on the page yet: this tab's own insert is on its way.
      if (arriving.current === current.id || treeRef.current.visible(current.id)) return;
      // Deleted or gone under another writer: the editor closes; unsent typing is kept on the op.
      flush();
      sync.current = undefined;
      setEditing(undefined);
      return;
    }
    if (arriving.current === current.id) arriving.current = undefined;
    show(current, current.remote(text, caret.current, seq), true);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pageTree, ownOnWay]);

  /** Start editing `id`, the caret at `at` (where a click landed on its text) or at its end. */
  const focus = useCallback(
    (id: string, at?: number) => {
      const block = tree.get(id);
      if (!block || block.text === undefined) return;
      if (isArchived(block)) {
        leave();
        sync.current = undefined;
        setEditing(undefined);
        setSelection(selectBlock(id));
        return;
      }
      setSelection(undefined);
      if (sync.current?.id === id && !sync.current.cell) return;
      leave();
      const next = returning(id) ?? edit(id, block.text);
      const end = [...next.text].length;
      open(next, at === undefined ? end : Math.min(at, end));
    },
    [edit, tree, open, returning, leave],
  );
  /** The caret goes below a new divider: to the next line when that is empty, else to an empty line
   * there (#9191). `before` is the page without the divider, which takes the place after `after`. */
  const goBelow = useCallback(
    (before: BlockTree, divider: string, after: string | undefined) => {
      const parent = (after === undefined ? undefined : before.parentOf(after)) ?? PAGE_PARENT;
      const siblings = before.children(parent);
      const next = siblings[siblings.findIndex(({ id }) => id === after) + 1];
      setSelection(undefined);
      if (next?.type === 'paragraph' && next.text === '')
        open(returning(next.id) ?? edit(next.id, ''), 0);
      else openLine(parent, divider);
    },
    [edit, open, openLine, returning],
  );
  /** The empty line becomes a block of the page: with its first letters, which are one step with it
   * for Undo, or as it is for a key that needs the block (Enter, a paste, its menu). */
  const storeLine = useCallback(
    (text: string, at: number) => {
      const op = lineRef.current;
      if (!op) return;
      drawLine(undefined);
      const ops = [{ ...op, text }];
      const { id, type, parent } = op;
      const block = { id, type, parent, pos: '', props: {}, text, deleted: false };
      history.current.replaced(laidRef.current, ops, block);
      // The letter came from a key, so the next one goes on with the same run.
      freshRun.current = false;
      lastKeyAt.current = Date.now();
      if (text) open(edit(id, text), at);
      arriving.current = id;
      void out(undefined, ops).then((sent) => {
        if (!sent && arriving.current === id) arriving.current = undefined;
      });
    },
    [drawLine, edit, open, out],
  );
  storeRef.current = storeLine;
  const typed = useCallback(
    (id: string, text: string, at: number) => {
      endDeleteLine();
      const stored = !!text && lineRef.current?.id === id;
      if (stored) storeLine(text, at);
      const current = sync.current;
      if (current?.id !== id) return;
      current.typed(text);
      if (!stored) recovery?.remember(id, current.cell, current.base, text);
      caret.current = at;
      const now = Date.now();
      if (now - lastKeyAt.current >= RUN_PAUSE_MS) freshRun.current = true;
      lastKeyAt.current = now;
      const menu = menuRef.current;
      if (menu?.id === id) setMenuAt(text.startsWith('/') ? { ...menu, query: text } : undefined);
      // An @ at a word's start opens the @ menu in a block that takes marks; what follows filters it.
      const block = treeRef.current.get(id);
      const found = block && !current.cell && richType(block.type) ? mentionQuery(text, at) : null;
      // Only an outstanding read needs to preserve the order seen at this keystroke.
      const initialAgents = pendingAgents.current;
      setMentionAt((now) =>
        found
          ? {
              id,
              initialAgents,
              ...found,
              ...(now?.id === id && now.from === found.from && { active: now.active }),
            }
          : undefined,
      );
      clearTimeout(timer.current);
      firstUnsent.current ??= performance.now();
      timer.current = setTimeout(
        flush,
        Math.min(
          TEXT_FLUSH_MS,
          Math.max(0, firstUnsent.current + TEXT_MAX_WAIT_MS - performance.now()),
        ),
      );
    },
    [flush, recovery, storeLine, endDeleteLine],
  );

  /** The person focused a table cell: its text is edited as a block's is, and goes out as
   * `set-cell`. */
  const focusCell = useCallback(
    (table: string, row: string, column: string, at?: number) => {
      setSelection(undefined);
      const current = sync.current;
      if (current?.id === row && current.cell?.column === column) return;
      leave();
      const text = drawnText(treeRef.current, { id: row, cell: { table, column } });
      if (text === undefined) return;
      const next = returning(row, column) ?? edit(row, text, { table, column });
      const end = [...next.text].length;
      open(next, at === undefined ? end : Math.min(at, end));
    },
    [edit, open, returning, leave],
  );
  /** Typing ends and `next` is selected instead; what was typed goes out as it would on blur. */
  const selectInstead = useCallback(
    (next: BlockSelection) => {
      leave();
      sync.current = undefined;
      setEditing(undefined);
      setMenuAt(undefined);
      setSelection(next);
    },
    [leave],
  );
  /** ⌘A with a whole text marked already, or with blocks selected: every block (#9057). */
  const selectAll = useCallback(
    (at: Element) => {
      const page = at.closest('[data-slot="block-doc"]');
      const ids = page ? drawnBlocks(page, treeRef.current) : [];
      if (!ids.length) return;
      const [anchor, focus] = [ids[0]!, ids.at(-1)!].map((block) => block.dataset.blockId!);
      selectInstead({ anchor: anchor!, focus: focus!, still: true });
    },
    [selectInstead],
  );
  /** The x that ↑ and ↓ keep over lines and blocks (#9057), with the place they left the caret at:
   * a caret found anywhere else (a click, typing, ←) starts from its own x. */
  const column = useRef<{ x: number; id: string; column?: string; at: number } | undefined>(
    undefined,
  );
  /** The caret goes on to `stop`: into its text, or onto a block that has none. */
  const enter = useCallback(
    (stop: Stop, direction: Direction, x: number) => {
      if (stop.kind === 'block') {
        selectInstead({ ...selectBlock(stop.id), caretX: x });
        return;
      }
      const cell = stop.kind === 'cell' ? { table: stop.id, column: stop.column } : undefined;
      const id = stop.kind === 'cell' ? stop.row : stop.id;
      const text = drawnText(treeRef.current, { id, cell }) ?? '';
      const element = text ? textElement(stop.element, text) : stop.element;
      const at = element && entry(element, direction, x);
      if (cell) focusCell(cell.table, id, cell.column, at);
      else focus(id, at);
      column.current =
        at !== undefined && (direction === 'up' || direction === 'down')
          ? { x, id, column: cell?.column, at }
          : undefined;
    },
    [focus, focusCell, selectInstead],
  );
  /** An arrow key in a text (#9057): ↑ and ↓ go by drawn line and then to the next block, ← and →
   * leave at the text's ends. False leaves the key to the browser. */
  const walk = useCallback(
    (event: KeyboardEvent, text: string, at: number, range: TextRange): boolean => {
      const direction = ARROWS[event.key];
      const current = sync.current;
      const root = event.currentTarget;
      const page = root.closest('[data-slot="block-doc"]');
      // The word and paragraph keys (Option on a Mac, Ctrl elsewhere) are the browser's inside the
      // text; at its end they go on like the plain arrow, or an empty paragraph would hold them.
      // With Shift they stay in the text: on selected blocks ⌥⇧↑ and ⌥⇧↓ move the block.
      const far = MAC ? event.altKey : event.ctrlKey;
      if (!direction || !current || !page || event.metaKey) return false;
      if (MAC ? event.ctrlKey : event.altKey) return false;
      if (far && event.shiftKey) return false;
      if (!event.shiftKey && range.from !== range.to) return false;
      const upright = direction === 'up' || direction === 'down';
      const way = upright ? direction : wayOut(text, at, direction);
      if (!way) return false;
      if (far && upright && at !== (direction === 'up' ? 0 : [...text].length)) return false;
      const { id, cell } = current;
      const kept = column.current;
      const x =
        upright && kept?.id === id && kept.column === cell?.column && kept.at === at
          ? kept.x
          : (caretX(root) ?? root.getBoundingClientRect().left);
      const line = upright ? lineStep(root, direction, x) : undefined;
      if (event.shiftKey) {
        // Letters while the selection stays in the text; past its edge, whole blocks. A cell's
        // selection goes over to its table first.
        if (line !== undefined) return false;
        const block = cell?.table ?? id;
        const ids = drawnBlocks(page, treeRef.current).map((one) => one.dataset.blockId!);
        const next = ids[ids.indexOf(block) + (way === 'up' || way === 'left' ? -1 : 1)];
        if (!cell && !next) return false;
        selectInstead({ anchor: block, focus: cell ? block : next! });
        return true;
      }
      if (line !== undefined) {
        placeCaret(root, line);
        revealCaret(root);
        column.current = { x, id, column: cell?.column, at: line };
        return true;
      }
      const from = cell ? { id: cell.table, row: id, column: cell.column } : { id };
      const next = nextStop(stops(page, treeRef.current), from, way, x);
      if (!next) return false;
      enter(next, way, x);
      return true;
    },
    [enter, selectInstead],
  );
  /** A new empty row after `after` (last when absent), its first cell focused: one gesture. */
  const addRowTo = useCallback(
    async (table: string, after?: string | null) => {
      const first = tableColumns(treeRef.current.get(table)?.props ?? {})[0];
      if (!first) return;
      flush();
      if (!mayChange()) return;
      leave();
      const row = crypto.randomUUID();
      const ops = [addRow(table, row, after)];
      history.current.record(treeRef.current, ops);
      arriving.current = row;
      open(edit(row, '', { table, column: first.id }), 0);
      if (!(await out(undefined, ops))) {
        // Refused: no row was added, and the editor closes.
        if (sync.current?.id === row) {
          arriving.current = undefined;
          owe(sync.current);
          sync.current = undefined;
          setEditing(undefined);
        }
      }
    },
    [edit, flush, open, out, mayChange, leave, owe],
  );
  /** What is typed goes out, as a step of its own, and the page's blocks as they are after it. */
  const typedFirst = useCallback(
    (current: BlockTextSync) => {
      const before = treeRef.current;
      const typing = typedOps(current);
      return {
        typing,
        tree: typing.length ? new BlockTree(applyOps([...before.records()], typing)) : before,
      };
    },
    [typedOps],
  );
  /** ⌘Z while typing takes back the latest step as it is at the key (#9191). What is not sent yet
   * goes out as a step first. */
  const replayTyped = useCallback(
    (current: BlockTextSync, step: 'undo' | 'redo') => {
      clearTimeout(timer.current);
      const { typing, tree } = typedFirst(current);
      if (typing.length) void out(current, typing, undefined, false);
      replayRef.current(step, tree);
    },
    [typedFirst, out],
  );
  /** A key in the focused cell; true when the cell took it. Tab and Shift+Tab move along the
   * table's cells, and Tab in the last cell adds a row; Esc selects the table. A cell is plain
   * text, so the format keys and Enter do nothing. */
  const cellKey = useCallback(
    (event: KeyboardEvent, text: string, at: number, range: TextRange): boolean => {
      const current = sync.current;
      if (!current?.cell) return false;
      const { table, column } = current.cell;
      // ⌘Z and ⌘⇧Z (or ⌘Y) in a cell use this tab's one history, as in a block (#6742): the cell's
      // typing goes out as a step first, so ⌘Z takes it back, never an earlier step elsewhere.
      const step = historyKey(event);
      if (step) {
        current.typed(text);
        replayTyped(current, step);
        return true;
      }
      if (allKey(event) && range.from === 0 && range.to === [...text].length) {
        current.typed(text);
        selectAll(event.currentTarget);
        return true;
      }
      const formatKey = formatKeyOf(event);
      if (formatKey || event.key === 'Enter') return true;
      if ((event.altKey || event.metaKey || event.ctrlKey) && !(event.key in ARROWS)) return false;
      current.typed(text);
      if (event.key === 'Escape') {
        leave();
        sync.current = undefined;
        setEditing(undefined);
        setSelection(selectBlock(table));
        return true;
      }
      if (event.key !== 'Tab') return walk(event, text, at, range);
      const tree = treeRef.current;
      const columns = tableColumns(tree.get(table)?.props ?? {}).map((c) => c.id);
      const rows = tree.rows(table).map((r) => r.id);
      const from = rows.indexOf(current.id) * columns.length + columns.indexOf(column);
      const next = from + (event.shiftKey ? -1 : 1);
      if (next >= rows.length * columns.length) void addRowTo(table, rows.at(-1));
      else if (next >= 0 && from >= 0)
        focusCell(table, rows[Math.floor(next / columns.length)]!, columns[next % columns.length]!);
      // Tab never leaves the table, even at its first cell.
      return true;
    },
    [selectAll, focusCell, addRowTo, replayTyped, leave, walk],
  );

  /** The Enter that made `into` of `current` was refused: its text goes back, with what was typed
   * since, also into the blocks that later Enters made of it. */
  const giveBack = useCallback(
    (current: BlockTextSync, into: BlockTextSync) => {
      const parts: BlockTextSync[] = [];
      const collect = (part: BlockTextSync) => {
        parts.push(part);
        const made = [...cameFrom.current].filter(([, from]) => from === part);
        for (const [next] of made.reverse()) collect(next);
      };
      if (cameFrom.current.has(into)) collect(into);
      const here = parts.indexOf(sync.current!);
      const head = [current, ...parts.slice(0, Math.max(here, 0))].map(({ text }) => text).join('');
      const text = [current, ...parts].map((part) => part.text).join('');
      for (const part of parts) cameFrom.current.delete(part);
      if (parts.length) current.put(text);
      recovery?.remember(current.id, undefined, current.base, current.text);
      // Their text is kept with this one now: offered as well, it would stand twice (#9375).
      for (const part of parts) void recovery?.forget(part.id, undefined);
      if (here >= 0) {
        arriving.current = undefined;
        openNow(current, [...head].length + caret.current, current.text);
      }
      owe(current);
    },
    [openNow, owe, recovery],
  );
  /** Enter at scalar `at`: the rest of the text starts a new block, focused at its start. */
  const split = useCallback(
    async (current: BlockTextSync, at: number) => {
      if (!mayChange() || !treeRef.current.visible(current.id)) return;
      const { text } = current;
      const newId = crypto.randomUUID();
      const whole = splitBlock(treeRef.current, current.id, at, newId, {
        text,
        base: current.base,
      });
      const tooBig = over?.(whole);
      if (tooBig) {
        noticeRef.current(strings.blockEdit.tooLarge(tooBig));
        flush();
        return;
      }
      const { typing, tree } = typedFirst(current);
      const ops = splitBlock(tree, current.id, at, newId, { text, base: text });
      history.current.record(tree, ops);
      const scalars = [...text];
      current.put(scalars.slice(0, at).join(''));
      const kept = typedOps(current, false);
      const into = edit(newId, scalars.slice(at).join(''));
      cameFrom.current.set(into, current);
      arriving.current = newId;
      open(into, 0);
      // The split carries the text that was kept as this block's draft, so that draft goes when it
      // lands, even when this block's own text needs no op (#6795).
      const ahead = recovery?.matching(current.id, undefined, text);
      const own = (op: BlockOp) => op.op === 'text' && op.id === current.id;
      const landed = await out(undefined, [...typing, ...kept, ...ops.filter((op) => !own(op))]);
      if (!landed) return giveBack(current, into);
      cameFrom.current.delete(into);
      // A text that was refused before the split did not land with it.
      if (ahead && !current.pending) void recovery?.admitted(ahead);
    },
    [edit, open, out, flush, over, recovery, mayChange, typedFirst, typedOps, giveBack],
  );

  /** Enter on the empty last line of a topic: false anywhere else (`leaveTopic`). */
  const leaveBelow = useCallback(
    (current: BlockTextSync): boolean => {
      const tree = treeRef.current;
      const newId = crypto.randomUUID();
      const ops = leaveTopic(tree, current.id, current.text, newId);
      if (!ops.length || !mayChange()) return false;
      // What was typed and taken out again needs no save of its own: the line goes.
      history.current.record(tree, ops);
      arriving.current = newId;
      open(edit(newId, ''), 0);
      void out(undefined, ops).then((sent) => {
        if (!sent && arriving.current === newId) arriving.current = undefined;
      });
      return true;
    },
    [edit, open, out, mayChange],
  );

  /** Backspace at the start: the text joins the end of the text block before it, focused at the
   * join, and this block is deleted. */
  const join = useCallback(
    async (current: BlockTextSync) => {
      if (!mayChange()) return;
      const { text } = current;
      const previous = joinTarget(treeRef.current, current.id);
      if (!previous) return;
      if (byteLength(previous.text! + text) > BLOCK_TEXT_BYTES) {
        noticeRef.current(blockWords.blockEdit.blockFull);
        flush();
        return;
      }
      const { typing, tree } = typedFirst(current);
      const ops = joinBlock(tree, current.id, text);
      history.current.record(tree, ops);
      // A text with changes on their way goes on with them.
      const before = texted.current.get(previous.id);
      const into = before?.sending ? before : edit(previous.id, previous.text!);
      drawRest(into);
      into.left = false;
      const parent = cameFrom.current.get(current);
      cameFrom.current.delete(current);
      const at = [...into.text].length;
      into.put(into.text + text);
      const kept = typedOps(into, false);
      open(into, at);
      const own = (op: BlockOp) => op.op === 'text' && 'set' in op;
      const landed = await out(into, [...typing, ...kept, ...ops.filter((op) => !own(op))]);
      // Refused by itself, the block it took away is still there, with its text.
      if (landed || parent || !pageRef.current.get(current.id)) return;
      const now = [...into.text];
      const back = caretThrough([...now.slice(0, at), ...text].join(''), into.text, at);
      const place = caret.current - back;
      into.put(now.slice(0, back).join(''));
      current.put(now.slice(back).join(''));
      if (sync.current === into) openNow(current, Math.max(0, place), current.text);
      flush();
      owe(into);
      owe(current);
    },
    [edit, flush, open, openNow, out, mayChange, typedFirst, typedOps, drawRest, owe],
  );

  /** A format key or a pasted link on `range` of the focused block: the mark goes on, or off when
   * the whole range has it, in one batch with the typing not sent yet. */
  const format = useCallback(
    async (
      current: BlockTextSync,
      range: TextRange,
      mark: TextMark,
      value: unknown = true,
      toggle = true,
    ) => {
      if (range.from >= range.to || !mayChange()) return;
      const block = textedBlock(current.id);
      if (!block) return;
      const ops = typedOps(current);
      let local: BlockRecord;
      try {
        [local] = applyOps([block], ops) as [BlockRecord];
      } catch {
        return;
      }
      // The page moved under the typing: the range no longer names what the person selected.
      if (local.text !== current.text) {
        if (ops.length) void out(current, ops, undefined, false);
        return;
      }
      const on =
        toggle &&
        marked(local.marks, range.from, range.to, mark, value === true ? undefined : value);
      const valued = !isFlag(mark);
      const op: BlockOp = {
        op: 'text',
        id: current.id,
        format: { ...range, mark, value: on ? (valued ? null : false) : value },
      };
      history.current.record(new BlockTree([local]), [op]);
      await out(current, [...ops, op]);
    },
    [out, typedOps, mayChange, textedBlock],
  );
  /** A space or Enter typed after a bare URL links it (#7202). The typing goes out first and the
   * link is a step of its own, so ⌘Z takes the link back before the text. */
  const linkTyped = useCallback(
    async (current: BlockTextSync, at: number) => {
      if (!mayChange()) return;
      const block = textedBlock(current.id);
      if (!block) return;
      const ops = typedOps(current);
      let local: BlockRecord;
      try {
        [local] = applyOps([block], ops) as [BlockRecord];
      } catch {
        return;
      }
      // Linked or code text, or a page that moved under the typing, keeps the typing only.
      const link =
        local.text === current.text
          ? autolinkBefore(current.text, local.marks ?? [], at)
          : undefined;
      if (!link) {
        if (ops.length) await out(current, ops);
        return;
      }
      const op: BlockOp = {
        op: 'text',
        id: current.id,
        format: { from: link.from, to: link.to, mark: 'link', value: link.value },
      };
      history.current.record(new BlockTree([local]), [op]);
      await out(current, [...ops, op]);
    },
    [out, typedOps, mayChange, textedBlock],
  );
  /** Where a typed Markdown conversion left the caret, in the text it made (#7218): typing right
   * there starts plain text instead of taking the closed construct's marks. */
  const closedAt = useRef<{ id: string; text: string; at: number }>(undefined);
  /** A typed delimiter that closes `**b**`, `*i*`, `_i_`, `` `c` `` or `~~s~~` converts it (#7218).
   * One op takes the text from the page's to the converted one, as a list conversion does; the
   * history has the typing as one step and the conversion as the next, so ⌘Z gives the literal
   * characters back before it takes the typing. */
  const markdownTyped = useCallback(
    async (current: BlockTextSync, at: number) => {
      if (!mayChange()) return;
      const block = textedBlock(current.id);
      const literal = current.text;
      const base = block?.text ?? '';
      const typing = current.operation(literal, base);
      const closed = closedAt.current;
      const plainAt = closed?.id === current.id && closed.text === base ? closed.at : undefined;
      let before: BlockRecord | undefined;
      try {
        [before] = applyOps(block ? [block] : [], [
          typing,
          ...typedMarks(current.id, base, literal, block?.marks, plainAt),
        ]);
      } catch {
        before = undefined;
      }
      // Code text, or a page that moved under the typing, keeps the typing only.
      const converted =
        block && before?.text === literal
          ? typedMarkdown(literal, before.marks ?? [], at, at + 1)
          : undefined;
      if (!block || !before || !converted || typing.op !== 'text' || !('set' in typing)) {
        flush();
        return;
      }
      const formats = converted.added.map((mark): BlockOp => ({
        op: 'text',
        id: current.id,
        format: { from: mark.from, to: mark.to, mark: mark.mark, value: mark.value ?? true },
      }));
      if (literal !== base) {
        history.current.typing(block, typing, freshRun.current);
        freshRun.current = false;
      }
      // The marks stay on text the conversion keeps, so undo clears them before the literal
      // characters come back; a format beside a whole-text set would otherwise leave with it.
      const conversion = current.operation(converted.s, literal);
      const tree = new BlockTree([before]);
      history.current.record(
        tree,
        [conversion, ...formats],
        [
          ...formats.flatMap((op) =>
            op.op === 'text' && 'format' in op
              ? [
                  {
                    ...op,
                    format: { ...op.format, value: isFlag(op.format.mark) ? false : null },
                  } as BlockOp,
                ]
              : [],
          ),
          ...inverseOps(tree, [conversion]),
        ],
      );
      current.put(converted.s);
      const ops = [...typedOps(current, false), ...formats];
      closedAt.current = { id: current.id, text: converted.s, at: converted.caret };
      showRef.current(current, {
        text: converted.s,
        caret: converted.caret,
        from: literal,
        dropped: false,
      });
      await out(current, ops);
    },
    [flush, out, typedOps, mayChange, textedBlock],
  );
  /** Tab or Shift+Tab in a list item or to-do: its indent moves, with the typing not sent yet. */
  const indent = useCallback(
    async (current: BlockTextSync, by: 1 | -1) => {
      if (!mayChange()) return;
      const ops = indentBlock(treeRef.current, current.id, by);
      if (!ops.length) {
        flush();
        return;
      }
      history.current.record(treeRef.current, ops);
      await out(current, [...typedOps(current), ...ops]);
    },
    [flush, out, typedOps, mayChange],
  );
  /** Turns the focused paragraph into another text type in place, showing `text` with the caret at
   * `at`. Refused, it shows `lead` and what it held by then, as a paragraph again. */
  const turnFocused = useCallback(
    async (
      current: BlockTextSync,
      retype: BlockOp,
      text: string,
      { at = 0, lead = '', marks = [] }: { at?: number; lead?: string; marks?: BlockOp[] } = {},
    ) => {
      const literal = current.text;
      // The typed filter or marker is gone from the text, which may then need no op of its own:
      // its draft goes when the change lands, as a split's does.
      const ahead = recovery?.matching(current.id, undefined, literal);
      current.put(text);
      const ops = [...typedOps(current, false), retype, ...marks];
      showRef.current(current, { text, caret: at, from: literal, dropped: false });
      const landed = await out(current, ops);
      if (landed && ahead) void recovery?.admitted(ahead);
      if (!landed && sync.current === current) {
        const shown = current.text;
        const restored = lead + shown;
        current.put(restored);
        showRef.current(current, {
          text: restored,
          caret: [...lead].length + caret.current,
          from: shown,
          dropped: false,
        });
      }
    },
    [out, recovery, typedOps],
  );
  /** A block-start marker converts the paragraph. Undo restores the literal marker as one step,
   * even if the typing had not reached the page. */
  const convertStart = useCallback(
    async (current: BlockTextSync, marker: string, entry: string) => {
      if (!mayChange()) return;
      const block = treeRef.current.get(current.id);
      const literal = current.text;
      if (block?.type !== 'paragraph' || !literal.startsWith(marker)) {
        flush();
        return;
      }
      const text = literal.slice(marker.length);
      const base = block.text ?? '';
      const [before] = applyOps(
        [block],
        [current.operation(literal), ...typedMarks(current.id, base, literal, block.marks)],
      );
      if (!before || before.text !== literal) {
        flush();
        return;
      }
      const type = insertType(entry);
      if (type === 'divider') {
        if (text) {
          flush();
          return;
        }
        const divider = crypto.randomUUID();
        const replace: BlockOp[] = [
          insertBlock(treeRef.current, { id: divider, type, after: current.id }),
          { op: 'delete', id: current.id },
        ];
        history.current.record(new BlockTree([before]), replace);
        const typing = typedOps(current, false);
        sync.current = undefined;
        setEditing(undefined);
        goBelow(treeRef.current, divider, current.id);
        const below = lineRef.current;
        const landed = await out(undefined, [...typing, ...replace]);
        if (!landed && (!sync.current || (below && lineRef.current === below))) {
          open(current, marker.length);
          setSelection(undefined);
        }
        return;
      }
      const props = insertProps(entry, type);
      const retype: BlockOp = {
        op: 'retype',
        id: current.id,
        type,
        ...(props && { props }),
      };
      history.current.record(new BlockTree([before]), [current.operation(text, literal), retype]);
      await turnFocused(current, retype, text, { lead: marker });
    },
    [flush, open, out, turnFocused, typedOps, mayChange, goBelow],
  );
  /** A URL pasted over a selected range links the range. */
  const pasteUrl = useCallback(
    (id: string, url: string, text: string, range: TextRange): boolean => {
      const current = sync.current;
      const block = treeRef.current.get(id);
      if (current?.id !== id || !block || !richType(block.type) || !validMarkValue('link', url))
        return false;
      current.typed(text);
      void format(current, range, 'link', url);
      return true;
    },
    [format],
  );

  /** The link popover's Apply (a URL) or Remove link (`null`) on a range of the focused block
   * (#7218): one `link` format, nothing when the text moved since ⌘K opened it. */
  const setLink = useCallback(
    (id: string, url: string | null, text: string, range: TextRange): boolean => {
      const current = sync.current;
      const block = treeRef.current.get(id);
      if (current?.id !== id || !block || !richType(block.type) || current.text !== text)
        return false;
      if (url !== null && !validMarkValue('link', url)) return false;
      // The popover closes and gives the text its focus first.
      setTimeout(() => {
        const [from, to] = [range.from, range.to].map((at) => caretThrough(text, current.text, at));
        if (sync.current === current)
          void format(current, { from: from!, to: to! }, 'link', url, false);
      });
      return true;
    },
    [format],
  );

  /** Why a paste of `count` blocks cannot go in, or nothing. `here` of them go into blocks that are
   * there. What was deleted lately counts, as the serve counts it. */
  const pasteRefused = useCallback(
    (tree: BlockTree, count: number, here: number, tooBig: TooLarge | undefined) => {
      const room = here + Math.max(0, BLOCKS - [...tree.records()].length);
      if (count > room)
        return blockWords.blockEdit.pasteTooMany(count, room, history.current.canRedo());
      return tooBig && blockWords.blockEdit.pasteTooBig(tooBig);
    },
    [],
  );

  /** A paste that makes blocks (#6742): one gesture with the typing not sent yet. One block's worth
   * goes into the focused block as typing does; more splits it, focused at the end of the paste. */
  const pasteInto = useCallback(
    async (
      current: BlockTextSync,
      range: TextRange,
      blocks: readonly PastedBlock[],
      plain = '',
    ): Promise<void> => {
      if (!mayChange()) return;
      const before = treeRef.current;
      const block = before.get(current.id);
      if (!block) return;
      const scalars = [...current.text];
      const rest = scalars.slice(0, range.from).join('') + scalars.slice(range.to).join('');
      const [one] = blocks as [PastedBlock];
      // What a topic lost on the clipboard, said once the rest of it is in (#9479).
      const count = blocks.reduce((sum, { left = 0 }) => sum + left, 0);
      const left = count ? strings.blockDelete.left(count) : undefined;
      // One paragraph's worth is typing, even into an empty paragraph (a linked URL, say): only
      // another type replaces an empty paragraph.
      if (
        blocks.length === 1 &&
        (one.type === 'paragraph' || !(block.type === 'paragraph' && !rest))
      ) {
        // Inline: the pasted text is typing, with its own marks on top.
        const head = scalars.slice(0, range.from).join('');
        const text = head + one.text + scalars.slice(range.to).join('');
        const shown = current.text;
        current.put(text);
        const caretAt = [...head].length + [...one.text].length;
        showRef.current(current, { text, caret: caretAt, dropped: false, from: shown });
        const typing = typedOps(current, false);
        const marks: BlockOp[] = one.marks.map((mark) => ({
          op: 'text',
          id: current.id,
          format: {
            from: mark.from + [...head].length,
            to: mark.to + [...head].length,
            mark: mark.mark,
            value: mark.value ?? true,
          },
        }));
        history.current.record(before, [...typing, ...marks]);
        if (left) noticeRef.current(left);
        await out(current, [...typing, ...marks]);
        return;
      }
      const ids = blocks.slice(1).map(() => crypto.randomUUID());
      const {
        ops,
        focus,
        text,
        caret: caretAt,
      } = pasteBlocks(
        before,
        current.id,
        range,
        { text: current.text, base: current.base },
        blocks,
        ids,
      );
      const tooBig = over?.(ops);
      if (tooBig?.store && plain) {
        // A page outside the page store takes less at once: what fits goes in as one block.
        const set = plainText(
          scalars.slice(0, range.from).join('') + plain + scalars.slice(range.to).join(''),
        );
        const whole: BlockOp = {
          op: 'text',
          id: current.id,
          set,
          base: current.base,
          overlap: 'both',
        };
        if (byteLength(set) <= BLOCK_TEXT_BYTES && !over?.([whole])) {
          const asText = blockWords.blockEdit.pasteAsText(blocks.length);
          noticeRef.current([asText, left].filter(Boolean).join(' '));
          return pasteInto(current, range, [
            { type: 'paragraph', text: plainText(plain), marks: [] },
          ]);
        }
      }
      const refused = pasteRefused(before, blocks.length, 1, tooBig);
      if (refused) {
        noticeRef.current(refused);
        flush();
        return;
      }
      if (left) noticeRef.current(left);
      history.current.record(before, ops);
      if (focus === current.id) {
        // One block into an empty paragraph, which turned into it in place.
        const at = ops.findIndex((op) => op.op === 'retype');
        await turnFocused(current, ops[at]!, text, { at: caretAt, marks: ops.slice(at + 1) });
        return;
      }
      const whole = current.text;
      const first = [...whole].slice(0, range.from).join('') + one.text;
      const { typing, tree } = typedFirst(current);
      const made = pasteBlocks(tree, current.id, range, { text: whole, base: whole }, blocks, ids);
      current.put(first);
      const kept = typedOps(current, false);
      const into = edit(focus, text);
      cameFrom.current.set(into, current);
      arriving.current = focus;
      open(into, caretAt);
      const own = (op: BlockOp) => op.op === 'text' && 'set' in op;
      const all = [...typing, ...kept, ...made.ops.filter((op) => !own(op))];
      if (await out(undefined, all, undefined, true, true)) {
        cameFrom.current.delete(into);
        return;
      }
      // Refused: the text is as it was before the paste, with what was typed since.
      const tail = [...whole].slice(range.from).join('');
      const typed = textMerge.merge(text, tail, into.text, 'both').text;
      if (sync.current === into) caret.current = caretThrough(into.text, typed, caret.current);
      into.put(typed);
      current.put([...whole].slice(0, range.from).join(''));
      giveBack(current, into);
    },
    [
      edit,
      open,
      out,
      flush,
      over,
      pasteRefused,
      turnFocused,
      typedOps,
      mayChange,
      typedFirst,
      giveBack,
    ],
  );
  /** What this person may paste: a guest sets no topic and no assignee, so those stay behind. */
  const pastable = useCallback(
    (blocks: readonly PastedBlock[]) =>
      guest
        ? blocks.map(flat).map(({ props, ...block }): PastedBlock => {
            if (!given(props)) return { ...block, ...(props && { props }) };
            const { topic: _topic, assignee: _assignee, ...rest } = props!;
            return { ...block, props: rest };
          })
        : blocks,
    [guest],
  );
  /** A topic pasted while a text on the page itself is edited stands below that text, or in the place
   * of an empty paragraph. False where no topic can be: its text goes in as a heading. */
  const pasteTopics = useCallback(
    (current: BlockTextSync, text: string, blocks: readonly PastedBlock[]): boolean => {
      const tree = treeRef.current;
      const here =
        tree.parentOf(current.id) === PAGE_PARENT || blocks.some((one) => isCutTopic(tree, one));
      if (guest || !here || !mayChange()) return false;
      const made = insertPasted(tree, current.id, blocks, () => crypto.randomUUID());
      const empty = !text && tree.get(current.id)!.type === 'paragraph';
      const ops: BlockOp[] = [
        ...made.ops,
        ...(empty ? [{ op: 'delete' as const, id: current.id }] : []),
      ];
      const refused = pasteRefused(tree, blocks.length, 0, over?.(ops));
      if (refused) noticeRef.current(refused);
      current.typed(text);
      if (refused) return true;
      if (!empty) leave();
      sync.current = undefined;
      setEditing(undefined);
      history.current.record(treeRef.current, ops);
      void out(undefined, ops);
      setSelection(selectBlock(made.ids.at(-1)!));
      if (made.left) noticeRef.current(strings.blockDelete.left(made.left));
      return true;
    },
    [guest, leave, mayChange, over, out, pasteRefused],
  );

  /** A topic that was cut from the page of this one is not pasted into it: that would leave what was
   * said in it behind, and only the page itself can bring it back. */
  const cutHere = useCallback(
    (blocks: readonly PastedBlock[]): boolean => {
      const one = blocks.find(
        ({ topic }) => topic?.cut && topic.from === pageId && pageHas?.(topic.id) === false,
      );
      if (one) noticeRef.current(strings.topic.cutHere(one.text.trim()));
      return !!one;
    },
    [pageId, pageHas],
  );

  /** Text or HTML pasted into the focused block: blocks when it holds structure, else the editor's
   * own paste. */
  const pasteStructure = useCallback(
    (id: string, html: string, plain: string, text: string, range: TextRange): boolean => {
      const current = sync.current;
      const block = treeRef.current.get(id);
      // A table cell keeps the editor's own paste.
      if (current?.id !== id || current.cell || !block || !isBlockType(block.type)) return false;
      if (block.text === undefined) return false;
      // A paste that would take a block of code past its limit pastes nothing and says so (#6742):
      // the serve would refuse the batch, and the person would see their text not saved.
      const scalars = [...text];
      const head = scalars.slice(0, range.from).join('');
      const tail = scalars.slice(range.to).join('');
      const result = pasted(block.type, html, plain, { before: head, after: tail });
      const parts = result?.blocks.map((one) => one.text) ?? [plain];
      const texts = parts.map(
        (part, at) => (at === 0 ? head : '') + part + (at === parts.length - 1 ? tail : ''),
      );
      if (texts.some((one) => byteLength(one) > BLOCK_TEXT_BYTES)) {
        noticeRef.current(blockWords.blockEdit.pasteTooLong(BLOCK_TEXT_BYTES / 1024));
        return true;
      }
      if (!result) return false;
      if (cutHere(result.blocks)) return true;
      if (
        !inTopic &&
        result.blocks.some(({ topic }) => topic) &&
        pasteTopics(current, text, result.blocks)
      )
        return true;
      current.typed(text);
      void pasteInto(current, range, pastable(result.blocks.map(flat)), plain);
      return true;
    },
    [cutHere, pasteInto, pasteTopics, pastable, inTopic],
  );

  /** The line without what was typed for the menu. When none of that went out yet there is nothing to
   * send either, so the draft goes here: a reload would bring it back (#9466). */
  const dropSlash = useCallback(
    (current: BlockTextSync) => {
      current.put('');
      recovery?.remember(current.id, current.cell, current.base, current.text);
    },
    [recovery],
  );
  /** The insert menu's choice: the slash paragraph turns into another text type in place, and a
   * new block of any other type replaces it. A paragraph just clears the slash. */
  const pick = useCallback(
    async (entry: string) => {
      const insert = insertAtRef.current;
      if (insert) {
        setInsertAt(undefined);
        if (entry === WHITEBOARD.id) {
          openWhiteboard?.();
          return;
        }
        if (entry === 'file') {
          setChoosing((now) => ({ after: insert.after, id: (now?.id ?? 0) + 1 }));
          return;
        }
        const type = insertType(entry);
        const newId = crypto.randomUUID();
        const text = TEXT_TYPES.has(type);
        const ops: BlockOp[] = [
          insertBlock(treeRef.current, {
            id: newId,
            type,
            after: insert.after,
            ...(text && { text: '' }),
            props: insertProps(entry, type),
          }),
        ];
        const focus = entry === 'toggle' ? appendToggleChild(ops, newId) : text ? newId : undefined;
        history.current.record(treeRef.current, ops);
        if (focus) {
          arriving.current = focus;
          open(edit(focus, ''), 0);
        } else if (type === 'question') setAuthoring(newId);
        else if (type === 'divider') goBelow(treeRef.current, newId, insert.after);
        if (!(await out(undefined, ops)) && arriving.current === focus)
          arriving.current = undefined;
        return;
      }
      const current = sync.current;
      const at = menuRef.current;
      if (!current || at?.id !== current.id) return;
      setMenuAt(undefined);
      if (entry === WHITEBOARD.id) {
        // The line is empty again, and the keys are the board's.
        dropSlash(current);
        leave();
        sync.current = undefined;
        setEditing(undefined);
        openWhiteboard?.();
        return;
      }
      const type = insertType(entry);
      if (type === 'paragraph' || entry === 'file') {
        dropSlash(current);
        open(current, 0);
        flush();
        // The picked files go after the cleared paragraph (#6202).
        if (entry === 'file') setChoosing((now) => ({ after: current.id, id: (now?.id ?? 0) + 1 }));
        return;
      }
      if (!mayChange()) return;
      const block = treeRef.current.get(current.id);
      if (block?.type === 'paragraph' && (RETYPE_TYPES as readonly string[]).includes(type)) {
        const props = insertProps(entry, type);
        const retype: BlockOp = { op: 'retype', id: block.id, type, ...(props && { props }) };
        // Undo gives back the empty paragraph the menu opened in, without the typed filter.
        history.current.record(new BlockTree([{ ...block, text: '', marks: [] }]), [retype]);
        await turnFocused(current, retype, '');
        return;
      }
      const newId = crypto.randomUUID();
      const text = TEXT_TYPES.has(type);
      const question = type === 'question';
      const ops: BlockOp[] = [
        insertBlock(treeRef.current, {
          id: newId,
          type,
          after: current.id,
          ...(text && { text: '' }),
          props: insertProps(entry, type),
        }),
        { op: 'delete', id: current.id },
      ];
      const focus = entry === 'toggle' ? appendToggleChild(ops, newId) : text ? newId : undefined;
      history.current.record(treeRef.current, ops);
      if (focus) {
        arriving.current = focus;
        open(edit(focus, ''), 0);
      } else {
        sync.current = undefined;
        setEditing(undefined);
        if (question) setAuthoring(newId);
        else if (type === 'divider') goBelow(treeRef.current, newId, current.id);
      }
      if (!(await out(undefined, ops)) && arriving.current === focus) arriving.current = undefined;
    },
    [edit, open, out, flush, leave, dropSlash, turnFocused, mayChange, goBelow, openWhiteboard],
  );

  /** A notice in the status line, in place of a delete's. */
  const notice = useCallback((message: string) => {
    clearTimeout(toastTimer.current);
    setToast((now) => ({ count: 0, notice: message, id: (now?.id ?? 0) + 1 }));
    toastTimer.current = setTimeout(() => setToast(undefined), TOAST_MS);
  }, []);
  noticeRef.current = notice;
  /** Sends the oldest refused batch again, as a new turn of this tab's queue. */
  const retryRefused = useCallback(() => {
    const [first] = refusalsRef.current;
    if (!first) return;
    setRefusals((now) => now.filter((refusal) => refusal.key !== first.key));
    void out(undefined, first.ops);
  }, [out]);
  /** Files dropped or pasted where this page cannot take them now (#6274). */
  const refuseFiles = useCallback(
    () => notice(guest ? strings.guest.noFilesNow : blockWords.blockFiles.unavailable),
    [notice, guest],
  );
  /** Files whose uploads are under way: they count against the page's cap until their batch. */
  const adding = useRef(0);
  /**
   * Add files to the page (#6202), after `after` (the focused, else the selected, else the last
   * block). Each file is one gesture: its tile shows at once while it uploads, then one batch
   * inserts its block and lists the file. Files the page cannot take are refused before any
   * upload. A failed upload, or a batch the serve refused, leaves the tile failed with Retry; a
   * stored file is never uploaded again, and one never listed is left for the sweep.
   */
  const attach = useCallback(
    async (picked: readonly File[], after?: string) => {
      if (!files || !picked.length) return;
      if (!fitsAttachments(files.count() + adding.current, picked.length))
        return notice(
          guest
            ? strings.guest.filesFull
            : blockWords.blockFiles.full(attachment.DOCUMENT_ATTACHMENTS),
        );
      // Each file holds its place under the cap until it is refused, its upload fails or its
      // batch settles (the page's list then counts it, or it was not added).
      adding.current += picked.length;
      clearTimeout(timer.current);
      flush();
      const current = sync.current;
      const top = treeRef.current.children();
      let anchor = after ?? current?.id ?? selection?.focus ?? top[top.length - 1]?.id;
      // The first file's tile draws before the page waits for a batch still in flight, so a slow
      // or stalled earlier write shows the file as uploading, never nothing (#6274).
      let settled = false;
      for (const file of picked) {
        const read = await readBlockFile(file);
        if (typeof read === 'string') {
          adding.current--;
          notice(blockWords.blockFiles[read](file.name));
          continue;
        }
        const id = crypto.randomUUID();
        const place = (stored?: StoredAttachment) =>
          insertBlock(treeRef.current, {
            id,
            ...fileBlock(read, stored),
            ...(anchor ? { after: anchor } : { parent: PAGE_PARENT }),
          });
        let placeholder: BlockOp;
        try {
          placeholder = place();
        } catch {
          // Inside a block that holds no image (a card's row, say): after it at the top level.
          anchor = top[top.length - 1]?.id;
          try {
            placeholder = place();
          } catch {
            adding.current--;
            notice(blockWords.blockFiles.noPlace);
            continue;
          }
        }
        const after = anchor;
        anchor = id;
        const tile = ++batchKey.current;
        const draw = (upload?: BlockUpload) => {
          setUploads((now) => {
            const next = new Map(now);
            if (upload) next.set(id, upload);
            else next.delete(id);
            return next;
          });
          setPending((now) =>
            upload
              ? now.some((batch) => batch.key === tile)
                ? now
                : [...now, { key: tile, ops: [placeholder] }]
              : now.filter((batch) => batch.key !== tile),
          );
        };
        const failed = (
          phase: 'upload' | 'publication',
          error: unknown,
          started: number,
          retry: () => void,
        ) => {
          draw({
            state: 'failed',
            diagnostic: {
              phase,
              code: blockUploadCode(error),
              elapsedMs: Math.round(performance.now() - started),
            },
            retry,
          });
        };
        const commit = (stored: StoredAttachment) => {
          const started = performance.now();
          anchor = after;
          const ops = [place(stored)];
          anchor = id;
          history.current.record(treeRef.current, ops, undefined, added([stored]));
          // The tile gives way to the batch in one render: the page draws the block either way.
          draw();
          void out(undefined, ops, [stored], (error) =>
            failed('publication', error, started, () => commit(stored)),
          ).finally(release);
        };
        let counted = true;
        function release() {
          if (!counted) return;
          counted = false;
          adding.current--;
        }
        const upload = async () => {
          const started = performance.now();
          draw({ state: 'loading' });
          let stored: StoredAttachment;
          try {
            stored = await files.upload(read.input);
          } catch (error) {
            release();
            if (error instanceof BlockFileRefused) notice(error.message);
            failed('upload', error, started, () => void upload());
            return;
          }
          commit(stored);
        };
        if (!settled) {
          draw({ state: 'loading' });
          await inflight.current;
          settled = true;
        }
        await upload();
      }
    },
    [files, flush, guest, notice, out, selection?.focus],
  );

  /** The Files panel's part (#9447). It resolves once the page has the change, and rejects with the
   * refusal, which the panel tells. Each call is one step of this tab's history. */
  const change = useCallback(
    async (
      ops: BlockOp[],
      stored: readonly StoredAttachment[] | undefined,
      listing: { change: attachment.DocumentChange; inverse: attachment.DocumentChange },
    ) => {
      const before = treeRef.current;
      let refused: unknown;
      const tell = (error: unknown) => {
        refused = error;
      };
      if (!(await out(undefined, ops, stored, tell, false, stored ? undefined : listing.change)))
        throw refused ?? new SaveBehind();
      history.current.record(before, ops, undefined, listing);
    },
    [out],
  );
  const pageFiles = useMemo<PageFiles>(
    () => ({
      async add(stored) {
        clearTimeout(timer.current);
        flush();
        let after = treeRef.current.children().at(-1)?.id ?? null;
        const ops = stored.map((file): BlockOp => {
          const id = crypto.randomUUID();
          const op: BlockOp = {
            op: 'insert',
            id,
            parent: PAGE_PARENT,
            after,
            ...storedBlock(file),
          };
          after = id;
          return op;
        });
        await change(ops, stored, added(stored));
        return ops[0]!.id;
      },
      async remove(file) {
        const id = file.attachmentId;
        const shown = treeRef.current.flat().filter((block) => showsFile(block, id));
        if (shown.some((block) => showsFile(block, id) === 'among')) throw new FileInUse();
        const ops = deleteBlocks(
          treeRef.current,
          shown.map((block) => block.id),
        );
        await change(ops, undefined, { change: { remove: [id] }, inverse: { set: [file] } });
      },
    }),
    [change, flush],
  );

  // Keys and pointer actions use exactly the rows the menu displays.
  const mentionRows = useRef<readonly MentionEntry[]>([]);
  /** The @ menu's choice (#6203): the @ and what followed it become the chip text and a space, and
   * the chip text takes the `agent` or `block` mark, in one batch with the typing. */
  const pickMention = useCallback(
    (entryId: string) => {
      const current = sync.current;
      const at = mentionRef.current;
      if (!current || at?.id !== current.id) return;
      const entry = mentionRows.current.find((row) => row.id === entryId);
      if (!entry) return;
      // Another page opens in the menu, or the menu goes back to the list (#6208).
      if (entry.mark === 'page' || entry.mark === 'retry') {
        const page = pageList.current.find((item) => item.id === entry.value);
        const opened =
          otherRef.current && 'open' in otherRef.current ? otherRef.current.open : page;
        if (opened) openPage(entry.mark === 'page' && page ? page : opened);
        return;
      }
      if (entry.mark === 'back') {
        closePage();
        return;
      }
      setMentionAt(undefined);
      const chars = [...current.text];
      const end = Math.min(chars.length, at.from + (at.topic ? 3 : 1) + [...at.query].length);
      const label = [...entry.label];
      const next = [...chars.slice(0, at.from), ...label, ' ', ...chars.slice(end)].join('');
      current.put(next);
      const to = at.from + label.length;
      open(current, to + 1);
      void format(current, { from: at.from, to }, entry.mark as 'agent' | 'block', entry.value);
    },
    [open, format, openPage, closePage],
  );

  /** A key in the focused block; true when the block took it. */
  const key = useCallback(
    (id: string, event: KeyboardEvent, text: string, at: number, range: TextRange): boolean => {
      const current = sync.current;
      const block = treeRef.current.get(id);
      // ⌘Z and ⌘⇧Z (or ⌘Y) while typing use this tab's one history, in time order (#6742): the
      // typing goes out as a step first, after any batch still on its way, so ⌘Z takes back the
      // latest typing, and ⌘⇧Z makes it again.
      const step = historyKey(event);
      if (current?.id === id && step) {
        current.typed(text);
        replayTyped(current, step);
        return true;
      }
      const formatKey = formatKeyOf(event);
      if (current?.id === id && block && formatKey && richType(block.type)) {
        current.typed(text);
        if (range.from < range.to) void format(current, range, formatKey);
        return true;
      }
      const collapsed = range.from === range.to;
      if (current?.id !== id) return false;
      if (lineRef.current?.id === id && !text) {
        const before = event.key === 'Backspace' && joinTarget(treeRef.current, id);
        if (event.key === 'Enter') storeLine('', 0);
        else if (before) {
          focus(before.id);
          return true;
        } else if (event.key === 'Backspace' || event.key === 'Escape') {
          const ids = treeRef.current.flat().map((one) => one.id);
          const next = neighbour(ids, ids.indexOf(id), ids.indexOf(id), () => true, true);
          if (next) selectInstead(selectBlock(drawnAs(treeRef.current, next)));
          return true;
        }
      }
      if (allKey(event) && range.from === 0 && range.to === [...text].length) {
        current.typed(text);
        selectAll(event.currentTarget);
        return true;
      }
      if (event.altKey || event.metaKey || event.ctrlKey) {
        if (!(event.key in ARROWS)) return false;
        current.typed(text);
        return walk(event, text, at, range);
      }
      if (event.key === 'Tab' && block && (block.type === 'list' || block.type === 'todo')) {
        current.typed(text);
        void indent(current, event.shiftKey ? -1 : 1);
        // Tab never leaves an indentable block, even at an edge.
        return true;
      }
      if (!block || !TEXT_TYPES.has(block.type)) return false;
      current.typed(text);
      const mention = mentionRef.current?.id === id ? mentionRef.current : undefined;
      if (mention) {
        const rows = mentionRows.current;
        const ids = rows.map((entry) => entry.id);
        const active = activeMention(rows, mention.active);
        if (['ArrowUp', 'ArrowDown', 'Home', 'End'].includes(event.key) && ids.length) {
          setMentionAt({ ...mention, active: nextBlockMenuItem(ids, active, event.key) });
          return true;
        }
        const opened = !mention.topic && otherRef.current && 'open' in otherRef.current;
        // → opens the active page; ←, or Backspace with nothing after the @, goes back (#6208).
        if (event.key === 'ArrowRight' && active?.startsWith('page:')) {
          pickMention(active);
          return true;
        }
        if (
          opened &&
          (event.key === 'ArrowLeft' || (event.key === 'Backspace' && mention.query === ''))
        ) {
          closePage();
          return true;
        }
        if (event.key === 'Escape') {
          // Closes and keeps what was typed.
          setMentionAt(undefined);
          return true;
        }
        if ((event.key === 'Enter' || event.key === 'Tab') && ids.length && !event.shiftKey) {
          if (active) pickMention(active);
          return true;
        }
      }
      const menu = menuRef.current?.id === id ? menuRef.current : undefined;
      if (menu) {
        const ids = filterInsert(insertRef.current, text).map((entry) => entry.id);
        if (['ArrowUp', 'ArrowDown', 'Home', 'End'].includes(event.key) && ids.length) {
          setMenuAt({ ...menu, active: nextBlockMenuItem(ids, menu.active, event.key) });
          return true;
        }
        if (event.key === 'Escape') {
          // Closes and keeps what was typed.
          setMenuAt(undefined);
          return true;
        }
        if (event.key === 'Enter' && ids.length) {
          void pick(menu.active && ids.includes(menu.active) ? menu.active : ids[0]!);
          return true;
        }
      } else if (event.key === 'Escape') {
        // Typing turns into selecting this block; the typing goes out as it would on blur.
        leave();
        sync.current = undefined;
        setEditing(undefined);
        setSelection(selectBlock(id));
        return true;
      } else if (
        event.key === '/' &&
        isBlockType(block.type) &&
        opensInsert(event.key, { type: block.type, text })
      )
        // The slash is typed as usual; what follows it filters the menu.
        setMenuAt({ id, query: '/' });
      if (event.key in ARROWS) return walk(event, text, at, range);
      if (
        (event.key === ' ' || event.key === '`') &&
        collapsed &&
        block.type === 'paragraph' &&
        !menu &&
        !mention
      ) {
        const chars = [...text];
        const marker = chars.slice(0, at).join('') + event.key;
        const rest = chars.slice(at).join('');
        const entry = BLOCK_START.get(marker);
        if (entry && (entry !== 'divider' || !rest)) {
          const literal = marker + rest;
          if (byteLength(literal) <= BLOCK_TEXT_BYTES) {
            current.typed(literal);
            showRef.current(current, { text: literal, caret: at + 1, from: text, dropped: false });
            void convertStart(current, marker, entry);
            return true;
          }
        }
      }
      if (
        event.key === ' ' &&
        collapsed &&
        richType(block.type) &&
        !menu &&
        !mention &&
        autolinkBefore(text, [], at)
      ) {
        const chars = [...text];
        const typed = [...chars.slice(0, at), ' ', ...chars.slice(at)].join('');
        if (byteLength(typed) <= BLOCK_TEXT_BYTES) {
          current.typed(typed);
          showRef.current(current, { text: typed, caret: at + 1, from: text, dropped: false });
          void linkTyped(current, at);
          return true;
        }
      }
      if (
        collapsed &&
        MARKDOWN_CLOSERS.has(event.key) &&
        richType(block.type) &&
        !menu &&
        !mention
      ) {
        const chars = [...text];
        const typed = [...chars.slice(0, at), event.key, ...chars.slice(at)].join('');
        if (byteLength(typed) <= BLOCK_TEXT_BYTES && typedMarkdown(typed, [], at)) {
          current.typed(typed);
          showRef.current(current, { text: typed, caret: at + 1, from: text, dropped: false });
          void markdownTyped(current, at);
          return true;
        }
      }
      if (
        collapsed &&
        !event.shiftKey &&
        text === '' &&
        (block.type === 'list' || block.type === 'todo') &&
        indentOf(block) > 0 &&
        (event.key === 'Enter' || (event.key === 'Backspace' && at === 0))
      ) {
        void indent(current, -1);
        return true;
      }
      // A plain block (code, a diagram's source) takes the line feed; a rich one splits.
      if (event.key === 'Enter' && !event.shiftKey && richType(block.type) && collapsed) {
        if (leaveBelow(current)) return true;
        // The link goes out before the split, so the split carries it in the text it keeps.
        if (autolinkBefore(text, [], at)) void linkTyped(current, at);
        void split(current, at);
        return true;
      }
      if (event.key === 'Backspace' && at === 0 && collapsed && !event.shiftKey) {
        if (joinTarget(treeRef.current, id)) {
          void join(current);
          return true;
        }
        const end = topicBefore(treeRef.current, id);
        if (!end) return false;
        if (isArchived(end)) selectInstead(selectBlock(end.id));
        else focus(end.id);
        return true;
      }
      return false;
    },
    [
      selectAll,
      selectInstead,
      focus,
      storeLine,
      split,
      leaveBelow,
      join,
      pick,
      leave,
      replayTyped,
      format,
      indent,
      convertStart,
      linkTyped,
      markdownTyped,
      pickMention,
      closePage,
      walk,
    ],
  );

  /** Whether `ops` hold a write the serve refuses for a question (#7436). The page then says why
   * in a person's words and sends nothing: the serve's own sentence is written for the CLI, and a
   * batch drawn until it is refused would show the question changed for a moment. */
  const questionRefused = useCallback((ops: readonly BlockOp[]): boolean => {
    const refusal = questionRefusal(treeRef.current, ops);
    if (!refusal) return false;
    noticeRef.current(
      refusal === 'undescribed'
        ? blockWords.blockEdit.questionUndescribed
        : refusal === 'description-kept'
          ? blockWords.blockEdit.questionDescriptionKept
          : blockWords.blockEdit.questionTitleLong(QUESTION_TITLE_POINTS),
    );
    return true;
  }, []);

  /** Take this tab's latest gesture back (or make it again), as a new batch that merges with what
   * others wrote meanwhile. A restored block is selected again. */
  const replay = useCallback(
    (direction: 'undo' | 'redo', tree = treeRef.current) => {
      const listing = history.current.listing(direction);
      const recorded =
        direction === 'undo' ? history.current.undo(tree) : history.current.redo(tree);
      // Nothing of the step is left on the page: others replaced all of it.
      if (!recorded?.length) return;
      // Undo leaves inserted IDs as tombstones. Redo restores those same blocks.
      const ops = madeAgain(tree, recorded);
      // A step a question cannot take back (its first description) stays taken, so the next ⌘Z
      // goes on to the step before it.
      if (questionRefused(ops)) return;
      const tooBig = over?.(ops);
      if (tooBig) {
        if (direction === 'undo') history.current.redo(tree);
        else history.current.undo(tree);
        noticeRef.current(strings.blockEdit.tooLarge(tooBig));
        return;
      }
      for (const op of ops) {
        const cell = op.op === 'table' && op.action === 'set-cell';
        if (!cell && !(op.op === 'text' && 'set' in op)) continue;
        const was = cell
          ? (tree.get(op.row)?.cells?.[op.column] ?? '')
          : (tree.get(op.id)?.text ?? '');
        const merged = textMerge.merge(
          op.base ?? was,
          was,
          'set' in op ? op.set : op.text,
          op.overlap,
        ).text;
        if (byteLength(merged) > (cell ? BLOCK_CELL_BYTES : BLOCK_TEXT_BYTES)) {
          if (direction === 'undo') history.current.redo(tree);
          else history.current.undo(tree);
          noticeRef.current(cell ? blockWords.blockEdit.cellFull : blockWords.blockEdit.blockFull);
          return;
        }
      }
      clearTimeout(toastTimer.current);
      setToast(undefined);
      const [restore, remove] = ops;
      if (ops.length === 2 && restore?.op === 'restore' && remove?.op === 'delete') {
        const restored = tree.get(restore.id);
        const removed = tree.get(remove.id);
        if (
          restored?.type === 'paragraph' &&
          restored.text?.startsWith('--- ') &&
          removed?.type === 'divider'
        ) {
          open(edit(restored.id, restored.text), '--- '.length);
          setSelection(undefined);
        } else if (
          restored?.type === 'divider' &&
          removed?.type === 'paragraph' &&
          sync.current?.id === removed.id
        ) {
          sync.current = undefined;
          setEditing(undefined);
        }
      }
      const restored = ops.filter((op) => op.op === 'restore').map((op) => op.id);
      if (restored.length && sync.current?.id !== restored[0]) {
        dropLine();
        // The editor of a paragraph this step takes away goes with it.
        if (ops.some((op) => op.op === 'delete' && op.id === sync.current?.id)) {
          sync.current = undefined;
          setEditing(undefined);
        }
        setSelection({
          anchor: drawnAs(tree, restored[0]!),
          focus: drawnAs(tree, restored[restored.length - 1]!),
        });
      }
      // Blocks this step takes away (a paste, a copy, a new paragraph) hand the selection or the
      // caret to the one before them, so the keys stay on the page.
      const gone = new Set(ops.filter((op) => op.op === 'delete').map((op) => op.id));
      const typing = sync.current && gone.has(sync.current.id);
      if (!restored.length && (!sync.current || typing) && gone.size) {
        const order = tree.flat().map((block) => block.id);
        const first = order.findIndex((id) => gone.has(id));
        const near =
          order.slice(0, Math.max(first, 0)).at(-1) ??
          order.find((id) => ![...gone].some((one) => tree.within(id, one)));
        const place = near === undefined ? undefined : drawnAs(tree, near);
        const next = place === undefined ? undefined : selectBlock(place);
        const block = place === near && near !== undefined ? tree.get(near) : undefined;
        if (typing && block && TEXT_TYPES.has(block.type)) {
          // The person was typing, and goes on at the end of the text before.
          const before = texted.current.get(block.id);
          const next = before?.sending ? before : edit(block.id, block.text ?? '');
          drawRest(next);
          next.left = false;
          open(next, [...next.text].length);
          setSelection(undefined);
        } else {
          if (typing) {
            sync.current = undefined;
            setEditing(undefined);
          }
          setSelection((now) => (typing || (now && gone.has(now.focus)) ? next : now));
        }
      }
      // A text that is edited here, or has changes on their way, takes the step as its next change.
      const steps: { text: BlockTextSync; was: string; now: string }[] = [];
      const sent = ops.flatMap((op): BlockOp[] => {
        const cell = op.op === 'table' && op.action === 'set-cell';
        if (!cell && !(op.op === 'text' && 'set' in op)) return [op];
        const here = sync.current;
        const edited = cell
          ? here?.id === op.row && here.cell?.column === op.column
          : here?.id === op.id && !here.cell;
        const before = cell ? undefined : texted.current.get(op.id);
        const text = edited ? here : before?.sending ? before : undefined;
        if (!text) return [op];
        const was = text.text;
        const set = 'set' in op ? op.set : op.text;
        const now = textMerge.merge(op.base ?? was, was, set, op.overlap).text;
        text.put(now);
        steps.push({ text, was, now });
        const at = caretThrough(was, now, caret.current);
        if (edited) showRef.current(text, { text: now, caret: at, dropped: false, from: was });
        const own = text.flush();
        return own ? [own] : [];
      });
      void out(undefined, sent, undefined, true, false, listing).then((landed) => {
        if (landed) return;
        // The step's text for a block that is not here any more is nobody's unsent typing.
        for (const { id, cell } of sentTexts(sent))
          if (!pageRef.current.get(cell?.table ?? id)) void recovery?.forget(id, cell);
        // Refused: the step is not taken, and what was typed since stays.
        for (const { text, was, now } of steps) {
          const from = text.text;
          text.put(textMerge.merge(now, was, from, 'both').text);
          const at = caretThrough(from, text.text, caret.current);
          showRef.current(text, { text: text.text, caret: at, dropped: false, from });
        }
      });
    },
    [edit, out, over, open, questionRefused, drawRest, dropLine, recovery],
  );
  replayRef.current = replay;
  const undo = useCallback(() => replay('undo'), [replay]);

  /** A key can still ask a guest's page for what the serve refuses; the menus do not offer it. */
  const guestRefused = useCallback(
    (ops: readonly BlockOp[]): boolean => {
      const refused =
        guest &&
        ops.some(
          (op) =>
            op.op === 'topic' ||
            op.op === 'untopic' ||
            ('type' in op && GUEST_MAY[op.type] === 'move') ||
            (op.op === 'insert' && given(op.props)) ||
            (op.op === 'delete' && guestMay(treeRef.current, op.id) === 'move'),
        );
      if (refused) noticeRef.current(strings.guest.moveOnly);
      return refused;
    },
    [guest],
  );
  /** One gesture of this tab: recorded for ⌘Z, then sent. `false` when nothing was sent. */
  const gesture = useCallback(
    (ops: BlockOp[]): boolean => {
      if (!ops.length || questionRefused(ops) || guestRefused(ops)) return false;
      history.current.record(treeRef.current, ops);
      void out(undefined, ops);
      return true;
    },
    [out, questionRefused, guestRefused],
  );
  /** Earlier texts close: with a text, that one comes back as one gesture. */
  const closeEarlier = useCallback(
    (text?: RichText) => {
      setEarlierOf(undefined);
      const block = earlierOf === undefined ? undefined : treeRef.current.get(earlierOf);
      if (!block) return;
      setSelection(selectBlock(block.id));
      if (!text) return;
      const now = { text: block.text ?? '', marks: block.marks };
      const then = { text: text.s, marks: richType(block.type) ? text.marks : [] };
      const ops = replaceText(block.id, now, then);
      if (!ops.length) return;
      history.current.record(treeRef.current, ops, replaceText(block.id, then, now));
      void out(undefined, ops);
    },
    [earlierOf, out],
  );
  /** A deleted block comes back with what is under it: one gesture. Resolves `false` if not. */
  const restoreBlock = useCallback(
    (id: string) => {
      const ops: BlockOp[] = [{ op: 'restore', id }];
      return out(undefined, ops, undefined, () => {}).then((back) => {
        if (back) history.current.record(treeRef.current, ops);
        return back;
      });
    },
    [out],
  );
  /** A to-do's checkbox: one gesture, recorded for ⌘Z. */
  const check = useCallback(
    (id: string, checked: boolean) =>
      gesture(
        checked
          ? [{ op: 'props', id, set: { checked: true }, unset: [] }]
          : [{ op: 'props', id, set: {}, unset: ['checked'] }],
      ),
    [gesture],
  );

  /** One edit in the question editor: one gesture, recorded for ⌘Z. Resolves `false` when the
   * serve refused it, so the editor keeps what the person typed (#7436). */
  const questionEdit = useCallback(
    (id: string, edit: QuestionEdit): Promise<boolean> => {
      const block = treeRef.current.get(id);
      const ops = block ? editQuestion(block, edit) : [];
      if (!ops.length) return Promise.resolve(true);
      history.current.record(treeRef.current, ops);
      return out(undefined, ops);
    },
    [out],
  );

  /** Turn into question… closes (#7452): on Done the block becomes the question in one gesture;
   * without a question (Esc, focus left) nothing changes. The block stays selected either way. */
  const turnedIntoQuestion = useCallback(
    (id: string, draft?: QuestionDraft) => {
      setTurning(undefined);
      if (draft) gesture(turnIntoQuestion(treeRef.current, id, draft));
      setSelection(selectBlock(id));
    },
    [gesture],
  );

  /** The row menu: a new row above or below `row` (its first cell focused), or `row` removed. */
  const rowAction = useCallback(
    (table: string, row: string, action: TableRowAction) => {
      if (action !== 'remove') {
        const rows = treeRef.current.rows(table).map((r) => r.id);
        const index = rows.indexOf(row);
        if (index < 0) return;
        void addRowTo(table, action === 'below' ? row : index > 0 ? rows[index - 1]! : null);
        return;
      }
      // A cell open in the removed row closes with it; its typing is sent first.
      if (sync.current?.cell?.table === table && sync.current.id === row) {
        leave();
        sync.current = undefined;
        setEditing(undefined);
      }
      gesture([{ op: 'table', id: table, action: 'remove-row', row }]);
    },
    [addRowTo, gesture, leave],
  );
  /** The column menu: add, rename, move or remove a column, one gesture each. */
  const columnAction = useCallback(
    (table: string, edit: TableColumnEdit) => {
      const open = sync.current?.cell;
      if (edit.action === 'remove-column' && open?.table === table && open.column === edit.column) {
        leave();
        sync.current = undefined;
        setEditing(undefined);
      }
      gesture([{ op: 'table', id: table, ...edit }]);
    },
    [gesture, leave],
  );
  /** The line of a gesture just made, with its Undo for a moment. */
  const undoLine = useCallback((line: Omit<DeleteToast, 'id'>) => {
    clearTimeout(toastTimer.current);
    setToast((now) => ({ ...line, id: (now?.id ?? 0) + 1 }));
    deleteShown.current = true;
    toastTimer.current = setTimeout(() => setToast(undefined), TOAST_MS);
  }, []);
  /** Delete these blocks: they go at once, and the status line offers Undo. */
  const deleteIds = useCallback(
    (
      chosen: readonly string[],
      readingOrder?: readonly string[],
      cut?: { readonly kept?: string; readonly stay: readonly { readonly id: string }[] },
    ) => {
      const before = treeRef.current;
      const ops = deleteBlocks(before, chosen);
      if (!ops.length || guestRefused(ops)) return;
      // The block after the deleted ones (else the one before) takes the selection, so the keys
      // and ⌘Z stay on the page.
      const ids = readingOrder ?? before.flat().map((block) => block.id);
      const stays = (id: string) =>
        !ops.some((op) => op.op === 'delete' && before.within(id, op.id));
      const at = chosen.map((id) => ids.indexOf(id)).filter((index) => index >= 0);
      const last = Math.max(...at);
      const first = Math.min(...at);
      // What was cut pastes after the selected block, so back where it was: beside what the cut
      // left, which may be all that the page has now (#9423).
      const next = cut?.stay.at(-1)?.id ?? neighbour(ids, first, last, stays, !!cut);
      setSelection(next ? selectBlock(drawnAs(before, next)) : undefined);
      if (!gesture(ops)) return;
      undoLine({
        count: ops.filter(({ op }) => op === 'delete').length || 1,
        kept: cut?.kept,
      });
    },
    [gesture, guestRefused, undoLine],
  );

  const canCopyBlockLink = useCallback(
    (id: string) => !!copyBlockLink && pageTree.visible(id),
    [copyBlockLink, pageTree],
  );

  /** A block menu action, or its key, on `id`. */
  const act = useCallback(
    (action: BlockMenuAction, id: string) => {
      const tree = treeRef.current;
      // Turn into opens its list in the same menu, and the way back closes it (#6742).
      if (action === 'turn-into' || action === 'turn-back') {
        const list = action === 'turn-into' ? ('turn-into' as const) : undefined;
        setBlockMenu({
          id,
          ...(list && { list }),
          active: list ? blockMenuActions(tree.get(id), list)[1] : 'turn-into',
        });
        return;
      }
      setBlockMenu(undefined);
      if (action === 'edit-question') {
        setAuthoring(id);
        return;
      }
      if (action === 'comment') return;
      if (action === 'topic-archive') {
        // The title as it is drawn: a new one may still be on its way.
        archiveTopic?.(id, treeRef.current.get(id)?.text?.trim() ?? '');
        return;
      }
      if (action === 'topic-agent') {
        setAgentOf(id);
        return;
      }
      if (action === 'earlier-text') {
        setEarlierOf(id);
        return;
      }
      if (action === 'copy-link') {
        if (canCopyBlockLink(id)) copyBlockLink?.(id);
        return;
      }
      if (action === 'open-topic') {
        openTopic?.(id);
        return;
      }
      // A question needs its description and choices first: its editor opens in the block's place.
      if (action === 'turn-question') {
        setTurning(id);
        return;
      }
      if (action.startsWith('turn-')) {
        gesture(retypeBlock(tree, id, action.slice('turn-'.length) as TurnInto));
        setSelection(selectBlock(id));
        return;
      }
      if (action === 'delete') return deleteIds(allOf(tree, id));
      if (action === 'topic-on') {
        const marked = gesture(markTopic(tree, id));
        setSelection(selectBlock(id));
        if (marked) undoLine({ count: 0, done: strings.topic.marked, about: id });
        return;
      }
      if (action === 'topic-off') {
        gesture([
          tree.get(id)!.type === 'topic'
            ? { op: 'untopic', id }
            : { op: 'props', id, set: {}, unset: ['topic'] },
        ]);
        setSelection(selectBlock(id));
        return;
      }
      if (action.startsWith('progress-')) {
        const value = action.slice('progress-'.length);
        gesture([
          value === 'auto'
            ? { op: 'props', id, set: {}, unset: ['progress'] }
            : { op: 'props', id, set: { progress: value }, unset: [] },
        ]);
        setSelection(selectBlock(id));
        return;
      }
      if (action === 'move-up' || action === 'move-down') {
        gesture(nudgeBlocks(tree, [id], action === 'move-up' ? 'up' : 'down'));
        setSelection(selectBlock(id));
        return;
      }
      // Duplicate: a copy right after it, a card with copies of its blocks.
      const ops = duplicateBlock(tree, id, () => crypto.randomUUID());
      const copy = gesture(ops) && ops[0]?.op === 'insert' ? ops[0].id : undefined;
      if (copy) setSelection(selectBlock(copy));
    },
    [archiveTopic, canCopyBlockLink, copyBlockLink, deleteIds, gesture, openTopic, undoLine],
  );

  /** Another agent for the topic, or the page's Owner with none. */
  const chooseAgent = useCallback(
    (owner?: { id: string; name: string }) => {
      if (agentOf === undefined || !treeRef.current.visible(agentOf)) return;
      const { id, name } = owner ?? {};
      const change = owner
        ? { set: { owner: { id, name } }, unset: [] }
        : { set: {}, unset: ['owner'] };
      if (gesture([{ op: 'props', id: agentOf, ...change }]))
        undoLine({ count: 0, done: strings.topic.agentChanged, about: agentOf });
    },
    [agentOf, gesture, undoLine],
  );
  const closeAgent = useCallback(() => setAgentOf(undefined), []);

  /** A drop from the handle. A topic put into another one stays, and a line there leads to it. */
  const move = useCallback(
    (id: string, target: DropTarget) => {
      const ops = dropBlock(treeRef.current, id, target, () => crypto.randomUUID());
      const done = gesture(ops);
      const put = target.link ? ops[0]!.id : id;
      if (done || !target.link) setSelection(selectBlock(put));
      if (done && target.link)
        undoLine({ count: 0, done: strings.topic.linked, about: ops[0]!.id });
    },
    [gesture, undoLine],
  );

  /** Leave editing before the focused block starts taking selection and menu keys. */
  const selectForKeyboard = useCallback(
    (id: string) => {
      selectInstead(selectBlock(id));
    },
    [selectInstead],
  );
  /** A click on a block that has no text: the caret stands on it. */
  const selectStop = useCallback(
    (id: string, x: number) => selectInstead({ ...selectBlock(id), caretX: x }),
    [selectInstead],
  );
  /** Whole blocks from `anchor`, else from where the person types or what is selected, to `focus`
   * (#9057). False leaves the press to the browser: they are nowhere, or in that same text. */
  const selectRange = useCallback(
    (focus: string, anchor?: string): boolean => {
      const current = sync.current;
      const from = anchor ?? current?.cell?.table ?? current?.id ?? selection?.anchor;
      if (from === undefined || !treeRef.current.visible(from)) return false;
      if (anchor === undefined && current && from === focus) return false;
      selectInstead({ ...extendTo(selectBlock(from), focus), still: anchor !== undefined });
      return true;
    },
    [selection, selectInstead],
  );
  /** The selected blocks as they are drawn; none while the person types or a control has focus. */
  const chosen = useCallback(
    (event: { currentTarget: Element; target: EventTarget }) => {
      const own = event.target;
      if (!selection || sync.current || overPage(event)) return [];
      if (
        own instanceof Element &&
        !inWaiting(own) &&
        own.closest('input, textarea, select, [contenteditable="true"]')
      )
        return [];
      const ids = drawnBlocks(event.currentTarget, treeRef.current);
      return selectedIds(
        treeRef.current,
        selection,
        ids.map((block) => block.dataset.blockId!),
      );
    },
    [selection],
  );
  /** Copy, cut and paste while blocks are selected (#9057). True when the page did it. */
  const pageClipboard = useCallback(
    (event: ClipboardEvent): boolean => {
      const ids = chosen(event);
      const tree = treeRef.current;
      // An empty page has nothing to select, and still takes a paste.
      const bare =
        (event.target === event.currentTarget || inWaiting(event.target)) &&
        !sync.current &&
        !tree.children().length;
      if (!ids.length && !(bare && event.type === 'paste')) return false;
      if (event.type === 'paste') {
        const plain = event.clipboardData.getData('text/plain').replace(/\r\n?/g, '\n');
        const result = pasted('paragraph', event.clipboardData.getData('text/html'), plain);
        const blocks = result?.blocks ?? [{ type: 'paragraph' as const, text: plain, marks: [] }];
        if (!result && !plain) return false;
        if (cutHere(blocks)) return true;
        if (blocks.some(({ text }) => byteLength(text) > BLOCK_TEXT_BYTES)) {
          noticeRef.current(blockWords.blockEdit.pasteTooLong(BLOCK_TEXT_BYTES / 1024));
          return true;
        }
        const make = (blocks: readonly PastedBlock[]) => {
          // A paste goes in after one block, also after a topic.
          const at = selection && selection.anchor === selection.focus ? [selection.focus] : ids;
          const made = pasteOver(tree, at, inTopic ? blocks.map(flat) : blocks, () =>
            crypto.randomUUID(),
          );
          return { ...made, tooBig: over?.(made.ops) };
        };
        let made = make(pastable(blocks));
        let asText: string | undefined;
        const text = plainText(plain);
        if (made.tooBig?.store && text && byteLength(text) <= BLOCK_TEXT_BYTES) {
          // As in a block: a page outside the page store takes what fits as one block.
          const whole = make([{ type: 'paragraph', text, marks: [] }]);
          if (!whole.tooBig) {
            made = { ...whole, left: made.left };
            asText = blockWords.blockEdit.pasteAsText(blocks.length);
          }
        }
        const refused = pasteRefused(tree, asText ? 1 : blocks.length, 0, made.tooBig);
        if (refused) noticeRef.current(refused);
        else if (gesture(made.ops)) {
          // The next paste goes on after this one.
          setSelection(selectBlock(made.last));
          // The same blocks over themselves: the table among them, say, is only its text now.
          const same = plain === copiedBlocks(tree, ids).text;
          const kept = keptNotice(
            made.stay.length,
            same ? lostBlocks(tree, made.take) : [],
            !guest || made.stay.every(({ id }) => guestMay(tree, id) === 'edit'),
          );
          const left = made.left ? strings.blockDelete.left(made.left) : undefined;
          const said = [asText, kept, left].filter(Boolean).join(' ');
          if (said) noticeRef.current(said);
        }
        return true;
      }
      // Letters selected in a drawn text are the browser's own copy.
      if (event.type === 'copy' && getSelection()?.isCollapsed === false) return false;
      const cut = event.type === 'cut' ? cutBlocks(tree, ids) : undefined;
      if (cut && guestRefused(deleteBlocks(tree, ids))) return true;
      const kept = cut && keptNotice(cut.stay.length, lostBlocks(tree, cut.take));
      if (cut && !cut.take.length) {
        if (kept) noticeRef.current(kept);
        return true;
      }
      const copy = copiedBlocks(tree, cut?.take ?? ids, cut && (pageId ?? ''));
      event.clipboardData.setData('text/plain', copy.text);
      event.clipboardData.setData('text/html', copy.html);
      if (cut) {
        const order = drawnBlocks(event.currentTarget, tree).map((block) => block.dataset.blockId!);
        deleteIds(cut.take, order, { kept, stay: cut.stay });
      }
      return true;
    },
    [
      chosen,
      selection,
      gesture,
      deleteIds,
      guest,
      guestRefused,
      pastable,
      pasteRefused,
      over,
      inTopic,
      cutHere,
      pageId,
    ],
  );
  const openBlockMenu = useCallback(
    (id: string) => {
      if (lineRef.current?.id === id) storeLine('', 0);
      selectForKeyboard(id);
      setBlockMenu({ id, active: BLOCK_MENU_ACTIONS[0] });
    },
    [selectForKeyboard, storeLine],
  );

  /** Insert a paragraph and move the one editor to it while the batch settles. */
  const insertParagraph = useCallback(
    (text: string, after?: string) => {
      if (after === undefined) setFailedFirstText(undefined);
      const newId = crypto.randomUUID();
      const ops = [insertBlock(treeRef.current, { id: newId, type: 'paragraph', after, text })];
      leave();
      setSelection(undefined);
      setBlockMenu(undefined);
      arriving.current = newId;
      const next = edit(newId, text);
      open(next, [...text].length);
      setMenuAt(text.startsWith('/') ? { id: newId, query: text } : undefined);
      history.current.record(treeRef.current, ops);
      // The first block of an empty page keeps its own alert and Retry (#6187); `out` reports any
      // other refusal in the status line.
      const sent = out(undefined, ops, undefined, after !== undefined);
      void sent.then((ok) => {
        if (ok) return;
        if (after === undefined)
          setFailedFirstText(sync.current?.id === newId ? sync.current.text : text);
        if (arriving.current === newId) arriving.current = undefined;
      });
      return sent;
    },
    [edit, open, out, leave],
  );
  /** Typing over several selected blocks puts one new paragraph in their place (#9057). `id` is the
   * editor that waited for it, which goes on as the paragraph's own (#9186). */
  const typeOver = useCallback(
    (id: string, text: string, ids: readonly string[]) => {
      const before = treeRef.current;
      setStandIn(crypto.randomUUID());
      const made = insertOver(before, ids, id, text);
      const ops = [made, ...deleteBlocks(before, ids)];
      if (guestRefused(ops)) return;
      setSelection(undefined);
      setBlockMenu(undefined);
      arriving.current = id;
      open(edit(id, text), [...text].length);
      history.current.replaced(before, ops, {
        id,
        type: 'paragraph',
        parent: made.op === 'insert' ? made.parent : PAGE_PARENT,
        pos: '',
        props: {},
        text,
        deleted: false,
      });
      // The letter came from a key, so the next one goes on with the same run.
      freshRun.current = false;
      lastKeyAt.current = Date.now();
      void out(undefined, ops).then((sent) => {
        if (!sent && arriving.current === id) arriving.current = undefined;
      });
    },
    [edit, open, out, guestRefused],
  );
  const replaceChosen = useCallback(
    (id: string, text: string, page: Element | null | undefined) => {
      if (!page || !selection) return;
      const drawn = drawnBlocks(page, treeRef.current).map((block) => block.dataset.blockId!);
      typeOver(id, text, selectedIds(treeRef.current, selection, drawn));
    },
    [selection, typeOver],
  );
  /** The editor that waits took text. Letters that are being composed replace nothing yet. */
  const typedOver = useCallback(
    (id: string, text: string, at: number) => {
      if (sync.current?.id === id) typed(id, text, at);
      else if (text && !composingOver.current)
        replaceChosen(id, text, document.querySelector('[data-slot="block-doc"]'));
    },
    [typed, replaceChosen],
  );
  /** A composition over the selected blocks: they are only out of sight until it ends with a text,
   * and there again when the person gives it up. */
  const composeOver = useCallback(
    (id: string, text?: string) => {
      composingOver.current = text === undefined;
      setComposedOver(text === undefined);
      if (text) typedOver(id, text, [...text].length);
      // The editor may still hold letters that were given up: another one waits.
      else if (text === '') setStandIn(crypto.randomUUID());
    },
    [typedOver],
  );
  /** Add opens the picker without creating a block until a type is chosen. */
  const insertAfter = useCallback(
    (id?: string) => {
      leave();
      sync.current = undefined;
      setEditing(undefined);
      setMenuAt(undefined);
      setBlockMenu(undefined);
      setInsertAt({ after: id });
    },
    [leave],
  );

  /** A key on the page outside a block's editor; true when taken. */
  const pageKey = useCallback(
    (event: KeyboardEvent): boolean => {
      if (!blockMenu && overPage(event)) return false;
      // Form fields own their keys before any page command can act on the selected block.
      // The block text editor retains its own block-aware key handling.
      const target = event.target;
      if (
        target instanceof Element &&
        (target.closest('input, textarea, select, summary') ||
          (target instanceof HTMLElement &&
            target.isContentEditable &&
            !target.closest('.tmt-block-editor-text')))
      )
        return false;
      const menuOn = blockMenu;
      if (menuOn) {
        if (['ArrowUp', 'ArrowDown', 'Home', 'End'].includes(event.key)) {
          setBlockMenu({
            ...menuOn,
            active: nextBlockMenuItem(
              blockMenuActions(
                treeRef.current.get(menuOn.id),
                menuOn.list,
                canComment?.current,
                canCopyBlockLink(menuOn.id),
                hasEarlier,
                guest ? guestMay(treeRef.current, menuOn.id) : undefined,
                mayBeTopic(treeRef.current, menuOn.id, inTopic),
                !!openTopic,
                !!archiveTopic,
                !!agentSource,
              ),
              menuOn.active,
              event.key,
            ),
          });
          return true;
        }
        if (event.key === 'Enter' && menuOn.active) {
          act(menuOn.active as BlockMenuAction, menuOn.id);
          return true;
        }
        if (event.key === 'Escape') {
          setBlockMenu(undefined);
          return true;
        }
      }
      const command = event.altKey || event.ctrlKey || event.metaKey;
      // After Escape the focus rests on a block that is not selected: ↑, ↓ and Enter go on from it.
      const rests =
        !command &&
        target instanceof HTMLElement &&
        ['ArrowUp', 'ArrowDown', 'Enter'].includes(event.key)
          ? target.dataset.blockId
          : undefined;
      const at = selection ?? (rests === undefined ? undefined : selectBlock(rests));
      const selecting = Boolean(at) && !sync.current;
      const step = historyKey(event);
      if (step) {
        replay(step);
        return true;
      }
      const action = blockKeyAction(event, selecting);
      if (!at || !selecting) return false;
      const tree = treeRef.current;
      const ids = drawnBlocks(event.currentTarget, tree).map((block) => block.dataset.blockId!);
      const direction = ARROWS[event.key];
      if (
        direction &&
        at.caretX !== undefined &&
        !event.shiftKey &&
        !event.metaKey &&
        !(MAC ? event.ctrlKey : event.altKey) &&
        target instanceof HTMLElement &&
        target.dataset.blockId === at.focus
      ) {
        const from = { id: at.focus };
        const next = nextStop(stops(event.currentTarget, tree), from, direction, at.caretX);
        if (next) enter(next, direction, at.caretX);
        return true;
      }
      const control =
        target instanceof Element &&
        target.closest('button, a[href], [role="menuitem"], [role="option"]');
      if (allKey(event)) {
        selectAll(event.currentTarget);
        return true;
      }
      // One typed character; Space keeps scrolling the page.
      if (!command && !control && [...event.key].length === 1 && event.key !== ' ') {
        // The key itself goes to the editor that waits, as any typing does: an input method needs it
        // there. Under a finger the editor waits only from this key on.
        if (at.anchor !== at.focus && selectedIds(tree, at, ids).length > 1 && !inWaiting(target)) {
          flushSync(() => setCalled(selection));
          focusWaiting(event.currentTarget);
        }
        return false;
      }
      if (
        event.key === 'Tab' &&
        !command &&
        target instanceof HTMLElement &&
        (target.dataset.blockId === at.focus || inWaiting(target))
      ) {
        const items = selectedIds(tree, at, ids).filter((id) => {
          const type = tree.get(id)?.type;
          return type === 'list' || type === 'todo';
        });
        if (items.length) {
          const step = event.shiftKey ? -1 : 1;
          gesture(items.flatMap((id) => indentBlock(tree, id, step)));
          return true;
        }
      }
      switch (action) {
        case 'menu':
          openBlockMenu(at.focus);
          return true;
        case 'delete':
          deleteIds(selectedIds(tree, at, ids), ids);
          return true;
        case 'escape':
          // Several blocks give way to the one the keys are at.
          setSelection(at.anchor === at.focus ? undefined : selectBlock(at.focus));
          return true;
        case 'move-up':
        case 'move-down':
          gesture(
            nudgeBlocks(tree, selectedIds(tree, at, ids), action === 'move-up' ? 'up' : 'down'),
          );
          return true;
        case 'duplicate':
          act('duplicate', at.focus);
          return true;
        case 'extend-previous':
        case 'extend-next':
          setSelection(
            extendSelection(tree, at, action === 'extend-previous' ? 'up' : 'down', ids),
          );
          return true;
        case 'previous':
        case 'next': {
          const to = ids.indexOf(at.focus) + (action === 'previous' ? -1 : 1);
          const next = ids[Math.max(0, Math.min(ids.length - 1, to))];
          if (next) setSelection(selectBlock(next));
          return true;
        }
      }
      if (event.key === 'Enter' && at.anchor === at.focus) {
        // The question card owns Enter, including when an answer control already has focus.
        if (treeRef.current.get(at.focus)?.type === 'question') return false;
        // Events from the block's controls (including its menus and viewer) reach this handler
        // before their native activation. Enter on the block surface still enters its editor.
        if (
          target instanceof Element &&
          target.closest(
            'button, a[href], summary, [role="button"], [role="link"], [role="menuitem"], [role="menuitemcheckbox"], [role="menuitemradio"], [role="checkbox"], [role="radio"], [role="switch"], [role="combobox"], [role="listbox"], [role="option"], [role="slider"], [role="spinbutton"], [role="tab"], [role="textbox"], [role="treeitem"]',
          )
        )
          return false;
        // A table is entered at its first cell, or by adding its first row.
        const table = treeRef.current.get(at.focus);
        const first = table?.type === 'table' && tableColumns(table.props)[0];
        const row = first && treeRef.current.rows(table.id)[0];
        if (!first) focus(at.focus);
        else if (row) focusCell(table.id, row.id, first.id);
        else void addRowTo(table.id);
        return true;
      }
      return false;
    },
    [
      inTopic,
      openTopic,
      archiveTopic,
      agentSource,
      blockMenu,
      selection,
      replay,
      deleteIds,
      focus,
      focusCell,
      addRowTo,
      act,
      openBlockMenu,
      canComment,
      canCopyBlockLink,
      hasEarlier,
      gesture,
      guest,
      enter,
      selectAll,
    ],
  );
  const selected = useMemo(() => selectedIds(tree, selection), [tree, selection]);
  const waits =
    selected.length > 1 &&
    selection?.anchor !== selection?.focus &&
    !editing &&
    !blockMenu &&
    (called === selection || !coarsePointer());
  // A click elsewhere takes the editor away in the middle of a composition, whose end is not heard.
  useLayoutEffect(() => {
    if (waits) return;
    composingOver.current = false;
    setComposedOver(false);
  }, [waits]);
  const waiting = useMemo<WaitingEditor | undefined>(
    () =>
      waits
        ? {
            id: standIn,
            after: selected[0]!,
            count: selected.length,
            composing: composedOver,
            onTyped: typedOver,
            onCompose: composeOver,
          }
        : undefined,
    [waits, standIn, selected, composedOver, typedOver, composeOver],
  );
  useEffect(() => () => clearTimeout(toastTimer.current), []);

  const menu = useMemo((): InsertMenu | undefined => {
    if (insertAt) {
      const entries = filterInsert(insertEntries, '');
      return {
        id: insertAt.after ?? 'empty',
        direct: true,
        entries,
        active: insertAt.active ?? entries[0]?.id,
      };
    }
    if (!menuAt || editing?.id !== menuAt.id) return undefined;
    const entries = filterInsert(insertEntries, menuAt.query);
    const active =
      menuAt.active && entries.some((entry) => entry.id === menuAt.active)
        ? menuAt.active
        : entries[0]?.id;
    return { id: menuAt.id, entries, ...(active && { active }) };
  }, [insertAt, menuAt, editing?.id, insertEntries]);
  const closeMenu = useCallback(() => {
    setInsertAt(undefined);
    setMenuAt(undefined);
  }, []);
  const mention = useMemo((): MentionMenu | undefined => {
    if (!mentionAt || editing?.id !== mentionAt.id) return undefined;
    const entries = mentionAt.topic
      ? topicMentionEntries(tree, mentionAt.query)
      : mentionEntries(tree, agents, mentionAt.query, mentionAt.id, other, mentionAt.initialAgents);
    const active = activeMention(entries, mentionAt.active);
    const reading = !mentionAt.topic && other && 'open' in other && other.state === 'loading';
    const pendingQuery =
      mentionAt.initialAgents && !mentionAt.topic && !(other && 'open' in other)
        ? mentionAt.query
        : undefined;
    return {
      id: mentionAt.id,
      entries,
      pendingQuery,
      ...(active && { active }),
      ...(reading && { reading }),
    };
  }, [mentionAt, editing?.id, tree, agents, other]);
  mentionRows.current = mention?.entries ?? [];
  const hoverMention = useCallback((entry: string) => {
    setMentionAt((at) => (at ? { ...at, active: entry } : at));
  }, []);
  const hover = useCallback((entry: string) => {
    setInsertAt((at) => (at ? { ...at, active: entry } : at));
    setMenuAt((at) => (at ? { ...at, active: entry } : at));
  }, []);

  useEffect(() => () => clearTimeout(timer.current), []);
  return {
    tree: drawTree,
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
    textFits: (value: string) => {
      const current = sync.current;
      if (!current || !fits) return true;
      const op = current.operation(value);
      if (op.op !== 'text' || !('set' in op)) return fits([op]);
      const from = [textedBlock(op.id), pageRef.current.get(op.id)].find(
        (block) => block?.text === op.base,
      );
      return fits([op, ...typedMarks(op.id, op.base, value, from?.marks)]);
    },
    onFull: (cell = false) =>
      notice(cell ? blockWords.blockEdit.cellFull : blockWords.blockEdit.blockFull),
    check,
    authoring,
    author: setAuthoring,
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
    selection,
    select: setSelection,
    /** The text the person types in; none while blocks are selected or nothing is. */
    typingIn: () => {
      const current = sync.current;
      return current && { id: current.id, cell: current.cell };
    },
    selected,
    waiting,
    selectionFocus: selection?.focus,
    selectionStill: selection?.still,
    selectForKeyboard,
    selectStop,
    selectRange,
    pageClipboard,
    endSelection,
    selectionRequest: selection,
    pageKey,
    blockMenu,
    canCopyBlockLink,
    act,
    move,
    openBlockMenu,
    insertAfter,
    insertFirst: insertParagraph,
    openFirstPicker: () => insertAfter(),
    failedFirstText,
    closeBlockMenu: () => setBlockMenu(undefined),
    hoverBlockMenu: (action: string) =>
      setBlockMenu((now) => (now ? { ...now, active: action } : now)),
    toast:
      shownRefusal(refusals[0], retryRefused) ??
      toast ??
      // The page stopped taking edits with typing of this tab not landed: it leaves the drawn page,
      // so the line a held batch's refusal shows says where it is, wherever the person has
      // scrolled (#6820).
      (blocked && (pending.length > 0 || !!sync.current?.pending)
        ? { count: 0, notice: blockWords.blockEdit.kept, id: 0 }
        : undefined) ??
      (slow > 0 ? { count: 0, notice: blockWords.blockEdit.saving, id: 0 } : undefined),
    undo,
    attach,
    pageFiles,
    refuseFiles,
    uploads,
    choosing,
    mention,
    pickMention,
    hoverMention,
  };
}
