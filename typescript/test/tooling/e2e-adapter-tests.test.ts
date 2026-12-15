import { spawnSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterEach, describe, expect, it, vi } from 'vite-plus/test';
import { PINNED_ADAPTER_TESTS, runAdapterTests } from '../../scripts/e2e-adapter-tests.mjs';
import { writeExecutable } from '../support/executable-fixture.mjs';

const roots: string[] = [];
afterEach(() => roots.splice(0).forEach((root) => rmSync(root, { recursive: true, force: true })));
const retired = 'tmux::io_tests::malformed_explicit_environment_and_scopes_never_spawn';
const ignored =
  'tmux::server_id_tests::server_id_concurrent_callers_adopt_one_id_on_a_fresh_server';
const inventory = [...PINNED_ADAPTER_TESTS, retired, ignored];
const good = (name: string) => `=== RUN   ${name}\n--- PASS: ${name} (0.01s)\nPASS\n`;
const result = (stdout: string) => ({ status: 0, signal: null, stdout, stderr: '' });
function port(list = inventory) {
  return vi.fn((_binary: string, args: string[]) =>
    result(args[0] === '-test.list' ? list.join('\n') + '\n' : good(args[2].slice(1, -1)))
  );
}

describe('the pinned adapter environment slice', () => {
  it('selects every approved case once, excluding scripted and ignored tmux cases', () => {
    const execute = port();
    const output = vi.fn();
    const completed = runAdapterTests({ execute, output });
    expect(execute.mock.calls[0][1]).toEqual(['-test.list', '^TestPinnedProcps']);
    expect(execute.mock.calls.slice(1).map(([, args]) => args)).toEqual(
      PINNED_ADAPTER_TESTS.map((name) => ['-test.v', '-test.run', `^${name}$`])
    );
    expect(completed.tests).toBe(PINNED_ADAPTER_TESTS.length);
    expect(execute.mock.calls.flatMap(([, args]) => args)).not.toContain(retired);
    expect(execute.mock.calls.flatMap(([, args]) => args)).not.toContain(ignored);
    expect(output).toHaveBeenCalledWith(
      1,
      expect.stringContaining('Adapter environment execution seconds:')
    );
  });
  it('matches the grep list of two active real-ps forwarding tests', () => {
    const source = readFileSync(
      fileURLToPath(
        new URL('../../../go/internal/adapters/runtime/pinned_procps_test.go', import.meta.url)
      ),
      'utf8'
    );
    const tests = [...source.matchAll(/^func (Test\w+)\(t \*testing.T\) \{([\s\S]*?)^\}/gm)];
    expect(tests.map((m) => m[1]).sort()).toEqual([...PINNED_ADAPTER_TESTS].sort());
    for (const test of tests) {
      expect(test[2]).toContain('native, ps := pinnedObservers()');
      expect(test[2]).toContain('native.');
      expect(test[2]).toContain('ps.');
    }
  });
  it.each(['missing', 'renamed', 'duplicate'])(
    'refuses %s inventory before executing tests',
    (mode) => {
      const list =
        mode === 'duplicate'
          ? [...inventory, PINNED_ADAPTER_TESTS[0]]
          : mode === 'renamed'
            ? [PINNED_ADAPTER_TESTS[0] + '_renamed', ...inventory.slice(1)]
            : inventory.slice(1);
      const execute = port(list);
      expect(() => runAdapterTests({ execute, output: vi.fn() })).toThrow(
        'Expected exactly one listed adapter test'
      );
      expect(execute).toHaveBeenCalledTimes(1);
    }
  );
  it.each([
    'PASS\n',
    good(PINNED_ADAPTER_TESTS[0]).replace('--- PASS', '--- SKIP'),
    good(PINNED_ADAPTER_TESTS[0]).repeat(2),
    good('TestOther'),
  ])('refuses exit-zero result %s', (text) => {
    const execute = port();
    execute
      .mockImplementationOnce(() => result(inventory.join('\n')))
      .mockImplementationOnce(() => result(text));
    expect(() => runAdapterTests({ execute, output: vi.fn() })).toThrow('did not run exactly once');
    expect(execute).toHaveBeenCalledTimes(2);
  });
  it('propagates a failing binary and exposes its captured output', () => {
    const execute = port();
    execute
      .mockImplementationOnce(() => result(inventory.join('\n')))
      .mockImplementationOnce(() => ({ ...result('FAIL retained ps case\n'), status: 7 }));
    const output = vi.fn();
    expect(() => runAdapterTests({ execute, output })).toThrow('failed: 7');
    expect(output).toHaveBeenCalledWith(1, 'FAIL retained ps case\n');
    expect(execute).toHaveBeenCalledTimes(2);
  });
  it('runs the existing executable through real child processes with exact filters', () => {
    const root = mkdtempSync(path.join(tmpdir(), 'e2e-adapter-slice-'));
    roots.push(root);
    const binary = path.join(root, 'adapter-tests');
    writeExecutable(
      binary,
      `#!/usr/bin/env node
const args = process.argv.slice(2);
const names = ${JSON.stringify(inventory)};
if (args[0] === '-test.list') process.stdout.write(names.join('\\n') + '\\n');
else {
 const name = ${JSON.stringify(PINNED_ADAPTER_TESTS)}.find(n => args[2] === '^'+n+'$');
 if (!name || args[0] !== '-test.v' || args[1] !== '-test.run') process.exit(9);
 process.stdout.write('--- PASS: ' + name + ' (0.01s)\\nPASS\\n');
}
`,
      0o755
    );
    const calls: string[][] = [];
    const execute = (
      file: string,
      args: string[],
      options: { encoding: 'utf8'; timeout: number; maxBuffer: number }
    ) => {
      calls.push(args);
      return spawnSync(file, args, { ...options, encoding: 'utf8' });
    };
    expect(runAdapterTests({ binary, execute, output: vi.fn() }).tests).toBe(
      PINNED_ADAPTER_TESTS.length
    );
    expect(calls.slice(1).map((args) => args[2])).toEqual(
      PINNED_ADAPTER_TESTS.map((name) => `^${name}$`)
    );
  });
});
