// Inert archive bytes and cargo-dist metadata; no archive extraction or native compilation.
// The record's `.sig` uses a throwaway key unless the test passes its own signer.
import { createHash } from 'node:crypto';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import {
  createReleaseRecord,
  releaseRecordBytes,
  RELEASE_RECORD,
  signaturePath,
  type IndexSigner,
} from '../../scripts/release-index.mjs';
import { throwawaySigner } from './release-index-keys.js';
export const RECORD_TARGETS = [
  'aarch64-apple-darwin',
  'aarch64-unknown-linux-musl',
  'x86_64-unknown-linux-musl',
];
export function writeRecordFixture(
  directory: string,
  product = 'cli',
  tag = 'v5.0.0-alpha.9',
  historical = false,
  signer: IndexSigner = throwawaySigner().signer
) {
  mkdirSync(directory, { recursive: true });
  const version = tag.slice(tag.indexOf('v') + 1);
  const targets = historical ? [...RECORD_TARGETS, 'x86_64-apple-darwin'].sort() : RECORD_TARGETS;
  const archives = targets.map(
    (target) => `${product === 'cli' ? 'tmt-cli' : `tmt-${product}`}-${target}.tar.gz`
  );
  const artifacts = Object.fromEntries(
    targets.map((target, index) => {
      const name = archives[index];
      const bytes = Buffer.from(`inert archive ${target}`);
      writeFileSync(path.join(directory, name), bytes);
      return [
        name,
        {
          kind: 'executable-zip',
          name,
          target_triples: [target],
          checksums: { sha256: createHash('sha256').update(bytes).digest('hex') },
          assets: [
            product === 'cli' ? 'tmt' : `tmt-${product}`,
            'LICENSE',
            'NATIVE-INSTALL.md',
            'THIRD-PARTY-NOTICES.txt',
          ].map((path) => ({ path })),
        },
      ];
    })
  );
  writeFileSync(
    path.join(directory, 'dist-manifest.json'),
    JSON.stringify({
      announcement_tag: tag,
      artifacts,
      releases: [{ app_name: `tmt-${product}`, app_version: version, artifacts: archives }],
    })
  );
  const record = createReleaseRecord(
    {
      product,
      tag,
      releaseId: 1,
      sourceSha: 'a'.repeat(40),
      directory,
    },
    { historical }
  );
  const recordBytes = releaseRecordBytes(record);
  writeFileSync(path.join(directory, RELEASE_RECORD), recordBytes);
  // The detached signature the signing step attaches before publication (#8009).
  writeFileSync(
    path.join(directory, signaturePath(RELEASE_RECORD)),
    signer.sign('record', recordBytes)
  );
  return {
    record,
    signer,
    names: [
      'release-publication.json',
      'dist-manifest.json',
      ...archives,
      RELEASE_RECORD,
      signaturePath(RELEASE_RECORD),
    ],
    bytes: (name: string) => readFileSync(path.join(directory, name)),
  };
}
