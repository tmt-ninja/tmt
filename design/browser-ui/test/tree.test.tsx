// @vitest-environment jsdom
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, expect, it } from 'vite-plus/test';
import { BrowserTree, type BrowserTreeRow } from '../src/tree.js';

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const rows: BrowserTreeRow[] = [
  { id: 'core', label: 'tmt-core', depth: 0, count: 1 },
  { id: 'pm', label: 'tmt-core-pm', depth: 1, count: 1 },
  { id: 'pm-1', label: 'pm-1', depth: 2, agent: true, count: 1 },
  { id: 'gui', label: 'tmt-gui', depth: 0, note: 'GUI: tracking' },
  { id: 'gui-4', label: 'gui-4', depth: 1, agent: true },
  { id: 'gui-6', label: 'gui-6', depth: 1, agent: true },
];
let host: HTMLElement | undefined;
afterEach(() => host?.remove());

function mount(props: Partial<Parameters<typeof BrowserTree>[0]> = {}) {
  host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  act(() => root.render(<BrowserTree label="Teams" rows={rows} {...props} />));
  const shown = () =>
    [...host!.querySelectorAll<HTMLElement>('[role="treeitem"]')].map(
      (row) => `${'>'.repeat(Number(row.getAttribute('aria-level')) - 1)}${row.textContent}`,
    );
  const key = (key: string) =>
    act(() => {
      document.activeElement!.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true }));
    });
  const row = (id: string) => host!.querySelector<HTMLElement>(`[data-tree-row="${id}"]`)!;
  return { host, shown, key, row };
}

it('opens the parents of the current row and names the needs-you counts (#7522)', () => {
  const { shown, row } = mount({ current: 'pm-1' });
  expect(shown()).toEqual([
    'tmt-core1 needs you',
    '>tmt-core-pm1 needs you',
    '>>P1pm-11 needs you',
    'tmt-gui',
  ]);
  expect(row('pm-1').getAttribute('aria-selected')).toBe('true');
  expect(row('pm-1').tabIndex).toBe(0);
  expect(row('core').getAttribute('aria-expanded')).toBe('true');
  expect(row('gui').getAttribute('aria-expanded')).toBe('false');
  expect(row('gui').title).toBe('GUI: tracking');
  // Leaves are not expandable.
  expect(row('pm-1').hasAttribute('aria-expanded')).toBe(false);
});

it('walks with the keyboard: Right opens then enters, Left folds then leaves (#7522)', () => {
  const { shown, key, row } = mount();
  act(() => row('gui').focus());
  key('ArrowRight');
  expect(row('gui').getAttribute('aria-expanded')).toBe('true');
  key('ArrowRight');
  expect(document.activeElement).toBe(row('gui-4'));
  key('ArrowDown');
  expect(document.activeElement).toBe(row('gui-6'));
  key('ArrowLeft');
  expect(document.activeElement).toBe(row('gui'));
  key('ArrowLeft');
  expect(row('gui').getAttribute('aria-expanded')).toBe('false');
  key('Home');
  expect(document.activeElement).toBe(row('core'));
  key('End');
  expect(document.activeElement).toBe(row('gui'));
  expect(shown()).toEqual(['tmt-core1 needs you', 'tmt-gui']);
});

it('filters from a row count, keeping each match with its parents (#7522)', () => {
  expect(mount({ filterFrom: 7 }).host.querySelector('input')).toBeNull();
  host!.remove();
  const { host: filtered, shown } = mount({ filterFrom: 6, filterLabel: 'Filter teams' });
  const input = filtered.querySelector<HTMLInputElement>('input[aria-label="Filter teams"]')!;
  act(() => {
    const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!;
    set.call(input, 'PM-');
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
  expect(shown()).toEqual([
    'tmt-core1 needs you',
    '>tmt-core-pm1 needs you',
    '>>P1pm-11 needs you',
  ]);
  expect(filtered.textContent).toContain('3 of 6');
});
