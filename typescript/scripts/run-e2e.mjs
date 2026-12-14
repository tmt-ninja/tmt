#!/usr/bin/env node

import { spawn } from 'node:child_process';
import process from 'node:process';
import path from 'node:path';
import fs from 'node:fs';
import os from 'node:os';
import {
  dependencyCacheKey,
  inspectDependencyCache,
  renderDependencyDockerfile,
} from './e2e-dependency-cache.mjs';
import { fileURLToPath } from 'node:url';

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');
const localImage = `tmt-e2e:${process.pid}-${Date.now().toString(36)}`;
const dockerfile = path.join(repoRoot, 'typescript', 'test', 'e2e', 'Dockerfile');
let activeChild;
let interrupted = false;

function run(command, args, options = {}) {
  return new Promise((resolve, reject) => {
    const child = spawn(command, args, { cwd: repoRoot, stdio: 'inherit', ...options });
    activeChild = child;
    let settled = false;
    child.once('error', (error) => {
      if (settled) return;
      settled = true;
      if (activeChild === child) activeChild = undefined;
      reject(error);
    });
    child.once('close', (code) => {
      if (settled) return;
      settled = true;
      if (activeChild === child) activeChild = undefined;
      resolve(code ?? 1);
    });
  });
}

function forwardSignal(signal) {
  interrupted = true;
  activeChild?.kill(signal);
}

process.once('SIGINT', () => forwardSignal('SIGINT'));
process.once('SIGTERM', () => forwardSignal('SIGTERM'));

async function removeImage(image) {
  try {
    await run('docker', ['image', 'rm', '--force', image], { stdio: 'ignore' });
  } catch {
    // Preserve the primary build/test failure when cleanup cannot run.
  }
}

/**
 * Optional scoping of the suite to named files. The value becomes a shell word list
 * inside the image, so only plain file names are accepted.
 */
const FILE_LIST = /^[A-Za-z0-9._-]+( [A-Za-z0-9._-]+)*$/;
const ADAPTER_FLAG = /^[01]$/;
/** Cargo's parallel job limit for the image's native builds: a positive count or `default`. */
const CARGO_JOBS = /^(?:[1-9][0-9]*|default)$/;

async function build(image, cargoJobs, adapterTests, output) {
  let temporary;
  try {
    let buildFile = dockerfile;
    let dependencyArgs = [];
    const bundle = process.env.TMT_E2E_DEPENDENCY_CACHE;
    if (process.env.GITHUB_ACTIONS === 'true' && process.env.CI === 'true' && bundle) {
      const admitted = inspectDependencyCache(bundle, dependencyCacheKey(repoRoot));
      console.error(`E2E dependency cache: ${admitted.reason}`);
      if (admitted.usable) {
        const rendered = renderDependencyDockerfile(fs.readFileSync(dockerfile, 'utf8'));
        temporary = fs.mkdtempSync(path.join(os.tmpdir(), 'tmt-e2e-dependencies-'));
        buildFile = path.join(temporary, 'Dockerfile');
        fs.writeFileSync(buildFile, rendered);
        dependencyArgs = ['--build-context', `tmtdeps=${path.resolve(bundle)}`];
      }
    }
    const inputs = [
      ...(cargoJobs === '' ? [] : ['--build-arg', `CARGO_BUILD_JOBS=${cargoJobs}`]),
      ...(adapterTests === '' ? [] : ['--build-arg', `TMT_E2E_ADAPTER_TESTS=${adapterTests}`]),
      '--file',
      buildFile,
      repoRoot,
    ];
    if (output) {
      return await run('docker', [
        'buildx',
        'build',
        ...dependencyArgs,
        '--target',
        'e2e-base',
        '--tag',
        image,
        '--output',
        `type=docker,dest=${output}`,
        ...inputs,
      ]);
    }
    return await run('docker', [
      ...(temporary ? ['buildx', 'build', '--load'] : ['build']),
      ...dependencyArgs,
      '--tag',
      image,
      ...inputs,
    ]);
  } finally {
    if (temporary) fs.rmSync(temporary, { recursive: true, force: true });
  }
}

async function prepareBase(mode, image, cargoJobs, output) {
  const { TMT_E2E_BASE_DIGEST: digest, RUNNER_TEMP: root } = process.env;
  if (!/^[a-f0-9]{64}$/.test(digest ?? '')) throw new Error('Missing E2E base digest');
  const base = `tmt-e2e-base:${digest}`;
  const archive = path.join(root, 'e2e-base.tar');
  if (mode === '--seed') return build(base, cargoJobs, '0', archive);
  const loaded = await run('docker', ['load', '--input', archive]);
  if (loaded || interrupted) return loaded;
  const inspected = await run('docker', ['image', 'inspect', base], { stdio: 'ignore' });
  if (inspected || interrupted) throw new Error('Missing exact E2E base after load');

  // Use the daemon's loaded image, even when the dependency build used a remote builder.
  // Reuse the local Dockerfile's COPYs and CMD. Only their sources change in CI.
  const [, runtime] = fs.readFileSync(dockerfile, 'utf8').split('FROM e2e-base AS e2e-runtime\n');
  if (!runtime?.startsWith('COPY . .\n')) throw new Error('Missing current checkout overlay');
  const overlay = path.join(root, 'Dockerfile.e2e-runtime');
  fs.writeFileSync(overlay, `FROM ${base} AS e2e-runtime\n${runtime}`);
  const go = path.join(root, 'e2e-go');
  const env = { ...process.env };
  delete env.BUILDX_BUILDER;
  return run(
    'docker',
    [
      'build',
      '--target',
      'e2e-runtime',
      '--network',
      'none',
      '--build-context',
      `go-cli=${go}`,
      '--build-context',
      `go-fixtures=${go}`,
      '--tag',
      image,
      '--output',
      `type=docker,dest=${output}/base.tar`,
      '--file',
      overlay,
      repoRoot,
    ],
    { env }
  );
}

async function main() {
  const files = process.env.TMT_E2E_FILES ?? '';
  if (files !== '' && !FILE_LIST.test(files)) {
    console.error('TMT_E2E_FILES must be a space-separated list of plain file names.');
    return 2;
  }
  const adapterTests = process.env.TMT_E2E_ADAPTER_TESTS ?? '';
  if (adapterTests !== '' && !ADAPTER_FLAG.test(adapterTests)) {
    console.error('TMT_E2E_ADAPTER_TESTS must be 0 or 1.');
    return 2;
  }
  const cargoJobs = process.env.CARGO_BUILD_JOBS ?? '';
  if (cargoJobs !== '' && !CARGO_JOBS.test(cargoJobs)) {
    console.error('CARGO_BUILD_JOBS must be a positive integer or default.');
    return 2;
  }
  const mode = process.argv[2];
  const { GITHUB_SHA, RUNNER_TEMP } = process.env;
  if (
    mode !== undefined &&
    (!['--produce', '--consume', '--seed'].includes(mode) ||
      process.argv.length !== 3 ||
      process.env.GITHUB_ACTIONS !== 'true' ||
      !/^[a-f0-9]{40}$/.test(GITHUB_SHA ?? '') ||
      !RUNNER_TEMP ||
      adapterTests !== '0' ||
      (mode !== '--produce') !== Boolean(files))
  ) {
    console.error(
      'Expected a CI producer without files or a consumer or seed with a nonempty shard.'
    );
    return 2;
  }
  const image = mode ? `tmt-e2e:${GITHUB_SHA}` : localImage;
  const output = mode ? path.join(RUNNER_TEMP, 'docker-e2e') : undefined;
  try {
    const prebuilt = [];
    if (mode === '--consume') {
      const cli = path.join(output, 'tmt');
      const binary = fs.lstatSync(cli, { throwIfNoEntry: false });
      if (!binary?.isFile() || !binary.size) throw new Error('Expected the shared Go CLI');
      fs.chmodSync(cli, 0o755);
      const loaded = await run('docker', ['load', '--input', path.join(output, 'base.tar')]);
      if (loaded !== 0 || interrupted) return interrupted ? 130 : loaded;
      prebuilt.push(
        '--pull=never',
        '--mount',
        `type=bind,src=${cli},dst=/workspace/go/bin/tmt,readonly`
      );
    } else {
      const status = output
        ? await prepareBase(mode, image, cargoJobs, output)
        : await build(image, cargoJobs, adapterTests);
      if (status !== 0 || interrupted || output) return interrupted ? 130 : status;
    }
    // Selectors name container-visible executables. Forward values as single
    // argv entries; never translate host paths or evaluate shell fragments.
    const selection = ['TMT_TEST_CLI', 'TMT_TEST_PEER_CLI'].flatMap((key) =>
      process.env[key] === undefined ? [] : ['--env', `${key}=${process.env[key]}`]
    );
    const scope = [
      ...(files === '' ? [] : ['--env', `TMT_E2E_FILES=${files}`]),
      ...(adapterTests === '' ? [] : ['--env', `TMT_E2E_ADAPTER_TESTS=${adapterTests}`]),
      // Opt-in fixture phase timing (#7091); only the exact value 1 enables it.
      ...(process.env.TMT_E2E_TIMING === '1' ? ['--env', 'TMT_E2E_TIMING=1'] : []),
    ];
    const testStatus = await run('docker', [
      'run',
      '--rm',
      '--init',
      '--network',
      'none',
      ...prebuilt,
      ...selection,
      ...scope,
      image,
    ]);
    return interrupted ? 130 : testStatus;
  } catch (error) {
    if (error?.code === 'ENOENT' && error.path === 'docker') {
      console.error('E2E setup failed: Docker is required but was not found on PATH.');
    } else {
      console.error(`E2E setup failed: ${error instanceof Error ? error.message : String(error)}`);
    }
    return 1;
  } finally {
    if (!mode || mode === '--consume') await removeImage(image);
  }
}

main().then((code) => {
  process.exitCode = code;
});
