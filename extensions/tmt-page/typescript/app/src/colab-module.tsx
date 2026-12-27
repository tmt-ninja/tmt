/**
 * Colab as a route of the one TMT web app (#3937): the host imports this from Colab's own mount
 * and mounts it into its shell at `/page/...`. The host owns the rail; Colab renders its header
 * into the host's slot and gives the host its module menu. Leaving the route suspends it (the
 * shell keeps it); releasing it closes the page bindings and the React root.
 */
import { StrictMode } from 'react';
import { flushSync } from 'react-dom';
import { createRoot } from 'react-dom/client';
import { RouterProvider } from '@tanstack/react-router';
import { probeCapabilities } from '@tmt/colab-client';
import { moduleMount } from '@tmt/browser-ui/shell';
import type { ShellMounted, ShellSlot } from '@tmt/browser-ui/shell-host';
import { ColabModuleBoundary } from './colab-module-boundary.js';
import '@tmt/browser-ui/static.css';
import './style.css';
import { ShellHostSlot } from './colab-shell.js';
import { hostInShell, mountOfModule } from './entry.js';
import { previewTransport } from './local-pages.js';
import { MountedView } from './mounted-app.js';
import { startMounted } from './mounted-runtime.js';
import { setSuspended } from './page-visibility.js';
import { UnsupportedBrowserNotice } from './notice-card.js';
import { createAppRouter, shellLocation } from './router.js';
import { openPageId } from './document-tabs.js';
import { readPlaces } from './later-blocks.js';
import { keepForReload } from './left-pages.js';
import {
  mount as mountSearchEntry,
  type SearchEntry,
  type SearchEntryOptions,
} from './search-entry.js';
import { createSearchSession, type SearchSessionOptions } from './search-session.js';
import { mountedTransport, sharedMountedTransport, type SharedSession } from './mounted.js';
import { linkSheet, type ModuleSheet } from './module-sheet.js';

/** The paired mount the composed shell names for Colab, or null for the local preview. */
function pairedMount(slot: ShellSlot): URL | null {
  const colab = slot.answer()?.modules.find((module) => module.extension === 'colab');
  if (!colab) return null;
  const mount = new URL(colab.rail.path, location.href);
  return mount.origin === location.origin && moduleMount(mount.pathname) === 'colab' ? mount : null;
}

/** The stylesheet this module linked, and which of its users need it on now. */
let shared: { sheet: ModuleSheet; owners: Map<object, boolean> } | undefined;

/** The sheet is on while one of its users needs it. */
function switchSheet({ link }: ModuleSheet, owners: Map<object, boolean>) {
  if (link.sheet) link.sheet.disabled = ![...owners.values()].includes(true);
}

/**
 * Link the built module's stylesheet, beside it under the mount (the dev server injects styles).
 * Every user (the route and each search entry) holds it: `pause` marks this user idle while Colab
 * is suspended, and the sheet is off only while no user needs it, so Colab's rules never reach
 * another route but a search opened there keeps its styles. `remove` drops this user; the last one
 * takes the link away. A link the page already had before this module is left alone.
 *
 * The parsed sheet is switched off, not the link: a disabled link drops its sheet and loads it
 * again when enabled, so a return would paint a frame without Colab's styles (#7317).
 * `ready` settles once the sheet applies: the route draws nothing before it (#8762).
 */
function stylesheet(): { ready: Promise<void>; remove(): void; pause(paused: boolean): void } {
  const none = { ready: Promise.resolve(), remove() {}, pause() {} };
  if (import.meta.env.DEV) return none;
  const href = new URL('./colab-module.css', import.meta.url).href;
  if (!shared && document.querySelector(`link[href="${href}"]`)) return none;
  if (!shared) {
    const owners = new Map<object, boolean>();
    const sheet: ModuleSheet = linkSheet(href, () => switchSheet(sheet, owners));
    shared = { sheet, owners };
  }
  const owner = {};
  const held = shared;
  const apply = () => switchSheet(held.sheet, held.owners);
  held.owners.set(owner, true);
  apply();
  return {
    ready: held.sheet.ready,
    remove() {
      if (!held.owners.delete(owner)) return;
      if (held.owners.size) return apply();
      held.sheet.remove();
      if (shared === held) shared = undefined;
    },
    pause(paused) {
      if (!held.owners.has(owner)) return;
      held.owners.set(owner, !paused);
      apply();
    },
  };
}

/**
 * The global search's Colab half (#4841), mounted by the shell off the Colab route: it links this
 * module's stylesheet for as long as the search lives and adds no shortcut listener of its own.
 */
export function mountSearch(container: HTMLElement, options: SearchEntryOptions): SearchEntry {
  const style = stylesheet();
  const entry = mountSearchEntry(container, options);
  return {
    open: entry.open,
    dispose() {
      entry.dispose();
      style.remove();
    },
  };
}

/**
 * The global search for a host that builds no page transport (#5267): the session owns Colab's
 * mounted transport and its close, so the host never touches either. It starts when mounted;
 * `open` before the pages are ready opens the dialog on the groups that are, and `dispose` ends
 * the transport, a bootstrap still running included.
 */
export function mountSearchSession(
  container: HTMLElement,
  options: SearchSessionOptions & { session?: SharedSession },
): SearchEntry {
  const style = stylesheet();
  const session = createSearchSession(
    {
      // The document is another module's: name the mount this script was loaded from, so discovery
      // never reads or rewrites the location.
      admit: (signal) => {
        const mount = mountOfModule(import.meta.url);
        return mount
          ? options.session
            ? sharedMountedTransport(signal, { mount, session: options.session })
            : mountedTransport(signal, { mount })
          : Promise.reject(new Error('The Pages app was not loaded from its mount'));
      },
      mountEntry: mountSearchEntry,
      page: window,
    },
    container,
    options,
  );
  return {
    open: session.open,
    dispose() {
      session.dispose();
      style.remove();
    },
  };
}

export async function mount(slot: ShellSlot): Promise<ShellMounted | (() => void)> {
  const style = stylesheet();
  const host = document.createElement('div');
  host.className = 'colab-route';
  slot.main.replaceChildren(host);
  const root = createRoot(host);
  try {
    await probeCapabilities();
  } catch {
    root.render(<UnsupportedBrowserNotice />);
    return () => {
      root.unmount();
      style.remove();
    };
  }
  const paired = pairedMount(slot);
  hostInShell(paired);
  shellLocation();
  slot.setTitle('Pages');
  // The paired runtime outlives a rail switch: the shell keeps this module suspended, so coming
  // back shows the last page without opening the session, registering or discovering again
  // (#5954). It uses the shell's one session for this tab.
  let latest = slot;
  let readyWhenSuspended: boolean | undefined;
  const runtime = paired
    ? startMounted({
        session: {
          open: (signal) => latest.session(signal),
          forget: (previous) => latest.forgetSession(previous),
        },
      })
    : null;
  const preview = paired ? null : createAppRouter(previewTransport);
  // The session opens meanwhile. A page without its styles is never drawn: when they cannot be had
  // the shell says that Work could not start (#8762).
  try {
    await style.ready;
  } catch (error) {
    runtime?.close();
    preview?.history.destroy();
    style.remove();
    throw error;
  }
  // Colab renders over a slot that forwards to the host's latest one. Suspended, the tree stays
  // mounted in its hidden, inert area, so its renderer frames, page bindings and state stay; it
  // is treated as a hidden document (`page-visibility.ts`), so its polling and observation pause.
  const forward = (): ShellSlot => ({
    get main() {
      return latest.main;
    },
    get bar() {
      return latest.bar;
    },
    get basePath() {
      return latest.basePath;
    },
    // While suspended the host's slot is no longer current and would answer false; an update
    // drawn meanwhile must still choose the shared bar the tree was drawn with.
    topBarReady: () => readyWhenSuspended ?? latest.topBarReady(),
    setTopBar: () => latest.setTopBar(),
    answer: () => latest.answer(),
    setMenu: (menu, select) => latest.setMenu(menu, select),
    setTitle: (title) => latest.setTitle(title),
    navigate: (href, options) => latest.navigate(href, options),
    describe: (address) => latest.describe(address),
    described: (listener) => latest.described(listener),
    session: (signal) => latest.session(signal),
    forgetSession: (previous) => latest.forgetSession(previous),
    accessEnded: () => latest.accessEnded?.(),
    machineWaiting: (waiting) => latest.machineWaiting?.(waiting),
  });
  // A new forwarding slot on resume is what makes the tree adopt the shell's new top bar and give
  // it its menu again; nothing else in the tree changes.
  const render = (current: ShellSlot) =>
    root.render(
      <StrictMode>
        <ColabModuleBoundary slot={current}>
          <ShellHostSlot value={current}>
            {runtime ? <MountedView runtime={runtime} /> : <RouterProvider router={preview!} />}
          </ShellHostSlot>
        </ColabModuleBoundary>
      </StrictMode>,
    );
  render(forward());
  // The address of the router's location, which knows a numbered page by its ID.
  const address = ({ history }: ReturnType<typeof createAppRouter>) =>
    history.createHref(history.location.href);
  return {
    location() {
      const snapshot = runtime?.snapshot();
      return snapshot?.state === 'ready'
        ? address(snapshot.router)
        : preview
          ? address(preview)
          : window.location.href;
    },
    release() {
      // The shell releases the module as the document goes, before anybody else could read the place.
      const snapshot = runtime?.snapshot();
      const router = snapshot?.state === 'ready' ? snapshot.router : preview;
      const id = openPageId(router?.state.location.pathname);
      if (id && readyWhenSuspended === undefined) {
        const frame = document.querySelector<HTMLElement>('.frame-host iframe');
        keepForReload(id, {
          depth: window.scrollY,
          blocks: readPlaces(),
          frameHeight: Number.parseFloat(frame?.style.height ?? '') || undefined,
        });
      }
      setSuspended(false);
      root.unmount();
      runtime?.close();
      preview?.history.destroy();
      style.remove();
    },
    suspend() {
      readyWhenSuspended = latest.topBarReady();
      setSuspended(true);
      style.pause(true);
    },
    resume(next) {
      style.pause(false);
      latest = next;
      readyWhenSuspended = undefined;
      hostInShell(paired);
      shellLocation();
      setSuspended(false);
      flushSync(() => render(forward()));
      // The frame places its markers again by itself once it is drawn; what the app measured
      // while hidden (frame height, popovers, lock overlays) runs the pass a window resize runs.
      window.dispatchEvent(new Event('resize'));
    },
  };
}
