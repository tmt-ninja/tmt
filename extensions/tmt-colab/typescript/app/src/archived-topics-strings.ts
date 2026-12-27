/** The words of the list of archived topics. They load with it, not with the first paint. */
export const archivedTopicsText = {
  title: 'Topics',
  itsPage: 'Its page',
  pageGone: 'Its page is deleted',
  bringBack: 'Bring back',
  bringBackNamed: (title: string) => `Bring back “${title}”`,
  back: (title: string, page: string) =>
    page ? `“${title}” is back on “${page}”.` : `“${title}” is back on its page.`,
  backAlone: (title: string) => `“${title}” is now a page of its own.`,
  open: 'Open the page',
  listFailed: 'The archived topics cannot be read now.',
  tryAgain: 'Try again',
  unread: (count: number) =>
    `${count} archived ${count === 1 ? 'topic' : 'topics'} cannot be read now. Reload the list to try again.`,
  failures: {
    COLAB_SHARED: 'The page is shared, so the topic stays archived. Stop sharing the page first.',
    COLAB_PAGE_ARCHIVED: 'The page is archived. Restore the page first, then bring the topic back.',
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
  /** On the topic's own page. */
  view: {
    archived: (code: string) => `Topic ${code} is archived. You can read it here, not change it.`,
    apart: 'Its page is deleted, so it comes back as a page of its own.',
    record: 'Its comments come back only as a record to read.',
    returned: 'This topic is not archived any more. It is on its page.',
    openPage: 'Open its page',
    comments: 'Read its comments',
    state: 'Archived topic',
    notBack: 'Not brought back',
  },
  record: {
    title: 'Comments of this topic',
    note: 'These comments were kept when the topic was archived. You can read them, not answer them.',
    none: 'This topic had no comments when it was archived.',
    reading: 'Reading the comments…',
    failed: 'The comments cannot be read now.',
    nobody: 'Unknown',
    files: (names: readonly string[]) =>
      `${names.length === 1 ? 'File' : 'Files'}: ${names.join(', ')}`,
  },
  failed: 'The topic may not be back yet. Reload the list to see, then try again.',
};

export function bringBackFailure(code: string): string {
  const { failures, failed } = archivedTopicsText;
  return Object.hasOwn(failures, code) ? failures[code]! : failed;
}
