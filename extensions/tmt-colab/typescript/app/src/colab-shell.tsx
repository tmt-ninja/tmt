import {
  createContext,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from 'react';
import { useRouter, useRouterState } from '@tanstack/react-router';
import { BrowserShell, HostedShell } from '@tmt/browser-ui/react';
import type { ShellSlot } from '@tmt/browser-ui/shell-host';
import {
  loadShellAnswer,
  rememberedShellAnswer,
  shellAddress,
  shellCount,
  shellRail,
  type ShellAnswer,
  type ShellMenu,
  type ShellMenuItem,
  type ShellView,
} from '@tmt/browser-ui/shell';
import { ShortcutMenuRequestSlot, type ShortcutMenuRequest } from './shortcut-menu-request.js';
import { shortcutCounts, type Shortcut } from './shortcuts.js';
import { useQuickSwitcher } from './quick-switcher-context.js';
import { useShellRemoteStatus } from './remote-header.js';
import { SharedTopBar } from './shared-top-bar.js';
import { onRememberedPages, rememberedPages } from './quick-switcher-source.js';
import { text } from './strings.js';
import { WORK_HOME_PATH, WORK_LIST_PATH, isListPath } from './list-history.js';
import type { PageSummary, PageTransport } from './transport.js';
import { useShortcuts } from './use-shortcuts.js';
import { onTemplateCount, templateCount } from './templates.js';
import { ShellNotices } from './shell-notices.js';
import { TEAMS_ROW, teamMenu, teamMenuPath } from './team-menu.js';
import { inShell } from './entry.js';
import {
  DocumentStrip,
  DocumentTabsContext,
  PendingVisitContext,
  useDocumentTabs,
} from './document-tabs.js';
import { teamTree } from './team-work-model.js';

/** The TMT app's slot when Colab runs as its `/colab/` route; the app owns the rail then. */
export const ShellHostSlot = createContext<ShellSlot | null>(null);
const NO_PAGES: readonly PageSummary[] = [];
/** The Teams rows open in this browser (#7522): row ids, Teams open until first closed. */
const TEAMS_OPEN_KEY = 'tmt:colab:teams-open';
function readTeamsOpen(): ReadonlySet<string> {
  try {
    const stored = JSON.parse(localStorage.getItem(TEAMS_OPEN_KEY) ?? 'null') as unknown;
    if (Array.isArray(stored))
      return new Set(
        stored
          .filter((id): id is string => typeof id === 'string' && id.length <= 64)
          .slice(0, 256),
      );
  } catch {
    // An unreadable value is the default.
  }
  return new Set([TEAMS_ROW]);
}
/** The Shortcuts group's rows: each saved shortcut, opening the list with its filters. */
export function shortcutRows(
  items: readonly Shortcut[],
  current: string | undefined,
  link: (item: Shortcut) => string,
  pages: readonly PageSummary[] | undefined,
): ShellMenuItem[] {
  return items.map((item) => {
    const counts = shortcutCounts(pages, item.search);
    return {
      id: `shortcut:${item.id}`,
      icon: 'bookmark',
      label: item.name,
      href: link(item),
      current: item.id === current,
      total: counts.total,
      count: counts.attention ? shellCount(counts.attention) : undefined,
    };
  });
}

/** The Work menu contributes shortcuts, templates, dashboards and settings to the shared shell. */
export function ColabShell({
  transport,
  space,
  ended = false,
  children,
}: {
  transport: PageTransport;
  space: string | undefined;
  /** This browser may not open the space any more: nothing of it stays in the menu or the bar. */
  ended?: boolean;
  children: ReactNode;
}) {
  const router = useRouter();
  const hostSlot = useContext(ShellHostSlot);
  const location = useRouterState({ select: (state) => state.location });
  // The rail this browser read last paints first, so it matches every other TMT page.
  const [answer, setAnswer] = useState<ShellAnswer | undefined>(rememberedShellAnswer);
  const shortcuts = useShortcuts(space);
  const manageable = transport.management !== undefined && shortcuts.store !== undefined;
  // The rail's Shortcuts commands open the list's own dialogs, opening the list first if needed.
  const [request, setRequest] = useState<ShortcutMenuRequest>();
  const shortcutRequest = useMemo(
    () => ({
      request,
      done: (id: number) => setRequest((held) => (held?.id === id ? undefined : held)),
    }),
    [request],
  );
  const openShortcuts = (kind: ShortcutMenuRequest['kind'], shortcut?: string) => {
    setRequest({ kind, id: Date.now(), shortcut });
    if (!isListPath(router.state.location.pathname)) void router.navigate({ to: WORK_LIST_PATH });
  };
  // The menu reads nothing itself: it shows the list the routes already read (the space home, a
  // link-opened page's chip read, the quick switcher), so it never adds a list request.
  const listed = useSyncExternalStore(onRememberedPages, () => rememberedPages(transport, space));
  const tree = useMemo(() => teamTree(listed ?? NO_PAGES), [listed]);
  // The Teams rows open in this browser (#7522); arriving on a page opens the rows above it.
  const [teamsOpen, setTeamsOpen] = useState(readTeamsOpen);
  const keepTeamsOpen = (next: ReadonlySet<string>) => {
    setTeamsOpen(next);
    try {
      localStorage.setItem(TEAMS_OPEN_KEY, JSON.stringify([...next]));
    } catch {
      // Without storage the rows stay open for this tab only.
    }
  };
  const currentPage = location.pathname.startsWith('/pages/')
    ? location.pathname.slice('/pages/'.length).split('/')[0]
    : undefined;
  // The app and the local preview keep the tabs in the address; a bare mount's address has no room.
  const documents = useDocumentTabs(
    !inShell() && space
      ? undefined
      : (currentPage ??
          (location.pathname === WORK_HOME_PATH ||
          isListPath(location.pathname) ||
          /^\/(?:short|topics)\//.test(location.pathname)
            ? null
            : undefined)),
    location.pathname,
    location.search,
    listed,
  );
  const openPage = (pageId: string) =>
    documents
      ? documents.open(pageId)
      : void router.navigate({ to: '/pages/$pageId', params: { pageId } });
  useEffect(() => {
    if (!currentPage) return;
    const above = teamMenuPath(tree, currentPage);
    if (above.every((id) => teamsOpen.has(id))) return;
    keepTeamsOpen(new Set([...teamsOpen, ...above]));
    // Only an arrival opens rows; a row the reader then closes stays closed.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [currentPage, tree]);
  const templates = useSyncExternalStore(onTemplateCount, templateCount);
  useEffect(() => {
    if (hostSlot) return;
    void shellAddress().then(async (address) => {
      const read = address === undefined ? undefined : await loadShellAnswer(address);
      if (read) setAnswer(read);
    });
  }, [hostSlot]);

  const listSearch = isListPath(location.pathname)
    ? (location.search as { shortcut?: string })
    : undefined;
  // A page selects the shortcut its list was showing; a link-opened page selects All pages.
  const lastShortcut = useRef<string | undefined>(undefined);
  if (listSearch) lastShortcut.current = listSearch.shortcut;
  const shortcutId = location.pathname.startsWith('/pages/')
    ? lastShortcut.current
    : listSearch?.shortcut;
  const href = (to: string, search?: Record<string, unknown>) =>
    router.history.createHref(router.buildLocation({ to, search }).publicHref);
  const view = useMemo(() => {
    const shown = (listed ?? NO_PAGES).filter((page) => !page.archived);
    const settings = location.pathname === '/settings';
    const templatesRoute = location.pathname === '/templates';
    const workRoute = location.pathname === WORK_HOME_PATH;
    // A dashboard selects its own row, ahead of the shortcut its list showed.
    const shells = shown
      .filter((page) => page.pageType === 'shell')
      .map((page) => ({
        id: `shell:${page.id}`,
        label: page.title,
        href: router.history.createHref(
          router.buildLocation({ to: '/pages/$pageId', params: { pageId: page.id } }).publicHref,
        ),
        current: location.pathname === `/pages/${page.id}`,
      }));
    const dashboard = shells.some((row) => row.current);
    const rows = shortcutRows(
      shortcuts.items,
      settings || dashboard || templatesRoute || workRoute ? undefined : shortcutId,
      (item) => href(WORK_LIST_PATH, { ...item.search, shortcut: item.id }),
      listed,
    );
    const menu: ShellMenu = {
      title: text.product,
      groups: [
        {
          label: text.shortcuts.group,
          // Another machine's browser arranges nothing here (#8762).
          ...(transport.elsewhere
            ? {}
            : {
                action: {
                  label: text.shortcuts.manageAction,
                  onActivate: () => openShortcuts('manage'),
                  ...(manageable
                    ? {}
                    : {
                        disabledReason: transport.management
                          ? text.shortcuts.manageNeedsSpace
                          : text.shortcuts.manageReadOnly,
                      }),
                },
              }),
          items: rows,
          ...(shortcuts.error
            ? {
                alert: {
                  message: shortcuts.error,
                  retry: { label: 'Retry', onActivate: shortcuts.retry },
                },
              }
            : {}),
        },
        {
          items: transport.management
            ? [
                {
                  id: 'templates',
                  icon: 'file-text',
                  label: text.templates.title,
                  href: href('/templates'),
                  total: templates,
                  current: templatesRoute,
                },
              ]
            : [],
        },
        ...(shells.length
          ? [
              {
                label: text.colabSettings.shells,
                fallbackIcon: 'layout-dashboard' as const,
                items: shells,
              },
            ]
          : []),
        ...(transport.management
          ? [
              {
                items: [
                  teamMenu({
                    tree,
                    currentPage,
                    openInTab: documents?.openInTab,
                    teamView: workRoute && (location.search as { view?: string }).view === 'team',
                    open: teamsOpen,
                    pageHref: (pageId) =>
                      router.history.createHref(
                        router.buildLocation({ to: '/pages/$pageId', params: { pageId } })
                          .publicHref,
                      ),
                    teamHref: href(WORK_HOME_PATH, { view: 'team' }),
                    toggle: (id) => {
                      const next = new Set(teamsOpen);
                      if (!next.delete(id)) next.add(id);
                      keepTeamsOpen(next);
                    },
                    newTeamPage: () =>
                      void router.navigate({
                        to: WORK_HOME_PATH,
                        search: { view: 'team', create: true },
                      }),
                  }),
                ],
              },
            ]
          : []),
      ],
      ...(transport.elsewhere
        ? {}
        : {
            settings: {
              id: 'colab-settings',
              label: text.colabSettings.title,
              icon: 'settings',
              href: href('/settings'),
              current: settings,
            },
          }),
    };
    const origin = window.location.origin;
    // Until the door answers (or with no door, as in the preview), Colab still names itself.
    const self = {
      extension: 'colab',
      rail: { label: text.product, icon: 'file-text', path: href('/'), order: 100 },
      menu: [],
      settings: [],
    };
    return {
      rail: shellRail(
        ended ? undefined : answer,
        { origin, href: window.location.href.split(/[?#]/)[0]! },
        self,
      ),
      menu: ended ? { title: text.product, groups: [] } : menu,
    };
    // `href` reads the router, which is stable for this shell.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    answer,
    ended,
    listed,
    shortcuts.items,
    shortcuts.error,
    shortcuts.retry,
    manageable,
    transport.management,
    location.pathname,
    location.search,
    shortcutId,
    templates,
    tree,
    teamsOpen,
    documents,
  ]);
  const select = (id: string) => {
    if (id === 'colab') {
      // The host already pushed Work before mounting Colab. A second pick while its loader
      // runs must leave Back pointing at the previous module (#7465).
      const home = { to: WORK_HOME_PATH } as const;
      if (router.history.location.href !== router.buildLocation(home).publicHref)
        void router.navigate(home);
      return true;
    }
    if (id === 'colab-settings') return (void router.navigate({ to: '/settings' }), true);
    if (id === 'templates') return (void router.navigate({ to: '/templates' }), true);
    if (id === TEAMS_ROW)
      return (void router.navigate({ to: WORK_HOME_PATH, search: { view: 'team' } }), true);
    if (id.startsWith('team:') || id.startsWith('agent:')) {
      openPage(id.slice(id.indexOf(':') + 1));
      return true;
    }
    if (id.startsWith('shell:')) {
      openPage(id.slice('shell:'.length));
      return true;
    }
    const shortcut = id.startsWith('shortcut:')
      ? shortcuts.items.find((item) => `shortcut:${item.id}` === id)
      : undefined;
    if (shortcut) {
      void router.navigate({
        to: WORK_LIST_PATH,
        search: { ...shortcut.search, shortcut: shortcut.id },
      });
      return true;
    }
    return false;
  };
  const content = (
    <ShortcutMenuRequestSlot value={shortcutRequest}>
      <DocumentTabsContext.Provider value={documents}>
        {!ended && <DocumentStrip />}
        <PendingVisitContext.Provider value={documents?.pending}>
          <ShellNotices>{children}</ShellNotices>
        </PendingVisitContext.Provider>
      </DocumentTabsContext.Provider>
    </ShortcutMenuRequestSlot>
  );
  return hostSlot ? (
    <HostedShell slot={hostSlot} menu={view.menu} select={select}>
      <SharedTopBar value={hostSlot.topBarReady()}>{content}</SharedTopBar>
    </HostedShell>
  ) : (
    <OwnShell view={view} select={select}>
      {content}
    </OwnShell>
  );
}

/** Colab's own shell is the root of its common controls: Search opens the quick switcher the
 * route's host owns, and Remote shows the live-session count this page already reads, linking to the
 * rail's Remote until a count is confirmed. */
function OwnShell({
  view,
  select,
  children,
}: {
  view: ShellView;
  select(id: string): boolean;
  children: ReactNode;
}) {
  const switcher = useQuickSwitcher();
  const owner = useRef(switcher);
  owner.current = switcher;
  const remote = useShellRemoteStatus(
    view.rail.main.find((item) => item.id === 'remote')?.href ?? '/remote/',
  );
  // The bar's Search buttons mirror the switcher's open state through the promise (#5253).
  const closed = useRef<(() => void) | undefined>(undefined);
  const open = switcher?.open === true;
  useEffect(() => {
    if (open) return;
    closed.current?.();
    closed.current = undefined;
  }, [open]);
  const commonControls = useMemo(
    () => ({
      openSearch(opener: HTMLButtonElement) {
        if (!owner.current) return;
        owner.current.control.current = opener;
        if (!owner.current.activate()) return;
        closed.current?.();
        return new Promise<void>((resolve) => {
          closed.current = resolve;
        });
      },
      remote,
    }),
    [remote],
  );
  return (
    <BrowserShell view={view} select={select} commonControls={commonControls}>
      <SharedTopBar value>{children}</SharedTopBar>
    </BrowserShell>
  );
}
