import { describe, expect, it } from 'vite-plus/test';
import { withE2EFixture } from './harness.js';

// The publication, reconciliation and presentation cases moved to Go:
// TestBindingReconciliationProcess in go/internal/cli (#7706, rule 1).
describe('binding publication, reconciliation and presentation', { concurrent: false }, () => {
  // Kept: a harness self-test of this fixture's metadata barrier wait; Go has no such fixture.
  it('fails a barrier wait at once, with the exit status and output, when the CLI exits first', async () => {
    await withE2EFixture(
      async (fixture) => {
        fixture.enableMetadataBarrier({ phase: 'after' });
        // An unknown command fails before any pane metadata is written, so the CLI can never reach the barrier.
        const early = fixture.runCliProcess(['--json', 'no-such-command']);
        const started = Date.now();
        const error = await fixture.waitForMetadataBarrier('applied', { child: early }).then(
          () => undefined,
          (rejection: unknown) => rejection
        );
        expect(error).toBeInstanceOf(Error);
        expect((error as Error).message).toMatch(
          /The CLI exited with code [1-9]\d* before metadata barrier 'applied'\.\nstdout: /
        );
        expect((error as Error).message).toContain('no-such-command');
        expect(Date.now() - started).toBeLessThan(5_000);
        expect((await early.result).code).not.toBe(0);
      },
      { mode: 'input-log' }
    );
  });
});
