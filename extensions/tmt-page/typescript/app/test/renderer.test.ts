import { readFileSync } from 'node:fs';
import { runInNewContext } from 'node:vm';
import { expect, test, vi } from 'vite-plus/test';
import { minifyRendererHtml } from '../vite.config.js';
import { shareParentPageViews } from '../src/parent-page-view.js';
import {
  admitOutline,
  isRenderRectangle,
  MAX_RENDER_SOURCE_BYTES,
  mockupRendererUrl,
  mountRenderer,
  rendererUrl,
  sourceFrameKey,
  usesColabPageUi,
} from '../src/renderer.js';

const html = readFileSync(new URL('../public/renderer.html', import.meta.url), 'utf8');
const script = html.match(/<script>([\s\S]*?)<\/script>/)![1];
test('the frame outline admits only bounded current snapshots', () => {
  const entry = { level: 2, text: 'A heading', top: 120 };
  const report = {
    type: 'colab.render.outline',
    renderId: 'current',
    snapshot: 2,
    entries: [entry],
  };
  expect(admitOutline(report, 'current', 1)).toEqual({ snapshot: 2, entries: [entry] });
  for (const invalid of [
    { ...report, renderId: 'old' },
    { ...report, snapshot: 1 },
    { ...report, entries: Array(201).fill(entry) },
    { ...report, entries: [{ ...entry, level: 4 }] },
    { ...report, entries: [{ ...entry, text: 'x'.repeat(257) }] },
    { ...report, entries: [{ ...entry, top: Infinity }] },
    { ...report, entries: [{ ...entry, extra: true }] },
  ])
    expect(admitOutline(invalid, 'current', 1)).toBeNull();
});
test('selection and saved-anchor rectangles share exact bounded cosmetic admission', () => {
  const rect = { x: 12, y: 40, width: 200, height: 24 };
  expect(isRenderRectangle(rect)).toBe(true);
  for (const invalid of [
    null,
    [],
    { ...rect, extra: true },
    { ...rect, width: -1 },
    { ...rect, x: 1_000_001 },
    { ...rect, y: NaN },
    { ...rect, height: Infinity },
    { ...rect, x: '12' },
    { x: 12, y: 40, width: 200 },
  ])
    expect(isRenderRectangle(invalid)).toBe(false);
});
test('paint ordinals reject malformed, duplicate and out-of-count batches', () => {
  const owner = script.slice(script.indexOf('const validQuote ='), script.indexOf('let batch ='));
  const admit = runInNewContext(`${owner}; validHighlightAnchors`, {
    utf8: new TextEncoder(),
  }) as (anchors: unknown, count: unknown) => boolean;
  const first = { id: 'one', selector: { exact: 'A quote', prefix: '', suffix: '' }, ordinal: 1 };
  expect(admit([first, { ...first, id: 'two', ordinal: 3 }], 3)).toBe(true);
  expect(admit([], 0)).toBe(true);
  for (const ordinal of [
    undefined,
    null,
    0,
    -1,
    1.5,
    4,
    NaN,
    Infinity,
    '1',
    Number.MAX_SAFE_INTEGER + 1,
  ])
    expect(admit([{ ...first, ordinal }], 3)).toBe(false);
  for (const count of [-1, 1.5, undefined, null, '3', Infinity])
    expect(admit([first], count)).toBe(false);
  expect(admit([first, { ...first, id: 'two' }], 2)).toBe(false);
  expect(admit([first, { ...first, ordinal: 2 }], 2)).toBe(false);
  expect(admit([{ ...first, label: 'Private comment' }], 1)).toBe(false);
  expect(admit([{ ...first, id: '' }], 1)).toBe(false);
  expect(admit([{ ...first, selector: { ...first.selector, extra: true } }], 1)).toBe(false);
  const { ordinal: _ordinal, ...missing } = first;
  expect(admit([missing], 1)).toBe(false);
});
function bootstrap() {
  const parent = {};
  let listener: ((event: unknown) => void) | undefined;
  const writes: string[] = [];
  const window = {
    parent,
    addEventListener: (_: string, value: typeof listener) => {
      listener = value;
    },
    removeEventListener: (_: string, value: typeof listener) => {
      if (listener === value) listener = undefined;
    },
  };
  runInNewContext(script, {
    window,
    ArrayBuffer,
    TextEncoder,
    DOMParser: class {
      parseFromString() {
        return { querySelector: () => null };
      }
    },
    document: {
      open() {},
      close() {},
      write(value: string) {
        writes.push(value);
      },
    },
  });
  return { parent, window, writes, send: (event: unknown) => listener?.(event) };
}
function message(parent: object, source = '<p>Captured source</p>') {
  const sourceDigest = 'a'.repeat(64);
  return {
    source: parent,
    origin: 'null',
    data: {
      type: 'colab.render.bind',
      renderId: `00000000-0000-4000-8000-000000000001:${sourceDigest}`,
      sourceDigest,
      source,
      theme: 'light',
    },
    ports: [{}],
  };
}
test('only a valid parent message initializes source once, independent of origin', () => {
  const frame = bootstrap();
  frame.send(message({}));
  frame.send({ ...message(frame.parent), data: null });
  frame.send({ ...message(frame.parent), ports: [] });
  frame.send({ ...message(frame.parent), data: { ...message(frame.parent).data, extra: true } });
  for (const theme of [undefined, null, 'auto', 'DARK', ['dark'], {}])
    frame.send({ ...message(frame.parent), data: { ...message(frame.parent).data, theme } });
  const { theme: _theme, ...missingTheme } = message(frame.parent).data;
  frame.send({ ...message(frame.parent), data: missingTheme });
  frame.send({
    ...message(frame.parent),
    data: { ...message(frame.parent).data, renderId: 'stale' },
  });
  expect(frame.writes).toEqual([]);
  frame.send({ ...message(frame.parent), origin: 'https://parent.example' });
  expect(frame.writes).toHaveLength(1);
  expect(frame.writes[0]).toContain('<p>Captured source</p>');
  frame.send(message(frame.parent, '<p>Later source</p>'));
  expect(frame.writes).toHaveLength(1);
});
test('both exact theme values initialize source', () => {
  for (const theme of ['light', 'dark']) {
    const frame = bootstrap();
    frame.send({ ...message(frame.parent), data: { ...message(frame.parent).data, theme } });
    expect(frame.writes).toHaveLength(1);
  }
});
test('renderer admission bounds UTF-8 bytes rather than character count', () => {
  const frame = bootstrap();
  frame.send(message(frame.parent, 'é'.repeat(MAX_RENDER_SOURCE_BYTES / 2 + 1)));
  expect(frame.writes).toEqual([]);
  frame.send(message(frame.parent, 'x'.repeat(MAX_RENDER_SOURCE_BYTES)));
  expect(frame.writes).toHaveLength(1);
});

test('native mounts and the local preview use their own renderer', () => {
  expect(rendererUrl('https://door.example.test/r/abcd/x/colab/read')).toBe(
    'https://door.example.test/r/abcd/x/colab/renderer.html',
  );
  expect(rendererUrl('http://127.0.0.1:4179/')).toBe('http://127.0.0.1:4179/renderer.html');
  // An app loaded from a build's versioned path reads that build's shell, which the browser keeps
  // (#7449); a dev or copied module reads the shell beside the base.
  const version = 'a1'.repeat(32);
  expect(
    rendererUrl(
      'https://door.example.test/r/abcd/x/colab/read',
      `https://door.example.test/r/abcd/x/colab/assets/${version}/colab-module.js`,
    ),
  ).toBe(`https://door.example.test/r/abcd/x/colab/assets/${version}/renderer.html`);
  expect(
    rendererUrl('http://127.0.0.1:4179/', 'http://127.0.0.1:4179/assets/colab-module.js'),
  ).toBe('http://127.0.0.1:4179/renderer.html');
});
const runtime = { scripts: ['window.tmt = Object.freeze({});', 'window.ui = 1;'], style: '' };
const bound = (frame: ReturnType<typeof bootstrap>, extra: Record<string, unknown>) =>
  frame.send({
    ...message(frame.parent),
    data: { ...message(frame.parent).data, ...extra },
  });
test('a bind without a runtime writes the head exactly as before', () => {
  const frame = bootstrap();
  frame.send(message(frame.parent));
  expect(frame.writes).toEqual([
    '<!doctype html><html><head><script>window.__colabRenderStart();delete window.__colabRenderStart;</script></head><body><p>Captured source</p></body></html>',
  ]);
});
test('a bind may carry the bundled runtime, written into the trusted head before the page', () => {
  const styled = { ...runtime, style: '@import "tailwindcss";' };
  for (const extra of [{ runtime: styled }, { runtime: styled, layout: 'column' }]) {
    const frame = bootstrap();
    bound(frame, extra);
    expect(frame.writes).toEqual([
      '<!doctype html><html><head><script>window.__colabRenderStart();delete window.__colabRenderStart;</script>' +
        '<style type="text/tailwindcss">@import "tailwindcss";</style><script>window.tmt = Object.freeze({});</script><script>window.ui = 1;</script>' +
        '<script>window.__colabRuntimeSeal?.();delete window.__colabRuntimeSeal;</script></head><body><p>Captured source</p></body></html>',
    ]);
  }
  // Empty runtime.style omits the Tailwind style block so the compiler does not run (#8043).
  const frame = bootstrap();
  bound(frame, { runtime });
  expect(frame.writes).toEqual([
    '<!doctype html><html><head><script>window.__colabRenderStart();delete window.__colabRenderStart;</script>' +
      '<script>window.tmt = Object.freeze({});</script><script>window.ui = 1;</script>' +
      '<script>window.__colabRuntimeSeal?.();delete window.__colabRuntimeSeal;</script></head><body><p>Captured source</p></body></html>',
  ]);
  // Tokens-only design system (empty script) binds without the JS runtime (#8043).
  const tokensOnly = bootstrap();
  bound(tokensOnly, {
    inlinePreview: true,
    ds: { script: '', style: '@layer tmt-ui{:root{--a:1}}' },
  });
  expect(tokensOnly.writes).toHaveLength(1);
  expect(tokensOnly.writes[0]).toContain(
    '<style>@layer base{*,::before,::after{box-sizing:border-box}body{margin:0}}</style>',
  );
  expect(tokensOnly.writes[0]).toContain(
    '<style data-colab-design-style>@layer tmt-ui{:root{--a:1}}</style></head>',
  );
  expect(tokensOnly.writes[0]).not.toContain('<style type="text/tailwindcss">');
  expect(tokensOnly.writes[0]).not.toContain('__colabRuntimeSeal');
});
test('a bind rejects any binary runtime field, including the old renderer envelope', () => {
  const invalid = [
    null,
    { mime: 'text/plain', bytes: new ArrayBuffer(4) },
    { mime: 'application/wasm', bytes: new Uint8Array(4) },
    { mime: 'application/wasm', bytes: new ArrayBuffer(0) },
    { mime: 'application/wasm', bytes: new ArrayBuffer(614_401) },
    { mime: 'application/wasm', bytes: new ArrayBuffer(4), extra: true },
  ];
  for (const wasm of invalid) {
    const frame = bootstrap();
    bound(frame, { runtime: { ...runtime, wasm } });
    expect(frame.writes).toEqual([]);
  }
  const frame = bootstrap();
  const bytes = new ArrayBuffer(8);
  bound(frame, { runtime: { ...runtime, wasm: { mime: 'application/wasm', bytes } } });
  expect(frame.writes).toEqual([]);
  expect('__colabTakeTerminalBytes' in frame.window).toBe(false);
});

test('the runtime is the theme and 1 to 9 bounded chunk scripts that cannot end their own element', () => {
  const big = (bytes: number) => 'x'.repeat(bytes);
  const MiB = 1024 * 1024;
  const refused: unknown[] = [
    null,
    [],
    'script',
    {},
    { scripts: runtime.scripts },
    { style: '' },
    { ...runtime, extra: true },
    { script: 'window.tmt = 1;', style: '' },
    { scripts: 'window.tmt = 1;', style: '' },
    { scripts: [], style: '' },
    { scripts: Array(10).fill('x'), style: '' },
    { scripts: [1], style: '' },
    { scripts: runtime.scripts, style: null },
    { scripts: [big(MiB + 1)], style: '' },
    { scripts: [big(MiB), big(MiB), big(MiB), 'x'], style: '' },
    { scripts: runtime.scripts, style: big(256 * 1024 + 1) },
    { scripts: ['a', 'a</script><script>b'], style: '' },
    { scripts: ['a</SCRIPT>'], style: '' },
    { scripts: [`a${'<'}!--b`], style: '' },
    { scripts: runtime.scripts, style: 'a</style><b>' },
    { scripts: runtime.scripts, style: 'a</STYLE>' },
    { scripts: runtime.scripts, style: `a${'<'}!--b` },
  ];
  for (const value of refused) {
    const frame = bootstrap();
    bound(frame, { runtime: value });
    expect(frame.writes, JSON.stringify(value)?.slice(0, 80)).toEqual([]);
  }
  const edge = bootstrap();
  bound(edge, {
    runtime: {
      scripts: [big(MiB), big(MiB), big(MiB - 8), ...Array(5).fill('x')],
      style: big(256 * 1024),
    },
  });
  expect(edge.writes).toHaveLength(1);
});
test('the key count allows exactly the optional layout and runtime, nothing else', () => {
  const frame = bootstrap();
  bound(frame, { runtime, extra: true });
  bound(frame, { runtime, layout: 'column', extra: true });
  bound(frame, { layout: 'column', extra: true });
  expect(frame.writes).toEqual([]);
  bound(frame, { runtime: undefined });
  expect(frame.writes).toEqual([]);
});

test('the source part of the frame key: script-free pages share a key, any script keeps its own', () => {
  // A script-free page keeps its key across edits, so an edit updates the open frame (#5022).
  expect(sourceFrameKey('<p>one</p>')).toBe(sourceFrameKey('<p>two</p><style>p{}</style>'));
  // The design-system match is fixed when the frame binds.
  expect(sourceFrameKey('<p>one</p>')).not.toBe(
    sourceFrameKey('<tmt-icon name="check"></tmt-icon>'),
  );
  expect(sourceFrameKey('<p class="tmt-ui-card">a</p>')).toBe(
    sourceFrameKey('<p class="tmt-ui-card">b</p>'),
  );
  // A frame binds the Tailwind compiler only for a page that may use utilities (#6077), so an edit
  // that adds or drops them gets a fresh frame, and edits on either side keep it.
  expect(sourceFrameKey('<p>a</p>')).not.toBe(sourceFrameKey('<p class="p-4">a</p>'));
  expect(sourceFrameKey('<p class="p-4">a</p>')).toBe(
    sourceFrameKey("<p class='flex gap-2'>b</p>"),
  );
  expect(sourceFrameKey('<p class="tmt-ui-card p-4">a</p>')).not.toBe(
    sourceFrameKey('<p class="tmt-ui-card">a</p>'),
  );
  // A page that may hold a script, an inline handler or the runtime marker is keyed by its whole
  // source, so any edit of it mounts a fresh frame.
  for (const scripted of [
    '<script>1</script><p>a</p>',
    '<SCRIPT>1</SCRIPT><p>a</p>',
    '<svg><script>1</script></svg>',
    '<button onclick="go()">a</button>',
    '<img src="x"\nonerror = "go()">',
    '<p title="x"onmouseover="go()">a</p>',
    '<meta name="tmt-colab-runtime" content="react"><p>a</p>',
  ]) {
    expect(sourceFrameKey(scripted)).not.toBe(sourceFrameKey('<p>a</p>'));
    expect(sourceFrameKey(scripted)).not.toBe(sourceFrameKey(`${scripted} `));
  }
});

test('late headings skip preceding text and quotes retain normalized DOM offsets (#7693)', () => {
  const collect = script.slice(
    script.indexOf('// BEGIN TEXT MATCHING'),
    script.indexOf('// END TEXT MATCHING'),
  );
  const match = script.slice(
    script.indexOf('function headingSelector('),
    script.indexOf('/** The frame', script.indexOf('function headingSelector(')),
  );
  const before = { data: 'a'.repeat(8000) + '🌍  ' };
  const title = { data: '  Last\t 🌍' };
  const after = { data: '  End' };
  const nodes = [before, title, after];
  const heading = {
    compareDocumentPosition: vi.fn((node) => (node === before ? 2 : 4)),
    contains: vi.fn((node) => node === title),
  };
  const range = { setStart: vi.fn(), setEnd: vi.fn() };
  const context = {
    document: {
      createTreeWalker: () => ({ nextNode: () => nodes.shift() }),
      createRange: () => range,
    },
    NodeFilter: { SHOW_TEXT: 4 },
    Node: { COMMENT_NODE: 8, DOCUMENT_POSITION_PRECEDING: 2 },
    performance: { now: () => 0 },
    validQuote: () => true,
    heading,
  };
  const selector = runInNewContext(
    `${collect}\n${match}
    const work = collecting(document.body);
    let step = work.next();
    while (!step.done) step = work.next();
    const map = step.value;
    const selector = headingSelector(map, heading, 'Last 🌍');
    for (const step of quoting(map, selector));
    selector`,
    context,
  );
  expect(selector).toEqual({ exact: 'Last 🌍', prefix: 'a'.repeat(30) + '🌍 ', suffix: ' End' });
  expect(range.setStart).toHaveBeenCalledWith(title, 2);
  expect(range.setEnd).toHaveBeenCalledWith(title, title.data.length);
  expect(
    heading.compareDocumentPosition.mock.calls.length + heading.contains.mock.calls.length,
  ).toBeLessThan(32);
});

/** The frame's matching pass with its drawing, over stand-in quotes. `passes` end when told to:
 * after the whole work, or after some of its steps, one for each quote. */
function markPass(batch: { id: string; selector: { exact: string } }[]) {
  const source = script.slice(
    script.indexOf('let stopPass, resolveAgain;'),
    script.indexOf('const schedule = () =>', script.indexOf('function drawMarks(')),
  );
  const noop = () => {};
  const order: string[] = [];
  const range = {
    // A hidden range still resolves in canonical text, without drawing a marker.
    getBoundingClientRect: () => (order.push('measure'), { width: 0, height: 0 }),
    getClientRects: () => [],
  };
  const passes: { end(steps?: number): void; stop: ReturnType<typeof vi.fn> }[] = [];
  const postMessage = vi.fn();
  const schedule = vi.fn();
  const resolve = runInNewContext(`${source}\nresolve`, {
    batch,
    quiet: { id: 'quiet' },
    unsent: [{ state: 'sending' }],
    stopped: false,
    requestId: 'request',
    renderId: 'render',
    hover: null,
    resolveRules: noop,
    resolveThreadReferences: noop,
    resolveSlots: noop,
    resolveParentPageViews: noop,
    markBlocks: noop,
    reportBlocks: noop,
    reportLocks: noop,
    questionRequestId: '',
    lockRequestId: '',
    questionBlocks: [],
    reviewBlocks: [],
    readingBlocks: [],
    lockBatch: [],
    *collecting() {},
    *matchingLocks() {},
    clear: () => order.push('clear'),
    clearMarks: () => order.push('clear'),
    markers: undefined,
    paintSelected: noop,
    schedule,
    *locating(_map: unknown, items: unknown[], ranges: unknown[]) {
      for (const index of items.keys()) {
        order.push('match');
        ranges[index] = range;
        yield;
      }
    },
    inSlices(work: Iterator<void>, done: () => void) {
      const stop = vi.fn();
      const end = (steps = Infinity) => {
        for (let step = 0; step < steps && !work.next().done; step++);
        done();
      };
      passes.push({ end, stop });
      return stop;
    },
    document: { hasFocus: () => false },
    anchorRanges: new Map(),
    port: { postMessage },
    CSS: { highlights: new Map() },
    Highlight: class {},
  }) as (later?: boolean) => void;
  return {
    resolve,
    order,
    passes,
    schedule,
    results: () => postMessage.mock.calls.map(([v]) => v),
  };
}
const marked = Array.from({ length: 120 }, (_, i) => ({
  id: String(i),
  selector: { exact: String(i) },
}));

test('a page is laid out only after every annotation quote is matched (#7744)', () => {
  const { resolve, order, passes, results } = markPass(marked);
  resolve();
  passes[0]!.end();
  expect(order.lastIndexOf('match')).toBe(121);
  expect(order.indexOf('measure')).toBeGreaterThan(121);
  const result = {
    type: 'colab.render.anchors',
    renderId: 'render',
    requestId: 'request',
    resolved: marked.map(({ id }) => id),
    positions: [],
  };
  expect(results()).toEqual([result]);
  // A pass that met a limit reports what it found, and that it did not look everywhere.
  resolve();
  passes[1]!.end(40);
  expect(results()[1]).toEqual({
    ...result,
    resolved: result.resolved.slice(0, 40),
    limited: true,
  });
});

test('marks stay until the next pass ends, which a moving page waits for (#8157)', () => {
  const { resolve, order, passes, schedule, results } = markPass(marked.slice(0, 2));
  resolve();
  expect(order).not.toContain('clear');
  resolve(true);
  resolve(true);
  expect(passes).toHaveLength(1);
  expect(passes[0]!.stop).not.toHaveBeenCalled();
  passes[0]!.end();
  expect(order.filter((step) => step === 'clear')).toHaveLength(1);
  expect(schedule).toHaveBeenCalledOnce();
  // A new request or source does not wait: the running pass is for what the page no longer shows.
  resolve();
  resolve();
  expect(passes).toHaveLength(3);
  expect(passes[1]!.stop).toHaveBeenCalledOnce();
  expect(results()).toHaveLength(1);
});

test('closed details hide body targets through every ancestor but preserve the first summary', () => {
  const start = script.indexOf('function hiddenByClosedDetails(');
  const end = script.indexOf('function resolveSlots()', start);
  const hidden = runInNewContext(`${script.slice(start, end)}; hiddenByClosedDetails`) as (
    target: unknown,
  ) => boolean;
  const outer = {
    localName: 'details',
    open: false,
    parentElement: null,
    children: [] as unknown[],
  };
  const inner = {
    localName: 'details',
    open: true,
    parentElement: outer,
    children: [] as unknown[],
  };
  const target = { parentElement: inner };
  const summary = { localName: 'summary', contains: (node: unknown) => node === target };
  expect(hidden(target)).toBe(true);
  outer.open = true;
  expect(hidden(target)).toBe(false);
  inner.open = false;
  expect(hidden(target)).toBe(true);
  inner.children = [summary];
  expect(hidden(target)).toBe(false);
  outer.open = false;
  expect(hidden(target)).toBe(true);
  outer.children = [summary];
  expect(hidden(target)).toBe(false);
  // Only the first summary is exposed by a closed details element.
  inner.children = [{ localName: 'summary', contains: () => false }, summary];
  expect(hidden(target)).toBe(true);
});

test('unsent paint admits only 64 exact selector/state pairs, never labels or identities', () => {
  const owner = script.slice(script.indexOf('const validQuote ='), script.indexOf('let batch ='));
  const admit = runInNewContext(`${owner}; validUnsent`, { utf8: new TextEncoder() }) as (
    value: unknown,
  ) => boolean;
  const item = { selector: { exact: 'A quote', prefix: '', suffix: '' }, state: 'sending' };
  expect(admit([])).toBe(true);
  expect(admit([item, { ...item, state: 'failed' }])).toBe(true);
  expect(admit(Array.from({ length: 64 }, () => item))).toBe(true);
  for (const invalid of [
    undefined,
    null,
    {},
    [null],
    Array.from({ length: 65 }, () => item),
    [{ ...item, state: 'recorded' }],
    [{ selector: item.selector }],
    [{ ...item, label: 'Private text' }],
    [{ ...item, id: 'thread' }],
    [{ ...item, selector: { ...item.selector, extra: true } }],
    [{ ...item, selector: { ...item.selector, exact: '' } }],
    [{ ...item, selector: { ...item.selector, prefix: 'x'.repeat(33) } }],
  ])
    expect(admit(invalid)).toBe(false);
});

test('parent page views share one subscription and release it after the last slot', () => {
  const stop = vi.fn();
  let publish!: (rows: import('../src/page-view-source.js').PageViewRecord[]) => void;
  let failed!: () => void;
  const source = vi.fn(
    (
      next: (rows: import('../src/page-view-source.js').PageViewRecord[]) => void,
      onError: () => void,
    ) => {
      publish = next;
      failed = onError;
      return stop;
    },
  );
  const shared = shareParentPageViews(source);
  const first = vi.fn(),
    second = vi.fn(),
    firstError = vi.fn(),
    secondError = vi.fn();
  const unsubscribeFirst = shared(first, firstError);
  publish([]);
  const unsubscribeSecond = shared(second, secondError);
  expect(source).toHaveBeenCalledTimes(1);
  expect(second).toHaveBeenCalledWith([]);
  failed();
  expect(firstError).toHaveBeenCalledTimes(1);
  expect(secondError).toHaveBeenCalledTimes(1);
  unsubscribeFirst();
  expect(stop).not.toHaveBeenCalled();
  unsubscribeSecond();
  expect(stop).toHaveBeenCalledTimes(1);
  const third = vi.fn();
  const unsubscribeThird = shared(third, vi.fn());
  expect(third).not.toHaveBeenCalled();
  expect(source).toHaveBeenCalledTimes(2);
  unsubscribeThird();
});

test('mountRenderer ignores frame messages arriving before captureRender resolves and still binds', async () => {
  const realDigest = crypto.subtle.digest.bind(crypto.subtle);
  let releaseDigest!: () => void;
  const digestGate = new Promise<void>((resolve) => {
    releaseDigest = resolve;
  });
  const digestSpy = vi.spyOn(crypto.subtle, 'digest').mockImplementation(async (alg, data) => {
    await digestGate;
    return realDigest(alg, data);
  });

  const listeners = new Map<string, Set<(event: unknown) => void>>();
  const posted: { message: Record<string, unknown>; transfer?: unknown[] }[] = [];
  const contentWindow = {
    postMessage: vi.fn(
      (message: Record<string, unknown>, _origin: string, transfer?: unknown[]) => {
        posted.push({ message, transfer });
      },
    ),
  };
  const frame: Record<string, unknown> = {
    title: '',
    referrerPolicy: '',
    scrolling: '',
    src: '',
    dataset: {} as Record<string, string>,
    style: { height: '' },
    clientWidth: 800,
    clientHeight: 600,
    contentWindow,
    onload: null as (() => void) | null,
    setAttribute: vi.fn(),
    getBoundingClientRect: () => ({ top: 0, left: 0, width: 800, height: 600 }),
    remove: vi.fn(),
  };
  const host = {
    replaceChildren: vi.fn(),
    querySelector: () => null,
    ownerDocument: { baseURI: 'http://localhost/' },
  } as unknown as HTMLElement;

  vi.stubGlobal('location', { pathname: '/', href: 'http://localhost/' });
  vi.stubGlobal(
    'MutationObserver',
    class {
      observe() {}
      disconnect() {}
    },
  );
  vi.stubGlobal(
    'DOMParser',
    class {
      parseFromString() {
        return { querySelectorAll: () => [] };
      }
    },
  );
  vi.stubGlobal('matchMedia', () => ({
    matches: false,
    addEventListener: () => {},
    removeEventListener: () => {},
  }));
  vi.stubGlobal('window', {
    innerWidth: 1440,
    innerHeight: 900,
    scrollX: 0,
    scrollY: 0,
    scrollTo: vi.fn(),
    matchMedia: () => ({
      matches: false,
      addEventListener: () => {},
      removeEventListener: () => {},
    }),
    addEventListener: (type: string, fn: (event: unknown) => void) => {
      let set = listeners.get(type);
      if (!set) {
        set = new Set();
        listeners.set(type, set);
      }
      set.add(fn);
    },
    removeEventListener: (type: string, fn: (event: unknown) => void) => {
      listeners.get(type)?.delete(fn);
    },
  });
  vi.stubGlobal('document', {
    baseURI: 'http://localhost/',
    documentElement: { dataset: {}, scrollHeight: 900 },
    createElement: (tag: string) => {
      if (tag === 'iframe') return frame;
      return { style: {}, dataset: {}, remove: vi.fn() };
    },
  });
  vi.stubGlobal('requestAnimationFrame', () => 0);
  vi.stubGlobal('cancelAnimationFrame', () => {});

  const controller = new AbortController();
  const states: string[] = [];
  try {
    const mountPromise = mountRenderer(host, '<p>early message</p>', {
      signal: controller.signal,
      onState: (state) => states.push(state),
    });

    const messageListeners = [...(listeners.get('message') ?? [])];
    expect(messageListeners.length).toBeGreaterThan(0);

    // Frame posts messages before captureRender resolves: must not throw or change state.
    for (const data of [
      { type: 'colab.render.bound', renderId: 'early-id' },
      { type: 'colab.render.height', renderId: 'early-id', height: 240 },
      { type: 'colab.render.page-link', renderId: 'early-id', target: 'page-1' },
    ]) {
      for (const fn of messageListeners) {
        expect(() => fn({ source: contentWindow, data })).not.toThrow();
      }
    }
    expect(states).toEqual([]);
    expect(posted).toHaveLength(0);

    // Iframe finishes loading before digest resolves, then captureRender resolves.
    const onloadPromise = (frame.onload as (() => Promise<void>) | null)?.();
    releaseDigest();
    const handle = await mountPromise;
    await onloadPromise;

    const renderId = (frame.dataset as Record<string, string>).renderId;
    expect(renderId).toMatch(/^[0-9a-f-]+:[0-9a-f]{64}$/);
    expect(posted).toHaveLength(1);
    expect(posted[0]!.message.type).toBe('colab.render.bind');
    expect(posted[0]!.message.renderId).toBe(renderId);

    // After bind, colab.render.bound with the assigned renderId completes normally.
    for (const fn of listeners.get('message') ?? []) {
      fn({
        source: contentWindow,
        data: { type: 'colab.render.bound', renderId },
      });
    }
    expect(states).toEqual(['ready']);
    void handle;
  } finally {
    controller.abort();
    digestSpy.mockRestore();
    vi.unstubAllGlobals();
  }
});

test('needsColabPageUi skips the 139 KB pageUi stylesheet for pinned-DS and plain mockups only (#8064)', () => {
  const usesDesignMatch = script.match(/const usesDesign = [^;]+;/);
  const predicateMatch = script.match(
    /\/\/ BEGIN NEEDS COLAB PAGE UI([\s\S]*?)\/\/ END NEEDS COLAB PAGE UI/,
  );
  expect(usesDesignMatch).toBeTruthy();
  expect(predicateMatch).toBeTruthy();
  const needsColabPageUi = runInNewContext(
    `${usesDesignMatch![0]}\n${predicateMatch![1]}\nneedsColabPageUi`,
    {},
  ) as (inlinePreview: boolean, hasPinnedDesign: boolean, source: string) => boolean;

  // Full pages always receive Colab's full pageUi stylesheet.
  expect(needsColabPageUi(false, false, '<p>Plain page</p>')).toBe(true);
  expect(needsColabPageUi(false, true, '<tmt-ui-button>Save</tmt-ui-button>')).toBe(true);

  // Mockups with a pinned design system bring their own ds.style and skip pageUi...
  expect(needsColabPageUi(true, true, '<tmt-ui-button>Save</tmt-ui-button>')).toBe(false);
  expect(
    needsColabPageUi(true, true, '<div class="p-4"><tmt-ui-badge>Live</tmt-ui-badge></div>'),
  ).toBe(false);
  // ...unless the mockup directly uses Colab page-UI classes, scope, starter, scripts, or is unsure.
  expect(needsColabPageUi(true, true, '<dialog class="tmt-ui-dialog" open></dialog>')).toBe(true);
  expect(needsColabPageUi(true, true, '<div class="tmt-brand-lockup"></div>')).toBe(true);
  expect(
    needsColabPageUi(true, true, '<div data-tmt-ds-scope><tmt-ui-button>Go</tmt-ui-button></div>'),
  ).toBe(true);
  expect(needsColabPageUi(true, true, '<div class="tmt-starter">Prose</div>')).toBe(true);
  expect(needsColabPageUi(true, true, '<p>Hi</p><script>window.x = 1;</script>')).toBe(true);
  expect(needsColabPageUi(true, true, '<button onclick="open()">Hi</button>')).toBe(true);
  expect(needsColabPageUi(true, true, undefined as unknown as string)).toBe(true);

  // Plain HTML/CSS mockups without Colab UI classes skip pageUi.
  expect(needsColabPageUi(true, false, '<div class="card">Hello</div>')).toBe(false);

  // Mockups without a pinned DS that use Colab's built-in page UI keep pageUi.
  expect(needsColabPageUi(true, false, '<button class="tmt-ui-button">Save</button>')).toBe(true);
  expect(needsColabPageUi(true, false, '<tmt-icon name="check"></tmt-icon>')).toBe(true);

  // The pageUi prefix before @layer tmt-starter{ preserves @layer order and colab-frame canvas rules.
  const pageUiMatch = script.match(/const pageUi =\s*'([\s\S]*?)';/);
  expect(pageUiMatch).toBeTruthy();
  const starterAt = pageUiMatch![1]!.indexOf('@layer tmt-starter{');
  expect(starterAt).toBeGreaterThan(0);
  const prefix = pageUiMatch![1]!.slice(0, starterAt);
  expect(prefix).toContain('@layer colab-frame,tmt-starter,theme,base,tmt-ui,tmt-ds-scope;');
  expect(prefix).toContain(':root[data-colab-design]');
});

test('minifyRendererHtml escapes constant-folded <!-- and rejects unsafe or broken scripts (#8064)', () => {
  // Real renderer.html shrinks, has zero <!-- or </script inside its <script>, and stays valid JS.
  const built = minifyRendererHtml(html);
  expect(built.length).toBeLessThan(html.length);
  const builtScript = built.match(/<script>([\s\S]*?)<\/script>/)![1]!;
  expect(builtScript).not.toMatch(/<!--|<\/script/i);
  expect(() => runInNewContext(`(() => { return; ${builtScript} })()`, {})).not.toThrow();

  // Constant-folded '<' + '!--' and '<' + '/script>' never emit raw <!-- or </script in the
  // <script> body, while still evaluating to the exact strings at runtime.
  const folded = minifyRendererHtml(
    '<!doctype html><body><script>globalThis.__out = "<" + "!--" + "<script>" + "<" + "/script>";</script></body>',
  );
  const foldedScript = folded.match(/<script>([\s\S]*?)<\/script>/)![1]!;
  expect(foldedScript).not.toMatch(/<!--|<\/script/i);
  const sandbox: { __out?: string } = {};
  runInNewContext(foldedScript, sandbox);
  expect(sandbox.__out).toBe('<!--<script></script>');

  // Missing <script> or syntax error fails closed.
  expect(() => minifyRendererHtml('<!doctype html><body>no script</body>')).toThrow();
  expect(() =>
    minifyRendererHtml('<!doctype html><body><script>function (</script></body>'),
  ).toThrow();
});

test('mockup-renderer.html shares the exact bind protocol and minify guard with renderer.html (#8064)', () => {
  const mockupHtml = readFileSync(
    new URL('../public/mockup-renderer.html', import.meta.url),
    'utf8',
  );
  const mockupScript = mockupHtml.match(/<script>([\s\S]*?)<\/script>/)![1]!;
  expect(mockupHtml.length).toBeLessThan(html.length / 4);

  // Minification shrinks mockup-renderer.html, leaves zero <!-- or </script, and stays valid JS.
  const built = minifyRendererHtml(mockupHtml);
  expect(built.length).toBeLessThan(mockupHtml.length);
  const builtScript = built.match(/<script>([\s\S]*?)<\/script>/)![1]!;
  expect(builtScript).not.toMatch(/<!--|<\/script/i);
  expect(() => runInNewContext(`(() => { return; ${builtScript} })()`, {})).not.toThrow();

  // Shared bind admission: accepts valid parent bind, rejects wrong renderId/extra keys/closing </script>.
  const parent = {};
  let listener: ((event: unknown) => void) | undefined;
  const writes: string[] = [];
  const win = {
    parent,
    addEventListener: (_: string, fn: typeof listener) => {
      listener = fn;
    },
    removeEventListener: (_: string, fn: typeof listener) => {
      if (listener === fn) listener = undefined;
    },
  };
  runInNewContext(mockupScript, {
    window: win,
    ArrayBuffer,
    TextEncoder,
    DOMParser: class {
      parseFromString() {
        return { querySelector: () => null };
      }
    },
    document: { open() {}, write: (s: string) => writes.push(s), close() {} },
  });
  const digest = 'a'.repeat(64);
  const renderId = `00000000-0000-4000-8000-000000000001:${digest}`;
  // Rejected: extra key, wrong source, closing </script> in runtime script.
  listener!({
    source: {},
    ports: [{}],
    data: {
      type: 'colab.render.bind',
      renderId,
      sourceDigest: digest,
      source: '<p>x</p>',
      theme: 'light',
    },
  });
  listener!({
    source: parent,
    ports: [{}],
    data: {
      type: 'colab.render.bind',
      renderId,
      sourceDigest: digest,
      source: '<p>x</p>',
      theme: 'light',
      extra: 1,
    },
  });
  listener!({
    source: parent,
    ports: [{}],
    data: {
      type: 'colab.render.bind',
      renderId,
      sourceDigest: digest,
      source: '<p>x</p>',
      theme: 'light',
      runtime: { scripts: ['</script>'], style: '' },
    },
  });
  expect(writes).toHaveLength(0);
  // Accepted: valid bind writes document once and detaches listener.
  listener!({
    source: parent,
    ports: [{}],
    data: {
      type: 'colab.render.bind',
      renderId,
      sourceDigest: digest,
      source: '<tmt-ui-button>Save</tmt-ui-button>',
      theme: 'light',
      inlinePreview: true,
    },
  });
  expect(writes).toHaveLength(1);
  expect(listener).toBeUndefined();

  // Route selection mirrors rendererUrl and fails toward full renderer.html when unsure.
  expect(
    mockupRendererUrl(
      'https://host/r/abc/x/colab/',
      `https://host/r/abc/x/colab/assets/${digest}/app.js`,
    ),
  ).toBe(`https://host/r/abc/x/colab/assets/${digest}/mockup-renderer.html`);
  expect(usesColabPageUi('<tmt-ui-button>Save</tmt-ui-button>', true)).toBe(false);
  expect(usesColabPageUi('<div class="card">Hello</div>', false)).toBe(false);
  expect(usesColabPageUi('<dialog class="tmt-ui-dialog" open></dialog>', true)).toBe(true);
  expect(usesColabPageUi('<div data-tmt-ds-scope></div>', true)).toBe(true);
  expect(usesColabPageUi('<tmt-icon name="check"></tmt-icon>', true)).toBe(true);
  expect(usesColabPageUi('<p>Hi</p><script>1</script>', true)).toBe(true);
});

test('the slim shell carries renderer.html FRAME regions verbatim (#8064)', () => {
  const mockupHtml = readFileSync(
    new URL('../public/mockup-renderer.html', import.meta.url),
    'utf8',
  );
  // One owner: link and anchor forwarding, downloads, images, height, fit, scheme and the parent
  // messages are the page frame's own code, never a second copy that could drift.
  for (const name of ['HELPERS', 'SETUP', 'CORE', 'LINKS', 'MESSAGES']) {
    const region = html.match(
      new RegExp(`[^\\n]*// BEGIN FRAME ${name}\\n[\\s\\S]*?// END FRAME ${name}`),
    )?.[0];
    expect(region, name).toBeDefined();
    expect(mockupHtml.includes(region!), name).toBe(true);
  }
  for (const type of [
    'colab.render.link',
    'colab.render.anchor',
    'colab.render.attachment-download',
  ])
    expect(mockupHtml).toContain(`'${type}'`);
});

test('the shell choice never picks the slim shell for a page the frame would draw with page UI', () => {
  // renderer.html decides page UI after bind; renderer.ts picks the shell before it. The parent's
  // choice must cover every source the frame would need page UI for.
  const region = html.match(
    /\/\/ BEGIN NEEDS COLAB PAGE UI\n([\s\S]*?)\/\/ END NEEDS COLAB PAGE UI/,
  )![1]!;
  const usesDesign = html.match(/const usesDesign = [^\n]+/)![0];
  const needs = runInNewContext(`${usesDesign}\n${region}\nneedsColabPageUi`) as (
    inlinePreview: boolean,
    pinned: boolean,
    source: string,
  ) => boolean;
  const sources = [
    '<div class="card">Hello</div>',
    '<tmt-ui-button>Save</tmt-ui-button>',
    '<dialog class="tmt-ui-dialog" open></dialog>',
    "<p class='x tmt-brand-mark'>a</p>",
    '<div data-tmt-ds-scope></div>',
    '<tmt-icon name="check"></tmt-icon>',
    '<section class="tmt-starter">s</section>',
    '<button onclick="x()">b</button>',
    '<p>Hi</p><script>1</script>',
  ];
  for (const source of sources)
    for (const pinned of [true, false])
      if (needs(true, pinned, source)) expect(usesColabPageUi(source, pinned), source).toBe(true);
});
