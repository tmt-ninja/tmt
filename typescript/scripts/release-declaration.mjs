// Generated extension metadata. Source inputs belong to the captured component map, not archives.
import assert from 'node:assert/strict';
import { appendFileSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { parseComponentMap } from './ci-scope.mjs';
import { componentOfProduct, productOfTag } from './native-release-policy.mjs';
import {
  compareVersions,
  isMinimumReleaseVersion,
  publishedReleases,
  versionOfTag,
} from './release-versions.mjs';
import { boundedCliAncestry } from './release-upgrade.mjs';
import { createReleaseReader } from './release-cut-read.mjs';
import { withReleaseSourceAtRef } from './release-source-at-ref.mjs';
import { runPackedCommand } from './packed-command.mjs';
import { readBoundedFile } from './native-artifact-policy.mjs';

export const DECLARATION_SUPPORT = 'cb5ca3d09c584dc78d333b548208a2ca90498cb0';
// The merge commit (#4804) that taught the installer to admit and read messageProtocols; an older
// installer rejects the unknown key, so a component that authors it needs a CLI containing this.
export const MESSAGE_PROTOCOLS_SUPPORT = 'd099e0a140ae194bbfe5f7eb52480919027fac2f';
export const DECLARATION_FILE = 'TMT-USES.json';
export const DECLARATION_OUTPUT = `rust/target/native-declaration/${DECLARATION_FILE}`;
const MARKER = 'tmt-release-cli';
const SHA = /^[a-f0-9]{40}$/;
const EXTENSIONS = new Set(['ops', 'digest', 'remote', 'page']);
export const declarationAncestry = boundedCliAncestry;

export const declaresMinimumCli = (product) => EXTENSIONS.has(product);

/** One tag snapshot and one containment query per floor, shared by this captured plan's products. */
export function gitDeclarationAncestry(git) {
  let tags;
  const containing = new Map();
  return (cli, floor) => {
    if (!tags) {
      const rows = git([
        'for-each-ref',
        '--format=%(refname:strip=2)%09%(objectname)%09%(*objectname)%09%(objecttype)%09%(*objecttype)',
        'refs/tags/v*',
      ]);
      tags = new Map(
        rows
          .split('\n')
          .filter(Boolean)
          .map((row) => {
            const [name, object, peeled, type, peeledType] = row.split('\t');
            // Git's starred fields recursively peel annotated tags. Non-commit tags cannot supply a CLI.
            return [
              name,
              type === 'commit' ? object : peeledType === 'commit' ? peeled : undefined,
            ];
          })
      );
    }
    const sha = tags.get(cli.tag_name);
    assert(SHA.test(sha ?? ''), 'Missing supporting CLI tag commit.');
    if (!containing.has(floor))
      containing.set(
        floor,
        new Set(git(['tag', '--contains', floor, '--list', 'v*']).split('\n').filter(Boolean))
      );
    return {
      sha,
      status: containing.get(floor).has(cli.tag_name)
        ? floor === sha
          ? 'identical'
          : 'ahead'
        : 'behind',
    };
  };
}

export function declarationSource(cut, root = process.cwd()) {
  return withReleaseSourceAtRef(
    cut,
    (source) =>
      parseComponentMap(readFileSync(join(source, '.github/components.json'), 'utf8'), {
        historical: true,
      }),
    { root }
  );
}

function floors(map, product) {
  const component = componentOfProduct(map, product);
  const registration = component.requiresCliSha;
  assert(SHA.test(registration ?? ''), 'Extension declaration needs its product registration SHA.');
  return [
    ...new Set([
      DECLARATION_SUPPORT,
      registration,
      ...(component.messageProtocols ? [MESSAGE_PROTOCOLS_SUPPORT] : []),
    ]),
  ];
}

function supportingCli(cli, map, product, observeCli) {
  let sha;
  for (const floor of floors(map, product)) {
    const observation = observeCli(cli, floor);
    assert(SHA.test(observation?.sha ?? ''), 'Missing supporting CLI tag commit.');
    assert(
      ['ahead', 'behind', 'identical', 'diverged'].includes(observation.status),
      'Unknown CLI ancestry.'
    );
    if (sha) assert.equal(observation.sha, sha, 'CLI tag moved during resolution.');
    if (!['ahead', 'identical'].includes(observation.status)) return null;
    sha = observation.sha;
  }
  return sha;
}

/** Select once at allocation; a later, lower-version publication must not change this cut. */
export function resolveDeclaration({ map, product, cut, releases, observeCli }) {
  if (!declaresMinimumCli(product)) return null;
  assert(SHA.test(cut ?? ''), 'Declaration needs an exact cut.');
  for (const cli of publishedReleases(releases, 'cli')
    .reverse()
    .filter((release) => release.draft === false)) {
    const version = versionOfTag(cli.tag_name, 'cli');
    if (!isMinimumReleaseVersion(version)) continue;
    const sha = supportingCli(cli, map, product, observeCli);
    if (sha) {
      const record = { schema: 1, cut, product, cli: { tag: cli.tag_name, version, sha } };
      return verifyDeclaration({ record, map, product, cut, releases, observeCli });
    }
  }
  throw new Error(
    `minimum-cli-unpublished: ${product} needs a published CLI containing product registration and ${DECLARATION_SUPPORT}.`
  );
}

/** Frozen validation reads only the publications named by captured source/metadata. */
export function readDeclarationReleases({ record, map, product, cut, readRelease }) {
  if (!declaresMinimumCli(product)) return [];
  declarationBytes({ record, map, product, cut });
  const tags = new Set([
    record.cli.tag,
    ...(componentOfProduct(map, product).uses ?? []).map(
      (use) => `tmt-${use.extension}-v${use.requires.slice(2)}`
    ),
  ]);
  return [...tags].map((tag) => readRelease(tag)).filter((release) => release !== null);
}

class UnpublishedMinimumCli extends Error {}

/** Tagless preparation checks only tags containing both floors, oldest version first. */
export function captureDeclaration({ map, product, cut, git, readRelease }) {
  if (!declaresMinimumCli(product)) return null;
  const required = floors(map, product);
  // The null Git object explicitly reserves the Pages floor until the main squash.
  // Never translate a failed Git lookup for a real registration into a missing publication.
  if (
    product === 'page' &&
    componentOfProduct(map, product).predecessor === 'colab' &&
    required.includes('0'.repeat(40))
  )
    throw new UnpublishedMinimumCli(
      'minimum-cli-unpublished: page awaits its registration on main.'
    );
  const containing = required.map(
    (floor) =>
      new Set(git(['tag', '--contains', floor, '--list', 'v*']).trim().split('\n').filter(Boolean))
  );
  const candidates = [...containing[0]]
    .filter((tag) => containing.every((tags) => tags.has(tag)))
    .filter(
      (tag) => productOfTag(tag) === 'cli' && isMinimumReleaseVersion(versionOfTag(tag, 'cli'))
    )
    .sort((left, right) => compareVersions(versionOfTag(left, 'cli'), versionOfTag(right, 'cli')));
  const observeCli = gitDeclarationAncestry(git);
  for (const tag of candidates) {
    const cli = readRelease(tag);
    if (cli === null) continue;
    assert(cli.tag_name === tag && typeof cli.draft === 'boolean', 'Invalid CLI release metadata.');
    if (cli.draft) continue;
    const sha = supportingCli(cli, map, product, observeCli);
    if (!sha) continue;
    const record = {
      schema: 1,
      cut,
      product,
      cli: { tag, version: versionOfTag(tag, 'cli'), sha },
    };
    const releases = readDeclarationReleases({
      record,
      map,
      product,
      cut,
      readRelease: (requested) => (requested === tag ? cli : readRelease(requested)),
    });
    return verifyDeclaration({ record, map, product, cut, releases, observeCli });
  }
  throw new UnpublishedMinimumCli(
    `minimum-cli-unpublished: ${product} needs a published CLI containing both declaration floors.`
  );
}

function recheckSelection(context, record) {
  const releases = readDeclarationReleases({ ...context, record });
  return verifyDeclaration({ ...context, record, releases });
}

/** Only the non-publishing matrix can return a refusal instead of aborting capture. */
export function captureInjectionDeclarations({ products, ...input }) {
  assert.deepEqual(
    [...products].sort(),
    ['cli', 'driver-herdr', ...EXTENSIONS].sort(),
    'Unknown or missing injection product.'
  );
  const records = {};
  for (const product of products) {
    if (!declaresMinimumCli(product)) {
      records[product] = null;
      continue;
    }
    const context = { ...input, product };
    let record;
    try {
      record = captureDeclaration(context);
    } catch (error) {
      if (!(error instanceof UnpublishedMinimumCli)) throw error;
      records[product] = { error: 'minimum-cli-unpublished' };
      continue;
    }
    records[product] = recheckSelection(context, record);
  }
  return records;
}

export function declarationMarker(record) {
  return record ? `\n<!-- ${MARKER}: ${JSON.stringify(record)} -->\n` : '';
}

export function readDeclarationMarker(body = '') {
  const lines = body.split('\n').filter((line) => line.includes(`<!-- ${MARKER}:`));
  assert(lines.length <= 1, 'Duplicate frozen CLI declaration metadata.');
  if (!lines.length) return null;
  const match = new RegExp(`^<!-- ${MARKER}: (.+) -->$`).exec(lines[0]);
  assert(match, 'Malformed frozen CLI declaration metadata.');
  return JSON.parse(match[1]);
}

/** Recheck the frozen publication, not whichever CLI would be chosen from today's catalogue. */
export function verifyDeclaration({ record, map, product, cut, releases, observeCli }) {
  if (!declaresMinimumCli(product)) {
    assert.equal(record, null, 'Only extensions carry a CLI declaration.');
    return null;
  }
  declarationBytes({ record, map, product, cut });
  const cli = releases.find(
    (release) => release.draft === false && release.tag_name === record.cli.tag
  );
  assert(cli, `minimum-cli-unpublished: ${record.cli.tag} is not published.`);
  assert.equal(
    supportingCli(cli, map, product, observeCli),
    record.cli.sha,
    'Frozen CLI no longer contains the declaration floor.'
  );
  const uses = componentOfProduct(map, product).uses ?? [];
  for (const use of uses) {
    assert(
      releases.some(
        (release) =>
          release.draft === false &&
          release.tag_name === `tmt-${use.extension}-v${use.requires.slice(2)}`
      ),
      `uses-unpublished: ${use.extension} ${use.requires} is not published.`
    );
  }
  return record;
}

/** The source's authored uses and message protocols are preserved; the CLI minimum is always generated. */
export function declarationBytes({ record, map, product, cut }) {
  assert.deepEqual(Object.keys(record ?? {}).sort(), ['cli', 'cut', 'product', 'schema']);
  assert.equal(record.schema, 1);
  assert.equal(record.cut, cut, 'Declaration cut changed.');
  assert.equal(record.product, product, 'Declaration product changed.');
  assert.deepEqual(Object.keys(record.cli ?? {}).sort(), ['sha', 'tag', 'version']);
  assert(SHA.test(record.cli.sha ?? ''), 'Frozen CLI needs an exact tag commit.');
  assert.equal(versionOfTag(record.cli.tag, 'cli'), record.cli.version);
  assert(
    isMinimumReleaseVersion(record.cli.version),
    'Frozen CLI minimum must be a published release version.'
  );
  assert(Buffer.byteLength(`>=${record.cli.version}`) <= 64, 'CLI minimum exceeds 64 bytes.');
  const component = componentOfProduct(map, product);
  const uses = component.uses ?? [];
  const bytes = Buffer.from(
    `${JSON.stringify(
      {
        version: 1,
        requiresCli: `>=${record.cli.version}`,
        ...(component.messageProtocols ? { messageProtocols: component.messageProtocols } : {}),
        uses,
      },
      null,
      2
    )}\n`
  );
  assert(bytes.length <= 4096, 'Generated extension declaration exceeds 4 KiB.');
  return bytes;
}

export function writeDeclaration(root, snapshot, map) {
  if (!snapshot.declaration) return;
  assert(
    !Object.keys(snapshot.hashes).some((file) => file.split('/').at(-1) === DECLARATION_FILE),
    'TMT-USES.json must be generated, never source-copied.'
  );
  const file = join(root, DECLARATION_OUTPUT);
  mkdirSync(dirname(file), { recursive: true });
  writeFileSync(file, declarationBytes({ record: snapshot.declaration, map, ...snapshot }));
}

export function verifyDeclarationBytes(file, snapshot, map) {
  if (!snapshot.declaration) return;
  assert.deepEqual(
    readBoundedFile(file, 4096),
    declarationBytes({ record: snapshot.declaration, map, ...snapshot }),
    'Extension declaration differs from generated bytes.'
  );
}

// A bounded REST read and exact-ref source data only; no captured code is executed.
if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  try {
    const [product, cutArg, tag = '', expectedProduct] = process.argv.slice(2);
    if (product === 'verify' || product === 'generate') {
      const root = resolve(cutArg);
      const snapshot = JSON.parse(readFileSync(tag, 'utf8'));
      assert.equal(
        snapshot.product,
        expectedProduct,
        'Packaging product differs from captured cut.'
      );
      if (declaresMinimumCli(expectedProduct))
        assert(snapshot.declaration, 'Extension packaging needs frozen CLI metadata.');
      const map = parseComponentMap(readFileSync(join(root, '.github/components.json'), 'utf8'));
      if (product === 'generate') writeDeclaration(root, snapshot, map);
      verifyDeclarationBytes(join(root, DECLARATION_OUTPUT), snapshot, map);
    } else {
      assert(
        ['all', 'cli', 'driver-herdr', ...EXTENSIONS].includes(product),
        'Unknown declaration product.'
      );
      const cut = cutArg || process.env.GITHUB_SHA;
      let selection = null;
      if (product === 'all' || declaresMinimumCli(product)) {
        const map = declarationSource(cut);
        const reader = createReleaseReader({
          repository: process.env.GITHUB_REPOSITORY,
          token: process.env.GH_TOKEN,
        });
        const observeCli = declarationAncestry({ repository: process.env.GITHUB_REPOSITORY });
        const git = (args) =>
          runPackedCommand('git', args, { cwd: process.cwd(), env: process.env }).trimEnd();
        const input = { map, cut, git, readRelease: reader.byTag, observeCli };
        if (product === 'all') {
          assert(
            !tag && !process.env.TMT_RELEASE_DECLARATION,
            'Injection capture must be tagless.'
          );
          // Only the workflow checkout includes the rehearsal selector, not the verifier image.
          const { activeProducts } = await import('./release-rehearsal.mjs');
          selection = captureInjectionDeclarations({ ...input, products: activeProducts(map) });
        } else {
          const context = { ...input, product };
          const record = process.env.TMT_RELEASE_DECLARATION
            ? JSON.parse(process.env.TMT_RELEASE_DECLARATION)
            : tag
              ? readDeclarationMarker(reader.byTag(tag)?.body)
              : captureDeclaration(context);
          selection = recheckSelection(context, record);
        }
      }
      const value = JSON.stringify(selection);
      if (process.env.GITHUB_OUTPUT)
        appendFileSync(
          process.env.GITHUB_OUTPUT,
          `${product === 'all' ? 'declarations' : 'declaration'}=${value}\n`
        );
      console.log(value);
    }
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
