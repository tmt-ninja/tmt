/**
 * The structured page's block shape as the browser editor sees it (#6005), from the accepted spec
 * (Colab 838644c2, 區塊資料和操作), named as #6004's plan names them (issue comment 6705971958: the
 * block data model and the agent `tmt colab block` ops). Every other editor module takes the names
 * from this one module, so a rename is one edit.
 */

import { BLOCK_TYPES, holds, MARKS, ROOT, ROW, type BlockType, type Mark } from './blocks.js';

// The block types, the row type and the page parent are the fold's own (`blocks.ts`, #6004), so
// the editor and the validator never hold two lists.
export { BLOCK_TYPES, type BlockType };
/** A table row: an entry with the table as its parent, drawn by its table and never as a block. */
export const ROW_TYPE: typeof ROW = ROW;
/** What an entry in the page's `blocks` map is: a block, or a table's row. */
export type EntryType = BlockType | typeof ROW_TYPE;
/** Whether an entry is a block, not a table's row. */
export const isBlockType = (type: EntryType): type is BlockType => type !== ROW_TYPE;

/** Types whose blocks hold other blocks (a card or section, a topic). */
export const CONTAINER_TYPES: ReadonlySet<EntryType> = new Set<EntryType>(['card', 'topic']);
/** Whether a block of `parent`'s type may hold one of `child`'s: a card holds blocks, never another
 * card; a topic holds cards too, never another topic (#9479). */
export const canHold = (parent: EntryType, child: EntryType) => holds(parent, child);
/** Whether a block may go into `holder` now: an archived topic is drawn as a line and takes none. */
export const canTake = (
  holder: { type: EntryType; props: Record<string, unknown> },
  child: EntryType,
) => canHold(holder.type, child) && !isArchived(holder);
export const isArchived = (block: { type: string; props: Record<string, unknown> }) =>
  block.type === 'topic' && block.props.archived !== undefined;
/** Types with a text body (`text`, a Y.Text in the page document). */
export const TEXT_TYPES: ReadonlySet<EntryType> = new Set<EntryType>([
  'heading',
  'quote',
  'paragraph',
  'list',
  'todo',
  'callout',
  'code',
  'diagram',
  'topic',
]);

/** The block type each insert-menu entry makes, by the design system's catalog ID (browser-ui
 * `insertGroups`). The serve registers a question when its block is inserted. */
export const INSERT_TYPES: Readonly<Record<string, BlockType>> = {
  text: 'paragraph',
  heading: 'heading',
  'heading-3': 'heading',
  quote: 'quote',
  divider: 'divider',
  callout: 'callout',
  toggle: 'card',
  table: 'table',
  diagram: 'diagram',
  chart: 'chart',
  'bulleted-list': 'list',
  'numbered-list': 'list',
  todo: 'todo',
  question: 'question',
  code: 'code',
  // An image block, or a file card, of files the person picks (#6202).
  file: 'image',
};

/** The page itself as a parent: a block at the top level. */
export const PAGE_PARENT = ROOT;
/** `root`, or the card or topic that holds the block. */
export type Parent = string;

/** One block as the fold gives it: the editor reads only these fields. */
export interface BlockRecord {
  readonly id: string;
  readonly type: EntryType;
  /** The block that holds it, or the page (a row: its table). */
  readonly parent: Parent;
  /** Its fractional order among its siblings (`block-pos.ts`); ties order by `id`. */
  readonly pos: string;
  /** The type's settings; the serve checks them against the type's schema. */
  readonly props: Readonly<Record<string, unknown>>;
  /** The plain text of a text block. */
  readonly text?: string;
  /** The text's inline marks, on scalar offsets, as the fold projects them. */
  readonly marks?: readonly Mark[];
  /** Deleted is only a mark: history and comments stay, and `restore` brings it back. */
  readonly deleted: boolean;
  /** A table row's cells by column ID, as plain text. */
  readonly cells?: Readonly<Record<string, string>>;
  /** A cell's inline marks by column ID, when it has any (#7202). */
  readonly cellMarks?: Readonly<Record<string, readonly Mark[]>>;
}

/** A table column: a stable ID and its header. */
export interface TableColumn {
  readonly id: string;
  readonly name: string;
  /** `narrow` keeps the column as narrow as its content; absent is `auto`. */
  readonly width?: 'auto' | 'narrow';
  /** The column folds away on a narrow container (a phone). */
  readonly hideNarrow?: boolean;
}

/** A table's columns from its props (`columns: [{id, name, width?, hideNarrow?}]`, #6004's table
 * schema). A field that is not one of the schema's values is left out. */
export function tableColumns(props: Readonly<Record<string, unknown>>): TableColumn[] {
  const columns = props.columns;
  if (!Array.isArray(columns)) return [];
  return columns.flatMap((column: unknown) => {
    const value = column as {
      id?: unknown;
      name?: unknown;
      width?: unknown;
      hideNarrow?: unknown;
    } | null;
    if (!value || typeof value.id !== 'string' || typeof value.name !== 'string') return [];
    return [
      {
        id: value.id,
        name: value.name,
        ...(value.width === 'auto' || value.width === 'narrow' ? { width: value.width } : {}),
        ...(typeof value.hideNarrow === 'boolean' ? { hideNarrow: value.hideNarrow } : {}),
      },
    ];
  });
}

/** The marks a block's text may carry: the fold's own list (`blocks.ts`). */
export type TextMark = (typeof MARKS)[number];

/** A table's row and column actions, as the serve takes them (`blocks/ops.rs`, colab-v1 `table`).
 * Rows and columns keep stable IDs; `after` left out means last, `null` first. A cell is plain text:
 * `set-cell` merges from `base` (the cell's current text when left out) as a text op does. */
export type TableAction =
  | {
      readonly action: 'add-row';
      readonly row: string;
      readonly after?: string | null;
      readonly cells?: Readonly<Record<string, string>>;
    }
  | { readonly action: 'remove-row'; readonly row: string }
  | {
      readonly action: 'set-cell';
      readonly row: string;
      readonly column: string;
      readonly text: string;
      readonly base?: string;
      readonly overlap?: 'both' | 'remote';
      /** The serve links the bare URLs the cell's new text writes (#7202). */
      readonly autolink?: boolean;
      /** The serve turns the inline Markdown the cell's new text writes into marks (#7218). */
      readonly markdown?: boolean;
    }
  | {
      readonly action: 'add-column';
      readonly column: TableColumn;
      readonly after?: string | null;
    }
  | { readonly action: 'rename-column'; readonly column: string; readonly name: string }
  | { readonly action: 'move-column'; readonly column: string; readonly after?: string | null }
  | { readonly action: 'remove-column'; readonly column: string };

/** The serve's column ID rule (`schema.rs` `column_id`): 1–32 ASCII letters, digits, `_` or `-`. */
export const isColumnId = (id: string) => /^[A-Za-z0-9_-]{1,32}$/.test(id);

/** A new column's ID: a UUID's 32 hex digits, inside the serve's rule. */
export const newColumnId = () => crypto.randomUUID().replaceAll('-', '');

/** A column edit, as the table's column menu sends it. */
export type TableColumnEdit = Extract<
  TableAction,
  { action: 'add-column' | 'rename-column' | 'move-column' | 'remove-column' }
>;

/** The table's row menu: a new row above or below, or this row removed. */
export type TableRowAction = 'above' | 'below' | 'remove';

/** One block operation, as the browser sends it in a `blocks.batch` and as `tmt colab block batch`
 * takes it. The caller makes new IDs; the serve computes `pos` from `after` (`null` is first in
 * `parent`). */
export type BlockOp =
  | {
      readonly op: 'insert';
      readonly id: string;
      readonly type: BlockType;
      readonly parent: Parent;
      readonly after: string | null;
      readonly props?: Readonly<Record<string, unknown>>;
      readonly text?: string;
    }
  /** Moves the block with everything under it; the last move wins. */
  | {
      readonly op: 'move';
      readonly id: string;
      readonly parent: Parent;
      readonly after: string | null;
    }
  | {
      readonly op: 'props';
      readonly id: string;
      readonly set: Readonly<Record<string, unknown>>;
      readonly unset: readonly string[];
    }
  /** The whole text, with the text it was edited from as the merge base (`textMerge.merge`).
   * `overlap: 'both'` keeps the page's text and then this text where they overlap; the default,
   * `remote`, keeps only the page's (#6004, lead decision 11-07). The browser always sends `both`, so
   * a person's keystrokes are never dropped. */
  | {
      readonly op: 'text';
      readonly id: string;
      readonly set: string;
      readonly base: string;
      readonly overlap?: 'both' | 'remote';
    }
  /** One exact passage replaced; refused when it is not there once. */
  | {
      readonly op: 'text';
      readonly id: string;
      readonly replace: { readonly find: string; readonly with: string };
    }
  /** A mark set on scalar offsets `from..to` (`value` false or null removes it). */
  | {
      readonly op: 'text';
      readonly id: string;
      readonly format: {
        readonly from: number;
        readonly to: number;
        readonly mark: TextMark;
        readonly value: unknown;
      };
    }
  | ({ readonly op: 'table'; readonly id: string } & TableAction)
  | { readonly op: 'delete'; readonly id: string }
  | { readonly op: 'restore'; readonly id: string }
  /** The block turns into another of the six retype types in place (#6742): its ID and text stay.
   * `props` is the complete props of the new type (an undo's); without it the props both types
   * have stay, as the serve holds them when it applies the op, and `level` sets a heading's. Into
   * code, its marks go. */
  | {
      /** A heading of level 2 on the page becomes a topic that holds what follows it: up to the next
       * such heading or topic, or up to `through`; `through` the heading itself holds nothing
       * (#9479). IDs and order stay. */
      readonly op: 'topic';
      readonly id: string;
      readonly through?: string;
    }
  | {
      /** The topic is a heading again, and what it held follows it. */
      readonly op: 'untopic';
      readonly id: string;
    }
  | {
      readonly op: 'retype';
      readonly id: string;
      readonly type: BlockType;
      readonly props?: Readonly<Record<string, unknown>>;
      readonly level?: 2 | 3;
    };
