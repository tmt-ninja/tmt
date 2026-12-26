import { useEffect, useRef, useState, useSyncExternalStore } from 'react';
import { getRouteApi } from '@tanstack/react-router';
import { Badge, UiTheme } from '@tmt/browser-ui/ui';
import '@tmt/browser-ui/ui.css';
import { getTheme, subscribeTheme } from './theme.js';
import { ArrowUpRight, Bot, Clock3, Database, Terminal } from 'lucide-react';
import { browserUiClasses as ui } from '@tmt/browser-ui/static';
import {
  colabSettingsSource,
  type ColabSettingsSource,
  type ColabSettingsUnavailable,
  type ColabSettingsView,
} from './colab-settings-source.js';
import { CopyCommand } from './copy-command.js';
import {
  BrowserAction,
  BrowserDisclosure,
  BrowserTabs,
  type BrowserTab,
} from '@tmt/browser-ui/react';
import { TemplateSettings } from './template-settings.js';
import { text } from './strings.js';
import { settingsText } from './settings-strings.js';
import './colab-settings.css';

/**
 * Colab settings: General (the CLI-managed values, read only) and Templates (#5077), the one
 * setting the browser changes, through the owner.
 */
export function ColabSettings({ stopped }: { stopped: boolean }) {
  const route = getRouteApi('/settings');
  const { tab = 'general' } = route.useSearch();
  const navigate = route.useNavigate();
  // Read on first visit, then keep the panel mounted while a save is pending or has a result.
  const [visitedTemplates, setVisitedTemplates] = useState(tab === 'templates');
  const t = settingsText;
  const tabs: BrowserTab[] = [
    {
      id: 'general',
      tabId: 'colab-settings-tab-general',
      panelId: 'colab-settings-general',
      label: text.templates.general,
    },
    {
      id: 'templates',
      tabId: 'colab-settings-tab-templates',
      panelId: 'colab-settings-templates',
      label: text.templates.title,
    },
  ];
  return (
    <section
      className="home colab-settings colab-catalog-column"
      data-shell-content-column="padded"
      aria-label={text.colabSettings.title}
    >
      <header className="colab-catalog-head colab-settings-hero" data-shell-head-row>
        <div>
          <h1 className="colab-catalog-title">{text.colabSettings.section}</h1>
          <p className="colab-catalog-subtitle">{t.subtitle}</p>
        </div>
      </header>
      <BrowserTabs
        label={text.colabSettings.title}
        tabs={tabs}
        selected={tab}
        onSelect={(id) => {
          if (id === tab) return;
          if (id === 'templates') setVisitedTemplates(true);
          void navigate({
            search: id === 'templates' ? { tab: 'templates' } : {},
            replace: true,
            resetScroll: false,
          });
        }}
      >
        {(current) =>
          current.id === 'templates' ? (
            (visitedTemplates || tab === 'templates') && <TemplateSettings />
          ) : (
            <GeneralSettings source={colabSettingsSource} stopped={stopped} />
          )
        }
      </BrowserTabs>
    </section>
  );
}

function pageStoreRow(store: ColabSettingsView['pageStore']) {
  const t = settingsText;
  switch (store?.state) {
    case 'on': {
      const date = new Date(store.sinceMs ?? NaN);
      return {
        value: Number.isFinite(date.getTime())
          ? t.pageStoreSince(
              date.toLocaleDateString('en-US', { year: 'numeric', month: 'short', day: 'numeric' }),
            )
          : t.on,
        help: t.pageStoreHelp,
      };
    }
    case 'stopped': {
      if (
        store.stopped?.atMs !== undefined &&
        store.sinceMs !== undefined &&
        store.stopped.atMs < store.sinceMs
      )
        return { value: t.storePending, help: t.pageStoreHelp };
      const reason = [
        store.stopped?.differs?.length ? t.storeDiffers(store.stopped.differs.length) : '',
        store.stopped?.waiting?.length ? t.storeWaiting(store.stopped.waiting.length) : '',
      ]
        .filter(Boolean)
        .join(' ');
      return { value: t.storeStopped, help: reason || t.storeCheck };
    }
    case 'closed':
      return { value: t.storeClosed, help: t.storeCannotOpen };
    case 'off':
      return { value: t.off, help: t.pageStoreHelp };
    default:
      return { value: undefined, help: t.pageStoreHelp };
  }
}

/** The release flag reports a stop only. Its absence gives no information about configuration. */
export function GeneralSettings({
  source,
  stopped = false,
}: {
  source: ColabSettingsSource;
  /** The owner's page store has stopped. The route reads it: the module's build stamp, which that
   * read needs, stays in the module's entry rather than in this late chunk. */
  stopped?: boolean;
}) {
  const [view, setView] = useState<ColabSettingsView | ColabSettingsUnavailable | 'failed'>();
  const [attempt, setAttempt] = useState(0);
  const retryFocused = useRef(false);
  const result = useRef<HTMLDivElement>(null);
  const theme = useSyncExternalStore(subscribeTheme, getTheme);
  useEffect(() => {
    let live = true;
    setView(undefined);
    void source.read().then(
      (next) => live && setView(next),
      () => live && setView('failed'),
    );
    return () => {
      live = false;
    };
  }, [source, attempt]);
  // Retry leaves the tree during the read. Prefer its replacement or the terminal handoff.
  useEffect(() => {
    if (!retryFocused.current || !view) return;
    retryFocused.current = false;
    if (document.activeElement === document.body && !result.current?.closest('[hidden]'))
      result.current?.querySelector<HTMLElement>('button, h2')?.focus();
  }, [view]);
  const t = settingsText;
  if (view === undefined) return <p role="status">{t.loading}</p>;
  if (view === 'failed')
    return (
      <div ref={result} className="colab-settings-failure" role="alert">
        {t.readFailed}
        <BrowserAction
          type="button"
          variant="secondary"
          label={t.retry}
          onActivate={(event) => {
            retryFocused.current = document.activeElement === event.currentTarget;
            setAttempt((n) => n + 1);
          }}
        />
      </div>
    );
  const unavailable = 'unavailable' in view ? view : undefined;
  const values = 'unavailable' in view ? undefined : view;
  const toggle = (on: boolean) => (on ? t.on : t.off);
  const rows = [
    {
      icon: ArrowUpRight,
      title: t.open,
      help: t.openHelp,
      value: values && toggle(values.open),
      key: 'open',
      options: ['on', 'off'],
    },
    {
      icon: Clock3,
      title: t.expiry,
      help: t.expiryHelp,
      value: values && (values.pageExpiryDays === null ? t.never : t.days(values.pageExpiryDays)),
      key: 'page-expiry',
      options: ['DAYS', 'off', 'default'],
    },
    {
      icon: Bot,
      title: t.agentPages,
      help: t.agentPagesHelp,
      value: values?.agentPages === undefined ? undefined : toggle(values.agentPages),
      key: 'agent-pages',
      options: ['on', 'off'],
    },
    {
      icon: Database,
      title: t.pageStore,
      ...pageStoreRow(values?.pageStore ?? (stopped ? { state: 'stopped' } : undefined)),
      key: 'page-store',
      options: ['on', 'off'],
    },
  ];
  return (
    <div ref={result} className="colab-settings-general">
      {unavailable && (
        <aside className="colab-settings-handoff" role="note">
          <div>
            <strong>
              <Terminal aria-hidden />
              {unavailable.unavailable}
            </strong>
            {unavailable.command && <p>{t.terminalHelp}</p>}
          </div>
          {unavailable.command && <CopyCommand command={unavailable.command} enabled />}
        </aside>
      )}
      <section className="colab-settings-card" aria-labelledby="colab-settings-values">
        <header>
          <div className="colab-settings-heading">
            <h2 id="colab-settings-values" tabIndex={-1}>
              {values ? t.current : t.machine}
            </h2>
            <UiTheme theme={theme}>
              <Badge variant="secondary">{t.cliManaged}</Badge>
            </UiTheme>
          </div>
          {values && <p>{t.readOnly}</p>}
        </header>
        <dl className="colab-settings-rows">
          {rows.map(({ icon: Icon, title, key, help, value }) => (
            <div className="colab-settings-row" key={key}>
              <dt>
                <Icon aria-hidden />
                <strong>{title}</strong>
              </dt>
              <dd className="colab-settings-help">{help}</dd>
              {value !== undefined && <dd className="colab-settings-value">{value}</dd>}
            </div>
          ))}
        </dl>
      </section>
      <BrowserDisclosure summary={t.commands}>
        <p>{t.commandHelp}</p>
        <ul className="colab-settings-commands">
          {rows.map(({ title, key, options }) => (
            <li key={key}>
              <span>{title}</span>
              <code className={ui.code}>tmt colab settings {key}</code>
              <span>
                {options.map((option) => (
                  <code key={option} className={ui.code}>
                    {option}
                  </code>
                ))}
              </span>
            </li>
          ))}
        </ul>
        <p>
          {t.storeRestart} <code className={ui.code}>tmt colab stop</code> {t.restartThen}{' '}
          <code className={ui.code}>tmt colab serve</code>.
        </p>
      </BrowserDisclosure>
    </div>
  );
}
