// @vitest-environment jsdom
// The Ask lists never offer the person (#7122). Core marks the person's row and Remote forwards
// the mark; Colab leaves that row out of the three ask lists and keeps it everywhere else.
import type { BrowserChipsProps } from '@tmt/browser-ui/react';
import { act, createElement, type ReactElement } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, onTestFinished, test, vi } from 'vite-plus/test';
import { createRemoteClient } from '../src/ask-remote.js';
import { AnnotationInput } from '../src/annotation-input.js';
import { ChatPanel } from '../src/chat-panel.js';
import { QuestionGroupCard } from '../src/components/question-group-card.js';
import { LiveAsk } from '../src/live-ask.js';
import { MetadataDialogs } from '../src/metadata-dialogs.js';
import { NewPageDialog } from '../src/new-page-dialog.js';
import { QuestionRecipientPicker } from '../src/question-recipient-picker.js';
import { text } from '../src/strings.js';
import type { PageBinding, PageView } from '../src/transport.js';
import type { ThreadBinding } from '../src/thread-store.js';
import { useQuestionRecipient } from '../src/use-question-recipient.js';
import { id, RemoteDouble } from './ask-fixtures.js';
import { setupDialog, setupLoadedFonts, setupPage } from './page-component.js';

vi.mock('../src/design-system.js', () => ({}));
// The answer card's picker, recorded: what it offers and who it already holds.
const chips = vi.hoisted(() => ({ offered: [] as string[], chosen: [] as string[] }));
vi.mock('@tmt/browser-ui/react', async (original) => ({
  ...(await original<object>()),
  BrowserChips: (props: BrowserChipsProps) => {
    chips.offered = props.options.map((option) => option.id.split(':').at(-1)!);
    chips.chosen = props.items.map((item) => item.id.split(':').at(-1)!);
    return null;
  },
}));

const AGENT = id(6);
const PERSON = id(7);
// The two share a name, so only the mark can tell them apart.
const marked = [
  { id: AGENT, name: 'ben', presence: 'active' as const },
  { id: PERSON, name: 'ben', presence: 'offline' as const, person: true },
];
/** A list from an older Core or Remote: the same rows without the mark. */
const unmarked = marked.map(({ person: _person, ...row }) => row);

async function remoteClient(rows: typeof marked | typeof unmarked) {
  const unused = async () => {
    throw new Error('The lists send nothing');
  };
  return createRemoteClient(
    new URL('https://example.test/x/colab/'),
    {
      operations: () => ({
        listAgents: async () => rows,
        send: unused,
        operation: unused,
        result: unused,
      }),
    },
    { sessionId: id(9), serverTimeMs: Date.now(), grantRevision: 1, expiresAtMs: null },
  );
}

/** The page's real Ask binding over the real Remote adapter, so the mark crosses every layer. */
async function askBinding(rows: typeof marked | typeof unmarked) {
  const client = await remoteClient(rows);
  return new LiveAsk({
    space: 'a'.repeat(32),
    page: id(1),
    sharing: 'private',
    deviceId: id(4),
    key: {} as CryptoKey,
    publicKey: new Uint8Array(32),
    remote: Object.assign(new RemoteDouble(), { listAgents: client.listAgents }),
    own: () => ({}),
    publish: async () => {},
    connection: async () => {
      throw new Error('The lists publish nothing');
    },
  });
}

async function mount(element: ReactElement) {
  setupPage();
  setupDialog();
  setupLoadedFonts();
  // jsdom has no layout, and the open Creator list scrolls to its active row.
  const scroll = Element.prototype.scrollIntoView;
  Element.prototype.scrollIntoView = () => {};
  onTestFinished(() => {
    Element.prototype.scrollIntoView = scroll;
  });
  const root = createRoot(document.getElementById('root')!);
  onTestFinished(() => act(() => root.unmount()));
  await act(async () => root.render(element));
}

const options = (label: string) =>
  [...document.querySelectorAll(`[role="listbox"][aria-label="${label}"] [role="option"]`)].map(
    (option) => option.id,
  );
const settle = (assertion: () => void) =>
  vi.waitFor(async () => {
    await act(async () => {});
    assertion();
  });

test('the Remote adapter forwards the mark and keeps the row', async () => {
  expect(await (await remoteClient(marked)).listAgents()).toEqual(marked);
  expect(await (await remoteClient(unmarked)).listAgents()).toEqual(unmarked);
});

for (const [name, rows, offered] of [
  ['leave out the marked person', marked, 1],
  ['keep every row of a list without the mark', unmarked, 2],
] as const) {
  test(`Chat's @ list and the recipient control ${name}`, async () => {
    const binding = await askBinding(rows);
    await mount(
      createElement(ChatPanel, {
        threads: [],
        asks: [],
        binding,
        title: 'Page',
        blocked: false,
        close() {},
      }),
    );
    await settle(() => {
      expect(options(text.messageLabel)).toHaveLength(offered);
      expect(options(text.recipientMenu)).toHaveLength(offered);
    });
  });

  test(`question recipients ${name}`, async () => {
    const binding = await askBinding(rows);
    function Recipient() {
      const recipient = useQuestionRecipient(
        { archived: false } as PageView,
        { ask: binding, canMetadata: () => true } as unknown as PageBinding,
      );
      return createElement(QuestionRecipientPicker, {
        question: {
          id: id(55),
          title: 'Which?',
          state: 'open',
          attribution: { writerId: id(4), timeMs: 1 },
        },
        agents: recipient.agents,
        directory: recipient.directory,
        hasDirectory: recipient.hasDirectory,
        retry: recipient.retry,
        pending: false,
        onChoose() {},
      });
    }
    await mount(createElement(Recipient));
    // The first option follows the page's creator.
    await settle(() => expect(options(text.metadata.recipient)).toHaveLength(offered + 1));
  });

  test(`answer recipients ${name}`, async () => {
    await mount(answerCard(await askBinding(rows), AGENT));
    await settle(() => {
      expect(chips.offered).toEqual([AGENT, PERSON].slice(0, offered));
      expect(chips.chosen).toEqual([AGENT]);
    });
  });
}

/** One open question on a page `creator` made, so the creator is the answer's default. */
function answerCard(binding: LiveAsk, creator: string) {
  const question = { id: 'q1', title: 'Which', choices: [], other: true, multiple: false };
  return createElement(QuestionGroupCard, {
    group: { id: 'g1', title: 'Kickoff', questions: ['q1'] },
    members: [question as never],
    selected: 'q1',
    creator: { id: creator, name: 'ben' },
    // A registry with no recipient of its own: the page's creator is the default.
    registry: [],
    states: [],
    onSelect() {},
    associated: () => [],
    selectors: new Map(),
    attached: true,
    limited: false,
    ask: binding,
    asks: [],
    title: 'Page',
    blocked: false,
    expanded: true,
    onToggle() {},
    onCollapse() {},
    renderBlock: (_id: string, content) => content,
  });
}

test('a page the person created gives an answer no default recipient', async () => {
  await mount(answerCard(await askBinding(marked), PERSON));
  await settle(() => {
    expect(chips.offered).toEqual([AGENT]);
    expect(chips.chosen).toEqual([]);
  });
});

/** Names that differ, so a typed token names one row. */
const named = [{ ...marked[0], name: 'ada' }, marked[1]];
const mentionOfPerson = (defaultCreator: boolean) => ({
  value: '@ben hello',
  edited: !defaultCreator,
  mentions: [
    {
      key: { machine: id(5), agent: PERSON },
      range: { start: 0, end: 4 },
      ...(defaultCreator ? { defaultCreator: true as const } : {}),
    },
  ],
});

for (const [name, draft] of [
  ['an exactly typed @name of the person', { initialValue: '@ben hello' }],
  ['a kept draft that mentions the person', { initialEdit: mentionOfPerson(false) }],
  ['a kept default mention of the person', { initialEdit: mentionOfPerson(true) }],
] as const) {
  test(`${name} is still sent`, async () => {
    const binding = await askBinding(named);
    await mount(
      createElement(AnnotationInput, {
        binding,
        discussion: { deviceId: id(4) } as ThreadBinding,
        anchor: null,
        asks: [],
        title: 'Page',
        blocked: false,
        creationRecipient: { agentId: PERSON, label: 'ben' },
        ...draft,
        cancel() {},
        committed() {},
      }),
    );
    await settle(() => {
      // The directory has answered: the agent alone is offered, plus the mention to take off.
      expect(options(text.messageLabel)).toHaveLength(1);
      expect(options(text.recipientMenu)).toHaveLength(2);
    });
    const written = document.querySelector('[role="combobox"]')!.textContent;
    expect(written).toContain('@ben');
    expect(written).toContain('hello');
    const send = [...document.querySelectorAll('button')].find(
      (button) =>
        button.textContent === text.askSend || button.getAttribute('aria-label') === text.askSend,
    )!;
    expect(send.disabled).toBe(false);
    expect(document.body.textContent).not.toContain('is unavailable');
  });
}

test('a page the person created offers no creator default', async () => {
  const binding = await askBinding(marked);
  await mount(
    createElement(ChatPanel, {
      threads: [],
      asks: [],
      binding,
      title: 'Page',
      blocked: false,
      creationRecipient: { agentId: PERSON, label: 'ben' },
      close() {},
    }),
  );
  await settle(() => {
    // The agent alone: neither a row for the person nor the "start with the creator" row.
    expect(options(text.recipientMenu)).toHaveLength(1);
    expect(document.querySelector('[role="combobox"]')!.textContent).toBe('');
  });
});

test('the Creator dialog still offers the person', async () => {
  const binding = await askBinding(marked);
  await mount(
    createElement(MetadataDialogs, {
      kind: 'creator',
      view: { archived: false } as PageView,
      binding: {
        ask: binding,
        canMetadata: () => true,
        metadataRevision: async () => '1',
      } as unknown as PageBinding,
      onDismiss() {},
    }),
  );
  await settle(() => expect(options(text.metadata.creator)).toHaveLength(2));
});

test('the New page owner and creator fields still offer the person', async () => {
  const client = await remoteClient(marked);
  await mount(
    createElement(NewPageDialog, {
      open: true,
      onClose() {},
      management: {
        // As the mounted app reads them: every directory row's ID and name.
        agents: async () => (await client.listAgents()).map(({ id, name }) => ({ id, name })),
        readTemplates: () => Promise.reject(new Error('No templates here')),
      },
    } as unknown as Parameters<typeof NewPageDialog>[0]),
  );
  await settle(() => {
    for (const agent of [AGENT, PERSON])
      // The owner field and the creator field.
      expect(document.querySelectorAll(`select option[value="${agent}"]`)).toHaveLength(2);
  });
});
