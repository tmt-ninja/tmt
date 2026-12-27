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
    .map((body) => [/^  ([\w-]+):/.exec(body)![1], body])
);

describe('the queue limit', () => {
  it('counts waiting jobs, not dead runs', () => {
    expect(waitingJobs(queue(7), now)).toBe(7);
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

  it('gives way at the limit, and says that nothing ran and how to start it', () => {
    const ask = (waiting: number) => giveWay('page-browser.yml', 'mine', queue(waiting), now);
    expect(ask(QUEUE_LIMIT - 1).busy).toBe(false);
    const { busy, message } = ask(QUEUE_LIMIT);
    expect(busy).toBe(true);
    expect(message).toContain('Nothing was tested, neither passed nor failed');
    const command = 'gh workflow run page-browser.yml --repo tmt-ninja/tmt --ref mine';
    expect(message).toContain(`To start it later: ${command}\n`);
    expect(message.endsWith(`${command} -f ignore_queue=true`)).toBe(true);
  });

  it('runs the tests when the queue cannot be read', () => {
    const answer = giveWay(
      'page-browser.yml',
      'mine',
      () => {
        throw new Error('gh api failed: HTTP 502\nmore');
      },
      now
    );
    expect(answer).toEqual({
      busy: false,
      message: 'The runner queue is unreadable, so the run goes on: gh api failed: HTTP 502',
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

describe('experiment runs of the Pages browser workflow', () => {
  const changes = jobs.get('changes')!;
  const steps = changes.split(/^(?=      - )/m).slice(1);
  const expression = /^ {6}EXPERIMENT: \$\{\{ (.+) \}\}$/m.exec(changes)![1];
  const experiment = new Function('github', 'inputs', `return Boolean(${expression})`) as (
    github: { event_name: string; ref: string },
    inputs: Record<string, unknown>
  ) => boolean;
  const main = 'refs/heads/main';
  const side = 'refs/heads/me/fix';

  it('asks only a run started by hand on a side branch, without a release commit', () => {
    const cut = 'a'.repeat(40);
    for (const [event_name, ref, inputs, expected] of [
      ['workflow_dispatch', side, {}, true],
      ['workflow_dispatch', side, { release_cut: '', ignore_queue: false }, true],
      ['workflow_dispatch', side, { ignore_queue: true }, false],
      ['workflow_dispatch', side, { release_cut: cut }, false],
      ['workflow_dispatch', main, {}, false],
      ['workflow_dispatch', main, { release_cut: cut }, false],
      ['workflow_dispatch', main, { release_cut: cut, component_specs: true }, false],
      ['pull_request', 'refs/pull/7/merge', {}, false],
      ['merge_group', 'refs/heads/gh-readonly-queue/main/pr-7', {}, false],
      ['schedule', main, {}, false],
      ['push', main, {}, false],
    ] as const)
      expect(experiment({ event_name, ref }, inputs), `${event_name} ${ref}`).toBe(expected);
    expect(workflow).toMatch(
      /ignore_queue:\n +description: .+\n +required: false\n +default: false\n +type: boolean\n/
    );
  });

  it('never asks the pinned run that a release cut dispatches', () => {
    const cut = 'a'.repeat(40);
    const sent: string[] = [];
    const client = createCutClient(
      { repository: 'tmt-ninja/tmt', token: 'test', ref: main },
      (_command: string, args: string[]) => {
        if (args.some((arg) => arg.endsWith('page-browser.yml/dispatches'))) {
          sent.push(...args);
          return JSON.stringify({ workflow_run_id: 9 });
        }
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
    expect(client.dispatchColab(cut, { componentSpecs: true })).toBe(9);
    const inputs = Object.fromEntries(
      sent.flatMap((arg) => {
        const field = /^inputs\[(\w+)\]=(.*)$/.exec(arg);
        return field ? [[field[1], field[2]]] : [];
      })
    );
    expect(inputs).toEqual({ release_cut: cut, component_specs: 'true' });
    expect(sent).toContain('ref=main');
    for (const ref of [main, side])
      expect(experiment({ event_name: 'workflow_dispatch', ref }, inputs)).toBe(false);
  });

  it('adds steps that run for an experiment only', () => {
    const own = steps.filter((step) => /EXPERIMENT|steps\.queue/.test(step));
    expect(own).toHaveLength(4);
    expect(own.slice(0, 3).every((step) => step.includes("if: env.EXPERIMENT == 'true'\n"))).toBe(
      true
    );
    expect(own[2]).toContain('id: queue\n');
    expect(own[2]).toContain(
      'run: node typescript/scripts/runner-queue.mjs give-way page-browser.yml'
    );
    expect(own[3]).toContain("if: steps.queue.outputs.busy == 'true'\n");
    expect(workflow.match(/\/cancel"/g)).toHaveLength(1);
    expect(workflow.match(/runner-queue\.mjs/g)).toHaveLength(1);
  });

  it('starts no other job before the answer, and none after the cancellation', () => {
    const needs = (name: string): string[] =>
      /^    needs: \[?([^\]\n]+)/m
        .exec(jobs.get(name)!)?.[1]
        .split(', ')
        .flatMap((need) => [need, ...needs(need)]) ?? [];
    expect(jobs.size).toBeGreaterThan(5);
    for (const [name, body] of jobs) {
      if (name === 'changes') continue;
      expect(needs(name), name).toContain('changes');
      // A status function other than !cancelled() would start the job in a cancelled run.
      const condition = /^    if: (.+(?:\n {6}.+)*)/m.exec(body)![1];
      expect(condition, name).not.toMatch(/always\(\)|failure\(\)|(?<!!)cancelled\(\)/);
    }
  });

  it('reports a busy queue as a warning, a summary and an output', () => {
    const command = [
      process.execPath,
      path.join(scripts, 'runner-queue.mjs'),
      'give-way',
      'page-browser.yml',
    ];
    const answer = (waiting: number) => `case "$*" in
      */jobs*) echo '${JSON.stringify(queue(waiting)('/jobs'))}' ;;
      *) echo '{"workflow_runs":[{"id":1,"status":"in_progress","created_at":"${new Date().toISOString()}"}]}' ;;
    esac`;
    // The fake lists its run as queued and as running, so it counts twice.
    const busy = withGh(answer(30), command);
    expect(busy.status, busy.stderr).toBe(0);
    expect(busy.output).toBe('busy=true\n');
    expect(busy.stdout).toMatch(/^::warning title=Not run::Nothing was tested.+%0A.+%0A.+\n$/);
    expect(busy.summary).toContain('--ref mine -f ignore_queue=true');
    const free = withGh(answer(29), command);
    expect(free.output).toBe('busy=false\n');
    expect(free.stdout).not.toContain('::warning');
    const unreadable = withGh('exit 1', command);
    expect(unreadable.status).toBe(0);
    expect(unreadable.output).toBe('busy=false\n');
  });

  it('cancels its own run, and runs the tests when GitHub refuses', () => {
    const script = steps
      .find((step) => step.includes('/cancel"'))!
      .split('        run: |\n')[1]
      .replace(/^ {10}/gm, '');
    const cancelled = withGh('exit 0', ['bash', '-e', '-c', script]);
    expect(cancelled.calls).toBe(
      'api --silent -X POST repos/test/repo/actions/runs/42/cancel\nsleep 60\n'
    );
    const refused = withGh('exit 1', ['bash', '-e', '-c', script]);
    expect(refused.status).toBe(0);
    expect(refused.calls).not.toContain('sleep');
    expect(refused.stdout).toContain('its tests run after all');
  });
});
