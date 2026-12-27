import { spawnSync } from 'node:child_process';
import { chmodSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vite-plus/test';
import { createCutClient } from '../../scripts/release-cut-live.mjs';
import { giveWay, QUEUE_LIMIT, startCommand, waitingJobs } from '../../scripts/runner-queue.mjs';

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

const scripts = fileURLToPath(new URL('../../scripts/', import.meta.url));
const workflow = readFileSync(
  new URL('../../../.github/workflows/page-browser.yml', import.meta.url),
  'utf8'
);
const jobs = new Map(
  workflow
    .split(/^jobs:\n/m)[1]
    .split(/^(?=  [\w-]+:\n)/m)
    .filter((chunk) => /^  [\w-]+:/.test(chunk))
    .map((body) => [/^  ([\w-]+):/.exec(body)![1], body])
);

describe('the queue limit', () => {
  it('counts waiting jobs, not dead runs', () => {
    expect(waitingJobs(queue(7), now)).toBe(7);
  });

  it('counts a run once that started between the two reads', () => {
    const run = (id: number, status: string) => ({
      id,
      status,
      created_at: '2026-12-23T23:00:00Z',
    });
    const api = (route: string) =>
      route.includes('/jobs')
        ? { jobs: [{ status: 'queued' }, { status: 'queued' }, { status: 'in_progress' }] }
        : {
            workflow_runs: route.includes('status=queued')
              ? [run(1, 'queued'), run(2, 'queued')]
              : [run(1, 'in_progress'), run(3, 'in_progress')],
          };
    expect(waitingJobs(api, now)).toBe(6);
  });

  it('has one owner', () => {
    const owners = readdirSync(scripts).filter(
      (file) =>
        file.endsWith('.mjs') &&
        /QUEUE_LIMIT =|function waitingJobs/.test(readFileSync(path.join(scripts, file), 'utf8'))
    );
    expect(owners).toEqual(['runner-queue.mjs']);
  });

  it('names a start command with a plain branch name only', () => {
    const command = (ref: string) => `gh workflow run a.yml --repo tmt-ninja/tmt --ref ${ref}`;
    expect(startCommand('a.yml', 'me/fix-1.2')).toBe(
      `${command('me/fix-1.2')} -f ignore_queue=true`
    );
    expect(startCommand('a.yml', 'mine', { ignoreQueue: false })).toBe(command('mine'));
    for (const branch of ['a;b', '$(id)', '-x', 'a b', 'a\nb', '', undefined])
      expect(startCommand('a.yml', branch)).toBe(`${command('<branch>')} -f ignore_queue=true`);
  });

  const ask = (api: (route: string) => unknown, cancel = () => {}) => {
    let cancels = 0;
    const answer = giveWay('page-browser.yml', 'mine', {
      api,
      cancel: () => {
        cancels += 1;
        cancel();
      },
      now,
    });
    return { ...answer, cancels };
  };

  it('cancels at the limit, and says that nothing ran and how to start it', () => {
    expect(ask(queue(QUEUE_LIMIT - 1))).toMatchObject({ cancelled: false, cancels: 0 });
    const { cancelled, cancels, message } = ask(queue(QUEUE_LIMIT));
    expect([cancelled, cancels]).toEqual([true, 1]);
    expect(message).toContain('Nothing was tested, neither passed nor failed');
    const command = 'gh workflow run page-browser.yml --repo tmt-ninja/tmt --ref mine';
    expect(message).toContain(`To start it later: ${command}\n`);
    expect(message.endsWith(`${command} -f ignore_queue=true`)).toBe(true);
  });

  it('says that the tests run when the queue is unreadable or the cancellation refused', () => {
    const fail = () => {
      throw new Error('gh api failed: HTTP 502\nmore');
    };
    expect(ask(fail)).toEqual({
      cancelled: false,
      cancels: 0,
      message: 'The runner queue is unreadable, so the tests run: gh api failed: HTTP 502',
    });
    expect(ask(queue(QUEUE_LIMIT), fail)).toEqual({
      cancelled: false,
      cancels: 1,
      message:
        '60 or more jobs wait for a runner (limit 60), but GitHub did not cancel this run, so the tests run: gh api failed: HTTP 502',
    });
  });
});

/** Runs a command with `gh` and `sleep` replaced; `gh` answers with the shell text given. */
function withGh(gh: string, command: string[], env: Record<string, string> = {}) {
  const dir = mkdtempSync(path.join(os.tmpdir(), 'tmt-runner-queue-'));
  try {
    for (const [name, body] of [
      ['gh', `echo "$*" >> "$CALLS"\n${gh}`],
      ['sleep', 'echo "sleep $*" >> "$CALLS"'],
    ]) {
      writeFileSync(path.join(dir, name), `#!/bin/sh\n${body}\n`);
      chmodSync(path.join(dir, name), 0o755);
    }
    const file = (name: string) => path.join(dir, name);
    for (const name of ['calls', 'output', 'summary']) writeFileSync(file(name), '');
    const result = spawnSync(command[0], command.slice(1), {
      encoding: 'utf8',
      env: {
        PATH: `${dir}:${process.env.PATH}`,
        CALLS: file('calls'),
        GITHUB_OUTPUT: file('output'),
        GITHUB_STEP_SUMMARY: file('summary'),
        GITHUB_REPOSITORY: 'test/repo',
        GITHUB_REF_NAME: 'mine',
        GITHUB_RUN_ID: '42',
        ...env,
      },
    });
    const read = (name: string) => readFileSync(file(name), 'utf8');
    return { ...result, calls: read('calls'), output: read('output'), summary: read('summary') };
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

type Context = {
  github: { event_name: string; ref: string; event?: Record<string, unknown> };
  inputs?: Record<string, unknown>;
  /** The outputs of `changes`. */
  outputs?: Record<string, string>;
  /** Results other than `success` for jobs that start. */
  results?: Record<string, string>;
};

/**
 * The jobs GitHub starts, in order. A condition without a status function also asks that no job
 * before it in the chain failed or was skipped. A cancelled job stands for a cancelled run.
 */
function startedJobs({ github, inputs = {}, outputs = {}, results = {} }: Context) {
  const needs: Record<string, { result: string; outputs: Record<string, string> }> = {};
  const chain: Record<string, string[]> = {};
  const started: string[] = [];
  for (const [name, body] of jobs) {
    const direct = /^    needs: \[?([^\]\n]+)/m.exec(body)?.[1].split(', ') ?? [];
    for (const need of direct) expect(needs, `${name} needs ${need}`).toHaveProperty(need);
    chain[name] = [...new Set(direct.flatMap((need) => [need, ...chain[need]]))];
    const text = /^    if: (?:>-\n)?(.+(?:\n {6}.+)*)/m.exec(body)?.[1] ?? 'true';
    const cancelled = Object.values(needs).some(({ result }) => result === 'cancelled');
    const implicit = /\b(?:always|cancelled|failure|success)\(\)/.test(text)
      ? true
      : !cancelled && chain[name].every((need) => needs[need].result === 'success');
    const script = text
      .replace(/([\w.]+)\.\*\.(\w+)/g, 'Object.values($1).map((entry) => entry.$2)')
      .replace(/needs\.([\w-]+)/g, "needs['$1']")
      .replace(/(github\.event)\.(\w+)/g, '$1?.$2');
    const condition = new Function(
      'github',
      'inputs',
      'needs',
      'cancelled',
      'contains',
      'startsWith',
      `return Boolean(${script})`
    );
    const starts =
      implicit &&
      condition(
        github,
        inputs,
        Object.fromEntries(direct.map((need) => [need, needs[need]])),
        () => cancelled,
        (list: unknown[], item: unknown) => list.includes(item),
        (value: string, prefix: string) => value.startsWith(prefix)
      );
    if (starts) started.push(name);
    needs[name] = {
      result: starts ? (results[name] ?? 'success') : 'skipped',
      outputs: starts && name === 'changes' ? outputs : {},
    };
  }
  return started;
}

describe('experiment runs of the Pages browser workflow', () => {
  const main = 'refs/heads/main';
  const side = 'refs/heads/me/fix';
  const cut = 'a'.repeat(40);
  const dispatch = (ref: string, inputs = {}, results = {}) =>
    startedJobs({ github: { event_name: 'workflow_dispatch', ref, event: {} }, inputs, results });
  const linux = ['changes', 'colab-browser', 'colab-binaries', 'colab-served', 'colab-acceptance'];
  const full = [
    'changes',
    'colab-browser',
    'colab-webkit-macos',
    'colab-app',
    'colab-binaries',
    'colab-served',
    'colab-acceptance',
  ];

  it('asks only a run started by hand on a side branch, without a release commit', () => {
    expect(dispatch(side)).toEqual(['give-way', ...full]);
    expect(dispatch(side, { release_cut: '', ignore_queue: false })).toEqual(['give-way', ...full]);
    expect(dispatch(side, { ignore_queue: true })).toEqual(full);
    expect(dispatch(main)).toEqual(full);
    expect(dispatch('refs/tags/v1')).toEqual(full);
    expect(dispatch('refs/tags/refs/heads/x')).toEqual(full);
    expect(workflow).toMatch(
      /ignore_queue:\n +description: .+\n +required: false\n +default: false\n +type: boolean\n/
    );
  });

  it('starts nothing after the cancellation, and everything when the question itself breaks', () => {
    expect(dispatch(side, {}, { 'give-way': 'cancelled' })).toEqual(['give-way']);
    expect(dispatch(side, {}, { 'give-way': 'failure' })).toEqual(['give-way', ...full]);
    // Every job waits for the answer.
    for (const [name, body] of jobs)
      if (name !== 'give-way') expect(body, name).toMatch(/^    needs: /m);
  });

  it('starts pull requests and scheduled runs as before, with the asking job skipped', () => {
    const pull = (event: Record<string, unknown>, outputs = {}) =>
      startedJobs({
        github: {
          event_name: 'pull_request',
          ref: 'refs/pull/7/merge',
          event: { pull_request: { labels: [] }, ...event },
        },
        outputs,
      });
    const selected = {
      colab_harness: 'true',
      colab_app: 'true',
      colab_served: 'true',
      colab_acceptance: 'true',
    };
    const labels = [{ name: 'colab-acceptance' }];
    const label = labels[0];
    for (const action of ['opened', 'synchronize', 'reopened']) {
      expect(pull({ action }), action).toEqual(['changes']);
      expect(pull({ action }, { colab_app: 'true' }), action).toEqual(['changes', 'colab-app']);
      expect(pull({ action }, selected), action).toEqual([
        'changes',
        'colab-browser',
        'colab-app',
        'colab-binaries',
        'colab-served',
        'colab-acceptance',
      ]);
    }
    const acceptance = ['changes', 'colab-binaries', 'colab-acceptance'];
    expect(pull({ action: 'synchronize', pull_request: { labels } })).toEqual(acceptance);
    expect(pull({ action: 'labeled', label })).toEqual(acceptance);
    expect(pull({ action: 'labeled', label }, selected)).toEqual(['changes']);
    expect(pull({ action: 'labeled', label: { name: 'other' } }, selected)).toEqual([]);
    expect(pull({ action: 'unlabeled', label }, selected)).toEqual([]);

    const cron = (schedule: string, results = {}) =>
      startedJobs({ github: { event_name: 'schedule', ref: main, event: { schedule } }, results });
    const daily = ['changes', 'colab-app', 'colab-binaries', 'colab-stress'];
    expect(cron('37 2 * * 0,2-6')).toEqual(daily);
    expect(cron('23 5 * * 1')).toEqual([...full, 'colab-stress']);
    expect(cron('37 2 * * 0,2-6', { 'colab-app': 'failure' })).toEqual([
      ...daily,
      'report-scheduled',
    ]);
    expect(cron('37 2 * * 0,2-6', { 'colab-binaries': 'failure' })).toEqual([
      'changes',
      'colab-app',
      'colab-binaries',
      'report-scheduled',
    ]);
  });

  it('starts the pinned run that a release cut dispatches as before', () => {
    for (const componentSpecs of [false, true]) {
      const sent: string[] = [];
      const client = createCutClient(
        { repository: 'tmt-ninja/tmt', token: 'test', ref: main },
        (_command: string, args: string[]) => {
          if (args.some((arg) => arg.endsWith('page-browser.yml/dispatches'))) {
            sent.push(...args);
            return JSON.stringify({ workflow_run_id: 9 });
          }
          if (args.some((arg) => arg.includes('page-browser.yml/runs?')))
            return JSON.stringify({ workflow_runs: [] });
          return JSON.stringify({
            id: 9,
            event: 'workflow_dispatch',
            head_branch: 'main',
            head_sha: cut,
            path: '.github/workflows/page-browser.yml',
            display_title: `Pages pinned release cut ${cut}`,
          });
        }
      );
      expect(client.dispatchColab(cut, { componentSpecs })).toBe(9);
      const inputs = Object.fromEntries(
        sent.flatMap((arg) => {
          const field = /^inputs\[(\w+)\]=(.*)$/.exec(arg);
          return field ? [[field[1], field[2]]] : [];
        })
      );
      expect(inputs).toEqual({
        release_cut: cut,
        ...(componentSpecs && { component_specs: 'true' }),
      });
      expect(sent).toContain('ref=main');
      const expected = componentSpecs
        ? full.filter((name) => name !== 'colab-webkit-macos')
        : linux;
      expect(dispatch(main, inputs)).toEqual(expected);
      expect(dispatch(main, inputs, { changes: 'failure' })).toEqual(['changes']);
    }
  });

  it('lets only the asking job cancel, and it runs on no pull request', () => {
    for (const [name, body] of jobs)
      expect(body.includes('actions: write'), name).toBe(name === 'give-way');
    expect(jobs.get('changes')).toContain('    permissions:\n      contents: read\n    outputs:');
    expect(jobs.get('give-way')).toContain(
      'run: node typescript/scripts/runner-queue.mjs give-way page-browser.yml\n'
    );
  });

  const command = [
    process.execPath,
    path.join(scripts, 'runner-queue.mjs'),
    'give-way',
    'page-browser.yml',
  ];
  const answer = (waiting: number, cancel = 'exit 0') => `case "$*" in
    */cancel*) ${cancel} ;;
    */jobs*) echo '${JSON.stringify(queue(waiting)('/jobs'))}' ;;
    *) echo '{"workflow_runs":[{"id":1,"status":"in_progress","created_at":"${new Date().toISOString()}"}]}' ;;
  esac`;

  it('writes that nothing ran only after GitHub accepted the cancellation', () => {
    const busy = withGh(answer(60), command);
    expect(busy.status, busy.stderr).toBe(0);
    expect(busy.calls.trim().split('\n').at(-1)).toBe(
      'api --silent --method POST repos/test/repo/actions/runs/42/cancel'
    );
    expect(busy.output).toBe('cancelled=true\n');
    expect(busy.stdout).toMatch(/^::warning title=Not run::Nothing was tested.+%0A.+%0A.+\n$/);
    expect(busy.summary).toContain('--ref mine -f ignore_queue=true');

    const refused = withGh(answer(60, 'echo "HTTP 409" >&2; exit 1'), command);
    expect(refused.status).toBe(0);
    expect(refused.output).toBe('cancelled=false\n');
    expect(refused.summary).toBe(
      '60 or more jobs wait for a runner (limit 60), but GitHub did not cancel this run, so the tests run: gh api failed: HTTP 409\n'
    );
  });

  it('cancels nothing with room in the queue or without an answer', () => {
    for (const gh of [answer(59), 'exit 1']) {
      const result = withGh(gh, command);
      expect(result.status).toBe(0);
      expect(result.calls).not.toContain('/cancel');
      expect(result.output).toBe('cancelled=false\n');
      expect(result.summary).toContain('so the tests run');
    }
  });

  it('corrects the summary when an accepted cancellation does not end the run', () => {
    const step = jobs.get('give-way')!.split("if: steps.queue.outputs.cancelled == 'true'\n")[1];
    const script = step.split('        run: |\n')[1].replace(/^ {10}/gm, '');
    const result = withGh('exit 1', ['bash', '-e', '-c', script]);
    expect(result.status, result.stderr).toBe(0);
    expect(result.calls).toBe('sleep 60\n');
    expect(result.summary).toContain('its tests run after all');
  });
});
