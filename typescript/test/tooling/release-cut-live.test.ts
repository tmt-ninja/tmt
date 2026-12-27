import { execFileSync, spawnSync, type SpawnSyncReturns } from 'node:child_process';
import {
  cpSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import { availableParallelism, cpus, loadavg, tmpdir } from 'node:os';
import { performance, type EventLoopUtilization } from 'node:perf_hooks';
import { basename, join } from 'node:path';
import {
  afterAll,
  afterEach,
  beforeAll,
  beforeEach,
  describe,
  expect,
  it,
  vi,
} from 'vite-plus/test';
import {
  createCutClient,
  cutExitCode,
  runReleaseCuts,
  type CutClient,
  type DraftRelease,
} from '../../scripts/release-cut-live.mjs';
import {
  planReleaseCuts,
  releaseCutHistory,
  releaseCommits,
  type CutMetadata,
} from '../../scripts/release-cut.mjs';
import { DECLARATION_SUPPORT } from '../../scripts/release-declaration.mjs';
import { parseComponentMap } from '../../scripts/ci-scope.mjs';
import {
  MAIN_FULL_JOB,
  MAIN_WORKFLOW,
  greenMainRunsRoute,
} from '../../scripts/main-verification.mjs';
import { checkMigration } from '../../scripts/publication-gates.mjs';
import { readCargoWorkspace, type CargoWorkspace } from '../../scripts/cargo-workspace.mjs';
import { readReleaseSourceAtRef } from '../../scripts/release-source-at-ref.mjs';

import { writeReleaseWorkspace } from '../support/release-workspace-fixture.js';

const { productOfTag } = await import(
  new URL('../../scripts/native-release-policy.mjs', import.meta.url).href
);

vi.mock('../../scripts/cargo-workspace.mjs', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../scripts/cargo-workspace.mjs')>();
  return { ...actual, readCargoWorkspace: vi.fn(actual.readCargoWorkspace) };
});

// File-scoped wrappers also observe synchronous calls made by imported release tooling.
// They delegate unchanged; no process-wide builtin patch or production observer is installed.
const syncProcessObserver = vi.hoisted(() => ({
  observe: undefined as
    | (<T>(command: string, firstArg: string | null, execute: () => T) => T)
    | undefined,
}));
vi.mock('node:child_process', async (importOriginal) => {
  const actual = await importOriginal<typeof import('node:child_process')>();
  return {
    ...actual,
    spawnSync: (...args: Parameters<typeof actual.spawnSync>) =>
      syncProcessObserver.observe
        ? syncProcessObserver.observe(
            args[0],
            Array.isArray(args[1]) ? (args[1][0] ?? null) : null,
            () => actual.spawnSync(...args)
          )
        : actual.spawnSync(...args),
    execFileSync: (...args: Parameters<typeof actual.execFileSync>) =>
      syncProcessObserver.observe
        ? syncProcessObserver.observe(
            args[0],
            Array.isArray(args[1]) ? (args[1][0] ?? null) : null,
            () => actual.execFileSync(...args)
          )
        : actual.execFileSync(...args),
  };
});

function readLinuxPressure(
  read = (path: string) => readFileSync(path, 'utf8'),
  platform: NodeJS.Platform = process.platform
) {
  if (platform !== 'linux') return undefined;
  const counter = (value: string | undefined) => {
    if (!value || !/^\d+$/.test(value)) return null;
    const number = Number(value);
    return Number.isSafeInteger(number) ? number : null;
  };
  const pressure = (path: string) => {
    try {
      const source = read(path);
      const total = (kind: string) =>
        counter(source.match(new RegExp(`^${kind} .*\\btotal=(\\d+)(?:\\s|$)`, 'm'))?.[1]);
      return { someTotalUs: total('some'), fullTotalUs: total('full'), error: null };
    } catch (error) {
      return { someTotalUs: null, fullTotalUs: null, error: String(error).slice(0, 300) };
    }
  };
  const cpuStat = () => {
    try {
      const fields = read('/proc/stat')
        .match(/^cpu[ \t]+(.+)$/m)?.[1]
        .trim()
        .split(/\s+/);
      return { iowaitTicks: counter(fields?.[4]), stealTicks: counter(fields?.[7]), error: null };
    } catch (error) {
      return { iowaitTicks: null, stealTicks: null, error: String(error).slice(0, 300) };
    }
  };
  // Host-wide cumulative counters, not case attribution; /proc/stat units stay ticks (no HZ guess).
  return {
    cpu: pressure('/proc/pressure/cpu'),
    io: pressure('/proc/pressure/io'),
    cpuStat: cpuStat(),
  };
}

// This observer belongs to this real-Git scenario; it never changes subprocess or test deadlines.
// CPU covers the process (including sibling threads); ELU covers this worker, including blocked calls.
function releaseCutDiagnostics(
  now: () => number,
  context: {
    loadavg: number[];
    cpuCount: number;
    availableParallelism: number;
    workerId: string | null;
    poolId: string | null;
    workerCount: number | null;
  },
  observations: {
    cpuUsage: () => NodeJS.CpuUsage;
    eventLoopUtilization: typeof performance.eventLoopUtilization;
    linuxPressure?: () => ReturnType<typeof readLinuxPressure> | undefined;
  } = {
    cpuUsage: () => process.cpuUsage(),
    eventLoopUtilization: (...args: Parameters<typeof performance.eventLoopUtilization>) =>
      performance.eventLoopUtilization(...args),
    linuxPressure: () => readLinuxPressure(),
  }
) {
  const startedMs = now();
  const gitCalls: {
    argv: string;
    elapsedMs: number;
    status: number | null;
    signal: string | null;
    error: string | null;
  }[] = [];
  const slowSyncCalls: { command: string; firstArg: string | null; elapsedMs: number }[] = [];
  let syncCallCount = 0;
  let syncElapsedMs = 0;
  let phase:
    | {
        name: string;
        startedMs: number;
        cpuUsage: NodeJS.CpuUsage;
        eventLoopUtilization: EventLoopUtilization;
        linuxPressure: ReturnType<typeof readLinuxPressure> | undefined;
      }
    | undefined;
  const phaseReport = (
    current: NonNullable<typeof phase>,
    endedMs: number,
    cpuUsage: NodeJS.CpuUsage,
    eventLoopUtilization: EventLoopUtilization,
    linuxPressure: ReturnType<typeof readLinuxPressure> | undefined
  ) => {
    const user = (cpuUsage.user - current.cpuUsage.user) / 1_000;
    const system = (cpuUsage.system - current.cpuUsage.system) / 1_000;
    const elu = observations.eventLoopUtilization(
      eventLoopUtilization,
      current.eventLoopUtilization
    );
    return {
      name: current.name,
      elapsedMs: endedMs - current.startedMs,
      processCpuMs: { user, system, total: user + system },
      ...(current.linuxPressure || linuxPressure
        ? { linuxPressure: { before: current.linuxPressure ?? null, after: linuxPressure ?? null } }
        : {}),
      eventLoopUtilization: {
        idleMs: elu.idle,
        activeMs: elu.active,
        utilization: elu.utilization,
      },
    };
  };
  const phases: ReturnType<typeof phaseReport>[] = [];
  return {
    phase(name: string) {
      const startedMs = now();
      const cpuUsage = observations.cpuUsage();
      const eventLoopUtilization = observations.eventLoopUtilization();
      const linuxPressure = observations.linuxPressure?.();
      if (phase)
        phases.push(phaseReport(phase, startedMs, cpuUsage, eventLoopUtilization, linuxPressure));
      phase = { name, startedMs, cpuUsage, eventLoopUtilization, linuxPressure };
    },
    synchronous<T>(command: string, firstArg: string | null, execute: () => T): T {
      const startedMs = now();
      try {
        return execute();
      } finally {
        const elapsedMs = now() - startedMs;
        syncCallCount++;
        syncElapsedMs += elapsedMs;
        if (elapsedMs > 250)
          slowSyncCalls.push({
            command: basename(command).slice(0, 100),
            firstArg: firstArg?.slice(0, 300) ?? null,
            elapsedMs,
          });
      }
    },
    git(args: string[], execute: () => SpawnSyncReturns<string>) {
      const startedMs = now();
      let result: SpawnSyncReturns<string> | undefined;
      let failure: unknown;
      try {
        result = execute();
        return result;
      } catch (error) {
        failure = error;
        throw error;
      } finally {
        gitCalls.push({
          argv: args.join(' ').slice(0, 300),
          elapsedMs: now() - startedMs,
          status: result?.status ?? null,
          signal: result?.signal ?? null,
          error:
            result?.error?.message.slice(0, 300) ??
            (failure === undefined ? null : String(failure).slice(0, 300)),
        });
      }
    },
    report() {
      const endedMs = now();
      const elapsedMs = endedMs - startedMs;
      if (elapsedMs <= 5_000) return null;
      // Include an unfinished phase when the await/assertion fails; do not add a timer.
      const current = phase
        ? [
            phaseReport(
              phase,
              endedMs,
              observations.cpuUsage(),
              observations.eventLoopUtilization(),
              observations.linuxPressure?.()
            ),
          ]
        : [];
      return {
        elapsedMs,
        context,
        phases: [...phases, ...current],
        syncCallCount,
        syncElapsedMs,
        slowSyncCalls: [...slowSyncCalls],
        gitCallCount: gitCalls.length,
        gitElapsedMs: gitCalls.reduce((total, call) => total + call.elapsedMs, 0),
        slowestGitCalls: [...gitCalls].sort((a, b) => b.elapsedMs - a.elapsedMs).slice(0, 12),
      };
    },
  };
}

const roots: string[] = [];
let repositoryTemplates: string;
const fixtureRepositories = new Map<string, { root: string; previous: string; cut: string }>();
const inheritedCargoHome = process.env.CARGO_HOME;
const inheritedRustupHome = process.env.RUSTUP_HOME;
function privateCargoHome() {
  // The dependency-free workspace needs no registry and must not share other workers' locks.
  const home = mkdtempSync(join(tmpdir(), 'release-live-cargo-'));
  vi.stubEnv('CARGO_HOME', home);
  return {
    home,
    cleanup() {
      vi.unstubAllEnvs();
      rmSync(home, { recursive: true, force: true });
    },
  };
}
let caseCargoHome: ReturnType<typeof privateCargoHome>;
let diagnostics: ReturnType<typeof releaseCutDiagnostics>;
const fixtureWorkspaces = new Map<boolean, CargoWorkspace>();
beforeAll(async () => {
  repositoryTemplates = mkdtempSync(join(tmpdir(), 'release-live-repositories-'));
  const actual = await vi.importActual<typeof import('../../scripts/cargo-workspace.mjs')>(
    '../../scripts/cargo-workspace.mjs'
  );
  const cargoHome = privateCargoHome();
  try {
    // Lifecycle cases change Git/release state, never these two dependency-free Cargo graphs.
    for (const activated of [false, true]) {
      const root = mkdtempSync(join(tmpdir(), 'release-live-workspace-'));
      try {
        writeReleaseWorkspace(root, activated ? ['remote', 'page'] : []);
        fixtureWorkspaces.set(activated, actual.readCargoWorkspace(root));
      } finally {
        rmSync(root, { recursive: true, force: true });
      }
    }
  } finally {
    cargoHome.cleanup();
  }
}, 60_000);
afterAll(() => rmSync(repositoryTemplates, { recursive: true, force: true }));
beforeEach(() => {
  vi.mocked(readCargoWorkspace).mockReset();
  caseCargoHome = privateCargoHome();
  diagnostics = releaseCutDiagnostics(() => performance.now(), {
    loadavg: loadavg(),
    cpuCount: cpus().length,
    availableParallelism: availableParallelism(),
    workerId: process.env.VITEST_WORKER_ID ?? null,
    poolId: process.env.VITEST_POOL_ID ?? null,
    // The public test API has no pool-size getter; IDs and the static config are not a live count.
    workerCount: null,
  });
  syncProcessObserver.observe = (command, firstArg, execute) =>
    diagnostics.synchronous(command, firstArg, execute);
});
afterEach(({ task }) => {
  syncProcessObserver.observe = undefined;
  try {
    const report = diagnostics.report();
    if (report)
      console.error(
        'Release cut case diagnostics:',
        JSON.stringify({ test: task.name, ...report })
      );
  } catch {
    // A best-effort diagnostic must not replace the case failure or prevent its existing cleanup.
  } finally {
    try {
      caseCargoHome.cleanup();
    } finally {
      roots.splice(0).forEach((root) => rmSync(root, { recursive: true, force: true }));
    }
  }
});

describe('release cut private Cargo home', () => {
  it('sets an empty private home during the case without changing RUSTUP_HOME', () => {
    expect(process.env.CARGO_HOME).toBe(caseCargoHome.home);
    expect(process.env.CARGO_HOME).not.toBe(inheritedCargoHome);
    expect(readdirSync(caseCargoHome.home)).toEqual([]);
    expect(process.env.RUSTUP_HOME).toBe(inheritedRustupHome);
  });
  it('restores the inherited home and removes distinct empty homes between cases', () => {
    // Exercise the same hook lifetime without running Git, Cargo or a release case.
    const hookHome = caseCargoHome.home;
    caseCargoHome.cleanup();
    expect(process.env.CARGO_HOME).toBe(inheritedCargoHome);
    expect(existsSync(hookHome)).toBe(false);
    const homes: string[] = [];
    for (let i = 0; i < 2; i++) {
      const current = privateCargoHome();
      try {
        homes.push(current.home);
        expect(process.env.CARGO_HOME).toBe(current.home);
        expect(readdirSync(current.home)).toEqual([]);
        expect(process.env.RUSTUP_HOME).toBe(inheritedRustupHome);
      } finally {
        current.cleanup();
      }
      expect(process.env.CARGO_HOME).toBe(inheritedCargoHome);
      expect(existsSync(current.home)).toBe(false);
    }
    expect(new Set([hookHome, ...homes]).size).toBe(3);
  });
});

function fixture(activateExtensions = false, allProducts = false, releasableDriver = false) {
  const workspace = fixtureWorkspaces.get(activateExtensions);
  if (!workspace) throw new Error('Release lifecycle fixture workspace was not read.');
  vi.mocked(readCargoWorkspace).mockReturnValue(workspace);
  const root = mkdtempSync(join(tmpdir(), 'release-live-test-'));
  roots.push(root);
  const command = (args: string[]) => {
    const result = diagnostics.git(args, () =>
      spawnSync('git', args, { cwd: root, encoding: 'utf8', timeout: 10_000 })
    );
    if (result.status !== 0) throw new Error(result.stderr, { cause: { status: result.status } });
    return result.stdout.trimEnd();
  };
  const commit = (message: string) => {
    command(['add', '.']);
    command([
      '-c',
      'user.name=Release fixture',
      '-c',
      'user.email=fixture@example.test',
      '-c',
      'commit.gpgsign=false',
      'commit',
      '-m',
      `${message}\n\nCo-authored-by: Codex <codex@openai.com>`,
    ]);
    return command(['rev-parse', 'HEAD']);
  };
  const key = `${activateExtensions}:${allProducts}:${releasableDriver}`;
  let repository = fixtureRepositories.get(key);
  if (repository) {
    // Copy Git objects and refs too: no case shares mutable history or worktrees.
    cpSync(repository.root, root, { recursive: true });
  } else {
    command(['init', '-q', '-b', 'main']);
    mkdirSync(join(root, '.github'));
    mkdirSync(join(root, 'extensions/ops'), { recursive: true });
    writeFileSync(
      join(root, '.github/components.json'),
      JSON.stringify({
        components: {
          cli: { owns: ['.'], excludes: ['extensions'], package: 'tmt-cli' },
          ops: { owns: ['extensions/ops'], package: 'tmt-ops' },
          private: { owns: ['shared'], release: false, releaseConsumers: ['ops'] },
          'driver-herdr': { owns: ['driver'], package: 'tmt-driver-herdr', release: false },
        },
      })
    );
    const fixtureMap = () => command(['show', 'HEAD:.github/components.json']);
    writeReleaseWorkspace(root, allProducts ? ['driver-herdr'] : []);
    const previous = commit('chore: initial fixture');
    command(['tag', 'v5.0.0-alpha.48']);
    command(['tag', 'tmt-ops-v0.1.0-alpha.14']);
    const registry = JSON.parse(fixtureMap());
    registry.components.ops.requiresCliSha = previous;
    writeFileSync(join(root, '.github/components.json'), JSON.stringify(registry));
    if (activateExtensions) {
      for (const product of ['remote', 'page', ...(allProducts ? ['digest'] : [])]) {
        registry.components[`tmt-${product}`] = {
          package: `tmt-${product}`,
          owns: [`extensions/tmt-${product}`],
          bootstrapSha: previous,
          initialVersion: '0.1.0-alpha.1',
          requiresCliSha: previous,
        };
      }
      registry.components['colab-app'] = {
        owns: ['extensions/tmt-page/typescript/app'],
        release: false,
        releaseConsumers: ['tmt-page'],
      };
      registry.components['remote-client'] = {
        owns: ['extensions/tmt-remote/typescript/remote-client'],
        release: false,
        releaseConsumers: ['tmt-remote'],
      };
      if (allProducts) {
        const driver = registry.components['driver-herdr'];
        delete registry.components['driver-herdr'];
        registry.components['driver-herdr'] = {
          ...driver,
          release: true,
          bootstrapSha: previous,
          initialVersion: '0.1.0-alpha.1',
        };
      }
      writeFileSync(join(root, '.github/components.json'), JSON.stringify(registry));
      writeReleaseWorkspace(root, [
        'remote',
        'page',
        ...(allProducts ? ['digest', 'driver-herdr'] : []),
      ]);
    }
    if (releasableDriver) {
      mkdirSync(join(root, 'driver'), { recursive: true });
      writeFileSync(join(root, 'driver/feature.txt'), 'feature');
    }
    writeFileSync(join(root, 'cli.txt'), 'feature');
    writeFileSync(join(root, 'extensions/ops/feature.txt'), 'feature');
    const cut = commit('feat: shared feature');
    command(['update-ref', 'refs/remotes/origin/main', cut]);
    const template = mkdtempSync(join(repositoryTemplates, 'graph-'));
    cpSync(root, template, { recursive: true });
    repository = { root: template, previous, cut };
    fixtureRepositories.set(key, repository);
  }
  const { previous, cut } = repository;
  const releases: DraftRelease[] = ['v5.0.0-alpha.48', 'tmt-ops-v0.1.0-alpha.14'].map(
    (tag_name, index) => ({
      id: index + 1,
      tag_name,
      draft: false,
      target_commitish: previous,
      assets: [],
    })
  );
  const state: CutMetadata & { releases: DraftRelease[] } = {
    schema: 1,
    repository: 'pj-tmt/tmt',
    cut,
    draftVisibility: 'trusted',
    capturedAt: '2026-10-03T12:00:00Z',
    releases,
  };
  const client: CutClient = {
    main: vi.fn(() => cut),
    verified: vi.fn(([head]: string[]) => head),
    metadata: vi.fn(() => structuredClone(state)),
    release: vi.fn((id: number) => structuredClone(releases.find((release) => release.id === id)!)),
    tagged: vi.fn(() => false),
    draft: vi.fn(({ tag, cut, body }) => {
      const release = {
        id: releases.length + 1,
        draft: true,
        tag_name: tag,
        target_commitish: cut,
        body,
        assets: [],
      };
      releases.push(release);
      return structuredClone(release);
    }),
    dispatchColab: vi.fn(() => 902),
    dispatch: vi.fn(),
  };
  // Map the fixed repository support commit into this fixture's minimal Git graph.
  const git = vi.fn((args: string[]) =>
    args[0] === 'fetch'
      ? ''
      : command(args.map((arg) => (arg === DECLARATION_SUPPORT ? previous : arg)))
  );
  return { client, git, state, releases, cut, previous, commit, root, command };
}

it('reads the exact release-source ref through real Cargo metadata', async () => {
  const f = fixture(true);
  const actual = await vi.importActual<typeof import('../../scripts/cargo-workspace.mjs')>(
    '../../scripts/cargo-workspace.mjs'
  );
  vi.mocked(readCargoWorkspace).mockImplementation(actual.readCargoWorkspace);
  const source = readReleaseSourceAtRef(f.cut, { root: f.root, warm: true });
  expect(source.map).toEqual(
    parseComponentMap(f.command(['show', `${f.cut}:.github/components.json`]), {
      historical: true,
    })
  );
  expect(
    source.workspace.packages.map(({ name, version, manifest }) => [name, version, manifest]).sort()
  ).toEqual([
    ['tmt-cli', '5.0.0-dev', 'rust/crates/tmt-cli/Cargo.toml'],
    ['tmt-ops', '0.1.0-dev', 'extensions/ops/Cargo.toml'],
    ['tmt-page', '0.1.0-dev', 'extensions/tmt-page/rust/tmt-page/Cargo.toml'],
    ['tmt-remote', '0.1.0-dev', 'extensions/tmt-remote/rust/tmt-remote/Cargo.toml'],
  ]);
  expect(readCargoWorkspace).toHaveBeenCalledExactlyOnceWith(expect.any(String));
  // A real metadata read can encounter cold/contended I/O; lifecycle cases keep their 10 s budget.
}, 30_000);

const EARLIER_RUNS =
  'actions/workflows/page-browser.yml/runs?branch=main&event=workflow_dispatch&per_page=30';

const mainRun = (sha: string, more = {}) => ({
  id: 800,
  event: 'push',
  head_branch: 'main',
  head_sha: sha,
  path: MAIN_WORKFLOW,
  status: 'completed',
  conclusion: 'success',
  run_attempt: 1,
  html_url: 'https://github.test/runs/800',
  ...more,
});
const MAIN_JOBS = JSON.stringify({
  total_count: 1,
  jobs: [{ name: MAIN_FULL_JOB, conclusion: 'success' }],
});

function colabResponse(path: string, args: string[], cut: string) {
  if (path === greenMainRunsRoute) return JSON.stringify({ workflow_runs: [mainRun(cut)] });
  if (path === 'actions/runs/800/attempts/1/jobs?per_page=100') return MAIN_JOBS;
  if (path === EARLIER_RUNS) return JSON.stringify({ workflow_runs: [] });
  if (path === 'actions/workflows/page-browser.yml/dispatches') {
    expect(args).toContain('ref=main');
    expect(args).toContain(`inputs[release_cut]=${cut}`);
    expect(args.slice(-2)).toEqual(['-F', 'return_run_details=true']);
    expect(args[args.indexOf('--method') + 1]).toBe('POST');
    return JSON.stringify({ workflow_run_id: 902 });
  }
  if (path === 'actions/runs/902') {
    expect(args[args.indexOf('--method') + 1]).toBe('GET');
    return JSON.stringify({
      id: 902,
      head_branch: 'main',
      head_sha: cut,
      display_title: `Pages pinned release cut ${cut}`,
      event: 'workflow_dispatch',
      path: '.github/workflows/page-browser.yml',
    });
  }
}

// Fake REST preserves the real planner/Git/source fixtures; no release credentials or writes.
function cutTransport(
  f: ReturnType<typeof fixture>,
  onRequest?: (path: string, args: string[], options: { timeoutMs: number }) => void
) {
  return vi.fn((_command: string, args: string[], options: { timeoutMs: number }) => {
    const path = args[1].replace('repos/pj-tmt/tmt/', '');
    onRequest?.(path, args, options);
    const field = (name: string) =>
      args.find((arg) => arg.startsWith(`${name}=`))!.slice(name.length + 1);
    if (path === 'git/ref/heads/main') return JSON.stringify({ object: { sha: f.cut } });
    if (path.startsWith('releases?')) return `HTTP/2.0 200 OK\n\n${JSON.stringify(f.releases)}`;
    if (path.startsWith('git/matching-refs/tags/')) return '[]';
    if (path === 'releases')
      return JSON.stringify(
        f.client.draft({
          tag: field('tag_name'),
          cut: field('target_commitish'),
          body: field('body'),
          product: field('tag_name').startsWith('v') ? 'cli' : field('tag_name').split('-')[1],
        })
      );
    if (/^releases\/[0-9]+$/.test(path))
      return JSON.stringify(f.client.release(Number(path.split('/')[1])));
    const page = colabResponse(path, args, f.cut);
    if (page) return page;
    if (path === 'actions/workflows/native-release.yml/dispatches') {
      f.client.dispatch(field('inputs[product]'), field('inputs[tag]'));
      return '';
    }
    throw new Error(`Unexpected cut request: ${path}`);
  });
}

describe('#4098 bounded cut and dispatch uncertainty', () => {
  it.each([
    'zero',
    'multiple',
    'truncated',
    'tag',
    'event',
    'branch',
    'workflow',
    'before',
    'before-fractional',
    'after-finished-before-read',
    'after-read',
    'draft-id',
    'draft-tag',
    'draft-target',
    'draft-body',
    'duplicate-id',
  ])('accepts only complete, exact dispatch evidence: %s', (control) => {
    const cut = 'a'.repeat(40);
    const row = { product: 'cli', cut, status: 'proposed', tag: 'v5.0.0-alpha.99' };
    const startedAt = Date.parse('2026-10-20T10:00:00Z') + 500;
    const finishedAt = startedAt + 1000;
    const readAt = startedAt + 3250;
    const wholeSecond = (stamp: number) =>
      new Date(Math.floor(stamp / 1000) * 1000).toISOString().replace('.000Z', 'Z');
    const draft = {
      id: 17,
      draft: true,
      tag_name: row.tag,
      target_commitish: cut,
      body: 'exact body',
    };
    const run = {
      id: 101,
      event: 'workflow_dispatch',
      display_title: `Native release: ${row.tag}`,
      head_branch: 'main',
      path: '.github/workflows/native-release.yml',
      created_at: wholeSecond(startedAt),
      html_url: 'https://github.com/pj-tmt/tmt/actions/runs/101',
    };
    if (control === 'tag') run.display_title += '-wrong';
    if (control === 'event') run.event = 'push';
    if (control === 'branch') run.head_branch = 'other';
    if (control === 'workflow') run.path = '.github/workflows/other.yml';
    if (control === 'before') run.created_at = wholeSecond(startedAt - 1000);
    if (control === 'after-finished-before-read') run.created_at = wholeSecond(finishedAt + 1000);
    if (control === 'after-read') run.created_at = wholeSecond(readAt + 1000);
    if (control === 'draft-id') draft.id += 1;
    if (control === 'draft-tag') draft.tag_name += '-wrong';
    if (control === 'draft-target') draft.target_commitish = 'b'.repeat(40);
    if (control === 'draft-body') draft.body += '-wrong';
    const runs =
      control === 'zero'
        ? []
        : control === 'multiple'
          ? [run, { ...run, id: 102, html_url: 'https://github.com/pj-tmt/tmt/actions/runs/102' }]
          : control === 'duplicate-id'
            ? [run, run]
            : [run];
    const execute = vi.fn((_command: string, args: string[]) =>
      JSON.stringify(
        args[1].includes('/releases/')
          ? draft
          : { total_count: control === 'truncated' ? 101 : runs.length, workflow_runs: runs }
      )
    );
    const now = vi.spyOn(Date, 'now').mockReturnValue(readAt);
    try {
      const client = createCutClient(
        { repository: 'pj-tmt/tmt', token: 'fixture-token', ref: 'refs/heads/main' },
        execute
      );
      const reconcile = () =>
        client.reconcileDispatch!({ id: 17, row, body: 'exact body', startedAt });
      if (control === 'before-fractional' || control === 'after-finished-before-read') {
        expect(reconcile()).toEqual({
          runId: 101,
          runUrl: 'https://github.com/pj-tmt/tmt/actions/runs/101',
        });
        const route = execute.mock.calls[1][1][1];
        expect(new URL(`https://api.github.com/${route}`).searchParams.get('created')).toBe(
          '>=2026-10-20T10:00:00.000Z'
        );
      } else expect(reconcile).toThrow();
      expect(
        execute.mock.calls.every(([, args]) => args[args.indexOf('--method') + 1] === 'GET')
      ).toBe(true);
      expect(execute.mock.calls.length).toBeLessThanOrEqual(2);
      expect(
        cutExitCode({
          actions: [{ product: 'cli', status: 'dispatch-uncertain', reconciled: false }],
        })
      ).toBe(1);
    } finally {
      now.mockRestore();
    }
  });

  it('reserves only three reconciliation reads and never exceeds 180 total calls', () => {
    const cut = 'a'.repeat(40);
    const row = { product: 'cli', cut, status: 'proposed', tag: 'v5.0.0-alpha.99' };
    const stamp = Date.parse('2026-10-20T10:00:00Z');
    const input = { id: 17, row, body: 'exact', startedAt: stamp };
    const execute = vi.fn((_command: string, args: string[]) => {
      if (args[1].includes('/git/ref/')) return JSON.stringify({ object: { sha: cut } });
      if (args[1].includes('/releases/'))
        return JSON.stringify({
          id: 17,
          draft: true,
          tag_name: row.tag,
          target_commitish: cut,
          body: 'exact',
        });
      return JSON.stringify({
        total_count: 1,
        workflow_runs: [
          {
            id: 101,
            event: 'workflow_dispatch',
            head_branch: 'main',
            path: '.github/workflows/native-release.yml',
            display_title: `Native release: ${row.tag}`,
            created_at: new Date(stamp).toISOString().replace('.000Z', 'Z'),
            html_url: 'https://github.com/pj-tmt/tmt/actions/runs/101',
          },
        ],
      });
    });
    const client = createCutClient(
      { repository: 'pj-tmt/tmt', token: 'fixture-token', ref: 'refs/heads/main' },
      execute
    );
    for (let i = 0; i < 177; i++) client.main();
    expect(() => client.main()).toThrow('normal; 177/180');
    expect(client.reconcileDispatch!(input)).toMatchObject({ runId: 101 });
    expect(() => client.reconcileDispatch!(input)).toThrow('reconciliation; 180/180');
    expect(execute).toHaveBeenCalledTimes(180);
  });

  it('keeps the final 30 seconds read-only and closes the shared deadline', () => {
    const base = Date.now();
    let clock = base;
    const now = vi.spyOn(Date, 'now').mockImplementation(() => clock);
    const execute = vi.fn(() => JSON.stringify({ object: { sha: 'a'.repeat(40) } }));
    try {
      const client = createCutClient(
        { repository: 'pj-tmt/tmt', token: 'fixture-token', ref: 'refs/heads/main' },
        execute
      );
      clock = base + 330000;
      expect(() => client.main()).toThrow('normal');
      clock = base + 360000;
      expect(() =>
        client.reconcileDispatch!({
          id: 1,
          row: { product: 'cli', status: 'proposed', cut: 'a'.repeat(40), tag: 'v5.0.0-alpha.99' },
          body: 'exact',
          startedAt: base,
        })
      ).toThrow('reconciliation');
      expect(execute).not.toHaveBeenCalled();
    } finally {
      now.mockRestore();
    }
  });

  it('preserves full extension declarations and emits every row outcome with command timings', async () => {
    const f = fixture(true);
    const actual = await vi.importActual<typeof import('../../scripts/cargo-workspace.mjs')>(
      '../../scripts/cargo-workspace.mjs'
    );
    vi.mocked(readCargoWorkspace).mockImplementation(actual.readCargoWorkspace);
    const { map, workspace } = readReleaseSourceAtRef(f.cut, { root: f.root });
    const full = await planReleaseCuts({
      metadata: f.state,
      map,
      workspace,
      git: f.git,
      date: '2026-10-03',
    });
    for (const row of full.components)
      expect(
        await planReleaseCuts({
          metadata: f.state,
          map,
          workspace,
          git: f.git,
          date: '2026-10-03',
          product: row.product,
        })
      ).toEqual({ ...full, components: [row] });
    expect(full.components.find((row) => row.product === 'remote')?.declaration).toBeTruthy();
    const events: Record<string, unknown>[] = [];
    vi.mocked(f.client.dispatch).mockImplementationOnce(() => {
      throw new Error('known HTTP rejection');
    });
    const result = await runReleaseCuts({
      ...f,
      live: true,
      observe: (entry) => events.push(entry),
    });
    expect(cutExitCode(result)).toBe(1);
    const outcomes = events.filter((entry) => entry.kind === 'row');
    expect(outcomes).toHaveLength(result.actions.length);
    expect(outcomes[0]).toMatchObject({
      status: 'failed',
      stage: 'dispatch',
      reason: 'known HTTP rejection',
    });
    expect(
      events.some((entry) => entry.kind === 'git' && typeof entry.elapsedMs === 'number')
    ).toBe(true);
    expect(
      events.some(
        (entry) =>
          entry.kind === 'source-command' &&
          entry.program === 'cargo' &&
          entry.operation === 'metadata'
      )
    ).toBe(true);
    expect(events.some((entry) => entry.kind === 'phase' && entry.stage === 'initial-plan')).toBe(
      true
    );
    expect(JSON.stringify(events)).not.toContain('GH_TOKEN');
  });

  it('finishes six proposed rows at 67 + 5x5.6 + 6x28 seconds inside one deadline/request cap', async () => {
    const f = fixture(true, true, true);
    const actual = await vi.importActual<typeof import('../../scripts/cargo-workspace.mjs')>(
      '../../scripts/cargo-workspace.mjs'
    );
    vi.mocked(readCargoWorkspace).mockReturnValue(actual.readCargoWorkspace(f.root));
    let clock = Date.parse('2026-10-20T10:00:00Z');
    const started = clock;
    const now = vi.spyOn(Date, 'now').mockImplementation(() => clock);
    try {
      const execute = cutTransport(f, (path, _args, options) => {
        if (path === 'git/ref/heads/main' || path.startsWith('releases?')) return;
        const cost = 5600; // Five independently sub-10-second REST calls per row.
        clock += Math.min(cost, options.timeoutMs);
        if (options.timeoutMs < cost) throw new Error('spawnSync gh ETIMEDOUT');
      });
      const client = createCutClient(
        { repository: 'pj-tmt/tmt', token: 'fixture-token', ref: 'refs/heads/main' },
        execute
      );
      const git = (args: string[]) => {
        if (args[0] === 'fetch') clock += 67000;
        return f.git(args);
      };
      const result = await runReleaseCuts({ ...f, client, git, live: true });
      expect(
        result.actions.filter((row) => row.status === 'failed').map((row) => row.reason)
      ).toEqual([]);
      expect(result.actions.map((row) => row.status)).toEqual(Array(6).fill('created'));
      expect(clock - started).toBe(263000);
      expect(execute).toHaveBeenCalledTimes(1 + 2 + 3 + 3 + 6 * 5);
      expect(execute.mock.calls.length).toBeLessThanOrEqual(180);
      expect(f.client.draft).toHaveBeenCalledTimes(6);
      expect(f.client.dispatch).toHaveBeenCalledTimes(6);
      expect(
        f.git.mock.calls.filter(([args]) => args[0] === 'tag' && args[1] === '--list')
      ).toHaveLength(12);
      expect(cutExitCode(result)).toBe(0);
    } finally {
      now.mockRestore();
    }
  });

  it.each([403, 429])(
    'keeps a known HTTP %i rejection failed without read-back or retry',
    async (status) => {
      const f = fixture();
      const reconcile = vi.fn();
      f.client.reconcileDispatch = reconcile;
      vi.mocked(f.client.dispatch).mockImplementationOnce(() => {
        throw new Error(`gh: rejected (HTTP ${status})`);
      });
      const result = await runReleaseCuts({ ...f, live: true });
      expect(result.actions[0]).toMatchObject({
        status: 'failed',
        reason: `gh: rejected (HTTP ${status})`,
      });
      expect(result.actions[1].status).toBe('created');
      expect(cutExitCode(result)).toBe(1);
      expect(reconcile).not.toHaveBeenCalled();
      expect(f.client.dispatch).toHaveBeenCalledTimes(2);
    }
  );

  it.each([
    'spawnSync gh ETIMEDOUT',
    'gh: Internal Server Error (HTTP 500)',
    'gh: Bad Gateway (HTTP 502)',
    'gh: Service Unavailable (HTTP 503)',
    'gh: Gateway Timeout (HTTP 504)',
    'gh: unexpected end of JSON input',
  ])('reads back a successful dispatch after %s without another POST', async (dispatchError) => {
    const f = fixture();
    let clock = Date.parse('2026-10-20T10:00:00Z');
    const now = vi.spyOn(Date, 'now').mockImplementation(() => clock);
    const runs: Record<string, unknown>[] = [];
    const transport = cutTransport(f);
    const execute = vi.fn((command: string, args: string[], options: { timeoutMs: number }) => {
      const path = args[1].replace('repos/pj-tmt/tmt/', '');
      if (path.startsWith('actions/workflows/native-release.yml/runs?'))
        return JSON.stringify({ total_count: runs.length, workflow_runs: runs });
      const result = transport(command, args, options);
      if (path === 'actions/workflows/native-release.yml/dispatches' && runs.length === 0) {
        const tag = args
          .find((arg) => arg.startsWith('inputs[tag]='))!
          .slice('inputs[tag]='.length);
        runs.push({
          id: 101,
          event: 'workflow_dispatch',
          display_title: `Native release: ${tag}`,
          head_branch: 'main',
          path: '.github/workflows/native-release.yml',
          created_at: new Date(Math.floor(clock / 1000) * 1000).toISOString().replace('.000Z', 'Z'),
          html_url: 'https://github.com/pj-tmt/tmt/actions/runs/101',
        });
        clock += 1000;
        throw new Error(dispatchError);
      }
      return result;
    });
    try {
      const client = createCutClient(
        { repository: 'pj-tmt/tmt', token: 'fixture-token', ref: 'refs/heads/main' },
        execute
      );
      const result = await runReleaseCuts({ ...f, client, live: true });
      expect(result.actions[0]).toMatchObject({
        status: 'dispatch-uncertain',
        reconciled: true,
        runId: 101,
      });
      expect(result.actions[1].status).toBe('created');
      expect(cutExitCode(result)).toBe(0);
      expect(f.client.draft).toHaveBeenCalledTimes(2);
      expect(f.client.dispatch).toHaveBeenCalledTimes(2);
      expect(f.client.release).toHaveBeenCalledTimes(3);
    } finally {
      now.mockRestore();
    }
  });
});

describe('live release cut lifecycle', () => {
  it('peels annotated releases and refuses missing or non-commit published tags', () => {
    const f = fixture();
    const tag = 'v5.0.0-alpha.999';
    const git = vi.fn(f.command);
    const history = () =>
      releaseCutHistory({
        product: 'cli',
        releases: [{ tag_name: tag, draft: false, target_commitish: f.cut }],
        cut: f.cut,
        git,
      });
    const peel = ['rev-parse', '--verify', `refs/tags/${tag}^{commit}`];
    expect(history).toThrow();
    expect(git).toHaveBeenLastCalledWith(peel);
    f.command([
      '-c',
      'user.name=Release fixture',
      '-c',
      'user.email=fixture@example.test',
      'tag',
      '-a',
      '--no-sign',
      '-m',
      'release',
      tag,
      f.previous,
    ]);
    git.mockClear();
    expect(history().previous).toEqual({ tag, sha: f.previous });
    expect(git).toHaveBeenCalledWith(peel);
    f.command(['update-ref', `refs/tags/${tag}`, 'HEAD^{tree}']);
    expect(history).toThrow();
    expect(git).toHaveBeenLastCalledWith(peel);
  });

  it.each([695, 3000])(
    'uses one P+2 catalogue with %i records for four proposed products',
    async (count) => {
      const f = fixture(true);
      while (f.releases.length < count)
        f.releases.push({
          id: 100000 + f.releases.length,
          tag_name: `history-${f.releases.length}`,
          draft: false,
          target_commitish: f.previous,
          assets: [],
        });
      const execute = vi.fn((_command: string, args: string[]) => {
        const path = args[1].replace('repos/pj-tmt/tmt/', '');
        const field = (name: string) =>
          args.find((arg) => arg.startsWith(`${name}=`))!.slice(name.length + 1);
        if (path === 'git/ref/heads/main') return JSON.stringify({ object: { sha: f.cut } });
        if (path.startsWith('releases?')) {
          const page = Number(new URL(`https://fixture.invalid/${path}`).searchParams.get('page'));
          const pages = Math.ceil(f.releases.length / 100);
          return `HTTP/2.0 200 OK\nLink: <https://api.github.com/repos/pj-tmt/tmt/releases?per_page=100&page=${pages}>; rel="last"\n\n${JSON.stringify(f.releases.slice((page - 1) * 100, page * 100))}`;
        }
        if (path.startsWith('git/matching-refs/tags/')) return '[]';
        if (path === 'releases')
          return JSON.stringify(
            f.client.draft({
              tag: field('tag_name'),
              cut: field('target_commitish'),
              body: field('body'),
              product: field('tag_name').startsWith('v') ? 'cli' : field('tag_name').split('-')[1],
            })
          );
        if (new RegExp('^releases/[0-9]+$').test(path))
          return JSON.stringify(f.client.release(Number(path.split('/')[1])));
        const page = colabResponse(path, args, f.cut);
        if (page) return page;
        if (path === 'actions/workflows/native-release.yml/dispatches') {
          f.client.dispatch(field('inputs[product]'), field('inputs[tag]'));
          return '';
        }
        throw new Error(`Unexpected cut request: ${path}`);
      });
      const client = createCutClient(
        { repository: 'pj-tmt/tmt', token: 'fixture-token', ref: 'refs/heads/main' },
        execute
      );
      const metadata = vi.spyOn(client, 'metadata');
      const result = await runReleaseCuts({ ...f, client, live: true });
      expect(result.actions.map((row) => row.status)).toEqual([
        'created',
        'created',
        'created',
        'created',
      ]);
      expect(metadata).toHaveBeenCalledTimes(1);
      const catalogueGets = Math.ceil(count / 100) + 2;
      expect(execute.mock.calls.filter(([, args]) => args[1].includes('/releases?'))).toHaveLength(
        catalogueGets
      );
      expect(execute).toHaveBeenCalledTimes(catalogueGets + 1 + 2 + 3 + 4 * 5);
      expect(f.client.release).toHaveBeenCalledTimes(4);
      expect(f.client.dispatch).toHaveBeenCalledTimes(4);
    }
  );

  it('keeps deferred tooling and drafts on the same checkout when main advances', async () => {
    const f = fixture();
    writeFileSync(join(f.root, '.github/components.json'), 'newer producer schema');
    const later = f.commit('feat: new producer');
    f.command(['update-ref', 'refs/remotes/origin/main', later]);
    f.command(['checkout', '--detach', f.cut]);
    vi.mocked(f.client.main).mockReturnValue(later);
    const result = await runReleaseCuts({ ...f, live: true, deferred: true });
    expect(f.client.main).not.toHaveBeenCalled();
    expect(result.cut).toBe(f.cut);
    expect(f.client.draft).toHaveBeenCalled();
    for (const [draft] of vi.mocked(f.client.draft).mock.calls) {
      expect(draft.cut).toBe(f.cut);
    }
  });

  it('exits without drafting when a deferred live cut finds main unchanged', async () => {
    const f = fixture();
    f.command(['checkout', '--detach', f.previous]);
    f.state.cut = f.previous;
    const result = await runReleaseCuts({ ...f, live: true, deferred: true });
    expect(result.cut).toBe(f.previous);
    expect(result.actions.map(({ status }) => status)).toEqual(['already-cut', 'already-cut']);
    expect(cutExitCode(result)).toBe(0);
    expect(f.client.dispatchColab).not.toHaveBeenCalled();
    expect(f.client.draft).not.toHaveBeenCalled();
    expect(f.client.dispatch).not.toHaveBeenCalled();
  });

  it('captures one snapshot for every row and retains exact post-create verification', async () => {
    const f = fixture(true);
    const captured = structuredClone(f.state);
    vi.mocked(f.client.metadata)
      .mockImplementationOnce(() => captured)
      .mockImplementation(() => {
        throw new Error('Second catalogue read');
      });
    const result = await runReleaseCuts({ ...f, live: true });
    expect(result.actions.map((row) => row.status)).toEqual([
      'created',
      'created',
      'created',
      'created',
    ]);
    expect(f.client.metadata).toHaveBeenCalledTimes(1);
    expect(f.client.release).toHaveBeenCalledTimes(4);
    expect(f.client.dispatch).toHaveBeenCalledTimes(4);
    expect(captured.releases).toEqual(f.releases); // Returned creations advance the captured allocation view.
  });

  it('preserves an old held tagless high-version reservation from the one complete snapshot', async () => {
    const f = fixture();
    f.releases.push({
      id: 999,
      tag_name: 'v5.0.0-alpha.900',
      draft: true,
      target_commitish: f.previous,
      assets: [{ name: 'publication-held.json' }],
    });
    const held = structuredClone(f.releases.at(-1));
    const result = await runReleaseCuts({ ...f, live: true });
    expect(result.actions[0]).toMatchObject({ status: 'created', tag: 'v5.0.0-alpha.901' });
    expect(f.releases.find((release) => release.id === 999)).toEqual(held);
    expect(f.client.metadata).toHaveBeenCalledTimes(1);
    expect(f.command(['tag', '--list', 'v5.0.0-alpha.900'])).toBe('');
  });

  it('bounds catalogue reads and REST work for five proposed products and a sixth unchanged row', async () => {
    const f = fixture(true, true);
    const actual = await vi.importActual<typeof import('../../scripts/cargo-workspace.mjs')>(
      '../../scripts/cargo-workspace.mjs'
    );
    vi.mocked(readCargoWorkspace).mockReturnValue(actual.readCargoWorkspace(f.root));
    // One nine-page catalogue; returned allocations do not trigger another catalogue read.
    while (f.releases.length < 900)
      f.releases.push({
        id: 1000 + f.releases.length,
        draft: false,
        tag_name: `history-${f.releases.length}`,
        target_commitish: f.previous,
        assets: [],
      });
    const execute = vi.fn((_executable: string, args: string[]) => {
      const path = args[1].replace('repos/pj-tmt/tmt/', '');
      const method = args[args.indexOf('--method') + 1];
      const field = (name: string) =>
        args.find((arg) => arg.startsWith(`${name}=`))!.slice(name.length + 1);
      if (path === 'git/ref/heads/main') return JSON.stringify({ object: { sha: f.cut } });
      if (path.startsWith('releases?')) {
        const page = Number(new URL(`https://fixture.invalid/${path}`).searchParams.get('page'));
        const lastPage = Math.ceil(f.releases.length / 100);
        return `HTTP/2.0 200 OK\nLink: <https://api.github.com/repos/pj-tmt/tmt/releases?per_page=100&page=${lastPage}>; rel="last"\n\n${JSON.stringify(f.releases.slice((page - 1) * 100, page * 100))}`;
      }
      if (path.startsWith('git/matching-refs/tags/')) return '[]';
      if (path === 'releases' && method === 'POST') {
        const tag = field('tag_name');
        return JSON.stringify(
          f.client.draft({
            tag,
            cut: field('target_commitish'),
            body: field('body'),
            product: productOfTag(tag)!,
          })
        );
      }
      if (/^releases\/\d+$/.test(path))
        return JSON.stringify(f.client.release(Number(path.split('/')[1])));
      const page = colabResponse(path, args, f.cut);
      if (page) return page;
      if (path === 'actions/workflows/native-release.yml/dispatches') {
        f.client.dispatch(field('inputs[product]'), field('inputs[tag]'));
        return '';
      }
      throw new Error(`Unexpected cut REST call: ${path}`);
    });
    const client = createCutClient(
      { repository: 'pj-tmt/tmt', token: 'fixture-token', ref: 'refs/heads/main' },
      execute
    );
    const metadata = vi.spyOn(client, 'metadata');
    const result = await runReleaseCuts({ ...f, client, live: true });
    expect(result.components).toHaveLength(6);
    expect(result.actions.map((row) => [row.product, row.status])).toEqual([
      ['cli', 'created'],
      ['ops', 'created'],
      ['remote', 'created'],
      ['page', 'created'],
      ['digest', 'created'],
      ['driver-herdr', 'no-releasable-commits'],
    ]);
    expect(f.client.draft).toHaveBeenCalledTimes(5);
    expect(f.client.dispatch).toHaveBeenCalledTimes(5);
    expect(metadata).toHaveBeenCalledTimes(1); // One initial snapshot for all proposed rows.
    expect(execute.mock.calls.filter(([, args]) => args[1].includes('/releases?'))).toHaveLength(
      11
    );
    expect(execute).toHaveBeenCalledTimes(42);
    expect(execute.mock.calls.length).toBeLessThan(180);
    expect(f.git.mock.calls.filter(([args]) => args[0] === 'for-each-ref')).toHaveLength(5);
    expect(
      f.git.mock.calls.filter(([args]) => args[0] === 'tag' && args[1] === '--contains')
    ).toHaveLength(10);
  });

  it('automatically allocates both approved first alphas using prefixed component identities', async () => {
    diagnostics.phase('fixture');
    const f = fixture(true);
    diagnostics.phase('coordinator');
    const result = await runReleaseCuts({ ...f, live: true });
    diagnostics.phase('assertions');
    for (const product of ['remote', 'page']) {
      expect(result.actions).toContainEqual({
        product,
        status: 'created',
        tag: `tmt-${product}-v0.1.0-alpha.1`,
        cut: f.cut,
      });
      expect(f.client.dispatch).toHaveBeenCalledWith(product, `tmt-${product}-v0.1.0-alpha.1`);
    }
    expect(
      result.components
        .filter((row) => ['remote', 'page'].includes(row.product))
        .every((row) => row.previous === f.previous)
    ).toBe(true);
    expect(f.command(['tag', '--list', 'tmt-remote-v*'])).toBe('');
    expect(f.command(['tag', '--list', 'tmt-page-v*'])).toBe('');
  });
  it.each([
    'unpublished registration',
    'unknown registration',
    'missing draft commit',
    'published registration',
  ])('isolates the first Pages cut with %s', async (scenario) => {
    const f = fixture(true, true, true);
    const actual = await vi.importActual<typeof import('../../scripts/cargo-workspace.mjs')>(
      '../../scripts/cargo-workspace.mjs'
    );
    vi.mocked(readCargoWorkspace).mockReturnValue(actual.readCargoWorkspace(f.root));
    const missing = '0'.repeat(40);
    const registry = JSON.parse(f.command(['show', 'HEAD:.github/components.json']));
    const page = registry.components['tmt-page'];
    delete page.bootstrapSha;
    delete page.initialVersion;
    page.predecessor = 'colab';
    page.requiresCliSha = scenario === 'unknown registration' ? missing : f.cut;
    const legacy = 'tmt-colab-v0.1.0-alpha.809';
    const next = 'tmt-page-v0.1.0-alpha.810';
    f.command(['tag', legacy, f.previous]);
    f.releases.push({ id: 3, tag_name: legacy, draft: false, target_commitish: f.previous });
    // Page declarations use tag --contains. A tagless draft also exercises the
    // planner's merge-base path for an object absent from a clean checkout.
    if (scenario === 'missing draft commit')
      f.releases.push({ id: 4, tag_name: next, draft: true, target_commitish: missing });
    const published = scenario === 'published registration';
    if (published) {
      const tag = 'v5.0.0-alpha.49';
      f.command(['tag', tag, f.cut]);
      f.releases.push({ id: 4, tag_name: tag, draft: false, target_commitish: f.cut });
    }
    writeFileSync(join(f.root, '.github/components.json'), JSON.stringify(registry));
    const cut = f.commit('feat: register the page successor');
    f.command(['update-ref', 'refs/remotes/origin/main', cut]);
    vi.mocked(f.client.main).mockReturnValue(cut);
    f.state.cut = cut;
    const result = await runReleaseCuts({ ...f, live: true });
    expect(cutExitCode(result)).toBe(0);
    const expected = [
      ['cli', published ? 'v5.0.0-alpha.50' : 'v5.0.0-alpha.49'],
      ['ops', 'tmt-ops-v0.1.0-alpha.15'],
      ['remote', 'tmt-remote-v0.1.0-alpha.1'],
      ['digest', 'tmt-digest-v0.1.0-alpha.1'],
      ['driver-herdr', 'tmt-driver-herdr-v0.1.0-alpha.1'],
    ];
    if (published) expected.push(['page', next]);
    for (const [product, tag] of expected) {
      expect(result.actions).toContainEqual({ product, status: 'created', tag, cut });
      expect(f.client.dispatch).toHaveBeenCalledWith(product, tag);
      expect(f.releases).toContainEqual(
        expect.objectContaining({ tag_name: tag, target_commitish: cut, draft: true })
      );
    }
    expect(f.client.draft).toHaveBeenCalledTimes(expected.length);
    expect(f.client.dispatch).toHaveBeenCalledTimes(expected.length);
    if (published) {
      expect(result.components.find((row) => row.product === 'page')).toMatchObject({
        previousTag: legacy,
        tag: next,
        declaration: { cli: { sha: f.cut } },
      });
      return;
    }
    expect(result.actions).toContainEqual({
      product: 'page',
      status: 'blocked',
      reason: expect.stringContaining(
        scenario === 'unpublished registration' ? 'minimum-cli-unpublished' : missing
      ),
    });
    expect(f.client.draft).not.toHaveBeenCalledWith(expect.objectContaining({ product: 'page' }));
    expect(f.client.dispatch).not.toHaveBeenCalledWith('page', expect.anything());
    if (scenario === 'unknown registration')
      expect(f.git).toHaveBeenCalledWith(['tag', '--contains', missing, '--list', 'v*']);
    if (scenario === 'missing draft commit') {
      const index = f.git.mock.calls.findIndex(
        ([args]) => args[0] === 'merge-base' && args[2] === missing
      );
      expect(f.git.mock.results[index]).toMatchObject({
        type: 'throw',
        value: { cause: { status: 128 } },
      });
    }
  });

  it('holds a first product cut until a published CLI contains its registration and declaration support', async () => {
    const f = fixture(true);
    const registry = JSON.parse(f.command(['show', 'HEAD:.github/components.json']));
    for (const product of ['remote', 'page'])
      registry.components[`tmt-${product}`].requiresCliSha = f.cut;
    writeFileSync(join(f.root, '.github/components.json'), JSON.stringify(registry));
    const later = f.commit('feat: require installed product registration');
    f.command(['update-ref', 'refs/remotes/origin/main', later]);
    vi.mocked(f.client.main).mockReturnValue(later);
    f.state.cut = later;
    const blocked = await runReleaseCuts({ ...f, live: true });
    expect(f.client.metadata).toHaveBeenCalledTimes(1); // Blocked and proposed rows share the captured snapshot.
    for (const [product, tag] of [
      ['cli', 'v5.0.0-alpha.49'],
      ['ops', 'tmt-ops-v0.1.0-alpha.15'],
    ]) {
      expect(blocked.actions).toContainEqual({ product, status: 'created', tag, cut: later });
      expect(f.client.dispatch).toHaveBeenCalledWith(product, tag);
    }
    expect(blocked.actions.some((action) => action.status === 'failed')).toBe(false);
    for (const product of ['remote', 'page'])
      expect(blocked.actions).toContainEqual({
        product,
        status: 'blocked',
        reason: expect.stringContaining('minimum-cli-unpublished'),
      });
    for (const product of ['remote', 'page']) {
      expect(f.client.dispatch).not.toHaveBeenCalledWith(product, expect.anything());
      expect(f.releases.some((release) => release.tag_name.startsWith(`tmt-${product}-v`))).toBe(
        false
      );
    }
    f.command(['tag', 'v5.0.0-alpha.49', f.cut]);
    f.releases.push({
      id: 99,
      tag_name: 'v5.0.0-alpha.49',
      draft: false,
      target_commitish: f.cut,
      assets: [],
    });
    const admitted = await runReleaseCuts({ ...f, live: true });
    for (const product of ['remote', 'page'])
      expect(admitted.actions).toContainEqual({
        product,
        status: 'created',
        tag: `tmt-${product}-v0.1.0-alpha.1`,
        cut: later,
      });
  });
  it.each(['remote', 'page'])(
    'selects %s explicitly and advances from its published first cut without reusing the seed',
    async (product) => {
      const f = fixture(true);
      const first = await runReleaseCuts({ ...f, live: true, product });
      const tag = `tmt-${product}-v0.1.0-alpha.1`;
      expect(first.actions).toEqual([{ product, status: 'created', tag, cut: f.cut }]);
      f.releases.find((release) => release.tag_name === tag)!.draft = false;
      f.command(['tag', tag]);
      writeFileSync(join(f.root, `extensions/tmt-${product}/feature.txt`), 'next feature');
      const later = f.commit('feat: product follow-up');
      f.command(['update-ref', 'refs/remotes/origin/main', later]);
      vi.mocked(f.client.main).mockReturnValue(later);
      f.state.cut = later;
      const next = await runReleaseCuts({ ...f, live: true, product });
      expect(next.actions).toEqual([
        { product, status: 'created', tag: `tmt-${product}-v0.1.0-alpha.2`, cut: later },
      ]);
      expect(next.components.find((row) => row.product === product)?.previousTag).toBe(tag);
    }
  );
  it('cuts exactly the owner-selected product and explicit version while keeping publication gates', async () => {
    const f = fixture();
    const result = await runReleaseCuts({
      ...f,
      live: true,
      product: 'cli',
      version: '5.1.0-alpha.0',
    });
    expect(result.actions).toEqual([
      { product: 'cli', status: 'created', tag: 'v5.1.0-alpha.0', cut: f.cut },
    ]);
    expect(f.client.draft).toHaveBeenCalledTimes(1);
    expect(f.client.dispatch).toHaveBeenCalledExactlyOnceWith('cli', 'v5.1.0-alpha.0');
    expect(f.client.dispatchColab).toHaveBeenCalledExactlyOnceWith(f.cut, {
      componentSpecs: false,
    });
  });
  it('asks for the component specs when the cut has a non-alpha version', async () => {
    const f = fixture();
    await runReleaseCuts({ ...f, live: true, product: 'cli', version: '5.1.0' });
    expect(f.client.dispatchColab).toHaveBeenCalledExactlyOnceWith(f.cut, { componentSpecs: true });
  });
  it.each([
    ['in progress', { status: 'in_progress', conclusion: null }, true],
    ['green', {}, true],
    ['red', { conclusion: 'failure' }, false],
    ['green after too many reruns', { run_attempt: 3 }, false],
  ])(
    'reuses an earlier full run of the commit only while it can prove it (%s)',
    (_, fields, reused) => {
      const cut = 'a'.repeat(40);
      const calls: string[] = [];
      const earlier = {
        id: 500,
        head_branch: 'main',
        head_sha: cut,
        display_title: `Pages pinned release cut ${cut}`,
        event: 'workflow_dispatch',
        path: '.github/workflows/page-browser.yml',
        status: 'completed',
        conclusion: 'success',
        run_attempt: 1,
        ...fields,
      };
      const client = createCutClient(
        { repository: 'tmt-ninja/tmt', token: 'fixture-token', ref: 'refs/heads/main' },
        (_command: string, args: string[]) => {
          const route = args[1].replace('repos/tmt-ninja/tmt/', '');
          calls.push(route);
          return route === EARLIER_RUNS
            ? JSON.stringify({ workflow_runs: [earlier] })
            : colabResponse(route, args, cut)!;
        }
      );
      expect(client.dispatchColab(cut)).toBe(reused ? 500 : 902);
      expect(calls.some((route) => route.endsWith('/dispatches'))).toBe(!reused);
      // Component specs are not part of an earlier full run, so such a cut always runs its own.
      calls.length = 0;
      expect(client.dispatchColab(cut, { componentSpecs: true })).toBe(902);
      expect(calls).not.toContain(EARLIER_RUNS);
    }
  );
  it.each([false, true])('sends component_specs only when asked (%s)', (componentSpecs) => {
    const cut = 'a'.repeat(40);
    let sent: string[] = [];
    const client = createCutClient(
      { repository: 'tmt-ninja/tmt', token: 'fixture-token', ref: 'refs/heads/main' },
      (_command: string, args: string[]) => {
        const route = args[1].replace('repos/tmt-ninja/tmt/', '');
        if (route.endsWith('/dispatches')) sent = args;
        return colabResponse(route, args, cut)!;
      }
    );
    expect(client.dispatchColab(cut, { componentSpecs })).toBe(902);
    expect(sent.includes('inputs[component_specs]=true')).toBe(componentSpecs);
  });
  it('refuses version selection without a product and selection of parked products before mutation', async () => {
    const f = fixture();
    await expect(runReleaseCuts({ ...f, live: true, version: '6.0.0' })).rejects.toThrow(
      'exactly one product'
    );
    await expect(
      runReleaseCuts({ ...f, live: true, product: 'driver-herdr', version: '1.0.0' })
    ).rejects.toThrow('unreleased');
    expect(f.client.dispatchColab).not.toHaveBeenCalled();
    expect(f.client.draft).not.toHaveBeenCalled();
    expect(f.client.dispatch).not.toHaveBeenCalled();
  });
  it('holds private-leaf and nested breaking changes for both released-root and additive consumer', () => {
    const f = fixture();
    mkdirSync(join(f.root, 'shared'));
    writeFileSync(join(f.root, 'shared/style.rs'), 'changed contract');
    const cut = f.commit(
      'chore: aggregate\n\nBEGIN_NESTED_COMMIT\nfeat(style)!: incompatible palette\nEND_NESTED_COMMIT'
    );
    const map = parseComponentMap(f.command(['show', `${cut}:.github/components.json`]));
    for (const product of ['cli', 'ops']) {
      const commits = releaseCommits({ from: f.previous, to: cut, product, map }, f.git);
      const result = checkMigration({
        files: [],
        counts: {},
        previous: { tag: 'previous', counts: {} },
        commits,
        alpha: true,
      });
      expect(result.ok).toBe(false);
      expect(result.reason).toContain(cut.slice(0, 8));
      expect(commits.find((c) => c.sha === cut)?.breaking).toBe(true);
      const control = checkMigration({
        files: [],
        counts: {},
        previous: { tag: 'previous', counts: {} },
        commits: commits.filter((c) => c.sha !== cut),
        alpha: true,
      });
      expect(control.ok).toBe(true);
    }
  });
  it.each(['display_title', 'head_sha'])(
    'rechecks an unsettled Pages %s without dispatching again',
    (field) => {
      const cut = 'a'.repeat(40);
      const calls: string[] = [];
      const execute = (_command: string, args: string[]) => {
        const route = args[1].replace('repos/tmt-ninja/tmt/', '');
        if (route === EARLIER_RUNS) return colabResponse(route, args, cut)!;
        calls.push(route);
        const response = colabResponse(route, args, cut);
        if (!response) throw new Error(`unexpected request ${route}`);
        return calls.length === 2
          ? JSON.stringify({ ...JSON.parse(response), [field]: '' })
          : response;
      };
      const wait = vi.spyOn(Atomics, 'wait').mockReturnValue('timed-out');
      try {
        const client = createCutClient(
          { repository: 'tmt-ninja/tmt', token: 'fixture-token', ref: 'refs/heads/main' },
          execute
        );
        expect(client.dispatchColab(cut)).toBe(902);
        expect(calls).toEqual([
          'actions/workflows/page-browser.yml/dispatches',
          'actions/runs/902',
          'actions/runs/902',
        ]);
      } finally {
        wait.mockRestore();
      }
    }
  );
  it('re-reads until the 15 s deadline, accepting a title that settles after the 3rd read (#8062)', () => {
    const cut = 'a'.repeat(40);
    let clock = 0;
    const now = vi.spyOn(Date, 'now').mockImplementation(() => clock);
    const delays: number[] = [];
    const wait = vi.spyOn(Atomics, 'wait').mockImplementation((_array, _index, _value, ms) => {
      delays.push(ms ?? 0);
      clock += ms ?? 0;
      return 'timed-out';
    });
    const stderr = vi.spyOn(process.stderr, 'write').mockReturnValue(true);
    const run = (settlesAfter: number) => {
      const calls: string[] = [];
      const client = createCutClient(
        { repository: 'tmt-ninja/tmt', token: 'fixture-token', ref: 'refs/heads/main' },
        (_command, args) => {
          const route = args[1].replace('repos/tmt-ninja/tmt/', '');
          if (route === EARLIER_RUNS) return colabResponse(route, args, cut)!;
          calls.push(route);
          const response = colabResponse(route, args, cut);
          if (!response) throw new Error(`unexpected request ${route}`);
          const reads = calls.length - 1;
          return route.endsWith('/dispatches') || reads > settlesAfter
            ? response
            : JSON.stringify({ ...JSON.parse(response), display_title: '' });
        }
      );
      return { calls, dispatch: () => client.dispatchColab(cut) };
    };
    try {
      const settled = run(3);
      expect(settled.dispatch()).toBe(902);
      expect(settled.calls.filter((route) => route.endsWith('/dispatches'))).toHaveLength(1);
      expect(settled.calls.filter((route) => route === 'actions/runs/902')).toHaveLength(4);
      expect(delays).toEqual([1_000, 2_000, 2_000]);
      // A run that never settles is refused with its mismatch, without sleeping past 15 s.
      clock = 0;
      delays.length = 0;
      const never = run(Infinity);
      expect(never.dispatch).toThrow(`Pages run 902 does not match main cut ${cut}.`);
      expect(never.calls.filter((route) => route.endsWith('/dispatches'))).toHaveLength(1);
      expect(delays).toEqual([1_000, 2_000, 2_000, 2_000, 2_000, 2_000, 2_000]);
      expect(never.calls.filter((route) => route === 'actions/runs/902')).toHaveLength(8);
    } finally {
      stderr.mockRestore();
      wait.mockRestore();
      now.mockRestore();
    }
  });
  it('bounds the Pages readback even if a late response matches', () => {
    const cut = 'a'.repeat(40);
    let clock = 0;
    const now = vi.spyOn(Date, 'now').mockImplementation(() => clock);
    const wait = vi.spyOn(Atomics, 'wait').mockImplementation((_array, _index, _value, ms) => {
      clock += ms ?? 0;
      return 'timed-out';
    });
    const limits: number[] = [];
    try {
      const client = createCutClient(
        { repository: 'tmt-ninja/tmt', token: 'fixture-token', ref: 'refs/heads/main' },
        (_command, args, options) => {
          const route = args[1].replace('repos/tmt-ninja/tmt/', '');
          const response = colabResponse(route, args, cut);
          if (!response) throw new Error(`unexpected request ${route}`);
          if (route === EARLIER_RUNS || route.endsWith('/dispatches')) return response;
          limits.push(options.timeoutMs);
          clock += options.timeoutMs;
          return limits.length === 1 ? '{}' : response;
        }
      );
      expect(() => client.dispatchColab(cut)).toThrow('readback deadline exceeded');
      expect(limits).toEqual([10_000, 4_000]);
    } finally {
      wait.mockRestore();
      now.mockRestore();
    }
  });
  it('pins the cut when main moves during dispatch', async () => {
    const f = fixture();
    const execute = vi.fn((_command: string, args: string[]) => {
      const route = args[1].replace('repos/tmt-ninja/tmt/', '');
      if (route === 'git/ref/heads/main') return JSON.stringify({ object: { sha: f.cut } });
      const result = colabResponse(route, args, f.cut);
      if (!result) throw new Error(`unexpected request ${route}`);
      if (route.endsWith('/dispatches')) return result;
      return JSON.stringify({ ...JSON.parse(result), head_sha: 'b'.repeat(40) });
    });
    f.client.dispatchColab = createCutClient(
      { repository: 'tmt-ninja/tmt', token: 'fixture-token', ref: 'refs/heads/main' },
      execute
    ).dispatchColab;
    const result = await runReleaseCuts({ ...f, live: true });
    expect(result.colabRunId).toBe(902);
    expect(f.client.draft).toHaveBeenCalledWith(expect.objectContaining({ cut: f.cut }));
    expect(execute.mock.calls.filter(([, args]) => args.includes('POST'))).toHaveLength(1);
    expect(
      execute.mock.calls.filter(([, args]) => args[1].endsWith('/actions/runs/902'))
    ).toHaveLength(1);
  });
  // The real client and planner over a fake REST transport. `previous` is the last cut commit.
  const verifiedClient = (f: ReturnType<typeof fixture>, runs: unknown[], jobs = MAIN_JOBS) => {
    const execute = vi.fn((_command: string, args: string[]) => {
      const route = args[1].replace('repos/tmt-ninja/tmt/', '');
      if (route === greenMainRunsRoute) return JSON.stringify({ workflow_runs: runs });
      if (/^actions\/runs\/\d+\/attempts\/\d+\/jobs\?per_page=100$/.test(route)) return jobs;
      throw new Error(`unexpected request ${route}`);
    });
    f.client.verified = createCutClient(
      { repository: 'tmt-ninja/tmt', token: 'fixture-token', ref: 'refs/heads/main' },
      execute
    ).verified;
    return execute;
  };
  it.each([
    ['missing', undefined],
    ['red', { conclusion: 'failure' }],
    ['cancelled', { conclusion: 'cancelled' }],
    ['running', { status: 'in_progress', conclusion: null }],
    ['another commit', { head_sha: 'c'.repeat(40) }],
    ['another workflow', { path: '.github/workflows/go.yml' }],
    ['pull request', { event: 'pull_request' }],
    ['merge group', { event: 'merge_group' }],
    ['dispatch', { event: 'workflow_dispatch' }],
    ['another branch', { head_branch: 'topic' }],
  ])('cuts nothing from a head whose own full run is not green: %s', async (_name, more) => {
    for (const older of [true, false]) {
      const f = fixture();
      verifiedClient(f, [
        ...(more ? [mainRun(f.cut, { id: 801, ...more })] : []),
        ...(older ? [mainRun(f.previous)] : []),
      ]);
      f.state.cut = f.previous;
      const result = await runReleaseCuts({ ...f, live: true });
      if (older) {
        // The newest verified commit is the last cut: no change, with the reason in every row.
        expect(result.cut).toBe(f.previous);
        expect(result.actions.map(({ status }) => status)).toEqual(['already-cut', 'already-cut']);
      } else {
        expect(result).toMatchObject({ mode: 'unverified', head: f.cut, cut: '', actions: [] });
        expect(result.reason).toContain('nothing is cut');
        expect(f.client.metadata).not.toHaveBeenCalled();
      }
      expect(cutExitCode(result)).toBe(0);
      expect(f.client.dispatchColab).not.toHaveBeenCalled();
      expect(f.client.draft).not.toHaveBeenCalled();
      expect(f.client.dispatch).not.toHaveBeenCalled();
    }
  });
  it.each([
    ['skipped', [{ name: MAIN_FULL_JOB, conclusion: 'skipped' }]],
    ['absent', [{ name: 'Code quality', conclusion: 'success' }]],
  ])('does not take a green run whose complete job is %s', async (_name, jobs) => {
    const f = fixture();
    verifiedClient(f, [mainRun(f.cut)], JSON.stringify({ total_count: 1, jobs }));
    expect((await runReleaseCuts({ ...f, live: true })).mode).toBe('unverified');
    expect(f.client.draft).not.toHaveBeenCalled();
  });
  it('cuts the newest commit with a green full run when the head has none', async () => {
    const f = fixture();
    writeFileSync(join(f.root, 'next'), 'newer main');
    const head = f.commit('feat: next push');
    f.command(['update-ref', 'refs/remotes/origin/main', head]);
    vi.mocked(f.client.main).mockReturnValue(head);
    const execute = verifiedClient(f, [mainRun(f.previous, { id: 700 }), mainRun(f.cut)]);
    const result = await runReleaseCuts({ ...f, live: true });
    expect(result).toMatchObject({ head, cut: f.cut, colabRunId: 902 });
    expect(result.actions.map(({ status }) => status)).toEqual(['created', 'created']);
    expect(f.client.dispatchColab).toHaveBeenCalledExactlyOnceWith(f.cut, {
      componentSpecs: false,
    });
    for (const [draft] of vi.mocked(f.client.draft).mock.calls) {
      expect(draft.cut).toBe(f.cut);
      expect(draft.body).not.toContain('next push');
    }
    expect(execute).toHaveBeenCalledTimes(2);
  });
  it('never raises a version from a commit behind the newest cut', async () => {
    const f = fixture();
    writeFileSync(join(f.root, 'next'), 'newer main');
    const head = f.commit('feat: next push');
    f.command(['update-ref', 'refs/remotes/origin/main', head]);
    vi.mocked(f.client.main).mockReturnValue(head);
    f.releases.push({
      id: 50,
      tag_name: 'v5.0.0-alpha.49',
      draft: true,
      target_commitish: head,
      assets: [],
    });
    verifiedClient(f, [mainRun(f.cut)]);
    const result = await runReleaseCuts({ ...f, live: true });
    expect(result.actions[0]).toMatchObject({ product: 'cli', status: 'not-newer' });
    expect(result.actions[0].reason).toContain(
      `v5.0.0-alpha.49 was cut from the newer commit ${head}`
    );
    // Another product with an older cut still advances.
    expect(result.actions[1]).toMatchObject({ product: 'ops', status: 'created' });
  });
  it.each(['no-id', 'wrong-sha', 'wrong-event', 'wrong-id', 'wrong-title'])(
    'refuses Pages dispatch %s before creating any draft',
    async (bad) => {
      const f = fixture();
      const execute = vi.fn((_command: string, args: string[]) => {
        const route = args[1].replace('repos/tmt-ninja/tmt/', '');
        const result = colabResponse(route, args, f.cut);
        if (!result) throw new Error(`unexpected request ${route}`);
        if (route === EARLIER_RUNS) return result;
        if (route.endsWith('/dispatches')) return bad === 'no-id' ? '' : result;
        const run = JSON.parse(result);
        if (bad === 'wrong-sha') run.display_title = `Pages pinned release cut ${'b'.repeat(40)}`;
        if (bad === 'wrong-event') run.event = 'push';
        if (bad === 'wrong-id') run.id = 901;
        if (bad === 'wrong-title') run.display_title = 'Pages browser';
        return JSON.stringify(run);
      });
      f.client.dispatchColab = createCutClient(
        { repository: 'tmt-ninja/tmt', token: 'fixture-token', ref: 'refs/heads/main' },
        execute
      ).dispatchColab;
      const wait = vi.spyOn(Atomics, 'wait').mockReturnValue('timed-out');
      try {
        await expect(runReleaseCuts({ ...f, live: true })).rejects.toThrow(/Pages/);
      } finally {
        wait.mockRestore();
      }
      // A mismatch is re-read until the readback deadline (8 reads, #8062), then refused.
      expect(
        execute.mock.calls.filter(([, args]) => args[1].endsWith('/actions/runs/902'))
      ).toHaveLength(bad === 'no-id' ? 0 : 8);
      expect(execute.mock.calls.filter(([, args]) => args.includes('POST'))).toHaveLength(1);
      expect(f.client.draft).not.toHaveBeenCalled();
      expect(f.client.dispatch).not.toHaveBeenCalled();
    }
  );
  it('creates exactly one tagless draft per released component at X, with exact cut notes, then dispatches', async () => {
    const f = fixture();
    const result = await runReleaseCuts({ ...f, live: true });
    expect(result.colabRunId).toBe(902);
    expect(f.client.dispatchColab).toHaveBeenCalledExactlyOnceWith(f.cut, {
      componentSpecs: false,
    });
    expect(vi.mocked(f.client.dispatchColab).mock.invocationCallOrder[0]).toBeLessThan(
      vi.mocked(f.client.draft).mock.invocationCallOrder[0]
    );
    expect(result.actions.map((a) => [a.product, a.status, a.tag])).toEqual([
      ['cli', 'created', 'v5.0.0-alpha.49'],
      ['ops', 'created', 'tmt-ops-v0.1.0-alpha.15'],
    ]);
    expect(f.client.draft).toHaveBeenCalledTimes(2);
    expect(f.client.dispatch).toHaveBeenNthCalledWith(1, 'cli', 'v5.0.0-alpha.49');
    expect(f.client.dispatch).toHaveBeenNthCalledWith(2, 'ops', 'tmt-ops-v0.1.0-alpha.15');
    for (const draft of f.releases.filter((r) => r.draft)) {
      expect(draft.target_commitish).toBe(f.cut);
      expect(draft.body).toContain(`Release cut: ${f.cut}`);
      expect([...draft.body!.matchAll(/\/commit\/([a-f0-9]{40})\)/g)].map((m) => m[1])).toEqual([
        f.cut,
      ]);
      expect(f.command(['tag', '--list', draft.tag_name])).toBe('');
    }
  });
  it('keeps the published ancestor range after an unpublished failed cut, with an independent tag', async () => {
    const f = fixture();
    await runReleaseCuts({ ...f, live: true });
    const failed = f.releases.find((release) => release.tag_name === 'v5.0.0-alpha.49')!;
    failed.assets = [{ name: 'verification-failed.json' }];
    writeFileSync(join(f.root, 'cli.txt'), 'later fix');
    const later = f.commit('fix: next independent cut');
    f.command(['update-ref', 'refs/remotes/origin/main', later]);
    f.state.cut = later;
    vi.mocked(f.client.main).mockReturnValue(later);
    const result = await runReleaseCuts({ ...f, live: true });
    expect(result.actions[0]).toMatchObject({
      status: 'created',
      tag: 'v5.0.0-alpha.50',
      cut: later,
    });
    const next = f.releases.find((release) => release.tag_name === 'v5.0.0-alpha.50')!;
    expect(
      [...next.body!.matchAll(/\/commit\/([a-f0-9]{40})/g)].map((match) => match[1]).sort()
    ).toEqual([later, f.cut].sort());
    expect(failed.draft).toBe(true);
    expect(failed.assets).toEqual([{ name: 'verification-failed.json' }]);
  });
  it('dry-run has no draft or dispatch mutation', async () => {
    const f = fixture();
    const result = await runReleaseCuts(f);
    expect(result.actions.map((a) => a.status)).toEqual(['would-create', 'would-create']);
    expect(f.client.dispatchColab).not.toHaveBeenCalled();
    expect(f.client.draft).not.toHaveBeenCalled();
    expect(f.client.dispatch).not.toHaveBeenCalled();
  });
  it.each(['failed', 'in-flight', 'published', 'held', 'page', 'channel', 'migration', 'unknown'])(
    '%s cut controls new-work eligibility after unrelated main movement',
    async (state) => {
      const f = fixture();
      await runReleaseCuts({ ...f, live: true });
      const previousCut = f.releases.find((release) => release.tag_name === 'v5.0.0-alpha.49')!;
      if (state === 'failed') previousCut.assets = [{ name: 'verification-failed.json' }];
      if (state === 'held') previousCut.assets = [{ name: 'publication-held.json' }];
      const owner = ['channel', 'migration', 'unknown'].includes(state);
      const replace = state === 'failed' || state === 'page';
      if (owner || state === 'page') {
        previousCut.assets = [
          { name: 'release-publication.json' },
          { name: 'publication-held.json' },
        ];
        previousCut.holdGate = state;
      }
      if (state === 'published') {
        previousCut.draft = false;
        f.command(['tag', previousCut.tag_name, f.cut]);
      }
      const unchanged = structuredClone(previousCut);
      vi.mocked(f.client.draft).mockClear();
      vi.mocked(f.client.dispatch).mockClear();
      writeFileSync(join(f.root, 'extensions/ops/feature.txt'), 'new Ops work');
      const later = f.commit('feat: Ops follow-up');
      f.command(['update-ref', 'refs/remotes/origin/main', later]);
      f.state.cut = later;
      vi.mocked(f.client.main).mockReturnValue(later);
      const result = await runReleaseCuts({ ...f, live: true });
      expect(result.actions.find((action) => action.product === 'ops')).toMatchObject({
        status: 'created',
        product: 'ops',
        tag: 'tmt-ops-v0.1.0-alpha.16',
      });
      expect(result.actions.find((action) => action.product === 'cli')).toMatchObject(
        replace
          ? { status: 'created', tag: 'v5.0.0-alpha.50', cut: later }
          : owner
            ? { status: 'blocked', reason: expect.stringContaining('owner review') }
            : { status: 'no-releasable-commits' }
      );
      if (replace) {
        const replacement = f.releases.find((release) => release.tag_name === 'v5.0.0-alpha.50')!;
        expect(
          [...replacement.body!.matchAll(/\/commit\/([a-f0-9]{40})/g)].map((m) => m[1])
        ).toEqual([f.cut]);
        expect(f.client.dispatch).toHaveBeenCalledWith('cli', replacement.tag_name);
      }
      expect(f.client.draft).toHaveBeenCalledTimes(replace ? 2 : 1);
      expect(f.client.dispatch).toHaveBeenCalledTimes(replace ? 2 : 1);
      expect(f.client.dispatch).toHaveBeenCalledWith('ops', 'tmt-ops-v0.1.0-alpha.16');
      expect(previousCut).toEqual(unchanged);
    }
  );
  it('never replaces a held draft at the same verified commit', async () => {
    const f = fixture();
    await runReleaseCuts({ ...f, live: true });
    const held = f.releases.find((release) => release.tag_name === 'v5.0.0-alpha.49')!;
    held.assets = [{ name: 'release-publication.json' }, { name: 'publication-held.json' }];
    held.holdGate = 'page';
    const unchanged = structuredClone(f.releases);
    vi.mocked(f.client.draft).mockClear();
    vi.mocked(f.client.dispatch).mockClear();
    vi.mocked(f.client.dispatchColab).mockClear();
    const result = await runReleaseCuts({ ...f, live: true });
    expect(result.actions[0]).toMatchObject({ product: 'cli', status: 'already-cut' });
    expect(f.client.draft).not.toHaveBeenCalled();
    expect(f.client.dispatch).not.toHaveBeenCalled();
    expect(f.client.dispatchColab).not.toHaveBeenCalled();
    expect(f.releases).toEqual(unchanged);
  });
  it('replaces a verification-failed cut at the same X with the next number, without retrying it', async () => {
    const f = fixture();
    await runReleaseCuts({ ...f, live: true });
    const failed = f.releases.find((release) => release.tag_name === 'v5.0.0-alpha.49')!;
    failed.assets = [{ name: 'verification-failed.json' }];
    const unchanged = structuredClone(failed);
    vi.mocked(f.client.draft).mockClear();
    vi.mocked(f.client.dispatch).mockClear();
    const result = await runReleaseCuts({ ...f, live: true });
    expect(result.actions).toEqual([
      { product: 'cli', status: 'created', tag: 'v5.0.0-alpha.50', cut: f.cut },
      { product: 'ops', status: 'already-cut', reason: expect.any(String) },
    ]);
    expect(f.client.draft).toHaveBeenCalledTimes(1);
    expect(f.client.dispatch).toHaveBeenCalledExactlyOnceWith('cli', 'v5.0.0-alpha.50');
    const replacement = f.releases.find((release) => release.tag_name === 'v5.0.0-alpha.50')!;
    expect(replacement.body).toBe(failed.body!.replaceAll('5.0.0-alpha.49', '5.0.0-alpha.50'));
    expect(failed).toEqual(unchanged);
    expect(f.command(['tag', '--list', replacement.tag_name])).toBe('');
  });
  it('does not allocate again for non-releasable changes after an unpublished cut', async () => {
    const f = fixture();
    await runReleaseCuts({ ...f, live: true });
    vi.mocked(f.client.dispatchColab).mockClear();
    vi.mocked(f.client.draft).mockClear();
    vi.mocked(f.client.dispatch).mockClear();
    writeFileSync(join(f.root, 'cli.txt'), 'internal cleanup');
    const later = f.commit('chore: internal cleanup');
    f.command(['update-ref', 'refs/remotes/origin/main', later]);
    f.state.cut = later;
    vi.mocked(f.client.main).mockReturnValue(later);
    const result = await runReleaseCuts({ ...f, live: true });
    expect(result.actions.map((action) => action.status)).toEqual([
      'no-releasable-commits',
      'no-releasable-commits',
    ]);
    expect(f.client.dispatchColab).not.toHaveBeenCalled();
    expect(f.client.draft).not.toHaveBeenCalled();
    expect(f.client.dispatch).not.toHaveBeenCalled();
  });
  it('keeps X and excludes later commits when main advances during acquisition', async () => {
    const f = fixture();
    writeFileSync(join(f.root, 'later.txt'), 'later');
    const later = f.commit('fix: later merge');
    f.command(['update-ref', 'refs/remotes/origin/main', later]);
    await runReleaseCuts({ ...f, live: true });
    const draft = f.releases.find((r) => r.draft)!;
    expect(draft.target_commitish).toBe(f.cut);
    expect(draft.body).not.toContain(later);
  });
  it('does not create a duplicate cut at the same X after an uncertain dispatch', async () => {
    const f = fixture();
    vi.mocked(f.client.dispatch).mockImplementationOnce(() => {
      throw new Error('uncertain dispatch');
    });
    const first = await runReleaseCuts({ ...f, live: true });
    expect(first.actions[0]).toMatchObject({ status: 'dispatch-uncertain', reconciled: false });
    expect(cutExitCode(first)).toBe(1);
    vi.mocked(f.client.draft).mockClear();
    const second = await runReleaseCuts({ ...f, live: true });
    expect(second.actions.map((a) => a.status)).toEqual(['already-cut', 'already-cut']);
    expect(f.client.draft).not.toHaveBeenCalled();
  });
  it('never retries an uncertain create inside the run, while another component can progress', async () => {
    const f = fixture();
    vi.mocked(f.client.draft).mockImplementationOnce(() => {
      throw new Error('uncertain create');
    });
    const result = await runReleaseCuts({ ...f, live: true });
    expect(result.actions.map((a) => a.status)).toEqual(['failed', 'created']);
    expect(f.client.draft).toHaveBeenCalledTimes(2);
    expect(f.client.dispatch).toHaveBeenCalledTimes(1);
    expect(f.client.dispatch).toHaveBeenCalledWith('ops', 'tmt-ops-v0.1.0-alpha.15');
  });
  it.each(['publication-held.json', 'verification-failed.json'])(
    'a prior draft with %s never blocks a later cut or gets retried',
    async (name) => {
      const f = fixture();
      f.releases.push({
        id: 999,
        draft: true,
        tag_name: 'v5.0.0-alpha.49',
        target_commitish: f.previous,
        assets: [{ name }],
      });
      const result = await runReleaseCuts({ ...f, live: true });
      expect(result.actions[0]).toMatchObject({ status: 'created', tag: 'v5.0.0-alpha.50' });
      expect(f.client.dispatch).toHaveBeenCalledWith('cli', 'v5.0.0-alpha.50');
      expect(f.releases.find((r) => r.id === 999)?.assets).toEqual([{ name }]);
    }
  );
  it.each(['tag', 'target', 'notes', 'published'])(
    'a changed %s after create fails before dispatch',
    async (change) => {
      const f = fixture();
      vi.mocked(f.client.release).mockImplementation((id) => {
        const release = structuredClone(f.releases.find((r) => r.id === id)!);
        if (change === 'tag') release.tag_name = 'v5.0.0-alpha.999';
        if (change === 'target') release.target_commitish = f.previous;
        if (change === 'notes') release.body = 'different notes';
        if (change === 'published') release.draft = false;
        return release;
      });
      const result = await runReleaseCuts({ ...f, live: true });
      expect(result.actions.every((a) => a.status === 'failed')).toBe(true);
      expect(f.client.dispatch).not.toHaveBeenCalled();
    }
  );
  it('draft visibility failure fails before any mutation', async () => {
    const f = fixture();
    f.state.draftVisibility = 'unknown';
    await expect(runReleaseCuts({ ...f, live: true })).rejects.toThrow('Draft visibility');
    expect(f.client.draft).not.toHaveBeenCalled();
  });
});

describe('#8760 unanswered draft create', () => {
  const decodeError = new Error(
    'Packed command failed (exited 1, expected 0): gh api repos/tmt-ninja/tmt/releases: unexpected end of JSON input'
  );
  /** The cli create is answered by `answer`; `readback` is what the exact-tag lookup finds. */
  async function cut(applied: boolean, answer: () => string, readback?: () => string) {
    const f = fixture();
    const transport = cutTransport(f);
    let created: Record<string, unknown> | undefined;
    let creates = 0;
    const execute = vi.fn((command: string, args: string[], options: { timeoutMs: number }) => {
      const path = args[1].replace(`repos/${f.state.repository}/`, '');
      if (path === 'releases' && ++creates === 1) {
        if (applied)
          created = {
            ...JSON.parse(transport(command, args, options)),
            created_at: '2026-10-03T12:00:00Z',
          };
        return answer();
      }
      if (path === 'graphql') {
        expect(args).toContain('tag=v5.0.0-alpha.49');
        if (readback) return readback();
        const release = created ? { databaseId: created.id, tagName: 'v5.0.0-alpha.49' } : null;
        return JSON.stringify({ data: { repository: { release } } });
      }
      if (created && path === `releases/${created.id}`) return JSON.stringify(created);
      return transport(command, args, options);
    });
    const client = createCutClient(
      { repository: f.state.repository, token: 'fixture-token', ref: 'refs/heads/main' },
      execute
    );
    const result = await runReleaseCuts({ ...f, client, live: true });
    expect(creates).toBe(2);
    expect(result.actions[1].status).toBe('created');
    return { f, row: result.actions[0], result };
  }

  it.each([
    [
      'a gh decode error',
      () => {
        throw decodeError;
      },
    ],
    ['an empty body', () => ''],
    ['an invalid body', () => '{'],
    ['no release identity', () => '{}'],
  ])('goes on with the draft an applied create left after %s', async (_shape, answer) => {
    const { f, row, result } = await cut(true, answer);
    expect(row).toMatchObject({ status: 'created', tag: 'v5.0.0-alpha.49' });
    expect(f.client.dispatch).toHaveBeenCalledWith('cli', 'v5.0.0-alpha.49');
    expect(cutExitCode(result)).toBe(0);
  });

  it('fails the row when the create did not apply, without a second create', async () => {
    const { f, row } = await cut(false, () => {
      throw decodeError;
    });
    expect(row).toMatchObject({
      status: 'failed',
      reason: expect.stringContaining('no draft v5.0.0-alpha.49 exists'),
    });
    expect(f.client.dispatch).toHaveBeenCalledTimes(1);
  });

  it('fails the row when the readback fails', async () => {
    const { f, row } = await cut(
      true,
      () => '',
      () => {
        throw new Error('gh: Forbidden (HTTP 403)');
      }
    );
    expect(row).toMatchObject({
      status: 'failed',
      reason: expect.stringContaining('readback failed: gh: Forbidden (HTTP 403)'),
    });
    expect(f.client.dispatch).toHaveBeenCalledTimes(1);
  });
});

describe('live cut REST boundary', () => {
  it('pins structured draft fields to X, uses REST dispatch and keeps tokens in the environment', () => {
    const execute = vi.fn(
      (
        _executable: string,
        _args: string[],
        _options: { cwd: string; env: NodeJS.ProcessEnv; timeoutMs: number }
      ) => '{"id":1}'
    );
    const client = createCutClient(
      { repository: 'pj-tmt/tmt', token: 'fixture-secret', ref: 'refs/heads/main' },
      execute
    );
    client.draft({
      product: 'cli',
      tag: 'v5.0.0-alpha.49',
      cut: 'a'.repeat(40),
      body: 'notes\nline',
    });
    client.dispatch('cli', 'v5.0.0-alpha.49');
    expect(execute.mock.calls[0][1]).toContain('target_commitish=' + 'a'.repeat(40));
    expect(execute.mock.calls[0][1]).toContain('draft=true');
    expect(execute.mock.calls[0][1]).toContain('body=notes\nline');
    expect(execute.mock.calls[1][1]).toContain(
      'repos/pj-tmt/tmt/actions/workflows/native-release.yml/dispatches'
    );
    expect(execute.mock.calls[1][1]).toContain('inputs[tag]=v5.0.0-alpha.49');
    for (const [executable, args, options] of execute.mock.calls) {
      expect(executable).toBe('gh');
      expect(args).not.toContain('fixture-secret');
      expect(args).not.toContain('graphql');
      expect(options.env.GH_TOKEN).toBe('fixture-secret');
    }
  });
  it('refuses mutations outside main, with a valid mutation control', () => {
    const execute = vi.fn(
      (
        _executable: string,
        _args: string[],
        _options: { cwd: string; env: NodeJS.ProcessEnv; timeoutMs: number }
      ) => '{}'
    );
    createCutClient(
      { repository: 'pj-tmt/tmt', token: 'token', ref: 'refs/heads/main' },
      execute
    ).dispatch('cli', 'v5.0.0-alpha.49');
    expect(execute).toHaveBeenCalledTimes(1);
    expect(() =>
      createCutClient(
        { repository: 'pj-tmt/tmt', token: 'token', ref: 'refs/heads/feature' },
        execute
      ).dispatch('cli', 'v5.0.0-alpha.49')
    ).toThrow('main-only');
    expect(execute).toHaveBeenCalledTimes(1);
  });
});

// Injected time/results only: these controls never start Git/Cargo or wait for a slow case.
describe('release cut slow-case diagnostics', () => {
  const context = {
    loadavg: [2, 3, 4],
    cpuCount: 8,
    availableParallelism: 6,
    workerId: '2',
    poolId: '1',
    workerCount: 2,
  };
  const success: SpawnSyncReturns<string> = {
    pid: 1,
    output: [],
    stdout: 'exact output',
    stderr: '',
    status: 0,
    signal: null,
  };
  it('is silent through exactly five seconds and includes start concurrency context above it', () => {
    let elapsedMs = 0;
    const trace = releaseCutDiagnostics(() => elapsedMs, context);
    elapsedMs = 4_999;
    expect(trace.report()).toBeNull();
    elapsedMs = 5_000;
    expect(trace.report()).toBeNull();
    elapsedMs = 5_001;
    expect(trace.report()).toMatchObject({ elapsedMs: 5_001, context, gitCallCount: 0 });
  });
  it('records exact CPU and worker ELU deltas for closed and unfinished slow-case phases', () => {
    let elapsedMs = 0;
    let cpuUsage = { user: 1_000, system: 2_000 };
    let elu = { idle: 100, active: 200, utilization: 2 / 3 };
    const observations = {
      cpuUsage: () => cpuUsage,
      eventLoopUtilization: vi.fn((end?: EventLoopUtilization, start?: EventLoopUtilization) => {
        if (!end || !start) return elu;
        const idle = end.idle - start.idle;
        const active = end.active - start.active;
        return { idle, active, utilization: active / (idle + active) };
      }),
    };
    const trace = releaseCutDiagnostics(() => elapsedMs, context, observations);
    trace.phase('fixture');
    elapsedMs = 200;
    cpuUsage = { user: 126_000, system: 52_000 };
    elu = { idle: 125, active: 375, utilization: 0.75 };
    trace.phase('coordinator');
    elapsedMs = 6_200;
    cpuUsage = { user: 1_376_000, system: 302_000 };
    elu = { idle: 4_625, active: 1_875, utilization: 1_875 / 6_500 };
    const report = trace.report();
    expect(report).toEqual({
      elapsedMs: 6_200,
      context,
      phases: [
        {
          name: 'fixture',
          elapsedMs: 200,
          processCpuMs: { user: 125, system: 50, total: 175 },
          eventLoopUtilization: { idleMs: 25, activeMs: 175, utilization: 0.875 },
        },
        {
          name: 'coordinator',
          elapsedMs: 6_000,
          processCpuMs: { user: 1_250, system: 250, total: 1_500 },
          eventLoopUtilization: { idleMs: 4_500, activeMs: 1_500, utilization: 0.25 },
        },
      ],
      syncCallCount: 0,
      syncElapsedMs: 0,
      slowSyncCalls: [],
      gitCallCount: 0,
      gitElapsedMs: 0,
      slowestGitCalls: [],
    });
    expect(observations.eventLoopUtilization).toHaveBeenLastCalledWith(elu, {
      idle: 125,
      active: 375,
      utilization: 0.75,
    });
    // Reporting does not reset the unfinished phase or reuse the prior delta as a baseline.
    expect(trace.report()).toEqual(report);
    const unknownWorkers = releaseCutDiagnostics(
      () => elapsedMs,
      { ...context, workerCount: null },
      observations
    );
    elapsedMs += 5_001;
    expect(unknownWorkers.report()?.context.workerCount).toBeNull();
  });
  it('records literal Linux pressure and CPU-stat snapshots at closed and unfinished boundaries', () => {
    let elapsedMs = 0;
    let generation = 0;
    const sources = [
      [
        'some avg10=0.10 avg60=0.20 avg300=0.30 total=100\nfull avg10=0.00 total=5\n',
        'cpu 1 2 3 4 50 6 7 80 9 10\n',
      ],
      [
        'some avg10=0.10 avg60=0.20 avg300=0.30 total=160\nfull avg10=0.00 total=9\n',
        'cpu 1 2 3 4 70 6 7 110 9 10\n',
      ],
      [
        'some avg10=0.10 avg60=0.20 avg300=0.30 total=200\nfull avg10=0.00 total=12\n',
        'cpu 1 2 3 4 90 6 7 150 9 10\n',
      ],
    ];
    const reader = vi.fn((path: string) => sources[generation][path === '/proc/stat' ? 1 : 0]);
    const observations = {
      cpuUsage: () => ({ user: 0, system: 0 }),
      eventLoopUtilization: () => ({ idle: 0, active: 0, utilization: 0 }),
      linuxPressure: () => readLinuxPressure(reader, 'linux'),
    };
    const trace = releaseCutDiagnostics(() => elapsedMs, context, observations);
    trace.phase('fixture');
    generation = 1;
    elapsedMs = 200;
    trace.phase('coordinator');
    generation = 2;
    elapsedMs = 6_200;
    const snapshot = (
      someTotalUs: number,
      fullTotalUs: number,
      iowaitTicks: number,
      stealTicks: number
    ) => ({
      cpu: { someTotalUs, fullTotalUs, error: null },
      io: { someTotalUs, fullTotalUs, error: null },
      cpuStat: { iowaitTicks, stealTicks, error: null },
    });
    expect(trace.report()?.phases.map((phase) => phase.linuxPressure)).toEqual([
      { before: snapshot(100, 5, 50, 80), after: snapshot(160, 9, 70, 110) },
      { before: snapshot(160, 9, 70, 110), after: snapshot(200, 12, 90, 150) },
    ]);
    expect(reader.mock.calls.map(([path]) => path)).toEqual([
      '/proc/pressure/cpu',
      '/proc/pressure/io',
      '/proc/stat',
      '/proc/pressure/cpu',
      '/proc/pressure/io',
      '/proc/stat',
      '/proc/pressure/cpu',
      '/proc/pressure/io',
      '/proc/stat',
    ]);
    const offLinux = releaseCutDiagnostics(() => elapsedMs, context, {
      ...observations,
      linuxPressure: () => readLinuxPressure(reader, 'darwin'),
    });
    offLinux.phase('fixture');
    elapsedMs += 5_001;
    expect(offLinux.report()?.phases[0]).not.toHaveProperty('linuxPressure');
    expect(reader).toHaveBeenCalledTimes(9);
  });
  it('keeps unavailable and malformed Linux readings unknown rather than zero', () => {
    const failure = new Error('unavailable');
    expect(
      readLinuxPressure(() => {
        throw failure;
      }, 'linux')
    ).toEqual({
      cpu: { someTotalUs: null, fullTotalUs: null, error: 'Error: unavailable' },
      io: { someTotalUs: null, fullTotalUs: null, error: 'Error: unavailable' },
      cpuStat: { iowaitTicks: null, stealTicks: null, error: 'Error: unavailable' },
    });
    expect(
      readLinuxPressure(() => 'some avg10=1 total=9007199254740992\ncpu 1 2\n', 'linux')
    ).toEqual({
      cpu: { someTotalUs: null, fullTotalUs: null, error: null },
      io: { someTotalUs: null, fullTotalUs: null, error: null },
      cpuStat: { iowaitTicks: null, stealTicks: null, error: null },
    });
  });
  it('retains aggregate synchronous command wall time and exact results/errors through both API wrappers', async () => {
    const { runPackedCommand } = await vi.importActual<{
      runPackedCommand: (
        executable: string,
        args: string[],
        options: { cwd: string; env: NodeJS.ProcessEnv; isolateProcessGroup: boolean }
      ) => string;
    }>('../../scripts/packed-command.mjs');
    let elapsedMs = 0;
    const trace = releaseCutDiagnostics(() => elapsedMs, context);
    const failure = new Error('exact child failure');
    let calls = 0;
    const observed: [string, string | null][] = [];
    syncProcessObserver.observe = (command, firstArg, execute) =>
      trace.synchronous(command, firstArg, () => {
        observed.push([command, firstArg]);
        calls++;
        elapsedMs += calls * 10;
        if (calls === 1) return success as ReturnType<typeof execute>;
        if (calls === 2) return 'exact exec output' as ReturnType<typeof execute>;
        if (calls === 3) return success as ReturnType<typeof execute>;
        throw failure;
      });
    // The fake observer returns/throws without executing these command callbacks.
    expect(spawnSync('unused', ['spawn-first'], { encoding: 'utf8' })).toBe(success);
    expect(execFileSync('unused', ['exec-first'], { encoding: 'utf8' })).toBe('exact exec output');
    expect(runPackedCommand('unused', [], { cwd: '/', env: {}, isolateProcessGroup: false })).toBe(
      'exact output'
    );
    let caught: unknown;
    try {
      execFileSync('unused');
    } catch (error) {
      caught = error;
    }
    expect(caught).toBe(failure);
    expect(calls).toBe(4);
    expect(observed).toEqual([
      ['unused', 'spawn-first'],
      ['unused', 'exec-first'],
      ['unused', null],
      ['unused', null],
    ]);
    elapsedMs = 6_000;
    expect(trace.report()).toMatchObject({
      syncCallCount: 4,
      syncElapsedMs: 100,
      gitCallCount: 0,
      gitElapsedMs: 0,
    });
  });
  it('records every synchronous call over 250ms with bounded identity only in a slow case', () => {
    let elapsedMs = 0;
    const trace = releaseCutDiagnostics(() => elapsedMs, context);
    const failure = new Error('same failure');
    expect(
      trace.synchronous('/fixture/bin/git', 'status', () => {
        elapsedMs += 250;
        return success;
      })
    ).toBe(success);
    expect(
      trace.synchronous('/fixture/bin/node', 'x'.repeat(400), () => {
        elapsedMs += 251;
        return success;
      })
    ).toBe(success);
    let caught: unknown;
    try {
      trace.synchronous('/fixture/bin/' + 'c'.repeat(120), null, () => {
        elapsedMs += 300;
        throw failure;
      });
    } catch (error) {
      caught = error;
    }
    expect(caught).toBe(failure);
    elapsedMs = 5_000;
    expect(trace.report()).toBeNull();
    elapsedMs = 5_001;
    expect(trace.report()).toMatchObject({
      syncCallCount: 3,
      syncElapsedMs: 801,
      slowSyncCalls: [
        { command: 'node', firstArg: 'x'.repeat(300), elapsedMs: 251 },
        { command: 'c'.repeat(100), firstArg: null, elapsedMs: 300 },
      ],
    });
  });
  it('keeps only the slowest twelve bounded argv records while retaining complete totals', () => {
    let elapsedMs = 0;
    const trace = releaseCutDiagnostics(() => elapsedMs, context);
    for (let i = 1; i <= 15; i++) {
      expect(
        trace.git(['show', 'x'.repeat(400)], () => {
          elapsedMs += i;
          return success;
        })
      ).toBe(success);
    }
    elapsedMs = 6_000;
    const report = trace.report()!;
    expect(report.gitCallCount).toBe(15);
    expect(report.gitElapsedMs).toBe(120);
    expect(report.slowestGitCalls.map((call) => call.elapsedMs)).toEqual([
      15, 14, 13, 12, 11, 10, 9, 8, 7, 6, 5, 4,
    ]);
    expect(report.slowestGitCalls.every((call) => call.argv.length === 300)).toBe(true);
  });
  it('preserves nonzero status and the exact thrown error while observing an unfinished phase', () => {
    let elapsedMs = 0;
    const trace = releaseCutDiagnostics(() => elapsedMs, context);
    trace.phase('fixture');
    elapsedMs = 20;
    trace.phase('coordinator');
    const rejected = { ...success, status: 1 };
    expect(trace.git(['merge-base'], () => rejected)).toBe(rejected);
    const failure = new Error('spawn refused');
    let caught: unknown;
    try {
      trace.git(['log'], () => {
        elapsedMs += 30;
        throw failure;
      });
    } catch (error) {
      caught = error;
    }
    expect(caught).toBe(failure);
    elapsedMs = 6_000;
    expect(trace.report()).toMatchObject({
      phases: [
        { name: 'fixture', elapsedMs: 20 },
        { name: 'coordinator', elapsedMs: 5_980 },
      ],
      gitCallCount: 2,
      gitElapsedMs: 30,
      slowestGitCalls: [
        { argv: 'log', elapsedMs: 30, status: null, signal: null, error: 'Error: spawn refused' },
        { argv: 'merge-base', elapsedMs: 0, status: 1, signal: null, error: null },
      ],
    });
  });
  it('retains timeout status, signal and bounded spawn error without changing the result', () => {
    let elapsedMs = 0;
    const trace = releaseCutDiagnostics(() => elapsedMs, context);
    const timedOut: SpawnSyncReturns<string> = {
      ...success,
      status: null,
      signal: 'SIGTERM',
      error: new Error('timeout '.repeat(100)),
    };
    expect(
      trace.git(['commit'], () => {
        elapsedMs = 10_000;
        return timedOut;
      })
    ).toBe(timedOut);
    const report = trace.report()!;
    expect(report.slowestGitCalls[0]).toMatchObject({
      status: null,
      signal: 'SIGTERM',
      elapsedMs: 10_000,
    });
    expect(report.slowestGitCalls[0].error).toHaveLength(300);
  });
});
