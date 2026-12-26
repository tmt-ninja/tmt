/** English chrome catalog; page content and fixture text are not UI strings. */
import { BLOCK_DOCUMENT_BYTES } from './block-page-size.js';
import type { TooLarge } from './page-channel.js';

/** A size in binary units, short: 18 bytes, 1.2 KiB, 2.5 MiB. */
export function binarySize(bytes: number): string {
  if (bytes < 1024) return `${bytes} ${bytes === 1 ? 'byte' : 'bytes'}`;
  const [value, unit] =
    bytes >= 1024 * 1024 ? [bytes / (1024 * 1024), 'MiB'] : [bytes / 1024, 'KiB'];
  return `${value.toFixed(2).replace(/\.?0+$/, '')} ${unit}`;
}
/** A size as a person reads it, and exactly: 2.5 MiB (2,621,440 bytes). */
function formatBytes(bytes: number): string {
  return `${binarySize(bytes)} (${bytes.toLocaleString('en-US')} bytes)`;
}

/** One short size a person reads: 18 bytes, 2.4 KB, 8 MB. */
function humanSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} ${bytes === 1 ? 'byte' : 'bytes'}`;
  const [value, unit] = bytes >= 1024 * 1024 ? [bytes / (1024 * 1024), 'MB'] : [bytes / 1024, 'KB'];
  return `${value.toFixed(1).replace(/\.0$/, '')} ${unit}`;
}

/** Why a change cannot go out, and what works. */
function tooLarge({ size, most, page, count, store }: TooLarge): string {
  if (page)
    return `It takes ${binarySize(size)} and the page has room for ${binarySize(most)}. Use a smaller part, or continue in a new page.`;
  const what = count
    ? `It has ${size} blocks and formats and one change here can take ${most}.`
    : `It takes ${humanSize(size)} and one change here can take ${humanSize(most)}.`;
  return `${what} Use smaller parts.${store ? ` ${PAGE_STORE}` : ''}`;
}
/** Read by the owner and by visitors. */
const PAGE_STORE =
  'More at once needs the page store, which the owner turns on with tmt colab settings.';

/** Where an edit conflicts: near a quoted line when it holds text, else at its line number. */
function where(excerpt: string, line: number): string {
  return excerpt === '' ? `at line ${line}` : `near \u201c${excerpt}\u201d (line ${line})`;
}

/** On another machine the owner invites the browser there; `tmt remote pair` pairs only this machine's (#8762). */
const pairCommand =
  globalThis.location?.protocol === 'https:'
    ? 'tmt remote members invite Phone --role owner --confirm'
    : 'tmt remote pair';
const frameLimit =
  'A page’s scripts can open another address inside the page’s own frame, which can pass along what the page can read. Work cannot fully prevent that.';

const waitingOnPr = 'Waiting on a PR';
/** tokens.json's one mark for 'failed or blocked' (#7278, #7304). */
export const FAILED_MARK = '✕';

/** A length of time in the largest unit that keeps at least two of it, or one minute's seconds. */
function timeSpan(ms: number): string {
  const units = [
    ['day', 86_400_000],
    ['hour', 3_600_000],
    ['minute', 60_000],
  ] as const;
  const [name, size] = units.find(([, unit]) => ms >= 2 * unit) ?? ['second', 1_000];
  return `${Math.round(ms / size)} ${name}s`;
}

export const text = {
  /** A shared page at its owner's; the rest is in `share-strings.ts`. */
  share: {
    local: 'This page is shared. It is read-only here until you stop sharing.',
    openShared: 'Open shared page',
    unknownOpen: 'The shared page could not be opened. Try again.',
  },
  /** What the editor says to one person on one shared page (#8764); the rest is there too. */
  guest: {
    noFilesNow: 'Files cannot be added to this page now, so nothing was added.',
    filesFull:
      'This page has no room for more files, so nothing was added. The person who shared it can make room: stop sharing, then share it again.',
    moveOnly: 'You can move this block, but not copy or delete it.',
    refused: 'Only the page’s owner can change that, so nothing changed.',
    question: 'Only the page’s owner answers this.',
    questionAnswered: 'Answered by the page’s owner',
    listClosed: 'Only the page’s owner sees this list.',
  },
  updatedJustNow: 'Updated just now',
  /** The comment markers beside an HTML page's sheet (#9003). */
  sheetMarker: {
    thread: (ordinal: number, quote: string) => `Thread ${ordinal}: ${quote}`,
    threads: (ordinals: readonly number[]) => `${ordinals.length} threads: ${ordinals.join(', ')}`,
    open: (title: string) => `Open annotation: ${title}`,
    openList: (title: string) => `Open the thread list: ${title}`,
  },
  /** An agent's lock on blocks of the page (#8722). */
  blockLock: {
    here: 'is changing this',
    changing: (others: number, blocks: number) =>
      `${others ? `and ${others} more are` : 'is'} changing ${blocks} ${blocks === 1 ? 'block' : 'blocks'}`,
    title: (name: string) => `${name} is changing this`,
    body: 'You can still edit it. Your changes are merged, but it may change the same sentence again.',
    wait: 'Wait until it is done',
    edit: 'Edit anyway',
    done: (name: string) => `${name} is done with the blocks you waited for.`,
    show: 'Show',
  },
  pageOutline: 'Page outline',
  outline: 'Outline',
  /** The outline panel's pin (#6997): a pinned panel stays open until it is unpinned. */
  outlinePin: 'Pin outline',
  outlineUnpin: 'Unpin outline',
  block: 'Block',
  metadata: {
    questions: 'Questions',
    questionsItem: 'Questions…',
    changing: 'Changing…',
    applied: 'Change applied',
    unconfirmed: 'Unconfirmed',
    notApplied: 'Not applied',
    notSent: 'The change was not sent. Try again with a current editor link.',
    requestUnconfirmed:
      'The change may still be applied. Check its result without sending it again.',
    requestInvalid:
      'Could not prepare this change. Close this view and try again from the current page.',
    checkResult: 'Check result',
    archived: 'Archived pages cannot be changed.',

    ownerOnly: 'Only the page owner can change this here',
    unavailable:
      'The page’s details could not be read or changed. Reload the page, then try again.',
    stale: 'The page changed first, so nothing was changed. Try again.',
    notReached: 'The change did not reach the page, so nothing was changed. Try again.',
    unknown: 'This change may not have been saved. Reload the page to check before you try again.',
    questionUnchanged: 'The question was not changed. Reload the page, then try again.',
    verifying: 'Verifying question answers…',
    noRegistry: 'This page has no question registry.',
    empty: 'No registered questions.',
    removed: 'Removed from page source',
    onPage: 'On this page',
    assignedTo: (name: string) => `Assigned to ${name}`,
    summary: (open: number, answered: number, handled: number) =>
      `${open} open · ${answered} answered · ${handled} handled`,
    cancel: 'Cancel',
    close: 'Close',
    directoryUnavailable: (code?: string) =>
      `The list of agents could not be read${code ? ` (${code})` : ''}. The recipient is unchanged.`,
    loading: 'Loading agents…',
    retry: 'Retry',
    status: {
      open: 'Open',
      answered: 'Answered',
      handled: 'Handled',
      unknown: 'Verifying…',
      unregistered: 'Not registered',
    },
    handle: 'Mark handled',
    reopen: 'Reopen',
    recipient: 'Receives answers',
    recipientFollows: (name?: string) => (name ? `The page owner (${name})` : 'The page owner'),
    recipientChanged: 'Recipient changed',
    recipientNoAgents: 'No agents are available to choose from.',
    recipientOwnerOnly: 'Only the page owner or an editor can choose the recipient.',
  },
  /** A diagram block (#6746). */
  diagram: {
    label: 'Diagram',
    showSource: 'Show source',
    details: 'Details',
    scrolls: (label: string) => `${label}, scrolls sideways`,
    wide: 'Wider than the page: scrolls sideways. A top-down flowchart fits better.',
    drawing: 'Drawing the diagram…',
    empty: 'This diagram has no source yet.',
    kind: 'Start the source with flowchart, sequenceDiagram, stateDiagram, gantt or classDiagram: the page draws those five kinds.',
    size: 'This source is over 16 KB, too large to draw.',
    lines: (limit: number) => `This diagram has over ${limit} lines, too many to draw.`,
    directive: 'The page draws every diagram in its own theme: remove the %%{…}%% directive.',
    unavailable: 'The diagram could not be drawn. Reload the page to try again.',
    unreadable: (line?: number, endsEarly = false) =>
      line === undefined
        ? 'The source cannot be read.'
        : endsEarly
          ? `Line ${line}: the diagram ends before this is closed.`
          : `Line ${line} cannot be read.`,
    fix: 'The diagram is not drawn; fix the source and it draws.',
    tell: (name?: string) => (name ? `Tell ${name}` : 'Tell an agent'),
    chooseRecipient: 'Choose an agent to send this diagram report.',
    report: (line: number | undefined, reason: string) =>
      `This diagram could not be drawn${line === undefined ? '' : ` at line ${line}`}.${reason ? `\n\n${reason}` : ''}`,
  },
  blockText: {
    paragraph: 'Type / for blocks',
    heading: 'Heading',
    todo: 'To-do',
  },
  blockActions: {
    label: 'Block actions',
    editQuestion: 'Edit question',
    comment: 'Comment',
    copyLink: 'Copy link to block',
    copyTopicLink: 'Copy link',
    linkCopied: 'Block link copied.',
    linkCopyFailed: 'Could not copy the block link.',
    commentOnBlock: 'Comment on block',
    commentHelp: 'Comment without selecting text',
    turnInto: 'Turn into',
    earlierText: 'Earlier text…',
    turnTypes: {
      paragraph: 'Paragraph',
      'heading-2': 'Heading 2',
      'heading-3': 'Heading 3',
      list: 'List',
      todo: 'To-do',
      quote: 'Quote',
      callout: 'Callout',
      code: 'Code',
      question: 'Question…',
    },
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
  blockDelete: {
    remote: 'The block was deleted.',
    draft: 'This block was deleted while you were editing it.',
    keep: 'Keep as a new block',
    discard: 'Discard',
    deleted: (count: number) => (count === 1 ? 'Deleted 1 block' : `Deleted ${count} blocks`),
    undo: 'Undo',
    /** After a cut (#9057) or a paste over blocks (#9191): what no clipboard holds is not taken. */
    kept: (count: number) =>
      count === 1
        ? '1 block stays: the clipboard holds only text and tables. To remove it, select it and press Delete.'
        : `${count} blocks stay: the clipboard holds only text and tables. To remove them, select them and press Delete.`,
    /** After the paste of a copied topic: what the clipboard did not hold (#9479). */
    left: (count: number) =>
      count === 1
        ? '1 block of the topic was not pasted: the clipboard holds only text and tables.'
        : `${count} blocks of the topic were not pasted: the clipboard holds only text and tables.`,
    /** After a cut: what comes back as plain text, or not at all, when it is pasted. */
    lost: (kinds: readonly ('table' | 'card' | 'mention' | 'code' | 'setting')[]) => {
      const names = {
        table: 'tables',
        card: 'cards',
        mention: 'mentions',
        code: 'topic codes',
        setting: 'some settings',
      };
      return `A paste does not bring back: ${kinds.map((kind) => names[kind]).join(', ')}.`;
    },
  },
  /** A batch of this tab the serve refused for good (#6220): said in the status line. */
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
    /** A change that cannot be sent, whatever made it. */
    tooLarge: (over: TooLarge) => `This change was not made. ${tooLarge(over)}`,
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
  /** A Colab link on a registered remote: another space, so only its alias names it (#7354). */
  remotePageChip: (alias: string) => `${alias} · Work page`,
  /** A citation chip's target this browser cannot open (#7542). */
  replyReference: {
    deletedBlock: 'Deleted block',
    blockUnavailable: 'Block unavailable',
    pageUnavailable: 'Page unavailable',
  },
  pageLink: {
    close: 'Close',
    external: 'Open this link in a new tab?',
    internal: 'Open another Work page?',
    externalLabel: 'Outside Work',
    internalLabel: 'This page asked to switch pages.',
    refused: 'Pages can open https links and other Work pages only.',
    open: 'Open',
    cancel: 'Cancel',
    copy: 'Copy link',
    copied: 'Copied',
    copyHint: 'If no tab opens, copy the link instead.',
    copyFailed: 'Could not copy. Select the link and copy it.',
  },
  quickSwitcher: {
    title: 'Search pages',
    placeholder: 'Search pages, projects or authors…',
    results: 'Pages',
    projectFilter: 'Filter search by project',
    allProjects: 'All projects',
    navigate: 'Navigate',
    open: 'Open',
    close: 'Close',
    loading: 'Loading pages…',
    empty: 'No pages yet.',
    noOtherPages: 'No other pages in this space.',
    newTab: 'Open a page in a new tab',
    tabsFull: 'No more tabs fit in this window. Close a tab and try again.',
    noMatch: 'No matching pages.',
    failed: "Couldn't load pages. Close and try again.",
    shortcut: (command: boolean) => `Search pages · ${command ? '⌘K' : 'Ctrl+K'}`,
    // The global search: the same dialog with the groups of every module beside Colab's pages.
    titleGlobal: 'Search TMT',
    // Names only what the registered groups offer; none registered yet, so the field stays neutral.
    placeholderGlobal: (names: readonly string[]) =>
      names.length === 0
        ? 'Search TMT…'
        : `Search ${[names.slice(0, -1).join(', '), names[names.length - 1]].filter(Boolean).join(' or ')}…`,
    pagesNoun: 'pages',
    resultsGlobal: 'Results',
    colab: 'Work',
    projectPages: (count: number) => `Project · ${count} ${count === 1 ? 'page' : 'pages'}`,
  },
  historyReclaimed: 'Content history discarded',
  historyReclaimedDismiss: 'OK',
  historyReclaimedAt: (time: string) =>
    `Old content history was discarded on ${time} to make room for an edit.`,
  archiveReadOnly: 'Archived · Read only',
  archiveReadOnlyHint: 'Archived pages can be read, not changed.',
  archivePosting: 'Archived page: read only. Nothing can be posted.',
  archiveAnnouncement: 'This page was archived. It is now read only.',
  /** Said when a page restored elsewhere (the CLI, another device) can be edited again (#6820). */
  restoreAnnouncement: 'This page was restored. You can edit it again.',
  /** Typing kept on this device when the page was archived (#6795). */
  archivedDraftsKept:
    'What you typed on this page is kept on this device until the page is restored.',
  unsentDraft: 'Unsent draft',
  copyWorkNumber: 'Copy work number',
  workNumberCopied: 'Copied',
  workNumberCopyFailed: 'Could not copy',
  copyDraft: 'Copy',
  copyDraftFailed: 'Could not copy. Select the draft and copy it manually.',

  deletedStorage: (
    state: 'freed' | 'pending' | 'unsupported' | 'unknown',
    hint?: string,
  ): string => {
    switch (state) {
      case 'freed':
        return 'Its stored file data was removed. A small fixed record remains.';
      case 'pending':
        return 'Its stored file data will be removed when Remote reconnects.';
      case 'unsupported':
        return `Its stored file data was not removed. ${hint ?? ''}`;
      case 'unknown':
        return 'Removing its stored file data was not confirmed. Work checks again when Remote reconnects.';
    }
  },
  storageFull: (usage?: import('./attachment-channel.js').UsageDetails): string => {
    if (!usage || usage.state === 'unknown')
      return 'Storage is full. Usage details are unavailable right now.';
    if (usage.state === 'unsupported')
      return `Storage is full. Usage details are unavailable.\n${usage.hint}`;
    const parts = [
      ...(usage.entries ? [`${usage.entries} ${usage.entries === 1 ? 'file' : 'files'}`] : []),
      ...(usage.activeUploads ? [`${usage.activeUploads} uploading`] : []),
      ...(usage.retainedIdentities ? ['small fixed records'] : []),
    ];
    return `Storage is full. Charged ${humanSize(usage.chargedBytes)}${parts.length ? ` (${parts.join(', ')})` : ''}. This is a conservative allocation, not disk or billing bytes.`;
  },
  readingSection: (title: string) => `Reading: ${title}`,
  readingWord: 'Read',
  readingPleaseRead: 'Please read',
  readingMark: 'Mark read',
  readingConnecting: 'Connecting…',
  readingNotReady: 'Mark read is available once the page has finished connecting.',
  readingNext: 'Next ↓',
  readingWhy: 'Why',
  readingNotified: '{agent} notified',
  readingNotNotified: '{agent} not notified',
  readingUnconfirmed: '{agent} notification unconfirmed',
  readingHeld: 'The notice is waiting for approval on this computer.',
  readingRefused: "The agent's side refused the notice.",
  readingUnavailable: 'The agent could not be reached.',
  readingNoticeUnconfirmed:
    'TMT could not confirm the notice arrived. Check with the agent before sending again.',
  readingTimeUnknown: 'time unknown',
  readingCommentKept:
    'Your comment is saved, but this passage is not marked read. Choose Mark read again.',
  readingFailed: 'Could not mark this passage read. Try Mark read again.',
  readingUncertain: 'Could not confirm this read. Check Comments before choosing Mark read again.',
  reviewSection: (title: string) => `Review: ${title}`,
  reviewAsk: 'Please confirm',
  reviewChanges: 'Changes requested',
  reviewWaitingFor: 'waiting for {agent}',
  reviewClosed: 'Closed',
  reviewConfirm: 'Confirm and close',
  reviewNeedsChange: 'Needs change…',
  reviewAddNote: 'Add a note',
  reviewNoteLabel: 'Note (optional)',
  reviewChangeLabel: 'What needs to change',
  reviewChangeSend: 'Send',
  reviewCancel: 'Cancel',
  reviewReopen: 'Reopen',
  reviewFailed: 'Could not finish this. Nothing was lost; try again.',
  reviewReopenFailed: 'Could not reopen this section. Try again.',
  reviewCommentKept: 'Your comment is saved but the section is not closed yet. Confirm again.',
  reviewUncertain: 'Could not confirm this. Check Comments before trying again.',
  reviewTo: 'Goes to {agent}',
  reviewNoRecipient: 'Stays on the page, no one is asked',
  needsYouWord: 'Needs you',
  needsYouLabel: (count: number) => `Needs you (${count})`,
  needsYouNothing: '✓ Nothing waits',
  needsYouUnavailable: 'Waiting items unavailable',
  needsYouClear: 'Clear all',
  needsYouClearTitle: 'Clear all waiting items?',
  needsYouClearBody: (count: number) => `Mark these ${count} items as handled for you.`,
  needsYouClearFailed:
    'Could not clear every item. Your remaining items are still listed; try again.',
  needsYouGroup: (kind: 'reading' | 'answer' | 'review', count: number) =>
    `${kind === 'reading' ? 'Please read' : kind === 'answer' ? 'Please answer' : 'Please confirm'} · ${count}`,

  browserUnsupported: 'Unsupported browser',
  browserUpdate: 'Update your browser',
  browserUpdateBody:
    'This browser cannot safely verify Work signatures. Update it or open Work in another supported browser.',
  unknownPageTitle: 'Untitled page',
  originalAuthor: 'Original author',
  /** The opened page's summary in the top bar (#6611). */
  pageBar: {
    /** What the status chip says of the page's to-dos (#6997). */
    todos: (done: number, total: number) => `${done} of ${total} to-dos done`,
    owner: 'Owner',
    priority: 'Priority',
    priorityHigh: '↑ High',
    priorityLow: 'Low',
    next: 'Next',
    blocked: 'Blocked',
    sections: 'Sections',
    lastActivity: 'Last activity',
    ownerActivity: 'Owner activity',
    pulls: 'Pull requests',
    projects: 'Projects',
    editProjects: 'Edit',
    addProject: 'Add',
    details: 'Status and details',
    /** A link reader's chip (#6679): the page's manual state, never a computed status. */
    pageState: 'Page state',
    pageStateDetails: (state: string) => `Page state: ${state}, show details`,
    subpagesItem: (count: number) => `Sub-pages (${count})`,
    editLabels: (names: string) => `Projects: ${names}. Edit projects`,
    moreLabels: (count: number) => `${count} more ${count === 1 ? 'project' : 'projects'}`,
  },
  /** The brand's accessible name and tooltip: the product and the connection it shows. */
  brandIdentity: (connection: string) => `${text.product} · ${connection}`,
  byAuthor: (name: string) => `By ${name}`,
  unknownAuthor: 'Unknown author',
  questionPageOnly: 'Page only',
  questionPageRecipient: 'this page',
  questionEarlierVersion: (answer: string) => `Answered an earlier version: ${answer}`,
  questionFormChanged:
    'This question changed. Review the current wording and choices before sending.',
  latestPublisher: 'Latest publisher',
  authorAttributionNote:
    'Names are publisher-provided labels, not proof of identity or permission.',
  messageLabel: 'Message',
  /** The recipient line's control: who this message will ask; it opens the agent list (m11). */
  recipientCommentOnly: 'Comment only',
  /** Up to two names, then how many more. */
  recipientAsks: (names: readonly string[]) =>
    `Ask ${names.slice(0, 2).join(', ')}${names.length > 2 ? ` +${names.length - 2}` : ''}`,
  recipientMenu: 'Who is asked',
  recipientCreatorStart: (name: string) => `Start new messages with @${name}`,
  messageMention: 'Mention an agent',
  messageMentionState: {
    online: 'Online',
    offline: 'Offline',
    'not-found': 'Not found',
    checking: 'Presence unavailable',
    unknown: 'Presence unknown',
  },
  messageMentionDescription: (name: string, machine: string | undefined, state: string) =>
    `${name}${machine ? ` · ${machine}` : ''} · ${state}`,
  messageMentionRemove: (description: string) => `Remove mention: ${description}`,
  newMessages: 'New messages',
  selectionMode: 'Selection mode',
  /** The phone bar's visible name under the icon. */
  selectionModeShort: 'Select',
  /** The page owner's agent when it has no name of its own. */
  pageAgent: 'Page agent',
  /** The page agent is working on a request: actions that would ask it again wait (#7157). */
  ownerBusy: (owner: string | undefined) =>
    `${owner ?? "The page's agent"} is working on a request. This is available again when it is idle.`,
  /** The rail's Tidy button opens the To-dos tab; only the tab's Send asks the agent (#7157). */
  tidyChecklists: 'Tidy to-dos',
  tidyChecklistsHelp: "Show this page's to-dos",
  tidyChecklistsPrompt:
    "Tidy this page's checklists using the tmt-colab skill: put each section's to-dos under its own heading, not scattered elsewhere, and put any question for me in that section as a question block. Keep each to-do's text, check state, assignee and due date.",
  resources: {
    tab: 'Resources',
    close: 'Close Resources',
    search: 'Search resources',
    showRemoved: 'Show removed',
    askAgent: 'Ask agent to update',
    updatePrompt:
      "Review this page's Resources using the `tmt colab resource` commands. Update titles and statuses with `tmt colab resource update` when you can verify them. Share any new links from your work on this page in your Chat reply so they appear in Resources.",
    empty: 'No links or files from Chat and Comments yet.',
    loading: 'Reading resources…',
    noMatch: 'No resources match this search.',
    readFailed: 'The resources could not be read. Reload the page to try again.',
    saveFailed: 'This change was not saved. Try again.',
    copyFailed: 'Could not copy the link.',
    stale: 'This resource changed. Open the action again to read the latest version.',
    capacity: 'Resource metadata is full or the title is too long.',
    groups: {
      pinned: 'Pinned',
      github: 'PRs and issues',
      colab: 'Work pages and blocks',
      attachment: 'Images and files',
      other: 'Other',
      removed: 'Removed',
    },
    provenance: (surface: string, author: string) => (author ? `${surface} · ${author}` : surface),
    first: (source: string, time: string) => `First seen: ${source} · ${time}`,
    actions: (title: string) => `Actions for ${title}`,
    original: 'Open original message',
    copy: 'Copy link',
    rename: 'Rename resource',
    clearTitle: 'Use suggested or original title',
    titleBy: (agent: string) => `Title by ${agent}`,
    statusBy: (agent: string) => `Status by ${agent}`,
    titleAndStatusBy: (agent: string) => `Title and status by ${agent}`,
    status: {
      open: 'Open',
      'in-progress': 'In progress',
      'ci-running': 'CI running',
      merged: 'Merged',
      closed: 'Closed',
    },
    pin: 'Pin',
    unpin: 'Unpin',
    remove: 'Remove',
    restore: 'Restore',
    title: 'Title',
    cancel: 'Cancel',
    save: 'Save',
  },
  tidy: {
    tab: 'To-dos',
    empty: 'No to-dos on this page',
    emptyHint: "Add a to-do block, and it shows here. Send asks the page's agent to tidy the page.",
    untitled: 'Before the first heading',
    done: 'Done:',
    emptyTodo: 'Untitled to-do',
    send: (owner: string | undefined) => (owner ? `Send to ${owner}` : "Send to the page's agent"),
    /** The rail's side panel holds Chat, Comments and To-dos; the rail itself is Page tools. */
    panel: 'Page panel',
    sending: 'Sending in Chat…',
    unsent: 'Chat holds an unsent message. Send or clear it first.',
    unavailable: 'Sending is not available on this page now. Reload the page to try again.',
  },
  selectionModeHint: 'Click an element or select text to comment · Esc or C to stop',
  /** The side rail's name: the page's own tools along the window's end (#7026). */
  pageTools: 'Page tools',
  annotationTitle: 'Annotate',
  annotateSelection: 'Annotate the selection',
  annotateBlock: 'Annotate the block',
  /** A new thread window's send (m3, #7089). */
  annotationComment: 'Comment',
  messagePlaceholder: 'Write a message…',
  messageAgentsUnavailable: 'Agents are unavailable.',
  messageCommentAvailable: 'You can still post a comment.',
  messageAgentsChecking: 'Checking for agents…',
  messageAgentsRetry: 'Try again',
  answerNotSentYet: 'Not sent yet',
  messageComment: 'Posts as a comment.',
  messageAsks: 'Asks {agents}.',
  /** The helper line under the field: who is asked, as a control that changes it, or that nobody
   * is, and how to send (m11, #7089). */
  messageSendTo: 'Send to',
  messageEnterSend: '· Enter to send',
  messageOnlyEnterSend: 'Enter to send',
  messageNoAgentEnterSend: ', no agent is asked · Enter to send',
  messageUnknown: (name: string) => `No agent named @${name}.`,
  messageUnknownComment: 'This posts as a comment.',
  messageAmbiguous: 'Several agents are named {agent}. Choose one.',
  messageRecipientUnavailable: '{agent} is unavailable. Remove the mention to post.',
  messageRecipientLimit: 'Mention up to 8 agents per message.',
  messageAgentsEmpty: 'No agents are available. This posts as a comment.',
  messageAskAgain: 'Mention {agent} in a new message to ask again.',
  askAgain: 'Ask again',
  messageNotSent: 'Not sent. Your draft is kept; try again.',
  /** A sent message's failed row; the row holds the draft. */
  messageUnsent: 'Not sent.',
  uploadStored: {
    photo: 'Photo saved',
    photos: 'Photos saved',
    file: 'File saved',
    files: 'Files saved',
  },
  uploadPending: {
    photo: 'Uploading photo…',
    photos: 'Uploading photos…',
    file: 'Uploading file…',
    files: 'Uploading files…',
  },
  messageUnsentFirst: 'Retry or edit the unsent message first.',
  messageNotSentBusy:
    'Not sent: another message is still sending. Your draft is kept. Wait, then try again.',
  messageNotSentArchived: 'Not sent: this page is archived. Your draft is kept.',
  messageNotSentOnHold: 'Not sent: posting is on hold. Your draft is kept.',
  messageNotSentAdmission: "Not sent: you can't post to this page from here. Your draft is kept.",
  messageNotSentRecipient: (name: string) =>
    `Not sent: @${name} can't receive messages yet. Your draft is kept.`,
  messageNotSentAttachment:
    "Not sent: an attachment couldn't be prepared. Your draft is kept. Remove it or attach it again.",
  messageNotSentConnection:
    'Not sent: the connection to the machine ended. Your draft is kept. Reconnect, then send again.',
  messageSavedUnconfirmed:
    'Saved, but delivery to the agent is unconfirmed. Check the thread before sending again.',
  messageSendReference: (reference: string) => `(ref ${reference})`,
  messageAnother: 'Write another message',
  messageOpenRecorded: 'Open recorded thread',
  draftsNotSaved: 'Drafts are not saved on this device.',
  sendAnonymous: 'Sent without your name.',
  sendRenamed: (name: string, plain: string) => `Sent as ${name}: an agent already uses ${plain}.`,
  sendIdentityDismiss: 'Dismiss',
  attachFiles: 'Attach files',
  messageAttach: 'Attach',
  attachDropTarget: { chat: 'Chat', thread: 'this thread' },
  attachDropPrompt: (target: string) => `⤓ Drop to attach to ${target}`,
  attachDropRefusal: {
    unavailable: 'Attachments are unavailable here.',
    filesOnly: 'Only files can be attached.',
    empty: 'Empty files cannot be attached.',
    tooLarge: `This file is larger than ${humanSize(8 * 1024 * 1024)}, the limit per file.`,
    tooMany: 'A message holds up to 16 files.',
  },
  attachListLabel: 'Attachments to send',
  attachReady: 'Uploads on send',
  attachUploading: (percent: number) => `Uploading ${percent}%`,
  attachStored: 'Uploaded',
  attachAgainPageChanged: 'The page changed. Send to upload it again.',
  attachAgainNotStored: 'No longer stored. Send to upload it again.',
  attachUnknown: 'Upload not confirmed.',
  attachCheck: 'Check again',
  attachRetry: 'Try again',
  attachRemove: 'Remove',
  attachDismiss: 'Dismiss',
  attachRefused: {
    'too-large': 'Too large to store.',
    unavailable: 'Storage is unavailable.',
    'no-object-channel': 'Storage is not ready yet. Try again.',
    denied: 'Not allowed on this page.',
    capacity: 'Storage is full.',
    unfinished: 'Too many uploads are not finished. Reload the page and attach it again.',
    invalid: 'Could not be stored.',
    conflict: 'Could not be stored.',
  },
  attachNotice: {
    empty: (name: string) => `${name} is empty.`,
    'too-large': (name: string) =>
      `${name} is larger than ${humanSize(8 * 1024 * 1024)}, the limit per file.`,
    'too-many': (name: string) => `${name} was not added. A message holds up to 16 files.`,
    unreadable: (name: string) => `${name} could not be read.`,
  },
  files: 'Files',
  /** The More menu's entry for the page's sharing, with its state as secondary text. */
  removedBlocks: 'Removed blocks…',
  /** What left a page and can come back for seven days (#8101). */
  earlier: {
    title: 'Earlier text',
    versions: 'Versions',
    version: (revision: number, time: string) => `v${revision} · ${time}`,
    reading: 'Reading…',
    none: 'This block had no other text in the last 7 days.',
    failed: 'The earlier text could not be read. Close this and try again.',
    highlighted: 'Highlighted: not in the text now. Earlier text is kept for 7 days.',
    kept: 'Earlier text is kept for 7 days.',
    unknown: 'Unknown',
    copy: 'Copy',
    copied: 'Copied.',
    copyFailed: 'Could not copy.',
    putTextBack: 'Put this text back',
    removedTitle: 'Removed blocks',
    nothingRemoved: 'No block was removed in the last 7 days.',
    removedFailed: 'The removed blocks could not be read. Close this and try again.',
    removedKept: 'Removed blocks are kept for 7 days.',
    removedBy: (name: string | undefined, time: string) => {
      const when = time.replace(/^(?:Today|Yesterday)/u, (day) => day.toLowerCase());
      return name ? `removed by ${name} · ${when}` : `removed ${when}`;
    },
    under: (count: number) => (count === 1 ? 'with 1 block in it' : `with ${count} blocks in it`),
    putBack: 'Put back',
    putBackNamed: (opening: string) => `Put back: ${opening}`,
    isBack: 'The block is back.',
    notBack: 'The block was not put back. Reload the page, then try again.',
    /** Today 14:20, Yesterday 18:10, or Dec 16, 09:30. */
    time: (at: number, now: number) => {
      const day = new Date(at).toDateString();
      const yesterday = new Date(now);
      yesterday.setDate(yesterday.getDate() - 1);
      const clock = new Date(at).toLocaleTimeString('en-GB', {
        hour: '2-digit',
        minute: '2-digit',
      });
      if (day === new Date(now).toDateString()) return `Today ${clock}`;
      if (day === yesterday.toDateString()) return `Yesterday ${clock}`;
      return `${new Date(at).toLocaleDateString('en-US', { month: 'short', day: 'numeric' })}, ${clock}`;
    },
    kinds: {
      paragraph: 'Paragraph',
      heading: 'Heading',
      list: 'List',
      todo: 'To-do',
      quote: 'Quote',
      callout: 'Callout',
      code: 'Code',
      question: 'Question',
      table: 'Table',
      row: 'Table row',
      card: 'Card',
      image: 'Image',
      mockup: 'Mockup',
      divider: 'Divider',
      chart: 'Chart',
      diagram: 'Diagram',
      'work-bundle': 'Work bundle',
      'page-view': 'Page view',
    },
  },
  moreGroups: { share: 'Share', organize: 'Organize', content: 'Content', page: 'Page' },
  shareItem: 'Share…',
  projectsItem: 'Projects…',
  filesCount: (count: number) => `Page files (${count})`,
  filesChooseTitle: 'Add a file',
  filesChoose: 'Choose files to stage',
  filesChooseHint: 'Stage files here, then add them to this page.',
  filesChooseNote:
    'Choosing files stages them locally. Add to page uploads them and saves their references.',
  filePosition: (index: number, total: number) => `${index} of ${total} · `,
  filesRemoveTitle: (filename: string) => `Remove ${filename}?`,
  filesRemoveHint:
    'The file reference will be removed from this page. Files on your computer stay unchanged.',
  filesRemoveShown: (places: number) =>
    places === 1
      ? 'The page shows this file, and its picture or card there is removed with it. Files on your computer stay unchanged.'
      : `The page shows this file in ${places} places. Its pictures or cards there are removed with it. Files on your computer stay unchanged.`,
  filesRemoveAmong:
    'A gallery or a mockup on the page shows this file with other things. Take it out there first, then remove it here.',
  filesRemoveConfirm: 'Remove file',
  filesCancel: 'Cancel',
  filesEmpty: 'No files yet.',
  filesListLabel: 'Page files',
  filesAdd: 'Add to page',
  filesChooseHintBlocks: 'Stage files here, then add them. They show at the end of the page.',
  filesAdded: (count: number) =>
    `${count === 1 ? 'Added' : `${count} files added`} at the end of the page.`,
  filesReady: 'Ready to add',
  filesAgainPageChanged: 'The page changed. Add to upload it again.',
  filesAgainNotStored: 'No longer stored. Add to upload it again.',
  filesTooMany: (name: string) => `${name} was not added. Add up to 16 files at a time.`,
  filesFull: 'A page holds up to 128 files. Remove one to add more.',
  filesResealing: 'Securing after a key change. Still available.',
  filesRemoveFailed: 'This file was not removed. Try again.',
  filesBlocked: {
    unknown: 'Files were not added. Check or remove the unconfirmed upload.',
    refused: 'Files were not added. Remove the refused file or try again.',
    failed: 'Files were not added. A file could not be uploaded.',
    stale: 'Files were not added. The page changed while uploading; add them again.',
    save: 'Files were not added. The page could not be saved; add them again.',
    source: 'Files were not added. The change in Source could not be saved; look there first.',
    connection: 'Files were not added. The page is not connected; add them again when it is.',
    because: (reason: string) => `Files were not added. ${reason}`,
  },
  messageAttachmentsLabel: 'Attached files',
  attachmentDownload: 'Download',
  attachmentPreview: 'Preview',
  attachmentOpening: 'Opening…',
  attachmentReason: {
    denied: 'You can no longer open this file.',
    'not-found': 'This file is no longer on this page.',
    changed: 'The page changed while opening this file. Try again.',
    unavailable: 'This file could not be opened. Try again.',
  },
  attachmentSize: humanSize,
  savedDrafts: 'Saved drafts',
  unconfirmedMessages: 'Unconfirmed messages',
  draftsAndUnconfirmed: 'Saved drafts and unconfirmed messages',
  messageInterrupted:
    'This message may have been sent or may still be delivered. Look for it in the thread before sending again; another send could create a duplicate.',
  uploadInterrupted: {
    photo: 'Not sent. The photo was not saved: attach it again.',
    photos: 'Not sent. The photos were not saved: attach them again.',
    file: 'Not sent. The file was not saved: attach it again.',
    files: 'Not sent. The files were not saved: attach them again.',
  },
  messageInterruptedDismiss: 'Dismiss notice',
  messageInterruptedRestore: 'Put back in message',
  messageInterruptedCopy: 'Copy text',
  savedDraftQuote: 'Select this quote again to continue.',
  savedDraftThreadGone: 'The thread for this draft is no longer available.',
  savedDraftDiscard: 'Discard draft',
  comments: 'Comments',
  commentsLabel: (count: number | undefined, unseen: boolean) =>
    `Comments${count === undefined ? '' : ` (${count})`}${unseen ? ' · New' : ''}`,
  commentsFilter: 'Thread filter',
  commentsViewAll: 'All',
  commentsViewOpen: 'Open',
  commentsViewResolved: 'Resolved',
  commentsResolvedHint: 'Resolved threads are under Resolved in the thread filter.',
  commentsEmptyNone: 'No comments yet.',
  commentsEmptyNoneHint: 'Select text on the page, or turn on Selection mode, to start a thread.',
  commentsEmptyBlocksHint: 'Select text or use Comment on a block to start a thread.',
  commentsEmptyTitle: 'Nothing waiting here.',
  commentsEmptyCaughtUp: 'You are caught up in this view.',
  commentDevice: 'Commenting device',
  commentEdited: 'edited',
  commentDeleted: 'Comment deleted',
  commentEdit: 'Edit',
  commentEditBody: 'Edit comment',
  commentSave: 'Save comment',
  commentCancel: 'Cancel',
  commentFailed:
    'Could not save this change. Your draft is kept. Reconnect and review the latest discussion.',
  commentDetached: 'Detached',
  commentQuoteChanged: 'This text changed on the page; your note keeps the original quote.',
  questionUnsearched:
    'This page is too large to look up this question, so your answer cannot be sent. Reloading the page may help.',
  blockUnsearched: 'Not available',
  blockUnsearchedWhy:
    'This page is too large to look up this section. Reloading the page may help.',
  commentQuoteUnsearched:
    'This page is too large to look up this text; your note keeps the original quote.',
  commentBlockDeleted:
    'The block this note was on was deleted; your note keeps the original quote.',
  commentReattach: 'Reattach to selection',
  commentReattachHint: 'Select text on the page to reattach this note.',
  commentConfirmReattach: 'Confirm reattach',
  threadResolved: 'Resolved',
  threadResolve: 'Resolve',
  threadResolveAll: (count: number) => `Resolve all open (${count})`,
  threadResolveAllConfirm: (count: number) => `Resolve ${count} open comments?`,
  threadResolveAllCommit: 'Resolve all',
  threadResolveAllFailed: (count: number) =>
    `${count} ${count === 1 ? 'comment' : 'comments'} could not be resolved. Try again.`,
  threadReopen: 'Reopen',
  threadResolving: 'Resolving…',
  threadReopening: 'Reopening…',
  threadResolvedBy: (name: string) => `Resolved by ${name}`,
  threadUnseen: 'New',
  threadNotNotified: 'Not notified:',
  discussionPrevious: 'Previous',
  discussionNext: 'Next',
  discussionClose: 'Close (Esc)',
  discussionPosition: (number: number, total: number) => `${number} / ${total}`,
  /** Leaves a thread's view for the Comments list (#7089). */
  discussionBack: 'Back to comments',
  /** The Comments list as cards (m3, #7089). */
  threadList: 'Comment threads',
  threadCardNew: 'New',
  threadCardBlock: 'A block',
  threadCardCount: (count: number) => (count === 1 ? '1 message' : `${count} messages`),
  threadCardReplied: (name: string, count: number) =>
    `${name} replied · ${count === 1 ? '1 message' : `${count} messages`}`,
  threadCardResolved: (count: number) =>
    `Resolved · ${count === 1 ? '1 message' : `${count} messages`}`,
  threadShowInPage: 'Show in the page',
  /** The text equivalent of the dot an agent chip shows while its agent works. */
  agentWorking: 'working',
  chatSending: 'sending',
  chatHeld: 'held',
  chatWaiting: 'waiting',
  chatFinished: 'finished',
  chatActivityUnknown: 'activity unknown',
  chatAgentSending: 'Sending',
  /** A line an agent asked to type into another member's terminal (#7184). */
  terminalSend: {
    waiting: 'Waiting for you',
    title: (sender: string, target: string) => `${sender} wants to type one line into ${target}`,
    terminal: 'a terminal',
    note: 'Only this line is typed, then Enter.',
    allow: 'Allow',
    decline: 'Decline',
    expires: (minutes: number) =>
      minutes === 1 ? 'Expires in 1 minute' : `Expires in ${minutes} minutes`,
    outcome: {
      allowed: '⠋ Typing',
      typed: '✓ Allowed',
      denied: '✕ Declined',
      expired: '○ Expired',
      failed: '✕ Not typed',
    },
    nothingTyped: 'nothing was typed',
    failed: 'The answer was not sent. Try again.',
    unavailable: 'Answering is not available in this session.',
  },
  agentTypingStatus: (name: string) => `${name} is working on a reply`,
  recoveryRequired: 'Reconnect to resume live updates.',
  reconnecting: 'Reconnecting…',
  /** A page of blocks while it reconnects (#6795): typing goes on and is kept. */
  reconnectingKept: 'Reconnecting… what you type is kept',
  blockDraftsKept:
    'What you typed on this page is kept on this device and offered when the page opens again.',
  blockDraftsBeforePairing:
    'Pairing this browser again will not bring back what you typed on this page. Copy your draft text before pairing again.',
  blockDraftsKeptForOwner:
    'What you typed here is kept for this owner in this browser and comes back when you pair it again.',
  blockDraftsRecoveryUnavailable: 'Some draft text could not be recovered.',
  blockDraftRecoveryProblems: {
    key: 'The key for some saved draft text is missing. This browser cannot open that text.',
    unreadable: 'Some saved draft data is unreadable. This browser cannot open that text.',
    count:
      'These drafts would exceed this page’s 32-draft limit. Keep or discard a draft, then reopen the page to recover more.',
    bytes:
      'This page has reached its draft storage size limit. Keep or discard some draft text, then reopen the page to recover more.',
  },
  dismissDraftRecoveryNotice: 'Dismiss',
  copyBlockDrafts: 'Copy draft text',
  copyDeviceBlockDrafts: 'Copy device draft text',
  blockDraftsCopied: 'Draft text copied.',
  blockDraftsCopyFailed: 'Could not copy the draft text.',
  notConnected: 'not connected',
  sendOnHold: 'Send is on hold until the connection is back.',
  pairCommand,
  reconnectFailed: 'Could not reconnect. Reopen the page to try again. Your pairing is unchanged.',
  sessionEvicted: (limit: number) =>
    `This tab was disconnected when this browser reached its limit of ${limit} Remote sessions. Your pairing is unchanged.`,
  sessionLimitTitle: 'Remote session limit reached',
  sessionLimitClose: 'Close another tab to open this one. Your pairing is unchanged.',
  sessionLimitReached: (limit: number) =>
    `This browser has reached its limit of ${limit} Remote sessions.`,
  sessionLimitCommand: 'To allow another tab, run:',
  remoteSettings: 'Open Remote settings',
  remoteCount: (count: number) => `Remote · ${count}`,
  remoteCountLabel: (count: number) =>
    count === 0
      ? 'Remote: no live sessions'
      : `Remote: ${count} live ${count === 1 ? 'session' : 'sessions'}`,
  remoteUnconfirmed: 'Remote · offline',
  /** The attention mark's word while the Remote door is down or unreadable. */
  remoteOffline: 'Remote offline',
  remoteUnconfirmedLabel: 'Remote: session count unconfirmed',
  remoteThisBrowser: 'This browser',
  remoteAddon: 'Browser add-on',
  remoteCli: 'CLI',
  remoteActivityUnknown: 'activity unknown',
  remoteActiveNow: 'active now',
  remoteJustNow: 'just now',
  remoteMinutesAgo: (minutes: number) => `${minutes} min ago`,
  remoteHoursAgo: (hours: number) => `${hours} hr ago`,
  remoteDaysAgo: (days: number) => `${days} day${days === 1 ? '' : 's'} ago`,
  remoteDeviceRow: (device: string, count: number, activity: string) =>
    `${device} · ${count} ${count === 1 ? 'session' : 'sessions'} · ${activity}`,
  remoteCouldNotConfirm: "Couldn't confirm live sessions right now.",
  remoteSnapshot: (time: string) =>
    `As of ${time} · counts live sessions; a closed tab can stay listed for about a minute.`,
  remoteSnapshotUnconfirmed: (time: string) => `As of ${time}`,

  ask: 'Ask agent',
  asks: 'Page asks',
  askOffline: 'Your machine or page connection is offline. Reconnect and review a new preview.',
  askExpired: 'This preview has expired. Create a new preview before sending.',
  askRecheck: 'Check again',
  chatEmpty: 'No messages yet',
  chatEmptyHint: 'Press @ to ask an agent, or write a comment below.',
  chatEmptyHintComment: 'Write a comment below.',
  chatToday: 'Today',
  chatRetry: 'Retry',
  askWaiting: 'Waiting for {agent}',
  askNoReply: 'No reply yet from {agent}',
  agentSent: 'Sent',
  agentActivityWorking: (elapsed: string) => `is working · ${elapsed}`,
  /** The countdown to a batched message's latest delivery, after Core's wording (#4317). */
  messageStateIn: (clock: string) => `in ${clock}`,
  /** Send now (#4136): the button, its retry after a refusal, and what it came to. */
  sendNow: 'Send now',
  sendNowTryAgain: 'Try again',
  sendNowSending: 'Sending now…',
  sendNowUnconfirmed: 'It may have been sent, delivery unconfirmed, do not resend',
  sendNowUnavailable: 'Your machine did not answer. Nothing was sent.',
  /** Remote's own refusal of a device that did not send the message: it has no Core sentence. */
  sendNowScopeDenied: 'Could not send now: only the browser that sent it can send it early',
  /** For a refusal that arrives without Core's sentence and without a code of Colab's own. */
  sendNowRefusedUnknown: 'Could not send now. It stays batched.',
  agentQueued: (elapsed: string) => `is finishing an earlier turn · ${elapsed}`,
  agentFinished: (elapsed: string) => `finished without replying · ${elapsed} ago`,
  agentActivityUnknown: "'s activity is not reported",
  askApproval: 'Waiting for approval',
  askNotDelivered: 'Not delivered',
  askPrepareStage: 'Preparation',
  askAdmissionStage: 'Admission',
  askPrepareFailed: 'The message could not be prepared, so nothing was sent. Try again.',
  askAdmissionFailed: 'Your machine did not take the message, so it was not delivered. Try again.',
  askDirectoryFailed: 'The list of agents could not be read, so nothing was sent. Try again.',
  askRecipientMissing:
    'This agent is not available now, so nothing was sent. Start the agent, or ask another one.',
  askRetryCancelled: 'The page changed first, so nothing was sent. Ask again.',
  askUnconfirmed: 'Delivery unconfirmed',
  askTrackingAbandoned: 'Tracking abandoned',
  askResultUnavailable: 'Result unavailable',
  askAbandon: 'Abandon tracking',
  askActionFailed: 'Could not update this ask. Its delivery may still be uncertain.',
  askEmpty: 'No asks on this page yet.',
  askReply: 'Agent reply',
  askDeliveryAccepted: 'Accepted by your machine.',
  askAgentLabel: 'Agent',
  askDeviceLabel: 'Asking device',
  askYou: 'You',
  askJustNow: 'Just now',
  askDetails: 'Details',
  askOperation: 'Operation',
  askEmptyReply: 'The agent returned an empty reply.',
  askAbandoned: 'Tracking abandoned. The work may still have been delivered.',
  askExpiredState: 'This ask expired before delivery.',
  askDispatching: 'Sending to your machine…',
  askObservationUnavailable: 'Could not observe agent results. Check again to resume.',
  askOperationFailed:
    'The message could not be delivered. Check that the agent is running, then ask again.',
  askFinalUnavailable: 'The agent’s answer could not be read. Reload the page to try again.',
  askScopeDenied:
    'This browser may not send to agents, so nothing was sent. Ask the owner to turn sending on for you in Remote settings.',
  askTalkNotEnabled: (device: string) =>
    `This browser can read pages but cannot send to agents. Ask the owner to enable sending for your member in Remote settings, or on the machine that runs Remote: tmt remote members sending <member-id> on. Find the member with tmt remote members and tmt remote members machines <member-id> (browser ID: ${device}).`,
  askInputInvalid: 'Remote rejected this message. Write a new message.',
  askRateLimited: 'Remote is busy. Try again later.',
  askIntentConflict: 'This operation already has a different message. Write a new message.',
  askRemoteClosed: 'Remote is closed. Reconnect before writing another message.',
  /** A Markdown table's accessible name in a comment or Chat body. */
  markdownTable: 'Table in the message',
  askSessionEnded: 'Your Remote session ended. Reconnect before writing another message.',
  askInputTooLarge: 'Remote rejected the message size. Write a shorter message.',
  askStateUnavailable: 'Remote cannot read this operation yet. Check again later.',
  askCoreUnavailable: 'The agent service is unavailable. Check again later.',
  askPreview: 'Ask agent — preview',
  askMachine: 'Your machine',
  askAgent: 'Agent',
  askMessage: 'Exact message',
  askVisible: 'Your ask and the agent’s reply are visible to everyone who can see this page.',
  askHold: 'This send waits for approval on your machine.',
  askEscaped: 'Show hidden characters',
  askAdaptation:
    "Terminal delivery may escape '!' characters; the agent still receives the exact text above.",
  askUnavailable: 'This page cannot send to agents now. Reload the page to try again.',
  askSend: 'Send',
  askRecipientPrefix: '{agent} · ',
  askClose: 'Close preview',
  agentStatus: 'Agent status',
  agentStatusRecheck: 'Recheck status',
  agentStatusPage: 'Page',
  agentStatusSession: 'Session',
  agentStatusDirectory: 'Directory',
  agentStatusAdmitted: 'Available',
  agentStatusRead: 'Read',
  agentStatusUnavailable: 'Read unavailable',
  agentStatusRefused: 'Read refused',
  agentStatusChannelUnavailable: 'Session channel unavailable',
  agentStatusEnded: 'Session ended',
  agentStatusEvicted: 'Session limit reached',
  agentStatusEmpty: 'No admitted agents in this directory.',
  agentStatusActive: 'Active',
  agentStatusLastCheck: 'Last successful check',
  agentStatusStale: 'Previous snapshot · current presence is unavailable',
  agentStatusNoRead: 'No successful directory read yet.',
  agentStatusReadOnly:
    'Read-only observations. This panel does not send messages, control an agent, reopen a session or prove delivery.',
  presenceOffline: 'Offline',
  presenceUnknown: 'Unknown',
  online: 'Online',
  offline: 'Offline',
  unknown: 'Online state unavailable',
  askPreparing: 'Preparing send…',
  askFailed: 'Could not prepare this send. Nothing was sent.',
  askHeld: 'Waiting for approval on your machine.',
  askAccepted: 'Accepted; awaiting the agent’s reply.',
  askUncertain: 'Delivery is uncertain. The work may have been delivered. Do not resend.',
  /** While the same Ask can go out again: the machine takes one operation once (#9404). */
  askUncertainAgain:
    'The agent may or may not have it. Asking again is safe: it arrives only once.',
  askRefused:
    'Your machine refused this message and gave no reason. Look at the agent’s work before you send it again.',
  askCancelled: 'The send was cancelled.',
  export: 'Export page',
  exportUnavailable: 'Export requires a verified paired page.',
  exportDiscussions:
    'Includes the comments and Ask conversations visible on this page, as of this copy.',
  exportPreparing: 'Preparing an exact copy of the verified page…',
  exportFailed:
    'Could not prepare or request this download. Already requested files may have downloaded.',
  exportReady: 'Download the files. This copy stays fixed while the live page changes.',
  exportPartial: 'Some files requested. Download the others to complete this copy.',
  exportRequested: 'All downloads requested. Check your browser downloads for the saved files.',
  exportDownload: (name: string) => `Download ${name}`,
  exportStandaloneNote:
    'page.standalone.html opens offline in any browser; parts that read other pages stay empty there. page.html stays exactly as published.',
  exportStandaloneMissing: {
    'runtime-unavailable':
      'No standalone copy: the page runtime could not be loaded. Export again to retry.',
    'runtime-unusable': 'No standalone copy: the page runtime cannot be written into an HTML file.',
    'design-unavailable':
      'No standalone copy: the page design system could not be loaded. Export again to retry.',
    'design-unusable':
      'No standalone copy: the page design system cannot be written into an HTML file.',
    'design-unknown-release':
      'No standalone copy: this page pins a design system release this TMT does not have.',
    'design-hash-mismatch':
      'No standalone copy: this page’s design system bundle does not match its pin.',
    'design-newer-runtime':
      'No standalone copy: this page needs a newer TMT to show its components.',
    'design-newer-schema':
      'No standalone copy: this page needs a newer TMT to show its components.',
    'design-draft-broken':
      'No standalone copy: this page’s design system draft does not compile. Fix it in Design.',
    'design-release-unavailable':
      'No standalone copy: the page’s design system release could not be read. Export again to retry.',
    'design-draft-unavailable':
      'No standalone copy: a page that follows a design system draft exports its copy from the browser.',
  },
  exportAttachments: 'Attachments',
  exportAttachmentRequested: 'Download requested',
  exportAttachmentState: {
    missing: 'No longer on this page',
    denied: 'You can no longer open this file',
    changed: 'The page changed while this copy was made',
    'too-large': 'Too large for this copy',
    unavailable: 'This file is unavailable',
  },
  product: 'Work',
  shellPageNotice: 'This is a dashboard. Open it from the terminal:',
  anchorMissing: 'That passage is not on this page.',
  annotationUnsent: (quote: string) => `Your comment on “${quote}” was not sent.`,
  annotationUnsentOpen: 'Open',
  related: {
    heading: 'Related',
    count: (n: number) => (n === 1 ? '1 page' : `${n} pages`),
    all: (n: number) => `All ${n} related pages`,
    kind: {
      parent: 'Parent',
      child: 'Sub-page',
      chat: 'Chat',
      comment: 'Comment',
      link: 'Page link',
    },
  },
  pageHierarchy: {
    parentLabel: 'Parent ·',
    back: (title: string) => `Back to ${title}`,
    siblings: (title: string, count: number) =>
      `${title} · ${count === 1 ? '1 sub-page' : `${count} sub-pages`}`,
    thisPage: (title: string) => `${title} (this page)`,
    subpages: (count: number) => (count === 1 ? '1 sub-page' : `${count} sub-pages`),
  },
  /** Sections are progress (#6619). */
  sections: {
    count: (done: number, total: number) => `${done}/${total}`,
    summary: (done: number, total: number) => `${done}/${total} sections done`,
    outlineSummary: (done: number, total: number) => `${done}/${total} done`,
    /** The outline's waiting questions (#6997): the panel's line and a section's chip. */
    questionsWaiting: (count: number) =>
      count === 1 ? '1 question waits on you' : `${count} questions wait on you`,
    questionChip: (count: number) => `? ${count}`,
    summaryLabel: (done: number, total: number) =>
      `${done} of ${total} ${total === 1 ? 'section' : 'sections'} done`,
    stuck: (word: string, title: string) => `${word}: stuck at the section “${title}”.`,
    state: {
      done: 'Done',
      blocked: 'Blocked',
      'needs-you': 'Needs you',
      'waiting-ci': waitingOnPr,
      'waiting-release': 'Waiting for release',
      working: 'In progress',
      'not-started': 'Not started',
      unchecked: 'Not checked yet',
    },
    notProgress: 'Not progress',
    automatic: 'Count automatically',
  },
  /** An H2 marked as a topic, the page's big ticket (#7243). */
  topic: {
    chip: 'Topic',
    archived: (at: number) =>
      `Archived ${new Date(at).toLocaleDateString('en-US', { month: 'short', day: 'numeric' })}`,
    menu: 'Topic actions',
    copyLink: (code: string) => `Copy link to ${code}`,
    copyReference: (code: string) => `Copy reference for ${code}`,
    referenceCopied: 'Topic reference copied',
    mark: 'Mark as topic',
    unmark: 'Remove topic',
    toHeading: 'Turn into a heading',
    marked: 'Marked as topic',
  },
  teamWorkPage: {
    item: 'Set as team Work page…',
    title: 'Team Work page',
    name: 'Team name',
    invalid: 'Use 1–64 lowercase letters, digits or hyphens. Start and end with a letter or digit.',
    taken: 'This team already has a Work page.',
    failed: 'The team could not be saved. Check the page and try again.',
    save: 'Save team',
    clear: 'Clear team',
    layout: 'Layout',
    blocks: 'Blocks',
    html: 'HTML page',
    optional: 'Team (optional)',
    free: 'Free.',
    parent: 'Parent Work page',
    none: 'None (top level)',
    owner: 'Owner agent (optional)',
    noOwner: 'None',
    open: (title: string) => 'Open ' + title,
    page: (title: string) => 'Page: ' + title,
    checking: 'Checking team pages…',
    unavailable: 'Team pages could not be loaded. Reopen the dialog to try again.',
    partial:
      'Page created, but the parent link could not be confirmed. Open the page to check its parent.',
    moveFailed: 'Team details saved. Check the parent on the page before trying again.',
    htmlNote:
      'This is an HTML page. Needs you appears only on block pages. The team still appears in the tree.',
  },
  workBand: {
    ignoreMatch: 'Ignore',
    ignoredMatch: 'Ignored',
    restoreMatch: 'Restore',
    bindingFailed: 'Could not update the title match.',
    titleDiscovery: {
      unconfigured: 'Set a project repository to find PRs by work number.',
      unknown: 'Title matches unknown.',
      partial: 'Partial title matches.',
      complete: '',
    },
    titleMatch: (number: string) => `Matched by title: ${number}`,
    label: 'Work on this page',
    stateUnavailable: 'State unavailable',
    expandPanel: 'Expand work panel',
    collapsePanel: 'Collapse work panel',
    unknown: 'Unknown',
    unknownPage: 'Unknown page',
    subpages: 'Sub-pages',
    pageState: 'Page state',
    manualPageState: 'Manual page state…',
    priorityHigh: 'Priority high',
    priorityLow: 'Priority low',
    priorityHighChip: '↑ High',
    priorityLowChip: 'Low',
    blockedNote: (reason: string) => `Blocked · ${reason}`,
    nextNote: (next: string) => `Next · ${next}`,
    lastActivity: (age: string) => `Last activity ${age.toLowerCase()}`,
    factAge: (age: string) => `Observed ${age.toLowerCase()}`,
    statusDetails: (status: string) => `${status}, show status details`,
    statusUnavailable: 'Status facts are unavailable.',
    checkingStatus: 'Checking…',
    releasedIn: (tag: string) => `Released in ${tag}`,
    checksUnavailable: 'CI unavailable',
    pullState: { open: 'Open', merged: 'Merged', closed: 'Closed' },
    activityState: {
      unknown: 'Unknown',
      working: 'Working',
      idle: 'Idle',
      waiting: 'Waiting',
      ended: 'Ended',
    },
    statusReason: {
      done: 'All to-dos are checked and every linked PR is released.',
      blocked: (reason?: string) => (reason ? `Blocked: ${reason}` : 'Work is blocked.'),
      'needs-you': 'A question, reading or review needs your attention.',
      'waiting-ci': (pr?: string) => (pr ? `PR #${pr} is open.` : 'A linked PR is open.'),
      'waiting-release': (pr?: string) =>
        pr
          ? `PR #${pr} is merged but not in a release yet.`
          : 'A linked PR is merged but not in a release yet.',
      working: 'The page owner is working.',
      'possibly-stalled': 'The page owner has not shown recent activity.',
      discussing: 'No active work or pending PR is known.',
      unknown: 'No status facts yet.',
    },
    checks: {
      SUCCESS: 'CI passed',
      FAILURE: 'CI failed',
      PENDING: 'CI pending',
      ERROR: 'CI error',
      EXPECTED: 'CI expected',
    },
    waitingForCi: 'Waiting for CI',
    waitingToMerge: 'Waiting to merge',
    openChecksPassed: (pr: string) => `PR #${pr} is open and its checks passed.`,
    openChecksFailed: (pr: string) => `PR #${pr} has failed checks.`,
    computedState: {
      done: 'Done',
      blocked: 'Blocked',
      'needs-you': 'Needs you',
      'waiting-ci': waitingOnPr,
      'waiting-release': 'Waiting for release',
      working: 'In progress',
      'possibly-stalled': 'Possibly stalled',
      discussing: 'Discussing',
      unknown: 'Status unknown',
    },
    savingState: 'Saving state…',
    taskState: {
      todo: 'To do',
      'in-progress': 'In progress',
      blocked: 'Blocked',
      'in-review': 'In review',
      done: 'Done',
    },
    progress: (done: number, total: number) => `${done} of ${total} done`,
    progressShort: (done: number, total: number) => `${done}/${total}`,
    rowProgress: (done: number, total: number) => `${done} of ${total}`,
    noProgress: '—',
    noSubpages: 'No sub-pages yet',
    addSubpage: 'Add a sub-page',
    putUnder: 'Put under a page…',
    add: 'Add',
    expandRow: (title: string) => `Expand ${title}`,
    collapseRow: (title: string) => `Collapse ${title}`,
    rowState: (title: string) => `State of ${title}`,
    more: (title: string) => `More for ${title}`,
    open: 'Open',
    detach: 'Detach',
    addTitle: (title: string) => `Add a sub-page to “${title}”`,
    addDescription: 'Search a page to attach, or create one with this name.',
    moveTitle: (title: string) => `Put “${title}” under a page`,
    moveDescription: 'Choose the page that will contain this page.',
    nowUnder: (path: string) => `Now under: ${path}`,
    moveFailed: (title: string) =>
      `This page is now at the top level. Could not put it under “${title}”.`,
    moveNotMoved: 'Not moved',
    moveUnconfirmed: 'Move unconfirmed',
    moveUnknown: 'The move could not be confirmed. Check the page list before trying again.',
    retry: 'Retry',
    search: 'Search pages',
    pages: 'Pages',
    create: (query: string) => `Create “${query}” as a new sub-page`,
    cancel: 'Cancel',
    noMatch: 'No page matches.',
    pageListUnavailable: 'Page list unavailable.',
    refusedSelf: 'This page',
    refusedAttached: (parent?: string) =>
      parent ? `Already under ${parent}` : 'Already under another page',
    refusedLoop: 'Would loop: it is above this page',
    attachUnknown: 'The result is unknown. Check the sub-pages before trying again.',
    madeNotLinked: (title: string) =>
      `“${title}” was made, but it was not attached. Choose it below to attach it.`,
  },
  shellPage: {
    summary: 'Summary',
    glance: 'Your pages, at a glance.',
    selectedPage: 'Selected page',
    loading: 'Loading pages…',
    pagesUnavailable: 'The page list is unavailable, so titles are not shown.',
    empty: 'Nothing is here yet.',
    notShown: 'This dashboard has no content that can be shown.',
    /** The greeting names the local time of day and the number waiting, with one to nine spelled out. */
    greeting: (part: 'morning' | 'afternoon' | 'evening', waiting: number, spelled: string) =>
      `Good ${part}. ${
        waiting === 0
          ? 'Nothing needs you.'
          : waiting === 1
            ? 'One thing needs you.'
            : `${spelled[0].toUpperCase()}${spelled.slice(1)} things need you.`
      }`,
    noSummary: 'Nothing has changed since the last update.',
    counts: 'Overview',
    waitingCount: 'Needs you',
    progressCount: 'In progress',
    todayCount: 'Updated today',
    chapters: 'Pages',
    audience: (audience: string) => `For ${audience}`,
    needKind: {
      review: 'To confirm',
      question: 'Question for you',
      reading: 'To read',
    },
    moreWaiting: (count: number) => `${count} more waiting`,
    openToDecide: 'Open to decide →',
    openFullPage: 'Open the full page →',
    decideHere: 'Decide here',
    backToSummary: '← Summary',
    openPassage: 'Open the passage →',
    openOnPage: 'Open on the page →',
    panelNeeds: 'Waiting for you on this page',
    panelNothing: 'Nothing on this page needs you right now.',
    loadingPassage: 'Loading…',
    latest: 'Latest',
    earlier: (count: number) => `Earlier · ${count} ${count === 1 ? 'page' : 'pages'}`,
    cannotShow: (count: number) =>
      count === 1 ? "1 page can't be shown" : `${count} pages can't be shown`,
    changedSince: (count: number) =>
      `${count} ${count === 1 ? 'page' : 'pages'} changed since this summary`,
  },
  shellCommandCopied: 'Copied.',
  shellCommandCopyFailed: 'Clipboard unavailable. Select and copy the displayed command.',
  local: 'Local preview',
  mountedNote: 'Connected through your paired Remote session.',
  registering: 'Opening your paired space…',
  registrationFailed: 'Could not open this paired space. Reload to retry.',
  registrationRetry:
    'Could not open this paired space. This device may have made too many requests. Keep this tab open. Colab will try again in one minute.',
  clockTitle: 'Check the clock',
  /** `ahead` is how far this device's clock is ahead of the machine's, in milliseconds. */
  clockBody: (ahead: number) =>
    `This device’s clock is ${timeSpan(Math.abs(ahead))} ${ahead < 0 ? 'behind' : 'ahead of'} the clock of the machine that runs Remote. They may differ by one minute at most. Set the time to automatic on both, and this page opens on its own.`,
  deviceKeysLost:
    'This browser did not keep the key of this device, so it can no longer open your pages. Your pages are safe.',
  deviceKeysRemove: 'On the machine that runs Remote, first remove this device:',
  deviceKeysPairAgain: 'Then pair this browser again:',
  deviceKeysUnkept:
    'This browser cannot keep the key that opens your pages. Pair a current version of Chrome, Edge or Firefox instead.',
  pinMismatch:
    'This address does not match the pinned space. Return to the original space address.',
  noWraps: 'This device has no verified page key yet. The page remains blocked.',
  save: 'Save source',
  /** The New design system dialog, after creation, while Design opens the new system (#7952). */
  designSystemDialog: { opening: 'Opening the design system…' },
  taskCheckbox: {
    location: (ordinal: number) => `Checkbox ${ordinal + 1} on this page`,
    check: { title: 'Check saved checkbox?', save: 'Check and save' },
    uncheck: { title: 'Uncheck saved checkbox?', save: 'Uncheck and save' },
    close: 'Close checkbox confirmation',
    stale:
      'The page changed before the save. This checkbox was not saved. The page shows the latest saved state.',
  },
  /** Why a save was refused, where the serve's own text is not for a person. */
  saveRefusals: {
    COLAB_INVALID:
      'The page did not accept it. Reload the page and make the change again. If that fails too, ask an agent to make it.',
    COLAB_BLOCK_NOT_FOUND:
      'That block was deleted meanwhile. Reload the page to see it as it is now.',
    COLAB_CAPACITY:
      'The page has no room for it. Delete what the page no longer needs, or continue in a new page.',
    COLAB_DENIED:
      'This browser may not change the page now. Reload the page. If that does not help, pair this browser again.',
    COLAB_PAGE_INACTIVE:
      'The page is archived or deleted. An archived page can be restored from Archived.',
    COLAB_UNAVAILABLE: 'Colab could not take it. Try again in a moment.',
  },
  editFailed:
    'The edit was not saved. Reopen the page to review the latest source before trying again.',
  saveTooLarge: (size: number, limit: number) =>
    `The source is ${formatBytes(size)}, over the ${formatBytes(limit)} one page can hold. Shorten it, then save again.`,
  linkEditTooLarge: (size: number, limit: number) =>
    `The edit is ${formatBytes(size)}, over the ${formatBytes(limit)} a link can send. Shorten it and save again.`,
  linkEditRaced:
    'Someone else using this link sent an edit at the same moment, so yours was not sent. Your draft is kept; save again.',
  linkEditWaiting:
    "Your edit was sent and is waiting for the owner's Work to apply it. Your draft is kept.",
  linkEditChanged:
    'The page changed before your edit was applied, so part of it may be missing. Your draft is kept: copy it, reload, and add what is missing.',
  saveStale:
    'The page changed while you were editing, so nothing was saved. Copy your changes, reload to get the latest source, then apply them again.',
  saveMerged: 'Saved. Your edit was merged with a change made elsewhere.',
  saveConflict: (excerpt: string, line: number) =>
    `Nothing was saved. Your edit ${where(excerpt, line)} conflicts with a change made elsewhere. Your draft is kept. Copy it, reload for the latest source, then apply that part again.`,
  saveConflicts: (count: number, excerpt: string, line: number) =>
    `Nothing was saved. ${count} of your edits conflict with changes made elsewhere, the first ${where(excerpt, line)}. Your draft is kept. Copy it, reload for the latest source, then apply those parts again.`,
  saveCopyDraft: 'Copy draft',
  saveDraftCopied: 'Draft copied.',
  saveDraftNotCopied: 'Could not copy. Select the text and copy it yourself.',
  saveNotSaved: 'Not saved',
  saveUnconfirmed: 'Unconfirmed',
  saveNotApplied: 'The save did not reach the page, so nothing changed. Save again.',
  pageSize: {
    heading: 'Page size',
    full: (percent: number) => `${FAILED_MARK} Full · ${Math.min(percent, 100)}%`,
    nearlyFull: (percent: number) => `◆ Nearly full · ${percent}%`,
    percentFull: (percent: number) => `${percent}% full`,
    changes: 'Changes',
    recentData: 'Recent data',
    storedSize: 'Stored size',
    of: (used: string, limit: string) => `${used} of ${limit}`,
    otherDevices: (count: number) =>
      count === 1
        ? '1 change is on another device. Only that device can combine it.'
        : `${count} changes are on other devices. Only those devices can combine them.`,
    compact: 'Compact page',
    compacting: 'Compacting…',
    export: 'Export page',
    cannotFree: 'Combining cannot free more room. Export this page and continue in a new one.',
    noticeNearly: 'Nearly full',
    noticeFull: 'Full',
    noticeUsed: (percent: number) => `${percent}% of this page's room is used.`,
    noticeCannotFree: 'Combining cannot free more room.',
    combined: (merged: number, after: number, before: number) =>
      `Combined ${merged} ${merged === 1 ? 'change' : 'changes'} into one. Content is unchanged. Now ${after}% full, was ${before}%.`,
    combinedStillHigh: (after: number) =>
      `Combined, but this page is still ${after}% full. Combining keeps every change, so it frees no more room. Export this page and continue in a new one.`,
    nothingToCombine: 'Nothing to combine on this device.',
    failed: 'Could not combine this page. Nothing was changed. Try again.',
    saveFullTail: 'This page is full. Compact it, then save again.',
    preview: (page: string) =>
      `The owner can preview history recovery with tmt colab page reclaim ${page} --dry-run.`,
    saveFullBudget: 'This page is full.',
    saveFullReader: 'An editor must compact this page.',
    compactedSaveAgain: 'Save again to keep your edit.',
    stateCompacted: 'Compacted',
  },
  saveUnknown: (operationId: string) =>
    `The connection dropped before the save was confirmed. Copy your changes, then reload to see whether they were saved. Reference: ${operationId}`,
  reload: 'Reload',
  /** A dialog whose code is not here yet, or cannot be loaded. */
  lateDialog: {
    loadingTitle: 'Opening…',
    loading: 'Loading this dialog.',
    failedTitle: 'This could not be opened',
    failed:
      'Its files could not be loaded. Work may have been updated since you opened this page. Close this to finish what you are writing, then reload the page.',
  },
  updated: 'Work has been updated.',
  /** One sentence in three parts so the command can be shown as code. */
  serveOlder: {
    lead: (installed: string, running: string) =>
      `Work ${installed} is installed, but ${running} is still running.`,
    restart: 'Run',
    command: 'tmt colab stop',
    between: ', then',
    next: 'tmt colab serve --background',
  },
  pageStoreStopped: {
    lead: 'Colab stopped using the page store for new pages, because something in it was wrong.',
    restart: 'Run',
    command: 'tmt colab settings',
    tail: 'to see what.',
  },
  pages: 'Pages',
  shared: 'Shared',
  archived: 'Archived',
  shortcuts: {
    manage: 'Manage shortcuts',
    manageAction: 'Manage',
    manageReadOnly: 'Read-only access',
    manageNeedsSpace: 'Shortcuts need a space',
    /** The side menu's group and its trailing add row. */
    group: 'Shortcuts',
    addRow: 'New shortcut',
    edit: 'Edit shortcut',
    editRow: (name: string) => `Edit ${name}`,
    deleteRow: (name: string) => `Delete ${name}`,
    saveAs: 'Save as shortcut',
    shortcut: 'Shortcut',
    removeShortcut: (name: string) => `Remove shortcut ${name}`,
    saveNote: 'It appears under Shortcuts in the sidebar. Change it later with Manage.',
    pageCount: (count: number) => `${count} ${count === 1 ? 'page' : 'pages'}`,
    savedList: 'Saved shortcuts',
    empty: 'No shortcuts yet.',
    create: 'New shortcut',
    drag: 'Drag to reorder',
    backToList: 'Back to shortcuts',
    filter: 'Filter',
    removeCondition: (name: string) => `Remove ${name}`,
    name: 'Name',
    allProjects: 'None selected means every project.',
    also: 'Also',
    matchesPreview: (titles: string[]) =>
      `Matches ${titles.length} ${titles.length === 1 ? 'page' : 'pages'}${titles.length ? `: ${titles.join(', ')}` : ''}`,
    pageState: 'Page state',
    projectGroup: 'Project',
    anyState: 'Any state',
    any: 'Any',
    stateLabel: (value: string) => `Page state: ${value}`,
    needsMe: 'Needs me',
    includeArchived: 'Include archived',
    search: (value: string) => `Search: ${value}`,
    creators: (value: string) => `Creators: ${value}`,
    sort: (value: string) => `Sort: ${value}`,
    stage: (value: string) => `Stage tab: ${value}`,
    archivedOnly: 'Archived-only tab',
    project: (value: string) => `project: ${value}`,
    state: (value: string) => `State: ${value}`,
    summaryState: (value: string) => `stage: ${value}`,
    filterState: (value: string) => `state:${value}`,
    readFailed: 'Saved shortcuts could not be read. Existing data has been kept.',
    saveFailed: 'Shortcut changes could not be saved on this machine. Your draft has been kept.',
    operationFailed: 'Shortcut changes could not be saved on this machine.',
    projectLimit:
      'Save supports up to eight project filters. Reduce the project filters before saving.',
    nameErrors: {
      empty: 'Enter a name.',
      form: 'Use up to 80 characters without control characters.',
    },
  },
  askTodo: {
    added: 'Added as a to-do',
    state: {
      done: 'Done',
      answered: 'Answered',
      'in-progress': 'In progress',
      open: 'Open',
    },
  },
  /** A page under a team's Work page joins that page's one Chat (#7314). */
  teamChat: {
    joined: (team: string, page: string) =>
      `This is ${team}'s Chat, on ${page}. Everyone who can see that page sees it, and each turn says it was said here.`,
    opening: (team: string) => `Opening ${team}'s Chat…`,
    stayed: (team: string) =>
      `${team}'s Work page could not be opened for you, so this Chat stays on this page.`,
    saidOn: 'Said on',
  },
  /** The multi-level team tree on Work home (#7314). */
  teamWork: {
    view: 'Team',
    /** The capsule menu's team tree (#7522). */
    menu: {
      openTab: 'Open in new tab',
      openPages: 'Open pages',
      tabOrder: {
        up: 'Move up',
        down: 'Move down',
        actions: (title: string) => `Move ${title}`,
        moved: (title: string, place: number, count: number) =>
          `${title}: tab ${place} of ${count}.`,
      },
      unlistedPage: 'Unknown page',
      row: 'Teams',
      filter: 'Filter teams and agents',
      add: 'New team page',
      empty: 'No page holds a team yet',
      more: 'More rows are in the Team view',
    },
    lead: (members: number) => `leads ${members}`,
    needsYou: (count: number) => `Needs you ${count}`,
    waitingCard: 'Waiting on you',
    progressCard: 'Overall progress',
    updatedCard: 'Updated today',
    questions: (count: number) => `${count} ${count === 1 ? 'question' : 'questions'}`,
    pagesCount: (count: number) => `${count} ${count === 1 ? 'page' : 'pages'}`,
    direct: (count: number) => `Reporting to you ${count}`,
    expandHint: 'Expand a row for the next level',
    expand: (name: string) => `Show ${name}'s team`,
    collapse: (name: string) => `Hide ${name}'s team`,
    open: (name: string) => `Open ${name}'s Work page`,
    openTodos: (name: string) => `Open ${name}'s to-dos`,
    progress: (done: number, total: number) => `${done} of ${total} done`,
    otherPages: 'Other pages',
    noTeams: 'No team Work pages yet.',
  },
  workHome: {
    homeTab: 'Work',
    views: 'Work views',
    overviewTab: 'Overview',
    todosTab: 'To-dos',
    listTab: 'List',
    highPriorityBadge: 'High',
    /** An open to-do whose Ask was answered and handled: its next step reads this. */
    answered: 'Answered',
    statusDetails: (item: string) => `${item}, show status details`,
    statusReading: 'Reading the latest status…',
    title: 'Work',
    emptySpace: 'No pages yet.',
    view: 'Work view',
    needsHeading: 'Needs you',
    waitingQuestions: (count: number) => `${count} questions`,
    waitingPrompt: (asker: string, prompt: string) => `${asker} asks: ${prompt}`,
    progressHeading: 'In progress',
    pinnedHeading: 'Pinned',
    updatedHeading: 'Recently updated',
    pagesOnly: 'Pages only',
    todosOnly: 'To-dos only',
    inProgressPages: 'Pages in progress',
    needsYouPages: 'Pages waiting on you',
    blockedPages: 'Blocked pages',
    donePages: 'Pages done in 7 days',
    projectCount: (open: number, waiting: number) =>
      `${open} ${open === 1 ? 'page' : 'pages'} · ${waiting} waiting on you`,
    byAttention: 'Sorted by attention',
    todoCounts: (open: number, waiting: number) => `${open} open · ${waiting} waiting on you`,
    todoEligibility: 'Shows open numbered to-dos that are assigned or waiting on you.',
    todosOmitted: 'Some pages have more to-dos than Work can show. Open the page to see them.',
    noTodos: 'No to-dos to show for this project selection.',
    noPages: 'No pages match this selection.',
    waitingOnYou: (count: number) =>
      `${count} ${count === 1 ? 'item needs' : 'items need'} your attention`,
    progressUnavailable: 'Progress unavailable',
    subpageProgress: (done: number, total: number) => `${done} of ${total} sub-pages done`,
    projectOrder: 'Project order',
    backToHome: 'Back to Work',
    projectFilter: 'Project',
    all: 'All',
    now: 'Now',
    order: {
      next: 'Next',
      rest: 'No preference',
      nextHint: 'Drag to reorder; an agent takes item 1 when it finishes.',
      restHint: 'Agents and leads decide; drag up to rank it.',
      emptyNext: 'No ranked items',
      empty: 'No items',
      notify: 'Notify',
      recipients: 'Recipients',
      talkDenied:
        'This browser is not allowed to send to agents. Turn sending on in Remote settings, or pair with talk.',
      send: 'Send',
      quote: (project: string) =>
        `The work order for ${project} has changed. Please arrange your work in the current order.`,
      changed: (count: number) => `${count} ${count === 1 ? 'item' : 'items'} changed`,
      more: (title: string) => `More actions for ${title}`,
      results: {
        accepted: 'Sent',
        held: 'Held for approval',
        uncertain: 'Delivery unconfirmed: try again',
        refused: 'Not sent: try again',
        notAllowed: 'Not allowed',
        cancelled: 'Not sent: try again',
      },
      recipientsFailed: 'The agents could not be read, so nothing was sent. Try again.',
      loadFailed: 'Could not load the project order.',
      conflict: 'The order changed on another device. Review it and try again.',
      removed: (title: string) => `${title} removed from Next.`,
      moved: (title: string, rank: number) => `${title} moved to position ${rank}.`,
      saveFailed: 'Could not save the project order. Try again.',
      assignFailed: (title: string) => `Could not assign ${title}.`,
      drag: (title: string) => `Drag ${title}`,
      agentsFailed: 'The agents could not be read. Try again.',
      assign: 'Assign',
      reassign: 'Reassign',
      assignItem: (title: string) => `Assign ${title}`,
      up: 'Move up',
      down: 'Move down',
      remove: 'Remove from Next',
      add: 'Add to Next',
    },
    status: {
      working: 'In progress',
      waiting: 'Waiting for CI or release',
      'needs-you': 'Needs you',
      blocked: 'Blocked',
      'possibly-stalled': 'Possibly stalled',
      discussing: 'Discussing',
      unchecked: 'Not checked yet',
    },
    showStatus: (status: string) => `Show only ${status}`,
    showAll: 'Show every status',
    done: 'Done',
    periods: { today: 'Today', week: '7 days', month: '30 days' },
    period: 'Period',
    doneTotal: (previous: number, period: 'today' | 'week' | 'month') =>
      `done · ${previous} the ${period === 'today' ? 'day' : period === 'week' ? '7 days' : '30 days'} before`,
    doneCell: (label: string, count: number) => `${label}: ${count} done`,
    today: 'Today',
    projects: 'Projects',
    noProject: 'No project',
    showMore: (count: number) => `Show ${count} more`,
    showFewer: 'Show fewer',
    recent: 'Recently done',
    recentCount: (count: number) => `${count} today`,
    recentIn: (label: string) => `Done on ${label}`,
    clearDay: 'Every day',
    nothingDone: 'Nothing done yet. Times start when the list first sees work done.',
    empty: 'No work yet. A page is a piece of work: start one.',
    newPage: 'New page',
  },
  pageList: {
    heroBody: 'Pages, decisions and conversations with your agents.',
    pinnedPages: 'Pinned pages',
    projectScopes: 'Project scopes',
    allProjects: 'All projects',
    scopeTo: (name: string) => `Scope to ${name}`,
    titleColumn: 'Title',
    updatedColumn: 'Updated',
    selectAllPages: 'Select all matching pages',
    stageColumn: 'Stage',
    authorColumn: 'Author',
    accessColumn: 'Access',
    searchLabel: 'Search pages',
    searchPlaceholder: 'Search pages…',
    sort: 'Sort',
    sortOptions: { updated: 'Recently updated', title: 'Title' },
    views: 'Page views',
    tabInProgress: 'In progress',
    tabDiscussion: 'Discussion',
    tabDone: 'Done',
    tabAll: 'All',
    tabNeedsYou: 'Needs you',
    tabNeedsYouWaiting: 'waiting',
    newPage: 'New page',
    newPageTitle: 'New page',
    newPageClose: 'Close',
    newPageHint: 'Return to your TMT workspace after creating the page.',
    newPageBody: 'Pages are created on your machine. Run this in a terminal there:',
    newPageCommand: 'tmt colab page create --title "Notes"',
    /** The list's count line: how many rows are drawn of how many match. */
    showing: (shown: number, total: number) =>
      shown < total
        ? `Showing ${shown} of ${total}`
        : `${total} ${total === 1 ? 'page' : 'pages'} in this view`,
    ownerAccess: 'Owner space · Access shown per page',
    viewerAccess: 'Access shown per page',
    tabArchived: 'Archived',
    /** The stage names the `stage:` search token takes, with their tab labels. */
    stageNames: {
      'in-progress': 'In progress',
      discussion: 'Discussion',
      done: 'Done',
      all: 'All',
    },
    /** An empty In progress tab says why and offers the way out in one line; no tab opens by itself. */
    noInProgress: {
      before: 'Nothing in progress. Pages without sub-pages are under ',
      discussion: 'Discussion',
      between: '; ',
      all: 'All',
      after: ' lists every page.',
    },
    noDiscussion: 'No pages in discussion.',
    noDone: 'Nothing done yet.',
    noStageInProject: {
      'in-progress': (name: string) => `Nothing in progress in ${name}.`,
      discussion: (name: string) => `No pages in discussion in ${name}.`,
      done: (name: string) => `Nothing done in ${name}.`,
    },
    /** A stage tab with no page while some pages have not reported their sub-pages yet. */
    readingDetails: 'Reading page details…',
    subpagesDone: (done: number, total: number) => `${done} of ${total} sub-pages done`,
    /** The Progress column's count beside its bar (#7113): which kind it counts, in short. */
    progressCount: { subpages: 'sub-pages', todos: 'to-dos' },
    todosDone: (done: number, total: number) => `${done} of ${total} to-dos done`,
    manageProjects: 'Manage projects',
    projects: 'Projects',
    /** The project filter's ⋯ entry that opens Manage projects, where every project is. */
    allProjectsItem: 'All projects…',
    projectActions: 'Project actions',
    scopeLabel: 'Project',
    allPages: 'All pages',
    noPagesInProject: (name: string) => `No pages in ${name} yet.`,
    newProject: 'New project',
    filters: 'Filters',
    needsYou: 'Needs you',
    needsYouFilter: (count: number) => `Needs you, ${count} ${count === 1 ? 'page' : 'pages'}`,
    removeFilter: (name: string) => `Remove project filter ${name}`,
    removeAuthorFilter: (name: string) => `Remove author filter ${name}`,
    byAuthor: (name: string) => `by ${name}`,
    commentCount: (count: number) => `${count} ${count === 1 ? 'comment' : 'comments'}`,
    /** The mark means a shared pending item awaits the owner; the word is part of the mark. */
    waitingForYou: 'Needs you',
    /** A row whose status needs its PR or owner facts, read only on the open page (#6474). */
    notCheckedYet: 'Not checked yet',
    projectsFor: (title: string) => `Projects for ${title}`,
    newProjectItem: 'New project…',
    noMatch: 'No pages match.',
    clearFilters: 'Clear filters',
    noActive: 'No active pages.',
    noArchived: 'No archived pages.',
    noArchivedInProject: (name: string) => `No archived pages in ${name}.`,
    nameField: 'Project name',
    pagesField: 'Initial pages',
    create: 'Create project',
    cancel: 'Cancel',
    rename: 'Rename',
    merge: 'Merge',
    save: 'Save',
    remove: 'Delete',
    retry: 'Retry',
    noProjects: 'No projects yet.',
    newProjectHint: 'Create an empty project, or select its first pages.',
    manageProjectsHint: 'Keep related pages together.',
    renameProjectTitle: 'Rename project',
    deleteProjectTitle: (name: string) => `Delete project ${name}?`,
    projectNamePlaceholder: 'e.g. research',
    activeProjectCount: (active: number, archived: number) =>
      `${active} active ${active === 1 ? 'page' : 'pages'}${archived ? ` · ${archived} archived` : ''}`,
    renameConfirm: (from: string, to: string, count: number, archived: number) =>
      `Rename ${from} to ${to} on ${count} ${count === 1 ? 'page' : 'pages'}${
        archived ? ` (${archived} archived)` : ''
      }.`,
    mergeConfirm: (from: string, to: string, count: number) =>
      `A project named ${to} already exists. Merge ${from} into ${to}? ${count} ${
        count === 1 ? 'page moves' : 'pages move'
      }; nothing is deleted.`,
    removeConfirm: (name: string, count: number, archived: number) =>
      `Delete the project ${name}, now on ${count} ${count === 1 ? 'page' : 'pages'}${
        archived ? ` (${archived} archived)` : ''
      }. The pages stay.`,
    openInNewTab: (title: string) => `Open ${title} in a new tab`,
    archivePage: (title: string) => `Archive ${title}`,
    selectPage: (title: string) => `Select ${title}`,
    bulkActions: 'Bulk actions',
    selectedCount: (count: number) => `${count} ${count === 1 ? 'page' : 'pages'} selected`,
    addToProject: 'Add to project',
    removeFromProject: 'Remove from project',
    archiveSelected: 'Archive…',
    deleteSelected: 'Delete…',
    clearSelection: 'Clear selection',
    clearSelectionShort: 'Clear · Esc',
    clearSelectionPhone: 'Clear',
    selectedShort: (count: number) => `${count} selected`,
    actionsMenu: 'Actions',
    confirmArchiveMany: (count: number) => `Archive ${count} pages?`,
    confirmDeleteMany: (count: number) => `Delete ${count} pages?`,
    confirmArchiveManyBody:
      'Archived pages stay readable, but nobody can edit them. You can restore them from Archived.',
    confirmRestoreMany: (count: number) => `Restore ${count} pages?`,
    confirmRestoreManyBody:
      'These pages return to your active list and can be edited again. Their expiry starts over from today.',
    confirmDeleteManyBody:
      'The pages, their comments and their attachments are deleted. This cannot be undone.',
    moreTitles: (count: number) => `and ${count} more`,
    archivedMany: (count: number) => `Archived ${count} pages.`,
    restoredMany: (count: number) => `Restored ${count} pages.`,
    deletedMany: (count: number) => `Deleted ${count} pages.`,
    awaitingMany: (count: number) =>
      `Your machine accepted ${count} of the changes, but ${count === 1 ? 'it is' : 'they are'} not confirmed yet. Open Manage page to check ${count === 1 ? 'it' : 'them'} again.`,
    partial: (done: number, total: number, title: string, reason: string) =>
      `Updated ${done} of ${total} pages. “${title}” was not changed: ${reason}`,
    addedToProject: (name: string, count: number) =>
      `Added ${count} ${count === 1 ? 'page' : 'pages'} to ${name}.`,
    removedFromProject: (name: string, count: number) =>
      `Removed ${count} ${count === 1 ? 'page' : 'pages'} from ${name}.`,
    skippedFull: (count: number) =>
      `${count} ${count === 1 ? 'page is' : 'pages are'} in 8 projects already and ${
        count === 1 ? 'was' : 'were'
      } skipped.`,
    nothingToChange: 'Nothing to change.',
    pinPage: (title: string) => `Pin ${title} to the top`,
    unpinPage: (title: string) => `Unpin ${title}`,
    pinned: (title: string) => `Pinned “${title}”.`,
    unpinned: (title: string) => `Unpinned “${title}”.`,
    pinItem: 'Pin to top',
    unpinItem: 'Unpin',
    /** Told under the control that was refused. */
    pinFull: 'At most 20 pages can be pinned. Unpin one first.',
    pinNoticeClose: 'Close',
    pinFailures: {
      DENIED: 'This device is not allowed to pin pages. Reopen your paired session.',
      EXPIRED: 'The request expired. Try again.',
      INVALID: 'An archived page cannot be pinned, so nothing was changed. Restore the page first.',
      UNAVAILABLE: 'Your machine cannot do this now. Nothing was changed. Try again in a moment.',
      UNKNOWN: 'The result is unknown: the pin may have changed. Reload the list to see.',
    },
    archiveItem: 'Archive…',
    operationFailed: 'Change not confirmed',
    archiveState: 'Archived',
    operationState: 'Page updated',
    restoreItem: 'Restore…',
    deleteItem: 'Delete…',
    confirmArchiveTitle: (title: string) => `Archive “${title}”?`,
    confirmArchive:
      'An archived page stays readable, but nobody can edit it. You can restore it from Archived.',
    restorePage: (title: string) => `Restore “${title}”`,
    confirmRestoreTitle: (title: string) => `Restore “${title}”?`,
    confirmRestore:
      'This page returns to your active list and can be edited again. Its expiry starts over from today.',
    confirmDeleteTitle: (title: string) => `Delete “${title}”?`,
    confirmDelete: 'The page, its comments and its attachments are deleted. This cannot be undone.',
    topicsStay: (count: number | undefined) =>
      count === undefined
        ? 'Archived topics stay. You find them under Archived.'
        : count === 1
          ? '1 archived topic stays. You find it under Archived.'
          : `${count} archived topics stay. You find them under Archived.`,
    archiveButton: 'Archive page',
    archiveButtonMany: 'Archive pages',
    restoreButton: 'Restore page',
    restoreButtonMany: 'Restore pages',
    deleteButtonMany: 'Delete pages',
    deleteButton: 'Delete page',
    archived: (title: string) => `Archived “${title}”.`,
    restored: (title: string) => `Restored “${title}”.`,
    deleted: (title: string) => `Deleted “${title}”.`,
    awaiting: (title: string) =>
      `“${title}”: your machine accepted the change, but it is not confirmed yet. Open Manage page to check again.`,
    operationFailures: {
      INVALID:
        'Your machine did not accept the change, so nothing was changed. Reload the list, then try again.',
      DENIED: 'This device is not allowed to manage pages. Reopen your paired session.',
      EXPIRED: 'The request expired. Try again.',
      STALE_HEAD: 'The space changed. Try again.',
      CONFLICT:
        'The change conflicts with what your machine stores. Try again after the list reloads.',
      CAPACITY:
        'This would go over a limit of your machine, so nothing was changed. Delete pages you no longer need, then try again.',
      UNAVAILABLE: 'Your machine cannot do this now. Nothing was changed. Try again in a moment.',
      UNKNOWN: 'The result is unknown: the change may have been made. Reload the list to see.',
    },
    progress: (updated: number, total: number) => `Updated ${updated} of ${total} pages.`,
    done: (count: number) => `Updated ${count} ${count === 1 ? 'page' : 'pages'}.`,
    saved: 'Projects saved.',
    projectSaved: 'Project updated.',
    nameErrors: {
      empty: 'Enter a name.',
      long: 'Use at most 32 characters.',
      form: 'Use single spaces inside the name; no tabs or line breaks.',
      exists: 'That project already exists.',
      reserved: 'That name is reserved for design systems.',
    },
    pageFull: 'A page is in at most 8 projects.',
    failures: {
      CAPACITY:
        'Projects were not saved: the page or this space has as many as it can hold. Remove one first.',
      DENIED: 'This device is not allowed to change projects. Reopen your paired session.',
      EXPIRED: 'The request expired. Try again.',
      INVALID:
        'Projects were not saved: your machine did not accept them. Reload the list, then try again.',
      UNKNOWN: 'Projects were not saved. Check the connection and try again.',
    },
  },
  updateTimeUnknown: 'Update time unknown',
  pageHeaderActions: 'Page actions',
  discussion: 'Discussion',
  chat: 'Chat',
  chatUnread: 'Unread',
  chatUnconfirmed: (count: number) => `${count} unconfirmed`,
  more: 'More',
  managePage: 'Manage page',
  aboutPage: 'About this page',
  aboutAuthor: 'Author and publisher',
  aboutScripts: 'Page scripts',
  /** The line under a question's choices that says who the answer goes to. */
  questionGoesTo: 'Goes to',
  questionOtherLabel: 'Your other answer',
  questionOtherPlaceholder: 'Tell us what is missing…',
  /** The kind line over an open question's fields. */
  questionKind: (kind: 'single' | 'multiple' | 'short' | 'long', other: boolean) =>
    `${{ single: 'Single choice', multiple: 'Multiple choice', short: 'Short answer', long: 'Long answer' }[kind]}${other ? ' · Other available' : ''}`,
  /** The instruction that names a choice group. */
  questionInstruction: (kind: 'single' | 'multiple', other: boolean) =>
    `${kind === 'single' ? 'Choose one answer' : 'Choose any that apply'}${other ? ', or write your own.' : '.'}`,
  /** The hint on a choice that a digit key picks it. */
  questionKey: (digit: number) => `Press ${digit} to pick`,
  archivedTopics: {
    title: 'Topics',
    itsPage: 'Its page',
    pageGone: 'Its page is deleted',
    bringBack: 'Bring back',
    bringBackNamed: (title: string) => `Bring back “${title}”`,
    back: (title: string, page: string) =>
      page ? `“${title}” is back on “${page}”.` : `“${title}” is back on its page.`,
    backAlone: (title: string) => `“${title}” is now a page of its own.`,
    open: 'Open the page',
    unread: (count: number) =>
      `${count} archived ${count === 1 ? 'topic' : 'topics'} cannot be read now. Reload the list to try again.`,
    failures: {
      COLAB_SHARED: 'The page is shared, so the topic stays archived. Stop sharing the page first.',
      COLAB_PAGE_ARCHIVED:
        'The page is archived. Restore the page first, then bring the topic back.',
      COLAB_TOPIC_FILES:
        'The files of this topic could not be moved, so nothing was changed. Start tmt remote with tmt remote up, then try again.',
      COLAB_TOPIC_UNFINISHED:
        'Not all files of this topic are moved yet. Try again: it goes on from there.',
      COLAB_TOPIC_BUSY: 'Somebody is writing on this page. Try again in a moment.',
      COLAB_CAPACITY:
        'The page has no room for this topic, so nothing was changed. Delete blocks there, then try again.',
      COLAB_SPACE_FULL:
        'Your machine has no room for this change, so nothing was changed. Delete pages you no longer need, then try again.',
      COLAB_TOPIC_UNKNOWN: 'This topic is not archived any more. Reload the list.',
    } as Record<string, string>,
    failed: 'The topic may not be back yet. Reload the list to see, then try again.',
  },
  templates: {
    /** The Colab menu row and the route's title. */
    title: 'Templates',
    intro: 'Start a page from a template. New page lists the default just after Blank page.',
    all: 'All',
    tmt: 'TMT',
    thisSpace: 'This space',
    filterLabel: 'Show templates from',
    defaultBadge: 'Default',
    templateChip: 'Template',
    use: 'Use',
    useTemplate: 'Use template',
    open: 'Open',
    preview: 'Preview',
    by: (author: string) => `by ${author}`,
    usedBy: (n: number) => (n === 1 ? '1 page' : `${n} pages`),
    layouts: { column: 'column', full: 'full', canvas: 'canvas', freeform: 'freeform' } as Record<
      string,
      string
    >,
    loading: 'Reading templates…',
    loadFailed: 'Templates could not be read. Close this and try again.',
    retry: 'Retry',
    none: 'No templates match.',
    emptySpace: 'No templates saved in this space yet. Choose TMT to see built-in templates.',
    defaultGone: (name: string) =>
      `The default template ${name} is unavailable. Work uses starter as the fallback.`,
    // New page (screen 3)
    newPageTitle: 'New page',
    titleLabel: 'Title',
    titlePlaceholder: 'Untitled page',
    templateLabel: 'Template',
    chooseTemplate: 'Choose a template',
    filterPlaceholder: 'Filter templates',
    browseAll: 'Browse all templates',
    blankName: 'Blank page',
    blankMeta: 'Headings, text and to-dos you edit right on the page',
    projectLabel: 'Project',
    noProject: 'No project',
    agentsUnavailable: 'Agents could not be listed; the page is created without one.',
    terminal: 'Or create from a terminal',
    reasonLabel: 'Why does this page need HTML?',
    reasonNote: 'The command needs a reason, such as what blocks cannot do. Then you can copy it.',
    reasonInvalid: 'Use one line of up to 1,024 bytes, with no control characters.',
    cancel: 'Cancel',
    create: 'Create page',
    creating: 'Creating…',
    titleRequired: 'Give the page a title.',
    createRefused: (code: string) =>
      code === 'INVALID'
        ? 'That template or title was not accepted. Pick another template and try again.'
        : code === 'TEMPLATE_CHANGED'
          ? 'The template changed while the page was being made. Try again.'
          : code === 'DENIED' || code === 'EXPIRED'
            ? 'This browser can no longer create pages here. Reload and try again.'
            : code === 'COLAB_SPACE_FULL'
              ? 'This space is full: it holds at most 1,000 pages, archived ones included. Nothing was created. Delete pages you no longer need, then try again.'
              : code === 'CAPACITY'
                ? 'Your machine reached a capacity limit. Nothing was created.'
                : 'The page could not be created. Try again; the same request finds the page if it was made.',
    // Save as template (screen 2) and the template's own menu
    saveAs: 'Save as template…',
    settings: 'Template settings…',
    remove: 'Remove template',
    saveTitle: 'Save as template',
    settingsTitle: 'Template settings',
    nameLabel: 'Name',
    descriptionLabel: 'Description',
    saveHelp:
      'Everyone in this space can create pages from it. Pages you create later copy it; editing this page later never changes them.',
    rules: (n: number) =>
      n === 0
        ? 'No rule comments found.'
        : `Found ${n} rule comment${n === 1 ? '' : 's'} in this page.`,
    save: 'Save as template',
    saveChanges: 'Save',
    saved: (name: string) => `Saved as template ${name}`,
    removed: (name: string) => `Removed template ${name}`,
    removeBody: (name: string) =>
      `${name} stops being a template. The page stays as a page, and pages made from it are unchanged. If it is the default, the default returns to starter.`,
    nameErrors: {
      COLAB_TEMPLATE_NAME_TAKEN: 'Another page already has this name.',
      COLAB_TEMPLATE_NAME_RESERVED: 'This is a TMT template name.',
      COLAB_TEMPLATE_NAME_INVALID: 'Use 1 to 40 lowercase letters, digits and hyphens.',
    } as Record<string, string>,
    suggest: (name: string) => `Try ${name}`,
    saveRefused: (code: string) =>
      code === 'COLAB_TEMPLATE_NEEDS_LAYOUT'
        ? 'This page names no layout, so a page made from it would have none.'
        : code === 'COLAB_TEMPLATE_UNSUPPORTED'
          ? 'A dashboard cannot be a template.'
          : code === 'COLAB_STALE_BASE'
            ? 'The page changed meanwhile. Try again.'
            : 'The template could not be saved. Try again.',
    // Colab settings › Templates (screen 4)
    settingsHelp:
      'New page lists the default just after Blank page. Changes save immediately on the machine hosting Work. Preview opens a draft.',
    columns: {
      default: 'Default',
      template: 'Template',
    },
    defaultSet: (name: string) => `Default template: ${name}`,
    savingDefault: (name: string) => `Saving ${name} as the default…`,
    defaultFailed: 'Could not confirm the new default. Refresh to check the current choice.',
    refreshDefault: 'Refresh templates',
    useStarter: 'Set starter as default',
    ownerOnly: 'Open Work on the machine hosting this space to view templates and set a default.',
    general: 'General',
  },
  colabSettings: {
    title: 'Work settings',
    /** The settings route's heading, in its head row (#7305). */
    section: 'Settings',
    subtitle: 'Review machine settings and choose the default template.',
    shells: 'Dashboards',
    machine: 'Machine settings',
    cliManaged: 'CLI managed',
    current: 'Current settings',
    loading: 'Reading Work settings…',
    readFailed: 'Could not read Work settings.',
    retry: 'Try again',
    terminalHelp: 'Run this command on the machine hosting Work.',
    readOnly: 'To change a value, run the corresponding command on the machine hosting Work.',
    commands: 'How to change these settings',
    commandHelp:
      'Add one value to a command before running it. Use 1 to 3,650 days for expiry, off to disable it, or default to restore the original period.',
    agentPages: 'Agent pages',
    agentPagesHelp: 'Create missing Work pages for saved agents automatically.',
    pageStore: 'Page store',
    pageStoreHelp:
      'Stop Colab before switching. Turning it on backs up and verifies all block pages.',
    pageStoreSince: (date: string) => `On since ${date}`,
    storeClosed: 'Closed',
    storeStopped: 'Stopped',
    storePending: 'On after restart',
    storeCannotOpen: 'Colab could not open the page store.',
    storeDiffers: (n: number) =>
      `${n} ${n === 1 ? 'page' : 'pages'} did not match or could not be read.`,
    storeWaiting: (n: number) =>
      `Text on ${n} ${n === 1 ? 'page' : 'pages'} could not be written back yet.`,
    storeCheck: 'Stopped taking new pages. Run tmt colab settings to see why.',
    storeRestart: 'Before changing the page store, run',
    restartThen: 'and after the change run',
    open: 'Open in browser',
    openHelp: 'Open a browser when you start Work or create a page from the terminal.',
    expiry: 'Page expiry',
    expiryHelp: 'Set the inactivity period used to calculate an archive date.',
    on: 'On',
    off: 'Off',
    never: 'Never',
    days: (days: number) => (days === 1 ? '1 day' : `${days} days`),
  },
  pageLayout: {
    heading: 'Layout',
    column: 'Column · max 1280 px',
    full: 'Full width',
    canvas: 'Canvas · author layout',
    freeform: 'Freeform · author layout',
    showAll: 'Show all',
    showLess: 'Show less',
  },
  private: 'Private',
  link: 'Link',
  public: 'Public',
  theme: 'Change color theme',
  themeChoice: {
    light: 'Theme: Light',
    dark: 'Theme: Dark',
    system: 'Theme: System',
  },
  source: 'Source',
  convertStructured: 'Convert to structured page…',
  revertStructured: 'Switch back to HTML…',
  /** Renaming a page in its title row (#6709). */
  pageIcon: {
    title: 'Page icon',
    add: 'Add page icon',
    label: (icon: string) => `Page icon ${icon}`,
    change: 'Change page icon',
    remove: 'Remove icon',
    changed: 'The page changed on another device. Choose the icon once more.',
    failed: 'The icon was not saved. Try again.',
  },
  /** Work assignment and projects under the title (#7678). */
  pageMeta: {
    owner: 'Owner',
    noOwner: 'Unassigned',
    changeOwner: 'Change owner',
    ownerHint:
      'New questions, comments and Chat go to this agent. Sent messages and access stay as they are.',
    searchAgent: 'Search agents',
    noAgents: 'No matching agents.',
    addLabel: 'Add label',
    editLabels: 'Edit labels',
    labelsHint: 'Labels are Work projects. Choose one or more.',
    searchLabels: 'Find or create a label',
    create: (name: string) => `Create “${name}”`,
    invalid: 'Use 1–32 characters with single spaces between words.',
    stale: 'The labels changed. Reopen the picker to see the current labels.',
    unavailable: 'Could not load choices. Close and try again.',
    failed: 'Could not change the owner. Check the page and try again.',
    savedOwner: 'Owner updated.',
    savedLabels: 'Labels updated.',
    done: 'Done',
    cancel: 'Cancel',
    updated: (when: string) => `Updated ${when}`,
    /** Mid-sentence, unlike the standalone "Just now". */
    justNow: 'just now',
  },
  rename: {
    item: 'Rename…',
    field: 'Page title',
    hint: 'Rename the page',
    empty: 'Give the page a title.',
    oneLine: 'A title is one line of text.',
    tooLong: 'That title is too long.',
    changed: 'The page changed on another device. Its title is shown again; rename it once more.',
    failed: 'The title was not saved. Try again.',
  },
  conversion: {
    title: 'Convert to a structured page?',
    body: "This page becomes an empty structured page. The old HTML is kept with the page; you can read it or switch back at any time. The current page's layout is removed.",
    convert: 'Convert page',
    revertTitle: 'Switch back to HTML?',
    revertBody: (count: number) =>
      `The page shows its old HTML and layout again. Switching back removes the ${count} ${count === 1 ? 'block' : 'blocks'} written since conversion. Its questions and their answers stay with the page.`,
    revert: 'Switch back',
    failed: 'Page conversion failed',
    readFailed: 'The page could not be read. Reload it, then try again.',
    changeFailed: 'The page was not changed. Reload it, then try again.',
    changed: 'The page changed. Open the confirmation again and check the block count.',
  },
  sourceSave: 'Save',
  sourceEditorLabel: 'Page source',
  sourceFormat: 'HTML',
  sourceExplanation: 'Edit this page’s source. Changes remain in the draft until you save.',
  sourceDraftChanged: 'Unsaved changes',
  sourceDraftUnchanged: 'Draft unchanged',
  preview: 'Preview',
  loading: 'Opening page…',
  openingPage: 'Opening page',
  /** Where comments and chat will be until the page's threads are verified. */
  discussionPending: 'Loading comments…',
  live: 'Live',
  boundary: 'Page content',
  error: 'Page unavailable',
  openAPage: 'Open a page',
  errorBody: 'This page could not be shown. Try again, or return to the space.',
  errorDetails: 'Details',
  retry: 'Return to space',
  openFailed: 'This page could not open.',
  openFailedLabel: 'not opened',
  openRetry: 'Retry',
  openFailedBody: 'The page did not finish opening. Try again.',
  openTooLarge: 'This page is too large to open here.',
  openTooLargeBefore: 'Export it with ',
  openTooLargeCommand: 'tmt colab export',
  openTooLargeAfter: ' and open the copy as a new page.',
  openTooLargeLabel: 'Page too large',
  blocked: 'Preview stopped',
  /** The title of the notice that stands alone once the pairing ended (#8762). */
  accessEnded: 'Access ended',
  /** Colab crashed inside the TMT web app: the rest of the app keeps working. */
  crashTitle: 'Work stopped',
  crashBody: 'Work hit an error and stopped. The rest of TMT is unaffected.',
  crashRetry: 'Try again',
  mountRetrying: 'Trying again…',
  mountRecoveryBody: 'Work isn’t answering right now. This view will come back on its own.',
  mountRecoveryStays:
    'Work is running, but this view failed each time it was tried. Reload to try again.',
  failureAccessEnded: 'Your access to this page ended. Open it again to continue.',
  failureAccessRefused: 'Your access to this page ended.',
  failurePairingRemoved: "This browser's pairing was removed.",
  failurePairingExpired: "This browser's pairing expired.",
  failureUnpaired: 'This browser is not paired with Remote for this page.',
  pairAgain: 'Pair again with:',
  failurePageGone:
    'This page is unavailable. Open it again from the machine. Your pairing is unchanged.',
  failureSessionEnded: "This page's connection ended. Try again. Your pairing is unchanged.",
  failureTooLarge: 'This change is too large to sync. Reopen the page and make a smaller change.',
  failureGeneric: 'This page stopped syncing. Reopen it to try again.',
  failureSessionLimit:
    "This browser has reached your machine's connection limit. Close another tab, or change the limit on your machine. Your pairing is unchanged.",
  failureCodeLabel: 'Code:',
  failureReference: {
    access: 'Access denied',
    revoked: 'Pairing removed',
    expired: 'Pairing expired',
    mismatch: 'Reconnect mismatch',
    unpaired: 'Not paired',
    gone: 'Page unavailable',
    session: 'Session ended',
    capacity: 'Session limit',
    large: 'Page too large',
    generic: 'Connection unavailable',
  },
  navigation: 'The page navigated. Reopen it to continue.',
  failed: 'The renderer could not start. Reopen the page to try again.',
  limit: 'This preview accepts pages up to 2 MiB of HTML.',
  frameLimit,
  warning: `Page scripts run inside an isolated frame. ${frameLimit}`,
  adapter: 'This preview uses local sample pages. It is not connected to a remote space.',
  readerOnly: 'Read-only',
  readerCanEdit: 'Can edit',
  readerLive: 'Live',
  readerLoading: 'Opening',
  readerStopped: 'Stopped',
  readerInfo: 'Info',
  readerOpening: 'Opening shared page…',
  readerEnded: 'Access ended',
  readerEndedNote: 'This link no longer gives access to the page. Ask the owner for a new link.',
  readerMissing:
    'For safety, opening a shared page removes the access key from its address. Open the original link again in this tab.',
  readerInvalid: 'This link is incomplete or malformed. Open the full link again.',
  readerOlderTitle: 'Link out of date',
  readerOlder:
    'This link was made by an older version. Ask the owner for a new link (tmt colab share link reset).',
  readerFailedTitle: 'This page cannot be opened right now',
  readerFailed:
    'The computer that shares it may be off or offline, or too many people are reading right now. Your link still works.',
  readerNoteTitle: 'You can read this shared page.',
  readerNoteTitleEditor: 'You can edit this page.',
  readerNote:
    'You are reading a shared page. You cannot edit it or ask agents. Anyone who holds this link and can reach this address can read the page.',
  readerNoteEditor:
    'You are editing a shared page through a link. Saves send edit requests. The owner applies edits while Work is running. Applied edits change the page for everyone who can read it. You cannot ask agents.',
} as const;

export function bringBackFailure(code: string): string {
  const { failures, failed } = text.archivedTopics;
  return Object.hasOwn(failures, code) ? failures[code]! : failed;
}
