import type { AgentDestination } from './live-ask.js';
import type { ComposerEdit } from './components/message-composer-edit.js';

/** A creator may be known by identity before its machine is discovered. This is an editing
 * reference; every Send still requires one current admitted machine/agent destination. */
export type RecipientKey = { agent: string; machine?: string };
export function recipientMatches(reference: RecipientKey, candidate: RecipientKey): boolean {
  return (
    reference.agent === candidate.agent &&
    (reference.machine === undefined || reference.machine === candidate.machine)
  );
}
export const MESSAGE_RECIPIENT_LIMIT = 8;
/** The one rule for the lists that offer someone to ask (Chat's @ list, comment recipients and
 * question recipients): Core's person mark leaves the person out. Only the mark counts, never a
 * name or presence, and every other reader of the directory keeps the row. */
export function askable<T extends { person?: true }>(agents: readonly T[]): T[] {
  return agents.filter((agent) => !agent.person);
}
export function recipientId(key: RecipientKey) {
  return `${key.machine}:${key.agent}`;
}
export type MentionResolution = {
  mentions: NonNullable<ComposerEdit['mentions']>;
  unknown: string[];
  ambiguous: string[];
  ambiguousTokens: { name: string; range: { start: number; end: number } }[];
  unresolved: boolean;
};
const boundary = /[\s\p{P}\p{S}]/u;
const trigger = /(?:^|[^A-Za-z0-9_.+\-@＠])([@＠])/gu;

/** Exact typed tokens bind only to unique directory keys. Fuzzy suggestions never route. */
export function resolveMessageMentions(
  edit: ComposerEdit,
  agents: readonly AgentDestination[] | undefined,
  includeEnd = true,
): MentionResolution {
  const mentions = (edit.mentions ?? []).map((mention) => {
    if (mention.key.machine !== undefined) return mention;
    const matches = agents?.filter((agent) => recipientMatches(mention.key, agent));
    return matches?.length === 1
      ? { ...mention, key: { machine: matches[0].machine, agent: matches[0].agent } }
      : mention;
  });
  const unknown: string[] = [],
    ambiguous: string[] = [];
  let unresolved = false;
  const ambiguousTokens: MentionResolution['ambiguousTokens'] = [];
  for (const match of edit.value.matchAll(trigger)) {
    const start = match.index + match[0].length - 1;
    if (mentions.some((token) => start >= token.range.start && start < token.range.end)) continue;
    if (agents === undefined) {
      unresolved = true;
      continue;
    }
    const after = edit.value.slice(start + 1);
    const matches = agents.filter((agent) => {
      if (!after.startsWith(agent.agentName)) return false;
      const next = after[agent.agentName.length];
      return next === undefined ? includeEnd : boundary.test(next);
    });
    const longest = Math.max(0, ...matches.map((agent) => agent.agentName.length));
    const exact = matches.filter((agent) => agent.agentName.length === longest);
    if (exact.length === 1) {
      mentions.push({
        key: { machine: exact[0].machine, agent: exact[0].agent },
        range: { start, end: start + longest + 1 },
      });
    } else if (exact.length) {
      ambiguous.push(exact[0].agentName);
      ambiguousTokens.push({
        name: exact[0].agentName,
        range: { start, end: start + longest + 1 },
      });
    } else {
      const name = after.split(/[\s.,!?;:()[\]{}。！？、，；：「」@＠]/u)[0];
      if (name) unknown.push(name);
    }
  }
  return {
    mentions: mentions.sort((a, b) => a.range.start - b.range.start),
    unknown,
    ambiguous,
    ambiguousTokens,
    unresolved,
  };
}

/** Presentation policy only. Remote and the signed Ask owner retain effect admission. */
export function messageRecipient({
  writable,
  edit,
  destinations,
}: {
  writable: boolean;
  edit: ComposerEdit;
  destinations?: readonly AgentDestination[];
}) {
  const resolution = resolveMessageMentions(edit, destinations);
  const keys = resolution.mentions.filter(
    (mention, index, all) =>
      all.findIndex((other) => recipientId(other.key) === recipientId(mention.key)) === index,
  );
  const agents: AgentDestination[] = [];
  const unavailable: string[] = [];
  for (const token of keys) {
    const matches = destinations?.filter((agent) => recipientId(agent) === recipientId(token.key));
    if (matches?.length === 1 && matches[0].online === 'online') agents.push(matches[0]);
    else unavailable.push(edit.value.slice(token.range.start + 1, token.range.end));
  }
  const allowed =
    writable &&
    !resolution.unresolved &&
    !resolution.ambiguous.length &&
    !unavailable.length &&
    keys.length <= MESSAGE_RECIPIENT_LIMIT;
  return {
    ...resolution,
    agents,
    unavailable,
    tooMany: keys.length > MESSAGE_RECIPIENT_LIMIT,
    allowed,
  };
}

/** Chips keep explicit directory keys. The existing recipient policy revalidates those keys. */
export function recipientEdit(recipients: readonly AgentDestination[]): ComposerEdit {
  let value = '';
  const mentions: NonNullable<ComposerEdit['mentions']> = [];
  for (const recipient of recipients) {
    const start = value.length;
    value += `@${recipient.agentName}`;
    mentions.push({
      key: { machine: recipient.machine, agent: recipient.agent },
      range: { start, end: value.length },
    });
    value += ' ';
  }
  return { value, mentions };
}
