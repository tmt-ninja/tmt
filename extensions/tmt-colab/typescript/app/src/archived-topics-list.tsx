import { useState } from 'react';
import { Link } from '@tanstack/react-router';
import { Button } from '@tmt/browser-ui/ui';
import { bringBackFailure, text } from './strings.js';
import type { ArchivedTopic, ArchivedTopics, TopicBack } from './archived-topics.js';
import './archived-topics-list.css';

const t = text.archivedTopics;

/** The archived topics under the archived pages, each with its way back. */
export function ArchivedTopicsList({
  list,
  topics,
  bringBack,
  onBack,
}: {
  list: ArchivedTopics;
  /** Those of the list that the search and the projects leave. */
  topics: readonly ArchivedTopic[];
  bringBack(topic: ArchivedTopic): Promise<TopicBack>;
  onBack(): void;
}) {
  const [busy, setBusy] = useState<string>();
  const [said, setSaid] = useState<{ words: string; failed: boolean; pageId?: string }>();
  async function back(topic: ArchivedTopic) {
    if (busy) return;
    setBusy(topic.topicId);
    let result: TopicBack;
    try {
      result = await bringBack(topic);
    } catch {
      result = { refused: '' };
    }
    setBusy(undefined);
    if ('refused' in result) {
      setSaid({ words: bringBackFailure(result.refused), failed: true });
      return;
    }
    const words = topic.pageGone ? t.backAlone(topic.title) : t.back(topic.title, topic.pageTitle);
    setSaid({ words, failed: false, pageId: result.pageId });
    onBack();
  }
  if (!topics.length && !list.unread && !said) return null;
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
      {list.unread > 0 && <p className="archived-topics-from">{t.unread(list.unread)}</p>}
    </section>
  );
}
