import { BLOCK_DOCUMENT_BYTES } from './block-page-size.js';
import type { TooLarge } from './page-channel.js';
import { binarySize, PAGE_STORE, tooLarge } from './strings.js';

/** The words of a page's blocks while they are edited. That code loads late, and so do its words: in
 * `strings.ts` they would be in first paint. */
export const blockWords = {
  blockEdit: {
    leaveUnsaved: 'Your latest text has not been saved. Leave this page?',
    restored: 'Your unsaved text was restored',
    keepRestored: 'Keep and continue',
    retry: 'Retry',
    stale: 'The page kept changing, so your last change was not saved.',
    refused: (reason: string) => `Your last change was not saved: ${reason}`,
    /** The serve's own words are for the CLI; what a page of blocks holds is in the contract. */
    pageFull: `This change was not saved, because the page is full. A page holds ${binarySize(BLOCK_DOCUMENT_BYTES)}, 2,048 blocks and 512 rows in a table, and what was deleted in the last seven days still counts. Continue in a new page.`,
    notApplied: 'Your last change was not applied.',
    unknown:
      'Your last change may not have been saved. Reload the page to check before you make it again.',
    failed: 'Your last change was not saved. Reload the page, then make it again.',
    held: 'The page is reconnecting, so that change was not made. What you type is kept; try it again once the page is back.',
    kept: 'This page cannot take edits now. What you typed is kept on this device.',
    saving: 'Saving your change…',
    /** The label of the editor that waits while blocks are selected. */
    typeOver: (blocks: number) => `${blocks} blocks selected. Type to replace them`,
    pasteAsText: (blocks: number) =>
      `That paste went in as plain text in one block. This page cannot make ${blocks.toLocaleString('en')} blocks with their formats at once. ${PAGE_STORE}`,
    pasteTooMany: (blocks: number, room: number, undone: boolean) =>
      `Nothing was pasted. It makes ${blocks.toLocaleString('en')} blocks and the page has room for ${room.toLocaleString('en')}. A page holds 2,048, and what was deleted or undone counts for seven days. ${undone ? 'Redo brings back what you just undid. Else paste' : 'Paste'} a smaller part, or continue in a new page.`,
    pasteTooBig: (over: TooLarge) => `Nothing was pasted. ${tooLarge(over)}`,
    blockFull:
      'This edit is too large to save. Try removing a large selection, or use the block menu to delete the block or change its type. To edit its text from the CLI, use tmt colab block text.',
    cellFull: 'This cell is full. Move part of the text to another cell.',
    /** In place of a write the serve refuses for a question (#7436); nothing is sent. */
    questionUndescribed:
      'A question without a description cannot be duplicated. Add its description first.',
    questionDescriptionKept: 'A question keeps its description. Edit it to change it.',
    questionTitleLong: (points: number) =>
      `A question is at most ${points} characters, so this was not done.`,
    pasteTooLong: (kib: number) =>
      `That paste would make a block longer than ${kib} KB, so nothing was pasted. Paste a shorter part.`,
  },
  blockText: {
    paragraph: 'Type / for blocks',
    heading: 'Heading',
    todo: 'To-do',
  },
  blockTable: {
    addRow: 'Add a row',
    cell: (column: string, row: number) => `${column}, row ${row}`,
    rowActions: (row: number) => `Row ${row} actions`,
    rowActionsHeading: 'Row actions',
    insertAbove: 'Insert a row above',
    insertBelow: 'Insert a row below',
    removeRow: 'Remove the row',
    columnActions: (column: string) => `Column actions: ${column}`,
    rename: 'Rename',
    moveLeft: 'Move left',
    moveRight: 'Move right',
    firstColumn: 'Already the first column',
    lastColumn: 'Already the last column',
    addColumn: 'Add a column after',
    removeColumn: 'Remove the column',
    lastOne: 'A table keeps at least one column',
    columnName: 'Column name',
    newColumn: (count: number) => `Column ${count}`,
  },
  blockFiles: {
    full: (limit: number) =>
      `A page holds at most ${limit} files, and these would pass that, so nothing was added. Delete files the page no longer uses, or ask an agent to run block detach, then add again.`,
    empty: (name: string) => `${name} is empty, so it was not added.`,
    'too-large': (name: string) => `${name} is larger than 8 MiB, so it was not added.`,
    unreadable: (name: string) => `${name} could not be read, so it was not added.`,
    noPlace: 'Files cannot go inside that block. Select another block and add again.',
    unavailable:
      'Files cannot be added to this page now, so nothing was added. Reload the page, then try again.',
    pick: 'Choose an image or file',
  },
  blockLink: {
    label: 'Link',
    apply: 'Apply',
    cancel: 'Cancel',
    remove: 'Remove link',
    open: 'Open',
    refused: 'A link starts with https://, http:// or mailto:, with no spaces.',
  },
  blockMention: {
    label: '@ mention',
    empty: 'No matching agent or block',
    reading: 'Reading this page…',
    otherPages: 'Other pages',
  },
  blockInsert: {
    label: 'Insert a block',
    empty: 'No matching block',
    keys: { choose: 'choose', insert: 'insert', open: 'open', back: 'back', close: 'close' },
  },
  blockDraftsRecoveryUnavailable: 'Some draft text could not be recovered.',
  blockDraftRecoveryProblems: {
    key: 'The key for some saved draft text is missing. This browser cannot open that text.',
    unreadable: 'Some saved draft data is unreadable. This browser cannot open that text.',
    count:
      'These drafts would exceed this page’s 32-draft limit. Keep or discard a draft, then reopen the page to recover more.',
    bytes:
      'This page has reached its draft storage size limit. Keep or discard some draft text, then reopen the page to recover more.',
  },
} as const;
