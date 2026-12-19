import { act } from 'react';
import { onTestFinished, vi } from 'vite-plus/test';
import type { mountPageList } from './page-list-browser.js';

export function setupPage() {
  const original = { url: location.href, state: history.state, open: window.open };
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  // JSDOM has no layout. Scrolling, clipping and keyboard focus stay in Playwright.
  vi.stubGlobal('scrollTo', vi.fn());
  const scrollTo = Element.prototype.scrollTo;
  Element.prototype.scrollTo = vi.fn();
  vi.stubGlobal('matchMedia', () => Object.assign(new EventTarget(), { matches: false }));
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  );
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  );
  document.body.appendChild(document.createElement('div')).id = 'root';

  onTestFinished(() => {
    document.body.replaceChildren();
    window.open = original.open;
    Element.prototype.scrollTo = scrollTo;
    history.replaceState(original.state, '', original.url);
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });
}
export async function mountList(
  size: Parameters<typeof mountPageList>[0],
  path = '/work/list',
  pinned?: Parameters<typeof mountPageList>[2],
) {
  setupPage();
  const { listNow, mountPageList, unmountPageList } = await import('./page-list-browser.js');
  vi.setSystemTime(listNow);
  let router: Awaited<ReturnType<typeof mountPageList>>;
  onTestFinished(() => {
    act(unmountPageList);
    router?.history.destroy();
  });
  await act(async () => {
    router = await mountPageList(size, path, pinned);
  });
  return document.querySelector('#list-fixture')!;
}

export function setupDialog() {
  // jsdom lacks the native modal lifecycle. Playwright owns keyboard, top layer and visibility.
  const proto = HTMLDialogElement.prototype;
  const { showModal, close } = proto;
  proto.showModal = function () {
    this.open = true;
  };
  proto.close = function () {
    this.open = false;
  };
  onTestFinished(() => {
    Object.assign(proto, { showModal, close });
  });
}

/** Render conversation history immediately without waiting for web fonts in jsdom. */
export function setupLoadedFonts() {
  Object.defineProperty(document, 'fonts', {
    configurable: true,
    value: { status: 'loaded', ready: Promise.resolve() },
  });
  onTestFinished(() => {
    Reflect.deleteProperty(document, 'fonts');
  });
}
