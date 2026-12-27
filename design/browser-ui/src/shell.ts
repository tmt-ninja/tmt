import { brandMarkSvg } from './brand-mark-svg.js';
import { claimIconActionTooltip } from './icon-action-tooltip.js';
import { moduleIcon, shellIconNodes, type ShellIcon } from './shell-icons.js';
import {
  createShellMenuInteractions,
  type ShellMenuInteractions,
} from './shell-menu-interactions.js';
import { countText, createBusyMark } from './static.js';
import { keyTurn } from './trusted-activation.js';
import {
  createShellTopBar,
  type ShellCommonControls,
  type ShellRemoteStatus,
  type ShellTopBar,
} from './topbar.js';
import { applyTheme, setStoredTheme, type ThemeChoice } from './theme.js';
export type {
  ShellCommonControls,
  ShellPillAgent,
  ShellPillTitle,
  ShellPillSummary,
  ShellRemoteStatus,
  ShellTopBar,
  ShellTopBarSurface,
} from './topbar.js';

/**
 * The one TMT web shell (#3937, Colab page c5ccd17a): a full-width global rail,
 * an optional module menu, then the host's own header and content. One framework-free renderer
 * serves the static Remote pages and, through `BrowserShell`, React hosts; labels are always
 * text nodes. The rail is one fixed list, filled from Remote's composed module descriptions.
 */

/** `GET <address>/x/-/shell`, version 1 (contracts/remote-channel-v1.md). Paths are absolute. */
export interface ShellAnswer {
  version: 1;
  modules: ShellModule[];
  machineName?: string;
  role?: 'owner' | 'user';
}
export interface ShellModule {
  extension: string;
  /** An extension's extra module (#5811/#5819), such as Colab's `design`; absent on its primary. */
  module?: string;
  rail: { label: string; icon: string; path: string; order: number };
  menu: { id: string; label: string; path: string; group?: string; count?: ShellAnswerCount }[];
  settings: { id: string; label: string; path: string }[];
  needsYou?: number;
  home?: { id: string; title: string; path: string }[];
  /** The page this module offers as Home (#6474), an absolute URL under its own mount. */
  homePage?: string;
}

/**
 * The page that replaces Remote's Home (#6474): the one module that claims it, when its claim is
 * a URL under that module's own mount. No claim, an invalid one or two claims keep Remote's Home.
 */
export function claimedHome(answer: ShellAnswer | undefined): string | undefined {
  const claims = (answer?.modules ?? []).filter((module) => module.homePage !== undefined);
  const module = claims.length === 1 ? claims[0] : undefined;
  if (!module) return undefined;
  const home = module.homePage;
  const mount = module.rail.path.replace(/\/?$/, '/');
  return !module.module &&
    typeof home === 'string' &&
    home.startsWith(mount) &&
    !/[?#]/.test(home) &&
    !home.slice(mount.length).split('/').includes('..')
    ? home
    : undefined;
}
interface ShellAnswerCount {
  value: number;
  kind: 'needs-you' | 'plain';
}

export interface ShellCount {
  text: string;
  needsYou: boolean;
}
export interface ShellItem {
  id: string;
  label: string;
  icon: ShellIcon;
  href: string;
  count?: ShellCount;
  current: boolean;
  /** An unavailable module stays in the rail, dimmed, with `note` saying why. */
  disabled?: boolean;
  note?: string;
}
export interface ShellMenuItem {
  id: string;
  label: string;
  href: string;
  count?: ShellCount;
  current: boolean;
  /** Up to two short neutral trailing badges, in place of the row's counts. */
  badges?: readonly string[];
  /** Host-owned decorative node in the glyph slot, with its accessible description. */
  leading?: { node: Node; label: string };
  /** Plain total beside an attention dot; zero is hidden. */
  total?: number;
  /** Accessible value of the numeric total, when its unit is more specific than total. */
  totalLabel?: string;
  /** Decorative host-selected icon; omitted on ordinary text rows. */
  icon?: ShellIcon;
  /** Cmd/Ctrl-click opens the row in a background tab of the host's own, and the menu stays open;
   * without it the browser opens its own tab. */
  openInTab?(): void;
  /** Up to two host-owned commands, shown on hover/focus without activating this link. */
  actions?: readonly ShellMenuIconAction[];
  /** A section that can open its read-only explanation; `note` names the restriction. */
  locked?: boolean;
  /** Shown but not followed; `note` says why (its tooltip and description). */
  disabled?: boolean;
  note?: string;
  /** Bold label, never a colour; the count slot is unchanged. */
  emphasis?: 'unread';
  /** Rows under this one, shown while `expanded`. A child may be a parent in turn, down to
   * `MAX_MENU_DEPTH` levels (#7522). */
  children?: readonly ShellMenuItem[];
  /** Host-owned disclosure state; the rail never flips it itself. */
  expanded?: boolean;
  /** Requests the opposite `expanded`; the host answers with a new view. */
  toggle?(): void;
  /** A search field over this row's open children, drawn once it has `from` rows below it. The
   * rail owns the query: it keeps the rows whose label matches and every parent of a match. */
  filter?: { label: string; from: number };
}
/** A host-owned command, never a navigation destination or current row. */
export interface ShellMenuAction {
  label: string;
  onActivate(): void;
  /** Explain an unavailable command without removing it from the menu. */
  disabledReason?: string;
}
export interface ShellMenuIconAction extends ShellMenuAction {
  icon: ShellIcon;
}
export interface ShellMenuGroup {
  /** Route controls before the shared menu, including on a claimed Home. */
  leading?: boolean;
  label?: string;
  /** Decorative icon for rows without their own icon, independent of the heading. */
  fallbackIcon?: ShellIcon;
  /** At most one command beside the heading; omitting the icon renders its label as text. */
  action?: ShellMenuAction & { icon?: ShellIcon };
  items: ShellMenuItem[];
  /** Inline read failure and a host-owned retry command. */
  alert?: { message: string; retry: ShellMenuAction };
  /** Visible and accessible label; the rail adds the decorative plus icon. */
  add?: ShellMenuAction;
  /** Request moving fromId to the current index of toId; the host supplies the resulting order. */
  reorder?(fromId: string, toId: string): void;
}
/** One CSS pixel in layout units: the rail is measured in Chromium's own layout unit, so a row's
 * height (14px at a 1.3 line height is 18.2px) is kept exactly and never adds up rounding. */
export const LAYOUT_UNIT = 64;
/** A drawn module menu's geometry, in layout units (#6757): per group the height of its heading
 * (null: it has none), per row its height above any children and its depth (n: a child of the
 * last row of depth n - 1), and the settings row's height (null: none). Nothing else: no label, glyph
 * or kind of row, so it matches every present and future row by construction. */
export interface ShellMenuGeometry {
  groups: { head: number | null; rows: { height: number; depth: number }[] }[];
  settings: number | null;
}
export interface ShellMenu {
  title: string;
  groups: ShellMenuGroup[];
  /** Host-drawn stand-in for the menu this route set last (#6750): blank, inert rows of exactly its
   * drawn geometry, hidden from assistive technology until the module's own menu replaces it. */
  placeholder?: ShellMenuGeometry;
  /** Module settings, always last after a hairline. */
  settings?: ShellMenuItem;
}
export interface ShellView {
  /** `paired`: this browser reads the owner's composed answer, so the menu shows it paired. */
  rail: {
    main: ShellItem[];
    bottom: ShellItem[];
    paired?: boolean;
    machineName?: string;
    homeOwner?: string;
    /** This browser is on another machine than Remote: the pill names the machine. */
    elsewhere?: boolean;
    /** This browser's access ended: no other sign of a pairing counts. */
    ended?: boolean;
    /** The machine does not answer now. */
    waiting?: boolean;
  };
  menu?: ShellMenu;
}
export interface ShellPlace {
  origin: string;
  /** Current URL without query or fragment. */
  href: string;
}

/** Bounded count values, omitting zero and unknown. The renderer draws attention as a dot
 * before the plain total and retains its count in the accessible description. */
export function entryCounts(item: { total?: number; count?: ShellCount }): ShellCount[] {
  return [
    ...(item.total && item.total > 0 ? [shellCount(item.total, 'plain')] : []),
    ...(item.count && item.count.text !== '0' ? [item.count] : []),
  ];
}

/** Count text is bounded at `99+`; the renderer uses attention as a dot and spoken count. */
export function shellCount(value: number, kind: 'needs-you' | 'plain' = 'needs-you'): ShellCount {
  return { text: countText(value), needsYou: kind === 'needs-you' };
}

/** The answer this browser read last, shared by every page so each paints the same rail first. */
const ANSWER_KEY = 'tmt-shell-answer-v1';
/** On another machine only the width of the pill's machine name is kept, so that nothing moves
 * when the name comes: the header names no machine before the live answer. */
const MACHINE_WIDTH_KEY = 'tmt-shell-machine-width';
const elsewhere = () => location.protocol === 'https:';
export function rememberedShellAnswer(): ShellAnswer | undefined {
  if (elsewhere()) return undefined;
  try {
    const stored = JSON.parse(sessionStorage.getItem(ANSWER_KEY) ?? 'null') as ShellAnswer | null;
    return stored?.version === 1 && Array.isArray(stored.modules) ? stored : undefined;
  } catch {
    return undefined;
  }
}

/** Once this browser may not read it any more, the next page names no machine either. */
export function forgetShellAnswer(): void {
  try {
    sessionStorage.removeItem(ANSWER_KEY);
    sessionStorage.removeItem(MACHINE_WIDTH_KEY);
  } catch {
    // Without storage nothing was remembered.
  }
}

function machineWidth(): number {
  try {
    return Number(sessionStorage.getItem(MACHINE_WIDTH_KEY)) || 0;
  } catch {
    return 0;
  }
}
function keepMachineWidth(width: number): void {
  try {
    if (width) sessionStorage.setItem(MACHINE_WIDTH_KEY, String(width));
  } catch {
    // Without storage the pill grows once when the name comes.
  }
}

/** The door's mount of one module: `/r/<prefix>/x/<module>/`, the prefix being the machine's 16
 * lowercase base32 letters. The one definition of that shape for every product. */
/** A module mount, `/r/<prefix>/x/<module>/`, at the start of a path. */
const MODULE_MOUNT = /^(\/r\/[a-z2-7]{16})\/x\/([a-z0-9][a-z0-9-]{0,31})\//;

/** The module a mount path names, or undefined when `pathname` is not exactly a module mount. */
export function moduleMount(pathname: string): string | undefined {
  const mount = MODULE_MOUNT.exec(pathname);
  return mount?.[0] === pathname ? mount[2] : undefined;
}

/** The module whose mount `pathname` lies under, and the rest of the path below that mount. */
export function underModuleMount(pathname: string): { module: string; rest: string } | undefined {
  const mount = MODULE_MOUNT.exec(pathname);
  return mount ? { module: mount[2]!, rest: pathname.slice(mount[0].length) } : undefined;
}

/**
 * Where this page reads the composed shell: the `/r/<prefix>` mount it sits under, else the door's
 * answer for its path (`POST /sdk/mount`). Undefined when neither answers.
 */
export async function shellAddress(): Promise<string | undefined> {
  const mounted = MODULE_MOUNT.exec(location.pathname);
  if (mounted) return `${location.origin}${mounted[1]}`;
  try {
    const response = await fetch('/sdk/mount', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path: location.pathname }),
    });
    if (response.status !== 200) return undefined;
    const { address } = (await response.json()) as { address?: unknown };
    return typeof address === 'string' ? address : undefined;
  } catch {
    return undefined;
  }
}

/** Fetch the owner's composed shell once per page; any failure leaves the remembered answer. */
export async function loadShellAnswer(address: string): Promise<ShellAnswer | undefined> {
  try {
    const response = await fetch(`${address}/x/-/shell`, {
      credentials: 'same-origin',
      cache: 'no-store',
    });
    if (!response.ok) return undefined;
    const answer = (await response.json()) as ShellAnswer;
    if (answer?.version !== 1 || !Array.isArray(answer.modules)) return undefined;
    try {
      if (!elsewhere()) sessionStorage.setItem(ANSWER_KEY, JSON.stringify(answer));
    } catch {
      // Without storage each page still reads its own answer.
    }
    return answer;
  } catch {
    return undefined;
  }
}

/** Public page addresses are independent of the paired extension mount. */
// During a rolling upgrade the door can still open this document at the old address.
export const pageBase = /^\/colab(?:\/|$)/.test(globalThis.location?.pathname ?? '')
  ? '/colab'
  : '/page';
export const pageHome = pageBase + '/';
export const pagePath = (selector: string) =>
  pageHome + (pageBase === '/colab' ? 'p/' : '') + encodeURIComponent(selector);

/**
 * The one rail (spec c5ccd17a): the same items in the same order on every page, whatever module
 * hosts it. A module the composed answer does not describe stays, dimmed, with the reason. Each
 * `label` is the word the module's own description uses, so the pill does not change its width when
 * the answer comes.
 */
const RAIL: readonly { id: string; label: string; icon: ShellIcon; path: string }[] = [
  { id: 'colab', label: 'Work', icon: 'file-text', path: pageHome },
  // Design is Colab's extra module, a peer beside it (#5873).
  { id: 'design', label: 'Design', icon: 'palette', path: pageHome + 'design/' },
  { id: 'remote', label: 'Remote', icon: 'monitor-smartphone', path: '/remote/' },
  { id: 'digest', label: 'Digest', icon: 'chart-column', path: '/digest/' },
];
/**
 * A described module's key (#5819): the extension for its primary, `<extension>:<module>` for an
 * extra, so an extra sits beside its primary. Rail item ids use the same key, except Colab's
 * Design extra, which is the fixed `design` item.
 */
export const shellModuleKey = (module: Pick<ShellModule, 'extension' | 'module'>) =>
  module.module ? `${module.extension}:${module.module}` : module.extension;
/** Served by the TMT host itself, so always reachable from the rail. */
const HOST_SERVED = new Set(['remote', 'digest']);

/**
 * Home, the fixed modules (Colab, Design, Remote, Digest), any other described module in Remote's
 * order, then TMT settings at the bottom. Colab is available
 * when the answer describes it or it hosts the page; without an answer (not paired) it is dimmed.
 * The current item is the host's module, else the longest matching path.
 */
export function shellRail(
  answer: ShellAnswer | undefined,
  place: ShellPlace,
  host?: ShellModule,
): ShellView['rail'] {
  const active = host?.extension;
  const keyOf = shellModuleKey;
  const owner = (id: string) => (id === 'design' ? 'colab' : id.split(':')[0]);
  const described = new Map((answer?.modules ?? []).map((module) => [keyOf(module), module]));
  const primaries = (answer?.modules ?? []).filter((module) => !module.module);
  // The host page's own module is available even when the answer does not describe it.
  const hosted = (id: string) => host?.extension === id;
  const path = place.href.slice(place.origin.length);
  const settings = path === '/settings' || path.startsWith('/settings/');
  const unavailable = answer
    ? 'Not installed on this machine'
    : 'Pair this browser with Remote to open it';
  const modules = [
    ...RAIL.map((fixed) => {
      // Design is Colab's extra module: its own destination and no duplicate attention count.
      // Before Colab describes it, the rail keeps Colab's own Design route.
      if (fixed.id === 'design') {
        const module = described.get('colab:design');
        return {
          id: fixed.id,
          label: module?.rail.label ?? fixed.label,
          icon: module ? moduleIcon(module.rail.icon) : fixed.icon,
          href: module?.rail.path ?? `${place.origin}${fixed.path}`,
          needsYou: undefined,
          available: described.has('colab') || hosted('colab'),
        };
      }
      const module = described.get(fixed.id);
      return {
        id: fixed.id,
        label: module?.rail.label ?? fixed.label,
        icon: module ? moduleIcon(module.rail.icon) : fixed.icon,
        href:
          module?.rail.path ??
          (hosted(fixed.id) ? host!.rail.path : `${place.origin}${fixed.path}`),
        needsYou: module?.needsYou,
        available: Boolean(module) || hosted(fixed.id) || HOST_SERVED.has(fixed.id),
      };
    }),
    ...[...described.values(), ...(host && !described.has(keyOf(host)) ? [host] : [])]
      .filter((module) =>
        module.module
          ? keyOf(module) !== 'colab:design'
          : !RAIL.some((fixed) => fixed.id === module.extension),
      )
      .sort((a, b) => a.rail.order - b.rail.order)
      .map((module) => ({
        id: keyOf(module),
        label: module.rail.label,
        icon: moduleIcon(module.rail.icon),
        href: module.rail.path,
        needsYou: module.module ? undefined : module.needsYou,
        available: true,
      })),
  ];
  const longest = modules
    .filter((module) => module.available && place.href.startsWith(module.href))
    .sort((a, b) => b.href.length - a.href.length)[0]?.id;
  // A host's extra module (Colab's Design) wins within that host by its longer path.
  const matched = longest && owner(longest) === active ? longest : (active ?? longest);
  // Attention counts come from each extension's primary module only.
  const counts = primaries.map((module) => module.needsYou);
  const total =
    answer && counts.every((count) => count !== undefined)
      ? counts.reduce<number>((sum, count) => sum + count!, 0)
      : undefined;
  // A valid claim makes the owner's module row the single way into Home.
  const home = claimedHome(answer);
  const homeOwner =
    home === undefined
      ? undefined
      : primaries.find((module) => module.homePage === home)?.extension;
  const atHome = home !== undefined && place.href.split(/[?#]/)[0] === home;
  // Remote serves plain HTTP to its own machine only. Its network entry has no Home, Remote, Digest
  // or TMT settings, so a browser there is offered none of them (#8762).
  const elsewhere = place.origin.startsWith('https:');
  const offered = elsewhere ? modules.filter((module) => !HOST_SERVED.has(module.id)) : modules;
  const main: ShellItem[] = [
    ...(!homeOwner && !elsewhere
      ? [
          {
            id: 'home',
            label: 'Home',
            icon: 'house' as const,
            href: `${place.origin}/`,
            count: total ? shellCount(total) : undefined,
            current: path === '/' && !active,
          },
        ]
      : []),
    ...offered.map((module) => ({
      id: module.id,
      label: module.label,
      icon: module.icon,
      href: module.id === homeOwner ? home! : module.href,
      count: module.needsYou ? shellCount(module.needsYou) : undefined,
      current: !settings && module.id === (atHome ? homeOwner : matched),
      ...(module.available ? {} : { disabled: true, note: unavailable }),
    })),
  ];
  const bottom: ShellItem[] = elsewhere
    ? []
    : [
        {
          id: 'settings',
          label: 'TMT settings',
          icon: 'settings',
          href: `${place.origin}/settings/`,
          current: settings,
        },
      ];
  return {
    main,
    bottom,
    paired: answer !== undefined,
    ...(homeOwner ? { homeOwner } : {}),
    ...(elsewhere ? { elsewhere } : {}),
    ...(answer?.machineName ? { machineName: answer.machineName } : {}),
  };
}

/** A described module's own menu: entries in order, grouped, then its settings pages. */
export function describedMenu(module: ShellModule, place: ShellPlace): ShellMenu {
  const groups: ShellMenu['groups'] = [];
  for (const entry of module.menu) {
    const last = groups.at(-1);
    const item = {
      id: entry.id,
      label: entry.label,
      href: entry.path,
      count:
        entry.count && entry.count.value > 0
          ? shellCount(entry.count.value, entry.count.kind)
          : undefined,
      current: false,
    };
    if (last && last.label === entry.group) last.items.push(item);
    else groups.push({ label: entry.group, items: [item] });
  }
  if (module.settings.length)
    groups.push({
      items: module.settings.map((page) => ({
        id: page.id,
        label: page.label,
        href: page.path,
        current: false,
      })),
    });
  const items = groups.flatMap((group) => group.items);
  const current = items
    .filter((item) => place.href.startsWith(item.href))
    .sort((a, b) => b.href.length - a.href.length)[0];
  if (current) current.current = true;
  return { title: module.rail.label, groups };
}

const SVG = 'http://www.w3.org/2000/svg';

function icon(document: Document, name: ShellIcon): SVGSVGElement {
  const svg = document.createElementNS(SVG, 'svg');
  svg.setAttribute('class', 'tmt-ui-shell-icon');
  svg.setAttribute('viewBox', '0 0 24 24');
  svg.setAttribute('aria-hidden', 'true');
  for (const [tag, attributes] of shellIconNodes[name]) {
    const node = document.createElementNS(SVG, tag);
    for (const [key, value] of Object.entries(attributes)) node.setAttribute(key, value);
    svg.append(node);
  }
  return svg;
}
function count(document: Document, text: string): HTMLElement {
  const badge = document.createElement('span');
  badge.className = 'tmt-ui-shell-count';
  // The number alone: the colour and the item's accessible name say what it counts.
  badge.textContent = text;
  badge.setAttribute('aria-hidden', 'true');
  return badge;
}

function attention(document: Document): HTMLElement {
  const dot = document.createElement('span');
  dot.className = 'tmt-ui-attention-dot';
  dot.setAttribute('aria-hidden', 'true');
  return dot;
}

/** Explicit nested layer host; omitted for the product's viewport and browser top layer. */
export interface ShellLayerHost {
  root: HTMLElement;
  portal: HTMLElement;
}

export interface ShellControls {
  /** Root-only common bindings; route modules never receive this method. */
  setCommonControls(options: ShellCommonControls | undefined): void;
  /** True while common controls are installed and the shell is not disposed. */
  topBarReady(): boolean;
  setTopBar(): ShellTopBar;
  /** The route owner releases the active action slot and transient common UI. */
  clearTopBar(): void;
  update(view: ShellView): void;
  /** The drawn module menu's geometry; undefined when there is nothing new to keep: none is drawn,
   * the menu is closed, or the rows are the ones measured last (an update
   * that kept every element only changed text and attributes, never a one-line row's height). */
  menuGeometry(): ShellMenuGeometry | undefined;
  dispose(): void;
}

/** Levels of children a menu row may have (#7522): a group's row is depth 0. */
export const MAX_MENU_DEPTH = 4;
/** Rows in one menu, every level, group and the settings row counted. */
export const MAX_MENU_ROWS = 500;

/**
 * Refuses a menu the rail cannot draw as given: rows nested deeper than `MAX_MENU_DEPTH`, more than
 * `MAX_MENU_ROWS` rows, a row inside itself, or two rows with one id path. It throws rather than
 * draw part of the menu.
 */
export function checkShellMenu(menu: ShellMenu): void {
  let rows = 0;
  const parents = new Set<ShellMenuItem>();
  const visit = (items: readonly ShellMenuItem[], depth: number, where: string) => {
    const ids = new Set<string>();
    for (const item of items) {
      const path = `${where}/${item.id}`;
      if (parents.has(item)) throw new Error(`Shell menu: ${path} contains itself`);
      if (ids.has(item.id)) throw new Error(`Shell menu: two rows at ${path}`);
      ids.add(item.id);
      if (++rows > MAX_MENU_ROWS) throw new Error(`Shell menu: more than ${MAX_MENU_ROWS} rows`);
      if (!item.children?.length) continue;
      if (depth >= MAX_MENU_DEPTH)
        throw new Error(`Shell menu: ${path} nests deeper than ${MAX_MENU_DEPTH} levels`);
      parents.add(item);
      visit(item.children, depth + 1, path);
      parents.delete(item);
    }
  };
  menu.groups.forEach((group, index) => visit(group.items, 0, `group ${index}`));
  if (menu.settings) visit([menu.settings], 0, 'settings');
}

/** The row at `path` (ids from a group's row down), or undefined once one is gone. */
function itemAt(
  items: readonly ShellMenuItem[] | undefined,
  path: readonly string[],
): ShellMenuItem | undefined {
  let item: ShellMenuItem | undefined;
  for (const id of path) {
    item = items?.find((entry) => entry.id === id);
    items = item?.children;
  }
  return item;
}

/** Every row below `item`, at any depth. */
function below(item: ShellMenuItem): number {
  return (item.children ?? []).reduce((sum, child) => sum + 1 + below(child), 0);
}

/**
 * The rows of `items` a query keeps: a row whose label contains it (case-insensitive), and every
 * parent of one, each with the kept rows under it.
 */
function kept(
  items: readonly ShellMenuItem[],
  query: string,
): { item: ShellMenuItem; children: ReturnType<typeof kept> }[] {
  return items.flatMap((item) => {
    const children = kept(item.children ?? [], query);
    return children.length || item.label.toLowerCase().includes(query) ? [{ item, children }] : [];
  });
}

/**
 * The one selected row a menu shows: the first current entry, where a current row inside a folded
 * branch selects the nearest folded parent, and an open branch lets its current row show itself.
 */
export function visibleCurrent(menu: ShellMenu | undefined): ShellMenuItem | undefined {
  if (!menu) return undefined;
  const visible = (item: ShellMenuItem): ShellMenuItem | undefined => {
    for (const child of item.children ?? []) {
      const shown = visible(child);
      if (shown) return item.expanded ? shown : item;
    }
    return item.current ? item : undefined;
  };
  for (const item of [
    ...menu.groups.flatMap((group) => group.items),
    ...(menu.settings ? [menu.settings] : []),
  ]) {
    const shown = visible(item);
    if (shown) return shown;
  }
  return undefined;
}

let branchIds = 0;
let menuIds = 0;
/** The menu's theme choices, in the order the control shows them. */
const THEME_CHOICES: readonly { key: ThemeChoice; label: string }[] = [
  { key: 'light', label: 'Light' },
  { key: 'system', label: 'Auto' },
  { key: 'dark', label: 'Dark' },
];

/**
 * Render the navigation into `root`, the `.tmt-ui-shell` element that holds `.tmt-ui-shell-content`
 * with the host's `.tmt-ui-shell-bar` (its one header) and `.tmt-ui-shell-main` (#7026). The bar
 * starts with the `tmt · <module>` pill; it opens the whole menu (search, Home, the modules with the
 * current one's pages nested under it, then TMT settings, the theme and this browser's pairing)
 * over the page, which never moves. A phone's menu fills the window. `select` may take over a plain
 * click on an item (an SPA route or Colab's search); it returns true when it handled the click.
 */
export function mountShell(
  root: HTMLElement,
  view: ShellView,
  select?: (id: string, href: string) => boolean,
  layerHost?: ShellLayerHost,
): ShellControls {
  const document = root.ownerDocument;
  root.classList.add('tmt-ui-shell');
  let latest = view;
  // The one way to the menu at every width (#7026): the bar's first item, `tmt · <module> ▾`, with a
  // dot while this browser is paired. Its name is its text; a phone shows the module alone.
  const open = document.createElement('button');
  open.type = 'button';
  open.className = 'tmt-ui-shell-open';
  open.setAttribute('aria-expanded', 'false');
  const openMark = document.createElement('span');
  openMark.className = 'tmt-ui-shell-open-mark';
  openMark.setAttribute('aria-hidden', 'true');
  openMark.innerHTML = brandMarkSvg({ size: 24 });
  const openWord = document.createElement('span');
  openWord.className = 'tmt-ui-shell-open-word';
  openWord.textContent = 'tmt · ';
  const openModule = document.createElement('span');
  openModule.className = 'tmt-ui-shell-open-module';
  const openMachine = document.createElement('span');
  openMachine.className = 'tmt-ui-shell-brand-machine';
  openMachine.hidden = true;
  // The pill's one mark, always there and always as wide (#9242): the pairing dot, or the working
  // mark while the page's agent works. The page only says so (topbar.ts); its words are spoken.
  const openState = document.createElement('span');
  openState.className = 'tmt-ui-shell-open-state';
  const openDot = document.createElement('span');
  openDot.className = 'tmt-ui-shell-open-dot';
  const openBusy = createBusyMark(document);
  openBusy.setAttribute('aria-hidden', 'true');
  const openAgent = document.createElement('span');
  openAgent.className = 'tmt-ui-visually-hidden';
  openState.append(openDot, openBusy, openAgent);
  open.append(
    openMark,
    openWord,
    openModule,
    openMachine,
    icon(document, 'chevron-down'),
    openState,
  );
  // The menu's head: the TMT mark and wordmark, and its close button.
  const brand = document.createElement('div');
  brand.className = 'tmt-ui-shell-brand';
  brand.innerHTML = brandMarkSvg({ size: 28 });
  const word = document.createElement('span');
  word.className = 'tmt-ui-shell-brand-word';
  word.textContent = 'tmt';
  const machine = document.createElement('span');
  machine.className = 'tmt-ui-shell-brand-machine';
  machine.hidden = true;
  const shut = document.createElement('button');
  shut.type = 'button';
  shut.className = 'tmt-ui-shell-close';
  shut.setAttribute('aria-label', 'Close menu');
  shut.title = 'Close menu';
  shut.append(icon(document, 'panel-left-close'));
  brand.append(word, machine, shut);
  const rail = document.createElement('nav');
  rail.className = 'tmt-ui-rail';
  rail.id = `tmt-ui-shell-menu-${++menuIds}`;
  rail.setAttribute('aria-label', 'TMT');
  open.setAttribute('aria-controls', rail.id);
  const syncRailScroll = () => rail.toggleAttribute('data-scrolled', rail.scrollTop > 0);
  rail.addEventListener('scroll', syncRailScroll, { passive: true });
  const menu = document.createElement('nav');
  menu.className = 'tmt-ui-module-menu';
  root.prepend(open, rail);
  const bar = root.querySelector<HTMLElement>(
    ':scope > .tmt-ui-shell-content > .tmt-ui-shell-bar',
  )!;
  const railSearch = document.createElement('div');
  railSearch.className = 'tmt-ui-rail-search-section';
  // The menu's foot: TMT settings (the bottom list render draws), the theme and the pairing line.
  const foot = document.createElement('div');
  foot.className = 'tmt-ui-rail-foot';
  const scope = layerHost?.root;
  const themeRoot = scope ?? document.documentElement;
  const themes = document.createElement('div');
  themes.className = 'tmt-ui-rail-theme';
  themes.setAttribute('role', 'group');
  themes.setAttribute('aria-label', 'Theme');
  const choice = (): ThemeChoice => {
    const explicit = themeRoot.getAttribute('data-theme');
    return explicit === 'light' || explicit === 'dark' ? explicit : 'system';
  };
  const themeButtons = THEME_CHOICES.map(({ key, label }) => {
    const button = document.createElement('button');
    button.type = 'button';
    button.dataset.choice = key;
    button.textContent = label;
    button.onclick = () => {
      if (scope) applyTheme(key, scope);
      else setStoredTheme(key, document.documentElement);
      syncTheme();
    };
    return button;
  });
  const syncTheme = () => {
    const current = choice();
    for (const button of themeButtons)
      button.setAttribute('aria-pressed', String(button.dataset.choice === current));
  };
  themes.append(...themeButtons);
  syncTheme();
  const observeTheme = new MutationObserver(syncTheme);
  observeTheme.observe(themeRoot, { attributes: true, attributeFilter: ['data-theme'] });
  // This browser's pairing: the owner's answer reached it, or Remote confirmed its live sessions,
  // which it adds once the root installs its controls. It opens Remote.
  const pairing = document.createElement('a');
  pairing.className = 'tmt-ui-rail-pairing';
  const pairingDot = document.createElement('span');
  pairingDot.className = 'tmt-ui-rail-pairing-dot';
  pairingDot.setAttribute('aria-hidden', 'true');
  const pairingText = document.createElement('span');
  pairing.append(pairingDot, pairingText);
  let remote: ShellRemoteStatus | undefined;
  let agentWorks = false;
  const remoteHref = () =>
    remote?.href ?? latest.rail.main.find((item) => item.id === 'remote')?.href ?? '/remote/';
  const syncPairing = () => {
    const paired =
      !latest.rail.ended && (latest.rail.paired === true || remote?.kind === 'confirmed');
    pairing.toggleAttribute('data-paired', paired);
    if (latest.rail.elsewhere) pairing.removeAttribute('href');
    else pairing.href = remoteHref();
    const live = remote?.kind === 'confirmed' ? remote.liveSessions : 0;
    pairingText.textContent = `${paired ? 'Paired' : 'Not paired'}${
      live ? ` · ${live} live ${live === 1 ? 'session' : 'sessions'}` : ''
    }`;
    openDot.toggleAttribute('data-paired', paired);
    // On its own machine the pill keeps saying only that the browser is paired.
    const waiting = paired && latest.rail.elsewhere === true && latest.rail.waiting === true;
    openDot.style.background = waiting ? 'var(--tmt-ui-color-waiting)' : '';
    // A machine that does not answer cannot say that its agent works.
    openState.toggleAttribute('data-working', agentWorks && !waiting);
    open.setAttribute(
      'aria-description',
      waiting ? 'Paired, reconnecting' : paired ? 'Paired' : 'Not paired',
    );
  };
  pairing.onclick = (event) => {
    if (event.button || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    if (!pairing.hasAttribute('href')) return;
    setOpen(false);
    if (select?.('remote', pairing.getAttribute('href')!)) event.preventDefault();
  };
  const topBar = createShellTopBar(
    root,
    bar,
    open,
    railSearch,
    layerHost,
    (status) => {
      remote = status;
      syncPairing();
    },
    () => setOpen(false),
    (working, phrase) => {
      agentWorks = working;
      syncPairing();
      openState.title = phrase ?? '';
      openAgent.textContent = phrase ? ` · ${phrase}` : '';
    },
  );
  bar.after(menu);
  // Publish the physical bar and pill geometry once for all hosted route scrollers.
  const measureChrome = () => {
    const height = bar.offsetHeight;
    // A module's notices row is the bar's last line (topbar.ts): the head row matches the row above.
    let notices = 0;
    for (const row of bar.querySelectorAll<HTMLElement>(':scope > .tmt-ui-shell-notices'))
      notices += row.offsetHeight;
    const bounds = bar.getBoundingClientRect();
    const pill = open.getBoundingClientRect();
    const legacy = !root.hasAttribute('data-topbar') && bar.querySelector('.tmt-ui-header');
    const rtl = getComputedStyle(bar).direction === 'rtl';
    const metrics = {
      '--tmt-ui-shell-bar-height': height || undefined,
      '--tmt-ui-shell-topbar-height': height ? height - notices : undefined,
      '--tmt-ui-shell-open-width': legacy ? open.offsetWidth || undefined : undefined,
      '--tmt-ui-shell-pill-top': pill.width ? pill.top - bounds.top : undefined,
      '--tmt-ui-shell-pill-inline-end': pill.width
        ? rtl
          ? bounds.right - pill.left
          : pill.right - bounds.left
        : undefined,
    };
    for (const [name, value] of Object.entries(metrics)) {
      if (value === undefined) root.style.removeProperty(name);
      else root.style.setProperty(name, `${value}px`);
    }
  };
  const watchChrome =
    typeof ResizeObserver === 'function' ? new ResizeObserver(measureChrome) : undefined;
  watchChrome?.observe(open);
  watchChrome?.observe(bar, { box: 'border-box' });
  const watchBar = new MutationObserver(measureChrome);
  watchBar.observe(bar, { childList: true });
  watchBar.observe(root, { attributes: true, attributeFilter: ['data-topbar'] });
  measureChrome();

  const isOpen = () => root.hasAttribute('data-nav-open');
  function setOpen(shown: boolean) {
    if (shown === isOpen()) return;
    root.toggleAttribute('data-nav-open', shown);
    open.setAttribute('aria-expanded', String(shown));
    if (!shown) hideTip();
  }
  // Opening takes focus to the current item, shown when a keyboard opened it; closing returns it to
  // the pill when it was in the menu, or when a keyboard closed it.
  const show = (shown: boolean, keyboard: boolean) => {
    const returnFocus = !shown && rail.contains(document.activeElement);
    setOpen(shown);
    if (shown)
      (
        rail.querySelector<HTMLElement>('[aria-current="page"]') ??
        rail.querySelector<HTMLElement>('a[href]')
      )?.focus({ focusVisible: keyboard } as FocusOptions);
    else if (returnFocus || keyboard) open.focus({ focusVisible: keyboard } as FocusOptions);
  };
  open.onclick = (event) => show(!isOpen(), event.detail === 0);
  shut.onclick = (event) => show(false, event.detail === 0);
  // Focus moving on to a control outside closes it; focus leaving for nowhere (another window) does
  // not, and neither does focus leaving a scoped stage, whose menu answers only to its own scope.
  // A press outside closes it below.
  rail.addEventListener('focusout', (event) => {
    const next = event.relatedTarget as Node | null;
    if (!isOpen() || !next || rail.contains(next) || open.contains(next)) return;
    if (layerHost && !layerHost.root.contains(next)) return;
    setOpen(false);
  });
  // Unavailable items keep their reason beside the hovered or focused item, in the top layer.
  const tip = document.createElement('div');
  tip.className = 'tmt-ui-rail-tip';
  tip.setAttribute('role', 'tooltip');
  tip.popover = 'manual';
  (layerHost?.portal ?? root).append(tip);
  let release = () => {};
  // The row the tip stands beside, and a row a press is on: a click never pops its tip (#5911).
  let tipAnchor: HTMLElement | undefined;
  let pressed: HTMLElement | undefined;
  const hideTip = () => {
    release();
    tipAnchor = undefined;
    if (tip.matches(':popover-open')) tip.hidePopover();
    if (tip.hasAttribute('data-tmt-ds-open')) {
      tip.hidden = true;
      tip.removeAttribute('data-tmt-ds-open');
    }
  };
  const showTip = (anchor: HTMLElement) => {
    // The menu shows its labels; a row's note (why it is unavailable, its counts) is the tip.
    const text = anchor.dataset.note;
    if (!text) return hideTip();
    release();
    const scope = layerHost?.root;
    release = claimIconActionTooltip(scope ?? document, hideTip);
    tipAnchor = anchor;
    tip.textContent = text;
    if (scope) {
      tip.removeAttribute('popover');
      tip.hidden = false;
      tip.setAttribute('data-tmt-ds-open', '');
    } else {
      if (!tip.hasAttribute('popover')) {
        tip.hidden = false;
        tip.popover = 'manual';
      }
      if (!tip.matches(':popover-open')) tip.showPopover();
    }
    const box = anchor.getBoundingClientRect();
    // The tip stays inside its scope, or the viewport: a full-width phone menu has no room beside
    // its rows (#7522).
    const bounds =
      scope?.getBoundingClientRect() ??
      new DOMRect(
        0,
        0,
        document.documentElement.clientWidth,
        document.documentElement.clientHeight,
      );
    const origin = scope ? (tip.offsetParent?.getBoundingClientRect() ?? bounds) : undefined;
    // The tip's own box, fractions and its gap from the row included, is what must fit.
    const size = tip.getBoundingClientRect();
    const gap = Number.parseFloat(getComputedStyle(tip).marginLeft) || 0;
    const left = Math.max(bounds.left, Math.min(box.right, bounds.right - size.width - gap));
    const top = Math.max(
      bounds.top,
      Math.min(box.top + (box.height - size.height) / 2, bounds.bottom - size.height),
    );
    tip.style.left = `${left - (origin?.left ?? 0)}px`;
    tip.style.top = `${top - (origin?.top ?? 0)}px`;
  };
  // Tips are the rail's, by delegation: a row only names its note, so a row kept across updates
  // keeps working, and the tip follows the pointer or keyboard focus, never a press or a focus
  // the shell restores.
  const noted = (target: EventTarget | null) =>
    target instanceof Element
      ? target.closest<HTMLElement>('[data-note], .tmt-ui-rail-item, .tmt-ui-rail-search')
      : null;
  rail.addEventListener('pointerover', (event) => {
    const anchor = noted(event.target);
    if (anchor && anchor !== tipAnchor && anchor !== pressed) showTip(anchor);
  });
  rail.addEventListener('pointerout', (event) => {
    const from = noted(event.target);
    if (from && from === noted(event.relatedTarget)) return;
    if (from === pressed) pressed = undefined;
    if (from && from === tipAnchor) hideTip();
  });
  rail.addEventListener('pointerdown', (event) => {
    pressed = noted(event.target) ?? undefined;
    hideTip();
  });
  rail.addEventListener('focusin', (event) => {
    const anchor = noted(event.target);
    if (anchor && anchor === event.target && anchor.matches(':focus-visible')) showTip(anchor);
  });
  rail.addEventListener('focusout', (event) => {
    if (noted(event.target) === tipAnchor) hideTip();
  });
  const tipFor = (anchor: HTMLElement, text: string) => {
    anchor.dataset.note = text;
  };
  const close = (event: KeyboardEvent) => {
    if (layerHost && (!(event.target instanceof Node) || !layerHost.root.contains(event.target)))
      return;
    if (event.key !== 'Escape' || !isOpen()) return;
    const inside = rail.contains(document.activeElement) || document.activeElement === open;
    setOpen(false);
    if (inside) open.focus();
  };
  document.addEventListener('keydown', close);
  // A press outside the open menu closes it, as an overlay does; the scrim is outside.
  const outside = (event: PointerEvent) => {
    const target = event.target as Node;
    if (layerHost && !layerHost.root.contains(target)) return;
    if (rail.contains(target) || open.contains(target)) return;
    setOpen(false);
  };
  document.addEventListener('pointerdown', outside);

  // `live` finds a menu row in the latest view: an update may keep the drawn row and replace its
  // model.
  const link = (
    className: string,
    item: ShellItem | ShellMenuItem,
    selected: boolean,
    live?: () => ShellMenuItem | undefined,
  ) => {
    const anchor = document.createElement('a');
    anchor.className = className;
    anchor.href = item.href;
    anchor.dataset.id = item.id;
    if (selected) anchor.setAttribute('aria-current', 'page');
    const disabled = 'disabled' in item && item.disabled;
    if (disabled) anchor.setAttribute('aria-disabled', 'true');
    // The element's own attributes, not this item: an update may keep the row and patch them.
    anchor.onclick = (event) => {
      if (anchor.getAttribute('aria-disabled') === 'true') return event.preventDefault();
      if (event.button || event.shiftKey || event.altKey) return;
      if (event.metaKey || event.ctrlKey) {
        const row = live?.();
        if (!row?.openInTab) return;
        event.preventDefault();
        row.openInTab();
        return;
      }
      setOpen(false);
      if (select?.(anchor.dataset.id!, anchor.getAttribute('href')!)) event.preventDefault();
    };
    return anchor;
  };
  // One child tree serves the wide float and the phone's full menu.
  const menuEntry = (
    className: string,
    item: ShellMenuItem,
    selected: ShellMenuItem | undefined,
    live: () => ShellMenuItem | undefined,
    fallbackIcon?: ShellIcon,
  ) => {
    const anchor = link(className, item, item === selected, live);
    if (item.note) {
      anchor.title = item.note;
      anchor.setAttribute('aria-description', item.note);
    }
    const label = document.createElement('span');
    label.className = 'tmt-ui-module-menu-label';
    label.textContent = item.label;
    if (!item.note) label.title = item.label;
    const mark = item.icon ?? fallbackIcon;
    if (item.leading) {
      const slot = document.createElement('span');
      slot.className = 'tmt-ui-shell-icon';
      slot.style.display = 'inline-grid';
      slot.style.placeItems = 'center';
      slot.setAttribute('aria-hidden', 'true');
      slot.append(item.leading.node.cloneNode(true));
      anchor.append(slot);
    } else if (mark) anchor.append(icon(document, mark));
    anchor.append(label);
    if (item.locked) {
      const lock = document.createElement('span');
      lock.setAttribute('data-menu-lock', '');
      lock.append(icon(document, 'lock'));
      anchor.append(lock);
    }
    if (item.emphasis === 'unread') {
      anchor.dataset.emphasis = 'unread';
      const spoken = document.createElement('span');
      spoken.className = 'tmt-ui-visually-hidden';
      spoken.textContent = ' unread';
      anchor.append(spoken);
    }
    const badges =
      item.badges?.slice(0, 2).map((badge) => Array.from(badge).slice(0, 24).join('')) ?? [];
    const shown = badges.length ? [] : entryCounts(item);
    const total = shown.find((value) => !value.needsYou);
    const waiting = shown.find((value) => value.needsYou);
    if (badges.length || shown.length || item.actions?.length) {
      const counts = document.createElement('span');
      counts.className = 'tmt-ui-shell-counts';
      for (const badge of badges) counts.append(count(document, badge));
      if (waiting) counts.append(attention(document));
      if (total) counts.append(count(document, total.text));
      anchor.append(counts);
    }
    if (item.leading || badges.length || shown.length) {
      const summary = badges.length
        ? badges.join(', ')
        : [
            total && (item.totalLabel ?? `${item.total ?? total.text} total`),
            waiting && `${waiting.text} ${waiting.text === '1' ? 'needs' : 'need'} you`,
          ]
            .filter(Boolean)
            .join(', ');
      const details = [item.leading?.label, summary, item.note].filter(Boolean).join(' · ');
      anchor.setAttribute(
        'aria-label',
        `${item.label}${item.emphasis === 'unread' ? ' unread' : ''} · ${details}`,
      );
      anchor.title = details;
      tipFor(anchor, `${item.label} · ${anchor.title}`);
    }
    return anchor;
  };
  const command = (
    className: string,
    action: ShellMenuAction,
    activate: () => void,
    mark?: ShellIcon,
  ) => {
    const button = document.createElement('button');
    button.type = 'button';
    button.className = className;
    button.title = action.disabledReason ?? action.label;
    button.disabled = action.disabledReason !== undefined;
    if (mark) {
      button.setAttribute('aria-label', action.label);
      button.append(icon(document, mark));
      tipFor(button, action.label);
    } else button.textContent = action.label;
    // Plain DOM listeners: the key turn lasts until the next task (see keyTurn).
    const turn = keyTurn('task');
    const recordKey = (event: KeyboardEvent) => {
      if (
        (event.key === 'Enter' && event.type === 'keydown') ||
        (event.key === ' ' && event.type === 'keyup')
      )
        turn.record(event);
    };
    button.addEventListener('keydown', recordKey);
    button.addEventListener('keyup', recordKey);
    button.onclick = (event) => {
      const admitted = turn.admit(event);
      if (event.defaultPrevented || !admitted || button.disabled) return;
      setOpen(false);
      activate();
    };
    return button;
  };
  const announcement = document.createElement('div');
  announcement.className = 'tmt-ui-visually-hidden';
  announcement.setAttribute('role', 'status');
  announcement.setAttribute('aria-live', 'polite');
  announcement.setAttribute('aria-atomic', 'true');
  let menuInteractions: ShellMenuInteractions[] = [];
  /** Each filtered branch's query, by group index and id path. */
  const filters = new Map<string, string>();
  const interactions = (current: () => ShellMenuGroup | undefined) => {
    const controls = createShellMenuInteractions(
      current,
      (name) => icon(document, name),
      (action) => {
        setOpen(false);
        action.onActivate();
      },
      (message) => {
        announcement.textContent = message;
      },
    );
    menuInteractions.push(controls);
    return controls;
  };
  // A parent row: its link, a disclosure beside it and, while expanded, its children, each of which
  // may be a parent in turn (#7522). `path` is the ids from the group's row down to this one.
  const disclose = (
    row: HTMLLIElement,
    item: ShellMenuItem,
    index: number,
    selected: ShellMenuItem | undefined,
    path: readonly string[] = [item.id],
  ) => {
    const live = () => itemAt(latest.menu?.groups[index]?.items, path);
    const expanded = item.expanded === true;
    row.classList.add('tmt-ui-rail-menu-row');
    row.dataset.disclosure = expanded ? 'open' : 'closed';
    const button = document.createElement('button');
    button.type = 'button';
    button.className = 'tmt-ui-rail-group-action tmt-ui-rail-disclosure';
    button.dataset.railPart = 'disclosure';
    button.setAttribute('aria-expanded', String(expanded));
    button.setAttribute('aria-label', `${expanded ? 'Hide' : 'Show'} ${item.label}`);
    button.append(icon(document, 'chevron-right'));
    // Opening or closing a branch is not navigation: the menu stays open.
    button.onclick = () => live()?.toggle?.();
    row.append(button);
    if (!expanded) return;
    const children = document.createElement('ul');
    children.className = 'tmt-ui-rail-sub-children';
    children.id = `tmt-ui-rail-children-${++branchIds}`;
    children.setAttribute('aria-label', item.label);
    button.setAttribute('aria-controls', children.id);
    // One child row; a parent draws its own branch, or with a query every kept row under it.
    const childRow = (
      child: ShellMenuItem,
      branch: readonly string[],
      found?: ReturnType<typeof kept>,
    ) => {
      const entry = document.createElement('li');
      const link = menuEntry('tmt-ui-module-menu-item tmt-ui-rail-sub-item', child, selected, () =>
        itemAt(latest.menu?.groups[index]?.items, [...branch, child.id]),
      );
      entry.classList.add('tmt-ui-rail-menu-row');
      entry.dataset.menuItem = child.id;
      entry.dataset.menuGroup = String(index);
      link.dataset.railPart = 'link';
      entry.append(link);
      if (child.actions?.length)
        interactions(() => {
          const siblings = itemAt(latest.menu?.groups[index]?.items, branch)?.children;
          return siblings ? { items: [...siblings] } : undefined;
        }).decorate(entry, link, child);
      if (found?.length) {
        const nested = document.createElement('ul');
        nested.className = 'tmt-ui-rail-sub-children';
        nested.setAttribute('aria-label', child.label);
        for (const match of found)
          nested.append(childRow(match.item, [...branch, child.id], match.children));
        entry.append(nested);
      } else if (!found && child.children?.length)
        disclose(entry, child, index, selected, [...branch, child.id]);
      return entry;
    };
    const draw = (query: string) => {
      if (!query) for (const child of item.children!) children.append(childRow(child, path));
      else
        for (const match of kept(item.children!, query))
          children.append(childRow(match.item, path, match.children));
    };
    const filter = item.filter && below(item) >= item.filter.from ? item.filter : undefined;
    if (!filter) {
      draw('');
      row.append(children);
      return;
    }
    // The query is the rail's: it outlives a repaint of the same branch, and a new view redraws it.
    const key = `${index}/${path.join('/')}`;
    const search = document.createElement('li');
    search.className = 'tmt-ui-rail-filter';
    const input = document.createElement('input');
    input.type = 'search';
    input.className = 'tmt-ui-rail-search tmt-ui-rail-filter-input';
    input.placeholder = filter.label;
    input.setAttribute('aria-label', filter.label);
    input.autocomplete = 'off';
    input.spellcheck = false;
    input.dataset.railPart = 'filter';
    input.value = filters.get(key) ?? '';
    const status = document.createElement('span');
    status.className = 'tmt-ui-rail-filter-count';
    status.setAttribute('aria-live', 'polite');
    search.append(input, status);
    const refresh = () => {
      const query = input.value.trim().toLowerCase();
      // The rows go and the field stays: removing it would drop the focus of whoever is typing.
      while (search.nextSibling) search.nextSibling.remove();
      draw(query);
      const shown = children.querySelectorAll('a.tmt-ui-rail-sub-item').length;
      status.textContent = query ? `${shown} of ${below(item)}` : '';
      children.toggleAttribute('data-filtered', Boolean(query));
    };
    input.oninput = () => {
      if (input.value) filters.set(key, input.value);
      else filters.delete(key);
      refresh();
    };
    input.onkeydown = (event) => {
      if (event.key === 'ArrowDown') {
        event.preventDefault();
        children.querySelector<HTMLAnchorElement>('a.tmt-ui-rail-sub-item')?.focus();
      } else if (event.key === 'Escape' && input.value) {
        // A query clears before Escape closes the menu.
        event.stopPropagation();
        input.value = '';
        filters.delete(key);
        refresh();
      }
    };
    children.append(search);
    refresh();
    row.append(children);
  };
  // Up/Down walk the visible rows; Right/Left open, enter, close or leave a branch. Alt+Up/Down
  // stays the reorder request.
  const walk = (list: HTMLUListElement) =>
    list.addEventListener('keydown', (event) => {
      if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
      const row = (event.target as HTMLElement).closest('li');
      const link = row?.querySelector<HTMLAnchorElement>(':scope > a');
      if (!row || !link) return;
      const disclosure = row.querySelector<HTMLButtonElement>(':scope > .tmt-ui-rail-disclosure');
      const open = disclosure?.getAttribute('aria-expanded') === 'true';
      const branch = row.parentElement?.classList.contains('tmt-ui-rail-sub-children')
        ? row.parentElement.parentElement?.querySelector<HTMLAnchorElement>(':scope > a')
        : undefined;
      let next: HTMLElement | null | undefined;
      if (event.key === 'ArrowUp' || event.key === 'ArrowDown') {
        const links = [...list.querySelectorAll<HTMLAnchorElement>('a.tmt-ui-rail-sub-item')];
        next = links[links.indexOf(link) + (event.key === 'ArrowUp' ? -1 : 1)];
        event.preventDefault();
      } else if (
        list.classList.contains('tmt-ui-rail-leading') &&
        (event.key === 'Home' || event.key === 'End')
      ) {
        const links = list.querySelectorAll<HTMLAnchorElement>('a.tmt-ui-rail-sub-item');
        next = links[event.key === 'Home' ? 0 : links.length - 1];
        event.preventDefault();
      } else if (event.key === 'ArrowRight' && disclosure) {
        event.preventDefault();
        if (open) next = row.querySelector<HTMLAnchorElement>(':scope > ul a');
        else disclosure.click();
      } else if (event.key === 'ArrowLeft' && (open || branch)) {
        event.preventDefault();
        if (open) disclosure!.click();
        else next = branch;
      }
      next?.focus();
    });
  const nested = (
    menuView: ShellMenu,
    selected: ShellMenuItem | undefined,
    band: 'nested' | 'leading' | 'all' = 'nested',
  ) => {
    if (menuView.placeholder) return blankMenu(menuView.placeholder);
    const list = document.createElement('ul');
    list.className = 'tmt-ui-rail-sub';
    list.setAttribute('aria-label', menuView.title);
    walk(list);
    menuView.groups.forEach((group, index) => {
      if (band !== 'all' && Boolean(group.leading) !== (band === 'leading')) return;
      const controls =
        group.reorder || group.items.some((item) => item.actions?.length)
          ? interactions(() => latest.menu?.groups[index])
          : undefined;
      let entries = list;
      if (group.label || group.action) {
        const section = document.createElement('li');
        const heading = document.createElement('div');
        heading.className = 'tmt-ui-rail-sub-group';
        const label = document.createElement('span');
        label.textContent = group.label ?? '';
        label.title = group.label ?? '';
        heading.append(label);
        if (group.action)
          heading.append(
            command(
              `tmt-ui-rail-group-action${group.action.icon ? '' : ' tmt-ui-rail-group-text-action'}`,
              group.action,
              () => latest.menu?.groups[index]?.action?.onActivate(),
              group.action.icon,
            ),
          );
        entries = document.createElement('ul');
        entries.className = 'tmt-ui-rail-sub-items';
        if (group.label) entries.setAttribute('aria-label', group.label);
        section.append(heading, entries);
        list.append(section);
      }
      if (group.alert) {
        const row = document.createElement('li');
        row.className = 'tmt-ui-rail-alert';
        row.setAttribute('role', 'alert');
        const message = document.createElement('span');
        message.textContent = group.alert.message;
        row.append(
          message,
          command('tmt-ui-rail-group-action', group.alert.retry, () =>
            latest.menu?.groups[index]?.alert?.retry.onActivate(),
          ),
        );
        entries.append(row);
      }
      for (const item of group.items) {
        const row = document.createElement('li');
        const anchor = menuEntry(
          'tmt-ui-module-menu-item tmt-ui-rail-sub-item',
          item,
          selected,
          () => itemAt(latest.menu?.groups[index]?.items, [item.id]),
          group.fallbackIcon,
        );
        row.dataset.menuItem = item.id;
        row.dataset.menuGroup = String(index);
        anchor.dataset.railPart = 'link';
        row.append(anchor);
        if (item.actions?.length || group.reorder) controls?.decorate(row, anchor, item);
        if (item.children?.length) disclose(row, item, index, selected);
        entries.append(row);
      }
      if (group.add) {
        const row = document.createElement('li');
        const add = command('tmt-ui-rail-sub-item tmt-ui-rail-add', group.add, () =>
          latest.menu?.groups[index]?.add?.onActivate(),
        );
        add.prepend(icon(document, 'plus'));
        row.append(add);
        entries.append(row);
      }
    });
    if (band !== 'leading' && menuView.settings) {
      const row = document.createElement('li');
      row.className = 'tmt-ui-rail-settings';
      const anchor = menuEntry(
        'tmt-ui-module-menu-item tmt-ui-rail-sub-item',
        menuView.settings,
        selected,
        () => latest.menu?.settings,
      );
      row.dataset.menuGroup = 'settings';
      row.append(anchor);
      if (menuView.settings.actions?.length)
        interactions(() =>
          latest.menu?.settings ? { items: [latest.menu.settings] } : undefined,
        ).decorate(row, anchor, menuView.settings);
      list.append(row);
    }
    return list;
  };
  const railList = (
    items: ShellItem[],
    current: ShellItem | undefined,
    selected: ShellMenuItem | undefined,
    extra?: string,
    pages?: ShellMenu,
  ) => {
    const list = document.createElement('ul');
    list.className = extra ? `tmt-ui-rail-items ${extra}` : 'tmt-ui-rail-items';
    for (const item of items) {
      const anchor = link('tmt-ui-rail-item', item, item === current && !selected);
      if (item === current) anchor.dataset.moduleCurrent = '';
      const badge = item.count?.needsYou && item.count.text !== '0' ? item.count : undefined;
      if (badge)
        anchor.setAttribute(
          'aria-label',
          `${item.label}, ${badge.text}${badge.text === '1' ? ' needs you' : ' need you'}`,
        );
      anchor.title = item.note ?? item.label;
      if (item.note && !badge) tipFor(anchor, `${item.label}: ${item.note}`);
      const label = document.createElement('span');
      label.className = 'tmt-ui-rail-label';
      label.textContent = item.label;
      anchor.append(icon(document, item.icon), label);
      if (badge) {
        anchor.append(attention(document));
        tipFor(
          anchor,
          `${item.label}, ${badge.text} ${badge.text === '1' ? 'needs' : 'need'} you${item.note ? `: ${item.note}` : ''}`,
        );
      }
      const row = document.createElement('li');
      row.append(anchor);
      // A module's menu belongs to its module: a claimed Home (#6474) is current on a module's page
      // and shows none of it.
      if (
        item === current &&
        item.id !== 'home' &&
        pages &&
        (pages.placeholder || pages.settings || pages.groups.some((group) => !group.leading))
      )
        row.append(nested(pages, selected));
      list.append(row);
    }
    return list;
  };

  // Hosts repaint on every data refresh. An unchanged view keeps its nodes, and a view with the same
  // rows patches them in place, so a press in progress, hover, keyboard focus and an open tip survive.
  let shown = '';
  let measuredName: string | undefined;
  const render = (next: ShellView) => {
    if (next.menu) checkShellMenu(next.menu);
    latest = next;
    const here = [...next.rail.main, ...next.rail.bottom].find((item) => item.current);
    openModule.textContent = here?.label ?? 'Home';
    const machineName = next.rail.machineName?.trim();
    machine.textContent = machineName ? `· ${machineName}` : '';
    machine.hidden = !machineName;
    openMachine.textContent = machine.textContent;
    openMachine.hidden = !machineName || !next.rail.elsewhere;
    // The page's name needs the room beside it on a phone; the menu's head shows the whole name.
    // While it reconnects a phone's bar says so beside the pill, and this name gives way first. Up
    // to 360px the pill has no module word (colab-header.css), so there is room for both.
    if (!openMachine.hidden)
      openMachine.style.maxWidth = next.rail.waiting
        ? 'min(8ch, max(0px, 100vw - 349px, (360.5px - 100vw) * 999))'
        : '8ch';
    const kept = next.rail.elsewhere && !machineName && !next.rail.ended ? machineWidth() : 0;
    openMachine.style.width = kept ? `${kept}px` : '';
    if (kept) openMachine.hidden = false;
    else if (!openMachine.hidden && !next.rail.waiting && machineName !== measuredName) {
      measuredName = machineName;
      keepMachineWidth(openMachine.getBoundingClientRect().width);
    }
    syncPairing();
    // Callback identity is not view state, but adding/removing a reorder affordance is.
    const key = JSON.stringify(
      [next, next.menu?.groups.map((group) => Boolean(group.reorder))],
      (_key, value: unknown) =>
        value instanceof Element
          ? value.outerHTML
          : value instanceof Node
            ? value.textContent
            : value,
    );
    if (key === shown) return;
    shown = key;
    const focused = rail.contains(document.activeElement)
      ? (document.activeElement as HTMLElement)
      : undefined;
    const owner = focused?.closest<HTMLElement>('[data-menu-item]');
    const focus = owner
      ? {
          id: owner.dataset.menuItem,
          group: owner.dataset.menuGroup,
          part: focused?.dataset.railPart,
        }
      : undefined;
    const previous = menuInteractions;
    menuInteractions = [];
    const current = [...next.rail.main, ...next.rail.bottom].find((item) => item.current);
    const selected = current ? visibleCurrent(next.menu) : undefined;
    const separateMenu = next.rail.homeOwner !== undefined;
    const leading =
      !separateMenu && next.menu?.groups.some((group) => group.leading)
        ? nested(next.menu, selected, 'leading')
        : undefined;
    leading?.classList.add('tmt-ui-rail-items', 'tmt-ui-rail-leading');
    const currentMenu =
      separateMenu && current && next.menu ? nested(next.menu, selected, 'all') : undefined;
    currentMenu?.classList.add('tmt-ui-rail-items', 'tmt-ui-rail-current-menu');
    const pages = separateMenu ? undefined : next.menu;
    const mainList = railList(next.rail.main, current, selected, undefined, pages);
    const bottomList = railList(next.rail.bottom, current, selected, 'tmt-ui-rail-bottom', pages);
    const rootLists = [mainList, ...(currentMenu ? [currentMenu] : [])];
    const lists = [...(leading ? [leading] : []), ...rootLists, bottomList];
    const live = [
      ...rail.querySelectorAll(':scope > ul.tmt-ui-rail-items, :scope > * > ul.tmt-ui-rail-items'),
    ];
    const pairs = lists.flatMap((list, index) => {
      const shown = live[index];
      return shown ? [[shown, list] as const] : [];
    });
    // The same rows, links and controls: move the highlight and update the counts and labels in
    // place (#5911). Rebuilding would drop hover, focus and the open tip on every page change.
    if (
      live.length === lists.length &&
      pairs.length === lists.length &&
      pairs.every(([shown, list]) => sameShape(shown, list))
    ) {
      for (const [shown, list] of pairs) patchShape(shown, list);
      for (const controls of menuInteractions) controls.dispose();
      menuInteractions = previous;
      root.dataset.menu = next.menu ? 'shown' : 'none';
      if (tipAnchor?.isConnected) showTip(tipAnchor);
      return;
    }
    for (const controls of previous) controls.dispose();
    hideTip();
    const railTop = rail.scrollTop;
    foot.replaceChildren(bottomList, themes, pairing);
    rail.replaceChildren(brand, ...(leading ? [leading] : []), railSearch, ...rootLists, foot);
    // Keep the same scroll owner across refreshes; shrinking content clamps its position.
    rail.scrollTop = railTop;
    syncRailScroll();
    root.dataset.menu = next.menu ? 'shown' : 'none';
    menu.replaceChildren();
    if (next.menu?.groups.some((group) => group.reorder)) {
      if (!announcement.isConnected) root.append(announcement);
    } else announcement.remove();
    if (focus) {
      const restored = [...rail.querySelectorAll<HTMLElement>('[data-rail-part]')].find(
        (element) => {
          const row = element.closest<HTMLElement>('[data-menu-item]');
          return (
            row !== null &&
            row.dataset.menuItem === focus.id &&
            row.dataset.menuGroup === focus.group &&
            element.dataset.railPart === focus.part
          );
        },
      );
      if (restored && restored.getClientRects().length) {
        restored.focus({ preventScroll: true });
        restored.scrollIntoView({ block: 'nearest' });
      }
    }
  };
  render(view);
  /** The menu list measured last: an update that keeps it drew the same rows. */
  let measured: Element | undefined;
  return {
    setCommonControls: topBar.setCommonControls,
    topBarReady: topBar.topBarReady,
    setTopBar: topBar.setTopBar,
    clearTopBar: topBar.clear,
    update: render,
    menuGeometry() {
      const list = rail.querySelector(
        'ul.tmt-ui-rail-sub:not([data-placeholder], .tmt-ui-rail-leading)',
      );
      if (!list?.getClientRects().length || list === measured) return undefined;
      measured = list;
      return geometryOf(list);
    },
    dispose() {
      for (const controls of menuInteractions) controls.dispose();
      menuInteractions = [];
      announcement.remove();
      topBar.dispose();
      watchChrome?.disconnect();
      watchBar.disconnect();
      root.style.removeProperty('--tmt-ui-shell-bar-height');
      root.style.removeProperty('--tmt-ui-shell-topbar-height');
      root.style.removeProperty('--tmt-ui-shell-open-width');
      root.style.removeProperty('--tmt-ui-shell-pill-top');
      root.style.removeProperty('--tmt-ui-shell-pill-inline-end');
      document.removeEventListener('keydown', close);
      document.removeEventListener('pointerdown', outside);
      observeTheme.disconnect();
      setOpen(false);
      hideTip();
      open.remove();
      tip.remove();
      rail.removeEventListener('scroll', syncRailScroll);
      rail.remove();
      menu.remove();
    },
  };
}

const units = (pixels: number) => Math.round(pixels * LAYOUT_UNIT);
const tall = (element: Element) => units(element.getBoundingClientRect().height);
/** The drawn menu `list` as `blankMenu` draws it back: its sections, each row's own height (above
 * any children) and depth, and the settings row. Heading-less groups draw their rows straight into
 * the list, so a run of them is one group here; it draws the same. */
function geometryOf(list: Element): ShellMenuGeometry {
  const rows = (items: Iterable<Element>, depth = 0): ShellMenuGeometry['groups'][number]['rows'] =>
    [...items].flatMap((row) => {
      const children = row.querySelector(':scope > .tmt-ui-rail-sub-children');
      if (!children) return [{ height: tall(row), depth }];
      const top =
        children.getBoundingClientRect().top - parseFloat(getComputedStyle(children).marginTop);
      return [
        { height: units(top - row.getBoundingClientRect().top), depth },
        ...rows(children.children, depth + 1),
      ];
    });
  const groups: ShellMenuGeometry['groups'] = [];
  let settings: number | null = null;
  let loose: ShellMenuGeometry['groups'][number] | undefined;
  for (const item of list.children) {
    const heading = item.querySelector(':scope > .tmt-ui-rail-sub-group');
    const entries = item.querySelector(':scope > .tmt-ui-rail-sub-items');
    if (item.classList.contains('tmt-ui-rail-settings')) settings = tall(item);
    else if (heading && entries) {
      loose = undefined;
      groups.push({ head: tall(heading), rows: rows(entries.children) });
    } else {
      if (!loose) groups.push((loose = { head: null, rows: [] }));
      loose.rows.push(...rows([item]));
    }
  }
  return { groups, settings };
}
/** A block exactly `height` layout units tall, padding and border included. */
function sized<K extends 'li' | 'div'>(tag: K, height: number, className?: string) {
  const block = document.createElement(tag);
  if (className) block.className = className;
  block.style.boxSizing = 'border-box';
  block.style.minHeight = '0';
  block.style.height = `${height / LAYOUT_UNIT}px`;
  return block;
}
/** Blank, inert rows of exactly `geometry`, in the real tree's lists so its gaps are the same. */
function blankMenu(geometry: ShellMenuGeometry) {
  const list = document.createElement('ul');
  list.className = 'tmt-ui-rail-sub';
  list.dataset.placeholder = '';
  list.setAttribute('aria-hidden', 'true');
  list.inert = true;
  for (const group of geometry.groups) {
    let entries = list;
    if (group.head !== null) {
      const section = document.createElement('li');
      entries = document.createElement('ul');
      entries.className = 'tmt-ui-rail-sub-items';
      section.append(sized('div', group.head, 'tmt-ui-rail-sub-group'), entries);
      list.append(section);
    }
    // Each row holds the deeper rows that follow it; a row deeper than any open parent joins the
    // deepest one.
    interface Branch {
      height: number;
      children: Branch[];
    }
    const roots: Branch[] = [];
    const open: Branch[] = [];
    for (const { height, depth } of group.rows) {
      const branch: Branch = { height, children: [] };
      open.length = Math.min(depth, open.length);
      (open.at(-1)?.children ?? roots).push(branch);
      open.push(branch);
    }
    const draw = ({ height, children }: Branch): HTMLLIElement => {
      if (!children.length) return sized('li', height);
      const row = document.createElement('li');
      const nested = document.createElement('ul');
      nested.className = 'tmt-ui-rail-sub-children';
      nested.append(...children.map(draw));
      row.append(sized('div', height), nested);
      return row;
    };
    for (const branch of roots) entries.append(draw(branch));
  }
  if (geometry.settings !== null)
    list.append(sized('li', geometry.settings, 'tmt-ui-rail-settings'));
  return list;
}

/** What an update may change on a kept rail node; anything else is a different rail. */
const PATCHED = new Set([
  'aria-current',
  'aria-label',
  'aria-disabled',
  'data-module-current',
  'data-note',
  'data-emphasis',
  'href',
  'title',
]);
/** Build-local names: a kept node keeps its own, which its partner already points at. */
const LOCAL = new Set(['id', 'aria-controls']);
const ownAttributes = (element: Element) =>
  element
    .getAttributeNames()
    .filter((name) => !PATCHED.has(name) && !LOCAL.has(name))
    .map((name) => `${name}=${element.getAttribute(name)}`)
    .join('\n');
/** Whether `next` has the live node's elements, in order, with the same fixed attributes. */
function sameShape(live: Node, next: Node): boolean {
  if (live.nodeType !== next.nodeType || live.childNodes.length !== next.childNodes.length)
    return false;
  if (live instanceof Element && next instanceof Element) {
    if (live.localName !== next.localName || ownAttributes(live) !== ownAttributes(next))
      return false;
  }
  return [...live.childNodes].every((child, index) => sameShape(child, next.childNodes[index]!));
}
/** Brings a same-shape live node to `next`: its changeable attributes and its text. */
function patchShape(live: Node, next: Node) {
  if (live instanceof Element && next instanceof Element) {
    for (const name of PATCHED) {
      const value = next.getAttribute(name);
      if (value === null) live.removeAttribute(name);
      else if (live.getAttribute(name) !== value) live.setAttribute(name, value);
    }
  } else if (live.nodeValue !== next.nodeValue) live.nodeValue = next.nodeValue;
  live.childNodes.forEach((child, index) => patchShape(child, next.childNodes[index]!));
}
