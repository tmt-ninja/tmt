import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { runInNewContext } from 'node:vm';
import {
  BUILTIN_LIBRARIES,
  buildBundle,
  validateLibraryManifest,
} from '../../../../../design/systems/compiler.mjs';
import { runtimeChunkNames, runtimeHasLibraries } from '../src/runtime-chunks.js';
import { describe, expect, it, vi } from 'vite-plus/test';
import {
  bundleHash,
  parsePin,
  resolveDesignSystem,
  type DesignSystemBundle,
} from '../src/design-system.js';
import { frameDesignSystem } from '../src/design-frame.js';

it('resolves the explicit tmt-gui pin shipped in Page .820 and .824', async () => {
  const pin = parsePin(
    'tmt-gui@0.1.0#sha256-8ce9ca707c318224dc76d2477bf5bd9565fead0d0ade18ec6ef0d21e6ec1deb6',
  );
  if (!pin?.lock) throw new Error('Expected a locked release');
  const builtin = (await import('../../../../../design/systems/tmt-gui/generated/bundle.json'))
    .default as unknown as DesignSystemBundle;
  const resolved = await resolveDesignSystem(pin.system, pin.lock, {
    release: async (system) => (system === builtin.system ? builtin : undefined),
    draft: async () => {
      throw new Error('A locked page cannot use a draft');
    },
    watch: () => () => {},
  });
  expect(typeof resolved).toBe('object');
  expect(resolved).toBe(builtin);
});

const bundle = (runtime: string, code: string, parts?: string[]): DesignSystemBundle => ({
  schema: 1,
  system: 'test',
  name: 'Test',
  version: '1.0.0',
  runtime,
  prefix: 'test',
  tokensCss: '',
  hash: 'test',
  components: [
    { tag: 'test-page', props: {}, slots: ['default'], css: '', code, ...(parts ? { parts } : {}) },
  ],
});

function load(
  value: DesignSystemBundle,
  host: {
    ui?: object;
    sharedParts?: object;
    icons?: object;
    libraries?: object;
    captureLibraries?: (libs: Record<string, object>) => void;
  } = {},
) {
  const { script } = frameDesignSystem(value);
  const table = () => null;
  const defined: string[] = [];
  runInNewContext(script, {
    window: {
      tmt: {
        React: {
          createElement: (type: string, props: object, text: string) => ({ type, props, text }),
        },
        html: () => {},
        createRoot: () => {},
        sharedParts: host.sharedParts ?? { PageListTable: table },
        sharedData: { page: () => undefined },
        ui: host.ui ?? { Button: table },
        icons: host.icons,
        libraries: host.libraries,
      },
    },
    customElements: { get: () => undefined, define: (name: string) => defined.push(name) },
    HTMLElement: class {},
    captureLibraries: host.captureLibraries,
  });
  return defined;
}

it('locks the library version independently of runtime chunks and loads only declared groups', async () => {
  const prefix = 'demo';
  const built = await buildBundle(
    'test',
    {
      schema: 1,
      kind: 'design-system',
      name: 'Library fixture',
      prefix,
      runtime: '5',
      version: '1.0.0',
      tokens: { css: '' },
      components: [],
      releases: [],
    },
    [
      {
        schema: 1,
        kind: 'component',
        tag: 'date',
        props: {},
        slots: ['default'],
        libraries: ['dates'],
        source: 'export default () => () => null;',
        css: '',
      },
    ],
    async (text) => createHash('sha256').update(text).digest('hex'),
  );
  expect(built.libraries).toEqual([{ name: 'dates', version: 'dayjs@1.11.23' }]);
  expect(Object.keys(built)).toEqual([
    'schema',
    'system',
    'name',
    'version',
    'runtime',
    'prefix',
    'tokensCss',
    'principles',
    'libraries',
    'components',
    'hash',
  ]);
  expect(await bundleHash(built)).toBe(built.hash);
  expect(runtimeHasLibraries(built.libraries)).toBe(true);
  const foreign = { ...built, libraries: [{ name: 'dates', version: 'dayjs@1.0.0' }] };
  expect(() => validateLibraryManifest(foreign)).not.toThrow();
  expect(await bundleHash(foreign)).not.toBe(built.hash);
  expect(runtimeHasLibraries(foreign.libraries)).toBe(false);
  expect(() => validateLibraryManifest({ ...built, libraries: [] })).toThrow(
    'Invalid built-in library manifest',
  );
  // #8033: a peer needs no component naming it when a later library names it as its peer, and a
  // library's peers name an earlier library of that allowlisted package.
  const added = (name: string, pkg: string, peers?: Record<string, string>) => ({
    name,
    package: pkg,
    version: '1.0.0',
    sourceUrl: `https://esm.sh/${pkg}@1.0.0?bundle&external=react,react-dom&target=es2022`,
    sha256: 'a'.repeat(64),
    script: '(function(){return {};})',
    ...(peers ? { peers } : {}),
  });
  const withMui = {
    ...built,
    components: built.components.map((component) => ({
      ...component,
      libraries: [...(component.libraries ?? []), 'mui'],
    })),
  };
  const manifest = (userLibraries: ReturnType<typeof added>[]) => () =>
    validateLibraryManifest({ ...withMui, userLibraries });
  expect(
    manifest([
      added('emotion-react', '@emotion/react'),
      added('mui', '@mui/material', { '@emotion/react': 'emotion-react' }),
    ]),
  ).not.toThrow();
  for (const libraries of [
    // The peer comes after its user.
    [
      added('mui', '@mui/material', { '@emotion/react': 'emotion-react' }),
      added('emotion-react', '@emotion/react'),
    ],
    // A peer outside the allowlist.
    [
      added('emotion-css', '@emotion/css'),
      added('mui', '@mui/material', { '@emotion/css': 'emotion-css' }),
    ],
    // The alias is another package.
    [
      added('emotion-react', '@emotion/styled'),
      added('mui', '@mui/material', { '@emotion/react': 'emotion-react' }),
    ],
    // A library nothing uses.
    [added('emotion-react', '@emotion/react'), added('mui', '@mui/material')],
  ])
    expect(manifest(libraries)).toThrow('Invalid added library manifest');
  // A release's libraries together, peers counted, are at most USER_LIBRARY_TOTAL_BYTES (2 MiB).
  const big = (name: string, pkg: string, peers?: Record<string, string>) => ({
    ...added(name, pkg, peers),
    script: `(function(){return {a:"${'x'.repeat(700 * 1024)}"};})`,
  });
  expect(
    manifest([
      big('emotion-react', '@emotion/react'),
      big('mui', '@mui/material', { '@emotion/react': 'emotion-react' }),
    ]),
  ).not.toThrow();
  expect(
    manifest([
      big('emotion-react', '@emotion/react'),
      big('emotion-styled', '@emotion/styled', { '@emotion/react': 'emotion-react' }),
      big('mui', '@mui/material', {
        '@emotion/react': 'emotion-react',
        '@emotion/styled': 'emotion-styled',
      }),
    ]),
  ).toThrow('exceed the bundle limit');
  expect(runtimeChunkNames(built.components, prefix, new Set(['demo-date']))).toEqual([
    'base',
    'react',
    'dates',
  ]);
  expect(runtimeChunkNames(built.components, prefix, new Set(['demo-other']))).toEqual([
    'base',
    'react',
  ]);
});

it('ships the contract library names and signatures exposed to a runtime 5 component', async () => {
  const guide = readFileSync(new URL('../../../guides/design-systems.md', import.meta.url), 'utf8');
  const contract = readFileSync(new URL('../../../contracts/colab-v1.md', import.meta.url), 'utf8');
  const codeSpans = (text: string) => Array.from(text.matchAll(/`([^`]+)`/g), ([, code]) => code);
  const libraryRows = Array.from(
    guide.matchAll(/^\| +`(\w+)` +\| (.+?) +\|$/gm),
    ([, group, entries]) => [group, codeSpans(entries)] as const,
  );
  const contractList = contract.split('The groups are:\n\n')[1].split('\n\nThe trusted runtime')[0];
  const contractRows = contractList
    .split(/^-[ ]/m)
    .filter(Boolean)
    .map((entry) => {
      const end = entry.indexOf('`.');
      expect(end).toBeGreaterThan(0);
      const [group, , ...exports] = codeSpans(entry.slice(0, end + 1));
      return [group, exports];
    });
  expect(libraryRows).toEqual(contractRows);
  expect(guide).not.toMatch(/\]\(|^\s*\[[^\]]+\]:|<https?:/m);

  vi.stubGlobal('window', {});
  try {
    const { ui, libraries } = await import('../src/runtime/entry.js');
    const { icons } = await import('../src/runtime/icons.js');
    await import('../src/runtime/chunks/ui.js');
    await import('../src/runtime/chunks/dates.js');
    const fixture = bundle(
      '5',
      'return ({libs}) => { captureLibraries(libs); return () => null; };',
    );
    const value: DesignSystemBundle = {
      ...fixture,
      libraries: Object.entries(BUILTIN_LIBRARIES).map(([name, { version }]) => ({
        name,
        version,
      })),
      components: [{ ...fixture.components[0], libraries: Object.keys(BUILTIN_LIBRARIES) }],
    };
    let actual: Record<string, string[]> | undefined;
    expect(
      load(value, {
        icons,
        ui,
        libraries,
        captureLibraries: (libs) => {
          actual = Object.fromEntries(
            Object.entries(libs).map(([name, namespace]) => [name, Object.keys(namespace)]),
          );
        },
      }),
    ).toEqual(['test-page']);
    expect(actual).toEqual(
      Object.fromEntries(
        libraryRows.map(([group, entries]) => [group, entries.map((entry) => entry.split('(')[0])]),
      ),
    );
  } finally {
    vi.unstubAllGlobals();
    vi.resetModules();
  }
});

it('preserves four-digit ISO years and rejects invalid UTC date inputs', async () => {
  let installed: unknown;
  vi.stubGlobal('window', {
    __colabRuntimeChunk: (_name: string, parts: { libraries: { dates: unknown } }) => {
      installed = parts.libraries.dates;
    },
  });
  try {
    await import('../src/runtime/chunks/dates.js');
    const { parse, addDays } = installed as {
      parse(iso: string): string | null;
      addDays(iso: string, days: number): string | null;
    };
    expect(parse('0001-02-03')).toBe('0001-02-03T00:00:00.000Z');
    expect(parse('2023-02-29')).toBeNull();
    expect(parse('2024-02-29T24:00:00Z')).toBeNull();
    expect(addDays('9999-12-31', 1)).toBeNull();
  } finally {
    vi.unstubAllGlobals();
  }
});

describe('design-system shared parts', () => {
  it('allows a declared part on runtime 3 and keeps runtime 2 bundles working', () => {
    expect(
      load(bundle('3', 'return ({parts}) => parts.PageListTable;', ['PageListTable'])),
    ).toEqual(['test-page']);
    expect(load(bundle('2', 'return ({React}) => () => React;'))).toEqual(['test-page']);
  });

  it('refuses a part the component did not declare, even when the host provides it', () => {
    expect(() => load(bundle('3', 'return ({parts}) => parts.PageListTable;'))).toThrow(
      'Undeclared shared part',
    );
    expect(() => load(bundle('2', 'return () => null;', ['PageListTable']))).toThrow(
      'shared parts require runtime 3',
    );
    expect(() => load(bundle('3', 'return () => null;', ['Other']))).toThrow(
      'unknown or duplicate shared part',
    );
  });
  it('refuses undeclared page data and allows only the named runtime 3 capability', () => {
    expect(() => load(bundle('3', 'return ({data}) => data.page;'))).toThrow(
      'Undeclared data capability',
    );
    const base = bundle('3', 'return ({data}) => data.page;');
    const allowed = { ...base, components: [{ ...base.components[0]!, data: ['page'] }] };
    expect(load(allowed)).toEqual(['test-page']);
    const unknown = { ...base, components: [{ ...base.components[0]!, data: ['arbitrary'] }] };
    expect(() => load(unknown)).toThrow('unknown or duplicate data capability');
  });
  it('admits only declared runtime 4 UI parts', () => {
    const base = bundle('4', 'return ({ui}) => ui.Button;');
    expect(() => load(base)).toThrow('Undeclared UI part');
    const allowed = { ...base, components: [{ ...base.components[0]!, uiParts: ['Button'] }] };
    expect(load(allowed)).toEqual(['test-page']);
    expect(() => load({ ...allowed, runtime: '3' })).toThrow('unknown or duplicate UI part');
    const unknown = { ...base, components: [{ ...base.components[0]!, uiParts: ['Other'] }] };
    expect(() => load(unknown)).toThrow('unknown or duplicate UI part');
  });
  it('draws a declared part whose runtime chunk did not load as unavailable, not a throw', () => {
    const seen: unknown[] = [];
    const base = bundle(
      '4',
      'return ({ui, parts}) => { seen.push(ui.Button(), parts.PageListTable()); return () => null; };',
      ['PageListTable'],
    );
    const declared = { ...base, components: [{ ...base.components[0]!, uiParts: ['Button'] }] };
    const script = frameDesignSystem(declared).script.replace(
      '(()=>{',
      '(()=>{const seen=globalThis.seen;',
    );
    runInNewContext(script, {
      seen,
      window: {
        tmt: {
          React: {
            createElement: (type: string, props: object, text: string) => ({ type, props, text }),
          },
          html: () => {},
          createRoot: () => {},
          sharedParts: {},
          sharedData: {},
          ui: {},
        },
      },
      customElements: { get: () => undefined, define: () => {} },
      HTMLElement: class {},
    });
    const unavailable = {
      type: 'span',
      props: { role: 'status', 'data-tmt-part-unavailable': '' },
      text: 'Part unavailable',
    };
    expect(seen).toEqual([unavailable, unavailable]);
    // An undeclared part is still refused when its chunk is missing.
    expect(() => load(bundle('4', 'return ({ui}) => ui.Button;'), { ui: {} })).toThrow(
      'Undeclared UI part',
    );
  });
  it('reports a newer-runtime notice for a valid release with an unknown capability', async () => {
    const base = bundle('3', 'return () => null;');
    const candidate = { ...base, components: [{ ...base.components[0]!, data: ['future'] }] };
    const hash = await bundleHash(candidate);
    const release = { ...candidate, hash };
    const source = {
      release: async () => release,
      draft: async () => release,
      watch: () => () => {},
    };
    expect(await resolveDesignSystem('test', { version: '1.0.0', hash }, source)).toBe(
      'newer-runtime',
    );
  });
});
