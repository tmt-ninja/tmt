/** A heading, or another block, as a topic sees it (#7243). */
export interface TopicItem {
  id: string;
  /** A heading's level; absent for any other block. */
  level?: number;
  /** Whether the heading is marked as a topic. */
  topic?: boolean;
}

/**
 * Each item inside a topic, mapped to its topic's heading: a topic is an H2 marked `topic`, and it
 * holds everything after it up to the next H2 (#7243). The page's blocks give the surface; its
 * headings give the outline's groups.
 */
export function topicMembers(items: readonly TopicItem[]): Map<string, string> {
  const members = new Map<string, string>();
  let topic: string | undefined;
  for (const item of items) {
    if (item.level === 2) topic = item.topic ? item.id : undefined;
    if (topic) members.set(item.id, topic);
  }
  return members;
}

/** Whether a heading block is a topic: an H2 marked `topic`. */
export function isTopic(block: { type: string; props: Record<string, unknown> }): boolean {
  return block.type === 'heading' && block.props.level !== 3 && block.props.topic === true;
}
