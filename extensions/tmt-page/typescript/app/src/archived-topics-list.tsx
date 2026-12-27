import { useState } from 'react';
import { Link } from '@tanstack/react-router';
import { Button } from '@tmt/browser-ui/ui';
import { archivedTopicsText as t, bringBackFailure } from './archived-topics-strings.js';
import type { ArchivedTopic } from './archived-topics.js';
import type { TopicAnswer } from './topic-archive.js';

/** The archived topics under the archived pages, each with its way back. */
export function ArchivedTopicsList({
  unread,
  failed,
  topics,
  bringBack,
  reload,
}: {
  /** How many cannot be read now. */
  unread: number;
  /** Whether the last read of the list did not work. */
  failed: boolean;
  /** Those of the list last known that the search and the projects leave. */
  topics: readonly ArchivedTopic[];
  bringBack(topic: ArchivedTopic): Promise<TopicAnswer>;
  /** Reads the list again. */
  reload(): void;
}) {
  const [busy, setBusy] = useState<string>();
  const [said, setSaid] = useState<{ words: string; failed: boolean; pageId?: string }>();
  async function back(topic: ArchivedTopic) {
    if (busy) return;
    setBusy(topic.topicId);
    const result = await bringBack(topic);
    setBusy(undefined);
    // Also after a refusal: another tab may have changed the list.
    reload();
    if ('refused' in result) {
      setSaid({ words: bringBackFailure(result.refused), failed: true });
      return;
    }
    const words = result.moved.apart
      ? t.backAlone(topic.title)
      : t.back(topic.title, topic.pageTitle);
    setSaid({ words, failed: false, pageId: result.moved.pageId });
  }
  if (!topics.length && !unread && !failed && !said) return null;
  return (
    <section className="archived-topics" aria-labelledby="archived-topics-title">
      <h2 id="archived-topics-title">{t.title}</h2>
      <p className="archived-topics-said" role={said?.failed ? 'alert' : 'status'}>
        {said && (
          <>
            {said.words}{' '}
            {said.pageId && (
              <Link to="/pages/$pageId" params={{ pageId: said.pageId }}>
                {t.open}
              </Link>
            )}
          </>
        )}
      </p>
      {topics.length > 0 && (
        <ul>
          {topics.map((topic) => (
            <li key={topic.topicId}>
              <div>
                <span className="archived-topics-name">{topic.title}</span>
                <span className="archived-topics-from">
                  <code>{topic.code}</code>
                  {topic.pageGone ? (
                    <span>{t.pageGone}</span>
                  ) : (
                    <Link to="/pages/$pageId" params={{ pageId: topic.pageId }}>
                      {topic.pageTitle || t.itsPage}
                    </Link>
                  )}
                </span>
              </div>
              <Button
                type="button"
                variant="outline"
                size="sm"
                aria-label={t.bringBackNamed(topic.title)}
                disabled={busy !== undefined}
                onClick={() => void back(topic)}
              >
                {t.bringBack}
              </Button>
            </li>
          ))}
        </ul>
      )}
      {unread > 0 && !failed && <p className="archived-topics-from">{t.unread(unread)}</p>}
      {failed && (
        <p className="archived-topics-failed" role="alert">
          {t.listFailed}{' '}
          <Button type="button" variant="outline" size="sm" onClick={reload}>
            {t.tryAgain}
          </Button>
        </p>
      )}
    </section>
  );
}
