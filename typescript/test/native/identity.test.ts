import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { describe, expect, it } from 'vite-plus/test';
import { expectError, runCli, withSandbox } from '../support/cli-process.js';

// The identity command matrix runs on both arms in
// go/internal/cli/identity_command_process_test.go. This case stays: it blocks
// the default root with a file, which the Go clitest guard refuses.
describe('native durable identity process boundary', () => {
  it('maps blocked storage to a bounded generic error', async () => {
    await withSandbox(async (sandbox) => {
      mkdirSync(sandbox.xdgConfigHome, { recursive: true });
      writeFileSync(sandbox.globalDir, 'directory blocker');
      const blocked = await runCli(sandbox, ['identity', 'list', '--json']);
      expect(blocked.status).toBe(1);
      expectError(blocked, 'IDENTITY_ERROR', 'Could not complete the identity operation.');
      expect(readFileSync(sandbox.globalDir, 'utf8')).toBe('directory blocker');
    });
  });
});
