import { readFileSync, readdirSync } from 'node:fs';
import { pathToFileURL } from 'node:url';

const ACCEPTANCE_DIRECTORY = new URL(
  '../../extensions/tmt-colab/typescript/app/acceptance/',
  import.meta.url
);
const WEIGHTS = new URL('shard-weights.json', ACCEPTANCE_DIRECTORY);
const ACCEPTANCE_PATTERN = '^[a-z0-9-]+\\.spec\\.ts$';
const ACCEPTANCE = {
  directory: ACCEPTANCE_DIRECTORY,
  weightsFile: WEIGHTS,
  specPattern: ACCEPTANCE_PATTERN,
  prefix: 'acceptance',
};
const COMPONENT_DIRECTORY = new URL(
  '../../extensions/tmt-colab/typescript/app/e2e/',
  import.meta.url
);
const COMPONENT = {
  directory: COMPONENT_DIRECTORY,
  weightsFile: new URL('shard-weights.json', COMPONENT_DIRECTORY),
  specPattern: ACCEPTANCE_PATTERN,
  prefix: 'e2e',
};

/** Shards of the real-binary acceptance run. The workflow declares one job per shard, so this is fixed. */
export const ACCEPTANCE_SHARDS = 8;
export const COMPONENT_SHARDS = 14;

/**
 * The smoke group of a Core-only PR (#8829): existing cases for pair and open, edit and save,
 * comment, Ask with its answer, and the page again after Colab restarts.
 */
export const SMOKE_CASES = [
  [
    'open-launch.spec.ts',
    'tmt colab open connects an unpaired browser through Remote and prints only the short link',
  ],
  [
    'page-save.spec.ts',
    'wide CLI and browser batches keep the original live socket and exact source through a following edit',
  ],
  [
    'discussion.spec.ts',
    'paired comment-only selection creates one durable comment without any Ask dispatch',
  ],
  [
    'ask.spec.ts',
    'direct Chat send: the turn reaches the recipient exactly once and the reply shows in a second viewer',
  ],
  ['short-links.spec.ts', 'an open Colab tab recovers its page and home list after Colab restarts'],
];

/** Playwright's file filters and `--grep` for the smoke group. A missing or repeated case throws. */
export function smokeSelection(
  cases = SMOKE_CASES,
  read = (file) => readFileSync(new URL(file, ACCEPTANCE_DIRECTORY), 'utf8')
) {
  const literal = (text) => text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  for (const [file, title] of cases) {
    const source = read(file);
    const found = ["'", '`'].reduce(
      (count, quote) => count + source.split(`test(${quote}${title}${quote}`).length - 1,
      0
    );
    if (found !== 1) throw new Error(`Smoke case is not in ${file} exactly once: ${title}`);
  }
  return {
    files: cases.map(([file]) => `acceptance/${file}`),
    grep: cases.map(([file, title]) => `[ /]${literal(file)} (?:.* )?${literal(title)}$`).join('|'),
  };
}

export function loadShardWeights(text = readFileSync(WEIGHTS, 'utf8')) {
  const weights = JSON.parse(text);
  const positive = (value) => Number.isFinite(value) && value > 0;
  if (
    !positive(weights.defaultSeconds) ||
    typeof weights.files !== 'object' ||
    weights.files === null ||
    !Object.values(weights.files).every(positive)
  ) {
    throw new Error('The acceptance shard weights must be positive numbers.');
  }
  return weights;
}

/** Whole files directly in a suite directory, sorted; specPattern is a regex source without flags. */
export function listSpecFiles(directory, specPattern) {
  const pattern = new RegExp(specPattern);
  return readdirSync(directory)
    .filter((name) => pattern.test(name))
    .sort();
}

/** The acceptance spec file names, sorted. Playwright runs only files directly in this directory. */
export function listAcceptanceFiles(directory = ACCEPTANCE_DIRECTORY) {
  return listSpecFiles(directory, ACCEPTANCE_PATTERN);
}

/**
 * Splits whole spec files over `count` shards, largest first onto the currently lightest shard
 * (ties go to the lowest index), so the result is deterministic. Playwright's own `--shard` cuts
 * the alphabetical list by test count, which put the heavy `page-*` specs together in one shard
 * (11 and 21 minutes for two shards, #2827). Each shard's files are sorted by name. Every file
 * lands in exactly one shard, whatever the weights.
 */
export function splitSpecFiles(files, count, weights) {
  if (!Number.isInteger(count) || count < 1)
    throw new Error('The shard count must be a positive integer.');
  const seconds = (file) => weights.files[file] ?? weights.defaultSeconds;
  const shards = Array.from({ length: count }, () => ({ load: 0, files: [] }));
  const ordered = [...files].sort((a, b) => seconds(b) - seconds(a) || (a < b ? -1 : 1));
  for (const file of ordered) {
    const lightest = shards.reduce((best, shard) => (shard.load < best.load ? shard : best));
    lightest.files.push(file);
    lightest.load += seconds(file);
  }
  return shards.map(({ files, load }) => ({ files: files.sort(), seconds: load }));
}

export function splitAcceptanceFiles(files, count, weights = loadShardWeights()) {
  return splitSpecFiles(files, count, weights);
}

/** Playwright filters under the app directory, using the caller's discovery and measured weights. */
export function specShardFiles(
  index,
  count,
  suite,
  files = listSpecFiles(suite.directory, suite.specPattern)
) {
  if (!Number.isInteger(index) || index < 1 || index > count)
    throw new Error('The shard index must be between 1 and the shard count.');
  if (
    !/^[a-z0-9-]+$/.test(suite.prefix) ||
    !files.every((file) => /^[a-z0-9-]+\.(?:spec|test)\.[cm]?[jt]sx?$/.test(file))
  )
    throw new Error('Shard filters need plain suite and spec file names.');
  const split = suite === ACCEPTANCE ? splitAcceptanceFiles : splitSpecFiles;
  return split(files, count, loadShardWeights(readFileSync(suite.weightsFile, 'utf8')))
    .at(index - 1)
    .files.map((file) => `${suite.prefix}/${file}`);
}

/** The Playwright file filters (paths under the app directory) of shard `index` (1-based) of `count`. */
export function acceptanceShardFiles(index, count, files = listAcceptanceFiles()) {
  return specShardFiles(index, count, ACCEPTANCE, files);
}

export function listComponentFiles() {
  return listSpecFiles(COMPONENT.directory, COMPONENT.specPattern);
}

export function loadComponentWeights(text = readFileSync(COMPONENT.weightsFile, 'utf8')) {
  const weights = loadShardWeights(text);
  if (!Number.isFinite(weights.jobOverheadSeconds) || weights.jobOverheadSeconds < 0)
    throw new Error('Component job overhead must be a nonnegative number.');
  if (!Number.isFinite(weights.modelErrorSeconds) || weights.modelErrorSeconds < 0)
    throw new Error('Component model error must be a nonnegative number.');
  return weights;
}

export function componentShardFiles(index, count, files = listComponentFiles()) {
  return specShardFiles(index, count, COMPONENT, files);
}

/** The component specs a selection names (space separated), or every one when it names none. */
export function selectedComponentFiles(names = '', files = listComponentFiles()) {
  const selected = names.split(' ').filter(Boolean);
  const unknown = selected.filter((name) => !files.includes(name));
  if (unknown.length > 0) throw new Error(`Unknown component spec: ${unknown.join(', ')}`);
  return selected.length === 0 ? files : files.filter((name) => selected.includes(name));
}

/**
 * The shard count for a selection: the fewest jobs whose longest is no longer than the longest of
 * the complete suite, so a smaller selection never waits longer and no shard is empty.
 */
export function componentShardCount(files, weights = loadComponentWeights()) {
  const longest = (names, count) =>
    Math.max(...splitSpecFiles(names, count, weights).map((shard) => shard.seconds));
  const limit = longest(listComponentFiles(), COMPONENT_SHARDS);
  let count = 1;
  while (count < COMPONENT_SHARDS && longest(files, count) > limit) count += 1;
  return count;
}

// `plan` prints the component shard matrix. COLAB_COMPONENT_SPECS narrows both component commands.
// The optional third argument selects component specs; the existing acceptance command is unchanged.
// Only plain suite/spec names reach the filters, so splitting this line on spaces is exact.
if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const [index, count, suite] = process.argv.slice(2);
  const component = () => selectedComponentFiles(process.env.COLAB_COMPONENT_SPECS);
  if (index === 'smoke') {
    const { files, grep } = smokeSelection();
    process.stdout.write(`${files.join(' ')}\n${grep}\n`);
  } else if (index === 'plan') {
    const shards = Array.from({ length: componentShardCount(component()) }, (_, at) => at + 1);
    process.stdout.write(JSON.stringify(shards) + '\n');
  } else {
    if (suite !== undefined && suite !== 'component')
      throw new Error('The suite must be component or omitted for acceptance.');
    const shardFiles =
      suite === 'component'
        ? componentShardFiles(Number(index), Number(count), component())
        : acceptanceShardFiles(Number(index), Number(count));
    process.stdout.write(shardFiles.join(' ') + '\n');
  }
}
