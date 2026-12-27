import { useEffect, useRef, useState } from 'react';
import { BrowserAction } from '@tmt/browser-ui/react';
import { useTemplateActions, useTemplateListing } from './templates-page.js';
import { TemplateBadges, templateMeta } from './template-card.js';
import { Toast, useToast } from './template-toast.js';
import { text } from './strings.js';
import './template-settings.css';

const t = text.templates;

/**
 * Colab settings › Templates (#5077, screen 4): the default chosen with a radio per row, each
 * template's description, layout, source and how many pages were made from it. A change applies at
 * once (`template.default`) and is confirmed in a toast; a lost reply leaves the last confirmed choice until refresh.
 */
export function TemplateSettings() {
  const { management, open, dialog } = useTemplateActions();
  const { listing, retry, set } = useTemplateListing(management);
  const [saving, setSaving] = useState<string>();
  const busy = saving !== undefined;
  const panel = useRef<HTMLDivElement>(null);
  const returnToChoice = useRef(false);
  const [error, setError] = useState<string>();
  const [toast, setToast] = useToast();
  // Refresh unmounts the button that started it. Restore keyboard focus only if it was lost.
  function refresh(from: HTMLButtonElement) {
    returnToChoice.current = document.activeElement === from;
    setError(undefined);
    retry();
  }
  useEffect(() => {
    if (!returnToChoice.current || !listing) return;
    returnToChoice.current = false;
    if (document.activeElement === document.body && !panel.current?.closest('[hidden]'))
      panel.current
        ?.querySelector<HTMLElement>(listing === 'failed' ? 'button' : 'input:checked')
        ?.focus();
  }, [listing]);
  if (!management)
    return (
      <p className="template-settings-note" role="note">
        {t.ownerOnly}
      </p>
    );
  if (listing === undefined)
    return (
      <p className="template-settings-note" role="status">
        {t.loading}
      </p>
    );
  if (listing === 'failed')
    return (
      <div ref={panel} className="template-settings-error" role="alert">
        <span>{t.loadFailed}</span>
        <BrowserAction
          type="button"
          variant="secondary"
          presentation="compact"
          label={t.retry}
          onActivate={(event) => refresh(event.currentTarget)}
        />
      </div>
    );
  async function choose(name: string, selector: string | null, restore?: HTMLButtonElement) {
    if (busy || !management || listing === undefined || listing === 'failed') return;
    setToast(undefined);
    setSaving(name);
    setError(undefined);
    try {
      const now = await management.setDefaultTemplate(selector);
      if (!listing.templates.some((tpl) => tpl.name === now)) {
        retry();
        return;
      }
      set({
        ...listing,
        default: now,
        defaultGone: undefined,
        templates: listing.templates.map((tpl) => ({ ...tpl, default: tpl.name === now })),
      });
      if (restore && document.activeElement === restore) returnToChoice.current = true;
      setToast(t.defaultSet(now));
    } catch {
      setError(t.defaultFailed);
    } finally {
      setSaving(undefined);
    }
  }
  return (
    <div ref={panel} className="template-settings">
      <p className="template-settings-help" role="status">
        {saving ? t.savingDefault(saving) : t.settingsHelp}
      </p>
      {listing.defaultGone && (
        <div className="template-settings-gone" role="note">
          <span>{t.defaultGone(listing.defaultGone)}</span>
          <BrowserAction
            type="button"
            variant="secondary"
            presentation="compact"
            label={t.useStarter}
            busy={busy}
            onActivate={(event) => void choose('starter', null, event.currentTarget)}
          />
        </div>
      )}
      {error && (
        <div className="template-settings-error" role="alert">
          <span>{error}</span>
          <BrowserAction
            type="button"
            variant="secondary"
            presentation="compact"
            label={t.refreshDefault}
            onActivate={(event) => refresh(event.currentTarget)}
          />
        </div>
      )}
      <table className="template-settings-table" aria-busy={busy}>
        <thead>
          <tr>
            <th scope="col">{t.columns.default}</th>
            <th scope="col">{t.columns.template}</th>
            <th scope="col">
              <span className="template-settings-hidden">{t.open}</span>
            </th>
          </tr>
        </thead>
        <tbody>
          {/* Keep the owner's order so saving a radio never moves it under the keyboard. */}
          {listing.templates.map((tpl) => (
            <tr key={tpl.name}>
              <td>
                <label className="template-settings-choice">
                  <input
                    type="radio"
                    name="colab-default-template"
                    aria-label={`${t.columns.default}: ${tpl.name}`}
                    checked={tpl.default}
                    aria-disabled={busy || undefined}
                    onClick={(event) => {
                      if (busy) event.preventDefault();
                    }}
                    onChange={() =>
                      void choose(tpl.name, tpl.name === 'starter' ? null : (tpl.id ?? tpl.name))
                    }
                  />
                </label>
              </td>
              <td>
                <div className="template-settings-name">
                  <strong>{tpl.name}</strong>
                  <TemplateBadges template={tpl} source={false} />
                </div>
                <span className="template-settings-summary">
                  {templateMeta(tpl)}
                  {tpl.source === 'space' && ` · ${t.usedBy(tpl.usedBy)}`}
                </span>
              </td>
              <td>
                <BrowserAction
                  type="button"
                  variant="secondary"
                  presentation="compact"
                  label={`${tpl.id ? t.open : t.preview} ${tpl.name}`}
                  visibleLabel={tpl.id ? t.open : t.preview}
                  onActivate={(event) => open(tpl, event.currentTarget)}
                />
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      {dialog}
      <Toast message={toast} />
    </div>
  );
}
