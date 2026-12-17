import {
  linkSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'node:fs';
import { writeExecutable } from '../support/executable-fixture.mjs';
import os from 'node:os';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import { afterAll, afterEach, beforeAll, describe, expect, it } from 'vite-plus/test';

const roots: string[] = [];
function tool(directory: string, name: string, source: string) {
  const target = path.join(directory, name);
  writeExecutable(target, `#!/bin/sh\nset -eu\n${source}\n`, 0o700);
}

// Only closed, immutable executable inputs are shared. Every case still owns its
// mutable repository and output tree; writeExecutable overrides replace its link.
let templates: string;
beforeAll(() => {
  templates = realpathSync(mkdtempSync(path.join(os.tmpdir(), 'tmt-native-stdout-templates-')));
  writeExecutable(
    path.join(templates, 'build-native-artifact.sh'),
    readFileSync(path.resolve('../scripts/build-native-artifact.sh')),
    statSync(path.resolve('../scripts/build-native-artifact.sh')).mode & 0o777
  );
});
afterAll(() => {
  if (templates) rmSync(templates, { recursive: true, force: true });
});

afterEach(() => {
  for (const root of roots.splice(0)) rmSync(root, { recursive: true, force: true });
});

function artifactFixture(product: string, omitted = '') {
  const root = realpathSync(mkdtempSync(path.join(os.tmpdir(), 'tmt-native-stdout-&|"\\-')));
  roots.push(root);
  const bin = path.join(root, 'bin');
  mkdirSync(bin);
  mkdirSync(path.join(root, 'scripts'));
  mkdirSync(path.join(root, 'rust'));
  mkdirSync(path.join(root, 'typescript'));
  const script = path.join(root, 'scripts/build-native-artifact.sh');
  linkSync(path.join(templates, 'build-native-artifact.sh'), script);
  tool(
    bin,
    'corepack',
    `if [ '${product}' = colab ]; then
 test "$1" = pnpm@10.33.0
 if [ "$2" = install ]; then test "$3" = --frozen-lockfile; test "$4" = --ignore-scripts; exit 0; fi
 test "$2" = --filter; test "$4" = --fail-if-no-match
 test "$3" = @tmt/colab-app
 test "$5" = build
 app=../extensions/tmt-colab/typescript/app/dist
 notice='SPA license notice'
else exit 97; fi
mkdir -p "$app/assets"
printf 'index app\\n' > "$app/index.html"
printf '%s\\n' "$notice" > "$app/THIRD-PARTY-NOTICES.txt"
if [ '${omitted}' = index ]; then rm "$app/index.html"; fi
if [ '${omitted}' = notices ]; then : > "$app/THIRD-PARTY-NOTICES.txt"; fi
if [ '${omitted}' = build ]; then exit 9; fi
printf 'vite diagnostics\\n'`
  );
  return { root, bin, script };
}

describe('native artifact stdout', () => {
  it.each(
    ['--notices-only', '--rust-notices-only'].flatMap((mode) => [
      [mode, 'ops', 'go/internal/ops', './cmd/tmt-ops'],
      [mode, 'colab', 'go/internal/colabcmd', './cmd/tmt-colab'],
      [mode, 'remote', 'go/internal/remotecmd', './cmd/tmt-remote'],
      [mode, 'digest', 'go/internal/digestcmd', './cmd/tmt-digest'],
      [mode, 'driver-herdr', 'go/cmd/tmt-driver-herdr', './cmd/tmt-driver-herdr'],
      [mode, 'cli', 'go', './cmd/tmt ./cmd/tmt-driver-herdr'],
    ])
  )(
    'uses the Go closure for %s %s and refuses missing module licenses',
    (mode, product, versionDir, commands) => {
      const { root, bin, script } = artifactFixture(product);
      mkdirSync(path.join(root, versionDir), { recursive: true });
      mkdirSync(path.join(root, 'go/scripts'));
      writeFileSync(path.join(root, versionDir, 'VERSION'), '0.1.0-dev\n');
      writeExecutable(
        path.join(root, 'go/scripts/go-native-artifact.sh'),
        readFileSync(path.resolve('../go/scripts/go-native-artifact.sh')),
        0o700
      );
      writeFileSync(path.join(bin, 'LICENSE'), 'Runtime license');
      mkdirSync(path.join(bin, 'module'));
      tool(bin, 'cargo', 'exit 96');
      tool(bin, 'dist', 'exit 97');
      tool(
        bin,
        'go',
        `case "$1" in
      env) test "$2" = GOROOT; echo "$FAKE_ROOT" ;;
      list) shift 6; test "$*" = '${commands}' || exit 99; echo example.org/module@v1.0.0 ;;
      mod) printf '  "Dir": "%s/module",\\n' "$FAKE_ROOT" ;;
      *) exit 98 ;;
    esac`
      );
      const run = () =>
        spawnSync(script, [mode, 'aarch64-apple-darwin', product], {
          encoding: 'utf8',
          env: { ...process.env, FAKE_ROOT: bin, PATH: `${bin}:${process.env.PATH}` },
        });
      const missing = run();
      expect(missing.status).not.toBe(0);
      expect(missing.stderr).toContain('ships no license file');
      writeFileSync(path.join(bin, 'module/LICENSE'), 'Module license');
      const result = run();
      expect(result.status, result.stderr).toBe(0);
      expect(result.stdout).toBe('');
      const notices = readFileSync(
        path.join(root, 'rust/target/native-notices/THIRD-PARTY-NOTICES.txt'),
        'utf8'
      );
      expect(notices).toContain('Runtime license');
      expect(notices).toContain('Module license');
      expect(notices.endsWith('SPA license notice\n')).toBe(
        product === 'colab' && mode === '--notices-only'
      );
    }
  );
  it.each(['index', 'notices', 'build'])(
    'refuses incomplete Colab frontend output (%s)',
    (omitted) => {
      const { script, bin, root } = artifactFixture('colab', omitted);
      mkdirSync(path.join(root, 'go/internal/colabcmd'), { recursive: true });
      writeFileSync(path.join(root, 'go/internal/colabcmd/VERSION'), '0.1.0-dev\n');
      mkdirSync(path.join(root, 'go/scripts'));
      tool(path.join(root, 'go/scripts'), 'go-native-artifact.sh', 'echo unexpected; exit 0');
      const result = spawnSync(script, ['--notices-only', 'aarch64-apple-darwin', 'colab'], {
        encoding: 'utf8',
        env: { ...process.env, PATH: `${bin}:${process.env.PATH}` },
      });
      expect(result.status).not.toBe(0);
      expect(result.stdout).toBe('');
    }
  );
  it('fails closed without the Go Colab version even if Cargo is installed', () => {
    const { script, bin } = artifactFixture('colab');
    tool(bin, 'cargo', 'echo unexpected; exit 0');
    const result = spawnSync(script, ['--rust-notices-only', 'aarch64-apple-darwin', 'colab'], {
      encoding: 'utf8',
      env: { ...process.env, PATH: `${bin}:${process.env.PATH}` },
    });
    expect(result.status).not.toBe(0);
    expect(result.stdout).toBe('');
  });
});

it('builds Colab before the CLI with the release tags and version flags', () => {
  const root = realpathSync(mkdtempSync(path.join(os.tmpdir(), 'colab fresh output ')));
  roots.push(root);
  const output = path.join(root, 'go/bin/tmt-colab');
  const app = path.join(root, 'app');
  mkdirSync(app);
  tool(
    app,
    'go',
    `test "$1" = build
    test "$CGO_ENABLED" = 0
    test "$2" = -trimpath
    test "$3" = -tags
    test "$4" = nativecompat
    test "$5" = -ldflags
    test "$6" = "-s -w -X github.com/tmt-ninja/tmt/go/internal/colabcmd.Version=1.0.0"
    shift 6
    test "$1" = -o
    test "$2" = "$EXPECTED_OUTPUT"
    printf 'built' > "$2"`
  );
  const result = spawnSync(
    'sh',
    [path.resolve('../go/scripts/build-colab.sh'), app, 'go/bin/tmt-colab', '1.0.0'],
    {
      cwd: root,
      env: {
        ...process.env,
        GOOS: 'linux',
        PATH: `${app}:${process.env.PATH}`,
        EXPECTED_OUTPUT: output,
      },
      encoding: 'utf8',
    }
  );
  expect(result.status, result.stderr).toBe(0);
  expect(readFileSync(output, 'utf8')).toBe('built');
});
