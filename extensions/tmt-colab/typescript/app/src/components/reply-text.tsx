import { CornerDownRight, ExternalLink, FileText } from 'lucide-react';
import { useContext, useMemo, type ReactNode } from 'react';
import { MAX_SOURCE, parseMarkdown } from '../markdown.js';
import {
  projectReplyBlockReferences,
  ReplyBlockReferenceContext,
  ReplyPageReferenceContext,
  revealReplyBlock,
  type ReplyBlockReference,
  type ReplyBlockScope,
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
}: {
  reference: ReplyBlockReference;
  scope: ReplyBlockScope;
}) {
  const { blockId, label, state } = reference;
  return (
    <button
      type="button"
      className="reply-block-reference"
      data-block-reference={blockId}
      data-state={state}
      disabled={state === 'deleted'}
      aria-label={state === 'live' ? `Jump to ${label}` : undefined}
      onClick={(event) => {
        if (event.isTrusted && state === 'live') revealReplyBlock(scope, blockId);
      }}
    >
      {state === 'live' && <CornerDownRight aria-hidden="true" />}
      <span className="reply-reference-label" title={label}>
        {label}
      </span>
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

export function useBlockReferenceText(value: string) {
  const scope = useContext(ReplyBlockReferenceContext);
  const pageScope = useContext(ReplyPageReferenceContext);
  const outside = useContext(OutsideLinkContext);
  const projected = useMemo(
    () =>
      (scope || pageScope) &&
      value.length <= MAX_SOURCE &&
      /colab:\/\/(?:block|page)\/|https?:\/\//u.test(value)
        ? projectReplyBlockReferences(
            parseMarkdown(value, location.origin, outside ? { outsideLinks: true } : undefined),
            scope,
            pageScope,
          )
        : undefined,
    [value, scope, pageScope, outside],
  );
  const chips = [
    ...(scope && projected
      ? projected.references.map((reference) => (
          <BlockReferenceChip key={reference.blockId} reference={reference} scope={scope} />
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
