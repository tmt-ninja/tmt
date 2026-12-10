import { createContext, useEffect, useState } from 'react';
import type { BlockRecord } from './block-model.js';
import { validMarkValue } from './blocks.js';
import type { Block, Inline } from './markdown.js';
import { classifyPageLink, colabLink } from './page-link-request.js';
import { text } from './strings.js';
import { isTopic, topicLabel, validTopicCode } from './topics.js';
import { PAGE_READ_MS, type MentionPages } from './mention-pages.js';

export interface ReplyBlockReference {
  blockId: string;
  pageId?: string;
  label: string;
  state: 'live' | 'deleted';
}

export interface ReplyBlockScope {
  pageId: string;
  blocks: ReadonlyMap<string, BlockRecord>;
  rowIds?: ReadonlySet<string>;
  hrefForBlock?(id: string): string;
  /** The same owner-only catalogue used by the page's other-page picker. */
  otherTopics?: ReadonlyMap<string, ReadonlyMap<string, string>>;
  readOtherTopics?(ids: readonly string[]): void;
  openOtherTopic?(page: string, block: string): void;
  localBlocks?: false;
}

/** Supplied by the trusted page parent from the current verified, visible block projection. */
export const ReplyBlockReferenceContext = createContext<ReplyBlockScope | undefined>(undefined);

/** A cited page of this space, named from the space's page list (#7354). */
export interface ReplyPageReference {
  pageId: string;
  label: string;
  icon?: string;
}

/** A Colab page link on a remote this browser registered (#7354): another space, so it is named
 * by the remote's alias only. Its URL stays in memory for the confirmation bar, never in the DOM. */
export interface ReplyRemoteReference {
  key: string;
  label: string;
  href: string;
}

export interface ReplyPageScope {
  /** The pages a citation may name, by full ID: the list the space home last loaded, and the open
   * page. Any other ID stays the text its author wrote. */
  pages: ReadonlyMap<string, { title: string; icon?: string }>;
  hrefForPage(id: string): string;
  /** The remotes this browser registered in Remote, alias by door origin: untrusted display data. */
  remotes?: ReadonlyMap<string, string>;
  /** Open an outside link through the confirmation bar, which the person confirms. */
  openOutside?(href: string, trigger: HTMLElement): void;
}

/** Supplied by the trusted page parent on every page kind, block and HTML alike. */
export const ReplyPageReferenceContext = createContext<ReplyPageScope | undefined>(undefined);

const MAX_REFERENCES = 16;
const REFERENCE =
  /(?<!\S)(?:colab:\/\/block\/[a-f0-9-]{36}\/[a-f0-9-]{36}|colab:\/\/page\/[a-f0-9-]{36}|https?:\/\/[^\s<>]+?)(?=$|\s|[.,;!?](?=$|\s))/gu;
const TOKEN = /^colab:\/\/block\/([a-f0-9-]{36})\/([a-f0-9-]{36})$/u;
const PAGE_TOKEN = /^colab:\/\/page\/([a-f0-9-]{36})$/u;
const URL_BLOCK = /(?:[#?&]anchor=)block-([a-f0-9-]{36})$/u;

/** Cross-page block citations name topics through the existing admitted owner-page source.
 * Wait for catalogue membership before opening a page, serialize reads, and bind them to the
 * active page. Unknown, inaccessible and non-topic targets remain literal. */
export function useCrossPageTopics(source: MentionPages | undefined, page: string) {
  const [active, setActive] = useState<{
    source: MentionPages;
    page: string;
    read(ids: readonly string[]): void;
  }>();
  const [result, setResult] = useState<{
    source: MentionPages;
    page: string;
    topics: Map<string, ReadonlyMap<string, string>>;
  }>();

  useEffect(() => {
    if (!source) return;
    const life = new AbortController();
    const started = new Set<string>();
    const topics = new Map<string, ReadonlyMap<string, string>>();
    let allowed: Promise<ReadonlySet<string>> | undefined;
    let queue = Promise.resolve();
    const read = (ids: readonly string[]) => {
      for (const id of ids) {
        if (life.signal.aborted || started.size >= MAX_REFERENCES) break;
        if (id === page || started.has(id)) continue;
        started.add(id);
        queue = queue
          .then(async () => {
            if (life.signal.aborted) return;
            allowed ??= source
              .list(AbortSignal.any([life.signal, AbortSignal.timeout(PAGE_READ_MS)]))
              .then((pages) => new Set(pages.map((entry) => entry.id)));
            if (!(await allowed).has(id) || life.signal.aborted) return;
            const blocks = await source.blocks(
              id,
              AbortSignal.any([life.signal, AbortSignal.timeout(PAGE_READ_MS)]),
            );
            if (life.signal.aborted) return;
            const labels = new Map<string, string>();
            for (const block of blocks) {
              if (!isTopic(block)) continue;
              const code = block.props.code;
              labels.set(
                block.id,
                validTopicCode(code) ? topicLabel(code, block.text) : blockLabel(block),
              );
            }
            topics.set(id, labels);
            setResult({ source, page, topics: new Map(topics) });
          })
          .catch(() => {});
      }
    };
    setActive({ source, page, read });
    return () => life.abort();
  }, [source, page]);

  return {
    readOtherTopics: active?.source === source && active?.page === page ? active.read : undefined,
    otherTopics: result?.source === source && result?.page === page ? result.topics : undefined,
  };
}

export function crossTopicPage(value: string, current: string): string | undefined {
  const token = TOKEN.exec(value);
  if (token && token[1] !== current && validMarkValue('block', `${token[1]}/${token[2]}`))
    return token[1];
}

export function citedTopicPages(value: string, current: string): string[] {
  const pages = new Set<string>();
  for (const match of value.matchAll(REFERENCE)) {
    const page = crossTopicPage(match[0], current);
    if (page) pages.add(page);
    if (pages.size === MAX_REFERENCES) break;
  }
  return [...pages];
}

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
  const pageId = token?.[1] ?? scope.pageId;
  if (!blockId || !validMarkValue('block', `${pageId}/${blockId}`)) return;
  if (pageId !== scope.pageId) {
    const label = scope.otherTopics?.get(pageId)?.get(blockId);
    return label === undefined ? undefined : { pageId, blockId, label, state: 'live' };
  }
  if (scope.localBlocks === false || (!token && value !== scope.hrefForBlock?.(blockId))) return;
  const block = scope.blocks.get(blockId);
  if (scope.rowIds?.has(blockId) || block?.type === 'row') return;
  return block && !block.deleted
    ? { blockId, label: blockLabel(block), state: 'live' }
    : { blockId, label: 'Deleted block', state: 'deleted' };
}

/**
 * The page a bare citation names (#7354): a token, or a Colab page link on the app's own origin,
 * which is the space's only Colab origin (#7353). A `/p/` or `/colab/p/` link with no fragment
 * names the one listed page its ID starts; a reader link names the listed page its fragment's
 * `page=` names. Only the page ID leaves here, never the reader link's fragment.
 */
function citedPageId(value: string, scope: ReplyPageScope): string | undefined {
  const token = PAGE_TOKEN.exec(value)?.[1];
  if (token) return token;
  const link = colabLink(value);
  if (!link || link.origin !== globalThis.location?.origin) return;
  if (link.kind === 'reader') {
    const pageId = new URLSearchParams(link.hash.slice(1)).get('page');
    return pageId !== null && scope.pages.has(pageId) ? pageId : undefined;
  }
  if (link.hash) return;
  const named = [...scope.pages.keys()].filter((id) => id.startsWith(link.id));
  return named.length === 1 ? named[0] : undefined;
}

/** A Colab page link on a registered remote's door, when the confirmation bar would open it. */
export function remoteReference(
  value: string,
  scope: ReplyPageScope,
): ReplyRemoteReference | undefined {
  const link = colabLink(value);
  const alias =
    link && link.origin !== globalThis.location?.origin && scope.remotes?.get(link.origin);
  if (!alias || classifyPageLink(value, globalThis.location.href, undefined).kind !== 'external')
    return;
  const path = value.slice(link.origin.length).split('#')[0]!;
  return { key: `remote:${link.origin}${path}`, label: text.remotePageChip(alias), href: value };
}

/** Name a cited page from the space's page list; an unlisted page is no reference. */
export function pageReference(
  value: string,
  scope: ReplyPageScope,
): ReplyPageReference | undefined {
  const pageId = citedPageId(value, scope);
  const page = pageId === undefined ? undefined : scope.pages.get(pageId);
  if (!page) return;
  return { pageId: pageId!, label: page.title, ...(page.icon ? { icon: page.icon } : {}) };
}

type Citation =
  | { kind: 'block'; key: string; label: string; block: ReplyBlockReference }
  | { kind: 'page'; key: string; label: string; page: ReplyPageReference }
  | { kind: 'remote'; key: string; label: string; remote: ReplyRemoteReference };

/** Every admitted citation in a text, in order, within one budget of distinct references. */
function citationRanges(value: string, blocks?: ReplyBlockScope, pages?: ReplyPageScope) {
  const references = new Set<string>();
  return [...value.matchAll(REFERENCE)].flatMap((match) => {
    const block = blocks && blockReference(match[0], blocks);
    const page = !block && pages ? pageReference(match[0], pages) : undefined;
    const remote = !block && !page && pages ? remoteReference(match[0], pages) : undefined;
    const citation: Citation | undefined = block
      ? {
          kind: 'block',
          key: `block:${block.pageId ?? blocks?.pageId}/${block.blockId}`,
          label: block.label,
          block,
        }
      : page
        ? { kind: 'page', key: `page:${page.pageId}`, label: page.label, page }
        : remote
          ? { kind: 'remote', key: remote.key, label: remote.label, remote }
          : undefined;
    if (!citation || (!references.has(citation.key) && references.size === MAX_REFERENCES))
      return [];
    references.add(citation.key);
    return [{ citation, start: match.index, end: match.index + match[0].length }];
  });
}

export function blockReferenceRanges(value: string, scope: ReplyBlockScope) {
  return citationRanges(value, scope).flatMap(({ citation, start, end }) =>
    citation.kind === 'block' ? [{ reference: citation.block, start, end }] : [],
  );
}

/** Project the Markdown body for display, leaving the admitted reply string untouched. Code
 * and formatted links keep their literal text. Only admitted references can supply a chip. */
export function projectReplyBlockReferences(
  tree: readonly Block[],
  scope?: ReplyBlockScope,
  pageScope?: ReplyPageScope,
) {
  const cited = new Map<string, Citation>();
  // A table cell containing just a citation still reads as the cited name.
  const inline = (nodes: readonly Inline[], inPlace = false): Inline[] =>
    nodes.flatMap((node): Inline[] => {
      if (node.kind === 'strong' || node.kind === 'emphasis') {
        const children = inline(node.children, inPlace);
        return children.length ? [{ ...node, children }] : [];
      }
      if (node.kind !== 'text') return [node];
      let bare = '';
      let labelled = '';
      let last = 0;
      for (const { citation, start, end } of citationRanges(node.value, scope, pageScope)) {
        if (!cited.has(citation.key) && cited.size === MAX_REFERENCES) continue;
        cited.set(citation.key, citation);
        const before = node.value.slice(last, start);
        bare += before;
        labelled += before + citation.label;
        last = end;
      }
      if (!last) return [node];
      const rest = node.value.slice(last);
      // Citations on lines of their own belong to the chips alone; one inside a sentence reads as
      // its block's name there, so the sentence never keeps a gap (#7026).
      return inPlace || (bare + rest).trim() ? [{ ...node, value: labelled + rest }] : [];
    });
  const bodies = (blocks: readonly Block[]): Block[] =>
    blocks.flatMap((block): Block[] => {
      switch (block.kind) {
        case 'paragraph':
        case 'heading': {
          const children = inline(block.children);
          return children.length ? [{ ...block, children }] : [];
        }
        case 'table': {
          const cell = (children: readonly Inline[]) => inline(children, true);
          return [
            { ...block, head: block.head.map(cell), rows: block.rows.map((row) => row.map(cell)) },
          ];
        }
        case 'code':
        case 'divider':
          return [block];
        case 'quote': {
          const children = bodies(block.children);
          return children.length ? [{ ...block, children }] : [];
        }
        case 'list': {
          const items = block.items
            .map((item) => ({ ...item, blocks: bodies(item.blocks) }))
            .filter((item) => item.blocks.length);
          return items.length ? [{ ...block, items }] : [];
        }
      }
    });
  const body = bodies(tree);
  const citations = [...cited.values()];
  return {
    body,
    references: citations.flatMap((citation) =>
      citation.kind === 'block' ? [citation.block] : [],
    ),
    pages: citations.flatMap((citation) => (citation.kind === 'page' ? [citation.page] : [])),
    remotes: citations.flatMap((citation) => (citation.kind === 'remote' ? [citation.remote] : [])),
  };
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
