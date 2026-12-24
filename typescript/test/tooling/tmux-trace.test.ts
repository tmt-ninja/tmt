import { type ChildProcess, execFileSync, spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { describe, expect, it } from 'vite-plus/test';
import { E2EFixture } from '../e2e/harness.js';
import { installTmuxTrace } from '../e2e/tmux-trace.js';
import { writeExecutable } from '../support/executable-fixture.mjs';

async function waitFor(ready: () => boolean, description: string): Promise<void> {
  const deadline = Date.now() + 10_000;
  while (!ready()) {
    if (Date.now() >= deadline) throw new Error(`Timed out waiting for ${description}.`);
    await new Promise((resolve) => setTimeout(resolve, 10));
  }
}

describe('fixture tmux tracing guards', () => {
  it('refuses a second installation without replacing either wrapper', () => {
    const root = fs.mkdtempSync(path.join(os.tmpdir(), 'tmt-tmux-trace-'));
    try {
      const wrapperDir = path.join(root, 'bin');
      fs.mkdirSync(wrapperDir);
      const wrapper = path.join(wrapperDir, 'tmux');
      const inner = path.join(wrapperDir, 'tmux-inner');
      writeExecutable(wrapper, '#!/bin/sh\nexit 0\n', 0o755);
      const fixture = { root, wrapperDir } as E2EFixture;
      const trace = installTmuxTrace(fixture);
      execFileSync(wrapper, ['display-message', '-p', 'literal value'], {
        timeout: 5_000,
        killSignal: 'SIGKILL',
      });
      expect(trace.commands()).toEqual(['display-message']);
      const wrappers = [fs.readFileSync(wrapper), fs.readFileSync(inner)];
      expect(() => installTmuxTrace(fixture)).toThrow('already installed');
      expect([fs.readFileSync(wrapper), fs.readFileSync(inner)]).toEqual(wrappers);
      expect(trace.commands()).toEqual(['display-message']);
      trace.clear();
      expect(trace.invocations()).toEqual([]);
      // TMT types by an if-shell that first asks whether somebody scrolls.
      const typed = "'send-keys' '-t' '%1' '-l' '--' 'it'\\''s $HOME'";
      for (const condition of ['#{pane_in_mode}', '#{==:a,a}']) {
        execFileSync(wrapper, ['if-shell', '-F', '-t', '%1', condition, 'display-message', typed], {
          timeout: 5_000,
          killSignal: 'SIGKILL',
        });
      }
      expect(trace.commands()).toEqual(['send-keys', 'if-shell']);
    } finally {
      fs.rmSync(root, { recursive: true, force: true });
    }
  });

  it('never leaves the wrapper path missing while a CLI is calling tmux (#8052)', async () => {
    const root = fs.mkdtempSync(path.join(os.tmpdir(), 'tmt-tmux-trace-'));
    let prober: ChildProcess | undefined;
    try {
      const wrapperDir = path.join(root, 'bin');
      fs.mkdirSync(wrapperDir);
      const wrapper = path.join(wrapperDir, 'tmux');
      writeExecutable(wrapper, '#!/bin/sh\nexit 0\n', 0o755);
      const ready = path.join(root, 'ready');
      const stop = path.join(root, 'stop');
      const misses = path.join(root, 'misses');
      // A stand-in for a CLI already running when the scenario installs the trace:
      // it calls the wrapper by path back to back and records every failed call.
      prober = spawn(
        '/bin/sh',
        [
          '-c',
          'while [ ! -e "$2" ]; do "$1" display-message >/dev/null 2>&1 || echo miss >> "$4"; : > "$3"; done',
          'prober',
          wrapper,
          stop,
          ready,
          misses,
        ],
        { stdio: 'ignore' }
      );
      const exited = new Promise((resolve) => prober?.once('exit', resolve));
      await waitFor(() => fs.existsSync(ready), 'the prober calling the wrapper');
      const trace = installTmuxTrace({ root, wrapperDir } as E2EFixture);
      // The prober has called the traced wrapper, so its calls spanned the installation.
      await waitFor(() => trace.commands().length > 0, 'a traced prober call');
      fs.writeFileSync(stop, '');
      await exited;
      prober = undefined;
      expect(fs.existsSync(misses) ? fs.readFileSync(misses, 'utf8') : '').toBe('');
    } finally {
      prober?.kill('SIGKILL');
      fs.rmSync(root, { recursive: true, force: true });
    }
  });

  it('kills a nonresponsive synchronous fixture command so the scenario timer can fire', () => {
    const root = fs.mkdtempSync(path.join(os.tmpdir(), 'tmt-tmux-trace-'));
    try {
      const pidFile = path.join(root, 'pid');
      writeExecutable(
        path.join(root, 'tmux'),
        `#!${process.execPath}\nrequire('node:fs').writeFileSync(${JSON.stringify(pidFile)}, String(process.pid));\nsetTimeout(() => process.exit(42), 15000);\n`,
        0o755
      );
      // Exercise the fixture method without discovering or starting host tmux.
      const fixture = Object.assign(Object.create(E2EFixture.prototype), {
        wrapperDir: root,
        env: {},
      }) as E2EFixture;
      let failure: unknown;
      try {
        fixture.tmux(['display-message']);
      } catch (error) {
        failure = error;
      }
      expect(failure).toMatchObject({ code: 'ETIMEDOUT', signal: 'SIGKILL' });
      const pid = Number(fs.readFileSync(pidFile, 'utf8'));
      expect(pid).toBeGreaterThan(0);
      expect(() => process.kill(pid, 0)).toThrow(expect.objectContaining({ code: 'ESRCH' }));
    } finally {
      fs.rmSync(root, { recursive: true, force: true });
    }
  }, 20_000);
});
