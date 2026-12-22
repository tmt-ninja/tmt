import { spawnSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterEach, beforeEach, describe, expect, it } from 'vite-plus/test';

const { DatabaseSync } = process.getBuiltinModule('node:sqlite');

const script = fileURLToPath(
  new URL('../../../scripts/digest-polling-review.mjs', import.meta.url)
);
const SEAT = '11111111-2222-3333-4444-555555555555';
const DAY = 86_400_000;

let root: string;

const at = (ms: number) => new Date(ms).toISOString();
const lines = (rows: object[]) => rows.map((row) => `${JSON.stringify(row)}\n`).join('');

function file(name: string, content: string) {
  const target = path.join(root, name);
  mkdirSync(path.dirname(target), { recursive: true });
  writeFileSync(target, content);
}

function store(events: { driver: string; at: number }[]) {
  const dir = path.join(root, 'data', 'digest', 'history');
  mkdirSync(dir, { recursive: true });
  const db = new DatabaseSync(path.join(dir, 'history.sqlite'));
  db.exec(
    'CREATE TABLE polling_events(rule TEXT, matcher TEXT, seat TEXT, driver TEXT, decision TEXT, at_ms INTEGER)'
  );
  const insert = db.prepare(
    "INSERT INTO polling_events VALUES('team/poll','polling',?,?,'would_block',?)"
  );
  for (const event of events) insert.run(SEAT, event.driver, event.at);
  db.close();
}

function claude(calls: { at: number; command: string }[]) {
  file(
    'claude/project/session.jsonl',
    lines([
      {
        attachment: {
          hookEvent: 'SessionStart',
          content: [`TMT identity: "seat-1"\ntmt x --identity '${SEAT}' --json`],
        },
      },
      ...calls.map((call) => ({
        type: 'assistant',
        timestamp: at(call.at),
        message: {
          content: [{ type: 'tool_use', name: 'Bash', input: { command: call.command } }],
        },
      })),
    ])
  );
}

function run(...args: string[]) {
  const result = spawnSync(
    process.execPath,
    [
      script,
      ...args,
      '--root',
      path.join(root, 'data'),
      '--claude',
      path.join(root, 'claude'),
      '--codex',
      path.join(root, 'codex'),
      '--guard-log',
      path.join(root, 'guard'),
      '--verdicts',
      path.join(root, 'verdicts.jsonl'),
    ],
    { encoding: 'utf8', env: { HOME: root, PATH: '' }, timeout: 20_000 }
  );
  return { status: result.status, out: result.stdout, err: result.stderr };
}

const refs = (out: string) => [...out.matchAll(/^([0-9a-f]{12}) /gm)].map((m) => m[1]!);

beforeEach(() => {
  root = realpathSync(mkdtempSync(path.join(os.tmpdir(), 'polling-review-')));
});
afterEach(() => rmSync(root, { recursive: true, force: true }));

describe('digest polling review', () => {
  it('fails on an empty store for too few events instead of passing on zero', () => {
    const result = run('gate', '--since', at(Date.now() - 8 * DAY), '--json');
    expect(result.status).toBe(1);
    expect(JSON.parse(result.out)).toMatchObject({
      result: 'FAIL',
      reasons: ['too few events (0 of 60 reviewed)', 'no Codex wait-guard log to compare with'],
    });
  });

  it('shows the recorded call with its neighbors and keeps one mark per event', () => {
    const now = Date.now() - DAY;
    store([{ driver: 'claude', at: now }]);
    claude([
      { at: now - 60_000, command: 'git status' },
      { at: now - 300, command: 'gh run watch 1\u001b[2J' },
    ]);
    const listed = run('list');
    expect(listed.out).toContain('seat-1  claude  rule team/poll');
    expect(listed.out).toMatch(/> \S+ {2}gh run watch 1·\[2J/);
    expect(listed.out).toContain('git status');

    const [ref] = refs(listed.out);
    expect(run('mark', ref!, 'false').status).toBe(0);
    expect(refs(run('list').out)).toEqual([]);
    expect(run('list', '--all').out).toContain('[marked false]');
    const since = at(now - DAY);
    expect(JSON.parse(run('gate', '--since', since, '--json').out)).toMatchObject({
      recorded: 1,
      reviewed: 1,
      falsePositives: 1,
    });
    run('mark', ref!, 'true');
    expect(JSON.parse(run('gate', '--since', since, '--json').out).falsePositives).toBe(0);
    expect(run('mark', 'ffffffffffff', 'true').status).toBe(2);
  });

  it('passes only with a full window, 60 true events and a guard log', () => {
    const start = Date.now() - 8 * DAY;
    const events = Array.from({ length: 60 }, (_, i) => ({
      driver: 'claude',
      at: start + 1000 * i,
    }));
    store(events);
    file('guard/codex-wait-guard.jsonl', lines([{ at: at(start + 1), verdict: 'allow' }]));
    const listed = refs(run('list').out);
    expect(listed).toHaveLength(60);
    file('verdicts.jsonl', lines(listed.map((ref) => ({ ref, falsePositive: false }))));
    expect(run('gate', '--since', at(start)).out).toMatch(/^PASS\n/);
    expect(run('gate', '--since', at(Date.now() - DAY)).out).toContain('window too short');
  });

  it('compares guard denies with rule events by seat and time', () => {
    const now = Date.now() - DAY;
    store([{ driver: 'codex', at: now }]);
    file(
      'codex/2026/rollout.jsonl',
      lines([
        { type: 'session_meta', payload: { id: 'codex-session' } },
        {
          type: 'response_item',
          payload: {
            type: 'message',
            role: 'developer',
            content: [{ text: `TMT identity: "seat-2"\ntmt inbox --identity '${SEAT}'` }],
          },
        },
        ...['gh pr checks 1 --watch', 'sleep 60'].map((cmd, i) => ({
          type: 'response_item',
          timestamp: at(now + i * 60_000),
          payload: {
            type: 'custom_tool_call',
            name: 'exec',
            input: `await tools.exec_command({cmd:${JSON.stringify(cmd)}})`,
          },
        })),
      ])
    );
    file(
      'guard/codex-wait-guard-2026-12.jsonl',
      lines(
        [0, 60_000].map((offset) => ({
          at: at(now + offset),
          session: 'codex-session',
          verdict: 'deny',
          reason: 'waits',
        }))
      )
    );
    const result = run('codex', '--since', at(now - 1000));
    expect(result.out).toContain('both 1, guard only 1, rule only 0');
    expect(result.out).toContain('call: gh pr checks 1 --watch');
    expect(result.out).toContain('call: sleep 60');
  });
});
