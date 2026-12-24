// @vitest-environment jsdom
import { act } from 'react';
import { expect, onTestFinished, test, vi } from 'vite-plus/test';
import { setupPage } from './page-component.js';
import { indexNow, firstUpdateLabels, mountPageIndex } from './page-index-browser.js';

vi.mock('../src/design-system.js', () => ({}));

test('index rows commit with actual update labels, newest first with English title ties', async () => {
  setupPage();
  vi.setSystemTime(indexNow);
  await act(async () => {
    const dispose = await mountPageIndex('few');
    onTestFinished(() => act(dispose));
  });
  await act(() => vi.dynamicImportSettled());
  const rows = Array.from(
    document.querySelectorAll('#index-fixture .page-list-table [data-page-id]'),
  );
  expect(rows).toHaveLength(3);
  expect(rows.map((node) => node.getAttribute('data-page-id'))).toEqual([
    'c0000002-1111-4111-8111-000000000001',
    'c0000003-1111-4111-8111-000000000001',
    'c0000001-1111-4111-8111-000000000001',
  ]);
  expect(rows.map((node) => node.querySelector('.tmt-ui-list-title')?.textContent)).toEqual([
    'Alpha update',
    'Beta update',
    'Older notes',
  ]);
  expect(firstUpdateLabels()).toEqual(['1 hour ago', '1 hour ago', '3 days ago']);
  const time = rows[0].querySelector('time')!;
  expect(time.textContent).toBe('1 hour ago');
  expect(time.dateTime).toBe('2026-10-08T23:00:00.000Z');
  expect(time.title).toMatch(/2026/);
  expect(rows[0].querySelector('[data-role=access]')).toBeNull();
});
