// No package install in either CI job. Only the selector reads the releases API.
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { selectNativeArtifact } from './native-artifact-policy.mjs';
import { archivePrefix, productOfTag } from './native-release-policy.mjs';
import { HOLD_ASSET } from './plan-release-builds.mjs';
import { isAlphaVersion, publishedReleases, versionOfTag } from './release-versions.mjs';

const target = 'x86_64-unknown-linux-musl';
const archive = `${archivePrefix('colab')}-${target}.tar.gz`;
const [mode, file, tag] = process.argv.slice(2);

if (mode === 'resolve') {
  const page = JSON.parse(readFileSync(file, 'utf8'));
  assert(Array.isArray(page) && page.length <= 100, 'Invalid releases page');
  const eligible = page.filter(
    (row) =>
      row.draft === false &&
      Number.isFinite(Date.parse(row.published_at)) &&
      productOfTag(row.tag_name) === 'colab' &&
      isAlphaVersion(versionOfTag(row.tag_name, 'colab')) &&
      !row.assets.some((asset) => asset.name === HOLD_ASSET)
  );
  const [latest] = publishedReleases(eligible, 'colab');
  if (!latest) {
    // A full page may consist entirely of newer drafts and other products.
    assert(page.length === 100, 'No published Colab alpha found');
  } else {
    // Never fall back to an older alpha when this release is incomplete.
    const asset = (name) => {
      const matches = latest.assets.filter((item) => item.name === name);
      assert(
        matches.length === 1 && matches[0].state === 'uploaded',
        `Expected one uploaded ${name} on ${latest.tag_name}`
      );
      return matches[0];
    };
    asset(archive);
    const digest = /^sha256:([a-f0-9]{64})$/.exec(asset('dist-manifest.json').digest);
    assert(digest, 'Missing dist-manifest.json SHA-256');
    console.log(`tag=${latest.tag_name}\nmanifest_sha256=${digest[1]}`);
  }
} else if (mode === 'checksum') {
  const artifact = selectNativeArtifact(file, archive, target, 'colab');
  assert.equal(artifact.version, versionOfTag(tag, 'colab'), 'Colab release version mismatch');
  console.log(`sha256=${artifact.sha256}`);
} else {
  throw new Error('Expected resolve <page.json> or checksum <dist-manifest.json> <tag>');
}
