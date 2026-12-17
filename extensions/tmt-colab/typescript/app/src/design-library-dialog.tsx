import { BrowserAction, BrowserDialog, BrowserField } from '@tmt/browser-ui/react';
import { useId, useRef, useState } from 'react';
import {
  validLibraryPackage,
  validUserLibraryAlias,
  type LibraryProposal,
  type UserLibraryReference,
} from '../../../../../design/systems/compiler.mjs';
import { libraryPeers, lowerUserLibrary } from './design-library-lower.js';
import { addDesignLibrary, declineLibraryProposal } from './design-system-pages.js';
import type { PageTransport } from './transport.js';

interface Choice {
  alias: string;
  package: string;
  version: string;
  /** The agent that proposed it (#8034), named in the confirmation. */
  proposer?: string;
}

/** A free library name from the package's last path segment, or '' when none fits. */
export function suggestedAlias(pkg: string, used: readonly string[]): string {
  const name = (pkg.split('/').pop() ?? '')
    .toLowerCase()
    .replace(/[^a-z0-9-]+/g, '-')
    .replace(/^[^a-z]+/, '')
    .slice(0, 64);
  return validUserLibraryAlias(name) && !used.includes(name) ? name : '';
}

export function DesignLibraryDialog({
  root,
  advanceDraft,
  transport,
  libraries,
  proposals = [],
  onDismiss,
  onAdded,
  onDeclined,
}: {
  root: string;
  advanceDraft: boolean;
  transport: PageTransport;
  libraries: readonly UserLibraryReference[];
  proposals?: readonly LibraryProposal[];
  onDismiss(): void;
  onAdded(): void;
  onDeclined?(): void;
}) {
  const id = useId();
  const [input, setInput] = useState('');
  const [alias, setAlias] = useState('');
  const [confirming, setConfirming] = useState<Choice>();
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);
  const inFlight = useRef(false);
  const nameAndVersion = input.trim();
  const last = nameAndVersion.lastIndexOf('@');
  const packageName = last > 0 ? nameAndVersion.slice(0, last) : '';
  const version = last > 0 ? nameAndVersion.slice(last + 1) : '';
  const valid = validLibraryPackage(packageName, version) && validUserLibraryAlias(alias);

  const pending = proposals.filter((item) => item.state === 'pending');
  const used = libraries.map((item) => item.name);
  // Add from a proposal opens the confirmation; a missing or taken name goes to the form first.
  const fromProposal = (item: LibraryProposal) => {
    const name =
      item.alias && validUserLibraryAlias(item.alias) && !used.includes(item.alias)
        ? item.alias
        : suggestedAlias(item.package, used);
    setError(undefined);
    if (name)
      setConfirming({
        alias: name,
        package: item.package,
        version: item.version,
        proposer: item.proposer,
      });
    else {
      setInput(`${item.package}@${item.version}`);
      setAlias('');
    }
  };
  const decline = async (item: LibraryProposal) => {
    if (inFlight.current) return;
    inFlight.current = true;
    setBusy(true);
    setError(undefined);
    try {
      await declineLibraryProposal(transport, root, item.id);
      onDeclined?.();
    } catch (failure) {
      setError(failure instanceof Error ? failure.message : 'The proposal could not be declined.');
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  };

  const download = async (choice: Choice) => {
    if (inFlight.current) return;
    inFlight.current = true;
    setBusy(true);
    setError(undefined);
    try {
      await addDesignLibrary(transport, root, choice, {
        lower: lowerUserLibrary,
        peers: libraryPeers,
      });
      onAdded();
    } catch (failure) {
      setError(failure instanceof Error ? failure.message : 'The library could not be added.');
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  };

  return (
    <BrowserDialog
      open
      title={confirming ? 'Confirm library download' : 'Libraries'}
      onDismiss={() => {
        if (!inFlight.current) onDismiss();
      }}
      actions={
        <>
          <BrowserAction
            type="button"
            variant="secondary"
            label={confirming ? 'Back' : 'Cancel'}
            disabled={busy}
            onActivate={() => {
              if (confirming) {
                setConfirming(undefined);
                setError(undefined);
              } else onDismiss();
            }}
          />
          <BrowserAction
            type="button"
            variant="primary"
            label={confirming ? (busy ? 'Downloading…' : 'Download and add') : 'Continue'}
            disabled={busy || (!confirming && !valid)}
            busy={busy}
            onActivate={() => {
              if (confirming) void download(confirming);
              else if (valid) {
                // A typed entry of a proposed package version still names its proposer.
                const proposed = pending.find(
                  (item) => item.package === packageName && item.version === version,
                );
                setConfirming({
                  alias,
                  package: packageName,
                  version,
                  ...(proposed && { proposer: proposed.proposer }),
                });
              }
            }}
          />
        </>
      }
    >
      <div className="design-system-dialog">
        {confirming ? (
          <p>
            Download{' '}
            <strong>
              {confirming.package}@{confirming.version}
            </strong>{' '}
            from <strong>esm.sh</strong> and store it as <code>{confirming.alias}</code> in this
            design system. Its code will run in the page’s sandbox when a component uses it. If it
            needs <code>@emotion/react</code> or <code>@emotion/styled</code>, they are downloaded
            from esm.sh too and stored once for every library that uses them.
            {advanceDraft &&
              ' This draft will move to runtime 5. Published releases keep their runtime.'}
            {confirming.proposer && (
              <>
                {' '}
                Proposed by <strong>{confirming.proposer}</strong>.
              </>
            )}
          </p>
        ) : (
          <>
            {/* #7828: Tailwind needs no library entry. */}
            <p className="tmt-ui-field-description design-system-dialog-hint">
              Tailwind is built in: mockups use its classes and default palette without adding it
              here.
            </p>
            {pending.length > 0 && (
              <ul aria-label="Proposed libraries" className="design-library-proposals">
                {pending.map((item) => (
                  <li key={item.id}>
                    <span>
                      {item.package}@{item.version}
                      {item.alias && (
                        <>
                          {' as '}
                          <code>{item.alias}</code>
                        </>
                      )}
                      {' · proposed by '}
                      {item.proposer}
                    </span>
                    <BrowserAction
                      type="button"
                      variant="secondary"
                      label={`Add ${item.package}@${item.version}`}
                      visibleLabel="Add"
                      disabled={busy}
                      onActivate={() => fromProposal(item)}
                    />
                    <BrowserAction
                      type="button"
                      variant="secondary"
                      label={`Decline ${item.package}@${item.version}`}
                      visibleLabel="Decline"
                      disabled={busy}
                      onActivate={() => void decline(item)}
                    />
                  </li>
                ))}
              </ul>
            )}
            {libraries.length > 0 && (
              <ul aria-label="Stored libraries">
                {libraries.map((item) => (
                  <li key={item.name}>
                    <code>{item.name}</code> · {item.package}@{item.version}
                  </li>
                ))}
              </ul>
            )}
            <BrowserField
              controlId={id + '-package'}
              label="Package and exact version"
              renderControl={(props) => (
                <input
                  {...props}
                  value={input}
                  placeholder="clsx@2.1.1"
                  maxLength={280}
                  autoComplete="off"
                  onChange={(event) => setInput(event.target.value)}
                />
              )}
            />
            <BrowserField
              controlId={id + '-alias'}
              label="Library name"
              renderControl={(props) => (
                <input
                  {...props}
                  value={alias}
                  placeholder="clsx"
                  maxLength={64}
                  autoComplete="off"
                  onChange={(event) => setAlias(event.target.value)}
                />
              )}
            />
          </>
        )}
        {error && <p role="alert">{error}</p>}
      </div>
    </BrowserDialog>
  );
}
