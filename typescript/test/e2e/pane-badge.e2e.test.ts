import fs from 'node:fs';
import path from 'node:path';
import Database from 'better-sqlite3';
import { describe, expect, it } from 'vite-plus/test';
import { expectJsonResult } from './cli-assertions.js';
import { withE2EFixture, type E2EFixture } from './harness.js';
import { waitForFileContent } from './wait-for-file.js';

const BADGE_OPTION = '@tmt.badge';
const BORDER_OWNER = '@tmt.border';

function localOption(fixture: E2EFixture, option: string, pane = fixture.pane): string {
  return fixture.tmux(['show-options', '-p', '-qv', '-t', pane, option]);
}

// The other badge cases moved to Go: TestPaneBadgeProcess in go/internal/cli (#7706, rule 1).
describe('non-invasive pane badge presentation', { concurrent: false }, () => {
  // Kept: needs the provider runtime fixture (/opt/tmt-tests/claude); Go has no fake-provider equivalent yet (rule 3).
  it('keeps hook and talk recovery refreshes silent when window borders are off', async () => {
    await withE2EFixture(async (fixture) => {
      const shell = fixture.createShellPane('silent-badge');
      const pane = shell.pane;
      fixture.tmux(['set-option', '-w', '-t', pane, 'pane-border-status', 'off']);
      const scenario = path.join(fixture.root, 'silent-badge-scenario.json');
      const report = path.join(fixture.root, 'silent-badge-report.json');
      const nextScenario = path.join(fixture.root, 'silent-badge-next.json');
      const nextReport = path.join(fixture.root, 'silent-badge-next-report.json');
      const checkpoint = path.join(fixture.root, 'silent-badge-held');
      fs.writeFileSync(
        scenario,
        JSON.stringify([
          { args: ['name', 'Silent Badge', '-s', '--json'] },
          {
            args: ['__hook', 'claude', '--worker', '--work-budget-ms', '2000'],
            input: {
              hook_event_name: 'SessionStart',
              session_id: '55555555-5555-4555-8555-555555555555',
              source: 'startup',
            },
          },
        ])
      );
      fs.writeFileSync(nextScenario, JSON.stringify([{ args: ['whoami', '--json'], checkpoint }]));
      const quote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;
      const launch = (input: string, output: string, listen: boolean) => {
        const command = [
          'env',
          `TMT_HOME=${fixture.globalDir}`,
          '/opt/tmt-tests/claude',
          fixture.executables.cli.executable,
          input,
          output,
          ...(listen ? ['--listen'] : []),
        ]
          .map(quote)
          .join(' ');
        fixture.tmux(['send-keys', '-t', pane, '-l', command]);
        fixture.tmux(['send-keys', '-t', pane, 'Enter']);
      };
      launch(scenario, report, false);
      const results = JSON.parse(await waitForFileContent(report, { timeoutMs: 15000 })) as Array<{
        code: number;
        stdout: string;
        stderr: string;
        badge: string;
      }>;
      const running = '#[push-default]#[fg=green]●#[default]#[pop-default] Silent Badge (tmt)';
      expect(results[0].code).toBe(0);
      expect(results[0].stderr).toContain('hint: pane borders are off');
      expect(results[1].code).toBe(0);
      expect(results[1].stdout).toContain('Silent Badge');
      expect(results[1].stderr).toBe('');
      expect(results[1].badge).toBe(running);
      const readBadge = () =>
        fixture.tmux(['-u', 'show-options', '-p', '-qv', '-t', pane, BADGE_OPTION]).trim();
      const database = new Database(path.join(fixture.globalDir, 'tmt.db'), {
        readonly: true,
      });
      try {
        const readRuntime = () =>
          database
            .prepare('SELECT runtime_state, runtime_pid FROM bindings WHERE pane_id=?')
            .get(pane) as { runtime_state: string; runtime_pid: number };
        const before = readRuntime();
        expect(before.runtime_state).toBe('running');
        // Let the hook-admitted native runtime actually exit. The next runtime
        // waits before calling TMT, so only talk can admit its replacement.
        await fixture.waitFor(
          () =>
            !fs.existsSync(`/proc/${before.runtime_pid}`) &&
            fixture
              .tmux(['display-message', '-p', '-t', pane, '#{pane_pid}|#{pane_current_command}'])
              .trim() === `${shell.pid}|bash`,
          5000,
          'original provider exited and the same pane returned to its shell'
        );
        launch(nextScenario, nextReport, true);
        await fixture.waitFor(() => fs.existsSync(checkpoint), 15000, 'replacement provider held');
        expect(readRuntime()).toEqual(before);
        fixture.tmux(['set-option', '-p', '-u', '-t', pane, BADGE_OPTION]);
        fixture.tmux(['set-option', '-p', '-u', '-t', pane, 'pane-border-format']);
        fixture.tmux(['set-option', '-p', '-u', '-t', pane, BORDER_OWNER]);
        const talk = await fixture.runJsonCli([
          'talk',
          'Silent Badge',
          'quiet refresh',
          '--detach',
        ]);
        expectJsonResult(talk);
        expect(readBadge()).toBe(running);
        expect(localOption(fixture, BORDER_OWNER, pane)).not.toBe('');
        const after = readRuntime();
        expect(after.runtime_state).toBe('running');
        expect(after.runtime_pid).toBeGreaterThan(0);
        expect(after.runtime_pid).not.toBe(before.runtime_pid);
        expect(fs.existsSync(`/proc/${after.runtime_pid}`)).toBe(true);
      } finally {
        database.close();
      }
      fs.writeFileSync(checkpoint, 'continue');
      const resumed = JSON.parse(
        await waitForFileContent(nextReport, { timeoutMs: 15000 })
      ) as Array<{
        code: number;
        stderr: string;
      }>;
      expect(resumed[0].code).toBe(0);
      expect(resumed[0].stderr).toBe('');
      expect(
        fixture.tmux(['show-options', '-w', '-v', '-t', pane, 'pane-border-status']).trim()
      ).toBe('off');
    });
  });
});
