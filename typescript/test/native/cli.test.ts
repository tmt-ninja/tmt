import { existsSync, mkdirSync, readFileSync, statSync } from 'node:fs';
import { writeExecutable } from '../support/executable-fixture.mjs';
import path from 'node:path';
import { execFileSync } from 'node:child_process';
import { describe, expect, it } from 'vite-plus/test';
import { expectError, fileSnapshot, runCli, withSandbox } from '../support/cli-process.js';
import { cliVersion as readCliVersion } from '../support/workspace-version.js';

// The shipped CLI's version source is go/VERSION.
const cliVersion = readCliVersion();

// The shared selector validates the repository native build before allocating
// each sandbox. Explicit descriptors remain available for moved executables.

describe('native grammar process contract', () => {
  it('generates valid shells without offering rejected or unrelated options', async () => {
    await withSandbox(async (sandbox) => {
      for (const shell of ['bash', 'zsh']) {
        const completion = await runCli(sandbox, ['__completion-script', shell]);
        expect(completion.status).toBe(0);
        expect(completion.stderr).toBe('');
        expect(completion.stdout).toContain('--save');
        expect(completion.stdout).toContain('marked');
        expect(completion.stdout).not.toContain('--wait');
        expect(completion.stdout).not.toContain('--team');
        expect(completion.stdout).not.toContain('--config');
        expect(completion.stdout).not.toContain('--verbose');
        expect(completion.stdout).not.toContain('--debug');
        execFileSync(shell, ['-n', '-c', completion.stdout], {
          env: sandbox.env,
          cwd: sandbox.cwd,
          timeout: 5000,
          maxBuffer: 1024 * 1024,
        });
        if (shell === 'bash') {
          const executable = [sandbox.cli.executable, ...sandbox.cli.args]
            .map((value) => `'${value.replaceAll("'", "'\\''")}'`)
            .join(' ');
          const probe = `${completion.stdout}\ntmt() { ${executable} "$@"; }\nCOMP_WORDS=(tmt x ackall --)\nCOMP_CWORD=3\n_tmt tmt -- ackall\nprintf '%s\\n' "\${COMPREPLY[@]}"`;
          const candidates = execFileSync(shell, ['-c', probe], {
            env: sandbox.env,
            cwd: sandbox.cwd,
            timeout: 5000,
            maxBuffer: 1024 * 1024,
            encoding: 'utf8',
          })
            .trim()
            .split('\n');
          expect(candidates).toContain('--identity');
          expect(candidates).toContain('--json');
          expect(candidates).not.toContain('--after');
          expect(candidates).not.toContain('--limit');
          expect(candidates).not.toContain('--force');
        }
      }
    });
  });
  it('prints version and grammar-backed help without bootstrapping storage', async () => {
    expect(cliVersion).toBe('5.0.0-dev');
    await withSandbox(async (sandbox) => {
      const before = fileSnapshot(sandbox.root);
      const version = await runCli(sandbox, ['--version']);
      expect(version.status).toBe(0);
      expect(version.stdout).toBe(`${cliVersion}\n`);
      expect(version.stderr).toBe('');
      const help = await runCli(sandbox, ['help']);
      expect(help.status).toBe(0);
      expect(help.stderr).toBe('');
      expect(help.stdout).toContain('TMT native alpha');
      expect(help.stdout).toContain('# Update a managed installation\n  tmt upgrade');
      for (const command of [
        'talk',
        'reply',
        'result',
        'check',
        'role',
        'preamble',
        'notes',
        'x',
        'install',
        'room',
        'identity',
      ]) {
        expect(help.stdout).toMatch(new RegExp(`^  ${command}\\s`, 'm'));
      }
      expect(help.stdout).toContain('Manage identity records, metadata and self-reported status');
      expect(help.stdout).toContain('Access saved identity notes');
      expect(help.stdout).toContain('temporary unless saved');
      expect(help.stdout).toContain('rm');
      expect(help.stdout).toContain('remove role/preamble');
      expect(help.stdout).toContain('keep pane/exchanges');
      expect(help.stdout).not.toContain('--wait');
      expect(help.stdout).not.toContain('--verbose');
      expect(help.stdout).not.toContain('--debug');
      expect(fileSnapshot(sandbox.root)).toEqual(before);
    });
  });

  it('rejects unmanaged upgrades before effects and supports structured alias failures', async () => {
    await withSandbox(async (sandbox) => {
      const before = fileSnapshot(sandbox.root);
      const result = await runCli(sandbox, ['upgrade']);
      expect(result.status).toBe(1);
      expect(result.stdout).toBe('');
      expect(result.stderr).toContain('not a managed native installation');
      const alias = await runCli(sandbox, ['update', '--json']);
      expect(alias.status).toBe(1);
      expectError(alias, 'NATIVE_UPGRADE_FAILED');
      expect(alias.stderr).toBe('');
      expect(fileSnapshot(sandbox.root)).toEqual(before);
      expect(existsSync(sandbox.database)).toBe(false);
    });
  });

  it('runs the selected native executable from a path containing spaces and quotes', async () => {
    await withSandbox(async (sandbox) => {
      expect(sandbox.cli.args).toEqual([]);
      const directory = path.join(sandbox.root, "native build's files");
      mkdirSync(directory);
      const executable = path.join(directory, 'tmt preview');
      writeExecutable(
        executable,
        readFileSync(sandbox.cli.executable),
        statSync(sandbox.cli.executable).mode & 0o777
      );
      const result = await runCli({ ...sandbox, cli: { executable, args: [] } }, ['--version']);
      expect(result.status).toBe(0);
      expect(result.stdout).toBe(`${cliVersion}\n`);
      expect(result.stderr).toBe('');
      expect(existsSync(sandbox.database)).toBe(false);
    });
  });
});
