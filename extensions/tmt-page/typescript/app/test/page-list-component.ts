import { act } from 'react';
import { onTestFinished, vi } from 'vite-plus/test';
import { setupPage } from './page-component.js';
// Load the router and list fixture during collection, outside the first case's timeout.
import { listNow, mountPageList, unmountPageList } from './page-list-browser.js';
import { loadDialogs } from '../src/late-dialogs.js';

// The app loads these once it is idle; a test starts from there. `e2e/late-dialogs.spec.ts` covers
// the time before that.
// Work is a lazy route. Let its import finish before inspecting the first render.
await Promise.all([loadDialogs(), import('../src/work-home.js')]);

export async function mountList(
  size: Parameters<typeof mountPageList>[0],
  path = '/work/list',
  pinned?: Parameters<typeof mountPageList>[2],
) {
  setupPage();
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
