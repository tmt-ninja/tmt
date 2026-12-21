// @vitest-environment jsdom
import { BrowserSidePanel, type BrowserSidePanelProps } from '@tmt/browser-ui/side-rail';
import { act, createElement, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, onTestFinished, test } from 'vite-plus/test';
import type { BlockRecord } from '../src/block-model.js';
import { pageTodoGroups } from '../src/section-view.js';
import { text } from '../src/strings.js';
import { PageAgentSend, TidyTodos } from '../src/tidy-panel.js';
import { setupPage } from './page-component.js';

const ELEMENT_BUDGET = 1500;

function todoBlock(n: number, checked: boolean, pos?: string, body?: string): BlockRecord {
  return {
    id: `80000000-0000-4000-8000-${String(n).padStart(12, '0')}`,
    type: 'todo',
    parent: 'root',
    pos: pos ?? `zz${String(n).padStart(4, '0')}`,
    props: { checked },
    text: body ?? `To-do ${n + 1}: check the shared page`,
    deleted: false,
  };
}

function headingBlock(id: string, title: string, level: number, pos: string): BlockRecord {
  return {
    id,
    type: 'heading',
    parent: 'root',
    pos,
    props: { level },
    text: title,
    deleted: false,
  };
}

/** Counts every descendant element inside the active To-dos tabpanel, as perf-baseline.spec.ts does. */
function mountTodosPanel(
  blocks: readonly BlockRecord[],
  counts: ReadonlyMap<string, string> = new Map(),
  initialTab: 'chat' | 'comments' | 'tidy' = 'tidy',
) {
  setupPage();
  const host = document.getElementById('root')!;
  const root = createRoot(host);

  function Harness({
    items,
    labels,
  }: {
    items: readonly BlockRecord[];
    labels: ReadonlyMap<string, string>;
  }) {
    const [current, setCurrent] = useState<'chat' | 'comments' | 'tidy'>(initialTab);
    const groups = pageTodoGroups(items);
    const props: BrowserSidePanelProps = {
      id: 'side-panel',
      aboveRail: true,
      open: true,
      label: text.tidy.panel,
      tabs: [
        {
          id: 'chat',
          label: text.chat,
          tabId: 'side-panel-chat',
          panelId: 'side-panel-chat-panel',
        },
        {
          id: 'comments',
          label: text.comments,
          tabId: 'side-panel-comments',
          panelId: 'side-panel-comments-panel',
        },
        {
          id: 'tidy',
          label: text.tidy.tab,
          tabId: 'side-panel-tidy',
          panelId: 'side-panel-tidy-panel',
        },
      ],
      current,
      onTab: (next) => setCurrent(next as 'chat' | 'comments' | 'tidy'),
      closeLabel: text.discussionClose,
      focusFallback: () => host,
      onDismiss: () => {},
      children: (tab) =>
        tab.id === 'tidy'
          ? {
              body: createElement(TidyTodos, { groups, counts: labels }),
              footer: createElement(PageAgentSend, {
                label: text.tidy.send('Board agent'),
                disabled: false,
                send: () => {},
              }),
            }
          : { body: createElement('div', null, tab.id) },
    };
    return createElement(BrowserSidePanel, props);
  }

  const render = (items: readonly BlockRecord[], labels: ReadonlyMap<string, string> = counts) =>
    act(() => root.render(createElement(Harness, { items, labels })));

  render(blocks, counts);
  onTestFinished(() => act(() => root.unmount()));

  const panel = () => host.querySelector<HTMLElement>('#side-panel-tidy-panel')!;
  const activePanel = () => host.querySelector<HTMLElement>('[role="tabpanel"]:not([hidden])')!;
  const tab = (id: 'chat' | 'comments' | 'tidy') =>
    host.querySelector<HTMLButtonElement>(`#side-panel-${id}`)!;

  return { host, panel, activePanel, tab, render };
}

function scaleFixture(count: number, checkedAt: (n: number) => boolean): BlockRecord[] {
  return [
    headingBlock('h-overview', 'Overview', 2, 'A'),
    ...Array.from({ length: count }, (_, n) => todoBlock(n, checkedAt(n))),
  ];
}

test('500 to-dos (every third checked) stay within the 1,500-element tabpanel budget', () => {
  const blocks = scaleFixture(500, (n) => n % 3 === 0);
  const { activePanel } = mountTodosPanel(blocks, new Map([['h-overview', '167/500']]));
  const panel = activePanel();
  expect(panel.id).toBe('side-panel-tidy-panel');

  const items = Array.from(panel.querySelectorAll('li'));
  expect(items).toHaveLength(500);
  expect(panel.querySelectorAll('*').length).toBeLessThanOrEqual(ELEMENT_BUDGET);
  // Every unchecked item is a single <li>; every checked item adds only the hidden "Done: " span.
  expect(panel.querySelectorAll('li > *')).toHaveLength(167);
  expect(panel.querySelectorAll('li svg')).toHaveLength(0);

  // Every to-do remains in document order, findable in textContent, with its checked state intact.
  for (let n = 0; n < 500; n += 1) {
    const item = items[n]!;
    const checked = n % 3 === 0;
    const label = `To-do ${n + 1}: check the shared page`;
    expect(item.hasAttribute('data-checked')).toBe(checked);
    expect(item.textContent).toBe(checked ? `${text.tidy.done} ${label}` : label);
  }
});

test('500 checked to-dos still stay within the 1,500-element tabpanel budget', () => {
  const blocks = scaleFixture(500, () => true);
  const { activePanel } = mountTodosPanel(blocks, new Map([['h-overview', '500/500']]));
  const panel = activePanel();
  expect(panel.querySelectorAll('li')).toHaveLength(500);
  expect(panel.querySelectorAll('*').length).toBeLessThanOrEqual(ELEMENT_BUDGET);
});

test('sections, counts, empty fallback, and toggling checked state preserve order and text', () => {
  const initial: BlockRecord[] = [
    todoBlock(0, false, 'A0', 'Before heading task'),
    headingBlock('h-1', 'Overview', 2, 'B0'),
    todoBlock(1, true, 'B1', 'Write the outline'),
    todoBlock(2, false, 'B2', '   '),
    headingBlock('h-2', 'Details', 3, 'C0'),
    todoBlock(3, true, 'C1', 'Check the details'),
  ];
  const { panel, render } = mountTodosPanel(
    initial,
    new Map([
      ['h-1', '2/3'],
      ['h-2', '1/1'],
    ]),
  );

  const sections = Array.from(panel().querySelectorAll('section'));
  expect(sections.map((section) => section.getAttribute('aria-label'))).toEqual([
    text.tidy.untitled,
    'Overview',
    'Details',
  ]);
  expect(sections[0]!.querySelector('.tidy-group-count')?.textContent).toBe('0/1');
  expect(sections[1]!.querySelector('.tidy-group-count')?.textContent).toBe('2/3');
  expect(sections[2]!.getAttribute('data-level')).toBe('3');
  expect(sections[2]!.querySelector('.tidy-group-count')?.textContent).toBe('1/1');

  expect(Array.from(panel().querySelectorAll('li'), (li) => li.textContent)).toEqual([
    'Before heading task',
    `${text.tidy.done} Write the outline`,
    text.tidy.emptyTodo,
    `${text.tidy.done} Check the details`,
  ]);

  // Simulate toggling to-dos on the page: checked state, Done prefix, and counts update in place.
  const toggled: BlockRecord[] = [
    todoBlock(0, true, 'A0', 'Before heading task'),
    headingBlock('h-1', 'Overview', 2, 'B0'),
    todoBlock(1, false, 'B1', 'Write the outline'),
    todoBlock(2, false, 'B2', '   '),
    headingBlock('h-2', 'Details', 3, 'C0'),
    todoBlock(3, true, 'C1', 'Check the details'),
  ];
  render(
    toggled,
    new Map([
      ['h-1', '1/3'],
      ['h-2', '1/1'],
    ]),
  );

  expect(
    panel().querySelectorAll('section')[0]!.querySelector('.tidy-group-count')?.textContent,
  ).toBe('1/1');
  expect(
    panel().querySelectorAll('section')[1]!.querySelector('.tidy-group-count')?.textContent,
  ).toBe('1/3');
  expect(
    Array.from(panel().querySelectorAll('li'), (li) => [
      li.hasAttribute('data-checked'),
      li.textContent,
    ]),
  ).toEqual([
    [true, `${text.tidy.done} Before heading task`],
    [false, 'Write the outline'],
    [false, text.tidy.emptyTodo],
    [true, `${text.tidy.done} Check the details`],
  ]);

  // Empty page shows the empty state.
  render([], new Map());
  expect(panel().querySelector('[data-testid="tidy-empty"]')).not.toBeNull();
  expect(panel().querySelectorAll('li')).toHaveLength(0);
});

test('keyboard navigation reaches the To-dos tab and keeps every item reachable', () => {
  const blocks = scaleFixture(500, (n) => n % 3 === 0);
  const { activePanel, panel, tab } = mountTodosPanel(blocks, new Map(), 'chat');

  expect(activePanel().id).toBe('side-panel-chat-panel');
  expect(panel().hidden).toBe(true);

  const press = (element: HTMLElement, key: string) =>
    act(() => {
      element.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
    });

  // End jumps from Chat straight to To-dos; ArrowLeft returns to Comments; ArrowRight returns to To-dos.
  press(tab('chat'), 'End');
  expect(tab('tidy').getAttribute('aria-selected')).toBe('true');
  expect(document.activeElement).toBe(tab('tidy'));
  expect(activePanel().id).toBe('side-panel-tidy-panel');
  expect(panel().hidden).toBe(false);
  expect(activePanel().querySelectorAll('li')).toHaveLength(500);
  expect(activePanel().querySelectorAll('*').length).toBeLessThanOrEqual(ELEMENT_BUDGET);

  press(tab('tidy'), 'ArrowLeft');
  expect(tab('comments').getAttribute('aria-selected')).toBe('true');
  expect(document.activeElement).toBe(tab('comments'));
  expect(activePanel().id).toBe('side-panel-comments-panel');

  press(tab('comments'), 'ArrowRight');
  expect(tab('tidy').getAttribute('aria-selected')).toBe('true');
  expect(document.activeElement).toBe(tab('tidy'));
  expect(activePanel().id).toBe('side-panel-tidy-panel');

  press(tab('tidy'), 'Home');
  expect(tab('chat').getAttribute('aria-selected')).toBe('true');
  expect(document.activeElement).toBe(tab('chat'));
});
