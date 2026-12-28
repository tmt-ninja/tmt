import '@tmt/browser-ui/static.css';
import type { attachment } from '@tmt/colab-client';
import type { AttachmentBinding } from '../src/attachment-service.js';
import type { DocumentImageInput } from '../src/document-images.js';
import '../src/style.css';
import { useCallback, useEffect, useLayoutEffect, useMemo, useState } from 'react';
import { createRoot } from 'react-dom/client';
import {
  type BlockOp,
  type BlockRecord,
  type TableColumn,
  tableColumns,
} from '../src/block-model.js';
import type { WorkBundleSource } from '@tmt/browser-ui/blocks';
import type { Mark } from '../src/blocks.js';
import type { AskBinding, PageAsk } from '../src/ask-panel.js';
import { AgentPresentation } from '../src/agent-directory.js';
import type { ThreadBinding } from '../src/thread-store.js';
import type { QuoteSelector, ThreadView } from '../src/thread-records.js';
import type { ParentPageViewSource } from '../src/parent-page-view.js';
import { applyOps } from '../src/block-apply.js';
import { BlockTree } from '../src/block-tree.js';
import { pageDesignSystems } from '../src/design-system-pages.js';
import type { PageBinding, PageTransport } from '../src/transport.js';
import type { RegisteredQuestion } from '../src/question-registry.js';
import { destination, id as fixtureId } from './ask-fixtures.js';
import { PageFactsProvider } from '../src/page-facts.js';
import { StructuredPage } from '../src/structured-page.js';
import { resendStale, SaveOutcomeUnknown, SaveRefused } from '../src/save.js';
import { topicCodes } from '../src/topics.js';
import { useBlockEditing } from '../src/use-block-editing.js';
import { useMockupMount } from '../src/use-page-renderer.js';
import {
  BlockDraftSession,
  restorable,
  type BlockDraft,
  type BlockDraftStore,
} from '../src/block-drafts.js';
import type { AttachmentInput, StoredAttachment } from '../src/attachment-service.js';
import type { BlockFiles } from '../src/block-uploads.js';
import type { MentionPages } from '../src/mention-pages.js';

/** How long the fixture's serve takes to commit an op and show it on the page. */
const SERVE_MS = 120;

const start: BlockRecord[] = [
  {
    id: 'h',
    type: 'heading',
    parent: 'root',
    pos: 'F',
    props: { level: 2 },
    text: 'Plan',
    deleted: false,
  },
  {
    id: 'p',
    type: 'paragraph',
    parent: 'root',
    pos: 'V',
    props: {},
    text: 'Ship the stack.',
    deleted: false,
  },
  {
    id: 'e',
    type: 'paragraph',
    parent: 'root',
    pos: 'g',
    props: {},
    text: '',
    deleted: false,
  },
  {
    id: 't',
    type: 'todo',
    parent: 'root',
    pos: 'k',
    props: { checked: false },
    text: 'Review',
    deleted: false,
  },
];

/** The 838644c2 spec-page mockup ("整頁：spec 頁") as blocks, with a long paragraph added so the
 * trial captures show filled states: a card holding a paragraph, headings, a table with rows, a list
 * and two callouts. */
const IMAGE_A = 'a1b2c3d4-0000-4000-8000-000000000001';
const IMAGE_B = 'b2c3d4e5-0000-4000-8000-000000000002';
/** An attachment whose read fails until `window.failImage` is cleared (Retry then reads it). */
const IMAGE_C = 'c3d4e5f6-0000-4000-8000-000000000003';
/** A PNG drawn here, as a page's attachment would read: a tinted sheet with a mark. */
async function samplePng(tint: string): Promise<Uint8Array> {
  const canvas = new OffscreenCanvas(320, 180);
  const context = canvas.getContext('2d')!;
  context.fillStyle = tint;
  context.fillRect(0, 0, 320, 180);
  context.fillStyle = '#ffffff';
  context.fillRect(24, 24, 272, 30);
  context.fillRect(24, 70, 160, 80);
  return new Uint8Array(await (await canvas.convertToBlob({ type: 'image/png' })).arrayBuffer());
}
const SPEC_PAGE: BlockRecord[] = (() => {
  let at = 0;
  // A letter each would run out after Z, and nothing could be put beside such a block.
  const pos = () => `B${String(at++).padStart(3, '0')}V`;
  const block = (
    id: string,
    type: BlockRecord['type'],
    text: string | undefined,
    props: Record<string, unknown> = {},
    parent = 'root',
  ): BlockRecord => ({
    id,
    type,
    parent,
    pos: pos(),
    props,
    ...(text !== undefined && { text }),
    deleted: false,
  });
  /** `text` with `marks` on the passages they name: [passage, mark, value?]. */
  const marked = (
    record: BlockRecord,
    ...marks: [string, Mark['mark'], string?][]
  ): BlockRecord => {
    const chars = [...record.text!];
    return {
      ...record,
      marks: marks
        .map(([find, mark, value]) => {
          const from = Array.from(record.text!.slice(0, record.text!.indexOf(find))).length;
          return { from, to: from + [...find].length, mark, ...(value && { value }) };
        })
        .filter((run) => run.to <= chars.length)
        .sort((a, b) => a.from - b.from || a.to - b.to),
    };
  };
  const row = (id: string, name: string, use: string, marks?: Mark[]): BlockRecord => ({
    ...block(id, 'row', undefined, {}, 'table'),
    cells: { name, use },
    ...(marks && { cellMarks: { use: marks } }),
  });
  return [
    block('card', 'card', undefined, { title: '一句話' }),
    block(
      'card-p',
      'paragraph',
      '新的 Colab 頁面類型：頁面由一個個有類型的區塊組成，長相由區塊決定。只改 Colab 的內容區；頁面標題在共用的 GUI header。',
      {},
      'card',
    ),
    block('kinds', 'heading', '區塊種類', { level: 2 }),
    marked(
      block('first', 'paragraph', '第一批 13 種區塊。Colab 頁面本身就是 ticket，見 spec 頁。'),
      ['第一批', 'bold'],
      ['13', 'code'],
      ['ticket', 'italic'],
      ['spec 頁', 'link', 'https://example.com/spec'],
    ),
    // A script link is not admitted, so it draws as plain text.
    marked(block('unsafe', 'paragraph', '這個連結不會打開。'), [
      '連結',
      'link',
      'javascript:alert(1)',
    ]),
    marked(
      block(
        'long',
        'paragraph',
        '每個區塊只有一種長相，由設計系統決定；頁面不帶自己的樣式。同一時間只有被點到的那一塊是編輯器，其他區塊都是靜態內容，所以長頁面也不會變慢。你打字時 agent 也可以改同一塊：你的字先留在頁面上，agent 的修改在你停下來時合進來，游標留在你打字的地方。兩邊改到同一段文字時，兩邊的字都保留，頁面的字排在前面。',
      ),
      ['只有一種長相', 'bold'],
      ['被點到的那一塊', 'italic'],
      ['agent', 'code'],
    ),
    block('table', 'table', undefined, {
      label: '區塊',
      columns: [
        { id: 'name', name: '區塊' },
        { id: 'use', name: '用途' },
      ],
    }),
    row('r1', '小標題', '## 和 ###'),
    row('r2', '段落', '一般文字'),
    // A cell carries the same marks as a block's text (#7202).
    row('r3', '卡片／區段', '唯一能放其他區塊的區塊', [
      { from: 0, to: 2, mark: 'bold' },
      { from: 4, to: 6, mark: 'italic' },
      { from: 9, to: 11, mark: 'code' },
    ]),
    block('look', 'heading', '文件的樣子', { level: 2 }),
    block('l1', 'list', '區塊之間沒有框線，只有卡片畫框。'),
    block('l2', 'list', '滑過或選取是淡色底。'),
    block('l3', 'list', '整個編輯器一個把手，滑過或鍵盤焦點時才出現。'),
    block('steps', 'heading', '做的步驟', { level: 3 }),
    block('n1', 'list', '區塊資料和 agent 指令', { style: 'number' }),
    block('n2', 'list', '驗證器和 Yjs 區塊', { style: 'number', indent: 1 }),
    block('n3', 'list', 'CLI 和批次', { style: 'number', indent: 1 }),
    block('n4', 'list', '瀏覽器編輯器', { style: 'number' }),
    block('bundle', 'work-bundle', undefined, {
      page: '6b1c0f3e-2a4d-4c8e-9f10-7a2b3c4d5e6f',
      number: 6005,
      work: '瀏覽器編輯器：一個人寫、agent 同時改',
      tickets: [{ label: '#6005', href: 'https://github.com/tmt-ninja/tmt/issues/6005' }],
    }),
    block('pages', 'page-view', undefined, {
      label: '相關頁面',
      sort: 'title',
      rows: [
        { id: 'a', name: '區塊資料模型', stage: 'Done', updated: '今天', author: 'gui-4' },
        { id: 'b', name: '瀏覽器編輯器', stage: 'Working', updated: '剛剛', author: 'gui-2' },
        { id: 'c', name: '<img src=x onerror=alert(1)>', stage: 'Review', author: 'agent' },
      ],
    }),
    block('live', 'page-view', undefined, { label: '我的頁面', groupBy: 'none' }),
    block('7a1c2e3f-4b5d-4e6f-8a9b-0c1d2e3f4a5b', 'question', '先做哪個區塊？', {
      kind: 'single',
      choices: ['問題', '圖片', 'Mockup'],
      description: '三個區塊都有規格。\n問題先做可以最早拿到回饋。',
    }),
    block('mock', 'mockup', undefined, {
      preset: '390',
      markup:
        '<main><h1>手機上的區塊選單</h1><p>插入、移動和刪除都在同一張表單裡。</p><tmt-ui-button>新增區塊</tmt-ui-button><script>parent.postMessage("escaped","*")</script></main>',
    }),
    // Two of the page's attachments (a short and a full reference) and an outside URL the serve
    // admits for agents, which the editor never loads.
    block('pics', 'image', undefined, {
      layout: 'grid',
      images: [
        { src: 'colab-attachment:a1b2c3d4', alt: '插入選單的草圖', caption: '插入選單' },
        { src: `colab-attachment:${IMAGE_B}`, caption: '手機上的把手' },
        { src: 'https://example.com/outside.png', alt: '外部圖片', caption: '外部網址' },
      ],
    }),
    block('order', 'callout', '#5980 DsScope → #5981 元件 → 區塊資料和 agent 指令 → 編輯器。', {
      tone: 'working',
      label: '做的順序',
    }),
    block('agent', 'callout', 'tmt page block insert PAGE --type table --after b-12 --json', {
      tone: 'waiting',
      label: '等你',
      heading: 'agent 怎麼改',
    }),
  ];
})();

/** Every chart kind with the data of the design mock (Colab 97e24647, #6746): no markup, only
 * props, and a meter written as its percent. */
/** Topics (#7243): an unmarked H2 to mark, a topic with a sub-heading, and a plain H2 after it. */
const TOPICS_PAGE: BlockRecord[] = [
  { id: 'intro', type: 'paragraph', text: 'This quarter in one page.', props: {} },
  { id: 'search', type: 'heading', text: 'Search revamp', props: { level: 2 } },
  { id: 'find', type: 'todo', text: 'Ship the new index', props: {} },
  { id: 'details', type: 'heading', text: 'Details', props: { level: 3 } },
  { id: 'notes', type: 'paragraph', text: 'Ranking notes live here.', props: {} },
  { id: 'billing', type: 'heading', text: 'Billing', props: { level: 2, topic: true } },
  { id: 'invoice', type: 'todo', text: 'Send the invoices', props: { checked: true } },
  { id: 'audit', type: 'paragraph', text: 'Audit the ledger.', props: {} },
  { id: 'other', type: 'heading', text: 'Other work', props: { level: 2 } },
  { id: 'outside', type: 'paragraph', text: 'Not in any topic.', props: {} },
].map((block, index): BlockRecord => ({
  ...block,
  type: block.type as BlockRecord['type'],
  parent: 'root',
  pos: String.fromCharCode(66 + index),
  deleted: false,
}));

const OWNER_ID = '50000000-0000-4000-8000-000000000001';
/** The same page with its topic as a block that holds what was under it (#9479), a card in it, and
 * an archived one at the end. */
const TOPIC_BLOCKS_PAGE: BlockRecord[] = [
  ...TOPICS_PAGE.map((block): BlockRecord =>
    block.id === 'billing'
      ? {
          ...block,
          type: 'topic',
          props: { code: 'T-8F4A', owner: { id: OWNER_ID, name: 'design-agent' } },
        }
      : ['invoice', 'audit'].includes(block.id)
        ? { ...block, parent: 'billing' }
        : block,
  ),
  ...[
    { id: 'box', type: 'card', parent: 'billing', props: { title: 'Notes' } },
    { id: 'deep', type: 'paragraph', parent: 'box', props: {}, text: 'Two levels down.' },
    {
      id: 'old',
      type: 'topic',
      parent: 'root',
      props: { code: 'T-1C2D', archived: { at: Date.UTC(2026, 11, 26, 12), by: 'Ben' } },
      text: 'Earlier plan',
    },
  ].map((block): BlockRecord => ({
    ...block,
    type: block.type as BlockRecord['type'],
    pos: 'z',
    deleted: false,
  })),
];

/** Every kind of block a key can meet, one after the other (#9057). */
const KEYS_PAGE = (
  [
    { id: 'title', type: 'heading', text: 'A heading', props: { level: 2 } },
    {
      id: 'wrapped',
      type: 'paragraph',
      text: 'Words that wrap over a few drawn lines. '.repeat(9),
    },
    {
      id: 'han',
      type: 'paragraph',
      text: '換行之後上下鍵先在同一個區塊裡逐行移動，再到下一個。'.repeat(6),
    },
    { id: 'short', type: 'paragraph', text: 'Hi' },
    { id: 'blank', type: 'paragraph', text: '' },
    { id: 'blank2', type: 'paragraph', text: '' },
    {
      id: 'item',
      type: 'list',
      text: 'An item of a list with some words',
      props: { style: 'bullet' },
    },
    { id: 'task', type: 'todo', text: 'A task with some more words in it' },
    { id: 'card', type: 'card', props: { title: 'Open card' } },
    { id: 'inside', type: 'paragraph', parent: 'card', text: 'Inside the open card' },
    { id: 'closed', type: 'card', props: { title: 'Closed', collapsible: true, collapsed: true } },
    { id: 'hidden', type: 'paragraph', parent: 'closed', text: 'Not drawn' },
    {
      id: 'table',
      type: 'table',
      props: {
        columns: [
          { id: 'a', name: 'Name' },
          { id: 'b', name: 'Value' },
        ],
      },
    },
    { id: 'row1', type: 'row', parent: 'table', cells: { a: 'one', b: 'two' } },
    { id: 'row2', type: 'row', parent: 'table', cells: { a: 'three', b: 'four' } },
    { id: 'code', type: 'code', text: 'first line\n\nlast line' },
    { id: 'line', type: 'divider' },
    { id: 'end', type: 'paragraph', text: 'The last words' },
    {
      id: 'ask',
      type: 'question',
      text: 'Which day?',
      props: { kind: 'short', description: 'For the review.' },
    },
  ] satisfies (Partial<BlockRecord> & { id: string; type: BlockRecord['type'] })[]
).map((block, index): BlockRecord => ({
  parent: 'root',
  pos: `B${String(index).padStart(3, '0')}V`,
  props: {},
  deleted: false,
  ...block,
}));
const LONG_PAGE = Array.from({ length: 200 }, (_, index): BlockRecord => ({
  id: `p${index}`,
  type: 'paragraph',
  parent: 'root',
  pos: `B${String(index).padStart(3, '0')}V`,
  props: {},
  text: `Paragraph ${index} of a long page`,
  deleted: false,
}));

const LISTS_PAGE = [
  { id: 'bullets', type: 'heading', text: 'Bulleted list', props: { level: 2 } },
  { id: 'scope', type: 'list', text: 'Plan the release', props: { style: 'bullet' } },
  {
    id: 'links',
    type: 'list',
    text: 'Collect review links',
    props: { style: 'bullet', indent: 1 },
  },
  {
    id: 'notes',
    type: 'list',
    text: 'Attach the release notes',
    props: { style: 'bullet', indent: 2 },
  },
  { id: 'todos', type: 'heading', text: 'Nested to-dos', props: { level: 2 } },
  { id: 'prepare', type: 'todo', text: 'Prepare the release', props: { checked: true } },
  { id: 'proof', type: 'todo', text: 'Verify the example', props: { indent: 1 } },
  {
    id: 'phone',
    type: 'todo',
    text: 'Check the phone layout',
    props: { checked: true, indent: 2 },
  },
  { id: 'numbered', type: 'heading', text: 'Numbered list', props: { level: 2 } },
  { id: 'draft', type: 'list', text: 'Draft the plan', props: { style: 'number' } },
  {
    id: 'review',
    type: 'list',
    text: 'Review the requirements',
    props: { style: 'number', indent: 1 },
  },
  {
    id: 'compare',
    type: 'list',
    text: 'Compare the captures',
    props: { style: 'number', indent: 2 },
  },
  { id: 'result', type: 'list', text: 'Record the result', props: { style: 'number', indent: 1 } },
  { id: 'publish', type: 'list', text: 'Publish the change', props: { style: 'number' } },
  { id: 'share', type: 'list', text: 'Share the link', props: { style: 'number', indent: 1 } },
].map((block, index): BlockRecord => ({
  ...block,
  type: block.type as BlockRecord['type'],
  parent: 'root',
  pos: String.fromCharCode(66 + index),
  deleted: false,
}));

const CHARTS_PAGE: BlockRecord[] = (() => {
  let at = 0;
  const chart = (id: string, props: Record<string, unknown>): BlockRecord => ({
    id,
    type: 'chart',
    parent: 'root',
    pos: String.fromCharCode(66 + at++),
    props,
    deleted: false,
  });
  const week = ['週一', '週二', '週三', '週四', '週五', '週六', '週日'];
  return [
    {
      id: 'intro',
      type: 'paragraph',
      parent: 'root',
      pos: 'A',
      props: {},
      text: '本週用量集中在週四、週五；週末幾乎沒有工作。',
      deleted: false,
    },
    chart('stacked', {
      kind: 'stacked-bar',
      title: '每週 token 用量',
      categories: week,
      series: [
        { name: 'Codex', values: [30000, 42000, 38000, 55000, 48000, 20000, 16000] },
        { name: 'Claude', values: [22000, 18000, 30000, 26000, 34000, 10000, 8000] },
        { name: 'Agy', values: [8000, 10000, 6000, 12000, 9000, 4000, 3000] },
      ],
    }),
    chart('bar', {
      kind: 'bar',
      title: '長條',
      categories: ['A', 'B', 'C', 'D', 'E'],
      series: [{ name: '審查', values: [24, 31, 18, 36, 28] }],
    }),
    chart('meter', {
      kind: 'meter',
      title: '進度條',
      categories: ['Codex 每週額度', 'Claude 每週額度', '本週預算'],
      series: [{ name: '剩', values: [55, 26, 82] }],
    }),
  ];
})();

/** A page of diagram blocks (#6746): a flowchart with a decision as the mock draws it, a source
 * Mermaid cannot read, a kind the page does not draw, a source with a directive, a hostile one
 * whose labels, links and styles try to run, link and load, and one of each other kind drawn. */
export const DELETE_FLOW = [
  'flowchart LR',
  '  A[按下刪除] --> B{資料庫版本對嗎？}',
  '  B -->|是| C[寫進 owner log]',
  '  B -->|否| D[提示重新啟動 Colab]',
  '  C --> E[記下時間與誰]',
  '  E --> F[從列表移除]',
].join('\n');
/** One source of each kind past the flowchart, as a page would hold it (#6746). */
export const DIAGRAM_KINDS = {
  sequence: [
    'sequenceDiagram',
    '  participant U as 使用者',
    '  participant C as Colab',
    '  U->>C: 按下刪除',
    '  C-->>U: 要求確認',
    '  rect rgb(255, 0, 0)',
    '    U->>C: 確認',
    '  end',
    '  Note over C: 寫進 owner log',
  ].join('\n'),
  state: [
    'stateDiagram-v2',
    '  [*] --> 草稿',
    '  草稿 --> 審查中: 送出',
    '  審查中 --> 草稿: 退回',
    '  審查中 --> 已發布: 通過',
    '  已發布 --> [*]',
  ].join('\n'),
  gantt: [
    'gantt',
    '  dateFormat YYYY-MM-DD',
    '  title 發布計畫',
    '  section 開發',
    '  設計 :a1, 2026-12-01, 3d',
    '  實作 :a2, after a1, 5d',
    '  section 驗收',
    '  審查 :a3, after a2, 2d',
  ].join('\n'),
  class: [
    'classDiagram',
    '  class Block {',
    '    +id string',
    '    +type string',
    '  }',
    '  class Chart {',
    '    +kind string',
    '  }',
    '  Block <|-- Chart : 延伸',
    '  Block <|-- Diagram',
  ].join('\n'),
} as const;
const DIAGRAMS_PAGE: BlockRecord[] = (() => {
  let at = 0;
  const diagram = (id: string, text: string, title?: string): BlockRecord => ({
    id,
    type: 'diagram',
    parent: 'root',
    pos: String.fromCharCode(66 + at++),
    props: title ? { title } : {},
    text,
    deleted: false,
  });
  return [
    diagram('flow', DELETE_FLOW, '刪除頁面時發生什麼'),
    diagram('broken', DELETE_FLOW.replace('B -->|是|', 'B -->>|是|'), '刪除頁面時發生什麼'),
    diagram('other', 'pie\n  "A": 1'),
    diagram(
      'directive',
      '%%{init: {"themeCSS": "svg{background:url(https://example.com/d.png)}"}}%%\nflowchart LR\n  A --> B',
    ),
    diagram(
      'hostile',
      [
        'flowchart LR',
        `  A["<img src=x onerror=alert(1)>"] --> B["<a href='https://example.com/l'>link</a>"]`,
        '  click A href "javascript:alert(2)"',
        '  click B href "https://example.com/c"',
        '  style A fill:url(https://example.com/s.png)',
        '  classDef bad fill:url(https://example.com/k.png)',
        '  B:::bad --> C["<script>alert(3)</script>"]',
      ].join('\n'),
      'Hostile',
    ),
    diagram('sequence', DIAGRAM_KINDS.sequence, '刪除的確認'),
    diagram('state', DIAGRAM_KINDS.state, '頁面狀態'),
    diagram('gantt', DIAGRAM_KINDS.gantt, '發布計畫'),
    diagram('class', DIAGRAM_KINDS.class, '區塊類別'),
  ];
})();

/** A page laid out as a night page is (#6257): a section card with its meta, the same run of blocks
 * at the root and in the card, a long paragraph, a table and consecutive questions. */
const LAYOUT_PAGE: BlockRecord[] = (() => {
  let at = 0;
  const pos = () => String.fromCharCode(66 + at++);
  const block = (
    id: string,
    type: BlockRecord['type'],
    text: string | undefined,
    props: Record<string, unknown> = {},
    parent = 'root',
  ): BlockRecord => ({
    id,
    type,
    parent,
    pos: pos(),
    props,
    ...(text !== undefined && { text }),
    deleted: false,
  });
  /** The same run of blocks under `parent`, ids prefixed. */
  const run = (prefix: string, parent: string): BlockRecord[] => [
    block(`${prefix}-p`, 'paragraph', '一段文字', {}, parent),
    block(`${prefix}-l1`, 'list', '第一項', {}, parent),
    block(`${prefix}-l2`, 'list', '第二項', {}, parent),
    block(`${prefix}-l3`, 'list', '第三項', {}, parent),
    block(`${prefix}-t1`, 'todo', '做這個', { checked: false }, parent),
    block(`${prefix}-t2`, 'todo', '再做這個', { checked: true }, parent),
    block(`${prefix}-h2`, 'heading', '下一段', { level: 2 }, parent),
    block(`${prefix}-h3`, 'heading', '小段', { level: 3 }, parent),
    block(`${prefix}-after`, 'paragraph', '標題後的文字', {}, parent),
  ];
  // `described` false is a question made before descriptions were required (#7436).
  const question = (id: string, parent = 'root', described = true) =>
    block(
      id,
      'question',
      '先做哪一個？',
      {
        kind: 'single',
        choices: ['第一個', '第二個', '第三個'],
        ...(described && { description: '三個都可行。' }),
      },
      parent,
    );
  return [
    block('top', 'heading', '夜間計畫', { level: 2 }),
    block(
      'prose',
      'paragraph',
      '這一段很長，要看每一行放多少字。每個區塊只有一種長相，由設計系統決定；頁面不帶自己的樣式。同一時間只有被點到的那一塊是編輯器，其他區塊都是靜態內容，所以長頁面也不會變慢。你打字時 agent 也可以改同一塊：你的字先留在頁面上，agent 的修改在你停下來時合進來，游標留在你打字的地方。兩邊改到同一段文字時，兩邊的字都保留，頁面的字排在前面。',
    ),
    ...run('root', 'root'),
    block('sec', 'card', undefined, { variant: 'section', title: '今天', meta: '3 項未完成' }),
    ...run('in', 'sec'),
    question('sq1', 'sec'),
    question('sq2', 'sec'),
    block('plain', 'card', undefined, { title: '一般卡片' }),
    block('plain-p', 'paragraph', '卡片裡的文字', {}, 'plain'),
    block('table', 'table', undefined, {
      label: '區塊',
      columns: [
        { id: 'name', name: '區塊' },
        { id: 'use', name: '用途' },
      ],
    }),
    {
      ...block('r1', 'row', undefined, {}, 'table'),
      cells: { name: '小標題', use: '## 和 ###' },
    },
    question('q1'),
    question('q2', 'root', false),
  ];
})();

declare global {
  interface Window {
    releaseMockup(): void;
    /** Releases a held discussionPending state so verified threads appear (#8043). */
    resolveDiscussion(): void;
    releaseAnswers(): void;
    /** The scripted agent: one exact replacement in a block's text, as `block text --find`. */
    agentReplace(id: string, find: string, replacement: string): void;
    /** The serve's text for a block now. */
    serveText(id: string): string | undefined;
    /** The scripted agent: one batch of block ops, as `tmt page block batch`. */
    agentBatch(ops: BlockOp[]): void;
    /** The committed order of the page's top-level blocks. */
    serveOrder(): string[];
    /** The serve's cells for a table's rows now, in order. */
    serveRows(table: string): { id: string; cells?: Record<string, string> }[];
    serveProps(id: string): Readonly<Record<string, unknown>> | undefined;
    serveType(id: string): string | undefined;
    /** The block drafts this tab keeps for a reload (#6769), as the store holds them now. */
    blockDrafts(): { id: string; value: string }[];
    /** Every draft value this tab saved, in order. */
    draftSaves: string[];
    /** Makes each reload-store save wait until released, as a slow seal does (#6749). */
    holdDraftSaves(hold: boolean): void;
    /** The connection drops (`true`) and comes back (`false`), as the live page's `held` (#6795). */
    reconnect(hold: boolean): void;
    /** The connection comes back, and `key` arrives as soon as the page has drawn that, before any
     * of its effects ran (#8594). */
    reconnectWithKey(key: string): void;
    /** The page stops taking edits (`true`, archived) and takes them again (`false`) (#6820). */
    stopEdits(stop: boolean): void;
    releaseDraftSave(): void;
    /** The serve's marks on a block's text now. */
    serveMarks(id: string): readonly Mark[] | undefined;
    /** The attachments the page's authorized read opened, by ID. */
    imageReads: string[];
    /** While true, the read of `IMAGE_C` fails. */
    failImage: boolean;
    /** While set, every read waits for `releaseImages`. */
    holdImages(): void;
    releaseImages(): void;
    serveColumns(table: string): TableColumn[];
    /** Ops the page sent, in order. */
    sent: BlockOp[];
    /** Every attempt to send a batch, refused ones included, in order. */
    attempts: BlockOp[][];
    /** The serve refuses the next `times` attempts: as stale (nothing written), as a block that is
     * gone, or with its outcome in doubt. */
    refuseBatch(
      kind: 'stale' | 'unavailable' | 'missing' | 'invalid' | 'unknown',
      times?: number,
      /** While the serve is held, this refusal waits as its other answers do. */
      waits?: boolean,
    ): void;
    /** The answer comments this page recorded, in order. */
    answers(): { body: string; questionId?: string }[];
    /** With `failAsks`: the answer comments an agent was asked about, in order. */
    asked: { agent: string; comment: string }[];
    /** With `holdAsks`: lets the waiting Asks go. */
    releaseAsks(): void;
    /** The owner-only gate closes: the owner sources withhold from now on. */
    revokeOwner(): void;
    /** Links the page asked to open, in order. */
    opened: { href: string; newTab: boolean }[];
    /** Hold the serve's commits (true) or let the held ones through (false). */
    holdServe(hold: boolean): void;
    /** Waits until everything typed is saved, as the page does before it offers drafts or exports. */
    settleEdits(): Promise<void>;
    /** The page is closed, as by a tab switch. */
    closePage(): void;
    /** How many commits the serve holds now. */
    heldCommits(): number;
    /** The page's view of each commit reaches the editor this many ms after the commit settles
     * (the live page resolves a batch before it publishes the view that shows it, #6249). */
    delayViews(ms: number): void;
    /** What the owner device asked of the recipient seam, in order: the selector, or `null` when it
     * asked for the page owner. */
    recipientChosen: (string | null)[];
    /** The next recipient choice is refused (once). */
    refuseRecipient(): void;
    /** Files the page uploaded (#6202), in order, and the attachment IDs each batch listed. */
    uploaded: { filename: string; mediaType: string; size: number }[];
    listedFiles: string[][];
    /** While set, uploads wait for `releaseUploads`. */
    holdUploads(): void;
    releaseUploads(): void;
    /** While true, an upload fails; while true, a batch that lists files is refused. */
    failUpload: boolean;
    refuseFiles: boolean;
    /** How many files the page lists besides its images (the cap counts them). */
    extraFiles: number;
    /** The attachment IDs a file card asked to download, in order. */
    downloads: string[];
    /** Other pages the @ picker read (#6208): the list reads, each page read, and those ended
     * before they settled. */
    pageListReads: number;
    mentionReads: number;
    releaseMentionAgents(): void;
    pageReads: string[];
    pageAborts: string[];
    /** While true, a page read fails. */
    failPageReads: boolean;
  }
}

/** The agents the owner's directory lists (`mount(..., { recipients: true })`). */
const RECIPIENT_AGENTS = [
  ['First reviewer', 6],
  ['Next builder', 7],
  ['An agent with a very long name that has to truncate instead of pushing the line wider', 8],
].map(([agentName, n]) => ({
  ...destination(),
  agent: fixtureId(n as number),
  agentName: agentName as string,
}));
const presentedAgents = ['tmt-gui-lead', 'gui-2'].map((agentName, i) => ({
  ...destination(),
  agent: fixtureId(i + 6),
  agentName,
}));
const QUESTION_ID = '7a1c2e3f-4b5d-4e6f-8a9b-0c1d2e3f4a5b';
const QUESTION_ATTRIBUTION = { writerId: '30000000-0000-4000-8000-000000000001', timeMs: 1_000 };

/** A structured page over an in-memory serve, with a scripted agent writing the same blocks: the
 * serve applies a batch with `applyOps`, the editor's one model of the serve's apply. */
export function mount(
  content:
    | 'plan'
    | 'spec'
    | 'layout'
    | 'lists'
    | 'keys'
    | 'long'
    | 'topics'
    | 'topic-blocks'
    | 'charts'
    | 'diagrams'
    | 'unsupported-diagram'
    | 'empty'
    | 'empty-reader'
    | 'empty-failure' = 'plan',
  options: {
    /** The owner device may choose a question's recipient: it holds the metadata seam and reads
     * the agent directory. */
    recipients?: boolean;
    questionKind?: 'single' | 'multiple' | 'short';
    /** The question starts with no agent of its own. */
    follows?: boolean;
    /** Hold the mockup design system until the fixture releases it. */
    slowMockup?: boolean;
    /** The spec page's mockup with these props instead, as stored (#7244). */
    mockup?: Record<string, unknown>;
    /** Mockups drawn after the spec page's own, with their stored props (a board's, #7244). */
    mockups?: { id: string; props: Record<string, unknown> }[];
    /** The spec page's mockup, and the mockups after it, open the page (the perf table's open). */
    mockupsFirst?: boolean;
    /** Pre-seed the spec page's question block as already answered (display props + verified thread). */
    questionAnswered?: string;
    /** An answer's write waits until `window.releaseAnswers()` is called (#8921). */
    holdAnswers?: boolean;
    /** The first caret starts a read that adds a new agent ahead of the displayed rows. */
    holdMentionAgents?: boolean;
    /** Start with `discussionPending: true` until `window.resolveDiscussion()` is called. */
    discussionPending?: boolean;
    /** The page can ask agents, and this many Asks fail before anything is sent (#8111). */
    failAsks?: number;
    /** With `questionAnswered`: the agent that the stored answer names, as an earlier page left it. */
    answeredTo?: string;
    /** With `answeredTo`: the page closed before it knew whether that Ask arrived (#9404). */
    askUnconfirmed?: boolean;
    /** With `failAsks`: asking waits until `window.releaseAsks()` is called (#9353). */
    holdAsks?: boolean;
    copyBlockLink?: boolean;
    /** The block menu offers earlier texts (#8101). */
    earlier?: boolean;
    /** The person is a guest of the page (#8764). */
    guest?: boolean;
  } = {},
) {
  document.getElementById('root')?.setAttribute('hidden', '');
  const host = document.createElement('main');
  host.id = 'structured-page-fixture';
  // The layout page is measured at a stage wider than its prose measure (#6257).
  host.style.cssText = `max-width:${content === 'layout' ? 1100 : 720}px;margin:24px auto;padding:12px`;
  if (content === 'keys' || content === 'long') {
    // The stage's rule keeps blocks clear of the page's bars; the fixture has only their sizes.
    host.className = 'structured-page-stage';
    host.style.setProperty('--page-bar-size', '56px');
    host.style.setProperty('--colab-anchor-gap', '8px');
  }
  document.body.append(host);
  let blocks =
    content === 'spec'
      ? SPEC_PAGE
      : content === 'layout'
        ? LAYOUT_PAGE
        : content === 'keys'
          ? KEYS_PAGE
          : content === 'long'
            ? LONG_PAGE
            : content === 'lists'
              ? LISTS_PAGE
              : content === 'topics'
                ? TOPICS_PAGE
                : content === 'topic-blocks'
                  ? TOPIC_BLOCKS_PAGE
                  : content === 'charts'
                    ? CHARTS_PAGE
                    : content === 'diagrams'
                      ? DIAGRAMS_PAGE
                      : content === 'unsupported-diagram'
                        ? DIAGRAMS_PAGE.filter((block) => block.id === 'other')
                        : content.startsWith('empty')
                          ? []
                          : start;
  if (options.mockup) {
    const props = options.mockup;
    blocks = blocks.map((b) => (b.id === 'mock' ? { ...b, props } : b));
  }
  if (options.mockupsFirst) {
    // Before the first block ('B'), so the first view holds a mockup.
    const mock = blocks.find((b) => b.id === 'mock')!;
    blocks = [{ ...mock, pos: 'A' }, ...blocks.filter((b) => b !== mock)];
  }
  if (options.mockups) {
    // Right after the page's own mockup: its position, then one more character each.
    const at = blocks.findIndex((b) => b.id === 'mock');
    const added = options.mockups.map(({ id, props }, index): BlockRecord => ({
      id,
      type: 'mockup',
      parent: 'root',
      pos: `${blocks[at]!.pos}M${String.fromCharCode(65 + index)}`,
      props,
      deleted: false,
    }));
    blocks = [...blocks.slice(0, at + 1), ...added, ...blocks.slice(at + 1)];
  }
  if (options.questionKind) {
    const kind = options.questionKind;
    blocks = blocks.map((b) =>
      b.id === QUESTION_ID
        ? { ...b, props: { ...b.props, kind, choices: kind === 'short' ? [] : b.props.choices } }
        : b,
    );
  }
  if (options.questionAnswered) {
    const answer = options.questionAnswered;
    blocks = blocks.map((b) =>
      b.id === QUESTION_ID ? { ...b, props: { ...b.props, state: 'answered', answer } } : b,
    );
  }
  // Each change is a new view with the next local order, as `PageView.seq` gives it.
  let seq = 1;
  const listeners = new Set<(next: { records: BlockRecord[]; seq: number }) => void>();
  let viewDelay = 0;
  const publish = (next: BlockRecord[]) => {
    blocks = next;
    seq++;
    const view = { records: next, seq };
    const show = () => {
      for (const listener of listeners) listener(view);
    };
    if (viewDelay) setTimeout(show, viewDelay);
    else show();
    return seq;
  };
  window.delayViews = (ms) => {
    viewDelay = ms;
  };
  const write = (id: string, text: string) =>
    publish(blocks.map((block) => (block.id === id ? { ...block, text } : block)));
  window.sent = [];
  window.attempts = [];
  const refusals: { waits: boolean; error: () => Error }[] = [];
  window.refuseBatch = (kind, times = 1, waits = false) => {
    for (let i = 0; i < times; i++)
      refusals.push({
        waits,
        error: () =>
          kind === 'stale'
            ? new SaveRefused('COLAB_STALE_BASE', 'Page changed since the editing base.')
            : kind === 'unavailable'
              ? new SaveRefused('COLAB_UNAVAILABLE', 'Colab could not take the change.')
              : kind === 'missing'
                ? new SaveRefused('COLAB_BLOCK_NOT_FOUND', 'That block no longer exists.')
                : kind === 'invalid'
                  ? new SaveRefused('COLAB_INVALID', 'Invalid page source or input.')
                  : new SaveOutcomeUnknown(crypto.randomUUID()),
      });
  };
  window.opened = [];
  window.recipientChosen = [];
  let refuseRecipient = false;
  window.refuseRecipient = () => {
    refuseRecipient = true;
  };
  const questionListeners = new Set<(next: RegisteredQuestion[]) => void>();
  let questions: RegisteredQuestion[] = [
    {
      id: QUESTION_ID,
      ...(options.follows
        ? {}
        : { agent: { id: '50000000-0000-4000-8000-000000000003', name: 'tmt-gui-lead' } }),
      state: 'open',
      attribution: QUESTION_ATTRIBUTION,
    },
  ];
  /** The owner device's seam, answered as the serve does: it resolves the selector to a directory
   * agent (no selector clears the entry) and the registry shows the result. */
  const ownerBinding = {
    canMetadata: () => true,
    metadataRevision: async () => 'revision-1',
    async metadata(_action: string, body: Record<string, unknown>) {
      const selector = typeof body.selector === 'string' ? body.selector : null;
      window.recipientChosen.push(selector);
      await new Promise((resolve) => setTimeout(resolve, SERVE_MS));
      if (refuseRecipient) {
        refuseRecipient = false;
        throw new SaveRefused(
          'COLAB_IDENTITY_UNKNOWN',
          'That identity was not found. Check the name or ID and try again.',
        );
      }
      const found = RECIPIENT_AGENTS.find((agent) => agent.agent === selector);
      questions = questions.map(({ agent: _own, ...rest }) =>
        found ? { ...rest, agent: { id: found.agent, name: found.agentName } } : rest,
      );
      for (const listener of questionListeners) listener(questions);
    },
    ask: { destinations: async () => RECIPIENT_AGENTS },
  } as unknown as PageBinding;
  // The page's gated owner sources, as the router's are: while the page is owner-only content
  // they publish, and once revoked they withhold (the unavailable state).
  let owner = true;
  const gated = new Set<() => void>();
  window.revokeOwner = () => {
    owner = false;
    for (const fail of gated) fail();
  };
  const workSource: WorkBundleSource = {
    subscribe(_page, _signal, publish, failed) {
      if (!owner) failed();
      else
        publish({
          title: '瀏覽器區塊編輯器',
          href: '#page-6005',
          summary: '一個人寫和重排頁面，agent 同時改同一頁。',
          stage: 'Working',
          owner: 'gui-2',
          updated: '剛剛',
          projects: ['Colab'],
        });
      gated.add(failed);
      return () => gated.delete(failed);
    },
  };
  // The page's discussion: an answer is a comment on its own thread, bound to the question, which
  // the page then shows as a verified record (as the serve's discussion read does).
  const scope = { spaceId: 'a'.repeat(32), pageId: '1'.repeat(32), epoch: '1' };
  let threads: ThreadView[] = options.questionAnswered
    ? ([
        {
          version: 1,
          ...scope,
          senderDevice: 'device-1',
          deviceName: 'You',
          revision: '1',
          at: String(Date.now()),
          deleted: false,
          kind: 'thread',
          threadId: 'answered-thread-1',
          createdAt: String(Date.now()),
          anchor: { exact: '先做哪個區塊？', prefix: '', suffix: '' },
          resolved: false,
          ref: { writer: 'device-1', id: 'answered-thread-1' },
          comments: [
            {
              version: 1,
              ...scope,
              senderDevice: 'device-1',
              deviceName: 'You',
              revision: '1',
              at: String(Date.now()),
              deleted: false,
              kind: 'comment',
              deviceAuthor: true,
              sequence: '1',
              thread: { writer: 'device-1', id: 'answered-thread-1' },
              body: `Answer to “先做哪個區塊？”: ${options.questionAnswered}\nPage: 區塊編輯器${options.answeredTo ? `\n@${options.answeredTo}` : ''}`,
              messageId: 'answered-msg-1',
              ref: { writer: 'device-1', id: 'answered-msg-1' },
              questionId: QUESTION_ID,
            },
          ],
        },
      ] as unknown as ThreadView[])
    : [];
  const threadListeners = new Set<(next: ThreadView[]) => void>();
  let discussionPendingState = options.discussionPending === true;
  const discussionPendingListeners = new Set<(pending: boolean) => void>();
  window.resolveDiscussion = () => {
    discussionPendingState = false;
    for (const listener of discussionPendingListeners) listener(false);
  };
  window.answers = () =>
    threads.flatMap((thread) =>
      thread.comments.map(({ body, questionId }) => ({ body, ...(questionId && { questionId }) })),
    );
  const answersHeld = options.holdAnswers
    ? new Promise<void>((resolve) => {
        window.releaseAnswers = resolve;
      })
    : undefined;
  const discussion = {
    deviceId: 'device-1',
    scope,
    async create(
      body: string,
      anchor: QuoteSelector | null,
      _attach?: unknown,
      questionId?: string,
    ) {
      await new Promise((resolve) => setTimeout(resolve, SERVE_MS));
      await answersHeld;
      const threadId = crypto.randomUUID();
      const messageId = crypto.randomUUID();
      const ref = { writer: 'device-1', id: threadId };
      const at = String(Date.now());
      const common = {
        version: 1,
        ...scope,
        senderDevice: 'device-1',
        deviceName: 'You',
        revision: '1',
        at,
        deleted: false,
      };
      const thread = {
        ...common,
        kind: 'thread',
        threadId,
        createdAt: at,
        anchor,
        resolved: false,
        ref,
        comments: [
          {
            ...common,
            kind: 'comment',
            deviceAuthor: true,
            sequence: '1',
            thread: ref,
            body,
            messageId,
            ...(questionId && { questionId }),
            ref: { writer: 'device-1', id: messageId },
          },
        ],
      } as unknown as ThreadView;
      threads = [...threads, thread];
      for (const listener of threadListeners) listener(threads);
      return {
        thread: ref,
        threadRevision: '1',
        message: thread.comments[0]!.ref,
        messageRevision: '1',
      };
    },
    // A later answer to the same question goes into its thread, as the serve's reply does.
    async reply(
      ref: { writer: string; id: string },
      body: string,
      _revision?: string,
      _attach?: unknown,
      questionId?: string,
    ) {
      await new Promise((resolve) => setTimeout(resolve, SERVE_MS));
      await answersHeld;
      const thread = threads.find(
        (item) => item.ref.writer === ref.writer && item.ref.id === ref.id,
      )!;
      const messageId = crypto.randomUUID();
      const sequence = String(
        Math.max(0, ...threads.flatMap((item) => item.comments.map((c) => Number(c.sequence)))) + 1,
      );
      const comment = {
        ...thread.comments[0]!,
        at: String(Date.now()),
        sequence,
        body,
        messageId,
        ...(questionId && { questionId }),
        ref: { writer: 'device-1', id: messageId },
      };
      threads = threads.map((item) =>
        item === thread ? { ...item, comments: [...item.comments, comment] } : item,
      );
      for (const listener of threadListeners) listener(threads);
      return { thread: ref, threadRevision: '1', message: comment.ref, messageRevision: '1' };
    },
  } as unknown as ThreadBinding;
  window.asked = [];
  let failAsks = options.failAsks ?? 0;
  const asksHeld = options.holdAsks
    ? new Promise<void>((resolve) => {
        window.releaseAsks = resolve;
      })
    : undefined;
  let asks = options.askUnconfirmed
    ? [
        {
          operationId: 'unconfirmed-ask-1',
          thread: 'answered-thread-1',
          messageIds: ['answered-msg-1'],
          writer: 'device-1',
          agent: '50000000-0000-4000-8000-000000000003',
          agentName: 'tmt-gui-lead',
          machine: destination().machine,
          deviceName: 'You',
          issuedAt: Date.now(),
          message: '',
          state: 'uncertain',
          canTrack: true,
        } as PageAsk,
      ]
    : [];
  let asksChanged = () => {};
  const ask = {
    async resend(operationId: string) {
      window.asked.push({ agent: 'tmt-gui-lead', comment: operationId });
      asks = asks.map((item) => ({ ...item, state: 'accepted' as const, requestId: 'req_1' }));
      asksChanged();
    },
    destinations: async () => [
      {
        ...destination(),
        agent: '50000000-0000-4000-8000-000000000003',
        agentName: 'tmt-gui-lead',
      },
    ],
    async prepare({ destination: to, comment }: Parameters<AskBinding['prepare']>[0]) {
      await asksHeld;
      if (failAsks > 0) {
        failAsks--;
        throw new Error('The connection closed before the Ask');
      }
      return {
        preview: { view: { operationId: crypto.randomUUID() } },
        async send() {
          window.asked.push({ agent: to.agentName, comment });
          return { state: 'accepted', adopted: true };
        },
      };
    },
  } as unknown as AskBinding;
  // The real sandboxed renderer, as the router's mount uses it; one function for the page's life.
  // The built-in tmt GUI system ships with the app, so it needs no page behind it.
  const normalDesignSystem = pageDesignSystems({} as PageTransport);
  let releaseMockup = () => {};
  const mockupGate = new Promise<void>((resolve) => (releaseMockup = resolve));
  window.releaseMockup = releaseMockup;
  const designSystem = options.slowMockup
    ? {
        ...normalDesignSystem,
        draft: async (...args: Parameters<typeof normalDesignSystem.draft>) => {
          await mockupGate;
          return normalDesignSystem.draft(...args);
        },
      }
    : normalDesignSystem;
  // The page's attachment list and its authorized read: two PNG attachments, read by descriptor.
  window.imageReads = [];
  window.failImage = true;
  let gate: Promise<void> | undefined;
  let release = () => {};
  window.holdImages = () => {
    gate = new Promise((resolve) => (release = resolve));
  };
  window.releaseImages = () => {
    gate = undefined;
    release();
  };
  // The page's files: the three images, then any this page adds (#6202), with their bytes.
  const added = new Map<string, Uint8Array>();
  let descriptors = [IMAGE_A, IMAGE_B, IMAGE_C].map((attachmentId) => ({
    attachmentId,
    mediaType: 'image/png',
    plaintextBytes: '4000',
  })) as unknown as attachment.AttachmentDescriptor[];
  const descriptorListeners = new Set<(next: attachment.AttachmentDescriptor[]) => void>();
  window.uploaded = [];
  window.listedFiles = [];
  window.failUpload = false;
  window.refuseFiles = false;
  window.extraFiles = 0;
  window.downloads = [];
  window.mentionReads = 0;
  const mentionGate = new Promise<void>((resolve) => {
    window.releaseMentionAgents = resolve;
  });
  const mentionAgents = {
    directory: {
      async destinations() {
        window.mentionReads++;
        if (!options.holdMentionAgents) return presentedAgents;
        await mentionGate;
        return [
          { ...destination(), agent: fixtureId(8), agentName: 'new-agent-gui' },
          ...presentedAgents,
        ];
      },
    },
  };
  window.pageListReads = 0;
  window.pageReads = [];
  window.pageAborts = [];
  window.failPageReads = false;
  // Other pages for the @ picker: a page of blocks, a page that never answers (its read only ends by
  // its signal), and the page itself, which the list leaves out of the menu.
  const RELEASE = 'b1000000-0000-4000-8000-000000000001';
  const SLOW = 'b2000000-0000-4000-8000-000000000002';
  const releaseBlocks: BlockRecord[] = [
    {
      id: 'c1000000-0000-4000-8000-000000000001',
      type: 'heading',
      parent: 'root',
      pos: 'a',
      props: { level: 2 },
      text: 'Ship list',
      deleted: false,
    },
    {
      id: 'c1000000-0000-4000-8000-000000000002',
      type: 'todo',
      parent: 'root',
      pos: 'b',
      props: { checked: false },
      text: 'Tag the release',
      deleted: false,
    },
  ];
  const pages: MentionPages = {
    async list(signal) {
      window.pageListReads++;
      signal.throwIfAborted();
      return [
        { id: RELEASE, title: 'Release checklist' },
        { id: SLOW, title: 'Roadmap' },
      ];
    },
    blocks(pageId, signal) {
      window.pageReads.push(pageId);
      return new Promise((resolve, reject) => {
        let settled = false;
        signal.addEventListener(
          'abort',
          () => {
            if (settled) return;
            settled = true;
            window.pageAborts.push(pageId);
            reject(signal.reason);
          },
          { once: true },
        );
        if (pageId === SLOW) return;
        setTimeout(() => {
          if (settled) return;
          settled = true;
          if (window.failPageReads) reject(new Error('The read failed.'));
          else resolve(releaseBlocks);
        }, SERVE_MS);
      });
    },
  };
  let uploadGate: Promise<void> | undefined;
  let releaseUpload = () => {};
  window.holdUploads = () => {
    uploadGate = new Promise((resolve) => (releaseUpload = resolve));
  };
  window.releaseUploads = () => {
    uploadGate = undefined;
    releaseUpload();
  };
  const files: BlockFiles = {
    count: () => descriptors.length + window.extraFiles,
    upload: async (input: AttachmentInput) => {
      window.uploaded.push({
        filename: input.filename,
        mediaType: input.mediaType,
        size: input.bytes.length,
      });
      await uploadGate;
      if (window.failUpload) throw new Error('The upload failed.');
      const attachmentId = crypto.randomUUID();
      added.set(attachmentId, input.bytes);
      return {
        original: {
          descriptor: {
            attachmentId,
            mediaType: input.mediaType,
            plaintextBytes: String(input.bytes.length),
          },
        },
      } as unknown as StoredAttachment;
    },
  };
  const imageSource: DocumentImageInput = {
    get descriptors() {
      return descriptors;
    },
    binding: {
      scope: () => 'fixture',
      open: async (_target: unknown, descriptor: attachment.AttachmentDescriptor) => {
        window.imageReads.push(descriptor.attachmentId);
        await gate;
        if (descriptor.attachmentId === IMAGE_C && window.failImage)
          throw new Error('The read failed.');
        const bytes = added.get(descriptor.attachmentId);
        // A fresh copy per read, as a real read decrypts one: the reader may take the buffer.
        if (bytes) return bytes.slice();
        return samplePng(
          descriptor.attachmentId === IMAGE_A
            ? '#c8553d'
            : descriptor.attachmentId === IMAGE_B
              ? '#2d6a8f'
              : '#5b8c51',
        );
      },
    } as unknown as AttachmentBinding,
  };
  // The router's own mockup mount (#8036): the real sandboxed renderer, reading the page's images.
  const noLink = () => {};
  const pageViewSource: ParentPageViewSource = (publish, failed) => {
    if (!owner) failed();
    else
      publish([
        {
          id: 'x',
          name: 'Colab 區塊',
          href: '#x',
          projects: ['Colab'],
          stage: 'Working',
          updated: '今天',
          author: 'Ben',
          access: 'Private',
        },
        {
          id: 'y',
          name: '設計系統',
          href: '#y',
          projects: ['Design'],
          stage: 'Review',
          updated: '昨天',
          author: 'Ben',
          access: 'Team',
        },
      ]);
    gated.add(failed);
    return () => gated.delete(failed);
  };
  window.serveText = (id) => blocks.find((block) => block.id === id)?.text;
  window.agentBatch = (ops) => void publish(applyOps(blocks, ops));
  window.serveProps = (id) => blocks.find((block) => block.id === id)?.props;
  window.serveType = (id) => blocks.find((block) => block.id === id)?.type;
  window.serveMarks = (id) => blocks.find((block) => block.id === id)?.marks;
  window.serveOrder = () => new BlockTree(blocks).children().map(({ id }) => id);
  window.serveRows = (table) =>
    new BlockTree(blocks).rows(table).map(({ id, cells }) => ({ id, ...(cells && { cells }) }));
  window.serveColumns = (table) =>
    tableColumns(blocks.find((block) => block.id === table)?.props ?? {});
  window.agentReplace = (id, find, replacement) => {
    const text = window.serveText(id)!;
    if (!text.includes(find)) throw new Error(`${find} is not in ${id}`);
    write(id, text.replace(find, replacement));
  };
  let holding = false;
  const held: (() => void)[] = [];
  window.holdServe = (hold) => {
    holding = hold;
    if (!hold) for (const commit of held.splice(0)) commit();
  };
  window.heldCommits = () => held.length;
  let refuseFirst = content === 'empty-failure';
  const send = (ops: BlockOp[], stored?: readonly StoredAttachment[]) =>
    new Promise<number>((resolve, reject) => {
      if (stored?.length) {
        // The serve refuses the whole batch, or lists the files with the blocks in one change.
        if (window.refuseFiles) {
          setTimeout(() => reject(new Error('Refused.')), SERVE_MS);
          return;
        }
        window.listedFiles.push(stored.map(({ original }) => original.descriptor.attachmentId));
        descriptors = [...descriptors, ...stored.map(({ original }) => original.descriptor)];
        for (const listener of descriptorListeners) listener(descriptors);
      }
      window.attempts.push(ops);
      const later = (commit: () => void, waits = true) =>
        setTimeout(() => (holding && waits ? held.push(commit) : commit()), SERVE_MS);
      const refusal = stored?.length ? undefined : refusals.shift();
      if (refusal) {
        later(() => reject(refusal.error()), refusal.waits);
        return;
      }
      window.sent.push(...ops);
      later(() => {
        if (refuseFirst) {
          refuseFirst = false;
          reject(new Error('First insert refused'));
          return;
        }
        // One batch commits as one change, as the serve's does; one it would refuse changes
        // nothing.
        let next = blocks;
        try {
          next = applyOps(blocks, ops);
        } catch {
          // Refused.
        }
        resolve(publish(next));
      });
    });
  // While the connection is down typed text waits for it, as the live page's send does (#6795).
  let reconnecting = false;
  const reconnected: (() => void)[] = [];
  const heldListeners = new Set<(held: boolean) => void>();
  const blockedListeners = new Set<(blocked: boolean) => void>();
  window.stopEdits = (stop) => {
    for (const listener of blockedListeners) listener(stop);
  };
  window.reconnect = (hold) => {
    reconnecting = hold;
    for (const listener of heldListeners) listener(hold);
    if (!hold) for (const resume of reconnected.splice(0)) resume();
  };
  const afterReconnect: (() => void)[] = [];
  window.reconnectWithKey = (key) => {
    afterReconnect.push(() => {
      const init = { key, bubbles: true, cancelable: true };
      document.activeElement?.dispatchEvent(new KeyboardEvent('keydown', init));
    });
    window.reconnect(false);
  };
  // As the page's own sender: a batch the serve refused as stale is sent again as a new one.
  const sendStale = async (ops: BlockOp[], stored?: readonly StoredAttachment[]) => {
    if (reconnecting) await new Promise<void>((resume) => reconnected.push(resume));
    return stored?.length ? send(ops, stored) : resendStale(() => send(ops));
  };
  // The reload store, in memory: what a reload would restore (#6769). Like the device store, it
  // changes its record in one queue; `holdDraftSaves` makes each save slow, as sealing can be, and
  // `releaseDraftSave` lets the oldest held one finish (#6749).
  const draftRecords = new Map<string, BlockDraft>();
  window.draftSaves = [];
  // What a reload would offer: the stored drafts, less any this tab saw land.
  window.blockDrafts = () =>
    restorable('fixture', [...draftRecords.values()]).map(({ id, value }) => ({ id, value }));
  let draftQueue = Promise.resolve();
  let holdingSaves = false;
  const heldSaves: (() => void)[] = [];
  window.holdDraftSaves = (hold) => {
    holdingSaves = hold;
    if (!hold) for (const finish of heldSaves.splice(0)) finish();
  };
  window.releaseDraftSave = () => heldSaves.shift()?.();
  const queued = (change: () => Promise<void> | void) => {
    const done = draftQueue.then(change);
    draftQueue = done.catch(() => {});
    return done.then(() => true);
  };
  const drafts = new BlockDraftSession(
    {
      load: async () => [...draftRecords.values()],
      save: (_page: string, draft: BlockDraft) =>
        queued(async () => {
          if (holdingSaves) await new Promise<void>((resolve) => heldSaves.push(resolve));
          draftRecords.set(draft.target, draft);
          window.draftSaves.push(draft.value);
        }),
      clear: (_page: string, draft: BlockDraft) =>
        queued(() => {
          if (draftRecords.get(draft.target)?.generation === draft.generation)
            draftRecords.delete(draft.target);
        }),
      settle: (_page: string, target: string, keep?: string) =>
        queued(() => {
          if (draftRecords.get(target)?.generation !== keep) draftRecords.delete(target);
        }),
    } as BlockDraftStore,
    'fixture',
  );
  function Page() {
    const [view, setView] = useState({ records: blocks, seq });
    const [held, setHeld] = useState(false);
    useEffect(() => {
      heldListeners.add(setHeld);
      // The connection may have dropped before this page listened.
      setHeld(reconnecting);
      return () => void heldListeners.delete(setHeld);
    }, []);
    // A layout effect runs as the page commits, before the effects of that render.
    useLayoutEffect(() => {
      if (!held) for (const key of afterReconnect.splice(0)) key();
    }, [held]);
    const [blocked, setBlocked] = useState(false);
    useEffect(() => {
      blockedListeners.add(setBlocked);
      return () => void blockedListeners.delete(setBlocked);
    }, []);
    const [pageThreads, setPageThreads] = useState(threads);
    const [pageAsks, setPageAsks] = useState(asks);
    useEffect(() => {
      asksChanged = () => setPageAsks(asks);
    }, []);
    const [pendingDiscussion, setPendingDiscussion] = useState(discussionPendingState);
    useEffect(() => {
      discussionPendingListeners.add(setPendingDiscussion);
      return () => void discussionPendingListeners.delete(setPendingDiscussion);
    }, []);
    const [listed, setListed] = useState(descriptors);
    useEffect(() => {
      descriptorListeners.add(setListed);
      return () => void descriptorListeners.delete(setListed);
    }, []);
    const pageImages = useMemo(() => ({ ...imageSource, descriptors: listed }), [listed]);
    const mountMockup = useMockupMount(designSystem, noLink, pageImages);
    useEffect(() => {
      threadListeners.add(setPageThreads);
      return () => void threadListeners.delete(setPageThreads);
    }, []);
    const [registry, setRegistry] = useState(questions);
    useEffect(() => {
      questionListeners.add(setRegistry);
      return () => void questionListeners.delete(setRegistry);
    }, []);
    const subscribe = useCallback((node: HTMLElement | null) => {
      if (node) listeners.add(setView);
      else listeners.delete(setView);
    }, []);
    const {
      tree,
      editing,
      focus,
      focusCell,
      cellKey,
      addRowTo,
      rowAction,
      columnAction,
      typed,
      key,
      pasteUrl,
      setLink,
      pasteStructure,
      check,
      authoring,
      author,
      questionEdit,
      turning,
      turnedIntoQuestion,
      menu,
      pick,
      hover,
      closeMenu,
      selected,
      waiting,
      selectionFocus,
      selectionStill,
      selectionRequest,
      selectStop,
      selectRange,
      pageClipboard,
      endSelection,
      pageKey,
      toast,
      undo,
      blockMenu,
      canCopyBlockLink,
      act,
      move,
      openBlockMenu,
      insertAfter,
      insertFirst,
      openFirstPicker,
      failedFirstText,
      closeBlockMenu,
      hoverBlockMenu,
      attach,
      refuseFiles,
      uploads,
      choosing,
      mention,
      pickMention,
      hoverMention,
      settle,
    } = useBlockEditing(
      view.records,
      sendStale,
      view.seq,
      content === 'spec' ? files : undefined,
      mentionAgents,
      content === 'spec' ? pages : undefined,
      drafts,
      undefined,
      held,
      blocked,
      undefined,
      options.copyBlockLink
        ? (id) => {
            void navigator.clipboard.writeText(
              `https://colab.example/page/page#anchor=block-${id}`,
            );
          }
        : undefined,
      undefined,
      options.earlier,
      options.guest,
    );
    window.settleEdits = settle;
    return (
      <section ref={subscribe}>
        <PageFactsProvider
          facts={
            content === 'spec'
              ? {
                  workSource,
                  pageViewSource,
                  imageSource: pageImages,
                  questionPage: {
                    title: '區塊編輯器',
                    questions: registry,
                    // A question with no agent of its own goes to the page's owner.
                    owner: { id: '50000000-0000-4000-8000-000000000004', name: 'gui-2' },
                    threads: pendingDiscussion ? undefined : pageThreads,
                    discussionPending: pendingDiscussion,
                    discussion,
                    asks: pageAsks,
                    ...(options.failAsks !== undefined && { ask }),
                    blocked: false,
                    ...(options.recipients && { metadata: ownerBinding }),
                  },
                }
              : content === 'keys'
                ? { todoNumbers: { task: 'W-4' } }
                : {}
          }
        >
          <StructuredPage
            tree={tree}
            admittedBlocks={view.records}
            hasEarlier={options.earlier}
            editing={editing}
            onFocus={focus}
            onTyped={typed}
            onKey={key}
            onFocusCell={focusCell}
            onCellKey={cellKey}
            onAddRow={(table) => void addRowTo(table)}
            onRowAction={rowAction}
            onColumnAction={columnAction}
            onPasteUrl={pasteUrl}
            onSetLink={setLink}
            onPasteStructure={pasteStructure}
            onChecked={check}
            authoring={authoring}
            onAuthor={author}
            turning={turning}
            onTurnIntoQuestion={turnedIntoQuestion}
            onQuestionEdit={questionEdit}
            {...(content === 'spec' && {
              mountMockup,
              onAttach: (picked: File[], after?: string) => void attach(picked, after),
              uploads,
              choosing,
              onDownloadFile: (id: string) => window.downloads.push(id),
              blockPageHref: (page: string, block: string) =>
                `https://colab.example/pages/${page}#block-${block}`,
            })}
            onLink={(href, newTab) => window.opened.push({ href, newTab })}
            menu={menu}
            onPick={(entry) => void pick(entry)}
            onHover={hover}
            onCloseMenu={closeMenu}
            selected={selected}
            waiting={blocked ? undefined : waiting}
            selectionFocus={selectionFocus}
            selectionStill={selectionStill}
            selectionRequest={selectionRequest}
            onSelectStop={selectStop}
            onSelectRange={selectRange}
            onPageClipboard={pageClipboard}
            onMarkLetters={endSelection}
            onPageKey={pageKey}
            toast={toast}
            onFilesRefused={refuseFiles}
            onUndo={undo}
            blockMenu={blockMenu}
            canCopyBlockLink={canCopyBlockLink}
            onAction={act}
            onHoverAction={hoverBlockMenu}
            onCloseBlockMenu={closeBlockMenu}
            onOpenBlockMenu={openBlockMenu}
            onInsertAfter={insertAfter}
            onInsertFirst={insertFirst}
            onOpenFirstPicker={openFirstPicker}
            failedFirstText={failedFirstText}
            readonly={content === 'empty-reader' || blocked}
            topicCodes={content === 'topic-blocks' ? topicCodes(view.records) : undefined}
            onCopyTopicReference={content === 'topic-blocks' ? () => undefined : undefined}
            onMove={move}
            mention={mention}
            onPickMention={pickMention}
            onHoverMention={hoverMention}
          />
        </PageFactsProvider>
      </section>
    );
  }
  const root = createRoot(host);
  window.closePage = () => root.unmount();
  root.render(
    <AgentPresentation value={options.holdMentionAgents ? presentedAgents : []}>
      <Page />
    </AgentPresentation>,
  );
}
