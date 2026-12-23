import { useDsScope } from '../src/ui/theme.js';
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from 'react';
import {
  BrowserAction,
  BrowserIconAction,
  BrowserDialog,
  BrowserField,
  BrowserShell,
  BrowserTopBar,
  BrowserTopBarLead,
  useTopBarReady,
} from '../src/react.js';
import {
  mountShell,
  type ShellCommonControls,
  type ShellControls,
  type ShellView,
  type ShellTopBar,
  type ShellTopBarSurface,
} from '../src/shell.js';
import { startShellHost, type ShellHost, type ShellRoute } from '../src/shell-host.js';

const rootNote =
  'Search is first in the rail; on phones its icon sits beside navigation. Gallery root bindings only; product search remains in its owning adoption.';

// Route-owned sample identities from the approved #5629 mocks, not adopted product routes.
const identities: Record<
  string,
  { prefix?: string; current: string; chips?: boolean; author?: string; tabs?: boolean }
> = {
  home: { current: 'Home' },
  'colab-list': { prefix: 'Colab / ', current: 'pm' },
  'colab-page': {
    prefix: 'Spec / ',
    current: 'Night design: editor hints and history cleanup',
    chips: true,
    author: 'by Ben',
  },
  'colab-settings': { prefix: 'Colab / ', current: 'Settings' },
  remote: { current: 'Remote' },
  'remote-members': { prefix: 'Remote / This machine / ', current: 'Members' },
  digest: { current: 'Digest' },
  settings: { prefix: 'TMT settings / ', current: 'General' },
  reader: { prefix: 'tmt / ', current: 'Weekly plan', author: 'by Ben' },
  pair: { current: 'tmt' },
  'open-pages': { current: '', tabs: true },
};
type Identity = (typeof identities)[string];
const defaultIdentity = { current: 'Shared top bar' };
function TitleContent({ identity }: { identity: Identity }) {
  return (
    <>
      <h1>
        {identity.prefix && <span className="tmt-ui-topbar-title-prefix">{identity.prefix}</span>}
        <span className="tmt-ui-topbar-title-current">{identity.current}</span>
      </h1>
      {(identity.chips || identity.author) && (
        <div className="tmt-ui-topbar-title-chips">
          {identity.chips && (
            <>
              <span className="tmt-ui-chip">night-shift</span>
              <span className="tmt-ui-chip">spec</span>
              <BrowserIconAction
                type="button"
                variant="text"
                label="Add project"
                icon={<span aria-hidden="true">+</span>}
                onActivate={() => {}}
              />
              <BrowserIconAction
                type="button"
                variant="text"
                label="Pin page"
                icon={<span aria-hidden="true">⌖</span>}
                onActivate={() => {}}
              />
            </>
          )}
          {identity.author && <span className="tmt-ui-caption">{identity.author}</span>}
        </div>
      )}
    </>
  );
}

const destinations = [
  ['home', 'Home'],
  ['colab', 'Colab pages'],
  ['projects', 'Colab projects'],
  ['remote', 'Remote'],
  ['devices', 'Remote devices'],
  ['remote-settings', 'Remote settings'],
  ['digest', 'Digest'],
  ['settings', 'TMT settings'],
] as const;
const view: ShellView = {
  rail: {
    paired: true,
    main: [
      { id: 'home', label: 'Home', icon: 'house', href: '/', current: true },
      { id: 'colab', label: 'Colab', icon: 'file-text', href: '/colab/', current: false },
      {
        id: 'remote',
        label: 'Remote',
        icon: 'monitor-smartphone',
        href: '/remote/',
        current: false,
      },
      { id: 'digest', label: 'Digest', icon: 'chart-column', href: '/digest/', current: false },
    ],
    bottom: [
      {
        id: 'settings',
        label: 'TMT settings',
        icon: 'settings',
        href: '/settings/',
        current: false,
      },
    ],
  },
};

/** The gallery adopts only when its root has installed the common controls. */
function ReadyTopBar({
  actions,
  identity,
  surface,
}: {
  actions: ReactNode;
  identity: Identity;
  surface?: ShellTopBarSurface;
}) {
  return useTopBarReady() ? (
    <>
      {identity.tabs && (
        <BrowserTopBarLead>
          <span className="tmt-ui-chip">Release plan</span>
        </BrowserTopBarLead>
      )}
      <BrowserTopBar
        surface={surface}
        title={identity.tabs ? undefined : <TitleContent identity={identity} />}
        status={<span>Live</span>}
        actions={actions}
      />
    </>
  ) : null;
}

function NativeTopBar({
  common,
  hosted,
  activate,
  owner,
  gate,
  didMount,
  identity,
}: {
  common: ShellCommonControls;
  hosted: boolean;
  activate(): void;
  owner: RefObject<ShellControls | ShellHost | null>;
  gate?: Promise<void>;
  didMount(): void;
  identity: Identity;
}) {
  const root = useRef<HTMLDivElement>(null);
  const scope = useDsScope();
  const scopeRoot = scope?.root;
  const scopePortal = scope?.portal;
  const scoped = scope !== undefined;
  const latest = useRef({ common, activate, didMount });
  latest.current = { common, activate, didMount };
  useLayoutEffect(() => {
    if (scoped && (!scopeRoot || !scopePortal)) return;
    const layerHost =
      scopeRoot && scopePortal ? { root: scopeRoot, portal: scopePortal } : undefined;
    const node = root.current!;
    const main = node.querySelector<HTMLElement>('.tmt-ui-shell-main')!;
    const fill = (slot: ShellTopBar, title: string) => {
      slot.status.textContent = 'Live';
      latest.current.didMount();
      const heading = document.createElement('h1');
      const selected: Identity = title === 'Shared top bar' ? identity : { current: title };
      if (selected.prefix) {
        const prefix = document.createElement('span');
        prefix.className = 'tmt-ui-topbar-title-prefix';
        prefix.textContent = selected.prefix;
        heading.append(prefix);
      }
      const current = document.createElement('span');
      current.className = 'tmt-ui-topbar-title-current';
      current.textContent = selected.current;
      heading.append(current);
      heading.tabIndex = -1;
      const note = document.createElement('p');
      note.textContent = rootNote;
      slot.title.replaceChildren(heading);
      if (selected.chips || selected.author) {
        const chips = document.createElement('div');
        chips.className = 'tmt-ui-topbar-title-chips';
        if (selected.chips) {
          for (const label of ['night-shift', 'spec']) {
            const chip = document.createElement('span');
            chip.className = 'tmt-ui-chip';
            chip.textContent = label;
            chips.append(chip);
          }
          for (const [label, text] of [
            ['Add project', '+'],
            ['Pin page', '⌖'],
          ]) {
            const button = document.createElement('button');
            button.type = 'button';
            button.className = 'tmt-ui-action';
            button.dataset.variant = 'text';
            button.setAttribute('aria-label', label);
            button.textContent = text;
            chips.append(button);
          }
        }
        if (selected.author) {
          const author = document.createElement('span');
          author.className = 'tmt-ui-caption';
          author.textContent = selected.author;
          chips.append(author);
        }
        slot.title.append(chips);
      }
      main.replaceChildren(note);
      heading.focus();
      const action = document.createElement('button');
      action.type = 'button';
      action.className = 'tmt-ui-action tmt-ui-icon-action-control';
      action.dataset.variant = 'text';
      action.setAttribute('aria-label', 'Module action');
      action.textContent = '⋯';
      action.onclick = (event) => {
        if (event.isTrusted) latest.current.activate();
      };
      slot.actions.append(action);
    };
    if (hosted) {
      const route = (id: string, label: string, path: string): ShellRoute => ({
        id,
        rail: id,
        paths: [path],
        quiet: true,
        load: async () => {
          await gate;
          return {
            mount(slot) {
              fill(slot.setTopBar(), label);
            },
          };
        },
      });
      const routes = destinations.map(([id, label]) => route(id, label, `/topbar-${id}/`));
      routes.push(route('home', 'Shared top bar', '/'));
      const host = startShellHost(node, routes, { layerHost });
      host.setCommonControls(latest.current.common);
      owner.current = host;
    } else {
      const controls = mountShell(node, view, () => true, layerHost);
      controls.setCommonControls(latest.current.common);
      fill(controls.setTopBar(), 'Shared top bar');
      owner.current = controls;
    }
    return () => {
      owner.current?.dispose();
      owner.current = null;
    };
  }, [hosted, owner, gate, identity, scopeRoot, scopePortal, scoped]);
  useLayoutEffect(() => owner.current?.setCommonControls(common), [common, owner]);
  // Only the scaffold belongs to React. Its contents belong to the actual native host.
  return (
    <div ref={root} className="tmt-ui-shell" data-native-topbar>
      <div className="tmt-ui-shell-content">
        <div className="tmt-ui-shell-bar" />
        <div className="tmt-ui-shell-main tmt-ui-page" />
      </div>
    </div>
  );
}

function deferredLoad() {
  let release!: () => void;
  const promise = new Promise<void>((resolve) => {
    release = resolve;
  });
  return { promise, release };
}

/** The real public root bindings, renderer and adapter; the search callback is a gallery fixture. */
export function TopBarFrame({ params }: { params: URLSearchParams }) {
  const renderer = params.get('renderer') ?? 'react';
  const identity = identities[params.get('identity') ?? ''] ?? defaultIdentity;
  const [status, setStatus] = useState<ShellCommonControls['remote']>({
    kind: 'confirmed',
    liveSessions: 6,
    href: '/settings',
  });
  const [search, setSearch] = useState(false);
  const [query, setQuery] = useState('');
  const [selected, setSelected] = useState('none');
  const [actions, setActions] = useState(0);
  const [shown, setShown] = useState(true);
  const [restoreSearchFocus, setRestoreSearchFocus] = useState(true);
  const [searchRequests, setSearchRequests] = useState(0);
  const [moduleMounts, setModuleMounts] = useState(0);
  const delayed = params.get('delay') === 'true';
  const gate = useMemo(() => (delayed ? deferredLoad() : undefined), [delayed]);
  const native = useRef<ShellControls | ShellHost | null>(null);
  const opener = useRef<HTMLButtonElement | null>(null);
  // The root reports when its dialog closes, so the bar's Search buttons mirror aria-expanded.
  const closed = useRef<(() => void) | undefined>(undefined);
  const openSearch = useCallback((control: HTMLButtonElement) => {
    opener.current = control;
    control.focus();
    setRestoreSearchFocus(true);
    setSearchRequests((value) => value + 1);
    setSearch(true);
    closed.current?.();
    return new Promise<void>((resolve) => {
      closed.current = resolve;
    });
  }, []);
  useEffect(() => {
    if (search) return;
    closed.current?.();
    closed.current = undefined;
  }, [search]);
  useLayoutEffect(() => {
    const status = (event: Event) => {
      const value = (event as CustomEvent<string>).detail;
      setStatus(
        value === 'unknown'
          ? { kind: 'unconfirmed', href: '/settings' }
          : {
              kind: 'confirmed',
              liveSessions: value === 'zero' ? 0 : 6,
              href: '/settings',
            },
      );
    };
    const hide = () => setShown(false);
    const release = () => gate?.release();
    window.addEventListener('topbar-fixture-status', status);
    window.addEventListener('topbar-fixture-hide', hide);
    window.addEventListener('topbar-fixture-release', release);
    return () => {
      window.removeEventListener('topbar-fixture-status', status);
      window.removeEventListener('topbar-fixture-hide', hide);
      window.removeEventListener('topbar-fixture-release', release);
    };
  }, [gate]);
  const common = useMemo(() => ({ openSearch, remote: status }), [openSearch, status]);
  const activate = () => setActions((n) => n + 1);
  return (
    <>
      {shown &&
        (renderer === 'react' ? (
          <BrowserShell view={view} commonControls={common} select={() => true}>
            <ReadyTopBar
              surface={params.get('surface') === 'flat' ? 'flat' : undefined}
              identity={identity}
              actions={
                <BrowserIconAction
                  type="button"
                  variant="text"
                  label="Module action"
                  icon={<span aria-hidden="true">⋯</span>}
                  onActivate={activate}
                />
              }
            />
            <div className="tmt-ui-page">
              <p>{rootNote}</p>
            </div>
          </BrowserShell>
        ) : (
          <NativeTopBar
            common={common}
            identity={identity}
            hosted={renderer === 'hosted'}
            activate={activate}
            owner={native}
            gate={gate?.promise}
            didMount={() => setModuleMounts((value) => value + 1)}
          />
        ))}
      <div className="gallery-topbar-fixture-controls">
        <BrowserAction
          type="button"
          variant="secondary"
          label="Six sessions"
          onActivate={() => setStatus({ kind: 'confirmed', liveSessions: 6, href: '/settings' })}
        />
        <BrowserAction
          type="button"
          variant="secondary"
          label="No sessions"
          onActivate={() => setStatus({ kind: 'confirmed', liveSessions: 0, href: '/settings' })}
        />
        <BrowserAction
          type="button"
          variant="secondary"
          label="Unconfirmed sessions"
          onActivate={() => setStatus({ kind: 'unconfirmed', href: '/settings' })}
        />
        <BrowserAction
          type="button"
          variant="secondary"
          label="Toggle shell"
          onActivate={() => setShown((value) => !value)}
        />
        <output data-testid="module-actions">{actions}</output>
        <output data-testid="search-selection">{selected}</output>
        <output data-testid="search-requests">{searchRequests}</output>
        <output data-testid="module-mounts">{moduleMounts}</output>
      </div>
      <BrowserDialog
        open={search}
        title="Search TMT"
        onDismiss={() => setSearch(false)}
        focusFallback={() => opener.current}
        restoreFocus={restoreSearchFocus}
      >
        <p>
          Root opener demonstration, not a second product search. These fixture navigation entries
          need no data reads.
        </p>
        <BrowserField
          controlId="topbar-demo-query"
          label="Search"
          renderControl={(props) => (
            <input {...props} value={query} onChange={(event) => setQuery(event.target.value)} />
          )}
        />
        {destinations
          .filter(([, label]) => label.toLowerCase().includes(query.toLowerCase()))
          .map(([id, label]) => (
            <BrowserAction
              key={id}
              type="button"
              variant="secondary"
              label={label}
              onActivate={() => {
                setSelected(id);
                setSearch(false);
                if (native.current && 'navigate' in native.current) {
                  setRestoreSearchFocus(false);
                  native.current.navigate(`/topbar-${id}/?frame=topbar&renderer=hosted`);
                }
              }}
            />
          ))}
      </BrowserDialog>
    </>
  );
}
