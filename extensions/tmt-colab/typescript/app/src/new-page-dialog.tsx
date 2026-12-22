import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type KeyboardEvent,
} from 'react';
import {
  BrowserAction,
  BrowserDialog,
  BrowserDisclosure,
  BrowserField,
} from '@tmt/browser-ui/react';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  UiTheme,
} from '@tmt/browser-ui/ui';
import '@tmt/browser-ui/ui.css';
import { Plus } from 'lucide-react';
import { getTheme, subscribeTheme } from './theme.js';
import { CopyCommand } from './copy-command.js';
import { TeamFields, useTeamFields } from './team-fields.js';
import type { PageTransport } from './transport.js';
import { ParentNotAttached, ManagementError, type ManagementPort } from './management.js';
import { TemplateBadges, templateMeta } from './template-card.js';
import {
  createCommand,
  htmlReason,
  noteTemplates,
  pickerOrder,
  type TemplateEntry,
  type TemplateListing,
} from './templates.js';
import { text } from './strings.js';
import './new-page-dialog.css';

const t = text.templates;
/** The filter field and source chips appear once the list is longer than this. */
const FILTER_FROM = 6;
/** The Creator's No agent item; the design system's Select reserves the empty value. */
const NO_AGENT = 'none';
const RECENT_KEY = 'colab-recent-templates';
const CREATOR_KEY = 'colab-new-page-creator';

function stored(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}
function store(key: string, value: string) {
  try {
    localStorage.setItem(key, value);
  } catch {
    // A private window keeps no preference; creating still works.
  }
}
/** The templates this browser created pages from, newest first. */
export function recentTemplates(): string[] {
  try {
    const value: unknown = JSON.parse(stored(RECENT_KEY) ?? '[]');
    return Array.isArray(value) ? value.filter((v): v is string => typeof v === 'string') : [];
  } catch {
    return [];
  }
}
function rememberTemplate(name: string) {
  store(
    RECENT_KEY,
    JSON.stringify([name, ...recentTemplates().filter((n) => n !== name)].slice(0, 8)),
  );
}

type Source = 'all' | 'builtIn' | 'space';
interface Props {
  open: boolean;
  onClose(): void;
  focusFallback(): HTMLElement | null;
  /** The owner; without one (a read-only adapter) the dialog gives the terminal command only. */
  management?: ManagementPort;
  transport?: PageTransport;
  /** Preselect this template (Use on a template). */
  initialTemplate?: string;
  onCreated?(pageId: string): void;
  /** Browse all templates: the Templates page. */
  onBrowse?(): void;
  /** The project the page starts in: the list's view of one project (#6707). */
  project?: string;
  /** The owner's projects, to change or clear it. */
  projects?: readonly string[];
}
/** The Blank page card: a page of blocks, no template (#6707). Not a template name's grammar. */
const BLANK = 'blank:';
const NO_PROJECT = '\u0000none';

/**
 * New page (#5076, #5077): a title, a template from cards, and a creator. Create page makes the
 * page on this machine through the owner (`page.new`) and opens it. An attempt that may have
 * reached the owner keeps its operation ID, so a retry after a lost reply finds the page it made.
 */
export function NewPageDialog({ open, ...props }: Props) {
  return open ? <NewPage {...props} /> : null;
}

function NewPage({
  onClose,
  focusFallback,
  management,
  transport,
  initialTemplate,
  onCreated,
  onBrowse,
  project: viewProject,
  projects = [],
}: Omit<Props, 'open'>) {
  const ids = useId();
  const titleRef = useRef<HTMLInputElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const [title, setTitle] = useState('');
  const [listing, setListing] = useState<TemplateListing | 'failed'>();
  const [attempt, setAttempt] = useState(0);
  const [picked, setPicked] = useState(initialTemplate ?? BLANK);
  const [html, setHtml] = useState(false);
  /** Why the page needs HTML, for the terminal command only: Create page sends no reason. */
  const [reason, setReason] = useState('');
  const [created, setCreated] = useState<string>();
  const form = useTeamFields(transport, management);
  const [query, setQuery] = useState('');
  const [source, setSource] = useState<Source>('all');
  const agents = form.agents;
  const [creator, setCreator] = useState<string>(() => stored(CREATOR_KEY) ?? '');
  const [project, setProject] = useState(viewProject);
  const theme = useSyncExternalStore(subscribeTheme, getTheme);
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);
  const [titleError, setTitleError] = useState(false);
  /** The operation of the last attempt that may have reached the owner, kept for a retry. */
  const operation = useRef<{ id: string; key: string } | undefined>(undefined);
  const alive = useRef(true);
  useEffect(
    () => () => {
      alive.current = false;
    },
    [],
  );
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
  const ordered = useMemo(
    () =>
      listing && listing !== 'failed' ? pickerOrder(listing.templates, recentTemplates()) : [],
    [listing],
  );
  const filtering = ordered.length > FILTER_FROM;
  const counts = {
    all: ordered.length + 1,
    builtIn: ordered.filter((tpl) => tpl.source === 'builtIn').length + 1,
    space: ordered.filter((tpl) => tpl.source === 'space').length,
  };
  const needle = query.trim().toLowerCase();
  // Blank page is TMT's own first card, as a template is.
  const showBlank = source !== 'space' && (!needle || t.blankName.toLowerCase().includes(needle));
  const shown = ordered.filter(
    (tpl) =>
      (source === 'all' || tpl.source === source) &&
      (!needle ||
        tpl.name.includes(needle) ||
        tpl.summary.toLowerCase().includes(needle) ||
        (tpl.author ?? '').toLowerCase().includes(needle)),
  );
  const blank = picked === BLANK;
  const chosen: TemplateEntry | undefined = blank
    ? undefined
    : (ordered.find((tpl) => tpl.name === picked || tpl.id === picked) ??
      ordered.find((tpl) => tpl.default));
  /** The cards in order, for the arrow keys: Blank page first. */
  const keys = [...(showBlank ? [BLANK] : []), ...shown.map((tpl) => tpl.name)];
  const chosenKey = blank ? BLANK : chosen?.name;
  const needsReason = !!chosen || (blank && html);
  const given = htmlReason(reason);
  const command = createCommand(
    title,
    chosen,
    project,
    blank && html,
    typeof given === 'object' ? given.reason : undefined,
  );
  const creatorAgent = agents?.find((agent) => agent.id === creator);

  async function create() {
    if (busy || created || !form.valid || !management || (!chosen && !blank)) return;
    const name = title.trim();
    if (!name) {
      setTitleError(true);
      titleRef.current?.focus();
      return;
    }
    const key = JSON.stringify([
      name,
      chosen?.name ?? BLANK,
      project ?? '',
      creatorAgent?.id ?? '',
      blank && html,
      form.team,
      form.parent,
      form.owner,
    ]);
    // The same request again (a retry) keeps its operation, so a page already made is found.
    if (operation.current?.key !== key) operation.current = { id: crypto.randomUUID(), key };
    setBusy(true);
    setError(undefined);
    try {
      const pageId = await management.newPage({
        operationId: operation.current.id,
        title: name,
        ...(chosen
          ? { template: chosen.id ?? chosen.name }
          : html
            ? { kind: 'html' as const }
            : {}),
        ...(form.team ? { team: form.team } : {}),
        ...(form.parent ? { parentPageId: form.parent } : {}),
        ...(form.owner ? { owner: form.owner } : {}),
        ...(project ? { project } : {}),
        ...(creatorAgent ? { creator: { agent: creatorAgent } } : {}),
      });
      if (chosen) rememberTemplate(chosen.name);
      store(CREATOR_KEY, creatorAgent?.id ?? '');
      if (!alive.current) return;
      onCreated?.(pageId);
      onClose();
    } catch (failure) {
      if (!alive.current) return;
      if (failure instanceof ParentNotAttached) {
        setCreated(failure.pageId);
        setBusy(false);
        return;
      }
      const code = failure instanceof ManagementError ? failure.code : 'UNKNOWN';
      // A refusal wrote nothing, so a new attempt may use a new operation.
      if (code !== 'UNKNOWN' && code !== 'UNAVAILABLE') operation.current = undefined;
      setError(code === 'COLAB_TEAM_TAKEN' ? text.teamWorkPage.taken : t.createRefused(code));
      setBusy(false);
    }
  }

  /** Arrows move the selection through the cards (the list keeps focus); Enter creates. */
  function move(event: KeyboardEvent<HTMLElement>) {
    if (event.key === 'Enter') {
      event.preventDefault();
      void create();
      return;
    }
    if (!keys.length) return;
    const columns = listRef.current
      ? getComputedStyle(listRef.current).gridTemplateColumns.split(' ').length
      : 1;
    const steps: Record<string, number> = {
      ArrowRight: 1,
      ArrowLeft: -1,
      ArrowDown: columns,
      ArrowUp: -columns,
    };
    const index = Math.max(0, keys.indexOf(chosenKey ?? ''));
    let next: number;
    if (event.key === 'Home') next = 0;
    else if (event.key === 'End') next = keys.length - 1;
    else if (event.key in steps)
      next = Math.min(keys.length - 1, Math.max(0, index + steps[event.key]!));
    else return;
    event.preventDefault();
    const target = keys[next]!;
    setPicked(target);
    setHtml(false);
    listRef.current
      ?.querySelector<HTMLElement>(`[data-template="${CSS.escape(target)}"]`)
      ?.scrollIntoView({ block: 'nearest' });
  }

  function openPage(id: string) {
    onCreated?.(id);
    onClose();
  }
  if (created)
    return (
      <BrowserDialog
        open
        title={t.newPageTitle}
        onDismiss={onClose}
        actions={
          <BrowserAction
            type="button"
            variant="primary"
            label={text.teamWorkPage.open(title)}
            onActivate={() => openPage(created)}
          />
        }
      >
        <p role="alert">{text.teamWorkPage.partial}</p>
      </BrowserDialog>
    );
  const optionId = (name: string) => `${ids}-option-${name === BLANK ? 'blank' : name}`;
  return (
    <BrowserDialog
      open
      size={initialTemplate ? 'wide' : undefined}
      title={t.newPageTitle}
      onDismiss={() => {
        if (!busy) onClose();
      }}
      initialFocus={() => titleRef.current}
      focusFallback={focusFallback}
      actions={
        <>
          <BrowserAction
            type="button"
            variant="secondary"
            label={t.cancel}
            disabled={busy}
            onActivate={onClose}
          />
          {management && (
            <BrowserAction
              type="button"
              variant="primary"
              label={busy ? t.creating : t.create}
              busy={busy}
              disabled={!form.valid || (!chosen && !blank)}
              leadingIcon={<Plus aria-hidden="true" />}
              onActivate={() => void create()}
            />
          )}
        </>
      }
    >
      <form
        className="new-page"
        onSubmit={(event) => {
          event.preventDefault();
          void create();
        }}
      >
        <BrowserField
          controlId={`${ids}-title`}
          label={t.titleLabel}
          errorId={`${ids}-title-error`}
          error={titleError ? t.titleRequired : undefined}
          invalid={titleError}
          renderControl={(props) => (
            <input
              {...props}
              ref={titleRef}
              value={title}
              placeholder={t.titlePlaceholder}
              autoComplete="off"
              maxLength={512}
              onChange={(event) => {
                setTitle(event.target.value);
                setTitleError(false);
              }}
            />
          )}
        />
        {management && (
          <>
            <fieldset className="new-page-layout" disabled={busy}>
              <legend className="new-page-label">{text.teamWorkPage.layout}</legend>
              <label>
                <input
                  type="radio"
                  name={ids}
                  checked={blank && !html}
                  onChange={() => {
                    setPicked(BLANK);
                    setHtml(false);
                  }}
                />
                {text.teamWorkPage.blocks}
              </label>
              <label>
                <input
                  type="radio"
                  name={ids}
                  checked={!blank || html}
                  onChange={() => {
                    setPicked(BLANK);
                    setHtml(true);
                  }}
                />
                {text.teamWorkPage.html}
              </label>
            </fieldset>
            <TeamFields form={form} disabled={busy} onOpen={openPage} />
            <BrowserDisclosure
              summary={chosen ? t.templateLabel + ' · ' + chosen.name : t.chooseTemplate}
              open={initialTemplate ? true : undefined}
            >
              <div className="new-page-templates" role="group" aria-labelledby={`${ids}-templates`}>
                <div className="new-page-templates-head">
                  <span id={`${ids}-templates`} className="new-page-label">
                    {t.templateLabel}
                  </span>
                  {onBrowse && (
                    <button type="button" className="new-page-link" onClick={onBrowse}>
                      {t.browseAll}
                    </button>
                  )}
                </div>
                {listing === undefined ? (
                  <p className="new-page-note" role="status">
                    {t.loading}
                  </p>
                ) : listing === 'failed' ? (
                  <p className="new-page-note" role="alert">
                    {t.loadFailed}{' '}
                    <button
                      type="button"
                      className="new-page-link"
                      onClick={() => setAttempt((n) => n + 1)}
                    >
                      {t.retry}
                    </button>
                  </p>
                ) : (
                  <>
                    {filtering && (
                      <div className="new-page-filter">
                        <input
                          type="search"
                          className="new-page-filter-field"
                          aria-label={t.filterPlaceholder}
                          placeholder={t.filterPlaceholder}
                          value={query}
                          onChange={(event) => setQuery(event.target.value)}
                          onKeyDown={(event) => {
                            if (event.key === 'ArrowDown' || event.key === 'ArrowUp') move(event);
                            if (event.key === 'Enter') move(event);
                          }}
                        />
                        <div
                          className="new-page-sources"
                          role="radiogroup"
                          aria-label={t.filterLabel}
                        >
                          {(['all', 'builtIn', 'space'] as const).map((key) => (
                            <button
                              key={key}
                              type="button"
                              role="radio"
                              aria-checked={source === key}
                              className="new-page-source"
                              onClick={() => setSource(key)}
                            >
                              {key === 'all' ? t.all : key === 'builtIn' ? t.tmt : t.thisSpace}
                              <span className="new-page-source-count">{counts[key]}</span>
                            </button>
                          ))}
                        </div>
                      </div>
                    )}
                    <div className="new-page-scroll" data-scrolls={shown.length > 6 || undefined}>
                      <div
                        ref={listRef}
                        className="new-page-cards"
                        role="listbox"
                        tabIndex={0}
                        aria-labelledby={`${ids}-templates`}
                        aria-activedescendant={
                          chosenKey && keys.includes(chosenKey) ? optionId(chosenKey) : undefined
                        }
                        onKeyDown={move}
                      >
                        {showBlank && (
                          <div
                            id={optionId(BLANK)}
                            role="option"
                            aria-selected={blank}
                            data-template={BLANK}
                            className="new-page-card"
                            onClick={() => {
                              setPicked(BLANK);
                              setHtml(false);
                              listRef.current?.focus();
                            }}
                          >
                            <span className="new-page-card-name">
                              <span>{t.blankName}</span>
                            </span>
                            <span className="new-page-card-meta">
                              {blank && html ? text.teamWorkPage.html : t.blankMeta}
                            </span>
                          </div>
                        )}
                        {shown.map((tpl) => (
                          <div
                            key={tpl.name}
                            id={optionId(tpl.name)}
                            role="option"
                            aria-selected={!blank && tpl.name === chosen?.name}
                            data-template={tpl.name}
                            className="new-page-card"
                            onClick={() => {
                              setPicked(tpl.name);
                              listRef.current?.focus();
                            }}
                          >
                            <span className="new-page-card-name">
                              <span>{tpl.name}</span>
                              <TemplateBadges template={tpl} />
                            </span>
                            <span className="new-page-card-meta">
                              {templateMeta(tpl, false)}
                              {tpl.source === 'space' && tpl.author ? ` · ${t.by(tpl.author)}` : ''}
                            </span>
                          </div>
                        ))}
                      </div>
                      {!keys.length && <p className="new-page-note">{t.none}</p>}
                    </div>
                  </>
                )}
              </div>
            </BrowserDisclosure>
          </>
        )}
        {management && (projects.length > 0 || project) && (
          <BrowserField
            controlId={`${ids}-project`}
            label={t.projectLabel}
            renderControl={(props) => (
              <UiTheme theme={theme}>
                <Select
                  value={project ?? NO_PROJECT}
                  onValueChange={(value) => setProject(value === NO_PROJECT ? undefined : value)}
                >
                  <SelectTrigger {...props} className="tmt:w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value={NO_PROJECT}>{t.noProject}</SelectItem>
                    {[...new Set([...(project ? [project] : []), ...projects])].map((name) => (
                      <SelectItem key={name} value={name}>
                        {name}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </UiTheme>
            )}
          />
        )}
        {management && (
          <BrowserField
            controlId={`${ids}-creator`}
            label={t.creatorLabel}
            descriptionId={`${ids}-creator-note`}
            description={form.agentError ? t.agentsUnavailable : undefined}
            renderControl={(props) => (
              // The design system's Select, as the page view's Group by (#6292); it opens in this
              // dialog's own layer.
              <UiTheme theme={theme}>
                <Select
                  value={creatorAgent ? creator : NO_AGENT}
                  disabled={!agents}
                  onValueChange={(value) => setCreator(value === NO_AGENT ? '' : value)}
                >
                  <SelectTrigger {...props} className="tmt:w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value={NO_AGENT}>{t.noAgent}</SelectItem>
                    {agents?.map((agent) => (
                      <SelectItem key={agent.id} value={agent.id}>
                        {agent.name} · {t.myMachine}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </UiTheme>
            )}
          />
        )}
        {error && !form.holder && (
          <p className="new-page-error" role="alert">
            {error}
          </p>
        )}
        <BrowserDisclosure summary={t.terminal} divided open={management ? undefined : true}>
          <div className="new-page-terminal">
            {needsReason && (
              <BrowserField
                controlId={`${ids}-reason`}
                label={t.reasonLabel}
                descriptionId={`${ids}-reason-note`}
                description={t.reasonNote}
                errorId={`${ids}-reason-error`}
                error={given === 'invalid' ? t.reasonInvalid : undefined}
                invalid={given === 'invalid'}
                renderControl={(props) => (
                  <input
                    {...props}
                    value={reason}
                    autoComplete="off"
                    onChange={(event) => setReason(event.target.value)}
                    // The reason is for the terminal: Enter here does not create the page.
                    onKeyDown={(event) => {
                      if (event.key === 'Enter') event.preventDefault();
                    }}
                  />
                )}
              />
            )}
            {/* Another command has not been copied yet, so it starts without the feedback. */}
            <CopyCommand
              key={command}
              command={command}
              enabled={!needsReason || typeof given === 'object'}
            />
          </div>
        </BrowserDisclosure>
      </form>
    </BrowserDialog>
  );
}
