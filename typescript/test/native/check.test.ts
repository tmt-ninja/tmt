import { chmodSync, mkdirSync } from 'node:fs';
import { writeExecutable } from '../support/executable-fixture.mjs';
import Database from 'better-sqlite3';
import path from 'node:path';
import { describe, expect, it } from 'vite-plus/test';
import { expectError, runCli, withSandbox } from '../support/cli-process.js';

describe('native check process preflight', () => {
  it('reports a denied private tmux socket without preparing check or talk effects', async () => {
    await withSandbox(async (sandbox) => {
      const directory = path.join(sandbox.root, 'denied-tmux');
      mkdirSync(directory);
      const executable = path.join(directory, 'tmux');
      sandbox.env.PATH = `${directory}${path.delimiter}${sandbox.env.PATH ?? ''}`;
      const blocked = path.join(sandbox.root, 'blocked-socket-directory');
      mkdirSync(blocked);
      chmodSync(blocked, 0o600);
      try {
        for (const reason of [
          'Permission denied',
          'Operation not permitted',
          'Permission refusée',
        ]) {
          writeExecutable(
            executable,
            `#!/bin/sh\nprintf "error connecting to ${blocked}/private.sock (${reason})\\n" >&2\nexit 1\n`,
            0o755
          );
          for (const args of [
            ['check', '%14', '--json'],
            ['talk', '%14', 'must not send', '--detach', '--json'],
          ]) {
            const failed = await runCli(sandbox, args);
            expect(failed.status).toBe(1);
            expectError(failed, 'TMUX_PERMISSION_DENIED');
            expect(failed.stderr).toBe('');
          }
        }
      } finally {
        chmodSync(blocked, 0o700);
      }
      const database = new Database(sandbox.database, { readonly: true });
      try {
        expect(database.prepare('SELECT COUNT(*) AS count FROM request_attempts').get()).toEqual({
          count: 0,
        });
      } finally {
        database.close();
      }
    });
  });
});
