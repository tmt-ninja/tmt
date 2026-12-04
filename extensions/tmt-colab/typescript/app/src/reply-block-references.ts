import { createContext } from 'react';
import type { BlockRecord } from './block-model.js';
import { validMarkValue } from './blocks.js';
import type { Block, Inline } from './markdown.js';

export interface ReplyBlockReference {
  blockId: string;
  label: string;
  state: 'live' | 'deleted';
}

export interface ReplyBlockScope {
  pageId: string;
  blocks: ReadonlyMap<string, BlockRecord>;
  rowIds?: ReadonlySet<string>;
  hrefForBlock?(id: string): string;
}

/** Supplied by the trusted page parent from the current verified, visible block projection. */
export const ReplyBlockReferenceContext = createContext<ReplyBlockScope | undefined>(undefined);

const MAX_REFERENCES = 16;
const REFERENCE =
  /(?<!\S)(?:colab:\/\/block\/[a-f0-9-]{36}\/[a-f0-9-]{36}|https?:\/\/[^\s<>]+?)(?=$|\s|[.,;!?](?=$|\s))/gu;
const TOKEN = /^colab:\/\/block\/([a-f0-9-]{36})\/([a-f0-9-]{36})$/u;
const URL_BLOCK = /(?:[#?&]anchor=)block-([a-f0-9-]{36})$/u;

/** A block's short name: a heading's text, else its first 40 characters, else its type. */
export function blockLabel(block: BlockRecord): string {
  const line = block.text?.trim().split(/\s+/u).join(' ');
  if (!line) return block.type;
  if (block.type === 'heading') return line;
  const characters = Array.from(line);
  return characters.length > 40 ? `${characters.slice(0, 40).join('')}…` : line;
}

/** Resolve either citation spelling against the admitted page, without opening the URL. */
export function blockReference(
  value: string,
  scope: ReplyBlockScope,
): ReplyBlockReference | undefined {
  const token = TOKEN.exec(value);
  const blockId = token?.[2] ?? URL_BLOCK.exec(value)?.[1];
  if (!blockId || !validMarkValue('block', `${scope.pageId}/${blockId}`)) return;
  if (token ? token[1] !== scope.pageId : value !== scope.hrefForBlock?.(blockId)) return;
  const block = scope.blocks.get(blockId);
  if (scope.rowIds?.has(blockId) || block?.type === 'row') return;
  return block && !block.deleted
    ? { blockId, label: blockLabel(block), state: 'live' }
    : { blockId, label: 'Deleted block', state: 'deleted' };
}

export function blockReferenceRanges(value: string, scope: ReplyBlockScope) {
  const references = new Set<string>();
  return [...value.matchAll(REFERENCE)].flatMap((match) => {
    const reference = blockReference(match[0], scope);
    if (!reference || (!references.has(reference.blockId) && references.size === MAX_REFERENCES))
      return [];
    references.add(reference.blockId);
    return [{ reference, start: match.index, end: match.index + match[0].length }];
  });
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
      let bare = '';
      let labelled = '';
      let last = 0;
      for (const { reference, start, end } of blockReferenceRanges(node.value, scope)) {
        if (!references.has(reference.blockId) && references.size === MAX_REFERENCES) continue;
        references.set(reference.blockId, reference);
        const before = node.value.slice(last, start);
        bare += before;
        labelled += before + reference.label;
        last = end;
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
  markBlockArrival(node);
}

export function markBlockArrival(node: HTMLElement) {
  node.setAttribute('data-arrived', '');
  window.setTimeout(() => node.removeAttribute('data-arrived'), ARRIVAL_MS);
}
const ARRIVAL_MS = 1600;
