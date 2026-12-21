import { useContext } from 'react';
import { AgentPresentation } from '../agent-directory.js';
import { AgentChip } from './agent-chip.js';
import { ConversationPresentation } from './conversation-presentation.js';
/** Cosmetic tokens only; sender labels and message text grant no recipient authority. The chip's
 * icon takes the place of the typed `@`; in the Discussion view a mention is the composer's soft tag,
 * without its remove control.
 * A name with a space stays one chip when the caller or the presentation directory knows it. */
const MAX_PATTERN_CACHE = 64;
const patternCache = new Map<string, RegExp>();

function mentionPattern(labels: readonly string[]) {
  const key = labels.join('\0');
  const cached = patternCache.get(key);
  if (cached) return cached;
  const known = labels.length ? `(?:${labels.join('|')})(?=$|[^\\p{L}\\p{N}_-])|` : '';
  const token = `${known}[\\p{L}\\p{N}_](?:[\\p{L}\\p{N}_.-]*[\\p{L}\\p{N}_-])?`;
  const pattern = new RegExp(`(?<![A-Za-z0-9_.+\\-@＠])([@＠](?:${token}))`, 'u');
  if (patternCache.size >= MAX_PATTERN_CACHE) patternCache.clear();
  patternCache.set(key, pattern);
  return pattern;
}

export function MessageText({ value, names = [] }: { value: string; names?: readonly string[] }) {
  const directory = useContext(AgentPresentation);
  const tag = useContext(ConversationPresentation) === 'discussion';
  if (!value.includes('@') && !value.includes('＠')) return value;
  const labels = [
    ...new Set([...names, ...directory.map((agent) => agent.agentName)].filter(Boolean)),
  ]
    .sort((a, b) => b.length - a.length)
    .map((name) => name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'));
  return value
    .split(mentionPattern(labels))
    .map((part, index) =>
      index % 2 === 1 ? (
        tag ? (
          <AgentChip name={`@${part.slice(1)}`} variant="chip" mark={false} key={index} />
        ) : (
          <AgentChip name={part.slice(1)} key={index} />
        )
      ) : (
        part
      ),
    );
}
