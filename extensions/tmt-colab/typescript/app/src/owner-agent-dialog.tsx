import { BrowserAction, BrowserDialog } from '@tmt/browser-ui/react';
import { useEffect, useRef, useState } from 'react';
import type { ManagementPort } from './management.js';
import { SaveRefused } from './save.js';
import { OwnerField, useTeamFields } from './team-fields.js';
import type { PageBinding, PageView } from './transport.js';
import { text } from './strings.js';

/**
 * Owner agent… (#7522): give any page to one of the space's agents, or take it back. The page then
 * lists under that agent in Teams and Work, and on the agent's own page. Writes only `owner`,
 * fenced on the owner and team the dialog opened with.
 */
export function OwnerAgentDialog({
  view,
  binding,
  management,
  onDismiss,
  onConfirm,
}: {
  view: PageView;
  binding?: PageBinding;
  management?: ManagementPort;
  onDismiss(): void;
  onConfirm(): void;
}) {
  const labels = text.agentPages;
  const shown = useRef(view).current;
  const lock = useRef(false);
  const alive = useRef(false);
  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);
  // No page list and no team: only the agent choice is drawn and checked.
  const form = useTeamFields(undefined, management, {
    id: '',
    view: { ...shown, team: undefined },
  });
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string>();
  const writable = binding?.canMetadata?.() === true && !view.archived;
  const changed = form.ownerId !== (shown.owner?.id ?? '');

  async function submit() {
    if (lock.current || !writable || !binding?.metadataRevision || !binding.metadata) return;
    lock.current = true;
    setPending(true);
    setError(undefined);
    try {
      const revision = await binding.metadataRevision(shown, 'team');
      await binding.metadata('page.set', { owner: form.ownerId || null }, revision);
      if (alive.current) onConfirm();
    } catch (failure) {
      if (alive.current) setError(failure instanceof SaveRefused ? failure.message : labels.failed);
    } finally {
      lock.current = false;
      if (alive.current) setPending(false);
    }
  }
  return (
    <BrowserDialog
      open
      title={labels.ownerTitle}
      onDismiss={() => {
        if (!lock.current) onDismiss();
      }}
      actions={
        <>
          <BrowserAction
            type="button"
            variant="secondary"
            label={text.metadata.cancel}
            disabled={pending}
            onActivate={onDismiss}
          />
          <BrowserAction
            type="button"
            variant="primary"
            label={labels.ownerSave}
            disabled={!writable || !form.valid || pending || !changed}
            busy={pending}
            onActivate={() => void submit()}
          />
        </>
      }
    >
      <div className="metadata-editor">
        <p className="new-page-note">{text.teamWorkPage.page(shown.title ?? '')}</p>
        <OwnerField form={form} disabled={!writable || pending} />
        {form.agentError && <p className="new-page-note">{labels.agentsUnavailable}</p>}
        {error && <p role="alert">{error}</p>}
      </div>
    </BrowserDialog>
  );
}
