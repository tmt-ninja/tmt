// Selects which products the pre-merge release rehearsal packages (#1581). It reuses the component
// map for ownership and native release policy for product identities; ci-scope cannot own it
// because native release policy already imports ci-scope.
import { createHash, generateKeyPairSync } from 'node:crypto';
import { appendFileSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from 'node:fs';
import path, { resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { componentMap, readChangedCiSelection } from './ci-scope.mjs';
import { productOfComponent, DIGEST_PRICING } from './native-release-policy.mjs';
import {
  createReleaseRecord,
  parseIndexKeys,
  RELEASE_RECORD,
  releaseRecordBytes,
  SIGNING_KEY_ENV,
  SIGNING_PREFLIGHT_WORKFLOW,
  signaturePath,
  signingPreflight,
  takeIndexSigner,
  updateReleaseIndex,
  verifyIndexSignature,
} from './release-index.mjs';
// Inputs every active product's packaging depends on: dependency and toolchain pins, notice and
// dist configuration, ownership data, packaging and verification scripts, and the workflows and
// actions that run the prepare pipeline. Bundled frontend sources are deliberately absent: their
// own PR checks build them, and a frontend edit alone must not select a rehearsal.
const SHARED_INPUTS = new Set([
  'go/scripts/go-native-artifact.sh',
  'go/scripts/go-dist-plan.py',
  'go/scripts/go-dist-manifest.py',
  'go/scripts/archive/NATIVE-INSTALL.md',
  'typescript/scripts/bundled-license-policy.toml',
  'typescript/scripts/release-draft-assets.mjs',
  'dist-workspace.toml',
  'typescript/pnpm-lock.yaml',
  '.github/components.json',
  '.github/release-parity.json',
  '.github/workflows/native-release.yml',
  '.github/workflows/native-release-bundle.yml',
  '.github/workflows/native-release-prepare.yml',
  '.github/workflows/native-release-upgrade.yml',
  '.github/workflows/native-release-upgrade-prove.yml',
  '.github/workflows/release-rehearsal.yml',
]);
const SHARED_PATTERNS = [
  /^go\/cmd\/release-version\//,
  /^\.github\/actions\/(?:checkout-release-source|inject-release-version|setup-tooling|setup-go-toolchain|setup-node-toolchain|fill-tool-cache|fetch-pinned-archive|apt-install|warm-xcrun)\//,
  /^scripts\/(?:build-native-artifact|native-cargo|native-bootstrap|run-native-verification|retry-command)\.sh$/,
  /^typescript\/scripts\/(?:release-index|release-rehearsal(?:-[a-z-]+)?|native-application-schema|native-artifact-policy|native-runtime-proof|native-bootstrap|native-release-policy|generate-native-bootstrap|release-policy|release-version-injection|release-declaration|release-versions|verify-native-(?:artifact|bootstrap|notices|installation|extension-upgrade|driver-upgrade)|release-upgrade|publication-gates|publication-colab|colab-acceptance-report|verify-colab-app-entries|packed-command|cargo-workspace)\.mjs$/,
];
// These code and test owners exercise the real-archive CLI upgrade/skill-refresh proof.
// Trailing slashes select module descendants; file entries select only the named owner.
const CLI_UPGRADE_INPUTS = [
  'go/internal/adapters/release/upgrade_archive_test.go',
  'go/internal/adapters/release/upgrade_source_test.go',
  'go/internal/adapters/install/',
  'go/internal/adapters/skills/',
  'go/internal/cli/upgrade_entry.go',
  'go/internal/cli/upgrade_integrations.go',
  'go/internal/cli/upgrade_preview.go',
];
/** Released native products, from the component map and native release policy. */
export function activeProducts(map = componentMap()) {
  return map.components
    .filter(
      (component) =>
        component.package && component.release !== false && component.releaseStatus !== 'never'
    )
    .map((component) => productOfComponent(component.name))
    .sort();
}

/**
 * Products to rehearse for the changed paths: all active products for a shared release input (or an
 * empty path list, kept conservative), CLI for upgrade/skill-refresh owners, and products owning
 * changed version inputs or the fixed Digest pricing source.
 */
export function selectReleaseRehearsal(paths, map = componentMap()) {
  const all = activeProducts(map);
  if (
    paths.length === 0 ||
    paths.some((path) => SHARED_INPUTS.has(path) || SHARED_PATTERNS.some((p) => p.test(path)))
  )
    return all;
  const selected = new Set();
  for (const path of paths) {
    if (
      [
        'go/internal/pagecmd/VERSION',
        'go/scripts/build-colab.sh',
        'go/scripts/page-upgrade.go',
      ].includes(path) &&
      all.includes('page')
    )
      selected.add('page');
    if (path === 'go/internal/remotecmd/VERSION' && all.includes('remote')) selected.add('remote');
    if (path === 'go/cmd/tmt-driver-herdr/VERSION') {
      for (const name of ['cli', 'driver-herdr']) if (all.includes(name)) selected.add(name);
    }
    if (path === 'go/internal/ops/VERSION' && all.includes('ops')) selected.add('ops');
    if (
      (path === 'go/internal/digestcmd/VERSION' || path === DIGEST_PRICING.source) &&
      all.includes('digest')
    )
      selected.add('digest');
    if (
      all.includes('cli') &&
      CLI_UPGRADE_INPUTS.some((input) =>
        input.endsWith('/') ? path.startsWith(input) : path === input
      )
    )
      selected.add('cli');
  }
  return [...selected].sort();
}

function ensure(condition, message) {
  if (!condition) throw new Error(message);
}

// The `release` Environment's secrets reach only top-level jobs of the triggering workflow; a
// reusable workflow's job reads them empty even when it declares the Environment (#2496, #8057).
// These are the only steps that may name the signing key, as `[workflow, job, step]`.
export const SIGNING_KEY_STEPS = Object.freeze([
  ['native-release.yml', 'publish', 'Sign the release record'],
  ['native-release.yml', 'release-index', 'Advance the verified release index'],
  [SIGNING_PREFLIGHT_WORKFLOW, 'preflight', 'Sign and verify the preflight message'],
  ['release-signature-backfill.yml', 'backfill', 'Sign the records and write their sidecars'],
]);
const SIGNING_KEY_ENV_LINE = `          ${SIGNING_KEY_ENV}: \${{ secrets.${SIGNING_KEY_ENV} }}`;
/** The non-secret presence check every key step runs first: it names the variable, never its value. */
export const SIGNING_KEY_PRESENCE = [
  `        run: |`,
  `          if [ -z "\${${SIGNING_KEY_ENV}:-}" ]; then`,
  `            echo '${SIGNING_KEY_ENV} is empty in this job; nothing is signed or written.' >&2`,
  `            exit 1`,
  `          fi`,
].join('\n');

/**
 * Proves the signing key's placement from workflow text: every reference is the `env:` line or the
 * presence check of one of `SIGNING_KEY_STEPS`, whose job is a top-level `environment: release`
 * job of a workflow that is not `workflow_call`, and whose `run:` starts with the presence check.
 * `files` maps a path under `.github/` (workflows and actions) to its text.
 */
export function checkSigningKeyPlacement(files) {
  const presence = SIGNING_KEY_PRESENCE.split('\n').slice(1);
  const found = [];
  for (const [file, text] of Object.entries(files)) {
    ensure(
      !/secrets:\s*inherit/.test(text),
      `${file}: secrets: inherit would pass on the signing key`
    );
    if (!text.includes(SIGNING_KEY_ENV)) continue;
    const name = path.posix.basename(file);
    ensure(
      file === `workflows/${name}`,
      `${file}: only a top-level workflow job may name ${SIGNING_KEY_ENV}`
    );
    ensure(
      !/\bworkflow_call(?:\s*:|(?=[,\]]))/.test(text),
      `${file}: a workflow_call workflow never receives ${SIGNING_KEY_ENV}`
    );
    const lines = text.split('\n');
    lines.forEach((line, index) => {
      // A comment delivers nothing; every other mention is attributed to its job and step.
      if (!line.includes(SIGNING_KEY_ENV) || /^\s*#/.test(line)) return;
      const before = lines.slice(0, index).reverse();
      const job = before.map((row) => /^ {2}([\w-]+):\s*$/.exec(row)?.[1]).find(Boolean);
      const start = before.find((row) => /^ {6}- /.test(row));
      const step = start && /^ {6}- name: (.+)$/.exec(start)?.[1];
      const label = `${file}: ${job ?? '?'} / ${step ?? '?'}`;
      ensure(
        SIGNING_KEY_STEPS.some(([w, j, s]) => w === name && j === job && s === step),
        `${label} names ${SIGNING_KEY_ENV} outside the signing steps`
      );
      if (line === SIGNING_KEY_ENV_LINE) found.push([name, job, step]);
      else
        ensure(
          presence.includes(line),
          `${label} uses ${SIGNING_KEY_ENV} beyond its env and presence check`
        );
    });
  }
  const sorted = (list) => JSON.stringify(list.map((entry) => entry.join(' / ')).sort());
  ensure(
    sorted(found) === sorted(SIGNING_KEY_STEPS),
    `${SIGNING_KEY_ENV} reaches ${JSON.stringify(found)}, not exactly ${JSON.stringify(SIGNING_KEY_STEPS)}`
  );
  for (const [name, job, step] of SIGNING_KEY_STEPS) {
    const body = files[`workflows/${name}`].split(`\n  ${job}:\n`)[1].split(/\n {2}[\w-]+:\n/)[0];
    ensure(
      /^ {4}environment: release$/m.test(body),
      `${name}: ${job} is not a release-Environment job`
    );
    ensure(!/^ {4}uses:/m.test(body), `${name}: ${job} calls a reusable workflow`);
    const stepBody = body.split(`\n      - name: ${step}\n`)[1].split('\n      - ')[0];
    ensure(
      stepBody.includes(`${SIGNING_KEY_ENV_LINE}\n${SIGNING_KEY_PRESENCE}\n`),
      `${name}: ${job} / ${step} does not start with the signing key presence check`
    );
  }
  return found;
}

/** The workflows and actions under `.github/`, keyed by their path below it. */
export function readGithubYaml(root) {
  const github = path.join(root, '.github');
  return Object.fromEntries(
    readdirSync(github, { recursive: true })
      .filter((file) => /^(workflows|actions)\/.*\.ya?ml$/.test(file.split(path.sep).join('/')))
      .map((file) => [
        file.split(path.sep).join('/'),
        readFileSync(path.join(github, file), 'utf8'),
      ])
  );
}

/** A throwaway Ed25519 key made in this process: never written, uploaded or passed on. */
function throwawayIndexKey() {
  const { privateKey, publicKey } = generateKeyPairSync('ed25519');
  const raw = Buffer.from(publicKey.export({ format: 'jwk' }).x, 'base64url');
  const entry = {
    keyId: createHash('sha256').update(raw).digest('hex').slice(0, 16),
    publicKey: raw.toString('base64url'),
    state: 'active',
  };
  return { pem: privateKey.export({ format: 'pem', type: 'pkcs8' }), entry };
}

/**
 * Rehearses release-index signing (#8009) on a prepared bundle with a throwaway key: the record
 * and the channel pointer are signed through the same writer production uses (an in-memory index
 * stands in for the branch), then the local verifier must accept both sidecars and refuse tampered
 * pointer bytes, tampered record bytes, a swapped kind and a wrong key. Only public data is written
 * to `output`: the signed documents, their sidecars and the throwaway public key list.
 */
export function rehearseIndexSigning({ product, directory, output, sourceSha }) {
  const manifest = JSON.parse(readFileSync(path.join(directory, 'dist-manifest.json'), 'utf8'));
  const tag = manifest.announcement_tag;
  const recordBytes = releaseRecordBytes(
    createReleaseRecord({ product, tag, releaseId: 1, sourceSha, directory })
  );
  const key = throwawayIndexKey();
  const keysBytes = Buffer.from(`${JSON.stringify({ schemaVersion: 1, keys: [key.entry] })}\n`);
  const keys = parseIndexKeys(keysBytes);
  const signer = takeIndexSigner({ env: { [SIGNING_KEY_ENV]: key.pem }, readKeys: () => keys });
  // The preflight takes its own copy of the key, as its workflow's step does.
  const preflightEnv = { [SIGNING_KEY_ENV]: key.pem };
  key.pem = null;
  const documents = new Map();
  let pending = [];
  let tip = 1;
  const indexApi = {
    readTip: () => ({ sha: String(tip).padStart(40, '0'), tree: 'f'.repeat(40) }),
    readFile: (_tip, file) => documents.get(file) ?? null,
    createCommit: (_tip, entries) => {
      pending = entries;
      return 'e'.repeat(40);
    },
    advance: () => {
      tip += 1;
      for (const entry of pending) documents.set(entry.path, entry.bytes);
      return 'updated';
    },
  };
  updateReleaseIndex({ api: indexApi, recordBytes, signer });
  const files = new Map([
    [RELEASE_RECORD, recordBytes],
    [signaturePath(RELEASE_RECORD), signer.sign('record', recordBytes)],
    ...documents,
    ['index-keys.json', keysBytes],
  ]);
  const [pointerPath] = [...documents.keys()].filter((file) => file.endsWith('.json'));
  const pointer = documents.get(pointerPath);
  const verify = (kind, bytes, signatureBytes, pinned = keys) =>
    verifyIndexSignature({ kind, bytes, signatureBytes, keys: pinned, requireActive: true });
  const refuses = (name, run) => {
    try {
      run();
    } catch (error) {
      return { check: name, refused: true, reason: error.message };
    }
    throw new Error(`Index signing rehearsal accepted ${name}`);
  };
  const flip = (bytes) => {
    const copy = Buffer.from(bytes);
    copy[copy.length - 2] ^= 1;
    return copy;
  };
  const recordSignature = files.get(signaturePath(RELEASE_RECORD));
  const pointerSignature = documents.get(signaturePath(pointerPath));
  const otherKeys = parseIndexKeys(
    Buffer.from(JSON.stringify({ schemaVersion: 1, keys: [throwawayIndexKey().entry] }))
  );
  const report = {
    product,
    tag,
    keyId: signer.keyId,
    sequence: JSON.parse(pointer.toString()).sequence,
    accepted: [
      { check: 'record', keyId: verify('record', recordBytes, recordSignature) },
      { check: 'pointer', keyId: verify('pointer', pointer, pointerSignature) },
      {
        check: 'preflight',
        keyId: signingPreflight({ env: preflightEnv, readKeys: () => keys }),
      },
    ],
    refused: [
      refuses('tampered pointer bytes', () => verify('pointer', flip(pointer), pointerSignature)),
      refuses('tampered record bytes', () => verify('record', flip(recordBytes), recordSignature)),
      refuses('pointer signature as record', () => verify('record', pointer, pointerSignature)),
      refuses('wrong key', () => verify('record', recordBytes, recordSignature, otherKeys)),
      refuses('missing signing key', () => takeIndexSigner({ env: {}, readKeys: () => keys })),
      refuses('unpinned signing key', () =>
        takeIndexSigner({
          env: { [SIGNING_KEY_ENV]: throwawayIndexKey().pem },
          readKeys: () => keys,
        })
      ),
    ],
  };
  for (const [file, bytes] of files) {
    mkdirSync(path.dirname(path.join(output, file)), { recursive: true });
    writeFileSync(path.join(output, file), bytes);
  }
  writeFileSync(
    path.join(output, 'signing-rehearsal.json'),
    `${JSON.stringify(report, null, 2)}\n`
  );
  return { report, files: [...files.keys()] };
}

export function runReleaseRehearsal(args, { cwd, stdout, stderr, summaryFile }) {
  const report = (text) => {
    stderr.write(text);
    if (summaryFile) appendFileSync(summaryFile, text);
  };
  if (args.length === 1 && args[0] === 'all') {
    const products = activeProducts();
    stdout.write(
      `release_rehearsal=${products.length > 0}\nrelease_rehearsal_products=${JSON.stringify(products)}\n`
    );
    return;
  }
  if (args[0] === 'sign') {
    if (args.length !== 5)
      throw new Error('Usage: release-rehearsal.mjs sign <product> <bundle> <output> <sha>');
    const placement = checkSigningKeyPlacement(readGithubYaml(cwd));
    const { report: result, files } = rehearseIndexSigning({
      product: args[1],
      directory: args[2],
      output: args[3],
      sourceSha: args[4],
    });
    report(
      `### Release index signing rehearsal: ${result.tag}\n\nThrowaway key \`${result.keyId}\`; pointer sequence ${result.sequence}.\n\n${[
        ...placement.map(
          ([file, job, step]) =>
            `- key step: ${file} / ${job} / ${step} (top-level, environment: release)`
        ),
        ...result.accepted.map(({ check }) => `- accepted: ${check} signature`),
        ...result.refused.map(({ check, reason }) => `- refused: ${check} (${reason})`),
        `- signed artifacts: ${files.map((file) => `\`${file}\``).join(', ')}`,
      ].join('\n')}\n`
    );
    return;
  }
  if (args.length !== 3 || args[0] !== 'select')
    throw new Error('Usage: release-rehearsal.mjs select <base> <head> | all | sign ...');
  const { paths } = readChangedCiSelection(args[1], args[2], cwd);
  const products = selectReleaseRehearsal(paths);
  report(
    `### Release rehearsal selection\n\n${
      products.length
        ? `Rehearsing ${products.join(', ')} on the three native targets.`
        : 'No release input changed; no rehearsal selected.'
    }\n`
  );
  stdout.write(
    `release_rehearsal=${products.length > 0}\nrelease_rehearsal_products=${JSON.stringify(products)}\n`
  );
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  try {
    runReleaseRehearsal(process.argv.slice(2), {
      cwd: fileURLToPath(new URL('../../', import.meta.url)),
      stdout: process.stdout,
      stderr: process.stderr,
      summaryFile: process.env.GITHUB_STEP_SUMMARY,
    });
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
