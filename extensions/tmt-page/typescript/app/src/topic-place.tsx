import './topic-place.css';
import type { RegisteredAgent } from './question-registry.js';
import { text } from './strings.js';

/** Where a topic opened on its own is, and its agent (#9479): in the place of a page's owner. */
export function TopicPlace({
  page,
  href,
  owner,
}: {
  page: string;
  href: string;
  owner?: RegisteredAgent;
}) {
  return (
    <>
      <span>
        {text.topic.placeIn}{' '}
        <a className="topic-place-name" href={href}>
          {page || text.unknownPageTitle}
        </a>
      </span>
      <span className="page-meta-separator" aria-hidden="true">
        ·
      </span>
      <span>
        {text.pageMeta.owner}{' '}
        <span className="topic-place-name">{owner?.name ?? text.pageMeta.noOwner}</span>
      </span>
    </>
  );
}
