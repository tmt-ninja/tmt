import { readFileSync } from 'node:fs';

/** The shipped CLI's version: go/VERSION, which the release injection edits with the tag. */
export function cliVersion(): string {
  return readFileSync(new URL('../../../go/VERSION', import.meta.url), 'utf8').replace(/\n$/, '');
}
