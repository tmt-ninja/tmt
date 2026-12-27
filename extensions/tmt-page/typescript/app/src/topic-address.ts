import type { NamedTopic } from './bootstrap.js';
import { longTopicCode, topicSelector, workNumber } from './short-links.js';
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

/** The one topic that an address names for certain, as `/page/<code>` opens it. */
export async function oneTopic(
  transport: Pick<PageTransport, 'namedTopics' | 'namedPages'>,
  code: string,
  signal?: AbortSignal,
): Promise<NamedTopic | undefined> {
  const pages = workNumber(code) && (await transport.namedPages?.(code, signal))?.pages.length;
  return (await addressedTopics(transport, code, pages || 0, signal)).open;
}

/** An archived topic's name in an address: its code, or as much of its ID as a new code has when it is
 * an old and shorter one. Either can name another topic of the space too, and a reload would open that
 * one: then, or when the space cannot be asked, it is all of its ID. */
export async function archivedTopicName(
  transport: Pick<PageTransport, 'namedTopics' | 'namedPages'>,
  id: string,
  code: string,
  signal?: AbortSignal,
): Promise<string> {
  const long = longTopicCode(id);
  const name = code.length < 8 ? long.slice(0, 8) : code;
  const named = await oneTopic(transport, name, signal).catch(() => undefined);
  return named?.topicId === id ? name : long;
}
