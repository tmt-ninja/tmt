import { useEffect, useRef, useState } from 'react';
import { getRouteApi, useRouter } from '@tanstack/react-router';
import { BrowserAction } from '@tmt/browser-ui/react';
import { Plus } from 'lucide-react';
import './new-page-dialog.css';
import { NewPageDialog } from './late-dialogs.js';
import { TemplateCard } from './template-card.js';
import type { ManagementPort } from './management.js';
import {
  catalogOrder,
  noteTemplates,
  type TemplateEntry,
  type TemplateListing,
} from './templates.js';
import { text } from './strings.js';
import './templates-page.css';

const rootRoute = getRouteApi('__root__');
const t = text.templates;
type Source = 'all' | 'builtIn' | 'space';

/** The owner's templates, read once per visit and again after a retry. */
export function useTemplateListing(management: ManagementPort | undefined) {
  const [listing, setListing] = useState<TemplateListing | 'failed'>();
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    if (!management) return;
    const abort = new AbortController();
    setListing(undefined);
    management.readTemplates(abort.signal).then(
      (value) => {
        if (!abort.signal.aborted) setListing(noteTemplates(value));
      },
      () => {
        if (!abort.signal.aborted) setListing('failed');
      },
    );
    return () => abort.abort();
  }, [management, attempt]);
  return { listing, retry: () => setAttempt((n) => n + 1), set: setListing };
}

/** Keep the chosen template and the button to focus on return, in either catalog or settings. */
export function useTemplateActions() {
  const { transport } = rootRoute.useRouteContext();
  const management = transport.management;
  const router = useRouter();
  const [creating, setCreating] = useState<{ template?: string } | null>(null);
  const opener = useRef<HTMLElement | null>(null);
  const create = (tpl: TemplateEntry | undefined, from: HTMLElement) => {
    opener.current = from;
    setCreating({ template: tpl?.id ?? tpl?.name });
  };
  function open(tpl: TemplateEntry, from: HTMLElement) {
    if (tpl.id) void router.navigate({ to: '/pages/$pageId', params: { pageId: tpl.id } });
    else create(tpl, from);
  }
  const dialog = (
    <NewPageDialog
      transport={transport}
      open={creating !== null}
      onClose={() => setCreating(null)}
      focusFallback={() => opener.current}
      management={management}
      initialTemplate={creating?.template}
      onCreated={(pageId) => void router.navigate({ to: '/pages/$pageId', params: { pageId } })}
    />
  );
  return { management, create, open, dialog };
}

/**
 * Templates (#5077, screen 0): every template the owner lists, the default first, then TMT's, then
 * this space's; filters by source; Use opens New page with it chosen, and Open or Preview opens the
 * template's page (a TMT template has no page: Preview opens New page on it).
 */
export function TemplatesPage() {
  const { management, create, open, dialog } = useTemplateActions();
  const { listing, retry } = useTemplateListing(management);
  const [source, setSource] = useState<Source>('all');
  const templates = listing && listing !== 'failed' ? catalogOrder(listing.templates) : [];
  const counts = {
    all: templates.length,
    builtIn: templates.filter((tpl) => tpl.source === 'builtIn').length,
    space: templates.filter((tpl) => tpl.source === 'space').length,
  };
  const shown = templates.filter((tpl) => source === 'all' || tpl.source === source);
  return (
    <section
      className="home templates-page colab-catalog-column"
      data-shell-content-column="padded"
      aria-label={t.title}
    >
      <header className="colab-catalog-head" data-shell-head-row>
        <div>
          <h1 className="colab-catalog-title">{t.title}</h1>
          <p className="colab-catalog-subtitle" role={management ? undefined : 'note'}>
            {management ? t.intro : t.ownerOnly}
          </p>
        </div>
        {management && (
          <BrowserAction
            type="button"
            variant="primary"
            label={text.pageList.newPage}
            leadingIcon={<Plus aria-hidden="true" />}
            onActivate={(event) => create(undefined, event.currentTarget)}
          />
        )}
      </header>
      {management && listing && listing !== 'failed' && listing.defaultGone && (
        <p className="templates-gone" role="note">
          {t.defaultGone(listing.defaultGone)}
        </p>
      )}
      {!management ? null : listing === undefined ? (
        <p className="templates-note" role="status">
          {t.loading}
        </p>
      ) : listing === 'failed' ? (
        <p className="templates-note" role="alert">
          {t.loadFailed}{' '}
          <button type="button" className="templates-link" onClick={retry}>
            {t.retry}
          </button>
        </p>
      ) : (
        <>
          <div className="templates-filters" role="radiogroup" aria-label={t.filterLabel}>
            {(['all', 'builtIn', 'space'] as const).map((key) => (
              <label key={key} className="templates-filter">
                <input
                  type="radio"
                  name="template-source"
                  value={key}
                  checked={source === key}
                  onChange={() => setSource(key)}
                />
                {key === 'all' ? t.all : key === 'builtIn' ? t.tmt : t.thisSpace}
                <span className="templates-filter-count">{counts[key]}</span>
              </label>
            ))}
          </div>
          {shown.length === 0 ? (
            <p className="templates-note" role="status">
              {source === 'space' ? t.emptySpace : t.none}
            </p>
          ) : (
            <div className="templates-grid">
              {shown.map((tpl) => (
                <TemplateCard
                  key={tpl.name}
                  template={tpl}
                  actions={
                    <>
                      <BrowserAction
                        type="button"
                        variant="primary"
                        presentation="compact"
                        label={`${t.use} ${tpl.name}`}
                        visibleLabel={t.use}
                        onActivate={(event) => create(tpl, event.currentTarget)}
                      />
                      <BrowserAction
                        type="button"
                        variant="secondary"
                        presentation="compact"
                        label={`${tpl.id ? t.open : t.preview} ${tpl.name}`}
                        visibleLabel={tpl.id ? t.open : t.preview}
                        onActivate={(event) => open(tpl, event.currentTarget)}
                      />
                    </>
                  }
                />
              ))}
            </div>
          )}
        </>
      )}
      {dialog}
    </section>
  );
}
