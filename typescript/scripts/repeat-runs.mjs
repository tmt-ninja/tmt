/**
 * Ten hosted runs of the process tests a pull request adds or changes (#8939), every other one
 * beside busy processes. `plan` selects them and reads the runner queue; `run` makes the runs that
 * RUNS names, one job's share of the ten. No retry: one failed run is a red job.
 * `.github/workflows/repeat-runs.yml` calls both and shares the runs out.
 */
import { spawn, spawnSync } from 'node:child_process';
import { appendFileSync, existsSync, readFileSync, readdirSync, rmSync } from 'node:fs';
import { availableParallelism, tmpdir } from 'node:os';
import { join, posix, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { goEvents } from './hosted-test.mjs';
import { selectRepeats } from './repeat-select.mjs';

export const RUNS = 10;
/** The job waits for no one: at this many queued jobs the runners belong to others. */
export const QUEUE_LIMIT = 60;
const STALE_MS = 24 * 60 * 60 * 1000;
const RUNS_READ = 80;
const RUN_TIMEOUT_MS = 10 * 60 * 1000;
/** The build with Colab page sharing, which no release has yet (#8980). */
const SHARING = 'nativecompat,colabshare';

/** Queued jobs of queued and running workflow runs, counted only up to the limit. */
export function waitingJobs(api, now) {
  const runs = ['queued', 'in_progress']
    .flatMap((status) => api(`actions/runs?status=${status}&per_page=100`).workflow_runs)
    // GitHub leaves dead runs `queued` for weeks.
    .filter((run) => now - Date.parse(run.created_at) <= STALE_MS);
  let waiting = 0;
  for (const run of runs.slice(0, RUNS_READ)) {
    if (waiting >= QUEUE_LIMIT) break;
    const { jobs } = api(`actions/runs/${run.id}/jobs?per_page=100`);
    waiting += jobs.filter((job) => job.status === 'queued').length;
    if (!jobs.length && run.status === 'queued') waiting += 1;
  }
  return waiting;
}

/** The command that starts the runs at once. A branch name is a stranger's text: only a plain one. */
export function startCommand(branch = '') {
  const ref = /^\w[\w./-]*$/.test(branch) ? branch : '<branch>';
  return `gh workflow run repeat-runs.yml --repo tmt-ninja/tmt --ref ${ref} -f ignore_queue=true`;
}

export function describePlan(selection, waiting, branch) {
  const count = selection.go.length + selection.ts.length;
  const run = count > 0 && waiting < QUEUE_LIMIT;
  const lines = [];
  for (const { dir, tests } of selection.go) lines.push(`Selected ${dir}: ${tests.join(', ')}`);
  for (const { file, tests } of selection.ts)
    lines.push(`Selected ${file}: lines ${tests.map((test) => test.line).join(', ')}`);
  for (const name of selection.untraced) lines.push(`Not traced to a test, run by hand: ${name}`);
  for (const name of selection.skipped) lines.push(`Left out: ${name}`);
  let skipped = '';
  if (!count) skipped = 'No added or changed process test was found. Nothing was run.';
  else if (!run)
    skipped = `Skipped, not passed: ${waiting} or more jobs wait for a runner (limit ${QUEUE_LIMIT}). To run it now: ${startCommand(branch)}`;
  if (skipped) lines.push(skipped);
  return { run, skipped, lines };
}

/** The tests `go test -list` names. A package with no file in this build has none. */
function listed(command, execute) {
  const result = execute(command);
  if (result.status === 0) return new Set(result.output.split('\n'));
  if (result.errors.includes('build constraints exclude all Go files')) return new Set();
  throw new Error(`${command.label} does not build:\n${result.output}${result.errors}`);
}

/**
 * What one run of every selected test is: the commands, and what of each did not pass. Go says
 * which build has a test. One with both is run ten times in nativecompat and once standalone; one
 * with a single build ten times there. One in neither is run ten times in the sharing build if that
 * has it. One with a build tag of its own is `unbuilt`: it is named, and nothing is proved.
 */
export function commands(selection, root, env, temp, execute) {
  const version = () => readFileSync(join(root, 'go/VERSION'), 'utf8').trim();
  const unbuilt = [];
  const go = selection.go.flatMap(({ dir, tests }) => {
    const command = (build, names, once = false) => ({
      build,
      once,
      label: `${dir} (${build})`,
      program: 'go',
      args: [
        'test',
        '-json',
        ...(build === 'standalone' ? [] : ['-tags', build]),
        '-count=1',
        '-timeout',
        '9m',
        '-run',
        `^(${names.join('|')})$`,
        `./${posix.relative('go', dir)}`,
      ],
      cwd: join(root, 'go'),
      env: {
        ...env,
        GOFLAGS: `-trimpath -ldflags=-X=github.com/tmt-ninja/tmt/go/internal/cli.Version=${version()}`,
      },
      ran: (output) => {
        const ended = (action) =>
          new Set(
            goEvents(output)
              .filter((event) => event.Action === action && event.Test)
              .map((event) => event.Test)
          );
        const [passed, skipped] = [ended('pass'), ended('skip')];
        return {
          missing: names.filter((name) => !passed.has(name) && !skipped.has(name)),
          skipped: names.filter((name) => skipped.has(name)).map((name) => `${dir}: ${name}`),
        };
      },
      text: (output) =>
        goEvents(output)
          .map((event) => event.Output ?? '')
          .join(''),
    });
    const has = (build) => {
      const list = command(build, tests);
      list.args.splice(list.args.indexOf('-run'), 1, '-list');
      list.args.splice(list.args.indexOf('-json'), 1);
      return listed(list, execute);
    };
    const native = has('nativecompat');
    const standalone = has('standalone');
    const neither = tests.filter((name) => !native.has(name) && !standalone.has(name));
    const sharing = neither.length ? has(SHARING) : new Set();
    const shared = neither.filter((name) => sharing.has(name));
    const alone = tests.filter((name) => standalone.has(name) && !native.has(name));
    const inNative = tests.filter((name) => native.has(name));
    for (const name of neither)
      if (!sharing.has(name)) unbuilt.push(`${dir}: ${name} (needs a build tag of its own)`);
    const both = inNative.filter((name) => standalone.has(name));
    return [
      inNative.length && command('nativecompat', inNative),
      both.length && command('standalone', both, true),
      alone.length && command('standalone', alone),
      shared.length && command(SHARING, shared),
    ].filter(Boolean);
  });
  const typescript = selection.ts.map(({ file, tests }, index) => {
    const report = join(temp, `repeat-${index}.json`);
    const name = posix.relative('typescript', file);
    return {
      build: 'nativecompat',
      once: false,
      label: name,
      program: 'pnpm',
      args: [
        'exec',
        'vp',
        'test',
        'run',
        '--config',
        'vitest.config.ts',
        '--reporter=default',
        '--reporter=json',
        `--outputFile=${report}`,
        name,
        '-t',
        tests.map((test) => `(?:${test.pattern})`).join('|'),
      ],
      cwd: join(root, 'typescript'),
      env,
      report,
      // `-t` that matches nothing still exits 0 and reports every test as skipped, so a test that
      // skips itself cannot be told from one that was not selected: both are red.
      ran: () => {
        const results = existsSync(report)
          ? JSON.parse(readFileSync(report, 'utf8')).testResults.flatMap(
              (entry) => entry.assertionResults
            )
          : [];
        const missing = tests
          .filter(
            (test) =>
              !results.some(
                (result) =>
                  result.status === 'passed' &&
                  new RegExp(test.pattern).test(
                    [...result.ancestorTitles, result.title].join(' > ')
                  )
              )
          )
          .map((test) => `line ${test.line}`);
        return { missing, skipped: [] };
      },
      text: (output) => output,
    };
  });
  return { list: [...go, ...typescript], unbuilt };
}

/** The runs one job makes, like `2 4 6`. Anything else is an error: no runs would be a green job. */
export function parseRuns(text = '') {
  const runs = text.split(' ').map(Number);
  const known = (run) => Number.isInteger(run) && run >= 1 && run <= RUNS;
  if (!runs.every(known) || new Set(runs).size !== runs.length)
    throw new Error(`RUNS names different runs from 1 to ${RUNS}, not: ${text}`);
  return runs;
}

/**
 * The given runs of every command, even runs under load; a `once` command only in run 1. A test that
 * skips itself here is no failure, but it is named: the check proved nothing about it.
 */
export function repeat({ list, unbuilt }, runs, { execute, load, print, now }) {
  const failures = [];
  const unproved = new Set(unbuilt);
  const share = `runs ${runs.join(', ')} of ${RUNS}, ${runs.filter(underLoad).length} under load`;
  print(`This job makes ${share}.`);
  for (const run of runs) {
    const busy = underLoad(run);
    const stop = busy ? load() : () => {};
    try {
      for (const command of list) {
        if (command.once && run !== 1) continue;
        if (command.report) rmSync(command.report, { force: true });
        const start = now();
        const result = execute(command);
        const { missing, skipped } =
          result.status === 0 ? command.ran(result.output) : { missing: [], skipped: [] };
        for (const name of skipped) unproved.add(`${name} (skips itself here)`);
        const failed = result.status !== 0 || missing.length > 0;
        const name = `run ${run}/${RUNS}${busy ? ' under load' : ''} ${command.label}`;
        print(`${failed ? 'FAIL' : 'pass'} ${name} ${((now() - start) / 1000).toFixed(1)}s`);
        if (!failed) continue;
        failures.push(name);
        if (missing.length) print(`Did not run and pass: ${missing.join(', ')}`);
        print(`::group::Log of ${name}`);
        print(command.text(result.output) + result.errors);
        print('::endgroup::');
      }
    } finally {
      stop();
    }
  }
  for (const name of unproved)
    print(`::warning title=Not proved, run these tests by hand::${name}`);
  print(
    failures.length
      ? `Red: ${share}; ${failures.length} failed: ${failures.join('; ')}`
      : `Green: ${share}${unproved.size ? `, without the ${unproved.size} tests named above` : ''}.`
  );
  return failures.length ? 1 : 0;
}

function underLoad(run) {
  return run % 2 === 0;
}

function busyProcesses() {
  const busy = Array.from({ length: availableParallelism() * 2 }, () =>
    spawn(process.execPath, ['-e', 'for(;;){}'], { stdio: 'ignore', timeout: RUN_TIMEOUT_MS * 2 })
  );
  return () => busy.forEach((child) => child.kill('SIGKILL'));
}

function execute({ program, args, cwd, env }) {
  const result = spawnSync(program, args, {
    cwd,
    env,
    encoding: 'utf8',
    maxBuffer: 256 * 1024 * 1024,
    timeout: RUN_TIMEOUT_MS,
    killSignal: 'SIGKILL',
  });
  return {
    status: result.status ?? 1,
    output: result.stdout ?? '',
    errors: `${result.stderr ?? ''}${result.error ? `\n${result.error.message}` : ''}`,
  };
}

function read(program, args, cwd) {
  const result = spawnSync(program, args, { cwd, encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 });
  if (result.status !== 0)
    throw new Error(`${program} ${args[0]} failed: ${result.stderr ?? result.error?.message}`);
  return result.stdout;
}

export function plan(
  env,
  root,
  now = Date.now(),
  api = (route) => JSON.parse(read('gh', ['api', `repos/${env.GITHUB_REPOSITORY}/${route}`], root))
) {
  const diff = read(
    'git',
    ['diff', '--no-renames', '-U0', '--src-prefix=a/', '--dst-prefix=b/', `${env.BASE_SHA}...HEAD`],
    root
  );
  const selection = selectRepeats(diff, {
    read: (path) =>
      existsSync(join(root, path)) ? readFileSync(join(root, path), 'utf8') : undefined,
    list: (dir) => readdirSync(join(root, dir)),
  });
  const selected = selection.go.length + selection.ts.length > 0;
  // Only a start by hand can set this; the workflow keeps it false for a pull request.
  const waiting = selected && env.IGNORE_QUEUE !== 'true' ? waitingJobs(api, now) : 0;
  return { selection, ...describePlan(selection, waiting, env.BRANCH) };
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const root = fileURLToPath(new URL('../../', import.meta.url));
  const [mode] = process.argv.slice(2);
  const env = process.env;
  if (mode === 'plan') {
    const { selection, run, skipped, lines } = plan(env, root);
    console.log(lines.join('\n'));
    if (skipped) console.log(`::warning title=Repeat runs not run::${skipped}`);
    for (const name of selection.untraced)
      console.log(`::warning title=Run these tests by hand::${name} is not traced to a test`);
    if (env.GITHUB_STEP_SUMMARY) appendFileSync(env.GITHUB_STEP_SUMMARY, `${lines.join('\n\n')}\n`);
    if (env.GITHUB_OUTPUT)
      appendFileSync(
        env.GITHUB_OUTPUT,
        [
          `run=${run}`,
          `go=${selection.go.length > 0}`,
          `ts=${selection.ts.length > 0}`,
          `selection=${JSON.stringify(selection)}`,
          '',
        ].join('\n')
      );
  } else if (mode === 'run') {
    const runs = parseRuns(env.RUNS);
    const testEnv = { ...env };
    // This job's own settings, not the tests'.
    delete testEnv.RUNS;
    delete testEnv.TMUX;
    delete testEnv.TMUX_PANE;
    const temp = env.RUNNER_TEMP ?? tmpdir();
    const work = commands(JSON.parse(env.SELECTION), root, testEnv, temp, execute);
    process.exitCode = repeat(work, runs, {
      execute,
      load: busyProcesses,
      print: (line) => console.log(line),
      now: Date.now,
    });
  } else {
    console.error('usage: repeat-runs.mjs plan|run');
    process.exitCode = 2;
  }
}
