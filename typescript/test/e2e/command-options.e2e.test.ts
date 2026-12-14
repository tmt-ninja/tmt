import { describe, expect, it } from 'vite-plus/test';
import { withE2EFixture } from './harness.js';

describe('command option ownership', { concurrent: false }, () => {
  it('preserves root options and literal payloads through send, reply, and read', async () => {
    await withE2EFixture(async (fixture) => {
      expect((await fixture.runJsonCli(['this', 'GrammarPeer'])).code).toBe(0);
      expect(
        (await fixture.runJsonCli(['preamble', 'set', 'GrammarPeer', 'MUST NOT BE INJECTED'])).code
      ).toBe(0);
      const metadata = fixture.paneMetadata(fixture.pane);
      const message = '--json --timeout=0 literal payload';
      const sent = await fixture.runJsonCli<{ requestId: string; response: string }>([
        '--timeout=10',
        '--delay=0',
        '--no-preamble',
        'send',
        'GrammarPeer',
        '--',
        message,
      ]);
      expect(sent.code, sent.stderr || sent.stdout).toBe(0);
      expect(sent.json?.response).toBe(`mock-agent response: ${message}`);
      const requestId = sent.json?.requestId;
      expect(requestId).toMatch(/^req_[0-9a-f-]+$/);
      const request = await fixture.waitForEvent(
        (event) => event.event === 'request' && event.requestId === requestId
      );
      expect(request.message).toBe(message);
      await fixture.waitForEvent(
        (event) => event.event === 'summary' && event.requestId === requestId
      );
      const captured = await fixture.runJsonCli<{ lines: number; output: string }>([
        '--lines=0',
        'read',
        'GrammarPeer',
      ]);
      expect(captured.code).toBe(0);
      expect(captured.json?.lines).toBe(0);
      expect(captured.json?.output).toContain(`mock-agent summary: ${message}`);
      expect(fixture.paneMetadata(fixture.pane)).toBe(metadata);
    });
  });
});
