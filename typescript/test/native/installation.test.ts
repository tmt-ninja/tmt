import {
  existsSync,
  lstatSync,
  mkdirSync,
  readFileSync,
  readlinkSync,
  realpathSync,
  symlinkSync,
  unlinkSync,
  writeFileSync,
} from 'node:fs';
import { writeExecutable } from '../support/executable-fixture.mjs';
import path from 'node:path';
import { createHash } from 'node:crypto';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vite-plus/test';
import { calibrateTmuxTripwire } from './tmux-tripwire.js';
import {
  expectError,
  parseWholeStdout,
  runCli,
  type Sandbox,
  withSandbox,
} from '../support/cli-process.js';

type InstallItem = {
  readonly skill: string;
  readonly agent?: string;
  readonly target: string;
  readonly changed: boolean;
  readonly backup?: string;
};

type InstallDocument = {
  readonly installed: InstallItem[];
};

const PROVIDERS = [
  'claude',
  'codex',
  'gemini',
  'agy',
  'pi',
  'opencode',
  'muse',
  'cursor-agent',
] as const;

function canonicalSkill(): Buffer {
  return readFileSync(
    path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../../skills/tmt/SKILL.md')
  );
}

function inboxSkill(): Buffer {
  return readFileSync(
    path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../../skills/tmt-inbox/SKILL.md')
  );
}

function inboxTarget(target: string): string {
  return path.join(path.dirname(target), 'tmt-inbox');
}

function expectedInstalled(target: string, changed: boolean, agent?: string): InstallItem[] {
  return [
    { ...(agent ? { agent } : {}), skill: 'tmt', target, changed },
    {
      ...(agent ? { agent } : {}),
      skill: 'tmt-inbox',
      target: inboxTarget(target),
      changed,
    },
  ];
}

function physicalFilePath(filePath: string): string {
  return path.join(realpathSync(path.dirname(filePath)), path.basename(filePath));
}

function targetFor(sandbox: Sandbox, provider: (typeof PROVIDERS)[number]): string {
  switch (provider) {
    case 'claude':
      return path.join(sandbox.home, '.claude', 'skills', 'tmt');
    case 'agy':
      return path.join(sandbox.home, '.gemini', 'config', 'skills', 'tmt');
    case 'pi':
      return path.join(sandbox.home, '.pi', 'agent', 'skills', 'tmt');
    case 'codex':
    case 'gemini':
    case 'opencode':
    case 'muse':
    case 'cursor-agent':
      return path.join(sandbox.home, '.agents', 'skills', 'tmt');
  }
}

function assertSkillLink(target: string, expected: Buffer): string {
  expect(lstatSync(target).isSymbolicLink()).toBe(true);
  const source = realpathSync(target);
  expect(readFileSync(path.join(source, 'SKILL.md'))).toEqual(expected);
  expect(readFileSync(path.join(target, 'SKILL.md'))).toEqual(expected);
  return source;
}

async function isolateExternalCommands(sandbox: Sandbox): Promise<{
  readonly logPath: string;
  readonly baseline: string;
}> {
  const logPath = await calibrateTmuxTripwire(sandbox);
  // The native executable is selected by absolute path. Keep child PATH limited
  // to the task-owned tripwire so provider/Node/Rust discovery cannot leak in.
  sandbox.env.PATH = path.join(sandbox.root, 'task-owned-tripwire');
  return { logPath, baseline: readFileSync(logPath, 'utf8') };
}

function assertNoExternalEffects(sandbox: Sandbox, logPath: string, baseline: string): void {
  expect(readFileSync(logPath, 'utf8')).toBe(baseline);
  expect(existsSync(sandbox.database)).toBe(false);
}

function installDocument(result: Awaited<ReturnType<typeof runCli>>): InstallDocument {
  expect(result.status).toBe(0);
  return parseWholeStdout(result) as unknown as InstallDocument;
}

// A complete former two-skill generation in the installer's framed digest
// order. The arbitrary bytes model a prior release, not current authored text.
function formerManagedSkill(sandbox: Sandbox, root: string): { target: string; source: string } {
  const parts = [Buffer.from('# Former Core guidance\n'), Buffer.from('# Former inbox guidance\n')];
  const digest = createHash('sha256');
  for (const bytes of parts) {
    const length = Buffer.alloc(8);
    length.writeBigUInt64BE(BigInt(bytes.length));
    digest.update(length).update(bytes);
  }
  const generation = path.join(sandbox.globalDir, 'skill-assets', digest.digest('hex'));
  mkdirSync(root, { recursive: true });
  for (const [index, name] of ['tmux-team', 'tmt-inbox'].entries()) {
    const source = path.join(generation, name);
    mkdirSync(source, { recursive: true });
    writeFileSync(path.join(source, 'SKILL.md'), parts[index]);
    symlinkSync(source, path.join(root, name));
  }
  writeFileSync(
    path.join(sandbox.globalDir, 'skill-installations.json'),
    JSON.stringify({
      version: 1,
      targets: [path.join(root, 'tmt-inbox'), path.join(root, 'tmux-team')],
    })
  );
  return { target: path.join(root, 'tmux-team'), source: path.join(generation, 'tmux-team') };
}

describe('native installation process contract', () => {
  it.each(['install', 'upgrade refresh'] as const)(
    '%s replaces only the digest-tracked former skill and preserves a modified copy',
    async (operation) => {
      for (const modified of [false, true]) {
        await withSandbox(async (sandbox) => {
          const root = path.join(realpathSync(sandbox.home), 'recorded custom skills');
          const old = formerManagedSkill(sandbox, root);
          const oldLink = readlinkSync(old.target);
          if (modified)
            writeFileSync(path.join(old.source, 'SKILL.md'), '# User edited guidance\n');
          const oldBytes = readFileSync(path.join(old.source, 'SKILL.md'));
          const { logPath, baseline } = await isolateExternalCommands(sandbox);
          // This is the exact child operation invoked by upgrade after activation;
          // it exercises the candidate executable without a release/network probe.
          const args =
            operation === 'install'
              ? ['install', '--dir', root, '--force', '--json']
              : ['__native-refresh-skills', '--json'];
          const result = await runCli(sandbox, args);
          expect(result.status, result.stdout + result.stderr).toBe(modified ? 1 : 0);
          if (modified) {
            expect(readlinkSync(old.target)).toBe(oldLink);
            expect(readFileSync(path.join(old.source, 'SKILL.md'))).toEqual(oldBytes);
            expect(existsSync(path.join(root, 'tmt'))).toBe(false);
            if (operation === 'upgrade refresh') {
              expect(parseWholeStdout(result).conflicts).toContain(old.target);
            }
          } else {
            expect(existsSync(old.target)).toBe(false);
            assertSkillLink(path.join(root, 'tmt'), canonicalSkill());
            assertSkillLink(path.join(root, 'tmt-inbox'), inboxSkill());
            const registry = JSON.parse(
              readFileSync(path.join(sandbox.globalDir, 'skill-installations.json'), 'utf8')
            );
            expect(registry.targets).toEqual([
              path.join(root, 'tmt'),
              path.join(root, 'tmt-inbox'),
            ]);
            expect(readFileSync(path.join(old.source, 'SKILL.md'))).toEqual(oldBytes);
          }
          assertNoExternalEffects(sandbox, logPath, baseline);
        });
      }
    }
  );

  it('runs a moved native binary from a path with spaces and prints exact canonical guidance', async () => {
    await withSandbox(async (sandbox) => {
      const movedDirectory = path.join(sandbox.root, "native build's files");
      mkdirSync(movedDirectory);
      const movedExecutable = path.join(movedDirectory, 'tmt preview');
      writeExecutable(movedExecutable, readFileSync(sandbox.cli.executable), 0o755);
      const moved = { ...sandbox, cli: { executable: movedExecutable, args: [] } };
      const { logPath, baseline } = await isolateExternalCommands(sandbox);

      const result = await runCli(moved, ['learn', '--skill']);
      expect(result.status).toBe(0);
      expect(result.stderr).toBe('');
      expect(result.stdout).toBe(canonicalSkill().toString('utf8'));
      for (const retired of ['tmt-office', 'tmt-prop-create', 'tmt-avatar-create']) {
        const guidance = await runCli(moved, ['learn', '--skill', retired]);
        expect(guidance.status).toBe(1);
        expect(guidance.stdout).toBe('');
      }
      expect(existsSync(sandbox.localConfig)).toBe(false);
      expect(existsSync(sandbox.globalDir)).toBe(false);

      const customRoot = path.join(sandbox.cwd, 'moved custom skills');
      mkdirSync(customRoot);
      const target = path.join(realpathSync(customRoot), 'tmt');
      const installed = installDocument(
        await runCli(moved, ['install', '--dir', 'moved custom skills', '--json'])
      );
      expect(installed).toEqual({ installed: expectedInstalled(target, true) });
      const source = assertSkillLink(target, canonicalSkill());
      assertSkillLink(inboxTarget(target), inboxSkill());
      const assetsRoot = path.join(realpathSync(sandbox.globalDir), 'skill-assets');
      expect(source.startsWith(`${assetsRoot}${path.sep}`)).toBe(true);
      expect(
        JSON.parse(readFileSync(path.join(sandbox.globalDir, 'skill-installations.json'), 'utf8'))
      ).toEqual({
        version: 1,
        targets: [target, inboxTarget(target)],
      });
      assertNoExternalEffects(sandbox, logPath, baseline);
    });
  });

  it('initializes the exact local file without storage, tmux, or global configuration', async () => {
    await withSandbox(async (sandbox) => {
      const { logPath, baseline } = await isolateExternalCommands(sandbox);
      const result = await runCli(sandbox, ['init', '--json']);
      expect(result.status).toBe(0);
      expect(parseWholeStdout(result)).toEqual({ created: physicalFilePath(sandbox.localConfig) });
      expect(readFileSync(sandbox.localConfig, 'utf8')).toBe('{}\n');
      expect(existsSync(sandbox.globalDir)).toBe(false);
      assertNoExternalEffects(sandbox, logPath, baseline);
    });
  });

  it('refuses an existing malformed file, an ancestor file, and a broken link', async () => {
    await withSandbox(async (sandbox) => {
      const { logPath, baseline } = await isolateExternalCommands(sandbox);
      const malformed = '{ user-owned malformed settings';
      writeFileSync(sandbox.localConfig, malformed);
      const existing = await runCli(sandbox, ['init', '--json']);
      expect(existing.status).toBe(1);
      expectError(existing, 'ERROR');
      expect(readFileSync(sandbox.localConfig, 'utf8')).toBe(malformed);

      const ancestor = sandbox.localConfig;
      const nested = path.join(sandbox.cwd, 'child', 'nested');
      mkdirSync(nested, { recursive: true });
      writeFileSync(ancestor, '{}\n');
      const nestedSandbox = {
        ...sandbox,
        cwd: nested,
        localConfig: ancestor,
      };
      const ancestorResult = await runCli(nestedSandbox, ['init', '--json']);
      expect(ancestorResult.status).toBe(1);
      expectError(ancestorResult, 'ERROR');
      expect(readFileSync(ancestor, 'utf8')).toBe('{}\n');
      expect(existsSync(path.join(nested, 'tmt.json'))).toBe(false);

      // Re-select the ordinary local path and replace it with a dangling link.
      // create_new must reject the link itself, without following or deleting it.
      const missing = path.join(sandbox.root, 'missing-settings.json');
      unlinkSync(sandbox.localConfig);
      symlinkSync(missing, sandbox.localConfig);
      const linkResult = await runCli(sandbox, ['init', '--json']);
      expect(linkResult.status).toBe(1);
      expectError(linkResult, 'ERROR');
      expect(readlinkSync(sandbox.localConfig)).toBe(missing);
      expect(existsSync(missing)).toBe(false);
      assertNoExternalEffects(sandbox, logPath, baseline);
    });
  });

  it('has exactly one successful concurrent init and leaves the winning bytes intact', async () => {
    await withSandbox(async (sandbox) => {
      const { logPath, baseline } = await isolateExternalCommands(sandbox);
      const results = await Promise.all(
        Array.from({ length: 8 }, () => runCli(sandbox, ['init', '--json']))
      );
      expect(results.filter((result) => result.status === 0)).toHaveLength(1);
      expect(results.filter((result) => result.status === 1)).toHaveLength(7);
      for (const result of results) {
        if (result.status === 1) expectError(result, 'ERROR');
        else
          expect(parseWholeStdout(result)).toEqual({
            created: physicalFilePath(sandbox.localConfig),
          });
      }
      expect(readFileSync(sandbox.localConfig, 'utf8')).toBe('{}\n');
      assertNoExternalEffects(sandbox, logPath, baseline);
    });
  });

  it.each(PROVIDERS)(
    'installs explicit %s at its canonical target and repeats as a no-op',
    async (provider) => {
      await withSandbox(async (sandbox) => {
        const expected = canonicalSkill();
        const { logPath, baseline } = await isolateExternalCommands(sandbox);
        mkdirSync(sandbox.globalDir, { recursive: true });
        writeFileSync(sandbox.globalConfig, '{ malformed global config');
        writeFileSync(sandbox.localConfig, '{ malformed local config');
        const target = targetFor(sandbox, provider);

        const first = installDocument(await runCli(sandbox, ['install', provider, '--json']));
        expect(first).toEqual({ installed: expectedInstalled(target, true, provider) });
        const source = assertSkillLink(target, expected);
        const inboxSource = assertSkillLink(inboxTarget(target), inboxSkill());
        const second = installDocument(await runCli(sandbox, ['install', provider, '--json']));
        expect(second).toEqual({ installed: expectedInstalled(target, false, provider) });
        expect(assertSkillLink(target, expected)).toBe(source);
        expect(assertSkillLink(inboxTarget(target), inboxSkill())).toBe(inboxSource);
        assertNoExternalEffects(sandbox, logPath, baseline);
      });
    }
  );

  it('installs all providers in stable order with shared targets and repeat no-op', async () => {
    await withSandbox(async (sandbox) => {
      const expected = canonicalSkill();
      const { logPath, baseline } = await isolateExternalCommands(sandbox);
      mkdirSync(sandbox.globalDir, { recursive: true });
      writeFileSync(sandbox.globalConfig, '{ malformed global config');
      writeFileSync(sandbox.localConfig, '{ malformed local config');
      const targets = Object.fromEntries(
        PROVIDERS.map((provider) => [provider, targetFor(sandbox, provider)])
      );
      const first = installDocument(await runCli(sandbox, ['install', 'all', '--json']));
      expect(first).toEqual({
        installed: PROVIDERS.flatMap((agent, index) =>
          expectedInstalled(
            targets[agent],
            [true, true, false, true, true, false, false, false][index],
            agent
          )
        ),
      });
      for (const target of new Set(Object.values(targets))) {
        assertSkillLink(target, expected);
        assertSkillLink(inboxTarget(target), inboxSkill());
      }
      const second = installDocument(await runCli(sandbox, ['install', 'all', '--json']));
      expect(second.installed.map((item) => item.changed)).toEqual(
        PROVIDERS.flatMap(() => [false, false])
      );
      assertNoExternalEffects(sandbox, logPath, baseline);
    });
  });

  it('uses the neutral target when no provider is detected', async () => {
    await withSandbox(async (sandbox) => {
      const expected = canonicalSkill();
      const { logPath, baseline } = await isolateExternalCommands(sandbox);
      writeFileSync(sandbox.localConfig, '{ malformed local config');
      const target = path.join(sandbox.home, '.agents', 'skills', 'tmt');
      const first = installDocument(await runCli(sandbox, ['install', '--json']));
      expect(first).toEqual({ installed: expectedInstalled(target, true) });
      assertSkillLink(target, expected);
      assertSkillLink(inboxTarget(target), inboxSkill());
      const second = installDocument(await runCli(sandbox, ['install', '--json']));
      expect(second).toEqual({ installed: expectedInstalled(target, false) });
      assertNoExternalEffects(sandbox, logPath, baseline);
    });
  });

  describe('Claude Code picker plugin hint', () => {
    const hint =
      'Claude Code is installed without the tmt-picker plugin. Add it: claude plugin marketplace add tmt-ninja/tmt && claude plugin install tmt-picker@tmt';

    // A stand-in `claude` first on PATH: it records its arguments and prints
    // the given plugin list, or fails when `exitCode` is set. PATH holds no
    // system tools here, so the script uses shell builtins only.
    function fakeClaude(sandbox: Sandbox, output: string, exitCode = 0): string {
      const bin = path.join(sandbox.root, 'fake-claude');
      mkdirSync(bin, { recursive: true });
      const calls = path.join(bin, 'calls.log');
      writeExecutable(
        path.join(bin, 'claude'),
        `#!/bin/sh\necho "$@" >> '${calls}'\nprintf '%s\\n' '${output}'\nexit ${exitCode}\n`
      );
      sandbox.env.PATH = `${bin}${path.delimiter}${sandbox.env.PATH}`;
      return calls;
    }
    const asked = (calls: string) => (existsSync(calls) ? readFileSync(calls, 'utf8') : '');

    it('prints one install line, in JSON and for people, when Claude Code lacks the picker', async () => {
      await withSandbox(async (sandbox) => {
        await isolateExternalCommands(sandbox);
        const calls = fakeClaude(sandbox, '[{"id":"other@market","scope":"user","enabled":true}]');
        const json = installDocument(await runCli(sandbox, ['install', '--json']));
        expect((json as unknown as { pickerHint?: string }).pickerHint).toBe(hint);
        const human = await runCli(sandbox, ['install']);
        expect(human.status).toBe(0);
        expect(human.stdout.split(hint).length - 1).toBe(1);
        // The report for people also reads the version, for the evaluator line.
        expect(asked(calls)).toBe('plugin list --json\nplugin list --json\n--version\n');
      });
    });

    it('stays silent when the picker is installed or the answer cannot be read', async () => {
      for (const [output, exitCode] of [
        ['[{"id":"tmt-picker@tmt","scope":"user","enabled":true}]', 0],
        ['not json', 0],
        ['[]', 1],
      ] as const) {
        await withSandbox(async (sandbox) => {
          await isolateExternalCommands(sandbox);
          const calls = fakeClaude(sandbox, output, exitCode);
          const json = installDocument(await runCli(sandbox, ['install', '--json']));
          expect(json).not.toHaveProperty('pickerHint');
          const human = await runCli(sandbox, ['install']);
          expect(human.status).toBe(0);
          expect(human.stdout).not.toContain('tmt-picker');
          expect(asked(calls)).toBe('plugin list --json\nplugin list --json\n--version\n');
        });
      }
    });

    it('does not ask Claude Code for another provider or a custom directory', async () => {
      await withSandbox(async (sandbox) => {
        await isolateExternalCommands(sandbox);
        const calls = fakeClaude(sandbox, '[]');
        const codex = installDocument(await runCli(sandbox, ['install', 'codex', '--json']));
        expect(codex).not.toHaveProperty('pickerHint');
        const custom = path.join(sandbox.root, 'custom-skills');
        const dir = installDocument(await runCli(sandbox, ['install', '--dir', custom, '--json']));
        expect(dir).not.toHaveProperty('pickerHint');
        expect(asked(calls)).toBe('');
      });
    });
  });

  it('isolates custom installation roots and preserves unrelated siblings', async () => {
    await withSandbox(async (sandbox) => {
      const expected = canonicalSkill();
      const { logPath, baseline } = await isolateExternalCommands(sandbox);
      const customRoot = path.join(sandbox.cwd, 'custom skills');
      mkdirSync(customRoot);
      writeFileSync(path.join(customRoot, 'unrelated.txt'), 'keep this sibling');
      writeFileSync(sandbox.localConfig, '{ malformed local config');
      const target = path.join(realpathSync(customRoot), 'tmt');
      const first = installDocument(
        await runCli(sandbox, ['install', '--dir', 'custom skills', '--json'])
      );
      expect(first).toEqual({ installed: expectedInstalled(target, true) });
      assertSkillLink(target, expected);
      assertSkillLink(inboxTarget(target), inboxSkill());
      const second = installDocument(
        await runCli(sandbox, ['install', '--dir', 'custom skills', '--json'])
      );
      expect(second).toEqual({ installed: expectedInstalled(target, false) });
      expect(readFileSync(path.join(customRoot, 'unrelated.txt'), 'utf8')).toBe(
        'keep this sibling'
      );
      assertNoExternalEffects(sandbox, logPath, baseline);
    });
  });

  it('replaces an existing published name without a flag or backup', async () => {
    await withSandbox(async (sandbox) => {
      const { logPath, baseline } = await isolateExternalCommands(sandbox);
      const target = targetFor(sandbox, 'claude');
      mkdirSync(target, { recursive: true });
      writeFileSync(path.join(target, 'old-copy.md'), 'old copy');
      const report = installDocument(await runCli(sandbox, ['install', 'claude', '--json']));
      expect(report.installed[0]).toMatchObject({
        agent: 'claude',
        target,
        changed: true,
      });
      expect(existsSync(path.join(sandbox.home, '.claude', '.tmt-skill-backups'))).toBe(false);
      assertSkillLink(target, canonicalSkill());
      assertNoExternalEffects(sandbox, logPath, baseline);
    });
  });

  it('rejects unknown providers and --dir conflicts before filesystem effects', async () => {
    await withSandbox(async (sandbox) => {
      const { logPath, baseline } = await isolateExternalCommands(sandbox);
      const custom = path.join(sandbox.cwd, 'custom skills');
      for (const args of [
        ['install', 'unknown-provider', '--json'],
        ['install', 'claude', '--dir', 'custom skills', '--json'],
        ['install', 'all', '--dir', 'custom skills', '--json'],
        ['install', '--dir', '', '--json'],
      ]) {
        const result = await runCli(sandbox, args);
        expect(result.status, args.join(' ')).toBe(1);
        expectError(result, 'USAGE_ERROR');
      }
      expect(existsSync(custom)).toBe(false);
      expect(existsSync(sandbox.globalDir)).toBe(false);
      expect(existsSync(sandbox.database)).toBe(false);
      assertNoExternalEffects(sandbox, logPath, baseline);
    });
  });
});
