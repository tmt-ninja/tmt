/** Archive a topic, bring it back and list the archived ones (#9479): what the serve is asked, and
 * what it answers (contract: "Archive a topic and bring it back"). It loads late, with the dialogs. */
import { exactKeys, generatedId, requireValue } from '@tmt/colab-client';
import type { ArchivedTopics } from './archived-topics.js';
import { jsonResponse } from './registration.js';

/** What was done, or with `check` what would be. */
export interface TopicMoved {
  /** Where the topic is open afterwards: its page, or its own ID as a page when that one is gone. */
  pageId: string;
  topicId: string;
  title: string;
  /** What the topic is afterwards. */
  archived: boolean;
  /** False when it was so already. */
  changed: boolean;
  blocks: number;
  files: number;
  threads: number;
  /** Those of the threads that ask something nobody has answered. */
  questions: number;
  /** The comments come back only as a record to read. */
  record: boolean;
  /** Its page is gone, so it gets a page of its own. */
  apart: boolean;
}

/** Why nothing was done. Any other code of the serve, or none, is the empty one: then nobody knows
 * whether it was done. */
export const topicRefusals = [
  'COLAB_SHARED',
  'COLAB_PAGE_ARCHIVED',
  'COLAB_TOPIC_LOCKED',
  'COLAB_TOPIC_BUSY',
  'COLAB_TOPIC_UNFINISHED',
  'COLAB_TOPIC_FILES',
  'COLAB_TOPIC_DELETED',
  'COLAB_TOPIC_UNKNOWN',
  'COLAB_CAPACITY',
  'COLAB_SPACE_FULL',
] as const;
export type TopicRefusal = (typeof topicRefusals)[number] | '';
export type TopicAnswer = { moved: TopicMoved } | { refused: TopicRefusal };

export interface TopicArchive {
  /** What archiving would do, or with `'unarchive'` bringing back. Changes nothing. */
  check(pageId: string, topicId: string, operation?: 'archive' | 'unarchive'): Promise<TopicAnswer>;
  archive(pageId: string, topicId: string): Promise<TopicAnswer>;
  unarchive(pageId: string, topicId: string): Promise<TopicAnswer>;
}

/** How often one request is made again where its time was over, as with many files. */
const TRIES = 10;

export function validateTopicMoved(value: unknown): asserts value is TopicMoved {
  const moved = value as Record<string, unknown>;
  const flags = ['archived', 'changed', 'record', 'apart'];
  const counts = ['blocks', 'files', 'threads', 'questions'];
  exactKeys(moved, ['pageId', 'topicId', 'title', ...flags, ...counts]);
  generatedId(moved.pageId as string);
  generatedId(moved.topicId as string);
  requireValue(typeof moved.title === 'string');
  for (const key of flags) requireValue(typeof moved[key] === 'boolean');
  for (const key of counts)
    requireValue(Number.isSafeInteger(moved[key]) && Number(moved[key]) >= 0);
}

async function ask(mount: URL, body: Record<string, unknown>): Promise<TopicAnswer> {
  try {
    const response = await fetch(new URL('api/topics', mount), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ version: 1, ...body }),
    });
    if (!response.ok) {
      const { code } = (await response.json()) as { code?: unknown };
      return { refused: topicRefusals.find((known) => known === code) ?? '' };
    }
    const moved: unknown = await jsonResponse(response, 64 * 1024);
    validateTopicMoved(moved);
    return { moved };
  } catch {
    return { refused: '' };
  }
}

export function topicArchive(mount: URL): TopicArchive {
  /** The next request goes on where the time of the last one ended. */
  async function move(operation: string, pageId: string, topicId: string) {
    for (let tries = 1; ; tries++) {
      const answer = await ask(mount, { operation, pageId, topicId });
      const unfinished = 'refused' in answer && answer.refused === 'COLAB_TOPIC_UNFINISHED';
      if (!unfinished || tries === TRIES) return answer;
    }
  }
  return {
    check: (pageId, topicId, operation = 'archive') =>
      ask(mount, { operation, pageId, topicId, check: true }),
    archive: (pageId, topicId) => move('archive', pageId, topicId),
    unarchive: (pageId, topicId) => move('unarchive', pageId, topicId),
  };
}

const LIST_BYTES = 2 * 1024 * 1024;

export function validateArchivedTopics(value: unknown): asserts value is ArchivedTopics {
  const list = value as Record<string, unknown>;
  exactKeys(list, ['topics', 'unread']);
  requireValue(Array.isArray(list.topics) && Number.isSafeInteger(list.unread));
  for (const row of list.topics as Record<string, unknown>[]) {
    exactKeys(row, ['topicId', 'pageId', 'code', 'title', 'pageTitle', 'pageGone']);
    generatedId(row.topicId as string);
    generatedId(row.pageId as string);
    for (const key of ['code', 'title', 'pageTitle']) requireValue(typeof row[key] === 'string');
    requireValue(typeof row.pageGone === 'boolean');
  }
}

export async function readArchivedTopics(mount: URL, signal?: AbortSignal) {
  const value: unknown = await jsonResponse(
    await fetch(new URL('api/topics', mount), { signal }),
    LIST_BYTES,
  );
  validateArchivedTopics(value);
  return value;
}
