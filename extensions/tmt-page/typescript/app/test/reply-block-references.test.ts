import { createElement, Fragment } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { afterEach, expect, it, vi } from 'vite-plus/test';
import { MarkdownText } from '../src/components/markdown-text.js';
import { citationReader, useBlockReferenceText } from '../src/components/reply-text.js';
import origins from '../../../../../contracts/colab-origins-v1.json';
import { colabLink } from '../src/page-link-request.js';
import { projectPageResources } from '../src/page-resources.js';
import type { BlockRecord } from '../src/block-model.js';
import { parseMarkdown } from '../src/markdown.js';
import {
  blockReference,
  blockReferenceRanges,
  pageReference,
  projectReplyBlockReferences,
  remoteReference,
  ReplyBlockSource,
  ReplyPageReferenceContext,
  type ReplyPageScope,
} from '../src/reply-block-references.js';

const pageId = '10000000-0000-4000-8000-000000000001';
const otherPage = '10000000-0000-4000-8000-000000000002';
const id = (suffix: number) => `20000000-0000-4000-8000-${String(suffix).padStart(12, '0')}`;
const token = (suffix: number, page = pageId) => `colab://block/${page}/${id(suffix)}`;
const block = (suffix: number, type: BlockRecord['type'], text?: string): BlockRecord => ({
  id: id(suffix),
  type,
  text,
  deleted: false,
  props: {},
  parent: 'root',
  pos: 'a',
});
const project = (value: string, ...blocks: BlockRecord[]) =>
  projectReplyBlockReferences(parseMarkdown(value, 'https://colab.example'), {
    pageId,
    blocks: new Map(blocks.map((entry) => [entry.id, entry])),
  });

it('projects same-page citations, using only the current block text or type', () => {
  const reply = `See these blocks.\n\n${token(1)}\n${token(2)}\n${token(3)}\n${token(1)}`;
  const prose = '漢'.repeat(41);
  const heading = 'A heading on the current page';
  const result = project(
    reply,
    block(1, 'heading', heading),
    block(2, 'paragraph', prose),
    block(3, 'image'),
  );
  expect(result.body).toEqual(parseMarkdown('See these blocks.', 'https://colab.example'));
  expect(result.references).toEqual([
    { blockId: id(1), label: heading, state: 'live' },
    { blockId: id(2), label: '漢'.repeat(40) + '…', state: 'live' },
    { blockId: id(3), label: 'image', state: 'live' },
  ]);
});

it('names a citation inside a sentence in place, and still lists it as a chip', () => {
  const result = project(`See ${token(1)} and ${token(2)}.`, block(1, 'heading', 'Overview'));
  expect(result.body).toEqual(
    parseMarkdown('See Overview and Deleted block.', 'https://colab.example'),
  );
  expect(result.references).toEqual([
    { blockId: id(1), label: 'Overview', state: 'live' },
    { blockId: id(2), label: 'Deleted block', state: 'deleted' },
  ]);
});

it('names citations inside headings and table cells in place', () => {
  const result = project(
    `## About ${token(1)}\n\n| Block | Note |\n|---|---|\n| ${token(1)} | kept |`,
    block(1, 'heading', 'Overview'),
  );
  expect(result.body).toEqual(
    parseMarkdown(
      '## About Overview\n\n| Block | Note |\n|---|---|\n| Overview | kept |',
      'https://colab.example',
    ),
  );
  expect(result.references).toEqual([{ blockId: id(1), label: 'Overview', state: 'live' }]);
});

it('keeps a reference inert when its block disappears and reads its current label after restore', () => {
  const original = project(token(1), block(1, 'heading', 'Before'));
  expect(original.references).toEqual([{ blockId: id(1), label: 'Before', state: 'live' }]);
  expect(project(token(1)).references).toEqual([
    { blockId: id(1), label: 'Deleted block', state: 'deleted' },
  ]);
  expect(project(token(1), block(1, 'heading', 'Restored')).references).toEqual([
    { blockId: id(1), label: 'Restored', state: 'live' },
  ]);
});

it('keeps other-page, malformed, code and formatted-link tokens as text', () => {
  const source = [
    token(1, otherPage),
    token(1) + '?suffix=wrong',
    token(1).replace('-4000-', '-0000-'),
    'https://example.com/' + token(1),
    '`' + token(1) + '`',
    `[${token(1)}](/colab/p/10000000)`,
    '```\n' + token(1) + '\n```',
  ].join('\n\n');
  expect(project(source)).toEqual({
    body: parseMarkdown(source, 'https://colab.example'),
    references: [],
    pages: [],
    remotes: [],
  });
});

it('admits at most sixteen distinct references without hiding the remainder', () => {
  const source = Array.from({ length: 17 }, (_, index) => token(index + 1)).join('\n\n');
  const result = project(source);
  expect(result.references).toHaveLength(16);
  expect(result.body).toEqual(parseMarkdown(token(17), 'https://colab.example'));
});

it('adopts each same-page deep link or token and refuses foreign, malformed and table-row targets', () => {
  const hrefForBlock = (blockId: string) =>
    `https://colab.example/colab/p/${pageId}#anchor=block-${blockId}`;
  const scope = {
    pageId,
    blocks: new Map([[id(1), block(1, 'heading', 'Current heading')]]),
    rowIds: new Set([id(2)]),
    hrefForBlock,
  };
  const live = { blockId: id(1), label: 'Current heading', state: 'live' };
  for (const value of [token(1), hrefForBlock(id(1))]) {
    expect(blockReference(value, scope)).toEqual(live);
    expect(blockReferenceRanges(`Go to ${value}.`, scope)).toEqual([
      { reference: live, start: 6, end: value.length + 6 },
    ]);
    expect(
      projectReplyBlockReferences(parseMarkdown(value, 'https://colab.example'), scope),
    ).toEqual({ body: [], references: [live], pages: [], remotes: [] });
  }
  for (const value of [
    token(1, otherPage),
    token(2),
    hrefForBlock(id(2)),
    hrefForBlock(id(1)).replace(pageId, otherPage),
    hrefForBlock(id(1)).replace('colab.example', 'other.example'),
    hrefForBlock(id(1)).replace('colab.example/', 'colab.example/?seed=token#'),
    hrefForBlock(id(1)) + '&anchor=extra',
  ])
    expect(blockReference(value, scope)).toBeUndefined();
  expect(blockReference(hrefForBlock(id(3)), scope)).toEqual({
    blockId: id(3),
    label: 'Deleted block',
    state: 'deleted',
  });
});

it('draws a verified cross-page topic and leaves an unresolved target literal', () => {
  const verified = token(1, otherPage);
  const unresolved = token(2, otherPage);
  const scope = {
    pageId,
    blocks: new Map([[id(1), block(1, 'heading', 'Current heading')]]),
    otherTopics: new Map([[otherPage, new Map([[id(1), 'T-2000 · Verified topic']])]]),
  };
  const result = projectReplyBlockReferences(
    parseMarkdown(`${verified} ${unresolved}`, 'https://colab.example'),
    scope,
  );
  expect(result.references).toEqual([
    { pageId: otherPage, blockId: id(1), label: 'T-2000 · Verified topic', state: 'live' },
  ]);
  expect(blockReference(unresolved, scope)).toBeUndefined();
});

const listed = (n: number) => `30000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
const pageScope: ReplyPageScope = {
  pages: new Map([
    [listed(1), { title: 'Release plan', icon: '🚀' }],
    [listed(2), { title: 'Weekly notes' }],
  ]),
  hrefForPage: (pageId) => `/page/${pageId}`,
};
const projectPages = (value: string) =>
  projectReplyBlockReferences(parseMarkdown(value, 'https://colab.example'), undefined, pageScope);

afterEach(() => vi.unstubAllGlobals());

it('chips a page token the space lists, with its title and icon, and names it in a sentence (#7354)', () => {
  const alone = projectPages(`colab://page/${listed(1)}\ncolab://page/${listed(2)}`);
  expect(alone.body).toEqual([]);
  expect(alone.pages).toEqual([
    { pageId: listed(1), label: 'Release plan', icon: '🚀' },
    { pageId: listed(2), label: 'Weekly notes' },
  ]);
  expect(alone.references).toEqual([]);
  const sentence = projectPages(`See colab://page/${listed(2)} first.`);
  expect(sentence.body).toEqual(parseMarkdown('See Weekly notes first.', 'https://colab.example'));
  expect(sentence.pages).toEqual([{ pageId: listed(2), label: 'Weekly notes' }]);
});

it('keeps an unlisted, malformed, coded or linked page token as the text its author wrote', () => {
  const source = [
    `colab://page/${listed(3)}`,
    `colab://page/${listed(1).slice(0, 35)}`,
    `colab://page/${listed(1)}/extra`,
    '`colab://page/' + listed(1) + '`',
    `[colab://page/${listed(1)}](/colab/p/30000000)`,
  ].join('\n\n');
  expect(projectPages(source)).toEqual({
    body: parseMarkdown(source, 'https://colab.example'),
    references: [],
    pages: [],
    remotes: [],
  });
  expect(pageReference(`colab://page/${listed(3)}`, pageScope)).toBeUndefined();
});

it('chips a bare short link on the app own origin, and leaves any other as a link', () => {
  vi.stubGlobal('location', { origin: 'https://lan.example' });
  const page = { pageId: listed(1), label: 'Release plan', icon: '🚀' };
  for (const value of [
    `https://lan.example/colab/p/${listed(1)}`,
    'https://lan.example/p/30000000-0000-4000-8000-000000000001',
  ])
    expect(pageReference(value, pageScope)).toEqual(page);
  for (const value of [
    // Another host, a prefix two pages share, a query or fragment, or a page the space does not
    // list.
    `https://other.example/colab/p/${listed(1)}`,
    'https://lan.example/colab/p/30000000-0000-4000-8000-00000000000',
    `https://lan.example/colab/p/${listed(1)}?seed=x`,
    `https://lan.example/colab/p/${listed(1)}#anchor=x`,
    `https://lan.example/colab/p/${listed(3)}`,
    `https://user@lan.example/colab/p/${listed(1)}`,
  ])
    expect(pageReference(value, pageScope)).toBeUndefined();
});

it('chips only bare numbered links to a unique page on this origin', () => {
  vi.stubGlobal('location', { origin: 'https://lan.example' });
  const scope = {
    ...pageScope,
    pages: new Map([
      [listed(1), { title: 'Plan', workNumber: 'W-1' }],
      [listed(2), { title: 'Notes', workNumber: 'W-116' }],
    ]),
  };
  for (const [selector, n, label] of [
    ['W-1', 1, 'Plan'],
    ['w-116', 2, 'Notes'],
  ] as const) {
    const href = 'https://lan.example/page/' + selector;
    const result = projectReplyBlockReferences(
      parseMarkdown(href, 'https://lan.example'),
      undefined,
      scope,
    );
    expect(result.pages).toEqual([{ pageId: listed(n), label }]);
    for (const other of [href + '#heading', href + '?read=1', href.replace('lan.', 'other.')])
      expect(pageReference(other, scope)).toBeUndefined();
  }
  scope.pages.set(listed(3), { title: 'Duplicate', workNumber: 'W-1' });
  expect(pageReference('https://lan.example/page/W-1', scope)).toBeUndefined();
  expect(pageReference('https://lan.example/page/W-2', scope)).toBeUndefined();
});

it('shares one budget of sixteen distinct references between block and page citations', () => {
  const blocks = Array.from({ length: 15 }, (_, index) => token(index + 1));
  const source = [...blocks, `colab://page/${listed(1)}`, `colab://page/${listed(2)}`].join('\n\n');
  const result = projectReplyBlockReferences(
    parseMarkdown(source, 'https://colab.example'),
    { pageId, blocks: new Map() },
    pageScope,
  );
  expect(result.references).toHaveLength(15);
  expect(result.pages).toEqual([{ pageId: listed(1), label: 'Release plan', icon: '🚀' }]);
  expect(result.body).toEqual(parseMarkdown(`colab://page/${listed(2)}`, 'https://colab.example'));
});

it('chips a reader link only by the listed page its fragment names, and keeps its seed out of everything shown', async () => {
  const origin = 'https://lan.example';
  vi.stubGlobal('location', { origin, href: `${origin}/colab/pages/${listed(2)}` });
  const seed = 'Zm9yLXRlc3RzLW9ubHktbm90LWEtcmVhbC1zZWVkLTAx';
  const reader = (page: string, linkId = 'Ab3_link-9') =>
    `${origin}/read/${linkId}#v=1&space=s&page=${page}&link=${linkId}&rev=1&st=h&seed=${seed}&root=r&role=reader`;
  expect(pageReference(reader(listed(1)), pageScope)).toEqual({
    pageId: listed(1),
    label: 'Release plan',
    icon: '🚀',
  });
  for (const value of [
    reader(listed(3)),
    reader(listed(1), 'x'),
    reader(listed(1)).replace(origin, 'https://other.example'),
    reader(listed(1)).replace('#', '?q=1#'),
    `${origin}/read/Ab3_link-9`,
  ])
    expect(pageReference(value, pageScope)).toBeUndefined();
  // The chip and the sentence carry only the owner route and the listed title: never the URL.
  const value = `Shared as ${reader(listed(1))} today.\n\n${reader(listed(2))}`;
  function Reply() {
    const { tree, references } = useBlockReferenceText(value);
    return createElement(Fragment, null, createElement(MarkdownText, { value, tree }), references);
  }
  const markup = renderToStaticMarkup(
    createElement(ReplyPageReferenceContext, { value: pageScope }, createElement(Reply)),
  );
  expect(markup).toContain(`href="/page/${listed(1)}"`);
  expect(markup).toContain('Shared as Release plan today.');
  for (const secret of [seed, 'seed=', '/read/', 'Ab3_link-9'])
    expect(markup).not.toContain(secret);
  // Nor does the reader link become a resource row.
  expect(JSON.stringify(await chatRows(reader(listed(1)), origin))).not.toContain(seed);
});

/** The resource rows one Chat message on a page of `origin` yields. */
async function chatRows(body: string, origin: string) {
  const message = {
    version: 1 as const,
    spaceId: 's',
    pageId: listed(2),
    epoch: '1',
    senderDevice: 'Ada',
    revision: '1',
    deleted: false,
    deviceName: 'Ada',
    at: '1',
  };
  return projectPageResources(
    {
      threads: [
        {
          ...message,
          kind: 'thread',
          createdAt: '1',
          threadId: 'Ada',
          anchor: null,
          resolved: false,
          ref: { writer: 'Ada', id: 'Ada' },
          comments: [
            {
              ...message,
              kind: 'comment',
              messageId: 'm',
              body,
              thread: { writer: 'Ada', id: 'Ada' },
              ref: { writer: 'Ada', id: 'm' },
            },
          ],
        },
      ],
    },
    {
      base: `${origin}/colab/pages/${listed(2)}`,
      shell: true,
      space: 's',
      page: listed(2),
      hrefForPage: (id: string) => `${origin}/colab/pages/${id}`,
    },
  );
}

const at = (origin: string, path = '') =>
  origin.replace('<port>', '4100').replace('<otherPort>', '4101') + path;

it('reads exactly the Colab link forms remote-channel-v1 names, and chips them only by a listed page (#7353)', () => {
  const own = at(origins.origin);
  vi.stubGlobal('location', { origin: own, href: `${own}/colab/pages/${listed(1)}` });
  for (const { path, kind } of origins.pagePaths.accepted)
    expect(colabLink(at(origins.origin, path)), path).toMatchObject({ origin: own, kind });
  for (const path of origins.pagePaths.refused)
    expect(colabLink(at(origins.origin, path)), path).toBeUndefined();
  // An accepted page path becomes a chip only for a page the list holds, opened at its route.
  const uuid = '0f8c2a7e-4b1d-4e2a-9c3f-5a6b7c8d9e0f';
  const scope = { ...pageScope, pages: new Map([[uuid, { title: 'Listed' }]]) };
  for (const { path, kind, route } of origins.pagePaths.accepted) {
    const reference = pageReference(at(origins.origin, path), scope);
    if (kind === 'page' && path.endsWith(uuid)) {
      expect(reference, path).toEqual({ pageId: uuid, label: 'Listed' });
      expect(scope.hrefForPage(uuid)).toBe(route);
    } else expect(reference, path).toBeUndefined();
  }
  // Every other origin is outside: no page chip, and no remote chip unless it is registered.
  for (const outside of origins.outsideOrigins)
    for (const { path } of origins.pagePaths.accepted) {
      expect(pageReference(at(outside, path), scope)).toBeUndefined();
      expect(remoteReference(at(outside, path), scope)).toBeUndefined();
    }
});

it('names a link on a registered remote by its alias only, opens it only through the bar, and never shows its seed (#7354)', async () => {
  const own = 'http://127.0.0.1:4100';
  vi.stubGlobal('location', { origin: own, href: `${own}/colab/pages/${listed(1)}` });
  const seed = 'Zm9yLXRlc3RzLW9ubHktbm90LWEtcmVhbC1zZWVkLTAy';
  const studio = 'http://127.0.0.1:9001';
  const reader = `${studio}/read/Ab_9-xyz#v=1&space=s&page=${listed(9)}&link=Ab_9-xyz&rev=1&st=h&seed=${seed}&root=r&role=reader`;
  const scope: ReplyPageScope = {
    ...pageScope,
    remotes: new Map([
      [studio, 'studio'],
      ['https://desk.example', 'desk'],
      ['http://192.168.1.20:9001', 'lan'],
      [own, 'self'],
    ]),
  };
  expect(remoteReference(reader, scope)).toEqual({
    key: `remote:${studio}/read/Ab_9-xyz`,
    label: 'studio · Work page',
    href: reader,
  });
  expect(remoteReference(`https://desk.example/colab/p/${listed(9)}`, scope)?.label).toBe(
    'desk · Work page',
  );
  for (const value of [
    // Not registered, not a Colab link form, refused by the bar's http rule, or this app's own.
    `http://127.0.0.1:9002/p/${listed(9)}`,
    `${studio}/colab/settings`,
    `${studio}/p/${listed(9)}?x=1`,
    `http://192.168.1.20:9001/p/${listed(9)}`,
    `${own}/p/${listed(9)}`,
  ])
    expect(remoteReference(value, scope), value).toBeUndefined();
  const value = `Shared as ${reader} today.\n\n${reader}\n\n${studio}/colab/p/${listed(9)}`;
  const projected = projectReplyBlockReferences(parseMarkdown(value, own), undefined, scope);
  expect(projected.remotes.map((remote) => remote.label)).toEqual([
    'studio · Work page',
    'studio · Work page',
  ]);
  function Reply() {
    const { tree, references } = useBlockReferenceText(value);
    return createElement(Fragment, null, createElement(MarkdownText, { value, tree }), references);
  }
  const markup = renderToStaticMarkup(
    createElement(ReplyPageReferenceContext, { value: scope }, createElement(Reply)),
  );
  expect(markup).toContain('Shared as studio · Work page today.');
  for (const secret of [seed, 'seed=', '/read/', 'Ab_9-xyz', '9001', 'href='])
    expect(markup).not.toContain(secret);
  expect(JSON.stringify(await chatRows(reader, own))).not.toContain(seed);
});

// #7542: the spellings agents write, read in CJK text, and a target this browser cannot open.
const pageBlock = (suffix: number, page = otherPage) => `colab://page/${page}#block-${id(suffix)}`;
const crossScope = (settled: boolean) => ({
  pageId,
  blocks: new Map([[id(1), block(1, 'heading', 'Current heading')]]),
  otherTopics: new Map([[otherPage, new Map([[id(3), 'Chat panel follow-ups']])]]),
  ...(settled ? { settledPages: new Set([otherPage]) } : {}),
});

it('reads a Markdown-linked page#block citation in a CJK sentence as its block (#7542)', () => {
  const source = `請看[第二段](${pageBlock(3)})，再回覆。`;
  const result = projectReplyBlockReferences(
    parseMarkdown(source, 'https://colab.example'),
    crossScope(true),
  );
  expect(result.references).toEqual([
    { pageId: otherPage, blockId: id(3), label: 'Chat panel follow-ups', state: 'live' },
  ]);
  expect(result.body).toEqual(
    parseMarkdown('請看Chat panel follow-ups，再回覆。', 'https://colab.example'),
  );
});

it('reads bare tokens touched by CJK text, brackets and punctuation, and inside emphasis (#7542)', () => {
  const source = [
    `見${token(1)}。`,
    `（${pageBlock(1, pageId)}）`,
    `見**${pageBlock(3)}**吧`,
    `「${token(1)}」、`,
  ].join('\n\n');
  const result = projectReplyBlockReferences(
    parseMarkdown(source, 'https://colab.example'),
    crossScope(false),
  );
  expect(result.references).toEqual([
    { blockId: id(1), label: 'Current heading', state: 'live' },
    { pageId: otherPage, blockId: id(3), label: 'Chat panel follow-ups', state: 'live' },
  ]);
  expect(result.body).toEqual(
    parseMarkdown(
      [
        '見Current heading。',
        '（Current heading）',
        '見**Chat panel follow-ups**吧',
        '「Current heading」、',
      ].join('\n\n'),
      'https://colab.example',
    ),
  );
});

it('keeps a still-loading target literal and marks one a finished read lacks unavailable (#7542)', () => {
  const missing = `[舊的段落](${pageBlock(9)})`;
  const loading = projectReplyBlockReferences(
    parseMarkdown(missing, 'https://colab.example'),
    crossScope(false),
  );
  expect(loading.references).toEqual([]);
  expect(loading.body).toEqual(parseMarkdown(missing, 'https://colab.example'));
  const settled = projectReplyBlockReferences(
    parseMarkdown(`見${missing}。`, 'https://colab.example'),
    crossScope(true),
  );
  expect(settled.references).toEqual([
    { pageId: otherPage, blockId: id(9), label: 'Block unavailable', state: 'unavailable' },
  ]);
  // In a sentence it keeps the label its author gave it.
  expect(settled.body).toEqual(parseMarkdown('見舊的段落。', 'https://colab.example'));
  // A malformed ID or a token touching a URL stays the text its author wrote, read or not.
  expect(
    blockReference(pageBlock(9).replace('-4000-', '-0000-'), crossScope(true)),
  ).toBeUndefined();
  expect(
    projectReplyBlockReferences(
      parseMarkdown(`x/${pageBlock(9)}`, 'https://colab.example'),
      crossScope(true),
    ).references,
  ).toEqual([]);
});

it('names a page token from the owner page list, and marks an unlisted one unavailable once read (#7542)', () => {
  const catalogue = new Map([[listed(5), 'Team charter']]);
  const read = { ...pageScope, catalogue };
  expect(pageReference(`colab://page/${listed(5)}`, read)).toEqual({
    pageId: listed(5),
    label: 'Team charter',
  });
  expect(pageReference(`colab://page/${listed(6)}`, read)).toEqual({
    pageId: listed(6),
    label: 'Page unavailable',
    state: 'unavailable',
  });
  // Before the list is read, an unlisted token is still the text its author wrote.
  expect(pageReference(`colab://page/${listed(6)}`, pageScope)).toBeUndefined();
});

it('reads a message again only when a block that it cites reads otherwise (#9413)', () => {
  vi.stubGlobal('location', { origin: 'https://colab.example' });
  const readOtherTopics = () => {};
  const scope = (first: string, second: string, deleted = false) => ({
    pageId,
    readOtherTopics,
    blocks: new Map([
      [id(1), { ...block(1, 'heading', first), deleted }],
      [id(2), block(2, 'paragraph', second)],
    ]),
  });
  const source = new ReplyBlockSource(scope('Plan', 'Before'));
  const read = citationReader(`See ${token(1)} there.`, false, source);
  const before = read();
  expect(before.projected?.references).toMatchObject([{ label: 'Plan', state: 'live' }]);
  // Another block changes: nothing to draw.
  source.set(scope('Plan', 'After'));
  expect(read()).toBe(before);
  source.set(scope('New plan', 'After'));
  const renamed = read();
  expect(renamed).not.toBe(before);
  expect(renamed.projected?.references).toMatchObject([{ label: 'New plan', state: 'live' }]);
  expect(JSON.stringify(renamed.projected?.body)).toContain('See New plan there.');
  source.set(scope('New plan', 'After', true));
  expect(read().projected?.references).toMatchObject([{ state: 'deleted' }]);
  // No block page any more.
  source.set(undefined);
  expect(read().projected).toBeUndefined();
});

it('tells its readers of a new scope until they leave (#9413)', () => {
  const source = new ReplyBlockSource();
  const told = vi.fn();
  const leave = source.subscribe(told);
  const scope = { pageId, blocks: new Map() };
  source.set(scope);
  source.set(scope);
  expect(told).toHaveBeenCalledTimes(1);
  leave();
  source.set(undefined);
  expect(told).toHaveBeenCalledTimes(1);
});
