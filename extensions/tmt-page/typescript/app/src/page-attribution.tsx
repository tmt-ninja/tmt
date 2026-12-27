import { AgentChip } from './components/agent-chip.js';
import type { Projection } from './fold-protocol.js';
import { text } from './strings.js';

/** Canonical display labels only; never identity or recipient authority. */
export function PageAttribution({
  owner,
  originalAuthor,
  publisherAgent,
}: Pick<Projection, 'owner' | 'originalAuthor' | 'publisherAgent'>) {
  return (
    <>
      <dl className="page-attribution">
        <dt>{text.pageMeta.owner}</dt>
        <dd>{owner?.name ?? text.pageMeta.noOwner}</dd>
        <dt>{text.originalAuthor}</dt>
        <dd>{originalAuthor ?? text.unknownAuthor}</dd>
        {publisherAgent !== undefined && (
          <>
            <dt>{text.latestPublisher}</dt>
            <dd>
              <AgentChip name={publisherAgent} />
            </dd>
          </>
        )}
      </dl>
      <p className="page-attribution-note">{text.authorAttributionNote}</p>
    </>
  );
}
