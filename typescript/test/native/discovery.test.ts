import { existsSync, readFileSync } from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vite-plus/test';
import { runCli, withSandbox } from '../support/cli-process.js';

describe('first-time CLI discovery', () => {
  it('offers current Core guidance and excludes retired Office guidance', async () => {
    await withSandbox(async (sandbox) => {
      const learn = await runCli(sandbox, ['learn']);
      expect(learn.status).toBe(0);
      expect(learn.stderr).toBe('');
      expect(learn.stdout).toContain('Read tmt learn --skill');
      expect(learn.stdout).not.toContain('tmt office');
      expect(learn.stdout).not.toContain('tmt-office');

      const skill = await runCli(sandbox, ['learn', '--skill']);
      expect(skill.status).toBe(0);
      expect(skill.stderr).toBe('');
      expect(skill.stdout).toBe(readFileSync(path.resolve('../skills/tmt/SKILL.md'), 'utf8'));
      const retired = await runCli(sandbox, ['learn', '--skill', 'tmt-office']);
      expect(retired.status).toBe(1);
      expect(existsSync(sandbox.database)).toBe(false);
    });
  });
});
