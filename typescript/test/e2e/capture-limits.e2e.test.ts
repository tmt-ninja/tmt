import fs from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vite-plus/test';
import { withE2EFixture } from './harness.js';

describe('capture numeric contract', { concurrent: false }, () => {
  // "reports invalid loaded config without touching tmux or rewriting its config" and
  // "rejects invalid counts before creating storage or invoking tmux" moved to Go:
  // TestCaptureLimitsProcess in go/internal/cli (#7706, rule 1). The mock-agent case stays.

  it('captures causal mock output at zero and the supported maximum without changing binding', async () => {
    await withE2EFixture(async (fixture) => {
      expect((await fixture.runJsonCli(['name', 'CapturePeer'])).code).toBe(0);
      const message = 'capture boundary response';
      expect(
        (await fixture.runJsonCli(['talk', 'CapturePeer', message, '--timeout', '10'])).code
      ).toBe(0);
      await fixture.waitForEvent((event) => event.event === 'summary' && event.message === message);
      const metadata = fixture.paneMetadata(fixture.pane);
      fs.writeFileSync(
        path.join(fixture.globalDir, 'config.json'),
        JSON.stringify({ defaults: { captureLines: 0 } })
      );
      for (const [command, value] of [
        ['check', '0'],
        ['read', '2147483647'],
      ] as const) {
        const result = await fixture.runJsonCli<{ lines: number; output: string }>([
          command,
          'CapturePeer',
          ...(value === '0' ? [] : [`--lines=${value}`]),
        ]);
        expect(result.code).toBe(0);
        expect(result.json?.lines).toBe(Number(value));
        expect(result.json?.output).toContain(`mock-agent summary: ${message}`);
      }
      expect(fixture.paneMetadata(fixture.pane)).toBe(metadata);
    });
  });
});
