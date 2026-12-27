import {
  useLayoutEffect,
  useRef,
  useState,
  type ComponentPropsWithRef,
  type ReactNode,
} from 'react';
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
  const host = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const area = host.current?.querySelector('textarea');
    if (!area) return;
    let height = area.clientHeight;
    const observer = new ResizeObserver(() => {
      const previous = height;
      height = area.clientHeight;
      if (height >= previous || document.activeElement !== area) return;
      // Source uses white-space: pre. Count hard lines only, without resetting selection or undo.
      const end = area.selectionDirection === 'backward' ? area.selectionStart : area.selectionEnd;
      const style = getComputedStyle(area);
      const line = parseFloat(style.lineHeight);
      const value = area.value;
      let top = parseFloat(style.paddingTop);
      for (let at = value.indexOf('\n'); at !== -1 && at < end; at = value.indexOf('\n', at + 1))
        top += line;
      // Native caret scrolling may leave the line's bottom leading outside the old viewport.
      // An intentionally scrolled-away line, however, should not pull the user back.
      if (top < area.scrollTop + previous && top + line > area.scrollTop + height)
        area.scrollTop = top + line - height + parseFloat(style.paddingBottom);
    });
    observer.observe(area);
    return () => observer.disconnect();
  }, []);
  return (
    <div className="source" ref={host}>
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
