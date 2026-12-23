import { writeExecutable } from '../support/executable-fixture.mjs';
import fs from 'node:fs';
import path from 'node:path';
import { expect, it } from 'vite-plus/test';
import { withE2EFixture } from './harness.js';

it.each(['claude', 'codex'] as const)(
  '%s receives Squad reminders on the next prompt, once, with Stop unchanged',
  async (provider) => {
    await withE2EFixture(
      async (fixture) => {
        const quote = (text: string) => `'${text.replaceAll("'", "'\\''")}'`;
        const executable = path.join(fixture.wrapperDir, 'tmt-ops');
        const cache = path.join(fixture.root, 'cache');
        const opsTrace = path.join(fixture.root, 'reminder-ops-stderr.log');
        const ops = quote(path.join(path.dirname(fixture.executables.cli.executable), 'tmt-ops'));
        fs.chmodSync(fixture.wrapperDir, 0o755);
        writeExecutable(
          executable,
          `#!/bin/sh
export XDG_CACHE_HOME=${quote(cache)}
if [ "$1" = __tmt-hooks ] && [ "$2" = 1 ] && [ "$3" = context ]; then
  export TMT_OPS_REMINDER_DEBUG=1
  exec ${ops} "$@" 2>>${quote(opsTrace)}
fi
exec ${ops} "$@"
`,
          0o755
        );
        expect((await fixture.runJsonCli(['name', 'Fixture Owner', '-s'])).code).toBe(0);
        expect((await fixture.runJsonCli(['identity', 'create', 'Reminder Lead'])).code).toBe(0);
        const initialized = await fixture.runCli([
          'ops',
          'squad',
          'init',
          'product',
          '--me',
          'Fixture Owner',
          '--json',
        ]);
        expect(initialized.code, initialized.stdout + initialized.stderr).toBe(0);
        // The fixture's pane is an agent, so the user names the lead from outside it.
        const lead = await fixture.runCli(
          ['ops', 'squad', 'lead', 'Reminder Lead', '--squad', 'product', '--yes', '--json'],
          { outsideTmux: true }
        );
        expect(lead.code, lead.stdout + lead.stderr).toBe(0);
        expect(JSON.parse(lead.stdout).coreLeads.status).toBe('applied');
        const config = path.join(fixture.globalDir, 'ops.toml');
        // Core owns the user now, so `init --me` no longer creates ops.toml.
        fs.appendFileSync(config, '\n[squad.product.reminders]\nenabled=true\nstale_after="1m"\n');
        const notes = await fixture.runJsonCli<{ path: string }>([
          'notes',
          'path',
          '--identity',
          'Reminder Lead',
        ]);
        expect(notes.code).toBe(0);
        fs.writeFileSync(notes.json!.path, 'Observed lead plan');
        expect((await fixture.runCli(['ops', 'squad', 'ls', '--json'])).code).toBe(0);
        const directory = path.join(cache, 'tmt-ops', 'staleness');
        const file = path.join(
          directory,
          fs.readdirSync(directory).find((name) => name.endsWith('.json'))!
        );
        // Independently age the fixture's observation; never wait a real minute.
        const observed = JSON.parse(fs.readFileSync(file, 'utf8'));
        observed.notes.sinceMs = Date.now() - 125_000;
        observed.observedAtMs = observed.notes.sinceMs;
        fs.writeFileSync(file, JSON.stringify(observed));
        const session = '11111111-1111-4111-8111-111111111111';
        const hook = (event: string) => ({
          args: ['__hook', provider],
          input: {
            hook_event_name: event,
            session_id: session,
            source: 'startup',
            reason: 'other',
            turn_id: 'reminder-turn',
          },
        });
        const scenario = path.join(fixture.root, 'reminder-scenario.json');
        const report = path.join(fixture.root, 'reminder-report.json');
        const trace = path.join(fixture.root, 'reminder-trace.jsonl');
        fs.writeFileSync(
          scenario,
          JSON.stringify(
            [
              { args: ['name', 'Reminder Lead', '-s', '--json'] },
              hook('SessionStart'), // No extension consent yet.
              hook('Stop'),
              { args: ['extension', 'hooks', 'enable', 'ops', '--json'] },
              hook('UserPromptSubmit'),
              hook('UserPromptSubmit'), // The generation was already claimed.
              hook('Stop'),
            ].map((step) => ({ ...step, measure: true }))
          )
        );
        const command = [
          'env',
          `TMT_HOME=${fixture.globalDir}`,
          `TMT_TEST_HOOK_TRACE=${trace}`,
          `PATH=${fixture.wrapperDir}:${process.env.PATH ?? ''}`,
          provider === 'claude' ? '/opt/tmt-tests/claude' : '/opt/tmt-tests/hook-runtime/codex',
          fixture.executables.cli.executable,
          scenario,
          report,
        ]
          .map(quote)
          .join(' ');
        const pane = fixture.createShellPane('squad-reminder').pane;
        fixture.tmux(['send-keys', '-t', pane, '-l', command]);
        fixture.tmux(['send-keys', '-t', pane, 'Enter']);
        try {
          await fixture.waitFor(() => fs.existsSync(report), 15_000, 'mock-agent reminder report');
          const results = JSON.parse(fs.readFileSync(report, 'utf8')) as Array<{
            code: number;
            stdout: string;
            stderr: string;
            elapsedMs: number;
          }>;
          expect(results).toHaveLength(7);
          expect(results.every((result) => result.code === 0 && result.stderr === '')).toBe(true);
          expect(JSON.parse(results[4].stdout)).toEqual({
            hookSpecificOutput: {
              hookEventName: 'UserPromptSubmit',
              additionalContext:
                'Extension ops (informational): "Squad product: stale lead notes. Review notes/task/state."\n',
            },
          });
          for (const index of [2, 5, 6]) expect(results[index].stdout).toBe('');
          expect(JSON.parse(fs.readFileSync(file, 'utf8')).notes.claimed).toBe(true);
          expect(fs.readFileSync(notes.json!.path, 'utf8')).toBe('Observed lead plan');
          const diagnostics = fs.readFileSync(opsTrace, 'utf8');
          expect(diagnostics).toMatch(/gate=summary-ready cache_age_ms=\d+ claim=committed/);
        } catch (error) {
          // The sandbox is removed during teardown, so retain synthetic hook evidence
          // in the failure output without accepting a missing reminder as success.
          const read = (file: string) => {
            try {
              return fs.readFileSync(file, 'utf8');
            } catch (readError) {
              return `unavailable: ${String(readError)}`;
            }
          };
          throw new Error(
            `Reminder evidence (${provider}): ${JSON.stringify({
              report: read(report),
              trace: read(trace),
              opsStderr: read(opsTrace),
              cache: read(file),
            })}`,
            { cause: error }
          );
        }
      },
      { mode: 'input-log' }
    );
  }
);
