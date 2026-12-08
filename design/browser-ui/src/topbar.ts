import { createIcon } from './glyph.js';
import { createBusyMark } from './static.js';
import type { ShellLayerHost } from './shell.js';

export type ShellRemoteStatus =
  | { kind: 'confirmed'; liveSessions: number; href: string }
  | { kind: 'unconfirmed'; href: string };

/** Root-owned bindings and display data; the leaf performs no product reads. */
export interface ShellCommonControls {
  /** Opens the root's search dialog. A promise that settles when that dialog closes lets the
   * Search buttons report `aria-expanded`; a root that returns nothing leaves the state unset. */
  openSearch(opener: HTMLButtonElement): void | Promise<void>;
  remote: ShellRemoteStatus;
}

export type ShellTopBarSurface = 'standard' | 'flat';

/** Route identity shown inside the shell's existing menu pill. */
export interface ShellPillTitle {
  title: string;
  icon?: string;
  ticket?: string;
  summary?: ShellPillSummary;
}

/** The route owner's agent in the pill (#7157): busy on a request, or idle. Shown at rest and with
 * the route identity; absent when its activity is unknown. */
export interface ShellPillAgent {
  name: string;
  /** Remote's activity state of the agent's row. */
  state: 'working' | 'idle' | 'unknown' | 'ended';
}

/** How the pill speaks each agent state, and its mark's colour and shape. Idle is a quiet dot (green
 * stays the pill's own pairing dot), and an ended agent is offline: a dimmed ring, like the CLI's ○. */
const pillAgentStates = {
  working: { phrase: 'is working', tone: 'working', shape: 'dot' },
  idle: { phrase: 'is idle', tone: 'muted', shape: 'dot' },
  unknown: { phrase: 'is in an unknown state', tone: 'waiting', shape: 'dot' },
  ended: { phrase: 'is offline', tone: 'muted', shape: 'ring' },
} as const;

export interface ShellPillSummary {
  status?: { label: string; tone: 'blocked' | 'working' | 'waiting' | 'muted' };
  progress?: { done: number; total: number };
}

/** Route-owned presentation slots, never the common-control owner. */
export interface ShellTopBar {
  readonly title: HTMLElement;
  readonly actions: HTMLElement;
  readonly status: HTMLElement;
  /** Optional for host bundles which predate the flat surface. */
  setSurface?(surface?: ShellTopBarSurface): void;
  /** Optional for host bundles which predate the pill identity. */
  setPillTitle?(identity?: ShellPillTitle): void;
  /** Optional for host bundles which predate the pill's agent state. */
  setPillAgent?(agent?: ShellPillAgent): void;
}

const NOTICES = 'tmt-ui-shell-notices';
/**
 * A notices row for the module showing in `bar`: the bar's last line, under its header, for what
 * the module says above its page (an updated build, a refused pin). The bar's height includes it,
 * so a notice moves the page down; empty, the row has no box (shell.css). The row is one of the
 * module's bar nodes: the shell keeps it when it redraws the header, the host holds it aside with
 * a suspended module's nodes, and whoever asked for it removes it.
 */
export function shellNoticeRow(bar: HTMLElement): HTMLElement {
  const row = bar.ownerDocument.createElement('div');
  row.className = NOTICES;
  bar.append(row);
  return row;
}

/** Internal renderer shared by native and React shells. */
export function createShellTopBar(
  root: HTMLElement,
  bar: Element,
  navigation: HTMLButtonElement,
  railSearch?: HTMLElement,
  layerHost?: ShellLayerHost,
  /** Receives Remote's status while the root's controls are installed, for the menu's pairing
   * line (#7026); undefined once they are removed. */
  onRemote?: (status: ShellRemoteStatus | undefined) => void,
  /** Closes the menu as search opens, from its field or the shortcut (#7026). */
  beforeSearch?: () => void,
) {
  const document = root.ownerDocument;
  const view = document.defaultView!;
  let options: ShellCommonControls | undefined;
  let disposed = false;
  let active: { slot: ShellTopBar; dispose(): void } | undefined;
  const validate = (next: ShellCommonControls) => {
    const remote = next.remote;
    if (
      remote.kind === 'confirmed' &&
      (!Number.isSafeInteger(remote.liveSessions) || remote.liveSessions < 0)
    )
      throw new Error('Remote live-session count must be a non-negative integer');
  };
  const clear = () => {
    active?.dispose();
    active = undefined;
  };
  const shortcutKeys = () => /Mac|iPhone|iPad|iPod/.test(view.navigator.platform);
  // The menu's Search field is drawn whenever the root's controls are installed, whatever module
  // shows and whether or not it has adopted the bar, so it never arrives after first paint (#6750);
  // the app installs them in the same task as its first route. A host without controls draws no
  // field, never a dead one. A mounted bar routes it through its own opener, else the root's. The
  // menu closes as the search dialog takes focus, so the pill is the opener focus returns to.
  let openFromRail: (opener: HTMLButtonElement) => void = (opener) => {
    if (!options) return;
    beforeSearch?.();
    void options.openSearch(opener);
  };
  const sidebarSearch = railSearch && document.createElement('button');
  if (railSearch && sidebarSearch) {
    const command = shortcutKeys();
    sidebarSearch.type = 'button';
    sidebarSearch.className = 'tmt-ui-rail-search';
    sidebarSearch.setAttribute('aria-label', 'Search TMT');
    sidebarSearch.setAttribute('aria-haspopup', 'dialog');
    sidebarSearch.setAttribute('aria-keyshortcuts', command ? 'Meta+K' : 'Control+K');
    const sidebarLabel = document.createElement('span');
    sidebarLabel.className = 'tmt-ui-rail-label';
    sidebarLabel.textContent = 'Search pages and commands';
    const sidebarHint = document.createElement('kbd');
    sidebarHint.textContent = command ? '⌘K' : 'Ctrl K';
    sidebarSearch.append(createIcon('search', document), sidebarLabel, sidebarHint);
    sidebarSearch.onclick = (event) => {
      if (event.isTrusted) openFromRail(navigation);
    };
  }
  function mount() {
    const header = document.createElement('header');
    header.className = 'tmt-ui-topbar';
    header.setAttribute('aria-label', 'TMT');
    const left = document.createElement('div');
    left.className = 'tmt-ui-topbar-navigation';
    const title = document.createElement('div');
    title.className = 'tmt-ui-topbar-title';
    left.append(navigation, title);
    const pill = document.createElement('span');
    pill.className = 'tmt-ui-shell-pill-identity';
    const icon = document.createElement('span');
    icon.className = 'tmt-ui-shell-pill-icon';
    icon.setAttribute('aria-hidden', 'true');
    const ticket = document.createElement('span');
    ticket.className = 'tmt-ui-shell-pill-ticket';
    const pillTitle = document.createElement('span');
    pillTitle.className = 'tmt-ui-shell-pill-title';
    const summary = document.createElement('span');
    summary.className = 'tmt-ui-shell-pill-summary';
    summary.setAttribute('aria-hidden', 'true');
    const dot = document.createElement('span');
    dot.className = 'tmt-ui-state-mark';
    dot.dataset.shape = 'dot';
    const status = document.createElement('span');
    status.className = 'tmt-ui-shell-pill-status';
    const count = document.createElement('span');
    count.className = 'tmt-ui-shell-pill-count';
    const meter = document.createElement('span');
    meter.className = 'tmt-ui-shell-pill-meter';
    const fill = document.createElement('span');
    meter.append(fill);
    summary.append(dot, status, count, meter);
    pill.append(icon, ticket, pillTitle, summary);
    const openerLabel = navigation.getAttribute('aria-label');
    // The owner agent's state (#7157, Ben): a small spinner while it works, else a coloured dot (a
    // ring once offline), with no visible word; it is spoken as `<name> is working` and shown in the
    // mark's title.
    const agentMark = document.createElement('span');
    agentMark.className = 'tmt-ui-shell-pill-agent';
    const agentDot = document.createElement('span');
    agentDot.className = 'tmt-ui-state-mark';
    agentDot.dataset.shape = 'dot';
    agentDot.setAttribute('aria-hidden', 'true');
    const agentSpinner = createBusyMark(document);
    agentSpinner.setAttribute('aria-hidden', 'true');
    const agentSpoken = document.createElement('span');
    agentSpoken.className = 'tmt-ui-visually-hidden';
    agentMark.append(agentDot, agentSpinner, agentSpoken);
    let identityLabel: string | undefined;
    let agentPhrase: string | undefined;
    // A joined identity, or the opener's own label, names the pill and the agent's state follows;
    // otherwise the pill's content names it, the spoken state included.
    const relabel = () => {
      const base = identityLabel ?? openerLabel;
      if (base === null) navigation.removeAttribute('aria-label');
      else navigation.setAttribute('aria-label', [base, agentPhrase].filter(Boolean).join(' · '));
    };
    const setPillAgent = (agent?: ShellPillAgent) => {
      if (header.parentNode !== bar) return;
      if (!agent) {
        agentMark.remove();
        agentPhrase = undefined;
      } else {
        const { phrase, tone, shape } = pillAgentStates[agent.state];
        agentMark.dataset.state = agent.state;
        agentDot.dataset.tone = tone;
        agentDot.dataset.shape = shape;
        agentPhrase = `${agent.name} ${phrase}`;
        agentMark.title = agentPhrase;
        agentSpoken.textContent = ` · ${agentPhrase}`;
        if (agentMark.parentNode !== navigation) navigation.append(agentMark);
      }
      relabel();
    };
    const setPillTitle = (identity?: ShellPillTitle) => {
      if (header.parentNode !== bar) return;
      if (identity && title.contains(document.activeElement))
        navigation.focus({ preventScroll: true });
      header.toggleAttribute('data-pill-title', !!identity);
      title.hidden = !!identity;
      if (identity) {
        icon.hidden = !identity.icon;
        icon.textContent = identity.icon ?? '';
        ticket.hidden = !identity.ticket;
        ticket.textContent = identity.ticket ?? '';
        pillTitle.textContent = identity.title;
        pillTitle.title = identity.title;
        const state = identity.summary?.status;
        const progress = identity.summary?.progress;
        const hasProgress =
          !!progress &&
          Number.isFinite(progress.done) &&
          Number.isFinite(progress.total) &&
          progress.total > 0;
        summary.hidden = !state && !hasProgress;
        dot.hidden = !state;
        dot.dataset.tone = state?.tone ?? 'muted';
        status.hidden = !state;
        status.textContent = state?.label ?? '';
        count.hidden = !hasProgress;
        count.textContent = hasProgress ? `${progress.done}/${progress.total}` : '';
        meter.hidden = !hasProgress;
        fill.style.width = hasProgress
          ? `${Math.max(0, Math.min(100, (progress.done / progress.total) * 100))}%`
          : '0%';
        if (pill.parentNode !== navigation)
          navigation.insertBefore(pill, agentMark.parentNode === navigation ? agentMark : null);
        identityLabel = [
          'TMT menu',
          identity.ticket,
          identity.title,
          state?.label,
          count.textContent,
        ]
          .filter(Boolean)
          .join(' · ');
      } else {
        pill.remove();
        identityLabel = undefined;
      }
      relabel();
    };
    const right = document.createElement('div');
    right.className = 'tmt-ui-topbar-controls';
    const statusSlot = document.createElement('div');
    statusSlot.className = 'tmt-ui-topbar-status';
    const actions = document.createElement('div');
    actions.className = 'tmt-ui-topbar-actions';
    // Search, the theme and Remote's status live in the menu (#7026); the bar keeps the route's own.
    right.append(statusSlot, actions);
    header.append(left, right);
    const scope = layerHost?.root;
    // The root owns the dialog; the leaf mirrors its open state while the root's promise is pending.
    // The menu closes as the dialog takes focus, so focus comes back to the pill that opened it.
    let searchRound = 0;
    const searchExpanded = (open: boolean | undefined) => {
      if (!sidebarSearch) return;
      if (open === undefined) sidebarSearch.removeAttribute('aria-expanded');
      else sidebarSearch.setAttribute('aria-expanded', String(open));
    };
    const openSearch = () => {
      beforeSearch?.();
      const closed = options!.openSearch(navigation);
      // A root that opened nothing new (for example, its dialog is already open) changes nothing.
      if (!closed) return;
      const round = ++searchRound;
      searchExpanded(true);
      const settle = () => {
        if (round === searchRound) searchExpanded(false);
      };
      closed.then(settle, settle);
    };
    const openFromRoot = openFromRail;
    openFromRail = openSearch;
    const shortcut = (event: KeyboardEvent) => {
      const command = shortcutKeys();
      if (
        !event.isTrusted ||
        (scope && (!(event.target instanceof Node) || !scope.contains(event.target))) ||
        event.defaultPrevented ||
        event.repeat ||
        event.isComposing ||
        event.keyCode === 229 ||
        event.key.toLowerCase() !== 'k' ||
        event.altKey ||
        event.shiftKey ||
        (command ? !event.metaKey || event.ctrlKey : !event.ctrlKey || event.metaKey)
      )
        return;
      const editing = event
        .composedPath()
        .some(
          (node) =>
            node instanceof view.HTMLElement &&
            (node.isContentEditable ||
              node.closest('input,textarea,select,[role="textbox"],[role="combobox"]')),
        );
      if (editing) return;
      event.preventDefault();
      openSearch();
    };
    document.addEventListener('keydown', shortcut);
    root.dataset.topbar = '';
    // A module's notices row stays through the redraw, after the header.
    bar.replaceChildren(header, ...bar.querySelectorAll(`:scope > .${NOTICES}`));
    return {
      slot: {
        title,
        actions,
        status: statusSlot,
        setPillTitle,
        setPillAgent,
        setSurface(surface?: ShellTopBarSurface) {
          if (header.parentNode !== bar) return;
          if (surface === 'flat') {
            bar.setAttribute('data-flat-topbar', surface);
          } else {
            bar.removeAttribute('data-flat-topbar');
          }
        },
      },
      dispose() {
        setPillTitle();
        setPillAgent();
        bar.removeAttribute('data-flat-topbar');
        searchRound += 1;
        searchExpanded(undefined);
        document.removeEventListener('keydown', shortcut);
        openFromRail = openFromRoot;
        root.prepend(navigation);
        delete root.dataset.topbar;
        header.remove();
      },
    };
  }
  return {
    setCommonControls(next: ShellCommonControls | undefined) {
      if (disposed) return;
      if (next) validate(next);
      options = next;
      if (!next) clear();
      onRemote?.(next?.remote);
      // Kept in place while installed, so a focused row keeps its focus across updates.
      if (!next) railSearch?.replaceChildren();
      else if (sidebarSearch && sidebarSearch.parentNode !== railSearch)
        railSearch!.replaceChildren(sidebarSearch);
    },
    topBarReady: () => !disposed && options !== undefined,
    setTopBar(): ShellTopBar {
      if (disposed) throw new Error('The shell has been disposed');
      if (!options)
        throw new Error('The root must install common controls before adopting the top bar');
      active ??= mount();
      return active.slot;
    },
    clear,
    dispose() {
      if (disposed) return;
      disposed = true;
      clear();
      options = undefined;
      railSearch?.replaceChildren();
    },
  };
}
