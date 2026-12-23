import { pageManagement } from './management.js';
import { Link, Outlet, getRouteApi, useRouter, useRouterState } from '@tanstack/react-router';
import { countText } from '@tmt/browser-ui/static';
import { Button, UiTheme } from '@tmt/browser-ui/ui';
import { Plus, Search } from 'lucide-react';
import {
  createContext,
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from 'react';
import type { RefObject } from 'react';
import { AppHeader } from './app-header.js';
import { useDocumentStrip } from './document-tabs.js';
import { useSpaceTitle } from './home-space.js';
import { isListPath, WORK_HOME_PATH, WORK_LIST_PATH } from './list-history.js';
import { NewPageDialog } from './late-dialogs.js';
import { ColdPageList } from './home-cold.js';
import { PageListLoading } from '@tmt/browser-ui/data-table';
import type { SpaceHome } from './transport.js';
import { validateHomeSearch } from './page-list-filter.js';
import { projectCounts } from './projects.js';
import { useQuickSwitcher } from './quick-switcher-context.js';
import { text } from './strings.js';
import { getTheme, subscribeTheme } from './theme.js';
import { validateWorkSearch } from './work-home-model.js';

export const workFrameRoute = getRouteApi('/_work');
type WorkFrameControls = {
  scroller: RefObject<HTMLElement | null>;
  compact: boolean;
  setCompact: (compact: boolean) => void;
  openNewPage: (project?: string) => void;
};
const WorkFrameContext = createContext<WorkFrameControls | null>(null);

export function useWorkFrame(): WorkFrameControls {
  const frame = useContext(WorkFrameContext);
  if (!frame) throw new Error('A Work view needs its frame');
  return frame;
}

export function WorkFrame() {
  return <WorkSurface space={workFrameRoute.useLoaderData()} />;
}

/** Keep the same scroll-under header and navigation while the catalog is in flight. */
export function WorkSurface({ space }: { space?: SpaceHome }) {
  const { transport } = workFrameRoute.useRouteContext();
  const router = useRouter();
  const location = useRouterState({ select: (state) => state.resolvedLocation ?? state.location });
  const list = isListPath(location.pathname);
  const workSearch = validateWorkSearch(location.search);
  const view = list ? 'list' : (workSearch.view ?? (workSearch.order ? 'pages' : undefined));
  const pageCount = space?.pages.filter((page) => !page.archived).length;
  const projects = space ? projectCounts(space.pages, space.projects).map(({ name }) => name) : [];
  const listProjects = list
    ? validateHomeSearch(location.search).project?.filter((name) => projects.includes(name))
    : undefined;
  const theme = useSyncExternalStore(subscribeTheme, getTheme);
  const switcher = useQuickSwitcher();
  const scroller = useRef<HTMLElement>(null);
  const [compact, setCompact] = useState(false);
  const strip = useDocumentStrip() !== undefined;
  const [creating, setCreating] = useState<{ project?: string }>();
  const openNewPage = (project?: string) => setCreating({ project });
  // The capsule menu's New team page arrives with `create` (#7522): New page opens once, and the
  // address drops it so Back and a reload do not open it again.
  useEffect(() => {
    if (!space || !workSearch.create) return;
    setCreating({});
    void router.navigate({
      to: location.pathname,
      search: (previous: Record<string, unknown>) => ({ ...previous, create: undefined }),
      replace: true,
    });
  }, [space, workSearch.create, location.pathname, router]);
  useEffect(() => {
    const frame = scroller.current;
    if (!frame) return;
    const document = frame.ownerDocument;
    const scrollKeys = new Set(['PageDown', 'PageUp', ' ', 'ArrowDown', 'ArrowUp', 'Home', 'End']);
    const onKeyDown = (event: KeyboardEvent) => {
      if (
        event.target === document.body &&
        event.isTrusted &&
        !event.defaultPrevented &&
        !event.ctrlKey &&
        !event.metaKey &&
        !event.altKey &&
        scrollKeys.has(event.key) &&
        frame.scrollHeight > frame.clientHeight &&
        !frame.closest('[inert]')
      ) {
        // Give the first scroll key a native target without taking focus during navigation.
        frame.focus({ preventScroll: true });
      }
    };
    document.addEventListener('keydown', onKeyDown);
    return () => document.removeEventListener('keydown', onKeyDown);
  }, []);
  useLayoutEffect(() => {
    setCompact(false);
  }, [view]);
  useSpaceTitle(list && space ? space.title : text.workHome.title, text.product);

  return (
    <section
      ref={scroller}
      className={list ? 'work-frame home tmt-ui-page' : 'work-frame work-home tmt-ui-page'}
      data-page-list={list ? '' : undefined}
      data-work-home={list ? undefined : ''}
      data-compact={list && compact ? '' : undefined}
      data-document-strip={strip ? '' : undefined}
      tabIndex={-1}
      data-scroll-restoration-id="work-frame"
      data-shell-scroll-under
      data-shell-content-column="padded"
    >
      <AppHeader workView={list ? 'list' : 'home'} remote={{ deviceName: transport.backendName }} />
      <header className="colab-catalog-head" data-shell-head-row>
        <h1 className="colab-catalog-title work-home-title">{text.workHome.title}</h1>
        <UiTheme theme={theme}>
          <div className="work-landing-actions">
            <Button
              type="button"
              variant="outline"
              className="work-landing-search"
              disabled={!space}
              collapseLabel={text.quickSwitcher.title}
              aria-haspopup="dialog"
              aria-expanded={switcher?.open ?? false}
              onClick={(event) => {
                if (!event.nativeEvent.isTrusted || !switcher) return;
                switcher.control.current = event.currentTarget;
                switcher.activate();
              }}
            >
              <Search aria-hidden="true" />
            </Button>
            {!space || (pageManagement(transport) && pageCount) ? (
              <span className="page-list-create" inert={list && compact}>
                <Button
                  type="button"
                  collapseLabel={text.workHome.newPage}
                  disabled={!space}
                  onClick={(event) => {
                    if (event.nativeEvent.isTrusted)
                      openNewPage(listProjects?.length === 1 ? listProjects[0] : undefined);
                  }}
                >
                  <Plus aria-hidden="true" />
                </Button>
              </span>
            ) : null}
          </div>
        </UiTheme>
      </header>
      <nav className="work-frame-tabs" aria-label={text.workHome.views} inert={!space}>
        <Link
          to={WORK_HOME_PATH}
          activeOptions={{ exact: true, includeSearch: true, explicitUndefined: true }}
          search={{ view: undefined, order: undefined }}
          data-selected={view === undefined ? '' : undefined}
          aria-current={view === undefined ? 'page' : false}
        >
          {text.workHome.overviewTab}
        </Link>
        <Link
          to={WORK_LIST_PATH}
          data-selected={view === 'list' || view === 'pages' ? '' : undefined}
          aria-current={view === 'list' || view === 'pages' ? 'page' : false}
        >
          {text.pageList.allPages}{' '}
          <span>{pageCount === undefined ? '…' : countText(pageCount)}</span>
        </Link>
        <Link
          to={WORK_HOME_PATH}
          activeOptions={{ exact: true, includeSearch: true }}
          search={{ view: 'team' }}
          data-selected={view === 'team' ? '' : undefined}
          aria-current={view === 'team' ? 'page' : false}
        >
          {text.teamWork.view}
        </Link>
        <Link
          to={WORK_HOME_PATH}
          activeOptions={{ exact: true, includeSearch: true }}
          search={{ view: 'todos' }}
          data-selected={view === 'todos' ? '' : undefined}
          aria-current={view === 'todos' ? 'page' : false}
        >
          {text.workHome.todosTab}
        </Link>
      </nav>
      {!space ? (
        <div className="page-stage-tabs">
          <ColdPageList theme={theme} inFrame>
            <PageListLoading />
          </ColdPageList>
        </div>
      ) : (
        <>
          <WorkFrameContext value={{ scroller, compact, setCompact, openNewPage }}>
            <Outlet />
          </WorkFrameContext>
          <NewPageDialog
            transport={transport}
            open={creating !== undefined}
            onClose={() => setCreating(undefined)}
            management={pageManagement(transport)}
            project={creating?.project}
            projects={projects}
            onCreated={(pageId) =>
              void router.navigate({ to: '/pages/$pageId', params: { pageId } })
            }
            onBrowse={() => {
              setCreating(undefined);
              void router.navigate({ to: '/templates' });
            }}
            focusFallback={() =>
              scroller.current?.querySelector<HTMLElement>(
                list && compact ? '.page-list-compact-create button' : '.page-list-create button',
              ) ?? null
            }
          />
        </>
      )}
    </section>
  );
}
