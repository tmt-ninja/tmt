import fs from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vite-plus/test';
import {
  expectError,
  fileSnapshot,
  parseWholeStdout,
  runCli,
  withSandbox,
} from '../support/cli-process.js';

// Config command cases that need only an explicit root run on both arms in
// go/internal/cli/config_process_test.go. These stay: they resolve the default
// root without TMT_HOME, or block the root with a file, which the Go clitest
// guard refuses.
describe('native configuration process boundary', () => {
  it('normalizes XDG parent components without requiring discarded directories', async () => {
    await withSandbox(async (sandbox) => {
      sandbox.env.XDG_CONFIG_HOME = path.join(sandbox.root, 'missing') + '/../resolved';
      const shown = await runCli(sandbox, ['config', '--json']);
      expect(shown.status).toBe(0);
      const config = path.join(sandbox.root, 'resolved', 'tmt', 'config.json');
      expect(parseWholeStdout(shown)).toMatchObject({ paths: { global: config } });
      expect(
        (await runCli(sandbox, ['config', 'set', 'ui.paneBadge', 'on', '--global', '--json']))
          .status
      ).toBe(0);
      expect(JSON.parse(fs.readFileSync(config, 'utf8'))).toEqual({ ui: { paneBadge: 'on' } });
      expect(fs.existsSync(path.join(sandbox.root, 'missing'))).toBe(false);
    });
  });

  it('normalizes HOME before refusing an unmanaged former-default move', async () => {
    await withSandbox(async (sandbox) => {
      sandbox.env.HOME = path.join(sandbox.root, 'missing') + '/../resolved-home';
      delete sandbox.env.XDG_CONFIG_HOME;
      const former = path.join(sandbox.root, 'resolved-home', '.tmux-team', 'config.json');
      const config = path.join(sandbox.root, 'resolved-home', '.config', 'tmt', 'config.json');
      fs.mkdirSync(path.dirname(former), { recursive: true });
      fs.writeFileSync(former, '{"ui":{"paneBadge":"on"},"opaque":"retained"}');
      const before = fileSnapshot(sandbox.root);
      const shown = await runCli(sandbox, ['config', '--json']);
      expect(shown.status).not.toBe(0);
      const diagnostic = shown.stdout + shown.stderr;
      expect(diagnostic).toContain(path.dirname(former));
      expect(diagnostic).toContain(path.dirname(config));
      expect(diagnostic).toContain('TMT_HOME');
      expect(diagnostic).not.toContain('missing/..');
      expect(fileSnapshot(sandbox.root)).toEqual(before);
      expect(fs.existsSync(path.dirname(config))).toBe(false);
      expect(fs.existsSync(path.join(sandbox.root, 'missing'))).toBe(false);
    });
  });

  it('preserves a file blocking the configuration directory on write failure', async () => {
    await withSandbox(async (sandbox) => {
      fs.mkdirSync(sandbox.xdgConfigHome, { recursive: true });
      fs.writeFileSync(sandbox.globalDir, 'unrelated user file');
      const before = fileSnapshot(sandbox.root);
      const result = await runCli(sandbox, [
        'config',
        'set',
        'ui.paneBadge',
        'on',
        '--global',
        '--json',
      ]);
      expect(result.status).toBe(1);
      expectError(result, 'INTERNAL_ERROR');
      expect(fileSnapshot(sandbox.root)).toEqual(before);
    });
  });

  it.each(['new', 'legacy-empty', 'legacy-config', 'both-config', 'xdg-empty'])(
    'refuses unmanaged cutover of the %s former default without creating state',
    async (scenario) => {
      await withSandbox(async (sandbox) => {
        delete sandbox.env.XDG_CONFIG_HOME;
        const xdg = path.join(sandbox.home, '.config', 'tmux-team');
        const legacy = path.join(sandbox.home, '.tmux-team');
        const current = path.join(sandbox.home, '.config', 'tmt');
        if (scenario !== 'new') fs.mkdirSync(legacy, { recursive: true });
        if (
          scenario === 'legacy-config' ||
          scenario === 'both-config' ||
          scenario === 'xdg-empty'
        ) {
          fs.writeFileSync(path.join(legacy, 'config.json'), '{}');
        }
        if (scenario === 'both-config' || scenario === 'xdg-empty')
          fs.mkdirSync(xdg, { recursive: true });
        if (scenario === 'both-config') fs.writeFileSync(path.join(xdg, 'config.json'), '{}');
        const before = fileSnapshot(sandbox.root);
        const shown = await runCli(sandbox, ['config', '--json']);
        if (scenario === 'new') {
          expect(shown.status).toBe(0);
          expect(shown.stderr).toBe('');
          expect(parseWholeStdout(shown)).toMatchObject({
            paths: { global: path.join(current, 'config.json') },
          });
        } else {
          expect(shown.status).not.toBe(0);
          const diagnostic = shown.stdout + shown.stderr;
          expect(diagnostic).toContain(scenario === 'both-config' ? xdg : legacy);
          expect(diagnostic).toContain(current);
          expect(diagnostic).toContain('TMT_HOME');
          expect(diagnostic).toContain('unmanaged executable');
        }
        expect(fileSnapshot(sandbox.root)).toEqual(before);
        expect(fs.existsSync(current)).toBe(false);
        if (scenario === 'legacy-empty' || scenario === 'legacy-config')
          expect(fs.existsSync(path.dirname(current))).toBe(false);
      });
    }
  );
});
