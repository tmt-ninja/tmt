import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { afterEach, expect, it, vi } from 'vite-plus/test';
import { AskPanel, type PageAsk } from '../src/ask-panel.js';
import { ConversationPresentation } from '../src/components/conversation-presentation.js';
import { text } from '../src/strings.js';
import { id } from './ask-fixtures.js';

afterEach(() => {
  vi.unstubAllGlobals();
});

// The page spec still checks the visible mark, live replacement and absence of a resend.
// Pin the actual words independently of the string catalog used by the mounted Chat.
for (const [reason, copy] of [
  ['REMOTE_SCOPE_DENIED', text.askScopeDenied],
  ['REMOTE_INPUT_INVALID', 'Remote rejected this message. Write a new message.'],
  ['REMOTE_RATE_LIMITED', 'Remote is busy. Try again later.'],
  [
    'REMOTE_INTENT_CONFLICT',
    'This operation already has a different message. Write a new message.',
  ],
  ['REMOTE_CLOSED', 'Remote is closed. Reconnect before writing another message.'],
  ['REMOTE_SESSION_ENDED', 'Your Remote session ended. Reconnect before writing another message.'],
] as const) {
  it(`renders the recovery advice for ${reason} in Chat`, () => {
    vi.stubGlobal('location', new URL('https://example.test/colab/'));
    const record: PageAsk = {
      operationId: id(21),
      writer: id(4),
      agent: id(6),
      agentName: 'Agent 1',
      deviceName: 'You',
      issuedAt: 1,
      machine: id(5),
      message: 'Explain this page',
      state: 'refused',
      canTrack: true,
      reason,
    };
    const markup = renderToStaticMarkup(
      createElement(
        ConversationPresentation.Provider,
        { value: 'chat' },
        createElement(AskPanel, { records: [record], blocked: false }),
      ),
    );
    expect(markup).toContain(copy);
    expect(markup).toContain('Not delivered');
    expect(markup).not.toContain('conversation-status-actions');
  });
}
