import {
  closeSync,
  constants,
  existsSync,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  openSync,
  readFileSync,
  renameSync,
  rmSync,
  readdirSync,
  realpathSync,
  statSync,
  symlinkSync,
  unlinkSync,
  writeFileSync,
} from 'node:fs';
import { writeExecutable } from '../support/executable-fixture.mjs';
import Database from 'better-sqlite3';
import { spawn, spawnSync } from 'node:child_process';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it, vi } from 'vite-plus/test';
import {
  asUser,
  loginName,
  parseWholeStdout,
  runCli,
  withSandbox,
  type Sandbox,
} from '../support/cli-process.js';
import { install } from '../support/native-installation.js';
import { installBoardClipboard, seedCompletedOpsKeySetup } from '../support/ops-state.js';
import { assertPrivateSocket, locateTmux, privateTmux } from '../support/private-tmux.js';

// Scenario-local selector: the built squad extension, never an installed copy.
const squadExecutable =
  process.env.TMT_TEST_OPS ?? fileURLToPath(new URL('../../../go/bin/tmt-ops', import.meta.url));

/** The sandbox's own tmux server: a private socket under its root, the real tmux on PATH. */
function startPrivateTmux(
  sandbox: Sandbox,
  name: string,
  config?: string,
  { setupComplete = true } = {}
) {
  if (setupComplete) seedCompletedOpsKeySetup(sandbox.globalDir, 'tmux');
  const executable = locateTmux();
  const clipboard = mkdtempSync(path.join(sandbox.root, 'clipboard-'));
  installBoardClipboard(clipboard);
  sandbox.env.PATH = [clipboard, path.dirname(executable), sandbox.env.PATH].join(path.delimiter);
  return privateTmux({ root: sandbox.root, name, env: sandbox.env, executable, config });
}

/** Puts the sole shipped `tmt-ops` command on the sandbox PATH. */
function installSquad(sandbox: Sandbox, boardHost?: 'hosted'): string {
  if (!path.isAbsolute(squadExecutable) || !statSync(squadExecutable).isFile()) {
    throw new Error(
      `Build tmt-ops first (cd go && go build -tags nativecompat -o bin/tmt-ops ./cmd/tmt-ops): ${squadExecutable}`
    );
  }
  const bin = path.join(sandbox.root, 'bin');
  mkdirSync(bin);
  symlinkSync(squadExecutable, path.join(bin, 'tmt-ops'));
  sandbox.env.PATH = `${bin}${path.delimiter}${sandbox.env.PATH ?? ''}`;
  sandbox.env.XDG_CACHE_HOME = path.join(sandbox.root, 'cache');
  if (boardHost) seedCompletedOpsKeySetup(sandbox.globalDir, boardHost);
  return bin;
}

/** The Ops state database inside the data root. */
function opsDatabase(root: string): string {
  return path.join(root, 'ops', 'ops.db');
}

/** A stored document (`cron` or one room's `checklist`), read behind the CLI's back. */
function storedDocument(database: string, kind: 'cron' | 'checklist', key = ''): Buffer {
  const db = new Database(database, { readonly: true });
  try {
    const row = db
      .prepare('SELECT body FROM documents WHERE kind = ? AND key = ?')
      .get(kind, key) as { body: Buffer } | undefined;
    if (!row) throw new Error(`no stored ${kind} document`);
    return row.body;
  } finally {
    db.close();
  }
}

/** Replace a stored document, as an author of fixtures would edit a file. */
function replaceStoredDocument(
  database: string,
  kind: 'cron' | 'checklist',
  key: string,
  body: Buffer | string
): void {
  const db = new Database(database);
  try {
    const changed = db
      .prepare('UPDATE documents SET body = ? WHERE kind = ? AND key = ?')
      .run(Buffer.from(body), kind, key).changes;
    expect(changed).toBe(1);
  } finally {
    db.close();
  }
}

type CanonicalJob = {
  jobId: string;
  revision: number;
  manualPause: unknown;
  definition: { message: string; [key: string]: unknown };
};
async function canonicalJobs(
  sandbox: Sandbox
): Promise<Pick<CanonicalJob, 'jobId' | 'revision' | 'manualPause'>[]> {
  return parseWholeStdout(await runCli(sandbox, ['orch', 'job', 'ls', '--json'])).jobs as Pick<
    CanonicalJob,
    'jobId' | 'revision' | 'manualPause'
  >[];
}
async function canonicalJob(sandbox: Sandbox, jobId: string): Promise<CanonicalJob> {
  return parseWholeStdout(await runCli(sandbox, ['orch', 'job', 'show', jobId, '--json']))
    .job as CanonicalJob;
}

async function squad(sandbox: Sandbox, args: string[]) {
  const result = await runCli(sandbox, ['ops', 'squad', ...args, '--json']);
  return { status: result.status, body: JSON.parse(result.stdout), stderr: result.stderr };
}

// The native sandbox is an unbound agent. Name the fixture's recorded
// user explicitly for the mutations performed on that user's behalf.
function cronAsBen(sandbox: Sandbox, [command, ...args]: string[]) {
  return squad(sandbox, ['cron', command, '--identity', 'Ben', ...args]);
}

async function ops(sandbox: Sandbox, args: string[]) {
  const result = await runCli(sandbox, ['ops', ...args, '--json']);
  return { status: result.status, body: JSON.parse(result.stdout), stderr: result.stderr };
}

async function identity(sandbox: Sandbox, name: string, deadlineMs?: number): Promise<string> {
  const result = await runCli(sandbox, ['identity', 'create', name, '--json'], { deadlineMs });
  expect(result.status).toBe(0);
  return JSON.parse(result.stdout).identity.id;
}

// Independent observation of the authoritative roster and board metadata.
function observe(sandbox: Sandbox) {
  const db = new Database(sandbox.database, { readonly: true });
  try {
    return {
      rooms: db.prepare('SELECT name, retired FROM office_meeting_rooms ORDER BY name').all() as {
        name: string;
        retired: number;
      }[],
      members: db
        .prepare(
          `SELECT r.name AS room, i.name AS identity FROM office_meeting_members m
           JOIN office_meeting_rooms r ON r.room_id = m.room_id
           JOIN identities i ON i.id = m.identity_id ORDER BY room, identity`
        )
        .all(),
      // Core's reserved `user` entry is left out: Ops writes it only for the recorded
      // user (see "shows, records and clears who you are"), and every other entry
      // a scenario compares must be the squad's own.
      metadata: db
        .prepare(
          `SELECT i.name AS identity, m.key, m.value FROM identity_metadata m
           JOIN identities i ON i.id = m.identity_id WHERE m.key <> 'user'
           ORDER BY identity, key`
        )
        .all() as { identity: string; key: string; value: string }[],
    };
  } finally {
    db.close();
  }
}

/** `ops.toml`, or empty before anything wrote it: the user lives in Core, not in this file. */
function readOpsConfig(file: string): string {
  return existsSync(file) ? readFileSync(file, 'utf8') : '';
}

/** Cache setup shared only by the context invocation and deadline scenarios. */
async function reminderFixture(sandbox: Sandbox) {
  installSquad(sandbox);
  // Fixture setup is not part of the hook's deliberately short deadlines.
  const lead = await identity(sandbox, 'Sol', 30_000);
  expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Sol'])).status).toBe(0);
  expect((await squad(sandbox, ['lead', 'Sol', '--yes'])).status).toBe(0);
  const config = path.join(sandbox.globalDir, 'ops.toml');
  writeFileSync(
    config,
    readOpsConfig(config) + '\n[squad.product.reminders]\nenabled=true\nstale_after="1m"\n'
  );
  const notebook = JSON.parse(
    (await runCli(sandbox, ['notes', 'path', '--identity', 'Sol', '--json'])).stdout
  ).path;
  writeFileSync(notebook, 'Current plan');
  const cacheFile = () => {
    const directory = path.join(sandbox.root, 'cache', 'tmt-ops', 'staleness');
    return path.join(
      directory,
      readdirSync(directory).find((name) => name.endsWith('.json'))!
    );
  };
  const age = () => {
    const cache = JSON.parse(readFileSync(cacheFile(), 'utf8'));
    cache.notes.sinceMs = Date.now() - 125_000;
    cache.observedAtMs = cache.notes.sinceMs;
    writeFileSync(cacheFile(), JSON.stringify(cache));
  };
  const context = () =>
    runCli(
      { ...sandbox, cli: { executable: squadExecutable, args: [] } },
      ['__tmt-hooks', '1', 'context'],
      { stdin: JSON.stringify({ version: 1, identityId: lead }) }
    );
  return { lead, cacheFile, age, context };
}

/** Publish once, then assess the executable before a short production deadline. */
async function readyContextFixture(sandbox: Sandbox, file: string, payload: string) {
  writeExecutable(
    file,
    `#!/bin/sh\nif [ "$1" = __tmt_fixture_ready ]; then exit 0; fi\n${payload}\n`,
    0o755
  );
  const ready = await runCli(
    { ...sandbox, cli: { executable: file, args: [] } },
    ['__tmt_fixture_ready'],
    { deadlineMs: 30_000 }
  );
  expect(ready.status, ready.stderr).toBe(0);
  expect(ready.signal).toBeNull();
  expect(ready.stdout).toBe('');
}

/** The version tmt-ops reports: its package version. */
const squadVersion = readFileSync(
  new URL('../../../go/internal/ops/VERSION', import.meta.url),
  'utf8'
).trim();

describe('squad extension', () => {
  const crewFields = ['member', 'state', 'task', 'pr_link', 'model', 'tok_1', 'tok_2', 'tok_3'];

  it('refuses an indirect Ops configuration launcher after one wrapper invocation', async () => {
    await withSandbox(async (sandbox) => {
      const direct = { ...sandbox, cli: { executable: squadExecutable, args: [] } };
      sandbox.env.TMT_EXECUTABLE = sandbox.cli.executable;
      // The ordinary setup lookup is outside the launcher behavior being tested.
      const normal = await runCli(direct, ['squad', 'config', 'show', '--json'], {
        deadlineMs: 30_000,
      });
      expect(normal.status, normal.stdout + normal.stderr).toBe(0);
      expect(parseWholeStdout(normal).path).toBe(path.join(sandbox.globalDir, 'ops.toml'));

      const wrapper = path.join(sandbox.root, 'indirect-core');
      const calls = path.join(sandbox.root, 'wrapper-calls');
      const quote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;
      writeExecutable(
        wrapper,
        `#!/bin/sh\nprintf '%s\\n' "$TMT_OPS_CONFIG_LOOKUP:$*" >> ${quote(calls)}\nexec ${quote(squadExecutable)} squad "$@"\n`,
        0o755
      );
      sandbox.env.TMT_EXECUTABLE = wrapper;
      const result = await runCli(direct, ['squad', 'config', 'show', '--json']);
      expect(result.status).toBe(1);
      expect(result.stderr).toBe('');
      expect(parseWholeStdout(result).error).toEqual({
        code: 'SQUAD_CORE_UNAVAILABLE',
        message: 'Core configuration lookup reentered Ops; select the Core tmt executable.',
      });
      expect(readFileSync(calls, 'utf8')).toBe('1:config show --json\n');
      expect(sandbox.env.TMT_OPS_CONFIG_LOOKUP).toBeUndefined();

      sandbox.env.TMT_EXECUTABLE = sandbox.cli.executable;
      const again = await runCli(direct, ['squad', 'config', 'show', '--json']);
      expect(again.status, again.stdout + again.stderr).toBe(0);
      expect(readFileSync(calls, 'utf8')).toBe('1:config show --json\n');
    });
  }, 90_000);

  it('checks layout files offline without core, configuration or board startup', async () => {
    await withSandbox(async (sandbox) => {
      mkdirSync(sandbox.globalDir, { recursive: true });
      writeFileSync(path.join(sandbox.globalDir, 'ops.toml'), 'invalid [');
      sandbox.env.TMT_EXECUTABLE = 'relative-core-is-invalid';
      const offline = { ...sandbox, cli: { executable: squadExecutable, args: [] } };
      const file = path.join(sandbox.cwd, 'board.xml');
      writeFileSync(
        file,
        "<tmt-view version='1'><tmt-repeat each='$.rows' as='row'><tmt-cell bind='row.fields.task'/></tmt-repeat></tmt-view>"
      );
      const before = existsSync(sandbox.database);
      const valid = await runCli(offline, ['squad', 'layout', 'validate', file, '--json']);
      expect(valid.status).toBe(0);
      expect(JSON.parse(valid.stdout)).toEqual({
        valid: true,
        file,
        version: 1,
        schema: 'squad-projected-v1',
      });
      const human = await runCli(offline, ['squad', 'layout', 'validate', file]);
      expect(human.status).toBe(0);
      expect(human.stdout).toContain('Valid layout:');
      expect(human.stderr).toBe('');
      writeFileSync(
        file,
        "<tmt-view version='1'><tmt-repeat each='$.rows' as='row'><tmt-cell bind='row.fields.Bad'/></tmt-repeat></tmt-view>"
      );
      const invalid = await runCli(offline, ['squad', 'layout', 'validate', file, '--json']);
      expect(invalid.status).toBe(1);
      expect(JSON.parse(invalid.stdout).error).toMatchObject({
        code: 'LAYOUT_INVALID',
        message: expect.stringContaining(`${file}:1:`),
      });
      writeFileSync(file, ' '.repeat(256 * 1024 + 1));
      expect((await runCli(offline, ['squad', 'layout', 'validate', file, '--json'])).status).toBe(
        1
      );
      unlinkSync(file);
      expect(
        JSON.parse((await runCli(offline, ['squad', 'layout', 'validate', file, '--json'])).stdout)
          .error.code
      ).toBe('LAYOUT_IO');
      expect((await runCli(offline, ['squad', 'layout', 'validate', '--json'])).status).toBe(1);
      expect(existsSync(sandbox.database)).toBe(before);
      expect(readOpsConfig(path.join(sandbox.globalDir, 'ops.toml'))).toBe('invalid [');
    });
  });

  it('config show reports effective sources without writing or executing configured commands', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      await identity(sandbox, 'settings-probe');
      const marker = path.join(sandbox.root, 'must-not-exist');
      const config = path.join(sandbox.globalDir, 'ops.toml');
      const original = `# keep my comment
opaque = "kept"
[board]
refresh = "1m"
[squad.product.board]
refresh = "off"
[squad.product.fields.probe]
run = ["touch", "${marker}"]
[bind]
o = "run touch ${marker}"
`;
      writeFileSync(config, original);
      const before = observe(sandbox);
      const shown = await squad(sandbox, ['config', 'show', '--squad', 'product']);
      expect(shown.status).toBe(0);
      expect(shown.stderr).toBe('');
      expect(shown.body.path).toBe(config);
      expect(shown.body.entries).toContainEqual({
        key: 'board.refresh',
        value: 'off',
        source: 'squad.product.board.refresh',
        editable: true,
      });
      expect(
        shown.body.entries.find((entry: { key: string }) => entry.key === 'fields.probe').value.run
      ).toEqual(['touch', marker]);
      const text = await runCli(sandbox, ['ops', 'sq', 'config', 'show', '--squad', 'product']);
      expect(text.status).toBe(0);
      expect(text.stdout).toContain('squad.product.board.refresh');
      expect(text.stdout).toContain('read-only');
      expect((await squad(sandbox, ['config', 'show', '--tab', 'all'])).status).toBe(0);
      expect((await squad(sandbox, ['config', 'show', '--tab', 'missing'])).body.error.code).toBe(
        'SQUAD_TAB_NOT_FOUND'
      );
      expect(
        (await squad(sandbox, ['config', 'show', '--squad', 'product', '--tab', 'all'])).status
      ).not.toBe(0);
      expect(readOpsConfig(config)).toBe(original);
      expect(existsSync(marker)).toBe(false);
      expect(observe(sandbox)).toEqual(before);
    });
  });

  it('ignores the obsolete HOME replies setting without rewriting authored TOML', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      await identity(sandbox, 'home-settings-owner');
      const config = path.join(sandbox.globalDir, 'ops.toml');
      const before = '# keep this comment\n[board]\nhome_replies=false\n';
      writeFileSync(config, before);
      const shown = await squad(sandbox, ['config', 'show', '--tab', 'all']);
      expect(shown.status).toBe(0);
      expect(
        shown.body.entries.some((entry: { key: string }) => entry.key === 'board.home_replies')
      ).toBe(false);
      expect(
        shown.body.notices.filter((notice: string) => notice.includes('board.home_replies'))
      ).toEqual(['board.home_replies is deprecated and ignored; e expands row details.']);
      const rejected = await squad(sandbox, ['config', 'set', 'board.home_replies', 'true']);
      expect(rejected.status).not.toBe(0);
      expect(rejected.body.error.message).toContain('See the settings: tmt ops squad config show');
      expect(readOpsConfig(config)).toBe(before);
    });
  });

  it('config set validates, preserves unrelated TOML and hides tracks without removing JSON values', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      await identity(sandbox, 'settings-owner');
      await identity(sandbox, 'settings-worker');
      await squad(asUser(sandbox), ['init', 'product', '--me', 'settings-owner']);
      await squad(sandbox, ['add', 'settings-worker', '--squad', 'product']);
      await squad(sandbox, [
        'set',
        'settings-worker',
        'state=working',
        'task=Keep task',
        'pr_link=https://example.com/keep-hidden',
      ]);
      const marker = path.join(sandbox.root, 'must-not-run');
      const config = path.join(sandbox.globalDir, 'ops.toml');
      const original = `# keep settings comments
opaque = "retained"
[squad.product]
layout = "crew"
[squad.product.board]
refresh = "5s" # keep timing comment
[squad.product.rows]
columns = [{name="member"}, {name="state"}, {name="task"}, {name="pr_link"}]
lines = [["member", "state", "task", "pr_link"], [{field="task", span=4}]]
[squad.product.fields.probe]
run = ["touch", "${marker}"]
[bind]
o = "run touch ${marker}"
`;
      writeFileSync(config, original);
      const before = observe(sandbox);
      const edited = await squad(sandbox, [
        'config',
        'set',
        'board.refresh',
        '10s',
        '--squad',
        'product',
      ]);
      expect(edited.status, edited.stderr).toBe(0);
      expect(edited.body.changed).toBe(true);
      expect(edited.body.entries).toContainEqual({
        key: 'board.refresh',
        value: '10s',
        source: 'squad.product.board.refresh',
        editable: true,
      });
      const saved = readOpsConfig(config);
      expect(saved).toContain('# keep timing comment');
      expect(saved).toContain('opaque = "retained"');
      for (const [key, value] of [
        ['board.refresh', '0s'],
        ['board.hidden_columns', '["unknown"]'],
        ['board.hidden_columns', '["member","state","task","pr_link"]'],
        ['fields.probe', 'run touch /never'],
        ['bind.o', 'refresh'],
      ]) {
        expect(
          (await squad(sandbox, ['config', 'set', key, value, '--squad', 'product'])).status
        ).not.toBe(0);
        expect(readOpsConfig(config)).toBe(saved);
      }
      expect(
        (await squad(sandbox, ['config', 'set', 'board.refresh', '10s', '--squad', 'product'])).body
          .changed
      ).toBe(false);
      expect(existsSync(marker)).toBe(false);
      expect(observe(sandbox)).toEqual(before);
      // Ordinary roster reads use this provider-free fixture; edits above never ran its command.
      writeFileSync(
        config,
        saved.replace(`[squad.product.fields.probe]\nrun = ["touch", "${marker}"]\n`, '')
      );
      const opening = await squad(sandbox, ['ls', '--squad', 'product']);
      expect(opening.status).toBe(0);
      expect(
        (
          await squad(sandbox, [
            'config',
            'set',
            'board.hidden_columns',
            '["pr_link"]',
            '--squad',
            'product',
          ])
        ).status
      ).toBe(0);
      const hidden = await squad(sandbox, ['ls', '--squad', 'product']);
      expect(hidden.body.hidden_columns).toEqual(['pr_link']);
      expect(hidden.body.columns).toEqual(opening.body.columns);
      expect(hidden.body.lines).toEqual(opening.body.lines);
      expect(
        hidden.body.sections[0].rows.find((row: { name: string }) => row.name === 'settings-worker')
          .fields.pr_link
      ).toBe('https://example.com/keep-hidden');
      const text = await runCli(sandbox, ['ops', 'sq', 'ls', '--squad', 'product']);
      expect(text.stdout).toContain('Keep task');
      expect(text.stdout).not.toContain('example.com/keep-hidden');
      expect(
        (
          await squad(sandbox, [
            'config',
            'set',
            'board.hidden_columns',
            '[]',
            '--squad',
            'product',
          ])
        ).status
      ).toBe(0);
      expect((await runCli(sandbox, ['ops', 'sq', 'ls', '--squad', 'product'])).stdout).toContain(
        'example.com/keep-hidden'
      );
      const pinned = await squad(sandbox, [
        'config',
        'set',
        'board.direction',
        'top-bottom',
        '--squad',
        'product',
      ]);
      expect(pinned.status).toBe(0);
      expect(pinned.body.notices.join(' ')).toContain('Saved layout crew and its split');
      expect(observe(sandbox)).toEqual(before);
    });
  });

  it('refuses retired board picks without writing config or changing ls tab resolution', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      for (const name of ['product', 'infra', 'quiet']) {
        expect((await squad(sandbox, ['init', name])).status).toBe(0);
      }
      const config = path.join(sandbox.globalDir, 'ops.toml');
      const source =
        '[tabs]\npin = ["tab:product"]\nhide = ["quiet"]\n[tabs.product]\nfilter = "squad = infra"\n[tabs.needs-me]\nfilter = "squad = product"\n';
      writeFileSync(config, source);
      const before = observe(sandbox);
      const listed = await squad(sandbox, ['ls', '--squad', 'product']);
      for (const names of [
        'all',
        'product,infra',
        'leads,@tab:needs-me',
        'needs-me',
        'quiet',
        'missing',
        '',
        'product,',
      ]) {
        const refused = await ops(sandbox, ['ui', '--tabs', names]);
        expect(refused.status).toBe(1);
        expect(refused.body.error.code).toBe('SQUAD_UI_TABS_RETIRED');
        expect(refused.body.error.message).toContain('retired squad-tab layout');
        expect(refused.body.error.message).toContain('Hide squad or ui --squad NAME (repeatable)');
      }
      expect((await ops(sandbox, ['ui', '--squad', 'product'])).body).toEqual(listed.body);
      expect((await ops(sandbox, ['ui', '--squad=product', '--squad', 'product'])).body).toEqual(
        listed.body
      );
      const infra = await squad(sandbox, ['ls', '--squad', 'infra']);
      const scoped = await ops(sandbox, [
        'ui',
        '--squad',
        'product',
        '--squad=infra',
        '--squad',
        'product',
      ]);
      expect(scoped.status).toBe(0);
      const { you, ...productDocument } = listed.body;
      const { you: infraYou, ...infraDocument } = infra.body;
      expect(infraYou).toEqual(you);
      expect(scoped.body).toEqual({ squads: [productDocument, infraDocument], you });
      const missing = await ops(sandbox, ['ui', '--squad', 'missing']);
      expect(missing.status).toBe(1);
      expect(missing.body.error.code).toBe('SQUAD_NOT_FOUND');
      expect(missing.body.error.message).toContain('Valid squads: infra, product, quiet.');
      // "all" is an ordinary requested name, never the global workspace alias.
      const absentAll = await ops(sandbox, ['ui', '--squad=all']);
      expect(absentAll.status).toBe(1);
      expect(absentAll.body.error.code).toBe('SQUAD_NOT_FOUND');

      const excluded = await squad(sandbox, [
        'board',
        '--squad',
        'product',
        '--tabs',
        '@tab:product',
      ]);
      expect(excluded.status).toBe(1);
      expect(excluded.body.error.code).toBe('USAGE_ERROR');
      expect((await squad(sandbox, ['ls', '--tab', '@tab:needs-me'])).status).not.toBe(0);
      expect((await squad(sandbox, ['ls', '--tab', 'needs-me'])).status).toBe(0);
      expect((await squad(sandbox, ['ls', '--tabs', 'product'])).status).not.toBe(0);
      expect(readOpsConfig(config)).toBe(source);
      expect(observe(sandbox)).toEqual(before);
    });
  });

  it('named view validation and noninteractive reset preserve all retained bytes', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      expect((await squad(sandbox, ['init', 'product'])).status).toBe(0);
      const directory = path.join(sandbox.env.XDG_CACHE_HOME!, 'tmt-ops', 'board');
      mkdirSync(path.join(directory, 'views'), { recursive: true });
      const files = [
        path.join(directory, 'view.json'),
        path.join(directory, 'views', 'popup.json'),
      ];
      for (const file of files) writeFileSync(file, 'retained bytes');
      const listed = await squad(sandbox, ['ls', '--squad', 'product']);
      for (const name of ['default', 'popup', 'a'.repeat(32)]) {
        const result = await ops(sandbox, ['ui', '--view', name, '--squad', 'product']);
        expect(result.status).toBe(0);
        expect(result.body).toEqual(listed.body);
      }
      for (const args of [
        ['--view', '../default'],
        ['--view', 'UPPER'],
        ['--view', 'a'.repeat(33)],
        ['--view', 'popup', '--reset-view'],
        ['--reset-view'],
        ['--view', 'popup', '--reload-all'],
        ['--reset-view', '--reload-all'],
      ]) {
        const result = await ops(sandbox, ['ui', ...args]);
        expect(result.status).toBe(1);
        expect(result.body.error.code).toBe('USAGE_ERROR');
      }
      for (const file of files) expect(readFileSync(file, 'utf8')).toBe('retained bytes');
      expect(readdirSync(path.join(directory, 'views'))).toEqual(['popup.json']);
    });
  });

  it('launch scope refuses retired rooms and lists only active valid names', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      for (const name of ['product', 'retired']) {
        expect((await squad(sandbox, ['init', name])).status).toBe(0);
      }
      expect((await runCli(sandbox, ['room', 'retire', 'squad-retired', '--json'])).status).toBe(0);
      const refused = await ops(sandbox, ['ui', '--squad', 'retired']);
      expect(refused.status).toBe(1);
      expect(refused.body.error.code).toBe('SQUAD_NOT_FOUND');
      expect(refused.body.error.message).toContain('Valid squads: product.');
      expect((await ops(sandbox, ['ui', '--squad', 'product'])).status).toBe(0);
    });
  });

  it('lists built-in tabs with their board rows, including hidden and empty squads', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      for (const tab of ['leads', 'all']) {
        const empty = await squad(sandbox, ['ls', '--tab', tab]);
        expect(empty.status).toBe(0);
        expect(empty.body.sections).toEqual([{ title: null, rows: [] }]);
      }
      for (const name of ['Ben', 'Sol', 'worker']) await identity(sandbox, name);
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
      expect((await squad(sandbox, ['lead', 'Sol', '--squad', 'product', '--yes'])).status).toBe(0);
      expect((await squad(sandbox, ['add', 'worker', '--squad', 'product'])).status).toBe(0);
      expect((await squad(sandbox, ['init', 'quiet'])).status).toBe(0);
      writeFileSync(
        path.join(sandbox.globalDir, 'ops.toml'),
        'me = "Ben"\n[tabs]\norder = ["all", "product", "leads"]\nhide = ["quiet"]\n'
      );
      const leads = await squad(sandbox, ['ls', '--tab', 'leads']);
      expect(leads.status).toBe(0);
      expect(leads.body.sections[0].rows).toMatchObject([
        { name: 'Sol', squad: 'product', fields: { squad: 'product' } },
      ]);
      expect(leads.body.columns.map((column: { field: string }) => column.field)).toEqual([
        'squad',
        'member',
        'state',
        'task',
      ]);
      const all = await squad(sandbox, ['ls', '--tab', 'all']);
      expect(all.status).toBe(0);
      expect(all.body.sections[0].rows).toMatchObject([
        { name: 'product', fields: { lead: 'Sol', members: '1' } },
        { name: 'quiet', fields: { lead: null, members: '0' } },
      ]);
      const text = await runCli(sandbox, ['ops', 'sq', 'ls', '--tab', 'all']);
      expect(text.status).toBe(0);
      expect(text.stdout).toContain('product');
      expect(text.stdout).toContain('Sol');
      expect(text.stdout).toContain('quiet');
      writeFileSync(
        path.join(sandbox.globalDir, 'ops.toml'),
        '[tabs]\nhide = ["product", "tab:members"]\n[tabs.members]\nfilter = "squad = product"\nsort = ["-name"]\n[[tabs.members.section]]\ntitle = "Leads"\nfilter = "name = Sol"\n'
      );
      const members = await squad(sandbox, ['ls', '--tab', 'members']);
      expect(members.status).toBe(0);
      expect(members.body.tab).toBe('members');
      expect(members.body.sections).toMatchObject([
        { title: 'Leads', rows: [{ name: 'Sol', squad: 'product' }] },
        { title: null, rows: [{ name: 'worker', squad: 'product' }] },
      ]);
      expect(members.body.columns).toEqual(
        leads.body.columns.map((column: { field: string; title: string }) =>
          column.field === 'member' ? { ...column, title: 'MEMBER' } : column
        )
      );
      expect(leads.body.columns[1].title).toBe('LEAD');
      const memberText = await runCli(sandbox, ['ops', 'sq', 'ls', '--tab', 'members']);
      expect(memberText.status).toBe(0);
      expect(memberText.stdout).toContain('LEADS');
      expect(memberText.stdout).toContain('worker');
      expect((await squad(sandbox, ['ls', '--tab', 'tab:members'])).body).toEqual(members.body);
      const missing = await squad(sandbox, ['ls', '--tab', 'missing']);
      expect(missing.status).not.toBe(0);
      expect(missing.body.error.code).toBe('SQUAD_TAB_NOT_FOUND');
      for (const option of [['--squad', 'product'], ['--refresh-fields']]) {
        expect((await squad(sandbox, ['ls', '--tab', 'all', ...option])).status).not.toBe(0);
      }
    });
  });

  it('reports the resolved default layout in ls JSON for team and legacy simple boards', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      await identity(sandbox, 'Ben');
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
      const toml = path.join(sandbox.globalDir, 'ops.toml');
      writeFileSync(toml, 'me = "Ben"\n');
      expect((await squad(sandbox, ['ls', '--squad', 'product'])).body.squad.layout).toBe('team');
      for (const setting of [
        'direction = "top-bottom"',
        'panes = ["rows", "notes"]',
        'sizes = [60, 40]',
      ]) {
        writeFileSync(toml, `me = "Ben"\n[squad.product.board]\n${setting}\n`);
        const listed = await squad(sandbox, ['ls', '--squad', 'product']);
        expect(listed.status).toBe(0);
        expect(listed.body.squad.layout).toBe('crew');
        expect(listed.body.columns.map((column: { field: string }) => column.field)).toEqual(
          crewFields
        );
      }
    });
  });

  it('defaults to team rows and refreshes only linked PRs through the existing provider', async () => {
    await withSandbox(async (sandbox) => {
      const bin = installSquad(sandbox);
      for (const name of ['Ben', 'Sol', 'linked', 'unlinked']) await identity(sandbox, name);
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
      expect((await squad(sandbox, ['lead', 'Sol', '--yes'])).status).toBe(0);
      const toml = path.join(sandbox.globalDir, 'ops.toml');
      writeFileSync(toml, 'me = "Ben"\n');
      expect((await squad(sandbox, ['add', 'linked', 'unlinked'])).status).toBe(0);
      expect(
        (
          await squad(sandbox, [
            'set',
            'linked',
            'task=review PR',
            'pr_link=https://example.com/pull/412',
          ])
        ).status
      ).toBe(0);
      expect(
        (await squad(sandbox, ['set', 'unlinked', 'task=write notes', 'pending=approve the plan']))
          .status
      ).toBe(0);
      const calls = path.join(sandbox.root, 'gh-calls');
      const gh = path.join(bin, 'gh');
      writeExecutable(
        gh,
        `#!/bin/sh\nprintf '%s\\n' "$*" >> '${calls}'\nprintf '%s\\n' '{"number":412,"state":"OPEN","isDraft":false,"reviewDecision":"APPROVED"}'\n`,
        0o755
      );
      const metadata = observe(sandbox);
      const listed = await squad(sandbox, ['ls', '--squad', 'product', '--refresh-fields']);
      expect(listed.status).toBe(0);
      expect(listed.body.squad.layout).toBe('team');
      expect(listed.body.columns.map((column: { field: string }) => column.field)).toEqual([
        'member',
        'state',
        'task',
        'pr',
        'model',
        'tok_1',
        'tok_2',
        'tok_3',
      ]);
      expect(listed.body.columns[4].from).toBe('session.model');
      expect(listed.body.lines[1]).toEqual([
        { field: null, span: 1 },
        { field: null, span: 1 },
        { field: 'pending', span: 6, token: 'waiting' },
      ]);
      const rows = listed.body.sections[0].rows;
      expect(rows[0].fields).not.toHaveProperty('tok_1');
      expect(rows.map((row: { name: string }) => row.name)).toEqual(['unlinked', 'linked']);
      expect(rows[0]).toMatchObject({
        state: 'working',
        pending: 'approve the plan',
        staleness: { state: 'fresh' },
      });
      expect(rows[1].fields.pr).toContain('#412 open');
      expect(readFileSync(calls, 'utf8').trim().split('\n')).toHaveLength(1);
      const refresh = await squad(sandbox, ['ls', '--squad', 'product', '--refresh-fields']);
      expect(refresh.status).toBe(0);
      expect(readFileSync(calls, 'utf8').trim().split('\n')).toHaveLength(1);
      expect(observe(sandbox)).toEqual(metadata);
      writeFileSync(toml, 'me = "Ben"\n[squad.product]\nlayout = "crew"\n');
      const crew = await squad(sandbox, ['ls', '--squad', 'product']);
      expect(crew.body.columns.map((column: { field: string }) => column.field)).toEqual(
        crewFields
      );
      expect(crew.body.sections[0].rows[0].staleness.state).toBe('disabled');
    });
  });

  it('dispatches rm and remove identically while retaining the identity and its other metadata', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const id = await identity(sandbox, 'worker');
      expect((await squad(sandbox, ['init', 'product'])).status).toBe(0);
      expect(
        (
          await runCli(sandbox, [
            'identity',
            'meta',
            'set',
            'team',
            'infra',
            '--identity',
            'worker',
          ])
        ).status
      ).toBe(0);
      for (const command of ['rm', 'remove']) {
        expect((await squad(sandbox, ['add', 'worker'])).status).toBe(0);
        expect((await squad(sandbox, ['set', 'worker', 'task=Review'])).status).toBe(0);
        expect((await squad(sandbox, [command, 'worker'])).status).toBe(0);
        expect(observe(sandbox).members).toEqual([]);
        expect(observe(sandbox).metadata).toEqual([
          { identity: 'worker', key: 'team', value: 'infra' },
        ]);
        const shown = await runCli(sandbox, ['identity', 'show', 'worker', '--json']);
        expect(JSON.parse(shown.stdout).identity.id).toBe(id);
      }
    });
  });

  it('delivers a claimed reminder only once and revalidates notes and leadership', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const lead = await identity(sandbox, 'Sol');
      const member = await identity(sandbox, 'Rin');
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Sol'])).status).toBe(0);
      expect((await squad(sandbox, ['lead', 'Sol', '--yes'])).status).toBe(0);
      expect((await squad(sandbox, ['add', 'Rin'])).status).toBe(0);
      const config = path.join(sandbox.globalDir, 'ops.toml');
      writeFileSync(
        config,
        readOpsConfig(config) + '\n[squad.product.reminders]\nenabled=true\nstale_after="1m"\n'
      );
      const notebook = JSON.parse(
        (await runCli(sandbox, ['notes', 'path', '--identity', 'Sol', '--json'])).stdout
      ).path;
      writeFileSync(notebook, 'Current plan');
      const context = async (identityId = lead) => {
        const result = await runCli(
          { ...sandbox, cli: { executable: squadExecutable, args: [] } },
          ['__tmt-hooks', '1', 'context'],
          {
            stdin: JSON.stringify({ version: 1, identityId }),
          }
        );
        const diagnostic = `context signal=${result.signal}, stderr=${result.stderr}`;
        expect(result.status, diagnostic).toBe(0);
        expect(result.signal, diagnostic).toBeNull();
        expect(result.stderr).toBe('');
        return JSON.parse(result.stdout).summary as string | null;
      };
      // Count actual Core starts, including the config and room checks, inside
      // the hook's single 300 ms process-group budget.
      const wrapper = path.join(sandbox.root, 'count-core');
      const calls = path.join(sandbox.root, 'context-calls');
      await readyContextFixture(
        sandbox,
        wrapper,
        'printf "%s\\n" "$*" >> "$TMT_TEST_CONTEXT_CALLS"\nexec "$TMT_TEST_CONTEXT_CORE" "$@"'
      );
      sandbox.env.TMT_TEST_CONTEXT_CORE = sandbox.cli.executable;
      sandbox.env.TMT_TEST_CONTEXT_CALLS = calls;
      sandbox.env.TMT_EXECUTABLE = wrapper;
      expect(await context()).toBeNull(); // No observation: no core reads or notebook creation.
      expect((await squad(sandbox, ['ls'])).status).toBe(0);
      expect(await context()).toBeNull();
      const directory = path.join(sandbox.root, 'cache', 'tmt-ops', 'staleness');
      const file = path.join(
        directory,
        readdirSync(directory).find((name) => name.endsWith('.json'))!
      );
      const age = () => {
        const cache = JSON.parse(readFileSync(file, 'utf8'));
        cache.notes.sinceMs = Date.now() - 125_000;
        cache.observedAtMs = cache.notes.sinceMs;
        writeFileSync(file, JSON.stringify(cache));
      };
      age();
      const before = readFileSync(file, 'utf8');
      expect(await context(member)).toBeNull();
      expect(readFileSync(file, 'utf8')).toBe(before);
      expect(existsSync(calls)).toBe(false);
      const summary = await context();
      expect(readFileSync(calls, 'utf8')).toBe('api --session\n');
      expect(summary).toContain('Squad product: stale lead notes');
      expect([...summary!].length).toBeLessThanOrEqual(240);
      expect(JSON.parse(readFileSync(file, 'utf8')).notes.claimed).toBe(true);
      expect(await context()).toBeNull();
      expect(readFileSync(calls, 'utf8')).toBe('api --session\n');
      writeFileSync(notebook, 'Updated plan');
      expect((await squad(sandbox, ['ls'])).status).toBe(0);
      age();
      expect((await squad(sandbox, ['lead', 'Rin', '--yes'])).status).toBe(0);
      expect(await context(lead)).toBeNull();
      expect(JSON.parse(readFileSync(file, 'utf8')).notes.claimed).toBe(false);
    });
  });

  it('keeps cold and fresh context silent and invokes core for stale context', async () => {
    await withSandbox(async (sandbox) => {
      const { context, age, cacheFile } = await reminderFixture(sandbox);
      const fake = path.join(sandbox.root, 'sentinel-core');
      await readyContextFixture(
        sandbox,
        fake,
        [
          'root=${0%/*}',
          'IFS= read -r request || exit 1',
          'printf "%s" "$request" > "$root/core-called"',
          `printf '%s\\n' '{"error":{"code":"API_INPUT_INVALID","message":"core invoked"}}'`,
          'exit 1',
          '',
        ].join('\n')
      );
      sandbox.env.TMT_EXECUTABLE = fake;
      expect(JSON.parse((await context()).stdout)).toEqual({ summary: null });
      expect(existsSync(path.join(sandbox.root, 'core-called'))).toBe(false);
      expect((await squad(sandbox, ['ls'])).status).toBe(0);
      expect(JSON.parse((await context()).stdout)).toEqual({ summary: null });
      expect(existsSync(path.join(sandbox.root, 'core-called'))).toBe(false);
      age();
      const before = readFileSync(cacheFile(), 'utf8');
      const invoked = await context();
      expect(invoked.status, invoked.stderr).toBe(0);
      expect(invoked.signal).toBeNull();
      expect(JSON.parse(invoked.stdout)).toEqual({ summary: null });
      expect(JSON.parse(readFileSync(path.join(sandbox.root, 'core-called'), 'utf8'))).toEqual({
        version: 1,
        operation: 'board.config',
        input: {},
      });
      expect(readFileSync(cacheFile(), 'utf8')).toBe(before);
    });
  }, 90_000);

  it('kills context hooks and seeded descendants within local and outer deadlines', async () => {
    await withSandbox(async (sandbox) => {
      const { lead, age, cacheFile } = await reminderFixture(sandbox);
      expect((await squad(sandbox, ['ls'])).status).toBe(0);
      age();
      const before = readFileSync(cacheFile(), 'utf8');
      const gate = path.join(sandbox.root, 'child-gate');
      const ready = path.join(sandbox.root, 'child-ready');
      const fifos = await runCli({ ...sandbox, cli: { executable: '/usr/bin/mkfifo', args: [] } }, [
        gate,
        ready,
      ]);
      expect(fifos.status, fifos.stderr).toBe(0);
      const gateFd = openSync(gate, constants.O_RDWR);
      try {
        const launcher = path.join(sandbox.root, 'context-launcher');
        await readyContextFixture(
          sandbox,
          launcher,
          [
            'root=${0%/*}',
            // The descendant owns its gate before the hook (and its budget) starts.
            '(',
            '  exec 3< "$root/child-gate"',
            '  printf "ready\\n" > "$root/child-ready"',
            '  IFS= read -r release <&3',
            '  printf leaked > "$root/leaked-child"',
            ') &',
            'printf "%s\\n" "$!" > "$root/child-pid"',
            'IFS= read -r ready < "$root/child-ready"',
            '[ "$ready" = ready ] || exit 1',
            'printf "%s\\n" "$$" > "$root/hook-group"',
            // exec preserves runCli's owned process group and leader PID.
            'exec "$TMT_TEST_CONTEXT_EXECUTABLE" "$@"',
            '',
          ].join('\n')
        );
        const fake = path.join(sandbox.root, 'blocked-core');
        await readyContextFixture(
          sandbox,
          fake,
          'root=${0%/*}\nIFS= read -r release < "$root/child-gate"\n'
        );
        for (const witness of ['child-pid', 'hook-group', 'leaked-child']) {
          expect(existsSync(path.join(sandbox.root, witness))).toBe(false);
        }
        sandbox.env.TMT_EXECUTABLE = fake;
        sandbox.env.TMT_TEST_CONTEXT_EXECUTABLE = squadExecutable;
        const context = (deadlineMs = 5_000) =>
          runCli(
            { ...sandbox, cli: { executable: launcher, args: [] } },
            ['__tmt-hooks', '1', 'context'],
            { stdin: JSON.stringify({ version: 1, identityId: lead }), deadlineMs }
          );
        const assertNoDescendant = () => {
          const child = Number(readFileSync(path.join(sandbox.root, 'child-pid'), 'utf8'));
          expect(Number.isSafeInteger(child) && child > 1).toBe(true);
          const group = Number(readFileSync(path.join(sandbox.root, 'hook-group'), 'utf8'));
          expect(Number.isSafeInteger(group) && group > 1).toBe(true);
          // runCli confirms close and group exit before settling; independently
          // check the seeded child and the group recorded after its handshake.
          for (const target of [child, -group]) {
            let gone = false;
            try {
              process.kill(target, 0);
            } catch (error) {
              if ((error as NodeJS.ErrnoException).code !== 'ESRCH') throw error;
              gone = true;
            }
            expect(gone).toBe(true);
          }
          expect(existsSync(path.join(sandbox.root, 'leaked-child'))).toBe(false);
          expect(readFileSync(cacheFile(), 'utf8')).toBe(before);
        };
        const started = performance.now();
        const timedOut = await context();
        expect(timedOut.signal).toBe('SIGKILL');
        expect(timedOut.stdout).toBe('');
        expect(performance.now() - started).toBeLessThan(1_000);
        assertNoDescendant();
        unlinkSync(path.join(sandbox.root, 'child-pid'));
        unlinkSync(path.join(sandbox.root, 'hook-group'));
        // The outer runner can cut off the hook before its local 300 ms budget.
        const outerStarted = performance.now();
        await expect(context(200)).rejects.toThrow('200 millisecond test bound');
        expect(performance.now() - outerStarted).toBeLessThan(1_000);
        assertNoDescendant();
      } finally {
        closeSync(gateFd);
      }
    });
  }, 90_000);

  it('reports observed age without changing board metadata or creating missing notes', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      await identity(sandbox, 'Ben');
      const leadId = await identity(sandbox, 'Sol');
      const memberId = await identity(sandbox, 'Rin');
      for (const args of [
        ['init', 'product', '--me', 'Ben'],
        ['lead', 'Sol', '--yes'],
        ['add', 'Rin'],
        ['set', 'Rin', 'task=review tokens', 'state=working'],
      ])
        expect((await squad(asUser(sandbox), args)).status).toBe(0);
      const toml = path.join(sandbox.globalDir, 'ops.toml');
      writeFileSync(toml, `${readOpsConfig(toml)}\n[squad.product]\nlayout = "crew"\n`);
      const original = readOpsConfig(toml);
      const listing = () => squad(sandbox, ['ls', '--squad', 'product']);
      const disabled = await listing();
      expect(disabled.status).toBe(0);
      expect(disabled.body.sections[0].rows[0].staleness).toEqual({
        state: 'disabled',
        unchangedSinceMs: null,
        ageMs: null,
        activityAfterUpdate: false,
        reasons: [],
      });
      const directory = path.join(sandbox.root, 'cache', 'tmt-ops', 'staleness');
      expect(existsSync(directory)).toBe(false);
      expect(readOpsConfig(toml)).toBe(original);
      const created = await runCli(sandbox, ['notes', 'path', '--identity', 'Sol', '--json']);
      expect(created.status).toBe(0);
      const notebook = JSON.parse(created.stdout).path as string;
      writeFileSync(notebook, '# Current work\nReview token rotation.\n');
      expect(
        (await squad(sandbox, ['config', 'set', 'reminders.enabled', 'true', '--squad', 'product']))
          .status
      ).toBe(0);
      expect(
        (
          await squad(sandbox, [
            'config',
            'set',
            'reminders.stale_after',
            '1m',
            '--squad',
            'product',
          ])
        ).status
      ).toBe(0);
      const metadataBefore = observe(sandbox);
      const first = await listing();
      expect(first.status).toBe(0);
      expect(first.body.sections[0].rows[0].staleness).toMatchObject({ state: 'fresh', ageMs: 0 });
      expect(first.body.squad.notesStaleness).toMatchObject({ state: 'fresh', ageMs: 0 });
      const file = path.join(
        directory,
        readdirSync(directory).find((name) => name.endsWith('.json'))!
      );
      const persisted = JSON.parse(readFileSync(file, 'utf8'));
      // Independent fixture ages retained observations; the public commands
      // must recompute age from these records rather than from display fields.
      const since = Date.now() - 125_000;
      persisted.members[memberId].sinceMs = since;
      persisted.notes.sinceMs = since;
      persisted.observedAtMs = since;
      writeFileSync(file, JSON.stringify(persisted));
      const stale = await listing();
      expect(stale.status).toBe(0);
      expect(stale.stderr).toBe('');
      expect(stale.body.sections[0].rows[0].staleness).toMatchObject({
        state: 'stale',
        unchangedSinceMs: since,
        activityAfterUpdate: false,
      });
      expect(stale.body.squad.notesStaleness.state).toBe('stale');
      // A public config-writing command is unrelated to observed content age.
      expect((await squad(asUser(sandbox), ['me', 'Sol'])).status).toBe(0);
      const afterMe = await listing();
      expect(afterMe.body.sections[0].rows[0].staleness.unchangedSinceMs).toBe(since);
      expect(afterMe.body.squad.notesStaleness.unchangedSinceMs).toBe(since);

      const human = await runCli(sandbox, ['ops', 'sq', 'ls', '--squad', 'product']);
      expect(human.status).toBe(0);
      expect(human.stdout).toContain('lead notes: stale 2m');
      expect(human.stdout).toContain('stale 2m');
      expect(human.stdout).toContain('Rin');
      expect(observe(sandbox)).toEqual(metadataBefore);
      expect((await runCli(sandbox, ['rename', 'Rin', 'NewRin', '--json'])).status).toBe(0);
      const renamed = await listing();
      expect(renamed.body.sections[0].rows[0]).toMatchObject({
        id: memberId,
        name: 'NewRin',
        staleness: { state: 'stale' },
      });
      expect((await squad(sandbox, ['set', 'NewRin', 'state=review'])).status).toBe(0);
      const updated = await listing();
      expect(updated.body.sections[0].rows[0].staleness).toMatchObject({
        state: 'fresh',
        ageMs: 0,
      });
      expect(updated.body.squad.notesStaleness.state).toBe('stale');
      unlinkSync(notebook);
      const missing = await listing();
      expect(missing.body.squad.lead.id).toBe(leadId);
      expect(missing.body.squad.notesStaleness.state).toBe('unknown');
      expect(existsSync(notebook)).toBe(false);
      const beforeDisable = readFileSync(file, 'utf8');
      expect(
        (
          await squad(sandbox, [
            'config',
            'set',
            'reminders.enabled',
            'false',
            '--squad',
            'product',
          ])
        ).status
      ).toBe(0);
      const off = await listing();
      expect(off.body.squad.notesStaleness.state).toBe('disabled');
      expect(readFileSync(file, 'utf8')).toBe(beforeDisable);
      expect(
        (await squad(sandbox, ['config', 'set', 'reminders.enabled', 'true', '--squad', 'product']))
          .status
      ).toBe(0);
      expect(
        (
          await squad(sandbox, [
            'config',
            'set',
            'reminders.stale_after',
            '1m',
            '--squad',
            'product',
          ])
        ).status
      ).toBe(0);
      const reenabled = await listing();
      expect(reenabled.body.sections[0].rows[0].staleness.unchangedSinceMs).toBe(
        updated.body.sections[0].rows[0].staleness.unchangedSinceMs
      );
      const afterReenable = readFileSync(file, 'utf8');
      const validSettings = readOpsConfig(toml);
      for (const [key, value] of [
        ['reminders.enabled', 'yes'],
        ['reminders.stale_after', '59s'],
        ['reminders.stale_after', '25h'],
      ]) {
        const rejected = await squad(sandbox, ['config', 'set', key, value, '--squad', 'product']);
        expect(rejected.status).toBe(1);
        expect(rejected.body.error.code).toBe('SQUAD_CONFIG_INVALID');
        expect(readOpsConfig(toml)).toBe(validSettings);
        expect(readFileSync(file, 'utf8')).toBe(afterReenable);
      }
      expect((await squad(sandbox, ['config', 'set', 'reminders.enabled', 'true'])).status).toBe(1);
      expect(readOpsConfig(toml)).toBe(validSettings);
      const invalid = `${original}\n[squad.product.reminders]\nenabled = true\nstale_after = "59s"\n`;
      writeFileSync(toml, invalid);
      const refused = await listing();
      expect(refused.status).toBe(1);
      expect(refused.body.error.code).toBe('SQUAD_CONFIG_INVALID');
      expect(readOpsConfig(toml)).toBe(invalid);
      expect(readFileSync(file, 'utf8')).toBe(afterReenable);
    });
  });

  // The Squad release proof (native-runtime-proof.mjs) expects this exact
  // line; PR CI never runs that proof, so this pins it.
  it('exposes only Ops at the product root and keeps the squad alias below it', async () => {
    await withSandbox(async (sandbox) => {
      const bin = installSquad(sandbox);
      expect(existsSync(path.join(bin, 'tmt-sq'))).toBe(false);
      expect(existsSync(path.join(bin, 'tmt-squad'))).toBe(false);
      const bare = await runCli(sandbox, ['ops']);
      expect(bare.status).toBe(0);
      expect(bare.stdout).toContain('Usage: tmt ops [OPTIONS] [COMMAND]');
      expect(bare.stdout).toContain('ui');
      for (const args of [
        ['ops', 'ls'],
        ['ops', 'sq', 'board'],
      ]) {
        expect((await runCli(sandbox, args)).status).toBe(1);
      }
      for (const name of ['squad', 'sq']) {
        for (const args of [[name], [name, 'ls']]) {
          const retired = await runCli(sandbox, args);
          expect(retired.status).not.toBe(0);
          expect(retired.stderr).toContain(`renamed to tmt ops ${name}\n`);
        }
      }
      for (const name of ['squd', 'sqq']) {
        const unknown = await runCli(sandbox, [name]);
        expect(unknown.status).not.toBe(0);
        expect(unknown.stderr).not.toMatch(/Similar command: (?:squad|sq)(?:\s|$)/);
      }
      const rootCompletion = await runCli(sandbox, ['__complete', '--', '']);
      expect(rootCompletion.status).toBe(0);
      const rootCandidates = rootCompletion.stdout.trim().split('\n');
      expect(rootCandidates).toContain('ops');
      expect(rootCandidates).not.toContain('squad');
      expect(rootCandidates).not.toContain('sq');
      const direct = { ...sandbox, cli: { executable: path.join(bin, 'tmt-ops'), args: [] } };
      expect((await runCli(direct, ['__complete', '--', ''])).stdout).toBe(
        'help\nhotkeys\nlimits\nplaybook\nskill\nsquad\nui\n'
      );
    });
  });

  it('prints exactly ops <version> for --version and -V, directly and through tmt', async () => {
    await withSandbox(async (sandbox) => {
      const bin = installSquad(sandbox);
      expect(squadVersion).toBe('0.1.0-dev');
      const direct = { ...sandbox, cli: { executable: path.join(bin, 'tmt-ops'), args: [] } };
      for (const [target, args] of [
        [direct, ['--version']],
        [direct, ['-V']],
        [sandbox, ['ops', '--version']],
      ] as const) {
        const result = await runCli(target, [...args]);
        expect(result, args.join(' ')).toMatchObject({
          status: 0,
          stdout: `ops ${squadVersion}\n`,
          stderr: '',
        });
      }
    });
  });

  it('behaves identically through tmt ops squad, tmt ops sq and both help paths', async () => {
    await withSandbox(async (sandbox) => {
      const bin = installSquad(sandbox);
      const pairs = [
        [
          ['ops', 'squad', '--help'],
          ['ops', 'sq', '--help'],
        ],
        [
          ['help', 'ops', 'squad'],
          ['help', 'ops', 'sq'],
        ],
        [
          ['ops', 'squad', 'status', '--json'],
          ['ops', 'sq', 'status', '--json'],
        ],
        [
          ['ops', 'squad', 'bogus'],
          ['ops', 'sq', 'bogus'],
        ],
        // `help <command>` prints exactly what `<command> --help` prints.
        [
          ['ops', 'help', 'hotkeys', 'install'],
          ['ops', 'hotkeys', 'install', '--help'],
        ],
        [
          ['ops', 'squad', 'help', 'bogus'],
          ['ops', 'sq', 'help', 'bogus'],
        ],
      ];
      for (const [long, short] of pairs) {
        const [a, b] = [await runCli(sandbox, long), await runCli(sandbox, short)];
        expect({ status: b.status, stdout: b.stdout, stderr: b.stderr }).toEqual({
          status: a.status,
          stdout: a.stdout,
          stderr: a.stderr,
        });
      }
      const help = await runCli(sandbox, ['ops', 'squad', '--help']);
      expect(help.stdout).toContain('Usage: tmt ops squad [OPTIONS] [COMMAND]');
      const routed = await runCli(sandbox, ['ops', 'help', 'hotkeys', 'install']);
      expect(routed.status).toBe(0);
      expect(routed.stdout).toContain('Usage: tmt ops hotkeys install [OPTIONS]');
      expect(routed.stdout).toContain('\nExamples:\n  # See the bindings and the line');
      const unknown = await runCli(sandbox, ['ops', 'squad', 'help', 'bogus']);
      expect(unknown.status).toBe(1);
      expect(unknown.stderr).toContain("unrecognized subcommand 'bogus'");
      // Without --squad the shape never depends on how many squads exist.
      const none = await squad(sandbox, ['status']);
      expect(none).toMatchObject({
        status: 0,
        body: { squads: [], you: { name: loginName(), source: 'recorded' } },
      });
      expect((await runCli(sandbox, ['ops', 'sq', 'ls'])).stdout).toBe(
        'No squad exists yet.\nhint: tmt ops squad init <name>\n'
      );
      const named = await squad(sandbox, ['status', '--squad', 'product']);
      expect(named).toMatchObject({ status: 1, body: { error: { code: 'SQUAD_NOT_FOUND' } } });
      // Completion v1: core invokes `tmt-<name> __complete -- <words>` directly.
      const completions = [];
      for (const name of ['tmt-ops']) {
        const direct = { ...sandbox, cli: { executable: path.join(bin, name), args: [] } };
        completions.push(await runCli(direct, ['__complete', '--', 's']));
      }
      expect(completions[0].stdout).toBe('skill\nsquad\n');
      const shipped = (file: string) =>
        readFileSync(
          fileURLToPath(
            new URL(`../../../extensions/tmt-ops/skills/tmt-ops/${file}`, import.meta.url)
          ),
          'utf8'
        );
      const skill = await runCli(sandbox, ['ops', 'skill', 'show']);
      expect(skill.stdout).toBe(shipped('SKILL.md'));
      const appearance = await runCli(sandbox, ['ops', 'skill', 'show', 'appearance']);
      expect(appearance.stdout).toContain('`ctrl-r` refreshes without discarding entered text');
      expect(appearance.stdout).toContain('an explicit `f5 = "refresh"` binding');
      expect(appearance.stdout).not.toContain('Ctrl-R');
      expect(appearance.stdout).toBe(shipped('references/appearance.md'));
    });
  });

  it('has no JSON form for help or version, answering like Core', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      for (const args of [
        ['ops', '--help'],
        ['ops', '-h'],
        ['ops', 'help', 'squad', 'ls'],
        ['ops', 'squad', 'ls', '--help'],
        ['ops', 'sq', 'help', 'ls'],
        ['ops', '--version'],
        ['ops', '-V'],
        ['ops'],
      ]) {
        const result = await runCli(sandbox, [...args, '--json']);
        const label = args.join(' ');
        expect(result.status, label).toBe(1);
        expect(result.stderr, label).toBe('');
        expect(JSON.parse(result.stdout), label).toEqual({
          error: { code: 'JSON_UNSUPPORTED', message: 'This command does not support --json.' },
        });
      }
      // Human help and version are unchanged.
      expect((await runCli(sandbox, ['ops', '-V'])).stdout).toMatch(/^ops \d/);
      expect((await runCli(sandbox, ['ops', 'sq', 'ls', '--help'])).status).toBe(0);
    });
  });

  it('keeps the offending argument in a JSON usage error and exits 1 like Core', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      for (const args of [
        ['ops', 'squad', 'ls', '--bogus', '--json'],
        ['ops', '--json', 'squad', 'ls', '--bogus'],
      ]) {
        const result = await runCli(sandbox, args);
        expect(result.status).toBe(1);
        expect(result.stderr).toBe('');
        const body = JSON.parse(result.stdout);
        expect(body.error.code).toBe('USAGE_ERROR');
        expect(body.error.message).toContain("unexpected argument '--bogus' found");
        expect(body.error.message).toContain('Usage: tmt ops squad ls');
        expect(Object.keys(body)).toEqual(['error']);
      }
      const unknown = await runCli(sandbox, ['ops', 'squad', 'nosuch', '--json']);
      expect(unknown.status).toBe(1);
      expect(JSON.parse(unknown.stdout).error.message).toContain(
        "unrecognized subcommand 'nosuch'"
      );
      // The human form keeps clap's text and its pointer to help, with the same exit code.
      const human = await runCli(sandbox, ['ops', 'squad', 'ls', '--bogus']);
      expect(human.status).toBe(1);
      expect(human.stdout).toBe('');
      expect(human.stderr).toContain("unexpected argument '--bogus' found");
      expect(human.stderr).toContain("For more information, try '--help'.");
    });
  });

  it('lists and edits view layers through real dispatch without changing workflow state', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      await identity(sandbox, 'worker');
      expect((await squad(sandbox, ['init', 'product'])).status).toBe(0);
      expect((await squad(sandbox, ['add', 'worker', '--squad', 'product'])).status).toBe(0);
      const file = path.join(sandbox.globalDir, 'ops.toml');
      const original =
        "# untouched\n[squad.product]\nlayout = 'crew'\n[squad.product.board]\nview = 'focus' # own\n";
      writeFileSync(file, original);
      const before = await squad(sandbox, ['ls', '--squad', 'product']);
      const metadata = observe(sandbox).metadata;
      const aliases = await Promise.all(
        ['view', 'view ls', 'view list'].map((words) => squad(sandbox, words.split(' ')))
      );
      expect(aliases[0]).toEqual(aliases[1]);
      expect(aliases[1]).toEqual(aliases[2]);
      expect(aliases[0].body.views.map((view: { name: string }) => view.name)).toEqual([
        'members',
        'team',
        'focus',
        'notes',
        'detail',
        'wide',
      ]);
      expect((await runCli(sandbox, ['ops', 'sq', 'view', 'ls'])).stdout).toContain('VIEWS 6');
      expect((await squad(sandbox, ['view', 'set', 'notes', '--squad', 'product'])).status).toBe(0);
      expect(readFileSync(file, 'utf8')).toBe(
        original.replace("view = 'focus' # own", 'view = "notes" # own')
      );
      const after = await squad(sandbox, ['ls', '--squad', 'product']);
      expect(after).toEqual(before);
      expect(observe(sandbox).metadata).toEqual(metadata);
      expect((await squad(sandbox, ['view', 'set', 'detail'])).status).toBe(0);
      expect(
        (await squad(sandbox, ['view', 'ls', '--squad', 'product'])).body.effective
      ).toMatchObject({ view: 'notes', source: 'squad', layout: 'crew' });
      expect((await squad(sandbox, ['view', 'rm', '--squad', 'product'])).status).toBe(0);
      expect(
        (await squad(sandbox, ['view', 'ls', '--squad', 'product'])).body.effective
      ).toMatchObject({ view: 'detail', source: 'board' });
      expect((await squad(sandbox, ['view', 'rm'])).status).toBe(0);
      expect(readFileSync(file, 'utf8')).toBe(
        original.replace("view = 'focus' # own\n", '').replace('[squad.product.board]\n', '')
      );
      expect(
        (await squad(sandbox, ['view', 'ls', '--squad', 'product'])).body.effective
      ).toMatchObject({ view: 'members', source: 'default', layout: 'crew' });
      expect(
        (await squad(sandbox, ['config', 'set', 'board.view', 'team', '--squad', 'product'])).status
      ).toBe(0);
      expect(
        (await squad(sandbox, ['view', 'ls', '--squad', 'product'])).body.effective
      ).toMatchObject({ view: 'team', source: 'squad', layout: 'crew' });
      expect(await squad(sandbox, ['ls', '--squad', 'product'])).toEqual(before);
      expect(observe(sandbox).metadata).toEqual(metadata);
      expect((await squad(sandbox, ['view', 'rm', '--squad', 'product'])).status).toBe(0);
      const custom = original.replace("view = 'focus' # own", "panes = ['rows', 'notes'] # own");
      writeFileSync(file, custom);
      const refused = await squad(sandbox, ['view', 'set', 'wide', '--squad', 'product']);
      expect(refused).toMatchObject({ status: 1, body: { error: { code: 'SQUAD_VIEW_CUSTOM' } } });
      expect(readFileSync(file, 'utf8')).toBe(custom);
      expect((await squad(sandbox, ['view', 'set', 'bogus'])).body.error.code).toBe(
        'SQUAD_VIEW_UNKNOWN'
      );
      const help = await runCli(sandbox, ['ops', 'sq', 'view', 'set', '--help']);
      expect(help.stdout).toContain('Usage: tmt ops squad view set');
      expect(help.stdout).toContain('hand-written board.layout or panes');
    });
  });

  it('keeps working when the global theme is wrong', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      mkdirSync(sandbox.globalDir, { recursive: true });
      // Squad finds ops.toml through tmt config show; a bad theme must not
      // stop it (the theme is presentation, reported by config show).
      writeFileSync(sandbox.globalConfig, JSON.stringify({ theme: { waiting: 'orange' } }));
      const none = await squad(sandbox, ['ls']);
      expect(none).toMatchObject({
        status: 0,
        body: { squads: [], you: { name: loginName(), source: 'recorded' } },
      });
      expect((await runCli(sandbox, ['ops', 'squad', 'init', 'product', '--json'])).status).toBe(0);
      const listed = await squad(sandbox, ['ls']);
      expect(listed.status).toBe(0);
      expect(listed.body.squads[0].squad.name).toBe('product');
    });
  });

  it('follows a renamed user through user.name, with hooks off and then on', async () => {
    await withSandbox(async (sandbox) => {
      const bin = installSquad(sandbox);
      const ada = await identity(sandbox, 'ada');
      const userName = async () =>
        (
          parseWholeStdout(await runCli(sandbox, ['config', 'show', '--json'])).resolved as {
            user: { name: string };
          }
        ).user.name;
      const you = async () => (await squad(sandbox, ['status'])).body.you;
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'ada'])).status).toBe(0);
      expect(await userName()).toBe('ada');
      expect(await you()).toEqual({ id: ada, name: 'ada', source: 'recorded' });

      // Hooks off: user.name keeps the old name until the user sets the new one.
      expect((await runCli(asUser(sandbox), ['rename', 'ada', 'ada-2', '--json'])).status).toBe(0);
      expect(await userName()).toBe('ada');
      expect((await squad(asUser(sandbox), ['me', 'ada-2'])).body.me).toEqual({
        id: ada,
        name: 'ada-2',
      });
      expect(await userName()).toBe('ada-2');
      expect(await you()).toEqual({ id: ada, name: 'ada-2', source: 'recorded' });

      // Hooks on: the rename observation follows the user at once.
      const capabilities = await runCli(sandbox, ['ops', '__tmt-hooks', '1', 'capabilities']);
      expect(capabilities.stdout).toBe('TMT-HOOKS/1\nlifecycle_observations_v1\ncontext_v1\n');
      const enabled = await runCli(sandbox, ['extension', 'hooks', 'enable', 'ops', '--json']);
      expect(enabled.status, enabled.stdout + enabled.stderr).toBe(0);
      expect(realpathSync(path.join(bin, 'tmt-ops'))).toBe(realpathSync(squadExecutable));
      expect((await runCli(asUser(sandbox), ['rename', 'ada-2', 'ada-3', '--json'])).status).toBe(
        0
      );
      expect(await userName()).toBe('ada-3');
      expect(await you()).toEqual({ id: ada, name: 'ada-3', source: 'recorded' });

      // Someone else's rename leaves the setting alone.
      await identity(sandbox, 'sol');
      expect((await runCli(sandbox, ['rename', 'sol', 'sol-2', '--json'])).status).toBe(0);
      expect(await userName()).toBe('ada-3');
    });
  });

  it('carries an ops.toml me into user.name once and drops it', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const ben = await identity(sandbox, 'Ben');
      const squadToml = path.join(sandbox.globalDir, 'ops.toml');
      const user = '# mine\n[squad.product]\nlayout = "crew" # keep\n';
      // The UUID decides, as it did when ops.toml owned the user: the stale name is ignored.
      writeFileSync(squadToml, `me = "stale"\nme_id = "${ben}"\n${user}`);
      const shown = await squad(asUser(sandbox), ['me']);
      expect(shown.body).toMatchObject({
        action: 'show',
        me: { id: ben, name: 'Ben' },
        source: 'recorded',
      });
      expect(readOpsConfig(squadToml)).toBe(user);
      const config = parseWholeStdout(await runCli(sandbox, ['config', 'show', '--json']));
      expect(config.resolved).toMatchObject({ user: { name: 'Ben' } });
      expect(config.sources).toMatchObject({ user: { name: 'global' } });
      // The migrated identity is the person: Core's `user` entry is set, so Digest never holds it.
      const marked = await runCli(sandbox, [
        'identity',
        'meta',
        'list',
        '--identity',
        ben,
        '--json',
      ]);
      expect(JSON.parse(marked.stdout).metadata).toEqual({ user: 'true' });

      // A name Core already has wins over an older record.
      writeFileSync(squadToml, `me = "Ben"\nme_id = "${ben}"\n${user}`);
      expect(
        (await runCli(asUser(sandbox), ['config', 'set', 'user.name', 'Sol', '--global'])).status
      ).toBe(0);
      expect((await squad(asUser(sandbox), ['me'])).body.me.name).toBe('Sol');
      expect(readOpsConfig(squadToml)).toBe(user);
    });
  });

  it('initializes without asking; --me sets the user name before anything else', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      await identity(sandbox, 'Ben');
      const squadToml = path.join(sandbox.globalDir, 'ops.toml');
      const userName = async () =>
        (
          parseWholeStdout(await runCli(sandbox, ['config', 'show', '--json'])).sources as {
            user: { name: string };
          }
        ).user.name;

      // No --me and no terminal question: the room exists, ops.toml does not.
      const created = await squad(sandbox, ['init', 'product']);
      expect(created).toMatchObject({ status: 0, body: { created: true, me: null } });
      expect(observe(sandbox).rooms).toEqual([{ name: 'squad-product', retired: 0 }]);
      expect(existsSync(squadToml)).toBe(false);
      const text = await runCli(sandbox, ['ops', 'sq', 'init', 'reviews']);
      expect(text).toMatchObject({ status: 0, stderr: '' });
      expect(text.stdout).toBe('✓ Created squad reviews (room squad-reviews)\n');
      expect(await userName()).toBe('default');

      // A bad --me or squad name changes nothing.
      const invalid = await squad(asUser(sandbox), ['init', 'docs', '--me', '%1']);
      expect(invalid.status).toBe(1);
      expect(
        (await squad(asUser(sandbox), ['init', 'Product', '--me', 'Ben'])).body.error.code
      ).toBe('SQUAD_NAME_INVALID');
      expect(observe(sandbox).rooms.map((room) => room.name)).toEqual([
        'squad-product',
        'squad-reviews',
      ]);
      expect(await userName()).toBe('default');

      const recorded = await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben']);
      expect(recorded).toMatchObject({ status: 0, body: { created: false, me: 'Ben' } });
      expect(await userName()).toBe('global');
      expect(existsSync(squadToml)).toBe(false);
    });
  });

  it('shows and sets who you are with sq me, never asking', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const ben = await identity(sandbox, 'Ben');
      await squad(sandbox, ['init', 'product']);

      // Nothing set: Core's default, the OS login name, is you.
      const login = loginName();
      const first = await squad(sandbox, ['me']);
      expect(first.body).toMatchObject({
        action: 'show',
        me: { name: login },
        source: 'recorded',
      });
      const firstText = await runCli(sandbox, ['ops', 'sq', 'me']);
      expect(firstText.stdout).toBe(`You are ${login} (user.name in Core).\n`);
      expect((await squad(sandbox, ['status'])).body.you).toEqual({
        id: first.body.me.id,
        name: login,
        source: 'recorded',
      });
      expect((await runCli(sandbox, ['ops', 'sq', 'status'])).stdout).not.toContain('◆ needs');

      // Setting the name is tmt config set user.name; an existing saved identity is adopted.
      const set = await squad(asUser(sandbox), ['me', 'Ben']);
      expect(set.body).toMatchObject({
        action: 'set',
        me: { id: ben, name: 'Ben' },
        source: 'recorded',
      });
      expect(set.body.path).toBeUndefined();
      const shown = await runCli(sandbox, ['ops', 'sq', 'me']);
      expect(shown.stdout).toBe('You are Ben (user.name in Core).\n');
      // Core marks the user as a person, so Digest never holds their messages.
      const metadata = async (id: string) =>
        JSON.parse(
          (await runCli(sandbox, ['identity', 'meta', 'list', '--identity', id, '--json'])).stdout
        ).metadata;
      expect(await metadata(ben)).toEqual({ user: 'true' });
      const sol = await identity(sandbox, 'Sol');
      expect(await metadata(sol), 'only the user is marked').toEqual({});
      const bad = await squad(asUser(sandbox), ['me', '%1']);
      expect(bad).toMatchObject({ status: 1, body: { error: { code: 'ERROR' } } });
      expect((await squad(sandbox, ['me'])).body.me).toEqual({ id: ben, name: 'Ben' });

      // The old --clear is gone: a global setting has no unset, and the record lives in Core.
      expect((await runCli(sandbox, ['ops', 'sq', 'me', '--clear'])).status).not.toBe(0);
    });
  });

  it('has no conversation or annotate commands: they are core verbs or board-only', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const ids: Record<string, string> = {};
      for (const name of ['Ben', 'Sol', 'auth-fix']) ids[name] = await identity(sandbox, name);
      await squad(sandbox, ['init', 'product']);
      await squad(sandbox, ['lead', 'Sol', '--yes']);
      await squad(sandbox, ['add', 'auth-fix']);
      await squad(asUser(sandbox), ['me', 'Ben']);
      const help = await runCli(sandbox, ['ops', 'sq', '--help']);
      expect(help.status).toBe(0);

      // Talking and answering are core's (tmt talk, tmt answer); annotating is
      // the board's `a` key and has no command. None of them is a Squad
      // command, none is advertised, and none sends anything.
      for (const command of ['talk', 'reply', 'replies', 'annotate']) {
        const json = await squad(sandbox, [command, 'auth-fix', 'hello']);
        expect(json.status, command).toBe(1);
        const human = await runCli(sandbox, ['ops', 'sq', command, 'auth-fix', 'hello']);
        expect(human.status, command).toBe(1);
        expect(human.stdout, command).toBe('');
        expect(human.stderr, command).toContain(`unrecognized subcommand '${command}'`);
        expect(help.stdout, command).not.toMatch(new RegExp(`^  ${command} `, 'm'));
      }
      const api = JSON.parse(
        (
          await runCli(sandbox, ['api'], {
            stdin: JSON.stringify({
              version: 1,
              operation: 'requests.list',
              input: { recipientId: ids['auth-fix'], limit: 50 },
            }),
          })
        ).stdout
      );
      expect(api.items).toHaveLength(0);
    });
  });

  it('keeps leadership separate from role and lead fields through legacy conversion and re-add', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const sol = await identity(sandbox, 'Sol');
      const rin = await identity(sandbox, 'Rin');
      const initialized = await squad(sandbox, ['init', 'product']);
      const room = initialized.body.squad.roomId;
      for (const id of [sol, rin]) {
        expect((await runCli(sandbox, ['room', 'join', room, '--identity', id])).status).toBe(0);
      }
      expect(
        (
          await runCli(sandbox, [
            'identity',
            'meta',
            'set',
            'squad.product.role',
            'lead',
            '--identity',
            sol,
          ])
        ).status
      ).toBe(0);
      const legacy = observe(sandbox);
      for (const read of [
        await squad(sandbox, ['ls', '--squad', 'product']),
        await ops(sandbox, ['ui', '--squad', 'product']),
      ]) {
        expect(read.status).toBe(0);
        expect(read.body.squad.lead.id).toBe(sol);
        expect(observe(sandbox)).toEqual(legacy);
      }

      expect(
        (await squad(sandbox, ['set', 'Sol', 'role=reviews every merge', 'lead=ordinary data']))
          .status
      ).toBe(0);
      let listing = await squad(sandbox, ['ls', '--squad', 'product']);
      expect(listing.body.squad.lead).toMatchObject({
        id: sol,
        fields: { role: 'reviews every merge', lead: 'ordinary data' },
      });
      expect(listing.body.squad.lead.fields).not.toHaveProperty('lead.marker');
      expect(observe(sandbox).metadata).toEqual(
        expect.arrayContaining([
          { identity: 'Sol', key: 'squad.product.lead.marker', value: 'true' },
        ])
      );
      const textListing = await runCli(sandbox, ['ops', 'sq', 'ls', '--squad', 'product']);
      expect(textListing.status).toBe(0);
      expect(textListing.stdout).not.toContain('lead.marker');
      expect((await squad(sandbox, ['set', 'Sol', 'role='])).status).toBe(0);
      listing = await squad(sandbox, ['ls', '--squad', 'product']);
      expect(listing.body.squad.lead.id).toBe(sol);
      expect(listing.body.squad.lead.fields).not.toHaveProperty('role');

      expect((await squad(sandbox, ['set', 'Rin', 'role=lead', 'lead=true'])).status).toBe(0);
      expect((await squad(sandbox, ['set', 'Sol', 'role=lead'])).status).toBe(0);
      listing = await squad(sandbox, ['ls', '--squad', 'product']);
      expect(listing.body.squad.lead.id).toBe(sol);
      expect(listing.body.sections[0].rows[0]).toMatchObject({
        id: rin,
        fields: { role: 'lead', lead: 'true' },
      });
      for (const row of [listing.body.squad.lead, ...listing.body.sections[0].rows]) {
        expect(row.fields).not.toHaveProperty('lead.marker');
      }
      expect(observe(sandbox).metadata).toEqual(
        expect.arrayContaining([
          { identity: 'Sol', key: 'squad.product.lead.marker', value: 'true' },
          { identity: 'Rin', key: 'squad.product.lead.marker', value: 'false' },
        ])
      );
      expect((await squad(sandbox, ['lead', 'Rin', '--yes'])).body.replaced).toEqual(['Sol']);
      listing = await squad(sandbox, ['ls', '--squad', 'product']);
      expect(listing.body.squad.lead).toMatchObject({
        id: rin,
        fields: { role: 'lead', lead: 'true' },
      });
      expect(listing.body.sections[0].rows[0]).toMatchObject({
        id: sol,
        fields: { role: 'lead', lead: 'ordinary data' },
      });

      const removed = await squad(sandbox, ['remove', 'Rin']);
      expect(removed.status).toBe(0);
      expect(removed.body.cleared.sort()).toEqual(['lead', 'lead.marker', 'role']);
      expect(
        observe(sandbox).metadata.filter(
          (row: { identity: string; key: string }) =>
            row.identity === 'Rin' && row.key === 'squad.product.lead.marker'
        )
      ).toEqual([]);
      expect((await squad(sandbox, ['add', 'Rin'])).status).toBe(0);
      listing = await squad(sandbox, ['ls', '--squad', 'product']);
      expect(listing.body.squad.lead).toBeNull();
      expect(
        listing.body.sections[0].rows.find((row: { id: string }) => row.id === rin).fields
      ).not.toHaveProperty('lead.marker');
    });
  });

  it('keeps a failed legacy conversion from mutating roles or demoting another legacy lead', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const sol = await identity(sandbox, 'Sol');
      const rin = await identity(sandbox, 'Rin');
      const initialized = await squad(sandbox, ['init', 'product']);
      for (const id of [sol, rin]) {
        expect(
          (await runCli(sandbox, ['room', 'join', initialized.body.squad.roomId, '--identity', id]))
            .status
        ).toBe(0);
        expect(
          (
            await runCli(sandbox, [
              'identity',
              'meta',
              'set',
              'squad.product.role',
              'lead',
              '--identity',
              id,
            ])
          ).status
        ).toBe(0);
      }
      // Fill only Sol's metadata: the extra marker cannot be persisted.
      const db = new Database(sandbox.database);
      try {
        const insert = db.prepare(
          'INSERT INTO identity_metadata (identity_id, key, value) VALUES (?, ?, ?)'
        );
        for (let i = 0; i < 63; i++) insert.run(sol, `squad.product.fixture${i}`, 'value');
      } finally {
        db.close();
      }
      expect((await squad(sandbox, ['set', 'Sol', 'fixture0=updated'])).status).toBe(0);
      const before = observe(sandbox);
      const previousLead = (await squad(sandbox, ['ls', '--squad', 'product'])).body.squad.lead.id;
      expect([sol, rin]).toContain(previousLead);
      const failed = await squad(sandbox, ['set', 'Sol', 'fixture0=not applied', 'role=reviewer']);
      expect(failed.status).toBe(1);
      expect(failed.body.error.code).toBe('IDENTITY_METADATA_INVALID');
      expect(observe(sandbox)).toEqual(before);
      const listing = await squad(sandbox, ['ls', '--squad', 'product']);
      expect(listing.body.squad.lead.id).toBe(previousLead);
      expect(observe(sandbox)).toEqual(before);
    });
  });

  it('masks pre-existing lead data before an addition and leaves a capped addition untouched', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const sol = await identity(sandbox, 'Sol');
      const rin = await identity(sandbox, 'Rin');
      expect((await squad(sandbox, ['init', 'product'])).status).toBe(0);
      for (const id of [sol, rin]) {
        expect(
          (
            await runCli(sandbox, [
              'identity',
              'meta',
              'set',
              'squad.product.role',
              'lead',
              '--identity',
              id,
            ])
          ).status
        ).toBe(0);
      }
      const db = new Database(sandbox.database);
      try {
        const insert = db.prepare(
          'INSERT INTO identity_metadata (identity_id, key, value) VALUES (?, ?, ?)'
        );
        for (let i = 0; i < 63; i++) insert.run(rin, `squad.product.fixture${i}`, 'value');
      } finally {
        db.close();
      }
      const before = observe(sandbox);
      const failed = await squad(sandbox, ['add', 'Rin']);
      expect(failed.status).toBe(1);
      expect(failed.body.results[0].error.code).toBe('IDENTITY_METADATA_INVALID');
      expect(observe(sandbox)).toEqual(before);
      expect((await squad(sandbox, ['add', 'Sol'])).status).toBe(0);
      const listing = await squad(sandbox, ['ls', '--squad', 'product']);
      expect(listing.body.squad.lead).toBeNull();
      expect(listing.body.sections[0].rows[0]).toMatchObject({
        id: sol,
        fields: { role: 'lead' },
      });
    });
  });

  it('leaves a capped old legacy lead as the only lead when replacement cannot record its marker', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const sol = await identity(sandbox, 'Sol');
      await identity(sandbox, 'Rin');
      const initialized = await squad(sandbox, ['init', 'product']);
      expect(
        (await runCli(sandbox, ['room', 'join', initialized.body.squad.roomId, '--identity', sol]))
          .status
      ).toBe(0);
      expect(
        (
          await runCli(sandbox, [
            'identity',
            'meta',
            'set',
            'squad.product.role',
            'lead',
            '--identity',
            sol,
          ])
        ).status
      ).toBe(0);
      // Reach core's real boundary through its public validation path.
      for (let i = 0; i < 63; i++) {
        const filled = await runCli(sandbox, [
          'identity',
          'meta',
          'set',
          `fixture${i}`,
          'value',
          '--identity',
          sol,
          '--json',
        ]);
        expect(filled.status).toBe(0);
      }
      const before = observe(sandbox);
      expect(before.metadata.filter((row) => row.identity === 'Sol')).toHaveLength(64);
      const overflow = await runCli(sandbox, [
        'identity',
        'meta',
        'set',
        'overflow',
        'value',
        '--identity',
        sol,
        '--json',
      ]);
      expect(overflow.status).toBe(1);
      const coreError = parseWholeStdout(overflow).error;
      expect(coreError).toMatchObject({ code: 'IDENTITY_METADATA_INVALID' });
      expect(observe(sandbox)).toEqual(before);
      const failed = await squad(sandbox, ['lead', 'Rin', '--yes']);
      expect(failed.status).toBe(1);
      expect(failed.body.error).toEqual(coreError);
      expect(observe(sandbox)).toEqual(before);
      const listing = await squad(sandbox, ['ls', '--squad', 'product']);
      expect(listing.body.squad.lead.id).toBe(sol);
      expect(listing.body.sections[0].rows).toEqual([]);
    });
  });

  it('retires row notes without deleting legacy metadata and still accepts an explicit clear', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      await identity(sandbox, 'coder');
      await squad(sandbox, ['init', 'product']);
      await squad(sandbox, ['add', 'coder']);
      expect(
        (
          await runCli(sandbox, [
            'identity',
            'meta',
            'set',
            'squad.product.note',
            'legacy summary',
            '--identity',
            'coder',
          ])
        ).status
      ).toBe(0);
      const before = observe(sandbox);
      const invalid = await squad(sandbox, ['set', 'coder', 'task=new task', 'note=new summary']);
      expect(invalid.status).toBe(1);
      expect(invalid.body.error).toMatchObject({ code: 'SQUAD_NOTE_RETIRED' });
      expect(invalid.body.error.message).toContain('tmt notes path --identity <member>');
      expect(invalid.body.error.message).toContain('task=');
      expect(invalid.body.error.message).toContain('pending=');
      expect(observe(sandbox)).toEqual(before);
      const human = await runCli(sandbox, ['ops', 'sq', 'set', 'coder', 'note=new summary']);
      expect(human.status).toBe(1);
      expect(human.stdout).toBe('');
      expect(human.stderr).toContain('error: The per-member note is retired');
      expect(human.stderr).toContain('hint: tmt notes path --identity <member>');
      expect(observe(sandbox)).toEqual(before);
      // A configured legacy note line cannot redisplay the retained metadata.
      writeFileSync(
        path.join(sandbox.globalDir, 'ops.toml'),
        '[squad.product]\nlayout = "crew"\n[squad.product.rows]\ncolumns = [{name = "member"}, {name = "note"}]\nlines = [["member"], ["", "note"]]\n'
      );
      const listed = await squad(sandbox, ['ls', '--squad', 'product']);
      expect(listed.status).toBe(0);
      const row = listed.body.sections[0].rows[0];
      expect(row).not.toHaveProperty('note');
      expect(row.fields).not.toHaveProperty('note');
      const text = await runCli(sandbox, ['ops', 'sq', 'ls', '--squad', 'product']);
      expect(text.status).toBe(0);
      expect(text.stdout).not.toContain('legacy summary');
      expect(text.stdout).not.toContain('note:');
      expect(observe(sandbox)).toEqual(before);
      const cleared = await squad(sandbox, ['set', 'coder', 'note=']);
      expect(cleared.status).toBe(0);
      expect(cleared.body.applied).toEqual(['squad.product.note']);
      expect(observe(sandbox).metadata).toEqual(
        before.metadata.filter((entry) => entry.key !== 'squad.product.note')
      );
      expect((await squad(sandbox, ['set', 'coder', 'note='])).status).toBe(0);
    });
  });

  it('manages lead and members through core rooms and namespaced metadata only', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      for (const name of ['Ben', 'Sol', 'Rin', 'auth-fix', 'docs-sweep'])
        await identity(sandbox, name);
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
      await runCli(sandbox, ['identity', 'meta', 'set', 'team', 'core', '--identity', 'auth-fix']);

      expect((await squad(sandbox, ['lead', 'Sol', '--yes'])).body.lead.name).toBe('Sol');
      const added = await squad(sandbox, ['add', 'auth-fix', 'docs-sweep', 'ghost']);
      expect(added.status).toBe(1);
      expect(added.body.results).toEqual([
        expect.objectContaining({ name: 'auth-fix', stateSet: 'working' }),
        expect.objectContaining({ name: 'docs-sweep', stateSet: 'working' }),
        { name: 'ghost', error: expect.objectContaining({ code: 'NAME_NOT_FOUND' }) },
      ]);
      const readded = await squad(sandbox, ['add', 'auth-fix']);
      expect(readded.body.results[0].stateSet).toBeNull();

      const before = observe(sandbox);
      const invalid = await squad(sandbox, ['set', 'auth-fix', 'state=blocked', 'Bad=x']);
      expect(invalid.body.error.code).toBe('SQUAD_FIELD_INVALID');
      expect(observe(sandbox)).toEqual(before);
      const outsider = await squad(sandbox, ['set', 'Rin', 'state=working']);
      expect(outsider.body.error.code).toBe('SQUAD_NOT_MEMBER');
      const set = await squad(sandbox, [
        'set',
        'auth-fix',
        'state=blocked',
        'pending=approve the token rotation plan',
      ]);
      expect(set.body.applied).toEqual(['squad.product.state', 'squad.product.pending']);

      writeFileSync(
        path.join(sandbox.globalDir, 'ops.toml'),
        'me = "Ben"\n[squad.product]\nlayout = "crew"\n'
      );
      const status = await squad(sandbox, ['ls', '--squad', 'product']);
      expect(status.status).toBe(0);
      expect(status.body.squad).toMatchObject({
        name: 'product',
        layout: 'crew',
        lead: { name: 'Sol' },
        // The tab state the board colors, never carried by color alone (#507).
        attention: { state: 'waiting', waiting: 1, blocked: 1 },
      });
      expect(status.body.sections).toHaveLength(1);
      expect(status.body.sections[0].title).toBeNull();
      const rows = status.body.sections[0].rows;
      expect(rows.map((row: { name: string }) => row.name)).toEqual(['auth-fix', 'docs-sweep']);
      expect(rows[0]).toMatchObject({
        state: 'blocked',
        pending: 'approve the token rotation plan',
        presence: 'offline',
        fields: { state: 'blocked' },
      });
      expect(rows[1]).toMatchObject({ state: 'working', pending: null });
      expect(rows[0]).not.toHaveProperty('note');
      expect(rows[1]).not.toHaveProperty('note');
      // The lead skill documents this row shape; it must not drift silently.
      const skill = readFileSync(
        fileURLToPath(
          new URL('../../../extensions/tmt-ops/skills/tmt-ops/SKILL.md', import.meta.url)
        ),
        'utf8'
      );
      const documented = skill.slice(skill.indexOf('- Each row has'), skill.indexOf('- Every row'));
      const documentedFields = [...documented.matchAll(/`([a-z][A-Za-z]*)`/g)]
        .map((match) => match[1])
        .filter((field) => !['active', 'offline', 'unknown'].includes(field));
      expect(documentedFields.sort()).toEqual(
        Object.keys(rows[0])
          .filter((key) => !['colors', 'digest'].includes(key))
          .sort()
      );
      const views = readFileSync(
        fileURLToPath(
          new URL('../../../extensions/tmt-ops/skills/tmt-ops/references/views.md', import.meta.url)
        ),
        'utf8'
      );
      expect(views).toContain('- A row has the optional `colors` key');
      expect(skill).toContain('- A row has the optional `digest` object');
      expect(Object.keys(rows[0].digest).sort()).toEqual([
        'active',
        'digestUntilMs',
        'heldCount',
        'remainingMs',
      ]);
      expect(rows[0].digest).toEqual({
        active: false,
        digestUntilMs: 0,
        remainingMs: 0,
        heldCount: 0,
      });
      expect(rows[0].colors).toEqual({ state: 'blocked' });
      expect(rows[1].colors).toEqual({ state: 'working' });
      const nested = skill.slice(skill.indexOf('- Every row'), skill.indexOf('- A row with'));
      const ageFields = [...nested.matchAll(/`([a-z][A-Za-z]*)`/g)]
        .map((match) => match[1])
        .filter(
          (field) =>
            !['staleness', 'state', 'disabled', 'unknown', 'fresh', 'stale', 'ls'].includes(field)
        );
      expect(['state', ...ageFields].sort()).toEqual(Object.keys(rows[0].staleness).sort());
      expect(Object.keys(status.body.squad.notesStaleness).sort()).toEqual(
        Object.keys(rows[0].staleness).sort()
      );
      expect(Object.keys(status.body.squad).sort()).toEqual([
        'attention',
        'idleAlert',
        'layout',
        'lead',
        'name',
        'notesStaleness',
        'roomId',
      ]);
      // The idle alert is off until set; no row carries a mark, and none is null.
      expect(status.body.squad.idleAlert).toEqual({ enabled: false, afterMs: 1_800_000 });
      expect(JSON.stringify(status.body)).not.toContain('"idleAlert":null');
      expect(rows[0]).not.toHaveProperty('idleAlert');
      expect(rows[1]).not.toHaveProperty('idleAlert');
      // Without a terminal, the board is exactly status, in text and JSON.
      const statusText = await runCli(sandbox, ['ops', 'squad', 'status']);
      expect(await runCli(sandbox, ['ops', 'ui'])).toEqual(statusText);
      expect((await ops(sandbox, ['ui', '--squad', 'product'])).body).toEqual(status.body);
      const text = await runCli(sandbox, ['ops', 'sq', 'status']);
      // One leading mark: ◆ when the member waits on you; the state has its column.
      expect(text.stdout).toMatch(
        /\n {2}◆ {2}auth-fix +blocked +waiting on you: approve the token rotation plan/
      );

      expect((await squad(sandbox, ['set', 'auth-fix', 'pending='])).status).toBe(0);
      expect((await squad(sandbox, ['lead', 'Rin', '--yes'])).body.replaced).toEqual(['Sol']);
      const removed = await squad(sandbox, ['remove', 'auth-fix']);
      expect(removed.body.cleared.sort()).toEqual(['state']);
      expect((await squad(sandbox, ['remove', 'auth-fix'])).body.cleared).toEqual([]);

      const after = observe(sandbox);
      expect(after.members).toEqual([
        { room: 'squad-product', identity: 'Rin' },
        { room: 'squad-product', identity: 'Sol' },
        { room: 'squad-product', identity: 'docs-sweep' },
      ]);
      expect(after.metadata).toEqual([
        { identity: 'Rin', key: 'squad.product.lead.marker', value: 'true' },
        { identity: 'Sol', key: 'squad.product.lead.marker', value: 'false' },
        { identity: 'auth-fix', key: 'team', value: 'core' },
        { identity: 'docs-sweep', key: 'squad.product.state', value: 'working' },
      ]);
      expect(after.rooms).toEqual([{ name: 'squad-product', retired: 0 }]);
    });
  }, 30_000);

  it('changes a squad lead and its rights together, only with a yes, and keeps former leads as members', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const ids: Record<string, string> = {};
      for (const name of ['Ben', 'Sol', 'Rin', 'External'])
        ids[name] = await identity(sandbox, name);
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
      expect((await squad(sandbox, ['init', 'reviews'])).status).toBe(0);
      const initial = await runCli(sandbox, [
        'orch',
        'leads',
        'set',
        'External',
        '--yes',
        '--json',
      ]);
      expect(initial.status, initial.stderr + initial.stdout).toBe(0);
      const coreLeads = async () => {
        const read = await runCli(sandbox, ['api'], {
          stdin: JSON.stringify({
            version: 1,
            operation: 'orchestration.read',
            input: { view: 'talks', limit: 1 },
          }),
        });
        expect(read.status, read.stderr + read.stdout).toBe(0);
        return (JSON.parse(read.stdout).leads as { identityId: string }[])
          .map((row) => row.identityId)
          .sort();
      };
      const beforeProposal = observe(sandbox);
      const proposed = await squad(sandbox, ['lead', 'Sol', '--squad', 'product']);
      expect(proposed.status, proposed.stderr).toBe(1);
      expect(proposed.body).toMatchObject({ lead: null, changed: false });
      expect(proposed.body.coreLeads).toMatchObject({
        status: 'preview',
        preview: { requiresConsent: true, mutation: { kind: 'leads.set', identityIds: [ids.Sol] } },
        before: [{ identityId: ids.External, name: 'External' }],
        after: [{ identityId: ids.Sol, name: 'Sol' }],
      });
      expect(await coreLeads()).toEqual([ids.External]);
      expect(observe(sandbox)).toEqual(beforeProposal);
      expect(
        (await squad(sandbox, ['lead', 'Sol', '--squad', 'product', '--yes'])).body
      ).toMatchObject({ lead: { id: ids.Sol }, changed: true, coreLeads: { status: 'applied' } });
      expect(await coreLeads()).toEqual([ids.Sol]);
      const published = await squad(sandbox, ['lead', 'Rin', '--squad', 'reviews', '--yes']);
      expect(published.status, published.stderr).toBe(0);
      expect(published.body.coreLeads).toMatchObject({
        status: 'applied',
        result: { requiresConsent: false, changed: true },
      });
      expect(await coreLeads()).toEqual([ids.Sol, ids.Rin].sort());
      // A shared lead has one Core UUID, and clearing one squad keeps the other.
      expect((await squad(sandbox, ['lead', 'Sol', '--squad', 'reviews', '--yes'])).status).toBe(0);
      expect(await coreLeads()).toEqual([ids.Sol]);
      expect((await squad(sandbox, ['lead', '--none', '--squad', 'product', '--yes'])).status).toBe(
        0
      );
      expect(await coreLeads()).toEqual([ids.Sol]);
      const clearPreview = await squad(sandbox, ['lead', '--none', '--squad', 'reviews']);
      expect(clearPreview.status).toBe(1);
      expect(clearPreview.body.lead.id).toBe(ids.Sol);
      expect(clearPreview.body.coreLeads.preview.mutation.identityIds).toEqual([]);
      expect(await coreLeads()).toEqual([ids.Sol]);
      expect((await squad(sandbox, ['lead', '--none', '--squad', 'reviews', '--yes'])).status).toBe(
        0
      );
      expect(await coreLeads()).toEqual([]);
      const product = (await squad(sandbox, ['ls', '--squad', 'product'])).body;
      const reviews = (await squad(sandbox, ['ls', '--squad', 'reviews'])).body;
      expect(product.squad.lead).toBeNull();
      expect(reviews.squad.lead).toBeNull();
      expect(JSON.stringify(product.sections)).toContain(ids.Sol);
      expect(JSON.stringify(reviews.sections)).toContain(ids.Rin);
      expect(JSON.stringify(reviews.sections)).toContain(ids.Sol);
    });
  }, 120_000);

  it('keeps the lead of a squad and its rights the same for every caller and answer', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const ids: Record<string, string> = {};
      for (const name of ['Ben', 'Sol', 'Rin', 'worker']) ids[name] = await identity(sandbox, name);
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
      expect((await squad(sandbox, ['add', 'Rin', 'worker'])).status).toBe(0);
      expect((await squad(sandbox, ['lead', 'Sol', '--yes'])).status).toBe(0);
      const rights = async () => {
        const read = await runCli(sandbox, ['api'], {
          stdin: JSON.stringify({
            version: 1,
            operation: 'orchestration.read',
            input: { view: 'talks', limit: 1 },
          }),
        });
        expect(read.status, read.stderr + read.stdout).toBe(0);
        return (JSON.parse(read.stdout).leads as { identityId: string }[]).map(
          (row) => row.identityId
        );
      };
      const world = async () => ({ store: observe(sandbox), rights: await rights() });

      // Only who asks and what Core answers are synthetic; the rest is the sandbox's own CLI.
      const shim = path.join(sandbox.root, 'asking-core');
      await writeExecutable(
        shim,
        `#!/usr/bin/env python3
import json,os,sys,subprocess
args=sys.argv[1:]
who=os.environ.get('ASKING')
if who and args[0]=='whoami':
 print(json.dumps({'bound':True,'id':who,'name':os.environ['ASKING_NAME'],'lifetime':'saved'})); sys.exit(0)
body=sys.stdin.buffer.read() if args[0]=='api' else None
late=os.environ.get('LATE')
if late and body and json.loads(body).get('operation')=='orchestration.write' and json.loads(body)['input'].get('phase')=='apply':
 print(json.dumps({'error':{'code':'STORAGE_NOT_WRITABLE','message':'The store is read-only.'}})); sys.exit(1)
if late=='stuck' and args[:2]==['identity','meta'] and args[2] in ('set','rm'):
 with open(os.environ['STUCK'],'a+') as file:
  file.write('x'); file.flush(); file.seek(0); writes=len(file.read())
 # Both marker writes of the change pass; every write of the way back fails.
 if writes>2:
  print(json.dumps({'error':{'code':'STORAGE_NOT_WRITABLE','message':'The store is read-only.'}})); sys.exit(1)
sys.exit(subprocess.run([${JSON.stringify(sandbox.cli.executable)}]+args,input=body).returncode)
`,
        0o700
      );
      const asking = (args: string[], env: Record<string, string>) =>
        runCli(
          {
            ...sandbox,
            cli: { executable: squadExecutable, args: [] },
            env: { ...sandbox.env, TMT_EXECUTABLE: shim, ...env },
          },
          ['squad', ...args]
        );
      const as = (name: string) => ({ ASKING: ids[name]!, ASKING_NAME: name });

      // A member makes itself lead: nothing changes, and it learns who can.
      const before = await world();
      const own = ['lead', 'worker', '--squad', 'product', '--yes'];
      const refused = await asking(own, as('worker'));
      expect(refused.status).toBe(1);
      expect(refused.stderr).toContain(
        'Not changed: worker cannot make itself the lead of product. Only a current lead (Sol) or the user can, in their own terminal\nhint: tmt ops squad lead worker --squad product --yes\n'
      );
      const refusedJson = await asking([...own, '--json'], as('worker'));
      expect(refusedJson.status).toBe(1);
      expect(JSON.parse(refusedJson.stdout)).toMatchObject({
        changed: false,
        lead: { id: ids.Sol },
        coreLeads: { status: 'failed', error: { code: 'ORCH_NOT_PERMITTED' } },
      });
      expect(await world()).toEqual(before);

      // Core refuses at the last moment: the squad is put back.
      const late = await asking(['lead', 'Rin', '--yes'], { ...as('Sol'), LATE: 'refuse' });
      expect(late.status).toBe(1);
      expect(late.stderr).toContain('Not changed: ');
      expect(late.stderr).toContain('The squad was put back as it was.');
      expect(await world()).toEqual(before);

      // A current lead hands over; the former lead stays a member without rights.
      const handed = await asking(['lead', 'Rin', '--yes'], as('Sol'));
      expect(handed.status, handed.stderr).toBe(0);
      const after = await world();
      expect(after.rights).toEqual([ids.Rin]);
      expect(after.store.members).toEqual(before.store.members);
      expect((await asking(['lead', 'Sol', '--yes'], as('Sol'))).status).toBe(1);
      expect(await world()).toEqual(after);

      // The user in a terminal: "no" changes nothing, "y" changes both.
      const terminal = async (answer: string) => {
        const peer = spawnSync(
          'python3',
          [
            '-c',
            `import os,pty,sys,select,time
pid,fd=pty.fork()
if pid==0: os.execvp(sys.argv[2],sys.argv[2:])
out=b'';sent=False;end=time.time()+60
while time.time()<end:
 if select.select([fd],[],[],1)[0]:
  try: data=os.read(fd,65536)
  except OSError: break
  if not data: break
  out+=data
  if not sent and b'[y/N]' in out: os.write(fd,sys.argv[1].encode()+b'\\r'); sent=True
sys.stdout.buffer.write(out); sys.exit(os.waitstatus_to_exitcode(os.waitpid(pid,0)[1]))`,
            answer,
            squadExecutable,
            'squad',
            'lead',
            'Sol',
          ],
          {
            env: { ...sandbox.env, TMT_EXECUTABLE: sandbox.cli.executable, TERM: 'xterm' },
            encoding: 'utf8',
            timeout: 90_000,
          }
        );
        return { status: peer.status, screen: peer.stdout };
      };
      const no = await terminal('n');
      expect(no.screen).toContain('Sol becomes the lead of product.');
      expect(no.screen).toContain("Loses a lead's rights: Rin");
      expect(no.status).toBe(1);
      expect(await world()).toEqual(after);
      const yes = await terminal('y');
      expect(yes.status, yes.screen).toBe(0);
      expect((await world()).rights).toEqual([ids.Sol]);

      // An older store where the two differ: reading says so and repairs nothing.
      const marker = 'squad.product.lead.marker';
      const mark = (name: string, value: string) =>
        runCli(sandbox, ['identity', 'meta', 'set', marker, value, '--identity', ids[name]!]);
      expect((await mark('Sol', 'false')).status).toBe(0);
      expect((await mark('worker', 'true')).status).toBe(0);
      const different = await world();
      const shown = await runCli(sandbox, ['ops', 'squad', 'ls', '--squad', 'product']);
      expect(shown.stdout).toContain('lead ! worker (without rights)');
      const repair = 'tmt ops squad lead worker --squad product --yes';
      expect(shown.stdout).toContain(repair);
      expect(
        (await squad(sandbox, ['ls', '--squad', 'product'])).body.squad.leadRights
      ).toMatchObject({ status: 'missing', command: repair });
      // The marked lead cannot give itself the rights.
      const self = await asking(repair.split(' ').slice(3), as('worker'));
      expect(self.status).toBe(1);
      expect(self.stderr).toContain(
        "The squad names it as lead, but it does not have a lead's rights"
      );
      expect(await world()).toEqual(different);
      expect((await runCli(sandbox, repair.split(' ').slice(1))).status).toBe(0);
      expect((await world()).rights).toEqual([ids.worker]);
      const repaired = await runCli(sandbox, ['ops', 'squad', 'ls', '--squad', 'product']);
      expect(repaired.stdout).not.toContain('without rights');

      // Even the way back fails: the answer names what differs and who repairs it.
      const stuck = await asking(['lead', 'Rin', '--yes'], {
        ...as('worker'),
        LATE: 'stuck',
        STUCK: path.join(sandbox.root, 'stuck'),
      });
      expect(stuck.status).toBe(1);
      expect(stuck.stderr).toContain('Only half changed: ');
      expect(stuck.stderr).toContain(`repairs it in their own terminal\nhint: ${repair}\n`);
    });
  }, 180_000);

  it('keeps one lead through changes at the same moment, removals and orch leads set', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const ids: Record<string, string> = {};
      for (const name of ['Ben', 'Sol', 'Rin', 'Ada']) ids[name] = await identity(sandbox, name);
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
      expect((await squad(sandbox, ['add', 'Sol', 'Rin', '--squad', 'product'])).status).toBe(0);
      const orch = (args: string[]) => runCli(sandbox, ['orch', 'leads', ...args]);
      const leads = async () =>
        (
          JSON.parse((await orch(['--json'])).stdout).leads as { name: string; squads: string[] }[]
        ).map(({ name, squads }) => ({ name, squads }));
      const listed = async () => (await squad(sandbox, ['ls', '--squad', 'product'])).body;
      const members = (document: Awaited<ReturnType<typeof listed>>) =>
        [
          document.squad.lead?.name,
          ...document.sections.flatMap((section: { rows: { name: string }[] }) =>
            section.rows.map((row) => row.name)
          ),
        ]
          .filter(Boolean)
          .sort();
      const text = (await orch([])).stdout;
      expect(text).toContain('No agent is a lead');

      // Two changes at the same moment: each wins completely or changes nothing.
      for (let round = 0; round < 4; round++) {
        const both = await Promise.all(
          ['Sol', 'Rin'].map((name) =>
            runCli(sandbox, ['ops', 'squad', 'lead', name, '--squad', 'product', '--yes'])
          )
        );
        expect(both.some((each) => each.status === 0)).toBe(true);
        for (const each of both.filter((one) => one.status !== 0)) {
          expect(each.stderr).toMatch(/at the same moment/);
        }
        const now = await listed();
        expect(now.squad.otherLeads).toBeUndefined();
        expect(now.squad.leadRights).toBeUndefined();
        expect(members(now)).toEqual(['Rin', 'Sol']);
        expect(await leads()).toEqual([{ name: now.squad.lead.name, squads: ['product'] }]);
      }

      // An old store with two leads shows both and heals with the next change.
      const marker = 'squad.product.lead.marker';
      for (const name of ['Sol', 'Rin']) {
        const set = ['identity', 'meta', 'set', marker, 'true', '--identity', ids[name]!];
        expect((await runCli(sandbox, set)).status).toBe(0);
      }
      const two = await listed();
      expect(members(two)).toEqual(['Rin', 'Sol']);
      expect(two.squad.leadRights).toMatchObject({ status: 'several' });
      const twoText = (await runCli(sandbox, ['ops', 'squad', 'ls', '--squad', 'product'])).stdout;
      expect(twoText).toContain('(one of 2 leads)');
      expect(twoText).toContain('The squad names 2 leads: ');
      expect((await squad(sandbox, ['lead', 'Sol', '--squad', 'product', '--yes'])).status).toBe(0);
      expect((await listed()).squad).toMatchObject({ lead: { name: 'Sol' } });
      expect((await listed()).squad.leadRights).toBeUndefined();

      // orch leads set names the squad lead it leaves out, before it saves.
      const before = observe(sandbox);
      const asked = await orch(['set', 'Ada']);
      expect(asked.status).toBe(1);
      expect(asked.stderr).toContain(
        "These squad leads lose a lead's rights: Sol (leads product)\n"
      );
      expect(asked.stderr).toContain('Not changed yet. To do it: tmt orch leads set Ada --yes');
      expect(observe(sandbox)).toEqual(before);
      // The printed command keeps its meaning in a shell, whatever the name holds.
      await identity(sandbox, 'odd; $(id)');
      expect((await orch(['set', 'odd; $(id)'])).stderr).toContain(
        "To do it: tmt orch leads set 'odd; $(id)' --yes"
      );
      expect((await orch(['set', 'Ada', '--yes'])).status).toBe(0);
      expect(await leads()).toEqual([{ name: 'Ada', squads: [] }]);
      expect((await listed()).squad.leadRights).toMatchObject({ status: 'missing' });

      // Leaving and deleting end the rights, unless another squad still has that lead.
      expect((await squad(sandbox, ['init', 'reviews'])).status).toBe(0);
      for (const name of ['product', 'reviews']) {
        expect((await squad(sandbox, ['lead', 'Sol', '--squad', name, '--yes'])).status).toBe(0);
      }
      expect(await leads()).toEqual([{ name: 'Sol', squads: ['product', 'reviews'] }]);
      expect((await squad(sandbox, ['rm', 'Sol', '--squad', 'product'])).status).toBe(0);
      expect(await leads()).toEqual([{ name: 'Sol', squads: ['reviews'] }]);
      expect((await squad(sandbox, ['delete', 'reviews', '--yes'])).status).toBe(0);
      expect(await leads()).toEqual([]);
    });
  }, 180_000);

  it('clears leadership without removing members, and explains leaderless recovery', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      for (const name of ['Ben', 'Sol', 'Rin']) await identity(sandbox, name);
      await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben']);
      await squad(sandbox, ['lead', 'Sol', '--yes']);
      await squad(sandbox, ['set', 'Sol', 'role=lead', 'task=Review']);
      const before = observe(sandbox);
      for (const args of [['lead'], ['lead', 'Sol', '--none']]) {
        expect((await squad(sandbox, args)).status).toBe(1);
        expect(observe(sandbox)).toEqual(before);
      }
      const cleared = await squad(sandbox, ['lead', '--none', '--yes']);
      expect(cleared).toMatchObject({ status: 0, body: { lead: null, replaced: ['Sol'] } });
      const after = observe(sandbox);
      expect(after.members).toEqual(before.members);
      expect(after.metadata).toEqual(
        before.metadata.map((entry) =>
          entry.key === 'squad.product.lead.marker' ? { ...entry, value: 'false' } : entry
        )
      );
      expect(
        (await squad(sandbox, ['ls', '--squad', 'product'])).body.sections[0].rows
      ).toMatchObject([{ name: 'Sol', fields: { role: 'lead', task: 'Review' } }]);
      expect((await squad(sandbox, ['lead', '--none', '--yes'])).body.replaced).toEqual([]);
      expect(observe(sandbox)).toEqual(after);
      const text = await runCli(sandbox, ['ops', 'sq', 'ls', '--squad', 'product']);
      expect(text.stdout).toContain('squad product · no lead · layout team');
      expect(text.stdout).not.toContain('hint: tmt ops squad lead');
      await squad(sandbox, ['lead', 'Rin', '--yes']);
      const clearedText = await runCli(sandbox, ['ops', 'sq', 'lead', '--none', '--yes']);
      expect(clearedText).toMatchObject({ status: 0, stderr: '' });
      expect(clearedText.stdout).toMatch(/^✓ Squad product has no lead; Rin remains a member\n/);
      await squad(sandbox, ['init', 'reviews']);
      expect((await squad(sandbox, ['lead', '--none', '--yes'])).body.error.code).toBe(
        'SQUAD_AMBIGUOUS'
      );
      expect((await squad(sandbox, ['lead', '--none', '--squad', 'product', '--yes'])).status).toBe(
        0
      );
    });
  });

  it('distinguishes new membership, duplicate operands and unchanged re-adds', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      await identity(sandbox, 'coder');
      await squad(sandbox, ['init', 'product']);
      const added = await squad(sandbox, ['add', 'coder', 'coder']);
      expect(added.status).toBe(0);
      expect(added.body.results).toMatchObject([
        { name: 'coder', added: true, stateSet: 'working' },
        { name: 'coder', added: false, stateSet: null },
      ]);
      await squad(sandbox, ['set', 'coder', 'state=blocked', 'task=Review']);
      const before = observe(sandbox);
      expect((await squad(sandbox, ['add', 'coder'])).body.results).toMatchObject([
        { added: false, stateSet: null },
      ]);
      expect(observe(sandbox)).toEqual(before);
    });
  });

  it('reports lead, add, set and remove as text without --json', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const ids: Record<string, string> = {};
      for (const name of ['Ben', 'Sol', 'Rin', 'coder', 'outsider'])
        ids[name] = await identity(sandbox, name);
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
      const text = (args: string[]) => runCli(sandbox, ['ops', 'sq', ...args]);

      expect(await text(['lead', 'Sol'])).toMatchObject({
        status: 1,
        stdout: "Gets a lead's rights: Sol\n",
        stderr: expect.stringContaining('Not changed: this needs a yes'),
      });
      expect(await text(['lead', 'Sol', '--yes'])).toMatchObject({
        status: 0,
        stdout: "✓ Sol leads squad product\nGets a lead's rights: Sol\n",
        stderr: '',
      });
      expect(await text(['lead', 'Rin', '--yes'])).toMatchObject({
        status: 0,
        stdout:
          '✓ Rin leads squad product (replaces Sol; Sol remains a member)\n' +
          "Gets a lead's rights: Rin\nLoses a lead's rights: Sol\n",
        stderr: '',
      });
      // A partial add keeps its successes on stdout and each failure on stderr.
      expect(await text(['add', 'coder', 'ghost'])).toMatchObject({
        status: 1,
        stdout: '✓ Added coder to squad product (state working)\n',
        stderr: 'error: ghost was not added. No agent is named ghost. See your agents: tmt ls\n',
      });
      expect((await text(['add', 'coder'])).stdout).toBe('coder is already in squad product.\n');
      expect(await text(['set', 'coder', 'state=blocked', 'task=needs review'])).toMatchObject({
        status: 0,
        stdout: '✓ Set state, task on coder\n',
        stderr: '',
      });
      expect(await text(['set', 'outsider', 'state=working'])).toMatchObject({
        status: 1,
        stdout: '',
        stderr:
          "error: 'outsider' is not in squad product. Add it first: tmt ops squad add outsider --squad product\n",
      });
      expect(await text(['remove', 'coder'])).toMatchObject({
        status: 0,
        stdout: '✓ Removed coder from squad product; cleared state, task\n',
        stderr: '',
      });
    });
  }, 30_000);

  it('bare sq lists members with a board hint; explicit ls/status/board keep list bytes', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      for (const name of ['Ben', 'auth-fix']) await identity(sandbox, name);
      await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben']);
      const legacyConfig = path.join(sandbox.globalDir, 'ops.toml');
      writeFileSync(
        legacyConfig,
        `${readOpsConfig(legacyConfig)}\n[squad.product]\nlayout = "crew"\n`
      );
      await squad(sandbox, ['add', 'auth-fix']);
      await squad(sandbox, ['set', 'auth-fix', 'task=rotate session tokens']);
      const ls = await runCli(sandbox, ['ops', 'sq', 'ls']);
      expect(ls.status).toBe(0);
      // The board's default columns: member, state, task, PR.
      expect(ls.stdout).toContain('auth-fix  working  rotate session tokens');
      for (const args of [
        ['ops', 'sq', 'status'],
        ['ops', 'ui'],
      ]) {
        const same = await runCli(sandbox, args);
        expect({ status: same.status, stdout: same.stdout }, args.join(' ')).toEqual({
          status: 0,
          stdout: ls.stdout,
        });
      }
      for (const args of [
        ['ops', 'sq'],
        ['ops', 'squad'],
      ]) {
        const bare = await runCli(sandbox, args);
        expect(bare.status).toBe(0);
        expect(bare.stdout).toBe(`${ls.stdout}\ntmt ops ui opens the board\n`);
      }
      // Both JSON shapes are pinned: --squad gives that squad's document;
      // without it, always {squads, you}, even with one squad.
      const json = await squad(sandbox, ['ls']);
      expect(Object.keys(json.body).sort()).toEqual(['squads', 'you']);
      expect(json.body.squads).toHaveLength(1);
      const one = await squad(sandbox, ['ls', '--squad', 'product']);
      expect(Object.keys(one.body).sort()).toEqual([
        'columns',
        'hidden_columns',
        'lines',
        'olderRequestsNotShown',
        'sections',
        'squad',
        'you',
      ]);
      expect(json.body.squads[0]).toEqual({ ...one.body, you: undefined });
      expect(one.body.hidden_columns).toEqual(['tok_1', 'tok_2', 'tok_3']);
      expect(one.body.columns.map((column: { field: string }) => column.field)).toEqual(crewFields);
      // The preset's grid: fixed widths, a growing task, and a link that
      // steps aside first on a narrow board; one line per row.
      expect(one.body.columns[2]).toMatchObject({ field: 'task', width: null, grow: 1, min: 20 });
      expect(one.body.columns[3]).toMatchObject({ field: 'pr_link', width: 12, priority: 6 });
      expect(one.body.lines).toEqual([crewFields.map((field) => ({ field, span: 1 }))]);
      for (const args of [
        ['ops', 'sq', 'status', '--json'],
        ['ops', 'sq', '--json'],
      ]) {
        const same = await runCli(sandbox, args);
        expect(JSON.parse(same.stdout), args.join(' ')).toEqual(json.body);
      }
      const help = await runCli(sandbox, ['ops', 'sq', '--help']);
      expect(help.stdout).toContain('Usage: tmt ops squad [OPTIONS] [COMMAND]');
      expect(help.stdout).toMatch(/\n {2}ls +List members or a board tab/);
      expect(help.stdout).not.toMatch(/\n {2}status /);
      // Explicit F5 remains valid while the host preset uses ctrl-r.
      const toml = path.join(sandbox.globalDir, 'ops.toml');
      writeFileSync(toml, `${readOpsConfig(toml)}\n[bind]\nctrl-r = "refresh"\nf5 = "refresh"\n`);
      const rebound = await squad(sandbox, ['ls', '--squad', 'product']);
      expect(rebound.status).toBe(0);
      expect(rebound.body.sections).toEqual(one.body.sections);
    });
  });

  it('publishes opt-in percent and overflow metadata while fitting text and preserving full rows', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      await identity(sandbox, 'worker');
      await squad(sandbox, ['init', 'product']);
      writeFileSync(path.join(sandbox.globalDir, 'ops.toml'), '[squad.product]\nlayout = "crew"\n');
      await squad(sandbox, ['add', 'worker']);
      const task =
        'alpha beta gamma delta epsilon zeta eta theta iota kappa lambda mu nu xi omicron';
      await squad(sandbox, ['set', 'worker', `task=${task}`]);
      const before = await squad(sandbox, ['ls', '--squad', 'product']);
      expect(
        before.body.columns.every(
          (column: Record<string, unknown>) => !('overflow' in column) && !('max_lines' in column)
        )
      ).toBe(true);
      writeFileSync(
        path.join(sandbox.globalDir, 'ops.toml'),
        [
          '[squad.product]',
          'layout = "crew"',
          '[squad.product.rows]',
          'columns = [',
          '  { name = "member", width = "20%", overflow = "ellipsis" },',
          '  { name = "task", width = "40%", overflow = "wrap", max_lines = 2 },',
          ']',
          '',
        ].join('\n')
      );
      const configured = await squad(sandbox, ['ls', '--squad', 'product']);
      expect(configured.status).toBe(0);
      expect(configured.body.columns[0]).toMatchObject({
        field: 'member',
        width: '20%',
        overflow: 'ellipsis',
      });
      expect(configured.body.columns[0]).not.toHaveProperty('max_lines');
      expect(configured.body.columns[1]).toMatchObject({
        field: 'task',
        width: '40%',
        overflow: 'wrap',
        max_lines: 2,
      });
      expect(configured.body.columns[1]).not.toHaveProperty('lines');
      expect(configured.body.sections).toEqual(before.body.sections);
      const text = await runCli(sandbox, ['ops', 'sq', 'ls', '--squad', 'product']);
      expect(text.status).toBe(0);
      const data = text.stdout.split('\n').filter((line) => line.startsWith('  '));
      // A pipe has no edge, so the task stays whole on the member's one line.
      expect(data).toHaveLength(1);
      expect(data[0]).toContain('worker');
      expect(data[0]).toContain(task);
      expect(configured.body.sections[0].rows[0].fields.task).toBe(task);
      const after = await squad(sandbox, ['ls', '--squad', 'product']);
      expect(after.body).toEqual(configured.body);
    });
  });

  it('marks uncovered columns value-only while preserving their values and ignoring text sizing', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      await identity(sandbox, 'worker');
      await squad(sandbox, ['init', 'checkout']);
      await squad(sandbox, ['add', 'worker']);
      await squad(sandbox, [
        'set',
        'worker',
        'task=alpha beta gamma delta epsilon zeta eta theta',
        'pr_state=OPEN',
      ]);
      const example = readFileSync(
        new URL(
          '../../../go/internal/ops/testdata/rows/fixtures/uncovered-tracks.toml',
          import.meta.url
        ),
        'utf8'
      );
      const file = path.join(sandbox.globalDir, 'ops.toml');
      writeFileSync(file, example);
      const result = await squad(sandbox, ['ls', '--squad', 'checkout']);
      expect(result.status).toBe(0);
      expect(
        result.body.columns.slice(0, 4).every((c: Record<string, unknown>) => !('valueOnly' in c))
      ).toBe(true);
      expect(
        result.body.columns.slice(4).map((c: Record<string, unknown>) => [c.field, c.valueOnly])
      ).toEqual([
        ['ctx', true],
        ['model', true],
      ]);
      expect(result.body.columns[4]).toMatchObject({
        width: 6,
        from: 'session.usage.tokens',
        format: 'tokens',
      });
      expect(result.body.lines[3]).toEqual([
        { field: null, span: 1 },
        { field: 'ctx', span: 1 },
        { field: 'model', span: 2 },
      ]);
      expect(result.body.sections[0].rows[0].fields.task).toBe(
        'alpha beta gamma delta epsilon zeta eta theta'
      );
      const first = await runCli(sandbox, ['ops', 'sq', 'ls', '--squad', 'checkout']);
      writeFileSync(
        file,
        example.replace('width = 6', 'width = 200').replace('width = 14', 'width = 200')
      );
      const second = await runCli(sandbox, ['ops', 'sq', 'ls', '--squad', 'checkout']);
      expect(second.status).toBe(0);
      expect(second.stdout).toBe(first.stdout);
    });
  });

  it('keeps several squads apart: ls lists each, changes require a choice', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      for (const name of ['Ben', 'worker']) await identity(sandbox, name);
      await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben']);
      await squad(sandbox, ['init', 'reviews']);
      writeFileSync(
        path.join(sandbox.globalDir, 'ops.toml'),
        'me = "Ben"\n[squad.reviews]\nlayout = "pr-queue"\n'
      );
      const both = await squad(sandbox, ['ls']);
      expect(both.status).toBe(0);
      expect(both.body.squads.map((one: { squad: { name: string } }) => one.squad.name)).toEqual([
        'product',
        'reviews',
      ]);
      const bothText = (await runCli(sandbox, ['ops', 'sq', 'ls'])).stdout;
      expect(bothText).toMatch(/^squad product · .*\n[\s\S]*\n\nsquad reviews · /);
      expect((await squad(sandbox, ['add', 'worker'])).body.error.code).toBe('SQUAD_AMBIGUOUS');
      await squad(sandbox, ['add', 'worker', '--squad', 'product']);
      await squad(sandbox, ['add', 'worker', '--squad', 'reviews']);
      await squad(sandbox, ['remove', 'worker', '--squad', 'product']);
      expect(observe(sandbox).metadata).toEqual([
        { identity: 'worker', key: 'squad.reviews.state', value: 'preparing' },
      ]);
      const reviews = await squad(sandbox, ['status', '--squad', 'reviews']);
      expect(reviews.body.squad.layout).toBe('pr-queue');
      expect(reviews.body.sections[0].rows[0]).toMatchObject({
        name: 'worker',
        state: 'preparing',
      });
    });
  });
  it('gives one name to one squad, also when two commands create it at once', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      for (let round = 0; round < 4; round++) {
        const name = `twin-${round}`;
        const made = await Promise.all([1, 2].map(() => squad(sandbox, ['init', name])));
        expect(made.map((one) => one.status)).toEqual([0, 0]);
        expect(made.map((one) => one.body.created).sort()).toEqual([false, true]);
        expect(new Set(made.map((one) => one.body.squad.roomId)).size).toBe(1);
      }
      const taken = await squad(sandbox, ['rename', 'twin-0', 'twin-1']);
      expect(taken.status).toBe(1);
      expect(observe(sandbox).rooms.map((room) => room.name)).toEqual(
        [0, 1, 2, 3].map((round) => `squad-twin-${round}`)
      );
    });
  });

  it('lets a store that already has two squads of one name delete the empty one', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      await identity(sandbox, 'worker');
      const full = (await squad(sandbox, ['init', 'product'])).body.squad.roomId;
      await squad(sandbox, ['add', 'worker']);
      const empty = (await squad(sandbox, ['init', 'other'])).body.squad.roomId;
      // Only an older version could write this.
      const db = new Database(sandbox.database);
      try {
        db.prepare("UPDATE office_meeting_rooms SET name='squad-product' WHERE room_id=?").run(
          empty
        );
      } finally {
        db.close();
      }
      const refused = await squad(sandbox, ['delete', 'product', '--print']);
      expect(refused.status).toBe(1);
      for (const part of [full, empty, '1 member', '0 members'])
        expect(refused.body.error.message).toContain(part);
      const gone = await squad(sandbox, ['delete', 'product', '--room-id', empty, '--yes']);
      expect(gone.status, JSON.stringify(gone.body)).toBe(0);
      expect((await squad(sandbox, ['ls', '--squad', 'product'])).body.squad.roomId).toBe(full);
    });
  });

  it('chooses the only squad of a member, and never reports a change that did not happen', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      for (const name of ['Ben', 'worker', 'both', 'loose']) await identity(sandbox, name);
      await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben']);
      await squad(sandbox, ['init', 'reviews']);
      await squad(sandbox, ['add', 'worker', 'both', '--squad', 'product']);
      await squad(sandbox, ['add', 'both', '--squad', 'reviews']);
      const text = (args: string[]) => runCli(sandbox, ['ops', 'sq', ...args]);
      expect(await text(['set', 'worker', 'pending=approve'])).toMatchObject({
        status: 0,
        stdout: '✓ Set pending on worker\n',
      });
      expect((await text(['set', 'worker', 'pending='])).stdout).toBe(
        '✓ Cleared pending on worker\n'
      );
      expect((await text(['set', 'worker', 'task=a', 'task=b'])).stderr).toContain(
        'Nothing was set: task is given twice'
      );
      const unclear = await squad(sandbox, ['set', 'both', 'task=a']);
      expect(unclear.body.error).toMatchObject({
        code: 'SQUAD_AMBIGUOUS',
        message: expect.stringContaining('product, reviews'),
      });
      const absent = await text(['rm', 'loose', '--squad', 'product']);
      expect(absent.status).toBe(0);
      expect(absent.stdout).toContain('nothing to remove');
      expect(absent.stdout).not.toContain('Removed');
      expect((await squad(sandbox, ['rm', 'worker'])).status).toBe(0);
      expect(observe(sandbox).members).toEqual([
        { room: 'squad-product', identity: 'both' },
        { room: 'squad-reviews', identity: 'both' },
      ]);
      const swapped = await squad(sandbox, ['add', 'reviews', 'worker', '--squad', 'product']);
      expect(swapped.body.error.message).toContain('tmt ops squad add worker --squad reviews');
      const missing = await squad(sandbox, ['add', 'ghost', '--squad', 'product']);
      expect(missing).toMatchObject({ status: 1, body: { error: { code: 'NAME_NOT_FOUND' } } });
    });
  }, 30_000);

  it('pauses the jobs of a deleted squad and names them first', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      for (const name of ['Ben', 'worker', 'outside']) await identity(sandbox, name);
      await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben']);
      await squad(sandbox, ['add', 'worker']);
      const added = await cronAsBen(sandbox, [
        'add',
        'product',
        'worker',
        '--every',
        '30m',
        'Look',
      ]);
      expect(added.status, JSON.stringify(added.body)).toBe(0);
      const moved = await runCli(sandbox, [
        ...['orch', 'job', 'reassign', 'j1', 'outside', '--identity', 'Ben', '--yes', '--json'],
      ]);
      expect(moved.status).toBe(1);
      expect(JSON.parse(moved.stdout).error).toMatchObject({
        code: 'ORCH_JOB_OWNER_OUTSIDE',
        message: expect.stringContaining('tmt ops squad add outside --squad product'),
      });
      const plan = await runCli(sandbox, ['ops', 'sq', 'delete', 'product', '--print']);
      expect(plan.stdout).toContain('These jobs lose their owner and are paused: ');
      expect(plan.stdout).toContain('j1');
      expect((await squad(sandbox, ['delete', 'product', '--yes'])).status).toBe(0);
      const jobs = JSON.parse((await runCli(sandbox, ['orch', 'job', 'ls', '--json'])).stdout).jobs;
      expect(jobs).toHaveLength(1);
      expect(jobs[0]).toMatchObject({ displayId: 'j1', state: 'no_owner' });
      expect(jobs[0].manualPause).not.toBeNull();
    });
  }, 30_000);

  it('resolves state patterns into the same order and color tokens in JSON and text', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      for (const name of ['Ben', 'exact', 'pattern', 'working', 'unknown']) {
        await identity(sandbox, name);
      }
      await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben']);
      const legacyConfig = path.join(sandbox.globalDir, 'ops.toml');
      writeFileSync(
        legacyConfig,
        `${readOpsConfig(legacyConfig)}\n[squad.product]\nlayout = "crew"\n`
      );
      await squad(sandbox, ['add', 'exact', 'pattern', 'working', 'unknown']);
      await squad(sandbox, ['set', 'exact', 'state=blocked']);
      await squad(sandbox, ['set', 'pattern', 'state=BLOCKED-on-ci']);
      await squad(sandbox, ['set', 'unknown', 'state=unranked']);
      const squadToml = path.join(sandbox.globalDir, 'ops.toml');
      const base = readOpsConfig(squadToml);
      const settings = `
[squad.product.states]
blocked = { color = "red", sort = 7 }
[[squad.product.state_patterns]]
match = "blocked*"
color = "blocked"
sort = 0
ignore_case = true
[[squad.product.state_patterns]]
match = "blocked*"
color = "review"
sort = 9
`;
      writeFileSync(squadToml, base + settings);
      for (const sections of [
        '',
        '\n[[squad.product.section]]\ntitle = "All"\nsort = ["state"]\n',
      ]) {
        writeFileSync(squadToml, base + settings + sections);
        const listed = await squad(sandbox, ['ls', '--squad', 'product']);
        expect(listed.status).toBe(0);
        const rows = listed.body.sections[0].rows;
        expect(rows.map((row: { name: string }) => row.name)).toEqual([
          'pattern',
          'working',
          'exact',
          'unknown',
        ]);
        expect(rows.map((row: { colors?: { state?: string } }) => row.colors?.state)).toEqual([
          'blocked',
          'working',
          'red',
          undefined,
        ]);
        expect(rows[3]).not.toHaveProperty('colors');
        const text = await runCli(sandbox, ['ops', 'sq', 'ls', '--squad', 'product']);
        expect(text.status).toBe(0);
        const order = ['pattern', 'working', 'exact', 'unknown'].map((name) =>
          text.stdout.indexOf(name)
        );
        expect(order.every((offset) => offset >= 0)).toBe(true);
        expect(order).toEqual([...order].sort((a, b) => a - b));
        expect(text.stdout).toContain('BLOCKED-on-ci');
      }
      writeFileSync(squadToml, base + settings.replace('color = "blocked"', 'color = "pink"'));
      const refused = await squad(sandbox, ['ls', '--squad', 'product']);
      expect(refused.status).not.toBe(0);
      expect(JSON.stringify(refused.body)).toContain('squad.product.state_patterns[0].color');
    });
  });
  it('renders user-defined sections from ops.toml and rejects invalid filters', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      for (const name of ['Ben', 'Sol', 'auth-fix', 'docs-sweep', 'perf-cache']) {
        await identity(sandbox, name);
      }
      await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben']);
      await squad(sandbox, ['lead', 'Sol', '--yes']);
      await squad(sandbox, ['add', 'auth-fix', 'docs-sweep', 'perf-cache']);
      await squad(sandbox, ['set', 'auth-fix', 'state=blocked', 'pending=approve the plan']);
      await squad(sandbox, ['set', 'docs-sweep', 'state=review']);
      const squadToml = path.join(sandbox.globalDir, 'ops.toml');
      const base = readOpsConfig(squadToml);
      writeFileSync(
        squadToml,
        `${base}
[[squad.product.section]]
title = "Needs me"
filter = "pending or state = blocked"

[[squad.product.section]]
title = "Everyone"
sort = ["-name"]
`
      );
      const status = await squad(sandbox, ['ls', '--squad', 'product']);
      expect(status.status).toBe(0);
      const sections = status.body.sections.map(
        (section: { title: string; rows: { name: string }[] }) => [
          section.title,
          section.rows.map((row) => row.name),
        ]
      );
      expect(sections).toEqual([
        ['Needs me', ['auth-fix']],
        ['Everyone', ['perf-cache', 'docs-sweep', 'auth-fix']],
      ]);
      const text = await runCli(sandbox, ['ops', 'sq', 'status']);
      expect(text.stdout).toMatch(/\nNEEDS ME 1\n {2}◆ {2}auth-fix /);

      writeFileSync(
        squadToml,
        `${base}\n[[squad.product.section]]\ntitle = "Bad"\nfilter = "state ="\n`
      );
      const refused = await squad(sandbox, ['status']);
      expect(refused).toMatchObject({
        status: 1,
        body: { error: { code: 'SQUAD_CONFIG_INVALID' } },
      });
      expect(refused.body.error.message).toContain('squad.product.section[0].filter');

      // Section bindings are validated whenever sections load.
      for (const [bind, place] of [
        ['o = "launch {name}"', 'squad.product.section[0].bind.o'],
        ['o = "open {pr link}"', 'squad.product.section[0].bind.o'],
        ['o = "run ./script {name}"', 'squad.product.section[0].bind.o'],
        ['o = "run {program} x"', 'squad.product.section[0].bind.o'],
        ['hold = "jump"', 'squad.product.section[0].bind.hold'],
      ]) {
        writeFileSync(
          squadToml,
          `${base}\n[[squad.product.section]]\ntitle = "Mine"\n[squad.product.section.bind]\n${bind}\n`
        );
        const invalid = await squad(sandbox, ['status']);
        expect(invalid.body.error.code, bind).toBe('SQUAD_CONFIG_INVALID');
        expect(invalid.body.error.message, bind).toContain(place);
      }
      // Compatible explicit keys override workspace defaults, including q.
      writeFileSync(
        squadToml,
        `${base}\n[[squad.product.section]]\ntitle = "Mine"\n[squad.product.section.bind]\nq = "refresh"\n`
      );
      expect((await squad(sandbox, ['status'])).status).toBe(0);
      writeFileSync(
        squadToml,
        `${base}\n[[squad.product.section]]\ntitle = "Mine"\n[squad.product.section.bind]\n` +
          `double-click = "run code -- {cwd}"\nclick = "notes"\n`
      );
      expect((await squad(sandbox, ['status'])).status).toBe(0);
    });
  });
  it('orders status by the configured state sort before the layout default', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      for (const name of ['Ben', 'a-work', 'b-review', 'c-parked']) await identity(sandbox, name);
      await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben']);
      await squad(sandbox, ['add', 'a-work', 'b-review', 'c-parked']);
      await squad(sandbox, ['set', 'b-review', 'state=review']);
      await squad(sandbox, ['set', 'c-parked', 'state=parked']);
      const order = async () =>
        (await squad(sandbox, ['ls', '--squad', 'product'])).body.sections[0].rows.map(
          (row: { name: string }) => row.name
        );
      expect(await order()).toEqual(['a-work', 'b-review', 'c-parked']);
      const squadToml = path.join(sandbox.globalDir, 'ops.toml');
      writeFileSync(
        squadToml,
        `${readOpsConfig(squadToml)}\n[squad.product.states]\nreview = { sort = 0 }\nparked = { sort = 0, color = "dim" }\n`
      );
      expect(await order()).toEqual(['b-review', 'c-parked', 'a-work']);
      writeFileSync(squadToml, 'me = "Ben"\n[squad.product.states]\nreview = { sort = -1 }\n');
      expect((await squad(sandbox, ['status'])).body.error.code).toBe('SQUAD_CONFIG_INVALID');
    });
  });

  it('opens and copies a member through configured argv programs, never a shell', async () => {
    await withSandbox(async (sandbox) => {
      const bin = installSquad(sandbox);
      for (const name of ['Ben', 'Sol', 'auth-fix', 'Rin']) await identity(sandbox, name);
      await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben']);
      await squad(sandbox, ['lead', 'Sol', '--yes']);
      await squad(sandbox, ['add', 'auth-fix']);
      const task = 'rotate; $(touch pwned) `id` "quoted" *.rs';
      await squad(sandbox, [
        'set',
        'auth-fix',
        `task=${task}`,
        'pr_link=https://example.com/pull/412?x=1&y=2',
        'issue_link=https://example.com/issues/9',
        'doc_link=file:///etc/passwd',
      ]);
      // Recorders: one argument per line, or stdin verbatim.
      const opened = path.join(sandbox.root, 'opened');
      const copied = path.join(sandbox.root, 'copied');
      const opener = path.join(bin, 'record-open');
      const clipboard = path.join(bin, 'record-copy');
      writeExecutable(
        opener,
        `#!/bin/sh\nprintf '%s\\n' "$@" > '${opened}.tmp'\nmv '${opened}.tmp' '${opened}'\n`,
        0o755
      );
      writeExecutable(clipboard, `#!/bin/sh\ncat > '${copied}'\n`, 0o755);
      const squadToml = path.join(sandbox.globalDir, 'ops.toml');
      writeFileSync(
        squadToml,
        `${readOpsConfig(squadToml)}\nopener = ["record-open", "--new-tab"]\nclipboard = ["${clipboard}"]\n`
      );
      const waitForOpened = () =>
        vi.waitFor(() => readFileSync(opened, 'utf8'), { timeout: 5000, interval: 25 });

      const open = await squad(sandbox, ['open', 'auth-fix']);
      expect(open).toMatchObject({
        status: 0,
        body: { member: 'auth-fix', opened: 'https://example.com/pull/412?x=1&y=2' },
      });
      expect(await waitForOpened()).toBe('--new-tab\nhttps://example.com/pull/412?x=1&y=2\n');
      await squad(sandbox, ['open', 'auth-fix', '--link', 'issue_link']);
      await vi.waitFor(() => expect(readFileSync(opened, 'utf8')).toContain('/issues/9'), {
        timeout: 5000,
        interval: 25,
      });

      // Refusals change nothing, so they run together: one process round, not eight.
      const refusals = [
        [['open', 'auth-fix', '--link', 'doc_link'], 'SQUAD_ACTION_REFUSED'],
        [['open', 'Sol'], 'SQUAD_ACTION_REFUSED'],
        [['open', 'Rin'], 'SQUAD_NOT_MEMBER'],
        [['copy', 'auth-fix', '--format', '{pending}'], 'SQUAD_ACTION_REFUSED'],
        [['copy', 'auth-fix', '--format', '{bad field}'], 'SQUAD_ACTION_REFUSED'],
        // Outside tmux there is no client to show; core's refusal passes through.
        [['jump', 'auth-fix'], 'HOST_UNSUPPORTED'],
        [['back'], 'HOST_UNSUPPORTED'],
        [['jump', 'Rin'], 'SQUAD_NOT_MEMBER'],
      ] as const;
      const refused = await Promise.all(refusals.map(([args]) => squad(sandbox, [...args])));
      refusals.forEach(([args, code], index) => {
        expect(refused[index].status, args.join(' ')).toBe(1);
        expect(refused[index].body.error.code, args.join(' ')).toBe(code);
      });
      expect(readFileSync(opened, 'utf8')).toContain('/issues/9');
      expect(existsSync(copied)).toBe(false);

      const copy = await squad(sandbox, ['copy', 'auth-fix']);
      expect(copy).toMatchObject({
        status: 0,
        body: { copied: `auth-fix: ${task} (working)`, to: 'program' },
      });
      expect(readFileSync(copied, 'utf8')).toBe(`auth-fix: ${task} (working)`);
      expect(
        (await squad(sandbox, ['copy', 'Sol', '--format', '- [{name}]({member})'])).body
      ).toMatchObject({ member: 'Sol' });
      expect(readFileSync(copied, 'utf8')).toBe('- [Sol](Sol)');
      expect(existsSync(path.join(sandbox.root, 'pwned'))).toBe(false);
      expect((await runCli(sandbox, ['ops', 'sq', 'copy', 'auth-fix'])).stdout).toBe(
        '✓ Copied with the configured clipboard program\n'
      );
    });
    // Two detached-opener waits of up to 5 s each cannot fit the 10 s default on a loaded host.
  }, 20_000);

  it('talks, annotates and answers as the user through core commands only', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const ids: Record<string, string> = {};
      for (const name of ['Ben', 'Sol', 'auth-fix', 'docs'])
        ids[name] = await identity(sandbox, name);
      await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben']);
      const legacyConfig = path.join(sandbox.globalDir, 'ops.toml');
      writeFileSync(
        legacyConfig,
        `${readOpsConfig(legacyConfig)}\n[squad.product]\nlayout = "crew"\n`
      );
      await squad(sandbox, ['lead', 'Sol', '--yes']);
      await squad(sandbox, ['add', 'auth-fix', 'docs']);
      const api = async (operation: string, input: object) => {
        const result = await runCli(sandbox, ['api'], {
          stdin: JSON.stringify({ version: 1, operation, input }),
        });
        return JSON.parse(result.stdout);
      };
      const room = (await runCli(sandbox, ['room', 'show', 'squad-product', '--json'])).stdout;
      const roomId = JSON.parse(room).room.id as string;
      const roomRequests = async () =>
        (await api('requests.list', { roomId, limit: 50 })).items as {
          requestId: string;
        }[];
      const prompt = async (requestId: string) => api('requests.show', { requestId });
      const notebook = async () => (await api('notes.read', { identityId: ids.Sol })).error?.code;
      expect(await notebook()).toBe('NOTEBOOK_NOT_FOUND');

      // talk: the board's t is core's detached talk in the squad room, with
      // the text after `--` as the board sends it.
      const text = '-rf; $(touch pwned) "quoted"';
      const talk = await runCli(sandbox, [
        'talk',
        '--identity',
        'Ben',
        '--room',
        'squad-product',
        '--detach',
        '--json',
        '--',
        'auth-fix',
        text,
      ]);
      expect(talk.status).toBe(0);
      const talked = await prompt(JSON.parse(talk.stdout).requestId);
      expect(talked).toMatchObject({
        roomId,
        recipientId: ids['auth-fix'],
        sender: { identityId: ids.Ben },
        kind: 'request',
        final: { status: 'not_submitted' },
        prompt: { message: text },
      });
      // annotate: the board's `a` is a core talk in the squad room whose text is
      // tagged `[<squad> · <row>]`, to the lead by default or to the member.
      const annotate = async (to: string, row: string, note: string) => {
        const sent = await runCli(sandbox, [
          'talk',
          '--identity',
          'Ben',
          '--room',
          'squad-product',
          '--detach',
          '--json',
          '--',
          to,
          `[product · ${row}] ${note}`,
        ]);
        expect(sent.status).toBe(0);
        return { requestId: JSON.parse(sent.stdout).requestId as string };
      };
      const toLead = await annotate('Sol', 'auth-fix', 'split the job');
      expect(await prompt(toLead.requestId)).toMatchObject({
        recipientId: ids.Sol,
        roomId,
        prompt: { message: '[product · auth-fix] split the job' },
      });
      const toMember = await annotate('docs', 'docs', 'add examples');
      expect(await prompt(toMember.requestId)).toMatchObject({
        recipientId: ids.docs,
        prompt: { message: '[product · docs] add examples' },
      });
      const withdraw = async (requestId: string, who: string) => {
        const result = await runCli(sandbox, [
          'x',
          'withdraw',
          requestId,
          '--identity',
          who,
          '--reason',
          'obsolete',
          '--json',
        ]);
        expect(result.status, result.stdout).toBe(0);
        const history = await prompt(requestId);
        expect(history.final).toMatchObject({
          status: 'withdrawn',
          reason: 'obsolete',
          withdrawnAtMs: expect.any(Number),
        });
        expect(history.final).not.toHaveProperty('submittedAtMs');
        return history;
      };
      const obsolete = await annotate('Sol', 'auth-fix', 'obsolete annotation');
      const withdrawn = await withdraw(obsolete.requestId, 'Ben');
      expect(withdrawn.prompt.message).toBe('[product · auth-fix] obsolete annotation');
      expect((await roomRequests()).length).toBe(4);

      // The marker is derived from request state on every read.
      const marker = async () => {
        const rows = (await squad(sandbox, ['ls', '--squad', 'product'])).body.sections[0].rows;
        return Object.fromEntries(
          rows.map((row: { name: string; annotation: unknown }) => [row.name, row.annotation])
        );
      };
      expect(await marker()).toEqual({
        'auth-fix': { requestId: toLead.requestId, to: 'Sol', text: 'split the job' },
        docs: { requestId: toMember.requestId, to: 'docs', text: 'add examples' },
      });
      expect((await runCli(sandbox, ['ops', 'sq', 'status'])).stdout).toContain(
        '✎ to Sol: split the job'
      );
      const incoming = async (who: string, requestId: string) =>
        JSON.parse(
          (
            await runCli(sandbox, [
              'x',
              'show',
              requestId,
              '--incoming',
              '--identity',
              who,
              '--json',
            ])
          ).stdout
        ).exchange;
      const leadView = await incoming('Sol', toLead.requestId);
      const answered = await runCli(sandbox, [
        'reply',
        toLead.requestId,
        '--receipt',
        leadView.reply.receipt,
        '--message',
        'done',
        '--json',
      ]);
      expect(answered.status).toBe(0);
      expect((await marker())['auth-fix'], 'gone after the final').toBeNull();
      expect((await marker()).docs).not.toBeNull();

      // Waiting on you comes from tmt inbox; the board's r is tmt answer.
      const asks: string[] = [];
      for (const question of ['approve the plan?', 'which database?', 'obsolete question']) {
        const asked = await runCli(sandbox, [
          'talk',
          'Ben',
          question,
          '--identity',
          'auth-fix',
          '--detach',
          '--json',
        ]);
        asks.push(JSON.parse(asked.stdout).requestId);
      }
      const obsoleteAsk = asks.pop()!;
      const withdrawnAsk = await withdraw(obsoleteAsk, 'auth-fix');
      const waiting = async () =>
        (
          await squad(sandbox, ['ls', '--squad', 'product'])
        ).body.sections[0].rows[0].waitingOnYou.map(
          (item: { requestId: string }) => item.requestId
        );
      expect(await waiting(), 'oldest first').toEqual(asks);
      const attention = async () =>
        (await squad(sandbox, ['ls', '--squad', 'product'])).body.squad.attention;
      expect(await attention(), 'a request waiting on you counts').toEqual({
        state: 'waiting',
        waiting: 1,
        blocked: 0,
      });
      // Acknowledging a request (as live delivery does) does not stop it
      // waiting: it stays on the row until it has a final.
      const first = await incoming('Ben', asks[0]);
      const acked = await runCli(sandbox, [
        'x',
        'ack',
        asks[0],
        '--incoming',
        '--revision',
        String(first.revision),
        '--identity',
        'Ben',
        '--json',
      ]);
      expect(acked.status).toBe(0);
      expect(await waiting()).toEqual(asks);
      const board = async (request: string, body: string) =>
        runCli(sandbox, [
          'answer',
          '--identity',
          'Ben',
          '--request',
          request,
          '--json',
          '--',
          'auth-fix',
          body,
        ]);
      const refused = await board(obsoleteAsk, 'cannot answer withdrawal');
      expect(refused.status, refused.stdout).toBe(5);
      expect(JSON.parse(refused.stdout).error.code).toBe('REQUEST_WITHDRAWN');
      expect(await prompt(obsoleteAsk)).toEqual(withdrawnAsk);
      const chosen = await board(asks[0], '-postgres');
      expect(chosen.status, chosen.stdout).toBe(0);
      expect(JSON.parse(chosen.stdout)).toMatchObject({ requestId: asks[0], status: 'submitted' });
      const result = JSON.parse((await runCli(sandbox, ['result', asks[0], '--json'])).stdout);
      expect(result.response).toBe('-postgres');
      expect(await waiting()).toEqual([asks[1]]);
      expect((await board(asks[1], 'yes')).status).toBe(0);
      expect(await waiting()).toEqual([]);
      expect(await attention()).toEqual({ state: 'normal', waiting: 0, blocked: 0 });
      expect((await incoming('Ben', asks[1])).acknowledged, 'answering never acknowledges').toBe(
        false
      );

      expect(await prompt(obsolete.requestId)).toEqual(withdrawn);

      expect(await notebook(), 'no notebook was created or written').toBe('NOTEBOOK_NOT_FOUND');
      const projection = async () =>
        (await squad(sandbox, ['ls', '--squad', 'product'])).body.squad;
      expect(await projection()).not.toHaveProperty('noteAnnotations');
      const note = await runCli(sandbox, [
        'talk',
        '--identity',
        'Ben',
        '--room',
        'squad-product',
        '--detach',
        '--json',
        '--',
        'Sol',
        '[product · notes L5 "- Keep context short."] Review this line.',
      ]);
      expect(note.status).toBe(0);
      const noteId = JSON.parse(note.stdout).requestId;
      expect((await projection()).noteAnnotations).toEqual([
        { requestId: noteId, line: 4, quote: '- Keep context short.' },
      ]);
      expect(
        (
          await runCli(sandbox, [
            'answer',
            '--identity',
            'Sol',
            '--request',
            noteId,
            '--json',
            '--',
            'Ben',
            'done',
          ])
        ).status
      ).toBe(0);
      expect(await projection()).not.toHaveProperty('noteAnnotations');
      expect(existsSync(path.join(sandbox.root, 'pwned'))).toBe(false);
    });
  });

  it('lists, shows, installs and removes playbooks through core only, with consent', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const source = readFileSync(
        fileURLToPath(
          new URL('../../../extensions/tmt-ops/playbooks/tmux-squad/SKILL.md', import.meta.url)
        ),
        'utf8'
      );
      // Claude keeps skills under .claude and Codex under .agents; core also
      // publishes optional skills into its other provider roots.
      mkdirSync(path.join(sandbox.home, '.claude'));
      mkdirSync(path.join(sandbox.home, '.codex'));
      const playbook = (args: string[]) => ops(sandbox, ['playbook', ...args]);
      const snapshotState = () =>
        existsSync(sandbox.database) ? readFileSync(sandbox.database) : null;

      const listed = await playbook(['list']);
      expect(listed.body.playbooks).toEqual([
        { name: 'tmux-squad', description: expect.stringContaining('Propose a tmux layout') },
      ]);
      const shown = await runCli(sandbox, ['ops', 'playbook', 'show', 'tmux-squad']);
      expect(shown.stdout, 'the exact embedded bytes').toBe(source);
      expect((await playbook(['show', 'tmux-squad'])).body.content).toBe(source);
      expect((await playbook(['show', 'nope'])).body.error.code).toBe('SQUAD_PLAYBOOK_UNKNOWN');

      const claudeSkill = path.join(sandbox.home, '.claude/skills/tmux-squad');
      const agentsSkill = path.join(sandbox.home, '.agents/skills/tmux-squad');
      const before = snapshotState();
      const printed = await playbook(['install', 'tmux-squad', '--print']);
      expect(printed.body).toMatchObject({ name: 'tmux-squad', owner: 'ops' });
      const refused = await playbook(['install', 'tmux-squad']);
      expect(refused.body.error.code, 'no terminal and no --yes').toBe('SQUAD_CONSENT_REQUIRED');
      expect(existsSync(claudeSkill) || existsSync(agentsSkill)).toBe(false);
      expect(snapshotState()).toEqual(before);

      // A user skill of the same name that tmt does not manage is never replaced.
      mkdirSync(claudeSkill, { recursive: true });
      writeFileSync(path.join(claudeSkill, 'SKILL.md'), 'my own playbook');
      const conflict = await playbook(['install', 'tmux-squad', '--yes']);
      expect(conflict.body.error.code).toBe('SKILL_CONFLICT');
      expect(conflict.body.error.message).toContain('--force');
      expect(readFileSync(path.join(claudeSkill, 'SKILL.md'), 'utf8')).toBe('my own playbook');
      expect(existsSync(agentsSkill), 'nothing is published after a conflict').toBe(false);

      const forced = await playbook(['install', 'tmux-squad', '--yes', '--force']);
      expect(forced.body).toMatchObject({ name: 'tmux-squad', owner: 'ops', changed: true });
      const backups = forced.body.published.filter(
        (item: { backup: string | null }) => item.backup
      );
      expect(backups).toHaveLength(1);
      expect(readFileSync(path.join(backups[0].backup, 'SKILL.md'), 'utf8')).toBe(
        'my own playbook'
      );
      for (const target of [claudeSkill, agentsSkill]) {
        expect(lstatSync(target).isSymbolicLink()).toBe(true);
        expect(readFileSync(path.join(target, 'SKILL.md'), 'utf8')).toBe(source);
      }
      const again = await playbook(['install', 'tmux-squad', '--yes']);
      expect(again.body.changed, 'a repeat is a no-op').toBe(false);
      expect(
        (await runCli(sandbox, ['ops', 'playbook', 'install', 'tmux-squad', '--yes'])).stdout
      ).toBe('Already installed; nothing changed.\n');

      // The lead skill shares the owner; removing the playbook must not touch it.
      const lead = await runCli(sandbox, ['api'], {
        stdin: JSON.stringify({
          version: 1,
          operation: 'skills.install',
          input: {
            owner: 'ops',
            consent: true,
            skills: [{ name: 'tmt-ops', files: [{ path: 'SKILL.md', content: 'lead skill' }] }],
          },
        }),
      });
      expect(JSON.parse(lead.stdout).owner).toBe('ops');
      const userSkill = path.join(sandbox.home, '.claude/skills/mine');
      mkdirSync(userSkill);
      writeFileSync(path.join(userSkill, 'SKILL.md'), 'user skill');

      expect((await playbook(['remove', 'tmux-squad'])).body.error.code).toBe(
        'SQUAD_CONSENT_REQUIRED'
      );
      expect(existsSync(claudeSkill)).toBe(true);
      const removed = await playbook(['remove', 'tmux-squad', '--yes']);
      expect(removed.body).toMatchObject({ name: 'tmux-squad', changed: true, kept: [] });
      const published: string[] = forced.body.published.map(
        (item: { target: string }) => item.target
      );
      expect(published).toEqual(expect.arrayContaining([claudeSkill, agentsSkill]));
      expect(removed.body.removed.sort()).toEqual([...published].sort());
      expect(published.some((target) => existsSync(target))).toBe(false);
      for (const target of ['.claude/skills/tmt-ops', '.agents/skills/tmt-ops']) {
        expect(readFileSync(path.join(sandbox.home, target, 'SKILL.md'), 'utf8')).toBe(
          'lead skill'
        );
      }
      expect(readFileSync(path.join(userSkill, 'SKILL.md'), 'utf8')).toBe('user skill');
      expect((await playbook(['remove', 'tmux-squad', '--yes'])).body.changed).toBe(false);
      // Playbooks never touch identity storage or tmux.
      expect(existsSync(sandbox.database)).toBe(false);
    });
  });

  it('generates tmux hotkeys with consent and leaves the user configuration intact', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      await identity(sandbox, 'Ben');
      await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben']);
      // A stable launcher on PATH that resolves to the tmt under test.
      const launcherDir = path.join(sandbox.root, 'launcher');
      mkdirSync(launcherDir);
      const launcher = path.join(launcherDir, 'tmt');
      symlinkSync(sandbox.cli.executable, launcher);
      sandbox.env.PATH = `${launcherDir}${path.delimiter}${sandbox.env.PATH ?? ''}`;
      const conf = path.join(sandbox.home, '.tmux.conf');
      const squadFile = path.join(sandbox.globalDir, 'ops.tmux.conf');
      const hotkeys = (args: string[]) => ops(sandbox, ['hotkeys', ...args]);

      const printed = await hotkeys(['install', '--print']);
      expect(printed.body).toMatchObject({ target: conf, targetExists: false, collisions: [] });
      expect(printed.body.bindings).toContain(
        `bind-key -N "tmt ops popup" S display-popup -E -w 90% -h 85% "exec '${launcher}' ops ui --popup"`
      );
      expect(printed.body.bindings).toContain(
        `bind-key -N "tmt ops back" G run-shell -b "TMUX_PANE=#{pane_id} '${launcher}' ops hotkeys invoke return"`
      );
      expect(printed.body.skipped).toEqual([]);
      expect(printed.body.bindings).not.toContain(sandbox.cli.executable);
      expect(existsSync(conf) || existsSync(squadFile), '--print changes nothing').toBe(false);
      const refused = await hotkeys(['install']);
      expect(refused.body.error.code, 'no terminal and no --yes').toBe('SQUAD_CONSENT_REQUIRED');
      expect(existsSync(conf) || existsSync(squadFile)).toBe(false);

      // An existing binding for a chosen key refuses the install.
      const original = '# mine\r\nset -g mouse on\nbind S choose-tree -s';
      writeFileSync(conf, original);
      const taken = await hotkeys(['install', '--yes']);
      expect(taken.body.error.code).toBe('SQUAD_HOTKEY_TAKEN');
      expect(taken.body.error.message).toContain('bind S choose-tree -s');
      expect(readFileSync(conf, 'utf8')).toBe(original);

      // The default back key gives way to the user's own binding of it.
      writeFileSync(conf, '# mine\nbind G last-window\n');
      const givenWay = await hotkeys(['install', '--print']);
      expect(givenWay.body.skipped).toEqual([`prefix G in ${conf}: bind G last-window`]);
      expect(givenWay.body.keys.back).toBeNull();
      expect(givenWay.body.bindings).not.toContain('tmt ops back');
      expect(givenWay.body.collisions).toEqual([]);
      writeFileSync(conf, original);

      const squadToml = path.join(sandbox.globalDir, 'ops.toml');
      writeFileSync(
        squadToml,
        `${readOpsConfig(squadToml)}\n[tmux]\npopup = "C-s"\nback = "b"\nback_action = "back"\n`
      );
      const installed = await hotkeys(['install', '--yes']);
      expect(installed.body).toMatchObject({ installed: true, changed: true, targetExists: true });
      const line = `source-file -q '${squadFile}' # tmt ops hotkeys`;
      expect(installed.body.line).toBe(line);
      expect(readFileSync(conf, 'utf8')).toBe(original);
      const bindings = readFileSync(squadFile, 'utf8');
      expect(bindings).toContain(`bind-key -N "tmt ops popup" C-s display-popup`);
      expect(bindings).toContain(
        `bind-key -N "tmt ops back" b run-shell "'${launcher}' ops squad back"`
      );
      const again = await hotkeys(['install', '--yes']);
      expect(again.body).toMatchObject({ installed: true, changed: false });
      expect(readFileSync(conf, 'utf8')).toBe(original);

      // The user chooses whether future tmux sessions load the generated bindings.
      const sourced = `${original}\n${line}\n`;
      writeFileSync(conf, sourced);

      const shown = await hotkeys(['show']);
      expect(shown.body).toMatchObject({
        installed: true,
        current: true,
        executable: launcher,
        executableExists: true,
        keys: { popup: 'C-s', pane: 'B', back: 'b' },
      });
      unlinkSync(launcher);
      expect((await hotkeys(['show'])).body.executableExists).toBe(false);
      const report = (await runCli(sandbox, ['ops', 'hotkeys', 'show'])).stdout;
      expect(report).toContain(`${launcher} (no longer exists)`);
      expect(report).toContain('hint: tmt ops hotkeys install\n');

      const removed = await hotkeys(['remove', '--yes']);
      expect(removed.body).toMatchObject({ removed: [squadFile], changed: true, unbound: [] });
      expect(readFileSync(squadFile, 'utf8')).toBe('');
      expect(readFileSync(conf, 'utf8')).toBe(sourced);
      expect((await hotkeys(['show'])).body.installed).toBe(false);
      expect((await hotkeys(['remove', '--yes'])).body.changed).toBe(false);
    });
  });

  it('keeps a dotfile-managed tmux.conf and its former source line intact', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      await identity(sandbox, 'Ben');
      await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben']);
      const dotfiles = path.join(sandbox.root, 'dotfiles');
      mkdirSync(dotfiles);
      const tmuxConfig = path.join(dotfiles, 'tmux.conf');
      const conf = path.join(sandbox.home, '.tmux.conf');
      const former = path.join(sandbox.globalDir, 'squad.tmux.conf');
      const generated = path.join(sandbox.globalDir, 'ops.tmux.conf');
      const original = `# user settings\r\nsource-file -q '${former}' # tmt squad hotkeys\n`;
      const oldBindings = '# old generated bindings remain available\n';
      writeFileSync(tmuxConfig, original);
      writeFileSync(former, oldBindings);
      symlinkSync('../dotfiles/tmux.conf', conf);
      const hotkeys = (args: string[]) => ops(sandbox, ['hotkeys', ...args]);

      const printed = await hotkeys(['install', '--print']);
      expect(printed.body).toMatchObject({ target: conf, targetExists: true });
      expect((await hotkeys(['install', '--yes'])).body.changed).toBe(true);
      expect(readFileSync(generated, 'utf8')).toContain(' ops ui --popup');
      expect((await hotkeys(['remove', '--yes'])).body.changed).toBe(true);

      expect(lstatSync(conf).isSymbolicLink()).toBe(true);
      expect(readFileSync(tmuxConfig, 'utf8')).toBe(original);
      expect(readFileSync(former, 'utf8')).toBe(oldBindings);
    });
  });
});

describe('Ops state database', () => {
  async function dataRoot(sandbox: Sandbox): Promise<string> {
    return parseWholeStdout(
      await runCli(sandbox, ['api'], {
        stdin: JSON.stringify({ version: 1, operation: 'storage.root', input: {} }),
      })
    ).dataRoot as string;
  }

  async function squadWithWorker(sandbox: Sandbox) {
    installSquad(sandbox);
    await identity(sandbox, 'Ben');
    await identity(sandbox, 'worker');
    expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
    expect((await squad(sandbox, ['add', 'worker'])).status).toBe(0);
  }

  it('lets an agent add, list and complete items on its own checklist with no UUIDs', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      await identity(sandbox, 'Owner');
      const worker = await identity(sandbox, 'worker');
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Owner'])).status).toBe(0);
      expect(
        (await runCli(sandbox, ['room', 'join', 'squad-product', '--identity', 'worker', '--json']))
          .status
      ).toBe(0);
      // Only the caller evidence is synthetic; every other call reaches the sandbox native CLI.
      const shim = path.join(sandbox.root, 'agent-core');
      await writeExecutable(
        shim,
        `#!/usr/bin/env python3
import json,sys,subprocess
args=sys.argv[1:]
if args[0]=='whoami':
 print(json.dumps({'bound':True,'id':${JSON.stringify(worker)},'name':'worker','lifetime':'saved'})); sys.exit(0)
body=sys.stdin.buffer.read() if args[0]=='api' else None
sys.exit(subprocess.run([${JSON.stringify(sandbox.cli.executable)}]+args,input=body).returncode)
`,
        0o700
      );
      const agent = async (args: string[]) => {
        const result = await runCli(
          {
            ...sandbox,
            cli: { executable: squadExecutable, args: [] },
            env: { ...sandbox.env, TMT_EXECUTABLE: shim },
          },
          ['squad', 'checklist', ...args, '--json']
        );
        return { status: result.status, body: JSON.parse(result.stdout) };
      };

      const added = await agent(['add', 'Rerun P02 on the final head']);
      expect(added.status, JSON.stringify(added.body)).toBe(0);
      expect(added.body).toMatchObject({ action: 'add', changed: true });
      expect(added.body.current.member.id).toBe(worker);
      expect(added.body.current.items[0]).toMatchObject({ addedBy: worker });
      const short = /^#Rerun P02 on the final head \(([0-9a-f]{4,})\)$/.exec(
        added.body.reference
      )?.[1];
      expect(short, added.body.reference).toBeTruthy();
      expect(added.body.itemId.startsWith(short)).toBe(true);

      const listed = await agent(['ls']);
      expect(listed.body.current.items.map((item: { title: string }) => item.title)).toEqual([
        'Rerun P02 on the final head',
      ]);
      const shown = await agent([
        'show',
        '--room',
        listed.body.current.room.id,
        '--member',
        'worker',
        '--item',
        short!,
      ]);
      expect(shown.status, JSON.stringify(shown.body)).toBe(0);

      const done = await agent(['done', short!]);
      expect(done.status, JSON.stringify(done.body)).toBe(0);
      expect(done.body.current.items[0].completion).toBe('complete');
      expect((await agent(['done', short!])).body.changed).toBe(false);

      // Without a bound caller there is nobody to act as: refused, nothing written.
      const anonymous = await squad(sandbox, ['checklist', 'add', 'Nobody asked']);
      expect(anonymous.status).toBe(1);
      expect(anonymous.body.error.code).toBe('CHECKLIST_FORBIDDEN');
    });
  });

  it('retains every accepted concurrent job write, refuses stale previews, and lands independent checklist edits', async () => {
    await withSandbox(async (sandbox) => {
      await squadWithWorker(sandbox);
      const adds = await Promise.all(
        Array.from({ length: 8 }, (_, n) =>
          cronAsBen(sandbox, ['add', 'product', 'worker', '--every', '1h', `reminder ${n}`])
        )
      );
      const accepted = adds.filter((added) => added.status === 0);
      expect(accepted.length).toBeGreaterThan(0);
      for (const refused of adds.filter((added) => added.status !== 0)) {
        expect(refused.body.error.code, JSON.stringify(refused.body)).toBe('ORCH_CONFLICT');
      }
      const ids = accepted.map((added) => added.body.job.id as string).sort();
      expect(new Set(ids).size).toBe(ids.length);
      const listed = await squad(sandbox, ['cron', 'ls', '--squad', 'product']);
      expect(listed.body.jobs.map((job: { id: string }) => job.id).sort()).toEqual(ids);
      expect(listed.body.jobs.map((job: { message: string }) => job.message).sort()).toEqual(
        accepted.map((added) => added.body.job.message as string).sort()
      );

      const room = parseWholeStdout(
        await runCli(sandbox, ['room', 'show', 'squad-product', '--json'])
      ).room as { id: string };
      const checklist = '55555555-5555-4555-8555-555555555555';
      const item = (n: number) => `0000000${n}-0000-4000-8000-000000000000`;
      for (let n = 1; n <= 8; n += 1) {
        const created = await squad(sandbox, [
          'checklist',
          'create',
          `Item ${n}`,
          '--room',
          room.id,
          '--checklist',
          checklist,
          '--item',
          item(n),
          '--expect-inventory',
          n === 1 ? 'absent' : String(n - 1),
        ]);
        expect(created.status, JSON.stringify(created.body)).toBe(0);
      }
      const completions = await Promise.all(
        Array.from({ length: 8 }, (_, n) =>
          squad(sandbox, [
            'checklist',
            'complete',
            '--room',
            room.id,
            '--checklist',
            checklist,
            '--item',
            item(n + 1),
            '--expect-revision',
            '1',
          ])
        )
      );
      for (const done of completions) expect(done.status, JSON.stringify(done.body)).toBe(0);
      const stored = JSON.parse(
        storedDocument(opsDatabase(await dataRoot(sandbox)), 'checklist', room.id).toString('utf8')
      );
      expect(stored.items).toHaveLength(8);
      for (const entry of stored.items) {
        expect(entry).toMatchObject({ revision: 2, completion: 'complete' });
      }
    });
  }, 120_000);

  it('refuses a database written by a newer Ops with an upgrade hint and changes nothing', async () => {
    await withSandbox(async (sandbox) => {
      await squadWithWorker(sandbox);
      const root = await dataRoot(sandbox);
      const database = opsDatabase(root);
      const room = parseWholeStdout(
        await runCli(sandbox, ['room', 'show', 'squad-product', '--json'])
      ).room as { id: string };
      const create = (title: string, item: string) => [
        'checklist',
        'create',
        title,
        '--room',
        room.id,
        '--checklist',
        '55555555-5555-4555-8555-555555555555',
        '--item',
        item,
        '--expect-inventory',
        'absent',
      ];
      expect(
        (await squad(sandbox, create('one', '66666666-6666-4666-8666-666666666666'))).status
      ).toBe(0);
      const before = storedDocument(database, 'checklist', room.id);
      const newer = new Database(database);
      newer
        .prepare(
          "INSERT INTO _tmt_state_migrations(version, name, sql) SELECT MAX(version) + 1, 'later', 'SELECT 1' FROM _tmt_state_migrations"
        )
        .run();
      newer.close();
      for (const args of [
        ['checklist', 'ls', '--room', room.id],
        create('two', '77777777-7777-4777-8777-777777777777'),
      ]) {
        const refused = await squad(sandbox, args);
        expect(refused.status).toBe(1);
        expect(refused.body.error.code).toBe('CHECKLIST_STORAGE_ERROR');
        expect(refused.body.error.message).toContain('Upgrade Ops');
      }
      expect(storedDocument(database, 'checklist', room.id)).toEqual(before);
    });
  }, 120_000);
});

describe('Squad cron clock', () => {
  it('keeps status read-only and admits exact paused manual sends through the explicit actor', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const user = await identity(sandbox, 'Ben');
      const lead = await identity(sandbox, 'Sol');
      const worker = await identity(sandbox, 'worker');
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
      expect((await squad(sandbox, ['lead', 'Sol', '--yes'])).status).toBe(0);
      expect((await squad(sandbox, ['add', 'worker'])).status).toBe(0);
      const root = parseWholeStdout(
        await runCli(sandbox, ['api'], {
          stdin: JSON.stringify({ version: 1, operation: 'storage.root', input: {} }),
        })
      ).dataRoot as string;
      const directory = path.join(root, 'ops', 'cron');
      const absent = await squad(sandbox, ['cron', 'clock']);
      expect(absent).toMatchObject({ status: 0, body: { clock: { state: 'no clock' } } });
      expect(existsSync(directory)).toBe(false);
      const help = await runCli(sandbox, ['ops', 'squad', 'cron', '--help']);
      expect(help.status).toBe(0);
      for (const command of ['send', 'run', 'tick', 'clock']) {
        expect(help.stdout).toMatch(new RegExp(`^  ${command}\\s`, 'm'));
      }
      // The sandbox marks this process as an agent. It cannot borrow the
      // recorded user's authority merely because there is no bound pane.
      const message = 'literal {time}\nmanual reminder';
      const unbound = await squad(sandbox, [
        'cron',
        'add',
        'product',
        'worker',
        '--every',
        '1h',
        '--paused',
        message,
      ]);
      expect(unbound).toMatchObject({
        status: 1,
        body: { error: { code: 'SQUAD_SENDER_UNKNOWN' } },
      });
      expect(await canonicalJobs(sandbox)).toHaveLength(0);
      const added = await cronAsBen(sandbox, [
        'add',
        'product',
        'worker',
        '--every',
        '1h',
        '--paused',
        message,
      ]);
      expect(added.status, JSON.stringify(added.body)).toBe(0);
      const publicJobs = await canonicalJobs(sandbox);
      expect(publicJobs).toHaveLength(1);
      const before = await canonicalJob(sandbox, publicJobs[0].jobId);
      const denied = await squad(sandbox, [
        'cron',
        'send',
        'product',
        'c1',
        '--identity',
        'worker',
      ]);
      expect(denied).toMatchObject({
        status: 1,
        body: { error: { code: 'SQUAD_CRON_PERMISSION_DENIED' } },
      });
      const first = await squad(sandbox, ['cron', 'send', 'product', 'c1', '--identity', 'Sol']);
      const second = await squad(sandbox, ['cron', 'send', 'product', 'c1', '--identity', 'Ben']);
      expect(first.status, JSON.stringify(first.body)).toBe(0);
      expect(second.status, JSON.stringify(second.body)).toBe(0);
      expect(first.body.dispatch.operationId).not.toBe(second.body.dispatch.operationId);
      const after = await canonicalJob(sandbox, publicJobs[0].jobId);
      expect(after.definition).toEqual(before.definition);
      expect(after.revision).toBe(before.revision);
      expect(after.manualPause).toEqual(before.manualPause);
      const db = new Database(sandbox.database, { readonly: true });
      try {
        expect(
          db
            .prepare(`SELECT recipient_identity_id AS recipient, originator_identity_id AS actor,
          room_id AS room, message_text AS message, origin FROM request_attempts WHERE request_kind='request' ORDER BY rowid`)
            .all()
        ).toEqual([
          {
            recipient: worker,
            actor: lead,
            room: added.body.job.roomId,
            message,
            origin: 'automation',
          },
          {
            recipient: worker,
            actor: user,
            room: added.body.job.roomId,
            message,
            origin: 'automation',
          },
        ]);
      } finally {
        db.close();
      }
      const current = await squad(sandbox, ['cron', 'clock']);
      expect(current).toMatchObject({ status: 0, body: { clock: { state: 'no clock' } } });
      expect(existsSync(path.join(root, 'tick', 'clock.json'))).toBe(false);
      // Exact running-holder age/status and shutdown are exercised against a real
      // Core clock in orchestration/tick.rs and the private-tmux clock scenario.
    });
  }, 20_000);
});

describe('WP2 squad workspace services', () => {
  it('renames the same room and timer namespace without reusing deleted job ids', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      await identity(sandbox, 'Ben');
      const worker = await identity(sandbox, 'worker');
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
      expect((await squad(sandbox, ['add', 'worker'])).status).toBe(0);
      expect((await squad(sandbox, ['set', 'worker', 'state=working'])).status).toBe(0);
      const originalRoom = parseWholeStdout(
        await runCli(sandbox, ['room', 'show', 'squad-product', '--json'])
      ).room as { id: string };
      expect(
        (
          await cronAsBen(sandbox, [
            'add',
            'product',
            'worker',
            '--every',
            '1h',
            'bounded reminder',
          ])
        ).body.job.id
      ).toBe('c1');
      expect((await cronAsBen(sandbox, ['pause', 'product', 'c1'])).status).toBe(0);
      const before = (await squad(sandbox, ['cron', 'show', 'product', 'c1'])).body.job;
      const renamed = await squad(sandbox, [
        'rename',
        'product',
        'next',
        '--room-id',
        originalRoom.id,
      ]);
      expect(renamed.status, JSON.stringify(renamed.body)).toBe(0);
      expect(renamed.body).toMatchObject({
        roomId: originalRoom.id,
        roomStatus: 'Applied',
        ownedStatus: 'Applied',
        repair: null,
      });
      const currentRoom = parseWholeStdout(
        await runCli(sandbox, ['room', 'show', 'squad-next', '--json'])
      ).room as { id: string; memberIds: string[] };
      expect(currentRoom.id).toBe(originalRoom.id);
      expect(currentRoom.memberIds).toContain(worker);
      expect(observe(sandbox).metadata).toContainEqual({
        identity: 'worker',
        key: 'squad.next.state',
        value: 'working',
      });
      expect(
        observe(sandbox).metadata.some((field) => field.key.startsWith('squad.product.'))
      ).toBe(false);
      const listed = await squad(sandbox, ['cron', 'ls', '--squad', 'next']);
      expect(listed.body.jobs).toMatchObject([
        { id: 'c1', roomId: originalRoom.id, squad: 'next', pause: before.pause, state: 'paused' },
      ]);
      expect((await cronAsBen(sandbox, ['rm', 'next', 'c1'])).status).toBe(0);
      expect(
        (await cronAsBen(sandbox, ['add', 'next', 'worker', '--every', '1h', 'next reminder'])).body
          .job.id
      ).toBe('c2');
    });
  }, 60_000);

  it('keeps missing-owner pause after re-add and keeps an empty-store counter across rename', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      await identity(sandbox, 'Ben');
      const worker = await identity(sandbox, 'worker');
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
      expect((await squad(sandbox, ['add', 'worker'])).status).toBe(0);
      expect(
        (
          await cronAsBen(sandbox, [
            'add',
            'product',
            'worker',
            '--every',
            '1h',
            'retained reminder',
          ])
        ).body.job.id
      ).toBe('c1');
      const room = parseWholeStdout(
        await runCli(sandbox, ['room', 'show', 'squad-product', '--json'])
      ).room as { id: string };
      // Bypass Ops removal to pin the service's positive external-departure observation.
      expect(
        (await runCli(sandbox, ['room', 'leave', room.id, '--identity', worker, '--json'])).status
      ).toBe(0);
      const missing = (await squad(sandbox, ['cron', 'ls', '--squad', 'product'])).body.jobs[0];
      expect(missing).toMatchObject({
        state: 'paused',
        ownerMissing: true,
        stateLabel: 'paused · owner missing',
      });
      expect((await canonicalJobs(sandbox))[0].manualPause).toEqual(missing.pause);
      expect((await squad(sandbox, ['add', 'worker'])).status).toBe(0);
      expect((await squad(sandbox, ['cron', 'show', 'product', 'c1'])).body.job).toMatchObject({
        state: 'paused',
        ownerMissing: false,
        pause: missing.pause,
      });
      expect((await cronAsBen(sandbox, ['resume', 'product', 'c1'])).body.job.state).toBe('on');
      expect((await cronAsBen(sandbox, ['rm', 'product', 'c1'])).status).toBe(0);
      expect(
        (await squad(sandbox, ['rename', 'product', 'next', '--room-id', room.id])).status
      ).toBe(0);
      expect((await squad(sandbox, ['cron', 'ls', '--squad', 'next'])).body.jobs).toEqual([]);
      expect(
        (await cronAsBen(sandbox, ['add', 'next', 'worker', '--every', '1h', 'no duplicate c1']))
          .body.job.id
      ).toBe('c2');
    });
  }, 60_000);
});

describe('Squad cron management', () => {
  it('admits the user and lead, preserves exact jobs, and records announcements independently', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const user = await identity(sandbox, 'Ben');
      const lead = await identity(sandbox, 'Sol');
      const worker = await identity(sandbox, 'worker');
      const reviewer = await identity(sandbox, 'reviewer');
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
      expect((await squad(sandbox, ['lead', 'Sol', '--yes'])).status).toBe(0);
      expect((await squad(sandbox, ['add', 'worker', 'reviewer'])).status).toBe(0);
      const announcements = () => {
        const db = new Database(sandbox.database, { readonly: true });
        try {
          return db
            .prepare(`SELECT recipient_identity_id AS recipient, originator_identity_id AS actor,
            message_text AS message, request_kind AS kind FROM request_attempts ORDER BY rowid`)
            .all() as { recipient: string; actor: string | null; message: string; kind: string }[];
        } finally {
          db.close();
        }
      };
      const message = 'literal {time}\n! reminder';
      const added = await cronAsBen(sandbox, [
        'add',
        'product',
        'worker',
        '--every',
        '30m',
        message,
      ]);
      expect(added.status, JSON.stringify(added.body)).toBe(0);
      expect(added.body).toMatchObject({
        changed: true,
        warnings: [],
        job: { id: 'c1', ownerId: worker, message, state: 'on', revision: 1 },
      });
      expect(announcements()).toMatchObject([
        { recipient: worker, actor: user, kind: 'announcement' },
      ]);
      const activeText = await runCli(sandbox, ['ops', 'squad', 'cron', 'show', 'product', 'c1']);
      expect(activeText.status).toBe(0);
      expect(activeText.stdout).toContain('schedule');
      expect(activeText.stdout).not.toMatch(/^\s+pause\s/m);
      const root = parseWholeStdout(
        await runCli(sandbox, ['api'], {
          stdin: JSON.stringify({ version: 1, operation: 'storage.root', input: {} }),
        })
      ).dataRoot as string;
      expect(
        (await canonicalJob(sandbox, (await canonicalJobs(sandbox))[0].jobId)).definition.message
      ).toBe(message);
      // Jobs live in Core: cron commands never create the Ops database.
      expect(existsSync(opsDatabase(root))).toBe(false);
      const config = path.join(sandbox.globalDir, 'ops.toml');
      const originalConfig = readOpsConfig(config);
      const denied = await squad(sandbox, [
        'cron',
        'pause',
        'product',
        'c1',
        '--identity',
        'reviewer',
      ]);
      expect(denied.status).toBe(1);
      expect(denied.body.error.code).toBe('SQUAD_CRON_PERMISSION_DENIED');
      expect(announcements()).toHaveLength(1);
      const paused = await squad(sandbox, ['cron', 'pause', 'product', 'c1', '--identity', 'Sol']);
      expect(paused.body.job).toMatchObject({ state: 'paused', pause: { by: lead }, revision: 2 });
      const pausedText = await runCli(sandbox, ['ops', 'squad', 'cron', 'show', 'product', 'c1']);
      expect(pausedText.status).toBe(0);
      expect(pausedText.stdout).toMatch(/^\s+pause\s/m);
      expect(pausedText.stdout).toContain(lead);
      expect((await cronAsBen(sandbox, ['resume', 'product', 'c1'])).body.job.state).toBe('on');
      expect((await cronAsBen(sandbox, ['reassign', 'product', 'c1', 'reviewer'])).status).toBe(0);
      expect(announcements().slice(-2)).toMatchObject([
        { recipient: worker },
        { recipient: reviewer },
      ]);
      expect(announcements().at(-1)!.message).toContain('literal {time}\\n! reminder');
      expect(
        (await squad(sandbox, ['cron', 'show', 'product', 'c1'])).body.job.nextMs
      ).toHaveLength(3);
      expect(
        (await cronAsBen(sandbox, ['edit', 'product', 'c1', '--message', ' \n'])).body.error.code
      ).toBe('SQUAD_CRON_MESSAGE_INVALID');
      expect((await cronAsBen(sandbox, ['reassign', 'product', 'c1', 'Sol'])).status).toBe(0);
      const count = announcements().length;
      expect(
        (await squad(sandbox, ['cron', 'pause', 'product', 'c1', '--identity', 'Sol'])).status
      ).toBe(0);
      expect(
        (await squad(sandbox, ['cron', 'rm', 'product', 'c1', '--identity', 'Sol'])).status
      ).toBe(0);
      expect(announcements()).toHaveLength(count);
      expect(readOpsConfig(config)).toBe(originalConfig);
      expect(
        (
          await cronAsBen(sandbox, [
            'add',
            'product',
            'worker',
            '--at',
            '09:00',
            '--on',
            'weekdays',
            'check',
          ])
        ).body.job.id
      ).toBe('c2');
      const ownPause = await squad(sandbox, [
        'cron',
        'pause',
        'product',
        'c2',
        '--identity',
        'worker',
      ]);
      expect(ownPause.status).toBe(0);
      expect(ownPause.body.job).toMatchObject({
        ownerId: worker,
        state: 'paused',
        pause: { by: worker },
        revision: 2,
      });
      expect(announcements().at(-1)).toMatchObject({ recipient: lead, actor: worker });
      writeFileSync(config, originalConfig + '\n[tabs]\nhide=["product"]\n');
      expect((await squad(sandbox, ['cron', 'ls'])).body.jobs).toHaveLength(1);
      for (const notice of announcements()) {
        expect(notice.kind).toBe('announcement');
        expect(notice.message.startsWith('▚ ⏱')).toBe(true);
        expect(notice.message).not.toContain('\n');
      }
    });
  }, 60_000);

  it('pauses retired ownership, acknowledges its hook and never follows a reused room name', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      await identity(sandbox, 'Ben');
      const lead = await identity(sandbox, 'Sol');
      const worker = await identity(sandbox, 'worker');
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
      expect((await squad(sandbox, ['lead', 'Sol', '--yes'])).status).toBe(0);
      expect((await squad(sandbox, ['add', 'worker'])).status).toBe(0);
      const added = await cronAsBen(sandbox, [
        'add',
        'product',
        'worker',
        '--every',
        '1h',
        'check',
      ]);
      const oldRoom = added.body.job.roomId;
      expect((await runCli(sandbox, ['rm', 'worker', '--force', '--json'])).status).toBe(0);
      const retired = await squad(sandbox, ['cron', 'show', 'product', 'c1']);
      expect(retired.status, JSON.stringify(retired.body)).toBe(0);
      expect(retired.body.job).toMatchObject({
        state: 'no owner',
        ownerId: null,
        revision: 2,
        nextMs: [],
      });
      const db = new Database(sandbox.database, { readonly: true });
      try {
        expect(
          db
            .prepare(
              "SELECT state FROM identity_hooks WHERE consumer='squad-cron' AND identity_id=?"
            )
            .get(worker)
        ).toEqual({ state: 'delivered' });
        expect(
          db
            .prepare(
              'SELECT recipient_identity_id AS recipient, originator_identity_id AS actor, message_text AS message FROM request_attempts ORDER BY rowid DESC LIMIT 1'
            )
            .get()
        ).toMatchObject({
          recipient: lead,
          actor: null,
          message: expect.stringContaining('worker retired'),
        });
      } finally {
        db.close();
      }
      expect((await cronAsBen(sandbox, ['resume', 'product', 'c1'])).body.error.code).toBe(
        'SQUAD_CRON_NO_OWNER'
      );
      expect((await runCli(sandbox, ['room', 'rm', oldRoom, '--json'])).status).toBe(0);
      expect((await squad(sandbox, ['init', 'product'])).status).toBe(0);
      expect((await squad(sandbox, ['cron', 'ls'])).body.jobs).toEqual([]);
      expect((await squad(sandbox, ['cron', 'show', 'product', 'c1'])).body.error.code).toBe(
        'SQUAD_CRON_NOT_FOUND'
      );
      expect((await squad(sandbox, ['add', 'Sol'])).status).toBe(0);
      const replacement = await cronAsBen(sandbox, [
        'add',
        'product',
        'Sol',
        '--every',
        '1h',
        'new room',
      ]);
      expect(replacement.body.job.id).toBe('c1');
      expect(replacement.body.job.roomId).not.toBe(oldRoom);
    });
  }, 60_000);
});

describe('Squad checklist native commands', () => {
  const checklistId = '55555555-5555-4555-8555-555555555555';
  const itemId = '66666666-6666-4666-8666-666666666666';
  const otherId = '77777777-7777-4777-8777-777777777777';

  async function fixture(sandbox: Sandbox) {
    installSquad(sandbox);
    await identity(sandbox, 'Ben');
    const worker = await identity(sandbox, 'worker');
    expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
    expect((await squad(sandbox, ['add', 'worker'])).status).toBe(0);
    const room = parseWholeStdout(
      await runCli(sandbox, ['room', 'show', 'squad-product', '--json'])
    ).room as { id: string };
    const root = parseWholeStdout(
      await runCli(sandbox, ['api'], {
        stdin: JSON.stringify({ version: 1, operation: 'storage.root', input: {} }),
      })
    ).dataRoot as string;
    const directory = path.join(root, 'ops', 'checklist', room.id);
    const selected = ['--room', room.id, '--checklist', checklistId, '--item', itemId];
    return {
      worker,
      roomId: room.id,
      root,
      directory,
      database: opsDatabase(root),
      selected,
    };
  }

  // Observe metadata, dispatch/attention/request/hook state without invoking a product read.
  function unrelatedState(sandbox: Sandbox) {
    const db = new Database(sandbox.database, { readonly: true });
    try {
      const tables = db
        .prepare("SELECT name FROM sqlite_master WHERE type='table' ORDER BY name")
        .all() as { name: string }[];
      return {
        tables: Object.fromEntries(
          tables
            .filter(({ name }) => /request|dispatch|notification|hook|identity_metadata/.test(name))
            .map(({ name }) => [
              name,
              db
                .prepare(`SELECT * FROM "${name}"`)
                .all()
                .sort((a, b) => JSON.stringify(a).localeCompare(JSON.stringify(b))),
            ])
        ),
        squadConfig: existsSync(path.join(sandbox.globalDir, 'ops.toml'))
          ? readFileSync(path.join(sandbox.globalDir, 'ops.toml'))
          : null,
        coreConfig: existsSync(sandbox.globalConfig) ? readFileSync(sandbox.globalConfig) : null,
        localConfig: existsSync(sandbox.localConfig) ? readFileSync(sandbox.localConfig) : null,
      };
    } finally {
      db.close();
    }
  }

  it('binds real dispatch, alias, streams, revisions, full inventory, tombstones and inert content', async () => {
    await withSandbox(async (sandbox) => {
      const f = await fixture(sandbox);
      expect((await squad(sandbox, ['set', 'worker', 'state=busy', 'pending=review'])).status).toBe(
        0
      );
      const before = unrelatedState(sandbox);
      const cli = (words: string[]) => squad(sandbox, ['checklist', ...words]);
      const list = (filters: string[] = []) => cli(['ls', '--room', f.roomId, ...filters]);
      const mutation = (action: string, revision: number, options: string[] = []) =>
        cli([action, ...f.selected, '--expect-revision', String(revision), ...options]);
      const absent = await list();
      expect(absent).toMatchObject({
        status: 0,
        stderr: '',
        body: {
          action: 'list',
          totalCount: 0,
          matchedCount: 0,
          current: { checklistId: null, inventoryRevision: null, items: [], deletion: null },
        },
      });
      expect(existsSync(f.directory)).toBe(false);
      const body = `literal body\n\t$(touch ${path.join(sandbox.root, 'executed')}) !`;
      const created = await cli([
        'create',
        'Manually authored',
        ...f.selected,
        '--expect-inventory',
        'absent',
        '--body',
        body,
        '--reference',
        'https://example.invalid/inert',
      ]);
      expect(created).toMatchObject({
        status: 0,
        stderr: '',
        body: {
          action: 'create',
          itemId,
          itemRevision: 1,
          changed: true,
          current: {
            inventoryRevision: 1,
            items: [
              {
                id: itemId,
                revision: 1,
                title: 'Manually authored',
                body,
                reference: 'https://example.invalid/inert',
                assignee: null,
                completion: 'open',
                archived: false,
              },
            ],
          },
        },
      });
      const raw = () => storedDocument(f.database, 'checklist', f.roomId);
      const stored = () => JSON.parse(raw().toString('utf8'));
      expect(stored().items[0]).toMatchObject({
        id: itemId,
        revision: 1,
        title: 'Manually authored',
        body,
        reference: 'https://example.invalid/inert',
        assignee: null,
        completion: 'open',
        archived: false,
      });
      expect(statSync(f.database).mode & 0o777).toBe(0o600);
      expect(existsSync(path.join(sandbox.root, 'executed'))).toBe(false);
      const alias = await runCli(sandbox, [
        'ops',
        'sq',
        'checklist',
        'list',
        '--room',
        f.roomId,
        '--json',
      ]);
      expect(alias.status).toBe(0);
      expect(alias.stderr).toBe('');
      expect(parseWholeStdout(alias)).toEqual((await list()).body);
      // Seven actual content revisions provide the frozen revision7 -> revision8 example.
      for (let revision = 1; revision < 7; revision += 1) {
        expect(
          (await mutation('edit', revision, ['--title', `Draft ${revision}`])).body.itemRevision
        ).toBe(revision + 1);
      }
      const complete = await mutation('complete', 7);
      expect(complete).toMatchObject({
        status: 0,
        body: { itemRevision: 8, current: { inventoryRevision: 1 } },
      });
      const bytes = raw();
      const conflict = await mutation('edit', 7, ['--title', 'Retained draft']);
      expect(conflict).toMatchObject({
        status: 1,
        stderr: '',
        body: {
          error: {
            code: 'CHECKLIST_CONFLICT',
            current: {
              items: [{ id: itemId, revision: 8, title: 'Draft 6', completion: 'complete' }],
            },
          },
        },
      });
      expect(raw()).toEqual(bytes);
      const human = await runCli(sandbox, [
        'ops',
        'squad',
        'checklist',
        'complete',
        ...f.selected,
        '--expect-revision',
        '7',
      ]);
      expect(human.status).toBe(1);
      expect(human.stdout).toBe('');
      expect(human.stderr).toContain('error:');
      expect(human.stderr).toContain(`${itemId} revision 8`);
      expect((await mutation('complete', 8)).body).toMatchObject({
        changed: false,
        itemRevision: 8,
      });
      expect(raw()).toEqual(bytes);
      const second = await cli([
        'create',
        'Independent item',
        '--room',
        f.roomId,
        '--checklist',
        checklistId,
        '--item',
        otherId,
        '--expect-inventory',
        '1',
      ]);
      expect(second.body).toMatchObject({ itemRevision: 1, current: { inventoryRevision: 2 } });
      expect((await mutation('archive', 8)).body.itemRevision).toBe(9);
      const filtered = await list(['--completion', 'complete']);
      expect(filtered.body).toMatchObject({ totalCount: 2, matchedCount: 0 });
      const reorder = (inventory: number, order: string[]) =>
        cli([
          'reorder',
          '--room',
          f.roomId,
          '--checklist',
          checklistId,
          '--expect-inventory',
          String(inventory),
          '--order',
          JSON.stringify(order),
        ]);
      expect((await reorder(1, [otherId, itemId])).body.error.code).toBe('CHECKLIST_CONFLICT');
      expect((await reorder(2, [otherId])).body.error.code).toBe('CHECKLIST_INPUT_INVALID');
      expect((await reorder(2, [otherId, itemId])).body.current).toMatchObject({
        inventoryRevision: 3,
        items: [
          { id: otherId, revision: 1 },
          { id: itemId, revision: 9, archived: true },
        ],
      });
      expect((await mutation('restore', 9)).body.current.items[1]).toMatchObject({
        id: itemId,
        revision: 10,
        completion: 'complete',
        archived: false,
      });
      expect((await mutation('assign', 10, ['--assignee', f.worker])).body.itemRevision).toBe(11);
      expect(
        (await runCli(sandbox, ['room', 'leave', f.roomId, '--identity', f.worker, '--json']))
          .status
      ).toBe(0);
      expect((await list()).body.current.items[1].assignee).toEqual({
        id: f.worker,
        label: 'worker',
        available: false,
      });
      expect((await mutation('unassign', 11)).body.itemRevision).toBe(12);
      const deletion = await mutation('delete', 12, [
        '--expect-inventory',
        '3',
        '--confirm-item',
        itemId,
        '--confirm-revision',
        '12',
      ]);
      expect(deletion).toMatchObject({
        status: 0,
        body: {
          itemRevision: 13,
          current: { inventoryRevision: 4, deletion: { itemId, deletionRevision: 13 } },
        },
      });
      expect(stored().deleted).toEqual([
        { roomId: f.roomId, checklistId, itemId, deletionRevision: 13 },
      ]);
      expect(stored().items).toHaveLength(1);
      expect(raw().toString('utf8')).not.toContain('Draft 6');
      expect(raw().toString('utf8')).not.toContain(body);
      const deleted = await cli(['show', ...f.selected]);
      expect(deleted).toMatchObject({
        status: 1,
        stderr: '',
        body: {
          error: {
            code: 'CHECKLIST_DELETED',
            current: { deletion: { itemId, deletionRevision: 13 } },
          },
        },
      });
      expect(
        (await cli(['create', 'Reuse denied', ...f.selected, '--expect-inventory', '4'])).body.error
          .code
      ).toBe('CHECKLIST_DELETED');
      const empty = await cli([
        'delete',
        '--room',
        f.roomId,
        '--checklist',
        checklistId,
        '--item',
        otherId,
        '--expect-revision',
        '1',
        '--expect-inventory',
        '4',
        '--confirm-item',
        otherId,
        '--confirm-revision',
        '1',
      ]);
      expect(empty.status).toBe(0);
      expect((await list()).body).toMatchObject({
        totalCount: 0,
        matchedCount: 0,
        current: { checklistId, inventoryRevision: 5, items: [] },
      });
      // Room departure was intentional; all checklist operations themselves remain inert.
      const after = unrelatedState(sandbox);
      expect(after).toEqual(before);
    });
  }, 60_000);

  it('reads the mutation log of a list oldest first, pages it by cursor and logs a no-op as nothing', async () => {
    await withSandbox(async (sandbox) => {
      const f = await fixture(sandbox);
      const cli = (words: string[]) => squad(sandbox, ['checklist', ...words]);
      const events = (extra: string[] = []) => cli(['events', '--room', f.roomId, ...extra]);
      // Nothing yet: an empty page from the beginning, and the read created no checklist.
      expect(await events()).toMatchObject({
        status: 0,
        stderr: '',
        body: {
          action: 'events',
          roomId: f.roomId,
          events: [],
          nextCursor: 0,
          more: false,
          gap: null,
        },
      });
      expect(existsSync(f.directory)).toBe(false);

      expect(
        (await cli(['create', 'Manually authored', ...f.selected, '--expect-inventory', 'absent']))
          .status
      ).toBe(0);
      expect((await cli(['complete', ...f.selected, '--expect-revision', '1'])).body.changed).toBe(
        true
      );
      // Already complete: nothing moved, so nothing is logged.
      expect((await cli(['complete', ...f.selected, '--expect-revision', '2'])).body.changed).toBe(
        false
      );
      expect(
        (await cli(['edit', ...f.selected, '--expect-revision', '2', '--title', 'Renamed'])).status
      ).toBe(0);

      const all = await events();
      expect(all.status).toBe(0);
      type Logged = {
        id: number;
        roomId: string;
        memberId: string | null;
        checklistId: string;
        itemId: string | null;
        actorId: string;
        atMs: number;
        action: string;
        revision: number;
      };
      const logged = all.body.events as Logged[];
      expect(logged.map((event) => [event.action, event.revision])).toEqual([
        ['add', 1],
        ['complete', 2],
        ['edit', 3],
      ]);
      expect(logged[0]).toMatchObject({
        roomId: f.roomId,
        checklistId,
        itemId,
        memberId: null,
      });
      expect(new Set(logged.map((event) => event.actorId)).size).toBe(1);
      expect(logged[0]!.actorId).toMatch(/^[0-9a-f-]{36}$/);
      expect(logged.every((event, index) => index === 0 || event.id > logged[index - 1]!.id)).toBe(
        true
      );
      expect(
        logged.every((event, index) => index === 0 || event.atMs >= logged[index - 1]!.atMs)
      ).toBe(true);
      // The log carries identities and revisions, never the authored content.
      expect(JSON.stringify(all.body)).not.toContain('Renamed');
      expect(all.body).toMatchObject({ nextCursor: logged[2]!.id, more: false, gap: null });

      // A page is bounded; the cursor continues exactly after it.
      const first = await events(['--limit', '2']);
      expect(first.body).toMatchObject({ more: true, nextCursor: logged[1]!.id });
      expect((first.body.events as Logged[]).map((event) => event.action)).toEqual([
        'add',
        'complete',
      ]);
      const rest = await events(['--after', String(logged[1]!.id)]);
      expect(rest.body).toMatchObject({ more: false, nextCursor: logged[2]!.id });
      expect((rest.body.events as Logged[]).map((event) => event.action)).toEqual(['edit']);
      expect(await events(['--after', String(logged[2]!.id)])).toMatchObject({
        status: 0,
        body: { events: [], nextCursor: logged[2]!.id, more: false, gap: null },
      });

      for (const bad of [
        ['--limit', '0'],
        ['--limit', '501'],
        ['--after', '-1'],
        ['--after', 'x'],
      ]) {
        expect(await events(bad)).toMatchObject({
          status: 1,
          body: { error: { code: 'CHECKLIST_INPUT_INVALID' } },
        });
      }
    });
  });

  it('rejects operation inputs and grammar inputs alike with exit 1 without changing bytes', async () => {
    await withSandbox(async (sandbox) => {
      const f = await fixture(sandbox);
      const cli = (words: string[]) => squad(sandbox, ['checklist', ...words]);
      expect(
        (await cli(['create', 'Title', ...f.selected, '--expect-inventory', 'absent'])).status
      ).toBe(0);
      const stored = () => storedDocument(f.database, 'checklist', f.roomId);
      const bytes = stored();
      const before = unrelatedState(sandbox);
      const selected = [...f.selected, '--expect-revision', '1'];
      const invalid = [
        ['ls', '--room', 'product'],
        ['show', '--room', f.roomId, '--checklist', 'named', '--item', itemId],
        ['complete', ...f.selected, '--expect-revision', '0'],
        ['complete', ...f.selected, '--expect-revision', '-1'],
        ['complete', ...f.selected, '--expect-revision', '18446744073709551616'],
        ['edit', ...selected, '--title', ' '],
        ['edit', ...selected, '--body', '\u001b'],
        ['edit', ...selected, '--reference', 'file:///tmp/secret'],
        ['edit', ...selected, '--reference', ''],
        ['assign', ...selected, '--assignee', 'worker'],
        [
          'delete',
          ...selected,
          '--expect-inventory',
          '1',
          '--confirm-item',
          otherId,
          '--confirm-revision',
          '1',
        ],
        [
          'delete',
          ...selected,
          '--expect-inventory',
          '1',
          '--confirm-item',
          itemId,
          '--confirm-revision',
          '2',
        ],
        [
          'reorder',
          '--room',
          f.roomId,
          '--checklist',
          checklistId,
          '--expect-inventory',
          '1',
          '--order',
          '[1]',
        ],
        [
          'reorder',
          '--room',
          f.roomId,
          '--checklist',
          checklistId,
          '--expect-inventory',
          '1',
          '--order',
          JSON.stringify([itemId, itemId]),
        ],
      ];
      for (const words of invalid) {
        const result = await cli(words);
        expect(result, JSON.stringify(words)).toMatchObject({
          status: 1,
          stderr: '',
          body: { error: { code: 'CHECKLIST_INPUT_INVALID' } },
        });
        expect(stored()).toEqual(bytes);
      }
      const usage = [
        [],
        ['unknown'],
        // A bare ls is the caller's own list; a member needs the room it is in.
        ['ls', '--member', 'worker'],
        ['ls', '--room', f.roomId, '--completion', 'closed'],
        ['ls', '--room', f.roomId, '--identity', f.worker],
        ['edit', ...selected],
        ['edit', ...selected, '--body', 'x', '--clear-body'],
        ['edit', ...selected, '--reference', 'https://example.org', '--clear-reference'],
        ['delete', ...selected, '--expect-inventory', '1', '--yes'],
      ];
      for (const words of usage) {
        expect(await cli(words), JSON.stringify(words)).toMatchObject({
          status: 1,
          stderr: '',
          body: { error: { code: 'USAGE_ERROR', message: expect.stringMatching(/^error: /) } },
        });
        expect(stored()).toEqual(bytes);
      }
      expect(
        (await cli(['show', '--room', f.roomId, '--checklist', checklistId, '--item', otherId]))
          .body.error.code
      ).toBe('CHECKLIST_NOT_FOUND');
      expect(unrelatedState(sandbox)).toEqual(before);
      const help = await runCli(sandbox, ['ops', 'sq', 'checklist', '--help']);
      expect(help.status).toBe(0);
      expect(help.stderr).toBe('');
      expect(help.stdout).toMatch(/^  ls\s/m);
      expect(help.stdout).not.toMatch(/^  list\s/m);
      expect(help.stdout).not.toContain('--identity');
      const offline = {
        ...sandbox,
        cli: { executable: squadExecutable, args: [] },
        env: { ...sandbox.env, TMT_EXECUTABLE: 'relative-invalid-core' },
      };
      for (const words of [
        ['squad', 'checklist', '--help'],
        ['help', 'squad', 'checklist', 'delete'],
        ['squad', 'checklist', 'create', '--help'],
      ]) {
        const shown = await runCli(offline, words);
        expect(shown.status).toBe(0);
        expect(shown.stderr).toBe('');
        expect(shown.stdout).toContain('Usage: tmt ops squad checklist');
      }
      const completion = await runCli(offline, ['__complete', '--', 'squad', 'checklist', '']);
      expect(completion.status).toBe(0);
      expect(completion.stderr).toBe('');
      expect(completion.stdout.split('\n')).toContain('ls');
      expect(completion.stdout.split('\n')).not.toContain('list');
      const invalidBeforeDiscovery = await runCli(offline, [
        'squad',
        'checklist',
        'ls',
        '--room',
        'name',
        '--json',
      ]);
      expect(invalidBeforeDiscovery.status).toBe(1);
      expect(parseWholeStdout(invalidBeforeDiscovery)).toMatchObject({
        error: { code: 'CHECKLIST_INPUT_INVALID' },
      });
    });
  }, 60_000);

  it('keeps two squads, renamed rooms, readonly orphans and corrupt reads distinct', async () => {
    await withSandbox(async (sandbox) => {
      const f = await fixture(sandbox);
      const cli = (words: string[]) => squad(sandbox, ['checklist', ...words]);
      expect(
        (await cli(['create', 'Retained', ...f.selected, '--expect-inventory', 'absent'])).status
      ).toBe(0);
      expect((await squad(sandbox, ['init', 'other'])).status).toBe(0);
      const otherRoom = (
        parseWholeStdout(await runCli(sandbox, ['room', 'show', 'squad-other', '--json'])).room as {
          id: string;
        }
      ).id;
      expect((await cli(['ls', '--room', otherRoom])).body.current).toMatchObject({
        checklistId: null,
        items: [],
      });
      expect(existsSync(path.join(f.root, 'ops', 'checklist', otherRoom))).toBe(false);
      const original = storedDocument(f.database, 'checklist', f.roomId);
      const corrupt = Buffer.from('{"version":999}\n');
      replaceStoredDocument(f.database, 'checklist', f.roomId, corrupt);
      const failed = await cli(['ls', '--room', f.roomId]);
      expect(failed).toMatchObject({
        status: 1,
        stderr: '',
        body: { error: { code: 'CHECKLIST_STORAGE_ERROR' } },
      });
      expect(failed.body.error).not.toHaveProperty('current');
      expect(storedDocument(f.database, 'checklist', f.roomId)).toEqual(corrupt);
      replaceStoredDocument(f.database, 'checklist', f.roomId, original);
      // A database written by a newer Ops is refused with an upgrade hint, never overwritten.
      const newer = new Database(f.database);
      newer
        .prepare(
          "INSERT INTO _tmt_state_migrations(version, name, sql) SELECT MAX(version) + 1, 'later', 'SELECT 1' FROM _tmt_state_migrations"
        )
        .run();
      newer.close();
      const refused = await cli(['ls', '--room', f.roomId]);
      expect(refused).toMatchObject({
        status: 1,
        body: { error: { code: 'CHECKLIST_STORAGE_ERROR' } },
      });
      expect(refused.body.error.message).toContain('Upgrade Ops');
      expect(storedDocument(f.database, 'checklist', f.roomId)).toEqual(original);
      const restored = new Database(f.database);
      restored.prepare("DELETE FROM _tmt_state_migrations WHERE name = 'later'").run();
      restored.close();
      const beforeRename = parseWholeStdout(
        await runCli(sandbox, ['api'], {
          stdin: JSON.stringify({
            version: 1,
            operation: 'rooms.roster',
            input: { room: f.roomId },
          }),
        })
      );
      const renamed = await runCli(sandbox, ['api'], {
        stdin: JSON.stringify({
          version: 1,
          operation: 'rooms.write',
          identity: 'Ben',
          input: {
            roomId: f.roomId,
            room: {
              expectedRevision: (beforeRename.room as { revision: number }).revision,
              name: 'squad-renamed',
              memberIds: [f.worker],
            },
          },
        }),
      });
      expect(renamed.status, renamed.stdout).toBe(0);
      expect((await cli(['ls', '--room', f.roomId])).body.current.room).toMatchObject({
        id: f.roomId,
        name: 'renamed',
        available: true,
      });
      expect(storedDocument(f.database, 'checklist', f.roomId)).toEqual(original);
      expect((await runCli(sandbox, ['room', 'rm', f.roomId, '--json'])).status).toBe(0);
      const orphan = await cli(['ls', '--room', f.roomId]);
      expect(orphan).toMatchObject({
        status: 0,
        body: {
          current: {
            room: { id: f.roomId, name: null, available: false },
            checklistId,
            items: [{ id: itemId, title: 'Retained' }],
          },
        },
      });
      expect(
        (await cli(['complete', ...f.selected, '--expect-revision', '1'])).body.error.code
      ).toBe('CHECKLIST_ROOM_UNAVAILABLE');
      expect((await squad(sandbox, ['init', 'renamed'])).status).toBe(0);
      const successor = (
        parseWholeStdout(await runCli(sandbox, ['room', 'show', 'squad-renamed', '--json']))
          .room as { id: string }
      ).id;
      expect(successor).not.toBe(f.roomId);
      expect((await cli(['ls', '--room', successor])).body.current.checklistId).toBeNull();
      expect(storedDocument(f.database, 'checklist', f.roomId)).toEqual(original);
    });
  }, 60_000);
});

describe('Squad digest policies', () => {
  it('admits owner and lead, refuses other callers, preserves CAS and projects shared row policies', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const owner = await identity(sandbox, 'Owner');
      const lead = await identity(sandbox, 'Lead');
      const worker = await identity(sandbox, 'worker');
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Owner'])).status).toBe(0);
      expect((await squad(sandbox, ['lead', 'Lead', '--yes'])).status).toBe(0);
      expect(
        (await runCli(sandbox, ['room', 'join', 'squad-product', '--identity', 'worker', '--json']))
          .status
      ).toBe(0);
      const shim = path.join(sandbox.root, 'digest-core');
      const callerFile = path.join(sandbox.root, 'digest-caller.json');
      const callsFile = path.join(sandbox.root, 'digest-calls.jsonl');
      const modeFile = path.join(sandbox.root, 'digest-mode');
      // Only caller evidence and injected Core refusals are synthetic. All ordinary
      // API operations reach the sandbox native CLI and its real policy transaction.
      await writeExecutable(
        shim,
        `#!/usr/bin/env python3
import json,sys,subprocess,pathlib
root=pathlib.Path(__file__).parent
args=sys.argv[1:]
if args[0]=='whoami':
 value=json.loads((root/'digest-caller.json').read_text())
 print(json.dumps(value)); sys.exit(1 if 'error' in value else 0)
def refusal(q):
 if not q['operation'].startswith('digest.policy.'): return None
 with open(root/'digest-calls.jsonl','a') as f: f.write(json.dumps(q)+chr(10))
 mode=(root/'digest-mode').read_text()
 if mode=='old' or (mode=='conflict' and q['operation']!='digest.policy.show'):
  code='API_INPUT_INVALID' if mode=='old' else 'DIGEST_REVISION_CONFLICT'
  return json.dumps({'error':{'code':code,'message':'injected refusal'}})
 return None
cli=${JSON.stringify(sandbox.cli.executable)}
# A listing reuses one 'api --session': relay it a line at a time, observing the same calls.
if args[:2]==['api','--session']:
 child=subprocess.Popen([cli]+args,stdin=subprocess.PIPE,stdout=subprocess.PIPE)
 for line in sys.stdin.buffer:
  injected=refusal(json.loads(line))
  if injected is None:
   child.stdin.write(line); child.stdin.flush(); out=child.stdout.readline()
  else:
   out=(injected+chr(10)).encode()
  sys.stdout.buffer.write(out); sys.stdout.buffer.flush()
 child.stdin.close(); sys.exit(child.wait())
body=sys.stdin.buffer.read() if args[0]=='api' else None
if body:
 injected=refusal(json.loads(body))
 if injected is not None: print(injected); sys.exit(1)
result=subprocess.run([cli]+args,input=body)
sys.exit(result.returncode)
`,
        0o700
      );
      const asCaller = (id: string | null, name = 'caller') =>
        writeFileSync(
          callerFile,
          JSON.stringify(id ? { bound: true, id, name, lifetime: 'saved' } : { bound: false })
        );
      const digest = async (args: string[]) => {
        const result = await runCli(
          {
            ...sandbox,
            cli: { executable: squadExecutable, args: [] },
            env: { ...sandbox.env, TMT_EXECUTABLE: shim },
          },
          ['squad', ...args, '--json']
        );
        return { status: result.status, stderr: result.stderr, body: JSON.parse(result.stdout) };
      };
      const calls = () =>
        existsSync(callsFile)
          ? readFileSync(callsFile, 'utf8')
              .trim()
              .split('\n')
              .filter(Boolean)
              .map((line) => JSON.parse(line))
          : [];
      writeFileSync(modeFile, 'normal');
      const forwarded = await runCli({ ...sandbox, cli: { executable: shim, args: [] } }, [
        'config',
        'show',
        '--json',
      ]);
      expect(forwarded.status, forwarded.stderr).toBe(0);
      expect(JSON.parse(forwarded.stdout)).toHaveProperty('resolved');
      asCaller(owner, 'Owner');
      const set = await digest(['digest', 'worker', '1h30m', '--squad', 'product']);
      expect(set).toMatchObject({
        status: 0,
        stderr: '',
        body: {
          identityId: worker,
          revision: 1,
          active: true,
          ownerIdentityId: owner,
          setterIdentityId: owner,
          heldCount: 0,
        },
      });
      expect(set.body.remainingMs).toBeGreaterThan(5_390_000);
      const db = new Database(sandbox.database, { readonly: true });
      try {
        expect(
          db
            .prepare(
              'SELECT revision, owner_identity_id, setter_identity_id FROM focus_policies WHERE identity_id=?'
            )
            .get(worker)
        ).toEqual({ revision: 1, owner_identity_id: owner, setter_identity_id: owner });
      } finally {
        db.close();
      }
      expect((await digest(['digest', 'worker'])).body).toMatchObject({
        revision: 1,
        active: true,
        heldCount: 0,
      });
      asCaller(lead, 'Lead');
      const replaced = await digest(['digest', 'worker', '30m']);
      expect(replaced.body).toMatchObject({
        revision: 2,
        ownerIdentityId: owner,
        setterIdentityId: lead,
      });
      const request = calls().at(-1);
      expect(request).toEqual({
        version: 1,
        operation: 'digest.policy.set',
        input: {
          identityId: worker,
          ownerIdentityId: owner,
          setterIdentityId: lead,
          expectedRevision: 1,
          untilMs: replaced.body.digestUntilMs,
        },
      });
      // The member itself may, as with tmt digest; any other agent may not.
      asCaller(worker, 'worker');
      expect((await digest(['digest', 'worker'])).body).toMatchObject({ revision: 2 });
      asCaller(await identity(sandbox, 'Peer'), 'Peer');
      const before = calls().length;
      expect((await digest(['digest', 'worker', '30m'])).body.error.code).toBe(
        'SQUAD_DIGEST_PERMISSION_DENIED'
      );
      expect(calls().length).toBe(before);
      // A lead's rights are enough, also without leading this squad.
      expect(
        (await runCli(sandbox, ['orch', 'leads', 'set', 'Lead', 'Peer', '--yes', '--json'])).status
      ).toBe(0);
      expect((await digest(['digest', 'worker'])).body).toMatchObject({ revision: 2 });
      writeFileSync(
        callerFile,
        JSON.stringify({ error: { code: 'CALLER_IDENTITY_AMBIGUOUS', message: 'ambiguous' } })
      );
      expect((await digest(['digest', 'worker', 'off'])).body.error.code).toBe(
        'SQUAD_DIGEST_PERMISSION_DENIED'
      );
      const retired = await identity(sandbox, 'Retired');
      expect((await runCli(sandbox, ['rm', 'Retired', '--force', '--json'])).status).toBe(0);
      asCaller(retired, 'Retired');
      expect((await digest(['digest', 'worker', '30m'])).body.error.code).toBe(
        'SQUAD_DIGEST_PERMISSION_DENIED'
      );
      asCaller(owner, 'Owner');
      writeFileSync(modeFile, 'conflict');
      const conflict = await digest(['digest', 'worker', 'off']);
      expect(conflict.body.error.code).toBe('DIGEST_REVISION_CONFLICT');
      expect(conflict.body.error.message).toContain('Run the command again');
      expect(
        calls()
          .slice(-2)
          .map((call) => call.operation)
      ).toEqual(['digest.policy.show', 'digest.policy.clear']);
      writeFileSync(modeFile, 'normal');
      const held = await runCli(sandbox, [
        'talk',
        'worker',
        'Review after digest',
        '--identity',
        'Lead',
        '--detach',
        '--json',
      ]);
      expect(held.status).toBe(0);
      expect(JSON.parse(held.stdout)).toMatchObject({ digest: true, notification: 'held' });
      const inventory = await runCli(sandbox, ['api'], {
        stdin: JSON.stringify({
          version: 1,
          operation: 'digest.checklist.read',
          input: { identityId: worker },
        }),
      });
      expect(inventory.status).toBe(0);
      expect(JSON.parse(inventory.stdout).total).toBe(1);
      // A second room and repeated source sections still share one read.
      expect((await squad(sandbox, ['init', 'other'])).status).toBe(0);
      expect(
        (await runCli(sandbox, ['room', 'join', 'squad-other', '--identity', 'worker', '--json']))
          .status
      ).toBe(0);
      const readStart = calls().length;
      const listed = await digest(['ls']);
      expect(listed).toMatchObject({ status: 0, stderr: '' });
      expect(calls().slice(readStart)).toHaveLength(1);
      expect(new Set(calls().at(-1).input.identities).size).toBe(
        calls().at(-1).input.identities.length
      );
      const active = listed.body.squads
        .flatMap((doc: { sections: { rows: { id: string; digest?: unknown }[] }[] }) =>
          doc.sections.flatMap((section) => section.rows)
        )
        .filter((row: { id: string }) => row.id === worker);
      expect(active).toHaveLength(2);
      expect(active[0].digest).toEqual(active[1].digest);
      expect(active[0].digest).toMatchObject({
        active: true,
        digestUntilMs: replaced.body.digestUntilMs,
        heldCount: 1,
      });
      const cleared = await digest(['digest', 'worker', 'off', '--squad', 'product']);
      expect(cleared.body).toMatchObject({
        revision: 3,
        active: false,
        digestUntilMs: 0,
        remainingMs: 0,
      });
      const human = await runCli(
        {
          ...sandbox,
          cli: { executable: squadExecutable, args: [] },
          env: { ...sandbox.env, TMT_EXECUTABLE: shim },
        },
        ['squad', 'digest', worker, '--squad', 'product']
      );
      expect(human.status, human.stderr).toBe(0);
      expect(human.stdout).toContain('worker: digest off');
      expect(human.stdout).not.toContain(worker);
      const lastSet = await digest(['digest', 'worker', '1s', '--squad', 'product']);
      expect(lastSet.body.revision).toBe(4);
      // Seed an already expired persisted window to prove native observation,
      // without a wall-clock sleep. Renderer expiry uses an injected clock below.
      const writable = new Database(sandbox.database);
      try {
        writable.prepare('UPDATE focus_policies SET until_ms=1 WHERE identity_id=?').run(worker);
      } finally {
        writable.close();
      }
      expect((await digest(['digest', 'worker', '--squad', 'product'])).body).toMatchObject({
        revision: 4,
        active: false,
        remainingMs: 0,
      });
      writeFileSync(modeFile, 'old');
      expect(
        (await digest(['digest', 'worker', '30m', '--squad', 'product'])).body.error.code
      ).toBe('API_INPUT_INVALID');
      const degraded = await digest(['ls', '--squad', 'product']);
      expect(degraded).toMatchObject({ status: 0, stderr: '' });
      expect(degraded.body.sections[0].rows[0].digest).toBeUndefined();
      for (const duration of ['0s', '-1m', '24h1s']) {
        expect(
          (await digest(['digest', 'worker', duration, '--squad', 'product'])).body.error.code
        ).toBe('SQUAD_DIGEST_DURATION_INVALID');
      }
      const help = await runCli(sandbox, ['ops', 'sq', 'digest', '--help']);
      expect(help.status).toBe(0);
      expect(help.stdout).toContain('24h');
      expect(help.stdout).toContain('Showing, setting and clearing');
      expect(help.stdout).not.toContain('--every');
    });
    // About 26 sequential CLI processes, each through a Python caller shim; ~4.7 s in CI.
  }, 30_000);
});

describe('member session foreground handoff', () => {
  it.each([
    { move: false, host: 'tmux', unbound: undefined, reload: false },
    { move: true, host: 'tmux', unbound: undefined, reload: false },
    { move: false, host: 'tmux', unbound: true, reload: false },
    { move: false, host: 'herdr', unbound: true, reload: false },
    { move: false, host: 'tmux', unbound: undefined, reload: true },
  ])(
    'copies or confirms the exact UUID command with restored modes: %j',
    async ({ move, host, unbound, reload }) => {
      await withSandbox(async (sandbox) => {
        const bin = installSquad(sandbox, 'hosted');
        await identity(sandbox, 'Ben');
        const recipient = await identity(sandbox, 'worker');
        expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
        expect((await squad(sandbox, ['add', 'worker'])).status).toBe(0);
        // Pin the appearance, as in the composer PTY fixture: this peer tests
        // handoff rather than terminal background discovery.
        expect(
          (await runCli(sandbox, ['config', 'set', '--global', 'theme.base', 'tmt', '--json']))
            .status
        ).toBe(0);
        const root = path.join(sandbox.root, 'session-proof');
        mkdirSync(root);
        const copied = path.join(root, 'copied');
        const shellWord = (word: string) => `'${word.replaceAll("'", "'\\''")}'`;
        // A program, not a shell script: the board gives the clipboard program a
        // fixed limit, and a shell start-up would spend part of it on a loaded host.
        const config = path.join(sandbox.globalDir, 'ops.toml');
        writeFileSync(
          config,
          `${readOpsConfig(config)}\nclipboard = ${JSON.stringify(['/usr/bin/tee', copied])}\n`
        );
        // A quote and a space prove the copied command preserves argv. The
        // fixture advertises public memory but never launches a provider.
        const proxy = path.join(bin, "session-core's proxy");
        const producer = fileURLToPath(new URL('./ops-session-core.py', import.meta.url));
        writeExecutable(
          proxy,
          `#!/bin/sh\nexec /usr/bin/python3 ${shellWord(producer)} ${shellWord(path.join(root, 'wire.json'))} "$@"\n`,
          0o755
        );
        const peer = fileURLToPath(new URL('./ops-session-pty.py', import.meta.url));
        const env: NodeJS.ProcessEnv = { ...sandbox.env, TMT_AGENT: '1', BROWSER: '/usr/bin/true' };
        delete env.TMUX;
        delete env.TMUX_PANE;
        const result = spawnSync(
          'python3',
          [
            peer,
            JSON.stringify({
              root,
              proxy,
              ops: squadExecutable,
              cli: [sandbox.cli.executable, ...sandbox.cli.args],
              recipient,
              move,
              host,
              unbound,
              reload,
            }),
          ],
          { cwd: sandbox.cwd, env, encoding: 'utf8', timeout: 90_000, maxBuffer: 1024 * 1024 }
        );
        expect(result.status, result.stdout + result.stderr).toBe(0);
        const proof = JSON.parse(result.stdout);
        if (reload) {
          expect(proof).toMatchObject({
            mode: 'reload',
            samePid: true,
            freshSession: true,
            oldSessionGone: true,
            oldPipesGone: true,
            boardExit: 0,
          });
        } else if (unbound) {
          expect(proof).toMatchObject({
            mode: 'copy',
            copyOnly: true,
            foreground: false,
            host,
            copyAndCancelWithoutExec: true,
            terminalRestoredAfterQuit: true,
            activeReads: 0,
            boardExit: 0,
          });
        } else {
          expect(proof).toMatchObject({
            mode: move ? 'move' : 'resume',
            samePid: true,
            terminalRestoredBeforeExec: true,
            foreground: true,
            copyAndCancelWithoutExec: true,
            activeReads: 0,
            coreExit: 23,
          });
        }
        if (!reload) {
          expect(proof.argv).toEqual(['resume', ...(move ? ['--move'] : []), '--', recipient]);
        }
      });
    },
    120_000
  );
});

describe('composer terminal input', () => {
  it.each([
    { enhanced: true, lifecycle: 'quit', longBody: true },
    { enhanced: true, lifecycle: 'quit' },
    { enhanced: false, lifecycle: 'quit' },
    { enhanced: true, lifecycle: 'suspend' },
    { enhanced: true, lifecycle: 'reload' },
    { enhanced: true, lifecycle: 'term' },
    { enhanced: true, lifecycle: 'quit', requestTransition: 'settled' },
    { enhanced: true, lifecycle: 'quit', requestTransition: 'newer' },
  ])(
    'preserves multiline source and restores terminal modes: %j',
    async (scenario) => {
      await withSandbox(async (sandbox) => {
        installSquad(sandbox, 'hosted');
        const sender = await identity(sandbox, 'Ben');
        const recipient = await identity(sandbox, 'worker');
        expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
        expect((await squad(sandbox, ['add', 'worker'])).status).toBe(0);
        expect(
          (await runCli(sandbox, ['config', 'set', '--global', 'theme.base', 'tmt', '--json']))
            .status
        ).toBe(0);
        const peer = fileURLToPath(new URL('./ops-keyboard-pty.py', import.meta.url));
        const result = spawnSync(
          'python3',
          [
            peer,
            JSON.stringify({
              cli: [sandbox.cli.executable, ...sandbox.cli.args],
              sender,
              senderName: 'Ben',
              recipient,
              ...scenario,
            }),
          ],
          {
            cwd: sandbox.cwd,
            env: { ...sandbox.env, TMT_AGENT: '1', BROWSER: '/usr/bin/true' },
            encoding: 'utf8',
            timeout: 90_000,
            maxBuffer: 1024 * 1024,
          }
        );
        expect(result.status, result.stdout + result.stderr).toBe(0);
        const proof = JSON.parse(result.stdout);
        const multiline = scenario.enhanced
          ? '[product · worker] first\nsecond'
          : '[product · worker] first\nmiddle\nsecond';
        expect(proof.message).toBe(
          'requestTransition' in scenario
            ? '[product · worker-fresh] first\nsecond'
            : 'longBody' in scenario && scenario.longBody
              ? `${multiline}\n\n${Array.from({ length: 24 }, (_, index) => `fold line ${String(index).padStart(3, '0')}`).join('\n\n')}`
              : multiline
        );
        expect(proof.renderedInFull).toBe('longBody' in scenario && scenario.longBody === true);
        expect(proof.terminalRestored).toBe(true);
        expect(proof.queries).toBeGreaterThan(0);
        if (scenario.enhanced) {
          expect(proof.pushes).toBeGreaterThan(0);
          expect(proof.pops).toBe(proof.pushes);
        } else {
          expect(proof.pushes).toBe(0);
          expect(proof.pops).toBe(0);
        }
      });
    },
    120_000
  );
});

// #2342: a large board (72 panes, 30 members) paints at once and switches tabs without
// waiting. Measured on a release build: placeholder 0.5 ms, first frame 111 ms, fresh
// board 235 ms, a tab switch repaints in 10 ms. The budgets are ten times that, so only
// blocking work placed ahead of a frame fails, not a loaded CI machine.
describe('Ops return keys in private hosts', () => {
  const quote = (value: string) => "'" + value.replaceAll("'", "'\\''") + "'";
  function entries(sandbox: Sandbox): { pane: string; room: string | null }[] {
    const directory = path.join(sandbox.root, 'cache', 'tmt-ops', 'board-panes');
    if (!existsSync(directory)) return [];
    return readdirSync(directory)
      .filter((file) => file.endsWith('.json'))
      .map((file) => JSON.parse(readFileSync(path.join(directory, file), 'utf8')));
  }

  it('uses the installed tmux return command to select the live board for the caller squad', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const scratch = startPrivateTmux(sandbox, 'return', undefined, { setupComplete: false });
      const { tmux } = scratch;
      const worker = tmux(['new-session', '-d', '-s', 'return', '-P', '-F', '#{pane_id}', 'cat']);
      const server = tmux(['display-message', '-p', '#{pid}']);
      const session = tmux(['display-message', '-p', '-t', worker, '#{session_id}']).slice(1);
      sandbox.env.TMUX = `${scratch.socket},${server},${session}`;
      sandbox.env.TMUX_PANE = worker;
      const conf = path.join(sandbox.home, '.tmux.conf');
      const userConfig = '# fixture keys\r\nset -g mouse off\n';
      writeFileSync(conf, userConfig);
      let client: ReturnType<typeof spawn> | undefined;
      try {
        await identity(sandbox, 'Ben');
        const bound = await runCli(sandbox, ['add', worker, 'runner', '--json']);
        expect(bound.status, bound.stderr).toBe(0);
        expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
        expect((await squad(sandbox, ['add', 'runner'])).status).toBe(0);
        const config = path.join(sandbox.globalDir, 'ops.toml');
        writeFileSync(config, readOpsConfig(config) + '\n[tmux]\nback = "G"\n');
        const launch = (name: string, suffix = '') =>
          tmux([
            'new-window',
            '-d',
            '-t',
            'return',
            '-P',
            '-F',
            '#{pane_id}',
            '-n',
            name,
            `exec ${quote(sandbox.cli.executable)} ops ui${suffix}`,
          ]);
        const board = launch('board', ' --squad product');
        await vi.waitFor(
          () =>
            expect(entries(sandbox).find((entry) => entry.pane === board)?.room).toEqual(
              expect.any(String)
            ),
          { timeout: 10_000 }
        );
        const other = launch('other');
        await vi.waitFor(
          () =>
            expect(entries(sandbox)).toEqual(
              expect.arrayContaining([expect.objectContaining({ pane: other, room: null })])
            ),
          { timeout: 10_000 }
        );
        assertPrivateSocket(scratch.socket, sandbox.root);
        const env = { ...sandbox.env };
        delete env.TMUX;
        delete env.TMUX_PANE;
        client = spawn(
          scratch.executable,
          ['-S', scratch.socket, '-C', 'attach-session', '-t', 'return'],
          {
            env,
            stdio: ['pipe', 'ignore', 'ignore'],
          }
        );
        client.stdout?.resume();
        let clientError = '';
        client.stderr?.on('data', (data) => {
          clientError += data.toString();
        });
        await vi.waitFor(() =>
          expect(tmux(['list-clients', '-F', '#{client_pid}']), clientError).toBe(
            String(client?.pid)
          )
        );
        tmux(['select-window', '-t', worker]);
        const install = await ops(sandbox, ['hotkeys', 'install', '--yes', '--config', conf]);
        expect(install.body.installed).toBe(true);
        expect(tmux(['list-keys', '-T', 'prefix', 'G'])).toContain('ops hotkeys invoke return');
        const result = await ops(sandbox, ['hotkeys', 'invoke', 'return']);
        expect(result.body).toMatchObject({ hotkeyAction: 'go-to-board', pane: board });
        expect(tmux(['list-clients', '-F', '#{pane_id}'])).toBe(board);
        writeFileSync(config, readOpsConfig(config).replace('back = "G"', 'back = "F12"'));
        tmux(['bind-key', '-T', 'prefix', 'F11', 'last-window']);
        const updated = await ops(sandbox, ['hotkeys', 'install', '--yes', '--config', conf]);
        expect(updated.status, updated.stderr).toBe(0);
        expect(tmux(['list-keys', '-T', 'prefix', 'F12'])).toContain('ops hotkeys invoke return');
        expect(scratch.run(['list-keys', '-T', 'prefix', 'G']).status).not.toBe(0);
        expect(tmux(['list-keys', '-T', 'prefix', 'F11'])).toContain('last-window');
        expect(readFileSync(conf, 'utf8')).toBe(userConfig);
        for (const pane of [board, other]) tmux(['send-keys', '-t', pane, 'q']);
        await vi.waitFor(() => expect(entries(sandbox)).toEqual([]), { timeout: 10_000 });
      } finally {
        client?.stdin?.end();
        scratch.stop();
        await vi.waitFor(() => expect(() => process.kill(Number(server), 0)).toThrow(), {
          timeout: 10_000,
        });
      }
    });
  }, 60_000);

  it.skipIf(!process.env.TMT_TEST_HERDR)(
    'uses Herdr’s prefix+G on a live board and opens a zoomed split when none is open',
    async () => {
      await withSandbox(async (sandbox) => {
        const bin = installSquad(sandbox);
        const directory = mkdtempSync(path.join(path.dirname(sandbox.root), 'ops-hdr-'));
        const socket = path.join(directory, 's.sock');
        assertPrivateSocket(socket, directory, {
          ...process.env,
          TMUX: process.env.HERDR_SOCKET_PATH,
        });
        expect(socket).not.toBe(process.env.HERDR_SOCKET_PATH);
        const config = path.join(directory, 'herdr.toml');
        const bindingLog = path.join(sandbox.root, 'herdr-key.log');
        const invocation = `PATH=${quote(bin)}:$PATH ${quote(sandbox.cli.executable)} ops hotkeys invoke return --json >>${quote(bindingLog)} 2>&1; exit $?`;
        const userConfig = `onboarding = false
[terminal]
shell_mode = "non_login"
[update]
version_check = false
manifest_check = false

# BEGIN tmt ops herdr keys
[[keys.command]]
key = "prefix+G"
type = "pane"
command = ${JSON.stringify(invocation)}
# END tmt ops herdr keys
`;
        writeFileSync(config, userConfig);
        const executable = process.env.TMT_TEST_HERDR!;
        for (const key of ['TMUX', 'TMUX_PANE', 'TMT_HOME', 'HERDR_ENV', 'HERDR_PANE_ID']) {
          delete sandbox.env[key];
        }
        sandbox.env.PATH = `${path.dirname(executable)}${path.delimiter}${sandbox.env.PATH}`;
        sandbox.env.HERDR_SOCKET_PATH = socket;
        sandbox.env.HERDR_CONFIG_PATH = config;
        sandbox.env.SHELL = '/bin/sh';
        const env = { ...sandbox.env };
        const run = (...args: string[]) =>
          spawnSync(executable, args, {
            env,
            encoding: 'utf8',
            timeout: 8_000,
          });
        const reply = (...args: string[]) => {
          const result = run(...args);
          expect(result.status, result.stderr).toBe(0);
          return JSON.parse(result.stdout).result;
        };
        const server = spawn(executable, ['server'], { env, stdio: 'ignore' });
        const scratch = startPrivateTmux(sandbox, 'herdr-client', undefined, {
          setupComplete: false,
        });
        try {
          await vi.waitFor(() =>
            expect(run('status', 'server').stdout).toContain('status: running')
          );
          const driver = path.join(path.dirname(sandbox.cli.executable), 'tmt-driver-herdr');
          expect((await runCli(sandbox, ['driver', 'install', driver, '--yes'])).status).toBe(0);
          await identity(sandbox, 'Ben');
          expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
          const opsConfig = path.join(sandbox.globalDir, 'ops.toml');
          writeFileSync(opsConfig, readOpsConfig(opsConfig) + '\n[herdr]\nback = "G"\n');
          const board = reply('workspace', 'create', '--label', 'board', '--focus').root_pane;
          const boardError = path.join(sandbox.root, 'board.stderr');
          const core = quote(sandbox.cli.executable);
          const opsCommand = `TMT_EXECUTABLE=${core} ${quote(squadExecutable)}`;
          const fromPane = async (pane: string, name: string, invocation: string) => {
            const output = path.join(sandbox.root, name);
            const partial = output + '.part';
            const command = `${invocation} --json >${quote(partial)} 2>>${quote(boardError)}; mv ${quote(partial)} ${quote(output)}`;
            expect(run('pane', 'run', pane, command).status).toBe(0);
            await vi.waitFor(
              () => expect(existsSync(output), readOpsConfig(boardError)).toBe(true),
              {
                timeout: 10_000,
              }
            );
            return JSON.parse(readFileSync(output, 'utf8'));
          };
          expect(
            (await fromPane(board.pane_id, 'client.json', `${core} focus --client`)).client
          ).toMatch(/^herdr:/);
          expect(
            run(
              'pane',
              'run',
              board.pane_id,
              `${opsCommand} ui --squad product 2>>${quote(boardError)}`
            ).status
          ).toBe(0);
          await vi
            .waitFor(
              () =>
                expect(entries(sandbox), readOpsConfig(boardError)).toEqual(
                  expect.arrayContaining([
                    expect.objectContaining({ pane: board.terminal_id, room: expect.any(String) }),
                  ])
                ),
              { timeout: 10_000 }
            )
            .catch((error) => {
              const process = reply('pane', 'process-info', '--pane', board.pane_id);
              const capture = run('pane', 'read', board.pane_id, '--lines', '16', '--raw');
              throw new Error(
                `The Herdr board did not register. ${JSON.stringify(process)}\n${capture.stdout}\n${readOpsConfig(boardError)}`,
                { cause: error }
              );
            });
          const other = reply('workspace', 'create', '--label', 'other board', '--focus').root_pane;
          expect(
            run('pane', 'run', other.pane_id, `${opsCommand} ui 2>>${quote(boardError)}`).status
          ).toBe(0);
          await vi.waitFor(
            () =>
              expect(entries(sandbox)).toEqual(
                expect.arrayContaining([
                  expect.objectContaining({ pane: other.terminal_id, room: null }),
                ])
              ),
            { timeout: 10_000 }
          );
          const caller = reply('workspace', 'create', '--label', 'caller', '--focus').root_pane;
          expect(await fromPane(caller.pane_id, 'bind.json', `${core} name runner`)).toMatchObject({
            name: 'runner',
            pane: caller.terminal_id,
          });
          expect((await squad(sandbox, ['add', 'runner'])).status).toBe(0);
          const client = scratch.tmux([
            'new-session',
            '-d',
            '-x',
            '115',
            '-y',
            '36',
            '-P',
            '-F',
            '#{pane_id}',
            `exec env -u TMUX -u TMUX_PANE TERM=xterm-256color ${quote(executable)}`,
          ]);
          const screen = () => scratch.tmux(['capture-pane', '-p', '-t', client]);
          const press = (...keys: string[]) => scratch.tmux(['send-keys', '-t', client, ...keys]);
          await vi.waitFor(() => expect(screen()).toContain('caller'), { timeout: 10_000 });
          const focusCaller = async (record: string) => {
            expect(
              await fromPane(caller.pane_id, record, `${core} focus ${quote(caller.terminal_id)}`)
            ).toMatchObject({ focused: { pane: caller.terminal_id } });
            await vi.waitFor(() =>
              expect(reply('pane', 'current').pane.terminal_id).toBe(caller.terminal_id)
            );
          };
          await focusCaller('first-caller-focus.json');
          const members = await fromPane(caller.pane_id, 'listed.json', `${core} ls`);
          expect(
            members.identities.find((member: { name: string }) => member.name === 'runner')
          ).toMatchObject({
            presence: 'active',
            pane: caller.terminal_id,
          });
          const pressReturn = async (expected: Record<string, unknown>) => {
            writeFileSync(bindingLog, '');
            press('C-b', 'G');
            await vi.waitFor(
              () => expect(JSON.parse(readOpsConfig(bindingLog))).toMatchObject(expected),
              {
                timeout: 10_000,
              }
            );
          };
          await pressReturn({ hotkeyAction: 'go-to-board', pane: board.terminal_id });
          await vi.waitFor(() => {
            expect(reply('pane', 'current').pane.terminal_id).toBe(board.terminal_id);
            const panes = reply('pane', 'list').panes.map(
              (pane: { terminal_id: string }) => pane.terminal_id
            );
            expect(panes.sort()).toEqual(
              [board.terminal_id, caller.terminal_id, other.terminal_id].sort()
            );
          });
          expect(run('pane', 'close', board.pane_id).status).toBe(0);
          expect(run('pane', 'close', other.pane_id).status).toBe(0);
          await focusCaller('fallback-caller-focus.json');
          await pressReturn({ hotkeyAction: 'popup' });
          await vi.waitFor(
            () => {
              const fresh = entries(sandbox).find((entry) => entry.pane !== board.terminal_id);
              expect(fresh).toBeDefined();
              const current = reply('pane', 'current').pane;
              expect(current.terminal_id).toBe(fresh?.pane);
              const panes = reply('pane', 'list').panes.map(
                (pane: { terminal_id: string }) => pane.terminal_id
              );
              expect(panes.sort()).toEqual([caller.terminal_id, current.terminal_id].sort());
              const { snapshot } = reply('api', 'snapshot');
              expect(snapshot.layouts).toEqual(
                expect.arrayContaining([
                  expect.objectContaining({ focused_pane_id: current.pane_id, zoomed: true }),
                ])
              );
            },
            { timeout: 10_000 }
          );
          expect(readFileSync(config, 'utf8')).toBe(userConfig);
        } finally {
          run('server', 'stop');
          scratch.stop();
          await vi.waitFor(() => expect(server.exitCode).not.toBeNull(), { timeout: 10_000 });
          expect(existsSync(socket)).toBe(false);
          rmSync(directory, { recursive: true });
        }
      });
    },
    60_000
  );
});

describe('large board responsiveness', () => {
  const quitBoard = async (
    scratch: ReturnType<typeof startPrivateTmux>,
    pane: string,
    pid: number
  ) => {
    const exited = () => {
      try {
        process.kill(pid, 0);
        return false;
      } catch (error) {
        if ((error as NodeJS.ErrnoException).code === 'ESRCH') return true;
        throw error;
      }
    };
    if (exited()) return;
    scratch.run(['send-keys', '-t', pane, 'q']);
    await vi.waitFor(() => expect(exited()).toBe(true), {
      timeout: 10_000,
      interval: 25,
    });
  };

  it.each([
    { theme: 'tmt', width: 160 },
    { theme: 'tmt-light', width: 160 },
    { theme: 'NO_COLOR', width: 60 },
  ])(
    'selects rendered text on the first drag and sends inline quote folds: %j',
    async ({ theme, width }) => {
      await withSandbox(async (sandbox) => {
        const bin = installSquad(sandbox);
        const scratch = startPrivateTmux(sandbox, 'source');
        sandbox.env.TERM = 'xterm-256color';
        sandbox.env.COLORTERM = 'truecolor';
        if (theme === 'NO_COLOR') sandbox.env.NO_COLOR = '1';
        await identity(sandbox, 'Ben');
        const worker = await identity(sandbox, 'worker');
        expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
        expect((await squad(sandbox, ['add', 'worker'])).status).toBe(0);
        const copied = path.join(sandbox.root, 'selected.txt');
        const fail = path.join(sandbox.root, 'fail-copy');
        const clipboard = path.join(bin, 'record-selection');
        writeExecutable(
          clipboard,
          `#!/bin/sh\nif test -f '${fail}'; then exit 7; fi\ncat > '${copied}.tmp'\nmv '${copied}.tmp' '${copied}'\n`,
          0o755
        );
        const config = path.join(sandbox.globalDir, 'ops.toml');
        writeFileSync(
          config,
          `${readOpsConfig(config)}\nclipboard = ["${clipboard}"]\n[bind]\nz = "view-reply"\n`
        );
        if (theme !== 'NO_COLOR')
          expect(
            (await runCli(sandbox, ['config', 'set', '--global', 'theme.base', theme, '--json']))
              .status
          ).toBe(0);
        const sent = await runCli(sandbox, [
          'talk',
          'worker',
          'source selection proof',
          '--identity',
          'Ben',
          '--room',
          'squad-product',
          '--detach',
          '--json',
        ]);
        expect(sent.status).toBe(0);
        const request = JSON.parse(sent.stdout).requestId;
        const incoming = await runCli(sandbox, [
          'x',
          'show',
          request,
          '--incoming',
          '--identity',
          'worker',
          '--json',
        ]);
        expect(incoming.status).toBe(0);
        const raw = 'first **styled** passage\nsecond line';
        expect(
          (
            await runCli(sandbox, [
              'reply',
              request,
              '--receipt',
              JSON.parse(incoming.stdout).exchange.reply.receipt,
              '--message',
              raw,
              '--json',
            ])
          ).status
        ).toBe(0);
        const { tmux } = scratch;
        tmux([
          'new-session',
          '-d',
          '-s',
          'source',
          '-c',
          sandbox.root,
          '-x',
          String(width),
          '-y',
          '36',
          '/bin/sh',
        ]);
        const server = Number(tmux(['display-message', '-p', '#{pid}']));
        const pane = tmux(['display-message', '-p', '#{pane_id}']);
        const boardPid = Number(tmux(['display-message', '-p', '-t', pane, '#{pane_pid}']));
        const screen = () => tmux(['capture-pane', '-p', '-t', pane]);
        const captures: { scene: string; text: string; ansi: string }[] = [];
        const capture = (scene: string) =>
          captures.push({
            scene,
            text: screen(),
            ansi: tmux(['capture-pane', '-p', '-e', '-t', pane]),
          });
        const shellQuote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;
        try {
          const colour = theme === 'NO_COLOR' ? 'env NO_COLOR=1' : 'env -u NO_COLOR';
          tmux([
            'send-keys',
            '-t',
            pane,
            '-l',
            `exec ${colour} ${shellQuote(sandbox.cli.executable)} ops ui --squad product --view copy-quote --reset-view`,
          ]);
          tmux(['send-keys', '-t', pane, 'Enter']);
          await vi.waitFor(
            () => {
              expect(screen()).toContain('TMT');
              expect(screen()).toContain('SQUAD / AGENT');
              if (width >= 100) expect(screen()).toContain('No current recipient observed.');
            },
            { timeout: 30_000, interval: 50 }
          );
          tmux(['send-keys', '-t', pane, 'Right']);
          await vi.waitFor(() => expect(screen()).toMatch(/^▌▾ product[ \t]+/m), {
            timeout: 10_000,
            interval: 50,
          });
          tmux(['send-keys', '-t', pane, 'End']);
          // Start at the final geometry: tmux's resize does not prove that
          // the board has repainted its pointer targets.
          if (width < 100) tmux(['send-keys', '-t', pane, 'Tab']);
          await vi.waitFor(() => expect(screen()).toContain('second line'), {
            timeout: 30_000,
            interval: 50,
          });
          let location = { x: 0, y: 0 };
          await vi.waitFor(
            () => {
              const lines = screen().split('\n');
              const y = lines.findIndex((line) => line.includes('first styled passage'));
              expect(y, screen()).toBeGreaterThanOrEqual(0);
              location = {
                x: [...lines[y]!.slice(0, lines[y]!.indexOf('first styled passage'))].length + 1,
                y: y + 1,
              };
            },
            { timeout: 10_000, interval: 50 }
          );
          const pointer = (button: number, x: number, end: 'M' | 'm' = 'M') =>
            tmux(['send-keys', '-t', pane, '-l', `\x1b[<${button};${x};${location.y}${end}`]);
          pointer(0, location.x);
          pointer(32, location.x + 12);
          await vi.waitFor(
            () => {
              expect(screen()).toContain('q› Quote');
              expect(screen()).not.toContain('Exact response source');
            },
            { timeout: 10_000, interval: 50 }
          );
          capture('selected-in-place');
          pointer(0, location.x + 12, 'm');
          let copyVerdict = '';
          await vi.waitFor(
            () => {
              const frame = screen();
              expect(frame.includes('Copied 16 characters') || frame.includes('Copy failed:')).toBe(
                true
              );
              copyVerdict = frame;
            },
            { timeout: 10_000, interval: 50 }
          );
          if (copyVerdict.includes('Copy failed:')) {
            throw new Error(`The board reported a copy failure:\n${copyVerdict}`);
          }
          expect(readFileSync(copied, 'utf8')).toBe('first **styled**');
          capture('copied');
          writeFileSync(fail, 'fail');
          tmux(['send-keys', '-t', pane, 'y']);
          await vi.waitFor(() => expect(screen()).toContain('Copy failed:'), {
            timeout: 10_000,
            interval: 50,
          });
          capture('clipboard-failed-quote-retained');
          tmux(['send-keys', '-t', pane, 'Enter']);
          await vi.waitFor(
            () =>
              expect(screen()).toContain(
                theme === 'NO_COLOR'
                  ? '[Quote worker: first **styled** x]'
                  : 'Quote · worker: first **styled** ×'
              ),
            {
              timeout: 10_000,
              interval: 50,
            }
          );
          tmux(['send-keys', '-t', pane, '-l', 'typed comment']);
          await vi.waitFor(() => expect(screen()).toContain('typed comment'), {
            timeout: 10_000,
            interval: 50,
          });
          capture('one-chip-draft');
          // The quote is an Editor fold above the empty line before the answer.
          // Moving to it keeps the caret in the Editor and Ctrl-P previews its
          // full source.
          tmux(['send-keys', '-t', pane, 'Home', 'Up', 'Up', 'End', 'C-p']);
          await vi.waitFor(() => expect(screen()).toContain('Quote · 16 chars · 1 line'), {
            timeout: 10_000,
            interval: 50,
          });
          capture('inline-quote-preview');
          tmux(['send-keys', '-t', pane, 'Escape']);
          await vi.waitFor(() => expect(screen()).not.toContain('Quote · 16 chars · 1 line'), {
            timeout: 10_000,
            interval: 50,
          });
          expect(tmux(['display-message', '-p', '-t', pane, '#{cursor_flag}'])).toBe('1');
          expect(screen()).toContain('typed comment');
          capture('inline-quote-caret');
          tmux(['send-keys', '-t', pane, 'Down', 'End', 'Enter']);
          let sentId = '';
          await vi.waitFor(
            async () => {
              const listing = await runCli(sandbox, ['api'], {
                stdin: JSON.stringify({
                  version: 1,
                  operation: 'requests.list',
                  input: { recipientId: worker, limit: 50 },
                }),
              });
              expect(listing.status, listing.stdout + listing.stderr).toBe(0);
              const items = JSON.parse(listing.stdout).items;
              expect(items).toHaveLength(2);
              sentId = items.find(
                (item: { requestId: string }) => item.requestId !== request
              ).requestId;
            },
            { timeout: 10_000, interval: 50 }
          );
          // Acceptance makes the row visible before Core settles its wake.
          // The board shows the unavailable recipient's outcome after settlement.
          await vi.waitFor(
            () => expect(screen()).toContain('○ queued, the agent could not be reached'),
            { timeout: 10_000, interval: 50 }
          );
          const delivered = await runCli(sandbox, ['api'], {
            stdin: JSON.stringify({
              version: 1,
              operation: 'requests.show',
              input: { requestId: sentId },
            }),
          });
          expect(delivered.status, delivered.stdout + delivered.stderr).toBe(0);
          const state = JSON.parse(delivered.stdout).messageState;
          expect(state.state).toBe('not_sent');
          await vi.waitFor(() => expect(screen()).toContain(`○ ${state.reason.text}`), {
            timeout: 10_000,
            interval: 50,
          });
          capture('sent');
          expect(JSON.parse(delivered.stdout).prompt.message).toBe(
            '[product · worker]\n> "first **styled**"\n\ntyped comment'
          );
          expect(
            JSON.parse((await runCli(sandbox, ['result', request, '--json'])).stdout).response
          ).toBe(raw);
          if (process.env.TMT_SELECTION_CAPTURES)
            writeFileSync(
              path.join(process.env.TMT_SELECTION_CAPTURES, `${theme}-${width}.json`),
              JSON.stringify({ theme, width, captures })
            );
        } finally {
          try {
            // The pane shell was replaced by the board. Let its existing
            // shutdown owner join workers before stopping the private server.
            scratch.run(['send-keys', '-t', pane, 'C-c']);
            await vi.waitFor(() => expect(() => process.kill(boardPid, 0)).toThrow(), {
              timeout: 10_000,
              interval: 25,
            });
          } finally {
            scratch.stop();
            await vi.waitFor(() => expect(() => process.kill(server, 0)).toThrow(), {
              timeout: 10_000,
              interval: 25,
            });
          }
        }
      });
    },
    90_000
  );

  const budgetMs = {
    placeholderStart: 100,
    firstFrame: 1500,
    freshBoard: 10_000,
    tabSwitch: 10_000,
  };

  it('member mention links keep raw drafts and open adjacent actions on the real board', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const scratch = startPrivateTmux(sandbox, 'mentions');
      sandbox.env.TERM = 'xterm-256color';
      sandbox.env.COLORTERM = 'truecolor';
      const { tmux } = scratch;
      await identity(sandbox, 'Ben');
      const worker = await identity(sandbox, 'worker');
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
      expect((await squad(sandbox, ['add', 'worker'])).status).toBe(0);
      const sent = await runCli(sandbox, [
        'talk',
        'worker',
        'mention source',
        '--identity',
        'Ben',
        '--room',
        'squad-product',
        '--detach',
        '--json',
      ]);
      expect(sent.status).toBe(0);
      const request = JSON.parse(sent.stdout).requestId;
      const incoming = await runCli(sandbox, [
        'x',
        'show',
        request,
        '--incoming',
        '--identity',
        'worker',
        '--json',
      ]);
      expect(incoming.status).toBe(0);
      const raw = 'Mention #tmt:worker with #tmt:unknown.';
      expect(
        (
          await runCli(sandbox, [
            'reply',
            request,
            '--receipt',
            JSON.parse(incoming.stdout).exchange.reply.receipt,
            '--message',
            raw,
            '--json',
          ])
        ).status
      ).toBe(0);
      tmux([
        'new-session',
        '-d',
        '-s',
        'mentions',
        '-c',
        sandbox.root,
        '-x',
        '160',
        '-y',
        '36',
        '/bin/sh',
      ]);
      const server = Number(tmux(['display-message', '-p', '#{pid}']));
      const pane = tmux(['display-message', '-p', '#{pane_id}']);
      const quote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;
      const screen = () => tmux(['capture-pane', '-p', '-t', pane]);
      const captures: { theme: string; width: number; text: string; ansi: string }[] = [];
      const draft = 'Keep #tmt:worker raw #tmt:unknown';
      try {
        for (const theme of ['tmt', 'tmt-light', 'NO_COLOR']) {
          if (theme === 'NO_COLOR') sandbox.env.NO_COLOR = '1';
          else {
            delete sandbox.env.NO_COLOR;
            expect(
              (await runCli(sandbox, ['config', 'set', '--global', 'theme.base', theme, '--json']))
                .status
            ).toBe(0);
          }
          tmux(['set-environment', '-g', 'NO_COLOR', theme === 'NO_COLOR' ? '1' : '']);
          tmux(['resize-window', '-t', 'mentions', '-x', '160', '-y', '36']);
          const colour = theme === 'NO_COLOR' ? 'NO_COLOR=1' : 'env -u NO_COLOR';
          const trace = path.join(sandbox.root, `mentions-${theme}.jsonl`);
          const keys = path.join(sandbox.root, `mentions-${theme}.keys.jsonl`);
          // The board's key trace is the readiness boundary for key order: a key sent before
          // the board has handled the previous one can land in the wrong focus under load.
          const handled = (key: string) =>
            vi.waitFor(
              () => {
                const records = existsSync(keys)
                  ? readFileSync(keys, 'utf8')
                      .split('\n')
                      .filter(Boolean)
                      .map((line) => JSON.parse(line))
                      .filter((record) => record.event !== 'key_before')
                  : [];
                expect(records.at(-1)?.key).toBe(key);
              },
              { timeout: 10_000, interval: 25 }
            );
          tmux([
            'send-keys',
            '-t',
            pane,
            '-l',
            `${colour} TMT_OPS_TIMING_TRACE=${quote(trace)} TMT_OPS_TEST_KEY_TRACE=${quote(keys)} ${quote(sandbox.cli.executable)} ops ui --squad product --view mentions --reset-view`,
          ]);
          tmux(['send-keys', '-t', pane, 'Enter']);
          await vi.waitFor(
            () => {
              expect(existsSync(trace)).toBe(true);
              expect(readFileSync(trace, 'utf8')).toContain('fresh_board');
              expect(screen()).toContain('room product');
              expect(screen()).toContain('No current recipient observed.');
            },
            { timeout: 30_000, interval: 50 }
          );
          tmux(['send-keys', '-t', pane, 'Right']);
          await vi.waitFor(() => expect(screen()).toMatch(/^▌▾ product[ \t]+/m), {
            timeout: 10_000,
            interval: 25,
          });
          tmux(['send-keys', '-t', pane, 'End']);
          await vi.waitFor(() => expect(screen()).toContain('Mention worker with #tmt:unknown.'), {
            timeout: 30_000,
            interval: 50,
          });
          tmux(['send-keys', '-t', pane, 'Enter']);
          tmux(['send-keys', '-t', pane, '-l', draft]);
          tmux(['send-keys', '-t', pane, 'Escape']);
          await vi.waitFor(() => expect(screen()).toContain('Keep worker raw #tmt:unknown'), {
            timeout: 10_000,
            interval: 25,
          });
          // Each wait names its step and fails with the screen it saw, so a layout that never
          // settled is visible in the failure instead of a bare missing-text assertion.
          const until = (step: string, check: (shown: string) => void) =>
            vi.waitFor(
              () => {
                const shown = screen();
                try {
                  check(shown);
                } catch (error) {
                  throw new Error(`${step}\n${shown}`, { cause: error });
                }
              },
              { timeout: 10_000, interval: 25 }
            );
          // The narrow read-focus layout is covered by the Rust reader-link test (#6398).
          for (const width of [160, 100]) {
            tmux(['resize-window', '-t', 'mentions', '-x', String(width), '-y', '36']);
            // The tree has focus here (the first pass comes from Escape, the later ones from the
            // Escape ending the last pass), and its draft shows at every width. The transcript
            // does not: below about 100 columns it needs the conversation focus.
            await until(`tree focus at ${width} columns`, (shown) => {
              expect(tmux(['display-message', '-p', '-t', pane, '#{pane_width}'])).toBe(
                String(width)
              );
              expect(shown).toContain('Keep worker raw #tmt:unknown');
              expect(shown).toContain('↑↓←→ move');
            });
            // The Escape that left the composer must be handled first, or Tab reaches the
            // composer instead of the tree.
            await handled('Esc');
            // Tab enters read focus, where the mention shows at every width.
            tmux(['send-keys', '-t', pane, 'Tab']);
            await until(`read focus at ${width} columns`, (shown) => {
              expect(shown).toContain('Mention worker with #tmt:unknown.');
              expect(shown).toContain('Enter actions');
            });
            // Right selects its first visible member link.
            tmux(['send-keys', '-t', pane, 'Right', 'Enter']);
            await until(`mention actions at ${width} columns`, (menu) => {
              expect(menu).toContain('Message');
              expect(menu).toContain('Show in Agents');
              // This identity has no host binding: unavailable actions are hidden.
              expect(menu).not.toContain('Jump to host');
            });
            captures.push({
              theme,
              width,
              text: screen(),
              ansi: tmux(['capture-pane', '-p', '-e', '-t', pane]),
            });
            // Message is first; keep testing explicit Show in Agents navigation
            // without sending the retained draft.
            tmux(['send-keys', '-t', pane, 'Down', 'Enter']);
            await vi.waitFor(() => expect(screen()).not.toContain('Show in Agents'), {
              timeout: 10_000,
              interval: 25,
            });
            tmux(['send-keys', '-t', pane, 'Enter']);
            await vi.waitFor(() => expect(screen()).toContain(draft), {
              timeout: 10_000,
              interval: 25,
            });
            tmux(['send-keys', '-t', pane, 'Escape']);
          }
          tmux(['send-keys', '-t', pane, 'q']);
          await vi.waitFor(
            () =>
              expect(
                tmux(['display-message', '-p', '-t', pane, '#{pane_current_command}'])
              ).not.toBe('tmt-ops'),
            { timeout: 10_000, interval: 25 }
          );
        }
        const result = await runCli(sandbox, ['result', request, '--json']);
        expect(JSON.parse(result.stdout).response).toBe(raw);
        const listing = await runCli(sandbox, ['api'], {
          stdin: JSON.stringify({
            version: 1,
            operation: 'requests.list',
            input: { recipientId: worker, limit: 50 },
          }),
        });
        expect(JSON.parse(listing.stdout).items).toHaveLength(1);
        if (process.env.TMT_MENTION_CAPTURES)
          writeFileSync(process.env.TMT_MENTION_CAPTURES, JSON.stringify(captures));
      } finally {
        scratch.stop();
        await vi.waitFor(() => expect(() => process.kill(server, 0)).toThrow(), {
          timeout: 10_000,
          interval: 25,
        });
      }
    });
  }, 120_000);

  it('restores the sends of the user to an agent after an Ops restart without touching delivery state', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const scratch = startPrivateTmux(sandbox, 'restore');
      sandbox.env.TERM = 'xterm-256color';
      sandbox.env.NO_COLOR = '1';
      const { tmux } = scratch;
      await identity(sandbox, 'Ben');
      await identity(sandbox, 'worker');
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
      expect((await squad(sandbox, ['add', 'worker'])).status).toBe(0);
      const text = 'Please look at the retry loop before Friday';
      const sent = await runCli(sandbox, [
        'talk',
        'worker',
        text,
        '--identity',
        'Ben',
        '--room',
        'squad-product',
        '--detach',
        '--json',
      ]);
      expect(sent.status).toBe(0);
      const request = JSON.parse(sent.stdout).requestId;
      const durable = async () =>
        (await runCli(sandbox, ['inbox', '--identity', 'worker', '--json'])).stdout;
      const before = await durable();
      expect(before).toContain(request);
      tmux([
        'new-session',
        '-d',
        '-s',
        'restore',
        '-c',
        sandbox.root,
        '-x',
        '160',
        '-y',
        '36',
        '/bin/sh',
      ]);
      const server = Number(tmux(['display-message', '-p', '#{pid}']));
      const pane = tmux(['display-message', '-p', '#{pane_id}']);
      const screen = () => tmux(['capture-pane', '-p', '-t', pane]);
      const quote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;
      try {
        // Two separate Ops processes: the second knows nothing of the first.
        for (const launch of [1, 2]) {
          tmux([
            'send-keys',
            '-t',
            pane,
            '-l',
            `${quote(sandbox.cli.executable)} ops ui --squad product --reset-view`,
          ]);
          tmux(['send-keys', '-t', pane, 'Enter']);
          await vi.waitFor(() => expect(screen()).toContain('room product'), {
            timeout: 30_000,
            interval: 50,
          });
          tmux(['send-keys', '-t', pane, 'Right']);
          await vi.waitFor(() => expect(screen()).toMatch(/^▌▾ product[ \t]+/m), {
            timeout: 10_000,
            interval: 25,
          });
          tmux(['send-keys', '-t', pane, 'End']);
          await vi.waitFor(
            () => {
              const shown = screen();
              expect(shown, `launch ${launch}`).toContain(text);
              expect(shown).toContain('Ben');
            },
            { timeout: 30_000, interval: 50 }
          );
          tmux(['send-keys', '-t', pane, 'q']);
          await vi.waitFor(
            () =>
              expect(
                tmux(['display-message', '-p', '-t', pane, '#{pane_current_command}'])
              ).not.toBe('tmt-ops'),
            { timeout: 10_000, interval: 25 }
          );
        }
        // Reading history changed no delivery or acknowledgement state.
        expect(await durable()).toBe(before);
      } finally {
        scratch.stop();
        await vi.waitFor(() => expect(() => process.kill(server, 0)).toThrow(), {
          timeout: 10_000,
          interval: 25,
        });
      }
    });
  }, 120_000);

  it('writes OSC 8 around an http(s) link label only when the terminal is known to support it', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const scratch = startPrivateTmux(sandbox, 'links');
      sandbox.env.TERM = 'xterm-256color';
      sandbox.env.NO_COLOR = '1';
      const { tmux } = scratch;
      await identity(sandbox, 'Ben');
      await identity(sandbox, 'worker');
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
      expect((await squad(sandbox, ['add', 'worker'])).status).toBe(0);
      const sent = await runCli(sandbox, [
        'talk',
        'worker',
        'link source',
        '--identity',
        'Ben',
        '--room',
        'squad-product',
        '--detach',
        '--json',
      ]);
      expect(sent.status).toBe(0);
      const request = JSON.parse(sent.stdout).requestId;
      const incoming = await runCli(sandbox, [
        'x',
        'show',
        request,
        '--incoming',
        '--identity',
        'worker',
        '--json',
      ]);
      expect(incoming.status).toBe(0);
      expect(
        (
          await runCli(sandbox, [
            'reply',
            request,
            '--receipt',
            JSON.parse(incoming.stdout).exchange.reply.receipt,
            '--message',
            'Read [docs](https://example.com/x?a=1) or [mail](mailto:a@example.com) or [bad](javascript:alert(1)) now',
            '--json',
          ])
        ).status
      ).toBe(0);
      tmux([
        'new-session',
        '-d',
        '-s',
        'links',
        '-c',
        sandbox.root,
        '-x',
        '160',
        '-y',
        '36',
        '/bin/sh',
      ]);
      const server = Number(tmux(['display-message', '-p', '#{pid}']));
      const pane = tmux(['display-message', '-p', '#{pane_id}']);
      const screen = () => tmux(['capture-pane', '-p', '-t', pane]);
      const quote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;
      // What the board writes, as the program wrote it, before tmux interprets it.
      const launch = async (name: string, force: string | undefined) => {
        const bytes = path.join(sandbox.root, `${name}.bytes`);
        tmux(['pipe-pane', '-O', '-t', pane, `cat >> ${quote(bytes)}`]);
        const prefix = force === undefined ? 'env -u FORCE_HYPERLINK' : `FORCE_HYPERLINK=${force}`;
        tmux([
          'send-keys',
          '-t',
          pane,
          '-l',
          `${prefix} ${quote(sandbox.cli.executable)} ops ui --squad product --reset-view`,
        ]);
        tmux(['send-keys', '-t', pane, 'Enter']);
        await vi.waitFor(() => expect(screen()).toContain('room product'), {
          timeout: 30_000,
          interval: 50,
        });
        tmux(['send-keys', '-t', pane, 'Right']);
        await vi.waitFor(() => expect(screen()).toMatch(/^▌▾ product[ \t]+/m), {
          timeout: 10_000,
          interval: 25,
        });
        tmux(['send-keys', '-t', pane, 'End']);
        await vi.waitFor(() => expect(screen()).toContain('Read docs or mail or bad now'), {
          timeout: 30_000,
          interval: 50,
        });
        tmux(['send-keys', '-t', pane, 'q']);
        await vi.waitFor(
          () =>
            expect(tmux(['display-message', '-p', '-t', pane, '#{pane_current_command}'])).not.toBe(
              'tmt-ops'
            ),
          { timeout: 10_000, interval: 25 }
        );
        tmux(['pipe-pane', '-t', pane]);
        return readFileSync(bytes, 'latin1');
      };
      try {
        const forced = await launch('forced', '1');
        const esc = String.fromCharCode(27);
        const open = `${esc}]8;id=`;
        const end = `${esc}\\`;
        const close = `${esc}]8;;${end}`;
        const start = forced.indexOf(open);
        expect(start, 'the web link opens').toBeGreaterThanOrEqual(0);
        expect(forced.slice(start).startsWith(open)).toBe(true);
        const address = forced.indexOf(';https://example.com/x?a=1' + end, start);
        const label = forced.indexOf('docs', start);
        const closed = forced.indexOf(close, start);
        expect(address).toBeGreaterThan(start);
        expect(label).toBeGreaterThan(address);
        expect(closed).toBeGreaterThan(label);
        // Only the label sits inside the pair; the other schemes were never written.
        expect(forced.slice(start, closed)).not.toContain('Read');
        expect(forced).not.toContain(';mailto:');
        expect(forced).not.toContain('javascript:');
        // The pairs balance: every open is closed.
        expect(forced.split(open).length).toBe(forced.split(close).length);
        // Detached from any client, tmux reports no hyperlinks feature; forcing off wins too.
        for (const [name, force] of [
          ['auto', undefined],
          ['off', '0'],
        ] as const) {
          expect(await launch(name, force), name).not.toContain(`${esc}]8;`);
        }
      } finally {
        scratch.stop();
        await vi.waitFor(() => expect(() => process.kill(server, 0)).toThrow(), {
          timeout: 10_000,
          interval: 25,
        });
      }
    });
  }, 180_000);

  it('Global Range and Estimate basis controls open from real terminal clicks', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const scratch = startPrivateTmux(sandbox, 'impact');
      sandbox.env.TERM = 'xterm-256color';
      sandbox.env.NO_COLOR = '1';
      const { tmux } = scratch;
      await identity(sandbox, 'Ben');
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
      tmux([
        'new-session',
        '-d',
        '-s',
        'impact',
        '-c',
        sandbox.root,
        '-x',
        '160',
        '-y',
        '24',
        '/bin/sh',
      ]);
      const server = Number(tmux(['display-message', '-p', '#{pid}']));
      const pane = tmux(['display-message', '-p', '#{pane_id}']);
      const screen = () => tmux(['capture-pane', '-p', '-t', pane]);
      const quote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;
      const click = (label: string) => {
        const lines = screen().split('\n');
        const row = lines.findIndex((line) => line.includes(label));
        expect(row, screen()).toBeGreaterThanOrEqual(0);
        const column = lines[row]!.indexOf(label);
        for (const final of ['M', 'm'])
          tmux(['send-keys', '-t', pane, '-l', `\u001b[<0;${column + 1};${row + 1}${final}`]);
      };
      // The chip is hit-testable once the same frame has painted it at the same
      // cell on consecutive captures: a click sent while the board is still
      // relaying out lands on the previous frame's hit map and is lost (#8100).
      const settled = async (label: string) => {
        let last = '';
        let streak = 0;
        await vi.waitFor(
          () => {
            const lines = screen().split('\n');
            const row = lines.findIndex((line) => line.includes(label));
            const at = row < 0 ? '' : `${row}:${lines[row]!.indexOf(label)}`;
            streak = at !== '' && at === last ? streak + 1 : 0;
            last = at;
            expect(streak, `${label} not settled\n${screen()}`).toBeGreaterThanOrEqual(4);
          },
          { timeout: 10_000, interval: 50 }
        );
      };
      try {
        tmux([
          'send-keys',
          '-t',
          pane,
          '-l',
          `${quote(sandbox.cli.executable)} ops ui --squad product --reset-view`,
        ]);
        tmux(['send-keys', '-t', pane, 'Enter']);
        await vi.waitFor(() => expect(screen()).toContain('room product'), {
          timeout: 30_000,
          interval: 50,
        });
        tmux(['send-keys', '-t', pane, '2']);
        await vi.waitFor(() => expect(screen()).toMatch(/Range +1h ▾/), {
          timeout: 10_000,
          interval: 25,
        });
        await settled('1h ▾');
        click('1h ▾');
        await vi.waitFor(() => expect(screen()).toContain('┌ Range '), {
          timeout: 5_000,
          interval: 25,
        });
        const choices = screen().split('┌ Range ')[1]!.split('└')[0]!;
        expect(choices).toMatch(/1h +✓/);
        for (const range of ['60s', '5m', '10m', '30m', '1h', '3h', '6h', '1d', '7d', '30d']) {
          expect(choices).toMatch(new RegExp(`\\b${range}\\b`));
        }
        expect(choices).not.toContain('all time');
        tmux(['send-keys', '-t', pane, 'Escape']);
        await vi.waitFor(() => expect(screen()).not.toContain('┌ Range '), {
          timeout: 5_000,
          interval: 25,
        });
        await settled('1h ▾');
        click('1h ▾');
        await vi.waitFor(() => expect(screen()).toContain('┌ Range '));
        click('30m');
        await vi.waitFor(() => expect(screen()).toMatch(/Range +30m ▾/), {
          timeout: 5_000,
          interval: 25,
        });
        const evidence = 'Estimate basis · Evidence';
        expect(screen()).not.toContain(evidence);
        // Give the Settings and Actions lists room to show the rows we click.
        tmux(['resize-window', '-t', pane, '-y', '44']);
        tmux(['send-keys', '-t', pane, ',']);
        await vi.waitFor(
          () => {
            const frame = screen();
            expect(frame).toContain('Tab help');
            expect(frame).toContain('Actions');
          },
          { timeout: 5_000, interval: 25 }
        );
        // A click opens the chosen action list directly. Only the child owns the keys.
        click('Actions');
        await vi.waitFor(
          () => {
            const frame = screen();
            expect(frame).toContain('╭ Actions ');
            expect(frame).toContain('Enter runs · Esc closes');
            expect(frame).not.toContain('Tab help');
          },
          { timeout: 5_000, interval: 25 }
        );
        const selectedAction = (frame: string) => {
          const rows = frame.split('\n');
          const top = rows.findIndex((row) => row.includes('╭ Actions '));
          if (top < 0) return undefined;
          const left = rows[top]!.indexOf('╭ Actions ');
          for (let index = top + 1; index < rows.length; index++) {
            const row = rows[index]!;
            if (row.startsWith('╰', left)) break;
            const selected = row.slice(left).match(/^│[^│›]*›\s*([^│]+)│/);
            if (selected) {
              return { offset: index - top, text: selected[0], label: selected[1]!.trim() };
            }
          }
          return undefined;
        };
        // Distinct Actions rows can have the same label.
        let selected = await vi.waitFor(
          () => {
            const frame = screen();
            const row = selectedAction(frame);
            expect(row, frame).toBeTruthy();
            return row;
          },
          { timeout: 5_000, interval: 25 }
        );
        for (let presses = 0; !/^Checklist(?:\s|$)/.test(selected?.label ?? ''); presses++) {
          expect(
            presses,
            `Checklist not selected after 60 Down presses:\n${screen()}`
          ).toBeLessThan(60);
          const before = selected;
          tmux(['send-keys', '-t', pane, 'Down']);
          selected = await vi.waitFor(
            () => {
              const frame = screen();
              const after = selectedAction(frame);
              expect(after, frame).toBeTruthy();
              expect(after, frame).not.toEqual(before);
              return after;
            },
            { timeout: 5_000, interval: 25 }
          );
        }
        click('Estimate basis…');
        await vi.waitFor(() => expect(screen()).toContain(evidence), {
          timeout: 5_000,
          interval: 25,
        });
        tmux(['send-keys', '-t', pane, 'Escape']);
        await vi.waitFor(() => expect(screen()).not.toContain(evidence), {
          timeout: 5_000,
          interval: 25,
        });
        tmux(['send-keys', '-t', pane, 'Escape']);
        tmux(['send-keys', '-t', pane, 'q']);
        await vi.waitFor(
          () =>
            expect(tmux(['display-message', '-p', '-t', pane, '#{pane_current_command}'])).not.toBe(
              'tmt-ops'
            ),
          { timeout: 10_000, interval: 25 }
        );
      } finally {
        scratch.stop();
        await vi.waitFor(() => expect(() => process.kill(server, 0)).toThrow(), {
          timeout: 10_000,
          interval: 25,
        });
      }
    });
  }, 90_000);

  it('tmux gives the board a new-line key (Shift+Enter with csi-u, else Alt+Enter) while Enter still sends', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const config = path.join(sandbox.root, 'keys.tmux.conf');
      const scratch = startPrivateTmux(sandbox, 'keys', config);
      sandbox.env.TERM = 'xterm-256color';
      sandbox.env.NO_COLOR = '1';
      // `extended-keys-format` is tmux 3.5 or later; older servers keep the Alt+Enter fallback.
      const [, major = 0, minor = 0] = /(\d+)\.(\d+)/
        .exec(spawnSync(scratch.executable, ['-V'], { encoding: 'utf8' }).stdout)
        ?.map(Number) ?? [0, 0, 0];
      const csiU = major > 3 || (major === 3 && minor >= 5);
      writeFileSync(
        config,
        `set -g extended-keys on\n${csiU ? 'set -g extended-keys-format csi-u\n' : ''}`
      );
      const { tmux } = scratch;
      await identity(sandbox, 'Ben');
      await identity(sandbox, 'worker');
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
      expect((await squad(sandbox, ['add', 'worker'])).status).toBe(0);
      tmux([
        'new-session',
        '-d',
        '-s',
        'keys',
        '-c',
        sandbox.root,
        '-x',
        '160',
        '-y',
        '36',
        '/bin/sh',
      ]);
      const server = Number(tmux(['display-message', '-p', '#{pid}']));
      const pane = tmux(['display-message', '-p', '#{pane_id}']);
      const screen = () => tmux(['capture-pane', '-p', '-t', pane]);
      const quote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;
      try {
        expect(tmux(['show', '-sv', 'extended-keys'])).toBe('on');
        if (csiU) expect(tmux(['show', '-sv', 'extended-keys-format'])).toBe('csi-u');
        tmux([
          'send-keys',
          '-t',
          pane,
          '-l',
          `${quote(sandbox.cli.executable)} ops ui --squad product --reset-view`,
        ]);
        tmux(['send-keys', '-t', pane, 'Enter']);
        await vi.waitFor(() => expect(screen()).toContain('room product'), {
          timeout: 30_000,
          interval: 50,
        });
        tmux(['send-keys', '-t', pane, 'Right']);
        await vi.waitFor(() => expect(screen()).toMatch(/^▌▾ product[ \t]+/m), {
          timeout: 10_000,
          interval: 25,
        });
        tmux(['send-keys', '-t', pane, 'End']);
        tmux(['send-keys', '-t', pane, 'Enter']);
        tmux(['send-keys', '-t', pane, '-l', 'first line']);
        // tmux turns S-Enter into CSI 13;2u only because Ops asked for extended keys.
        tmux(['send-keys', '-t', pane, csiU ? 'S-Enter' : 'M-Enter']);
        tmux(['send-keys', '-t', pane, '-l', 'second line']);
        await vi.waitFor(
          () => {
            const text = screen();
            expect(text).toContain('first line');
            expect(text).toContain('second line');
            const lines = text.split('\n');
            expect(lines.findIndex((line) => line.includes('second line'))).toBe(
              lines.findIndex((line) => line.includes('first line')) + 1
            );
          },
          { timeout: 10_000, interval: 25 }
        );
        const inbox = async () =>
          (await runCli(sandbox, ['inbox', '--identity', 'worker', '--json'])).stdout;
        expect(await inbox()).not.toContain('first line');
        if (process.env.TMT_SHIFT_ENTER_CAPTURE)
          writeFileSync(process.env.TMT_SHIFT_ENTER_CAPTURE, screen());
        tmux(['send-keys', '-t', pane, 'Enter']);
        await vi.waitFor(async () => expect(await inbox()).toContain('first line\\nsecond line'), {
          timeout: 30_000,
          interval: 100,
        });
        tmux(['send-keys', '-t', pane, 'Escape']);
        tmux(['send-keys', '-t', pane, 'q']);
        await vi.waitFor(
          () =>
            expect(tmux(['display-message', '-p', '-t', pane, '#{pane_current_command}'])).not.toBe(
              'tmt-ops'
            ),
          { timeout: 10_000, interval: 25 }
        );
      } finally {
        scratch.stop();
        await vi.waitFor(() => expect(() => process.kill(server, 0)).toThrow(), {
          timeout: 10_000,
          interval: 25,
        });
      }
    });
  }, 120_000);

  it('named view layers restore independently, reset one layer and retain controls through reload', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const scratch = startPrivateTmux(sandbox, 'views');
      sandbox.env.TERM = 'xterm-256color';
      sandbox.env.NO_COLOR = '1';
      const { tmux } = scratch;
      await identity(sandbox, 'Ben');
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
      const directory = path.join(sandbox.env.XDG_CACHE_HOME!, 'tmt-ops', 'board');
      mkdirSync(path.join(directory, 'views'), { recursive: true });
      const defaultFile = path.join(directory, 'view.json');
      const popupFile = path.join(directory, 'views', 'popup.json');
      const old = {
        version: 1,
        shell: 'agents',
        squadsExpanded: [],
        poolExpanded: false,
        selected: null,
      };
      const defaultBytes = JSON.stringify(old);
      writeFileSync(defaultFile, defaultBytes);
      writeFileSync(
        popupFile,
        JSON.stringify({
          ...old,
          shell: 'overview',
          controls: {
            query: 'old-popup-search',
            agentsFilter: 'pinned',
            overviewFilter: 'needs-you',
            sort: 'members',
            reversed: true,
            overviewSort: { column: 'cron', descending: true },
          },
          scrolls: [],
        })
      );
      const config = path.join(sandbox.globalDir, 'ops.toml');
      const configBefore = readOpsConfig(config);
      tmux([
        'new-session',
        '-d',
        '-s',
        'views',
        '-c',
        sandbox.root,
        '-x',
        '160',
        '-y',
        '36',
        '/bin/sh',
      ]);
      const server = Number(tmux(['display-message', '-p', '#{pid}']));
      const pane = tmux(['display-message', '-p', '#{pane_id}']);
      const quoted = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;
      let sequence = 0;
      let active: { trace: string; exit: string } | undefined;
      const captures: { named: boolean; layer?: string; width: number; text: string }[] = [];
      const screen = () => tmux(['capture-pane', '-p', '-t', pane]);
      const ready = (trace: string) =>
        existsSync(trace) && readFileSync(trace, 'utf8').includes('fresh_board');
      const launch = async (args: string[], layer?: string) => {
        const named = layer !== undefined;
        const trace = path.join(sandbox.root, `view-${sequence++}.jsonl`);
        const exit = `${trace}.exit`;
        active = { trace, exit };
        tmux([
          'send-keys',
          '-t',
          pane,
          '-l',
          `TMT_OPS_TIMING_TRACE=${quoted(trace)} ${quoted(sandbox.cli.executable)} ops ui ${args.map(quoted).join(' ')}; printf '%s\\n' "$?" > ${quoted(exit)}`,
        ]);
        tmux(['send-keys', '-t', pane, 'Enter']);
        await vi.waitFor(
          () => {
            expect(ready(trace)).toBe(true);
            const header = screen().split('\n')[0];
            expect(header).toContain(named ? `OPS / UI · ${layer}` : 'OPS / UI');
            if (!named) expect(header).not.toContain('· popup');
          },
          { timeout: 30_000, interval: 50 }
        );
        for (const width of [160, 100, 60]) {
          tmux(['resize-window', '-t', 'views', '-x', String(width), '-y', '36']);
          await vi.waitFor(
            () => {
              expect(tmux(['display-message', '-p', '-t', pane, '#{pane_width}'])).toBe(
                String(width)
              );
              const header = screen().split('\n')[0];
              if (width >= 100) expect(header).toContain('OPS / UI');
              if (named || width >= 100) expect(header).toContain('online');
              expect(header).not.toContain('todo');
              expect(header).not.toContain('need you');
              expect(header).not.toContain('blocked');
            },
            { timeout: 10_000, interval: 25 }
          );
          captures.push({ named, layer, width, text: screen() });
        }
        tmux(['resize-window', '-t', 'views', '-x', '160', '-y', '36']);
      };
      const quit = async () => {
        if (!active) return;
        const { trace, exit } = active;
        await vi.waitFor(() => expect(ready(trace) || existsSync(exit)).toBe(true), {
          timeout: 30_000,
          interval: 50,
        });
        if (!existsSync(exit)) tmux(['send-keys', '-t', pane, 'q']);
        const status = await vi.waitFor(
          () => {
            const line = existsSync(exit) ? readFileSync(exit, 'utf8') : '';
            expect(line).toMatch(/^\d+\n$/);
            return line.trim();
          },
          { timeout: 10_000, interval: 25 }
        );
        active = undefined;
        expect(status).toBe('0');
      };
      try {
        await launch(['--view', 'popup', '--popup'], 'popup');
        await quit();
        expect(JSON.parse(readFileSync(popupFile, 'utf8')).controls).toMatchObject({
          query: 'old-popup-search',
          sort: 'members',
          reversed: true,
        });
        expect(JSON.parse(readFileSync(popupFile, 'utf8')).controls).not.toHaveProperty(
          'agentsFilter'
        );
        expect(readFileSync(defaultFile, 'utf8')).toBe(defaultBytes);
        await launch(['--view', 'popup', '--reset-view'], 'popup');
        tmux(['send-keys', '-t', pane, '/', 'B', 'e', 'n', 'Enter']);
        expect((await ops(sandbox, ['ui', '--reload-all'])).status).toBe(0);
        await vi.waitFor(() => expect(screen()).toContain('Board reloaded'), {
          timeout: 30_000,
          interval: 50,
        });
        expect(screen().split('\n')[0]).toContain('OPS / UI · popup');
        await quit();
        const retained = JSON.parse(readFileSync(popupFile, 'utf8'));
        expect(retained.controls).toMatchObject({
          query: 'Ben',
          sort: 'name',
          reversed: false,
        });
        expect(retained.controls).not.toHaveProperty('agentsFilter');
        expect(retained.controls).not.toHaveProperty('overviewFilter');
        expect(retained.controls).not.toHaveProperty('overviewView');
        expect(retained).not.toHaveProperty('scope');
        expect(retained).not.toHaveProperty('revealHidden');
        expect(readFileSync(defaultFile, 'utf8')).toBe(defaultBytes);
        await launch([]);
        await quit();
        expect(JSON.parse(readFileSync(defaultFile, 'utf8')).shell).toBe('agents');
        expect(JSON.parse(readFileSync(popupFile, 'utf8'))).toEqual(retained);
        const longName = 'x'.repeat(32);
        await launch(['--view', longName], longName);
        await quit();
        expect(readOpsConfig(config)).toBe(configBefore);
        if (process.env.TMT_VIEW_LAYER_CAPTURES) {
          writeFileSync(process.env.TMT_VIEW_LAYER_CAPTURES, JSON.stringify(captures));
        }
      } finally {
        try {
          await quit();
        } finally {
          scratch.stop();
          await vi.waitFor(() => expect(() => process.kill(server, 0)).toThrow(), {
            timeout: 10_000,
            interval: 25,
          });
        }
      }
    });
  }, 120_000);

  it('quits the owned board when a post-launch assertion fails', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const scratch = startPrivateTmux(sandbox, 'board-failure');
      sandbox.env.TERM = 'xterm-256color';
      sandbox.env.NO_COLOR = '1';
      const { tmux } = scratch;
      expect((await runCli(sandbox, ['identity', 'create', 'Ben', '--json'])).status).toBe(0);
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
      tmux([
        'new-session',
        '-d',
        '-s',
        'failure',
        '-c',
        sandbox.root,
        '-x',
        '120',
        '-y',
        '40',
        '/bin/sh',
      ]);
      const server = Number(tmux(['display-message', '-p', '#{pid}']));
      const pane = tmux(['display-message', '-p', '#{pane_id}']);
      const pid = Number(tmux(['display-message', '-p', '-t', pane, '#{pane_pid}']));
      const quoted = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;
      await expect(
        (async () => {
          try {
            tmux([
              'send-keys',
              '-t',
              pane,
              '-l',
              `exec ${quoted(sandbox.cli.executable)} ops ui --squad product`,
            ]);
            tmux(['send-keys', '-t', pane, 'Enter']);
            await vi.waitFor(
              () => expect(tmux(['capture-pane', '-p', '-t', pane])).toContain('OPS / UI'),
              { timeout: 30_000, interval: 50 }
            );
            throw new Error('intentional post-launch failure');
          } finally {
            try {
              await quitBoard(scratch, pane, pid);
            } finally {
              scratch.stop();
              await vi.waitFor(() => expect(() => process.kill(server, 0)).toThrow(), {
                timeout: 10_000,
                interval: 25,
              });
            }
          }
        })()
      ).rejects.toThrow('intentional post-launch failure');
    });
  }, 60_000);

  it('paints a placeholder before configuration and switches tabs and panes off the input thread', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const scratch = startPrivateTmux(sandbox, 'board');
      sandbox.env.TERM = 'xterm-256color';
      sandbox.env.NO_COLOR = '1';
      const { tmux } = scratch;
      expect((await runCli(sandbox, ['identity', 'create', 'Ben', '--json'])).status).toBe(0);
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
      // Measure is available as an authored action without a default shortcut.
      const toml = path.join(sandbox.globalDir, 'ops.toml');
      writeFileSync(toml, `${readOpsConfig(toml)}\n[bind]\nM = "pane-measure"\n`);
      for (let index = 0; index < 30; index += 1) {
        const name = `member-${index}`;
        expect((await runCli(sandbox, ['identity', 'create', name, '--json'])).status).toBe(0);
        expect((await squad(sandbox, ['add', name])).status).toBe(0);
      }
      tmux([
        'new-session',
        '-d',
        '-s',
        'large',
        '-c',
        sandbox.root,
        '-x',
        '120',
        '-y',
        '40',
        '/bin/sh',
      ]);
      const server = Number(tmux(['display-message', '-p', '#{pid}']));
      let board: { pane: string; pid: number } | undefined;
      try {
        for (let index = 0; index < 71; index += 1) tmux(['new-window', '-d', '/bin/sh']);
        expect(tmux(['list-panes', '-a', '-F', '#{pane_id}']).split('\n')).toHaveLength(72);
        sandbox.env.TMUX = `${scratch.socket},${tmux(['display-message', '-p', '#{pid}'])},0`;
        const pane = tmux([
          'new-window',
          '-d',
          '-P',
          '-F',
          '#{pane_id}',
          '-c',
          sandbox.root,
          'exec /bin/sh',
        ]);
        board = { pane, pid: Number(tmux(['display-message', '-p', '-t', pane, '#{pane_pid}'])) };
        const trace = path.join(sandbox.root, 'large.trace.jsonl');
        const keys = path.join(sandbox.root, 'large.keys.jsonl');
        const keyRecords = () =>
          existsSync(keys)
            ? readFileSync(keys, 'utf8')
                .split('\n')
                .filter(Boolean)
                .map((line) => JSON.parse(line))
            : [];
        const records = () =>
          existsSync(trace)
            ? readFileSync(trace, 'utf8')
                .split('\n')
                .filter(Boolean)
                .map((line) => JSON.parse(line) as Record<string, unknown>)
            : [];
        const quoted = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;
        tmux([
          'send-keys',
          '-t',
          pane,
          '-l',
          `exec env TMT_OPS_TIMING_TRACE=${quoted(trace)} TMT_OPS_TEST_KEY_TRACE=${quoted(keys)} ${quoted(sandbox.cli.executable)} ops ui --squad product`,
        ]);
        tmux(['send-keys', '-t', pane, 'Enter']);
        await vi.waitFor(
          () => expect(records().some((r) => r.event === 'fresh_board')).toBe(true),
          {
            timeout: 30_000,
            interval: 50,
          }
        );
        const first = records();
        const stage = (name: string) => first.find((r) => r.stage === name);
        // Cold launch scope is resolved before terminal admission. The admitted
        // placeholder still precedes configuration and workspace acquisition.
        const scope = stage('startup.launch_scope')!;
        const placeholder = stage('startup.placeholder')!;
        console.info(
          'Ops startup stages:',
          JSON.stringify(first.filter((r) => String(r.stage).startsWith('startup.')))
        );
        expect(first[0]).toBe(scope);
        expect(scope.elapsed_us as number).toBeLessThanOrEqual(
          (placeholder.elapsed_us as number) - (placeholder.duration_us as number)
        );
        expect(
          ((placeholder.elapsed_us as number) - (placeholder.duration_us as number)) / 1000
        ).toBeLessThan(budgetMs.placeholderStart);
        const milestone = (event: string) =>
          (first.find((r) => r.event === event)!.elapsed_us as number) / 1000;
        expect(milestone('first_frame')).toBeLessThan(budgetMs.firstFrame);
        expect(milestone('fresh_board')).toBeLessThan(budgetMs.freshBoard);
        // Test the effect of this key, not unrelated background loads which can
        // finish long after the first frame under CI load.
        const handled = async (key: string, previous: number, effect: string) => {
          await vi.waitFor(
            () => {
              const after = keyRecords().filter(
                (record: { event: string; key: string }) =>
                  record.event === 'key_after' && record.key === key
              );
              expect(after.length).toBeGreaterThan(previous);
              expect(after.at(-1).effect).toBe(effect);
            },
            { timeout: budgetMs.tabSwitch, interval: 10 }
          );
        };
        const switchTo = async (key: string, heading?: string) => {
          const before = tmux(['capture-pane', '-p', '-t', pane]);
          const keyName = `Char('${key}')`;
          const prior = keyRecords().filter(
            (record: { event: string; key: string }) =>
              record.event === 'key_after' && record.key === keyName
          ).length;
          const pressed = Date.now();
          tmux(['send-keys', '-t', pane, key]);
          try {
            await vi.waitFor(
              () => {
                const screen = tmux(['capture-pane', '-p', '-t', pane]);
                expect(screen).not.toBe(before);
                if (heading) expect(screen).toContain(heading);
              },
              { timeout: budgetMs.tabSwitch, interval: 10 }
            );
            if (heading) await handled(keyName, prior, 'none');
          } catch (error) {
            // CI-only stalls: show the board's own timing (frames, loads and
            // when the background Core clock started) and Core's clock state.
            const tick = await runCli(sandbox, ['tick', 'status', '--json']);
            throw new Error(
              [
                `key ${key} not painted within ${budgetMs.tabSwitch} ms (${Date.now() - pressed} ms)`,
                `timing trace: ${JSON.stringify(records().slice(-60))}`,
                `key trace: ${JSON.stringify(keyRecords().slice(-12))}`,
                `tick status: ${tick.stdout}${tick.stderr}`,
              ].join('\n'),
              { cause: error }
            );
          }
          expect(Date.now() - pressed).toBeLessThan(budgetMs.tabSwitch);
        };
        await switchTo('2');
        await switchTo('1');
        await switchTo('M', 'Exchanges ·');
        await switchTo('T', 'Conversation');
        // The refresh control must be distinguishable from either pane switch.
        const refreshes = keyRecords().filter(
          (record: { event: string; key: string; modifiers: string }) =>
            record.event === 'key_after' &&
            record.key === "Char('r')" &&
            record.modifiers.includes('CONTROL')
        ).length;
        tmux(['send-keys', '-t', pane, 'C-r']);
        await handled("Char('r')", refreshes, 'refresh');
      } finally {
        try {
          if (board) await quitBoard(scratch, board.pane, board.pid);
        } finally {
          scratch.stop();
          await vi.waitFor(() => expect(() => process.kill(server, 0)).toThrow(), {
            timeout: 10_000,
            interval: 25,
          });
        }
      }
    });
  }, 120_000);
});

// #4135: Ctrl-S is XOFF on a cooked terminal. The board's raw mode clears IXON, so the key reaches it:
// this drives the real board in a private tmux server and presses the Send now chip's key.
describe('send now chip', () => {
  it('is offered for a message Core says can go now, and Ctrl-S reaches the raw-mode board', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      const scratch = startPrivateTmux(sandbox, 'sendnow');
      sandbox.env.TERM = 'xterm-256color';
      await identity(sandbox, 'Ben');
      await identity(sandbox, 'worker');
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
      expect((await squad(sandbox, ['add', 'worker'])).status).toBe(0);
      // worker has no live pane, so Core reports the message as not sent and sendable now.
      const sent = await runCli(sandbox, [
        'talk',
        'worker',
        'a message with nowhere to go yet',
        '--identity',
        'Ben',
        '--room',
        'squad-product',
        '--detach',
        '--json',
      ]);
      expect(sent.status).toBe(0);
      const { tmux } = scratch;
      tmux([
        'new-session',
        '-d',
        '-s',
        'sendnow',
        '-c',
        sandbox.root,
        '-x',
        '160',
        '-y',
        '36',
        '/bin/sh',
      ]);
      const server = Number(tmux(['display-message', '-p', '#{pid}']));
      const pane = tmux(['display-message', '-p', '#{pane_id}']);
      const boardPid = Number(tmux(['display-message', '-p', '-t', pane, '#{pane_pid}']));
      const screen = () => tmux(['capture-pane', '-p', '-t', pane]);
      const shellQuote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;
      try {
        tmux([
          'send-keys',
          '-t',
          pane,
          '-l',
          `exec env -u NO_COLOR ${shellQuote(sandbox.cli.executable)} ops ui --squad product --reset-view`,
        ]);
        tmux(['send-keys', '-t', pane, 'Enter']);
        await vi.waitFor(
          () =>
            expect(screen()).toMatch(
              /SQUAD \/ AGENT[^\n]*STATE\s+HELD\s+HOST\s+ACTIVITY 1h\s+TOK 1h/
            ),
          { timeout: 30_000, interval: 50 }
        );
        tmux(['send-keys', '-t', pane, 'Right']);
        await vi.waitFor(() => expect(screen()).toMatch(/^▌▾ product[ \t]+/m), {
          timeout: 10_000,
          interval: 50,
        });
        tmux(['send-keys', '-t', pane, 'End']);
        await vi.waitFor(() => expect(screen()).toContain('Send now · worker'), {
          timeout: 30_000,
          interval: 50,
        });
        // The board owns the pane's terminal: flow control is off, so Ctrl-S is a key, not XOFF.
        const tty = tmux(['display-message', '-p', '-t', pane, '#{pane_tty}']);
        const flags = spawnSync('stty', ['-a', process.platform === 'darwin' ? '-f' : '-F', tty], {
          encoding: 'utf8',
        });
        expect(flags.status, flags.stderr).toBe(0);
        expect(flags.stdout).toMatch(/-ixon\b/);
        tmux(['send-keys', '-t', pane, 'C-s']);
        // Core's own sentence, not a local one: nothing can be typed into a pane that is not there.
        await vi.waitFor(() => expect(screen()).toContain('Could not send now'), {
          timeout: 30_000,
          interval: 50,
        });
      } finally {
        try {
          scratch.run(['send-keys', '-t', pane, 'C-c']);
          await vi.waitFor(() => expect(() => process.kill(boardPid, 0)).toThrow(), {
            timeout: 10_000,
            interval: 25,
          });
        } finally {
          scratch.stop();
          await vi.waitFor(() => expect(() => process.kill(server, 0)).toThrow(), {
            timeout: 10_000,
            interval: 25,
          });
        }
      }
    });
  }, 120_000);
});

describe('close and delete through Core', () => {
  it.each(['offline', 'hand-bound'] as const)(
    'close/delete preserves %s history and Core-guarded lifecycle decisions',
    async (binding) => {
      await withSandbox(async (sandbox) => {
        installSquad(sandbox);
        sandbox.env.TERM = 'xterm-256color';
        sandbox.env.NO_COLOR = '1';
        const ben = await identity(sandbox, 'Ben');
        const worker = await identity(sandbox, 'worker');
        expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
        expect((await squad(sandbox, ['add', 'worker'])).status).toBe(0);
        const api = async (operation: string, input: object) => {
          const result = await runCli(sandbox, ['api'], {
            stdin: JSON.stringify({ version: 1, operation, input }),
          });
          expect(result.status, result.stderr + result.stdout).toBe(0);
          return JSON.parse(result.stdout);
        };
        const active = async (id: string) => {
          const result = await api('references.resolve', { identityIds: [id] });
          const row = result.identities[0];
          return row.found === true && row.retired === false;
        };
        const sent = await runCli(sandbox, [
          'talk',
          '--identity',
          'Ben',
          '--detach',
          '--json',
          '--',
          'worker',
          'Keep this request after deleting its recipient.',
        ]);
        expect(sent.status, sent.stderr + sent.stdout).toBe(0);
        const requestId = JSON.parse(sent.stdout).requestId as string;
        const history = await api('requests.show', { requestId });
        expect(history).toMatchObject({
          recipientId: worker,
          prompt: { message: 'Keep this request after deleting its recipient.' },
        });
        const scratch = startPrivateTmux(sandbox, 'close-delete');
        const { tmux } = scratch;
        let server: number | undefined;
        try {
          tmux([
            'new-session',
            '-d',
            '-s',
            'close-delete',
            '-c',
            sandbox.root,
            '-x',
            '160',
            '-y',
            '36',
            '/bin/sh',
          ]);
          server = Number(tmux(['display-message', '-p', '#{pid}']));
          const pane = tmux(['display-message', '-p', '#{pane_id}']);
          const boardPid = Number(tmux(['display-message', '-p', '-t', pane, '#{pane_pid}']));
          // Keep terminal restoration observable after the board exits.
          tmux(['set-option', '-w', '-t', pane, 'remain-on-exit', 'on']);
          let workerPane: string | undefined;
          let workerPid: number | undefined;
          if (binding === 'hand-bound') {
            workerPane = tmux([
              'new-window',
              '-d',
              '-P',
              '-F',
              '#{pane_id}',
              '-t',
              'close-delete',
              '-n',
              'worker',
              '/bin/sh',
            ]);
            workerPid = Number(tmux(['display-message', '-p', '-t', workerPane, '#{pane_pid}']));
            const session = tmux([
              'display-message',
              '-p',
              '-t',
              workerPane,
              '#{session_id}',
            ]).replace(/^\$/, '');
            sandbox.env.TMUX = `${scratch.socket},${server},${session}`;
            sandbox.env.TMUX_PANE = workerPane;
            const bound = await runCli(sandbox, ['add', '--save', workerPane, 'worker', '--json']);
            expect(bound.status, bound.stderr + bound.stdout).toBe(0);
          }
          const quoted = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;
          // Exit-phase timing (#7388): a pid that outlives q is reported with the last
          // board-exit step the trace recorded.
          const exitTrace = path.join(sandbox.root, 'ops-timing.jsonl');
          const command = [
            'env',
            `TMT_OPS_TIMING_TRACE=${exitTrace}`,
            sandbox.cli.executable,
            ...sandbox.cli.args,
            'ops',
            'ui',
            '--view',
            'close-delete',
          ]
            .map(quoted)
            .join(' ');
          const screen = () => tmux(['capture-pane', '-p', '-t', pane]);
          const painted = async (text: string) =>
            vi.waitFor(() => expect(screen()).toContain(text), { timeout: 30_000, interval: 50 });
          tmux(['send-keys', '-t', pane, '-l', `exec ${command}`]);
          tmux(['send-keys', '-t', pane, 'Enter']);
          await painted('product');
          // Common pool precedes the squad; End selects product before expansion.
          tmux(['send-keys', '-t', pane, 'End', 'Right']);
          await painted('▾ product');
          tmux(['send-keys', '-t', pane, 'End']);
          await painted('⏎ to message worker');
          // In a squad, x first offers Leave squad; Close and delete is beside it.
          const openDelete = async () => {
            tmux(['send-keys', '-t', pane, 'x']);
            await painted('Remove worker from product');
            tmux(['send-keys', '-t', pane, 'Right', 'Enter']);
            await painted('Delete worker');
          };
          await openDelete();
          // The default Cancel leaves the identity untouched.
          tmux(['send-keys', '-t', pane, 'Enter']);
          await vi.waitFor(() => expect(screen()).not.toContain('Delete worker'), {
            timeout: 10_000,
            interval: 50,
          });
          expect(await active(worker)).toBe(true);
          await openDelete();
          tmux(['send-keys', '-t', pane, 'Left', 'Enter']);
          if (binding === 'offline') {
            // Core proves an unbound saved identity is not running, so the
            // confirmed close may automatically proceed to guarded removal.
            await painted('Closed and deleted worker');
          } else {
            await painted('No recorded agent session · nothing was signalled.');
            await painted('Delete may follow; Core checks it.');
            expect(await active(worker)).toBe(true);
            // A hand-bound pane has no recorded agent session. Only a fresh
            // explicit Delete invokes Core's independent removal guard.
            tmux(['send-keys', '-t', pane, 'Left', 'Left', 'Enter']);
            await painted('Deleted identity worker');
          }
          expect(await active(worker)).toBe(false);
          expect(await active(ben)).toBe(true);
          expect(await api('requests.show', { requestId })).toMatchObject({
            requestId,
            recipientId: worker,
            prompt: history.prompt,
          });
          if (workerPane !== undefined) {
            expect(Number(tmux(['display-message', '-p', '-t', workerPane, '#{pane_pid}']))).toBe(
              workerPid
            );
            expect(() => process.kill(workerPid!, 0)).not.toThrow();
          }
          // Terminal restoration precedes worker/session joins. Observe the owned
          // process tree before q, then require its exit within the same 30 s bound.
          const processTree = spawnSync('ps', ['-axo', 'pid=,ppid='], {
            encoding: 'utf8',
            timeout: 1000,
          });
          expect(processTree.status, processTree.stderr).toBe(0);
          const rows = processTree.stdout
            .trim()
            .split('\n')
            .map((row) => row.trim().split(/\s+/).map(Number));
          const owned = new Set([boardPid]);
          for (let previous = 0; previous !== owned.size;) {
            previous = owned.size;
            for (const [pid, parent] of rows) if (owned.has(parent!)) owned.add(pid!);
          }
          const ps = (format: string, pid: number) =>
            spawnSync('ps', ['-o', format, '-p', String(pid)], {
              encoding: 'utf8',
              timeout: 1000,
            }).stdout.trim();
          // Gone or defunct. `tmt` execs the board in the pane's own process, so its parent
          // is this test's tmux server. That server can leave the exited board unreaped for
          // the whole bound (#7388), and signal 0 still reaches a defunct pid.
          const exited = (pid: number) => {
            try {
              process.kill(pid, 0);
            } catch {
              return true;
            }
            // An empty answer is no evidence: ps may have failed. The next poll decides.
            return ps('stat=', pid).startsWith('Z');
          };
          // Names a pid that outlived q and its parent, with the board's last recorded exit steps.
          const survivor = (pid: number) => {
            const columns = 'pid=,ppid=,stat=,etime=,args=';
            const parent = Number(ps('ppid=', pid));
            const steps = existsSync(exitTrace)
              ? readFileSync(exitTrace, 'utf8')
                  .split('\n')
                  .filter((line) => line.includes('"exit.'))
                  .slice(-3)
                  .join('\n')
              : 'no exit trace';
            return [
              `still running after q: ${ps(columns, pid) || pid}`,
              `its parent: ${parent ? ps(columns, parent) || parent : 'unknown'}`,
              `last exit steps:\n${steps}`,
            ].join('\n');
          };
          tmux(['send-keys', '-t', pane, 'q']);
          await vi.waitFor(
            () => {
              expect(tmux(['display-message', '-p', '-t', pane, '#{alternate_on}'])).toBe('0');
              for (const pid of owned) {
                const gone = exited(pid);
                expect(gone, gone ? undefined : survivor(pid)).toBe(true);
              }
            },
            { timeout: 30_000, interval: 50 }
          );
        } finally {
          scratch.stop();
          if (server !== undefined)
            await vi.waitFor(() => expect(() => process.kill(server!, 0)).toThrow(), {
              timeout: 10_000,
              interval: 50,
            });
        }
      });
    },
    120_000
  );
});

describe('workspace snapshots in the real board', () => {
  // Quarantined in #5107: diagnose the post-quit PID state (zombie or live hang), then restore.
  it.skip('opens w and previews distinct automatic generations beside named saves', async () => {
    await withSandbox(async (sandbox) => {
      installSquad(sandbox);
      sandbox.env.TERM = 'xterm-256color';
      await identity(sandbox, 'Ben');
      expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
      const scratch = startPrivateTmux(sandbox, 'snapshots');
      const { tmux } = scratch;
      let serverPid: number | undefined;
      let boardPid: number | undefined;
      // Core commands have a 15 s deadline; allow another deadline for loaded-runner
      // worker joins and process reaping after the terminal has been restored.
      const shutdownTimeout = 2 * 15_000;
      try {
        tmux([
          'new-session',
          '-d',
          '-s',
          'snapshots',
          '-c',
          sandbox.root,
          '-x',
          '160',
          '-y',
          '43',
          '/bin/sh',
        ]);
        const pane = tmux(['display-message', '-p', '#{pane_id}']);
        // Keep the pane observable even if q exits before the restoration check.
        tmux(['set-option', '-w', '-t', pane, 'remain-on-exit', 'on']);
        serverPid = Number(tmux(['display-message', '-p', '#{pid}']));
        boardPid = Number(tmux(['display-message', '-p', '-t', pane, '#{pane_pid}']));
        const session = tmux(['display-message', '-p', '#{session_id}']).replace(/^\$/, '');
        sandbox.env.TMUX = `${scratch.socket},${serverPid},${session}`;
        sandbox.env.TMUX_PANE = pane;
        const bound = await runCli(sandbox, ['add', '--save', pane, 'worker', '--json']);
        expect(bound.status, bound.stdout + bound.stderr).toBe(0);
        expect((await squad(sandbox, ['add', 'worker'])).status).toBe(0);
        for (let index = 0; index < 3; index++) {
          const capturedPane = tmux([
            'new-window',
            '-d',
            '-P',
            '-F',
            '#{pane_id}',
            '-t',
            'snapshots',
            '-n',
            `capture-${index}`,
            '/bin/sh',
          ]);
          // Each public bind publishes the changed topology; do not bypass Core's
          // periodic-capture cadence by editing its private coordination files.
          const captured = await runCli(sandbox, [
            'add',
            '--save',
            capturedPane,
            `capture-${index}`,
            '--json',
          ]);
          expect(captured.status, captured.stdout + captured.stderr).toBe(0);
        }
        const list = async () => {
          const result = await runCli(sandbox, [
            'workspace',
            'ls',
            '--socket',
            scratch.socket,
            '--json',
          ]);
          expect(result.status, result.stdout + result.stderr).toBe(0);
          return JSON.parse(result.stdout).snapshots as {
            name: string | null;
            generation: string | null;
            digest: string;
          }[];
        };
        const generations = (await list()).filter((entry) => entry.name === null);
        expect(generations.length).toBeGreaterThanOrEqual(3);
        expect(new Set(generations.map((entry) => entry.generation)).size).toBe(generations.length);
        const saved = await runCli(sandbox, [
          'workspace',
          'save',
          '--socket',
          scratch.socket,
          'before-board',
          '--json',
        ]);
        expect(saved.status, saved.stdout + saved.stderr).toBe(0);
        expect((await list()).find((entry) => entry.name === 'before-board')?.digest).toBe(
          generations[0].digest
        );
        const quote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;
        tmux([
          'send-keys',
          '-t',
          pane,
          '-l',
          `exec ${quote(sandbox.cli.executable)} ops ui --squad product --reset-view`,
        ]);
        tmux(['send-keys', '-t', pane, 'Enter']);
        const screen = () => tmux(['capture-pane', '-p', '-t', pane]);
        await vi.waitFor(() => expect(screen()).toContain('SQUAD / AGENT'), {
          timeout: 30_000,
          interval: 50,
        });
        tmux(['send-keys', '-t', pane, 'w']);
        await vi.waitFor(
          () => {
            const text = screen();
            expect(text).toContain('Workspace snapshots');
            expect(
              text
                .split('\n')
                .filter((line) => line.includes('Latest ·') && !line.includes('Selected'))
            ).toHaveLength(1);
            expect(text).toContain('Auto ·');
            expect(text).toContain('before-board');
            expect(text).toContain('Save latest capture');
            expect(text).not.toContain('panicked');
          },
          { timeout: 30_000, interval: 50 }
        );
        tmux(['send-keys', '-t', pane, 'Down']);
        await vi.waitFor(() => expect(screen()).toContain('Selected Auto'), {
          timeout: 10_000,
          interval: 50,
        });
        tmux(['send-keys', '-t', pane, 'Enter']);
        await vi.waitFor(() => expect(screen()).toContain('Restore mode:'), {
          timeout: 10_000,
          interval: 50,
        });
        expect(screen()).not.toMatch(/g:[0-9a-f]{64}/);
        tmux(['send-keys', '-t', pane, 'Escape']);
        await vi.waitFor(() => expect(screen()).toContain('Open selected preview'), {
          timeout: 10_000,
          interval: 25,
        });
        tmux(['send-keys', '-t', pane, 'Escape']);
        await vi.waitFor(() => expect(screen()).not.toContain('Workspace snapshots'), {
          timeout: 10_000,
          interval: 25,
        });
        expect(tmux(['display-message', '-p', '-t', pane, '#{alternate_on}'])).toBe('1');
        tmux(['send-keys', '-t', pane, 'q']);
        // q must leave the UI before we start the worker-shutdown allowance.
        // PID liveness alone cannot distinguish a missed key from a slow join.
        await vi.waitFor(
          () => expect(tmux(['display-message', '-p', '-t', pane, '#{alternate_on}'])).toBe('0'),
          { timeout: 10_000, interval: 50 }
        );
        await vi.waitFor(() => expect(() => process.kill(boardPid!, 0)).toThrow(), {
          timeout: shutdownTimeout,
          interval: 50,
        });
      } finally {
        scratch.stop();
        // Server shutdown and board worker shutdown are asynchronous. Do not
        // return a live board to the Linux sandbox's resident-process check.
        for (const pid of [boardPid, serverPid]) {
          if (pid !== undefined) {
            await vi.waitFor(() => expect(() => process.kill(pid, 0)).toThrow(), {
              timeout: shutdownTimeout,
              interval: 50,
            });
          }
        }
        expect(scratch.run(['list-sessions']).status).not.toBe(0);
      }
    });
  }, 120_000);
});

// An opt-in measurement, not a timing threshold or a replacement for lifecycle tests.
// The wrapper logs only operation names and fixture process ownership, never payloads.
function apiProbeWrapper(executable: string, log: string): string {
  return `#!${process.execPath}
import { appendFileSync } from 'node:fs';
import { spawn } from 'node:child_process';
import { StringDecoder } from 'node:string_decoder';
const args = process.argv.slice(2);
const emit = (event) => appendFileSync(${JSON.stringify(log)}, JSON.stringify({
  atMs: Date.now(), view: process.env.TMT_API_PROBE_VIEW, wrapperPid: process.pid, ...event
}) + '\\n');
const child = spawn(${JSON.stringify(executable)}, args, { stdio: ['pipe', 'inherit', 'inherit'] });
emit({ event: 'launch', pid: child.pid, argv: args });
const api = args[0] === 'api';
const decoder = new StringDecoder('utf8');
let pending = '';
const frame = (line) => {
  if (!line.trim()) return;
  let operation = 'malformed';
  try { operation = JSON.parse(line).operation; } catch {}
  emit({ event: 'request', operation });
};
process.stdin.on('data', (bytes) => {
  if (api) {
    pending += decoder.write(bytes);
    let newline;
    while ((newline = pending.indexOf('\\n')) !== -1) {
      frame(pending.slice(0, newline));
      pending = pending.slice(newline + 1);
    }
  }
  if (!child.stdin.write(bytes)) process.stdin.pause();
});
child.stdin.on('drain', () => process.stdin.resume());
child.stdin.on('error', () => process.stdin.pause());
process.stdin.on('end', () => {
  if (api) frame(pending + decoder.end());
  child.stdin.end();
});
child.on('error', (error) => { emit({ event: 'spawn-error', code: error.code }); process.exit(1); });
child.on('close', (code, signal) => {
  emit({ event: 'exit', pid: child.pid, code, signal });
  process.exit(code ?? 1);
});
`;
}

describe('Ops API process-cost probe', () => {
  it.skipIf(!process.env.TMT_OPS_API_PROBE)(
    'records public operations and API spawns for two idle real TUIs',
    async () => {
      const destination = process.env.TMT_OPS_API_PROBE!;
      expect(path.isAbsolute(destination)).toBe(true);
      await withSandbox(async (sandbox) => {
        installSquad(sandbox);
        const scratch = startPrivateTmux(sandbox, 'api-probe');
        const { tmux } = scratch;
        sandbox.env.TERM = 'xterm-256color';
        sandbox.env.NO_COLOR = '1';
        await identity(sandbox, 'Ben');
        expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
        for (let index = 0; index < 8; index++) {
          const name = `probe-member-${index}`;
          await identity(sandbox, name);
          expect((await squad(sandbox, ['add', name])).status).toBe(0);
        }
        const log = path.join(sandbox.root, 'api-calls.jsonl');
        const wrapper = path.join(sandbox.root, 'core-probe');
        writeFileSync(log, '');
        writeExecutable(wrapper, apiProbeWrapper(sandbox.cli.executable, log));
        type Record = {
          atMs: number;
          view: string;
          event: string;
          wrapperPid: number;
          pid?: number;
          argv?: string[];
          operation?: string;
        };
        const records = () =>
          readFileSync(log, 'utf8')
            .split('\n')
            .filter(Boolean)
            .map((line) => JSON.parse(line) as Record);
        const quote = (text: string) => `'${text.replaceAll("'", "'\\''")}'`;
        tmux(['new-session', '-d', '-s', 'probe', '-x', '160', '-y', '40', '/bin/sh']);
        const server = Number(tmux(['display-message', '-p', '#{pid}']));
        const boards: { view: string; pane: string; pid: number; trace: string }[] = [];
        try {
          for (const view of ['global', 'product']) {
            const pane = tmux([
              'new-window',
              '-d',
              '-P',
              '-F',
              '#{pane_id}',
              '-c',
              sandbox.cwd,
              '/bin/sh',
            ]);
            const pid = Number(tmux(['display-message', '-p', '-t', pane, '#{pane_pid}']));
            const trace = path.join(sandbox.root, `${view}.trace.jsonl`);
            boards.push({ view, pane, pid, trace });
            const args = ['ui', '--view', `api-probe-${view}`, '--reset-view'];
            if (view === 'product') args.push('--squad', 'product');
            tmux([
              'send-keys',
              '-t',
              pane,
              '-l',
              `exec env TMT_EXECUTABLE=${quote(wrapper)} TMT_API_PROBE_VIEW=${view} TMT_OPS_TIMING_TRACE=${quote(trace)} ${quote(squadExecutable)} ${args.map(quote).join(' ')}`,
            ]);
            tmux(['send-keys', '-t', pane, 'Enter']);
          }
          await vi.waitFor(
            () => {
              for (const { trace } of boards) {
                expect(existsSync(trace)).toBe(true);
                expect(readFileSync(trace, 'utf8')).toContain('fresh_board');
              }
            },
            { timeout: 60_000, interval: 100 }
          );
          // Readiness is the milestone above. These are explicitly measured warm-up
          // and observation windows, not sleeps used to establish lifecycle readiness.
          await new Promise((resolve) => setTimeout(resolve, 10_000));
          const startedAtMs = Date.now();
          await new Promise((resolve) => setTimeout(resolve, 60_000));
          const endedAtMs = Date.now();
          const all = records();
          const steady = all.filter((row) => row.atMs >= startedAtMs && row.atMs < endedAtMs);
          const counts = (rows: Record[], field: (row: Record) => string | undefined) => {
            const result: { [key: string]: number } = {};
            for (const row of rows) {
              const key = field(row);
              if (key !== undefined) result[key] = (result[key] ?? 0) + 1;
            }
            return result;
          };
          const summary = boards.map(({ view, trace }) => {
            const rows = steady.filter((row) => row.view === view);
            return {
              view,
              apiSpawns: rows.filter((row) => row.event === 'launch' && row.argv?.[0] === 'api')
                .length,
              operations: counts(rows, (row) =>
                row.event === 'request' ? row.operation : undefined
              ),
              commands: counts(rows, (row) =>
                row.event === 'launch' ? row.argv?.join(' ') : undefined
              ),
              trace: readFileSync(trace, 'utf8'),
            };
          });
          for (const { pane } of boards) tmux(['send-keys', '-t', pane, 'q']);
          const owned = new Set([
            ...boards.map((board) => board.pid),
            ...all.flatMap((row) => [row.wrapperPid, ...(row.pid ? [row.pid] : [])]),
          ]);
          await vi.waitFor(
            () => {
              for (const pid of owned) expect(() => process.kill(pid, 0)).toThrow();
            },
            { timeout: 15_000, interval: 100 }
          );
          writeFileSync(
            destination,
            JSON.stringify(
              {
                startedAtMs,
                endedAtMs,
                seconds: (endedAtMs - startedAtMs) / 1000,
                seededPeers: 8,
                seededLead: 'Ben',
                warmupSeconds: 10,
                summary,
                records: all,
                cleanup: { boardsAndCoreChildrenGone: true },
              },
              null,
              2
            ) + '\n'
          );
        } finally {
          scratch.stop();
          await vi.waitFor(() => expect(() => process.kill(server, 0)).toThrow(), {
            timeout: 10_000,
            interval: 100,
          });
          expect(scratch.run(['list-sessions']).status).not.toBe(0);
        }
      });
    },
    240_000
  );
});

// Opt-in paired measurement: the same private world and real board are used with
// either prebuilt Ops binary. The proxy can hold one cursor call to expose queueing.
describe('Ops selected conversation latency probe', () => {
  it.skipIf(!process.env.TMT_OPS_LATENCY_PROBE)(
    'measures selection to committed reply with and without a held background read',
    async () => {
      const destination = process.env.TMT_OPS_LATENCY_PROBE!;
      expect(path.isAbsolute(destination)).toBe(true);
      await withSandbox(async (sandbox) => {
        installSquad(sandbox);
        const scratch = startPrivateTmux(sandbox, 'latency');
        const { tmux } = scratch;
        sandbox.env.TERM = 'xterm-256color';
        sandbox.env.NO_COLOR = '1';
        await identity(sandbox, 'Ben');
        expect((await squad(asUser(sandbox), ['init', 'product', '--me', 'Ben'])).status).toBe(0);
        for (let i = 0; i < 6; i++) {
          const member = `probe-member-${i}`;
          await identity(sandbox, member);
          expect((await squad(sandbox, ['add', member])).status).toBe(0);
        }
        const targetIds: string[] = [];
        for (let index = 0; index < 40; index++) {
          const suffix = String(index).padStart(2, '0');
          const member = `probe-target-${suffix}`;
          targetIds.push(await identity(sandbox, member));
          expect((await squad(sandbox, ['add', member])).status).toBe(0);
          const sent = await runCli(sandbox, [
            'talk',
            member,
            'probe prompt',
            '--identity',
            'Ben',
            '--room',
            'squad-product',
            '--detach',
            '--json',
          ]);
          expect(sent.status, sent.stderr).toBe(0);
          const request = JSON.parse(sent.stdout).requestId;
          const incoming = await runCli(sandbox, [
            'x',
            'show',
            request,
            '--incoming',
            '--identity',
            member,
            '--json',
          ]);
          expect(incoming.status, incoming.stderr).toBe(0);
          const reply = await runCli(sandbox, [
            'reply',
            request,
            '--receipt',
            JSON.parse(incoming.stdout).exchange.reply.receipt,
            '--message',
            `MEASURED-REPLY-${suffix}`,
            '--json',
          ]);
          expect(reply.status, reply.stderr).toBe(0);
        }
        // Keep both targets in stable name order throughout the paired probe.
        const acknowledged = await runCli(sandbox, ['x', 'ackall', '--identity', 'Ben', '--json']);
        expect(acknowledged.status, acknowledged.stderr).toBe(0);
        const quote = (text: string) => `'${text.replaceAll("'", "'\\''")}'`;
        const proxy = path.join(sandbox.root, 'latency-core');
        const control = path.join(sandbox.root, 'control');
        mkdirSync(control);
        const log = path.join(sandbox.root, 'latency-processes.jsonl');
        writeFileSync(log, '');
        const events = () =>
          readFileSync(log, 'utf8')
            .split('\n')
            .filter(Boolean)
            .map((line) => JSON.parse(line));
        writeExecutable(
          proxy,
          `#!${process.execPath}
const fs = require('node:fs');
const { spawn } = require('node:child_process');
const { StringDecoder } = require('node:string_decoder');
const path = require('node:path');
const args = process.argv.slice(2), dir = ${JSON.stringify(control)}, log = ${JSON.stringify(log)};
const record = (value) => fs.appendFileSync(log, JSON.stringify({atMs:Date.now(),view:process.env.TMT_API_PROBE_VIEW,wrapper:process.pid,...value})+'\\n');
const child = spawn(${JSON.stringify(sandbox.cli.executable)}, args, {stdio:['pipe','pipe','inherit']});
record({event:'start',pid:child.pid,args});
const decoder = new StringDecoder('utf8');
let pending = '', work = Promise.resolve();
const outstanding=[]; const responses = new StringDecoder('utf8'); let response='';
child.stdout.pipe(process.stdout);
child.stdout.on('data',bytes=>{response+=responses.write(bytes);let at;while((at=response.indexOf('\\n'))>=0){response=response.slice(at+1);const call=outstanding.shift();if(call)record({event:'response',operation:call.operation,backgroundPage:call.backgroundPage,ms:Number(process.hrtime.bigint()-call.started)/1e6});}});
child.stdout.on('end',()=>{const call=outstanding.shift();if(call)record({event:'response',operation:call.operation,backgroundPage:call.backgroundPage,ms:Number(process.hrtime.bigint()-call.started)/1e6});});
async function send(text, newline) {
  let operation = '', input={};
  try { const request=JSON.parse(text);operation=request.operation;input=request.input||{}; } catch {}
  const backgroundPage=operation==='requests.list' && input.view==='results' && !input.recipientId;
  if (process.env.TMT_API_PROBE_VIEW === 'product' && backgroundPage) {
    try {
      fs.renameSync(path.join(dir,'arm'),path.join(dir,'claimed'));
      fs.writeFileSync(path.join(dir,'blocked'),String(process.pid));
      const deadline = Date.now()+10000;
      while (!fs.existsSync(path.join(dir,'release'))) {
        if (Date.now()>deadline) throw new Error('cursor gate deadline');
        await new Promise(resolve=>setTimeout(resolve,5));
      }
      fs.writeFileSync(path.join(dir,'unblocked'),'');
    } catch (error) { if (error.code !== 'ENOENT') throw error; }
  }
  record({event:'request',operation,identityId:input.identityId});
  outstanding.push({operation,backgroundPage,started:process.hrtime.bigint()});
  if (newline) child.stdin.write(text+'\\n'); else child.stdin.end(text);
}
process.stdin.on('data', bytes=>{
  pending+=decoder.write(bytes);
  let at;
  while ((at=pending.indexOf('\\n'))>=0) {
    const frame=pending.slice(0,at); pending=pending.slice(at+1);
    work=work.then(()=>send(frame,true));
  }
});
process.stdin.on('end',()=>{pending+=decoder.end();work=work.then(()=>pending ? send(pending,false) : child.stdin.end());});
child.stdin.on('error',()=>process.stdin.destroy());
child.on('error',error=>{record({event:'error',message:error.message});process.exitCode=1;});
child.on('close',(code,signal)=>{record({event:'exit',pid:child.pid,code,signal});process.stdin.destroy();process.exitCode=code??1;});
`
        );
        tmux(['new-session', '-d', '-s', 'latency', '-x', '160', '-y', '40', '/bin/sh']);
        const server = Number(tmux(['display-message', '-p', '#{pid}']));
        const boards: {
          view: string;
          pane: string;
          pid: number;
          trace: string;
          navigation: string;
        }[] = [];
        try {
          for (const view of ['global', 'product']) {
            const pane = tmux([
              'new-window',
              '-d',
              '-P',
              '-F',
              '#{pane_id}',
              '-c',
              sandbox.cwd,
              '/bin/sh',
            ]);
            const pid = Number(tmux(['display-message', '-p', '-t', pane, '#{pane_pid}']));
            const trace = path.join(sandbox.root, `${view}.trace.jsonl`);
            const navigation = path.join(sandbox.root, `${view}.navigation.jsonl`);
            boards.push({ view, pane, pid, trace, navigation });
            const args = ['ui', '--view', `latency-${view}`, '--reset-view'];
            if (view === 'product') args.push('--squad', 'product');
            tmux([
              'send-keys',
              '-t',
              pane,
              '-l',
              `exec env TMT_EXECUTABLE=${quote(proxy)} TMT_API_PROBE_VIEW=${view} TMT_OPS_TIMING_TRACE=${quote(trace)} TMT_OPS_TEST_KEY_TRACE=${quote(navigation)} ${quote(squadExecutable)} ${args.map(quote).join(' ')}`,
            ]);
            tmux(['send-keys', '-t', pane, 'Enter']);
          }
          await vi.waitFor(
            () => {
              for (const board of boards) {
                expect(existsSync(board.trace)).toBe(true);
                expect(readFileSync(board.trace, 'utf8')).toContain('fresh_board');
              }
            },
            { timeout: 60000, interval: 50 }
          );
          const pane = boards.find((board) => board.view === 'product')!.pane;
          const screen = () => tmux(['capture-pane', '-p', '-t', pane]);
          tmux(['send-keys', '-t', pane, 'Right']);
          await vi.waitFor(() => expect(screen()).toMatch(/^▌▾ product[ \t]+/m), {
            timeout: 10000,
            interval: 25,
          });
          // Acknowledged targets sort after the six seed members. Start on the
          // last seed member, so every subsequent Down selects a new target.
          tmux(['send-keys', '-t', pane, 'Home', ...Array(6).fill('Down')]);
          await vi.waitFor(() => expect(screen()).toContain('⏎ to message probe-member-5'), {
            timeout: 30000,
            interval: 10,
          });
          const backgroundTimes = () =>
            events()
              .filter(
                (event) =>
                  event.view === 'product' && event.event === 'response' && event.backgroundPage
              )
              .map((event) => event.ms as number);
          // Calibrate the same real background page before applying contention.
          for (let i = 0; i < 20; i++) {
            const before = backgroundTimes().length;
            tmux(['send-keys', '-t', pane, 'C-r']);
            await vi.waitFor(() => expect(backgroundTimes().length).toBeGreaterThan(before), {
              timeout: 15000,
              interval: 10,
            });
          }
          const unheldBackgroundMs = backgroundTimes();
          const ordered = [...unheldBackgroundMs].sort((a, b) => a - b);
          const pageP95 = ordered[Math.ceil(ordered.length * 0.95) - 1]!;
          const recommendedHoldMs = pageP95 < 200 ? 500 : pageP95;
          const holdMs = process.env.TMT_OPS_HOLD_MS
            ? Number(process.env.TMT_OPS_HOLD_MS)
            : recommendedHoldMs;
          expect(Number.isFinite(holdMs) && holdMs >= 200).toBe(true);
          const samples: { condition: string; target: string; ms: number }[] = [];
          for (const condition of ['unheld', 'held']) {
            for (let i = 0; i < 20; i++) {
              const index = (condition === 'held' ? 20 : 0) + i;
              const target = String(index).padStart(2, '0');
              const identityId = targetIds[index]!;
              if (condition === 'held') {
                for (const file of ['arm', 'claimed', 'blocked', 'release', 'unblocked']) {
                  try {
                    unlinkSync(path.join(control, file));
                  } catch (error) {
                    if ((error as NodeJS.ErrnoException).code !== 'ENOENT') throw error;
                  }
                }
                writeFileSync(path.join(control, 'arm'), '');
                tmux(['send-keys', '-t', pane, 'C-r']);
                await vi.waitFor(
                  () => expect(existsSync(path.join(control, 'blocked'))).toBe(true),
                  { timeout: 10000, interval: 10 }
                );
              }
              const beforeTimeline = events().filter(
                (event) =>
                  event.view === 'product' &&
                  event.event === 'request' &&
                  event.operation === 'responses.timeline' &&
                  event.identityId === identityId
              ).length;
              const started = performance.now();
              tmux(['send-keys', '-t', pane, 'Down']);
              // Observe immediately: main can paint before the intentional
              // hold ends. The marker proves the background call is in flight.
              const release =
                condition === 'held'
                  ? new Promise<void>((resolve) =>
                      setTimeout(() => {
                        writeFileSync(path.join(control, 'release'), '');
                        resolve();
                      }, holdMs)
                    )
                  : Promise.resolve();
              try {
                await vi.waitFor(() => expect(screen()).toContain(`MEASURED-REPLY-${target}`), {
                  timeout: 30000,
                  interval: 10,
                });
                const elapsed = performance.now() - started;
                const afterTimeline = events().filter(
                  (event) =>
                    event.view === 'product' &&
                    event.event === 'request' &&
                    event.operation === 'responses.timeline' &&
                    event.identityId === identityId
                ).length;
                expect(
                  afterTimeline,
                  `selection ${target} must admit its own responses.timeline`
                ).toBeGreaterThan(beforeTimeline);
                samples.push({ condition, target, ms: elapsed });
              } finally {
                await release;
              }
              if (condition === 'held') {
                await vi.waitFor(
                  () => expect(existsSync(path.join(control, 'unblocked'))).toBe(true),
                  {
                    timeout: 10000,
                    interval: 10,
                  }
                );
              }
            }
          }
          // These two targets were already opened above. Record only selections
          // whose own request body is retained and needs no responses.timeline.
          const warmSamples: { target: string; ms: number; timelineRead: boolean }[] = [];
          for (let i = 0; i < 20; i++) {
            const index = i % 2 === 0 ? 38 : 39;
            const identityId = targetIds[index]!;
            const beforeTimeline = events().filter(
              (event) =>
                event.view === 'product' &&
                event.event === 'request' &&
                event.operation === 'responses.timeline' &&
                event.identityId === identityId
            ).length;
            const started = performance.now();
            tmux(['send-keys', '-t', pane, index === 38 ? 'Up' : 'End']);
            await vi.waitFor(() => expect(screen()).toContain(`MEASURED-REPLY-${index}`), {
              timeout: 30000,
              interval: 10,
            });
            const ms = performance.now() - started;
            const afterTimeline = events().filter(
              (event) =>
                event.view === 'product' &&
                event.event === 'request' &&
                event.operation === 'responses.timeline' &&
                event.identityId === identityId
            ).length;
            warmSamples.push({
              target: String(index),
              ms,
              timelineRead: afterTimeline > beforeTimeline,
            });
          }
          expect(warmSamples.filter((sample) => !sample.timelineRead).length).toBeGreaterThan(0);
          const navigation = boards.find((board) => board.view === 'product')!.navigation;
          const selections = () =>
            readFileSync(navigation, 'utf8')
              .split('\n')
              .filter(Boolean)
              .map((line) => JSON.parse(line))
              .filter((row) => row.event === 'selection_write');
          const beforeRapid = selections().length;
          const rapidStart = Date.now();
          tmux([
            'send-keys',
            '-t',
            pane,
            ...Array.from({ length: 10 }, () => ['Up', 'End']).flat(),
          ]);
          await vi.waitFor(
            () => expect(selections().length - beforeRapid).toBeGreaterThanOrEqual(20),
            { timeout: 2000, interval: 10 }
          );
          expect(Date.now() - rapidStart).toBeLessThanOrEqual(2000);
          // This is a measured two-second observation window, not readiness.
          await new Promise((resolve) =>
            setTimeout(resolve, Math.max(0, rapidStart + 2000 - Date.now()))
          );
          const rapidReopens = events().filter(
            (event) =>
              event.view === 'product' &&
              event.event === 'start' &&
              event.atMs >= rapidStart &&
              event.atMs < rapidStart + 2000 &&
              event.args?.[0] === 'api' &&
              event.args?.[1] === '--session'
          ).length;
          expect(rapidReopens).toBeLessThanOrEqual(1);
          for (const board of boards) tmux(['send-keys', '-t', board.pane, 'q']);
          const allEvents = events();
          const owned = new Set<number>([
            ...boards.map((board) => board.pid),
            ...allEvents.flatMap((event) => [event.wrapper, ...(event.pid ? [event.pid] : [])]),
          ]);
          await vi.waitFor(
            () => {
              for (const pid of owned) expect(() => process.kill(pid, 0)).toThrow();
            },
            { timeout: 15000, interval: 100 }
          );
          writeFileSync(
            destination,
            JSON.stringify(
              {
                holdMs,
                recommendedHoldMs,
                unheldBackgroundMs,
                rapidReopens,
                rapidSelectionCount: selections().length - beforeRapid,
                samples,
                warmSamples,
                traces: boards.map(({ view, trace }) => ({
                  view,
                  trace: readFileSync(trace, 'utf8'),
                })),
                cleanup: { boardsAndCoreChildrenGone: true },
              },
              null,
              2
            ) + '\n'
          );
        } finally {
          try {
            // Failure paths still ask each owned board to join its workers before
            // the private tmux server closes its terminal.
            for (const board of boards) scratch.run(['send-keys', '-t', board.pane, 'q']);
            await vi.waitFor(
              () => {
                for (const board of boards) expect(() => process.kill(board.pid, 0)).toThrow();
              },
              { timeout: 15000, interval: 100 }
            );
          } finally {
            scratch.stop();
            await vi.waitFor(() => expect(() => process.kill(server, 0)).toThrow(), {
              timeout: 10000,
              interval: 100,
            });
            expect(scratch.run(['list-sessions']).status).not.toBe(0);
          }
        }
      });
    },
    240_000
  );
});
