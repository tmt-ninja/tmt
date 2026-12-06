import { CornerDownRight } from 'lucide-react';
import { useContext, useMemo, type ReactNode } from 'react';
import { MAX_SOURCE, parseMarkdown } from '../markdown.js';
import {
  projectReplyBlockReferences,
  ReplyBlockReferenceContext,
  revealReplyBlock,
  type ReplyBlockReference,
  type ReplyBlockScope,
} from '../reply-block-references.js';
import { MarkdownText } from './markdown-text.js';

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
      <span>{label}</span>
    </button>
  );
}

export function useBlockReferenceText(value: string) {
  const scope = useContext(ReplyBlockReferenceContext);
  const projected = useMemo(
    () =>
      scope && value.length <= MAX_SOURCE && /colab:\/\/block\/|https?:\/\//u.test(value)
        ? projectReplyBlockReferences(parseMarkdown(value, location.origin), scope)
        : undefined,
    [value, scope],
  );
  const references =
    scope && projected?.references.length
      ? projected.references.map((reference) => (
          <BlockReferenceChip key={reference.blockId} reference={reference} scope={scope} />
        ))
      : undefined;
  return { tree: projected?.body, references };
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
