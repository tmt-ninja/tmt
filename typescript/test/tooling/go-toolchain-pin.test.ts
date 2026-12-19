import { spawnSync } from 'node:child_process';
import { mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterAll, describe, expect, it } from 'vite-plus/test';

const repository = fileURLToPath(new URL('../../../', import.meta.url));
const read = (relative: string) => readFileSync(path.join(repository, relative), 'utf8');

const ACTION = '.github/actions/setup-go-toolchain/action.yml';
const USES = 'uses: ./.github/actions/setup-go-toolchain';
const EXACT_TOOLCHAIN = /^toolchain go\d+\.\d+\.\d+$/m;

/** Every workflow and composite action, the places a Go setup can run from. */
const definitions = [
  ...readdirSync(path.join(repository, '.github/workflows'))
    .filter((name) => /\.ya?ml$/.test(name))
    .map((name) => `.github/workflows/${name}`),
  ...readdirSync(path.join(repository, '.github/actions'), { recursive: true, encoding: 'utf8' })
    .filter((name) => /^action\.ya?ml$/.test(path.basename(name)))
    .map((name) => `.github/actions/${name}`),
].map((file) => ({ file, text: read(file) }));

/** The `with:` block of each step that uses the exact-toolchain action. */
function toolchainSteps(text: string): string[] {
  const lines = text.split('\n');
  const steps: string[] = [];
  lines.forEach((line, index) => {
    if (!line.trimEnd().endsWith(USES)) return;
    const indent = line.length - line.trimStart().length;
    const body = [];
    for (const next of lines.slice(index + 1)) {
      if (next.trim() !== '' && next.length - next.trimStart().length <= indent - 2) break;
      if (next.trimStart().startsWith('- ')) break;
      body.push(next);
    }
    steps.push(body.join('\n'));
  });
  return steps;
}

describe('Go toolchain pin (#8028)', () => {
  it('sets up Go only through the action that reads the exact toolchain line', () => {
    const direct = definitions
      .filter(({ file, text }) => file !== ACTION && /actions\/setup-go@/.test(text))
      .map(({ file }) => file);
    expect(direct).toEqual([]);
    const action = read(ACTION);
    expect(action.match(/uses: actions\/setup-go@/g)).toHaveLength(1);
    const install = action.split('uses: actions/setup-go@v6\n')[1]!.split('\n    - name:')[0]!;
    expect(install).toBe(
      '      with:\n        go-version: ${{ steps.toolchain.outputs.version }}\n        cache: false'
    );
    expect(action).toContain('test "$actual" = "$WANT"');
    // The release is in the tool cache before setup-go looks for it (#8185).
    const fill = action.indexOf('uses: ./.github/actions/fill-tool-cache\n');
    expect(fill).toBeGreaterThan(0);
    expect(fill).toBeLessThan(action.indexOf('uses: actions/setup-go@'));
  });

  it('points every Go setup at a go.mod whose toolchain line is exact', () => {
    let uses = 0;
    for (const { file, text } of definitions) {
      for (const step of toolchainSteps(text)) {
        uses += 1;
        const goMod = step.match(/^\s+go-mod: (.+)$/m)?.[1];
        expect(goMod, `${file}: go-mod input`).toMatch(/(?:^|\/)go\.mod$/);
        expect(step, `${file}: no other inputs`).not.toMatch(/go-version|cache:|check-latest/);
        // Check the repository counterpart of each cut checkout. The action checks
        // the actual cut's toolchain at runtime, including historical versions.
        if (goMod!.includes('${{')) continue;
        const modulePath = goMod!.replace(/^(?:build|release)-source\//, '');
        expect(read(modulePath), `${goMod} toolchain line`).toMatch(EXACT_TOOLCHAIN);
      }
    }
    expect(uses).toBeGreaterThanOrEqual(25);
  });

  describe('reading the toolchain line', () => {
    const action = read(ACTION);
    const script = action
      .split('      run: |\n')[1]!
      .split('\n    - name:')[0]!
      .split('\n')
      .map((line) => line.replace(/^ {8}/, ''))
      .join('\n');
    const directory = mkdtempSync(path.join(tmpdir(), 'go-toolchain-pin-'));
    afterAll(() => rmSync(directory, { recursive: true, force: true }));

    const run = (goMod: string) => {
      const file = path.join(directory, 'go.mod');
      const output = path.join(directory, 'output');
      writeFileSync(file, goMod);
      writeFileSync(output, '');
      const result = spawnSync('bash', ['-e', '-c', script], {
        env: { PATH: process.env.PATH, GO_MOD: file, GITHUB_OUTPUT: output },
        encoding: 'utf8',
      });
      return { status: result.status, output: readFileSync(output, 'utf8') };
    };

    it('outputs the exact version, never the floating go line', () => {
      expect(run('module example\n\ngo 1.27\n\ntoolchain go1.27.4\n')).toEqual({
        status: 0,
        output: 'version=1.27.4\n',
      });
    });

    it('fails when the line is missing, inexact or repeated', () => {
      for (const goMod of [
        'module example\n\ngo 1.27\n',
        'module example\n\ngo 1.27\n\ntoolchain go1.27\n',
        'module example\n\ngo 1.27\n\ntoolchain go1.27.4rc1\n',
        'module example\n\ngo 1.27\n\ntoolchain go1.27.4\ntoolchain go1.27.5\n',
      ]) {
        expect(run(goMod), goMod).toEqual({ status: 1, output: '' });
      }
    });

    it('matches the repository modules', () => {
      for (const goMod of ['go/go.mod', 'go/tools/proto/go.mod'])
        expect(run(read(goMod)).output).toMatch(/^version=\d+\.\d+\.\d+\n$/);
    });
  });
});
