// @vitest-environment jsdom
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { afterEach, beforeEach, expect, test, vi } from 'vite-plus/test';

// How the page frame reads the reader's selection, run as it ships on a real DOM with a clock the
// test moves: every look at the clock costs `cost` milliseconds (#9049).
const html = readFileSync(join(import.meta.dirname, '../public/renderer.html'), 'utf8');
const region = (start: string, end: string) => {
  const at = html.indexOf(start);
  const to = html.indexOf(end, at);
  if (at < 0 || to < 0) throw new Error(`Missing ${start}`);
  return html.slice(at, to);
};
let cost = 0;
let clock = 0;
const parent = { postMessage: vi.fn() };
const frame = new Function(
  'performance',
  'parent',
  `const renderId = 'render', stopped = false, excluded = 'script,[hidden]';
  const validQuote = (quote) => !!quote?.exact;
  ${region('// BEGIN TEXT MATCHING', '// END TEXT MATCHING')}
  ${region('let selected = JSON', 'const scheduleCapture =')}
  return {
    capture,
    captureFor: (then) => captureFor(then),
    selectionMoved: () => selectionMoved(),
    dropSelection: () => dropSelection(),
  };`,
)({ now: () => (clock += cost) }, parent) as {
  capture(): void;
  captureFor(then: (quote: { exact: string } | null) => void): void;
  selectionMoved(): void;
  dropSelection(): void;
};
const reports = () => parent.postMessage.mock.calls.map(([value]) => value.text as string);
const paragraph = (n: number) => document.querySelectorAll('p')[n]!;
function select(n: number) {
  const range = document.createRange();
  range.selectNodeContents(paragraph(n));
  getSelection()!.removeAllRanges();
  getSelection()!.addRange(range);
}
const words = (n: number) => `Paragraph ${n} has its own sentence.`;

beforeEach(() => {
  vi.useFakeTimers();
  cost = 0;
  document.body.innerHTML = Array.from({ length: 400 }, (_, n) => `<p>${words(n)}</p>`).join('');
  Range.prototype.getBoundingClientRect = () => new DOMRect(1, 2, 3, 4);
  getSelection()!.removeAllRanges();
  frame.capture();
  parent.postMessage.mockClear();
});
afterEach(() => vi.useRealTimers());

test('a selection is reported with its quote and the text around it', () => {
  select(7);
  frame.capture();
  expect(parent.postMessage).toHaveBeenCalledExactlyOnceWith(
    {
      type: 'colab.render.selection',
      renderId: 'render',
      text: words(7),
      selector: { exact: words(7), prefix: words(6).slice(-32), suffix: words(8).slice(0, 32) },
      rect: { x: 1, y: 2, width: 3, height: 4 },
    },
    '*',
  );
});

test('a selection that takes long to read again stays reported', () => {
  select(7);
  frame.capture();
  cost = 0.5;
  frame.capture();
  vi.advanceTimersByTime(10_000);
  expect(reports()).toEqual([words(7)]);
  // Not even one slice of the page is enough, nor the time of a whole reading.
  cost = 60;
  frame.capture();
  vi.advanceTimersByTime(10_000);
  expect(reports()).toEqual([words(7)]);
});

test('on a slow computer a new selection arrives late, not as none', () => {
  cost = 0.5;
  const then = vi.fn();
  select(7);
  frame.captureFor(then);
  expect(reports()).toEqual([]);
  // Scrolling and a second reading meanwhile lose neither the quote nor the step that waits for it.
  frame.selectionMoved();
  frame.capture();
  vi.advanceTimersByTime(10_000);
  expect(reports()).toEqual([words(7)]);
  expect(then).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ exact: words(7) }));
});

test('a selection that is gone is reported as none, and ends a reading under way', () => {
  select(7);
  frame.capture();
  cost = 0.5;
  const then = vi.fn();
  select(8);
  frame.captureFor(then);
  getSelection()!.removeAllRanges();
  frame.dropSelection();
  vi.advanceTimersByTime(10_000);
  expect(reports()).toEqual([words(7), '']);
  expect(then).not.toHaveBeenCalled();
});

test('without a selection a step learns so at once', () => {
  const then = vi.fn();
  frame.captureFor(then);
  expect(then).toHaveBeenCalledExactlyOnceWith(null);
  expect(reports()).toEqual([]);
});

test('a step that waits for a selection nobody could read goes on without a quote', () => {
  select(7);
  frame.capture();
  cost = 60;
  const then = vi.fn();
  frame.captureFor(then);
  vi.advanceTimersByTime(10_000);
  expect(then).toHaveBeenCalledExactlyOnceWith(null);
  expect(reports()).toEqual([words(7)]);
});
