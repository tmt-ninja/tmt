import type { LibraryProposal } from '../../../../../design/systems/compiler.mjs';
import type { DesignLibraryLookup, DesignLibraryLookupResult } from '../src/transport.js';

// Both surfaces receive the same agent labels and registry descriptions as plain data.
export const lookupDesignLibrary = async (
  request: DesignLibraryLookup,
): Promise<DesignLibraryLookupResult> =>
  'search' in request
    ? {
        packages: [
          {
            name: '@mui/material',
            version: '7.3.4',
            description: '<i>React</i> components that implement Material Design.',
          },
          { name: 'mui-datatables', version: '4.3.0' },
        ],
      }
    : request.all
      ? { versions: ['7.3.4', '7.3.3', '7.3.2', '6.5.0'] }
      : { tags: { latest: '7.3.4', next: '8.0.0-beta.1' } };

const proposal = (id: string, pkg: string, proposer: string, alias?: string): LibraryProposal => ({
  id,
  package: pkg,
  version: '1.3.3',
  ...(alias && { alias }),
  proposer,
  proposedAt: '2026-12-18T00:00:00Z',
  state: 'pending',
});
export const libraryProposals = [
  // A label is shown as text, never as markup.
  proposal('p1', '@radix-ui/react-checkbox', '<b>gui-1</b>', 'checkbox'),
  proposal('p2', 'clsx', 'gui-2'),
];
