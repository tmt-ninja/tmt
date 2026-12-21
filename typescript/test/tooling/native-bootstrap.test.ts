import {
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { writeExecutable } from '../support/executable-fixture.mjs';
import { createHash } from 'node:crypto';
import path from 'node:path';
import { tmpdir } from 'node:os';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { afterAll, describe, expect, it } from 'vite-plus/test';
import * as tar from 'tar';
import { runCli, withSandbox, type Sandbox } from '../support/cli-process.js';

const repositoryRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');
const { generateNativeBootstrap } = (await import(
  pathToFileURL(path.join(repositoryRoot, 'scripts', 'native-bootstrap.mjs')).href
)) as unknown as {
  generateNativeBootstrap: (
    manifestFile: string,
    archiveDirectory: string,
    planFile?: string
  ) => Promise<string>;
};

// The CLI archive's files, from the artifact policy that owns the list.
const { runtimeFiles, companionFiles } = (await import(
  pathToFileURL(path.join(repositoryRoot, 'scripts', 'native-artifact-policy.mjs')).href
)) as unknown as {
  runtimeFiles: () => string[];
  companionFiles: () => string[];
};
const REQUIRED_FILES = [...runtimeFiles(), ...companionFiles()];
const COMPANIONS = companionFiles();

function nativeTarget(): string {
  const architecture = process.arch === 'arm64' ? 'aarch64' : 'x86_64';
  const platform = process.platform === 'darwin' ? 'apple-darwin' : 'unknown-linux-musl';
  return `${architecture}-${platform}`;
}

type Fixture = {
  readonly archive: string;
  readonly manifest: string;
  readonly version: string;
  readonly target: string;
};

const DEFAULT_VERSION = '5.0.0-alpha.1';
const DEFAULT_TARGET = nativeTarget();
let sharedDefaultFixtureRoot: string | undefined;
let sharedDefaultFixturePromise: Promise<Fixture> | undefined;
let sharedToolsRoot: string | undefined;

afterAll(() => {
  if (sharedDefaultFixtureRoot) {
    rmSync(sharedDefaultFixtureRoot, { recursive: true, force: true });
    sharedDefaultFixtureRoot = undefined;
    sharedDefaultFixturePromise = undefined;
  }
  if (sharedToolsRoot) {
    rmSync(sharedToolsRoot, { recursive: true, force: true });
    sharedToolsRoot = undefined;
  }
});

async function buildFixtureIn(
  fixtureRoot: string,
  version: string,
  target: string
): Promise<Fixture> {
  const name = `tmux-team-${version}-${target}.tar.gz`;
  const rootName = name.slice(0, -'.tar.gz'.length);
  const tree = path.join(fixtureRoot, 'tree');
  const root = path.join(tree, rootName);
  const archive = path.join(fixtureRoot, name);
  const manifest = path.join(fixtureRoot, 'dist-manifest.json');
  mkdirSync(root, { recursive: true });
  writeExecutable(path.join(root, 'tmt'), stubExecutable(), 0o755);
  for (const file of REQUIRED_FILES.slice(1)) {
    // A companion is never run here; it only has to be an executable file.
    const companion = COMPANIONS.includes(file);
    writeFileSync(path.join(root, file), companion ? '#!/bin/sh\nexit 0\n' : `${file}\n`, {
      mode: companion ? 0o755 : 0o644,
    });
  }
  await tar.c({ cwd: tree, file: archive, gzip: true }, [rootName]);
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
          assets: REQUIRED_FILES.map((file) => ({ path: file })),
        },
      },
      releases: [{ app_name: 'tmt-cli', app_version: version, artifacts: [name] }],
    })}\n`
  );
  // The release's signed record and its sidecar: the installer downloads both
  // next to the archive and the installed binary verifies them (#8127). The
  // stub tmt below checks they arrive; the signature itself is Go's to verify.
  writeFileSync(path.join(fixtureRoot, 'tmt-release-record.json'), '{"fixture":"record"}\n');
  writeFileSync(path.join(fixtureRoot, 'tmt-release-record.json.sig'), '{"fixture":"sidecar"}\n');
  return { archive, manifest, version, target };
}

function getSharedDefaultFixture(): Promise<Fixture> {
  if (!sharedDefaultFixturePromise) {
    sharedDefaultFixtureRoot = mkdtempSync(path.join(tmpdir(), 'bootstrap-default-fixture-'));
    sharedDefaultFixturePromise = buildFixtureIn(
      sharedDefaultFixtureRoot,
      DEFAULT_VERSION,
      DEFAULT_TARGET
    );
  }
  return sharedDefaultFixturePromise;
}

async function createFixture(
  sandbox: Sandbox,
  options: { readonly version?: string; readonly target?: string } = {}
): Promise<Fixture> {
  const version = options.version ?? DEFAULT_VERSION;
  const target = options.target ?? DEFAULT_TARGET;
  const fixtureRoot = mkdtempSync(path.join(sandbox.root, 'bootstrap-fixture-'));
  if (version === DEFAULT_VERSION && target === DEFAULT_TARGET) {
    const shared = await getSharedDefaultFixture();
    const sharedDir = path.dirname(shared.archive);
    const archiveName = path.basename(shared.archive);
    const archive = path.join(fixtureRoot, archiveName);
    const manifest = path.join(fixtureRoot, 'dist-manifest.json');
    copyFileSync(shared.archive, archive);
    copyFileSync(shared.manifest, manifest);
    copyFileSync(
      path.join(sharedDir, 'tmt-release-record.json'),
      path.join(fixtureRoot, 'tmt-release-record.json')
    );
    copyFileSync(
      path.join(sharedDir, 'tmt-release-record.json.sig'),
      path.join(fixtureRoot, 'tmt-release-record.json.sig')
    );
    return { archive, manifest, version, target };
  }
  return buildFixtureIn(fixtureRoot, version, target);
}

const executableWriter = fileURLToPath(
  new URL('../support/executable-fixture.mjs', import.meta.url)
);
const shellQuote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;

function stubExecutable(): string {
  return `#!/bin/sh
set -eu
log="\${TMT_BOOTSTRAP_STUB_LOG:?}"
command=\${1-}
printf 'command=%s\\n' "$command" >> "$log"
if [ "\${TMT_BOOTSTRAP_AUDIT_ENV-}" = 1 ]; then
  printf 'tokens:%s=%s,%s\\n' "$command" "\${GH_TOKEN+x}" "\${GITHUB_TOKEN+x}" >> "$log"
fi
shift || true
prefix=
archive=
previous=
for argument do
  printf 'arg=%s\\n' "$argument" >> "$log"
  if [ "$argument" = --prefix ]; then prefix=\${2:?}; fi
  if [ "$previous" = --archive ]; then archive=$argument; fi
  previous=$argument
  shift
done
case "$command" in
  __native-install)
    # The installer must have put the signed record and its sidecar beside the archive.
    [ -s "$(dirname "$archive")/tmt-release-record.json" ] && [ -s "$(dirname "$archive")/tmt-release-record.json.sig" ] || {
      printf '%s\\n' 'no signed release record next to the archive' >&2
      exit 65
    }
    if [ "\${TMT_BOOTSTRAP_NATIVE_FAILURE-}" = 1 ]; then
      printf '%s' 'native failure detail'
      printf '%s\\n' 'native stderr detail' >&2
      exit 9
    fi
    mkdir -p "$prefix/bin"
    ${shellQuote(process.execPath)} ${shellQuote(executableWriter)} --write "$prefix/bin/tmt" 493 < "$0"
    ln -sf tmt "$prefix/bin/tmux-team"
    case "\${TMT_BOOTSTRAP_NATIVE_RESULT-installed}" in
      current) printf '%s\\n' "Current tmt \${TMT_BOOTSTRAP_FIXTURE_VERSION:?} at $prefix/bin/tmt" ;;
      ascii-installed) printf '%s\\n' "+ Installed tmt \${TMT_BOOTSTRAP_FIXTURE_VERSION:?} at $prefix/bin/tmt" ;;
      ascii-current) printf '%s\\n' "+ Current tmt \${TMT_BOOTSTRAP_FIXTURE_VERSION:?} at $prefix/bin/tmt" ;;
      unknown) printf '%s' "$TMT_BOOTSTRAP_NATIVE_OUTPUT" ;;
      *) printf '%s\\n' "✓ Installed tmt \${TMT_BOOTSTRAP_FIXTURE_VERSION:?} at $prefix/bin/tmt" ;;
    esac
    ;;
  install)
    if [ "\${TMT_BOOTSTRAP_SKILL_FAILURE-}" = 1 ]; then exit 7; fi
    if [ "\${TMT_BOOTSTRAP_SKILL_NOTICES-}" = 1 ]; then
      printf '%s\\n' 'Recoverable backup: /private/fixture/backup' 'Warning: fixture safety notice' 'Picker action: install the optional picker before choosing it.'
    fi
    printf '%s\\n' "Installed shared skill 'tmt' at $HOME/.agents/skills/tmt" \
      "Installed shared skill 'tmt-inbox' at $HOME/.agents/skills/tmt-inbox" \
      'hint: reload or restart your agent to use the current skill; existing conversations can read tmt learn --skill'
    ;;
  setup)
    if [ "\${TMT_BOOTSTRAP_SETUP_FAILURE-}" = 1 ]; then exit 8; fi
    if [ -t 0 ]; then printf 'stdin=terminal\\n' >> "$log"; fi
    printf 'path=%s\\n' "$(command -v tmt)" >> "$log"
    ;;
  *) exit 64 ;;
esac
`;
}

function writeCurlFixture(directory: string): void {
  const script = `#!/bin/sh
set -eu
: "\${TMT_BOOTSTRAP_CURL_LOG:?}"
printf '%s\\n' "$@" >> "$TMT_BOOTSTRAP_CURL_LOG.args"
output=
url=
progress=no
while [ "$#" -gt 0 ]; do
  case "$1" in
    --output|-o) output=$2; shift 2 ;;
    --progress-bar|-\#) progress=yes; shift ;;
    --proto|--proto-redir|--max-redirs|--connect-timeout|--max-time|--max-filesize) shift 2 ;;
    --disable|--fail|--silent|--show-error|--location|--tlsv1.2|-f|-s|-S|-L|-fsSL|-sSfL) shift ;;
    *) url=$1; shift ;;
  esac
done
printf '%s\\n' "$url" >> "$TMT_BOOTSTRAP_CURL_LOG"
case "$url" in
  https://api.github.com/*) printf 'normal bootstrap requested API\\n' >&2; exit 97 ;;
esac
case "$url" in
  *tmt-release-record.json.sig|*tmt-release-record.json)
    [ "\${TMT_BOOTSTRAP_NO_RECORD-}" != 1 ] || exit 22
    case "$url" in
      *.sig) source=\${TMT_BOOTSTRAP_ARCHIVE:?}; source=$(dirname "$source")/tmt-release-record.json.sig ;;
      *) source=\${TMT_BOOTSTRAP_ARCHIVE:?}; source=$(dirname "$source")/tmt-release-record.json ;;
    esac ;;
  *dist-manifest.json) source=\${TMT_BOOTSTRAP_MANIFEST:?} ;;
  *.tar.gz) source=\${TMT_BOOTSTRAP_ARCHIVE:?} ;;
  *) exit 22 ;;
esac
if [ "\${TMT_BOOTSTRAP_CURL_FAILURE-}" = 1 ]; then
  printf 'partial download' > "$output"
  exit 56
fi
if [ "\${TMT_BOOTSTRAP_INTERRUPT-}" = 1 ]; then
  printf 'partial download' > "$output"
  kill -TERM "$PPID"
  exit 143
fi
cp "$source" "$output"
if [ "$progress" = yes ]; then printf '######################################################################## 100.0%%\\r\\n' >&2; fi
if [ "\${TMT_BOOTSTRAP_SHORT-}" = 1 ]; then : > "$output"; fi
if [ "\${TMT_BOOTSTRAP_CORRUPT-}" = manifest ] && printf '%s' "$url" | grep -q dist-manifest; then
  printf 'X' | dd of="$output" bs=1 count=1 conv=notrunc 2>/dev/null
elif [ "\${TMT_BOOTSTRAP_CORRUPT-}" = archive ] && printf '%s' "$url" | grep -q tar.gz; then
  printf 'X' | dd of="$output" bs=1 count=1 conv=notrunc 2>/dev/null
fi
`;
  const target = path.join(directory, 'curl');
  writeExecutable(target, script, 0o755);
}

function writeUnameFixture(directory: string): void {
  const target = path.join(directory, 'uname');
  writeExecutable(target, '#!/bin/sh\nprintf "%s\\n" "Plan9"\n', 0o755);
}

function getSharedTools(): { curl: string; uname: string } {
  if (!sharedToolsRoot) {
    sharedToolsRoot = mkdtempSync(path.join(tmpdir(), 'bootstrap-shared-tools-'));
    writeCurlFixture(sharedToolsRoot);
    writeUnameFixture(sharedToolsRoot);
  }
  return {
    curl: path.join(sharedToolsRoot, 'curl'),
    uname: path.join(sharedToolsRoot, 'uname'),
  };
}

async function runBootstrap(
  sandbox: Sandbox,
  script: string,
  fixture: Fixture,
  args: readonly string[] = [],
  options: {
    readonly prefix?: string;
    readonly corrupt?: 'manifest' | 'archive';
    readonly curlFailure?: boolean;
    readonly interrupted?: boolean;
    readonly shortDownload?: boolean;
    /** The release serves no signed record or sidecar. */
    readonly noRecord?: boolean;
    readonly skillFailure?: boolean;
    readonly setupFailure?: boolean;
    readonly noColor?: string;
    readonly ci?: string;
    readonly pipeScript?: boolean;
    readonly pipeStdout?: boolean;
    readonly pipeStderr?: boolean;
    readonly mergeOutput?: boolean;
    readonly nativeFailure?: boolean;
    readonly skillNotices?: boolean;
    readonly nativeResult?: 'current' | 'ascii-installed' | 'ascii-current' | 'unknown';
    readonly nativeOutput?: string;
    readonly auditTokenEnv?: boolean;
    readonly unsupportedPlatform?: boolean;
    readonly endpointOverride?: string;
    /** Run under a pseudo-terminal, as a person at a shell would. */
    readonly terminal?: boolean;
    /** System directories on PATH after the fake tools; the host's by default. */
    readonly systemPath?: string;
  } = {}
) {
  const stage = mkdtempSync(path.join(sandbox.root, 'bootstrap-tmp-'));
  const fakeBin = mkdtempSync(path.join(sandbox.root, 'bootstrap-tools-'));
  const installer = path.join(sandbox.root, 'native-bootstrap.sh');
  // The installer is always invoked as an argument to /bin/sh or /bin/cat, never directly via execve.
  writeFileSync(installer, script, { mode: 0o700 });
  const sharedTools = getSharedTools();
  symlinkSync(sharedTools.curl, path.join(fakeBin, 'curl'));
  if (options.unsupportedPlatform) symlinkSync(sharedTools.uname, path.join(fakeBin, 'uname'));
  const prefix = options.prefix ?? path.join(sandbox.home, '.local');
  const log = path.join(sandbox.root, 'stub.log');
  const curlLog = path.join(sandbox.root, 'curl.log');
  const systemPath = options.systemPath ?? '/usr/bin:/bin:/usr/sbin:/sbin';
  const installerArgs = ['--prefix', prefix, ...args];
  // `script` gives the installer a pseudo-terminal: BSD and util-linux differ.
  const quote = (word: string) => `'${word.replaceAll("'", "'\\''")}'`;
  const stdoutFile = path.join(sandbox.root, 'installer-stdout');
  const stderrFile = path.join(sandbox.root, 'installer-stderr');
  const invocation = options.pipeScript
    ? `/bin/cat ${quote(installer)} | /bin/sh -s -- ${installerArgs.map(quote).join(' ')}`
    : ['/bin/sh', installer, ...installerArgs].map(quote).join(' ');
  const quoted = `{ ${invocation}; }${options.pipeStdout ? ` > ${quote(stdoutFile)}` : ''}${options.pipeStderr ? ` 2> ${quote(stderrFile)}` : ''}`;
  const cli = !options.terminal
    ? options.mergeOutput
      ? { executable: '/bin/sh', args: ['-c', `${quoted} 2>&1`] }
      : { executable: '/bin/sh', args: [installer] }
    : process.platform === 'darwin'
      ? { executable: '/usr/bin/script', args: ['-q', '/dev/null', '/bin/sh', '-c', quoted] }
      : { executable: 'script', args: ['-qec', quoted, '/dev/null'] };
  const result = await runCli(
    {
      ...sandbox,
      cli,
      env: {
        ...sandbox.env,
        CI: options.ci ?? '',
        NO_COLOR: options.noColor,
        PATH: `${fakeBin}:${systemPath}`,
        TMPDIR: stage,
        TMT_BOOTSTRAP_STUB_LOG: log,
        TMT_BOOTSTRAP_CURL_LOG: curlLog,
        TMT_BOOTSTRAP_FIXTURE_VERSION: fixture.version,
        TMT_BOOTSTRAP_MANIFEST: fixture.manifest,
        TMT_BOOTSTRAP_ARCHIVE: fixture.archive,
        ...(options.corrupt === undefined ? {} : { TMT_BOOTSTRAP_CORRUPT: options.corrupt }),
        ...(options.curlFailure ? { TMT_BOOTSTRAP_CURL_FAILURE: '1' } : {}),
        ...(options.interrupted ? { TMT_BOOTSTRAP_INTERRUPT: '1' } : {}),
        ...(options.shortDownload ? { TMT_BOOTSTRAP_SHORT: '1' } : {}),
        ...(options.noRecord ? { TMT_BOOTSTRAP_NO_RECORD: '1' } : {}),
        ...(options.skillFailure ? { TMT_BOOTSTRAP_SKILL_FAILURE: '1' } : {}),
        ...(options.setupFailure ? { TMT_BOOTSTRAP_SETUP_FAILURE: '1' } : {}),
        ...(options.nativeFailure ? { TMT_BOOTSTRAP_NATIVE_FAILURE: '1' } : {}),
        ...(options.skillNotices ? { TMT_BOOTSTRAP_SKILL_NOTICES: '1' } : {}),
        ...(options.nativeResult ? { TMT_BOOTSTRAP_NATIVE_RESULT: options.nativeResult } : {}),
        ...(options.nativeOutput !== undefined
          ? { TMT_BOOTSTRAP_NATIVE_OUTPUT: options.nativeOutput }
          : {}),
        ...(options.auditTokenEnv
          ? { TMT_BOOTSTRAP_AUDIT_ENV: '1', GH_TOKEN: 'gh-canary', GITHUB_TOKEN: 'github-canary' }
          : {}),
        ...(options.endpointOverride
          ? { TMT_NATIVE_BOOTSTRAP_ENDPOINT: options.endpointOverride }
          : {}),
      },
    },
    options.terminal || options.mergeOutput ? [] : installerArgs,
    { deadlineMs: 15_000 }
  );
  return {
    result: {
      ...result,
      stdout: options.pipeStdout ? readFileSync(stdoutFile, 'utf8') : result.stdout,
      stderr: options.pipeStderr ? readFileSync(stderrFile, 'utf8') : result.stderr,
    },
    terminalOutput: result.stdout,
    prefix,
    log: existsSync(log) ? readFileSync(log, 'utf8') : '',
    stage,
    curlLog,
    curlArgs: existsSync(`${curlLog}.args`) ? readFileSync(`${curlLog}.args`, 'utf8') : '',
  };
}

function expectCleanStage(stage: string): void {
  expect(readdirSync(stage)).toEqual([]);
}

describe('native curl bootstrap', () => {
  it.each(['path-missing', 'setup-failure'] as const)(
    'captures isolated terminal and piped %s output',
    { timeout: 30_000 },
    async (scenario) => {
      for (const terminal of [false, true]) {
        await withSandbox(async (sandbox) => {
          const fixture = await createFixture(sandbox);
          const script = await generateNativeBootstrap(
            fixture.manifest,
            path.dirname(fixture.archive)
          );
          const prefix = path.join(sandbox.home, '.local');
          const run = await runBootstrap(sandbox, script, fixture, [], {
            prefix,
            terminal,
            mergeOutput: true,
            systemPath: `${scenario === 'path-missing' ? '' : `${prefix}/bin:`}/usr/bin:/bin:/usr/sbin:/sbin`,
            setupFailure: scenario === 'setup-failure' && terminal,
            skillFailure: scenario === 'setup-failure' && !terminal,
          });
          expect(run.result.status).toBe(scenario === 'setup-failure' && !terminal ? 1 : 0);
          expect(existsSync(path.join(prefix, 'bin', 'tmt'))).toBe(true);
          expectCleanStage(run.stage);
          const plain = (run.result.stdout + run.result.stderr)
            .replace(/\x1b\[[0-9;]*m/g, '')
            .replaceAll('\r', '');
          if (scenario === 'path-missing')
            expect(plain).toContain(
              `! ${prefix}/bin is not in PATH yet. Add it to PATH, then run hash -r or open a new shell.`
            );
          if (scenario === 'setup-failure') {
            if (terminal)
              expect(plain).toContain(
                '! Setup did not finish; tmt is installed. Run tmt setup again when ready.'
              );
            else {
              expect(plain).toContain(
                '! The native binary is installed, but skill setup failed. Inspect conflicts before explicitly running the new tmt install --force; it backs up conflicting links/content.'
              );
              expect(plain).toContain(
                'No data was migrated or deleted. Retry with the absolute new tmt path.'
              );
            }
          }
          const commands = plain.split('Next:\n')[1].trim().split('\n');
          expect(commands.length).toBeLessThanOrEqual(3);
          const directory = process.env.TMT_BOOTSTRAP_CAPTURE_DIR;
          if (directory) {
            expect(path.isAbsolute(directory)).toBe(true);
            mkdirSync(directory, { recursive: true });
            writeFileSync(
              path.join(directory, `${scenario}-${terminal ? 'tty' : 'piped'}.txt`),
              `${run.result.stdout}${run.result.stderr}`
            );
          }
        });
      }
    }
  );

  it.each([
    { name: 'piped', terminal: false, ci: '', noColor: undefined, progress: false, color: false },
    { name: 'terminal', terminal: true, ci: '', noColor: undefined, progress: true, color: true },
    {
      name: 'CI terminal',
      terminal: true,
      ci: '1',
      noColor: undefined,
      progress: false,
      color: false,
    },
    { name: 'NO_COLOR', terminal: true, ci: '', noColor: '1', progress: true, color: false },
    { name: 'empty NO_COLOR', terminal: true, ci: '', noColor: '', progress: true, color: false },
  ])('gates archive progress and colour for $name', { timeout: 20_000 }, async (mode) => {
    await withSandbox(async (sandbox) => {
      const fixture = await createFixture(sandbox);
      const script = await generateNativeBootstrap(fixture.manifest, path.dirname(fixture.archive));
      const run = await runBootstrap(sandbox, script, fixture, ['--no-skill'], {
        ...mode,
        systemPath:
          mode.name === 'terminal'
            ? `${path.join(sandbox.home, '.local', 'bin')}:/usr/bin:/bin:/usr/sbin:/sbin`
            : undefined,
      });
      expect(run.result.status).toBe(0);
      const output = run.result.stdout + run.result.stderr;
      expect(output.includes('Downloading tmt ')).toBe(mode.progress);
      expect(run.curlArgs.split('\n').filter((arg) => arg === '--progress-bar')).toHaveLength(
        mode.progress ? 1 : 0
      );
      expect(run.curlArgs.split('\n').filter((arg) => arg === '--silent')).toHaveLength(
        mode.progress ? 3 : 4
      );
      expect(readFileSync(run.curlLog, 'utf8').trim().split('\n')).toHaveLength(4);
      expect(output.includes('\x1b[')).toBe(mode.color);
      const plain = output.replace(/\x1b\[[0-9;]*m/g, '').replaceAll('\r', '');
      expect(plain).toContain(`Install tmt ${fixture.version} (`);
      expect(plain).toContain('✓ Downloaded and verified archive');
      expect(plain).toContain(`✓ Installed tmt ${fixture.version} at `);
      expect(plain).not.toContain('{"installed":true}');
      if (mode.name === 'terminal') {
        expect(run.result.stdout).toContain('\x1b[2m');
        expect(plain).not.toContain('! ');
      }
      expect(plain.split('Next:\n')[1].trim().split('\n').length).toBeLessThanOrEqual(3);
      if (mode.progress)
        expect(plain).toMatch(/Downloading tmt .* \((macOS|Linux) (arm64|x64), [\d.]+ (B|kB|MB)\)/);
      expectCleanStage(run.stage);
    });
  });

  it.each([true, false])(
    'tests stderr independently of stdout, with piped script stdin (stdout piped=%s)',
    { timeout: 20_000 },
    async (pipeStdout) => {
      await withSandbox(async (sandbox) => {
        const fixture = await createFixture(sandbox);
        const script = await generateNativeBootstrap(
          fixture.manifest,
          path.dirname(fixture.archive)
        );
        const run = await runBootstrap(sandbox, script, fixture, ['--no-setup'], {
          terminal: true,
          pipeScript: true,
          pipeStdout,
          pipeStderr: !pipeStdout,
        });
        expect(run.result.status).toBe(0);
        expect(run.curlArgs.includes('--progress-bar')).toBe(pipeStdout);
        if (pipeStdout) {
          expect(run.result.stdout).not.toContain('\x1b[');
          expect(run.terminalOutput).toContain('Downloading tmt ');
        } else {
          expect(run.terminalOutput).not.toContain('Downloading tmt ');
          expect(run.result.stderr).not.toContain('\x1b[');
        }
        expectCleanStage(run.stage);
      });
    }
  );

  it(
    'keeps the download label when display size is unavailable without probing another endpoint',
    { timeout: 20_000 },
    async () => {
      await withSandbox(async (sandbox) => {
        const fixture = await createFixture(sandbox);
        const original = await generateNativeBootstrap(
          fixture.manifest,
          path.dirname(fixture.archive)
        );
        const script = original.replace(/archive_display_size='[^']*'/g, "archive_display_size=''");
        const run = await runBootstrap(sandbox, script, fixture, ['--no-skill'], {
          terminal: true,
        });
        expect(run.result.status).toBe(0);
        expect(run.result.stdout).toMatch(/Downloading tmt .* \((macOS|Linux) (arm64|x64)\)/);
        expect(readFileSync(run.curlLog, 'utf8').trim().split('\n')).toHaveLength(4);
        expectCleanStage(run.stage);
      });
    }
  );

  it('quotes apostrophes and shell metacharacters in required Next commands, ahead of optional hints', async () => {
    await withSandbox(async (sandbox) => {
      const fixture = await createFixture(sandbox);
      const script = await generateNativeBootstrap(fixture.manifest, path.dirname(fixture.archive));
      const prefix = path.join(sandbox.home, "one's literal $(printf unsafe) prefix");
      const run = await runBootstrap(sandbox, script, fixture, [], { prefix });
      expect(run.result.status).toBe(0);
      expect(run.result.stdout).toContain(
        `${prefix}/bin is not in PATH yet. Add it to PATH, then run hash -r or open a new shell.`
      );
      const commands = run.result.stdout
        .split('Next:\n')[1]
        .trim()
        .split('\n')
        .map((line) => line.trim());
      expect(commands).toHaveLength(3);
      expect(commands[0]).toMatch(/^export PATH=/);
      expect(commands[1]).toBe('hash -r');
      expect(commands[2]).toBe(`${shellQuote(path.join(prefix, 'bin/tmt'))} setup`);
      const check = await runCli({ ...sandbox, cli: { executable: '/bin/sh', args: ['-c'] } }, [
        `${commands[0]}; printf '%s' "$PATH"`,
      ]);
      expect(check.status).toBe(0);
      expect(check.stdout).toBe(`${prefix}/bin:${sandbox.env.PATH}`);
      expectCleanStage(run.stage);
    });
  });

  it('reports the captured Installed outcome with version/path and no trailing period', async () => {
    await withSandbox(async (sandbox) => {
      const fixture = await createFixture(sandbox);
      const script = await generateNativeBootstrap(fixture.manifest, path.dirname(fixture.archive));
      const run = await runBootstrap(sandbox, script, fixture, ['--no-skill']);
      expect(run.result.status).toBe(0);
      expect(run.result.stdout.split('\n')).toContain(
        `✓ Installed tmt ${fixture.version} at ${run.prefix}/bin/tmt`
      );
      expect(run.result.stdout).not.toContain('already current');
      expectCleanStage(run.stage);
    });
  });

  it('reports the captured Current outcome as already current with no trailing period', async () => {
    await withSandbox(async (sandbox) => {
      const fixture = await createFixture(sandbox);
      const script = await generateNativeBootstrap(fixture.manifest, path.dirname(fixture.archive));
      const run = await runBootstrap(sandbox, script, fixture, ['--no-skill'], {
        nativeResult: 'current',
      });
      expect(run.result.status).toBe(0);
      expect(run.result.stdout.split('\n')).toContain(
        `✓ tmt ${fixture.version} is already current at ${run.prefix}/bin/tmt`
      );
      expect(run.result.stdout).not.toContain('✓ Installed tmt');
      expectCleanStage(run.stage);
    });
  });

  it.each(['installed', 'current'] as const)(
    'renders an ASCII-marked %s status under LANG=C',
    async (outcome) => {
      await withSandbox(async (sandbox) => {
        const fixture = await createFixture(sandbox);
        const script = await generateNativeBootstrap(
          fixture.manifest,
          path.dirname(fixture.archive)
        );
        const run = await runBootstrap(
          { ...sandbox, env: { ...sandbox.env, LANG: 'C', LC_ALL: 'C' } },
          script,
          fixture,
          ['--no-skill'],
          { nativeResult: `ascii-${outcome}` }
        );
        const status =
          outcome === 'installed'
            ? `Installed tmt ${fixture.version} at ${run.prefix}/bin/tmt`
            : `tmt ${fixture.version} is already current at ${run.prefix}/bin/tmt`;
        expect(run.result.status).toBe(0);
        expect(run.result.stdout.split('\n')).toContain(`✓ ${status}`);
        expect(run.result.stdout).not.toMatch(/^\+ (?:Installed|Current) tmt /m);
        expectCleanStage(run.stage);
      });
    }
  );

  it.each([false, true])(
    'prints unknown native output unchanged without evaluation (multiline=%s)',
    async (multiline) => {
      await withSandbox(async (sandbox) => {
        const fixture = await createFixture(sandbox);
        const script = await generateNativeBootstrap(
          fixture.manifest,
          path.dirname(fixture.archive)
        );
        const marker = path.join(sandbox.root, 'must-not-exist');
        const nativeOutput = multiline
          ? `Installed tmt ${fixture.version} at /future/path\nAdditional notice $(touch ${marker})\n`
          : `Unknown native outcome $(touch ${marker})`;
        const run = await runBootstrap(sandbox, script, fixture, ['--no-skill'], {
          nativeResult: 'unknown',
          nativeOutput,
        });
        expect(run.result.status).toBe(0);
        expect(run.result.stdout).toContain(nativeOutput);
        expect(run.result.stdout).not.toContain('✓ Installed tmt');
        expect(run.result.stdout).not.toContain('already current');
        expect(existsSync(marker)).toBe(false);
        expectCleanStage(run.stage);
      });
    }
  );

  it('uses bare Next commands when both published commands are already on PATH', async () => {
    await withSandbox(async (sandbox) => {
      const fixture = await createFixture(sandbox);
      const script = await generateNativeBootstrap(fixture.manifest, path.dirname(fixture.archive));
      const prefix = path.join(sandbox.home, '.local');
      const run = await runBootstrap(sandbox, script, fixture, [], {
        prefix,
        systemPath: `${prefix}/bin:/usr/bin:/bin:/usr/sbin:/sbin`,
      });
      expect(run.result.status).toBe(0);
      expect(
        run.result.stdout
          .split('Next:\n')[1]
          .trim()
          .split('\n')
          .map((line) => line.trim())
      ).toEqual(['tmt setup', 'tmt learn --skill', 'tmt upgrade']);
      expectCleanStage(run.stage);
    });
  });

  it('retains successful skill reports, backups, warnings and picker guidance', async () => {
    await withSandbox(async (sandbox) => {
      const fixture = await createFixture(sandbox);
      const script = await generateNativeBootstrap(fixture.manifest, path.dirname(fixture.archive));
      const run = await runBootstrap(sandbox, script, fixture, [], { skillNotices: true });
      expect(run.result.status).toBe(0);
      expect(run.result.stdout).toContain('✓ Installed agent skills');
      expect(run.result.stdout).toContain('! Recoverable backup: /private/fixture/backup');
      expect(run.result.stdout).toContain('! Warning: fixture safety notice');
      expect(run.result.stdout).toContain(
        'Picker action: install the optional picker before choosing it.'
      );
      expect(run.log).toContain('command=install');
      expectCleanStage(run.stage);
    });
  });

  it('preserves native failure status, both diagnostic streams and manager guidance', async () => {
    await withSandbox(async (sandbox) => {
      const fixture = await createFixture(sandbox);
      const script = await generateNativeBootstrap(fixture.manifest, path.dirname(fixture.archive));
      const run = await runBootstrap(sandbox, script, fixture, [], { nativeFailure: true });
      expect(run.result.status).toBe(9);
      expect(run.result.stderr).toContain('native failure detail');
      expect(run.result.stderr).toContain('native stderr detail');
      expect(run.result.stderr).toContain(
        '✕ Native installation did not finish cleanly; inspect the error above before retrying.'
      );
      expect(run.result.stderr).toContain(
        '! If the prefix contains an npm/pnpm/brew/manual command, choose another prefix or remove it with its original manager. This installer never overwrites that command.'
      );
      expect(run.log).not.toContain('command=install');
      expect(existsSync(path.join(run.prefix, 'bin', 'tmt'))).toBe(false);
      expectCleanStage(run.stage);
    });
  });

  it(
    'removes inherited tokens from staged install, setup and skill children on success and failure',
    { timeout: 20_000 },
    async () => {
      await withSandbox(async (sandbox) => {
        const fixture = await createFixture(sandbox);
        const script = await generateNativeBootstrap(
          fixture.manifest,
          path.dirname(fixture.archive)
        );
        const skill = await runBootstrap(sandbox, script, fixture, [], { auditTokenEnv: true });
        expect(skill.result.status).toBe(0);
        expect(skill.log).toContain('tokens:__native-install=,\n');
        expect(skill.log).toContain('tokens:install=,\n');
        expectCleanStage(skill.stage);
        const setup = await runBootstrap(sandbox, script, fixture, [], {
          auditTokenEnv: true,
          terminal: true,
        });
        expect(setup.result.status).toBe(0);
        expect(setup.log).toContain('tokens:setup=,\n');
        expectCleanStage(setup.stage);
        const failed = await runBootstrap(sandbox, script, fixture, [], {
          auditTokenEnv: true,
          skillFailure: true,
        });
        expect(failed.result.status).toBe(1);
        expect(failed.log).toContain('tokens:install=,\n');
        expect(failed.result.stderr).toContain('skill setup failed');
        expectCleanStage(failed.stage);
        for (const run of [skill, setup, failed]) {
          expect(run.log).not.toMatch(/tokens:[^=]+=x|tokens:[^=]+=[^,]*,x/);
          expect(run.log + run.result.stdout + run.result.stderr).not.toContain('gh-canary');
          expect(run.log + run.result.stdout + run.result.stderr).not.toContain('github-canary');
        }
      });
    }
  );

  it('checks every archive in a multi-platform release before host selection', async () => {
    await withSandbox(async (sandbox) => {
      const targets = [
        'aarch64-apple-darwin',
        'aarch64-unknown-linux-musl',
        'x86_64-unknown-linux-musl',
      ];
      const directory = mkdtempSync(path.join(sandbox.root, 'release-bundle-'));
      const combined = {
        artifacts: {} as Record<string, unknown>,
        releases: [
          { app_name: 'tmt-cli', app_version: '5.0.0-alpha.1', artifacts: [] as string[] },
        ],
      };
      let host: Fixture | undefined;
      let foreignArchive = '';
      for (const target of targets) {
        const fixture = await createFixture(sandbox, { target });
        const metadata = JSON.parse(readFileSync(fixture.manifest, 'utf8')) as typeof combined;
        Object.assign(combined.artifacts, metadata.artifacts);
        combined.releases[0].artifacts.push(path.basename(fixture.archive));
        const archive = path.join(directory, path.basename(fixture.archive));
        copyFileSync(fixture.archive, archive);
        for (const record of ['tmt-release-record.json', 'tmt-release-record.json.sig'])
          copyFileSync(
            path.join(path.dirname(fixture.archive), record),
            path.join(directory, record)
          );
        if (target === nativeTarget()) host = { ...fixture, archive };
        else foreignArchive = archive;
      }
      const manifest = path.join(directory, 'dist-manifest.json');
      writeFileSync(manifest, JSON.stringify(combined));
      const plan = path.join(directory, 'plan.json');
      writeFileSync(plan, JSON.stringify(combined));
      const script = await generateNativeBootstrap(manifest, directory, plan);
      expect(host).toBeDefined();
      const run = await runBootstrap(sandbox, script, { ...host!, manifest }, ['--no-skill']);
      expect(run.result.status).toBe(0);
      expect(readFileSync(run.curlLog, 'utf8')).toContain(path.basename(host!.archive));
      expectCleanStage(run.stage);

      const retired = await createFixture(sandbox, { target: 'x86_64-apple-darwin' });
      await expect(
        generateNativeBootstrap(retired.manifest, path.dirname(retired.archive))
      ).rejects.toThrow('Unsupported bootstrap target');

      const incomplete = structuredClone(combined);
      delete incomplete.artifacts[path.basename(foreignArchive)];
      writeFileSync(manifest, JSON.stringify(incomplete));
      await expect(generateNativeBootstrap(manifest, directory, plan)).rejects.toThrow(
        'Release must contain every planned native artifact'
      );
      writeFileSync(manifest, JSON.stringify(combined));

      // Even an archive for a different CPU/OS is part of the release trust input.
      const corrupt = readFileSync(foreignArchive);
      corrupt[0] ^= 1;
      writeFileSync(foreignArchive, corrupt);
      await expect(generateNativeBootstrap(manifest, directory)).rejects.toThrow(
        'Native archive checksum mismatch'
      );
    });
  });

  it.each(['5.0.0', '5.0.0-alpha.1'])(
    'install.sh downloads only from the public release host for %s',
    async (version) => {
      await withSandbox(async (sandbox) => {
        const fixture = await createFixture(sandbox, { version });
        const script = await generateNativeBootstrap(
          fixture.manifest,
          path.dirname(fixture.archive)
        );
        const run = await runBootstrap(sandbox, script, fixture, ['--no-skill']);
        expect(run.result.status).toBe(0);
        const urls = readFileSync(run.curlLog, 'utf8').trim().split('\n');
        expect(urls.map((url) => new URL(url).hostname)).toEqual(Array(4).fill('github.com'));
        expect(urls).toEqual([
          `https://github.com/tmt-ninja/tmt/releases/download/v${version}/dist-manifest.json`,
          `https://github.com/tmt-ninja/tmt/releases/download/v${version}/${path.basename(fixture.archive)}`,
          `https://github.com/tmt-ninja/tmt/releases/download/v${version}/tmt-release-record.json`,
          `https://github.com/tmt-ninja/tmt/releases/download/v${version}/tmt-release-record.json.sig`,
        ]);
        expectCleanStage(run.stage);
      });
    }
  );

  it('generates a release-specific script from verified cargo-dist artifacts', async () => {
    await withSandbox(async (sandbox) => {
      const fixture = await createFixture(sandbox);
      const script = await generateNativeBootstrap(fixture.manifest, path.dirname(fixture.archive));
      expect(script).toContain(fixture.version);
      expect(script).toContain(fixture.target);
      expect(script).toContain(path.basename(fixture.archive));
      expect(script).toContain(
        createHash('sha256').update(readFileSync(fixture.archive)).digest('hex')
      );
      expect(script).toContain('https://github.com/tmt-ninja/tmt/releases/download/');
      expect(script).not.toContain('endpointOverride');
    });
  });

  // The release runs `shellcheck --shell sh` on the generated installer and stops the CLI
  // cut on any finding (native-release-prepare.yml). Hosted Linux runners ship ShellCheck, so
  // its absence there is a failure; elsewhere the lint is skipped when the tool is missing.
  const shellcheck = (process.env.PATH ?? '')
    .split(path.delimiter)
    .filter((directory) => path.isAbsolute(directory))
    .map((directory) => path.join(directory, 'shellcheck'))
    .find((candidate) => existsSync(candidate));
  const shellcheckRequired = Boolean(process.env.CI) && process.platform === 'linux';
  it.skipIf(!shellcheck && !shellcheckRequired)(
    'generates an installer the release ShellCheck gate accepts',
    async () => {
      expect(shellcheck, 'ShellCheck must be installed on hosted Linux runners').toBeTruthy();
      await withSandbox(async (sandbox) => {
        const fixture = await createFixture(sandbox);
        const script = await generateNativeBootstrap(
          fixture.manifest,
          path.dirname(fixture.archive)
        );
        const installer = path.join(sandbox.root, 'tmt-installer.sh');
        writeFileSync(installer, script, { mode: 0o600 });
        const result = await runCli(
          { ...sandbox, cli: { executable: shellcheck!, args: ['--shell', 'sh'] } },
          [installer]
        );
        expect(result.stdout + result.stderr).toBe('');
        expect(result.status).toBe(0);
      });
    }
  );

  it(
    'publishes through __native-install, handles spaces and pinning, and skips skills on request',
    { timeout: 20_000 },
    async () => {
      await withSandbox(async (sandbox) => {
        const fixture = await createFixture(sandbox);
        const script = await generateNativeBootstrap(
          fixture.manifest,
          path.dirname(fixture.archive)
        );
        const prefix = path.join(sandbox.root, 'native prefix with spaces');
        mkdirSync(path.join(prefix, 'bin'), { recursive: true });
        writeFileSync(path.join(prefix, 'bin', 'npm-owned'), 'preserve me\n');
        // Only system directories: no other tmt, as on a fresh machine.
        const run = await runBootstrap(sandbox, script, fixture, ['--pin', '--no-skill'], {
          prefix,
          systemPath: '/usr/bin:/bin',
        });

        expect(run.result.status).toBe(0);
        expect(run.result.stderr).toBe('');
        expect(run.result.stdout.split('\n')).toContain(
          `✓ Installed tmt ${fixture.version} at ${prefix}/bin/tmt`
        );
        expect(run.result.stdout).toContain(`${prefix}/bin is not in PATH yet.`);
        expect(run.result.stdout).not.toContain('another installation');
        expect(run.log).toContain('command=__native-install');
        expect(run.log).toContain(`arg=${prefix}`);
        expect(run.log).toContain('arg=--pin\n');
        expect(run.log).toContain('arg=--channel\narg=alpha\n');
        expect(run.log).not.toContain('command=install');
        const curlArgs = readFileSync(`${run.curlLog}.args`, 'utf8');
        expect(curlArgs).toMatch(/^--disable\n/);
        expect(curlArgs).toContain('--proto\n=https\n--proto-redir\n=https\n');
        expect(curlArgs).toContain('--max-redirs\n3\n');
        expect(curlArgs).toContain('--max-time\n60\n');
        expect(curlArgs).not.toContain('--insecure');
        expect(readFileSync(path.join(prefix, 'bin', 'npm-owned'), 'utf8')).toBe('preserve me\n');
        expect(existsSync(path.join(prefix, 'bin', 'tmt'))).toBe(true);
        expectCleanStage(run.stage);
      });
    }
  );

  it(
    'runs skills through the absolute published command and preserves partial success',
    { timeout: 20_000 },
    async () => {
      await withSandbox(async (sandbox) => {
        const fixture = await createFixture(sandbox);
        const script = await generateNativeBootstrap(
          fixture.manifest,
          path.dirname(fixture.archive)
        );
        const run = await runBootstrap(sandbox, script, fixture, [], { skillFailure: true });

        expect(run.result.status).toBe(1);
        expect(run.result.stderr).toContain('native binary is installed, but skill setup failed');
        expect(run.log).toContain('command=__native-install');
        expect(run.log).toContain('command=install');
        expect(existsSync(path.join(run.prefix, 'bin', 'tmt'))).toBe(true);
        expect(existsSync(sandbox.database)).toBe(false);
        expectCleanStage(run.stage);
      });
    }
  );

  it.each(['manifest', 'archive'] as const)(
    'does not execute an unverified %s',
    async (corrupt) => {
      await withSandbox(async (sandbox) => {
        const fixture = await createFixture(sandbox);
        const script = await generateNativeBootstrap(
          fixture.manifest,
          path.dirname(fixture.archive)
        );
        const run = await runBootstrap(sandbox, script, fixture, [], {
          corrupt,
          endpointOverride: 'https://evil.example.invalid/replacement',
        });

        expect(run.result.status).toBe(1);
        expect(run.result.stderr).toContain('Downloaded asset SHA-256 mismatch.');
        expect(run.log).toBe('');
        expect(existsSync(path.join(run.prefix, 'bin', 'tmt'))).toBe(false);
        const urls = readFileSync(run.curlLog, 'utf8').trim().split('\n');
        const base = `https://github.com/tmt-ninja/tmt/releases/download/v${fixture.version}`;
        expect(urls).toEqual([
          `${base}/dist-manifest.json`,
          ...(corrupt === 'archive' ? [`${base}/${path.basename(fixture.archive)}`] : []),
        ]);
        expectCleanStage(run.stage);
      });
    }
  );

  it(
    'continues into guided setup only on a terminal, otherwise installs skills',
    { timeout: 30_000 },
    async () => {
      await withSandbox(async (sandbox) => {
        const fixture = await createFixture(sandbox);
        const script = await generateNativeBootstrap(
          fixture.manifest,
          path.dirname(fixture.archive)
        );
        const piped = await runBootstrap(sandbox, script, fixture);
        expect(piped.result.status, piped.result.stderr).toBe(0);
        expect(piped.log).toContain('command=install');
        expect(piped.log).not.toContain('command=setup');
        expect(piped.result.stdout).toContain('Run tmt setup to connect your agents.');

        const optedOut = await runBootstrap(sandbox, script, fixture, ['--no-setup'], {
          terminal: true,
        });
        expect(optedOut.result.status, optedOut.result.stdout).toBe(0);
        expect(optedOut.log).not.toContain('command=setup');

        const guided = await runBootstrap(sandbox, script, fixture, [], {
          terminal: true,
          pipeScript: true,
        });
        expect(guided.result.status, guided.result.stdout).toBe(0);
        const setupLog = guided.log.slice(guided.log.lastIndexOf('command=setup'));
        expect(setupLog).toContain('command=setup');
        // The approval is read from the terminal, and the new tmt is on PATH.
        expect(setupLog).toContain('stdin=terminal');
        expect(setupLog).toContain(`path=${path.join(guided.prefix, 'bin', 'tmt')}`);
        // The log accumulates across runs: guided setup added no skill install.
        const installs = (log: string) => log.split('command=install').length - 1;
        expect(installs(guided.log)).toBe(installs(optedOut.log));
      });
    }
  );

  it('refuses to install a release that has no signed record to download', async () => {
    await withSandbox(async (sandbox) => {
      const fixture = await createFixture(sandbox);
      const script = await generateNativeBootstrap(fixture.manifest, path.dirname(fixture.archive));
      const run = await runBootstrap(sandbox, script, fixture, [], { noRecord: true });
      expect(run.result.status).toBe(1);
      expect(run.result.stderr).toContain('no signed release record to download');
      expect(run.log, 'the downloaded executable must not run').toBe('');
      expect(existsSync(path.join(run.prefix, 'bin', 'tmt'))).toBe(false);
      const base = `https://github.com/tmt-ninja/tmt/releases/download/v${fixture.version}`;
      expect(readFileSync(run.curlLog, 'utf8').trim().split('\n')).toEqual([
        `${base}/dist-manifest.json`,
        `${base}/${path.basename(fixture.archive)}`,
        `${base}/tmt-release-record.json`,
      ]);
      expectCleanStage(run.stage);
    });
  });

  it('propagates a curl failure without invoking the downloaded executable', async () => {
    await withSandbox(async (sandbox) => {
      const fixture = await createFixture(sandbox);
      const script = await generateNativeBootstrap(fixture.manifest, path.dirname(fixture.archive));
      const run = await runBootstrap(sandbox, script, fixture, [], { curlFailure: true });

      expect(run.result.status).toBe(56);
      expect(run.log).toBe('');
      expect(existsSync(path.join(run.prefix, 'bin', 'tmt'))).toBe(false);
      expect(readFileSync(run.curlLog, 'utf8').trim()).toBe(
        `https://github.com/tmt-ninja/tmt/releases/download/v${fixture.version}/dist-manifest.json`
      );
      expectCleanStage(run.stage);
    });
  });

  it('rejects a short body and cleans a terminated partial download before publication', async () => {
    await withSandbox(async (sandbox) => {
      const fixture = await createFixture(sandbox);
      const script = await generateNativeBootstrap(fixture.manifest, path.dirname(fixture.archive));
      const short = await runBootstrap(sandbox, script, fixture, [], { shortDownload: true });
      expect(short.result.status).toBe(1);
      expect(short.result.stderr).toContain('Downloaded asset size mismatch.');
      expect(short.log).toBe('');
      expectCleanStage(short.stage);
      const interrupted = await runBootstrap(sandbox, script, fixture, [], { interrupted: true });
      expect(interrupted.result.status).toBe(143);
      expect(interrupted.log).toBe('');
      expect(existsSync(path.join(interrupted.prefix, 'bin/tmt'))).toBe(false);
      expectCleanStage(interrupted.stage);
    });
  });

  it('rejects invalid options and unsupported hosts before downloading', async () => {
    await withSandbox(async (sandbox) => {
      const fixture = await createFixture(sandbox);
      const script = await generateNativeBootstrap(fixture.manifest, path.dirname(fixture.archive));
      const invalid = await runBootstrap(sandbox, script, fixture, ['--unexpected']);
      expect(invalid.result.status).toBe(1);
      expect(invalid.result.stderr).toContain('Unknown installer option');
      expect(invalid.log).toBe('');
      expect(existsSync(invalid.curlLog)).toBe(false);

      const unsupported = await runBootstrap(sandbox, script, fixture, [], {
        unsupportedPlatform: true,
      });
      expect(unsupported.result.status).toBe(1);
      expect(unsupported.result.stderr).toContain('no verified artifact for Plan9:Plan9');
      expect(unsupported.log).toBe('');
      expect(existsSync(unsupported.curlLog)).toBe(false);
    });
  });

  it('does not install when the piped script is truncated at its final invocation', async () => {
    await withSandbox(async (sandbox) => {
      const fixture = await createFixture(sandbox);
      const script = await generateNativeBootstrap(fixture.manifest, path.dirname(fixture.archive));
      const invocation = script.lastIndexOf('main "$@"');
      expect(invocation).toBeGreaterThan(0);
      const run = await runBootstrap(sandbox, script.slice(0, invocation + 4), fixture);
      expect(run.result.status).toBe(2);
      expect(run.result.stderr).toMatch(/syntax error|Syntax error/);
      expect(run.log).toBe('');
      expect(existsSync(run.curlLog)).toBe(false);
      expect(existsSync(run.prefix)).toBe(false);
    });
  });

  it('rejects duplicate targets and unsafe versions during generation', async () => {
    await withSandbox(async (sandbox) => {
      const first = await createFixture(sandbox);
      const second = await createFixture(sandbox, { version: '5.0.0-alpha.2' });
      const duplicate = JSON.parse(readFileSync(first.manifest, 'utf8')) as {
        artifacts: Record<string, unknown>;
        releases: Array<Record<string, unknown>>;
      };
      const secondManifest = JSON.parse(readFileSync(second.manifest, 'utf8')) as typeof duplicate;
      Object.assign(duplicate.artifacts, secondManifest.artifacts);
      duplicate.releases.push(...secondManifest.releases);
      writeFileSync(first.manifest, JSON.stringify(duplicate));
      await expect(
        generateNativeBootstrap(first.manifest, path.dirname(first.archive))
      ).rejects.toThrow('Duplicate bootstrap target');

      const unsafe = JSON.parse(readFileSync(first.manifest, 'utf8')) as typeof duplicate;
      const name = path.basename(first.archive);
      unsafe.artifacts = { [name]: unsafe.artifacts[name] };
      unsafe.releases = [
        { app_name: 'tmt-cli', app_version: '5.0.0;echo-pwned', artifacts: [name] },
      ];
      writeFileSync(first.manifest, JSON.stringify(unsafe));
      await expect(
        generateNativeBootstrap(first.manifest, path.dirname(first.archive))
      ).rejects.toThrow('Unsafe or unsupported bootstrap version');
    });
  });
});

describe('bootstrap upgrade refusal context', () => {
  type Options = { cwd: string; env: NodeJS.ProcessEnv; timeoutMs: number };
  type Run = (executable: string, args: string[], options: Options) => string;
  const commandOptions: Options = {
    cwd: '/private/fixture',
    env: { HOME: '/private/fixture' },
    timeoutMs: 30000,
  };
  const executable = '/private/fixture with spaces/bin/tmt';
  const load = async () =>
    (await import(
      pathToFileURL(path.join(repositoryRoot, 'scripts', 'native-bootstrap-proof.mjs')).href
    )) as {
      runBootstrapUpgrade: (executable: string, options: Options, runCommand?: Run) => string;
    };
  it('preserves success and passes the exact command and bound once', async () => {
    const { runBootstrapUpgrade } = await load();
    const calls: unknown[] = [];
    const output = '{"skippedPinned":true}\n';
    expect(
      runBootstrapUpgrade(executable, commandOptions, (file, args, options) => {
        calls.push({ file, args, options });
        return output;
      })
    ).toBe(output);
    expect(calls).toEqual([
      { file: executable, args: ['upgrade', '--json'], options: commandOptions },
    ]);
  });
  it('names a timed-out pinned upgrade without guessing the cause', async () => {
    const { runBootstrapUpgrade } = await load();
    const original = Object.assign(new Error('spawnSync tmt ETIMEDOUT'), { code: 'ETIMEDOUT' });
    let calls = 0;
    try {
      runBootstrapUpgrade(executable, commandOptions, () => {
        calls++;
        throw original;
      });
      throw Error('Expected timeout refusal');
    } catch (error) {
      expect((error as Error).message).toBe(
        `pinned upgrade did not finish within 30000 ms; it must not need the network (${executable} upgrade --json)`
      );
      expect((error as Error).cause).toBe(original);
    }
    expect(calls).toBe(1);
  });
  it.each(['EACCES', 'ENOENT', 'other'])(
    'preserves %s failures without relabeling them as pinned upgrade timeouts',
    async (code) => {
      const { runBootstrapUpgrade } = await load();
      const original = Object.assign(new Error('original failure'), { code });
      let caught;
      try {
        runBootstrapUpgrade(executable, commandOptions, () => {
          throw original;
        });
      } catch (error) {
        caught = error;
      }
      expect(caught).toBe(original);
    }
  );
  it('adds context to the real packed-command timeout of an isolated fake executable', async () => {
    const { runBootstrapUpgrade } = await load();
    const root = mkdtempSync(path.join(tmpdir(), 'tmt-bootstrap-timeout-'));
    try {
      const fake = path.join(root, 'fake tmt');
      writeExecutable(fake, `#!${process.execPath}\nsetTimeout(()=>{},10000);\n`, 0o700);
      expect(() =>
        runBootstrapUpgrade(fake, { cwd: root, env: { HOME: root }, timeoutMs: 30 })
      ).toThrow(
        `pinned upgrade did not finish within 30 ms; it must not need the network (${fake} upgrade --json)`
      );
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  });
});
