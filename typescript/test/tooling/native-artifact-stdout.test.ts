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

import { parseComponentMap } from '../../scripts/ci-scope.mjs';
import { writeDeclaration } from '../../scripts/release-declaration.mjs';

const roots: string[] = [];
/** Vendored license clarifications: crate, locked version, vendored file. */
const vendored = [['yrs', '0.28.0', 'LICENSE']] as const;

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
  tool(templates, 'rustup', `printf '1.97.0-aarch64-apple-darwin (default)\\n'`);
  tool(
    templates,
    'dist',
    `if [ "\${1:-}" = build ]; then printf '{"artifacts":{}}\\n'; else printf 'dist diagnostics\\n'; fi`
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
  for (const [crate, version] of vendored)
    mkdirSync(path.join(root, `rust/licenses/${crate}-${version}`), { recursive: true });
  for (const file of [
    'rust/about.toml',
    'rust/Cargo.lock',
    ...vendored.map(([crate, version, name]) => `rust/licenses/${crate}-${version}/${name}`),
  ]) {
    writeFileSync(path.join(root, file), readFileSync(path.resolve('..', file)));
  }
  const manifest =
    product === 'cli'
      ? 'crates/tmt-cli/Cargo.toml'
      : product === 'driver-herdr'
        ? '../drivers/herdr/rust/tmt-driver-herdr/Cargo.toml'
        : `../extensions/tmt-${product}/rust/tmt-${product}/Cargo.toml`;
  const manifestPath = path.resolve(root, 'rust', manifest);
  mkdirSync(path.dirname(manifestPath), { recursive: true });
  writeFileSync(manifestPath, '# Selected package fixture\n');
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
  linkSync(path.join(templates, 'rustup'), path.join(bin, 'rustup'));
  tool(
    bin,
    'cargo-about',
    `if [ "\${1:-}" = --version ]; then printf 'cargo-about 0.9.2\\n'; else
test "$2" = --manifest-path
if [ '${product}' = cli ] && [ "$3" = ../drivers/herdr/rust/tmt-driver-herdr/Cargo.toml ]; then :; else test "$3" = '${manifest}'; fi
test -f "$3"
test "$4" = --config
test "$5" = target/native-notices/about.toml
test -f "$5"
case "$*" in *'--locked --offline --fail'*) ;; *) exit 1 ;; esac
for argument do output=$argument; done
printf 'Rust license notice\\n' > "$output"
printf 'notice diagnostics\\n'
fi`
  );
  const driverManifest = path.join(root, 'drivers/herdr/rust/tmt-driver-herdr/Cargo.toml');
  mkdirSync(path.dirname(driverManifest), { recursive: true });
  writeFileSync(driverManifest, '# Companion package fixture\n');
  tool(
    bin,
    'cargo',
    `if [ '${product}' = colab ]; then test "$TMT_NATIVE_PRODUCT" = colab; test "$TMT_COLAB_APP_DIR" = '${root}/extensions/tmt-colab/typescript/app/dist'; test -s "$TMT_COLAB_APP_DIR/index.html"; fi
if [ "$1" = pkgid ]; then printf 'path+file:///fixture#tmt-${product}@0.1.0-alpha.2\\n'; else
test "$1 $2 $3 $4 $5 $6" = 'build --locked -p tmt-driver-herdr --bin tmt-driver-herdr'
mkdir -p target/aarch64-apple-darwin/dist
printf 'driver package bytes\\n' > target/aarch64-apple-darwin/dist/tmt-driver-herdr
chmod +x target/aarch64-apple-darwin/dist/tmt-driver-herdr
printf 'companion build diagnostics\\n'
fi`
  );
  linkSync(path.join(templates, 'dist'), path.join(bin, 'dist'));
  const snapshot = path.join(root, 'release-version-state.json');
  if (['ops', 'digest', 'remote', 'colab'].includes(product)) {
    mkdirSync(path.join(root, '.github'));
    const mapText = readFileSync(path.resolve('../.github/components.json'), 'utf8');
    writeFileSync(path.join(root, '.github/components.json'), mapText);
    const cut = 'a'.repeat(40);
    const state = {
      product,
      cut,
      hashes: {},
      declaration: {
        schema: 1,
        product,
        cut,
        cli: { tag: 'v5.0.0-alpha.277', version: '5.0.0-alpha.277', sha: 'b'.repeat(40) },
      },
    };
    writeFileSync(snapshot, JSON.stringify(state));
    writeDeclaration(root, state, parseComponentMap(mapText));
  }
  return {
    root,
    bin,
    script,
    releaseEnv: {
      TMT_RELEASE_VERSION_STATE: snapshot,
      TMT_RELEASE_TOOLING_ROOT: path.resolve('..'),
    },
  };
}

const cargoProducts = ['cli', 'driver-herdr', 'colab'];
describe('native artifact stdout', () => {
  for (const [product, pkg] of [
    ['ops', 'ops'],
    ['digest', 'digestcmd'],
    ['remote', 'remotecmd'],
  ] as const) {
    it.each(['--notices-only', '--rust-notices-only'])(
      'uses the Go ' + product + ' closure for %s and refuses missing module licenses',
      (mode) => {
        const { root, bin, script } = artifactFixture(product);
        mkdirSync(path.join(root, 'go/internal', pkg), { recursive: true });
        mkdirSync(path.join(root, 'go/scripts'));
        writeFileSync(path.join(root, 'go/internal', pkg, 'VERSION'), '0.1.0-dev\n');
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
      list) test "$7" = ./cmd/tmt-${product}; echo example.org/module@v1.0.0 ;;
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
      }
    );
  }
  it.each(cargoProducts)('reserves stdout and selects the %s notice manifest', (product) => {
    const { root, bin, script, releaseEnv } = artifactFixture(product);
    const result = spawnSync(script, ['aarch64-apple-darwin', product], {
      encoding: 'utf8',
      env: { ...process.env, ...releaseEnv, PATH: `${bin}:${process.env.PATH}` },
    });
    expect(result.status, result.stderr).toBe(0);
    expect(JSON.parse(result.stdout)).toEqual({ artifacts: {} });
    if (product === 'colab') expect(result.stderr).toContain('vite diagnostics');
    else expect(result.stderr).not.toContain('vite diagnostics');
    expect(result.stderr).toContain('notice diagnostics');
    expect(result.stderr).toContain('dist diagnostics');
    if (product === 'cli') {
      expect(result.stderr).toContain('companion build diagnostics');
      const companion = path.join(root, 'rust/target/native-companion/tmt-driver-herdr');
      expect(readFileSync(companion, 'utf8')).toBe('driver package bytes\n');
      expect(statSync(companion).mode & 0o111).not.toBe(0);
    } else expect(result.stderr).not.toContain('companion build diagnostics');
    expect(
      readFileSync(path.join(root, 'rust/target/native-notices/THIRD-PARTY-NOTICES.txt'), 'utf8')
    ).toBe(
      `Rust license notice\n${product === 'colab' ? 'SPA license notice\n' : product === 'cli' ? 'Rust license notice\n' : ''}`
    );
    const config = readFileSync(path.join(root, 'rust/target/native-notices/about.toml'), 'utf8');
    expect(config).toBe(
      vendored.reduce(
        (text, [crate, version, name]) =>
          text.replace(
            `"__TMT_${crate.toUpperCase()}_LICENSE__"`,
            JSON.stringify(path.join(root, `rust/licenses/${crate}-${version}/${name}`))
          ),
        readFileSync(path.join(root, 'rust/about.toml'), 'utf8')
      )
    );
    expect(config).not.toMatch(/"__TMT_[A-Z]+_LICENSE__"/);
  });
  it.each(cargoProducts)(
    'generates %s notices without building the companion or invoking cargo-dist',
    (product) => {
      const { bin, script } = artifactFixture(product);
      tool(bin, 'dist', 'exit 97');
      tool(bin, 'cargo', 'exit 96');
      const noticeOnly = spawnSync(script, ['--notices-only', 'aarch64-apple-darwin', product], {
        encoding: 'utf8',
        env: { ...process.env, PATH: `${bin}:${process.env.PATH}` },
      });
      expect(noticeOnly.status, noticeOnly.stderr).toBe(0);
      expect(noticeOnly.stdout).toBe('');
      expect(noticeOnly.stderr).not.toContain('companion build diagnostics');
    }
  );
  it.each(cargoProducts)(
    'generates Rust-only %s notices without Node, frontend builds or cargo-dist',
    (product) => {
      const { root, bin, script } = artifactFixture(product);
      tool(bin, 'corepack', 'exit 98');
      tool(bin, 'dist', 'exit 97');
      tool(bin, 'cargo', 'exit 96');
      const result = spawnSync(script, ['--rust-notices-only', 'aarch64-apple-darwin', product], {
        encoding: 'utf8',
        env: { ...process.env, PATH: `${bin}:${process.env.PATH}` },
      });
      expect(result.status, result.stderr).toBe(0);
      expect(result.stdout).toBe('');
      expect(
        readFileSync(path.join(root, 'rust/target/native-notices/THIRD-PARTY-NOTICES.txt'), 'utf8')
      ).toBe(`Rust license notice\n${product === 'cli' ? 'Rust license notice\n' : ''}`);
    }
  );
  it.each(
    vendored.flatMap(([crate, version, name]) =>
      cargoProducts.map((product) => [crate, version, name, product] as const)
    )
  )(
    'rejects a corrupted %s license before generating %s notices',
    (crate, version, name, product) => {
      const { root, bin, script } = artifactFixture(product);
      tool(
        bin,
        'cargo-about',
        `if [ "\${1:-}" = --version ]; then printf 'cargo-about 0.9.2\\n'; else exit 98; fi`
      );
      const license = path.join(root, `rust/licenses/${crate}-${version}/${name}`);
      writeFileSync(license, 'corrupted license');
      const corrupted = spawnSync(script, ['--notices-only', 'aarch64-apple-darwin', product], {
        encoding: 'utf8',
        env: { ...process.env, PATH: `${bin}:${process.env.PATH}` },
      });
      expect(corrupted.status).toBe(1);
      expect(corrupted.stderr).toContain(`Vendored ${crate} license checksum mismatch`);
    }
  );
  it.each(
    vendored.flatMap(([crate, version]) =>
      cargoProducts.map((product) => [crate, version, product] as const)
    )
  )('rejects %s version drift before generating %s notices', (crate, version, product) => {
    const { root, bin, script } = artifactFixture(product);
    tool(
      bin,
      'cargo-about',
      `if [ "\${1:-}" = --version ]; then printf 'cargo-about 0.9.2\\n'; else exit 98; fi`
    );
    const lock = path.join(root, 'rust/Cargo.lock');
    writeFileSync(
      lock,
      readFileSync(lock, 'utf8').replace(
        `name = "${crate}"\nversion = "${version}"`,
        `name = "${crate}"\nversion = "${version}-drift"`
      )
    );
    const upgraded = spawnSync(script, ['--notices-only', 'aarch64-apple-darwin', product], {
      encoding: 'utf8',
      env: { ...process.env, PATH: `${bin}:${process.env.PATH}` },
    });
    expect(upgraded.status).toBe(1);
    expect(upgraded.stderr).toContain(`Review ${crate} notice on version changes`);
  });
  it.each(['index', 'notices', 'build'])(
    'rejects Colab packaging with missing or failed %s frontend input',
    (omitted) => {
      const { bin, script } = artifactFixture('colab', omitted);
      const result = spawnSync(script, ['aarch64-apple-darwin', 'colab'], {
        encoding: 'utf8',
        env: { ...process.env, PATH: `${bin}:${process.env.PATH}` },
      });
      expect(result.status).toBe(omitted === 'build' ? 9 : 1);
      expect(result.stdout).toBe('');
      expect(result.stderr).not.toContain('notice diagnostics');
      expect(result.stderr).not.toContain('dist diagnostics');
    }
  );
  it('keeps another private fixture usable after a tool override', () => {
    const replaced = artifactFixture('cli');
    const independent = artifactFixture('cli');
    tool(replaced.bin, 'dist', 'exit 97');
    const invoke = (fixture: ReturnType<typeof artifactFixture>) =>
      spawnSync(fixture.script, ['aarch64-apple-darwin', 'cli'], {
        encoding: 'utf8',
        env: {
          ...process.env,
          ...fixture.releaseEnv,
          PATH: `${fixture.bin}:${process.env.PATH}`,
        },
      });
    const refused = invoke(replaced);
    expect(refused.status, refused.stderr).toBe(97);
    const accepted = invoke(independent);
    expect(accepted.status, accepted.stderr).toBe(0);
    expect(JSON.parse(accepted.stdout)).toEqual({ artifacts: {} });
    expect(accepted.stderr).toContain('notice diagnostics');
  });
});
