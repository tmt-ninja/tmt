/** Browser-only fixture for the one-TMT-app conditions: Colab as a route under `/colab/`. It starts the
 * real router and the real module entry over the local transports; no door and no native state. */
import type { ReactNode } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { RouterProvider } from '@tanstack/react-router';
import { startShellHost, type ShellHost, type ShellSlot } from '@tmt/browser-ui/shell-host';
import { hostInShell } from '../src/entry.js';
import { mount as mountColab } from '../src/colab-module.js';
import { MarkdownText } from '../src/components/markdown-text.js';
import { createAppRouter, shellLocation } from '../src/router.js';
import { previewTransport } from '../src/local-pages.js';
import { ColabModuleBoundary } from '../src/colab-module-boundary.js';
import { localTransport } from '../src/transport.js';

export { pageHidden } from '../src/page-visibility.js';

export const space = '10000000-0000-4000-8000-000000000001';
export const pageId = '12345678-0000-4000-8000-000000000001';
export const readingId = '10000000-0000-4000-8000-000000000401';
export const anchorId = 'digest-matrix';

const source =
  '<h1>Original content</h1>' +
  `<tmt-read data-id="${readingId}" data-agent="Agent 1" data-why="Read before deciding">` +
  '<h2 data-title>Recommended passage</h2><p>The passage.</p></tmt-read>' +
  `<div style="height:3000px"></div><h2 id="${anchorId}">Digest matrix</h2><p>The matrix.</p>` +
  '<div style="height:1500px"></div>';

let root: Root | undefined;

/** Opens `url` (path, query and fragment, as a link would) in the router the TMT app hosts at
 * `/colab/`: the location is rewritten by the module entry exactly as it is on a real load. A
 * `body` is also shown as a comment body (`#spa-body`), so its links click inside the router;
 * `pageSource` replaces the page's own source, and `workNumber` gives the page one. */
export function mountAt(url: string, body?: string, pageSource = source, workNumber?: string) {
  root?.unmount();
  document.getElementById('spa-fixture')?.remove();
  document.getElementById('root')?.setAttribute('hidden', '');
  const host = document.createElement('div');
  host.id = 'spa-fixture';
  document.body.append(host);
  history.replaceState(null, '', url);
  hostInShell(null);
  shellLocation();
  const transport = localTransport('Colab', [
    {
      id: pageId,
      title: 'Original proposal',
      sharing: 'private' as const,
      source: pageSource,
      workNumber,
    },
  ]);
  const spaceHome = transport.spaceHome;
  transport.spaceHome = async () => {
    const home = await spaceHome();
    return {
      ...home,
      pages: home.pages.map((page) => ({ ...page, workNumber })),
      pageIds: [{ pageId, deleted: false }],
    };
  };
  root = createRoot(host);
  const Wrap = ({ children }: { children: ReactNode }) => (
    <>
      {children}
      {body !== undefined && (
        <div id="spa-body">
          <MarkdownText value={body} />
        </div>
      )}
    </>
  );
  root.render(<RouterProvider router={createAppRouter(transport)} InnerWrap={Wrap} />);
}

/** What the module started, recorded so a test can see it released. */
interface Started {
  sockets: WebSocket[];
  intervals: Set<number>;
  workers: { terminated: boolean }[];
  channels: { closed: boolean }[];
}
declare global {
  interface Window {
    __colabMounts?: number;
    __started?: Started;
  }
}

/** Records every socket, interval, worker and broadcast channel created from here on. */
export function trackStarted() {
  const started: Started = { sockets: [], intervals: new Set(), workers: [], channels: [] };
  window.__started = started;
  const NativeSocket = window.WebSocket;
  window.WebSocket = class extends NativeSocket {
    constructor(...args: ConstructorParameters<typeof WebSocket>) {
      super(...args);
      started.sockets.push(this);
    }
  };
  const setInterval = window.setInterval.bind(window);
  const clearInterval = window.clearInterval.bind(window);
  window.setInterval = ((...args: Parameters<typeof window.setInterval>) => {
    const id = setInterval(...args);
    started.intervals.add(id);
    return id;
  }) as typeof window.setInterval;
  window.clearInterval = ((id?: number) => {
    if (id !== undefined) started.intervals.delete(id);
    clearInterval(id);
  }) as typeof window.clearInterval;
  const NativeWorker = window.Worker;
  window.Worker = class extends NativeWorker {
    constructor(...args: ConstructorParameters<typeof Worker>) {
      super(...args);
      const entry = { terminated: false };
      started.workers.push(entry);
      const terminate = this.terminate.bind(this);
      this.terminate = () => {
        entry.terminated = true;
        terminate();
      };
    }
  };
  const NativeChannel = window.BroadcastChannel;
  window.BroadcastChannel = class extends NativeChannel {
    constructor(name: string) {
      super(name);
      const entry = { closed: false };
      started.channels.push(entry);
      const close = this.close.bind(this);
      this.close = () => {
        entry.closed = true;
        close();
      };
    }
  };
}

let unmountColab: (() => void) | undefined;
let slotHost: HTMLElement | undefined;
let restoreCrash: (() => void) | undefined;

/** Poisons the local preview so the Home route throws while it renders: a page whose title is not
 * text. The router's own error view takes over; the host's rail and header slot must stay. */
function crashHome(): () => void {
  const home = previewTransport.spaceHome;
  previewTransport.spaceHome = async () => ({
    title: 'Crash',
    pages: [{ id: 'welcome', title: 5 as unknown as string, sharing: 'private' as const }],
  });
  return () => {
    previewTransport.spaceHome = home;
  };
}

/** The slot the host gives a route: a bar for the header and a content area. */
function newSlot(url: string): ShellSlot {
  document.getElementById('root')?.setAttribute('hidden', '');
  slotHost?.remove();
  slotHost = document.createElement('div');
  slotHost.id = 'spa-slot';
  const bar = document.createElement('div');
  const main = document.createElement('div');
  const actions = document.createElement('div');
  slotHost.append(bar, main);
  document.body.append(slotHost);
  history.replaceState(null, '', url);
  return {
    main,
    bar,
    topBarReady: () => false,
    setTopBar: () => {
      bar.append(actions);
      return {
        title: document.createElement('div'),
        actions,
        status: document.createElement('div'),
      };
    },
    basePath: '/colab/',
    answer: () => undefined,
    setMenu: () => {},
    setTitle: () => {},
    navigate: () => {},
    describe: () => {},
    described: () => {},
    session: () => Promise.reject(new Error('No session in the preview')),
    forgetSession: () => {},
  };
}

/** Mounts Colab the way the TMT app does: a slot, no composed shell (so the local preview).
 * `crash` makes the Home route throw while it renders. */
export async function mountModule(url: string, crash = false) {
  restoreCrash?.();
  restoreCrash = crash ? crashHome() : undefined;
  const mounted = await mountColab(newSlot(url));
  unmountColab = typeof mounted === 'function' ? mounted : () => mounted.release();
}

let host: ShellHost | undefined;

/** The one TMT app itself: the real host owns the rail and the header bar, and Colab is its `/colab`
 * route. `crash` makes the Home route throw while it renders (`route`), or mounts the module
 * boundary over a child that throws (`boundary`). */
export function mountHostApp(url: string, crash?: 'route' | 'boundary', shared = false) {
  restoreCrash?.();
  restoreCrash = crash === 'route' ? crashHome() : undefined;
  document.getElementById('root')?.setAttribute('hidden', '');
  slotHost?.remove();
  slotHost = document.createElement('div');
  slotHost.id = 'spa-slot';
  slotHost.className = 'tmt-ui-shell';
  slotHost.innerHTML =
    '<div class="tmt-ui-shell-content"><div class="tmt-ui-shell-bar"></div><div class="tmt-ui-shell-main"></div></div>';
  document.body.append(slotHost);
  history.replaceState(null, '', url);
  host = startShellHost(slotHost, [
    {
      id: 'colab',
      paths: ['/colab', '/colab/'],
      rail: 'colab',
      load: async () => ({
        mount: crash === 'boundary' ? (slot: ShellSlot) => renderBoundary(slot) : mountColab,
      }),
    },
  ]);
  if (shared)
    host.setCommonControls({
      openSearch: () => {},
      remote: { kind: 'unconfirmed', href: '/remote/' },
    });
}

/** The TMT app with Colab kept across rail switches (#5954) and a plain Digest route beside it;
 * `mounts` counts how often Colab mounted. */
export function mountKeptHostApp(url: string) {
  document.getElementById('root')?.setAttribute('hidden', '');
  slotHost?.remove();
  slotHost = document.createElement('div');
  slotHost.id = 'spa-slot';
  slotHost.className = 'tmt-ui-shell';
  slotHost.innerHTML =
    '<div class="tmt-ui-shell-content"><div class="tmt-ui-shell-bar"></div><div class="tmt-ui-shell-main"></div></div>';
  document.body.append(slotHost);
  history.replaceState(null, '', url);
  window.__colabMounts = 0;
  host = startShellHost(slotHost, [
    {
      id: 'colab',
      paths: ['/colab', '/colab/'],
      rail: 'colab',
      keep: true,
      load: async () => ({
        mount: (slot: ShellSlot) => {
          window.__colabMounts = (window.__colabMounts ?? 0) + 1;
          return mountColab(slot);
        },
      }),
    },
    {
      id: 'digest',
      paths: ['/digest', '/digest/'],
      rail: 'digest',
      load: async () => ({
        mount(slot: ShellSlot) {
          slot.main.replaceChildren(
            Object.assign(document.createElement('p'), { textContent: 'Digest activity' }),
          );
        },
      }),
    },
  ]);
  host.setCommonControls({
    openSearch: () => {},
    remote: { kind: 'unconfirmed', href: '/remote/' },
  });
}

let boundaryBroken = false;

/** Go to `href` as the rail does. */
export function navigateHost(href: string) {
  host?.navigate(href);
}

/** Whatever the boundary guards stops throwing: the next Try again renders it. */
export function healBoundary() {
  boundaryBroken = false;
}

/** The module boundary alone, over a child that throws until `healBoundary` (React retries a
 * failed render once, so a count would not hold). */
export function mountBoundary() {
  unmountColab = renderBoundary(newSlot('/colab/'));
}

function renderBoundary(slot: ShellSlot): () => void {
  const root = createRoot(slot.main);
  boundaryBroken = true;
  const Child = () => {
    if (boundaryBroken) throw new Error('Colab test failure');
    return <p>Recovered</p>;
  };
  const silence = console.error;
  console.error = () => {};
  root.render(
    <ColabModuleBoundary slot={slot}>
      <Child />
    </ColabModuleBoundary>,
  );
  return () => {
    root.unmount();
    console.error = silence;
  };
}

/** What the Home route crashed on is fixed: the next Try again loads it. */
export function healCrash() {
  restoreCrash?.();
}

/** The host releases the route before the next module mounts. */
export function unmountModule() {
  host?.dispose();
  host = undefined;
  unmountColab?.();
  unmountColab = undefined;
  restoreCrash?.();
  restoreCrash = undefined;
}

/** What the real host shows now: its rail and brand, its header bar and its main area. */
export function hostState() {
  const bar = slotHost?.querySelector('.tmt-ui-shell-bar');
  const main = slotHost?.querySelector('.tmt-ui-shell-main');
  return {
    rail: !!slotHost?.querySelector('.tmt-ui-rail'),
    brand: slotHost?.querySelector('.tmt-ui-shell-brand')?.textContent ?? '',
    bar: bar?.textContent ?? '',
    // The host's own placeholder is a header too; Colab's is the other.
    barHeaders: bar?.querySelectorAll('header:not([data-shell-placeholder])').length ?? 0,
    mainHeaders: main?.querySelectorAll('header').length ?? 0,
    alert: main?.querySelector('[role="alert"]')?.textContent ?? '',
  };
}

/** What the slot holds now: the header bar and the content area, as the host sees them. */
export function slotState() {
  return {
    bar: slotHost?.children[0]?.textContent ?? '',
    barHeaders: slotHost?.children[0]?.querySelectorAll('header').length ?? 0,
    main: slotHost?.children[1]?.textContent ?? '',
    mainHeaders: slotHost?.children[1]?.querySelectorAll('header').length ?? 0,
    alert: slotHost?.querySelector('[role="alert"]')?.textContent ?? '',
  };
}

/** What is still running that the module started. */
export function leaks() {
  const started = window.__started!;
  return {
    openSockets: started.sockets.filter((socket) => socket.readyState < WebSocket.CLOSING).length,
    intervals: started.intervals.size,
    workers: started.workers.filter((worker) => !worker.terminated).length,
    channels: started.channels.filter((channel) => !channel.closed).length,
    sockets: started.sockets.length,
    // The host owns the slot and its route element; the React tree under it must be gone.
    mountedChildren: slotHost?.querySelector('.colab-route')?.childElementCount ?? 0,
  };
}
