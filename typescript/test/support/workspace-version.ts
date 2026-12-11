import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { readCargoWorkspace } from '../../scripts/cargo-workspace.mjs';

const root = new URL('../../../', import.meta.url);
let crates: ReturnType<typeof readCargoWorkspace>['packages'] | undefined;

/** A crate's Cargo-resolved version, with workspace metadata read once per test suite. */
export function workspaceVersion(crateName: string): string {
  crates ??= readCargoWorkspace(fileURLToPath(root)).packages;
  const crate = crates.find(({ name }) => name === crateName);
  if (!crate) throw new Error(`Cargo workspace has no ${crateName} crate.`);
  return crate.version;
}

/**
 * go.yml's native TypeScript parity arm runs the published tmt release the pins file names
 * (#6938). Only that leg's explicit setting selects it; delete this with the native arm.
 */
export function nativeReleaseArm(): boolean {
  const value = process.env.TMT_TEST_NATIVE_RELEASE ?? '0';
  if (value !== '0' && value !== '1')
    throw new Error(`TMT_TEST_NATIVE_RELEASE must be 0 or 1, not ${JSON.stringify(value)}.`);
  return value === '1';
}

/**
 * The version the selected tmt reports: the pinned release's on the native release arm, else
 * go/VERSION, which the release injection edits with the tag.
 */
export function cliVersion(): string {
  if (!nativeReleaseArm())
    return readFileSync(new URL('../../../go/VERSION', import.meta.url), 'utf8').replace(/\n$/, '');
  const pins = readFileSync(new URL('go/test/parity/native-release.pins', root), 'utf8');
  const releases = new Set(
    pins
      .split('\n')
      .filter((line) => line.startsWith('tmt '))
      .map((line) => line.split(' ')[1])
  );
  const [release] = releases;
  if (releases.size !== 1 || !/^v\d/.test(release))
    throw new Error(`native-release.pins must name one tmt release, found ${[...releases]}.`);
  return release.slice(1);
}

/**
 * A skill's SKILL.md as the selected tmt ships it: the pinned release's on the native release arm
 * (test/fixtures/native-release, recorded from its source commit), else the repository's skills/.
 * Delete it and the fixture with the native arm.
 */
export function shippedSkill(name: string): Buffer {
  const file = nativeReleaseArm()
    ? `typescript/test/fixtures/native-release/skills/${name}/SKILL.md`
    : `skills/${name}/SKILL.md`;
  return readFileSync(new URL(file, root));
}
