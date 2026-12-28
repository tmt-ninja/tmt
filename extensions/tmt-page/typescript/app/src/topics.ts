import type { BlockEntry } from './blocks.js';
import type { RegisteredAgent } from './question-registry.js';

/** A heading, or another block, as a topic sees it (#7243). */
export interface TopicItem {
  id: string;
  /** A heading's level; absent for any other block. */
  level?: number;
  /** Whether the heading is marked as a topic. */
  topic?: boolean;
  /** The topic block that this is, or is in (#9479). */
  within?: string;
}

/**
 * Each item inside a topic, mapped to its topic's heading: a topic is an H2 marked `topic`, and it
 * holds everything after it up to the next H2 (#7243). A topic block names its own members, and what
 * follows it is in none (#9479). The page's blocks give the surface; its
 * headings give the outline's groups.
 */
export function topicMembers(items: readonly TopicItem[]): Map<string, string> {
  const members = new Map<string, string>();
  let topic: string | undefined;
  for (const item of items) {
    if (item.within) {
      topic = undefined;
      members.set(item.id, item.within);
      continue;
    }
    if (item.level === 2) topic = item.topic ? item.id : undefined;
    if (topic) members.set(item.id, topic);
  }
  return members;
}

/** The agent that the topic around `id` has of its own (#9479), which its new comments and questions go
 * to instead of the page's owner; none outside such a topic. */
export function topicOwner(
  at: (id: string) => { type: string; props: Record<string, unknown>; parent: string } | undefined,
  id: string | undefined,
): RegisteredAgent | undefined {
  const seen = new Set<string>();
  while (id !== undefined && !seen.has(id)) {
    seen.add(id);
    const block = at(id);
    if (block?.type === 'topic') return block.props.owner as RegisteredAgent | undefined;
    id = block?.parent;
  }
  return undefined;
}

/** Whether a block is a topic: a topic block (#9479), or an H2 marked `topic` until it is converted. */
export function isTopic(block: { type: string; props: Record<string, unknown> }): boolean {
  return (
    block.type === 'topic' ||
    (block.type === 'heading' && block.props.level !== 3 && block.props.topic === true)
  );
}

export const topicDigits = (id: string) => id.replaceAll('-', '').toUpperCase();
export const validTopicCode = (code: unknown): code is string =>
  typeof code === 'string' && /^T-[A-F0-9]{4,32}$/.test(code);

/** Match the owner writer's legacy projection without requesting a write from the viewer. A topic block
 * without a code gets at least six digits: its code is its address in the space (#9479). */
export function topicCodes(
  blocks: Iterable<{ id: string; type: string; props: Record<string, unknown>; deleted?: boolean }>,
): Map<string, string> {
  const codes = new Map<string, string>();
  const pending = new Map<string, number>();
  for (const block of blocks) {
    if (block.type !== 'heading' && block.type !== 'topic') continue;
    if (validTopicCode(block.props.code)) codes.set(block.id, block.props.code);
    else if (!block.deleted && isTopic(block))
      pending.set(block.id, block.type === 'topic' ? 6 : 4);
  }
  const used = new Set(codes.values());
  for (const [id, shortest] of [...pending].sort(([a], [b]) => (a < b ? -1 : 1))) {
    const digits = topicDigits(id);
    if (!/^[A-F0-9]{32}$/.test(digits)) continue;
    for (let length = shortest; length <= digits.length; length++) {
      const candidate = `T-${digits.slice(0, length)}`;
      if (used.has(candidate)) continue;
      codes.set(id, candidate);
      used.add(candidate);
      break;
    }
  }
  return codes;
}

/** A topic's code on its page. */
export const topicCode = (blocks: Readonly<Record<string, BlockEntry>>, id: string) =>
  topicCodes(
    Object.entries(blocks).map(([at, { type, props, deleted }]) => ({
      id: at,
      type,
      props,
      deleted: deleted !== undefined,
    })),
  ).get(id)!;

/** Topic trigger and query, in the editor's UTF-16 offsets. */
export function topicQuery(value: string, caret: number) {
  const match = /(?:^|[^A-Za-z0-9_#])#T-([A-F0-9]{0,32})$/i.exec(value.slice(0, caret));
  return (
    match && { start: caret - match[1]!.length - 3, end: caret, query: match[1]!.toUpperCase() }
  );
}

export function topicLabel(code: string, title?: string): string {
  const heading = title?.trim().replace(/\s+/gu, ' ');
  return heading ? `${code} · ${heading}` : code;
}
