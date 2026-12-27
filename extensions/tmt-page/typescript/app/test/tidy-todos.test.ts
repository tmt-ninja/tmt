// @vitest-environment jsdom
import { act, createElement } from 'react';
import { createRoot } from 'react-dom/client';
import { describe, expect, it, onTestFinished, vi } from 'vite-plus/test';
import type { BlockRecord } from '../src/block-model.js';
import { TidyTab } from './tidy-todos-browser.js';

/** The perf spec's element target for an open surface (#8486). */
const ELEMENT_TARGET = 1500;

function todo(index: number): BlockRecord {
  return {
    id: `todo-${index}`,
    type: 'todo',
    text: `To-do ${index + 1}`,
    // Every third to-do is checked, as in the issue's 500-item page.
    props: { checked: index % 3 === 2 },
  } as unknown as BlockRecord;
}

function mount(blocks: readonly BlockRecord[]) {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  // jsdom has no layout; the tab strip only observes its own size.
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
    },
  );
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  onTestFinished(() => {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
  });
  act(() => root.render(createElement(TidyTab, { blocks })));
  const panel = host.querySelector<HTMLElement>('#side-tidy-panel')!;
  expect(panel.getAttribute('role')).toBe('tabpanel');
  expect(panel.hidden).toBe(false);
  return panel;
}

const items = (panel: HTMLElement) => [...panel.querySelectorAll<HTMLLIElement>('.tidy-group li')];

describe('the To-dos tab (#8486)', () => {
  it('opens 500 to-dos under the element target', () => {
    const panel = mount(Array.from({ length: 500 }, (_, index) => todo(index)));
    expect(items(panel)).toHaveLength(500);
    expect(panel.querySelectorAll('*').length).toBeLessThan(ELEMENT_TARGET);
  });

  it('lists every to-do in page order with its checked state, read the same as before', () => {
    const panel = mount(Array.from({ length: 500 }, (_, index) => todo(index)));
    const listed = items(panel);
    listed.forEach((item, index) => {
      const checked = index % 3 === 2;
      expect(item.hasAttribute('data-checked')).toBe(checked);
      // Its text is what a reader and browser find see: "Done:" first for a checked one.
      expect(item.textContent).toBe(checked ? `Done: To-do ${index + 1}` : `To-do ${index + 1}`);
    });
  });

  it('keeps sections, their counts and the empty to-do label', () => {
    const blocks = [
      todo(0),
      { id: 'h', type: 'heading', text: 'Launch', props: { level: 2 } },
      { id: 'blank', type: 'todo', text: '  ', props: { checked: true } },
    ] as unknown as BlockRecord[];
    const panel = mount(blocks);
    const sections = [...panel.querySelectorAll('section.tidy-group')];
    expect(sections.map((section) => section.getAttribute('aria-label'))).toEqual([
      'Before the first heading',
      'Launch',
    ]);
    expect(sections[0]!.querySelector('.tidy-group-count')?.textContent).toBe('0/1');
    expect(items(panel).map((item) => item.textContent)).toEqual([
      'To-do 1',
      'Done: Untitled to-do',
    ]);
  });

  it('stays read only with the same stops for the keyboard: the list adds none, Send is the one', () => {
    const panel = mount(Array.from({ length: 500 }, (_, index) => todo(index)));
    const stops = panel.querySelectorAll(
      'a[href], button, input, select, textarea, [tabindex]:not([tabindex="-1"])',
    );
    expect([...stops].map((stop) => stop.textContent)).toEqual(['Send']);
    // A to-do holds no control and nothing hidden from a reader: its mark and tick are CSS.
    expect(panel.querySelectorAll('.tidy-group li [aria-hidden], .tidy-group li svg')).toHaveLength(
      0,
    );
  });
});
