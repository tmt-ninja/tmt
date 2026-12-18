// @vitest-environment jsdom
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { afterEach, beforeEach, expect, test, vi } from 'vite-plus/test';

// The TEXT MATCHING region of the page frame, run as it ships on a real DOM with a clock the test
// moves: every look at the clock costs `cost` milliseconds (#8157).
const html = readFileSync(join(import.meta.dirname, '../public/renderer.html'), 'utf8');
const from = html.indexOf('// BEGIN TEXT MATCHING');
const to = html.indexOf('// END TEXT MATCHING');
if (from < 0 || to <= from) throw new Error('Missing renderer text matching markers');

interface Item {
  id: number;
  selector: { exact: string; prefix: string; suffix: string };
}
interface Matching {
  locating(items: Item[], ranges: (Range | undefined)[]): Iterator<void>;
  inSlices(work: Iterator<unknown>, done: (complete: boolean) => void): () => void;
  SLICE_MS: number;
  PASS_MS: number;
}
let cost = 0;
let clock = 0;
const matching = new Function(
  'performance',
  'excluded',
  `${html.slice(from, to)}\nreturn { locating, inSlices, SLICE_MS, PASS_MS };`,
)({ now: () => (clock += cost) }, 'script,[hidden]') as Matching;

const quote = (id: number, exact = `Paragraph ${id} `): Item => ({
  id,
  selector: { exact, prefix: '', suffix: '' },
});
function page(paragraphs: number) {
  document.body.innerHTML = Array.from(
    { length: paragraphs },
    (_, id) => `<p>Paragraph ${id} has its own sentence and then some ordinary words.</p>`,
  ).join('');
}
/** Starts one pass. `slices` counts the pauses the page had in between. */
function pass(items: Item[]) {
  const ranges: (Range | undefined)[] = [];
  const done = vi.fn();
  const stop = matching.inSlices(matching.locating(items, ranges), done);
  return {
    ranges,
    done,
    stop,
    texts: () => ranges.map((range) => range && String(range)),
    finish() {
      let slices = 1;
      for (; !done.mock.calls.length && slices < 1000; slices++)
        vi.advanceTimersByTime(matching.SLICE_MS);
      return slices;
    },
  };
}
beforeEach(() => {
  vi.useFakeTimers();
  cost = 0;
  page(400);
});
afterEach(() => vi.useRealTimers());
const threads = Array.from({ length: 120 }, (_, id) => quote(id));

test('a page matched within one slice is ready at once', () => {
  const { done, texts } = pass(threads);
  expect(done).toHaveBeenCalledExactlyOnceWith(true);
  expect(texts()).toEqual(threads.map(({ selector }) => selector.exact));
});

test('a slow match goes on over several slices and finds every quote', () => {
  cost = 0.5;
  const { done, texts, finish } = pass(threads);
  expect(done).not.toHaveBeenCalled();
  expect(finish()).toBeGreaterThan(5);
  expect(done).toHaveBeenCalledExactlyOnceWith(true);
  expect(texts()).toEqual(threads.map(({ selector }) => selector.exact));
});

test('a pass ends after its whole budget, with the quotes it found', () => {
  // The text of the page takes most of the budget, and the quotes do not all fit in the rest.
  cost = 1.05;
  const { done, ranges, finish } = pass(threads);
  expect(finish()).toBeLessThanOrEqual(matching.PASS_MS / matching.SLICE_MS + 1);
  expect(done).toHaveBeenCalledExactlyOnceWith(false);
  expect(ranges.length).toBeGreaterThan(0);
  expect(ranges.length).toBeLessThan(threads.length);
  const worked = clock;
  vi.advanceTimersByTime(10_000);
  expect(clock).toBe(worked);
});

test('a stopped pass does nothing more', () => {
  cost = 2;
  const { done, stop } = pass(threads);
  stop();
  vi.advanceTimersByTime(10_000);
  expect(done).not.toHaveBeenCalled();
});

test('a page over the size limit ends the pass, and says so', () => {
  document.body.append('x'.repeat(256 * 1024 + 1));
  const { done, finish } = pass(threads);
  finish();
  expect(done).toHaveBeenCalledExactlyOnceWith(false);
});

test('a quote with too many candidates is ambiguous alone', () => {
  const { done, texts } = pass([quote(0, 'ordinary'), quote(7)]);
  expect(done).toHaveBeenCalledExactlyOnceWith(true);
  expect(texts()).toEqual([undefined, 'Paragraph 7 ']);
});

test('equal quotes are found one by one', () => {
  // Messages from the app keep object identity, so one quote sent twice arrives as one object.
  const same = quote(7);
  const { ranges } = pass([same, same]);
  expect(ranges).toHaveLength(2);
  expect(ranges[0]).not.toBe(ranges[1]);
});
