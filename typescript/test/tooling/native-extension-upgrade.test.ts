import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  realpathSync,
  rmSync,
  symlinkSync,
  unlinkSync,
  writeFileSync,
} from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { expect, it, vi } from 'vite-plus/test';

vi.mock('../../scripts/native-artifact-policy.mjs', () => ({
  selectNativeArtifact: (manifest: string) => ({
    skills: true,
    version:
      manifest === 'previous' || manifest === 'old-driver' ? '0.1.0-alpha.1' : '0.1.0-alpha.2',
  }),
  withNativeArtifact: async (
    _archive: string,
    _artifact: unknown,
    proof: (directory: string) => Promise<void>
  ) => proof(_archive === 'old-cli' ? '/synthetic/old' : '/synthetic/archive'),
}));
vi.mock('../../scripts/native-runtime-proof.mjs', () => ({
  assertMacOsArchitecture: vi.fn(),
}));

const { verifyExtensionUpgrade, seedColab } = await import(
  new URL('../../scripts/verify-native-extension-upgrade.mjs', import.meta.url).href
);

it.each(['ETIMEDOUT', 'EACCES'])(
  'passes a bounded driver timeout and preserves %s with sandbox cleanup',
  async (code) => {
    const failure = Object.assign(new Error('driver command failed'), { code });
    let root = '';
    const runCommand = vi.fn(
      (
        _executable: string,
        args: string[],
        options: {
          cwd: string;
          env: NodeJS.ProcessEnv;
          timeoutMs: number;
          expectedStatus: number;
        }
      ) => {
        root = options.cwd;
        expect(args.slice(0, 3)).toEqual(['extension', 'install', 'page']);
        expect(options.timeoutMs).toBe(60_000);
        expect(options.expectedStatus).toBe(0);
        expect(options.env.HOME).toBe(root);
        expect(options.env.PATH).toBe('');
        expect(existsSync(root)).toBe(true);
        throw failure;
      }
    );
    const architecture = process.arch === 'arm64' ? 'aarch64' : 'x86_64';
    const platform = process.platform === 'darwin' ? 'apple-darwin' : 'unknown-linux-musl';
    await expect(
      verifyExtensionUpgrade(
        {
          product: 'page',
          target: `${architecture}-${platform}`,
          archive: 'current.tar.gz',
          manifest: 'current',
          'previous-archive': 'previous.tar.gz',
          'previous-manifest': 'previous',
          'driver-archive': 'cli.tar.gz',
          'driver-manifest': 'driver',
        },
        runCommand
      )
    ).rejects.toBe(failure);
    expect(runCommand).toHaveBeenCalledOnce();
    expect(root).not.toBe('');
    expect(existsSync(root)).toBe(false);
  }
);

it.each([
  ['warning', /Colab skills were not installed/],
  ['refusal', /The page release lacks tmt-page/],
  ['active', /Retired activation remains: bin\/tmt-colab/],
  ['dangling', /Retired activation remains: lib\/tmt-colab\/current/],
] as const)('rejects an incomplete first Pages replacement (%s)', async (mode, failure) => {
  let home = '';
  const run = (
    file: string,
    args: string[],
    { cwd, env }: { cwd: string; env: NodeJS.ProcessEnv }
  ) => {
    if (args[0] === 'extension' && args[2] === 'colab') {
      home = cwd;
      expect(file).toBe('/synthetic/old/tmt');
      expect(args).toContain('--skills');
      const prefix = args[args.indexOf('--prefix') + 1];
      mkdirSync(path.join(prefix, 'lib/tmt-colab/releases/previous'), { recursive: true });
      mkdirSync(path.join(prefix, 'bin'));
      writeFileSync(path.join(prefix, 'bin/tmt-colab'), '');
      return JSON.stringify({
        extension: 'colab',
        installed: true,
        changed: true,
        version: '0.1.0-alpha.1',
        skills: { status: mode === 'warning' ? 'warning' : 'current' },
      });
    }
    if (args[1] === 'list')
      return JSON.stringify({ extensions: [{ name: 'colab', version: '0.1.0-alpha.1' }] });
    if (args[0] === '--version') return 'colab 0.1.0-alpha.1';
    if (args[1] === 'create') return JSON.stringify({ pageId: 'kept' });
    if (args[1] === 'insert') return JSON.stringify({ revision: 'one', blockIds: ['first'] });
    if (args[0] === 'extension' && args[2] === 'page') {
      expect(file).toBe('/synthetic/archive/tmt');
      expect(args).not.toContain('--skills');
      return JSON.stringify({
        error: { code: 'EXTENSION_INSTALL_FAILED', message: 'Colab is already installed.' },
      });
    }
    expect(file).toBe(path.join(home, 'page-upgrade'));
    expect(existsSync(file)).toBe(true);
    expect(cwd).toBe(home);
    expect(env.HOME).toBe(home);
    expect(args).toEqual([
      path.join(home, 'prefix with spaces'),
      '0.1.0-alpha.2',
      '0.1.0-alpha.1',
      '0.1.0-alpha.2',
      'alpha',
      path.resolve('page'),
      path.resolve('current'),
    ]);
    if (mode === 'refusal') throw new Error('The page release lacks tmt-page.');
    if (mode === 'dangling') {
      unlinkSync(path.join(args[0], 'bin/tmt-colab'));
      symlinkSync('missing', path.join(args[0], 'lib/tmt-colab/current'));
    }
    return '';
  };
  const arch = process.arch === 'arm64' ? 'aarch64' : 'x86_64';
  const platform = process.platform === 'darwin' ? 'apple-darwin' : 'unknown-linux-musl';
  await expect(
    verifyExtensionUpgrade(
      {
        product: 'page',
        target: `${arch}-${platform}`,
        archive: 'page',
        manifest: 'current',
        'previous-archive': 'colab',
        'previous-manifest': 'previous',
        'driver-archive': 'cli',
        'driver-manifest': 'driver',
        'predecessor-cli': 'old-cli',
        'predecessor-manifest': 'old-driver',
        'page-store': true,
        'page-proof': import.meta.filename,
      },
      run
    )
  ).rejects.toThrow(failure);
  expect(home).not.toBe('');
  expect(existsSync(home)).toBe(false);
});

it.each(['ok', 'replacement', 'revision', 'lost edit'])(
  'checks Pages state across both installed paths: %s',
  (mode) => {
    const root = realpathSync(mkdtempSync(path.join(os.tmpdir(), 'page upgrade ')));
    try {
      const link = path.join(root, 'selected');
      const previous = path.join(root, 'previous');
      const next = path.join(root, 'next');
      for (const file of [previous, next]) writeFileSync(file, '');
      const old = mode === 'replacement' ? 'colab' : 'page';
      const initial = mode === 'replacement' ? path.join(root, 'tmt-colab') : link;
      symlinkSync(previous, initial);
      const blocks: { id: string; text: { s: string } }[] = [];
      const reads: string[] = [];
      const run = (file: string, args: string[]) => {
        const binary = realpathSync(file);
        if (args[0] === '--version') return binary === previous ? `${old} 1` : 'page 2';
        if (args.includes('create')) {
          expect(args.slice(0, args.indexOf('create') + 1)).toEqual(
            old === 'colab' ? ['page', 'create'] : ['create']
          );
          return JSON.stringify({ pageId: 'page' });
        }
        expect(args[2]).toBe('page');
        if (args[1] === 'insert') {
          const id = String(blocks.length + 1);
          blocks.push({ id, text: { s: args[args.indexOf('--text') + 1] } });
          return JSON.stringify({ blockIds: [id], revision: id });
        }
        expect(args[1]).toBe('ls');
        reads.push(binary);
        return JSON.stringify({
          pageId: 'page',
          title: 'Pages upgrade proof',
          revision: binary === previous && mode === 'revision' ? 'other' : String(blocks.length),
          blocks: blocks.length === 3 && mode === 'lost edit' ? blocks.slice(1) : blocks,
        });
      };
      const check = seedColab(initial, '1', run, old, link);
      unlinkSync(initial);
      symlinkSync(next, link);
      if (mode === 'ok' || mode === 'replacement') {
        check('2');
        expect(reads).toEqual([next, previous, next]);
        expect(blocks.map((b) => b.text.s)).toEqual([
          'Before upgrade',
          'After upgrade',
          'After rollback',
        ]);
      } else {
        expect(() => check('2')).toThrow(mode === 'revision' ? /revision changed/ : /deep-equal/);
      }
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  }
);
