import { expect, it } from 'vite-plus/test';
import type { BlockRecord } from '../src/block-model.js';
import { parseMarkdown } from '../src/markdown.js';
import {
  blockReference,
  blockReferenceRanges,
  projectReplyBlockReferences,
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
    ).toEqual({ body: [], references: [live] });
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
