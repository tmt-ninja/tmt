/** Archived topics of the space (#9479): a list of their own, so that one is found also when its
 * line or its page was deleted (contract: "Archive a topic and bring it back"). */
import { useCallback, useEffect, useRef, useState } from 'react';
import type { ManagementPort } from './management.js';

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

/** The archived topics, read again whenever `when` changes. `list` is undefined until they are
 * known; `failed` says that the last read did not work, and `list` is then what was known before. */
export function useArchivedTopics(port: ManagementPort | undefined, when: unknown) {
  const [{ list, failed }, setState] = useState<{ list?: ArchivedTopics; failed: boolean }>({
    failed: false,
  });
  const reading = useRef<AbortController>(undefined);
  const read = useCallback(async () => {
    reading.current?.abort();
    if (!port?.archivedTopics) return setState({ failed: false });
    const current = (reading.current = new AbortController());
    try {
      const next = await port.archivedTopics(current.signal);
      if (!current.signal.aborted) setState({ list: next, failed: false });
    } catch {
      if (!current.signal.aborted) setState((last) => ({ list: last.list, failed: true }));
    }
  }, [port]);
  useEffect(() => {
    void read();
    return () => reading.current?.abort();
  }, [read, when]);
  return { list, failed, read };
}
