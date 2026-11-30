import { useContext, useMemo } from 'react';
import { MAX_SOURCE, parseMarkdown } from '../markdown.js';
import {
  projectReplyBlockReferences,
  ReplyBlockReferenceContext,
} from '../reply-block-references.js';
import { MarkdownText } from './markdown-text.js';

/** The same verified agent reply projection feeds Chat and annotation histories. */
export function ReplyText({ value, name }: { value: string; name: string }) {
  const scope = useContext(ReplyBlockReferenceContext);
  const projected = useMemo(() => {
    if (!scope || value.length > MAX_SOURCE || !value.includes('colab://block/')) return undefined;
    return projectReplyBlockReferences(parseMarkdown(value, location.origin), scope);
  }, [value, scope]);
  return (
    <>
      <MarkdownText
        value={value}
        tree={projected?.body}
        names={[name]}
        data-testid="ask-reply"
        data-empty={value === ''}
      />
      {projected && projected.references.length > 0 && (
        <div className="reply-block-references">
          {projected.references.map(({ blockId, label, state }) => (
            <span
              className="reply-block-reference"
              data-block-reference={blockId}
              data-state={state}
              key={blockId}
            >
              {state === 'live' ? `↳ Jump to ${label}` : label}
            </span>
          ))}
        </div>
      )}
    </>
  );
}
