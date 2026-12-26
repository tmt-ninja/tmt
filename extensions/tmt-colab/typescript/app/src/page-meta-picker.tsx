import { type ReactNode, useEffect, useRef, useState, useSyncExternalStore } from 'react';
import { Check, ChevronDown, Plus } from 'lucide-react';
import { BrowserAction } from '@tmt/browser-ui/react';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
  Sheet,
  SheetContent,
  SheetTitle,
  SheetTrigger,
  UiTheme,
} from '@tmt/browser-ui/ui';
import { PROJECTS_PER_PAGE } from './bootstrap.js';
import type { ManagementPort } from './management.js';
import type { PageProjectState } from './page-projects.js';
import { projectFailureText } from './project-failure.js';
import { compareProjects, projectCounts, userProjectNameError } from './projects.js';
import { SaveRefused } from './save.js';
import { text } from './strings.js';
import { getTheme, subscribeTheme } from './theme.js';
import type { PageBinding, PageView } from './transport.js';
import { useMedia } from './use-media.js';

const t = text.pageMeta;
type Choice = { id: string; name: string };
export type Picker = { port: ManagementPort; notify(message: string): void } & (
  | { kind: 'owner'; view: PageView; binding: PageBinding }
  | { kind: 'labels'; projects: PageProjectState; pageId: string; children?: ReactNode }
);

export type LabelPicker =
  | Extract<Picker, { kind: 'labels' }>
  | { kind: 'pending'; children?: ReactNode };

export function PageMetaPicker(props: Picker | LabelPicker) {
  const phone = useMedia('(max-width: 500px)');
  const theme = useSyncExternalStore(subscribeTheme, getTheme, () => 'light' as const);
  const [open, setOpen] = useState(false);
  const busy = useRef(false);
  const title = props.kind === 'owner' ? t.changeOwner : t.editLabels;
  const labels = props.kind === 'labels' ? props.projects.labels : [];
  const trigger =
    props.kind === 'owner' ? (
      <button type="button" className="page-meta-owner" title={title}>
        {t.owner}{' '}
        <strong title={props.view.owner?.name}>{props.view.owner?.name ?? t.noOwner}</strong>{' '}
        <ChevronDown size={13} />
      </button>
    ) : (
      <button
        type="button"
        className={labels.length ? 'page-meta-labels' : 'page-meta-add'}
        aria-label={labels.length ? text.pageBar.editLabels(labels.join(', ')) : t.addLabel}
        title={labels.join(', ') || t.addLabel}
        disabled={props.kind === 'pending'}
        style={props.kind === 'pending' ? { visibility: 'hidden' } : undefined}
      >
        {props.children}
        {labels.length ? (
          <span className="page-meta-add" title={t.addLabel}>
            <Plus size={14} />
          </span>
        ) : (
          <>
            <Plus size={14} />
            {t.addLabel}
          </>
        )}
      </button>
    );
  // Reserve the actual trigger's footprint before the first catalog read. No picker
  // can open until we have the page's project membership to use as the edit base.
  if (props.kind === 'pending') return <UiTheme theme={theme}>{trigger}</UiTheme>;
  const change = (next: boolean) => {
    if (!busy.current) setOpen(next);
  };
  const body = <Choices picker={props} busy={busy} close={() => setOpen(false)} />;
  return (
    <UiTheme theme={theme}>
      {phone ? (
        <Sheet open={open} onOpenChange={change}>
          <SheetTrigger asChild>{trigger}</SheetTrigger>
          <SheetContent side="bottom" className="page-meta-picker">
            <SheetTitle>{title}</SheetTitle>
            {body}
          </SheetContent>
        </Sheet>
      ) : (
        <Popover open={open} onOpenChange={change}>
          <PopoverTrigger asChild>{trigger}</PopoverTrigger>
          <PopoverContent align="start" className="page-meta-picker" aria-label={title}>
            <strong>{title}</strong>
            {body}
          </PopoverContent>
        </Popover>
      )}
    </UiTheme>
  );
}

/** Keep the displayed owner or label set as the base throughout this edit. */
function Choices({
  picker,
  busy,
  close,
}: {
  picker: Picker;
  busy: { current: boolean };
  close(): void;
}) {
  const shown = useRef(picker).current;
  const labels = shown.kind === 'labels';
  const initial = labels ? shown.projects.labels : [shown.view.owner?.id ?? ''];
  const [selection, setSelection] = useState(initial);
  const [choices, setChoices] = useState<Choice[]>();
  const [query, setQuery] = useState('');
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string>();
  const alive = useRef(false);
  const list = useRef<HTMLDivElement>(null);
  useEffect(() => {
    let current = true;
    alive.current = true;
    async function load() {
      if (shown.kind === 'owner') {
        const agents = [...(await shown.port.agents!())];
        const owner = shown.view.owner;
        if (owner && !agents.some((agent) => agent.id === owner.id)) agents.push(owner);
        return [{ id: '', name: t.noOwner }, ...agents];
      }
      const home = await shown.projects.refresh();
      if (!home) throw new Error(t.unavailable);
      return projectCounts(home.pages, home.projects).map(({ name }) => ({ id: name, name }));
    }
    void load().then(
      (items) => {
        if (current) setChoices(items);
      },
      () => {
        if (current) setError(t.unavailable);
      },
    );
    return () => {
      current = false;
      alive.current = false;
    };
  }, [shown]);
  const filter = query.trim();
  const visible =
    choices?.filter(({ name }) => name.toLowerCase().includes(filter.toLowerCase())) ?? [];
  const create =
    labels &&
    choices &&
    !userProjectNameError(filter) &&
    !choices.some(({ name }) => name === filter);
  const full = selection.length >= PROJECTS_PER_PAGE;
  const changed = JSON.stringify(initial) !== JSON.stringify(selection);
  function choose(id: string) {
    if (!labels) setSelection([id]);
    else
      setSelection(
        selection.includes(id)
          ? selection.filter((s) => s !== id)
          : [...selection, id].sort(compareProjects),
      );
  }
  async function apply() {
    if (busy.current || !changed) return;
    busy.current = true;
    setPending(true);
    setError(undefined);
    try {
      if (shown.kind === 'owner') {
        const revision = await shown.binding.metadataRevision!(shown.view, 'team');
        if (!alive.current) return;
        await shown.binding.metadata!('page.set', { owner: selection[0] || null }, revision);
      } else {
        const home = await shown.projects.refresh();
        if (!alive.current) return;
        const page = home?.pages.find((row) => row.id === shown.pageId);
        if (
          !page ||
          page.archived ||
          JSON.stringify(page.projects ?? []) !== JSON.stringify(initial)
        ) {
          setError(home ? t.stale : t.unavailable);
          return;
        }
        await shown.port.setProjects([{ pageId: shown.pageId, projects: selection }]);
        await shown.projects.refresh();
      }
      if (alive.current) {
        shown.notify(labels ? t.savedLabels : t.savedOwner);
        close();
      }
    } catch (failure) {
      setError(
        labels
          ? projectFailureText(failure)
          : failure instanceof SaveRefused
            ? failure.message
            : t.failed,
      );
    } finally {
      busy.current = false;
      setPending(false);
    }
  }
  const search = labels ? t.searchLabels : t.searchAgent;
  return (
    <>
      <p>{labels ? t.labelsHint : t.ownerHint}</p>
      <input
        type="search"
        aria-label={search}
        placeholder={search}
        value={query}
        disabled={pending}
        onChange={(event) => setQuery(event.currentTarget.value)}
        onKeyDown={(event) => {
          if (event.key === 'Enter' && !event.nativeEvent.isComposing) {
            event.preventDefault();
            list.current?.querySelector<HTMLButtonElement>('button:enabled')?.click();
          }
        }}
      />
      <div className="page-meta-options" ref={list} aria-busy={!choices && !error}>
        {visible.map(({ id, name }) => {
          const on = selection.includes(id);
          return (
            <button
              type="button"
              key={id}
              disabled={pending || (labels && full && !on)}
              aria-pressed={on}
              onClick={() => choose(id)}
            >
              {labels ? '#' + name : name}
              {on && <Check size={16} />}
            </button>
          );
        })}
        {create && (
          <button
            type="button"
            disabled={pending || full}
            onClick={() => {
              setChoices([{ id: filter, name: filter }, ...choices]);
              setQuery('');
              choose(filter);
            }}
          >
            <Plus size={14} />
            {t.create(filter)}
          </button>
        )}
        {choices && !visible.length && !create && <p>{labels ? t.invalid : t.noAgents}</p>}
      </div>
      {error && <p role="alert">{error}</p>}
      <div className="page-meta-actions">
        <small>
          {labels
            ? selection.length + ' / ' + PROJECTS_PER_PAGE
            : choices?.find(({ id }) => id === selection[0])?.name}
        </small>
        <BrowserAction
          type="button"
          variant="ghost"
          label={t.cancel}
          disabled={pending}
          onActivate={close}
        />
        <BrowserAction
          type="button"
          variant="primary"
          label={t.done}
          disabled={pending || !changed}
          onActivate={() => void apply()}
        />
      </div>
    </>
  );
}
