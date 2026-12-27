import { CornerDownRight, ExternalLink, FileText } from 'lucide-react';
import {
  use,
  useContext,
  useEffect,
  useMemo,
  useSyncExternalStore,
  type MouseEvent,
  type ReactNode,
} from 'react';
import { BrowserChip } from '@tmt/browser-ui/react';
import '@tmt/browser-ui/chips-action.css';
import { MAX_SOURCE, parseMarkdown } from '../markdown.js';
import {
  citedTopicPages,
  citesPageToken,
  projectReplyBlockReferences,
  ReplyBlockReferenceContext,
  ReplyPageReferenceContext,
  revealReplyBlock,
  type ReplyBlockReference,
  type ReplyBlockScope,
  type ReplyBlockSource,
  type ReplyPageReference,
  type ReplyPageScope,
  type ReplyRemoteReference,
} from '../reply-block-references.js';
import { OutsideLinkContext } from '../page-link-bar.js';
import { MarkdownText, PageLink } from './markdown-text.js';

/** The admitted parent supplies the current label and decides if the cited block can be jumped to. */
export function BlockReferenceChip({
  reference,
  scope,
  remove,
  removeDisabled,
}: {
  reference: ReplyBlockReference;
  /** The page's scope when the person presses. */
  scope(): ReplyBlockScope | undefined;
  remove?(): void;
  removeDisabled?: boolean;
}) {
  const { blockId, pageId, label, state } = reference;
  const jump = {
    'data-block-reference': blockId,
    'data-state': state,
    disabled: state !== 'live',
    'aria-label': state === 'live' ? `${pageId ? 'Open' : 'Jump to'} ${label}` : undefined,
    onClick: (event: MouseEvent<HTMLButtonElement>) => {
      const now = event.isTrusted && state === 'live' ? scope() : undefined;
      if (!now) return;
      if (pageId) now.openOtherTopic?.(pageId, blockId);
      else revealReplyBlock(now, blockId);
    },
  };
  const content = (
    <>
      {state === 'live' && <CornerDownRight aria-hidden="true" size="1em" />}
      <span className="reply-reference-label" title={label}>
        {label}
      </span>
    </>
  );
  return remove ? (
    <BrowserChip
      label={label}
      labelButton={jump}
      content={content}
      removeLabel={`Remove block reference: ${label}`}
      disabled={removeDisabled}
      onRemove={(event) => {
        if (event.isTrusted) remove();
      }}
    />
  ) : (
    <button {...jump} type="button" className="reply-block-reference">
      {content}
    </button>
  );
}

/** A cited page of this space (#7354): its icon and title, opening it as a page link does. */
export function PageReferenceChip({
  reference,
  scope,
}: {
  reference: ReplyPageReference;
  scope: ReplyPageScope;
}) {
  // A page the owner's list does not hold is named, never opened (#7542).
  if (reference.state === 'unavailable')
    return (
      <button
        type="button"
        className="reply-block-reference"
        data-page-reference={reference.pageId}
        data-state="unavailable"
        disabled
      >
        <span className="reply-reference-label" title={reference.label}>
          {reference.label}
        </span>
      </button>
    );
  return (
    <PageLink
      href={scope.hrefForPage(reference.pageId)}
      className="reply-block-reference reply-page-reference"
      data-page-reference={reference.pageId}
    >
      {reference.icon ? (
        <span aria-hidden="true">{reference.icon}</span>
      ) : (
        <FileText aria-hidden="true" />
      )}
      <span className="reply-reference-label" title={reference.label}>
        {reference.label}
      </span>
    </PageLink>
  );
}

/** A Colab page on a registered remote (#7354): named by its alias, opened only through the
 * confirmation bar. The URL stays in this handler; no attribute carries it. */
export function RemoteReferenceChip({
  reference,
  scope,
}: {
  reference: ReplyRemoteReference;
  scope: ReplyPageScope;
}) {
  return (
    <button
      type="button"
      className="reply-block-reference"
      onClick={(event) => {
        if (event.isTrusted) scope.openOutside?.(reference.href, event.currentTarget);
      }}
    >
      <ExternalLink aria-hidden="true" />
      <span className="reply-reference-label" title={reference.label}>
        {reference.label}
      </span>
    </button>
  );
}

export function useCitedTopicPages(
  value: string,
  scope?: Pick<ReplyBlockScope, 'readOtherTopics' | 'pageId'>,
) {
  const read = scope?.readOtherTopics;
  const pageId = scope?.pageId;
  useEffect(() => {
    if (read && pageId && value.length <= MAX_SOURCE && value.includes('colab://')) {
      read(citedTopicPages(value, pageId));
    }
  }, [value, read, pageId]);
}

/** A cited page token reads the owner's page list once, so a page opened directly names it. */
function useCitedPages(value: string, scope?: ReplyPageScope) {
  const read = scope?.readCatalogue;
  useEffect(() => {
    if (
      read &&
      value.length <= MAX_SOURCE &&
      value.includes('colab://page/') &&
      citesPageToken(value)
    )
      read();
  }, [value, read]);
}

type Projected = ReturnType<typeof projectReplyBlockReferences>;
const sameReferences = (one: Projected, other: Projected) =>
  one.references.length === other.references.length &&
  one.references.every((reference, index) => {
    const twin = other.references[index]!;
    return (
      reference.blockId === twin.blockId &&
      reference.pageId === twin.pageId &&
      reference.label === twin.label &&
      reference.state === twin.state
    );
  });

/** Reads a message's citations from the page's scope of the moment. The answer stays the same
 * object until one of them reads otherwise. */
export function citationReader(
  value: string,
  outside: boolean,
  source: ReplyBlockSource,
  pageScope?: ReplyPageScope,
) {
  const tree = parseMarkdown(value, location.origin, outside ? { outsideLinks: true } : undefined);
  let seen: ReplyBlockScope | undefined;
  let drawn:
    | {
        pageId?: string;
        readOtherTopics?: ReplyBlockScope['readOtherTopics'];
        projected?: Projected;
      }
    | undefined;
  return () => {
    const scope = source.get();
    if (drawn && scope === seen) return drawn;
    seen = scope;
    const projected =
      scope || pageScope ? projectReplyBlockReferences(tree, scope, pageScope) : undefined;
    if (
      !drawn?.projected ||
      !projected ||
      drawn.pageId !== scope?.pageId ||
      drawn.readOtherTopics !== scope?.readOtherTopics ||
      !sameReferences(drawn.projected, projected)
    )
      drawn = { pageId: scope?.pageId, readOtherTopics: scope?.readOtherTopics, projected };
    return drawn;
  };
}
const nothing = () => undefined;
const untold = () => () => {};

export function useBlockReferenceText(value: string) {
  const cites = value.length <= MAX_SOURCE && /colab:\/\/(?:block|page)\/|https?:\/\//u.test(value);
  const source = useContext(ReplyBlockReferenceContext);
  const pageScope = cites ? use(ReplyPageReferenceContext) : undefined;
  useCitedPages(value, pageScope);
  const outside = !!useContext(OutsideLinkContext);
  // The page's blocks change with each edit in it. A message hears of them only if it cites
  // something (#9243), and draws again only if a block that it cites reads otherwise (#9413).
  const read = useMemo(
    () => (cites ? citationReader(value, outside, source, pageScope) : nothing),
    [cites, value, outside, source, pageScope],
  );
  const drawn = useSyncExternalStore(cites ? source.subscribe : untold, read, read);
  const projected = drawn?.projected;
  const pageId = drawn?.pageId;
  useCitedTopicPages(
    value,
    pageId ? { pageId, readOtherTopics: drawn?.readOtherTopics } : undefined,
  );
  const chips = [
    ...(pageId && projected
      ? projected.references.map((reference) => (
          <BlockReferenceChip
            key={`${reference.pageId ?? pageId}/${reference.blockId}`}
            reference={reference}
            scope={source.get}
          />
        ))
      : []),
    ...(pageScope && projected
      ? projected.pages.map((reference) => (
          <PageReferenceChip key={reference.pageId} reference={reference} scope={pageScope} />
        ))
      : []),
    ...(pageScope && projected
      ? projected.remotes.map((reference) => (
          <RemoteReferenceChip key={reference.key} reference={reference} scope={pageScope} />
        ))
      : []),
  ];
  return { tree: projected?.body, references: chips.length ? chips : undefined };
}

/** The agent and human turns share citation projection. The body keeps the reply-specific byline. */
export function ReplyText({
  value,
  name,
  children,
}: {
  value: string;
  name: string;
  children(reply: { body: ReactNode; references?: ReactNode }): ReactNode;
}) {
  const { tree, references } = useBlockReferenceText(value);
  const body = (
    <MarkdownText
      value={value}
      tree={tree}
      names={[name]}
      data-testid="ask-reply"
      data-empty={value === ''}
    />
  );
  return children({ body, references });
}
