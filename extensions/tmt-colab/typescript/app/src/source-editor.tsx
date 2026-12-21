import { useRef, useState, type ComponentPropsWithRef, type ReactNode } from 'react';
import { text } from './strings.js';
import './source-editor.css';

/** An edit or another copy invalidates even a clipboard write still in flight. */
export function useDraftCopy() {
  const [copied, setCopied] = useState<'copied' | 'failed' | null>(null);
  const pending = useRef<Promise<void> | null>(null);
  function resetCopy() {
    pending.current = null;
    setCopied(null);
  }
  async function copy(value: string) {
    resetCopy();
    if (!navigator.clipboard) {
      setCopied('failed');
      return;
    }
    const write = navigator.clipboard.writeText(value);
    pending.current = write;
    const result = await write.then(
      () => 'copied' as const,
      () => 'failed' as const,
    );
    if (pending.current === write) setCopied(result);
  }
  return { copied, resetCopy, copy };
}

/** Presentation shared by the owner and editor link; each caller retains its draft and save. */
export function SourceEditor({
  changed,
  editor,
  children,
}: {
  changed: boolean;
  editor: ComponentPropsWithRef<'textarea'>;
  children?: ReactNode;
}) {
  return (
    <div className="source">
      <p className="source-explanation">{text.sourceExplanation}</p>
      {children}
      <textarea
        {...editor}
        id="source-edit"
        aria-label={text.sourceEditorLabel}
        spellCheck={false}
      />
      <div className="source-metadata">
        <span data-testid="source-draft-status" data-changed={changed ? '' : undefined}>
          {changed ? text.sourceDraftChanged : text.sourceDraftUnchanged}
        </span>
        <span>{text.sourceFormat}</span>
      </div>
    </div>
  );
}
