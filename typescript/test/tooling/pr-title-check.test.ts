import { execFileSync, spawnSync, type SpawnSyncReturns } from 'node:child_process';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it, vi } from 'vite-plus/test';
import { writeExecutable } from '../support/executable-fixture.mjs';
import { componentMap, runCiScope } from '../../scripts/ci-scope.mjs';
import {
  CONVENTIONAL_PR_TYPES,
  checkPullRequestTitle,
  checkQueueTitles,
  conventionalPrTitle,
  pendingQueueSubjects,
  type QueueReader,
} from '../../scripts/pr-title-check.mjs';

const root = fileURLToPath(new URL('../../../', import.meta.url));
const head = 'a'.repeat(40);
const base = 'b'.repeat(40);
const earlier = 'c'.repeat(40);
const event = { merge_group: { head_sha: head, base_sha: earlier } };
// Exact non-conventional titles read via REST from #993/#1034 on 2026-10-02.
const lostTitles = [
  'Freeze Office releases and official extension acquisition',
  'Squad board: completed-request token rate meter',
];
const row = (sha: string, title: string, number: number) => `${sha}\t${title} (#${number})`;
function reader(log: string): QueueReader {
  return {
    git(args) {
      if (args[0] === 'merge-base') {
        expect(args).toEqual(['merge-base', '--all', 'refs/remotes/origin/main', head]);
        return base;
      }
      expect(args).toEqual(['log', '--reverse', '--format=%H%x09%s', `${base}..${head}`]);
      return log;
    },
  };
}

describe('conventional squash title syntax', () => {
  it('has exactly the approved immutable policy and accepts every approved type', () => {
    expect(CONVENTIONAL_PR_TYPES).toEqual([
      'feat',
      'fix',
      'perf',
      'revert',
      'refactor',
      'docs',
      'test',
      'ci',
      'chore',
      'build',
    ]);
    expect(Object.isFrozen(CONVENTIONAL_PR_TYPES)).toBe(true);
    for (const type of CONVENTIONAL_PR_TYPES) {
      expect(conventionalPrTitle(`${type}: change`)).toBe(true);
      expect(conventionalPrTitle(`${type}(scope)!: change`)).toBe(true);
    }
  });
  it.each([
    'fix: repair lock',
    'feat(cli): add option',
    'docs(site): change text',
    'chore(main): release 5.0.0-alpha.40',
    'feat!: change contract',
    'refactor(core)!: change contract',
    'test(process): cover lifecycle (#123)',
  ])('accepts %s', (title) => expect(conventionalPrTitle(title)).toBe(true));
  it.each([
    ...lostTitles,
    '',
    'fix repair lock',
    'fix:',
    'fix: ',
    'fix:  leading space',
    'fix(): empty scope',
    'fix(core: unclosed scope',
    'fix(core))!: extra parenthesis',
    'fix(core)!!: duplicate marker',
    'fix: first\nsecond',
    'fux: typo',
    'feature: unknown type',
    'fix-other: unapproved type',
    'Fix: capitalized type',
  ])('reports %s', (title) => expect(conventionalPrTitle(title)).toBe(false));
  it('rejects missing title data', () => expect(conventionalPrTitle(undefined)).toBe(false));
});

describe('shared cumulative queue subject evidence', () => {
  it('reports earlier invalid subjects despite a conventional tip and the later event base', () => {
    const source = reader(
      [row(earlier, lostTitles[0], 993), row(head, 'docs(site): update text', 1035)].join('\n')
    );
    expect(checkQueueTitles({ event, reader: source })).toEqual({
      checked: 2,
      findings: [{ sha: earlier, title: lostTitles[0], number: 993 }],
    });
  });
  it('removes only the final GitHub suffix, preserving title references', () => {
    expect(
      pendingQueueSubjects({ event, reader: reader(row(head, 'fix: retain (#99)', 100)) })
    ).toEqual([{ sha: head, title: 'fix: retain (#99)', number: 100 }]);
    expect(
      checkQueueTitles({ event, reader: reader(row(head, 'fix: retain (#99)', 100)) })
    ).toEqual({ checked: 1, findings: [] });
  });
  it('rejects missing, malformed and oversized evidence at the shared reader boundary', () => {
    for (const log of [
      '',
      'invalid',
      row('invalid', 'fix: change', 1),
      `${head}\tno PR suffix`,
      Array.from({ length: 41 }, (_, i) => row(head, 'fix: change', i + 1)).join('\n'),
    ]) {
      expect(() => pendingQueueSubjects({ event, reader: reader(log) })).toThrow();
    }
    expect(() => pendingQueueSubjects({ event: {}, reader: reader('') })).toThrow('event data');
    for (const evidence of ['', 'not a sha', `${base}\n${earlier}`]) {
      expect(() => pendingQueueSubjects({ event, reader: { git: () => evidence } })).toThrow(
        'cumulative queue base'
      );
    }
  });
});

function reportFixture(
  run: (context: {
    directory: string;
    invoke: (options?: {
      log?: string;
      gitStatus?: number;
      summaryDirectory?: boolean;
      missingSummary?: boolean;
      missingEvent?: boolean;
      eventName?: string;
      missingToken?: boolean;
      reportOnly?: boolean;
      extraArgs?: string[];
    }) => { result: SpawnSyncReturns<string>; summary: string };
  }) => void
) {
  const directory = mkdtempSync(path.join(tmpdir(), 'tmt-pr-title-report-'));
  try {
    writeExecutable(
      path.join(directory, 'git'),
      `#!${process.execPath}\nconst fs = require('node:fs');\nif (process.env.GIT_FIXTURE_STATUS !== '0') process.exit(Number(process.env.GIT_FIXTURE_STATUS));\nconsole.log(process.argv[2] === 'merge-base' ? '${base}' : fs.readFileSync(process.env.GIT_FIXTURE_LOG, 'utf8'));\n`,
      0o700
    );
    // Any accidental REST/GraphQL title read makes this fixture fail visibly.
    writeExecutable(
      path.join(directory, 'gh'),
      '#!/bin/sh\necho unexpected-REST >&2\nexit 29\n',
      0o700
    );
    const eventPath = path.join(directory, 'event.json');
    writeFileSync(eventPath, JSON.stringify(event));
    const invoke = (
      options: {
        log?: string;
        gitStatus?: number;
        summaryDirectory?: boolean;
        missingSummary?: boolean;
        missingEvent?: boolean;
        eventName?: string;
        missingToken?: boolean;
        reportOnly?: boolean;
        extraArgs?: string[];
      } = {}
    ) => {
      const summaryPath = options.summaryDirectory ? directory : path.join(directory, 'summary');
      if (!options.summaryDirectory) writeFileSync(summaryPath, '');
      const logPath = path.join(directory, 'log');
      writeFileSync(logPath, options.log ?? row(head, 'fix: change', 1));
      const result = spawnSync(
        process.execPath,
        [
          path.join(root, 'typescript/scripts/pr-title-check.mjs'),
          ...(options.reportOnly === false ? [] : ['--report-only']),
          ...(options.extraArgs ?? []),
        ],
        {
          env: {
            ...process.env,
            PATH: `${directory}:${process.env.PATH}`,
            GITHUB_REPOSITORY: 'pj-tmt/tmt',
            GITHUB_TOKEN: options.missingToken ? '' : 'fixture',
            GITHUB_EVENT_NAME: options.eventName ?? 'merge_group',
            GITHUB_EVENT_PATH: options.missingEvent ? path.join(directory, 'missing') : eventPath,
            GITHUB_STEP_SUMMARY: options.missingSummary ? '' : summaryPath,
            GIT_FIXTURE_LOG: logPath,
            GIT_FIXTURE_STATUS: String(options.gitStatus ?? 0),
          },
          encoding: 'utf8',
          timeout: 5000,
        }
      );
      return {
        result,
        summary:
          options.summaryDirectory || options.missingSummary
            ? ''
            : readFileSync(summaryPath, 'utf8'),
      };
    };
    run({ directory, invoke });
  } finally {
    rmSync(directory, { recursive: true, force: true });
  }
}

describe('real report-only command exit status and job summary', () => {
  it('writes both historical findings and exits zero so the step cannot fail the group', () =>
    reportFixture(({ invoke }) => {
      const { result, summary } = invoke({
        log: [row(earlier, lostTitles[0], 993), row(head, lostTitles[1], 1034)].join('\n'),
      });
      expect(result.status).toBe(0);
      expect(result.signal).toBeNull();
      expect(result.stderr).toBe('');
      expect(result.stdout).toBe(summary);
      expect(summary).toContain('2 finding(s)');
      for (const title of lostTitles) expect(summary).toContain(title);
      expect(summary).toContain(earlier);
      expect(summary).toContain('Findings do not fail this merge group');
    }));
  it('writes a clean report for conventional titles and exits zero', () =>
    reportFixture(({ invoke }) => {
      const { result, summary } = invoke();
      expect(result.status).toBe(0);
      expect(summary).toContain('Checked 1 queued title(s); 0 finding(s)');
    }));
  it('reports unavailable evidence while remaining zero for the entire observation phase', () =>
    reportFixture(({ invoke }) => {
      for (const options of [
        { log: '' },
        { log: 'invalid' },
        { gitStatus: 2 },
        { missingEvent: true },
      ]) {
        const { result, summary } = invoke(options);
        expect(result.status).toBe(0);
        expect(result.signal).toBeNull();
        expect(summary).toContain('Title evidence unavailable');
        expect(summary).toContain('does not fail the merge group');
      }
    }));
  it('refuses an unsupported event instead of reporting a clean result', () =>
    reportFixture(({ invoke }) => {
      const { result } = invoke({ eventName: 'push' });
      expect(result.status).toBe(1);
      expect(result.stdout).toContain('runs only on pull requests and merge groups');
    }));
  it('reads local queue evidence without any token or REST title reads', () =>
    reportFixture(({ invoke }) => {
      const { result, summary } = invoke({ missingToken: true });
      expect(result.status).toBe(0);
      expect(summary).toContain('Checked 1 queued title(s); 0 finding(s)');
    }));
  it('keeps summary I/O failures non-blocking and retains the report in stdout', () =>
    reportFixture(({ invoke }) => {
      for (const options of [{ summaryDirectory: true }, { missingSummary: true }]) {
        const { result } = invoke(options);
        expect(result.status).toBe(0);
        expect(result.stdout).toContain('Conventional PR titles (report-only)');
        expect(result.stderr).toContain('Title report summary unavailable');
      }
    }));
  it('escapes untrusted title markup in the job summary', () =>
    reportFixture(({ invoke }) => {
      const { result, summary } = invoke({ log: row(head, '<img src=x> & title', 1) });
      expect(result.status).toBe(0);
      expect(summary).toContain('&lt;img src=x&gt; &amp; title');
      expect(summary).not.toContain('<img');
    }));
});

describe('required cumulative merge-group title gate', () => {
  it('rejects an earlier invalid squash subject despite a valid tip', () =>
    reportFixture(({ invoke }) => {
      const { result, summary } = invoke({
        reportOnly: false,
        log: [
          row(earlier, 'feature(remote): unapproved type', 993),
          row(head, 'fix: valid tip', 1035),
        ].join('\n'),
      });
      expect(result.status).toBe(1);
      expect(result.signal).toBeNull();
      expect(summary).toContain('Checked 2 queued title(s); 1 finding(s)');
      expect(summary).toContain('PR #993');
      expect(summary).toContain(earlier);
      expect(summary).toContain('feature(remote): unapproved type');
      expect(summary).toContain('Expected type(scope)?: subject');
      expect(summary).toContain('Approved types:');
      expect(summary).not.toContain('report-only');
    }));
  it('passes the same cumulative range after correcting its offending subject', () =>
    reportFixture(({ invoke }) => {
      const { result, summary } = invoke({
        reportOnly: false,
        missingToken: true,
        log: [
          row(earlier, 'feat(remote): approved type', 993),
          row(head, 'fix: valid tip', 1035),
        ].join('\n'),
      });
      expect(result.status).toBe(0);
      expect(result.stderr).toBe('');
      expect(summary).toContain('Checked 2 queued title(s); 0 finding(s)');
    }));
  it('fails closed on missing or malformed queue evidence', () =>
    reportFixture(({ invoke }) => {
      for (const options of [
        { log: '' },
        { log: 'invalid' },
        { gitStatus: 2 },
        { missingEvent: true },
      ]) {
        const { result, summary } = invoke({ ...options, reportOnly: false });
        expect(result.status).toBe(1);
        expect(summary).toContain('Title evidence unavailable');
        expect(summary).toContain('fails closed');
      }
    }));
  it('refuses unknown arguments and report-only on a pull-request event', () =>
    reportFixture(({ invoke }) => {
      const unknown = invoke({ reportOnly: false, extraArgs: ['--unknown'] }).result;
      expect(unknown.status).toBe(1);
      expect(unknown.stdout).toContain('Usage: pr-title-check.mjs [--report-only]');
      const extra = invoke({ extraArgs: ['--unknown'] }).result;
      expect(extra.status).toBe(1);
      const pull = invoke({ eventName: 'pull_request' }).result;
      expect(pull.status).toBe(1);
      expect(pull.stdout).toContain('--report-only is available only for merge groups');
    }));
  it('does not let missing job-summary storage change the title decision', () =>
    reportFixture(({ invoke }) => {
      for (const options of [{ summaryDirectory: true }, { missingSummary: true }]) {
        expect(invoke({ ...options, reportOnly: false }).result.status).toBe(0);
        const invalid = invoke({
          ...options,
          reportOnly: false,
          log: row(head, 'fux: typo', 1),
        }).result;
        expect(invalid.status).toBe(1);
        expect(invalid.stdout).toContain('fux: typo');
        expect(invalid.stderr).toContain('Title report summary unavailable');
      }
    }));
});

// Real released component roots from the checked-in map, so a map change is noticed here.
const remotePath = 'go/internal/remotecmd/run.go';
describe('pull-request title gate', () => {
  const map = componentMap();
  const check = (title: string, paths: string[]) => checkPullRequestTitle({ title, paths, map });
  it('rejects a non-conventional title on a released component and names it', () => {
    const result = check('Keep Remote door origins stable and add status', [remotePath]);
    expect(result.ok).toBe(false);
    expect(result.components).toContain('tmt-remote');
  });
  it('requires the same conventional title off released paths and with no changed paths', () => {
    expect(check('fix(tmt-remote): keep door origins stable', [remotePath]).ok).toBe(true);
    for (const paths of [
      ['extensions/tmt-remote/typescript/browser-addon/README.md'],
      ['extensions/tmt-remote/typescript/browser-addon/src/popup.css'],
      [],
    ]) {
      expect(check('fix(remote): use Palette B radius tokens in add-on popup', paths)).toEqual({
        components: [],
        ok: true,
      });
      for (const title of [
        'style(remote): use Palette B radius tokens in add-on popup',
        'Reword the browser addon readme',
        '',
      ]) {
        expect(check(title, paths)).toEqual({ components: [], ok: false });
      }
    }
  });
  it('rejects an empty or capitalized title when a released component changes', () => {
    for (const title of ['', 'Squad: capitalized type', 'fux: typo', 'feature(cli): unknown type'])
      expect(check(title, ['rust/crates/tmt-cli/src/main.rs']).ok).toBe(false);
  });
});

function gateFixture(
  run: (
    invoke: (options: {
      title: string;
      files: string[];
      restStatus?: number;
      restResponse?: string;
      subjects?: string[];
    }) => SpawnSyncReturns<string> & { summary: string }
  ) => void
) {
  const directory = mkdtempSync(path.join(tmpdir(), 'tmt-pr-title-gate-'));
  try {
    writeExecutable(
      path.join(directory, 'git'),
      `#!${process.execPath}\nconst fs = require('node:fs');\nif (process.argv.slice(2).join(' ') === 'log --format=%s ${base}..${head} --') { process.stdout.write(process.env.GIT_FIXTURE_SUBJECTS); process.exit(0); }\nif (process.argv[2] !== 'diff' || process.argv[5] !== '-z' || process.argv[6] !== '${base}...${head}') process.exit(2);\nprocess.stdout.write(fs.readFileSync(process.env.GIT_FIXTURE_FILES, 'utf8'));\n`,
      0o700
    );
    // The event payload carries a stale title; only REST holds the current one.
    writeExecutable(
      path.join(directory, 'gh'),
      `#!${process.execPath}\nif (process.env.GH_FIXTURE_STATUS !== '0') process.exit(Number(process.env.GH_FIXTURE_STATUS));\nif (process.argv.slice(2).join(' ') !== 'api repos/pj-tmt/tmt/pulls/77') process.exit(3);\nprocess.stdout.write(process.env.GH_FIXTURE_RESPONSE || JSON.stringify({ title: process.env.GH_FIXTURE_TITLE }));\n`,
      0o700
    );
    const eventPath = path.join(directory, 'event.json');
    writeFileSync(
      eventPath,
      JSON.stringify({
        pull_request: {
          number: 77,
          title: 'fix: stale original title',
          base: { sha: base },
          head: { sha: head },
        },
      })
    );
    run(({ title, files, restStatus = 0, restResponse, subjects = ['first', 'second'] }) => {
      const filesPath = path.join(directory, 'files');
      const summaryPath = path.join(directory, 'summary');
      writeFileSync(filesPath, files.map((file) => `${file}\0`).join(''));
      writeFileSync(summaryPath, '');
      const result = spawnSync(
        process.execPath,
        [path.join(root, 'typescript/scripts/pr-title-check.mjs')],
        {
          env: {
            ...process.env,
            PATH: `${directory}:${process.env.PATH}`,
            GITHUB_REPOSITORY: 'pj-tmt/tmt',
            GITHUB_EVENT_NAME: 'pull_request',
            GITHUB_EVENT_PATH: eventPath,
            GITHUB_STEP_SUMMARY: summaryPath,
            GIT_FIXTURE_FILES: filesPath,
            GIT_FIXTURE_SUBJECTS: subjects.map((subject) => `${subject}\n`).join(''),
            GH_FIXTURE_TITLE: title,
            GH_FIXTURE_STATUS: String(restStatus),
            GH_FIXTURE_RESPONSE: restResponse ?? '',
          },
          encoding: 'utf8',
          timeout: 5000,
        }
      );
      return Object.assign(result, { summary: readFileSync(summaryPath, 'utf8') });
    });
  } finally {
    rmSync(directory, { recursive: true, force: true });
  }
}

describe('real pull-request gate command', () => {
  it('fails on the current REST title, not the stale event title, and says how to recover', () =>
    gateFixture((invoke) => {
      const result = invoke({ title: 'Keep Remote door origins stable', files: [remotePath] });
      expect(result.status).toBe(1);
      expect(result.summary).toContain('tmt-remote');
      expect(result.summary).toContain('Keep Remote door origins stable');
      expect(result.summary).toContain('Edit the PR title');
      expect(result.summary).toContain('Rerun Code quality');
      expect(result.summary).toContain('Expected type(scope)?: subject');
      expect(result.summary).toContain('separate PR title check runs on edits');
      expect(result.stdout).toBe(result.summary);
    }));
  it('requires a conventional correction even when no released component changes', () =>
    gateFixture((invoke) => {
      const released = invoke({
        title: 'fix(tmt-remote): keep door origins stable',
        files: [remotePath],
      });
      expect(released.status).toBe(0);
      const files = ['extensions/tmt-remote/typescript/browser-addon/src/popup.css'];
      const invalid = invoke({
        title: 'style(remote): use Palette B radius tokens in add-on popup',
        files,
      });
      expect(invalid.status).toBe(1);
      expect(released.summary).toContain('Every PR title must follow the approved syntax');
      expect(invalid.summary).toContain(
        'style(remote): use Palette B radius tokens in add-on popup'
      );
      expect(invalid.summary).toContain('Every PR title must follow the approved syntax');
      expect(invalid.summary).not.toContain('This PR changes released component(s)');
      expect(invalid.stdout).toBe(invalid.summary);
      const corrected = invoke({
        title: 'fix(remote): use Palette B radius tokens in add-on popup',
        files,
      });
      expect(corrected.status).toBe(0);
      expect(corrected.summary).toContain('Every PR title must follow the approved syntax');
      expect(corrected.stdout).toBe(corrected.summary);
    }));
  it('refuses the subject of a single commit, which GitHub takes for the squash', () =>
    gateFixture((invoke) => {
      const title = 'fix(colab): show command forms in page help';
      const subject = 'Show <b>command</b> forms (#8791)';
      const refused = invoke({ title, files: [remotePath], subjects: [subject] });
      expect(refused.status).toBe(1);
      expect(refused.summary).toContain('Show &lt;b&gt;command&lt;/b&gt; forms (#8791)');
      expect(refused.summary).toContain('Amend the commit so that its subject is the PR title');
      expect(refused.stdout).toBe(refused.summary);
      expect(invoke({ title, files: [remotePath], subjects: [title] }).status).toBe(0);
      // With more commits GitHub takes the PR title.
      expect(invoke({ title, files: [remotePath], subjects: [subject, 'more'] }).status).toBe(0);
    }));
  it('fails closed when the title cannot be read', () =>
    gateFixture((invoke) => {
      const result = invoke({ title: 'fix: x', files: [remotePath], restStatus: 4 });
      expect(result.status).toBe(1);
      expect(result.summary).toContain('Title evidence unavailable');
      expect(result.summary).toContain('Rerun Code quality');
    }));
});

describe('missing live PR title evidence', () => {
  it('refuses a missing or non-string REST title even off released paths', () =>
    gateFixture((invoke) => {
      for (const restResponse of ['{}', '{"title":null}', '{"title":17}']) {
        const result = invoke({
          title: 'fix: valid stale input',
          files: ['extensions/tmt-remote/typescript/browser-addon/README.md'],
          restResponse,
        });
        expect(result.status).toBe(1);
        expect(result.summary).toContain('Missing current pull-request title');
      }
    }));
});

describe('the title check in a one-commit checkout', () => {
  it('fails without the history, and judges as in a full clone once it is fetched', () => {
    const directory = mkdtempSync(path.join(tmpdir(), 'tmt-pr-title-history-'));
    try {
      const env: NodeJS.ProcessEnv = {
        ...process.env,
        GIT_CONFIG_GLOBAL: '/dev/null',
        GIT_CONFIG_SYSTEM: '/dev/null',
        GIT_ALLOW_PROTOCOL: 'file',
      };
      delete env.GIT_NO_LAZY_FETCH;
      const git = (cwd: string, ...args: string[]) =>
        execFileSync('git', ['-c', 'user.name=t', '-c', 'user.email=t@t.invalid', ...args], {
          cwd,
          env,
          encoding: 'utf8',
          stdio: 'pipe',
        }).trim();
      const origin = path.join(directory, 'origin');
      git(directory, 'init', '--quiet', '--initial-branch=main', origin);
      git(origin, 'config', 'uploadpack.allowFilter', 'true');
      git(origin, 'config', 'uploadpack.allowAnySHA1InWant', 'true');
      const commit = (subject: string, file: string) => {
        mkdirSync(path.dirname(path.join(origin, file)), { recursive: true });
        writeFileSync(path.join(origin, file), subject);
        git(origin, 'add', '.');
        git(origin, 'commit', '--quiet', '-m', subject);
        return git(origin, 'rev-parse', 'HEAD');
      };
      commit('Old main', 'a');
      git(origin, 'branch', 'one');
      git(origin, 'branch', 'two');
      // Main moves on after both branches start, so their merge base is older than the base.
      const main = commit('New main', remotePath);
      const merge = (branch: string) => {
        git(origin, 'checkout', '--quiet', '-b', `merge-${branch}`, 'main');
        git(origin, 'merge', '--quiet', '--no-ff', '-m', 'merge', branch);
        return git(origin, 'rev-parse', 'HEAD');
      };
      git(origin, 'checkout', '--quiet', 'one');
      const one = commit('Not conventional', 'b');
      git(origin, 'checkout', '--quiet', 'two');
      commit('Not conventional', 'b');
      const two = commit('Also not', 'c');
      writeExecutable(
        path.join(directory, 'gh'),
        `#!${process.execPath}\nprocess.stdout.write(JSON.stringify({ title: process.env.TITLE }));\n`,
        0o700
      );
      const check = (repository: string, tip: string, title: string) => {
        const eventPath = path.join(directory, 'event.json');
        writeFileSync(
          eventPath,
          JSON.stringify({ pull_request: { number: 77, base: { sha: main }, head: { sha: tip } } })
        );
        const { status, stdout } = spawnSync(
          process.execPath,
          [path.join(root, 'typescript/scripts/pr-title-check.mjs')],
          {
            env: {
              ...env,
              PATH: `${directory}:${process.env.PATH}`,
              GIT_DIR: path.join(repository, '.git'),
              GIT_NO_LAZY_FETCH: '1',
              GITHUB_REPOSITORY: 'pj-tmt/tmt',
              GITHUB_EVENT_NAME: 'pull_request',
              GITHUB_EVENT_PATH: eventPath,
              GITHUB_STEP_SUMMARY: path.join(directory, 'summary'),
              TITLE: title,
            },
            encoding: 'utf8',
            timeout: 5000,
          }
        );
        return { status, stdout };
      };
      for (const [branch, tip, status] of [
        ['one', one, 1],
        ['two', two, 0],
      ] as const) {
        const clone = path.join(directory, `clone-${branch}`);
        git(directory, 'init', '--quiet', clone);
        git(clone, 'remote', 'add', 'origin', `file://${origin}`);
        git(clone, 'fetch', '--quiet', '--no-tags', '--depth=1', 'origin', merge(branch));
        const cut = check(clone, tip, 'fix: good title');
        expect(cut.status).toBe(1);
        expect(cut.stdout).toContain('Title evidence unavailable');

        for (const [key, value] of Object.entries(env)) vi.stubEnv(key, value);
        vi.stubEnv('GIT_NO_LAZY_FETCH', undefined);
        runCiScope(['fetch-history', main, tip], {
          cwd: clone,
          stdout: { write: () => {} },
          stderr: { write: () => {} },
        });
        vi.unstubAllEnvs();
        for (const title of ['fix: good title', 'Bad title'])
          expect(check(clone, tip, title)).toEqual(check(origin, tip, title));
        // GitHub merges a pull request of one commit under that commit's subject.
        expect(check(clone, tip, 'fix: good title').status).toBe(status);
      }
    } finally {
      vi.unstubAllEnvs();
      rmSync(directory, { recursive: true, force: true });
    }
  });
});

describe('workflow wiring', () => {
  it('keeps the required checker on pull requests and merge groups without full-CI edited events', () => {
    const ci = readFileSync(path.join(root, '.github/workflows/ci.yml'), 'utf8');
    const step = ci
      .split('      - name: Check conventional PR titles\n')[1]
      .split('      - name: Check current PR Agent attribution')[0];
    expect(step.match(/^        if: .+$/gm)).toEqual([
      "        if: github.event_name == 'pull_request' || github.event_name == 'merge_group'",
    ]);
    expect(step).toContain('GITHUB_TOKEN: ${{ github.token }}');
    expect(step).toContain('run: node typescript/scripts/pr-title-check.mjs');
    expect(ci.split('  pull_request:\n')[1].split('  merge_group:')[0]).not.toContain('edited');
  });
  it('checks title edits in one independent read-only Node job without product builds', () => {
    const workflow = readFileSync(path.join(root, '.github/workflows/pr-title.yml'), 'utf8');
    expect(workflow).toContain('types: [opened, edited, reopened, synchronize]');
    expect(workflow).toContain('group: pr-title-${{ github.event.pull_request.number }}');
    expect(workflow).toContain('cancel-in-progress: true');
    expect(workflow).toContain('contents: read');
    expect(workflow).toContain('pull-requests: read');
    expect(workflow).not.toMatch(/(?:contents|pull-requests): write/);
    expect(workflow).toContain('persist-credentials: false');
    expect(workflow).toContain('node-version: 26.15.1');
    expect(workflow).toContain('timeout-minutes: 5');
    expect(workflow).toContain('GITHUB_TOKEN: ${{ github.token }}');
    expect(workflow).toContain('run: node typescript/scripts/pr-title-check.mjs');
    expect(workflow).not.toMatch(/--report-only|pnpm|cargo|docker|pull_request_target/);
    expect(workflow.match(/^  \w[\w-]*:\n/gm)).toEqual(['  pull_request:\n', '  title:\n']);
    // One commit is checked out. The next step completes the history, or the job fails before a check.
    expect(workflow).not.toMatch(/fetch-depth|filter:|continue-on-error|\n +if:/);
    const steps = workflow.split('\n      - ').slice(1);
    const step = (text: string) => steps.findIndex((entry) => entry.includes(text));
    const history = step('fetch-history');
    expect(steps[history]).toBe(
      [
        "name: Fetch the pull request's commit history",
        '        timeout-minutes: 3',
        '        env:',
        '          BASE_SHA: ${{ github.event.pull_request.base.sha }}',
        '          HEAD_SHA: ${{ github.event.pull_request.head.sha }}',
        '        run: sh scripts/retry-command.sh 3 5 node typescript/scripts/ci-scope.mjs fetch-history "$BASE_SHA" "$HEAD_SHA"',
      ].join('\n')
    );
    expect(step('pr-title-check.mjs')).toBe(history + 1);
    expect(steps[history + 1]).toContain('GIT_NO_LAZY_FETCH: 1\n');
    expect(step('pr-agent-check.mjs')).toBeGreaterThan(history);
  });
});
