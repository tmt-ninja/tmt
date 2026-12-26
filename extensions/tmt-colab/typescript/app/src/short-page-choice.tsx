import { getRouteApi, Link } from '@tanstack/react-router';
import { browserUiClasses as ui } from '@tmt/browser-ui/static';
import { ArrowUpRight } from 'lucide-react';
import { NoticeCard } from './notice-card.js';
import { longTopicCode } from './short-links.js';
import { text } from './strings.js';
import { WORK_LIST_PATH } from './list-history.js';

const route = getRouteApi('/short/$prefix');

/** An address that names more than one page or topic, or a page that is gone. */
export function ShortPageChoice() {
  const { pages, topics, more, prefix } = route.useLoaderData();
  const search = route.useSearch();
  const deleted = !topics.length && pages.length === 1 && pages[0].deleted;
  return (
    <NoticeCard
      view
      state={deleted ? 'blocked' : 'waiting'}
      eyebrow={text.pages}
      title={
        deleted
          ? 'This page was deleted'
          : topics.length
            ? pages.length > 0
              ? 'Choose a topic or a page'
              : 'Choose a topic'
            : 'Choose a page'
      }
      testId="short-page-choice"
      actions={
        deleted ? (
          <Link className={ui.action} data-variant="text" to={WORK_LIST_PATH}>
            Back to pages
          </Link>
        ) : undefined
      }
    >
      {deleted ? (
        <p>Its owner deleted it. Ask them for a new link if you still need it.</p>
      ) : (
        <p>
          {topics.length
            ? `More than one matches ${prefix}. Choose what you want to open.`
            : `More than one page matches ${prefix}. Choose the page you want to open.`}
          {more && ' There are more than these: use more of the ID to find one of them.'}
        </p>
      )}
      <ul className="short-page-options">
        {topics.map(({ topicId, title, page, archived }) => (
          <li key={topicId}>
            <Link
              {...(archived
                ? { to: '/pages/$pageId', params: { pageId: topicId } }
                : { to: '/topics/$code', params: { code: longTopicCode(topicId) } })}
              search={search}
            >
              <span>
                <span className="short-page-title">
                  {title || 'Untitled topic'}
                  {archived ? ' · Archived' : ''}
                </span>
                <br />
                {text.topic.placeIn} {page}
              </span>
              <ArrowUpRight aria-hidden />
            </Link>
          </li>
        ))}
        {pages.map((page) => (
          <li key={page.id}>
            {page.deleted ? (
              <span aria-disabled="true">
                Deleted page
                <br />
                <code className="tmt-ui-code">{page.id}</code>
              </span>
            ) : (
              <Link to="/pages/$pageId" params={{ pageId: page.id }} search={search}>
                <span>
                  <span className="short-page-title">
                    {page.title}
                    {page.archived ? ' · Archived' : ''}
                  </span>
                  <br />
                  <code className="tmt-ui-code">{page.id}</code>
                </span>
                <ArrowUpRight aria-hidden />
              </Link>
            )}
          </li>
        ))}
      </ul>
    </NoticeCard>
  );
}
