import {
  pageHome,
  forgetShellAnswer,
  loadShellAnswer,
  mountShell,
  rememberedShellAnswer,
  shellAddress,
  shellRail,
  underModuleMount,
  type ShellAnswer,
  type ShellControls,
  LAYOUT_UNIT,
  MAX_MENU_DEPTH,
  type ShellMenu,
  type ShellMenuGeometry,
  type ShellModule,
  type ShellCommonControls,
  type ShellTopBar,
  type ShellTopBarSurface,
} from './shell.js';
import { createBusyMark } from './static.js';

/**
 * The one TMT web app (#3937, spec c5ccd17a): one document, one `mountShell` instance and one
 * History-API router for every TMT route. Each route is a module that mounts into the shell's
 * main area and header slot through a `ShellSlot` and gives them back when the route changes.
 */

/** What a route module receives: its part of the one shell. */
export interface ShellSlot {
  /** True while this route is current and the root has installed common controls. */
  topBarReady(): boolean;
  /** Adopt the root's common bar; only this route's action slot is exposed. */
  setTopBar(): ShellTopBar;
  /** The content area; the module owns its children until it unmounts. */
  readonly main: HTMLElement;
  /** The header slot (`.tmt-ui-shell-bar`); the module renders its one header here. */
  readonly bar: HTMLElement;
  /** The route's path prefix, such as `/page/`; `/` for Home. */
  readonly basePath: string;
  /** The composed shell this page read, if any (display data only). */
  answer(): ShellAnswer | undefined;
  /** The module menu; `select` may take over a plain click on one of its items. */
  setMenu(menu: ShellMenu | undefined, select?: (id: string, href: string) => boolean): void;
  /** The document title; ` · TMT` is appended. */
  setTitle(title: string): void;
  /** Go to a TMT URL without reloading; another module's route unmounts this one. */
  navigate(href: string, options?: { replace?: boolean }): void;
  /** Read the composed shell now, for a route that waits (Remote's landing waits for pairing);
   * `address` is a mount address the page already verified. */
  describe(address?: string): void;
  /** Called once the read settles: the answer, or undefined without an owner session. */
  described(listener: (answer: ShellAnswer | undefined) => void): void;
  /** The tab's one Remote session, opened once and shared by every module; opaque to the shell. */
  session(signal?: AbortSignal): Promise<unknown>;
  /** Forget `previous` (an ended or evicted session) if it is still the current one; a later
   * caller can never drop a newer session. Suspended modules are released first. */
  forgetSession(previous: unknown): void;
  /** This browser may not open the machine any more. The shell forgets the answer it read and what
   * its modules kept, and names no machine and no pairing until it reads an answer again. */
  accessEnded?(): void;
  /** The machine does not answer the open page now, or answers again. */
  machineWaiting?(waiting: boolean): void;
}

/** What a mounted module gives back. `release` ends everything it started (sockets, timers,
 * listeners, React roots). A module that also gives `suspend` is kept when its route is left:
 * the host calls `suspend` and holds its main and header nodes aside, and on return puts them
 * back and calls `resume` with a fresh slot instead of mounting again. Suspended means a hidden
 * document: no module-started timers, polling, animation frames or visibility work, and no title,
 * URL or focus changes; data-driven updates may still render into its hidden, inert area, and its
 * sockets and state stay. Focus inside it moves to the new main area before it goes inert, and
 * goes back only on a keyboard return through the rail. If `suspend` or `resume` throws, the host
 * releases it and the next visit mounts afresh. The host
 * keeps one suspended instance per route and at most `KEPT` in all (least recently used goes
 * first), and releases one after `KEPT_FOR` ms, on `pagehide`, on a session change (before the
 * session is forgotten) and on `dispose`. */
export interface ShellMounted {
  release(): void;
  /** The route-owned location to remember when leaving, including after a history traversal. */
  location?(): string;
  suspend?(): void;
  resume?(slot: ShellSlot): void;
}

/** The tab's one session, owned by the app root (Remote's shell) and lent to every module. */
export interface ShellSessions {
  open(signal?: AbortSignal): Promise<unknown>;
  /** Compare-and-forget: forgets only while `previous` is still current. */
  forget(previous: unknown): void;
}

/** Suspended modules kept in all, and how long one is kept. */
export const KEPT = 2;
export const KEPT_FOR = 10 * 60_000;

/** A lazily loaded route module. `mount` may return the function that releases everything it
 * started (sockets, timers, listeners, React roots), which the host calls before the next module,
 * or a `ShellMounted` that may also be suspended and resumed. */
export interface ShellRouteModule {
  mount(
    slot: ShellSlot,
  ): void | (() => void) | ShellMounted | Promise<void | (() => void) | ShellMounted>;
}

export interface ShellRoute {
  id: string;
  /** Path prefixes this route owns, such as `['/page', '/page/']`; `'/'` alone matches Home only. */
  paths: readonly string[];
  /** The rail item this route lights: a module's extension, or `home` / `settings`. */
  rail: string;
  /** Leave the composed shell unread until the module calls `describe` (unpaired pages). */
  quiet?: boolean;
  /** Keep its module when the route is left, if the module can be suspended: its main area then
   * stays in place, hidden and inert, so its frames never reload. */
  keep?: boolean;
  /** `settled` resolves with the composed shell once it is read (or undefined without one). */
  load(
    answer: ShellAnswer | undefined,
    settled: () => Promise<ShellAnswer | undefined>,
  ): Promise<ShellRouteModule>;
}

export interface ShellHost {
  /** Common controls belong to the app root, not its route modules. */
  setCommonControls(options: ShellCommonControls | undefined): void;
  navigate(href: string, options?: { replace?: boolean }): void;
  /** Read the composed shell again (after the page reopened its session) and repaint the rail. */
  redescribe(): Promise<ShellAnswer | undefined>;
  /** The route that owns `pathname`, if any. */
  route(pathname: string): ShellRoute | undefined;
  /** The root's session is about to change: release every suspended module first. */
  sessionChanging(): void;
  dispose(): void;
}

/** The drawn geometry of the menu each route set last in this browser, so the rail draws the same
 * rows in its first frame, in a new tab too, and never moves when the module's menu arrives
 * (#6750). The host measures the menu once drawn (`ShellControls.menuGeometry`) and keeps only
 * heights and depths, never a label (a row may be a sealed page title), a glyph or a kind of row,
 * so the placeholder matches every row kind by construction (#6757). It is local storage of this
 * door's origin (one owner), and a session change drops it; the first v2 write removes v1's
 * glyph-and-flag shapes. A changed font size or zoom costs one shift, then the next measure holds. */
const MENU_KEY = 'tmt-shell-menu-v2';
const OLD_MENU_KEYS = ['tmt-shell-menu-v1'];
const MENU_ROUTES = 16;
const MENU_GROUPS = 16;
const MENU_ROWS = 64;
/** The tallest part kept: 1000px. */
const MENU_HEIGHT = 1000 * LAYOUT_UNIT;
const plain = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null && !Array.isArray(value);
function menuShapes(): Record<string, unknown> {
  try {
    const stored = JSON.parse(localStorage.getItem(MENU_KEY) ?? '{}') as unknown;
    return plain(stored) ? stored : {};
  } catch {
    return {};
  }
}
/** Keeps `geometry` for `route`: null drops it (the module set no menu), undefined keeps what was
 * measured before (nothing drawn to measure, like a closed phone drawer). Writes only a change. */
function keepMenuShape(route: string, geometry: ShellMenuGeometry | null | undefined) {
  if (geometry === undefined) return;
  const shapes = menuShapes();
  const before = JSON.stringify(shapes[route] ?? null);
  delete shapes[route];
  if (geometry)
    shapes[route] = {
      groups: geometry.groups
        .slice(0, MENU_GROUPS)
        .map((group) => ({ head: group.head, rows: group.rows.slice(0, MENU_ROWS) })),
      settings: geometry.settings,
    };
  if (JSON.stringify(shapes[route] ?? null) === before) return;
  const kept = Object.entries(shapes).slice(-MENU_ROUTES);
  try {
    localStorage.setItem(MENU_KEY, JSON.stringify(Object.fromEntries(kept)));
    for (const old of OLD_MENU_KEYS) localStorage.removeItem(old);
  } catch {
    // Without storage the menu arrives with its module, as before.
  }
}
function forgetMenuShapes() {
  try {
    for (const key of [MENU_KEY, ...OLD_MENU_KEYS]) localStorage.removeItem(key);
  } catch {
    // Nothing was kept.
  }
}
const height = (value: unknown) =>
  Number.isInteger(value) && (value as number) >= 0 && (value as number) <= MENU_HEIGHT;
const exactly = (value: Record<string, unknown>, ...keys: string[]) =>
  Object.keys(value).length === keys.length && keys.every((key) => Object.hasOwn(value, key));
/** A stored geometry exactly as `keepMenuShape` writes it, within its caps; anything else, from an
 * older build or a damaged store, is no shape at all, so it costs one shift and never breaks a
 * route. */
function menuShape(value: unknown): ShellMenuGeometry | undefined {
  if (
    !plain(value) ||
    !exactly(value, 'groups', 'settings') ||
    !Array.isArray(value.groups) ||
    value.groups.length > MENU_GROUPS ||
    (value.settings !== null && !height(value.settings))
  )
    return undefined;
  for (const group of value.groups as unknown[]) {
    if (
      !plain(group) ||
      !exactly(group, 'head', 'rows') ||
      (group.head !== null && !height(group.head)) ||
      !Array.isArray(group.rows) ||
      group.rows.length > MENU_ROWS
    )
      return undefined;
    let above = -1;
    for (const row of group.rows as unknown[]) {
      if (
        !plain(row) ||
        !exactly(row, 'height', 'depth') ||
        !height(row.height) ||
        !Number.isInteger(row.depth) ||
        (row.depth as number) < 0 ||
        (row.depth as number) > MAX_MENU_DEPTH ||
        // A child follows the row it belongs to.
        (row.depth as number) > above + 1
      )
        return undefined;
      above = row.depth as number;
    }
  }
  return value as unknown as ShellMenuGeometry;
}
/** Blank rows of the geometry `stored` keeps for `route`; a malformed entry draws nothing. */
export function rememberedMenu(stored: unknown, route: string): ShellMenu | undefined {
  const shape =
    plain(stored) && Object.hasOwn(stored, route) ? menuShape(stored[route]) : undefined;
  return shape && { title: '', groups: [], placeholder: shape };
}
const placeholderMenu = (route: string) => rememberedMenu(menuShapes(), route);

export function matchRoute(routes: readonly ShellRoute[], pathname: string) {
  let best: ShellRoute | undefined;
  let length = -1;
  for (const route of routes)
    for (const path of route.paths) {
      const hit =
        path === '/'
          ? pathname === '/'
          : pathname === path || (path.endsWith('/') && pathname.startsWith(path));
      if (hit && path.length > length) {
        best = route;
        length = path.length;
      }
    }
  return best;
}

/** The rail as this app shows it: `route`'s module lit, every item linking to the app's own route
 * for it rather than to a module's mount. */
export function appRail(
  answer: ShellAnswer | undefined,
  routes: readonly ShellRoute[],
  place: { origin: string; href: string },
  route?: ShellRoute,
) {
  const host: ShellModule | undefined =
    route && route.rail !== 'home' && route.rail !== 'settings'
      ? {
          extension: route.rail,
          rail: {
            label: route.rail,
            icon: 'box',
            path: `${place.origin}${route.paths.at(-1)}`,
            order: 0,
          },
          menu: [],
          settings: [],
        }
      : undefined;
  const rail = shellRail(answer, place, host);
  for (const item of [...rail.main, ...rail.bottom]) {
    if (item.id === 'home') continue;
    const ownsHome = item.id === rail.homeOwner;
    item.href = appHref(routes, item.href, ownsHome ? undefined : item.id);
    if (ownsHome && item.href === place.href.split(/[?#]/)[0]) {
      for (const module of rail.main) module.current = module === item;
    }
  }
  return rail;
}

/** `href` as a link in this document resolves it: origin, path, query and fragment, as on a click. */
function linkTo(href: string): HTMLAnchorElement {
  const link = document.createElement('a');
  link.href = href;
  return link;
}

/**
 * Where this app opens `href`: a path under a module's mount opens the same path under that
 * module's route (`…/x/colab/pages/<id>` is `/page/<id>`), and a rail item `id` the app
 * has a route for opens that route. Anything else is left as it is.
 */
export function appHref(routes: readonly ShellRoute[], href: string, id?: string): string {
  // A described path may be relative to this page.
  const url = linkTo(href);
  const mounted = underModuleMount(url.pathname);
  const owner = routes.find((route) => route.rail === (mounted?.module ?? id));
  const base = owner?.paths.at(-1);
  if (!base) return href;
  if (!mounted) return `${url.origin}${base}`;
  if (base === pageHome && mounted.module === 'colab') {
    const rest = mounted.rest.replace(/^(?:pages|short|p)\/([^/]+)$/, '$1');
    return `${url.origin}${pageHome}${rest}${url.search}${url.hash}`;
  }
  return `${url.origin}${base.replace(/\/?$/, '/')}${mounted.rest}${url.search}${url.hash}`;
}

/**
 * Start the one app in `root`, a `.tmt-ui-shell` element holding `.tmt-ui-shell-content` with
 * `.tmt-ui-shell-bar` and `.tmt-ui-shell-main`. A route the host does not own is a full load.
 */
export function startShellHost(
  root: HTMLElement,
  routes: readonly ShellRoute[],
  options: {
    failed?(main: HTMLElement, route: ShellRoute, error: unknown): void;
    sessions?: ShellSessions;
    layerHost?: import('./shell.js').ShellLayerHost;
  } = {},
): ShellHost {
  const document = root.ownerDocument;
  const window = document.defaultView!;
  const bar = root.querySelector<HTMLElement>(
    ':scope > .tmt-ui-shell-content > .tmt-ui-shell-bar',
  )!;
  /** The shown main area. A kept module keeps the element it was drawn in, renamed
   * `.tmt-ui-shell-kept` and hidden in place, and a fresh main takes its place. */
  let main = root.querySelector<HTMLElement>(
    ':scope > .tmt-ui-shell-content > .tmt-ui-shell-main',
  )!;
  // While the main area has no content of its own (a route loading, or a module that mounts an
  // empty root and fills it later), the busy mark holds its place, centred (shell.css). It sits
  // beside the main area, so a module that clears the main area keeps it.
  const loading = document.createElement('div');
  loading.className = 'tmt-ui-shell-loading';
  loading.setAttribute('role', 'status');
  loading.setAttribute('aria-label', 'Loading');
  const mark = createBusyMark(document);
  mark.classList.add('tmt-ui-busy-steps');
  loading.append(mark);
  main.after(loading);
  let answer: ShellAnswer | undefined = rememberedShellAnswer();
  let current: { route: ShellRoute; mounted?: ShellMounted; generation: number } | undefined;
  /** Suspended modules by route, least recently used first. */
  const kept = new Map<
    string,
    {
      route: ShellRoute;
      mounted: ShellMounted;
      generation: number;
      area: HTMLElement;
      /** What had focus in the module when it was left, for a keyboard return through the rail. */
      focus?: HTMLElement;
      nodes: [HTMLElement, Node[]][];
      /** It had adopted the common top bar, which the host adopts again before its nodes return. */
      topBar?: ShellTopBarSurface;
      menu: ShellMenu | undefined;
      select: ((id: string, href: string) => boolean) | undefined;
      title: string;
      timer: number;
    }
  >();
  let menu: ShellMenu | undefined;
  /** The frame after which the menu just set is measured. */
  let measuring = 0;
  let select: ((id: string, href: string) => boolean) | undefined;
  let asked = false;
  let settled = false;
  let ended = false;
  /** The mount whose page waits for the machine; another one starts without that. */
  let waitingMount: number | undefined;
  const listeners: ((answer: ShellAnswer | undefined) => void)[] = [];
  let generation = 0;
  let disposed = false;
  const lastLocation = new Map<string, string>();
  const rememberLocation = (route: ShellRoute, href: string) => {
    const url = linkTo(href);
    if (url.origin !== window.location.origin || matchRoute(routes, url.pathname) !== route) return;
    lastLocation.set(route.id, url.href);
  };

  const place = () => ({
    origin: window.location.origin,
    href: window.location.href.split(/[?#]/)[0]!,
  });
  /** The rail links to this app's routes, not to a module's own mount. */
  const view = () => {
    const rail = appRail(answer, routes, place(), current?.route);
    for (const item of [...rail.main, ...rail.bottom]) {
      const route = routes.find((candidate) => candidate.rail === item.id);
      if (route && route !== current?.route) item.href = lastLocation.get(route.id) ?? item.href;
    }
    const waiting = waitingMount !== undefined && waitingMount === current?.generation;
    return { rail: { ...rail, ended, waiting }, menu };
  };
  root.dataset.hostedTopbar = '';
  const controls: ShellControls = mountShell(
    root,
    view(),
    (id, href) => {
      if (select?.(id, href)) return true;
      return go(href);
    },
    options.layerHost,
  );
  const paint = () => controls.update(view());
  /** While the module has not adopted the shared top bar, the host draws it as soon as the root's
   * controls are installed, its title in the title slot, so Search and the Remote chip never
   * arrive after first paint (#6750). The module's adoption takes the same bar and replaces the
   * title. */
  const drawTopBar = () => {
    const placeholder = bar.querySelector(':scope > [data-shell-placeholder]');
    if (!placeholder || !controls.topBarReady()) return;
    const title = placeholder.querySelector('.tmt-ui-title');
    const top = controls.setTopBar();
    if (title) {
      title.setAttribute('data-shell-placeholder', '');
      top.title.replaceChildren(title);
    } else top.title.replaceChildren();
  };

  const describe = (known?: string) => {
    if (asked) return;
    asked = true;
    void (known === undefined ? shellAddress() : Promise.resolve(known)).then(async (address) => {
      const read = address === undefined ? undefined : await loadShellAnswer(address);
      if (read) {
        answer = read;
        ended = false;
        paint();
      }
      settled = true;
      for (const listener of listeners.splice(0)) listener(read);
    });
  };

  const slot = (route: ShellRoute, mine: number): ShellSlot => ({
    main,
    bar,
    topBarReady: () => !disposed && current?.generation === mine && controls.topBarReady(),
    setTopBar: () => {
      if (current?.generation !== mine)
        return {
          title: document.createElement('div'),
          actions: document.createElement('div'),
          status: document.createElement('div'),
        };
      const top = controls.setTopBar();
      // The title the host drew while the module loaded gives way to the module's own.
      top.title.querySelector(':scope > [data-shell-placeholder]')?.remove();
      return top;
    },
    basePath: route.paths.at(-1)!,
    answer: () => answer,
    setMenu(next, handler) {
      if (current?.generation !== mine) return;
      menu = next;
      select = handler;
      paint();
      if (!next) return keepMenuShape(route.id, null);
      // Measured as drawn, so the placeholder is this menu's own geometry (#6757): after the frame
      // that paints it, when its layout is already done, never inside a module's repaint.
      cancelAnimationFrame(measuring);
      measuring = requestAnimationFrame(() =>
        setTimeout(() => {
          if (current?.generation === mine && menu === next)
            keepMenuShape(route.id, controls.menuGeometry());
        }),
      );
    },
    setTitle(title) {
      if (current?.generation === mine) document.title = `${title} · TMT`;
    },
    navigate: (href, options) => void go(href, options),
    describe,
    described(listener) {
      if (settled) listener(answer);
      else listeners.push(listener);
    },
    session: (signal) =>
      options.sessions
        ? options.sessions.open(signal)
        : Promise.reject(new Error('This shell has no Remote session')),
    machineWaiting(waiting) {
      if (current?.generation !== mine) return;
      waitingMount = waiting ? mine : undefined;
      paint();
    },
    accessEnded() {
      if (current?.generation !== mine) return;
      answer = undefined;
      ended = true;
      menu = undefined;
      select = undefined;
      forgetShellAnswer();
      forgetMenuShapes();
      releaseKept();
      paint();
    },
    forgetSession(previous) {
      if (!options.sessions) return;
      releaseKept();
      options.sessions.forget(previous);
    },
  });

  const release = (mounted: ShellMounted | undefined) => {
    try {
      mounted?.release();
    } catch {
      // A module that fails to release has nothing more the host can do for it.
    }
  };
  /** The header nodes a kept module drew, held aside while it is suspended. They hold no frames;
   * its main area, which may, never moves. */
  const areas = () => [bar];
  /** Make `next` the shown main area, with the loading mark right after it (shell.css reads it). */
  function showMain(next: HTMLElement) {
    main = next;
    next.className = 'tmt-ui-shell-main';
    next.hidden = false;
    next.inert = false;
    next.after(loading);
  }
  function drop(id: string) {
    const held = kept.get(id);
    if (!held) return;
    kept.delete(id);
    window.clearTimeout(held.timer);
    release(held.mounted);
    held.area.remove();
  }
  function releaseKept() {
    for (const id of kept.keys()) drop(id);
  }
  /** Leave the current module: suspend it when it can be kept, else release it. */
  function leave() {
    const leaving = current;
    if (leaving) {
      try {
        const owned = leaving.mounted?.location?.();
        if (owned) rememberLocation(leaving.route, owned);
        else rememberLocation(leaving.route, window.location.href);
      } catch {
        // A location failure must not prevent the route from being released or suspended.
      }
    }
    try {
      // The module suspends while its slot is still current, so it sees the shell it was drawn in.
      if (leaving) keep(leaving);
    } finally {
      current = undefined;
    }
  }
  function keep(leaving: NonNullable<typeof current>) {
    const { mounted, route } = leaving;
    if (!mounted?.suspend || !route.keep || disposed) return release(mounted);
    try {
      mounted.suspend();
    } catch {
      return release(mounted);
    }
    // Its main area stays where it is, hidden and inert, so its frames never unload; a fresh
    // main, a shallow copy of it, takes its place.
    const area = main;
    const active = document.activeElement;
    const focus =
      active instanceof window.HTMLElement && area.contains(active) ? active : undefined;
    showMain(area.cloneNode(false) as HTMLElement);
    area.after(main, loading);
    // Focus inside the module moves to the new route's main area before the module goes inert,
    // so it never falls to the page body.
    if (focus) {
      main.tabIndex = -1;
      main.focus({ preventScroll: true });
    }
    area.className = 'tmt-ui-shell-kept';
    area.hidden = true;
    area.inert = true;
    drop(route.id);
    kept.set(route.id, {
      route,
      mounted,
      generation: leaving.generation,
      area,
      focus,
      // The common top bar is the shell's, not the module's: it is disposed now and adopted anew.
      nodes: areas().map((place) => [
        place,
        [...place.childNodes].filter((node) => !(node as Element).matches?.('.tmt-ui-topbar')),
      ]),
      topBar: bar.querySelector(':scope > .tmt-ui-topbar')
        ? ((bar.getAttribute('data-flat-topbar') as ShellTopBarSurface | null) ?? 'standard')
        : undefined,
      menu,
      select,
      title: document.title,
      timer: window.setTimeout(() => drop(route.id), KEPT_FOR),
    });
    while (kept.size > KEPT) drop(kept.keys().next().value!);
  }
  /** Put a suspended module back; false when it could not be resumed (it is then released). */
  function revive(route: ShellRoute): boolean {
    const held = kept.get(route.id);
    if (!held) return false;
    kept.delete(route.id);
    window.clearTimeout(held.timer);
    ++generation;
    current = { route, mounted: held.mounted, generation: held.generation };
    // What the bar holds now belongs to the module being left, and adopting the top bar keeps a
    // notices row it finds there: the bar is emptied first. The top bar then comes first and the
    // module's own header nodes follow it, as when the module adopted it while mounting.
    bar.replaceChildren();
    if (held.topBar && controls.topBarReady()) controls.setTopBar().setSurface?.(held.topBar);
    for (const [place, nodes] of held.nodes)
      if (place === bar) bar.append(...nodes);
      else place.replaceChildren(...nodes);
    // The main a released module used goes; the kept area is the main again, where it was.
    const spare = main;
    showMain(held.area);
    spare.remove();
    main.dataset.route = route.id;
    // Focus goes back into the module only when the user came back with the keyboard through the
    // rail; a pointer return leaves it where the user put it.
    const via = document.activeElement;
    if (
      held.focus?.isConnected &&
      via instanceof window.HTMLElement &&
      root.contains(via) &&
      !via.closest('.tmt-ui-shell-content') &&
      via.matches(':focus-visible')
    )
      held.focus.focus({ preventScroll: true });
    menu = held.menu;
    select = held.select;
    document.title = held.title;
    paint();
    try {
      held.mounted.resume?.(slot(route, held.generation));
      return true;
    } catch {
      current = undefined;
      release(held.mounted);
      // A fresh main for the visit that now mounts the module again.
      const fresh = main.cloneNode(false) as HTMLElement;
      main.after(fresh);
      main.remove();
      showMain(fresh);
      return false;
    }
  }
  const pagehide = () => releaseKept();
  window.addEventListener('pagehide', pagehide);

  /** The path a full load was last asked for, so a route the door serves but this app does not
   * know reloads once, then lands on Home instead of reloading forever. */
  const RELOADED = 'tmt-shell-reloaded';
  const remember = (path: string | undefined): boolean => {
    try {
      if (path === undefined) window.sessionStorage.removeItem(RELOADED);
      else window.sessionStorage.setItem(RELOADED, path);
      return true;
    } catch {
      return false;
    }
  };
  let reloaded: string | null = null;
  try {
    reloaded = window.sessionStorage.getItem(RELOADED);
  } catch {
    reloaded = null;
  }
  function elsewhere() {
    const path = window.location.pathname;
    // Without storage there is no way to tell a second load, so it goes Home at once.
    if (reloaded !== path && remember(path)) return window.location.reload();
    remember(undefined);
    window.history.replaceState(null, '', '/');
    return void show();
  }

  async function show() {
    if (disposed) return;
    const route = matchRoute(routes, window.location.pathname);
    if (!route) return elsewhere();
    remember(undefined);
    if (current?.route === route) {
      rememberLocation(route, window.location.href);
      return paint();
    }
    leave();
    rememberLocation(route, window.location.href);
    controls.clearTopBar();
    menu = undefined;
    select = undefined;
    if (revive(route)) return;
    menu = placeholderMenu(route.id);
    const mine = ++generation;
    current = { route, generation: mine };
    // The bar names the module at once, as a title; the module's own header replaces it when it
    // arrives (shell.css), so the header row never waits for a module to load.
    const label = [...view().rail.main, ...view().rail.bottom].find((item) => item.current)?.label;
    const placeholder = document.createElement('header');
    placeholder.className = 'tmt-ui-header';
    placeholder.dataset.shellPlaceholder = '';
    if (label && route.rail !== 'home') {
      const title = document.createElement('span');
      title.className = 'tmt-ui-title';
      title.textContent = label;
      placeholder.append(title);
    }
    bar.replaceChildren(placeholder);
    drawTopBar();
    main.replaceChildren();
    main.dataset.route = route.id;
    paint();
    if (!route.quiet) describe();
    try {
      const module = await route.load(
        answer,
        () => new Promise((resolve) => (settled ? resolve(answer) : listeners.push(resolve))),
      );
      if (current?.generation !== mine) return;
      const given = await module.mount(slot(route, mine));
      const mounted = typeof given === 'function' ? { release: given } : (given ?? undefined);
      if (current?.generation !== mine) return release(mounted);
      current.mounted = mounted;
    } catch (error) {
      if (current?.generation !== mine) return;
      main.replaceChildren();
      options.failed?.(main, route, error);
    }
  }

  /** Same-origin URL this app owns: change the history entry and show its route. */
  function go(href: string, { replace = false } = {}): boolean {
    if (disposed) return false;
    const url = linkTo(href);
    if (url.origin !== window.location.origin || !matchRoute(routes, url.pathname)) return false;
    // A fragment on the same page is the page's own (a module section): the browser moves it and
    // fires hashchange, as for any in-page link.
    const here = window.location;
    if (url.hash && url.pathname === here.pathname && url.search === here.search) {
      if (url.hash !== here.hash) window.location.hash = url.hash;
      return true;
    }
    // A module that is left is suspended or released before the URL changes, so its own router
    // never follows a location that is not its own (#5954).
    if (matchRoute(routes, url.pathname) !== current?.route) leave();
    if (url.href !== window.location.href)
      window.history[replace ? 'replaceState' : 'pushState'](null, '', url.href);
    // A module's own router (Colab's) follows history through popstate, as on Back.
    if (matchRoute(routes, url.pathname) === current?.route)
      window.dispatchEvent(new PopStateEvent('popstate'));
    else void show();
    return true;
  }

  // Links anywhere in the page that point at another of this app's routes stay in the app.
  // A module's own in-module links (Colab's router) handle the click first.
  const click = (event: MouseEvent) => {
    if (event.defaultPrevented || event.button || event.metaKey || event.ctrlKey) return;
    if (event.shiftKey || event.altKey) return;
    const anchor = (event.target as Element | null)?.closest?.('a[href]');
    if (
      !(anchor instanceof window.HTMLAnchorElement) ||
      anchor.target ||
      anchor.hasAttribute('download')
    )
      return;
    const url = anchor;
    const route = matchRoute(routes, url.pathname);
    if (url.origin !== window.location.origin || !route) return;
    if (route === current?.route) return;
    event.preventDefault();
    go(url.href);
  };
  const popstate = () => void show();
  document.addEventListener('click', click);
  window.addEventListener('popstate', popstate);
  void show();
  return {
    setCommonControls(options) {
      controls.setCommonControls(options);
      if (options) drawTopBar();
    },
    navigate: (href, options) => void go(href, options),
    redescribe: () =>
      new Promise((resolve) => {
        if (disposed) return resolve(undefined);
        asked = false;
        settled = false;
        listeners.push(resolve);
        describe();
      }),
    route: (pathname) => matchRoute(routes, pathname),
    sessionChanging() {
      forgetMenuShapes();
      releaseKept();
    },
    dispose() {
      if (disposed) return;
      disposed = true;
      ++generation;
      loading.remove();
      document.removeEventListener('click', click);
      window.removeEventListener('popstate', popstate);
      window.removeEventListener('pagehide', pagehide);
      release(current?.mounted);
      current = undefined;
      releaseKept();
      for (const listener of listeners.splice(0)) listener(undefined);
      controls.dispose();
      delete root.dataset.hostedTopbar;
    },
  };
}
