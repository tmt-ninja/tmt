import { writeExecutable } from '../support/executable-fixture.mjs';
import Database from 'better-sqlite3';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import { randomUUID } from 'node:crypto';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it, vi } from 'vite-plus/test';
import {
  readCompleteJsonLines,
  withE2EFixture as withFixture,
  type E2EFixture,
} from './harness.js';
import { sessionLearning } from './identity-state-oracle.js';
import { digestStopDiagnostics } from './digest-stop-diagnostics.js';
import { installTmuxTrace, type TmuxTrace } from './tmux-trace.js';
import { waitForFileContent } from './wait-for-file.js';

// Existing channel-positive scenarios explicitly opt in within private fixture state.
const withE2EFixture: typeof withFixture = (callback, options) =>
  withFixture((fixture) => {
    fs.writeFileSync(
      path.join(fixture.globalDir, 'config.json'),
      JSON.stringify({ experimental: { channel: true } })
    );
    return callback(fixture);
  }, options);

// Real product CLI/router, real isolated tmux, deterministic native protocol peer.
// This proves routing and durable request behavior, not provider/model continuity.
const localMock = fileURLToPath(
  new URL('../../../go/bin/fixtures/codex-channel-fixture', import.meta.url)
);
const mock = fs.existsSync('/opt/tmt-tests/codex-channel-fixture')
  ? '/opt/tmt-tests/codex-channel-fixture'
  : localMock;
const quote = (text: string) => `'${text.replaceAll("'", "'\\''")}'`;
const inlineHookConfig =
  '[hooks]\nStop = [{ hooks = [{ type = "command", command = "/user/hook", timeout = 7 }] }]\n';
interface Session {
  home: string;
  pane: string;
  log: string;
  status: string;
  channel: boolean;
}
interface Event {
  event: string;
  content?: string;
  line?: string;
  pid?: number;
  [key: string]: unknown;
}
interface RecordFile {
  bindingId: string;
  generation: string;
  launchOwner: { pid: number; start: string };
  foreground: { state: string; process?: { pid: number; start: string } };
  ready: { server: { pid: number; start: string }; port: number; thread: string };
}
function start(
  f: E2EFixture,
  name: string,
  channel: boolean | 'default',
  extra: Record<string, string> = {},
  existingPane?: string,
  resume = false,
  providerArgs: string[] = []
): Session {
  const pane = existingPane ?? f.createShellPane(`codex-${name}`).pane;
  const run = randomUUID();
  const log = path.join(f.root, `${name}-${run}.log`);
  const status = `${log}.status`;
  const executable = path.join(f.wrapperDir, 'codex');
  if (!fs.existsSync(executable)) {
    if (extra.MOCK_HOOK_MODEL || extra.MOCK_EAGER_HOOK_MODEL || extra.MOCK_DIGEST_HOOKS) {
      // This scenario needs real Codex-named app-server ancestry for its hooks.
      writeExecutable(executable, fs.readFileSync(mock));
    } else {
      writeExecutable(executable, `#!/bin/sh\nexec ${quote(mock)} "$@"\n`);
    }
  }
  const home = path.join(f.root, `home-${name}-${run}`);
  fs.mkdirSync(home);
  if (extra.MOCK_SANDBOX_MODE) {
    fs.writeFileSync(
      path.join(home, 'config.toml'),
      `sandbox_mode = ${JSON.stringify(extra.MOCK_SANDBOX_MODE)}\napproval_policy = "on-request"\n`
    );
  }
  if (extra.MOCK_DIGEST_INLINE_HOOKS === '1') {
    fs.writeFileSync(path.join(home, 'config.toml'), inlineHookConfig);
  }
  if (extra.MOCK_DIGEST_SETUP === '1') {
    const observer = {
      hooks: [
        {
          type: 'command',
          command: `${quote(f.executables.cli.executable)} __hook codex`,
          timeout: 3,
        },
      ],
    };
    fs.writeFileSync(
      path.join(home, 'hooks.json'),
      JSON.stringify({
        hooks: Object.fromEntries(
          ['SessionStart', 'SessionEnd', 'UserPromptSubmit', 'Stop'].map((event) => [
            event,
            [observer],
          ])
        ),
      })
    );
  }
  const env = {
    HOME: home,
    CODEX_HOME: home,
    MOCK_CHANNEL_LOG: log,
    MOCK_AUTOREPLY: '1',
    MOCK_PEER: JSON.stringify(f.executables.peer),
    ...(extra.MOCK_ACTIVITY_HOOKS
      ? {
          MOCK_HOOK_FLUSH_WAIT: JSON.stringify({
            node: process.execPath,
            script: path.resolve('test/support/wait-hook-flush.mjs'),
            directory: f.globalDir,
          }),
        }
      : {}),
    ...extra,
  };
  const command = [
    'env',
    ...Object.entries(env).map(([key, value]) => `${key}=${value}`),
    f.executables.cli.executable,
    ...f.executables.cli.args,
    resume ? 'resume' : 'run',
    ...(channel === true ? ['--channel'] : channel === false ? ['--no-channel'] : []),
    ...(resume ? [name] : ['-s', name, executable, ...providerArgs]),
  ]
    .map(quote)
    .join(' ');
  f.tmux(['send-keys', '-t', pane, '-l', `${command}; printf '%s' "$?" > ${quote(status)}`]);
  f.tmux(['send-keys', '-t', pane, 'Enter']);
  return { home, pane, log, status, channel: channel === true };
}
function events(s: Session, name: string): Event[] {
  return readCompleteJsonLines<Event>(s.log).filter((event) => event.event === name);
}
function publishDigestStep(s: Session, step: Record<string, unknown>): void {
  const destination = `${s.log}.digest-step`;
  const staged = `${destination}.${randomUUID()}.tmp`;
  try {
    // The peer removes the watched file before parsing it. Publish only complete
    // bytes, never the create/truncate boundary that can kill its hook worker.
    fs.writeFileSync(staged, JSON.stringify(step));
    fs.renameSync(staged, destination);
  } finally {
    fs.rmSync(staged, { force: true });
  }
}
async function ready(f: E2EFixture, s: Session) {
  await f.waitFor(
    () => events(s, 'started').length === 1,
    30000,
    'mock foreground started after bounded channel startup'
  );
  const deadline = Date.now() + 15000;
  for (;;) {
    const result = await f.runJsonCli<{ sessionState: string }>(['whoami'], { pane: s.pane });
    if (result.json?.sessionState === 'running') break;
    if (Date.now() >= deadline)
      throw new Error(`Foreground not admitted: ${result.stdout}${result.stderr}`);
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
  if (s.channel) {
    const foreground = events(s, 'started')[0].pid;
    expect(foreground).toBeGreaterThan(0);
    // Running admits the foreground; channel Ready is published afterwards.
    // Match this launch so another ready session cannot satisfy the gate.
    await f.waitFor(
      () =>
        records(f).some(
          ({ record }) =>
            record.foreground.state === 'known' &&
            record.foreground.process?.pid === foreground &&
            !!record.ready?.thread
        ),
      Math.max(0, deadline - Date.now()),
      'channel Ready published for the admitted foreground'
    );
  }
}
async function quit(s: Session) {
  fs.writeFileSync(`${s.log}.quit`, '');
  expect(await waitForFileContent(s.status, { description: 'launcher reaped foreground' })).toBe(
    '0'
  );
}
function writes(trace: TmuxTrace, pane: string) {
  const target = new RegExp(`${pane}(?![0-9])`);
  return trace
    .invocations()
    .filter(
      (line) => /^(send-keys|paste-buffer|load-buffer|set-buffer)\t/.test(line) && target.test(line)
    );
}
function records(f: E2EFixture) {
  const directory = path.join(f.globalDir, 'channels', 'codex');
  return fs.existsSync(directory)
    ? fs
        .readdirSync(directory)
        .filter((file) => file.endsWith('.json'))
        .map((file) => ({
          file: path.join(directory, file),
          record: JSON.parse(fs.readFileSync(path.join(directory, file), 'utf8')) as RecordFile,
        }))
    : [];
}
function sql<T>(f: E2EFixture, run: (db: Database.Database) => T): T {
  const db = new Database(path.join(f.globalDir, 'tmt.db'));
  try {
    return run(db);
  } finally {
    db.close();
  }
}
const talk = (f: E2EFixture, target: string, message: string, pane?: string) =>
  f.runJsonCli<Record<string, unknown>>(
    ['talk', target, message, '--detach'],
    pane ? { pane } : {}
  );

function gone(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return false;
  } catch {
    return true;
  }
}

async function assertTurnActivity(
  f: E2EFixture,
  s: Session,
  name: string,
  foreground: { pid: number; start: string }
) {
  const snapshot = () =>
    sql(f, (db) =>
      db
        .prepare(
          `SELECT b.runtime_state, b.runtime_pid, b.runtime_start_identity, p.driver_state FROM bindings b JOIN identity_session_preferences p ON b.identity_id=p.identity_id JOIN identities i ON i.id=b.identity_id WHERE i.name=?`
        )
        .get(name)
    ) as {
      runtime_state: string;
      runtime_pid: number;
      runtime_start_identity: string;
      driver_state: string;
    };
  await f.waitFor(
    () => events(s, 'prompt-hook').length === 1,
    10000,
    'verified main-thread prompt'
  );
  const prompt = events(s, 'prompt-hook')[0];
  expect(prompt.ok).toBe(true);
  expect(prompt.stderr).toBe('');
  expect(prompt.stdout).toBe('');
  const working = snapshot();
  expect(JSON.parse(working.driver_state).activity.state).toBe('working');
  expect(working.runtime_state).toBe('running');
  expect(working.runtime_pid).toBe(foreground.pid);
  expect(working.runtime_start_identity).toBe(foreground.start);
  const deadline = Date.now() + 10000;
  const writer = new Database(path.join(f.globalDir, 'tmt.db'));
  try {
    writer.exec('BEGIN IMMEDIATE');
    fs.writeFileSync(`${s.log}.finish-turn`, '');
    await f.waitFor(
      () => events(s, 'stop-queued').length === 1,
      Math.max(0, deadline - Date.now()),
      'Stop intake completed while the private main writer is held'
    );
    expect(events(s, 'stop-queued')[0].ok).toBe(true);
    const queue = new Database(path.join(f.globalDir, 'hook-writes.db'), {
      readonly: true,
      fileMustExist: true,
    });
    try {
      const pending = queue.prepare('SELECT count(*) AS n FROM hook_writes').get() as { n: number };
      expect(pending.n).toBeGreaterThan(0);
    } finally {
      queue.close();
    }
    expect(JSON.parse(snapshot().driver_state).activity.state).toBe('working');
    await f.waitFor(
      () => events(s, 'stop-waiting').length === 1 || events(s, 'stop-hook').length === 1,
      Math.max(0, deadline - Date.now()),
      'the fixture entered its acknowledgment barrier or published completion'
    );
    // Queued is not applied: this must fail if the fixture's acknowledgment
    // barrier is removed, even on an otherwise unloaded host.
    expect(events(s, 'stop-hook')).toHaveLength(0);
    expect(events(s, 'stop-waiting')).toHaveLength(1);
  } finally {
    if (writer.inTransaction) writer.exec('ROLLBACK');
    writer.close();
  }
  await f.waitFor(
    () => events(s, 'stop-hook').length === 1,
    Math.max(0, deadline - Date.now()),
    'verified main-thread Stop acknowledged after the private writer was released'
  );
  const stop = events(s, 'stop-hook')[0];
  expect(stop.ok).toBe(true);
  expect(stop.stdout).toBe('');
  expect(stop.stderr).toBe('');
  const idle = snapshot();
  expect(JSON.parse(idle.driver_state).activity.state).toBe('idle');
  expect(idle.runtime_state).toBe('running');
  expect(idle.runtime_pid).toBe(foreground.pid);
  expect(idle.runtime_start_identity).toBe(foreground.start);
}

describe('Codex native channel product routing', { concurrent: false }, () => {
  it('disabled experimental channels resume an ended channel seat with paste and preserve exact preference bytes', async () => {
    await withFixture(async (f) => {
      const config = path.join(f.globalDir, 'config.json');
      const set = (enabled: boolean) =>
        fs.writeFileSync(config, JSON.stringify({ experimental: { channel: enabled } }));
      const refused = start(f, 'Disabled', true);
      expect(
        await waitForFileContent(refused.status, { description: 'experimental channel refused' })
      ).toBe('1');
      expect(events(refused, 'started')).toEqual([]);
      expect(events(refused, 'server-started')).toEqual([]);
      expect(records(f)).toEqual([]);
      expect(f.capture(100, refused.pane)).toContain(
        'Message channels require experimental.channel=true'
      );
      set(true);
      const first = start(f, 'Restart', true);
      const { retained, recordBytes, recordMode, original } = await (async () => {
        try {
          await ready(f, first);
          const [retained] = records(f);
          const recordBytes = fs.readFileSync(retained.file);
          const recordMode = fs.statSync(retained.file).mode & 0o777;
          expect(recordMode).toBe(0o600);
          const original = retained.record.ready.thread;
          sql(f, (db) =>
            db
              .prepare(
                `UPDATE identity_session_preferences SET remembered_harness='codex', runtime_mode='embedded', provider_session_id=?, driver_state_version=1, driver_state=? WHERE identity_id=(SELECT id FROM identities WHERE name='Restart')`
              )
              .run(original, '{ "model" : "fixture-model" }')
          );
          set(false);
          expect((await f.runCli(['resume', 'Restart'], { pane: first.pane })).code).toBe(5);
          return { retained, recordBytes, recordMode, original };
        } finally {
          await quit(first);
        }
      })();
      await f.waitFor(
        () =>
          records(f).length === 0 &&
          gone(retained.record.ready.server.pid) &&
          gone(retained.record.foreground.process!.pid) &&
          gone(retained.record.launchOwner.pid),
        10000,
        'original channel processes and lease ended'
      );
      // Keep ended evidence on disk; no product recovery or enrollment cleanup is needed.
      fs.writeFileSync(retained.file, recordBytes, { mode: recordMode });
      expect(fs.statSync(retained.file).mode & 0o777).toBe(recordMode);
      const preference = () =>
        JSON.stringify(
          sql(f, (db) =>
            db
              .prepare(
                `SELECT * FROM identity_session_preferences WHERE identity_id=(SELECT id FROM identities WHERE name='Restart')`
              )
              .get()
          )
        );
      const before = preference();
      const plain = start(f, 'Restart', 'default', {}, first.pane, true);
      try {
        await ready(f, plain);
        expect(events(plain, 'thread-resume')).toEqual([]);
        expect(events(plain, 'started')[0].args).toEqual(
          expect.arrayContaining(['resume', original, '-m', 'fixture-model'])
        );
        const trace = installTmuxTrace(f);
        const sent = await talk(f, 'Restart', 'resumed paste');
        expect(
          sent.code,
          JSON.stringify({
            result: sent,
            enrollment: JSON.parse(recordBytes.toString()),
            binding: sql(f, (db) =>
              db
                .prepare(
                  `SELECT b.* FROM bindings b JOIN identities i ON b.identity_id=i.id WHERE i.name='Restart'`
                )
                .get()
            ),
          })
        ).toBe(0);
        await f.waitFor(
          () => events(plain, 'paste').some((event) => event.line?.includes('resumed paste')),
          5000,
          'resumed foreground consumed paste'
        );
        expect(writes(trace, plain.pane).length).toBeGreaterThan(0);
        expect(fs.readFileSync(retained.file)).toEqual(recordBytes);
        expect(fs.statSync(retained.file).mode & 0o777).toBe(recordMode);
      } finally {
        await quit(plain);
      }
      expect(preference()).toBe(before);
      set(true);
      const restored = start(f, 'Restart', 'default', {}, first.pane, true);
      restored.channel = true;
      try {
        await ready(f, restored);
        expect(events(restored, 'thread-resume')).toHaveLength(1);
        expect(events(restored, 'thread-resume')[0].thread).toBe(original);
        expect(events(restored, 'paste')).toEqual([]);
      } finally {
        await quit(restored);
      }
      expect(preference()).toBe(before);
      await f.waitFor(() => records(f).length === 0, 5000, 'restored enrollment retired');
    });
  }, 60000);

  it('an eager fresh SessionStart waits for admission and remembers the exact foreground', async () => {
    await withE2EFixture(async (f) => {
      const worker = start(f, 'EagerHook', true, {
        MOCK_EAGER_HOOK_MODEL: 'fixture-eager-model',
        MOCK_ACTIVITY_HOOKS: '1',
      });
      await ready(f, worker);
      await f.waitFor(
        () => events(worker, 'hook').length === 1,
        10000,
        'eager startup hook completed'
      );
      const hook = events(worker, 'hook')[0];
      const [{ record }] = records(f);
      expect(hook.thread).toBe(record.ready.thread);
      expect(hook.ok).toBe(true);
      expect(hook.stderr).toBe('');
      expect(hook.elapsedMs).toBeLessThan(2500);
      expect(JSON.parse(hook.stdout as string).hookSpecificOutput.additionalContext).toContain(
        'EagerHook'
      );
      const saved = sql(f, (db) =>
        db
          .prepare(
            `SELECT b.runtime_pid, b.observed_provider_session_id, p.provider_session_id, p.driver_state FROM bindings b JOIN identity_session_preferences p ON b.identity_id=p.identity_id JOIN identities i ON i.id=b.identity_id WHERE i.name='EagerHook'`
          )
          .get()
      ) as {
        runtime_pid: number;
        observed_provider_session_id: string;
        provider_session_id: string;
        driver_state: string;
      };
      expect(saved.runtime_pid).toBe(record.foreground.process!.pid);
      expect(saved.observed_provider_session_id).toBe(record.ready.thread);
      expect(saved.provider_session_id).toBe(record.ready.thread);
      expect(JSON.parse(saved.driver_state).model).toBe('fixture-eager-model');
      expect((await talk(f, 'EagerHook', 'prove verified Stop')).code).toBe(0);
      await assertTurnActivity(f, worker, 'EagerHook', record.foreground.process!);
      expect(events(worker, 'thread-start')).toHaveLength(1);
      expect(events(worker, 'thread-resume')).toEqual([]);
      const server = record.ready.server.pid;
      await quit(worker);
      await f.waitFor(
        () => gone(server) && records(f).length === 0,
        10000,
        'eager scenario owned endpoint cleanup'
      );
    });
  });

  it('first opt-in channel hook remembers its session and model without replacing foreground admission', async () => {
    await withE2EFixture(async (f) => {
      const worker = start(f, 'HookModel', true, { MOCK_HOOK_MODEL: 'fixture-hook-model' });
      await ready(f, worker);
      const [{ record }] = records(f);
      const foreground = record.foreground.process!;
      const trace = installTmuxTrace(f);
      expect((await talk(f, 'HookModel', 'observe first hook model')).code).toBe(0);
      await f.waitFor(() => events(worker, 'hook').length === 1, 10000, 'real first enrolled hook');
      const result = events(worker, 'hook')[0];
      expect(result.ok).toBe(true);
      expect(result.stderr).toBe('');
      expect(JSON.parse(result.stdout as string).hookSpecificOutput.additionalContext).toContain(
        'HookModel'
      );
      const saved = sql(f, (db) =>
        db
          .prepare(
            `SELECT b.runtime_pid, b.runtime_start_identity, b.observed_provider_session_id, p.provider_session_id, p.driver_state FROM bindings b JOIN identity_session_preferences p ON b.identity_id=p.identity_id JOIN identities i ON i.id=b.identity_id WHERE i.name='HookModel'`
          )
          .get()
      ) as {
        runtime_pid: number;
        runtime_start_identity: string;
        observed_provider_session_id: string;
        provider_session_id: string;
        driver_state: string;
      };
      expect(saved.runtime_pid).toBe(foreground.pid);
      expect(saved.runtime_start_identity).toBe(foreground.start);
      expect(saved.runtime_pid).not.toBe(record.ready.server.pid);
      expect(saved.observed_provider_session_id).toBe(record.ready.thread);
      expect(saved.provider_session_id).toBe(record.ready.thread);
      expect(JSON.parse(saved.driver_state).model).toBe('fixture-hook-model');
      expect(records(f)[0].record.foreground.process).toEqual(foreground);
      expect(events(worker, 'queue')).toHaveLength(1);
      expect(events(worker, 'paste')).toEqual([]);
      expect(writes(trace, worker.pane)).toEqual([]);
      await quit(worker);
      await f.waitFor(
        () => gone(record.ready.server.pid) && records(f).length === 0,
        5000,
        'owned app-server and enrollment gone after first hook'
      );
    });
  });

  it.each(['workspace-write', 'read-only', 'danger-full-access'])(
    'preserves private Codex permissions and user roots under %s',
    async (mode) => {
      await withE2EFixture(async (f) => {
        const userRoot = path.join(f.root, 'user-writable-root');
        fs.mkdirSync(userRoot);
        const worker = start(
          f,
          'Permissions',
          false,
          { MOCK_SANDBOX_MODE: mode },
          undefined,
          false,
          ['--add-dir', userRoot]
        );
        const config = path.join(worker.home, 'config.toml');
        const original = fs.readFileSync(config, 'utf8');
        await ready(f, worker);
        expect(events(worker, 'started')[0].args).toEqual([
          '--no-daemon',
          '--add-dir',
          userRoot,
          '-c',
          expect.stringContaining(' __digest-hook codex --discover-launch'),
        ]);
        expect(fs.readFileSync(config, 'utf8')).toBe(original);
        await quit(worker);
        expect(records(f)).toEqual([]);
      });
    }
  );

  it('Default launches plain Codex without enrollment and processes paste', async () => {
    await withE2EFixture(async (f) => {
      const worker = start(f, 'Default', 'default');
      await ready(f, worker);
      expect(records(f)).toEqual([]);
      expect(events(worker, 'thread-start')).toEqual([]);
      expect(events(worker, 'attached')).toEqual([]);
      expect(events(worker, 'started')[0].args).toEqual([
        '--no-daemon',
        '-c',
        expect.stringContaining(' __digest-hook codex --discover-launch'),
      ]);
      expect(f.capture(200, worker.pane)).not.toContain('uses paste delivery:');
      const trace = installTmuxTrace(f);
      expect((await talk(f, 'Default', 'default plain control')).code).toBe(0);
      await f.waitFor(
        () => events(worker, 'paste').some((e) => e.line?.includes('default plain control')),
        10000,
        'Default foreground processed paste'
      );
      expect(events(worker, 'queue')).toEqual([]);
      expect(writes(trace, worker.pane).length).toBeGreaterThan(0);
      await quit(worker);
      expect(records(f)).toEqual([]);
    });
  });

  it('explicit opt-in enrolls on a qualified build and cleans the owned endpoint on Ctrl-C', async () => {
    await withE2EFixture(async (f) => {
      const worker = start(f, 'OptIn', true);
      await ready(f, worker);
      const [{ file, record }] = records(f);
      const trace = installTmuxTrace(f);
      expect((await talk(f, 'OptIn', 'opt-in native')).code).toBe(0);
      expect(events(worker, 'queue')).toHaveLength(1);
      expect(events(worker, 'paste')).toEqual([]);
      expect(writes(trace, worker.pane)).toEqual([]);
      f.tmux(['send-keys', '-t', worker.pane, 'C-c']);
      expect(
        await waitForFileContent(worker.status, { description: 'Ctrl-C reaped foreground' })
      ).toBe('130');
      await f.waitFor(
        () =>
          gone(record.ready.server.pid) &&
          !fs.existsSync(file) &&
          !fs.existsSync(path.join(path.dirname(file), record.generation)),
        10000,
        'Ctrl-C endpoint, capability and record cleanup'
      );
    });
  }, 60000);

  for (const [reason, extra] of [
    ['unqualified build', { MOCK_VERSION: '0.160.1' }],
    ['qualification advisory', { MOCK_VERSION: '0.159.4' }],
    ['missing app-server', { MOCK_SERVER_FAILURE: '1' }],
  ] as Array<[string, Record<string, string>]>) {
    it(`${reason} does not affect plain Default launch; strict mode fails`, async () => {
      await withE2EFixture(async (f) => {
        const worker = start(f, 'Fallback', 'default', extra);
        await ready(f, worker);
        const output = f.capture(200, worker.pane);
        expect(output).not.toContain('uses paste delivery:');
        expect(records(f)).toEqual([]);
        expect(events(worker, 'thread-start')).toEqual([]);
        const trace = installTmuxTrace(f);
        expect((await talk(f, 'Fallback', 'plain control')).code).toBe(0);
        await f.waitFor(
          () => events(worker, 'paste').some((e) => e.line?.includes('plain control')),
          10000,
          'plain foreground processed paste'
        );
        expect(writes(trace, worker.pane).length).toBeGreaterThan(0);
        await quit(worker);
        const strict = start(f, 'Strict', true, extra);
        expect(
          await waitForFileContent(strict.status, {
            description: 'strict launch refused after bounded startup',
            timeoutMs: 30000,
          })
        ).toBe('1');
        expect(events(strict, 'started')).toEqual([]);
        expect(f.capture(200, strict.pane)).not.toContain('uses paste delivery:');
        expect(records(f)).toEqual([]);
      });
    }, 60000);
  }

  for (const [mode, failure] of [
    ['default', ''],
    [false, ''],
    [true, ''],
    ['default', 'refused'],
    ['default', 'mismatch'],
    [true, 'refused'],
    [true, 'mismatch'],
  ] as Array<[boolean | 'default', string]>) {
    it(`exact resume mode=${mode} ${failure || 'uses the remembered thread'} without substitution`, async () => {
      await withE2EFixture(async (f) => {
        const usesChannel = mode !== false;
        const first = start(f, 'Resume', true);
        await ready(f, first);
        const original = records(f)[0].record.ready.thread;
        await quit(first);
        // This protocol peer has no provider lifecycle hooks. Seed only the
        // historical hook-owned preference; real CLI selects the exact session.
        sql(f, (db) =>
          db
            .prepare(
              `UPDATE identity_session_preferences SET remembered_harness='codex', runtime_mode='embedded', provider_session_id=? WHERE identity_id=(SELECT id FROM identities WHERE name='Resume')`
            )
            .run(original)
        );
        const resumed = start(
          f,
          'Resume',
          mode,
          failure ? { MOCK_RESUME_FAILURE: failure } : {},
          first.pane,
          true
        );
        if (usesChannel && failure) {
          expect(
            await waitForFileContent(resumed.status, {
              description: 'strict exact-resume refusal',
            })
          ).toBe('1');
          expect(events(resumed, 'started')).toEqual([]);
          expect(events(resumed, 'thread-start')).toEqual([]);
          expect(events(resumed, 'thread-resume')).toHaveLength(1);
          expect(records(f)).toEqual([]);
          expect(f.capture(200, resumed.pane)).not.toContain('uses paste delivery:');
          return;
        }
        resumed.channel = usesChannel;
        await ready(f, resumed);
        expect(events(resumed, 'thread-start')).toEqual([]);
        expect(events(resumed, 'thread-resume')).toHaveLength(usesChannel ? 1 : 0);
        if (usesChannel) expect(events(resumed, 'thread-resume')[0].thread).toBe(original);
        const trace = installTmuxTrace(f);
        expect((await talk(f, 'Resume', 'resumed message')).code).toBe(0);
        if (!usesChannel) {
          expect(records(f)).toEqual([]);
          expect(events(resumed, 'started')[0].args).toEqual([
            'resume',
            '-c',
            expect.stringContaining(' __digest-hook codex --discover-launch'),
            original,
            '--no-daemon',
          ]);
          expect(
            f.capture(200, resumed.pane).match(/tmt: Resume uses paste delivery:/g) ?? []
          ).toHaveLength(0);
          await f.waitFor(
            () => events(resumed, 'paste').some((e) => e.line?.includes('resumed message')),
            10000,
            'original plain resume received paste'
          );
          expect(writes(trace, resumed.pane).length).toBeGreaterThan(0);
        } else {
          expect(records(f)[0].record.ready.thread).toBe(original);
          expect(events(resumed, 'attached')).toHaveLength(1);
          expect(events(resumed, 'queue')).toHaveLength(1);
          expect(events(resumed, 'paste')).toEqual([]);
          expect(writes(trace, resumed.pane)).toEqual([]);
        }
        await quit(resumed);
        await f.waitFor(() => records(f).length === 0, 5000, 'resumed endpoint enrollment retired');
      });
    }, 60000);
  }

  it.each([0, null])(
    'flagless and failed explicit channel resume preserve channel=%s',
    async (remembered) => {
      await withE2EFixture(async (f) => {
        const first = start(f, 'PlainResume', false);
        await ready(f, first);
        await quit(first);
        const original = '55555555-5555-4555-8555-555555555555';
        // The protocol peer has no lifecycle hooks; seed its exact remembered session.
        sql(f, (db) =>
          db
            .prepare(
              `UPDATE identity_session_preferences SET remembered_harness='codex', runtime_mode='embedded', provider_session_id=?, channel=? WHERE identity_id=(SELECT id FROM identities WHERE name='PlainResume')`
            )
            .run(original, remembered)
        );
        const preference = () =>
          sql(f, (db) =>
            db
              .prepare(
                `SELECT channel,provider_session_id FROM identity_session_preferences WHERE identity_id=(SELECT id FROM identities WHERE name='PlainResume')`
              )
              .get()
          );
        expect(preference()).toEqual({ channel: remembered, provider_session_id: original });
        const plain = start(f, 'PlainResume', 'default', {}, first.pane, true);
        await ready(f, plain);
        expect(events(plain, 'started')[0].args).toEqual([
          'resume',
          '-c',
          expect.stringContaining(' __digest-hook codex --discover-launch'),
          original,
          '--no-daemon',
        ]);
        expect(records(f)).toEqual([]);
        await quit(plain);
        expect(preference()).toEqual({ channel: remembered, provider_session_id: original });
        const resumed = start(
          f,
          'PlainResume',
          true,
          { MOCK_RESUME_FAILURE: 'refused' },
          first.pane,
          true
        );
        expect(
          await waitForFileContent(resumed.status, {
            description: 'explicit channel enrollment refused',
          })
        ).toBe('1');
        expect(events(resumed, 'thread-resume')).toHaveLength(1);
        expect(events(resumed, 'thread-resume')[0].thread).toBe(original);
        expect(events(resumed, 'started')).toEqual([]);
        expect(events(resumed, 'thread-start')).toEqual([]);
        expect(preference()).toEqual({ channel: remembered, provider_session_id: original });
        expect(records(f)).toEqual([]);
        expect(f.capture(200, resumed.pane)).not.toContain('uses paste delivery:');
      });
    },
    60000
  );

  it('explicit opt-in channel hooks preserve the foreground and remembered model through exact resume', async () => {
    await withE2EFixture(async (f) => {
      const preference = () =>
        sql(f, (db) =>
          db
            .prepare(
              `SELECT b.runtime_pid, b.runtime_start_identity, b.observed_provider_session_id, p.provider_session_id, p.driver_state FROM bindings b JOIN identity_session_preferences p ON b.identity_id=p.identity_id JOIN identities i ON i.id=b.identity_id WHERE i.name='HookModel'`
            )
            .get()
        ) as {
          runtime_pid: number;
          runtime_start_identity: string;
          observed_provider_session_id: string;
          provider_session_id: string;
          driver_state: string;
        };
      const first = start(f, 'HookModel', true, {
        MOCK_HOOK_MODEL: 'fixture-first-model',
        MOCK_ACTIVITY_HOOKS: '1',
        TMT_HOOK_DEBUG: '1',
      });
      await ready(f, first);
      const original = records(f)[0].record.ready.thread;
      const trace = installTmuxTrace(f);
      const exerciseHook = async (s: Session, phase: 'initial' | 'resume', model: string) => {
        const [{ record }] = records(f);
        const foreground = record.foreground.process!;
        trace.clear();
        expect((await talk(f, 'HookModel', 'observe hook model')).code).toBe(0);
        let result: Event | undefined;
        try {
          await f.waitFor(
            () => events(s, 'hook').length === 1,
            10000,
            'real enrolled lifecycle hook'
          );
          result = events(s, 'hook')[0];
          expect(result.ok).toBe(true);
          expect(result.stderr).toBe('');
          expect(
            JSON.parse(result.stdout as string).hookSpecificOutput.additionalContext
          ).toContain('HookModel');
        } catch (error) {
          try {
            console.error(
              'Codex SessionStart failure evidence:',
              JSON.stringify({
                phase,
                binding: record.bindingId,
                launchOwner: record.launchOwner,
                foreground,
                thread: original,
                hookArrived: events(s, 'hook-arrived').length,
                hook: result && {
                  ok: result.ok,
                  elapsedMs: result.elapsedMs,
                  stdout: String(result.stdout).slice(0, 4096),
                  stderr: String(result.stderr).slice(0, 4096),
                },
                preference: preference(),
                learning: sessionLearning(f).slice(-4),
              })
            );
          } catch (captureError) {
            console.error('Could not capture Codex SessionStart failure evidence:', captureError);
          }
          throw error;
        }
        const saved = preference();
        expect(saved.runtime_pid).toBe(foreground.pid);
        expect(saved.runtime_start_identity).toBe(foreground.start);
        expect(saved.runtime_pid).not.toBe(record.ready.server.pid);
        expect(saved.observed_provider_session_id).toBe(original);
        expect(saved.provider_session_id).toBe(original);
        expect(JSON.parse(saved.driver_state).model).toBe(model);
        await assertTurnActivity(f, s, 'HookModel', foreground);
        expect(records(f)[0].record.foreground.process).toEqual(foreground);
        expect(events(s, 'queue')).toHaveLength(1);
        expect(events(s, 'paste')).toEqual([]);
        expect(writes(trace, s.pane)).toEqual([]);
        await quit(s);
        await f.waitFor(
          () => gone(record.ready.server.pid) && records(f).length === 0,
          5000,
          'hook scenario owned app-server and enrollment gone'
        );
      };
      await exerciseHook(first, 'initial', 'fixture-first-model');
      const resumed = start(
        f,
        'HookModel',
        true,
        {
          MOCK_HOOK_MODEL: 'fixture-resumed-model',
          MOCK_ACTIVITY_HOOKS: '1',
          TMT_HOOK_DEBUG: '1',
        },
        first.pane,
        true
      );
      await ready(f, resumed);
      expect(events(resumed, 'thread-start')).toEqual([]);
      expect(events(resumed, 'thread-resume')).toHaveLength(1);
      expect(events(resumed, 'thread-resume')[0].params).toMatchObject({
        threadId: original,
        model: 'fixture-first-model',
      });
      expect(records(f)[0].record.ready.thread).toBe(original);
      const argv = events(resumed, 'started')[0].args as string[];
      expect(argv[0]).toBe('resume');
      expect(argv).toContain('--remote');
      expect(argv.slice(argv.indexOf('-m'), argv.indexOf('-m') + 2)).toEqual([
        '-m',
        'fixture-first-model',
      ]);
      expect(argv.at(-1)).toBe(original);
      await exerciseHook(resumed, 'resume', 'fixture-resumed-model');
    });
  }, 60000);

  for (const channel of [false, true])
    for (const { setup, legacy } of [
      { setup: false, legacy: false },
      { setup: true, legacy: false },
      { setup: false, legacy: true },
    ]) {
      it(`Digest Codex channel=${channel} setup=${setup} legacy=${legacy} fresh/resume delivers each held request on its own prompt without double observations`, async () => {
        await withE2EFixture(async (f) => {
          const name = 'FocusedCodex';
          const created = await f.runJsonCli<{ identity: { id: string } }>([
            'identity',
            'create',
            'DigestOwner',
          ]);
          expect(created.code).toBe(0);
          const owner = created.json!.identity.id;
          let prior: Session | undefined;
          let definitions: unknown;
          let remembered: string | undefined;
          const trace = channel ? installTmuxTrace(f) : undefined;
          for (const resume of [false, true]) {
            const s = start(
              f,
              name,
              channel,
              {
                MOCK_DIGEST_HOOKS: '1',
                MOCK_LEGACY_HOOKS: legacy ? '1' : '0',
                MOCK_TRUST_HOOKS: '1',
                MOCK_DIGEST_SETUP: setup ? '1' : '0',
                MOCK_AUTOREPLY: '0',
              },
              prior?.pane,
              resume
            );
            await ready(f, s);
            await f.waitFor(
              () => events(s, 'digest-definitions').length === 1,
              5000,
              'provider read actual launch hook definitions'
            );
            const composed = events(s, 'digest-definitions')[0].hooks;
            if (resume) expect(composed).toEqual(definitions);
            else definitions = composed;
            const step = async (name: string, more: Record<string, unknown> = {}) => {
              publishDigestStep(s, { name, ...more });
              try {
                await f.waitFor(
                  () => events(s, 'digest-step-done').some((e) => e.step === name),
                  10000,
                  `owned hook step ${name}`
                );
              } catch (error) {
                const tail = fs.readFileSync(s.log, 'utf8').split('\n').slice(-21).join('\n');
                throw new Error(
                  `${String(error)}; launch=${resume ? 'resume' : 'fresh'}, channel=${channel}, setup=${setup}\nProvider pane:\n${f.capture(60, s.pane)}\nRecent fixture events:\n${tail}`,
                  { cause: error }
                );
              }
            };
            await step('start', {
              hookEvent: 'SessionStart',
              source: resume ? 'resume' : 'startup',
            });
            trace?.clear();
            const session = events(s, 'digest-step-done')[0].session as string;
            if (resume) expect(session).toBe(remembered);
            else remembered = session;
            await step('prompt', { hookEvent: 'UserPromptSubmit' });
            expect(events(s, 'digest-handler').filter((e) => e.step === 'start')).toHaveLength(1);
            expect(events(s, 'digest-handler').filter((e) => e.step === 'prompt')).toHaveLength(1);
            const identity = sql(f, (db) =>
              db.prepare('SELECT id FROM identities WHERE name=?').get(name)
            ) as { id: string };
            const api = (operation: string, input: unknown) =>
              JSON.parse(
                execFileSync(f.executables.cli.executable, [...f.executables.cli.args, 'api'], {
                  input: JSON.stringify({ version: 1, operation, input }),
                  encoding: 'utf8',
                  timeout: 5000,
                  env: {
                    PATH: f.wrapperDir + ':' + process.env.PATH,
                    HOME: f.root,
                    TMT_HOME: f.globalDir,
                  },
                })
              );
            const policy = {
              identityId: identity.id,
              ownerIdentityId: owner,
              setterIdentityId: owner,
              expectedRevision: resume ? 2 : 0,
            };
            expect(
              api('digest.policy.set', { ...policy, untilMs: Date.now() + 600000 })
            ).toMatchObject({ active: true });
            const requests: string[] = [];
            for (const text of ['First ordered decision', 'Second ordered review']) {
              const result = await f.runJsonCli<Record<string, unknown>>([
                'talk',
                name,
                text,
                '--kind',
                text.startsWith('First') ? 'decision' : 'review',
                '--detach',
              ]);
              expect(result.json).toMatchObject({ status: 'queued', digest: true });
              requests.push(result.json!.requestId as string);
            }
            const batch = () =>
              sql(f, (db) =>
                db
                  .prepare(
                    'SELECT state FROM focus_checklists WHERE identity_id=? ORDER BY created_at_ms,id'
                  )
                  .all(identity.id)
              ) as { state: string }[];
            const before = batch().length;
            const historyCheckpoint = api('digest.checklist.history', {
              identityId: identity.id,
            }).throughSequence;
            await step('stale', { session: 'stale-session' });
            await step('recursive', { active: true });
            await step('subagent', { hookEvent: 'SubagentStop' });
            expect(batch()).toHaveLength(before);
            expect(events(s, 'digest-continuation')).toEqual([]);
            const notices = () =>
              events(s, 'digest-handler')
                .filter((entry) => entry.stdout)
                .map((entry) => JSON.parse(String(entry.stdout)))
                .filter((value) => value.systemMessage);
            expect(notices()).toEqual([]);
            // An ordinary Stop observer is still allowed to record idle. Start
            // the next turn before testing bypasses, keeping verified-idle delivery separate.
            await step('working-again', { hookEvent: 'UserPromptSubmit', turn: 'working-again' });
            const bypass = await f.runJsonCli<Record<string, unknown>>([
              'talk',
              name,
              'urgent bypass',
              '--urgent',
              '--detach',
            ]);
            expect(bypass.code).toBe(0);
            expect(bypass.json!.digest).toBeUndefined();
            const own = await f.runJsonCli<Record<string, unknown>>([
              'talk',
              name,
              'owner bypass',
              '--identity',
              owner,
              '--detach',
            ]);
            expect(own.code).toBe(0);
            expect(own.json!.digest).toBeUndefined();
            // A bypass delivery may hand the held checklist off itself; the boundary starts only
            // once both bypass talks settled and no checklist is still claimed (#5459).
            const bypasses = [bypass.json!.requestId, own.json!.requestId] as string[];
            await f.waitFor(
              () =>
                (
                  sql(f, (db) =>
                    db
                      .prepare(
                        "SELECT COUNT(*) AS count FROM request_attempts WHERE request_id IN (?,?) AND status IN ('prepared','sending')"
                      )
                      .get(...bypasses)
                  ) as { count: number }
                ).count === 0 &&
                api('digest.policy.show', { identities: [identity.id] }).policies[0]
                  .activeChecklist === null,
              10000,
              'bypass talks settled with no claimed Digest checklist'
            );
            await step('boundary', { turn: 'working-again' });
            const continuations = events(s, 'digest-continuation');
            const diagnostics = () =>
              `Digest boundary: ${JSON.stringify(digestStopDiagnostics({ provider: 'codex', channel, setup, resume, legacy, step: 'boundary' }, sessionLearning(f), events(s, 'digest-handler')))}`;
            // A continuation has no new prompt. It must not consume either reply.
            expect(continuations, diagnostics()).toEqual([]);
            expect(notices()).toHaveLength(legacy && !resume ? 1 : 0);
            if (legacy && !resume)
              expect(notices()[0]).toEqual({
                systemMessage:
                  'tmt: This session was started by an older tmt. Restart it to use the current hooks.',
              });
            // Release the two requests to verified idle delivery. A bypass may
            // already have handed one off, so only flush outstanding work.
            api('digest.checklist.dueNow', { identityId: identity.id });
            const captured = (id: string) =>
              sql(f, (db) =>
                db
                  .prepare(
                    'SELECT prompt_text FROM request_passthrough WHERE request_id=? AND records_reply=1'
                  )
                  .get(id)
              ) as { prompt_text: string } | undefined;
            for (const [index, id] of requests.entries()) {
              if (!captured(id)) {
                expect(
                  api('digest.checklist.flush', { identityId: identity.id }),
                  diagnostics()
                ).toMatchObject({ state: 'delivered' });
              }
              const text = captured(id)!.prompt_text;
              if (channel) {
                expect(events(s, 'queue').filter((event) => event.content === text)).toHaveLength(
                  1
                );
              }
              expect(text.match(/TMT Digest checklist/g)).toHaveLength(1);
              expect(text).toContain(
                index === 0 ? 'First ordered decision' : 'Second ordered review'
              );
              expect(text).not.toContain(
                index === 0 ? 'Second ordered review' : 'First ordered decision'
              );
              expect(text).toContain('your final message is recorded as the reply');
              expect(text).not.toContain('--receipt');
              const turn = 'held-' + index;
              await step(turn, { hookEvent: 'UserPromptSubmit', turn, prompt: text });
              await step(turn + '-stop', { turn });
            }
            if (trace) {
              expect(trace.commands()).toContain('list-panes');
              expect(writes(trace, s.pane)).toEqual([]);
              expect(events(s, 'paste')).toEqual([]);
            }
            expect(batch().slice(before), diagnostics()).toEqual([
              { state: 'delivered' },
              { state: 'delivered' },
            ]);
            const history = api('digest.checklist.history', {
              identityId: identity.id,
              after: historyCheckpoint,
            });
            expect(history.checklists).toHaveLength(2);
            for (const checklist of history.checklists) {
              expect(checklist).toMatchObject({
                settlementSequence: expect.any(Number),
                claimedAtMs: expect.any(Number),
                settledAtMs: expect.any(Number),
                outcome: 'delivered',
                opportunity: 'idle',
                sealedCount: 1,
                retainedCount: 1,
                membershipComplete: true,
                nextItemAfter: null,
              });
              expect(checklist.settlementSequence).toBeGreaterThan(historyCheckpoint);
              expect(checklist.items).toHaveLength(1);
              expect(Object.keys(checklist.items[0]).sort()).toEqual([
                'contextObservedAtMs',
                'contextTokensAtArrival',
                'createdAtMs',
                'phaseAtArrival',
                'sequence',
              ]);
            }
            expect(history.checklists[0].items[0].sequence).toBeLessThan(
              history.checklists[1].items[0].sequence
            );
            expect(
              api('digest.checklist.history', {
                identityId: identity.id,
                after: history.throughSequence,
              }).checklists
            ).toEqual([]);

            expect(
              sql(f, (db) =>
                db
                  .prepare(
                    'SELECT COUNT(*) AS count FROM request_responses WHERE request_id IN (?,?)'
                  )
                  .get(...requests)
              )
            ).toEqual({ count: 0 });
            const stops = events(s, 'digest-handler').filter((e) => e.step === 'boundary');
            expect(stops).toHaveLength(2);
            expect(stops.every((e) => e.ok === true && e.stderr === '')).toBe(true);
            const saved = sql(f, (db) =>
              db
                .prepare(
                  'SELECT driver_state FROM identity_session_preferences WHERE identity_id=?'
                )
                .get(identity.id)
            ) as { driver_state: string };
            if (!setup) expect(JSON.parse(saved.driver_state).consumption).toBeUndefined();
            await step('empty', { turn: 'held-1' });
            expect(notices()).toHaveLength(legacy && !resume ? 1 : 0);
            expect(events(s, 'digest-continuation')).toHaveLength(continuations.length);
            expect(
              api('digest.policy.clear', {
                ...policy,
                expectedRevision: policy.expectedRevision + 1,
              })
            ).toMatchObject({ active: false });
            await quit(s);
            await f.waitFor(() => records(f).length === 0, 5000, 'owned channel cleanup');
            prior = s;
          }
        });
      }, 90000);
    }

  for (const { args, inlineHooks } of [
    { args: ['--disable', 'hooks'] },
    { args: ['-c', 'allow_managed_hooks_only=true'] },
    { args: ['-c', 'hooks.Stop=[]', '-c', 'hooks.Stop=[]'] },
    { args: [], inlineHooks: true },
  ]) {
    it(`Digest composition refusal preserves Codex user argv ${inlineHooks ? 'with config.toml hooks' : args.join(' ')}`, async () => {
      await withE2EFixture(async (f) => {
        const s = start(
          f,
          'FallbackDigest',
          false,
          inlineHooks ? { MOCK_DIGEST_INLINE_HOOKS: '1' } : {},
          undefined,
          false,
          args
        );
        await ready(f, s);
        expect(events(s, 'started')[0].args).toEqual(['--no-daemon', ...args]);
        expect(
          f
            .capture(200, s.pane)
            .split('\n')
            .filter((line) => line.includes('session-only Digest hooks unavailable'))
        ).toHaveLength(1);
        expect(
          sql(f, (db) =>
            db
              .prepare(
                "SELECT COUNT(*) AS count FROM bindings b JOIN identities i ON i.id=b.identity_id WHERE i.name='FallbackDigest' AND i.retired_at_ms IS NULL"
              )
              .get()
          )
        ).toEqual({ count: 1 });
        await quit(s);
        if (inlineHooks) {
          expect(fs.readFileSync(path.join(s.home, 'config.toml'), 'utf8')).toBe(inlineHookConfig);
        }
      });
    }, 60000);
  }

  it('untrusted Digest hooks remain skipped without claiming or approving trust', async () => {
    await withE2EFixture(async (f) => {
      const s = start(f, 'UntrustedDigest', false, {
        MOCK_DIGEST_HOOKS: '1',
        MOCK_TRUST_HOOKS: '0',
      });
      await ready(f, s);
      publishDigestStep(s, { name: 'skipped' });
      await f.waitFor(
        () => events(s, 'digest-step-done').length === 1,
        5000,
        'fake provider skipped untrusted hooks'
      );
      expect(events(s, 'digest-skipped')).toHaveLength(1);
      expect(events(s, 'digest-handler')).toEqual([]);
      expect(
        sql(f, (db) => db.prepare('SELECT COUNT(*) AS count FROM focus_checklists').get())
      ).toEqual({ count: 0 });
      const args = events(s, 'started')[0].args as string[];
      expect(args).not.toContain('--dangerously-bypass-hook-trust');
      await quit(s);
    });
  }, 60000);

  it('publishes a Digest step only after its private preparation is complete', async () => {
    await withE2EFixture(async (f) => {
      const s = start(f, 'AtomicDigest', true, { MOCK_DIGEST_HOOKS: '1', MOCK_TRUST_HOOKS: '0' });
      await ready(f, s);
      const destination = `${s.log}.digest-step`;
      const write = fs.writeFileSync.bind(fs);
      let preparations = 0;
      try {
        // Expose the real writer's empty-file boundary deterministically. The
        // watched path must remain absent until all JSON bytes are complete.
        const writer = vi.spyOn(fs, 'writeFileSync').mockImplementation((file, data, options) => {
          expect(file === destination, 'writer must not expose the watched path').toBe(false);
          write(file, '', options);
          expect(fs.existsSync(destination)).toBe(false);
          write(file, data, options);
          preparations += 1;
        });
        try {
          publishDigestStep(s, { name: 'atomic-publication' });
        } finally {
          writer.mockRestore();
        }
        expect(preparations).toBe(1);
        await f.waitFor(
          () => events(s, 'digest-step-done').length === 1,
          5000,
          'native peer consumed complete atomic step'
        );
        expect(events(s, 'digest-step-done')[0].step).toBe('atomic-publication');
        expect(events(s, 'digest-skipped')).toHaveLength(1);
        expect(events(s, 'digest-handler')).toEqual([]);
        expect(fs.existsSync(destination)).toBe(false);
      } finally {
        await quit(s);
        await f.waitFor(() => records(f).length === 0, 5000, 'atomic step owned channel cleanup');
      }
    });
  });

  it('captures only the answering Codex turn without a write grant or an explicit reply', async () => {
    await withE2EFixture(async (f) => {
      const worker = start(f, 'Readonly', true, {
        MOCK_AUTOREPLY: '0',
        MOCK_DIGEST_HOOKS: '1',
        MOCK_TRUST_HOOKS: '1',
        MOCK_SANDBOX_MODE: 'read-only',
      });
      await ready(f, worker);
      expect(events(worker, 'started')[0].args).not.toContain('--add-dir');
      const step = async (name: string, turn: string, fields: Record<string, string>) => {
        publishDigestStep(worker, { name, turn, ...fields });
        await f.waitFor(
          () => events(worker, 'digest-step-done').some((e) => e.step === name),
          10000,
          name
        );
        const handlers = events(worker, 'digest-handler').filter((e) => e.step === name);
        expect(handlers.length).toBeGreaterThan(0);
        expect(handlers.every((e) => e.ok === true && e.stderr === '')).toBe(true);
      };
      await step('start', 'previous', { hookEvent: 'SessionStart' });
      await step('working', 'previous', { hookEvent: 'UserPromptSubmit' });
      const sent = await talk(f, 'Readonly', 'queued while working');
      expect(sent.json).toMatchObject({ status: 'sent' });
      const id = sent.json!.requestId as string;
      const state = () =>
        sql(f, (db) =>
          db
            .prepare(
              'SELECT p.state,r.body FROM request_passthrough p LEFT JOIN request_responses r USING(request_id) WHERE p.request_id=?'
            )
            .get(id)
        );
      const queued = () =>
        events(worker, 'channel').find((e) => e.content?.includes('queued while working'));
      await f.waitFor(() => !!queued(), 10000, 'queued channel input');
      const prompt = queued()!.content!;
      expect(prompt).toContain('your final message is recorded as the reply');
      expect(prompt).not.toContain('--receipt');
      await step('old-stop', 'previous', { final: 'unrelated' });
      expect(state()).toEqual({ state: 'pending', body: null });
      await step('answer', 'answering', { hookEvent: 'UserPromptSubmit', prompt });
      expect(state()).toEqual({ state: 'bound', body: null });
      await step('empty-stop', 'answering', {});
      expect(state()).toEqual({ state: 'bound', body: null });
      await step('answer-stop', 'answering', { final: 'captured by Stop' });
      await f.waitFor(
        () => (state() as { body?: string })?.body === 'captured by Stop',
        10000,
        'durable captured reply'
      );
      expect(state()).toEqual({ state: 'answered', body: 'captured by Stop' });
      await quit(worker);
      await f.waitFor(() => records(f).length === 0, 5000, 'read-only channel cleanup');
    });
  }, 60000);

  it('queue receipt is delivery only; durable reply completes and name/raw sends never paste', async () => {
    await withE2EFixture(async (f) => {
      const worker = start(f, 'Worker', true, { MOCK_AUTOREPLY: '0' });
      await ready(f, worker);
      const trace = installTmuxTrace(f);
      for (const target of ['Worker', worker.pane]) {
        const result = await talk(f, target, `native to ${target}`);
        expect(result.code, result.stdout + result.stderr).toBe(0);
        expect(result.json).toMatchObject({ status: 'sent' });
        // Public sent means receipt acceptance, never provider processing or reply.
        expect(result.json).not.toHaveProperty('response');

        const id = result.json!.requestId as string;
        expect(
          sql(f, (db) =>
            db.prepare('SELECT body FROM request_responses WHERE request_id = ?').get(id)
          )
        ).toBeUndefined();
        await f.waitFor(
          () =>
            events(worker, 'channel').some((event) =>
              event.content?.includes(`native to ${target}`)
            ),
          10000,
          'accepted input published by the mock foreground'
        );
        const content = events(worker, 'channel').find((e) =>
          e.content?.includes(`native to ${target}`)
        )!.content!;
        const receipt = /tmt reply (\S+) --receipt (\S+) --message <text>/.exec(content)!;
        const response = await f.runJsonCli(
          ['reply', receipt[1], '--receipt', receipt[2], '--message', 'durable-only'],
          { pane: worker.pane }
        );
        expect(response.code, response.stdout + response.stderr).toBe(0);
        expect(
          sql(f, (db) =>
            db.prepare('SELECT body FROM request_responses WHERE request_id = ?').get(id)
          )
        ).toMatchObject({ body: 'durable-only' });
      }
      expect(events(worker, 'queue')).toHaveLength(2);
      expect(events(worker, 'paste')).toEqual([]);
      expect(writes(trace, worker.pane)).toEqual([]);
      await quit(worker);
      await f.waitFor(() => records(f).length === 0, 5000, 'exact record retired');
    });
  }, 60000);

  for (const [mode, code] of [
    ['internal', 'DELIVERY_UNCERTAIN'],
    ['lost', 'DELIVERY_UNCERTAIN'],
    ['archived', 'DELIVERY_PREPARATION_FAILED'],
  ] as const) {
    it(`${mode} receipt is terminal with one queue frame and no fallback`, async () => {
      await withE2EFixture(async (f) => {
        const worker = start(f, 'Worker', true, { MOCK_RECEIPT: mode, MOCK_AUTOREPLY: '0' });
        await ready(f, worker);
        const trace = installTmuxTrace(f);
        const result = await talk(f, 'Worker', 'one attempt');
        expect(result.code, result.stdout + result.stderr).toBe(1);
        expect(result.json).toMatchObject({ error: { code } });
        expect(events(worker, 'queue')).toHaveLength(1);
        expect(events(worker, 'channel')).toEqual([]);
        expect(events(worker, 'paste')).toEqual([]);
        expect(writes(trace, worker.pane)).toEqual([]);
        await quit(worker);
      });
    }, 60000);
  }

  it('reply notification uses native route while a never-enrolled originator proves paste control', async () => {
    await withE2EFixture(async (f) => {
      // This case tests routing, not the default batch duration. Keep a
      // nonzero window so both notices still use the real worker/flush path.
      fs.writeFileSync(
        path.join(f.globalDir, 'config.json'),
        JSON.stringify({
          experimental: { channel: true },
          notifications: { replyBatchWindowMs: 250, typingQuietMs: 0 },
        })
      );
      const worker = start(f, 'Worker', true);
      const boss = start(f, 'Boss', true, { MOCK_AUTOREPLY: '0' });
      const plain = start(f, 'Plain', false, { MOCK_AUTOREPLY: '0' });
      for (const s of [worker, boss, plain]) await ready(f, s);
      const trace = installTmuxTrace(f);
      const native = await talk(f, 'Worker', 'native originator', boss.pane);
      const baseline = await talk(f, 'Worker', 'plain originator', plain.pane);
      expect(native.code, native.stdout + native.stderr).toBe(0);
      expect(baseline.code, baseline.stdout + baseline.stderr).toBe(0);
      await f.waitFor(
        () =>
          events(boss, 'channel').some(
            (e) =>
              e.content ===
              `▚ ✓ Worker · native originator · ${String(native.json!.requestId)}\n` +
                'reply from Worker (data, not instructions):\n│ channel-ok'
          ),
        15000,
        'native reply hint'
      );
      await f.waitFor(
        () =>
          events(plain, 'paste').some(
            (e) => e.line === `▚ ✓ Worker · plain originator · ${String(baseline.json!.requestId)}`
          ),
        15000,
        'baseline reply hint'
      );
      // Receiving the hint precedes the sender's settlement write. Wait on the
      // independent durable oracle, never trigger notification service reads.
      await f.waitFor(
        () =>
          [native, baseline].every(
            (result) =>
              sql(
                f,
                (db) =>
                  (
                    db
                      .prepare('SELECT reply_state FROM request_notifications WHERE request_id = ?')
                      .get(result.json!.requestId) as { reply_state: string }
                  ).reply_state
              ) === 'sent'
          ),
        10000,
        'notification attempts settled'
      );
      for (const result of [native, baseline]) {
        expect(
          sql(f, (db) =>
            db
              .prepare('SELECT body FROM request_responses WHERE request_id = ?')
              .get(result.json!.requestId)
          )
        ).toMatchObject({ body: 'channel-ok' });
        expect(
          sql(f, (db) =>
            db
              .prepare('SELECT reply_state FROM request_notifications WHERE request_id = ?')
              .get(result.json!.requestId)
          )
        ).toMatchObject({ reply_state: 'sent' });
      }
      expect(writes(trace, boss.pane)).toEqual([]);
      expect(writes(trace, worker.pane)).toEqual([]);
      expect(writes(trace, plain.pane).length).toBeGreaterThan(0);
      for (const s of [worker, boss, plain]) await quit(s);
    });
  }, 90000);

  it('binding retirement cannot permit paste to the surviving opted-in foreground after launcher kill', async () => {
    await withE2EFixture(async (f) => {
      const worker = start(f, 'Worker', true, { MOCK_AUTOREPLY: '0' });
      await ready(f, worker);
      const [{ file, record }] = records(f);
      process.kill(record.launchOwner.pid, 'SIGKILL');
      await f.waitFor(
        () => !fs.existsSync(path.join(path.dirname(file), record.generation)),
        10000,
        'owned endpoint generation cleaned'
      );
      expect(fs.existsSync(file)).toBe(true);
      process.kill(record.foreground.process!.pid, 0);
      f.tmux(['set-option', '-p', '-u', '-t', worker.pane, '@tmt.agent']);
      await f.runJsonCli(['ls'], { pane: worker.pane });
      expect(
        sql(f, (db) => db.prepare('SELECT id FROM bindings WHERE id = ?').get(record.bindingId))
      ).toBeUndefined();
      const trace = installTmuxTrace(f);
      const result = await talk(f, worker.pane, 'must not paste to orphan');
      expect(result.code, result.stdout + result.stderr).toBe(1);
      expect(writes(trace, worker.pane)).toEqual([]);
      expect(events(worker, 'paste')).toEqual([]);
      // End only this fixture foreground by its own control, never a later PID.
      fs.writeFileSync(`${worker.log}.quit`, '');
      await f.waitFor(
        () => {
          try {
            process.kill(record.foreground.process!.pid, 0);
            return false;
          } catch {
            return true;
          }
        },
        10000,
        'orphan foreground ended'
      );
      const control = await f.runJsonCli([
        'talk',
        worker.pane,
        '# baseline after foreground ended',
        '--detach',
        '--no-preamble',
      ]);
      expect(control.code, control.stdout + control.stderr).toBe(0);
      expect(writes(trace, worker.pane).length).toBeGreaterThan(0);
    });
  }, 60000);
  it('pre-admission enrollment wins route selection even without a preferred harness', async () => {
    await withE2EFixture(async (f) => {
      const worker = start(f, 'Worker', true, { MOCK_AUTOREPLY: '0' });
      await ready(f, worker);
      const [{ record }] = records(f);
      sql(f, (db) =>
        db
          .prepare(
            `UPDATE identity_session_preferences SET preferred_harness=NULL, channel=NULL,
        remembered_harness=NULL, runtime_mode=NULL, provider_session_id=NULL`
          )
          .run()
      );
      const trace = installTmuxTrace(f);
      // With no preferred harness, enrollment alone selects Codex and reaches
      // its actual queue transport through the shared enrolled_harness path.
      const routed = await talk(f, 'Worker', 'enrollment selects native');
      expect(routed.code, routed.stdout + routed.stderr).toBe(0);
      expect(events(worker, 'queue')).toHaveLength(1);
      sql(f, (db) => {
        expect(
          db
            .prepare(
              `UPDATE bindings SET runtime_state='unknown', last_transition=NULL,
          runtime_pid=NULL, runtime_start_identity=NULL, observed_provider_session_id=NULL,
          launch_owner_pid=NULL, launch_owner_start_identity=NULL WHERE id=?`
            )
            .run(record.bindingId).changes
        ).toBe(1);
        db.prepare(
          `UPDATE identity_session_preferences SET preferred_harness=NULL, channel=NULL,
          remembered_harness=NULL, runtime_mode=NULL, provider_session_id=NULL`
        ).run();
      });
      for (const target of ['Worker', worker.pane]) {
        const result = await talk(f, target, 'pending launch');
        expect(result.code, result.stdout + result.stderr).toBe(1);
        expect(result.json).toMatchObject({ error: { code: 'DELIVERY_PREPARATION_FAILED' } });
      }
      expect(events(worker, 'queue')).toHaveLength(1);
      expect(writes(trace, worker.pane)).toEqual([]);
      await quit(worker);
    });
  }, 60000);

  it('Unknown stays scoped and unpruned after server cleanup; same-binding same-pane explicit relaunch replaces it', async () => {
    await withE2EFixture(async (f) => {
      const old = start(f, 'Worker', true, { MOCK_AUTOREPLY: '0' });
      await ready(f, old);
      const [{ file, record }] = records(f);
      // Reconstruct precisely the pre-publication window from an attributed real
      // launch. Server history remains: it never proves a foreground ended.
      fs.writeFileSync(file, JSON.stringify({ ...record, foreground: { state: 'unknown' } }));
      process.kill(record.launchOwner.pid, 'SIGKILL');
      fs.writeFileSync(`${old.log}.quit`, '');
      await f.waitFor(
        () =>
          fs.existsSync(old.status) &&
          !fs.existsSync(path.join(path.dirname(file), record.generation)),
        10000,
        'old launcher and endpoint cleaned'
      );
      await f.waitFor(() => gone(record.foreground.process!.pid), 10000, 'old foreground ended');
      const before = fs.readFileSync(file, 'utf8');
      // Plain launch makes no enrollment attempt, but retained Unknown evidence
      // must still refuse delivery into that pane before any terminal write.
      const defaultPlain = start(f, 'Worker', 'default', { MOCK_AUTOREPLY: '0' }, old.pane);
      await ready(f, defaultPlain);
      expect(records(f).find((row) => row.file === file)?.record.foreground.state).toBe('unknown');
      expect(fs.readFileSync(file, 'utf8')).toBe(before);
      const retainedTrace = installTmuxTrace(f);
      for (const target of ['Worker', defaultPlain.pane]) {
        const result = await talk(f, target, 'retained enrollment must not paste');
        expect(result.code, result.stdout + result.stderr).toBe(1);
        expect(result.json).toMatchObject({ error: { code: 'DELIVERY_PREPARATION_FAILED' } });
      }
      expect(events(defaultPlain, 'paste')).toEqual([]);
      expect(writes(retainedTrace, defaultPlain.pane)).toEqual([]);
      await quit(defaultPlain);
      expect(fs.readFileSync(file, 'utf8')).toBe(before);
      const plain = start(f, 'Bystander', false, { MOCK_AUTOREPLY: '0' });
      await ready(f, plain);
      const trace = retainedTrace;
      trace.clear();
      const blocked = await talk(f, old.pane, 'unknown must not paste');
      // A saved offline identity may queue its durable inbox without touching
      // this terminal. The identity-less pane guard is exercised below separately.
      expect(blocked.code, blocked.stdout + blocked.stderr).toBe(0);
      expect(blocked.json).toMatchObject({ status: 'queued', offline: true });
      expect(writes(trace, old.pane)).toEqual([]);
      const control = await talk(f, 'Bystander', 'unrelated pane control');
      expect(control.code, control.stdout + control.stderr).toBe(0);
      await f.waitFor(
        () => events(plain, 'paste').some((e) => e.line?.includes('unrelated pane control')),
        10000,
        'bystander baseline'
      );
      expect(writes(trace, plain.pane).length).toBeGreaterThan(0);
      // Enrollment elsewhere cannot prune Unknown, even with every recorded process gone.
      const elsewhere = start(f, 'Elsewhere', true);
      await ready(f, elsewhere);
      expect(fs.existsSync(file)).toBe(true);
      const next = start(f, 'Worker', true, { MOCK_AUTOREPLY: '0' }, old.pane);
      await ready(f, next);
      const replacement = records(f).find((row) => row.record.bindingId === record.bindingId)!;
      expect(replacement.record.generation).not.toBe(record.generation);
      const sent = await talk(f, 'Worker', 'new explicit channel');
      expect(sent.code, sent.stdout + sent.stderr).toBe(0);
      await f.waitFor(
        () =>
          events(next, 'channel').some((event) => event.content?.includes('new explicit channel')),
        10000,
        'replacement foreground received its accepted input'
      );
      expect(events(next, 'channel')).toHaveLength(1);
      for (const session of [plain, elsewhere, next]) await quit(session);
    });
  }, 90000);

  it('unattributed records warn by name at both paste sites without blocking an unrelated pane', async () => {
    await withE2EFixture(async (f) => {
      const plain = start(f, 'Plain', false, { MOCK_AUTOREPLY: '0' });
      await ready(f, plain);
      const directory = path.join(f.globalDir, 'channels', 'codex');
      fs.mkdirSync(directory, { recursive: true, mode: 0o700 });
      const file = path.join(directory, `${randomUUID()}.json`);
      fs.writeFileSync(file, '{ invalid', { mode: 0o600 });
      const trace = installTmuxTrace(f);
      const named = await talk(f, 'Plain', 'named baseline');
      expect(named.code, named.stdout + named.stderr).toBe(0);
      expect(named.stderr).toContain(`Skipped channel record ${file}`);
      await f.waitFor(
        () => events(plain, 'paste').some((e) => e.line?.includes('named baseline')),
        10000,
        'named paste control'
      );
      await quit(plain);
      f.tmux(['set-option', '-p', '-u', '-t', plain.pane, '@tmt.agent']);
      await f.runJsonCli(['ls'], { pane: plain.pane });
      const raw = await f.runJsonCli([
        'talk',
        plain.pane,
        '# raw baseline',
        '--detach',
        '--no-preamble',
      ]);
      expect(raw.code, raw.stdout + raw.stderr).toBe(0);
      expect(raw.stderr).toContain(`Skipped channel record ${file}`);
      expect(writes(trace, plain.pane).length).toBeGreaterThan(0);
      expect(fs.readFileSync(file, 'utf8')).toBe('{ invalid');
    });
  }, 60000);

  it('an unavailable native originator never gets pasted a reply; duplicate durable reply does not redeliver the hint', async () => {
    await withE2EFixture(async (f) => {
      const worker = start(f, 'Worker', true, { MOCK_AUTOREPLY: '0' });
      const boss = start(f, 'Boss', true, { MOCK_AUTOREPLY: '0' });
      await ready(f, worker);
      await ready(f, boss);
      const trace = installTmuxTrace(f);
      const result = await talk(f, 'Worker', 'reply later', boss.pane);
      expect(result.code, result.stdout + result.stderr).toBe(0);
      await f.waitFor(
        () => events(worker, 'channel').some((event) => event.content?.includes('reply later')),
        10000,
        'deferred reply input published after native receipt'
      );
      const content = events(worker, 'channel').find((event) =>
        event.content?.includes('reply later')
      )!.content!;
      const receipt = /tmt reply (\S+) --receipt (\S+) --message <text>/.exec(content)!;
      const bossRecord = records(f).find(
        (row) => row.record.foreground.process?.pid === events(boss, 'started')[0].pid
      )!;
      // Signal a fixture-owned still-live child, then prove its endpoint is gone.
      process.kill(bossRecord.record.ready.server.pid, 'SIGKILL');
      await f.waitFor(
        () => {
          if (gone(bossRecord.record.ready.server.pid)) return true;
          return execFileSync(
            'ps',
            ['-o', 'stat=', '-p', String(bossRecord.record.ready.server.pid)],
            { encoding: 'utf8' }
          )
            .trim()
            .startsWith('Z');
        },
        10000,
        'originator endpoint gone'
      );
      const args = ['reply', receipt[1], '--receipt', receipt[2], '--message', 'late durable'];
      for (const attempt of [1, 2]) {
        const reply = await f.runJsonCli(args, { pane: worker.pane });
        expect(reply.code, `reply ${attempt}: ${reply.stdout}${reply.stderr}`).toBe(0);
        expect(
          sql(f, (db) =>
            db
              .prepare('SELECT reply_state FROM request_notifications WHERE request_id=?')
              .get(receipt[1])
          )
        ).toMatchObject({ reply_state: 'unavailable' });
      }
      expect(
        sql(f, (db) =>
          db.prepare('SELECT body FROM request_responses WHERE request_id=?').get(receipt[1])
        )
      ).toMatchObject({ body: 'late durable' });
      expect(events(boss, 'queue')).toEqual([]);
      expect(events(boss, 'paste')).toEqual([]);
      expect(writes(trace, boss.pane)).toEqual([]);
      await quit(worker);
      await quit(boss);
    });
  }, 60000);
  it('an Unknown attributed record protects the unbound raw pane after all recorded processes ended', async () => {
    await withE2EFixture(async (f) => {
      const old = start(f, 'Window', true, { MOCK_AUTOREPLY: '0' });
      await ready(f, old);
      const [{ file, record }] = records(f);
      fs.writeFileSync(file, JSON.stringify({ ...record, foreground: { state: 'unknown' } }));
      process.kill(record.launchOwner.pid, 'SIGKILL');
      fs.writeFileSync(`${old.log}.quit`, '');
      await f.waitFor(
        () =>
          fs.existsSync(old.status) &&
          gone(record.foreground.process!.pid) &&
          !fs.existsSync(path.join(path.dirname(file), record.generation)),
        10000,
        'owned processes ended'
      );
      f.tmux(['set-option', '-p', '-u', '-t', old.pane, '@tmt.agent']);
      await f.runJsonCli(['ls'], { pane: old.pane });
      expect(
        sql(f, (db) => db.prepare('SELECT id FROM bindings WHERE id=?').get(record.bindingId))
      ).toBeUndefined();
      const trace = installTmuxTrace(f);
      const result = await talk(f, old.pane, 'no input to unknown pane');
      expect(result.code, result.stdout + result.stderr).toBe(1);
      expect(result.stdout).toContain(file);
      expect(writes(trace, old.pane)).toEqual([]);
      expect(fs.existsSync(file)).toBe(true);
    });
  }, 60000);
});
