import type { TopicMoved, TopicRefusal } from './topic-archive.js';

const some = (count: number, one: string, many = `${one}s`) =>
  `${count} ${count === 1 ? one : many}`;

/** The words of archiving a topic. They load with the blocks: in `strings.ts` they would be in first
 * paint. Those of bringing one back are there already, for the list of archived topics. */
export const topicArchiveText = {
  title: (topic: string) => (topic ? `Archive “${topic}”?` : 'Archive this topic?'),
  /** What leaves the page, and what stays of it. */
  leaves: ({ blocks, files }: Pick<TopicMoved, 'blocks' | 'files'>) =>
    `${some(blocks, 'block')}${files ? ` and ${some(files, 'file')}` : ''} ${blocks + files === 1 ? 'leaves' : 'leave'} this page. One line stays here and opens the topic to read. Nobody can edit it until you bring it back.`,
  comments: (threads: number) =>
    `${threads === 1 ? 'Its comment thread stays' : `Its ${threads} comment threads stay`} with it, to read.`,
  questions: (count: number) =>
    `${some(count, 'question')} in it ${count === 1 ? 'has' : 'have'} no answer yet.`,
  share: 'If you share this page later, the topic is not in what you share.',
  checking: 'Looking at what is in the topic…',
  confirm: 'Archive',
  again: 'Try again',
  cancel: 'Cancel',
  close: 'Close',
  unsaved:
    'A change you made on this page is not saved, so nothing was archived. Close this and save that change first: the page offers Retry. Then archive the topic.',
  notChecked: 'What is in the topic could not be read. Nothing was changed.',
  /** Nobody knows whether it was done. Asked again it says so, and does nothing twice. */
  unknown: 'The topic may not be archived yet. Try again to finish it.',
  done: (topic: string) => (topic ? `“${topic}” is archived.` : 'The topic is archived.'),
  bringBack: 'Bring back',
  back: (topic: string) => (topic ? `“${topic}” is back.` : 'The topic is back.'),
};

/** Why a topic is not archived, with the way on. */
export const archiveRefusals: Readonly<Record<Exclude<TopicRefusal, ''>, string>> = {
  COLAB_SHARED: 'This page is shared. Stop sharing it, then archive the topic.',
  COLAB_PAGE_ARCHIVED: 'This page is archived. Restore it, then archive the topic.',
  COLAB_TOPIC_LOCKED:
    'An agent is working in this topic. Wait until it is done, or end its lock, then try again.',
  COLAB_TOPIC_BUSY: 'Somebody is writing in this topic. Try again in a moment.',
  COLAB_TOPIC_UNFINISHED:
    'Not all files of this topic are moved yet. Try again: it goes on from there.',
  COLAB_TOPIC_FILES:
    'The files and comments of this topic could not be moved, so nothing was changed. Start tmt remote with tmt remote up, then try again.',
  COLAB_TOPIC_DELETED:
    'The archive of this topic was deleted, so it cannot be archived again. Its text stays on this page.',
  COLAB_TOPIC_UNKNOWN: 'This topic is not on the page any more. Reload the page.',
  COLAB_CAPACITY:
    'The files and comments of this topic do not fit in its archive, so nothing was changed. Remove files from it, then try again.',
  COLAB_SPACE_FULL:
    'Your machine has no room for another page, so nothing was changed. Delete pages you no longer need, then try again.',
};
/** The refusals that asking again can end by itself. */
export const mayPass = (refused: TopicRefusal) =>
  !['COLAB_TOPIC_DELETED', 'COLAB_TOPIC_UNKNOWN', 'COLAB_PAGE_ARCHIVED', 'COLAB_SHARED'].includes(
    refused,
  );
