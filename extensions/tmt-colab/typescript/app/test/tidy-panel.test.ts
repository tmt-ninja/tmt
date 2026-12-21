// @vitest-environment jsdom
import { BrowserSidePanel, type BrowserSidePanelProps } from '@tmt/browser-ui/side-rail';
import { act, createElement, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, onTestFinished, test } from 'vite-plus/test';
import type { BlockRecord } from '../src/block-model.js';
import { pageTodoGroups, sectionCountLabels } from '../src/section-view.js';
import { text } from '../src/strings.js';
import { PageAgentSend, TidyTodos } from '../src/tidy-panel.js';

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });

if (typeof globalThis.ResizeObserver === 'undefined') {
  globalThis.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
}

function makeScaleTodoBlocks(count: number): BlockRecord[] {
  return Array.from({ length: count }, (_, index) => ({
    id: `80000000-0000-4000-8000-${String(index).padStart(12, '0')}`,
    type: 'todo',
    parent: 'root',
    pos: `zz${String(index).padStart(4, '0')}`,
    props: { checked: index % 3 === 0 },
    text: `To-do ${index + 1}: check the shared page`,
    marks: [],
    deleted: false,
  }));
}

function mountPanel(
  initialBlocks: BlockRecord[],
  initialTab: 'chat' | 'comments' | 'tidy' = 'chat',
) {
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);

  function Harness({
    blocks,
    counts = new Map<string, string>(),
  }: {
    blocks: BlockRecord[];
    counts?: ReadonlyMap<string, string>;
  }) {
    const [current, setCurrent] = useState<'chat' | 'comments' | 'tidy'>(initialTab);
    const groups = pageTodoGroups(blocks);
    const panelProps: BrowserSidePanelProps = {
      id: 'page-panel',
      open: true,
      label: text.tidy.panel,
      closeLabel: text.discussionClose,
      onDismiss() {},
      focusFallback: () => null,
      tabs: [
        {
          id: 'chat',
          label: 'Chat',
          tabId: 'page-panel-chat',
          panelId: 'page-panel-chat-panel',
        },
        {
          id: 'comments',
          label: text.comments,
          tabId: 'page-panel-comments',
          panelId: 'page-panel-comments-panel',
        },
        {
          id: 'tidy',
          label: text.tidy.tab,
          tabId: 'page-panel-tidy',
          panelId: 'page-panel-tidy-panel',
        },
      ],
      current,
      onTab: (next) => setCurrent(next as 'chat' | 'comments' | 'tidy'),
      children: (tab) =>
        tab.id === 'tidy'
          ? {
              body: createElement(TidyTodos, { groups, counts }),
              footer: createElement(PageAgentSend, {
                label: text.tidy.send('Board agent'),
                disabled: false,
                send() {},
              }),
            }
          : { body: createElement('div', null, tab.label) },
    };
    return createElement(BrowserSidePanel, panelProps);
  }

  let currentBlocks = initialBlocks;
  let currentCounts: ReadonlyMap<string, string> = new Map();

  async function render(blocks = currentBlocks, counts = currentCounts) {
    currentBlocks = blocks;
    currentCounts = counts;
    await act(async () => {
      root.render(createElement(Harness, { blocks, counts }));
    });
  }

  onTestFinished(() => {
    act(() => root.unmount());
    host.remove();
  });

  return { host, render };
}

test('opening the To-dos tab with 500 items stays under the 1,500-element budget while keeping every item in order (#8486)', async () => {
  const blocks = makeScaleTodoBlocks(500);
  const { host, render } = mountPanel(blocks, 'chat');
  await render();

  const todosTab = host.querySelector<HTMLButtonElement>('#page-panel-tidy')!;
  await act(async () => {
    todosTab.click();
  });

  const activePanel = host.querySelector<HTMLElement>('[role="tabpanel"]:not([hidden])')!;
  expect(activePanel.id).toBe('page-panel-tidy-panel');

  const descendantCount = activePanel.querySelectorAll('*').length;
  expect(descendantCount).toBeLessThan(1500);

  const items = [...activePanel.querySelectorAll<HTMLLIElement>('li')];
  expect(items).toHaveLength(500);
  // Each to-do renders only its <li> (plus one visually-hidden "Done:" span when checked).
  expect(items.every((item) => item.querySelectorAll('*').length <= 1)).toBe(true);
  expect(items[0]!.hasAttribute('data-checked')).toBe(true);
  expect(items[0]!.textContent).toBe(`${text.tidy.done} To-do 1: check the shared page`);
  expect(items[1]!.hasAttribute('data-checked')).toBe(false);
  expect(items[1]!.textContent).toBe('To-do 2: check the shared page');
  expect(items[499]!.hasAttribute('data-checked')).toBe(false);
  expect(items[499]!.textContent).toBe('To-do 500: check the shared page');
  // Every item stays in DOM order and is findable via textContent (in-page search).
  expect(items.every((item, index) => item.textContent?.includes(`To-do ${index + 1}:`))).toBe(
    true,
  );
  // Pre-heading group count reflects 167/500 checked items (indices 0, 3, 6, ..., 498).
  expect(activePanel.querySelector('.tidy-group-count')?.textContent).toBe('167/500');
});

test('toggling a to-do checked state updates its state, accessible prefix, and count without changing order (#8486)', async () => {
  const blocks = makeScaleTodoBlocks(500);
  const { host, render } = mountPanel(blocks, 'tidy');
  await render();

  const activePanel = () => host.querySelector<HTMLElement>('[role="tabpanel"]:not([hidden])')!;
  // Toggle item 1 (index 0: checked -> unchecked) and item 2 (index 1: unchecked -> checked).
  const toggled = blocks.map((block, index) =>
    index === 0
      ? { ...block, props: { ...block.props, checked: false } }
      : index === 1
        ? { ...block, props: { ...block.props, checked: true } }
        : block,
  );
  await render(toggled);

  const items = [...activePanel().querySelectorAll<HTMLLIElement>('li')];
  expect(items).toHaveLength(500);
  expect(items[0]!.hasAttribute('data-checked')).toBe(false);
  expect(items[0]!.textContent).toBe('To-do 1: check the shared page');
  expect(items[1]!.hasAttribute('data-checked')).toBe(true);
  expect(items[1]!.textContent).toBe(`${text.tidy.done} To-do 2: check the shared page`);
  expect(activePanel().querySelector('.tidy-group-count')?.textContent).toBe('167/500');
  expect(activePanel().querySelectorAll('*').length).toBeLessThan(1500);

  // Check one more item (index 2: unchecked -> checked) and verify count increments to 168/500.
  const moreChecked = toggled.map((block, index) =>
    index === 2 ? { ...block, props: { ...block.props, checked: true } } : block,
  );
  await render(moreChecked);
  expect(activePanel().querySelector('.tidy-group-count')?.textContent).toBe('168/500');
  expect(activePanel().querySelectorAll('*').length).toBeLessThan(1500);
});

test('keyboard navigation switches between tabs and reaches the To-dos tab and its Send action (#8486)', async () => {
  const blocks = makeScaleTodoBlocks(500);
  const { host, render } = mountPanel(blocks, 'chat');
  await render();

  const chatTab = host.querySelector<HTMLButtonElement>('#page-panel-chat')!;
  const commentsTab = host.querySelector<HTMLButtonElement>('#page-panel-comments')!;
  const todosTab = host.querySelector<HTMLButtonElement>('#page-panel-tidy')!;

  chatTab.focus();
  await act(async () => {
    chatTab.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }));
  });
  expect(commentsTab.getAttribute('aria-selected')).toBe('true');

  await act(async () => {
    commentsTab.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }));
  });
  expect(todosTab.getAttribute('aria-selected')).toBe('true');
  expect(document.activeElement).toBe(todosTab);
  expect(host.querySelector('#page-panel-tidy-panel')?.hasAttribute('hidden')).toBe(false);
  expect(host.querySelector('#page-panel-chat-panel')?.hasAttribute('hidden')).toBe(true);

  const sendButton = host.querySelector<HTMLButtonElement>('#page-panel-tidy-panel button')!;
  expect(sendButton.disabled).toBe(false);
  sendButton.focus();
  expect(document.activeElement).toBe(sendButton);

  todosTab.focus();
  await act(async () => {
    todosTab.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }));
  });
  expect(commentsTab.getAttribute('aria-selected')).toBe('true');

  await act(async () => {
    commentsTab.dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true }));
  });
  expect(chatTab.getAttribute('aria-selected')).toBe('true');

  await act(async () => {
    chatTab.dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true }));
  });
  expect(todosTab.getAttribute('aria-selected')).toBe('true');
});

test('section headings, subsection nesting, and empty state remain intact', async () => {
  const headingBlocks: BlockRecord[] = [
    {
      id: 'h-overview',
      type: 'heading',
      parent: 'root',
      pos: 'a0',
      props: { level: 2 },
      text: 'Overview',
      marks: [],
      deleted: false,
    },
    {
      id: 't-1',
      type: 'todo',
      parent: 'root',
      pos: 'a1',
      props: { checked: true },
      text: 'Write the outline',
      marks: [],
      deleted: false,
    },
    {
      id: 'h-details',
      type: 'heading',
      parent: 'root',
      pos: 'a2',
      props: { level: 3 },
      text: 'Details',
      marks: [],
      deleted: false,
    },
    {
      id: 't-2',
      type: 'todo',
      parent: 'root',
      pos: 'a3',
      props: { checked: false },
      text: '  ',
      marks: [],
      deleted: false,
    },
  ];
  const counts = sectionCountLabels(
    [
      { id: 'h-overview', title: 'Overview', level: 2, state: 'working', done: 1, total: 2 },
      { id: 'h-details', title: 'Details', level: 3, state: 'not-started', done: 0, total: 1 },
    ],
    [],
  );
  const { host, render } = mountPanel(headingBlocks, 'tidy');
  await render(headingBlocks, counts);

  const sections = [...host.querySelectorAll<HTMLElement>('.tidy-group')];
  expect(sections).toHaveLength(2);
  expect(sections[0]!.getAttribute('aria-label')).toBe('Overview');
  expect(sections[0]!.hasAttribute('data-level')).toBe(false);
  expect(sections[0]!.querySelector('.tidy-group-count')?.textContent).toBe('1/2');
  expect(sections[1]!.getAttribute('aria-label')).toBe('Details');
  expect(sections[1]!.getAttribute('data-level')).toBe('3');
  expect(sections[1]!.querySelector('li')?.textContent).toBe(text.tidy.emptyTodo);

  await render([], new Map());
  expect(host.querySelector('[data-testid="tidy-empty"]')).not.toBeNull();
});
