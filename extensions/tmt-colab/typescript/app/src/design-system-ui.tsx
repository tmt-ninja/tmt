import { BrowserAction, BrowserDialog, BrowserField } from '@tmt/browser-ui/react';
import { useEffect, useId, useRef, useState } from 'react';
import {
  designSystemCreation,
  type CreationProgress,
  type DesignSystemCreation,
} from './design-system-changes.js';
import { text } from './strings.js';
import type { PageTransport } from './transport.js';
import { ManagementError } from './management.js';
import { SaveOutcomeUnknown, SaveRefused } from './save.js';
import './design-system-ui.css';

/*
 * The Design header's New design system dialog (#5821, epic #5866): it copies the TMT template
 * into a new top-level system. Everything runs in the browser on ordinary page operations.
 */

const message = (error: unknown) =>
  error instanceof ManagementError
    ? text.templates.createRefused(error.code)
    : error instanceof Error
      ? error.message
      : String(error);

export function DesignSystemDialog({
  open,
  transport,
  onDismiss,
  onCreated,
}: {
  open: boolean;
  transport: PageTransport;
  onDismiss(): void;
  /** Settles once the new system is listed and, when `open`, shown; the dialog stays busy until
   * then, so the page it covers is never clickable while Design catches up (#7952). */
  onCreated(rootId: string, open: boolean): Promise<void>;
}) {
  const id = useId().replace(/:/g, '');
  const [name, setName] = useState('My design system');
  const [prefix, setPrefix] = useState('my-ui');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const [progress, setProgress] = useState<CreationProgress>();
  const [stalled, setStalled] = useState(false);
  const [uncertain, setUncertain] = useState(false);
  const [opening, setOpening] = useState(false);
  const alert = useRef<HTMLParagraphElement>(null);
  useEffect(() => {
    if (open && error) alert.current?.scrollIntoView({ block: 'nearest' });
  }, [open, error]);
  const dismissed = useRef(false);
  useEffect(() => {
    if (open) dismissed.current = false;
  }, [open]);
  useEffect(() => {
    if (!busy || opening) return;
    const timer = setTimeout(() => setStalled(true), 60_000);
    return () => clearTimeout(timer);
  }, [busy, opening, progress]);
  // A started system keeps its name and prefix: Create again continues it, never a second copy.
  const creation = useRef<DesignSystemCreation>(undefined);
  const prefixValid = /^[a-z][a-z0-9]*(-[a-z0-9]+)*$/.test(prefix);
  const create = async () => {
    setBusy(true);
    setStalled(false);
    setError(undefined);
    setUncertain(false);
    creation.current ??= designSystemCreation(transport, { name: name.trim(), prefix });
    let root: string;
    try {
      root = await creation.current.run((state) => {
        setStalled(false);
        setProgress(state);
      });
    } catch (failure) {
      const unknown = failure instanceof SaveOutcomeUnknown;
      setUncertain(unknown);
      setError(
        unknown
          ? 'Could not confirm a page. Resume to check the result before continuing.'
          : failure instanceof SaveRefused && failure.childPage
            ? `The page was created but not attached. ${message(failure)}`
            : message(failure),
      );
      setBusy(false);
      setStalled(false);
      return;
    }
    // The finished creation stays named until Design has opened it, so its fields stay read-only.
    setStalled(false);
    setOpening(true);
    try {
      await onCreated(root, !dismissed.current);
    } finally {
      creation.current = undefined;
      setOpening(false);
      setBusy(false);
      setProgress(undefined);
      setName('My design system');
      setPrefix('my-ui');
    }
  };
  const started = creation.current !== undefined;
  return (
    <BrowserDialog
      className="design-create"
      open={open}
      title="New design system"
      onDismiss={() => {
        dismissed.current = true;
        onDismiss();
      }}
      actions={
        <>
          <BrowserAction
            type="button"
            variant="secondary"
            label={started ? 'Close' : 'Cancel'}
            onActivate={() => {
              dismissed.current = true;
              onDismiss();
            }}
          />
          <BrowserAction
            type="button"
            variant="primary"
            label={busy ? 'Creating…' : uncertain ? 'Resume' : started ? 'Try again' : 'Create'}
            busy={busy}
            disabled={busy || !name.trim() || !prefixValid}
            onActivate={() => void create()}
          />
        </>
      }
    >
      <div className="design-system-dialog">
        <p>
          Copies the TMT template into a new design system: a home page and one page per component,
          all editable. Then it publishes the first version.
        </p>
        <BrowserField
          controlId={`${id}-name`}
          label="Name"
          renderControl={(props) => (
            <input
              {...props}
              value={name}
              disabled={started}
              readOnly={started}
              onChange={(event) => setName(event.target.value)}
            />
          )}
        />
        <BrowserField
          controlId={`${id}-prefix`}
          label="Tag prefix"
          description={`Components are written <${prefix || 'prefix'}-button>.`}
          descriptionId={`${id}-prefix-help`}
          error={prefixValid ? undefined : 'Lowercase words joined by hyphens, such as acme-ui.'}
          errorId={`${id}-prefix-error`}
          invalid={!prefixValid}
          renderControl={(props) => (
            <input
              {...props}
              value={prefix}
              disabled={started}
              readOnly={started}
              onChange={(event) => setPrefix(event.target.value)}
            />
          )}
        />
        {busy && (
          <p role="status">
            {opening
              ? text.designSystemDialog.opening
              : stalled
                ? `Still creating${progress && progress.phase !== 'publishing' ? ` (${progress.done} of ${progress.total})` : ''}. This can take a while.`
                : progress?.phase === 'creating'
                  ? `Creating pages: ${progress.done} of ${progress.total}`
                  : progress?.phase === 'pages'
                    ? `Writing pages: ${progress.done} of ${progress.total}`
                    : progress?.phase === 'publishing'
                      ? 'Publishing the first version…'
                      : 'Preparing the design system…'}
          </p>
        )}
        {error && (
          <p ref={alert} role="alert">
            {error}
          </p>
        )}
      </div>
    </BrowserDialog>
  );
}
