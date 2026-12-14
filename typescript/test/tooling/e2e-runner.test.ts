import { writeExecutable } from '../support/executable-fixture.mjs';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vite-plus/test';
import { dependencyCacheKey } from '../../scripts/e2e-dependency-cache.mjs';
import { createSandbox, runCli } from '../support/cli-process.js';

describe('Docker wrapper executable forwarding', () => {
  it.each(['', '0', '1'])('forwards adapter flag %j on failed image build', (flag) => {
    const root = fs.mkdtempSync(path.join(os.tmpdir(), 'tmt-e2e-build-failure-'));
    try {
      const log = path.join(root, 'docker.jsonl');
      writeExecutable(
        path.join(root, 'docker'),
        `#!/usr/bin/env node
const fs = require('node:fs');
const args = process.argv.slice(2);
fs.appendFileSync(process.env.TMT_RUNNER_LOG, JSON.stringify(args) + '\\n');
process.exitCode = args[0] === 'build' ? 23 : 0;
`,
        0o755
      );
      const result = spawnSync(
        process.execPath,
        [fileURLToPath(new URL('../../scripts/run-e2e.mjs', import.meta.url))],
        {
          encoding: 'utf8',
          timeout: 10_000,
          env: {
            ...process.env,
            PATH: `${root}${path.delimiter}${process.env.PATH ?? ''}`,
            TMT_RUNNER_LOG: log,
            TMT_E2E_FILES: '',
            TMT_E2E_ADAPTER_TESTS: flag,
            CARGO_BUILD_JOBS: '',
          },
        }
      );
      expect(result.error).toBeUndefined();
      expect(result.status).toBe(23);
      expect(result.signal).toBeNull();
      expect(result.stdout).toBe('');
      expect(result.stderr).toBe('');
      const calls = fs
        .readFileSync(log, 'utf8')
        .trim()
        .split('\n')
        .map((line) => JSON.parse(line) as string[]);
      expect(calls).toHaveLength(2);
      expect(calls[0].slice(0, 2)).toEqual(['build', '--tag']);
      expect(calls[0].slice(3, -3)).toEqual(
        flag === '' ? [] : ['--build-arg', `TMT_E2E_ADAPTER_TESTS=${flag}`]
      );
      expect(calls[1]).toEqual(['image', 'rm', '--force', calls[0][2]]);
    } finally {
      fs.rmSync(root, { recursive: true, force: true });
    }
  });

  it.each(['unset', 'selected', 'failed container'])(
    'preserves argv, isolation and image cleanup with %s settings',
    async (mode) => {
      const sandbox = createSandbox({
        TMT_TEST_CLI: JSON.stringify({
          executable: process.execPath,
          args: [fileURLToPath(new URL('../../scripts/run-e2e.mjs', import.meta.url))],
        }),
      });
      try {
        const bin = path.join(sandbox.root, 'fake docker');
        fs.mkdirSync(bin);
        const log = path.join(sandbox.root, 'docker.jsonl');
        writeExecutable(
          path.join(bin, 'docker'),
          `#!/usr/bin/env node
const fs = require('node:fs');
const args = process.argv.slice(2);
fs.appendFileSync(process.env.TMT_RUNNER_LOG, JSON.stringify(args) + '\\n');
process.exitCode = args[0] === 'run' ? Number(process.env.TMT_RUNNER_STATUS) : 0;
`,
          0o755
        );
        sandbox.env.PATH = `${bin}${path.delimiter}${process.env.PATH ?? ''}`;
        sandbox.env.TMT_RUNNER_LOG = log;
        const status = mode === 'failed container' ? 23 : 0;
        sandbox.env.TMT_RUNNER_STATUS = String(status);
        delete sandbox.env.TMT_TEST_CLI;
        delete sandbox.env.TMT_TEST_PEER_CLI;
        const primary = JSON.stringify({
          executable: "/container/CLI's path",
          args: ['prefix with spaces', '$HOME; quoted'],
        });
        const peer = JSON.stringify({ executable: '/container/peer', args: [] });
        if (mode !== 'unset') {
          sandbox.env.TMT_TEST_CLI = primary;
          sandbox.env.TMT_TEST_PEER_CLI = peer;
        }
        expect(await runCli(sandbox, [])).toEqual({ status, signal: null, stdout: '', stderr: '' });
        const calls = fs
          .readFileSync(log, 'utf8')
          .trim()
          .split('\n')
          .map((line) => JSON.parse(line) as string[]);
        expect(calls).toHaveLength(3);
        expect(calls[0].slice(0, 2)).toEqual(['build', '--tag']);
        const image = calls[0][2];
        expect(calls[1]).toEqual([
          'run',
          '--rm',
          '--init',
          '--network',
          'none',
          ...(mode === 'unset'
            ? []
            : ['--env', `TMT_TEST_CLI=${primary}`, '--env', `TMT_TEST_PEER_CLI=${peer}`]),
          image,
        ]);
        expect(calls[2]).toEqual(['image', 'rm', '--force', image]);
      } finally {
        fs.rmSync(sandbox.root, { recursive: true, force: true });
      }
    }
  );

  /** Runs the wrapper against a fake `docker` that logs its argv, with TMT_E2E_FILES set. */
  async function runWrapper(files: string, adapterTests = '', cargoJobs = '') {
    const sandbox = createSandbox({
      TMT_TEST_CLI: JSON.stringify({
        executable: process.execPath,
        args: [fileURLToPath(new URL('../../scripts/run-e2e.mjs', import.meta.url))],
      }),
    });
    try {
      const bin = path.join(sandbox.root, 'fake docker');
      fs.mkdirSync(bin);
      const log = path.join(sandbox.root, 'docker.jsonl');
      writeExecutable(
        path.join(bin, 'docker'),
        `#!/usr/bin/env node
require('node:fs').appendFileSync(process.env.TMT_RUNNER_LOG, JSON.stringify(process.argv.slice(2)) + '\\n');
`,
        0o755
      );
      sandbox.env.PATH = `${bin}${path.delimiter}${process.env.PATH ?? ''}`;
      sandbox.env.TMT_RUNNER_LOG = log;
      delete sandbox.env.TMT_TEST_CLI;
      delete sandbox.env.TMT_TEST_PEER_CLI;
      sandbox.env.TMT_E2E_FILES = files;
      sandbox.env.TMT_E2E_ADAPTER_TESTS = adapterTests;
      sandbox.env.CARGO_BUILD_JOBS = cargoJobs;
      const result = await runCli(sandbox, []);
      const calls = fs.existsSync(log)
        ? fs
            .readFileSync(log, 'utf8')
            .trim()
            .split('\n')
            .map((line) => JSON.parse(line) as string[])
        : [];
      return { result, calls };
    } finally {
      fs.rmSync(sandbox.root, { recursive: true, force: true });
    }
  }

  it.each([
    ['ops.e2e.test.ts', ['--env', 'TMT_E2E_FILES=ops.e2e.test.ts']],
    ['a.e2e.test.ts b.e2e.test.ts', ['--env', 'TMT_E2E_FILES=a.e2e.test.ts b.e2e.test.ts']],
    ['', []],
  ])(
    'passes the file list %j to the container as one environment value',
    async (files, expected) => {
      const { result, calls } = await runWrapper(files);
      expect(result).toEqual({ status: 0, signal: null, stdout: '', stderr: '' });
      expect(calls[1].slice(0, 5)).toEqual(['run', '--rm', '--init', '--network', 'none']);
      expect(calls[1].slice(5, -1)).toEqual(expected);
    }
  );

  it.each(['../ops.e2e.test.ts', 'a;b', 'a  b', ' a', '$HOME', 'a\nb', 'ops*'])(
    'rejects the unsafe file list %j before building anything',
    async (files) => {
      const { result, calls } = await runWrapper(files);
      expect(result.status).toBe(2);
      expect(result.stderr).toContain('TMT_E2E_FILES must be a space-separated list');
      expect(calls).toEqual([]);
    }
  );

  it.each([
    ['0', ['--env', 'TMT_E2E_ADAPTER_TESTS=0']],
    ['1', ['--env', 'TMT_E2E_ADAPTER_TESTS=1']],
    ['', []],
  ])(
    'passes the adapter-test flag %j to both image build and container',
    async (flag, expected) => {
      const { result, calls } = await runWrapper('', flag);
      expect(result).toEqual({ status: 0, signal: null, stdout: '', stderr: '' });
      expect(calls[1].slice(5, -1)).toEqual(expected);
      expect(calls[0].slice(3, -3)).toEqual(
        flag === '' ? [] : ['--build-arg', `TMT_E2E_ADAPTER_TESTS=${flag}`]
      );
    }
  );

  it('forwards the file list and the adapter flag together', async () => {
    const { calls } = await runWrapper('a.e2e.test.ts b.e2e.test.ts', '0');
    expect(calls[1].slice(5, -1)).toEqual([
      '--env',
      'TMT_E2E_FILES=a.e2e.test.ts b.e2e.test.ts',
      '--env',
      'TMT_E2E_ADAPTER_TESTS=0',
    ]);
  });

  it.each(['2', 'yes', '00', '0 1', ' 0', 'true', '$HOME'])(
    'rejects the adapter-test flag %j before building anything',
    async (flag) => {
      const { result, calls } = await runWrapper('', flag);
      expect(result.status).toBe(2);
      expect(result.stderr).toContain('TMT_E2E_ADAPTER_TESTS must be 0 or 1');
      expect(calls).toEqual([]);
    }
  );

  it.each([
    ['2', ['--build-arg', 'CARGO_BUILD_JOBS=2']],
    ['default', ['--build-arg', 'CARGO_BUILD_JOBS=default']],
    ['', []],
  ])(
    'passes the cargo job limit %j to the image build as one build argument',
    async (jobs, expected) => {
      const { result, calls } = await runWrapper('', '', jobs);
      expect(result).toEqual({ status: 0, signal: null, stdout: '', stderr: '' });
      expect(calls[0].slice(0, 3)).toEqual(['build', '--tag', calls[1].at(-1)]);
      expect(calls[0].slice(3, -3)).toEqual(expected);
    }
  );

  it.each(['0', '-1', '02', '2 ', 'all', '$HOME', '2;id'])(
    'rejects the cargo job limit %j before building anything',
    async (jobs) => {
      const { result, calls } = await runWrapper('', '', jobs);
      expect(result.status).toBe(2);
      expect(result.stderr).toContain('CARGO_BUILD_JOBS must be a positive integer or default');
      expect(calls).toEqual([]);
    }
  );
});

it.each([
  'produce',
  'seed',
  'wrong base',
  'consume',
  'failed load',
  'missing CLI',
  'empty shard',
  'failed suite',
])('shares the CI image and CLI without rebuilding on a shard (%s)', (mode) => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'tmt-e2e-producer-'));
  try {
    const log = path.join(root, 'docker.jsonl');
    fs.writeFileSync(log, '');
    const output = path.join(root, 'docker-e2e');
    const producing = ['produce', 'seed', 'wrong base'].includes(mode);
    if (!producing) {
      fs.mkdirSync(output);
      if (mode !== 'missing CLI') fs.writeFileSync(path.join(output, 'tmt'), 'fixture');
    }
    writeExecutable(
      path.join(root, 'docker'),
      `#!/usr/bin/env node
const args = process.argv.slice(2);
require('node:fs').appendFileSync(process.env.TMT_RUNNER_LOG, JSON.stringify(args) + '\\n');
if (args[0] === process.env.TMT_FAIL_COMMAND) process.exitCode = 23;
`,
      0o755
    );
    const sha = 'a'.repeat(40);
    const image = `tmt-e2e:${sha}`;
    const result = spawnSync(
      process.execPath,
      [
        fileURLToPath(new URL('../../scripts/run-e2e.mjs', import.meta.url)),
        mode === 'seed' ? '--seed' : producing ? '--produce' : '--consume',
      ],
      {
        encoding: 'utf8',
        timeout: 10_000,
        env: {
          ...process.env,
          PATH: `${root}${path.delimiter}${process.env.PATH}`,
          TMT_RUNNER_LOG: log,
          TMT_FAIL_COMMAND:
            mode === 'wrong base'
              ? 'image'
              : mode === 'failed load'
                ? 'load'
                : mode === 'failed suite'
                  ? 'run'
                  : '',
          TMT_E2E_BASE_DIGEST: 'b'.repeat(64),
          GITHUB_ACTIONS: 'true',
          GITHUB_SHA: sha,
          RUNNER_TEMP: root,
          TMT_E2E_FILES:
            (producing && mode !== 'seed') || mode === 'empty shard' ? '' : 'smoke.e2e.test.ts',
          TMT_E2E_ADAPTER_TESTS: '0',
          TMT_E2E_DEPENDENCY_CACHE: '',
        },
      }
    );
    expect(result.error).toBeUndefined();
    const calls: string[][] = fs
      .readFileSync(log, 'utf8')
      .split('\n')
      .filter(Boolean)
      .map((line) => JSON.parse(line));
    if (producing) {
      const base = 'tmt-e2e-base:' + 'b'.repeat(64);
      const archive = path.join(root, 'e2e-base.tar');
      if (mode === 'seed') {
        expect(result.status).toBe(0);
        const cold = calls.shift()!;
        expect(cold.slice(0, 4)).toEqual(['buildx', 'build', '--target', 'e2e-base']);
        expect(cold).toContain(base);
        expect(cold).toContain(`type=docker,dest=${archive}`);
        expect(calls).toHaveLength(0);
        return;
      }
      expect(calls.shift()).toEqual(['load', '--input', archive]);
      expect(calls.shift()).toEqual(['image', 'inspect', base]);
      if (mode === 'wrong base') {
        expect(result.status).toBe(1);
        expect(result.stderr).toContain('Missing exact E2E base');
        expect(calls).toHaveLength(0);
        return;
      }
      expect(result.status).toBe(0);
      expect(calls).toHaveLength(1);
      expect(calls[0].slice(0, 5)).toEqual([
        'build',
        '--target',
        'e2e-runtime',
        '--network',
        'none',
      ]);
      expect(calls[0]).toContain(image);
      expect(calls[0]).toContain(`type=docker,dest=${output}/base.tar`);
      expect(calls[0]).toContain(`go-fixtures=${root}/e2e-go`);
      expect(calls[0]).toContain(`go-cli=${root}/e2e-go`);
      const overlay = fs.readFileSync(path.join(root, 'Dockerfile.e2e-runtime'), 'utf8');
      expect(overlay).toContain(`FROM ${base} AS e2e-runtime\nCOPY . .`);
      expect(overlay).toContain('COPY --from=go-cli /go-cli/tmt-ops /workspace/go/bin/tmt-ops');
      expect(overlay).not.toMatch(/^RUN /m);
    } else if (mode === 'empty shard') {
      expect(result.status).toBe(2);
      expect(calls).toEqual([]);
    } else if (mode === 'missing CLI') {
      expect(result.status).toBe(1);
      expect(result.stderr).toContain('Expected the shared Go CLI');
      expect(calls.some((call) => call.includes('build') || call.includes('run'))).toBe(false);
    } else {
      expect(result.status).toBe(mode === 'consume' ? 0 : 23);
      expect(calls.map((call) => call[0])).toEqual(
        mode === 'failed load' ? ['load', 'image'] : ['load', 'run', 'image']
      );
      expect(calls[0]).toEqual(['load', '--input', path.join(output, 'base.tar')]);
      expect(calls.at(-1)).toEqual(['image', 'rm', '--force', image]);
      if (mode !== 'failed load') {
        expect(calls[1].slice(0, 8)).toEqual([
          'run',
          '--rm',
          '--init',
          '--network',
          'none',
          '--pull=never',
          '--mount',
          `type=bind,src=${output}/tmt,dst=/workspace/go/bin/tmt,readonly`,
        ]);
        expect(calls[1]).toContain('TMT_E2E_FILES=smoke.e2e.test.ts');
        expect(calls[1]).toContain('TMT_E2E_ADAPTER_TESTS=0');
        expect(calls[1].at(-1)).toBe(image);
      }
    }
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
});

it.each(['hit', 'compile failure', 'mismatch', 'absent', 'local'])(
  'keeps archive %s on the existing E2E lifecycle without cold retry',
  (mode) => {
    const root = fs.mkdtempSync(path.join(os.tmpdir(), 'tmt-e2e-archive-control-'));
    const repo = fileURLToPath(new URL('../../../', import.meta.url));
    try {
      const bundle = path.join(root, 'bundle');
      const log = path.join(root, 'docker.jsonl');
      fs.mkdirSync(path.join(bundle, 'target/debug/deps'), { recursive: true });
      fs.mkdirSync(path.join(bundle, 'registry'), { recursive: true });
      fs.writeFileSync(path.join(bundle, 'target/debug/deps/libthirdparty.rlib'), 'dependency');
      fs.writeFileSync(path.join(bundle, 'registry/index'), 'registry');
      fs.writeFileSync(path.join(bundle, 'cache-key'), dependencyCacheKey(repo) + '\n');
      if (mode === 'mismatch') fs.writeFileSync(path.join(bundle, 'cache-key'), 'other key');
      writeExecutable(
        path.join(root, 'docker'),
        `#!/usr/bin/env node
const fs = require('node:fs');
const args = process.argv.slice(2);
fs.appendFileSync(process.env.TMT_RUNNER_LOG, JSON.stringify(args) + '\\n');
const file = args[args.indexOf('--file') + 1];
if (args.includes('--file')) fs.writeFileSync(process.env.TMT_RENDER_LOG, fs.readFileSync(file));
process.exitCode = args.includes('build') ? Number(process.env.TMT_BUILD_STATUS) : 0;
`,
        0o755
      );
      const result = spawnSync(
        process.execPath,
        [fileURLToPath(new URL('../../scripts/run-e2e.mjs', import.meta.url))],
        {
          encoding: 'utf8',
          timeout: 10000,
          env: {
            ...process.env,
            PATH: `${root}${path.delimiter}${process.env.PATH ?? ''}`,
            TMT_RUNNER_LOG: log,
            TMT_RENDER_LOG: path.join(root, 'rendered'),
            TMT_BUILD_STATUS: mode === 'compile failure' ? '23' : '0',
            CI: 'true',
            GITHUB_ACTIONS: mode === 'local' ? '' : 'true',
            TMT_E2E_DEPENDENCY_CACHE: mode === 'absent' ? path.join(root, 'missing') : bundle,
            TMT_E2E_FILES: '',
            TMT_E2E_ADAPTER_TESTS: '',
            CARGO_BUILD_JOBS: '',
          },
        }
      );
      expect(result.error).toBeUndefined();
      expect(result.status).toBe(mode === 'compile failure' ? 23 : 0);
      const calls: string[][] = fs
        .readFileSync(log, 'utf8')
        .trim()
        .split('\n')
        .map((line) => JSON.parse(line));
      const hit = mode === 'hit' || mode === 'compile failure';
      expect(calls[0].slice(0, hit ? 3 : 2)).toEqual(
        hit ? ['buildx', 'build', '--load'] : ['build', '--tag']
      );
      expect(calls.filter((args) => args.includes('build'))).toHaveLength(1);
      if (hit) {
        expect(calls[0]).toContain(`tmtdeps=${bundle}`);
        const file = calls[0][calls[0].indexOf('--file') + 1];
        expect(fs.existsSync(path.dirname(file))).toBe(false);
        expect(fs.readFileSync(path.join(root, 'rendered'), 'utf8')).toContain(
          'COPY --from=tmtdeps'
        );
      } else {
        expect(calls[0]).not.toContain('--build-context');
        expect(fs.readFileSync(path.join(root, 'rendered'), 'utf8')).toBe(
          fs.readFileSync(path.join(repo, 'typescript/test/e2e/Dockerfile'), 'utf8')
        );
      }
      expect(calls.filter((args) => args[0] === 'run')).toHaveLength(
        mode === 'compile failure' ? 0 : 1
      );
      if (mode !== 'compile failure')
        expect(calls[1].slice(0, 5)).toEqual(['run', '--rm', '--init', '--network', 'none']);
      expect(calls.at(-1)).toEqual([
        'image',
        'rm',
        '--force',
        calls[0][calls[0].indexOf('--tag') + 1],
      ]);
    } finally {
      fs.rmSync(root, { recursive: true, force: true });
    }
  }
);

it.each(['success', 'build failure', 'container failure'])(
  'runs the host bootstrap without pnpm or node_modules: %s',
  (mode) => {
    const root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'tmt-e2e-node-only-')));
    try {
      const scripts = path.join(root, 'typescript/scripts');
      const bin = path.join(root, 'bin');
      fs.mkdirSync(scripts, { recursive: true });
      fs.mkdirSync(bin);
      fs.symlinkSync(process.execPath, path.join(bin, 'node'));
      for (const file of ['run-e2e.mjs', 'e2e-dependency-cache.mjs']) {
        fs.copyFileSync(
          fileURLToPath(new URL(`../../scripts/${file}`, import.meta.url)),
          path.join(scripts, file)
        );
      }
      const log = path.join(root, 'calls.jsonl');
      writeExecutable(
        path.join(bin, 'docker'),
        `#!/usr/bin/env node
const fs = require('node:fs');
const args = process.argv.slice(2);
fs.appendFileSync(process.env.TMT_RUNNER_LOG, JSON.stringify(['docker', ...args]) + '\\n');
process.exitCode = args[0] === 'build' ? Number(process.env.TMT_BUILD_STATUS) : args[0] === 'run' ? Number(process.env.TMT_RUNNER_STATUS) : 0;
`,
        0o755
      );
      for (const command of ['pnpm', 'corepack']) {
        writeExecutable(
          path.join(bin, command),
          `#!/usr/bin/env node
require('node:fs').appendFileSync(process.env.TMT_RUNNER_LOG, JSON.stringify([${JSON.stringify(command)}]) + '\\n');
process.exitCode = 99;
`,
          0o755
        );
      }
      const result = spawnSync(process.execPath, [path.join(scripts, 'run-e2e.mjs')], {
        cwd: root,
        encoding: 'utf8',
        timeout: 10_000,
        env: {
          PATH: bin,
          HOME: root,
          TMPDIR: root,
          TMT_RUNNER_LOG: log,
          TMT_BUILD_STATUS: mode === 'build failure' ? '23' : '0',
          TMT_RUNNER_STATUS: mode === 'container failure' ? '29' : '0',
          TMT_E2E_FILES: 'smoke.e2e.test.ts',
          TMT_E2E_ADAPTER_TESTS: '1',
          CARGO_BUILD_JOBS: '2',
        },
      });
      expect(result.error).toBeUndefined();
      expect(result.signal).toBeNull();
      expect(result.status).toBe(
        mode === 'build failure' ? 23 : mode === 'container failure' ? 29 : 0
      );
      expect(result.stderr).toBe('');
      expect(fs.existsSync(path.join(root, 'node_modules'))).toBe(false);
      expect(fs.existsSync(path.join(root, 'typescript/node_modules'))).toBe(false);
      const calls: string[][] = fs
        .readFileSync(log, 'utf8')
        .trim()
        .split('\n')
        .map((line) => JSON.parse(line));
      expect(calls.every((call) => call[0] === 'docker')).toBe(true);
      const image = calls[0][3];
      expect(calls[0]).toEqual([
        'docker',
        'build',
        '--tag',
        image,
        '--build-arg',
        'CARGO_BUILD_JOBS=2',
        '--build-arg',
        'TMT_E2E_ADAPTER_TESTS=1',
        '--file',
        path.join(root, 'typescript/test/e2e/Dockerfile'),
        root,
      ]);
      if (mode !== 'build failure') {
        expect(calls[1]).toEqual([
          'docker',
          'run',
          '--rm',
          '--init',
          '--network',
          'none',
          '--env',
          'TMT_E2E_FILES=smoke.e2e.test.ts',
          '--env',
          'TMT_E2E_ADAPTER_TESTS=1',
          image,
        ]);
      }
      expect(calls).toHaveLength(mode === 'build failure' ? 2 : 3);
      expect(calls.at(-1)).toEqual(['docker', 'image', 'rm', '--force', image]);
    } finally {
      fs.rmSync(root, { recursive: true, force: true });
    }
  }
);
