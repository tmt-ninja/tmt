import fs from 'node:fs';
import { describe, expect, it } from 'vite-plus/test';
import { expectJsonResult } from './cli-assertions.js';
import { withE2EFixture, type E2EFixture } from './harness.js';

async function withTwoServers(callback: (a: E2EFixture, b: E2EFixture) => Promise<void>) {
  const servers: E2EFixture[] = [];
  try {
    await withE2EFixture(async (a) => {
      servers.push(a);
      await withE2EFixture(
        async (b) => {
          servers.push(b);
          expect(a.pane).toBe(b.pane);
          expect(a.socketPath).not.toBe(b.socketPath);
          expect(a.serverPid).not.toBe(b.serverPid);
          await callback(a, b);
        },
        { globalDir: a.globalDir }
      );
    });
  } finally {
    for (const server of servers) {
      await server.waitFor(
        () => !server.serverProcessIsRunning() && !server.mockProcessIsRunning(),
        2_000,
        'both private server and mock process cleanup'
      );
      expect(fs.existsSync(server.root)).toBe(false);
      expect(fs.existsSync(server.socketRoot)).toBe(false);
    }
  }
}

// The cross-server identity cases moved to Go: TestMultiServerProcess in go/internal/cli (#7706, rule 1).
describe('global identities across isolated tmux servers', { concurrent: false }, () => {
  // Kept: a harness self-test of this fixture's two-server cleanup; Go has no such fixture.
  it('cleans both private servers and their shared storage when a scenario throws', async () => {
    await expect(
      withTwoServers(async (a, b) => {
        expectJsonResult(await a.runJsonCli(['name', 'Local']));
        expectJsonResult(await b.runJsonCli(['name', 'Remote']));
        throw new Error('intentional multi-server scenario failure');
      })
    ).rejects.toThrow('intentional multi-server scenario failure');
  });
});
