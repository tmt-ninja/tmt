import { renameOnOpen } from './work-band.js';
import { useOwnerActivity } from './use-owner-activity.js';
import { workItems } from './work-home-model.js';
import { useShortcuts } from './use-shortcuts.js';
import { WorkFieldDetails } from './work-band.js';
import { useMedia } from './use-media.js';
import '@tmt/browser-ui/manage-list.css';
import './shortcut-dialogs.css';
import type { Shortcut } from './shortcuts.js';
import { rereadInPlace, useSummaryFill } from './home-fill.js';
import { useHomeSpace } from './home-space.js';
import {
  BrowserChip,
  BrowserMenu,
  BrowserProgressBar,
  type BrowserTab,
} from '@tmt/browser-ui/react';
import { getRouteApi, useRouter } from '@tanstack/react-router';
import {
  Archive,
  ArchiveRestore,
  ArrowDownUp,
  Bookmark,
  ExternalLink,
  ListFilter,
  Pencil,
  Pin,
  Plus,
} from 'lucide-react';
import {
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type FocusEvent,
} from 'react';
import type { ProjectWriting } from './project-dialogs.js';
import { projectFailureText } from './project-failure.js';
import {
  ManagePage,
  ManageProjectsDialog,
  NewProjectDialog,
  ShortcutDialog,
  ArchivedTopicsList,
  PageOperationDialog,
} from './late-dialogs.js';
import { pinFailureText } from './pins.js';
import {
  applyProjectChanges,
  authorCounts,
  waitingCount,
  filterPages,
  projectCounts,
  withProject,
  type PageFilter,
  type PageSort,
  type ProjectChange,
} from './projects.js';
import {
  DEFAULT_VIEW,
  HOME_STAGES,
  type HomeView,
  pageStage,
  stageCounts,
  takeStage,
  listProgress,
  needsYou,
  statusTab,
  type PageStage,
  type HomeStage,
} from './list-stage.js';
import type { PageState } from './bootstrap.js';
import { ShortcutMenuRequestSlot } from './shortcut-menu-request.js';
import { inProjects } from './project-scope.js';
import { RetentionHint } from './retention-hint.js';
import { CopyCommand } from './copy-command.js';
import './page-operation-dialog.css';
import './archived-topics-list.css';
import { useArchivedTopics } from './archived-topics.js';
import { runPageOperations, type PageOperation } from './page-operations.js';
import { operationStatus } from './page-operation-status.js';
import { usePageListKeys } from './page-list-keys.js';
import { useListTop } from './page-list-rows.js';
import { workFrameRoute, useWorkFrame } from './work-frame.js';
import { pageTitle } from './page-index.js';
import {
  editFromSearch,
  SharedPageListSearch,
  searchFromEdit,
  toggleProject,
  type Condition,
  type SearchEdit,
} from './page-list-search.js';
import { DocumentTabsContext, useDocumentStrip } from './document-tabs.js';
import { HomePinnedPages, HomeTitleLink } from './home-titles.js';
import { PAGE_LIMIT } from './page-projects.js';
import {
  Button,
  Empty,
  EmptyHeader,
  EmptyTitle,
  EmptyDescription,
  EmptyContent,
  UiTheme,
} from '@tmt/browser-ui/ui';
import {
  PageListTable,
  PageListControls,
  PageListTabs,
  PageListBulkActions,
  PageListRowMenu,
  PageListProjectPicker,
} from '@tmt/browser-ui/data-table';
import { countText } from '@tmt/browser-ui/static';
import { pageUpdate } from './page-index.js';
import '@tmt/browser-ui/ui.css';
import { getTheme, subscribeTheme } from './theme.js';
import { text } from './strings.js';
import type { PageSummary } from './transport.js';
import './page-list.css';

const t = text.pageList;
// The table counts actions for every matching page to reserve the column width.
// Reuse the drawings even for rows that have yet to enter the viewport.
const actionIcons = {
  open: <ExternalLink />,
  pin: <Pin />,
  archive: <Archive />,
  restore: <ArchiveRestore />,
};
const rootRoute = getRouteApi('__root__');
/** The list's row heights outlive it, so Back puts every row where it was (#8655). */
const rowHeights = { table: new Map<string, number>(), cards: new Map<string, number>() };
export { validateHomeSearch, type HomeSearch } from './page-list-filter.js';
import { pageListFilter, type HomeSearch } from './page-list-filter.js';

/**
 * A stage tab with no page. While the list is still reading the pages' sub-pages it says so instead of
 * claiming the tab is empty; an empty In progress names where pages without sub-pages are and offers
 * the way out, and never opens another tab by itself.
 */
function StageEmpty({
  stage,
  scope,
  reading,
  choose,
}: {
  stage: PageStage;
  scope: string | undefined;
  reading: boolean;
  choose(view: HomeStage): void;
}) {
  if (reading) return <p>{t.readingDetails}</p>;
  if (scope !== undefined) return <p>{t.noStageInProject[stage](scope)}</p>;
  if (stage === 'discussion') return <p>{t.noDiscussion}</p>;
  if (stage === 'done') return <p>{t.noDone}</p>;
  const empty = t.noInProgress;
  const link = (label: string, view: HomeStage) => (
    <button
      type="button"
      className="page-empty-link"
      onClick={(event) => {
        if (event.isTrusted) choose(view);
      }}
    >
      {label}
    </button>
  );
  return (
    <p>
      {empty.before}
      {link(empty.discussion, 'discussion')}
      {empty.between}
      {link(empty.all, 'all')}
      {empty.after}
    </p>
  );
}

export function Home() {
  const homeRoute = getRouteApi('/_work/work/list');
  const theme = useSyncExternalStore(subscribeTheme, getTheme, () => 'light' as const);
  const phone = useMedia('(max-width: 760px)');
  const space = workFrameRoute.useLoaderData();
  const { transport, space: spaceId, managedList } = rootRoute.useRouteContext();
  const shortcutRequest = useContext(ShortcutMenuRequestSlot);
  const routeSearch = homeRoute.useSearch();
  const projectNames = projectCounts(space.pages, space.projects).map((project) => project.name);
  const projects = routeSearch.project?.filter((name) => projectNames.includes(name));
  const search = { ...routeSearch, project: projects?.length ? projects : undefined };
  const navigate = homeRoute.useNavigate();
  const router = useRouter();
  const { pages: listedPages, hints: titleHints } = useHomeSpace(space);
  // What this list's own archive, restore or delete finished (#6707): shown at once, until a list
  // read agrees. A read taken before the owner folded the change would otherwise put it back.
  const [finishedOps, setFinishedOps] = useState<ReadonlyMap<string, PageOperation>>(new Map());
  const homePages = useMemo(
    () =>
      finishedOps.size
        ? listedPages.flatMap((page) => {
            const done = finishedOps.get(page.id);
            if (done === 'page.delete') return [];
            return done ? [{ ...page, archived: done === 'page.archive' }] : [page];
          })
        : listedPages,
    [listedPages, finishedOps],
  );
  useEffect(() => {
    setFinishedOps((now) => {
      if (!now.size) return now;
      const listed = new Map(space.pages.map((page) => [page.id, page]));
      const waiting = [...now].filter(([id, done]) => {
        const page = listed.get(id);
        if (done === 'page.delete') return page !== undefined;
        return page !== undefined && !!page.archived !== (done === 'page.archive');
      });
      return waiting.length === now.size ? now : new Map(waiting);
    });
  }, [space.pages]);
  const refreshActivity = useCallback(
    () => void rereadInPlace(() => router.invalidate()),
    [router],
  );
  const activityItems = useMemo(() => workItems(space.pages), [space.pages]);
  useOwnerActivity(transport, activityItems, space.pages, refreshActivity);
  const port = transport.management;
  const shortcuts = useShortcuts(spaceId);
  const [shortcutDialog, setShortcutDialog] = useState<'save' | 'edit' | 'manage'>();
  const [shortcutTarget, setShortcutTarget] = useState<string>();
  const shortcutFromMenu = useRef(false);
  const currentShortcut = shortcuts.items.find((item) => item.id === search.shortcut);
  function savedShortcut(item: Shortcut) {
    setShortcutDialog(undefined);
    void navigate({ search: { ...item.search, shortcut: item.id }, resetScroll: false });
  }

  // The owner folds summaries in the background: while an active page has none the list reads
  // again, and an empty stage tab says it is reading until the pages are in or the tries are up.
  const reading = useSummaryFill(
    port ? homePages.filter((p) => !p.archived && !p.summary).length : 0,
    () => rereadInPlace(() => router.invalidate()),
  );
  const archived = !!port && search.archived === true;
  const [operation, setOperation] = useState<{ kind: PageOperation; pages: PageSummary[] }>();
  // Read again when the Archived view opens and around a delete, which keeps them (#9479).
  const topics = useArchivedTopics(port, `${archived} ${operation?.kind === 'page.delete'}`);
  // Only the owner app has tabs; a list without them is every active page, as All is.
  const view: HomeView = archived
    ? 'archived'
    : port && search.needs === true
      ? 'needs'
      : port
        ? (search.stage ?? DEFAULT_VIEW)
        : 'all';
  const sort: PageSort = search.sort ?? 'updated';
  const routeFilter = pageListFilter({ ...search, ...(!port ? { stage: undefined } : {}) });
  // The list follows the search as it is typed (#6688): the draft's text, projects and creators
  // filter at once, while the route (and so Back and Forward) takes them on Enter or when the field
  // loses focus.
  const [live, setLive] = useState<Pick<PageFilter, 'projects' | 'authors' | 'text'>>();
  const filter: PageFilter = live ? { ...routeFilter, ...live } : routeFilter;
  const shown = homePages.filter((p) =>
    archived ? Boolean(p.archived) : search.includeArchived || !p.archived,
  );
  // The pages the tab holds: a stage tab keeps the pages at that stage, so one that has not
  // reported its sub-pages yet is in none of them.
  const staged = filter.stage ? shown.filter((p) => pageStage(p) === filter.stage) : shown;
  // The projects are the base: filters, counts and the needs-you chip see only the pages in them.
  // One project identifies the list scope and its empty copy.
  const scope = filter.projects.length === 1 ? filter.projects[0] : undefined;
  const scoped = inProjects(staged, filter.projects);
  const projectKey = filter.projects.join('\n');
  // The tabs count what the scope holds: an archived page counts only under Archived, and a page
  // that has not reported its sub-pages yet under no stage.
  const archivedInScope = inProjects(
    homePages.filter((p) => p.archived),
    filter.projects,
  ).length;
  const topicsInScope = topics.list?.topics.filter(
    (topic) =>
      !filter.projects.length ||
      inProjects(
        homePages.filter((page) => page.id === topic.pageId),
        filter.projects,
      ).length > 0,
  );
  const activeInScope = inProjects(
    homePages.filter((p) => !p.archived),
    filter.projects,
  );
  const stages = stageCounts(activeInScope);
  const unreported = activeInScope.filter((p) => !p.summary).length;
  const tab = (id: HomeView, label: string, count: number, state?: BrowserTab['state']) => ({
    id,
    tabId: `page-list-tab-${id}`,
    panelId: `page-list-panel-${id}`,
    label,
    count,
    ...(state ? { state } : {}),
  });
  const waitingInScope = waitingCount(activeInScope);
  // All first; Needs you is a view of every active page, marked while any waits.
  const viewTabs = [
    tab('all', t.tabAll, activeInScope.length),
    tab(
      'needs',
      t.tabNeedsYou,
      waitingInScope,
      waitingInScope ? { mark: '◆', tone: 'waiting', word: t.tabNeedsYouWaiting } : undefined,
    ),
    tab('discussion', t.tabDiscussion, stages.discussion),
    tab('in-progress', t.tabInProgress, stages['in-progress']),
    tab('done', t.tabDone, stages.done),
    tab('archived', t.tabArchived, archivedInScope + (topicsInScope?.length ?? 0)),
  ];
  const [sortDirection, setSortDirection] = useState<'ascending' | 'descending'>('ascending');
  const filteredPages = filterPages(scoped, filter, sort);
  const pages = sortDirection === 'ascending' ? filteredPages : [...filteredPages].reverse();
  const pageById = new Map(pages.map((page) => [page.id, page]));
  const { scroller: section, compact, setCompact, openNewPage } = useWorkFrame();
  // Open document tabs take the bar beside the pill, so the compact row sticks below it (#8723).
  const stickyTop =
    useDocumentStrip() === undefined ? '--tmt-ui-shell-pill-top' : '--tmt-ui-shell-topbar-height';
  const controlsBoundary = useRef<HTMLDivElement>(null);
  const compactFocus = useRef<string | undefined>(undefined);
  useLayoutEffect(() => {
    if (!compactFocus.current) return;
    section.current
      ?.querySelector<HTMLElement>(compactFocus.current)
      ?.focus({ preventScroll: true });
    compactFocus.current = undefined;
  }, [compact, section]);
  useEffect(() => {
    const root = section.current;
    const boundary = controlsBoundary.current;
    if (!root || !boundary) return;
    // Observe normal flow, never the sticky row: its changing height must not move the trigger.
    // The inset is read when sizes change, not on every scroll: reading a style after the
    // windowed rows changed forced a style recalculation per scroll step (gui-smooth).
    let inset = 0;
    const readInset = () => {
      inset = Number.parseFloat(getComputedStyle(root).getPropertyValue(stickyTop)) || 0;
    };
    readInset();
    const measure = () => {
      const next =
        boundary.getBoundingClientRect().bottom <= root.getBoundingClientRect().top + inset;
      const active = document.activeElement;
      if (active instanceof HTMLElement && root.contains(active)) {
        if (next && active.closest('.page-list-create'))
          compactFocus.current = '.page-list-compact-create button';
        else if (!next && active.closest('.page-list-compact-create'))
          compactFocus.current = '.page-list-create button';
        else if (next && active.closest('.page-list-sort'))
          compactFocus.current = '.page-list-search [contenteditable]';
      }
      setCompact(next);
    };
    const observer = new IntersectionObserver(measure, { root });
    // An instant scroll can jump the marker from above to below a very short viewport
    // without changing its intersection ratio. The same geometry handles that jump.
    root.addEventListener('scroll', measure, { passive: true });
    const resize = new ResizeObserver(() => {
      readInset();
      measure();
    });
    resize.observe(root);
    for (const node of root.querySelectorAll(
      '.colab-catalog-head, .tmt-page-list-pins, .tmt-ui-tabs-header',
    ))
      resize.observe(node);
    observer.observe(boundary);
    return () => {
      observer.disconnect();
      resize.disconnect();
      root.removeEventListener('scroll', measure);
    };
  }, [section, setCompact, stickyTop, view, projectKey, space.pages]);
  useListTop(section, JSON.stringify([view, filter, sort]));
  const counts = projectCounts(scoped);
  const waiting = waitingCount(scoped);
  const showNeeds = waiting > 0 || filter.needsYou;
  const authors = authorCounts(staged);
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => setNow(Date.now()), [space.pages, archived]);

  // Each applied change is a history entry, so Back and Forward restore the filters (#6612); the
  // search text filters as it is typed and becomes an entry on Enter or blur, never per keystroke.
  function setSearch(patch: Partial<HomeSearch>) {
    void navigate({ search: (previous) => ({ ...previous, ...patch }), resetScroll: false });
  }
  /** The choice is the default the next visit opens on; All pages removes it. */
  // The side menu lists shortcuts, not projects: the owner's explicit pinned projects become
  // project shortcuts once, in order. A failed write leaves the migration for the next load.
  useEffect(() => {
    if (!port || !shortcuts.store) return;
    try {
      shortcuts.store.migrate(space.projectPins);
    } catch {
      // Unreadable or unwritable storage: the shortcut hook reports a read failure.
    }
  }, [port, shortcuts.store, space.projectPins]);
  // The shell's Shortcuts commands open this list's own dialogs.
  useEffect(() => {
    const held = shortcutRequest?.request;
    if (!held || !port || !shortcuts.store) return;
    if (held.kind === 'edit' && !shortcuts.items.some((item) => item.id === held.shortcut)) {
      try {
        // The store may have loaded before this hook's first subscription refresh.
        if (shortcuts.store.read().items.some((item) => item.id === held.shortcut)) return;
      } catch {
        // The hook reports an unreadable record; do not open an unrelated editor.
      }
      shortcutRequest.done(held.id);
      return;
    }
    shortcutRequest.done(held.id);
    shortcutFromMenu.current = true;
    setShortcutTarget(held.shortcut);
    setShortcutDialog(held.kind);
  }, [shortcutRequest, port, shortcuts.store, shortcuts.items]);
  // Every condition sits in the field as a token, whether typed, picked from Filter or set by a tab.
  const conditions: Condition[] = [
    ...(filter.state ? [filter.state].flat() : []).map((name) => ({
      kind: 'state' as const,
      name,
    })),
    ...(search.needs ? [{ kind: 'needs' as const, name: '' }] : []),
    ...(search.includeArchived ? [{ kind: 'include-archived' as const, name: '' }] : []),
  ];
  // The route search holds what is applied; the editor holds the draft until Enter applies it.
  // Compared in the editor's own shape, so applying a draft does not reset the editor under it.
  const applied = JSON.stringify(
    editFromSearch(routeFilter.projects, routeFilter.text, routeFilter.authors, conditions),
  );
  const lastApplied = useRef(applied);
  const [edit, setEditState] = useState(() =>
    editFromSearch(routeFilter.projects, routeFilter.text, routeFilter.authors, conditions),
  );
  /** A draft change: the list filters by it at once. */
  function setEdit(next: SearchEdit) {
    setEditState(next);
    const typed = searchFromEdit(next);
    // A draft that holds what is applied is no draft: the list shows the route. The editor reports
    // its unchanged text again after Enter, and that must not hold an applied word back (#6711).
    const sameNames = (a: readonly string[], b: readonly string[]) =>
      a.length === b.length && a.every((name, i) => name === b[i]);
    if (
      takeStage(typed.q).q === routeFilter.text &&
      sameNames(typed.projects, routeFilter.projects) &&
      sameNames(typed.authors, routeFilter.authors)
    ) {
      setLive(undefined);
      return;
    }
    // A `project:`, `by:` or `stage:` word still being typed is a token on its way, not text.
    const text = takeStage(typed.q)
      .q.replace(/(^|\s)(project|by|stage|state):\S*/g, '$1')
      .trim();
    setLive({ projects: typed.projects, authors: typed.authors, text });
  }
  const [resetKey, setResetKey] = useState(0);
  // Once the route holds what the draft shows, the draft gives way to it. Cleared any sooner, the
  // list would draw the old route for a frame and lose its scroll position.
  const caughtUp =
    live !== undefined &&
    live.text === routeFilter.text &&
    JSON.stringify([live.projects, live.authors]) ===
      JSON.stringify([routeFilter.projects, routeFilter.authors]);
  useEffect(() => {
    if (caughtUp) setLive(undefined);
  }, [caughtUp]);
  useEffect(() => {
    if (applied === lastApplied.current) return;
    // A change from outside the field (Back, a chip, a shortcut) replaces the draft.
    lastApplied.current = applied;
    setLive(undefined);
    setEditState(
      editFromSearch(routeFilter.projects, routeFilter.text, routeFilter.authors, conditions),
    );
    setResetKey((key) => key + 1);
    // `applied` is the whole dependency: it is the serialized filter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [applied]);
  function apply(next: SearchEdit) {
    const typed = searchFromEdit(next);
    // A typed `stage:name` selects the tab and leaves the search, as a tab click does.
    const { q, stage } = takeStage(typed.q);
    const { projects, authors } = typed;
    const held = stage ? viewConditions(typed.conditions, stage) : typed.conditions;
    lastApplied.current = JSON.stringify(editFromSearch(projects, q, authors, held));
    // The list shows what is applied from now on, a word the draft held back included (a `by:`
    // naming no creator is text once applied); the route catching up then clears it.
    setLive({ projects, authors, text: q });
    setSearch({
      by: authors.length ? authors : undefined,
      q: q || undefined,
      ...(stage ? stageSearch(stage) : {}),
      ...conditionSearch(projects, held),
    });
    if (stage) {
      setEditState(editFromSearch(projects, q, authors, held));
      setResetKey((key) => key + 1);
    }
  }
  function commitSearchDraft() {
    if (!live || caughtUp) return;
    // A token word left half typed is not applied as text.
    const typed = searchFromEdit(edit);
    apply(editFromSearch(live.projects, live.text, live.authors, typed.conditions));
  }
  function commitSearchOnToolbarExit(event: FocusEvent<HTMLElement>) {
    const to = event.relatedTarget;
    // A pointer press focuses the trigger before its click. Opening a toolbar menu commits
    // only after it accepts that activation, so navigation cannot replace the pressed button.
    if (
      to instanceof Element &&
      to.closest('.page-list-search-box, .page-list-filter-menu, .page-list-sort, [role="listbox"]')
    )
      return;
    commitSearchDraft();
  }
  function commitSearchOnMenuOpen(open: boolean) {
    if (open) commitSearchDraft();
  }
  /** The route search of the projects and conditions. */
  function conditionSearch(projects: readonly string[], held: readonly Condition[]) {
    const has = (kind: Condition['kind']) => held.some((condition) => condition.kind === kind);
    const states = held.flatMap((condition) =>
      condition.kind === 'state' ? [condition.name as PageState] : [],
    );
    return {
      project: projects.length ? [...projects] : undefined,
      state: states.length ? states : undefined,
      includeArchived: has('include-archived') || undefined,
      needs: has('needs') || undefined,
    } satisfies Partial<HomeSearch>;
  }
  /** A Filter choice changes one condition in the applied list and in the draft alike; typed
   * text stays a draft until Enter. */
  function toggleFromMenu(kind: 'project' | Condition['kind'], name = '') {
    const flipProject = (list: readonly string[]) =>
      kind !== 'project'
        ? [...list]
        : list.includes(name)
          ? list.filter((item) => item !== name)
          : [...list, name];
    const flipCondition = (list: readonly Condition[]): Condition[] => {
      if (kind === 'project') return [...list];
      if (list.some((item) => item.kind === kind && item.name === name))
        return list.filter((item) => !(item.kind === kind && item.name === name));
      return [...list, { kind, name }];
    };
    const typed = searchFromEdit(edit);
    const projects = flipProject(filter.projects);
    const held = flipCondition(conditions);
    lastApplied.current = JSON.stringify(
      editFromSearch(projects, filter.text, filter.authors, held),
    );
    setEdit(
      editFromSearch(
        flipProject(typed.projects),
        typed.q,
        typed.authors,
        flipCondition(typed.conditions),
      ),
    );
    setResetKey((key) => key + 1);
    setSearch(conditionSearch(projects, held));
  }
  /** The Needs you tab is the Needs me condition; another tab leaves it. */
  function viewConditions(held: readonly Condition[], id: HomeView): Condition[] {
    const rest = held.filter((condition) => condition.kind !== 'needs');
    return id === 'needs' ? [...rest, { kind: 'needs', name: '' }] : rest;
  }

  /** The route search of a tab: the default is the absence of both, and a stage leaves Archived. */
  function stageSearch(stage: HomeView): Partial<HomeSearch> {
    return {
      stage:
        stage === 'archived' || stage === 'needs' || stage === DEFAULT_VIEW ? undefined : stage,
      archived: stage === 'archived' ? true : undefined,
      needs: stage === 'needs' ? true : undefined,
    };
  }
  /** A tab click rewrites the stage: a `stage:name` still typed in the draft goes, so there is one. */
  function chooseView(id: HomeView) {
    // The tab's token changes in place; the rest of the draft stays a draft until Enter.
    const typed = searchFromEdit(edit);
    const { q, stage } = takeStage(typed.q);
    lastApplied.current = JSON.stringify(
      editFromSearch(
        filter.projects,
        stage ? q : filter.text,
        filter.authors,
        viewConditions(conditions, id),
      ),
    );
    setEdit(editFromSearch(typed.projects, q, typed.authors, viewConditions(typed.conditions, id)));
    setResetKey((key) => key + 1);
    setSearch({ ...stageSearch(id), ...(stage ? { q: q || undefined } : {}) });
  }
  function replaceDraft(next: SearchEdit) {
    setEdit(next);
    setResetKey((key) => key + 1);
    apply(next);
  }

  function clearFilters() {
    // The tab stays: its token is the one condition Escape keeps.
    const next = editFromSearch(
      [],
      '',
      [],
      port ? viewConditions([], view === 'all' ? DEFAULT_VIEW : view) : [],
    );
    setEdit(next);
    setResetKey((key) => key + 1);
    setSearch({
      project: undefined,
      by: undefined,
      q: undefined,
      state: undefined,
      includeArchived: undefined,
      ...(!port ? { needs: undefined } : {}),
    });
  }

  const [status, setStatus] = useState<{ text: string; failed: boolean }>();
  const [dialog, setDialog] = useState<
    { kind: 'new'; initial: string[] } | { kind: 'manage' } | undefined
  >();
  const [operating, setOperating] = useState(false);
  const operationReturn = useRef<HTMLElement | null>(null);
  function openRowOperation(kind: PageOperation, page: PageSummary) {
    const row = [...(section.current?.querySelectorAll<HTMLElement>('[data-page-id]') ?? [])].find(
      (element) => element.dataset.pageId === page.id,
    );
    operationReturn.current = row?.querySelector<HTMLElement>('.tmt-data-table-menu') ?? null;
    setOperation({ kind, pages: [page] });
  }
  function cancelOperation() {
    const target = operationReturn.current;
    operationReturn.current = null;
    setOperation(undefined);
    if (target)
      requestAnimationFrame(() => {
        if (target.isConnected) target.focus({ preventScroll: true });
      });
  }
  // The list owns the dialog even when a refreshed list no longer contains its page.
  const [managedPage, setManagedPage] = useState<Pick<PageSummary, 'id' | 'title'>>();
  const managedReturn = useRef<HTMLElement | null>(null);
  useLayoutEffect(() => {
    if (!managedPage) return;
    managedList.current = space;
    return () => {
      managedList.current = undefined;
    };
  }, [managedList, managedPage, space]);
  const [selectedIds, setSelectedIds] = useState<ReadonlySet<string>>(new Set());
  // Only pages the list shows count: a filter, a tab or a refresh drops the rest from the selection.
  const chosen = port ? pages.filter((page) => selectedIds.has(page.id)) : [];
  function toggleSelected(pageId: string) {
    setSelectedIds((previous) => {
      const next = new Set(previous);
      if (!next.delete(pageId)) next.add(pageId);
      return next;
    });
  }
  async function confirmOperation() {
    if (!operation || !port || operating) return;
    const { kind, pages: targets } = operation;
    setOperating(true);
    const batch = await runPageOperations(port, targets, kind);
    setOperating(false);
    operationReturn.current = null;
    setOperation(undefined);
    setStatus(operationStatus(batch, kind, targets.length));
    const finished = new Set(batch.done.map((page) => page.id));
    if (finished.size)
      setFinishedOps((now) => new Map([...now, ...[...finished].map((id) => [id, kind] as const)]));
    if (finished.size)
      setSelectedIds((previous) => new Set([...previous].filter((id) => !finished.has(id))));
    // A lost acknowledgment may have changed the page: show what the owner has.
    if (finished.size || batch.failed?.failure.code === 'UNKNOWN') await router.invalidate();
  }
  /** Add or remove one project on every selected page that does not have it yet (or still has it). */
  async function changeProject(name: string, present: boolean) {
    const changes: ProjectChange[] = [];
    let full = 0;
    for (const page of chosen) {
      if (Boolean(page.projects?.includes(name)) === present) continue;
      const change = withProject(page, name, present);
      if (change === 'capacity') full += 1;
      else changes.push(change);
    }
    if (!changes.length) {
      setStatus({
        text: full ? t.skippedFull(full) : t.nothingToChange,
        failed: full > 0,
      });
      return;
    }
    const outcome = await writing.save(changes);
    if (outcome.failure !== undefined) {
      setStatus({ text: writing.failureText(outcome.failure), failed: true });
      return;
    }
    const done = present
      ? t.addedToProject(name, changes.length)
      : t.removedFromProject(name, changes.length);
    setStatus({ text: full ? `${done} ${t.skippedFull(full)}` : done, failed: false });
  }
  const [projectsRequest, setProjectsRequest] = useState<{ pageId: string; count: number }>();
  function openProjects(pageId: string) {
    setProjectsRequest((previous) => ({ pageId, count: (previous?.count ?? 0) + 1 }));
  }
  usePageListKeys({
    section,
    managed: !!port,
    selecting: chosen.length > 0,
    select: toggleSelected,
    clearSelection: () => setSelectedIds(new Set()),
    projects: openProjects,
    archive: (pageId) => {
      const targets = (
        pageId === undefined ? chosen : pages.filter((page) => page.id === pageId)
      ).filter((page) => !page.archived);
      if (targets.length) setOperation({ kind: 'page.archive', pages: targets });
    },
  });
  const writing: ProjectWriting = {
    async save(changes) {
      const outcome = await applyProjectChanges(port!, changes);
      if (outcome.updated) await router.invalidate();
      return outcome;
    },
    async manage(change) {
      try {
        await port!.manageProject(change);
      } catch (failure) {
        return { failure };
      }
      await router.invalidate();
      return {};
    },
    failureText: projectFailureText,
  };
  async function toggleOnPage(page: PageSummary, name: string) {
    const change = withProject(page, name, !page.projects?.includes(name));
    if (change === 'capacity')
      return setStatus({ text: `${pageTitle(page)}: ${t.pageFull}`, failed: true });
    const outcome = await writing.save([change]);
    setStatus(
      outcome.failure === undefined
        ? { text: t.saved, failed: false }
        : { text: writing.failureText(outcome.failure), failed: true },
    );
  }
  const documents = useContext(DocumentTabsContext);
  function openInNewTab(pageId: string) {
    if (documents) return documents.openInTab(pageId);
    const location = router.buildLocation({ to: '/pages/$pageId', params: { pageId } });
    window.open(router.history.createHref(location.publicHref), '_blank', 'noopener');
  }
  const [pinning, setPinning] = useState<string>();
  async function togglePin(page: PageSummary) {
    if (pinning) return;
    setPinning(page.id);
    try {
      await port!.setPinned(page.id, !page.pinned);
      setStatus({
        text: page.pinned ? t.unpinned(pageTitle(page)) : t.pinned(pageTitle(page)),
        failed: false,
      });
    } catch (failure) {
      setStatus({ text: pinFailureText(failure), failed: true });
    }
    setPinning(undefined);
    await router.invalidate();
  }
  const sortLabel = t.sortOptions[sort];
  const filtered =
    filter.projects.length > 0 ||
    filter.authors.length > 0 ||
    filter.text !== '' ||
    filter.needsYou ||
    !!filter.state ||
    !!search.includeArchived;
  const controls = (
    <>
      <div className="page-list-controls-boundary" ref={controlsBoundary} aria-hidden="true" />
      <PageListControls
        className={compact ? 'page-list-controls tmt-ui-shell-sticky-tools' : 'page-list-controls'}
        stuck={compact}
        search={
          <div className="page-list-search">
            <div className="page-list-search-box" onBlur={commitSearchOnToolbarExit}>
              <SharedPageListSearch
                placeholder="Search pages, or type project:"
                edit={edit}
                onChange={setEdit}
                resetKey={resetKey}
                projects={counts}
                authors={authors}
                stages={HOME_STAGES.map((name) => ({
                  name,
                  count: name === 'all' ? activeInScope.length : stages[name],
                }))}
                onStage={(stage) => chooseView(stage as HomeStage)}
                onApply={apply}
                onClear={() => {
                  if (!filtered && edit.value === '' && edit.tokens.length === 0) {
                    (document.activeElement as HTMLElement | null)?.blur();
                    return;
                  }
                  clearFilters();
                }}
              />
            </div>
          </div>
        }
        filter={
          <span className="page-list-filter-menu" onBlur={commitSearchOnToolbarExit}>
            <ListFilter aria-hidden="true" />
            <BrowserMenu
              label={text.shortcuts.filter}
              triggerText={phone ? undefined : text.shortcuts.filter}
              icon={<ListFilter />}
              popupLayout="grouped"
              onOpenChange={commitSearchOnMenuOpen}
              items={[
                ...(['todo', 'in-progress', 'done'] as const).map((state, index) => ({
                  key: `state:${state}`,
                  heading: index === 0 ? text.shortcuts.pageState : undefined,
                  label: text.workBand.taskState[state],
                  role: 'menuitemcheckbox' as const,
                  checked: (Array.isArray(search.state) ? search.state : [search.state]).includes(
                    state,
                  ),
                })),
                ...projectNames.map((project, index) => ({
                  key: `project:${project}`,
                  label: project,
                  heading: index === 0 ? text.shortcuts.projectGroup : undefined,
                  role: 'menuitemcheckbox' as const,
                  checked: filter.projects.includes(project),
                  separated: index === 0,
                })),
                ...(port
                  ? [
                      {
                        key: 'manage-projects',
                        label: `${t.manageProjects}…`,
                        heading: projectNames.length ? undefined : text.shortcuts.projectGroup,
                        separated: projectNames.length === 0,
                      },
                    ]
                  : []),
                {
                  key: 'needs',
                  label: text.shortcuts.needsMe,
                  heading: text.shortcuts.also,
                  role: 'menuitemcheckbox' as const,
                  checked: !!search.needs,
                  separated: true,
                },
                {
                  key: 'archived',
                  label: text.shortcuts.includeArchived,
                  role: 'menuitemcheckbox' as const,
                  checked: !!search.includeArchived,
                },
              ]}
              onSelect={(key) => {
                if (key === 'manage-projects') setDialog({ kind: 'manage' });
                else if (key === 'needs') toggleFromMenu('needs');
                else if (key === 'archived') toggleFromMenu('include-archived');
                else if (key.startsWith('project:')) toggleFromMenu('project', key.slice(8));
                else if (key.startsWith('state:')) toggleFromMenu('state', key.slice(6));
              }}
            />
          </span>
        }
        sort={
          <span className="page-list-sort" onBlur={commitSearchOnToolbarExit}>
            <ArrowDownUp aria-hidden="true" />
            <BrowserMenu
              label={`${t.sort}: ${sortLabel}`}
              triggerText={phone ? undefined : t.sort}
              icon={<ArrowDownUp />}
              onOpenChange={commitSearchOnMenuOpen}
              items={(['updated', 'title'] as const).map((key) => ({
                key,
                label: t.sortOptions[key],
                role: 'menuitemradio' as const,
                checked: sort === key,
              }))}
              onSelect={(key) => setSearch({ sort: key === 'title' ? 'title' : undefined })}
            />
          </span>
        }
        trailing={
          <span className="page-list-compact-create" inert={!compact}>
            <Button
              type="button"
              collapseLabel={t.newPage}
              onClick={(event) => {
                if (event.nativeEvent.isTrusted) openNewPage(scope);
              }}
            >
              <Plus aria-hidden="true" />
            </Button>
          </span>
        }
      />
    </>
  );
  const shortcutAction = port && (
    <Button
      type="button"
      variant="outline"
      collapseLabel={currentShortcut ? text.shortcuts.edit : text.shortcuts.saveAs}
      disabled={!shortcuts.store}
      onClick={(event) => {
        if (!event.nativeEvent.isTrusted) return;
        shortcutFromMenu.current = false;
        setShortcutTarget(undefined);
        setShortcutDialog(currentShortcut ? 'edit' : 'save');
      }}
    >
      {currentShortcut ? <Pencil aria-hidden="true" /> : <Bookmark aria-hidden="true" />}
    </Button>
  );
  const content = (
    <>
      {controls}
      {port && !currentShortcut && (
        <UiTheme theme={theme}>
          <div className="page-list-actions">{shortcutAction}</div>
        </UiTheme>
      )}

      {showNeeds && !port ? (
        <button
          type="button"
          className="project-filter-button needs-filter-button"
          data-needs-filter
          aria-pressed={filter.needsYou}
          aria-label={t.needsYouFilter(waiting)}
          onClick={(event) => {
            if (event.isTrusted) setSearch({ needs: filter.needsYou ? undefined : true });
          }}
        >
          <span className="needs-filter-mark" aria-hidden="true">
            ◆
          </span>
          {t.needsYou} {waiting}
        </button>
      ) : null}
      <p
        className="page-list-status"
        role={status?.failed ? 'alert' : 'status'}
        data-tone={status?.failed ? 'error' : undefined}
      >
        {status?.text}
      </p>
      {pages.length ? (
        <div className="page-list-scroll">
          <UiTheme theme={theme}>
            <PageListTable
              className="page-list-table"
              // Only the rows near the viewport are drawn; the rest keep their height (gui-smooth).
              // A row is one line; a phone card is two (measured: 43px and 68 to 75px).
              windowed={{ estimate: 43, phoneEstimate: 74, overscan: 3, heights: rowHeights }}
              rows={pages.map((page) => {
                const name = pageTitle(page);
                const stage = pageStage(page);
                const waiting = needsYou(page);
                const status = page.summary?.status;
                const updated = pageUpdate(page.lastUpdateAtMs, now);
                const progress = listProgress(page);
                return {
                  id: page.id,
                  name,
                  get title() {
                    return (
                      <span className="tmt-ui-list-title tmt-data-table-text">
                        {page.summary?.icon && (
                          <span className="page-list-icon" aria-hidden="true">
                            {page.summary.icon}
                          </span>
                        )}
                        {page.workNumber && (
                          <span className="colab-work-number">{page.workNumber} </span>
                        )}
                        <HomeTitleLink page={page} hints={titleHints} />
                      </span>
                    );
                  },
                  projects: page.projects ?? [],
                  activeProjects: filter.projects,
                  onProjectFilter: !port
                    ? (project: string) => replaceDraft(toggleProject(edit, project))
                    : undefined,
                  // Only a drawn cell needs a choice for each project in the space.
                  get projectPicker() {
                    if (!port) return undefined;
                    const projectNamesForPage = new Set(page.projects ?? []);
                    return (
                      <PageListProjectPicker
                        label={`${t.projectsFor(name)}${page.projects?.length ? `: ${page.projects.join(', ')}` : ''}`}
                        selectedOrder={page.projects}
                        projects={projectNames.map((project) => ({
                          name: project,
                          checked: projectNamesForPage.has(project),
                          disabledReason:
                            projectNamesForPage.size >= PAGE_LIMIT &&
                            !projectNamesForPage.has(project)
                              ? t.pageFull
                              : undefined,
                        }))}
                        open={projectsRequest?.pageId === page.id}
                        onOpenChange={(open) =>
                          open ? openProjects(page.id) : setProjectsRequest(undefined)
                        }
                        onProject={(project, checked) => {
                          if (projectNamesForPage.has(project) !== checked)
                            void toggleOnPage(page, project);
                        }}
                        newDisabledReason={
                          projectNamesForPage.size >= PAGE_LIMIT ? t.pageFull : undefined
                        }
                        onNewProject={() => {
                          setProjectsRequest(undefined);
                          setDialog({ kind: 'new', initial: [page.id] });
                        }}
                      />
                    );
                  },
                  stage:
                    status && !page.archived
                      ? {
                          // The status the page itself shows; Blocked keeps the page's own tone.
                          id: status === 'blocked' ? 'blocked' : statusTab(status),
                          label: `${status === 'unchecked' ? t.notCheckedYet : text.workBand.computedState[status]}${status === 'needs-you' && page.summary && page.summary.needsYou > 0 ? ` · ${page.summary.needsYou}` : ''}`,
                        }
                      : waiting
                        ? {
                            id: 'needs',
                            label: `${t.waitingForYou}${page.summary && page.summary.needsYou > 0 ? ` · ${page.summary.needsYou}` : ''}`,
                          }
                        : page.archived
                          ? { id: 'archived', label: text.archived }
                          : stage
                            ? { id: stage, label: t.stageNames[stage] }
                            : undefined,
                  // Sub-pages done, else to-dos done (#6997), as one bar in its column (#7113).
                  get progress() {
                    return (
                      progress && (
                        <span className="page-list-todos">
                          <BrowserProgressBar
                            size="s"
                            share={progress.done / progress.total}
                            label={(progress.kind === 'subpages' ? t.subpagesDone : t.todosDone)(
                              progress.done,
                              progress.total,
                            )}
                          />
                          <span aria-hidden="true">
                            {progress.done}/{progress.total} {t.progressCount[progress.kind]}
                          </span>
                        </span>
                      )
                    );
                  },
                  waiting: page.summary?.needsYou,
                  get details() {
                    return <WorkFieldDetails fields={page.summary?.fields} />;
                  },
                  updated: updated.label,
                  updatedDateTime: updated.dateTime,
                  updatedTitle: updated.absolute,
                  author: page.summary?.author ?? '',
                  access: !port
                    ? 'Read-only'
                    : page.sharing === 'private'
                      ? text.private
                      : text.shared,
                  private: page.sharing === 'private',
                  readOnly: !port,
                  pinned: page.pinned && !page.archived,
                };
              })}
              selected={selectedIds}
              onSelectedChange={setSelectedIds}
              selectionKeys={port ? [...pageById.keys()] : []}
              sort={{ column: sort, direction: sortDirection }}
              onSortChange={(next) => {
                setSortDirection(next.direction);
                setSearch({ sort: next.column === 'title' ? 'title' : undefined });
              }}
              onOpen={(row) =>
                void router.navigate({
                  to: '/pages/$pageId',
                  params: { pageId: row.id },
                })
              }
              actions={(row) => {
                const page = pageById.get(row.id)!;
                return [
                  {
                    id: 'open',
                    label: t.openInNewTab(row.name),
                    icon: actionIcons.open,
                    onSelect: () => openInNewTab(row.id),
                  },
                  ...(!page.archived
                    ? [
                        {
                          id: 'pin',
                          pressed: !!page.pinned,
                          label: page.pinned ? t.unpinPage(row.name) : t.pinPage(row.name),
                          icon: actionIcons.pin,
                          onSelect: () => void togglePin(page),
                        },
                      ]
                    : []),
                  {
                    id: 'archive',
                    hasPopup: 'dialog' as const,
                    label: page.archived ? t.restorePage(row.name) : t.archivePage(row.name),
                    icon: page.archived ? actionIcons.restore : actionIcons.archive,
                    onSelect: () =>
                      setOperation({
                        kind: page.archived ? 'page.unarchive' : 'page.archive',
                        pages: [page],
                      }),
                  },
                ];
              }}
              menu={(row) => {
                const page = pageById.get(row.id)!;
                return (
                  <PageListRowMenu
                    archived={!!page.archived}
                    readOnly={!port}
                    pinned={page.pinned}
                    onOpenInNewTab={() => openInNewTab(page.id)}
                    onPin={port && !page.archived ? () => void togglePin(page) : undefined}
                    onRename={
                      port && !page.archived
                        ? () => {
                            renameOnOpen.page = page.id;
                            void router.navigate({
                              to: '/pages/$pageId',
                              params: { pageId: page.id },
                            });
                          }
                        : undefined
                    }
                    onManage={() => {
                      const row = [
                        ...(section.current?.querySelectorAll<HTMLElement>('[data-page-id]') ?? []),
                      ].find((element) => element.dataset.pageId === page.id);
                      managedReturn.current =
                        row?.querySelector<HTMLElement>('.tmt-data-table-menu') ?? null;
                      setManagedPage({ id: page.id, title: page.title });
                    }}
                    onProjects={() => openProjects(page.id)}
                    onArchive={() =>
                      openRowOperation(page.archived ? 'page.unarchive' : 'page.archive', page)
                    }
                    onDelete={() => openRowOperation('page.delete', page)}
                    onCopyId={async () => {
                      try {
                        await navigator.clipboard.writeText(page.id);
                        setStatus({ text: 'Page ID copied.', failed: false });
                      } catch {
                        setStatus({ text: 'Could not copy page ID.', failed: true });
                      }
                    }}
                    footer={<RetentionHint page={page} />}
                  />
                );
              }}
              bulkActions={() => (
                <PageListBulkActions
                  projects={projectNames.map((name) => ({
                    name,
                    checked: chosen.every((page) => page.projects?.includes(name))
                      ? true
                      : chosen.some((page) => page.projects?.includes(name))
                        ? 'indeterminate'
                        : false,
                  }))}
                  canArchive={chosen.some((page) => !page.archived)}
                  canRestore={chosen.some((page) => page.archived)}
                  onProject={(name, checked) => void changeProject(name, checked)}
                  onNewProject={() =>
                    setDialog({ kind: 'new', initial: chosen.map((page) => page.id) })
                  }
                  onArchive={() =>
                    setOperation({
                      kind: 'page.archive',
                      pages: chosen.filter((page) => !page.archived),
                    })
                  }
                  onRestore={() =>
                    setOperation({
                      kind: 'page.unarchive',
                      pages: chosen.filter((page) => page.archived),
                    })
                  }
                  onDelete={() => setOperation({ kind: 'page.delete', pages: chosen })}
                />
              )}
            />
          </UiTheme>
        </div>
      ) : (
        <UiTheme theme={theme}>
          <Empty className="page-list-empty">
            {filter.stage && scoped.length === 0 && space.pages.length ? (
              <StageEmpty
                stage={filter.stage}
                scope={scope}
                reading={reading && unreported > 0}
                choose={chooseView}
              />
            ) : scope !== undefined && scoped.length === 0 ? (
              <p>{archived ? t.noArchivedInProject(scope) : t.noPagesInProject(scope)}</p>
            ) : filtered && scoped.length ? (
              <>
                <EmptyHeader>
                  <EmptyTitle>No pages match</EmptyTitle>
                  <EmptyDescription>
                    Nothing in this view matches the search and filters.
                  </EmptyDescription>
                </EmptyHeader>
                <EmptyContent>
                  <Button
                    type="button"
                    variant="outline"
                    onClick={(event) => {
                      if (event.nativeEvent.isTrusted) clearFilters();
                    }}
                  >
                    {t.clearFilters}
                  </Button>
                </EmptyContent>
              </>
            ) : archived ? (
              <p>{t.noArchived}</p>
            ) : space.pages.length ? (
              <p>{t.noActive}</p>
            ) : (
              <>
                <EmptyHeader>
                  <EmptyTitle>No pages yet</EmptyTitle>
                  <EmptyDescription>Pages are created on your machine.</EmptyDescription>
                </EmptyHeader>
                <EmptyContent>
                  {port && <CopyCommand command={t.newPageCommand} enabled />}
                  {/* The card has room for the label at every width, unlike the header. */}
                  <Button
                    type="button"
                    onClick={(event) => {
                      if (event.nativeEvent.isTrusted) openNewPage(scope);
                    }}
                  >
                    <Plus aria-hidden="true" />
                    {t.newPage}
                  </Button>
                </EmptyContent>
              </>
            )}
          </Empty>
        </UiTheme>
      )}
      {archived && port?.topicArchive && (topics.list || topics.failed) && (
        <UiTheme theme={theme}>
          <ArchivedTopicsList
            unread={topics.list?.unread ?? 0}
            failed={topics.failed}
            topics={(topicsInScope ?? []).filter((topic) =>
              `${topic.title} ${topic.code}`
                .toLowerCase()
                .includes(filter.text.trim().toLowerCase()),
            )}
            bringBack={(topic) => port.topicArchive!.unarchive(topic.pageId, topic.topicId)}
            reload={() => {
              void topics.read();
              void router.invalidate();
            }}
          />
        </UiTheme>
      )}
    </>
  );
  return (
    <>
      {port && !archived && (
        <HomePinnedPages pages={homePages} projects={filter.projects} hints={titleHints} />
      )}
      {currentShortcut && (
        <div className="page-list-shortcut-chip">
          <BrowserChip
            label={currentShortcut.name}
            removeLabel={text.shortcuts.removeShortcut(currentShortcut.name)}
            onRemove={() => setSearch({ shortcut: undefined })}
          />
          {port && <UiTheme theme={theme}>{shortcutAction}</UiTheme>}
        </div>
      )}
      {shortcutDialog && shortcuts.store && (
        <ShortcutDialog
          key={`${spaceId}:${shortcutDialog}`}
          mode={shortcutDialog}
          initial={
            shortcutDialog === 'edit'
              ? shortcutTarget
                ? shortcuts.items.find((item) => item.id === shortcutTarget)
                : currentShortcut
              : shortcutDialog === 'manage'
                ? shortcuts.items[0]
                : undefined
          }
          search={
            shortcutDialog === 'manage'
              ? {}
              : shortcutDialog === 'edit' && shortcutTarget
                ? (shortcuts.items.find((item) => item.id === shortcutTarget)?.search ?? {})
                : search
          }
          store={shortcuts.store}
          items={shortcuts.items}
          pages={homePages}
          projects={projectNames}
          error={shortcuts.error}
          onClose={() => {
            setShortcutDialog(undefined);
            if (shortcutFromMenu.current) {
              requestAnimationFrame(() => {
                // Manage where the menu still shows it, else the bar's pill that opens the menu
                // (#7026).
                const opener = [
                  ...document.querySelectorAll<HTMLElement>(
                    '.tmt-ui-rail-group-text-action, .tmt-ui-shell-open',
                  ),
                ].find((node) => node.getClientRects().length > 0);
                opener?.focus({ preventScroll: true });
              });
            }
          }}
          focusFallback={() =>
            [...document.querySelectorAll<HTMLElement>('.tmt-ui-shell-open')].find(
              (node) => node.getClientRects().length > 0,
            ) ?? null
          }
          onDeleted={(id) => {
            if (search.shortcut === id) void navigate({ search: {}, replace: true });
          }}
          onSaved={savedShortcut}
        />
      )}
      {port ? (
        <div className="page-stage-tabs">
          <UiTheme theme={theme}>
            <PageListTabs
              label={t.views}
              views={viewTabs}
              formatCount={countText}
              value={view}
              onChange={(id) => chooseView(id as HomeView)}
            >
              {content}
            </PageListTabs>
          </UiTheme>
        </div>
      ) : (
        <UiTheme theme={theme}>{content}</UiTheme>
      )}
      {port && (
        <>
          {managedPage && (
            <ManagePage
              pageId={managedPage.id}
              title={managedPage.title}
              open
              close={() => {
                const target = managedReturn.current;
                managedReturn.current = null;
                setManagedPage(undefined);
                if (target)
                  requestAnimationFrame(() => {
                    if (target.isConnected) target.focus({ preventScroll: true });
                  });
              }}
            />
          )}
          <PageOperationDialog
            operation={operation?.kind}
            titles={operation ? operation.pages.map(pageTitle) : []}
            pages={operation?.pages.map((page) => page.id)}
            management={port}
            busy={operating}
            onConfirm={() => void confirmOperation()}
            onCancel={cancelOperation}
          />
          <NewProjectDialog
            prefixes={space.projectPrefixes}
            open={dialog?.kind === 'new'}
            pages={space.pages}
            existing={projectNames}
            initial={dialog?.kind === 'new' ? dialog.initial : []}
            writing={writing}
            onClose={() => setDialog(undefined)}
          />
          <ManageProjectsDialog
            prefixes={space.projectPrefixes}
            open={dialog?.kind === 'manage'}
            pages={space.pages}
            projects={projectCounts(space.pages, space.projects)}
            onNewProject={() => setDialog({ kind: 'new', initial: [] })}
            writing={writing}
            onClose={() => setDialog(undefined)}
          />
        </>
      )}
    </>
  );
}
