import { createRoot } from 'react-dom/client';
import { flushSync } from 'react-dom';
import {
  BrowserShell,
  BrowserShellNotice,
  BrowserTopBar,
  HostedShell,
  useTopBarReady,
} from '../../src/react.js';
import { mountShell, type ShellCommonControls, type ShellView } from '../../src/shell.js';
import { startShellHost, type ShellSlot, type ShellRoute } from '../../src/shell-host.js';
import '../../generated/static.css';

const common: ShellCommonControls = {
  openSearch() {},
  remote: { kind: 'unconfirmed', href: '/settings' },
};
const view = { rail: { main: [], bottom: [] } };
function scaffold() {
  const root = document.createElement('div');
  root.className = 'tmt-ui-shell';
  root.innerHTML =
    '<div class="tmt-ui-shell-content"><div class="tmt-ui-shell-bar"></div><div class="tmt-ui-shell-main"></div></div>';
  document.body.append(root);
  return root;
}
function refuses(adopt: () => unknown, reason: string) {
  try {
    adopt();
    return false;
  } catch (error) {
    return error instanceof Error && error.message.includes(reason);
  }
}

export function nativeReadiness() {
  const root = scaffold();
  const controls = mountShell(root, view);
  const states: boolean[] = [];
  try {
    states.push(controls.topBarReady());
    // The rail's Search row is drawn as soon as controls are installed, before any bar is adopted,
    // and never without them (#6750).
    const railSearch = () => root.querySelectorAll('nav.tmt-ui-rail .tmt-ui-rail-search').length;
    const railSearchRows = [railSearch()];
    const missingRefused = refuses(controls.setTopBar, 'install common controls');
    controls.setCommonControls(common);
    states.push(controls.topBarReady());
    railSearchRows.push(railSearch());
    // A read does not adopt or change the legacy header.
    const barsBeforeAdoption = root.querySelectorAll('.tmt-ui-topbar').length;
    controls.setTopBar().actions.append(document.createTextNode('Native action'));
    const action = root.querySelector('.tmt-ui-topbar-actions')?.textContent;
    controls.clearTopBar();
    states.push(controls.topBarReady());
    controls.setCommonControls(undefined);
    states.push(controls.topBarReady());
    railSearchRows.push(railSearch());
    const clearedRefused = refuses(controls.setTopBar, 'install common controls');
    controls.setCommonControls(common);
    states.push(controls.topBarReady());
    controls.dispose();
    states.push(controls.topBarReady());
    controls.setCommonControls(common);
    states.push(controls.topBarReady());
    return {
      states,
      railSearchRows,
      barsBeforeAdoption,
      action,
      missingRefused,
      clearedRefused,
      disposedRefused: refuses(controls.setTopBar, 'disposed'),
    };
  } finally {
    controls.dispose();
    root.remove();
  }
}

export async function hostedReadiness() {
  const root = scaffold();
  const original = location.href;
  const slots: ShellSlot[] = [];
  const mounts: Promise<void>[] = [];
  const disposalReadings: boolean[] = [];
  const routes: ShellRoute[] = ['first', 'second'].map((id) => {
    let mounted!: () => void;
    mounts.push(new Promise<void>((resolve) => (mounted = resolve)));
    return {
      id,
      paths: [`/ready-${id}/`],
      rail: 'home',
      quiet: true,
      load: async () => ({
        mount(slot) {
          slots.push(slot);
          mounted();
          return () => {
            if (slot.basePath === '/ready-second/') disposalReadings.push(slot.topBarReady());
          };
        },
      }),
    };
  });
  history.replaceState(null, '', '/ready-first/');
  const host = startShellHost(root, routes);
  const react = createRoot(document.createElement('div'));
  const readings: boolean[] = [];
  function Probe() {
    readings.push(useTopBarReady());
    return null;
  }
  function read(slot: ShellSlot) {
    flushSync(() =>
      react.render(
        <HostedShell slot={slot} menu={undefined}>
          <Probe />
        </HostedShell>,
      ),
    );
  }
  try {
    await mounts[0];
    const first = slots[0]!;
    read(first);
    const before = first.topBarReady();
    host.setCommonControls(common);
    read(first);
    const installed = first.topBarReady();
    first.setTopBar().actions.textContent = 'First action';
    host.navigate('/ready-second/');
    // With controls installed the host draws the shared bar at once, before the module adopts it.
    const barAtFirstPaint = root.querySelectorAll('.tmt-ui-topbar').length;
    await mounts[1];
    const second = slots[1]!;
    const stale = first.topBarReady();
    read(first);
    read(second);
    second.setTopBar().actions.textContent = 'Second action';
    const action = root.querySelector('.tmt-ui-topbar-actions')?.textContent;
    host.setCommonControls(undefined);
    const cleared = second.topBarReady();
    read(second);
    const clearedRefused = refuses(second.setTopBar, 'install common controls');
    host.setCommonControls(common);
    host.dispose();
    const disposed = second.topBarReady();
    read(second);
    return {
      before,
      barAtFirstPaint,
      installed,
      stale,
      cleared,
      disposed,
      readings,
      disposalReadings,
      action,
      clearedRefused,
    };
  } finally {
    flushSync(() => react.unmount());
    host.dispose();
    root.remove();
    history.replaceState(null, '', original);
  }
}

export function reactReadiness() {
  const container = document.createElement('div');
  document.body.append(container);
  const root = createRoot(container);
  const readings: boolean[] = [];
  function Probe() {
    const ready = useTopBarReady();
    readings.push(ready);
    return ready ? <BrowserTopBar actions={<button>React action</button>} /> : <p>Legacy header</p>;
  }
  try {
    flushSync(() => root.render(<Probe />));
    const outside = readings.at(-1);
    flushSync(() =>
      root.render(
        <BrowserShell key="legacy" view={view}>
          <Probe />
        </BrowserShell>,
      ),
    );
    const absent = readings.at(-1);
    const legacy = container.querySelector('p')?.textContent;
    // The root installs common controls before mounting its replacement route.
    flushSync(() =>
      root.render(
        <BrowserShell key="ready" view={view} commonControls={common}>
          <Probe />
        </BrowserShell>,
      ),
    );
    const installed = readings.at(-1);
    const action = container.querySelector('.tmt-ui-topbar-actions button')?.textContent;
    flushSync(() =>
      root.render(
        <BrowserShell key="cleared" view={view}>
          <Probe />
        </BrowserShell>,
      ),
    );
    const cleared = readings.at(-1);
    const barsAfterClear = container.querySelectorAll('.tmt-ui-topbar').length;
    return { outside, absent, legacy, installed, action, cleared, barsAfterClear };
  } finally {
    flushSync(() => root.unmount());
    container.remove();
  }
}

export function leadingMenuFocusDuringRefresh() {
  const root = scaffold();
  const makeView = (locked: boolean): ShellView => ({
    rail: {
      main: [
        {
          id: 'remote',
          label: 'Remote',
          icon: 'monitor-smartphone',
          href: '/remote/',
          current: true,
        },
      ],
      bottom: [],
    },
    menu: {
      title: 'Remote',
      groups: [
        {
          label: 'This Remote',
          leading: true,
          items: [
            { id: 'invites', label: 'Invites', href: '/remote/invites', current: false, locked },
            { id: 'settings', label: 'Settings', href: '/remote/settings', current: true },
          ],
        },
      ],
    },
  });
  const shell = mountShell(root, makeView(true));
  try {
    shell.setCommonControls(common);
    shell.setTopBar();
    const opener = root.querySelector<HTMLButtonElement>('.tmt-ui-shell-open')!;
    const current = () => root.querySelector('.tmt-ui-rail-leading a[data-id="settings"]');
    opener.click();
    const first = current();
    const focusedAtOpen = document.activeElement === first;
    // An admission refresh removes the Invites lock, changing the rail subtree's shape.
    shell.update(makeView(false));
    return {
      focusedAtOpen,
      replaced: current() !== first,
      focusedAfterRefresh: document.activeElement === current(),
      stillOpen: opener.getAttribute('aria-expanded') === 'true',
    };
  } finally {
    shell.dispose();
    root.remove();
  }
}

/**
 * A module's notices row in the real host: kept under a top bar the host draws late, held aside
 * with the suspended module on a first and on a later visit elsewhere, back on return, and
 * without a box while it is empty.
 */
export async function noticeRow() {
  const root = scaffold();
  const original = location.href;
  let noticeShown = true;
  let draw!: () => void;
  function Route({ slot, shown }: { slot: ShellSlot; shown: boolean }) {
    return (
      <HostedShell slot={slot} menu={undefined}>
        {shown && (
          <BrowserShellNotice>
            <p role="alert">Pinning failed</p>
          </BrowserShellNotice>
        )}
      </HostedShell>
    );
  }
  let mounted!: () => void;
  const ready = new Promise<void>((resolve) => (mounted = resolve));
  const routes: ShellRoute[] = [
    {
      id: 'notices',
      paths: ['/ready-notices/'],
      rail: 'home',
      quiet: true,
      keep: true,
      load: async () => ({
        mount(slot) {
          const react = createRoot(slot.main);
          let current = slot;
          const render = () =>
            flushSync(() => react.render(<Route slot={current} shown={noticeShown} />));
          draw = render;
          render();
          mounted();
          return {
            release: () => react.unmount(),
            suspend() {},
            resume(next) {
              current = next;
              render();
            },
          };
        },
      }),
    },
    {
      // A kept module that draws no notice, as a framework-free page does.
      id: 'other',
      paths: ['/ready-other/'],
      rail: 'home',
      quiet: true,
      keep: true,
      load: async () => ({
        mount(slot) {
          slot.main.textContent = 'Other route';
          return { release() {}, suspend() {}, resume() {} };
        },
      }),
    },
  ];
  history.replaceState(null, '', '/ready-notices/');
  const host = startShellHost(root, routes);
  const bar = root.querySelector<HTMLElement>('.tmt-ui-shell-bar')!;
  const go = async (id: string) => {
    host.navigate(`/ready-${id}/`);
    await new Promise((resolve) => setTimeout(resolve, 0));
    await new Promise((resolve) => setTimeout(resolve, 0));
  };
  const parts = () =>
    [...bar.children].map((node) =>
      node.matches('.tmt-ui-shell-notices')
        ? 'notices'
        : node.matches('[data-shell-placeholder]')
          ? 'placeholder'
          : node.matches('.tmt-ui-topbar')
            ? 'top bar'
            : node.className,
    );
  /** With the notice showing: it is under the header and inside the bar, which grew for it. */
  const shown = () => {
    const header = bar.querySelector(':scope > .tmt-ui-topbar')!.getBoundingClientRect();
    const notice = bar
      .querySelector(':scope > .tmt-ui-shell-notices > [role="alert"]')!
      .getBoundingClientRect();
    const box = bar.getBoundingClientRect();
    return {
      parts: parts(),
      underHeader: notice.height > 0 && notice.top >= header.bottom - 1,
      insideBar: notice.bottom <= box.bottom + 1,
    };
  };
  const elsewhere = () => ({
    parts: parts(),
    said: document.body.textContent!.includes('Pinning failed'),
  });
  try {
    await ready;
    const before = parts();
    // Installing the root's controls makes the host draw the top bar: a redraw of the bar.
    host.setCommonControls(common);
    const late = shown();
    await go('other');
    const mountedElsewhere = elsewhere();
    const plain = bar.getBoundingClientRect().height;
    await go('notices');
    const back = shown();
    await go('other');
    const resumedElsewhere = elsewhere();
    await go('notices');
    noticeShown = false;
    draw();
    const row = bar.querySelector(':scope > .tmt-ui-shell-notices')!;
    return {
      before,
      late,
      mountedElsewhere,
      back,
      resumedElsewhere,
      empty: {
        parts: parts(),
        rowHeight: row.getBoundingClientRect().height,
        barAsWithoutARow: bar.getBoundingClientRect().height === plain,
      },
    };
  } finally {
    host.dispose();
    root.remove();
    history.replaceState(null, '', original);
  }
}
