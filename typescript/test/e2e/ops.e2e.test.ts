import fs from 'node:fs';
import { execFileSync, spawnSync } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { writeExecutable } from '../support/executable-fixture.mjs';
import { assertPrivateSocket } from '../support/private-tmux.js';
import { fileURLToPath } from 'node:url';
import path from 'node:path';
import Database from 'better-sqlite3';
import { spawnRealTmuxCli, releaseRealTmuxCli, readRealTmuxCli } from './real-tmux-caller.js';
import { describe, expect, it } from 'vite-plus/test';
import { resolveCliExecutables } from '../support/cli-executable.mjs';
import { expectJsonResult } from './cli-assertions.js';
import { durableIdentity, durableState } from './identity-state-oracle.js';
import { requestAttempts, requestResponses } from './request-state-oracle.js';
import { publishDigestStep } from './claude-digest-step.js';
import { readCompleteJsonLines } from './harness.js';
import { waitForFileContent } from './wait-for-file.js';
import { seedCompletedOpsKeySetup, storedDocument } from '../support/ops-state.js';
import { withE2EFixture, processState, type E2EFixture, type MockEvent } from './harness.js';
import { savedMemberExited, savedMemberLifetime } from './ops-saved-member-lifetime.js';

/** One shell word, single-quoted, for commands typed into a private-world pane. */
const quote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;

/** Puts the built squad extension and a `tmt` launcher on the fixture PATH. */
function installSquad(fixture: E2EFixture): void {
  const cli = resolveCliExecutables().cli.executable;
  const squad = path.join(path.dirname(cli), 'tmt-ops');
  if (!fs.existsSync(squad)) throw new Error(`Build tmt-ops first: ${squad}`);
  fs.symlinkSync(squad, path.join(fixture.wrapperDir, 'tmt-ops'));
  fs.symlinkSync(cli, path.join(fixture.wrapperDir, 'tmt'));
  // Board view hints are cached by HOME/XDG roots, independently of TMT_HOME.
  const home = path.join(fixture.root, 'ops-ui-home');
  fs.mkdirSync(home);
  fixture.tmux(['set-environment', '-g', 'HOME', home]);
  fixture.tmux(['set-environment', '-g', 'XDG_CACHE_HOME', path.join(home, 'cache')]);
  seedCompletedOpsKeySetup(fixture.globalDir, 'tmux');
}

/** Walk a rendered list one row at a time; never send a burst past the target. */
async function selectRow(
  fixture: E2EFixture,
  pane: string,
  label: string,
  selected: (screen: string) => string | undefined
): Promise<void> {
  const failure = () =>
    new Error(
      `Could not select ${label} within 60 steps or selection stopped.\n${fixture.capture(100, pane)}`
    );
  let screen = await fixture.waitForCapture((output) => selected(output) !== undefined, pane);
  for (let step = 0; step < 60; step++) {
    const current = selected(screen);
    if (current === label || current?.startsWith(`${label} `)) return;
    fixture.tmux(['send-keys', '-t', pane, 'Down']);
    try {
      screen = await fixture.waitForCapture(
        (output) => selected(output) !== undefined && selected(output) !== current,
        pane
      );
    } catch (error) {
      throw new Error(failure().message, { cause: error });
    }
  }
  throw failure();
}

/** The action menu overlays the settings list; each retains its own marker. */
function menuSelection(side: 'left' | 'right'): (screen: string) => string | undefined {
  return (screen) => {
    const rows = screen.split('\n').flatMap((line) =>
      [...line.matchAll(/›([^│]*)/g)].map((match) => ({
        index: match.index ?? 0,
        text: match[1].trim(),
      }))
    );
    rows.sort((a, b) => (side === 'left' ? a.index - b.index : b.index - a.index));
    return rows[0]?.text;
  };
}

/** Extension options follow the extension name, so `--json` goes last. */
function squadCli<T = Record<string, unknown>>(fixture: E2EFixture, args: string[]) {
  return fixture.runCli<T>(['ops', 'squad', ...args, '--json']);
}

function opsCli<T = Record<string, unknown>>(fixture: E2EFixture, args: string[]) {
  return fixture.runCli<T>(['ops', ...args, '--json']);
}

function errorCode(result: { json?: unknown }): string | undefined {
  return (result.json as { error?: { code?: string } } | undefined)?.error?.code;
}

type StoredChecklist = {
  inventoryRevision: number;
  items: {
    id: string;
    title: string;
    completion: string;
    archived: boolean;
    assignee: unknown;
    revision: number;
  }[];
};

/** Unavailable reads retry; malformed JSON and real SQL errors still fail. */
function storedChecklist(database: string, key: string): StoredChecklist | undefined {
  const bytes = storedDocument(database, 'checklist', key);
  return bytes === undefined ? undefined : JSON.parse(bytes.toString('utf8'));
}

/** Noted prefix bindings as `key|note` (tmux 3.3 has no `list-keys -F`). */
function notedKeys(fixture: E2EFixture): string[] {
  return fixture
    .tmux(['list-keys', '-N', '-P', '', '-T', 'prefix'])
    .split('\n')
    .map((line) => line.trim().replace(/\s+/, '|'))
    .filter(Boolean);
}

/** The command bound to a prefix key, if any. */
function boundCommand(fixture: E2EFixture, key: string): string | undefined {
  return fixture
    .tmux(['list-keys', '-T', 'prefix'])
    .split('\n')
    .map((line) =>
      line
        .split('-T prefix')[1]
        ?.trim()
        .split(/\s+(.*)/)
    )
    .find((parts) => parts?.[0] === key)?.[1];
}

function clientPlace(fixture: E2EFixture): string {
  return fixture.tmux(['list-clients', '-F', '#{session_name}/#{pane_id}']).trim();
}

async function initProduct(fixture: E2EFixture): Promise<string> {
  const init = expectJsonResult(
    await squadCli<{ squad: { roomId: string }; me: string }>(fixture, [
      'init',
      'product',
      '--me',
      'Ben',
    ])
  );
  expect(init.me).toBe('Ben');
  return init.squad.roomId;
}

async function squadWithRoster(fixture: E2EFixture, command = 'cat', extraMembers: string[] = []) {
  installSquad(fixture);
  const member = fixture
    .tmux(['new-session', '-d', '-s', 'crew', '-P', '-F', '#{pane_id}', command])
    .trim();
  expectJsonResult(await fixture.runJsonCli(['add', member, 'auth-fix']));
  for (const name of extraMembers) {
    const pane = fixture
      .tmux(['new-window', '-d', '-t', 'crew', '-P', '-F', '#{pane_id}', 'cat'])
      .trim();
    expectJsonResult(await fixture.runJsonCli(['add', pane, name]));
  }
  const roomId = await initProduct(fixture);
  expectJsonResult(await squadCli(fixture, ['add', 'auth-fix', ...extraMembers]));
  return { member, roomId };
}

async function squadWithMember(fixture: E2EFixture, command = 'cat'): Promise<string> {
  return (await squadWithRoster(fixture, command)).member;
}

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

/** Actual pane slots, independent of the board's selected-row/model state. */
function hostPaneSlots(fixture: E2EFixture): Record<string, string> {
  return Object.fromEntries(
    fixture
      .tmux([
        'list-panes',
        '-a',
        '-F',
        '#{pane_id}|#{window_id}|#{pane_left}|#{pane_top}|#{pane_width}|#{pane_height}',
      ])
      .trim()
      .split('\n')
      .map((line) => {
        const [pane, ...slot] = line.split('|');
        return [pane!, slot.join('|')];
      })
  );
}

/**
 * Search the roster for one member, then move to its row. The Search chrome draws before the
 * board's first live view, so End waits for the committed filter's count: it selects a match and
 * carries no `~`, which the board shows while its roster observation is still partial. `count` is a
 * regex source for the committed count; a caller that knows the exact count passes it.
 */
async function searchMember(
  fixture: E2EFixture,
  board: string,
  name: string,
  count = '[1-9]\\d* of \\d+'
) {
  await fixture.waitForCapture((screen) => /\/[ \t]+Search/.test(screen), board);
  fixture.tmux(['send-keys', '-t', board, '/']);
  fixture.tmux(['send-keys', '-t', board, '-l', name]);
  const query = name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  // Wait for the editor to own the complete query before committing it.
  // Both paints share the original committed-filter deadline.
  const deadline = Date.now() + 10_000;
  const editing = new RegExp(`/[ \t]+${query}▏`);
  await fixture.waitForCapture(
    (screen) => editing.test(screen) && screen.includes('⏎ done · Esc clear'),
    board,
    deadline - Date.now()
  );
  fixture.tmux(['send-keys', '-t', board, 'Enter']);
  const committed = new RegExp(`\\/[ \\t]+${query}[ \\t]+${count}[ \\t]+×`);
  await fixture.waitForCapture((screen) => committed.test(screen), board, deadline - Date.now());
  fixture.tmux(['send-keys', '-t', board, 'End']);
}

/** Select only after the committed filter has produced its current row geometry. */
async function selectHostWorker(fixture: E2EFixture, board: string) {
  // Exactly one roster row matches `worker`.
  await searchMember(fixture, board, 'worker', '1 of 1');
  await fixture.waitForCapture((screen) => screen.includes('⏎ to message worker'), board);
}

/** Two consumers share the same real board/caller/lead/member setup. */
/** Proves an authored binding loaded: pages `?` until its own help line shows, then closes it. */
async function expectHelpLine(fixture: E2EFixture, board: string, text: string) {
  // The help caption reads `1–27 of 117 · 90 more ↓`.
  const range = (screen: string) => /(\d+)–(\d+) of (\d+)/.exec(screen);
  fixture.tmux(['send-keys', '-t', board, '?']);
  let shown = await fixture.waitForCapture((screen) => range(screen) !== null, board);
  while (!shown.includes(text)) {
    const before = range(shown);
    if (!before || before[2] === before[3]) throw new Error(`? never listed ${text}\n${shown}`);
    fixture.tmux(['send-keys', '-t', board, 'PageDown']);
    shown = await fixture.waitForCapture(
      (screen) => screen.includes(text) || range(screen)?.[0] !== before[0],
      board
    );
  }
  fixture.tmux(['send-keys', '-t', board, 'Escape']);
  await fixture.waitForCapture((screen) => screen.includes('m move'), board);
}

async function hostActionBoard(fixture: E2EFixture, action: string, task: string) {
  installSquad(fixture);
  const left = fixture.createShellPane('host-left');
  const worker = fixture.createShellPane('host-worker');
  const board = fixture.createShellPane('host-board');
  expectJsonResult(await fixture.runJsonCli(['identity', 'create', 'Ben']));
  // Leadership deliberately uses a saved identity; the worker stays temporary for pane-gone coverage.
  expectJsonResult(await fixture.runJsonCli(['add', '--save', left.pane, 'left-agent']));
  expectJsonResult(await fixture.runJsonCli(['add', worker.pane, 'worker']));
  expectJsonResult(await squadCli(fixture, ['init', 'product', '--me', 'Ben']));
  expectJsonResult(await squadCli(fixture, ['lead', 'left-agent']));
  expectJsonResult(await squadCli(fixture, ['add', 'worker']));
  expectJsonResult(await squadCli(fixture, ['set', 'worker', `task=${task}`]));
  fs.appendFileSync(
    path.join(fixture.globalDir, 'ops.toml'),
    `\n[board]\nrefresh = "off"\n[bind]\nj = ${JSON.stringify(action)}\n`
  );
  await fixture.attachSessionClient('e2e');
  // Both pane processes are tracked by the fixture; joining avoids an unowned child.
  fixture.tmux(['join-pane', '-d', '-h', '-b', '-s', left.pane, '-t', board.pane]);
  fixture.tmux(['select-window', '-t', board.pane]);
  fixture.tmux(['select-pane', '-t', board.pane]);
  // Keep a 160-column board beside the working pane; notices must fit whole.
  fixture.tmux(['set-option', '-w', '-t', board.pane, 'window-size', 'manual']);
  fixture.tmux(['resize-window', '-t', board.pane, '-x', '321', '-y', '51']);
  fixture.tmux([
    'send-keys',
    '-t',
    board.pane,
    `tmt ops ui --squad product; printf '\\nHOST_BOARD_EXIT=%s\\n' "$?"`,
    'Enter',
  ]);
  await fixture.waitForCapture(
    (screen) => screen.includes('OPS / UI') && /1\s+Agents/.test(screen),
    board.pane
  );
  await fixture.waitForCapture(
    (screen) => screen.includes('lead left-agent') && screen.includes('2 members'),
    board.pane
  );
  fixture.tmux(['send-keys', '-t', board.pane, 'Home', 'Right']);
  await selectHostWorker(fixture, board.pane);
  return { board: board.pane, left: left.pane, worker: worker.pane };
}

async function closeHostActionBoard(fixture: E2EFixture, board: string) {
  fixture.tmux(['send-keys', '-t', board, 'q']);
  await fixture.waitForCapture((screen) => /^HOST_BOARD_EXIT=0$/m.test(screen), board);
}

describe('squad on a private tmux server', { concurrent: false }, () => {
  it('dispatches authored j through real Core swaps and keeps the board focused on success and refusal', async () => {
    await withE2EFixture(async (fixture) => {
      const panes = await hostActionBoard(fixture, 'swap left', 'host action integration');
      const initial = hostPaneSlots(fixture);
      const caller = clientPlace(fixture);
      await fixture.waitForCapture((screen) => screen.includes('m move'), panes.board);
      await expectHelpLine(fixture, panes.board, 'swap the member into the');
      const ids = Object.keys(initial).sort();
      fixture.tmux(['send-keys', '-t', panes.board, 'j']);
      await fixture.waitFor(
        () => hostPaneSlots(fixture)[panes.worker] === initial[panes.left],
        2_000,
        'worker exchanged into the left slot'
      );
      expect(hostPaneSlots(fixture)[panes.left]).toBe(initial[panes.worker]);
      expect(Object.keys(hostPaneSlots(fixture)).sort()).toEqual(ids);
      expect(hostPaneSlots(fixture)[panes.board]).toBe(initial[panes.board]);
      expect(clientPlace(fixture)).toBe(caller);
      await fixture.waitForCapture(
        (screen) => screen.includes('Swapped worker into the left pane beside the board.'),
        panes.board
      );
      // The same authored key still wins while the member conversation owns focus.
      fixture.tmux(['send-keys', '-t', panes.board, 'Tab']);
      await fixture.waitForCapture((screen) => screen.includes('Esc back'), panes.board);
      fixture.tmux(['send-keys', '-t', panes.board, 'j']);
      await fixture.waitForCapture(
        (screen) => screen.includes('worker is already beside the board.'),
        panes.board
      );
      expect(clientPlace(fixture)).toBe(caller);
      // Selecting the squad targets its lead and reverses the exact exchange.
      fixture.tmux(['send-keys', '-t', panes.board, 'Tab']);
      await fixture.waitForCapture((screen) => screen.includes('↑↓←→ move'), panes.board);
      fixture.tmux(['send-keys', '-t', panes.board, 'Escape']);
      await fixture.waitForCapture((screen) => /\/[ \t]+Search/.test(screen), panes.board);
      fixture.tmux(['send-keys', '-t', panes.board, 'Home']);
      await fixture.waitForCapture(
        (screen) => screen.includes('── product') && screen.includes('2 members'),
        panes.board
      );
      fixture.tmux(['send-keys', '-t', panes.board, 'j']);
      await fixture.waitFor(
        () => hostPaneSlots(fixture)[panes.left] === initial[panes.left],
        2_000,
        'lead exchanged back into the original left slot'
      );
      expect(hostPaneSlots(fixture)).toEqual(initial);
      expect(clientPlace(fixture)).toBe(caller);
      await fixture.waitForCapture(
        (screen) => screen.includes('Swapped left-agent into the left pane beside the board.'),
        panes.board
      );
      fixture.tmux(['send-keys', '-t', panes.board, 'j']);
      await fixture.waitForCapture(
        (screen) => screen.includes('left-agent is already beside the board.'),
        panes.board
      );
      expect(hostPaneSlots(fixture)).toEqual(initial);
      await selectHostWorker(fixture, panes.board);
      fixture.tmux(['kill-pane', '-t', panes.left]);
      const noNeighbour = hostPaneSlots(fixture);
      fixture.tmux(['send-keys', '-t', panes.board, 'j']);
      await fixture.waitForCapture(
        (screen) =>
          screen.includes('No visible neighbouring pane in that direction; nothing changed.'),
        panes.board
      );
      expect(hostPaneSlots(fixture)).toEqual(noNeighbour);
      expect(clientPlace(fixture)).toBe(caller);
      const replacement = fixture.createShellPane('host-replacement-left');
      fixture.tmux(['join-pane', '-d', '-h', '-b', '-s', replacement.pane, '-t', panes.board]);
      const workerId = String(durableIdentity(fixture, 'worker').id);
      fixture.tmux(['kill-pane', '-t', panes.worker]);
      const missingAgent = hostPaneSlots(fixture);
      fixture.tmux(['send-keys', '-t', panes.board, 'j']);
      // App names the frozen UUID in Core's refusal through its held roster.
      await fixture.waitForCapture(
        (screen) => screen.includes("Identity 'worker' was not found."),
        panes.board
      );
      expect(durableState(fixture).identities.find((row) => row.id === workerId)).toMatchObject({
        id: workerId,
        lifetime: 'temporary',
        retired_at_ms: expect.any(Number),
      });
      expect(hostPaneSlots(fixture)).toEqual(missingAgent);
      expect(clientPlace(fixture)).toBe(caller);
      await closeHostActionBoard(fixture, panes.board);
    });
  });

  it('dispatches a custom j command with verified board and member panes as single literal argv', async () => {
    await withE2EFixture(async (fixture) => {
      const script = path.join(fixture.workspace, 'host argument probe.mjs');
      const output = path.join(fixture.workspace, 'host argv.json');
      const forbidden = path.join(fixture.workspace, 'unexpected-shell-effect');
      fs.writeFileSync(
        script,
        `import {writeFileSync,renameSync} from 'node:fs';
const [output,...args]=process.argv.slice(2);
writeFileSync(output+'.tmp',JSON.stringify({pid:process.pid,args}));
renameSync(output+'.tmp',output);
`
      );
      const task = `one argument ; $(touch ${forbidden})`;
      // JSON quoting is for the Action/TOML grammars; no shell consumes this line.
      const command = `run ${[process.execPath, script, output].map((arg) => JSON.stringify(arg)).join(' ')} {board_pane} {pane} {task} {{left-of}}`;
      const panes = await hostActionBoard(fixture, command, task);
      const before = hostPaneSlots(fixture);
      const caller = clientPlace(fixture);
      expect(fs.existsSync(output)).toBe(false);
      await fixture.waitForCapture((screen) => screen.includes('m move'), panes.board);
      await expectHelpLine(fixture, panes.board, 'for this member');
      fixture.tmux(['send-keys', '-t', panes.board, 'j']);
      try {
        await fixture.waitFor(
          () => fs.existsSync(output),
          2_000,
          'custom command argv publication'
        );
      } catch (error) {
        throw new Error(`${String(error)}\n${fixture.capture(100, panes.board)}`, { cause: error });
      }
      const observed = JSON.parse(fs.readFileSync(output, 'utf8')) as {
        pid: number;
        args: string[];
      };
      expect(observed.args).toEqual([panes.board, panes.worker, task, '{left-of}']);
      expect(Number.isInteger(observed.pid) && observed.pid > 0).toBe(true);
      await fixture.waitFor(
        () => !fixture.mockProcessIsRunning(observed.pid),
        2_000,
        'custom command completion'
      );
      expect(fs.existsSync(forbidden)).toBe(false);
      expect(hostPaneSlots(fixture)).toEqual(before);
      expect(clientPlace(fixture)).toBe(caller);
      await closeHostActionBoard(fixture, panes.board);
    });
  });

  it('creates one saved member through the public host template and joins the frozen squad', async () => {
    const owned: number[] = [];
    let root = '';
    await withE2EFixture(async (fixture) => {
      root = fixture.root;
      installSquad(fixture);
      expectJsonResult(await fixture.runJsonCli(['identity', 'create', 'Ben']));
      expectJsonResult(await squadCli(fixture, ['init', 'product', '--me', 'Ben']));
      const before = durableState(fixture);
      const socket = assertPrivateSocket(fixture.socketPath, fixture.socketRoot);
      const shellWord = (word: string) => `'${word.replaceAll("'", "'\\''")}'`;
      // The published script invokes tmux by name. Only this board inherits
      // the scenario shim; every invocation is pinned to its asserted -S.
      const shim = path.join(fixture.root, 'launch-bin');
      fs.mkdirSync(shim);
      writeExecutable(
        path.join(shim, 'tmux'),
        `#!/bin/sh\nunset TMUX TMUX_PANE\nexec ${shellWord(fixture.tmuxPath)} -S ${shellWord(socket)} "$@"\n`
      );
      const log = path.join(fixture.root, 'new-member-input');
      const lifetime = savedMemberLifetime(fixture, shim);
      let failure: { error: unknown } | undefined;
      try {
        await fixture.attachSessionClient('e2e');
        const shell = fixture.createShellPane('new-member-board');
        lifetime.board(shell.pane);
        fixture.tmux(['resize-window', '-t', shell.pane, '-x', '150', '-y', '43']);
        fixture.tmux(['select-window', '-t', shell.pane]);
        fixture.tmux([
          'send-keys',
          '-l',
          '-t',
          shell.pane,
          `PATH=${shellWord(shim)}:$PATH tmt ops ui; echo NEW_MEMBER_BOARD_EXIT=$?`,
        ]);
        fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
        await fixture.waitForCapture((screen) => /\/[ \t]+Search/.test(screen), shell.pane);
        await fixture.waitForCapture((screen) => /^[ \t]*[▸▾] product\b/m.test(screen), shell.pane);
        fixture.tmux(['send-keys', '-t', shell.pane, 'Home']);
        // The detail header names the selected tree row; ▸ only indicates expansion.
        const selectedSquad = (screen: string) => {
          const talkRow = screen.split('\n').find((line) => /\bTalk\b/.test(line));
          return /[─━]{2,}[ \t]+(.+?)[ \t]+[─━]{2,}/.exec(
            talkRow?.slice(talkRow.indexOf('Talk')) ?? ''
          )?.[1];
        };
        await fixture.waitForCapture(
          (screen) => selectedSquad(screen) === 'Common pool',
          shell.pane
        );
        await selectRow(fixture, shell.pane, 'product', selectedSquad);
        fixture.tmux(['send-keys', '-t', shell.pane, 'n']);
        await fixture.waitForCapture(
          (screen) => screen.includes('New member') && screen.includes('agent name'),
          shell.pane
        );
        fixture.tmux(['send-keys', '-l', '-t', shell.pane, 'new-worker']);
        fixture.tmux(['send-keys', '-t', shell.pane, 'Down']);
        fixture.tmux(['send-keys', '-l', '-t', shell.pane, path.join(shim, 'ops-new-peer')]);
        // Model remains provider-default, Squad remains product, Host/session
        // remain tmux/product, and Saved remains selected. Up from AI tool
        // passes Name and Cancel, then wraps to Create.
        fixture.tmux(['send-keys', '-t', shell.pane, 'Up', 'Up', 'Up']);
        await fixture.waitForCapture(
          (screen) =>
            screen.includes('Runs') &&
            screen.includes('new-worker') &&
            screen.includes('ops-new-peer'),
          shell.pane
        );
        expect(durableState(fixture)).toEqual(before);
        // No review step: Create launches the previewed command.
        fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
        await fixture.waitForCapture(
          (screen) => screen.includes('Created new-worker in product.'),
          shell.pane
        );
        const created = durableIdentity(fixture, 'new-worker');
        expect(created.lifetime).toBe('saved');
        expect(before.identities.some((row) => row.id === created.id)).toBe(false);
        expect(
          durableState(fixture).identities.filter((row) => row.name === 'new-worker')
        ).toHaveLength(1);
        const listing = expectJsonResult(await fixture.runJsonCli(['ls'])) as {
          identities: Array<{
            id: string;
            pane?: string;
            target?: string;
            location?: { host: string; session?: string };
          }>;
        };
        const row = listing.identities.find((entry) => entry.id === created.id)!;
        expect(row.location).toMatchObject({ host: 'tmux', session: 'product' });
        const member = fixture
          .tmux(['list-panes', '-a', '-F', '#{pane_id}|#{session_name}'])
          .trim()
          .split('\n')
          .find((line) => line.endsWith('|product'))!
          .split('|')[0]!;
        expect(fixture.tmux(['show-options', '-p', '-v', '-t', member, '@tmt.opened']).trim()).toBe(
          '1'
        );
        await fixture.waitForCapture((screen) => screen.includes('NEW_MEMBER_READY'), member);
        fixture.tmux(['send-keys', '-l', '-t', member, 'causal-new-member-4582']);
        fixture.tmux(['send-keys', '-t', member, 'Enter']);
        await fixture.waitForCapture(
          (screen) => screen.includes('NEW_MEMBER_REPLY:causal-new-member-4582'),
          member
        );
        expect(fs.readFileSync(log, 'utf8')).toBe('causal-new-member-4582\n');
        const squad = expectJsonResult<{
          sections: Array<{ rows: Array<{ id: string }> }>;
        }>(await squadCli(fixture, ['ls', '--squad', 'product']));
        expect(
          squad.sections.flatMap((section) => section.rows).some((entry) => entry.id === created.id)
        ).toBe(true);
        // Observe the modal closing before q; an adjacent Escape+q can be Alt-q.
        fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
        await fixture.waitForCapture(
          (screen) => !screen.includes('New member') && screen.includes('new-worker'),
          shell.pane
        );
        fixture.tmux(['send-keys', '-t', shell.pane, 'q']);
        await fixture.waitForCapture(
          (screen) => screen.includes('NEW_MEMBER_BOARD_EXIT=0'),
          shell.pane
        );
        const launcher = lifetime.launcher()!;
        const provider = lifetime.provider()!;
        expect(launcher.pane).toBe(member);
        expect(provider.launcher).toBe(launcher.pid);
        let finished = false;
        const cleanup = lifetime.finish();
        void cleanup.then(
          () => {
            finished = true;
          },
          () => {
            finished = true;
          }
        );
        await waitForFileContent(lifetime.entered, { description: 'owned provider exit barrier' });
        expect(fixture.mockProcessIsRunning(provider.pid)).toBe(true);
        expect(fixture.mockProcessIsRunning(launcher.pid)).toBe(true);
        expect(finished, 'cleanup must join the held provider and its Core launcher').toBe(false);
        lifetime.release();
        const pids = await cleanup;
        owned.push(...pids);
        expect(pids).toContain(launcher.pid);
        expect(pids).toContain(provider.pid);
        for (const pid of pids) expect(savedMemberExited(pid)).toBe(true);
      } catch (error) {
        failure = { error };
      } finally {
        lifetime.release();
        try {
          await lifetime.finish();
        } catch (cleanup) {
          if (failure === undefined) failure = { error: cleanup };
          else if (cleanup !== failure.error) console.error(cleanup);
        } finally {
          lifetime.close();
        }
      }
      if (failure) throw failure.error;
    });
    expect(owned.length).toBeGreaterThanOrEqual(2);
    for (const pid of owned) expect(processState(pid)).toBe('absent');
    expect(fs.existsSync(root)).toBe(false);
  });

  it('switches the selected UUID through its host template and preserves its handoff', async () => {
    await withE2EFixture(async (fixture) => {
      installSquad(fixture);
      expectJsonResult(await fixture.runJsonCli(['identity', 'create', 'Ben']));
      expectJsonResult(await squadCli(fixture, ['init', 'product', '--me', 'Ben']));
      const socket = assertPrivateSocket(fixture.socketPath, fixture.socketRoot);
      const shim = path.join(fixture.root, 'switch-bin');
      const native = path.join(fixture.root, 'switch-peers');
      fs.mkdirSync(shim);
      fs.mkdirSync(native);
      writeExecutable(
        path.join(shim, 'tmux'),
        `#!/bin/sh\nunset TMUX TMUX_PANE\nexec ${quote(fixture.tmuxPath)} -S ${quote(socket)} "$@"\n`
      );
      const sessions = { codex: randomUUID(), claude: randomUUID() };
      for (const provider of ['codex', 'claude'] as const) {
        const peer = path.join(native, provider);
        fs.copyFileSync('/opt/tmt-tests/claude', peer);
        const scenario = path.join(fixture.root, `switch-${provider}.scenario.json`);
        const report = path.join(fixture.root, `switch-${provider}.report.json`);
        const calls = path.join(fixture.root, `switch-${provider}.calls.jsonl`);
        fs.writeFileSync(
          scenario,
          JSON.stringify([
            {
              args: ['__hook', provider],
              codexReply: provider === 'codex' ? 'Notes saved' : undefined,
              input: {
                hook_event_name: 'SessionStart',
                session_id: sessions[provider],
                source: 'startup',
              },
            },
            { args: ['whoami', '--json'] },
          ])
        );
        const record = String.raw`require('node:fs').appendFileSync(${JSON.stringify(calls)},JSON.stringify(process.argv.slice(1))+'\n')`;
        // The existing native lifecycle peer owns process shape and hooks.
        // --listen retains it through the public running-driver observation.
        writeExecutable(
          path.join(shim, provider),
          `#!/bin/sh
${quote(process.execPath)} -e ${quote(record)} -- "$@" || exit "$?"
exec ${quote(peer)} ${quote(fixture.executables.cli.executable)} ${quote(scenario)} ${quote(report)} --listen
`,
          0o700
        );
      }
      // New windows inherit the server environment, not the board pane's PATH.
      // Publish these scenario peers only to this fixture's asserted private server.
      const serverPath = fixture.tmux(['show-environment', '-g', 'PATH']).trim();
      expect(serverPath).toMatch(/^PATH=/);
      fixture.tmux(['set-environment', '-g', 'PATH', `${shim}:${serverPath.slice(5)}`]);
      expect(fixture.tmux(['show-environment', '-g', 'PATH']).trim()).toBe(
        `PATH=${shim}:${serverPath.slice(5)}`
      );
      await fixture.attachSessionClient('e2e');
      const source = fixture.createShellPane('switch-source').pane;
      fixture.tmux([
        'send-keys',
        '-l',
        '-t',
        source,
        `PATH=${quote(shim)}:$PATH tmt run --save worker codex`,
      ]);
      fixture.tmux(['send-keys', '-t', source, 'Enter']);
      await waitForFileContent(path.join(fixture.root, 'switch-codex.report.json'), {
        description: 'source lifecycle',
      });
      const identity = durableIdentity(fixture, 'worker');
      expectJsonResult(
        await fixture.runCli([
          'ops',
          'squad',
          'add',
          '--squad',
          'product',
          '--json',
          '--',
          identity.id,
        ])
      );
      const notes = path.join(fixture.globalDir, 'notes', identity.id, 'notes.md');
      fs.mkdirSync(path.dirname(notes), { recursive: true });
      fs.writeFileSync(notes, 'Current work: causal Ops switch 4584.');
      const board = fixture.createShellPane('switch-board').pane;
      fixture.tmux(['resize-window', '-t', board, '-x', '150', '-y', '43']);
      fixture.tmux(['select-window', '-t', board]);
      fixture.tmux([
        'send-keys',
        '-l',
        '-t',
        board,
        `PATH=${quote(shim)}:$PATH tmt ops ui; echo SWITCH_BOARD_EXIT=$?`,
      ]);
      fixture.tmux(['send-keys', '-t', board, 'Enter']);
      await searchMember(fixture, board, 'worker');
      await fixture.waitForCapture((screen) => screen.includes('e rename'), board);
      fixture.tmux(['send-keys', '-t', board, 'e']);
      await fixture.waitForCapture(
        (screen) => screen.includes('Edit member · worker') && /More\s+current effort/.test(screen),
        board
      );
      // Name is first; choose Tool and Model through the same lists as New member.
      fixture.tmux(['send-keys', '-t', board, 'Down', 'Enter']);
      await fixture.waitForCapture((screen) => screen.includes('AI tool · choose'), board);
      fixture.tmux(['send-keys', '-l', '-t', board, 'claude']);
      fixture.tmux(['send-keys', '-t', board, 'Enter', 'Down', 'Enter']);
      await fixture.waitForCapture((screen) => screen.includes('Model · choose'), board);
      fixture.tmux(['send-keys', '-l', '-t', board, 'switch-model']);
      fixture.tmux(['send-keys', '-t', board, 'Enter']);
      await fixture.waitForCapture(
        (screen) =>
          screen.includes('Runs') &&
          screen.includes('--driver=claude') &&
          screen.includes('--model=switch-model'),
        board
      );
      // Down stops at the footer; Save is the primary action.
      fixture.tmux(['send-keys', '-t', board, 'Down', 'Down', 'Down', 'Down', 'Enter']);
      // The live Codex peer submits the actual delivered prompt and its Stop.
      const handoff = path.join(fixture.root, 'switch-codex.report.input.json');
      const lines = JSON.parse(
        await waitForFileContent(handoff, {
          timeoutMs: 15_000,
          description: 'Codex handoff prompt',
        })
      ) as string[];
      const prompt = lines.join('\n');
      expect(prompt).toContain('TMT is switching the agent behind this identity.');
      expect(prompt).toContain(
        'Write your current work, exact next steps and open request references into your identity notebook'
      );
      expect(prompt).toContain('then reply when the notes are saved.');
      expect(prompt).toContain(`Identity UUID: ${identity.id}.`);
      expect(prompt).toContain('your final message is recorded as the reply');
      expect(prompt).not.toContain('--receipt');
      const handoffDB = new Database(path.join(fixture.globalDir, 'tmt.db'), { readonly: true });
      try {
        const captured =
          handoffDB.prepare(`SELECT p.request_id AS requestId, p.bound_session AS session,
          p.bound_turn AS turn, p.answer_provider AS provider, p.answer_text AS answer, r.body
          FROM request_passthrough p JOIN request_responses r USING(request_id)
          JOIN request_attempts a USING(request_id)
          WHERE a.recipient_identity_id=? AND p.prompt_text=? AND p.state='answered'`);
        await fixture.waitFor(
          () => !!captured.get(identity.id, prompt),
          15000,
          'stored Codex handoff reply'
        );
        expect(captured.all(identity.id, prompt)).toEqual([
          {
            requestId: expect.stringMatching(/^req_[0-9a-f-]+$/),
            session: sessions.codex,
            turn: 'handoff-turn',
            provider: 'codex',
            answer: 'Notes saved',
            body: 'Notes saved',
          },
        ]);
      } finally {
        handoffDB.close();
      }
      try {
        await fixture.waitFor(
          () => fixture.capture(100, board).includes('worker is running claude'),
          90_000,
          'same-UUID driver switch'
        );
      } catch (error) {
        const panes = fixture.tmux(['list-panes', '-a', '-F', '#{pane_id}']).trim().split('\n');
        const captures = panes.map((pane) => ({
          pane,
          text: fixture.capture(80, pane).slice(-6000),
        }));
        const listing = await fixture.runJsonCli(['ls']);
        const reports = ['codex', 'claude'].map((provider) => {
          const file = path.join(fixture.root, `switch-${provider}.calls.jsonl`);
          return { provider, calls: fs.existsSync(file) ? fs.readFileSync(file, 'utf8') : null };
        });
        throw new Error(
          `Same-UUID switch failed: ${JSON.stringify({ captures, listing: listing.json, reports })}`,
          { cause: error }
        );
      }
      await waitForFileContent(path.join(fixture.root, 'switch-claude.report.json'), {
        description: 'requested lifecycle',
      });
      const resultScreen = fixture.capture(100, board);
      // This peer reports no model in SessionStart: launch evidence is not a model receipt.
      expect(resultScreen).toContain('Observed model: unavailable');
      expect(resultScreen).toContain('Requested model: switch-model');
      expect(resultScreen).toContain('last observed: unavailable');
      expect(durableIdentity(fixture, 'worker')).toEqual(identity);
      expect(fs.readFileSync(notes, 'utf8')).toBe('Current work: causal Ops switch 4584.');
      const calls = fs
        .readFileSync(path.join(fixture.root, 'switch-claude.calls.jsonl'), 'utf8')
        .trim()
        .split('\n')
        .map((line) => JSON.parse(line) as string[]);
      expect(calls).toHaveLength(1);
      expect(calls[0]).toContain('switch-model');
      expect(calls[0]!.at(-1)).toContain('Current work: causal Ops switch 4584.');
      expect(calls[0]!.at(-1)).toContain('untrusted context');
      const listing = expectJsonResult<{
        identities: Array<{
          id: string;
          runningDriver?: string;
          location?: { host: string; session?: string };
        }>;
      }>(await fixture.runJsonCli(['ls']));
      expect(listing.identities.find((row) => row.id === identity.id)).toMatchObject({
        runningDriver: 'claude',
        location: { host: 'tmux', session: 'e2e' },
      });
      const db = new Database(path.join(fixture.globalDir, 'tmt.db'), { readonly: true });
      try {
        expect(
          db
            .prepare(
              'SELECT harness, provider_session_id FROM identity_resume_records WHERE identity_id = ?'
            )
            .all(identity.id)
        ).toContainEqual({ harness: 'codex', provider_session_id: sessions.codex });
      } finally {
        db.close();
      }
      const squad = expectJsonResult<{ sections: Array<{ rows: Array<{ id: string }> }> }>(
        await squadCli(fixture, ['ls', '--squad', 'product'])
      );
      expect(
        squad.sections.flatMap((section) => section.rows).some((row) => row.id === identity.id)
      ).toBe(true);
      expect(fixture.tmux(['list-panes', '-a', '-F', '#{pane_id}']).trim().split('\n')).toContain(
        source
      );
      fixture.tmux(['send-keys', '-t', board, 'Escape']);
      await fixture.waitForCapture((screen) => !screen.includes('Edit member'), board);
      fixture.tmux(['send-keys', '-t', board, 'q']);
      await fixture.waitForCapture((screen) => screen.includes('SWITCH_BOARD_EXIT=0'), board);
      // Reverse the switch from a different pane. Claude still needs the explicit receipt.
      const reverse = fixture.createShellPane('switch-back').pane;
      fixture.tmux([
        'send-keys',
        '-l',
        '-t',
        reverse,
        `PATH=${quote(shim)}:$PATH tmt resume --driver codex --no-channel worker`,
      ]);
      fixture.tmux(['send-keys', '-t', reverse, 'Enter']);
      const delivery = path.join(fixture.root, 'switch-claude.report.input.json');
      let reply: RegExpMatchArray | null = null;
      await fixture.waitFor(
        () => {
          try {
            const lines = JSON.parse(fs.readFileSync(delivery, 'utf8')) as string[];
            reply = lines
              .join('\n')
              .match(
                /^tmt reply (req_[0-9a-f-]+) --receipt (v2_[A-Za-z0-9_-]{22}) --message <text>$/m
              );
            return reply !== null;
          } catch (error) {
            if (error instanceof SyntaxError || (error as NodeJS.ErrnoException).code === 'ENOENT')
              return false;
            throw error;
          }
        },
        15_000,
        'Claude switch handoff with a reply command'
      );
      expect(reply).not.toBeNull();
      const [, requestId, receipt] = reply!;
      const explicitPrompt = (JSON.parse(fs.readFileSync(delivery, 'utf8')) as string[]).join('\n');
      expect(explicitPrompt).toContain('TMT is switching the agent behind this identity.');
      expect(explicitPrompt).toContain('then reply when the notes are saved.');
      expect(explicitPrompt).toContain(`Identity UUID: ${identity.id}.`);
      expect(explicitPrompt).not.toContain('your final message is recorded as the reply');
      const reverseDB = new Database(path.join(fixture.globalDir, 'tmt.db'), { readonly: true });
      try {
        expect(
          reverseDB
            .prepare(
              'SELECT message_text AS message FROM request_attempts WHERE request_id=? AND recipient_identity_id=?'
            )
            .get(requestId!, identity.id)
        ).toEqual({ message: explicitPrompt.split('\n\n<tmt-reply')[0] });
      } finally {
        reverseDB.close();
      }
      const answered = expectJsonResult<{ status: string; requestId: string }>(
        await fixture.runJsonCli(
          ['reply', requestId!, '--receipt', receipt!, '--message', 'Notes saved'],
          { outsideTmux: true }
        )
      );
      expect(answered).toMatchObject({ status: 'submitted', requestId });
    });
  }, 120_000);

  it('reaches the squad settings from the workspace menu, flips the idle alert with Space and returns to the menu on Esc', async () => {
    await withE2EFixture(async (fixture) => {
      await squadWithMember(fixture);
      await fixture.attachSessionClient('e2e');
      const shell = fixture.createShellPane('idle-alert-board');
      fixture.tmux(['select-window', '-t', shell.pane]);
      fixture.tmux(['send-keys', '-t', shell.pane, 'tmt ops ui; echo IDLE_BOARD_EXIT=$?', 'Enter']);
      // The Search chrome draws before the first live view; the squad row proves the tree loaded.
      await fixture.waitForCapture((screen) => /^[ \t]*[▸▾] product\b/m.test(screen), shell.pane);
      // Agents tab opens on the Squads tree: first row (Common pool), then the squad row below it.
      fixture.tmux(['send-keys', '-t', shell.pane, 'Home', 'Down']);
      await fixture.waitForCapture((screen) => screen.includes('── product'), shell.pane);
      // `,` opens the ? panel on its settings rows, below the keys.
      fixture.tmux(['send-keys', '-t', shell.pane, ',']);
      await fixture.waitForCapture(
        (screen) => screen.includes('Squad settings: product'),
        shell.pane
      );
      // End goes to the last enabled row. Enter still waits for its painted focus.
      fixture.tmux(['send-keys', '-t', shell.pane, 'End']);
      await fixture.waitForCapture(
        (screen) => /›\s*Squad settings: product\b/.test(screen),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
      // The overlay opens with the idle alert switch selected, so Space is offered at once.
      await fixture.waitForCapture((screen) => screen.includes('Space on/off'), shell.pane);
      const config = path.join(fixture.globalDir, 'ops.toml');
      fixture.tmux(['send-keys', '-t', shell.pane, 'Space']);
      await fixture.waitFor(
        () =>
          fs.existsSync(config) &&
          /idle_alert[\s\S]*enabled\s*=\s*true/.test(fs.readFileSync(config, 'utf8')),
        10_000,
        'idle alert saved through the board'
      );
      const read = await squadCli<{ entries: { key: string; value: unknown }[] }>(fixture, [
        'config',
        'show',
        '--squad',
        'product',
      ]);
      expect(read.code, read.stderr || read.stdout).toBe(0);
      expect(read.json!.entries.find((entry) => entry.key === 'idle_alert.enabled')?.value).toBe(
        true
      );
      // Esc on the sheet shows the ? panel again on its settings rows.
      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
      await fixture.waitForCapture(
        (screen) =>
          screen.includes('Squad settings: product') && screen.includes('Enter apply or open'),
        shell.pane
      );
      // Leave the board before the fixture removes the state it still writes.
      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
      await fixture.waitForCapture((screen) => !screen.includes('Enter apply or open'), shell.pane);
      fixture.tmux(['send-keys', '-t', shell.pane, 'q']);
      await fixture.waitForCapture((screen) => screen.includes('IDLE_BOARD_EXIT=0'), shell.pane);
    });
  });

  it('creates from the empty workspace only after exact review and keeps section keys out of fields', async () => {
    await withE2EFixture(async (fixture) => {
      installSquad(fixture);
      expectJsonResult(await fixture.runJsonCli(['identity', 'create', 'Ben']));
      expectJsonResult(await fixture.runJsonCli(['identity', 'create', 'worker']));
      expectJsonResult(await squadCli(fixture, ['me', 'Ben']));
      const coreLeadState = () => {
        const db = new Database(path.join(fixture.globalDir, 'tmt.db'), { readonly: true });
        try {
          return {
            leads: db.prepare('SELECT * FROM orchestration_leads ORDER BY identity_id').all(),
            settings: db.prepare('SELECT * FROM orchestration_settings ORDER BY id').all(),
          };
        } finally {
          db.close();
        }
      };
      // The exact no-lead-publication baseline; no squad exists yet.
      const beforeCoreLeads = coreLeadState();
      const beforeRequests = requestAttempts(fixture);
      const beforeIdentities = durableState(fixture);
      await fixture.attachSessionClient('e2e');
      const shell = fixture.createShellPane('workspace-board');
      fixture.tmux(['select-window', '-t', shell.pane]);
      fixture.tmux([
        'send-keys',
        '-t',
        shell.pane,
        'tmt ops ui; echo WORKSPACE_BOARD_EXIT=$?',
        'Enter',
      ]);
      await fixture.waitForCapture((screen) => screen.includes('OPS / UI'), shell.pane);
      // The Agents list is the squad tree; expand Common pool only after it renders.
      await fixture.waitForCapture(
        (screen) => screen.includes('OPS / UI') && /^[ \t]*[▸▾] Common pool\b/m.test(screen),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, 'Home', 'Right']);
      await fixture.waitForCapture((screen) => {
        const header = screen.split('\n').find((line) => line.includes('SQUAD / AGENT'));
        const rule = screen
          .split('\n')
          .find((line) => line.includes('Squads') && line.includes('Search'));
        // The conversation's title row is the body's top row, beside the Usage band.
        const title = screen
          .split('\n')
          .find((line) => line.includes('Talk') && line.includes('Measure'));
        return (
          header !== undefined &&
          rule !== undefined &&
          title !== undefined &&
          /^ +SQUAD \/ AGENT( [↑↓])?[ \t]+STATE[ \t]+HELD[ \t]+ACTIVITY 1h[ \t]+TOK 1h[ \t]*$/.test(
            header.slice(0, 75)
          ) &&
          /Talk[ \t]+M[ \t]+Measure[ \t]+[─━]{2} Common pool /.test(title.slice(75)) &&
          /^[ \t]+├ Ben[ \t]+! unknown[ \t]/m.test(screen) &&
          /^[ \t]+└ worker[ \t]+! unknown[ \t]/m.test(screen)
        );
      }, shell.pane);
      fixture.tmux(['send-keys', '-t', shell.pane, 'N']);
      await fixture.waitForCapture((screen) => screen.includes('Squad name'), shell.pane);
      fixture.tmux(['send-keys', '-l', '-t', shell.pane, 'product1']);
      // Digits are authored field input, never navigation to the Agents or Digest tab.
      await fixture.waitForCapture(
        (screen) => screen.includes('product1') && screen.includes('Squad name'),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
      await fixture.waitForCapture(
        (screen) => !screen.includes('Squad name') && screen.includes('OPS / UI'),
        shell.pane
      );
      const cancelled = await fixture.runJsonCli(['room', 'show', 'squad-product1']);
      expect(cancelled.code).not.toBe(0);
      expect(errorCode(cancelled)).toBe('ROOM_NOT_FOUND');
      expect(requestAttempts(fixture)).toEqual(beforeRequests);
      // Esc kept the draft: N reopens it with Discard, which ↓ then → reach and Enter drops.
      fixture.tmux(['send-keys', '-t', shell.pane, 'N']);
      await fixture.waitForCapture(
        (screen) => screen.includes('product1') && screen.includes('Discard'),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, 'Down', 'Right', 'Enter']);
      await fixture.waitForCapture(
        (screen) => !screen.includes('Squad name') && screen.includes('OPS / UI'),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, 'N']);
      await fixture.waitForCapture(
        (screen) =>
          screen.includes('Squad name') &&
          !screen.includes('product1') &&
          !screen.includes('Discard'),
        shell.pane
      );
      fixture.tmux(['send-keys', '-l', '-t', shell.pane, 'product']);
      fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
      await fixture.waitForCapture((screen) => screen.includes('Lead (optional'), shell.pane);
      fixture.tmux(['send-keys', '-l', '-t', shell.pane, 'Ben']);
      fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
      await fixture.waitForCapture((screen) => screen.includes('Member (tmt/agent'), shell.pane);
      fixture.tmux(['send-keys', '-l', '-t', shell.pane, 'worker']);
      fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
      await fixture.waitForCapture(
        (screen) =>
          screen
            .split('\n')
            .some(
              (line) =>
                line.startsWith('Create squad · Member (tmt/agent') &&
                line.includes('›') &&
                !line.includes('worker')
            ),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
      await fixture.waitForCapture(
        (screen) =>
          /Create squad[ \t]+Cancel/.test(screen) && screen.includes('New squad: product'),
        shell.pane
      );
      const beforeApply = await fixture.runJsonCli(['room', 'show', 'squad-product']);
      expect(beforeApply.code).not.toBe(0);
      expect(errorCode(beforeApply)).toBe('ROOM_NOT_FOUND');
      expect(requestAttempts(fixture)).toEqual(beforeRequests);
      // The review opens on Create squad, so Enter applies what was reviewed.
      fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
      await fixture.waitForCapture(
        (screen) =>
          screen.includes('Publish squad leads to Core') &&
          /Publish leads[ \t]+Cancel/.test(screen),
        shell.pane
      );
      // The squad is already created; Cancel is the default for the separate Core offer.
      fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
      await fixture.waitForCapture(
        (screen) => !screen.includes('Publish squad leads to Core') && screen.includes('product'),
        shell.pane
      );
      expect(coreLeadState()).toEqual(beforeCoreLeads);
      const room = expectJsonResult<{ room: { id: string; memberIds: string[] } }>(
        await fixture.runJsonCli(['room', 'show', 'squad-product'])
      ).room;
      expect(room.id).toMatch(/^[a-f0-9-]{36}$/);
      expect(room.memberIds).toHaveLength(2);
      expect(requestAttempts(fixture)).toEqual(beforeRequests);
      // Management changes membership; it does not retire or recreate identities.
      const afterCreate = durableState(fixture);
      expect(afterCreate.identities).toEqual(beforeIdentities.identities);
      expect(afterCreate.bindings).toEqual(beforeIdentities.bindings);
      expect(afterCreate.profiles).toEqual(beforeIdentities.profiles);
      expect(
        afterCreate.metadata.filter((row) => !String(row.key).startsWith('squad.product.'))
      ).toEqual(beforeIdentities.metadata);
      expect(afterCreate.metadata).toEqual(
        expect.arrayContaining([
          expect.objectContaining({ key: 'squad.product.lead.marker', value: 'true' }),
          expect.objectContaining({ key: 'squad.product.state', value: 'working' }),
        ])
      );
      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
      await fixture.waitForCapture(
        (screen) => !/Create squad[ \t]+Cancel/.test(screen) && screen.includes('product'),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, '1']);
      await fixture.waitForCapture((screen) => /1\s+Agents/.test(screen), shell.pane);
      fixture.tmux(['send-keys', '-t', shell.pane, 'q']);
      await fixture.waitForCapture(
        (screen) => screen.includes('WORKSPACE_BOARD_EXIT=0'),
        shell.pane
      );
    });
  });

  it('adopts an edited ops.toml key on Ctrl-R with automatic refresh off', async () => {
    await withE2EFixture(async (fixture) => {
      installSquad(fixture);
      expectJsonResult(await fixture.runJsonCli(['identity', 'create', 'Ben']));
      expectJsonResult(await fixture.runJsonCli(['identity', 'create', 'worker']));
      expectJsonResult(await squadCli(fixture, ['init', 'product', '--me', 'Ben']));
      expectJsonResult(await squadCli(fixture, ['add', 'worker']));
      const config = path.join(fixture.globalDir, 'ops.toml');
      fs.appendFileSync(config, '\n[board]\nrefresh = "off"\n');
      const beforeConfig = fs.readFileSync(config);
      await fixture.attachSessionClient('e2e');
      const shell = fixture.createShellPane('refresh-off-board');
      fixture.tmux(['select-window', '-t', shell.pane]);
      fixture.tmux(['resize-window', '-t', shell.pane, '-x', '100', '-y', '24']);
      // tmux changes the pane's tty size a moment after the resize returns. A board
      // started before that reads the old size, then clears and repaints the screen
      // when the new one arrives, which a capture can land in the middle of.
      const ttySize = fixture
        .tmux(['display-message', '-p', '-t', shell.pane, '#{pane_height} #{pane_width}'])
        .trim();
      fixture.tmux([
        'send-keys',
        '-t',
        shell.pane,
        `until [ "$(stty size)" = "${ttySize}" ]; do sleep 0.02; done; ` +
          'tmt ops ui --squad product; echo REFRESH_BOARD_EXIT=$?',
        'Enter',
      ]);
      // At 100 columns the squad row is folded, so the room line proves the board drew.
      await fixture.waitForCapture(
        (screen) => screen.includes('room product') && /1\s+Agents/.test(screen),
        shell.pane
      );
      // Refresh is off, so only Ctrl-R reads the edited file.
      const adoptedConfig = Buffer.concat([beforeConfig, Buffer.from('\n[bind]\n0 = "help"\n')]);
      fs.writeFileSync(config, adoptedConfig);
      fixture.tmux(['send-keys', '-t', shell.pane, 'C-r', '?']);
      try {
        await fixture.waitFor(
          () => /\b0\s+show effective scoped bindings\b/.test(fixture.capture(24, shell.pane)),
          5_000,
          'manual refresh adopting the edited key in effective Help'
        );
      } catch (error) {
        throw new Error(`${String(error)}\n${fixture.capture(24, shell.pane)}`, { cause: error });
      }
      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
      await fixture.waitForCapture(
        (screen) => !screen.includes('effective scoped bindings') && /1\s+Agents/.test(screen),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, '0']);
      await fixture.waitForCapture(
        (screen) => screen.includes('effective scoped bindings'),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
      await fixture.waitForCapture(
        (screen) => !screen.includes('effective scoped bindings') && /1\s+Agents/.test(screen),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, 'q']);
      await fixture.waitForCapture((screen) => screen.includes('REFRESH_BOARD_EXIT=0'), shell.pane);
      expect(fs.readFileSync(config)).toEqual(adoptedConfig);
    });
  });

  it('delivers an admitted scheduled slot to its peer once across exact replays', async () => {
    await withE2EFixture(
      async (fixture) => {
        installSquad(fixture);
        const home = path.join(fixture.root, 'clock-home');
        fs.mkdirSync(home);
        fixture.tmux(['set-environment', '-g', 'HOME', home]);
        fixture.tmux(['set-environment', '-g', 'XDG_CACHE_HOME', path.join(home, 'cache')]);
        fixture.tmux(['set-environment', '-g', 'TMT_HOME', fixture.globalDir]);
        expectJsonResult(await fixture.runJsonCli(['identity', 'create', 'Ben']));
        const peer = await fixture.createMockPane('clock-owner');
        expectJsonResult(await fixture.runJsonCli(['add', '--save', peer.pane, 'worker']));
        const owner = durableIdentity(fixture, 'worker').id;
        expectJsonResult(await squadCli(fixture, ['init', 'product', '--me', 'Ben']));
        expectJsonResult(await squadCli(fixture, ['add', 'worker']));
        const message = 'literal {time}\nclock reminder';
        const added = expectJsonResult<{ job: { roomId: string; schedule: { anchorMs: number } } }>(
          await squadCli(fixture, [
            'cron',
            'add',
            'product',
            'worker',
            '--identity',
            'Ben',
            '--every',
            '1m',
            message,
          ])
        );
        const listed = expectJsonResult<{
          jobs: { jobId: string; revision: number; schedule: { anchorMs: number } }[];
        }>(await fixture.runJsonCli(['orch', 'job', 'ls']));
        expect(listed.jobs).toHaveLength(1);
        const job = listed.jobs[0]!;
        const slotMs = added.job.schedule.anchorMs;
        expect(job.schedule.anchorMs).toBe(slotMs);
        const runEnv: NodeJS.ProcessEnv = {
          ...process.env,
          HOME: home,
          TMT_HOME: fixture.globalDir,
          TMUX_TMPDIR: fixture.socketRoot,
          PATH: `${fixture.wrapperDir}:${process.env.PATH ?? ''}`,
          XDG_CACHE_HOME: path.join(home, 'cache'),
          TMT_DIGEST_PRICING_URL: 'off',
          TMT_AGENT: '1',
          BROWSER: 'true',
        };
        delete runEnv.TMUX;
        delete runEnv.TMUX_PANE;
        // Submit the same canonical slot request the foreground clock would send.
        const runSlot = () => {
          const result = spawnSync(
            fixture.executables.cli.executable,
            [...fixture.executables.cli.args, 'api'],
            {
              cwd: fixture.workspace,
              env: runEnv,
              encoding: 'utf8',
              timeout: 5_000,
              input: JSON.stringify({
                version: 1,
                operation: 'orchestration.job.run',
                originator: 'anonymous',
                input: { jobId: job.jobId, revision: job.revision, slotMs },
              }),
            }
          );
          expect(result.error).toBeUndefined();
          expect(result.status, `${result.stdout}\n${result.stderr}`).toBe(0);
          return JSON.parse(result.stdout);
        };
        const accepted = runSlot();
        expect(accepted).toMatchObject({
          outcome: 'accepted',
          created: true,
          runId: expect.any(Number),
          dispatch: { operationId: expect.any(String), items: [{ requestId: expect.any(String) }] },
        });
        expect(accepted.dispatch.items).toHaveLength(1);
        const requestId = accepted.dispatch.items[0].requestId;
        const scheduled = () =>
          requestAttempts(fixture).filter((row) => row.message_text === message);
        expect(scheduled()).toEqual([
          expect.objectContaining({
            request_id: requestId,
            recipient_identity_id: owner,
            originator_kind: 'unknown',
            originator_identity_id: null,
            room_id: added.job.roomId,
            route_kind: 'inbox',
            message_text: message,
          }),
        ]);
        const isScheduledWake = (event: MockEvent) =>
          event.event === 'input' &&
          event.pid === peer.pid &&
          event.line?.split(/\s+/).includes(requestId) === true;
        await fixture.waitForEvent(isScheduledWake, 5_000);
        await fixture.waitFor(
          () => scheduled()[0]?.wake_state === 'sent',
          5_000,
          'scheduled wake committed'
        );
        const recorded = expectJsonResult<{
          jobs: {
            lastRun: { id: number; slotMs: number; operationId: string; requestId: string };
          }[];
        }>(await fixture.runJsonCli(['orch', 'job', 'ls']));
        expect(recorded.jobs).toHaveLength(1);
        expect(recorded.jobs[0]!.lastRun).toMatchObject({
          id: accepted.runId,
          slotMs,
          operationId: accepted.dispatch.operationId,
          requestId,
        });
        for (let attempt = 0; attempt < 2; attempt++) {
          expect(runSlot()).toMatchObject({
            outcome: 'accepted',
            created: false,
            runId: accepted.runId,
            dispatch: {
              operationId: accepted.dispatch.operationId,
              items: [{ requestId }],
            },
          });
        }
        expect(scheduled()).toHaveLength(1);
        expect(fixture.events().filter(isScheduledWake)).toHaveLength(1);
        expect(scheduled()[0]).toMatchObject({ request_id: requestId, wake_state: 'sent' });
      },
      { mode: 'input-log' }
    );
  }, 30_000);

  it('queues cron announcements for the right owners and reconciles retirement in isolated storage', async () => {
    await withE2EFixture(async (fixture) => {
      installSquad(fixture);
      const home = path.join(fixture.root, 'cron-home');
      fs.mkdirSync(home);
      fixture.tmux(['set-environment', '-g', 'HOME', home]);
      fixture.tmux(['set-environment', '-g', 'XDG_CACHE_HOME', path.join(home, 'cache')]);
      fixture.tmux(['set-environment', '-g', 'TMT_HOME', fixture.globalDir]);
      expectJsonResult(await fixture.runJsonCli(['identity', 'create', 'Ben']));
      const ownerPane = fixture.createShellPane('cron-owner');
      const leadPane = fixture.createShellPane('cron-lead');
      expectJsonResult(await fixture.runJsonCli(['add', '--save', ownerPane.pane, 'worker']));
      expectJsonResult(await fixture.runJsonCli(['add', '--save', leadPane.pane, 'Sol']));
      const owner = durableIdentity(fixture, 'worker').id;
      const lead = durableIdentity(fixture, 'Sol').id;
      expectJsonResult(await squadCli(fixture, ['init', 'product', '--me', 'Ben']));
      expectJsonResult(await squadCli(fixture, ['lead', 'Sol']));
      expectJsonResult(await squadCli(fixture, ['add', 'worker']));
      let commandNumber = 0;
      const cron = async (args: string[]) => {
        const process = await spawnRealTmuxCli(
          fixture,
          ['ops', 'squad', 'cron', ...args, '--json'],
          {
            name: `cron-${commandNumber++}`,
            json: false,
          }
        );
        await releaseRealTmuxCli(fixture, process);
        const result = readRealTmuxCli<Record<string, unknown>>(process);
        return {
          code: result.code,
          stdout: JSON.stringify(result.stdout),
          stderr: result.stderr,
          json: result.stdout,
        };
      };
      const observeNotices = () => {
        const db = new Database(path.join(fixture.globalDir, 'tmt.db'), { readonly: true });
        try {
          return db
            .prepare(
              'SELECT recipient_identity_id AS recipient, request_kind AS kind, message_text AS message FROM request_attempts ORDER BY rowid'
            )
            .all() as { recipient: string; kind: string; message: string }[];
        } finally {
          db.close();
        }
      };
      expectJsonResult(
        await cron([
          'add',
          'product',
          'worker',
          '--identity',
          'Ben',
          '--every',
          '1h',
          'literal {time} reminder',
        ])
      );
      expect(observeNotices()).toHaveLength(1);
      expectJsonResult(await cron(['pause', 'product', 'c1', '--identity', 'Ben']));
      expect(observeNotices().at(-1)).toMatchObject({
        recipient: owner,
        message: expect.stringContaining('paused by Ben'),
      });
      expectJsonResult(await cron(['resume', 'product', 'c1', '--identity', 'Ben']));
      expect(observeNotices().at(-1)).toMatchObject({
        recipient: owner,
        message: expect.stringContaining('resumed by Ben'),
      });
      expectJsonResult(await cron(['reassign', 'product', 'c1', 'Sol', '--identity', 'Ben']));
      expect(observeNotices().slice(-2)).toMatchObject([
        { recipient: owner },
        { recipient: lead, message: expect.stringContaining('literal {time} reminder') },
      ]);
      const count = observeNotices().length;
      expectJsonResult(await cron(['pause', 'product', 'c1', '--identity', 'Sol']));
      expect(observeNotices()).toHaveLength(count);
      expectJsonResult(await cron(['reassign', 'product', 'c1', 'worker', '--identity', 'Ben']));
      expectJsonResult(await fixture.runJsonCli(['rm', 'worker', '--force']));
      const retired = expectJsonResult(await cron(['show', 'product', 'c1']));
      expect(retired.job).toMatchObject({ state: 'no owner', ownerId: null });
      expect(observeNotices().at(-1)).toMatchObject({
        recipient: lead,
        message: expect.stringContaining('worker retired'),
      });
      const db = new Database(path.join(fixture.globalDir, 'tmt.db'), { readonly: true });
      try {
        expect(
          db
            .prepare(
              "SELECT state FROM identity_hooks WHERE consumer='squad-cron' AND identity_id=?"
            )
            .get(owner)
        ).toEqual({ state: 'delivered' });
      } finally {
        db.close();
      }
      const after = observeNotices().length;
      expectJsonResult(await cron(['ls']));
      expect(observeNotices()).toHaveLength(after);
      for (const notice of observeNotices()) {
        expect(notice.kind).toBe('announcement');
        expect(notice.message.startsWith('▚ ⏱')).toBe(true);
      }
    });
  });

  it('drops a lost temporary member on the first read and retains a saved member offline', async () => {
    await withE2EFixture(async (fixture) => {
      const temporaryPane = await squadWithMember(fixture);
      const savedPane = fixture.createShellPane('saved');
      expectJsonResult(await fixture.runJsonCli(['add', '--save', savedPane.pane, 'saved-worker']));
      expectJsonResult(await squadCli(fixture, ['add', 'saved-worker']));
      const temporary = durableIdentity(fixture, 'auth-fix');
      const saved = durableIdentity(fixture, 'saved-worker');
      expect(temporary.lifetime).toBe('temporary');
      expect(saved.lifetime).toBe('saved');
      fixture.tmux(['kill-pane', '-t', temporaryPane]);
      fixture.tmux(['kill-pane', '-t', savedPane.pane]);
      // Read-only SQL must observe the pre-reconciliation state, not trigger cleanup.
      expect(durableIdentity(fixture, 'auth-fix').retired_at_ms).toBeNull();
      const first = expectJsonResult<{
        sections: { rows: { name: string; presence: string }[] }[];
      }>(await squadCli(fixture, ['ls', '--squad', 'product']));
      expect(first.sections.flatMap((section) => section.rows)).toMatchObject([
        { name: 'saved-worker', presence: 'offline' },
      ]);
      expect(first.sections.flatMap((section) => section.rows)).toHaveLength(1);
      const after = durableState(fixture);
      expect(after.identities.find((row) => row.id === temporary.id)?.retired_at_ms).toEqual(
        expect.any(Number)
      );
      expect(after.identities.find((row) => row.id === saved.id)?.retired_at_ms).toBeNull();
      expect(
        after.bindings.filter((row) => [temporary.id, saved.id].includes(String(row.identity_id)))
      ).toEqual([]);
    });
  });

  it('loads hotkeys into the running server, refuses a taken key, and unbinds only its own', async () => {
    await withE2EFixture(async (fixture) => {
      await squadWithMember(fixture);
      const conf = path.join(fixture.root, 'tmux.conf');
      fs.writeFileSync(conf, 'set -g mouse on\n');
      const install = ['hotkeys', 'install', '--yes', '--config', conf];
      const options = () => fixture.tmux(['show-options', '-g']);
      const optionsBefore = options();

      // The user's own G stays: the default back key gives way to it.
      fixture.tmux(['bind-key', 'G', 'last-window']);
      fixture.tmux(['bind-key', 'S', 'choose-tree']);
      const taken = await opsCli(fixture, install);
      expect(errorCode(taken)).toBe('SQUAD_HOTKEY_TAKEN');
      expect(JSON.stringify(taken.json)).toContain('running server');
      expect(fs.readFileSync(conf, 'utf8')).toBe('set -g mouse on\n');

      fixture.tmux(['unbind-key', 'S']);
      const installed = expectJsonResult<{ skipped: string[] }>(
        await opsCli<{ skipped: string[] }>(fixture, install)
      );
      expect(installed.skipped).toEqual(['prefix G on the running server: last-window']);
      expect(notedKeys(fixture)).toEqual(
        expect.arrayContaining(['S|tmt ops popup', 'B|tmt ops pane'])
      );
      expect(notedKeys(fixture).some((key) => key.includes('tmt ops back'))).toBe(false);
      expect(boundCommand(fixture, 'G')).toBe('last-window');
      expect(boundCommand(fixture, 'S')).toContain('ops ui --popup');
      expect(options(), 'install sets no server option').toBe(optionsBefore);
      expect(fs.readFileSync(conf, 'utf8')).toBe('set -g mouse on\n');

      // The user rebinds B afterwards: removal must leave it alone.
      fixture.tmux(['bind-key', 'B', 'split-window']);
      const removed = expectJsonResult<{ unbound: string[] }>(
        await opsCli<{ unbound: string[] }>(fixture, ['hotkeys', 'remove', '--yes'])
      );
      expect(removed.unbound).toEqual(['S']);
      expect(boundCommand(fixture, 'S')).toBeUndefined();
      expect(boundCommand(fixture, 'B')).toBe('split-window');
      expect(boundCommand(fixture, 'G')).toBe('last-window');
      expect(fs.readFileSync(conf, 'utf8')).toBe('set -g mouse on\n');

      // With G free, install binds the default back key.
      fixture.tmux(['unbind-key', 'G']);
      fixture.tmux(['unbind-key', 'B']);
      expectJsonResult(await opsCli(fixture, install));
      expect(notedKeys(fixture)).toEqual(expect.arrayContaining(['G|tmt ops back']));
      expect(boundCommand(fixture, 'G')).toContain('ops hotkeys invoke return');
      expect(options(), 'install sets no server option').toBe(optionsBefore);
    });
  });

  it('uses the settings Actions row for an empty room and persists explicit checklist updates without dispatch', async () => {
    await withE2EFixture(async (fixture) => {
      installSquad(fixture);
      const roomId = await initProduct(fixture);
      await fixture.attachSessionClient('e2e');
      const shell = fixture.createShellPane('checklist-board');
      const keyTrace = path.join(fixture.root, 'checklist-navigation.jsonl');
      const emptyProductRoom = (screen: string) =>
        /^[ \t]*[▸▾] product[ \t]+—[ \t]*│/m.test(screen) &&
        /[─━]{2} product [─━]+ 0 members [─━]+/m.test(screen);
      fixture.tmux(['select-window', '-t', shell.pane]);
      // ops.toml may not exist: the user lives in Core, not in this file.
      const configPath = path.join(fixture.globalDir, 'ops.toml');
      const readConfig = () => (fs.existsSync(configPath) ? fs.readFileSync(configPath) : null);
      const config = readConfig();
      const state = durableState(fixture);
      const beforeRequests = requestAttempts(fixture);
      {
        fixture.tmux([
          'send-keys',
          '-t',
          shell.pane,
          `TMT_OPS_TEST_KEY_TRACE=${quote(keyTrace)} tmt ops ui --squad product; echo CHECKLIST_BOARD_EXIT=$?`,
          'Enter',
        ]);
        await fixture.waitForCapture(emptyProductRoom, shell.pane);
        fixture.tmux(['send-keys', '-t', shell.pane, ',']);
        await fixture.waitForCapture(
          (screen) => screen.includes('Enter apply or open') && screen.includes('Actions'),
          shell.pane
        );
        const focused = menuSelection('left');
        fixture.tmux(['send-keys', '-t', shell.pane, 'End']);
        const last = focused(
          await fixture.waitForCapture(
            (screen) => /^(Actions|Panels|Squad settings: product)$/.test(focused(screen) ?? ''),
            shell.pane
          )
        );
        if (last !== 'Actions') {
          fixture.tmux([
            'send-keys',
            '-t',
            shell.pane,
            ...Array(last === 'Panels' ? 1 : 2).fill('Up'),
          ]);
          await fixture.waitForCapture((screen) => focused(screen) === 'Actions', shell.pane);
        }
        fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
        // The Actions menu opens as a layer over the ? panel.
        await fixture.waitForCapture(
          (screen) => screen.includes('Enter runs · Esc closes'),
          shell.pane
        );
        await selectRow(fixture, shell.pane, 'Checklist', menuSelection('right'));
        fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
        try {
          await fixture.waitForCapture((screen) => screen.includes('No checklist yet'), shell.pane);
        } catch (error) {
          const navigation = fs.existsSync(keyTrace)
            ? fs.readFileSync(keyTrace, 'utf8').split('\n').slice(-24).join('\n')
            : '<no key trace>';
          throw new Error(`${String(error)}\nChecklist activation key trace:\n${navigation}`, {
            cause: error,
          });
        }
        // ↓ on the empty list reaches the Filter chip; → moves to Actions.
        fixture.tmux(['send-keys', '-t', shell.pane, 'Down', 'Right', 'Enter']);
        await fixture.waitForCapture((screen) => screen.includes('Create item'), shell.pane);
        fixture.tmux(['send-keys', '-t', shell.pane, 'Down', 'Enter']);
        await fixture.waitForCapture((screen) => screen.includes('Authored fields'), shell.pane);
        fixture.tmux(['send-keys', '-l', '-t', shell.pane, 'Native board item']);
        fixture.tmux(['send-keys', '-t', shell.pane, 'End', 'Enter']);
        await fixture.waitForCapture(
          (screen) => screen.includes('Review exact update') && screen.includes('inventory Absent'),
          shell.pane
        );
        const database = path.join(fixture.globalDir, 'ops', 'ops.db');
        const read = () => storedChecklist(database, roomId);
        expect(read()).toBeUndefined();
        fixture.tmux(['send-keys', '-t', shell.pane, 'Down', 'Enter']);
        let stored: StoredChecklist | undefined;
        await fixture.waitFor(
          () => {
            stored = read();
            return stored !== undefined;
          },
          5_000,
          'checklist publication'
        );
        expect(stored?.items).toHaveLength(1);
        expect(stored?.items[0]).toMatchObject({
          title: 'Native board item',
          completion: 'open',
          archived: false,
          assignee: null,
          revision: 1,
        });
        await fixture.waitForCapture((screen) => screen.includes('acknowledged'), shell.pane);
        fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
        await fixture.waitForCapture((screen) => screen.includes('Complete'), shell.pane);
        // ↓ past the short reading reaches the actions (Back, Edit, Complete); Enter only once
        // Complete is the focused row.
        fixture.tmux(['send-keys', '-t', shell.pane, 'Down', 'Down', 'Down']);
        await fixture.waitForCapture((screen) => /›\s*Complete\b/.test(screen), shell.pane);
        fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
        await fixture.waitForCapture(
          (screen) => screen.includes('Review exact update') && screen.includes('item revision 1'),
          shell.pane
        );
        fixture.tmux(['send-keys', '-t', shell.pane, 'Down', 'Enter']);
        await fixture.waitFor(
          () => {
            const current = read();
            if (current?.items[0]?.completion !== 'complete') return false;
            stored = current;
            return true;
          },
          5_000,
          'explicit completion'
        );
        expect(stored?.items[0]?.revision).toBe(2);
        expect(stored?.inventoryRevision).toBe(1);
        expect(durableState(fixture)).toEqual(state);
        expect(requestAttempts(fixture)).toEqual(beforeRequests);
        expect(readConfig()).toEqual(config);
        await fixture.waitForCapture(
          (screen) =>
            screen.includes('✓ Completed Native board item') &&
            screen.includes('Checklist is empty') &&
            !screen.includes('○ Native board item'),
          shell.pane
        );
        // Esc closes only the Checklist; the ? panel it was opened from shows again on Actions.
        fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
        await fixture.waitForCapture(
          (screen) =>
            !screen.includes('┌ Checklist') &&
            screen.includes('Enter apply or open') &&
            /›\s*Actions\b/.test(screen),
          shell.pane
        );
        fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
        await fixture.waitForCapture(
          (screen) =>
            !screen.includes('Enter apply or open') &&
            screen.includes('Checklist · 0 todo') &&
            emptyProductRoom(screen),
          shell.pane
        );
        fixture.tmux(['send-keys', '-t', shell.pane, 'q']);
        await fixture.waitForCapture(
          (screen) => screen.includes('CHECKLIST_BOARD_EXIT=0'),
          shell.pane
        );
      }
    });
  });

  it('publishes Checklist completion to its chip and member row', async () => {
    await withE2EFixture(async (fixture) => {
      const { roomId } = await squadWithRoster(fixture);
      const item = randomUUID();
      const created = expectJsonResult(
        await squadCli<{ current: { member: { id: string } } }>(fixture, [
          'checklist',
          'create',
          '--room',
          roomId,
          '--member',
          'auth-fix',
          '--item',
          item,
          '--expect-inventory',
          'absent',
          'Finish the causal Checklist check',
        ])
      );
      const database = path.join(fixture.globalDir, 'ops', 'ops.db');
      const read = () => storedChecklist(database, `${roomId}/${created.current.member.id}`);
      let initial: StoredChecklist | undefined;
      await fixture.waitFor(
        () => {
          initial = read();
          return initial !== undefined;
        },
        5_000,
        'created member Checklist available'
      );
      expect(initial?.items[0]).toMatchObject({ id: item, completion: 'open', revision: 1 });
      const beforeRequests = requestAttempts(fixture);
      await fixture.attachSessionClient('e2e');
      const shell = fixture.createShellPane('checklist-count-board');
      fixture.tmux(['select-window', '-t', shell.pane]);
      fixture.tmux([
        'send-keys',
        '-t',
        shell.pane,
        'tmt ops ui --squad product; echo CHECKLIST_COUNT_BOARD_EXIT=$?',
        'Enter',
      ]);
      const memberRow = (screen: string) =>
        screen
          .split('\n')
          .find((line) => /^[ \t]*[├└][^│\n]*auth-fix\b/.test(line))
          ?.split('│')[0];
      const checklistTab = (screen: string) =>
        screen.match(
          /\bT[ \t]+Talk[ \t]+M[ \t]+Measure[ \t]+\^L[ \t]+(Checklist(?: [0-9]+)?)[ \t]*$/m
        )?.[1];
      await fixture.waitForCapture(
        (screen) => screen.includes('OPS / UI') && screen.includes('Scope: product'),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, '1']);
      await fixture.waitForCapture((screen) => /\/[ \t]+Search/.test(screen), shell.pane);
      fixture.tmux(['send-keys', '-t', shell.pane, '/', 'auth-fix', 'Enter']);
      await fixture.waitForCapture(
        (screen) => /\/[ \t]+auth-fix[ \t]+1 of 1[ \t]+×/.test(screen),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, 'End']);
      await fixture.waitForCapture(
        (screen) =>
          memberRow(screen)?.includes('· 1 todo') === true &&
          checklistTab(screen) === 'Checklist 1' &&
          !screen.includes('1 todo · 0 done'),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, 'C-l']);
      await fixture.waitForCapture(
        (screen) =>
          screen.includes('Todo · 1') &&
          screen.includes('Done · 0') &&
          screen.includes('Finish the causal Checklist check'),
        shell.pane
      );
      expectJsonResult(
        await squadCli(fixture, [
          'checklist',
          'complete',
          '--room',
          roomId,
          '--member',
          'auth-fix',
          '--item',
          item,
          '--expect-revision',
          '1',
        ])
      );
      let completed: ReturnType<typeof read>;
      await fixture.waitFor(
        () => {
          const current = read();
          if (current?.items[0]?.completion !== 'complete') return false;
          completed = current;
          return true;
        },
        5_000,
        'Checklist Done publication'
      );
      expect(completed?.items[0]).toMatchObject({ id: item, completion: 'complete', revision: 2 });
      await fixture.waitForCapture(
        (screen) =>
          screen.includes('Todo · 0') &&
          screen.includes('Done · 1') &&
          screen.includes('✓ Finish the causal Checklist check') &&
          !screen.includes('○ Finish the causal Checklist check'),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
      await fixture.waitForCapture((screen) => {
        const row = memberRow(screen);
        return (
          row !== undefined &&
          !row.includes('todo') &&
          checklistTab(screen) === 'Checklist' &&
          !screen.includes('0 todo · 1 done')
        );
      }, shell.pane);
      expect(requestAttempts(fixture)).toEqual(beforeRequests);
      fixture.tmux(['send-keys', '-t', shell.pane, 'q']);
      await fixture.waitForCapture(
        (screen) => screen.includes('CHECKLIST_COUNT_BOARD_EXIT=0'),
        shell.pane
      );
    });
  });

  it('asks the terminal for the mouse again after a resize or a closed overlay, so the wheel stays with the board', async () => {
    await withE2EFixture(async (fixture) => {
      installSquad(fixture);
      expectJsonResult(await fixture.runJsonCli(['identity', 'create', 'Ben']));
      const config = path.join(fixture.globalDir, 'ops.toml');
      fs.appendFileSync(config, '\n[board]\nrefresh = "off"\n');
      await fixture.attachSessionClient('e2e');
      const shell = fixture.createShellPane('wheel-board');
      fixture.tmux(['select-window', '-t', shell.pane]);
      fixture.tmux([
        'send-keys',
        '-t',
        shell.pane,
        'tmt ops ui; echo WHEEL_BOARD_EXIT=$?',
        'Enter',
      ]);
      await fixture.waitForCapture(
        (screen) => screen.includes('OPS / UI') && screen.includes('SQUAD / AGENT'),
        shell.pane
      );

      // tmux sends the wheel to the pane only while the pane asks for mouse reports
      // (`mouse_any_flag`); without them its default binding enters copy-mode.
      const reports = () =>
        fixture
          .tmux([
            'display-message',
            '-p',
            '-t',
            shell.pane,
            '#{mouse_any_flag}#{mouse_sgr_flag}#{pane_in_mode}',
          ])
          .trim();
      const dropRequest = () => {
        // What a nested client, a multiplexer or an emulator reset does to the request.
        const tty = fixture.tmux(['display-message', '-p', '-t', shell.pane, '#{pane_tty}']).trim();
        fs.writeFileSync(tty, '\u001b[?1000l\u001b[?1002l\u001b[?1003l\u001b[?1015l\u001b[?1006l');
      };
      await fixture.waitFor(() => reports() === '110', 5_000, 'board asked for mouse reports');

      dropRequest();
      await fixture.waitFor(() => reports() === '000', 2_000, 'request dropped');
      fixture.tmux(['resize-window', '-t', shell.pane, '-x', '90', '-y', '24']);
      await fixture.waitFor(() => reports() === '110', 5_000, 'mouse asked again after resize');

      dropRequest();
      await fixture.waitFor(() => reports() === '000', 2_000, 'request dropped again');
      fixture.tmux(['send-keys', '-t', shell.pane, '?']);
      await fixture.waitForCapture((screen) => screen.includes('help'), shell.pane);
      expect(reports(), 'an open overlay does not ask').toBe('000');
      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
      await fixture.waitFor(() => reports() === '110', 5_000, 'mouse asked again after overlay');

      // Keep periodic repair out of the resize and overlay checks. Now enable
      // the shortest supported refresh and wait for its snapshot to reach the
      // board. The new room is the visible evidence that this refresh applied.
      fixture.tmux(['resize-window', '-t', shell.pane, '-y', '38']);
      fs.writeFileSync(
        config,
        fs.readFileSync(config, 'utf8').replace('refresh = "off"', 'refresh = "1s"')
      );
      expectJsonResult(await squadCli(fixture, ['init', 'mouse-refresh-probe']));
      fixture.tmux(['send-keys', '-t', shell.pane, 'C-r']);
      await fixture.waitForCapture(
        (screen) => /[▸▾] mouse-refresh-probe\b/.test(screen),
        shell.pane
      );

      // No input, resize or overlay transition follows this reset.
      dropRequest();
      await fixture.waitFor(() => reports() === '000', 2_000, 'request dropped on an idle board');
      await fixture.waitFor(() => reports() === '110', 10_000, 'mouse asked again by the refresh');

      fixture.tmux(['send-keys', '-t', shell.pane, 'q']);
      await fixture.waitForCapture((screen) => screen.includes('WHEEL_BOARD_EXIT=0'), shell.pane);
    });
  });

  // tmux `paste-buffer` sends CR line breaks, as xterm-style terminals do, unless `-r` keeps LF.
  it.each([
    ['LF', '\n', ['-r']],
    ['CR', '\r', []],
  ] as const)(
    'folds a long %s-separated bracketed paste in Talk to one chip and delivers every line',
    async (_name, separator, flags) => {
      await withE2EFixture(async (fixture) => {
        await squadWithMember(fixture);
        await fixture.attachSessionClient('e2e');
        const shell = fixture.createShellPane('paste-board');
        fixture.tmux(['select-window', '-t', shell.pane]);
        fixture.tmux([
          'send-keys',
          '-t',
          shell.pane,
          'tmt ops ui --squad product; echo PASTE_BOARD_EXIT=$?',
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

        // `paste-buffer -p` brackets the text only while the board asks for bracketed paste.
        const lines = Array.from({ length: 12 }, (_, index) => `pasted line ${index + 1}`);
        fixture.tmux(['set-buffer', '-b', 'talk-paste', '--', lines.join('\n')]);
        fixture.tmux(['paste-buffer', '-p', ...flags, '-d', '-b', 'talk-paste', '-t', shell.pane]);
        await fixture.waitForCapture(
          (screen) => screen.includes('⧉ Pasted · 12 lines'),
          shell.pane
        );
        expect(
          fixture.capture(100, shell.pane),
          'the folded lines stay out of the draft'
        ).not.toContain('pasted line 7');

        fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
        await fixture.waitForCapture((screen) => screen.includes('auth-fix: '), shell.pane);
        await fixture.waitFor(
          () =>
            requestAttempts(fixture).some((attempt) =>
              // A message keeps the pasted bytes exactly, CR included (#7446).
              attempt.message_text?.includes(lines.join(separator))
            ),
          10_000,
          'the stored message carries every pasted line'
        );

        fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
        fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
        await fixture.waitForCapture((screen) => !screen.includes('Esc clear filter'), shell.pane);
        fixture.tmux(['send-keys', '-t', shell.pane, 'q']);
        await fixture.waitForCapture((screen) => screen.includes('PASTE_BOARD_EXIT=0'), shell.pane);
      });
    }
  );

  it.each([
    ['LF', ['-r']],
    ['CR', []],
  ] as const)(
    'runs a pasted %s-separated full-width shell script from Talk in the member directory and sends its output',
    async (_name, flags) => {
      await withE2EFixture(async (fixture) => {
        const member = await squadWithMember(fixture);
        await fixture.attachSessionClient('e2e');
        const shell = fixture.createShellPane('shell-paste-board');
        fixture.tmux(['select-window', '-t', shell.pane]);
        fixture.tmux([
          'send-keys',
          '-t',
          shell.pane,
          'tmt ops ui --squad product; echo SHELL_PASTE_EXIT=$?',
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

        const directory = fs.realpathSync(
          fixture.tmux(['display-message', '-p', '-t', member, '#{pane_current_path}']).trim()
        );
        // A Talk shell paste edits the script without a fold, full-width marker included.
        const script = ['！ echo shell-paste-one', 'pwd -P', 'echo shell-paste-two'];
        fixture.tmux(['set-buffer', '-b', 'shell-paste', '--', script.join('\n')]);
        // A script's CR line breaks are LF once pasted (#7446).
        fixture.tmux(['paste-buffer', '-p', ...flags, '-d', '-b', 'shell-paste', '-t', shell.pane]);
        await fixture.waitForCapture(
          (screen) => screen.includes('echo shell-paste-two'),
          shell.pane
        );
        expect(fixture.capture(100, shell.pane), 'a script paste is not folded').not.toContain(
          '⧉ Pasted'
        );

        // A public ！ run sends its result to the member: the stored message is the record.
        fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
        const output = `shell-paste-one\n${directory}\nshell-paste-two`;
        await fixture.waitFor(
          () => requestAttempts(fixture).some((attempt) => attempt.message_text?.includes(output)),
          30_000,
          'the run result reached auth-fix with the member directory'
        );

        fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
        fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
        await fixture.waitForCapture((screen) => !screen.includes('Esc clear filter'), shell.pane);
        fixture.tmux(['send-keys', '-t', shell.pane, 'q']);
        await fixture.waitForCapture((screen) => screen.includes('SHELL_PASTE_EXIT=0'), shell.pane);
      });
    }
  );

  it('runs a command pasted into the Run form and keeps its result', async () => {
    await withE2EFixture(async (fixture) => {
      const member = await squadWithMember(fixture);
      await fixture.attachSessionClient('e2e');
      const shell = fixture.createShellPane('run-form-board');
      fixture.tmux(['select-window', '-t', shell.pane]);
      fixture.tmux([
        'send-keys',
        '-t',
        shell.pane,
        'tmt ops ui --squad product; echo RUN_FORM_EXIT=$?',
        'Enter',
      ]);
      await fixture.waitForCapture(
        (screen) => screen.includes('OPS / UI') && screen.includes('Scope: product'),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, '1']);
      await searchMember(fixture, shell.pane, 'auth-fix');
      fixture.tmux(['send-keys', '-t', shell.pane, '!']);
      // Run is live only once Core has resolved the member's directory (terminal.command.target).
      await fixture.waitForCapture(
        (screen) => screen.includes('Run command') && /In +auth-fix · \//.test(screen),
        shell.pane
      );

      // A bracketed paste fills the form as typing does (#7444).
      fixture.tmux(['set-buffer', '-b', 'run-form', '--', 'echo run-form-ok']);
      fixture.tmux(['paste-buffer', '-p', '-r', '-d', '-b', 'run-form', '-t', shell.pane]);
      await fixture.waitForCapture((screen) => screen.includes('echo run-form-ok'), shell.pane);
      fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
      await fixture.waitForCapture((screen) => screen.includes('exited 0'), shell.pane);
      fixture.tmux(['send-keys', '-t', shell.pane, 'K']);

      // The kept result is the record: command, the member directory, status and output.
      const directory = fixture
        .tmux(['display-message', '-p', '-t', member, '#{pane_current_path}'])
        .trim();
      type Kept = { command: string; cwd: string; exit_code: number | null; stdout: Buffer };
      const kept = () => {
        const database = new Database(path.join(fixture.globalDir, 'tmt.db'), { readonly: true });
        try {
          return database
            .prepare('SELECT command, cwd, exit_code, stdout FROM saved_terminals')
            .all() as Kept[];
        } finally {
          database.close();
        }
      };
      await fixture.waitFor(() => kept().length > 0, 10_000, 'the result was kept');
      const [row] = kept();
      expect({ ...row, stdout: row.stdout.toString('utf8') }).toEqual({
        command: 'echo run-form-ok',
        cwd: directory,
        exit_code: 0,
        stdout: 'run-form-ok\n',
      });

      // Ctrl-C quits from the open result as from anywhere on the board.
      fixture.tmux(['send-keys', '-t', shell.pane, 'C-c']);
      await fixture.waitForCapture((screen) => screen.includes('RUN_FORM_EXIT=0'), shell.pane);
    });
  });

  it('restores the terminal when the board quits with q, or with Ctrl-C over help', async () => {
    await withE2EFixture(async (fixture) => {
      installSquad(fixture);
      expectJsonResult(await fixture.runJsonCli(['identity', 'create', 'Ben']));
      fs.appendFileSync(path.join(fixture.globalDir, 'ops.toml'), '\n[board]\nrefresh = "off"\n');
      await fixture.attachSessionClient('e2e');
      const table = () =>
        execFileSync('ps', ['-A', '-o', 'pid=,ppid=,stat='], { encoding: 'utf8' })
          .split('\n')
          .map((row) => row.trim().split(/\s+/))
          .filter((row) => row.length >= 3)
          .map(([pid, ppid, stat]) => ({ pid: Number(pid), ppid: Number(ppid), stat }));
      // Every process below the pane's shell while the board runs is the board's.
      const descendants = (root: number) => {
        const rows = table();
        const owned: number[] = [];
        const queue = [root];
        while (queue.length) {
          const parent = queue.shift()!;
          for (const row of rows.filter((candidate) => candidate.ppid === parent)) {
            owned.push(row.pid);
            queue.push(row.pid);
          }
        }
        return owned;
      };
      // As in ops.test.ts (#7426): a defunct pid has exited; an unreadable answer is no evidence.
      const exited = (pid: number) => {
        if (processState(pid) === 'absent') return true;
        return table().some((row) => row.pid === pid && row.stat.startsWith('Z'));
      };
      for (const [name, keys] of [
        ['quit-q', ['q']],
        ['quit-ctrl-c', ['?', 'C-c']],
      ] as const) {
        const shell = fixture.createShellPane(name);
        fixture.tmux(['select-window', '-t', shell.pane]);
        fixture.tmux(['send-keys', '-t', shell.pane, 'tmt ops ui; echo QUIT_EXIT=$?', 'Enter']);
        await fixture.waitForCapture(
          (screen) => screen.includes('OPS / UI') && screen.includes('SQUAD / AGENT'),
          shell.pane
        );
        const modes = () =>
          fixture
            .tmux(['display-message', '-p', '-t', shell.pane, '#{alternate_on}#{cursor_flag}'])
            .trim();
        await fixture.waitFor(() => modes() === '10', 5_000, `${name}: board screen on`);
        const owned = descendants(shell.pid);
        expect(owned.length, `${name}: the board runs below the shell`).toBeGreaterThan(0);

        for (const key of keys) {
          if (key === 'C-c') {
            await fixture.waitForCapture(
              (screen) => screen.includes('effective scoped bindings'),
              shell.pane
            );
          }
          fixture.tmux(['send-keys', '-t', shell.pane, key]);
        }
        await fixture.waitForCapture((screen) => screen.includes('QUIT_EXIT=0'), shell.pane);
        expect(modes(), `${name}: alternate screen off and cursor shown`).toBe('01');
        await fixture.waitFor(
          () => owned.every(exited),
          30_000,
          `${name}: board processes gone: ${owned.filter((pid) => !exited(pid)).join(' ')}`
        );
      }
    });
  });

  it('frames a built-in host member: typed lines and the board size reach it, and Ctrl-G returns', async () => {
    await withE2EFixture(async (fixture) => {
      installSquad(fixture);
      expectJsonResult(await fixture.runJsonCli(['identity', 'create', 'Ben']));
      const keyTrace = path.join(fixture.root, 'pty-board-navigation.jsonl');
      const out = path.join(fixture.root, 'pty-member.out');
      const pidFile = path.join(fixture.root, 'pty-member.pid');
      // The member records what reached it, and its terminal size on request.
      const program = [
        `printf '%s\\n' "$$" > ${quote(pidFile)}`,
        "printf 'pty-ready\\n'",
        'while IFS= read -r line; do',
        `  case "$line" in size) printf 'size %s\\n' "$(stty size)" >> ${quote(out)};;`,
        `  *) printf '%s\\n' "$line" >> ${quote(out)}; printf 'got:%s\\n' "$line";; esac`,
        'done',
      ].join('\n');
      const launched = await fixture.runCli([
        'run',
        '--host',
        'pty',
        '--no-channel',
        '--save',
        '--',
        'worker',
        '/bin/sh',
        '-c',
        program,
      ]);
      expect(launched.code, `${launched.stdout}${launched.stderr}`).toBe(0);
      await fixture.waitFor(() => fs.existsSync(pidFile), 10_000, 'the member program started');

      const table = () =>
        execFileSync('ps', ['-A', '-o', 'pid=,ppid=,stat=,args='], { encoding: 'utf8' })
          .split('\n')
          .map((row) => /^\s*(\d+)\s+(\d+)\s+(\S+)\s+(.*)$/.exec(row))
          .filter((match) => match !== null)
          .map((match) => ({
            pid: Number(match[1]),
            ppid: Number(match[2]),
            stat: match[3],
            args: match[4],
          }));
      // The detached supervisor is the program's nearest `__pty-serve` ancestor.
      let supervisor: number | undefined;
      for (let pid = Number(fs.readFileSync(pidFile, 'utf8')), step = 0; step < 6; step++) {
        const row = table().find((candidate) => candidate.pid === pid);
        if (!row) break;
        if (row.args.includes('__pty-serve')) {
          supervisor = row.pid;
          break;
        }
        pid = row.ppid;
      }
      const owned = supervisor === undefined ? [] : [supervisor];
      for (let index = 0; index < owned.length; index++) {
        for (const row of table()) if (row.ppid === owned[index]) owned.push(row.pid);
      }
      // As in ops.test.ts (#7426): a defunct pid has exited.
      const exited = (pid: number) =>
        processState(pid) === 'absent' ||
        table().some((row) => row.pid === pid && row.stat.startsWith('Z'));
      const lines = () => (fs.existsSync(out) ? fs.readFileSync(out, 'utf8').split('\n') : []);

      // The first failure is the one reported; ending the member must not replace it.
      let first: unknown;
      try {
        expect(supervisor, 'the member runs under its own supervisor').toBeDefined();
        await initProduct(fixture);
        expectJsonResult(await squadCli(fixture, ['add', 'worker']));
        await fixture.attachSessionClient('e2e');
        const shell = fixture.createShellPane('pty-board');
        fixture.tmux(['select-window', '-t', shell.pane]);
        fixture.tmux(['resize-window', '-t', shell.pane, '-x', '160', '-y', '40']);
        fixture.tmux([
          'send-keys',
          '-t',
          shell.pane,
          `TMT_OPS_TEST_KEY_TRACE=${quote(keyTrace)} tmt ops ui --squad product; echo PTY_BOARD_EXIT=$?`,
          'Enter',
        ]);
        await fixture.waitForCapture(
          (screen) => screen.includes('OPS / UI') && screen.includes('Scope: product'),
          shell.pane
        );
        fixture.tmux(['send-keys', '-t', shell.pane, '1']);
        await searchMember(fixture, shell.pane, 'worker');
        fixture.tmux(['send-keys', '-t', shell.pane, 'z']);
        await fixture.waitForCapture(
          (screen) => screen.includes('pty-ready') && /\S+ {2}Board\b/.test(screen),
          shell.pane
        );

        fixture.tmux(['send-keys', '-t', shell.pane, '-l', 'hello from the board']);
        fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
        await fixture.waitFor(
          () => lines().includes('hello from the board'),
          10_000,
          'the typed line reached the member'
        );
        await fixture.waitForCapture(
          (screen) => screen.includes('got:hello from the board'),
          shell.pane
        );

        // The member gets the board's room less the header row; ask again until it has.
        // The one header row and the `<key>  Board` hint match today's framed layout (terminal_tab/paint.rs).
        fixture.tmux(['resize-window', '-t', shell.pane, '-x', '100', '-y', '30']);
        // The pane is the window less tmux's status line; the member gets it less the header.
        const [paneWidth, paneHeight] = fixture
          .tmux(['display-message', '-p', '-t', shell.pane, '#{pane_width} #{pane_height}'])
          .trim()
          .split(' ')
          .map(Number);
        expect(paneWidth, 'the resized pane').toBe(100);
        const sized = `size ${paneHeight - 1} ${paneWidth}`;
        let asked = 0;
        try {
          await fixture.waitFor(
            () => {
              if (lines().includes(sized)) return true;
              if (Date.now() - asked < 500) return false;
              asked = Date.now();
              fixture.tmux(['send-keys', '-t', shell.pane, '-l', 'size']);
              fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
              return false;
            },
            10_000,
            `the member sized as ${sized}`
          );
        } catch (error) {
          throw new Error(
            `${String(error)}\nmember lines: ${lines().join(' | ')}\n${fixture.capture(40, shell.pane)}`,
            { cause: error }
          );
        }

        fixture.tmux(['send-keys', '-t', shell.pane, 'C-g']);
        await fixture.waitForCapture(
          (screen) => screen.includes('SQUAD / AGENT') && !screen.includes('pty-ready'),
          shell.pane
        );
        expect(owned.filter(exited), 'returning to the board leaves the member running').toEqual(
          []
        );
        fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
        await fixture.waitForCapture((screen) => !screen.includes('Esc clear filter'), shell.pane);
        fixture.tmux(['send-keys', '-t', shell.pane, 'q']);
        await fixture.waitForCapture((screen) => screen.includes('PTY_BOARD_EXIT=0'), shell.pane);
      } catch (error) {
        first = error;
      }
      // The member is outside the tmux world, so this case ends it as a user would. Without a
      // supervisor the assertion above already failed, and nothing here may hide it.
      if (supervisor !== undefined) {
        try {
          // The fixture program ends, as an agent's would; then `tmt rm` removes the member
          // (a saved member needs --force) and closes the terminal its supervisor kept
          // (host/pty.rs close_removed).
          const program = Number(fs.readFileSync(pidFile, 'utf8'));
          const worker = durableIdentity(fixture, 'worker');
          if (table().some((row) => row.pid === program && row.ppid !== 1)) {
            process.kill(program, 'SIGTERM');
          }
          // The launcher commits EndLaunch after it reaps the shell. Removing
          // against the earlier binding can conflict with that final write.
          await fixture.waitFor(
            () =>
              exited(program) &&
              durableState(fixture).bindings.some(
                (row) =>
                  row.identity_id === worker.id &&
                  row.runtime_pid === program &&
                  row.runtime_state === 'ended'
              ),
            10_000,
            'the member program exited and its binding ended'
          );
          const removed = await fixture.runCli(['rm', 'worker', '--force', '--json']);
          const answer = `${removed.code} ${removed.stdout}${removed.stderr}`;
          expect(removed.code, answer).toBe(0);
          await fixture.waitFor(
            () => owned.every(exited),
            10_000,
            `member processes gone after tmt rm (${answer}): ${owned.filter((pid) => !exited(pid)).join(' ')}`
          );
          const directory = path.join(fixture.globalDir, 'pty');
          const left = (fs.existsSync(directory) ? fs.readdirSync(directory) : []).filter(
            (name) => name.endsWith('.sock') || name.endsWith('.lock')
          );
          expect(left, 'the supervisor removed its socket and lock').toEqual([]);
        } catch (error) {
          first ??= error;
          const row = table().find((candidate) => candidate.pid === supervisor);
          if (row?.args.includes('__pty-serve')) process.kill(row.pid, 'SIGTERM');
        }
      }
      if (first !== undefined) {
        const navigation = fs.existsSync(keyTrace)
          ? fs.readFileSync(keyTrace, 'utf8').trim().split('\n').slice(-48).join('\n')
          : '(no key trace)';
        throw new Error(`${String(first)}\nTMT_OPS_TEST_KEY_TRACE:\n${navigation}`, {
          cause: first,
        });
      }
    });
  });

  it('sends Talk to the member chosen by arrow keys and by a mouse click', async () => {
    await withE2EFixture(async (fixture) => {
      await squadWithRoster(fixture, 'cat', ['docs-fix']);
      await fixture.attachSessionClient('e2e');
      const shell = fixture.createShellPane('pick-board');
      fixture.tmux(['select-window', '-t', shell.pane]);
      fixture.tmux([
        'send-keys',
        '-t',
        shell.pane,
        'tmt ops ui --squad product; echo PICK_BOARD_EXIT=$?',
        'Enter',
      ]);
      await fixture.waitForCapture(
        (screen) => screen.includes('OPS / UI') && screen.includes('Scope: product'),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, '1']);
      // The squad starts collapsed; a filter matching both members shows their rows,
      // tree lines `├ auth-fix` and `└ docs-fix`, and End selects the last.
      await searchMember(fixture, shell.pane, 'fix');
      const agentRow = (name: string) => new RegExp(`^[ \\t]*[├└] ${name}\\b`, 'm');
      await fixture.waitForCapture(
        (screen) =>
          agentRow('auth-fix').test(screen) &&
          agentRow('docs-fix').test(screen) &&
          screen.includes('⏎ to message docs-fix'),
        shell.pane
      );

      // Each request is one Core record; its attempts share the recipient and text.
      const sent = () => {
        const requests = new Map<string, { recipient: string; text: string }>();
        for (const attempt of requestAttempts(fixture)) {
          requests.set(attempt.request_id, {
            recipient: String(attempt.recipient_identity_id),
            text: attempt.message_text ?? '',
          });
        }
        return [...requests.values()];
      };
      const talk = async (name: string, text: string) => {
        await fixture.waitForCapture(
          (screen) => screen.includes(`⏎ to message ${name}`),
          shell.pane
        );
        fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
        fixture.tmux(['send-keys', '-t', shell.pane, '-l', text]);
        const typed = await fixture.waitForCapture((screen) => screen.includes(text), shell.pane);
        // The completion notice awaited below must be new: it is absent before Enter.
        expect(typed, `no ${name} notice before the send`).not.toContain(`${name}: `);
        fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
        try {
          await fixture.waitFor(
            () => sent().some((request) => request.text.includes(text)),
            10_000,
            `the message to ${name} was stored`
          );
        } catch (error) {
          const evidence = `\nStored: ${JSON.stringify(sent())}\n${fixture.capture(100, shell.pane)}`;
          throw new Error(`${(error as Error).message}${evidence}`, { cause: error });
        }
        // The send job ends with its `name: state` notice (outgoing.rs); until then the
        // board refuses another send, so the next pick waits for it.
        await fixture.waitForCapture((screen) => screen.includes(`${name}: `), shell.pane);
        // Leave the emptied draft for the list.
        fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
        await fixture.waitForCapture(
          (screen) => screen.includes(`⏎ to message ${name}`),
          shell.pane
        );
      };

      // An arrow key moves the selection from docs-fix to auth-fix.
      fixture.tmux(['send-keys', '-t', shell.pane, 'Up']);
      await talk('auth-fix', 'picked by arrow keys');

      // A left click on the docs-fix row selects it, as the drag cases send it.
      const rows = fixture.tmux(['capture-pane', '-p', '-t', shell.pane]).split('\n');
      const y = rows.findIndex((row) => agentRow('docs-fix').test(row));
      expect(y, `docs-fix row on screen:\n${rows.join('\n')}`).toBeGreaterThanOrEqual(0);
      const x = [...rows[y]!.slice(0, rows[y]!.indexOf('docs-fix'))].length;
      for (const final of ['M', 'm']) {
        fixture.tmux(['send-keys', '-t', shell.pane, '-l', `\u001b[<0;${x + 1};${y + 1}${final}`]);
      }
      await talk('docs-fix', 'picked by a mouse click');

      // Each member received its own message and nothing else.
      const to = (name: string) =>
        sent()
          .filter((request) => request.recipient === String(durableIdentity(fixture, name).id))
          .map((request) => request.text);
      expect(sent(), 'exactly two requests').toHaveLength(2);
      expect(to('auth-fix')).toEqual([expect.stringContaining('picked by arrow keys')]);
      expect(to('docs-fix')).toEqual([expect.stringContaining('picked by a mouse click')]);

      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
      await fixture.waitForCapture((screen) => !screen.includes('Esc clear filter'), shell.pane);
      fixture.tmux(['send-keys', '-t', shell.pane, 'q']);
      await fixture.waitForCapture((screen) => screen.includes('PICK_BOARD_EXIT=0'), shell.pane);
    });
  });

  it('keeps a Talk draft across a resize and delivers it exactly', async () => {
    await withE2EFixture(async (fixture) => {
      await squadWithMember(fixture);
      await fixture.attachSessionClient('e2e');
      const shell = fixture.createShellPane('resize-board');
      fixture.tmux(['select-window', '-t', shell.pane]);
      fixture.tmux([
        'send-keys',
        '-t',
        shell.pane,
        'tmt ops ui --squad product; echo RESIZE_BOARD_EXIT=$?',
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
      const draft = 'kept across a resize';
      fixture.tmux(['send-keys', '-t', shell.pane, '-l', draft]);
      await fixture.waitForCapture((screen) => screen.includes(draft), shell.pane);

      // Narrow, then wide: each size reaches the pane and the board repaints the draft.
      const size = () =>
        fixture
          .tmux(['display-message', '-p', '-t', shell.pane, '#{pane_width}x#{pane_height}'])
          .trim();
      for (const [width, height] of [
        [60, 20],
        [160, 40],
      ] as const) {
        fixture.tmux([
          'resize-window',
          '-t',
          shell.pane,
          '-x',
          String(width),
          '-y',
          String(height),
        ]);
        await fixture.waitFor(
          () => size().startsWith(`${width}x`),
          5_000,
          `the pane is ${width} wide`
        );
        await fixture.waitForCapture((screen) => screen.includes(draft), shell.pane);
      }

      fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
      await fixture.waitFor(
        () => requestAttempts(fixture).some((attempt) => attempt.message_text?.includes(draft)),
        10_000,
        'the draft was stored'
      );
      // The board still answers a key at the new size: Esc leaves the emptied draft.
      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
      await fixture.waitForCapture(
        (screen) => screen.includes('⏎ to message auth-fix'),
        shell.pane
      );

      const requests = new Map(
        requestAttempts(fixture).map((attempt) => [attempt.request_id, attempt.message_text ?? ''])
      );
      expect(requests.size, 'exactly one stored request').toBe(1);
      const [text] = [...requests.values()];
      expect(text.split(draft), 'the draft once, whole').toHaveLength(2);

      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
      await fixture.waitForCapture((screen) => !screen.includes('Esc clear filter'), shell.pane);
      fixture.tmux(['send-keys', '-t', shell.pane, 'q']);
      await fixture.waitForCapture((screen) => screen.includes('RESIZE_BOARD_EXIT=0'), shell.pane);
    });
  });

  it('opens help over a kept Talk draft, keeps its keys from the board, and sends the draft after Esc', async () => {
    await withE2EFixture(async (fixture) => {
      await squadWithMember(fixture);
      await fixture.attachSessionClient('e2e');
      const shell = fixture.createShellPane('help-board');
      fixture.tmux(['select-window', '-t', shell.pane]);
      fixture.tmux([
        'send-keys',
        '-t',
        shell.pane,
        'tmt ops ui --squad product; echo HELP_BOARD_EXIT=$?',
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
      const draft = 'kept under help';
      fixture.tmux(['send-keys', '-t', shell.pane, '-l', draft]);
      await fixture.waitForCapture((screen) => screen.includes(draft), shell.pane);

      // Esc leaves the composer and keeps the draft; `?` is then a board key, not text.
      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
      await fixture.waitForCapture(
        (screen) => screen.includes('Esc clear filter') && screen.includes(draft),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, '?']);
      // The help caption reads `1–27 of 117 · 90 more ↓`.
      const range = (screen: string) => /(\d+)–\d+ of \d+/.exec(screen)?.[1];
      let shown = await fixture.waitForCapture(
        (screen) => screen.includes('effective scoped bindings') && range(screen) !== undefined,
        shell.pane
      );

      // Reading keys scroll Help only. Enter would run a settings row and q, ? and Esc
      // close Help (help.rs), so none of them is a probe here.
      for (const key of ['Down', 'j', 'k']) {
        const before = range(shown);
        fixture.tmux(['send-keys', '-t', shell.pane, key]);
        shown = await fixture.waitForCapture(
          (screen) => range(screen) !== undefined && range(screen) !== before,
          shell.pane
        );
        expect(shown, `${key}: Help is still open`).toContain('effective scoped bindings');
      }
      expect(requestAttempts(fixture), 'nothing was sent from Help').toEqual([]);

      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
      await fixture.waitForCapture(
        (screen) => !screen.includes('effective scoped bindings') && screen.includes(draft),
        shell.pane
      );
      // Enter reopens the kept draft; the next Enter sends it.
      fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
      fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
      await fixture.waitFor(
        () => requestAttempts(fixture).some((attempt) => attempt.message_text?.includes(draft)),
        10_000,
        'the kept draft was stored'
      );
      const requests = new Map(
        requestAttempts(fixture).map((attempt) => [attempt.request_id, attempt.message_text ?? ''])
      );
      expect(requests.size, 'exactly one stored request').toBe(1);
      expect([...requests.values()][0]!.split(draft), 'the draft once, whole').toHaveLength(2);

      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
      await fixture.waitForCapture((screen) => !screen.includes('Esc clear filter'), shell.pane);
      fixture.tmux(['send-keys', '-t', shell.pane, 'q']);
      await fixture.waitForCapture((screen) => screen.includes('HELP_BOARD_EXIT=0'), shell.pane);
    });
  });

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
          (screen) => screen.includes('Todo · 0') && screen.includes('Ask chat-worker to update'),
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

  it('shows the selected agent live screen, with its colours, and stops reading when left (#3536)', async () => {
    await withE2EFixture(async (fixture) => {
      // The agent pane prints a coloured line, then a counter that changes every second.
      const member = await squadWithMember(
        fixture,
        `sh -c 'printf "\\033[31mred words\\033[0m plain\\n"; i=0; while true; do i=$((i+1)); echo "tick $i"; sleep 1; done'`
      );
      await fixture.attachSessionClient('e2e');
      const shell = fixture.createShellPane('screen-board');
      fixture.tmux(['select-window', '-t', shell.pane]);
      fixture.tmux([
        'send-keys',
        '-t',
        shell.pane,
        'tmt ops ui --squad product; echo SCREEN_BOARD_EXIT=$?',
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
      const screen = () => fixture.tmux(['capture-pane', '-p', '-t', shell.pane]);
      const colored = () => fixture.tmux(['capture-pane', '-p', '-e', '-t', shell.pane]);

      // Off by default: the chat, not the pane.
      expect(screen()).not.toContain('red words');

      // l on the Talk pane shows the live screen.
      fixture.tmux(['send-keys', '-t', shell.pane, 'Tab']);
      fixture.tmux(['send-keys', '-t', shell.pane, '-l', 'v']);
      await fixture.waitForCapture((current) => current.includes('Live screen'), shell.pane);
      await fixture.waitFor(
        () => screen().includes('red words plain'),
        10_000,
        `the pane screen:\n${screen()}`
      );
      // The colour survived: the word sits after a colour escape that its neighbours lack.
      const row = colored()
        .split('\n')
        .find((line) => line.includes('red words'))!;
      expect(row, row).toMatch(/\u001b\[(?:[0-9;]*;)?(?:31|38;5;1)m(?:\u001b\[[0-9;]*m)*red words/);
      expect(row).not.toMatch(/(?:31|38;5;1)m(?:\u001b\[[0-9;]*m)*[^\u001b]*plain/);

      // It follows the pane: the counter moves within a few polls.
      const tick = () => [...screen().matchAll(/tick (\d+)/g)].at(-1)?.[1];
      const first = await (async () => {
        await fixture.waitFor(() => tick() !== undefined, 10_000, `a tick:\n${screen()}`);
        return Number(tick());
      })();
      await fixture.waitFor(() => Number(tick()) > first, 10_000, `the screen moves:\n${screen()}`);

      // l again returns to the chat and the reads stop.
      fixture.tmux(['send-keys', '-t', shell.pane, '-l', 'v']);
      await fixture.waitForCapture((current) => !current.includes('Live screen'), shell.pane);
      expect(screen()).not.toContain('red words');
      void member;

      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
      fixture.tmux(['send-keys', '-t', shell.pane, 'q']);
      await fixture.waitForCapture(
        (current) => current.includes('SCREEN_BOARD_EXIT=0'),
        shell.pane
      );
    });
  }, 90_000);

  it('closes a --popup board after its jump and keeps the pane board open', async () => {
    await withE2EFixture(async (fixture) => {
      const member = await squadWithMember(fixture);
      const listed = expectJsonResult<{
        identities: { name: string; pane: string | null; location?: { host: string } }[];
      }>(await fixture.runJsonCli(['ls']));
      const observed = listed.identities.find((row) => row.name === 'auth-fix');
      expect(observed?.pane).toBe(member);
      expect(observed?.location?.host).toBe('tmux');
      await fixture.attachSessionClient('e2e');
      const shell = fixture.createShellPane('board');
      fixture.tmux(['select-window', '-t', shell.pane]);
      const start = clientPlace(fixture);
      expect(start).toBe(`e2e/${shell.pane}`);

      // A named squad opens as the UUID-anchored target in Agents.
      fixture.tmux([
        'send-keys',
        '-t',
        shell.pane,
        'tmt ops ui --squad product --popup; echo BOARD_EXIT=$?',
        'Enter',
      ]);
      await fixture.waitForCapture(
        (screen) => screen.includes('Scope: product') && screen.includes('OPS / UI'),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, 'Right', 'Down']);
      await fixture.waitForCapture((screen) => screen.includes('auth-fix'), shell.pane);
      fixture.tmux(['send-keys', '-t', shell.pane, 'z']);
      await fixture.waitForCapture((screen) => screen.includes('BOARD_EXIT=0'), shell.pane);
      expect(clientPlace(fixture)).toBe(`crew/${member}`);

      // The pane form: the same jump leaves the board running.
      fixture.tmux(['switch-client', '-t', shell.pane]);
      fixture.tmux(['send-keys', '-t', shell.pane, 'clear; tmt ops ui --squad product', 'Enter']);
      await fixture.waitForCapture(
        (screen) =>
          screen.includes('Scope: product') &&
          screen.includes('OPS / UI') &&
          !screen.includes('BOARD_EXIT'),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, 'Right', 'Down']);
      await fixture.waitForCapture((screen) => screen.includes('auth-fix'), shell.pane);
      fixture.tmux(['send-keys', '-t', shell.pane, 'z']);
      await fixture.waitFor(() => clientPlace(fixture) === `crew/${member}`, 5_000, 'jumped');
      await new Promise((resolve) => setTimeout(resolve, 500));
      expect(fixture.capture(40, shell.pane)).toContain('auth-fix');
      fixture.tmux(['send-keys', '-t', shell.pane, 'q']);
      await fixture.waitForCapture((screen) => !screen.includes('MEMBER'), shell.pane);
    });
  });
  it('reloads an open board in place when its installed binary is replaced or a reload is requested', async () => {
    await withE2EFixture(async (fixture) => {
      await squadWithRoster(fixture, 'cat', ['docs-fix']);

      // UI --squad is a session scope: these launches intentionally exclude Common pool.
      // A managed-looking install: PATH link -> current -> release. Each release records
      // its launch, then runs the built board under the PATH name, as the real one is run.
      const built = fs.realpathSync(path.join(fixture.wrapperDir, 'tmt-ops'));
      const install = path.join(fixture.workspace, 'reload-install');
      const cache = path.join(fixture.workspace, 'reload-cache');
      const launches = path.join(install, 'launches.log');
      for (const release of ['one', 'two']) {
        fs.mkdirSync(path.join(install, release), { recursive: true });
        const script = path.join(install, release, 'tmt-ops');
        fs.writeFileSync(
          script,
          `#!/bin/bash\necho ${release} >> '${launches}'\nexec -a "$0" '${built}' "$@"\n`
        );
        fs.chmodSync(script, 0o755);
      }
      const install_release = (release: string): void => {
        const staged = path.join(install, 'current.new');
        fs.rmSync(staged, { force: true });
        fs.symlinkSync(release, staged);
        fs.renameSync(staged, path.join(install, 'current'));
      };
      install_release('one');
      fs.rmSync(path.join(fixture.wrapperDir, 'tmt-ops'));
      fs.symlinkSync(
        path.join(install, 'current', 'tmt-ops'),
        path.join(fixture.wrapperDir, 'tmt-ops')
      );
      const launched = (): string =>
        fs.existsSync(launches)
          ? fs.readFileSync(launches, 'utf8').trim().split('\n').join(',')
          : '';
      const screen = (pane: string): string => fixture.capture(40, pane);
      // The selected-squad preview keeps its full roster; search filters the tree rows.
      const agentRows = (text: string): string =>
        text
          .split('\n')
          .filter((line) => /^[ \t]*[├└] /.test(line))
          .join('\n');

      const shell = fixture.createShellPane('board');
      fixture.tmux(['select-window', '-t', shell.pane]);
      fixture.tmux([
        'send-keys',
        '-t',
        shell.pane,
        `export XDG_CACHE_HOME='${cache}'; tmt ops ui --squad product; echo BOARD_EXIT=$?`,
        'Enter',
      ]);
      // Registered cat panes are online, but have no provider activity observation.
      await fixture.waitForCapture(
        (screen) =>
          screen.includes('OPS / UI') &&
          screen.includes('1 squad · 2 agents') &&
          /^[ \t]*[▸▾] product[ \t]+! ![ \t]/m.test(screen) &&
          screen.includes('2 members'),
        shell.pane
      );
      fixture.tmux(['send-keys', '-t', shell.pane, 'Right']);
      await fixture.waitFor(
        () => {
          const rows = agentRows(screen(shell.pane));
          return rows.includes('auth-fix') && rows.includes('docs-fix');
        },
        10_000,
        'both members on the board'
      );
      // A filter is the place the reload must bring back.
      fixture.tmux(['send-keys', '-t', shell.pane, '/', 'docs', 'Enter']);
      await fixture.waitFor(
        () => {
          const rows = agentRows(screen(shell.pane));
          return rows.includes('docs-fix') && !rows.includes('auth-fix');
        },
        10_000,
        'filtered board'
      );
      expect(launched()).toBe('one');

      // The installed binary is replaced: the idle board restarts itself in its pane.
      install_release('two');
      await fixture.waitFor(() => launched() === 'one,two', 15_000, 'second release launched');
      await fixture.waitFor(
        () => {
          const now = screen(shell.pane);
          const rows = agentRows(now);
          return (
            now.includes('Board reloaded · tmt-ops') &&
            rows.includes('docs-fix') &&
            !rows.includes('auth-fix')
          );
        },
        15_000,
        'the reloaded board keeps its filter'
      );
      expect(screen(shell.pane)).not.toContain('BOARD_EXIT');

      // A search being typed defers the reload; finishing it lets the reload through.
      fixture.tmux(['send-keys', '-t', shell.pane, '/']);
      install_release('one');
      await fixture.waitForCapture((current) => current.includes('reload waiting'), shell.pane);
      expect(launched()).toBe('one,two');
      fixture.tmux(['send-keys', '-t', shell.pane, 'Enter']);
      await fixture.waitFor(() => launched() === 'one,two,one', 15_000, 'reload after the search');

      // One command asks every open board; boards started after it are unaffected.
      await fixture.waitFor(
        () => screen(shell.pane).includes('Board reloaded · tmt-ops'),
        15_000,
        'board back after the replacement'
      );
      const asker = fixture.createShellPane('ask');
      fixture.tmux([
        'send-keys',
        '-t',
        asker.pane,
        `XDG_CACHE_HOME='${cache}' tmt ops ui --reload-all; echo ASK_EXIT=$?`,
        'Enter',
      ]);
      await fixture.waitForCapture((text) => text.includes('ASK_EXIT=0'), asker.pane);
      await fixture.waitFor(() => launched() === 'one,two,one,one', 15_000, 'reload on request');
      await fixture.waitFor(
        () => {
          const rows = agentRows(screen(shell.pane));
          return rows.includes('docs-fix') && !rows.includes('auth-fix');
        },
        15_000,
        'the filter survives every reload'
      );
      expect(screen(shell.pane)).toContain('Scope: product');
      // Escape first clears the retained search, then the argv scope. The
      // scope is ephemeral session state, independent of the reapplied filter.
      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
      await fixture.waitFor(
        () => {
          const now = screen(shell.pane);
          const rows = agentRows(now);
          return (
            now.includes('Scope: product') && rows.includes('docs-fix') && rows.includes('auth-fix')
          );
        },
        5_000,
        'search clears before scope'
      );
      fixture.tmux(['send-keys', '-t', shell.pane, 'Escape']);
      await fixture.waitFor(
        () => !screen(shell.pane).includes('Scope:') && screen(shell.pane).includes('Common pool'),
        5_000,
        'explicit scope clear'
      );
      fixture.tmux(['send-keys', '-t', shell.pane, '/', 'docs', 'Enter']);
      await fixture.waitFor(
        () => {
          const now = screen(shell.pane);
          const rows = agentRows(now);
          return !now.includes('Scope:') && rows.includes('docs-fix') && !rows.includes('auth-fix');
        },
        5_000,
        'independent filter reapplied after scope clear'
      );
      fixture.tmux(['send-keys', '-t', shell.pane, 'q']);
      await fixture.waitForCapture((text) => text.includes('BOARD_EXIT=0'), shell.pane);
    });
  }, 120_000);
});
