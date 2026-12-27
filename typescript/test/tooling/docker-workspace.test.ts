import {
  readFileSync,
  mkdtempSync,
  mkdirSync,
  writeFileSync,
  rmSync,
  chmodSync,
  existsSync,
  statSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { expect, it } from 'vite-plus/test';
import ts from 'typescript';
import { imports } from '../support/source-imports.js';

const { runPackedCommand } = await import(
  new URL('../../scripts/packed-command.mjs', import.meta.url).href
);

const root = fileURLToPath(new URL('../../../', import.meta.url));
type Copy = { sources: string[]; target: string; workdir: string };

// Share repository-context COPY parsing and destination resolution across guards.
// --from inputs belong to another stage/image, not the repository build context.
function copyInstruction(line: string, workdir: string): Copy | undefined {
  if (!/^COPY\s/i.test(line) || /--from(?:=|\s)/.test(line)) return;
  const argumentsText = line.replace(/^COPY\s+(?:--\S+\s+)*/i, '');
  const args: string[] = argumentsText.startsWith('[')
    ? JSON.parse(argumentsText)
    : argumentsText.split(/\s+/);
  const target = args.pop()!;
  return {
    sources: args.map((source) => path.posix.normalize(source).replace(/\/$/, '')),
    target,
    workdir,
  };
}

function instructions(text: string): string[] {
  return text
    .replace(/\\\r?\n\s*/g, ' ')
    .split(/\r?\n/)
    .map((line) => line.trim());
}

function copyLocations(copies: Copy[], input: string): string[] {
  return copies.flatMap(({ sources, target, workdir }) =>
    sources.flatMap((source) => {
      if (input === source) {
        return [
          path.posix.resolve(
            workdir,
            target,
            target.endsWith('/') || sources.length > 1 ? path.posix.basename(input) : ''
          ),
        ];
      }
      const prefix = source === '.' ? '' : `${source}/`;
      return input.startsWith(prefix)
        ? [path.posix.resolve(workdir, target, input.slice(prefix.length))]
        : [];
    })
  );
}

function dockerStages(text: string): { name: string; copies: Copy[] }[] {
  const stages: { name: string; copies: Copy[]; workdir: string }[] = [];
  for (const line of instructions(text)) {
    const from = line.match(/^FROM\s+(?:--\S+\s+)*(\S+)(?:\s+AS\s+(\S+))?$/i);
    if (from) {
      const parent = stages.find(({ name }) => name === from[1]);
      stages.push({
        name: from[2] ?? String(stages.length),
        copies: [...(parent?.copies ?? [])],
        workdir: parent?.workdir ?? '/',
      });
      continue;
    }
    const stage = stages.at(-1);
    if (!stage) continue;
    const workdir = line.match(/^WORKDIR\s+(\S+)$/i);
    if (workdir) stage.workdir = path.posix.resolve(stage.workdir, workdir[1]);
    const copy = copyInstruction(line, stage.workdir);
    if (copy) stage.copies.push(copy);
  }
  return stages;
}

// Static imports/re-exports and literal repository URL inputs only; dynamic imports are out of scope.
function scriptInputs(text: string): { value: string; module: boolean }[] {
  const inputs: { value: string; module: boolean }[] = [];
  const source = ts.createSourceFile('module.mjs', text, ts.ScriptTarget.Latest, true);
  const collect = (node: ts.Node): void => {
    if (
      (ts.isImportDeclaration(node) || ts.isExportDeclaration(node)) &&
      node.moduleSpecifier &&
      ts.isStringLiteralLike(node.moduleSpecifier) &&
      /^\.\.?\//.test(node.moduleSpecifier.text)
    ) {
      inputs.push({ value: node.moduleSpecifier.text, module: true });
    }
    if (
      ts.isNewExpression(node) &&
      ts.isIdentifier(node.expression) &&
      node.expression.text === 'URL' &&
      node.arguments?.length === 2 &&
      ts.isStringLiteralLike(node.arguments[0]) &&
      ts.isPropertyAccessExpression(node.arguments[1]) &&
      node.arguments[1].name.text === 'url' &&
      ts.isMetaProperty(node.arguments[1].expression) &&
      node.arguments[1].expression.keywordToken === ts.SyntaxKind.ImportKeyword &&
      node.arguments[1].expression.name.text === 'meta' &&
      !/^(?:[a-z][a-z0-9+.-]*:|\/)/i.test(node.arguments[0].text)
    ) {
      inputs.push({ value: node.arguments[0].text, module: false });
    }
    ts.forEachChild(node, collect);
  };
  collect(source);
  return inputs;
}

function missingScriptInputs(
  dockerfile: string,
  text: string,
  files: string[],
  read: (file: string) => string
): string[] {
  const repositoryFiles = new Set(files);
  const missing = new Set<string>();
  for (const stage of dockerStages(text)) {
    const pending = files
      .filter((file) => file.endsWith('.mjs'))
      .flatMap((file) => copyLocations(stage.copies, file).map((location) => ({ file, location })));
    const seen = new Set<string>();
    while (pending.length) {
      const { file, location } = pending.pop()!;
      const key = `${file}:${location}`;
      if (seen.has(key)) continue;
      seen.add(key);
      for (const { value: input, module } of scriptInputs(read(file))) {
        const dependency = path.posix.normalize(path.posix.join(path.posix.dirname(file), input));
        // URL references to directories or generated binaries are not repository file inputs.
        if (!module && !repositoryFiles.has(dependency)) continue;
        const expected = path.posix.resolve(path.posix.dirname(location), input);
        if (
          !repositoryFiles.has(dependency) ||
          !copyLocations(stage.copies, dependency).includes(expected)
        ) {
          missing.add(
            `${dockerfile} [${stage.name}]: ${file} -> ${dependency} (expected ${expected})`
          );
        }
        if (module && repositoryFiles.has(dependency) && /\.[cm]?js$/.test(dependency))
          pending.push({ file: dependency, location: expected });
      }
    }
  }
  return [...missing].sort();
}

it('supplies Go Pages sources to the archive build without the retired workspace', () => {
  const file = readFileSync(path.join(root, 'typescript/test/native/artifact.Dockerfile'), 'utf8');
  const build = file.split('FROM node-tooling AS verification')[0];
  for (const input of [
    'go/cmd/',
    'go/internal/',
    'go/scripts/build-colab.sh',
    'extensions/tmt-colab/skills/',
    'extensions/tmt-colab/guides/',
    'go/scripts/archive/',
    'typescript/scripts/bundled-license-policy.toml',
  ])
    expect(build).toContain('COPY ' + input + ' ');
  expect(file).not.toMatch(/COPY extensions\/tmt-colab\/rust|cargo fetch|rustup target/);
});
it('places the native caller fixture in the Docker E2E image', () => {
  const dockerfile = readFileSync(path.join(root, 'typescript/test/e2e/Dockerfile'), 'utf8');
  expect(dockerfile).toContain(
    'COPY --from=go-fixtures /go-fixtures/runtime-caller-fixture /opt/tmt-tests/codex'
  );
  expect(dockerfile).toContain(
    'COPY --from=go-fixtures /go-fixtures/runtime-caller-fixture /workspace/go/bin/fixtures/runtime-caller-fixture'
  );
});

const trackedFiles: string[] = runPackedCommand('git', ['ls-files', '-z'], {
  cwd: root,
  env: process.env,
})
  .split('\0')
  .filter(Boolean);
const dockerfiles = trackedFiles.filter((file) => /(?:^|\/|\.)Dockerfile$/.test(file));
const readSource = (file: string) => readFileSync(path.join(root, file), 'utf8');
it.each(dockerfiles)('preserves copied script import and file-read closure in %s', (file) => {
  expect(missingScriptInputs(file, readSource(file), trackedFiles, readSource)).toEqual([]);
});

it('packages Ops, Digest, Pages and Remote from Go with matching versions, notices and declarations', () => {
  const recipe = readSource('typescript/test/native/artifact.Dockerfile');
  const branch = recipe.split('      ops|digest|remote|page)')[1]?.split(';;')[0];
  expect(branch).toContain('export TMT_RELEASE_VERSION_STATE=/run/secrets/release-version-state');
  expect(branch).toContain(
    'release-declaration.mjs generate /workspace "$TMT_RELEASE_VERSION_STATE" "$PRODUCT"'
  );
  expect(branch).toContain(
    'JSON.parse(require("fs").readFileSync(process.env.TMT_RELEASE_VERSION_STATE, "utf8")).version'
  );
  expect(branch).toContain('go-dist-plan.py "--$PRODUCT" "tmt-$PRODUCT-v$version"');
  expect(branch).toContain(
    'go-native-artifact.sh "--$PRODUCT" "$TARGET_TRIPLE" "$version" target/distrib'
  );
  const builder = readSource('go/scripts/go-native-artifact.sh');
  for (const [product, pkg] of [
    ['remote', 'remotecmd'],
    ['page', 'colabcmd'],
    ['digest', 'digestcmd'],
    ['ops', 'ops'],
  ]) {
    expect(builder).toContain(`--${product}) product=${product}; package=${pkg};`);
  }
  expect(builder).toContain('test "$(cat "$repo/go/internal/$package/VERSION")" = "$version"');
  expect(branch).toContain('go-dist-manifest.py plan.json target/distrib');
  expect(branch).toContain(
    'cp "target/distrib/$TARGET_TRIPLE-notices.txt" rust/target/native-notices/THIRD-PARTY-NOTICES.txt'
  );
  expect(branch).toContain(
    'cp "$TMT_RELEASE_VERSION_STATE" target/distrib/release-version-state.json'
  );
  expect(branch).not.toContain('scripts/build-native-artifact.sh');
});

it('rejects missing artifact verifier imports and transitive URL file inputs', () => {
  const file = 'typescript/test/native/artifact.Dockerfile';
  const current = readSource(file);
  const broken = current.replace(
    /^COPY typescript\/(?:scripts\/migrated-state\.mjs|test\/e2e\/shard-weights\.json).*\n/gm,
    ''
  );
  expect(broken).not.toBe(current);
  const missing = missingScriptInputs(file, broken, trackedFiles, readSource);
  expect(missing).toContain(
    `${file} [verification]: typescript/scripts/verify-native-installation.mjs -> typescript/scripts/migrated-state.mjs (expected /verification/typescript/scripts/migrated-state.mjs)`
  );
  expect(missing).toContain(
    `${file} [verification]: typescript/scripts/e2e-shards.mjs -> typescript/test/e2e/shard-weights.json (expected /verification/typescript/test/e2e/shard-weights.json)`
  );
});

it('rejects removal of the compiled schema verifier import from the artifact image', () => {
  const file = 'typescript/test/native/artifact.Dockerfile';
  const current = readSource(file);
  const broken = current.replace(
    /^COPY typescript\/scripts\/native-application-schema\.mjs.*\n/m,
    ''
  );
  expect(broken).not.toBe(current);
  expect(missingScriptInputs(file, broken, trackedFiles, readSource)).toContain(
    `${file} [verification]: typescript/scripts/verify-native-artifact.mjs -> typescript/scripts/native-application-schema.mjs (expected /verification/typescript/scripts/native-application-schema.mjs)`
  );
});

it('checks transitive imports, cycles, URL reads and image destinations within each stage', () => {
  const sources: Record<string, string> = {
    'scripts/main.mjs': "import './nested/helper.mjs'; import 'node:fs'; // import './ignored.mjs'",
    'scripts/nested/helper.mjs': `export { value } from '../value.js';
      new URL('../../data/policy.json', import.meta.url);
      new URL('policy.json', import.meta.url);
      new URL('../../../rust/target/debug/tmt', import.meta.url);
      import('./optional.mjs');
      new URL('../../data/', import.meta.url);
      new URL('../../unrelated.json', other.url);`,
    'scripts/nested/policy.json': '{}',
    'scripts/value.js': "import './main.mjs'; export const value = 1;",
    'data/policy.json': '{}',
  };
  const check = (text: string) =>
    missingScriptInputs('fixture.Dockerfile', text, Object.keys(sources), (file) => sources[file]);
  const complete = String.raw`FROM node AS base
WORKDIR /workspace
COPY --chown=node:node \
["scripts/", "scripts/"]
COPY data/ data/
FROM base AS child
WORKDIR scripts
`;
  expect(check(complete)).toEqual([]);
  expect(check('FROM node\nWORKDIR /workspace\nCOPY . .')).toEqual([]);
  expect(check(complete.replace('COPY data/ data/', 'COPY data/ elsewhere/'))).toEqual([
    'fixture.Dockerfile [base]: scripts/nested/helper.mjs -> data/policy.json (expected /workspace/data/policy.json)',
    'fixture.Dockerfile [child]: scripts/nested/helper.mjs -> data/policy.json (expected /workspace/data/policy.json)',
  ]);
  expect(
    check(`FROM node AS first
WORKDIR /workspace
COPY scripts/ scripts/
FROM node AS second
WORKDIR /workspace
COPY data/ data/`)
  ).toEqual([
    'fixture.Dockerfile [first]: scripts/nested/helper.mjs -> data/policy.json (expected /workspace/data/policy.json)',
  ]);
  expect(
    check(`FROM node
WORKDIR /workspace
COPY scripts/main.mjs scripts/nested/helper.mjs scripts/
COPY --from=other /data/policy.json data/policy.json`)
  ).toContain(
    'fixture.Dockerfile [0]: scripts/nested/helper.mjs -> scripts/value.js (expected /workspace/scripts/value.js)'
  );
});

// The artifact build embeds the prepared static input. The E2E image copies the
// whole repository.
it('preserves prepared browser CSS in the artifact build stage', () => {
  const input = 'design/browser-ui/generated/static.css';
  const expected = `/workspace/${input}`;
  const text = readSource('typescript/test/native/artifact.Dockerfile');
  const locations = (source: string) => {
    const stage = dockerStages(source).find((stage) => stage.name === 'build');
    return stage ? copyLocations(stage.copies, input) : [];
  };
  expect(locations(text)).toContain(expected);
  const stripped = text
    .split('\n')
    .filter((line) => !line.startsWith(`COPY ${input} `))
    .join('\n');
  expect(locations(stripped)).not.toContain(expected);
  const misplaced = text.replace(
    new RegExp(`COPY ${input} [^\n]+`),
    `COPY ${input} /wrong/static.css`
  );
  expect(locations(misplaced)).not.toContain(expected);
});

// A filtered root install still reads the registered leaf's manifest. Inspect
// only inputs available before that RUN, not later COPY or another stage.
function missingBrowserManifest(text: string): string[] {
  const failures: string[] = [];
  const input = 'design/browser-ui/package.json';
  let prefix = '';
  for (const line of instructions(text)) {
    if (/^RUN .*pnpm --filter tmt install|^RUN scripts\/build-native-artifact\.sh/.test(line)) {
      const stage = dockerStages(prefix).at(-1)!;
      const workspace = copyLocations(stage.copies, 'typescript/pnpm-workspace.yaml');
      expect(workspace.length, 'workspace input for filtered root install').toBeGreaterThan(0);
      for (const location of workspace) {
        const expected = path.posix.resolve(path.posix.dirname(location), '../', input);
        if (!copyLocations(stage.copies, input).includes(expected))
          failures.push(`${stage.name}: ${expected}`);
      }
    }
    prefix += `${line}\n`;
  }
  return failures;
}

it('copies the new workspace manifest before filtered root installs and artifact preparation', () => {
  const files = dockerfiles.filter((file) => /pnpm --filter tmt install/.test(readSource(file)));
  expect(files.sort()).toEqual([
    'typescript/test/e2e/Dockerfile',
    'typescript/test/native/artifact.Dockerfile',
  ]);
  for (const file of files) {
    const text = readSource(file);
    expect(missingBrowserManifest(text), file).toEqual([]);
    const absent = text.replace(/^COPY .*design\/browser-ui\/package\.json.*\n/gm, '');
    expect(missingBrowserManifest(absent).length, file).toBeGreaterThan(0);
    const misplaced = text.replace(
      /^(COPY .*design\/browser-ui\/package\.json) \S+$/gm,
      '$1 /wrong/package.json'
    );
    expect(missingBrowserManifest(misplaced).length, file).toBeGreaterThan(0);
  }
});

it('refuses late and cross-stage workspace manifest copies', () => {
  const prefix = `FROM node AS base
WORKDIR /workspace
COPY typescript/pnpm-workspace.yaml typescript/
`;
  const copy = 'COPY design/browser-ui/package.json design/browser-ui/package.json\n';
  const install = 'RUN cd typescript && pnpm --filter tmt install --frozen-lockfile\n';
  expect(missingBrowserManifest(prefix + copy + install)).toEqual([]);
  expect(missingBrowserManifest(prefix + install + copy)).toEqual([
    'base: /workspace/design/browser-ui/package.json',
  ]);
  expect(
    missingBrowserManifest(
      prefix +
        copy +
        'FROM node AS other\nWORKDIR /workspace\nCOPY typescript/pnpm-workspace.yaml typescript/\n' +
        install
    )
  ).toEqual(['other: /workspace/design/browser-ui/package.json']);
});

it('keeps adapter selection after the shared native RUN and omits only the unused test compile', () => {
  const text = readFileSync(path.join(root, 'typescript/test/e2e/Dockerfile'), 'utf8');
  const lines = instructions(text);
  const start = lines.findIndex((line) => line.endsWith(' AS go-fixtures'));
  expect(start).toBeGreaterThan(0);
  const native = lines.slice(
    start,
    lines.findIndex((line, index) => index > start && /^FROM\s/i.test(line))
  );
  const runs = native.filter((line) => /^RUN /i.test(line));
  expect(runs).toHaveLength(2);
  expect(runs[0]).not.toContain('TMT_E2E_ADAPTER_TESTS');
  expect(runs[0]).not.toContain('cargo test');
  expect(runs[0]).toContain('./test/fixtures/tmux-probe');
  expect(text).toContain(
    'COPY --from=go-fixtures /go-fixtures/tmux-probe /opt/tmt-tests/tmux-probe'
  );
  expect(runs[0]).not.toContain('tmt-remote');
  expect(text).toContain(
    'CGO_ENABLED=0 go build -trimpath -tags nativecompat -o /go-cli/ ./cmd/tmt-ops ./cmd/tmt-remote'
  );
  expect(text).toContain('COPY --from=go-cli /go-cli/tmt-remote /workspace/go/bin/tmt-remote');
  const arg = 'ARG TMT_E2E_ADAPTER_TESTS=1';
  expect(native.indexOf(arg)).toBeGreaterThan(native.indexOf(runs[0]));
  expect(native[native.indexOf(arg) + 1]).toBe(runs[1]);
  expect(text).toContain(
    'COPY --from=go-fixtures /go-fixtures/adapter-tests /opt/tmt-tests/adapter-tests'
  );
  const defaultFlag = /^ARG TMT_E2E_ADAPTER_TESTS=(\S+)$/m.exec(text)![1];
  for (const flag of [undefined, '1', '0', 'compile failure']) {
    const directory = mkdtempSync(path.join(tmpdir(), 'tmt-e2e-adapter-build-'));
    try {
      const bin = path.join(directory, 'bin');
      const artifacts = path.join(directory, 'artifacts');
      mkdirSync(bin);
      mkdirSync(artifacts);
      const compiler = path.join(bin, 'go');
      writeFileSync(
        compiler,
        `#!/usr/bin/env node
const fs = require('node:fs');
const args = process.argv.slice(2);
fs.appendFileSync('calls.jsonl', JSON.stringify(args) + '\\n');
if (process.env.COMPILE_FAILURE === '1') process.exit(23);
fs.writeFileSync(args[args.indexOf('-o')+1], 'test-owned executable', {mode:0o755});
`
      );
      chmodSync(compiler, 0o755);
      const result = spawnSync(
        'sh',
        ['-c', runs[1].slice(4).replaceAll('/go-fixtures', '"$ARTIFACTS"')],
        {
          cwd: directory,
          encoding: 'utf8',
          timeout: 10_000,
          env: {
            ...process.env,
            PATH: `${bin}${path.delimiter}${process.env.PATH ?? ''}`,
            ARTIFACTS: artifacts,
            TMT_E2E_ADAPTER_TESTS: flag === 'compile failure' ? '1' : (flag ?? defaultFlag),
            COMPILE_FAILURE: flag === 'compile failure' ? '1' : '0',
          },
        }
      );
      expect(result.error).toBeUndefined();
      expect(result.signal).toBeNull();
      expect(result.status, `${flag ?? 'default'}: ${result.stderr}`).toBe(
        flag === 'compile failure' ? 23 : 0
      );
      const calls = existsSync(path.join(directory, 'calls.jsonl'))
        ? readFileSync(path.join(directory, 'calls.jsonl'), 'utf8')
            .trim()
            .split('\n')
            .map((line) => JSON.parse(line))
        : [];
      expect(calls).toEqual(
        flag === '0'
          ? []
          : [
              [
                'test',
                '-c',
                '-tags',
                'nativecompat,pinnedprocps',
                '-o',
                path.join(artifacts, 'adapter-tests'),
                './internal/adapters/runtime',
              ],
            ]
      );
      const artifact = path.join(artifacts, 'adapter-tests');
      if (flag === 'compile failure') expect(existsSync(artifact)).toBe(false);
      else if (flag === '0') {
        expect(result.stdout).toContain(
          'Skipping Go adapter test compile (TMT_E2E_ADAPTER_TESTS=0)'
        );
        expect(statSync(artifact).size).toBe(0);
        expect(statSync(artifact).mode & 0o111).toBe(0);
      } else {
        expect(readFileSync(artifact, 'utf8')).toBe('test-owned executable');
        expect(statSync(artifact).mode & 0o111).not.toBe(0);
      }
    } finally {
      rmSync(directory, { recursive: true, force: true });
    }
  }
});

it('keeps the host E2E bootstrap independent of installed packages', () => {
  const read = (file: string) => readFileSync(path.join(root, file), 'utf8');
  expect(
    imports('typescript/scripts/run-e2e.mjs', read('typescript/scripts/run-e2e.mjs')).filter(
      (module) => !module.startsWith('node:')
    )
  ).toEqual([]);
  expect(read('.dockerignore').split('\n')).toContain('**/node_modules');
  const image = read('typescript/test/e2e/Dockerfile');
  expect(image).toContain('RUN corepack prepare pnpm@10.33.0 --activate');
  expect(image).toContain('RUN cd typescript && pnpm --filter tmt install --frozen-lockfile');
});
