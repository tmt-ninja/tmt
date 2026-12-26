/** Archived topics of the space (#9479): a list of their own, so that one is found also when its
 * line or its page was deleted (contract: "Archive a topic and bring it back"). */
import { useCallback, useEffect, useRef, useState } from 'react';
import { exactKeys, generatedId, requireValue } from '@tmt/colab-client';
import type { ManagementPort } from './management.js';
import { jsonResponse } from './registration.js';

export interface ArchivedTopic {
  topicId: string;
  pageId: string;
  code: string;
  title: string;
  /** Empty when the page is gone. */
  pageTitle: string;
  pageGone: boolean;
}
export interface ArchivedTopics {
  topics: ArchivedTopic[];
  /** How many cannot be read now. */
  unread: number;
}
/** Where a topic is after it was brought back, or why it was not. */
export type TopicBack = { pageId: string } | { refused: string };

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

/** Asks again where the time of one request was over, as with many files: the next one goes on
 * from there (contract: `COLAB_TOPIC_UNFINISHED`). */
export async function bringTopicBack(mount: URL, topic: ArchivedTopic): Promise<TopicBack> {
  for (let asked = 1; ; asked++) {
    const back = await askBack(mount, topic);
    if (asked === 10 || !('refused' in back) || back.refused !== 'COLAB_TOPIC_UNFINISHED')
      return back;
  }
}

async function askBack(mount: URL, topic: ArchivedTopic): Promise<TopicBack> {
  const { pageId, topicId } = topic;
  const response = await fetch(new URL('api/topics', mount), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ version: 1, operation: 'unarchive', pageId, topicId }),
  });
  if (!response.ok) {
    const { code } = (await response.json().catch(() => ({}))) as { code?: unknown };
    return { refused: typeof code === 'string' ? code : '' };
  }
  const moved = (await jsonResponse(response, 64 * 1024)) as Record<string, unknown>;
  generatedId(moved.pageId as string);
  return { pageId: moved.pageId as string };
}

/** The archived topics, read again whenever `when` changes. Undefined until they are known, or when
 * they cannot be read. */
export function useArchivedTopics(port: ManagementPort | undefined, when: unknown) {
  const [list, setList] = useState<ArchivedTopics>();
  const reading = useRef<AbortController>(undefined);
  const read = useCallback(async () => {
    reading.current?.abort();
    if (!port?.archivedTopics) return setList(undefined);
    const current = (reading.current = new AbortController());
    try {
      const next = await port.archivedTopics(current.signal);
      if (!current.signal.aborted) setList(next);
    } catch {
      if (!current.signal.aborted) setList(undefined);
    }
  }, [port]);
  useEffect(() => {
    void read();
    return () => reading.current?.abort();
  }, [read, when]);
  return { list, read };
}

export function topicsOnPages(list: ArchivedTopics | undefined, pages: readonly string[]) {
  return list && !list.unread
    ? list.topics.filter((topic) => pages.includes(topic.pageId)).length
    : undefined;
}
