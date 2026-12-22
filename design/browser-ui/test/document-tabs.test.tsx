// @vitest-environment jsdom
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, expect, it, vi } from 'vite-plus/test';
import {
  BrowserDocumentTabs,
  DOCUMENT_TAB_WIDTH,
  DOCUMENT_TABS_MORE_WIDTH,
  documentTabsLayout,
  type BrowserDocumentTab,
} from '../src/document-tabs.js';

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const tabs: BrowserDocumentTab[] = Array.from({ length: 9 }, (_, index) => ({
  id: `p${index + 1}`,
  title: `Page ${index + 1}`,
}));
const ids = (list: readonly BrowserDocumentTab[]) => list.map((tab) => tab.id);
// Six tabs with their gaps and the row's edges beside the overflow button: the storyboard's 1440
// frame with nine open.
const six = 6 * (DOCUMENT_TAB_WIDTH + 2) + 6 + DOCUMENT_TABS_MORE_WIDTH;

it('draws as many tabs as fit beside the overflow button and keeps the current one (#7522)', () => {
  expect(documentTabsLayout(tabs.slice(0, 3), 'p1', six)).toEqual({
    shown: tabs.slice(0, 3),
    hidden: [],
  });
  const nine = documentTabsLayout(tabs, 'p2', six);
  expect(ids(nine.shown)).toEqual(['p1', 'p2', 'p3', 'p4', 'p5', 'p6']);
  expect(ids(nine.hidden)).toEqual(['p7', 'p8', 'p9']);
  // A current tab in the list takes the row's last place; the one it replaced waits in the list.
  const late = documentTabsLayout(tabs, 'p8', six);
  expect(ids(late.shown)).toEqual(['p1', 'p2', 'p3', 'p4', 'p5', 'p8']);
  expect(ids(late.hidden)).toEqual(['p6', 'p7', 'p9']);
  // Tabs are as wide as their titles, so short ones leave room for more.
  const short = documentTabsLayout(tabs, 'p1', six, (tab) => (tab.id === 'p2' ? 200 : 100));
  expect(ids(short.hidden)).toEqual([]);
  const wide = documentTabsLayout(tabs, 'p9', six, (tab) => (tab.id === 'p9' ? 200 : 150));
  expect(ids(wide.shown)).toEqual(['p1', 'p2', 'p3', 'p4', 'p5', 'p9']);
  // However narrow, one tab stays on the row.
  expect(ids(documentTabsLayout(tabs, 'p9', 10).shown)).toEqual(['p9']);
});

let host: HTMLElement | undefined;
afterEach(() => {
  host?.remove();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it('opens, closes and moves between tabs from the keyboard, and lists the rest', () => {
  const onSelect = vi.fn();
  const onClose = vi.fn();
  // jsdom lays nothing out: a desktop-wide strip, measured once.
  vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(1440);
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
    },
  );
  host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  const list = tabs.map((tab, index) => (index === 8 ? { ...tab, attention: true } : tab));
  act(() =>
    root.render(
      <BrowserDocumentTabs
        tabs={list.slice(0, 3)}
        current="p2"
        label="Open pages"
        onSelect={onSelect}
        onClose={onClose}
      />,
    ),
  );
  const strip = host.querySelector<HTMLElement>('[role="tablist"]')!;
  const named = () => [...host!.querySelectorAll('[role="tab"]')].map((tab) => tab.textContent);
  expect(named()).toEqual(['Page 1', 'Page 2', 'Page 3']);
  expect(strip.getAttribute('aria-label')).toBe('Open pages');
  const selected = host.querySelector('[aria-selected="true"]')!;
  expect(selected.getAttribute('tabindex')).toBe('0');
  const key = (name: string) =>
    act(() => {
      (document.activeElement ?? strip).dispatchEvent(
        new KeyboardEvent('keydown', { key: name, bubbles: true }),
      );
    });
  act(() => (selected as HTMLElement).focus());
  key('ArrowRight');
  expect(document.activeElement?.textContent).toBe('Page 3');
  key('Enter');
  expect(onSelect).toHaveBeenLastCalledWith('p3');
  key('Home');
  key('Delete');
  expect(onClose).toHaveBeenLastCalledWith('p1');
  // A tab's close button names the page and never opens it.
  act(() => host!.querySelector<HTMLButtonElement>('[aria-label="Close Page 3"]')!.click());
  expect(onClose).toHaveBeenLastCalledWith('p3');
  expect(onSelect).toHaveBeenCalledTimes(1);
  // Nine open at 1440: eight fit beside "+1", whose page needs the reader, so "+1" carries the dot.
  act(() =>
    root.render(
      <BrowserDocumentTabs
        tabs={list}
        current="p2"
        label="Open pages"
        onSelect={onSelect}
        onClose={onClose}
      />,
    ),
  );
  expect(named()).toHaveLength(8);
  const more = host.querySelector<HTMLButtonElement>('[aria-label="1 more tab"]')!;
  expect(more.querySelector('.tmt-ui-attention-dot')).not.toBeNull();
  act(() => more.click());
  expect(more.getAttribute('aria-expanded')).toBe('true');
  const listed = host.querySelector<HTMLElement>('ul[aria-label="1 more tab"]')!;
  expect(listed.textContent).toBe('Page 9');
  act(() => listed.querySelector('button')!.click());
  expect(onSelect).toHaveBeenLastCalledWith('p9');
  expect(host.querySelector('ul[aria-label="1 more tab"]')).toBeNull();
  root.unmount();
});

it('a phone draws one count button whose sheet lists, switches and closes the pages (#7522)', () => {
  const onSelect = vi.fn();
  const onClose = vi.fn();
  const onCloseOthers = vi.fn();
  vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(240);
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
    },
  );
  host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  const list = tabs.map((tab, index) =>
    index === 1 ? { ...tab, attention: true, kind: 'team' as const } : tab,
  );
  act(() =>
    root.render(
      <BrowserDocumentTabs
        tabs={list}
        current="p1"
        label="Open pages"
        onSelect={onSelect}
        onClose={onClose}
        onCloseOthers={onCloseOthers}
      />,
    ),
  );
  expect(host.querySelector('[role="tablist"]')).toBeNull();
  const count = host.querySelector<HTMLButtonElement>('[aria-label="9 tabs"]')!;
  expect(count.textContent).toBe('9');
  expect(count.querySelector('.tmt-ui-attention-dot')).not.toBeNull();
  act(() => count.click());
  const sheet = host.querySelector<HTMLElement>('[role="dialog"][aria-label="9 tabs"]')!;
  expect(sheet.querySelectorAll('li')).toHaveLength(9);
  // The current page is marked and cannot be closed from here; the others can.
  const currentRow = sheet.querySelector('li[aria-current="page"]')!;
  expect(currentRow.textContent).toBe('Page 1');
  expect(currentRow.querySelector('[aria-label^="Close"]')).toBeNull();
  act(() => sheet.querySelector<HTMLButtonElement>('[aria-label="Close Page 3"]')!.click());
  expect(onClose).toHaveBeenLastCalledWith('p3');
  act(() =>
    [...sheet.querySelectorAll<HTMLButtonElement>('button')]
      .find((button) => button.textContent === 'Close others')!
      .click(),
  );
  expect(onCloseOthers).toHaveBeenLastCalledWith('p1');
  act(() => sheet.querySelectorAll<HTMLButtonElement>('li > button')[1]!.click());
  expect(onSelect).toHaveBeenLastCalledWith('p2');
  expect(host.querySelector('[role="dialog"]')).toBeNull();
  root.unmount();
});

it.each([1440, 240])(
  'dismisses the tab list at %i px on Escape or outside press (#7522)',
  (width) => {
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(width);
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe() {}
        disconnect() {}
      },
    );
    host = document.createElement('div');
    document.body.append(host);
    const root = createRoot(host);
    const select = vi.fn();
    const close = vi.fn();
    act(() =>
      root.render(
        <BrowserDocumentTabs
          tabs={tabs}
          current="p1"
          label="Open pages"
          onSelect={select}
          onClose={close}
        />,
      ),
    );
    const trigger = host.querySelector<HTMLButtonElement>('button[aria-expanded]')!;
    const press = (element: HTMLElement) =>
      act(() => {
        element.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true }));
      });
    act(() => trigger.click());
    const row = host.querySelector<HTMLButtonElement>('li button')!;
    act(() => row.focus());
    press(row);
    expect(trigger.getAttribute('aria-expanded')).toBe('true');
    expect(document.activeElement).toBe(row);
    act(() => {
      row.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
    });
    expect(document.activeElement).toBe(trigger);
    expect(trigger.getAttribute('aria-expanded')).toBe('false');
    expect(host.querySelector('ul')).toBeNull();
    act(() => trigger.click());
    press(trigger);
    expect(trigger.getAttribute('aria-expanded')).toBe('true');
    press(host.querySelector<HTMLElement>('[role="tab"]') ?? document.body);
    expect(trigger.getAttribute('aria-expanded')).toBe('false');
    expect(host.querySelector('ul')).toBeNull();
    expect(select).not.toHaveBeenCalled();
    expect(close).not.toHaveBeenCalled();
    act(() => root.unmount());
  },
);

it('closing a row of the list moves the focus to the row in its place, then to the strip (#8746)', () => {
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
    },
  );
  vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(six);
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({
    width: six,
  } as DOMRect);
  host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  let open = [...tabs];
  const draw = () =>
    root.render(
      <BrowserDocumentTabs
        tabs={open}
        current="p1"
        label="Open pages"
        onSelect={() => {}}
        onClose={(id) => {
          open = open.filter((tab) => tab.id !== id);
          draw();
        }}
      />,
    );
  act(draw);
  act(() => host!.querySelector<HTMLButtonElement>('button[aria-expanded]')!.click());
  const close = (name: string) => {
    const button = host!.querySelector<HTMLButtonElement>(`li button[aria-label="Close ${name}"]`)!;
    act(() => button.focus());
    act(() => button.click());
    return document.activeElement!;
  };
  expect(close('Page 8').getAttribute('aria-label')).toBe('Close Page 9');
  expect(close('Page 9').getAttribute('aria-label')).toBe('Close Page 7');
  // The last hidden page went: every page is on the row, and the list with it is gone.
  expect(close('Page 7').getAttribute('role')).toBe('tab');
  expect(host.querySelector('ul')).toBeNull();
  act(() => root.unmount());
});
