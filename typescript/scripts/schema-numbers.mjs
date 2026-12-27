// The quick check of every store's schema numbers (#9238): unique, without a gap, and a migration
// that a release already carries is unchanged. It reads Git objects only and opens no database.
// The upgrade tests of the stores stay the proof that a migration works.
// It does not compare tables made outside the numbered lists with CREATE TABLE IF NOT EXISTS, so a
// changed column there stays unnoticed on a database that already has the table: networkSchema in
// remotestore/migrations.go; page_usage.sql, page_view.sql, topic_pages.go, agent_pages.go,
// unwritten.go, pagestore/addresses.go and pagestore/guests.go in spacestore; hook_queue_schema.go;
// and all of digesthistory.
import { fileURLToPath } from 'node:url';
import { runPackedCommand } from './packed-command.mjs';

const ROOT = fileURLToPath(new URL('../../', import.meta.url));
const STORAGE = 'go/internal/adapters/storage';

function only(source, pattern, label) {
  const found = [...source.matchAll(pattern)];
  if (found.length !== 1) throw new Error(`Expected one ${label}, found ${found.length}.`);
  return found[0][1];
}

/** Every entry of a Go list, or an error for any line that is neither an entry nor a comment. */
function entries(body, pattern, label) {
  const found = [...body.matchAll(pattern)].map((match) => match[0]);
  const rest = found.reduce((text, entry) => text.replace(entry, ''), body);
  if (rest.replace(/^\s*\/\/.*$/gm, '').trim() !== '')
    throw new Error(`Unreadable entry in ${label}: ${rest.trim().split('\n')[0]}`);
  return found;
}

function unique(names, label) {
  const repeated = names.find((name, index) => names.indexOf(name) !== index);
  if (repeated !== undefined) throw new Error(`${label} repeats ${repeated}.`);
}

/** Core keeps one name and one SQL file for each number; migration 6 has two files. */
function coreSteps({ show, files }) {
  const source = show(`${STORAGE}/migration_names.go`);
  const body = only(
    source,
    /^var migrationNames = \[\.\.\.\]string\{\n([\s\S]*?)^\}$/gm,
    'name list'
  );
  const names = entries(body, /^\t"(?:[^"\\\n]|\\.)*",$/gm, 'migrationNames');
  unique(names, 'migrationNames');
  const sql = files(`${STORAGE}/schema/`).map(({ path, blob }) => {
    const match = /\/(\d{3})(?:_(?:columns|indexes))?\.sql$/.exec(path);
    if (!match) throw new Error(`Unexpected migration file ${path}.`);
    return { number: Number(match[1]), path, blob };
  });
  return names.map((name, index) => {
    const own = sql.filter(({ number }) => number === index + 1);
    if (own.length !== (index === 5 ? 2 : 1))
      throw new Error(`Migration ${index + 1} has ${own.length} SQL files.`);
    if (index + 1 === names.length && sql.some(({ number }) => number > names.length || number < 1))
      throw new Error(`A migration file has a number outside 1 to ${names.length}.`);
    return [name, ...own.map(({ path, blob }) => `${path} ${blob}`)].join('\n');
  });
}

// Historical tags and pre-move base commits keep the old source path.
function spaceRoot(files) {
  return files(`${STORAGE}/spacestore/schema.go`).length
    ? `${STORAGE}/spacestore`
    : `${STORAGE}/colabstore`;
}

function colabSteps({ show, files }) {
  const parts = show(`${spaceRoot(files)}/schema.sql`)
    .split(/^-- colab schema /m)
    .slice(1);
  const version = Number(
    only(show(`${spaceRoot(files)}/schema.go`), /^const SchemaVersion = (\d+)$/gm, 'SchemaVersion')
  );
  parts.forEach((part, index) => {
    const number = part.split('\n', 1)[0];
    if (Number(number) !== index + 1)
      throw new Error(`Schema step ${number} stands where ${index + 1} is due.`);
  });
  if (parts.length !== version)
    throw new Error(`${parts.length} schema steps, but SchemaVersion is ${version}.`);
  return parts;
}

function pageSteps({ show, files }) {
  const source = show(`${spaceRoot(files)}/pagestore/store.go`);
  const version = Number(only(source, /^const schemaVersion = (\d+)$/gm, 'schemaVersion'));
  const body = only(source, /^var migrations = \[\]string\{\n([\s\S]*?)^\}$/gm, 'migration list');
  const steps = entries(body, /^\t"(?:[^"\\\n]|\\.)*",$/gm, 'migrations');
  if (steps.length !== version - 1)
    throw new Error(`${steps.length} migrations, but schemaVersion is ${version}.`);
  // Version 1 is the first schema. A new space gets schema.sql, which always has the newest form.
  return ['', ...steps];
}

const named =
  (file, list, pattern) =>
  ({ show }) => {
    const steps = entries(only(show(file), list, 'migration list'), pattern, file);
    unique(
      steps.map((step) => /"([^"]+)"/.exec(step)[1]),
      file
    );
    return steps;
  };

// Both names cover the same stores. Git chooses the nearest ancestor across the rename.
const pageTags = ['tmt-colab-v*', 'tmt-page-v*'];
export const SCHEMA_STORES = [
  { name: 'Core', tags: 'v[0-9]*', read: coreSteps },
  { name: 'Spaces', tags: pageTags, read: colabSteps },
  { name: 'Pages', tags: pageTags, read: pageSteps },
  {
    name: 'Remote',
    tags: 'tmt-remote-v*',
    read: named(
      `${STORAGE}/remotestore/migrations.go`,
      /^var remoteMigrations = \[\.\.\.\]struct \{\n[^}]*\}\{\n([\s\S]*?)^\}$/gm,
      /^\t\{"[a-z_]+", `[^`]*`\},$/gm
    ),
  },
  {
    name: 'Ops',
    tags: 'tmt-ops-v*',
    read: named(
      'go/internal/ops/state.go',
      /^var stateMigrations = \[\]extstate\.Migration\{\n([\s\S]*?)^\}$/gm,
      /^\t\{Name: "[a-z_]+", SQL: (?:"(?:[^"\\\n]|\\.)*"|`[^`]*`)\},$/gm
    ),
  },
];

function reader(git, rev) {
  return {
    show: (path) => git(['show', `${rev}:${path}`]),
    files: (path) =>
      git(['ls-tree', rev, '--', path])
        .split('\n')
        .filter(Boolean)
        .map((row) => {
          const [, blob, file] = /^\d+ blob ([a-f0-9]{40})\t(.+)$/.exec(row) ?? [];
          if (!file) throw new Error(`Unexpected entry in ${path}.`);
          return { path: file, blob };
        }),
  };
}

function steps(store, git, rev) {
  try {
    return store.read(reader(git, rev));
  } catch (error) {
    throw new Error(`${store.name} at ${rev}: ${error.message}`, { cause: error });
  }
}

/** Throws at the first fault; returns one line for each store. */
export function checkSchemaNumbers(git, rev = 'HEAD') {
  return SCHEMA_STORES.map((store) => {
    const now = steps(store, git, rev);
    const matches = [store.tags].flat().flatMap((pattern) => ['--match', pattern]);
    const tag = git(['describe', '--tags', '--abbrev=0', ...matches, rev]).trim();
    const released = steps(store, git, `refs/tags/${tag}`);
    const changed = released.findIndex((step, index) => step !== now[index]);
    if (changed >= 0)
      throw new Error(
        `${store.name}: migration ${changed + 1} is in ${tag}, so it cannot change. Add a new migration.`
      );
    return `${store.name}: ${now.length} migrations, the first ${released.length} as in ${tag}.`;
  });
}

/** The stores that have a migration at `to` which `from` does not have. */
export function storesWithNewMigrations(git, from, to) {
  return SCHEMA_STORES.filter(
    (store) => steps(store, git, to).length > steps(store, git, from).length
  ).map((store) => store.name);
}

export const gitIn = (cwd) => (args) => runPackedCommand('git', args, { cwd });

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  try {
    if (process.argv.length > 2) throw new Error('Expected no arguments.');
    process.stdout.write(`${checkSchemaNumbers(gitIn(ROOT)).join('\n')}\n`);
  } catch (error) {
    process.stderr.write(`Schema numbers: ${error.message}\n`);
    process.exitCode = 1;
  }
}
