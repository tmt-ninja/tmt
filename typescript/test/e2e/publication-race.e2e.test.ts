import { describe, expect, it } from 'vite-plus/test';
import { E2EFixture } from './harness.js';

// The publication cases moved to Go: TestPublicationRaceProcess in go/internal/cli (#7706, rule 1).
describe('crash-safe identity publication', { concurrent: false }, () => {
  // Kept: a harness self-test of this fixture's own paused-child cleanup; Go has no such fixture.
  it('cleans a paused CLI process when a scenario throws', async () => {
    const fixture = new E2EFixture();
    let childPid = 0;
    const run = async (): Promise<void> => {
      try {
        await fixture.start({ metadataBarrier: { phase: 'before' } });
        const child = fixture.runCliProcess(['--json', 'name', 'Cleanup']);
        childPid = child.pid;
        await fixture.waitForMetadataBarrier('entered');
        throw new Error('intentional scenario failure');
      } finally {
        await fixture.stop();
      }
    };

    await expect(run()).rejects.toThrow('intentional scenario failure');
    expect(() => process.kill(-childPid, 0)).toThrow();
  }, 12_000);
});
