import type { NamedTopic } from './bootstrap.js';
import { topicSelector } from './short-links.js';
import type { PageTransport } from './transport.js';

/** What an address like `/page/T-8F4A` can mean (#9479). */
export interface AddressedTopics {
  /** The one topic it names for certain. */
  readonly open?: NamedTopic;
  /** Else what it can mean, for the person to choose from; empty when it names no topic. */
  readonly topics: readonly NamedTopic[];
  readonly more: boolean;
}

/** The topics `value` names. A page can have the same name, when a project's letter is `T`: then
 * `pages` are its matches, and none is opened without asking. A space that could not be read whole
 * throws: that is a load that failed, not a topic that is not there. */
export async function addressedTopics(
  transport: Pick<PageTransport, 'namedTopics'>,
  value: string,
  pages: number,
  signal?: AbortSignal,
): Promise<AddressedTopics> {
  const selector = topicSelector(value);
  if (!selector || !transport.namedTopics) return { topics: [], more: false };
  const { topics, more } = await transport.namedTopics(selector, signal);
  const [open] = topics;
  return open && topics.length === 1 && !more && !pages
    ? { open, topics: [], more: false }
    : { topics, more };
}
