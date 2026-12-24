/**
 * Hosted affected tests (#8724): `dispatch` selects and waits locally; `run-go` and `run-ts` are
 * the two jobs of `.github/workflows/hosted-test.yml`. Job names, logs and test names are data.
 */
import { spawnSync } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { existsSync, readFileSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, posix, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { explainCiSelection } from './ci-scope.mjs';

export const EXIT = {
  passed: 0,
  failed: 1,
  usage: 2,
  refused: 3,
  cancelled: 4,
  unknown: 5,
  nothing: 6,
  busy: 75,
};
export const WORKFLOW = 'hosted-test.yml';
export const JOBS = { go: 'Hosted Go tests', ts: 'Hosted TypeScript tests' };
export const FAIL_MARK = 'hosted-test-fail: ';
const POLL_SECONDS = 30;
const CAP_SECONDS = 45 * 60;
const FIND_ATTEMPTS = 20;
const BUSY_RUNS = 20;
const WAIT_SECONDS = 60;
const STALE_SECONDS = 24 * 60 * 60;
const NAME_LIMIT = 30;
const GO_MODULE_ROOT = 'go';

export class Stop extends Error {
  constructor(code, message) {
    super(message);
    this.code = code;
  }
}

const GO_PACKAGE =
  /^\.\/(?:(?:[A-Za-z0-9_][A-Za-z0-9_.-]*\/)*[A-Za-z0-9_][A-Za-z0-9_.-]*\/?)?(?:\.\.\.)?$/;
const TS_FILE =
  /^test\/tooling\/(?:[A-Za-z0-9_][A-Za-z0-9_.-]*\/)*[A-Za-z0-9_][A-Za-z0-9_.-]*\.test\.ts$/;

/** The one admission of names that reach a command line, locally and on the runner. */
export function checkNames(kind, names) {
  const pattern = kind === 'go' ? GO_PACKAGE : TS_FILE;
  for (const name of names)
    if (!pattern.test(name) || name.length > 200)
      throw new Stop(
        EXIT.usage,
        `Not a ${kind === 'go' ? 'Go package (./dir)' : 'tooling test file'}: ${clean(name)}`
      );
  return names;
}

export function parseArguments(args) {
  const go = [];
  const ts = [];
  for (const arg of args) {
    if (arg.startsWith('./')) go.push(arg);
    else ts.push(arg.replace(/^typescript\//, ''));
  }
  return { go: checkNames('go', go), ts: checkNames('ts', ts) };
}

/** Changed packages plus every package that imports them, tests included. */
export function affectedPackages(changedFiles, packages) {
  const byDir = new Map(packages.map((entry) => [entry.dir, entry]));
  const changed = new Set();
  for (const file of changedFiles) {
    let dir = posix.dirname(file);
    while (dir !== GO_MODULE_ROOT && dir !== '.' && !byDir.has(dir)) dir = posix.dirname(dir);
    // go.mod, go/scripts, proto and removed packages have no owner: run everything.
    if (!byDir.has(dir) || dir === GO_MODULE_ROOT) return ['./...'];
    changed.add(byDir.get(dir).path);
  }
  for (let grew = true; grew;) {
    grew = false;
    for (const entry of packages)
      if (!changed.has(entry.path) && entry.imports.some((path) => changed.has(path))) {
        changed.add(entry.path);
        grew = true;
      }
  }
  // The architecture guard reads every source file rather than importing it.
  const dirs = new Set(['go/internal/archtest']);
  for (const entry of packages) if (changed.has(entry.path)) dirs.add(entry.dir);
  return [...dirs]
    .filter((dir) => byDir.has(dir))
    .sort()
    .map((dir) => `./${posix.relative(GO_MODULE_ROOT, dir)}`);
}

const TOOLING_ONLY = /^(?:\.github|scripts|typescript)\//;
const UNCOVERED = [
  [/^typescript\/test\/(?:native|e2e)\//, 'native and Docker tests'],
  [/^extensions\/[^/]+\/.*\.(?:ts|tsx|css)$/, 'extension browser and package tests'],
];

/** The CI selector decides which changed paths have tests; this maps them onto the two jobs. */
export function selectTests(paths, readPackages, exists = () => true) {
  const rows = explainCiSelection(paths).filter((row) => row.native || row.tooling);
  const selected = rows.map((row) => row.path);
  const uncovered = UNCOVERED.filter(([pattern]) => paths.some((path) => pattern.test(path))).map(
    ([, label]) => label
  );
  const goPaths = selected.filter((path) => path.startsWith('go/'));
  // A tooling-only path never needs a Go run, wherever it lives.
  const other = rows
    .filter((row) => row.native && !row.path.startsWith('go/') && !TOOLING_ONLY.test(row.path))
    .map((row) => row.path);
  const tsPaths = selected.filter((path) => !path.startsWith('go/'));
  let go = [];
  if (other.length > 0) go = ['./...'];
  else if (goPaths.length > 0) go = affectedPackages(goPaths, readPackages());
  const onlyTests = tsPaths.every(
    (path) => TS_FILE.test(path.replace(/^typescript\//, '')) && exists(path)
  );
  let ts = [];
  if (tsPaths.length > 0)
    ts = onlyTests ? tsPaths.map((path) => path.replace(/^typescript\//, '')) : ['all'];
  return { go, ts, uncovered };
}

export function clean(text) {
  return String(text)
    .replace(/\p{Cc}/gu, ' ')
    .slice(0, 200);
}

function command(run, name, args, options = {}) {
  const result = run(name, args, options);
  if (result.status !== 0)
    throw new Stop(
      EXIT.unknown,
      `${name} ${args[0]} ${args[1] ?? ''} failed: ${clean(result.stderr ?? result.error?.message ?? '')}`
    );
  return result.stdout;
}

export function readGoPackages(run, root) {
  const output = command(
    run,
    'go',
    [
      'list',
      '-tags',
      'nativecompat',
      '-json=ImportPath,Dir,Imports,TestImports,XTestImports',
      './...',
    ],
    {
      cwd: join(root, GO_MODULE_ROOT),
      env: {
        ...process.env,
        GOOS: 'linux',
        GOARCH: 'amd64',
        CGO_ENABLED: '0',
        GOFLAGS: '-mod=readonly',
      },
    }
  );
  const entries = output.split(/\n(?=\{)/).map((text) => JSON.parse(text));
  const moduleDir = realpathSync(join(root, GO_MODULE_ROOT));
  return entries.map((entry) => ({
    path: entry.ImportPath,
    dir: posix.join(GO_MODULE_ROOT, entry.Dir.slice(moduleDir.length + 1)),
    imports: [
      ...(entry.Imports ?? []),
      ...(entry.TestImports ?? []),
      ...(entry.XTestImports ?? []),
    ],
  }));
}

/** The pushed, clean head this call tests. */
export function readHead(run, root) {
  const git = (...args) => command(run, 'git', args, { cwd: root }).trim();
  if (git('status', '--porcelain') !== '')
    throw new Stop(EXIT.refused, 'Refused: the tree is dirty. Commit or remove the changes.');
  const branch = git('rev-parse', '--abbrev-ref', 'HEAD');
  if (branch === 'HEAD' || branch === 'main')
    throw new Stop(EXIT.refused, 'Refused: run from a pushed work branch.');
  const sha = git('rev-parse', 'HEAD');
  const remote = git('ls-remote', 'origin', `refs/heads/${branch}`).split(/\s+/)[0];
  if (remote !== sha)
    throw new Stop(
      EXIT.refused,
      `Refused: origin/${clean(branch)} is not at HEAD ${sha.slice(0, 12)}. Push first.`
    );
  return { branch, sha };
}

function api(run, args) {
  return JSON.parse(command(run, 'gh', ['api', ...args]) || 'null');
}
const runsPath = (query) => `repos/{owner}/{repo}/actions/${query}`;

/**
 * Hosted logs carry terminal escape sequences, which gh refuses to print without the flag. An older
 * gh without it fails here, so the call ends with no verdict. Only `clean` names are printed.
 */
export function readJobLog(run, id) {
  return command(run, 'gh', ['api', '--allow-escape-sequences', runsPath(`jobs/${id}/logs`)]);
}

/**
 * The longest wait, in seconds, of a merge group or PR CI job with no runner, or 0. A job that
 * starts at once is not waiting, and GitHub leaves some dead runs `queued` for weeks, so only waits
 * between one minute and one day count.
 */
export function runnersBusy(run, now) {
  const waited = (since) => Math.floor((now - Date.parse(since)) / 1000);
  const waiting = (seconds) => seconds >= WAIT_SECONDS && seconds <= STALE_SECONDS;
  const runs = ['queued', 'in_progress']
    .flatMap(
      (status) =>
        api(run, [runsPath(`workflows/ci.yml/runs?status=${status}&per_page=100`)]).workflow_runs
    )
    .filter((entry) => ['pull_request', 'merge_group'].includes(entry.event))
    .filter((entry) => entry.status !== 'queued' || waited(entry.created_at) <= STALE_SECONDS)
    // The merge queue is read first, so the bound never drops it.
    .sort((a, b) => Number(b.event === 'merge_group') - Number(a.event === 'merge_group'));
  let oldest = 0;
  for (const entry of runs.slice(0, BUSY_RUNS)) {
    const { jobs } = api(run, [runsPath(`runs/${entry.id}/jobs?per_page=100`)]);
    const since = jobs.filter((job) => job.status === 'queued').map((job) => job.created_at);
    if (jobs.length === 0 && entry.status === 'queued') since.push(entry.created_at);
    for (const seconds of since.map(waited).filter(waiting)) oldest = Math.max(oldest, seconds);
  }
  return oldest;
}

export function failedNames(log) {
  const names = new Set();
  for (const line of log.split('\n')) {
    const at = line.indexOf(FAIL_MARK);
    // The workflow log prefixes a timestamp; anything else before the mark is test output.
    if (at >= 0 && /^(?:\S+Z )?$/.test(line.slice(0, at)))
      names.add(clean(line.slice(at + FAIL_MARK.length).trim()));
  }
  return [...names];
}

/** Waits for the dispatched run and judges only the exact head and every selected job. */
function judge(run, sleep, { sha, nonce, branch, selected }, print) {
  let found;
  for (let attempt = 0; !found && attempt < FIND_ATTEMPTS; attempt += 1) {
    if (attempt > 0) sleep(5);
    const listed = api(run, [
      runsPath(
        `workflows/${WORKFLOW}/runs?event=workflow_dispatch&branch=${encodeURIComponent(branch)}&per_page=20`
      ),
    ]);
    found = listed.workflow_runs.find((entry) => entry.display_title === `hosted-test ${nonce}`);
  }
  if (!found) throw new Stop(EXIT.unknown, 'No verdict: the dispatched run never appeared.');
  let waited = 0;
  while (found.status !== 'completed') {
    if (waited >= CAP_SECONDS)
      throw new Stop(EXIT.unknown, `No verdict after ${CAP_SECONDS / 60} min: ${found.html_url}`);
    sleep(POLL_SECONDS);
    waited += POLL_SECONDS;
    found = api(run, [runsPath(`runs/${found.id}`)]);
  }
  if (found.head_sha !== sha)
    throw new Stop(
      EXIT.unknown,
      `No verdict: the run tested ${clean(found.head_sha).slice(0, 12)}, not ${sha.slice(0, 12)}: ${found.html_url}`
    );
  if (found.conclusion === 'cancelled')
    throw new Stop(EXIT.cancelled, `Cancelled or replaced by a newer call: ${found.html_url}`);
  const { jobs } = api(run, [runsPath(`runs/${found.id}/jobs?per_page=100`)]);
  const picked = selected.map((kind) => jobs.find((job) => job.name === JOBS[kind]));
  if (found.conclusion === 'success' && picked.every((job) => job?.conclusion === 'success')) {
    print(
      `PASS ${sha.slice(0, 12)} (${picked.length} job${picked.length === 1 ? '' : 's'}) ${found.html_url}`
    );
    return EXIT.passed;
  }
  const names = [];
  for (const job of picked.filter((entry) => entry?.conclusion === 'failure'))
    names.push(...failedNames(readJobLog(run, job.id)));
  if (names.length === 0)
    throw new Stop(
      EXIT.unknown,
      `No verdict: the run ended ${clean(found.conclusion)} without a failed test: ${found.html_url}`
    );
  print(`FAIL ${sha.slice(0, 12)} ${found.html_url}`);
  for (const name of names.slice(0, NAME_LIMIT)) print(`  ${name}`);
  if (names.length > NAME_LIMIT) print(`  and ${names.length - NAME_LIMIT} more`);
  return EXIT.failed;
}

export function dispatch(args, { run, root, sleep, print, nonce = randomUUID(), now = Date.now }) {
  try {
    const named = parseArguments(args);
    const { branch, sha } = readHead(run, root);
    let selection = { ...named, uncovered: [] };
    if (args.length === 0) {
      command(run, 'git', ['fetch', '-q', 'origin', 'main'], { cwd: root });
      const paths = command(
        run,
        'git',
        ['diff', '--no-renames', '--name-only', '-z', 'origin/main...HEAD', '--'],
        { cwd: root }
      )
        .split('\0')
        .filter(Boolean);
      selection = selectTests(
        paths,
        () => readGoPackages(run, root),
        (path) => existsSync(join(root, path))
      );
    }
    if (selection.uncovered.length > 0)
      print(`Not covered here: ${selection.uncovered.join(', ')}; PR CI runs them.`);
    const selected = ['go', 'ts'].filter((kind) => selection[kind].length > 0);
    if (selected.length === 0)
      throw new Stop(EXIT.nothing, 'Nothing to run: the diff selects no hosted test.');
    const wait = runnersBusy(run, now());
    if (wait > 0)
      throw new Stop(
        EXIT.busy,
        `Busy: a merge queue or PR CI job has waited ${wait} s for a runner. Not dispatched; not a test result.`
      );
    command(run, 'gh', [
      'api',
      '-X',
      'POST',
      runsPath(`workflows/${WORKFLOW}/dispatches`),
      '-f',
      `ref=${branch}`,
      '-f',
      `inputs[sha]=${sha}`,
      '-f',
      `inputs[nonce]=${nonce}`,
      '-f',
      `inputs[go]=${selection.go.join(' ')}`,
      '-f',
      `inputs[ts]=${selection.ts.join(' ')}`,
    ]);
    print(
      `Dispatched ${selected.map((kind) => JOBS[kind]).join(' and ')} for ${sha.slice(0, 12)}; waiting.`
    );
    return judge(run, sleep, { sha, nonce, branch, selected }, print);
  } catch (error) {
    if (!(error instanceof Stop)) throw error;
    print(error.message);
    return error.code;
  }
}

const words = (value) => (value ?? '').split(' ').filter(Boolean);

/** `go test -json` events; a line that is not JSON (a stray write to stdout) is skipped. */
export function goEvents(jsonLines) {
  return jsonLines.split('\n').flatMap((line) => {
    try {
      const event = JSON.parse(line);
      return event && typeof event === 'object' ? [event] : [];
    } catch {
      return [];
    }
  });
}

export function goFailures(jsonLines) {
  const tests = [];
  const packages = [];
  for (const event of goEvents(jsonLines)) {
    if (event.Action !== 'fail') continue;
    if (event.Test) tests.push({ package: event.Package, name: `${event.Package} ${event.Test}` });
    else packages.push(event.Package ?? event.ImportPath);
  }
  // A package with no failed test of its own failed to build, panicked or timed out.
  return [
    ...tests.map((test) => test.name),
    ...packages.filter((path) => !tests.some((test) => test.package === path)),
  ];
}

/** Workspace capture-budget tests run alone, from the one list go.yml owns. */
export function workspaceBudget(workflow) {
  const value = (name) => new RegExp(`^  ${name}: '?([^'\\n]*)'?$`, 'm').exec(workflow)?.[1];
  const tests = value('WORKSPACE_BUDGET_TESTS');
  const packages = value('WORKSPACE_BUDGET_PACKAGES');
  if (!tests || !packages) throw new Stop(EXIT.unknown, 'go.yml workspace budget list not found');
  return { tests, packages: packages.split(' ') };
}

export function runGo(env, { run, root, print }) {
  const named = checkNames('go', words(env.HOSTED_GO));
  const cwd = join(root, GO_MODULE_ROOT);
  const list = command(run, 'go', ['list', '-tags', 'nativecompat', ...named], { cwd })
    .split('\n')
    .filter(Boolean);
  if (list.length === 0) throw new Stop(EXIT.unknown, 'No Go package matched.');
  const budget = workspaceBudget(readFileSync(join(root, '.github/workflows/go.yml'), 'utf8'));
  const budgetPaths = command(run, 'go', ['list', '-tags', 'nativecompat', ...budget.packages], {
    cwd,
  }).split('\n');
  const timed = budgetPaths.filter((path) => list.includes(path));
  const version = readFileSync(join(cwd, 'VERSION'), 'utf8').trim();
  const testEnv = {
    ...env,
    GOFLAGS: `-trimpath -ldflags=-X=github.com/tmt-ninja/tmt/go/internal/cli.Version=${version}`,
  };
  delete testEnv.TMUX;
  delete testEnv.TMUX_PANE;
  const base = ['test', '-json', '-tags', 'nativecompat', '-count=1', '-timeout', '14m'];
  const passes = [[...base, '-skip', budget.tests, ...list]];
  if (timed.length > 0) passes.push([...base, '-p', '1', '-run', budget.tests, ...timed]);
  let status = 0;
  const failures = [];
  for (const [index, args] of passes.entries()) {
    const report = join(env.RUNNER_TEMP ?? tmpdir(), `hosted-go-${process.pid}-${index}.jsonl`);
    const result = run('go', args, { cwd, env: testEnv, report });
    const events = readFileSync(report, 'utf8');
    rmSync(report);
    const failed = goFailures(events);
    if (failed.length > 0) {
      // Keep the failed packages' own output in the job log.
      for (const event of goEvents(events)) {
        if (
          /^(?:output|build-output)$/.test(event.Action) &&
          failed.some((name) =>
            `${name} `.startsWith(`${String(event.Package ?? event.ImportPath).split(' ')[0]} `)
          )
        )
          print(event.Output.replace(/\n$/, '').replaceAll(FAIL_MARK, ''));
      }
    }
    failures.push(...failed);
    if (result.status !== 0) status = 1;
  }
  for (const name of failures) print(`${FAIL_MARK}${clean(name)}`);
  return status;
}

export function tsFailures(report, root) {
  return report.testResults.flatMap((file) => {
    const name = posix.relative(join(root, 'typescript'), file.name);
    const failed = file.assertionResults
      .filter((test) => test.status === 'failed')
      .map((test) => `${name} ${test.fullName}`);
    return failed.length === 0 && file.status === 'failed' ? [name] : failed;
  });
}

export function runTs(env, { run, root, print }) {
  const named = words(env.HOSTED_TS);
  const files = named.length === 1 && named[0] === 'all' ? [] : checkNames('ts', named);
  if (named.length === 0) throw new Stop(EXIT.usage, 'No TypeScript test named.');
  const report = join(env.RUNNER_TEMP ?? tmpdir(), `hosted-ts-${process.pid}.json`);
  writeFileSync(report, '');
  const result = run(
    'pnpm',
    [
      'exec',
      'vp',
      'test',
      'run',
      '--config',
      'vitest.config.ts',
      '--maxWorkers=3',
      '--reporter=default',
      '--reporter=json',
      `--outputFile=${report}`,
      ...files,
    ],
    { cwd: join(root, 'typescript'), env, inherit: true }
  );
  const text = readFileSync(report, 'utf8');
  rmSync(report);
  const failures = text ? tsFailures(JSON.parse(text), root) : [];
  for (const name of failures) print(`${FAIL_MARK}${clean(name)}`);
  return result.status === 0 ? 0 : 1;
}

function run(name, args, { report, inherit, ...options } = {}) {
  if (report) {
    writeFileSync(report, '');
    const script = 'out=$1; shift; exec "$@" > "$out"';
    return spawnSync('sh', ['-c', script, 'sh', report, name, ...args], {
      ...options,
      stdio: 'inherit',
    });
  }
  return spawnSync(name, args, {
    encoding: 'utf8',
    maxBuffer: 64 * 1024 * 1024,
    ...(inherit ? { stdio: 'inherit' } : {}),
    ...options,
  });
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const [mode, ...args] = process.argv.slice(2);
  const ports = {
    run,
    root: fileURLToPath(new URL('../../', import.meta.url)),
    sleep: (seconds) =>
      Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, seconds * 1000),
    print: (line) => process.stdout.write(`${line}\n`),
  };
  try {
    if (mode === 'dispatch') process.exitCode = dispatch(args, ports);
    else if (mode === 'run-go') process.exitCode = runGo(process.env, ports);
    else if (mode === 'run-ts') process.exitCode = runTs(process.env, ports);
    else throw new Stop(EXIT.usage, 'usage: hosted-test.mjs dispatch|run-go|run-ts');
  } catch (error) {
    if (!(error instanceof Stop)) throw error;
    ports.print(error.message);
    process.exitCode = error.code;
  }
}
