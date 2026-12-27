/** The guest's view over an in-memory page (#8764): what the serve would send one guest, and
 * nothing else. The query names what is on the page; `window.guestPage` is the serve's side. */
import 'virtual:tokens.css';
import '@tmt/browser-ui/static.css';
import '../src/style.css';
import { createRoot } from 'react-dom/client';
import { applyOps } from '../src/block-apply.js';
import type { BlockOp, BlockRecord } from '../src/block-model.js';
import { blockRecords } from '../src/block-projection.js';
import type { PageAsk } from '../src/ask-panel.js';
import type { BlockEntry } from '../src/blocks.js';
import { GuestApp, type GuestState } from '../src/guest-app.js';
import { GuestHome } from '../src/guest-home.js';
import type { CommentView, ThreadView } from '../src/thread-records.js';
import type { PageBinding } from '../src/transport.js';

const PAGE = '20000000-0000-4000-8000-0000000000c1';
const GUEST = '30000000-0000-4000-8000-000000000001';
const OWNER = '30000000-0000-4000-8000-000000000002';
const id = (n: number) => `40000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
export const BLOCKS = {
  heading: id(1),
  intro: id(2),
  todo: id(3),
  html: id(4),
  card: id(5),
  cardHtml: id(6),
  view: id(7),
  bundle: id(8),
  link: id(9),
  question: id(10),
  answered: id(13),
  ownDesign: id(14),
  image: id(11),
  last: id(12),
};
let at = 0;
const entry = (
  type: string,
  s?: string,
  props: Record<string, unknown> = {},
  parent = 'root',
  marks: NonNullable<BlockEntry['text']>['marks'] = [],
): BlockEntry => ({
  type,
  parent,
  pos: String.fromCharCode(66 + at++),
  props,
  ...(s !== undefined && { text: { s, marks } }),
});
const params = new URLSearchParams(location.search);
const base: Record<string, BlockEntry> = {
  [BLOCKS.heading]: entry('heading', 'This week', { level: 2 }),
  [BLOCKS.intro]: entry(
    'paragraph',
    'The new sign-up flow is live for a tenth of visitors. Tell me what reads wrong to you.',
  ),
  [BLOCKS.todo]: entry('todo', 'Read the summary', { checked: false }),
};
/** Every block type that can name another page, holding only what the block itself stores. */
const others = (): Record<string, BlockEntry> => ({
  [BLOCKS.view]: entry('page-view', undefined, { label: 'Open work', columns: ['title'] }),
  [BLOCKS.bundle]: entry('work-bundle', undefined, { page: id(99) }),
  [BLOCKS.link]: entry('paragraph', 'See the plan', {}, 'root', [
    { from: 0, to: 12, mark: 'block', value: `${id(98)}/${id(97)}` } as never,
  ]),
  [BLOCKS.image]: entry('image', undefined, { file: id(96) }),
  [BLOCKS.question]: entry('question', 'Ship on Friday?', {
    kind: 'single',
    choices: ['Yes', 'No'],
  }),
  [BLOCKS.ownDesign]: entry('mockup', undefined, { system: 'acme', markup: '<p>Own</p>' }),
  [BLOCKS.answered]: entry('question', 'Who writes the notes?', {
    kind: 'single',
    choices: ['Alex', 'Sam'],
    state: 'answered',
    answer: 'Sam',
  }),
});
/** Code on the page that looks for the address in every place a frame can name. */
const SPY = `<pre id="found">looking</pre><script>
  const places = {
    own: () => location.href,
    base: () => document.baseURI,
    referrer: () => document.referrer,
    ancestors: () => [...(location.ancestorOrigins ?? [])].join(),
    parent: () => parent.location.href,
    parentHash: () => parent.location.hash,
    top: () => top.location.href,
    page: () => parent.document.URL,
    frame: () => String(frameElement && frameElement.ownerDocument.URL),
    session: () => JSON.stringify(sessionStorage),
    local: () => JSON.stringify(localStorage),
    name: () => window.name,
  };
  const found = Object.entries(places).map(([name, read]) => {
    try { return name + '=' + read(); } catch { return name + ' refused'; }
  });
  const heard = [];
  addEventListener('message', (event) => heard.push(JSON.stringify(event.data)));
  setTimeout(() => {
    document.getElementById('found').textContent = 'done ' + found.join(' ') + heard.join(' ');
  }, 500);
</script>`;
const html = (): Record<string, BlockEntry> => ({
  [BLOCKS.html]: entry('mockup', undefined, {
    markup: params.has('spy') ? SPY : '<p>Sketch</p>',
    title: 'Sketch',
  }),
  [BLOCKS.card]: entry('card', undefined, { title: 'Ideas' }),
  [BLOCKS.cardHtml]: entry('mockup', undefined, { markup: '<p>Other</p>' }, BLOCKS.card),
});

let entries: Record<string, BlockEntry> = {
  ...base,
  ...(params.has('html') && html()),
  ...(params.has('others') && others()),
  [BLOCKS.last]: entry('paragraph', 'Numbers follow on Friday.'),
};
let records: BlockRecord[] = blockRecords(entries).records;
let seq = 1;
let made = 0;
const now = () => String(Date.now());
const record = (writer: string, name: string) => ({
  version: 1 as const,
  spaceId: PAGE,
  pageId: PAGE,
  epoch: '1',
  senderDevice: writer,
  revision: '1',
  deleted: false,
  deviceName: name,
  at: now(),
});
const comment = (writer: string, name: string, thread: string, body: string): CommentView => {
  const messageId = id(500 + ++made);
  return {
    ...record(writer, name),
    kind: 'comment',
    messageId,
    thread: { writer: OWNER, id: thread },
    body,
    ref: { writer, id: messageId },
  };
};
const thread = (
  writer: string,
  name: string,
  block: string,
  bodies: [string, string, string][],
): ThreadView => {
  const threadId = id(700 + ++made);
  return {
    ...record(writer, name),
    kind: 'thread',
    threadId,
    anchor: { block },
    resolved: false,
    createdAt: now(),
    ref: { writer, id: threadId },
    comments: bodies.map(([who, called, body]) => comment(who, called, threadId, body)),
  };
};
let threads: ThreadView[] = params.has('comments')
  ? [
      thread(OWNER, 'Alex', BLOCKS.intro, [
        [OWNER, 'Alex', 'Is “a tenth of visitors” clear enough?'],
        [GUEST, 'Sam', 'I would write 10%.'],
      ]),
    ]
  : [];
const asks: PageAsk[] = threads.map((one) => ({
  thread: one.threadId,
  messageIds: [one.comments[0]!.messageId],
  operationId: id(900),
  writer: OWNER,
  message: '',
  agent: '',
  agentName: 'helper',
  deviceName: '',
  machine: '',
  issuedAt: Date.now(),
  state: 'accepted',
  canTrack: false,
  reply: 'The page says 10% in the table below, so I would use the number here too.',
}));
let state: GuestState = { kind: 'opening' };
let held = false;
let called = params.get('name') ?? 'Sam';
let refuse = false;
const sent: BlockOp[][] = [];
/** An answer waits here while `hold` is on. */
let waiting: (() => void)[] | undefined;
const answered = () =>
  waiting ? new Promise<void>((done) => waiting!.push(done)) : Promise.resolve();

function commit(ops: readonly BlockOp[]) {
  records = applyOps(records, ops);
  entries = Object.fromEntries(
    records.map((block): [string, BlockEntry] => [
      block.id,
      {
        type: block.type,
        parent: block.parent,
        pos: block.pos,
        props: block.props,
        ...(block.text !== undefined && {
          text: { s: block.text, marks: [...(block.marks ?? [])] },
        }),
        ...(block.deleted && { deleted: 1 }),
      },
    ]),
  );
  seq++;
}
const binding = {
  blocks: async (ops: BlockOp[]) => {
    await answered();
    if (refuse) throw new Error('refused');
    sent.push(ops);
    commit(ops);
    draw();
    return { seq };
  },
  subscribe: () => () => {},
  close: () => {},
} as unknown as PageBinding;
const discussion = {
  writer: GUEST,
  create: async (body: string, anchor: ThreadView['anchor']) => {
    await answered();
    if (refuse) throw new Error('refused');
    const about = anchor as Extract<ThreadView['anchor'], { block: string }>;
    const next = { ...thread(GUEST, 'Sam', about.block, [[GUEST, 'Sam', body]]), anchor: about };
    threads = [...threads, next];
    draw();
    return next.ref;
  },
  reply: async (ref: ThreadView['ref'], body: string) => {
    await answered();
    if (refuse) throw new Error('refused');
    threads = threads.map((one) =>
      one.ref.id === ref.id
        ? { ...one, comments: [...one.comments, comment(GUEST, 'Sam', one.threadId, body)] }
        : one,
    );
    draw();
  },
  edit: async (ref: ThreadView['ref'], revision: string, body: string) => {
    threads = threads.map((one) => ({
      ...one,
      comments: one.comments.map((value) =>
        value.ref.id === ref.id
          ? { ...value, body, revision: String(BigInt(revision) + 1n) }
          : value,
      ),
    }));
    draw();
  },
};
const images = { descriptors: [], ready: true };
const session = { binding, discussion, images };
const DAY_ENDS = Date.parse('2026-12-28');
const ready = (): GuestState => ({
  kind: 'ready',
  held,
  daily: params.has('daily-held') ? DAY_ENDS : undefined,
  signedOut: params.has('signed-out'),
  full: params.has('full'),
  right: params.has('view') ? 'view' : 'edit',
  name: called,
  rename: (next) => {
    called = next;
    draw();
  },
  session,
  page: { id: PAGE, title: 'Product weekly', blocks: entries, seq, threads, asks },
});
const root = createRoot(document.getElementById('root')!);
function draw(next = state.kind === 'ready' ? ready() : state) {
  state = next;
  root.render(params.has('home') ? <GuestHome /> : <GuestApp state={state} />);
}
const start = params.get('state');
draw(
  start === 'opening'
    ? { kind: 'opening' }
    : start === 'ended'
      ? { kind: 'ended' }
      : start === 'signed-out'
        ? { kind: 'signed-out' }
        : start === 'daily'
          ? { kind: 'daily', until: DAY_ENDS }
          : start === 'no-address'
            ? { kind: 'no-address' }
            : start === 'failed'
              ? { kind: 'failed', retry: () => draw(ready()) }
              : ready(),
);
const guestPage = {
  blocks: BLOCKS,
  sent,
  text: (block: string) => records.find(({ id }) => id === block)?.text,
  deleted: (block: string) => records.find(({ id }) => id === block)?.deleted,
  owner: (ops: BlockOp[]) => {
    commit(ops);
    draw();
  },
  held: (value: boolean) => {
    held = value;
    draw(ready());
  },
  refuse: (value: boolean) => (refuse = value),
  hold: (value: boolean) => {
    const done = waiting ?? [];
    waiting = value ? [] : undefined;
    for (const finish of done) finish();
  },
  remove: () => draw({ kind: 'ended' }),
};
export type GuestFixture = typeof guestPage;
Object.assign(window, { guestPage });
