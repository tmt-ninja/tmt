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
interface Session {
  pane: string;
  log: string;
  status: string;
  channel: boolean;
}
interface Event {
  event: string;
  content?: string;
  pid?: number;
  [key: string]: unknown;
}
interface RecordFile {
  bindingId: string;
  launchOwner: { pid: number; start: string };
  foreground: { state: string; process?: { pid: number; start: string } };
  ready: { server: { pid: number; start: string }; port: number; thread: string };
}
function start(
  f: E2EFixture,
  name: string,
  channel: boolean,
  extra: Record<string, string> = {},
  existingPane?: string,
  resume = false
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
    channel ? '--channel' : '--no-channel',
    ...(resume ? [name] : ['-s', name, executable]),
  ]
    .map(quote)
    .join(' ');
  f.tmux(['send-keys', '-t', pane, '-l', `${command}; printf '%s' "$?" > ${quote(status)}`]);
  f.tmux(['send-keys', '-t', pane, 'Enter']);
  return { pane, log, status, channel };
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
const talk = (f: E2EFixture, target: string, message: string) =>
  f.runJsonCli<Record<string, unknown>>(['talk', target, message, '--detach']);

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
  // The disabled-channels resume case moved to Go: TestCodexChannelProcess (#7706, rule 3).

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

  // The first-hook model and three permission cases moved to Go: TestCodexChannelProcess (#7706, rule 3).

  // The Default plain, opt-in Ctrl-C and three fallback launch cases moved to Go:
  // TestCodexChannelProcess in go/internal/cli (#7706, rule 3: the Go codex-channel-fixture).

  // The seven exact-resume and two flagless-resume cases moved to Go: TestCodexChannelProcess (#7706, rule 3).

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
});
