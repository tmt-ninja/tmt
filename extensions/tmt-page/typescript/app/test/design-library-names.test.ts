import { expect, it } from 'vite-plus/test';
import names from '../../../contracts/vectors/design-library-names-v1.json';
import {
  validLibraryPackage,
  validUserLibraryAlias,
} from '../../../../../design/systems/compiler.mjs';

// The dialog, the Go intake and the CLI's proposals (#8034) share these rules.
it('checks package versions and aliases as the shared vectors say', () => {
  for (const c of names.packages)
    expect([c, validLibraryPackage(c.package, c.version)]).toEqual([c, c.valid]);
  for (const c of names.aliases) expect([c, validUserLibraryAlias(c.alias)]).toEqual([c, c.valid]);
});
