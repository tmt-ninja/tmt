import { describe, expect, it } from 'vite-plus/test';
import { E2EFixture, withE2EFixture } from './harness.js';
import { requestAttempts as attempts, preambleCounters } from './request-state-oracle.js';

interface TalkOutput {
  status: string;
  requestId: string;
  response?: string;
  error?: { code: string; stage?: string };
}

function cadence(fixture: E2EFixture): number {
  const counts = Object.values(preambleCounters(fixture));
  expect(counts).toHaveLength(1);
  return counts[0];
}

describe('transactional live request bookkeeping', { concurrent: false }, () => {
  it('consumes uncertain submit cadence once and preserves the next actual payload', async () => {
    await withE2EFixture(async (fixture) => {
      expect((await fixture.runJsonCli(['name', 'Receiver'])).code).toBe(0);
      expect(
        (await fixture.runJsonCli(['preamble', 'set', 'Receiver', 'Review carefully.'])).code
      ).toBe(0);
      expect((await fixture.runJsonCli(['config', 'set', 'preambleEvery', '3'])).code).toBe(0);
      const uncertain = await fixture.runJsonCli<TalkOutput>(
        ['talk', 'RECEIVER', 'uncertain first input', '--timeout', '8'],
        // Keep the trace specific to request transport, not a separate
        // originator hint after this intentionally interrupted delivery.
        { transportFault: { stage: 'submit' }, outsideTmux: true }
      );
      expect(uncertain).toMatchObject({
        code: 1,
        json: { error: { code: 'DELIVERY_UNCERTAIN', stage: 'submit' } },
      });
      const firstEvent = await fixture.waitForEvent(
        (event) =>
          event.event === 'submitted' &&
          event.message === '[SYSTEM: Review carefully.]\nuncertain first input'
      );
      expect(firstEvent.pid).toBe(fixture.panePid);
      expect(attempts(fixture)).toHaveLength(1);
      expect(attempts(fixture)[0]).toMatchObject({
        status: 'queued',
        route_kind: 'inbox',
        wake_state: 'uncertain',
        wait_active: 0,
        inject_preamble: 1,
        request_id: firstEvent.requestId,
      });
      expect(cadence(fixture)).toBe(1);
      const next = await fixture.runJsonCli<TalkOutput>([
        'talk',
        fixture.pane,
        'second actual input',
        '--timeout',
        '8',
      ]);
      expect(next).toMatchObject({ code: 0, json: { status: 'completed' } });
      const nextEvent = await fixture.waitForEvent(
        (event) =>
          event.event === 'submitted' &&
          event.requestId === next.json?.requestId &&
          event.pid === fixture.panePid
      );
      expect(nextEvent.message).toBe('second actual input');
      expect(cadence(fixture)).toBe(2);
      expect(attempts(fixture).find((row) => row.request_id === nextEvent.requestId)).toMatchObject(
        {
          status: 'queued',
          route_kind: 'inbox',
          wake_state: 'sent',
          wait_active: 0,
          inject_preamble: 0,
        }
      );
      expect(fixture.events().filter((event) => event.event === 'request')).toHaveLength(2);
      expect(
        fixture.transportTrace().filter((line) => line.startsWith('submit.before'))
      ).toHaveLength(1);
    });
  }, 20_000);
});
