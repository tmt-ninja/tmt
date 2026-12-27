import { useEffect, useId, useRef, useState, type SyntheticEvent } from 'react';
import { BrowserAction, BrowserField } from '@tmt/browser-ui/react';
import { linkHref } from '@tmt/browser-ui/blocks';
import { validMarkValue } from './blocks.js';
import { blockWords } from './block-strings.js';

/** What ⌘K opened the link popover on (#7218): a range of the block's text, and its link if it has
 * one. */
export interface LinkTarget {
  from: number;
  to: number;
  /** The link the range is in, or empty to add one. */
  value: string;
}

/**
 * The link popover under a block's text (#7218, the #7202 mockup states): a URL field with Apply,
 * and for a range already linked, Remove link and Open. A URL the link rule refuses shows an error
 * and writes nothing. Escape, or focus leaving it, closes it; the block returns the focus and the
 * selection to its text. Its keys and pointer stay inside it, so the page never takes them as
 * editing keys.
 */
export function BlockLinkPopover({
  target,
  onApply,
  onRemove,
  onOpen,
  onClose,
}: {
  target: LinkTarget;
  onApply(url: string): void;
  onRemove(): void;
  onOpen(href: string): void;
  /** Escape (`refocus`) or focus moving elsewhere. */
  onClose(refocus: boolean): void;
}) {
  const id = useId().replace(/:/g, '');
  const [value, setValue] = useState(target.value);
  const [refused, setRefused] = useState(false);
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => {
    input.current?.focus();
    input.current?.select();
  }, []);
  const apply = () => {
    const url = value.trim();
    if (!validMarkValue('link', url)) setRefused(true);
    else onApply(url);
  };
  const href = target.value ? linkHref(target.value) : undefined;
  const contain = (event: SyntheticEvent) => event.stopPropagation();
  return (
    <div
      className="tmt-block-insert"
      onPointerDown={contain}
      onMouseDown={contain}
      onClick={contain}
      onKeyDown={(event) => {
        event.stopPropagation();
        if (event.key !== 'Escape') return;
        event.preventDefault();
        onClose(true);
      }}
      onBlur={(event) => {
        if (!event.currentTarget.contains(event.relatedTarget as Node | null)) onClose(false);
      }}
    >
      <div className="tmt-block-link-popover" role="dialog" aria-label={blockWords.blockLink.label}>
        <BrowserField
          controlId={`${id}-url`}
          label={blockWords.blockLink.label}
          invalid={refused || undefined}
          error={refused ? blockWords.blockLink.refused : undefined}
          errorId={`${id}-error`}
          renderControl={(props) => (
            <input
              {...props}
              ref={input}
              type="url"
              inputMode="url"
              autoComplete="off"
              spellCheck={false}
              placeholder="https://"
              value={value}
              onChange={(event) => {
                setValue(event.target.value);
                setRefused(false);
              }}
              onKeyDown={(event) => {
                if (event.key !== 'Enter' || event.nativeEvent.isComposing) return;
                event.preventDefault();
                apply();
              }}
            />
          )}
        />
        <div className="tmt-block-link-actions">
          {target.value ? (
            <BrowserAction
              type="button"
              variant="secondary"
              label={blockWords.blockLink.remove}
              onActivate={onRemove}
            />
          ) : (
            <span />
          )}
          <span className="tmt-block-link-end">
            {href ? (
              <BrowserAction
                type="button"
                variant="ghost"
                label={blockWords.blockLink.open}
                onActivate={() => onOpen(href)}
              />
            ) : (
              !target.value && (
                <BrowserAction
                  type="button"
                  variant="ghost"
                  label={blockWords.blockLink.cancel}
                  onActivate={() => onClose(true)}
                />
              )
            )}
            <BrowserAction
              type="button"
              variant="primary"
              label={blockWords.blockLink.apply}
              disabled={refused}
              onActivate={apply}
            />
          </span>
        </div>
      </div>
    </div>
  );
}
