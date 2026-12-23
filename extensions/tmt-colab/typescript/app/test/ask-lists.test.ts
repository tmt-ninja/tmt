import { createElement, type ReactNode } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { beforeEach, expect, it, vi } from 'vite-plus/test';
import type { AgentDestination } from '../src/live-ask.js';
import { destination, id } from './ask-fixtures.js';

// The person's own identity is in the directory, but no Ask list offers it (#7122).
type Option = { value: string; label: string };
const shown = vi.hoisted(() => ({
  agents: [] as unknown[],
  options: [] as { value: string; label: string }[],
}));
vi.mock('../src/agent-directory.js', async (original) => ({
  ...(await original<object>()),
  useAgentDirectory: () => ({
    directory: { state: 'ready', agents: shown.agents },
    retry() {},
  }),
}));
vi.mock('../src/components/listbox.js', () => ({
  Listbox: ({ options }: { options: Option[] }) => {
    shown.options = options;
    return null;
  },
}));
vi.mock('@lexical/react/LexicalComposerContext', async (original) => ({
  ...(await original<object>()),
  useLexicalComposerContext: () => [{}],
}));
vi.mock('react-dom', async (original) => ({
  ...(await original<object>()),
  createPortal: (node: ReactNode) => node,
}));
vi.mock('@tmt/browser-ui/react', async (original) => ({
  ...(await original<object>()),
  BrowserDialog: ({ children }: { children: ReactNode }) => children,
}));

const { MessageToolbar } = await import('../src/components/message-toolbar.js');
const { fuzzyMessageCandidates } = await import('../src/components/message-composer-document.js');
const { askable } = await import('../src/message-recipient.js');
const { MetadataDialogs } = await import('../src/metadata-dialogs.js');
const { useQuestionAnswers } = await import('../src/use-question-answers.js');
const { useQuestionRecipient } = await import('../src/use-question-recipient.js');

const agent: AgentDestination = { ...destination(), presence: 'active' };
// An agent with the person's name, as far from them as any other agent; only the mark differs.
const namesake: AgentDestination = {
  ...agent,
  agent: id(7),
  agentName: 'pat',
  presence: 'offline',
};
const person: AgentDestination = { ...namesake, agent: id(9), person: true };
const everyone = [agent, namesake, person];
const agentIds = [agent.agent, namesake.agent];
const allIds = everyone.map((row) => row.agent);
/** What a hook returned while it rendered once. */
function hook<T>(use: () => T): T {
  let value!: T;
  renderToStaticMarkup(
    createElement(() => {
      value = use();
      return null;
    }),
  );
  return value;
}
const answers = (creator: string) =>
  hook(() =>
    useQuestionAnswers({
      group: { id: 'group', split: false } as never,
      members: [{ id: 'question', choices: [] }] as never,
      selected: 'question',
      registry: [],
      states: [],
      creator: { id: creator, name: 'pat' },
      associated: () => [],
      selectors: new Map(),
      attached: true,
      ask: {} as never,
      asks: [],
      title: 'Page',
      blocked: false,
    }),
  );
const binding = { ask: {}, canMetadata: () => true } as never;
const view = { questions: [] } as never;

beforeEach(() => {
  shown.agents = everyone;
  shown.options = [];
});

it("the composer's @ list leaves out the person and keeps an agent of the same name", () => {
  expect(fuzzyMessageCandidates(askable(everyone), 'pat')).toEqual([namesake]);
  // A list from before the mark reads as it did.
  const unmarked: AgentDestination = { ...person, person: undefined };
  expect(askable([agent, unmarked])).toEqual([agent, unmarked]);
});

it("a message's recipient control leaves out the person", () => {
  renderToStaticMarkup(
    createElement(MessageToolbar, {
      asked: [],
      candidates: everyone,
      disabled: false,
      recipientSlot: {} as HTMLElement,
    }),
  );
  expect(shown.options.map((option) => option.value)).toEqual(
    agentIds.map((value) => `${agent.machine}:${value}`),
  );
});

it("a question's recipients leave out the person, also as the default", () => {
  expect(answers(namesake.agent).agents).toEqual([agent, namesake]);
  expect(answers(namesake.agent).recipients).toEqual([namesake]);
  expect(answers(person.agent).recipients).toEqual([]);
  expect(hook(() => useQuestionRecipient(view, binding)).agents.map((row) => row.id)).toEqual(
    agentIds,
  );
});

it('the Creator dialog still offers the person', () => {
  renderToStaticMarkup(
    createElement(MetadataDialogs, { kind: 'creator', view, binding, onDismiss() {} }),
  );
  expect(shown.options.map((option) => option.value)).toEqual(allIds);
});
