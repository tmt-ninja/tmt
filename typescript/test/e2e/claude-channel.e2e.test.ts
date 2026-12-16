import { writeExecutable } from '../support/executable-fixture.mjs';
import { seedCompletedOpsKeySetup } from '../support/ops-state.js';
import Database from 'better-sqlite3';
import { execFileSync } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it, vi } from 'vite-plus/test';
import { publishDigestStep } from './claude-digest-step.js';
import { sessionLearning } from './identity-state-oracle.js';
import {
  readCompleteJsonLines,
  withE2EFixture as withFixture,
  type E2EFixture,
} from './harness.js';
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

const mock = fileURLToPath(new URL('./mock-claude-channel.mjs', import.meta.url));

interface MockEvent {
  event: string;
  [key: string]: unknown;
}

interface Session {
  pane: string;
  log: string;
  status: string;
  channel: boolean;
}

function quote(value: string): string {
  return `'${value.replaceAll("'", "'\\''")}'`;
}

/** The mock `claude`, published once per fixture and never rewritten while sessions run it. */
function launcher(fixture: E2EFixture): string {
  const fake = path.join(fixture.wrapperDir, 'claude');
  if (!fs.existsSync(fake)) {
    writeExecutable(fake, `#!/bin/sh\nexec ${quote(process.execPath)} ${quote(mock)} "$@"\n`);
  }
  return fake;
}

/** Runs `tmt run [--channel] -s <name> <mock claude>` in its own shell pane. */
function start(
  fixture: E2EFixture,
  name: string,
  options: {
    channel: boolean;
    env?: Record<string, string>;
  }
): Session {
  const pane = fixture.createShellPane(`claude-${name}`).pane;
  const log = path.join(fixture.root, `${name}.log`);
  const status = path.join(fixture.root, `${name}.status`);
  const home = path.join(fixture.root, `home-${name}`);
  fs.mkdirSync(path.join(home, '.claude'), { recursive: true });
  const env = {
    HOME: home,
    MOCK_CHANNEL_LOG: log,
    MOCK_DB: path.join(fixture.globalDir, 'tmt.db'),
    MOCK_AUTOREPLY: '1',
    ...options.env,
  };
  const command = [
    'env',
    ...Object.entries(env).map(([key, value]) => `${key}=${value}`),
    fixture.executables.cli.executable,
    ...fixture.executables.cli.args,
    'run',
    ...(options.channel ? ['--channel'] : []),
    '-s',
    name,
    launcher(fixture),
  ]
    .map(quote)
    .join(' ');
  fixture.tmux(['send-keys', '-t', pane, '-l', `${command}; printf '%s' "$?" > ${quote(status)}`]);
  fixture.tmux(['send-keys', '-t', pane, 'Enter']);
  return { pane, log, status, channel: options.channel };
}

function events(session: Session): MockEvent[] {
  return readCompleteJsonLines<MockEvent>(session.log);
}

const named = (session: Session, event: string) =>
  events(session).filter((item) => item.event === event);

/**
 * Waits for a mock event. The mock logs `hook-error` when its lifecycle hook fails; that ends the
 * wait at once, and every failure carries the mock's events and the pane so a timeout names its cause.
 */
async function waitForEvent(
  fixture: E2EFixture,
  session: Session,
  event: string,
  /** Extra stored state a failure should show, such as a claim the hook never settled (#4871). */
  stored: () => unknown = () => undefined
): Promise<void> {
  const evidence = () =>
    `Mock events: ${JSON.stringify(events(session))}\nBindings: ${JSON.stringify(bindings(fixture))}\nStored: ${JSON.stringify(stored())}\n${fixture.capture(40, session.pane)}`;
  try {
    await fixture.waitFor(
      () => named(session, event).length > 0 || named(session, 'hook-error').length > 0,
      15_000,
      `mock event ${event}`
    );
  } catch (cause) {
    throw new Error(`${(cause as Error).message} ${evidence()}`, { cause });
  }
  if (named(session, event).length === 0) {
    throw new Error(`Mock reported a hook error before ${event}. ${evidence()}`);
  }
}

const channelDirectory = (fixture: E2EFixture) => path.join(fixture.globalDir, 'channels');

/** Enrollment records and sockets; the lock file is a permanent fixture of the directory. */
function channelFiles(fixture: E2EFixture): string[] {
  return fs.existsSync(channelDirectory(fixture))
    ? fs.readdirSync(channelDirectory(fixture)).filter((file) => file !== '.lock')
    : [];
}

interface Enrollment {
  bindingId: string;
  generation: string;
  launchOwner: { pid: number; start: string };
  pane?: { paneId: string; panePid: number };
  foreground?: { pid: number; start: string };
  claude: { pid: number; start: string } | null;
}

function enrollments(fixture: E2EFixture): Array<{ file: string; record: Enrollment }> {
  return channelFiles(fixture)
    .filter((file) => file.endsWith('.json'))
    .map((file) => {
      const full = path.join(channelDirectory(fixture), file);
      return { file: full, record: JSON.parse(fs.readFileSync(full, 'utf8')) as Enrollment };
    });
}

/** Every enrolled session has completed its handshake and published its Claude process. */
async function waitForReady(fixture: E2EFixture, count: number): Promise<void> {
  await fixture.waitFor(
    () => enrollments(fixture).filter(({ record }) => record.claude !== null).length >= count,
    15_000,
    `${count} ready enrollment(s)`
  );
}

/** The runtime is admitted (running) once `tmt run` recorded the child. */
async function waitForRunning(fixture: E2EFixture, session: Session, name: string): Promise<void> {
  const deadline = Date.now() + 15_000;
  for (;;) {
    const result = await fixture.runJsonCli<{ sessionState?: string }>(['whoami'], {
      pane: session.pane,
    });
    if (result.json?.sessionState === 'running') return;
    if (Date.now() >= deadline) {
      throw new Error(`Timed out waiting for ${name} running: ${result.stdout}${result.stderr}`);
    }
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
}

/** A launched, admitted session; an enrolled one also finished its handshake. */
async function ready(fixture: E2EFixture, session: Session, name: string): Promise<void> {
  try {
    await waitForEvent(fixture, session, session.channel ? 'initialized-sent' : 'started');
    await waitForRunning(fixture, session, name);
  } catch (cause) {
    throw new Error(
      `${name} did not become ready. Mock events: ${JSON.stringify(events(session))}\n${fixture.capture(40, session.pane)}`,
      { cause }
    );
  }
}

async function talk(fixture: E2EFixture, target: string, message: string, extra: string[] = []) {
  return fixture.runJsonCli<Record<string, unknown>>(['talk', target, message, ...extra]);
}

async function quit(session: Session): Promise<string> {
  fs.writeFileSync(`${session.log}.quit`, '');
  return waitForFileContent(session.status, { description: 'tmt run completed' });
}

/** Keep the pane-launched foreground owned until its final storage writes finish. */
async function withCompletedSession<T>(
  fixture: E2EFixture,
  session: Session,
  callback: (session: Session) => Promise<T>
): Promise<T> {
  let outcome: { value: T } | { error: unknown };
  try {
    outcome = { value: await callback(session) };
  } catch (error) {
    outcome = { error };
  }
  try {
    const status = await quit(session);
    await fixture.waitFor(
      () => channelFiles(fixture).length === 0 && leakedServers(fixture).length === 0,
      10_000,
      'foreground lease cleanup'
    );
    expect(
      status,
      `foreground exit before fixture deletion:\n${fixture.capture(40, session.pane)}`
    ).toBe('0');
  } catch (cleanupError) {
    if ('error' in outcome)
      throw new AggregateError(
        [outcome.error, cleanupError],
        'Scenario and foreground cleanup failed'
      );
    throw cleanupError;
  } finally {
    const warningCount = named(session, 'hook-diagnostic').length;
    if (warningCount > 0) console.info(`Claude lifecycle-context warnings: ${warningCount}`);
  }
  if ('error' in outcome) throw outcome.error;
  return outcome.value;
}

function leakedServers(fixture: E2EFixture): string[] {
  return execFileSync('ps', ['-axo', 'command='], { encoding: 'utf8' })
    .split('\n')
    .filter((line) => line.includes('__channel-server') && line.includes(fixture.root));
}

function bindings(fixture: E2EFixture): unknown[] {
  return sql(fixture, (db) =>
    db.prepare('SELECT pane_id, runtime_pid, runtime_state FROM bindings').all()
  );
}

function sql<T>(fixture: E2EFixture, run: (database: Database.Database) => T): T {
  const database = new Database(path.join(fixture.globalDir, 'tmt.db'));
  try {
    return run(database);
  } finally {
    database.close();
  }
}

function identityId(fixture: E2EFixture, name: string): string {
  return sql(
    fixture,
    (database) =>
      (database.prepare('SELECT id FROM identities WHERE name = ?').get(name) as { id: string }).id
  );
}

describe('Claude channel delivery', { concurrent: false }, () => {
  it.each([true, false])(
    'settles a channel=%s foreground before cleanup after a scenario failure',
    async (channel) => {
      let root = '';
      const failure = new Error('deliberate failure while the foreground is running');
      await expect(
        withE2EFixture(async (fixture) => {
          root = fixture.root;
          const worker = start(fixture, 'FailedScenario', { channel });
          await expect(
            withCompletedSession(fixture, worker, async () => {
              await ready(fixture, worker, 'FailedScenario');
              throw failure;
            })
          ).rejects.toBe(failure);
          expect(fs.readFileSync(worker.status, 'utf8')).toBe('0');
          expect(
            sql(fixture, (database) =>
              database
                .prepare('SELECT runtime_state FROM bindings WHERE identity_id = ?')
                .get(identityId(fixture, 'FailedScenario'))
            )
          ).toMatchObject({ runtime_state: 'ended' });
          throw failure;
        })
      ).rejects.toBe(failure);
      expect(fs.existsSync(root), 'fixture files removed after the foreground settled').toBe(false);
    },
    60_000
  );

  it('does not consume a partial Digest command and executes its atomic publication once', async () => {
    await withE2EFixture(async (fixture) => {
      const name = 'AtomicDigestClaude';
      writeExecutable(
        path.join(fixture.wrapperDir, 'claude'),
        fs.readFileSync('/opt/tmt-tests/claude'),
        0o755
      );
      const worker = start(fixture, name, {
        channel: true,
        env: {
          MOCK_SESSION_ID: randomUUID(),
          MOCK_LAUNCH_HOOKS: '1',
          MOCK_AUTOREPLY: '0',
          TMT_TEST_CLAUDE_MOCK: mock,
          TMT_TEST_CLAUDE_NODE: process.execPath,
          TMT_TEST_CLAUDE_NATIVE_CHANNEL: '1',
        },
      });
      await withCompletedSession(fixture, worker, async () => {
        await waitForEvent(fixture, worker, 'prompt-recorded');
        await waitForReady(fixture, 1);
        const write = fs.promises.writeFile.bind(fs.promises);
        let release!: () => void;
        const blocked = new Promise<void>((resolve) => {
          release = resolve;
        });
        let staged!: () => void;
        const partial = new Promise<void>((resolve) => {
          staged = resolve;
        });
        const spy = vi
          .spyOn(fs.promises, 'writeFile')
          .mockImplementationOnce(async (file, data, options) => {
            const bytes = String(data);
            await write(file, bytes.slice(0, 8), options);
            staged();
            await blocked;
            await fs.promises.appendFile(file, bytes.slice(8));
          });
        const publication = publishDigestStep(worker.log, { event: 'atomic-stop' });
        try {
          await partial;
          expect(fs.existsSync(`${worker.log}.digest-step`)).toBe(false);
          // The independent mock completes a control-loop Stop while staging is partial.
          fs.writeFileSync(`${worker.log}.stop-turn`, '');
          await waitForEvent(fixture, worker, 'turn-recorded');
          expect(named(worker, 'atomic-stop')).toEqual([]);
        } finally {
          release();
          try {
            await publication;
          } finally {
            spy.mockRestore();
          }
        }
        await waitForEvent(fixture, worker, 'atomic-stop');
        await publishDigestStep(worker.log, { event: 'following-stop' });
        await waitForEvent(fixture, worker, 'following-stop');
        expect(named(worker, 'atomic-stop')).toHaveLength(1);
        expect(named(worker, 'following-stop')).toHaveLength(1);
        expect(fs.existsSync(`${worker.log}.digest-step`)).toBe(false);
        expect(
          fs.readdirSync(fixture.root).filter((entry) => entry.includes('.digest-step'))
        ).toEqual([]);
      });
    });
  }, 60_000);

  it('keeps a real partial Stop handoff sealed and never replays it or absorbs later arrivals', async () => {
    await withE2EFixture(async (fixture) => {
      const name = 'PartialBoundaryClaude';
      const sessionId = randomUUID();
      writeExecutable(
        path.join(fixture.wrapperDir, 'claude'),
        fs.readFileSync('/opt/tmt-tests/claude'),
        0o755
      );
      const worker = start(fixture, name, {
        channel: true,
        env: {
          MOCK_SESSION_ID: sessionId,
          MOCK_LAUNCH_HOOKS: '1',
          MOCK_AUTOREPLY: '0',
          TMT_TEST_CLAUDE_MOCK: mock,
          TMT_TEST_CLAUDE_NODE: process.execPath,
          TMT_TEST_CLAUDE_NATIVE_CHANNEL: '1',
        },
      });
      const snapshot = () =>
        sql(fixture, (db) => ({
          batches: db.prepare('SELECT id,state FROM focus_checklists').all(),
          sealed: db
            .prepare('SELECT COUNT(*) AS count FROM focus_items WHERE checklist_id IS NOT NULL')
            .get(),
          pending: db
            .prepare('SELECT COUNT(*) AS count FROM focus_items WHERE checklist_id IS NULL')
            .get(),
        }));
      await withCompletedSession(fixture, worker, async () => {
        await waitForEvent(fixture, worker, 'prompt-recorded');
        await waitForReady(fixture, 1);
        const id = identityId(fixture, name);
        expect((await fixture.runJsonCli(['identity', 'create', 'PartialOwner'])).code).toBe(0);
        const owner = identityId(fixture, 'PartialOwner');
        const policy = JSON.parse(
          execFileSync(
            fixture.executables.cli.executable,
            [...fixture.executables.cli.args, 'api'],
            {
              input: JSON.stringify({
                version: 1,
                operation: 'digest.policy.set',
                input: {
                  identityId: id,
                  ownerIdentityId: owner,
                  setterIdentityId: owner,
                  expectedRevision: 0,
                  untilMs: Date.now() + 600_000,
                },
              }),
              encoding: 'utf8',
              timeout: 5000,
              env: {
                PATH: process.env.PATH,
                HOME: path.join(fixture.root, `home-${name}`),
                TMT_HOME: fixture.globalDir,
              },
            }
          )
        );
        expect(policy.active).toBe(true);
        // Escaped previews make the bounded reason's JSON exceed the pipe's
        // capacity. This is data, not a provider output or permission shortcut.
        for (let index = 0; index < 10; index++) {
          const held = await talk(fixture, name, `${index}: ${'"'.repeat(155)}`, [
            '--kind',
            'review',
          ]);
          expect(held.json).toMatchObject({ status: 'queued', digest: true });
        }
        await publishDigestStep(worker.log, { event: 'partial-stop', partialDigestOutput: true });
        await waitForEvent(fixture, worker, 'partial-stop', () => ({
          learning: sessionLearning(fixture),
        }));
        // A Digest Stop that refuses publishes nothing; its launch row names why (#5172).
        expect(
          named(worker, 'digest-partial-handoff'),
          `Session learning: ${JSON.stringify(sessionLearning(fixture))}`
        ).toMatchObject([{ partialBytes: 4096, complete: false, code: 0 }]);
        expect(named(worker, 'digest-continuation')).toEqual([]);
        const before = snapshot();
        expect(before).toMatchObject({
          batches: [{ state: 'claimed' }],
          sealed: { count: 10 },
          pending: { count: 0 },
        });
        expect((await talk(fixture, name, 'Later boundary work')).json).toMatchObject({
          digest: true,
        });
        await publishDigestStep(worker.log, { event: 'no-replay-stop' });
        await waitForEvent(fixture, worker, 'no-replay-stop');
        expect(snapshot()).toEqual({ ...before, pending: { count: 1 } });
        expect(named(worker, 'digest-continuation')).toEqual([]);
        expect(named(worker, 'channel')).toEqual([]);
        expect(named(worker, 'paste')).toEqual([]);
      });
    });
  }, 60_000);

  it('stores and shows the finals of a Digest-continued turn and of a turn that never replies', async () => {
    await withE2EFixture(async (fixture) => {
      const name = 'ChatClaude';
      const sessionId = randomUUID();
      const home = path.join(fixture.root, `home-${name}`);
      const tree = path.join(home, '.claude', 'projects', '-workspace');
      fs.mkdirSync(tree, { recursive: true });
      const transcript = path.join(tree, `${sessionId}.jsonl`);
      // Claude flushes a turn's last record after its Stop hooks run: at every Stop here the
      // transcript still ends with an older turn, so a read of it alone finds stale text.
      const flushed = JSON.parse(
        fs.readFileSync(
          path.resolve('../go/internal/cli/testdata/runtime/claude-assistant-usage.jsonl'),
          'utf8'
        )
      );
      flushed.sessionId = sessionId;
      flushed.message.content = [{ type: 'text', text: 'Stale text of an older turn' }];
      fs.writeFileSync(transcript, JSON.stringify(flushed) + '\n');
      const env = {
        PATH: `${path.dirname(fixture.executables.cli.executable)}:${process.env.PATH ?? ''}`,
        HOME: home,
        TMT_HOME: fixture.globalDir,
      };
      const cli = (args: string[], input?: string) =>
        execFileSync(
          fixture.executables.cli.executable,
          [...fixture.executables.cli.args, ...args],
          {
            input,
            encoding: 'utf8',
            timeout: 10_000,
            env,
          }
        );
      // The usage hook is what consents to keeping a turn's final text.
      cli(['setup', 'claude', '--usage', '--yes', '--json']);
      writeExecutable(
        path.join(fixture.wrapperDir, 'claude'),
        fs.readFileSync('/opt/tmt-tests/claude'),
        0o755
      );
      const worker = start(fixture, name, {
        channel: false,
        env: {
          MOCK_SESSION_ID: sessionId,
          MOCK_LAUNCH_HOOKS: '1',
          MOCK_AUTOREPLY: '0',
          MOCK_TURN_TRANSCRIPT: transcript,
          TMT_TEST_CLAUDE_MOCK: mock,
          TMT_TEST_CLAUDE_NODE: process.execPath,
          TMT_TEST_CLAUDE_NATIVE_CHANNEL: '1',
        },
      });
      const api = (operation: string, input: unknown) =>
        JSON.parse(cli(['api'], JSON.stringify({ version: 1, operation, input })));
      const step = async (event: string, extra: Record<string, unknown>) => {
        await publishDigestStep(worker.log, { event, transcript, ...extra });
        await waitForEvent(fixture, worker, event);
      };
      await withCompletedSession(fixture, worker, async () => {
        await waitForEvent(fixture, worker, 'prompt-recorded');
        const id = identityId(fixture, name);
        const owner = (
          await fixture.runJsonCli<{ identity: { id: string } }>([
            'identity',
            'create',
            'ChatOwner',
          ])
        ).json!.identity.id;
        expect(
          api('digest.policy.set', {
            identityId: id,
            ownerIdentityId: owner,
            setterIdentityId: owner,
            expectedRevision: 0,
            untilMs: Date.now() + 600_000,
          })
        ).toMatchObject({ active: true });
        const held = await talk(fixture, name, 'Held decision for the next boundary', [
          '--kind',
          'decision',
        ]);
        expect(held.json).toMatchObject({ status: 'queued', digest: true });

        // Turn 1: the Digest hook blocks the Stop with the checklist, and the provider
        // continues the same turn with no new prompt. Its last text arrives only in the
        // continuation Stop's payload.
        await step('draft-stop', {
          message: 'Draft before the checklist',
          continuationMessage: 'Final after the checklist',
        });
        await waitForEvent(fixture, worker, 'recursive-stop');
        expect(named(worker, 'digest-continuation')).toHaveLength(1);
        // Turn 2 never calls `tmt reply`: only the hook payload carries its answer.
        await step('prompt-2', { prompt: true });
        await step('plain-stop', { message: 'Plain answer with no tmt reply' });

        const recent = () =>
          (api('responses.recent', { identityId: id }) as { items: { text: string }[] }).items.map(
            (item) => item.text
          );
        let stored: string[] = [];
        await fixture
          .waitFor(() => (stored = recent()).length === 3, 10_000, 'three stored finals')
          .catch((error: Error) => {
            throw new Error(`${error.message} Stored: ${JSON.stringify(stored)}`, { cause: error });
          });
        expect(stored).toEqual([
          'Plain answer with no tmt reply',
          'Final after the checklist',
          'Draft before the checklist',
        ]);

        // The Ops chat for the agent shows those finals and an answered exchange.
        const cliDir = path.dirname(fixture.executables.cli.executable);
        fs.symlinkSync(path.join(cliDir, 'tmt-ops'), path.join(fixture.wrapperDir, 'tmt-ops'));
        fs.symlinkSync(fixture.executables.cli.executable, path.join(fixture.wrapperDir, 'tmt'));
        const uiHome = path.join(fixture.root, 'ops-ui-home');
        fs.mkdirSync(uiHome);
        fixture.tmux(['set-environment', '-g', 'HOME', uiHome]);
        fixture.tmux(['set-environment', '-g', 'XDG_CACHE_HOME', path.join(uiHome, 'cache')]);
        expect((await fixture.runJsonCli(['identity', 'create', 'Ben'])).code).toBe(0);
        expect(
          (await fixture.runCli(['ops', 'squad', 'init', 'product', '--me', 'Ben', '--json'])).code
        ).toBe(0);
        expect((await fixture.runCli(['ops', 'squad', 'add', name, '--json'])).code).toBe(0);
        seedCompletedOpsKeySetup(fixture.globalDir, 'tmux');
        fs.appendFileSync(path.join(fixture.globalDir, 'ops.toml'), '\n[board]\nrefresh = "off"\n');
        const question = await talk(fixture, name, 'Status of the build?', [
          '--identity',
          'Ben',
          '--detach',
        ]);
        expect(question.json).toMatchObject({ status: 'sent' });
        const requestId = String(question.json!.requestId);
        const shown = await fixture.runJsonCli<{ exchange: { reply: { receipt: string } } }>([
          'x',
          'show',
          requestId,
          '--incoming',
          '--identity',
          name,
        ]);
        expect(shown.code).toBe(0);
        expect(
          (
            await fixture.runJsonCli([
              'reply',
              requestId,
              '--receipt',
              shown.json!.exchange.reply.receipt,
              '--message',
              'Replied exchange body: the build is green',
            ])
          ).code
        ).toBe(0);
        const keyTrace = path.join(fixture.root, 'ops-key-trace.jsonl');
        fixture.tmux(['set-environment', '-g', 'TMT_OPS_TEST_KEY_TRACE', keyTrace]);
        const board = fixture.createShellPane('chat-board').pane;
        await fixture.attachSessionClient('e2e');
        fixture.tmux(['select-window', '-t', board]);
        fixture.tmux(['select-pane', '-t', board]);
        fixture.tmux(['set-option', '-w', '-t', board, 'window-size', 'manual']);
        fixture.tmux(['resize-window', '-t', board, '-x', '200', '-y', '50']);
        fixture.tmux([
          'send-keys',
          '-t',
          board,
          `tmt ops ui --squad product; printf '\\nBOARD_EXIT=%s\\n' "$?"`,
          'Enter',
        ]);
        try {
          // Startup already paints the title. Wait for the scoped board before sending keys.
          await fixture.waitForCapture(
            (screen) => screen.includes('OPS / UI') && screen.includes('Scope: product'),
            board
          );
          fixture.tmux(['send-keys', '-t', board, 'Home', 'Right']);
          fixture.tmux(['send-keys', '-t', board, '/', name, 'Enter']);
          await fixture.waitForCapture((screen) => /1 of 1/.test(screen), board);
          fixture.tmux(['send-keys', '-t', board, 'End']);
          await fixture.waitForCapture((screen) => screen.includes(`⏎ to message ${name}`), board);
          // The filter already selects the member and opens its chat, so the screen above can
          // be ready before the board handles End. Wait for the trace to record that key; a
          // line still being written is not an event yet.
          const readKeyEvents = (): unknown[] =>
            fs
              .readFileSync(keyTrace, 'utf8')
              .split('\n')
              .flatMap((line): unknown[] => {
                try {
                  return line.trim() ? [JSON.parse(line)] : [];
                } catch {
                  return [];
                }
              });
          const handledEnd = (event: unknown): boolean =>
            typeof event === 'object' &&
            event !== null &&
            (event as { event?: unknown }).event === 'key_after' &&
            (event as { key?: unknown }).key === 'End';
          await fixture.waitFor(
            () => readKeyEvents().some(handledEnd),
            5_000,
            'the board to finish handling End'
          );
          const keyEvents = readKeyEvents();
          expect(keyEvents).toContainEqual(
            expect.objectContaining({
              event: 'key_after',
              key: 'End',
              owner: 'List',
              selected: expect.objectContaining({ identityId: id }),
            })
          );
          // The chat history is read after the row opens; wait for it on a loaded runner.
          const wanted = [
            'Draft before the checklist',
            'Final after the checklist',
            'Plain answer with no tmt reply',
            'Replied exchange body: the build is green',
          ];
          let screen = '';
          await fixture
            .waitFor(
              () => {
                screen = fixture.capture(60, board);
                return wanted.every((text) => screen.includes(text));
              },
              20_000,
              'the finals and the answered exchange on the Ops board'
            )
            .catch((error: Error) => {
              throw new Error(`${error.message}\n${screen}`, { cause: error });
            });
          for (const text of wanted) expect(screen, text).toContain(text);
          expect(screen).not.toContain('Stale text of an older turn');
          fixture.tmux(['send-keys', '-t', board, 'q']);
          await fixture.waitForCapture((text) => /^BOARD_EXIT=0$/m.test(text), board);
        } catch (error) {
          let trace = 'unavailable';
          let screen = 'unavailable';
          try {
            trace = fs.readFileSync(keyTrace, 'utf8');
          } catch {
            /* Preserve the original failure. */
          }
          try {
            screen = fixture.capture(60, board);
          } catch {
            /* Preserve the original failure. */
          }
          const message = error instanceof Error ? error.message : String(error);
          throw new Error(`${message}\n${screen}\nBoard key trace:\n${trace}`, { cause: error });
        }
      });
    });
  }, 90_000);

  it('waits for a mock-owned lifecycle hook before the foreground returns', async () => {
    await withE2EFixture(async (fixture) => {
      const gate = path.join(fixture.root, 'hook-gate');
      fs.mkdirSync(gate);
      const peer = path.join(fixture.wrapperDir, 'gated-hook');
      writeExecutable(
        peer,
        `#!/bin/sh
set -eu
: > ${quote(path.join(gate, 'started'))}
while [ ! -f ${quote(path.join(gate, 'release'))} ]; do sleep 0.01; done
exec ${[fixture.executables.peer.executable, ...fixture.executables.peer.args].map(quote).join(' ')} "$@"
`
      );
      // A native runtime-shaped parent is required by the real hook admission.
      writeExecutable(
        path.join(fixture.wrapperDir, 'claude'),
        fs.readFileSync('/opt/tmt-tests/claude'),
        0o755
      );
      const worker = start(fixture, 'GatedHook', {
        channel: false,
        env: {
          MOCK_SESSION_ID: '66666666-6666-4666-8666-666666666666',
          TMT_TEST_CLAUDE_MOCK: mock,
          TMT_TEST_CLAUDE_NODE: process.execPath,
          TMT_TEST_PEER_CLI: JSON.stringify({ executable: peer, args: [] }),
        },
      });
      await withCompletedSession(fixture, worker, async () => {
        try {
          await ready(fixture, worker, 'GatedHook');
          await fixture.waitFor(
            () => fs.existsSync(path.join(gate, 'started')),
            10_000,
            'hook started'
          );
          fs.writeFileSync(`${worker.log}.quit`, '');
          await waitForEvent(fixture, worker, 'shutdown-start');
          expect(
            fs.existsSync(worker.status),
            'foreground cannot return while its hook is held'
          ).toBe(false);
        } finally {
          fs.writeFileSync(path.join(gate, 'release'), '');
        }
      });
      const recorded = events(worker);
      const hook = recorded.findIndex((event) => event.event === 'hook-recorded');
      const stopped = recorded.findIndex((event) => event.event === 'stopped');
      expect(hook, 'real hook completed').toBeGreaterThanOrEqual(0);
      expect(stopped, 'mock exited after its hook close').toBeGreaterThan(hook);
      expect(named(worker, 'hook-error')).toEqual([]);
    });
  }, 60_000);
});
