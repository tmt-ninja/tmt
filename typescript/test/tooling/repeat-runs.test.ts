import { execFileSync, spawnSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vite-plus/test';
import {
  commands,
  describePlan,
  parseRuns,
  plan,
  repeat,
  RUNS,
} from '../../scripts/repeat-runs.mjs';
import {
  changedLines,
  GO_HELPER_PATHS,
  selectGoTests,
  selectRepeats,
  selectTsTests,
  startsPrograms,
} from '../../scripts/repeat-select.mjs';

const none = { go: [], ts: [], untraced: [], skipped: [] };
const lines = (...numbers: number[]) => new Set(numbers);

const TS = [
  "import { helperless } from './other.js';", // 1
  'const port = () => 1;', // 2
  'const start = () => port();', // 3
  'const unused = 2;', // 4
  "describe('the door', () => {", // 5
  '  beforeEach(() => {});', // 6
  "  it('opens', () => start());", // 7
  "  it.each([1])('closes %s times (%d)', () => {});", // 8
  '});', // 9
  'it(`stays ${state}`, () => {});', // 10
  'it(named, () => {});', // 11
].join('\n');

describe('which TypeScript tests changed (#8939)', () => {
  const select = (...changed: number[]) => {
    const { tests, untraced } = selectTsTests(TS, lines(...changed));
    return { at: tests.map((test) => test.line), patterns: tests.map((t) => t.pattern), untraced };
  };

  it('names the changed test with its suite, and any row or template value', () => {
    expect(select(8).patterns).toEqual(['^the door > closes .* times \\(.*\\)$']);
    expect(select(10).patterns).toEqual(['^stays .*$']);
    expect(select(1).at).toEqual([]);
  });

  it('follows a helper to the tests that name it, and a hook to its suite', () => {
    expect(select(2).at).toEqual([7]);
    expect(select(6).at).toEqual([7, 8]);
  });

  it('names what it cannot follow instead of guessing', () => {
    expect(select(4)).toMatchObject({ at: [], untraced: ['unused'] });
    expect(select(11)).toMatchObject({ at: [], untraced: ['test at line 11 (computed title)'] });
  });
});

const GO = [
  'package door', // 1
  'func serve() int {', // 2
  '\treturn 1', // 3
  '}', // 4
  'func wait() { serve() }', // 5
  'func TestOpens(t *testing.T) {', // 6
  '\twait()', // 7
  '}', // 8
  'func TestCloses(t *testing.T) {}', // 9
  'func alone() {}', // 10
].join('\n');

describe('which Go tests changed (#8939)', () => {
  const select = (line: number) =>
    selectGoTests(
      [{ path: 'go/door/a_test.go', source: GO }],
      new Map([['go/door/a_test.go', lines(line)]])
    );

  it('names a changed test, and the tests that reach a changed helper', () => {
    expect(select(9)).toEqual({ tests: ['TestCloses'], untraced: [], wide: [] });
    expect(select(3)).toEqual({ tests: ['TestOpens'], untraced: [], wide: [] });
    expect(select(10)).toEqual({ tests: [], untraced: ['alone'], wide: [] });
  });

  it('leaves the tests of a helper that many use to the ordinary shards', () => {
    const source = (users: number) =>
      [
        'func serve() {}',
        ...Array.from({ length: users }, (_, n) => `func TestUser${n}(t *testing.T) { serve() }`),
      ].join('\n');
    const both = (users: number) =>
      selectGoTests(
        [{ path: 'a_test.go', source: source(users) }],
        new Map([['a_test.go', lines(1, 2)]])
      );
    expect(both(5)).toMatchObject({ wide: [] });
    expect(both(5).tests).toHaveLength(5);
    expect(both(6)).toEqual({
      tests: ['TestUser0'],
      untraced: [],
      wide: ['serve (6 tests use it)'],
    });
    const suite = [
      'const start = () => 1;',
      ...Array.from({ length: 6 }, (_, n) => `it('t${n}', () => start());`),
    ].join('\n');
    expect(selectTsTests(suite, lines(1, 3))).toMatchObject({
      tests: [{ line: 3 }],
      wide: ['start (6 tests use it)'],
    });
  });
});

describe('the selection over a real diff (#8939)', () => {
  it('reads git, keeps tests that start programs, and reports a changed support file', () => {
    const root = mkdtempSync(path.join(os.tmpdir(), 'tmt-repeat-'));
    try {
      const git = (...args: string[]) =>
        execFileSync('git', ['-c', 'user.name=t', '-c', 'user.email=t@t', ...args], {
          cwd: root,
          encoding: 'utf8',
        });
      const write = (file: string, text: string) => {
        mkdirSync(path.dirname(path.join(root, file)), { recursive: true });
        writeFileSync(path.join(root, file), text);
      };
      git('init', '-q');
      git('commit', '-q', '--allow-empty', '-m', 'base');
      write(
        'typescript/test/tooling/a.test.ts',
        "import '../support/run.js';\nit('runs', () => {});\n"
      );
      write('typescript/test/support/run.ts', "import 'node:child_process';\n");
      write('typescript/test/tooling/b.test.ts', "it('adds', () => {});\n");
      git('add', '.');
      git('commit', '-q', '-m', 'head');
      const read = (file: string) => {
        try {
          return readFileSync(path.join(root, file), 'utf8');
        } catch {
          return undefined;
        }
      };
      const diff = git('diff', '-U0', '--src-prefix=a/', '--dst-prefix=b/', 'HEAD~1...HEAD');
      expect(selectRepeats(diff, { read, list: () => [] })).toEqual({
        go: [],
        ts: [
          { file: 'typescript/test/tooling/a.test.ts', tests: [{ line: 2, pattern: '^runs$' }] },
        ],
        untraced: ['typescript/test/support/run.ts'],
        skipped: ['typescript/test/tooling/b.test.ts (starts no program)'],
      });
      expect(startsPrograms('typescript/test/tooling/b.test.ts', read)).toBe(false);
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  });

  it('marks the lines around a removal, so a shortened test still counts', () => {
    expect(changedLines('+++ b/a\n@@ -3,2 +2,0 @@\n').get('a')).toEqual(lines(2, 3));
    expect(changedLines('+++ b/a\n@@ -3 +3,2 @@\n').get('a')).toEqual(lines(3, 4));
  });
});

describe('what the workflow starts for and compares with (#8939)', () => {
  const workflow = readFileSync(
    new URL('../../../.github/workflows/repeat-runs.yml', import.meta.url),
    'utf8'
  );

  it('compares a pull request with the main it was merged into, not an older one', () => {
    expect(workflow).toContain(
      "BASE_SHA: ${{ github.event_name == 'pull_request' && 'HEAD^1' || 'origin/main' }}"
    );
    expect(workflow).not.toMatch(/\$\{\{[^}]*base\.sha/);
  });

  it('needs two levels of history for a pull request, and fails with one', () => {
    const select = workflow.split('\n  select:\n')[1].split('\n  repeat:\n')[0];
    expect(select.match(/^ +fetch-depth: .*$/gm)).toEqual([
      "          fetch-depth: ${{ github.event_name == 'pull_request' && 2 || 0 }}",
    ]);
    const root = mkdtempSync(path.join(os.tmpdir(), 'tmt-repeat-depth-'));
    try {
      const origin = path.join(root, 'origin');
      const git = (cwd: string, ...args: string[]) =>
        execFileSync('git', ['-c', 'user.name=t', '-c', 'user.email=t@t', ...args], {
          cwd,
          stdio: 'pipe',
        });
      const commit = (name: string, body: string) => {
        const file = `typescript/test/tooling/${name}.test.ts`;
        mkdirSync(path.join(origin, path.dirname(file)), { recursive: true });
        writeFileSync(
          path.join(origin, file),
          `import 'node:child_process';\nit('${name}', () => {${body}});\n`
        );
        git(origin, 'add', '.');
        git(origin, 'commit', '-q', '-m', name);
      };
      git(root, 'init', '-q', '--initial-branch=main', origin);
      commit('shared', '');
      git(origin, 'checkout', '-q', '-b', 'topic');
      commit('mine', '');
      commit('shared', ' topic(); ');
      git(origin, 'checkout', '-q', 'main');
      commit('theirs', '');
      git(origin, 'merge', '-q', '--no-ff', '-m', 'merge', 'topic');
      const selected = (depth?: number) => {
        const clone = path.join(root, `depth-${depth}`);
        const cut = depth ? [`--depth=${depth}`] : [];
        git(root, 'clone', '-q', ...cut, `file://${origin}`, clone);
        return plan({ BASE_SHA: 'HEAD^1', BRANCH: 'topic', IGNORE_QUEUE: 'true' }, clone).selection;
      };
      const whole = selected();
      expect(whole.ts.map(({ file }) => path.basename(file))).toEqual([
        'mine.test.ts',
        'shared.test.ts',
      ]);
      expect(selected(2)).toEqual(whole);
      expect(() => selected(1)).toThrow('git diff failed');
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  });

  it('names every shared Go helper package, as the selection does', () => {
    const paths = [...workflow.matchAll(/^      - '([^']+)'$/gm)].map((match) => match[1]);
    expect(paths).toEqual(['**/*_test.go', 'typescript/test/**', ...GO_HELPER_PATHS]);
    for (const file of ['go/test/clitest/a.go', 'go/test/tmuxtest/a.go', 'go/test/fixtures/x/a.go'])
      expect(
        selectRepeats(`+++ b/${file}\n@@ -1 +1 @@\n`, { read: () => '', list: () => [] }).untraced
      ).toEqual([file]);
  });
});

describe('when the runs happen (#8939)', () => {
  const selection = { ...none, go: [{ dir: 'go/door', tests: ['TestOpens'] }] };
  const now = Date.parse('2026-12-24T00:00:00Z');
  const queue = (jobs: number) => (route: string) =>
    route.includes('/jobs')
      ? { jobs: Array.from({ length: jobs }, () => ({ status: 'queued' })) }
      : {
          workflow_runs: route.includes('status=queued')
            ? [
                { id: 1, status: 'queued', created_at: '2026-12-23T23:00:00Z' },
                { id: 2, status: 'queued', created_at: '2026-11-01T00:00:00Z' },
              ]
            : [],
        };

  it('says skipped, not passed, at 60 waiting jobs', () => {
    expect(describePlan(selection, 59)).toMatchObject({ run: true, skipped: '' });
    expect(describePlan(selection, 60)).toMatchObject({ run: false });
    expect(describePlan(selection, 60).skipped).toContain('Skipped, not passed');
    expect(describePlan(none, 0)).toMatchObject({ run: false });
  });

  it('names the command that runs it now', () => {
    expect(describePlan(selection, 60, 'me/fix-1.2').skipped).toContain(
      'To run it now: gh workflow run repeat-runs.yml --repo tmt-ninja/tmt --ref me/fix-1.2 -f ignore_queue=true'
    );
  });

  it('ignores the queue only when a start by hand asks for it', () => {
    const root = mkdtempSync(path.join(os.tmpdir(), 'tmt-repeat-'));
    try {
      const git = (...args: string[]) =>
        execFileSync('git', ['-c', 'user.name=t', '-c', 'user.email=t@t', ...args], { cwd: root });
      git('init', '-q');
      git('commit', '-q', '--allow-empty', '-m', 'base');
      const file = 'typescript/test/tooling/a.test.ts';
      mkdirSync(path.join(root, path.dirname(file)), { recursive: true });
      writeFileSync(path.join(root, file), "import 'node:child_process';\nit('runs', () => {});\n");
      git('add', '.');
      git('commit', '-q', '-m', 'head');
      const busy = (ignore: string) => {
        let calls = 0;
        const api = (route: string) => {
          calls += 1;
          return queue(60)(route);
        };
        const env = { BASE_SHA: 'HEAD~1', BRANCH: 'mine', IGNORE_QUEUE: ignore };
        const { run, skipped } = plan(env, root, now, api);
        return { run, skipped, asked: calls > 0 };
      };
      expect(busy('true')).toEqual({ run: true, skipped: '', asked: false });
      expect(busy('false')).toMatchObject({ run: false, asked: true });
      expect(busy('false').skipped).toContain('--ref mine -f ignore_queue=true');
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
    const workflow = readFileSync(
      new URL('../../../.github/workflows/repeat-runs.yml', import.meta.url),
      'utf8'
    );
    expect(workflow).toMatch(
      /ignore_queue:\n +description: .+\n +type: boolean\n +default: false\n/
    );
    expect(workflow).toContain(
      "IGNORE_QUEUE: ${{ github.event_name == 'workflow_dispatch' && inputs.ignore_queue }}"
    );
  });
});

describe('the ten runs (#8939)', () => {
  const root = fileURLToPath(new URL('../../../', import.meta.url));
  // What `go test -list` names in each build.
  const commandsFor = (
    tests: string[],
    native: string[],
    standalone: string[] | string,
    sharing: string[] = []
  ) =>
    commands(
      { ...none, go: [{ dir: 'go/internal/adapters/storage', tests }] },
      root,
      {},
      os.tmpdir(),
      (command) => {
        const names = { nativecompat: native, standalone, 'nativecompat,colabshare': sharing }[
          command.build
        ];
        return typeof names === 'string'
          ? { status: 1, output: '', errors: names }
          : { status: 0, output: [...names, 'ok'].join('\n'), errors: '' };
      }
    );
  const work = commandsFor(['TestOpens'], ['TestOpens'], ['TestOpens']);
  const shape = (...builds: Parameters<typeof commandsFor>) =>
    commandsFor(...builds).list.map((command) => [
      command.build,
      command.once,
      command.args[command.args.indexOf('-run') + 1],
    ]);
  const passed = JSON.stringify({ Action: 'pass', Test: 'TestOpens' });
  const workflow = readFileSync(path.join(root, '.github/workflows/repeat-runs.yml'), 'utf8');
  const jobs = [...workflow.matchAll(/^ +- runs: (.+)\n( +load: ' under load'\n)?/gm)].map(
    ([, runs, load]) => ({ runs: parseRuns(runs), load: Boolean(load) })
  );
  const all = Array.from({ length: RUNS }, (_, index) => index + 1);
  const run = (status: (call: number) => number, output = passed, runs = all) => {
    const printed: string[] = [];
    let loaded = 0;
    let calls = 0;
    const builds: string[] = [];
    const code = repeat(work, runs, {
      execute: (command) => {
        builds.push(command.build);
        return { status: status(++calls), output, errors: 'trace' };
      },
      load: () => {
        loaded += 1;
        return () => {};
      },
      print: (line) => printed.push(line),
      now: () => 0,
    });
    return { code, loaded, builds, printed: printed.join('\n') };
  };

  it('runs nativecompat ten times, half under load, and the standalone build once', () => {
    const result = run(() => 0);
    expect(result.code).toBe(0);
    expect(result.loaded).toBe(5);
    expect(result.builds.filter((build) => build === 'nativecompat')).toHaveLength(10);
    expect(result.builds.filter((build) => build === 'standalone')).toHaveLength(1);
  });

  it('shares the ten runs out over the jobs, each made once and five under load (#9527)', () => {
    expect(jobs.length).toBeGreaterThan(1);
    expect(jobs.flatMap((job) => job.runs).sort((a, b) => a - b)).toEqual(all);
    const results = jobs.map((job) => run(() => 0, passed, job.runs));
    const builds = results.flatMap((result) => result.builds);
    expect(builds.filter((build) => build === 'nativecompat')).toHaveLength(10);
    expect(builds.filter((build) => build === 'standalone')).toHaveLength(1);
    // A job's name says "under load" for all its runs or for none.
    expect(results.map((result) => result.loaded)).toEqual(
      jobs.map((job) => (job.load ? job.runs.length : 0))
    );
    expect(results.reduce((sum, result) => sum + result.loaded, 0)).toBe(5);
    expect(workflow).toContain('name: Runs ${{ matrix.runs }} of 10 of');
    expect(workflow).toContain('RUNS: ${{ matrix.runs }}\n');
    expect(workflow).toContain('fail-fast: false\n');
  });

  it('says which runs a job makes, before them and in its result', () => {
    const { printed } = run(() => 0, passed, [2, 4, 6]);
    expect(printed.split('\n')[0]).toBe('This job makes runs 2, 4, 6 of 10, 3 under load.');
    expect(printed).toContain('Green: runs 2, 4, 6 of 10, 3 under load.');
    expect(run(() => 1, passed, [8, 10]).printed).toContain('Red: runs 8, 10 of 10, 2 under load;');
  });

  it('refuses a share that names no run, an unknown one or one twice', () => {
    for (const text of [undefined, '', '0', '11', '1 1', '1.5', '2 4 ', '1,3', 'all'])
      expect(() => parseRuns(text), text).toThrow('RUNS names');
  });

  it('runs a test only in the builds that have it', () => {
    expect(shape(['TestA'], ['TestA'], [])).toEqual([['nativecompat', false, '^(TestA)$']]);
    expect(shape(['TestA'], [], ['TestA'])).toEqual([['standalone', false, '^(TestA)$']]);
    expect(shape(['TestA', 'TestB'], ['TestA'], ['TestA', 'TestB'])).toEqual([
      ['nativecompat', false, '^(TestA)$'],
      ['standalone', true, '^(TestA)$'],
      ['standalone', false, '^(TestB)$'],
    ]);
    const only = 'build constraints exclude all Go files in storage';
    expect(shape(['TestA'], ['TestA'], only)).toEqual([['nativecompat', false, '^(TestA)$']]);
  });

  it('runs a test that only the build with page sharing has ten times there', () => {
    expect(shape(['TestA', 'TestShare'], ['TestA'], [], ['TestA', 'TestShare'])).toEqual([
      ['nativecompat', false, '^(TestA)$'],
      ['nativecompat,colabshare', false, '^(TestShare)$'],
    ]);
    const [command] = commandsFor(['TestShare'], [], [], ['TestShare']).list;
    expect(command.args.join(' ')).toContain('-tags nativecompat,colabshare');
  });

  it('names a test that needs a build tag of its own, and does not run it', () => {
    const { list, unbuilt } = commandsFor(['TestA', 'TestLive'], ['TestA'], []);
    expect(list.map((command) => command.args.at(-2))).toEqual(['^(TestA)$']);
    expect(unbuilt).toEqual([expect.stringContaining('TestLive (needs a build tag of its own)')]);
  });

  it('is not red for a test that skips itself, but says that nothing is proved', () => {
    const result = run(() => 0, JSON.stringify({ Action: 'skip', Test: 'TestOpens' }));
    expect(result.code).toBe(0);
    expect(result.printed.match(/::warning title=Not proved/g)).toHaveLength(1);
    expect(result.printed).toContain('TestOpens (skips itself here)');
    expect(result.printed).toContain('without the 1 tests named above');
  });

  it('is red when a build does not compile', () => {
    expect(() => shape(['TestA'], ['TestA'], 'undefined: missing')).toThrow('does not build');
  });

  it('is red after one failure in ten, with that log and every other run made', () => {
    const result = run((call) => (call === 5 ? 1 : 0));
    expect(result.code).toBe(1);
    expect(result.builds).toHaveLength(11);
    expect(result.printed).toContain('FAIL run 4/10 under load');
    expect(result.printed).toContain('trace');
  });

  it('selects a test inside a suite in the way the real vitest does', () => {
    const file = 'typescript/test/tooling/repeat-runs.test.ts';
    const source = readFileSync(path.join(root, file), 'utf8');
    const line = source.split('\n').findIndex((text) => text.includes("it('marks the lines")) + 1;
    const { tests } = selectTsTests(source, lines(line));
    expect(tests).toHaveLength(1);
    const temp = mkdtempSync(path.join(os.tmpdir(), 'tmt-repeat-'));
    try {
      const [command] = commands(
        { ...none, ts: [{ file, tests }] },
        root,
        process.env,
        temp,
        () => ({ status: 1, output: '', errors: '' })
      ).list;
      // The job starts it with `pnpm exec`; the arguments after that are the subject here.
      expect(command!.args.slice(0, 2)).toEqual(['exec', 'vp']);
      const result = spawnSync(
        path.join(command!.cwd, 'node_modules/.bin/vp'),
        command!.args.slice(2),
        { cwd: command!.cwd, encoding: 'utf8' }
      );
      expect(result.status, result.stdout + result.stderr).toBe(0);
      expect(command!.ran(result.stdout)).toEqual({ missing: [], skipped: [] });
    } finally {
      rmSync(temp, { recursive: true, force: true });
    }
  });

  it('is red when a selected test did not run', () => {
    const result = run(() => 0, '');
    expect(result.code).toBe(1);
    expect(result.printed).toContain('Did not run and pass: TestOpens');
  });
});
