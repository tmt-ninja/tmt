import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import Database from 'better-sqlite3';
import { expect, it } from 'vite-plus/test';
import { withE2EFixture } from './harness.js';
import type { E2EFixture } from './harness.js';

const session = '33333333-3333-4333-8333-333333333333';
const quote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;
// Codex documents `model` (the active model slug) on every hook input.
const hook = (source: string, id = session, model = 'gpt-5.2-codex') => ({
  args: ['__hook', 'codex'],
  input: { hook_event_name: 'SessionStart', source, session_id: id, model },
});

async function waitForRuntimeExit(
  fixture: E2EFixture,
  runtimePid: number,
  status: string,
  timeoutMs = 5000
): Promise<void> {
  await fixture.waitFor(
    () => {
      try {
        process.kill(runtimePid, 0);
        return false;
      } catch (error) {
        if ((error as NodeJS.ErrnoException).code !== 'ESRCH') throw error;
      }
      return fs.existsSync(status) && fs.readFileSync(status, 'utf8') !== '';
    },
    timeoutMs,
    'runtime fixture reaped by its pane shell'
  );
  expect(fs.readFileSync(status, 'utf8')).toBe('0');
}

// "maps independent Codex then shared exact-thread hooks without using the server pane"
// and "$driver $reason session end permits same-process turnover" moved to Go:
// TestCodexHooksProcessIndependentThenShared and TestCodexHooksProcessSessionEndTurnover
// in go/internal/cli run this image's provider runtime in a private pane (#7706, rule 3).

it.each([false, true])(
  'plain talk reaches an idle Codex after SessionEnd without another start (legacy=%s)',
  async (legacy) => {
    await withE2EFixture(
      async (fixture) => {
        expect((await fixture.runJsonCli(['name', 'Idle sender', '-s'])).code).toBe(0);
        const home = path.join(fixture.root, 'home');
        fs.mkdirSync(home);
        const scenario = path.join(fixture.root, 'idle.json');
        const report = path.join(fixture.root, 'idle-report.json');
        const checkpoint = path.join(fixture.root, 'idle-checkpoint');
        const status = path.join(fixture.root, 'idle.status');
        fs.writeFileSync(
          scenario,
          JSON.stringify([
            hook('startup'),
            {
              args: ['__hook', 'codex'],
              input: { hook_event_name: 'SessionEnd', session_id: session, reason: 'other' },
            },
            // This gate changes no provider state. No SessionStart or user input follows End.
            { args: ['whoami', '--json'], checkpoint },
          ])
        );
        const pane = fixture.createShellPane('idle-codex').pane;
        const command = [
          'env',
          `HOME=${home}`,
          `TMT_HOME=${fixture.globalDir}`,
          fixture.executables.cli.executable,
          ...fixture.executables.cli.args,
          'run',
          '--no-channel',
          '-s',
          'Idle recipient',
          '/opt/tmt-tests/hook-runtime/codex',
          fixture.executables.cli.executable,
          scenario,
          report,
          '--listen',
        ]
          .map(quote)
          .join(' ');
        fixture.tmux([
          'send-keys',
          '-t',
          pane,
          '-l',
          `${command}; printf '%s' "$?" > ${quote(status)}`,
        ]);
        fixture.tmux(['send-keys', '-t', pane, 'Enter']);
        await fixture.waitFor(
          () => fs.existsSync(checkpoint),
          15000,
          'idle provider-ended runtime'
        );
        const db = new Database(path.join(fixture.globalDir, 'tmt.db'));
        let runtimePid = 0;
        try {
          const binding = () =>
            db.prepare('SELECT * FROM bindings WHERE pane_id = ?').get(pane) as {
              identity_id: string;
              runtime_pid: number;
              runtime_state: string;
              last_verified_at: string;
              launch_owner_pid: number;
              launch_owner_start_identity: string;
            };
          const ended = binding();
          runtimePid = ended.runtime_pid;
          expect(ended).toMatchObject({
            runtime_state: 'unknown',
            last_transition: 'ended',
            observed_provider_session_id: session,
          });
          expect(ended.launch_owner_pid).toBeGreaterThan(0);
          expect(ended.launch_owner_start_identity).toBeTruthy();
          expect(process.kill(runtimePid, 0)).toBe(true);
          expect(process.kill(ended.launch_owner_pid, 0)).toBe(true);
          if (legacy)
            db.prepare("UPDATE bindings SET runtime_state = 'ended' WHERE pane_id = ?").run(pane);
          const recorded = binding();

          // Exact PID alone is insufficient: a stopped recipient cannot accept input.
          process.kill(runtimePid, 'SIGSTOP');
          await fixture.waitFor(
            () => {
              return execFileSync('ps', ['-p', String(runtimePid), '-o', 'stat='], {
                encoding: 'utf8',
              })
                .trim()
                .startsWith('T');
            },
            5000,
            'fixture runtime stopped'
          );
          const refused = await fixture.runJsonCli(
            ['talk', 'Idle recipient', 'stopped JSON refusal', '--detach', '--force'],
            { transportTrace: true }
          );
          expect(refused.code).toBe(1);
          expect(refused.json).toMatchObject({
            deliveryState: 'not_delivered',
            error: {
              code: 'DELIVERY_PREPARATION_FAILED',
              message: expect.stringContaining('not delivered live'),
              suggestion: expect.stringContaining("tmt inbox --identity 'Idle recipient' --json"),
            },
          });
          const human = await fixture.runCli(
            ['talk', 'Idle recipient', 'stopped human refusal', '--detach', '--force'],
            { transportTrace: true }
          );
          expect(human.code).toBe(1);
          expect(human.stderr).toContain('not delivered live');
          expect(human.stderr).toContain("In the recipient's pane, start a new turn or session");
          expect(human.stderr).toContain("tmt resume 'Idle recipient' there");
          expect(fixture.transportTrace()).toEqual([]);
          process.kill(runtimePid, 'SIGCONT');

          const sent = await fixture.runJsonCli(
            ['talk', 'Idle recipient', 'idle delivery without typing', '--detach', '--force'],
            { transportTrace: true }
          );
          expect(sent.code).toBe(0);
          expect(sent.json).toMatchObject({ status: 'sent', pane });
          expect(sent.json?.offline).toBeUndefined();
          const { last_verified_at: before, ...original } = recorded;
          const { last_verified_at: after, ...preserved } = binding();
          expect(Date.parse(after)).toBeGreaterThanOrEqual(Date.parse(before));
          expect(preserved).toEqual(original);
          expect(
            db
              .prepare('SELECT wake_state FROM request_attempts WHERE request_id = ?')
              .get(sent.json?.requestId)
          ).toEqual({ wake_state: 'sent' });
          fs.writeFileSync(checkpoint, 'continue');
          const received = report.replace(/\.json$/, '.input.json');
          await fixture.waitFor(() => fs.existsSync(received), 5000, 'idle runtime consumed talk');
          const input = JSON.parse(fs.readFileSync(received, 'utf8')) as string[];
          expect(input.filter((line) => line === 'idle delivery without typing')).toHaveLength(1);
          expect(
            input.filter((line) => line.startsWith(`tmt reply ${sent.json?.requestId} `))
          ).toHaveLength(1);
          const results = JSON.parse(fs.readFileSync(report, 'utf8'));
          expect(results).toHaveLength(3);
          // whoami reports fresh runtime readiness; the SQL assertions above
          // separately prove that the provider observation was not repaired.
          expect(JSON.parse(results[2].stdout).sessionState).toBe('running');
          await waitForRuntimeExit(fixture, runtimePid, status);
        } finally {
          if (runtimePid) {
            try {
              process.kill(runtimePid, 'SIGCONT');
            } catch (error) {
              if ((error as NodeJS.ErrnoException).code !== 'ESRCH') throw error;
            }
          }
          db.close();
        }
      },
      { mode: 'input-log' }
    );
  }
);

it('requires the hook runtime to exit and be reaped after publishing its report', async () => {
  await withE2EFixture(
    async (fixture) => {
      const scenario = path.join(fixture.root, 'held-runtime.json');
      const report = path.join(fixture.root, 'held-runtime-report.json');
      const status = path.join(fixture.root, 'held-runtime.status');
      fs.mkdirSync(path.join(fixture.root, 'home'));
      fs.writeFileSync(
        scenario,
        JSON.stringify([{ args: ['name', 'Held Reader', '-s', '--json'] }, hook('startup')])
      );
      const pane = fixture.createShellPane('held-runtime').pane;
      const command = [
        'env',
        `HOME=${path.join(fixture.root, 'home')}`,
        `TMT_HOME=${fixture.globalDir}`,
        '/opt/tmt-tests/hook-runtime/codex',
        fixture.executables.cli.executable,
        scenario,
        report,
        '--listen',
      ]
        .map(quote)
        .join(' ');
      fixture.tmux([
        'send-keys',
        '-t',
        pane,
        '-l',
        `${command}; printf '%s' "$?" > ${quote(status)}`,
      ]);
      fixture.tmux(['send-keys', '-t', pane, 'Enter']);
      await fixture.waitFor(() => fs.existsSync(report), 15000, 'held runtime hook report');
      const results = JSON.parse(fs.readFileSync(report, 'utf8'));
      expect(
        results.every(
          (item: { code: number; stderr: string }) => item.code === 0 && item.stderr === ''
        )
      ).toBe(true);
      const db = new Database(path.join(fixture.globalDir, 'tmt.db'), { readonly: true });
      try {
        const identity = JSON.parse(results[0].stdout);
        expect(JSON.parse(results[1].stdout).hookSpecificOutput.additionalContext).toContain(
          identity.id
        );
        const { runtime_pid: pid } = db
          .prepare('SELECT runtime_pid FROM bindings WHERE identity_id = ?')
          .get(identity.id) as { runtime_pid: number };
        expect(process.kill(pid, 0)).toBe(true);
        expect(fs.existsSync(status)).toBe(false);
        await expect(waitForRuntimeExit(fixture, pid, status, 100)).rejects.toThrow(
          'Timed out waiting for runtime fixture reaped by its pane shell.'
        );
        fixture.tmux([
          'send-keys',
          '-t',
          pane,
          '-l',
          'Submit your response with the command above.',
        ]);
        fixture.tmux(['send-keys', '-t', pane, 'Enter']);
        await waitForRuntimeExit(fixture, pid, status);
      } finally {
        db.close();
      }
    },
    { mode: 'input-log' }
  );
});
