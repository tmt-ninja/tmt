import { scopePortal, useDsScope } from './ui/scope.js';
import { useId, type ComponentPropsWithoutRef, type ReactNode, type SyntheticEvent } from 'react';
import { X, TriangleAlert } from 'lucide-react';
import { BrowserIconAction } from './icon-action.js';
import { useModalDialog, type ModalDismissReason } from './modal-dialog.js';
import { usePresence } from './presence.js';

export type BrowserDialogDismissReason = ModalDismissReason;
export interface BrowserDialogProps extends Omit<
  ComponentPropsWithoutRef<'dialog'>,
  'open' | 'title' | 'children' | 'onCancel' | 'onKeyDown' | 'onPointerDown' | 'onClick' | 'onClose'
> {
  open: boolean;
  title: string;
  size?: 'regular' | 'wide';
  presentation?: 'standard' | 'confirm';
  children: ReactNode;
  /** The actions row under the body (for example Move and Cancel), spaced by a token gap. */
  actions?: ReactNode;
  keepMounted?: boolean;
  onDismiss(reason: BrowserDialogDismissReason, event: SyntheticEvent): void;
  initialFocus?(): HTMLElement | null;
  focusFallback?(): HTMLElement | null;
  /** Navigation may hand focus to its destination instead of the old opener. */
  restoreFocus?: boolean;
  /** While the host applies a change that must land first, Close stays focusable but does
   * nothing, and Escape and the backdrop do not dismiss. */
  dismissBusy?: boolean;
}

/** A content-fitting modal surface; values, commands and admission remain with the host. */
export function BrowserDialog({
  open,
  title,
  size = 'regular',
  presentation = 'standard',
  children,
  actions,
  keepMounted = false,
  onDismiss,
  initialFocus,
  focusFallback,
  restoreFocus,
  dismissBusy = false,
  className = '',
  ...attributes
}: BrowserDialogProps) {
  const label = useId();
  const scope = useDsScope();
  const { scoped, ...modal } = useModalDialog({
    open,
    onDismiss: (reason, event) => {
      if (!dismissBusy) onDismiss(reason, event);
    },
    initialFocus,
    focusFallback,
    restoreFocus,
    portal: scope?.portal,
  });
  const present = usePresence(open, modal.ref);
  if (!present && !keepMounted) return null;
  if (scope && !scope.portal) return null;
  const content = (
    <>
      {open && scoped && (
        <div
          className="tmt-ui-scope-scrim"
          data-tmt-ds-scrim=""
          onClick={(event) => {
            event.stopPropagation();
            if (event.isTrusted && !dismissBusy) onDismiss('backdrop', event);
          }}
        />
      )}
      <dialog
        {...attributes}
        {...modal}
        className={`tmt-ui-dialog ${className}`}
        data-size={size}
        data-presentation={presentation}
        data-state={open ? 'open' : 'closed'}
        aria-labelledby={label}
      >
        <header className="tmt-ui-dialog-header">
          {presentation === 'confirm' && (
            <div className="tmt-ui-dialog-confirm-mark" aria-hidden="true">
              <TriangleAlert />
            </div>
          )}
          <h2 id={label}>{title}</h2>
          <BrowserIconAction
            type="button"
            variant="text"
            label={`Close ${title}`}
            tooltipLabel={`Close ${title} · Esc`}
            ariaKeyShortcuts="Escape"
            icon={<X />}
            busy={dismissBusy}
            onActivate={(event) => {
              if (event.isTrusted) onDismiss('close', event);
            }}
          />
        </header>
        <div className="tmt-ui-dialog-body">{children}</div>
        {actions !== undefined && <footer className="tmt-ui-dialog-actions">{actions}</footer>}
      </dialog>
    </>
  );
  return scope?.portal ? scopePortal(content, scope.portal) : content;
}
