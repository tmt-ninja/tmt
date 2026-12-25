import fs from 'node:fs';
import path from 'node:path';
import { expect } from 'vite-plus/test';
import { resolveCliExecutables } from '../support/cli-executable.mjs';
import { expectJsonResult } from './cli-assertions.js';
import { installBoardClipboard, seedCompletedOpsKeySetup } from '../support/ops-state.js';
import { type E2EFixture } from './harness.js';

/** One shell word, single-quoted, for commands typed into a private-world pane. */
export const quote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;

/** Puts the built squad extension and a `tmt` launcher on the fixture PATH. */
export function installSquad(fixture: E2EFixture): void {
  const cli = resolveCliExecutables().cli.executable;
  const squad = path.join(path.dirname(cli), 'tmt-ops');
  if (!fs.existsSync(squad)) throw new Error(`Build tmt-ops first: ${squad}`);
  fs.symlinkSync(squad, path.join(fixture.wrapperDir, 'tmt-ops'));
  fs.symlinkSync(cli, path.join(fixture.wrapperDir, 'tmt'));
  installBoardClipboard(fixture.wrapperDir);
  // Board view hints are cached by HOME/XDG roots, independently of TMT_HOME.
  const home = path.join(fixture.root, 'ops-ui-home');
  fs.mkdirSync(home);
  fixture.tmux(['set-environment', '-g', 'HOME', home]);
  fixture.tmux(['set-environment', '-g', 'XDG_CACHE_HOME', path.join(home, 'cache')]);
  seedCompletedOpsKeySetup(fixture.globalDir, 'tmux');
}

/** Extension options follow the extension name, so `--json` goes last. */
export function squadCli<T = Record<string, unknown>>(fixture: E2EFixture, args: string[]) {
  return fixture.runCli<T>(['ops', 'squad', ...args, '--json']);
}

export async function initProduct(fixture: E2EFixture): Promise<string> {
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

export async function squadWithRoster(
  fixture: E2EFixture,
  command = 'cat',
  extraMembers: string[] = []
) {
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

export async function squadWithMember(fixture: E2EFixture, command = 'cat'): Promise<string> {
  return (await squadWithRoster(fixture, command)).member;
}

/**
 * Search the roster for one member, then move to its row. The Search chrome draws before the
 * board's first live view, so End waits for the committed filter's count: it selects a match and
 * carries no `~`, which the board shows while its roster observation is still partial. `count` is a
 * regex source for the committed count; a caller that knows the exact count passes it.
 */
export async function searchMember(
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
