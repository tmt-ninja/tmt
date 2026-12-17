import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vite-plus/test';
import sources from '../../../contracts/vectors/design-library-intake/sources.json';
import { libraryPeers, lowerUserLibrary } from '../src/design-library-lower.js';
import { USER_LIBRARY_BYTES } from '../../../../../design/systems/compiler.mjs';

const fixtures = new URL('../../../contracts/vectors/design-library-intake/', import.meta.url);
const sha256 = (bytes: Uint8Array) => createHash('sha256').update(bytes).digest('hex');

describe('Design library intake', () => {
  it.each(sources)('lowers the frozen $package@$version fixture deterministically', (fixture) => {
    const stub = readFileSync(new URL(fixture.entry.file, fixtures));
    const bytes = readFileSync(new URL(fixture.payload.file, fixtures));
    expect(sha256(stub)).toBe(fixture.entry.sha256);
    expect(sha256(bytes)).toBe(fixture.payload.sha256);
    expect(stub.toString()).toContain(new URL(fixture.payload.url).pathname);
    const source = bytes.toString();
    const script = lowerUserLibrary(source, fixture.alias);
    expect(script).toBe(lowerUserLibrary(source, fixture.alias));
    expect(script).toContain('get [');
    expect(script).not.toMatch(/sourceMappingURL|from["']react|export\{/);
    expect(script).toMatch(/^\(function\(/);
  });

  it.each([
    ['dynamic import', 'const a=()=>import("x");export {a};'],
    ['import metadata', 'const a=import.meta.url;export {a};'],
    ['second module', 'import a from "./second.mjs";export {a};'],
    ['top-level await', 'const a=await Promise.resolve(1);export {a};'],
    ['import attributes', 'import a from "react" with {type:"json"};export {a};'],
    ['re-export', 'export {createElement as a} from "react";'],
    ['second export list', 'const a=1,b=2;export {a};export {b};'],
    ['HTML script terminator', 'const a="</script>";export {a};'],
    ['invalid JavaScript', 'const a=;export {a};'],
  ])('refuses %s before the package can execute', (_name, source) => {
    expect(() => lowerUserLibrary(source, 'example')).toThrow();
  });

  it('retains valid nested await without treating it as a top-level await', () => {
    expect(
      lowerUserLibrary('async function a(){return await 1}export {a};', 'async-example'),
    ).toContain('return await 1');
  });
});

// #8033: a package may import the allowlisted peers in esm.sh's exact shape; nothing else.
describe('Design library peers', () => {
  const REACT_PEER = '/@emotion/react@^11.5.0?external=react&target=es2022';
  const STYLED_PEER = '/@emotion/styled@^11.3.0?external=react&target=es2022';
  const source = `import*as R from"react";import"react";import{jsx as j}from"${REACT_PEER}";import s from"${STYLED_PEER}";const a=()=>[R,j,s];export{a};`;

  it('names each peer with its caret range and reads it from the frame map by package', () => {
    expect(libraryPeers(source)).toEqual([
      { package: '@emotion/react', range: '^11.5.0' },
      { package: '@emotion/styled', range: '^11.3.0' },
    ]);
    const script = lowerUserLibrary(source, 'mui');
    expect(script).toContain('const j=__tmtLibraryRuntime["@emotion/react"]["jsx"];');
    expect(script).toContain('const s=__tmtLibraryRuntime["@emotion/styled"]["default"];');
    // A bare import only loads a module the frame already holds: it leaves nothing behind.
    expect(script).not.toMatch(/import\s*"/);
  });

  it.each([
    ['another package', '/@emotion/css@^11.5.0?external=react&target=es2022'],
    ['not a caret range', '/@emotion/react@>=11?external=react&target=es2022'],
    ['other externals', '/@emotion/react@^11.5.0?external=react,react-dom&target=es2022'],
    ['another host', 'https://esm.sh/@emotion/react@^11.5.0?external=react&target=es2022'],
  ])('refuses a peer-like import from %s', (_name, specifier) => {
    expect(() => lowerUserLibrary(`import a from "${specifier}";export {a};`, 'x')).toThrow(
      'unsupported dependency',
    );
    expect(libraryPeers(`import a from "${specifier}";export {a};`)).toEqual([]);
  });

  it('refuses one peer under two ranges', () => {
    expect(() =>
      libraryPeers(
        `import a from "${REACT_PEER}";import b from "/@emotion/react@^11.0.0?external=react&target=es2022";export {a,b};`,
      ),
    ).toThrow('two ranges');
  });
});

// #8033: a library's source and lowered script are each at most USER_LIBRARY_BYTES (1 MiB).
describe('Design library cap', () => {
  const sized = (bytes: number) => {
    const shell = 'const a="";export{a};';
    return `const a="${'x'.repeat(bytes - shell.length)}";export{a};`;
  };
  it('lowers a package just under the cap and refuses one over it', () => {
    expect(USER_LIBRARY_BYTES).toBe(1024 * 1024);
    const under = sized(USER_LIBRARY_BYTES - 1024);
    expect(new TextEncoder().encode(under).byteLength).toBe(USER_LIBRARY_BYTES - 1024);
    expect(lowerUserLibrary(under, 'big')).toMatch(/^\(function\(/);
    expect(() => lowerUserLibrary(sized(USER_LIBRARY_BYTES + 1), 'big')).toThrow(
      'exceeds the library byte limit',
    );
  });
});
