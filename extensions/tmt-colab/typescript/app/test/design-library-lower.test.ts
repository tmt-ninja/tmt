import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vite-plus/test';
import sources from '../../../contracts/vectors/design-library-intake/sources.json';
import { lowerUserLibrary } from '../src/design-library-lower.js';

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
