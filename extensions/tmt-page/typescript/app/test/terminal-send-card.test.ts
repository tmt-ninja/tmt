// @vitest-environment jsdom
import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { expect, test } from 'vite-plus/test';
import { TerminalSendCard } from '../src/terminal-send-card.js';
import { text } from '../src/strings.js';
import type { TerminalSend } from '../src/ask-remote.js';

const send: TerminalSend = {
  sendId: 'req_1',
  terminalId: 'term_1',
  memberId: 'member',
  member: 'gui-4',
  terminal: 'Terminal 1',
  senderId: 'agent',
  sender: 'Atlas',
  line: 'cargo test -p tmt-ops header::spinner',
  createdAtMs: 1000,
  expiresAtMs: 1000 + 9 * 60_000,
  state: 'pending',
};
function render(now: number) {
  const host = document.createElement('div');
  host.innerHTML = renderToStaticMarkup(
    createElement(TerminalSendCard, {
      send,
      now,
      async answer() {
        throw new Error('Unexpected answer');
      },
    }),
  );
  return host.querySelector<HTMLElement>('.terminal-send')!;
}
test('the waiting card identifies the sender and terminal, line and minutes remaining', () => {
  const card = render(send.createdAtMs);
  expect(card.textContent).toContain(text.terminalSend.title('Atlas', 'gui‑4 › Terminal 1'));
  expect(card.textContent).toContain('cargo test -p tmt-ops header::spinner');
  expect(card.textContent).toContain(text.terminalSend.expires(9));
});
test('at the expiry boundary a pending request has an outcome and no actions', () => {
  const card = render(send.expiresAtMs);
  expect(card.querySelector('button')).toBeNull();
  expect(card.textContent).toContain(text.terminalSend.outcome.expired);
  expect(card.querySelector('.terminal-send-actions')).toBeNull();
  expect(card.textContent).not.toContain(text.terminalSend.allow);
});
