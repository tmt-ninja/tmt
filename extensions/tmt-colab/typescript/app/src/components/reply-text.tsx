import { useContext, useMemo, type ReactNode } from 'react';
import { MAX_SOURCE, parseMarkdown } from '../markdown.js';
import {
  projectReplyBlockReferences,
  ReplyBlockReferenceContext,
  revealReplyBlock,
} from '../reply-block-references.js';
import { MarkdownText } from './markdown-text.js';

/** The same verified agent reply projection feeds Chat and annotation histories. The turn places
 * the body and the cited blocks: Chat's bubble has its own row for the chips (#7026). */
export function ReplyText({
  value,
  name,
  children,
}: {
  value: string;
  name: string;
  children(reply: { body: ReactNode; references?: ReactNode }): ReactNode;
}) {
  const scope = useContext(ReplyBlockReferenceContext);
  const projected = useMemo(() => {
    if (!scope || value.length > MAX_SOURCE || !value.includes('colab://block/')) return undefined;
    return projectReplyBlockReferences(parseMarkdown(value, location.origin), scope);
  }, [value, scope]);
  const body = (
    <MarkdownText
      value={value}
      tree={projected?.body}
      names={[name]}
      data-testid="ask-reply"
      data-empty={value === ''}
    />
  );
  const references =
    scope && projected && projected.references.length > 0
      ? projected.references.map(({ blockId, label, state }) =>
          state === 'live' ? (
            <button
              type="button"
              className="reply-block-reference"
              data-block-reference={blockId}
              data-state={state}
              key={blockId}
              onClick={(event) => {
                // The page may have changed since the reply drew: only a block that is still
                // there now scrolls into view and flashes.
                if (event.isTrusted) revealReplyBlock(scope, blockId);
              }}
            >
              {`↳ Jump to ${label}`}
            </button>
          ) : (
            <button
              type="button"
              className="reply-block-reference"
              data-block-reference={blockId}
              data-state={state}
              key={blockId}
              disabled
            >
              {label}
            </button>
          ),
        )
      : undefined;
  return children({ body, references });
}
