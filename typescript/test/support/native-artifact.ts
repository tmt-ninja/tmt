import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { createHash, createPrivateKey, createPublicKey, sign as cryptoSign } from 'node:crypto';
import path from 'node:path';
import * as tar from 'tar';
import { writeExecutable } from './executable-fixture.mjs';

// The archive's file list has one owner, the artifact policy the release
// verifiers use; fixtures build from it rather than copying it.
const { runtimeFiles, companionFiles } = (await import(
  new URL('../../scripts/native-artifact-policy.mjs', import.meta.url).href
)) as unknown as {
  runtimeFiles: (
    product?: 'cli' | 'ops' | 'digest' | 'remote' | 'colab' | 'page' | 'driver-herdr'
  ) => string[];
  companionFiles: (
    product?: 'cli' | 'ops' | 'digest' | 'remote' | 'colab' | 'page' | 'driver-herdr'
  ) => string[];
};

// An archive install needs a signed release record beside the archive (#8127). Test CLIs are
// rehearsal builds (`go/scripts/build-cli.sh --rehearsal`) that also trust the throwaway key of a
// `*.test-only-seed` file; the fixtures sign with it. No seed means the CLI is not a rehearsal
// build, so no record is written and an archive install refuses, as it should.
const { releaseRecordBytes, indexSignatureBytes, indexSignatureMessage, RELEASE_TARGETS } =
  (await import(new URL('../../scripts/release-index.mjs', import.meta.url).href)) as unknown as {
    releaseRecordBytes: (record: object) => Buffer;
    indexSignatureBytes: (input: { keyId: string; signature: Uint8Array }) => Buffer;
    indexSignatureMessage: (kind: 'record', bytes: Uint8Array) => Buffer;
    RELEASE_TARGETS: readonly string[];
  };
const { archivePrefix } = (await import(
  new URL('../../scripts/native-release-policy.mjs', import.meta.url).href
)) as unknown as { archivePrefix: (product: string) => string };

export const REHEARSAL_SEED_ENV = 'TMT_TEST_REHEARSAL_SEED';

function rehearsalSeedPath(): string {
  return process.env[REHEARSAL_SEED_ENV] ?? path.resolve('../go/bin/rehearsal.test-only-seed');
}

/** The test CLI's throwaway signer, or null when the CLI under test is not a rehearsal build. */
function rehearsalSigner(): { keyId: string; sign: (message: Uint8Array) => Buffer } | null {
  const file = rehearsalSeedPath();
  if (!existsSync(file)) return null;
  const seed = Buffer.from(readFileSync(file, 'utf8').trim(), 'base64url');
  if (seed.length !== 32) throw new Error('The rehearsal test seed is not 32 bytes.');
  const privateKey = createPrivateKey({
    key: Buffer.concat([Buffer.from('302e020100300506032b657004220420', 'hex'), seed]),
    format: 'der',
    type: 'pkcs8',
  });
  const raw = Buffer.from(
    createPublicKey(privateKey).export({ format: 'jwk' }).x as string,
    'base64url'
  );
  return {
    keyId: createHash('sha256').update(raw).digest('hex').slice(0, 16),
    sign: (message) => cryptoSign(null, message, privateKey),
  };
}

/**
 * Writes the signed record and sidecar for an artifact fixture beside its archive and manifest.
 * The record names the fixture's real bytes under the release's canonical names; the targets the
 * test never installs carry placeholder assets. A version a release record cannot carry gets none.
 */
function writeFixtureRecord(
  directory: string,
  product: string,
  version: string,
  target: string,
  archive: string,
  manifest: string
): void {
  const signer = rehearsalSigner();
  if (signer === null) return;
  const tag = product === 'cli' ? `v${version}` : `tmt-${product}-v${version}`;
  const asset = (name: string, bytes: Uint8Array) => ({
    name,
    url: `https://github.com/tmt-ninja/tmt/releases/download/${tag}/${name}`,
    size: bytes.length,
    sha256: createHash('sha256').update(bytes).digest('hex'),
  });
  let record: Buffer;
  try {
    record = releaseRecordBytes({
      schemaVersion: 1,
      product,
      version,
      tag,
      releaseId: 1,
      sourceSha: 'a'.repeat(40),
      manifest: asset('dist-manifest.json', readFileSync(manifest)),
      archives: Object.fromEntries(
        RELEASE_TARGETS.map((name) => {
          const archiveName = `${archivePrefix(product)}-${name}.tar.gz`;
          return [
            name,
            asset(archiveName, name === target ? readFileSync(archive) : Buffer.from(archiveName)),
          ];
        })
      ),
    });
  } catch {
    return;
  }
  writeFileSync(path.join(directory, 'tmt-release-record.json'), record);
  writeFileSync(
    path.join(directory, 'tmt-release-record.json.sig'),
    indexSignatureBytes({
      keyId: signer.keyId,
      signature: signer.sign(indexSignatureMessage('record', record)),
    })
  );
}

export type ArtifactFixture = {
  readonly archive: string;
  readonly manifest: string;
  readonly version: string;
  readonly target: string;
};

export type ArtifactSources = {
  readonly root: string;
  /** Override the synthetic installation note, for archive-local fixture configuration. */
  readonly installationNote?: string;
  /** Current Pages archives carry plain files; historical fixtures may omit this tree. */
  readonly hosted?: Readonly<Record<string, string>>;
  readonly cli?: {
    readonly executable: string;
    /**
     * Where the build's companions are, by default beside `executable`; `null` builds a
     * published archive from before companions existed, such as CLI 5.0.0-alpha.39.
     */
    readonly companions?: string | null;
  };
};

export function nativeTarget(): string {
  const architecture =
    process.arch === 'arm64' ? 'aarch64' : process.arch === 'x64' ? 'x86_64' : null;
  const platform =
    process.platform === 'darwin'
      ? 'apple-darwin'
      : process.platform === 'linux'
        ? 'unknown-linux-musl'
        : null;
  if (architecture === null || platform === null)
    throw new Error(`Unsupported native test target: ${process.arch}-${process.platform}`);
  return `${architecture}-${platform}`;
}

export async function createArtifact(
  sources: ArtifactSources,
  version: string,
  executableSuffix: Uint8Array = new Uint8Array(),
  product: 'cli' | 'ops' | 'digest' | 'remote' | 'colab' | 'page' | 'driver-herdr' = 'cli',
  /** An extension's agent-skills tree, by path under `skills/`. */
  skills: Record<string, string> = {},
  archiveName?: string,
  /** An extension's optional `TMT-USES.json` declaration of uses of other extensions. */
  uses?: string
): Promise<ArtifactFixture> {
  const target = nativeTarget();
  const name = archiveName ?? `${product}-${version}-${target}.tar.gz`;
  const fixtureRoot = path.join(sources.root, 'native archive inputs with spaces', product);
  const tree = path.join(fixtureRoot, 'tree');
  const root = path.join(tree, name.slice(0, -'.tar.gz'.length));
  const archive = path.join(fixtureRoot, name);
  const manifest = path.join(fixtureRoot, 'manifest.json');
  mkdirSync(root, { recursive: true });
  const executableName = product === 'cli' ? 'tmt' : `tmt-${product}`;
  // Extensions are built independently. Never substitute the CLI for a missing one.
  const source =
    product === 'cli'
      ? sources.cli?.executable
      : product === 'ops' || product === 'remote'
        ? path.resolve(`../go/bin/tmt-${product}`)
        : path.resolve(`../rust/target/debug/tmt-${product}`);
  if (source === undefined) throw new Error(`Missing ${product} executable for artifact fixture.`);
  const executable = path.join(root, executableName);
  writeExecutable(executable, Buffer.concat([readFileSync(source), executableSuffix]));
  writeFileSync(path.join(root, 'LICENSE'), 'MIT\n');
  writeFileSync(
    path.join(root, 'NATIVE-INSTALL.md'),
    sources.installationNote ?? 'Native local installation fixture.\n'
  );
  writeFileSync(path.join(root, 'THIRD-PARTY-NOTICES.txt'), 'Synthetic test notice fixture.\n');
  // A companion (the CLI's Herdr driver) comes from the same build as the
  // executable, as in a release archive.
  const companions = sources.cli?.companions === null ? [] : companionFiles(product);
  for (const companion of companions) {
    const built = sources.cli?.companions ?? path.dirname(source);
    writeExecutable(path.join(root, companion), readFileSync(path.join(built, companion)), 0o755);
  }
  for (const [file, content] of Object.entries(skills)) {
    mkdirSync(path.dirname(path.join(root, 'skills', file)), { recursive: true });
    writeFileSync(path.join(root, 'skills', file), content);
  }
  for (const [file, content] of Object.entries(sources.hosted ?? {})) {
    mkdirSync(path.dirname(path.join(root, 'dist-hosted', file)), { recursive: true });
    writeFileSync(path.join(root, 'dist-hosted', file), content);
  }
  if (uses !== undefined) writeFileSync(path.join(root, 'TMT-USES.json'), uses);
  await tar.c({ cwd: tree, file: archive, gzip: true }, [path.basename(root)]);
  const checksum = createHash('sha256').update(readFileSync(archive)).digest('hex');
  writeFileSync(
    manifest,
    `${JSON.stringify({
      artifacts: {
        [name]: {
          kind: 'executable-zip',
          name,
          target_triples: [target],
          checksums: { sha256: checksum },
          // cargo-dist declares an included directory as one asset.
          assets: [
            ...runtimeFiles(product),
            ...companions,
            ...(Object.keys(skills).length > 0 ? ['skills'] : []),
            ...(Object.keys(sources.hosted ?? {}).length > 0 ? ['dist-hosted'] : []),
            ...(uses === undefined ? [] : ['TMT-USES.json']),
          ].map((file) => ({ path: file })),
        },
      },
      releases: [
        {
          app_name: product === 'cli' ? 'tmt-cli' : `tmt-${product}`,
          app_version: version,
          artifacts: [name],
        },
      ],
    })}\n`
  );
  if (product !== 'driver-herdr') {
    writeFixtureRecord(fixtureRoot, product, version, target, archive, manifest);
  }
  return { archive, manifest, version, target };
}
