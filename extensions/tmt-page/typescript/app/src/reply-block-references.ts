import { blockNode } from './later-blocks.js';
import { landOn } from './reading-place.js';
import {
  createContext,
  useContext,
  useEffect,
  useLayoutEffect,
  useState,
  useSyncExternalStore,
} from 'react';
import type { BlockRecord } from './block-model.js';
import { validMarkValue } from './blocks.js';
import type { Block, Inline } from './markdown.js';
import { classifyPageLink, colabLink } from './page-link-request.js';
import { workNumber } from './short-links.js';
import { text } from './strings.js';
import { isTopic, topicLabel, validTopicCode } from './topics.js';
import { PAGE_READ_MS, type MentionPages } from './mention-pages.js';
import { uncoverPage } from './use-page-panels.js';

export interface ReplyBlockReference {
  blockId: string;
  pageId?: string;
  label: string;
  /** `unavailable`: another page's block this browser read and did not find, or a page it may not
   * read (#7542). */
  state: 'live' | 'deleted' | 'unavailable';
}

export interface ReplyBlockScope {
  pageId: string;
  blocks: ReadonlyMap<string, BlockRecord>;
  rowIds?: ReadonlySet<string>;
  hrefForBlock?(id: string): string;
  /** Other pages' live blocks (topics by their code) from the same owner-only catalogue as the
   * page's other-page picker (#7542: every non-row block, not only topics). */
  otherTopics?: ReadonlyMap<string, ReadonlyMap<string, string>>;
  /** The other pages whose read finished: a block they lack is unavailable, not still loading. */
  settledPages?: ReadonlySet<string>;
  readOtherTopics?(ids: readonly string[]): void;
  openOtherTopic?(page: string, block: string): void;
  localBlocks?: false;
}

/** The scope of this moment. The object stays while the page changes, so a change of the page
 * draws only the readers whose own part of the scope changed (#9413). */
export class ReplyBlockSource {
  private readonly readers = new Set<() => void>();
  constructor(private scope?: ReplyBlockScope) {}
  readonly get = () => this.scope;
  readonly subscribe = (reader: () => void) => {
    this.readers.add(reader);
    return () => void this.readers.delete(reader);
  };
  set(scope: ReplyBlockScope | undefined) {
    if (this.scope === scope) return;
    this.scope = scope;
    for (const reader of this.readers) reader();
  }
}

export function useReplyBlockSource(scope: ReplyBlockScope | undefined) {
  const [source] = useState(() => new ReplyBlockSource(scope));
  useLayoutEffect(() => source.set(scope), [source, scope]);
  return source;
}

const NO_BLOCKS = new ReplyBlockSource();
/** Supplied by the trusted page parent from the current verified, visible block projection. */
export const ReplyBlockReferenceContext = createContext(NO_BLOCKS);

/** The whole scope, for the one composer: its reader draws again with each change of the page. */
export function useReplyBlockScope() {
  const source = useContext(ReplyBlockReferenceContext);
  return useSyncExternalStore(source.subscribe, source.get, source.get);
}

/** A cited page of this space, named from the space's page list (#7354). */
export interface ReplyPageReference {
  pageId: string;
  label: string;
  icon?: string;
  /** A page token the owner's page list does not hold (#7542): shown, never opened. */
  state?: 'unavailable';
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
  pages: ReadonlyMap<string, { title: string; icon?: string; workNumber?: string }>;
  /** The owner's page list from the gated catalogue, read on demand (#7542), so a page opened
   * directly still names the pages its citations cite. Absent until read. */
  catalogue?: ReadonlyMap<string, string>;
  readCatalogue?(): void;
  hrefForPage(id: string): string;
  /** The remotes this browser registered in Remote, alias by door origin: untrusted display data. */
  remotes?: ReadonlyMap<string, string>;
  /** Open an outside link through the confirmation bar, which the person confirms. */
  openOutside?(href: string, trigger: HTMLElement): void;
}

/** Supplied by the trusted page parent on every page kind, block and HTML alike. */
export const ReplyPageReferenceContext = createContext<ReplyPageScope | undefined>(undefined);

const MAX_REFERENCES = 16;
const ID = '[a-f0-9-]{36}';
/** A block (`colab://block/PAGE/BLOCK`, or `colab://page/PAGE#block-BLOCK` as agents write it) or
 * a page (`colab://page/PAGE`). */
const COLAB = `colab://(?:block/${ID}/${ID}|page/${ID}(?:#block-${ID})?)`;
/**
 * A citation in reply text (#7542): a Markdown link to a token, `[label](colab://…)`; a bare token
 * that no URL character or link label `[` touches, so CJK text, brackets and punctuation may; or
 * an http(s) link between spaces. A bare token ends at a space, a closing bracket or punctuation, ASCII or CJK.
 */
const REFERENCE = new RegExp(
  String.raw`\[([^[\]\n]{1,200})\]\((${COLAB})\)` +
    String.raw`|(?<![\w/.:#%[-])(${COLAB})(?=$|[\s)\]）」』】，。、；：！？]|[.,;:!?](?=$|[\s)\]）」』】]))` +
    String.raw`|(?<!\S)(https?://[^\s<>]+?)(?=$|\s|[.,;!?](?=$|\s))`,
  'gu',
);
const TOKEN =
  /^colab:\/\/(?:block\/([a-f0-9-]{36})\/|page\/([a-f0-9-]{36})#block-)([a-f0-9-]{36})$/u;
const PAGE_TOKEN = /^colab:\/\/page\/([a-f0-9-]{36})$/u;
/** The cited target of a match, and the label a Markdown link gave it. */
const target = (match: RegExpMatchArray) => ({
  value: match[2] ?? match[3] ?? match[4] ?? match[0],
  authored: match[1],
});
const tokenParts = (value: string) => {
  const token = TOKEN.exec(value);
  return token ? { pageId: (token[1] ?? token[2])!, blockId: token[3]! } : undefined;
};
const URL_BLOCK = /(?:[#?&]anchor=)block-([a-f0-9-]{36})$/u;

/** Cross-page block citations name blocks through the existing admitted owner-page source.
 * Wait for catalogue membership before opening a page, serialize reads, and bind them to the
 * active page. A target still loading stays literal; one a finished read lacks is unavailable
 * (#7542). The same list names cited pages on a page opened directly. */
export function useCrossPageTopics(source: MentionPages | undefined, page: string) {
  const [active, setActive] = useState<{
    source: MentionPages;
    page: string;
    read(ids: readonly string[]): void;
    list(): void;
  }>();
  const [result, setResult] = useState<{
    source: MentionPages;
    page: string;
    topics: Map<string, ReadonlyMap<string, string>>;
    settled: Set<string>;
    catalogue?: ReadonlyMap<string, string>;
  }>();

  useEffect(() => {
    if (!source) return;
    const life = new AbortController();
    const started = new Set<string>();
    const topics = new Map<string, ReadonlyMap<string, string>>();
    const settled = new Set<string>();
    let catalogue: ReadonlyMap<string, string> | undefined;
    const publish = () =>
      setResult({
        source,
        page,
        topics: new Map(topics),
        settled: new Set(settled),
        ...(catalogue ? { catalogue } : {}),
      });
    let allowed: Promise<ReadonlyMap<string, string>> | undefined;
    const listed = () =>
      (allowed ??= source
        .list(AbortSignal.any([life.signal, AbortSignal.timeout(PAGE_READ_MS)]))
        .then((pages) => {
          catalogue = new Map(pages.map((entry) => [entry.id, entry.title]));
          if (!life.signal.aborted) publish();
          return catalogue;
        }));
    let queue = Promise.resolve();
    const read = (ids: readonly string[]) => {
      for (const id of ids) {
        if (life.signal.aborted || started.size >= MAX_REFERENCES) break;
        if (id === page || started.has(id)) continue;
        started.add(id);
        queue = queue
          .then(async () => {
            if (life.signal.aborted) return;
            if (!(await listed()).has(id)) {
              if (life.signal.aborted) return;
              settled.add(id);
              publish();
              return;
            }
            const blocks = await source.blocks(
              id,
              AbortSignal.any([life.signal, AbortSignal.timeout(PAGE_READ_MS)]),
            );
            if (life.signal.aborted) return;
            const labels = new Map<string, string>();
            for (const block of blocks) {
              if (block.deleted || block.type === 'row') continue;
              const code = block.props.code;
              labels.set(
                block.id,
                isTopic(block) && validTopicCode(code)
                  ? topicLabel(code, block.text)
                  : blockLabel(block),
              );
            }
            topics.set(id, labels);
            settled.add(id);
            publish();
          })
          .catch(() => {});
      }
    };
    const list = () => void listed().catch(() => {});
    setActive({ source, page, read, list });
    return () => life.abort();
  }, [source, page]);

  const current = result?.source === source && result?.page === page ? result : undefined;
  const live = active?.source === source && active?.page === page ? active : undefined;
  return {
    readOtherTopics: live?.read,
    readCatalogue: live?.list,
    otherTopics: current?.topics,
    settledPages: current?.settled,
    catalogue: current?.catalogue,
  };
}

export function crossTopicPage(value: string, current: string): string | undefined {
  const token = tokenParts(value);
  if (
    token &&
    token.pageId !== current &&
    validMarkValue('block', `${token.pageId}/${token.blockId}`)
  )
    return token.pageId;
}

export function citedTopicPages(value: string, current: string): string[] {
  const pages = new Set<string>();
  for (const match of value.matchAll(REFERENCE)) {
    const page = crossTopicPage(target(match).value, current);
    if (page) pages.add(page);
    if (pages.size === MAX_REFERENCES) break;
  }
  return [...pages];
}

/** Whether a text cites a page by its token, so the owner's page list is worth reading. */
export function citesPageToken(value: string): boolean {
  for (const match of value.matchAll(REFERENCE))
    if (PAGE_TOKEN.test(target(match).value)) return true;
  return false;
}

/** A block's short name: a heading's text, else its first 40 characters, else its type. */
export function blockLabel(block: BlockRecord): string {
  const line = block.text?.trim().split(/\s+/u).join(' ');
  if (!line) return block.type;
  if (block.type === 'heading' || block.type === 'topic') return line;
  const characters = Array.from(line);
  return characters.length > 40 ? `${characters.slice(0, 40).join('')}…` : line;
}

/** Resolve either citation spelling against the admitted page, without opening the URL. */
export function blockReference(
  value: string,
  scope: ReplyBlockScope,
): ReplyBlockReference | undefined {
  const token = tokenParts(value);
  const blockId = token?.blockId ?? URL_BLOCK.exec(value)?.[1];
  const pageId = token?.pageId ?? scope.pageId;
  if (!blockId || !validMarkValue('block', `${pageId}/${blockId}`)) return;
  if (pageId !== scope.pageId) {
    const label = scope.otherTopics?.get(pageId)?.get(blockId);
    if (label !== undefined) return { pageId, blockId, label, state: 'live' };
    return scope.settledPages?.has(pageId)
      ? { pageId, blockId, label: text.replyReference.blockUnavailable, state: 'unavailable' }
      : undefined;
  }
  if (scope.localBlocks === false || (!token && value !== scope.hrefForBlock?.(blockId))) return;
  const block = scope.blocks.get(blockId);
  if (scope.rowIds?.has(blockId) || block?.type === 'row') return;
  return block && !block.deleted
    ? { blockId, label: blockLabel(block), state: 'live' }
    : { blockId, label: text.replyReference.deletedBlock, state: 'deleted' };
}

/**
 * The page a bare citation names (#7354): a token, or a Colab page link on the app's own origin,
 * which is the space's only Colab origin (#7353). A bare page link
 * names one listed page by ID prefix or work number; a reader link names the listed page its fragment's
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
  const number = workNumber(link.id);
  const named = [...scope.pages.keys()].filter((id) =>
    number ? scope.pages.get(id)?.workNumber === number : id.startsWith(link.id),
  );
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
  if (pageId === undefined) return;
  const page = scope.pages.get(pageId);
  if (page) return { pageId, label: page.title, ...(page.icon ? { icon: page.icon } : {}) };
  const listed = scope.catalogue?.get(pageId);
  if (listed !== undefined) return { pageId, label: listed || text.unknownPageTitle };
  // Only a token is cited by its full ID; a link the list cannot name stays the text it was.
  return scope.catalogue && PAGE_TOKEN.test(value)
    ? { pageId, label: text.replyReference.pageUnavailable, state: 'unavailable' }
    : undefined;
}

type Citation =
  | { kind: 'block'; key: string; label: string; block: ReplyBlockReference }
  | { kind: 'page'; key: string; label: string; page: ReplyPageReference }
  | { kind: 'remote'; key: string; label: string; remote: ReplyRemoteReference };

/** Every admitted citation in a text, in order, within one budget of distinct references. */
function citationRanges(value: string, blocks?: ReplyBlockScope, pages?: ReplyPageScope) {
  const references = new Set<string>();
  return [...value.matchAll(REFERENCE)].flatMap((match) => {
    const { value: cited, authored } = target(match);
    const block = blocks && blockReference(cited, blocks);
    const page = !block && pages ? pageReference(cited, pages) : undefined;
    const remote = !block && !page && pages ? remoteReference(cited, pages) : undefined;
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
    // In a sentence, a citation reads as its target's name; one this browser cannot name keeps the
    // label its author gave it.
    const unavailable = (block ?? page)?.state === 'unavailable';
    const inPlace = unavailable && authored ? authored : citation.label;
    return [{ citation, inPlace, start: match.index, end: match.index + match[0].length }];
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
        // Emphasis beside other text is inside a sentence: its citation reads in place (#7542).
        const children = inline(node.children, inPlace || nodes.length > 1);
        return children.length ? [{ ...node, children }] : [];
      }
      if (node.kind !== 'text') return [node];
      let bare = '';
      let labelled = '';
      let last = 0;
      for (const { citation, inPlace: name, start, end } of citationRanges(
        node.value,
        scope,
        pageScope,
      )) {
        if (!cited.has(citation.key) && cited.size === MAX_REFERENCES) continue;
        cited.set(citation.key, citation);
        const before = node.value.slice(last, start);
        bare += before;
        labelled += before + name;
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
  const node = blockNode(document.querySelector('.structured-page-stage'), blockId);
  if (!node || !node.getClientRects().length) return;
  uncoverPage(true);
  node.scrollIntoView({ block: 'center', behavior: 'instant' });
  markBlockArrival(node);
}

export function markBlockArrival(node: HTMLElement) {
  landOn(node);
  node.setAttribute('data-arrived', '');
  window.setTimeout(() => node.removeAttribute('data-arrived'), ARRIVAL_MS);
}
const ARRIVAL_MS = 1600;
