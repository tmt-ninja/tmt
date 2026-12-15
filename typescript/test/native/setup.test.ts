import { writeExecutable } from '../support/executable-fixture.mjs';
import fs from 'node:fs';
import path from 'node:path';
import { describe, expect, it, vi } from 'vite-plus/test';
import { fileSnapshot, runCli, withSandbox } from '../support/cli-process.js';
import { expectSameTree, tree } from '../support/native-uninstall.js';
import { installSetupExtensions } from '../support/native-installation.js';
import { resolveCliExecutables } from '../support/cli-executable.mjs';

// A private PTY owns only this child; the normal sandbox owns ancestry and cleanup.
const splitConsentTerminal = String.raw`
import errno, json, os, pty, select, subprocess, sys, time
executable, case = sys.argv[1:3]
master, slave = pty.openpty()
stdout = subprocess.PIPE if case == 'stdout-redirected' else slave
stderr = slave if case == 'stdout-redirected' else subprocess.PIPE
child = subprocess.Popen([executable, 'setup', 'claude'], stdin=slave, stdout=stdout, stderr=stderr, env=os.environ)
os.close(slave)
pipe = child.stdout if case == 'stdout-redirected' else child.stderr
buffers = {master: bytearray(), pipe.fileno(): bytearray()}
active = list(buffers)
sent = False
deadline = time.monotonic() + 10
try:
    while active:
        if time.monotonic() >= deadline: raise RuntimeError('split terminal exceeded its bound')
        ready, _, _ = select.select(active, [], [], max(0, deadline - time.monotonic()))
        for fd in ready:
            try: chunk = os.read(fd, 65536)
            except OSError as error:
                if error.errno == errno.EIO: chunk = b''
                else: raise
            if not chunk:
                active.remove(fd)
                continue
            buffers[fd].extend(chunk)
            if len(buffers[fd]) > 1048576: raise RuntimeError('terminal output exceeded bound')
            if fd == master and not sent and b'Apply this plan?' in buffers[fd]:
                os.write(master, b'yes\n')
                sent = True
    child.wait(timeout=2)
    tty = buffers[master].decode('utf-8', 'replace')
    piped = buffers[pipe.fileno()].decode('utf-8', 'replace')
    print(json.dumps({'status': child.returncode,
      'stdout': piped if case == 'stdout-redirected' else tty,
      'stderr': tty if case == 'stdout-redirected' else piped}))
finally:
    if child.poll() is None: child.kill()
    child.wait(timeout=2)
    pipe.close()
    os.close(master)
`;

describe('consented provider setup and bounded hook boundary', () => {
  it.each(['stdout-redirected', 'stderr-redirected'] as const)(
    'uses stderr TTY consent when %s and only applies an accepted change',
    async (caseName) => {
      const { cli } = resolveCliExecutables();
      await withSandbox(
        async (sandbox) => {
          const bin = path.join(sandbox.root, 'stable bin');
          fs.mkdirSync(bin);
          fs.symlinkSync(cli.executable, path.join(bin, 'tmt'));
          sandbox.env.PATH = `${bin}${path.delimiter}${sandbox.env.PATH ?? ''}`;
          const provider = path.join(sandbox.home, '.claude');
          fs.mkdirSync(provider);
          const settings = path.join(provider, 'settings.json');
          const before = '{"hooks":{},"untouched":true}\n';
          fs.writeFileSync(settings, before);
          const result = await runCli(sandbox, [], { deadlineMs: 15_000 });
          expect(result.status, result.stderr + result.stdout).toBe(0);
          const observed = JSON.parse(result.stdout) as {
            status: number;
            stdout: string;
            stderr: string;
          };
          if (caseName === 'stdout-redirected') {
            expect(observed.status).toBe(0);
            expect(observed.stderr, JSON.stringify(observed)).toContain('Apply this plan? [y/N]');
            expect(observed.stdout).not.toContain('Apply this plan?');
            expect(fs.readFileSync(settings, 'utf8')).not.toBe(before);
            expect(fs.readFileSync(settings, 'utf8')).toContain('__hook claude');
          } else {
            expect(observed.status).toBe(1);
            expect(observed.stderr).toContain('Review setup interactively');
            expect(observed.stderr).not.toContain('Apply this plan?');
            expect(fs.readFileSync(settings, 'utf8')).toBe(before);
          }
        },
        {
          TMT_TEST_CLI: JSON.stringify({
            executable: '/usr/bin/python3',
            args: ['-c', splitConsentTerminal, cli.executable, caseName],
          }),
        }
      );
    },
    20_000
  );

  it.each(['claude', 'codex'])(
    '%s preserves user settings, requires consent, repairs a stale path and removes only owned hooks',
    async (name) => {
      await withSandbox(async (sandbox) => {
        const bin = path.join(sandbox.root, 'stable bin');
        fs.mkdirSync(bin);
        const launcher = path.join(bin, 'tmt');
        fs.symlinkSync(sandbox.cli.executable, launcher);
        sandbox.env.PATH = `${bin}${path.delimiter}${sandbox.env.PATH ?? ''}`;
        const provider = path.join(sandbox.home, `.${name}`);
        fs.mkdirSync(provider);
        const settings = path.join(provider, name === 'claude' ? 'settings.json' : 'hooks.json');
        const userHook = '{ "hooks" : [{ "type": "command", "command": "user-command" }] }';
        const original = `{\n "permissions": {"allow": ["Bash(git *)"]},\n "future": 1.000e+100,\n "hooks": {"SessionStart": [${userHook}]}\n}\n`;
        fs.writeFileSync(settings, original);
        const before = fileSnapshot(sandbox.root);
        // Guided setup has work to do here, so without consent it only refuses.
        const status = await runCli(sandbox, ['setup', '--json']);
        expect(status.status, status.stderr).toBe(1);
        expect(JSON.parse(status.stdout).error.code).toBe('SETUP_CONSENT_REQUIRED');
        expect(fileSnapshot(sandbox.root)).toEqual(before);
        const refused = await runCli(sandbox, ['setup', name, '--json']);
        expect(refused.status).toBe(1);
        expect(JSON.parse(refused.stdout).error.code).toBe('SETUP_CONSENT_REQUIRED');
        expect(fileSnapshot(sandbox.root)).toEqual(before);
        const apply = await runCli(sandbox, ['setup', name, '--yes', '--json']);
        expect(apply.status, apply.stderr).toBe(0);
        const report = JSON.parse(apply.stdout);
        expect(report).toMatchObject({ changed: true, launcher, settingsPath: settings });
        expect(fs.readFileSync(report.backup, 'utf8')).toBe(original);
        const installed = fs.readFileSync(settings, 'utf8');
        expect(installed).toContain(userHook);
        expect(installed).toContain('"future": 1.000e+100');
        expect(installed).toContain(`${launcher}' __hook ${name}`);
        expect(installed).not.toContain(fs.realpathSync(launcher));
        const record = path.join(sandbox.globalDir, 'setup-record.json');
        const recorded = { driver: name, settings, launcher, usage: true };
        expect(JSON.parse(fs.readFileSync(record, 'utf8'))).toEqual({
          version: 1,
          hooks: [recorded],
        });
        const recordBytes = fs.readFileSync(record);
        const again = await runCli(sandbox, ['setup', name, '--yes', '--json']);
        expect(again.status, again.stderr).toBe(0);
        expect(JSON.parse(again.stdout)).toMatchObject({ changed: false, backup: null });
        expect(fs.readFileSync(settings, 'utf8')).toBe(installed);
        expect(fs.readFileSync(record)).toEqual(recordBytes);
        // Exact hooks written before the record existed are adopted.
        fs.rmSync(record);
        expect((await runCli(sandbox, ['setup', name, '--yes', '--json'])).status).toBe(0);
        expect(fs.readFileSync(settings, 'utf8')).toBe(installed);
        expect(fs.readFileSync(record)).toEqual(recordBytes);
        fs.writeFileSync(settings, installed.replaceAll(launcher, '/old/release/tmt'));
        expect((await runCli(sandbox, ['setup', name, '--yes', '--json'])).status).toBe(0);
        expect(fs.readFileSync(settings, 'utf8')).toBe(installed);
        const remove = await runCli(sandbox, ['setup', name, '--remove', '--yes', '--json']);
        expect(remove.status, remove.stderr).toBe(0);
        const removed = fs.readFileSync(settings, 'utf8');
        expect(removed).toContain(userHook);
        expect(removed).not.toContain('__hook');
        expect(JSON.parse(removed).permissions).toEqual(JSON.parse(original).permissions);
        expect(JSON.parse(fs.readFileSync(record, 'utf8'))).toEqual({ version: 1, hooks: [] });
        expect(fs.existsSync(sandbox.database)).toBe(false);
      });
    }
  );

  it.each(['claude', 'codex'])(
    '%s installs usage by default, preserves opt-out and explicitly re-enables it',
    async (name) => {
      await withSandbox(async (sandbox) => {
        const bin = path.join(sandbox.root, 'bin');
        fs.mkdirSync(bin);
        fs.symlinkSync(sandbox.cli.executable, path.join(bin, 'tmt'));
        sandbox.env.PATH = `${bin}${path.delimiter}${sandbox.env.PATH ?? ''}`;
        const provider = path.join(sandbox.home, `.${name}`);
        fs.mkdirSync(provider);
        const settings = path.join(provider, name === 'claude' ? 'settings.json' : 'hooks.json');
        const original = '{\n "permissions": {"allow": []}\n}\n';
        fs.writeFileSync(settings, original);
        const events = () => Object.keys(JSON.parse(fs.readFileSync(settings, 'utf8')).hooks ?? {});
        const setup = async (...flags: string[]) => {
          const result = await runCli(sandbox, ['setup', name, ...flags, '--yes', '--json']);
          expect(result.status, result.stderr).toBe(0);
          return JSON.parse(result.stdout);
        };

        // The same consent names default-on collection before writing anything.
        expect(await setup()).toMatchObject({ changed: true, usage: true });
        const installedBeforePreview = fs.readFileSync(settings, 'utf8');
        const preview = await runCli(sandbox, ['setup', name]);
        // Activity observers remain independent of the Stop collection choice.
        const activity =
          name === 'codex'
            ? ['Interrupt']
            : [
                'Notification',
                'PostToolUse',
                'PostToolUseFailure',
                'PreToolUse',
                'PermissionRequest',
              ];
        expect(preview.stdout).toContain(
          `SessionStart, SessionEnd, UserPromptSubmit${activity
            .map((event) => `, ${event} (activity only)`)
            .join('')} and Stop (context usage, consumption, activity and recent responses) hooks`
        );
        expect(preview.stdout).toContain(
          "keeps this agent's answers on this computer (up to 1,000 per agent, 16 KiB each, for 7 days). Use --no-usage to stop collecting."
        );
        expect(preview.stdout).toContain('Use --no-usage to stop collecting.');
        expect(preview.stdout).not.toContain('no transcript content is stored');
        expect(fs.readFileSync(settings, 'utf8')).toBe(installedBeforePreview);

        expect(await setup()).toMatchObject({ changed: false, usage: true });
        expect(events()).toEqual([
          'SessionStart',
          'SessionEnd',
          'UserPromptSubmit',
          ...activity,
          'Stop',
        ]);
        expect(fs.readFileSync(settings, 'utf8')).toContain(`__hook ${name}`);
        const withUsage = fs.readFileSync(settings, 'utf8');
        // A rerun without a choice keeps it.
        expect(await setup()).toMatchObject({ changed: false, usage: true });
        expect(fs.readFileSync(settings, 'utf8')).toBe(withUsage);

        // Turning usage off keeps the turn-end hook for the agent's answers and says so before
        // anything is written; the choice is the setup record's, not the hook's presence.
        const record = path.join(sandbox.globalDir, 'setup-record.json');
        const opted = await runCli(sandbox, ['setup', name, '--no-usage']);
        expect(opted.stdout).toContain(
          'Stop (turn end: activity and chat answers, no usage data) hook'
        );
        expect(opted.stdout).toContain('No usage data is read or stored.');
        expect(opted.stdout).not.toContain('Remove TMT-owned');
        expect(await setup('--no-usage')).toMatchObject({
          usage: false,
          diagnostic: `${name}: consumption collection is off; enable it with: tmt setup ${name} --usage`,
        });
        expect(events()).toEqual([
          'SessionStart',
          'SessionEnd',
          'UserPromptSubmit',
          ...activity,
          'Stop',
        ]);
        expect(JSON.parse(fs.readFileSync(record, 'utf8')).hooks).toEqual([
          expect.objectContaining({ driver: name, usage: false }),
        ]);
        const disabled = fs.readFileSync(settings, 'utf8');
        expect(await setup()).toMatchObject({ changed: false, usage: false });
        expect(fs.readFileSync(settings, 'utf8')).toBe(disabled);
        const status = await runCli(sandbox, ['setup', name, '--status', '--json']);
        expect(status.status).toBe(0);
        expect(JSON.parse(status.stdout).integrations).toEqual([
          expect.objectContaining({
            provider: name,
            usage: false,
            diagnostic: `${name}: consumption collection is off; enable it with: tmt setup ${name} --usage`,
          }),
        ]);

        await setup('--usage');
        expect(await setup('--remove')).toMatchObject({ usage: false });
        expect(fs.readFileSync(settings, 'utf8')).toBe(original);
        for (const conflict of [
          ['--usage', '--no-usage'],
          ['--remove', '--usage'],
        ]) {
          const refused = await runCli(sandbox, ['setup', name, ...conflict, '--yes', '--json']);
          expect(refused.status).not.toBe(0);
          expect(JSON.parse(refused.stdout).error.code).toBe('USAGE_ERROR');
        }
      });
    }
  );

  it.each(['claude', 'codex'])(
    '%s diagnoses lifecycle-only settings without mutation',
    async (name) => {
      await withSandbox(async (sandbox) => {
        const provider = path.join(sandbox.home, `.${name}`);
        fs.mkdirSync(provider);
        const settings = path.join(provider, name === 'claude' ? 'settings.json' : 'hooks.json');
        const hook = {
          hooks: [{ type: 'command', command: `'/stable/tmt' __hook ${name}`, timeout: 3 }],
        };
        fs.writeFileSync(
          settings,
          JSON.stringify({ hooks: { SessionStart: [hook], SessionEnd: [hook] } })
        );
        const before = fileSnapshot(sandbox.root);
        const result = await runCli(sandbox, ['setup', name, '--status']);
        expect(result.status, result.stderr).toBe(0);
        expect(result.stdout).toContain(
          `${name}: consumption collection is off; enable it with: tmt setup ${name} --usage`
        );
        expect(fileSnapshot(sandbox.root)).toEqual(before);
      });
    }
  );

  it.each(['claude', 'codex'])(
    '%s preserves ambiguous legacy opt-outs until explicit usage consent',
    async (name) => {
      await withSandbox(async (sandbox) => {
        const bin = path.join(sandbox.root, 'bin');
        fs.mkdirSync(bin);
        fs.symlinkSync(sandbox.cli.executable, path.join(bin, 'tmt'));
        sandbox.env.PATH = `${bin}${path.delimiter}${sandbox.env.PATH ?? ''}`;
        const setup = async (...flags: string[]) => {
          const result = await runCli(sandbox, ['setup', name, ...flags, '--yes', '--json']);
          expect(result.status, result.stderr).toBe(0);
          return JSON.parse(result.stdout);
        };
        await setup('--no-usage');
        // A record from before choices were retained has no usage field, and its install has no
        // turn-end hook when usage was off: rebuild that state from today's opt-out.
        const record = path.join(sandbox.globalDir, 'setup-record.json');
        const legacy = JSON.parse(fs.readFileSync(record, 'utf8'));
        delete legacy.hooks[0].usage;
        fs.writeFileSync(record, JSON.stringify(legacy));
        const settings = path.join(
          sandbox.home,
          `.${name}`,
          name === 'claude' ? 'settings.json' : 'hooks.json'
        );
        const installed = JSON.parse(fs.readFileSync(settings, 'utf8'));
        delete installed.hooks.Stop;
        fs.writeFileSync(settings, JSON.stringify(installed));
        expect(await setup()).toMatchObject({ changed: false, usage: false });
        expect(await setup('--usage')).toMatchObject({ changed: true, usage: true });
        expect(await setup()).toMatchObject({ changed: false, usage: true });
      });
    }
  );

  it('applies and removes agy hooks through a symlinked hooks.json while preserving the symlink and gemini-cli hooks', async () => {
    await withSandbox(async (sandbox) => {
      const bin = path.join(sandbox.root, 'bin');
      fs.mkdirSync(bin);
      fs.symlinkSync(sandbox.cli.executable, path.join(bin, 'tmt'));
      sandbox.env.PATH = `${bin}${path.delimiter}${sandbox.env.PATH ?? ''}`;
      const sharedDir = path.join(sandbox.root, 'dotfiles', 'gemini');
      const configDir = path.join(sandbox.home, '.gemini', 'config');
      fs.mkdirSync(sharedDir, { recursive: true });
      fs.mkdirSync(configDir, { recursive: true });
      const target = path.join(sharedDir, 'hooks.json');
      const link = path.join(configDir, 'hooks.json');
      const original = JSON.stringify(
        {
          hooks: {
            BeforeTool: [{ name: 'gemini-only', command: 'echo gemini' }],
            SessionStart: [{ name: 'user-start', command: 'echo start' }],
          },
        },
        null,
        2
      );
      fs.writeFileSync(target, original);
      fs.symlinkSync(target, link);

      const preview = await runCli(sandbox, ['setup', 'agy']);
      expect(preview.status).toBe(1);
      expect(preview.stdout).toContain(`${link} -> ${fs.realpathSync(target)}`);

      const applied = await runCli(sandbox, ['setup', 'agy', '--yes', '--json']);
      expect(applied.status, applied.stderr).toBe(0);
      const report = JSON.parse(applied.stdout);
      expect(report).toMatchObject({
        provider: 'agy',
        settingsPath: link,
        changed: true,
        usage: true,
      });
      expect(fs.lstatSync(link).isSymbolicLink()).toBe(true);
      expect(fs.readlinkSync(link)).toBe(target);
      expect(fs.readFileSync(report.backup, 'utf8')).toBe(original);
      // gemini-cli reads only the top-level "hooks" key, which stays as it was; TMT's entries
      // sit under its own "tmt" key.
      const updated = JSON.parse(fs.readFileSync(target, 'utf8'));
      expect(updated.hooks).toEqual(JSON.parse(original).hooks);
      expect(updated.tmt.SessionStart).toHaveLength(1);

      const status = await runCli(sandbox, ['setup', '--status', '--json']);
      expect(status.status, status.stderr).toBe(0);
      expect(JSON.parse(status.stdout).integrations).toContainEqual(
        expect.objectContaining({ provider: 'agy', settingsPath: link, usage: true })
      );

      const removed = await runCli(sandbox, ['setup', 'agy', '--remove', '--yes', '--json']);
      expect(removed.status, removed.stderr).toBe(0);
      expect(fs.lstatSync(link).isSymbolicLink()).toBe(true);
      expect(JSON.parse(fs.readFileSync(target, 'utf8'))).toEqual(JSON.parse(original));
    });
  });

  it('stops before changing settings when the setup record is invalid', async () => {
    await withSandbox(async (sandbox) => {
      const bin = path.join(sandbox.root, 'bin');
      fs.mkdirSync(bin);
      fs.symlinkSync(sandbox.cli.executable, path.join(bin, 'tmt'));
      sandbox.env.PATH = `${bin}${path.delimiter}${sandbox.env.PATH ?? ''}`;
      fs.mkdirSync(path.join(sandbox.home, '.claude'));
      fs.mkdirSync(sandbox.globalDir, { recursive: true });
      const record = path.join(sandbox.globalDir, 'setup-record.json');
      fs.writeFileSync(record, '{"version":9}');
      const before = fileSnapshot(sandbox.root);
      const result = await runCli(sandbox, ['setup', 'claude', '--yes', '--json']);
      expect(result.status).toBe(1);
      expect(JSON.parse(result.stdout).error.code).toBe('SETUP_ERROR');
      expect(fileSnapshot(sandbox.root)).toEqual(before);
    });
  });

  it('does not rewrite malformed settings', async () => {
    await withSandbox(async (sandbox) => {
      const settings = path.join(sandbox.home, '.claude', 'settings.json');
      fs.mkdirSync(path.dirname(settings));
      fs.writeFileSync(settings, '{invalid');
      const before = fileSnapshot(sandbox.root);
      const result = await runCli(sandbox, ['setup', 'claude', '--yes', '--json']);
      expect(result.status).toBe(1);
      expect(fileSnapshot(sandbox.root)).toEqual(before);
    });
  });

  it('honors CODEX_HOME without changing provider trust or config', async () => {
    await withSandbox(async (sandbox) => {
      const bin = path.join(sandbox.root, 'stable-bin');
      fs.mkdirSync(bin);
      fs.symlinkSync(sandbox.cli.executable, path.join(bin, 'tmt'));
      sandbox.env.PATH = `${bin}${path.delimiter}${sandbox.env.PATH ?? ''}`;
      const custom = path.join(sandbox.root, 'custom-codex');
      fs.mkdirSync(custom);
      sandbox.env.CODEX_HOME = custom;
      const config = 'model = "fixture"\n';
      fs.writeFileSync(path.join(custom, 'config.toml'), config);
      const applied = await runCli(sandbox, ['setup', 'codex', '--yes', '--json']);
      expect(applied.status, applied.stderr).toBe(0);
      expect(JSON.parse(applied.stdout).settingsPath).toBe(path.join(custom, 'hooks.json'));
      expect(fs.readFileSync(path.join(custom, 'config.toml'), 'utf8')).toBe(config);
      expect(fs.readdirSync(custom).sort()).toEqual([
        '.tmt-setup.lock',
        'config.toml',
        'hooks.json',
      ]);
      expect(fs.existsSync(path.join(sandbox.home, '.codex', 'hooks.json'))).toBe(false);
      expect(fs.existsSync(sandbox.database)).toBe(false);
    });
  });

  it.each(['default', 'empty', 'absolute', 'relative'])(
    'Claude %s config location preserves consent and the unselected settings',
    async (selection) => {
      await withSandbox(async (sandbox) => {
        const bin = path.join(sandbox.root, 'bin');
        fs.mkdirSync(bin);
        fs.symlinkSync(sandbox.cli.executable, path.join(bin, 'tmt'));
        sandbox.env.PATH = `${bin}${path.delimiter}${sandbox.env.PATH ?? ''}`;
        const defaultRoot = path.join(sandbox.home, '.claude');
        const customRoot =
          selection === 'relative'
            ? path.join(fs.realpathSync(sandbox.cwd), 'custom claude')
            : path.join(sandbox.root, 'custom claude');
        const root = ['default', 'empty'].includes(selection) ? defaultRoot : customRoot;
        if (selection !== 'default') {
          sandbox.env.CLAUDE_CONFIG_DIR =
            selection === 'empty' ? '' : selection === 'relative' ? 'custom claude' : customRoot;
        }
        fs.mkdirSync(defaultRoot);
        const defaultSettings = path.join(defaultRoot, 'settings.json');
        const original = '{\r\n  "user": 1.000e+100\r\n}\r\n';
        fs.writeFileSync(defaultSettings, original);
        if (root !== defaultRoot) fs.mkdirSync(root);
        const settings = path.join(root, 'settings.json');
        fs.writeFileSync(settings, original);
        const before = fileSnapshot(sandbox.root);
        const refused = await runCli(sandbox, ['setup', 'claude', '--json']);
        expect(JSON.parse(refused.stdout).error.code).toBe('SETUP_CONSENT_REQUIRED');
        expect(fileSnapshot(sandbox.root)).toEqual(before);
        const applied = await runCli(sandbox, ['setup', 'claude', '--yes', '--json']);
        expect(applied.status, applied.stderr).toBe(0);
        const report = JSON.parse(applied.stdout);
        expect(report.settingsPath).toBe(settings);
        expect(path.dirname(report.backup)).toBe(path.join(root, '.tmt-setup-backups'));
        expect(fs.readFileSync(report.backup)).toEqual(Buffer.from(original));
        expect(fs.statSync(path.dirname(report.backup)).mode & 0o777).toBe(0o700);
        expect(fs.statSync(report.backup).mode & 0o777).toBe(0o600);
        expect(fs.readFileSync(settings, 'utf8')).toContain('__hook claude');
        if (root !== defaultRoot) expect(fs.readFileSync(defaultSettings, 'utf8')).toBe(original);
        const removed = await runCli(sandbox, ['setup', 'claude', '--remove', '--yes', '--json']);
        expect(removed.status, removed.stderr).toBe(0);
        expect(fs.readFileSync(settings, 'utf8')).toBe(original);
      });
    }
  );

  it.each(['absolute', 'relative', 'dangling'])(
    'refuses %s Claude settings symlinks with actionable human and JSON guidance',
    async (selection) => {
      await withSandbox(async (sandbox) => {
        const bin = path.join(sandbox.root, 'bin');
        fs.mkdirSync(bin);
        fs.symlinkSync(sandbox.cli.executable, path.join(bin, 'tmt'));
        sandbox.env.PATH = `${bin}${path.delimiter}${sandbox.env.PATH ?? ''}`;
        const root = path.join(sandbox.home, '.claude');
        fs.mkdirSync(root);
        const target = path.join(root, 'target.json');
        if (selection !== 'dangling') fs.writeFileSync(target, '{"user":true}\n');
        const settings = path.join(root, 'settings.json');
        const link = selection === 'absolute' ? target : 'target.json';
        fs.symlinkSync(link, settings);
        const before = tree(sandbox.root);
        for (const flags of [[], ['--json']]) {
          const result = await runCli(sandbox, ['setup', 'claude', '--yes', ...flags]);
          expect(result.status).toBe(1);
          const message = flags.length
            ? JSON.parse(result.stdout).error.message
            : result.stdout + result.stderr;
          expect(message).toContain('symlink');
          expect(message).toContain(settings);
          expect(message).toContain(link);
          expect(message).toContain('Edit the target manually');
          expect(fs.readlinkSync(settings)).toBe(link);
          expectSameTree(tree(sandbox.root), before);
        }
      });
    }
  );

  it.each(['targeted', 'guided'])(
    '%s setup publishes beyond 32 backups and warns without deleting or migrating copies',
    async (flow) => {
      await withSandbox(async (sandbox) => {
        const bin = path.join(sandbox.root, 'bin');
        fs.mkdirSync(bin);
        fs.symlinkSync(sandbox.cli.executable, path.join(bin, 'tmt'));
        writeExecutable(path.join(bin, 'claude'), '#!/bin/sh\nexit 0\n', 0o755);
        sandbox.env.PATH = `${bin}${path.delimiter}${sandbox.env.PATH ?? ''}`;
        const root = path.join(sandbox.home, '.claude');
        fs.mkdirSync(root);
        const settings = path.join(root, 'settings.json');
        const original = '{"user":true}\n';
        fs.writeFileSync(settings, original);
        const legacy = path.join(root, 'settings.tmt-backup-legacy.json');
        fs.writeFileSync(legacy, 'legacy bytes');
        const backups = path.join(root, '.tmt-setup-backups');
        fs.mkdirSync(backups, { mode: 0o700 });
        for (let index = 0; index < 32; index++) {
          fs.writeFileSync(
            path.join(backups, `settings.tmt-backup-${index}.json`),
            `retained ${index}`
          );
        }
        if (flow === 'guided') await installSetupExtensions(sandbox);
        const args = flow === 'guided' ? ['setup'] : ['setup', 'claude'];
        const applied = await runCli(sandbox, [...args, '--yes', '--json']);
        expect(applied.status, applied.stderr).toBe(0);
        const report = JSON.parse(applied.stdout);
        expect(report.warnings).toHaveLength(1);
        expect(report.warnings[0]).toContain(backups);
        expect(report.warnings[0]).toContain('manually remove only');
        expect(fs.readFileSync(settings, 'utf8')).toContain('__hook claude');
        const newBackup = fs
          .readdirSync(backups)
          .filter((name) => !/^settings\.tmt-backup-\d+\.json$/.test(name));
        expect(newBackup).toHaveLength(1);
        expect(fs.readFileSync(path.join(backups, newBackup[0]!))).toEqual(Buffer.from(original));
        const rerun = await runCli(sandbox, [...args, '--yes']);
        expect(rerun.status, rerun.stderr).toBe(0);
        expect(rerun.stdout).toContain('More than 32 settings backups');
        expect(rerun.stdout).toContain(backups);
        expect(fs.readdirSync(backups)).toHaveLength(33);
        expect(fs.readFileSync(legacy, 'utf8')).toBe('legacy bytes');
        for (let index = 0; index < 32; index++) {
          expect(
            fs.readFileSync(path.join(backups, `settings.tmt-backup-${index}.json`), 'utf8')
          ).toBe(`retained ${index}`);
        }
      });
    },
    // Guided setup stages four verified archive fixtures; CLI deadlines stay unchanged.
    60_000
  );

  it('silently ignores a valid hook with no resolvable caller pane', async () => {
    await withSandbox(async (sandbox) => {
      const bin = path.join(sandbox.root, 'no-pane');
      fs.mkdirSync(bin);
      writeExecutable(path.join(bin, 'tmux'), '#!/bin/sh\nexit 1\n', 0o755);
      sandbox.env.PATH = `${bin}${path.delimiter}${sandbox.env.PATH ?? ''}`;
      const before = fileSnapshot(sandbox.root);
      for (const event of [
        { hook_event_name: 'SessionStart', source: 'startup' },
        { hook_event_name: 'SessionEnd', reason: 'prompt_input_exit' },
      ]) {
        const result = await runCli(sandbox, ['__hook', 'claude'], {
          stdin: JSON.stringify({ ...event, session_id: 'outside-tmux' }),
        });
        expect(result).toMatchObject({ status: 0, stdout: '', stderr: '' });
      }
      expect(fileSnapshot(sandbox.root)).toEqual(before);
      expect(fs.existsSync(sandbox.database)).toBe(false);
    });
  });

  it('fails open without context or storage on malformed, excessive or incomplete hook input', async () => {
    await withSandbox(async (sandbox) => {
      const before = fileSnapshot(sandbox.root);
      for (const input of ['{malformed', 'x'.repeat(65537)]) {
        const result = await runCli(sandbox, ['__hook', 'claude'], { stdin: input });
        expect(result.status, result.stderr).toBe(0);
        expect(result.stdout).toBe('');
        expect(result.stderr).toBe(
          'tmt: lifecycle context unavailable; continuing without context.\n'
        );
        expect(result.stderr).not.toContain(input);
      }
      const started = performance.now();
      const slow = await runCli(sandbox, ['__hook', 'claude'], {
        stdin: '{',
        closeStdin: false,
        deadlineMs: 5000,
      });
      expect(slow.status, slow.stderr).toBe(0);
      expect(slow.stdout).toBe('');
      expect(slow.stderr).toBe('tmt: lifecycle context unavailable; continuing without context.\n');
      expect(performance.now() - started).toBeLessThan(4500);
      expect(fileSnapshot(sandbox.root)).toEqual(before);
      expect(fs.existsSync(sandbox.database)).toBe(false);
    });
  });

  it('fails open and terminates a stalled probe and its descendant', async () => {
    await withSandbox(async (sandbox) => {
      const bin = path.join(sandbox.root, 'probes');
      fs.mkdirSync(bin);
      const pidFile = path.join(sandbox.root, 'probe-child');
      writeExecutable(
        path.join(bin, 'tmux'),
        '#!/bin/sh\n/bin/sleep 20 &\necho $! > "$TMT_TEST_PROBE_PID"\nwait\n',
        0o755
      );
      sandbox.env.PATH = `${bin}${path.delimiter}${sandbox.env.PATH ?? ''}`;
      sandbox.env.TMT_TEST_PROBE_PID = pidFile;
      let child: number | undefined;
      const failures: unknown[] = [];
      try {
        const result = await runCli(sandbox, ['__hook', 'claude'], {
          stdin: JSON.stringify({
            hook_event_name: 'SessionStart',
            source: 'startup',
            session_id: 'fixture-session',
          }),
          deadlineMs: 5000,
        });
        child = Number(fs.readFileSync(pidFile, 'utf8').trim());
        expect(Number.isSafeInteger(child) && child > 1).toBe(true);
        expect(result.status, result.stderr).toBe(0);
        expect(result.stdout).toBe('');
        expect(result.stderr.trim().split('\n')).toHaveLength(1);
        await vi.waitFor(
          () => {
            let gone = false;
            try {
              process.kill(child!, 0);
            } catch (error) {
              if ((error as NodeJS.ErrnoException).code !== 'ESRCH') throw error;
              gone = true;
            }
            expect(gone).toBe(true);
          },
          { timeout: 2000 }
        );
        child = undefined;
        expect(fs.existsSync(sandbox.database)).toBe(false);
      } catch (error) {
        failures.push(error);
      }
      if (child !== undefined && Number.isSafeInteger(child) && child > 1) {
        try {
          process.kill(child, 'SIGKILL');
        } catch (error) {
          if ((error as NodeJS.ErrnoException).code !== 'ESRCH') failures.push(error);
        }
      }
      if (failures.length) throw new AggregateError(failures, 'Hook cleanup regression');
    });
  });
});
