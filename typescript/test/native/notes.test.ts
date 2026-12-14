import { realpathSync } from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vite-plus/test';
import { parseWholeStdout, runCli, type Sandbox, withSandbox } from '../support/cli-process.js';

describe('saved identity notes path', () => {
  it('honors a relative explicit config root and still prints an absolute path', async () => {
    await withSandbox(async (sandbox) => {
      const selected: Sandbox = {
        ...sandbox,
        cli: {
          executable: '/usr/bin/env',
          args: ['TMT_HOME=relative-state', sandbox.cli.executable, ...sandbox.cli.args],
        },
      };
      const created = await runCli(selected, ['identity', 'create', 'Relative', '--json']);
      expect(created.status).toBe(0);
      const { identity } = parseWholeStdout(created) as { identity: { id: string; name: string } };
      const result = await runCli(selected, [
        'notes',
        'path',
        '--identity',
        identity.name,
        '--json',
      ]);
      expect(result.status).toBe(0);
      expect(parseWholeStdout(result)).toEqual({
        identityId: identity.id,
        path: path.join(
          realpathSync(sandbox.cwd),
          'relative-state',
          'notes',
          identity.id,
          'notes.md'
        ),
        created: true,
      });
    });
  });
});
