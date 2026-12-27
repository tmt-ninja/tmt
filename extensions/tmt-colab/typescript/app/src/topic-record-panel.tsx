import { useEffect, useState } from 'react';
import { Button } from '@tmt/browser-ui/ui';
import { archivedTopicsText as t } from './archived-topics-strings.js';
import { ConversationTurn } from './components/conversation-turn.js';
import { MarkdownText } from './components/markdown-text.js';
import { text } from './strings.js';
import { topicRecord, type RecordThread } from './topic-record.js';

/** The comments that an archived topic had, to read. There is nothing to answer, resolve or send. */
export function TopicRecordPanel({
  open,
  read,
  blockText,
}: {
  /** Comments is on screen. The panel is mounted before that, and reads nothing then. */
  open: boolean;
  /** The record's file; absent when the topic had no comments. */
  read?(): Promise<Uint8Array>;
  blockText?(id: string): string | undefined;
}) {
  const [threads, setThreads] = useState<readonly RecordThread[] | 'failed'>();
  const [tries, setTries] = useState(0);
  const [opened, setOpened] = useState(open);
  if (open && !opened) setOpened(true);
  const kept = !!read;
  useEffect(() => {
    if (!read || !opened) return;
    let live = true;
    setThreads(undefined);
    read().then(
      (bytes) => {
        if (!live) return;
        try {
          setThreads(topicRecord(bytes));
        } catch {
          setThreads('failed');
        }
      },
      () => live && setThreads('failed'),
    );
    return () => {
      live = false;
    };
    // `read` is another function with each drawing of the page and reads the same file.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [kept, opened, tries]);
  if (!opened) return null;
  if (!kept || (threads !== 'failed' && threads?.length === 0))
    return <p className="topic-record-note">{t.record.none}</p>;
  if (!threads)
    return (
      <p className="topic-record-note" role="status">
        {t.record.reading}
      </p>
    );
  if (threads === 'failed')
    return (
      <p className="topic-record-note" role="alert">
        {t.record.failed}{' '}
        <Button
          type="button"
          variant="outline"
          size="sm"
          onClick={() => setTries((count) => count + 1)}
        >
          {t.tryAgain}
        </Button>
      </p>
    );
  return (
    <section className="topic-record" aria-label={t.record.title}>
      <p className="topic-record-note">{t.record.note}</p>
      <ol>
        {threads.map((thread) => {
          const about = thread.quote ?? (thread.block && blockText?.(thread.block));
          return (
            <li key={thread.key}>
              {(about || thread.resolved) && (
                <p className="topic-record-about">
                  {about && <q>{about}</q>}
                  {thread.resolved && <span>{text.threadResolved}</span>}
                </p>
              )}
              {thread.turns.map((turn) => (
                <ConversationTurn
                  key={turn.key}
                  role={turn.agent ? 'agent' : 'user'}
                  author={turn.author || t.record.nobody}
                  at={turn.at}
                >
                  {turn.body === undefined ? (
                    <p className="topic-record-note">{text.commentDeleted}</p>
                  ) : (
                    <MarkdownText className="comment-body" value={turn.body} />
                  )}
                  {turn.files.length > 0 && (
                    <p className="topic-record-note">{t.record.files(turn.files)}</p>
                  )}
                </ConversationTurn>
              ))}
            </li>
          );
        })}
      </ol>
    </section>
  );
}
