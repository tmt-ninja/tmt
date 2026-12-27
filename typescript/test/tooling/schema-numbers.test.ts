import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterAll, expect, it } from 'vite-plus/test';
import {
  checkSchemaNumbers,
  gitIn,
  SCHEMA_STORES,
  storesWithNewMigrations,
} from '../../scripts/schema-numbers.mjs';

const { runPackedCommand } = await import(
  new URL('../../scripts/packed-command.mjs', import.meta.url).href
);
const S = 'go/internal/adapters/storage';
const root = mkdtempSync(path.join(tmpdir(), 'tmt-schema-numbers-'));
afterAll(() => rmSync(root, { recursive: true, force: true }));
const env = { ...process.env, GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_SYSTEM: '/dev/null' };
const git = (args: string[], input?: string): string =>
  runPackedCommand('git', args, { cwd: root, env, input });

type Files = Record<string, string>;
const core = (count: number): Files => {
  const files: Files = {
    [`${S}/migration_names.go`]: `package storage\n\nvar migrationNames = [...]string{\n${Array.from({ length: count }, (_, i) => `\t"step ${i + 1}",\n`).join('')}}\n`,
  };
  for (let number = 1; number <= count; number += 1)
    for (const part of number === 6 ? ['_columns', '_indexes'] : [''])
      files[`${S}/schema/${String(number).padStart(3, '0')}${part}.sql`] = `-- ${number}${part}\n`;
  return files;
};
const spaces = (numbers: number[], version = numbers.length): Files => ({
  [`${S}/spacestore/schema.sql`]: numbers.map((n) => `-- colab schema ${n}\nSTEP;\n`).join(''),
  [`${S}/spacestore/schema.go`]: `const SchemaVersion = ${version}\n`,
});
const pages = (steps: string[], version = steps.length + 1): Files => ({
  [`${S}/spacestore/pagestore/store.go`]: `const schemaVersion = ${version}\n\nvar migrations = []string{\n\t// A comment.\n${steps.map((s) => `\t"${s}",\n`).join('')}}\n`,
});
const remote = (steps: [string, string][]): Files => ({
  [`${S}/remotestore/migrations.go`]: `var remoteMigrations = [...]struct {\n\tname, sql string\n}{\n${steps.map(([n, s]) => `\t{"${n}", \`${s}\`},\n`).join('')}}\n`,
});
const ops = (steps: [string, string][]): Files => ({
  'go/internal/ops/state.go': `var stateMigrations = []extstate.Migration{\n${steps.map(([n, s]) => `\t{Name: "${n}", SQL: \`${s}\`},\n`).join('')}}\n`,
});
const good: Files = {
  ...core(7),
  ...spaces([1, 2]),
  ...pages(['A']),
  ...remote([['one', 'A']]),
  ...ops([['one', 'A']]),
};

git(['init', '--quiet', '--bare', '--initial-branch=main']);
let parent = '';
const commit = (files: Files, onto = parent) => {
  const body = Object.entries(files)
    .map(([file, text]) => `M 100644 inline ${file}\ndata ${Buffer.byteLength(text)}\n${text}\n`)
    .join('');
  const out = git(
    ['fast-import', '--quiet', '--force', '--done'],
    `commit refs/heads/work\nmark :1\ncommitter T <t@example.invalid> 1700000000 +0000\ndata 1\nx\n${onto ? `from ${onto}\n` : ''}deleteall\n${body}\nget-mark :1\ndone\n`
  );
  return out.trim();
};
const read = (args: string[]) => git(args);
const released = commit(
  Object.fromEntries(
    Object.entries(good).map(([file, text]) => [file.replace('/spacestore/', '/colabstore/'), text])
  )
);
for (const tag of ['v5.0.0', 'tmt-colab-v1.0.0', 'tmt-remote-v1.0.0', 'tmt-ops-v1.0.0'])
  git(['update-ref', `refs/tags/${tag}`, released]);
parent = released;
const check = (files: Files) => () => checkSchemaNumbers(read, commit(files));

it('accepts the released steps and new ones after them', () => {
  expect(check(good)()).toHaveLength(SCHEMA_STORES.length);
  const next = {
    ...core(8),
    ...spaces([1, 2, 3]),
    ...pages(['A', 'B']),
    ...remote([
      ['one', 'A'],
      ['two', 'B'],
    ]),
    ...ops([
      ['one', 'A'],
      ['two', 'B'],
    ]),
  };
  expect(check(next)()[0]).toBe('Core: 8 migrations, the first 7 as in v5.0.0.');
  expect(storesWithNewMigrations(read, released, commit(next))).toEqual(
    SCHEMA_STORES.map(({ name }) => name)
  );
  expect(storesWithNewMigrations(read, released, commit(good))).toEqual([]);
});

it.each<[string, Files, string]>([
  ['a second file for one number', { [`${S}/schema/007_columns.sql`]: 'x' }, 'has 2 SQL files'],
  ['a file after the last name', { [`${S}/schema/008.sql`]: 'x' }, 'outside 1 to 7'],
  ['a gap in the files', { ...core(8), [`${S}/schema/008.sql`]: '' }, ''],
  ['a file with another name', { [`${S}/schema/extra.sql`]: 'x' }, 'Unexpected migration file'],
  ['a changed released file', { [`${S}/schema/003.sql`]: 'other' }, 'migration 3 is in v5.0.0'],
  ['a repeated space number', spaces([1, 2, 2]), 'stands where 3 is due'],
  ['a gap in the space numbers', spaces([1, 2, 4]), 'stands where 3 is due'],
  ['a space version without its step', spaces([1, 2], 3), '2 schema steps'],
  ['a page version without its step', pages(['A'], 3), 'schemaVersion is 3'],
  ['a changed page step', pages(['Z']), 'migration 2 is in tmt-colab-v1.0.0'],
  ['a removed page step', pages([]), 'migration 2 is in tmt-colab-v1.0.0'],
  [
    'a repeated Remote name',
    remote([
      ['one', 'A'],
      ['one', 'B'],
    ]),
    'repeats one',
  ],
  ['a changed Remote step', remote([['one', 'Z']]), 'migration 1 is in tmt-remote-v1.0.0'],
  ['a changed Ops step', ops([['one', 'Z']]), 'migration 1 is in tmt-ops-v1.0.0'],
  [
    'a step it cannot read',
    { 'go/internal/ops/state.go': 'var stateMigrations = []extstate.Migration{\n\tstep(),\n}\n' },
    'Unreadable entry',
  ],
])('refuses %s', (_name, changed, message) => {
  const files = { ...good, ...changed };
  if (message === '') {
    delete files[`${S}/schema/008.sql`];
    message = 'Migration 8 has 0 SQL files';
  }
  expect(check(files)).toThrow(message);
});

it('protects both stores on each side of the page release boundary', () => {
  const next = { ...good, ...spaces([1, 2, 3]), ...pages(['A', 'B']) };
  const cut = commit(next);
  git(['update-ref', 'refs/tags/tmt-page-v1.0.1', cut]);
  for (const [rev, tag] of [
    [released, 'tmt-colab-v1.0.0'],
    [cut, 'tmt-page-v1.0.1'],
  ] as const) {
    const lines = checkSchemaNumbers(read, rev);
    for (const store of ['Spaces', 'Pages']) {
      expect(lines.find((line) => line.startsWith(store + ':'))).toContain('as in ' + tag);
    }
    expect(() => checkSchemaNumbers(read, commit({ ...next, ...pages(['changed']) }, rev))).toThrow(
      'migration 2 is in ' + tag
    );
    expect(() => checkSchemaNumbers(read, commit({ ...next, ...spaces([1]) }, rev))).toThrow(
      'migration 2 is in ' + tag
    );
  }
});

it('reads every real store at this commit', () => {
  const real = gitIn(fileURLToPath(new URL('../../../', import.meta.url)));
  expect(storesWithNewMigrations(real, 'HEAD', 'HEAD')).toEqual([]);
});
