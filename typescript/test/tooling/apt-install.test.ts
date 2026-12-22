import { createHash } from 'node:crypto';
import {
  existsSync,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { writeExecutable } from '../support/executable-fixture.mjs';
import { spawnSync } from 'node:child_process';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterAll, beforeAll, describe, expect, it } from 'vite-plus/test';

const repository = fileURLToPath(new URL('../../../', import.meta.url));
const action = readFileSync(
  path.join(repository, '.github/actions/apt-install/action.yml'),
  'utf8'
);
const script = action.split('      run: |\n')[1].replace(/^        /gm, '');
const cached = readFileSync(
  path.join(repository, '.github/actions/apt-install/cached/action.yml'),
  'utf8'
);
const keyScript = cached
  .split('      id: debs\n')[1]
  .split('      run: |\n')[1]
  .split('\n    - ')[0]
  .replace(/^        /gm, '')
  .replace('source /etc/os-release', 'source "$OS_RELEASE"');
const offlineScript = cached
  .split('      id: offline\n')[1]
  .split('      run: |\n')[1]
  .split('\n    - ')[0]
  .replace(/^        /gm, '');
let root: string;
let bin: string;

beforeAll(() => {
  root = mkdtempSync(path.join(os.tmpdir(), 'apt-install-'));
  bin = path.join(root, 'bin');
  mkdirSync(bin);
  const tool = (name: string, body: string) => {
    const target = path.join(bin, name);
    writeExecutable(target, `#!/bin/sh\n${body}\n`, 0o755);
  };
  // All privileged and host-package operations are isolated fakes.
  const sourceFixtures = path.join(root, 'sources.list.d');
  mkdirSync(sourceFixtures);
  writeFileSync(
    path.join(sourceFixtures, 'google-chrome.list'),
    'deb https://dl.google.com/linux/chrome/deb/ stable main\n'
  );
  writeFileSync(
    path.join(sourceFixtures, 'microsoft-prod.sources'),
    'Types: deb\nURIs: https://packages.microsoft.com/ubuntu/24.04/prod\n'
  );
  writeFileSync(
    path.join(sourceFixtures, 'ubuntu.sources'),
    'Types: deb\nURIs: https://archive.ubuntu.com/ubuntu/\n'
  );
  writeFileSync(
    path.join(sourceFixtures, 'lookalike.list'),
    'deb https://packagesXmicrosoftXcom/ stable main\n'
  );
  // Run the real match against private files, never the runner's apt sources.
  writeExecutable(
    path.join(bin, 'grep'),
    `#!/bin/bash
args=()
for arg; do
  case "$arg" in /etc/apt/sources.list.d/*) ;; *) args+=("$arg");; esac
done
/usr/bin/grep "\${args[@]}" "${sourceFixtures}"/* | /usr/bin/sed 's|.*/|/etc/apt/sources.list.d/|'
`
  );
  tool('sudo', 'printf "%s\\n" "$*" >> "$LOG_DIR/sudo"; exec "$@"');
  tool('rm', 'printf "%s\\n" "$*" >> "$LOG_DIR/removals"');
  tool(
    'sed',
    `[ "$1" = -i ] && [ "$2" = 1d ] && [ "$3" = "$APT_MIRRORS" ] || exit 97
printf '%s\\n' "$*" >> "$LOG_DIR/mirror-edits"
[ "$SED_FAILURE" = 0 ] || exit "$SED_FAILURE"
/usr/bin/sed '1d' "$3" > "$LOG_DIR/edited-list"
/bin/mv "$LOG_DIR/edited-list" "$3"`
  );
  tool('awk', '[ "$AWK_FAILURE" = 0 ] || exit "$AWK_FAILURE"; exec /usr/bin/awk "$@"');
  tool('sleep', 'printf "%s\\n" "$*" >> "$LOG_DIR/sleeps"');
  // Simulate timeout exit 124; GNU timeout itself is provided by the Linux runner.
  // Phases: update, download (--download-only), unpack (--no-download), configure
  // (dpkg --configure -a), and install (one combined download and unpack).
  tool(
    'timeout',
    `printf '%s\\n' "$*" >> "$LOG_DIR/timeouts"
case " $* " in
  *' update '*) phase=update; bound=60s;;
  *' --download-only '*) phase=download; bound=120s;;
  *' --no-download '*) phase=unpack; bound=240s;;
  *' dpkg '*) phase=configure; bound=240s;;
  *) phase=install; bound=120s;;
esac
[ "$1" = --verbose ] && [ "$2" = --kill-after=10s ] && [ "$3" = "$bound" ] || exit 98
shift 3
printf '%s\\n' "$phase" >> "$LOG_DIR/$phase"
count=$(wc -l < "$LOG_DIR/$phase")
count=$((count))
case $phase in download | install)
  if [ -f "$APT_MIRRORS" ]; then /bin/cp "$APT_MIRRORS" "$LOG_DIR/mirrors-$count"; fi;;
update)
  if [ -f "$APT_MIRRORS" ]; then /bin/cp "$APT_MIRRORS" "$LOG_DIR/update-mirrors-$count"; fi;;
esac
# A kill while dpkg unpacks leaves dpkg interrupted, as on the hosted runner.
case $phase in unpack | install)
  printf '%s\\n' "$phase" >> "$LOG_DIR/dpkg-runs"
  if [ "$(wc -l < "$LOG_DIR/dpkg-runs")" -le "$DPKG_KILLS" ]; then
    : > "$LOG_DIR/dpkg-interrupted"
    exit 124
  fi;;
esac
case $FAIL_PHASE:$phase in both:update | both:download) failing=$phase;; *) failing=$FAIL_PHASE;; esac
if [ "$phase" = "$failing" ] && [ "$count" -le "$FAIL_COUNT" ]; then
  if [ "$count" -eq 1 ]; then exit "$FIRST_FAIL_STATUS"; fi
  exit "$FAIL_STATUS"
fi
exec "$@"`
  );
  tool(
    'apt-get',
    `printf '%s\\n' "$*" >> "$LOG_DIR/apt"
case " $* " in *' --download-only '*)
  if [ -n "$MISSING_PACKAGE" ]; then
    echo "E: Unable to locate package $MISSING_PACKAGE" >&2
    exit 100
  fi
  for arg; do
    case "$arg" in Dir::Cache::archives=*) printf 'deb bytes' > "\${arg#*=}/zsh_1_amd64.deb";; esac
  done
  exit 0;; *' install '*)
  if [ -e "$LOG_DIR/dpkg-interrupted" ]; then
    echo "E: dpkg was interrupted, you must manually run 'sudo dpkg --configure -a' to correct the problem." >&2
    exit 100
  fi;;
esac`
  );
  tool(
    'dpkg',
    `printf '%s\\n' "$*" >> "$LOG_DIR/dpkg"
[ "$*" = '--configure -a' ] || exit 97
/bin/rm -f "$LOG_DIR/dpkg-interrupted"`
  );
});
afterAll(() => rmSync(root, { recursive: true, force: true }));

// Literal endpoint/priority bytes from runner-images ubuntu24/20261004.327
// configure-apt-sources.sh; these expectations are independent of the action.
const azure = 'http://azure.archive.ubuntu.com/ubuntu/\tpriority:1\n';
const ec2Url = 'http://us-east-2.ec2.archive.ubuntu.com/ubuntu/';
const ec2 = `${ec2Url}\tpriority:1\n`;
const remainingMirrors =
  'https://archive.ubuntu.com/ubuntu/\tpriority:2\n' +
  'https://security.ubuntu.com/ubuntu/\tpriority:3\n';
const mirrors = azure + remainingMirrors;
const sourcesFor = (
  list: string,
  codename = 'noble',
  keyring = '/usr/share/keyrings/ubuntu-archive-keyring.gpg'
) =>
  `Types: deb\nURIs: mirror+file:${list}\nSuites: ${codename} ${codename}-updates ${codename}-backports\nComponents: main restricted universe multiverse\nSigned-By: ${keyring}\n\n` +
  `Types: deb\nURIs: mirror+file:${list}\nSuites: ${codename}-security\nComponents: main restricted universe multiverse\nSigned-By: ${keyring}\n`;

// Stanza bytes printed by jobs 134548223979 (noble) and 134547841168 (resolute).
const ec2Sources = {
  noble:
    'Types: deb\n' +
    'URIs: mirror+file:/etc/apt/apt-mirrors.txt\n' +
    'Suites: noble noble-updates noble-backports\n' +
    'Components: main universe restricted multiverse\n' +
    'Signed-By: /usr/share/keyrings/ubuntu-archive-keyring.gpg\n' +
    '\n' +
    'Types: deb\n' +
    'URIs: http://security.ubuntu.com/ubuntu\n' +
    'Suites: noble-security\n' +
    'Components: main universe restricted multiverse\n' +
    'Signed-By: /usr/share/keyrings/ubuntu-archive-keyring.gpg\n',
  resolute:
    'Types: deb\n' +
    'URIs: mirror+file:/etc/apt/apt-mirrors.txt\n' +
    'Suites: resolute resolute-updates resolute-backports\n' +
    'Components: main universe restricted multiverse\n' +
    'Signed-By: /usr/share/keyrings/ubuntu-archive-keyring.gpg\n' +
    '\n' +
    'Types: deb\n' +
    'URIs: http://security.ubuntu.com/ubuntu\n' +
    'Suites: resolute-security\n' +
    'Components: main universe restricted multiverse\n' +
    'Signed-By: /usr/share/keyrings/ubuntu-archive-keyring.gpg\n',
};
const ec2SourcesFor = (source: string, list: string) =>
  source.replace('/etc/apt/apt-mirrors.txt', list);

function run(
  failPhase = '',
  failCount = '0',
  input: {
    mirrors?: string | null;
    sources?: (list: string) => string;
    failStatus?: string;
    sedFailure?: string;
    firstFailStatus?: string;
    awkFailure?: string;
    missingSources?: boolean;
    symlinkSourcesTo?: string;
    osRelease?: string | null;
    missingKeyring?: boolean;
    missingPackage?: string;
    expectSourcesChange?: boolean;
    dpkgKills?: string;
    capture?: boolean;
  } = {}
) {
  const dir = mkdtempSync(path.join(root, 'case-'));
  const list = path.join(dir, 'apt-mirrors.txt');
  const sources = path.join(dir, 'ubuntu.sources');
  const osRelease = path.join(dir, 'os-release');
  const keyring = path.join(dir, 'ubuntu-archive-keyring.gpg');
  const scratch = path.join(dir, 'scratch');
  mkdirSync(scratch);
  const originalSources = (input.sources ?? sourcesFor)(list);
  const originalMirrors = input.mirrors === undefined ? mirrors : input.mirrors;
  if (input.symlinkSourcesTo !== undefined) {
    const target = path.join(dir, 'symlink-target.sources');
    writeFileSync(target, input.symlinkSourcesTo);
    symlinkSync(target, sources);
  } else if (!input.missingSources) {
    writeFileSync(sources, originalSources);
  }
  if (originalMirrors !== null) writeFileSync(list, originalMirrors);
  if (input.osRelease !== null) {
    writeFileSync(osRelease, input.osRelease ?? 'ID=ubuntu\nVERSION_CODENAME=noble\n');
  }
  if (!input.missingKeyring) writeFileSync(keyring, 'keyring bytes\n');
  const result = spawnSync('/bin/bash', ['-e', '-o', 'pipefail', '-c', script], {
    env: {
      PATH: `${bin}:/usr/bin:/bin`,
      LOG_DIR: dir,
      GITHUB_WORKSPACE: repository,
      PACKAGES: input.missingPackage ?? 'zsh binutils musl-tools',
      ARCHIVE_OUTPUT: input.capture ? path.join(dir, 'captured') : '',
      RUNNER_TEMP: dir,
      FAIL_PHASE: failPhase,
      FAIL_COUNT: failCount,
      FAIL_STATUS: input.failStatus ?? '124',
      FIRST_FAIL_STATUS: input.firstFailStatus ?? input.failStatus ?? '124',
      AWK_FAILURE: input.awkFailure ?? '0',
      SED_FAILURE: input.sedFailure ?? '0',
      DPKG_KILLS: input.dpkgKills ?? '0',
      MISSING_PACKAGE: input.missingPackage ?? '',
      APT_SOURCES: sources,
      APT_MIRRORS: list,
      APT_OS_RELEASE: osRelease,
      APT_KEYRING: keyring,
      TMPDIR: scratch,
    },
    encoding: 'utf8',
    timeout: 10_000,
  });
  const lines = (name: string) =>
    existsSync(path.join(dir, name))
      ? readFileSync(path.join(dir, name), 'utf8').trim().split('\n')
      : [];
  expect(result.error).toBeUndefined();
  expect(result.signal).toBeNull();
  expect(readdirSync(scratch)).toEqual([]);
  if (input.missingSources) expect(existsSync(sources)).toBe(false);
  else if (input.symlinkSourcesTo !== undefined) {
    expect(lstatSync(sources).isSymbolicLink()).toBe(true);
    expect(readFileSync(path.join(dir, 'symlink-target.sources'), 'utf8')).toBe(
      input.symlinkSourcesTo
    );
  } else if (!input.expectSourcesChange) {
    expect(readFileSync(sources, 'utf8')).toBe(originalSources);
  }
  const mirrorBytes = () => (existsSync(list) ? readFileSync(list, 'utf8') : null);
  const sourcesBytes = () => (existsSync(sources) ? readFileSync(sources, 'utf8') : null);
  const beforeInstall = (attempt: number) =>
    readFileSync(path.join(dir, `mirrors-${attempt}`), 'utf8');
  const beforeUpdate = (attempt: number) =>
    readFileSync(path.join(dir, `update-mirrors-${attempt}`), 'utf8');
  return {
    result,
    lines,
    mirrorBytes,
    sourcesBytes,
    beforeInstall,
    beforeUpdate,
    list,
    sources,
    keyring,
    originalMirrors,
    originalSources,
    capture: path.join(dir, 'captured'),
  };
}

const options = '-o Acquire::Retries=2 -o Acquire::http::Timeout=30 -o Acquire::https::Timeout=30';
const update = `${options} update`;
const packages = 'install --no-install-recommends -y';
const download = `${options} ${packages} --download-only zsh binutils musl-tools`;
const unpack = `${options} ${packages} --no-download zsh binutils musl-tools`;
const interrupted = 'E: dpkg was interrupted';

describe.each(['chromium', 'shell'])('%s archive restore', (family) => {
  it.each([
    ['24.04', 'amd64', true],
    ['26.04', 'amd64', true],
    ['22.04', 'amd64', false],
    ['26.04', 'arm64', false],
  ] as const)('keys Ubuntu %s %s only when supported', (version, arch, supported) => {
    const temp = mkdtempSync(path.join(root, 'chromium-key-'));
    const tools = path.join(temp, 'bin');
    const release = path.join(temp, 'os-release');
    const output = path.join(temp, 'outputs');
    mkdirSync(tools);
    writeExecutable(path.join(tools, 'dpkg'), '#!/bin/sh\nprintf "%s\\n" "$ARCH"\n', 0o755);
    writeFileSync(release, `ID=ubuntu\nVERSION_ID=${version}\n`);
    const result = spawnSync('/bin/bash', ['-e', '-o', 'pipefail', '-c', keyScript], {
      env: {
        PATH: `${tools}:/usr/bin:/bin:/sbin`,
        ARCH: arch,
        OS_RELEASE: release,
        GITHUB_OUTPUT: output,
        FAMILY: family,
        CACHE_WRITER: 'true',
        RUNNER_TEMP: temp,
        PACKAGES: family === 'shell' ? 'tmux  zsh' : 'zsh  xvfb',
        ImageVersion: '20261122.9.1',
      },
      encoding: 'utf8',
      timeout: 10_000,
    });
    expect(result.error).toBeUndefined();
    expect(result.status, result.stderr).toBe(0);
    const packages = family === 'shell' ? 'tmux zsh' : 'zsh xvfb';
    const digest = createHash('sha256')
      .update(packages.replace(' ', '\n') + '\n')
      .digest('hex');
    const expected = [`packages=${packages}`];
    if (supported) {
      expected.push(`key=${family}-debs-v1-${version}-20261122.9.1-${arch}-${digest}`);
      expected.push(`capture=${temp}/tmt-${family}-debs-capture`);
    }
    expect(readFileSync(output, 'utf8').trim().split('\n')).toEqual(expected);
  });

  it.each([
    [33554432, 16777216, 'ready'],
    [33554432, 16777217, 'archive total 50331649 bytes exceeds 48 MiB'],
    [33554433, 1, 'archive size 33554433 bytes outside 1 byte to 32 MiB'],
  ] as const)('bounds trusted captures of %i + %i bytes', (first, second, result) => {
    const temp = mkdtempSync(path.join(root, 'chromium-pack-'));
    const capture = path.join(temp, 'capture');
    const output = path.join(temp, 'outputs');
    mkdirSync(capture);
    writeFileSync(output, '');
    writeFileSync(path.join(capture, '.complete'), '');
    writeFileSync(path.join(capture, 'a.deb'), String(first));
    writeFileSync(path.join(capture, 'b.deb'), String(second));
    writeExecutable(path.join(temp, 'stat'), '#!/bin/sh\ncat "$4"\n', 0o755);
    const pack = cached
      .split('      id: pack\n')[1]
      .split('      run: |\n')[1]
      .split('\n    - ')[0]
      .replace(/^        /gm, '');
    const run = spawnSync('/bin/bash', ['-e', '-o', 'pipefail', '-c', pack], {
      env: {
        PATH: `${temp}:/usr/bin:/bin:/sbin`,
        FAMILY: family,
        CAPTURE: capture,
        RUNNER_TEMP: temp,
        GITHUB_OUTPUT: output,
      },
      encoding: 'utf8',
      timeout: 10000,
    });
    expect(run.status, run.stderr).toBe(0);
    expect(readFileSync(output, 'utf8')).toBe(result === 'ready' ? 'ready=true\n' : '');
    expect(existsSync(path.join(temp, `tmt-${family}-debs`, 'manifest.sha256'))).toBe(
      result === 'ready'
    );
    if (result !== 'ready') expect(run.stdout).toContain('skip save (' + result + ')');
  });

  it.each([
    ['hit', 'hit (1 archives, 9 bytes; offline)', 2],
    ['miss', 'miss (no exact archive cache)', 0],
    ['restore-failed', 'miss (archive restore failed)', 0],
    ['unsupported', 'miss (unsupported runner image)', 0],
    ['checksum', 'fallback (archive checksum mismatch)', 0],
    ['aggregate-limit', 'hit (2 archives, 50331648 bytes; offline)', 2],
    ['aggregate-over', 'fallback (archive total 50331649 bytes exceeds 48 MiB)', 0],
    ['oversize', 'fallback (archive size limit)', 0],
    ['unresolved', 'fallback (local package set does not resolve)', 1],
  ] as const)('handles a %s before choosing the install path', (scenario, message, calls) => {
    const temp = mkdtempSync(path.join(root, 'chromium-'));
    const tools = path.join(temp, 'bin');
    const cache = path.join(temp, `tmt-${family}-debs`);
    const output = path.join(temp, 'outputs');
    const log = path.join(temp, 'apt');
    const archive = 'zsh_1_amd64.deb';
    const deb = 'deb bytes';
    mkdirSync(tools);
    mkdirSync(cache);
    writeFileSync(path.join(cache, archive), deb);
    const digest = createHash('sha256')
      .update(scenario === 'checksum' ? 'bad' : deb)
      .digest('hex');
    const extra = scenario.startsWith('aggregate-') ? 'zip_1_amd64.deb' : '';
    if (extra) writeFileSync(path.join(cache, extra), deb);
    const names = extra ? [extra, archive] : [archive];
    writeFileSync(
      path.join(cache, 'manifest.sha256'),
      names.map((name) => `${digest}  ${name}\n`).join('')
    );
    writeFileSync(output, '');
    writeFileSync(log, '');
    writeExecutable(
      path.join(tools, 'stat'),
      `#!/bin/sh
case "$SCENARIO:$4" in
  oversize:*) echo 33554433 ;;
  aggregate-*:*/zip_*) echo 33554432 ;;
  aggregate-limit:*/zsh_*) echo 16777216 ;;
  aggregate-over:*/zsh_*) echo 16777217 ;;
  *) wc -c < "$4" ;;
esac
`,
      0o755
    );
    writeExecutable(
      path.join(tools, 'sudo'),
      `#!/bin/sh
printf '%s\\n' "$*" >> "$APT_LOG"
case " $* " in
  *' --simulate '*) [ "$SCENARIO" != unresolved ];;
  *) [ "$SCENARIO" = hit ] || [ "$SCENARIO" = aggregate-limit ];;
esac
`,
      0o755
    );
    const result = spawnSync('/bin/bash', ['-e', '-o', 'pipefail', '-c', offlineScript], {
      env: {
        PATH: `${tools}:/usr/bin:/bin:/sbin`,
        RUNNER_TEMP: temp,
        GITHUB_OUTPUT: output,
        APT_LOG: log,
        FAMILY: family,
        CACHE_KEY: scenario === 'unsupported' ? '' : 'test-key',
        RESTORE_OUTCOME: scenario === 'restore-failed' ? 'failure' : 'success',
        EXACT_HIT: scenario === 'miss' ? 'false' : 'true',
        PACKAGES: family === 'shell' ? 'tmux zsh' : 'zsh',
        SCENARIO: scenario,
        LC_ALL: 'C',
      },
      encoding: 'utf8',
      timeout: 10_000,
    });
    expect(result.error).toBeUndefined();
    expect(result.status, result.stderr).toBe(0);
    expect(result.stdout).toBe(`${family}-debs: ${message}\n`);
    const commands = readFileSync(log, 'utf8').trim().split('\n').filter(Boolean);
    expect(commands).toHaveLength(calls);
    for (const command of commands) {
      expect(command).toContain('Dir::Etc::sourcelist=/dev/null');
      expect(command).toContain('Dir::Etc::sourceparts=-');
      expect(command).toContain(`Dir::Cache::archives=${cache}`);
      if (family === 'shell') expect(command).toContain('install tmux zsh ');
      expect(command).toContain('--no-download');
      expect(command).toContain(path.join(cache, archive));
    }
    if (calls) expect(commands[0]).toContain('--simulate');
    if (calls === 2) expect(commands[1]).not.toContain('--simulate');
    expect(readFileSync(output, 'utf8')).toBe(calls === 2 ? 'installed=true\n' : '');
  });
});

describe('apt-install composite action', () => {
  it('keeps the production source paths internal', () => {
    expect(action).toContain('        APT_SOURCES: /etc/apt/sources.list.d/ubuntu.sources\n');
    expect(action).toContain('        APT_MIRRORS: /etc/apt/apt-mirrors.txt\n');
    expect(action).toContain('        APT_OS_RELEASE: /etc/os-release\n');
    expect(action).toContain(
      '        APT_KEYRING: /usr/share/keyrings/ubuntu-archive-keyring.gpg\n'
    );
    expect(action.split('runs:')[0]).not.toMatch(
      /APT_SOURCES|APT_MIRRORS|APT_OS_RELEASE|APT_KEYRING/
    );
  });

  it('captures only downloaded archives and uses the same archive directory for unpack', () => {
    const { result, lines, capture } = run('', '0', { capture: true });
    expect(result.status, result.stderr).toBe(0);
    const [updated, downloaded, unpacked] = lines('apt');
    expect(updated).toBe(update);
    const archives = downloaded.match(/Dir::Cache::archives=\S+/)?.[0];
    expect(archives).toContain('tmt-apt-archives.');
    expect(unpacked).toContain(archives);
    expect(readdirSync(capture).sort()).toEqual(['.complete', 'zsh_1_amd64.deb']);
    expect(readFileSync(path.join(capture, 'zsh_1_amd64.deb'), 'utf8')).toBe('deb bytes');
  });

  it('leaves the list unchanged on a healthy first install', () => {
    const { result, lines, mirrorBytes, beforeInstall, originalSources } = run();
    expect(result.status).toBe(0);
    expect(mirrorBytes()).toBe(mirrors);
    expect(beforeInstall(1)).toBe(mirrors);
    expect(lines('mirror-edits')).toEqual([]);
    expect(lines('dpkg')).toEqual([]);
    expect(result.stdout).toBe(
      `apt-install: initial mirror list:\n${mirrors}apt-install: initial ubuntu.sources:\n${originalSources}`
    );
  });

  it.each(['1', '2'])(
    'removes only Azure before the second download after %s timeout(s)',
    (count) => {
      const { result, lines, mirrorBytes, beforeInstall, list } = run('download', count);
      expect(result.status).toBe(0);
      expect(beforeInstall(1)).toBe(mirrors);
      expect(beforeInstall(2)).toBe(remainingMirrors);
      if (count === '2') expect(beforeInstall(3)).toBe(remainingMirrors);
      expect(mirrorBytes()).toBe(remainingMirrors);
      expect(lines('mirror-edits')).toEqual([`-i 1d ${list}`]);
      expect(result.stdout).toContain(
        `removed http://azure.archive.ubuntu.com/ubuntu/ from ${list}`
      );
      expect(lines('apt')).toEqual([update, download, unpack]);
    }
  );

  it.each(Object.entries(ec2Sources))(
    'removes the EC2 mirror for %s before the second download',
    (_, source) => {
      const original = ec2 + remainingMirrors;
      const { result, lines, mirrorBytes, beforeInstall, list } = run('download', '1', {
        mirrors: original,
        sources: (list) => ec2SourcesFor(source, list),
      });
      expect(result.status).toBe(0);
      expect(beforeInstall(1)).toBe(original);
      expect(beforeInstall(2)).toBe(remainingMirrors);
      expect(mirrorBytes()).toBe(remainingMirrors);
      expect(lines('mirror-edits')).toEqual([`-i 1d ${list}`]);
      expect(result.stdout.startsWith(`apt-install: initial mirror list:\n${original}`)).toBe(true);
      expect(result.stdout.match(/apt-install: initial mirror list:/g)).toHaveLength(1);
      expect(result.stdout).toContain(`removed ${ec2Url} from ${list}`);
    }
  );

  it('retains fallback and returns the last timeout after all three download attempts', () => {
    const { result, lines, mirrorBytes, beforeInstall } = run('download', '99');
    expect(result.status).toBe(124);
    expect(beforeInstall(1)).toBe(mirrors);
    expect(beforeInstall(2)).toBe(remainingMirrors);
    expect(beforeInstall(3)).toBe(remainingMirrors);
    expect(mirrorBytes()).toBe(remainingMirrors);
    expect(lines('mirror-edits')).toHaveLength(1);
    expect(lines('download')).toHaveLength(3);
    expect(lines('sleeps')).toEqual(['5', '10']);
  });

  it.each(['2', '99'])(
    'never switches for non-timeout download failures (%s failures)',
    (count) => {
      const { result, lines, mirrorBytes } = run('download', count, { failStatus: '100' });
      expect(result.status).toBe(count === '2' ? 0 : 100);
      expect(mirrorBytes()).toBe(mirrors);
      expect(lines('mirror-edits')).toEqual([]);
      expect(lines('download')).toHaveLength(3);
      expect(lines('sleeps')).toEqual(['5', '10']);
    }
  );

  it('does not arm fallback for a later timeout after a first non-timeout failure', () => {
    const { result, lines, mirrorBytes } = run('download', '2', { firstFailStatus: '100' });
    expect(result.status).toBe(0);
    expect(lines('download')).toHaveLength(3);
    expect(lines('mirror-edits')).toEqual([]);
    expect(mirrorBytes()).toBe(mirrors);
    expect(result.stderr).toContain('attempt 1 of 3 with status 100');
    expect(result.stderr).toContain('attempt 2 of 3 with status 124');
  });

  it.each(['1', '2'])(
    'removes only Azure before the second update after %s timeout(s)',
    (count) => {
      const { result, lines, mirrorBytes, beforeInstall, beforeUpdate, list } = run(
        'update',
        count
      );
      expect(result.status).toBe(0);
      expect(beforeUpdate(1)).toBe(mirrors);
      expect(beforeUpdate(2)).toBe(remainingMirrors);
      if (count === '2') expect(beforeUpdate(3)).toBe(remainingMirrors);
      expect(beforeInstall(1)).toBe(remainingMirrors);
      expect(mirrorBytes()).toBe(remainingMirrors);
      expect(lines('mirror-edits')).toEqual([`-i 1d ${list}`]);
      expect(result.stdout).toContain(
        `removed http://azure.archive.ubuntu.com/ubuntu/ from ${list}`
      );
      expect(lines('apt')).toEqual([update, download, unpack]);
    }
  );

  it('retains fallback and returns the last timeout after all three update attempts', () => {
    const { result, lines, mirrorBytes, beforeUpdate } = run('update', '99');
    expect(result.status).toBe(124);
    expect(beforeUpdate(1)).toBe(mirrors);
    expect(beforeUpdate(2)).toBe(remainingMirrors);
    expect(beforeUpdate(3)).toBe(remainingMirrors);
    expect(mirrorBytes()).toBe(remainingMirrors);
    expect(lines('mirror-edits')).toHaveLength(1);
    expect(lines('download')).toEqual([]);
  });

  it('never switches for non-timeout update failures', () => {
    const { result, lines, mirrorBytes } = run('update', '2', { failStatus: '100' });
    expect(result.status).toBe(0);
    expect(mirrorBytes()).toBe(mirrors);
    expect(lines('mirror-edits')).toEqual([]);
    expect(lines('update')).toHaveLength(3);
  });

  it('reports an explicit no-op for an unexpected list after an update timeout', () => {
    const custom = mirrors.replace('priority:2', 'priority:9');
    const { result, lines, mirrorBytes } = run('update', '99', { mirrors: custom });
    expect(result.status).toBe(124);
    expect(mirrorBytes()).toBe(custom);
    expect(lines('mirror-edits')).toEqual([]);
    expect(result.stderr.match(/apt-install: mirror fallback no-op:/g)).toHaveLength(1);
    expect(lines('update')).toHaveLength(3);
  });

  it('removes Azure once when update and download both time out', () => {
    const { result, lines, mirrorBytes, beforeInstall, beforeUpdate, list } = run('both', '2');
    expect(result.status).toBe(0);
    expect(beforeUpdate(1)).toBe(mirrors);
    expect(beforeUpdate(2)).toBe(remainingMirrors);
    expect(beforeInstall(1)).toBe(remainingMirrors);
    expect(beforeInstall(3)).toBe(remainingMirrors);
    expect(mirrorBytes()).toBe(remainingMirrors);
    expect(lines('mirror-edits')).toEqual([`-i 1d ${list}`]);
    expect(result.stdout.match(/apt-install: removed/g)).toHaveLength(1);
    expect(result.stderr).not.toContain('mirror fallback no-op');
  });

  it.each([
    ['missing sources', { missingSources: true }],
    [
      'direct security on Azure',
      { sources: (list: string) => ec2SourcesFor(ec2Sources.noble, list) },
    ],
    [
      'unexpected EC2 security suite',
      {
        mirrors: ec2 + remainingMirrors,
        sources: (list: string) =>
          ec2SourcesFor(ec2Sources.noble, list).replace('noble-security', 'noble-updates'),
      },
    ],
    [
      'unexpected EC2 security URI',
      {
        mirrors: ec2 + remainingMirrors,
        sources: (list: string) =>
          ec2SourcesFor(ec2Sources.noble, list).replace(
            'http://security.ubuntu.com',
            'https://security.ubuntu.com'
          ),
      },
    ],
    ['source reader failure', { awkFailure: '13' }],
    ['absent list', { mirrors: null }],
    ['empty list', { mirrors: '' }],
    ['no archive candidate', { mirrors: azure }],
    [
      'unknown first host',
      { mirrors: ec2.replace('ubuntu.com', 'ubuntu.com.example') + remainingMirrors },
    ],
    ['fourth line', { mirrors: ec2 + remainingMirrors + azure }],
    [
      'different first priority',
      { mirrors: ec2.replace('priority:1', 'priority:4') + remainingMirrors },
    ],
    ['custom priority', { mirrors: mirrors.replace('priority:2', 'priority:9') }],
    ['ports mirror', { mirrors: 'http://ports.ubuntu.com/ubuntu-ports/\tpriority:1\n' }],
    [
      'direct Azure URI',
      {
        sources: () =>
          sourcesFor('unused').replaceAll(
            'mirror+file:unused',
            'http://azure.archive.ubuntu.com/ubuntu/'
          ),
      },
    ],
    ['different referenced list', { sources: () => sourcesFor('/etc/apt/another-list.txt') }],
    [
      'unexpected URI field casing',
      { sources: (list: string) => sourcesFor(list).replace('URIs:', 'uris:') },
    ],
    [
      'mixed URIs',
      {
        sources: (list: string) =>
          sourcesFor(list).replace('Suites:', 'URIs: https://archive.ubuntu.com/ubuntu/\nSuites:'),
      },
    ],
    [
      'continuation',
      {
        sources: (list: string) =>
          sourcesFor(list).replace('Suites:', ' https://archive.ubuntu.com/ubuntu/\nSuites:'),
      },
    ],
  ] as const)(
    'reports an explicit no-op for %s and preserves bytes/status/retry policy',
    (_, input) => {
      const { result, lines, mirrorBytes, originalMirrors, originalSources } = run(
        'download',
        '99',
        input
      );
      expect(result.status).toBe(124);
      expect(mirrorBytes()).toBe(originalMirrors);
      expect(lines('mirror-edits')).toEqual([]);
      expect(result.stderr.match(/apt-install: mirror fallback no-op:/g)).toHaveLength(1);
      if (originalMirrors !== null)
        expect(result.stderr).toContain(`apt-install: mirror list contents:\n${originalMirrors}`);
      expect(lines('download')).toHaveLength(3);
      expect(lines('sleeps')).toEqual(['5', '10']);
    }
  );

  it('retains a mirror-write failure instead of running apt or reporting fallback success', () => {
    const { result, lines, mirrorBytes } = run('download', '99', { sedFailure: '13' });
    expect(result.status).toBe(13);
    expect(lines('download')).toHaveLength(1);
    expect(lines('mirror-edits')).toHaveLength(2);
    expect(mirrorBytes()).toBe(mirrors);
    expect(result.stdout).not.toContain('apt-install: removed');
    expect(result.stderr).toContain('attempt 3 of 3 with status 13');
  });

  it('removes Chrome and Microsoft sources before the bounded Ubuntu package install', () => {
    const { result, lines } = run();
    expect(result.status).toBe(0);
    expect(lines('removals')).toEqual([
      '-f /etc/apt/sources.list.d/google-chrome.list',
      '-f /etc/apt/sources.list.d/microsoft-prod.sources',
    ]);
    expect(lines('apt')).toEqual([update, download, unpack]);
    expect(lines('sudo')).toEqual([
      'rm -f /etc/apt/sources.list.d/google-chrome.list',
      'rm -f /etc/apt/sources.list.d/microsoft-prod.sources',
      `timeout --verbose --kill-after=10s 60s apt-get ${update}`,
      `timeout --verbose --kill-after=10s 120s apt-get ${download}`,
      `timeout --verbose --kill-after=10s 240s apt-get ${unpack}`,
    ]);
    expect(lines('sleeps')).toEqual([]);
  });

  it.each(['update', 'download'])('retries each timed-out %s attempt and recovers', (phase) => {
    const { result, lines } = run(phase, '2');
    expect(result.status).toBe(0);
    expect(lines(phase)).toHaveLength(3);
    expect(lines('timeouts')).toHaveLength(5);
    expect(lines('apt')).toEqual([update, download, unpack]);
    expect(lines('sleeps')).toEqual(['5', '10']);
    expect(result.stderr).toContain('attempt 2 of 3 with status 124');
  });

  it('bounds both phases independently when each recovers on its third attempt', () => {
    const { result, lines } = run('both', '2');
    expect(result.status).toBe(0);
    expect(lines('update')).toHaveLength(3);
    expect(lines('download')).toHaveLength(3);
    expect(lines('timeouts')).toEqual([
      ...Array(3).fill(`--verbose --kill-after=10s 60s apt-get ${update}`),
      ...Array(3).fill(`--verbose --kill-after=10s 120s apt-get ${download}`),
      `--verbose --kill-after=10s 240s apt-get ${unpack}`,
    ]);
    expect(lines('sleeps')).toEqual(['5', '10', '5', '10']);
    expect(lines('apt')).toEqual([update, download, unpack]);
  });

  it.each(['update', 'download'])(
    'stops after three timed-out %s attempts with clear failure',
    (phase) => {
      const { result, lines } = run(phase, '99');
      expect(result.status).toBe(124);
      expect(lines(phase)).toHaveLength(3);
      expect(lines('sleeps')).toEqual(['5', '10']);
      expect(result.stderr).toContain('attempt 3 of 3 with status 124');
      expect(lines('apt')).toEqual(phase === 'update' ? [] : [update]);
      if (phase === 'update') expect(lines('download')).toEqual([]);
      expect(lines('unpack')).toEqual([]);
    }
  );

  it('repairs dpkg and recovers after an unpack attempt is killed mid-dpkg', () => {
    const { result, lines, mirrorBytes } = run('', '0', { dpkgKills: '1' });
    expect(result.status).toBe(0);
    expect(result.stderr).not.toContain(interrupted);
    expect(lines('download')).toHaveLength(1);
    expect(lines('unpack')).toHaveLength(2);
    expect(lines('dpkg')).toEqual(['--configure -a']);
    expect(lines('timeouts')).toEqual([
      `--verbose --kill-after=10s 60s apt-get ${update}`,
      `--verbose --kill-after=10s 120s apt-get ${download}`,
      `--verbose --kill-after=10s 240s apt-get ${unpack}`,
      '--verbose --kill-after=10s 240s dpkg --configure -a',
      `--verbose --kill-after=10s 240s apt-get ${unpack}`,
    ]);
    expect(lines('apt')).toEqual([update, download, unpack]);
    expect(result.stdout).toContain('apt-install: running dpkg --configure -a');
    expect(result.stderr).toContain('attempt 1 of 2 with status 124');
    expect(lines('sleeps')).toEqual(['5']);
    // An unpack timeout is local, so it never arms the mirror fallback.
    expect(mirrorBytes()).toBe(mirrors);
    expect(lines('mirror-edits')).toEqual([]);
  });

  it('returns the last unpack timeout after two killed attempts without another download', () => {
    const { result, lines, mirrorBytes } = run('', '0', { dpkgKills: '2' });
    expect(result.status).toBe(124);
    expect(result.stderr).not.toContain(interrupted);
    expect(result.stderr).toContain('attempt 2 of 2 with status 124');
    expect(lines('download')).toHaveLength(1);
    expect(lines('unpack')).toHaveLength(2);
    expect(lines('dpkg')).toEqual(['--configure -a']);
    expect(lines('sleeps')).toEqual(['5']);
    expect(mirrorBytes()).toBe(mirrors);
  });

  it('arms the fallback once on a download timeout, then recovers a killed unpack', () => {
    const { result, lines, mirrorBytes, beforeInstall, list } = run('download', '1', {
      dpkgKills: '1',
    });
    expect(result.status).toBe(0);
    expect(beforeInstall(1)).toBe(mirrors);
    expect(beforeInstall(2)).toBe(remainingMirrors);
    expect(mirrorBytes()).toBe(remainingMirrors);
    expect(lines('mirror-edits')).toEqual([`-i 1d ${list}`]);
    expect(lines('unpack')).toHaveLength(2);
    expect(lines('dpkg')).toEqual(['--configure -a']);
    expect(lines('sleeps')).toEqual(['5', '5']);
    expect(result.stderr).not.toContain(interrupted);
  });

  it.each([
    ['empty', 'noble', ''],
    ['whitespace-only', 'resolute', '   \n\t\n'],
    ['comment-only', 'noble', '# runner image emptied sources\n  # second comment\n\n'],
  ] as const)(
    'repairs %s ubuntu.sources for Ubuntu %s before apt-get runs, keeping signing',
    (label, codename, content) => {
      const expectedState = label === 'comment-only' ? 'comment-only' : 'empty';
      const { result, lines, sourcesBytes, list, sources, keyring } = run('', '0', {
        sources: () => content,
        osRelease: `ID=ubuntu\nVERSION_CODENAME="${codename}"\n`,
        expectSourcesChange: true,
      });
      expect(result.status, result.stderr).toBe(0);
      expect(sourcesBytes()).toBe(sourcesFor(list, codename, keyring));
      expect(result.stdout).toContain(
        `apt-install: repaired ${sources} (${expectedState}) for Ubuntu ${codename}.`
      );
      expect(lines('sudo')).toEqual([
        'rm -f /etc/apt/sources.list.d/google-chrome.list',
        'rm -f /etc/apt/sources.list.d/microsoft-prod.sources',
        `tee ${sources}`,
        `timeout --verbose --kill-after=10s 60s apt-get ${update}`,
        `timeout --verbose --kill-after=10s 120s apt-get ${download}`,
        `timeout --verbose --kill-after=10s 240s apt-get ${unpack}`,
      ]);
      expect(lines('apt')).toEqual([update, download, unpack]);
    }
  );

  it('repairs empty ubuntu.sources and still supports mirror fallback on a later download timeout', () => {
    const { result, lines, mirrorBytes, sourcesBytes, list, keyring } = run('download', '1', {
      sources: () => '',
      expectSourcesChange: true,
    });
    expect(result.status, result.stderr).toBe(0);
    expect(sourcesBytes()).toBe(sourcesFor(list, 'noble', keyring));
    expect(mirrorBytes()).toBe(remainingMirrors);
    expect(lines('mirror-edits')).toEqual([`-i 1d ${list}`]);
    expect(lines('apt')).toEqual([update, download, unpack]);
  });

  it('leaves a healthy ubuntu.sources with leading comments unchanged', () => {
    const { result, lines, mirrorBytes } = run('', '0', {
      sources: (list) => `# Ubuntu runner sources\n\n${sourcesFor(list)}`,
    });
    expect(result.status, result.stderr).toBe(0);
    expect(mirrorBytes()).toBe(mirrors);
    expect(result.stdout).not.toContain('repaired');
    expect(lines('apt')).toEqual([update, download, unpack]);
  });

  it.each([
    [
      'non-Ubuntu release',
      { sources: (): string => '', osRelease: 'ID=debian\nVERSION_CODENAME=bookworm\n' },
    ],
    [
      'unknown Ubuntu codename',
      { sources: (): string => '', osRelease: 'ID=ubuntu\nVERSION_CODENAME=plucky\n' },
    ],
    ['missing os-release', { sources: (): string => '# comment\n', osRelease: null }],
    ['missing signing keyring', { sources: (): string => '', missingKeyring: true }],
    [
      'ports mirror layout',
      {
        sources: (): string => '',
        mirrors: 'http://ports.ubuntu.com/ubuntu-ports/\tpriority:1\n',
      },
    ],
    ['absent mirror list', { sources: (): string => '# comment\n', mirrors: null }],
  ] as const)(
    'fails at once before apt-get when ubuntu.sources is empty/comment-only on %s',
    (_, input) => {
      const { result, lines, sources } = run('', '0', input);
      expect(result.status).toBe(1);
      expect(lines('apt')).toEqual([]);
      expect(lines('timeouts')).toEqual([]);
      expect(lines('sleeps')).toEqual([]);
      expect(result.stderr).toContain(sources);
      expect(result.stderr).toMatch(/is (empty|comment-only) and cannot be repaired/);
    }
  );

  it.each([
    ['empty target', ''],
    ['healthy target', 'Types: deb\nURIs: https://archive.ubuntu.com/ubuntu/\n'],
  ] as const)(
    'refuses symlinked ubuntu.sources (%s) before apt-get without modifying the target',
    (_, targetContent) => {
      const { result, lines, sources } = run('', '0', { symlinkSourcesTo: targetContent });
      expect(result.status).toBe(1);
      expect(lines('apt')).toEqual([]);
      expect(lines('timeouts')).toEqual([]);
      expect(lines('sleeps')).toEqual([]);
      expect(result.stderr).toContain(sources);
      expect(result.stderr).toContain('symlink');
    }
  );

  it('still fails for a misspelled or absent package without reporting a source problem', () => {
    const { result, lines, mirrorBytes } = run('', '0', {
      missingPackage: 'no-such-tmt-package',
    });
    expect(result.status).toBe(100);
    expect(mirrorBytes()).toBe(mirrors);
    expect(lines('mirror-edits')).toEqual([]);
    expect(lines('download')).toHaveLength(3);
    expect(lines('unpack')).toEqual([]);
    expect(result.stderr).toContain('E: Unable to locate package no-such-tmt-package');
    expect(result.stderr).not.toMatch(/cannot be repaired|symlink|mirror fallback no-op/);
    expect(result.stdout).not.toContain('repaired');
  });
});
