import Database from 'better-sqlite3';
import fs from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vite-plus/test';
import { withE2EFixture, type E2EFixture } from './harness.js';
import { expectJsonResult } from './cli-assertions.js';

// These routing scenarios isolate immediate delivery; reply-batching owns windows.
function immediateNotices(fixture: E2EFixture) {
  fs.writeFileSync(
    path.join(fixture.globalDir, 'config.json'),
    JSON.stringify({ notifications: { replyBatchWindowMs: 0, typingQuietMs: 0 } })
  );
}

function rows(fixture: E2EFixture) {
  const database = new Database(path.join(fixture.globalDir, 'tmt.db'), { readonly: true });
  try {
    return database
      .prepare(
        `SELECT a.request_id, a.route_kind, a.wake_state, a.wait_active,
      a.recipient_attention_revision AS revision, a.recipient_attention_acknowledged_revision AS ack,
      n.reply_state, n.timeout_state, n.observed FROM request_attempts a
      LEFT JOIN request_notifications n USING(request_id) ORDER BY prepared_at_ms`
      )
      .all() as Array<{
      request_id: string;
      route_kind: string;
      wake_state: string;
      wait_active: number;
      revision: number;
      ack: number;
      reply_state: string | null;
      timeout_state: string | null;
      observed: number | null;
    }>;
  } finally {
    database.close();
  }
}

// The other routing cases moved to Go: TestSessionRoutingProcess in go/internal/cli (#7706, rule 1).
describe('session-aware durable routing', { concurrent: false }, () => {
  // Kept: needs the Codex hook runtime fixture (/opt/tmt-tests/hook-runtime/codex); Go has no fake-provider equivalent yet (rule 3).
  it('does not paste into an ended shell and recovers a fresh plain runtime without replaying old work', async () => {
    await withE2EFixture(async (fixture) => {
      immediateNotices(fixture);
      expectJsonResult(await fixture.runJsonCli(['name', 'sender']));
      const recipient = fixture.createShellPane('restart');
      const scenario = path.join(fixture.root, 'ended.json');
      const report = path.join(fixture.root, 'ended-report.json');
      const session = '33333333-3333-4333-8333-333333333333';
      fs.writeFileSync(
        scenario,
        JSON.stringify([
          { args: ['name', 'receiver', '-s', '--json'] },
          {
            args: ['__hook', 'codex'],
            input: { hook_event_name: 'SessionStart', source: 'startup', session_id: session },
          },
          {
            args: ['__hook', 'codex'],
            input: { hook_event_name: 'SessionEnd', reason: 'other', session_id: session },
          },
        ])
      );
      const quote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;
      const launch = (file: string, output: string, listen: boolean) => {
        const args = [
          'env',
          `TMT_HOME=${fixture.globalDir}`,
          '/opt/tmt-tests/hook-runtime/codex',
          fixture.executables.cli.executable,
          file,
          output,
          ...(listen ? ['--listen'] : []),
        ];
        fixture.tmux(['send-keys', '-t', recipient.pane, '-l', args.map(quote).join(' ')]);
        fixture.tmux(['send-keys', '-t', recipient.pane, 'Enter']);
      };
      launch(scenario, report, false);
      await fixture.waitFor(() => fs.existsSync(report), 10000, 'ended fixture');
      const results = JSON.parse(fs.readFileSync(report, 'utf8'));
      expect(results.every((value: { code: number }) => value.code === 0)).toBe(true);
      const offline = expectJsonResult(
        await fixture.runJsonCli(['talk', 'receiver', 'DO_NOT_PASTE_OLD', '--timeout', '1'])
      );
      expect(offline).toMatchObject({ status: 'queued', offline: true });
      expect(fixture.tmux(['capture-pane', '-p', '-t', recipient.pane])).not.toContain(
        'DO_NOT_PASTE_OLD'
      );
      fs.writeFileSync(scenario, '[]');
      const restarted = path.join(fixture.root, 'restarted.json');
      launch(scenario, restarted, true);
      await fixture.waitFor(() => fs.existsSync(restarted), 5000, 'fresh runtime readiness');
      const live = expectJsonResult(
        await fixture.runJsonCli(['talk', 'receiver', 'FRESH_ONLY', '--detach'])
      );
      expect(live).toMatchObject({ status: 'sent', pane: recipient.pane });
      const input = path.join(fixture.root, 'restarted.input.json');
      await fixture.waitFor(() => fs.existsSync(input), 5000, 'fresh runtime consumed paste');
      const lines = JSON.parse(fs.readFileSync(input, 'utf8')) as string[];
      expect(lines).toContain('FRESH_ONLY');
      expect(lines.join('\n')).not.toContain('DO_NOT_PASTE_OLD');
      expect(rows(fixture).map((row) => row.wake_state)).toEqual(['unavailable', 'sent']);
    });
  });
});
