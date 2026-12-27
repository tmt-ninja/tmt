import { createHash } from 'node:crypto';
import { spawnSync } from 'node:child_process';
import {
  appendFileSync,
  existsSync,
  readFileSync,
  readdirSync,
  realpathSync,
  statSync,
} from 'node:fs';
import { fileURLToPath } from 'node:url';
import { posix, resolve } from 'node:path';
import { isDeepStrictEqual, stripVTControlCharacters } from 'node:util';
import { isMinimumReleaseVersion } from './release-versions.mjs';
import { e2eShardFiles } from './e2e-shards.mjs';
import { runPackedCommand } from './packed-command.mjs';
import { retryReleaseRead } from './release-read-retry.mjs';
import {
  componentOfProduct,
  isComponentRetired,
  isProductRetired,
  productOfComponent,
  predecessorOfProduct,
  releasePolicy,
} from './native-release-policy.mjs';

const COMPONENT_MAP = new URL('../../.github/components.json', import.meta.url);
const REPOSITORY = fileURLToPath(new URL('../../', import.meta.url));

const TOOLING_SCOPE = 'tooling';
/** What a component-map rule may select. */
const CONSUMERS = ['native', TOOLING_SCOPE];

// The light merge queue (#9238). A merge group runs quick checks and, by `queueRules`, whole test
// packages of the stores and of security parts; main then runs everything, without reuse.
const QUEUE_SCOPE = 'queue';
/** The light queue plus the retained tooling and release tests. */
const QUEUE_RELEASE_SCOPE = 'queue-release';
const QUEUE_SCOPES = [QUEUE_SCOPE, QUEUE_RELEASE_SCOPE];
const QUEUE_TESTS = ['go', 'release', 'workspace'];
/** Jobs that only a light merge group runs; ci.yml names them the same. */
export const QUEUE_JOB_NAMES = [
  'Light queue guards',
  'Light queue app build',
  'Light queue workspace tests',
];

/** The one setting. `{"light": true}` alone means light; anything else is the full queue. */
export const MERGE_QUEUE_SETTING = '.github/merge-queue.json';
const ORIGIN_MAIN = 'refs/remotes/origin/main';
export function isLightQueue(text) {
  try {
    return JSON.parse(text)?.light === true;
  } catch {
    return false;
  }
}
const checkedOutQueueIsLight = (root) => {
  const file = resolve(root, MERGE_QUEUE_SETTING);
  return existsSync(file) && isLightQueue(readFileSync(file, 'utf8'));
};
/** Read from main and not from the group, so a pull request cannot make its own queue run light. */
export function mainQueueIsLight(git) {
  try {
    return isLightQueue(git(['show', `${ORIGIN_MAIN}:${MERGE_QUEUE_SETTING}`]));
  } catch {
    return false;
  }
}

/**
 * `**` matches any path (newlines included: git paths may contain them), `*` and `?`
 * stay inside one directory; everything else is literal.
 */
export function globToRegExp(glob) {
  let source = '';
  for (let index = 0; index < glob.length; index += 1) {
    const character = glob[index];
    if (character === '*' && glob[index + 1] === '*') {
      source += '[\\s\\S]*';
      index += 1;
    } else if (character === '*') source += '[^/]*';
    else if (character === '?') source += '[^/]';
    else source += character.replace(/[\\^$.|+(){}[\]]/g, '\\$&');
  }
  return new RegExp(`^${source}$`);
}

function nonEmptyStrings(value, label) {
  if (
    !Array.isArray(value) ||
    value.length === 0 ||
    value.some((item) => typeof item !== 'string')
  ) {
    throw new Error(`${label} must be a non-empty list of strings.`);
  }
  return value;
}

/** File names only: they reach a shell word list, so no other character is allowed. */
const TEST_FILE = /^[A-Za-z0-9._-]+$/;

function parseScopedChecks(name, checks, historical) {
  if (checks === undefined) return undefined;
  const label = (key) => `components.${name}.scopedChecks.${key}`;
  const plainFiles = (key, list) => {
    if (list.some((file) => !TEST_FILE.test(file))) {
      throw new Error(`${label(key)} must be plain file names.`);
    }
    return list;
  };
  // A component may run no E2E file, but it must say so with an explicit empty list.
  const e2eFiles = checks.e2eFiles;
  if (!Array.isArray(e2eFiles) || e2eFiles.some((file) => typeof file !== 'string')) {
    throw new Error(`${label('e2eFiles')} must be a list of plain file names.`);
  }
  // Skipping Unit tests must be stated, never inferred from a missing value. Snapshots
  // from before the field existed are read only for release membership, never for CI.
  const unitTests = historical && checks.unitTests === undefined ? false : checks.unitTests;
  if (typeof unitTests !== 'boolean') {
    throw new Error(`${label('unitTests')} must be true or false.`);
  }
  return {
    nativeTests: plainFiles(
      'nativeTests',
      nonEmptyStrings(checks.nativeTests, label('nativeTests'))
    ),
    e2eFiles: plainFiles('e2eFiles', e2eFiles),
    unitTests,
  };
}

function literalPath(value, label) {
  if (
    typeof value !== 'string' ||
    !value ||
    ['\\', '*', '?', '[', ']', ':'].some((symbol) => value.includes(symbol)) ||
    [...value].some(
      (character) => character.charCodeAt(0) < 32 || character.charCodeAt(0) === 127
    ) ||
    value.split('/').some((part) => !part || part === '.' || part === '..')
  )
    throw new Error(`${label} must be a normalized relative literal path.`);
  return value;
}

function reason(value, label) {
  if (typeof value !== 'string' || !value.trim()) throw new Error(`${label} needs a reason.`);
  return value;
}

function declarationList(value, label, parse) {
  if (value === undefined) return [];
  if (!Array.isArray(value) || !value.length) throw new Error(`${label} must be a non-empty list.`);
  return value.map((entry) => {
    if (!entry || typeof entry !== 'object' || Array.isArray(entry))
      throw new Error(`${label} needs declaration objects.`);
    return parse(entry);
  });
}

/** Authored message-protocol versions; the installer admits the same bounds in TMT-USES.json. */
function parseProtocols(name, value) {
  if (value === undefined) return undefined;
  if (
    !Array.isArray(value) ||
    value.length < 1 ||
    value.length > 8 ||
    !value.every((version) => Number.isInteger(version) && version >= 1 && version <= 255) ||
    value.some((version, index) => index > 0 && version <= value[index - 1])
  )
    throw new Error(
      `components.${name}.messageProtocols needs one to eight ascending versions from 1 to 255.`
    );
  return [...value];
}

/** Authored feature inputs, not a second parser for generated TMT-USES.json. */
function parseUses(name, value, historical) {
  if (value === undefined) return undefined;
  if (!Array.isArray(value) || value.length > 8)
    throw new Error(`components.${name}.uses needs at most eight features.`);
  const features = new Set();
  return value.map((use) => {
    if (
      !use ||
      JSON.stringify(Object.keys(use).sort()) !==
        JSON.stringify(['extension', 'feature', 'label', 'requires']) ||
      !/^[a-z][a-z0-9-]{0,31}$/.test(use.feature) ||
      features.has(use.feature) ||
      typeof use.label !== 'string' ||
      [...use.label].length < 1 ||
      [...use.label].length > 48 ||
      /[\p{Cc}\p{Cf}\p{Zl}\p{Zp}]/u.test(use.label) ||
      (!(historical && use.extension === 'colab') &&
        !['ops', 'digest', 'remote', 'page'].includes(use.extension)) ||
      [use.extension, `tmt-${use.extension}`].includes(name) ||
      typeof use.requires !== 'string' ||
      Buffer.byteLength(use.requires) > 64 ||
      !use.requires.startsWith('>=') ||
      !isMinimumReleaseVersion(use.requires.slice(2))
    )
      throw new Error(`Invalid authored feature in components.${name}.uses.`);
    features.add(use.feature);
    return {
      feature: use.feature,
      label: use.label,
      extension: use.extension,
      requires: use.requires,
    };
  });
}

function parseNeverShipped(name, value) {
  const label = `components.${name}.neverShippedPaths`;
  return declarationList(value, label, (entry) => ({
    root: literalPath(entry.root, label),
    reason: reason(entry.reason, label),
    testOnlyReferences: declarationList(entry.testOnlyReferences, label, (reference) => ({
      file: literalPath(reference.file, label),
      reason: reason(reference.reason, label),
    })),
  }));
}

function parseGenerated(name, value) {
  const label = `components.${name}.generatedInputs`;
  const entries = declarationList(value, label, (entry) => {
    const result = Object.fromEntries(
      [
        'includeSite',
        'generator',
        'buildScript',
        'inputDirectory',
        'packageRoot',
        'releaseScript',
      ].map((key) => [key, literalPath(entry[key], `${label}.${key}`)])
    );
    if (typeof entry.variable !== 'string' || !/^[A-Z][A-Z0-9_]*$/.test(entry.variable))
      throw new Error(`${label} needs a literal environment variable name.`);
    if (typeof entry.expression !== 'string' || !entry.expression.trim())
      throw new Error(`${label} needs its exact include expression.`);
    if (typeof entry.generatorBlob !== 'string' || !/^[a-f0-9]{40}$/.test(entry.generatorBlob))
      throw new Error(`${label} needs the reviewed generator Git blob.`);
    return {
      ...result,
      variable: entry.variable,
      expression: entry.expression,
      generatorBlob: entry.generatorBlob,
      reason: reason(entry.reason, label),
    };
  });
  if (
    entries.length > 2 ||
    entries.some((entry, index) => index > 0 && entries[index - 1].variable >= entry.variable) ||
    new Set(entries.map((entry) => entry.generator)).size !== entries.length ||
    new Set(entries.map((entry) => entry.includeSite)).size !== entries.length
  )
    throw new Error(
      `${label} permits at most two canonical generators in ascending variable order.`
    );
  return entries;
}

const GO_PLATFORMS = new Set(['linux/amd64', 'linux/arm64', 'darwin/arm64']);
/** The CLI's Go tmt release-closure inputs; absent for Cargo-built components. */
function parseGo(name, go, historical) {
  if (go === undefined) return undefined;
  const label = `components.${name}.go`;
  const known = ['platforms', 'files', 'commands', 'cargoCompanions', 'closureOnly'];
  if (
    !(historical && name === 'tmt-colab') &&
    !['cli', 'ops', 'digest', 'tmt-remote', 'tmt-page', 'driver-herdr'].includes(name)
  )
    throw new Error(
      'Supported Go producers are only the CLI, Ops, Remote, Pages, Digest and standalone Herdr.'
    );
  if (!go || typeof go !== 'object' || Object.keys(go).some((key) => !known.includes(key)))
    throw new Error(
      `${label} accepts only platforms, files, commands, cargoCompanions and closureOnly.`
    );
  const platforms = nonEmptyStrings(go.platforms, `${label}.platforms`);
  if (platforms.some((platform) => !GO_PLATFORMS.has(platform)))
    throw new Error(`${label}.platforms names an unknown platform.`);
  // Before the Go Herdr companion (#7485) the archive held one Go executable and a Cargo-built
  // companion; only an immutable historical snapshot still names one.
  const commands =
    go.commands === undefined ? ['./cmd/tmt'] : nonEmptyStrings(go.commands, `${label}.commands`);
  const extensionCommand =
    name === 'tmt-page' ? './cmd/tmt-colab' : `./cmd/tmt-${productOfComponent(name)}`;
  if (
    (name !== 'cli'
      ? commands.length !== 1 || commands[0] !== extensionCommand
      : !commands.includes('./cmd/tmt') ||
        commands.some((command) =>
          [
            './cmd/tmt-ops',
            './cmd/tmt-remote',
            './cmd/tmt-colab',
            './cmd/tmt-page',
            './cmd/tmt-digest',
          ].includes(command)
        )) ||
    commands.some((command) => !/^\.\/cmd\/[a-z-]+$/.test(command))
  )
    throw new Error(
      name !== 'cli'
        ? `${label}.commands must be ${extensionCommand}.`
        : `${label}.commands are ./cmd/<name> packages including ./cmd/tmt.`
    );
  if (go.cargoCompanions !== undefined && !historical)
    throw new Error(
      `${label}.cargoCompanions belongs only to historical snapshots; ship Go commands.`
    );
  return {
    platforms,
    files: nonEmptyStrings(go.files, `${label}.files`),
    commands,
    cargoCompanions:
      go.cargoCompanions === undefined
        ? []
        : nonEmptyStrings(go.cargoCompanions, `${label}.cargoCompanions`),
    closureOnly: nonEmptyStrings(go.closureOnly, `${label}.closureOnly`),
  };
}

/**
 * Parses and validates the component map. A malformed map throws, so the
 * selector job fails visibly instead of selecting the wrong work.
 * historical preserves activation fields from immutable source snapshots before later product retirement.
 */
export function parseComponentMap(text, { historical = false } = {}) {
  const map = JSON.parse(text);
  const components = Object.entries(map.components ?? {}).map(([name, component]) => ({
    name,
    package: component.package,
    go: parseGo(name, component.go, historical),
    skills: component.skills,
    release: component.release,
    releaseStatus: component.releaseStatus,
    bootstrapSha: component.bootstrapSha,
    initialVersion: component.initialVersion,
    requiresCliSha: component.requiresCliSha,
    uses: parseUses(name, component.uses, historical),
    messageProtocols: parseProtocols(name, component.messageProtocols),
    predecessor: component.predecessor,
    releaseConsumers:
      component.releaseConsumers === undefined
        ? []
        : nonEmptyStrings(component.releaseConsumers, `components.${name}.releaseConsumers`),
    owns: nonEmptyStrings(component.owns, `components.${name}.owns`),
    excludes: component.excludes ?? [],
    migrations:
      component.migrations === undefined
        ? []
        : nonEmptyStrings(component.migrations, `components.${name}.migrations`),
    selectedBy: (component.selectedBy ?? []).map((glob) => ({ glob, pattern: globToRegExp(glob) })),
    scopedChecks: parseScopedChecks(name, component.scopedChecks, historical),
    neverShippedPaths: parseNeverShipped(name, component.neverShippedPaths),
    generatedInputs: parseGenerated(name, component.generatedInputs),
  }));
  for (const component of components) {
    if (
      component.bootstrapSha !== undefined &&
      (typeof component.bootstrapSha !== 'string' || !/^[a-f0-9]{40}$/.test(component.bootstrapSha))
    )
      throw new Error(`Component ${component.name} bootstrapSha must be a commit SHA.`);
    if (
      component.requiresCliSha !== undefined &&
      (typeof component.requiresCliSha !== 'string' ||
        !/^[a-f0-9]{40}$/.test(component.requiresCliSha) ||
        !component.package)
    )
      throw new Error(
        `Component ${component.name} requiresCliSha must be a registration commit SHA for a package.`
      );
    if (component.initialVersion !== undefined) {
      const alpha = /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)-alpha\.(0|[1-9]\d*)$/.exec(
        component.initialVersion
      );
      if (
        !component.package ||
        !component.bootstrapSha ||
        !alpha ||
        alpha.slice(1).some((part) => !Number.isSafeInteger(Number(part))) ||
        Number(alpha[4]) >= Number.MAX_SAFE_INTEGER
      )
        throw new Error(
          `Component ${component.name} initialVersion needs a package, bootstrapSha and canonical bounded alpha version.`
        );
    }
    if (
      component.skills !== undefined &&
      (typeof component.skills !== 'boolean' || (component.skills && !component.package))
    )
      throw new Error(`Component ${component.name} skills must be boolean and needs a package.`);
    if (component.release !== undefined && typeof component.release !== 'boolean')
      throw new Error(`Component ${component.name} release must be boolean.`);
    if (
      component.releaseStatus !== undefined &&
      (component.release !== false || !['never', 'parked'].includes(component.releaseStatus))
    )
      throw new Error(`Invalid releaseStatus of ${component.name}.`);
    if (component.releaseStatus === 'never' && component.releaseConsumers.length)
      throw new Error(`Never-shipped component ${component.name} cannot have release consumers.`);
    for (const name of component.releaseConsumers) {
      const consumer = components.find((candidate) => candidate.name === name);
      if (component.release !== false || !consumer?.package || consumer.releaseStatus === 'never')
        throw new Error(`Invalid release consumer ${name} of ${component.name}.`);
    }
  }
  const productMap = { components };
  for (const component of components) {
    if (!historical && isComponentRetired(component.name) && component.release !== false)
      throw new Error(`Retired component ${component.name} must declare release: false.`);
    if (component.predecessor === undefined) continue;
    if (!component.package || typeof component.predecessor !== 'string' || !component.predecessor)
      throw new Error(`Component ${component.name} predecessor needs a package and product key.`);
    const product = productOfComponent(component.name);
    componentOfProduct(productMap, product);
    releasePolicy(component.predecessor);
    if (component.predecessor === product)
      throw new Error(`Component ${component.name} cannot be its own predecessor.`);
    if (!isProductRetired(component.predecessor)) {
      const predecessor = componentOfProduct(productMap, component.predecessor);
      if (!predecessor.package || predecessor.release === false)
        throw new Error(
          `Predecessor ${component.predecessor} must be a released or retired product.`
        );
    }
    const visited = new Set([product]);
    let predecessor = component.predecessor;
    while (predecessor !== undefined) {
      if (visited.has(predecessor)) throw new Error(`Predecessor cycle for ${component.name}.`);
      visited.add(predecessor);
      predecessor = predecessorOfProduct(productMap, predecessor);
    }
  }
  if (components.length === 0) throw new Error('The component map has no components.');
  const declarationMap = { components };
  const roots = [];
  for (const component of components) {
    if (
      (component.neverShippedPaths.length || component.generatedInputs.length) &&
      !component.package
    )
      throw new Error(`Component ${component.name} declarations need a Cargo package.`);
    for (const declaration of component.neverShippedPaths) {
      if (ownerOf(declaration.root, declarationMap) !== component.name)
        throw new Error(`Never-shipped root ${declaration.root} belongs to another component.`);
      for (const candidate of components) {
        for (const root of candidate.owns) {
          if (
            root !== '.' &&
            within(declaration.root, root) &&
            ownerOf(root, declarationMap) !== component.name
          )
            throw new Error(`Never-shipped root ${declaration.root} contains another component.`);
        }
      }
      if (roots.some((root) => within(root, declaration.root) || within(declaration.root, root)))
        throw new Error(`Overlapping never-shipped root ${declaration.root}.`);
      roots.push(declaration.root);
      const files = declaration.testOnlyReferences.map(({ file }) => file);
      if (
        new Set(files).size !== files.length ||
        files.some((file) => within(declaration.root, file))
      )
        throw new Error(`Invalid test-only references for ${declaration.root}.`);
    }
  }
  const queueIds = new Set();
  const queueRules = (map.queueRules ?? []).map((rule) => {
    if (typeof rule.id !== 'string' || queueIds.has(rule.id))
      throw new Error(`Queue rule id ${rule.id} is missing or repeated.`);
    queueIds.add(rule.id);
    if (!Array.isArray(rule.tests) || rule.tests.some((name) => !QUEUE_TESTS.includes(name)))
      throw new Error(`Queue rule ${rule.id} names unknown tests.`);
    const globs = nonEmptyStrings(rule.paths, `Queue rule ${rule.id} paths`);
    return {
      id: rule.id,
      why: reason(rule.why, `Queue rule ${rule.id}`),
      tests: rule.tests,
      globs,
      patterns: globs.map(globToRegExp),
    };
  });
  const ids = new Set();
  const rules = (map.rules ?? []).map((rule) => {
    if (typeof rule.id !== 'string' || ids.has(rule.id)) {
      throw new Error(`Rule id ${rule.id} is missing or repeated.`);
    }
    ids.add(rule.id);
    if (
      !Array.isArray(rule.consumers) ||
      rule.consumers.some((consumer) => !CONSUMERS.includes(consumer))
    ) {
      throw new Error(`Rule ${rule.id} names an unknown consumer.`);
    }
    if (typeof rule.why !== 'string' || rule.why === '')
      throw new Error(`Rule ${rule.id} needs a reason.`);
    const paths = nonEmptyStrings(rule.paths, `Rule ${rule.id} paths`);
    return {
      id: rule.id,
      why: rule.why,
      consumers: rule.consumers,
      globs: paths,
      patterns: paths.map(globToRegExp),
    };
  });
  return {
    components,
    rules,
    queueRules,
    digest: createHash('sha256').update(text).digest('hex').slice(0, 12),
  };
}

let defaultMap;
/** The checked-in component map, parsed once. */
export function componentMap() {
  defaultMap ??= parseComponentMap(readFileSync(COMPONENT_MAP, 'utf8'));
  return defaultMap;
}

const within = (root, path) => root === '.' || path === root || path.startsWith(`${root}/`);

const inCargoClosure = (workspace, name, path) =>
  workspace.closure(name, ['normal', 'build']).some((crate) => within(crate.dir, path));

/**
 * Released roots plus the build closure; CI selection remains independent. A Cargo-built
 * component adds its package's normal/build workspace closure. A Go-built one (`go`) owns a
 * path under a `closureOnly` root only through the Go closure of its shipped commands, its build
 * inputs or, in a historical snapshot, a shipped Cargo companion's closure (#6938). Without a
 * workspace only the owned roots count.
 */
export function releasedComponentsForPath(path, map = componentMap(), workspace, only) {
  return map.components.filter((component) => {
    if (only && component.name !== only) return false;
    if (!component.package || component.release === false) return false;
    const owned =
      component.owns.some((root) => within(root, path)) &&
      !component.excludes.some((root) => within(root, path));
    if (!workspace) return owned;
    if (!component.go) return owned || inCargoClosure(workspace, component.package, path);
    const closure = workspace.goSources?.[component.name];
    if (!closure) throw new Error(`Missing the Go tmt closure of ${component.name}.`);
    return (
      (owned && !component.go.closureOnly.some((root) => within(root, path))) ||
      component.go.files.includes(path) ||
      goTmtSourcesInclude(closure, path) ||
      component.go.cargoCompanions.some((name) => inCargoClosure(workspace, name, path))
    );
  });
}

/** Names of released components a path changes: owned or closure roots plus declared private-leaf consumers. */
export function releasedComponentNamesOfPath(path, map, workspace, only) {
  const names = new Set(
    releasedComponentsForPath(path, map, workspace, only).map((component) => component.name)
  );
  const owner = map.components.find((component) => component.name === ownerOf(path, map));
  for (const consumer of owner?.releaseConsumers ?? []) names.add(consumer);
  return names;
}

/**
 * Whether a component is released: `release: false` keeps it out of automatic cuts and
 * publication. An unknown component is an error.
 */
export function isReleased(map, name) {
  const component = map.components.find((candidate) => candidate.name === name);
  if (!component) throw new Error(`Unknown component ${name}.`);
  return component.release !== false;
}

/** A `selectedBy` glob wins; otherwise the longest `owns` root the path is not excluded from. */
export function ownerOf(path, map = componentMap()) {
  const selected = map.components.find((component) =>
    component.selectedBy.some(({ pattern }) => pattern.test(path))
  );
  if (selected) return selected.name;
  let owner;
  let length = -1;
  for (const component of map.components) {
    if (component.excludes.some((root) => within(root, path))) continue;
    for (const root of component.owns) {
      if (within(root, path) && root.length > length) {
        owner = component.name;
        length = root.length;
      }
    }
  }
  return owner ?? 'unowned';
}

/**
 * What each changed path selects and why, for the run summary. The first
 * matching rule of the component map decides native work; unknown inputs keep
 * full native verification.
 */
export function explainCiSelection(paths, map = componentMap()) {
  return paths.map((path) => {
    const rule = map.rules.find(({ patterns }) => patterns.some((pattern) => pattern.test(path)));
    return {
      path,
      owner: ownerOf(path, map),
      rule: rule?.id ?? 'unmapped',
      why: rule?.why ?? 'Unmapped input retains full native verification.',
      native: rule ? rule.consumers.includes('native') : true,
      ...(rule?.consumers.includes(TOOLING_SCOPE) && { tooling: true }),
    };
  });
}

/** Deletions select their owner; an empty diff retains full native work only. */
export function selectCiAreas(paths, map = componentMap()) {
  if (paths.length === 0) return { native: true };
  const rows = explainCiSelection(paths, map);
  return {
    native: rows.some((row) => row.native),
  };
}

/** Changes to dependency inventories and notice-generation inputs require release notices. */
export function selectNativeNotices(paths) {
  const inputs = new Set([
    'go/go.mod',
    'go/go.sum',
    'go/scripts/go-native-artifact.sh',
    'go/cmd/tmt-driver-herdr/VERSION',
    'typescript/scripts/bundled-license-policy.toml',
    'dist-workspace.toml',
    '.github/components.json',
    '.github/workflows/ci.yml',
    'scripts/build-native-artifact.sh',
    'scripts/native-cargo.sh',
    'typescript/scripts/verify-native-notices.mjs',
    'typescript/scripts/native-artifact-policy.mjs',
    'typescript/scripts/native-release-policy.mjs',
    'typescript/scripts/packed-command.mjs',
    'typescript/scripts/ci-scope.mjs',
  ]);
  return paths.length === 0 || paths.some((path) => inputs.has(path));
}

// Keep the advisory harness narrower than required native CI. Ownership comes
// from the component map; these are its concrete browser/model/vector inputs.
const COLAB_HARNESS_ROOTS = [
  'extensions/tmt-colab/typescript/colab-client',
  'extensions/tmt-colab/contracts/vectors',
];

const COLAB_HARNESS_INPUTS = new Set([
  'go/go.mod',
  'go/go.sum',
  '.github/workflows/page-browser.yml',
  'typescript/pnpm-lock.yaml',
]);

/** Empty/unknown diffs do not select advisory work; weekly/manual runs cover shared drift. */
export function selectColabHarness(paths, map = componentMap()) {
  return paths.some((path) => {
    const owner = ownerOf(path, map);
    return (
      COLAB_HARNESS_INPUTS.has(path) ||
      within('go/internal/colabmodel', path) ||
      ((owner === 'colab-client' || owner === 'tmt-page') &&
        COLAB_HARNESS_ROOTS.some((root) => within(root, path)))
    );
  });
}

// The app component suite renders the app in Chromium against its own dev server, so it
// reads the app, the client and design system it imports, and the lockfile; it needs no
// Rust. Native-fixture specs skip there; the PR-selected native served job owns that proof.
// Keep the selector's lockfile reader here. The native verification image
// copies this module for its Node-only component policy consumers.
const PNPM_LOCKFILE = 'typescript/pnpm-lock.yaml';
const COLAB_APP = '../extensions/tmt-colab/typescript/app';
const INSTALL_EDGES = ['dependencies', 'devDependencies', 'optionalDependencies'];
const PACKAGE_NAME = /^(?:@[\w.-]+\/)?[\w.-]+$/;
const PACKAGE_ID = /^(?:@[\w.-]+\/)?[\w.-]+@\d+\.\d+\.\d+[\w.+-]*(?:\(|$)/;

// The selector runs before the workspace install. Psych is part of the runner's
// Ruby standard library. Read its syntax tree without evaluating YAML objects
// or coercing scalar types. Preserve plain vs quoted scalars in the comparison.
const PARSE_LOCKFILES = `
def read_node(node)
  raise 'unsupported YAML' if (node.respond_to?(:anchor) && node.anchor) ||
    (node.respond_to?(:tag) && node.tag)
  case node
  when Psych::Nodes::Mapping
    node.children.each_slice(2).each_with_object({}) do |(key, value), result|
      name, plain = read_node(key)
      if !name.is_a?(String) || name == '<<' || result.key?(name) ||
          (plain && name.match?(/\\A(?:true|false|null|~|[+-]?\\d[\\d_.+-]*)\\z/i))
        raise 'unsupported or duplicate key'
      end
      result[name] = read_node(value)
    end
  when Psych::Nodes::Scalar
    [node.value, node.plain]
  when Psych::Nodes::Sequence
    node.children.map { |child| read_node(child) }
  else
    raise 'unsupported YAML node'
  end
end
locks = JSON.parse(STDIN.read).map do |text|
  stream = Psych.parse_stream(text)
  raise 'expected one YAML document' unless stream.children.length == 1
  document = stream.children.fetch(0)
  raise 'unsupported YAML document directives' unless document.version.empty? && document.tag_directives.empty?
  read_node(document.children.fetch(0))
end
puts JSON.generate(locks)
`;

function lockMapping(value) {
  if (!record(value)) {
    throw new Error('Expected a lockfile mapping.');
  }
  return value;
}

function entry(table, key) {
  if (!Object.hasOwn(table, key)) throw new Error('Unresolved lockfile reference.');
  return lockMapping(table[key]);
}

function dependencyEdges(node) {
  return INSTALL_EDGES.flatMap((group) =>
    Object.hasOwn(node, group) ? Object.entries(lockMapping(node[group])) : []
  );
}

function scalar(value) {
  if (!Array.isArray(value) || typeof value[0] !== 'string' || typeof value[1] !== 'boolean') {
    throw new Error('Expected a lockfile scalar.');
  }
  return value[0];
}

function appClosure(lock) {
  const { importers, packages, snapshots, ...global } = lockMapping(lock);
  if (scalar(global.lockfileVersion) !== '9.0') throw new Error('Unsupported lockfile version.');
  const imports = lockMapping(importers);
  const metadata = lockMapping(packages);
  const resolved = lockMapping(snapshots);
  const closure = { global, importers: new Map(), packages: new Map(), snapshots: new Map() };

  function visitPeer(binding) {
    if (Object.hasOwn(resolved, binding)) {
      visitSnapshot(binding);
      return;
    }
    // pnpm also emits a base peer ID inside a nested context without a
    // separate base snapshot. Keep every possible resolved variant in that case.
    const variants = Object.keys(resolved).filter((key) => key.startsWith(`${binding}(`));
    if (variants.length === 0) throw new Error('Unresolved peer binding.');
    for (const variant of variants) visitSnapshot(variant);
  }

  function visitSnapshot(key) {
    if (closure.snapshots.has(key)) return;
    if (!PACKAGE_ID.test(key)) throw new Error('Unsupported package identifier.');
    const node = entry(resolved, key);
    closure.snapshots.set(key, node);
    const base = key.split('(', 1)[0];
    closure.packages.set(base, entry(metadata, base));
    for (const [name, version] of dependencyEdges(node)) visitDependency(name, scalar(version));

    // pnpm can encode transitive peer bindings in snapshot IDs without listing
    // them as dependency edges of that snapshot. Retain those exact variants too.
    const opens = [];
    for (let index = base.length; index < key.length; index += 1) {
      if (key[index] === '(') opens.push(index);
      if (key[index] !== ')') continue;
      const open = opens.pop();
      if (open === undefined) throw new Error('Invalid peer binding.');
      const binding = key.slice(open + 1, index);
      if (!/^patch_hash=[a-f\d]+$/.test(binding)) visitPeer(binding);
    }
    if (opens.length !== 0) throw new Error('Invalid peer binding.');
  }

  function visitDependency(name, version, importer) {
    if (!PACKAGE_NAME.test(name) || typeof version !== 'string') {
      throw new Error('Invalid lockfile dependency.');
    }
    if (importer && /^link:\.{1,2}\//.test(version)) {
      visitImporter(posix.join(importer, version.slice('link:'.length)));
      return;
    }
    // An npm alias stores its resolved name in the reference.
    visitSnapshot(PACKAGE_ID.test(version) ? version : `${name}@${version}`);
  }

  function visitImporter(name) {
    if (closure.importers.has(name)) return;
    const node = entry(imports, name);
    closure.importers.set(name, node);
    for (const [dep, ref] of dependencyEdges(node)) {
      visitDependency(dep, scalar(lockMapping(ref).version), name);
    }
  }

  visitImporter(COLAB_APP);
  return closure;
}

function lockfileDiagnosticExcerpt(value) {
  const line = stripVTControlCharacters(String(value))
    .replace(/[\p{Cc}\p{Cf}\p{Zl}\p{Zp}\s]+/gu, ' ')
    .trim();
  return (line.length > 240 ? `${line.slice(0, 237)}...` : line).replace(
    /[&<>`:#\[\]()*_~\\]/g,
    (char) => `&#${char.charCodeAt(0)};`
  );
}

function parseColabLockfiles(texts) {
  return spawnSync('ruby', ['-rpsych', '-rjson', '-e', PARSE_LOCKFILES], {
    input: JSON.stringify(texts),
    encoding: 'utf8',
    timeout: 5_000,
    killSignal: 'SIGKILL',
    maxBuffer: 8 * 1024 * 1024,
  });
}

function compareColabAppLockfiles(texts, reportFallback, parse = parseColabLockfiles) {
  const fallback = (reason) => {
    reportFallback(reason);
    return true;
  };
  if (texts.length < 2 || texts.some((text) => !text || text.length > 2 * 1024 * 1024))
    return fallback('Lockfile input count or size is outside the comparison bounds.');

  const started = performance.now();
  let parsed;
  try {
    parsed = parse(texts);
  } catch (error) {
    return fallback(`Ruby parser threw: ${lockfileDiagnosticExcerpt(error?.message ?? error)}`);
  }
  if (parsed.status !== 0 || parsed.error || parsed.stderr) {
    const elapsed = Math.round(performance.now() - started);
    const status = `status ${parsed.status ?? 'none'}, signal ${parsed.signal ?? 'none'}`;
    const failure =
      parsed.error?.code === 'ETIMEDOUT'
        ? 'Ruby parser timed out (ETIMEDOUT)'
        : parsed.error
          ? `Ruby parser spawn error ${lockfileDiagnosticExcerpt(parsed.error.code ?? 'unknown')}`
          : parsed.status !== 0
            ? 'Ruby parser did not exit successfully'
            : 'Ruby parser wrote stderr';
    const excerpt = parsed.stderr ? `; stderr: ${lockfileDiagnosticExcerpt(parsed.stderr)}` : '';
    return fallback(`${failure} after ${elapsed} ms (${status})${excerpt}.`);
  }
  try {
    const locks = JSON.parse(parsed.stdout);
    if (!Array.isArray(locks) || locks.length !== texts.length)
      throw new Error('Ruby parser returned an unexpected lockfile count.');
    const closures = locks.map(appClosure);
    return closures.slice(1).some((current) => !isDeepStrictEqual(closures[0], current));
  } catch (error) {
    return fallback(
      `Lockfile parse or closure failed: ${lockfileDiagnosticExcerpt(error?.message ?? error)}`
    );
  }
}

/** A skip requires positive evidence that all supplied lockfiles resolve the same app closure. */
export function colabAppLockfilesDiffer(...texts) {
  return compareColabAppLockfiles(texts, () => {});
}

const COLAB_APP_OWNERS = new Set(['colab-app', 'colab-client', 'browser-ui', 'remote-client']);

const COLAB_APP_ROOTS = [
  'extensions/tmt-colab/typescript/app',
  'extensions/tmt-colab/typescript/colab-client',
  'design/browser-ui',
  // The files of remote-client the Pages bundle compiles (#7354): `registered-doors` and what it
  // imports, kept in step by ci-scope.test.ts. The rest of remote-client is Remote's own page.
  'extensions/tmt-remote/typescript/remote-client/src/registered-doors.ts',
  'extensions/tmt-remote/typescript/remote-client/src/browser-store.ts',
  'extensions/tmt-remote/typescript/remote-client/src/registry-catalog.ts',
];

const COLAB_APP_INPUTS = new Set([
  // Go sources read by the app build and browser verification.
  'go/internal/adapters/colab/serve/assets.go',
  'go/internal/adapters/colab/pagecheck/catalog.json',
  'go/internal/clistyle/theme.go',
  'go/internal/colabcmd/settings.go',
  'extensions/tmt-colab/scripts/page-ui-names.json',
  '.github/actions/apt-install/cached/action.yml',
  '.github/actions/install-chromium-deps/action.yml',
  '.github/workflows/page-browser.yml',
]);
// Standalone TUI docs tests use their own Playwright entry. The embedded Design
// route still consumes the catalog, oracle, styles and other docs sources.
const STANDALONE_TUI_DOCS = new Set([
  'design/browser-ui/docs/tui/README.md',
  'design/browser-ui/docs/tui/browser.spec.ts',
  'design/browser-ui/docs/tui/playwright.config.ts',
]);
const PNPM_RESOLUTION_INPUTS = new Set([
  '.npmrc',
  '.pnpmfile.cjs',
  'typescript/.npmrc',
  'typescript/.pnpmfile.cjs',
  'typescript/pnpm-workspace.yaml',
]);

function isColabAppSource(path, map) {
  return (
    COLAB_APP_OWNERS.has(ownerOf(path, map)) && COLAB_APP_ROOTS.some((root) => within(root, path))
  );
}

function isColabAppInput(path, map) {
  return COLAB_APP_INPUTS.has(path) || isColabAppSource(path, map);
}

/** Empty/unknown diffs do not select advisory work; weekly/manual runs cover shared drift. */
export function selectColabApp(paths, map = componentMap(), lockfileAffectsApp = () => true) {
  return (
    paths.some(
      (path) =>
        path !== COLAB_APP_README && !STANDALONE_TUI_DOCS.has(path) && isColabAppInput(path, map)
    ) ||
    (paths.includes(PNPM_LOCKFILE) &&
      (paths.some((path) => PNPM_RESOLUTION_INPUTS.has(path)) || lockfileAffectsApp()))
  );
}

const COLAB_SERVED_INPUTS = new Set([
  '.github/workflows/page-browser.yml',
  'extensions/tmt-colab/typescript/app/package.json',
  'extensions/tmt-colab/typescript/app/vite.config.ts',
  'go/scripts/build-colab.sh',
  'go/cmd/tmt-colab/main.go',
  'go/internal/colabcmd/serve.go',
  'extensions/tmt-colab/typescript/app/public/reader.html',
  'extensions/tmt-colab/typescript/app/src/reader-link.ts',
  'extensions/tmt-colab/typescript/app/src/reader-main.tsx',
  'extensions/tmt-colab/typescript/app/src/reader.ts',
  'extensions/tmt-colab/typescript/app/e2e/served.spec.ts',
]);

/** Empty/unknown diffs do not select advisory work; weekly/manual runs cover shared drift. */
export function selectColabServed(paths, selectApp = () => selectColabApp(paths)) {
  return (
    paths.some(
      (path) =>
        COLAB_SERVED_INPUTS.has(path) ||
        (within('go/internal/adapters/colab/serve', path) &&
          path.endsWith('.go') &&
          !path.endsWith('_test.go'))
    ) || selectApp()
  );
}

// Real-binary acceptance drives the shipped Go tmt, tmt-remote and tmt-page behind a served page
// (#6938 CI step 1). Until Connect replaces it, a PR selects it for anything those executables
// are built from or a served page loads; it skips only paths that cannot reach a served page.
// Shared and unknown inputs fail safe: they select the whole Pages browser suite.
// The pnpm lockfile keeps its closure comparison for the component suite (selectColabApp), which
// skips only on positive evidence; it always selects acceptance.
const COLAB_FULL_INPUTS = new Set(['typescript/package.json', 'go/go.mod', 'go/go.sum']);
// Served-page sources and the executables' own trees; the browser add-on ships separately.
const COLAB_ACCEPTANCE_ROOTS = [
  'extensions/tmt-colab',
  'extensions/tmt-remote',
  'extensions/tmt-digest',
  'design/browser-ui',
  'design/tokens',
  // Include archive and browser policy changes alongside the Go command closure.
  'go/scripts/archive/NATIVE-INSTALL.md',
  'go/test/fixtures/provider-script-fixture',
  'go/test/fixtures/internal/launchopts',
  'go/VERSION',
  'go/internal/colabcmd/VERSION',
  'go/scripts/build-cli.sh',
  'go/scripts/build-colab.sh',
  PNPM_LOCKFILE,
  'typescript/pnpm-workspace.yaml',
];
// The component map rule for Pages documents that no served page or executable reads.
const COLAB_DOCS_RULE = 'colab-qa-docs';
const COLAB_ACCEPTANCE_EXCLUDES = ['extensions/tmt-remote/typescript/browser-addon'];
// Prose inside those roots that no executable embeds and no served page or acceptance spec reads:
// extension contracts and two Design leaf documents. Skills stay selected: the binary embeds them.
const COLAB_ACCEPTANCE_PROSE = [
  /^extensions\/tmt-(?:colab|digest|remote)\/contracts\/[^/]+\.md$/,
  /^design\/browser-ui\/(?:docs\/tui\/)?README\.md$/,
  /^extensions\/tmt-colab\/typescript\/app\/README\.md$/,
];

// Prose beside the app that no build, page or spec reads.
const COLAB_APP_README = 'extensions/tmt-colab/typescript/app/README.md';
// Every built page reads it, so it selects what an app source does and not the client harness.
const COLAB_RUNTIME_PIN = 'extensions/tmt-colab/typescript/app/runtime-pin.json';

// Shared CI and tooling trees (#8028). Here a path selects the whole suite only when a Pages job
// reads it (colabSharedInputs); the rest of these trees is CI, release and native tooling that
// no Pages job reads, so it no longer selects every Pages browser job.
const COLAB_DERIVED_ROOTS = [
  '.github',
  'contracts',
  'scripts',
  'typescript/scripts',
  'typescript/test',
];
const COLAB_WORKFLOW = '.github/workflows/page-browser.yml';
// Jobs that run no browser check: the selector, whose result ci-scope.test.ts proves, and the one
// that asks for the runner queue (runner-queue.test.ts).
const COLAB_SELECTOR_JOBS = new Set(['give-way', 'changes']);
// Pages sources whose relative reads outside their extension are shared inputs (served.spec.ts
// imports typescript/test/support/executable-fixture.mjs, for example).
const COLAB_SOURCE_ROOTS = [
  'extensions/tmt-colab/typescript/app',
  'extensions/tmt-colab/typescript/colab-client',
];
const SOURCE_FILE = /\.(?:[cm]?[jt]sx?|mts)$/;
const SKIPPED_DIRS = new Set(['node_modules', 'dist', 'test-results', 'playwright-report']);
const LOCAL_USES =
  /^\s*(?:- )?uses: \.\/(\.github\/(?:actions(?:\/[\w.-]+)+|workflows\/[\w.-]+\.ya?ml))\s*$/gm;
const SCRIPT_PATH =
  /(?:\$GITHUB_WORKSPACE\/|\$\{\{ github\.workspace \}\}\/)?((?:[\w.-]+\/)*[\w.-]+\.(?:mjs|cjs|js|sh|py))\b/g;
const WORKING_DIRECTORY = /^\s*working-directory: (\S+)\s*$/gm;
const RELATIVE_SPECIFIER = /['"`]((?:\.\.?\/)+[^'"`\s$]+)['"`]/g;

/** The jobs of a workflow by id, so the selector job can be left out. */
function workflowJobs(text) {
  const body = text.split(/^jobs:\s*$/m)[1];
  if (body === undefined) throw new Error('Workflow has no jobs.');
  return body.split(/^(?=  [\w-]+:\s*$)/m).flatMap((chunk) => {
    const id = chunk.match(/^  ([\w-]+):/)?.[1];
    return id ? [[id, chunk]] : [];
  });
}

/**
 * The repository files the Pages browser jobs read besides their own trees: page-browser.yml,
 * the local actions and workflows it uses (transitively), the scripts its steps and actions run,
 * the relative imports of those scripts, and what Pages sources read outside their extension.
 * Each entry is a file, or an action directory that counts as a whole.
 */
export function colabSharedInputs(root = fileURLToPath(new URL('../../', import.meta.url))) {
  const absolute = (path) => resolve(root, path);
  const isFile = (path) => existsSync(absolute(path)) && statSync(absolute(path)).isFile();
  const read = (path) => readFileSync(absolute(path), 'utf8');
  const inputs = new Set();
  const scripts = [];
  const addScript = (path) => {
    if (inputs.has(path)) return;
    inputs.add(path);
    if (/\.[cm]?[jt]sx?$/.test(path)) scripts.push(path);
  };

  const definitions = [COLAB_WORKFLOW];
  inputs.add(COLAB_WORKFLOW);
  for (let index = 0; index < definitions.length; index += 1) {
    const file = definitions[index];
    let text = read(file);
    if (file === COLAB_WORKFLOW)
      text = workflowJobs(text)
        .filter(([id]) => !COLAB_SELECTOR_JOBS.has(id))
        .map(([, chunk]) => chunk)
        .join('');
    for (const [, used] of text.matchAll(LOCAL_USES)) {
      const definition = used.startsWith('.github/actions/') ? `${used}/action.yml` : used;
      if (!isFile(definition)) throw new Error(`${file} uses missing ${used}.`);
      if (inputs.has(used)) continue;
      inputs.add(used);
      definitions.push(definition);
    }
    // A script path counts where it names a file from the workspace or a step's working directory.
    const directories = ['.', ...[...text.matchAll(WORKING_DIRECTORY)].map(([, dir]) => dir)];
    for (const [, path] of text.matchAll(SCRIPT_PATH))
      for (const directory of directories) {
        const candidate = posix.normalize(posix.join(directory, path));
        if (isFile(candidate)) addScript(candidate);
      }
  }

  const sources = [];
  const visit = (dir) => {
    for (const entry of readdirSync(absolute(dir), { withFileTypes: true })) {
      const path = `${dir}/${entry.name}`;
      if (entry.isDirectory()) {
        if (!SKIPPED_DIRS.has(entry.name)) visit(path);
      } else if (SOURCE_FILE.test(entry.name)) sources.push(path);
    }
  };
  for (const dir of COLAB_SOURCE_ROOTS) visit(dir);
  const reads = (file) =>
    [...read(file).matchAll(RELATIVE_SPECIFIER)]
      .map(([, specifier]) => posix.normalize(posix.join(posix.dirname(file), specifier)))
      .filter(isFile);
  for (const file of sources)
    for (const path of reads(file)) if (!within('extensions/tmt-colab', path)) addScript(path);
  for (let index = 0; index < scripts.length; index += 1)
    for (const path of reads(scripts[index])) addScript(path);
  return inputs;
}

let defaultColabInputs;
function defaultColabSharedInputs() {
  if (defaultColabInputs === undefined) {
    try {
      defaultColabInputs = colabSharedInputs();
    } catch {
      defaultColabInputs = null;
    }
  }
  return defaultColabInputs;
}

/**
 * Whether a path is a shared or unknown input that selects the whole Pages browser suite.
 * `inputs` is colabSharedInputs(); when it could not be read (null), the derived trees fail safe.
 */
export function selectsColabFull(path, map = componentMap(), inputs = defaultColabSharedInputs()) {
  if (COLAB_FULL_INPUTS.has(path) || [...(inputs ?? [])].some((input) => within(input, path)))
    return true;
  if (path === COLAB_APP_README || path === COLAB_RUNTIME_PIN) return false;
  if (COLAB_DERIVED_ROOTS.some((root) => within(root, path))) return !inputs;
  // go/ has no component rule; its files are classified by the Go build closure below. The pnpm
  // lockfile and workspace keep their own closure comparison (selectColabApp).
  if (within('go', path) || path === PNPM_LOCKFILE || path === 'typescript/pnpm-workspace.yaml')
    return false;
  // Other extensions' trees select acceptance by root; only Pages’ own unknown files select all.
  if (
    !within('extensions/tmt-colab', path) &&
    COLAB_ACCEPTANCE_ROOTS.some((root) => within(root, path))
  )
    return false;
  return !map.rules.some(({ patterns }) => patterns.some((pattern) => pattern.test(path)));
}

// A Core-only PR runs one acceptance smoke group instead of all eight (#8829, terms on #7584): its
// Go files are outside the Pages, Remote and Digest trees and shared storage (`digest` files inside
// Core are Core's own digest mode). This allowlist is the definition, so a new directory runs all
// eight until it is added.
export const COLAB_CORE_ONLY_GO = [
  ...['release-index-keys', 'release-version', 'tmt', 'tmt-driver-herdr', 'tmt-ops'].map(
    (name) => `go/cmd/${name}`
  ),
  ...[
    'cli',
    'clistyle',
    'core',
    'driverprotocol',
    'flavor',
    'home',
    'hostgrammar',
    'invoke',
    'jobcalendar',
    'ops',
    'output',
    'ports',
    'ptyprotocol',
    'squadrole',
    'sys',
    'tui',
    'tuicomponents',
    'vt100',
  ].map((name) => `go/internal/${name}`),
  ...[
    'api',
    'channel',
    'check',
    'config',
    'delivery',
    'drivers',
    'extcmd',
    'exthooks',
    'herdr',
    'host',
    'install',
    'interrupt',
    'jsondocument',
    'mcp',
    'orchestration',
    'process',
    'profile',
    'pty',
    'release',
    'rex',
    'runtime',
    'skills',
    'tick',
    'tmux',
    'verifiedstop',
    'workspace',
  ].map((name) => `go/internal/adapters/${name}`),
];
// Trees of those three extensions, shared pages and the Pages jobs' own definitions: one changed
// path there runs all eight, whatever else the PR holds.
const COLAB_SMOKE_BARRED = [
  'design',
  'extensions/tmt-colab',
  'extensions/tmt-remote',
  'extensions/tmt-digest',
  '.github/actions',
  COLAB_WORKFLOW,
];

/** A Go file in one of Core's own directories. */
export function isColabCoreOnlyGo(path) {
  return path.endsWith('.go') && COLAB_CORE_ONLY_GO.some((root) => within(root, path));
}

/**
 * Whether the diff is clearly Core-only: it holds a Core Go file, and every other path is one too or
 * could not have selected acceptance on its own and is outside the barred trees.
 */
export function selectColabSmoke(paths, map = componentMap(), tmtSources = () => null) {
  return (
    paths.some(isColabCoreOnlyGo) &&
    paths.every(
      (path) =>
        isColabCoreOnlyGo(path) ||
        (!COLAB_SMOKE_BARRED.some((root) => within(root, path)) &&
          !selectColabAcceptance([path], map, tmtSources))
    )
  );
}

// Component specs by import graph (#8089). A spec, test helper, acceptance or stress file, or skill
// text reaches a component spec only when that spec's graph loads it, so a change to one selects
// just those specs. Every other Pages input still selects the whole suite.
const COLAB_APP_DIR = 'extensions/tmt-colab/typescript/app';
const COLAB_SPEC_DIR = `${COLAB_APP_DIR}/e2e`;
const COLAB_SPEC_TREES = [
  ...['e2e', 'test', 'acceptance', 'stress'].map((dir) => `${COLAB_APP_DIR}/${dir}`),
  'extensions/tmt-colab/guides',
  'extensions/tmt-colab/skills',
  // A vector the app imports is in the shared graph, so it still runs every spec.
  'extensions/tmt-colab/contracts/vectors',
];
// What the component preview build and its runner load for every spec.
const COLAB_SPEC_SHARED_ENTRIES = [
  'index.html',
  'component-preview.ts',
  'playwright.config.ts',
  'vite.config.ts',
].map((file) => `${COLAB_APP_DIR}/${file}`);
// Opening `/` boots the whole app, so an app source change runs every spec. The exception draws
// only the document renderer and the design-system docs. Its second list is what it builds itself.
const COLAB_SOURCE_SCOPED_SPECS = new Map([['design-scenes.spec.ts', ['src/runtime']]]);
// Inputs those specs also guard that no import shows: the renderer pages, their generators, the
// runtime pin, the build configuration and the design systems. A change always runs the spec.
const COLAB_GUARDED_INPUTS = new Map([
  [
    'design-scenes.spec.ts',
    [
      `${COLAB_APP_DIR}/public`,
      `${COLAB_APP_DIR}/runtime-pin.json`,
      `${COLAB_APP_DIR}/vite.config.ts`,
      'extensions/tmt-colab/scripts',
      'design/systems',
    ],
  ],
]);
/** The specs the native served job runs; page-browser.yml names the same two. */
const COLAB_SERVED_SPECS = ['served.spec.ts', 'spa-links.spec.ts'];
// Any quoted path. A template keeps its fixed directory, so `refs/${name}.md` depends on `refs`.
const QUOTED_PATH = /(['"`])((?:\.{1,2}\/|\/)?[\w@.-]+(?:\/[\w@.-]+)*\/?)(\$\{|\1)/g;
const GRAPH_SOURCE = /\.(?:[cm]?[jt]sx?|css|html)$/;

/**
 * Which files of the app each component spec loads: `specs` maps a spec file name to the files and
 * directories its graph reaches, and `shared` is what every spec loads through the preview build.
 * `sources` is the same for the specs whose app sources are scoped.
 */
export function colabSpecGraph(root = fileURLToPath(new URL('../../', import.meta.url))) {
  const kind = new Map();
  const kindOf = (path) => {
    if (!kind.has(path)) {
      const absolute = resolve(root, path);
      const stat = existsSync(absolute) ? statSync(absolute) : undefined;
      kind.set(path, stat?.isFile() ? 'file' : stat?.isDirectory() ? 'directory' : undefined);
    }
    return kind.get(path);
  };
  const edges = new Map();
  const edgesOf = (file) => {
    if (edges.has(file)) return edges.get(file);
    const found = new Set();
    edges.set(file, found);
    if (!GRAPH_SOURCE.test(file)) return found;
    for (const [, , literal, end] of readFileSync(resolve(root, file), 'utf8').matchAll(
      QUOTED_PATH
    )) {
      const fixed = end === '${' ? literal.slice(0, literal.lastIndexOf('/') + 1) : literal;
      // A bare word is not a path; a directory is one only when written with its slash.
      if (!/[./]/.test(fixed) || fixed === '/') continue;
      // The preview serves `/src/x.ts` from the app, and a spec's process runs there too.
      const bases = fixed.startsWith('/') ? [COLAB_APP_DIR] : [posix.dirname(file), COLAB_APP_DIR];
      for (const base of bases) {
        const path = posix.join(base, fixed).replace(/\/$/, '');
        const target = [path, ...['.ts', '.tsx'].map((to) => path.replace(/\.js$/, to))].find(
          kindOf
        );
        if (!target || target.startsWith('..')) continue;
        // A computed name (`/test/${name}.tsx`) can load anything in its directory. Otherwise a
        // directory holding a whole spec tree is a root or the preview build's entry listing.
        const named =
          fixed.endsWith('/') &&
          !COLAB_SPEC_TREES.some(
            (tree) => within(target, tree) && !(end === '${' && target === tree)
          );
        if (kindOf(target) === 'file' || named) found.add(target);
      }
    }
    return found;
  };
  const reach = (entries) => {
    const seen = new Set(entries);
    for (const path of seen)
      if (kindOf(path) === 'file') for (const next of edgesOf(path)) seen.add(next);
    return seen;
  };
  const filesUnder = (dir) =>
    readdirSync(resolve(root, dir), { withFileTypes: true }).flatMap((entry) =>
      entry.isDirectory() ? filesUnder(`${dir}/${entry.name}`) : [`${dir}/${entry.name}`]
    );
  const specs = new Map(
    readdirSync(resolve(root, COLAB_SPEC_DIR))
      .filter((name) => name.endsWith('.spec.ts'))
      .sort()
      .map((name) => [name, reach([`${COLAB_SPEC_DIR}/${name}`])])
  );
  if (specs.size === 0) throw new Error('No Pages component specs found.');
  // What the acceptance suite and its harness load. A test/ helper only they reach stays unexplained.
  const acceptance = reach(filesUnder(`${COLAB_APP_DIR}/acceptance`));
  const sources = new Map();
  for (const [name, dirs] of COLAB_SOURCE_SCOPED_SPECS) {
    if (!specs.has(name)) throw new Error(`Source-scoped spec ${name} is missing.`);
    const built = dirs.flatMap((dir) => filesUnder(`${COLAB_APP_DIR}/${dir}`));
    sources.set(name, reach([...specs.get(name), ...built]));
  }
  const shared = reach(COLAB_SPEC_SHARED_ENTRIES);
  return { specs, sources, shared, acceptance, exists: kindOf };
}

let defaultSpecGraph;
function defaultColabSpecGraph() {
  if (defaultSpecGraph === undefined) {
    try {
      defaultSpecGraph = colabSpecGraph();
    } catch {
      defaultSpecGraph = null;
    }
  }
  return defaultSpecGraph;
}

/**
 * The component specs a path inside the spec trees can affect, or null when the path is outside
 * them, every spec loads it, or nothing shows which spec does (fail safe: the whole suite).
 */
export function colabSpecsForPath(path, graph = defaultColabSpecGraph()) {
  if (!graph || !COLAB_SPEC_TREES.some((root) => within(root, path))) return null;
  const isTest = /\.(?:spec|test)\.tsx?$/.test(path);
  if (!isTest && !graph.exists(path)) return null;
  const specsWhere = (matches) =>
    [...graph.specs].filter(([, files]) => [...files].some(matches)).map(([name]) => name);
  const names = (file) => within(file, path) && !COLAB_SPEC_TREES.includes(file);
  if (!isTest && [...graph.shared].some(names)) return null;
  const specs = specsWhere(names);
  if (isTest) return specs;
  // A computed name may load anything in its tree: those specs run too, but explain nothing alone.
  if (specs.length > 0) return specsWhere((file) => within(file, path));
  // A test/ helper nothing loads cannot change a browser run. An e2e file no spec names, or a
  // test/ helper only the acceptance suite loads, stays unexplained.
  if (within(`${COLAB_APP_DIR}/test`, path)) return [...graph.acceptance].some(names) ? null : [];
  return within(COLAB_SPEC_DIR, path) ? null : [];
}

/**
 * Splits a diff for the Pages browser jobs. `specs` are the component specs its spec-tree changes
 * reach or that guard a changed input; `rest` is every path that selects jobs by the ordinary rules.
 */
export function splitColabSpecChanges(paths, graph = defaultColabSpecGraph()) {
  const specs = new Set();
  const rest = [];
  for (const path of paths) {
    for (const [name, inputs] of COLAB_GUARDED_INPUTS)
      if (inputs.some((input) => within(input, path))) specs.add(name);
    const reached = colabSpecsForPath(path, graph);
    if (reached) for (const name of reached) specs.add(name);
    else rest.push(path);
  }
  return { specs: [...specs].sort(), rest };
}

/**
 * The source-scoped specs a whole-suite selection may leave out: every path that selects the suite
 * is app TypeScript outside their graph. Styles are global to the preview page, so they never count.
 */
export function unaffectedColabSpecs(paths, map = componentMap(), graph = defaultColabSpecGraph()) {
  if (!graph) return [];
  const inputs = paths.filter((path) => isColabAppInput(path, map) || path === PNPM_LOCKFILE);
  return [...graph.sources]
    .filter(([, files]) =>
      inputs.every(
        (path) =>
          within(`${COLAB_APP_DIR}/src`, path) &&
          /\.tsx?$/.test(path) &&
          graph.exists(path) &&
          !files.has(path)
      )
    )
    .map(([name]) => name);
}

/**
 * `tmtSources()` returns the combined Go CLI and Remote build closure as package directories and embedded files
 * (readGoTmtSources), or null when it could not be read, which keeps acceptance selected.
 */
export function selectColabAcceptance(paths, map = componentMap(), tmtSources = () => null) {
  let closure;
  const inGoTmt = (path) => {
    closure ??= tmtSources() ?? { failed: true };
    return closure.failed || goTmtSourcesInclude(closure, path);
  };
  return paths.some(
    (path) =>
      selectsColabFull(path, map) ||
      (COLAB_ACCEPTANCE_ROOTS.some((root) => within(root, path)) &&
        !COLAB_ACCEPTANCE_EXCLUDES.some((root) => within(root, path)) &&
        !COLAB_ACCEPTANCE_PROSE.some((pattern) => pattern.test(path)) &&
        explainCiSelection([path], map)[0].rule !== COLAB_DOCS_RULE) ||
      (within('go', path) && inGoTmt(path))
  );
}

/** Whether the Go tmt build reads a path: a non-test Go file of a package, or an embedded path. */
export function goTmtSourcesInclude(closure, path) {
  if (closure.embedded.some((root) => within(root, path))) return true;
  return (
    path.endsWith('.go') &&
    !path.endsWith('_test.go') &&
    closure.packages.includes(posix.dirname(path))
  );
}

/** The offline, toolchain-pinned environment of a cross-platform Go read; nothing is fetched. */
function goReadEnvironment(platform) {
  const [goos, goarch] = platform.split('/');
  return {
    ...process.env,
    CGO_ENABLED: '0',
    GOOS: goos,
    GOARCH: goarch,
    GOFLAGS: '-mod=readonly',
    GOPROXY: 'off',
    GOTOOLCHAIN: 'local',
    GOWORK: 'off',
  };
}

/**
 * A `go list` runner for jobs that restore no Go modules. It never downloads, so `-e` leaves
 * third-party packages unresolved. Only that exact error is allowed, and never on a package of this
 * repository; any other one throws.
 */
function offlineGoList(run) {
  return (command, [list, ...args], options) => {
    const fields = args.map((arg) =>
      arg.startsWith('-json=') ? `${arg},ImportPath,Error,DepsErrors` : arg
    );
    let output;
    try {
      output = run(command, [list, '-e', ...fields], {
        ...options,
        env: {
          ...options.env,
          CGO_ENABLED: '0',
          GOFLAGS: '-mod=readonly',
          GOPROXY: 'off',
          GOTOOLCHAIN: 'local',
          GOWORK: 'off',
        },
        maxBuffer: 16 * 1024 * 1024,
      });
    } catch (error) {
      // Go still announces each download it then refuses to make.
      const { status, stdout, stderr = '' } = error.cause ?? {};
      if (status !== 0 || !/^(?:go: downloading \S+ \S+\n)+$/.test(stderr)) throw error;
      output = stdout;
    }
    for (const text of output.split(/\n(?=\{)/)) {
      const { ImportPath: name, Error: own, DepsErrors: inherited = [] } = JSON.parse(text);
      const ours = `${name}/`.startsWith(GO_MODULE);
      const broken = [...(own ? [own] : []), ...inherited].find(
        (error) =>
          (ours && error === own) || !error.Err?.endsWith('module lookup disabled by GOPROXY=off')
      );
      if (broken) throw new Error(`go list could not resolve ${name}: ${broken.Err}`);
    }
    return output;
  };
}

// build-container.sh builds the same three executables as acceptance, without its fixture.
const COLAB_CONTAINER_COMMANDS = ['./cmd/tmt', './cmd/tmt-remote', './cmd/tmt-colab'];
const COLAB_ACCEPTANCE_COMMANDS = [
  ...COLAB_CONTAINER_COMMANDS,
  './test/fixtures/provider-script-fixture',
  './test/fixtures/serve-proxy-fixture',
];
// With online sharing, which no released build has: its packages select acceptance too.
const COLAB_ACCEPTANCE_TAGS = 'nativecompat,colabshare';

/**
 * The Go sources of the executables Pages acceptance drives. Throws, which keeps acceptance
 * selected, when a package does not resolve or the list lacks one that the imports reach. Code
 * quality reads the real list (check-acceptance-sources), so a package that only another build tag
 * reaches fails there first.
 */
export function readColabAcceptanceSources(root = REPOSITORY, run = runPackedCommand) {
  const sources = readGoTmtSources(
    root,
    offlineGoList(run),
    undefined,
    COLAB_ACCEPTANCE_COMMANDS,
    COLAB_ACCEPTANCE_TAGS
  );
  const missing = scanGoSources(root, COLAB_ACCEPTANCE_COMMANDS).packages.filter(
    (dir) => !sources.packages.includes(dir)
  );
  if (missing.length > 0) throw new Error(`go list did not report: ${missing.join(', ')}`);
  return sources;
}

/**
 * The repository directories and embedded paths `go build -tags <tags>` of `commands`
 * (the CLI archive's Go executables) reads, for the host or, given release platforms, their union
 * read offline (release attribution).
 */
export function readGoTmtSources(
  cwd,
  run = runPackedCommand,
  platforms,
  commands = ['./cmd/tmt'],
  tags = 'nativecompat'
) {
  // go reports real directories; an exported cut under a symlinked temp root (macOS /var) is one.
  const go = platforms ? realpathSync(resolve(cwd, 'go')) : resolve(cwd, 'go');
  const output = (platforms ?? [undefined])
    .map((platform) =>
      run(
        'go',
        ['list', '-deps', '-tags', tags, '-json=Dir,Standard,Module,EmbedFiles', ...commands],
        {
          cwd: go,
          env: platform ? goReadEnvironment(platform) : process.env,
          timeoutMs: 120_000,
        }
      )
    )
    .join('\n');
  const packages = new Set();
  const embedded = [];
  for (const text of output.split(/\n(?=\{)/)) {
    const entry = JSON.parse(text);
    if (entry.Standard || entry.Module?.Path !== 'github.com/tmt-ninja/tmt/go') continue;
    if (entry.Dir !== go && !entry.Dir.startsWith(`${go}/`))
      throw new Error(`Go package outside the module: ${entry.Dir}`);
    const dir = posix.join('go', entry.Dir.slice(go.length + 1));
    packages.add(dir);
    // Files in an embedded subdirectory count by directory, so an added one is covered too;
    // files embedded from the package directory itself count one by one.
    for (const file of entry.EmbedFiles ?? [])
      embedded.push(posix.join(dir, file.includes('/') ? posix.dirname(file) : file));
  }
  for (const command of commands)
    if (!packages.has(posix.join('go', command)))
      throw new Error(`go list did not report ${command}.`);
  return { packages: [...packages], embedded: [...new Set(embedded)] };
}

// The cross-screen chrome spec mounts the real router and pages (its fixture imports most of the
// app) and compares them with the native fallback chrome, so it follows the app suite's inputs
// plus the Rust files that render that fallback chrome and the producer test that captures it.
// Unlike the advisory browser jobs it gates: ci.yml's `colab-chrome` job feeds `Native package matrix`.
const COLAB_CHROME_NATIVE_INPUTS = new Set([
  '.github/workflows/ci.yml',
  'go/scripts/build-colab.sh',
  'go/internal/adapters/colab/serve/ipc.go',
  'go/internal/adapters/colab/serve/assets.go',
  'go/internal/adapters/colab/serve/assets_test.go',
]);

/** Empty/unknown diffs select nothing; main-full verification selects it unconditionally. */
export function selectColabChrome(paths, map = componentMap()) {
  return paths.some(
    (path) =>
      path === PNPM_LOCKFILE || COLAB_CHROME_NATIVE_INPUTS.has(path) || isColabAppInput(path, map)
  );
}

const CI_WORKFLOW = '.github/workflows/ci.yml';
// What the gallery job is made of in ci.yml: its own definition, and the job whose outputs admit it.
const BROWSER_UI_WORKFLOW_JOBS = ['browser-ui', 'changes'];

/**
 * Whether a ci.yml change can affect the gallery audits: the workflow header, the gallery job, the
 * `changes` job, or a job defining a YAML anchor either of them uses. The texts are compared, so
 * even a comment counts, and anything that cannot be read does too.
 */
export function browserUiWorkflowChanged(before, after) {
  const read = (text) => {
    const jobs = new Map(workflowJobs(text));
    const parts = [text.split(/^jobs:\s*$/m)[0]];
    const visit = (id) => {
      const chunk = jobs.get(id);
      if (chunk === undefined) throw new Error(`Workflow has no ${id} job.`);
      parts.push(`${id}\n${chunk}`);
      for (const [, alias] of chunk.matchAll(/(?:^|[\s:[,-])\*([\w-]+)\s*(?:#.*)?$/gm)) {
        const owners = [...jobs].filter(([, body]) =>
          new RegExp(`(?:^|\\s)&${alias}(?![\\w-])`, 'm').test(body)
        );
        if (owners.length !== 1) throw new Error(`Workflow anchor ${alias} is not defined once.`);
        parts.push(owners[0][1]);
      }
    };
    BROWSER_UI_WORKFLOW_JOBS.forEach(visit);
    return parts;
  };
  try {
    return !isDeepStrictEqual(read(before), read(after));
  } catch {
    return true;
  }
}

// The gallery is a developer-only consumer. Its input-graph guard in ci-scope.test.ts keeps
// non-test local imports inside this selector; package imports are pinned by the workspace lock.
const BROWSER_UI_INPUTS = new Set([
  '.github/workflows/ci.yml',
  '.github/actions/setup-tooling/action.yml',
  '.github/actions/fetch-pinned-archive/action.yml',
  '.github/actions/fetch-pinned-archive/download.sh',
  '.github/actions/fill-tool-cache/action.yml',
  '.github/actions/setup-node-toolchain/action.yml',
  '.github/actions/apt-install/action.yml',
  '.github/actions/apt-install/cached/action.yml',
  '.github/actions/install-chromium-deps/action.yml',
  'typescript/scripts/lint-config.mjs',
  'typescript/package.json',
  'typescript/pnpm-workspace.yaml',
  'typescript/pnpm-lock.yaml',
  // The TUI docs read these at build time (design/browser-ui/docs/tui/generate.mjs `sources`), so
  // an Ops change that drops a listed scene fails its own audits.
  'go/internal/ops/testdata/board/home/tests/oracle.json',
  'go/internal/clistyle/theme.go',
]);

/** Gallery-only Chromium audits: unrelated products and prose do not pay for a browser job. */
export function selectBrowserUi(paths, workflowAffects = () => true) {
  return paths.some(
    (path) =>
      (BROWSER_UI_INPUTS.has(path) && (path !== CI_WORKFLOW || workflowAffects())) ||
      within('design/browser-ui', path) ||
      within('design/tokens', path)
  );
}

// The browser<->tmt wire step (buf lint/breaking, Go+TS drift, @tmt/wire) follows its
// contracts, generators, generated code, dependency manifests and its own CI wiring.
export function selectWireContracts(paths) {
  return paths.some(
    (path) =>
      [
        '.github/workflows/ci.yml',
        'go/scripts/proto.sh',
        'go/go.mod',
        'go/go.sum',
        'typescript/pnpm-lock.yaml',
      ].includes(path) ||
      [
        'contracts/proto/',
        'go/internal/wire/',
        'go/tools/proto/',
        'typescript/packages/wire/',
      ].some((root) => path.startsWith(root))
  );
}

const GO_MODULE = 'github.com/tmt-ninja/tmt/go/';
const E2E_DOCKERFILE = 'typescript/test/e2e/Dockerfile';
const E2E_CLI_BUILD = 'go/scripts/build-cli.sh';

/** The Go commands and fixtures the Docker E2E image builds, read from its build files. */
export function e2eImageCommands(root = REPOSITORY) {
  const commands = new Set(
    [E2E_DOCKERFILE, E2E_CLI_BUILD].flatMap((file) =>
      [
        ...readFileSync(resolve(root, file), 'utf8').matchAll(
          /(?<=\s)\.\/(?:cmd|test\/fixtures)\/[\w-]+(?=\s|$)/g
        ),
      ].map(([command]) => command)
    )
  );
  if (!commands.has('./cmd/tmt')) throw new Error('The E2E image does not build ./cmd/tmt.');
  return [...commands].sort();
}

/**
 * The Go sources of the Docker E2E image. The selector job installs no Go toolchain, so this follows
 * every import in the files themselves and ignores build constraints, but for the files of online
 * sharing, which the image is built without. Code quality compares it with `go list`
 * (checkE2eImageSources).
 */
export function readE2eImageSources(root = REPOSITORY) {
  return scanGoSources(root, e2eImageCommands(root), /^\/\/go:build colabshare$/m);
}

/** `without` matches the text of files that no build of these commands has. */
function scanGoSources(root, commands, without) {
  const packages = new Set(commands.map((command) => posix.join('go', command)));
  const embedded = [];
  for (const dir of packages) {
    const files = readdirSync(resolve(root, dir)).filter(
      (name) => name.endsWith('.go') && !name.endsWith('_test.go')
    );
    if (files.length === 0) throw new Error(`No Go sources in ${dir}.`);
    for (const name of files) {
      const text = readFileSync(resolve(root, dir, name), 'utf8');
      if (without?.test(text)) continue;
      for (const [, path] of text.matchAll(/"([^"\s]+)"/g))
        if (path.startsWith(GO_MODULE)) {
          const target = posix.join('go', path.slice(GO_MODULE.length));
          if (!existsSync(resolve(root, target))) throw new Error(`Missing Go package ${target}.`);
          packages.add(target);
        }
      for (const [, patterns] of text.matchAll(/^\/\/go:embed (.+)$/gm))
        for (const pattern of patterns.trim().split(/\s+/))
          embedded.push(posix.join(dir, pattern.replace(/^all:/, '')));
    }
  }
  return { packages: [...packages].sort(), embedded: [...new Set(embedded)].sort() };
}

/** The packages of this repository that `go list` finds in the image's build. */
export function listE2eImagePackages(root = REPOSITORY, run = runPackedCommand) {
  return readGoTmtSources(root, offlineGoList(run), undefined, e2eImageCommands(root)).packages;
}

/** Fails unless `go list` and the image sources name exactly the same packages. */
export function checkE2eImageSources(root = REPOSITORY, list = listE2eImagePackages) {
  const { packages } = readE2eImageSources(root);
  const listed = list(root);
  const missing = listed.filter((dir) => !packages.includes(dir));
  if (missing.length > 0)
    throw new Error(`Docker E2E selection misses Go packages: ${missing.join(', ')}`);
  const unlisted = packages.filter((dir) => !listed.includes(dir));
  if (unlisted.length > 0) throw new Error(`go list did not report: ${unlisted.join(', ')}`);
  return listed.length;
}

// The selector has no Go toolchain. Scan imports lazily and keep the job on scan failure.
function imageInput(readSources) {
  let sources;
  return (path) => {
    if (sources === undefined)
      try {
        sources = readSources();
      } catch {
        sources = null;
      }
    if (!sources) return true;
    return (
      (!path.endsWith('_test.go') && sources.packages.includes(posix.dirname(path))) ||
      sources.embedded.some((pattern) => within(pattern, path) || globToRegExp(pattern).test(path))
    );
  };
}

export function selectColabPowerCut(paths) {
  return paths.some(
    (path) =>
      path === CI_WORKFLOW ||
      within('.github/actions/setup-go-toolchain', path) ||
      within('go/internal/adapters/storage/colabstore', path) ||
      within('go/internal/adapters/colab/page', path) ||
      within('go/internal/adapters/colab/pageowner', path) ||
      path === 'go/scripts/power-cut.sh' ||
      path === 'go/go.mod' ||
      path === 'go/go.sum'
  );
}

/** What the hosted share service is built from, and the suite that runs against it (#9453). */
const COLAB_WORKER_INPUTS = [
  CI_WORKFLOW,
  '.github/actions/setup-go-toolchain',
  '.github/actions/setup-node-toolchain',
  '.github/actions/fetch-pinned-archive',
  'extensions/tmt-colab/worker',
  'extensions/tmt-colab/qa/worker',
  'go/cmd/tmt-colab/worker',
  'go/internal/adapters/colab',
  'go/internal/adapters/remote/objects',
  'go/internal/adapters/remote/objecthub',
  'go/internal/adapters/storage/colabstore',
  'go/internal/colabmodel',
  'go/internal/colabschema',
  'go/internal/extobjects',
  'go/test/colabpages',
  'go/scripts/colab-worker-suite.sh',
  'go/go.mod',
  'go/go.sum',
];

export function selectColabWorker(paths) {
  return paths.some((path) => COLAB_WORKER_INPUTS.some((input) => within(input, path)));
}

// Inputs outside the package scan for build-container.sh, the two Go builders and the app.
const COLAB_CONTAINER_INPUTS = [
  CI_WORKFLOW,
  '.github/components.json',
  '.github/actions/setup-go-toolchain',
  '.github/actions/setup-tooling',
  '.github/actions/setup-node-toolchain',
  '.github/actions/fill-tool-cache',
  '.github/actions/fetch-pinned-archive',
  '.github/actions/setup-docker-mirror',
  'scripts/retry-command.sh',
  'typescript/scripts/ci-scope.mjs',
  'go/VERSION',
  'go/internal/colabcmd/VERSION',
  'go/scripts/build-cli.sh',
  'go/scripts/build-colab.sh',
  'extensions/tmt-colab/Dockerfile',
  'extensions/tmt-colab/scripts',
  'extensions/tmt-colab/guides',
  'extensions/tmt-colab/skills',
  'extensions/tmt-colab/contracts/vectors',
  'extensions/tmt-remote/typescript/remote-client/package.json',
  'design/tokens',
  'design/systems',
  'go/internal/ops/testdata/board/home/tests/oracle.json',
  'typescript/scripts/lint-config.mjs',
  PNPM_LOCKFILE,
  ...PNPM_RESOLUTION_INPUTS,
  ...COLAB_FULL_INPUTS,
];

export function selectColabContainer(paths, root = REPOSITORY) {
  const inImage = imageInput(() => scanGoSources(root, COLAB_CONTAINER_COMMANDS));
  const map = componentMap();
  return paths.some(
    (path) =>
      COLAB_CONTAINER_INPUTS.some((input) => within(input, path)) ||
      path.startsWith('typescript/scripts/bundled-license-') ||
      isColabAppSource(path, map) ||
      (within('go', path) &&
        (inImage(path) ||
          (path.endsWith('.go') && !path.endsWith('_test.go') && !existsSync(resolve(root, path)))))
  );
}

/**
 * Whether a diff can affect Docker E2E. Only two kinds of native path cannot: a Go test file, since
 * CI skips the image's adapter test compile, and an existing Go source outside every package the
 * image builds. Everything else runs it, including deleted sources, module files and test data.
 */
export function selectDockerE2e(
  paths,
  map = componentMap(),
  readSources = readE2eImageSources,
  exists = (path) => existsSync(resolve(REPOSITORY, path))
) {
  const inImage = imageInput(readSources);
  const native = explainCiSelection(paths, map).filter((row) => row.native);
  return (
    paths.length === 0 ||
    native.some(
      ({ path }) =>
        !/^go\/(?:cmd|internal)\/.+\.go$/.test(path) ||
        (!path.endsWith('_test.go') && !exists(path)) ||
        inImage(path)
    )
  );
}

/**
 * How much of the native work a change needs. `none`: nothing native is selected.
 * `tooling`: only paths a `tooling` rule names, which run the tooling unit tests with their
 * Linux runtime builds and no Go suite, E2E, process or packed job.
 * A component name (only `ops` declares `scopedChecks`): every path that selects
 * native work is owned by that component, which cannot affect the others, so it
 * runs its own checks. `full`: anything else, and an empty diff, fails closed.
 */
export function selectNativeScope(paths, map = componentMap()) {
  if (paths.length === 0) return 'full';
  const rows = explainCiSelection(paths, map);
  const tooling = rows.some((row) => row.tooling);
  const native = rows.filter((row) => row.native);
  if (native.length === 0) return tooling ? TOOLING_SCOPE : 'none';
  const owner = native[0].owner;
  const component = map.components.find(({ name }) => name === owner);
  // A path no rule maps keeps full native verification, even inside a scoped component.
  // A component scope that skips the tooling tests cannot carry a tooling path with it.
  return component?.scopedChecks &&
    (!tooling || component.scopedChecks.unitTests) &&
    native.every((row) => row.owner === owner && row.rule !== 'unmapped')
    ? owner
    : 'full';
}

/** The tests a scoped component runs, for the workflow to pass on as word lists. */
export function scopedChecks(scope, map = componentMap()) {
  if (scope === TOOLING_SCOPE || QUEUE_SCOPES.includes(scope))
    return { nativeTests: [], e2eFiles: [], unitTests: scope !== QUEUE_SCOPE };
  const checks = map.components.find(({ name }) => name === scope)?.scopedChecks;
  return {
    nativeTests: checks?.nativeTests ?? [],
    e2eFiles: checks?.e2eFiles ?? [],
    unitTests: checks?.unitTests ?? false,
  };
}

/** The whole test packages a light merge group runs, and the first path that selects each. */
export function selectQueueTests(paths, map = componentMap()) {
  const selected = new Map();
  for (const path of paths) {
    const rule = map.queueRules.find(({ patterns }) =>
      patterns.some((pattern) => pattern.test(path))
    );
    for (const name of rule ? rule.tests : QUEUE_TESTS)
      if (!selected.has(name)) selected.set(name, { path, rule: rule?.id ?? 'unknown path' });
  }
  // All Go tests contain the workspace package.
  if (selected.has('go')) selected.delete('workspace');
  return selected;
}

const EVIDENCE_ROWS = 100;

/** Markdown for `$GITHUB_STEP_SUMMARY` and the log: one row per changed path. */
export function renderSelectionEvidence({
  base,
  head,
  rows,
  areas,
  digest,
  nativeScope,
  range = '...',
}) {
  const lines = [
    '### CI selection',
    '',
    `Diff \`${base.slice(0, 12)}${range}${head.slice(0, 12)}\`, ${rows.length} changed path(s), component map \`sha256:${digest}\`.`,
    '',
    `Selected: native=${areas.native}` + (nativeScope ? `, native scope ${nativeScope}.` : '.'),
    '',
    '| Path | Owner | Rule | Selects |',
    '| --- | --- | --- | --- |',
    ...rows
      .slice(0, EVIDENCE_ROWS)
      .map(
        (row) =>
          `| \`${row.path}\` | ${row.owner} | ${row.rule} | ${row.native ? 'native' : row.tooling ? 'tooling tests' : 'nothing'} |`
      ),
  ];
  if (rows.length > EVIDENCE_ROWS) {
    const rest = rows.slice(EVIDENCE_ROWS);
    const byRule = new Map();
    for (const row of rest) byRule.set(row.rule, (byRule.get(row.rule) ?? 0) + 1);
    lines.push(
      '',
      `${rest.length} more path(s) not listed: ${[...byRule].map(([rule, count]) => `${rule} ${count}`).join(', ')}.`
    );
  }
  return `${lines.join('\n')}\n`;
}

export function ciGatePasses(selected, results) {
  if (!['true', 'false'].includes(selected) || results.length === 0) return false;
  const expected = selected === 'true' ? 'success' : 'skipped';
  return results.every((result) => result === expected);
}

/** A scope that runs its own `scopedChecks` instead of everything or nothing. */
function isScoped(scope, map) {
  return (
    scope === TOOLING_SCOPE ||
    QUEUE_SCOPES.includes(scope) ||
    map.components.some((component) => component.name === scope && component.scopedChecks)
  );
}

const NATIVE_JOBS = [
  'nativeProcess',
  'unitTests',
  'e2eShard1',
  'e2eShard2',
  'e2eShard3',
  'runtimeBuild',
  'packedInstall',
  'macosRuntimeBuild',
  'macosPackedInstall',
];
const E2E_JOBS = ['e2eShard1', 'e2eShard2', 'e2eShard3'];
/** Positional result order accepted by the gate-process CLI. */
export const PROCESS_JOBS = ['build', 'shard1', 'shard2', 'shard3'];

/** Direct obligations of the main-only complete aggregate; release rehearsal has its own workflow. */
export const MAIN_FULL_JOBS = [
  'changes',
  'code-quality',
  'native-notices',
  'colab-chrome',
  'colab-container',
  'colab-power-cut',
  'colab-worker',
  'browser-ui',
  'native-process-build',
  'native-process-shard-1',
  'native-process-shard-2',
  'native-process-shard-3',
  'unit-tooling',
  'unit-release',
  'go-checks',
  'go-tests',
  'go-race',
  'unit-tests',
  'docker-e2e-shard-1',
  'docker-e2e-shard-2',
  'docker-e2e-shard-3',
  'docker-e2e',
  'native-runtime-build',
  'native-runtime-build-macos',
  'packed-native-install',
  'packed-native-install-macos',
  'native-install-gate',
];

const record = (value) => value !== null && typeof value === 'object' && !Array.isArray(value);
const commitSha = (value) => typeof value === 'string' && /^[a-f0-9]{40}$/.test(value);
const trustedMain = ({ repository, eventName, ref, sha }) =>
  repository === 'tmt-ninja/tmt' &&
  eventName === 'push' &&
  ref === 'refs/heads/main' &&
  commitSha(sha);

/** The `Go tests` matrix shards of race-shards.py ORDINARY_SHARDS, in workflow order. */
export const GO_TEST_SHARDS = [
  ...[0, 1, 2, 3].map((n) => `ordinary-cli-${n}`),
  ...[0, 1].map((n) => `ordinary-rest-${n}`),
];

// A main push reuses work its merge group passed on the exact same SHA; main
// runs everything else. A group's names must all have passed. Jobs selected
// by native scope (`full`) count only when the merge group ran full scope,
// which a successful Go checks job proves (Ops and none skip it): shard 1 on
// a scoped merge group cannot stand in for the full main inventory. Other
// groups do the same work whenever they are selected. A main-only cache save
// skipped by reuse self-heals: the next push whose merge group skipped the
// job runs it on main, and the weekly seed covers browser caches.
// Ids that are not jobs (`-nativecompat`) reuse one part of a job that still
// runs on main: its standalone flavour has no merge-group counterpart.
// `steps` requires exact step conclusions inside a named merge-group job.
// Native process build stays out: main runs its Remote and Pages runtime
// proofs, which a merge group selects only from its diff.
const reuseGroups = [
  { ids: ['native-notices'], names: ['Native dependency notices'] },
  { ids: ['go-checks'], names: ['Go checks'] },
  // Main runs the wire step unconditionally. Its selector (selectWireContracts)
  // names every input, so a merge group that skipped it changed none of them
  // since a main that verified them; it also keeps the wire cache key, which
  // that main seeded. A merge group that ran it leaves Code quality to main.
  {
    ids: ['code-quality'],
    names: ['Code quality'],
    steps: {
      'Code quality': {
        'Lint, breaking-check and drift-check the wire contracts': 'skipped',
      },
    },
  },
  { ids: ['colab-chrome'], names: ['Pages chrome spec (Chromium)'] },
  {
    ids: ['browser-ui'],
    names: [
      ...[1, 2, 3].map((n) => `Design gallery audits (Chromium, shard ${n}/3)`),
      ...[1, 2].map((n) => `Design gallery audits (Chromium, TUI docs ${n}/2)`),
    ],
  },
  {
    ids: ['go-tests-nativecompat'],
    names: GO_TEST_SHARDS.map((shard) => `Go tests (nativecompat, ${shard})`),
  },
  // Main still checks standalone concurrency and saves the Go cache.
  { ids: ['go-race-nativecompat'], names: ['Go race'] },
  // The collector already proved all three reports against one run ID. Never
  // combine reports from different runs. The Go suites are reused separately.
  {
    ids: ['unit-tooling', 'unit-release'],
    names: ['Retained tooling tests', 'Shell and release subprocess tests', 'Unit tests'],
  },
  {
    ids: ['packed-native-install'],
    names: ['Packed install (Linux glibc + musl x64)', 'Packed install (Linux glibc + musl arm64)'],
    full: true,
  },
  // The Linux runtime only feeds the unit consumers and packed install above:
  // it is reused only when all of them are.
  {
    ids: ['native-runtime-build'],
    names: [
      'Build native runtime (x86_64-unknown-linux-musl)',
      'Build native runtime (aarch64-unknown-linux-musl)',
      'Retained tooling tests',
      'Shell and release subprocess tests',
      'Unit tests',
      'Packed install (Linux glibc + musl x64)',
      'Packed install (Linux glibc + musl arm64)',
    ],
    full: true,
  },
  ...[1, 2, 3].map((n) => ({
    ids: [`native-process-shard-${n}`],
    names: [`Native process shard ${n}/3`],
    full: true,
  })),
  {
    ids: ['docker-e2e-shard-1', 'docker-e2e-shard-2', 'docker-e2e-shard-3', 'docker-e2e'],
    names: ['Docker E2E shard 1/3', 'Docker E2E shard 2/3', 'Docker E2E shard 3/3', 'Docker E2E'],
    full: true,
  },
];

function mergeGroupReuse(context, request) {
  const runs = request(
    `actions/workflows/ci.yml/runs?event=merge_group&head_sha=${context.sha}&per_page=2`
  );
  if (runs?.total_count !== 1 || runs.workflow_runs?.length !== 1) return '';
  const [run] = runs.workflow_runs;
  if (
    run.head_sha !== context.sha ||
    run.path !== '.github/workflows/ci.yml' ||
    run.event !== 'merge_group' ||
    !run.head_branch?.startsWith('gh-readonly-queue/main/') ||
    run.status !== 'completed' ||
    run.conclusion !== 'success' ||
    !Number.isSafeInteger(run.id) ||
    run.id < 1 ||
    !Number.isSafeInteger(run.run_attempt) ||
    run.run_attempt < 1
  )
    return '';
  const { jobs, total_count } = request(
    `actions/runs/${run.id}/attempts/${run.run_attempt}/jobs?per_page=100`
  );
  if (!Array.isArray(jobs) || jobs.length !== total_count || total_count > 100) return '';
  // A light group skips steps inside jobs that pass, so none of its results count for main.
  if (jobs.some((job) => QUEUE_JOB_NAMES.includes(job.name) && job.conclusion !== 'skipped'))
    return '';
  const passedJob = (name) => {
    const rows = jobs.filter((job) => job.name === name);
    return rows.length === 1 &&
      rows[0].run_id === run.id &&
      rows[0].head_sha === context.sha &&
      rows[0].status === 'completed' &&
      rows[0].conclusion === 'success'
      ? rows[0]
      : null;
  };
  const passed = (name) => passedJob(name) !== null;
  const stepsMatch = (name, expected) => {
    const steps = passedJob(name)?.steps;
    return (
      Array.isArray(steps) &&
      Object.entries(expected).every(([step, conclusion]) => {
        const rows = steps.filter((row) => row?.name === step);
        return rows.length === 1 && rows[0].conclusion === conclusion;
      })
    );
  };
  return reuseGroups
    .filter(
      (group) =>
        group.names.every(passed) &&
        (!group.full || passed('Go checks')) &&
        Object.entries(group.steps ?? {}).every(([name, steps]) => stepsMatch(name, steps))
    )
    .flatMap((group) => group.ids)
    .map((id) => `|${id}|`)
    .join('');
}

/** A main full result cannot be supplied by a seed or an incomplete worker inventory. */
export function mainFullGatePasses(context, needs) {
  if (!trustedMain(context) || !record(needs)) return false;
  const reused = needs.changes?.outputs?.reused ?? '';
  if (typeof reused !== 'string') return false;
  const ids = reuseGroups
    .filter((group) => reused.includes(`|${group.ids[0]}|`))
    .flatMap((group) => group.ids);
  if (
    ids.map((id) => `|${id}|`).join('') !== reused ||
    Object.keys(needs).length !== MAIN_FULL_JOBS.length ||
    MAIN_FULL_JOBS.some(
      (job) =>
        !Object.hasOwn(needs, job) ||
        needs[job]?.result !== (ids.includes(job) ? 'skipped' : 'success')
    )
  )
    return false;
  const outputs = needs.changes.outputs;
  if (!record(outputs) || outputs.native_scope !== 'full') return false;
  if (
    [
      'verify',
      'macos',
      'main_full_admitted',
      'native',
      'native_notices',
      'colab_chrome',
      'colab_container',
      'colab_power_cut',
      'colab_worker',
      'browser_ui',
      'docker_e2e',
    ].some((key) => outputs[key] !== 'true')
  )
    return false;
  const shards = e2eShardFiles('full', []);
  return shards.every((files, index) => outputs[`e2e_shard_${index + 1}`] === files.join(' '));
}

const RED_MAIN_COMMITS = 100;

/** The pull requests merged since the last green full run, newest first, for a red-main notice. */
function mergedSinceGreen(sha, request) {
  const { workflow_runs: runs } = request(
    'actions/workflows/ci.yml/runs?event=push&branch=main&status=success&per_page=20'
  );
  const commits = request(`commits?sha=${sha}&per_page=${RED_MAIN_COMMITS}`);
  if (!Array.isArray(runs) || !Array.isArray(commits) || commits[0]?.sha !== sha)
    throw new Error('Incomplete main history.');
  const green = new Set(
    runs
      .filter((run) => run.event === 'push' && run.head_branch === 'main')
      .map((run) => run.head_sha)
  );
  const found = commits.findIndex((commit) => green.has(commit.sha));
  const pulls = commits
    .slice(0, found < 0 ? commits.length : found)
    .flatMap((commit) => /\(#(\d+)\)$/.exec(commit.commit.message.split('\n', 1)[0])?.[1] ?? []);
  return [
    found < 0
      ? `No green full run in the last ${commits.length} commits.`
      : `Last green full run: ${commits[found].sha}.`,
    `Merged since, newest first: ${pulls.map((number) => `#${number}`).join(', ') || 'none found'}.`,
  ].join(' ');
}

/** Failure-only, main-reviewed notification; the port exposes no release or PR mutation. */
export function notifyMainFullFailure(context, request, { sleep } = {}) {
  if (!trustedMain(context)) throw new Error('Failure notification requires a trusted main push.');
  const integer = (value) => Number.isSafeInteger(value) && value > 0;
  const run = Number(context.runId);
  const attempt = Number(context.runAttempt);
  if (
    !/^[1-9][0-9]{0,15}$/.test(context.runId ?? '') ||
    !/^[1-9][0-9]{0,15}$/.test(context.runAttempt ?? '') ||
    !integer(run) ||
    !integer(attempt)
  )
    throw new Error('Invalid main verification run identity.');
  const noFailed = new Error('No failed main verification jobs visible in the inventory.');
  let failed;
  try {
    failed = retryReleaseRead(
      () => {
        const jobs = [];
        let count;
        for (let page = 1; page <= 5; page += 1) {
          const response = request(
            `actions/runs/${run}/attempts/${attempt}/jobs?per_page=100&page=${page}`
          );
          if (
            !record(response) ||
            !Number.isSafeInteger(response.total_count) ||
            response.total_count < 0 ||
            !Array.isArray(response.jobs) ||
            response.jobs.length > 100
          )
            throw new Error('Incomplete main verification job inventory.');
          count ??= response.total_count;
          if (count !== response.total_count || count > 500) {
            throw new Error('Main notification guard capacity exceeded or inventory changed.');
          }
          jobs.push(...response.jobs);
          if (jobs.length === count) break;
          if (jobs.length > count || response.jobs.length !== 100 || page === 5) {
            throw new Error('Incomplete main verification job inventory.');
          }
        }
        if (jobs.some((job) => !record(job) || !integer(job.id) || typeof job.name !== 'string')) {
          throw new Error('Invalid main verification job evidence.');
        }
        const failed = jobs.filter((job) =>
          ['failure', 'timed_out', 'cancelled', 'action_required'].includes(job.conclusion)
        );
        if (!failed.length) throw noFailed;
        return failed;
      },
      {
        label: 'Main verification job visibility',
        retryIf: (error) => error === noFailed || error?.code === 'ETIMEDOUT',
        sleep,
      }
    );
  } catch (error) {
    if (error !== noFailed) throw error;
    failed = [];
  }
  const marker = `<!-- main-full:${run}:${attempt} -->`;
  for (let page = 1; page <= 5; page += 1) {
    const comments = request(`issues/3054/comments?per_page=100&page=${page}`);
    if (!Array.isArray(comments) || comments.length > 100) {
      throw new Error('Incomplete main failure notification readback.');
    }
    const prior = comments.find(
      (comment) =>
        comment?.user?.login === 'github-actions[bot]' &&
        typeof comment.body === 'string' &&
        comment.body.includes(marker)
    );
    if (prior) {
      if (!integer(prior.id)) throw new Error('Invalid existing notification identity.');
      return { created: false, commentId: prior.id };
    }
    if (comments.length < 100) break;
    if (page === 5) throw new Error('Main notification guard capacity exceeded (500 comments).');
  }
  const url = `https://github.com/${context.repository}/actions/runs/${run}`;
  const lines = failed.slice(0, 50).map((job) => {
    const name = job.name
      .replace(/[\r\n\u0000-\u001f]/g, ' ')
      .replace(/https?:\/\/\S+/g, '[URL omitted]')
      .slice(0, 200);
    return `- ${name}: ${job.conclusion} ([job ${job.id}](${url}/job/${job.id}))`;
  });
  if (!failed.length) {
    const needs = context.needs;
    const names = ['changes', 'complete-main'];
    const results = names.map((name) => needs?.[name]?.result);
    if (
      !record(needs) ||
      results.some((result) => !['success', 'failure', 'cancelled', 'skipped'].includes(result)) ||
      !results.includes('failure')
    )
      throw new Error('Fallback main failure notification requires failed gate needs evidence.');
    lines.push(
      'Failed job rows were not visible in the jobs API at notification time; see the run.'
    );
    for (const name of names) lines.push(`- Gate dependency ${name}: ${needs[name].result}`);
  }
  let since;
  try {
    since = mergedSinceGreen(context.sha, request);
  } catch {
    since = 'The pull requests merged since the last green full run could not be read.';
  }
  const next =
    'Rerun a known unstable test once. Else run only the failed tests on the commits in between, each time on the middle one, revert the pull request that broke main first, and repair it after.';
  const body = `${marker}\nComplete main verification failed at ${context.sha}, attempt ${attempt}. ${next}\n\n${since}\n\n[Run ${run}](${url})\n\n${lines.join('\n')}${failed.length > 50 ? `\n${failed.length - 50} more failed jobs in the run.` : ''}`;
  // An uncertain POST is never repeated. A rerun reads the marker before writing.
  const created = request('issues/3054/comments', 'POST', body);
  if (!record(created) || !integer(created.id))
    throw new Error('Failure notification has no readback identity.');
  return { created: true, commentId: created.id };
}

/**
 * What each native job must have reported for the scope. A scoped component runs
 * its process checks, the first E2E shard (which holds them) when it names E2E files,
 * and the Linux runtime builds with tooling unit tests when `unitTests` is true
 * because tooling tests read its sources; the other shards, packed installs and
 * macOS jobs are skipped because the CLI is unchanged. `none` skips everything. Anything
 * unexpected, including an unknown scope, fails: a selected job that was skipped,
 * cancelled or missing is as wrong as a job that ran when the selector skipped it.
 */
function expectedNativeResults(scope, map, macos = 'true') {
  if (scope === 'full') {
    return {
      ...Object.fromEntries(NATIVE_JOBS.map((job) => [job, 'success'])),
      macosRuntimeBuild: macos === 'false' ? 'skipped' : 'success',
      macosPackedInstall: macos === 'false' ? 'skipped' : 'success',
    };
  }
  if (scope === 'none') return Object.fromEntries(NATIVE_JOBS.map((job) => [job, 'skipped']));
  if (!isScoped(scope, map)) return undefined;
  const checks = scopedChecks(scope, map);
  const unitTests = checks.unitTests ? 'success' : 'skipped';
  return {
    nativeProcess: 'success',
    // `Unit tests` also collects the light queue's own jobs, so that queue always runs it.
    unitTests: QUEUE_SCOPES.includes(scope) ? 'success' : unitTests,
    e2eShard1: checks.e2eFiles.length > 0 ? 'success' : 'skipped',
    e2eShard2: 'skipped',
    e2eShard3: 'skipped',
    runtimeBuild: unitTests,
    packedInstall: 'skipped',
    macosRuntimeBuild: 'skipped',
    macosPackedInstall: 'skipped',
  };
}

function gatePasses(jobs, scope, results, map, macos, dockerE2e = 'true') {
  if (!['true', 'false'].includes(dockerE2e)) return false;
  const expected = expectedNativeResults(scope, map, macos);
  // Only the selector's explicit `false` excuses the shards, and then all of them must be skipped.
  if (expected && dockerE2e === 'false') for (const job of E2E_JOBS) expected[job] = 'skipped';
  if (!expected || jobs.some((job) => typeof results?.[job] !== 'string')) return false;
  return jobs.every((job) => results[job] === expected[job]);
}

/** `Native package matrix`: every native job, including all three E2E shards. */
export function nativeGatePasses(scope, results, macos, map = componentMap(), dockerE2e = 'true') {
  if (!['true', 'false'].includes(macos)) return false;
  return gatePasses(NATIVE_JOBS, scope, results, map, macos, dockerE2e);
}

/** `Docker E2E`: the three shards alone, with the same expectations. */
export function e2eGatePasses(scope, results, map = componentMap(), dockerE2e = 'true') {
  return gatePasses(E2E_JOBS, scope, results, map, undefined, dockerE2e);
}

/**
 * `Native process contracts`: one fixture build and three test shards. `full` needs
 * all four; a scoped component that names native tests needs the build and shard 1
 * with shards 2 and 3 skipped, and one that names none skips all four. Anything else,
 * including an unknown scope or a cancelled or missing job, fails.
 */
export function processGatePasses(scope, results, map = componentMap()) {
  let expected;
  if (scope === 'full') expected = ['success', 'success', 'success', 'success'];
  else if (scope === 'none') expected = ['skipped', 'skipped', 'skipped', 'skipped'];
  else if (isScoped(scope, map)) {
    const selected = scopedChecks(scope, map).nativeTests.length > 0 ? 'success' : 'skipped';
    expected = [selected, selected, 'skipped', 'skipped'];
  } else return false;
  return (
    results?.length === PROCESS_JOBS.length &&
    expected.every((result, index) => results[index] === result)
  );
}

export function readChangedCiSelection(base, head, cwd, range = '...') {
  if (!['..', '...'].includes(range)) throw new Error('Unknown diff range.');
  if ([base, head].some((sha) => !/^[a-f0-9]{40}$/.test(sha ?? ''))) {
    throw new Error('Expected exact base and head commit SHAs.');
  }
  const changed = runPackedCommand(
    'git',
    ['diff', '--no-renames', '--name-only', '-z', `${base}${range}${head}`, '--'],
    { cwd, env: process.env }
  );
  const paths = changed.split('\0').filter(Boolean);
  const map = componentMap();
  return {
    paths,
    rows: explainCiSelection(paths, map),
    areas: selectCiAreas(paths, map),
    nativeScope: selectNativeScope(paths, map),
    digest: map.digest,
  };
}

export function readChangedCiAreas(base, head, cwd) {
  return readChangedCiSelection(base, head, cwd).areas;
}

function colabAppLockfileAffectsSelection(base, head, cwd, reportFallback, parse) {
  let lockfiles;
  try {
    const mergeBase = runPackedCommand('git', ['merge-base', '--all', base, head], { cwd }).trim();
    if (!/^[a-f0-9]{40}$/.test(mergeBase)) {
      reportFallback('Git did not provide one exact lockfile merge base.');
      return true;
    }
    // The PR diff starts at the merge base, but the workflow builds against
    // the actual event base. A relevant change on either side keeps the suite.
    lockfiles = [...new Set([mergeBase, base, head])].map((rev) =>
      runPackedCommand('git', ['show', `${rev}:${PNPM_LOCKFILE}`], { cwd })
    );
  } catch (error) {
    reportFallback(
      `Git lockfile read failed: ${lockfileDiagnosticExcerpt(error?.message ?? error)}`
    );
    return true;
  }
  return compareColabAppLockfiles(lockfiles, reportFallback, parse);
}

/**
 * Completes a depth-1 checkout for selection: every commit and tree of main and the selected
 * commits, plus the older file contents the selector compares. No other branch, tag or blob is
 * fetched. The graph is never cut at a depth, because a cut graph can name an older merge base
 * without an error. Anything that could not be fetched throws, and a repeated run completes the
 * same checkout. A file that an old commit does not have is no failure: selection counts it as
 * changed.
 */
export function fetchSelectionHistory(args, { cwd }) {
  const queue = args[0] === 'merge-group';
  const commits = queue ? args.slice(1) : args;
  if (
    commits.length !== (queue ? 1 : 2) ||
    commits.some((sha) => !/^[a-f0-9]{40}$/.test(sha ?? ''))
  ) {
    throw new Error('Expected exact commit SHAs for the selection history.');
  }
  const git = (...command) => runPackedCommand('git', command, { cwd });
  const shallow = () => git('rev-parse', '--is-shallow-repository').trim() !== 'false';
  const main = ORIGIN_MAIN;
  // SIGTERM lets git remove its lock files, so that a repeated run can continue.
  const fetched = spawnSync(
    'git',
    [
      'fetch',
      '--quiet',
      '--no-tags',
      '--no-recurse-submodules',
      ...(shallow() ? ['--unshallow'] : []),
      '--filter=blob:none',
      'origin',
      `+refs/heads/main:${main}`,
      ...commits,
    ],
    { cwd, encoding: 'utf8', timeout: 45_000, killSignal: 'SIGTERM' }
  );
  if (fetched.status !== 0) {
    throw new Error(
      `Selection history fetch failed: ${fetched.error?.message ?? fetched.stderr.trim()}`
    );
  }
  if (shallow()) throw new Error('Selection history is still shallow.');
  const [base, head] = queue ? [main, commits[0]] : commits;
  const mergeBases = git('merge-base', '--all', base, head).trim().split('\n');
  for (const rev of new Set([...mergeBases, base, head])) {
    for (const file of [CI_WORKFLOW, PNPM_LOCKFILE, MERGE_QUEUE_SETTING]) {
      // The trees are local, so an empty listing means the commit has no such file.
      if (git('ls-tree', rev, '--', file) !== '') git('show', `${rev}:${file}`);
    }
  }
}

/** Reads ci.yml on both sides of the selected diff; an unreadable side counts as affected. */
function ciWorkflowAffectsBrowserUi(base, head, range, cwd) {
  const git = (...args) => runPackedCommand('git', args, { cwd });
  try {
    const before = range === '...' ? git('merge-base', '--all', base, head).trim() : base;
    if (!/^[a-f0-9]{40}$/.test(before)) return true;
    return browserUiWorkflowChanged(
      git('show', `${before}:${CI_WORKFLOW}`),
      git('show', `${head}:${CI_WORKFLOW}`)
    );
  } catch {
    return true;
  }
}

/**
 * Standard output is the step's `$GITHUB_OUTPUT`, so it carries only the
 * selection outputs; the evidence table goes to standard error and the step summary.
 */
export function runCiScope(
  args,
  {
    cwd,
    stdout,
    stderr,
    summaryFile,
    env = process.env,
    request,
    parseLockfiles,
    readTmtSources = readColabAcceptanceSources,
  }
) {
  if (['main-admit', 'gate-main', 'notify-main-failure'].includes(args[0])) {
    if (args.length !== 1) throw new Error('Unexpected main verification arguments.');
    const context = {
      repository: env.GITHUB_REPOSITORY,
      eventName: env.GITHUB_EVENT_NAME,
      ref: env.GITHUB_REF,
      sha: env.GITHUB_SHA,
      runId: env.GITHUB_RUN_ID,
      runAttempt: env.GITHUB_RUN_ATTEMPT,
      needs: JSON.parse(env.MAIN_FULL_NEEDS ?? 'null'),
    };
    let requests = 0;
    const api =
      request ??
      ((route, method = 'GET', body) => {
        if (!env.GH_TOKEN)
          throw new Error('Main verification API needs the workflow token environment.');
        if (++requests > 14) throw new Error('Main verification API request budget exceeded.');
        const args = ['api', `repos/${env.GITHUB_REPOSITORY}/${route}`, '--method', method];
        if (body !== undefined) args.push('-f', `body=${body}`);
        const output = runPackedCommand('gh', args, { cwd, env, timeoutMs: 10_000 });
        if (Buffer.byteLength(output) > 2 * 1024 * 1024) {
          throw new Error('Main verification API guard capacity exceeded (2 MiB).');
        }
        return JSON.parse(output);
      });
    if (args[0] === 'main-admit') {
      // Every main push that starts verifies its own commit, also behind the head: GitHub starts
      // only the newest waiting run, and skipping it then would leave a busy main unverified (#9007).
      if (!trustedMain(context))
        throw new Error('Complete verification requires a trusted main push.');
      stdout.write('admitted=true\nverify=true\nmacos=true\n');
      let reused = '';
      try {
        // Behind a light queue main is the full verification: it runs everything itself.
        if (!checkedOutQueueIsLight(cwd)) reused = mergeGroupReuse(context, api);
      } catch {
        stderr.write('Merge-group evidence unavailable. Running complete main verification.\n');
      }
      stdout.write(`reused=${reused}\n`);
      stderr.write(`Exact merge-group results reused for ${context.sha}: ${reused || 'none'}\n`);
      stderr.write(`Complete main verification admitted at ${context.sha}.\n`);
    } else if (args[0] === 'gate-main') {
      if (!mainFullGatePasses(context, JSON.parse(env.MAIN_FULL_NEEDS ?? 'null'))) {
        throw new Error(
          'Complete trusted-main verification has missing, unexpected or unsuccessful obligations.'
        );
      }
      stdout.write(`Complete trusted-main verification succeeded at ${context.sha}.\n`);
    } else {
      const notified = notifyMainFullFailure(context, api);
      stdout.write(
        `Main verification failure notification ${notified.created ? 'created' : 'already recorded'}: ${notified.commentId}.\n`
      );
    }
    return;
  }
  if (args[0] === 'gate') {
    if (!ciGatePasses(args[1], args.slice(2))) {
      throw new Error(
        'Selected CI work did not complete successfully, or skip evidence is invalid.'
      );
    }
    return;
  }
  if (args[0] === 'gate-process') {
    const [, scope, ...results] = args;
    if (!processGatePasses(scope, results)) {
      throw new Error(
        'Selected native process jobs did not complete successfully, or skip evidence is invalid.'
      );
    }
    return;
  }
  if (args[0] === 'gate-e2e') {
    const [, scope, dockerE2e, ...values] = args;
    const results = Object.fromEntries(E2E_JOBS.map((job, index) => [job, values[index]]));
    if (
      values.length !== E2E_JOBS.length ||
      !e2eGatePasses(scope, results, undefined, dockerE2e ?? '')
    ) {
      throw new Error(
        'Selected Docker E2E shards did not complete successfully, or skip evidence is invalid.'
      );
    }
    return;
  }
  if (args[0] === 'gate-native') {
    const [, macos, scope, dockerE2e, ...values] = args;
    const results = Object.fromEntries(NATIVE_JOBS.map((job, index) => [job, values[index]]));
    if (
      values.length !== NATIVE_JOBS.length ||
      !nativeGatePasses(scope, results, macos, undefined, dockerE2e ?? '')
    ) {
      throw new Error(
        'Selected native CI work did not complete successfully, or skip evidence is invalid.'
      );
    }
    return;
  }
  if (args[0] === 'check-e2e-sources') {
    if (args.length !== 1) throw new Error('Unexpected E2E source check arguments.');
    stdout.write(`Docker E2E selection covers all ${checkE2eImageSources(cwd)} Go packages.\n`);
    return;
  }
  if (args[0] === 'check-acceptance-sources') {
    if (args.length !== 1) throw new Error('Unexpected acceptance source check arguments.');
    const { packages } = readTmtSources(cwd);
    stdout.write(`Pages acceptance selection reads all ${packages.length} Go packages.\n`);
    return;
  }
  if (args[0] === 'fetch-history') {
    fetchSelectionHistory(args.slice(1), { cwd });
    return;
  }
  const mainFull = args.length === 1 && args[0] === 'main-full';
  const full = mainFull || (args.length === 1 && args[0] === 'full');
  const seed = args.length === 1 && args[0] === 'seed';
  const queue = args[0] === 'merge-group';
  if (!full && !seed && !queue && args.length !== 2) {
    throw new Error('Expected exact base and head commit SHAs.');
  }
  let [base, head] = queue ? [undefined, args[1]] : args;
  const range = queue ? '..' : '...';
  let fallback;
  let selection;
  if (!full && !seed) {
    try {
      if (queue) {
        if (args.length !== 2 || !/^[a-f0-9]{40}$/.test(head ?? '')) {
          throw new Error('Expected an exact merge-group head SHA.');
        }
        // HEADGREEN may set the event base to a preceding, still-pending queue commit.
        // Anchor at fetched main so a later prose-only tip retains earlier native work.
        base = runPackedCommand('git', ['merge-base', '--all', ORIGIN_MAIN, head], {
          cwd,
          env: process.env,
        }).trim();
        // Multiple merge bases are ambiguous; readChangedCiSelection rejects them.
      }
      selection = readChangedCiSelection(base, head, cwd, range);
      if (queue && selection.paths.length === 0) {
        fallback = 'Merge-group diff is empty; using full verification.';
        selection = null;
      }
    } catch (error) {
      if (!queue) throw error;
      fallback = `Merge-group diff unreadable; using full verification. ${error.message}`;
    }
  }
  selection ??= { paths: [], areas: selectCiAreas([]), nativeScope: selectNativeScope([]) };
  // An empty or unreadable diff keeps the full queue. A group without native work stays `none`.
  const light =
    queue &&
    !fallback &&
    mainQueueIsLight((command) => runPackedCommand('git', command, { cwd, env: process.env }));
  const queueTests =
    light && selection.nativeScope !== 'none' ? selectQueueTests(selection.paths) : new Map();
  if (light && selection.nativeScope !== 'none')
    selection = {
      ...selection,
      nativeScope: queueTests.has('release') ? QUEUE_RELEASE_SCOPE : QUEUE_SCOPE,
    };
  if (full) selection.areas = { native: true };
  // Only pull requests run page-browser.yml; merge groups, seeds and full runs select none of it.
  const pullRequest = !queue && !seed && !full;
  // Shared or unknown inputs, or an unreadable diff, select every Pages browser job (fail safe).
  // Spec-tree changes select the specs that load them; the rest of the diff uses the ordinary rules.
  const colabSpecs = splitColabSpecChanges(pullRequest ? selection.paths : []);
  const colabFull =
    pullRequest && (Boolean(fallback) || colabSpecs.rest.some((path) => selectsColabFull(path)));
  let goTmtFallback;
  let tmtClosure;
  const tmtSources = () => {
    if (tmtClosure !== undefined) return tmtClosure;
    try {
      tmtClosure = readTmtSources(cwd);
    } catch (error) {
      goTmtFallback = lockfileDiagnosticExcerpt(error?.message ?? error);
      tmtClosure = null;
    }
    return tmtClosure;
  };
  const colabAcceptance =
    colabFull || (pullRequest && selectColabAcceptance(selection.paths, undefined, tmtSources));
  // The harness reads vectors the spec split owns, so it sees the whole diff.
  const colabHarness = colabFull || (pullRequest && selectColabHarness(selection.paths));
  let colabLockfileFallback;
  const colabWholeApp =
    colabFull ||
    (pullRequest &&
      selectColabApp(colabSpecs.rest, undefined, () =>
        colabAppLockfileAffectsSelection(
          base,
          head,
          cwd,
          (reason) => {
            colabLockfileFallback = reason;
          },
          parseLockfiles
        )
      ));
  const colabServed =
    colabFull ||
    (pullRequest && selectColabServed(colabSpecs.rest, () => colabWholeApp)) ||
    colabSpecs.specs.some((name) => COLAB_SERVED_SPECS.includes(name));
  // Empty means every spec: only a proven subset is named.
  const colabSkipped =
    colabWholeApp && !colabFull
      ? unaffectedColabSpecs(colabSpecs.rest).filter((name) => !colabSpecs.specs.includes(name))
      : [];
  const colabComponentSpecs = !colabWholeApp
    ? colabSpecs.specs
    : colabSkipped.length > 0
      ? [...defaultColabSpecGraph().specs.keys()].filter((name) => !colabSkipped.includes(name))
      : [];
  const colabApp = colabWholeApp || colabComponentSpecs.length > 0;
  // One smoke group only when nothing else of Pages is selected and the Go closure was readable.
  const colabSmoke =
    colabAcceptance &&
    !colabFull &&
    !colabHarness &&
    !colabApp &&
    !colabServed &&
    selectColabSmoke(selection.paths, undefined, tmtSources) &&
    !goTmtFallback;
  const runtimeProofProduct = (product) =>
    !seed &&
    (full ||
      selection.paths.some(
        (p) =>
          p.startsWith(`extensions/tmt-${product}/`) ||
          (product === 'remote' && p.startsWith('go/') && ownerOf(p) === 'tmt-remote') ||
          [
            'typescript/scripts/native-runtime-proof.mjs',
            'typescript/scripts/verify-native-artifact.mjs',
          ].includes(p)
      ));
  const remoteRuntimeProof = runtimeProofProduct('remote');
  const colabRuntimeProof = runtimeProofProduct('colab');
  const nativeNotices = !seed && !light && (full || selectNativeNotices(selection.paths));
  const wireContracts =
    !seed && (full || Boolean(fallback) || selectWireContracts(selection.paths));
  const browserUi =
    !seed &&
    !light &&
    (full ||
      selectBrowserUi(selection.paths, () => ciWorkflowAffectsBrowserUi(base, head, range, cwd)));
  const colabChrome = mainFull || (!seed && !full && !light && selectColabChrome(selection.paths));
  const colabPowerCut =
    mainFull ||
    (!seed && !full && !light && (Boolean(fallback) || selectColabPowerCut(selection.paths)));
  const colabWorker =
    mainFull ||
    (!seed && !full && !light && (Boolean(fallback) || selectColabWorker(selection.paths)));
  const colabContainer =
    mainFull ||
    (!seed && !full && !light && (Boolean(fallback) || selectColabContainer(selection.paths, cwd)));
  const evidence =
    (full || seed || fallback
      ? `### CI selection\n\n${fallback ?? (mainFull ? 'Complete trusted-main verification.' : full ? 'Weekly/manual retained-product verification.' : 'Main cache seed.')}\n`
      : renderSelectionEvidence({ base, head, range, ...selection })) +
    `\nPages browser PR selection (client, model, vectors or harness workflow): ${colabHarness}.\n` +
    `\nPages app component suite PR selection (app, client, browser UI, workflow or relevant lockfile): ${colabApp}.\n` +
    (colabSkipped.length > 0
      ? `\nPages component specs left out (no changed source in their graph): ${colabSkipped.join(', ')}.\n`
      : colabComponentSpecs.length > 0
        ? `\nPages component specs selected by import graph: ${colabComponentSpecs.join(', ')}.\n`
        : '') +
    (colabLockfileFallback
      ? `\nPages app lockfile fallback (keeping the suite selected): ${colabLockfileFallback}\n`
      : '') +
    `\nPages native served PR selection (serve surface, app inputs or served spec): ${colabServed}.\n` +
    `\nPages real-binary acceptance PR selection (server executables by build closure, served-page sources, or shared and unknown inputs): ${colabAcceptance}.\n` +
    `\nPages acceptance for this Core-only PR is one smoke group (the colab-acceptance label runs all eight): ${colabSmoke}.\n` +
    (colabFull ? '\nShared or unknown inputs select every Pages browser job.\n' : '') +
    (goTmtFallback
      ? `\nGo tmt build closure unreadable (keeping acceptance selected): ${goTmtFallback}\n`
      : '') +
    `\nPages cross-screen chrome spec selection (app suite inputs or native fallback chrome; required through Native package matrix): ${colabChrome}.\n` +
    `\nPages power-cut recovery (store, page, page owner, script or Go module inputs; required through Native package matrix): ${colabPowerCut}.\n` +
    `\nPages hosted share suite (Worker, Pages Go packages, suite or Go module inputs; required through Native package matrix): ${colabWorker}.\n` +
    `\nPages container recovery (image, app or Go build inputs; required through Native package matrix): ${colabContainer}.\n` +
    `\nBrowser UI gallery audits selection (leaf, tokens or closed build inputs; required through Native package matrix): ${browserUi}.\n` +
    `\nNative dependency notices selection: ${nativeNotices}.\n` +
    (light
      ? `\nLight merge queue: quick checks${[...queueTests]
          .map(([name, { path, rule }]) => `, all ${name} tests (${rule}: \`${path}\`)`)
          .join('')}. Main runs everything after the merge.\n`
      : '');
  stderr.write(evidence);
  if (summaryFile) appendFileSync(summaryFile, evidence);
  const { areas, nativeScope } = selection;
  // Ops and TUI Go paths keep the narrow native inventory but still need both Go test modes.
  const goTests = light
    ? queueTests.has('go')
    : nativeScope === 'full' || selection.paths.some((p) => p.startsWith('go/'));
  const checks = scopedChecks(nativeScope);
  const e2eShards = e2eShardFiles(nativeScope, checks.e2eFiles);
  const dockerE2e =
    e2eShards.some((files) => files.length > 0) &&
    (full || Boolean(fallback) || selectDockerE2e(selection.paths));
  const [firstShard, secondShard, thirdShard] = dockerE2e ? e2eShards : [[], [], []];
  stdout.write(
    `native=${areas.native}\n` +
      `colab_harness=${colabHarness}\n` +
      `colab_app=${colabApp}\n` +
      `colab_component_specs=${colabComponentSpecs.join(' ')}\n` +
      `colab_served=${colabServed}\n` +
      `colab_acceptance=${colabAcceptance}\n` +
      `colab_smoke=${colabSmoke}\n` +
      `colab_chrome=${colabChrome}\n` +
      `colab_container=${colabContainer}\n` +
      `colab_power_cut=${colabPowerCut}\n` +
      `colab_worker=${colabWorker}\n` +
      `browser_ui=${browserUi}\n` +
      `wire_contracts=${wireContracts}\n` +
      `native_notices=${nativeNotices}\n` +
      `remote_runtime_proof=${remoteRuntimeProof}\ncolab_runtime_proof=${colabRuntimeProof}\n` +
      `native_scope=${nativeScope}\n` +
      `go_tests=${goTests}\n` +
      `queue_workspace=${queueTests.has('workspace')}\n` +
      `scoped_native_tests=${checks.nativeTests.join(' ')}\n` +
      `scoped_unit_tests=${checks.unitTests}\n` +
      `docker_e2e=${dockerE2e}\n` +
      `e2e_shard_1=${firstShard.join(' ')}\n` +
      `e2e_shard_2=${secondShard.join(' ')}\n` +
      `e2e_shard_3=${thirdShard.join(' ')}\n`
  );
}

function main(args) {
  runCiScope(args, {
    cwd: fileURLToPath(new URL('../../', import.meta.url)),
    stdout: process.stdout,
    stderr: process.stderr,
    summaryFile: process.env.GITHUB_STEP_SUMMARY,
  });
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main(process.argv.slice(2));
}
