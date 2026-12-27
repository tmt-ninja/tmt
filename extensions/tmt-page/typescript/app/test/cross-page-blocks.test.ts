// @vitest-environment jsdom
import { act, createElement, useEffect } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, expect, it } from 'vite-plus/test';
import type { BlockRecord } from '../src/block-model.js';
import type { MentionPages } from '../src/mention-pages.js';
import { useCrossPageTopics } from '../src/reply-block-references.js';

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });

const current = '10000000-0000-4000-8000-000000000001';
const listed = '10000000-0000-4000-8000-000000000002';
const unlisted = '10000000-0000-4000-8000-000000000003';
const record = (id: string, type: BlockRecord['type'], text: string, extra = {}): BlockRecord => ({
  id,
  type,
  text,
  deleted: false,
  props: {},
  parent: 'root',
  pos: 'a',
  ...extra,
});

let root: ReturnType<typeof createRoot> | undefined;
afterEach(() => {
  act(() => root?.unmount());
  root = undefined;
});

// #7542: another page's citation names any live non-row block, and a finished read tells an
// unavailable target from one still loading.
it('reads every live non-row block of a listed page and settles an unlisted one', async () => {
  const source: MentionPages = {
    list: async () => [{ id: listed, title: 'Team charter' }],
    blocks: async () => [
      record('20000000-0000-4000-8000-000000000001', 'paragraph', 'Owners meet on Fridays'),
      record('20000000-0000-4000-8000-000000000002', 'row', 'A table row'),
      record('20000000-0000-4000-8000-000000000003', 'heading', 'Gone', { deleted: true }),
    ],
  };
  let latest: ReturnType<typeof useCrossPageTopics> | undefined;
  function Probe() {
    const value = useCrossPageTopics(source, current);
    useEffect(() => {
      latest = value;
    });
    return null;
  }
  root = createRoot(document.createElement('div'));
  await act(async () => root!.render(createElement(Probe)));
  await act(async () => latest!.readOtherTopics!([listed, unlisted]));
  await act(async () => {});
  expect(latest!.otherTopics?.get(listed)).toEqual(
    new Map([['20000000-0000-4000-8000-000000000001', 'Owners meet on Fridays']]),
  );
  expect(latest!.otherTopics?.has(unlisted)).toBe(false);
  expect([...(latest!.settledPages ?? [])].sort()).toEqual([listed, unlisted].sort());
  // The same read names the owner's pages for page tokens.
  expect(latest!.catalogue).toEqual(new Map([[listed, 'Team charter']]));
});
