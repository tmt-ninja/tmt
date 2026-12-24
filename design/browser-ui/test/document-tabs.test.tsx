// @vitest-environment jsdom
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, expect, it, vi } from 'vite-plus/test';
import {
  BrowserDocumentTabs,
  DOCUMENT_TAB_MAX_WIDTH,
  DOCUMENT_TAB_MIN_WIDTH,
  documentTabsCompact,
  documentTabsLayout,
  type BrowserDocumentTab,
} from '../src/document-tabs.js';
import { orderAfterMove } from '../src/document-tabs-order.js';

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const tabs: BrowserDocumentTab[] = Array.from({ length: 9 }, (_, index) => ({
  id: `p${index + 1}`,
  title: `Page ${index + 1}`,
}));
const ids = (list: readonly BrowserDocumentTab[]) => list.map((tab) => tab.id);
// Six tabs beside the overflow button, a little short of a seventh.
const six = 7 * (DOCUMENT_TAB_MIN_WIDTH + 2);

it('draws as many tabs as fit beside the overflow button and keeps the current one (#7522)', () => {
  expect(documentTabsLayout(tabs.slice(0, 3), 'p1', six)).toEqual({
    shown: tabs.slice(0, 3),
    hidden: [],
    tabWidth: DOCUMENT_TAB_MAX_WIDTH,
  });
  const nine = documentTabsLayout(tabs, 'p2', six);
  expect(ids(nine.shown)).toEqual(['p1', 'p2', 'p3', 'p4', 'p5', 'p6']);
  expect(ids(nine.hidden)).toEqual(['p7', 'p8', 'p9']);
  // A current tab in the list takes the row's last place; the one it replaced waits in the list.
  const late = documentTabsLayout(tabs, 'p8', six);
  expect(ids(late.shown)).toEqual(['p1', 'p2', 'p3', 'p4', 'p5', 'p8']);
  expect(ids(late.hidden)).toEqual(['p6', 'p7', 'p9']);
  // Called back while it is drawn in order, it keeps that place.
  expect(ids(documentTabsLayout(tabs, 'p2', six).shown)).toEqual(ids(nine.shown));
  // However narrow, one tab stays on the row.
  expect(ids(documentTabsLayout(tabs, 'p9', 10).shown)).toEqual(['p9']);
});

it('draws a lone tab where it fits, and one button for more in the same room', () => {
  expect(documentTabsCompact(240, 1, false)).toBe(false);
  expect(documentTabsCompact(240, 2, false)).toBe(true);
  expect(documentTabsCompact(64, 1, false)).toBe(true);
  expect(documentTabsCompact(392, 2, false)).toBe(false);
  // A phone always has the button.
  expect(documentTabsCompact(358, 1, true)).toBe(true);
});

it('keeps the sheet open down to one tab, which then stands on the row with the focus', () => {
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
    },
  );
  vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(240);
  const host = document.body.appendChild(document.createElement('div'));
  const root = createRoot(host);
  const draw = (count: number) =>
    act(() =>
      root.render(
        <BrowserDocumentTabs
          tabs={tabs.slice(0, count)}
          current="p1"
          label="Open pages"
          onSelect={vi.fn()}
          onClose={vi.fn()}
        />,
      ),
    );
  draw(2);
  act(() => host.querySelector<HTMLElement>('button[aria-expanded]')!.click());
  draw(1);
  expect(host.querySelectorAll('[data-document-row]')).toHaveLength(1);
  act(() => void document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' })));
  expect(host.querySelector('[role="dialog"]')).toBeNull();
  expect(document.activeElement).toBe(host.querySelector('[data-document-tab="p1"]'));
  act(() => root.unmount());
  host.remove();
});

it('makes every tab equally wide from their number and the room alone (#8815)', () => {
  const width = (count: number, room: number, guest?: string) =>
    documentTabsLayout(tabs.slice(0, count), guest, room).tabWidth;
  // Room for all: as wide as a tab gets. Less: they share it, down to the narrowest.
  expect(width(4, 1440)).toBe(DOCUMENT_TAB_MAX_WIDTH);
  expect(width(7, 1100)).toBe(Math.floor((1100 - 6) / 7) - 2);
  expect(width(9, 1100)).toBeGreaterThanOrEqual(DOCUMENT_TAB_MIN_WIDTH);
  // Titles, marks and the chosen tab have no say.
  const long = tabs.map((tab) => ({ ...tab, title: tab.title.repeat(20), attention: true }));
  for (const guest of [undefined, 'p2', 'p9'])
    expect(documentTabsLayout(long, guest, 1100).tabWidth).toBe(width(9, 1100));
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
  vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(1300);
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

it.each([1300, 240])(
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
  // A tab closed on the strip leaves the focus to the chosen one, not to the list's button (#8815).
  const strip = host.querySelector<HTMLButtonElement>('[role="tab"] [aria-label="Close Page 2"]')!;
  act(() => strip.focus());
  act(() => strip.click());
  expect(document.activeElement!.getAttribute('data-document-tab')).toBe('p1');
  open = [...tabs];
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

it.each([1300, 240])(
  'one page at %i px has its tab, no close button, and a "+" (#8814)',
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
    const onAdd = vi.fn();
    const onClose = vi.fn();
    const draw = (current?: string) =>
      act(() =>
        root.render(
          <BrowserDocumentTabs
            tabs={[{ ...tabs[0]!, icon: '🧭' }]}
            current={current}
            label="Open pages"
            onSelect={() => {}}
            onClose={onClose}
            add={{ label: 'Open a page in a new tab', onAdd }}
          />,
        ),
      );
    draw('p1');
    const trigger = host.querySelector<HTMLButtonElement>('button[aria-expanded]');
    if (trigger) act(() => trigger.click());
    expect(host.querySelector('[aria-label="Close Page 1"]')).toBeNull();
    expect(host.querySelector('.tmt-ui-document-tab-emoji')!.textContent).toBe('🧭');
    if (trigger) {
      // First in the phone's sheet, which closes; the focus goes back to the sheet's own button.
      const first = host.querySelector<HTMLButtonElement>('[role="dialog"] li button')!;
      expect(first.textContent).toBe('Open a page in a new tab');
      act(() => first.click());
      expect(host.querySelector('[role="dialog"]')).toBeNull();
      expect(onAdd).toHaveBeenCalledWith(trigger);
    } else {
      act(() =>
        host!
          .querySelector('[role="tab"]')!
          .dispatchEvent(new KeyboardEvent('keydown', { key: 'Delete', bubbles: true })),
      );
      expect(onClose).not.toHaveBeenCalled();
      const plus = host.querySelector<HTMLButtonElement>(
        '[aria-label="Open a page in a new tab"]',
      )!;
      act(() => plus.click());
      expect(onAdd).toHaveBeenCalledWith(plus);
      // Beside a list, where no page is on screen, a lone tab closes.
      draw();
      expect(host.querySelector('[aria-label="Close Page 1"]')).not.toBeNull();
    }
    root.unmount();
  },
);

it('a moved tab keeps the row its tabs and the list its order (#8819)', () => {
  const all = ids(tabs);
  // p8 is current and drawn at the end of a row of six; p6, p7 and p9 wait.
  const row = ['p1', 'p2', 'p3', 'p4', 'p5', 'p8'];
  expect(orderAfterMove(all, row, 'p8', 0)).toEqual([
    'p8',
    'p1',
    'p2',
    'p3',
    'p4',
    'p5',
    'p6',
    'p7',
    'p9',
  ]);
  const moved = orderAfterMove(all, row, 'p1', 3);
  expect(moved).toEqual(['p2', 'p3', 'p4', 'p1', 'p5', 'p8', 'p6', 'p7', 'p9']);
  const next = moved.map((id) => tabs.find((tab) => tab.id === id)!);
  expect(ids(documentTabsLayout(next, 'p8', six).shown)).toEqual(moved.slice(0, 6));
});

it('drags a tab to another place, and by keyboard (#8819)', () => {
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
    },
  );
  vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(1200);
  host = document.body.appendChild(document.createElement('div'));
  const root = createRoot(host);
  const onSelect = vi.fn();
  const onOrder = vi.fn();
  // jsdom has no pointer capture: a drag keeps the pointer, also over a page's own frame.
  const capture = vi.fn();
  HTMLElement.prototype.setPointerCapture = capture;
  const order = {
    onOrder,
    up: 'Move up',
    down: 'Move down',
    actions: (title: string) => `Move ${title}`,
    moved: (title: string, place: number, count: number) => `${title}: ${place} of ${count}`,
  };
  const draw = (list: readonly BrowserDocumentTab[]) =>
    act(() =>
      root.render(
        <BrowserDocumentTabs
          tabs={list}
          current="p1"
          label="Open pages"
          onSelect={onSelect}
          onClose={vi.fn()}
          order={order}
        />,
      ),
    );
  const four = tabs.slice(0, 4);
  draw(four);
  const row = () => [...host!.querySelectorAll<HTMLElement>('[role="tab"]')];
  const names = () => row().map((tab) => tab.dataset.documentTab);
  const pointer = (target: EventTarget, type: string, clientX: number, pointerType = 'touch') => {
    const event = new MouseEvent(type, { bubbles: true, cancelable: true, clientX });
    Object.assign(event, { pointerId: 1, isPrimary: true, pointerType });
    act(() => void target.dispatchEvent(event));
  };
  const step = DOCUMENT_TAB_MAX_WIDTH + 2;
  const shifts = () => row().map((tab) => tab.style.transform);

  // Less than a drag: the press opens the tab.
  pointer(row()[1]!, 'pointerdown', 100);
  pointer(document, 'pointermove', 102);
  pointer(document, 'pointerup', 102);
  act(() => row()[1]!.click());
  expect(onSelect).toHaveBeenCalledWith('p2');
  onSelect.mockClear();
  expect(capture).not.toHaveBeenCalled();

  // Two places to the right: those it passes make room, and the click that ends it opens nothing.
  pointer(row()[0]!, 'pointerdown', 100);
  pointer(document, 'pointermove', 100 + 2 * step);
  expect(shifts()).toEqual([
    `translateX(${2 * step}px)`,
    `translateX(${-step}px)`,
    `translateX(${-step}px)`,
    '',
  ]);
  expect(capture).toHaveBeenCalledTimes(1);
  pointer(document, 'pointerup', 100 + 2 * step);
  act(() => row()[2]!.click());
  expect(onOrder).toHaveBeenLastCalledWith(['p2', 'p3', 'p1', 'p4']);
  expect(onSelect).not.toHaveBeenCalled();
  // It stands there at once, before the host has the new order, and the move is said.
  expect(names()).toEqual(['p2', 'p3', 'p1', 'p4']);
  expect(shifts()).toEqual(['', '', '', '']);
  expect(host.querySelector('[role="status"]')!.textContent).toBe('Page 1: 3 of 4');
  draw([four[1]!, four[2]!, four[0]!, four[3]!]);
  expect(names()).toEqual(['p2', 'p3', 'p1', 'p4']);
  // The host's word is the last: its old order comes back when the address does.
  draw(four);
  expect(names()).toEqual(['p1', 'p2', 'p3', 'p4']);

  // A mouse chooses the tab on its press, once, and goes on to drag it.
  pointer(row()[1]!, 'pointerdown', 300, 'mouse');
  expect(onSelect.mock.calls).toEqual([['p2']]);
  pointer(document, 'pointermove', 300 + step, 'mouse');
  pointer(document, 'pointerup', 300 + step, 'mouse');
  act(() => row()[2]!.click());
  expect(onOrder).toHaveBeenLastCalledWith(['p1', 'p3', 'p2', 'p4']);
  expect(onSelect).toHaveBeenCalledTimes(1);
  draw([four[0]!, four[2]!, four[1]!, four[3]!]);
  draw(four);

  // The page may stay for now, as while its text is stored: the click of the press asks no more.
  onSelect.mockClear();
  pointer(row()[1]!, 'pointerdown', 300, 'mouse');
  pointer(document, 'pointerup', 300, 'mouse');
  act(() => {
    row()[1]!.dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 1 }));
  });
  expect(onSelect.mock.calls).toEqual([['p2']]);
  // A click by keyboard or screen reader has no press and opens the tab, also after a press that was
  // let go beside it and so had no click of its own.
  onSelect.mockClear();
  pointer(row()[1]!, 'pointerdown', 300, 'mouse');
  pointer(document, 'pointerup', 900, 'mouse');
  expect(onSelect).toHaveBeenCalledTimes(1);
  act(() => row()[1]!.click());
  expect(onSelect.mock.calls).toEqual([['p2'], ['p2']]);
  // The same after a drag the system took over.
  onSelect.mockClear();
  pointer(row()[1]!, 'pointerdown', 300);
  pointer(document, 'pointermove', 340);
  pointer(document, 'pointercancel', 340);
  act(() => row()[1]!.click());
  expect(onSelect.mock.calls).toEqual([['p2']]);

  // Escape puts it back.
  onOrder.mockClear();
  pointer(row()[3]!, 'pointerdown', 500);
  pointer(document, 'pointermove', 500 - step);
  act(() => void document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' })));
  pointer(document, 'pointerup', 500 - step);
  expect(onOrder).not.toHaveBeenCalled();
  expect(names()).toEqual(['p1', 'p2', 'p3', 'p4']);

  // The keyboard moves the focused tab, which keeps the focus; the ends stop it.
  const press = (key: string) =>
    act(
      () =>
        void document.activeElement!.dispatchEvent(
          new KeyboardEvent('keydown', { key, ctrlKey: true, shiftKey: true, bubbles: true }),
        ),
    );
  act(() => row()[0]!.focus());
  press('ArrowLeft');
  expect(onOrder).not.toHaveBeenCalled();
  press('ArrowRight');
  expect(onOrder).toHaveBeenLastCalledWith(['p2', 'p1', 'p3', 'p4']);
  expect((document.activeElement as HTMLElement).dataset.documentTab).toBe('p1');
  act(() => root.unmount());
});
