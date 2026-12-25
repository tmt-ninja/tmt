import { readFileSync } from 'node:fs';
import { expect, it } from 'vite-plus/test';
import { isLightQueue, mainQueueIsLight, selectQueueTests } from '../../scripts/ci-scope.mjs';
import { stalePullRequests, staleReason } from '../../scripts/merge-queue.mjs';

const head = 'a'.repeat(40);
const tested = 'b'.repeat(40);
const now = Date.parse('2026-12-25T12:00:00Z');
const hour = 60 * 60 * 1000;
const run = (hoursAgo: number, changed = {}) => ({
  head_sha: head,
  event: 'pull_request',
  path: '.github/workflows/ci.yml',
  status: 'completed',
  conclusion: 'success',
  created_at: new Date(now - hoursAgo * hour).toISOString(),
  ...changed,
});

/** Main's page store gained one migration after `tested`; every other store stayed the same. */
function gitWith(pageMigrationsAtMain: number) {
  const calls: string[][] = [];
  const git = (args: string[]) => {
    calls.push(args);
    if (args[0] === 'rev-list') return `${tested}\n`;
    const at = args[1].split(':')[0];
    const file = args[1].split(':')[1] ?? '';
    if (args[0] === 'ls-tree')
      return `100644 blob ${'c'.repeat(40)}\tgo/internal/adapters/storage/schema/001.sql\n`;
    if (file.endsWith('migration_names.go'))
      return 'var migrationNames = [...]string{\n\t"first",\n}\n';
    if (file.endsWith('schema.sql')) return '-- colab schema 1\nCREATE TABLE a (b);\n';
    if (file.endsWith('colabstore/schema.go')) return 'const SchemaVersion = 1\n';
    if (file.endsWith('pagestore/store.go')) {
      const steps = at === tested ? 1 : pageMigrationsAtMain;
      const list = Array.from({ length: steps }, (_, i) => `\t"ALTER ${i}",\n`).join('');
      return `const schemaVersion = ${steps + 1}\nvar migrations = []string{\n${list}}\n`;
    }
    if (file.endsWith('remotestore/migrations.go'))
      return 'var remoteMigrations = [...]struct {\n\tname, sql string\n}{\n\t{"one", `A`},\n}\n';
    if (file.endsWith('ops/state.go'))
      return 'var stateMigrations = []extstate.Migration{\n\t{Name: "one", SQL: `A`},\n}\n';
    throw new Error(`Unexpected git ${args.join(' ')}`);
  };
  return { git, calls };
}

it('is light only for the one exact setting', () => {
  expect(isLightQueue('{"light": true}')).toBe(true);
  for (const text of [
    '{"light": false}',
    '{"light": 1}',
    '{"light": "true"}',
    '[]',
    'null',
    '',
    '{',
  ])
    expect(isLightQueue(text)).toBe(false);
  expect(
    mainQueueIsLight(() => {
      throw new Error('no such file');
    })
  ).toBe(false);
  expect(
    mainQueueIsLight((args) => {
      expect(args).toEqual(['show', 'refs/remotes/origin/main:.github/merge-queue.json']);
      return '{"light": true}';
    })
  ).toBe(true);
});

it('accepts a recent green run and names every reason to refuse one', () => {
  const same = gitWith(1);
  expect(staleReason({ head, runs: [run(47)], now, git: same.git })).toBe('');
  // The tested base is main a minute before the run began, on main's own line of commits.
  expect(same.calls[0]).toEqual([
    'rev-list',
    '-1',
    '--first-parent',
    '--before=2026-12-23T12:59:00.000Z',
    'refs/remotes/origin/main',
  ]);
  const reason = (runs: ReturnType<typeof run>[], git = same.git) =>
    staleReason({ head, runs, now, git });
  expect(reason([run(49)])).toBe('its last green CI run is older than two days');
  // The newest green run counts, whatever the order of the answer.
  expect(reason([run(49), run(1)])).toBe('');
  for (const changed of [
    { conclusion: 'failure' },
    { status: 'in_progress', conclusion: null },
    { head_sha: tested },
    { event: 'push' },
    { path: '.github/workflows/other.yml' },
    { created_at: 'soon' },
  ])
    expect(reason([run(1, changed)]), JSON.stringify(changed)).toBe('its head has no green CI run');
  expect(reason([run(1)], gitWith(2).git)).toBe(
    'main has a new migration (Colab pages) since its last green CI run'
  );
  expect(() => reason([run(1)], () => '')).toThrow('Main has no commit before');
});

it('checks every pull request of the group and stops on an unreadable answer', () => {
  const routes: string[] = [];
  const { git } = gitWith(1);
  const rest = (route: string) => {
    routes.push(route);
    if (route.startsWith('pulls/')) return { head: { sha: head } };
    return { workflow_runs: routes.includes('pulls/8') ? [run(72)] : [run(1)] };
  };
  expect(stalePullRequests({ pulls: [{ number: 7 }, { number: 8 }], rest, git, now })).toEqual([
    { number: 8, reason: 'its last green CI run is older than two days' },
  ]);
  expect(routes).toEqual([
    'pulls/7',
    `actions/workflows/ci.yml/runs?event=pull_request&head_sha=${head}&per_page=20`,
    'pulls/8',
    `actions/workflows/ci.yml/runs?event=pull_request&head_sha=${head}&per_page=20`,
  ]);
  const one = (answer: (route: string) => unknown) => () =>
    stalePullRequests({ pulls: [{ number: 7 }], rest: answer, git, now });
  expect(one(() => ({}))).toThrow('no readable head');
  expect(one((route) => (route.startsWith('pulls/') ? { head: { sha: head } } : {}))).toThrow(
    'unreadable'
  );
});

it('selects whole test packages by the component map, and everything for an unknown path', () => {
  const names = (...paths: string[]) => [...selectQueueTests(paths).keys()].sort();
  for (const path of [
    'go/internal/adapters/storage/schema/090.sql',
    'go/internal/adapters/storage/migrations.go',
    'go/internal/adapters/storage/colabstore/pagestore/store.go',
    'go/internal/adapters/storage/remotestore/migrations.go',
    'go/internal/ops/state.go',
    'go/internal/adapters/colab/serve/backup.go',
    'go/internal/adapters/remote/pairing/pairing.go',
    'go/internal/adapters/colab/shares/share.go',
    'go/internal/cli/approve.go',
  ])
    expect(names(path), path).toEqual(['go']);
  expect(names('go/internal/adapters/install/a.go')).toEqual(['go', 'release']);
  for (const file of ['restore.go', 'snapshot_version_test.go'])
    expect(names(`go/internal/adapters/workspace/${file}`), file).toEqual(['workspace']);
  expect(names('go/internal/tui/a.go', 'go/internal/adapters/storage/migrations_test.go')).toEqual(
    []
  );
  // The files that only list or count are named one by one, so a new file runs everything.
  for (const [file, tests] of [
    ['colabstore/list.go', []],
    ['colabstore/work_numbers.go', ['go']],
    ['colabstore/a_new_file.go', ['go']],
    ['digesthistory/usage.go', []],
    ['digesthistory/schema.sql', ['go']],
  ] as const)
    expect(names(`go/internal/adapters/storage/${file}`), file).toEqual(tests);
  for (const path of ['go/internal/brand-new/a.go', 'go/go.mod', 'brand-new'])
    expect(names('go/internal/tui/a.go', path), path).toEqual(['go', 'release']);
});

it('keeps one setting, a plain yes or no', () => {
  const file = new URL('../../../.github/merge-queue.json', import.meta.url);
  expect(JSON.parse(readFileSync(file, 'utf8'))).toEqual({ light: expect.any(Boolean) });
});
