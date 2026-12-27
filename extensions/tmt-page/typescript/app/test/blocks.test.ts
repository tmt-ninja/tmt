import { expect, it, vi } from 'vite-plus/test';
import * as Y from 'yjs';
import vectors from '../../../contracts/vectors/blocks-v1.json';
import pageVectors from '../../../contracts/vectors/blocks-page-v1.json';
import { canonical } from '../src/closed.js';
import {
  autolinks,
  onPage,
  richFromRuns,
  validateBlocks,
  validateRich,
  type Mark,
} from '../src/blocks.js';
import { inlineMarkdown } from '../src/block-markdown.js';
import { mockupLayout, mockupScreens, mockupThemed } from '../src/block-parts.js';
import type { BlockRecord } from '../src/block-model.js';
import { validateProjection, type FoldCommand } from '../src/fold-protocol.js';

const page = (blocks: unknown) => ({
  source: '',
  title: 'Blocks',
  pageType: 'blocks' as const,
  blocks: blocks as Record<string, unknown>,
});

// The bare URLs a writer links (#7202), the same cases the native `RichText::autolinks` runs.
it.each(vectors.autolink)('autolinks: $name', ({ text, links, ...rest }) => {
  const marks = ('marks' in rest ? rest.marks : []) as Mark[];
  expect(autolinks(text, marks)).toEqual(links);
});

it('counts scalars across skipped tokens, marked links and mixed closing brackets', () => {
  const before = '😀prefixhttps://no.test\u0085[http://a/🦉] ';
  const link = 'https://b/(子)[🎨]';
  const text = before + '("' + link + '])!\u3000https://c';
  const from = [...before].length + 2;
  const to = from + [...link].length;
  expect(autolinks(text, [{ mark: 'code', from: 24, to: 25 }])).toEqual([
    { from, to, value: link },
    { from: to + 4, to: to + 13, value: 'https://c' },
  ]);
});

// Inline Markdown a writer converts (#7218), the same cases the native `RichText::markdown` runs.
it.each(vectors.markdown)('markdown: $name', (vector) => {
  const { text, expect: expected } = vector;
  const marks = ('marks' in vector ? vector.marks : []) as Mark[];
  const written = ('written' in vector ? vector.written : undefined) as
    | [number, number][]
    | undefined;
  const { s, marks: converted } = inlineMarkdown(text, marks, written);
  expect({ s, marks: converted }).toEqual(expected);
});

it.each(vectors.valid)('accepts: $name', ({ blocks }) => {
  expect(() => validateBlocks(blocks)).not.toThrow();
  expect(() => validateProjection(page(blocks))).not.toThrow();
});

it.each(vectors.invalid)('refuses: $name', ({ blocks }) => {
  expect(() => validateBlocks(blocks)).toThrow();
  expect(() => validateProjection(page(blocks))).toThrow();
});

it('a page of blocks has the root and no template, layout or dashboard value', () => {
  const base = page({});
  expect(() => validateProjection(base)).not.toThrow();
  // Its HTML is empty, or the frozen legacy source of a page converted in place.
  expect(() => validateProjection({ ...base, source: '<p>Old page</p>' })).not.toThrow();
  // Questions, a creator, a state, work, attachments and what it was made from belong to it.
  expect(() => validateProjection({ ...base, pageState: 'done' })).not.toThrow();
  expect(() => validateProjection({ ...base, work: { version: 2, order: [] } })).not.toThrow();
  expect(() => validateProjection({ ...base, attachments: [] })).not.toThrow();
  expect(() => validateProjection({ ...base, fromTemplate: { name: 'report' } })).not.toThrow();
  expect(() => validateProjection({ ...base, convertedAt: 1_794_000_000_000 })).not.toThrow();
  // Where a topic was, and that it has left again.
  const topicOf = { page: '00000000-0000-4000-8000-000000000001', code: 'T-120001' };
  expect(() => validateProjection({ ...base, topicOf })).not.toThrow();
  expect(() => validateProjection({ ...base, topicOf: { ...topicOf, empty: true } })).not.toThrow();
  for (const bad of [
    { ...base, topicOf: { ...topicOf, empty: false } },
    { ...base, topicOf: { ...topicOf, more: true } },
    { ...base, source: '<p>Old page</p>', layout: 'column' },
    { ...base, blocks: undefined },
    { ...base, shell: { version: 1, items: {}, order: [] } },
    { ...base, layout: 'column' },
    { ...base, template: { name: 'x', description: 'y' } },
    { ...base, convertedAt: 'archive' },
    { ...base, convertedAt: -1 },
    { ...base, convertedAt: 1.5 },
    { ...base, convertedAt: 2 ** 53 },
    { source: '', title: 'T', blocks: {} },
    { source: '<p>x</p>', title: 'T', pageType: undefined, blocks: {} },
    { source: '', title: 'T', convertedAt: 1_794_000_000_000 },
  ])
    expect(() => validateProjection(bad), JSON.stringify(bad)).toThrow();
});

it('the actual Worker accepts and refuses the metadata of a page of blocks as the page vectors say', async () => {
  const cases = pageVectors.cases as {
    name: string;
    html?: string;
    blocksRoot?: 'emptied' | 'live';
    meta: Record<string, unknown>;
    valid: boolean;
  }[];
  for (const { name, html, blocksRoot, meta, valid } of cases) {
    const doc = new Y.Doc();
    // A reverted page keeps a `blocks` root a revert could only empty, never drop.
    const entry = '10000000-0000-4000-8000-000000000001';
    if (blocksRoot) {
      doc.transact(() => doc.getMap('blocks').set(entry, new Y.Map()));
      if (blocksRoot === 'emptied') doc.transact(() => doc.getMap('blocks').delete(entry));
    }
    doc.transact(() => {
      const text = doc.getText('html');
      if (html !== undefined) text.insert(0, html);
      const map = doc.getMap('meta');
      map.set('title', 'Page');
      for (const [key, value] of Object.entries(meta)) map.set(key, value);
    });
    vi.resetModules();
    const surface = {
      onmessage: null as unknown as (event: {
        data: { id: number; command: FoldCommand };
      }) => Promise<void>,
      postMessage: vi.fn(),
    };
    vi.stubGlobal('self', surface);
    try {
      await import('../src/fold.worker.js');
      await surface.onmessage({
        data: { id: 1, command: { type: 'apply', updates: [Y.encodeStateAsUpdate(doc)] } },
      });
      const reply = surface.postMessage.mock.lastCall![0];
      expect(reply.error === undefined, name).toBe(valid);
      if (valid) {
        for (const [key, value] of Object.entries(meta)) expect(reply[key], name).toEqual(value);
        expect(reply.source, name).toBe(html ?? '');
      }
    } finally {
      vi.unstubAllGlobals();
    }
  }
});

it('reads Y.Text runs into the canonical marks, in scalar values', () => {
  const runs = [
    { insert: 'a', attributes: { bold: true } },
    { insert: '🐈', attributes: { bold: true, italic: true } },
    { insert: 'b ' },
    { insert: 'link', attributes: { link: 'https://example.com/a' } },
  ];
  expect(richFromRuns(runs)).toEqual({
    s: 'a🐈b link',
    marks: [
      { from: 0, to: 2, mark: 'bold' },
      { from: 1, to: 2, mark: 'italic' },
      { from: 4, to: 8, mark: 'link', value: 'https://example.com/a' },
    ],
  });
  for (const bad of [
    [{ insert: { image: 'x' } }],
    [{ insert: 'a', attributes: { overline: true } }],
    [{ insert: 'a', attributes: { bold: 'yes' } }],
    [{ insert: 'a', attributes: { link: 'javascript:alert(1)' } }],
  ])
    expect(() => richFromRuns(bad as never)).toThrow();
});

it('a text has one spelling of its marks', () => {
  const link = (from: number, to: number, value = 'https://a.org') =>
    ({ from, to, mark: 'link', value }) as const;
  const bold = (from: number, to: number) => ({ from, to, mark: 'bold' }) as const;
  const accepts = (marks: unknown[]) => {
    try {
      validateRich({ s: 'a😀cdef', marks }, true, 100);
      return true;
    } catch {
      return false;
    }
  };
  for (const marks of [
    [],
    [bold(0, 6)],
    [bold(0, 2), bold(3, 6)],
    [bold(0, 2), link(0, 2)],
    [link(0, 4), bold(1, 2), link(4, 6, 'https://b.org')],
  ])
    expect(accepts(marks), JSON.stringify(marks)).toBe(true);
  for (const marks of [
    // Past the end: an emoji is one character.
    [bold(0, 7)],
    [bold(2, 2)],
    // Not in order of start, end and mark.
    [bold(3, 6), bold(0, 2)],
    [bold(0, 3), link(0, 2)],
    [link(0, 2), bold(0, 2)],
    // The same mark twice on a character, also behind another mark.
    [bold(0, 3), bold(2, 6)],
    [link(0, 4), bold(1, 2), link(3, 6, 'https://b.org')],
    [bold(0, 2), bold(0, 2)],
    // One run written as two.
    [bold(0, 2), bold(2, 6)],
    [link(0, 2), bold(1, 2), link(2, 6)],
    [{ ...bold(0, 2), value: 'x' }],
    [link(0, 2, 'javascript:x')],
  ])
    expect(accepts(marks), JSON.stringify(marks)).toBe(false);
});

it('the actual Worker projects a page of blocks from nested Yjs types and refuses a wrong shape', async () => {
  const id = (n: number) => `10000000-0000-4000-8000-${n.toString().padStart(12, '0')}`;
  const build = (fill: (blocks: Y.Map<unknown>, meta: Y.Map<unknown>) => void) => {
    const doc = new Y.Doc();
    doc.transact(() => {
      doc.getText('html');
      const meta = doc.getMap('meta');
      meta.set('title', 'Blocks');
      fill(doc.getMap('blocks'), meta);
    });
    return Y.encodeStateAsUpdate(doc);
  };
  const props = (values: Record<string, unknown> = {}) => {
    const map = new Y.Map<unknown>();
    for (const [key, value] of Object.entries(values)) map.set(key, value);
    return map;
  };
  const block = (type: string, extra: Record<string, unknown> = {}) => {
    const map = new Y.Map<unknown>();
    map.set('type', type);
    map.set('parent', 'root');
    map.set('pos', 'V');
    map.set('props', props());
    for (const [key, value] of Object.entries(extra)) map.set(key, value);
    return map;
  };
  const open = async () => {
    vi.resetModules();
    const surface = {
      onmessage: null as unknown as (event: {
        data: { id: number; command: FoldCommand };
      }) => Promise<void>,
      postMessage: vi.fn(),
    };
    vi.stubGlobal('self', surface);
    await import('../src/fold.worker.js');
    let request = 0;
    return async (command: FoldCommand) => {
      surface.postMessage.mockClear();
      await surface.onmessage({ data: { id: ++request, command } });
      return surface.postMessage.mock.calls[0][0];
    };
  };
  try {
    // An empty page of blocks has no root yet.
    const empty = await (
      await open()
    )({
      type: 'apply',
      updates: [build((_, meta) => meta.set('pageType', 'blocks'))],
    });
    expect(empty.error).toBeUndefined();
    expect(empty.pageType).toBe('blocks');
    expect(empty.blocks).toEqual({});

    const text = new Y.Text();
    const full = await (
      await open()
    )({
      type: 'apply',
      updates: [
        build((blocks, meta) => {
          meta.set('pageType', 'blocks');
          const paragraph = block('paragraph', { text });
          blocks.set(id(1), paragraph);
          text.insert(0, 'hello 🐈 world');
          text.format(0, 5, { bold: true });
          text.format(6, 2, { link: 'https://example.com/x' });
          blocks.set(
            id(2),
            block('table', { props: props({ columns: [{ id: 'a', name: 'A' }] }) }),
          );
          const cell = new Y.Text('one');
          const cells = new Y.Map<unknown>();
          cells.set('a', cell);
          const row = block('row', { cells });
          row.set('parent', id(2));
          blocks.set(id(3), row);
          blocks.set(id(4), block('paragraph', { text: new Y.Text(), deleted: 1700000000000 }));
        }),
      ],
    });
    expect(full.error).toBeUndefined();
    expect(canonical(full.blocks)).toBe(
      canonical({
        [id(1)]: {
          type: 'paragraph',
          parent: 'root',
          pos: 'V',
          props: {},
          text: {
            s: 'hello 🐈 world',
            marks: [
              { from: 0, to: 5, mark: 'bold' },
              { from: 6, to: 7, mark: 'link', value: 'https://example.com/x' },
            ],
          },
        },
        [id(2)]: {
          type: 'table',
          parent: 'root',
          pos: 'V',
          props: { columns: [{ id: 'a', name: 'A' }] },
        },
        [id(3)]: {
          type: 'row',
          parent: id(2),
          pos: 'V',
          props: {},
          cells: { a: { s: 'one', marks: [] } },
        },
        [id(4)]: {
          type: 'paragraph',
          parent: 'root',
          pos: 'V',
          props: {},
          text: { s: '', marks: [] },
          deleted: 1700000000000,
        },
      }),
    );

    const doc = new Y.Doc();
    try {
      doc.getText('html');
      const meta = doc.getMap('meta');
      meta.set('title', 'Blocks');
      meta.set('pageType', 'blocks');
      const entries = doc.getMap('blocks');
      const first = block('paragraph', { text: new Y.Text('old') });
      const second = block('paragraph', { text: new Y.Text('remove') });
      const unchanged = block('paragraph', { text: new Y.Text('keep') });
      entries.set(id(1), first);
      entries.set(id(2), second);
      entries.set(id(3), unchanged);
      const send = await open();
      const before = await send({ type: 'apply', updates: [Y.encodeStateAsUpdate(doc)] });
      const cut = Y.encodeStateVector(doc);
      doc.transact(() => {
        (first.get('text') as Y.Text).insert(3, ' text');
        first.set('pos', 'W');
        entries.delete(id(2));
      });
      const delta = await send({
        type: 'apply',
        updates: [Y.encodeStateAsUpdate(doc, cut)],
        blockBase: before.id,
      });
      expect(delta.blocks).toBeUndefined();
      expect(delta.blockPatch).toEqual({
        base: before.id,
        changes: {
          [id(1)]: {
            type: 'paragraph',
            parent: 'root',
            pos: 'W',
            props: {},
            text: { s: 'old text', marks: [] },
          },
          [id(2)]: null,
        },
      });
      const merged = { ...before.blocks, [id(1)]: delta.blockPatch.changes[id(1)] };
      delete merged[id(2)];
      const snapshot = await send({ type: 'apply', updates: [] });
      expect(merged).toEqual(snapshot.blocks);
    } finally {
      doc.destroy();
    }

    // The same blocks on a page with no `pageType` are not a page; nor is a wrong shape.
    const wrong: [string, (blocks: Y.Map<unknown>, meta: Y.Map<unknown>) => void][] = [
      [
        'a blocks root on an ordinary page',
        (blocks) => blocks.set(id(1), block('paragraph', { text: new Y.Text() })),
      ],
      [
        'a block that is not a map',
        (blocks, meta) => (meta.set('pageType', 'blocks'), blocks.set(id(1), 'x')),
      ],
      [
        'props that are not a map',
        (blocks, meta) => (
          meta.set('pageType', 'blocks'),
          blocks.set(id(1), block('paragraph', { text: new Y.Text(), props: 5 }))
        ),
      ],
      [
        'a nested type inside a prop',
        (blocks, meta) => {
          meta.set('pageType', 'blocks');
          blocks.set(
            id(1),
            block('paragraph', { text: new Y.Text(), props: props({ tone: new Y.Map() }) }),
          );
        },
      ],
      [
        'a field outside the closed set',
        (blocks, meta) => (
          meta.set('pageType', 'blocks'),
          blocks.set(id(1), block('paragraph', { text: new Y.Text(), colour: 'red' }))
        ),
      ],
      [
        'a mark outside the closed set',
        (blocks, meta) => {
          meta.set('pageType', 'blocks');
          const t = new Y.Text();
          blocks.set(id(1), block('paragraph', { text: t }));
          t.insert(0, 'abc');
          t.format(0, 1, { overline: true });
        },
      ],
      [
        'a block that fails its schema',
        (blocks, meta) => (
          meta.set('pageType', 'blocks'),
          blocks.set(id(1), block('banner', { text: new Y.Text() }))
        ),
      ],
    ];
    for (const [name, fill] of wrong) {
      const result = await (await open())({ type: 'apply', updates: [build(fill)] });
      expect(result.error, name).toBeDefined();
    }
  } finally {
    vi.unstubAllGlobals();
  }
});

it('pages default mockups without rewriting legacy settings or explicit tiles', () => {
  for (const layout of [undefined, 'carousel', 'grid', 'single', 'unknown']) {
    const props = { layout };
    const selected = mockupLayout({ props } as unknown as BlockRecord);
    expect(selected).toBe(layout === 'grid' || layout === 'carousel' ? layout : 'single');
    expect(props.layout).toBe(layout);
  }
});

it('each screen of a mockup draws its own markup, pinned, and reserves the height it declares (#7449)', () => {
  const mockup = (props: Record<string, unknown>) => ({ props }) as unknown as BlockRecord;
  const phone =
    '<div data-tmt-ds-scope style="width:390px; height:844px"><tmt-ui-button>Go</tmt-ui-button></div>';
  const screens = mockupScreens(
    mockup({
      lock: 'follow',
      screens: [
        {
          markup: '<tmt-ui-card heading="Wide"></tmt-ui-card>',
          label: 'Desktop',
          preset: '1440',
          theme: 'dark',
        },
        { markup: phone, label: 'Phone', preset: 'custom', width: 390 },
      ],
    }),
  );
  expect(screens).toEqual([
    {
      source: '<meta name="tmt-ds" content="tmt-gui">\n<tmt-ui-card heading="Wide"></tmt-ui-card>',
      label: 'Desktop',
      size: 1440,
      theme: 'dark',
      themed: true,
    },
    {
      source: `<meta name="tmt-ds" content="tmt-gui">\n${phone}`,
      label: 'Phone',
      size: 390,
      themed: true,
      heightHint: 844,
    },
  ]);
  // One markup is one screen; a stored height reserves its box when the markup declares none.
  expect(mockupScreens(mockup({ markup: '<p>Hi</p>', height: 300, theme: 'both' }))).toEqual([
    {
      source: '<meta name="tmt-ds" content="tmt-gui">\n<p>Hi</p>',
      size: 'auto',
      theme: 'both',
      themed: false,
      heightHint: 300,
    },
  ]);
});

it('a mockup follows the theme when its built-in markup reads a token or uses a tag or class (#7244)', () => {
  const mockup = (props: Record<string, unknown>) => ({ props }) as unknown as BlockRecord;
  for (const markup of [
    '<p style="color: var( --tmt-ui-color-text)">Token</p>',
    '<tmt-ui-card heading="Tag"></tmt-ui-card>',
    '<div class="wide tmt-ui-foundation">Class</div>',
  ])
    expect(mockupThemed(mockup({ markup }))).toBe(true);
  // Its own colours, and a word that only contains the prefix, look the same in any theme.
  for (const markup of [
    '<main style="background:#fff;color:#222">Own colours</main>',
    '<div class="my-tmt-ui-like">Not the prefix</div>',
  ])
    expect(mockupThemed(mockup({ markup }))).toBe(false);
  // Tailwind that follows the theme (#7828): a dark variant, or a paint-role utility.
  for (const markup of [
    '<div class="bg-blue-500 dark:bg-blue-900">Variant</div>',
    "<p class='p-2 text-text'>Role</p>",
    '<p class="md:hover:border-edge/50">Role with variants and opacity</p>',
  ])
    expect(mockupThemed(mockup({ markup }))).toBe(true);
  // Tailwind's fixed palette looks the same in any theme.
  expect(mockupThemed(mockup({ markup: '<div class="bg-blue-500 text-white">Fixed</div>' }))).toBe(
    false,
  );
  // A space system's names are known only to its bundle: its markup always offers the themes.
  expect(
    mockupThemed(mockup({ system: 'acme', markup: '<main style="color:#222">x</main>' })),
  ).toBe(true);
});

it('a block goes off the page with whatever it is in (#9479)', () => {
  const block = (parent: string, deleted?: number) => ({
    type: 'topic',
    parent,
    pos: 'V',
    props: {},
    ...(deleted !== undefined && { deleted }),
  });
  const page = (deleted?: number) => ({ t: block('root', deleted), c: block('t'), q: block('c') });
  expect(onPage(page(), 'q')).toBe(true);
  expect(onPage(page(1), 'q')).toBe(false);
  // Two moves that put blocks inside each other end the walk.
  expect(onPage({ a: block('b'), b: block('a') }, 'a')).toBe(true);
});
