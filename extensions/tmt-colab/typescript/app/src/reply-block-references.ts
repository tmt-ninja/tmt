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

/** A block's short name: a heading's text, else its first 40 characters, else its type. */
export function blockLabel(block: BlockRecord): string {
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
  // The label an admitted token reads as, or undefined to leave the token as text.
  const admit = (pageId: string, blockId: string): string | undefined => {
    if (pageId !== scope.pageId || !validMarkValue('block', `${pageId}/${blockId}`))
      return undefined;
    const known = references.get(blockId);
    if (known) return known.label;
    if (references.size === MAX_REFERENCES) return undefined;
    const block = scope.blocks.get(blockId);
    const reference: ReplyBlockReference = block
      ? { blockId, label: blockLabel(block), state: 'live' }
      : { blockId, label: 'Deleted block', state: 'deleted' };
    references.set(blockId, reference);
    return reference.label;
  };
  const inline = (nodes: readonly Inline[]): Inline[] =>
    nodes.flatMap((node): Inline[] => {
      if (node.kind === 'strong' || node.kind === 'emphasis') {
        const children = inline(node.children);
        return children.length ? [{ ...node, children }] : [];
      }
      if (node.kind !== 'text') return [node];
      let bare = '';
      let labelled = '';
      let last = 0;
      for (const match of node.value.matchAll(TOKEN)) {
        const label = admit(match[1], match[2]);
        if (label === undefined) continue;
        const before = node.value.slice(last, match.index);
        bare += before;
        labelled += before + label;
        last = match.index + match[0].length;
      }
      if (!last) return [node];
      const rest = node.value.slice(last);
      // Citations on lines of their own belong to the chips alone; one inside a sentence reads as
      // its block's name there, so the sentence never keeps a gap (#7026).
      return (bare + rest).trim() ? [{ ...node, value: labelled + rest }] : [];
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

/** Scroll a cited block into view and mark its arrival, only when the page shows it now: a reply
 * drawn earlier may cite a block that has since moved out of view or gone (#7056, #7026). */
export function revealReplyBlock(scope: ReplyBlockScope, blockId: string) {
  if (!scope.blocks.has(blockId)) return;
  const node = document.querySelector<HTMLElement>(
    `.structured-page-stage [data-block-id="${CSS.escape(blockId)}"]`,
  );
  if (!node || !node.getClientRects().length) return;
  node.scrollIntoView({ block: 'center', behavior: 'instant' });
  node.setAttribute('data-arrived', '');
  window.setTimeout(() => node.removeAttribute('data-arrived'), ARRIVAL_MS);
}
const ARRIVAL_MS = 1600;
