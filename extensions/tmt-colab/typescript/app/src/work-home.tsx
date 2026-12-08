import { openPrStatus } from './open-pr-status.js';
import { WorkRow as WorkRowPart, WorkDoneCellContent } from '@tmt/browser-ui/work-display';
import '@tmt/browser-ui/work.css';
import './page-list.css';
import './work-home.css';
import {
  BrowserAvatar,
  BrowserList,
  BrowserListRow,
  BrowserProgressBar,
} from '@tmt/browser-ui/react';
import { countText } from '@tmt/browser-ui/static';
import { FileText, List, Pin, Plus, Search } from 'lucide-react';
import { WorkOrderView } from './work-order-view.js';
import { teamTree } from './team-work-model.js';
import { TeamTreeView } from './team-work.js';
import {
  Badge,
  Button,
  Empty,
  EmptyTitle,
  Popover,
  PopoverContent,
  PopoverTrigger,
  UiTheme,
} from '@tmt/browser-ui/ui';
import { getTheme, subscribeTheme } from './theme.js';
import { getRouteApi, Link, useLocation, useRouter } from '@tanstack/react-router';
import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from 'react';
import { useOwnerActivity } from './use-owner-activity.js';
import { HomePinnedPages, HomeTitleLink, type HomeTitleHints } from './home-titles.js';
import { WORK_HOME_PATH, WORK_LIST_PATH } from './list-history.js';
import { useQuickSwitcher } from './quick-switcher-context.js';
import { AppHeader } from './app-header.js';
import { useHomeSpace, useSpaceTitle } from './home-space.js';
import { NewPageDialog } from './new-page-dialog.js';
import { text } from './strings.js';
import type { PageSummary, PageTransport } from './transport.js';
import type { WorkFactView } from './reading-details.js';
import { computedTone, StatusDetailsBody } from './work-band-live.js';
import type { SectionSummary } from './bootstrap.js';
import { sectionMark, sectionTotals, sectionWord, stuckSection } from './section-view.js';
import {
  byAttention,
  doneChart,
  byTodoAttention,
  inProject,
  inProgress,
  waitingQuestionPages,
  overview,
  overviewStatus,
  projectSections,
  recentlyDone,
  type Period,
  type WorkItem,
  type WorkSearch,
  workItems,
} from './work-home-model.js';

/** Set on a Work home entry whose URL is its whole view (#6612). */
type WorkEntry = { workView?: true };

const rootRoute = getRouteApi('__root__');
const workRoute = getRouteApi('/');
const t = text.workHome;
const PROJECT_KEY = 'tmt-colab-work-project';
const SHOWN = 5;
const pageCountLabels = {
  working: t.inProgressPages,
  'needs-you': t.needsYouPages,
  blocked: t.blockedPages,
};

/** A short age, as the spec's rows write it: `3 min`, `2 h`, `1 day`. */
function age(at: number | undefined, now: number): string {
  if (at === undefined) return '';
  const minutes = Math.max(0, Math.round((now - at) / 60_000));
  if (minutes < 1) return 'now';
  if (minutes < 60) return `${minutes} min`;
  const hours = Math.round(minutes / 60);
  if (hours < 24) return `${hours} h`;
  const days = Math.round(hours / 24);
  return `${days} ${days === 1 ? 'day' : 'days'}`;
}
const dayLabel = (at: number) => new Date(at).toLocaleDateString('en', { weekday: 'short' });
const dateLabel = (at: number) =>
  new Date(at).toLocaleDateString('en', { month: 'short', day: 'numeric' });
const doneLabel = (at: number, now: number) => {
  const time = new Date(at).toLocaleTimeString('en', { hour: '2-digit', minute: '2-digit' });
  return new Date(at).toDateString() === new Date(now).toDateString()
    ? `Today ${time}`
    : `${dateLabel(at)} ${time}`;
};

/** The project this browser remembers; the URL's choice comes first (#6612). */
function storedProject(): string | undefined {
  try {
    return localStorage.getItem(PROJECT_KEY) ?? undefined;
  } catch {
    return undefined;
  }
}
function storeProject(project: string | undefined) {
  try {
    if (project === undefined) localStorage.removeItem(PROJECT_KEY);
    else localStorage.setItem(PROJECT_KEY, project);
  } catch {
    // A browser without storage keeps the choice in the URL only.
  }
}

/** The list status as the page's computed state: "not checked yet" reads as unknown there. */
const factState = (status: WorkItem['status']): WorkFactView['state'] =>
  status === 'unchecked' ? 'unknown' : status;

/**
 * A row's status dot opens its details (spec 工作頁細節 › 操作): a page's work facts, read once when
 * opened by its owner; a to-do's details are its list status only.
 */
function RowStatus({ item, transport }: { item: WorkItem; transport: PageTransport }) {
  const [facts, setFacts] = useState<WorkFactView | 'reading' | 'failed'>();
  const reading = useRef<AbortController>(undefined);
  useEffect(() => () => reading.current?.abort(), []);
  const open = (next: boolean) => {
    if (!next || !transport.workFacts || facts === 'reading') return;
    reading.current?.abort();
    const controller = new AbortController();
    reading.current = controller;
    setFacts('reading');
    transport
      .workFacts(item.pageId, controller.signal, { blockId: item.blockId })
      .then(setFacts, () => {
        if (!controller.signal.aborted) setFacts('failed');
      });
  };
  const view = typeof facts === 'object' ? facts : undefined;
  const state = view?.state ?? factState(item.status);
  const theme = useSyncExternalStore(subscribeTheme, getTheme, () => 'light' as const);
  return (
    <UiTheme theme={theme}>
      <Popover onOpenChange={open}>
        <PopoverTrigger asChild>
          <button
            type="button"
            className="work-home-row-status"
            title={state === 'waiting-ci' ? openPrStatus(view?.pulls).label : undefined}
            aria-label={t.statusDetails(item.number ?? item.title)}
          >
            <span
              className="tmt-ui-work-dot"
              data-state={view?.state ?? item.status}
              aria-hidden="true"
            />
          </button>
        </PopoverTrigger>
        <PopoverContent align="start" className="work-status-details work-home-status-details">
          {facts === 'reading' ? (
            <p>{t.statusReading}</p>
          ) : (
            <>
              {/* Where the page is stuck comes first (#6619), then its status in full. */}
              <SectionDetails sections={view?.sections ?? item.sections} />
              <StatusDetailsBody
                state={state}
                change={
                  transport.workFacts &&
                  ((url, ignore) =>
                    transport.workFacts!(item.pageId, new AbortController().signal, {
                      blockId: item.blockId,
                      exclusion: { url, ignore },
                    }).then(setFacts))
                }
                {...(view ? { facts: view } : {})}
                {...(item.status === 'blocked' && item.next ? { blocked: item.next } : {})}
              />
            </>
          )}
        </PopoverContent>
      </Popover>
    </UiTheme>
  );
}

function OwnerCell({ owner }: { owner: NonNullable<WorkItem['owner']> }) {
  return (
    <span className="tmt-ui-work-owner">
      <BrowserAvatar name={owner.name} kind="agent" size="s" decorative />
      <span>{owner.name}</span>
    </span>
  );
}

/** Use counted sections when available and direct sub-pages otherwise. */
function PageProgress({ item }: { item: WorkItem }) {
  const progress = item.sections ? sectionTotals(item.sections) : item.work;
  const label = progress
    ? item.sections
      ? text.sections.summaryLabel(progress.done, progress.total)
      : t.subpageProgress(progress.done, progress.total)
    : t.progressUnavailable;
  return (
    <span className="work-home-sections">
      <span className="work-home-progress" role="img" aria-label={label} title={label}>
        <span
          style={{ width: progress?.total ? `${(100 * progress.done) / progress.total}%` : 0 }}
        />
      </span>
      <span aria-hidden="true">
        {progress ? text.sections.count(progress.done, progress.total) : '—'}
      </span>
    </span>
  );
}

/** The status detail names the section that is stuck, then lists every counted section. */
function SectionDetails({ sections }: { sections?: readonly SectionSummary[] }) {
  if (!sections?.length) return null;
  const stuck = stuckSection(sections);
  return (
    <div className="work-home-section-details">
      {stuck && <p>{text.sections.stuck(sectionWord(stuck.state), stuck.title)}</p>}
      <ul>
        {sections.map((section) => {
          const view = sectionMark(section);
          return (
            <li key={section.id} data-level={section.level}>
              <span
                className="tmt-ui-state-mark"
                data-shape={view.shape}
                data-tone={view.tone}
                aria-hidden="true"
              />
              <span>{section.title}</span>
              <span>{view.count}</span>
            </li>
          );
        })}
      </ul>
    </div>
  );
}

function WorkRow({
  item,
  now,
  transport,
  pageRow = false,
}: {
  item: WorkItem;
  now: number;
  transport: PageTransport;
  pageRow?: boolean;
}) {
  // The title's link covers the row (work-home.css), so the status and owner controls sit beside
  // it rather than inside a link.
  return (
    <WorkRowPart
      words={t.highPriorityBadge}
      className={pageRow ? 'work-home-row work-home-page-row' : 'work-home-row'}
      state={item.status}
      number={item.number}
      statusControl={<RowStatus item={item} transport={transport} />}
      priority={item.high ? 'high' : 'normal'}
      title={
        <Link
          className="work-home-row-link"
          to="/pages/$pageId"
          params={{ pageId: item.pageId }}
          {...(item.blockId ? { search: { anchor: item.blockId } } : {})}
        >
          {item.icon && (
            <span className="page-list-icon" aria-hidden="true">
              {item.icon}
            </span>
          )}
          {item.title}
        </Link>
      }
      next={rowSummary(item)}
      sections={pageRow || item.sections ? <PageProgress item={item} /> : undefined}
      ownerControl={item.owner ? <OwnerCell owner={item.owner} /> : undefined}
      time={age(item.lastMs, now)}
    />
  );
}

function rowSummary(item: WorkItem): string | undefined {
  if (item.status === 'waiting-ci')
    return [openPrStatus().label, item.next].filter(Boolean).join(' · ');
  if (item.status === 'blocked' && item.next) return `Blocked: ${item.next}`;
  if (item.status === 'needs-you') {
    const section = item.sections && stuckSection(item.sections);
    if (section?.state === 'needs-you') return `${t.status['needs-you']}: ${section.title}`;
    if (item.needsYou) return t.waitingOnYou(item.needsYou);
    return item.next ? `${t.status['needs-you']}: ${item.next}` : t.status['needs-you'];
  }
  return item.next;
}

function TodoRow({ item, now }: { item: WorkItem; now: number }) {
  const status = overviewStatus(item.status);
  const waiting = status === 'needs-you';
  return (
    <li>
      <Link
        className="work-home-todo"
        to="/pages/$pageId"
        params={{ pageId: item.pageId }}
        search={{ anchor: item.blockId }}
      >
        <span className="work-home-todo-mark" aria-hidden="true" />
        <span className="work-home-todo-number">{item.number}</span>
        <span className="work-home-todo-title">
          <span>{item.title}</span>
          <small>{item.pageTitle}</small>
        </span>
        <span className="work-home-todo-status" data-waiting={waiting || undefined}>
          {waiting ? t.status['needs-you'] : (item.owner?.name ?? (status && t.status[status]))}
        </span>
        <span className="work-home-todo-time">{age(item.lastMs, now)}</span>
      </Link>
    </li>
  );
}

function WorkLandingSection({
  title,
  count,
  extra,
  children,
}: {
  title: string;
  count: number;
  extra?: ReactNode;
  children: ReactNode;
}) {
  const id = useId();
  if (!count) return null;
  return (
    <section aria-labelledby={id}>
      <div className="work-landing-heading">
        <h2 id={id}>
          {title}
          <Badge variant="secondary" aria-hidden="true">
            {countText(count)}
          </Badge>
        </h2>
        {extra}
      </div>
      <BrowserList className="work-landing-rows" label={title}>
        {children}
      </BrowserList>
    </section>
  );
}

function WorkLandingActions({
  pageCount,
  newPageAction,
}: {
  pageCount: number;
  newPageAction?: ReactNode;
}) {
  const switcher = useQuickSwitcher();
  return (
    <div className="work-landing-actions">
      <Button
        type="button"
        variant="outline"
        className="work-landing-search"
        aria-label={text.quickSwitcher.title}
        aria-haspopup="dialog"
        aria-expanded={switcher?.open ?? false}
        onClick={(event) => {
          if (!event.nativeEvent.isTrusted || !switcher) return;
          switcher.control.current = event.currentTarget;
          switcher.activate();
        }}
      >
        <Search aria-hidden="true" />
        <span>{text.quickSwitcher.title}</span>
      </Button>
      <Button variant="outline" asChild>
        <Link to={WORK_LIST_PATH}>
          <List aria-hidden="true" />
          {text.pageList.allPages}{' '}
          <span className="work-landing-count">{countText(pageCount)}</span>
        </Link>
      </Button>
      {newPageAction}
    </div>
  );
}

function WorkLanding({
  pages,
  items,
  now,
  hints,
  management,
}: {
  pages: readonly PageSummary[];
  items: readonly WorkItem[];
  now: number;
  hints?: HomeTitleHints;
  management?: PageTransport['management'];
}) {
  const pinned = management ? pages.filter((page) => page.pinned && !page.archived) : [];
  const recent = pages
    .filter((page) => !page.archived && page.pageType !== 'shell')
    .sort((a, b) => (b.lastUpdateAtMs ?? 0) - (a.lastUpdateAtMs ?? 0))
    .slice(0, 5);
  const waiting = waitingQuestionPages(pages);
  const waitingIds = new Set(waiting.map(({ page }) => page.id));
  const progress = inProgress(items).filter((item) => !waitingIds.has(item.pageId));

  return (
    <div className="work-landing">
      <div className="work-landing-column">
        <WorkLandingSection title={t.needsHeading} count={waiting.length}>
          {waiting.map(({ page, question }) => {
            const prompt = question.asker
              ? t.waitingPrompt(question.asker, question.prompt)
              : question.prompt;
            return (
              <BrowserListRow
                key={page.id}
                data-work-waiting-question=""
                leading={
                  <span className="tmt-ui-work-dot" data-state="needs-you" aria-hidden="true" />
                }
                title={<HomeTitleLink page={page} hints={hints} />}
                description={<span title={prompt}>{prompt}</span>}
                state={
                  question.count > 1 ? (
                    <span className="tmt-ui-chip work-landing-state" data-tone="waiting">
                      <span className="tmt-ui-chip-label">
                        {t.waitingQuestions(question.count)}
                      </span>
                    </span>
                  ) : null
                }
                metadata={
                  question.askedAtMs === undefined ? undefined : age(question.askedAtMs, now)
                }
              />
            );
          })}
        </WorkLandingSection>
        <WorkLandingSection title={t.progressHeading} count={progress.length}>
          {progress.map((item) => {
            const sections = item.sections;
            const section =
              sections &&
              (stuckSection(sections) ?? sections.find(({ state }) => state !== 'done'));
            const totals = sections && sectionTotals(sections);
            const status = overviewStatus(item.status);
            const tone = computedTone(item.status);
            return (
              <li
                key={item.key}
                className="tmt-ui-list-row work-landing-progress-row"
                data-tracker={totals ? '' : undefined}
              >
                <Link
                  className="work-landing-title"
                  to="/pages/$pageId"
                  params={{ pageId: item.pageId }}
                  title={item.title}
                >
                  {item.title}
                </Link>
                {totals ? (
                  <>
                    <BrowserProgressBar
                      share={totals.done / totals.total}
                      label={text.sections.summaryLabel(totals.done, totals.total)}
                      tone={item.status === 'blocked' ? 'blocked' : undefined}
                    />
                    <span className="work-landing-count" aria-hidden="true">
                      {text.sections.count(totals.done, totals.total)}
                    </span>
                    <span className="work-landing-section" title={section?.title}>
                      {section?.title}
                    </span>
                  </>
                ) : (
                  <span className="work-landing-time">{age(item.lastMs, now)}</span>
                )}
                <span
                  className="tmt-ui-chip work-landing-state"
                  data-tone={tone === 'muted' ? undefined : tone}
                >
                  <span className="tmt-ui-chip-label">{status && t.status[status]}</span>
                </span>
              </li>
            );
          })}
        </WorkLandingSection>
      </div>
      <div className="work-landing-column">
        <WorkLandingSection title={t.pinnedHeading} count={pinned.length}>
          {pinned.map((page) => (
            <BrowserListRow
              key={page.id}
              leading={<Pin className="work-landing-pin" aria-hidden="true" />}
              title={<HomeTitleLink page={page} hints={hints} />}
              state={null}
            />
          ))}
        </WorkLandingSection>
        <WorkLandingSection
          title={t.updatedHeading}
          count={recent.length}
          extra={
            <Link className="work-landing-all" to={WORK_LIST_PATH}>
              {text.pageList.allPages}
            </Link>
          }
        >
          {recent.map((page) => (
            <BrowserListRow
              key={page.id}
              leading={
                <span className="work-landing-file" aria-hidden="true">
                  {page.summary?.icon || <FileText />}
                </span>
              }
              title={<HomeTitleLink page={page} hints={hints} />}
              metadata={age(page.lastUpdateAtMs ?? undefined, now)}
              state={null}
            />
          ))}
        </WorkLandingSection>
      </div>
    </div>
  );
}

/** The page and to-do views share project scope. Project order has its own URL entry. */
export function WorkHome() {
  const space = workRoute.useLoaderData();
  const { transport } = rootRoute.useRouteContext();
  const router = useRouter();
  const { pages, hints: titleHints } = useHomeSpace(space);
  const now = space.readAt;
  // The view is the URL (#6612): each change is a history entry, so Back and Forward restore it.
  const search = workRoute.useSearch();
  const navigate = workRoute.useNavigate();
  const view = search.view ?? (search.order ? 'pages' : undefined);
  const entry = useLocation({ select: (location) => (location.state as WorkEntry).workView });
  const go = (patch: Partial<WorkSearch>, replace = false) => {
    const same = (Object.keys(patch) as (keyof WorkSearch)[]).every(
      (key) => JSON.stringify(patch[key]) === JSON.stringify(search[key]),
    );
    if (same && (!replace || entry)) return;
    void navigate({
      search: (previous) => ({ ...previous, ...patch }),
      state: (previous) => ({ ...previous, workView: true }) as typeof previous,
      replace,
      resetScroll: false,
    });
  };
  // The remembered project applies only to an entry whose URL names none and that no choice here
  // made: an entry reached by Back after choosing All stays All.
  const hasProjectFilter = view === 'pages' || view === 'todos';
  const remembered =
    hasProjectFilter && !entry && search.project === undefined ? storedProject() : undefined;
  useEffect(() => {
    // The Work component stays mounted while a clicked page is loading. The destination
    // has its own history state; it must not trigger a Work search replacement.
    const target = router.latestLocation;
    const targetView = target.search.view ?? (target.search.order ? 'pages' : undefined);
    if (!entry && hasProjectFilter && target.pathname === WORK_HOME_PATH && targetView === view)
      go({ project: search.project ?? remembered }, true);
    // Initialize each explicit project view, including navigation from the landing.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [entry, hasProjectFilter, remembered, search.project]);
  const project = search.project ?? remembered;
  const period: Period = search.period ?? 'week';
  const only = search.status;
  const expanded = new Set(search.more);
  const [newPage, setNewPage] = useState(false);
  const theme = useSyncExternalStore(subscribeTheme, getTheme, () => 'light' as const);
  useSpaceTitle(t.title, 'Colab');
  const all = useMemo(() => workItems(pages), [pages]);
  const tree = useMemo(() => (view === 'team' ? teamTree(pages) : undefined), [pages, view]);
  const opened = new Set(search.open);
  const toggleOpen = (pageId: string) => {
    const next = new Set(opened);
    if (!next.delete(pageId)) next.add(pageId);
    go({ open: next.size ? [...next] : undefined });
  };
  const midnight = new Date(now).setHours(0, 0, 0, 0);
  const updatedToday = pages.filter(
    (page) => !page.archived && (page.lastUpdateAtMs ?? 0) >= midnight,
  ).length;
  const reread = useMemo(() => () => void router.invalidate(), [router]);
  useOwnerActivity(transport, all, space.pages, reread);
  const projectNames = useMemo(() => {
    const names = [...(space.projects ?? [])];
    for (const item of all)
      for (const name of item.projects) if (!names.includes(name)) names.push(name);
    return names;
  }, [space.projects, all]);
  // A remembered project that no page names any more falls back to every project.
  const scope = project !== undefined && projectNames.includes(project) ? project : undefined;
  const items = view === 'pages' ? all.filter((item) => inProject(item, scope)) : [];
  const todoItems = useMemo(
    () => (view === 'todos' ? workItems(pages, 'todos') : []),
    [pages, view],
  );
  const todos = todoItems.filter((item) => inProject(item, scope)).sort(byTodoAttention);
  const todoCounts = overview(todos);
  const todosOmitted =
    view === 'todos' &&
    pages.some(
      (page) =>
        !page.archived &&
        page.summary?.todosOmitted &&
        (scope === undefined || page.projects?.includes(scope)),
    );
  const canOpenOrder =
    !!scope && (!!space.projectOrders || !!space.projectOrdersOmitted?.includes(scope));
  const editingOrder = search.order && canOpenOrder ? scope : undefined;
  const orderItems = useMemo(
    () =>
      editingOrder
        ? workItems(pages, 'order')
            .filter((item) => inProject(item, editingOrder) && item.status !== 'done')
            .sort(byAttention)
        : [],
    [pages, editingOrder],
  );
  const pageCounts = overview(items);
  const week = doneChart(items, 'week', now);
  const chart = doneChart(items, period, now);
  const sections = projectSections(items, scope === undefined ? projectNames : [scope], now)
    .filter((section) => scope === undefined || section.name === scope)
    .map((section) => ({
      section,
      rows: section.open.filter(
        (item) => only === undefined || overviewStatus(item.status) === only,
      ),
    }))
    .filter(({ rows }) => rows.length > 0);
  // A day from another period or an older reading names no cell: the whole recent list.
  const cell =
    search.day === undefined ? -1 : chart.cells.findIndex((entry) => entry.from === search.day);
  const chosen = cell < 0 ? undefined : chart.cells[cell];
  const recent = recentlyDone(items, 10, chosen);
  const doneToday = doneChart(items, 'today', now).total;
  const openIn = (name: string | undefined) =>
    (view === 'pages' ? all : todoItems).filter(
      (item) => item.status !== 'done' && inProject(item, name),
    ).length;
  const cellLabel = (index: number) =>
    period === 'today'
      ? `${new Date(chart.cells[index].from).getHours()}:00`
      : chart.cells[index].current
        ? t.today
        : period === 'week'
          ? dayLabel(chart.cells[index].from)
          : dateLabel(chart.cells[index].from);
  const busiest = Math.max(1, ...chart.cells.map((entry) => entry.count));
  const newPageAction = transport.management && (
    <Button
      type="button"
      onClick={(event) => {
        if (event.nativeEvent.isTrusted) setNewPage(true);
      }}
    >
      <Plus aria-hidden="true" />
      {t.newPage}
    </Button>
  );

  return (
    <section className="work-home tmt-ui-page" data-work-home>
      <AppHeader workView="home" remote={{ deviceName: transport.backendName }} />
      <div className="work-home-body colab-catalog-column" data-shell-content-column="padded">
        <div className="work-home-head" data-shell-head-row>
          <h1 className="colab-catalog-title work-home-title">{t.title}</h1>
          {!view && (
            <UiTheme theme={theme}>
              <WorkLandingActions
                pageCount={pages.filter((page) => !page.archived).length}
                newPageAction={pages.length ? newPageAction : undefined}
              />
            </UiTheme>
          )}
          {/* The team tree spans every project (#7314): its view has no project filter. */}
          {hasProjectFilter && (
            <div className="work-home-projects" role="group" aria-label={t.projectFilter}>
              {[
                undefined,
                ...projectNames.filter(
                  (name) =>
                    name === scope ||
                    (view === 'pages'
                      ? openIn(name) > 0
                      : todoItems.some((item) => inProject(item, name))),
                ),
              ].map((name) => (
                <button
                  key={name ?? ''}
                  type="button"
                  className="work-home-project"
                  aria-pressed={scope === name}
                  onClick={() => {
                    storeProject(name);
                    go({ project: name, day: undefined, more: undefined, order: undefined });
                  }}
                >
                  {name ?? t.all}
                  <span>{openIn(name)}</span>
                </button>
              ))}
              {canOpenOrder && (
                <button
                  type="button"
                  className="work-home-project"
                  onClick={() => go({ order: editingOrder ? undefined : true })}
                >
                  {editingOrder ? t.backToHome : t.projectOrder}
                </button>
              )}
            </div>
          )}
        </div>

        {!view ? (
          <UiTheme theme={theme}>
            {pages.length ? (
              <WorkLanding
                pages={pages}
                items={all}
                now={now}
                hints={titleHints}
                management={transport.management}
              />
            ) : (
              <Empty className="work-landing-empty">
                <EmptyTitle>{t.emptySpace}</EmptyTitle>
                {newPageAction}
              </Empty>
            )}
          </UiTheme>
        ) : editingOrder ? (
          <WorkOrderView
            key={editingOrder}
            project={editingOrder}
            refresh={reread}
            rows={orderItems}
            listed={space.projectOrders?.[editingOrder]}
            omitted={space.projectOrdersOmitted?.includes(editingOrder) ?? false}
            transport={transport}
            renderRow={(item) => <WorkRow item={item} now={now} transport={transport} />}
          />
        ) : (
          <>
            {transport.management && (
              <HomePinnedPages
                pages={pages}
                projects={scope === undefined ? [] : [scope]}
                hints={titleHints}
              />
            )}
            {view === 'pages' && all.length > 0 && (
              <ul className="work-home-overview" aria-label={t.now}>
                {(['working', 'needs-you', 'blocked'] as const).map((status) => (
                  <li key={status} data-state={status}>
                    <button
                      type="button"
                      className="tmt-ui-work-count"
                      aria-label={`${pageCounts.counts[status]} ${t.status[status]}`}
                      aria-pressed={only === status}
                      onClick={() => go({ status: only === status ? undefined : status })}
                    >
                      <span className="tmt-ui-work-count-number">{pageCounts.counts[status]}</span>
                      <span>{pageCountLabels[status]}</span>
                    </button>
                  </li>
                ))}
                <li>
                  <span className="tmt-ui-work-count-number">{week.total}</span>
                  <span>{t.donePages}</span>
                </li>
              </ul>
            )}
            {view !== 'team' && (
              <p className="work-home-view-bar">
                {view === 'pages'
                  ? t.byAttention
                  : t.todoCounts(todoCounts.open, todoCounts.counts['needs-you'])}
              </p>
            )}
            {tree ? (
              <TeamTreeView
                tree={tree}
                open={opened}
                onToggle={toggleOpen}
                now={now}
                updatedToday={updatedToday}
              />
            ) : view === 'todos' ? (
              <div>
                {todos.length ? (
                  <ul className="work-home-todos">
                    {todos.map((item) => (
                      <TodoRow key={item.key} item={item} now={now} />
                    ))}
                  </ul>
                ) : (
                  <p className="work-home-none">{t.noTodos}</p>
                )}
                <p className="work-home-none">{t.todoEligibility}</p>
                {todosOmitted && <p className="work-home-none">{t.todosOmitted}</p>}
              </div>
            ) : !all.length ? (
              <div className="work-home-empty">
                <p>{t.empty}</p>
                {transport.management && (
                  <button type="button" className="tmt-ui-action" onClick={() => setNewPage(true)}>
                    {t.newPage}
                  </button>
                )}
              </div>
            ) : (
              <>
                {only && (
                  <button
                    type="button"
                    className="work-home-clear"
                    onClick={() => go({ status: undefined })}
                  >
                    {t.showAll}
                  </button>
                )}
                {!sections.length && <p className="work-home-none">{t.noPages}</p>}
                <div className="work-home-project-grid">
                  {sections.map(({ section, rows }) => {
                    const key = section.name ?? '';
                    const open = expanded.has(key);
                    const shown = open ? rows : rows.slice(0, SHOWN);
                    return (
                      <section
                        key={key}
                        className="work-home-page-group"
                        aria-label={section.name ?? t.noProject}
                      >
                        <div className="work-home-section-head">
                          <h3>
                            {section.name ?? t.noProject}
                            {section.prefix ? <span>{section.prefix}</span> : null}
                          </h3>
                          <span className="work-home-section-counts">
                            {t.projectCount(section.open.length, section.counts['needs-you'] ?? 0)}
                          </span>
                        </div>
                        <div className="work-home-rows">
                          {shown.map((item) => (
                            <WorkRow
                              key={item.key}
                              item={item}
                              now={now}
                              transport={transport}
                              pageRow
                            />
                          ))}
                        </div>
                        {rows.length > SHOWN ? (
                          <button
                            type="button"
                            className="work-home-more"
                            aria-expanded={open}
                            onClick={() => {
                              const next = new Set(expanded);
                              if (open) next.delete(key);
                              else next.add(key);
                              go({ more: next.size ? [...next] : undefined });
                            }}
                          >
                            {open ? t.showFewer : t.showMore(rows.length - SHOWN)}
                          </button>
                        ) : null}
                        {section.name &&
                          (space.projectOrders?.[section.name] ||
                            space.projectOrdersOmitted?.includes(section.name)) &&
                          !scope && (
                            <button
                              type="button"
                              className="work-home-more"
                              onClick={() => {
                                storeProject(section.name);
                                go({
                                  project: section.name,
                                  order: true,
                                  day: undefined,
                                  more: undefined,
                                });
                              }}
                            >
                              {t.projectOrder}
                            </button>
                          )}
                      </section>
                    );
                  })}
                </div>

                <div className="work-home-completion">
                  <section className="work-home-card" aria-labelledby="work-home-done">
                    <div className="work-home-card-head">
                      <h2 id="work-home-done">{t.done}</h2>
                      <span className="work-home-periods" role="group" aria-label={t.period}>
                        {(['today', 'week', 'month'] as const).map((choice) => (
                          <button
                            key={choice}
                            type="button"
                            aria-pressed={period === choice}
                            onClick={() =>
                              go({ period: choice === 'week' ? undefined : choice, day: undefined })
                            }
                          >
                            {t.periods[choice]}
                          </button>
                        ))}
                      </span>
                    </div>
                    <p className="work-home-total">
                      <span>{chart.total}</span> {t.doneTotal(chart.previous, period)}
                    </p>
                    <ul className="tmt-ui-work-done" aria-label={t.done} data-period={period}>
                      {chart.cells.map((entry, index) => (
                        <li key={entry.from}>
                          <button
                            type="button"
                            className="tmt-ui-work-done-cell"
                            aria-label={t.doneCell(cellLabel(index), entry.count)}
                            aria-pressed={cell === index}
                            data-current={entry.current ? '' : undefined}
                            onClick={() => go({ day: cell === index ? undefined : entry.from })}
                          >
                            <WorkDoneCellContent
                              count={entry.count}
                              max={busiest}
                              label={
                                period === 'week' || entry.current || index % 6 === 0
                                  ? cellLabel(index)
                                  : ''
                              }
                            />
                          </button>
                        </li>
                      ))}
                    </ul>
                  </section>
                </div>
                <h2 className="work-home-heading">
                  {chosen ? t.recentIn(cellLabel(cell)) : t.recent}{' '}
                  {!chosen ? <span>{t.recentCount(doneToday)}</span> : null}
                  {chosen ? (
                    <button
                      type="button"
                      className="work-home-clear"
                      onClick={() => go({ day: undefined })}
                    >
                      {t.clearDay}
                    </button>
                  ) : null}
                </h2>
                {recent.length ? (
                  <ul className="work-home-recent">
                    {recent.map((item) => (
                      <li key={item.key}>
                        <Link to="/pages/$pageId" params={{ pageId: item.pageId }}>
                          <span className="work-home-recent-mark" aria-hidden="true">
                            ✓
                          </span>
                          <span className="work-home-recent-number">{item.number ?? ''}</span>
                          <span className="work-home-recent-title">{item.title}</span>
                          {item.owner ? (
                            <span className="work-home-recent-owner">
                              <BrowserAvatar
                                name={item.owner.name}
                                kind="agent"
                                size="s"
                                decorative
                              />
                              <span>{item.owner.name}</span>
                            </span>
                          ) : null}
                          <span className="work-home-recent-release">{item.release ?? ''}</span>
                          <span className="work-home-recent-time">
                            {doneLabel(item.doneAtMs!, now)}
                          </span>
                        </Link>
                      </li>
                    ))}
                  </ul>
                ) : (
                  <p className="work-home-none">{t.nothingDone}</p>
                )}
              </>
            )}
          </>
        )}
        <NewPageDialog
          open={newPage}
          onClose={() => setNewPage(false)}
          management={transport.management}
          onCreated={(pageId) => void router.navigate({ to: '/pages/$pageId', params: { pageId } })}
          onBrowse={() => {
            setNewPage(false);
            void router.navigate({ to: '/templates' });
          }}
          focusFallback={() => null}
        />
      </div>
    </section>
  );
}
