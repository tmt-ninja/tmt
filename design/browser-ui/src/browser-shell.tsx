import {
  createContext,
  useContext,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import {
  mountShell,
  type ShellControls,
  type ShellMenu,
  type ShellView,
  type ShellCommonControls,
  type ShellTopBar,
  type ShellPillAgent,
  type ShellPillTitle,
  type ShellTopBarSurface,
} from './shell.js';
import { createPortal } from 'react-dom';
import type { ShellSlot } from './shell-host.js';
import { shellNoticeRow } from './topbar.js';
import { useDsScope } from './ui/scope.js';

export interface BrowserShellProps {
  view: ShellView;
  /** Take over a plain click on a rail or menu item; return true when handled. */
  select?(id: string, href: string): boolean;
  children: ReactNode;
  /** Root-owned Search opener and admitted Remote display projection. */
  commonControls?: ShellCommonControls;
}

const TopBarReady = createContext<(() => boolean) | null>(null);

/** Read readiness for this render; the root installs controls before mounting its routes. */
export function useTopBarReady(): boolean {
  return useContext(TopBarReady)?.() ?? false;
}

const TopBar = createContext<(() => ShellTopBar) | null>(null);

export interface BrowserTopBarProps {
  /** Flat keeps the normal bar geometry with a transparent surface and no rule. */
  surface?: ShellTopBarSurface;
  pillTitle?: ShellPillTitle;
  /** The route owner's agent state for the pill's mark (#7157), or that it is still being read. */
  pillAgent?: ShellPillAgent | 'reading';
  title?: ReactNode;
  actions?: ReactNode;
  status?: ReactNode;
}

const PARTS = ['title', 'status', 'actions'] as const;
/** A route's own element in each part of the bar. */
const routeParts = () =>
  PARTS.map((name) => {
    const node = document.createElement('div');
    node.className = 'tmt-ui-topbar-route';
    return { name, node };
  });

/** Route presentation portals into the one native shell renderer; common controls stay root-owned.
 *
 * Each route draws into elements of its own, which are in the bar only while the route is on screen
 * (#8815). While a view waits for its data React hides the outermost elements it drew, which are in
 * the page; what the same view drew here would stay, beside the header of the view shown instead.
 * Its layout effects do end then, in the same frame, so they take these elements out. */
export function BrowserTopBar({
  surface,
  pillTitle,
  pillAgent,
  title,
  actions,
  status,
}: BrowserTopBarProps) {
  const adopt = useContext(TopBar);
  const [slot, setSlot] = useState<ShellTopBar | null>(null);
  const [parts] = useState(routeParts);
  useLayoutEffect(() => {
    if (!adopt) throw new Error('BrowserTopBar requires a shell');
    const next = adopt();
    for (const { name, node } of parts) next[name].append(node);
    return () => {
      for (const { node } of parts) node.remove();
    };
  }, [adopt, parts]);
  useLayoutEffect(() => {
    if (!adopt) return;
    const next = adopt();
    next.setSurface?.(surface);
    setSlot(next);
  }, [adopt, surface]);
  const { title: pillName, icon, ticket, summary } = pillTitle ?? {};
  const { label: stateLabel, tone } = summary?.status ?? {};
  const { done, total } = summary?.progress ?? {};
  useLayoutEffect(() => {
    slot?.setPillTitle?.(
      pillName === undefined
        ? undefined
        : {
            title: pillName,
            icon,
            ticket,
            summary: {
              status: stateLabel !== undefined && tone ? { label: stateLabel, tone } : undefined,
              progress: done !== undefined && total !== undefined ? { done, total } : undefined,
            },
          },
    );
  }, [slot, pillName, icon, ticket, stateLabel, tone, done, total]);
  useLayoutEffect(() => () => slot?.setPillTitle?.(), [slot]);
  const reading = pillAgent === 'reading';
  const { name: agentName, state: agentState } = reading || !pillAgent ? {} : pillAgent;
  // Not taken back when the route goes: the next route says its own, and between them nothing blinks
  // (#9242). A host that cannot wait has it taken back, as every route did before (#9299).
  useLayoutEffect(() => {
    if (reading && slot?.awaitPillAgent) return slot.awaitPillAgent();
    slot?.setPillAgent?.(
      agentName === undefined || agentState === undefined
        ? undefined
        : { name: agentName, state: agentState },
    );
  }, [slot, reading, agentName, agentState]);
  useLayoutEffect(
    () => () => {
      if (!slot?.awaitPillAgent) slot?.setPillAgent?.();
    },
    [slot],
  );
  const drawn = { title, status, actions };
  return parts.map(({ name, node }) => createPortal(drawn[name], node, name));
}

/** What the window itself keeps at the start of the bar's title place, such as its document tabs
 * (#8815). It is drawn once: a route that comes, waits or goes neither adds nor redraws it. */
export function BrowserTopBarLead({ children }: { children: ReactNode }) {
  const adopt = useContext(TopBar);
  const [node, setNode] = useState<HTMLElement | null>(null);
  useLayoutEffect(() => {
    if (!adopt) throw new Error('BrowserTopBarLead requires a shell');
    const lead = document.createElement('div');
    lead.className = 'tmt-ui-topbar-lead';
    adopt().title.prepend(lead);
    setNode(lead);
    return () => lead.remove();
  }, [adopt]);
  return node && createPortal(children, node);
}

const ShellBar = createContext<HTMLElement | null>(null);
/** The shell's header slot: a host renders its one header there (a portal), or in place when
 * there is no shell. */
export const useShellBar = () => useContext(ShellBar);

const ShellNotices = createContext<HTMLElement | null>(null);
/** The shell's notices row for this React shell (topbar.ts): made with it and removed with it. */
function useNoticeRow(bar: HTMLElement | null): HTMLElement | null {
  const [row, setRow] = useState<HTMLElement | null>(null);
  useLayoutEffect(() => {
    if (!bar) return;
    const node = shellNoticeRow(bar);
    setRow(node);
    return () => {
      node.remove();
      setRow(null);
    };
  }, [bar]);
  return row;
}

/**
 * A notice above the page: an updated build, a refused action. It draws in the shell's notices
 * row, the bar's last line under its header; the bar grows with it and moves the page down. The
 * row leaves with a suspended module, so a notice never shows on another route. Outside a shell
 * the notice draws in place.
 */
export function BrowserShellNotice({ children }: { children: ReactNode }) {
  const bar = useShellBar();
  const row = useContext(ShellNotices);
  if (row) return createPortal(children, row);
  return bar ? null : children;
}

/** React hosts inside the one TMT web shell; the rail and menu use the shared static renderer. */
export function BrowserShell({ view, select, children, commonControls }: BrowserShellProps) {
  const root = useRef<HTMLDivElement>(null);
  const scope = useDsScope();
  const controls = useRef<ShellControls | null>(null);
  const [mounted, setMounted] = useState(false);
  const [bar, setBar] = useState<HTMLDivElement | null>(null);
  const latest = useRef(select);
  const common = useRef(commonControls);
  common.current = commonControls;
  latest.current = select;
  useLayoutEffect(() => {
    if (scope && (!scope.root || !scope.portal)) return;
    const layerHost =
      scope?.root && scope.portal ? { root: scope.root, portal: scope.portal } : undefined;
    controls.current = mountShell(
      root.current!,
      view,
      (id, href) => Boolean(latest.current?.(id, href)),
      layerHost,
    );
    controls.current.setCommonControls(common.current);
    setMounted(true);
    return () => {
      controls.current?.dispose();
      controls.current = null;
      setMounted(false);
    };
    // The renderer mounts once per layer host; later views go through update below.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [scope?.root, scope?.portal]);
  useLayoutEffect(() => {
    controls.current?.update(view);
  }, [view]);
  useLayoutEffect(() => {
    controls.current?.setCommonControls(commonControls);
  }, [commonControls]);
  const adopt = useMemo(() => () => controls.current!.setTopBar(), []);
  const ready = useMemo(() => () => controls.current?.topBarReady() ?? false, []);
  const notices = useNoticeRow(bar);
  return (
    <div ref={root} className="tmt-ui-shell">
      <div className="tmt-ui-shell-content">
        <div ref={setBar} className="tmt-ui-shell-bar" />
        <div className="tmt-ui-shell-main">
          {/* Children mount once the header slot exists (the same commit, before paint), so a host
              header portals into it from its first mount and is never remounted. */}
          <ShellBar value={bar}>
            <ShellNotices value={notices}>
              <TopBarReady.Provider value={ready}>
                <TopBar.Provider value={adopt}>{bar && mounted ? children : null}</TopBar.Provider>
              </TopBarReady.Provider>
            </ShellNotices>
          </ShellBar>
        </div>
      </div>
    </div>
  );
}

export interface HostedShellProps {
  slot: ShellSlot;
  menu: ShellMenu | undefined;
  select?(id: string, href: string): boolean;
  children: ReactNode;
}

/** A React module inside the one TMT app: the host owns the rail; the module's header portals
 * into the host's slot and its menu goes to the host. */
export function HostedShell({ slot, menu, select, children }: HostedShellProps) {
  const latest = useRef(select);
  latest.current = select;
  useLayoutEffect(() => {
    slot.setMenu(menu, (id, href) => Boolean(latest.current?.(id, href)));
  }, [slot, menu]);
  const notices = useNoticeRow(slot.bar);
  return (
    <ShellBar value={slot.bar}>
      <ShellNotices value={notices}>
        <TopBarReady.Provider value={slot.topBarReady}>
          <TopBar.Provider value={slot.setTopBar}>{children}</TopBar.Provider>
        </TopBarReady.Provider>
      </ShellNotices>
    </ShellBar>
  );
}
