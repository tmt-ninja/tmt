import { BrowserAction, BrowserDialog, BrowserField } from '@tmt/browser-ui/react';
import { useEffect, useId, useRef, useState, useSyncExternalStore } from 'react';
import {
  Command,
  CommandItem,
  CommandList,
  Select,
  SelectContent,
  SelectItem,
  SelectSeparator,
  SelectTrigger,
  SelectValue,
  UiTheme,
} from '@tmt/browser-ui/ui';
import '@tmt/browser-ui/ui.css';
import { getTheme, subscribeTheme } from './theme.js';
import {
  validLibraryPackage,
  validUserLibraryAlias,
  type LibraryProposal,
  type UserLibraryReference,
} from '../../../../../design/systems/compiler.mjs';
import { libraryPeers, lowerUserLibrary } from './design-library-lower.js';
import { addDesignLibrary, declineLibraryProposal } from './design-system-pages.js';
import type { DesignLibraryLookup, DesignLibraryLookupResult, PageTransport } from './transport.js';

/** The text a registry search takes; the native side checks it again. */
const SEARCH_TEXT = /^[a-z0-9@/._-][a-z0-9@/._ -]{1,63}$/;
/** Lookups answered this session, by request, so retyping asks the registry once. */
const lookups = new Map<string, Promise<DesignLibraryLookupResult>>();
function cachedLookup(transport: PageTransport, request: DesignLibraryLookup) {
  const key = JSON.stringify(request);
  let answer = lookups.get(key);
  if (!answer) {
    answer = transport.lookupDesignLibrary!(request);
    lookups.set(key, answer);
    answer.catch(() => lookups.delete(key));
  }
  return answer;
}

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

  // #7826: the registry suggests packages and versions; the owner still confirms the download.
  const [suggestions, setSuggestions] = useState<DesignLibraryLookupResult['packages']>([]);
  const [picked, setPicked] = useState<string>();
  const [versions, setVersions] = useState<{ tags: [string, string][]; all?: readonly string[] }>();
  const [versionKey, setVersionKey] = useState<string>();
  const theme = useSyncExternalStore(subscribeTheme, getTheme);
  const canLookup = !!transport.lookupDesignLibrary;
  useEffect(() => {
    const text = input.trim().toLowerCase();
    if (!canLookup || confirming || text === picked || /.@/.test(text) || !SEARCH_TEXT.test(text)) {
      setSuggestions([]);
      return;
    }
    let current = true;
    const timer = setTimeout(() => {
      cachedLookup(transport, { search: text }).then(
        (answer) => current && setSuggestions(answer.packages ?? []),
        () => current && setSuggestions([]),
      );
    }, 250);
    return () => {
      current = false;
      clearTimeout(timer);
    };
  }, [canLookup, confirming, input, picked, transport]);
  const pick = (name: string) => {
    setPicked(name);
    setSuggestions([]);
    setInput(name);
    setVersions(undefined);
    setVersionKey(undefined);
    setError(undefined);
    if (!alias)
      setAlias(
        suggestedAlias(
          name,
          libraries.map((item) => item.name),
        ),
      );
    cachedLookup(transport, { package: name }).then(
      (answer) => setVersions({ tags: Object.entries(answer.tags ?? {}) }),
      (failure: unknown) =>
        setError(failure instanceof Error ? failure.message : 'The npm registry lookup failed.'),
    );
  };
  const allVersions = (name: string) =>
    cachedLookup(transport, { package: name, all: true }).then(
      (answer) => setVersions((shown) => shown && { ...shown, all: answer.versions ?? [] }),
      (failure: unknown) =>
        setError(failure instanceof Error ? failure.message : 'The npm registry lookup failed.'),
    );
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
            {pending.length > 0 && (
              <section aria-labelledby={id + '-proposed'} className="design-library-proposals">
                <h3 id={id + '-proposed'}>Proposed by agents</h3>
                <ul>
                  {pending.map((item) => (
                    <li key={item.id}>
                      <span className="design-library-proposal-text">
                        <span>
                          {item.package}@{item.version}
                          {item.alias && (
                            <>
                              {' as '}
                              <code>{item.alias}</code>
                            </>
                          )}
                        </span>
                        <span className="design-library-secondary">
                          proposed by {item.proposer}
                        </span>
                      </span>
                      <span className="design-library-proposal-actions">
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
                      </span>
                    </li>
                  ))}
                </ul>
              </section>
            )}
            {/* #7828: Tailwind needs no library entry. */}
            <p className="tmt-ui-field-description design-system-dialog-hint">
              Tailwind is built in: mockups use its classes and default palette without adding it
              here.
            </p>
            {libraries.length > 0 && (
              <ul aria-label="Stored libraries">
                {libraries.map((item) => (
                  <li key={item.name}>
                    <code>{item.name}</code> · {item.package}@{item.version}
                  </li>
                ))}
              </ul>
            )}
            {/* #7826: one inline listbox under the field: arrow keys and Enter pick a row. */}
            <UiTheme theme={theme}>
              <Command
                label="Package suggestions"
                shouldFilter={false}
                className="design-library-search"
              >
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
                      onChange={(event) => {
                        setInput(event.target.value);
                        if (picked && !event.target.value.startsWith(picked)) {
                          setPicked(undefined);
                          setVersions(undefined);
                        }
                      }}
                    />
                  )}
                />
                {suggestions && suggestions.length > 0 && (
                  <CommandList aria-label="Package suggestions" className="design-library-options">
                    {suggestions.map((item) => (
                      <CommandItem
                        key={item.name}
                        value={item.name}
                        className="design-library-option"
                        onSelect={() => pick(item.name)}
                      >
                        <span>{item.name}</span>
                        <span className="design-library-secondary">{item.version}</span>
                        <span className="design-library-secondary">{item.description}</span>
                      </CommandItem>
                    ))}
                  </CommandList>
                )}
              </Command>
            </UiTheme>
            {picked && versions && (
              <BrowserField
                controlId={id + '-version'}
                label="Version"
                renderControl={(props) => (
                  <UiTheme theme={theme}>
                    <Select
                      value={versionKey ?? ''}
                      onValueChange={(key) => {
                        const exact = key.startsWith('tag:')
                          ? versions.tags.find(([tag]) => 'tag:' + tag === key)?.[1]
                          : key.slice(2);
                        if (!exact) return;
                        setVersionKey(key);
                        setInput(`${picked}@${exact}`);
                      }}
                      // The full list loads only when the owner opens the control.
                      onOpenChange={(open) => open && !versions.all && void allVersions(picked)}
                    >
                      <SelectTrigger {...props} className="tmt:w-full">
                        <SelectValue placeholder="Choose a version" />
                      </SelectTrigger>
                      <SelectContent>
                        {versions.tags.map(([tag, exact]) => (
                          <SelectItem key={tag} value={'tag:' + tag}>
                            {tag} · {exact}
                          </SelectItem>
                        ))}
                        <SelectSeparator />
                        {versions.all ? (
                          versions.all.map((exact) => (
                            <SelectItem key={exact} value={'v:' + exact}>
                              {exact}
                            </SelectItem>
                          ))
                        ) : (
                          <SelectItem value="loading" disabled>
                            Loading all versions…
                          </SelectItem>
                        )}
                      </SelectContent>
                    </Select>
                  </UiTheme>
                )}
              />
            )}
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
