import fs from 'node:fs';
import { execFileSync } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { writeExecutable } from '../support/executable-fixture.mjs';
import { fileURLToPath } from 'node:url';
import path from 'node:path';
import Database from 'better-sqlite3';
import { describe, expect, it } from 'vite-plus/test';
import { expectJsonResult } from './cli-assertions.js';
import { durableIdentity } from './identity-state-oracle.js';
import { requestAttempts, requestResponses } from './request-state-oracle.js';
import { publishDigestStep } from './claude-digest-step.js';
import { readCompleteJsonLines } from './harness.js';
import { waitForFileContent } from './wait-for-file.js';
import { withE2EFixture, type E2EFixture } from './harness.js';
import {
  quote,
  installSquad,
  squadCli,
  initProduct,
  squadWithMember,
  searchMember,
} from './ops-world.js';

/** A real launch and installed Stop hook, shared by causal captured-answer scenarios. */
function capturedTurnWorker(fixture: E2EFixture, name: string) {
  const home = path.join(fixture.root, `${name}-home`);
  const sessionId = randomUUID();
  const tree = path.join(home, '.claude', 'projects', '-workspace');
  fs.mkdirSync(tree, { recursive: true });
  const transcript = path.join(tree, `${sessionId}.jsonl`);
  fs.writeFileSync(transcript, '');
  const cliEnv: NodeJS.ProcessEnv = {
    ...process.env,
    HOME: home,
    TMT_HOME: fixture.globalDir,
    PATH: `${fixture.wrapperDir}:${path.dirname(fixture.executables.cli.executable)}:${process.env.PATH ?? ''}`,
    XDG_CACHE_HOME: path.join(home, 'cache'),
    TMUX_TMPDIR: fixture.socketRoot,
  };
  delete cliEnv.TMUX;
  delete cliEnv.TMUX_PANE;
  const cli = (args: string[], input?: unknown) =>
    JSON.parse(
      execFileSync(fixture.executables.cli.executable, [...fixture.executables.cli.args, ...args], {
        env: cliEnv,
        input: input === undefined ? undefined : JSON.stringify(input),
        encoding: 'utf8',
        timeout: 10_000,
      })
    );
  const api = (operation: string, input: unknown, identity?: string) =>
    cli(['api'], { version: 1, operation, input, ...(identity ? { identity } : {}) });
  cli(['setup', 'claude', '--usage', '--yes', '--json']);
  fs.copyFileSync('/opt/tmt-tests/claude', path.join(fixture.wrapperDir, 'claude'));
  fs.chmodSync(path.join(fixture.wrapperDir, 'claude'), 0o755);
  const worker = fixture.createShellPane(`${name}-worker`);
  const log = path.join(fixture.root, `${name}-worker.log`);
  const status = path.join(fixture.root, `${name}-worker.status`);
  const mock = fileURLToPath(new URL('./mock-claude-channel.mjs', import.meta.url));
  const command = [
    'env',
    `HOME=${home}`,
    `MOCK_CHANNEL_LOG=${log}`,
    `MOCK_DB=${path.join(fixture.globalDir, 'tmt.db')}`,
    'MOCK_AUTOREPLY=0',
    `MOCK_SESSION_ID=${sessionId}`,
    'MOCK_LAUNCH_HOOKS=1',
    `MOCK_TURN_TRANSCRIPT=${transcript}`,
    `TMT_TEST_CLAUDE_MOCK=${mock}`,
    `TMT_TEST_CLAUDE_NODE=${process.execPath}`,
    'TMT_TEST_CLAUDE_NATIVE_CHANNEL=1',
    fixture.executables.cli.executable,
    ...fixture.executables.cli.args,
    'run',
    '-s',
    name,
    path.join(fixture.wrapperDir, 'claude'),
  ]
    .map(quote)
    .join(' ');
  fixture.tmux([
    'send-keys',
    '-t',
    worker.pane,
    '-l',
    `${command}; printf '%s' "$?" > ${quote(status)}`,
  ]);
  fixture.tmux(['send-keys', '-t', worker.pane, 'Enter']);
  const events = () => readCompleteJsonLines<{ event: string; line?: string }>(log);
  const event = async (name: string) => {
    await fixture.waitFor(
      () => events().some((item) => item.event === name || item.event === 'hook-error'),
      15_000,
      name
    );
    expect(events().filter((item) => item.event === 'hook-error')).toEqual([]);
    expect(events().some((item) => item.event === name)).toBe(true);
  };
  const step = async (name: string, fields: Record<string, unknown>) => {
    await publishDigestStep(log, { event: name, transcript, ...fields });
    await event(name);
  };
  return {
    cli,
    api,
    event,
    step,
    events,
    async finish() {
      fs.writeFileSync(`${log}.quit`, '');
      expect(
        await waitForFileContent(status, { description: 'captured mock foreground exited' })
      ).toBe('0');
    },
  };
}

/** Bulk/growth fixture only; causal cases use capturedTurnWorker and the installed hook. */
function retainedFinalWriter(store: Database.Database) {
  const response = store.prepare(
    "INSERT INTO recent_responses (identity_id, text, ended_ms, provider, truncated, session_id, expires_ms, original_bytes) VALUES (?, ?, ?, 'claude', ?, ?, ?, ?)"
  );
  const final = store.prepare(
    "INSERT INTO capture_entries (identity_id, batch_id, kind, response_sequence, created_ms) VALUES (?, NULL, 'final', ?, ?)"
  );
  // Source: capture_batches.rs::final_entry. The canonical body and its committed
  // final reference are published in one transaction, as the real Stop capture does.
  return store.transaction(
    (
      identity: string,
      text: string,
      ended: number,
      expires: number,
      options: { truncated?: boolean; session?: string; originalBytes?: number } = {}
    ) => {
      const inserted = response.run(
        identity,
        text,
        ended,
        Number(options.truncated ?? false),
        options.session ?? null,
        expires,
        options.originalBytes ?? Buffer.byteLength(text)
      );
      return {
        response: inserted.lastInsertRowid,
        entry: final.run(identity, inserted.lastInsertRowid, ended).lastInsertRowid,
      };
    }
  );
}

describe('squad on a private tmux server', { concurrent: false }, () => {
  it('pairs a raw Ops chat with its captured turn and settles only the oldest question', async () => {
    await withE2EFixture(async (fixture) => {
      installSquad(fixture);
      const { api, event, step, events, finish } = capturedTurnWorker(fixture, 'chat-worker');
      try {
        await event('prompt-recorded');
        await step('initial-stop', { message: 'An earlier unrelated turn' });
        await initProduct(fixture);
        const user = api('user.identity', {}).identityId as string;
        expectJsonResult(await squadCli(fixture, ['add', 'chat-worker']));
        const member = durableIdentity(fixture, 'chat-worker')!;
        const recipient = member.id;
        expect(
          api('identities.status', { identityIds: [recipient] }).identities[0].canPassthrough
        ).toEqual({ available: true });
        const questions = ['First question?', 'Second question?'].map(
          (message) =>
            api(
              'dispatch.create',
              {
                operationId: randomUUID(),
                recipientIds: [user],
                kind: 'request',
                message,
              },
              recipient
            ).items[0].requestId as string
        );
        await fixture.attachSessionClient('e2e');
        const board = fixture.createShellPane('passthrough-board');
        fixture.tmux(['select-window', '-t', board.pane]);
        fixture.tmux([
          'send-keys',
          '-t',
          board.pane,
          'tmt ops ui --squad product; echo PASSTHROUGH_BOARD_EXIT=$?',
          'Enter',
        ]);
        await fixture.waitForCapture(
          (screen) => screen.includes('OPS / UI') && screen.includes('Scope: product'),
          board.pane
        );
        fixture.tmux(['send-keys', '-t', board.pane, '1']);
        await searchMember(fixture, board.pane, 'chat-worker');
        await fixture.waitForCapture(
          (screen) => screen.includes('⏎ to message chat-worker'),
          board.pane
        );
        fixture.tmux(['send-keys', '-t', board.pane, 'Enter']);
        fixture.tmux(['send-keys', '-t', board.pane, '-l', '/yes!']);
        fixture.tmux(['send-keys', '-t', board.pane, 'Enter']);
        await fixture.waitFor(
          () => events().some((item) => item.event === 'paste' && item.line === '/yes！'),
          15_000,
          'raw chat reached the mock'
        );
        const sends = () =>
          requestAttempts(fixture).filter(
            (row) => row.originator_identity_id === user && row.recipient_identity_id === recipient
          );
        await fixture.waitFor(
          () =>
            sends().length === 1 &&
            requestResponses(fixture).some((row) => row.request_id === questions[0]),
          10_000,
          'one send and oldest settlement'
        );
        expect(sends()[0]!.message_text).toBe('/yes!');
        expect(
          requestResponses(fixture).filter((row) => questions.includes(row.request_id))
        ).toEqual([expect.objectContaining({ request_id: questions[0], body: '/yes!' })]);
        const request = sends()[0]!.request_id;
        await step('chat-prompt', { prompt: true, promptText: '/yes！' });
        await fixture.waitFor(
          () => api('requests.show', { requestId: request }).messageState?.state === 'working',
          5_000,
          'Core observes the bound turn working'
        );
        const workingText = api('requests.show', { requestId: request }).messageState.reason.text;
        await fixture.waitForCapture((screen) => screen.includes(workingText), board.pane);
        await step('chat-stop', { message: 'Captured answer from this turn' });
        await fixture.waitFor(
          () => api('requests.show', { requestId: request }).passthrough?.state === 'answered',
          10_000,
          'captured request answer'
        );
        expect(api('requests.show', { requestId: request }).passthrough.answer.text).toBe(
          'Captured answer from this turn'
        );
        await fixture.waitForCapture(
          (screen) =>
            screen.includes('in turn') && screen.includes('Captured answer from this turn'),
          board.pane
        );
        expect(sends()).toHaveLength(1);
        fixture.tmux(['send-keys', '-t', board.pane, 'C-l']);
        await fixture.waitForCapture(
          (screen) =>
            screen.includes('┌ Checklist · chat-worker ') &&
            screen.includes('Todo · 0') &&
            /\bU[ \t]+Ask for update\b/.test(screen),
          board.pane
        );
        fixture.tmux(['send-keys', '-t', board.pane, 'U']);
        const ask =
          'Please review and update your checklist. You may complete any item, including those added by others, and add new items. In your reply, list what you changed.';
        await fixture.waitFor(
          () => sends().length === 2 && sends()[1]!.message_text === ask,
          10_000,
          'Checklist request reaches the same member as Talk'
        );
        await fixture.waitFor(
          () => events().some((item) => item.event === 'paste' && item.line === ask),
          10_000,
          'Checklist request reaches the mock agent'
        );
        await fixture.waitForCapture((screen) => screen.includes('asked · waiting'), board.pane);
        fixture.tmux(['send-keys', '-t', board.pane, 'Escape']);
        await fixture.waitForCapture(
          (screen) => screen.includes('@ mention') && screen.includes('^L checklist'),
          board.pane
        );
        fixture.tmux(['send-keys', '-t', board.pane, 'Escape', 'Escape', 'q']);
        await fixture.waitForCapture(
          (screen) => screen.includes('PASSTHROUGH_BOARD_EXIT=0'),
          board.pane
        );
      } finally {
        await finish();
      }
    });
  }, 60_000);

  it('keeps a dragged chat selection and its Quote button while the sent line ticks', async () => {
    await withE2EFixture(async (fixture) => {
      await squadWithMember(fixture);
      await fixture.attachSessionClient('e2e');
      const shell = fixture.createShellPane('quote-board');
      fixture.tmux(['select-window', '-t', shell.pane]);
      fixture.tmux([
        'send-keys',
        '-t',
        shell.pane,
        'tmt ops ui --squad product; echo QUOTE_BOARD_EXIT=$?',
        'Enter',
      ]);
      await fixture.waitForCapture(
        (screen) => screen.includes('OPS / UI') && screen.includes('Scope: product'),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, '1']);
      await searchMember(fixture, shell.pane, 'auth-fix');
      await fixture.waitForCapture(
        (screen) => screen.includes('⏎ to message auth-fix'),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
      fixture.tmux(['send-keys', '-t', shell.pane, '-l', 'hello there']);
      fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
      await fixture.waitForCapture((screen) => screen.includes('auth-fix: '), shell.pane);
      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);

      const screen = () => fixture.tmux(['capture-pane', '-p', '-t', shell.pane]);
      const where = (needle: string) => {
        const rows = screen().split('\n');
        const y = rows.findIndex((row) => row.includes(needle));
        let evidence = '';
        if (y < 0) {
          const attempts = requestAttempts(fixture);
          evidence = `\nStored attempts: ${JSON.stringify(attempts)}\nAfter store read:\n${screen()}`;
        }
        expect(y, `${needle} on screen:\n${rows.join('\n')}${evidence}`).toBeGreaterThanOrEqual(0);
        return { x: [...rows[y]!.slice(0, rows[y]!.indexOf(needle))].length, y };
      };
      // Pointer reports as the terminal sends them: press, motion with the button held, release.
      const pointer = (code: number, final: 'M' | 'm', x: number, y: number) =>
        fixture.tmux([
          'send-keys',
          '-t',
          shell.pane,
          '-l',
          `\u001b[<${code};${x + 1};${y + 1}${final}`,
        ]);
      const age = () => /Ben → auth-fix\s+(\d+)s ago/.exec(screen())?.[1];

      const text = where('hello there');
      pointer(0, 'M', text.x, text.y);
      pointer(32, 'M', text.x + 'hello there'.length, text.y);
      pointer(0, 'm', text.x + 'hello there'.length, text.y);
      await fixture.waitForCapture((current) => current.includes('q› Quote'), shell.pane);

      // The exchange stamp repaints the pane while the selection stands.
      const seen = age();
      expect(seen, 'the sent exchange shows its age').toBeDefined();
      await fixture.waitFor(() => age() !== seen, 15_000, 'the age line ticked');
      expect(screen(), 'the menu survived the repaint').toContain('q› Quote');

      const button = where('q› Quote');
      pointer(0, 'M', button.x + 1, button.y);
      pointer(0, 'm', button.x + 1, button.y);
      await fixture.waitForCapture((current) => /hello there\s+×/.test(current), shell.pane);

      // Leave the draft, then the search filter, before quitting.
      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
      await fixture.waitForCapture(
        (current) => current.includes('Esc clear filter') && /hello there\s+×/.test(current),
        shell.pane
      );
      expect(screen(), 'closing a draft must not deny the existing send').not.toContain(
        'Nothing sent.'
      );
      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
      await fixture.waitForCapture((current) => !current.includes('Esc clear filter'), shell.pane);
      fixture.tmux(['send-keys', '-t', shell.pane, 'q']);
      await fixture.waitForCapture((current) => current.includes('QUOTE_BOARD_EXIT=0'), shell.pane);
    });
  });

  it('keeps a chat selection, its Copy and its Quote while the agent is busy (#4344)', async () => {
    await withE2EFixture(async (fixture) => {
      await squadWithMember(fixture);
      await fixture.attachSessionClient('e2e');
      const shell = fixture.createShellPane('busy-board');
      fixture.tmux(['select-window', '-t', shell.pane]);
      fixture.tmux([
        'send-keys',
        '-t',
        shell.pane,
        'tmt ops ui --squad product; echo BUSY_BOARD_EXIT=$?',
        'Enter',
      ]);
      await fixture.waitForCapture(
        (screen) => screen.includes('OPS / UI') && screen.includes('Scope: product'),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, '1']);
      await searchMember(fixture, shell.pane, 'auth-fix');
      await fixture.waitForCapture(
        (screen) => screen.includes('⏎ to message auth-fix'),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
      fixture.tmux(['send-keys', '-t', shell.pane, '-l', 'first question']);
      fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
      await fixture.waitForCapture((screen) => screen.includes('auth-fix: '), shell.pane);
      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);

      const screen = () => fixture.tmux(['capture-pane', '-p', '-t', shell.pane]);
      const where = (needle: string) => {
        const rows = screen().split('\n');
        const y = rows.findIndex((row) => row.includes(needle));
        let evidence = '';
        if (y < 0) {
          const attempts = requestAttempts(fixture);
          evidence = `\nStored attempts: ${JSON.stringify(attempts)}\nAfter store read:\n${screen()}`;
        }
        expect(y, `${needle} on screen:\n${rows.join('\n')}${evidence}`).toBeGreaterThanOrEqual(0);
        return { x: [...rows[y]!.slice(0, rows[y]!.indexOf(needle))].length, y };
      };
      const pointer = (code: number, final: 'M' | 'm', x: number, y: number) =>
        fixture.tmux([
          'send-keys',
          '-t',
          shell.pane,
          '-l',
          `\u001b[<${code};${x + 1};${y + 1}${final}`,
        ]);
      const buffer = () => {
        try {
          return fixture.tmux(['show-buffer']).trim();
        } catch {
          return '';
        }
      };
      // Select the sent question, as the user does, then let the agent work around it.
      const text = where('first question');
      pointer(0, 'M', text.x, text.y);
      pointer(32, 'M', text.x + 'first question'.length, text.y);
      pointer(0, 'm', text.x + 'first question'.length, text.y);
      await fixture.waitForCapture((current) => current.includes('q› Quote'), shell.pane);
      await fixture.waitFor(
        () => buffer() === 'first question',
        5_000,
        'the release copied the selection'
      );

      // A busy turn lands a new final, then grows it in place between pointer events.
      const store = new Database(path.join(fixture.globalDir, 'tmt.db'));
      try {
        const agent = store.prepare('SELECT id FROM identities WHERE name = ?').get('auth-fix') as {
          id: string;
        };
        const land = retainedFinalWriter(store);
        const grow = store.prepare(
          'UPDATE recent_responses SET text = ?, original_bytes = ? WHERE sequence = (SELECT max(sequence) FROM recent_responses WHERE identity_id = ?)'
        );
        const now = Date.now();
        const landed = 'step 1 is done';
        land(agent.id, landed, now + 1, now + 3_600_000);
        await fixture.waitForCapture((current) => current.includes(landed), shell.pane);
        const grown = 'step 1 is done and the agent keeps writing · growth 1';
        grow.run(grown, Buffer.byteLength(grown), agent.id);
        // The selection box covers the middle; the suffix remains visible beyond it.
        await fixture.waitForCapture(
          (current) =>
            current.split('\n').some((row) => row.includes(landed) && row.includes('growth 1')),
          shell.pane
        );
        expect(screen(), `Quote stays after growth:\n${screen()}`).toContain('q› Quote');
      } finally {
        store.close();
      }
      expect(screen(), 'the selection is still on its text').toContain('first question');

      // Copy again through the reader's key, then Quote: both work mid-turn.
      fixture.tmux(['set-buffer', 'stale']);
      fixture.tmux(['send-keys', '-t', shell.pane, '-l', 'y']);
      await fixture.waitFor(
        () => buffer() === 'first question',
        5_000,
        `y copied during the busy turn:\n${screen()}`
      );
      const button = where('q› Quote');
      pointer(0, 'M', button.x + 1, button.y);
      pointer(0, 'm', button.x + 1, button.y);
      await fixture.waitForCapture((current) => /first question\s+×/.test(current), shell.pane);

      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
      await fixture.waitForCapture(
        (current) => current.includes('Esc clear filter') && /first question\s+×/.test(current),
        shell.pane
      );
      expect(screen(), 'closing a draft must not deny the existing send').not.toContain(
        'Nothing sent.'
      );
      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
      await fixture.waitForCapture((current) => !current.includes('Esc clear filter'), shell.pane);
      fixture.tmux(['send-keys', '-t', shell.pane, 'q']);
      await fixture.waitForCapture((current) => current.includes('BUSY_BOARD_EXIT=0'), shell.pane);
    });
  }, 60_000);

  it('pages retained pane answers and names truncation, loss and disabled capture (#4938)', async () => {
    await withE2EFixture(async (fixture) => {
      await squadWithMember(fixture);
      const store = new Database(path.join(fixture.globalDir, 'tmt.db'));
      const now = Date.now();
      let identityId: string;
      const texts = Array.from({ length: 121 }, (_, index) =>
        index === 120
          ? 'x'.repeat(9000) + '\nTRUNCATED_ANSWER_END_120'
          : `Retained answer ${String(index).padStart(3, '0')}`
      );
      try {
        identityId = (
          store.prepare('SELECT id FROM identities WHERE name = ?').get('auth-fix') as {
            id: string;
          }
        ).id;
        const insert = retainedFinalWriter(store);
        store.transaction(() => {
          // Mirror a removed ordered final as well as the existing recent-response floor.
          const dropped = insert(identityId, 'Removed older answer', now - 130 * 60_000, now - 1);
          store.prepare('DELETE FROM capture_entries WHERE sequence = ?').run(dropped.entry);
          store.prepare('DELETE FROM recent_responses WHERE sequence = ?').run(dropped.response);
          store
            .prepare('INSERT INTO capture_floor (identity_id, through_sequence) VALUES (?, ?)')
            .run(identityId, dropped.entry);
          for (const [index, text] of texts.entries())
            insert(identityId, text, now - (121 - index) * 60_000, now + 3_600_000, {
              truncated: index === 120,
              session: 'fixture-session',
              originalBytes: index === 120 ? 20_000 : Buffer.byteLength(text),
            });
          store
            .prepare(
              'INSERT INTO recent_response_floor (identity_id, dropped_through_ms) VALUES (?, ?)'
            )
            .run(identityId, now - 130 * 60_000);
          // The public capture flag derives from a remembered hooked driver with
          // no Stop entry in this fixture's private HOME. No setup is performed.
          store
            .prepare(
              "INSERT INTO identity_session_preferences (identity_id, remembered_harness, runtime_mode, provider_session_id) VALUES (?, 'claude', 'direct', 'fixture-session') ON CONFLICT(identity_id) DO UPDATE SET remembered_harness=excluded.remembered_harness, runtime_mode=excluded.runtime_mode, provider_session_id=excluded.provider_session_id"
            )
            .run(identityId);
        })();
      } finally {
        store.close();
      }
      const calls = path.join(fixture.root, 'answer-page-calls');
      fs.mkdirSync(calls);
      const recorded = <T>(suffix: string): T[] =>
        fs
          .readdirSync(calls)
          .filter((name) => name.endsWith(suffix))
          .sort((a, b) => a.localeCompare(b, 'en', { numeric: true }))
          .map((name) => JSON.parse(fs.readFileSync(path.join(calls, name), 'utf8')) as T);
      const observer = path.join(fixture.root, 'observe-core');
      const core = [fixture.executables.cli.executable, ...fixture.executables.cli.args]
        .map(quote)
        .join(' ');
      // Observe real public reads and forward every byte, including a session
      // whose stdin stays open across requests. Publish only complete frames.
      const observerScript = path.join(fixture.root, 'observe-core.cjs');
      fs.writeFileSync(
        observerScript,
        `const { spawn } = require('node:child_process');
const { writeFileSync, renameSync } = require('node:fs');
const path = require('node:path');
const args = process.argv.slice(2);
const session = args[1] === '--session';
const child = spawn(${JSON.stringify(fixture.executables.cli.executable)}, ${JSON.stringify(fixture.executables.cli.args)}.concat(args), { stdio: ['pipe', 'pipe', 'inherit'] });
let request = Buffer.alloc(0), response = Buffer.alloc(0), requests = 0, responses = 0;
function save(kind, number, bytes) {
  const base = path.join(${JSON.stringify(calls)}, 'call.' + process.pid + '.' + number + '.' + kind);
  writeFileSync(base + '.stage', bytes);
  renameSync(base + '.stage', base + '.json');
}
function frames(bytes, kind) {
  let pending = kind === 'request' ? request : response;
  pending = Buffer.concat([pending, bytes]);
  if (session) {
    let end;
    while ((end = pending.indexOf(10)) !== -1) {
      save(kind, kind === 'request' ? requests++ : responses++, pending.subarray(0, end));
      pending = pending.subarray(end + 1);
    }
  }
  if (kind === 'request') request = pending; else response = pending;
}
process.stdin.on('data', bytes => frames(bytes, 'request'));
process.stdin.on('end', () => { if (request.length) save('request', requests++, request); });
child.stdout.on('data', bytes => frames(bytes, 'response'));
child.stdout.on('end', () => { if (response.length) save('response', responses++, response); });
child.stdin.on('error', () => process.stdin.destroy());
child.on('error', error => { console.error(error); process.exitCode = 1; });
child.on('close', code => { process.stdin.destroy(); process.exitCode = code ?? 1; });
process.stdin.pipe(child.stdin);
child.stdout.pipe(process.stdout);
`
      );
      writeExecutable(
        observer,
        `#!/bin/sh\nif [ "$1" = api ]; then exec ${quote(process.execPath)} ${quote(observerScript)} "$@"; fi\nexec ${core} "$@"\n`
      );
      const pageInputs = () =>
        recorded<{ operation: string; input: { before?: string } }>('.request.json').filter(
          (value) => value.operation === 'responses.timeline'
        );
      const pages = () =>
        recorded<{
          identityId: string;
          entries: unknown[];
          responses: unknown[];
          nextBefore?: string;
          coverage: { olderDropped: boolean };
          capture?: { enabled: boolean };
        }>('.response.json').filter(
          (value) =>
            value.identityId === identityId &&
            Array.isArray(value.entries) &&
            Array.isArray(value.responses)
        );
      await fixture.attachSessionClient('e2e');
      const shell = fixture.createShellPane('answer-pages-board');
      fixture.tmux(['select-window', '-t', shell.pane]);
      fixture.tmux([
        'send-keys',
        '-t',
        shell.pane,
        `TMT_EXECUTABLE=${quote(observer)} tmt-ops ui --squad product; echo ANSWER_BOARD_EXIT=$?`,
        'Enter',
      ]);
      await fixture.waitForCapture(
        (screen) => screen.includes('OPS / UI') && screen.includes('Scope: product'),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, '1']);
      await searchMember(fixture, shell.pane, 'auth-fix');
      await fixture.waitForCapture(
        (screen) => screen.includes('TRUNCATED_ANSWER_END_120'),
        shell.pane
      );
      await fixture.waitForCapture(
        (screen) => screen.includes("answer truncated · full text in the agent's pane"),
        shell.pane
      );
      expect(pageInputs().length).toBeGreaterThan(0);
      expect(pageInputs().every((value) => value.input.before === undefined)).toBe(true);
      const first = pages()[0]!;
      expect(first.entries).toHaveLength(50);
      expect(first.responses).toHaveLength(50);
      expect(first.nextBefore).toEqual(expect.any(String));
      expect(first.capture).toEqual({ enabled: false });
      expect(first.coverage.olderDropped).toBe(true);
      fixture.tmux(['send-keys', '-t', shell.pane, 'Tab', 'Home']);
      await fixture.waitForCapture((screen) => screen.includes('Retained answer 021'), shell.pane);
      expect(pageInputs().some((value) => value.input.before === first.nextBefore)).toBe(true);
      fixture.tmux(['send-keys', '-t', shell.pane, 'Home']);
      await fixture.waitForCapture((screen) => screen.includes('Retained answer 000'), shell.pane);
      fixture.tmux(['send-keys', '-t', shell.pane, 'Home']);
      const top = await fixture.waitForCapture(
        (screen) => screen.includes('older answers not kept'),
        shell.pane
      );
      expect(top).toContain('○ older answers not kept');
      expect(top).not.toContain('at or before');
      expect(top).toContain('answers are not captured for this agent: run tmt setup');
      expect(top).toContain('Retained answer 000');
      expect(
        pages().some(
          (page) =>
            page.nextBefore === undefined &&
            page.entries.length === 21 &&
            page.responses.length === 21
        )
      ).toBe(true);
      const after = new Database(path.join(fixture.globalDir, 'tmt.db'), { readonly: true });
      try {
        const rows = after
          .prepare('SELECT text FROM recent_responses WHERE identity_id = ? ORDER BY sequence')
          .all(identityId) as { text: string }[];
        expect(rows.map((row) => row.text)).toEqual(texts);
      } finally {
        after.close();
      }
      fixture.tmux(['send-keys', '-t', shell.pane, 'q']);
      await fixture.waitForCapture((screen) => screen.includes('ANSWER_BOARD_EXIT=0'), shell.pane);
    });
  }, 60_000);

  it('shows the full chat link and copies it from the same popover (#4377)', async () => {
    await withE2EFixture(async (fixture) => {
      installSquad(fixture);
      const capture = capturedTurnWorker(fixture, 'auth-fix');
      const keyTrace = path.join(fixture.root, 'transcript-link-navigation.jsonl');
      const paints: string[] = [];
      const started = performance.now();
      const note = (message: string) => {
        paints.push(`${Math.round(performance.now() - started)} ms ${message}`);
      };
      try {
        await capture.event('prompt-recorded');
        expectJsonResult(await fixture.runJsonCli(['identity', 'create', 'Ben']));
        expectJsonResult(await squadCli(fixture, ['init', 'product', '--me', 'Ben']));
        expectJsonResult(await squadCli(fixture, ['add', 'auth-fix']));
        const link = "https://example.com/a%20b;c?x='1'&y=2#frag";
        const text = `Read [the docs](${link}) first.`;
        await capture.step('link-stop', { message: text });
        const member = durableIdentity(fixture, 'auth-fix')!;
        await fixture.waitFor(
          () =>
            capture
              .api('responses.recent', { identityId: member.id })
              .items.some((item: { text: string }) => item.text === text),
          10_000,
          'installed Stop hook captured the link answer'
        );
        await fixture.attachSessionClient('e2e');
        const shell = fixture.createShellPane('link-board');
        fixture.tmux(['select-window', '-t', shell.pane]);
        fixture.tmux([
          'send-keys',
          '-t',
          shell.pane,
          `NO_COLOR=1 TMT_OPS_TEST_KEY_TRACE=${quote(keyTrace)} tmt ops ui --squad product; echo LINK_BOARD_EXIT=$?`,
          'Enter',
        ]);
        await fixture.waitForCapture(
          (screen) => screen.includes('OPS / UI') && screen.includes('Scope: product'),
          shell.pane
        );
        fixture.tmux(['send-keys', '-t', shell.pane, '1']);
        await searchMember(fixture, shell.pane, 'auth-fix');
        await fixture.waitForCapture(
          (screen) => screen.includes('⏎ to message auth-fix'),
          shell.pane
        );
        await fixture.waitForCapture(
          (screen) => screen.includes('Read the docs first.'),
          shell.pane
        );

        const screen = () => fixture.tmux(['capture-pane', '-p', '-t', shell.pane]);
        const buffer = () => {
          try {
            return fixture.tmux(['show-buffer']).trim();
          } catch {
            return '';
          }
        };
        // The board regression a_transcript_url_opens_after_recompose_only_if_the_pressed_hit_survives
        // owns the mouse gesture. Here the reader's keyboard selection opens the popover.
        let selectedCapture = '';
        let lastStyle = '';
        const readLinkStyle = () => {
          selectedCapture = fixture.tmux(['capture-pane', '-p', '-e', '-t', shell.pane]);
          const sgr = /\u001b\[([\d;]*)m/g;
          const response = selectedCapture
            .split('\n')
            .find((row) => row.replace(sgr, '').includes('Read the docs first.'));
          const label = response?.indexOf('the docs') ?? -1;
          let underlined = false;
          let reversed = false;
          if (response && label >= 0) {
            for (const controls of response.slice(0, label).matchAll(sgr)) {
              for (const code of controls[1]!.split(';')) {
                if (code === '' || code === '0' || code === '24') underlined = false;
                if (code === '' || code === '0' || code === '27') reversed = false;
                if (code === '4') underlined = true;
                if (code === '7') reversed = true;
              }
            }
          }
          const plainCapture = selectedCapture.replace(sgr, '');
          const readerReady = plainCapture.includes('←→ mentions · Enter actions');
          const style = JSON.stringify({
            labelPresent: label >= 0,
            underlined,
            reversed,
            readerReady,
          });
          if (style !== lastStyle) {
            note(`paint ${style}`);
            lastStyle = style;
          }
          return { underlined, reversed, readerReady };
        };
        fixture.tmux(['send-keys', '-t', shell.pane, 'Tab']);
        await fixture
          .waitFor(
            () => {
              const { underlined, readerReady } = readLinkStyle();
              return underlined && readerReady;
            },
            10_000,
            'the reader paints the transcript URL as actionable'
          )
          .catch((cause: unknown) => {
            throw new Error(`Link not ready. Last styled pane capture:\n${selectedCapture}`, {
              cause,
            });
          });
        note('reader readiness capture passed');
        fixture.tmux(['send-keys', '-t', shell.pane, 'Right']);
        note('tmux returned from the single Right');
        lastStyle = ''; // Record the first post-Right observation even if the ink did not change.
        await fixture
          .waitFor(
            () => {
              // In NO_COLOR the focused link gets reverse video. A plain link is only underlined.
              const { underlined, reversed } = readLinkStyle();
              return underlined && reversed;
            },
            5_000,
            'the transcript URL receives keyboard focus'
          )
          .catch((cause: unknown) => {
            throw new Error(`Link focus failed. Last styled pane capture:\n${selectedCapture}`, {
              cause,
            });
          });
        fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
        const popover = await fixture
          .waitForCapture((current) => current.includes('┌ Link'), shell.pane)
          .catch((cause: unknown) => {
            throw new Error(`Enter did not open the focused Link popover.\n${screen()}`, { cause });
          });
        expect(popover).toContain('https://example.com');
        for (const action of ['Copy', 'Show full']) expect(popover, popover).toContain(action);

        // Show full lists every character of the address.
        fixture.tmux(['send-keys', '-t', shell.pane, '-l', 'f']);
        await fixture.waitForCapture((current) => current.includes('Full link'), shell.pane);
        const full = screen();
        const lines = full
          .split('\n')
          .map((row) => /│ [› ]\s?(\S.*?)\s*│\s*$/.exec(row)?.[1])
          .filter((row): row is string => Boolean(row));
        expect(lines.join('').replace(/\s/g, ''), full).toContain(link);
        expect(full).toContain('Enter copies · Esc back');
        // Return to the same popover before choosing Copy.
        fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
        const restored = await fixture.waitForCapture(
          (current) => current.includes('┌ Link') && !current.includes('Full link'),
          shell.pane
        );
        // Copy publishes the address before the close repaint. Wait for both.
        let lastBuffer = '';
        let lastCapture = restored;
        fixture.tmux(['send-keys', '-t', shell.pane, '-l', 'y']);
        await fixture
          .waitFor(
            () => {
              lastBuffer = buffer();
              lastCapture = screen();
              return lastBuffer === link && !lastCapture.includes('┌ Link');
            },
            5_000,
            'the link in the clipboard and the popover closed'
          )
          .catch((cause: unknown) => {
            throw new Error(
              `Copy completion failed. Last tmux buffer: ${JSON.stringify(lastBuffer)}\nLast pane capture:\n${lastCapture}`,
              { cause }
            );
          });

        fixture.tmux(['send-keys', '-t', shell.pane, 'q']);
        await fixture.waitForCapture(
          (current) => current.includes('LINK_BOARD_EXIT=0'),
          shell.pane
        );
      } catch (cause) {
        const navigation = fs.existsSync(keyTrace)
          ? fs.readFileSync(keyTrace, 'utf8').trim().split('\n').slice(-48).join('\n')
          : '<no board key trace>';
        throw new Error(
          `${String(cause)}\nTranscript link paint trace:\n${paints.slice(-24).join('\n')}\nBoard key and paint trace:\n${navigation}`,
          { cause }
        );
      } finally {
        await capture.finish();
      }
    });
  }, 90_000);
});
