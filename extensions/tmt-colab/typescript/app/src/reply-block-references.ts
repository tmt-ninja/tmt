import { createContext } from 'react';
import type { BlockRecord } from './block-model.js';
import { validMarkValue } from './blocks.js';
import type { Block, Inline } from './markdown.js';

export interface ReplyBlockReference {
  blockId: string;
  label: string;
  state: 'live' | 'deleted';
}

interface ReplyBlockScope {
  pageId: string;
  blocks: ReadonlyMap<string, BlockRecord>;
}

/** Supplied by the trusted page parent from the current verified, visible block projection. */
export const ReplyBlockReferenceContext = createContext<ReplyBlockScope | undefined>(undefined);

const MAX_REFERENCES = 16;
const TOKEN = /(?<!\S)colab:\/\/block\/([a-f0-9-]{36})\/([a-f0-9-]{36})(?=$|\s|[.,;!?](?=$|\s))/gu;

function blockLabel(block: BlockRecord): string {
  const line = block.text?.trim().split(/\s+/u).join(' ');
  if (!line) return block.type;
  if (block.type === 'heading') return line;
  const characters = Array.from(line);
  return characters.length > 40 ? `${characters.slice(0, 40).join('')}…` : line;
}

/** Project the Markdown body for display, leaving the admitted reply string untouched. Code
 * and formatted links keep their literal text. Only this page's token can supply a chip. */
export function projectReplyBlockReferences(tree: readonly Block[], scope: ReplyBlockScope) {
  const references = new Map<string, ReplyBlockReference>();
  const inline = (nodes: readonly Inline[]): Inline[] =>
    nodes.flatMap((node): Inline[] => {
      if (node.kind === 'strong' || node.kind === 'emphasis') {
        const children = inline(node.children);
        return children.length ? [{ ...node, children }] : [];
      }
      if (node.kind !== 'text') return [node];
      const value = node.value.replace(TOKEN, (token, pageId: string, blockId: string) => {
        if (pageId !== scope.pageId || !validMarkValue('block', `${pageId}/${blockId}`))
          return token;
        if (references.has(blockId)) return '';
        if (references.size === MAX_REFERENCES) return token;
        const block = scope.blocks.get(blockId);
        references.set(
          blockId,
          block
            ? { blockId, label: blockLabel(block), state: 'live' }
            : { blockId, label: 'Deleted block', state: 'deleted' },
        );
        return '';
      });
      return value.trim() || value === node.value ? [{ ...node, value }] : [];
    });
  const bodies = (blocks: readonly Block[]): Block[] =>
    blocks.flatMap((block): Block[] => {
      switch (block.kind) {
        case 'paragraph': {
          const children = inline(block.children);
          return children.length ? [{ ...block, children }] : [];
        }
        case 'code':
          return [block];
        case 'quote': {
          const children = bodies(block.children);
          return children.length ? [{ ...block, children }] : [];
        }
        case 'list': {
          const items = block.items.map(bodies).filter((item) => item.length);
          return items.length ? [{ ...block, items }] : [];
        }
      }
    });
  return { body: bodies(tree), references: [...references.values()] };
}
