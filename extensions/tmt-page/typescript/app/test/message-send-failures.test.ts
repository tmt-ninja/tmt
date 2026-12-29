import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { expect, it } from 'vite-plus/test';
import type { PageAsk } from '../src/ask-panel.js';
import { ThreadSendFailureContext, type MessageSendFailure } from '../src/comment-send.js';
import { MessageSendFailures, SendFailureStore } from '../src/comment-send-failures.js';
import { text } from '../src/strings.js';

const message = { writer: 'device', id: 'message' };
const failure = (over: Partial<MessageSendFailure> = {}) =>
  ({
    agent: 'cedar',
    message: message.id,
    recipient: { machine: 'studio', agent: 'cedar-id' },
    input: { context: { message } },
    uncertain: true,
    ...over,
  }) as unknown as MessageSendFailure;
const ask = (over: Partial<PageAsk> = {}) =>
  ({
    machine: 'studio',
    agent: 'cedar-id',
    messageIds: [message.id],
    state: 'accepted',
    ...over,
  }) as unknown as PageAsk;

function lines(failures: readonly MessageSendFailure[], asks: readonly PageAsk[]) {
  const store = new SendFailureStore();
  for (const value of failures) store.value().record(value);
  const markup = renderToStaticMarkup(
    createElement(
      ThreadSendFailureContext,
      { value: store.value() },
      createElement(MessageSendFailures, { message, blocked: false, asks }),
    ),
  );
  return {
    count: markup.split('data-testid="recipient-failure"').length - 1,
    unconfirmed: markup.includes(text.askUnconfirmed),
    notDelivered: markup.includes(text.askNotDelivered),
  };
}

it('leaves out an uncertain line without a record once the page has the Ask of its agent (#9809)', () => {
  expect(lines([failure()], [])).toEqual({ count: 1, unconfirmed: true, notDelivered: false });
  expect(lines([failure()], [ask()]).count).toBe(0);
});

it('keeps the line of an agent that has no Ask of its own', () => {
  expect(lines([failure()], [ask({ agent: 'oak-id' })]).count).toBe(1);
  expect(lines([failure()], [ask({ machine: 'laptop' })]).count).toBe(1);
});

it('keeps a line that was not delivered, and an uncertain one with its record, beside an Ask', () => {
  expect(lines([failure({ uncertain: false })], [ask()])).toEqual({
    count: 1,
    unconfirmed: false,
    notDelivered: true,
  });
  expect(lines([failure({ record: ask({ state: 'uncertain' }) as never })], [ask()]).count).toBe(1);
});
