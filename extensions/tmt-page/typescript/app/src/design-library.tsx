import { pagePath } from '@tmt/browser-ui/shell';
import {
  lazy,
  Suspense,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import type { ShellMenu } from '@tmt/browser-ui/shell';
import { BrowserAction, BrowserMenu, BrowserTabs } from '@tmt/browser-ui/react';
import type { PageTransport } from './transport.js';
import { pageDesignSystems } from './design-system-pages.js';
import {
  draftSource,
  listDesignSystems,
  pinDesignTree,
  publishNext,
  type DesignSystemEntry,
  type DesignTreeNode,
} from './design-system-changes.js';
import { DesignSystemDialog } from './design-system-ui.js';
import { DesignLibraryDialog } from './design-library-dialog.js';
import { DesignHeader } from './design-header.js';
import { DesignPage, designPageHref } from './design-page.js';
import { builtInDesign, type BuiltInDesign } from './design-built-in.js';
import {
  DesignOverview,
  designTabs,
  isDesignTab,
  pageTab,
  type DesignTab,
} from './design-overview.js';
import { ShownReleaseContext } from './embedded-page.js';
const DesignDocs = lazy(() =>
  import('@tmt/browser-ui/docs-embed').then((module) => ({
    default: module.DesignDocs,
  })),
);
import { designBase } from './entry.js';
import { DesignLibraryLoading } from './design-library-loading.js';
import { browserUiClasses } from '@tmt/browser-ui/static';
/** How long a Publish notice stays in the header: as long as the page's other status lines. */
const NOTICE_MS = 6000;
const errorText = (error: unknown) => (error instanceof Error ? error.message : String(error));
function findPage(
  node: DesignTreeNode,
  matches: (node: DesignTreeNode) => boolean,
): DesignTreeNode | undefined {
  return matches(node)
    ? node
    : node.children.map((child) => findPage(child, matches)).find(Boolean);
}
function Tree({
  node,
  current,
  system,
  base,
  navigate,
  root = false,
}: {
  node: DesignTreeNode;
  /** The tree's root: the head row already names the system, so the root reads Overview (#7113). */
  root?: boolean;
  current: string;
  system: DesignSystemEntry;
  base: string;
  navigate(href: string): void;
}) {
  const prefix = system.prefix;
  // The built-in tree is the docs nav: its sections are the top level, Introduction included.
  if (root && system.builtIn)
    return node.children.map((child) => (
      <Tree
        key={child.id}
        node={child}
        current={current}
        system={system}
        base={base}
        navigate={navigate}
      />
    ));
  // A built-in section groups pages, as the docs nav does; it is a heading, not a page.
  if (node.kind === 'section')
    return (
      <li className="design-page-tree-section">
        <p>{node.title}</p>
        <ul>
          {node.children.map((child) => (
            <Tree
              key={child.id}
              node={child}
              current={current}
              system={system}
              base={base}
              navigate={navigate}
            />
          ))}
        </ul>
      </li>
    );
  const href = designPageHref(system, base, node);
  const label = root ? 'Overview' : node.title;
  // A page titled by its own tag (tmt-tui's `tui-mark`) draws it once, not as title and tag.
  const tag = node.tag && `${prefix}-${node.tag}`;
  return (
    <li>
      <a
        href={href}
        aria-current={node.id === current ? 'page' : undefined}
        onClick={(event) => {
          if (
            event.button !== 0 ||
            event.metaKey ||
            event.ctrlKey ||
            event.shiftKey ||
            event.altKey
          )
            return;
          event.preventDefault();
          navigate(href);
        }}
      >
        {label}
        {tag && tag !== label && <span className="design-page-tree-tag">{tag}</span>}
      </a>
      {node.children.length > 0 && (
        <ul>
          {node.children.map((child) => (
            <Tree
              key={child.id}
              node={child}
              current={current}
              system={system}
              base={base}
              navigate={navigate}
            />
          ))}
        </ul>
      )}
    </li>
  );
}
/** The Design header owns system operations; Colab pages are only the storage underneath. */
export function DesignLibrary({
  transport,
  path,
  anchor,
  navigate,
  shell,
}: {
  transport: PageTransport;
  path: string;
  /** The open page's anchor, if the link named one. */
  anchor?: string;
  navigate(href: string): void;
  shell(
    menu: ShellMenu,
    content: ReactNode,
    select: (id: string, href: string) => boolean,
  ): ReactNode;
}) {
  const base = designBase();
  const [systems, setSystems] = useState<DesignSystemEntry[]>();
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string>();
  const [unreadable, setUnreadable] = useState<string[]>([]);
  // What the last Publish or repin said, for the system it was about; the header shows it a while.
  const [notice, setNotice] = useState<{ system: string; text: string }>();
  const [creating, setCreating] = useState(false);
  const [librariesOpen, setLibrariesOpen] = useState<string>();
  const [publishing, setPublishing] = useState(false);
  const [navOpen, setNavOpen] = useState(false);
  // The release the header shows for each system in place of its draft (#5967).
  const [shown, setShown] = useState<Readonly<Record<string, string>>>({});
  const workspace = useRef<HTMLElement>(null);
  const read = useRef<AbortController | null>(null);
  const refresh = useCallback(async () => {
    read.current?.abort();
    const controller = new AbortController();
    read.current = controller;
    setLoading(true);
    setError(undefined);
    try {
      const listed = await listDesignSystems(transport, controller.signal);
      if (controller.signal.aborted) return false;
      setSystems(listed.systems);
      setUnreadable(listed.unreadable);
      return true;
    } catch (failure) {
      if (!controller.signal.aborted) setError(errorText(failure));
      return false;
    } finally {
      if (!controller.signal.aborted) setLoading(false);
    }
  }, [transport]);
  useEffect(() => {
    void refresh();
    return () => read.current?.abort();
  }, [refresh]);
  // The built-in tmt GUI ships with the build: `/ds/gui` draws it by docs path, with no pages to
  // make or sync first.
  const [builtIn, setBuiltIn] = useState<BuiltInDesign>();
  useEffect(() => {
    let live = true;
    void builtInDesign().then((loaded) => {
      if (live) setBuiltIn(loaded);
    });
    return () => {
      live = false;
    };
  }, []);
  // The route's path, apart from its query: an overview names its tab as `?tab=` (#7113).
  const where = path.replace(/[?#].*$/, '');
  const asked = new URLSearchParams(path.slice(where.length).replace(/#.*$/, '')).get('tab');
  const guiPath = where === `${base}/ds/gui` || where.startsWith(`${base}/ds/gui/`);
  // Design opens at the tmt GUI, as the docs site does.
  const atRoot = where === base || where === `${base}/`;
  useEffect(() => {
    if (atRoot) navigate(`${base}/ds/gui`);
  }, [atRoot, base, navigate]);
  const selected =
    (guiPath ? builtIn?.entry : undefined) ??
    systems?.find(
      (entry) =>
        where === `${base}/systems/${encodeURIComponent(entry.id)}` ||
        where.startsWith(`${base}/systems/${encodeURIComponent(entry.id)}/`),
    );
  const userPath = where.startsWith(`${base}/systems/`);
  const pagePart = selected
    ? where
        .slice(
          selected.builtIn
            ? `${base}/ds/gui`.length
            : `${base}/systems/${encodeURIComponent(selected.id)}`.length,
        )
        .replace(/^\//, '')
    : '';
  const page = selected
    ? pagePart
      ? findPage(selected.tree, (node) =>
          selected.builtIn
            ? node.kind !== 'section' && node.key === decodeURIComponent(pagePart)
            : encodeURIComponent(node.id) === pagePart,
        )
      : selected.tree
    : undefined;
  // An overview's tab is its query's; a page's is where it lives (#7113). Read before any memo, as
  // pageTab reads the system.
  const systemBase =
    selected &&
    (selected.builtIn ? `${base}/ds/gui` : `${base}/systems/${encodeURIComponent(selected.id)}`);
  const overview = !!selected && page === selected.tree;
  const tab: DesignTab | undefined =
    selected && page
      ? overview
        ? isDesignTab(asked)
          ? asked
          : 'components'
        : pageTab(selected, page)
      : undefined;
  const builtin = path.startsWith(`${base}/ds/tui`) ? 'tui' : 'gui';
  const current =
    selected && !selected.builtIn ? `user:${selected.id}` : userPath ? 'unknown' : builtin;
  // The live list's content revisions, against which the latest release's `source` says whether
  // the draft changed since: Publish shows only then, with no draft compiled for it (#6450).
  const [contents, setContents] = useState<ReadonlyMap<string, string>>();
  useEffect(() => transport.watchPages?.(setContents), [transport]);
  const latest = selected && !selected.builtIn ? selected.config.releases.at(-1) : undefined;
  const [compared, setCompared] = useState<{
    config: unknown;
    contents: unknown;
    source: string;
  }>();
  useEffect(() => {
    if (!selected || selected.builtIn || !contents || !latest?.source) return;
    let live = true;
    const config = selected.config;
    void draftSource(config, contents).then((source) => {
      if (live) setCompared(source === undefined ? undefined : { config, contents, source });
    });
    return () => {
      live = false;
    };
  }, [selected, contents, latest?.source]);
  // A release made before `source` existed, or a space with no live list, offers Publish as before.
  const unchanged =
    !!latest?.source &&
    compared?.config === selected?.config &&
    compared?.contents === contents &&
    compared?.source === latest.source;
  // One publish at a time: a second activation before the first re-renders would upload a second
  // bundle and then fail on a stale base, leaving an orphan attachment.
  const publishingNow = useRef(false);
  const [unpinned, setUnpinned] = useState<{ pin: string; pages: string[] }>();
  const run = async (task: () => Promise<void>) => {
    if (!selected || !transport.management || publishingNow.current) return;
    publishingNow.current = true;
    setPublishing(true);
    setError(undefined);
    setNotice(undefined);
    try {
      await task();
    } catch (failure) {
      setError(errorText(failure));
    } finally {
      publishingNow.current = false;
      setPublishing(false);
    }
  };
  const publish = () =>
    run(async () => {
      const result = await publishNext(transport, selected!.id, contents);
      setNotice({ system: selected!.id, text: `Published ${result.version}.` });
      setUnpinned(result.unpinned.length ? { pin: result.pin, pages: result.unpinned } : undefined);
      await refresh();
    });
  const repin = () =>
    run(async () => {
      const pages = await pinDesignTree(transport, selected!.id);
      setUnpinned(pages.length ? { pin: unpinned!.pin, pages } : undefined);
      if (!pages.length)
        setNotice({ system: selected!.id, text: 'Every page now follows the draft.' });
    });
  useEffect(() => {
    if (!notice) return;
    const timer = window.setTimeout(() => setNotice(undefined), NOTICE_MS);
    return () => window.clearTimeout(timer);
  }, [notice]);
  // The workspace is the scroller here, so a new page starts at its top.
  const open = (href: string) => {
    navigate(href);
    if (workspace.current) workspace.current.scrollTop = 0;
  };
  const shownVersion = selected && shown[selected.id];
  const shownRelease = useCallback(
    (system: string) => (system === selected?.id ? shownVersion : undefined),
    [selected?.id, shownVersion],
  );
  // The bundles Design shows, as a Design page reads them: the overview's cards draw with them too.
  const shownFor = selected?.id;
  const designSystems = useMemo(
    () =>
      pageDesignSystems(transport, (system) => (system === shownFor ? shownVersion : undefined)),
    [transport, shownFor, shownVersion],
  );
  const go = (href: string) => {
    setNavOpen(false);
    open(href);
  };
  const systemsMenu: ShellMenu = {
    title: 'Design',
    groups: [
      {
        leading: true,
        label: 'Design system',
        items: [
          { id: 'gui', label: 'tmt GUI', href: `${base}/ds/gui` },
          { id: 'tui', label: 'tmt TUI', href: `${base}/ds/tui` },
          ...(userPath && !selected
            ? [
                {
                  id: 'unknown',
                  label: loading ? 'Loading design system…' : 'Unknown design system',
                  href: path,
                  disabled: true,
                },
              ]
            : []),
          ...(systems ?? []).map((entry) => ({
            id: `user:${entry.id}`,
            label: entry.name,
            href: `${base}/systems/${encodeURIComponent(entry.id)}`,
          })),
        ].map((item) => ({ ...item, current: item.id === current })),
        add: transport.management
          ? {
              label: 'New design system',
              onActivate: () => {
                setNotice(undefined);
                setCreating(true);
              },
              disabledReason: publishing || loading ? 'Design systems are updating.' : undefined,
            }
          : undefined,
      },
    ],
  };
  // The system's head row (#7113, n6): its name, the version Design shows and its actions. It is the
  // pill's row; the tabs under it lead to the overview's cards and text.
  const systemHead = selected && (
    <header className="design-system-head" data-shell-head-row>
      <h2 className="design-system-title">{selected.name}</h2>
      {!overview && (
        <button
          type="button"
          className="design-nav-toggle"
          aria-expanded={navOpen}
          onClick={() => setNavOpen(!navOpen)}
        >
          Pages
        </button>
      )}
      {selected.builtIn ? (
        <span className="design-version-chip">{`built-in · ${selected.version ?? selected.next}`}</span>
      ) : (
        <BrowserMenu
          label="Shown version"
          variant="crumb"
          valueLabel={shownVersion ? `Release ${shownVersion}` : 'Draft'}
          items={[
            {
              key: '',
              label: 'Draft',
              role: 'menuitemradio' as const,
              checked: !shownVersion,
            },
            ...[...selected.config.releases].reverse().map((release) => ({
              key: release.version,
              label: `Release ${release.version}`,
              role: 'menuitemradio' as const,
              checked: release.version === shownVersion,
            })),
          ]}
          onSelect={(version) => {
            const { [selected.id]: _left, ...rest } = shown;
            setShown(version ? { ...rest, [selected.id]: version } : rest);
          }}
        />
      )}
      {!selected.builtIn && (
        <div className="design-header-actions">
          {notice?.system === selected.id && (
            <span className="design-notice" role="status">
              {notice.text}
            </span>
          )}
          {page && (
            <a
              className={browserUiClasses.action}
              data-variant="text"
              href={new URL(pagePath(page.id), location.href).href}
            >
              Open in Work
            </a>
          )}
          {transport.intakeDesignLibrary &&
            !selected.builtIn &&
            ['4', '5'].includes(selected.config.runtime) && (
              <BrowserAction
                type="button"
                variant="secondary"
                presentation="compact"
                label="Libraries"
                disabled={publishing || loading}
                onActivate={() => setLibrariesOpen(selected.id)}
              />
            )}
          {transport.management && !unchanged && (
            <BrowserAction
              type="button"
              variant="primary"
              presentation="compact"
              label={`Publish ${selected.next}`}
              disabled={publishing || loading || error !== undefined}
              busy={publishing}
              onActivate={() => void publish()}
            />
          )}
        </div>
      )}
    </header>
  );
  const content = (
    <>
      <section
        ref={workspace}
        className="design-workspace"
        data-shell-scroll-under
        data-shell-content-column
        aria-label="Design system library"
      >
        <DesignHeader />
        {error && (
          <p className="design-feedback" role="alert">
            {error}{' '}
            <BrowserAction
              type="button"
              variant="text"
              label="Reload design systems"
              onActivate={() => void refresh()}
            />
          </p>
        )}
        {unreadable.length > 0 && (
          <p className="design-feedback" role="alert">
            {`Could not read ${unreadable.length === 1 ? 'this design system page' : 'these design system pages'}: ${unreadable.join(', ')}.`}{' '}
            <BrowserAction
              type="button"
              variant="text"
              label="Reload design systems"
              onActivate={() => void refresh()}
            />
          </p>
        )}
        {unpinned && (
          <p className="design-feedback" role="alert">
            {`Published, but these pages do not follow the draft yet: ${unpinned.pages.join(', ')}.`}{' '}
            <BrowserAction
              type="button"
              variant="text"
              label="Retry moving them"
              disabled={publishing}
              onActivate={() => void repin()}
            />
          </p>
        )}
        {userPath || guiPath || atRoot || selected ? (
          <>
            {/* A state with no system head keeps the bar's offset (#7305). */}
            {userPath && loading && (
              <p role="status" data-shell-head-none>
                Loading design systems…
              </p>
            )}
            {userPath && !loading && !error && !selected && (
              <p role="alert" data-shell-head-none>
                This design system is not in the space’s Design trees.
              </p>
            )}
            {selected && (
              <div className="design-user-system" data-overview={overview || undefined}>
                {!overview && (
                  <nav
                    className="design-page-tree"
                    data-open={navOpen || undefined}
                    aria-label={`${selected.name} pages`}
                  >
                    <ul>
                      <Tree
                        root
                        node={selected.tree}
                        current={page?.id ?? ''}
                        system={selected}
                        base={base}
                        navigate={go}
                      />
                    </ul>
                  </nav>
                )}
                <div className="design-system-main">
                  {systemHead}
                  {page && tab ? (
                    <BrowserTabs
                      label={`${selected.name} sections`}
                      variant="flat"
                      presentation="compact"
                      tabs={designTabs}
                      selected={tab}
                      // A tab opens its part of the overview, from a page too: that is the way back.
                      onSelect={(id) =>
                        go(id === 'components' ? systemBase! : `${systemBase}?tab=${id}`)
                      }
                    >
                      {(item) =>
                        item.id !== tab ? null : overview ? (
                          <DesignOverview
                            // A switch of system starts afresh: no card draws from the last
                            // system's bundle while the new one's draft is read.
                            key={selected.id}
                            system={selected}
                            tab={tab}
                            designSystems={designSystems}
                            shownVersion={shownVersion}
                            open={(node) => go(designPageHref(selected, base, node))}
                            href={(node) => designPageHref(selected, base, node)}
                          />
                        ) : (
                          <div className="design-page">
                            <ShownReleaseContext.Provider value={shownRelease}>
                              <DesignPage
                                key={`${page.id}@${shownVersion ?? 'draft'}`}
                                transport={transport}
                                pageId={page.id}
                                shipped={selected.builtIn ? builtIn?.page(page.id) : undefined}
                                system={selected}
                                base={base}
                                anchor={anchor}
                                navigate={go}
                              />
                            </ShownReleaseContext.Provider>
                          </div>
                        )
                      }
                    </BrowserTabs>
                  ) : (
                    <p role="alert">This page is not in the selected design-system tree.</p>
                  )}
                </div>
              </div>
            )}
          </>
        ) : (
          <Suspense fallback={<DesignLibraryLoading />}>
            <DesignDocs base={base} path={path} navigate={open} />
          </Suspense>
        )}
      </section>
      {selected && librariesOpen === selected.id && (
        <DesignLibraryDialog
          root={selected.id}
          advanceDraft={selected.config.runtime === '4'}
          transport={transport}
          libraries={selected.config.userLibraries ?? []}
          proposals={selected.config.libraryProposals ?? []}
          onDismiss={() => setLibrariesOpen(undefined)}
          onDeclined={() => void refresh()}
          onAdded={() => {
            setLibrariesOpen(undefined);
            setNotice({ system: selected.id, text: 'Library added.' });
            void refresh();
          }}
        />
      )}
      {transport.management && (
        <DesignSystemDialog
          open={creating}
          transport={transport}
          onDismiss={() => setCreating(false)}
          // The dialog stays over the page it covered until the new system is listed and opened, so
          // nothing on that page is followed first and then overridden by this navigation (#7952).
          // A failed list read still opens the system: the route names the failure there.
          onCreated={async (id, open) => {
            await refresh();
            if (!open) return;
            setCreating(false);
            go(`${base}/systems/${encodeURIComponent(id)}`);
          }}
        />
      )}
    </>
  );
  return shell(systemsMenu, content, (id, href) => {
    if (!systemsMenu.groups[0]?.items.some((item) => item.id === id)) return false;
    if (id !== current) go(href);
    return true;
  });
}
