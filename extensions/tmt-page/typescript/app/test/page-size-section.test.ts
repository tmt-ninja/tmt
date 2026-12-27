// @vitest-environment jsdom
import { act, createElement, useEffect } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, onTestFinished, test, vi } from 'vite-plus/test';
import { PageSizeSection, usePageSize } from '../src/page-size.js';
import { pageSizeBinding, reportOf, usageOf, type PageSizeScript } from './page-size-browser.js';

vi.mock('../src/design-system.js', () => ({}));

async function show(first: Partial<PageSizeScript>) {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  const { script, binding } = pageSizeBinding(first);
  const host = document.createElement('main');
  const root = createRoot(host);
  onTestFinished(() => {
    act(() => root.unmount());
    vi.unstubAllGlobals();
  });
  function About() {
    const size = usePageSize('notes', binding);
    const { refresh } = size;
    useEffect(() => {
      void refresh();
    }, [refresh]);
    return createElement(PageSizeSection, { size, exportPage: vi.fn() });
  }
  await act(async () => root.render(createElement(About)));
  const texts = (query: string) =>
    Array.from(host.querySelectorAll(query), (node) => node.textContent);
  const compact = async () => {
    const button = host.querySelector('button')!;
    expect(button.textContent).toBe('Compact page');
    await act(async () => button.click());
    expect(script.calls).toMatchObject({ compact: 1, edit: 0 });
    return texts('[role=status]');
  };
  return { host, texts, compact };
}
test('Page size lists recent and stored bytes only when measured', async () => {
  const { host, texts } = await show({});
  expect(host.textContent).toContain('62% full');
  expect(texts('dt')).toEqual(['Changes', 'Recent data']);
  expect(texts('dd')).toEqual(['124 of 200', '1.2 MiB of 4 MiB']);
  expect(host.textContent).not.toContain('Stored size');
});
test('a measured stored size and changes on other devices are named', async () => {
  const { host, texts } = await show({
    usage: usageOf({ gzipBytes: 2411000, stateBytes: 5000000, otherDeviceUpdates: 3, percent: 48 }),
  });
  expect(texts('dt')).toEqual(['Changes', 'Recent data', 'Stored size']);
  expect(texts('dd')[2]).toBe('2.3 MiB of 4.77 MiB');
  expect(host.textContent).toContain(
    '3 changes are on other devices. Only those devices can combine them.',
  );
});
test('a still-full page offers only export', async () => {
  const { texts, compact } = await show({
    usage: usageOf({ percent: 92 }),
    report: reportOf({ after: { percent: 88 } }),
  });
  expect(await compact()).toEqual([
    'Combined, but this page is still 88% full. Combining keeps every change, so it frees no more room. Export this page and continue in a new one.',
  ]);
  expect(texts('button')).toEqual(['Export page']);
});
test('a device with nothing to combine names the remaining devices and hides the action', async () => {
  const { host, texts, compact } = await show({
    usage: usageOf({ otherDeviceUpdates: 2, updates: 5 }),
    report: reportOf({
      compacted: false,
      skipped: 'nothing-to-combine',
      mergedObjects: 0,
      after: { otherDeviceUpdates: 2, updates: 5, percent: 2 },
    }),
  });
  expect((await compact())[0]).toBe('Nothing to combine on this device.');
  expect(host.textContent).toContain('2 changes are on other devices.');
  expect(texts('button')).toEqual([]);
});
for (const report of [
  null,
  reportOf({ compacted: false, skipped: 'not-combined', mergedObjects: 0 }),
]) {
  test(`Compact stays available after ${report?.skipped ?? 'a lost response'}`, async () => {
    const { texts, compact } = await show({ report });
    expect(await compact()).toEqual([
      'Could not combine this page. Nothing was changed. Try again.',
    ]);
    expect(texts('button')).toEqual(['Compact page']);
  });
}
