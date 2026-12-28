import { execFile, execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';

/** The one bounded download of a release file that CI has: it waits and asks again when GitHub
 * refuses for a short while (#8554, #9759), and fails at once on any other refusal. */
const downloader = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  '../../../../../../.github/actions/fetch-pinned-archive/download.sh',
);
/** The script ends within four minutes by itself. */
export const DOWNLOAD_BOUND_MS = 250_000;

/** Published programs, each by its release tag and the SHA-256 of every archive that a test may run. */
const PUBLISHED = {
  // The last Remote whose shell knows only an agent with a state in the pill (#9299). Take a later
  // one only when no Remote this old is in use any more: an older shell refuses more.
  'tmt-remote': {
    version: '0.1.0-alpha.476',
    sha256: {
      'aarch64-apple-darwin': 'ccd223f7aebad963f14f36a1fab12319964c74c2d863c226274fd42af3caae1b',
      'aarch64-unknown-linux-musl':
        'add1735ef81e5eedbf60d2430a67543be6bcd5fff289fe0fe76b2074c6cf33ad',
      'x86_64-unknown-linux-musl':
        'ae59c5c911f2ec5de27f4306135f421b1592948b627b0fb991df1f0cc20ddc14',
    },
  },
  // Its pages tell the shell 'reading' through `setPillAgent`, as those of .776 and .777 do.
  'tmt-colab': {
    version: '0.1.0-alpha.778',
    sha256: {
      'aarch64-apple-darwin': 'c74589e63dd6b3ac1ce80cf81a470efba36e976570d6aba07a0f69c6fe28fd05',
      'aarch64-unknown-linux-musl':
        '76cb3d0412bc5ee8cc44e2486774a708e308d0f69c57c1c0667d4fd57dcbbb27',
      'x86_64-unknown-linux-musl':
        '6f3a62229bdea4c12f97993c0a81b9d86be7c13064f2056bb830899f3ec5d918',
    },
  },
} as const;

/** The program as it was published, unpacked into `directory`. Any other bytes are refused before
 * they are unpacked, and a file that cannot be had fails the test, never skips it. */
export async function publishedProgram(
  name: keyof typeof PUBLISHED,
  directory: string,
): Promise<string> {
  const { version, sha256 } = PUBLISHED[name];
  const machine = process.arch === 'arm64' ? 'aarch64' : 'x86_64';
  const target = `${machine}-${process.platform === 'darwin' ? 'apple-darwin' : 'unknown-linux-musl'}`;
  if (!(target in sha256)) throw new Error(`No published ${name} is named here for ${target}`);
  const url = `https://github.com/tmt-ninja/tmt/releases/download/${name}-v${version}/${name}-${target}.tar.gz`;
  fs.mkdirSync(directory, { recursive: true });
  const archive = path.join(directory, `${name}.tar.gz`);
  // Its lines name each answer and each wait, and a failure carries them.
  const { stderr } = await promisify(execFile)('/bin/sh', [downloader, url, archive], {
    timeout: DOWNLOAD_BOUND_MS,
  });
  if (stderr) console.warn(stderr.trimEnd());
  const digest = createHash('sha256').update(fs.readFileSync(archive)).digest('hex');
  if (digest !== sha256[target as keyof typeof sha256])
    throw new Error(`${url} is not the published file: ${digest}`);
  execFileSync('tar', ['-xzf', archive, '-C', directory]);
  return path.join(directory, `${name}-${target}`, name);
}
