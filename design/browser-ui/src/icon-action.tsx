import { useLayoutEffect, useImperativeHandle, useRef } from 'react';
import type { KeyboardEventHandler, ReactNode, Ref, RefObject } from 'react';
import type { BrowserActionProps } from './action.js';
import { useBusyMark } from './busy-mark.js';
import { bindIconActionTooltip, type IconActionTooltipPlacement } from './icon-action-tooltip.js';
import { browserUiClasses as c } from './static.js';

/** One tooltip for many equal actions, such as one on every row of a long page: the actions inside
 * `root` that name it by `sharedTooltipId`. Only the one under the pointer or with the focus is
 * bound, so the others cost nothing. Draw it after `root` and outside the caller's text content. */
export function BrowserIconActionTooltip({
  id,
  label,
  root,
}: {
  id: string;
  label: string;
  root: RefObject<HTMLElement | null>;
}) {
  const tooltip = useRef<HTMLSpanElement>(null);
  useLayoutEffect(() => {
    const actions = root.current!;
    let bound: HTMLElement | undefined;
    let help: ReturnType<typeof bindIconActionTooltip> | undefined;
    // Before the event reaches the action, whose binding then handles the same event.
    const meet = (event: Event) => {
      const button =
        event.target instanceof Element &&
        event.target.closest<HTMLElement>(`button[data-shared-tooltip="${CSS.escape(id)}"]`);
      if (!button || button === bound) return;
      help?.dispose();
      bound = button;
      help = bindIconActionTooltip(button.parentElement!, button, tooltip.current!);
    };
    const activate = (event: Event) => {
      if (bound?.contains(event.target as Node)) help?.dismiss();
    };
    actions.addEventListener('pointerover', meet, true);
    actions.addEventListener('focus', meet, true);
    actions.addEventListener('click', activate, true);
    return () => {
      actions.removeEventListener('pointerover', meet, true);
      actions.removeEventListener('focus', meet, true);
      actions.removeEventListener('click', activate, true);
      help?.dispose();
    };
  }, [id, root]);
  return (
    <span id={id} ref={tooltip} className={c.iconActionTooltip} popover="manual" aria-hidden="true">
      <span className={c.iconActionTooltipLabel}>{label}</span>
    </span>
  );
}

export type BrowserIconActionProps = Omit<
  BrowserActionProps,
  'visibleLabel' | 'leadingIcon' | 'variant'
> & {
  variant: Exclude<BrowserActionProps['variant'], 'ghost'>;
  icon: ReactNode;
  /** Optional shortcut help; the button name remains independently sufficient. */
  tooltipLabel?: string;
  /** The `BrowserIconActionTooltip` that this action shares, in place of a tooltip of its own. It
   * also describes the button. */
  sharedTooltipId?: string;
  /** Optional grouping/side; hover, focus and accessible naming remain on this button. */
  tooltipPlacement?: IconActionTooltipPlacement;
  ariaKeyShortcuts?: string;
  buttonRef?: Ref<HTMLButtonElement>;
  hasPopup?: 'menu' | 'dialog';
  onKeyDown?: KeyboardEventHandler<HTMLButtonElement>;
} & (
    | { pressed?: boolean; expanded?: never; controls?: never }
    | { pressed?: never; expanded: boolean; controls?: string }
  );

export function BrowserIconAction({
  type,
  label,
  tooltipLabel,
  sharedTooltipId,
  tooltipPlacement,
  ariaKeyShortcuts,
  variant,
  icon,
  pressed,
  expanded,
  controls,
  disabled = false,
  disabledReason,
  disabledReasonId,
  busy = false,
  busyMark,
  onActivate,
  buttonRef,
  hasPopup,
  onKeyDown,
}: BrowserIconActionProps) {
  const button = useRef<HTMLButtonElement>(null);
  const tooltip = useRef<HTMLSpanElement>(null);
  const wrapper = useRef<HTMLSpanElement>(null);
  const help = useRef<ReturnType<typeof bindIconActionTooltip> | null>(null);
  const marked = useBusyMark(busy && !disabled);
  const describedBy =
    [disabledReason === undefined ? undefined : disabledReasonId, sharedTooltipId]
      .filter(Boolean)
      .join(' ') || undefined;
  useImperativeHandle(buttonRef, () => button.current!, []);
  useLayoutEffect(() => {
    if (sharedTooltipId) return;
    help.current = bindIconActionTooltip(
      wrapper.current!,
      button.current!,
      tooltip.current!,
      tooltipPlacement,
    );
    return () => {
      help.current?.dispose();
      help.current = null;
    };
  }, [sharedTooltipId, tooltipPlacement]);
  useLayoutEffect(() => {
    help.current?.refresh();
  }, [expanded]);
  if (!label.trim()) throw new Error('Icon action requires a nonempty label');
  if (disabledReason !== undefined && !disabledReasonId)
    throw new Error('Disabled reason requires a stable ID');
  const tooltipNode = !sharedTooltipId && (
    <span ref={tooltip} className={c.iconActionTooltip} popover="manual" aria-hidden="true">
      <span className={c.iconActionTooltipLabel}>{tooltipLabel ?? label}</span>
    </span>
  );
  return (
    <>
      <span className={c.iconAction} ref={wrapper}>
        <button
          ref={button}
          className={`${c.action} ${c.iconActionControl}`}
          type={type}
          data-variant={variant}
          data-shared-tooltip={sharedTooltipId}
          disabled={disabled}
          aria-disabled={(busy && !disabled) || undefined}
          aria-label={label}
          aria-keyshortcuts={ariaKeyShortcuts}
          aria-haspopup={hasPopup}
          aria-pressed={pressed}
          aria-expanded={expanded}
          aria-controls={controls}
          aria-busy={busy || undefined}
          aria-describedby={describedBy}
          onKeyDown={onKeyDown}
          onClick={(event) => {
            // Busy stays focusable; fence its activation and form submission here.
            if (busy) event.preventDefault();
            else if (!disabled) {
              help.current?.dismiss();
              onActivate(event);
            }
          }}
        >
          <span
            className={c.iconActionIcon}
            aria-hidden="true"
            data-busy={(busyMark !== undefined && marked) || undefined}
          >
            {icon}
          </span>
          {busyMark !== undefined && (
            <span className={c.actionMark} aria-hidden="true" data-busy={marked}>
              {busyMark}
            </span>
          )}
        </button>
        {tooltipNode}
      </span>
      {disabledReason !== undefined && (
        <span className={c.fieldDescription} id={disabledReasonId}>
          {disabledReason}
        </span>
      )}
    </>
  );
}
