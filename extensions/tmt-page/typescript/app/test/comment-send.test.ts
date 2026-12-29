import { expect, it, vi } from 'vite-plus/test';
import type { AskBinding } from '../src/ask-panel.js';
import { sendCommentAsks } from '../src/comment-send.js';
import type { CommentContext } from '../src/thread-store.js';
import { destination, id } from './ask-fixtures.js';

const origin = { message: { id: id(1), writer: id(2) } } as unknown as CommentContext;
const input = { title: 'Doc', url: 'https://example.test/x/colab/', quote: '', comment: 'Hello' };
const recipient = { ...destination(), agentName: 'ada' };
type Outcome = { state: string; adopted?: boolean };

/** A page whose Ask binding can be replaced, as a reconnect does. */
function page() {
  const steps: string[] = [];
  const now: { binding?: AskBinding } = {};
  const binding = (name: string, prepare: () => void, send: () => Outcome) =>
    ({
      current: () => now.binding,
      destinations: async () => {
        steps.push(`${name} directory`);
        return [];
      },
      prepare: vi.fn(async () => {
        steps.push(`${name} prepare`);
        prepare();
        return {
          preview: { view: { operationId: id(9) } },
          send: async () => {
            steps.push(`${name} send`);
            return send();
          },
        };
      }),
    }) as unknown as AskBinding;
  const accepted = (): Outcome => ({ state: 'accepted', adopted: true });
  const next = binding('new', () => {}, accepted);
  const replace = () => {
    now.binding = next;
  };
  return { steps, now, binding, accepted, replace };
}
const send = (binding: AskBinding) => sendCommentAsks(binding, origin, [recipient], input);

it('asks through the binding a reconnect left while the comment was recorded', async () => {
  const { steps, binding, accepted, replace } = page();
  const captured = binding('old', () => {}, accepted);
  replace();
  expect(await send(captured)).toEqual([]);
  expect(steps).toEqual(['new directory', 'new prepare', 'new send']);
});

it.each(['prepare', 'send'])('asks once more when the reconnect lands in %s', async (step) => {
  const { steps, now, binding, accepted, replace } = page();
  const lost = () => {
    replace();
    if (step === 'prepare') throw new Error('closed');
    return { state: 'failed', adopted: false };
  };
  const captured = binding(
    'old',
    step === 'prepare' ? lost : () => {},
    step === 'send' ? lost : accepted,
  );
  now.binding = captured;
  expect(await send(captured)).toEqual([]);
  expect(steps.slice(-3)).toEqual(['new directory', 'new prepare', 'new send']);
  expect(captured.prepare).toHaveBeenCalledOnce();
});

it('never sends an uncertain Ask again, whatever replaced its binding', async () => {
  const { steps, now, binding, replace } = page();
  const captured = binding(
    'old',
    () => {},
    () => {
      replace();
      return { state: 'uncertain' };
    },
  );
  now.binding = captured;
  expect(await send(captured)).toMatchObject([{ agent: 'ada', uncertain: true }]);
  expect(steps).toEqual(['old prepare', 'old send']);
});

it('reports an unadopted Ask at once while its binding stands, and a page that has none', async () => {
  const { steps, now, binding } = page();
  const captured = binding(
    'old',
    () => {},
    () => ({ state: 'failed', adopted: false }),
  );
  now.binding = captured;
  expect(await send(captured)).toMatchObject([{ uncertain: false, stage: 'admission' }]);
  expect(steps).toEqual(['old prepare', 'old send']);
  now.binding = undefined;
  expect(await send(captured)).toMatchObject([{ uncertain: false, stage: 'prepare' }]);
});

it('tells of a recipient that failed before the next one has answered', async () => {
  const { now, binding } = page();
  const outcomes: Promise<Outcome>[] = [Promise.resolve({ state: 'failed', adopted: false })];
  let answer!: (outcome: Outcome) => void;
  outcomes.push(new Promise((resolve) => (answer = resolve)));
  const captured = binding(
    'old',
    () => {},
    () => outcomes.shift() as unknown as Outcome,
  );
  now.binding = captured;
  const failed = vi.fn();
  const sent = sendCommentAsks(
    captured,
    origin,
    [recipient, { ...recipient, agentName: 'bob' }],
    input,
    undefined,
    undefined,
    failed,
  );
  await vi.waitFor(() => expect(outcomes).toHaveLength(0));
  expect(failed.mock.calls).toMatchObject([[{ agent: 'ada', uncertain: false }]]);
  answer({ state: 'accepted', adopted: true });
  expect(await sent).toMatchObject([{ agent: 'ada' }]);
  expect(failed).toHaveBeenCalledOnce();
});

it('a retried message that is in the discussion already is not its own earlier conversation (#9798)', async () => {
  const earlier = (id: string) => ({
    ref: { writer: origin.message.writer, id },
    revision: '1',
    body: 'Words',
    deviceName: 'Browser',
  });
  const prepare = vi.fn(async (_input: Parameters<AskBinding['prepare']>[0]) => {
    throw new Error('Stop here');
  });
  const other = '90000000-0000-4000-8000-00000000abcd';
  await sendCommentAsks({ prepare } as unknown as AskBinding, origin, [recipient], {
    ...input,
    conversation: { comments: [earlier(other), earlier(origin.message.id)], replies: [] },
  });
  const [asked] = prepare.mock.calls[0]!;
  expect(
    (asked as { context: typeof origin }).context.conversation?.comments.map(({ ref }) => ref.id),
  ).toEqual([other]);
});
