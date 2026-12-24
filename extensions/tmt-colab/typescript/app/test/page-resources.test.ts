import { expect, it, vi } from 'vite-plus/test';
import keyVectors from '../../../contracts/vectors/resource-keys-v1.json';
import * as markdown from '../src/markdown.js';
import { documentLinks, relatedPages } from '../src/related-pages.js';
import { projectPageResources } from '../src/page-resources.js';
import type { CommentView, ThreadView } from '../src/thread-records.js';

const page = '10000000-0000-4000-8000-000000000001';
const otherPage = '10000000-0000-4000-8000-000000000002';
const block = '20000000-0000-4000-8000-000000000001';
const origin = 'https://colab.example';
const issue = 'https://github.com/example/project/issues/12';
const context = {
  base: `${origin}/colab/pages/${page}`,
  shell: true,
  space: 'the-space',
  page,
  hrefForPage: (id: string, anchor?: string) =>
    `${origin}/colab/pages/${id}${anchor ? `#${anchor}` : ''}`,
};

function thread(writer: string, chat: boolean, body: string, at: number): ThreadView {
  const threadId = chat ? writer : 'thread';
  const scope = {
    version: 1 as const,
    spaceId: context.space,
    pageId: page,
    epoch: '1',
    senderDevice: writer,
    revision: '1',
    deleted: false,
    deviceName: writer,
    at: String(at),
  };
  const ref = { writer, id: threadId };
  const messageId = 'message';
  const comment: CommentView = {
    ...scope,
    kind: 'comment',
    messageId,
    body,
    thread: ref,
    ref: { writer, id: messageId },
  };
  return {
    ...scope,
    kind: 'thread',
    createdAt: scope.at,
    threadId,
    anchor: null,
    resolved: false,
    ref,
    comments: [comment],
  };
}

it('parses only possible links while indexing a conversation for the rail and related pages', async () => {
  const plain = thread('Ada', false, 'Review **one** of 3/4 tasks in src/app today.', 100);
  const linked = thread('Lin', true, '[Plan](/colab/p/40000000)', 200);
  const parse = vi.spyOn(markdown, 'parseMarkdown');
  try {
    const rows = await projectPageResources({ threads: [plain, linked] }, context);
    expect(rows).toMatchObject([{ group: 'colab', title: 'Plan' }]);
    expect(parse.mock.calls.map(([body]) => body)).toEqual([linked.comments[0]!.body]);
  } finally {
    parse.mockRestore();
  }
});

it('deduplicates the exact destination across Chat and Comment and keeps first and latest sources', async () => {
  const chat = thread('Ada', true, issue, 100);
  const comment = thread('Lin', false, `[Acceptance issue](${issue})`, 200);
  const rows = await projectPageResources({ threads: [comment, chat] }, context);
  expect(rows).toHaveLength(1);
  expect(rows[0]).toMatchObject({
    group: 'github',
    title: 'Acceptance issue',
    target: { kind: 'url', href: issue },
    first: { chat: true, author: 'Ada', at: 100, recordKey: 'comment:Ada:message' },
    latest: { chat: false, author: 'Lin', at: 200, recordKey: 'comment:Lin:message' },
  });
  expect(rows[0]!.key).toMatch(/^url:[0-9a-f]{64}$/);
  comment.comments[0]!.deleted = true;
  const remaining = await projectPageResources({ threads: [comment, chat] }, context);
  expect(remaining).toHaveLength(1);
  expect(remaining[0]!.key).toBe(rows[0]!.key);
  expect(remaining[0]!.latest).toEqual(remaining[0]!.first);
});

it('finds links inside Markdown headings and table cells', async () => {
  const body = `## [Heading link](${issue})\n\n| What | Where |\n|---|---|\n| Docs | https://example.com/docs |`;
  const rows = await projectPageResources({ threads: [thread('Ada', true, body, 100)] }, context);
  expect(rows.map((row) => row.target)).toEqual([
    { kind: 'url', href: issue },
    { kind: 'url', href: 'https://example.com/docs' },
  ]);
  expect(rows[0]!.title).toBe('Heading link');
});

it('joins a Colab token and its copied block URL without following unsafe or other-page source records', async () => {
  const href = context.hrefForPage(page, `block-${block}`);
  const chat = thread(
    'Ada',
    true,
    `colab://block/${page}/${block} ${href}\n\n\`https://code.example\` https://name:password@example.com http://unsafe.example`,
    100,
  );
  const foreign = { ...thread('Lin', false, issue, 200), pageId: otherPage };
  const rows = await projectPageResources({ threads: [foreign, chat] }, context);
  expect(rows).toHaveLength(1);
  expect(rows[0]).toMatchObject({ group: 'colab', target: { kind: 'colab', href } });
  expect(rows[0]!.key).toMatch(/^colab:[0-9a-f]{64}$/);
});

it.each(keyVectors.cases)(
  'indexes $name with its portable key through Markdown',
  async (vector) => {
    const chat = thread('Ada', true, `[Resource label](${vector.authored})`, 100);
    const rows = await projectPageResources(
      { threads: [chat] },
      {
        ...context,
        base: keyVectors.base,
        space: keyVectors.space,
        page: keyVectors.page,
      },
    );
    expect(rows).toHaveLength(1);
    expect(rows[0]).toMatchObject({ key: vector.key, title: 'Resource label' });
  },
);

it.each(keyVectors.refused)('refuses the shared resource URL spelling %s', async (authored) => {
  const chat = thread('Ada', true, `[Resource label](${authored})`, 100);
  expect(await projectPageResources({ threads: [chat] }, context)).toEqual([]);
});

it('#7570 ranks each page by its newest source and resolves only unambiguous live targets', async () => {
  const child = '30000000-0000-4000-8000-000000000003';
  const linked = '40000000-0000-4000-8000-000000000004';
  const archived = '50000000-0000-4000-8000-000000000005';
  const summary = (id: string, lastUpdateAtMs?: number) => ({
    id,
    title: id,
    sharing: 'private' as const,
    lastUpdateAtMs,
  });
  const pages = [
    summary(page),
    summary(otherPage, 100),
    summary(child, 200),
    summary(linked),
    { ...summary(archived, 500), archived: true },
  ];
  const resources = await projectPageResources(
    {
      threads: [
        thread('Ada', true, context.hrefForPage(child), 200),
        thread('Lin', false, context.hrefForPage(otherPage), 300),
        thread('Sam', true, context.hrefForPage(linked), 250),
      ],
    },
    context,
  );
  const links = new Set([page, otherPage, '40000000', archived, '60000000']);
  const rows = (active: typeof resources) =>
    relatedPages(pages, page, otherPage, [{ id: child }], links, active, context).map(
      ({ id, kind }) => [id, kind],
    );
  expect(rows(resources)).toEqual([
    [otherPage, 'comment'],
    [linked, 'chat'],
    [child, 'child'],
  ]);
  expect(rows([])).toEqual([
    [child, 'child'],
    [otherPage, 'parent'],
    [linked, 'link'],
  ]);
  expect(relatedPages(pages, page, undefined, [], new Set(['10000000']), [], context)).toEqual([]);
  // A link that names a page by its work number, as the address bar does (#8075).
  const numbered = pages.map((row) => (row.id === linked ? { ...row, workNumber: 'W-116' } : row));
  const byNumber = documentLinks(
    [
      {
        id: 'a',
        parent: '',
        pos: 'a',
        props: {},
        deleted: false,
        type: 'paragraph',
        text: `${origin}/colab/p/W-116`,
        marks: [],
      },
    ],
    '',
    context,
  );
  expect(
    relatedPages(numbered, page, undefined, [], byNumber, [], context).map(({ id }) => id),
  ).toEqual([linked]);
});

it('#7570 reads live block marks, autolinks and cells without code, deleted or external links', () => {
  const base = {
    id: 'a',
    parent: '',
    pos: 'a',
    props: {},
    deleted: false,
    type: 'paragraph' as const,
  };
  const links = documentLinks(
    [
      {
        ...base,
        text: 'page',
        marks: [{ from: 0, to: 4, mark: 'link', value: context.hrefForPage(otherPage) }],
      },
      {
        ...base,
        text:
          origin + '/p/30000000 https://elsewhere.example/p/40000000 ' + origin + '/read/secret',
      },
      { ...base, type: 'row', cells: { a: origin + '/p/50000000' } },
      { ...base, text: origin + '/p/60000000', deleted: true },
      { ...base, type: 'code', text: origin + '/p/70000000' },
    ],
    '',
    context,
  );
  expect([...links]).toEqual([otherPage, '30000000', '50000000']);
});
