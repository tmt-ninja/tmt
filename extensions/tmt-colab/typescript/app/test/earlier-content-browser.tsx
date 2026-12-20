import '@tmt/browser-ui/static.css';
import '../src/style.css';
import { useState } from 'react';
import { createRoot } from 'react-dom/client';
import type { BlockRecord } from '../src/block-model.js';
import { EarlierTextDialog, RemovedBlocksDialog } from '../src/earlier-content.js';
import type { EarlierContent, EarlierText, RemovedBlock } from '../src/page-channel.js';

/** The two dialogs of what left a page, with the content of their approved mockup (#8101). */

const now = '週五前先完成備份和開關，沒有問題再開給所有新頁面。';
const block: BlockRecord = {
  id: 'p',
  type: 'paragraph',
  parent: 'root',
  pos: 'V',
  props: {},
  text: now,
  deleted: false,
};
const ago = (days: number, hour: number, minute: number) => {
  const at = new Date();
  at.setDate(at.getDate() - days);
  return at.setHours(hour, minute, 0, 0);
};
const ben = { name: 'Ben' };
const lead = { name: 'tmt-gui-lead', agent: true };
const said = (revision: number, at: number, s: string, who?: EarlierText['who']): EarlierText => ({
  revision,
  at,
  ...(who && { who }),
  text: { s, marks: [] },
});
const texts: readonly EarlierText[] = [
  said(9, ago(0, 14, 20), '週五前先完成備份，沒有問題再開給所有新頁面。', ben),
  said(
    8,
    ago(0, 13, 50),
    '週五前先完成備份和開關，週末由 Ben 試用兩頁，沒有問題再開給所有新頁面。',
    lead,
  ),
  said(5, ago(1, 18, 10), '週五前先完成備份。', ben),
  said(2, ago(4, 9, 30), '先想一下順序。'),
];
const removed = (
  id: string,
  at: number,
  type: string,
  s: string | undefined,
  who: RemovedBlock['who'],
  under = 0,
): RemovedBlock => ({
  id,
  at,
  ...(who && { who }),
  block: {
    type,
    parent: 'root',
    pos: 'V',
    props: {},
    ...(s !== undefined && { text: { s, marks: [] } }),
  },
  under,
});

export function mount(kind: 'text' | 'removed' | 'empty') {
  let gone: readonly RemovedBlock[] = [
    removed('a', ago(0, 11, 5), 'paragraph', '舊的時程表，先不要用這版', ben),
    removed('b', ago(1, 17, 40), 'todo', '要先問 PM 的三件事', lead),
    removed('c', ago(3, 8, 0), 'card', undefined, undefined, 3),
  ];
  const source: EarlierContent = {
    texts: async () => (kind === 'empty' ? [] : texts),
    removed: async () => gone,
  };
  function Fixture() {
    const [result, setResult] = useState<string>();
    if (result !== undefined) return <output data-testid="result">{result}</output>;
    if (kind === 'removed')
      return (
        <RemovedBlocksDialog
          source={source}
          onRestore={async (id) => {
            if (id === 'b') return false;
            gone = gone.filter((entry) => entry.id !== id);
            return true;
          }}
          onClose={() => setResult('closed')}
        />
      );
    return (
      <EarlierTextDialog
        block={block}
        source={source}
        onClose={(text) => setResult(text?.s ?? 'closed')}
      />
    );
  }
  const host = document.createElement('main');
  document.body.replaceChildren(host);
  createRoot(host).render(<Fixture />);
}
