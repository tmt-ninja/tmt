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
  collecting(root: Node): Generator<void, unknown>;
  locating(map: unknown, items: Item[], ranges: (Range | undefined)[]): Generator<void>;
  inSlices(work: Iterator<unknown>, done: () => void): () => void;
  SLICE_MS: number;
  PASS_MS: number;
}
let cost = 0;
let clock = 0;
const matching = new Function(
  'performance',
  'excluded',
  `${html.slice(from, to)}\nreturn { collecting, locating, inSlices, SLICE_MS, PASS_MS };`,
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
  const done = vi.fn<(complete: boolean) => void>();
  let complete = false;
  function* work() {
    const map = yield* matching.collecting(document.body);
    yield* matching.locating(map, items, ranges);
    complete = true;
  }
  const stop = matching.inSlices(work(), () => done(complete));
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

// Everything the frame looks up, in its one pass: the blocks, the comments and the edit locks (#8172).
const uuid = (n: number) => `00000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
const region = (start: string, end: string) => {
  const at = html.indexOf(start);
  if (at < 0) throw new Error(`Missing ${start}`);
  return html.slice(at, html.indexOf(end, at));
};
function framePass(source: string, locks: { id: string; target: Item['selector'] }[] = []) {
  document.body.innerHTML = source;
  const postMessage = vi.fn();
  const drawMarks = vi.fn();
  const highlights = new Map<string, unknown>();
  const anchor = (n: number, exact: string) => ({
    id: String(n),
    selector: { exact, prefix: '', suffix: '' },
  });
  const frame = new Function(
    'performance',
    'excluded',
    'port',
    'drawMarks',
    'CSS',
    'Highlight',
    'boundSource',
    'lockList',
    'thread',
    `const renderId = 'render', stopped = false, quiet = null, unsent = [], schedule = () => {};
    const validQuote = (quote) => !!quote?.exact;
    const parsePage = (text) => new DOMParser().parseFromString(text, 'text/html');
    const requestId = 'comments', questionRequestId = 'blocks';
    const batch = [thread], questionThreads = [thread];
    const questionBlocks = [{ id: '${uuid(1)}', title: 'Which one?' }];
    const reviewBlocks = [{ id: '${uuid(2)}', title: 'Review this' }];
    const readingBlocks = [{ id: '${uuid(3)}', title: 'Read this' }];
    let readingRanges = new Map(), stopPass, resolveAgain;
    ${region('// BEGIN TEXT MATCHING', '// END TEXT MATCHING')}
    ${region("let lockRequestId = '',", '/** The frame')}
    ${region("/** Finds each block's heading", 'function resolveThreadReferences()')}
    ${region('/** Everything the page looks up', '// Until a pass has ended')}
    lockRequestId = 'locks';
    lockBatch = lockList;
    return { match, ranges: () => readingRanges };`,
  )(
    { now: () => (clock += cost) },
    'script,[hidden]',
    { postMessage },
    drawMarks,
    { highlights },
    class {},
    source,
    locks,
    anchor(1, 'Which one?'),
  ) as { match(): void; ranges(): Map<string, Range> };
  return {
    ...frame,
    drawMarks,
    sent: (type: string) =>
      postMessage.mock.calls.map(([value]) => value).filter((value) => value.type === type),
  };
}
const blocks = `<tmt-question data-id="${uuid(1)}"><p data-question>Which one?</p></tmt-question>
<tmt-review data-id="${uuid(2)}"><h2 data-title>Review this</h2></tmt-review>
<tmt-read data-id="${uuid(3)}"><h2 data-title>Read this</h2></tmt-read>`;
const long = (paragraphs: number) =>
  `${blocks}${Array.from({ length: paragraphs }, (_, n) => `<p>Line ${n} of a long page.</p>`).join('')}`;

test('a slow page finds its question, review and reading over several slices', () => {
  cost = 0.5;
  const { match, sent, ranges, drawMarks } = framePass(long(400));
  match();
  expect(sent('colab.render.questions')).toEqual([]);
  vi.advanceTimersByTime(10_000);
  const [answer, ...more] = sent('colab.render.questions');
  expect(more).toEqual([]);
  expect(answer).toMatchObject({
    requestId: 'blocks',
    questions: [{ id: uuid(1), selector: { exact: 'Which one?' }, threads: ['1'] }],
    reviews: [{ id: uuid(2), selector: { exact: 'Review this' }, threads: [] }],
    readings: [{ id: uuid(3), selector: { exact: 'Read this' }, threads: [] }],
  });
  expect(answer).not.toHaveProperty('limited');
  expect(String(ranges().get(uuid(3)))).toBe('Read this');
  expect(drawMarks).toHaveBeenCalledExactlyOnceWith([expect.any(Range)], false);
});

test('a page too large to read says so for its blocks and its comments', () => {
  const { match, sent, drawMarks } = framePass(blocks + 'x'.repeat(256 * 1024 + 1));
  match();
  vi.advanceTimersByTime(10_000);
  expect(sent('colab.render.questions')).toEqual([
    {
      type: 'colab.render.questions',
      renderId: 'render',
      requestId: 'blocks',
      questions: [],
      reviews: [],
      readings: [],
      limited: true,
    },
  ]);
  expect(drawMarks).toHaveBeenCalledExactlyOnceWith([], true);
});

test('an edit lock that cannot be read leaves the blocks and comments complete', () => {
  const lock = (n: number, exact: string) => ({
    id: uuid(n),
    target: { exact, prefix: '', suffix: '' },
  });
  // "long page" has more candidates in the source than one quote may have.
  const { match, sent, drawMarks } = framePass(long(400), [lock(9, 'long page')]);
  match();
  vi.advanceTimersByTime(10_000);
  expect(sent('colab.render.questions')[0]).not.toHaveProperty('limited');
  expect(drawMarks).toHaveBeenCalledExactlyOnceWith([expect.any(Range)], false);
  expect(sent('colab.render.edit-locks')).toEqual([
    { type: 'colab.render.edit-locks', renderId: 'render', requestId: 'locks', positions: [] },
  ]);
});
