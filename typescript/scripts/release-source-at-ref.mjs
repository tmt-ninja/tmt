// Git owns the exact source ref; callers retain Cargo and component-map ownership.
import { existsSync, lstatSync, mkdirSync, mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { readCargoWorkspace } from './cargo-workspace.mjs';
import { parseComponentMap, readGoTmtSources } from './ci-scope.mjs';
import { productOfComponent } from './native-release-policy.mjs';
import { runPackedCommand } from './packed-command.mjs';

const ROOT = fileURLToPath(new URL('../../', import.meta.url));

/** Read tracked sources at an immutable cut without executing its code or creating a worktree. */
export function withReleaseSourceAtRef(
  sha,
  read,
  { root = ROOT, execute = runPackedCommand } = {}
) {
  if (!/^[a-f0-9]{40}$/.test(sha ?? ''))
    throw new Error('Release source needs an exact commit SHA.');
  const directory = mkdtempSync(join(tmpdir(), 'tmt-release-source-'));
  const source = join(directory, 'source');
  const archive = join(directory, 'source.tar');
  const run = (command, args, cwd = root) =>
    execute(command, args, {
      cwd,
      env: process.env,
      timeoutMs: 30_000,
    });
  try {
    run('git', ['archive', '--format=tar', `--output=${archive}`, sha]);
    mkdirSync(source);
    run('tar', ['-xf', archive, '-C', source], directory);
    // export-ignore must never silently remove sources from the Cargo graph at the cut.
    const files = run('git', ['ls-tree', '-r', '--name-only', '-z', sha])
      .split('\0')
      .filter(Boolean);
    for (const file of files) {
      try {
        lstatSync(join(source, file));
      } catch (error) {
        throw new Error(`Tracked release source omitted from export: ${file}`, { cause: error });
      }
    }
    return read(source);
  } finally {
    rmSync(directory, { recursive: true, force: true });
  }
}

/** One exact-ref export and offline Cargo and Go reads for cut, publication and Project consumers. */
export function readReleaseSourceAtRef(sha, { warm = false, product, ...options } = {}) {
  return withReleaseSourceAtRef(
    sha,
    (root) => {
      const execute = options.execute ?? runPackedCommand;
      const map = parseComponentMap(readFileSync(join(root, '.github/components.json'), 'utf8'), {
        historical: true,
      });
      const producers = map.components.filter(
        (component) => component.go && (!product || productOfComponent(component.name) === product)
      );
      // Only a single-product gate can narrow attribution. Allocation and Project need every closure.
      const goOnly =
        producers.length > 0 &&
        (product
          ? producers.length === 1
          : !existsSync(join(root, 'rust/Cargo.toml')) &&
            map.components.every((c) => !c.package || c.go)) &&
        producers.every(({ go }) => go.cargoCompanions.length === 0);
      if (warm && !goOnly)
        // Cargo fetch resolves/downloads locked dependencies; it never runs captured build scripts.
        execute(
          'cargo',
          [
            '+1.97.0',
            'fetch',
            '--quiet',
            '--locked',
            '--manifest-path',
            join(root, 'rust/Cargo.toml'),
          ],
          { cwd: root, env: process.env, timeoutMs: 120_000 }
        );
      // Module download checks go.sum and fetches sources; it runs no captured code. A module
      // without go.sum has no dependency to fetch (go would only say so on stderr).
      if (warm && producers.length && existsSync(join(root, 'go/go.sum')))
        execute('go', ['mod', 'download'], {
          cwd: join(root, 'go'),
          env: { ...process.env, GOFLAGS: '-mod=readonly', GOTOOLCHAIN: 'local', GOWORK: 'off' },
          timeoutMs: 120_000,
        });
      const workspace = goOnly
        ? {}
        : options.execute
          ? readCargoWorkspace(root, { runner: options.execute })
          : readCargoWorkspace(root);
      // A shared package may select several independent products. Never
      // attribute an extension-only import to the CLI or vice versa.
      const goSources = Object.fromEntries(
        producers.map(({ name, go }) => [
          name,
          readGoTmtSources(root, execute, go.platforms, go.commands),
        ])
      );
      return { map, workspace: producers.length ? { ...workspace, goSources } : workspace };
    },
    options
  );
}
