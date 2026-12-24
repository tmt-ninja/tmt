import { useState } from 'react';
import { DsScope } from '../src/ui/index.js';
import { BrowserThreadList, type BrowserThreadListItem } from '../src/thread-list/index.js';
import type { ComponentDoc } from './catalog.js';

const threads: BrowserThreadListItem[] = [
  {
    id: 'images',
    quote: 'Image loading',
    author: 'Ben',
    message: 'The first image is still a little slow on a cold start.',
    meta: 'tmt-gui-lead replied · 2 replies',
    unseen: true,
  },
  {
    id: 'outline',
    quote:
      'The outline strip stays at the page’s right edge and opens on hover; pinned, it holds its list open beside the page while the side menu stays collapsed.',
    author: 'gui-4',
    message: '64px, aligned with both title lines.',
    meta: '1 reply',
  },
  {
    id: 'header',
    quote: 'Header uses D3',
    author: 'Ben',
    message: 'The breadcrumb is too tight once the bar scrolls.',
    meta: 'Resolved · 3',
    resolved: true,
  },
];

/** Comments' threads as a panel shows them, in a column of the given width. */
function ThreadListExample({
  width,
  items = threads,
}: {
  width: number;
  items?: readonly BrowserThreadListItem[];
}) {
  const [opened, setOpened] = useState<string>();
  return (
    <DsScope style={{ width }}>
      <div className="docs-thread-list-frame">
        <BrowserThreadList
          label="Comment threads"
          items={items}
          unseenLabel="New"
          onOpen={(id) => setOpened(id)}
          empty={<p>No comments yet.</p>}
        />
        {opened && <p role="status">Opens the thread “{opened}”.</p>}
      </div>
    </DsScope>
  );
}

export const threadListDoc: ComponentDoc = {
  slug: 'thread-list',
  name: 'Thread list',
  description:
    'The Comments panel’s threads as cards: each names its quote, the latest message and a quiet line with replies or its state; a card opens its thread. One tab stop, arrow keys between cards. Up to 200 cards are all drawn; a longer list draws those near the viewport and the tab stop, and find in page sees only those.',
  preview: () => <ThreadListExample width={384} />,
  usage: "import { BrowserThreadList } from '@tmt/browser-ui/thread-list';",
  variants: [
    ['In the panel, 384px', () => <ThreadListExample width={384} />],
    ['Phone sheet, 390px', () => <ThreadListExample width={390} />],
    ['No threads yet', () => <ThreadListExample width={384} items={[]} />],
  ],
  dos: [
    ['do', 'Order open threads first by newest activity, then resolved ones.'],
    ['do', 'Name the quote as the reader saw it: the selected words, or the block.'],
    ['dont', 'Put actions on a card: Resolve and Reply live in the thread it opens.'],
  ],
};
