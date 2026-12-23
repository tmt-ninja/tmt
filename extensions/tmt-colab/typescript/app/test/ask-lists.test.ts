// @vitest-environment jsdom
import { act, createElement, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { beforeEach, expect, onTestFinished, test, vi } from 'vite-plus/test';
import { AnnotationInput } from '../src/annotation-input.js';
import type { AskBinding } from '../src/ask-panel.js';
import { QuestionGroupCard } from '../src/components/question-group-card.js';
import type { AgentDestination } from '../src/live-ask.js';
import { MetadataDialogs } from '../src/metadata-dialogs.js';
import { NewPageDialog } from '../src/new-page-dialog.js';
import type { PageBinding, PageView } from '../src/transport.js';
import { useQuestionRecipient } from '../src/use-question-recipient.js';
import { destination, id } from './ask-fixtures.js';
import { setupDialog, setupPage } from './page-component.js';

// The chips' popover needs layout, which Playwright owns; here it is the options it is given.
vi.mock('@tmt/browser-ui/react', async (original) => ({
  ...(await original<typeof import('@tmt/browser-ui/react')>()),
  BrowserChips: ({ options }: { options: { id: string; label: string }[] }) =>
    options.map(({ id, label }) => createElement('i', { key: id, 'data-chip-option': '' }, label)),
}));

// The same for the fields of New page: a menu that is always open, named by its trigger's id.
vi.mock('@tmt/browser-ui/ui', async (original) => {
  const pass = ({ children }: { children?: ReactNode }) => children;
  return {
    ...(await original<typeof import('@tmt/browser-ui/ui')>()),
    Select: ({ children }: { children?: ReactNode }) =>
      createElement('div', { 'data-select': '' }, children),
    SelectTrigger: ({ id }: { id?: string }) => createElement('b', { id }),
    SelectContent: pass,
    SelectItem: ({ children }: { children?: ReactNode }) => createElement('i', null, children),
  };
});

/** An agent and the person share a name, and one agent is offline: neither decides who is listed. */
const row = (n: number, agentName: string, extra: Partial<AgentDestination> = {}) => ({
  ...destination(),
  agent: id(n),
  agentName,
  ...extra,
});
const directory: AgentDestination[] = [
  row(6, 'Ada', { presence: 'active' }),
  row(7, 'Ada', { presence: 'active', person: true }),
  row(8, 'Reviewer', { presence: 'offline' }),
];

beforeEach(() => {
  setupPage();
  setupDialog();
  // jsdom has no layout: the editor measures its caret and a list scrolls to its active option.
  Range.prototype.getBoundingClientRect ??= () => new DOMRect();
  Element.prototype.scrollIntoView ??= () => {};
});

async function render(node: ReactNode) {
  const host = document.createElement('dialog');
  host.open = true;
  document.body.append(host);
  const root = createRoot(host);
  onTestFinished(() => act(() => root.unmount()));
  await act(async () => root.render(node));
  return host;
}
const binding = (rows = directory) =>
  ({ destinations: async () => structuredClone(rows) }) as unknown as AskBinding;
/** The options of the list that is open; a closed one stays in the document, hidden. */
const OPEN = '[role="listbox"]:not([hidden]) [role="option"]';
const labels = (selector: string) =>
  Array.from(document.querySelectorAll(selector), (node) => node.textContent);

const composer = (ask: AskBinding, insertMention = false) =>
  createElement(AnnotationInput, {
    binding: ask,
    discussion: {} as never,
    anchor: null,
    asks: [],
    title: 'Page',
    blocked: false,
    cancel() {},
    committed() {},
    ...(insertMention ? { activation: { id: 'mention', insertMention: true, consumed() {} } } : {}),
  });

test('the @ list offers every agent and never the person', async () => {
  await render(composer(binding(), true));
  await vi.waitFor(() =>
    expect(labels(OPEN)).toEqual(['@Ada · My machine', '@Reviewer · My machine · offline']),
  );
});

test("a comment's recipient control offers every agent and never the person", async () => {
  const host = await render(composer(binding()));
  const control = host.querySelector<HTMLButtonElement>('.recipient-control')!;
  await act(async () => {
    control.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }));
  });
  expect(labels(`${OPEN} .agent-chip-name`)).toEqual(['@Ada', '@Reviewer']);
});

test("a question's answer recipients offer every agent and never the person", async () => {
  await render(
    createElement(QuestionGroupCard, {
      group: { id: 'g', title: null, questions: ['q'] },
      members: [{ id: 'q', title: 'Which?', kind: 'short', choices: [], other: false } as never],
      selected: 'q',
      onSelect() {},
      associated: () => [],
      selectors: new Map(),
      attached: true,
      limited: false,
      ask: binding(),
      discussion: {} as never,
      asks: [],
      title: 'Page',
      blocked: false,
      expanded: true,
      onToggle() {},
      onCollapse() {},
      renderBlock: (_id, content) => content,
    }),
  );
  expect(labels('[data-chip-option]')).toEqual(['@Ada', '@Reviewer']);
});

const owned = {
  ask: binding(),
  canMetadata: () => true,
  metadataRevision: async () => '1',
} as unknown as PageBinding;
const view = { title: 'Page', threads: [], asks: [] } as unknown as PageView;

test("a question's registered recipient offers every agent and never the person", async () => {
  function Probe() {
    const { agents } = useQuestionRecipient(view, owned);
    return createElement('output', null, JSON.stringify(agents));
  }
  const host = await render(createElement(Probe));
  expect(JSON.parse(host.textContent!)).toEqual([
    { id: id(6), name: 'Ada' },
    { id: id(8), name: 'Reviewer' },
  ]);
});

test('the Creator dialog still offers the person', async () => {
  await render(
    createElement(MetadataDialogs, { kind: 'creator', view, binding: owned, onDismiss() {} }),
  );
  expect(labels('[role="option"]')).toEqual(['Ada', 'Ada', 'Reviewer']);
});

test("New page's Owner and Creator fields still offer the person", async () => {
  const management = {
    readTemplates: async () => ({ templates: [] }),
    agents: async () => directory.map(({ agent, agentName }) => ({ id: agent, name: agentName })),
  };
  await render(
    createElement(NewPageDialog, {
      open: true,
      onClose() {},
      focusFallback: () => null,
      management: management as never,
    }),
  );
  const offered = (field: string) => labels(`[data-select]:has([id$="${field}"]) i`).slice(1);
  expect(offered('owner')).toEqual(['Ada', 'Ada', 'Reviewer']);
  expect(offered('-creator')).toEqual([
    'Ada · My machine',
    'Ada · My machine',
    'Reviewer · My machine',
  ]);
});

test('a list without the mark, from an older Core or Remote, is offered whole', async () => {
  const unmarked = directory.map((agent) => ({ ...agent, person: undefined }));
  await render(composer(binding(unmarked), true));
  await vi.waitFor(() => expect(labels(OPEN)).toHaveLength(3));
});
