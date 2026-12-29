import type { PageAsk } from './ask-panel.js';
import { copiedMessage, type StoredDraft } from './draft-store.js';
import { isOwnDiscussionWriter, type ThreadView } from './thread-records.js';
import { conversationAsks } from './thread-store.js';
import { createContext } from 'react';

/** An agent that a stored message names and was never asked. */
export interface UnaskedAgent {
  machine: string;
  agent: string;
  agentName: string;
}

/**
 * The agents that the message of an arrived copy still has to reach (#9803). The page closed between
 * the write and the Asks, or before it knew of the write; the copy is all that names them then. Only
 * this device's own message counts, as no other device can ask for it.
 */
export function unaskedAgents(
  key: string,
  { value, mentions }: StoredDraft,
  threads: readonly ThreadView[],
  asks: readonly PageAsk[],
  deviceId: string | undefined,
): UnaskedAgent[] {
  const message = copiedMessage(key);
  const thread = threads.find(({ comments }) =>
    comments.some((comment) => comment.messageId === message),
  );
  const comment = thread?.comments.find(({ messageId }) => messageId === message);
  if (!thread || thread.deleted || !comment || comment.deleted) return [];
  if (!isOwnDiscussionWriter(comment.ref.writer, deviceId)) return [];
  const asked = conversationAsks(thread, asks).filter((ask) => ask.messageIds?.includes(message));
  const agents = new Map<string, UnaskedAgent>();
  for (const { key: to, range } of mentions ?? [])
    if (
      to.machine !== undefined &&
      !asked.some((ask) => ask.machine === to.machine && ask.agent === to.agent)
    )
      agents.set(`${to.machine}:${to.agent}`, {
        machine: to.machine,
        agent: to.agent,
        agentName: value.slice(range.start + 1, range.end),
      });
  return [...agents.values()];
}

/** The agents not asked yet by message ID, for the message itself to say so. */
export type UnaskedAgents = ReadonlyMap<string, readonly UnaskedAgent[]>;
export const NONE_UNASKED: UnaskedAgents = new Map();
export const UnaskedAgentsContext = createContext(NONE_UNASKED);
